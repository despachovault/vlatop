package incus

import (
	"errors"
	"regexp"
	"strings"
)

var (
	execCmdRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}$`)
	ErrInvalidCmd = errors.New("comando de aplicación gráfica inválido")
)

// GUISession describes a live on-demand Xpra seamless session inside a user container.
type GUISession struct {
	ID        string `json:"id"`
	PkgName   string `json:"pkg_name"`
	ExecCmd   string `json:"exec_cmd"`
	Display   int    `json:"display"`
	TargetURL string `json:"-"` // Internal URL proxied only through Go (never exposed directly to client)
	Mode      string `json:"mode"`
	Running   bool   `json:"running"`
	StartedAt int64  `json:"started_at"`
}

// ValidateExecCmd verifies that a GUI executable name contains no shell metacharacters or flags.
func ValidateExecCmd(cmd string) error {
	cmd = strings.TrimSpace(cmd)
	if !execCmdRe.MatchString(cmd) {
		return ErrInvalidCmd
	}
	return nil
}
