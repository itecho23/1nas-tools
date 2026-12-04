package installmode

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"
)

// fakeDockerAPI serves canned inspect responses keyed by request path.
type fakeDockerAPI struct {
	responses map[string]string
	err       error
	calls     []string
}

func (f *fakeDockerAPI) Get(_ context.Context, path string, out any) ([]byte, error) {
	f.calls = append(f.calls, path)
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

func containerInspectJSON(id, name string, mounts []Mount, labels map[string]string) string {
	type inspectMount struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	}
	inspect := map[string]any{
		"Id":    id,
		"Name":  "/" + name,
		"Image": "sha256:imageid",
		"Config": map[string]any{
			"Image":  "echo2341/1nas-tools:0.4.0",
			"Env":    []string{"PANEL_INSTALL_MODE=docker"},
			"Labels": labels,
		},
		"HostConfig": map[string]any{
			"RestartPolicy": map[string]any{"Name": "unless-stopped"},
			"PortBindings": map[string]any{
				"9080/tcp": []map[string]string{{"HostIp": "0.0.0.0", "HostPort": "9080"}},
			},
		},
		"NetworkSettings": map[string]any{
			"Networks": map[string]any{"1nas_default": map[string]any{}, "bridge": map[string]any{}},
		},
	}
	list := make([]inspectMount, 0, len(mounts))
	for _, mount := range mounts {
		list = append(list, inspectMount(mount))
	}
	inspect["Mounts"] = list
	data, _ := json.Marshal(inspect)
	return string(data)
}

func mountInfoWith(containerID, dataDestination string) string {
	return fmt.Sprintf(`1000 999 0:50 / / rw,relatime - overlay overlay rw
1001 1000 8:1 /var/lib/docker/containers/%s/hostname /etc/hostname rw,relatime - ext4 /dev/sda1 rw
1002 1000 8:1 /var/lib/docker/containers/%s/hosts /etc/hosts rw,relatime - ext4 /dev/sda1 rw
1003 1000 8:1 /srv/1nas/data %s rw,relatime - ext4 /dev/sda1 rw
`, containerID, containerID, dataDestination)
}

func TestInspectSelfPrefersMountInfoCandidate(t *testing.T) {
	id := "3f2a1b2c3d4e5f60718293a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4"
	labels := map[string]string{
		labelComposeProject:     "1nas",
		labelComposeWorkingDir:  "/srv/1nas",
		labelComposeConfigFiles: "/srv/1nas/docker-compose.yml",
		labelComposeService:     "panel",
	}
	docker := &fakeDockerAPI{responses: map[string]string{
		"/containers/" + id + "/json": containerInspectJSON(id, "1nas-tools", []Mount{
			{Type: "bind", Source: "/srv/1nas/data", Destination: "/data", RW: true},
		}, labels),
	}}
	procFS := fstest.MapFS{
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte(mountInfoWith(id, "/data"))},
	}

	got := InspectSelf(context.Background(), docker, procFS)
	if !got.OK {
		t.Fatalf("InspectSelf() OK = false, reason = %q", got.Reason)
	}
	container := got.Container
	if container.ID != id || container.Name != "1nas-tools" {
		t.Fatalf("unexpected container: %+v", container)
	}
	if container.Image != "echo2341/1nas-tools:0.4.0" || container.ImageID != "sha256:imageid" {
		t.Fatalf("unexpected image: %+v", container)
	}
	if container.ComposeProject != "1nas" || container.ComposeWorkingDir != "/srv/1nas" ||
		container.ComposeConfigFiles != "/srv/1nas/docker-compose.yml" || container.ComposeService != "panel" {
		t.Fatalf("compose labels not read: %+v", container)
	}
	if container.RestartPolicy != "unless-stopped" {
		t.Fatalf("restart policy = %q", container.RestartPolicy)
	}
	if len(container.Networks) != 2 || container.Networks[0] != "1nas_default" {
		t.Fatalf("networks = %v", container.Networks)
	}
	if got := container.PortBindings["9080/tcp"]; len(got) != 1 || got[0].HostPort != "9080" {
		t.Fatalf("port bindings = %+v", container.PortBindings)
	}
	if len(docker.calls) == 0 || docker.calls[0] != "/containers/"+id+"/json" {
		t.Fatalf("first candidate was not the mountinfo ID: %v", docker.calls)
	}
}

