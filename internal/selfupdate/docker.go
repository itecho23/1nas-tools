package selfupdate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
)

// Exit codes of the docker Update_Helper (self-update --mode docker).
const (
	DockerExitOK      = 0
	DockerExitFailed  = 1
	DockerExitInvalid = 2
)

// ComposeCommandRunner runs an external command for the compose rebuild path.
// ExecCommandRunner is the production implementation; tests inject a fake.
type ComposeCommandRunner interface {
	Run(ctx context.Context, dir, name string, args []string, env []string) error
}

// ExecCommandRunner runs commands with os/exec.
type ExecCommandRunner struct{}

// Run implements ComposeCommandRunner.
func (ExecCommandRunner) Run(ctx context.Context, dir, name string, args []string, env []string) error {
	command := exec.CommandContext(ctx, name, args...)
	command.Dir = dir
	command.Env = append(os.Environ(), env...)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s %s 失败: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(output.String()))
	}
	return nil
}

// DockerHealthProbe requests /healthz from the rebuilt container and returns
// the reported version. Tests inject a fake because no Docker network exists
// on the development machine.
type DockerHealthProbe func(ctx context.Context, ip string, port int) (version string, err error)

// DockerOptions configures RunDocker.
type DockerOptions struct {
	Docker DockerAPI
	// Store holds updates/current.json. StatePath is used when Store is nil.
	Store     *Store
	StatePath string
	// ContainerID is the panel container to rebuild.
	ContainerID string
	Target      string
	// Image is the Release_Manifest image reference, used when the current
	// image reference has no recognisable repository.
	Image string
	// DataDir is the Data_Dir inside the panel container. When empty it is
	// derived from StatePath (<Data_Dir>/updates/current.json).
	DataDir string
	// Port is the panel HTTP port for the health check. When zero it is taken
	// from the old container's exposed ports.
	Port int

	Compose ComposeCommandRunner
	Health  DockerHealthProbe
	Now     func() time.Time

	HealthTimeout     time.Duration
	HealthInterval    time.Duration
	HeartbeatInterval time.Duration
	StopTimeout       time.Duration
}

func (opts DockerOptions) now() time.Time {
	if opts.Now != nil {
		return opts.Now().UTC()
	}
	return time.Now().UTC()
}

func (opts DockerOptions) healthTimeout() time.Duration {
	if opts.HealthTimeout > 0 {
		return opts.HealthTimeout
	}
	return 60 * time.Second
}

func (opts DockerOptions) healthInterval() time.Duration {
	if opts.HealthInterval > 0 {
		return opts.HealthInterval
	}
	return 2 * time.Second
}

func (opts DockerOptions) heartbeatInterval() time.Duration {
	if opts.HeartbeatInterval > 0 {
		return opts.HeartbeatInterval
	}
	return 5 * time.Second
}

func (opts DockerOptions) stopTimeout() time.Duration {
	if opts.StopTimeout > 0 {
		return opts.StopTimeout
	}
	return 20 * time.Second
}

// dockerStateWriter serialises writes of current.json from the helper's main
// flow and its heartbeat goroutine.
type dockerStateWriter struct {
	mu    sync.Mutex
	store *Store
	state UpdateState
	now   func() time.Time
}

func newDockerStateWriter(store *Store, state UpdateState, now func() time.Time) *dockerStateWriter {
	if state.StartedAt.IsZero() {
		state.StartedAt = now()
	}
	return &dockerStateWriter{store: store, state: state, now: now}
}

func (w *dockerStateWriter) update(mutate func(*UpdateState)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	mutate(&w.state)
	w.state.HeartbeatAt = w.now()
	return w.store.WriteCurrent(w.state)
}

func (w *dockerStateWriter) phase(phase string) error {
	return w.update(func(state *UpdateState) { state.Phase = phase })
}

// finish writes the terminal phase to current.json and appends the same record
// to history.json. The panel may not restart after a failure that happened
// before the old container was stopped, so relying on the panel's startup
// Reconcile alone would lose the record. AppendHistory dedupes by ID, so the
// panel's later Reconcile stays idempotent.
func (w *dockerStateWriter) finish(phase, message, logText string) error {
	if err := w.update(func(state *UpdateState) {
		finished := w.now()
		state.Phase = phase
		state.Error = message
		state.Log = logText
		state.FinishedAt = &finished
	}); err != nil {
		return err
	}
	return w.store.AppendHistory(w.snapshot().Record())
}

