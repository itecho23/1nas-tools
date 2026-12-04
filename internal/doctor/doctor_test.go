package doctor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRunReportsFourChecks(t *testing.T) {
	root := t.TempDir()
	dataDir := t.TempDir()
	report := Run(context.Background(), Options{
		HostRoot:      root,
		DataDir:       dataDir,
		DockerHost:    "unix://" + filepath.Join(t.TempDir(), "missing.sock"),
		MinFreeBytes:  1,
		WarnFreeBytes: 2,
	})
	if len(report.Checks) != 4 {
		t.Fatalf("checks = %d, want 4", len(report.Checks))
	}
	byID := map[string]Check{}
	for _, check := range report.Checks {
		byID[check.ID] = check
	}
	if byID["docker.online"].Status != StatusFail {
		t.Fatalf("docker check = %+v", byID["docker.online"])
	}
	if byID["host.readable"].Status != StatusPass {
		t.Fatalf("host check = %+v", byID["host.readable"])
	}
	if byID["data.writable"].Status != StatusPass {
		t.Fatalf("data check = %+v", byID["data.writable"])
	}
	if byID["disk.free"].Status == "" {
		t.Fatalf("disk check missing")
	}
	if report.Summary.Failed == 0 || report.Status != StatusFail {
		t.Fatalf("summary = %+v", report.Summary)
	}
}

func TestRunFailsWhenDataDirNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: permission test is not meaningful")
	}
	parent := t.TempDir()
	blocked := filepath.Join(parent, "blocked")
	if err := os.Mkdir(blocked, 0o500); err != nil {
		t.Fatal(err)
	}
	report := Run(context.Background(), Options{
		HostRoot:      t.TempDir(),
		DataDir:       filepath.Join(blocked, "nested"),
		DockerHost:    "unix:///nonexistent.sock",
		MinFreeBytes:  1,
		WarnFreeBytes: 2,
	})
	for _, check := range report.Checks {
		if check.ID == "data.writable" && check.Status != StatusFail {
			t.Fatalf("data check = %+v", check)
		}
	}
}