func TestInspectSelfFallsBackToCgroup(t *testing.T) {
	id := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	docker := &fakeDockerAPI{responses: map[string]string{
		"/containers/" + id + "/json": containerInspectJSON(id, "1nas-tools", []Mount{
			{Type: "bind", Source: "/data", Destination: "/data", RW: true},
		}, nil),
	}}
	procFS := fstest.MapFS{
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte("7 6 0:50 / / rw - overlay overlay rw\n8 7 8:1 /srv/data /data rw - ext4 /dev/sda1 rw\n")},
		"proc/self/cgroup":    &fstest.MapFile{Data: []byte("0::/docker/" + id + "\n")},
	}

	got := InspectSelf(context.Background(), docker, procFS)
	if !got.OK || got.Container.ID != id {
		t.Fatalf("InspectSelf() = %+v, want cgroup candidate %s", got, id)
	}
}

func TestInspectSelfFallsBackToContainerName(t *testing.T) {
	docker := &fakeDockerAPI{responses: map[string]string{
		"/containers/1nas-tools/json": containerInspectJSON(strings64("b"), "1nas-tools", []Mount{
			{Type: "bind", Source: "/srv/data", Destination: "/data", RW: true},
		}, nil),
	}}
	procFS := fstest.MapFS{
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte("7 6 0:50 / / rw - overlay overlay rw\n8 7 8:1 /srv/data /data rw - ext4 /dev/sda1 rw\n")},
	}

	got := InspectSelf(context.Background(), docker, procFS)
	if !got.OK || got.Container.Name != "1nas-tools" {
		t.Fatalf("InspectSelf() = %+v, want container name fallback", got)
	}
}

func TestInspectSelfRejectsSameNameWithoutMatchingMount(t *testing.T) {
	docker := &fakeDockerAPI{responses: map[string]string{
		"/containers/1nas-tools/json": containerInspectJSON(strings64("c"), "1nas-tools", []Mount{
			{Type: "bind", Source: "/somewhere/else", Destination: "/other", RW: true},
		}, nil),
	}}
	procFS := fstest.MapFS{
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte("7 6 0:50 / / rw - overlay overlay rw\n8 7 8:1 /srv/data /data rw - ext4 /dev/sda1 rw\n")},
	}

	got := InspectSelf(context.Background(), docker, procFS)
	if got.OK {
		t.Fatalf("InspectSelf() accepted an unrelated container: %+v", got)
	}
	if got.Reason == "" {
		t.Fatal("expected non-empty reason")
	}
}

func TestInspectSelfAllCandidatesFail(t *testing.T) {
	docker := &fakeDockerAPI{err: fmt.Errorf("Docker socket 不可用")}
	procFS := fstest.MapFS{
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte("7 6 0:50 / / rw - overlay overlay rw\n")},
	}

	got := InspectSelf(context.Background(), docker, procFS)
	if got.OK || got.Container != nil {
		t.Fatalf("expected failure, got %+v", got)
	}
	if got.Reason == "" {
		t.Fatal("expected non-empty reason")
	}
}

func TestInspectSelfMountInfoOrder(t *testing.T) {
	first := "1111111111111111111111111111111111111111111111111111111111111111"
	second := "2222222222222222222222222222222222222222222222222222222222222222"
	docker := &fakeDockerAPI{responses: map[string]string{
		// The first candidate inspects successfully but is not the container
		// mounted in this namespace; the second one matches.
		"/containers/" + first + "/json": containerInspectJSON(first, "other", []Mount{
			{Type: "bind", Source: "/elsewhere", Destination: "/not-mounted", RW: true},
		}, nil),
		"/containers/" + second + "/json": containerInspectJSON(second, "1nas-tools", []Mount{
			{Type: "bind", Source: "/srv/data", Destination: "/data", RW: true},
		}, nil),
	}}
	procFS := fstest.MapFS{
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte(mountInfoWith(first, "/data") + "\n" + strings64Line(second))},
		"proc/self/cgroup":    &fstest.MapFile{Data: []byte("0::/docker/" + second + "\n")},
	}

	got := InspectSelf(context.Background(), docker, procFS)
	if !got.OK || got.Container.ID != second {
		t.Fatalf("InspectSelf() = %+v, want %s", got, second)
	}
	if len(docker.calls) < 2 || docker.calls[0] != "/containers/"+first+"/json" || docker.calls[1] != "/containers/"+second+"/json" {
		t.Fatalf("unexpected candidate order: %v", docker.calls)
	}
}

// strings64 returns a deterministic 64-character hex ID for tests.
func strings64(seed string) string {
	out := ""
	for len(out) < 64 {
		out += seed
	}
	return out[:64]
}

// strings64Line appends a mountinfo line that does not introduce another
// container ID; the cgroup supplies the second candidate.
func strings64Line(id string) string {
	return fmt.Sprintf("1004 1000 8:1 /srv/other /other rw,relatime - ext4 /dev/sda1 rw\n# %s", id)
}
