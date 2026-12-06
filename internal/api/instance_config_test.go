package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
)

// deployAndWait deploys with the given body and returns the created instance.
func deployAndWait(t *testing.T, env *testEnv, cookie *http.Cookie, csrf string, body map[string]any) instanceItem {
	t.Helper()
	result := env.request(t, http.MethodPost, "/api/v1/deployments", body, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task status = %s, error = %s %s", task.Status, task.ErrorCode, task.ErrorMessage)
	}
	list := decode[struct {
		Instances []instanceItem `json:"instances"`
	}](t, env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, ""))
	if len(list.Instances) == 0 {
		t.Fatal("instance list is empty")
	}
	return list.Instances[len(list.Instances)-1]
}

func TestDeploymentCustomEnvPortsAndMounts(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "media", "movies"), 0o750); err != nil {
		t.Fatal(err)
	}
	body := deploymentBody("qb-custom")
	body["env"] = map[string]string{"WEBUI_PORT": "9091"}
	body["extraEnv"] = map[string]string{"QB_MODE": "fast"}
	body["extraPorts"] = []map[string]any{{"hostPort": 51414, "containerPort": 51413, "protocol": "udp"}}
	body["extraMounts"] = []map[string]any{{"hostPath": "/media/movies", "target": "/media/movies", "mode": "ro"}}
	instance := deployAndWait(t, env, cookie, csrf, body)

	compose, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose: %v", err)
	}
	text := string(compose)
	for _, want := range []string{"WEBUI_PORT=9091", "QB_MODE=fast", "127.0.0.1:51414:51413/udp", "/media/movies:/media/movies:ro"} {
		if !strings.Contains(text, want) {
			t.Fatalf("compose 缺少 %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "WEBUI_PORT=8080") {
		t.Fatalf("环境变量覆盖未生效:\n%s", text)
	}
	ports := map[string]model.InstancePort{}
	for _, port := range instance.Ports {
		ports[port.Name] = port
	}
	if ports["web"].HostPort != 8080 {
		t.Fatalf("declared port = %+v", ports["web"])
	}
	extraFound := false
	for _, port := range instance.Ports {
		if strings.HasPrefix(port.Name, "extra-") && port.HostPort == 51414 && port.ContainerPort == 51413 && port.Protocol == "udp" {
			extraFound = true
		}
	}
	if !extraFound {
		t.Fatalf("额外端口未写入 instance_ports: %+v", instance.Ports)
	}
	mountFound := false
	for _, mount := range instance.Mounts {
		if mount.Target == "/media/movies" && mount.HostPath == "/media/movies" && mount.Mode == "ro" {
			mountFound = true
		}
	}
	if !mountFound {
		t.Fatalf("额外挂载未写入 instance_mounts: %+v", instance.Mounts)
	}

	config, err := os.ReadFile(filepath.Join(instance.ComposeDir, configFile))
	if err != nil {
		t.Fatalf("config.json missing: %v", err)
	}
	if !strings.Contains(string(config), "\"WEBUI_PORT\": \"9091\"") || !strings.Contains(string(config), "\"QB_MODE\": \"fast\"") {
		t.Fatalf("config.json 缺少环境变量:\n%s", config)
	}
}

func TestDeploymentAllowAnyBind(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	body := deploymentBody("qb-any")
	body["hostIp"] = "0.0.0.0"
	body["allowAnyBind"] = true
	instance := deployAndWait(t, env, cookie, csrf, body)
	if len(instance.Ports) != 1 || instance.Ports[0].BindIP != "0.0.0.0" {
		t.Fatalf("ports = %+v", instance.Ports)
	}
	compose, _ := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if !strings.Contains(string(compose), "0.0.0.0:8080:8080/tcp") {
		t.Fatalf("compose = %s", compose)
	}
}

func TestDeploymentRejectsInvalidExtras(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	cases := []struct {
		name   string
		mutate func(map[string]any)
		want   int
	}{
		{"bad env name", func(body map[string]any) { body["extraEnv"] = map[string]string{"1BAD": "x"} }, http.StatusBadRequest},
		{"env newline", func(body map[string]any) { body["env"] = map[string]string{"WEBUI_PORT": "1\nX"} }, http.StatusBadRequest},
		{"system mount", func(body map[string]any) {
			body["extraMounts"] = []map[string]any{{"hostPath": "/etc", "target": "/extra"}}
		}, http.StatusBadRequest},
		{"escaping mount", func(body map[string]any) {
			body["extraMounts"] = []map[string]any{{"hostPath": "/media/../etc", "target": "/extra"}}
		}, http.StatusBadRequest},
		{"port conflict with declared", func(body map[string]any) {
			body["extraPorts"] = []map[string]any{{"hostPort": 8080, "containerPort": 9000}}
		}, http.StatusConflict},
		{"bad protocol", func(body map[string]any) {
			body["extraPorts"] = []map[string]any{{"hostPort": 9500, "containerPort": 9500, "protocol": "sctp"}}
		}, http.StatusBadRequest},
		{"undisclosed secret", func(body map[string]any) { body["secrets"] = map[string]string{"TZ": "abcdefgh"} }, http.StatusBadRequest},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			body := deploymentBody("qb-bad-" + strings.ReplaceAll(testCase.name, " ", "-"))
			testCase.mutate(body)
			result := env.request(t, http.MethodPost, "/api/v1/deployments", body, cookie, csrf)
			if result.status != testCase.want {
				t.Fatalf("status = %d, want %d, body = %s", result.status, testCase.want, result.body)
			}
		})
	}
	if executor.count("pull") != 0 {
		t.Fatalf("validation failures must not run compose: %+v", executor.calls)
	}
}

