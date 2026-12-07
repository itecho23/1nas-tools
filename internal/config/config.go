// Package config loads panel configuration from built-in defaults, an
// optional YAML file and environment variables. Environment variables always
// take precedence over the file.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/installmode"
)

const (
	// DefaultPort is the default HTTP port of the panel.
	DefaultPort = 9080
	// DefaultHost binds all interfaces inside the container. The install
	// script publishes the port on a LAN address only.
	DefaultHost = "0.0.0.0"
)

// Duration is a YAML friendly time.Duration.
type Duration time.Duration

// Value returns the wrapped duration.
func (d Duration) Value() time.Duration { return time.Duration(d) }

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if err := value.Decode(&raw); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// Config is the root configuration.
type Config struct {
	// Mode is the detected Install_Mode. It is not serialised; callers pass
	// it through LoadOptions so validation and defaults match the deployment.
	Mode       installmode.Mode `yaml:"-"`
	Server     ServerConfig     `yaml:"server"`
	DataDir    string           `yaml:"data_dir"`
	HostRoot   string           `yaml:"host_root"`
	DockerHost string           `yaml:"docker_host"`
	Log        LogConfig        `yaml:"log"`
	Auth       AuthConfig       `yaml:"auth"`
	Doctor     DoctorConfig     `yaml:"doctor"`
}

// ServerConfig controls the HTTP listener.
type ServerConfig struct {
	Host          string `yaml:"host"`
	Port          int    `yaml:"port"`
	SecureCookies bool   `yaml:"secure_cookies"`
}

// portMu guards Server.Port after startup: the setup wizard can move the
// panel to another port while background goroutines (update checks, settings
// reads) read it.
var portMu sync.RWMutex

// ListenPort returns the current panel port; safe for concurrent use.
func (c *Config) ListenPort() int {
	portMu.RLock()
	defer portMu.RUnlock()
	return c.Server.Port
}

// SetListenPort changes the panel port; safe for concurrent use.
func (c *Config) SetListenPort(port int) {
	portMu.Lock()
	c.Server.Port = port
	portMu.Unlock()
}

// LogConfig controls structured logging.
type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// AuthConfig controls sessions and login throttling.
type AuthConfig struct {
	SessionTTL       Duration `yaml:"session_ttl"`
	LoginMaxAttempts int      `yaml:"login_max_attempts"`
	LoginWindow      Duration `yaml:"login_window"`
}

// DoctorConfig controls disk thresholds used by environment checks.
type DoctorConfig struct {
	MinFreeBytes  uint64 `yaml:"min_free_bytes"`
	WarnFreeBytes uint64 `yaml:"warn_free_bytes"`
}

// Default returns the baseline configuration.
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Host: DefaultHost,
			Port: DefaultPort,
		},
		DataDir:    "./data",
		HostRoot:   "/host",
		DockerHost: "unix:///var/run/docker.sock",
		Log: LogConfig{
			Level:  "info",
			Format: "json",
		},
		Auth: AuthConfig{
			SessionTTL:       Duration(24 * time.Hour),
			LoginMaxAttempts: 5,
			LoginWindow:      Duration(5 * time.Minute),
		},
		Doctor: DoctorConfig{
			MinFreeBytes:  2 * 1024 * 1024 * 1024,
			WarnFreeBytes: 10 * 1024 * 1024 * 1024,
		},
	}
}

// LoadOptions tunes Load for the detected deployment.
type LoadOptions struct {
	// Mode is the Install_Mode. It selects the baseline HostRoot and DataDir:
	// docker defaults to /host and /data, native to / and ./data. The zero
	// value keeps the historical defaults and skips mode-specific validation.
	Mode installmode.Mode
}

