package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebFrontendServing(t *testing.T) {
	web := t.TempDir()
	if err := os.MkdirAll(filepath.Join(web, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(web, "index.html"), []byte("<!doctype html><title>app</title>"), 0o644)
	_ = os.WriteFile(filepath.Join(web, "assets", "index-abc.js"), []byte("console.log(1)"), 0o644)
	_ = os.WriteFile(filepath.Join(web, "favicon.svg"), []byte("<svg/>"), 0o644)
	_ = os.WriteFile(filepath.Join(web, "manifest.webmanifest"), []byte(`{"name":"app"}`), 0o644)
	env := newTestEnvWith(t, nil, func(options *Options) { options.WebFS = os.DirFS(web) })

	cases := []struct {
		path, body, cache, contentType string
		status                         int
	}{
		{"/", "<title>app</title>", "no-store", "", http.StatusOK},
		{"/settings", "<title>app</title>", "no-store", "", http.StatusOK},
		{"/assets/index-abc.js", "console.log", "immutable", "", http.StatusOK},
		{"/favicon.svg", "<svg/>", "max-age=3600", "", http.StatusOK},
		{"/manifest.webmanifest", "name", "max-age=3600", "application/manifest+json", http.StatusOK},
		{"/assets/missing.js", "资源不存在", "", "", http.StatusNotFound},
		{"/api/v1/unknown", "资源不存在", "", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		result := env.request(t, http.MethodGet, tc.path, nil, nil, "")
		if result.status != tc.status || !strings.Contains(string(result.body), tc.body) {
			t.Errorf("%s = %d %q", tc.path, result.status, result.body)
		}
		if tc.cache != "" && !strings.Contains(result.header.Get("Cache-Control"), tc.cache) {
			t.Errorf("%s cache = %q", tc.path, result.header.Get("Cache-Control"))
		}
		if tc.contentType != "" && !strings.Contains(result.header.Get("Content-Type"), tc.contentType) {
			t.Errorf("%s content-type = %q", tc.path, result.header.Get("Content-Type"))
		}
	}
	// ServeMux redirects dot-dot paths to their clean form before any handler runs.
	if result := env.request(t, http.MethodGet, "/../../etc/passwd", nil, nil, ""); result.status != http.StatusTemporaryRedirect || result.header.Get("Location") != "/etc/passwd" {
		t.Errorf("dot-dot path = %d %s", result.status, result.header.Get("Location"))
	}
	if result := env.request(t, http.MethodGet, "/etc/passwd", nil, nil, ""); result.status != http.StatusOK || !strings.Contains(string(result.body), "<title>app</title>") {
		t.Errorf("unknown route must get index.html, got %d", result.status)
	}
}

func TestNoFrontendServesOnlyAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, p := range []string{"/", "/settings", "/index.html"} {
		result := env.request(t, http.MethodGet, p, nil, nil, "")
		if result.status != http.StatusNotFound || !strings.HasPrefix(result.header.Get("Content-Type"), "application/json") {
			t.Fatalf("%s = %d %s, want JSON 404", p, result.status, result.header.Get("Content-Type"))
		}
	}
}

func TestServeWebFileRejectsTraversal(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "secret.txt"), []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	web := filepath.Join(parent, "web")
	if err := os.Mkdir(web, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(web, "index.html"), []byte("ok"), 0o644)

	env := newTestEnvWith(t, nil, func(options *Options) { options.WebFS = os.DirFS(web) })
	for _, rel := range []string{"/../secret.txt", "../secret.txt", "/..", "..", "/./../secret.txt"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if env.server.serveWebFile(rec, req, rel) {
			t.Fatalf("serveWebFile(%q) served %q, want rejection", rel, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "top-secret") {
			t.Fatalf("serveWebFile(%q) leaked a file outside the root", rel)
		}
	}
}
