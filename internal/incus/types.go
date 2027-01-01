package incus

import (
	"context"
	"io"
	"path"
	"strings"
)

// ContainerSpec defines the container identity, Debian release, and resource limits for a user.
type ContainerSpec struct {
	Name          string
	Username      string
	DebianRelease string
	DiskGB        int
	MemoryMB      int
	CPUs          int
}

// ContainerStatus reports live runtime state and resource usage for a user's container.
type ContainerStatus struct {
	Name          string `json:"name"`
	Exists        bool   `json:"exists"`
	Running       bool   `json:"running"`
	State         string `json:"state"` // "running", "stopped", "missing"
	MemoryUsedMB  int64  `json:"memory_used_mb"`
	MemoryLimitMB int    `json:"memory_limit_mb"`
	CPUs          int    `json:"cpus"`
	DiskLimitGB   int    `json:"disk_limit_gb"`
	DiskUsedMB    int64  `json:"disk_used_mb"`
	Mode          string `json:"mode"` // "incus" or "mock"
}

// FileEntry describes a file or directory inside a user's /home/<username>.
type FileEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"` // Relative to /home/<username> (e.g. "docs/notes.txt")
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
}

// TerminalSession represents an interactive PTY session inside the container (as non-root user).
type TerminalSession interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
}

// Backend is the strict boundary between vlatop and the container runtime.
type Backend interface {
	Mode() string
	EnsurePool(ctx context.Context) error
	EnsureNetwork(ctx context.Context) error
	DetectLatestStableDebian(ctx context.Context) (string, error)
	ListAvailableDebian(ctx context.Context) ([]string, error)
	EnsureRunning(ctx context.Context, spec ContainerSpec) error
	Stop(ctx context.Context, name string) error
	Delete(ctx context.Context, spec ContainerSpec) error
	ApplyLimits(ctx context.Context, spec ContainerSpec) error
	Status(ctx context.Context, spec ContainerSpec) (ContainerStatus, error)
	OpenTerminal(ctx context.Context, spec ContainerSpec, cols, rows int) (TerminalSession, error)
	ListDir(ctx context.Context, spec ContainerSpec, relPath string) ([]FileEntry, error)
	ReadFile(ctx context.Context, spec ContainerSpec, relPath string) ([]byte, error)
	WriteFile(ctx context.Context, spec ContainerSpec, relPath string, data []byte) error
	Mkdir(ctx context.Context, spec ContainerSpec, relPath string) error
	Rename(ctx context.Context, spec ContainerSpec, oldRel, newRel string) error
	DeletePath(ctx context.Context, spec ContainerSpec, relPath string) error
	InstallPackage(ctx context.Context, spec ContainerSpec, pkgName string, repo *AptSource) error
	RemovePackage(ctx context.Context, spec ContainerSpec, pkgName string) error
	ListInstalledPackages(ctx context.Context, spec ContainerSpec) ([]string, error)
	EnsureGUI(ctx context.Context, spec ContainerSpec) error
	LaunchGUIApp(ctx context.Context, spec ContainerSpec, pkgName, execCmd string, display int) (*GUISession, error)
	StopGUI(ctx context.Context, spec ContainerSpec, display int) error
}

// CleanRelPath normalizes a user-supplied relative path and rejects traversal attempts.
func CleanRelPath(rel string) (string, error) {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || rel == "/" {
		return "", nil
	}
	if strings.ContainsRune(rel, 0) {
		return "", ErrInvalidPath
	}
	cleaned := path.Clean("/" + rel)
	cleaned = strings.TrimPrefix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return "", nil
	}
	if strings.HasPrefix(cleaned, "..") || strings.Contains(cleaned, "/../") {
		return "", ErrInvalidPath
	}
	return cleaned, nil
}
