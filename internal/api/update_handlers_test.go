package api

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/updates"
)

// signedPublication serves a gh-pages style root with a signed catalog built
// from cat and a signed panel/latest.json.
func signedPublication(t *testing.T, key signing.PrivateKey, cat *catalog.Catalog, latest string) string {
	t.Helper()
	bundle, err := signing.WriteBundle(cat.Dir, cat.Version)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(bundle)
	index := signing.Index{Schema: signing.Schema, Version: cat.Version, PublishedAt: "2026-12-01T00:00:00Z",
		Bundle: signing.BundleRef{Path: "catalog-" + cat.Version + ".tar.gz", Size: int64(len(bundle)), SHA256: hex.EncodeToString(sum[:])}}
	for _, app := range cat.List() {
		index.Apps = append(index.Apps, signing.AppSummary{ID: app.ID, Name: app.Name, Version: app.Version, Category: app.Category})
	}
	indexBody, _ := json.Marshal(index)
	indexSig, _ := signing.Sign(indexBody, key)
	assetName := "1nas-tools_linux_" + runtime.GOARCH + ".tar.gz"
	release, _ := json.Marshal(updates.Release{
		Version:  latest,
		NotesURL: "https://github.com/o/r/releases/tag/v" + latest,
		Image:    "ghcr.io/itecho23/1nas-tools:" + latest,
		UpgradeCommands: map[string]string{
			"docker": "docker compose pull && docker compose up -d",
			"native": "curl -fsSL https://example.com/install.sh | sudo sh -s -- update",
		},
		Assets: map[string]updates.Asset{
			"linux_" + runtime.GOARCH: {
				Name:   assetName,
				URL:    "https://example.com/" + assetName,
				SHA256: strings.Repeat("a", 64),
				Size:   1,
			},
		},
		Checksums: &updates.Checksums{
			URL:          "https://example.com/SHA256SUMS",
			SignatureURL: "https://example.com/SHA256SUMS.sig",
		},
	})
	releaseSig, _ := signing.Sign(release, key)
	files := map[string][]byte{
		"/catalog/stable/index.json":                         indexBody,
		"/catalog/stable/index.json.sig":                     indexSig,
		"/catalog/stable/catalog-" + cat.Version + ".tar.gz": bundle,
		"/panel/latest.json":                                 release,
		"/panel/latest.json.sig":                             releaseSig,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/"
}

func TestCatalogRefreshAndPanelUpdateEndpoints(t *testing.T) {
	key, _ := signing.GenerateKey("test-key")
	ring := signing.Keyring{"test-key": key.Key.Public().(ed25519.PublicKey)}
	source := signedPublication(t, key, upgradedCatalog(t, "5.0.2", "linuxserver/qbittorrent:5.0.2"), "0.9.0")

	env := newTestEnvWith(t, nil, func(options *Options) {
		options.TrustedKeys = ring
		options.Version = "0.2.0"
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, csrf := env.login(t)

	before := decode[updates.CatalogStatus](t, env.request(t, http.MethodGet, "/api/v1/catalog/source", nil, cookie, ""))
	if before.Source != "builtin" || before.Version != "2026.12.2" || len(before.Sources) != 0 {
		t.Fatalf("initial status = %+v", before)
	}
	// Without any source the refresh fails with an actionable message.
	if result := env.request(t, http.MethodPost, "/api/v1/catalog/refresh", nil, cookie, csrf); result.status != http.StatusBadGateway || !strings.Contains(string(result.body), "更新源") {
		t.Fatalf("refresh without sources = %d %s", result.status, result.body)
	}
	// CSRF is required.
	if result := env.request(t, http.MethodPost, "/api/v1/catalog/refresh", nil, cookie, ""); result.status != http.StatusForbidden {
		t.Fatalf("refresh without csrf = %d", result.status)
	}

	patch := map[string]any{"updates": map[string]any{"mirrors": []string{strings.TrimSuffix(source, "/")}}}
	if result := env.request(t, http.MethodPatch, "/api/v1/settings", patch, cookie, csrf); result.status != http.StatusOK {
		t.Fatalf("settings patch = %d %s", result.status, result.body)
	}
	result := env.request(t, http.MethodPost, "/api/v1/catalog/refresh", nil, cookie, csrf)
	if result.status != http.StatusOK {
		t.Fatalf("refresh = %d %s", result.status, result.body)
	}
	after := decode[updates.CatalogStatus](t, result)
	if after.Source != "remote" || after.Version != "2026.12.5" || after.LastResult != updates.ResultUpdated || after.LoadedFrom != source {
		t.Fatalf("after refresh = %+v", after)
	}
	list := decode[catalogListResponse](t, env.request(t, http.MethodGet, "/api/v1/catalog/apps", nil, cookie, ""))
	if list.CatalogVersion != "2026.12.5" || !list.Signature.Verified || list.Signature.KeyID != "test-key" {
		t.Fatalf("catalog list = %s %+v", list.CatalogVersion, list.Signature)
	}
	if !strings.HasPrefix(list.Diagnostics.Dir, filepath.Join(env.cfg.DataDir, "catalog", "remote")) {
		t.Fatalf("remote catalog dir = %s", list.Diagnostics.Dir)
	}

	panel := decode[updates.PanelStatus](t, env.request(t, http.MethodPost, "/api/v1/system/update/check", nil, cookie, csrf))
	if !panel.Available || panel.Latest == nil || panel.Latest.Version != "0.9.0" || panel.Latest.UpgradeCommand == "" {
		t.Fatalf("panel status = %+v", panel)
	}
	cached := decode[updates.PanelStatus](t, env.request(t, http.MethodGet, "/api/v1/system/update", nil, cookie, ""))
	if !cached.Available || cached.CurrentVersion != "0.2.0" {
		t.Fatalf("cached panel status = %+v", cached)
	}

	// Invalid mirrors are rejected by the settings API.
	bad := map[string]any{"updates": map[string]any{"mirrors": []string{"ftp://example.com"}}}
	if result := env.request(t, http.MethodPatch, "/api/v1/settings", bad, cookie, csrf); result.status != http.StatusBadRequest {
		t.Fatalf("bad mirror = %d", result.status)
	}
}
