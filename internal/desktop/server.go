package desktop

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/despachovault/vlatop/internal/auth"
	"github.com/despachovault/vlatop/internal/config"
	"github.com/despachovault/vlatop/internal/incus"
	"github.com/despachovault/vlatop/internal/store"
	"github.com/gorilla/websocket"
)

// Server wires HTTP routes, embedded frontend assets, auth, and container connections.
type Server struct {
	cfg      *config.Config
	store    *store.Store
	auth     *auth.Service
	backend  incus.Backend
	tracker  *IdleTracker
	gui      *GUIManager
	assets   embed.FS
	upgrader websocket.Upgrader
}

// NewServer constructs the desktop and /admin HTTP server.
func NewServer(cfg *config.Config, st *store.Store, authSvc *auth.Service, backend incus.Backend, assets embed.FS) *Server {
	s := &Server{
		cfg:     cfg,
		store:   st,
		auth:    authSvc,
		backend: backend,
		gui:     NewGUIManager(),
		assets:  assets,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
			CheckOrigin: func(r *http.Request) bool {
				origin := r.Header.Get("Origin")
				if origin == "" {
					return true
				}
				return strings.Contains(origin, r.Host)
			},
		},
	}
	s.tracker = NewIdleTracker(st, backend, cfg.ParseIdleTimeout(), s.CurrentDebianRelease)
	s.tracker.SetGUISweep(func(ctx context.Context) {
		for _, expired := range s.gui.PopExpired(guiIdleTimeout) {
			log.Printf("[gui-idle] stopping Xpra display :%d for %s", expired.Display, expired.Spec.Username)
			_ = s.backend.StopGUI(ctx, expired.Spec, expired.Display)
		}
	})
	return s
}

// Tracker returns the idle shutdown tracker so main can run it in the background.
func (s *Server) Tracker() *IdleTracker {
	return s.tracker
}

// CurrentDebianRelease returns the pinned Debian stable release (never changes unless admin updates it).
func (s *Server) CurrentDebianRelease() string {
	val, err := s.store.GetSetting(store.SettingDebianRelease)
	if err == nil && incus.IsStableCandidate(val) {
		return val
	}
	return "trixie"
}

func (s *Server) userSpec(u *store.User) incus.ContainerSpec {
	return incus.ContainerSpec{
		Name:          u.ContainerName,
		Username:      u.Username,
		DebianRelease: s.CurrentDebianRelease(),
		DiskGB:        u.DiskGB,
		MemoryMB:      u.MemoryMB,
		CPUs:          u.CPUs,
	}
}

