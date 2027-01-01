package desktop

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/despachovault/vlatop/internal/incus"
	"github.com/despachovault/vlatop/internal/store"
)

// --- User App Store API ---

func (s *Server) handleStoreApps(w http.ResponseWriter, r *http.Request, u *store.User) {
	apps, err := s.store.ListStoreApps(u.ID, false)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	cat := strings.TrimSpace(r.URL.Query().Get("category"))
	filtered := make([]store.StoreApp, 0, len(apps))
	for _, a := range apps {
		if cat != "" && cat != "Todo" {
			if cat == "Instaladas" && !a.Installed {
				continue
			} else if cat != "Instaladas" && !strings.EqualFold(a.Category, cat) {
				continue
			}
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(a.DisplayName), q) &&
				!strings.Contains(strings.ToLower(a.PkgName), q) &&
				!strings.Contains(strings.ToLower(a.Description), q) {
				continue
			}
		}
		filtered = append(filtered, a)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apps": filtered,
	})
}

func (s *Server) handleStoreInstall(w http.ResponseWriter, r *http.Request, u *store.User) {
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
	if err != nil || app.Blocked {
		writeErr(w, http.StatusForbidden, "Esta aplicación no está autorizada en la tienda")
		return
	}
	var src *incus.AptSource
	if app.SourceRepoID != nil {
		repo, err := s.store.GetAptRepo(*app.SourceRepoID)
		if err != nil || repo.Status != "active" {
			writeErr(w, http.StatusForbidden, "El repositorio APT de esta app fue revocado")
			return
		}
		src = &incus.AptSource{
			ID:         repo.ID,
			Name:       repo.Name,
			RepoURL:    repo.RepoURL,
			Suite:      repo.Suite,
			Components: repo.Components,
			GPGKeyURL:  repo.GPGKeyURL,
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	spec := s.userSpec(u)
	if err := s.backend.EnsureRunning(ctx, spec); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.backend.InstallPackage(ctx, spec, pkg, src); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.SetUserAppInstalled(u.ID, pkg, true)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pkg_name": pkg, "installed": true})
}

func (s *Server) handleStoreRemove(w http.ResponseWriter, r *http.Request, u *store.User) {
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
	if _, err := s.store.GetStoreAppByPkg(pkg); err != nil {
		writeErr(w, http.StatusForbidden, "Paquete no gestionado por la tienda")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	spec := s.userSpec(u)
	if err := s.backend.EnsureRunning(ctx, spec); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.backend.RemovePackage(ctx, spec, pkg); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.store.SetUserAppInstalled(u.ID, pkg, false)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pkg_name": pkg, "installed": false})
}

func (s *Server) handleStoreListRequests(w http.ResponseWriter, r *http.Request, u *store.User) {
	reqs, err := s.store.ListAptRequests(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if reqs == nil {
		reqs = []store.AptRequest{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": reqs})
}

func (s *Server) handleStoreCreateRequest(w http.ResponseWriter, r *http.Request, u *store.User) {
	var req struct {
		AppName string `json:"app_name"`
		PkgHint string `json:"pkg_hint"`
		RepoURL string `json:"repo_url"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	req.AppName = strings.TrimSpace(req.AppName)
	req.PkgHint = strings.ToLower(strings.TrimSpace(req.PkgHint))
	req.RepoURL = strings.TrimSpace(req.RepoURL)
	req.Note = strings.TrimSpace(req.Note)
	if req.AppName == "" {
		writeErr(w, http.StatusBadRequest, "Indica el nombre de la aplicación")
		return
	}
	if req.PkgHint != "" {
		if err := incus.ValidatePackageName(req.PkgHint); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.RepoURL != "" {
		if err := incus.ValidateHTTPSURL(req.RepoURL); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if req.RepoURL == "" && req.PkgHint == "" {
		writeErr(w, http.StatusBadRequest, "Indica un enlace APT (https://...) o un nombre de paquete Debian")
		return
	}
	rec := &store.AptRequest{
		UserID:  u.ID,
		AppName: req.AppName,
		PkgHint: req.PkgHint,
		RepoURL: req.RepoURL,
		Note:    req.Note,
	}
	if err := s.store.CreateAptRequest(rec); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

// --- Admin App Store API (/admin) ---

func (s *Server) handleAdminStoreOverview(w http.ResponseWriter, r *http.Request) {
	apps, err := s.store.ListStoreApps(0, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	repos, err := s.store.ListAptRepos()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	reqs, err := s.store.ListAptRequests(0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if apps == nil {
		apps = []store.StoreApp{}
	}
	if repos == nil {
		repos = []store.AptRepo{}
	}
	if reqs == nil {
		reqs = []store.AptRequest{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apps":     apps,
		"repos":    repos,
		"requests": reqs,
	})
}

func (s *Server) handleAdminStoreAddApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PkgName     string `json:"pkg_name"`
		DisplayName string `json:"display_name"`
		Description string `json:"description"`
		Category    string `json:"category"`
		Icon        string `json:"icon"`
		IsGUI       bool   `json:"is_gui"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	pkg := strings.ToLower(strings.TrimSpace(req.PkgName))
	if err := incus.ValidatePackageName(pkg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		req.DisplayName = pkg
	}
	app := &store.StoreApp{
		PkgName:     pkg,
		DisplayName: strings.TrimSpace(req.DisplayName),
		Description: strings.TrimSpace(req.Description),
		Category:    strings.TrimSpace(req.Category),
		Icon:        strings.TrimSpace(req.Icon),
		IsGUI:       req.IsGUI,
	}
	if err := s.store.UpsertStoreApp(app); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, app)
}

func (s *Server) handleAdminStoreToggleApp(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	var req struct {
		Blocked bool `json:"blocked"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	if err := s.store.SetStoreAppBlocked(id, req.Blocked); err != nil {
		writeErr(w, http.StatusNotFound, "App no encontrada")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "blocked": req.Blocked})
}

func (s *Server) handleAdminStoreReviewRequest(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	orig, err := s.store.GetAptRequest(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "Solicitud no encontrada")
		return
	}
	var req struct {
		Action     string `json:"action"` // "approve" or "reject"
		AdminNote  string `json:"admin_note"`
		PkgName    string `json:"pkg_name"`
		Category   string `json:"category"`
		Icon       string `json:"icon"`
		Suite      string `json:"suite"`
		Components string `json:"components"`
		GPGKeyURL  string `json:"gpg_key_url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "Petición inválida")
		return
	}
	switch req.Action {
	case "reject":
		if err := s.store.ReviewAptRequest(id, "rejected", strings.TrimSpace(req.AdminNote)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return

	case "approve":
		pkg := strings.ToLower(strings.TrimSpace(req.PkgName))
		if pkg == "" {
			pkg = orig.PkgHint
		}
		if pkg != "" {
			if err := incus.ValidatePackageName(pkg); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		var repoID *int64
		if orig.RepoURL != "" {
			if err := incus.ValidateHTTPSURL(orig.RepoURL); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			gpg := strings.TrimSpace(req.GPGKeyURL)
			if gpg != "" {
				if err := incus.ValidateHTTPSURL(gpg); err != nil {
					writeErr(w, http.StatusBadRequest, "URL GPG inválida (solo https://)")
					return
				}
			}
			suite := strings.TrimSpace(req.Suite)
			if suite == "" {
				suite = s.CurrentDebianRelease()
			}
			comps := strings.TrimSpace(req.Components)
			if comps == "" {
				comps = "main"
			}
			repo := &store.AptRepo{
				Name:       orig.AppName,
				RepoURL:    orig.RepoURL,
				Suite:      suite,
				Components: comps,
				GPGKeyURL:  gpg,
			}
			if err := s.store.CreateAptRepo(repo); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			v := repo.ID
			repoID = &v
		}
		if pkg != "" {
			app := &store.StoreApp{
				PkgName:      pkg,
				DisplayName:  orig.AppName,
				Description:  orig.Note,
				Category:     strings.TrimSpace(req.Category),
				Icon:         strings.TrimSpace(req.Icon),
				SourceRepoID: repoID,
			}
			if app.Description == "" {
				app.Description = "Autorizada por el administrador."
			}
			if err := s.store.UpsertStoreApp(app); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
		if err := s.store.ReviewAptRequest(id, "approved", strings.TrimSpace(req.AdminNote)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return

	default:
		writeErr(w, http.StatusBadRequest, "Acción inválida (usa approve o reject)")
	}
}

func (s *Server) handleAdminStoreRevokeRepo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "ID inválido")
		return
	}
	if err := s.store.RevokeAptRepo(id); err != nil {
		writeErr(w, http.StatusNotFound, "Repositorio no encontrado")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