// Load reads the configuration. An explicit path is required to exist; when
// empty, PANEL_CONFIG is consulted and ./config.yaml is used opportunistically.
//
// LoadOptions is optional so existing callers keep compiling; pass it when the
// deployment mode is known so defaults and validation follow it.
func Load(path string, options ...LoadOptions) (*Config, error) {
	var opts LoadOptions
	if len(options) > 0 {
		opts = options[0]
	}
	cfg := Default()
	cfg.Mode = opts.Mode
	applyModeDefaults(cfg, opts.Mode)
	if path == "" {
		path = os.Getenv("PANEL_CONFIG")
	}
	explicit := path != ""
	if path == "" {
		for _, candidate := range []string{"config.yaml", "/data/config.yaml"} {
			if _, err := os.Stat(candidate); err == nil {
				path = candidate
				break
			}
		}
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			if explicit {
				return nil, fmt.Errorf("read config %s: %w", path, err)
			}
		} else if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	if err := applyEnv(cfg); err != nil {
		return nil, err
	}
	// When neither config.yaml nor PANEL_DOCKER_HOST changed the built-in
	// Linux default, auto-detect DOCKER_HOST / Docker CLI context / macOS
	// runtimes (Docker Desktop, OrbStack, Colima, Rancher Desktop).
	if os.Getenv("PANEL_DOCKER_HOST") == "" && cfg.DockerHost == "unix://"+host.DefaultDockerSocket {
		cfg.DockerHost = host.ResolveDockerHost("")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.Normalize(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// applyModeDefaults fills the values that depend on Install_Mode. It runs
// before the YAML file and environment are merged so both can override it.
func applyModeDefaults(cfg *Config, mode installmode.Mode) {
	switch mode {
	case installmode.ModeDocker:
		cfg.HostRoot = "/host"
		cfg.DataDir = "/data"
	case installmode.ModeNative:
		cfg.HostRoot = "/"
		cfg.DataDir = "./data"
	}
	cfg.Server.Host = DefaultHost
}

func applyEnv(cfg *Config) error {
	if v := os.Getenv("PANEL_PORT"); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("PANEL_PORT must be an integer: %w", err)
		}
		cfg.Server.Port = port
	}
	if v := os.Getenv("PANEL_BIND_ADDR"); v != "" {
		cfg.Server.Host = v
	}
	if v := os.Getenv("PANEL_DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if v := os.Getenv("PANEL_HOST_ROOT"); v != "" {
		cfg.HostRoot = v
	}
	if v := os.Getenv("PANEL_DOCKER_HOST"); v != "" {
		cfg.DockerHost = v
	}
	if v := os.Getenv("PANEL_LOG_LEVEL"); v != "" {
		cfg.Log.Level = v
	}
	if v := os.Getenv("PANEL_LOG_FORMAT"); v != "" {
		cfg.Log.Format = v
	}
	if v := os.Getenv("PANEL_SECURE_COOKIES"); v != "" {
		secure, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("PANEL_SECURE_COOKIES must be a boolean: %w", err)
		}
		cfg.Server.SecureCookies = secure
	}
	if v := os.Getenv("PANEL_SESSION_TTL"); v != "" {
		ttl, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("PANEL_SESSION_TTL must be a duration: %w", err)
		}
		cfg.Auth.SessionTTL = Duration(ttl)
	}
	return nil
}

// Validate checks value ranges.
func (c *Config) Validate() error {
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535, got %d", c.Server.Port)
	}
	switch strings.ToLower(c.Log.Level) {
	case "debug", "info", "warn", "error":
		c.Log.Level = strings.ToLower(c.Log.Level)
	default:
		return fmt.Errorf("log.level must be debug, info, warn or error, got %q", c.Log.Level)
	}
	switch strings.ToLower(c.Log.Format) {
	case "json", "text":
		c.Log.Format = strings.ToLower(c.Log.Format)
	default:
		return fmt.Errorf("log.format must be json or text, got %q", c.Log.Format)
	}
	if c.DataDir == "" {
		return fmt.Errorf("data_dir must not be empty")
	}
	// The Docker deployment mounts the host data directory at the same path
	// inside the container, so a relative path would resolve differently for
	// Panel and for the Docker daemon.
	if c.Mode == installmode.ModeDocker && !filepath.IsAbs(c.DataDir) {
		return fmt.Errorf("PANEL_DATA_DIR 不是绝对路径：请在 .env 中设置绝对路径 DATA_DIR")
	}
	if c.Auth.SessionTTL <= 0 {
		return fmt.Errorf("auth.session_ttl must be positive")
	}
	if c.Auth.LoginMaxAttempts <= 0 {
		return fmt.Errorf("auth.login_max_attempts must be positive")
	}
	if c.Auth.LoginWindow <= 0 {
		return fmt.Errorf("auth.login_window must be positive")
	}
	if c.Doctor.WarnFreeBytes != 0 && c.Doctor.WarnFreeBytes < c.Doctor.MinFreeBytes {
		return fmt.Errorf("doctor.warn_free_bytes must be >= doctor.min_free_bytes")
	}
	return nil
}

// Normalize converts relative paths to absolute paths.
func (c *Config) Normalize() error {
	dataDir, err := filepath.Abs(c.DataDir)
	if err != nil {
		return fmt.Errorf("resolve data_dir: %w", err)
	}
	c.DataDir = dataDir
	if c.HostRoot != "" {
		hostRoot, err := filepath.Abs(c.HostRoot)
		if err != nil {
			return fmt.Errorf("resolve host_root: %w", err)
		}
		c.HostRoot = hostRoot
	}
	return nil
}

// Address returns the listen address.
func (c *Config) Address() string {
	return net.JoinHostPort(c.Server.Host, strconv.Itoa(c.Server.Port))
}
