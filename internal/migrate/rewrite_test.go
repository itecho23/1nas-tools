package migrate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/renderer"
	"github.com/itecho23/1nas-tools/internal/store"
)

const fixtureID = "inst_demo01"

// randomRoot returns an absolute path that is independent of every other
// root drawn from the same random source (distinct top-level segment).
func randomRoot(rnd *rand.Rand) string {
	kind := []string{"alpha", "beta", "gamma", "delta", "epsilon"}[rnd.Intn(5)]
	return fmt.Sprintf("/srv/%s-%08x", kind, rnd.Uint32())
}

// panelDBTemplate returns the bytes of one fully migrated panel.db. Each
// property iteration copies the file into a fresh data directory instead of
// replaying every migration through store.Open, which keeps MaxCount=200
// affordable under -race while still running the real migrate code against a
// real SQLite database.
func panelDBTemplate(t *testing.T) []byte {
	t.Helper()
	path := datalayout.DBPath(t.TempDir())
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open template: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close template: %v", err)
	}
	// store.Open runs in WAL mode; closing the last connection checkpoints and
	// removes the log, so panel.db alone holds the whole schema.
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("template database still has a write-ahead log: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	return data
}

// openPanelDB copies the migrated template into dataDir and opens it through
// store.Open, which sees every migration already applied and only checks the
// schema version.
func openPanelDB(t *testing.T, template []byte, dataDir string) *store.Store {
	t.Helper()
	path := datalayout.DBPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create data dir: %v", err)
	}
	if err := os.WriteFile(path, template, 0o600); err != nil {
		t.Fatalf("write template database: %v", err)
	}
	st, err := store.Open(path)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	return st
}