func TestInstanceConfigReadAndUpdate(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "media", "tv"), 0o750); err != nil {
		t.Fatal(err)
	}
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-config"))

	// GET: the configuration is returned without secret values.
	read := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, "")
	if read.status != http.StatusOK {
		t.Fatalf("config status = %d, body = %s", read.status, read.body)
	}
	if strings.Contains(string(read.body), "secrets\":{") {
		t.Fatalf("config exposes a secrets map: %s", read.body)
	}
	config := decode[instanceConfigResponse](t, read)
	if config.HostIP != "127.0.0.1" || config.PUID != 1000 || config.TZ != "Asia/Shanghai" {
		t.Fatalf("config = %+v", config)
	}
	if len(config.Ports) != 1 || config.Ports[0].HostPort != 8080 {
		t.Fatalf("config ports = %+v", config.Ports)
	}
	if config.Env["WEBUI_PORT"] != "8080" {
		t.Fatalf("config env = %+v", config.Env)
	}

	// PUT: change the host port, add a mount and an environment variable.
	update := map[string]any{
		"hostIp": "127.0.0.1",
		"ports":  []map[string]any{{"name": "web", "hostPort": 18080, "containerPort": 8080, "protocol": "tcp"}},
		"mounts": []map[string]any{
			{"role": "config", "hostPath": "/appdata/qb-config", "target": "/config", "mode": "rw", "type": "bind"},
			{"role": "downloads", "hostPath": "/media/downloads", "target": "/downloads", "mode": "rw", "type": "bind"},
			{"role": "media-tv", "hostPath": "/media/tv", "target": "/media/tv", "mode": "ro", "type": "bind", "extra": true},
		},
		"env": map[string]string{"WEBUI_PORT": "9091", "QB_DEBUG": "1"},
	}
	// A running app is updated in place (compose up recreates the containers).
	result := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", update, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("update status = %d, body = %s", result.status, result.body)
	}
	created := decode[taskActionResponse](t, result)
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("update task = %s %s %s", task.Status, task.ErrorCode, task.ErrorMessage)
	}
	compose, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(compose)
	for _, want := range []string{"127.0.0.1:18080:8080/tcp", "WEBUI_PORT=9091", "QB_DEBUG=1", "/media/tv:/media/tv:ro"} {
		if !strings.Contains(text, want) {
			t.Fatalf("compose 缺少 %q:\n%s", want, text)
		}
	}
	detail := decode[instanceItem](t, env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, ""))
	if len(detail.Ports) != 1 || detail.Ports[0].HostPort != 18080 {
		t.Fatalf("instance ports = %+v", detail.Ports)
	}
	found := false
	for _, mount := range detail.Mounts {
		if mount.Target == "/media/tv" && mount.HostPath == "/media/tv" {
			found = true
		}
	}
	if !found {
		t.Fatalf("instance mounts = %+v", detail.Mounts)
	}
	after := decode[instanceConfigResponse](t, env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, ""))
	if after.Env["WEBUI_PORT"] != "9091" || after.ExtraEnv["QB_DEBUG"] != "1" {
		t.Fatalf("config after update = %+v", after)
	}
	if len(after.Ports) != 1 || after.Ports[0].HostPort != 18080 {
		t.Fatalf("config ports after update = %+v", after.Ports)
	}
	snapshot, err := os.ReadFile(filepath.Join(instance.ComposeDir, configFile))
	if err != nil {
		t.Fatalf("config.json missing: %v", err)
	}
	if !strings.Contains(string(snapshot), "18080") {
		t.Fatalf("config.json 未更新:\n%s", snapshot)
	}
}

