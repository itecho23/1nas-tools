package selfupdate

import (
	"context"
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"testing/quick"
	"time"

	"github.com/itecho23/1nas-tools/internal/settings"
	"github.com/itecho23/1nas-tools/internal/updates"
	"github.com/itecho23/1nas-tools/internal/version"
)

// Feature: docker-and-native-linux-install, Property 14: 自动更新的版本选择

func autoBaseInput() AutoInput {
	return AutoInput{
		Now:          time.Date(2026, 3, 1, 3, 30, 0, 0, time.Local),
		Settings:     settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"},
		CheckEnabled: true,
		Current:      "0.1.0",
		Latest:       &updates.Release{Version: "0.1.1"},
		CanApply:     true,
	}
}

func TestDecideRuleOrder(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*AutoInput)
		action string
		reason string
	}{
		{name: "apply", mutate: func(*AutoInput) {}, action: ActionApply},
		{name: "disabled", mutate: func(in *AutoInput) { in.Settings.Enabled = false }, action: ActionSkip, reason: ReasonDisabled},
		{name: "check disabled", mutate: func(in *AutoInput) { in.CheckEnabled = false }, action: ActionSkip, reason: ReasonDisabled},
		{name: "outside window", mutate: func(in *AutoInput) {
			in.Now = time.Date(2026, 3, 1, 6, 0, 0, 0, time.Local)
		}, action: ActionSkip, reason: ReasonOutsideWindow},
		{name: "window end exclusive", mutate: func(in *AutoInput) {
			in.Now = time.Date(2026, 3, 1, 5, 0, 0, 0, time.Local)
		}, action: ActionSkip, reason: ReasonOutsideWindow},
		{name: "no latest", mutate: func(in *AutoInput) { in.Latest = nil }, action: ActionSkip, reason: ReasonNoUpdate},
		{name: "same version", mutate: func(in *AutoInput) { in.Latest.Version = "0.1.0" }, action: ActionSkip, reason: ReasonNoUpdate},
		{name: "older", mutate: func(in *AutoInput) { in.Latest.Version = "0.0.9" }, action: ActionSkip, reason: ReasonNoUpdate},
		{name: "invalid version", mutate: func(in *AutoInput) { in.Latest.Version = "not-a-version" }, action: ActionSkip, reason: ReasonNoUpdate},
		{name: "prerelease flag", mutate: func(in *AutoInput) { in.Latest.Prerelease = true }, action: ActionSkip, reason: ReasonPrerelease},
		{name: "prerelease suffix", mutate: func(in *AutoInput) { in.Latest.Version = "0.1.1-rc.1" }, action: ActionSkip, reason: ReasonPrerelease},
		{name: "major change", mutate: func(in *AutoInput) { in.Latest.Version = "1.0.0" }, action: ActionSkip, reason: ReasonMajorChange},
		{name: "minor change before 1.0", mutate: func(in *AutoInput) { in.Latest.Version = "0.2.0" }, action: ActionSkip, reason: ReasonMajorChange},
		{name: "patch change after 1.0", mutate: func(in *AutoInput) {
			in.Current, in.Latest.Version = "1.2.0", "1.2.1"
		}, action: ActionApply},
		{name: "paused after auto failure", mutate: func(in *AutoInput) {
			in.History = []UpdateRecord{{To: "0.1.1", Trigger: TriggerAuto, Result: PhaseRolledBack}}
		}, action: ActionSkip, reason: ReasonPausedAfterFailure},
		{name: "manual retry clears pause", mutate: func(in *AutoInput) {
			in.History = []UpdateRecord{
				{To: "0.1.1", Trigger: TriggerAuto, Result: PhaseFailed, StartedAt: time.Date(2026, 3, 1, 3, 0, 0, 0, time.Local)},
				{To: "0.1.1", Trigger: TriggerManual, Result: PhaseFailed, StartedAt: time.Date(2026, 3, 1, 3, 10, 0, 0, time.Local)},
			}
		}, action: ActionApply},
		{name: "manual before failure does not clear", mutate: func(in *AutoInput) {
			in.History = []UpdateRecord{
				{To: "0.1.1", Trigger: TriggerManual, Result: PhaseFailed, StartedAt: time.Date(2026, 3, 1, 2, 0, 0, 0, time.Local)},
				{To: "0.1.1", Trigger: TriggerAuto, Result: PhaseFailed, StartedAt: time.Date(2026, 3, 1, 3, 0, 0, 0, time.Local)},
			}
		}, action: ActionSkip, reason: ReasonPausedAfterFailure},
		{name: "failure for another version ignored", mutate: func(in *AutoInput) {
			in.History = []UpdateRecord{{To: "0.1.2", Trigger: TriggerAuto, Result: PhaseFailed}}
		}, action: ActionApply},
		{name: "unavailable", mutate: func(in *AutoInput) { in.CanApply = false }, action: ActionSkip, reason: ReasonUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := autoBaseInput()
			tc.mutate(&in)
			decision := Decide(in)
			if decision.Action != tc.action {
				t.Fatalf("action = %s (%s), want %s", decision.Action, decision.Reason, tc.action)
			}
			if tc.reason != "" && decision.Reason != tc.reason {
				t.Fatalf("reason = %s, want %s", decision.Reason, tc.reason)
			}
			if tc.action == ActionApply {
				if decision.Target != in.Latest.Version {
					t.Fatalf("target = %s, want %s", decision.Target, in.Latest.Version)
				}
				if cmp, err := version.CompareSemver(decision.Target, in.Current); err != nil || cmp <= 0 {
					t.Fatalf("apply target %s not newer than %s", decision.Target, in.Current)
				}
			}
		})
	}
}

