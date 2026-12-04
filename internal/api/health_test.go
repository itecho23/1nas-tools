package api

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func TestHealthAndReadinessProbe(t *testing.T) {
	env := newTestEnv(t, nil)

	health := env.request(t, http.MethodGet, "/healthz", nil, nil, "")
	if health.status != http.StatusOK {
		t.Fatalf("healthz status = %d", health.status)
	}
	healthPayload := decode[healthResponse](t, health)
	if healthPayload.Status != "ok" || healthPayload.Database != "ok" || healthPayload.Version == "" {
		t.Fatalf("healthz payload = %+v", healthPayload)
	}

	ready := env.request(t, http.MethodGet, "/readyz", nil, nil, "")
	if ready.status != http.StatusOK {
		t.Fatalf("readyz status = %d, body = %s", ready.status, ready.body)
	}
	readyPayload := decode[readinessResponse](t, ready)
	if readyPayload.Status != "ok" {
		t.Fatalf("readyz status field = %q", readyPayload.Status)
	}
	for _, name := range []string{"database", "dataDir"} {
		check, ok := readyPayload.Checks[name]
		if !ok || check.Status != "ok" {
			t.Fatalf("readyz check %q = %+v", name, readyPayload.Checks)
		}
	}
}

// waitForAutoUpdateEvaluation waits until the background auto-update scheduler
// has completed its startup evaluation. That evaluation reads the
// configuration, so tests that mutate env.cfg must wait for it first.
func waitForAutoUpdateEvaluation(t *testing.T, env *testEnv) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if env.server.panelUpd.Status(context.Background()).AutoUpdate != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("自动更新调度器没有在启动时完成评估")
}

func TestReadinessFailsWhenDataDirUnavailable(t *testing.T) {
	env := newTestEnv(t, nil)
	waitForAutoUpdateEvaluation(t, env)
	original := env.cfg.DataDir
	env.cfg.DataDir = filepath.Join(t.TempDir(), "does-not-exist")
	defer func() { env.cfg.DataDir = original }()

	ready := env.request(t, http.MethodGet, "/readyz", nil, nil, "")
	if ready.status != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, body = %s", ready.status, ready.body)
	}
	payload := decode[readinessResponse](t, ready)
	if payload.Status != "unavailable" {
		t.Fatalf("readyz status field = %q", payload.Status)
	}
	if payload.Checks["dataDir"].Status != "fail" || payload.Checks["dataDir"].Error == "" {
		t.Fatalf("dataDir check = %+v", payload.Checks["dataDir"])
	}
	if payload.Checks["database"].Status != "ok" {
		t.Fatalf("database check = %+v", payload.Checks["database"])
	}
}

func TestReadinessFailsWhenDatabaseClosed(t *testing.T) {
	env := newTestEnv(t, nil)
	if err := env.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	// Liveness must stay 200 even when a dependency is down.
	health := env.request(t, http.MethodGet, "/healthz", nil, nil, "")
	if health.status != http.StatusOK {
		t.Fatalf("healthz status = %d", health.status)
	}
	healthPayload := decode[healthResponse](t, health)
	if healthPayload.Status != "degraded" || healthPayload.Database != "error" {
		t.Fatalf("healthz payload = %+v", healthPayload)
	}

	ready := env.request(t, http.MethodGet, "/readyz", nil, nil, "")
	if ready.status != http.StatusServiceUnavailable {
		t.Fatalf("readyz status = %d, body = %s", ready.status, ready.body)
	}
	payload := decode[readinessResponse](t, ready)
	if payload.Status != "unavailable" {
		t.Fatalf("readyz status field = %q", payload.Status)
	}
	if payload.Checks["database"].Status != "fail" || payload.Checks["database"].Error == "" {
		t.Fatalf("database check = %+v", payload.Checks["database"])
	}
	if payload.Checks["dataDir"].Status != "ok" {
		t.Fatalf("dataDir check = %+v", payload.Checks["dataDir"])
	}
}
