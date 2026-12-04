package catalog

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
)

// DockerInfo is the subset of Docker daemon state needed for compatibility.
type DockerInfo struct {
	Available  bool   `json:"available"`
	Version    string `json:"version,omitempty"`
	APIVersion string `json:"apiVersion,omitempty"`
}

// MemoryInfo is the host memory snapshot used for compatibility checks.
type MemoryInfo struct {
	TotalBytes     uint64 `json:"totalBytes"`
	AvailableBytes uint64 `json:"availableBytes"`
}

// PortUsage is one listening port on the host.
type PortUsage struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// PathState is the result of probing one host path. Writable only matters when
// Exists is true.
type PathState struct {
	Exists   bool
	Writable bool
	Error    string
}

// HostInfo is the host capability snapshot consumed by the compatibility
// engine. ProbePath is optional: when nil, path checks are reported as skipped.
type HostInfo struct {
	Arch        string
	PlatformID  string
	Docker      DockerInfo
	Memory      MemoryInfo
	Ports       []PortUsage
	PortsKnown  bool
	DataRoot    string
	StorageRoot string
	ProbePath   func(hostPath string) PathState
}

// Check is one compatibility check result.
type Check struct {
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	Title       string         `json:"title"`
	Status      string         `json:"status"`
	Code        string         `json:"code,omitempty"`
	Message     string         `json:"message"`
	Evidence    map[string]any `json:"evidence,omitempty"`
	Remediation string         `json:"remediation,omitempty"`
}

