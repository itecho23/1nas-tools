package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/itecho23/1nas-tools/internal/auth"
	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/logging"
	"github.com/itecho23/1nas-tools/internal/store"
)

const testPassword = "correct horse battery"

type testEnv struct {
	handler http.Handler
	store   *store.Store
	cfg     *config.Config
	server  *Server
}

func newTestEnv(t *testing.T, mutate func(*config.Config)) *testEnv {
	t.Helper()
	return newTestEnvWith(t, mutate, nil)
}

func newTestEnvWith(t *testing.T, mutate func(*config.Config), mutateOptions func(*Options)) *testEnv {
	t.Helper()
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.HostRoot = t.TempDir()
	// Never probe the developer machine's Docker daemon from tests.
	cfg.DockerHost = "unix://" + filepath.Join(cfg.DataDir, "panel-test-docker.sock")
	cfg.Log.Level = "error"
	cfg.Log.Format = "text"
	if mutate != nil {
		mutate(cfg)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	authService := auth.New(st, auth.Options{
		SessionTTL:       cfg.Auth.SessionTTL.Value(),
		LoginMaxAttempts: cfg.Auth.LoginMaxAttempts,
		LoginWindow:      cfg.Auth.LoginWindow.Value(),
	})
	// The catalog is the read-only built-in app store. Custom Docker apps are
	// deployed as instances, never stored in the catalog.
	catalogStore, err := catalog.LoadDir(filepath.Join("..", "..", "catalog"))
	if err != nil {
		t.Fatalf("catalog.LoadDir: %v", err)
	}
	options := Options{
		DisableBackupScheduler: true,
		Config:                 cfg,
		Store:                  st,
		Auth:                   authService,
		Logger:                 logging.Discard(),
		Version:                "test",
		Catalog:                catalogStore,
	}
	if mutateOptions != nil {
		mutateOptions(&options)
	}
	server, err := New(options)
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	t.Cleanup(func() {
		server.Close()
		_ = st.Close()
	})
	return &testEnv{handler: server.Handler(), store: st, cfg: cfg, server: server}
}

type httpResult struct {
	status  int
	header  http.Header
	body    []byte
	cookies []*http.Cookie
}

func (e *testEnv) request(t *testing.T, method, path string, body any, cookie *http.Cookie, csrf string) *httpResult {
	t.Helper()
	return e.requestWithHeader(t, method, path, body, cookie, csrf, "", "")
}

func (e *testEnv) requestWithHeader(t *testing.T, method, path string, body any, cookie *http.Cookie, csrf, headerKey, headerValue string) *httpResult {
	t.Helper()
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(payload)
	}
	req := httptest.NewRequest(method, path, reader)
	req.RemoteAddr = "127.0.0.1:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if headerKey != "" {
		req.Header.Set(headerKey, headerValue)
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, req)
	result := &httpResult{status: recorder.Code, header: recorder.Header(), body: recorder.Body.Bytes()}
	result.cookies = recorder.Result().Cookies()
	return result
}

func (r *httpResult) cookie(name string) *http.Cookie {
	for _, cookie := range r.cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func decode[T any](t *testing.T, result *httpResult) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(result.body, &value); err != nil {
		t.Fatalf("decode body %q: %v", string(result.body), err)
	}
	return value
}

func decodeError(t *testing.T, result *httpResult) ErrorBody {
	t.Helper()
	envelope := decode[errorEnvelope](t, result)
	return envelope.Error
}

func (e *testEnv) doSetup(t *testing.T, password string) *httpResult {
	t.Helper()
	return e.request(t, http.MethodPost, "/api/v1/setup", map[string]any{
		"username": "admin",
		"password": password,
		"dataRoot": "/volume1/app-panel",
	}, nil, "")
}

func (e *testEnv) login(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	result := e.request(t, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "admin",
		"password": testPassword,
	}, nil, "")
	if result.status != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", result.status, result.body)
	}
	payload := decode[loginResponse](t, result)
	cookie := result.cookie(sessionCookieName)
	if cookie == nil {
		t.Fatal("login did not set session cookie")
	}
	if !cookie.HttpOnly {
		t.Fatal("session cookie must be HttpOnly")
	}
	if payload.CSRF == "" {
		t.Fatal("login did not return a CSRF token")
	}
	return cookie, payload.CSRF
}

