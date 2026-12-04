package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/model"
)

// customFormRequest builds a form-mode custom deployment body.
func customFormRequest(name string) map[string]any {
	return map[string]any{
		"app": map[string]any{
			"mode":        "form",
			"name":        "我的调试容器",
			"category":    "tools",
			"description": "通过应用中心新增并直接部署到系统的自定义 Docker 应用",
			"tags":        []string{"debug"},
			"image":       "traefik/whoami:v1.10.3",
			"restart":     "unless-stopped",
			"iconColor":   "#8b5cf6",
			"ports": []map[string]any{
				{"name": "web", "container": 80, "host": 18086, "protocol": "http", "bind": "lan", "show": true},
			},
			"mounts": []map[string]any{
				{"name": "data", "target": "/data", "default": "${APPDATA}/whoami", "mode": "rw", "required": true, "type": "bind"},
			},
			"envs": []map[string]any{
				{"key": "WHOAMI_NAME", "default": "panel", "type": "string"},
			},
			"health": map[string]any{"type": "http", "port": "web", "path": "/", "timeout": "60s"},
		},
		"name":        name,
		"dataRoot":    "/appdata",
		"storageRoot": "/media",
		"puid":        1000,
		"pgid":        1000,
		"tz":          "Asia/Shanghai",
	}
}

func customComposeRequest(name string) map[string]any {
	return map[string]any{
		"app": map[string]any{
			"mode":      "compose",
			"category":  "tools",
			"iconColor": "#2f9e6e",
			"composeText": `services:
  it-tools-custom:
    image: corentinth/it-tools:2024.10.22
    restart: unless-stopped
    ports:
      - "18087:80"
    environment:
      - TZ=Asia/Shanghai
    volumes:
      - ${APPDATA}/it-tools:/data
`,
		},
		"name":     name,
		"dataRoot": "/appdata",
		"puid":     1000,
		"pgid":     1000,
	}
}

func TestCustomDeploymentAuthAndCSRF(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	unauthorized := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customFormRequest("custom-auth"), nil, "")
	if unauthorized.status != http.StatusUnauthorized {
		t.Fatalf("unauthorized = %d", unauthorized.status)
	}
	cookie, _ := env.login(t)
	missing := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customFormRequest("custom-auth"), cookie, "")
	if missing.status != http.StatusForbidden {
		t.Fatalf("missing csrf = %d", missing.status)
	}
	if body := decodeError(t, missing); body.Code != CodeCSRFRequired {
		t.Fatalf("csrf code = %s", body.Code)
	}
	cookie, _ = env.login(t)
	invalid := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customFormRequest("custom-auth"), cookie, "bad")
	if invalid.status != http.StatusForbidden {
		t.Fatalf("invalid csrf = %d", invalid.status)
	}
}