func (w *dockerStateWriter) snapshot() UpdateState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

func (w *dockerStateWriter) heartbeat() error {
	return w.update(func(*UpdateState) {})
}

// startHeartbeat refreshes heartbeatAt until the returned function is called.
func (w *dockerStateWriter) startHeartbeat(interval time.Duration) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				_ = w.heartbeat()
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// RunDocker performs self-update --mode docker inside the one-shot helper
// container (Requirement 12.6, 12.7, 12.9).
//
// It stops the panel container, snapshots panel.db*, rebuilds the container via
// the compose or raw path, waits up to 60 seconds for /healthz on the new
// container and rolls back to the previous container on failure. Only the panel
// container and its renamed copy are touched; application containers are never
// addressed.
func RunDocker(ctx context.Context, opts DockerOptions) int {
	if opts.Docker == nil {
		return DockerExitInvalid
	}
	store := opts.Store
	if store == nil {
		if strings.TrimSpace(opts.StatePath) == "" {
			return DockerExitInvalid
		}
		store = NewAt(filepath.Dir(opts.StatePath))
	}
	target := strings.TrimSpace(opts.Target)
	containerID := strings.TrimSpace(opts.ContainerID)
	if target == "" || containerID == "" {
		return DockerExitInvalid
	}
	if err := store.Ensure(); err != nil {
		return DockerExitInvalid
	}

	state, err := store.Current()
	if err != nil {
		return DockerExitInvalid
	}
	if state == nil {
		state = &UpdateState{}
	}
	if state.Terminal() {
		return DockerExitInvalid
	}
	now := opts.now()
	if state.ID == "" {
		state.ID = dockerRandomID()
	}
	if state.StartedAt.IsZero() {
		state.StartedAt = now
	}
	state.Mode = "docker"
	state.To = target
	if state.Trigger == "" {
		state.Trigger = "manual"
	}
	if state.Phase == "" {
		state.Phase = PhaseStarting
	}

	writer := newDockerStateWriter(store, *state, opts.now)
	stopHeartbeat := writer.startHeartbeat(opts.heartbeatInterval())
	defer stopHeartbeat()

	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = dockerDataDirFromStatePath(opts.StatePath)
	}
	if dataDir == "" && strings.HasSuffix(store.CurrentPath(), filepath.FromSlash("updates/"+CurrentFileName)) {
		dataDir = filepath.Dir(filepath.Dir(store.CurrentPath()))
	}

	if err := writer.phase(PhaseRecreating); err != nil {
		return DockerExitInvalid
	}

	var old ContainerInspect
	if err := opts.Docker.ContainerInspect(ctx, containerID, &old); err != nil {
		_ = writer.finish(PhaseFailed, "读取旧容器配置失败："+err.Error(), "")
		return DockerExitFailed
	}
	oldID := strings.TrimSpace(old.ID)
	if oldID == "" {
		oldID = containerID
	}
	oldName := dockerContainerName(old)
	if oldName == "" {
		_ = writer.finish(PhaseFailed, "旧容器没有可用的名称", "")
		return DockerExitFailed
	}
	oldRef := strings.TrimSpace(old.Config.Image)
	if oldRef == "" {
		oldRef = strings.TrimSpace(old.Image)
	}

	stagingOld := filepath.Join(store.StagingDir(), "old-container.json")
	if data, err := json.MarshalIndent(old, "", "  "); err == nil {
		_ = writeFileAtomic(stagingOld, append(data, '\n'), 0o600)
	}

	files := ReadComposeFiles(old)
	method := ChooseRecreate(old, files)
	project := ComposeProjectOf(old)
	_ = writer.update(func(state *UpdateState) { state.Method = string(method) })

	newRef := strings.TrimSpace(writer.snapshot().Image)
	if newRef == "" {
		newRef = TargetImageRef(oldRef, target, opts.Image)
	}
	if newRef != "" {
		_ = writer.update(func(state *UpdateState) { state.Image = newRef })
	}

	port := opts.Port
	if port == 0 {
		port = dockerPanelPort(old)
	}

	// Stop the old container and snapshot the database. From here on every
	// failure must restore the old container.
	if err := opts.Docker.ContainerStop(ctx, oldID, opts.stopTimeout()); err != nil {
		dockerStartQuietly(ctx, opts.Docker, oldID)
		_ = writer.finish(PhaseFailed, "停止旧容器失败："+err.Error(), "")
		return DockerExitFailed
	}
	snapshotNames, err := dockerSnapshotDB(dataDir, filepath.Join(store.StagingDir(), "db"))
	if err != nil {
		dockerStartQuietly(ctx, opts.Docker, oldID)
		_ = writer.finish(PhaseFailed, "快照数据库失败："+err.Error(), "")
		return DockerExitFailed
	}

	var (
		newID       string
		renamedPrev bool
		healthRef   = oldName
	)

	if method == RecreateCompose {
		if err := dockerComposeUp(ctx, opts.Compose, project, newRef, true); err != nil {
			return dockerRollback(ctx, opts, writer, dockerRollbackPlan{
				method:   method,
				project:  project,
				oldName:  oldName,
				oldID:    oldID,
				oldRef:   oldRef,
				dataDir:  dataDir,
				snapshot: snapshotNames,
				cause:    "按新镜像重建容器失败：" + err.Error(),
				log:      "",
			})
		}
	} else {
		var oldImage, newImage ImageInspect
		if oldRef != "" {
			_ = opts.Docker.ImageInspect(ctx, oldRef, &oldImage)
		} else if old.Image != "" {
			_ = opts.Docker.ImageInspect(ctx, old.Image, &oldImage)
		}
		if err := opts.Docker.ImageInspect(ctx, newRef, &newImage); err != nil {
			dockerStartQuietly(ctx, opts.Docker, oldID)
			_ = writer.finish(PhaseFailed, "读取新镜像配置失败："+err.Error(), "")
			return DockerExitFailed
		}
		request, err := BuildRecreate(old, oldImage, newImage)
		if err != nil {
			dockerStartQuietly(ctx, opts.Docker, oldID)
			_ = writer.finish(PhaseFailed, "构造新容器配置失败："+err.Error(), "")
			return DockerExitFailed
		}
		body, err := request.Body()
		if err != nil {
			dockerStartQuietly(ctx, opts.Docker, oldID)
			_ = writer.finish(PhaseFailed, "编码新容器配置失败："+err.Error(), "")
			return DockerExitFailed
		}
		previousName := PreviousContainerPrefix + dockerShortID(writer.snapshot().ID)
		if err := opts.Docker.ContainerRename(ctx, oldID, previousName); err != nil {
			dockerStartQuietly(ctx, opts.Docker, oldID)
			_ = writer.finish(PhaseFailed, "重命名旧容器失败："+err.Error(), "")
			return DockerExitFailed
		}
		renamedPrev = true
		newID, err = opts.Docker.ContainerCreate(ctx, oldName, body)
		if err != nil {
			dockerRestoreRaw(ctx, opts.Docker, oldName, previousName, "", renamedPrev, true)
			_ = writer.finish(PhaseFailed, "创建新容器失败："+err.Error(), "")
			return DockerExitFailed
		}
		healthRef = newID
		if err := opts.Docker.ContainerStart(ctx, newID); err != nil {
			dockerRestoreRaw(ctx, opts.Docker, oldName, previousName, newID, renamedPrev, true)
			_ = writer.finish(PhaseFailed, "启动新容器失败："+err.Error(), "")
			return DockerExitFailed
		}
	}

	if err := writer.phase(PhaseHealth); err != nil {
		return DockerExitInvalid
	}
	probe := opts.Health
	if probe == nil {
		probe = HTTPHealthProbe(nil)
	}
	lastLog, healthErr := dockerAwaitHealthy(ctx, opts.Docker, probe, healthRef, port, target, opts.healthTimeout(), opts.healthInterval())
	if healthErr != nil {
		return dockerRollback(ctx, opts, writer, dockerRollbackPlan{
			method:      method,
			project:     project,
			oldName:     oldName,
			oldID:       oldID,
			oldRef:      oldRef,
			newID:       newID,
			previous:    PreviousContainerPrefix + dockerShortID(writer.snapshot().ID),
			renamedPrev: renamedPrev,
			dataDir:     dataDir,
			snapshot:    snapshotNames,
			cause:       "新容器健康检查失败：" + healthErr.Error(),
			log:         lastLog,
		})
	}

	if method == RecreateRaw && renamedPrev {
		previousName := PreviousContainerPrefix + dockerShortID(writer.snapshot().ID)
		_ = opts.Docker.ContainerRemove(ctx, previousName, true)
	}
	dockerCleanupStaging(store, true)
	_ = writer.finish(PhaseSucceeded, "", "")
	return DockerExitOK
}

