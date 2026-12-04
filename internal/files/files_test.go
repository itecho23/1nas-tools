package files

import (
	"context"
	"errors"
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
