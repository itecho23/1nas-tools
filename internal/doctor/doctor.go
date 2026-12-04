// Package doctor implements environment checks with evidence and remediation
// hints for the panel.
package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/itecho23/1nas-tools/internal/host"
)

const (
	// StatusPass indicates a healthy check.
	StatusPass = "pass"
	// StatusWarn indicates a non-blocking problem.
	StatusWarn = "warn"
	// StatusFail indicates a blocking problem.
	StatusFail = "fail"
)

// Check is one environment check result.
type Check struct {
	ID          string         `json:"id"`
	Category    string         `json:"category"`
	Title       string         `json:"title"`
	Status      string         `json:"status"`
	Message     string         `json:"message"`
	Evidence    map[string]any `json:"evidence,omitempty"`
	Remediation string         `json:"remediation,omitempty"`
	DurationMs  int64          `json:"durationMs"`
}

// Summary aggregates check results.
type Summary struct {
	Status   string `json:"status"`
	Passed   int    `json:"passed"`
	Warnings int    `json:"warnings"`
	Failed   int    `json:"failed"`
}

// Report is the response of GET /api/v1/doctor/checks.
type Report struct {
	Status     string    `json:"status"`
	CheckedAt  time.Time `json:"checkedAt"`
	DurationMs int64     `json:"durationMs"`
	Summary    Summary   `json:"summary"`
	Checks     []Check   `json:"checks"`
}

// Options configures a doctor run.
type Options struct {
	HostRoot      string
	DataDir       string
	DockerHost    string
	MinFreeBytes  uint64
	WarnFreeBytes uint64
}

// Run executes the four core checks. It never panics when Docker or /host are
// unavailable; those become failed or warning checks.
func Run(ctx context.Context, opts Options) Report {
	started := time.Now()
	checks := []Check{
		checkDocker(ctx, opts),
		checkHostRoot(opts),
		checkDataDirWritable(opts),
		checkDiskFree(opts),
	}
	report := Report{
		CheckedAt: time.Now().UTC(),
		Checks:    checks,
	}
	for _, check := range checks {
		switch check.Status {
		case StatusPass:
			report.Summary.Passed++
		case StatusWarn:
			report.Summary.Warnings++
		default:
			report.Summary.Failed++
		}
	}
	switch {
	case report.Summary.Failed > 0:
		report.Status = StatusFail
		report.Summary.Status = StatusFail
	case report.Summary.Warnings > 0:
		report.Status = StatusWarn
		report.Summary.Status = StatusWarn
	default:
		report.Status = StatusPass
		report.Summary.Status = StatusPass
	}
	report.DurationMs = time.Since(started).Milliseconds()
	return report
}

func checkDocker(ctx context.Context, opts Options) Check {
	started := time.Now()
	status, err := host.ProbeDocker(ctx, opts.DockerHost)
	check := Check{
		ID:       "docker.online",
		Category: "docker",
		Title:    "Docker 守护进程在线",
		Evidence: map[string]any{"dockerHost": opts.DockerHost},
	}
	if err != nil {
		check.Status = StatusFail
		check.Message = "无法连接 Docker：" + err.Error()
		check.Remediation = "确认 Docker 服务已启动，且管理器容器挂载了 /var/run/docker.sock 或配置了正确的 PANEL_DOCKER_HOST"
		check.Evidence["error"] = err.Error()
	} else {
		check.Status = StatusPass
		check.Message = "Docker API 可用"
		check.Evidence["version"] = status.Version
		check.Evidence["apiVersion"] = status.APIVersion
		check.Evidence["storageDriver"] = status.StorageDriver
	}
	check.DurationMs = time.Since(started).Milliseconds()
	return check
}

func checkHostRoot(opts Options) Check {
	started := time.Now()
	check := Check{
		ID:       "host.readable",
		Category: "host",
		Title:    "/host 宿主挂载可读",
		Evidence: map[string]any{"hostRoot": opts.HostRoot},
	}
	defer func() { check.DurationMs = time.Since(started).Milliseconds() }()
	if opts.HostRoot == "" {
		check.Status = StatusFail
		check.Message = "未配置 PANEL_HOST_ROOT"
		check.Remediation = "以只读方式挂载宿主根目录：-v /:/host:ro，并设置 PANEL_HOST_ROOT=/host"
		return check
	}
	info, err := os.Stat(opts.HostRoot)
	if err != nil {
		check.Status = StatusFail
		check.Message = "无法访问 /host：" + err.Error()
		check.Remediation = "检查容器挂载：-v /:/host:ro，或确认 PANEL_HOST_ROOT 指向正确路径"
		check.Evidence["error"] = err.Error()
		return check
	}
	if !info.IsDir() {
		check.Status = StatusFail
		check.Message = "/host 不是目录"
		return check
	}
	entries, err := os.ReadDir(opts.HostRoot)
	if err != nil {
		check.Status = StatusFail
		check.Message = "无法读取 /host 目录：" + err.Error()
		check.Remediation = "确认挂载为只读且容器用户有读取权限"
		return check
	}
	check.Status = StatusPass
	check.Message = "宿主根目录可读"
	check.Evidence["entries"] = len(entries)
	if _, err := os.Stat(filepath.Join(opts.HostRoot, "etc/os-release")); err == nil {
		check.Evidence["osRelease"] = true
	}
	return check
}