// dockerRollbackPlan carries everything needed to undo a failed rebuild.
type dockerRollbackPlan struct {
	method      RecreateMethod
	project     ComposeProject
	oldName     string
	oldID       string
	oldRef      string
	newID       string
	previous    string
	renamedPrev bool
	dataDir     string
	snapshot    []string
	cause       string
	log         string
}

// dockerRollback restores the previous container and database, then records
// rolled_back (or failed when the rollback itself could not complete).
func dockerRollback(ctx context.Context, opts DockerOptions, writer *dockerStateWriter, plan dockerRollbackPlan) int {
	_ = writer.phase(PhaseRollingBack)

	var rollbackErr error
	if plan.method == RecreateCompose {
		image := plan.oldRef
		if image == "" {
			image = plan.oldID
		}
		// Recreate the old container without starting it, restore the database
		// snapshot, then start it. Starting first (plain `up -d`) would let the
		// old panel open panel.db while dockerRestoreDB overwrites it, losing
		// whatever the old process had already written.
		rollbackErr = dockerComposeUp(ctx, opts.Compose, plan.project, image, false)
	} else {
		// Put the container back in place without starting it so the database
		// snapshot is restored before the old panel process opens it.
		rollbackErr = dockerRestoreRaw(ctx, opts.Docker, plan.oldName, plan.previous, plan.newID, plan.renamedPrev, false)
	}
	restoreErr := dockerRestoreDB(plan.dataDir, filepath.Join(writer.store.StagingDir(), "db"), plan.snapshot)
	if plan.method == RecreateCompose {
		if startErr := dockerComposeStart(ctx, opts.Compose, plan.project); startErr != nil && rollbackErr == nil {
			rollbackErr = fmt.Errorf("启动旧容器失败: %w", startErr)
		}
	} else if rollbackErr == nil {
		if err := opts.Docker.ContainerStart(ctx, plan.oldName); err != nil {
			rollbackErr = fmt.Errorf("启动旧容器失败: %w", err)
		}
	}

	message := plan.cause
	if plan.method == RecreateCompose {
		message += "；请把 Compose 目录 .env 中的 PANEL_IMAGE 改回旧版本（或 :latest），否则下次 docker compose up -d 会再次尝试升级"
	}
	if rollbackErr != nil {
		message += "；回滚失败：" + rollbackErr.Error()
	}
	if restoreErr != nil {
		message += "；恢复数据库快照失败：" + restoreErr.Error()
	}
	logText := plan.log
	if rollbackErr != nil {
		logText += "\n回滚失败：" + rollbackErr.Error()
	}
	if restoreErr != nil {
		logText += "\n恢复数据库快照失败：" + restoreErr.Error()
	}

	if rollbackErr != nil || restoreErr != nil {
		_ = writer.finish(PhaseFailed, message, logText)
		return DockerExitFailed
	}
	_ = writer.finish(PhaseRolledBack, message, logText)
	return DockerExitFailed
}

