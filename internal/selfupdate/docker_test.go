package selfupdate

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
)

const (
	dockerFailNone = iota
	dockerFailInspect
	dockerFailStop
	dockerFailRename
	dockerFailCreate
	dockerFailStart
	dockerFailHealth
	dockerFailCompose
)

// dockerUpdateCase is one randomly generated docker update with a random
// number of application containers and an optional injected failure point.
type dockerUpdateCase struct {
	AppCount int
	Compose  bool
	FailAt   int
}

// Generate implements quick.Generator.
func (dockerUpdateCase) Generate(r *rand.Rand, size int) reflect.Value {
	c := dockerUpdateCase{
		AppCount: r.Intn(7),
		Compose:  r.Intn(2) == 0,
		FailAt:   r.Intn(8),
	}
	if c.Compose {
		switch c.FailAt {
		case dockerFailRename, dockerFailCreate, dockerFailStart:
			c.FailAt = dockerFailNone
		}
	} else if c.FailAt == dockerFailCompose {
		c.FailAt = dockerFailNone
	}
	return reflect.ValueOf(c)
}

// dockerTestScenario is a fully seeded fake Docker environment.
type dockerTestScenario struct {
	opts        DockerOptions
	fake        *FakeDocker
	store       *Store
	oldID       string
	oldRef      string
	newRef      string
	apps        []FakeContainer
	dataDir     string
	dbFiles     map[string][]byte
	compose     *dockerTestRunner
	composeDir  string
	composePath string
}

type dockerTestRunner struct {
	calls []dockerTestCall
	fn    func(ctx context.Context, dir, name string, args []string, env []string) error
}

type dockerTestCall struct {
	Dir  string
	Name string
	Args []string
	Env  []string
}

func (r *dockerTestRunner) Run(ctx context.Context, dir, name string, args []string, env []string) error {
	r.calls = append(r.calls, dockerTestCall{
		Dir:  dir,
		Name: name,
		Args: append([]string(nil), args...),
		Env:  append([]string(nil), env...),
	})
	if r.fn != nil {
		return r.fn(ctx, dir, name, args, env)
	}
	return nil
}

