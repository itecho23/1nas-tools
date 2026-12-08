package standalone

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/ports"
	"github.com/itecho23/1nas-tools/internal/renderer"
)

// Options configures a standalone render or deployment of one catalog app.
type Options struct {
	AppID                 string
	Name                  string
	Dir                   string
	DataRoot              string
	StorageRoot           string
	HostIP                string
	PUID                  int
	PGID                  int
	TZ                    string
	Ports                 map[string]int
	Mounts                map[string]string
	Env                   map[string]string
	AutoPort              bool
	SkipPortCheck         bool
	AcceptRisks           bool
	RequireRiskAcceptance bool
	Overwrite             bool
	Pull                  bool
	HostRoot              string
	DockerHost            string
	// PortSnapshot overrides host port probing (used by unit tests).
	PortSnapshot *ports.Snapshot
	// OnStep receives lifecycle notifications for each Apply stage when non-nil.
	OnStep func(step, total int, title string, done bool, err error)
}

// PortAdjustment records a preferred port that was shifted to avoid a host conflict.
type PortAdjustment struct {
	Name      string `json:"name"`
	Preferred int    `json:"preferred"`
	Allocated int    `json:"allocated"`
	Protocol  string `json:"protocol"`
	Message   string `json:"message"`
}

// RisksRequiredError is returned when an app declares privileged/elevated
// capabilities and AcceptRisks was not set.
type RisksRequiredError struct {
	AppID string
	Risks []catalog.Risk
}

func (e *RisksRequiredError) Error() string {
	ids := make([]string, 0, len(e.Risks))
	for _, r := range e.Risks {
		ids = append(ids, r.ID)
	}
	return fmt.Sprintf("应用 %s 包含高权限风险声明（%s），请确认后添加 --accept-risks 或 -y 继续", e.AppID, strings.Join(ids, ", "))
}

// Result describes one rendered or deployed standalone app project.
type Result struct {
	App              catalog.App       `json:"app"`
	ProjectName      string            `json:"projectName"`
	Dir              string            `json:"dir"`
	ComposePath      string            `json:"composePath,omitempty"`
	EnvPath          string            `json:"envPath,omitempty"`
	Plan             *renderer.Plan    `json:"plan"`
	GeneratedSecrets map[string]string `json:"generatedSecrets,omitempty"`
	PortAdjustments  []PortAdjustment  `json:"portAdjustments,omitempty"`
	AccessURLs       []string          `json:"accessUrls,omitempty"`
	Warnings         []string          `json:"warnings,omitempty"`
}

