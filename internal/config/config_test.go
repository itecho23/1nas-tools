package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/installmode"
)

// clearPanelEnv unsets the variables Load reads so a test observes the
// built-in defaults regardless of the developer environment.
func clearPanelEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"PANEL_CONFIG", "PANEL_PORT", "PANEL_BIND_ADDR", "PANEL_DATA_DIR",
		"PANEL_HOST_ROOT", "PANEL_DOCKER_HOST", "PANEL_LOG_LEVEL", "PANEL_LOG_FORMAT",
		"PANEL_SECURE_COOKIES", "PANEL_SESSION_TTL",
	} {
		t.Setenv(name, "")
	}
}

func TestLoadModeDefaults(t *testing.T) {
	dataAbs, err := filepath.Abs("./data")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		mode     installmode.Mode
		hostRoot string
		dataDir  string
	}{
		{mode: installmode.ModeDocker, hostRoot: "/host", dataDir: "/data"},
		{mode: installmode.ModeNative, hostRoot: "/", dataDir: dataAbs},
	}
	for _, testCase := range cases {
		t.Run(string(testCase.mode), func(t *testing.T) {
			clearPanelEnv(t)
			cfg, err := Load("", LoadOptions{Mode: testCase.mode})
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Mode != testCase.mode {
				t.Fatalf("Mode = %q, want %q", cfg.Mode, testCase.mode)
			}
			if cfg.HostRoot != testCase.hostRoot {
				t.Fatalf("HostRoot = %q, want %q", cfg.HostRoot, testCase.hostRoot)
			}
			if cfg.DataDir != testCase.dataDir {
				t.Fatalf("DataDir = %q, want %q", cfg.DataDir, testCase.dataDir)
			}
			if cfg.Server.Host != "0.0.0.0" {
				t.Fatalf("Server.Host = %q, want 0.0.0.0", cfg.Server.Host)
			}
			if cfg.Server.Port != DefaultPort {
				t.Fatalf("Server.Port = %d, want %d", cfg.Server.Port, DefaultPort)
			}
		})
	}
}

func TestLoadModeEnvOverrides(t *testing.T) {
	clearPanelEnv(t)
	dataDir := t.TempDir()
	hostRoot := t.TempDir()
	t.Setenv("PANEL_PORT", "19080")
	t.Setenv("PANEL_DATA_DIR", dataDir)
	t.Setenv("PANEL_HOST_ROOT", hostRoot)
	t.Setenv("PANEL_BIND_ADDR", "127.0.0.1")

	cfg, err := Load("", LoadOptions{Mode: installmode.ModeDocker})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DataDir != dataDir {
		t.Fatalf("DataDir = %q, want %q", cfg.DataDir, dataDir)
	}
	if cfg.HostRoot != hostRoot {
		t.Fatalf("HostRoot = %q, want %q", cfg.HostRoot, hostRoot)
	}
	if cfg.Server.Host != "127.0.0.1" {
		t.Fatalf("Server.Host = %q, want 127.0.0.1", cfg.Server.Host)
	}
	if cfg.Server.Port != 19080 {
		t.Fatalf("Server.Port = %d, want 19080", cfg.Server.Port)
	}
}

func TestLoadDockerRejectsRelativeDataDir(t *testing.T) {
	clearPanelEnv(t)
	t.Setenv("PANEL_DATA_DIR", "./relative-data")
	_, err := Load("", LoadOptions{Mode: installmode.ModeDocker})
	if err == nil {
		t.Fatal("docker 模式下相对 PANEL_DATA_DIR 应报错")
	}
	const want = "PANEL_DATA_DIR 不是绝对路径：请在 .env 中设置绝对路径 DATA_DIR"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("错误信息 = %q，应包含 %q", err.Error(), want)
	}
}

func TestLoadNativeAcceptsRelativeDataDir(t *testing.T) {
	clearPanelEnv(t)
	t.Setenv("PANEL_DATA_DIR", "./native-data")
	want, err := filepath.Abs("./native-data")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Load("", LoadOptions{Mode: installmode.ModeNative})
	if err != nil {
		t.Fatalf("native 模式应接受相对 PANEL_DATA_DIR: %v", err)
	}
	if cfg.DataDir != want {
		t.Fatalf("DataDir = %q, want %q", cfg.DataDir, want)
	}
}

func TestDefaultValues(t *testing.T) {
	cfg := Default()
	if cfg.Server.Port != 9080 {
		t.Fatalf("default port = %d, want 9080", cfg.Server.Port)
	}
	if cfg.Server.Host != "0.0.0.0" {
		t.Fatalf("default host = %q", cfg.Server.Host)
	}
	if cfg.Auth.SessionTTL.Value() != 24*time.Hour {
		t.Fatalf("default session ttl = %s", cfg.Auth.SessionTTL.Value())
	}
}

func TestEnvOverrides(t *testing.T) {
	dataDir := t.TempDir()
	hostRoot := t.TempDir()
	t.Setenv("PANEL_PORT", "19080")
	t.Setenv("PANEL_DATA_DIR", dataDir)
	t.Setenv("PANEL_HOST_ROOT", hostRoot)
	t.Setenv("PANEL_LOG_LEVEL", "debug")

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Port != 19080 {
		t.Fatalf("port = %d, want 19080", cfg.Server.Port)
	}
	if cfg.DataDir != dataDir {
		t.Fatalf("data dir = %q, want %q", cfg.DataDir, dataDir)
	}
	if cfg.HostRoot != hostRoot {
		t.Fatalf("host root = %q, want %q", cfg.HostRoot, hostRoot)
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("log level = %q", cfg.Log.Level)
	}
}

func TestYAMLAndEnvPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	yamlBody := "server:\n  host: 127.0.0.1\n  port: 9999\ndata_dir: ./from-yaml\nlog:\n  format: text\nauth:\n  session_ttl: 1h\n"
	if err := os.WriteFile(path, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PANEL_PORT", "10001")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Port != 10001 {
		t.Fatalf("env must win, port = %d", cfg.Server.Port)
	}
	if cfg.Server.Host != "127.0.0.1" {
		t.Fatalf("yaml host = %q", cfg.Server.Host)
	}
	if cfg.Auth.SessionTTL.Value() != time.Hour {
		t.Fatalf("yaml ttl = %s", cfg.Auth.SessionTTL.Value())
	}
	if cfg.Log.Format != "text" {
		t.Fatalf("yaml log format = %q", cfg.Log.Format)
	}
}

func TestInvalidPort(t *testing.T) {
	t.Setenv("PANEL_PORT", "not-a-port")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error for invalid PANEL_PORT")
	}
}
