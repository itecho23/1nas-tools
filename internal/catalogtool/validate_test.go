package catalogtool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

// copyApps builds a temporary catalog with the given built-in packages.
func copyApps(t *testing.T, ids ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, id := range ids {
		src := filepath.Join("..", "..", "catalog", "apps", id)
		entries, err := os.ReadDir(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "apps", id)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			data, err := os.ReadFile(filepath.Join(src, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, entry.Name()), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "index.yaml"), []byte("version: \"2026.12.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func edit(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not contain %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func messages(problems []Problem) string {
	var parts []string
	for _, p := range problems {
		parts = append(parts, p.String())
	}
	return strings.Join(parts, "\n")
}

func TestValidateBuiltinCatalog(t *testing.T) {
	loaded, problems := Validate(filepath.Join("..", "..", "catalog"))
	if loaded == nil || len(problems) > 0 {
		t.Fatalf("built-in catalog must validate:\n%s", messages(problems))
	}
}

func TestValidateRejectsBrokenPackages(t *testing.T) {
	cases := []struct {
		name string
		mut  func(dir string)
		want string
	}{
		{"hard coded host port", func(dir string) {
			edit(t, filepath.Join(dir, "apps/qbittorrent/compose.yaml.tmpl"), "${PORT:web}:8080", "8080:8080")
		}, "宿主端口"},
		{"latest tag", func(dir string) {
			edit(t, filepath.Join(dir, "apps/qbittorrent/compose.yaml.tmpl"), "linuxserver/qbittorrent:4.6.7", "linuxserver/qbittorrent:latest")
		}, "latest"},
		{"missing tag", func(dir string) {
			edit(t, filepath.Join(dir, "apps/qbittorrent/compose.yaml.tmpl"), "linuxserver/qbittorrent:4.6.7", "linuxserver/qbittorrent")
		}, "tag"},
		{"unknown template variable", func(dir string) {
			edit(t, filepath.Join(dir, "apps/qbittorrent/compose.yaml.tmpl"), "${TZ}", "${HOME}")
		}, "qbittorrent"},
		{"script in icon", func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "apps/qbittorrent/icon.svg"), []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "图标"},
		{"unknown app.yaml field", func(dir string) {
			edit(t, filepath.Join(dir, "apps/qbittorrent/app.yaml"), "name: qBittorrent", "name: qBittorrent\nhomepage: x")
		}, "homepage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyApps(t, "qbittorrent")
			tc.mut(dir)
			_, problems := Validate(dir)
			if len(problems) == 0 {
				t.Fatal("expected a validation problem")
			}
			if got := messages(problems); !strings.Contains(got, tc.want) {
				t.Fatalf("problems do not mention %q:\n%s", tc.want, got)
			}
		})
	}
}

func TestCheckVersionBumps(t *testing.T) {
	base := copyApps(t, "qbittorrent", "memos")
	head := copyApps(t, "qbittorrent", "memos")
	// Unchanged packages pass.
	if problems, _, err := CheckVersionBumps(base, head); err != nil || len(problems) > 0 {
		t.Fatalf("unchanged: %v %s", err, messages(problems))
	}
	// A template change without a version bump fails.
	edit(t, filepath.Join(head, "apps/qbittorrent/compose.yaml.tmpl"), "stop_grace_period: 30s", "stop_grace_period: 40s")
	problems, _, err := CheckVersionBumps(base, head)
	if err != nil || len(problems) != 1 || problems[0].App != "qbittorrent" || !strings.Contains(problems[0].Message, "4.6.7-r1") {
		t.Fatalf("missing bump: %v %s", err, messages(problems))
	}
	// Bumping the version fixes it; the change is reported as a note.
	edit(t, filepath.Join(head, "apps/qbittorrent/app.yaml"), `version: "4.6.7"`, `version: "4.6.7-r1"`)
	problems, notes, err := CheckVersionBumps(base, head)
	if err != nil || len(problems) > 0 || !strings.Contains(messages(notes), "4.6.7 → 4.6.7-r1") {
		t.Fatalf("after bump: %v problems=%s notes=%s", err, messages(problems), messages(notes))
	}
	// Removing a package is a note, not a failure.
	if err := os.RemoveAll(filepath.Join(head, "apps/memos")); err != nil {
		t.Fatal(err)
	}
	problems, notes, _ = CheckVersionBumps(base, head)
	if len(problems) > 0 || !strings.Contains(messages(notes), "移除") {
		t.Fatalf("removal: problems=%s notes=%s", messages(problems), messages(notes))
	}
}

type fakeInspector map[string][]string

func (f fakeInspector) Platforms(_ context.Context, image string) ([]string, error) {
	platforms, ok := f[image]
	if !ok {
		return nil, errors.New("not found")
	}
	return platforms, nil
}

func TestCheckImages(t *testing.T) {
	dir := copyApps(t, "qbittorrent")
	loaded, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	ok := fakeInspector{"linuxserver/qbittorrent:4.6.7": {"linux/amd64", "linux/arm64"}}
	if problems := CheckImages(context.Background(), dir, loaded, ok, nil); len(problems) > 0 {
		t.Fatalf("expected no problems: %s", messages(problems))
	}
	amdOnly := fakeInspector{"linuxserver/qbittorrent:4.6.7": {"linux/amd64"}}
	if got := messages(CheckImages(context.Background(), dir, loaded, amdOnly, nil)); !strings.Contains(got, "linux/arm64") {
		t.Fatalf("missing arch not reported: %s", got)
	}
	if got := messages(CheckImages(context.Background(), dir, loaded, fakeInspector{}, nil)); !strings.Contains(got, "not found") {
		t.Fatalf("missing image not reported: %s", got)
	}
	if problems := CheckImages(context.Background(), dir, loaded, fakeInspector{}, map[string]bool{"other": true}); len(problems) > 0 {
		t.Fatal("only filter ignored")
	}
}

func TestBuildxInspectorParsesIndexAndSingleImage(t *testing.T) {
	index := BuildxInspector{Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		return []byte(`{"manifests":[{"platform":{"os":"linux","architecture":"amd64"}},{"platform":{"os":"linux","architecture":"arm64","variant":"v8"}},{"platform":{"os":"unknown","architecture":"unknown"}}]}`), nil
	}}
	got, err := index.Platforms(context.Background(), "x:1")
	if err != nil || strings.Join(got, ",") != "linux/amd64,linux/arm64" {
		t.Fatalf("index platforms = %v, %v", got, err)
	}
	single := BuildxInspector{Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[3] == "--raw" {
			return []byte(`{"schemaVersion":2,"config":{}}`), nil
		}
		return []byte(`{"os":"linux","architecture":"arm64"}`), nil
	}}
	got, err = single.Platforms(context.Background(), "x:1")
	if err != nil || strings.Join(got, ",") != "linux/arm64" {
		t.Fatalf("single platforms = %v, %v", got, err)
	}
}
