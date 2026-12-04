package main

import (
	"bytes"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/webassets"
)

func testGetter(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func testLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return logger, &buf
}

func readIndex(t *testing.T, fsys fs.FS) string {
	t.Helper()
	data, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	return string(data)
}

func TestResolveWebFSUnsetUsesEmbedded(t *testing.T) {
	embedded := mustEmbedded(t)
	logger, logs := testLogger()
	fsys := resolveWebFS(testGetter(nil), logger)
	if fsys == nil {
		t.Fatalf("resolveWebFS returned a nil filesystem")
	}
	if got, want := readIndex(t, fsys), readIndex(t, embedded); got != want {
		t.Fatalf("embedded frontend mismatch: got %q", got)
	}
	if strings.Contains(logs.String(), "PANEL_WEB_DIR") {
		t.Fatalf("unset PANEL_WEB_DIR must not log a warning: %s", logs.String())
	}
}

func mustEmbedded(t *testing.T) fs.FS {
	t.Helper()
	fsys, ok := webassets.FS()
	if !ok {
		// Go-only CI jobs do not build web/dist, so no frontend is embedded.
		t.Skip("未内嵌前端（未运行 make web-embed），跳过需要内嵌前端的检查")
	}
	return fsys
}

func TestResolveWebFSServesDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><title>disk-app</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	logger, logs := testLogger()
	fsys := resolveWebFS(testGetter(map[string]string{"PANEL_WEB_DIR": dir}), logger)
	if got := readIndex(t, fsys); !strings.Contains(got, "disk-app") {
		t.Fatalf("served %q, want the directory frontend", got)
	}
	if !strings.Contains(logs.String(), "serving web frontend") {
		t.Fatalf("missing info log: %s", logs.String())
	}
}

func TestResolveWebFSLegacyAppWebFallsBackQuietly(t *testing.T) {
	embedded := mustEmbedded(t)
	logger, logs := testLogger()
	fsys := resolveWebFS(testGetter(map[string]string{"PANEL_WEB_DIR": "/app/web"}), logger)
	if got, want := readIndex(t, fsys), readIndex(t, embedded); got != want {
		t.Fatalf("legacy /app/web must fall back to the embedded frontend")
	}
	if !strings.Contains(logs.String(), "已不再需要") {
		t.Fatalf("missing info log for /app/web: %s", logs.String())
	}
	if strings.Contains(logs.String(), "PANEL_WEB_DIR 无效") {
		t.Fatalf("/app/web must not produce an invalid-path warning: %s", logs.String())
	}
}

func TestResolveWebFSInvalidDirWarns(t *testing.T) {
	embedded := mustEmbedded(t)
	dir := t.TempDir() // exists but has no index.html
	logger, logs := testLogger()
	fsys := resolveWebFS(testGetter(map[string]string{"PANEL_WEB_DIR": dir}), logger)
	if got, want := readIndex(t, fsys), readIndex(t, embedded); got != want {
		t.Fatalf("an invalid PANEL_WEB_DIR must fall back to the embedded frontend")
	}
	if !strings.Contains(logs.String(), "PANEL_WEB_DIR 无效") {
		t.Fatalf("missing warning for an invalid PANEL_WEB_DIR: %s", logs.String())
	}
	if !strings.Contains(logs.String(), dir) {
		t.Fatalf("warning should include the invalid directory: %s", logs.String())
	}
}
