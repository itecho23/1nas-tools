package api

import (
	"context"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/settings"
)

// backupScheduleLastKey stores when the scheduled backup last ran (RFC3339).
const backupScheduleLastKey = "backup_schedule_last"

// backupScheduleInterval is how often the scheduler checks whether a
// scheduled backup is due.
const backupScheduleInterval = time.Minute

// latestBackupSlot returns the most recent scheduled backup time at or
// before now (in now's location). ok is false when the schedule is off or
// invalid.
func latestBackupSlot(policy settings.Backup, now time.Time) (time.Time, bool) {
	hour, minute, valid := settings.ParseClock(policy.ScheduleTime)
	if !valid {
		return time.Time{}, false
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	switch policy.Schedule {
	case settings.BackupScheduleDaily:
		if slot.After(now) {
			slot = slot.AddDate(0, 0, -1)
		}
	case settings.BackupScheduleWeekly:
		weekday := policy.ScheduleWeekday
		if weekday < 0 || weekday > 6 {
			return time.Time{}, false
		}
		back := (int(now.Weekday()) - weekday + 7) % 7
		slot = slot.AddDate(0, 0, -back)
		if slot.After(now) {
			slot = slot.AddDate(0, 0, -7)
		}
	default:
		return time.Time{}, false
	}
	return slot, true
}

// runBackupScheduler checks once a minute whether a scheduled backup is due
// and queues a backup task for every installed app when it is.
func (s *Server) runBackupScheduler(ctx context.Context) {
	ticker := time.NewTicker(backupScheduleInterval)
	defer ticker.Stop()
	for {
		s.checkBackupSchedule(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// checkBackupSchedule queues the scheduled backups when the latest slot has
// not run yet. A slot missed while the panel was down runs once on start.
// The first check after the schedule is enabled only records the time, so
// enabling a schedule never triggers an immediate backup.
func (s *Server) checkBackupSchedule(ctx context.Context) int {
	if !s.initialized.Load() {
		return 0
	}
	current, err := s.settingsSvc.Get(ctx)
	if err != nil {
		return 0
	}
	now := s.now().In(time.Local)
	value, found, err := s.store.GetSetting(ctx, backupScheduleLastKey)
	if err != nil {
		return 0
	}
	slot, ok := latestBackupSlot(current.Backup, now)
	if !ok {
		// Off: forget the last run so re-enabling starts from "now".
		if found && value != "" {
			_ = s.store.SetSetting(ctx, backupScheduleLastKey, "")
		}
		return 0
	}
	last, parseErr := time.Parse(time.RFC3339, value)
	if !found || value == "" || parseErr != nil {
		_ = s.store.SetSetting(ctx, backupScheduleLastKey, now.UTC().Format(time.RFC3339))
		return 0
	}
	if !last.Before(slot) {
		return 0
	}
	if err := s.store.SetSetting(ctx, backupScheduleLastKey, now.UTC().Format(time.RFC3339)); err != nil {
		return 0
	}
	list, err := s.instances.List(ctx)
	if err != nil {
		s.logger.Warn("scheduled backup: list instances failed", "error", err)
		return 0
	}
	queued := 0
	for _, detail := range list {
		if detail.Status == model.InstanceStatusUninstalled || detail.Status == model.InstanceStatusDeploying || detail.Status == model.InstanceStatusPending {
			continue
		}
		if _, derr := s.queueBackup(ctx, detail.ID, backupReasonScheduled, true, "scheduled-"+detail.ID+"-"+slot.UTC().Format("20060102T1504")); derr != nil {
			s.logger.Warn("scheduled backup skipped", "instance", detail.ID, "error", derr.message)
			continue
		}
		queued++
	}
	s.logger.Info("scheduled backups queued", "count", queued, "slot", slot.Format(time.RFC3339))
	return queued
}
