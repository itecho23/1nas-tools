package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/model"
)

func newDockerModeDeployEnv(t *testing.T, opts struct {
	samePath         bool
	hostDataDir      string
	missingHostRoot  bool
	hostRootReadOnly bool
	extraMounts      [][2]string
}) (*testEnv, *fakeExecutor) {
	t.Helper()
	executor := &fakeExecutor{}
	dockerURL := newFakeDockerAPI(t)

	var env *testEnv
	env = newTestEnvWith(t, func(cfg *config.Config) {
		cfg.DockerHost = dockerURL
		if opts.missingHostRoot {
			cfg.HostRoot = filepath.Join(t.TempDir(), "no-host-mount")
		}
	}, func(options *Options) {
		options.Compose = executor
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceEnv}
		options.HostRootReadOnly = opts.hostRootReadOnly

		hostDataDir := opts.hostDataDir
		if opts.samePath || hostDataDir == "" {
			hostDataDir = options.Config.DataDir
		}
		mounts := [][2]string{{hostDataDir, options.Config.DataDir}}
		if !opts.missingHostRoot {
			mounts = append(mounts, [2]string{"/", options.Config.HostRoot})
		}
		mounts = append(mounts, opts.extraMounts...)
		mountDests := make([]string, 0, len(mounts))
		for _, m := range mounts {
			mountDests = append(mountDests, m[1])
		}
		options.DockerAPI = &installFakeDocker{responses: map[string]string{
			"/containers/" + installmode.DefaultContainerName + "/json": legacyInspectJSON(installmode.DefaultContainerName, mounts),
		}}
		options.ProcFS = fstest.MapFS{
			"proc/self/mountinfo": &fstest.MapFile{Data: []byte(legacyMountInfo(mountDests...))},
		}
	})

	if !opts.missingHostRoot {
		if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "proc", "1"), 0o755); err != nil {
			t.Fatal(err)
		}
		mountsFile := "/dev/sda1 / ext4 rw,relatime 0 0\n/dev/sdb1 /mnt/media ext4 rw,relatime 0 0\n"
		if err := os.WriteFile(filepath.Join(env.cfg.HostRoot, "proc", "1", "mounts"), []byte(mountsFile), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(env.cfg.HostRoot, "mnt", "media", "downloads"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	setupRes := env.request(t, http.MethodPost, "/api/v1/setup", map[string]any{
		"username": "admin",
		"password": testPassword,
	}, nil, "")
	if setupRes.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", setupRes.status, setupRes.body)
	}
	return env, executor
}

// TestDockerModeSamePathMountDeploysDefaultDataRootAndExternalStorage simulates
// the official deploy/docker-compose.yml setup: Same_Path_Mount DATA_DIR (RW) +
// /:/host:ro + /var/run/docker.sock. Both default dataRoot (<DATA_DIR>/appdata)
// and external host paths under /host:ro must deploy cleanly to host Docker.
func TestDockerModeSamePathMountDeploysDefaultDataRootAndExternalStorage(t *testing.T) {
	env, executor := newDockerModeDeployEnv(t, struct {
		samePath         bool
		hostDataDir      string
		missingHostRoot  bool
		hostRootReadOnly bool
		extraMounts      [][2]string
	}{
		samePath:         true,
		hostRootReadOnly: true,
	})
	cookie, csrf := env.login(t)

	// Default dataRoot saved by setup is <DATA_DIR>/appdata — do NOT override it.
	res := env.request(t, http.MethodPost, "/api/v1/deployments", map[string]any{
		"appId":       "qbittorrent",
		"name":        "qb-dood",
		"storageRoot": "/mnt/media",
		"puid":        1000,
		"pgid":        1000,
		"tz":          "Asia/Shanghai",
	}, cookie, csrf)
	if res.status != http.StatusAccepted {
		t.Fatalf("deploy = %d, body = %s", res.status, res.body)
	}
	payload := decode[deploymentResponse](t, res)
	task := waitTask(t, env, payload.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task status = %s, error = %s", task.Status, task.ErrorMessage)
	}
	if executor.count("up") != 1 {
		t.Fatalf("compose up count = %d, want 1", executor.count("up"))
	}

	// Verify rendered compose.yaml references the real host paths.
	list, err := env.server.Instances().List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("instances = %+v, err = %v", list, err)
	}
	composeBytes, err := os.ReadFile(filepath.Join(list[0].ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose.yaml: %v", err)
	}
	composeText := string(composeBytes)
	wantConfigHost := filepath.Join(env.cfg.DataDir, "appdata", "qbittorrent")
	if !strings.Contains(composeText, wantConfigHost+":/config") {
		t.Fatalf("compose.yaml missing host config mount %q:\n%s", wantConfigHost, composeText)
	}
	if strings.Contains(composeText, "appdata/appdata") {
		t.Fatalf("compose.yaml should not nest appdata/appdata:\n%s", composeText)
	}
	if !strings.Contains(composeText, "/mnt/media/downloads:/downloads") {
		t.Fatalf("compose.yaml missing external host downloads mount:\n%s", composeText)
	}
	if _, err := os.Stat(wantConfigHost); err != nil {
		t.Fatalf("expected config dir created directly on RW DATA_DIR mount %s: %v", wantConfigHost, err)
	}

	// Backup and restore sources must resolve to the writable container path
	// rather than /host:ro so backup/restore also work in Docker mode.
	app, _, _, ok := env.server.instanceApp(list[0])
	if !ok {
		t.Fatal("instanceApp not found")
	}
	sources, err := env.server.backupSources(list[0], app)
	if err != nil {
		t.Fatalf("backupSources in docker mode: %v", err)
	}
	foundConfig := false
	for _, src := range sources {
		if src.Name == "mount:config" {
			foundConfig = true
			if strings.HasPrefix(src.Path, env.cfg.HostRoot) {
				t.Fatalf("backup source resolved under read-only HostRoot %q, want direct RW bind mount", src.Path)
			}
		}
	}
	if !foundConfig {
		t.Fatalf("backupSources missing mount:config: %+v", sources)
	}
}

