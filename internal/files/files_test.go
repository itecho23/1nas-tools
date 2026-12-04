package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/settings"
)

type testFiles struct {
	service *Service
	rootA   string
	rootB   string
	roots   []settings.Root
}

func newTestFiles(t *testing.T, limit int64, roB bool) *testFiles {
	t.Helper()
	rootA := filepath.Join(t.TempDir(), "root-a")
	rootB := filepath.Join(t.TempDir(), "root-b")
	for _, dir := range []string{rootA, rootB} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	roots := []settings.Root{
		{ID: "a", Label: "A", Path: "/root-a", Mode: settings.ModeReadWrite, MountedPath: rootA},
		{ID: "b", Label: "B", Path: "/root-b", Mode: settings.ModeReadWrite, MountedPath: rootB},
	}
	if roB {
		roots[1].Mode = settings.ModeReadOnly
	}
	service, err := New(Options{
		Roots:          func(context.Context) ([]settings.Root, error) { return roots, nil },
		MaxUploadBytes: limit,
	})
	if err != nil {
		t.Fatalf("files.New: %v", err)
	}
	return &testFiles{service: service, rootA: rootA, rootB: rootB, roots: roots}
}

func TestListUploadDownloadMkdir(t *testing.T) {
	env := newTestFiles(t, 1<<20, false)
	ctx := context.Background()
	if _, err := env.service.Mkdir(ctx, "a", "docs"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := env.service.Mkdir(ctx, "a", "multi/level/dir"); err != nil {
		t.Fatalf("Mkdir nested: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.rootA, "multi", "level", "dir")); err != nil {
		t.Fatalf("nested dir missing: %v", err)
	}
	entry, err := env.service.Upload(ctx, "a", "docs", "hello.txt", strings.NewReader("hello world"), false)
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if entry.Name != "hello.txt" || entry.Path != "docs/hello.txt" || entry.Size != 11 || entry.Type != "file" {
		t.Fatalf("upload entry = %+v", entry)
	}
	list, err := env.service.List(ctx, "a", "")
	if err != nil {
		t.Fatalf("List root: %v", err)
	}
	if list.Total != 2 || list.Entries[0].Name != "docs" || !list.Entries[0].IsDir || list.Entries[1].Name != "multi" {
		t.Fatalf("root list = %+v", list)
	}
	list, err = env.service.List(ctx, "a", "docs")
	if err != nil {
		t.Fatalf("List docs: %v", err)
	}
	if len(list.Entries) != 1 || list.Entries[0].Path != "docs/hello.txt" {
		t.Fatalf("docs list = %+v", list)
	}
	stat, err := env.service.Stat(ctx, "a", "docs/hello.txt")
	if err != nil || stat.Size != 11 {
		t.Fatalf("Stat = %+v, %v", stat, err)
	}
	file, info, err := env.service.Open(ctx, "a", "docs/hello.txt")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer file.Close()
	if info.Name() != "hello.txt" {
		t.Fatalf("open info = %+v", info)
	}
	buffer := make([]byte, 64)
	n, _ := file.Read(buffer)
	if string(buffer[:n]) != "hello world" {
		t.Fatalf("read = %q", string(buffer[:n]))
	}
	if _, _, err := env.service.Open(ctx, "a", "docs"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("opening a directory err = %v", err)
	}
}

func TestRejectsPathEscapesAndSymlinks(t *testing.T) {
	env := newTestFiles(t, 1<<20, false)
	ctx := context.Background()
	outsideDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	for _, path := range []string{"..", "../outside", "docs/../../etc/passwd"} {
		if _, err := env.service.List(ctx, "a", path); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("List(%q) err = %v", path, err)
		}
		if _, err := env.service.Mkdir(ctx, "a", path); !errors.Is(err, ErrPathEscape) {
			t.Fatalf("Mkdir(%q) err = %v", path, err)
		}
	}
	if err := os.Symlink(filepath.Join(outsideDir, "secret.txt"), filepath.Join(env.rootA, "escape.txt")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(env.rootA, "escape-dir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if _, _, err := env.service.Open(ctx, "a", "escape.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("Open escaping symlink err = %v", err)
	}
	if _, err := env.service.Stat(ctx, "a", "escape.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("Stat escaping symlink err = %v", err)
	}
	if _, err := env.service.List(ctx, "a", "escape-dir"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("List escaping dir symlink err = %v", err)
	}
	if _, err := env.service.Mkdir(ctx, "a", "escape-dir/evil"); err == nil {
		t.Fatal("mkdir below escaping symlink must fail")
	}
	if err := os.Symlink(env.rootB, filepath.Join(env.rootA, "link-to-b")); err != nil {
		t.Fatalf("symlink root: %v", err)
	}
	if _, err := env.service.List(ctx, "a", "link-to-b"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("cross-root symlink err = %v", err)
	}
}

func TestRenameMoveCopy(t *testing.T) {
	env := newTestFiles(t, 1<<20, false)
	ctx := context.Background()
	if _, err := env.service.Upload(ctx, "a", "", "a.txt", strings.NewReader("alpha"), false); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	renamed, err := env.service.Rename(ctx, "a", "a.txt", "b.txt")
	if err != nil || renamed.Path != "b.txt" {
		t.Fatalf("Rename = %+v, %v", renamed, err)
	}
	if _, err := env.service.Rename(ctx, "a", "b.txt", "../evil"); !errors.Is(err, ErrInvalidPath) && !errors.Is(err, ErrPathEscape) {
		t.Fatalf("invalid rename err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.rootA, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old name still exists: %v", err)
	}
	if _, err := env.service.Upload(ctx, "a", "", "b.txt", strings.NewReader("duplicate"), false); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate upload err = %v", err)
	}
	if _, err := env.service.Upload(ctx, "a", "", "b.txt", strings.NewReader("duplicate"), true); err != nil {
		t.Fatalf("overwrite upload err = %v", err)
	}
	moved, err := env.service.Move(ctx, "a", "b.txt", "b", "moved.txt", false)
	if err != nil || moved.Path != "moved.txt" {
		t.Fatalf("Move = %+v, %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(env.rootB, "moved.txt")); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	copied, err := env.service.Copy(ctx, "b", "moved.txt", "a", "copy.txt", false)
	if err != nil || copied.Path != "copy.txt" {
		t.Fatalf("Copy = %+v, %v", copied, err)
	}
	assertFileContent(t, filepath.Join(env.rootA, "copy.txt"), "duplicate")
	if _, err := env.service.Copy(ctx, "b", "moved.txt", "a", "copy.txt", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate copy err = %v", err)
	}
	if err := os.MkdirAll(filepath.Join(env.rootA, "tree", "nested"), 0o750); err != nil {
		t.Fatalf("mkdir tree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootA, "tree", "nested", "leaf.txt"), []byte("leaf"), 0o640); err != nil {
		t.Fatalf("write leaf: %v", err)
	}
	if _, err := env.service.Copy(ctx, "a", "tree", "b", "tree-copy", false); err != nil {
		t.Fatalf("Copy dir: %v", err)
	}
	assertFileContent(t, filepath.Join(env.rootB, "tree-copy", "nested", "leaf.txt"), "leaf")
	info, err := os.Stat(filepath.Join(env.rootB, "tree-copy", "nested", "leaf.txt"))
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("copied mode = %v, %v", info, err)
	}
}

func TestTrashRestoreEmpty(t *testing.T) {
	env := newTestFiles(t, 1<<20, false)
	ctx := context.Background()
	if _, err := env.service.Mkdir(ctx, "a", "docs"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := env.service.Upload(ctx, "a", "docs", "note.txt", strings.NewReader("note"), false); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	result, err := env.service.Trash(ctx, "a", "docs/note.txt")
	if err != nil {
		t.Fatalf("Trash: %v", err)
	}
	if result.TrashID == "" || result.Path != "docs/note.txt" {
		t.Fatalf("trash result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(env.rootA, ".trash", result.TrashID, "docs", "note.txt")); err != nil {
		t.Fatalf("trash file missing: %v", err)
	}
	list, err := env.service.List(ctx, "a", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, entry := range list.Entries {
		if entry.Name == ".trash" {
			t.Fatal(".trash must be hidden")
		}
	}
	if _, err := env.service.List(ctx, "a", ".trash"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("explicit .trash list err = %v", err)
	}
	trash, err := env.service.ListTrash(ctx, "a")
	if err != nil || len(trash) != 1 || trash[0].Path != "docs/note.txt" {
		t.Fatalf("ListTrash = %+v, %v", trash, err)
	}
	restored, err := env.service.Restore(ctx, "a", "docs/note.txt", "")
	if err != nil || restored != "docs/note.txt" {
		t.Fatalf("Restore = %q, %v", restored, err)
	}
	assertFileContent(t, filepath.Join(env.rootA, "docs", "note.txt"), "note")

	if _, err := env.service.Trash(ctx, "a", "docs/note.txt"); err != nil {
		t.Fatalf("trash note: %v", err)
	}
	if _, err := env.service.Upload(ctx, "a", "docs", "note.txt", strings.NewReader("new"), false); err != nil {
		t.Fatalf("upload new: %v", err)
	}
	if _, err := env.service.Restore(ctx, "a", "docs/note.txt", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("restore conflict err = %v", err)
	}
	removed, err := env.service.EmptyTrash(ctx, "a")
	if err != nil || removed != 1 {
		t.Fatalf("EmptyTrash = %d, %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(env.rootA, ".trash")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf(".trash still exists: %v", err)
	}
	if _, err := env.service.Trash(ctx, "a", ""); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("trashing root err = %v", err)
	}
}

func TestReadOnlyRootRejectsWrites(t *testing.T) {
	env := newTestFiles(t, 1<<20, true)
	ctx := context.Background()
	if _, err := env.service.List(ctx, "b", ""); err != nil {
		t.Fatalf("List read-only root: %v", err)
	}
	if _, err := env.service.Mkdir(ctx, "b", "nope"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Mkdir read-only err = %v", err)
	}
	if _, err := env.service.Upload(ctx, "b", "", "nope.txt", strings.NewReader("x"), false); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Upload read-only err = %v", err)
	}
	if _, err := env.service.Trash(ctx, "b", "whatever"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Trash read-only err = %v", err)
	}
	if _, err := env.service.EmptyTrash(ctx, "b"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("EmptyTrash read-only err = %v", err)
	}
	if _, err := env.service.Upload(ctx, "a", "", "from-a.txt", strings.NewReader("x"), false); err != nil {
		t.Fatalf("upload to rw root: %v", err)
	}
	if _, err := env.service.Move(ctx, "a", "from-a.txt", "b", "to-b.txt", false); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Move into read-only err = %v", err)
	}
}

func TestTrashRejectsSymlinkedTrashDir(t *testing.T) {
	env := newTestFiles(t, 1<<20, false)
	ctx := context.Background()
	if _, err := env.service.Upload(ctx, "a", "", "victim.txt", strings.NewReader("x"), false); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(env.rootA, ".trash")); err != nil {
		t.Fatalf("symlink .trash: %v", err)
	}
	if _, err := env.service.Trash(ctx, "a", "victim.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("trash with symlinked .trash err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.rootA, "victim.txt")); err != nil {
		t.Fatalf("victim must stay in place: %v", err)
	}
}

func TestCopyRejectsSymlinkCycle(t *testing.T) {
	env := newTestFiles(t, 1<<20, false)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(env.rootA, "tree"), 0o750); err != nil {
		t.Fatalf("mkdir tree: %v", err)
	}
	if err := os.Symlink(env.rootA, filepath.Join(env.rootA, "tree", "loop")); err != nil {
		t.Fatalf("symlink loop: %v", err)
	}
	if _, err := env.service.Copy(ctx, "a", "tree", "b", "tree-copy", false); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("copy symlink cycle err = %v", err)
	}
}

