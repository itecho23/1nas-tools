package api

import (
	"net/http"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

func TestCatalogAPIUnauthorized(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, path := range []string{"/api/v1/catalog/apps", "/api/v1/catalog/apps/qbittorrent"} {
		result := env.request(t, http.MethodGet, path, nil, nil, "")
		if result.status != http.StatusUnauthorized {
			t.Fatalf("%s status = %d", path, result.status)
		}
		if body := decodeError(t, result); body.Code != CodeUnauthorized {
			t.Fatalf("%s code = %s", path, body.Code)
		}
	}
}

func TestCatalogAPIListAndDetail(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, _ := env.login(t)

	list := env.request(t, http.MethodGet, "/api/v1/catalog/apps", nil, cookie, "")
	if list.status != http.StatusOK {
		t.Fatalf("catalog list status = %d, body = %s", list.status, list.body)
	}
	payload := decode[catalogListResponse](t, list)
	if payload.CatalogVersion == "" {
		t.Fatal("缺少 catalogVersion")
	}
	if payload.Signature.Verified || payload.Signature.Status != "builtin" {
		t.Fatalf("signature = %+v", payload.Signature)
	}
	if payload.Count < 198 || len(payload.Apps) != payload.Count {
		t.Fatalf("catalog count = %d / %d, want at least 198 built-in apps", payload.Count, len(payload.Apps))
	}
	if payload.Diagnostics.Dir == "" || payload.Diagnostics.Error != "" {
		t.Fatalf("diagnostics = %+v", payload.Diagnostics)
	}
	seen := map[string]bool{}
	for _, item := range payload.Apps {
		if item.ID == "" || item.Name == "" || item.Category == "" || item.Version == "" {
			t.Fatalf("应用字段不完整: %+v", item.App)
		}
		if len(item.Ports) == 0 || len(item.Mounts) == 0 || len(item.Env) == 0 {
			t.Fatalf("应用 %s 的 ports/mounts/env 为空", item.ID)
		}
		if item.Compatibility.Status == "" || len(item.Compatibility.Checks) == 0 {
			t.Fatalf("应用 %s 缺少兼容性结果", item.ID)
		}
		if item.Origin != catalog.SourceBuiltin {
			t.Fatalf("应用 %s 来源 = %q, want builtin", item.ID, item.Origin)
		}
		if item.Compose != "compose.yaml.tmpl" {
			t.Fatalf("应用 %s compose = %q", item.ID, item.Compose)
		}
		seen[item.ID] = true
	}
	if !seen["qbittorrent"] || !seen["home-assistant"] {
		t.Fatalf("catalog missing expected apps: %+v", seen)
	}

	media := env.request(t, http.MethodGet, "/api/v1/catalog/apps?category=media", nil, cookie, "")
	if media.status != http.StatusOK {
		t.Fatalf("category filter status = %d", media.status)
	}
	mediaPayload := decode[catalogListResponse](t, media)
	if mediaPayload.Count < 5 || len(mediaPayload.Apps) != mediaPayload.Count {
		t.Fatalf("media count = %d, body = %s", mediaPayload.Count, media.body)
	}
	for _, item := range mediaPayload.Apps {
		if item.Category != "media" {
			t.Fatalf("category filter returned %s", item.Category)
		}
	}

	statusFilter := env.request(t, http.MethodGet, "/api/v1/catalog/apps?status=incompatible", nil, cookie, "")
	if statusFilter.status != http.StatusOK {
		t.Fatalf("status filter status = %d", statusFilter.status)
	}
	statusPayload := decode[catalogListResponse](t, statusFilter)
	for _, item := range statusPayload.Apps {
		if item.Compatibility.Status != catalog.CompatibilityIncompatible {
			t.Fatalf("status filter returned %s", item.Compatibility.Status)
		}
	}

	// The app store only contains built-in apps: asking for custom apps is a
	// client error now that custom Docker apps are deployed directly.
	customSource := env.request(t, http.MethodGet, "/api/v1/catalog/apps?source=custom", nil, cookie, "")
	if customSource.status != http.StatusBadRequest {
		t.Fatalf("source=custom status = %d", customSource.status)
	}
	builtinSource := env.request(t, http.MethodGet, "/api/v1/catalog/apps?source=builtin", nil, cookie, "")
	if builtinSource.status != http.StatusOK || decode[catalogListResponse](t, builtinSource).Count != payload.Count {
		t.Fatalf("source=builtin status = %d", builtinSource.status)
	}

	invalid := env.request(t, http.MethodGet, "/api/v1/catalog/apps?status=unknown", nil, cookie, "")
	if invalid.status != http.StatusBadRequest {
		t.Fatalf("invalid status = %d", invalid.status)
	}
	if body := decodeError(t, invalid); body.Code != CodeInvalidRequest {
		t.Fatalf("invalid status code = %s", body.Code)
	}

	detail := env.request(t, http.MethodGet, "/api/v1/catalog/apps/qbittorrent", nil, cookie, "")
	if detail.status != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", detail.status, detail.body)
	}
	detailPayload := decode[catalogAppDetailResponse](t, detail)
	if detailPayload.ID != "qbittorrent" || detailPayload.Name != "qBittorrent" {
		t.Fatalf("detail payload = %+v", detailPayload.App)
	}
	if detailPayload.CatalogVersion != payload.CatalogVersion {
		t.Fatalf("detail catalog version = %q", detailPayload.CatalogVersion)
	}
	if detailPayload.Compatibility.Status == "" {
		t.Fatal("detail missing compatibility")
	}
	if detailPayload.Compatibility.Checks == nil {
		t.Fatal("detail compatibility checks missing")
	}

	missing := env.request(t, http.MethodGet, "/api/v1/catalog/apps/not-found", nil, cookie, "")
	if missing.status != http.StatusNotFound {
		t.Fatalf("missing app status = %d", missing.status)
	}
	if body := decodeError(t, missing); body.Code != CodeNotFound {
		t.Fatalf("missing app code = %s", body.Code)
	}
}
