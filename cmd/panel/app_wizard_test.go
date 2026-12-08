package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/ports"
)

func setupWizardTestSeams(t *testing.T, input string, snapshot *ports.Snapshot) *cliFakeExecutor {
	t.Helper()
	fake := &cliFakeExecutor{}
	origFactory := newStandaloneExecutor
	newStandaloneExecutor = func(_ bool, _ []string, _ io.Writer) (compose.Executor, error) {
		return fake, nil
	}
	origOpen := appOpenInteractiveInput
	appOpenInteractiveInput = func(_ bool) (io.Reader, func(), bool) {
		return strings.NewReader(input), func() {}, true
	}
	origSnap := appWizardPortSnapshot
	appWizardPortSnapshot = snapshot
	t.Cleanup(func() {
		newStandaloneExecutor = origFactory
		appOpenInteractiveInput = origOpen
		appWizardPortSnapshot = origSnap
	})
	return fake
}

func TestAppWizardOverviewUsesPassedFlagsAndAutoPreconfig(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-jellyfin")
	// Bare Enter accepts pre-filled flags + warning prompt and deploys.
	fake := setupWizardTestSeams(t, "\n", &ports.Snapshot{})

	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "jellyfin", "--dir", dir, "--port", "web=18096"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "部署配置总览") {
		t.Fatalf("expected overview menu in stderr:\n%s", errOut.String())
	}
	if !strings.Contains(errOut.String(), "[已指定]") {
		t.Fatalf("expected passed flags marked as specified:\n%s", errOut.String())
	}
	if !strings.Contains(errOut.String(), "1NAS-TOOLS") || !strings.Contains(errOut.String(), "▄█  █▄  █") {
		t.Fatalf("expected 1NAS-TOOLS logo banner in wizard output:\n%s", errOut.String())
	}
	if len(fake.upped) != 1 || fake.upped[0].Dir != dir {
		t.Fatalf("expected 1 deploy to %s, got %+v", dir, fake.upped)
	}
	composeBytes, err := os.ReadFile(filepath.Join(dir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose.yaml: %v", err)
	}
	if !strings.Contains(string(composeBytes), "18096:8096") {
		t.Fatalf("expected port 18096 in compose.yaml:\n%s", string(composeBytes))
	}
}

func TestAppWizardEditDirPortMountsAndEnv(t *testing.T) {
	base := t.TempDir()
	newDir := filepath.Join(base, "srv-jf")
	storageDir := filepath.Join(base, "nas-storage")
	customConfig := filepath.Join(base, "jf-cfg")

	// Simulate host port 8096 already busy so overview auto-shifts to 8097.
	snap := &ports.Snapshot{
		Bindings: []ports.Binding{
			{Port: 8096, Protocol: "tcp", IP: "0.0.0.0", Source: "host", Owner: "nginx"},
		},
	}

	// Scripted menu interactions:
	// 1 -> change dir to newDir
	// 3 -> try busy port 8096 -> n (reject force) -> 19096 (single-port shortcut) -> b -> 127.0.0.1 -> Enter (back)
	// 4 -> 0 (STORAGE root) -> storageDir -> 2 (config mount, sorted: cache=1, config=2, media=3) -> customConfig -> Enter (back)
	// 5 -> 1 (TZ) -> UTC -> Enter (back)
	// Enter -> confirm & deploy
	input := strings.Join([]string{
		"1",
		newDir,
		"3",
		"8096",
		"n",
		"19096",
		"b",
		"127.0.0.1",
		"",
		"4",
		"0",
		storageDir,
		"2",
		customConfig,
		"",
		"5",
		"1",
		"UTC",
		"",
		"",
	}, "\n") + "\n"

	fake := setupWizardTestSeams(t, input, snap)
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "jellyfin"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "默认 8096 已占用，已自动顺延") {
		t.Fatalf("expected auto-shifted port hint in overview:\n%s", errOut.String())
	}
	if !strings.Contains(errOut.String(), "已被占用") {
		t.Fatalf("expected busy port warning when re-entering 8096:\n%s", errOut.String())
	}
	if len(fake.upped) != 1 || fake.upped[0].Dir != newDir {
		t.Fatalf("expected deploy to %s, got %+v", newDir, fake.upped)
	}
	composeBytes, err := os.ReadFile(filepath.Join(newDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose.yaml: %v", err)
	}
	text := string(composeBytes)
	if !strings.Contains(text, "127.0.0.1:19096:8096") {
		t.Fatalf("expected bind+port override in compose.yaml:\n%s", text)
	}
	if !strings.Contains(text, filepath.Join(storageDir, "media")+":/media:ro") {
		t.Fatalf("expected STORAGE-linked media mount in compose.yaml:\n%s", text)
	}
	if !strings.Contains(text, customConfig+":/config:rw") {
		t.Fatalf("expected custom config mount in compose.yaml:\n%s", text)
	}
	if !strings.Contains(text, "TZ=UTC") {
		t.Fatalf("expected TZ=UTC in compose.yaml:\n%s", text)
	}
}