func TestInstanceConfigSelfPortDoesNotConflict(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-selfport"))
	// Changing only an environment variable keeps the current host port; the
	// instance must not conflict with itself.
	result := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{
		"env": map[string]string{"WEBUI_PORT": "8080"},
	}, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("update status = %d, body = %s", result.status, result.body)
	}
	created := decode[taskActionResponse](t, result)
	if task := waitTask(t, env, created.TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task = %s %s", task.Status, task.ErrorMessage)
	}
}

func TestInstanceConfigValidation(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, taken := env.login(t)
	instance := deployAndWait(t, env, cookie, taken, deploymentBody("qb-validate"))
	if err := env.server.Instances().UpdateStatus(context.Background(), instance.ID, model.InstanceStatusStopped); err != nil {
		t.Fatal(err)
	}

	// Missing CSRF.
	missing := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{"env": map[string]string{"WEBUI_PORT": "9099"}}, cookie, "")
	if missing.status != http.StatusForbidden {
		t.Fatalf("missing csrf = %d", missing.status)
	}
	// Unauthorized.
	unauthorized := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, nil, "")
	if unauthorized.status != http.StatusUnauthorized {
		t.Fatalf("unauthorized = %d", unauthorized.status)
	}
	cases := []struct {
		name   string
		body   map[string]any
		status int
	}{
		{"bad ip", map[string]any{"hostIp": "not-an-ip"}, http.StatusBadRequest},
		{"any bind needs confirm", map[string]any{"hostIp": "0.0.0.0"}, http.StatusBadRequest},
		{"bad env name", map[string]any{"env": map[string]string{"BAD NAME": "1"}}, http.StatusBadRequest},
		{"env newline", map[string]any{"env": map[string]string{"WEBUI_PORT": "1\n2"}}, http.StatusBadRequest},
		{"system mount", map[string]any{"mounts": []map[string]any{{"role": "x", "hostPath": "/etc", "target": "/x", "mode": "ro", "extra": true}}}, http.StatusBadRequest},
		{"bad port", map[string]any{"ports": []map[string]any{{"name": "web", "hostPort": 70000, "containerPort": 8080}}}, http.StatusBadRequest},
		{"unknown secret", map[string]any{"secrets": map[string]string{"TZ": "abcdefgh"}}, http.StatusBadRequest},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", testCase.body, cookie, taken)
			if result.status != testCase.status {
				t.Fatalf("status = %d, want %d, body = %s", result.status, testCase.status, result.body)
			}
		})
	}
	missingInstance := env.request(t, http.MethodGet, "/api/v1/instances/inst_missing/config", nil, cookie, "")
	if missingInstance.status != http.StatusNotFound {
		t.Fatalf("missing instance = %d", missingInstance.status)
	}
}

func TestInstanceConfigRejectsUninstalled(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-uninstall"))
	result := env.request(t, http.MethodDelete, "/api/v1/instances/"+instance.ID, nil, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("uninstall = %d, body = %s", result.status, result.body)
	}
	if task := waitTask(t, env, decode[taskActionResponse](t, result).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("uninstall task = %s %s", task.Status, task.ErrorMessage)
	}
	update := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{"env": map[string]string{"WEBUI_PORT": "9099"}}, cookie, csrf)
	if update.status != http.StatusConflict {
		t.Fatalf("uninstalled update = %d, body = %s", update.status, update.body)
	}
}

