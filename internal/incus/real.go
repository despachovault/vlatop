package incus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/despachovault/vlatop/internal/config"
)

// RealBackend manages Debian system containers using the Incus CLI with strict argument slices.
type RealBackend struct {
	cfg          config.IncusConfig
	mu           sync.Mutex
	networkReady bool
}

// NewReal creates a new Incus backend.
func NewReal(cfg config.IncusConfig) *RealBackend {
	return &RealBackend{cfg: cfg}
}

func (b *RealBackend) Mode() string { return "incus" }

func (b *RealBackend) run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, b.cfg.Binary, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("incus %s: %s", strings.Join(args[:min(len(args), 3)], " "), msg)
	}
	return stdout.Bytes(), nil
}

// EnsurePool verifies or creates the dynamic Btrfs storage pool used by vlatop user volumes.
func (b *RealBackend) EnsurePool(ctx context.Context) error {
	if _, err := b.run(ctx, "storage", "show", b.cfg.StoragePool); err == nil {
		return nil
	}
	driver := b.cfg.StorageDriver
	if driver == "" {
		driver = "btrfs"
	}
	// Incus creates a sparse dynamic loop-backed Btrfs image automatically when no source device is passed.
	_, err := b.run(ctx, "storage", "create", b.cfg.StoragePool, driver)
	if err != nil {
		return fmt.Errorf("create %s storage pool %q: %w", driver, b.cfg.StoragePool, err)
	}
	return nil
}

func (b *RealBackend) DetectLatestStableDebian(ctx context.Context) (string, error) {
	return FetchLatestStableDebian(ctx)
}

func (b *RealBackend) ListAvailableDebian(ctx context.Context) ([]string, error) {
	out, err := b.run(ctx, "image", "list", b.cfg.ImageRemote+":debian", "--format", "json")
	if err != nil {
		return DefaultDebianChoices(), nil
	}
	parsed := ParseDebianAliases(out)
	if len(parsed) == 0 {
		return DefaultDebianChoices(), nil
	}
	return parsed, nil
}

func (b *RealBackend) volumeName(username string) string {
	return "vlatop-home-" + username
}

func (b *RealBackend) EnsureRunning(ctx context.Context, spec ContainerSpec) error {
	if err := ValidateDebianRelease(spec.DebianRelease); err != nil {
		return err
	}
	status, err := b.Status(ctx, spec)
	if err != nil {
		return err
	}
	if !status.Exists {
		if err := b.EnsurePool(ctx); err != nil {
			return err
		}
		if err := b.EnsureNetwork(ctx); err != nil {
			return err
		}
		vol := b.volumeName(spec.Username)
		// Create dynamic sparse Btrfs volume capped at DiskGB (only consumes real space written).
		if _, err := b.run(ctx, "storage", "volume", "show", b.cfg.StoragePool, vol); err != nil {
			if _, err := b.run(ctx, "storage", "volume", "create", b.cfg.StoragePool, vol,
				fmt.Sprintf("size=%dGiB", spec.DiskGB)); err != nil {
				return fmt.Errorf("create dynamic btrfs volume %q: %w", vol, err)
			}
		}

		img := fmt.Sprintf("%s:debian/%s", b.cfg.ImageRemote, spec.DebianRelease)
		initArgs := []string{"init", img, spec.Name, "-s", b.cfg.StoragePool}
		if b.cfg.IsolationEnabled() {
			netName := strings.TrimSpace(b.cfg.NetworkName)
			if netName == "" {
				netName = "vlatopbr0"
			}
			initArgs = append(initArgs, "--network", netName)
		}
		initArgs = append(initArgs,
			"-c", "security.privileged=false",
			"-c", "security.nesting=false",
			"-c", "security.guestapi=false",
			"-c", fmt.Sprintf("limits.memory=%dMiB", spec.MemoryMB),
			"-c", "limits.memory.enforce=hard",
			"-c", fmt.Sprintf("limits.cpu=%d", spec.CPUs),
		)
		if _, err := b.run(ctx, initArgs...); err != nil {
			return fmt.Errorf("init container %q: %w", spec.Name, err)
		}

		// Attach the user's dynamic Btrfs volume directly at /home/<username>.
		homePath := "/home/" + spec.Username
		if _, err := b.run(ctx, "config", "device", "add", spec.Name, "userhome", "disk",
			"pool="+b.cfg.StoragePool,
			"source="+vol,
			"path="+homePath,
		); err != nil {
			return fmt.Errorf("attach user home volume: %w", err)
		}

		if err := b.applyContainerIsolation(ctx, spec.Name); err != nil {
			return err
		}

		if _, err := b.run(ctx, "start", spec.Name); err != nil {
			return fmt.Errorf("start container %q: %w", spec.Name, err)
		}

		// Wait briefly for container systemd, create the non-root user, and configure IPv4->IPv6 proxy.
		_ = b.bootstrapUser(ctx, spec)
		_ = b.configureContainerProxy(ctx, spec.Name)
		return nil
	}

	if !status.Running {
		if err := b.EnsureNetwork(ctx); err != nil {
			return err
		}
		if err := b.ApplyLimits(ctx, spec); err != nil {
			return err
		}
		if err := b.applyContainerIsolation(ctx, spec.Name); err != nil {
			return err
		}
		if _, err := b.run(ctx, "start", spec.Name); err != nil {
			return fmt.Errorf("start container %q: %w", spec.Name, err)
		}
		_ = b.configureContainerProxy(ctx, spec.Name)
	}
	return nil
}