// Prepare loads the app, checks risks/ports, generates missing secrets, and
// renders the Compose plan without modifying disk or Docker.
func Prepare(ctx context.Context, src Source, opts Options) (*Result, error) {
	appID := strings.TrimSpace(opts.AppID)
	if appID == "" {
		return nil, errors.New("请指定应用 ID（运行 `1nas-tools app list` 查看全部应用）")
	}
	cat, err := src.Load()
	if err != nil {
		return nil, err
	}
	app, ok := cat.App(appID)
	if !ok {
		return nil, FormatNotFoundError(cat, appID)
	}
	if opts.RequireRiskAcceptance && len(app.Risks) > 0 && !opts.AcceptRisks {
		return nil, &RisksRequiredError{AppID: app.ID, Risks: append([]catalog.Risk(nil), app.Risks...)}
	}

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = app.ID
	}

	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		dir = filepath.Join(".", name)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("解析项目目录失败: %w", err)
	}

	dataRoot := strings.TrimSpace(opts.DataRoot)
	if dataRoot == "" {
		dataRoot = absDir
	} else {
		dataRoot, err = filepath.Abs(dataRoot)
		if err != nil {
			return nil, fmt.Errorf("解析数据目录失败: %w", err)
		}
	}

	storageRoot := strings.TrimSpace(opts.StorageRoot)
	if storageRoot == "" {
		storageRoot = filepath.Join(dataRoot, "storage")
	} else {
		storageRoot, err = filepath.Abs(storageRoot)
		if err != nil {
			return nil, fmt.Errorf("解析存储目录失败: %w", err)
		}
	}

	hostIP := strings.TrimSpace(opts.HostIP)
	if hostIP == "" {
		hostIP = "0.0.0.0"
	}

	puid := opts.PUID
	pgid := opts.PGID
	if puid <= 0 {
		if uid := os.Getuid(); uid > 0 {
			puid = uid
		} else {
			puid = 1000
		}
	}
	if pgid <= 0 {
		if gid := os.Getgid(); gid > 0 {
			pgid = gid
		} else {
			pgid = 1000
		}
	}

	tz := strings.TrimSpace(opts.TZ)
	if tz == "" {
		tz = strings.TrimSpace(os.Getenv("TZ"))
	}
	if tz == "" {
		tz = "Asia/Shanghai"
	}

	var warnings []string
	if len(app.Arch) > 0 && !containsString(app.Arch, runtime.GOARCH) {
		warnings = append(warnings, fmt.Sprintf("当前主机架构 %s 不在应用声明的架构列表（%s）中，容器可能无法启动", runtime.GOARCH, strings.Join(app.Arch, "/")))
	}

	mounts := make(map[string]string, len(opts.Mounts))
	for k, v := range opts.Mounts {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "${") {
			abs, err := filepath.Abs(trimmed)
			if err != nil {
				return nil, fmt.Errorf("挂载 %s 路径无效: %w", k, err)
			}
			trimmed = abs
		}
		mounts[k] = trimmed
	}

	// Validate explicit port override names before probing host ports.
	for nameKey := range opts.Ports {
		if _, exists := app.Ports[nameKey]; !exists {
			return nil, fmt.Errorf("应用 %s 没有声明端口 %q（可用端口：%s）", app.ID, nameKey, strings.Join(sortedPortKeys(app.Ports), ", "))
		}
	}

	portOverrides, adjustments, portWarnings, err := resolveHostPorts(ctx, &app, hostIP, opts)
	if err != nil {
		return nil, err
	}
	warnings = append(warnings, portWarnings...)

	secretsAll, generatedSecrets, err := GenerateSecrets(&app, opts.Env)
	if err != nil {
		return nil, err
	}

	envOverrides := map[string]string{}
	for k, v := range opts.Env {
		if spec, ok := app.Env[k]; ok && spec.Secret {
			continue
		}
		envOverrides[k] = v
	}

	tmpl, err := src.ReadTemplate(&app)
	if err != nil {
		return nil, err
	}

	plan, err := renderer.Render(&app, tmpl, renderer.Params{
		InstanceID:   sanitizeInstanceID(name),
		InstanceName: name,
		DataRoot:     dataRoot,
		StorageRoot:  storageRoot,
		PUID:         puid,
		PGID:         pgid,
		TZ:           tz,
		HostIP:       hostIP,
		AllowAnyBind: true,
		Ports:        portOverrides,
		Mounts:       mounts,
		Secrets:      secretsAll,
		Env:          envOverrides,
	})
	if err != nil {
		if strings.Contains(err.Error(), "为必填项") {
			return nil, fmt.Errorf("%w（请通过 --env KEY=VALUE 传入必填环境变量，或运行 `1nas-tools app info %s` 查看参数说明）", err, app.ID)
		}
		return nil, err
	}

	lanIP := detectLANIP()
	accessURLs := buildAccessURLs(&app, plan, lanIP)

	return &Result{
		App:              app,
		ProjectName:      name,
		Dir:              absDir,
		ComposePath:      filepath.Join(absDir, "compose.yaml"),
		EnvPath:          filepath.Join(absDir, ".env"),
		Plan:             plan,
		GeneratedSecrets: generatedSecrets,
		PortAdjustments:  adjustments,
		AccessURLs:       accessURLs,
		Warnings:         warnings,
	}, nil
}

