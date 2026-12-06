package api

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/model"
)

// upgradedCatalog copies the built-in catalog and gives qbittorrent a new
// version and image tag, like a remote catalog refresh would.
func upgradedCatalog(t *testing.T, version, image string) *catalog.Catalog {
	t.Helper()
	src := filepath.Join("..", "..", "catalog")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "index.yaml"), []byte("version: \"2026.12.5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	replaceIn(t, filepath.Join(dst, "apps", "qbittorrent", "app.yaml"), `version: "4.6.7"`, `version: "`+version+`"`)
	replaceIn(t, filepath.Join(dst, "apps", "qbittorrent", "compose.yaml.tmpl"), "linuxserver/qbittorrent:4.6.7", image)
	loaded, err := catalog.LoadDir(dst)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func replaceIn(t *testing.T, path, old, replacement string) {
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

func TestConfigEditUsesPinnedTemplateAfterCatalogSwap(t *testing.T) {
	env := newDeployEnv(t, &fakeExecutor{})
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-pinned"))
	if _, err := os.Stat(filepath.Join(instance.ComposeDir, pinnedDir, "compose.yaml.tmpl")); err != nil {
		t.Fatalf("deploy must pin the template: %v", err)
	}

	env.server.Catalogs().Swap(upgradedCatalog(t, "5.0.2", "linuxserver/qbittorrent:5.0.2"))
	result := env.request(t, http.MethodPut, "/api/v1/instances/"+instance.ID+"/config", map[string]any{
		"env": map[string]string{"WEBUI_PORT": "9092"},
	}, cookie, csrf)
	if result.status != http.StatusAccepted {
		t.Fatalf("update = %d %s", result.status, result.body)
	}
	created := decode[taskActionResponse](t, result)
	if task := waitTask(t, env, created.TaskID); task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task = %s %s", task.Status, task.ErrorMessage)
	}
	compose, err := os.ReadFile(filepath.Join(instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(compose), "linuxserver/qbittorrent:4.6.7") || strings.Contains(string(compose), "5.0.2") {
		t.Fatalf("config edit must keep the pinned image:\n%s", compose)
	}
	if !strings.Contains(string(compose), "WEBUI_PORT=9092") {
		t.Fatalf("config edit not applied:\n%s", compose)
	}

	// A new deployment uses the swapped catalog.
	fresh := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-fresh"))
	data, _ := os.ReadFile(filepath.Join(fresh.ComposeDir, "compose.yaml"))
	if !strings.Contains(string(data), "linuxserver/qbittorrent:5.0.2") || fresh.TemplateVersion != "5.0.2" {
		t.Fatalf("new deployment should use the new catalog (version %q):\n%s", fresh.TemplateVersion, data)
	}
}