// writeFixtureAt creates a real panel.db copied from template and a
// compose/<id>/ tree whose records and files reference root.
func writeFixtureAt(t *testing.T, template []byte, dataDir, root string) *store.Store {
	t.Helper()
	st := openPanelDB(t, template, dataDir)
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	appData := root + "/appdata"
	// desired_json carries the plan mounts; target equals the old host prefix
	// on purpose, so a rewrite that ignores the container side is caught.
	desired := fmt.Sprintf(
		`{"app":"demo","env":{"DATA_DIR":%q,"PUID":"1000"},"mounts":[{"name":"data","type":"bind","hostPath":%q,"target":%q,"mode":"rw"}],"volumes":[%q]}`,
		appData, appData, root, appData+":"+root+":rw")
	// One transaction keeps the fixture cheap: every autocommit WAL write
	// would otherwise fsync under -race.
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin fixture transaction: %v", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO instances (id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		fixtureID, "demo", "1.0.0", "demo", "", "running", desired,
		filepath.Join(root, "compose", fixtureID), now, now); err != nil {
		t.Fatalf("insert instance: %v", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
		fixtureID, "data", appData, "/data", "rw", ""); err != nil {
		t.Fatalf("insert mount: %v", err)
	}
	for key, value := range map[string]string{
		"data_root":        root + "/data",
		"settings.files":   fmt.Sprintf(`{"roots":[{"id":"root1","label":"数据","path":%q,"mode":"rw"}]}`, root+"/files"),
		"setup_completed":  "true",
		"settings.updates": `{"enabled":false,"checkIntervalHours":6,"mirrors":[]}`,
	} {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
			key, value, now); err != nil {
			t.Fatalf("insert setting %s: %v", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit fixture: %v", err)
	}

	dir := datalayout.ComposeDir(dataDir, fixtureID)
	mustWrite(t, filepath.Join(dir, "compose.yaml"), fmt.Sprintf(`services:
  app:
    image: demo:latest
    volumes:
      - %s/appdata:%s:rw
      - %s/other:/other
    environment:
      - DATA_DIR=%s/appdata
`, root, root, root, root))
	mustWrite(t, filepath.Join(dir, ".env"), fmt.Sprintf("DATA_DIR=%s/appdata\nTZ=Asia/Shanghai\n", root))
	mustWrite(t, filepath.Join(dir, "config.json"), fmt.Sprintf(`{"dataRoot":%q,"storageRoot":%q,"ports":{"web":8080},"mounts":[{"role":"data","hostPath":%q,"target":%q,"mode":"rw","type":"bind"}],"env":{"TZ":"Asia/Shanghai","PUID":"1000"}}`, appData, root+"/storage", appData, root))
	mustWrite(t, filepath.Join(dir, "metadata.json"), fmt.Sprintf(`{"instanceId":%q,"mounts":[{"name":"data","type":"bind","hostPath":%q,"target":%q,"mode":"rw"}]}`, fixtureID, appData, root))
	// A rollback snapshot subdirectory carries the same project files and must
	// be rewritten as well (design: 及其回滚快照子目录).
	mustWrite(t, filepath.Join(dir, "rollback", "20260101T000000Z", "compose.yaml"), fmt.Sprintf("services:\n  app:\n    volumes:\n      - %s/appdata:%s:rw\n", root, root))
	// The pinned package holds template variables and must not change.
	mustWrite(t, filepath.Join(dir, ".template", "app.yaml"), fmt.Sprintf("data:\n  path: %s/appdata\n", root))
	// Files outside compose/ (backups, task logs) are historical and stay.
	mustWrite(t, filepath.Join(dataDir, "backups", "snap", "manifest.json"), fmt.Sprintf(`{"hostPath":%q}`, appData))
	mustWrite(t, filepath.Join(dataDir, "tasks", "task.log"), "old path "+appData+"\n")
	return st
}

// writeFixture is writeFixtureAt in a fresh t.TempDir, for one-shot tests.
func writeFixture(t *testing.T, template []byte, root string) (*store.Store, string) {
	t.Helper()
	dataDir := t.TempDir()
	return writeFixtureAt(t, template, dataDir, root), dataDir
}

// iterationRoot creates the scratch directory for one property iteration. The
// data directory and backup directories live below it, so one removal releases
// everything while snapshots of the data directory stay unaffected.
func iterationRoot(t *testing.T, scratch string) string {
	t.Helper()
	dir, err := os.MkdirTemp(scratch, "iter-")
	if err != nil {
		t.Fatalf("create iteration dir: %v", err)
	}
	return dir
}

// finishIteration closes the fixture store and removes its scratch root so a
// 200-iteration run does not keep every data directory until test cleanup.
func finishIteration(t *testing.T, st *store.Store, root string) {
	t.Helper()
	if err := st.Close(); err != nil {
		t.Errorf("close store: %v", err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Errorf("remove %s: %v", root, err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

type dbSnapshot struct {
	instances []string
	mounts    []string
	settings  []string
}

func snapshotDB(t *testing.T, db *sql.DB) dbSnapshot {
	t.Helper()
	var snap dbSnapshot
	rows, err := db.Query("SELECT id, compose_dir, desired_json FROM instances ORDER BY seq")
	if err != nil {
		t.Fatalf("query instances: %v", err)
	}
	for rows.Next() {
		var id, dir, desired string
		if err := rows.Scan(&id, &dir, &desired); err != nil {
			t.Fatalf("scan instance: %v", err)
		}
		snap.instances = append(snap.instances, fmt.Sprintf("%s|%s|%s", id, dir, desired))
	}
	rows.Close()
	rows, err = db.Query("SELECT instance_id, role, host_path FROM instance_mounts ORDER BY instance_id, role")
	if err != nil {
		t.Fatalf("query mounts: %v", err)
	}
	for rows.Next() {
		var id, role, path string
		if err := rows.Scan(&id, &role, &path); err != nil {
			t.Fatalf("scan mount: %v", err)
		}
		snap.mounts = append(snap.mounts, id+"|"+role+"|"+path)
	}
	rows.Close()
	rows, err = db.Query("SELECT key, value FROM settings ORDER BY key")
	if err != nil {
		t.Fatalf("query settings: %v", err)
	}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			t.Fatalf("scan setting: %v", err)
		}
		snap.settings = append(snap.settings, key+"|"+value)
	}
	rows.Close()
	return snap
}

func (s dbSnapshot) equal(other dbSnapshot) bool {
	return reflect.DeepEqual(s.instances, other.instances) &&
		reflect.DeepEqual(s.mounts, other.mounts) &&
		reflect.DeepEqual(s.settings, other.settings)
}

// snapshotFiles records every regular file under dataDir except the database
// (compared through SQL, its bytes move with WAL checkpoints) and the
// migration/ bookkeeping directory.
func snapshotFiles(t *testing.T, dataDir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dataDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dataDir, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if rel == "migration" || rel == "catalog" {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if strings.HasPrefix(rel, "panel.db") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dataDir, err)
	}
	return files
}

func TestNewRuleValidation(t *testing.T) {
	bad := [][2]string{
		{"relative", "/data"},
		{"/data", "relative"},
		{"/data", "/data"},
		{"/data", "/data/new"},
		{"/data/new", "/data"},
		{"/", "/data"},
	}
	for _, pair := range bad {
		if _, err := NewRule(pair[0], pair[1]); err == nil {
			t.Errorf("NewRule(%q, %q) succeeded, want error", pair[0], pair[1])
		}
	}
	if _, err := NewRule("/data", "/mnt/data"); err != nil {
		t.Errorf("NewRule valid: %v", err)
	}
}

func TestRewriteTextBoundaries(t *testing.T) {
	rule, err := NewRule("/data", "/mnt/data")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		in      string
		want    string
		changed int
	}{
		{"DATA_DIR=/data/app\n", "DATA_DIR=/mnt/data/app\n", 1},
		{`"/data"`, `"/mnt/data"`, 1},
		{"a,/data,b", "a,/mnt/data,b", 1},
		{"/database\n", "/database\n", 0},
		{"/data2/x", "/data2/x", 0},
		{"x/data", "x/data", 0},
	}
	for _, c := range cases {
		got, n := rule.RewriteText(c.in)
		if got != c.want || n != c.changed {
			t.Errorf("RewriteText(%q) = %q, %d; want %q, %d", c.in, got, n, c.want, c.changed)
		}
	}
}

// Feature: docker-and-native-linux-install, Property 15: 路径改写往返
//
// For any valid data directory content and independent absolute roots A and B
// (with no original record below B), migrating A -> B and then B -> A leaves
// every database row and every file byte-identical.
func TestRewriteRoundTripProperty(t *testing.T) {
	template := panelDBTemplate(t)
	scratch := t.TempDir()

	property := func(a, b string) bool {
		iter := iterationRoot(t, scratch)
		dataDir := filepath.Join(iter, "data")
		st := writeFixtureAt(t, template, dataDir, a)
		defer finishIteration(t, st, iter)
		before := snapshotDB(t, st.DB())
		filesBefore := snapshotFiles(t, dataDir)

		forward, err := NewRule(a, b)
		if err != nil {
			t.Logf("NewRule(%q,%q): %v", a, b, err)
			return false
		}
		if _, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: forward, BackupDir: filepath.Join(iter, "backup-forward")}); err != nil {
			t.Logf("forward: %v", err)
			return false
		}
		// Forward migration must leave the container side (volume target and
		// mounts[].target) at the old prefix A.
		composePath := filepath.Join(dataDir, "compose", fixtureID, "compose.yaml")
		if compose, err := os.ReadFile(composePath); err != nil ||
			!strings.Contains(string(compose), ":"+a+":rw") || strings.Contains(string(compose), ":"+b+":rw") {
			t.Logf("forward compose target not preserved: %q %v", compose, err)
			return false
		}
		configPath := filepath.Join(dataDir, "compose", fixtureID, "config.json")
		if config, err := os.ReadFile(configPath); err != nil ||
			!strings.Contains(string(config), fmt.Sprintf(`"target":%q`, a)) {
			t.Logf("forward config target not preserved: %q %v", config, err)
			return false
		}
		back, err := NewRule(b, a)
		if err != nil {
			t.Logf("NewRule back: %v", err)
			return false
		}
		if _, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: back, BackupDir: filepath.Join(iter, "backup-back")}); err != nil {
			t.Logf("back: %v", err)
			return false
		}

		after := snapshotDB(t, st.DB())
		if !before.equal(after) {
			t.Logf("database differs after round trip:\nbefore=%v\nafter=%v", before, after)
			return false
		}
		filesAfter := snapshotFiles(t, dataDir)
		if !reflect.DeepEqual(filesBefore, filesAfter) {
			for name, content := range filesBefore {
				if filesAfter[name] != content {
					t.Logf("file %s differs: %q != %q", name, content, filesAfter[name])
				}
			}
			return false
		}
		return true
	}

	config := &quick.Config{
		MaxCount: 200,
		Values: func(values []reflect.Value, rnd *rand.Rand) {
			a := randomRoot(rnd)
			b := randomRoot(rnd)
			for a == b {
				b = randomRoot(rnd)
			}
			values[0] = reflect.ValueOf(a)
			values[1] = reflect.ValueOf(b)
		},
	}
	if err := quick.Check(property, config); err != nil {
		t.Fatal(err)
	}
}

