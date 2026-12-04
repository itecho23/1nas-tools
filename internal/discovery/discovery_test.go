package discovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/model"
)

type fakeDockerBackend struct {
	containers []dockerContainer
	inspects   map[string]dockerInspectPayload
	logs       map[string][]byte
	started    []string
	stopped    []string
	restarted  []string
	removed    []string
	listCalls  int
}

func (f *fakeDockerBackend) Get(_ context.Context, path string, out any) ([]byte, error) {
	if strings.HasPrefix(path, "/containers/json") {
		f.listCalls++
		raw, err := json.Marshal(f.containers)
		if err != nil {
			return nil, err
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				return nil, err
			}
		}
		return raw, nil
	}
	return nil, nil
}

func (f *fakeDockerBackend) ContainerInspect(_ context.Context, id string, out any) error {
	payload := f.inspects[id]
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (f *fakeDockerBackend) ContainerStart(_ context.Context, id string) error {
	f.started = append(f.started, id)
	return nil
}

func (f *fakeDockerBackend) ContainerStop(_ context.Context, id string, _ time.Duration) error {
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeDockerBackend) ContainerRestart(_ context.Context, id string, _ time.Duration) error {
	f.restarted = append(f.restarted, id)
	return nil
}

func (f *fakeDockerBackend) ContainerRemove(_ context.Context, id string, _ bool) error {
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeDockerBackend) ContainerLogs(_ context.Context, id string, _ url.Values) ([]byte, error) {
	return f.logs[id], nil
}

func encodeDockerFrame(stream byte, payload string) []byte {
	var buf bytes.Buffer
	header := make([]byte, 8)
	header[0] = stream
	binary.BigEndian.PutUint32(header[4:8], uint32(len(payload)))
	buf.Write(header)
	buf.WriteString(payload)
	return buf.Bytes()
}

func TestDiscoverFilteringGroupingAndMatching(t *testing.T) {
	cat, err := catalog.LoadDir(filepath.Join("..", "..", "catalog"))
	if err != nil {
		t.Fatalf("catalog.LoadDir: %v", err)
	}
	backend := &fakeDockerBackend{
		containers: []dockerContainer{
			// Panel managed instance (must be skipped).
			{
				ID:     "managed111111111111",
				Names:  []string{"/inst-qb"},
				Image:  "lscr.io/linuxserver/qbittorrent:latest",
				State:  "running",
				Status: "Up 2 hours",
				Labels: map[string]string{labelManaged: "true", labelComposeProject: "inst_abc"},
			},
			// Panel self container (must be skipped).
			{
				ID:     "selfcontainer1234567890",
				Names:  []string{"/my-panel"},
				Image:  "custom/panel:latest",
				State:  "running",
				Status: "Up 5 hours",
			},
			// Standalone external gitea bound only on 127.0.0.1:30300 (matches catalog gitea).
			{
				ID:      "gitea11111111111111",
				Names:   []string{"/gitea"},
				Image:   "gitea/gitea:1.22.6",
				Created: 1730000000,
				State:   "running",
				Status:  "Up 8 hours (healthy)",
				Ports: []dockerPort{
					{IP: "::1", PrivatePort: 3000, PublicPort: 30300, Type: "tcp"},
					{IP: "127.0.0.1", PrivatePort: 3000, PublicPort: 30300, Type: "tcp"},
					{PrivatePort: 22, Type: "tcp"},
				},
				Mounts: []dockerMount{
					{Type: "bind", Source: "/srv/gitea", Destination: "/data", RW: true},
				},
			},
			// Standalone headless redis (no host ports -> ShowOnDesktop=false by default).
			{
				ID:      "redis11111111111111",
				Names:   []string{"/cache-redis"},
				Image:   "redis:7-alpine",
				Created: 1730000100,
				State:   "exited",
				Status:  "Exited (0) 2 hours ago",
			},
			// External compose project with 2 containers (web + db).
			{
				ID:      "blogweb111111111111",
				Names:   []string{"/blog-web-1"},
				Image:   "ghost:5",
				Created: 1730000200,
				State:   "running",
				Status:  "Up 1 hour",
				Labels: map[string]string{
					labelComposeProject: "myblog",
					labelComposeService: "web",
					labelComposeWorkDir: "/opt/stacks/myblog",
					labelComposeFiles:   "/opt/stacks/myblog/docker-compose.yml",
				},
				Ports: []dockerPort{
					{IP: "0.0.0.0", PrivatePort: 2368, PublicPort: 2368, Type: "tcp"},
					{IP: "::", PrivatePort: 2368, PublicPort: 2368, Type: "tcp"},
				},
			},
			{
				ID:      "blogdb1111111111111",
				Names:   []string{"/blog-db-1"},
				Image:   "mysql:8",
				Created: 1730000190,
				State:   "running",
				Status:  "Up 1 hour",
				Labels: map[string]string{
					labelComposeProject: "myblog",
					labelComposeService: "db",
					labelComposeWorkDir: "/opt/stacks/myblog",
				},
			},
		},
	}

	svc := New(Options{Backend: backend, CacheTTL: 10 * time.Second})
	apps, err := svc.Discover(context.Background(), DiscoverParams{
		ManagedIDs:      map[string]struct{}{"inst_abc": {}},
		SelfContainerID: "selfcontainer1234567890",
		Catalog:         cat,
	})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(apps) != 3 {
		t.Fatalf("discovered %d apps, want 3: %+v", len(apps), apps)
	}

	byKey := map[string]ExternalApp{}
	for _, app := range apps {
		byKey[app.GroupKey] = app
	}

	gitea, ok := byKey["container:gitea"]
	if !ok {
		t.Fatalf("missing container:gitea in %+v", apps)
	}
	if gitea.MatchedAppID != "gitea" {
		t.Fatalf("gitea MatchedAppID = %q, want gitea", gitea.MatchedAppID)
	}
	if gitea.Status != model.InstanceStatusRunning || !gitea.ShowOnDesktop {
		t.Fatalf("gitea status/desktop = %s / %v", gitea.Status, gitea.ShowOnDesktop)
	}
	if len(gitea.Ports) != 1 || gitea.Ports[0].HostPort != 30300 || gitea.Ports[0].BindIP != "127.0.0.1" {
		t.Fatalf("gitea deduplicated ports = %+v", gitea.Ports)
	}

	redisApp, ok := byKey["container:cache-redis"]
	if !ok {
		t.Fatalf("missing container:cache-redis")
	}
	if redisApp.Status != model.InstanceStatusStopped || redisApp.ShowOnDesktop || redisApp.MatchedAppID != "" {
		t.Fatalf("redisApp = %+v", redisApp)
	}

	blog, ok := byKey["project:myblog"]
	if !ok {
		t.Fatalf("missing project:myblog")
	}
	if blog.Kind != KindCompose || len(blog.Containers) != 2 || blog.ComposeWorkingDir != "/opt/stacks/myblog" {
		t.Fatalf("blog = %+v", blog)
	}
	if blog.Image != "ghost:5" {
		t.Fatalf("blog primary image = %q, want ghost:5 (skipping mysql infra image)", blog.Image)
	}
	if len(blog.Ports) != 1 || blog.Ports[0].BindIP != "0.0.0.0" {
		t.Fatalf("blog deduplicated ports = %+v", blog.Ports)
	}

	// Second call within TTL hits cache without re-listing Docker.
	if _, err := svc.Discover(context.Background(), DiscoverParams{SelfContainerID: "selfcontainer1234567890"}); err != nil {
		t.Fatalf("cached Discover: %v", err)
	}
	if backend.listCalls != 1 {
		t.Fatalf("listCalls = %d, want 1 (cached)", backend.listCalls)
	}
}

func TestInspectLogsAndLifecycleActions(t *testing.T) {
	inspect := dockerInspectPayload{ID: "ctr1", Name: "/demo"}
	inspect.Config.Image = "demo/app:1.0"
	inspect.Config.Env = []string{
		"APP_ENV=production",
		"DB_PASSWORD=supersecret",
		"API_TOKEN=tok_123",
		"DSN_URL=postgres://user:mypass@db:5432/app",
	}
	inspect.State.Status = "running"
	inspect.HostConfig.NetworkMode = "bridge"
	inspect.HostConfig.RestartPolicy.Name = "unless-stopped"
	inspect.Mounts = []dockerMount{
		{Type: "bind", Source: "/srv/demo", Destination: "/data", RW: true},
		{Type: "volume", Name: "demo_vol", Destination: "/var/lib/demo", RW: false},
	}

	var frameBuf bytes.Buffer
	frameBuf.Write(encodeDockerFrame(1, "2026-12-04T08:00:00.123456789Z server started\n"))
	frameBuf.Write(encodeDockerFrame(2, "2026-12-04T08:00:01.000000000Z connect PASSWORD=hunter2\n"))

	backend := &fakeDockerBackend{
		inspects: map[string]dockerInspectPayload{"ctr1": inspect},
		logs:     map[string][]byte{"ctr1": frameBuf.Bytes()},
	}
	svc := New(Options{Backend: backend})
	app := ExternalApp{
		ID:         ExternalIDForGroup("container:demo"),
		GroupKey:   "container:demo",
		Kind:       KindContainer,
		Name:       "demo",
		Containers: []ContainerRef{{ID: "ctr1", Name: "demo", Service: "demo", Image: "demo/app:1.0", State: "running"}},
	}

	details, err := svc.Inspect(context.Background(), app)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if len(details.Mounts) != 2 || details.Mounts[1].Type != "volume" || details.Mounts[1].Mode != "ro" {
		t.Fatalf("mounts = %+v", details.Mounts)
	}
	envMap := map[string]EnvItem{}
	for _, e := range details.Env {
		envMap[e.Key] = e
	}
	if envMap["APP_ENV"].Value != "production" || envMap["APP_ENV"].Masked {
		t.Fatalf("APP_ENV = %+v", envMap["APP_ENV"])
	}
	if !envMap["DB_PASSWORD"].Masked || strings.Contains(envMap["DB_PASSWORD"].Value, "supersecret") {
		t.Fatalf("DB_PASSWORD not masked: %+v", envMap["DB_PASSWORD"])
	}
	if !envMap["API_TOKEN"].Masked || strings.Contains(envMap["API_TOKEN"].Value, "tok_123") {
		t.Fatalf("API_TOKEN not masked: %+v", envMap["API_TOKEN"])
	}
	if strings.Contains(envMap["DSN_URL"].Value, "mypass") {
		t.Fatalf("DSN_URL leaked credentials: %+v", envMap["DSN_URL"])
	}

	lines, err := svc.Logs(context.Background(), app, compose.LogOptions{Tail: 50, Since: "10m"})
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if len(lines) != 2 || lines[0].Text != "server started" || lines[0].Container != "demo" {
		t.Fatalf("parsed log lines = %+v", lines)
	}
	if strings.Contains(lines[1].Text, "hunter2") {
		t.Fatalf("log secret not redacted: %+v", lines[1])
	}

	if err := svc.Stop(context.Background(), app); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := svc.Start(context.Background(), app); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := svc.Restart(context.Background(), app); err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if err := svc.Remove(context.Background(), app); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(backend.stopped) != 1 || len(backend.started) != 1 || len(backend.restarted) != 1 || len(backend.removed) != 1 {
		t.Fatalf("actions = stop:%v start:%v restart:%v remove:%v", backend.stopped, backend.started, backend.restarted, backend.removed)
	}
}
