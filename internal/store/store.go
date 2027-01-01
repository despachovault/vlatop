package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const (
	SettingDebianRelease = "debian_release"
	SettingDebianLocked  = "debian_locked"
	SettingDefaultDiskGB = "default_disk_gb"
	SettingDefaultMemMB  = "default_memory_mb"
	SettingDefaultCPUs   = "default_cpus"
	SettingIdleMinutes   = "idle_minutes"
)

var ErrNotFound = errors.New("not found")

// User represents a vlatop desktop user and their container quotas.
type User struct {
	ID            int64  `json:"id"`
	Username      string `json:"username"`
	DisplayName   string `json:"display_name"`
	PasswordHash  string `json:"-"`
	DiskGB        int    `json:"disk_gb"`
	MemoryMB      int    `json:"memory_mb"`
	CPUs          int    `json:"cpus"`
	ContainerName string `json:"container_name"`
	CreatedAt     int64  `json:"created_at"`
	LastSeenAt    int64  `json:"last_seen_at"`
}

// AdminToken represents a CLI-generated /admin access token (only its SHA-256 hash is stored).
type AdminToken struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	TokenHash string `json:"-"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
	RevokedAt int64  `json:"revoked_at"`
}

// Session represents an authenticated web session (either user or admin).
type Session struct {
	TokenHash    string
	UserID       int64
	IsAdmin      bool
	AdminTokenID int64
	CreatedAt    int64
	ExpiresAt    int64
}

// Store wraps SQLite persistence for vlatop.
type Store struct {
	db *sql.DB
}

// Open opens (and migrates) the SQLite database at dbPath.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure sqlite pragmas: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the database handle.
func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT UNIQUE NOT NULL,
	display_name TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	disk_gb INTEGER NOT NULL DEFAULT 10,
	memory_mb INTEGER NOT NULL DEFAULT 1024,
	cpus INTEGER NOT NULL DEFAULT 2,
	container_name TEXT UNIQUE NOT NULL,
	created_at INTEGER NOT NULL,
	last_seen_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS admin_tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	label TEXT NOT NULL,
	token_hash TEXT UNIQUE NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	revoked_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL DEFAULT 0,
	is_admin INTEGER NOT NULL DEFAULT 0,
	admin_token_id INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_admin_tokens_expires ON admin_tokens(expires_at);
`
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}
	if err := s.migrateStore(); err != nil {
		return fmt.Errorf("migrate store schema: %w", err)
	}
	return nil
}

// GetSetting fetches a setting value or returns ErrNotFound.
func (s *Store) GetSetting(key string) (string, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return val, err
}

// SetSetting upserts a setting key/value pair.
func (s *Store) SetSetting(key, value string) error {
	now := time.Now().Unix()
	_, err := s.db.Exec(`
INSERT INTO settings(key, value, updated_at) VALUES(?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
`, key, value, now)
	return err
}

// CreateUser inserts a new user record.
func (s *Store) CreateUser(u *User) error {
	now := time.Now().Unix()
	u.CreatedAt = now
	res, err := s.db.Exec(`
INSERT INTO users(username, display_name, password_hash, disk_gb, memory_mb, cpus, container_name, created_at, last_seen_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, 0)
`, u.Username, u.DisplayName, u.PasswordHash, u.DiskGB, u.MemoryMB, u.CPUs, u.ContainerName, now)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err == nil {
		u.ID = id
	}
	return nil
}

// GetUserByUsername returns a user by login name.
func (s *Store) GetUserByUsername(username string) (*User, error) {
	u := &User{}
	err := s.db.QueryRow(`
SELECT id, username, display_name, password_hash, disk_gb, memory_mb, cpus, container_name, created_at, last_seen_at
FROM users WHERE username = ?
`, username).Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.DiskGB, &u.MemoryMB, &u.CPUs, &u.ContainerName, &u.CreatedAt, &u.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// GetUserByID returns a user by numeric ID.
func (s *Store) GetUserByID(id int64) (*User, error) {
	u := &User{}
	err := s.db.QueryRow(`
SELECT id, username, display_name, password_hash, disk_gb, memory_mb, cpus, container_name, created_at, last_seen_at
FROM users WHERE id = ?
`, id).Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.DiskGB, &u.MemoryMB, &u.CPUs, &u.ContainerName, &u.CreatedAt, &u.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

// ListUsers returns all users ordered by username.
func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`
SELECT id, username, display_name, password_hash, disk_gb, memory_mb, cpus, container_name, created_at, last_seen_at
FROM users ORDER BY username ASC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.DiskGB, &u.MemoryMB, &u.CPUs, &u.ContainerName, &u.CreatedAt, &u.LastSeenAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UpdateUserLimits updates RAM, CPU, and disk quotas for a user.
func (s *Store) UpdateUserLimits(id int64, diskGB, memoryMB, cpus int) error {
	res, err := s.db.Exec(`UPDATE users SET disk_gb = ?, memory_mb = ?, cpus = ? WHERE id = ?`, diskGB, memoryMB, cpus, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateUserPassword updates a user's password hash and removes their existing sessions.
func (s *Store) UpdateUserPassword(id int64, passwordHash string) error {
	res, err := s.db.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND is_admin = 0`, id)
	return nil
}

