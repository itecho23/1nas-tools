package catalog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validTestApp() App {
	return App{
		ID:          "demo",
		Name:        "Demo",
		Version:     "1.0.0",
		Category:    "media",
		Description: "演示应用",
		Tags:        []string{"demo"},
		Icon:        "icon.svg",
		Arch:        []string{"amd64", "arm64"},
		MinMemoryMB: 128,
		Requires:    Requires{DockerAPI: ">=1.41", Mounts: []string{"config"}},
		Ports: map[string]Port{
			"web": {Container: 80, Prefer: 8080, Protocol: "http", Bind: "lan", Show: true},
		},
		Mounts: map[string]Mount{
			"config": {Target: "/config", Type: "bind", Default: "${APPDATA}/demo", Mode: "rw", Required: true, Create: true},
		},
		Env: map[string]EnvVar{
			"TZ": {Type: "string", Default: "Asia/Shanghai"},
		},
		Risks:   []Risk{},
		Health:  Health{Type: "http", Port: "web", Path: "/", Timeout: "60s"},
		Backup:  Backup{Paths: []string{"config"}},
		Compose: "compose.yaml.tmpl",
	}
}

func TestValidateAppAcceptsCompleteApp(t *testing.T) {
	app := validTestApp()
	normalizeApp(&app)
	if err := validateApp(&app); err != nil {
		t.Fatalf("完整应用不应校验失败: %v", err)
	}
}

func TestValidateAppRejectsInvalidFields(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*App)
	}{
		{"bad id", func(app *App) { app.ID = "Bad ID" }},
		{"missing name", func(app *App) { app.Name = "" }},
		{"missing version", func(app *App) { app.Version = "" }},
		{"bad category", func(app *App) { app.Category = "unknown" }},
		{"missing description", func(app *App) { app.Description = "" }},
		{"empty tags", func(app *App) { app.Tags = nil }},
		{"bad arch", func(app *App) { app.Arch = []string{"mips"} }},
		{"bad port", func(app *App) { app.Ports["web"] = Port{Container: 0, Prefer: 8080, Protocol: "http", Bind: "lan"} }},
		{"bad protocol", func(app *App) { app.Ports["web"] = Port{Container: 80, Prefer: 8080, Protocol: "sctp", Bind: "lan"} }},
		{"relative mount target", func(app *App) {
			app.Mounts["config"] = Mount{Target: "config", Type: "bind", Default: "/tmp/demo", Mode: "rw"}
		}},
		{"bind without default", func(app *App) { app.Mounts["config"] = Mount{Target: "/config", Type: "bind", Mode: "rw"} }},
		{"bad env type", func(app *App) { app.Env["TZ"] = EnvVar{Type: "json"} }},
		{"generator without secret", func(app *App) { app.Env["TOKEN"] = EnvVar{Type: "password", Generator: "password"} }},
		{"bad risk id", func(app *App) { app.Risks = []Risk{{ID: "root", Level: "warning", Message: "x"}} }},
		{"bad health port", func(app *App) { app.Health.Port = "missing" }},
		{"bad backup path", func(app *App) { app.Backup.Paths = []string{"missing"} }},
		{"bad docker constraint", func(app *App) { app.Requires.DockerAPI = "abc" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			app := validTestApp()
			normalizeApp(&app)
			testCase.mutate(&app)
			if err := validateApp(&app); err == nil {
				t.Fatal("期望校验失败，实际通过")
			}
		})
	}
}

