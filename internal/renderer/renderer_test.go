package renderer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"gopkg.in/yaml.v3"
)

func varToken(name string) string {
	return "$" + "{" + name + "}"
}

func qbApp(t *testing.T) (*catalog.App, string) {
	t.Helper()
	catalogDir := filepath.Join("..", "..", "catalog")
	loaded, err := catalog.LoadDir(catalogDir)
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	app, ok := loaded.App("qbittorrent")
	if !ok {
		t.Fatal("目录缺少 qbittorrent")
	}
	return &app, filepath.Join(catalogDir, "apps", "qbittorrent")
}

func qbParams() Params {
	return Params{
		InstanceID:   "inst_qb1",
		InstanceName: "qbittorrent",
		DataRoot:     "/volume1/app-panel",
		StorageRoot:  "/volume1",
		PUID:         1000,
		PGID:         1000,
		TZ:           "Asia/Shanghai",
		HostIP:       "192.168.1.10",
	}
}

func TestRenderQbittorrent(t *testing.T) {
	app, dir := qbApp(t)
	plan, err := RenderDir(app, dir, qbParams())
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	if plan.AppID != "qbittorrent" || plan.AppVersion != "4.6.7" {
		t.Fatalf("plan identity = %s %s", plan.AppID, plan.AppVersion)
	}
	if len(plan.Ports) != 1 {
		t.Fatalf("ports = %+v", plan.Ports)
	}
	port := plan.Ports[0]
	if port.Name != "web" || port.HostPort != 8080 || port.ContainerPort != 8080 || port.Protocol != "tcp" {
		t.Fatalf("port = %+v", port)
	}
	if port.URL != "http://192.168.1.10:8080/" {
		t.Fatalf("url = %q", port.URL)
	}
	mounts := map[string]string{}
	for _, mount := range plan.Mounts {
		mounts[mount.Name] = mount.HostPath + "->" + mount.Target + ":" + mount.Mode
	}
	if got := mounts["config"]; got != "/volume1/app-panel/appdata/qbittorrent->/config:rw" {
		t.Fatalf("config mount = %q", got)
	}
	if got := mounts["downloads"]; got != "/volume1/downloads->/downloads:rw" {
		t.Fatalf("downloads mount = %q", got)
	}
	for key, want := range map[string]string{"PUID": "1000", "PGID": "1000", "TZ": "Asia/Shanghai", "WEBUI_PORT": "8080"} {
		if got := plan.Env[key]; got != want {
			t.Errorf("env %s = %q, want %q", key, got, want)
		}
	}

	var document map[string]any
	if err := yaml.Unmarshal([]byte(plan.Compose), &document); err != nil {
		t.Fatalf("渲染结果不是合法 YAML: %v\n%s", err, plan.Compose)
	}
	services := anyMap(t, document["services"])
	service := anyMap(t, services["qbittorrent"])
	if service["image"] != "linuxserver/qbittorrent:4.6.7" {
		t.Fatalf("image = %v", service["image"])
	}
	if service["container_name"] != "qbittorrent" {
		t.Fatalf("container_name = %v", service["container_name"])
	}
	volumes := anyList(t, service["volumes"])
	for _, want := range []string{"/volume1/app-panel/appdata/qbittorrent:/config:rw", "/volume1/downloads:/downloads:rw"} {
		if !containsString(volumes, want) {
			t.Errorf("volumes 缺少 %q: %+v", want, volumes)
		}
	}
	ports := anyList(t, service["ports"])
	if !containsString(ports, "192.168.1.10:8080:8080/tcp") {
		t.Errorf("ports = %+v", ports)
	}
	environment := service["environment"]
	if environment == nil {
		t.Fatal("environment 缺失")
	}
	envText := strings.Join(anyList(t, environment), "\n")
	for _, want := range []string{"PUID=1000", "PGID=1000", "TZ=Asia/Shanghai", "WEBUI_PORT=8080"} {
		if !strings.Contains(envText, want) {
			t.Errorf("environment 缺少 %q: %s", want, envText)
		}
	}
	if strings.Contains(plan.Compose, "CMD-SHELL") || strings.Contains(plan.Compose, "build:") {
		t.Fatalf("模板不应包含 shell 健康检查或 build:\n%s", plan.Compose)
	}
}