// WriteProject writes compose.yaml, .env (0600), and creates required bind
// mount directories on disk.
func WriteProject(res *Result, overwrite bool, puid, pgid int) error {
	if res == nil || res.Plan == nil {
		return errors.New("standalone: 渲染结果为空")
	}
	if !overwrite {
		if _, err := os.Stat(res.ComposePath); err == nil {
			return fmt.Errorf("目标目录 %s 已存在 compose.yaml（如需覆盖请添加 --overwrite，或通过 --dir 指定新目录）", res.Dir)
		}
	}
	if err := os.MkdirAll(res.Dir, 0o750); err != nil {
		return fmt.Errorf("创建项目目录 %s 失败: %w", res.Dir, err)
	}
	for _, mount := range res.Plan.Mounts {
		if mount.Type != "bind" || mount.HostPath == "" || mount.HostPath == "/var/run/docker.sock" {
			continue
		}
		spec, ok := res.App.Mounts[mount.Name]
		if ok && !spec.Create {
			continue
		}
		if info, err := os.Stat(mount.HostPath); err == nil {
			if !info.IsDir() {
				continue
			}
		} else if errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(mount.HostPath, 0o755); err != nil {
				return fmt.Errorf("创建挂载目录 %s 失败: %w", mount.HostPath, err)
			}
			if os.Geteuid() == 0 && puid > 0 && pgid > 0 {
				_ = os.Chown(mount.HostPath, puid, pgid)
			}
		}
	}
	if err := os.WriteFile(res.ComposePath, []byte(res.Plan.Compose), 0o640); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", res.ComposePath, err)
	}
	envBody := FormatEnvFile(res.Plan.Env)
	if err := os.WriteFile(res.EnvPath, []byte(envBody), 0o600); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", res.EnvPath, err)
	}
	return nil
}

// FormatEnvFile formats key=value lines sorted by key.
func FormatEnvFile(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+"="+env[k])
	}
	return strings.Join(lines, "\n") + "\n"
}

// Apply writes project files for an already-prepared Result, validates compose
// config, pulls images (when opts.Pull is true), and starts containers.
func Apply(ctx context.Context, exec compose.Executor, res *Result, opts Options) error {
	if exec == nil {
		return errors.New("standalone: compose 执行器不能为空")
	}
	if res == nil || res.Plan == nil {
		return errors.New("standalone: 部署计划为空")
	}
	puid := opts.PUID
	pgid := opts.PGID
	if puid <= 0 {
		if uid := os.Getuid(); uid > 0 {
			puid = uid
		} else {
			puid = 1000
		}
	}
	if pgid <= 0 {
		if gid := os.Getgid(); gid > 0 {
			pgid = gid
		} else {
			pgid = 1000
		}
	}
	totalSteps := 2
	if opts.Pull {
		totalSteps = 3
	}
	notify := func(step int, title string, done bool, err error) {
		if opts.OnStep != nil {
			opts.OnStep(step, totalSteps, title, done, err)
		}
	}

	step := 1
	notify(step, "写入配置并校验 compose.yaml", false, nil)
	if err := WriteProject(res, opts.Overwrite, puid, pgid); err != nil {
		notify(step, "写入配置并校验 compose.yaml", true, err)
		return err
	}
	project := compose.Project{Name: res.ProjectName, Dir: res.Dir}
	if _, err := exec.Config(ctx, project); err != nil {
		wrapped := fmt.Errorf("校验 compose.yaml 失败: %w", err)
		notify(step, "写入配置并校验 compose.yaml", true, wrapped)
		return wrapped
	}
	notify(step, "写入配置并校验 compose.yaml", true, nil)

	if opts.Pull {
		step++
		notify(step, "拉取容器镜像", false, nil)
		if err := exec.Pull(ctx, project); err != nil {
			wrapped := fmt.Errorf("拉取镜像失败: %w", err)
			notify(step, "拉取容器镜像", true, wrapped)
			return wrapped
		}
		notify(step, "拉取容器镜像", true, nil)
	}

	step++
	notify(step, "启动并等待容器就绪", false, nil)
	if err := exec.Up(ctx, project); err != nil {
		wrapped := fmt.Errorf("启动容器失败: %w", err)
		notify(step, "启动并等待容器就绪", true, wrapped)
		return wrapped
	}
	notify(step, "启动并等待容器就绪", true, nil)
	return nil
}

