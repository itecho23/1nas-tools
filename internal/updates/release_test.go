package updates

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/installmode"
)

func manifestRelease(version string) Release {
	digest := strings.Repeat("a", 64)
	return Release{
		Version:        version,
		PublishedAt:    "2026-12-01T00:00:00Z",
		NotesURL:       "https://github.com/o/r/releases/tag/v" + version,
		Image:          "echo2341/1nas-tools:" + version,
		UpgradeCommand: "docker compose pull && docker compose up -d",
		UpgradeCommands: map[string]string{
			"docker": "docker compose pull && docker compose up -d",
			"native": "curl -fsSL https://example.com/install.sh | sudo sh -s -- update",
		},
		Assets: map[string]Asset{
			"linux_amd64": {Name: "1nas-tools_" + version + "_linux_amd64.tar.gz", URL: "https://github.com/o/r/releases/download/v" + version + "/amd64.tar.gz", SHA256: digest, Size: 1},
			"linux_arm64": {Name: "1nas-tools_" + version + "_linux_arm64.tar.gz", URL: "https://github.com/o/r/releases/download/v" + version + "/arm64.tar.gz", SHA256: digest, Size: 2},
		},
		Checksums: &Checksums{
			URL:          "https://github.com/o/r/releases/download/v" + version + "/SHA256SUMS",
			SignatureURL: "https://github.com/o/r/releases/download/v" + version + "/SHA256SUMS.sig",
		},
	}
}

// legacyRelease is the shape compiled into older panels: unknown JSON fields
// are ignored and the detached signature still verifies (Requirement 15.5).
type legacyRelease struct {
	Version        string `json:"version"`
	PublishedAt    string `json:"publishedAt"`
	NotesURL       string `json:"notesUrl"`
	Image          string `json:"image"`
	UpgradeCommand string `json:"upgradeCommand"`
}