// TestDecideReportsPausedFailureReason covers Requirement 13.5: the notice must
// show why the automatic update was paused.
func TestDecideReportsPausedFailureReason(t *testing.T) {
	in := autoBaseInput()
	in.History = []UpdateRecord{{
		To: "0.1.1", Trigger: TriggerAuto, Result: PhaseRolledBack,
		Error: "健康检查 60 秒内未通过", StartedAt: in.Now.Add(-time.Hour),
	}}
	decision := Decide(in)
	if decision.Action != ActionSkip || decision.Reason != ReasonPausedAfterFailure {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.FailedError != "健康检查 60 秒内未通过" {
		t.Fatalf("failedError = %q", decision.FailedError)
	}

	// A later manual attempt clears the pause and the reason.
	in.History = append(in.History, UpdateRecord{
		To: "0.1.1", Trigger: TriggerManual, Result: PhaseSucceeded, StartedAt: in.Now,
	})
	decision = Decide(in)
	if decision.Action != ActionApply || decision.FailedError != "" {
		t.Fatalf("decision after manual retry = %+v", decision)
	}
}

func TestAutoSchedulerPublishesPausedFailureReason(t *testing.T) {
	store := NewAt(t.TempDir())
	now := time.Date(2026, 3, 1, 3, 30, 0, 0, time.Local)
	if err := store.AppendHistory(UpdateRecord{
		ID: "auto-fail", Trigger: TriggerAuto, To: "0.1.1", Result: PhaseRolledBack,
		Error: "新容器健康检查失败", StartedAt: now.Add(-24 * time.Hour),
	}); err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	var published *updates.AutoUpdateStatus
	scheduler := newAutoScheduler(t, AutoSchedulerOptions{
		Store: store,
		Settings: func(context.Context) (settings.AutoUpdate, bool) {
			return settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"}, true
		},
		Status: func(context.Context) updates.PanelStatus {
			last := now.Add(-time.Minute)
			return updates.PanelStatus{CurrentVersion: "0.1.0", Latest: &updates.Release{Version: "0.1.1"}, LastCheckAt: &last, CanApply: true}
		},
		Check:   func(context.Context) (updates.PanelStatus, error) { return updates.PanelStatus{}, nil },
		Publish: func(value *updates.AutoUpdateStatus) { published = value },
		Now:     func() time.Time { return now },
	})
	decision := scheduler.Evaluate(context.Background(), now)
	if decision.Reason != ReasonPausedAfterFailure {
		t.Fatalf("decision = %+v", decision)
	}
	if published == nil || published.Reason != ReasonPausedAfterFailure || published.FailedError != "新容器健康检查失败" {
		t.Fatalf("published = %+v", published)
	}
}

func TestDecideCrossMidnightWindow(t *testing.T) {
	cases := []struct {
		hour, minute int
		inWindow     bool
	}{
		{22, 59, false},
		{23, 0, true},
		{23, 59, true},
		{0, 0, true},
		{1, 30, true},
		{1, 59, true},
		{2, 0, false},
		{12, 0, false},
	}
	for _, tc := range cases {
		in := autoBaseInput()
		in.Settings.WindowStart = "23:00"
		in.Settings.WindowEnd = "02:00"
		in.Now = time.Date(2026, 3, 1, tc.hour, tc.minute, 0, 0, time.Local)
		decision := Decide(in)
		gotWindow := decision.Action == ActionApply
		if gotWindow != tc.inWindow {
			t.Fatalf("%02d:%02d apply=%v (%s), want %v", tc.hour, tc.minute, gotWindow, decision.Reason, tc.inWindow)
		}
	}
}

func TestIsMajorChange(t *testing.T) {
	cases := []struct {
		current, target string
		want            bool
	}{
		{"0.1.0", "0.1.1", false},
		{"0.1.0", "0.2.0", true},
		{"0.9.9", "1.0.0", true},
		{"1.0.0", "2.0.0", true},
		{"1.2.0", "1.2.5", false},
		{"1.2.0", "1.3.0", false},
		{"v0.1.0", "0.1.1", false},
		{"bad", "0.1.1", false},
		{"0.1.0", "bad", false},
	}
	for _, tc := range cases {
		if got := IsMajorChange(tc.current, tc.target); got != tc.want {
			t.Fatalf("IsMajorChange(%q, %q) = %v, want %v", tc.current, tc.target, got, tc.want)
		}
	}
}

// TestAutoUpdateVersionSelection is Property 14: Decide returns apply exactly
// when every documented condition holds, and the applied target is the newest
// formal release.
func TestAutoUpdateVersionSelection(t *testing.T) {
	config := &quick.Config{MaxCount: 200}
	err := quick.Check(func(seed uint64) bool {
		return runAutoUpdatePropertyCase(t, seed)
	}, config)
	if err != nil {
		t.Fatalf("Property 14 failed: %v", err)
	}
}

func runAutoUpdatePropertyCase(t *testing.T, seed uint64) bool {
	t.Helper()
	random := rand.New(rand.NewSource(int64(seed)))

	startMinute := random.Intn(24 * 60)
	endMinute := random.Intn(24*60 - 1)
	if endMinute >= startMinute {
		endMinute++
	}
	now := time.Date(2026, 3, 1, random.Intn(24), random.Intn(60), 0, 0, time.Local)
	current := randomSemver(random)
	latestVersion := randomSemver(random)
	latest := &updates.Release{Version: latestVersion, Prerelease: random.Intn(2) == 0}
	in := AutoInput{
		Now: now,
		Settings: settings.AutoUpdate{
			Enabled:     random.Intn(2) == 0,
			WindowStart: formatClock(startMinute),
			WindowEnd:   formatClock(endMinute),
			Channel:     settings.DefaultAutoUpdateChannel,
		},
		CheckEnabled: random.Intn(2) == 0,
		Current:      current,
		Latest:       latest,
		CanApply:     random.Intn(2) == 0,
		History:      randomHistory(random, current, latestVersion),
	}

	// Reference model: minutes since midnight for the window, an independent
	// chronological scan for the pause rule.
	minute := now.Hour()*60 + now.Minute()
	inWindow := refInWindow(minute, startMinute, endMinute)
	newer := false
	if cmp, err := version.CompareSemver(latestVersion, current); err == nil && cmp > 0 {
		newer = true
	}
	prerelease := latest.Prerelease
	if parsed, err := version.ParseSemver(latestVersion); err == nil && parsed.Prerelease() {
		prerelease = true
	}
	major := refMajorChange(current, latestVersion)
	paused := refPausedAfterFailure(in.History, latestVersion)
	wantApply := in.Settings.Enabled && in.CheckEnabled && inWindow && newer && !prerelease && !major && !paused && in.CanApply

	decision := Decide(in)
	gotApply := decision.Action == ActionApply
	if gotApply != wantApply {
		t.Errorf("seed %d: apply=%v (%s), want %v (enabled=%v check=%v window=%v newer=%v pre=%v major=%v paused=%v canApply=%v)",
			seed, gotApply, decision.Reason, wantApply, in.Settings.Enabled, in.CheckEnabled, inWindow, newer, prerelease, major, paused, in.CanApply)
		return false
	}
	if !wantApply {
		return true
	}
	if decision.Target != latestVersion {
		t.Errorf("seed %d: target = %q, want %q", seed, decision.Target, latestVersion)
		return false
	}
	if cmp, err := version.CompareSemver(decision.Target, current); err != nil || cmp <= 0 {
		t.Errorf("seed %d: target %q is not newer than %q", seed, decision.Target, current)
		return false
	}
	return true
}

func randomSemver(random *rand.Rand) string {
	major := random.Intn(3)
	minor := random.Intn(4)
	patch := random.Intn(6)
	if random.Intn(4) == 0 {
		return fmt.Sprintf("%d.%d.%d-rc.%d", major, minor, patch, random.Intn(3)+1)
	}
	return fmt.Sprintf("%d.%d.%d", major, minor, patch)
}

func formatClock(minutes int) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

func randomHistory(random *rand.Rand, current, latest string) []UpdateRecord {
	choices := []string{current, latest, "0.1.0", "0.2.0", "1.0.0"}
	triggers := []string{TriggerManual, TriggerAuto}
	results := []string{PhaseSucceeded, PhaseRolledBack, PhaseFailed}
	count := random.Intn(5)
	records := make([]UpdateRecord, 0, count)
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.Local)
	for index := 0; index < count; index++ {
		records = append(records, UpdateRecord{
			To:        choices[random.Intn(len(choices))],
			Trigger:   triggers[random.Intn(len(triggers))],
			Result:    results[random.Intn(len(results))],
			StartedAt: base.Add(time.Duration(index) * time.Minute),
		})
	}
	return records
}