// writeScopeFixture stores three instances whose paths are (1) below root,
// (2) under a different prefix and (3) a string-prefix sibling such as
// /data2, which must not be treated as a child of /data.
func writeScopeFixture(t *testing.T, template []byte, dataDir, root string) (st *store.Store, other string, sibling string) {
	t.Helper()
	st = openPanelDB(t, template, dataDir)
	ctx := context.Background()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	other = "/opt/elsewhere"
	sibling = root + "2"
	entries := []struct {
		id   string
		base string
	}{
		{fixtureID, root},
		{"inst_other", other},
		{"inst_sibling", sibling},
	}
	// One transaction keeps the fixture cheap under -race.
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin fixture transaction: %v", err)
	}
	for _, entry := range entries {
		desired := fmt.Sprintf(`{"mounts":[{"name":"data","type":"bind","hostPath":%q,"target":%q,"mode":"rw"}]}`, entry.base+"/appdata", entry.base)
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO instances (id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			entry.id, "demo", "1.0.0", entry.id, "", "running", desired,
			filepath.Join(entry.base, "compose", entry.id), now, now); err != nil {
			t.Fatalf("insert %s: %v", entry.id, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
			entry.id, "data", entry.base+"/appdata", "/data", "rw", ""); err != nil {
			t.Fatalf("insert mount %s: %v", entry.id, err)
		}
	}
	settings := fmt.Sprintf(`{"roots":[{"path":%q},{"path":%q},{"path":%q}]}`,
		root+"/files", other+"/files", sibling+"/files")
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
		"settings.files", settings, now); err != nil {
		t.Fatalf("set settings.files: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit fixture: %v", err)
	}
	for _, entry := range entries {
		dir := datalayout.ComposeDir(dataDir, entry.id)
		// The container target equals the old host prefix, so a text rewrite
		// that also touches the target is observable.
		mustWrite(t, filepath.Join(dir, "compose.yaml"), fmt.Sprintf("services:\n  app:\n    volumes:\n      - %s/appdata:%s:rw\n", entry.base, entry.base))
		mustWrite(t, filepath.Join(dir, ".env"), fmt.Sprintf("DATA_DIR=%s/appdata\n", entry.base))
	}
	return st, other, sibling
}