func checkDataDirWritable(opts Options) Check {
	started := time.Now()
	check := Check{
		ID:       "data.writable",
		Category: "storage",
		Title:    "数据目录可写",
		Evidence: map[string]any{"dataDir": opts.DataDir},
	}
	defer func() { check.DurationMs = time.Since(started).Milliseconds() }()
	if opts.DataDir == "" {
		check.Status = StatusFail
		check.Message = "未配置数据目录"
		return check
	}
	if err := os.MkdirAll(opts.DataDir, 0o750); err != nil {
		check.Status = StatusFail
		check.Message = "无法创建数据目录：" + err.Error()
		check.Remediation = "确认 PANEL_DATA_DIR 所在磁盘已挂载且可写"
		return check
	}
	file, err := os.CreateTemp(opts.DataDir, ".doctor-write-*")
	if err != nil {
		check.Status = StatusFail
		check.Message = "数据目录不可写：" + err.Error()
		check.Remediation = "检查数据卷挂载与权限，必要时调整 PANEL_DATA_DIR"
		check.Evidence["error"] = err.Error()
		return check
	}
	name := file.Name()
	if _, err := file.WriteString("ok"); err != nil {
		file.Close()
		os.Remove(name)
		check.Status = StatusFail
		check.Message = "写入测试文件失败：" + err.Error()
		return check
	}
	file.Close()
	os.Remove(name)
	check.Status = StatusPass
	check.Message = "数据目录可写"
	return check
}

func checkDiskFree(opts Options) Check {
	started := time.Now()
	check := Check{
		ID:       "disk.free",
		Category: "storage",
		Title:    "数据盘剩余空间",
		Evidence: map[string]any{"dataDir": opts.DataDir, "minFreeBytes": opts.MinFreeBytes, "warnFreeBytes": opts.WarnFreeBytes},
	}
	defer func() { check.DurationMs = time.Since(started).Milliseconds() }()
	usage, err := host.DiskUsage(opts.DataDir)
	if err != nil {
		check.Status = StatusFail
		check.Message = "无法读取磁盘信息：" + err.Error()
		return check
	}
	check.Evidence["totalBytes"] = usage.TotalBytes
	check.Evidence["freeBytes"] = usage.FreeBytes
	check.Evidence["usedPercent"] = usage.UsedPercent
	if opts.MinFreeBytes > 0 && usage.FreeBytes < opts.MinFreeBytes {
		check.Status = StatusFail
		check.Message = fmt.Sprintf("剩余空间不足：%s，低于最低要求 %s", formatBytes(usage.FreeBytes), formatBytes(opts.MinFreeBytes))
		check.Remediation = "清理无用镜像/备份，或把 PANEL_DATA_DIR 迁移到更大的磁盘"
		return check
	}
	if opts.WarnFreeBytes > 0 && usage.FreeBytes < opts.WarnFreeBytes {
		check.Status = StatusWarn
		check.Message = fmt.Sprintf("剩余空间偏低：%s", formatBytes(usage.FreeBytes))
		check.Remediation = "建议清理旧镜像或备份，预留至少 " + formatBytes(opts.WarnFreeBytes)
		return check
	}
	check.Status = StatusPass
	check.Message = "磁盘剩余空间正常：" + formatBytes(usage.FreeBytes)
	return check
}

func formatBytes(bytes uint64) string {
	const (
		kib = 1024
		mib = kib * 1024
		gib = mib * 1024
		tib = gib * 1024
	)
	switch {
	case bytes >= tib:
		return fmt.Sprintf("%.1f TiB", float64(bytes)/float64(tib))
	case bytes >= gib:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gib))
	case bytes >= mib:
		return fmt.Sprintf("%.1f MiB", float64(bytes)/float64(mib))
	case bytes >= kib:
		return fmt.Sprintf("%.1f KiB", float64(bytes)/float64(kib))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