func TestSetupStatusAndSetup(t *testing.T) {
	env := newTestEnv(t, nil)

	status := env.request(t, http.MethodGet, "/api/v1/setup/status", nil, nil, "")
	if status.status != http.StatusOK {
		t.Fatalf("setup status = %d", status.status)
	}
	payload := decode[setupStatusResponse](t, status)
	if payload.Initialized || !payload.SetupRequired {
		t.Fatalf("unexpected setup status: %+v", payload)
	}

	weak := env.doSetup(t, "short")
	if weak.status != http.StatusBadRequest {
		t.Fatalf("weak password status = %d", weak.status)
	}
	if body := decodeError(t, weak); body.Code != CodeWeakPassword {
		t.Fatalf("weak password code = %s", body.Code)
	}

	created := env.doSetup(t, testPassword)
	if created.status != http.StatusCreated {
		t.Fatalf("setup status = %d, body = %s", created.status, created.body)
	}
	createdPayload := decode[setupResponse](t, created)
	if !createdPayload.Initialized || createdPayload.User.Username != "admin" {
		t.Fatalf("setup response = %+v", createdPayload)
	}

	status = env.request(t, http.MethodGet, "/api/v1/setup/status", nil, nil, "")
	payload = decode[setupStatusResponse](t, status)
	if !payload.Initialized || payload.SetupRequired {
		t.Fatalf("setup status after init = %+v", payload)
	}
	if payload.DataRoot != "/volume1/app-panel" {
		t.Fatalf("data root = %q", payload.DataRoot)
	}

	again := env.doSetup(t, testPassword)
	if again.status != http.StatusConflict {
		t.Fatalf("second setup status = %d", again.status)
	}
	if body := decodeError(t, again); body.Code != CodeAlreadyInitialized {
		t.Fatalf("second setup code = %s", body.Code)
	}
}

func TestAuthenticationAndBusinessAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}

	unauthorized := env.request(t, http.MethodGet, "/api/v1/host", nil, nil, "")
	if unauthorized.status != http.StatusUnauthorized {
		t.Fatalf("unauthorized host status = %d", unauthorized.status)
	}
	if body := decodeError(t, unauthorized); body.Code != CodeUnauthorized {
		t.Fatalf("unauthorized code = %s", body.Code)
	}
	if me := env.request(t, http.MethodGet, "/api/v1/auth/me", nil, nil, ""); me.status != http.StatusUnauthorized {
		t.Fatalf("unauthorized me status = %d", me.status)
	}

	wrong := env.request(t, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "admin", "password": "wrong password",
	}, nil, "")
	if wrong.status != http.StatusUnauthorized {
		t.Fatalf("wrong login status = %d", wrong.status)
	}
	if body := decodeError(t, wrong); body.Code != CodeInvalidCredentials {
		t.Fatalf("wrong login code = %s", body.Code)
	}

	cookie, csrf := env.login(t)
	me := env.request(t, http.MethodGet, "/api/v1/auth/me", nil, cookie, "")
	if me.status != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", me.status, me.body)
	}
	mePayload := decode[loginResponse](t, me)
	if mePayload.User.Username != "admin" || mePayload.CSRF != csrf {
		t.Fatalf("me payload = %+v", mePayload)
	}

	hostResult := env.request(t, http.MethodGet, "/api/v1/host", nil, cookie, "")
	if hostResult.status != http.StatusOK {
		t.Fatalf("host status = %d, body = %s", hostResult.status, hostResult.body)
	}
	var capabilities map[string]any
	if err := json.Unmarshal(hostResult.body, &capabilities); err != nil {
		t.Fatalf("decode host: %v", err)
	}
	if _, ok := capabilities["platform"]; !ok {
		t.Fatalf("host payload missing platform: %s", hostResult.body)
	}
	warnings, ok := capabilities["warnings"].([]any)
	if !ok {
		t.Fatalf("host payload missing warnings: %s", hostResult.body)
	}
	if len(warnings) == 0 {
		t.Fatalf("expected docker warning in test environment: %s", hostResult.body)
	}

	doctorResult := env.request(t, http.MethodGet, "/api/v1/doctor/checks", nil, cookie, "")
	if doctorResult.status != http.StatusOK {
		t.Fatalf("doctor status = %d, body = %s", doctorResult.status, doctorResult.body)
	}
	var report map[string]any
	if err := json.Unmarshal(doctorResult.body, &report); err != nil {
		t.Fatalf("decode doctor: %v", err)
	}
	checks, ok := report["checks"].([]any)
	if !ok || len(checks) < 4 {
		t.Fatalf("doctor checks = %s", doctorResult.body)
	}

	health := env.request(t, http.MethodGet, "/healthz", nil, nil, "")
	if health.status != http.StatusOK {
		t.Fatalf("health status = %d", health.status)
	}
	healthPayload := decode[map[string]any](t, health)
	if healthPayload["status"] != "ok" {
		t.Fatalf("health payload = %+v", healthPayload)
	}
}