// TestDockerModeLegacyMountTranslatesContainerPathsToHostPaths simulates a user
// who ran `docker run -v /opt/1nas:/data -v /var/run/docker.sock:/var/run/docker.sock`
// (different container vs host DataDir). Setup and deployment must emit the real
// host path (/opt/1nas/appdata/...) into compose.yaml for the host Docker daemon
// while creating/managing files through the container mount (/data/appdata/...).
func TestDockerModeLegacyMountTranslatesContainerPathsToHostPaths(t *testing.T) {
	hostDataDir := "/opt/1nas-host"
	env, executor := newDockerModeDeployEnv(t, struct {
		samePath         bool
		hostDataDir      string
		missingHostRoot  bool
		hostRootReadOnly bool
		extraMounts      [][2]string
	}{
		samePath:         false,
		hostDataDir:      hostDataDir,
		hostRootReadOnly: true,
	})
	cookie, csrf := env.login(t)

	statusRes := env.request(t, http.MethodGet, "/api/v1/setup/status", nil, nil, "")
	setupStatus := decode[setupStatusResponse](t, statusRes)
	if setupStatus.DataRoot != hostDataDir+"/appdata" {
		t.Fatalf("setup status dataRoot = %q, want %q", setupStatus.DataRoot, hostDataDir+"/appdata")
	}

	// Deploy a custom Docker app even if caller passes container path or empty dataRoot.
	res := env.request(t, http.MethodPost, "/api/v1/deployments/custom", map[string]any{
		"name": "my-nginx-host",
		"app": map[string]any{
			"mode":        "form",
			"name":        "My Nginx",
			"category":    "tools",
			"description": "Custom nginx deployed to host Docker",
			"image":       "nginx:1.27-alpine",
			"ports": []map[string]any{
				{"name": "web", "container": 80, "prefer": 18080, "protocol": "http"},
			},
			"mounts": []map[string]any{
				{"name": "html", "target": "/usr/share/nginx/html", "default": "${APPDATA}/my-nginx", "mode": "rw", "create": true},
			},
		},
	}, cookie, csrf)
	if res.status != http.StatusAccepted {
		t.Fatalf("custom deploy = %d, body = %s", res.status, res.body)
	}
	payload := decode[deploymentResponse](t, res)
	task := waitTask(t, env, payload.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("custom task status = %s, error = %s", task.Status, task.ErrorMessage)
	}
	if executor.count("up") != 1 {
		t.Fatalf("compose up count = %d, want 1", executor.count("up"))
	}

	list, err := env.server.Instances().List(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("instances = %+v, err = %v", list, err)
	}
	composeBytes, err := os.ReadFile(filepath.Join(list[0].ComposeDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose.yaml: %v", err)
	}
	composeText := string(composeBytes)
	wantHostMount := hostDataDir + "/appdata/my-nginx:/usr/share/nginx/html"
	if !strings.Contains(composeText, wantHostMount) {
		t.Fatalf("compose.yaml should bind real host path %q, got:\n%s", wantHostMount, composeText)
	}
	if strings.Contains(composeText, "appdata/appdata") {
		t.Fatalf("compose.yaml should not nest appdata/appdata:\n%s", composeText)
	}
	if strings.Contains(composeText, env.cfg.DataDir) {
		t.Fatalf("compose.yaml leaked container-only DataDir %q:\n%s", env.cfg.DataDir, composeText)
	}
	// Directory was actually created inside the container's mapped DataDir with
	// 0755 permissions (non-PUID app like nginx can traverse/read without 403).
	wantContainerDir := filepath.Join(env.cfg.DataDir, "appdata", "my-nginx")
	stat, err := os.Stat(wantContainerDir)
	if err != nil {
		t.Fatalf("expected dir created inside container DataDir %s: %v", wantContainerDir, err)
	}
	if perm := stat.Mode().Perm(); perm != 0o755 {
		t.Fatalf("non-PUID mount dir perm = %o, want 755", perm)
	}
}

// TestDockerModeWithoutHostRootDeploysAppsToHostDocker verifies that running
// 1NAS-TOOLS in Docker with only docker.sock + DATA_DIR (no -v /:/host:ro) still
// deploys apps cleanly to the host Docker engine.
func TestDockerModeWithoutHostRootDeploysAppsToHostDocker(t *testing.T) {
	env, executor := newDockerModeDeployEnv(t, struct {
		samePath         bool
		hostDataDir      string
		missingHostRoot  bool
		hostRootReadOnly bool
		extraMounts      [][2]string
	}{
		samePath:        true,
		missingHostRoot: true,
	})
	cookie, csrf := env.login(t)

	res := env.request(t, http.MethodPost, "/api/v1/deployments", map[string]any{
		"appId":       "qbittorrent",
		"name":        "qb-no-host-root",
		"storageRoot": "/mnt/external-nas",
		"puid":        1000,
		"pgid":        1000,
		"tz":          "Asia/Shanghai",
	}, cookie, csrf)
	if res.status != http.StatusAccepted {
		t.Fatalf("deploy without /host = %d, body = %s", res.status, res.body)
	}
	payload := decode[deploymentResponse](t, res)
	task := waitTask(t, env, payload.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("task status = %s, error = %s", task.Status, task.ErrorMessage)
	}
	if executor.count("up") != 1 {
		t.Fatalf("compose up count = %d, want 1", executor.count("up"))
	}

	// Host browse should still work virtually to reach mounted DATA_DIR.
	browse := env.request(t, http.MethodGet, "/api/v1/host/browse?path=/", nil, cookie, "")
	if browse.status != http.StatusOK {
		t.Fatalf("browse / without /host = %d, body = %s", browse.status, browse.body)
	}
	// Verify /host was NOT accidentally created inside the container filesystem.
	if _, statErr := os.Stat(env.cfg.HostRoot); !os.IsNotExist(statErr) {
		t.Fatalf("missing HostRoot should not be created on disk, stat err = %v", statErr)
	}
}

// TestDockerModeDozzleWithDockerSocketDeploys verifies that catalog apps
// declaring docker_socket risk (like dozzle) pass preflightMounts and deploy
// cleanly onto host Docker.
func TestDockerModeDozzleWithDockerSocketDeploys(t *testing.T) {
	env, executor := newDockerModeDeployEnv(t, struct {
		samePath         bool
		hostDataDir      string
		missingHostRoot  bool
		hostRootReadOnly bool
		extraMounts      [][2]string
	}{
		samePath:         true,
		hostRootReadOnly: true,
	})
	cookie, csrf := env.login(t)

	res := env.request(t, http.MethodPost, "/api/v1/deployments", map[string]any{
		"appId": "dozzle",
		"name":  "dozzle-host",
	}, cookie, csrf)
	if res.status != http.StatusAccepted {
		t.Fatalf("deploy dozzle = %d, body = %s", res.status, res.body)
	}
	payload := decode[deploymentResponse](t, res)
	task := waitTask(t, env, payload.TaskID)
	if task.Status != model.TaskStatusSucceeded {
		t.Fatalf("dozzle task status = %s, error = %s", task.Status, task.ErrorMessage)
	}
	if executor.count("up") != 1 {
		t.Fatalf("compose up count = %d, want 1", executor.count("up"))
	}
}
