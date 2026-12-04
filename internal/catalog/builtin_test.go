package catalog

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/quick"
	"time"
)

// randomCatalog builds a deterministic but arbitrary catalog tree from a seed.
// The variant field only feeds the version and file count so testing/quick can
// shrink failing cases.
func randomCatalog(seed int64, rawVersion uint16, rawCount uint8) (fstest.MapFS, string) {
	rng := rand.New(rand.NewSource(seed))
	year := 2020 + int(rawVersion%40)
	month := 1 + int(rawVersion%12)
	patch := int(rawVersion % 7)
	ver := fmt.Sprintf("%d.%d.%d", year, month, patch)

	files := fstest.MapFS{
		"index.yaml": &fstest.MapFile{Data: []byte(fmt.Sprintf("version: %q\n", ver)), Mode: 0o644, ModTime: time.Unix(0, 0)},
	}
	count := int(rawCount % 8)
	for i := 0; i < count; i++ {
		content := make([]byte, rng.Intn(96))
		rng.Read(content)
		name := fmt.Sprintf("apps/app%02d/file%02d.txt", i%3, i)
		files[name] = &fstest.MapFile{Data: content, Mode: 0o644, ModTime: time.Unix(0, 0)}
		if i%2 == 0 {
			nested := make([]byte, rng.Intn(32))
			rng.Read(nested)
			files[fmt.Sprintf("apps/app%02d/nested/deep/file%02d.bin", i%3, i)] = &fstest.MapFile{Data: nested, Mode: 0o644, ModTime: time.Unix(0, 0)}
		}
	}
	return files, ver
}

// Feature: docker-and-native-linux-install, Property 4: 内置应用目录解压往返
func TestExtractBuiltinRoundTrip(t *testing.T) {
	check := func(seed int64, rawVersion uint16, rawCount uint8) bool {
		src, ver := randomCatalog(seed, rawVersion, rawCount)
		root := t.TempDir()
		dir, err := ExtractBuiltin(src, root)
		if err != nil {
			t.Logf("ExtractBuiltin(seed=%d,version=%d,count=%d): %v", seed, rawVersion, rawCount, err)
			return false
		}
		base := filepath.Base(dir)
		if !strings.HasPrefix(base, ver+"-") || len(base) != len(ver)+1+8 {
			t.Logf("directory %q does not match version %q", base, ver)
			return false
		}
		if _, err := os.Stat(filepath.Join(dir, builtinCompleteFile)); err != nil {
			t.Logf("missing .complete in %s: %v", dir, err)
			return false
		}
		for name, file := range src {
			got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
			if err != nil || !bytes.Equal(got, file.Data) {
				t.Logf("file %q mismatch: err=%v", name, err)
				return false
			}
		}

		// Idempotent: a second call returns the same directory and does not
		// rewrite files.
		marker := filepath.Join(dir, "index.yaml")
		stamp := time.Unix(12345, 0)
		if err := os.Chtimes(marker, stamp, stamp); err != nil {
			t.Logf("Chtimes: %v", err)
			return false
		}
		again, err := ExtractBuiltin(src, root)
		if err != nil || again != dir {
			t.Logf("second ExtractBuiltin = %q, %v; want %q", again, err, dir)
			return false
		}
		info, err := os.Stat(marker)
		if err != nil || !info.ModTime().Equal(stamp) {
			t.Logf("second call rewrote index.yaml: %v %v", info, err)
			return false
		}
		return true
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestExtractBuiltinUsesVersionAndDigest(t *testing.T) {
	src := fstest.MapFS{
		"index.yaml":      &fstest.MapFile{Data: []byte("version: \"2026.12.0\"\n")},
		"apps/demo/a.txt": &fstest.MapFile{Data: []byte("one")},
	}
	root := t.TempDir()
	dir, err := ExtractBuiltin(src, root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filepath.Base(dir), "2026.12.0-") {
		t.Fatalf("dir = %s", dir)
	}
	info, err := os.Stat(filepath.Join(dir, "apps", "demo", "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("file mode = %o, want 640", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Join(dir, "apps", "demo"))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o750 {
		t.Fatalf("dir mode = %o, want 750", dirInfo.Mode().Perm())
	}

	// Changing one byte changes the digest directory.
	src["apps/demo/a.txt"] = &fstest.MapFile{Data: []byte("two")}
	other, err := ExtractBuiltin(src, root)
	if err != nil {
		t.Fatal(err)
	}
	if other == dir {
		t.Fatal("content change did not change the extraction directory")
	}
	// Only the current and previous extraction remain.
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("root contains %d entries, want 2: %v", len(entries), entries)
	}
}