func TestLegacyStructReadsExtendedManifest(t *testing.T) {
	f := newFixture(t)
	manifest := manifestRelease("0.2.0")
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signing.Sign(body, f.key)
	if err != nil {
		t.Fatal(err)
	}
	keyID, err := signing.VerifyDetached(body, sig, f.ring)
	if err != nil || keyID != "test-key" {
		t.Fatalf("VerifyDetached = %q, %v", keyID, err)
	}
	var legacy legacyRelease
	if err := json.Unmarshal(body, &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Version != "0.2.0" || legacy.UpgradeCommand != manifest.UpgradeCommand || legacy.Image != manifest.Image {
		t.Fatalf("legacy release = %+v", legacy)
	}
}

func TestPanelStatusSelectsCommandAndAllowsApply(t *testing.T) {
	f := newFixture(t)
	release := manifestRelease("0.2.1")
	_, url := f.serve(t, signedRelease(t, f.key, release))
	f.sources = []string{url}

	checker, err := NewPanelChecker(PanelOptions{
		Version: "0.2.0",
		Keys:    f.ring,
		Config: func(context.Context) Config {
			return Config{Enabled: true, Interval: time.Hour, Sources: f.sources}
		},
		MinInterval:  time.Nanosecond,
		Mode:         installmode.ModeNative,
		Arch:         "amd64",
		SystemdRun:   func() bool { return true },
		InvocationID: func() string { return "boot-id" },
	})
	if err != nil {
		t.Fatal(err)
	}
	status, err := checker.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Available || status.InstallMode != "native" {
		t.Fatalf("status = %+v", status)
	}
	if status.UpgradeCommand != release.UpgradeCommands["native"] {
		t.Fatalf("upgradeCommand = %q", status.UpgradeCommand)
	}
	if status.Latest.UpgradeCommand != release.UpgradeCommand {
		t.Fatalf("latest.upgradeCommand must stay unchanged: %q", status.Latest.UpgradeCommand)
	}
	if !status.CanApply || status.ApplyBlockedReason != "" {
		t.Fatalf("canApply = %v, reason = %q", status.CanApply, status.ApplyBlockedReason)
	}
	if status.MajorChange {
		t.Fatal("0.2.0 → 0.2.1 is not a major change")
	}

	// Without the architecture asset the native button is blocked.
	delete(release.Assets, "linux_amd64")
	_, url = f.serve(t, signedRelease(t, f.key, release))
	f.sources = []string{url}
	checker, err = NewPanelChecker(PanelOptions{
		Version: "0.2.0", Keys: f.ring,
		Config:       func(context.Context) Config { return Config{Enabled: true, Interval: time.Hour, Sources: f.sources} },
		MinInterval:  time.Nanosecond,
		Mode:         installmode.ModeNative,
		Arch:         "amd64",
		SystemdRun:   func() bool { return true },
		InvocationID: func() string { return "boot-id" },
	})
	if err != nil {
		t.Fatal(err)
	}
	status, err = checker.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.CanApply || status.ApplyBlockedReason != "发布信息缺少 linux_amd64 安装包" {
		t.Fatalf("canApply = %v, reason = %q", status.CanApply, status.ApplyBlockedReason)
	}
}

func TestPanelCheckSanitizesImageAndChecksums(t *testing.T) {
	f := newFixture(t)
	release := manifestRelease("0.2.0")
	release.Image = "Echo2341/1NAS:latest"
	release.Checksums = &Checksums{URL: "http://example.com/SHA256SUMS", SignatureURL: "https://example.com/SHA256SUMS.sig"}
	_, url := f.serve(t, signedRelease(t, f.key, release))
	f.sources = []string{url}

	status, err := newChecker(t, f, "0.1.0").Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status.Latest.Image != "" || status.Latest.Checksums != nil {
		t.Fatalf("untrusted fields kept: %+v", status.Latest)
	}
}

func TestDecideApplyTable(t *testing.T) {
	asset := &Asset{URL: "https://example.com/a.tar.gz", SHA256: strings.Repeat("a", 64)}
	okSelf := installmode.SelfInspect{OK: true}
	badSelf := installmode.SelfInspect{OK: false, Reason: "Docker socket 不可用"}
	cases := []struct {
		name   string
		in     applyInput
		want   bool
		reason string
	}{
		{"up to date", applyInput{Available: false}, false, "已是最新版本"},
		{"development", applyInput{Available: true, Development: true}, false, "开发构建不支持立即更新"},
		{"native missing asset", applyInput{Available: true, Mode: installmode.ModeNative, Arch: "arm64"}, false, "发布信息缺少 linux_arm64 安装包"},
		{"native no systemd-run", applyInput{Available: true, Mode: installmode.ModeNative, Arch: "amd64", Asset: asset, InvocationID: "id"}, false, "面板不是由 systemd 托管，请使用手动更新命令"},
		{"native no invocation id", applyInput{Available: true, Mode: installmode.ModeNative, Arch: "amd64", Asset: asset, SystemdRun: true}, false, "面板不是由 systemd 托管，请使用手动更新命令"},
		{"docker inspect failed", applyInput{Available: true, Mode: installmode.ModeDocker, Self: badSelf, Image: "echo2341/1nas-tools:1"}, false, "Docker socket 不可用"},
		{"docker inspect failed without reason", applyInput{Available: true, Mode: installmode.ModeDocker, Image: "echo2341/1nas-tools:1"}, false, "无法识别面板容器"},
		{"docker missing image", applyInput{Available: true, Mode: installmode.ModeDocker, Self: okSelf}, false, "发布信息缺少镜像地址"},
		{"update in progress", applyInput{Available: true, Mode: installmode.ModeDocker, Self: okSelf, Image: "echo2341/1nas-tools:1", InProgress: true}, false, "更新正在进行"},
		{"native ready", applyInput{Available: true, Mode: installmode.ModeNative, Arch: "amd64", Asset: asset, SystemdRun: true, InvocationID: "id"}, true, ""},
		{"docker ready", applyInput{Available: true, Mode: installmode.ModeDocker, Self: okSelf, Image: "echo2341/1nas-tools:1"}, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := decideApply(tc.in)
			if got != tc.want || reason != tc.reason {
				t.Fatalf("decideApply = %v, %q; want %v, %q", got, reason, tc.want, tc.reason)
			}
		})
	}
}

func TestMajorChange(t *testing.T) {
	cases := []struct {
		current, target string
		want            bool
	}{
		{"0.9.0", "1.0.0", true},
		{"1.2.3", "1.9.0", false},
		{"0.2.0", "0.2.1", false},
		{"0.1.0", "0.2.0", true},
		{"dev", "1.0.0", false},
	}
	for _, tc := range cases {
		if got := majorChange(tc.current, tc.target); got != tc.want {
			t.Errorf("majorChange(%q, %q) = %v, want %v", tc.current, tc.target, got, tc.want)
		}
	}
}