func TestUploadLimit(t *testing.T) {
	env := newTestFiles(t, 8, false)
	ctx := context.Background()
	if _, err := env.service.Upload(ctx, "a", "", "big.bin", strings.NewReader("0123456789"), false); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Upload over limit err = %v", err)
	}
	list, err := env.service.List(ctx, "a", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if list.Total != 0 {
		t.Fatalf("oversized upload left files: %+v", list.Entries)
	}
	if _, err := env.service.Upload(ctx, "a", "", "ok.bin", strings.NewReader("12345678"), false); err != nil {
		t.Fatalf("Upload at limit: %v", err)
	}
}

func TestIsEditableFilename(t *testing.T) {
	editable := []string{
		"notes.txt", "README.md", "config.json", "script.py", "compose.yaml", "app.yml",
		"settings.toml", "php.ini", "nginx.conf", ".env", ".env.local", "deploy.sh",
		"main.go", "App.vue", "index.ts", "Dockerfile", "Dockerfile.release", "Makefile",
		"README", "LICENSE", "config.yaml.example", "settings.json.bak", "app.py.orig",
		"UPPER.TXT", "data.JSON",
	}
	for _, name := range editable {
		if !IsEditableFilename(name) {
			t.Errorf("IsEditableFilename(%q) = false, want true", name)
		}
	}

	nonEditable := []string{
		"", ".", "..", "photo.png", "image.jpg", "movie.mp4", "archive.zip", "backup.tar.gz",
		"doc.pdf", "app.exe", "panel.db", "data.sqlite3", "db.sqlite.bak", "1nas-tools",
		"font.woff2", "audio.mp3",
	}
	for _, name := range nonEditable {
		if IsEditableFilename(name) {
			t.Errorf("IsEditableFilename(%q) = true, want false", name)
		}
	}
}

