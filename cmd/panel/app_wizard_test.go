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
	// Jellyfin interview flow with all defaults accepted by Enter:
	// Step 1: dir -> Enter
	// Step 2: storage root -> Enter; cache -> Enter; config -> Enter; media -> Enter
	// Step 3: port web -> Enter; custom env [y/N] -> Enter
	// Step 4: final preview -> Enter (confirms warning & deploys)
	input := strings.Repeat("\n", 8)
	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})

	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "jellyfin", "--dir", dir, "--port", "web=18096"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	for _, want := range []string{
		"1NAS-TOOLS",
		"▄█  █▄  █",
		"步骤 1/4 · 目录设置",
		"步骤 2/4 · 挂载目录",
		"步骤 3/4 · 端口与环境",
		"步骤 4/4 · 部署配置总览",
		"[已指定]",
	} {
		if !strings.Contains(errOut.String(), want) {
			t.Fatalf("expected %q in wizard output:\n%s", want, errOut.String())
		}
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

	// Simulate host port 8096 already busy so step 3 auto-shifts to 8097.
	snap := &ports.Snapshot{
		Bindings: []ports.Binding{
			{Port: 8096, Protocol: "tcp", IP: "0.0.0.0", Source: "host", Owner: "nginx"},
		},
	}

	// Step-by-step guided interview:
	// Step 1: dir -> newDir
	// Step 2: storage root -> storageDir; cache -> Enter; config -> customConfig; media -> Enter
	// Step 3: port web -> try busy 8096 -> n (reject force) -> 127.0.0.1:19096 (IP:PORT shorthand)
	//         custom env -> y -> 1 (TZ) -> UTC -> Enter (done env)
	// Step 4: final preview -> Enter (deploy)
	input := strings.Join([]string{
		newDir,
		storageDir,
		"",
		customConfig,
		"",
		"8096",
		"n",
		"127.0.0.1:19096",
		"y",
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
		t.Fatalf("expected auto-shifted port hint in step 3:\n%s", errOut.String())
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

	// Step 1: dir -> Enter (already mpDir)
	// Step 2: storage root -> nasRoot; config -> Enter; downloads -> Enter; media -> Enter
	// Step 3: host_network (no port prompt), custom env [y/N] -> Enter
	// Step 4: final preview -> Enter (deploy)
	input := strings.Join([]string{
		"",
		nasRoot,
		"",
		"",
		"",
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
	// Cloudflared: 1 bind mount (config), 1 port (metrics), 1 required env (TUNNEL_TOKEN)
	// Step 1: dir -> Enter
	// Step 2: config -> Enter
	// Step 3: port metrics -> Enter; required TUNNEL_TOKEN -> cf-secret-token-xyz; custom env [y/N] -> Enter
	// Step 4: final preview -> Enter (deploy)
	input := strings.Join([]string{
		"",
		"",
		"",
		"cf-secret-token-xyz",
		"",
		"",
	}, "\n") + "\n"

	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "up", "cloudflared", "--dir", dir}, &out, &errOut)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d\nstdout:\n%s\nstderr:\n%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "必填环境变量 TUNNEL_TOKEN") {
		t.Fatalf("expected guided required env prompt in step 3:\n%s", errOut.String())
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
	// Dozzle: 0 editable bind mounts (only docker.sock -> step 2 auto-skipped!), 1 port (web)
	// Step 1: dir -> Enter
	// Step 3: port web -> Enter; custom env [y/N] -> Enter
	// Step 4: bare Enter -> explicit danger check -> n -> returns to preview -> y -> deploys
	input := strings.Join([]string{
		"",
		"",
		"",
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
	// Picker: "memos" (unique match)
	// Step 1: dir -> dir
	// Step 2: data -> Enter
	// Step 3: port web -> Enter; custom env [y/N] -> Enter
	// Step 4: press r (export compose.yaml only)
	input := strings.Join([]string{
		"memos",
		dir,
		"",
		"",
		"",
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
	// Jellyfin interactive render (-i): accept all defaults, Enter at Step 4 exports without deploying.
	input := strings.Repeat("\n", 8)
	fake := setupWizardTestSeams(t, input, &ports.Snapshot{})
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
		t.Fatalf("-y must skip wizard, got:\n%s", errOut.String())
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

	t.Setenv("FORCE_COLOR", "1")
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "info", "moviepilot"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app info exit=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "\x1b[1;38;5;39m") || !strings.Contains(out.String(), "╭─ ") {
		t.Fatalf("expected 256-color ANSI palette and rounded card with FORCE_COLOR=1:\n%q", out.String())
	}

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

func TestDeployProgressStaysUltraClean(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var buf bytes.Buffer
	p := newDeployProgress(&buf)

	p.OnStep(1, 3, "写入配置并校验 compose.yaml", false, nil)
	p.OnStep(1, 3, "写入配置并校验 compose.yaml", true, nil)

	p.OnStep(2, 3, "拉取容器镜像", false, nil)
	p.Log("info", "")
	p.Log("info", "Docker Hub 不可达，使用镜像加速拉取")
	p.Log("info", "通过 docker.m.daocloud.io 拉取 whyour/qinglong:2.18.2")
	p.Log("info", "2.18.2: Pulling from whyour/qinglong")
	p.Log("info", "6b37362b3da7: Pulling fs layer")
	p.Log("info", "1feb24b696af: Pulling fs layer")
	p.Log("info", "6b37362b3da7: Pull complete")
	p.Log("info", "1feb24b696af: Already exists")
	p.Log("info", "Digest: sha256:abcdef")
	p.Log("info", "Untagged: docker.m.daocloud.io/whyour/qinglong:2.18.2")
	p.Log("info", "Status: Downloaded newer image for docker.m.daocloud.io/whyour/qinglong:2.18.2")
	p.Log("info", "已通过 docker.m.daocloud.io 拉取 whyour/qinglong:2.18.2")
	p.OnStep(2, 3, "拉取容器镜像", true, nil)

	p.OnStep(3, 3, "启动并等待容器就绪", false, nil)
	p.Log("info", "Network qinglong_default Creating")
	p.Log("info", "Network qinglong_default Created")
	p.Log("info", "Container qinglong Creating")
	p.Log("info", "Container qinglong Started")
	p.Log("info", "Container qinglong Healthy")
	p.OnStep(3, 3, "启动并等待容器就绪", true, nil)

	out := buf.String()
	for _, forbidden := range []string{
		"[info]",
		"6b37362b3da7",
		"Pulling fs layer",
		"Untagged:",
		"Digest: sha256",
		"Network qinglong_default Creating",
		"Container qinglong Starting",
		"Docker Hub 不可达",
	} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("deploy progress should stay concise without %q:\n%s", forbidden, out)
		}
	}
	for _, want := range []string{
		"✓ [1/3] 写入配置并校验 compose.yaml",
		"✓ [2/3] 拉取容器镜像 [加速: docker.m.daocloud.io]",
		"✓ [3/3] 启动并等待容器就绪",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in deploy progress:\n%s", want, out)
		}
	}
}