// Feature: docker-and-native-linux-install, Property 16: 路径改写的幂等性与作用范围
//
// Rewriting A -> B changes exactly the paths below A; paths under another
// prefix and string-prefix siblings such as A+"2" stay untouched, and running
// the same rewrite again reports no changes.
func TestRewriteScopeAndIdempotencyProperty(t *testing.T) {
	template := panelDBTemplate(t)
	scratch := t.TempDir()

	property := func(root, target string) bool {
		iter := iterationRoot(t, scratch)
		dataDir := filepath.Join(iter, "data")
		st, other, sibling := writeScopeFixture(t, template, dataDir, root)
		defer finishIteration(t, st, iter)
		rule, err := NewRule(root, target)
		if err != nil {
			t.Logf("NewRule: %v", err)
			return false
		}
		result, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: filepath.Join(iter, "backup-first")})
		if err != nil {
			t.Logf("Run: %v", err)
			return false
		}
		if !result.Changed {
			t.Log("expected changes")
			return false
		}

		// Under root: rewritten. Other prefix and sibling: untouched.
		var dir, desired string
		if err := st.DB().QueryRow("SELECT compose_dir, desired_json FROM instances WHERE id = ?", fixtureID).Scan(&dir, &desired); err != nil {
			t.Logf("query: %v", err)
			return false
		}
		if dir != filepath.Join(target, "compose", fixtureID) {
			t.Logf("compose_dir = %q", dir)
			return false
		}
		if !strings.Contains(desired, target+"/appdata") {
			t.Logf("desired = %q", desired)
			return false
		}
		// The container side of desired_json must keep the old prefix.
		if !strings.Contains(desired, fmt.Sprintf(`"target":%q`, root)) {
			t.Logf("desired target rewritten: %q", desired)
			return false
		}
		if data, err := os.ReadFile(filepath.Join(dataDir, "compose", fixtureID, "compose.yaml")); err != nil ||
			!strings.Contains(string(data), target+"/appdata:"+root+":rw") ||
			strings.Contains(string(data), ":"+target+":rw") {
			t.Logf("compose host/target mismatch: %q %v", data, err)
			return false
		}
		for _, id := range []string{"inst_other", "inst_sibling"} {
			var gotDir, gotDesired string
			if err := st.DB().QueryRow("SELECT compose_dir, desired_json FROM instances WHERE id = ?", id).Scan(&gotDir, &gotDesired); err != nil {
				t.Logf("query %s: %v", id, err)
				return false
			}
			wantBase := other
			if id == "inst_sibling" {
				wantBase = sibling
			}
			if gotDir != filepath.Join(wantBase, "compose", id) || !strings.Contains(gotDesired, wantBase+"/appdata") {
				t.Logf("%s changed unexpectedly: %q %q", id, gotDir, gotDesired)
				return false
			}
		}
		if data, err := os.ReadFile(filepath.Join(dataDir, "compose", fixtureID, ".env")); err != nil || !strings.Contains(string(data), "DATA_DIR="+target+"/appdata") {
			t.Logf("under-root file not rewritten: %q %v", data, err)
			return false
		}
		if data, err := os.ReadFile(filepath.Join(dataDir, "compose", "inst_sibling", ".env")); err != nil || !strings.Contains(string(data), sibling+"/appdata") {
			t.Logf("sibling file changed: %q %v", data, err)
			return false
		}
		if data, err := os.ReadFile(filepath.Join(dataDir, "compose", "inst_other", "compose.yaml")); err != nil || !strings.Contains(string(data), other+"/appdata") {
			t.Logf("other file changed: %q %v", data, err)
			return false
		}

		afterFirst := snapshotDB(t, st.DB())
		filesAfterFirst := snapshotFiles(t, dataDir)
		second, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: filepath.Join(iter, "backup-second")})
		if err != nil {
			t.Logf("second Run: %v", err)
			return false
		}
		if second.Changed {
			t.Log("second Run reported changes, want idempotent no-op")
			return false
		}
		if !afterFirst.equal(snapshotDB(t, st.DB())) || !reflect.DeepEqual(filesAfterFirst, snapshotFiles(t, dataDir)) {
			t.Log("second Run modified data")
			return false
		}
		return true
	}

	config := &quick.Config{
		MaxCount: 200,
		Values: func(values []reflect.Value, rnd *rand.Rand) {
			root := randomRoot(rnd)
			target := randomRoot(rnd)
			for target == root || strings.HasPrefix(target, root) || strings.HasPrefix(root, target) {
				target = randomRoot(rnd)
			}
			values[0] = reflect.ValueOf(root)
			values[1] = reflect.ValueOf(target)
		},
	}
	if err := quick.Check(property, config); err != nil {
		t.Fatal(err)
	}
}

// failWriter fails the n-th write call and delegates every other call to the
// production atomic writer.
type failWriter struct {
	failAt int
	calls  int
}

func (w *failWriter) WriteFile(path string, data []byte, perm os.FileMode) error {
	w.calls++
	if w.calls == w.failAt {
		return errors.New("injected file write failure")
	}
	return WriteFileAtomic(path, data, perm)
}

