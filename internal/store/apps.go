package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// StoreApp represents a curated or approved APT package available in the App Store.
type StoreApp struct {
	ID           int64  `json:"id"`
	PkgName      string `json:"pkg_name"`
	DisplayName  string `json:"display_name"`
	Description  string `json:"description"`
	Category     string `json:"category"`
	Icon         string `json:"icon"`
	IsGUI        bool   `json:"is_gui"`
	ExecCmd      string `json:"exec_cmd,omitempty"`
	SourceRepoID *int64 `json:"source_repo_id,omitempty"`
	Blocked      bool   `json:"blocked"`
	Installed    bool   `json:"installed"`
	CreatedAt    int64  `json:"created_at"`
}

// AptRepo represents an admin-approved external Debian APT repository.
type AptRepo struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	RepoURL    string `json:"repo_url"`
	Suite      string `json:"suite"`
	Components string `json:"components"`
	GPGKeyURL  string `json:"gpg_key_url"`
	Status     string `json:"status"` // "active" or "revoked"
	ApprovedAt int64  `json:"approved_at"`
}

// AptRequest represents a user's request to authorize an external APT repo or package.
type AptRequest struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	Username   string `json:"username,omitempty"`
	AppName    string `json:"app_name"`
	PkgHint    string `json:"pkg_hint"`
	RepoURL    string `json:"repo_url"`
	Note       string `json:"note"`
	Status     string `json:"status"` // "pending", "approved", "rejected"
	AdminNote  string `json:"admin_note"`
	CreatedAt  int64  `json:"created_at"`
	ReviewedAt int64  `json:"reviewed_at"`
}

