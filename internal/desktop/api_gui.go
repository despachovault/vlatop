package desktop

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/despachovault/vlatop/internal/incus"
	"github.com/despachovault/vlatop/internal/store"
)

const guiIdleTimeout = 10 * time.Minute

type activeGUISession struct {
	incus.GUISession
	UserID   int64
	LastSeen time.Time
	ProxyURL string
	Spec     incus.ContainerSpec
}

// GUIManager tracks live per-user Xpra sessions, enforces ownership, and cleans up idle displays.
type GUIManager struct {
	mu       sync.Mutex
	sessions map[string]*activeGUISession // sessionID -> session
	nextDisp map[int64]int                // userID -> next X11 display (>=100)
}

func NewGUIManager() *GUIManager {
	return &GUIManager{
		sessions: make(map[string]*activeGUISession),
		nextDisp: make(map[int64]int),
	}
}

func (m *GUIManager) allocateDisplay(userID int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.nextDisp[userID]
	if d < 100 || d > 950 {
		d = 100
	}
	m.nextDisp[userID] = d + 1
	return d
}

func (m *GUIManager) Put(s *activeGUISession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.ID] = s
}

func (m *GUIManager) Get(id string) (*activeGUISession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	return s, ok
}

func (m *GUIManager) Touch(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[id]; ok {
		s.LastSeen = time.Now()
	}
}

func (m *GUIManager) Delete(id string) (*activeGUISession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	return s, ok
}

func (m *GUIManager) ListForUser(userID int64) []*activeGUISession {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*activeGUISession
	for _, s := range m.sessions {
		if s.UserID == userID {
			out = append(out, s)
		}
	}
	return out
}

func (m *GUIManager) PopExpired(timeout time.Duration) []*activeGUISession {
	cutoff := time.Now().Add(-timeout)
	m.mu.Lock()
	defer m.mu.Unlock()
	var expired []*activeGUISession
	for id, s := range m.sessions {
		if s.LastSeen.Before(cutoff) {
			expired = append(expired, s)
			delete(m.sessions, id)
		}
	}
	return expired
}

// --- HTTP Handlers ---

func (s *Server) handleGUISessions(w http.ResponseWriter, r *http.Request, u *store.User) {
	list := s.gui.ListForUser(u.ID)
	type dto struct {
		incus.GUISession
		ProxyURL string `json:"proxy_url"`
	}
	out := make([]dto, 0, len(list))
	for _, item := range list {
		out = append(out, dto{GUISession: item.GUISession, ProxyURL: item.ProxyURL})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (s *Server) handleGUILaunch(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		PkgName string `json:"pkg_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2048)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	pkg := strings.ToLower(strings.TrimSpace(req.PkgName))
	if err := incus.ValidatePackageName(pkg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	app, err := s.store.GetStoreAppByPkg(pkg)
	if err != nil || app.Blocked || !app.IsGUI {
		writeErr(w, http.StatusForbidden, "Esta aplicación no está disponible como app gráfica")
		return
	}
	execCmd := strings.TrimSpace(app.ExecCmd)
	if execCmd == "" {
		execCmd = app.PkgName
	}
	if err := incus.ValidateExecCmd(execCmd); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	// Reuse existing live session for this user + package if already open.
	for _, existing := range s.gui.ListForUser(u.ID) {
		if existing.PkgName == pkg && existing.Running {
			s.gui.Touch(existing.ID)
			writeJSON(w, http.StatusOK, map[string]any{
				"session":   existing.GUISession,
				"proxy_url": existing.ProxyURL,
			})
			return
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	spec := s.userSpec(u)
	if err := s.backend.EnsureRunning(ctx, spec); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	disp := s.gui.allocateDisplay(u.ID)
	sess, err := s.backend.LaunchGUIApp(ctx, spec, pkg, execCmd, disp)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	proxyURL := "/gui/proxy/" + sess.ID + "/"
	s.gui.Put(&activeGUISession{
		GUISession: *sess,
		UserID:     u.ID,
		LastSeen:   time.Now(),
		ProxyURL:   proxyURL,
		Spec:       spec,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"session":   sess,
		"proxy_url": proxyURL,
	})
}

func (s *Server) handleGUIStop(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	id := strings.TrimSpace(req.SessionID)
	if id == "" {
		writeErr(w, http.StatusBadRequest, "Falta session_id")
		return
	}
	sess, ok := s.gui.Get(id)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if sess.UserID != u.ID {
		writeErr(w, http.StatusForbidden, "No tienes permiso sobre esta sesión gráfica")
		return
	}
	s.gui.Delete(id)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	_ = s.backend.StopGUI(ctx, sess.Spec, sess.Display)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleGUIProxy forwards HTTP and WebSocket traffic for an authenticated user's own Xpra display.
func (s *Server) handleGUIProxy(w http.ResponseWriter, r *http.Request, u *store.User) {
	id := r.PathValue("id")
	sess, ok := s.gui.Get(id)
	if !ok || !sess.Running {
		writeErr(w, http.StatusNotFound, "Sesión gráfica no activa")
		return
	}
	if sess.UserID != u.ID {
		writeErr(w, http.StatusForbidden, "Acceso denegado a esta sesión gráfica")
		return
	}
	s.gui.Touch(id)

	if sess.TargetURL == "" {
		// Mock mode does not run a live Xpra HTTP server; desktop UI renders a simulated preview.
		writeJSON(w, http.StatusOK, map[string]any{
			"mock":     true,
			"pkg_name": sess.PkgName,
			"display":  sess.Display,
		})
		return
	}

	target, err := url.Parse(sess.TargetURL)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Destino Xpra inválido")
		return
	}
	prefix := "/gui/proxy/" + id
	rp := httputil.NewSingleHostReverseProxy(target)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Path = strings.TrimPrefix(req.URL.Path, prefix)
		if req.URL.Path == "" {
			req.URL.Path = "/"
		}
		req.Host = target.Host
	}
	rp.ErrorHandler = func(rw http.ResponseWriter, _ *http.Request, err error) {
		log.Printf("[gui-proxy] %s error: %v", id, err)
		writeErr(rw, http.StatusBadGateway, "Xpra aún está iniciando o se cerró")
	}
	rp.ServeHTTP(w, r)
}
