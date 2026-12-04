package selfupdate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/itecho23/1nas-tools/internal/datalayout"
)

// NativeLaunchOptions configures LaunchNative, the panel-side launcher of the
// native Update_Helper (Requirement 12.4, 12.5).
type NativeLaunchOptions struct {
	// InstallDir is the install prefix; the helper is copied to
	// <InstallDir>/bin/1nas-tools.helper.
	InstallDir string
	// DataDir is passed to the helper through PANEL_DATA_DIR so it resolves
	// the same layout as the panel.
	DataDir string
	// Target is the version to install.
	Target string
	// StatePath is <DataDir>/updates/current.json; empty uses the layout.
	StatePath string
	// Service is the systemd unit name; defaults to 1nas-tools.
	Service string
	// HealthURL is the panel /healthz URL the helper polls.
	HealthURL string
	// Executable is the binary to copy; empty uses os.Executable().
	Executable string
	// ExtraEnv carries additional KEY=VALUE environment pairs (such as
	// HTTP_PROXY, HTTPS_PROXY, NO_PROXY, PANEL_RELEASE_MIRRORS) forwarded to
	// the transient systemd unit via --setenv.
	ExtraEnv []string

	Runner NativeRunner
}

// LaunchNative copies the running panel binary to <InstallDir>/bin/1nas-tools.helper
// and starts it in a transient systemd unit with systemd-run. Arguments are
// passed as an argv array and never through a shell. If a previous transient
// unit is left behind, it runs `systemctl reset-failed` and retries once.
func LaunchNative(ctx context.Context, opts NativeLaunchOptions) error {
	if opts.InstallDir == "" {
		return fmt.Errorf("缺少安装目录")
	}
	if opts.DataDir == "" {
		return fmt.Errorf("缺少数据目录")
	}
	if opts.Service == "" {
		opts.Service = NativeServiceName
	}
	if opts.StatePath == "" {
		opts.StatePath = filepath.Join(datalayout.UpdatesDir(opts.DataDir), CurrentFileName)
	}
	if opts.HealthURL == "" {
		return fmt.Errorf("缺少健康检查地址")
	}
	if strings.TrimSpace(opts.Target) == "" {
		return fmt.Errorf("缺少目标版本")
	}
	if opts.Runner == nil {
		opts.Runner = ExecNativeRunner{}
	}

	source := opts.Executable
	if source == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("定位当前二进制失败：%w", err)
		}
		source = exe
	}

	helperPath := filepath.Join(opts.InstallDir, "bin", NativeHelperName)
	if err := os.MkdirAll(filepath.Dir(helperPath), 0o755); err != nil {
		return fmt.Errorf("创建 bin 目录失败：%w", err)
	}
	if filepath.Clean(source) != filepath.Clean(helperPath) {
		if err := copyFileAtomic(source, helperPath, 0o755); err != nil {
			return fmt.Errorf("复制 Update_Helper 失败：%w", err)
		}
	}

	args := []string{
		"--unit=1nas-tools-update",
		"--collect",
		"--quiet",
		"--property=After=" + opts.Service + ".service",
		"--setenv=PANEL_DATA_DIR=" + opts.DataDir,
	}
	for _, entry := range opts.ExtraEnv {
		if strings.Contains(entry, "=") {
			args = append(args, "--setenv="+entry)
		}
	}
	args = append(args,
		helperPath,
		"self-update",
		"--mode", "native",
		"--target", opts.Target,
		"--state", opts.StatePath,
		"--service", opts.Service,
		"--health", opts.HealthURL,
	)

	_, stderr, err := opts.Runner.Run(ctx, "systemd-run", args...)
	if err == nil {
		return nil
	}
	firstErr := fmt.Errorf("启动 Update_Helper 失败：%w（%s）", err, strings.TrimSpace(string(stderr)))

	// A leftover transient unit makes systemd-run fail; clear it and retry.
	_, _, _ = opts.Runner.Run(ctx, "systemctl", "reset-failed", "1nas-tools-update")
	if _, retryStderr, retryErr := opts.Runner.Run(ctx, "systemd-run", args...); retryErr == nil {
		return nil
	} else {
		_ = os.Remove(helperPath)
		return fmt.Errorf("%w；重试失败：%v（%s）", firstErr, retryErr, strings.TrimSpace(string(retryStderr)))
	}
}

// RemoveHelperCopy deletes the helper copy if path is the helper binary. The
// self-update command calls it when it was started as the helper.
func RemoveHelperCopy(path string) {
	if filepath.Base(path) == NativeHelperName {
		_ = os.Remove(path)
	}
}