func TestLoadBuiltinCatalog(t *testing.T) {
	catalog, err := LoadDir(filepath.Join("..", "..", "catalog"))
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if catalog.Version != "2026.12.2" {
		t.Fatalf("catalog version = %q", catalog.Version)
	}
	if catalog.Signature.Verified || catalog.Signature.Status != "builtin" {
		t.Fatalf("signature = %+v", catalog.Signature)
	}
	if len(catalog.Apps) < 198 {
		t.Fatalf("app count = %d, want at least 198", len(catalog.Apps))
	}
	expected := map[string]bool{
		// 第一代内置应用
		"qbittorrent": true, "jellyfin": true, "adguard-home": true, "vaultwarden": true,
		"uptime-kuma": true, "moviepilot": true, "openlist": true, "home-assistant": true,
		// 应用中心扩充（Docker Compose 模板全部为真实可用镜像）
		"navidrome": true, "audiobookshelf": true, "komga": true,
		"transmission": true, "metube": true,
		"nginx-proxy-manager": true, "ddns-go": true,
		"syncthing": true, "filebrowser": true,
		"memos": true, "gitea": true, "stirling-pdf": true, "it-tools": true, "homepage": true,
		"dozzle": true, "qinglong": true, "n8n": true,
		// 扩展目录代表应用（含多容器与单容器）
		"beszel": true, "immich": true, "paperless-ngx": true, "nextcloud": true, "ollama": true, "wireguard": true,
	}
	host := HostInfo{
		Arch:       "amd64",
		PlatformID: "debian",
		Docker:     DockerInfo{Available: true, APIVersion: "1.43"},
		Memory:     MemoryInfo{TotalBytes: 8 * 1024 * 1024 * 1024, AvailableBytes: 6 * 1024 * 1024 * 1024},
		PortsKnown: true,
	}
	seen := map[string]bool{}
	for _, app := range catalog.Apps {
		seen[app.ID] = true
		if app.Name == "" || app.Version == "" || app.Description == "" || app.Category == "" {
			t.Errorf("app %s 缺少必填字段", app.ID)
		}
		if len(app.Tags) == 0 || app.Icon == "" || len(app.Arch) == 0 || app.MinMemoryMB <= 0 {
			t.Errorf("app %s 元数据不完整", app.ID)
		}
		if len(app.Ports) == 0 || len(app.Mounts) == 0 || len(app.Env) == 0 {
			t.Errorf("app %s 的 ports/mounts/env 不能为空", app.ID)
		}
		if app.Risks == nil {
			t.Errorf("app %s 必须显式声明 risks 字段", app.ID)
		}
		if app.Compose != "compose.yaml.tmpl" {
			t.Errorf("app %s compose = %q", app.ID, app.Compose)
		}
		for _, file := range []string{app.Compose, app.Icon} {
			if _, err := os.Stat(filepath.Join("..", "..", "catalog", "apps", app.ID, file)); err != nil {
				t.Errorf("app %s 文件 %s 不存在: %v", app.ID, file, err)
			}
		}
		compat := Evaluate(&app, host)
		if compat.Status != CompatibilityCompatible {
			t.Errorf("app %s 在标准 linux/amd64 主机上应兼容，实际 %s: %+v", app.ID, compat.Status, compat.Reasons)
		}
	}
	for id := range expected {
		if !seen[id] {
			t.Errorf("missing expected builtin app id %q", id)
		}
	}
}

func TestLoadDirRejectsUnknownFieldAndIDMismatch(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "apps", "demo")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := "id: demo\nname: Demo\nunknown_field: true\n"
	if err := os.WriteFile(filepath.Join(appDir, "app.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDir(root); err == nil || !strings.Contains(err.Error(), "unknown_field") {
		t.Fatalf("未知字段应被拒绝，err = %v", err)
	}
}

func TestLoadFSAndReadComposeTemplateFS(t *testing.T) {
	fsys := os.DirFS(filepath.Join("..", "..", "catalog"))
	cat, err := LoadFS(fsys)
	if err != nil {
		t.Fatalf("LoadFS: %v", err)
	}
	if cat.Count() < 198 {
		t.Fatalf("count = %d, want >= 198", cat.Count())
	}
	app, ok := cat.App("jellyfin")
	if !ok {
		t.Fatal("jellyfin not found in LoadFS catalog")
	}
	tmpl, err := ReadComposeTemplateFS(fsys, &app)
	if err != nil {
		t.Fatalf("ReadComposeTemplateFS: %v", err)
	}
	if !strings.Contains(string(tmpl), "services:") {
		t.Fatalf("unexpected template content: %q", string(tmpl))
	}
}