// Handler returns the root HTTP handler with security headers.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Auth API (Users)
	mux.HandleFunc("POST /api/auth/login", s.handleUserLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleUserLogout)
	mux.HandleFunc("GET /api/auth/me", s.handleMe)

	// Container lifecycle API
	mux.HandleFunc("GET /api/system/status", s.requireUser(s.handleSystemStatus))
	mux.HandleFunc("POST /api/system/start", s.requireUser(s.handleSystemStart))
	mux.HandleFunc("POST /api/system/shutdown", s.requireUser(s.handleSystemShutdown))
	mux.HandleFunc("POST /api/system/heartbeat", s.requireUser(s.handleHeartbeat))

	// File explorer API (jailed to /home/<username>)
	mux.HandleFunc("GET /api/files", s.requireUser(s.handleListFiles))
	mux.HandleFunc("GET /api/files/read", s.requireUser(s.handleReadFile))
	mux.HandleFunc("POST /api/files/write", s.requireUser(s.handleWriteFile))
	mux.HandleFunc("GET /api/files/download", s.requireUser(s.handleDownloadFile))
	mux.HandleFunc("GET /api/files/preview", s.requireUser(s.handlePreviewFile))
	mux.HandleFunc("POST /api/files/upload", s.requireUser(s.handleUploadFile))
	mux.HandleFunc("POST /api/files/mkdir", s.requireUser(s.handleMkdir))
	mux.HandleFunc("POST /api/files/rename", s.requireUser(s.handleRename))
	mux.HandleFunc("POST /api/files/delete", s.requireUser(s.handleDeleteFile))

	// Terminal WebSocket
	mux.HandleFunc("GET /ws/terminal", s.requireUser(s.handleTerminalWS))

	// App Store API (User)
	mux.HandleFunc("GET /api/store/apps", s.requireUser(s.handleStoreApps))
	mux.HandleFunc("POST /api/store/install", s.requireUser(s.handleStoreInstall))
	mux.HandleFunc("POST /api/store/remove", s.requireUser(s.handleStoreRemove))
	mux.HandleFunc("GET /api/store/requests", s.requireUser(s.handleStoreListRequests))
	mux.HandleFunc("POST /api/store/requests", s.requireUser(s.handleStoreCreateRequest))

	// On-demand GUI apps (Xpra seamless + authenticated reverse proxy)
	mux.HandleFunc("GET /api/gui/sessions", s.requireUser(s.handleGUISessions))
	mux.HandleFunc("POST /api/gui/launch", s.requireUser(s.handleGUILaunch))
	mux.HandleFunc("POST /api/gui/stop", s.requireUser(s.handleGUIStop))
	mux.HandleFunc("/gui/proxy/{id}/", s.requireUser(s.handleGUIProxy))

	// Admin Auth & API (/admin uses CLI-generated 1-week token)
	mux.HandleFunc("POST /api/admin/auth", s.handleAdminLogin)
	mux.HandleFunc("POST /api/admin/logout", s.handleAdminLogout)
	mux.HandleFunc("GET /api/admin/me", s.handleAdminMe)
	mux.HandleFunc("GET /api/admin/overview", s.requireAdmin(s.handleAdminOverview))
	mux.HandleFunc("POST /api/admin/users", s.requireAdmin(s.handleAdminCreateUser))
	mux.HandleFunc("PATCH /api/admin/users/{id}", s.requireAdmin(s.handleAdminUpdateUser))
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.requireAdmin(s.handleAdminDeleteUser))
	mux.HandleFunc("POST /api/admin/users/{id}/power", s.requireAdmin(s.handleAdminUserPower))
	mux.HandleFunc("PATCH /api/admin/settings", s.requireAdmin(s.handleAdminUpdateSettings))
	mux.HandleFunc("POST /api/admin/tokens/{id}/revoke", s.requireAdmin(s.handleAdminRevokeToken))
	mux.HandleFunc("GET /api/admin/store", s.requireAdmin(s.handleAdminStoreOverview))
	mux.HandleFunc("POST /api/admin/store/apps", s.requireAdmin(s.handleAdminStoreAddApp))
	mux.HandleFunc("PATCH /api/admin/store/apps/{id}", s.requireAdmin(s.handleAdminStoreToggleApp))
	mux.HandleFunc("POST /api/admin/store/requests/{id}/review", s.requireAdmin(s.handleAdminStoreReviewRequest))
	mux.HandleFunc("DELETE /api/admin/store/repos/{id}", s.requireAdmin(s.handleAdminStoreRevokeRepo))

	// Embedded Web UI
	adminFS, _ := fs.Sub(s.assets, "web/admin")
	desktopFS, _ := fs.Sub(s.assets, "web/desktop")
	mux.Handle("GET /admin/", http.StripPrefix("/admin/", http.FileServer(http.FS(adminFS))))
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusFound)
	})
	mux.Handle("GET /", http.FileServer(http.FS(desktopFS)))

	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/gui/proxy/") || r.URL.Path == "/api/files/preview" {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type userHandler func(w http.ResponseWriter, r *http.Request, u *store.User)

func (s *Server) requireUser(next userHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.auth.CurrentUser(r)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "Sesión no válida")
			return
		}
		s.tracker.Touch(u.ID)
		next(w, r, u)
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.IsAdminAuthenticated(r) {
			writeErr(w, http.StatusUnauthorized, "Acceso de administrador requerido")
			return
		}
		next(w, r)
	}
}

// --- User Auth ---