func TestCustomDeploymentFormMode(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)

	base := decode[catalogListResponse](t, env.request(t, http.MethodGet, "/api/v1/catalog/apps", nil, cookie, ""))
	result := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customFormRequest("whoami-custom"), cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	if created.TaskID == "" || created.Status != model.TaskStatusQueued || created.InstanceID == "" {
		t.Fatalf("deploy response = %+v", created)
	}
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task = %s %s %s", task.Status, task.ErrorCode, task.ErrorMessage)
	}
	for _, step := range task.Steps {
		if step.State != model.TaskStepSucceeded {
			t.Fatalf("step %s = %s (%s)", step.Step, step.State, step.Detail)
		}
	}
	for _, call := range []string{"config", "pull", "up", "health"} {
		if executor.count(call) == 0 {
			t.Fatalf("missing compose call %q: %+v", call, executor.calls)
		}
	}

	// The app store must not contain the custom application.
	after := decode[catalogListResponse](t, env.request(t, http.MethodGet, "/api/v1/catalog/apps", nil, cookie, ""))
	if after.Count != base.Count {
		t.Fatalf("catalog grew from %d to %d after a custom deployment", base.Count, after.Count)
	}
	if after.Diagnostics.Error != "" {
		t.Fatalf("diagnostics error = %q", after.Diagnostics.Error)
	}

	// The instance is registered in the system with custom metadata.
	instancesResult := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	listed := decode[instanceListResponse](t, instancesResult)
	if listed.Count != 1 {
		t.Fatalf("instances = %+v", listed)
	}
	instance := listed.Instances[0]
	if instance.Source != catalog.SourceCustom || instance.Custom == nil {
		t.Fatalf("instance source = %q meta = %+v", instance.Source, instance.Custom)
	}
	if instance.Name != "whoami-custom" || instance.Status != model.InstanceStatusRunning {
		t.Fatalf("instance = %+v", instance.Detail.Instance)
	}
	if instance.Custom.IconColor != "#8b5cf6" || instance.Custom.Mode != catalog.ModeForm {
		t.Fatalf("custom meta = %+v", instance.Custom)
	}
	if instance.IconURL != "/api/v1/instances/"+instance.ID+"/icon" {
		t.Fatalf("icon url = %q", instance.IconURL)
	}
	if len(instance.Ports) != 1 || instance.Ports[0].HostPort != 18086 || instance.Ports[0].ContainerPort != 80 {
		t.Fatalf("instance ports = %+v", instance.Ports)
	}
	for _, mount := range instance.Mounts {
		if mount.Role == "data" && mount.HostPath != "/appdata/appdata/whoami" {
			t.Fatalf("mount = %+v", mount)
		}
	}

	// custom.json lives next to the rendered compose files.
	metaPath := filepath.Join(instance.ComposeDir, customMetaFile)
	if _, err := os.Stat(metaPath); err != nil {
		t.Fatalf("custom.json missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(instance.ComposeDir, "compose.yaml")); err != nil {
		t.Fatalf("compose.yaml missing: %v", err)
	}
	// The rendered compose keeps the whitelisted template semantics.
	body, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose: %v", err)
	}
	if !strings.Contains(string(body), "image: traefik/whoami:v1.10.3") || !strings.Contains(string(body), "io.app-panel.app: \"traefik-whoami-v1-10-3\"") {
		t.Fatalf("rendered compose:\n%s", body)
	}

	// Instance icon: generated SVG in the chosen colour.
	icon := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/icon", nil, cookie, "")
	if icon.status != http.StatusOK || !strings.Contains(string(icon.body), "#8b5cf6") {
		t.Fatalf("instance icon status = %d body = %s", icon.status, string(icon.body))
	}
	if cache := icon.header.Get("Cache-Control"); cache != catalog.CacheControlHeader {
		t.Fatalf("icon cache = %q", cache)
	}
	if missing := env.request(t, http.MethodGet, "/api/v1/instances/inst_nope/icon", nil, cookie, ""); missing.status != http.StatusNotFound {
		t.Fatalf("missing instance icon = %d", missing.status)
	}

	// Uninstall stops the containers (compose down), then marks the instance
	// uninstalled and cleans the metadata.
	downsBefore := executor.count("down")
	uninstall := env.request(t, http.MethodDelete, "/api/v1/instances/"+instance.ID, nil, cookie, csrf)
	if uninstall.status != http.StatusAccepted {
		t.Fatalf("uninstall = %d, body = %s", uninstall.status, uninstall.body)
	}
	if task := waitTask(t, env, decode[taskActionResponse](t, uninstall).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("uninstall task = %s %s", task.Status, task.ErrorMessage)
	}
	if executor.count("down") != downsBefore+1 {
		t.Fatalf("uninstall did not run compose down: %v", executor.calls)
	}
	if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
		t.Fatalf("custom.json not cleaned: %v", err)
	}
	detail := decode[instanceItem](t, env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, ""))
	if detail.Status != model.InstanceStatusUninstalled {
		t.Fatalf("status after uninstall = %s", detail.Status)
	}
	if again := env.request(t, http.MethodDelete, "/api/v1/instances/"+instance.ID, nil, cookie, csrf); again.status != http.StatusConflict {
		t.Fatalf("second uninstall = %d", again.status)
	}
}

