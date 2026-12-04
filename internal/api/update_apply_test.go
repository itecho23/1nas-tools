package api

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/selfupdate"
	"github.com/itecho23/1nas-tools/internal/updates"
)

// newUpdateTestEnv builds a native-install test panel whose latest check
// reports 0.9.0. Tests inject the Update_Helper launcher through mutate.
func newUpdateTestEnv(t *testing.T, version string, mutate func(*Options)) (*testEnv, string) {
	t.Helper()
	key, _ := signing.GenerateKey("test-key")
	ring := signing.Keyring{"test-key": key.Key.Public().(ed25519.PublicKey)}
	source := signedPublication(t, key, upgradedCatalog(t, "5.0.2", "linuxserver/qbittorrent:5.0.2"), "0.9.0")
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.TrustedKeys = ring
		options.Version = version
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
		options.SystemdRun = func() bool { return true }
		options.InvocationID = func() string { return "test-invocation" }
		if mutate != nil {
			mutate(options)
		}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	return env, source
}

// checkPanelUpdate points the update sources at source and runs a check so
// PanelStatus.latest is populated.
func checkPanelUpdate(t *testing.T, env *testEnv, source string) (*http.Cookie, string) {
	t.Helper()
	cookie, csrf := env.login(t)
	patch := map[string]any{"updates": map[string]any{"mirrors": []string{strings.TrimSuffix(source, "/")}}}
	if result := env.request(t, http.MethodPatch, "/api/v1/settings", patch, cookie, csrf); result.status != http.StatusOK {
		t.Fatalf("settings patch = %d, body = %s", result.status, result.body)
	}
	if result := env.request(t, http.MethodPost, "/api/v1/system/update/check", nil, cookie, csrf); result.status != http.StatusOK {
		t.Fatalf("update check = %d, body = %s", result.status, result.body)
	}
	return cookie, csrf
}

type applyPayload struct {
	UpdateID string                 `json:"updateId"`
	State    selfupdate.UpdateState `json:"state"`
}

func TestSystemUpdateApplyStartsNativeHelper(t *testing.T) {
	var launched selfupdate.NativeLaunchOptions
	env, source := newUpdateTestEnv(t, "0.2.0", func(options *Options) {
		// A native install may bind a specific LAN address (install.sh --bind /
		// PANEL_BIND_ADDR); the helper must poll that address, not loopback.
		options.Config.Server.Host = "192.168.1.10"
		options.LaunchNative = func(_ context.Context, opts selfupdate.NativeLaunchOptions) error {
			launched = opts
			return nil
		}
	})
	cookie, csrf := checkPanelUpdate(t, env, source)

	result := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "0.9.0"}, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("apply = %d, body = %s", result.status, result.body)
	}
	payload := decode[applyPayload](t, result)
	if payload.UpdateID == "" || payload.State.ID != payload.UpdateID {
		t.Fatalf("apply payload = %+v", payload)
	}
	if payload.State.Phase != selfupdate.PhaseStarting || payload.State.Trigger != selfupdate.TriggerManual || payload.State.To != "0.9.0" {
		t.Fatalf("apply state = %+v", payload.State)
	}
	if payload.State.Asset == nil || payload.State.Checksums == nil {
		t.Fatalf("apply state missing manifest data: %+v", payload.State)
	}
	if launched.Target != "0.9.0" || launched.StatePath != env.server.selfStore.CurrentPath() {
		t.Fatalf("launch options = %+v", launched)
	}
	if want := "http://192.168.1.10:" + strconv.Itoa(env.cfg.Server.Port) + "/healthz"; launched.HealthURL != want {
		t.Fatalf("health url = %q, want %q", launched.HealthURL, want)
	}

	status := decode[updates.PanelStatus](t, env.request(t, http.MethodGet, "/api/v1/system/update", nil, cookie, ""))
	if status.Current == nil || status.Current.ID != payload.UpdateID || status.Current.Phase != selfupdate.PhaseStarting {
		t.Fatalf("status.current = %+v", status.Current)
	}
	if status.CanApply || status.ApplyBlockedReason != updates.ApplyBlockedInProgress {
		t.Fatalf("status canApply = %v, reason = %q", status.CanApply, status.ApplyBlockedReason)
	}
}