func TestInstanceConfigUpdateRollsBackOnFailure(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-rollback"))
	before, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	executor.mu.Lock()
	executor.upErr = errTestUp
	executor.mu.Unlock()
	result := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{
		"env": map[string]string{"WEBUI_PORT": "9999"},
	}, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("update status = %d", result.status)
	}
	created := decode[taskActionResponse](t, result)
	if task := waitTask(t, env, created.TaskID); task.Status != model.TaskStatusFailed {
		t.Fatalf("task should fail: %s", task.Status)
	}
	after, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("compose.yaml 未回滚:\nbefore=%s\nafter=%s", before, after)
	}
	detail := decode[instanceItem](t, env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, ""))
	if len(detail.Ports) != 1 || detail.Ports[0].HostPort != 8080 {
		t.Fatalf("实例端口不应被更新: %+v", detail.Ports)
	}
}

func TestInstanceConfigLegacyInstanceFallback(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-legacy"))
	// Remove the snapshot to simulate an instance deployed by an older panel.
	if err := os.Remove(filepath.Join(instance.ComposeDir, configFile)); err != nil {
		t.Fatal(err)
	}
	read := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, "")
	if read.status != http.StatusOK {
		t.Fatalf("legacy config status = %d, body = %s", read.status, read.body)
	}
	config := decode[instanceConfigResponse](t, read)
	if config.Snapshot {
		t.Fatal("legacy instance should report snapshot=false")
	}
	if config.HostIP != "127.0.0.1" || config.PUID != 1000 {
		t.Fatalf("derived config = %+v", config)
	}
	if len(config.Ports) != 1 || config.Ports[0].Name != "web" || config.Ports[0].HostPort != 8080 {
		t.Fatalf("derived ports = %+v", config.Ports)
	}
	roles := map[string]string{}
	for _, mount := range config.Mounts {
		roles[mount.Target] = mount.HostPath
	}
	if !strings.HasPrefix(roles["/config"], "/appdata/") {
		t.Fatalf("derived mounts = %+v", config.Mounts)
	}
	if config.Env["WEBUI_PORT"] != "8080" {
		t.Fatalf("derived env = %+v", config.Env)
	}
}

func TestInstanceConfigSecretsNeverLeak(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	body := map[string]any{
		"appId":       "vaultwarden",
		"name":        "vault-config",
		"dataRoot":    "/appdata",
		"storageRoot": "/media",
		"puid":        1000,
		"pgid":        1000,
		"tz":          "Asia/Shanghai",
	}
	instance := deployAndWait(t, env, cookie, csrf, body)
	stored, err := env.server.Instances().Secrets(t.Context(), instance.ID)
	if err != nil {
		t.Fatalf("Secrets: %v", err)
	}
	token := stored["ADMIN_TOKEN"]
	if token == "" {
		t.Fatal("ADMIN_TOKEN was not generated")
	}
	read := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, "")
	if read.status != http.StatusOK {
		t.Fatalf("config status = %d", read.status)
	}
	if strings.Contains(string(read.body), token) {
		t.Fatalf("config leaks the secret value")
	}
	config := decode[instanceConfigResponse](t, read)
	found := false
	for _, key := range config.SecretKeys {
		if key == "ADMIN_TOKEN" {
			found = true
		}
	}
	if !found {
		t.Fatalf("secretKeys = %+v", config.SecretKeys)
	}
	// Updating without a secret keeps the stored value.
	result := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{
		"env": map[string]string{"SIGNUPS_ALLOWED": "false"},
	}, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("update status = %d, body = %s", result.status, result.body)
	}
	created := decode[taskActionResponse](t, result)
	if task := waitTask(t, env, created.TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task = %s %s", task.Status, task.ErrorMessage)
	}
	compose, _ := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if !strings.Contains(string(compose), "ADMIN_TOKEN="+token) {
		t.Fatalf("secret was not preserved during update")
	}
	after, err := env.server.Instances().Secrets(t.Context(), instance.ID)
	if err != nil || after["ADMIN_TOKEN"] != token {
		t.Fatalf("stored secret changed: %v", err)
	}
	// Explicit CSRF-protected reveal returns the decrypted secret without caching.
	if unauth := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/secrets/reveal", nil, cookie, ""); unauth.status != http.StatusForbidden {
		t.Fatalf("reveal without CSRF status = %d, want 403", unauth.status)
	}
	reveal := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/secrets/reveal", nil, cookie, csrf)
	if reveal.status != http.StatusOK {
		t.Fatalf("reveal status = %d, body = %s", reveal.status, reveal.body)
	}
	if got := reveal.header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("reveal Cache-Control = %q, want no-store", got)
	}
	revealed := decode[struct {
		InstanceID string            `json:"instanceId"`
		Secrets    map[string]string `json:"secrets"`
	}](t, reveal)
	if revealed.InstanceID != instance.ID || revealed.Secrets["ADMIN_TOKEN"] != token {
		t.Fatalf("revealed = %+v, want ADMIN_TOKEN=%q", revealed, token)
	}
	_ = json.Valid(compose)
}

