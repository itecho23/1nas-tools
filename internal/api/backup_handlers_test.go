package api

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/settings"
)

type backupsOverview struct {
	Instances []backupOverviewItem `json:"instances"`
	TotalSize int64                `json:"totalSize"`
}

func (u *updateEnv) overview(t *testing.T) backupOverviewItem {
	t.Helper()
	list := decode[backupsOverview](t, u.env.request(t, http.MethodGet, "/api/v1/backups", nil, u.cookie, ""))
	for _, item := range list.Instances {
		if item.InstanceID == u.instance.ID {
			return item
		}
	}
	t.Fatalf("instance missing from overview: %+v", list)
	return backupOverviewItem{}
}

func (u *updateEnv) backupNow(t *testing.T, body any) *model.Task {
	t.Helper()
	result := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups", body, u.cookie, u.csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("backup = %d %s", result.status, result.body)
	}
	return waitTask(t, u.env, decode[taskActionResponse](t, result).TaskID)
}

func TestManualBackupRestoreDeleteDownload(t *testing.T) {
	u := newUpdateEnv(t)
	// Scope lists the compose project and the config mount (backup.paths).
	before := u.overview(t)
	if len(before.Scope) != 2 || before.Scope[1].Name != "mount:config" || len(before.Backups) != 0 || before.Source != "builtin" {
		t.Fatalf("overview = %+v", before)
	}
	if anon := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups", nil, u.cookie, ""); anon.status != http.StatusForbidden {
		t.Fatalf("backup without csrf = %d", anon.status)
	}

	downs := u.exec.count("down")
	ups := u.exec.count("up")
	if task := u.backupNow(t, nil); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("backup task = %s %s", task.Status, task.ErrorMessage)
	}
	// The running app was paused and started again.
	if u.exec.count("down") != downs+1 || u.exec.count("up") != ups+1 {
		t.Fatalf("pause/start calls = %v", u.exec.calls)
	}
	// stopApp=false archives without touching the containers.
	downs = u.exec.count("down")
	if task := u.backupNow(t, map[string]any{"stopApp": false}); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("hot backup = %s %s", task.Status, task.ErrorMessage)
	}
	if u.exec.count("down") != downs {
		t.Fatalf("hot backup stopped the app: %v", u.exec.calls)
	}
	item := u.overview(t)
	if len(item.Backups) != 2 || item.Backups[0].Reason != backupReasonManual || item.Backups[0].FileCount == 0 || item.TotalSize == 0 {
		t.Fatalf("backups = %+v", item.Backups)
	}
	first := item.Backups[1] // oldest: holds schema=4

	// Download streams the archive.
	download := u.env.request(t, http.MethodGet, "/api/v1/instances/"+u.instance.ID+"/backups/"+first.ID+"/download", nil, u.cookie, "")
	if download.status != http.StatusOK || int64(len(download.body)) != first.ArchiveSize ||
		!strings.Contains(download.header.Get("Content-Disposition"), first.ID+".tar.gz") {
		t.Fatalf("download = %d len=%d header=%v", download.status, len(download.body), download.header)
	}
	if missing := u.env.request(t, http.MethodGet, "/api/v1/instances/"+u.instance.ID+"/backups/nope/download", nil, u.cookie, ""); missing.status != http.StatusNotFound {
		t.Fatalf("missing download = %d", missing.status)
	}

	// Restore brings the data back and backs up the current data first.
	if err := os.WriteFile(u.dataFile, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	composeBefore := u.compose(t)
	restore := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups/"+first.ID+"/restore", nil, u.cookie, u.csrf)
	if restore.status != http.StatusAccepted {
		t.Fatalf("restore = %d %s", restore.status, restore.body)
	}
	if task := waitTask(t, u.env, decode[taskActionResponse](t, restore).TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("restore task = %s %s", task.Status, task.ErrorMessage)
	}
	if data, _ := os.ReadFile(u.dataFile); string(data) != "schema=4" {
		t.Fatalf("data after restore = %q", data)
	}
	if u.compose(t) != composeBefore {
		t.Fatal("restore changed the compose configuration")
	}
	if detail := u.detail(t); detail.Status != model.InstanceStatusRunning {
		t.Fatalf("status after restore = %s", detail.Status)
	}
	item = u.overview(t)
	if len(item.Backups) != 3 || item.Backups[0].Reason != backupReasonPreRestore {
		t.Fatalf("backups after restore = %+v", item.Backups)
	}

	// Delete removes one backup.
	if del := u.env.request(t, http.MethodDelete, "/api/v1/instances/"+u.instance.ID+"/backups/"+first.ID, nil, u.cookie, u.csrf); del.status != http.StatusOK {
		t.Fatalf("delete = %d %s", del.status, del.body)
	}
	if again := u.env.request(t, http.MethodDelete, "/api/v1/instances/"+u.instance.ID+"/backups/"+first.ID, nil, u.cookie, u.csrf); again.status != http.StatusNotFound {
		t.Fatalf("second delete = %d", again.status)
	}
	if bad := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups/"+first.ID+"/restore", nil, u.cookie, u.csrf); bad.status != http.StatusNotFound {
		t.Fatalf("restore deleted backup = %d", bad.status)
	}
	if len(u.overview(t).Backups) != 2 {
		t.Fatal("backup not deleted")
	}
}