// Feature: docker-and-native-linux-install, Property 17: 路径改写失败时不留下部分修改
//
// For every injected failure (any file write or the database commit) Run
// returns an error and panel.db rows and all files are identical to before.
func TestRewriteFailureAtomicityProperty(t *testing.T) {
	template := panelDBTemplate(t)
	scratch := t.TempDir()

	property := func(seed int64) bool {
		rnd := rand.New(rand.NewSource(seed))
		root := randomRoot(rnd)
		target := randomRoot(rnd)
		iter := iterationRoot(t, scratch)
		dataDir := filepath.Join(iter, "data")
		st := writeFixtureAt(t, template, dataDir, root)
		defer finishIteration(t, st, iter)
		rule, err := NewRule(root, target)
		if err != nil {
			t.Logf("NewRule: %v", err)
			return false
		}
		dry, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, DryRun: true})
		if err != nil {
			t.Logf("dry run: %v", err)
			return false
		}
		if dry.Files == 0 {
			t.Log("fixture has no files to rewrite")
			return false
		}
		// 1..Files fail a file write including path-map.json; the extra slot
		// injects a database failure through BeforeCommit.
		writeCalls := dry.Files + 1
		fault := rnd.Intn(writeCalls+1) + 1

		before := snapshotDB(t, st.DB())
		filesBefore := snapshotFiles(t, dataDir)
		opts := Options{DataDir: dataDir, Rule: rule, BackupDir: filepath.Join(iter, "backup")}
		if fault <= writeCalls {
			opts.WriteFile = (&failWriter{failAt: fault}).WriteFile
		} else {
			opts.BeforeCommit = func(context.Context, *sql.Tx) error {
				return errors.New("injected database failure")
			}
		}
		if _, err := Run(context.Background(), st.DB(), opts); err == nil {
			t.Logf("Run succeeded with fault %d/%d", fault, writeCalls)
			return false
		}
		if !before.equal(snapshotDB(t, st.DB())) {
			t.Logf("database changed after fault %d", fault)
			return false
		}
		filesAfter := snapshotFiles(t, dataDir)
		if !reflect.DeepEqual(filesBefore, filesAfter) {
			for name, content := range filesBefore {
				if filesAfter[name] != content {
					t.Logf("file %s changed after fault %d", name, fault)
				}
			}
			return false
		}
		if _, err := os.Stat(filepath.Join(dataDir, "migration", "path-map.json")); !errors.Is(err, os.ErrNotExist) {
			t.Logf("path-map.json left behind after fault %d", fault)
			return false
		}
		return true
	}

	config := &quick.Config{
		MaxCount: 200,
		Values: func(values []reflect.Value, rnd *rand.Rand) {
			values[0] = reflect.ValueOf(rnd.Int63())
		},
	}
	if err := quick.Check(property, config); err != nil {
		t.Fatal(err)
	}
}

func TestRewriteDesiredJSONPreservesKeyOrderAndTargets(t *testing.T) {
	rule, err := NewRule("/data", "/mnt/data")
	if err != nil {
		t.Fatal(err)
	}
	in := `{"z":1,"mounts":[{"hostPath":"/data/x","target":"/data","mode":"rw"}],"a":{"q":"/data2/y","b":"/data"}}`
	got, n := rewriteDesiredJSON(in, rule)
	want := `{"z":1,"mounts":[{"hostPath":"/mnt/data/x","target":"/data","mode":"rw"}],"a":{"q":"/data2/y","b":"/data"}}`
	if got != want || n != 1 {
		t.Fatalf("got %q (%d), want %q", got, n, want)
	}
	if !json.Valid([]byte(got)) {
		t.Fatalf("output is not JSON: %q", got)
	}
}

func TestRewriteDryRunMakesNoChanges(t *testing.T) {
	root := "/srv/alpha-test"
	st, dataDir := writeFixture(t, panelDBTemplate(t), root)
	defer st.Close()
	rule, _ := NewRule(root, "/srv/beta-test")
	before := snapshotDB(t, st.DB())
	filesBefore := snapshotFiles(t, dataDir)
	result, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !result.Changed || result.Instances == 0 || result.Files == 0 {
		t.Fatalf("dry run result = %+v", result)
	}
	if !before.equal(snapshotDB(t, st.DB())) || !reflect.DeepEqual(filesBefore, snapshotFiles(t, dataDir)) {
		t.Fatal("dry run modified data")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "migration")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("dry run created migration directory")
	}
}

func TestRewriteNoChangesIsNoop(t *testing.T) {
	root := "/srv/alpha-test"
	st, dataDir := writeFixture(t, panelDBTemplate(t), root)
	defer st.Close()
	rule, _ := NewRule("/srv/not-present", "/srv/other")
	result, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.Changed {
		t.Fatalf("expected no changes, got %+v", result)
	}
}

func TestPathMapAppends(t *testing.T) {
	root := "/srv/alpha-test"
	st, dataDir := writeFixture(t, panelDBTemplate(t), root)
	defer st.Close()
	first, _ := NewRule(root, "/srv/beta-test")
	second, _ := NewRule("/srv/beta-test", "/srv/gamma-test")
	for _, rule := range []Rule{first, second} {
		if _, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: t.TempDir()}); err != nil {
			t.Fatalf("Run %v: %v", rule, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dataDir, "migration", "path-map.json"))
	if err != nil {
		t.Fatalf("read path-map: %v", err)
	}
	var entries []pathMapEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatalf("decode path-map: %v", err)
	}
	if len(entries) != 2 || entries[0].From != first.From() || entries[0].To != first.To() ||
		entries[1].From != second.From() || entries[1].To != second.To() {
		t.Fatalf("entries = %+v", entries)
	}
	for _, entry := range entries {
		if _, err := time.Parse(time.RFC3339, entry.At); err != nil {
			t.Fatalf("bad time %q: %v", entry.At, err)
		}
	}
}