// composeBaseArgs returns the "docker compose -p … -f …" argv prefix shared by
// the rebuild commands.
func composeBaseArgs(project ComposeProject) []string {
	args := []string{"compose", "-p", project.Project}
	for _, file := range project.Files {
		args = append(args, "-f", file)
	}
	return args
}

// validateComposeProject rejects incomplete Compose coordinates.
func validateComposeProject(project ComposeProject) error {
	if strings.TrimSpace(project.Project) == "" || strings.TrimSpace(project.Service) == "" || len(project.Files) == 0 {
		return errors.New("Compose 项目信息不完整")
	}
	return nil
}

// dockerComposeUp runs "docker compose -p … -f … up -d --no-deps [--no-start]
// <service>" with PANEL_IMAGE set to image. start=false creates/recreates the
// container without starting it, which the rollback path needs to restore the
// database snapshot first.
func dockerComposeUp(ctx context.Context, runner ComposeCommandRunner, project ComposeProject, image string, start bool) error {
	if err := validateComposeProject(project); err != nil {
		return err
	}
	if strings.TrimSpace(image) == "" {
		return errors.New("缺少要用于重建的镜像")
	}
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	args := composeBaseArgs(project)
	args = append(args, "up", "-d", "--no-deps")
	if !start {
		args = append(args, "--no-start")
	}
	args = append(args, project.Service)
	env := []string{"PANEL_IMAGE=" + image}
	return runner.Run(ctx, project.WorkingDir, "docker", args, env)
}

