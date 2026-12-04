package catalog

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// rendererStub records what the builder handed to the deployment renderer.
type rendererStub struct {
	calls   int
	lastApp *App
	params  CustomRenderParams
	err     error
}

func (s *rendererStub) Render(app *App, template []byte, params CustomRenderParams) error {
	s.calls++
	clone := *app
	s.lastApp = &clone
	s.params = params
	return s.err
}

func formSpec() CustomSpec {
	return CustomSpec{
		Mode:        ModeForm,
		ID:          "my-nginx",
		Name:        "我的 Nginx",
		Version:     "1.27",
		Category:    "tools",
		Description: "测试用自定义应用",
		Tags:        []string{"web", "proxy"},
		Image:       "nginx:1.27-alpine",
		Restart:     "unless-stopped",
		Ports: []CustomPort{
			{Name: "web", Container: 80, Host: 8080, Protocol: "http", Show: true},
		},
		Mounts: []CustomMount{
			{Name: "config", Target: "/etc/nginx/conf.d", Mode: "rw"},
		},
		Envs: []CustomEnv{
			{Key: "SERVER_NAME", Default: "nas.local"},
			{Key: "API_TOKEN", Secret: true},
		},
		Health: CustomHealth{Type: "http", Port: "web", Path: "/"},
	}
}

func TestBuildFormProducesRendableTemplate(t *testing.T) {
	stub := &rendererStub{}
	builder := &Builder{Render: stub.Render}
	result, err := builder.Build(formSpec())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("pre-flight render calls = %d, want 1", stub.calls)
	}
	if stub.params.Secrets["API_TOKEN"] == "" {
		t.Fatal("secret variables must be injected into the sample render")
	}
	app := result.App
	if app.Ports["web"].Show == false {
		t.Fatalf("port show flag lost: %+v", app.Ports)
	}
	if app.Origin != SourceCustom {
		t.Fatalf("origin = %q", app.Origin)
	}
	if app.Compose != "compose.yaml.tmpl" || app.Icon != "icon.svg" {
		t.Fatalf("compose/icon = %q/%q", app.Compose, app.Icon)
	}
	text := string(result.Compose)
	for _, want := range []string{
		"image: nginx:1.27-alpine",
		"container_name: ${INSTANCE_NAME}",
		`"${HOST_IP}:${PORT:web}:80"`,
		`"${MOUNT:config}:/etc/nginx/conf.d:rw"`,
		"- API_TOKEN=${SECRET:API_TOKEN}",
		"io.app-panel.managed: \"true\"",
		"no-new-privileges:true",
		"healthcheck:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("template missing %q:\n%s", want, text)
		}
	}
	if len(result.Icon) == 0 || ValidateIconSVG(result.Icon) != nil {
		t.Fatalf("generated icon invalid: %v", ValidateIconSVG(result.Icon))
	}
	if len(app.Backup.Paths) != 1 || app.Backup.Paths[0] != "config" {
		t.Fatalf("backup paths = %+v", app.Backup.Paths)
	}
	if app.Env["TZ"].Default != "Asia/Shanghai" {
		t.Fatalf("TZ default = %+v", app.Env["TZ"])
	}
	if len(app.Risks) != 0 {
		t.Fatalf("risks = %+v", app.Risks)
	}
}

func TestBuilderRejectsUnsafeInput(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*CustomSpec)
		want   string
	}{
		{"bad id", func(s *CustomSpec) { s.ID = "Bad_ID" }, "应用 ID"},
		{"reserved id", func(s *CustomSpec) { s.ID = "-lead" }, "应用 ID"},
		{"missing name", func(s *CustomSpec) { s.Name = "" }, "名称"},
		{"bad category", func(s *CustomSpec) { s.Category = "games" }, "分类"},
		{"build context image", func(s *CustomSpec) { s.Image = "." }, "镜像"},
		{"shell in image", func(s *CustomSpec) { s.Image = "nginx; rm -rf /" }, "镜像"},
		{"bad restart", func(s *CustomSpec) { s.Restart = "sometimes" }, "重启策略"},
		{"bad protocol", func(s *CustomSpec) { s.Ports[0].Protocol = "sctp" }, "协议"},
		{"relative mount", func(s *CustomSpec) { s.Mounts[0].Target = "etc/nginx" }, "容器路径"},
		{"escaping default", func(s *CustomSpec) { s.Mounts[0].Default = "../../etc" }, "宿主路径"},
		{"bad env type", func(s *CustomSpec) { s.Envs[0].Type = "json" }, "类型"},
		{"bool default", func(s *CustomSpec) { s.Envs[0].Type = "bool"; s.Envs[0].Default = "maybe" }, "布尔"},
		{"unknown risk", func(s *CustomSpec) { s.Risks = []CustomRisk{{ID: "root", Level: "warning"}} }, "风险"},
		{"health port", func(s *CustomSpec) { s.Health.Port = "nope" }, "未声明"},
		{"bad mode", func(s *CustomSpec) { s.Mode = "magic" }, "mode"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			spec := formSpec()
			testCase.mutate(&spec)
			_, err := (&Builder{Render: (&rendererStub{}).Render}).Build(spec)
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !errors.Is(err, ErrInvalidApp) {
				t.Fatalf("error must wrap ErrInvalidApp: %v", err)
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want contains %q", err, testCase.want)
			}
		})
	}
}