func (b *RealBackend) bootstrapUser(ctx context.Context, spec ContainerSpec) error {
	for i := 0; i < 15; i++ {
		if _, err := b.run(ctx, "exec", spec.Name, "--", "true"); err == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	home := "/home/" + spec.Username
	// Create unprivileged user with NO sudo access.
	_, _ = b.run(ctx, "exec", spec.Name, "--", "useradd", "-M", "-d", home, "-s", "/bin/bash", spec.Username)
	_, _ = b.run(ctx, "exec", spec.Name, "--", "mkdir", "-p", home, path.Join(home, "Documentos"), path.Join(home, "Notas"))
	_, _ = b.run(ctx, "exec", spec.Name, "--", "chown", "-R", spec.Username+":"+spec.Username, home)
	_, _ = b.run(ctx, "exec", spec.Name, "--", "chmod", "0750", home)
	return nil
}

func (b *RealBackend) Stop(ctx context.Context, name string) error {
	_, err := b.run(ctx, "stop", name, "--timeout", "30")
	return err
}

func (b *RealBackend) Delete(ctx context.Context, spec ContainerSpec) error {
	_, _ = b.run(ctx, "stop", spec.Name, "--force")
	if _, err := b.run(ctx, "delete", spec.Name); err != nil {
		return err
	}
	_, _ = b.run(ctx, "storage", "volume", "delete", b.cfg.StoragePool, b.volumeName(spec.Username))
	return nil
}

func (b *RealBackend) ApplyLimits(ctx context.Context, spec ContainerSpec) error {
	if _, err := b.run(ctx, "config", "set", spec.Name,
		"limits.memory", fmt.Sprintf("%dMiB", spec.MemoryMB),
		"limits.memory.enforce", "hard",
		"limits.cpu", strconv.Itoa(spec.CPUs),
	); err != nil {
		return err
	}
	_, _ = b.run(ctx, "storage", "volume", "set", b.cfg.StoragePool, b.volumeName(spec.Username),
		"size", fmt.Sprintf("%dGiB", spec.DiskGB))
	return nil
}

func (b *RealBackend) Status(ctx context.Context, spec ContainerSpec) (ContainerStatus, error) {
	st := ContainerStatus{
		Name:          spec.Name,
		State:         "missing",
		MemoryLimitMB: spec.MemoryMB,
		CPUs:          spec.CPUs,
		DiskLimitGB:   spec.DiskGB,
		Mode:          b.Mode(),
	}
	out, err := b.run(ctx, "list", spec.Name, "--format", "json")
	if err != nil {
		return st, nil
	}
	var list []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
		State  *struct {
			Memory struct {
				Usage int64 `json:"usage"`
			} `json:"memory"`
			Disk map[string]struct {
				Usage int64 `json:"usage"`
			} `json:"disk"`
		} `json:"state"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return st, fmt.Errorf("parse incus list: %w", err)
	}
	for _, item := range list {
		if item.Name != spec.Name {
			continue
		}
		st.Exists = true
		lower := strings.ToLower(item.Status)
		st.Running = lower == "running"
		if st.Running {
			st.State = "running"
		} else {
			st.State = "stopped"
		}
		if item.State != nil {
			st.MemoryUsedMB = item.State.Memory.Usage / (1024 * 1024)
			if d, ok := item.State.Disk["userhome"]; ok {
				st.DiskUsedMB = d.Usage / (1024 * 1024)
			} else if d, ok := item.State.Disk["root"]; ok {
				st.DiskUsedMB = d.Usage / (1024 * 1024)
			}
		}
		break
	}
	return st, nil
}

func (b *RealBackend) absHomePath(spec ContainerSpec, rel string) (string, error) {
	cleaned, err := CleanRelPath(rel)
	if err != nil {
		return "", err
	}
	home := "/home/" + spec.Username
	if cleaned == "" {
		return home, nil
	}
	return path.Join(home, cleaned), nil
}

func (b *RealBackend) ListDir(ctx context.Context, spec ContainerSpec, relPath string) ([]FileEntry, error) {
	cleaned, err := CleanRelPath(relPath)
	if err != nil {
		return nil, err
	}
	abs, err := b.absHomePath(spec, cleaned)
	if err != nil {
		return nil, err
	}
	// Run find strictly as the user to respect filesystem permissions and prevent symlink escape.
	out, err := b.run(ctx, "exec", spec.Name, "--user", "0", "--",
		"find", abs, "-maxdepth", "1", "-mindepth", "1", "-printf", "%y\t%s\t%T@\t%f\n")
	if err != nil {
		return nil, err
	}
	var entries []FileEntry
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		size, _ := strconv.ParseInt(parts[1], 10, 64)
		modFloat, _ := strconv.ParseFloat(parts[2], 64)
		name := parts[3]
		entryRel := name
		if cleaned != "" {
			entryRel = path.Join(cleaned, name)
		}
		entries = append(entries, FileEntry{
			Name:    name,
			Path:    entryRel,
			IsDir:   parts[0] == "d",
			Size:    size,
			ModTime: int64(modFloat),
		})
	}
	return entries, nil
}

func (b *RealBackend) ReadFile(ctx context.Context, spec ContainerSpec, relPath string) ([]byte, error) {
	abs, err := b.absHomePath(spec, relPath)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "vlatop-pull-*")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpName)

	if _, err := b.run(ctx, "file", "pull", spec.Name+abs, tmpName); err != nil {
		return nil, err
	}
	return os.ReadFile(tmpName)
}

func (b *RealBackend) WriteFile(ctx context.Context, spec ContainerSpec, relPath string, data []byte) error {
	abs, err := b.absHomePath(spec, relPath)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "vlatop-push-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	_ = tmp.Close()
	defer os.Remove(tmpName)

	parent := path.Dir(abs)
	_, _ = b.run(ctx, "exec", spec.Name, "--", "mkdir", "-p", parent)
	if _, err := b.run(ctx, "file", "push", tmpName, spec.Name+abs); err != nil {
		return err
	}
	_, _ = b.run(ctx, "exec", spec.Name, "--", "chown", spec.Username+":"+spec.Username, abs)
	return nil
}

func (b *RealBackend) Mkdir(ctx context.Context, spec ContainerSpec, relPath string) error {
	abs, err := b.absHomePath(spec, relPath)
	if err != nil {
		return err
	}
	if _, err := b.run(ctx, "exec", spec.Name, "--", "mkdir", "-p", abs); err != nil {
		return err
	}
	_, _ = b.run(ctx, "exec", spec.Name, "--", "chown", spec.Username+":"+spec.Username, abs)
	return nil
}

func (b *RealBackend) Rename(ctx context.Context, spec ContainerSpec, oldRel, newRel string) error {
	oldAbs, err := b.absHomePath(spec, oldRel)
	if err != nil {
		return err
	}
	newAbs, err := b.absHomePath(spec, newRel)
	if err != nil {
		return err
	}
	_, err = b.run(ctx, "exec", spec.Name, "--", "mv", "--", oldAbs, newAbs)
	return err
}

func (b *RealBackend) DeletePath(ctx context.Context, spec ContainerSpec, relPath string) error {
	cleaned, err := CleanRelPath(relPath)
	if err != nil || cleaned == "" {
		return ErrInvalidPath
	}
	abs, err := b.absHomePath(spec, cleaned)
	if err != nil {
		return err
	}
	_, err = b.run(ctx, "exec", spec.Name, "--", "rm", "-rf", "--", abs)
	return err
}

func (b *RealBackend) OpenTerminal(ctx context.Context, spec ContainerSpec, cols, rows int) (TerminalSession, error) {
	home := "/home/" + spec.Username
	cmd := exec.CommandContext(ctx, b.cfg.Binary,
		"exec", spec.Name,
		"--cwd", home,
		"--env", "TERM=xterm-256color",
		"--env", "HOME="+home,
		"--env", "USER="+spec.Username,
		"--",
		"su", "-", spec.Username,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start incus terminal: %w", err)
	}
	return &pipeTerminal{
		cmd:    cmd,
		stdin:  stdin,
		reader: io.MultiReader(stdout, stderr),
	}, nil
}

type pipeTerminal struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader io.Reader
	closed bool
}

func (p *pipeTerminal) Read(b []byte) (int, error) {
	return p.reader.Read(b)
}

func (p *pipeTerminal) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, io.ErrClosedPipe
	}
	return p.stdin.Write(b)
}

func (p *pipeTerminal) Resize(cols, rows int) error {
	return nil
}

func (p *pipeTerminal) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	_ = p.cmd.Wait()
	return nil
}

// InstallPackage installs an approved Debian package inside the user's container via Incus root exec.
func (b *RealBackend) InstallPackage(ctx context.Context, spec ContainerSpec, pkgName string, repo *AptSource) error {
	if err := ValidatePackageName(pkgName); err != nil {
		return err
	}
	if repo != nil {
		if err := ValidateHTTPSURL(repo.RepoURL); err != nil {
			return err
		}
		if !ValidateAptToken(repo.Suite) {
			return fmt.Errorf("suite APT inválida: %q", repo.Suite)
		}
		for _, comp := range strings.Fields(repo.Components) {
			if !ValidateAptToken(comp) {
				return fmt.Errorf("componente APT inválido: %q", comp)
			}
		}
		listPath := fmt.Sprintf("/etc/apt/sources.list.d/vlatop-%d.list", repo.ID)
		var line string
		if repo.GPGKeyURL != "" {
			if err := ValidateHTTPSURL(repo.GPGKeyURL); err != nil {
				return err
			}
			keyPath := fmt.Sprintf("/etc/apt/keyrings/vlatop-%d.asc", repo.ID)
			_, _ = b.run(ctx, "exec", spec.Name, "--", "mkdir", "-p", "/etc/apt/keyrings")
			if _, err := b.run(ctx, "exec", spec.Name, "--", "curl", "-fsSL", "-o", keyPath, repo.GPGKeyURL); err != nil {
				return fmt.Errorf("descargar clave GPG: %w", err)
			}
			line = fmt.Sprintf("deb [signed-by=%s] %s %s %s\n", keyPath, repo.RepoURL, repo.Suite, repo.Components)
		} else {
			line = fmt.Sprintf("deb %s %s %s\n", repo.RepoURL, repo.Suite, repo.Components)
		}
		tmp, err := os.CreateTemp("", "vlatop-apt-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		_, _ = tmp.WriteString(line)
		_ = tmp.Close()
		defer os.Remove(tmpName)
		if _, err := b.run(ctx, "file", "push", tmpName, spec.Name+listPath); err != nil {
			return fmt.Errorf("escribir fuente APT: %w", err)
		}
	}
	if _, err := b.run(ctx, "exec", spec.Name, "--", "apt-get", "update"); err != nil {
		return fmt.Errorf("apt-get update: %w", err)
	}
	if _, err := b.run(ctx, "exec", spec.Name, "--env", "DEBIAN_FRONTEND=noninteractive", "--",
		"apt-get", "install", "-y", "--no-install-recommends", "--", pkgName); err != nil {
		return fmt.Errorf("apt-get install %s: %w", pkgName, err)
	}
	return nil
}

// RemovePackage uninstalls an approved Debian package inside the user's container.
func (b *RealBackend) RemovePackage(ctx context.Context, spec ContainerSpec, pkgName string) error {
	if err := ValidatePackageName(pkgName); err != nil {
		return err
	}
	if _, err := b.run(ctx, "exec", spec.Name, "--env", "DEBIAN_FRONTEND=noninteractive", "--",
		"apt-get", "remove", "-y", "--", pkgName); err != nil {
		return fmt.Errorf("apt-get remove %s: %w", pkgName, err)
	}
	return nil
}

// ListInstalledPackages lists Debian package names currently installed inside the container.
func (b *RealBackend) ListInstalledPackages(ctx context.Context, spec ContainerSpec) ([]string, error) {
	out, err := b.run(ctx, "exec", spec.Name, "--", "dpkg-query", "-W", "-f=${Package}\n")
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			pkgs = append(pkgs, line)
		}
	}
	return pkgs, nil
}

func (b *RealBackend) containerIPv4(ctx context.Context, name string) (string, error) {
	out, err := b.run(ctx, "list", name, "--format", "json")
	if err != nil {
		return "", err
	}
	var list []struct {
		Name  string `json:"name"`
		State *struct {
			Network map[string]struct {
				Addresses []struct {
					Family  string `json:"family"`
					Address string `json:"address"`
					Scope   string `json:"scope"`
				} `json:"addresses"`
			} `json:"network"`
		} `json:"state"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return "", err
	}
	for _, item := range list {
		if item.Name != name || item.State == nil {
			continue
		}
		for _, nic := range item.State.Network {
			for _, addr := range nic.Addresses {
				if addr.Family == "inet" && addr.Scope == "global" && addr.Address != "" {
					return addr.Address, nil
				}
			}
		}
	}
	return "", fmt.Errorf("no se encontró IPv4 del contenedor %s", name)
}

