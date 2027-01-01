package config

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds runtime configuration for the vlatop daemon.
type Config struct {
	ListenAddr     string      `yaml:"listen_addr"`
	DataDir        string      `yaml:"data_dir"`
	DBPath         string      `yaml:"db_path"`
	IdleTimeout    string      `yaml:"idle_timeout"`
	SecureCookies  bool        `yaml:"secure_cookies"`
	MaxUploadBytes int64       `yaml:"max_upload_bytes"`
	Incus          IncusConfig `yaml:"incus"`
}

// IncusConfig configures the container backend and default resource quotas.
type IncusConfig struct {
	Mode            string `yaml:"mode"` // "incus" or "mock"
	SocketPath      string `yaml:"socket_path"`
	Binary          string `yaml:"binary"`
	StorageDriver   string `yaml:"storage_driver"` // "btrfs"
	StoragePool     string `yaml:"storage_pool"`
	DefaultDiskGB   int    `yaml:"default_disk_gb"`
	DefaultMemoryMB int    `yaml:"default_memory_mb"`
	DefaultCPUs     int    `yaml:"default_cpus"`
	ImageRemote     string `yaml:"image_remote"`
	MockRootDir     string `yaml:"mock_root_dir"`
	NetworkIsolate     *bool  `yaml:"network_isolate"`
	NetworkName        string `yaml:"network_name"`
	NetworkSubnet      string `yaml:"network_subnet"`
	NetworkACL         string `yaml:"network_acl"`
	NetworkDNS         string `yaml:"network_dns"`
	IPv6Translator     *bool  `yaml:"ipv6_translator"`
	IPv6TranslatorPort int    `yaml:"ipv6_translator_port"`
}

// IsolationEnabled returns true when container network isolation is enabled (default true).
func (c IncusConfig) IsolationEnabled() bool {
	if c.NetworkIsolate == nil {
		return true
	}
	return *c.NetworkIsolate
}

// IPv6TranslatorEnabled returns true when the host dual-stack IPv4->IPv6 proxy translator is enabled (default true).
func (c IncusConfig) IPv6TranslatorEnabled() bool {
	if c.IPv6Translator == nil {
		return true
	}
	return *c.IPv6Translator
}

func boolPtr(v bool) *bool { return &v }

// Default returns sensible production defaults tailored for a lightweight multi-user host.
func Default() *Config {
	dataDir := "./data"
	return &Config{
		ListenAddr:     ":8080",
		DataDir:        dataDir,
		DBPath:         filepath.Join(dataDir, "vlatop.db"),
		IdleTimeout:    "1h",
		SecureCookies:  false,
		MaxUploadBytes: 50 * 1024 * 1024, // 50 MB
		Incus: IncusConfig{
			Mode:               "incus",
			SocketPath:         "/var/lib/incus/unix.socket",
			Binary:             "incus",
			StorageDriver:      "btrfs",
			StoragePool:        "vlatop-btrfs",
			DefaultDiskGB:      10,
			DefaultMemoryMB:    1024,
			DefaultCPUs:        2,
			ImageRemote:        "images",
			MockRootDir:        filepath.Join(dataDir, "mock-homes"),
			NetworkIsolate:     boolPtr(true),
			NetworkName:        "vlatopbr0",
			NetworkSubnet:      "10.214.0.1/24",
			NetworkACL:         "vlatop-isolated",
			NetworkDNS:         "1.1.1.1,9.9.9.9",
			IPv6Translator:     boolPtr(true),
			IPv6TranslatorPort: 3128,
		},
	}
}

// Load reads a YAML configuration file on top of Default(). If path does not exist, defaults are returned.
func Load(path string) (*Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	if cfg.DataDir == "" {
		cfg.DataDir = "./data"
	}
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(cfg.DataDir, "vlatop.db")
	}
	if cfg.IdleTimeout == "" {
		cfg.IdleTimeout = "1h"
	}
	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = 50 * 1024 * 1024
	}
	if cfg.Incus.Mode == "" {
		cfg.Incus.Mode = "incus"
	}
	if cfg.Incus.Binary == "" {
		cfg.Incus.Binary = "incus"
	}
	if cfg.Incus.StorageDriver == "" {
		cfg.Incus.StorageDriver = "btrfs"
	}
	if cfg.Incus.StoragePool == "" {
		cfg.Incus.StoragePool = "vlatop-btrfs"
	}
	if cfg.Incus.DefaultDiskGB <= 0 {
		cfg.Incus.DefaultDiskGB = 10
	}
	if cfg.Incus.DefaultMemoryMB <= 0 {
		cfg.Incus.DefaultMemoryMB = 1024
	}
	if cfg.Incus.DefaultCPUs <= 0 {
		cfg.Incus.DefaultCPUs = 2
	}
	if cfg.Incus.ImageRemote == "" {
		cfg.Incus.ImageRemote = "images"
	}
	if cfg.Incus.MockRootDir == "" {
		cfg.Incus.MockRootDir = filepath.Join(cfg.DataDir, "mock-homes")
	}
	if cfg.Incus.NetworkIsolate == nil {
		cfg.Incus.NetworkIsolate = boolPtr(true)
	}
	if cfg.Incus.NetworkName == "" {
		cfg.Incus.NetworkName = "vlatopbr0"
	}
	if cfg.Incus.NetworkSubnet == "" {
		cfg.Incus.NetworkSubnet = "10.214.0.1/24"
	}
	if cfg.Incus.NetworkACL == "" {
		cfg.Incus.NetworkACL = "vlatop-isolated"
	}
	if cfg.Incus.NetworkDNS == "" {
		cfg.Incus.NetworkDNS = "1.1.1.1,9.9.9.9"
	}
	if cfg.Incus.IPv6Translator == nil {
		cfg.Incus.IPv6Translator = boolPtr(true)
	}
	if cfg.Incus.IPv6TranslatorPort <= 0 {
		cfg.Incus.IPv6TranslatorPort = 3128
	}
	return cfg, nil
}

// ParseIdleTimeout returns the parsed idle shutdown duration (default 1h).
func (c *Config) ParseIdleTimeout() time.Duration {
	d, err := time.ParseDuration(c.IdleTimeout)
	if err != nil || d <= 0 {
		return time.Hour
	}
	return d
}

// Save writes the configuration to path in YAML format.
func (c *Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write config %q: %w", path, err)
	}
	return nil
}