func TestHealthURLFollowsBindAddress(t *testing.T) {
	env := newTestEnv(t, nil)
	env.cfg.Server.Port = 9080
	cases := []struct{ host, want string }{
		{"", "http://127.0.0.1:9080/healthz"},
		{"0.0.0.0", "http://127.0.0.1:9080/healthz"},
		{"::", "http://[::1]:9080/healthz"},
		{"[::]", "http://[::1]:9080/healthz"},
		{"192.168.1.10", "http://192.168.1.10:9080/healthz"},
		{"fd00::5", "http://[fd00::5]:9080/healthz"},
		{"[fd00::5]", "http://[fd00::5]:9080/healthz"},
		{"panel.lan", "http://panel.lan:9080/healthz"},
	}
	for _, tc := range cases {
		env.cfg.Server.Host = tc.host
		if got := env.server.healthURL(); got != tc.want {
			t.Errorf("host %q: healthURL = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestSystemUpdateApplyRejectsVersionMismatch(t *testing.T) {
	env, source := newUpdateTestEnv(t, "0.2.0", nil)
	cookie, csrf := checkPanelUpdate(t, env, source)

	result := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "9.9.9"}, cookie, csrf)
	if result.status != http.StatusConflict {
		t.Fatalf("apply = %d, body = %s", result.status, result.body)
	}
	body := decodeError(t, result)
	if body.Code != CodeUpdateVersionMismatch || body.Details["latest"] != "0.9.0" {
		t.Fatalf("error = %+v", body)
	}

	// A missing or malformed version is a 400.
	missing := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{}, cookie, csrf)
	if missing.status != http.StatusBadRequest || decodeError(t, missing).Code != CodeInvalidRequest {
		t.Fatalf("missing version = %d %s", missing.status, missing.body)
	}
	invalid := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "latest"}, cookie, csrf)
	if invalid.status != http.StatusBadRequest || decodeError(t, invalid).Code != CodeInvalidRequest {
		t.Fatalf("invalid version = %d %s", invalid.status, invalid.body)
	}
}

func TestSystemUpdateApplyRejectsWhenCanApplyFalse(t *testing.T) {
	// A pre-release build is a development build, so "立即更新" is disabled
	// even though a newer release is available. canApply is re-checked after
	// the version matched the latest check.
	env, source := newUpdateTestEnv(t, "0.1.0-dev", nil)
	cookie, csrf := checkPanelUpdate(t, env, source)

	result := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "0.9.0"}, cookie, csrf)
	if result.status != http.StatusConflict {
		t.Fatalf("apply = %d, body = %s", result.status, result.body)
	}
	body := decodeError(t, result)
	if body.Code != CodeUpdateUnavailable || body.Details["reason"] != "开发构建不支持立即更新" {
		t.Fatalf("error = %+v", body)
	}
}

func TestSystemUpdateApplyRecordsLaunchFailure(t *testing.T) {
	env, source := newUpdateTestEnv(t, "0.2.0", func(options *Options) {
		options.LaunchNative = func(context.Context, selfupdate.NativeLaunchOptions) error {
			return errors.New("systemd-run 不可用")
		}
	})
	cookie, csrf := checkPanelUpdate(t, env, source)

	result := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "0.9.0"}, cookie, csrf)
	if result.status != http.StatusInternalServerError {
		t.Fatalf("apply = %d, body = %s", result.status, result.body)
	}
	body := decodeError(t, result)
	if body.Code != CodeUpdateStart || !strings.Contains(body.Details["error"].(string), "systemd-run") {
		t.Fatalf("error = %+v", body)
	}

	page, err := env.server.selfStore.History(selfupdate.DefaultHistoryLimit, 0)
	if err != nil || len(page.Records) != 1 {
		t.Fatalf("history = %+v, %v", page, err)
	}
	record := page.Records[0]
	if record.Result != selfupdate.PhaseFailed || !strings.Contains(record.Error, "systemd-run") || record.Trigger != selfupdate.TriggerManual {
		t.Fatalf("record = %+v", record)
	}
	if current, err := env.server.selfStore.Current(); err != nil || current != nil {
		t.Fatalf("current.json should be removed, got %+v, %v", current, err)
	}
}