func TestRestoreFailureKeepsDataAndRestartsApp(t *testing.T) {
	u := newUpdateEnv(t)
	if task := u.backupNow(t, nil); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("backup = %s %s", task.Status, task.ErrorMessage)
	}
	id := u.overview(t).Backups[0].ID
	if err := os.WriteFile(u.dataFile, []byte("current"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Starting the app after the restore fails: the task fails, data is
	// restored, and the scheduler-free retry path is the user's choice.
	u.exec.upFailures = 1
	restore := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups/"+id+"/restore", nil, u.cookie, u.csrf)
	task := waitTask(t, u.env, decode[taskActionResponse](t, restore).TaskID)
	if task.Status != model.TaskStatusFailed || task.ErrorCode != "E_COMPOSE_UP" {
		t.Fatalf("restore = %s %s", task.Status, task.ErrorCode)
	}
	if data, _ := os.ReadFile(u.dataFile); string(data) != "schema=4" {
		t.Fatalf("data = %q", data)
	}

	// A corrupted archive is refused before anything is stopped.
	svc := u.env.server.backupService(t.Context())
	manifest, err := svc.Get(u.instance.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	archive, _ := svc.ArchivePath(manifest)
	if err := os.WriteFile(archive, []byte("garbage"), 0o640); err != nil {
		t.Fatal(err)
	}
	downs := u.exec.count("down")
	restore = u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups/"+id+"/restore", nil, u.cookie, u.csrf)
	task = waitTask(t, u.env, decode[taskActionResponse](t, restore).TaskID)
	if task.Status != model.TaskStatusFailed || task.ErrorCode != CodeBackupCorrupted {
		t.Fatalf("corrupted restore = %s %s", task.Status, task.ErrorCode)
	}
	if u.exec.count("down") != downs {
		t.Fatal("corrupted restore stopped the app")
	}
}

func TestLatestBackupSlot(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, loc) // Thursday
	cases := []struct {
		policy settings.Backup
		want   time.Time
		ok     bool
	}{
		{settings.Backup{Schedule: "off", ScheduleTime: "03:30"}, time.Time{}, false},
		{settings.Backup{Schedule: "daily", ScheduleTime: "03:30"}, time.Date(2026, 12, 3, 3, 30, 0, 0, loc), true},
		{settings.Backup{Schedule: "daily", ScheduleTime: "23:00"}, time.Date(2026, 12, 2, 23, 0, 0, 0, loc), true},
		{settings.Backup{Schedule: "weekly", ScheduleTime: "03:30", ScheduleWeekday: 4}, time.Date(2026, 12, 3, 3, 30, 0, 0, loc), true},
		{settings.Backup{Schedule: "weekly", ScheduleTime: "12:00", ScheduleWeekday: 4}, time.Date(2026, 11, 26, 12, 0, 0, 0, loc), true},
		{settings.Backup{Schedule: "weekly", ScheduleTime: "03:30", ScheduleWeekday: 0}, time.Date(2026, 11, 29, 3, 30, 0, 0, loc), true},
	}
	for _, c := range cases {
		got, ok := latestBackupSlot(c.policy, now)
		if ok != c.ok || !got.Equal(c.want) {
			t.Fatalf("%+v: got %v %v, want %v %v", c.policy, got, ok, c.want, c.ok)
		}
	}
}

func TestScheduledBackupRunsOncePerSlot(t *testing.T) {
	u := newUpdateEnv(t)
	server := u.env.server
	clock := time.Date(2026, 12, 3, 3, 0, 0, 0, time.Local)
	server.now = func() time.Time { return clock }
	patch := map[string]any{"backup": map[string]any{"schedule": "daily", "scheduleTime": "03:30"}}
	if result := u.env.request(t, http.MethodPatch, "/api/v1/settings", patch, u.cookie, u.csrf); result.status != http.StatusOK {
		t.Fatalf("settings = %d %s", result.status, result.body)
	}
	if bad := u.env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{"backup": map[string]any{"scheduleTime": "25:00"}}, u.cookie, u.csrf); bad.status != http.StatusBadRequest {
		t.Fatalf("bad time = %d", bad.status)
	}
	// Enabling only records the time; nothing runs before the slot.
	if n := server.checkBackupSchedule(t.Context()); n != 0 {
		t.Fatalf("first check queued %d", n)
	}
	clock = clock.Add(20 * time.Minute) // 03:20
	if n := server.checkBackupSchedule(t.Context()); n != 0 {
		t.Fatalf("before slot queued %d", n)
	}
	clock = clock.Add(15 * time.Minute) // 03:35
	if n := server.checkBackupSchedule(t.Context()); n != 1 {
		t.Fatalf("slot queued %d", n)
	}
	if n := server.checkBackupSchedule(t.Context()); n != 0 {
		t.Fatalf("same slot queued again: %d", n)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		backups := u.overview(t).Backups
		active, _ := server.activeInstanceTask(t.Context(), u.instance.ID)
		if len(backups) == 1 && backups[0].Reason == backupReasonScheduled && active == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("scheduled backup not finished: %+v active=%v", backups, active)
		}
		time.Sleep(50 * time.Millisecond)
	}
	clock = clock.Add(24 * time.Hour) // next day 03:35
	if n := server.checkBackupSchedule(t.Context()); n != 1 {
		t.Fatalf("next slot queued %d", n)
	}
}

func TestBackupRejectsUninstalledAndBusy(t *testing.T) {
	u := newUpdateEnv(t)
	uninstall := u.env.request(t, http.MethodDelete, "/api/v1/instances/"+u.instance.ID, nil, u.cookie, u.csrf)
	waitTask(t, u.env, decode[taskActionResponse](t, uninstall).TaskID)
	if result := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/backups", nil, u.cookie, u.csrf); result.status != http.StatusConflict {
		t.Fatalf("backup uninstalled = %d", result.status)
	}
}
