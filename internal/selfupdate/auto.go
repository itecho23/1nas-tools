package selfupdate

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/settings"
	"github.com/itecho23/1nas-tools/internal/updates"
	"github.com/itecho23/1nas-tools/internal/version"
)

// Update trigger values recorded in UpdateState.Trigger / UpdateRecord.Trigger.
const (
	TriggerManual = "manual"
	TriggerAuto   = "auto"
)

// AutoDecision actions.
const (
	ActionApply = "apply"
	ActionSkip  = "skip"
)

// AutoDecision reasons, in the order the rules of the design are evaluated.
const (
	ReasonDisabled           = "disabled"
	ReasonOutsideWindow      = "outside_window"
	ReasonNoUpdate           = "no_update"
	ReasonPrerelease         = "prerelease"
	ReasonMajorChange        = "major_change"
	ReasonPausedAfterFailure = "paused_after_failure"
	ReasonUnavailable        = "unavailable"
	// ReasonInProgress is set by the scheduler when the current Maintenance
	// Window already triggered an update.
	ReasonInProgress = "in_progress"
)

// Scheduler defaults (design「自动更新 › 调度」).
const (
	DefaultAutoEvaluateInterval = 5 * time.Minute
	DefaultAutoCheckAge         = time.Hour
)

// AutoInput is the pure input of Decide.
type AutoInput struct {
	Now          time.Time // local time zone
	Settings     settings.AutoUpdate
	CheckEnabled bool
	Current      string // running panel version
	Latest       *updates.Release
	CanApply     bool
	History      []UpdateRecord
}

// AutoDecision is the pure result of Decide.
type AutoDecision struct {
	Action string // ActionApply | ActionSkip
	Reason string
	Target string
	// FailedError is the failure reason of the automatic update that paused
	// this target (Requirement 13.5). Only set with ReasonPausedAfterFailure.
	FailedError string
}

// Decide applies the eight ordered rules from the design and returns the first
// match. It is pure: the scheduler gathers the inputs, including whether the
// current time is inside the Maintenance Window.
func Decide(in AutoInput) AutoDecision {
	skip := func(reason string) AutoDecision {
		return AutoDecision{Action: ActionSkip, Reason: reason}
	}
	if !in.Settings.Enabled || !in.CheckEnabled {
		return skip(ReasonDisabled)
	}
	if !withinWindow(in.Now, in.Settings.WindowStart, in.Settings.WindowEnd) {
		return skip(ReasonOutsideWindow)
	}
	if in.Latest == nil {
		return skip(ReasonNoUpdate)
	}
	newer, err := version.CompareSemver(in.Latest.Version, in.Current)
	if err != nil || newer <= 0 {
		return skip(ReasonNoUpdate)
	}
	target, err := version.ParseSemver(in.Latest.Version)
	if err != nil {
		return skip(ReasonNoUpdate)
	}
	if in.Latest.Prerelease || target.Prerelease() {
		return skip(ReasonPrerelease)
	}
	if IsMajorChange(in.Current, in.Latest.Version) {
		return skip(ReasonMajorChange)
	}
	if failed, paused := pausedFailure(in.History, in.Latest.Version); paused {
		return AutoDecision{Action: ActionSkip, Reason: ReasonPausedAfterFailure, FailedError: failed.Error}
	}
	if !in.CanApply {
		return skip(ReasonUnavailable)
	}
	return AutoDecision{Action: ActionApply, Target: in.Latest.Version}
}