// Up renders, writes files, validates compose config, pulls images (with mirror
// fallback when configured on exec), and starts containers via docker compose.
func Up(ctx context.Context, exec compose.Executor, src Source, opts Options) (*Result, error) {
	if exec == nil {
		return nil, errors.New("standalone: compose 执行器不能为空")
	}
	opts.RequireRiskAcceptance = true
	res, err := Prepare(ctx, src, opts)
	if err != nil {
		return nil, err
	}
	if err := Apply(ctx, exec, res, opts); err != nil {
		return res, err
	}
	return res, nil
}

// Down stops and removes containers/networks for a standalone compose project.
// User data directories are preserved; only compose.yaml and .env are removed
// when removeFiles is true.
func Down(ctx context.Context, exec compose.Executor, dir, projectName string, removeFiles bool) error {
	if exec == nil {
		return errors.New("standalone: compose 执行器不能为空")
	}
	absDir, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return fmt.Errorf("解析项目目录失败: %w", err)
	}
	composeFile := filepath.Join(absDir, "compose.yaml")
	if _, err := os.Stat(composeFile); err != nil {
		return fmt.Errorf("目录 %s 下未找到 compose.yaml", absDir)
	}
	name := strings.TrimSpace(projectName)
	if name == "" {
		name = filepath.Base(absDir)
	}
	if err := exec.Down(ctx, compose.Project{Name: name, Dir: absDir}); err != nil {
		return err
	}
	if removeFiles {
		_ = os.Remove(composeFile)
		_ = os.Remove(filepath.Join(absDir, ".env"))
	}
	return nil
}

func resolveHostPorts(ctx context.Context, app *catalog.App, hostIP string, opts Options) (map[string]renderer.PortOverride, []PortAdjustment, []string, error) {
	overrides := map[string]renderer.PortOverride{}
	if len(app.Ports) == 0 {
		return overrides, nil, nil, nil
	}
	if opts.SkipPortCheck {
		for k, portNum := range opts.Ports {
			overrides[k] = renderer.PortOverride{HostPort: portNum, BindIP: hostIP}
		}
		return overrides, nil, nil, nil
	}

	snapshot := opts.PortSnapshot
	probeLocalBind := false
	if snapshot == nil {
		hostRoot := opts.HostRoot
		if hostRoot == "" && runtime.GOOS == "linux" {
			hostRoot = "/"
		}
		dockerHost := host.ResolveDockerHost(opts.DockerHost)
		snapshot = ports.Collect(ctx, ports.CollectOptions{
			HostRoot:   hostRoot,
			DockerHost: dockerHost,
			SkipProc:   hostRoot == "",
		})
		probeLocalBind = runtime.GOOS != "linux"
	}

	hostNetwork := hasRisk(app.Risks, "host_network")
	keys := sortedPortKeys(app.Ports)
	requests := make([]ports.Request, 0, len(keys))
	for _, key := range keys {
		spec := app.Ports[key]
		prefer := spec.Prefer
		fixed := spec.Fixed || !opts.AutoPort
		if explicit, ok := opts.Ports[key]; ok {
			prefer = explicit
			fixed = true
		}
		requests = append(requests, ports.Request{
			Name:          key,
			ContainerPort: spec.Container,
			Prefer:        prefer,
			Protocol:      spec.Protocol,
			BindIP:        hostIP,
			Fixed:         fixed,
			HostNetwork:   hostNetwork,
		})
	}

	// On macOS (and other non-Linux hosts without /proc/net/tcp), probe local
	// host sockets directly so ports held by macOS services (e.g. AirPlay on
	// 5000/7000) or local dev servers are detected and auto-shifted cleanly.
	if probeLocalBind {
		probeSnapshotForRequests(snapshot, requests, hostIP)
	}

	allocator := ports.NewAllocator(snapshot, ports.AllocatorOptions{
		DefaultBindIP: hostIP,
		AllowAnyBind:  true,
	})
	allocs, err := allocator.Allocate(requests)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w（可用 --port <名称>=<空闲端口> 覆盖，或添加 --no-port-check 跳过检测）", err)
	}
	if probeLocalBind {
		for attempt := 0; attempt < 20; attempt++ {
			reprobe := false
			for _, alloc := range allocs {
				if alloc.Conflict || alloc.HostPort <= 0 {
					continue
				}
				if ports.CheckLocalPortBusy(alloc.Protocol, hostIP, alloc.HostPort) {
					snapshot.Bindings = append(snapshot.Bindings, ports.Binding{
						Port:     alloc.HostPort,
						Protocol: ports.NormalizeProtocol(alloc.Protocol),
						IP:       hostIP,
						Source:   "host",
						Owner:    "本机进程",
					})
					reprobe = true
				}
			}
			if !reprobe {
				break
			}
			allocator = ports.NewAllocator(snapshot, ports.AllocatorOptions{
				DefaultBindIP: hostIP,
				AllowAnyBind:  true,
			})
			allocs, err = allocator.Allocate(requests)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("%w（可用 --port <名称>=<空闲端口> 覆盖，或添加 --no-port-check 跳过检测）", err)
			}
		}
	}

	var adjustments []PortAdjustment
	var warnings []string
	for _, alloc := range allocs {
		if alloc.Conflict {
			warnings = append(warnings, alloc.Message)
			continue
		}
		if alloc.HostPort > 0 {
			overrides[alloc.Name] = renderer.PortOverride{HostPort: alloc.HostPort, BindIP: hostIP}
			if alloc.Suggested && alloc.Requested > 0 && alloc.HostPort != alloc.Requested {
				adjustments = append(adjustments, PortAdjustment{
					Name:      alloc.Name,
					Preferred: alloc.Requested,
					Allocated: alloc.HostPort,
					Protocol:  alloc.Protocol,
					Message:   alloc.Message,
				})
			}
		}
	}
	return overrides, adjustments, warnings, nil
}