func TestCSRFProtection(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, csrf := env.login(t)

	missing := env.request(t, http.MethodPost, "/api/v1/auth/logout", nil, cookie, "")
	if missing.status != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d", missing.status)
	}
	if body := decodeError(t, missing); body.Code != CodeCSRFRequired {
		t.Fatalf("missing csrf code = %s", body.Code)
	}

	invalid := env.request(t, http.MethodPost, "/api/v1/auth/logout", nil, cookie, "bad-token")
	if invalid.status != http.StatusForbidden {
		t.Fatalf("invalid csrf status = %d", invalid.status)
	}
	if body := decodeError(t, invalid); body.Code != CodeCSRFInvalid {
		t.Fatalf("invalid csrf code = %s", body.Code)
	}

	valid := env.request(t, http.MethodPost, "/api/v1/auth/logout", nil, cookie, csrf)
	if valid.status != http.StatusNoContent {
		t.Fatalf("logout status = %d, body = %s", valid.status, valid.body)
	}
	if cleared := valid.cookie(sessionCookieName); cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("logout must clear cookie: %+v", cleared)
	}

	if me := env.request(t, http.MethodGet, "/api/v1/auth/me", nil, cookie, ""); me.status != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d", me.status)
	}
}

func TestLoginRateLimit(t *testing.T) {
	env := newTestEnv(t, func(cfg *config.Config) { cfg.Auth.LoginMaxAttempts = 2 })
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	for i := 0; i < 2; i++ {
		result := env.request(t, http.MethodPost, "/api/v1/auth/login", map[string]any{
			"username": "admin", "password": "wrong password",
		}, nil, "")
		if result.status != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i, result.status)
		}
	}
	blocked := env.request(t, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"username": "admin", "password": "wrong password",
	}, nil, "")
	if blocked.status != http.StatusTooManyRequests {
		t.Fatalf("blocked status = %d, body = %s", blocked.status, blocked.body)
	}
	if retry := blocked.header.Get("Retry-After"); retry == "" || retry == "0" {
		t.Fatalf("Retry-After = %q", retry)
	}
	if body := decodeError(t, blocked); body.Code != CodeRateLimited {
		t.Fatalf("blocked code = %s", body.Code)
	}
}

func TestSetupRejectsUnsafeDataRoot(t *testing.T) {
	env := newTestEnv(t, nil)
	cases := []string{"/etc/panel", "relative/path", "/proc/sys", "/"}
	for _, dataRoot := range cases {
		result := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{
			"username": "admin",
			"password": testPassword,
			"dataRoot": dataRoot,
		}, nil, "")
		if result.status != http.StatusBadRequest {
			t.Fatalf("dataRoot %q status = %d, body = %s", dataRoot, result.status, result.body)
		}
		if body := decodeError(t, result); body.Code != CodeInvalidDataRoot {
			t.Fatalf("dataRoot %q code = %s", dataRoot, body.Code)
		}
	}
	status := env.request(t, http.MethodGet, "/api/v1/setup/status", nil, nil, "")
	if payload := decode[setupStatusResponse](t, status); payload.Initialized {
		t.Fatal("failed setup must not initialize the panel")
	}

	fallback := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{
		"password": testPassword,
	}, nil, "")
	if fallback.status != http.StatusCreated {
		t.Fatalf("fallback setup status = %d, body = %s", fallback.status, fallback.body)
	}
	payload := decode[setupResponse](t, fallback)
	if !strings.HasPrefix(payload.DataRoot, env.cfg.DataDir) {
		t.Fatalf("fallback data root = %q", payload.DataRoot)
	}
}