func TestSystemUpdateHistoryPaginationAndSeen(t *testing.T) {
	env, _ := newUpdateTestEnv(t, "0.2.0", nil)
	cookie, csrf := env.login(t)

	base := time.Now().UTC().Add(-time.Hour)
	for i, id := range []string{"r1", "r2", "r3"} {
		started := base.Add(time.Duration(i) * time.Minute)
		finished := started.Add(30 * time.Second)
		record := selfupdate.UpdateRecord{
			ID: id, Mode: "native", Trigger: selfupdate.TriggerAuto, From: "0.1.0", To: "0.2.0",
			Result: selfupdate.PhaseSucceeded, StartedAt: started, FinishedAt: finished,
		}
		if err := env.server.selfStore.AppendHistory(record); err != nil {
			t.Fatalf("append history: %v", err)
		}
	}

	page := decode[updateHistoryResponse](t, env.request(t, http.MethodGet, "/api/v1/system/update/history?limit=2", nil, cookie, ""))
	if len(page.Records) != 2 || page.Records[0].ID != "r3" || page.Records[1].ID != "r2" {
		t.Fatalf("limit=2 records = %+v", page.Records)
	}
	all := decode[updateHistoryResponse](t, env.request(t, http.MethodGet, "/api/v1/system/update/history", nil, cookie, ""))
	if len(all.Records) != 3 {
		t.Fatalf("default records = %+v", all.Records)
	}
	for _, query := range []string{"limit=0", "limit=51", "limit=x"} {
		result := env.request(t, http.MethodGet, "/api/v1/system/update/history?"+query, nil, cookie, "")
		if result.status != http.StatusBadRequest || decodeError(t, result).Code != CodeInvalidRequest {
			t.Fatalf("%s = %d %s", query, result.status, result.body)
		}
	}
	if result := env.request(t, http.MethodGet, "/api/v1/system/update/history", nil, nil, ""); result.status != http.StatusUnauthorized {
		t.Fatalf("history without login = %d", result.status)
	}

	seen := env.request(t, http.MethodPost, "/api/v1/system/update/history/seen", map[string]any{"ids": []string{"r2"}}, cookie, csrf)
	if seen.status != http.StatusNoContent || len(seen.body) != 0 {
		t.Fatalf("seen = %d %s", seen.status, seen.body)
	}
	stored, err := env.server.selfStore.History(selfupdate.DefaultHistoryLimit, 0)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	for _, record := range stored.Records {
		if record.ID == "r2" {
			if record.SeenAt == nil {
				t.Fatalf("r2 not marked seen: %+v", record)
			}
		} else if record.SeenAt != nil {
			t.Fatalf("%s unexpectedly marked seen", record.ID)
		}
	}
	if bad := env.request(t, http.MethodPost, "/api/v1/system/update/history/seen", map[string]any{"ids": []string{}}, cookie, csrf); bad.status != http.StatusBadRequest {
		t.Fatalf("empty ids = %d", bad.status)
	}
	if noCSRF := env.request(t, http.MethodPost, "/api/v1/system/update/history/seen", map[string]any{"ids": []string{"r1"}}, cookie, ""); noCSRF.status != http.StatusForbidden {
		t.Fatalf("seen without csrf = %d", noCSRF.status)
	}
}