func TestTemplateAndBackupsUntouched(t *testing.T) {
	root := "/srv/alpha-test"
	st, dataDir := writeFixture(t, panelDBTemplate(t), root)
	defer st.Close()
	rule, _ := NewRule(root, "/srv/beta-test")
	if _, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: t.TempDir()}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	template, err := os.ReadFile(filepath.Join(dataDir, "compose", fixtureID, ".template", "app.yaml"))
	if err != nil || !strings.Contains(string(template), root+"/appdata") {
		t.Fatalf(".template changed: %q %v", template, err)
	}
	backupManifest, err := os.ReadFile(filepath.Join(dataDir, "backups", "snap", "manifest.json"))
	if err != nil || !strings.Contains(string(backupManifest), root+"/appdata") {
		t.Fatalf("backup manifest changed: %q %v", backupManifest, err)
	}
	log, err := os.ReadFile(filepath.Join(dataDir, "tasks", "task.log"))
	if err != nil || !strings.Contains(string(log), root+"/appdata") {
		t.Fatalf("task log changed: %q %v", log, err)
	}
}

func TestRewriteComposeRewritesHostSideOnly(t *testing.T) {
	rule, err := NewRule("/data", "/srv/1nas-data")
	if err != nil {
		t.Fatal(err)
	}
	in := `# keep this comment
services:
  app:
    image: demo:latest
    volumes:
      - /data/appdata/vaultwarden:/data:rw   # host:container:mode
      - "/data/x:/data"
      - /data/y:/config:ro
      - /data
      - named-volume:/data
      - type: bind
        source: /data/z
        target: /data
      - type: volume
        source: named
        target: /data
    env_file:
      - /data/env/app.env
`
	want := `# keep this comment
services:
  app:
    image: demo:latest
    volumes:
      - /srv/1nas-data/appdata/vaultwarden:/data:rw   # host:container:mode
      - "/srv/1nas-data/x:/data"
      - /srv/1nas-data/y:/config:ro
      - /data
      - named-volume:/data
      - type: bind
        source: /srv/1nas-data/z
        target: /data
      - type: volume
        source: named
        target: /data
    env_file:
      - /srv/1nas-data/env/app.env
`
	got, n := rewriteCompose(in, rule)
	if got != want {
		t.Fatalf("compose mismatch:\n got:\n%s\nwant:\n%s", got, want)
	}
	if n != 5 {
		t.Fatalf("rewrote %d values, want 5", n)
	}
	for _, bad := range []string{":/srv/1nas-data:rw", `"/srv/1nas-data"`, "target: /srv/1nas-data"} {
		if strings.Contains(got, bad) {
			t.Fatalf("container target was rewritten: %q in\n%s", bad, got)
		}
	}
}

func TestRewriteComposeIgnoredWhenNotCompose(t *testing.T) {
	rule, _ := NewRule("/data", "/srv/1nas-data")
	in := "not: [valid"
	if got, n := rewriteCompose(in, rule); got != in || n != 0 {
		t.Fatalf("invalid YAML changed: %q (%d)", got, n)
	}
}

func TestRewriteEnvFileValuesOnly(t *testing.T) {
	rule, err := NewRule("/data", "/srv/1nas-data")
	if err != nil {
		t.Fatal(err)
	}
	in := "# comment /data\nDATA_DIR=/data/appdata\nTZ=Asia/Shanghai\nexport OTHER=\"/data/other\"\nPUID=1000\nBROKEN_LINE\n\n"
	want := "# comment /data\nDATA_DIR=/srv/1nas-data/appdata\nTZ=Asia/Shanghai\nexport OTHER=\"/srv/1nas-data/other\"\nPUID=1000\nBROKEN_LINE\n\n"
	got, n := rewriteEnvFile(in, rule)
	if got != want || n != 2 {
		t.Fatalf("got %q (%d), want %q (2)", got, n, want)
	}
}

func TestRewriteConfigAndMetadataJSONFields(t *testing.T) {
	rule, err := NewRule("/data", "/srv/1nas-data")
	if err != nil {
		t.Fatal(err)
	}
	configIn := `{"version":1,"dataRoot":"/data","storageRoot":"/data/storage","mounts":[{"role":"data","hostPath":"/data/appdata/app","target":"/data","mode":"rw","type":"bind"}],"env":{"DATA_DIR":"/data/container"},"extraEnv":{"SOME_PATH":"/data/inside"}}`
	configWant := `{"version":1,"dataRoot":"/srv/1nas-data","storageRoot":"/srv/1nas-data/storage","mounts":[{"role":"data","hostPath":"/srv/1nas-data/appdata/app","target":"/data","mode":"rw","type":"bind"}],"env":{"DATA_DIR":"/data/container"},"extraEnv":{"SOME_PATH":"/data/inside"}}`
	if got, n := rewriteConfigJSON(configIn, rule); got != configWant || n != 3 {
		t.Fatalf("config got %q (%d), want %q (3)", got, n, configWant)
	}
	metadataIn := `{"instanceId":"inst_x","mounts":[{"name":"data","type":"bind","hostPath":"/data/appdata/app","target":"/data","mode":"rw"}],"ports":[{"name":"web","hostPort":8080,"containerPort":80}]}`
	metadataWant := `{"instanceId":"inst_x","mounts":[{"name":"data","type":"bind","hostPath":"/srv/1nas-data/appdata/app","target":"/data","mode":"rw"}],"ports":[{"name":"web","hostPort":8080,"containerPort":80}]}`
	if got, n := rewriteMetadataJSON(metadataIn, rule); got != metadataWant || n != 1 {
		t.Fatalf("metadata got %q (%d), want %q (1)", got, n, metadataWant)
	}
}

