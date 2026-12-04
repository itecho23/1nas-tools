package main

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	catalogfs "github.com/itecho23/1nas-tools/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/datalayout"
)

func testCatalogSource(t *testing.T, configured string) (*catalogSource, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	return &catalogSource{
		getenv:  func(string) string { return configured },
		logger:  slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		dataDir: t.TempDir(),
		builtin: catalogfs.FS,
		extract: catalog.ExtractBuiltin,
	}, &logs
}

func builtinCatalogAppCount(t *testing.T) int {
	t.Helper()
	loaded, err := catalog.LoadDir(filepath.Join("..", "..", "catalog"))
	if err != nil {
		t.Fatalf("load shipped catalog: %v", err)
	}
	return loaded.Count()
}

func TestLoadCatalogFromConfiguredDir(t *testing.T) {
	dir := filepath.Join("..", "..", "catalog")
	source, _ := testCatalogSource(t, dir)
	loaded, tried, err := source.load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := builtinCatalogAppCount(t); loaded.Count() != want {
		t.Fatalf("apps = %d, want %d", loaded.Count(), want)
	}
	if len(tried) != 1 || tried[0] != dir {
		t.Fatalf("tried = %v", tried)
	}
	if loaded.LoadError != "" {
		t.Fatalf("unexpected diagnostics: %q", loaded.LoadError)
	}
}

func TestLoadCatalogLegacyComposePathUsesEmbedded(t *testing.T) {
	source, logs := testCatalogSource(t, "/app/catalog")
	loaded, tried, err := source.load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := builtinCatalogAppCount(t); loaded.Count() != want {
		t.Fatalf("apps = %d, want %d", loaded.Count(), want)
	}
	if loaded.LoadError != "" {
		t.Fatalf("legacy path must not attach diagnostics: %q", loaded.LoadError)
	}
	if !strings.Contains(logs.String(), "内嵌应用目录") {
		t.Fatalf("missing Info fallback log: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "level=INFO") {
		t.Fatalf("expected an Info log: %s", logs.String())
	}
	root := datalayout.CatalogBuiltinDir(source.dataDir)
	if len(tried) == 0 || tried[len(tried)-1] == "" || !strings.HasPrefix(tried[len(tried)-1], root) {
		t.Fatalf("tried = %v, want extraction below %s", tried, root)
	}
}

func TestLoadCatalogInvalidPathUsesEmbeddedWithDiagnostics(t *testing.T) {
	configured := filepath.Join(t.TempDir(), "missing")
	source, logs := testCatalogSource(t, configured)
	loaded, tried, err := source.load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := builtinCatalogAppCount(t); loaded.Count() != want {
		t.Fatalf("apps = %d, want %d", loaded.Count(), want)
	}
	if loaded.LoadError == "" || !strings.Contains(loaded.LoadError, configured) {
		t.Fatalf("diagnostics = %q, want the configured path", loaded.LoadError)
	}
	if len(tried) < 1 || tried[0] != configured {
		t.Fatalf("tried = %v", tried)
	}
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("expected a Warn log: %s", logs.String())
	}
}

func TestLoadCatalogUnsetExtractsEmbedded(t *testing.T) {
	source, _ := testCatalogSource(t, "")
	loaded, tried, err := source.load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if want := builtinCatalogAppCount(t); loaded.Count() != want {
		t.Fatalf("apps = %d, want %d", loaded.Count(), want)
	}
	root := datalayout.CatalogBuiltinDir(source.dataDir)
	if !strings.HasPrefix(loaded.Dir, root+string(filepath.Separator)) {
		t.Fatalf("dir = %s, want below %s", loaded.Dir, root)
	}
	if _, err := os.Stat(filepath.Join(loaded.Dir, ".complete")); err != nil {
		t.Fatalf(".complete: %v", err)
	}
	if len(tried) != 2 || tried[len(tried)-1] != loaded.Dir {
		t.Fatalf("tried = %v", tried)
	}
}

func TestLoadCatalogExtractionFailure(t *testing.T) {
	source, _ := testCatalogSource(t, "")
	source.builtin = nil
	source.extract = func(fs.FS, string, ...*slog.Logger) (string, error) {
		return "", errors.New("disk full")
	}
	loaded, tried, err := source.load()
	if err == nil || loaded != nil {
		t.Fatalf("load = %v, %v; want failure", loaded, err)
	}
	root := datalayout.CatalogBuiltinDir(source.dataDir)
	if len(tried) != 1 || tried[0] != root {
		t.Fatalf("tried = %v, want [%s]", tried, root)
	}
}