func TestBuildFormKeepsEmptyDefaultVariables(t *testing.T) {
	// A plain variable left empty must still be present in the environment
	// block: the renderer rejects template variables without a rendered value.
	spec := formSpec()
	spec.Envs = []CustomEnv{
		{Key: "SERVER_NAME", Default: ""},
		{Key: "API_TOKEN", Secret: true},
	}
	result, err := (&Builder{}).Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if !strings.Contains(string(result.Compose), "- SERVER_NAME=\"\"") {
		t.Fatalf("empty variable missing from template:\n%s", result.Compose)
	}
	if err := ValidateApp(result.App); err != nil {
		t.Fatalf("app invalid: %v", err)
	}
	if result.App.Env["SERVER_NAME"].Required {
		t.Fatal("empty default variables must stay optional")
	}
	if _, ok := result.App.Env["API_TOKEN"]; !ok || !result.App.Env["API_TOKEN"].Secret {
		t.Fatalf("secret variable lost: %+v", result.App.Env)
	}
}

func TestBuilderSurfacesRendererRejection(t *testing.T) {
	builder := &Builder{Render: func(app *App, template []byte, params CustomRenderParams) error {
		return errors.New("renderer: 模拟渲染失败")
	}}
	_, err := builder.Build(formSpec())
	if err == nil || !strings.Contains(err.Error(), "试渲染失败") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuilderComposeMode(t *testing.T) {
	compose := `services:
  whoami:
    image: traefik/whoami:v1.10.3
    ports:
      - "8080:80"
    environment:
      - TZ=Asia/Shanghai
      - WHOAMI_NAME=demo
      - WHOAMI_TOKEN=${SECRET:WHOAMI_TOKEN}
    volumes:
      - ${APPDATA}/whoami:/data
    network_mode: host
    healthcheck:
      test: ["CMD", "wget", "-q", "--spider", "http://127.0.0.1:80/health"]
`
	stub := &rendererStub{}
	builder := &Builder{Render: stub.Render}
	result, err := builder.Build(CustomSpec{Mode: ModeCompose, ComposeText: compose, Category: "tools"})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	app := result.App
	// The template id is derived from the image and never needs to be unique:
	// instances carry their own identity.
	if app.ID != "whoami" {
		t.Fatalf("derived id = %q, want whoami", app.ID)
	}
	if app.Version != "v1.10.3" {
		t.Fatalf("derived version = %q", app.Version)
	}
	if len(app.Ports) != 1 {
		t.Fatalf("ports = %+v", app.Ports)
	}
	for _, port := range app.Ports {
		if port.Container != 80 || port.Prefer != 80 || port.Bind != "any" || !port.Fixed {
			t.Fatalf("host network port = %+v", port)
		}
	}
	if len(app.Risks) != 1 || app.Risks[0].ID != "host_network" {
		t.Fatalf("risks = %+v", app.Risks)
	}
	if app.Health.Type != "http" || app.Health.Path != "/health" {
		t.Fatalf("health = %+v", app.Health)
	}
	if app.Env["WHOAMI_TOKEN"].Secret {
		// ${SECRET:...} inside a pasted environment remains a literal value.
		t.Fatalf("pasted secret-looking values must be literal: %+v", app.Env["WHOAMI_TOKEN"])
	}
	if !strings.Contains(string(result.Compose), "network_mode: host") {
		t.Fatalf("template lost host network:\n%s", result.Compose)
	}
	if !strings.Contains(string(result.Compose), "container_name: ${INSTANCE_NAME}") {
		t.Fatalf("container_name must come from the instance name:\n%s", result.Compose)
	}
}

func TestParseComposeIgnoresContainerName(t *testing.T) {
	// A pasted container_name must never reach the generated template: the
	// panel names containers after the instance.
	document, err := ParseCompose([]byte("services:\n  a:\n    image: a:1\n    container_name: fixed\n"))
	if err != nil {
		t.Fatalf("ParseCompose: %v", err)
	}
	if got := document.Services["a"]; got.Name != "a" {
		t.Fatalf("service = %+v", got)
	}
}

func TestParseComposeRejectsUnsafeDocuments(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"empty", "", "为空"},
		{"no services", "services: {}\n", "services"},
		{"multi service", "services:\n  a:\n    image: a:1\n  b:\n    image: b:1\n", "单容器"},
		{"build", "services:\n  a:\n    build: .\n", "字段"},
		{"no image", "services:\n  a:\n    restart: always\n", "镜像"},
		{"cmd shell", "services:\n  a:\n    image: a:1\n    healthcheck:\n      test: [\"CMD-SHELL\", \"curl -f http://127.0.0.1/\"]\n", "CMD-SHELL"},
		{"host dir mount", "services:\n  a:\n    image: a:1\n    volumes:\n      - /etc/passwd:/x\n", "系统目录"},
		{"relative mount", "services:\n  a:\n    image: a:1\n    volumes:\n      - ./data:/x\n", "绝对路径"},
		{"port range", "services:\n  a:\n    image: a:1\n    ports:\n      - \"8000-8010:8000-8010\"\n", "区间"},
		{"port without host", "services:\n  a:\n    image: a:1\n    ports:\n      - \"80\"\n", "宿主端口"},
		{"privileged label", "services:\n  a:\n    image: a:1\n    labels:\n      com.example: x\n", "标签"},
		{"named volume", "services:\n  a:\n    image: a:1\n    volumes:\n      - data:/x\nvolumes:\n  data: {}\n", "volumes"},
		{"format error", "services:\n  a:\n    image: [broken\n", "解析失败"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := ParseCompose([]byte(testCase.body))
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want contains %q", err, testCase.want)
			}
		})
	}
}

