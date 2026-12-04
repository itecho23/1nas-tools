package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type fixture struct {
	svc           *Service
	compose, data string
	sources       []Source
	targets       map[string]string
	clock         time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	f := &fixture{compose: filepath.Join(base, "compose", "inst_a"), data: filepath.Join(base, "appdata", "app"), clock: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	f.svc = &Service{Root: filepath.Join(base, "backups"), Now: func() time.Time { f.clock = f.clock.Add(time.Second); return f.clock }}
	writeTree(t, f.compose, map[string]string{"compose.yaml": "image: app:1\n", ".env": "A=1\n", ".template/app.yaml": "version: 1\n"})
	writeTree(t, f.data, map[string]string{"db.sqlite": "v1-data", "nested/conf.ini": "x=1"})
	if err := os.Symlink("db.sqlite", filepath.Join(f.data, "current")); err != nil {
		t.Fatal(err)
	}
	f.sources = []Source{{Name: "compose", Path: f.compose}, {Name: "mount:config", HostPath: "/appdata/app", Path: f.data}, {Name: "mount:empty", Path: filepath.Join(base, "never-created")}}
	f.targets = map[string]string{"compose": f.compose, "mount:config": f.data, "mount:empty": filepath.Join(base, "never-created")}
	return f
}

func (f *fixture) create(t *testing.T) *Manifest {
	t.Helper()
	manifest, err := f.svc.Create(context.Background(), CreateParams{InstanceID: "inst_a", AppID: "app", AppVersion: "1.0", Reason: "update", Sources: f.sources})
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestCreateVerifyRestore(t *testing.T) {
	f := newFixture(t)
	manifest := f.create(t)
	if len(manifest.Files) != 5 || manifest.ArchiveSHA256 == "" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if err := f.svc.Verify(manifest); err != nil {
		t.Fatalf("Verify: %v", err)
	}

	// The "update" breaks things: new files, changed data, removed files.
	writeTree(t, f.compose, map[string]string{"compose.yaml": "image: app:2\n", "extra.txt": "new"})
	writeTree(t, f.data, map[string]string{"db.sqlite": "v2-migrated"})
	if err := os.RemoveAll(filepath.Join(f.data, "nested")); err != nil {
		t.Fatal(err)
	}

	if err := f.svc.Restore(context.Background(), manifest, f.targets); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := readFile(t, filepath.Join(f.compose, "compose.yaml")); got != "image: app:1\n" {
		t.Fatalf("compose.yaml = %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.compose, "extra.txt")); !os.IsNotExist(err) {
		t.Fatal("files created after the backup must be gone")
	}
	if got := readFile(t, filepath.Join(f.data, "db.sqlite")); got != "v1-data" {
		t.Fatalf("db = %q", got)
	}
	if got := readFile(t, filepath.Join(f.data, "nested", "conf.ini")); got != "x=1" {
		t.Fatalf("nested = %q", got)
	}
	if link, err := os.Readlink(filepath.Join(f.data, "current")); err != nil || link != "db.sqlite" {
		t.Fatalf("symlink = %q %v", link, err)
	}
	if got := readFile(t, filepath.Join(f.compose, ".template", "app.yaml")); got != "version: 1\n" {
		t.Fatalf("pinned template = %q", got)
	}
	if info, err := os.Stat(f.targets["mount:empty"]); err != nil || !info.IsDir() {
		t.Fatalf("empty source must be restored as an empty directory: %v", err)
	}
	// No staging or previous directories are left behind.
	entries, _ := os.ReadDir(filepath.Dir(f.data))
	if len(entries) != 1 {
		t.Fatalf("leftovers next to the data dir: %v", entries)
	}
}

func TestRestoreRejectsCorruptedBackup(t *testing.T) {
	cases := map[string]func(t *testing.T, f *fixture, m *Manifest){
		"archive bytes": func(t *testing.T, f *fixture, m *Manifest) {
			path := filepath.Join(f.svc.Root, "inst_a", m.ID, archiveName)
			data, _ := os.ReadFile(path)
			data[len(data)/2] ^= 0xff
			_ = os.WriteFile(path, data, 0o640)
		},
		"file checksum in manifest": func(t *testing.T, f *fixture, m *Manifest) {
			m.Files[0].SHA256 = "00" + m.Files[0].SHA256[2:]
		},
		"missing archive": func(t *testing.T, f *fixture, m *Manifest) {
			_ = os.Remove(filepath.Join(f.svc.Root, "inst_a", m.ID, archiveName))
		},
	}
	for name, corrupt := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			manifest := f.create(t)
			writeTree(t, f.data, map[string]string{"db.sqlite": "current"})
			corrupt(t, f, manifest)
			err := f.svc.Restore(context.Background(), manifest, f.targets)
			if !errors.Is(err, ErrCorrupted) {
				t.Fatalf("Restore = %v, want ErrCorrupted", err)
			}
			if got := readFile(t, filepath.Join(f.data, "db.sqlite")); got != "current" {
				t.Fatalf("a rejected restore must not touch data: %q", got)
			}
		})
	}
}