func TestReadAndWriteContent(t *testing.T) {
	env := newTestFiles(t, 1<<20, true)
	ctx := context.Background()

	// Seed editable and non-editable files in rootA (rw) and rootB (ro).
	for name, body := range map[string]string{
		"note.txt":     "第一行\n第二行\n",
		"config.json":  "{\"port\":8080}\n",
		"script.py":    "print('hello')\n",
		"compose.yaml": "services:\n  web:\n    image: nginx\n",
	} {
		if _, err := env.service.Upload(ctx, "a", "", name, strings.NewReader(body), false); err != nil {
			t.Fatalf("upload %s: %v", name, err)
		}
	}
	if _, err := env.service.Upload(ctx, "a", "", "photo.png", strings.NewReader("\x89PNG\r\n\x1a\n\x00"), false); err != nil {
		t.Fatalf("upload photo.png: %v", err)
	}
	if _, err := env.service.Mkdir(ctx, "a", "sub"); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if err := os.Chmod(filepath.Join(env.rootA, "script.py"), 0o640); err != nil {
		t.Fatalf("chmod script.py: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootB, "readonly.yaml"), []byte("mode: ro\n"), 0o644); err != nil {
		t.Fatalf("write readonly.yaml: %v", err)
	}

	list, err := env.service.List(ctx, "a", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	editableByName := map[string]bool{}
	for _, entry := range list.Entries {
		editableByName[entry.Name] = entry.Editable
	}
	for _, name := range []string{"note.txt", "config.json", "script.py", "compose.yaml"} {
		if !editableByName[name] {
			t.Fatalf("entry %s editable = false, want true", name)
		}
	}
	if editableByName["photo.png"] || editableByName["sub"] {
		t.Fatalf("non-editable entries marked editable: %+v", editableByName)
	}

	// Read and update script.py, verifying permission preservation and conflict detection.
	loaded, err := env.service.ReadContent(ctx, "a", "script.py")
	if err != nil {
		t.Fatalf("ReadContent: %v", err)
	}
	if loaded.Content != "print('hello')\n" || loaded.ReadOnly || loaded.Encoding != "utf-8" || !strings.HasPrefix(loaded.Version, "sha256:") {
		t.Fatalf("ReadContent = %+v", loaded)
	}

	saved, err := env.service.WriteContent(ctx, "a", "script.py", "print('updated')\n", loaded.Version)
	if err != nil {
		t.Fatalf("WriteContent: %v", err)
	}
	if saved.Version == loaded.Version || saved.Entry.Size != int64(len("print('updated')\n")) {
		t.Fatalf("WriteContent result = %+v", saved)
	}
	assertFileContent(t, filepath.Join(env.rootA, "script.py"), "print('updated')\n")
	info, err := os.Stat(filepath.Join(env.rootA, "script.py"))
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("script.py mode after save = %v, %v", info, err)
	}

	// Stale version fails with ErrConflict and leaves disk intact; empty version forces overwrite.
	if _, err := env.service.WriteContent(ctx, "a", "script.py", "stale\n", loaded.Version); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale WriteContent err = %v, want ErrConflict", err)
	}
	assertFileContent(t, filepath.Join(env.rootA, "script.py"), "print('updated')\n")
	if _, err := env.service.WriteContent(ctx, "a", "script.py", "forced\n", ""); err != nil {
		t.Fatalf("forced WriteContent: %v", err)
	}
	assertFileContent(t, filepath.Join(env.rootA, "script.py"), "forced\n")

	// Read-only root allows ReadContent (with ReadOnly=true) and rejects WriteContent.
	roContent, err := env.service.ReadContent(ctx, "b", "readonly.yaml")
	if err != nil {
		t.Fatalf("ReadContent ro: %v", err)
	}
	if !roContent.ReadOnly || roContent.Content != "mode: ro\n" {
		t.Fatalf("ro ReadContent = %+v", roContent)
	}
	if _, err := env.service.WriteContent(ctx, "b", "readonly.yaml", "mode: rw\n", roContent.Version); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("WriteContent ro err = %v, want ErrReadOnly", err)
	}

	// Reject directories, unsupported extensions, binary/non-UTF-8 content, and escaping symlinks.
	if _, err := env.service.ReadContent(ctx, "a", "sub"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("ReadContent dir err = %v", err)
	}
	if _, err := env.service.ReadContent(ctx, "a", "photo.png"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ReadContent png err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootA, "binary.txt"), []byte("abc\x00def"), 0o644); err != nil {
		t.Fatalf("write binary.txt: %v", err)
	}
	if _, err := env.service.ReadContent(ctx, "a", "binary.txt"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ReadContent binary txt err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootA, "latin.txt"), []byte{0xff, 0xfe, 0xfd}, 0o644); err != nil {
		t.Fatalf("write latin.txt: %v", err)
	}
	if _, err := env.service.ReadContent(ctx, "a", "latin.txt"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ReadContent non-utf8 txt err = %v", err)
	}
	if _, err := env.service.WriteContent(ctx, "a", "note.txt", "bad\x00data", ""); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("WriteContent NUL err = %v", err)
	}

	// Symlink inside root pointing to non-editable binary must be rejected.
	if err := os.Symlink(filepath.Join(env.rootA, "photo.png"), filepath.Join(env.rootA, "disguised.txt")); err != nil {
		t.Fatalf("symlink disguised.txt: %v", err)
	}
	if _, err := env.service.ReadContent(ctx, "a", "disguised.txt"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("ReadContent symlink to png err = %v", err)
	}

	// Escaping symlink must be rejected on both read and write.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(env.rootA, "escape.txt")); err != nil {
		t.Fatalf("symlink escape.txt: %v", err)
	}
	if _, err := env.service.ReadContent(ctx, "a", "escape.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("ReadContent escape err = %v", err)
	}
	if _, err := env.service.WriteContent(ctx, "a", "escape.txt", "pwned", ""); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("WriteContent escape err = %v", err)
	}
}

