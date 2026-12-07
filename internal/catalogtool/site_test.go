package catalogtool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSiteGeneratesAllAssets(t *testing.T) {
	catalogDir := filepath.Join("..", "..", "catalog")
	outDir := filepath.Join(t.TempDir(), "site")

	data, err := BuildSite(catalogDir, outDir, DefaultRepo)
	if err != nil {
		t.Fatalf("BuildSite: %v", err)
	}
	if data.Total < 100 || len(data.Apps) != data.Total {
		t.Fatalf("unexpected site totals: total=%d len(apps)=%d", data.Total, len(data.Apps))
	}

	htmlBytes, err := os.ReadFile(filepath.Join(outDir, "index.html"))
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	htmlStr := string(htmlBytes)
	if strings.Contains(htmlStr, "__APP_COUNT__") || strings.Contains(htmlStr, "__REPO__") {
		t.Fatalf("index.html contains unreplaced placeholders")
	}
	if !strings.Contains(htmlStr, "state.data.appShUrl") || strings.Contains(htmlStr, "appShURL") {
		t.Fatalf("index.html must reference state.data.appShUrl matching JSON field name")
	}
	for _, asset := range []string{"wallpaper.jpg", "favicon.svg"} {
		info, err := os.Stat(filepath.Join(outDir, asset))
		if err != nil || info.Size() == 0 {
			t.Fatalf("expected repo web asset %s to be copied to site outDir: %v", asset, err)
		}
	}

	jsonBytes, err := os.ReadFile(filepath.Join(outDir, "apps.json"))
	if err != nil {
		t.Fatalf("read apps.json: %v", err)
	}
	var parsed SiteData
	if err := json.Unmarshal(jsonBytes, &parsed); err != nil {
		t.Fatalf("unmarshal apps.json: %v", err)
	}
	if parsed.Total != data.Total || parsed.AppShURL != RawAppScriptURL(DefaultRepo) {
		t.Fatalf("parsed apps.json mismatch: total=%d url=%s", parsed.Total, parsed.AppShURL)
	}

	jsBytes, err := os.ReadFile(filepath.Join(outDir, "apps-data.js"))
	if err != nil {
		t.Fatalf("read apps-data.js: %v", err)
	}
	if !strings.HasPrefix(string(jsBytes), "window.__CATALOG_DATA__ = ") {
		t.Fatalf("unexpected apps-data.js header")
	}

	for _, app := range parsed.Apps {
		iconPath := filepath.Join(outDir, filepath.FromSlash(app.Icon))
		info, err := os.Stat(iconPath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("missing or empty icon for %s at %s: %v", app.ID, iconPath, err)
		}
	}
}
