package renderer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"gopkg.in/yaml.v3"
)

// composeService returns the decoded main service of a rendered plan.
func mainServiceDecoded(t *testing.T, compose string, name string) map[string]any {
	t.Helper()
	var document map[string]any
	if err := yaml.Unmarshal([]byte(compose), &document); err != nil {
		t.Fatalf("渲染结果不是合法 YAML: %v\n%s", err, compose)
	}
	return anyMap(t, anyMap(t, document["services"])[name])
}

func TestRenderEnvOverrideDeclaredVariable(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.Env = map[string]string{"WEBUI_PORT": "9091"}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	if plan.Env["WEBUI_PORT"] != "9091" {
		t.Fatalf("plan env WEBUI_PORT = %q", plan.Env["WEBUI_PORT"])
	}
	service := mainServiceDecoded(t, plan.Compose, "qbittorrent")
	envText := strings.Join(anyList(t, service["environment"]), "\n")
	if !strings.Contains(envText, "WEBUI_PORT=9091") || strings.Contains(envText, "WEBUI_PORT=8080") {
		t.Fatalf("覆盖后的环境变量未写入 environment:\n%s", envText)
	}
	// Declared variables that were not overridden keep their rendered value.
	for _, want := range []string{"PUID=1000", "PGID=1000", "TZ=Asia/Shanghai"} {
		if !strings.Contains(envText, want) {
			t.Fatalf("environment 缺少 %q:\n%s", want, envText)
		}
	}
}

func TestRenderEnvOverrideValidatesDeclaredType(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.Env = map[string]string{"WEBUI_PORT": "not-a-number"}
	if _, err := RenderDir(app, dir, params); err == nil || !strings.Contains(err.Error(), "必须是整数") {
		t.Fatalf("err = %v, want 整数校验失败", err)
	}
	params.Env = map[string]string{"WEBUI_PORT": "8080\nEVIL=1"}
	if _, err := RenderDir(app, dir, params); err == nil || !strings.Contains(err.Error(), "换行") {
		t.Fatalf("err = %v, want 换行被拒绝", err)
	}
	// PUID is a declared non-secret variable: overriding it rewrites the value.
	params = qbParams()
	params.Env = map[string]string{"PUID": "1001"}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	if plan.Env["PUID"] != "1001" {
		t.Fatalf("PUID = %q", plan.Env["PUID"])
	}
	both := append(anyList(t, mainServiceDecoded(t, plan.Compose, "qbittorrent")["environment"]), "")
	if strings.Contains(strings.Join(both, "\n"), "PUID=1000") {
		t.Fatalf("environment 中残留旧 PUID:\n%s", strings.Join(both, "\n"))
	}
}

func TestRenderExtraEnvAppended(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.ExtraEnv = map[string]string{"QB_EXTRA": "hello world", "WEBUI__OPT": "1"}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	if plan.Env["QB_EXTRA"] != "hello world" {
		t.Fatalf("plan env = %+v", plan.Env)
	}
	service := mainServiceDecoded(t, plan.Compose, "qbittorrent")
	envText := strings.Join(anyList(t, service["environment"]), "\n")
	for _, want := range []string{"QB_EXTRA=hello world", "WEBUI__OPT=1", "PUID=1000", "WEBUI_PORT=8080"} {
		if !strings.Contains(envText, want) {
			t.Fatalf("environment 缺少 %q:\n%s", want, envText)
		}
	}
	if containsString(plan.SecretKeys, "QB_EXTRA") {
		t.Fatalf("extraEnv 不应被当作密钥: %+v", plan.SecretKeys)
	}
}

func TestRenderEnvFlatMapMergesExtrasAndSecrets(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.Env = map[string]string{"WEBUI_PORT": "9090", "CUSTOM_FLAG": "on"}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	service := mainServiceDecoded(t, plan.Compose, "qbittorrent")
	envText := strings.Join(anyList(t, service["environment"]), "\n")
	if !strings.Contains(envText, "WEBUI_PORT=9090") || !strings.Contains(envText, "CUSTOM_FLAG=on") {
		t.Fatalf("environment 未同步覆盖/追加值:\n%s", envText)
	}

	// A secret declared in app.yaml may be supplied through the flat map.
	vaultDir := builtinCatalogDir(t)
	vault, ok := mustLoad(t, vaultDir, "vaultwarden")
	if !ok {
		t.Fatal("目录缺少 vaultwarden")
	}
	vaultParams := Params{InstanceID: "inst_vw", InstanceName: "vaultwarden", DataRoot: "/volume1/app-panel", HostIP: "127.0.0.1", Env: map[string]string{"ADMIN_TOKEN": "SuperSecret0123456789"}}
	vaultPlan, err := RenderDir(vault, filepath.Join(vaultDir, "apps", "vaultwarden"), vaultParams)
	if err != nil {
		t.Fatalf("RenderDir vaultwarden: %v", err)
	}
	if vaultPlan.Env["ADMIN_TOKEN"] != "SuperSecret0123456789" {
		t.Fatalf("ADMIN_TOKEN = %q", vaultPlan.Env["ADMIN_TOKEN"])
	}
	if !containsString(vaultPlan.SecretKeys, "ADMIN_TOKEN") {
		t.Fatalf("secretKeys = %+v", vaultPlan.SecretKeys)
	}
}