func TestUnauthorizedEnvelope(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, path := range []string{"/api/v1/host", "/api/v1/doctor/checks", "/api/v1/auth/me", "/api/v1/tasks", "/api/v1/instances"} {
		result := env.request(t, http.MethodGet, path, nil, nil, "")
		if result.status != http.StatusUnauthorized {
			t.Fatalf("%s status = %d", path, result.status)
		}
		body := decodeError(t, result)
		if body.Code != CodeUnauthorized || body.Message == "" {
			t.Fatalf("%s body = %+v", path, body)
		}
	}
}

func TestSetupConcurrentRequestsCreateOneAdmin(t *testing.T) {
	env := newTestEnv(t, nil)
	const n = 6
	statuses := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			result := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{
				"username": fmt.Sprintf("admin%d", i),
				"password": testPassword,
			}, nil, "")
			statuses <- result.status
		}(i)
	}
	wg.Wait()
	close(statuses)
	created := 0
	for status := range statuses {
		switch status {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
		default:
			t.Fatalf("unexpected setup status %d", status)
		}
	}
	if created != 1 {
		t.Fatalf("created admins = %d, want 1", created)
	}
}

func TestSetupEnvironment(t *testing.T) {
	env := newTestEnv(t, nil)
	if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "volume1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "proc/1"), 0o755); err != nil {
		t.Fatal(err)
	}
	mounts := "/dev/md0 / ext4 rw 0 0\n/dev/md2 /volume1 btrfs rw 0 0\n"
	if err := os.WriteFile(filepath.Join(env.cfg.HostRoot, "proc/1/mounts"), []byte(mounts), 0o644); err != nil {
		t.Fatal(err)
	}

	result := env.request(t, http.MethodGet, "/api/v1/setup/environment", nil, nil, "")
	if result.status != http.StatusOK {
		t.Fatalf("environment status = %d, body = %s", result.status, result.body)
	}
	payload := decode[setupEnvironmentResponse](t, result)
	if payload.Docker.Available || payload.Docker.Error == "" {
		t.Fatalf("docker = %+v", payload.Docker)
	}
	if payload.Default.DataRoot != filepath.Join(env.cfg.DataDir, "appdata") || payload.Default.TotalBytes == 0 {
		t.Fatalf("default = %+v", payload.Default)
	}
	if len(payload.Volumes) != 2 || payload.Volumes[0].Path != "/volume1" {
		t.Fatalf("volumes = %+v", payload.Volumes)
	}
	first := payload.Volumes[0]
	if !first.Usable || first.SuggestedDataRoot != "/volume1/1nas" || first.SuggestedBackupDir != "/volume1/1nas/backups" {
		t.Fatalf("first volume = %+v", first)
	}
	// The data directory sits on the root filesystem, so the NAS pool wins.
	if payload.Default.Volume != "/" || payload.Recommended != "/volume1" {
		t.Fatalf("default volume = %q, recommended = %q", payload.Default.Volume, payload.Recommended)
	}

	if created := env.doSetup(t, testPassword); created.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", created.status, created.body)
	}
	after := env.request(t, http.MethodGet, "/api/v1/setup/environment", nil, nil, "")
	if after.status != http.StatusConflict {
		t.Fatalf("environment after setup = %d", after.status)
	}
}

