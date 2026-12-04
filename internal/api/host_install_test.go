package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/itecho23/1nas-tools/internal/installmode"
)

// installFakeDocker is a minimal Docker inspect stub keyed by request path.
type installFakeDocker struct {
	responses map[string]string
	err       error
}

func (f *installFakeDocker) Get(_ context.Context, path string, out any) ([]byte, error) {
	body, ok := f.responses[path]
	if !ok {
		if f.err != nil {
			return nil, f.err
		}
		return nil, fmt.Errorf("docker API %s 返回 HTTP 404", path)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(body), out); err != nil {
			return nil, err
		}
	}
	return []byte(body), nil
}

func installInspectJSON(name, source, destination string) string {
	data, _ := json.Marshal(map[string]any{
		"Id":    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"Name":  "/" + name,
		"Image": "sha256:abc",
		"Config": map[string]any{
			"Image":  "echo2341/1nas-tools:0.4.0",
			"Labels": map[string]string{"com.docker.compose.project": "1nas"},
		},
		"Mounts": []map[string]any{
			{"Type": "bind", "Source": source, "Destination": destination, "RW": true},
		},
	})
	return string(data)
}

func installMountInfo(destination string) string {
	return fmt.Sprintf("7 6 0:50 / / rw - overlay overlay rw\n9 7 8:1 /srv/host %s rw - ext4 /dev/sda1 rw\n", destination)
}

type hostInstallResponse struct {
	Install struct {
		Mode         string `json:"mode"`
		ModeSource   string `json:"modeSource"`
		Layout       string `json:"layout"`
		LegacyNotice string `json:"legacyNotice"`
		Self         struct {
			OK     bool   `json:"ok"`
			Name   string `json:"name"`
			Reason string `json:"reason"`
		} `json:"self"`
	} `json:"install"`
	Paths struct {
		InstallMode string `json:"installMode"`
		DataDir     string `json:"dataDir"`
		InstallDir  string `json:"installDir"`
		ConfigDir   string `json:"configDir"`
		ComposeDir  string `json:"composeDir"`
		BackupDir   string `json:"backupDir"`
	} `json:"paths"`
}

func fetchHostInstall(t *testing.T, env *testEnv) hostInstallResponse {
	t.Helper()
	cookie, _ := env.login(t)
	result := env.request(t, http.MethodGet, "/api/v1/host", nil, cookie, "")
	if result.status != http.StatusOK {
		t.Fatalf("host status = %d, body = %s", result.status, result.body)
	}
	var payload hostInstallResponse
	if err := json.Unmarshal(result.body, &payload); err != nil {
		t.Fatalf("decode host: %v (body %s)", err, result.body)
	}
	return payload
}

func TestHostInstallNative(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	payload := fetchHostInstall(t, env)

	if payload.Install.Mode != "native" || payload.Install.ModeSource != "env" {
		t.Fatalf("install mode = %+v", payload.Install)
	}
	if payload.Install.Layout != "same-path" {
		t.Fatalf("layout = %q, want same-path", payload.Install.Layout)
	}
	if payload.Install.Self.OK {
		t.Fatalf("native self.ok = true, want false")
	}
	if payload.Paths.InstallMode != "native" {
		t.Fatalf("paths.installMode = %q", payload.Paths.InstallMode)
	}
	if payload.Paths.DataDir != env.cfg.DataDir {
		t.Fatalf("paths.dataDir = %q, want %q", payload.Paths.DataDir, env.cfg.DataDir)
	}
	if payload.Paths.ComposeDir != filepath.Join(env.cfg.DataDir, "compose") {
		t.Fatalf("paths.composeDir = %q", payload.Paths.ComposeDir)
	}
	if payload.Paths.BackupDir != filepath.Join(env.cfg.DataDir, "backups") {
		t.Fatalf("paths.backupDir = %q", payload.Paths.BackupDir)
	}
	if payload.Paths.InstallDir == "" {
		t.Fatal("native paths.installDir is empty")
	}
	if payload.Paths.ConfigDir != "/etc/1nas-tools" {
		t.Fatalf("paths.configDir = %q", payload.Paths.ConfigDir)
	}
	if strings.Contains(payload.Paths.ComposeDir, "/host") {
		t.Fatalf("native compose dir exposes /host: %q", payload.Paths.ComposeDir)
	}
}

