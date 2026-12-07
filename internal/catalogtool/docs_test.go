package catalogtool

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

func TestRenderAppsMarkdownAndReadmeIndex(t *testing.T) {
	cat, err := catalog.LoadDir(filepath.Join("..", "..", "catalog"))
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if cat.Count() < 100 {
		t.Fatalf("expected >= 100 apps, got %d", cat.Count())
	}

	md := RenderAppsMarkdown(cat, DefaultRepo)
	for _, want := range []string{
		"# 1NAS-TOOLS 完整应用目录",
		"https://itecho23.github.io/1nas-tools/",
		"`jellyfin`",
		"`vscode`",
		"`qinglong`",
		"`dozzle` ⚠️",
		"apps/jellyfin/icon.svg",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("RenderAppsMarkdown missing %q", want)
		}
	}

	// Every builtin app ID must appear in both APPS.md and the README quick index.
	block := RenderReadmeIndexBlock(cat, DefaultRepo)
	for _, app := range cat.List() {
		needle := "`" + app.ID + "`"
		if !strings.Contains(md, needle) {
			t.Errorf("APPS.md missing app ID %s", app.ID)
		}
		if !strings.Contains(block, needle) {
			t.Errorf("README index block missing app ID %s", app.ID)
		}
	}
}

func TestUpdateMarkedBlock(t *testing.T) {
	orig := "before\n" + ReadmeIndexStartMarker + "\nold\n" + ReadmeIndexEndMarker + "\nafter\n"
	got, err := UpdateMarkedBlock(orig, ReadmeIndexStartMarker, ReadmeIndexEndMarker, "new content\n")
	if err != nil {
		t.Fatalf("UpdateMarkedBlock: %v", err)
	}
	want := "before\n" + ReadmeIndexStartMarker + "\nnew content\n" + ReadmeIndexEndMarker + "\nafter\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