func (s *Server) handleUserLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.AllowAuthAttempt(r) {
		writeErr(w, http.StatusTooManyRequests, "Demasiados intentos, espera un minuto")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	req.Username = strings.TrimSpace(strings.ToLower(req.Username))
	u, err := s.store.GetUserByUsername(req.Username)
	if err != nil || !auth.CheckPassword(u.PasswordHash, req.Password) {
		writeErr(w, http.StatusUnauthorized, "Usuario o contraseña incorrectos")
		return
	}
	if err := s.auth.StartUserSession(w, r, u.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "No se pudo crear la sesión")
		return
	}
	// Start the user's container on login.
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.backend.EnsureRunning(ctx, s.userSpec(u)); err != nil {
		log.Printf("[login] start container %s failed: %v", u.ContainerName, err)
	}
	s.tracker.Touch(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":   u,
		"debian": s.CurrentDebianRelease(),
	})
}

func (s *Server) handleUserLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w, r, auth.UserSessionCookie)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, err := s.auth.CurrentUser(r)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	s.tracker.Touch(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          u,
		"debian":        s.CurrentDebianRelease(),
		"mode":          s.backend.Mode(),
	})
}

// --- System Lifecycle ---

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request, u *store.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	st, err := s.backend.Status(ctx, s.userSpec(u))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       st,
		"debian":       s.CurrentDebianRelease(),
		"idle_minutes": int(s.tracker.GetTimeout().Minutes()),
		"active_ws":    s.tracker.ActiveConnections(u.ID),
	})
}

func (s *Server) handleSystemStart(w http.ResponseWriter, r *http.Request, u *store.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.backend.EnsureRunning(ctx, s.userSpec(u)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	st, _ := s.backend.Status(ctx, s.userSpec(u))
	writeJSON(w, http.StatusOK, map[string]any{"status": st})
}

func (s *Server) handleSystemShutdown(w http.ResponseWriter, r *http.Request, u *store.User) {
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	if err := s.backend.Stop(ctx, u.ContainerName); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.auth.ClearCookie(w, r, auth.UserSessionCookie)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.tracker.Touch(u.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ts": time.Now().Unix()})
}

// --- Files API (jailed to /home/<username>) ---

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request, u *store.User) {
	rel := r.URL.Query().Get("path")
	cleaned, err := incus.CleanRelPath(rel)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	spec := s.userSpec(u)
	_ = s.backend.EnsureRunning(ctx, spec)
	entries, err := s.backend.ListDir(ctx, spec, cleaned)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if entries == nil {
		entries = []incus.FileEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    cleaned,
		"entries": entries,
	})
}

func (s *Server) handleReadFile(w http.ResponseWriter, r *http.Request, u *store.User) {
	rel := r.URL.Query().Get("path")
	cleaned, err := incus.CleanRelPath(rel)
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	data, err := s.backend.ReadFile(ctx, s.userSpec(u), cleaned)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if len(data) > 2*1024*1024 {
		writeErr(w, http.StatusRequestEntityTooLarge, "Archivo demasiado grande para el editor (>2 MB)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    cleaned,
		"name":    path.Base(cleaned),
		"content": string(data),
	})
}