func TestAppWizardMoviePilotHostNetworkAndStorageLinkage(t *testing.T) {
	base := t.TempDir()
	mpDir := filepath.Join(base, "moviepilot")
	nasRoot := filepath.Join(base, "nas")

	// Edit [4] -> [0] STORAGE root -> nasRoot -> back -> Enter to deploy.
	input := strings.Join([]string{
		"4",
		"0",
		nasRoot,
		"",
		"",
	}, "\n") + "\n"

	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "moviepilot", "--dir", mpDir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "host 网络模式") {
		t.Fatalf("expected host_network summary:\n%s", errOut.String())
	}
	if len(fake.upped) != 1 {
		t.Fatalf("expected moviepilot deployed once, got %d", len(fake.upped))
	}
	composeBytes, err := os.ReadFile(filepath.Join(mpDir, "compose.yaml"))
	if err != nil {
		t.Fatalf("read compose.yaml: %v", err)
	}
	text := string(composeBytes)
	if !strings.Contains(text, filepath.Join(nasRoot, "media")+":/media:rw") ||
		!strings.Contains(text, filepath.Join(nasRoot, "downloads")+":/downloads:rw") {
		t.Fatalf("expected both media and downloads linked to %s:\n%s", nasRoot, text)
	}
}

func TestAppWizardRequiredEnvGuidedCompletion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cf")
	// Press Enter while TUNNEL_TOKEN is missing -> wizard prompts for token ->
	// type token -> returns to overview -> press Enter to deploy.
	input := strings.Join([]string{
		"",
		"cf-secret-token-xyz",
		"",
	}, "\n") + "\n"

	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "cloudflared", "--dir", dir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "缺少必填项: TUNNEL_TOKEN") {
		t.Fatalf("expected missing required env warning:\n%s", errOut.String())
	}
	if len(fake.upped) != 1 {
		t.Fatalf("expected 1 deploy, got %d", len(fake.upped))
	}
	envBytes, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatalf("read .env: %v", err)
	}
	if !strings.Contains(string(envBytes), "TUNNEL_TOKEN=cf-secret-token-xyz") {
		t.Fatalf("expected TUNNEL_TOKEN in .env:\n%s", string(envBytes))
	}
}

func TestAppWizardDangerRiskRequiresExplicitConfirmation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "doz")
	// Bare Enter triggers explicit y/N check for danger risk -> answer n -> returns to menu -> answer y -> deploys.
	input := strings.Join([]string{
		"",
		"n",
		"y",
	}, "\n") + "\n"

	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "dozzle", "--dir", dir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "高危权限风险") {
		t.Fatalf("expected explicit danger risk confirmation prompt:\n%s", errOut.String())
	}
	if len(fake.upped) != 1 {
		t.Fatalf("expected 1 deploy after explicit y, got %d", len(fake.upped))
	}
}

func TestAppWizardPickerAndExportOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "exported-memos")
	// No app ID given -> search "memos" -> unique match -> edit [1] dir -> press r (render only).
	input := strings.Join([]string{
		"memos",
		"1",
		dir,
		"r",
	}, "\n") + "\n"

	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if len(fake.upped) != 0 {
		t.Fatalf("render-only action should not start containers, got %d", len(fake.upped))
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Fatalf("expected compose.yaml exported to %s: %v", dir, err)
	}
}

func TestAppWizardRenderInteractiveMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "render-jf")
	// Interactive render (-i): press Enter to export compose.yaml without deploying.
	fake := setupWizardTestSeams(t, "\n", &ports.Snapshot{})
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "render", "jellyfin", "-i", "--dir", dir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "导出配置总览") {
		t.Fatalf("expected render overview title:\n%s", errOut.String())
	}
	if len(fake.upped) != 0 {
		t.Fatalf("render -i Enter should not deploy")
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Fatalf("expected compose.yaml written: %v", err)
	}
}

