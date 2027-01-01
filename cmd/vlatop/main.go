package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/despachovault/vlatop"
	"github.com/despachovault/vlatop/internal/auth"
	"github.com/despachovault/vlatop/internal/config"
	"github.com/despachovault/vlatop/internal/desktop"
	"github.com/despachovault/vlatop/internal/incus"
	"github.com/despachovault/vlatop/internal/netproxy"
	"github.com/despachovault/vlatop/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "init":
		runInit(args)
	case "serve":
		runServe(args)
	case "admin":
		runAdmin(args)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "Comando desconocido: %s\n", cmd)
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`vlatop — Escritorio web ligero sobre contenedores Debian en Incus

Uso:
  vlatop init [--config config.yaml] [--mock]
      Inicializa la configuración, detecta y fija la última Debian estable y prepara el pool Btrfs.

  vlatop serve [--config config.yaml] [--listen :8080] [--mock]
      Inicia el servidor web de vlatop y el monitor de apagado por inactividad (1 h).

  vlatop admin token create [--config config.yaml] [--label "mi-pc"]
      Genera un token de acceso a /admin válido por 1 semana (se muestra una sola vez).

  vlatop admin token list [--config config.yaml]
      Lista los tokens /admin registrados.

  vlatop admin token revoke <id|all> [--config config.yaml]
      Revoca uno o todos los tokens /admin activos.

  vlatop admin user create --username <name> --password <pass> [--disk 10] [--ram 1024] [--cpus 2]
      Crea un usuario desde terminal.`)
}

func openDeps(cfgPath string, forceMock bool) (*config.Config, *store.Store, *auth.Service, incus.Backend) {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("error cargando config: %v", err)
	}
	if forceMock {
		cfg.Incus.Mode = "mock"
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("error abriendo sqlite: %v", err)
	}
	authSvc := auth.New(st, cfg.SecureCookies)

	var backend incus.Backend
	if strings.EqualFold(cfg.Incus.Mode, "mock") {
		backend = incus.NewMock(cfg.Incus.MockRootDir)
	} else {
		backend = incus.NewReal(cfg.Incus)
	}
	return cfg, st, authSvc, backend
}

func ensurePinnedDebian(ctx context.Context, st *store.Store, backend incus.Backend) string {
	val, err := st.GetSetting(store.SettingDebianRelease)
	if err == nil && incus.IsStableCandidate(val) {
		return val
	}
	rel, err := backend.DetectLatestStableDebian(ctx)
	if err != nil || !incus.IsStableCandidate(rel) {
		rel = "trixie"
	}
	_ = st.SetSetting(store.SettingDebianRelease, rel)
	return rel
}

func runInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	cfgPath := fs.String("config", "config.yaml", "Ruta al archivo config.yaml")
	mock := fs.Bool("mock", false, "Usar backend simulado sin Incus")
	_ = fs.Parse(args)

	cfg, st, _, backend := openDeps(*cfgPath, *mock)
	defer st.Close()

	if _, err := os.Stat(*cfgPath); os.IsNotExist(err) {
		if err := cfg.Save(*cfgPath); err != nil {
			log.Fatalf("error guardando %s: %v", *cfgPath, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	rel := ensurePinnedDebian(ctx, st, backend)
	if err := backend.EnsurePool(ctx); err != nil {
		log.Printf("aviso preparando pool %s (%s): %v", cfg.Incus.StoragePool, cfg.Incus.StorageDriver, err)
	}
	if err := backend.EnsureNetwork(ctx); err != nil {
		log.Printf("aviso preparando red aislada %s (ACL %s): %v", cfg.Incus.NetworkName, cfg.Incus.NetworkACL, err)
	}
	netStatus := "desactivado"
	if cfg.Incus.IsolationEnabled() {
		netStatus = fmt.Sprintf("aislada (%s, %s, ACL %s — solo Internet)",
			cfg.Incus.NetworkName, cfg.Incus.NetworkSubnet, cfg.Incus.NetworkACL)
	}
	fmt.Printf("vlatop inicializado correctamente.\n")
	fmt.Printf("  Configuración : %s\n", *cfgPath)
	fmt.Printf("  Base de datos : %s\n", cfg.DBPath)
	fmt.Printf("  Backend       : %s (pool %s/%s)\n", backend.Mode(), cfg.Incus.StorageDriver, cfg.Incus.StoragePool)
	fmt.Printf("  Red           : %s\n", netStatus)
	fmt.Printf("  Debian fijada : %s (no cambiará automáticamente)\n", rel)
	fmt.Printf("  Cuota defecto : %d GB Btrfs · %d MB RAM · %d vCPU · idle %s\n",
		cfg.Incus.DefaultDiskGB, cfg.Incus.DefaultMemoryMB, cfg.Incus.DefaultCPUs, cfg.IdleTimeout)
	fmt.Printf("\nSiguiente paso: genera un token para /admin con:\n  vlatop admin token create --config %s\n", *cfgPath)
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfgPath := fs.String("config", "config.yaml", "Ruta al archivo config.yaml")
	listen := fs.String("listen", "", "Dirección de escucha (ej. :8080)")
	mock := fs.Bool("mock", false, "Usar backend simulado sin Incus")
	_ = fs.Parse(args)

	cfg, st, authSvc, backend := openDeps(*cfgPath, *mock)
	defer st.Close()
	if *listen != "" {
		cfg.ListenAddr = *listen
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rel := ensurePinnedDebian(ctx, st, backend)
	_ = backend.EnsurePool(ctx)
	if backend.Mode() == "incus" && cfg.Incus.IsolationEnabled() {
		if err := backend.EnsureNetwork(ctx); err != nil {
			log.Fatalf("error crítico preparando red aislada %s (ACL %s): %v", cfg.Incus.NetworkName, cfg.Incus.NetworkACL, err)
		}
	}

	var proxySrv *netproxy.Server
	if backend.Mode() == "incus" && cfg.Incus.IsolationEnabled() && cfg.Incus.IPv6TranslatorEnabled() {
		gwIP, err := incus.GatewayIPFromCIDR(cfg.Incus.NetworkSubnet)
		if err != nil {
			log.Fatalf("error subred para traductor IPv6: %v", err)
		}
		proxyAddr := net.JoinHostPort(gwIP, strconv.Itoa(cfg.Incus.IPv6TranslatorPort))
		proxySrv = netproxy.NewServer(proxyAddr)
		go func() {
			log.Printf("traductor IPv4→IPv6 escuchando en http://%s (host_ipv6=%v)", proxyAddr, netproxy.HasGlobalIPv6())
			if err := proxySrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("aviso traductor IPv4→IPv6 (%s): %v", proxyAddr, err)
			}
		}()
	}

	srv := desktop.NewServer(cfg, st, authSvc, backend, vlatop.WebAssets)
	if mins, err := st.GetSetting(store.SettingIdleMinutes); err == nil {
		if m, err := strconv.Atoi(mins); err == nil && m >= 5 {
			srv.Tracker().SetTimeout(time.Duration(m) * time.Minute)
		}
	}
	go srv.Tracker().Run(ctx)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("vlatop escuchando en http://%s (modo=%s, debian=%s, idle=%s)",
			cfg.ListenAddr, backend.Mode(), rel, srv.Tracker().GetTimeout())
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("error servidor HTTP: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("deteniendo vlatop...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if proxySrv != nil {
		_ = proxySrv.Shutdown(shutCtx)
	}
	_ = httpServer.Shutdown(shutCtx)
}

func runAdmin(args []string) {
	if len(args) < 1 {
		usage()
		os.Exit(1)
	}
	switch args[0] {
	case "token":
		runAdminToken(args[1:])
	case "user":
		runAdminUser(args[1:])
	default:
		usage()
		os.Exit(1)
	}
}

func runAdminToken(args []string) {
	if len(args) < 1 {
		usage()
		os.Exit(1)
	}
	action := args[0]
	rest := args[1:]

	switch action {
	case "create":
		fs := flag.NewFlagSet("admin token create", flag.ExitOnError)
		cfgPath := fs.String("config", "config.yaml", "Ruta a config.yaml")
		label := fs.String("label", "cli-admin", "Etiqueta descriptiva")
		_ = fs.Parse(rest)

		_, st, authSvc, _ := openDeps(*cfgPath, false)
		defer st.Close()
		raw, rec, err := authSvc.CreateAdminToken(*label)
		if err != nil {
			log.Fatalf("error creando token: %v", err)
		}
		fmt.Printf("Token /admin creado (ID %d, etiqueta %q):\n\n  %s\n\n", rec.ID, rec.Label, raw)
		fmt.Printf("Caduca: %s (7 días)\n", time.Unix(rec.ExpiresAt, 0).Format(time.RFC1123))
		fmt.Println("Guárdalo ahora: solo se almacena su hash SHA-256 y no volverá a mostrarse.")

	case "list":
		fs := flag.NewFlagSet("admin token list", flag.ExitOnError)
		cfgPath := fs.String("config", "config.yaml", "Ruta a config.yaml")
		_ = fs.Parse(rest)

		_, st, _, _ := openDeps(*cfgPath, false)
		defer st.Close()
		tokens, err := st.ListAdminTokens()
		if err != nil {
			log.Fatalf("error listando tokens: %v", err)
		}
		if len(tokens) == 0 {
			fmt.Println("No hay tokens /admin registrados.")
			return
		}
		for _, t := range tokens {
			status := "activo"
			if t.RevokedAt > 0 {
				status = "revocado"
			} else if time.Now().Unix() >= t.ExpiresAt {
				status = "caducado"
			}
			fmt.Printf("ID=%d  label=%q  estado=%s  caduca=%s\n",
				t.ID, t.Label, status, time.Unix(t.ExpiresAt, 0).Format("2006-01-02 15:04"))
		}

	case "revoke":
		if len(rest) < 1 {
			fmt.Fprintln(os.Stderr, "Uso: vlatop admin token revoke <id|all> [--config config.yaml]")
			os.Exit(1)
		}
		target := rest[0]
		fs := flag.NewFlagSet("admin token revoke", flag.ExitOnError)
		cfgPath := fs.String("config", "config.yaml", "Ruta a config.yaml")
		_ = fs.Parse(rest[1:])

		_, st, _, _ := openDeps(*cfgPath, false)
		defer st.Close()
		if target == "all" {
			n, err := st.RevokeAllAdminTokens()
			if err != nil {
				log.Fatalf("error revocando tokens: %v", err)
			}
			fmt.Printf("Revocados %d tokens /admin.\n", n)
			return
		}
		id, err := strconv.ParseInt(target, 10, 64)
		if err != nil {
			log.Fatalf("ID inválido: %s", target)
		}
		if err := st.RevokeAdminToken(id); err != nil {
			log.Fatalf("error revocando token %d: %v", id, err)
		}
		fmt.Printf("Token %d revocado.\n", id)
	default:
		usage()
		os.Exit(1)
	}
}

func runAdminUser(args []string) {
	if len(args) < 1 || args[0] != "create" {
		usage()
		os.Exit(1)
	}
	fs := flag.NewFlagSet("admin user create", flag.ExitOnError)
	cfgPath := fs.String("config", "config.yaml", "Ruta a config.yaml")
	username := fs.String("username", "", "Nombre de usuario (igual dentro de Debian)")
	password := fs.String("password", "", "Contraseña (mín. 8 caracteres)")
	disk := fs.Int("disk", 0, "Cuota Btrfs en GB (defecto config)")
	ram := fs.Int("ram", 0, "RAM máxima en MB (defecto config)")
	cpus := fs.Int("cpus", 0, "Número de vCPU (defecto config)")
	_ = fs.Parse(args[1:])

	cfg, st, _, _ := openDeps(*cfgPath, false)
	defer st.Close()
	name := strings.TrimSpace(strings.ToLower(*username))
	if err := auth.ValidateUsername(name); err != nil {
		log.Fatalf("%v", err)
	}
	hash, err := auth.HashPassword(*password)
	if err != nil {
		log.Fatalf("%v", err)
	}
	d, m, c := *disk, *ram, *cpus
	if d <= 0 {
		d = cfg.Incus.DefaultDiskGB
	}
	if m <= 0 {
		m = cfg.Incus.DefaultMemoryMB
	}
	if c <= 0 {
		c = cfg.Incus.DefaultCPUs
	}
	u := &store.User{
		Username:      name,
		DisplayName:   name,
		PasswordHash:  hash,
		DiskGB:        d,
		MemoryMB:      m,
		CPUs:          c,
		ContainerName: auth.ContainerName(name),
	}
	if err := st.CreateUser(u); err != nil {
		log.Fatalf("error creando usuario: %v", err)
	}
	fmt.Printf("Usuario %q creado (contenedor %s, %d GB Btrfs, %d MB RAM, %d vCPU).\n",
		u.Username, u.ContainerName, u.DiskGB, u.MemoryMB, u.CPUs)
}