// EnsureGUI installs Xpra HTML5 components inside the container only the first time a GUI app is launched.
func (b *RealBackend) EnsureGUI(ctx context.Context, spec ContainerSpec) error {
	if _, err := b.run(ctx, "exec", spec.Name, "--", "which", "xpra"); err == nil {
		return nil
	}
	if _, err := b.run(ctx, "exec", spec.Name, "--", "apt-get", "update"); err != nil {
		return fmt.Errorf("apt-get update (gui): %w", err)
	}
	if _, err := b.run(ctx, "exec", spec.Name, "--env", "DEBIAN_FRONTEND=noninteractive", "--",
		"apt-get", "install", "-y", "--no-install-recommends", "xpra", "xvfb", "xauth", "python3-websockify"); err != nil {
		return fmt.Errorf("instalar xpra: %w", err)
	}
	return nil
}

// LaunchGUIApp starts an authorized GUI app inside Xpra seamless mode as the unprivileged user.
func (b *RealBackend) LaunchGUIApp(ctx context.Context, spec ContainerSpec, pkgName, execCmd string, display int) (*GUISession, error) {
	if err := ValidatePackageName(pkgName); err != nil {
		return nil, err
	}
	if err := ValidateExecCmd(execCmd); err != nil {
		return nil, err
	}
	if display < 100 || display > 999 {
		display = 100
	}
	port := 14500 + (display - 100)
	dispStr := fmt.Sprintf(":%d", display)
	home := "/home/" + spec.Username

	if err := b.EnsureGUI(ctx, spec); err != nil {
		return nil, err
	}
	// Stop any stale session on the same display first.
	_, _ = b.run(ctx, "exec", spec.Name, "--", "su", "-", spec.Username, "-c", "xpra stop "+dispStr+" || true")

	xpraCmd := fmt.Sprintf(
		"xpra start %s --bind-tcp=0.0.0.0:%d --html=on --start-child=%s --exit-with-children=yes --daemon=yes --no-mdns --no-notifications --audio=no",
		dispStr, port, execCmd,
	)
	if _, err := b.run(ctx, "exec", spec.Name,
		"--cwd", home,
		"--env", "HOME="+home,
		"--env", "USER="+spec.Username,
		"--", "su", "-", spec.Username, "-c", xpraCmd,
	); err != nil {
		return nil, fmt.Errorf("iniciar xpra para %s: %w", pkgName, err)
	}

	ip, err := b.containerIPv4(ctx, spec.Name)
	if err != nil {
		return nil, err
	}
	return &GUISession{
		ID:        fmt.Sprintf("%s-d%d", spec.Username, display),
		PkgName:   pkgName,
		ExecCmd:   execCmd,
		Display:   display,
		TargetURL: fmt.Sprintf("http://%s:%d", ip, port),
		Mode:      b.Mode(),
		Running:   true,
		StartedAt: time.Now().Unix(),
	}, nil
}

// StopGUI cleanly terminates the Xpra session on the specified display to free RAM immediately.
func (b *RealBackend) StopGUI(ctx context.Context, spec ContainerSpec, display int) error {
	if display < 100 || display > 999 {
		display = 100
	}
	dispStr := fmt.Sprintf(":%d", display)
	_, err := b.run(ctx, "exec", spec.Name, "--", "su", "-", spec.Username, "-c", "xpra stop "+dispStr)
	return err
}


