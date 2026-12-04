package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
)

// legacyInspectJSON builds a Docker inspect response with the given
// source/destination mount pairs for the legacy "./data:/data" layout.
func legacyInspectJSON(name string, mounts [][2]string) string {
	entries := make([]map[string]any, 0, len(mounts))
	for _, mount := range mounts {
		entries = append(entries, map[string]any{
			"Type": "bind", "Source": mount[0], "Destination": mount[1], "RW": true,
		})
	}
	data, _ := json.Marshal(map[string]any{
		"Id":    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"Name":  "/" + name,
		"Image": "sha256:abc",
		"Config": map[string]any{
			"Image":  "echo2341/1nas-tools:0.4.0",
			"Labels": map[string]string{"com.docker.compose.project": "1nas"},
		},
		"Mounts": entries,
	})
	return string(data)
}

// legacyMountInfo renders /proc/self/mountinfo entries so InspectSelf accepts
// the inspected container's mount destinations.
func legacyMountInfo(destinations ...string) string {
	var b strings.Builder
	b.WriteString("7 6 0:50 / / rw - overlay overlay rw\n")
	for i, destination := range destinations {
		fmt.Fprintf(&b, "9 %d 8:1 /srv/host%d %s rw - ext4 /dev/sda1 rw\n", i+7, i, destination)
	}
	return b.String()
}

// newLegacyInstanceEnv is a Docker_Deployment whose Data_Dir is the legacy
// container path /data, mounted from /srv/1nas/data, with the read-only host
// root at /host.
func newLegacyInstanceEnv(t *testing.T) *testEnv {
	t.Helper()
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceEnv}
		options.DockerAPI = &installFakeDocker{responses: map[string]string{
			"/containers/" + installmode.DefaultContainerName + "/json": legacyInspectJSON(
				installmode.DefaultContainerName,
				[][2]string{{"/srv/1nas/data", "/data"}, {"/", "/host"}},
			),
		}}
		options.ProcFS = fstest.MapFS{
			"proc/self/mountinfo": &fstest.MapFile{Data: []byte(legacyMountInfo("/data", "/host"))},
		}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	return env
}

func seedInstance(t *testing.T, env *testEnv, id, name, composeDir string, mounts []model.InstanceMount) {
	t.Helper()
	for i := range mounts {
		mounts[i].InstanceID = id
	}
	if _, err := env.server.instances.Create(context.Background(), instances.CreateParams{
		ID:              id,
		AppID:           "qbittorrent",
		TemplateVersion: "4.6.7",
		Name:            name,
		ComposeDir:      composeDir,
		Mounts:          mounts,
	}); err != nil {
		t.Fatalf("seed instance %s: %v", id, err)
	}
}

func instanceByID(t *testing.T, items []instanceItem, id string) instanceItem {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("instance %s missing from list", id)
	return instanceItem{}
}