var errTestUp = &testUpError{}

type testUpError struct{}

func (e *testUpError) Error() string { return "容器重新应用失败" }

func TestInstanceConfigMountsWhileRunning(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-mounts"))
	config := decode[instanceConfigResponse](t, env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, ""))
	mounts := append([]configMount{}, config.Mounts...)
	if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "media", "extra"), 0o750); err != nil {
		t.Fatal(err)
	}
	mounts = append(mounts, configMount{Role: "extra-media", HostPath: "/media/extra", Target: "/extra", Mode: "ro", Type: "bind", Extra: true})
	// Adding a mount no longer requires stopping the app first.
	changed := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{"mounts": mounts}, cookie, csrf)
	if changed.status != http.StatusAccepted {
		t.Fatalf("mount change while running = %d %s", changed.status, changed.body)
	}
	if task := waitTask(t, env, decode[taskActionResponse](t, changed).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("mount change task = %s %s", task.Status, task.ErrorMessage)
	}
	compose, _ := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if !strings.Contains(string(compose), "/media/extra:/extra:ro") {
		t.Fatalf("extra mount missing from compose:\n%s", compose)
	}

	if anon := env.request(t, http.MethodGet, "/api/v1/host/browse?path=/media", nil, nil, ""); anon.status != http.StatusUnauthorized {
		t.Fatalf("host browse without login = %d", anon.status)
	}
	browse := decode[setupBrowseResponse](t, env.request(t, http.MethodGet, "/api/v1/host/browse?path=/media", nil, cookie, ""))
	if len(browse.Entries) == 0 {
		t.Fatalf("host browse = %+v", browse)
	}
}

func TestInstanceUninstallKeepsInstanceWhenDownFails(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-down-fails"))
	executor.downErr = errTestUp
	result := env.request(t, http.MethodDelete, "/api/v1/instances/"+instance.ID, nil, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("uninstall = %d, body = %s", result.status, result.body)
	}
	if task := waitTask(t, env, decode[taskActionResponse](t, result).TaskID); task.Status != model.TaskStatusFailed || task.ErrorCode != "E_COMPOSE_DOWN" {
		t.Fatalf("uninstall task = %s %s", task.Status, task.ErrorCode)
	}
	detail := decode[instanceItem](t, env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, ""))
	if detail.Status == model.InstanceStatusUninstalled {
		t.Fatalf("instance marked uninstalled although compose down failed")
	}
	// The instance can still be managed: stopping it is accepted.
	executor.downErr = nil
	if stop := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/actions", map[string]any{"action": "stop"}, cookie, csrf); stop.status != http.StatusAccepted {
		t.Fatalf("stop after failed uninstall = %d %s", stop.status, stop.body)
	}
	if bad := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/actions", map[string]any{"action": "uninstall"}, cookie, csrf); bad.status != http.StatusBadRequest {
		t.Fatalf("uninstall via actions = %d", bad.status)
	}
}