func TestEditSizeLimit(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "root-a")
	if err := os.MkdirAll(rootA, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	svc, err := New(Options{
		Roots: func(context.Context) ([]settings.Root, error) {
			return []settings.Root{{ID: "a", Label: "A", Path: "/root-a", Mode: settings.ModeReadWrite, MountedPath: rootA}}, nil
		},
		MaxEditBytes: 12,
	})
	if err != nil {
		t.Fatalf("files.New: %v", err)
	}
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(rootA, "small.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatalf("write small: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "big.txt"), []byte("0123456789abcdef"), 0o644); err != nil {
		t.Fatalf("write big: %v", err)
	}
	if _, err := svc.ReadContent(ctx, "a", "big.txt"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("ReadContent oversized err = %v, want ErrTooLarge", err)
	}
	if _, err := svc.WriteContent(ctx, "a", "small.txt", "0123456789abcdef", ""); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("WriteContent oversized err = %v, want ErrTooLarge", err)
	}
	if _, err := svc.WriteContent(ctx, "a", "small.txt", "0123456789ab", ""); err != nil {
		t.Fatalf("WriteContent at limit: %v", err)
	}
}

func assertFileContent(t *testing.T, path, expected string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(body) != expected {
		t.Fatalf("content of %s = %q, want %q", path, string(body), expected)
	}
}

