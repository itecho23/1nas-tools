package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
)

type fakeExecutor struct {
	mu        sync.Mutex
	calls     []string
	configErr error
	pullErr   error
	upErr     error
	downErr   error
	healthErr error
	pullDelay time.Duration
	// upFailures / healthFailures fail only the next N calls, so a rollback
	// that starts the previous version again can succeed.
	upFailures     int
	healthFailures int
	// onUp runs at the start of every Up call (for example to simulate a new
	// version migrating data before it fails).
	onUp func(dir string)
	// onPull inspects the project directory when pull starts (docker compose
	// needs the directory and compose.yaml to exist before it runs).
	onPull func(dir string) error
}

func (f *fakeExecutor) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeExecutor) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, item := range f.calls {
		if item == call {
			total++
		}
	}
	return total
}

func (f *fakeExecutor) Config(ctx context.Context, project compose.Project) (string, error) {
	f.record("config")
	if f.configErr != nil {
		return "", f.configErr
	}
	return "services: {}", nil
}

func (f *fakeExecutor) Pull(ctx context.Context, project compose.Project) error {
	f.record("pull")
	if f.onPull != nil {
		if err := f.onPull(project.Dir); err != nil {
			return &compose.Error{Op: "pull", Message: "chdir " + project.Dir + ": " + err.Error()}
		}
	}
	if f.pullDelay > 0 {
		select {
		case <-time.After(f.pullDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.pullErr
}

func (f *fakeExecutor) Up(ctx context.Context, project compose.Project) error {
	f.record("up")
	if f.onUp != nil {
		f.onUp(project.Dir)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.upFailures > 0 {
		f.upFailures--
		return errTestUp
	}
	return f.upErr
}

func (f *fakeExecutor) Down(ctx context.Context, project compose.Project) error {
	f.record("down")
	return f.downErr
}

func (f *fakeExecutor) PS(ctx context.Context, project compose.Project) ([]compose.ServiceStatus, error) {
	f.record("ps")
	return []compose.ServiceStatus{{Service: "app", Name: "app-1", State: "running", Health: "healthy"}}, nil
}

func (f *fakeExecutor) Health(ctx context.Context, project compose.Project) error {
	f.record("health")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.healthFailures > 0 {
		f.healthFailures--
		return errors.New("health check failed")
	}
	return f.healthErr
}

// newFakeDockerAPI is a minimal Docker daemon stub so deployment tests never
// touch the developer machine's Docker socket.
func newFakeDockerAPI(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/version"):
			writeJSON(w, http.StatusOK, map[string]any{"Version": "27.0.0", "ApiVersion": "1.46"})
		case strings.HasSuffix(r.URL.Path, "/info"):
			writeJSON(w, http.StatusOK, map[string]any{"ServerVersion": "27.0.0", "Driver": "overlay2", "DockerRootDir": "/var/lib/docker", "ContainersRunning": 0})
		case strings.Contains(r.URL.Path, "/containers/json"):
			writeJSON(w, http.StatusOK, []any{})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func newDeployEnv(t *testing.T, executor *fakeExecutor) *testEnv {
	t.Helper()
	return newDeployEnvWith(t, executor)
}

// newDeployEnvWith accepts any executor (e.g. one that also reads logs).
func newDeployEnvWith(t *testing.T, executor compose.Executor) *testEnv {
	t.Helper()
	dockerURL := newFakeDockerAPI(t)
	env := newTestEnvWith(t, func(cfg *config.Config) {
		cfg.DockerHost = dockerURL
	}, func(options *Options) {
		options.Compose = executor
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "media", "downloads"), 0o750); err != nil {
		t.Fatalf("create storage root: %v", err)
	}
	return env
}

func deploymentBody(name string) map[string]any {
	return map[string]any{
		"appId":       "qbittorrent",
		"name":        name,
		"dataRoot":    "/appdata",
		"storageRoot": "/media",
		"puid":        1000,
		"pgid":        1000,
		"tz":          "Asia/Shanghai",
	}
}

func terminal(status string) bool {
	switch status {
	case model.TaskStatusSucceeded, model.TaskStatusFailed, model.TaskStatusCanceled, model.TaskStatusInterrupted:
		return true
	default:
		return false
	}
}

func waitTask(t *testing.T, env *testEnv, taskID string) *model.Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		task, err := env.server.Tasks().Get(context.Background(), taskID)
		if err != nil {
			t.Fatalf("get task %s: %v", taskID, err)
		}
		if terminal(task.Status) {
			return task
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s did not finish, status = %s", taskID, task.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDeploymentSuccessCreatesInstance(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)

	result := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-test"), cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	if created.TaskID == "" || created.Status != model.TaskStatusQueued {
		t.Fatalf("deploy response = %+v", created)
	}
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task status = %s, error = %s %s, logs = %+v", task.Status, task.ErrorCode, task.ErrorMessage, task.Steps)
	}
	if task.Progress != 100 || len(task.Steps) != 6 {
		t.Fatalf("task progress/step = %d/%d", task.Progress, len(task.Steps))
	}
	for _, step := range task.Steps {
		if step.State != model.TaskStepSucceeded {
			t.Fatalf("step %s state = %s (detail %s)", step.Step, step.State, step.Detail)
		}
	}
	for _, call := range []string{"config", "pull", "up", "health"} {
		if executor.count(call) == 0 {
			t.Fatalf("fake executor missing call %q: %+v", call, executor.calls)
		}
	}
	if executor.count("down") != 0 {
		t.Fatalf("successful deployment must not call down: %+v", executor.calls)
	}

	// Compose files on disk.
	var payload deployTaskPayload
	if err := json.Unmarshal([]byte(task.PayloadJSON), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	composePath := filepath.Join(payload.ComposeDir, "compose.yaml")
	if _, err := os.Stat(composePath); err != nil {
		t.Fatalf("compose.yaml missing: %v", err)
	}
	info, err := os.Stat(filepath.Join(payload.ComposeDir, ".env"))
	if err != nil {
		t.Fatalf(".env missing: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf(".env mode = %o", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(payload.ComposeDir, "metadata.json")); err != nil {
		t.Fatalf("metadata.json missing: %v", err)
	}

	// Task detail and list.
	detailResult := env.request(t, http.MethodGet, "/api/v1/tasks/"+task.ID, nil, cookie, "")
	if detailResult.status != http.StatusOK {
		t.Fatalf("task detail status = %d", detailResult.status)
	}
	detail := decode[taskDetailResponse](t, detailResult)
	if detail.Status != model.TaskStatusSucceeded || len(detail.Logs) == 0 {
		t.Fatalf("task detail = %+v", detail.Task)
	}
	listResult := env.request(t, http.MethodGet, "/api/v1/tasks?status=succeeded", nil, cookie, "")
	if listResult.status != http.StatusOK {
		t.Fatalf("task list status = %d", listResult.status)
	}
	if listed := decode[taskListResponse](t, listResult); listed.Count != 1 {
		t.Fatalf("task list = %+v", listed)
	}

	// Instance list and detail.
	instancesResult := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	if instancesResult.status != http.StatusOK {
		t.Fatalf("instances status = %d, body = %s", instancesResult.status, instancesResult.body)
	}
	instanceList := decode[struct {
		Instances []instanceItem `json:"instances"`
		Count     int            `json:"count"`
	}](t, instancesResult)
	if instanceList.Count != 1 || instanceList.Instances[0].Name != "qb-test" {
		t.Fatalf("instances = %+v", instanceList)
	}
	instance := instanceList.Instances[0]
	if instance.Status != model.InstanceStatusRunning || instance.ComposeDir != payload.ComposeDir {
		t.Fatalf("instance = %+v", instance)
	}
	if len(instance.Ports) != 1 || instance.Ports[0].HostPort != 8080 || instance.Ports[0].ContainerPort != 8080 {
		t.Fatalf("instance ports = %+v", instance.Ports)
	}
	if len(instance.Mounts) != 2 {
		t.Fatalf("instance mounts = %+v", instance.Mounts)
	}
	instanceDetail := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, "")
	if instanceDetail.status != http.StatusOK {
		t.Fatalf("instance detail status = %d", instanceDetail.status)
	}
}

func TestDeploymentPortAndMountOverrides(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	body := deploymentBody("qb-override")
	body["ports"] = map[string]any{"web": map[string]any{"hostPort": 18080}}
	body["mounts"] = map[string]any{"config": "/appdata/custom-qb", "downloads": "/media/downloads"}
	result := env.request(t, http.MethodPost, "/api/v1/deployments", body, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	waitTask(t, env, created.TaskID)
	listResult := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	list := decode[struct {
		Instances []instanceItem `json:"instances"`
	}](t, listResult)
	if len(list.Instances) != 1 {
		t.Fatalf("instances = %+v", list)
	}
	detail := list.Instances[0]
	if len(detail.Ports) != 1 || detail.Ports[0].HostPort != 18080 {
		t.Fatalf("port override not applied: %+v", detail.Ports)
	}
	found := false
	for _, mount := range detail.Mounts {
		if mount.Role == "config" && mount.HostPath == "/appdata/custom-qb" {
			found = true
		}
	}
	if !found {
		t.Fatalf("mount override not applied: %+v", detail.Mounts)
	}
}

func TestDeploymentFailureCleansUp(t *testing.T) {
	executor := &fakeExecutor{upErr: errors.New("容器启动失败")}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)

	result := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-broken"), cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)
	task := waitTask(t, env, created.TaskID)
	if task.Status != model.TaskStatusFailed {
		t.Fatalf("task status = %s", task.Status)
	}
	if task.ErrorCode != "E_COMPOSE_UP" || !strings.Contains(task.ErrorMessage, "容器启动失败") {
		t.Fatalf("task error = %s %s", task.ErrorCode, task.ErrorMessage)
	}
	var failedStep string
	for _, step := range task.Steps {
		if step.State == model.TaskStepFailed {
			failedStep = step.Step
		}
	}
	if failedStep != stepApply {
		t.Fatalf("failed step = %q", failedStep)
	}
	if executor.count("down") == 0 {
		t.Fatalf("failed deployment must clean up with down: %+v", executor.calls)
	}
	instancesResult := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	if list := decode[struct {
		Count int `json:"count"`
	}](t, instancesResult); list.Count != 0 {
		t.Fatalf("failed deployment wrote an instance: %+v", list)
	}
}

func TestDeploymentValidationAuthAndCSRF(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)

	unauthorized := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-test"), nil, "")
	if unauthorized.status != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorized.status)
	}
	if body := decodeError(t, unauthorized); body.Code != CodeUnauthorized {
		t.Fatalf("unauthorized code = %s", body.Code)
	}
	cookie, _ := env.login(t)
	missingCSRF := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-test"), cookie, "")
	if missingCSRF.status != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d", missingCSRF.status)
	}
	if body := decodeError(t, missingCSRF); body.Code != CodeCSRFRequired {
		t.Fatalf("missing csrf code = %s", body.Code)
	}
	cookie, csrf := env.login(t)

	notFound := env.request(t, http.MethodPost, "/api/v1/deployments", map[string]any{"appId": "nope"}, cookie, csrf)
	if notFound.status != http.StatusNotFound {
		t.Fatalf("missing app status = %d, body = %s", notFound.status, notFound.body)
	}

	traversal := deploymentBody("qb-test")
	traversal["mounts"] = map[string]string{"downloads": "/etc/evil"}
	badMount := env.request(t, http.MethodPost, "/api/v1/deployments", traversal, cookie, csrf)
	if badMount.status != http.StatusBadRequest {
		t.Fatalf("traversal status = %d, body = %s", badMount.status, badMount.body)
	}
	if body := decodeError(t, badMount); body.Code != CodeDeploymentInvalid {
		t.Fatalf("traversal code = %s", body.Code)
	}

	anyBind := deploymentBody("qb-test")
	anyBind["hostIp"] = "0.0.0.0"
	badBind := env.request(t, http.MethodPost, "/api/v1/deployments", anyBind, cookie, csrf)
	if badBind.status != http.StatusBadRequest {
		t.Fatalf("any bind status = %d, body = %s", badBind.status, badBind.body)
	}
	if body := decodeError(t, badBind); body.Code != ports.CodeBindAnyConfirm {
		t.Fatalf("any bind code = %s", body.Code)
	}

	missingStorage := deploymentBody("qb-test")
	missingStorage["storageRoot"] = "/no-such-storage"
	badStorage := env.request(t, http.MethodPost, "/api/v1/deployments", missingStorage, cookie, csrf)
	if badStorage.status != http.StatusBadRequest {
		t.Fatalf("missing storage status = %d, body = %s", badStorage.status, badStorage.body)
	}
	if body := decodeError(t, badStorage); body.Code != CodePathInvalid {
		t.Fatalf("missing storage code = %s", body.Code)
	}
	if executor.count("pull") != 0 {
		t.Fatalf("validation failures must not run compose: %+v", executor.calls)
	}
}