func mustLoad(t *testing.T, catalogDir, id string) (*catalog.App, bool) {
	t.Helper()
	loaded, err := catalog.LoadDir(catalogDir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	app, ok := loaded.App(id)
	if !ok {
		return nil, false
	}
	return &app, true
}

func TestRenderExtraPortsAndMounts(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.ExtraPorts = []ExtraPort{
		{HostPort: 51414, ContainerPort: 51413, Protocol: "udp"},
		{HostPort: 18080, ContainerPort: 9090, Protocol: "tcp", Name: "api"},
	}
	params.ExtraMounts = []ExtraMount{
		{HostPath: "/volume1/media/movies", Target: "/media/movies", Mode: "ro"},
		{HostPath: "${STORAGE}/tv", Target: "/media/tv", Mode: "rw"},
	}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	if len(plan.Ports) != 3 {
		t.Fatalf("ports = %+v", plan.Ports)
	}
	// Declared ports keep their names; extra ports get stable synthetic names.
	if plan.Ports[0].Name != "web" || plan.Ports[0].HostPort != 8080 {
		t.Fatalf("declared port = %+v", plan.Ports[0])
	}
	names := []string{}
	for _, port := range plan.Ports[1:] {
		names = append(names, port.Name)
	}
	if !containsString(names, "api") || !strings.HasPrefix(names[0], "extra-51414") {
		t.Fatalf("extra port names = %+v", names)
	}
	service := mainServiceDecoded(t, plan.Compose, "qbittorrent")
	ports := anyList(t, service["ports"])
	for _, want := range []string{"192.168.1.10:51414:51413/udp", "192.168.1.10:18080:9090/tcp", "192.168.1.10:8080:8080/tcp"} {
		if !containsString(ports, want) {
			t.Fatalf("ports 缺少 %q: %+v", want, ports)
		}
	}
	volumes := anyList(t, service["volumes"])
	for _, want := range []string{"/volume1/media/movies:/media/movies:ro", "/volume1/tv:/media/tv:rw", "/volume1/app-panel/appdata/qbittorrent:/config:rw"} {
		if !containsString(volumes, want) {
			t.Fatalf("volumes 缺少 %q: %+v", want, volumes)
		}
	}
	if len(plan.Mounts) != 4 {
		t.Fatalf("mounts = %+v", plan.Mounts)
	}
}

func TestRenderRejectsUnsafeExtras(t *testing.T) {
	app, dir := qbApp(t)
	cases := []struct {
		name   string
		params Params
		want   string
	}{
		{"bad extra env name", func() Params { p := qbParams(); p.ExtraEnv = map[string]string{"1BAD": "x"}; return p }(), "不合法"},
		{"extra env newline", func() Params { p := qbParams(); p.ExtraEnv = map[string]string{"OK": "a\nb"}; return p }(), "换行"},
		{"extra env reserved", func() Params { p := qbParams(); p.ExtraEnv = map[string]string{"PATH": "/x"}; return p }(), "保留"},
		{"extra env declared", func() Params { p := qbParams(); p.ExtraEnv = map[string]string{"WEBUI_PORT": "9"}; return p }(), "声明"},
		{"extra env invalid value", func() Params { p := qbParams(); p.Env = map[string]string{"X Y": "1"}; return p }(), "环境变量名"},
		{"extra port out of range", func() Params {
			p := qbParams()
			p.ExtraPorts = []ExtraPort{{HostPort: 0, ContainerPort: 8080}}
			return p
		}(), "宿主端口"},
		{"extra port conflict with declared", func() Params {
			p := qbParams()
			p.ExtraPorts = []ExtraPort{{HostPort: 8080, ContainerPort: 9090}}
			return p
		}(), "冲突"},
		{"extra port duplicate", func() Params {
			p := qbParams()
			p.ExtraPorts = []ExtraPort{{HostPort: 9000, ContainerPort: 9000}, {HostPort: 9000, ContainerPort: 9001}}
			return p
		}(), "冲突"},
		{"extra port bad protocol", func() Params {
			p := qbParams()
			p.ExtraPorts = []ExtraPort{{HostPort: 9000, ContainerPort: 9000, Protocol: "sctp"}}
			return p
		}(), "协议"},
		{"extra mount relative target", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/volume1/x", Target: "relative", Mode: "rw"}}
			return p
		}(), "绝对路径"},
		{"extra mount duplicate target", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/volume1/x", Target: "/config", Mode: "rw"}}
			return p
		}(), "已被应用声明占用"},
		{"extra mount system dir", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/etc", Target: "/extra", Mode: "ro"}}
			return p
		}(), "系统目录"},
		{"extra mount escape", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/volume1/../etc", Target: "/extra", Mode: "ro"}}
			return p
		}(), ".."},
		{"extra mount docker socket", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/var/run/docker.sock", Target: "/sock", Mode: "rw"}}
			return p
		}(), "Docker socket"},
		{"extra mount bad mode", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/volume1/x", Target: "/extra", Mode: "rwx"}}
			return p
		}(), "读写模式"},
		{"extra mount duplicate host target", func() Params {
			p := qbParams()
			p.ExtraMounts = []ExtraMount{{HostPath: "/volume1/x", Target: "/extra", Mode: "ro"}, {HostPath: "/volume1/y", Target: "/extra", Mode: "ro"}}
			return p
		}(), "重复"},
		{"wildcard extra binds require confirm", func() Params {
			p := qbParams()
			p.HostIP = "0.0.0.0"
			return p
		}(), "显式确认"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := RenderDir(app, dir, testCase.params); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want contains %q", err, testCase.want)
			}
		})
	}
}