// IsMajorChange reports whether target is a Major_Version_Change of current:
// the major version differs, or both majors are 0 and the minor differs.
func IsMajorChange(current, target string) bool {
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

// pausedFailure returns the newest relevant history event for target when it is
// a failed automatic update. A later manual attempt for the same target clears
// the pause (Requirement 13.5).
func pausedFailure(history []UpdateRecord, target string) (UpdateRecord, bool) {
	records := append([]UpdateRecord(nil), history...)
	sort.SliceStable(records, func(i, j int) bool {
		return records[i].StartedAt.Before(records[j].StartedAt)
	})
	var failed UpdateRecord
	paused := false
	for _, record := range records {
		if record.To != target {
			continue
		}
		switch {
		case record.Trigger == TriggerManual:
			// A manual attempt for the same target clears the pause.
			paused = false
			failed = UpdateRecord{}
		case record.Trigger == TriggerAuto && record.Result != PhaseSucceeded:
			paused = true
			failed = record
		}
	}
	return failed, paused
}

// clockPattern matches a 24-hour "HH:MM" clock time.
var clockPattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// clockMinutes parses "HH:MM" into minutes since midnight.
func clockMinutes(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if !clockPattern.MatchString(value) {
		return 0, false
	}
	hour, _ := strconv.Atoi(value[0:2])
	minute, _ := strconv.Atoi(value[3:5])
	return hour*60 + minute, true
}

func minuteOfDay(now time.Time) int {
	return now.Hour()*60 + now.Minute()
}

// withinWindow reports whether now is in [start, end). WindowEnd earlier than
// WindowStart crosses midnight and is checked as two segments.
func withinWindow(now time.Time, start, end string) bool {
	startMin, startOK := clockMinutes(start)
	endMin, endOK := clockMinutes(end)
	if !startOK || !endOK || startMin == endMin {
		return false
	}
	minute := minuteOfDay(now)
	if startMin < endMin {
		return minute >= startMin && minute < endMin
	}
	return minute >= startMin || minute < endMin
}

// windowOccurrenceStart returns the start of the Maintenance Window that
// contains now. ok is false when now is outside the window.
func windowOccurrenceStart(now time.Time, start, end string) (time.Time, bool) {
	startMin, startOK := clockMinutes(start)
	endMin, endOK := clockMinutes(end)
	if !startOK || !endOK || startMin == endMin {
		return time.Time{}, false
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	atStart := midnight.Add(time.Duration(startMin) * time.Minute)
	minute := minuteOfDay(now)
	if startMin < endMin {
		if minute >= startMin && minute < endMin {
			return atStart, true
		}
		return time.Time{}, false
	}
	if minute >= startMin {
		return atStart, true
	}
	if minute < endMin {
		return atStart.AddDate(0, 0, -1), true
	}
	return time.Time{}, false
}

// nextWindowStart returns the first Maintenance Window start strictly after
// now. ok is false when the window is invalid.
func nextWindowStart(now time.Time, start, end string) (time.Time, bool) {
	startMin, startOK := clockMinutes(start)
	endMin, endOK := clockMinutes(end)
	if !startOK || !endOK || startMin == endMin {
		return time.Time{}, false
	}
	candidate := time.Date(now.Year(), now.Month(), now.Day(), startMin/60, startMin%60, 0, 0, now.Location())
	if !candidate.After(now) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	return candidate, true
}

// ApplyFunc starts the update entry shared with the manual "立即更新" handler.
// The scheduler keeps working with nil.
type ApplyFunc func(ctx context.Context, target, trigger string) error

// AutoSchedulerOptions configures an AutoScheduler. Status/Check/Publish
// normally come from the same updates.PanelChecker.
type AutoSchedulerOptions struct {
	Store    *Store
	Settings func(context.Context) (settings.AutoUpdate, bool)
	Status   func(context.Context) updates.PanelStatus
	Check    func(context.Context) (updates.PanelStatus, error)
	// Apply is the manual apply entry point invoked with TriggerAuto. Nil
	// skips the apply and only publishes the decision.
	Apply ApplyFunc
	// Reconcile archives a terminal current.json written by the Update_Helper
	// into history before the decision reads it. Nil is a no-op.
	Reconcile func(context.Context)
	// Audit records the system.update event. Nil disables auditing.
	Audit func(ctx context.Context, action, target, result, detail string)
	// Publish writes the decision into PanelStatus.autoUpdate.
	Publish  func(*updates.AutoUpdateStatus)
	Logger   *slog.Logger
	Now      func() time.Time
	Interval time.Duration
	// CheckAge is how old the cached check may be before Evaluate runs Check
	// first (design: one hour).
	CheckAge time.Duration
}

// AutoScheduler evaluates the automatic update decision every Interval, after
// every successful panel check and whenever Notify is called.
type AutoScheduler struct {
	opts AutoSchedulerOptions
	wake chan struct{}

	mu          sync.Mutex
	lastAttempt time.Time // window occurrence start already triggered
}

// NewAutoScheduler validates opts and returns a scheduler.
func NewAutoScheduler(opts AutoSchedulerOptions) (*AutoScheduler, error) {
	if opts.Store == nil {
		return nil, errors.New("selfupdate: 自动更新调度器需要更新状态存储")
	}
	if opts.Settings == nil || opts.Status == nil || opts.Check == nil {
		return nil, errors.New("selfupdate: 自动更新调度器缺少设置、状态或检查回调")
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultAutoEvaluateInterval
	}
	if opts.CheckAge <= 0 {
		opts.CheckAge = DefaultAutoCheckAge
	}
	return &AutoScheduler{opts: opts, wake: make(chan struct{}, 1)}, nil
}

// Notify asks Run to evaluate soon. It never blocks and is safe to call from
// PanelChecker.OnChecked.
func (s *AutoScheduler) Notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run evaluates immediately and then on every tick and Notify until ctx ends.
func (s *AutoScheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(s.opts.Interval)
	defer ticker.Stop()
	s.Evaluate(ctx, s.opts.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Evaluate(ctx, s.opts.Now())
		case <-s.wake:
			s.Evaluate(ctx, s.opts.Now())
		}
	}
}

// Evaluate gathers the current settings, panel status and history, applies
// Decide, publishes the result and starts an automatic update when applicable.
func (s *AutoScheduler) Evaluate(ctx context.Context, now time.Time) AutoDecision {
	if s.opts.Reconcile != nil {
		s.opts.Reconcile(ctx)
	}
	auto, checkEnabled := s.opts.Settings(ctx)
	status := s.opts.Status(ctx)
	decision := Decide(AutoInput{
		Now:          now,
		Settings:     auto,
		CheckEnabled: checkEnabled,
		Current:      status.CurrentVersion,
		Latest:       status.Latest,
		CanApply:     status.CanApply,
		History:      s.history(),
	})

	// Inside the window, refresh a stale check before deciding so an outdated
	// release is never applied.
	if auto.Enabled && checkEnabled && withinWindow(now, auto.WindowStart, auto.WindowEnd) && staleCheck(status.LastCheckAt, now, s.opts.CheckAge) {
		if _, err := s.opts.Check(ctx); err != nil {
			s.opts.Logger.Warn("自动更新前的检查失败，沿用上次结果", "error", err)
		} else {
			status = s.opts.Status(ctx)
			decision = Decide(AutoInput{
				Now:          now,
				Settings:     auto,
				CheckEnabled: checkEnabled,
				Current:      status.CurrentVersion,
				Latest:       status.Latest,
				CanApply:     status.CanApply,
				History:      s.history(),
			})
		}
	}

	next, nextOK := nextWindowStart(now, auto.WindowStart, auto.WindowEnd)
	s.publish(auto, decision, next, nextOK)

	if decision.Action != ActionApply {
		return decision
	}
	if s.alreadyTriggered(now, auto) {
		skipped := AutoDecision{Action: ActionSkip, Reason: ReasonInProgress, Target: decision.Target}
		s.publish(auto, skipped, next, nextOK)
		return skipped
	}
	if s.opts.Apply == nil {
		s.opts.Logger.Debug("自动更新的执行入口未配置，本次不触发", "target", decision.Target)
		return decision
	}
	if occurrence, ok := windowOccurrenceStart(now, auto.WindowStart, auto.WindowEnd); ok {
		s.mu.Lock()
		s.lastAttempt = occurrence
		s.mu.Unlock()
	}
	err := s.opts.Apply(ctx, decision.Target, TriggerAuto)
	if err != nil {
		s.opts.Logger.Warn("自动更新启动失败", "target", decision.Target, "error", err)
		s.audit(ctx, "system.update", "panel", "failure", "自动更新到 "+decision.Target+" 启动失败："+err.Error())
		return decision
	}
	s.audit(ctx, "system.update", "panel", "success", "自动更新到 "+decision.Target)
	return decision
}

// alreadyTriggered reports whether the current Maintenance Window already
// attempted an automatic update, whether in this process or (after a restart)
// in history.json.
func (s *AutoScheduler) alreadyTriggered(now time.Time, auto settings.AutoUpdate) bool {
	occurrence, ok := windowOccurrenceStart(now, auto.WindowStart, auto.WindowEnd)
	if !ok {
		return false
	}
	s.mu.Lock()
	last := s.lastAttempt
	s.mu.Unlock()
	if !last.IsZero() && last.Equal(occurrence) {
		return true
	}
	for _, record := range s.history() {
		if record.Trigger != TriggerAuto || record.StartedAt.IsZero() {
			continue
		}
		if !record.StartedAt.Before(occurrence) && !record.StartedAt.After(now) {
			return true
		}
	}
	return false
}

func (s *AutoScheduler) history() []UpdateRecord {
	page, err := s.opts.Store.History(MaxHistory, 0)
	if err != nil {
		s.opts.Logger.Warn("读取更新历史失败", "error", err)
		return nil
	}
	return page.Records
}

func (s *AutoScheduler) publish(auto settings.AutoUpdate, decision AutoDecision, next time.Time, nextOK bool) {
	if s.opts.Publish == nil {
		return
	}
	status := &updates.AutoUpdateStatus{
		Enabled:     auto.Enabled,
		Action:      decision.Action,
		Reason:      decision.Reason,
		Target:      decision.Target,
		FailedError: decision.FailedError,
	}
	if nextOK {
		at := next
		status.NextWindowAt = &at
	}
	s.opts.Publish(status)
}

func (s *AutoScheduler) audit(ctx context.Context, action, target, result, detail string) {
	if s.opts.Audit == nil {
		return
	}
	s.opts.Audit(ctx, action, target, result, detail)
}

func staleCheck(last *time.Time, now time.Time, maxAge time.Duration) bool {
	if last == nil {
		return true
	}
	return now.Sub(*last) > maxAge
}
