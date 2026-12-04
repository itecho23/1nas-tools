package selfupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// DockerCall is one recorded call on FakeDocker.
type DockerCall struct {
	Method string
	Args   []string
}

// FakeContainer is one container in FakeDocker's table.
type FakeContainer struct {
	Inspect ContainerInspect
	Running bool
}

// FakeDocker is an in-memory DockerAPI with a container table and a call log
// (Requirement 12.6, Property 11). Failures can be injected per method.
type FakeDocker struct {
	mu         sync.Mutex
	containers map[string]*FakeContainer
	images     map[string]ImageInspect
	calls      []DockerCall
	failures   map[string]error
	failOnce   map[string]error
	nextID     int
	ipCounter  int
	ipPrefix   string
}

// NewFakeDocker returns an empty fake with a deterministic ID/IP allocator.
func NewFakeDocker() *FakeDocker {
	return &FakeDocker{
		containers: map[string]*FakeContainer{},
		images:     map[string]ImageInspect{},
		failures:   map[string]error{},
		failOnce:   map[string]error{},
		ipPrefix:   "10.42.0",
	}
}

// Fail makes method return err. A nil err clears the injection.
func (f *FakeDocker) Fail(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, method)
		return
	}
	f.failures[method] = err
}

// FailOnce makes the next call of method return err.
func (f *FakeDocker) FailOnce(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failOnce[method] = err
}

func (f *FakeDocker) failure(method string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.failOnce[method]; ok {
		delete(f.failOnce, method)
		return err
	}
	return f.failures[method]
}

func (f *FakeDocker) record(method string, args ...string) {
	f.calls = append(f.calls, DockerCall{Method: method, Args: append([]string(nil), args...)})
}

// Calls returns a copy of the call log.
func (f *FakeDocker) Calls() []DockerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]DockerCall(nil), f.calls...)
}

// AddImage registers image under ref, its ID and every repo tag.
func (f *FakeDocker) AddImage(ref string, image ImageInspect) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if image.ID == "" {
		image.ID = "sha256:" + ref
	}
	for _, key := range append([]string{ref, image.ID}, image.RepoTags...) {
		if key != "" {
			f.images[key] = image
		}
	}
}

// AddContainer inserts inspect into the table. Running sets its state.
func (f *FakeDocker) AddContainer(inspect ContainerInspect, running bool) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if inspect.ID == "" {
		f.nextID++
		inspect.ID = fmt.Sprintf("fake-container-%d", f.nextID)
	}
	if running {
		inspect.State.Running = true
		if inspect.State.Status == "" {
			inspect.State.Status = "running"
		}
	}
	f.containers[inspect.ID] = &FakeContainer{Inspect: inspect, Running: running}
	return inspect.ID
}

// Container returns a copy of the container identified by id or name.
func (f *FakeDocker) Container(idOrName string) (FakeContainer, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(idOrName)
	if record == nil {
		return FakeContainer{}, false
	}
	return cloneFakeContainer(record), true
}

// Containers returns copies of every container ordered by ID.
func (f *FakeDocker) Containers() []FakeContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.containers))
	for id := range f.containers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]FakeContainer, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneFakeContainer(f.containers[id]))
	}
	return out
}

// SetContainerRunning flips the running state without changing the image,
// modelling "compose up --no-start" (false) followed by "compose start" (true).
func (f *FakeDocker) SetContainerRunning(idOrName string, running bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(idOrName)
	if record == nil {
		return
	}
	record.Running = running
	record.Inspect.State.Running = running
	if running {
		record.Inspect.State.Status = "running"
	} else {
		record.Inspect.State.Status = "created"
	}
}

// SetContainerImage simulates an external recreate (compose up) that makes the
// named container run imageRef. The test Compose factory uses it.
func (f *FakeDocker) SetContainerImage(idOrName, imageRef string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(idOrName)
	if record == nil {
		return
	}
	record.Inspect.Config.Image = imageRef
	record.Inspect.Image = imageRef
	if image, ok := f.images[imageRef]; ok {
		record.Inspect.Image = image.ID
	}
	record.Running = true
	record.Inspect.State.Running = true
	record.Inspect.State.Status = "running"
}

func (f *FakeDocker) find(idOrName string) *FakeContainer {
	name := strings.TrimPrefix(strings.TrimSpace(idOrName), "/")
	if record, ok := f.containers[idOrName]; ok {
		return record
	}
	for _, record := range f.containers {
		if strings.TrimPrefix(record.Inspect.Name, "/") == name {
			return record
		}
	}
	return nil
}

func cloneFakeContainer(record *FakeContainer) FakeContainer {
	clone := *record
	data, err := json.Marshal(record.Inspect)
	if err == nil {
		_ = json.Unmarshal(data, &clone.Inspect)
	}
	if clone.Inspect.Mounts != nil {
		clone.Inspect.Mounts = append([]ContainerMount(nil), record.Inspect.Mounts...)
	}
	return clone
}