func TestCreateFile(t *testing.T) {
	env := newTestFiles(t, 1<<20, true)
	ctx := context.Background()

	if _, err := env.service.Mkdir(ctx, "a", "configs"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}

	// Create empty editable file.
	entry, err := env.service.CreateFile(ctx, "a", "configs/app.yaml", "")
	if err != nil {
		t.Fatalf("CreateFile empty: %v", err)
	}
	if entry.Name != "app.yaml" || entry.Path != "configs/app.yaml" || entry.IsDir || !entry.Editable || entry.Size != 0 {
		t.Fatalf("created entry = %+v", entry)
	}

	// Create file with initial UTF-8 content.
	withBody, err := env.service.CreateFile(ctx, "a", "notes.txt", "hello\n")
	if err != nil {
		t.Fatalf("CreateFile with body: %v", err)
	}
	if withBody.Size != 6 {
		t.Fatalf("withBody.Size = %d, want 6", withBody.Size)
	}
	assertFileContent(t, filepath.Join(env.rootA, "notes.txt"), "hello\n")

	// Conflict on existing file.
	if _, err := env.service.CreateFile(ctx, "a", "notes.txt", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateFile err = %v, want ErrConflict", err)
	}

	// Read-only root rejected.
	if _, err := env.service.CreateFile(ctx, "b", "ro.txt", ""); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("RO CreateFile err = %v, want ErrReadOnly", err)
	}

	// Traversal, reserved name, and invalid binary initial content rejected.
	if _, err := env.service.CreateFile(ctx, "a", "../evil.txt", ""); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("traversal CreateFile err = %v, want ErrPathEscape", err)
	}
	if _, err := env.service.CreateFile(ctx, "a", ".trash", ""); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf(".trash CreateFile err = %v, want ErrInvalidPath", err)
	}
	if _, err := env.service.CreateFile(ctx, "a", "bin.txt", "a\x00b"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("NUL CreateFile err = %v, want ErrUnsupported", err)
	}

	// Escaping symlink parent directory rejected.
	outsideDir := t.TempDir()
	if err := os.Symlink(outsideDir, filepath.Join(env.rootA, "escape-dir")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := env.service.CreateFile(ctx, "a", "escape-dir/pwn.txt", ""); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("symlink parent CreateFile err = %v, want ErrPathEscape", err)
	}
}