func TestRenderExtraBindAnyConfirmed(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.HostIP = "0.0.0.0"
	params.AllowAnyBind = true
	params.ExtraPorts = []ExtraPort{{HostPort: 51414, ContainerPort: 51413, Protocol: "udp"}}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	service := mainServiceDecoded(t, plan.Compose, "qbittorrent")
	ports := anyList(t, service["ports"])
	if !containsString(ports, "0.0.0.0:51414:51413/udp") {
		t.Fatalf("ports = %+v", ports)
	}
}

func TestRenderEnvPlaceholderTemplate(t *testing.T) {
	app, _ := qbApp(t)
	template := []byte(`services:
  qbittorrent:
    image: linuxserver/qbittorrent:4.6.7
    container_name: ${INSTANCE_NAME}
    restart: unless-stopped
    environment:
      - PUID=${HOST_UID}
      - PGID=${HOST_GID}
      - TZ=${TZ}
      - WEBUI_PORT=${ENV:WEBUI_PORT}
    ports:
      - "${HOST_IP}:${PORT:web}:8080/tcp"
    volumes:
      - "${MOUNT:config}:/config:rw"
      - "${MOUNT:downloads}:/downloads:rw"
    labels:
      io.app-panel.managed: "true"
      io.app-panel.instance: "${INSTANCE_ID}"
      io.app-panel.app: "${APP_ID}"
      io.app-panel.template-version: "${APP_VERSION}"
`)
	for _, hostPort := range []string{"8080", "9091"} {
		params := qbParams()
		params.Env = map[string]string{"WEBUI_PORT": hostPort}
		plan, err := Render(app, template, params)
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		envText := strings.Join(anyList(t, mainServiceDecoded(t, plan.Compose, "qbittorrent")["environment"]), "\n")
		if !strings.Contains(envText, "WEBUI_PORT="+hostPort) {
			t.Fatalf("placeholder 未使用渲染值 %s:\n%s", hostPort, envText)
		}
	}
	// An undeclared key is rejected instead of silently dropped.
	params := qbParams()
	broken := []byte(strings.Replace(string(template), "${ENV:WEBUI_PORT}", "${ENV:NOPE}", 1))
	if _, err := Render(app, broken, params); err == nil || !strings.Contains(err.Error(), "未在 app.yaml 中声明") {
		t.Fatalf("err = %v", err)
	}
	// Secret references are rejected.
	secretRef := []byte(strings.Replace(string(template), "${ENV:WEBUI_PORT}", "${ENV:WEBUI_PORT}${SECRET:X}", 1))
	if _, err := Render(app, secretRef, params); err == nil {
		t.Fatal("未知密钥引用应被拒绝")
	}
}

func TestRenderExtraPortsKeepDeclaredPlan(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.ExtraPorts = []ExtraPort{{HostPort: 18080, ContainerPort: 9090}}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	for _, port := range plan.Ports {
		if port.BindIP != "192.168.1.10" {
			t.Fatalf("port %s bind = %q", port.Name, port.BindIP)
		}
	}
	mappings := plan.Ports
	if mappings[0].URL != "http://192.168.1.10:8080/" {
		t.Fatalf("declared URL = %q", mappings[0].URL)
	}
}

func TestValidateExtraHelpers(t *testing.T) {
	app, _ := qbApp(t)
	if _, err := ValidateExtraPorts([]ExtraPort{{HostPort: 70000, ContainerPort: 1}}, nil, "127.0.0.1"); err == nil {
		t.Fatal("70000 应被拒绝")
	}
	if _, err := ValidateExtraMounts([]ExtraMount{{HostPath: "/proc", Target: "/x", Mode: "ro"}}, Params{DataRoot: "/volume1/app-panel"}, nil); err == nil {
		t.Fatal("/proc 应被拒绝")
	}
	if _, err := ValidateExtraEnv(map[string]string{"BAD-NAME": "1"}, app); err == nil {
		t.Fatal("BAD-NAME 应被拒绝")
	}
	if _, err := ValidateEnvOverrides(map[string]string{"NOPE": "1"}, app); err == nil {
		t.Fatal("未声明变量的覆盖应被拒绝")
	}
}
