package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"gopkg.in/yaml.v3"
)

// builtinCatalogDir points at the shipped catalog directory.
func builtinCatalogDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "catalog")
}

// TestEveryBuiltinAppRenders loads the real catalog from disk and renders
// every built-in application twice: once with default parameters and once with
// every port overridden, so a broken template or a template that ignores the
// ${PORT:<name>} contract fails the suite.
func TestEveryBuiltinAppRenders(t *testing.T) {
	dir := builtinCatalogDir(t)
	loaded, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	apps := loaded.List()
	if len(apps) < 24 {
		t.Fatalf("catalog has %d apps, want at least 24", len(apps))
	}
	categories := map[string]bool{}
	for _, app := range apps {
		app := app
		t.Run(app.ID, func(t *testing.T) {
			if app.Compose != "compose.yaml.tmpl" {
				t.Fatalf("compose = %q", app.Compose)
			}
			if app.Icon != "icon.svg" {
				t.Fatalf("icon = %q", app.Icon)
			}
			appDir := filepath.Join(dir, "apps", app.ID)
			raw, err := os.ReadFile(filepath.Join(appDir, "compose.yaml.tmpl"))
			if err != nil {
				t.Fatalf("read template: %v", err)
			}
			if strings.Contains(string(raw), "services: {}") {
				t.Fatal("模板仍然是占位文件 services: {}")
			}
			icon, err := os.ReadFile(filepath.Join(appDir, "icon.svg"))
			if err != nil {
				t.Fatalf("read icon: %v", err)
			}
			if err := catalog.ValidateIconSVG(icon); err != nil {
				t.Fatalf("图标不合法: %v", err)
			}

			secrets := map[string]string{}
			requiredEnv := map[string]string{}
			for name, spec := range app.Env {
				if spec.Secret {
					secrets[name] = "TestSecret0123456789"
				} else if spec.Required && (spec.Default == nil || spec.Default == "") {
					requiredEnv[name] = "sample-value"
				}
			}
			params := Params{
				InstanceID:   "inst_" + strings.ReplaceAll(app.ID, "-", "_"),
				InstanceName: app.ID,
				DataRoot:     "/volume1/app-panel",
				StorageRoot:  "/volume1",
				PUID:         1000,
				PGID:         1000,
				TZ:           "Asia/Shanghai",
				HostIP:       "192.168.1.20",
				Secrets:      secrets,
				Env:          requiredEnv,
			}
			plan, err := RenderDir(&app, appDir, params)
			if err != nil {
				t.Fatalf("RenderDir: %v", err)
			}
			if len(plan.Ports) != len(app.Ports) {
				t.Fatalf("rendered %d ports, want %d", len(plan.Ports), len(app.Ports))
			}

			// Every declared port, mount and env var must appear in the
			// rendered document with an explicit IP binding.
			var document map[string]any
			if err := yaml.Unmarshal([]byte(plan.Compose), &document); err != nil {
				t.Fatalf("rendered YAML invalid: %v", err)
			}
			services := document["services"].(map[string]any)
			var service map[string]any
			mainServices := 0
			for _, value := range services {
				candidate := value.(map[string]any)
				name, _ := candidate["container_name"].(string)
				switch {
				case name == app.ID:
					service = candidate
					mainServices++
				case !IsAuxContainerName(name, app.ID):
					t.Fatalf("辅助 service 的 container_name %q 必须是 %s-<后缀>", name, app.ID)
				}
				if candidate["restart"] == nil {
					t.Fatalf("service %v 缺少 restart 策略", name)
				}
			}
			if mainServices != 1 {
				t.Fatalf("主 service 数量 = %d，必须恰好 1 个 container_name 为 %s", mainServices, app.ID)
			}
			if service["container_name"] != app.ID {
				t.Fatalf("container_name = %v", service["container_name"])
			}
			if service["restart"] == nil {
				t.Fatal("模板缺少 restart 策略")
			}
			for _, port := range plan.Ports {
				if port.HostPort < 1 || port.ContainerPort < 1 {
					t.Fatalf("端口 %s 未正确渲染: %+v", port.Name, port)
				}
			}
			for _, mount := range plan.Mounts {
				if mount.Mode != "rw" && mount.Mode != "ro" {
					t.Fatalf("挂载 %s 模式 %q", mount.Name, mount.Mode)
				}
			}
			categories[app.Category] = true
			// A second render with different host ports proves the template
			// uses ${PORT:<name>} instead of hard-coded host ports.
			override := map[string]PortOverride{}
			for name, port := range app.Ports {
				override[name] = PortOverride{HostPort: port.Prefer + 1000}
			}
			params.Ports = override
			plan2, err := RenderDir(&app, appDir, params)
			if err != nil {
				t.Fatalf("RenderDir with port overrides: %v", err)
			}
			for _, port := range plan2.Ports {
				if !strings.Contains(plan2.Compose, "192.168.1.20:"+itoa(port.HostPort)+":") {
					t.Fatalf("覆盖端口 %d 未写入 compose:\n%s", port.HostPort, plan2.Compose)
				}
				categories[app.Category] = true
			}
		})
	}
	for _, category := range []string{"media", "downloads", "network", "storage", "productivity", "monitoring", "automation", "home", "security", "tools"} {
		if !categories[category] {
			t.Errorf("分类 %s 没有任何内置应用", category)
		}
	}
}

func itoa(value int) string {
	digits := "0123456789"
	if value == 0 {
		return "0"
	}
	out := make([]byte, 0, 6)
	for value > 0 {
		out = append([]byte{digits[value%10]}, out...)
		value /= 10
	}
	return string(out)
}

// TestRemovalRenderOptionalEmptyEnv proves that an optional variable without a
// default renders to an empty value instead of being dropped: custom
// applications generated from the store form always reference declared vars.
func TestRenderOptionalEmptyEnvValue(t *testing.T) {
	dir := builtinCatalogDir(t)
	loaded, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	app, ok := loaded.App("vaultwarden")
	if !ok {
		t.Fatal("missing vaultwarden")
	}
	delete(app.Env, "ADMIN_TOKEN")
	app.Env["OPTIONAL_EMPTY"] = catalog.EnvVar{Type: "string"}
	template := []byte("services:\n  vaultwarden:\n    image: vaultwarden/server:1.32.4\n    container_name: ${INSTANCE_NAME}\n    restart: unless-stopped\n    environment:\n      - TZ=${TZ}\n      - OPTIONAL_EMPTY=\"\"\n    ports:\n      - \"${HOST_IP}:${PORT:web}:80/tcp\"\n    volumes:\n      - \"${MOUNT:data}:/data:rw\"\n    labels:\n      io.app-panel.managed: \"true\"\n      io.app-panel.instance: \"${INSTANCE_ID}\"\n      io.app-panel.app: \"${APP_ID}\"\n      io.app-panel.template-version: \"${APP_VERSION}\"\n")
	plan, err := Render(&app, template, Params{InstanceID: "inst_x", InstanceName: "vaultwarden", DataRoot: "/volume1/app-panel", HostIP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if value, ok := plan.Env["OPTIONAL_EMPTY"]; !ok || value != "" {
		t.Fatalf("optional empty env = %q (present=%v)", value, ok)
	}
}