func fakeAssign(out any, value any) error {
	if out == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// ImagePull records the call and makes the image available. When the image is
// unknown an empty image entry is created, mirroring a first pull.
func (f *FakeDocker) ImagePull(ctx context.Context, ref string) error {
	f.mu.Lock()
	_, known := f.images[ref]
	f.record("ImagePull", ref)
	f.mu.Unlock()
	if err := f.failure("ImagePull"); err != nil {
		return err
	}
	if !known {
		f.AddImage(ref, ImageInspect{ID: "sha256:" + ref})
	}
	return nil
}

// ImageInspect decodes the registered image into out.
func (f *FakeDocker) ImageInspect(ctx context.Context, ref string, out any) error {
	f.mu.Lock()
	image, ok := f.images[ref]
	f.record("ImageInspect", ref)
	f.mu.Unlock()
	if err := f.failure("ImageInspect"); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("镜像 %s 不存在", ref)
	}
	return fakeAssign(out, image)
}

// ContainerCreate parses the create payload, allocates an ID and stores the
// container in the created (not running) state.
func (f *FakeDocker) ContainerCreate(ctx context.Context, name string, body []byte) (string, error) {
	f.record("ContainerCreate", name, string(body))
	if err := f.failure("ContainerCreate"); err != nil {
		return "", err
	}
	var request ContainerCreateRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return "", fmt.Errorf("解析创建请求失败: %w", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := fmt.Sprintf("fake-container-%d", f.nextID)
	inspect := ContainerInspect{
		ID:         id,
		Name:       "/" + strings.TrimPrefix(name, "/"),
		Config:     request.ContainerConfig,
		HostConfig: request.HostConfig,
		NetworkSettings: ContainerNetworkSettings{
			Networks: map[string]ContainerNetwork{},
		},
	}
	if image, ok := f.images[request.Image]; ok {
		inspect.Image = image.ID
	} else {
		inspect.Image = request.Image
	}
	if request.NetworkingConfig != nil {
		names := make([]string, 0, len(request.NetworkingConfig.EndpointsConfig))
		for network := range request.NetworkingConfig.EndpointsConfig {
			names = append(names, network)
		}
		sort.Strings(names)
		for _, network := range names {
			endpoint := request.NetworkingConfig.EndpointsConfig[network]
			f.ipCounter++
			ip := fmt.Sprintf("%s.%d", f.ipPrefix, f.ipCounter)
			if endpoint != nil && endpoint.IPAMConfig != nil && endpoint.IPAMConfig.IPv4Address != "" {
				ip = endpoint.IPAMConfig.IPv4Address
			}
			entry := ContainerNetwork{IPAddress: ip}
			if endpoint != nil {
				entry.Aliases = append([]string(nil), endpoint.Aliases...)
				entry.IPAMConfig = endpoint.IPAMConfig
			}
			inspect.NetworkSettings.Networks[network] = entry
		}
	}
	inspect.State.Status = "created"
	f.containers[id] = &FakeContainer{Inspect: inspect}
	return id, nil
}

// ContainerStart marks the container running.
func (f *FakeDocker) ContainerStart(ctx context.Context, id string) error {
	f.record("ContainerStart", id)
	if err := f.failure("ContainerStart"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(id)
	if record == nil {
		return fmt.Errorf("容器 %s 不存在", id)
	}
	record.Running = true
	record.Inspect.State.Running = true
	record.Inspect.State.Status = "running"
	record.Inspect.State.ExitCode = 0
	return nil
}

// ContainerStop marks the container exited.
func (f *FakeDocker) ContainerStop(ctx context.Context, id string, timeout time.Duration) error {
	f.record("ContainerStop", id, timeout.String())
	if err := f.failure("ContainerStop"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(id)
	if record == nil {
		return fmt.Errorf("容器 %s 不存在", id)
	}
	record.Running = false
	record.Inspect.State.Running = false
	record.Inspect.State.Status = "exited"
	return nil
}

// ContainerRename changes the container name.
func (f *FakeDocker) ContainerRename(ctx context.Context, id, newName string) error {
	f.record("ContainerRename", id, newName)
	if err := f.failure("ContainerRename"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(id)
	if record == nil {
		return fmt.Errorf("容器 %s 不存在", id)
	}
	record.Inspect.Name = "/" + strings.TrimPrefix(newName, "/")
	return nil
}

// ContainerRemove deletes the container.
func (f *FakeDocker) ContainerRemove(ctx context.Context, id string, force bool) error {
	f.record("ContainerRemove", id, fmt.Sprint(force))
	if err := f.failure("ContainerRemove"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	record := f.find(id)
	if record == nil {
		return fmt.Errorf("容器 %s 不存在", id)
	}
	delete(f.containers, record.Inspect.ID)
	return nil
}

// ContainerInspect decodes the container into out.
func (f *FakeDocker) ContainerInspect(ctx context.Context, id string, out any) error {
	f.record("ContainerInspect", id)
	if err := f.failure("ContainerInspect"); err != nil {
		return err
	}
	f.mu.Lock()
	record := f.find(id)
	var inspect ContainerInspect
	if record != nil {
		inspect = cloneFakeContainer(record).Inspect
	}
	f.mu.Unlock()
	if record == nil {
		return fmt.Errorf("容器 %s 不存在", id)
	}
	return fakeAssign(out, inspect)
}

// FakeDockerErrors maps the property test's failure-injection points to method
// names on FakeDocker.
var FakeDockerErrors = map[string]string{
	"inspect": "ContainerInspect",
	"stop":    "ContainerStop",
	"rename":  "ContainerRename",
	"create":  "ContainerCreate",
	"start":   "ContainerStart",
	"remove":  "ContainerRemove",
}

// ErrInjected is returned by fake methods with an injected failure.
var ErrInjected = errors.New("注入的失败")