func TestCustomDeploymentComposeMode(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)

	result := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customComposeRequest("it-tools-panel"), cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task = %s %s", task.ErrorCode, task.ErrorMessage)
	}
	listed := decode[instanceListResponse](t, env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, ""))
	if listed.Count != 1 {
		t.Fatalf("instances = %+v", listed)
	}
	instance := listed.Instances[0]
	if !strings.HasPrefix(instance.AppID, "corentinth-it-tools") {
		t.Fatalf("instance app id = %q", instance.AppID)
	}
	if instance.Custom == nil || instance.Custom.Mode != catalog.ModeCompose {
		t.Fatalf("custom meta = %+v", instance.Custom)
	}
	if instance.Custom.Definition == "" {
		t.Fatal("compose definition not persisted")
	}
	if len(instance.Ports) != 1 || instance.Ports[0].HostPort != 18087 {
		t.Fatalf("ports = %+v", instance.Ports)
	}
	// A second deployment of the same Compose is allowed: instances are
	// independent, the template id is never stored in the catalog.
	second := map[string]any{}
	for key, value := range customComposeRequest("it-tools-panel-2") {
		second[key] = value
	}
	appCopy := map[string]any{}
	for key, value := range second["app"].(map[string]any) {
		appCopy[key] = value
	}
	appCopy["composeText"] = strings.Replace(appCopy["composeText"].(string), "18087", "18088", 1)
	second["app"] = appCopy
	again := env.request(t, http.MethodPost, "/api/v1/deployments/custom", second, cookie, csrf)
	if again.status != http.StatusAccepted {
		t.Fatalf("second deploy = %d, body = %s", again.status, again.body)
	}
	if task := waitTask(t, env, decode[deploymentResponse](t, again).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("second task = %s %s", task.ErrorCode, task.ErrorMessage)
	}
}

func TestCustomDeploymentValidation(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)

	cases := []struct {
		name   string
		mutate func(map[string]any) map[string]any
		code   string
		want   string
	}{
		{"missing name", func(body map[string]any) map[string]any { body["name"] = ""; return body }, CodeDeploymentInvalid, "实例名称"},
		{"duplicate name", func(body map[string]any) map[string]any { body["name"] = "qb-known"; return body }, CodeInstanceConflict, ""},
		{"bad image", func(body map[string]any) map[string]any {
			app := body["app"].(map[string]any)
			app["image"] = "nginx; rm -rf /"
			return body
		}, CodeAppInvalid, "镜像"},
		{"unsafe compose", func(body map[string]any) map[string]any {
			body["app"] = map[string]any{"mode": "compose", "category": "tools", "composeText": "services:\n  a:\n    image: a:1\n    volumes:\n      - /etc/shadow:/shadow\n"}
			return body
		}, CodeAppInvalid, "系统目录"},
		{"multi service", func(body map[string]any) map[string]any {
			body["app"] = map[string]any{"mode": "compose", "category": "tools", "composeText": "services:\n  a:\n    image: a:1\n  b:\n    image: b:1\n"}
			return body
		}, CodeAppInvalid, "单容器"},
		{"any bind", func(body map[string]any) map[string]any { body["hostIp"] = "0.0.0.0"; return body }, "E_BIND_ANY_CONFIRM", ""},
		{"bad storage", func(body map[string]any) map[string]any { body["storageRoot"] = "/no-such-storage"; return body }, CodePathInvalid, ""},
		{"bad mount override", func(body map[string]any) map[string]any {
			body["mounts"] = map[string]string{"data": "/etc/evil"}
			return body
		}, CodeDeploymentInvalid, "hostfs"},
	}
	// Seed one instance so the duplicate-name case has something to collide with.
	first := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-known"), cookie, csrf)
	if first.status != http.StatusAccepted {
		t.Fatalf("seed deploy = %d", first.status)
	}
	waitTask(t, env, decode[deploymentResponse](t, first).TaskID)
	pullsBefore := executor.count("pull")

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body := testCase.mutate(customFormRequest("custom-invalid"))
			result := env.request(t, http.MethodPost, "/api/v1/deployments/custom", body, cookie, csrf)
			if result.status < 400 {
				t.Fatalf("expected rejection, got %d body = %s", result.status, result.body)
			}
			envelope := decodeError(t, result)
			if envelope.Code != testCase.code {
				t.Fatalf("code = %s, want %s (%s)", envelope.Code, testCase.code, envelope.Message)
			}
			if testCase.want != "" && !strings.Contains(envelope.Message, testCase.want) {
				t.Fatalf("message = %q, want contains %q", envelope.Message, testCase.want)
			}
		})
	}
	if pulls := executor.count("pull"); pulls != pullsBefore {
		t.Fatalf("validation failures must not run compose: %d pulls", pulls)
	}
}