func TestCompressAndExtract(t *testing.T) {
	env := newTestFiles(t, 1<<20, true)
	ctx := context.Background()

	// Seed files, nested folder, and empty folder.
	if err := os.MkdirAll(filepath.Join(env.rootA, "docs", "empty"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootA, "docs", "readme.md"), []byte("# Docs\n"), 0o644); err != nil {
		t.Fatalf("write readme: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootA, "config.json"), []byte(`{"ok":true}`), 0o640); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.rootB, "ro.txt"), []byte("readonly"), 0o644); err != nil {
		t.Fatalf("write ro: %v", err)
	}

	// Multi-item compress (file + directory with empty subdir + duplicate input path).
	res, err := env.service.Compress(ctx, "a", CompressOptions{
		Paths:  []string{"config.json", "docs", "config.json"},
		Target: "bundle.zip",
	})
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if res.Entry.Name != "bundle.zip" || res.Entry.Path != "bundle.zip" || res.FileCount != 2 || res.TotalBytes != 18 {
		t.Fatalf("Compress result = %+v", res)
	}

	// Verify ZIP structure directly.
	zr, err := zip.OpenReader(filepath.Join(env.rootA, "bundle.zip"))
	if err != nil {
		t.Fatalf("open bundle.zip: %v", err)
	}
	found := map[string]string{}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			found[f.Name] = "<dir>"
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		body, _ := io.ReadAll(rc)
		_ = rc.Close()
		found[f.Name] = string(body)
	}
	_ = zr.Close()
	if found["config.json"] != `{"ok":true}` || found["docs/readme.md"] != "# Docs\n" || found["docs/empty/"] != "<dir>" {
		t.Fatalf("unexpected zip contents = %+v", found)
	}

	// Duplicate target without overwrite fails with ErrConflict; overwrite=true succeeds.
	if _, err := env.service.Compress(ctx, "a", CompressOptions{
		Paths:  []string{"config.json"},
		Target: "bundle.zip",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict Compress err = %v, want ErrConflict", err)
	}
	if _, err := env.service.Compress(ctx, "a", CompressOptions{
		Paths:     []string{"config.json", "docs"},
		Target:    "bundle.zip",
		Overwrite: true,
	}); err != nil {
		t.Fatalf("overwrite Compress: %v", err)
	}

	// Non-.zip target & target inside source dir rejected.
	if _, err := env.service.Compress(ctx, "a", CompressOptions{
		Paths:  []string{"config.json"},
		Target: "bundle.txt",
	}); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("non-zip target err = %v, want ErrInvalidPath", err)
	}
	if _, err := env.service.Compress(ctx, "a", CompressOptions{
		Paths:  []string{"docs"},
		Target: "docs/inside.zip",
	}); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("target inside source err = %v, want ErrInvalidPath", err)
	}

	// Read-only root blocks Compress, but allows PrepareZipStream.
	if _, err := env.service.Compress(ctx, "b", CompressOptions{
		Paths:  []string{"ro.txt"},
		Target: "out.zip",
	}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("RO Compress err = %v, want ErrReadOnly", err)
	}
	plan, err := env.service.PrepareZipStream(ctx, "b", []string{"ro.txt"}, "导出")
	if err != nil {
		t.Fatalf("PrepareZipStream RO: %v", err)
	}
	if plan.Filename != "导出.zip" {
		t.Fatalf("plan.Filename = %q, want 导出.zip", plan.Filename)
	}
	var buf bytes.Buffer
	count, bytesWritten, err := plan.WriteTo(ctx, &buf)
	if err != nil || count != 1 || bytesWritten != 8 {
		t.Fatalf("WriteTo = %d, %d, %v", count, bytesWritten, err)
	}

	// Extract into new subfolder and verify files & empty subdir.
	extRes, err := env.service.Extract(ctx, "a", ExtractOptions{
		Path:      "bundle.zip",
		TargetDir: "unpacked",
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if extRes.TargetDir != "unpacked" || extRes.FileCount != 2 || extRes.TotalBytes != 18 {
		t.Fatalf("Extract result = %+v", extRes)
	}
	assertFileContent(t, filepath.Join(env.rootA, "unpacked", "config.json"), `{"ok":true}`)
	assertFileContent(t, filepath.Join(env.rootA, "unpacked", "docs", "readme.md"), "# Docs\n")
	if info, err := os.Stat(filepath.Join(env.rootA, "unpacked", "docs", "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty dir not extracted: %v, %v", info, err)
	}

	// Re-extract without overwrite fails with ErrConflict; with overwrite succeeds.
	if _, err := env.service.Extract(ctx, "a", ExtractOptions{
		Path:      "bundle.zip",
		TargetDir: "unpacked",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("re-extract err = %v, want ErrConflict", err)
	}
	if _, err := env.service.Extract(ctx, "a", ExtractOptions{
		Path:      "bundle.zip",
		TargetDir: "unpacked",
		Overwrite: true,
	}); err != nil {
		t.Fatalf("overwrite Extract: %v", err)
	}
}

func TestArchiveSecurityAndLimits(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "root-a")
	if err := os.MkdirAll(rootA, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	svc, err := New(Options{
		Roots: func(context.Context) ([]settings.Root, error) {
			return []settings.Root{{ID: "a", Label: "A", Path: "/root-a", Mode: settings.ModeReadWrite, MountedPath: rootA}}, nil
		},
		MaxArchiveBytes: 32,
	})
	if err != nil {
		t.Fatalf("files.New: %v", err)
	}
	ctx := context.Background()

	// Compress size limit enforced.
	if err := os.WriteFile(filepath.Join(rootA, "large.txt"), []byte(strings.Repeat("x", 64)), 0o644); err != nil {
		t.Fatalf("write large: %v", err)
	}
	if _, err := svc.Compress(ctx, "a", CompressOptions{Paths: []string{"large.txt"}, Target: "out.zip"}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized Compress err = %v, want ErrTooLarge", err)
	}

	// Escaping symlink inside compressed folder rejected.
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("topsecret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(rootA, "linkdir"), 0o750); err != nil {
		t.Fatalf("mkdir linkdir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(rootA, "linkdir", "leak.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := svc.Compress(ctx, "a", CompressOptions{Paths: []string{"linkdir"}, Target: "leak.zip"}); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("symlink escape Compress err = %v, want ErrPathEscape", err)
	}

	// Helper to build crafted test zips.
	writeCraftedZip := func(name string, build func(zw *zip.Writer)) {
		t.Helper()
		f, err := os.Create(filepath.Join(rootA, name))
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		zw := zip.NewWriter(f)
		build(zw)
		if err := zw.Close(); err != nil {
			t.Fatalf("close zip %s: %v", name, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close file %s: %v", name, err)
		}
	}

	// Zip-Slip (../escape) rejected.
	writeCraftedZip("slip.zip", func(zw *zip.Writer) {
		w, _ := zw.Create("../escape.txt")
		_, _ = w.Write([]byte("evil"))
	})
	if _, err := svc.Extract(ctx, "a", ExtractOptions{Path: "slip.zip", TargetDir: "out"}); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("zip-slip Extract err = %v, want ErrPathEscape", err)
	}

	// Symlink entry inside zip rejected.
	writeCraftedZip("symlink.zip", func(zw *zip.Writer) {
		h := &zip.FileHeader{Name: "link"}
		h.SetMode(os.ModeSymlink | 0o777)
		w, _ := zw.CreateHeader(h)
		_, _ = w.Write([]byte("/etc/passwd"))
	})
	if _, err := svc.Extract(ctx, "a", ExtractOptions{Path: "symlink.zip", TargetDir: "out2"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("symlink zip Extract err = %v, want ErrUnsupported", err)
	}

	// Zip exceeding MaxArchiveBytes rejected.
	writeCraftedZip("bomb.zip", func(zw *zip.Writer) {
		w, _ := zw.Create("big.txt")
		_, _ = w.Write([]byte(strings.Repeat("z", 64)))
	})
	if _, err := svc.Extract(ctx, "a", ExtractOptions{Path: "bomb.zip", TargetDir: "out3"}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized Extract err = %v, want ErrTooLarge", err)
	}
}