func TestInstanceConfigDoesNotLeakCompositeSecretEnv(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, map[string]any{
		"appId":       "dufs",
		"name":        "dufs-secret-check",
		"dataRoot":    "/appdata",
		"storageRoot": "/media",
		"hostIp":      "127.0.0.1",
		"ports":       map[string]any{"web": map[string]any{"hostPort": 18921}},
		"env":         map[string]string{"TZ": "UTC"},
	})

	revealRes := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/secrets/reveal", nil, cookie, csrf)
	if revealRes.status != http.StatusOK {
		t.Fatalf("reveal status = %d, body = %s", revealRes.status, revealRes.body)
	}
	var revealed struct {
		Secrets map[string]string `json:"secrets"`
	}
	revealed = decode[struct {
		Secrets map[string]string `json:"secrets"`
	}](t, revealRes)
	pw := revealed.Secrets["DUFS_PASSWORD"]
	if len(pw) < 12 {
		t.Fatalf("expected generated DUFS_PASSWORD, got %q", pw)
	}

	// 1. Persisted config.json must not contain the secret plaintext.
	rawSnapshot, err := os.ReadFile(filepath.Join(instance.ComposeDir, configFile))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	if strings.Contains(string(rawSnapshot), pw) {
		t.Fatalf("secret plaintext leaked in config.json:\n%s", rawSnapshot)
	}

	// 2. GET /config must not leak the secret plaintext or expose DUFS_AUTH as ExtraEnv.
	cfgRes := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, "")
	if cfgRes.status != http.StatusOK {
		t.Fatalf("config status = %d, body = %s", cfgRes.status, cfgRes.body)
	}
	if strings.Contains(string(cfgRes.body), pw) {
		t.Fatalf("secret plaintext leaked in /config response:\n%s", cfgRes.body)
	}
	cfg := decode[instanceConfigResponse](t, cfgRes)
	if _, leaked := cfg.ExtraEnv["DUFS_AUTH"]; leaked {
		t.Fatalf("template-only composite env DUFS_AUTH should not be in extraEnv: %+v", cfg.ExtraEnv)
	}
	if cfg.Env["TZ"] != "UTC" {
		t.Fatalf("cfg.Env[TZ] = %q, want UTC", cfg.Env["TZ"])
	}

	// 3. Updating runtime config (resetting TZ back to default Asia/Shanghai)
	// must succeed cleanly without colliding on DUFS_AUTH and actually apply TZ.
	updRes := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{
		"env": map[string]string{"TZ": "Asia/Shanghai"},
	}, cookie, csrf)
	if updRes.status != http.StatusAccepted {
		t.Fatalf("update config status = %d, body = %s", updRes.status, updRes.body)
	}
	if task := waitTask(t, env, decode[taskActionResponse](t, updRes).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("update config task = %s %s", task.Status, task.ErrorMessage)
	}
	updatedCompose, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read updated compose.yaml: %v", err)
	}
	if !strings.Contains(string(updatedCompose), "TZ=Asia/Shanghai") {
		t.Fatalf("updated compose.yaml did not reset TZ to Asia/Shanghai:\n%s", updatedCompose)
	}
	if strings.Contains(string(updatedCompose), "TZ=UTC") {
		t.Fatalf("updated compose.yaml still contains stale TZ=UTC:\n%s", updatedCompose)
	}

	// 4. Fallback deriveConfigSnapshot (when config.json is absent) must also scrub composite secrets.
	if err := os.Remove(filepath.Join(instance.ComposeDir, configFile)); err != nil {
		t.Fatal(err)
	}
	legacyRes := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, "")
	if legacyRes.status != http.StatusOK {
		t.Fatalf("legacy config status = %d, body = %s", legacyRes.status, legacyRes.body)
	}
	if strings.Contains(string(legacyRes.body), pw) {
		t.Fatalf("secret plaintext leaked in legacy /config response:\n%s", legacyRes.body)
	}
}

func TestFilterOwnBindingsExcludesLiveDockerAndProcListeners(t *testing.T) {
	detail := instances.Detail{
		Instance: model.Instance{ID: "inst_dufs", Name: "live-dufs"},
		Ports: []model.InstancePort{
			{Name: "web", HostPort: 18901, ContainerPort: 5000, Protocol: "tcp", BindIP: "127.0.0.1"},
		},
	}
	bindings := []ports.Binding{
		// Self: DB reservation, Docker container (labelled with instance ID or named), and docker-proxy /proc listener.
		{Port: 18901, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "reserved", Owner: "inst_dufs"},
		{Port: 18901, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "docker", Owner: "inst_dufs"},
		{Port: 18901, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "docker", Owner: "live-dufs"},
		{Port: 18901, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "proc", Owner: "host-listener"},
		// Unrelated container sharing name prefix on a different port must stay!
		{Port: 18902, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "docker", Owner: "live-dufs-2"},
		{Port: 18902, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "proc", Owner: "host-listener"},
		// Another service like gitea must stay!
		{Port: 30300, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "docker", Owner: "gitea"},
		{Port: 30300, Protocol: ports.ProtocolTCP, IP: "127.0.0.1", Source: "proc", Owner: "host-listener"},
	}
	filtered := filterOwnBindings(bindings, detail)
	if len(filtered) != 4 {
		t.Fatalf("filtered bindings = %+v, want 4 remaining", filtered)
	}
	for _, b := range filtered {
		if b.Port == 18901 {
			t.Fatalf("own port 18901 should have been excluded: %+v", b)
		}
	}
}

