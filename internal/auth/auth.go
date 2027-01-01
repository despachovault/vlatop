package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/despachovault/vlatop/internal/store"
	"golang.org/x/crypto/bcrypt"
)

const (
	UserSessionCookie  = "vlatop_session"
	AdminSessionCookie = "vlatop_admin"
	AdminTokenTTL      = 7 * 24 * time.Hour // 1 week
	UserSessionTTL     = 24 * time.Hour
	AdminSessionTTL    = 24 * time.Hour
)

var (
	// Strict POSIX/Linux username: starts with lowercase letter, 2-32 chars, safe for Incus & Debian.
	usernameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

	ErrInvalidUsername = errors.New("invalid username: must start with a lowercase letter and contain only a-z, 0-9, _ or - (2-32 chars)")
	ErrInvalidPassword = errors.New("password must be at least 8 characters")
	ErrUnauthorized    = errors.New("unauthorized")
	ErrTokenExpired    = errors.New("admin token expired or revoked")
)

// Reserved Linux usernames that cannot be assigned to vlatop desktop users.
var reservedUsernames = map[string]bool{
	"root": true, "daemon": true, "bin": true, "sys": true, "sync": true,
	"games": true, "man": true, "lp": true, "mail": true, "news": true,
	"uucp": true, "proxy": true, "www-data": true, "backup": true, "list": true,
	"irc": true, "nobody": true, "systemd-network": true, "systemd-resolve": true,
	"admin": true, "incus": true, "vlatop": true,
}

// Service handles user authentication, CLI admin tokens, sessions, and basic rate limiting.
type Service struct {
	store         *store.Store
	secureCookies bool
	limiter       *RateLimiter
}

// New creates a new auth service.
func New(st *store.Store, secureCookies bool) *Service {
	return &Service{
		store:         st,
		secureCookies: secureCookies,
		limiter:       NewRateLimiter(12, time.Minute),
	}
}

// ValidateUsername checks that a login name is safe to use as both a vlatop and Debian username.
func ValidateUsername(u string) error {
	u = strings.TrimSpace(u)
	if !usernameRe.MatchString(u) {
		return ErrInvalidUsername
	}
	if reservedUsernames[u] {
		return fmt.Errorf("username %q is reserved", u)
	}
	return nil
}

// ContainerName returns the deterministic Incus container name for a username.
func ContainerName(username string) string {
	return "vlatop-" + username
}

// HashPassword creates a bcrypt hash of the plaintext password.
func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", ErrInvalidPassword
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CheckPassword verifies a plaintext password against a stored bcrypt hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// GenerateRandomToken returns a cryptographically random base64url token and its SHA-256 hex hash.
func GenerateRandomToken() (raw string, hashHex string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	hashHex = HashToken(raw)
	return raw, hashHex, nil
}

// HashToken returns the SHA-256 hex digest of a token string.
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// CreateAdminToken generates a new 1-week /admin token, stores only its SHA-256 hash, and returns the plaintext once.
func (s *Service) CreateAdminToken(label string) (raw string, rec *store.AdminToken, err error) {
	label = strings.TrimSpace(label)
	if label == "" {
		label = "cli-token"
	}
	raw, hashHex, err := GenerateRandomToken()
	if err != nil {
		return "", nil, err
	}
	expiresAt := time.Now().Add(AdminTokenTTL).Unix()
	rec, err = s.store.CreateAdminToken(label, hashHex, expiresAt)
	if err != nil {
		return "", nil, err
	}
	return raw, rec, nil
}

// VerifyAdminToken checks a plaintext admin token against stored hashes using constant-time comparison.
func (s *Service) VerifyAdminToken(raw string) (*store.AdminToken, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) < 20 {
		return nil, ErrUnauthorized
	}
	hashHex := HashToken(raw)
	rec, err := s.store.GetAdminTokenByHash(hashHex)
	if err != nil {
		return nil, ErrUnauthorized
	}
	if subtle.ConstantTimeCompare([]byte(rec.TokenHash), []byte(hashHex)) != 1 {
		return nil, ErrUnauthorized
	}
	if rec.RevokedAt != 0 || time.Now().Unix() >= rec.ExpiresAt {
		return nil, ErrTokenExpired
	}
	return rec, nil
}