func buildAccessURLs(app *catalog.App, plan *renderer.Plan, lanIP string) []string {
	if app == nil || plan == nil {
		return nil
	}
	host := lanIP
	if host == "" {
		host = "<主机IP>"
	}
	urls := make([]string, 0, len(plan.Ports))
	for _, mapping := range plan.Ports {
		spec, ok := app.Ports[mapping.Name]
		if !ok || !spec.Show {
			continue
		}
		scheme := strings.ToLower(strings.TrimSpace(spec.Protocol))
		if scheme != "http" && scheme != "https" {
			continue
		}
		targetHost := mapping.BindIP
		if targetHost == "" || targetHost == "0.0.0.0" {
			targetHost = host
		}
		urls = append(urls, fmt.Sprintf("%s://%s:%d", scheme, targetHost, mapping.HostPort))
	}
	return urls
}

func probeSnapshotForRequests(snapshot *ports.Snapshot, requests []ports.Request, hostIP string) {
	if snapshot == nil {
		return
	}
	for _, req := range requests {
		if req.Prefer <= 0 {
			continue
		}
		proto := ports.NormalizeProtocol(req.Protocol)
		if snapshot.IsFree(req.Prefer, proto, hostIP) && ports.CheckLocalPortBusy(proto, hostIP, req.Prefer) {
			snapshot.Bindings = append(snapshot.Bindings, ports.Binding{
				Port:     req.Prefer,
				Protocol: proto,
				IP:       hostIP,
				Source:   "host",
				Owner:    "本机进程",
			})
		}
	}
}

func detectLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		lower := strings.ToLower(iface.Name)
		if strings.HasPrefix(lower, "docker") || strings.HasPrefix(lower, "br-") || strings.HasPrefix(lower, "veth") ||
			strings.HasPrefix(lower, "utun") || strings.HasPrefix(lower, "awdl") || strings.HasPrefix(lower, "llw") ||
			strings.HasPrefix(lower, "anpi") || strings.HasPrefix(lower, "bridge") || strings.HasPrefix(lower, "vmnet") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipnet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsUnspecified() {
				continue
			}
			if strings.HasPrefix(lower, "en") || strings.HasPrefix(lower, "eth") || strings.HasPrefix(lower, "wlan") {
				return v4.String()
			}
			if fallback == "" {
				fallback = v4.String()
			}
		}
	}
	return fallback
}

func sanitizeInstanceID(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-_")
	if s == "" {
		return "app"
	}
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func hasRisk(risks []catalog.Risk, riskID string) bool {
	for _, r := range risks {
		if r.ID == riskID {
			return true
		}
	}
	return false
}

func sortedPortKeys(m map[string]catalog.Port) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