func TestDeployFallbackStorageRootWhenUnset(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	// Deploying a ${STORAGE}-mount app without specifying storageRoot must
	// automatically fall back to <appdata>/storage instead of failing 400.
	instance := deployAndWait(t, env, cookie, csrf, map[string]any{
		"appId":    "dufs",
		"name":     "dufs-default-storage",
		"dataRoot": "/appdata",
		"hostIp":   "127.0.0.1",
		"ports":    map[string]any{"web": map[string]any{"hostPort": 18931}},
	})
	var dataMount string
	for _, m := range instance.Mounts {
		if m.Target == "/data" {
			dataMount = m.HostPath
		}
	}
	if !strings.HasSuffix(dataMount, "/storage/dufs") {
		t.Fatalf("expected fallback storage mount .../storage/dufs, got %q (mounts=%+v)", dataMount, instance.Mounts)
	}
}

func TestInstanceConfigMultiServiceUpdate(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	// Multi-service stack (transmission + dufs aux service exposing downloads port)
	// deployed with unset storageRoot, then updated via PUT /config.
	instance := deployAndWait(t, env, cookie, csrf, map[string]any{
		"appId":    "transmission-dufs",
		"name":     "tx-multi-cfg",
		"dataRoot": "/appdata",
		"hostIp":   "127.0.0.1",
		"puid":     1000,
		"pgid":     1000,
		"ports": map[string]any{
			"web":       map[string]any{"hostPort": 18941},
			"downloads": map[string]any{"hostPort": 18942},
			"peer":      map[string]any{"hostPort": 18943},
			"peer-udp":  map[string]any{"hostPort": 18943},
		},
	})

	revealRes := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/secrets/reveal", nil, cookie, csrf)
	if revealRes.status != http.StatusOK {
		t.Fatalf("reveal status = %d, body = %s", revealRes.status, revealRes.body)
	}
	revealed := decode[struct {
		Secrets map[string]string `json:"secrets"`
	}](t, revealRes)
	if revealed.Secrets["USER"] == "" || len(revealed.Secrets["PASS"]) < 12 {
		t.Fatalf("expected generated USER/PASS, got %+v", revealed.Secrets)
	}

	cfgRes := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID+"/config", nil, cookie, "")
	if cfgRes.status != http.StatusOK {
		t.Fatalf("config status = %d, body = %s", cfgRes.status, cfgRes.body)
	}
	if strings.Contains(string(cfgRes.body), revealed.Secrets["PASS"]) {
		t.Fatalf("PASS leaked in multi-service /config response")
	}

	// Update aux service port (downloads: 18942 -> 18952) and TZ -> UTC.
	cfg := decode[instanceConfigResponse](t, cfgRes)
	for i := range cfg.Ports {
		if cfg.Ports[i].Name == "downloads" {
			cfg.Ports[i].HostPort = 18952
		}
	}
	updRes := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{
		"ports": cfg.Ports,
		"env":   map[string]string{"TZ": "UTC"},
	}, cookie, csrf)
	if updRes.status != http.StatusAccepted {
		t.Fatalf("update status = %d, body = %s", updRes.status, updRes.body)
	}
	if task := waitTask(t, env, decode[taskActionResponse](t, updRes).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("update task = %s %s", task.Status, task.ErrorMessage)
	}

	composeBytes, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(composeBytes)
	if !strings.Contains(doc, "127.0.0.1:18952:5000/tcp") {
		t.Fatalf("aux service downloads port not updated to 18952:\n%s", doc)
	}
	if !strings.Contains(doc, "TZ=UTC") {
		t.Fatalf("TZ not updated to UTC:\n%s", doc)
	}
}
