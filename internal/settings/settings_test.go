package settings

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/store"
)

func newTestService(t *testing.T) (*Service, *store.Store, *config.Config) {
	t.Helper()
	cfg := config.Default()
	cfg.DataDir = t.TempDir()
	cfg.HostRoot = t.TempDir()
	cfg.Log.Level = "error"
	cfg.Log.Format = "text"
	st, err := store.Open(filepath.Join(cfg.DataDir, "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	service, err := New(st, Options{Config: cfg, Version: "test"})
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	return service, st, cfg
}

func TestDefaultsAndMountedRoots(t *testing.T) {
	service, st, cfg := newTestService(t)
	ctx := context.Background()
	hostRoot := cfg.HostRoot
	dataMounted := filepath.Join(hostRoot, "volume1", "1nas")
	backupMounted := filepath.Join(hostRoot, "volume1", "backups")
	if err := os.MkdirAll(dataMounted, 0o750); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.MkdirAll(backupMounted, 0o750); err != nil {
		t.Fatalf("mkdir backup: %v", err)
	}
	for key, value := range map[string]string{
		"data_root":          "/volume1/1nas",
		"data_root_mounted":  dataMounted,
		"backup_dir":         "/volume1/backups",
		"backup_dir_mounted": backupMounted,
	} {
		if err := st.SetSetting(ctx, key, value); err != nil {
			t.Fatalf("SetSetting %s: %v", key, err)
		}
	}
	value, err := service.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if value.Panel.DataDir != "/volume1/1nas" || value.Panel.BackupDir != "/volume1/backups" {
		t.Fatalf("panel dirs = %+v", value.Panel)
	}
	if value.Security.AutoLockMinutes != DefaultAutoLockMinutes || !value.Security.RequireAuth {
		t.Fatalf("security defaults = %+v", value.Security)
	}
	if value.Backup.RetentionCount != DefaultRetentionCount || !value.Backup.AutoBackup {
		t.Fatalf("backup defaults = %+v", value.Backup)
	}
	if value.Audit.RetentionDays != DefaultRetentionDays {
		t.Fatalf("audit defaults = %+v", value.Audit)
	}
	if len(value.Files.Roots) != 2 {
		t.Fatalf("roots = %+v", value.Files.Roots)
	}
	if value.Files.Roots[0].Path != "/volume1/1nas/appdata" || value.Files.Roots[0].Mode != ModeReadWrite {
		t.Fatalf("appdata root = %+v", value.Files.Roots[0])
	}
	if value.Files.Roots[1].Path != "/volume1/backups" {
		t.Fatalf("backup root = %+v", value.Files.Roots[1])
	}

	roots, err := service.FileRoots(ctx)
	if err != nil {
		t.Fatalf("FileRoots: %v", err)
	}
	if roots[0].MountedPath != filepath.Join(dataMounted, "appdata") {
		t.Fatalf("appdata mounted = %q", roots[0].MountedPath)
	}
	resolvedBackup, err := filepath.EvalSymlinks(backupMounted)
	if err != nil {
		t.Fatalf("resolve backup: %v", err)
	}
	if roots[1].MountedPath != resolvedBackup {
		t.Fatalf("backup mounted = %q, want %q", roots[1].MountedPath, resolvedBackup)
	}

	body, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(body), "MountedPath") || strings.Contains(string(body), "mountedPath") {
		t.Fatalf("mounted path leaked in JSON: %s", body)
	}
}

func TestUpdateValidatesAndPersists(t *testing.T) {
	service, st, cfg := newTestService(t)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(cfg.HostRoot, "media"), 0o750); err != nil {
		t.Fatalf("mkdir media: %v", err)
	}
	backup := filepath.Join(cfg.HostRoot, "backups")
	if err := os.MkdirAll(backup, 0o750); err != nil {
		t.Fatalf("mkdir backups: %v", err)
	}
	lock := 30
	retention := 14
	days := 180
	autoBackup := false
	requireAuth := false
	roots := []Root{
		{Path: "/media", Label: "媒体", Mode: ModeReadWrite},
		{Path: "/backups", Label: "备份", Mode: ModeReadOnly},
	}
	value, restart, err := service.Update(ctx, Patch{
		Security: &SecurityPatch{AutoLockMinutes: &lock, RequireAuth: &requireAuth},
		Backup:   &BackupPatch{RetentionCount: &retention, AutoBackup: &autoBackup},
		Audit:    &AuditPatch{RetentionDays: &days},
		Files:    &FilesPatch{Roots: &roots},
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if restart {
		t.Fatal("unexpected restartRequired")
	}
	if value.Security.AutoLockMinutes != 30 || value.Security.RequireAuth {
		t.Fatalf("security = %+v", value.Security)
	}
	if value.Backup.RetentionCount != 14 || value.Backup.AutoBackup {
		t.Fatalf("backup = %+v", value.Backup)
	}
	if value.Audit.RetentionDays != 180 {
		t.Fatalf("audit = %+v", value.Audit)
	}
	if len(value.Files.Roots) != 2 || value.Files.Roots[0].Path != "/media" || value.Files.Roots[1].Mode != ModeReadOnly {
		t.Fatalf("roots = %+v", value.Files.Roots)
	}
	if value.Files.Roots[0].ID == "" || value.Files.Roots[1].ID == "" {
		t.Fatalf("roots need generated ids: %+v", value.Files.Roots)
	}

	reloaded, err := service.Get(ctx)
	if err != nil {
		t.Fatalf("Get after update: %v", err)
	}
	if reloaded.Security.AutoLockMinutes != 30 || len(reloaded.Files.Roots) != 2 {
		t.Fatalf("persisted value = %+v", reloaded)
	}
	var count int
	if err := st.DB().QueryRowContext(ctx, "SELECT COUNT(1) FROM settings WHERE key = ?", KeyFiles).Scan(&count); err != nil || count != 1 {
		t.Fatalf("settings key row = %d, %v", count, err)
	}
}

func TestUpdateRejectsInvalidValues(t *testing.T) {
	service, _, cfg := newTestService(t)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(cfg.HostRoot, "ro-dir"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	badLock := 5000
	badDays := 0
	cases := []struct {
		name  string
		patch Patch
		code  string
	}{
		{name: "relative root", patch: Patch{Files: &FilesPatch{Roots: &[]Root{{Path: "relative/path", Mode: "rw"}}}}, code: "E_PATH_INVALID"},
		{name: "system root", patch: Patch{Files: &FilesPatch{Roots: &[]Root{{Path: "/etc", Mode: "rw"}}}}, code: "E_PATH_INVALID"},
		{name: "dotdot root", patch: Patch{Files: &FilesPatch{Roots: &[]Root{{Path: "/media/../etc", Mode: "rw"}}}}, code: "E_PATH_INVALID"},
		{name: "bad mode", patch: Patch{Files: &FilesPatch{Roots: &[]Root{{Path: "/ro-dir", Mode: "wa"}}}}, code: "E_INVALID_REQUEST"},
		{name: "missing ro root", patch: Patch{Files: &FilesPatch{Roots: &[]Root{{Path: "/missing-ro", Mode: "ro"}}}}, code: "E_PATH_INVALID"},
		{name: "duplicate roots", patch: Patch{Files: &FilesPatch{Roots: &[]Root{{Path: "/ro-dir", Mode: "rw"}, {Path: "/ro-dir", Mode: "ro"}}}}, code: "E_INVALID_REQUEST"},
		{name: "bad lock", patch: Patch{Security: &SecurityPatch{AutoLockMinutes: &badLock}}, code: "E_INVALID_REQUEST"},
		{name: "bad audit days", patch: Patch{Audit: &AuditPatch{RetentionDays: &badDays}}, code: "E_INVALID_REQUEST"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := service.Update(ctx, tc.patch)
			if err == nil {
				t.Fatal("expected validation error")
			}
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("error type = %T (%v)", err, err)
			}
			if validation.Code != tc.code {
				t.Fatalf("code = %s, want %s (%v)", validation.Code, tc.code, err)
			}
		})
	}
}

func TestEnsureDefaultRootsAppDataModeAndNoDoubleNesting(t *testing.T) {
	service, st, cfg := newTestService(t)
	ctx := context.Background()

	// Fresh startup (before setup): appdata created with 0755, backups with 0750.
	if err := service.EnsureDefaultRoots(ctx); err != nil {
		t.Fatalf("EnsureDefaultRoots startup: %v", err)
	}
	appdataDir := filepath.Join(cfg.DataDir, "appdata")
	backupsDir := filepath.Join(cfg.DataDir, "backups")
	if info, err := os.Stat(appdataDir); err != nil {
		t.Fatalf("stat appdata: %v", err)
	} else if got := info.Mode().Perm(); got != 0o755 {
		t.Fatalf("appdata mode = %04o, want 0755", got)
	}
	if info, err := os.Stat(backupsDir); err != nil {
		t.Fatalf("stat backups: %v", err)
	} else if got := info.Mode().Perm(); got != 0o750 {
		t.Fatalf("backups mode = %04o, want 0750", got)
	}

	// After setup writes data_root=<DataDir>/appdata, default root stays single appdata.
	for key, val := range map[string]string{
		"data_root":          appdataDir,
		"data_root_mounted":  appdataDir,
		"backup_dir":         backupsDir,
		"backup_dir_mounted": backupsDir,
	} {
		if err := st.SetSetting(ctx, key, val); err != nil {
			t.Fatalf("SetSetting %s: %v", key, err)
		}
	}
	if err := service.EnsureDefaultRoots(ctx); err != nil {
		t.Fatalf("EnsureDefaultRoots post-setup: %v", err)
	}
	value, err := service.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if value.Files.Roots[0].Path != appdataDir {
		t.Fatalf("appdata root path = %q, want %q", value.Files.Roots[0].Path, appdataDir)
	}
	if _, err := os.Stat(filepath.Join(appdataDir, "appdata")); !os.IsNotExist(err) {
		t.Fatalf("unexpected nested appdata/appdata created (stat err=%v)", err)
	}
}