// TouchUserLastSeen updates the user's last activity timestamp.
func (s *Store) TouchUserLastSeen(id int64, unixTS int64) error {
	_, err := s.db.Exec(`UPDATE users SET last_seen_at = ? WHERE id = ?`, unixTS, id)
	return err
}

// DeleteUser removes a user and their sessions.
func (s *Store) DeleteUser(id int64) error {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id = ? AND is_admin = 0`, id)
	res, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateAdminToken stores a new hashed admin token.
func (s *Store) CreateAdminToken(label, tokenHash string, expiresAt int64) (*AdminToken, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`
INSERT INTO admin_tokens(label, token_hash, created_at, expires_at, revoked_at)
VALUES(?, ?, ?, ?, 0)
`, label, tokenHash, now, expiresAt)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return &AdminToken{
		ID:        id,
		Label:     label,
		TokenHash: tokenHash,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}, nil
}

// GetAdminTokenByHash fetches an admin token record by its SHA-256 hash.
func (s *Store) GetAdminTokenByHash(tokenHash string) (*AdminToken, error) {
	t := &AdminToken{}
	err := s.db.QueryRow(`
SELECT id, label, token_hash, created_at, expires_at, revoked_at
FROM admin_tokens WHERE token_hash = ?
`, tokenHash).Scan(&t.ID, &t.Label, &t.TokenHash, &t.CreatedAt, &t.ExpiresAt, &t.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

// ListAdminTokens returns all admin tokens ordered newest first.
func (s *Store) ListAdminTokens() ([]AdminToken, error) {
	rows, err := s.db.Query(`
SELECT id, label, token_hash, created_at, expires_at, revoked_at
FROM admin_tokens ORDER BY id DESC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AdminToken
	for rows.Next() {
		var t AdminToken
		if err := rows.Scan(&t.ID, &t.Label, &t.TokenHash, &t.CreatedAt, &t.ExpiresAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeAdminToken marks one admin token as revoked and invalidates its active sessions.
func (s *Store) RevokeAdminToken(id int64) error {
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE admin_tokens SET revoked_at = ? WHERE id = ? AND revoked_at = 0`, now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE is_admin = 1 AND admin_token_id = ?`, id)
	return nil
}

// RevokeAllAdminTokens revokes every active admin token and deletes all admin sessions.
func (s *Store) RevokeAllAdminTokens() (int64, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE admin_tokens SET revoked_at = ? WHERE revoked_at = 0`, now)
	if err != nil {
		return 0, err
	}
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE is_admin = 1`)
	return res.RowsAffected()
}

// CreateSession inserts a new session row.
func (s *Store) CreateSession(sess *Session) error {
	isAdmin := 0
	if sess.IsAdmin {
		isAdmin = 1
	}
	_, err := s.db.Exec(`
INSERT INTO sessions(token_hash, user_id, is_admin, admin_token_id, created_at, expires_at)
VALUES(?, ?, ?, ?, ?, ?)
`, sess.TokenHash, sess.UserID, isAdmin, sess.AdminTokenID, sess.CreatedAt, sess.ExpiresAt)
	return err
}

// GetSession retrieves a session by its SHA-256 token hash.
func (s *Store) GetSession(tokenHash string) (*Session, error) {
	sess := &Session{}
	var isAdmin int
	err := s.db.QueryRow(`
SELECT token_hash, user_id, is_admin, admin_token_id, created_at, expires_at
FROM sessions WHERE token_hash = ?
`, tokenHash).Scan(&sess.TokenHash, &sess.UserID, &isAdmin, &sess.AdminTokenID, &sess.CreatedAt, &sess.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sess.IsAdmin = isAdmin == 1
	return sess, nil
}

// DeleteSession deletes a session by its hash.
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// PurgeExpiredSessions removes expired session rows.
func (s *Store) PurgeExpiredSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, time.Now().Unix())
	return err
}