func TestRewriteJSONPreservesFormatting(t *testing.T) {
	rule, err := NewRule("/data", "/srv/1nas-data")
	if err != nil {
		t.Fatal(err)
	}
	in := "{\n  \"dataRoot\": \"/data\",\n  \"mounts\": [\n    {\n      \"hostPath\": \"/data/app\",\n      \"target\": \"/data\"\n    }\n  ]\n}\n"
	want := "{\n  \"dataRoot\": \"/srv/1nas-data\",\n  \"mounts\": [\n    {\n      \"hostPath\": \"/srv/1nas-data/app\",\n      \"target\": \"/data\"\n    }\n  ]\n}\n"
	if got, n := rewriteConfigJSON(in, rule); got != want || n != 2 {
		t.Fatalf("got %q (%d), want %q (2)", got, n, want)
	}
}

func TestRewriteSettingsWhitelist(t *testing.T) {
	rule, err := NewRule("/data", "/srv/1nas-data")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		key     string
		in      string
		want    string
		changed int
	}{
		{"data_root", "/data", "/srv/1nas-data", 1},
		{"data_root_mounted", "/data", "/srv/1nas-data", 1},
		{"backup_dir", "/data/backups", "/srv/1nas-data/backups", 1},
		{"backup_dir_mounted", "/data/backups", "/srv/1nas-data/backups", 1},
		{"storage_root", "/data/storage", "/srv/1nas-data/storage", 1},
		{"settings.files", `{"roots":[{"id":"r1","label":"文件","path":"/data/files","mode":"rw"}]}`, `{"roots":[{"id":"r1","label":"文件","path":"/srv/1nas-data/files","mode":"rw"}]}`, 1},
		// Settings without host paths are not rewritten even when a string
		// happens to contain the old prefix.
		{"settings.updates", `{"enabled":false,"mirrors":["/data/mirror"]}`, `{"enabled":false,"mirrors":["/data/mirror"]}`, 0},
		{"settings.security", `{"autoLockMinutes":15,"requireAuth":true}`, `{"autoLockMinutes":15,"requireAuth":true}`, 0},
	}
	for _, c := range cases {
		got, n := rewriteSettingValue(c.key, c.in, rule)
		if got != c.want || n != c.changed {
			t.Errorf("%s: got %q (%d), want %q (%d)", c.key, got, n, c.want, c.changed)
		}
	}
}

