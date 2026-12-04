package selfupdate

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTryLockExcludesSecondStore(t *testing.T) {
	dir := t.TempDir()
	first, second := NewAt(dir), NewAt(dir)
	if err := first.TryLock(); err != nil {
		t.Fatalf("first TryLock: %v", err)
	}
	if err := second.TryLock(); !errors.Is(err, ErrLocked) {
		t.Fatalf("second TryLock = %v, want ErrLocked", err)
	}
	if err := first.Unlock(); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if err := second.TryLock(); err != nil {
		t.Fatalf("second TryLock after unlock: %v", err)
	}
	if err := second.Unlock(); err != nil {
		t.Fatalf("second Unlock: %v", err)
	}
}

func TestCurrentRoundTripAndLogLimit(t *testing.T) {
	store := NewAt(t.TempDir())
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	state := UpdateState{
		ID:          "abc",
		Mode:        "native",
		Trigger:     "manual",
		From:        "0.1.0",
		To:          "0.2.0",
		Phase:       PhaseDownloading,
		StartedAt:   now,
		HeartbeatAt: now,
		Log:         strings.Repeat("x", MaxLogBytes+128),
	}
	if err := store.WriteCurrent(state); err != nil {
		t.Fatalf("WriteCurrent: %v", err)
	}
	got, err := store.Current()
	if err != nil {
		t.Fatalf("Current: %v", err)
	}
	if got == nil || got.ID != "abc" || got.Phase != PhaseDownloading {
		t.Fatalf("Current = %+v", got)
	}
	if len(got.Log) != MaxLogBytes {
		t.Fatalf("log length = %d, want %d", len(got.Log), MaxLogBytes)
	}
	if err := store.DeleteCurrent(); err != nil {
		t.Fatalf("DeleteCurrent: %v", err)
	}
	if got, err := store.Current(); err != nil || got != nil {
		t.Fatalf("Current after delete = %+v, %v", got, err)
	}
}

func TestReconcileRecordsTerminalState(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store := NewAt(t.TempDir(), WithClock(func() time.Time { return now }))
	finished := now.Add(-time.Minute)
	if err := store.WriteCurrent(UpdateState{
		ID: "done", Mode: "native", Trigger: "manual", From: "0.1.0", To: "0.2.0",
		Phase: PhaseSucceeded, StartedAt: now.Add(-5 * time.Minute), HeartbeatAt: finished, FinishedAt: &finished,
	}); err != nil {
		t.Fatal(err)
	}
	result, err := store.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if result.Recovered == nil || result.Recovered.Result != PhaseSucceeded || result.Interrupted != nil {
		t.Fatalf("result = %+v", result)
	}
	if state, _ := store.Current(); state != nil {
		t.Fatalf("current.json still present: %+v", state)
	}
	page, err := store.History(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Records[0].ID != "done" || page.Records[0].Result != PhaseSucceeded {
		t.Fatalf("history = %+v", page)
	}
}

func TestReconcileMarksStaleUpdateFailed(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store := NewAt(t.TempDir(), WithClock(func() time.Time { return now }))
	if err := store.WriteCurrent(UpdateState{
		ID: "stale", Mode: "docker", Trigger: "auto", From: "0.1.0", To: "0.2.0",
		Phase: PhaseInstalling, StartedAt: now.Add(-20 * time.Minute), HeartbeatAt: now.Add(-11 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	result, err := store.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if result.Interrupted == nil || result.Interrupted.Result != PhaseFailed || result.Interrupted.Error != ReasonInterrupted {
		t.Fatalf("result = %+v", result)
	}
	if state, _ := store.Current(); state != nil {
		t.Fatalf("current.json still present: %+v", state)
	}
	page, _ := store.History(0, 0)
	if page.Total != 1 || page.Records[0].Result != PhaseFailed {
		t.Fatalf("history = %+v", page)
	}
}

func TestReconcileLeavesRecentUpdateAlone(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store := NewAt(t.TempDir(), WithClock(func() time.Time { return now }))
	if err := store.WriteCurrent(UpdateState{
		ID: "running", Phase: PhaseHealth, HeartbeatAt: now.Add(-time.Minute),
		StartedAt: now.Add(-2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	result, err := store.Reconcile()
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if result.Recovered != nil || result.Interrupted != nil {
		t.Fatalf("result = %+v", result)
	}
	if state, _ := store.Current(); state == nil || state.ID != "running" {
		t.Fatalf("current.json = %+v", state)
	}
}

func TestUpdateStateInProgress(t *testing.T) {
	now := time.Now()
	if !(UpdateState{Phase: PhaseHealth, HeartbeatAt: now.Add(-time.Minute)}).InProgress(now) {
		t.Fatal("recent non-terminal state must be in progress")
	}
	if (UpdateState{Phase: PhaseHealth, HeartbeatAt: now.Add(-3 * time.Minute)}).InProgress(now) {
		t.Fatal("stale heartbeat must not be in progress")
	}
	if (UpdateState{Phase: PhaseSucceeded, HeartbeatAt: now}).InProgress(now) {
		t.Fatal("terminal state must not be in progress")
	}
}

func TestHistoryPagingNewestFirst(t *testing.T) {
	store := NewAt(t.TempDir())
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		started := base.Add(time.Duration(i) * time.Minute)
		if err := store.AppendHistory(UpdateRecord{
			ID: string(rune('a' + i)), StartedAt: started, FinishedAt: started.Add(time.Second), Result: PhaseSucceeded,
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.History(2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 5 || len(page.Records) != 2 {
		t.Fatalf("page = %+v", page)
	}
	if page.Records[0].ID != "e" || page.Records[1].ID != "d" {
		t.Fatalf("newest first = %+v", page.Records)
	}
	second, err := store.History(2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Records) != 2 || second.Records[0].ID != "c" || second.Records[1].ID != "b" {
		t.Fatalf("offset page = %+v", second.Records)
	}
	all, err := store.History(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 5 || len(all.Records) != 5 {
		t.Fatalf("default page = %+v", all)
	}
}

func TestHistoryKeepsNewestFifty(t *testing.T) {
	store := NewAt(t.TempDir())
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < MaxHistory+5; i++ {
		started := base.Add(time.Duration(i) * time.Minute)
		if err := store.AppendHistory(UpdateRecord{
			ID: started.Format("150405") + "-" + string(rune('a'+i%26)), StartedAt: started,
			FinishedAt: started, Result: PhaseSucceeded,
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.History(MaxHistory, 0)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != MaxHistory {
		t.Fatalf("total = %d, want %d", page.Total, MaxHistory)
	}
	newest := base.Add(time.Duration(MaxHistory+4) * time.Minute)
	if !page.Records[0].StartedAt.Equal(newest) {
		t.Fatalf("newest = %v, want %v", page.Records[0].StartedAt, newest)
	}
}