// StartUserSession creates a DB-backed session cookie for an authenticated user.
func (s *Service) StartUserSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	raw, hashHex, err := GenerateRandomToken()
	if err != nil {
		return err
	}
	now := time.Now()
	exp := now.Add(UserSessionTTL)
	if err := s.store.CreateSession(&store.Session{
		TokenHash: hashHex,
		UserID:    userID,
		IsAdmin:   false,
		CreatedAt: now.Unix(),
		ExpiresAt: exp.Unix(),
	}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     UserSessionCookie,
		Value:    raw,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.isSecure(r),
	})
	return nil
}

// StartAdminSession creates a DB-backed session cookie linked to an active admin token.
func (s *Service) StartAdminSession(w http.ResponseWriter, r *http.Request, tok *store.AdminToken) error {
	raw, hashHex, err := GenerateRandomToken()
	if err != nil {
		return err
	}
	now := time.Now()
	exp := now.Add(AdminSessionTTL)
	tokExp := time.Unix(tok.ExpiresAt, 0)
	if tokExp.Before(exp) {
		exp = tokExp
	}
	if err := s.store.CreateSession(&store.Session{
		TokenHash:    hashHex,
		IsAdmin:      true,
		AdminTokenID: tok.ID,
		CreatedAt:    now.Unix(),
		ExpiresAt:    exp.Unix(),
	}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     AdminSessionCookie,
		Value:    raw,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.isSecure(r),
	})
	return nil
}

// ClearCookie removes a named auth cookie and deletes its session from SQLite.
func (s *Service) ClearCookie(w http.ResponseWriter, r *http.Request, name string) {
	if c, err := r.Cookie(name); err == nil && c.Value != "" {
		_ = s.store.DeleteSession(HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.isSecure(r),
	})
}

// CurrentUser validates the user session cookie and returns the authenticated store.User.
func (s *Service) CurrentUser(r *http.Request) (*store.User, error) {
	c, err := r.Cookie(UserSessionCookie)
	if err != nil || c.Value == "" {
		return nil, ErrUnauthorized
	}
	sess, err := s.store.GetSession(HashToken(c.Value))
	if err != nil || sess.IsAdmin || time.Now().Unix() >= sess.ExpiresAt {
		return nil, ErrUnauthorized
	}
	return s.store.GetUserByID(sess.UserID)
}

// IsAdminAuthenticated validates the admin session cookie (and checks the underlying token isn't revoked/expired).
func (s *Service) IsAdminAuthenticated(r *http.Request) bool {
	c, err := r.Cookie(AdminSessionCookie)
	if err != nil || c.Value == "" {
		return false
	}
	sess, err := s.store.GetSession(HashToken(c.Value))
	if err != nil || !sess.IsAdmin || time.Now().Unix() >= sess.ExpiresAt {
		return false
	}
	return true
}

// AllowAuthAttempt enforces basic per-IP rate limiting on login/admin auth endpoints.
func (s *Service) AllowAuthAttempt(r *http.Request) bool {
	return s.limiter.Allow(clientIP(r))
}

func (s *Service) isSecure(r *http.Request) bool {
	if s.secureCookies {
		return true
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

// RateLimiter implements a simple sliding-window attempt limiter per key.
type RateLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	buckets map[string][]time.Time
}

// NewRateLimiter creates a rate limiter allowing max attempts per window per IP.
func NewRateLimiter(max int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		max:     max,
		window:  window,
		buckets: make(map[string][]time.Time),
	}
}

// Allow returns true if key has not exceeded its attempt budget.
func (rl *RateLimiter) Allow(key string) bool {
	now := time.Now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	hits := rl.buckets[key]
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= rl.max {
		rl.buckets[key] = kept
		return false
	}
	rl.buckets[key] = append(kept, now)
	return true
}