// TestSystemUpdateGetArchivesTerminalStateOnce reproduces the real ordering:
// the helper writes its terminal phase after the panel restarted, so startup
// Reconcile never sees it. GET /system/update must archive it (once) while still
// returning it as `current` so the UI can show the result card.
func TestSystemUpdateGetArchivesTerminalStateOnce(t *testing.T) {
	env, _ := newUpdateTestEnv(t, "0.2.0", nil)
	cookie, _ := env.login(t)

	finished := time.Now().UTC()
	state := selfupdate.UpdateState{
		ID: "get-terminal", Mode: "native", Trigger: selfupdate.TriggerAuto, From: "0.1.0", To: "0.2.0",
		Phase: selfupdate.PhaseSucceeded, StartedAt: finished.Add(-time.Minute), HeartbeatAt: finished, FinishedAt: &finished,
	}
	if err := env.server.selfStore.WriteCurrent(state); err != nil {
		t.Fatalf("write current: %v", err)
	}

	first := decode[updates.PanelStatus](t, env.request(t, http.MethodGet, "/api/v1/system/update", nil, cookie, ""))
	if first.Current == nil || first.Current.ID != "get-terminal" || first.Current.Phase != selfupdate.PhaseSucceeded {
		t.Fatalf("first GET current = %+v", first.Current)
	}
	page, err := env.server.selfStore.History(selfupdate.DefaultHistoryLimit, 0)
	if err != nil || page.Total != 1 || page.Records[0].ID != "get-terminal" {
		t.Fatalf("history after GET = %+v, %v", page, err)
	}

	second := decode[updates.PanelStatus](t, env.request(t, http.MethodGet, "/api/v1/system/update", nil, cookie, ""))
	if second.Current != nil {
		t.Fatalf("second GET current = %+v, want nil", second.Current)
	}
	if page, err = env.server.selfStore.History(selfupdate.DefaultHistoryLimit, 0); err != nil || page.Total != 1 {
		t.Fatalf("history after second GET = %+v, %v", page, err)
	}
	var count int
	if err := env.store.DB().QueryRow("SELECT COUNT(*) FROM audit_events WHERE action = 'system.update'").Scan(&count); err != nil {
		t.Fatalf("query audit: %v", err)
	}
	if count != 1 {
		t.Fatalf("system.update audit rows = %d, want 1", count)
	}
}

// TestSystemUpdateApplyArchivesTerminalStateBeforeOverwrite ensures a finished
// current.json is archived before applyUpdate overwrites it.
func TestSystemUpdateApplyArchivesTerminalStateBeforeOverwrite(t *testing.T) {
	env, source := newUpdateTestEnv(t, "0.2.0", func(options *Options) {
		options.LaunchNative = func(context.Context, selfupdate.NativeLaunchOptions) error { return nil }
	})
	finished := time.Now().UTC()
	if err := env.server.selfStore.WriteCurrent(selfupdate.UpdateState{
		ID: "old-terminal", Mode: "native", Trigger: selfupdate.TriggerManual, From: "0.1.0", To: "0.2.0",
		Phase: selfupdate.PhaseFailed, Error: "旧的失败", StartedAt: finished.Add(-time.Minute), HeartbeatAt: finished, FinishedAt: &finished,
	}); err != nil {
		t.Fatalf("write current: %v", err)
	}
	cookie, csrf := checkPanelUpdate(t, env, source)

	result := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "0.9.0"}, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("apply = %d, body = %s", result.status, result.body)
	}
	page, err := env.server.selfStore.History(selfupdate.DefaultHistoryLimit, 0)
	if err != nil || page.Total != 1 || page.Records[0].ID != "old-terminal" {
		t.Fatalf("history = %+v, %v", page, err)
	}
	current, err := env.server.selfStore.Current()
	if err != nil || current == nil || current.Phase != selfupdate.PhaseStarting || current.ID == "old-terminal" {
		t.Fatalf("current after apply = %+v, %v", current, err)
	}
}

func TestStartupReconcileAuditsFinishedUpdate(t *testing.T) {
	finished := time.Now().UTC()
	env := newTestEnvWith(t, nil, func(options *Options) {
		store := selfupdate.New(options.Config.DataDir)
		state := selfupdate.UpdateState{
			ID: "done1", Mode: "native", Trigger: selfupdate.TriggerAuto, From: "0.1.0", To: "0.2.0",
			Phase: selfupdate.PhaseSucceeded, StartedAt: finished.Add(-time.Minute), HeartbeatAt: finished, FinishedAt: &finished,
		}
		if err := store.WriteCurrent(state); err != nil {
			t.Fatalf("write current: %v", err)
		}
		options.SelfUpdateStore = store
	})

	page, err := env.server.selfStore.History(selfupdate.DefaultHistoryLimit, 0)
	if err != nil || len(page.Records) != 1 || page.Records[0].ID != "done1" {
		t.Fatalf("history after reconcile = %+v, %v", page, err)
	}
	if current, err := env.server.selfStore.Current(); err != nil || current != nil {
		t.Fatalf("current.json should be removed, got %+v, %v", current, err)
	}
	var count int
	if err := env.store.DB().QueryRow("SELECT COUNT(*) FROM audit_events WHERE action = 'system.update' AND result = 'success'").Scan(&count); err != nil {
		t.Fatalf("query audit: %v", err)
	}
	if count != 1 {
		t.Fatalf("system.update audit rows = %d", count)
	}
}