func TestAppWizardYesFlagSkipsMenuAndPrintsLocalReuseHint(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "auto-mp")
	// Even with interactive TTY available, -y bypasses wizard and deploys immediately.
	fake := setupWizardTestSeams(t, "", &ports.Snapshot{})
	t.Setenv("NAS_TOOLS_APP_SH", "1")
	t.Setenv("NAS_TOOLS_BIN_PATH", "/root/.cache/1nas-tools/bin/latest/1nas-tools")
	t.Setenv("NAS_TOOLS_BIN_CACHED", "1")

	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "moviepilot", "--dir", dir, "--no-port-check", "-y"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if strings.Contains(errOut.String(), "部署配置总览") {
		t.Fatalf("-y must skip overview menu, got:\n%s", errOut.String())
	}
	if len(fake.upped) != 1 {
		t.Fatalf("expected 1 deploy, got %d", len(fake.upped))
	}
	if !strings.Contains(out.String(), "/root/.cache/1nas-tools/bin/latest/1nas-tools app up moviepilot") {
		t.Fatalf("expected local cached binary reuse hint in stdout:\n%s", out.String())
	}
	if !strings.Contains(errOut.String(), "▄█  █▄  █") {
		t.Fatalf("expected 1NAS-TOOLS logo banner on non-interactive deploy:\n%s", errOut.String())
	}
}

func TestAppCLIBrandBannerAndColorControls(t *testing.T) {
	// 1) Plain buffer (non-TTY) should render logo without ANSI escapes.
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "")
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "help"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app help exit=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "▄█  █▄  █") || !strings.Contains(out.String(), "1NAS-TOOLS") {
		t.Fatalf("expected 1NAS-TOOLS ASCII logo in app help:\n%s", out.String())
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("non-TTY output must not contain ANSI escapes by default:\n%q", out.String())
	}

	// 2) FORCE_COLOR=1 enables ANSI styling even on a buffer.
	t.Setenv("FORCE_COLOR", "1")
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "info", "moviepilot"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app info exit=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "\x1b[1;36m") || !strings.Contains(out.String(), "╭─ ") {
		t.Fatalf("expected ANSI colors and rounded card with FORCE_COLOR=1:\n%q", out.String())
	}

	// 3) NO_COLOR overrides FORCE_COLOR cleanly.
	t.Setenv("NO_COLOR", "1")
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "info", "moviepilot"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app info NO_COLOR exit=%d err=%s", code, errOut.String())
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("NO_COLOR=1 must strip all ANSI escapes:\n%q", out.String())
	}
}

func TestDeployProgressCollapsesLayerSpamAndFormatsSteps(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var buf bytes.Buffer
	p := newDeployProgress(&buf)

	p.OnStep(1, 3, "写入配置并校验 compose.yaml", false, nil)
	p.OnStep(1, 3, "写入配置并校验 compose.yaml", true, nil)

	p.OnStep(2, 3, "拉取容器镜像", false, nil)
	p.Log("info", "")
	p.Log("info", "1.50.1: Pulling from itskovacs/trip")
	p.Log("info", "6b37362b3da7: Pulling fs layer")
	p.Log("info", "1feb24b696af: Pulling fs layer")
	p.Log("info", "6b37362b3da7: Downloading [===> ]")
	p.Log("info", "6b37362b3da7: Pull complete")
	p.Log("info", "1feb24b696af: Already exists")
	p.Log("info", "Digest: sha256:abcdef")
	p.Log("info", "Untagged: mirror/trip:1.50.1")
	p.Log("info", "Status: Downloaded newer image for ghcr.io/itskovacs/trip:1.50.1")
	p.OnStep(2, 3, "拉取容器镜像", true, nil)

	p.OnStep(3, 3, "启动并等待容器就绪", false, nil)
	p.OnStep(3, 3, "启动并等待容器就绪", true, nil)

	out := buf.String()
	for _, forbidden := range []string{"[info]", "6b37362b3da7", "Pulling fs layer", "Untagged:", "Digest: sha256"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("output should not contain raw spam %q:\n%s", forbidden, out)
		}
	}
	for _, want := range []string{
		"[1/3] 写入配置并校验 compose.yaml",
		"[2/3] 拉取容器镜像",
		"镜像层就绪 (2/2 层)",
		"已下载镜像 ghcr.io/itskovacs/trip:1.50.1",
		"[3/3] 启动并等待容器就绪",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in deploy progress:\n%s", want, out)
		}
	}
}
