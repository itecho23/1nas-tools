package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/store"
)

type cliDataInfo struct {
	Schema          string `json:"schema"`
	SchemaSupported bool   `json:"schemaSupported"`
	Users           int    `json:"users"`
	Instances       int    `json:"instances"`
	LastInstallMode string `json:"lastInstallMode"`
}

// createCLIDataDir builds a panel.db with one instance whose paths use from and
// a matching compose/<id>/compose.yaml.
func createCLIDataDir(t *testing.T, from string) string {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(datalayout.DBPath(dataDir))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	appData := from + "/appdata"
	if _, err := st.DB().ExecContext(ctx,
		"INSERT INTO instances (id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		"inst1", "demo", "1.0.0", "demo", "", "running",
		`{"mounts":[{"name":"data","type":"bind","hostPath":"`+appData+`","target":"`+from+`","mode":"rw"}]}`,
		filepath.Join(from, "compose", "inst1"), now, now); err != nil {
		t.Fatalf("insert instance: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx,
		"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
		"inst1", "data", appData, "/data", "rw", ""); err != nil {
		t.Fatalf("insert mount: %v", err)
	}
	if err := st.SetSetting(ctx, "install.lastMode", "docker"); err != nil {
		t.Fatalf("set install.lastMode: %v", err)
	}
	composeDir := datalayout.ComposeDir(dataDir, "inst1")
	if err := os.MkdirAll(composeDir, 0o750); err != nil {
		t.Fatalf("mkdir compose: %v", err)
	}
	if err := os.WriteFile(filepath.Join(composeDir, "compose.yaml"), []byte("services:\n  app:\n    volumes:\n      - "+appData+":"+from+":rw\n"), 0o640); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	return dataDir
}

func TestDataInfoCommand(t *testing.T) {
	dataDir := createCLIDataDir(t, "/srv/old")
	code, stdout, stderr := runCLIForTest("data-info", "--data-dir", dataDir)
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	var info cliDataInfo
	if err := json.Unmarshal([]byte(stdout), &info); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	supported, err := store.SupportedMigrations()
	if err != nil {
		t.Fatalf("SupportedMigrations: %v", err)
	}
	if info.Schema != store.HighestMigration(supported) || !info.SchemaSupported {
		t.Fatalf("schema = %q supported = %v", info.Schema, info.SchemaSupported)
	}
	if info.Users != 0 || info.Instances != 1 || info.LastInstallMode != "docker" {
		t.Fatalf("info = %+v", info)
	}
}

func TestDataInfoMissingDatabase(t *testing.T) {
	code, _, stderr := runCLIForTest("data-info", "--data-dir", t.TempDir())
	if code != 1 {
		t.Fatalf("exit = %d, want 1 (stderr %s)", code, stderr)
	}
	if strings.TrimSpace(stderr) == "" {
		t.Fatal("expected an error message")
	}
}

func TestDataInfoRequiresDataDir(t *testing.T) {
	if code, _, _ := runCLIForTest("data-info"); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
}

func TestMigratePathsRejectsBadArguments(t *testing.T) {
	dataDir := createCLIDataDir(t, "/srv/old")
	backup := t.TempDir()
	cases := [][]string{
		{"migrate-paths", "--data-dir", dataDir, "--from", "relative", "--to", "/srv/new", "--backup", backup},
		{"migrate-paths", "--data-dir", dataDir, "--from", "/srv/old", "--to", "relative", "--backup", backup},
		{"migrate-paths", "--data-dir", dataDir, "--from", "/srv/old", "--to", "/srv/old/child", "--backup", backup},
		{"migrate-paths", "--data-dir", dataDir, "--to", "/srv/new", "--backup", backup},
		{"migrate-paths", "--data-dir", dataDir, "--from", "/srv/old", "--to", "/srv/new"},
	}
	for _, args := range cases {
		if code, _, _ := runCLIForTest(args...); code != 2 {
			t.Errorf("%v exit = %d, want 2", args, code)
		}
	}
}

func TestMigratePathsCommand(t *testing.T) {
	dataDir := createCLIDataDir(t, "/srv/old")
	backup := t.TempDir()
	code, stdout, stderr := runCLIForTest("migrate-paths",
		"--data-dir", dataDir, "--from", "/srv/old", "--to", "/srv/new", "--backup", backup)
	if code != 0 {
		t.Fatalf("exit = %d, stdout = %s stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "instances=1") {
		t.Fatalf("stdout = %s", stdout)
	}

	st, err := store.Open(datalayout.DBPath(dataDir))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st.Close()
	var dir, desired string
	if err := st.DB().QueryRow("SELECT compose_dir, desired_json FROM instances WHERE id = 'inst1'").Scan(&dir, &desired); err != nil {
		t.Fatalf("query: %v", err)
	}
	if dir != filepath.Join("/srv/new", "compose", "inst1") || !strings.Contains(desired, "/srv/new/appdata") ||
		!strings.Contains(desired, `"target":"/srv/old"`) {
		t.Fatalf("db not rewritten or target changed: %q %q", dir, desired)
	}
	composeData, err := os.ReadFile(filepath.Join(dataDir, "compose", "inst1", "compose.yaml"))
	if err != nil || !strings.Contains(string(composeData), "/srv/new/appdata:/srv/old:rw") {
		t.Fatalf("compose.yaml host side not rewritten or target changed: %q %v", composeData, err)
	}
	if _, err := os.Stat(filepath.Join(backup, "compose", "inst1", "compose.yaml")); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "migration", "path-map.json")); err != nil {
		t.Fatalf("path-map missing: %v", err)
	}
}

func TestMigratePathsDryRun(t *testing.T) {
	dataDir := createCLIDataDir(t, "/srv/old")
	code, stdout, stderr := runCLIForTest("migrate-paths",
		"--data-dir", dataDir, "--from", "/srv/old", "--to", "/srv/new", "--backup", t.TempDir(), "--dry-run")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "将改写") {
		t.Fatalf("stdout = %s", stdout)
	}
	st, err := store.Open(datalayout.DBPath(dataDir))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer st.Close()
	var dir string
	if err := st.DB().QueryRow("SELECT compose_dir FROM instances WHERE id = 'inst1'").Scan(&dir); err != nil {
		t.Fatalf("query: %v", err)
	}
	if dir != filepath.Join("/srv/old", "compose", "inst1") {
		t.Fatalf("dry run changed db: %q", dir)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "migration")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dry run created migration directory")
	}
}

func TestMigratePathsNoChanges(t *testing.T) {
	dataDir := createCLIDataDir(t, "/srv/old")
	code, stdout, stderr := runCLIForTest("migrate-paths",
		"--data-dir", dataDir, "--from", "/srv/absent", "--to", "/srv/new", "--backup", t.TempDir())
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "没有需要改写") {
		t.Fatalf("stdout = %s", stdout)
	}
}

func TestIsDatabaseLocked(t *testing.T) {
	for _, message := range []string{
		"database is locked (5) (SQLITE_BUSY)",
		"database table is locked",
		"sqlite_busy: another process",
	} {
		if !isDatabaseLocked(errors.New(message)) {
			t.Errorf("isDatabaseLocked(%q) = false", message)
		}
	}
	if isDatabaseLocked(errors.New("no such table")) {
		t.Error("unrelated error treated as locked")
	}
}