func (s *Store) migrateStore() error {
	schema := `
CREATE TABLE IF NOT EXISTS apt_repos (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	repo_url TEXT NOT NULL,
	suite TEXT NOT NULL DEFAULT 'stable',
	components TEXT NOT NULL DEFAULT 'main',
	gpg_key_url TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	approved_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS store_apps (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pkg_name TEXT UNIQUE NOT NULL,
	display_name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'Utilidades',
	icon TEXT NOT NULL DEFAULT '📦',
	is_gui INTEGER NOT NULL DEFAULT 0,
	exec_cmd TEXT NOT NULL DEFAULT '',
	source_repo_id INTEGER,
	blocked INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	FOREIGN KEY(source_repo_id) REFERENCES apt_repos(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS apt_requests (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	app_name TEXT NOT NULL,
	pkg_hint TEXT NOT NULL DEFAULT '',
	repo_url TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	admin_note TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	reviewed_at INTEGER NOT NULL DEFAULT 0,
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS user_apps (
	user_id INTEGER NOT NULL,
	pkg_name TEXT NOT NULL,
	installed_at INTEGER NOT NULL,
	PRIMARY KEY(user_id, pkg_name),
	FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Safe migration for databases created before Phase 3.
	_, _ = s.db.Exec(`ALTER TABLE store_apps ADD COLUMN exec_cmd TEXT NOT NULL DEFAULT ''`)
	if err := s.seedDefaultStoreApps(); err != nil {
		return err
	}
	return s.backfillGUIExecCmds()
}

func (s *Store) backfillGUIExecCmds() error {
	cmds := map[string]string{
		"libreoffice": "libreoffice",
		"evince":      "evince",
		"geany":       "geany",
		"vlc":         "vlc",
		"firefox-esr": "firefox-esr",
	}
	for pkg, cmd := range cmds {
		if _, err := s.db.Exec(`UPDATE store_apps SET exec_cmd = ? WHERE pkg_name = ? AND (exec_cmd = '' OR exec_cmd IS NULL)`, cmd, pkg); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) seedDefaultStoreApps() error {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM store_apps`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	now := time.Now().Unix()
	defaults := []StoreApp{
		{PkgName: "libreoffice", DisplayName: "LibreOffice", Description: "Suite ofimática completa: Writer, Calc e Impress.", Category: "Ofimática", Icon: "📘", IsGUI: true},
		{PkgName: "evince", DisplayName: "Evince (PDF)", Description: "Visor ligero de documentos PDF y PostScript.", Category: "Ofimática", Icon: "📄", IsGUI: true},
		{PkgName: "geany", DisplayName: "Geany", Description: "Editor de texto e IDE ultraligero.", Category: "Ofimática", Icon: "✏️", IsGUI: true},
		{PkgName: "htop", DisplayName: "htop", Description: "Monitor interactivo de procesos y memoria en terminal.", Category: "Utilidades", Icon: "📊", IsGUI: false},
		{PkgName: "btop", DisplayName: "btop", Description: "Monitor de recursos moderno con gráficos en consola.", Category: "Utilidades", Icon: "📈", IsGUI: false},
		{PkgName: "mc", DisplayName: "Midnight Commander", Description: "Gestor de archivos clásico de doble panel.", Category: "Utilidades", Icon: "🗂️", IsGUI: false},
		{PkgName: "unzip", DisplayName: "unzip", Description: "Descompresor rápido de archivos ZIP.", Category: "Utilidades", Icon: "🗜️", IsGUI: false},
		{PkgName: "p7zip-full", DisplayName: "7-Zip", Description: "Compresión y extracción de archivos 7z, rar y tar.", Category: "Utilidades", Icon: "📦", IsGUI: false},
		{PkgName: "jq", DisplayName: "jq", Description: "Procesador y formateador JSON desde línea de comandos.", Category: "Utilidades", Icon: "🧩", IsGUI: false},
		{PkgName: "tree", DisplayName: "tree", Description: "Muestra directorios en forma de árbol.", Category: "Utilidades", Icon: "🌳", IsGUI: false},
		{PkgName: "git", DisplayName: "Git", Description: "Control de versiones distribuido.", Category: "Desarrollo", Icon: "🔀", IsGUI: false},
		{PkgName: "python3", DisplayName: "Python 3", Description: "Intérprete de Python para scripts y automatización.", Category: "Desarrollo", Icon: "🐍", IsGUI: false},
		{PkgName: "python3-venv", DisplayName: "Python venv", Description: "Entornos virtuales aislados para Python.", Category: "Desarrollo", Icon: "🧪", IsGUI: false},
		{PkgName: "golang", DisplayName: "Go", Description: "Compilador y herramientas del lenguaje Go.", Category: "Desarrollo", Icon: "🐹", IsGUI: false},
		{PkgName: "nodejs", DisplayName: "Node.js", Description: "Entorno de ejecución JavaScript del lado servidor.", Category: "Desarrollo", Icon: "🟢", IsGUI: false},
		{PkgName: "tmux", DisplayName: "tmux", Description: "Multiplexor de terminal para sesiones persistentes.", Category: "Desarrollo", Icon: "🖥️", IsGUI: false},
		{PkgName: "vim", DisplayName: "Vim", Description: "Editor modal potente en terminal.", Category: "Desarrollo", Icon: "⌨️", IsGUI: false},
		{PkgName: "ffmpeg", DisplayName: "FFmpeg", Description: "Herramienta universal de audio y vídeo.", Category: "Multimedia", Icon: "🎬", IsGUI: false},
		{PkgName: "imagemagick", DisplayName: "ImageMagick", Description: "Conversión y edición de imágenes por CLI.", Category: "Multimedia", Icon: "🖼️", IsGUI: false},
		{PkgName: "vlc", DisplayName: "VLC", Description: "Reproductor multimedia versátil.", Category: "Multimedia", Icon: "🎞️", IsGUI: true},
		{PkgName: "firefox-esr", DisplayName: "Firefox ESR", Description: "Navegador web estable de Mozilla.", Category: "Internet", Icon: "🦊", IsGUI: true},
		{PkgName: "curl", DisplayName: "cURL", Description: "Cliente HTTP/HTTPS ligero para consola.", Category: "Internet", Icon: "🌐", IsGUI: false},
		{PkgName: "rsync", DisplayName: "rsync", Description: "Sincronización rápida y eficiente de archivos.", Category: "Internet", Icon: "🔄", IsGUI: false},
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`
INSERT OR IGNORE INTO store_apps(pkg_name, display_name, description, category, icon, is_gui, source_repo_id, blocked, created_at)
VALUES(?, ?, ?, ?, ?, ?, NULL, 0, ?)
`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, a := range defaults {
		gui := 0
		if a.IsGUI {
			gui = 1
		}
		if _, err := stmt.Exec(a.PkgName, a.DisplayName, a.Description, a.Category, a.Icon, gui, now); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ListStoreApps lists apps, optionally filtered to only unblocked apps and enriched with installed flags for userID.
func (s *Store) ListStoreApps(userID int64, includeBlocked bool) ([]StoreApp, error) {
	query := `
SELECT a.id, a.pkg_name, a.display_name, a.description, a.category, a.icon, a.is_gui, a.exec_cmd, a.source_repo_id, a.blocked, a.created_at,
       CASE WHEN ua.pkg_name IS NOT NULL THEN 1 ELSE 0 END AS installed
FROM store_apps a
LEFT JOIN user_apps ua ON ua.pkg_name = a.pkg_name AND ua.user_id = ?
`
	if !includeBlocked {
		query += `WHERE a.blocked = 0 `
	}
	query += `ORDER BY a.category ASC, a.display_name ASC`

	rows, err := s.db.Query(query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []StoreApp
	for rows.Next() {
		var a StoreApp
		var isGUI, blocked, installed int
		var repoID sql.NullInt64
		if err := rows.Scan(&a.ID, &a.PkgName, &a.DisplayName, &a.Description, &a.Category, &a.Icon, &isGUI, &a.ExecCmd, &repoID, &blocked, &a.CreatedAt, &installed); err != nil {
			return nil, err
		}
		a.IsGUI = isGUI == 1
		a.Blocked = blocked == 1
		a.Installed = installed == 1
		if repoID.Valid {
			v := repoID.Int64
			a.SourceRepoID = &v
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetStoreAppByPkg returns a store app by Debian package name.
func (s *Store) GetStoreAppByPkg(pkgName string) (*StoreApp, error) {
	var a StoreApp
	var isGUI, blocked int
	var repoID sql.NullInt64
	err := s.db.QueryRow(`
SELECT id, pkg_name, display_name, description, category, icon, is_gui, exec_cmd, source_repo_id, blocked, created_at
FROM store_apps WHERE pkg_name = ?
`, pkgName).Scan(&a.ID, &a.PkgName, &a.DisplayName, &a.Description, &a.Category, &a.Icon, &isGUI, &a.ExecCmd, &repoID, &blocked, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.IsGUI = isGUI == 1
	a.Blocked = blocked == 1
	if repoID.Valid {
		v := repoID.Int64
		a.SourceRepoID = &v
	}
	return &a, nil
}

// UpsertStoreApp adds or updates an approved app in the catalog.
func (s *Store) UpsertStoreApp(a *StoreApp) error {
	now := time.Now().Unix()
	isGUI := 0
	if a.IsGUI {
		isGUI = 1
	}
	if strings.TrimSpace(a.Icon) == "" {
		a.Icon = "📦"
	}
	if strings.TrimSpace(a.Category) == "" {
		a.Category = "Utilidades"
	}
	execCmd := strings.TrimSpace(a.ExecCmd)
	if execCmd == "" && a.IsGUI {
		execCmd = a.PkgName
	}
	var repoID any
	if a.SourceRepoID != nil {
		repoID = *a.SourceRepoID
	}
	res, err := s.db.Exec(`
INSERT INTO store_apps(pkg_name, display_name, description, category, icon, is_gui, exec_cmd, source_repo_id, blocked, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, 0, ?)
ON CONFLICT(pkg_name) DO UPDATE SET
	display_name = excluded.display_name,
	description = excluded.description,
	category = excluded.category,
	icon = excluded.icon,
	is_gui = excluded.is_gui,
	exec_cmd = excluded.exec_cmd,
	source_repo_id = excluded.source_repo_id,
	blocked = 0
`, a.PkgName, a.DisplayName, a.Description, a.Category, a.Icon, isGUI, execCmd, repoID, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	if id > 0 {
		a.ID = id
	}
	a.CreatedAt = now
	return nil
}

// SetStoreAppBlocked updates whether an app is blocked from installation.
func (s *Store) SetStoreAppBlocked(id int64, blocked bool) error {
	val := 0
	if blocked {
		val = 1
	}
	res, err := s.db.Exec(`UPDATE store_apps SET blocked = ? WHERE id = ?`, val, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserAppInstalled marks a package installed or uninstalled for a user.
func (s *Store) SetUserAppInstalled(userID int64, pkgName string, installed bool) error {
	if installed {
		_, err := s.db.Exec(`
INSERT INTO user_apps(user_id, pkg_name, installed_at) VALUES(?, ?, ?)
ON CONFLICT(user_id, pkg_name) DO UPDATE SET installed_at = excluded.installed_at
`, userID, pkgName, time.Now().Unix())
		return err
	}
	_, err := s.db.Exec(`DELETE FROM user_apps WHERE user_id = ? AND pkg_name = ?`, userID, pkgName)
	return err
}

// CreateAptRepo stores a newly approved external APT repository.
func (s *Store) CreateAptRepo(r *AptRepo) error {
	now := time.Now().Unix()
	if strings.TrimSpace(r.Suite) == "" {
		r.Suite = "stable"
	}
	if strings.TrimSpace(r.Components) == "" {
		r.Components = "main"
	}
	res, err := s.db.Exec(`
INSERT INTO apt_repos(name, repo_url, suite, components, gpg_key_url, status, approved_at)
VALUES(?, ?, ?, ?, ?, 'active', ?)
`, r.Name, r.RepoURL, r.Suite, r.Components, r.GPGKeyURL, now)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err == nil {
		r.ID = id
	}
	r.Status = "active"
	r.ApprovedAt = now
	return nil
}

// GetAptRepo returns an external APT repository by ID.
func (s *Store) GetAptRepo(id int64) (*AptRepo, error) {
	r := &AptRepo{}
	err := s.db.QueryRow(`
SELECT id, name, repo_url, suite, components, gpg_key_url, status, approved_at
FROM apt_repos WHERE id = ?
`, id).Scan(&r.ID, &r.Name, &r.RepoURL, &r.Suite, &r.Components, &r.GPGKeyURL, &r.Status, &r.ApprovedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// ListAptRepos returns all external APT repositories.
func (s *Store) ListAptRepos() ([]AptRepo, error) {
	rows, err := s.db.Query(`
SELECT id, name, repo_url, suite, components, gpg_key_url, status, approved_at
FROM apt_repos ORDER BY id DESC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AptRepo
	for rows.Next() {
		var r AptRepo
		if err := rows.Scan(&r.ID, &r.Name, &r.RepoURL, &r.Suite, &r.Components, &r.GPGKeyURL, &r.Status, &r.ApprovedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RevokeAptRepo marks an external APT repository as revoked and blocks its apps.
func (s *Store) RevokeAptRepo(id int64) error {
	res, err := s.db.Exec(`UPDATE apt_repos SET status = 'revoked' WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`UPDATE store_apps SET blocked = 1 WHERE source_repo_id = ?`, id)
	return nil
}

// CreateAptRequest creates a pending APT request submitted by a user.
func (s *Store) CreateAptRequest(req *AptRequest) error {
	now := time.Now().Unix()
	res, err := s.db.Exec(`
INSERT INTO apt_requests(user_id, app_name, pkg_hint, repo_url, note, status, admin_note, created_at, reviewed_at)
VALUES(?, ?, ?, ?, ?, 'pending', '', ?, 0)
`, req.UserID, req.AppName, req.PkgHint, req.RepoURL, req.Note, now)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	req.ID = id
	req.Status = "pending"
	req.CreatedAt = now
	return nil
}

// GetAptRequest returns a request by ID.
func (s *Store) GetAptRequest(id int64) (*AptRequest, error) {
	r := &AptRequest{}
	err := s.db.QueryRow(`
SELECT r.id, r.user_id, u.username, r.app_name, r.pkg_hint, r.repo_url, r.note, r.status, r.admin_note, r.created_at, r.reviewed_at
FROM apt_requests r
JOIN users u ON u.id = r.user_id
WHERE r.id = ?
`, id).Scan(&r.ID, &r.UserID, &r.Username, &r.AppName, &r.PkgHint, &r.RepoURL, &r.Note, &r.Status, &r.AdminNote, &r.CreatedAt, &r.ReviewedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// ListAptRequests returns requests for one user (userID > 0) or all requests (userID == 0).
func (s *Store) ListAptRequests(userID int64) ([]AptRequest, error) {
	query := `
SELECT r.id, r.user_id, u.username, r.app_name, r.pkg_hint, r.repo_url, r.note, r.status, r.admin_note, r.created_at, r.reviewed_at
FROM apt_requests r
JOIN users u ON u.id = r.user_id
`
	var rows *sql.Rows
	var err error
	if userID > 0 {
		query += `WHERE r.user_id = ? ORDER BY r.id DESC`
		rows, err = s.db.Query(query, userID)
	} else {
		query += `ORDER BY CASE r.status WHEN 'pending' THEN 0 ELSE 1 END, r.id DESC`
		rows, err = s.db.Query(query)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AptRequest
	for rows.Next() {
		var r AptRequest
		if err := rows.Scan(&r.ID, &r.UserID, &r.Username, &r.AppName, &r.PkgHint, &r.RepoURL, &r.Note, &r.Status, &r.AdminNote, &r.CreatedAt, &r.ReviewedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReviewAptRequest updates status and admin note for a request.
func (s *Store) ReviewAptRequest(id int64, status, adminNote string) error {
	now := time.Now().Unix()
	res, err := s.db.Exec(`
UPDATE apt_requests SET status = ?, admin_note = ?, reviewed_at = ? WHERE id = ?
`, status, adminNote, now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
