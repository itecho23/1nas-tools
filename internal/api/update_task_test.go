package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/backup"
	"github.com/itecho23/1nas-tools/internal/model"
)

type updateEnv struct {
	env      *testEnv
	exec     *fakeExecutor
	cookie   *http.Cookie
	csrf     string
	instance instanceItem
	dataFile string
}

// newUpdateEnv deploys qbittorrent 4.6.7, writes a "database" into its config
// mount and switches the catalog to qbittorrent 5.0.2.
func newUpdateEnv(t *testing.T) *updateEnv {
	t.Helper()
	exec := &fakeExecutor{}
	env := newDeployEnv(t, exec)
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-update"))
	var configPath string
	for _, mount := range instance.Mounts {
		if mount.Role == "config" {
			configPath = filepath.Join(env.cfg.HostRoot, mount.HostPath)
		}
	}
	if configPath == "" {
		t.Fatalf("no config mount: %+v", instance.Mounts)
	}
	dataFile := filepath.Join(configPath, "qBittorrent.conf")
	if err := os.MkdirAll(configPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataFile, []byte("schema=4"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.server.Catalogs().Swap(upgradedCatalog(t, "5.0.2", "linuxserver/qbittorrent:5.0.2"))
	return &updateEnv{env: env, exec: exec, cookie: cookie, csrf: csrf, instance: instance, dataFile: dataFile}
}

func (u *updateEnv) startUpdate(t *testing.T, version string) *httpResult {
	t.Helper()
	return u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/update", map[string]any{"targetVersion": version}, u.cookie, u.csrf)
}

func (u *updateEnv) runUpdate(t *testing.T) *model.Task {
	t.Helper()
	result := u.startUpdate(t, "5.0.2")
	if result.status != http.StatusAccepted {
		t.Fatalf("update = %d %s", result.status, result.body)
	}
	return waitTask(t, u.env, decode[taskActionResponse](t, result).TaskID)
}

func (u *updateEnv) compose(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(u.instance.ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (u *updateEnv) detail(t *testing.T) instanceItem {
	t.Helper()
	return decode[instanceItem](t, u.env.request(t, http.MethodGet, "/api/v1/instances/"+u.instance.ID, nil, u.cookie, ""))
}

func TestInstanceUpdateSucceeds(t *testing.T) {
	u := newUpdateEnv(t)
	list := decode[instanceUpdatesResponse](t, u.env.request(t, http.MethodGet, "/api/v1/instances/updates", nil, u.cookie, ""))
	if len(list.Updates) != 1 || list.Updates[0].CurrentVersion != "4.6.7" || list.Updates[0].LatestVersion != "5.0.2" {
		t.Fatalf("updates = %+v", list)
	}
	preview := decode[updatePreview](t, u.env.request(t, http.MethodGet, "/api/v1/instances/"+u.instance.ID+"/update/preview", nil, u.cookie, ""))
	if !preview.Available || preview.Blocked != "" || len(preview.Images) != 1 ||
		preview.Images[0].From != "linuxserver/qbittorrent:4.6.7" || preview.Images[0].To != "linuxserver/qbittorrent:5.0.2" || !preview.AutoBackup {
		t.Fatalf("preview = %+v", preview)
	}
	// A version the user did not see is refused.
	if result := u.startUpdate(t, "9.9.9"); result.status != http.StatusConflict {
		t.Fatalf("stale target = %d %s", result.status, result.body)
	}

	task := u.runUpdate(t)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task = %s %s", task.Status, task.ErrorMessage)
	}
	if text := u.compose(t); !strings.Contains(text, "linuxserver/qbittorrent:5.0.2") {
		t.Fatalf("compose not updated:\n%s", text)
	}
	if detail := u.detail(t); detail.TemplateVersion != "5.0.2" || detail.Status != model.InstanceStatusRunning {
		t.Fatalf("detail = %s %s", detail.TemplateVersion, detail.Status)
	}
	pinned, _, ok := readPinnedApp(u.instance.ComposeDir)
	if !ok || pinned.Version != "5.0.2" {
		t.Fatalf("pinned package = %+v %v", pinned.Version, ok)
	}
	backups := decode[struct {
		Backups []backup.Manifest `json:"backups"`
	}](t, u.env.request(t, http.MethodGet, "/api/v1/instances/"+u.instance.ID+"/backups", nil, u.cookie, ""))
	if len(backups.Backups) != 1 || backups.Backups[0].AppVersion != "4.6.7" || len(backups.Backups[0].Sources) != 2 {
		t.Fatalf("backups = %+v", backups.Backups)
	}
	// Nothing left to update.
	list = decode[instanceUpdatesResponse](t, u.env.request(t, http.MethodGet, "/api/v1/instances/updates", nil, u.cookie, ""))
	if len(list.Updates) != 0 {
		t.Fatalf("updates after update = %+v", list.Updates)
	}
}

func TestInstanceUpdateRollsBack(t *testing.T) {
	cases := map[string]func(u *updateEnv){
		"compose up fails": func(u *updateEnv) { u.exec.upFailures = 1 },
		"health fails":     func(u *updateEnv) { u.exec.healthFailures = 1 },
	}
	for name, breakIt := range cases {
		t.Run(name, func(t *testing.T) {
			u := newUpdateEnv(t)
			before := u.compose(t)
			ups := u.exec.count("up")
			u.exec.mu.Lock()
			breakIt(u)
			// The new version "migrates" the data before it fails.
			u.exec.onUp = func(string) {
				if !strings.Contains(u.compose(t), "5.0.2") {
					return
				}
				_ = os.WriteFile(u.dataFile, []byte("schema=5"), 0o644)
			}
			u.exec.mu.Unlock()

			task := u.runUpdate(t)
			if task.Status != model.TaskStatusFailed || !strings.Contains(task.ErrorMessage, "已回滚") {
				t.Fatalf("task = %s %q", task.Status, task.ErrorMessage)
			}
			if got := u.compose(t); got != before {
				t.Fatalf("compose not restored:\n%s", got)
			}
			if data, _ := os.ReadFile(u.dataFile); string(data) != "schema=4" {
				t.Fatalf("data not restored: %q", data)
			}
			if detail := u.detail(t); detail.TemplateVersion != "4.6.7" || detail.Status != model.InstanceStatusRunning {
				t.Fatalf("detail = %s %s", detail.TemplateVersion, detail.Status)
			}
			if pinned, _, _ := readPinnedApp(u.instance.ComposeDir); pinned.Version != "4.6.7" {
				t.Fatalf("pinned package = %s", pinned.Version)
			}
			// new version up + previous version up again
			if got := u.exec.count("up") - ups; got != 2 {
				t.Fatalf("up calls = %d", got)
			}
		})
	}
}

func TestInstanceUpdatePullFailureKeepsAppRunning(t *testing.T) {
	u := newUpdateEnv(t)
	before := u.compose(t)
	downs := u.exec.count("down")
	u.exec.mu.Lock()
	u.exec.pullErr = errTestUp
	u.exec.mu.Unlock()
	task := u.runUpdate(t)
	if task.Status != model.TaskStatusFailed || task.ErrorCode != "E_COMPOSE_PULL" {
		t.Fatalf("task = %s %s", task.Status, task.ErrorCode)
	}
	if u.exec.count("down") != downs {
		t.Fatal("a failed pull must not stop the running version")
	}
	if u.compose(t) != before || u.detail(t).Status != model.InstanceStatusRunning {
		t.Fatal("instance must be untouched")
	}
	if _, err := os.Stat(filepath.Join(u.instance.ComposeDir, ".update")); !os.IsNotExist(err) {
		t.Fatal("staging directory left behind")
	}
}

func TestInstanceOperationsAreExclusive(t *testing.T) {
	u := newUpdateEnv(t)
	u.exec.mu.Lock()
	u.exec.pullDelay = 2 * time.Second
	u.exec.mu.Unlock()
	result := u.startUpdate(t, "5.0.2")
	if result.status != http.StatusAccepted {
		t.Fatalf("update = %d", result.status)
	}
	taskID := decode[taskActionResponse](t, result).TaskID
	restart := u.env.request(t, http.MethodPost, "/api/v1/instances/"+u.instance.ID+"/actions", map[string]any{"action": "restart"}, u.cookie, u.csrf)
	if restart.status != http.StatusConflict || !strings.Contains(string(restart.body), "正在进行") {
		t.Fatalf("concurrent restart = %d %s", restart.status, restart.body)
	}
	uninstall := u.env.request(t, http.MethodDelete, "/api/v1/instances/"+u.instance.ID, nil, u.cookie, u.csrf)
	if uninstall.status != http.StatusConflict {
		t.Fatalf("concurrent uninstall = %d", uninstall.status)
	}
	// Cancelling while pulling is allowed and leaves the app untouched.
	if cancel := u.env.request(t, http.MethodPost, "/api/v1/tasks/"+taskID+"/cancel", nil, u.cookie, u.csrf); cancel.status != http.StatusAccepted {
		t.Fatalf("cancel = %d %s", cancel.status, cancel.body)
	}
	if task := waitTask(t, u.env, taskID); task.Status != model.TaskStatusCanceled {
		t.Fatalf("task = %s", task.Status)
	}
	if !strings.Contains(u.compose(t), "4.6.7") {
		t.Fatal("cancelled update changed the instance")
	}
}
