package incus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalidPath = errors.New("invalid path")

	// Known Debian release codenames in ascending chronological order.
	knownDebianReleases = []string{
		"bullseye", // 11
		"bookworm", // 12
		"trixie",   // 13
		"forky",    // 14
		"duke",     // 15
	}

	releaseRe = regexp.MustCompile(`^[a-z]{3,16}$`)
)

// IsStableCandidate returns false for testing/unstable/beta/sid names.
func IsStableCandidate(codename string) bool {
	c := strings.ToLower(strings.TrimSpace(codename))
	if !releaseRe.MatchString(c) {
		return false
	}
	switch c {
	case "sid", "unstable", "testing", "experimental", "beta", "rc", "daily", "edge":
		return false
	default:
		return true
	}
}

// FetchLatestStableDebian queries Debian's official metadata or falls back to known stable.
func FetchLatestStableDebian(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// Official Debian distro-info or deb.debian.org Release file check.
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://deb.debian.org/debian/dists/stable/Release", nil)
	if err == nil {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				buf := make([]byte, 4096)
				n, _ := resp.Body.Read(buf)
				for _, line := range strings.Split(string(buf[:n]), "\n") {
					if strings.HasPrefix(line, "Codename:") {
						code := strings.TrimSpace(strings.TrimPrefix(line, "Codename:"))
						if IsStableCandidate(code) {
							return code, nil
						}
					}
				}
			}
		}
	}
	return "trixie", nil
}

// ParseDebianAliases extracts valid Debian codenames from `incus image list images:debian --format json`.
func ParseDebianAliases(rawJSON []byte) []string {
	var images []struct {
		Aliases []struct {
			Name string `json:"name"`
		} `json:"aliases"`
		Properties struct {
			Release string `json:"release"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(rawJSON, &images); err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, img := range images {
		rel := strings.ToLower(strings.TrimSpace(img.Properties.Release))
		if IsStableCandidate(rel) && !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
		}
	}
	if len(out) == 0 {
		return []string{"trixie", "bookworm"}
	}
	return out
}

// ValidateDebianRelease ensures the codename is safe before passing to Incus.
func ValidateDebianRelease(codename string) error {
	if !IsStableCandidate(codename) {
		return fmt.Errorf("invalid debian release %q", codename)
	}
	return nil
}

// DefaultDebianChoices returns safe fallback choices for the admin UI.
func DefaultDebianChoices() []string {
	return []string{"trixie", "bookworm", "bullseye"}
}

// CompareKnownReleases returns true if a is newer than b in Debian's release timeline.
func CompareKnownReleases(a, b string) int {
	ia, ib := -1, -1
	for i, name := range knownDebianReleases {
		if name == a {
			ia = i
		}
		if name == b {
			ib = i
		}
	}
	switch {
	case ia > ib:
		return 1
	case ia < ib:
		return -1
	default:
		return 0
	}
}