// refInWindow is the minute-of-day reference for the Maintenance Window.
func refInWindow(minute, start, end int) bool {
	if start < end {
		return minute >= start && minute < end
	}
	return minute >= start || minute < end
}

func refMajorChange(current, target string) bool {
	c, err := version.ParseSemver(current)
	if err != nil {
		return false
	}
	t, err := version.ParseSemver(target)
	if err != nil {
		return false
	}
	if c.Major != t.Major {
		return true
	}
	if c.Major == 0 && t.Major == 0 {
		return c.Minor != t.Minor
	}
	return false
}

func newAutoScheduler(t *testing.T, opts AutoSchedulerOptions) *AutoScheduler {
	t.Helper()
	if opts.Store == nil {
		opts.Store = NewAt(t.TempDir())
	}
	if opts.Settings == nil {
		opts.Settings = func(context.Context) (settings.AutoUpdate, bool) {
			return settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"}, true
		}
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Date(2026, 3, 1, 3, 30, 0, 0, time.Local) }
	}
	scheduler, err := NewAutoScheduler(opts)
	if err != nil {
		t.Fatalf("NewAutoScheduler: %v", err)
	}
	return scheduler
}

func TestAutoSchedulerAppliesOncePerWindow(t *testing.T) {
	store := NewAt(t.TempDir())
	now := time.Date(2026, 3, 1, 3, 30, 0, 0, time.Local)
	checkAt := now.Add(-time.Minute)
	status := func(context.Context) updates.PanelStatus {
		return updates.PanelStatus{
			CurrentVersion: "0.1.0",
			Latest:         &updates.Release{Version: "0.1.1"},
			LastCheckAt:    &checkAt,
			CanApply:       true,
		}
	}
	var applied []string
	var published []*updates.AutoUpdateStatus
	scheduler := newAutoScheduler(t, AutoSchedulerOptions{
		Store: store,
		Settings: func(context.Context) (settings.AutoUpdate, bool) {
			return settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"}, true
		},
		Status: status,
		Check: func(ctx context.Context) (updates.PanelStatus, error) {
			return status(ctx), nil
		},
		Apply: func(_ context.Context, target, trigger string) error {
			applied = append(applied, trigger+"→"+target)
			return store.AppendHistory(UpdateRecord{Trigger: trigger, To: target, Result: PhaseSucceeded, StartedAt: now})
		},
		Publish: func(value *updates.AutoUpdateStatus) { published = append(published, value) },
		Now:     func() time.Time { return now },
	})

	first := scheduler.Evaluate(context.Background(), now)
	if first.Action != ActionApply || first.Target != "0.1.1" {
		t.Fatalf("first decision = %+v", first)
	}
	if len(applied) != 1 || applied[0] != TriggerAuto+"→0.1.1" {
		t.Fatalf("applied = %v", applied)
	}
	second := scheduler.Evaluate(context.Background(), now.Add(5*time.Minute))
	if second.Action != ActionSkip || second.Reason != ReasonInProgress {
		t.Fatalf("second decision = %+v", second)
	}
	if len(applied) != 1 {
		t.Fatalf("applied again: %v", applied)
	}
	last := published[len(published)-1]
	if last.Action != ActionSkip || last.Reason != ReasonInProgress || last.Target != "0.1.1" || last.NextWindowAt == nil {
		t.Fatalf("published = %+v", last)
	}
	if !last.NextWindowAt.Equal(time.Date(2026, 3, 2, 3, 0, 0, 0, time.Local)) {
		t.Fatalf("nextWindowAt = %v", last.NextWindowAt)
	}
}