// TestLegacyDockerCatalogMigrationKeepsContainerPaths renders a real built-in
// app (vaultwarden mounts its data at container path /data) with the legacy
// Docker host prefix /data, then migrates /data -> /srv/1nas-data. Host sides
// change; the container target stays /data in compose.yaml, config.json,
// metadata.json and desired_json.
func TestLegacyDockerCatalogMigrationKeepsContainerPaths(t *testing.T) {
	catalogDir := filepath.Join("..", "..", "catalog")
	loaded, err := catalog.LoadDir(catalogDir)
	if err != nil {
		t.Fatalf("catalog.LoadDir: %v", err)
	}
	app, ok := loaded.App("vaultwarden")
	if !ok {
		t.Fatal("catalog is missing vaultwarden")
	}
	plan, err := renderer.RenderDir(&app, filepath.Join(catalogDir, "apps", "vaultwarden"), renderer.Params{
		InstanceID:   "inst_vault",
		InstanceName: "vaultwarden",
		DataRoot:     "/data",
		HostIP:       "127.0.0.1",
		TZ:           "Asia/Shanghai",
		Env:          map[string]string{"ADMIN_TOKEN": "SuperSecret0123456789"},
	})
	if err != nil {
		t.Fatalf("RenderDir: %v", err)
	}
	var hostMount, target string
	for _, mount := range plan.Mounts {
		if mount.Target == "/data" {
			hostMount, target = mount.HostPath, mount.Target
		}
	}
	if hostMount != "/data/appdata/vaultwarden" || target != "/data" {
		t.Fatalf("unexpected vaultwarden mount: host=%q target=%q", hostMount, target)
	}
	if !strings.Contains(plan.Compose, ":/data:rw") {
		t.Fatalf("rendered compose does not mount at /data:\n%s", plan.Compose)
	}

	const instanceID = "inst_vault"
	template := panelDBTemplate(t)
	dataDir := t.TempDir()
	st := openPanelDB(t, template, dataDir)
	desiredBody, err := json.Marshal(map[string]any{"appId": "vaultwarden", "mounts": plan.Mounts})
	if err != nil {
		t.Fatalf("marshal desired: %v", err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := st.DB().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.ExecContext(context.Background(),
		"INSERT INTO instances (id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		instanceID, "vaultwarden", app.Version, "vaultwarden", "", "running", string(desiredBody),
		filepath.Join("/data", "compose", instanceID), now, now); err != nil {
		t.Fatalf("insert instance: %v", err)
	}
	if _, err := tx.ExecContext(context.Background(),
		"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
		instanceID, "data", hostMount, target, "rw", ""); err != nil {
		t.Fatalf("insert mount: %v", err)
	}
	for key, value := range map[string]string{
		"data_root":      "/data",
		"backup_dir":     "/data/backups",
		"settings.files": `{"roots":[{"id":"r1","label":"文件","path":"/data/files","mode":"rw"}]}`,
	} {
		if _, err := tx.ExecContext(context.Background(),
			"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
			key, value, now); err != nil {
			t.Fatalf("insert setting %s: %v", key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	dir := datalayout.ComposeDir(dataDir, instanceID)
	mustWrite(t, filepath.Join(dir, "compose.yaml"), plan.Compose)
	envLines := make([]string, 0, len(plan.Env)+1)
	for key, value := range plan.Env {
		envLines = append(envLines, key+"="+value)
	}
	envLines = append(envLines, "DATA_DIR="+hostMount)
	mustWrite(t, filepath.Join(dir, ".env"), strings.Join(envLines, "\n")+"\n")
	configMounts := []map[string]any{{
		"role": "data", "hostPath": hostMount, "target": target, "mode": "rw", "type": "bind",
	}}
	configBody, err := json.MarshalIndent(map[string]any{
		"version":     1,
		"instanceId":  instanceID,
		"appId":       "vaultwarden",
		"dataRoot":    "/data",
		"storageRoot": "/data/storage",
		"mounts":      configMounts,
		"env":         plan.Env,
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	mustWrite(t, filepath.Join(dir, "config.json"), string(configBody))
	metadataBody, err := json.MarshalIndent(map[string]any{
		"instanceId": instanceID,
		"appId":      "vaultwarden",
		"mounts":     plan.Mounts,
		"ports":      plan.Ports,
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	mustWrite(t, filepath.Join(dir, "metadata.json"), string(metadataBody))

	rule, err := NewRule("/data", "/srv/1nas-data")
	if err != nil {
		t.Fatal(err)
	}
	result, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: t.TempDir()})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !result.Changed || result.Files == 0 {
		t.Fatalf("result = %+v", result)
	}

	compose, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose: %v", err)
	}
	if !strings.Contains(string(compose), "/srv/1nas-data/appdata/vaultwarden:/data:rw") {
		t.Fatalf("host side not rewritten:\n%s", compose)
	}
	if strings.Contains(string(compose), ":/srv/1nas-data:rw") || strings.Contains(string(compose), `"/srv/1nas-data"`) {
		t.Fatalf("container target corrupted:\n%s", compose)
	}

	config, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var configDoc struct {
		DataRoot string `json:"dataRoot"`
		Mounts   []struct {
			HostPath string `json:"hostPath"`
			Target   string `json:"target"`
		} `json:"mounts"`
	}
	if err := json.Unmarshal(config, &configDoc); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if configDoc.DataRoot != "/srv/1nas-data" || configDoc.Mounts[0].HostPath != "/srv/1nas-data/appdata/vaultwarden" || configDoc.Mounts[0].Target != "/data" {
		t.Fatalf("config after rewrite = %+v\n%s", configDoc, config)
	}

	metadata, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	var metadataDoc struct {
		Mounts []struct {
			HostPath string `json:"hostPath"`
			Target   string `json:"target"`
		} `json:"mounts"`
	}
	if err := json.Unmarshal(metadata, &metadataDoc); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	if metadataDoc.Mounts[0].HostPath != "/srv/1nas-data/appdata/vaultwarden" || metadataDoc.Mounts[0].Target != "/data" {
		t.Fatalf("metadata after rewrite = %+v\n%s", metadataDoc, metadata)
	}

	var desired string
	if err := st.DB().QueryRow("SELECT desired_json FROM instances WHERE id = ?", instanceID).Scan(&desired); err != nil {
		t.Fatalf("query desired: %v", err)
	}
	var desiredDoc struct {
		Mounts []struct {
			HostPath string `json:"hostPath"`
			Target   string `json:"target"`
		} `json:"mounts"`
	}
	if err := json.Unmarshal([]byte(desired), &desiredDoc); err != nil {
		t.Fatalf("decode desired: %v", err)
	}
	if desiredDoc.Mounts[0].HostPath != "/srv/1nas-data/appdata/vaultwarden" || desiredDoc.Mounts[0].Target != "/data" {
		t.Fatalf("desired after rewrite = %s", desired)
	}

	env, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	if !strings.Contains(string(env), "DATA_DIR=/srv/1nas-data/appdata/vaultwarden") {
		t.Fatalf(".env value not rewritten:\n%s", env)
	}

	var dataRoot, backupDir, files string
	for key, target := range map[string]*string{"data_root": &dataRoot, "backup_dir": &backupDir, "settings.files": &files} {
		if err := st.DB().QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(target); err != nil {
			t.Fatalf("query setting %s: %v", key, err)
		}
	}
	if dataRoot != "/srv/1nas-data" || backupDir != "/srv/1nas-data/backups" {
		t.Fatalf("settings after rewrite: data_root=%q backup_dir=%q", dataRoot, backupDir)
	}
	if !strings.Contains(files, `"path":"/srv/1nas-data/files"`) {
		t.Fatalf("settings.files after rewrite = %q", files)
	}

	second, err := Run(context.Background(), st.DB(), Options{DataDir: dataDir, Rule: rule, BackupDir: t.TempDir()})
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if second.Changed {
		t.Fatalf("second Run changed data: %+v", second)
	}
}
