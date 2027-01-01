package incus

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// MockBackend simulates Incus containers locally for development and UI testing without requiring root or an Incus daemon.
type MockBackend struct {
	mu         sync.Mutex
	rootDir    string
	containers map[string]*mockContainer
}

type mockContainer struct {
	exists        bool
	running       bool
	memoryUsedMB  int64
	memoryLimitMB int
	cpus          int
	diskLimitGB   int
	guiDisplays   map[int]string
}

// NewMock creates a new mock container backend storing simulated /home/<user> directories under rootDir.
func NewMock(rootDir string) *MockBackend {
	return &MockBackend{
		rootDir:    rootDir,
		containers: make(map[string]*mockContainer),
	}
}

func (m *MockBackend) Mode() string { return "mock" }

func (m *MockBackend) EnsurePool(ctx context.Context) error {
	return os.MkdirAll(m.rootDir, 0o700)
}

func (m *MockBackend) EnsureNetwork(ctx context.Context) error {
	return nil
}

func (m *MockBackend) DetectLatestStableDebian(ctx context.Context) (string, error) {
	return "trixie", nil
}

func (m *MockBackend) ListAvailableDebian(ctx context.Context) ([]string, error) {
	return DefaultDebianChoices(), nil
}

func (m *MockBackend) homeDir(username string) string {
	return filepath.Join(m.rootDir, username)
}

func (m *MockBackend) resolvePath(username, rel string) (string, error) {
	cleaned, err := CleanRelPath(rel)
	if err != nil {
		return "", err
	}
	base := filepath.Clean(m.homeDir(username))
	target := filepath.Join(base, filepath.FromSlash(cleaned))
	if target != base && !strings.HasPrefix(target, base+string(os.PathSeparator)) {
		return "", ErrInvalidPath
	}
	return target, nil
}

func (m *MockBackend) EnsureRunning(ctx context.Context, spec ContainerSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(m.homeDir(spec.Username), "Documentos"), 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(m.homeDir(spec.Username), "Notas"), 0o700); err != nil {
		return err
	}
	welcome := filepath.Join(m.homeDir(spec.Username), "Notas", "bienvenida.txt")
	if _, err := os.Stat(welcome); os.IsNotExist(err) {
		_ = os.WriteFile(welcome, []byte(fmt.Sprintf(
			"Bienvenido a tu vlatop, %s!\n\nTu sistema Debian (%s) está aislado y con cuotas asignadas:\n- Disco Btrfs dinámico: %d GB\n- RAM máxima: %d MB\n- CPU asignada: %d vCPU\n\nEste contenedor se apaga automáticamente tras 1 hora de inactividad.\n",
			spec.Username, spec.DebianRelease, spec.DiskGB, spec.MemoryMB, spec.CPUs,
		)), 0o600)
	}
	mc, ok := m.containers[spec.Name]
	if !ok {
		mc = &mockContainer{exists: true}
		m.containers[spec.Name] = mc
	}
	mc.running = true
	mc.memoryLimitMB = spec.MemoryMB
	mc.memoryUsedMB = 42 // realistic idle Debian container RAM usage
	mc.cpus = spec.CPUs
	mc.diskLimitGB = spec.DiskGB
	return nil
}

func (m *MockBackend) Stop(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mc, ok := m.containers[name]; ok {
		mc.running = false
		mc.memoryUsedMB = 0
	}
	return nil
}

func (m *MockBackend) Delete(ctx context.Context, spec ContainerSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.containers, spec.Name)
	return os.RemoveAll(m.homeDir(spec.Username))
}

func (m *MockBackend) ApplyLimits(ctx context.Context, spec ContainerSpec) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mc, ok := m.containers[spec.Name]; ok {
		mc.memoryLimitMB = spec.MemoryMB
		mc.cpus = spec.CPUs
		mc.diskLimitGB = spec.DiskGB
	}
	return nil
}