func TestCustomDeploymentFailureCleansUp(t *testing.T) {
	executor := &fakeExecutor{upErr: errors.New("容器启动失败")}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	result := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customFormRequest("custom-broken"), cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusFailed {
		t.Fatalf("task = %s", task.Status)
	}
	if executor.count("down") == 0 {
		t.Fatalf("failed custom deploy must clean up: %+v", executor.calls)
	}
	// No instance row and no leftover metadata.
	listed := decode[instanceListResponse](t, env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, ""))
	if listed.Count != 0 {
		t.Fatalf("failed custom deploy wrote an instance: %+v", listed)
	}
	if _, err := os.Stat(filepath.Join(env.cfg.DataDir, "compose", created.InstanceID, customMetaFile)); !os.IsNotExist(err) {
		t.Fatalf("custom.json left behind: %v", err)
	}
}

func TestCatalogDiagnosticsWhenMissing(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.Catalog = catalog.Empty().WithDiagnostics([]string{"/app/catalog", "/data/catalog"}, "未找到应用目录")
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, _ := env.login(t)
	result := env.request(t, http.MethodGet, "/api/v1/catalog/apps", nil, cookie, "")
	if result.status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", result.status, result.body)
	}
	body := decodeError(t, result)
	if body.Code != CodeCatalogUnavailable || !strings.Contains(body.Message, "未找到应用目录") {
		t.Fatalf("error = %+v", body)
	}
	paths, ok := body.Details["searchPaths"].([]any)
	if !ok || len(paths) != 2 {
		t.Fatalf("details = %+v", body.Details)
	}
}

func TestCustomTaskPayloadRoundTrip(t *testing.T) {
	// The custom package travels inside the task payload so a restart between
	// request and execution cannot lose the definition.
	payload := deployTaskPayload{
		AppID:      "whoami",
		InstanceID: "inst_x",
		Custom: &customTaskSpec{
			App:        catalog.App{ID: "whoami", Name: "Whoami"},
			Template:   "services: {}",
			SourceMode: catalog.ModeCompose,
		},
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded deployTaskPayload
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Custom == nil || decoded.Custom.App.ID != "whoami" || decoded.Custom.SourceMode != catalog.ModeCompose {
		t.Fatalf("round trip = %+v", decoded.Custom)
	}
}

func TestDeploymentWritesComposeProjectBeforePull(t *testing.T) {
	// docker compose runs with the project directory as cwd; the directory must
	// already exist when the pull step starts (it used to run before prepare).
	executor := &fakeExecutor{onPull: func(dir string) error {
		if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, ".env")); err != nil {
			return err
		}
		return nil
	}}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)

	builtin := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-pre-pull"), cookie, csrf)
	if builtin.status != http.StatusAccepted {
		t.Fatalf("builtin deploy = %d", builtin.status)
	}
	if task := waitTask(t, env, decode[deploymentResponse](t, builtin).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("builtin task = %s %s", task.ErrorCode, task.ErrorMessage)
	}
	custom := env.request(t, http.MethodPost, "/api/v1/deployments/custom", customFormRequest("custom-pre-pull"), cookie, csrf)
	if custom.status != http.StatusAccepted {
		t.Fatalf("custom deploy = %d body = %s", custom.status, custom.body)
	}
	if task := waitTask(t, env, decode[deploymentResponse](t, custom).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("custom task = %s %s", task.ErrorCode, task.ErrorMessage)
	}
}