func TestAutoSchedulerRefreshesStaleCheck(t *testing.T) {
	stale := time.Date(2026, 3, 1, 0, 0, 0, 0, time.Local)
	now := time.Date(2026, 3, 1, 3, 30, 0, 0, time.Local)
	checkCalls := 0
	var latest *updates.Release
	check := func(context.Context) (updates.PanelStatus, error) {
		checkCalls++
		latest = &updates.Release{Version: "0.1.1"}
		return updates.PanelStatus{}, nil
	}
	scheduler := newAutoScheduler(t, AutoSchedulerOptions{
		Settings: func(context.Context) (settings.AutoUpdate, bool) {
			return settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"}, true
		},
		Status: func(context.Context) updates.PanelStatus {
			return updates.PanelStatus{CurrentVersion: "0.1.0", Latest: latest, LastCheckAt: &stale, CanApply: true}
		},
		Check: check,
		Now:   func() time.Time { return now },
	})
	decision := scheduler.Evaluate(context.Background(), now)
	if checkCalls != 1 {
		t.Fatalf("checkCalls = %d, want 1", checkCalls)
	}
	if decision.Action != ActionApply || decision.Target != "0.1.1" {
		t.Fatalf("decision = %+v", decision)
	}
}

func TestAutoSchedulerHistoryBlocksRestartRetrigger(t *testing.T) {
	store := NewAt(t.TempDir())
	now := time.Date(2026, 3, 1, 0, 30, 0, 0, time.Local)
	if err := store.AppendHistory(UpdateRecord{
		Trigger:   TriggerAuto,
		To:        "0.1.1",
		Result:    PhaseSucceeded,
		StartedAt: time.Date(2026, 3, 1, 0, 10, 0, 0, time.Local),
	}); err != nil {
		t.Fatalf("AppendHistory: %v", err)
	}
	var published *updates.AutoUpdateStatus
	scheduler := newAutoScheduler(t, AutoSchedulerOptions{
		Store: store,
		Settings: func(context.Context) (settings.AutoUpdate, bool) {
			return settings.AutoUpdate{Enabled: true, WindowStart: "23:00", WindowEnd: "02:00", Channel: "stable"}, true
		},
		Status: func(context.Context) updates.PanelStatus {
			last := now.Add(-time.Minute)
			return updates.PanelStatus{CurrentVersion: "0.1.0", Latest: &updates.Release{Version: "0.1.1"}, LastCheckAt: &last, CanApply: true}
		},
		Check:   func(context.Context) (updates.PanelStatus, error) { return updates.PanelStatus{}, nil },
		Publish: func(value *updates.AutoUpdateStatus) { published = value },
		Now:     func() time.Time { return now },
	})
	decision := scheduler.Evaluate(context.Background(), now)
	if decision.Action != ActionSkip || decision.Reason != ReasonInProgress {
		t.Fatalf("decision = %+v", decision)
	}
	if published == nil || published.Reason != ReasonInProgress {
		t.Fatalf("published = %+v", published)
	}
}