func TestDeploymentIdempotencyKey(t *testing.T) {
	executor := &fakeExecutor{pullDelay: 150 * time.Millisecond}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	body := deploymentBody("qb-idem")

	first := env.requestWithHeader(t, http.MethodPost, "/api/v1/deployments", body, cookie, csrf, "Idempotency-Key", "deploy-key-1")
	if first.status != http.StatusAccepted {
		t.Fatalf("first status = %d, body = %s", first.status, first.body)
	}
	second := env.requestWithHeader(t, http.MethodPost, "/api/v1/deployments", body, cookie, csrf, "Idempotency-Key", "deploy-key-1")
	if second.status != http.StatusAccepted {
		t.Fatalf("second status = %d, body = %s", second.status, second.body)
	}
	firstTask := decode[deploymentResponse](t, first)
	secondTask := decode[deploymentResponse](t, second)
	if firstTask.TaskID != secondTask.TaskID || !secondTask.Idempotent {
		t.Fatalf("idempotency mismatch: %+v vs %+v", firstTask, secondTask)
	}
	waitTask(t, env, firstTask.TaskID)
}

func TestTaskEventsSSE(t *testing.T) {
	executor := &fakeExecutor{pullDelay: 200 * time.Millisecond}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	result := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-sse"), cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, body = %s", result.status, result.body)
	}
	created := decode[deploymentResponse](t, result)

	server := httptest.NewServer(env.handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/tasks/"+created.TaskID+"/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	request.AddCookie(cookie)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("GET events: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("events status = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.Contains(contentType, "text/event-stream") {
		t.Fatalf("content type = %q", contentType)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	text := string(body)
	if !strings.Contains(text, "event: snapshot") {
		t.Fatalf("missing snapshot event: %s", text)
	}
	if !strings.Contains(text, "\"status\":\"succeeded\"") {
		t.Fatalf("missing succeeded terminal event: %s", text)
	}
	if !strings.Contains(text, "event: step") && !strings.Contains(text, "event: log") {
		t.Fatalf("missing step/log events: %s", text)
	}
	if !strings.Contains(text, "\"steps\"") {
		t.Fatalf("snapshot missing steps: %s", text)
	}
}

func TestInstanceActions(t *testing.T) {
	executor := &fakeExecutor{}
	env := newDeployEnv(t, executor)
	cookie, csrf := env.login(t)
	deploy := env.request(t, http.MethodPost, "/api/v1/deployments", deploymentBody("qb-actions"), cookie, csrf)
	if deploy.status != http.StatusAccepted {
		t.Fatalf("deploy status = %d, body = %s", deploy.status, deploy.body)
	}
	created := decode[deploymentResponse](t, deploy)
	waitTask(t, env, created.TaskID)

	listResult := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	list := decode[struct {
		Instances []instanceItem `json:"instances"`
	}](t, listResult)
	if len(list.Instances) != 1 {
		t.Fatalf("instances = %+v", list)
	}
	instance := list.Instances[0]

	stop := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/actions", map[string]any{"action": "stop"}, cookie, csrf)
	if stop.status != http.StatusAccepted {
		t.Fatalf("stop status = %d, body = %s", stop.status, stop.body)
	}
	stopTask := decode[taskActionResponse](t, stop)
	waitTask(t, env, stopTask.TaskID)
	afterStop := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, "")
	if detail := decode[instanceItem](t, afterStop); detail.Status != model.InstanceStatusStopped {
		t.Fatalf("status after stop = %s", detail.Status)
	}

	start := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/actions", map[string]any{"action": "start"}, cookie, csrf)
	if start.status != http.StatusAccepted {
		t.Fatalf("start status = %d, body = %s", start.status, start.body)
	}
	startTask := decode[taskActionResponse](t, start)
	waitTask(t, env, startTask.TaskID)
	afterStart := env.request(t, http.MethodGet, "/api/v1/instances/"+instance.ID, nil, cookie, "")
	if detail := decode[instanceItem](t, afterStart); detail.Status != model.InstanceStatusRunning {
		t.Fatalf("status after start = %s", detail.Status)
	}
	if executor.count("down") < 1 || executor.count("up") < 2 {
		t.Fatalf("unexpected compose calls: %+v", executor.calls)
	}

	if invalid := env.request(t, http.MethodPost, "/api/v1/instances/"+instance.ID+"/actions", map[string]any{"action": "explode"}, cookie, csrf); invalid.status != http.StatusBadRequest {
		t.Fatalf("invalid action status = %d", invalid.status)
	}
	if missing := env.request(t, http.MethodGet, "/api/v1/instances/inst_missing", nil, cookie, ""); missing.status != http.StatusNotFound {
		t.Fatalf("missing instance status = %d", missing.status)
	}
}