func TestListGetPrune(t *testing.T) {
	f := newFixture(t)
	var ids []string
	for i := 0; i < 4; i++ {
		ids = append(ids, f.create(t).ID)
	}
	list, err := f.svc.List("inst_a")
	if err != nil || len(list) != 4 || list[0].ID != ids[3] {
		t.Fatalf("List = %d %v", len(list), err)
	}
	if _, err := f.svc.Get("inst_a", "../../etc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get traversal = %v", err)
	}
	removed, err := f.svc.Prune("inst_a", 2, ids[0])
	if err != nil || removed != 1 {
		t.Fatalf("Prune = %d %v", removed, err)
	}
	list, _ = f.svc.List("inst_a")
	if len(list) != 3 || list[2].ID != ids[0] {
		t.Fatalf("after prune: %+v", list)
	}
	if _, err := f.svc.List("../x"); err == nil {
		t.Fatal("invalid instance id must be rejected")
	}
	body, _ := json.Marshal(list[0])
	if json.Valid(body) && string(body) != "" {
		var back Manifest
		_ = json.Unmarshal(body, &back)
		if back.Sources[1].HostPath != "/appdata/app" || back.Sources[1].Path != "" {
			t.Fatalf("source paths in manifest = %+v", back.Sources[1])
		}
	}
}

func TestRestoreSourcesAndDelete(t *testing.T) {
	root := t.TempDir()
	composeDir := filepath.Join(t.TempDir(), "compose")
	dataDir := filepath.Join(t.TempDir(), "data")
	for dir, file := range map[string]string{composeDir: "compose.yaml", dataDir: "app.db"} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file), []byte("v1"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{Root: root}
	manifest, err := svc.Create(t.Context(), CreateParams{InstanceID: "inst_1", AppID: "app", Sources: []Source{
		{Name: "compose", Path: composeDir},
		{Name: "mount:data", Path: dataDir},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for dir, file := range map[string]string{composeDir: "compose.yaml", dataDir: "app.db"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("v2"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RestoreSources(t.Context(), manifest, map[string]string{}); err == nil {
		t.Fatal("restore without a selected source succeeded")
	}
	if err := svc.RestoreSources(t.Context(), manifest, map[string]string{"mount:data": dataDir}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dataDir, "app.db")); string(data) != "v1" {
		t.Fatalf("data not restored: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(composeDir, "compose.yaml")); string(data) != "v2" {
		t.Fatalf("unselected source was touched: %q", data)
	}
	archive, err := svc.ArchivePath(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(archive); err != nil || info.Size() != manifest.ArchiveSize {
		t.Fatalf("archive path = %s %v", archive, err)
	}
	if err := svc.Delete("inst_1", "../etc"); err != ErrNotFound {
		t.Fatalf("delete traversal = %v", err)
	}
	if err := svc.Delete("inst_1", manifest.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete("inst_1", manifest.ID); err != ErrNotFound {
		t.Fatalf("second delete = %v", err)
	}
	if list, _ := svc.List("inst_1"); len(list) != 0 {
		t.Fatalf("list after delete = %+v", list)
	}
}