func TestHostInstallSamePath(t *testing.T) {
	// The mount source equals the destination, so process-visible paths are
	// already host paths.
	env := newTestEnvWith(t, nil, func(options *Options) {
		dataDir := options.Config.DataDir
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceEnv}
		options.DockerAPI = &installFakeDocker{responses: map[string]string{
			"/containers/1nas-tools/json": installInspectJSON("1nas-tools", dataDir, dataDir),
		}}
		options.ProcFS = fstest.MapFS{
			"proc/self/mountinfo": &fstest.MapFile{Data: []byte(installMountInfo(dataDir))},
		}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	payload := fetchHostInstall(t, env)

	if payload.Install.Mode != "docker" || payload.Install.Layout != "same-path" {
		t.Fatalf("install = %+v", payload.Install)
	}
	if !payload.Install.Self.OK || payload.Install.Self.Name != "1nas-tools" {
		t.Fatalf("self = %+v", payload.Install.Self)
	}
	if payload.Install.LegacyNotice != "" {
		t.Fatalf("unexpected legacy notice: %q", payload.Install.LegacyNotice)
	}
	if payload.Paths.DataDir != env.cfg.DataDir {
		t.Fatalf("paths.dataDir = %q, want %q", payload.Paths.DataDir, env.cfg.DataDir)
	}
	if payload.Paths.InstallDir != "" || payload.Paths.ConfigDir != "" {
		t.Fatalf("docker paths must omit installDir/configDir: %+v", payload.Paths)
	}
}

func TestHostInstallLegacy(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		// The container-internal data dir differs from its host source.
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceEnv}
		options.DockerAPI = &installFakeDocker{responses: map[string]string{
			"/containers/1nas-tools/json": installInspectJSON("1nas-tools", "/srv/1nas/data", options.Config.DataDir),
		}}
		options.ProcFS = fstest.MapFS{
			"proc/self/mountinfo": &fstest.MapFile{Data: []byte(installMountInfo(options.Config.DataDir))},
		}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	if err := env.store.SetSetting(context.Background(), "data_root", env.cfg.DataDir); err != nil {
		t.Fatalf("set data_root: %v", err)
	}
	payload := fetchHostInstall(t, env)

	if payload.Install.Layout != "legacy" {
		t.Fatalf("layout = %q, want legacy", payload.Install.Layout)
	}
	if payload.Paths.DataDir != "/srv/1nas/data" {
		t.Fatalf("paths.dataDir = %q", payload.Paths.DataDir)
	}
	if payload.Paths.ComposeDir != "/srv/1nas/data/compose" {
		t.Fatalf("paths.composeDir = %q", payload.Paths.ComposeDir)
	}
	if payload.Paths.BackupDir != "/srv/1nas/data/backups" {
		t.Fatalf("paths.backupDir = %q", payload.Paths.BackupDir)
	}
	for _, value := range []string{payload.Paths.DataDir, payload.Paths.ComposeDir, payload.Paths.BackupDir} {
		if strings.Contains(value, env.cfg.DataDir) {
			t.Fatalf("paths still expose the container directory %q: %q", env.cfg.DataDir, value)
		}
	}
	for _, want := range []string{"1.", "2.", "3.", "4.", "DATA_DIR=/srv/1nas/data"} {
		if !strings.Contains(payload.Install.LegacyNotice, want) {
			t.Fatalf("legacy notice %q missing %q", payload.Install.LegacyNotice, want)
		}
	}

	// Settings output uses host paths for the data dir and appdata root.
	cookie, _ := env.login(t)
	settingsResult := env.request(t, http.MethodGet, "/api/v1/settings", nil, cookie, "")
	if settingsResult.status != http.StatusOK {
		t.Fatalf("settings status = %d", settingsResult.status)
	}
	var settingsPayload struct {
		Panel struct {
			DataDir   string `json:"dataDir"`
			BackupDir string `json:"backupDir"`
		} `json:"panel"`
		Files struct {
			Roots []struct {
				ID   string `json:"id"`
				Path string `json:"path"`
			} `json:"roots"`
		} `json:"files"`
	}
	if err := json.Unmarshal(settingsResult.body, &settingsPayload); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if settingsPayload.Panel.DataDir != "/srv/1nas/data" {
		t.Fatalf("settings panel.dataDir = %q", settingsPayload.Panel.DataDir)
	}
	if settingsPayload.Panel.BackupDir != "/srv/1nas/data/backups" {
		t.Fatalf("settings panel.backupDir = %q", settingsPayload.Panel.BackupDir)
	}
	var appDataPath string
	for _, root := range settingsPayload.Files.Roots {
		if root.ID == "appdata" {
			appDataPath = root.Path
		}
	}
	if appDataPath != "/srv/1nas/data/appdata" {
		t.Fatalf("settings appdata root = %q, body = %s", appDataPath, settingsResult.body)
	}
}

func TestHostInstallInspectFailed(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceEnv}
		options.DockerAPI = &installFakeDocker{err: fmt.Errorf("Docker socket 不可用")}
		options.ProcFS = fstest.MapFS{
			"proc/self/mountinfo": &fstest.MapFile{Data: []byte(installMountInfo(options.Config.DataDir))},
		}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	payload := fetchHostInstall(t, env)

	if payload.Install.Layout != "unknown" {
		t.Fatalf("layout = %q, want unknown", payload.Install.Layout)
	}
	if payload.Install.Self.OK {
		t.Fatalf("self.ok = true after inspection failed")
	}
	if payload.Install.Self.Reason == "" {
		t.Fatal("self.reason is empty")
	}
	if payload.Paths.DataDir != env.cfg.DataDir {
		t.Fatalf("paths.dataDir = %q, want identity %q", payload.Paths.DataDir, env.cfg.DataDir)
	}
}