func TestLoadDirIsBuiltinOnly(t *testing.T) {
	loaded, err := LoadDir(filepath.Join("..", "..", "catalog"))
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if loaded.Count() < 20 {
		t.Fatalf("builtin apps = %d", loaded.Count())
	}
	for _, app := range loaded.List() {
		if app.Origin != SourceBuiltin {
			t.Fatalf("app %s origin = %q", app.ID, app.Origin)
		}
		if dir := loaded.AppDir(app.ID); dir != filepath.Join("..", "..", "catalog", "apps", app.ID) {
			t.Fatalf("app %s dir = %q", app.ID, dir)
		}
	}
	if _, ok := loaded.App("custom-app"); ok {
		t.Fatal("catalog must not contain custom applications")
	}
}

func TestIconValidation(t *testing.T) {
	if err := ValidateIconSVG(FallbackIcon("我的应用", "#2f6fed")); err != nil {
		t.Fatalf("generated icon rejected: %v", err)
	}
	for _, body := range []string{
		"<svg><script>alert(1)</script></svg>",
		`<svg><image href="http://evil/x.png"/></svg>`,
		`<svg onload="alert(1)"></svg>`,
		"<div>not svg</div>",
	} {
		if err := ValidateIconSVG([]byte(body)); err == nil {
			t.Fatalf("unsafe icon accepted: %s", body)
		}
	}
	if !IsColor("#2f6fed") || IsColor("red") || IsColor("#12345") {
		t.Fatal("colour validation mismatch")
	}
}

func TestBuildFormAllowsStatelessContainer(t *testing.T) {
	// A tiny static image with only a port is valid: no mounts required.
	spec := formSpec()
	spec.Mounts = nil
	spec.Envs = nil
	spec.Health = CustomHealth{Type: "none"}
	spec.Image = "nginx:1.27-alpine"
	result, err := (&Builder{}).Build(spec)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(result.App.Mounts) != 0 {
		t.Fatalf("mounts = %+v", result.App.Mounts)
	}
	if !strings.Contains(string(result.Compose), "ports:") {
		t.Fatalf("template missing ports:\n%s", result.Compose)
	}
	// Ports are still mandatory: the panel must know how to expose the app.
	spec.Ports = nil
	if _, err := (&Builder{}).Build(spec); err == nil || !strings.Contains(err.Error(), "端口") {
		t.Fatalf("missing port err = %v", err)
	}
}