func TestRenderPortOverride(t *testing.T) {
	app, dir := qbApp(t)
	params := qbParams()
	params.Ports = map[string]PortOverride{"web": {HostPort: 18080}}
	plan, err := RenderDir(app, dir, params)
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	if plan.Ports[0].HostPort != 18080 || plan.Ports[0].URL != "http://192.168.1.10:18080/" {
		t.Fatalf("port = %+v", plan.Ports[0])
	}
	if plan.Env["WEBUI_PORT"] != "8080" {
		t.Fatalf("WEBUI_PORT 应为容器端口 8080，实际 %q", plan.Env["WEBUI_PORT"])
	}
	if !strings.Contains(plan.Compose, "192.168.1.10:18080:8080/tcp") {
		t.Fatalf("compose 未使用覆盖端口:\n%s", plan.Compose)
	}
	params.Ports = map[string]PortOverride{"web": {HostPort: 18080, BindIP: "10.0.0.2"}}
	if _, err := RenderDir(app, dir, params); err == nil {
		t.Fatal("逐端口绑定 IP 与全局不一致时应报错")
	}
}

func TestRenderRejectsUnsafeInputs(t *testing.T) {
	app, dir := qbApp(t)
	template, err := os.ReadFile(filepath.Join(dir, "compose.yaml.tmpl"))
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		params Params
		mutate func([]byte) []byte
		want   string
	}{
		{
			name:   "unknown template variable",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(string(data) + "\n# " + varToken("BOGUS") + "\n")
			},
			want: "白名单",
		},
		{
			name:   "arbitrary environment",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(strings.Replace(string(data), "      - WEBUI_PORT=${ENV:WEBUI_PORT}", "      - WEBUI_PORT=8080\n      - EVIL=1", 1))
			},
			want: "未声明的环境变量",
		},
		{
			name:   "arbitrary mount",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(strings.Replace(string(data), "\""+varToken("MOUNT:config")+":/config:rw\"", "\"/etc/passwd:/config:rw\"", 1))
			},
			want: "未在 app.yaml 中声明",
		},
		{
			name:   "build directive",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(strings.Replace(string(data), "    image: linuxserver/qbittorrent:4.6.7", "    build: .", 1))
			},
			want: "不允许的字段",
		},
		{
			name:   "privileged without risk",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(strings.Replace(string(data), "    restart: unless-stopped", "    restart: unless-stopped\n    privileged: true", 1))
			},
			want: "privileged",
		},
		{
			name:   "cmd shell healthcheck",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(strings.Replace(string(data), "test: [\"CMD\", \"curl\", \"-fsS\", \"http://127.0.0.1:8080/\"]", "test: \"CMD-SHELL\"", 1))
			},
			want: "CMD-SHELL",
		},
		{
			name:   "missing manager label",
			params: qbParams(),
			mutate: func(data []byte) []byte {
				return []byte(strings.Replace(string(data), "io.app-panel.managed: \"true\"", "io.app-panel.managed: \"false\"", 1))
			},
			want: "管理器标签",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			data := testCase.mutate(append([]byte(nil), template...))
			_, err := Render(app, data, testCase.params)
			if err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want contains %q", err, testCase.want)
			}
		})
	}
}

func TestRenderRejectsBadParams(t *testing.T) {
	app, dir := qbApp(t)
	cases := []struct {
		name   string
		params Params
		want   string
	}{
		{"bad instance id", func() Params { p := qbParams(); p.InstanceID = "INST"; return p }(), "实例 ID"},
		{"shell in instance name", func() Params { p := qbParams(); p.InstanceName = "qb\"; rm -rf /"; return p }(), "实例名称"},
		{"bad timezone", func() Params { p := qbParams(); p.TZ = "Asia/Shanghai\nX"; return p }(), "时区"},
		{"wildcard bind", func() Params { p := qbParams(); p.HostIP = "0.0.0.0"; return p }(), "显式确认"},
		{"unknown mount override", func() Params { p := qbParams(); p.Mounts = map[string]string{"extra": "/volume1/x"}; return p }(), "未在 app.yaml"},
		{"escaping mount override", func() Params { p := qbParams(); p.Mounts = map[string]string{"config": "/volume1/../etc"}; return p }(), ".."},
		{"unknown secret", func() Params { p := qbParams(); p.Secrets = map[string]string{"TZ": "abcdefgh"}; return p }(), "secret"},
		{"bad port override", func() Params { p := qbParams(); p.Ports = map[string]PortOverride{"web": {HostPort: 70000}}; return p }(), "宿主端口"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := RenderDir(app, dir, testCase.params); err == nil || !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("err = %v, want contains %q", err, testCase.want)
			}
		})
	}
}

func anyMap(t *testing.T, value any) map[string]any {
	t.Helper()
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case map[any]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key.(string)] = item
		}
		return out
	default:
		t.Fatalf("不是映射: %T %v", value, value)
		return nil
	}
}

func anyList(t *testing.T, value any) []string {
	t.Helper()
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			out = append(out, itemString(item))
		}
		return out
	default:
		t.Fatalf("不是列表: %T %v", value, value)
		return nil
	}
}

func itemString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
