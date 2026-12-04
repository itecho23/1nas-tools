package selfupdate

import (
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/settings"
	"github.com/itecho23/1nas-tools/internal/updates"
)

// TestHelperTerminalStateAfterStartupReconcileRecordedOnce reproduces the real
// ordering bug: the panel restarts while the helper is still in phase "health"
// (startup Reconcile leaves the recent non-terminal state alone), then the
// helper writes a terminal phase. The helper must append the history record
// itself, otherwise the panel never archives it (Reconcile only sees it on the
// next apply, which overwrites current.json).
func TestHelperTerminalStateAfterStartupReconcileRecordedOnce(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store := NewAt(t.TempDir(), WithClock(func() time.Time { return now }))
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	state := UpdateState{
		ID:          "auto-failure-1",
		Mode:        "native",
		Trigger:     TriggerAuto,
		From:        "1.0.0",
		To:          "1.0.1",
		Phase:       PhaseHealth,
		StartedAt:   now.Add(-2 * time.Minute),
		HeartbeatAt: now.Add(-time.Minute),
	}
	if err := store.WriteCurrent(state); err != nil {
		t.Fatal(err)
	}

	// Panel restarts while the helper is still checking health: Reconcile must
	// leave the recent non-terminal state alone.
	if result, err := store.Reconcile(); err != nil || result.Recovered != nil || result.Interrupted != nil {
		t.Fatalf("reconcile during health = %+v, %v", result, err)
	}

	helper := &nativeHelper{
		opts:  NativeOptions{Now: func() time.Time { return now }},
		store: store,
		state: state,
	}
	helper.setState(PhaseRolledBack, "健康检查 60 秒内未通过", true)

	page, err := store.History(MaxHistory, 0)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("history total after helper terminal write = %d, want 1", page.Total)
	}
	record := page.Records[0]
	if record.ID != state.ID || record.Result != PhaseRolledBack || record.Error == "" || record.Trigger != TriggerAuto {
		t.Fatalf("record = %+v", record)
	}

	// A later panel restart reconciles the same terminal current.json; the
	// duplicate ID must be dropped.
	if result, err := store.Reconcile(); err != nil || result.Recovered == nil {
		t.Fatalf("reconcile after helper write = %+v, %v", result, err)
	}
	if page, err = store.History(MaxHistory, 0); err != nil || page.Total != 1 {
		t.Fatalf("history total after reconcile = %d (%v), want 1", page.Total, err)
	}

	// The auto-update pause rule must now see the failure and expose its reason.
	decision := Decide(AutoInput{
		Now:          time.Date(2026, 12, 1, 3, 30, 0, 0, time.Local),
		Settings:     settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"},
		CheckEnabled: true,
		Current:      "1.0.0",
		Latest:       &updates.Release{Version: "1.0.1"},
		CanApply:     true,
		History:      page.Records,
	})
	if decision.Action != ActionSkip || decision.Reason != ReasonPausedAfterFailure {
		t.Fatalf("decision = %+v, want skip/%s", decision, ReasonPausedAfterFailure)
	}
	if decision.FailedError != record.Error {
		t.Fatalf("failed error = %q, want %q", decision.FailedError, record.Error)
	}
}

// TestDockerHelperFinishAppendsHistory covers the docker helper path, which
// records the terminal phase through dockerStateWriter.finish.
func TestDockerHelperFinishAppendsHistory(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store := NewAt(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	writer := newDockerStateWriter(store, UpdateState{
		ID:        "docker-auto-1",
		Mode:      "docker",
		Trigger:   TriggerAuto,
		From:      "0.1.0",
		To:        "0.2.0",
		Phase:     PhaseHealth,
		StartedAt: now.Add(-time.Minute),
	}, func() time.Time { return now })

	if err := writer.finish(PhaseSucceeded, "", ""); err != nil {
		t.Fatalf("finish: %v", err)
	}
	page, err := store.History(MaxHistory, 0)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if page.Total != 1 || page.Records[0].ID != "docker-auto-1" || page.Records[0].Result != PhaseSucceeded {
		t.Fatalf("history = %+v", page)
	}
	if current, err := store.Current(); err != nil || current == nil || !current.Terminal() {
		t.Fatalf("current after finish = %+v, %v", current, err)
	}
}