func TestAutoSchedulerNilApplyIsSafe(t *testing.T) {
	var published *updates.AutoUpdateStatus
	scheduler := newAutoScheduler(t, AutoSchedulerOptions{
		Settings: func(context.Context) (settings.AutoUpdate, bool) {
			return settings.AutoUpdate{Enabled: true, WindowStart: "03:00", WindowEnd: "05:00", Channel: "stable"}, true
		},
		Status: func(context.Context) updates.PanelStatus {
			last := time.Date(2026, 3, 1, 3, 29, 0, 0, time.Local)
			return updates.PanelStatus{CurrentVersion: "0.1.0", Latest: &updates.Release{Version: "0.1.1"}, LastCheckAt: &last, CanApply: true}
		},
		Check:   func(context.Context) (updates.PanelStatus, error) { return updates.PanelStatus{}, nil },
		Publish: func(value *updates.AutoUpdateStatus) { published = value },
	})
	decision := scheduler.Evaluate(context.Background(), time.Date(2026, 3, 1, 3, 30, 0, 0, time.Local))
	if decision.Action != ActionApply {
		t.Fatalf("decision = %+v", decision)
	}
	if published == nil || published.Action != ActionApply || published.Target != "0.1.1" {
		t.Fatalf("published = %+v", published)
	}
}

func refPausedAfterFailure(history []UpdateRecord, target string) bool {
	ordered := append([]UpdateRecord(nil), history...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].StartedAt.Before(ordered[j].StartedAt)
	})
	paused := false
	for _, record := range ordered {
		if record.To != target {
			continue
		}
		switch {
		case record.Trigger == TriggerManual:
			paused = false
		case record.Trigger == TriggerAuto && record.Result != PhaseSucceeded:
			paused = true
		}
	}
	return paused
}