// blockingLauncher blocks the winning apply until the test releases it, so
// every concurrent request observes the update in progress.
type blockingLauncher struct {
	mu      sync.Mutex
	started chan struct{}
	gate    chan struct{}
	once    *sync.Once
	err     error
}

func (b *blockingLauncher) set(started, gate chan struct{}) {
	b.mu.Lock()
	b.started, b.gate, b.once = started, gate, &sync.Once{}
	b.mu.Unlock()
}

func (b *blockingLauncher) launch(context.Context, selfupdate.NativeLaunchOptions) error {
	b.mu.Lock()
	started, gate, once, err := b.started, b.gate, b.once, b.err
	b.mu.Unlock()
	if started != nil && once != nil {
		once.Do(func() { close(started) })
	}
	if gate != nil {
		<-gate
	}
	return err
}

// Feature: docker-and-native-linux-install, Property 12: 同一时刻只有一次更新
//
// For any n >= 1 concurrent apply requests, exactly one returns 202 and the
// others return 409 E_UPDATE_IN_PROGRESS carrying the same updateId.
func TestProperty12SingleUpdateAtATime(t *testing.T) {
	launcher := &blockingLauncher{}
	env, source := newUpdateTestEnv(t, "0.2.0", func(options *Options) {
		options.LaunchNative = launcher.launch
	})
	cookie, csrf := checkPanelUpdate(t, env, source)
	server := httptest.NewServer(env.handler)
	t.Cleanup(server.Close)
	client := server.Client()

	type outcome struct {
		status   int
		updateID string
		code     string
		stateID  string
	}
	check := func(raw uint8) bool {
		n := int(raw%16) + 1
		started := make(chan struct{})
		gate := make(chan struct{})
		launcher.set(started, gate)

		results := make(chan outcome, n)
		for i := 0; i < n; i++ {
			go func() {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/system/update/apply", strings.NewReader(`{"version":"0.9.0"}`))
				if err != nil {
					results <- outcome{}
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-CSRF-Token", csrf)
				req.AddCookie(cookie)
				resp, err := client.Do(req)
				if err != nil {
					results <- outcome{}
					return
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				var parsed struct {
					UpdateID string `json:"updateId"`
					Error    struct {
						Code    string `json:"code"`
						Details struct {
							State struct {
								ID string `json:"id"`
							} `json:"state"`
						} `json:"details"`
					} `json:"error"`
				}
				_ = json.Unmarshal(body, &parsed)
				results <- outcome{status: resp.StatusCode, updateID: parsed.UpdateID, code: parsed.Error.Code, stateID: parsed.Error.Details.State.ID}
			}()
		}

		select {
		case <-started:
		case <-time.After(10 * time.Second):
			return false
		}
		close(gate)

		accepted, conflict := 0, 0
		winner := ""
		conflictIDs := make([]string, 0, n)
		ok := true
		for i := 0; i < n; i++ {
			out := <-results
			switch out.status {
			case http.StatusAccepted:
				accepted++
				winner = out.updateID
			case http.StatusConflict:
				conflict++
				if out.code != CodeUpdateInProgress {
					ok = false
				}
				conflictIDs = append(conflictIDs, out.stateID)
			default:
				ok = false
			}
		}
		if winner == "" || accepted != 1 || conflict != n-1 {
			ok = false
		}
		for _, id := range conflictIDs {
			if id != winner {
				ok = false
			}
		}
		// Reset for the next iteration; the winner's lock is already released.
		if err := env.server.selfStore.DeleteCurrent(); err != nil {
			ok = false
		}
		return ok
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatalf("Property 12 failed: %v", err)
	}
}