// TestInstancesLegacyLayoutReturnsHostPaths covers Requirement 3.7/3.8: the
// instance list, detail and config endpoints must not expose container paths
// (/data/...) or the read-only host root (/host/...) in a legacy layout.
func TestInstancesLegacyLayoutReturnsHostPaths(t *testing.T) {
	env := newLegacyInstanceEnv(t)
	// The config endpoint needs a process-visible compose directory, so that
	// instance keeps its real path while its mount rows use container paths.
	configDir := filepath.Join(env.cfg.DataDir, "compose", "inst_config")
	if err := os.MkdirAll(configDir, 0o750); err != nil {
		t.Fatal(err)
	}
	compose := "services:\n  app:\n    image: lscr.io/linuxserver/qbittorrent:4.6.7\n"
	if err := os.WriteFile(filepath.Join(configDir, "compose.yaml"), []byte(compose), 0o640); err != nil {
		t.Fatal(err)
	}
	snapshot := `{"version":1,"instanceId":"inst_config","appId":"qbittorrent","source":"builtin","instanceName":"config-app","ports":[],"mounts":[],"env":{},"extraEnv":{},"secretKeys":[]}`
	if err := os.WriteFile(filepath.Join(configDir, configFile), []byte(snapshot), 0o640); err != nil {
		t.Fatal(err)
	}

	seedInstance(t, env, "inst_paths", "paths-app", "/data/compose/inst_paths", []model.InstanceMount{
		{Role: "config", HostPath: "/data/appdata/inst_paths", Target: "/config", Mode: "rw"},
		{Role: "downloads", HostPath: "/host/media/downloads", Target: "/downloads", Mode: "rw"},
		{Role: "movies", HostPath: "/media/movies", Target: "/media", Mode: "ro"},
	})
	seedInstance(t, env, "inst_config", "config-app", configDir, []model.InstanceMount{
		{Role: "config", HostPath: "/data/appdata/config-app", Target: "/config", Mode: "rw"},
	})

	cookie, _ := env.login(t)

	list := env.request(t, http.MethodGet, "/api/v1/instances", nil, cookie, "")
	if list.status != http.StatusOK {
		t.Fatalf("list status = %d, body = %s", list.status, list.body)
	}
	assertNoContainerPaths(t, list.body)
	items := decode[instanceListResponse](t, list).Instances
	paths := instanceByID(t, items, "inst_paths")
	if paths.ComposeDir != "/srv/1nas/data/compose/inst_paths" {
		t.Fatalf("list composeDir = %q", paths.ComposeDir)
	}
	got := map[string]string{}
	for _, mount := range paths.Mounts {
		got[mount.Role] = mount.HostPath
	}
	want := map[string]string{
		"config":    "/srv/1nas/data/appdata/inst_paths",
		"downloads": "/media/downloads",
		"movies":    "/media/movies",
	}
	for role, path := range want {
		if got[role] != path {
			t.Fatalf("list mount %s = %q, want %q", role, got[role], path)
		}
	}

	detail := env.request(t, http.MethodGet, "/api/v1/instances/inst_paths", nil, cookie, "")
	if detail.status != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", detail.status, detail.body)
	}
	assertNoContainerPaths(t, detail.body)
	item := decode[instanceItem](t, detail)
	if item.ComposeDir != "/srv/1nas/data/compose/inst_paths" {
		t.Fatalf("detail composeDir = %q", item.ComposeDir)
	}
	for _, mount := range item.Mounts {
		if strings.HasPrefix(mount.HostPath, "/data/") || strings.HasPrefix(mount.HostPath, "/host/") {
			t.Fatalf("detail mount %s leaks container path %q", mount.Role, mount.HostPath)
		}
	}

	config := env.request(t, http.MethodGet, "/api/v1/instances/inst_config/config", nil, cookie, "")
	if config.status != http.StatusOK {
		t.Fatalf("config status = %d, body = %s", config.status, config.body)
	}
	assertNoContainerPaths(t, config.body)
	configPayload := decode[instanceConfigResponse](t, config)
	found := false
	for _, mount := range configPayload.Mounts {
		if mount.Role == "config" {
			found = true
			if mount.HostPath != "/srv/1nas/data/appdata/config-app" {
				t.Fatalf("config mount hostPath = %q", mount.HostPath)
			}
		}
	}
	if !found {
		t.Fatalf("config response has no config mount: %+v", configPayload.Mounts)
	}

	// Responses only: the stored record keeps the container paths.
	stored, err := env.server.instances.Get(context.Background(), "inst_paths")
	if err != nil {
		t.Fatal(err)
	}
	if stored.ComposeDir != "/data/compose/inst_paths" {
		t.Fatalf("stored composeDir was rewritten: %q", stored.ComposeDir)
	}
	for _, mount := range stored.Mounts {
		if strings.Contains(mount.HostPath, "/srv/1nas/data") {
			t.Fatalf("stored mount %s was rewritten: %q", mount.Role, mount.HostPath)
		}
	}
}

// assertNoContainerPaths rejects JSON string values that start with a
// container-internal /data/ path or the /host root prefix.
func assertNoContainerPaths(t *testing.T, body []byte) {
	t.Helper()
	for _, prefix := range []string{`"/data/`, `"/host/`, `"/host"`} {
		if strings.Contains(string(body), prefix) {
			t.Fatalf("response contains container path %s: %s", prefix, body)
		}
	}
}

// TestInstancesNativeLayoutUnchanged keeps the identity behaviour explicit:
// native deployments return the stored paths verbatim.
func TestInstancesNativeLayoutUnchanged(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	composeDir := filepath.Join(env.cfg.DataDir, "compose", "inst_native")
	seedInstance(t, env, "inst_native", "native-app", composeDir, []model.InstanceMount{
		{Role: "config", HostPath: filepath.Join(env.cfg.DataDir, "appdata", "native-app"), Target: "/config", Mode: "rw"},
	})
	cookie, _ := env.login(t)
	result := env.request(t, http.MethodGet, "/api/v1/instances/inst_native", nil, cookie, "")
	if result.status != http.StatusOK {
		t.Fatalf("detail status = %d, body = %s", result.status, result.body)
	}
	item := decode[instanceItem](t, result)
	if item.ComposeDir != composeDir {
		t.Fatalf("native composeDir = %q, want %q", item.ComposeDir, composeDir)
	}
	if len(item.Mounts) != 1 || item.Mounts[0].HostPath != filepath.Join(env.cfg.DataDir, "appdata", "native-app") {
		t.Fatalf("native mounts = %+v", item.Mounts)
	}
}