func TestSetupBrowse(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, dir := range []string{"vol1/media", "vol1/Docker", "vol1/.hidden", "vol1/@eaDir", "proc/1", "etc"} {
		if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(env.cfg.HostRoot, "vol1/file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := env.request(t, http.MethodGet, "/api/v1/setup/browse?path=/vol1", nil, nil, "")
	if result.status != http.StatusOK {
		t.Fatalf("browse status = %d, body = %s", result.status, result.body)
	}
	payload := decode[setupBrowseResponse](t, result)
	if payload.Path != "/vol1" || payload.Parent != "/" || !payload.Writable {
		t.Fatalf("browse = %+v", payload)
	}
	if len(payload.Entries) != 2 || payload.Entries[0].Name != "Docker" || payload.Entries[1].Path != "/vol1/media" {
		t.Fatalf("entries = %+v", payload.Entries)
	}

	root := decode[setupBrowseResponse](t, env.request(t, http.MethodGet, "/api/v1/setup/browse", nil, nil, ""))
	for _, entry := range root.Entries {
		if entry.Name == "proc" || entry.Name == "etc" {
			t.Fatalf("system dir listed: %+v", root.Entries)
		}
	}
	for _, bad := range []string{"/proc", "relative", "/vol1/../etc", "/missing"} {
		if res := env.request(t, http.MethodGet, "/api/v1/setup/browse?path="+bad, nil, nil, ""); res.status == http.StatusOK {
			t.Fatalf("browse %q status = %d", bad, res.status)
		}
	}

	if created := env.doSetup(t, testPassword); created.status != http.StatusCreated {
		t.Fatalf("setup = %d", created.status)
	}
	if res := env.request(t, http.MethodGet, "/api/v1/setup/browse?path=/vol1", nil, nil, ""); res.status != http.StatusConflict {
		t.Fatalf("browse after setup = %d", res.status)
	}
}

func TestSetupPortChange(t *testing.T) {
	// No PortControl (tests, unknown runtime): changing the port is rejected.
	plain := newTestEnv(t, nil)
	rejected := plain.request(t, http.MethodPost, "/api/v1/setup", map[string]any{"password": testPassword, "port": 9443}, nil, "")
	if rejected.status != http.StatusBadRequest || decodeError(t, rejected).Code != CodePortUnavailable {
		t.Fatalf("port without control = %d %s", rejected.status, rejected.body)
	}

	var committed, released []int
	busy := 9999
	env := newTestEnvWith(t, nil, func(o *Options) {
		o.PortControl = &PortControl{Editable: true, Reserve: func(port int) (func(), func(), error) {
			if port == busy {
				return nil, nil, fmt.Errorf("address in use")
			}
			return func() { committed = append(committed, port) }, func() { released = append(released, port) }, nil
		}}
	})

	check := decode[portCheckResponse](t, env.request(t, http.MethodGet, "/api/v1/setup/port-check?port=9999", nil, nil, ""))
	if check.Available || check.Reason == "" {
		t.Fatalf("busy port check = %+v", check)
	}
	check = decode[portCheckResponse](t, env.request(t, http.MethodGet, "/api/v1/setup/port-check?port=9443", nil, nil, ""))
	if !check.Available || len(released) != 1 {
		t.Fatalf("free port check = %+v, released = %v", check, released)
	}
	environment := decode[setupEnvironmentResponse](t, env.request(t, http.MethodGet, "/api/v1/setup/environment", nil, nil, ""))
	if !environment.Port.Editable || environment.Port.Current != env.cfg.Server.Port {
		t.Fatalf("environment port = %+v", environment.Port)
	}

	if res := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{"password": testPassword, "port": busy}, nil, ""); res.status != http.StatusBadRequest {
		t.Fatalf("busy port setup = %d", res.status)
	}
	// Validation failures happen before the port is reserved.
	if res := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{"password": "short", "port": 9443}, nil, ""); res.status != http.StatusBadRequest || len(released) != 1 || len(committed) != 0 {
		t.Fatalf("weak password with port = %d, released = %v", res.status, released)
	}

	created := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{"password": testPassword, "port": 9443}, nil, "")
	if created.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", created.status, created.body)
	}
	payload := decode[setupResponse](t, created)
	if !payload.PortChanged || payload.Port != 9443 || len(committed) != 1 || env.cfg.Server.Port != 9443 {
		t.Fatalf("payload = %+v, committed = %v", payload, committed)
	}
	if value, ok, _ := env.store.GetSetting(context.Background(), "server_port"); !ok || value != "9443" {
		t.Fatalf("server_port setting = %q %v", value, ok)
	}
}