func (m *MockBackend) Status(ctx context.Context, spec ContainerSpec) (ContainerStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := ContainerStatus{
		Name:          spec.Name,
		State:         "stopped",
		Exists:        false,
		Running:       false,
		MemoryLimitMB: spec.MemoryMB,
		CPUs:          spec.CPUs,
		DiskLimitGB:   spec.DiskGB,
		Mode:          m.Mode(),
	}
	if _, err := os.Stat(m.homeDir(spec.Username)); err == nil {
		st.Exists = true
		st.DiskUsedMB = dirSizeMB(m.homeDir(spec.Username))
	}
	if mc, ok := m.containers[spec.Name]; ok {
		st.Exists = mc.exists
		st.Running = mc.running
		if mc.running {
			st.State = "running"
			st.MemoryUsedMB = mc.memoryUsedMB
		} else {
			st.State = "stopped"
		}
	}
	return st, nil
}

func dirSizeMB(root string) int64 {
	var total int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total / (1024 * 1024)
}

func (m *MockBackend) ListDir(ctx context.Context, spec ContainerSpec, relPath string) ([]FileEntry, error) {
	cleaned, err := CleanRelPath(relPath)
	if err != nil {
		return nil, err
	}
	target, err := m.resolvePath(spec.Username, cleaned)
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		info, err := de.Info()
		if err != nil {
			continue
		}
		entryRel := de.Name()
		if cleaned != "" {
			entryRel = path.Join(cleaned, de.Name())
		}
		out = append(out, FileEntry{
			Name:    de.Name(),
			Path:    entryRel,
			IsDir:   de.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime().Unix(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

func (m *MockBackend) ReadFile(ctx context.Context, spec ContainerSpec, relPath string) ([]byte, error) {
	target, err := m.resolvePath(spec.Username, relPath)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(target)
}

func (m *MockBackend) WriteFile(ctx context.Context, spec ContainerSpec, relPath string, data []byte) error {
	target, err := m.resolvePath(spec.Username, relPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.WriteFile(target, data, 0o600)
}

func (m *MockBackend) Mkdir(ctx context.Context, spec ContainerSpec, relPath string) error {
	target, err := m.resolvePath(spec.Username, relPath)
	if err != nil {
		return err
	}
	return os.MkdirAll(target, 0o700)
}

func (m *MockBackend) Rename(ctx context.Context, spec ContainerSpec, oldRel, newRel string) error {
	oldTarget, err := m.resolvePath(spec.Username, oldRel)
	if err != nil {
		return err
	}
	newTarget, err := m.resolvePath(spec.Username, newRel)
	if err != nil {
		return err
	}
	return os.Rename(oldTarget, newTarget)
}

func (m *MockBackend) DeletePath(ctx context.Context, spec ContainerSpec, relPath string) error {
	cleaned, err := CleanRelPath(relPath)
	if err != nil || cleaned == "" {
		return ErrInvalidPath
	}
	target, err := m.resolvePath(spec.Username, cleaned)
	if err != nil {
		return err
	}
	return os.RemoveAll(target)
}

// OpenTerminal returns a safe sandboxed mock shell that operates only on the user's mock home directory.
func (m *MockBackend) OpenTerminal(ctx context.Context, spec ContainerSpec, cols, rows int) (TerminalSession, error) {
	pr, pw := io.Pipe()
	s := &mockTerminal{
		mock:     m,
		spec:     spec,
		cwd:      "",
		outR:     pr,
		outW:     pw,
		lineBuf:  bytes.NewBuffer(nil),
		stopChan: make(chan struct{}),
	}
	banner := fmt.Sprintf("\x1b[1;36mvlatop Debian %s (mock mode)\x1b[0m — usuario \x1b[1;32m%s\x1b[0m (sin sudo)\r\nEscribe 'help' para ver los comandos disponibles.\r\n%s",
		spec.DebianRelease, spec.Username, s.prompt())
	go func() {
		_, _ = s.outW.Write([]byte(banner))
	}()
	return s, nil
}

type mockTerminal struct {
	mu       sync.Mutex
	mock     *MockBackend
	spec     ContainerSpec
	cwd      string
	outR     *io.PipeReader
	outW     *io.PipeWriter
	lineBuf  *bytes.Buffer
	closed   bool
	stopChan chan struct{}
}

func (t *mockTerminal) prompt() string {
	dir := "~"
	if t.cwd != "" {
		dir = "~/" + t.cwd
	}
	return fmt.Sprintf("\x1b[1;32m%s@%s\x1b[0m:\x1b[1;34m%s\x1b[0m$ ", t.spec.Username, t.spec.Name, dir)
}

func (t *mockTerminal) Read(b []byte) (int, error) {
	return t.outR.Read(b)
}

func (t *mockTerminal) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return 0, io.ErrClosedPipe
	}
	for _, ch := range b {
		switch ch {
		case '\r', '\n':
			cmd := strings.TrimSpace(t.lineBuf.String())
			t.lineBuf.Reset()
			_, _ = t.outW.Write([]byte("\r\n"))
			out := t.execMock(cmd)
			if out != "" {
				_, _ = t.outW.Write([]byte(out + "\r\n"))
			}
			if !t.closed {
				_, _ = t.outW.Write([]byte(t.prompt()))
			}
		case 0x7f, 0x08: // backspace
			if t.lineBuf.Len() > 0 {
				buf := t.lineBuf.Bytes()
				t.lineBuf.Truncate(len(buf) - 1)
				_, _ = t.outW.Write([]byte("\b \b"))
			}
		default:
			if ch >= 32 && ch < 127 {
				t.lineBuf.WriteByte(ch)
				_, _ = t.outW.Write([]byte{ch})
			}
		}
	}
	return len(b), nil
}

func (t *mockTerminal) execMock(line string) string {
	if line == "" {
		return ""
	}
	parts := strings.Fields(line)
	cmd := parts[0]
	args := parts[1:]
	switch cmd {
	case "help":
		return "Comandos mock: ls, pwd, cd, cat, mkdir, touch, echo, whoami, uname, free, df, date, clear, exit"
	case "whoami":
		return t.spec.Username
	case "pwd":
		if t.cwd == "" {
			return "/home/" + t.spec.Username
		}
		return "/home/" + t.spec.Username + "/" + t.cwd
	case "uname":
		arch := runtime.GOARCH
		switch arch {
		case "amd64":
			arch = "x86_64"
		case "arm64":
			arch = "aarch64"
		}
		return fmt.Sprintf("Linux %s 6.12-debian-%s %s GNU/Linux (mock)", t.spec.Name, t.spec.DebianRelease, arch)
	case "free":
		return fmt.Sprintf("Mem: %dMi total, 42Mi used, %dMi available", t.spec.MemoryMB, max(0, t.spec.MemoryMB-42))
	case "df":
		return fmt.Sprintf("btrfs-userhome  %dG  used  available  /home/%s", t.spec.DiskGB, t.spec.Username)
	case "date":
		return time.Now().Format(time.RFC1123)
	case "clear":
		return "\x1b[2J\x1b[H"
	case "ls":
		target := t.cwd
		if len(args) > 0 {
			if strings.HasPrefix(args[0], "/") {
				target = strings.TrimPrefix(args[0], "/")
			} else {
				target = path.Join(t.cwd, args[0])
			}
		}
		entries, err := t.mock.ListDir(context.Background(), t.spec, target)
		if err != nil {
			return "ls: " + err.Error()
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir {
				names = append(names, "\x1b[1;34m"+e.Name+"/\x1b[0m")
			} else {
				names = append(names, e.Name)
			}
		}
		return strings.Join(names, "  ")
	case "cd":
		if len(args) == 0 || args[0] == "~" {
			t.cwd = ""
			return ""
		}
		next := path.Join(t.cwd, args[0])
		if next == "." || next == "/" {
			next = ""
		}
		cleaned, err := CleanRelPath(next)
		if err != nil {
			return "cd: ruta no permitida"
		}
		abs, err := t.mock.resolvePath(t.spec.Username, cleaned)
		if err != nil {
			return "cd: ruta no permitida"
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return "cd: no existe el directorio"
		}
		t.cwd = cleaned
		return ""
	case "mkdir":
		if len(args) == 0 {
			return "mkdir: falta el nombre"
		}
		if err := t.mock.Mkdir(context.Background(), t.spec, path.Join(t.cwd, args[0])); err != nil {
			return "mkdir: " + err.Error()
		}
		return ""
	case "touch":
		if len(args) == 0 {
			return "touch: falta el archivo"
		}
		if err := t.mock.WriteFile(context.Background(), t.spec, path.Join(t.cwd, args[0]), []byte("")); err != nil {
			return "touch: " + err.Error()
		}
		return ""
	case "cat":
		if len(args) == 0 {
			return "cat: falta el archivo"
		}
		data, err := t.mock.ReadFile(context.Background(), t.spec, path.Join(t.cwd, args[0]))
		if err != nil {
			return "cat: " + err.Error()
		}
		return strings.ReplaceAll(string(data), "\n", "\r\n")
	case "echo":
		return strings.Join(args, " ")
	case "sudo":
		return "sudo: no tienes permisos de root en vlatop. Usa la App Store del sistema."
	case "exit":
		_ = t.Close()
		return "Sesión cerrada."
	default:
		return fmt.Sprintf("bash: %s: comando no disponible en modo mock (en Incus real tendrás Debian completo)", cmd)
	}
}

func (t *mockTerminal) Resize(cols, rows int) error {
	return nil
}

func (t *mockTerminal) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	close(t.stopChan)
	return t.outW.Close()
}

func (m *MockBackend) pkgFile(username string) string {
	return filepath.Join(m.homeDir(username), ".vlatop_packages")
}

func (m *MockBackend) readMockPkgs(username string) map[string]bool {
	res := make(map[string]bool)
	raw, err := os.ReadFile(m.pkgFile(username))
	if err != nil {
		return res
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			res[line] = true
		}
	}
	return res
}

func (m *MockBackend) writeMockPkgs(username string, pkgs map[string]bool) error {
	var list []string
	for k := range pkgs {
		list = append(list, k)
	}
	sort.Strings(list)
	if err := os.MkdirAll(m.homeDir(username), 0o700); err != nil {
		return err
	}
	return os.WriteFile(m.pkgFile(username), []byte(strings.Join(list, "\n")+"\n"), 0o600)
}

func (m *MockBackend) InstallPackage(ctx context.Context, spec ContainerSpec, pkgName string, repo *AptSource) error {
	if err := ValidatePackageName(pkgName); err != nil {
		return err
	}
	if repo != nil {
		if err := ValidateHTTPSURL(repo.RepoURL); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pkgs := m.readMockPkgs(spec.Username)
	pkgs[pkgName] = true
	return m.writeMockPkgs(spec.Username, pkgs)
}

func (m *MockBackend) RemovePackage(ctx context.Context, spec ContainerSpec, pkgName string) error {
	if err := ValidatePackageName(pkgName); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	pkgs := m.readMockPkgs(spec.Username)
	delete(pkgs, pkgName)
	return m.writeMockPkgs(spec.Username, pkgs)
}

func (m *MockBackend) ListInstalledPackages(ctx context.Context, spec ContainerSpec) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pkgs := m.readMockPkgs(spec.Username)
	out := make([]string, 0, len(pkgs))
	for k := range pkgs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

func (m *MockBackend) EnsureGUI(ctx context.Context, spec ContainerSpec) error {
	return nil
}

func (m *MockBackend) LaunchGUIApp(ctx context.Context, spec ContainerSpec, pkgName, execCmd string, display int) (*GUISession, error) {
	if err := ValidatePackageName(pkgName); err != nil {
		return nil, err
	}
	if err := ValidateExecCmd(execCmd); err != nil {
		return nil, err
	}
	if display < 100 || display > 999 {
		display = 100
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mc, ok := m.containers[spec.Name]
	if !ok {
		mc = &mockContainer{exists: true, running: true, memoryLimitMB: spec.MemoryMB, cpus: spec.CPUs, diskLimitGB: spec.DiskGB}
		m.containers[spec.Name] = mc
	}
	if mc.guiDisplays == nil {
		mc.guiDisplays = make(map[int]string)
	}
	mc.guiDisplays[display] = pkgName
	mc.running = true
	mc.memoryUsedMB = 42 + int64(len(mc.guiDisplays))*210
	return &GUISession{
		ID:        fmt.Sprintf("%s-d%d", spec.Username, display),
		PkgName:   pkgName,
		ExecCmd:   execCmd,
		Display:   display,
		TargetURL: "",
		Mode:      m.Mode(),
		Running:   true,
		StartedAt: time.Now().Unix(),
	}, nil
}

func (m *MockBackend) StopGUI(ctx context.Context, spec ContainerSpec, display int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if mc, ok := m.containers[spec.Name]; ok && mc.guiDisplays != nil {
		delete(mc.guiDisplays, display)
		if mc.running {
			mc.memoryUsedMB = 42 + int64(len(mc.guiDisplays))*210
		}
	}
	return nil
}