// dockerComposeStart starts the service container created by
// dockerComposeUp(..., start=false).
func dockerComposeStart(ctx context.Context, runner ComposeCommandRunner, project ComposeProject) error {
	if err := validateComposeProject(project); err != nil {
		return err
	}
	if runner == nil {
		runner = ExecCommandRunner{}
	}
	args := composeBaseArgs(project)
	args = append(args, "start", project.Service)
	return runner.Run(ctx, project.WorkingDir, "docker", args, nil)
}

// dockerRestoreRaw removes the new container (if any), renames the previous
// container back and starts it.
func dockerRestoreRaw(ctx context.Context, docker DockerAPI, oldName, previous, newID string, renamed, start bool) error {
	var firstErr error
	if newID != "" {
		if err := docker.ContainerRemove(ctx, newID, true); err != nil && !dockerNotFound(err) {
			firstErr = fmt.Errorf("删除新容器失败: %w", err)
		}
	}
	if renamed {
		if err := docker.ContainerRename(ctx, previous, oldName); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("恢复旧容器名称失败: %w", err)
		}
	}
	if start && firstErr == nil {
		if err := docker.ContainerStart(ctx, oldName); err != nil {
			firstErr = fmt.Errorf("启动旧容器失败: %w", err)
		}
	}
	return firstErr
}

func dockerStartQuietly(ctx context.Context, docker DockerAPI, id string) {
	_ = docker.ContainerStart(ctx, id)
}

func dockerNotFound(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "no such") || strings.Contains(text, "not found") || strings.Contains(text, "不存在")
}

// dockerAwaitHealthy polls /healthz until it reports want, the container exits,
// or the timeout elapses. It returns the collected diagnostics.
func dockerAwaitHealthy(ctx context.Context, docker DockerAPI, probe DockerHealthProbe, containerRef string, port int, want string, timeout, interval time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	var log strings.Builder
	var lastErr error
	for {
		var inspect ContainerInspect
		inspectErr := docker.ContainerInspect(ctx, containerRef, &inspect)
		if inspectErr == nil {
			if !inspect.State.Running && (inspect.State.Status == "exited" || inspect.State.Status == "dead" || inspect.State.ExitCode != 0) {
				msg := fmt.Sprintf("容器已退出（status=%s, exitCode=%d）", inspect.State.Status, inspect.State.ExitCode)
				if inspect.State.Error != "" {
					msg += "：" + inspect.State.Error
				}
				return log.String(), errors.New(msg)
			}
			ip := dockerContainerIP(inspect)
			// A host-networked panel has no container IP; the helper is on the
			// host network too, so loopback reaches it.
			if dockerNetworkMode(inspect) == "host" {
				ip = "127.0.0.1"
			}
			if ip != "" {
				version, err := probe(ctx, ip, port)
				if err == nil && VersionMatches(version, want) {
					return log.String(), nil
				}
				if err != nil {
					lastErr = err
				} else {
					lastErr = fmt.Errorf("健康检查版本为 %q，期望 %q", version, want)
				}
			} else {
				lastErr = errors.New("容器没有可用的 IP 地址")
			}
		} else {
			lastErr = inspectErr
		}
		if lastErr != nil {
			if log.Len() < 8<<10 {
				log.WriteString(lastErr.Error())
				log.WriteString("\n")
			}
		}
		if !time.Now().Before(deadline) {
			message := "健康检查超时"
			if lastErr != nil {
				message += "：" + lastErr.Error()
			}
			return log.String(), errors.New(message)
		}
		select {
		case <-ctx.Done():
			return log.String(), ctx.Err()
		case <-time.After(interval):
		}
	}
}