// Summary aggregates check results by status.
type Summary struct {
	Passed   int `json:"passed"`
	Warnings int `json:"warnings"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
}

// Reason is one warning or blocking reason.
type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Compatibility is the result of evaluating one application against a host.
type Compatibility struct {
	Status         string    `json:"status"`
	Summary        Summary   `json:"summary"`
	BlockingReason string    `json:"blockingReason,omitempty"`
	Reasons        []Reason  `json:"reasons"`
	Checks         []Check   `json:"checks"`
	CheckedAt      time.Time `json:"checkedAt"`
}

// Evaluate runs every compatibility check for an application on a host.
func Evaluate(app *App, host HostInfo) Compatibility {
	checks := make([]Check, 0, 10)
	checks = append(checks, checkArch(app, host))
	if strings.TrimSpace(app.Requires.DockerAPI) != "" {
		checks = append(checks, checkDockerAPI(app, host))
	}
	if app.MinMemoryMB > 0 {
		checks = append(checks, checkMemory(app, host))
	}
	if len(app.Requires.Platforms) > 0 {
		checks = append(checks, checkPlatform(app, host))
	}
	checks = append(checks, checkPorts(app, host)...)
	checks = append(checks, checkPaths(app, host)...)

	result := Compatibility{
		CheckedAt: time.Now().UTC(),
		Checks:    checks,
		Reasons:   []Reason{},
	}
	for _, check := range checks {
		switch check.Status {
		case CheckPass:
			result.Summary.Passed++
		case CheckWarn:
			result.Summary.Warnings++
			result.Reasons = append(result.Reasons, Reason{Code: check.Code, Message: check.Message})
		case CheckFail:
			result.Summary.Failed++
			result.Reasons = append(result.Reasons, Reason{Code: check.Code, Message: check.Message})
			if result.BlockingReason == "" {
				result.BlockingReason = check.Message
			}
		default:
			result.Summary.Skipped++
		}
	}
	switch {
	case result.Summary.Failed > 0:
		result.Status = CompatibilityIncompatible
	case result.Summary.Warnings > 0:
		result.Status = CompatibilityWarnings
	default:
		result.Status = CompatibilityCompatible
	}
	return result
}

func checkArch(app *App, host HostInfo) Check {
	check := Check{
		ID:       "arch",
		Category: "platform",
		Title:    "CPU 架构",
		Evidence: map[string]any{"hostArch": host.Arch, "supportedArch": app.Arch},
	}
	if len(app.Arch) == 0 {
		check.Status = CheckSkip
		check.Message = "应用未声明支持的架构"
		return check
	}
	if strings.TrimSpace(host.Arch) == "" {
		check.Status = CheckSkip
		check.Message = "无法读取宿主 CPU 架构"
		return check
	}
	current := normalizeArch(host.Arch)
	for _, supported := range app.Arch {
		if normalizeArch(supported) == current {
			check.Status = CheckPass
			check.Message = fmt.Sprintf("宿主架构 %s 受支持", current)
			return check
		}
	}
	check.Status = CheckFail
	check.Code = "E_ARCH_UNSUPPORTED"
	check.Message = fmt.Sprintf("应用仅支持 %s，当前宿主为 %s", strings.Join(app.Arch, "、"), current)
	check.Remediation = "换用支持该架构的主机，或等待应用提供多架构镜像"
	return check
}

func checkDockerAPI(app *App, host HostInfo) Check {
	check := Check{
		ID:       "docker.api",
		Category: "docker",
		Title:    "Docker API 版本",
		Evidence: map[string]any{"required": app.Requires.DockerAPI, "current": host.Docker.APIVersion, "dockerAvailable": host.Docker.Available},
	}
	if !host.Docker.Available {
		check.Status = CheckFail
		check.Code = "E_DOCKER_UNAVAILABLE"
		check.Message = "Docker 守护进程不可用，无法校验 API 版本"
		check.Remediation = "确认 Docker 服务已启动，且面板容器挂载了 /var/run/docker.sock"
		return check
	}
	if strings.TrimSpace(host.Docker.APIVersion) == "" {
		check.Status = CheckWarn
		check.Code = "E_DOCKER_VERSION"
		check.Message = "无法读取 Docker API 版本，部署前请再次确认"
		return check
	}
	ok, err := satisfiesVersion(host.Docker.APIVersion, app.Requires.DockerAPI)
	if err != nil {
		check.Status = CheckWarn
		check.Code = "E_DOCKER_VERSION"
		check.Message = "Docker API 版本约束无法解析：" + err.Error()
		return check
	}
	if !ok {
		check.Status = CheckFail
		check.Code = "E_DOCKER_VERSION"
		check.Message = fmt.Sprintf("需要 Docker API %s，当前为 %s", app.Requires.DockerAPI, host.Docker.APIVersion)
		check.Remediation = "升级 Docker 到 20.10 或更高版本"
		return check
	}
	check.Status = CheckPass
	check.Message = fmt.Sprintf("Docker API %s 满足 %s", host.Docker.APIVersion, app.Requires.DockerAPI)
	return check
}

func checkMemory(app *App, host HostInfo) Check {
	requiredBytes := uint64(app.MinMemoryMB) * 1024 * 1024
	check := Check{
		ID:       "memory",
		Category: "memory",
		Title:    "内存容量",
		Evidence: map[string]any{
			"requiredMb":     app.MinMemoryMB,
			"totalBytes":     host.Memory.TotalBytes,
			"availableBytes": host.Memory.AvailableBytes,
		},
	}
	if host.Memory.TotalBytes == 0 {
		check.Status = CheckSkip
		check.Message = "无法读取宿主内存信息"
		return check
	}
	if host.Memory.TotalBytes < requiredBytes {
		check.Status = CheckFail
		check.Code = "E_MEMORY_LOW"
		check.Message = fmt.Sprintf("应用至少需要 %d MiB 内存，当前主机共 %s", app.MinMemoryMB, formatBytes(host.Memory.TotalBytes))
		check.Remediation = "释放内存或更换内存更大的主机后再部署"
		return check
	}
	if host.Memory.AvailableBytes > 0 && host.Memory.AvailableBytes < requiredBytes {
		check.Status = CheckWarn
		check.Code = "E_MEMORY_LOW"
		check.Message = fmt.Sprintf("可用内存 %s 低于应用建议的 %d MiB，部署后可能影响其他服务", formatBytes(host.Memory.AvailableBytes), app.MinMemoryMB)
		check.Remediation = "关闭部分服务释放内存后再部署"
		return check
	}
	check.Status = CheckPass
	check.Message = fmt.Sprintf("内存充足（共 %s）", formatBytes(host.Memory.TotalBytes))
	return check
}

func checkPlatform(app *App, host HostInfo) Check {
	check := Check{
		ID:       "platform",
		Category: "platform",
		Title:    "主机平台",
		Evidence: map[string]any{"hostPlatform": host.PlatformID, "supportedPlatforms": app.Requires.Platforms},
	}
	if strings.TrimSpace(host.PlatformID) == "" {
		check.Status = CheckSkip
		check.Message = "无法识别宿主平台"
		return check
	}
	for _, platform := range app.Requires.Platforms {
		if strings.EqualFold(strings.TrimSpace(platform), host.PlatformID) {
			check.Status = CheckPass
			check.Message = fmt.Sprintf("宿主平台 %s 受支持", host.PlatformID)
			return check
		}
	}
	check.Status = CheckWarn
	check.Code = "E_PLATFORM_UNSUPPORTED"
	check.Message = fmt.Sprintf("应用声明支持的平台为 %s，当前为 %s，可能存在兼容问题", strings.Join(app.Requires.Platforms, "、"), host.PlatformID)
	return check
}

func checkPorts(app *App, host HostInfo) []Check {
	names := make([]string, 0, len(app.Ports))
	for name := range app.Ports {
		names = append(names, name)
	}
	sort.Strings(names)

	used := map[string]bool{}
	for _, port := range host.Ports {
		used[portKey(port.Port, port.Protocol)] = true
	}

	checks := make([]Check, 0, len(names))
	for _, name := range names {
		port := app.Ports[name]
		check := Check{
			ID:       "port." + name,
			Category: "network",
			Title:    "端口 " + name,
			Evidence: map[string]any{
				"containerPort": port.Container,
				"preferPort":    port.Prefer,
				"protocol":      port.Protocol,
			},
		}
		if port.Prefer == 0 {
			check.Status = CheckSkip
			check.Message = "未设置建议端口，部署时自动分配"
			checks = append(checks, check)
			continue
		}
		if !host.PortsKnown {
			check.Status = CheckSkip
			check.Message = "宿主端口信息不可用，部署前将再次检查"
			checks = append(checks, check)
			continue
		}
		protocol := normalizeProtocol(port.Protocol)
		if used[portKey(port.Prefer, protocol)] {
			suggested := nextFreePort(port.Prefer, protocol, used)
			check.Evidence["suggestedPort"] = suggested
			if port.Fixed {
				check.Status = CheckFail
				check.Code = "E_PORT_CONFLICT"
				check.Message = fmt.Sprintf("固定端口 %d/%s 已被占用", port.Prefer, protocol)
				check.Remediation = "停止占用该端口的服务后再部署"
			} else {
				check.Status = CheckWarn
				check.Code = "E_PORT_CONFLICT"
				if suggested > 0 {
					check.Message = fmt.Sprintf("建议端口 %d 已被占用，可改用 %d", port.Prefer, suggested)
				} else {
					check.Message = fmt.Sprintf("建议端口 %d 已被占用", port.Prefer)
				}
			}
			checks = append(checks, check)
			continue
		}
		check.Status = CheckPass
		check.Message = fmt.Sprintf("建议端口 %d/%s 可用", port.Prefer, protocol)
		checks = append(checks, check)
	}
	return checks
}

func checkPaths(app *App, host HostInfo) []Check {
	names := make([]string, 0, len(app.Mounts))
	for name := range app.Mounts {
		names = append(names, name)
	}
	sort.Strings(names)

	checks := make([]Check, 0, len(names))
	for _, name := range names {
		mount := app.Mounts[name]
		check := Check{
			ID:       "path." + name,
			Category: "storage",
			Title:    "挂载路径 " + name,
			Evidence: map[string]any{"target": mount.Target, "mode": mount.Mode, "required": mount.Required, "create": mount.Create},
		}
		if mount.Type == "volume" {
			check.Status = CheckSkip
			check.Message = "命名卷由 Docker 管理，无需检查宿主路径"
			checks = append(checks, check)
			continue
		}
		if strings.TrimSpace(mount.Default) == "" {
			check.Status = CheckSkip
			check.Message = "未声明默认路径，将在部署向导中选择"
			checks = append(checks, check)
			continue
		}
		hostPath, ok := expandHostPath(mount.Default, host)
		if !ok {
			check.Status = CheckSkip
			check.Message = "路径包含未配置变量，将在部署向导中选择"
			checks = append(checks, check)
			continue
		}
		check.Evidence["hostPath"] = hostPath
		if host.ProbePath == nil {
			check.Status = CheckSkip
			check.Message = "未启用路径探测"
			checks = append(checks, check)
			continue
		}
		state := host.ProbePath(hostPath)
		check.Evidence["exists"] = state.Exists
		if state.Error != "" {
			check.Status = CheckWarn
			check.Code = "E_PATH_PERMISSION"
			check.Message = "无法检查路径：" + state.Error
			check.Remediation = "确认 /host 已挂载且面板进程有读取权限"
			checks = append(checks, check)
			continue
		}
		if !state.Exists {
			if mount.Create {
				check.Status = CheckPass
				check.Message = "路径不存在，部署时将自动创建"
			} else {
				check.Status = CheckWarn
				check.Code = "E_PATH_NOT_FOUND"
				check.Message = "路径不存在：" + hostPath
				check.Remediation = "先在宿主创建该目录，或在部署向导中选择已有目录"
			}
			checks = append(checks, check)
			continue
		}
		if mount.Mode == "rw" && !state.Writable {
			check.Status = CheckWarn
			check.Code = "E_PATH_PERMISSION"
			check.Message = "路径不可写：" + hostPath
			check.Remediation = "调整目录权限或 PUID/PGID 后重试"
			checks = append(checks, check)
			continue
		}
		check.Status = CheckPass
		check.Message = "路径可用：" + hostPath
		checks = append(checks, check)
	}
	return checks
}

func expandHostPath(raw string, host HostInfo) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	replacements := []struct {
		token string
		value string
	}{
		{"${APPDATA}", appDataPath(host.DataRoot)},
		{"${DATA_ROOT}", strings.TrimSpace(host.DataRoot)},
		{"${STORAGE}", strings.TrimSpace(host.StorageRoot)},
	}
	for _, replacement := range replacements {
		if !strings.Contains(value, replacement.token) {
			continue
		}
		if replacement.value == "" {
			return "", false
		}
		value = strings.ReplaceAll(value, replacement.token, replacement.value)
	}
	if strings.Contains(value, "${") {
		return "", false
	}
	if !strings.HasPrefix(value, "/") {
		return "", false
	}
	return filepath.Clean(value), true
}

func appDataPath(dataRoot string) string {
	dataRoot = strings.TrimSpace(dataRoot)
	if dataRoot == "" {
		return ""
	}
	return datalayout.AppDataDir(dataRoot)
}

// ExpandHostPath expands ${APPDATA}/${DATA_ROOT}/${STORAGE} in a mount default
// with the same rules used by the compatibility engine. It is exported so the
// custom application builder can reject templates that reference paths the
// deployment pipeline could not expand before anything is written to disk.
func ExpandHostPath(raw string, host HostInfo) (string, bool) {
	return expandHostPath(raw, host)
}

// NormalizeArch maps Go/OS architecture names to the app.yaml vocabulary.
func NormalizeArch(arch string) string { return normalizeArch(arch) }

func normalizeArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "x64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	case "armv7", "armv7l", "armhf", "arm":
		return "arm"
	default:
		return strings.ToLower(strings.TrimSpace(arch))
	}
}

func normalizeProtocol(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "http", "https", "tcp", "tcp6":
		return "tcp"
	case "udp", "udp6":
		return "udp"
	default:
		return strings.ToLower(strings.TrimSpace(protocol))
	}
}

func portKey(port int, protocol string) string {
	return normalizeProtocol(protocol) + ":" + strconv.Itoa(port)
}

func nextFreePort(start int, protocol string, used map[string]bool) int {
	for candidate := start + 1; candidate <= 65535 && candidate < start+200; candidate++ {
		if !used[portKey(candidate, protocol)] {
			return candidate
		}
	}
	return 0
}

// parseConstraint parses a simple constraint such as ">=1.41" or "1.41".
func parseConstraint(raw string) (string, []int, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil, errors.New("版本约束为空")
	}
	operators := []string{">=", "<=", "==", ">", "<", "="}
	operator := ""
	for _, candidate := range operators {
		if strings.HasPrefix(value, candidate) {
			operator = candidate
			value = strings.TrimSpace(strings.TrimPrefix(value, candidate))
			break
		}
	}
	if operator == "" {
		operator = ">="
	}
	version, err := parseVersion(value)
	if err != nil {
		return "", nil, err
	}
	return operator, version, nil
}

func parseVersion(raw string) ([]int, error) {
	value := strings.TrimSpace(raw)
	value = strings.TrimPrefix(value, "v")
	if value == "" {
		return nil, errors.New("版本为空")
	}
	parts := strings.Split(value, ".")
	version := make([]int, 0, len(parts))
	for _, part := range parts {
		number, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("版本 %q 不是数字", raw)
		}
		version = append(version, number)
	}
	return version, nil
}

func satisfiesVersion(current, constraint string) (bool, error) {
	operator, required, err := parseConstraint(constraint)
	if err != nil {
		return false, err
	}
	parsed, err := parseVersion(current)
	if err != nil {
		return false, err
	}
	comparison := compareVersion(parsed, required)
	switch operator {
	case ">=":
		return comparison >= 0, nil
	case "<=":
		return comparison <= 0, nil
	case ">":
		return comparison > 0, nil
	case "<":
		return comparison < 0, nil
	case "==", "=":
		return comparison == 0, nil
	default:
		return false, fmt.Errorf("未知运算符 %q", operator)
	}
}

func compareVersion(a, b []int) int {
	length := len(a)
	if len(b) > length {
		length = len(b)
	}
	for i := 0; i < length; i++ {
		left, right := 0, 0
		if i < len(a) {
			left = a[i]
		}
		if i < len(b) {
			right = b[i]
		}
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}

func formatBytes(bytes uint64) string {
	const (
		mib = 1024 * 1024
		gib = mib * 1024
		tib = gib * 1024
	)
	switch {
	case bytes >= tib:
		return fmt.Sprintf("%.1f TiB", float64(bytes)/float64(tib))
	case bytes >= gib:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gib))
	case bytes >= mib:
		return fmt.Sprintf("%.0f MiB", float64(bytes)/float64(mib))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