func (s *Server) handleWriteFile(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	cleaned, err := incus.CleanRelPath(req.Path)
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.backend.WriteFile(ctx, s.userSpec(u), cleaned, []byte(req.Content)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": cleaned})
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request, u *store.User) {
	cleaned, err := incus.CleanRelPath(r.URL.Query().Get("path"))
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	data, err := s.backend.ReadFile(ctx, s.userSpec(u), cleaned)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	name := path.Base(cleaned)
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(name, `"`, "")+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handlePreviewFile(w http.ResponseWriter, r *http.Request, u *store.User) {
	cleaned, err := incus.CleanRelPath(r.URL.Query().Get("path"))
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ext := strings.ToLower(path.Ext(cleaned))
	var mime string
	switch ext {
	case ".png":
		mime = "image/png"
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".gif":
		mime = "image/gif"
	case ".webp":
		mime = "image/webp"
	case ".pdf":
		mime = "application/pdf"
	default:
		mime = "text/plain; charset=utf-8"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	data, err := s.backend.ReadFile(ctx, s.userSpec(u), cleaned)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", "inline")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request, u *store.User) {
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes)
	if err := r.ParseMultipartForm(s.cfg.MaxUploadBytes); err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "Archivo demasiado grande")
		return
	}
	dir, err := incus.CleanRelPath(r.FormValue("dir"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Carpeta destino no válida")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Falta el archivo")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	target := path.Base(header.Filename)
	if dir != "" {
		target = path.Join(dir, target)
	}
	cleaned, err := incus.CleanRelPath(target)
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Nombre de archivo inválido")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.backend.WriteFile(ctx, s.userSpec(u), cleaned, data); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": cleaned})
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	cleaned, err := incus.CleanRelPath(req.Path)
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.backend.Mkdir(ctx, s.userSpec(u), cleaned); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		OldPath string `json:"old_path"`
		NewPath string `json:"new_path"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	oldClean, err1 := incus.CleanRelPath(req.OldPath)
	newClean, err2 := incus.CleanRelPath(req.NewPath)
	if err1 != nil || err2 != nil || oldClean == "" || newClean == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.backend.Rename(ctx, s.userSpec(u), oldClean, newClean); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	cleaned, err := incus.CleanRelPath(req.Path)
	if err != nil || cleaned == "" {
		writeErr(w, http.StatusBadRequest, "Ruta no válida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.backend.DeletePath(ctx, s.userSpec(u), cleaned); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- WebSocket Terminal ---

func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request, u *store.User) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	spec := s.userSpec(u)
	if err := s.backend.EnsureRunning(ctx, spec); err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\nError iniciando contenedor: "+err.Error()+"\r\n"))
		return
	}
	term, err := s.backend.OpenTerminal(ctx, spec, 100, 30)
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte("\r\nError abriendo terminal: "+err.Error()+"\r\n"))
		return
	}
	defer term.Close()

	s.tracker.AddWS(u.ID)
	defer s.tracker.RemoveWS(u.ID)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				if wErr := conn.WriteMessage(websocket.TextMessage, buf[:n]); wErr != nil {
					cancel()
					return
				}
			}
			if err != nil {
				cancel()
				return
			}
		}
	}()

	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		s.tracker.Touch(u.ID)
		if len(msg) > 0 && msg[0] == '{' {
			var ctrl struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(msg, &ctrl) == nil && ctrl.Type == "resize" && ctrl.Cols > 1 && ctrl.Rows > 1 {
				_ = term.Resize(ctrl.Cols, ctrl.Rows)
				continue
			}
		}
		if _, err := term.Write(msg); err != nil {
			return
		}
	}
}

// --- Admin Auth & API (/admin) ---

func (s *Server) handleAdminLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.AllowAuthAttempt(r) {
		writeErr(w, http.StatusTooManyRequests, "Demasiados intentos, espera un minuto")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	tok, err := s.auth.VerifyAdminToken(req.Token)
	if err != nil {
		if errors.Is(err, auth.ErrTokenExpired) {
			writeErr(w, http.StatusUnauthorized, "Token caducado o revocado")
			return
		}
		writeErr(w, http.StatusUnauthorized, "Token inválido")
		return
	}
	if err := s.auth.StartAdminSession(w, r, tok); err != nil {
		writeErr(w, http.StatusInternalServerError, "Error iniciando sesión admin")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"label":      tok.Label,
		"expires_at": tok.ExpiresAt,
	})
}

func (s *Server) handleAdminLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w, r, auth.AdminSessionCookie)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAdminMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"authenticated": s.auth.IsAdminAuthenticated(r),
	})
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	type userRow struct {
		store.User
		Status   incus.ContainerStatus `json:"status"`
		ActiveWS int                   `json:"active_ws"`
	}
	rows := make([]userRow, 0, len(users))
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	for _, u := range users {
		st, _ := s.backend.Status(ctx, s.userSpec(&u))
		rows = append(rows, userRow{
			User:     u,
			Status:   st,
			ActiveWS: s.tracker.ActiveConnections(u.ID),
		})
	}
	tokens, _ := s.store.ListAdminTokens()
	if tokens == nil {
		tokens = []store.AdminToken{}
	}
	choices, _ := s.backend.ListAvailableDebian(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":              s.backend.Mode(),
		"debian_release":    s.CurrentDebianRelease(),
		"debian_choices":    choices,
		"storage_driver":    s.cfg.Incus.StorageDriver,
		"storage_pool":      s.cfg.Incus.StoragePool,
		"default_disk_gb":   s.cfg.Incus.DefaultDiskGB,
		"default_memory_mb": s.cfg.Incus.DefaultMemoryMB,
		"default_cpus":      s.cfg.Incus.DefaultCPUs,
		"idle_minutes":      int(s.tracker.GetTimeout().Minutes()),
		"users":             rows,
		"tokens":            tokens,
	})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		DiskGB      int    `json:"disk_gb"`
		MemoryMB    int    `json:"memory_mb"`
		CPUs        int    `json:"cpus"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	req.Username = strings.TrimSpace(strings.ToLower(req.Username))
	if err := auth.ValidateUsername(req.Username); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Username
	}
	if req.DiskGB <= 0 {
		req.DiskGB = s.cfg.Incus.DefaultDiskGB
	}
	if req.MemoryMB <= 0 {
		req.MemoryMB = s.cfg.Incus.DefaultMemoryMB
	}
	if req.CPUs <= 0 {
		req.CPUs = s.cfg.Incus.DefaultCPUs
	}
	u := &store.User{
		Username:      req.Username,
		DisplayName:   req.DisplayName,
		PasswordHash:  hash,
		DiskGB:        req.DiskGB,
		MemoryMB:      req.MemoryMB,
		CPUs:          req.CPUs,
		ContainerName: auth.ContainerName(req.Username),
	}
	if err := s.store.CreateUser(u); err != nil {
		writeErr(w, http.StatusConflict, "El usuario ya existe o error en BD")
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	u, err := s.store.GetUserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "Usuario no encontrado")
		return
	}
	var req struct {
		DiskGB   int    `json:"disk_gb"`
		MemoryMB int    `json:"memory_mb"`
		CPUs     int    `json:"cpus"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	if req.DiskGB > 0 || req.MemoryMB > 0 || req.CPUs > 0 {
		disk := u.DiskGB
		mem := u.MemoryMB
		cpus := u.CPUs
		if req.DiskGB > 0 {
			disk = req.DiskGB
		}
		if req.MemoryMB > 0 {
			mem = req.MemoryMB
		}
		if req.CPUs > 0 {
			cpus = req.CPUs
		}
		if err := s.store.UpdateUserLimits(id, disk, mem, cpus); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		u.DiskGB, u.MemoryMB, u.CPUs = disk, mem, cpus
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		_ = s.backend.ApplyLimits(ctx, s.userSpec(u))
	}
	if req.Password != "" {
		hash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.store.UpdateUserPassword(id, hash); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	u, err := s.store.GetUserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "Usuario no encontrado")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	_ = s.backend.Delete(ctx, s.userSpec(u))
	if err := s.store.DeleteUser(id); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAdminUserPower(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	u, err := s.store.GetUserByID(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "Usuario no encontrado")
		return
	}
	var req struct {
		Action string `json:"action"` // "start" or "stop"
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	switch req.Action {
	case "start":
		err = s.backend.EnsureRunning(ctx, s.userSpec(u))
		if err == nil {
			s.tracker.Touch(u.ID)
		}
	case "stop":
		err = s.backend.Stop(ctx, u.ContainerName)
	default:
		writeErr(w, http.StatusBadRequest, "Acción inválida (usa start o stop)")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	st, _ := s.backend.Status(ctx, s.userSpec(u))
	writeJSON(w, http.StatusOK, map[string]any{"status": st})
}

func (s *Server) handleAdminUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DebianRelease string `json:"debian_release"`
		IdleMinutes   int    `json:"idle_minutes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	if req.DebianRelease != "" {
		rel := strings.ToLower(strings.TrimSpace(req.DebianRelease))
		if err := incus.ValidateDebianRelease(rel); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.store.SetSetting(store.SettingDebianRelease, rel); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.IdleMinutes >= 5 && req.IdleMinutes <= 1440 {
		s.tracker.SetTimeout(time.Duration(req.IdleMinutes) * time.Minute)
		_ = s.store.SetSetting(store.SettingIdleMinutes, strconv.Itoa(req.IdleMinutes))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"debian_release": s.CurrentDebianRelease(),
		"idle_minutes":   int(s.tracker.GetTimeout().Minutes()),
	})
}

func (s *Server) handleAdminRevokeToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	if err := s.store.RevokeAdminToken(id); err != nil {
		writeErr(w, http.StatusNotFound, "Token no encontrado o ya revocado")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
