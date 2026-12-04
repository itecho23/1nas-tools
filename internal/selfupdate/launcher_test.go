package selfupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type launchCall struct {
	name string
	args []string
}

type fakeLaunchRunner struct {
	failSystemdRun int
	calls          []launchCall
}

func (r *fakeLaunchRunner) Run(_ context.Context, name string, args ...string) ([]byte, []byte, error) {
	r.calls = append(r.calls, launchCall{name: name, args: append([]string{}, args...)})
	if name == "systemd-run" && r.failSystemdRun > 0 {
		r.failSystemdRun--
		return nil, []byte("unit already exists"), errors.New("exit status 1")
	}
	return nil, nil, nil
}

func TestLaunchNativeCopiesHelperAndUsesArgv(t *testing.T) {
	installDir := t.TempDir()
	dataDir := t.TempDir()
	executable := filepath.Join(t.TempDir(), "1nas-tools")
	if err := os.WriteFile(executable, []byte("panel-binary"), 0o755); err != nil {
		t.Fatalf("write executable: %v", err)
	}

	runner := &fakeLaunchRunner{}
	opts := NativeLaunchOptions{
		InstallDir: installDir,
		DataDir:    dataDir,
		Target:     "0.2.0",
		HealthURL:  "http://127.0.0.1:9080/healthz",
		Executable: executable,
		Runner:     runner,
	}
	if err := LaunchNative(context.Background(), opts); err != nil {
		t.Fatalf("LaunchNative: %v", err)
	}

	helperPath := filepath.Join(installDir, "bin", NativeHelperName)
	content, err := os.ReadFile(helperPath)
	if err != nil || string(content) != "panel-binary" {
		t.Fatalf("helper = %q, err %v", content, err)
	}
	info, err := os.Stat(helperPath)
	if err != nil {
		t.Fatalf("stat helper: %v", err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("helper is not executable: %v", info.Mode())
	}

	if len(runner.calls) != 1 || runner.calls[0].name != "systemd-run" {
		t.Fatalf("calls = %+v", runner.calls)
	}
	want := []string{
		"--unit=1nas-tools-update",
		"--collect",
		"--quiet",
		"--property=After=1nas-tools.service",
		"--setenv=PANEL_DATA_DIR=" + dataDir,
		helperPath,
		"self-update",
		"--mode", "native",
		"--target", "0.2.0",
		"--state", filepath.Join(dataDir, "updates", CurrentFileName),
		"--service", "1nas-tools",
		"--health", "http://127.0.0.1:9080/healthz",
	}
	if !reflect.DeepEqual(runner.calls[0].args, want) {
		t.Fatalf("systemd-run args =\n%v\nwant\n%v", runner.calls[0].args, want)
	}
}

func TestLaunchNativeRetriesAfterResetFailed(t *testing.T) {
	installDir := t.TempDir()
	dataDir := t.TempDir()
	executable := filepath.Join(t.TempDir(), "1nas-tools")
	if err := os.WriteFile(executable, []byte("panel-binary"), 0o755); err != nil {
		t.Fatalf("write executable: %v", err)
	}

	runner := &fakeLaunchRunner{failSystemdRun: 1}
	if err := LaunchNative(context.Background(), NativeLaunchOptions{
		InstallDir: installDir,
		DataDir:    dataDir,
		Target:     "0.2.0",
		HealthURL:  "http://127.0.0.1:9080/healthz",
		Executable: executable,
		Runner:     runner,
	}); err != nil {
		t.Fatalf("LaunchNative: %v", err)
	}

	if len(runner.calls) != 3 {
		t.Fatalf("calls = %+v", runner.calls)
	}
	if runner.calls[1].name != "systemctl" || !reflect.DeepEqual(runner.calls[1].args, []string{"reset-failed", "1nas-tools-update"}) {
		t.Fatalf("reset call = %+v", runner.calls[1])
	}
	if runner.calls[2].name != "systemd-run" {
		t.Fatalf("retry call = %+v", runner.calls[2])
	}
}

func TestLaunchNativeRemovesHelperWhenRetryFails(t *testing.T) {
	installDir := t.TempDir()
	dataDir := t.TempDir()
	executable := filepath.Join(t.TempDir(), "1nas-tools")
	if err := os.WriteFile(executable, []byte("panel-binary"), 0o755); err != nil {
		t.Fatalf("write executable: %v", err)
	}

	runner := &fakeLaunchRunner{failSystemdRun: 2}
	err := LaunchNative(context.Background(), NativeLaunchOptions{
		InstallDir: installDir,
		DataDir:    dataDir,
		Target:     "0.2.0",
		HealthURL:  "http://127.0.0.1:9080/healthz",
		Executable: executable,
		Runner:     runner,
	})
	if err == nil {
		t.Fatal("LaunchNative succeeded, want error")
	}
	if _, statErr := os.Stat(filepath.Join(installDir, "bin", NativeHelperName)); !os.IsNotExist(statErr) {
		t.Fatalf("helper still exists: %v", statErr)
	}
}