func dockerTestScenarioFor(t *testing.T, c dockerUpdateCase) dockerTestScenario {
	t.Helper()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	oldRef := "repo/1nas-tools:1.0.0"
	newRef := "repo/1nas-tools:2.0.0"

	dbFiles := map[string][]byte{
		datalayout.DB:          []byte("sqlite-db-before"),
		datalayout.DB + "-wal": []byte("sqlite-wal-before"),
	}
	for name, content := range dbFiles {
		if err := os.WriteFile(filepath.Join(dataDir, name), content, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	store := New(dataDir, WithClock(func() time.Time { return now }))
	if err := store.Ensure(); err != nil {
		t.Fatalf("store.Ensure: %v", err)
	}
	if err := store.WriteCurrent(UpdateState{
		ID:          "0123456789abcdef",
		Mode:        "docker",
		Trigger:     "manual",
		From:        "1.0.0",
		To:          "2.0.0",
		Phase:       PhaseStarting,
		StartedAt:   now,
		HeartbeatAt: now,
		Image:       newRef,
	}); err != nil {
		t.Fatalf("WriteCurrent: %v", err)
	}

	oldImage := ImageInspect{
		ID:           "sha256:old-image",
		RepoTags:     []string{oldRef},
		Architecture: "amd64",
		Config: ImageConfig{Env: []string{
			"PANEL_DATA_DIR=/data",
			"PANEL_PORT=9080",
			"TZ=UTC",
		}},
	}
	newImage := ImageInspect{
		ID:           "sha256:new-image",
		RepoTags:     []string{newRef},
		Architecture: "amd64",
		Config: ImageConfig{Env: []string{
			"PANEL_DATA_DIR=/data",
			"PANEL_PORT=9080",
			"TZ=Etc/UTC",
		}},
	}
	fake := NewFakeDocker()
	fake.AddImage(oldRef, oldImage)
	fake.AddImage(newRef, newImage)

	labels := map[string]string{
		"org.example.component": "panel",
		LabelUpdateID:           "0123456789abcdef",
	}
	var composeDir, composePath string
	if c.Compose {
		composeDir = t.TempDir()
		composePath = filepath.Join(composeDir, "docker-compose.yml")
		content := "services:\n  panel:\n    image: ${PANEL_IMAGE:-repo/1nas-tools:latest}\n"
		if err := os.WriteFile(composePath, []byte(content), 0o600); err != nil {
			t.Fatalf("write compose file: %v", err)
		}
		labels[LabelComposeProject] = "1nas-tools"
		labels[LabelComposeService] = "panel"
		labels[LabelComposeWorkingDir] = composeDir
		labels[LabelComposeConfigFiles] = composePath
	}
	oldInspect := ContainerInspect{
		ID:    "panel-old",
		Name:  "/1nas-tools",
		Image: "sha256:old-image",
		State: ContainerState{Status: "running", Running: true},
		Config: ContainerConfig{
			Hostname: "panel-host",
			Image:    oldRef,
			Env:      []string{"PANEL_DATA_DIR=/data", "PANEL_PORT=9080", "TZ=Asia/Shanghai"},
			Cmd:      []string{"serve"},
			Labels:   labels,
			ExposedPorts: map[string]struct{}{
				"9080/tcp": {},
			},
		},
		HostConfig: json.RawMessage(`{"Binds":["/srv/panel:/data","/var/run/docker.sock:/var/run/docker.sock"],"RestartPolicy":{"Name":"unless-stopped"},"PortBindings":{"9080/tcp":[{"HostIp":"0.0.0.0","HostPort":"9080"}]},"SecurityOpt":["no-new-privileges"]}`),
		Mounts: []ContainerMount{
			{Type: "bind", Source: "/srv/panel", Destination: "/data", RW: true},
			{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: true},
		},
		NetworkSettings: ContainerNetworkSettings{Networks: map[string]ContainerNetwork{
			"panel-net": {Aliases: []string{"1nas-tools"}, IPAddress: "10.0.0.2"},
		}},
	}
	oldID := fake.AddContainer(oldInspect, true)

	var apps []FakeContainer
	for i := 0; i < c.AppCount; i++ {
		id := "app-" + string(rune('a'+i))
		fake.AddContainer(ContainerInspect{
			ID:    id,
			Name:  "/app-" + string(rune('a'+i)),
			Image: "sha256:app",
			State: ContainerState{Status: "running", Running: true},
			Config: ContainerConfig{
				Image:  "example/app:" + string(rune('a'+i)),
				Labels: map[string]string{"role": "application"},
			},
			HostConfig: json.RawMessage(`{}`),
		}, true)
	}
	for _, container := range fake.Containers() {
		if strings.HasPrefix(container.Inspect.ID, "app-") {
			apps = append(apps, container)
		}
	}

	if method, ok := FakeDockerErrors[fakeFailureName(c.FailAt)]; ok && method != "" {
		// A single failing call models a transient error and lets rollback
		// recover, which is what Requirement 12.7 promises.
		fake.FailOnce(method, ErrInjected)
	}

	runner := &dockerTestRunner{}
	if c.Compose {
		composeFailed := false
		runner.fn = func(ctx context.Context, dir, name string, args []string, env []string) error {
			if c.FailAt == dockerFailCompose && !composeFailed {
				composeFailed = true
				return ErrInjected
			}
			noStart := dockerTestHasArg(args, "--no-start")
			for _, entry := range env {
				if image, ok := strings.CutPrefix(entry, "PANEL_IMAGE="); ok {
					fake.SetContainerImage("1nas-tools", image)
					if noStart {
						fake.SetContainerRunning("1nas-tools", false)
					}
				}
			}
			if dockerTestHasArg(args, "start") {
				fake.SetContainerRunning("1nas-tools", true)
			}
			return nil
		}
	}
	probe := func(ctx context.Context, ip string, port int) (string, error) {
		if c.FailAt == dockerFailHealth {
			return "", ErrInjected
		}
		return "2.0.0", nil
	}

	return dockerTestScenario{
		opts: DockerOptions{
			Docker:            fake,
			Store:             store,
			ContainerID:       oldID,
			Target:            "2.0.0",
			Image:             newRef,
			DataDir:           dataDir,
			Port:              9080,
			Compose:           runner,
			Health:            probe,
			Now:               func() time.Time { return now },
			HealthTimeout:     30 * time.Millisecond,
			HealthInterval:    2 * time.Millisecond,
			HeartbeatInterval: time.Hour,
			StopTimeout:       time.Second,
		},
		fake:        fake,
		store:       store,
		oldID:       oldID,
		oldRef:      oldRef,
		newRef:      newRef,
		apps:        apps,
		dataDir:     dataDir,
		dbFiles:     dbFiles,
		compose:     runner,
		composeDir:  composeDir,
		composePath: composePath,
	}
}

func fakeFailureName(failAt int) string {
	switch failAt {
	case dockerFailInspect:
		return "inspect"
	case dockerFailStop:
		return "stop"
	case dockerFailRename:
		return "rename"
	case dockerFailCreate:
		return "create"
	case dockerFailStart:
		return "start"
	}
	return ""
}

func TestDockerUpdateRollbackRestoresPanel(t *testing.T) {
	if testing.Short() {
		t.Skip("property test skipped in -short mode")
	}
	// Feature: docker-and-native-linux-install, Property 11: Docker 更新回滚恢复旧容器且不触碰应用
	check := func(c dockerUpdateCase) bool {
		scenario := dockerTestScenarioFor(t, c)
		code := RunDocker(context.Background(), scenario.opts)
		return dockerTestVerify(t, c, scenario, code)
	}
	if err := quick.Check(check, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func dockerTestVerify(t *testing.T, c dockerUpdateCase, scenario dockerTestScenario, code int) bool {
	t.Helper()
	ok := true
	fail := func(format string, args ...any) {
		ok = false
		t.Logf(format, args...)
	}

	state, err := scenario.store.Current()
	if err != nil || state == nil {
		fail("current state: %v", err)
		return false
	}
	if !state.Terminal() {
		fail("phase %q is not terminal", state.Phase)
	}

	// Application containers must be byte-for-byte unchanged and never named
	// in any Docker API call.
	current := map[string]FakeContainer{}
	for _, container := range scenario.fake.Containers() {
		current[container.Inspect.ID] = container
	}
	for _, app := range scenario.apps {
		got, found := current[app.Inspect.ID]
		if !found || !reflect.DeepEqual(got, app) {
			fail("app container %s changed: %+v", app.Inspect.ID, got)
		}
	}
	for _, call := range scenario.fake.Calls() {
		for _, arg := range call.Args {
			for _, app := range scenario.apps {
				if arg == app.Inspect.ID || arg == strings.TrimPrefix(app.Inspect.Name, "/") {
					fail("call %s referenced app container %s", call.Method, arg)
				}
			}
		}
	}

	panel, found := scenario.fake.Container("1nas-tools")
	if !found {
		fail("panel container missing")
		return false
	}
	if !panel.Running {
		fail("panel container is not running")
	}

	success := c.FailAt == dockerFailNone
	if success {
		if code != DockerExitOK {
			fail("exit code = %d, want 0", code)
		}
		if state.Phase != PhaseSucceeded {
			fail("phase = %q, want succeeded", state.Phase)
		}
		if panel.Inspect.Config.Image != scenario.newRef {
			fail("panel image = %q, want %q", panel.Inspect.Config.Image, scenario.newRef)
		}
		for _, container := range current {
			if strings.HasPrefix(strings.TrimPrefix(container.Inspect.Name, "/"), PreviousContainerPrefix) {
				fail("leftover previous container %s", container.Inspect.Name)
			}
		}
	} else {
		if code == DockerExitOK {
			fail("exit code = 0, want failure")
		}
		switch state.Phase {
		case PhaseRolledBack, PhaseFailed:
		default:
			fail("phase = %q, want rolled_back or failed", state.Phase)
		}
		if panel.Inspect.Config.Image != scenario.oldRef {
			fail("panel image = %q, want old %q", panel.Inspect.Config.Image, scenario.oldRef)
		}
		for _, container := range current {
			if strings.HasPrefix(strings.TrimPrefix(container.Inspect.Name, "/"), PreviousContainerPrefix) {
				fail("leftover previous container %s", container.Inspect.Name)
			}
		}
	}

	for name, want := range scenario.dbFiles {
		got, err := os.ReadFile(filepath.Join(scenario.dataDir, name))
		if err != nil || !reflect.DeepEqual(got, want) {
			fail("database file %s = %q, want %q (%v)", name, got, want, err)
		}
	}

	if c.Compose && success {
		if len(scenario.compose.calls) == 0 {
			fail("compose runner not called")
		} else {
			call := scenario.compose.calls[0]
			if call.Name != "docker" {
				fail("compose command = %q", call.Name)
			}
			joined := strings.Join(call.Args, " ")
			want := "compose -p 1nas-tools -f " + scenario.composePath + " up -d --no-deps panel"
			if joined != want {
				fail("compose args = %q, want %q", joined, want)
			}
			if !strings.Contains(strings.Join(call.Env, "\n"), "PANEL_IMAGE="+scenario.newRef) {
				fail("compose env = %q", call.Env)
			}
			if call.Dir != scenario.composeDir {
				fail("compose dir = %q", call.Dir)
			}
		}
	}
	return ok
}

func dockerTestHasArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// TestDockerComposeRollbackRestoresDatabaseBeforeStartingPanel is the
// regression test for the data-loss ordering bug: the old panel container must
// not be running while dockerRestoreDB overwrites panel.db*.
func TestDockerComposeRollbackRestoresDatabaseBeforeStartingPanel(t *testing.T) {
	scenario := dockerTestScenarioFor(t, dockerUpdateCase{Compose: true, FailAt: dockerFailHealth})

	oldDB := scenario.dbFiles[datalayout.DB]
	var violations []string
	sawNoStart := false
	sawStart := false
	scenario.opts.Compose = &dockerTestRunner{fn: func(_ context.Context, _ string, _ string, args []string, env []string) error {
		image := ""
		for _, entry := range env {
			if value, ok := strings.CutPrefix(entry, "PANEL_IMAGE="); ok {
				image = value
			}
		}
		checkRestored := func(when string) {
			data, err := os.ReadFile(filepath.Join(scenario.dataDir, datalayout.DB))
			if err != nil || !reflect.DeepEqual(data, oldDB) {
				violations = append(violations, when+": panel.db still holds the new version's data")
			}
		}
		switch {
		case dockerTestHasArg(args, "start"):
			sawStart = true
			checkRestored("compose start")
			scenario.fake.SetContainerRunning("1nas-tools", true)
		case dockerTestHasArg(args, "up"):
			noStart := dockerTestHasArg(args, "--no-start")
			if image != "" {
				scenario.fake.SetContainerImage("1nas-tools", image)
			}
			if noStart {
				sawNoStart = true
				scenario.fake.SetContainerRunning("1nas-tools", false)
			}
			switch {
			case image == scenario.newRef:
				// The new panel runs and writes to the database before failing.
				if err := os.WriteFile(filepath.Join(scenario.dataDir, datalayout.DB), []byte("sqlite-db-after-upgrade"), 0o600); err != nil {
					t.Fatalf("simulate new database write: %v", err)
				}
			case image == scenario.oldRef && !noStart:
				checkRestored("compose up")
			}
		}
		return nil
	}}

	code := RunDocker(context.Background(), scenario.opts)
	if code != DockerExitFailed {
		t.Fatalf("exit code = %d, want %d", code, DockerExitFailed)
	}
	if !sawNoStart {
		t.Fatal("rollback recreated the old container without --no-start")
	}
	if !sawStart {
		t.Fatal("rollback never started the old container")
	}
	if len(violations) != 0 {
		t.Fatalf("database restored after the old panel started: %v", violations)
	}
}

func TestStartDockerUpdateCreatesHelperContainer(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	store := New(dataDir)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteCurrent(UpdateState{
		ID:        "abcdef0123456789",
		Mode:      "docker",
		Trigger:   "manual",
		To:        "2.0.0",
		Phase:     PhaseStarting,
		StartedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	fake := NewFakeDocker()
	targetRef := "repo/1nas-tools:2.0.0"
	fake.AddImage(targetRef, ImageInspect{
		ID:           "sha256:new",
		RepoTags:     []string{targetRef},
		Architecture: runtime.GOARCH,
		Config:       ImageConfig{Labels: map[string]string{LabelImageVersion: "2.0.0"}},
	})
	oldID := fake.AddContainer(ContainerInspect{
		ID:    "panel-old",
		Name:  "/1nas-tools",
		Image: "sha256:old",
		State: ContainerState{Status: "running", Running: true},
		Config: ContainerConfig{
			Image: "repo/1nas-tools:1.0.0",
			Labels: map[string]string{
				LabelComposeProject: "1nas-tools",
			},
		},
		HostConfig: json.RawMessage(`{}`),
		Mounts: []ContainerMount{
			{Type: "bind", Source: "/srv/panel", Destination: "/data", RW: true},
			{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: true},
		},
		NetworkSettings: ContainerNetworkSettings{Networks: map[string]ContainerNetwork{
			"panel-net": {IPAddress: "10.0.0.2"},
		}},
	}, true)

	result, err := StartDockerUpdate(context.Background(), DockerStartOptions{
		Docker:      fake,
		Store:       store,
		UpdateID:    "abcdef0123456789",
		Target:      "2.0.0",
		ContainerID: oldID,
		DataDir:     "/data",
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("StartDockerUpdate: %v", err)
	}
	if result.Image != targetRef {
		t.Fatalf("image = %q, want %q", result.Image, targetRef)
	}
	helper, found := fake.Container(result.HelperContainerID)
	if !found {
		t.Fatalf("helper container %q not found", result.HelperContainerID)
	}
	if helper.Inspect.Name != "/"+HelperContainerPrefix+"abcdef01" {
		t.Fatalf("helper name = %q", helper.Inspect.Name)
	}
	if !helper.Running {
		t.Fatal("helper container not started")
	}
	if helper.Inspect.Config.Labels[LabelRole] != RoleUpdateHelper {
		t.Fatalf("helper role label = %q", helper.Inspect.Config.Labels[LabelRole])
	}
	if helper.Inspect.Config.Labels[LabelUpdateID] != "abcdef0123456789" {
		t.Fatalf("helper update id label = %q", helper.Inspect.Config.Labels[LabelUpdateID])
	}
	var hostConfig struct {
		Binds       []string `json:"Binds"`
		AutoRemove  bool     `json:"AutoRemove"`
		NetworkMode string   `json:"NetworkMode"`
	}
	if err := json.Unmarshal(helper.Inspect.HostConfig, &hostConfig); err != nil {
		t.Fatalf("helper HostConfig: %v", err)
	}
	wantBinds := []string{"/var/run/docker.sock:/var/run/docker.sock", "/srv/panel:/data"}
	if !reflect.DeepEqual(hostConfig.Binds, wantBinds) {
		t.Fatalf("helper binds = %#v, want %#v", hostConfig.Binds, wantBinds)
	}
	if !hostConfig.AutoRemove {
		t.Fatal("helper AutoRemove = false")
	}
	if hostConfig.NetworkMode != "panel-net" {
		t.Fatalf("helper NetworkMode = %q, want panel-net", hostConfig.NetworkMode)
	}
	if _, ok := helper.Inspect.NetworkSettings.Networks["panel-net"]; !ok {
		t.Fatalf("helper network = %#v", helper.Inspect.NetworkSettings.Networks)
	}
	cmd := strings.Join(helper.Inspect.Config.Cmd, " ")
	for _, want := range []string{
		"self-update --mode docker",
		"--target 2.0.0",
		"--state " + store.CurrentPath(),
		"--container " + oldID,
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("helper cmd %q does not contain %q", cmd, want)
		}
	}
	countPull := 0
	for _, call := range fake.Calls() {
		if call.Method == "ImagePull" {
			countPull++
		}
	}
	if countPull != 1 {
		t.Fatalf("ImagePull calls = %d, want 1", countPull)
	}
	state, err := store.Current()
	if err != nil || state == nil {
		t.Fatalf("current: %v", err)
	}
	if state.Image != targetRef {
		t.Fatalf("state image = %q, want %q", state.Image, targetRef)
	}
}

func TestStartDockerUpdateUsesHostNetworking(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()
	store := New(dataDir)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteCurrent(UpdateState{
		ID: "hostnet012345678", Mode: "docker", Trigger: "manual", To: "2.0.0", Phase: PhaseStarting, StartedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	fake := NewFakeDocker()
	targetRef := "repo/1nas-tools:2.0.0"
	fake.AddImage(targetRef, ImageInspect{
		ID:           "sha256:new",
		RepoTags:     []string{targetRef},
		Architecture: runtime.GOARCH,
		Config:       ImageConfig{Labels: map[string]string{LabelImageVersion: "2.0.0"}},
	})
	oldID := fake.AddContainer(ContainerInspect{
		ID:    "panel-host-net",
		Name:  "/1nas-tools",
		Image: "sha256:old",
		Config: ContainerConfig{
			Image:  "repo/1nas-tools:1.0.0",
			Labels: map[string]string{LabelComposeProject: "1nas-tools"},
		},
		HostConfig: json.RawMessage(`{"NetworkMode":"host"}`),
		Mounts: []ContainerMount{
			{Type: "bind", Source: "/srv/panel", Destination: "/data", RW: true},
			{Type: "bind", Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock", RW: true},
		},
		NetworkSettings: ContainerNetworkSettings{Networks: map[string]ContainerNetwork{
			"host": {IPAddress: "172.17.0.1"},
		}},
	}, true)

	result, err := StartDockerUpdate(context.Background(), DockerStartOptions{
		Docker:      fake,
		Store:       store,
		UpdateID:    "hostnet012345678",
		Target:      "2.0.0",
		ContainerID: oldID,
		DataDir:     "/data",
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("StartDockerUpdate: %v", err)
	}
	helper, found := fake.Container(result.HelperContainerID)
	if !found {
		t.Fatalf("helper container %q not found", result.HelperContainerID)
	}
	var hostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	}
	if err := json.Unmarshal(helper.Inspect.HostConfig, &hostConfig); err != nil {
		t.Fatalf("helper HostConfig: %v", err)
	}
	if hostConfig.NetworkMode != "host" {
		t.Fatalf("helper NetworkMode = %q, want host", hostConfig.NetworkMode)
	}
	// Host networking has no per-network endpoints; sending one is rejected by
	// the daemon.
	if len(helper.Inspect.NetworkSettings.Networks) != 0 {
		t.Fatalf("helper networks = %#v, want none", helper.Inspect.NetworkSettings.Networks)
	}
}

// TestDockerAwaitHealthyUsesLoopbackForHostNetworking ensures the helper can
// probe a host-networked panel (no container IP).
func TestDockerAwaitHealthyUsesLoopbackForHostNetworking(t *testing.T) {
	fake := NewFakeDocker()
	id := fake.AddContainer(ContainerInspect{
		ID:         "host-net-panel",
		State:      ContainerState{Status: "running", Running: true},
		HostConfig: json.RawMessage(`{"NetworkMode":"host"}`),
	}, true)
	probe := func(_ context.Context, ip string, _ int) (string, error) {
		if ip != "127.0.0.1" {
			return "", fmt.Errorf("probe used %q, want 127.0.0.1", ip)
		}
		return "2.0.0", nil
	}
	if _, err := dockerAwaitHealthy(context.Background(), fake, probe, id, 9080, "2.0.0", time.Second, time.Millisecond); err != nil {
		t.Fatalf("dockerAwaitHealthy: %v", err)
	}
}

func TestStartDockerUpdateRejectsWrongImage(t *testing.T) {
	fake := NewFakeDocker()
	targetRef := "repo/1nas-tools:2.0.0"
	fake.AddImage(targetRef, ImageInspect{
		ID:           "sha256:new",
		RepoTags:     []string{targetRef},
		Architecture: "riscv64",
		Config:       ImageConfig{Labels: map[string]string{LabelImageVersion: "1.9.0"}},
	})
	oldID := fake.AddContainer(ContainerInspect{
		ID:     "panel-old",
		Name:   "/1nas-tools",
		Config: ContainerConfig{Image: "repo/1nas-tools:1.0.0"},
	}, true)
	store := New(t.TempDir())
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteCurrent(UpdateState{ID: "01234567", Mode: "docker", Phase: PhaseStarting}); err != nil {
		t.Fatal(err)
	}

	_, err := StartDockerUpdate(context.Background(), DockerStartOptions{
		Docker:      fake,
		Store:       store,
		Target:      "2.0.0",
		ContainerID: oldID,
		DataDir:     "/data",
		Arch:        "amd64",
	})
	if err == nil {
		t.Fatal("StartDockerUpdate accepted an image with the wrong version")
	}
	if _, found := fake.Container(HelperContainerPrefix + "01234567"); found {
		t.Fatal("helper container created for an invalid image")
	}
}