// HTTPHealthProbe returns a probe that requests http://<ip>:<port>/healthz.
func HTTPHealthProbe(client *http.Client) DockerHealthProbe {
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}
	return func(ctx context.Context, ip string, port int) (string, error) {
		url := "http://" + net.JoinHostPort(ip, strconv.Itoa(port)) + "/healthz"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return "", err
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("/healthz 返回 HTTP %d", resp.StatusCode)
		}
		var payload struct {
			Status  string `json:"status"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			return "", fmt.Errorf("解析 /healthz 响应失败: %w", err)
		}
		if payload.Status != "ok" {
			return payload.Version, fmt.Errorf("/healthz status=%q", payload.Status)
		}
		return payload.Version, nil
	}
}

// dockerContainerIP returns the IP of the first network (sorted by name) with
// an address assigned.
func dockerContainerIP(inspect ContainerInspect) string {
	names := make([]string, 0, len(inspect.NetworkSettings.Networks))
	for name := range inspect.NetworkSettings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		network := inspect.NetworkSettings.Networks[name]
		if ip := strings.TrimSpace(network.IPAddress); ip != "" {
			return ip
		}
		if network.IPAMConfig != nil && strings.TrimSpace(network.IPAMConfig.IPv4Address) != "" {
			return strings.TrimSpace(network.IPAMConfig.IPv4Address)
		}
	}
	return ""
}

// dockerPanelPort returns the panel's container port from the old container's
// exposed ports, defaulting to 9080.
func dockerPanelPort(inspect ContainerInspect) int {
	ports := make([]string, 0, len(inspect.Config.ExposedPorts))
	for port := range inspect.Config.ExposedPorts {
		ports = append(ports, port)
	}
	sort.Strings(ports)
	for _, port := range ports {
		if slash := strings.IndexByte(port, '/'); slash > 0 && port[slash+1:] == "tcp" {
			if value, err := strconv.Atoi(port[:slash]); err == nil && value > 0 {
				return value
			}
		}
	}
	return DefaultPanelPort
}

func dockerContainerName(inspect ContainerInspect) string {
	return strings.TrimPrefix(strings.TrimSpace(inspect.Name), "/")
}

func dockerShortID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func dockerRandomID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

func dockerDataDirFromStatePath(statePath string) string {
	statePath = strings.TrimSpace(statePath)
	if statePath == "" {
		return ""
	}
	dir := filepath.Dir(statePath)
	if filepath.Base(dir) == datalayout.Updates {
		return filepath.Dir(dir)
	}
	return ""
}

// dockerSnapshotDB copies panel.db* into dstDir. A missing database is not an
// error.
func dockerSnapshotDB(dataDir, dstDir string) ([]string, error) {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return nil, nil
	}
	matches, err := filepath.Glob(datalayout.DBPath(dataDir) + "*")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := dockerCopyFile(path, filepath.Join(dstDir, filepath.Base(path))); err != nil {
			return nil, err
		}
		names = append(names, filepath.Base(path))
	}
	return names, nil
}

// dockerRestoreDB copies the snapshot files back below dataDir.
func dockerRestoreDB(dataDir, snapshotDir string, names []string) error {
	if strings.TrimSpace(dataDir) == "" || len(names) == 0 {
		return nil
	}
	for _, name := range names {
		source := filepath.Join(snapshotDir, name)
		data, err := os.ReadFile(source)
		if err != nil {
			return fmt.Errorf("读取数据库快照 %s 失败: %w", name, err)
		}
		if err := writeFileAtomic(filepath.Join(dataDir, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func dockerCopyFile(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", source, err)
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		return fmt.Errorf("创建数据库快照目录失败: %w", err)
	}
	return writeFileAtomic(destination, data, 0o600)
}

func dockerCleanupStaging(store *Store, everything bool) {
	if store == nil {
		return
	}
	_ = os.RemoveAll(filepath.Join(store.StagingDir(), "db"))
	if everything {
		_ = os.Remove(filepath.Join(store.StagingDir(), "old-container.json"))
	}
}

// DockerStartOptions configures StartDockerUpdate.
type DockerStartOptions struct {
	Docker DockerAPI
	Store  *Store
	// StatePath is the helper's --state argument; defaults to Store.CurrentPath.
	StatePath string
	// UpdateID names the helper container and tags it; defaults to the current
	// state ID.
	UpdateID    string
	Target      string
	Image       string
	ContainerID string
	// DataDir is the Data_Dir path inside the panel container.
	DataDir string
	Arch    string
	Now     func() time.Time
}

// DockerStartResult reports the pulled image and the helper container.
type DockerStartResult struct {
	Image             string `json:"image"`
	HelperContainerID string `json:"helperContainerId"`
}

// StartDockerUpdate is the panel side of a docker update (Requirement 12.3,
// 12.6): it pulls the target image, verifies its version label and
// architecture, then starts the one-shot helper container from the new image.
// The caller writes current.json (phase=starting) first.
func StartDockerUpdate(ctx context.Context, opts DockerStartOptions) (DockerStartResult, error) {
	if opts.Docker == nil {
		return DockerStartResult{}, errors.New("Docker API 不可用")
	}
	target := strings.TrimSpace(opts.Target)
	containerID := strings.TrimSpace(opts.ContainerID)
	if target == "" || containerID == "" {
		return DockerStartResult{}, errors.New("缺少目标版本或旧容器 ID")
	}
	statePath := strings.TrimSpace(opts.StatePath)
	if statePath == "" && opts.Store != nil {
		statePath = opts.Store.CurrentPath()
	}
	if statePath == "" {
		return DockerStartResult{}, errors.New("缺少更新状态文件路径")
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}

	updateID := strings.TrimSpace(opts.UpdateID)
	if updateID == "" && opts.Store != nil {
		if state, err := opts.Store.Current(); err == nil && state != nil {
			updateID = strings.TrimSpace(state.ID)
		}
	}
	if updateID == "" {
		updateID = dockerRandomID()
	}

	setPhase := func(phase, message, image string) {
		if opts.Store == nil {
			return
		}
		state, err := opts.Store.Current()
		if err != nil {
			return
		}
		if state == nil {
			state = &UpdateState{
				ID:        updateID,
				Mode:      "docker",
				Trigger:   "manual",
				To:        target,
				StartedAt: now().UTC(),
			}
		}
		state.Phase = phase
		state.HeartbeatAt = now().UTC()
		if image != "" {
			state.Image = image
		}
		if message != "" {
			state.Error = message
		}
		_ = opts.Store.WriteCurrent(*state)
	}

	var old ContainerInspect
	if err := opts.Docker.ContainerInspect(ctx, containerID, &old); err != nil {
		return DockerStartResult{}, fmt.Errorf("读取面板容器配置失败：%w", err)
	}
	oldRef := strings.TrimSpace(old.Config.Image)
	newRef := TargetImageRef(oldRef, target, opts.Image)
	if newRef == "" {
		newRef = strings.TrimSpace(opts.Image)
	}
	if newRef == "" {
		return DockerStartResult{}, errors.New("无法确定目标镜像地址")
	}

	setPhase(PhasePulling, "", newRef)
	if err := opts.Docker.ImagePull(ctx, newRef); err != nil {
		setPhase(PhaseFailed, "拉取镜像失败："+err.Error(), newRef)
		return DockerStartResult{}, fmt.Errorf("拉取镜像 %s 失败：%w", newRef, err)
	}
	var newImage ImageInspect
	if err := opts.Docker.ImageInspect(ctx, newRef, &newImage); err != nil {
		setPhase(PhaseFailed, "读取新镜像信息失败："+err.Error(), newRef)
		return DockerStartResult{}, fmt.Errorf("读取镜像 %s 信息失败：%w", newRef, err)
	}
	if version := strings.TrimSpace(newImage.Config.Labels[LabelImageVersion]); version == "" || !VersionMatches(version, target) {
		message := fmt.Sprintf("镜像 %s 的 %s 标签为 %q，期望 %q", newRef, LabelImageVersion, version, target)
		setPhase(PhaseFailed, message, newRef)
		return DockerStartResult{}, errors.New(message)
	}
	arch := strings.TrimSpace(opts.Arch)
	if arch == "" {
		arch = runtime.GOARCH
	}
	if strings.TrimSpace(newImage.Architecture) == "" || newImage.Architecture != arch {
		message := fmt.Sprintf("镜像 %s 的架构为 %q，期望 %q", newRef, newImage.Architecture, arch)
		setPhase(PhaseFailed, message, newRef)
		return DockerStartResult{}, errors.New(message)
	}

	helperName := HelperContainerPrefix + dockerShortID(updateID)
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		dataDir = dockerDataDirFromStatePath(statePath)
	}
	binds := dockerHelperBinds(old, dataDir)

	hostConfig := map[string]any{
		"Binds":         binds,
		"AutoRemove":    true,
		"RestartPolicy": map[string]any{"Name": "no"},
	}
	// The helper must join the panel's network, otherwise the daemon either
	// rejects the NetworkingConfig endpoints or attaches the helper to the
	// default bridge, where it cannot reach the new panel's /healthz.
	network := dockerFirstNetwork(old)
	networkMode := dockerNetworkMode(old)
	helperHostNetwork := networkMode == "host" || (networkMode == "" && network == "host")
	switch {
	case helperHostNetwork:
		hostConfig["NetworkMode"] = "host"
	case network != "":
		hostConfig["NetworkMode"] = network
	case networkMode != "" && networkMode != "default" && networkMode != "bridge":
		hostConfig["NetworkMode"] = networkMode
	}
	body := map[string]any{
		"Image": newRef,
		"Cmd": []string{
			"self-update",
			"--mode", "docker",
			"--target", target,
			"--state", statePath,
			"--container", containerID,
		},
		"Labels": map[string]string{
			LabelRole:     RoleUpdateHelper,
			LabelUpdateID: updateID,
		},
		"HostConfig": hostConfig,
	}
	// Host networking has no endpoints to configure; attaching one is rejected
	// by the daemon.
	if network != "" && !helperHostNetwork {
		body["NetworkingConfig"] = ContainerNetworkingConfig{
			EndpointsConfig: map[string]*ContainerEndpointSettings{
				network: {Aliases: []string{helperName}},
			},
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return DockerStartResult{}, fmt.Errorf("编码 Helper 容器配置失败：%w", err)
	}

	helperID, err := opts.Docker.ContainerCreate(ctx, helperName, payload)
	if err != nil {
		setPhase(PhaseFailed, "创建更新 Helper 容器失败："+err.Error(), newRef)
		return DockerStartResult{}, fmt.Errorf("创建更新 Helper 容器失败：%w", err)
	}
	if err := opts.Docker.ContainerStart(ctx, helperID); err != nil {
		setPhase(PhaseFailed, "启动更新 Helper 容器失败："+err.Error(), newRef)
		_ = opts.Docker.ContainerRemove(context.WithoutCancel(ctx), helperID, true)
		return DockerStartResult{}, fmt.Errorf("启动更新 Helper 容器失败：%w", err)
	}
	return DockerStartResult{Image: newRef, HelperContainerID: helperID}, nil
}

// dockerDataBind returns the bind string for Data_Dir using the old container's
// mount source, so legacy layouts keep the same host path.
func dockerDataBind(old ContainerInspect, dataDir string) string {
	for _, mount := range old.Mounts {
		if mount.Source == "" || mount.Destination == "" {
			continue
		}
		if dataDir != "" && filepath.Clean(mount.Destination) == filepath.Clean(dataDir) {
			return mount.Source + ":" + mount.Destination
		}
	}
	if dataDir != "" {
		return dataDir + ":" + dataDir
	}
	return ""
}

// dockerHelperBinds returns the helper's bind mounts: the Docker socket, the
// Data_Dir using the old mount's source, and the Compose working directory
// read-only so the helper can read the Compose files.
func dockerHelperBinds(old ContainerInspect, dataDir string) []string {
	var binds []string
	seen := map[string]bool{}
	add := func(bind string) {
		if bind == "" {
			return
		}
		destination := dockerBindDestination(bind)
		if destination == "" || seen[destination] {
			return
		}
		seen[destination] = true
		binds = append(binds, bind)
	}
	add(dockerSocketBind(old))
	add(dockerDataBind(old, dataDir))
	if workingDir := strings.TrimSpace(old.Config.Labels[LabelComposeWorkingDir]); workingDir != "" {
		add(workingDir + ":" + workingDir + ":ro")
	}
	return binds
}

// dockerBindDestination returns the container path of a source:destination[:opts]
// bind string.
func dockerBindDestination(bind string) string {
	parts := strings.Split(bind, ":")
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// dockerSocketBind reuses the old container's docker.sock bind when present.
func dockerSocketBind(old ContainerInspect) string {
	for _, mount := range old.Mounts {
		if filepath.Clean(mount.Destination) == DockerSocketPath && mount.Source != "" {
			return mount.Source + ":" + mount.Destination
		}
	}
	return DockerSocketPath + ":" + DockerSocketPath
}

// dockerNetworkMode returns HostConfig.NetworkMode of the inspected container
// ("host", "bridge", "default", a custom network name, or empty).
func dockerNetworkMode(old ContainerInspect) string {
	if len(old.HostConfig) == 0 {
		return ""
	}
	var hostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	}
	if err := json.Unmarshal(old.HostConfig, &hostConfig); err != nil {
		return ""
	}
	return strings.TrimSpace(hostConfig.NetworkMode)
}

// dockerFirstNetwork returns the first attached network name (sorted).
func dockerFirstNetwork(old ContainerInspect) string {
	names := make([]string, 0, len(old.NetworkSettings.Networks))
	for name := range old.NetworkSettings.Networks {
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return names[0]
}
