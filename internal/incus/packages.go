package incus

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	// Strict Debian package name format (prevents command/flag injection).
	pkgNameRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,63}$`)
	aptComponentRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,63}$`)

	ErrInvalidPackage = errors.New("nombre de paquete Debian inválido")
	ErrInvalidRepoURL = errors.New("URL de repositorio APT inválida (solo se permiten enlaces https://)")
)

// AptSource describes an approved external APT repository passed to Incus when installing a package.
type AptSource struct {
	ID         int64
	Name       string
	RepoURL    string
	Suite      string
	Components string
	GPGKeyURL  string
}

// ValidatePackageName validates a Debian package identifier safely.
func ValidatePackageName(pkg string) error {
	pkg = strings.TrimSpace(pkg)
	if !pkgNameRe.MatchString(pkg) {
		return ErrInvalidPackage
	}
	return nil
}

// ValidateHTTPSURL validates that an APT repo or GPG key URL uses https:// and has a non-empty host.
func ValidateHTTPSURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ErrInvalidRepoURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ErrInvalidRepoURL
	}
	return nil
}

// ValidateAptToken validates suite or component tokens before writing APT list files.
func ValidateAptToken(tok string) bool {
	tok = strings.TrimSpace(tok)
	return aptComponentRe.MatchString(tok)
}
