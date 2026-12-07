package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
	"github.com/itecho23/1nas-tools/internal/standalone"
)

type wizardAction int

const (
	wizardActionCancel wizardAction = iota
	wizardActionDeploy
	wizardActionRender
)

type wizardOutcome struct {
	Action wizardAction
	Opts   standalone.Options
	Result *standalone.Result
}

var (
	wizardContainerNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	wizardEnvNamePattern       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	wizardSecretPattern        = regexp.MustCompile(`^[A-Za-z0-9._~!@#%^&*+=:?/-]{8,256}$`)
)

// appOpenInteractiveInput resolves the interactive input reader for wizard and
// confirmation prompts. Tests override this seam to drive interactive sessions
// deterministically without touching /dev/tty.
var appOpenInteractiveInput = defaultOpenInteractiveInput

// appWizardPortSnapshot allows tests to inject a deterministic host port
// snapshot for interactive wizard port probing.
var appWizardPortSnapshot *ports.Snapshot

func defaultOpenInteractiveInput(forceTTY bool) (io.Reader, func(), bool) {
	noop := func() {}
	if appStdin != os.Stdin {
		return appStdin, noop, isInteractiveStdin(appStdin)
	}
	if isInteractiveStdin(os.Stdin) {
		return os.Stdin, noop, true
	}
	if forceTTY {
		f, err := os.Open("/dev/tty")
		if err == nil {
			return f, func() { _ = f.Close() }, true
		}
	}
	return nil, noop, false
}

// promptAppSelection interactively guides the user to pick an app ID when none
// was supplied on the command line.
func promptAppSelection(cat *catalog.Catalog, reader *bufio.Reader, out io.Writer) (string, bool) {
	t := newCLITheme(out)
	printBrandBanner(out, "无面板独立 Docker 应用部署器")
	t.subSectionHeader(out, "选择要部署的应用")
	fmt.Fprintf(out, "  %s\n", t.dim("输入应用 ID 或关键词搜索（如 moviepilot、jellyfin、相册），输入 c 查看分类，q 取消"))
	var lastList []catalog.App
	for {
		fmt.Fprintf(out, "\n%s%s", t.promptMark(), t.bold("应用 ID / 关键词（或编号）: "))
		line, ok := readPromptLine(reader)
		if !ok {
			fmt.Fprintln(out, "\n"+t.dim("已取消。"))
			return "", false
		}
		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}
		lower := strings.ToLower(input)
		if lower == "q" || lower == "quit" || lower == "exit" {
			fmt.Fprintln(out, t.dim("已取消。"))
			return "", false
		}
		if len(lastList) > 0 {
			if idx, err := strconv.Atoi(input); err == nil && idx >= 1 && idx <= len(lastList) {
				return lastList[idx-1].ID, true
			}
		}
		if lower == "c" || lower == "categories" {
			summaries := standalone.SummarizeCategories(cat, "")
			t.subSectionHeader(out, "可用应用分类")
			for _, s := range summaries {
				fmt.Fprintf(out, "  %s %s %s %s\n",
					t.dim("•"),
					t.boldCyan(padRightDisplay(s.ID, 14)),
					padRightDisplay(s.Name, 10),
					t.dim(fmt.Sprintf("(%d 款，如 %s)", s.Count, strings.Join(s.Samples, ", "))),
				)
			}
			fmt.Fprintln(out, t.dim("  提示：直接输入分类名或关键词即可筛选。"))
			continue
		}
		if app, exists := cat.App(input); exists {
			return app.ID, true
		}
		if app, exists := cat.App(lower); exists {
			return app.ID, true
		}
		matches := standalone.FilterAppsWithOptions(cat, standalone.FilterOptions{
			Search: input,
		})
		if len(matches) == 0 {
			matches = standalone.FilterAppsWithOptions(cat, standalone.FilterOptions{
				Category: input,
			})
		}
		if len(matches) == 0 {
			matches = standalone.SuggestApps(cat, input, 8)
		}
		if len(matches) == 0 {
			fmt.Fprintf(out, "  %s 未找到匹配 %q 的应用，请换个关键词，或输入 c 查看全部分类。\n", t.yellow("⚠"), input)
			lastList = nil
			continue
		}
		if len(matches) == 1 {
			fmt.Fprintf(out, "  %s 已匹配唯一应用: %s %s\n", t.green("✓"), t.bold(matches[0].Name), t.dim("("+matches[0].ID+")"))
			return matches[0].ID, true
		}
		limit := len(matches)
		if limit > 15 {
			limit = 15
		}
		lastList = matches[:limit]
		fmt.Fprintf(out, "\n  %s\n", t.dim(fmt.Sprintf("找到 %d 个匹配应用（显示前 %d 个，输入编号直接选择）：", len(matches), limit)))
		for i, app := range lastList {
			fmt.Fprintf(out, "  %s %s %s %s\n",
				t.keyCap(strconv.Itoa(i+1)),
				t.boldCyan(padRightDisplay(app.ID, 20)),
				padRightDisplay(truncateRunes(app.Name, 16), 18),
				t.dim(truncateRunes(app.Description, 34)),
			)
		}
	}
}

type appWizard struct {
	ctx        context.Context
	src        standalone.Source
	app        *catalog.App
	opts       standalone.Options
	renderOnly bool
	reader     *bufio.Reader
	out        io.Writer
	theme      cliTheme

	explicitDir         bool
	explicitName        bool
	explicitStorageRoot bool
	explicitBind        bool
	explicitPorts       map[string]bool
	explicitMounts      map[string]bool
	explicitEnvs        map[string]bool
	modified            bool

	portSnapshot *ports.Snapshot
	preview      *standalone.Result
	portError    string
	missingReqs  []string
}

func runAppWizard(
	ctx context.Context,
	src standalone.Source,
	app *catalog.App,
	opts standalone.Options,
	explicitBind bool,
	renderOnly bool,
	showBanner bool,
	reader *bufio.Reader,
	out io.Writer,
) (wizardOutcome, error) {
	w := &appWizard{
		ctx:                 ctx,
		src:                 src,
		app:                 app,
		opts:                cloneStandaloneOptions(opts),
		renderOnly:          renderOnly,
		reader:              reader,
		out:                 out,
		theme:               newCLITheme(out),
		explicitDir:         strings.TrimSpace(opts.Dir) != "",
		explicitName:        strings.TrimSpace(opts.Name) != "",
		explicitStorageRoot: strings.TrimSpace(opts.StorageRoot) != "",
		explicitBind:        explicitBind,
		explicitPorts:       map[string]bool{},
		explicitMounts:      map[string]bool{},
		explicitEnvs:        map[string]bool{},
	}
	for k := range w.opts.Ports {
		w.explicitPorts[k] = true
	}
	for k := range w.opts.Mounts {
		w.explicitMounts[k] = true
	}
	for k := range w.opts.Env {
		w.explicitEnvs[k] = true
	}

	w.initPortSnapshot()
	if err := w.refreshPreview(); err != nil {
		return wizardOutcome{Action: wizardActionCancel}, err
	}

	if showBanner {
		printBrandBanner(w.out, "无面板独立 Docker 应用部署器")
	}

	for {
		w.printOverview()
		w.printMainPrompt()
		line, ok := readPromptLine(w.reader)
		if !ok {
			fmt.Fprintln(w.out, "\n已取消部署。")
			return wizardOutcome{Action: wizardActionCancel}, nil
		}
		choice := strings.ToLower(strings.TrimSpace(line))

		switch choice {
		case "":
			if w.renderOnly {
				if done, outcome, err := w.finish(wizardActionRender, false); err != nil {
					fmt.Fprintf(w.out, "\n! 导出准备失败：%v\n", err)
				} else if done {
					return outcome, nil
				}
			} else {
				if done, outcome, err := w.finish(wizardActionDeploy, false); err != nil {
					fmt.Fprintf(w.out, "\n! 部署准备失败：%v\n", err)
				} else if done {
					return outcome, nil
				}
			}
		case "y", "yes", "up", "deploy":
			if done, outcome, err := w.finish(wizardActionDeploy, true); err != nil {
				fmt.Fprintf(w.out, "\n! 部署准备失败：%v\n", err)
			} else if done {
				return outcome, nil
			}
		case "r", "render", "export":
			if done, outcome, err := w.finish(wizardActionRender, true); err != nil {
				fmt.Fprintf(w.out, "\n! 导出准备失败：%v\n", err)
			} else if done {
				return outcome, nil
			}
		case "q", "quit", "exit", "n", "no", "cancel":
			fmt.Fprintln(w.out, "已取消部署。")
			return wizardOutcome{Action: wizardActionCancel}, nil
		case "1":
			w.editDir()
		case "2":
			w.editName()
		case "3":
			w.editPorts()
		case "4":
			w.editMounts()
		case "5":
			w.editEnvs()
		default:
			fmt.Fprintf(w.out, "无效选项 %q，请直接回车继续，或输入 1-5 / r / q。\n", choice)
		}
	}
}

func (w *appWizard) initPortSnapshot() {
	if w.opts.PortSnapshot != nil {
		w.portSnapshot = w.opts.PortSnapshot.Clone()
		return
	}
	if appWizardPortSnapshot != nil {
		w.portSnapshot = appWizardPortSnapshot.Clone()
		return
	}
	if w.opts.SkipPortCheck || len(w.app.Ports) == 0 {
		return
	}
	hostRoot := w.opts.HostRoot
	if hostRoot == "" && runtime.GOOS == "linux" {
		hostRoot = "/"
	}
	dockerHost := host.ResolveDockerHost(w.opts.DockerHost)
	w.portSnapshot = ports.Collect(w.ctx, ports.CollectOptions{
		HostRoot:   hostRoot,
		DockerHost: dockerHost,
		SkipProc:   hostRoot == "",
	})
}

func (w *appWizard) snapshotForPrepare() *ports.Snapshot {
	if w.opts.SkipPortCheck || w.portSnapshot == nil {
		return nil
	}
	snap := w.portSnapshot.Clone()
	// On non-Linux hosts without /proc/net, probe candidate ports directly so
	// busy macOS services (e.g. AirPlay) are also detected in preview.
	if runtime.GOOS != "linux" && appWizardPortSnapshot == nil && w.opts.PortSnapshot == nil {
		bindIP := w.effectiveHostIP()
		for _, key := range sortedMapKeys(w.app.Ports) {
			spec := w.app.Ports[key]
			targetPort := spec.Prefer
			if p, ok := w.opts.Ports[key]; ok && p > 0 {
				targetPort = p
			}
			if targetPort <= 0 {
				continue
			}
			proto := ports.NormalizeProtocol(spec.Protocol)
			for probe := targetPort; probe < targetPort+10 && probe <= 65535; probe++ {
				if !snap.IsFree(probe, proto, bindIP) {
					continue
				}
				if ports.CheckLocalPortBusy(proto, bindIP, probe) {
					snap.Bindings = append(snap.Bindings, ports.Binding{
						Port:     probe,
						Protocol: proto,
						IP:       bindIP,
						Source:   "host",
						Owner:    "本机进程",
					})
					if !w.opts.AutoPort || w.explicitPorts[key] {
						break
					}
					continue
				}
				break
			}
		}
	}
	return snap
}

func (w *appWizard) refreshPreview() error {
	w.missingReqs = findMissingRequiredEnvs(w.app, w.opts)
	w.portError = ""

	previewOpts := cloneStandaloneOptions(w.opts)
	previewOpts.RequireRiskAcceptance = false
	previewOpts.AcceptRisks = true
	previewOpts.PortSnapshot = w.snapshotForPrepare()

	for _, key := range w.missingReqs {
		spec := w.app.Env[key]
		previewOpts.Env[key] = placeholderForEnvType(spec.Type)
	}

	res, err := standalone.Prepare(w.ctx, w.src, previewOpts)
	if err != nil && !previewOpts.SkipPortCheck && isPortConflictErr(err) {
		w.portError = err.Error()
		previewOpts.SkipPortCheck = true
		previewOpts.PortSnapshot = nil
		res, err = standalone.Prepare(w.ctx, w.src, previewOpts)
	}
	if err != nil {
		return err
	}
	w.preview = res
	return nil
}

func (w *appWizard) printOverview() {
	t := w.theme
	res := w.preview
	fmt.Fprintln(w.out)

	titleAction := "部署配置总览"
	if w.renderOnly {
		titleAction = "导出配置总览"
	}
	t.cardTop(w.out, titleAction)
	t.cardLine(w.out, "%s %s  %s",
		t.bold(w.app.Name),
		t.cyan("("+w.app.ID+")"),
		t.dim("v"+w.app.Version),
	)
	if desc := strings.TrimSpace(w.app.Description); desc != "" {
		t.cardLine(w.out, "%s", t.dim(desc))
	}
	t.cardDivider(w.out, "")

	// [1] Dir
	dirTag := t.dim(" (默认)")
	if w.explicitDir {
		dirTag = " " + t.badgeInfo("已指定")
	}
	t.cardLine(w.out, "%s %s  %s%s", t.keyCap("1"), t.bold("项目目录"), res.Dir, dirTag)
	if !w.opts.Overwrite {
		if _, err := os.Stat(res.ComposePath); err == nil {
			t.cardLine(w.out, "              %s", t.yellow("⚠ 该目录已存在 compose.yaml（部署前将询问是否覆盖）"))
		}
	}

	// [2] Name
	nameTag := ""
	if w.explicitName {
		nameTag = " " + t.badgeInfo("已指定")
	}
	t.cardLine(w.out, "%s %s  %s%s", t.keyCap("2"), t.bold("项目名称"), res.ProjectName, nameTag)

	// [3] Ports
	w.printPortsSummary()

	// [4] Mounts
	w.printMountsSummary()

	// [5] Env & Runtime
	w.printEnvSummary()

	hasFooterNotes := len(res.Warnings) > 0 || len(w.app.Risks) > 0 || len(w.missingReqs) > 0
	if hasFooterNotes {
		t.cardDivider(w.out, "")
	}

	// Warnings from Prepare (arch mismatch, host_network port conflict, etc.)
	for _, warn := range res.Warnings {
		t.cardLine(w.out, "%s %s", t.yellow("⚠ 提示:"), warn)
	}

	// Risks
	if len(w.app.Risks) > 0 {
		t.cardLine(w.out, "%s", t.boldYellow("⚠ 风险提示"))
		for _, r := range w.app.Risks {
			level := strings.TrimSpace(r.Level)
			if level == "" {
				level = "warning"
			}
			tag := t.badgeWarn(level + "/" + r.ID)
			if strings.EqualFold(level, "danger") {
				tag = t.badgeErr(level + "/" + r.ID)
			}
			t.cardLine(w.out, "  %s %s", tag, r.Message)
		}
	}

	// Missing required envs
	if len(w.missingReqs) > 0 {
		t.cardLine(w.out, "%s %s %s",
			t.boldYellow("⚠ 待填写必填项:"),
			t.bold(strings.Join(w.missingReqs, ", ")),
			t.dim("（直接回车将引导填写，或输入 5 修改）"),
		)
	}
	t.cardBottom(w.out)
	fmt.Fprintln(w.out)
}

func (w *appWizard) printPortsSummary() {
	t := w.theme
	res := w.preview
	if len(w.app.Ports) == 0 {
		t.cardLine(w.out, "%s %s  %s", t.keyCap("3"), t.bold("端口配置"), t.dim("无暴露端口"))
		return
	}
	if appHasRisk(w.app.Risks, "host_network") {
		portBrief := formatPortBrief(w.app.Ports)
		t.cardLine(w.out, "%s %s  %s %s",
			t.keyCap("3"),
			t.bold("端口配置"),
			t.yellow("host 网络模式"),
			t.dim(fmt.Sprintf("· 直接使用宿主机端口 %s（不支持映射修改）", portBrief)),
		)
		if w.portError != "" {
			t.cardLine(w.out, "              %s", t.red("⚠ 端口警告："+w.portError))
		}
		return
	}

	bindNote := fmt.Sprintf("绑定 %s", t.cyan(w.effectiveHostIP()))
	if w.opts.SkipPortCheck {
		bindNote += t.dim(" · 已跳过端口占用检测")
	}
	t.cardLine(w.out, "%s %s  %s", t.keyCap("3"), t.bold("端口配置"), bindNote)
	adjMap := map[string]standalone.PortAdjustment{}
	for _, adj := range res.PortAdjustments {
		adjMap[adj.Name] = adj
	}
	for i, pm := range res.Plan.Ports {
		note := ""
		if w.explicitPorts[pm.Name] {
			note = " " + t.badgeInfo("已指定")
		} else if adj, shifted := adjMap[pm.Name]; shifted {
			note = " " + t.badgeWarn(fmt.Sprintf("默认 %d 已占用，已自动顺延", adj.Preferred))
		} else if !w.opts.SkipPortCheck {
			note = " " + t.badgeOK("空闲")
		}
		t.cardLine(w.out, "              %s%s %s %s%s",
			t.treeBranch(i == len(res.Plan.Ports)-1),
			padRightDisplay(pm.Name, 10),
			t.boldCyan(strconv.Itoa(pm.HostPort)),
			t.dim(fmt.Sprintf("→ 容器 %d/%s", pm.ContainerPort, pm.Protocol)),
			note,
		)
	}
	if w.portError != "" {
		t.cardLine(w.out, "              %s", t.boldRed("⚠ 端口冲突："+w.portError))
	}
}

func (w *appWizard) printMountsSummary() {
	t := w.theme
	res := w.preview
	if len(res.Plan.Mounts) == 0 {
		t.cardLine(w.out, "%s %s  %s", t.keyCap("4"), t.bold("挂载目录"), t.dim("无数据挂载"))
		return
	}
	storageMounts := w.storageLinkedMounts()
	headerNote := fmt.Sprintf("%d 项", len(res.Plan.Mounts))
	if len(storageMounts) > 0 {
		headerNote += t.dim(fmt.Sprintf(" · 共享存储根 %s", w.effectiveStorageRoot()))
	}
	t.cardLine(w.out, "%s %s  %s", t.keyCap("4"), t.bold("挂载目录"), headerNote)
	for i, m := range res.Plan.Mounts {
		branch := t.treeBranch(i == len(res.Plan.Mounts)-1)
		if m.Type == "volume" {
			t.cardLine(w.out, "              %s%s %s %s",
				branch,
				padRightDisplay(m.Name, 10),
				t.dim("[Docker 命名卷]"),
				t.dim(fmt.Sprintf("→ %s (%s)", m.Target, m.Mode)),
			)
			continue
		}
		tag := ""
		if w.explicitMounts[m.Name] {
			tag = " " + t.badgeInfo("已指定")
		}
		t.cardLine(w.out, "              %s%s %s %s%s",
			branch,
			padRightDisplay(m.Name, 10),
			m.HostPath,
			t.dim(fmt.Sprintf("→ %s (%s)", m.Target, m.Mode)),
			tag,
		)
	}
}

func (w *appWizard) printEnvSummary() {
	t := w.theme
	var parts []string
	parts = append(parts, fmt.Sprintf("TZ=%s", w.effectiveTZ()))
	parts = append(parts, fmt.Sprintf("PUID=%d", w.effectivePUID()))
	parts = append(parts, fmt.Sprintf("PGID=%d", w.effectivePGID()))

	var secretAuto []string
	var secretCustom []string
	var customNonSecret []string

	for _, name := range sortedMapKeys(w.app.Env) {
		spec := w.app.Env[name]
		if spec.Secret {
			if strings.TrimSpace(w.opts.Env[name]) != "" {
				secretCustom = append(secretCustom, name)
			} else {
				secretAuto = append(secretAuto, name)
			}
			continue
		}
		if name == "PUID" || name == "PGID" || name == "TZ" {
			continue
		}
		if v, ok := w.opts.Env[name]; ok {
			display := v
			if spec.Type == "password" && display != "" {
				display = "********"
			}
			customNonSecret = append(customNonSecret, fmt.Sprintf("%s=%s", name, display))
		}
	}
	for _, name := range sortedMapKeys(w.opts.Env) {
		if _, declared := w.app.Env[name]; !declared {
			customNonSecret = append(customNonSecret, fmt.Sprintf("%s=%s", name, w.opts.Env[name]))
		}
	}

	parts = append(parts, customNonSecret...)
	if len(secretAuto) > 0 {
		parts = append(parts, fmt.Sprintf("自动生成凭据 %d 项 (%s)", len(secretAuto), strings.Join(secretAuto, ", ")))
	}
	if len(secretCustom) > 0 {
		parts = append(parts, fmt.Sprintf("已自定义凭据 %d 项 (%s)", len(secretCustom), strings.Join(secretCustom, ", ")))
	}

	line := strings.Join(parts, " · ")
	if len(w.missingReqs) > 0 {
		line += "  " + t.badgeWarn("缺少必填项: "+strings.Join(w.missingReqs, ", "))
	}
	t.cardLine(w.out, "%s %s  %s", t.keyCap("5"), t.bold("环境变量"), line)
}

func (w *appWizard) printMainPrompt() {
	t := w.theme
	if w.renderOnly {
		fmt.Fprintf(w.out, "  %s %s   %s %s   %s %s   %s %s\n",
			t.boldGreen("[Enter]"), "导出 compose.yaml",
			t.keyCap("1-5"), "修改配置",
			t.boldCyan("[y]"), "直接部署启动",
			t.dim("[q]"), t.dim("取消"),
		)
	} else if appHasDangerRisk(w.app.Risks) && !w.opts.AcceptRisks {
		fmt.Fprintf(w.out, "  %s %s   %s %s   %s %s   %s %s\n",
			t.boldRed("[y]"), "确认高危风险并部署",
			t.keyCap("1-5"), "修改配置",
			t.cyan("[r]"), "仅导出 compose.yaml",
			t.dim("[q]"), t.dim("取消"),
		)
	} else if len(w.app.Risks) > 0 && !w.opts.AcceptRisks {
		fmt.Fprintf(w.out, "  %s %s   %s %s   %s %s   %s %s\n",
			t.boldGreen("[Enter]"), "确认提示并部署",
			t.keyCap("1-5"), "修改配置",
			t.cyan("[r]"), "仅导出 compose.yaml",
			t.dim("[q]"), t.dim("取消"),
		)
	} else {
		fmt.Fprintf(w.out, "  %s %s   %s %s   %s %s   %s %s\n",
			t.boldGreen("[Enter]"), "立即部署",
			t.keyCap("1-5"), "修改配置",
			t.cyan("[r]"), "仅导出 compose.yaml",
			t.dim("[q]"), t.dim("取消"),
		)
	}
	fmt.Fprint(w.out, t.promptMark())
}

func (w *appWizard) editDir() {
	fmt.Fprintf(w.out, "\n当前项目目录: %s\n", w.preview.Dir)
	fmt.Fprint(w.out, "请输入新的项目目录（支持 ~，未单独覆盖的挂载将自动联动更新；回车保持不变）: ")
	line, ok := readPromptLine(w.reader)
	if !ok {
		return
	}
	val := strings.TrimSpace(line)
	if val == "" {
		return
	}
	expanded, err := expandUserPath(val)
	if err != nil {
		fmt.Fprintf(w.out, "! 路径无效：%v\n", err)
		return
	}
	prevDir := w.opts.Dir
	prevExplicit := w.explicitDir
	w.opts.Dir = expanded
	w.explicitDir = true
	if err := w.refreshPreview(); err != nil {
		w.opts.Dir = prevDir
		w.explicitDir = prevExplicit
		fmt.Fprintf(w.out, "! 无法使用该目录：%v\n", err)
		return
	}
	w.modified = true
}

func (w *appWizard) editName() {
	fmt.Fprintf(w.out, "\n当前项目名称: %s\n", w.preview.ProjectName)
	fmt.Fprint(w.out, "请输入新的容器与项目名称（字母/数字/横线/下划线，回车保持不变）: ")
	line, ok := readPromptLine(w.reader)
	if !ok {
		return
	}
	val := strings.TrimSpace(line)
	if val == "" {
		return
	}
	if !wizardContainerNamePattern.MatchString(val) {
		fmt.Fprintf(w.out, "! 项目名称 %q 不合法（仅支持字母、数字、点、横线和下划线，且须以字母或数字开头）。\n", val)
		return
	}
	prevName := w.opts.Name
	prevExplicit := w.explicitName
	w.opts.Name = val
	w.explicitName = true
	if err := w.refreshPreview(); err != nil {
		w.opts.Name = prevName
		w.explicitName = prevExplicit
		fmt.Fprintf(w.out, "! 更新项目名称失败：%v\n", err)
		return
	}
	w.modified = true
}

func (w *appWizard) editPorts() {
	if len(w.app.Ports) == 0 {
		fmt.Fprintln(w.out, "\n该应用未声明可配置的端口。")
		return
	}
	if appHasRisk(w.app.Risks, "host_network") {
		fmt.Fprintln(w.out, "\n该应用使用 host 网络模式，容器直接复用宿主机网络与端口，无法通过 Docker 端口映射修改。")
		if w.portError != "" {
			fmt.Fprint(w.out, "检测到宿主机端口可能冲突，是否跳过端口检测强行继续？[y/N]: ")
			if ans, ok := readPromptLine(w.reader); ok && isYesAnswer(ans) {
				w.opts.SkipPortCheck = true
				_ = w.refreshPreview()
			}
		}
		return
	}

	keys := sortedMapKeys(w.app.Ports)
	t := w.theme
	for {
		t.subSectionHeader(w.out, "端口配置")
		portByName := map[string]model.PortMapping{}
		for _, pm := range w.preview.Plan.Ports {
			portByName[pm.Name] = pm
		}
		for i, key := range keys {
			spec := w.app.Ports[key]
			pm := portByName[key]
			tag := ""
			if w.explicitPorts[key] {
				tag = " " + t.badgeInfo("已指定")
			}
			fmt.Fprintf(w.out, "  %s %s 当前 %s %s%s\n",
				t.keyCap(strconv.Itoa(i+1)),
				padRightDisplay(key, 12),
				t.boldCyan(strconv.Itoa(pm.HostPort)),
				t.dim(fmt.Sprintf("→ 容器 %d/%s（默认 %d）", spec.Container, ports.NormalizeProtocol(spec.Protocol), spec.Prefer)),
				tag,
			)
		}
		fmt.Fprintf(w.out, "  %s %s 当前 %s %s\n",
			t.keyCap("b"),
			padRightDisplay("绑定 IP", 12),
			t.cyan(w.effectiveHostIP()),
			t.dim("（仅本机可填 127.0.0.1，全网卡填 0.0.0.0）"),
		)
		if len(keys) == 1 {
			fmt.Fprintf(w.out, "%s输入编号修改（单端口也可直接输入新端口号，如 %d），回车返回总览: ", t.promptMark(), w.app.Ports[keys[0]].Prefer+1000)
		} else {
			fmt.Fprintf(w.out, "%s输入编号修改（1-%d 或 b），回车返回总览: ", t.promptMark(), len(keys))
		}

		line, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return
		}
		if strings.EqualFold(val, "b") || strings.EqualFold(val, "bind") {
			w.editBindIP()
			continue
		}

		// Fast path: when app only exposes 1 port, typing a port number directly
		// (anything other than menu index "1") applies it immediately.
		if len(keys) == 1 && val != "1" {
			if strings.EqualFold(val, "auto") || strings.EqualFold(val, "default") {
				w.resetPortOverride(keys[0])
				continue
			}
			if portNum, err := strconv.Atoi(val); err == nil {
				w.applyPortValue(keys[0], portNum)
				continue
			}
		}

		idx, err := strconv.Atoi(val)
		if err != nil || idx < 1 || idx > len(keys) {
			fmt.Fprintf(w.out, "! 无效输入 %q。\n", val)
			continue
		}
		key := keys[idx-1]
		curPort := portByName[key].HostPort
		fmt.Fprintf(w.out, "请输入 %s 的宿主机端口（1-65535，当前 %d，输入 auto 恢复自动分配，回车取消）: ", key, curPort)
		pLine, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		pVal := strings.TrimSpace(pLine)
		if pVal == "" {
			continue
		}
		if strings.EqualFold(pVal, "auto") || strings.EqualFold(pVal, "default") {
			w.resetPortOverride(key)
			continue
		}
		portNum, err := strconv.Atoi(pVal)
		if err != nil {
			fmt.Fprintf(w.out, "! 端口号 %q 不是有效数字。\n", pVal)
			continue
		}
		w.applyPortValue(key, portNum)
	}
}

func (w *appWizard) resetPortOverride(key string) {
	delete(w.opts.Ports, key)
	delete(w.explicitPorts, key)
	if err := w.refreshPreview(); err != nil {
		fmt.Fprintf(w.out, "! 恢复默认端口失败：%v\n", err)
		return
	}
	w.modified = true
}

func (w *appWizard) applyPortValue(key string, portNum int) {
	if portNum < 1 || portNum > 65535 {
		fmt.Fprintf(w.out, "! 端口号 %d 超出范围（1-65535）。\n", portNum)
		return
	}
	spec := w.app.Ports[key]
	proto := ports.NormalizeProtocol(spec.Protocol)
	bindIP := w.effectiveHostIP()

	// Check conflict with another port in the same app.
	for _, pm := range w.preview.Plan.Ports {
		if pm.Name != key && pm.HostPort == portNum && ports.NormalizeProtocol(pm.Protocol) == proto {
			fmt.Fprintf(w.out, "! 端口 %d/%s 与当前应用的另一个端口 %s 冲突，请换一个端口。\n", portNum, proto, pm.Name)
			return
		}
	}

	// Check conflict with host/Docker ports.
	if !w.opts.SkipPortCheck {
		if busy, desc, suggested := w.checkHostPortBusy(portNum, proto, bindIP); busy {
			suggestHint := ""
			if suggested > 0 {
				suggestHint = fmt.Sprintf("（推荐空闲端口：%d）", suggested)
			}
			fmt.Fprintf(w.out, "! 端口 %d/%s 已被占用（%s）%s。\n", portNum, proto, desc, suggestHint)
			fmt.Fprint(w.out, "是否仍强制使用该端口（将关闭端口占用检测）？[y/N]: ")
			ans, ok := readPromptLine(w.reader)
			if !ok || !isYesAnswer(ans) {
				return
			}
			w.opts.SkipPortCheck = true
		}
	}

	if w.opts.Ports == nil {
		w.opts.Ports = map[string]int{}
	}
	prevVal, hadPrev := w.opts.Ports[key]
	prevExplicit := w.explicitPorts[key]
	w.opts.Ports[key] = portNum
	w.explicitPorts[key] = true
	if err := w.refreshPreview(); err != nil {
		if hadPrev {
			w.opts.Ports[key] = prevVal
		} else {
			delete(w.opts.Ports, key)
		}
		if !prevExplicit {
			delete(w.explicitPorts, key)
		}
		fmt.Fprintf(w.out, "! 设置端口失败：%v\n", err)
		return
	}
	w.modified = true
}

func (w *appWizard) checkHostPortBusy(portNum int, proto, bindIP string) (busy bool, owner string, suggested int) {
	if w.portSnapshot != nil {
		if conflicts := w.portSnapshot.Conflicts(portNum, proto, bindIP); len(conflicts) > 0 {
			owner = conflicts[0].Owner
			if owner == "" {
				owner = conflicts[0].Source
			}
			if owner == "" {
				owner = "宿主机进程"
			}
			suggested = w.portSnapshot.NextAvailable(portNum+1, proto, bindIP)
			return true, owner, suggested
		}
	}
	if runtime.GOOS != "linux" && appWizardPortSnapshot == nil && w.opts.PortSnapshot == nil {
		if ports.CheckLocalPortBusy(proto, bindIP, portNum) {
			if w.portSnapshot != nil {
				suggested = w.portSnapshot.NextAvailable(portNum+1, proto, bindIP)
			}
			return true, "本机进程", suggested
		}
	}
	return false, "", 0
}

func (w *appWizard) editBindIP() {
	fmt.Fprintf(w.out, "请输入端口绑定 IP（当前 %s，0.0.0.0 表示全网卡，127.0.0.1 仅本机，回车取消）: ", w.effectiveHostIP())
	line, ok := readPromptLine(w.reader)
	if !ok {
		return
	}
	val := strings.TrimSpace(line)
	if val == "" {
		return
	}
	if net.ParseIP(val) == nil {
		fmt.Fprintf(w.out, "! %q 不是合法的 IP 地址。\n", val)
		return
	}
	prevIP := w.opts.HostIP
	prevExplicit := w.explicitBind
	w.opts.HostIP = val
	w.explicitBind = true
	if err := w.refreshPreview(); err != nil {
		w.opts.HostIP = prevIP
		w.explicitBind = prevExplicit
		fmt.Fprintf(w.out, "! 设置绑定 IP 失败：%v\n", err)
		return
	}
	w.modified = true
}

func (w *appWizard) editMounts() {
	if len(w.preview.Plan.Mounts) == 0 {
		fmt.Fprintln(w.out, "\n该应用没有可配置的挂载目录。")
		return
	}

	for {
		storageMounts := w.storageLinkedMounts()
		var editable []model.MountMapping
		var readonly []model.MountMapping
		for _, m := range w.preview.Plan.Mounts {
			if m.Type == "bind" && m.HostPath != "/var/run/docker.sock" {
				editable = append(editable, m)
			} else {
				readonly = append(readonly, m)
			}
		}
		if len(editable) == 0 && len(storageMounts) == 0 {
			fmt.Fprintln(w.out, "\n该应用仅包含只读系统挂载或 Docker 命名卷，无需手动修改目录。")
			return
		}

		t := w.theme
		t.subSectionHeader(w.out, "挂载目录配置")
		if len(storageMounts) > 0 {
			fmt.Fprintf(w.out, "  %s %s %s %s\n",
				t.keyCap("0"),
				t.bold("共享存储根目录 (STORAGE)"),
				w.effectiveStorageRoot(),
				t.dim(fmt.Sprintf("（联动更新 %s）", strings.Join(storageMounts, ", "))),
			)
		}
		for i, m := range editable {
			tag := ""
			if w.explicitMounts[m.Name] {
				tag = " " + t.badgeInfo("已指定")
			}
			fmt.Fprintf(w.out, "  %s %s %s %s%s\n",
				t.keyCap(strconv.Itoa(i+1)),
				padRightDisplay(m.Name, 12),
				m.HostPath,
				t.dim(fmt.Sprintf("→ %s (%s)", m.Target, m.Mode)),
				tag,
			)
		}
		for _, m := range readonly {
			kind := m.HostPath
			if m.Type == "volume" {
				kind = "[Docker 命名卷]"
			}
			fmt.Fprintf(w.out, "  %s %s %s %s\n",
				t.dim("[-]"),
				padRightDisplay(m.Name, 12),
				t.dim(kind),
				t.dim(fmt.Sprintf("→ %s (%s，不可修改)", m.Target, m.Mode)),
			)
		}

		if len(storageMounts) > 0 {
			fmt.Fprintf(w.out, "%s输入编号修改（0-%d），回车返回总览: ", t.promptMark(), len(editable))
		} else {
			fmt.Fprintf(w.out, "%s输入编号修改（1-%d），回车返回总览: ", t.promptMark(), len(editable))
		}

		line, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return
		}

		if val == "0" && len(storageMounts) > 0 {
			fmt.Fprintf(w.out, "请输入共享存储根目录（当前: %s，支持 ~，输入 default 恢复默认，回车取消）: ", w.effectiveStorageRoot())
			sLine, ok := readPromptLine(w.reader)
			if !ok {
				return
			}
			sVal := strings.TrimSpace(sLine)
			if sVal == "" {
				continue
			}
			prevStorage := w.opts.StorageRoot
			prevExplicit := w.explicitStorageRoot
			if strings.EqualFold(sVal, "default") || strings.EqualFold(sVal, "reset") {
				w.opts.StorageRoot = ""
				w.explicitStorageRoot = false
			} else {
				expanded, err := expandUserPath(sVal)
				if err != nil {
					fmt.Fprintf(w.out, "! 路径无效：%v\n", err)
					continue
				}
				w.opts.StorageRoot = expanded
				w.explicitStorageRoot = true
			}
			if err := w.refreshPreview(); err != nil {
				w.opts.StorageRoot = prevStorage
				w.explicitStorageRoot = prevExplicit
				fmt.Fprintf(w.out, "! 设置共享存储根目录失败：%v\n", err)
				continue
			}
			w.modified = true
			continue
		}

		idx, err := strconv.Atoi(val)
		if err != nil || idx < 1 || idx > len(editable) {
			fmt.Fprintf(w.out, "! 无效编号 %q。\n", val)
			continue
		}
		targetMount := editable[idx-1]
		fmt.Fprintf(w.out, "请输入 %s（容器内 %s）的宿主机路径（当前: %s，支持 ~，输入 default 恢复默认，回车取消）: ",
			targetMount.Name, targetMount.Target, targetMount.HostPath)
		mLine, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		mVal := strings.TrimSpace(mLine)
		if mVal == "" {
			continue
		}

		if w.opts.Mounts == nil {
			w.opts.Mounts = map[string]string{}
		}
		prevVal, hadPrev := w.opts.Mounts[targetMount.Name]
		prevExplicit := w.explicitMounts[targetMount.Name]

		if strings.EqualFold(mVal, "default") || strings.EqualFold(mVal, "reset") {
			delete(w.opts.Mounts, targetMount.Name)
			delete(w.explicitMounts, targetMount.Name)
		} else {
			expanded, err := expandUserPath(mVal)
			if err != nil {
				fmt.Fprintf(w.out, "! 路径无效：%v\n", err)
				continue
			}
			w.opts.Mounts[targetMount.Name] = expanded
			w.explicitMounts[targetMount.Name] = true
		}

		if err := w.refreshPreview(); err != nil {
			if hadPrev {
				w.opts.Mounts[targetMount.Name] = prevVal
			} else {
				delete(w.opts.Mounts, targetMount.Name)
			}
			if prevExplicit {
				w.explicitMounts[targetMount.Name] = true
			} else {
				delete(w.explicitMounts, targetMount.Name)
			}
			fmt.Fprintf(w.out, "! 挂载路径不可用：%v\n", err)
			continue
		}
		w.modified = true
	}
}

type envEditItem struct {
	key         string
	kind        string // "runtime_tz", "runtime_puid", "runtime_pgid", "declared", "secret", "extra"
	spec        catalog.EnvVar
	missingReq  bool
	description string
}

func (w *appWizard) buildEnvEditItems() []envEditItem {
	missingSet := map[string]bool{}
	for _, k := range w.missingReqs {
		missingSet[k] = true
	}

	var requiredItems []envEditItem
	var normalItems []envEditItem
	var secretItems []envEditItem
	var extraItems []envEditItem

	for _, name := range sortedMapKeys(w.app.Env) {
		spec := w.app.Env[name]
		if name == "TZ" || name == "PUID" || name == "PGID" {
			continue
		}
		item := envEditItem{
			key:         name,
			spec:        spec,
			missingReq:  missingSet[name],
			description: spec.Description,
		}
		if spec.Secret {
			item.kind = "secret"
			secretItems = append(secretItems, item)
		} else if spec.Required {
			item.kind = "declared"
			requiredItems = append(requiredItems, item)
		} else {
			item.kind = "declared"
			normalItems = append(normalItems, item)
		}
	}

	for _, name := range sortedMapKeys(w.opts.Env) {
		if _, declared := w.app.Env[name]; !declared {
			extraItems = append(extraItems, envEditItem{
				key:  name,
				kind: "extra",
			})
		}
	}

	runtimeItems := []envEditItem{
		{key: "TZ", kind: "runtime_tz", description: "容器时区"},
		{key: "PUID", kind: "runtime_puid", description: "容器运行与目录属主 UID"},
		{key: "PGID", kind: "runtime_pgid", description: "容器运行与目录属主 GID"},
	}

	items := make([]envEditItem, 0, len(requiredItems)+len(normalItems)+len(secretItems)+len(extraItems)+len(runtimeItems))
	items = append(items, requiredItems...)
	items = append(items, runtimeItems...)
	items = append(items, normalItems...)
	items = append(items, secretItems...)
	items = append(items, extraItems...)
	return items
}

func (w *appWizard) editEnvs() {
	t := w.theme
	for {
		items := w.buildEnvEditItems()
		t.subSectionHeader(w.out, "环境变量与运行参数")
		for i, item := range items {
			valStr := w.displayEnvItemValue(item)
			desc := ""
			if item.description != "" {
				desc = "  " + t.dim("# "+item.description)
			}
			fmt.Fprintf(w.out, "  %s %s %s%s\n",
				t.keyCap(strconv.Itoa(i+1)),
				padRightDisplay(item.key, 20),
				valStr,
				desc,
			)
		}
		fmt.Fprintf(w.out, "  %s %s\n", t.keyCap("a"), "添加自定义环境变量 (KEY=VALUE)")
		fmt.Fprintf(w.out, "%s输入编号修改（1-%d 或 a），回车返回总览: ", t.promptMark(), len(items))

		line, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return
		}
		if strings.EqualFold(val, "a") || strings.EqualFold(val, "add") {
			w.addCustomEnv()
			continue
		}
		idx, err := strconv.Atoi(val)
		if err != nil || idx < 1 || idx > len(items) {
			fmt.Fprintf(w.out, "! 无效编号 %q。\n", val)
			continue
		}
		w.editOneEnvItem(items[idx-1])
	}
}

func (w *appWizard) displayEnvItemValue(item envEditItem) string {
	switch item.kind {
	case "runtime_tz":
		return w.effectiveTZ()
	case "runtime_puid":
		return strconv.Itoa(w.effectivePUID())
	case "runtime_pgid":
		return strconv.Itoa(w.effectivePGID())
	case "secret":
		if strings.TrimSpace(w.opts.Env[item.key]) != "" {
			return "******** (已自定义)"
		}
		return "<自动生成，选择可自定义>"
	case "extra":
		return w.opts.Env[item.key] + " (自定义)"
	default:
		if item.missingReq {
			return "<必填，未填写>"
		}
		cur := w.preview.Plan.Env[item.key]
		if item.spec.Type == "password" && cur != "" {
			cur = "********"
		}
		if cur == "" {
			cur = "<空>"
		}
		if w.explicitEnvs[item.key] {
			cur += " (已指定)"
		}
		return cur
	}
}

func (w *appWizard) editOneEnvItem(item envEditItem) {
	switch item.kind {
	case "runtime_tz":
		fmt.Fprintf(w.out, "请输入时区 TZ（当前 %s，回车取消）: ", w.effectiveTZ())
		line, ok := readPromptLine(w.reader)
		if !ok || strings.TrimSpace(line) == "" {
			return
		}
		prevTZ := w.opts.TZ
		prevEnv, hadEnv := w.opts.Env["TZ"]
		w.opts.TZ = strings.TrimSpace(line)
		delete(w.opts.Env, "TZ")
		if err := w.refreshPreview(); err != nil {
			w.opts.TZ = prevTZ
			if hadEnv {
				w.opts.Env["TZ"] = prevEnv
			}
			fmt.Fprintf(w.out, "! 时区设置失败：%v\n", err)
			return
		}
		w.modified = true
	case "runtime_puid":
		fmt.Fprintf(w.out, "请输入 PUID（正整数，当前 %d，回车取消）: ", w.effectivePUID())
		line, ok := readPromptLine(w.reader)
		if !ok || strings.TrimSpace(line) == "" {
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || n <= 0 {
			fmt.Fprintln(w.out, "! PUID 必须是正整数。")
			return
		}
		prev := w.opts.PUID
		prevEnv, hadEnv := w.opts.Env["PUID"]
		w.opts.PUID = n
		delete(w.opts.Env, "PUID")
		if err := w.refreshPreview(); err != nil {
			w.opts.PUID = prev
			if hadEnv {
				w.opts.Env["PUID"] = prevEnv
			}
			fmt.Fprintf(w.out, "! PUID 设置失败：%v\n", err)
			return
		}
		w.modified = true
	case "runtime_pgid":
		fmt.Fprintf(w.out, "请输入 PGID（正整数，当前 %d，回车取消）: ", w.effectivePGID())
		line, ok := readPromptLine(w.reader)
		if !ok || strings.TrimSpace(line) == "" {
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || n <= 0 {
			fmt.Fprintln(w.out, "! PGID 必须是正整数。")
			return
		}
		prev := w.opts.PGID
		prevEnv, hadEnv := w.opts.Env["PGID"]
		w.opts.PGID = n
		delete(w.opts.Env, "PGID")
		if err := w.refreshPreview(); err != nil {
			w.opts.PGID = prev
			if hadEnv {
				w.opts.Env["PGID"] = prevEnv
			}
			fmt.Fprintf(w.out, "! PGID 设置失败：%v\n", err)
			return
		}
		w.modified = true
	case "secret":
		fmt.Fprintf(w.out, "请输入 %s 自定义值（至少 8 位安全字符，输入 auto 恢复自动生成，回车取消）: ", item.key)
		line, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return
		}
		if w.opts.Env == nil {
			w.opts.Env = map[string]string{}
		}
		if strings.EqualFold(val, "auto") || strings.EqualFold(val, "default") {
			delete(w.opts.Env, item.key)
			delete(w.explicitEnvs, item.key)
			_ = w.refreshPreview()
			w.modified = true
			return
		}
		if !wizardSecretPattern.MatchString(val) {
			fmt.Fprintln(w.out, "! 密钥长度需在 8-256 之间，且只能包含字母、数字与常见符号（不含空格/引号）。")
			return
		}
		w.setEnvWithRollback(item.key, val)
	case "extra":
		fmt.Fprintf(w.out, "请输入 %s 的新值（输入 delete 删除该变量，回车取消）: ", item.key)
		line, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return
		}
		if strings.EqualFold(val, "delete") || strings.EqualFold(val, "unset") {
			delete(w.opts.Env, item.key)
			delete(w.explicitEnvs, item.key)
			_ = w.refreshPreview()
			w.modified = true
			return
		}
		w.setEnvWithRollback(item.key, val)
	default:
		hint := ""
		if item.spec.Type == "bool" {
			hint = "（true/false）"
		} else if item.spec.Type == "int" {
			hint = "（整数）"
		}
		resetHint := "，输入 default 恢复默认"
		if item.spec.Required {
			resetHint = ""
		}
		fmt.Fprintf(w.out, "请输入 %s 的值%s（回车取消%s）: ", item.key, hint, resetHint)
		line, ok := readPromptLine(w.reader)
		if !ok {
			return
		}
		val := strings.TrimSpace(line)
		if val == "" {
			return
		}
		if !item.spec.Required && (strings.EqualFold(val, "default") || strings.EqualFold(val, "reset")) {
			delete(w.opts.Env, item.key)
			delete(w.explicitEnvs, item.key)
			_ = w.refreshPreview()
			w.modified = true
			return
		}
		w.setEnvWithRollback(item.key, val)
	}
}

func (w *appWizard) addCustomEnv() {
	fmt.Fprint(w.out, "请输入自定义环境变量（格式 KEY=VALUE，回车取消）: ")
	line, ok := readPromptLine(w.reader)
	if !ok {
		return
	}
	raw := strings.TrimSpace(line)
	if raw == "" {
		return
	}
	k, v, found := strings.Cut(raw, "=")
	k = strings.TrimSpace(k)
	if !found || !wizardEnvNamePattern.MatchString(k) {
		fmt.Fprintf(w.out, "! 格式无效，应为 KEY=VALUE（变量名须由字母、数字和下划线组成，不能以数字开头）。\n")
		return
	}
	w.setEnvWithRollback(k, v)
}

func (w *appWizard) setEnvWithRollback(key, val string) {
	if w.opts.Env == nil {
		w.opts.Env = map[string]string{}
	}
	prev, hadPrev := w.opts.Env[key]
	prevExplicit := w.explicitEnvs[key]
	w.opts.Env[key] = val
	w.explicitEnvs[key] = true
	if err := w.refreshPreview(); err != nil {
		if hadPrev {
			w.opts.Env[key] = prev
		} else {
			delete(w.opts.Env, key)
		}
		if !prevExplicit {
			delete(w.explicitEnvs, key)
		}
		fmt.Fprintf(w.out, "! 环境变量 %s 无效：%v\n", key, err)
		return
	}
	w.modified = true
}

func (w *appWizard) promptMissingRequiredEnvs() bool {
	if len(w.missingReqs) == 0 {
		return true
	}
	fmt.Fprintln(w.out, "\n开始引导填写必填环境变量：")
	for _, key := range append([]string(nil), w.missingReqs...) {
		spec := w.app.Env[key]
		for {
			desc := ""
			if spec.Description != "" {
				desc = fmt.Sprintf("（%s）", spec.Description)
			}
			fmt.Fprintf(w.out, "  请输入必填项 %s%s（留空返回总览）: ", key, desc)
			line, ok := readPromptLine(w.reader)
			if !ok {
				return false
			}
			val := strings.TrimSpace(line)
			if val == "" {
				return false
			}
			if w.opts.Env == nil {
				w.opts.Env = map[string]string{}
			}
			prev, hadPrev := w.opts.Env[key]
			w.opts.Env[key] = val
			w.explicitEnvs[key] = true
			if err := w.refreshPreview(); err != nil {
				if hadPrev {
					w.opts.Env[key] = prev
				} else {
					delete(w.opts.Env, key)
				}
				delete(w.explicitEnvs, key)
				fmt.Fprintf(w.out, "  ! 值无效：%v，请重新输入。\n", err)
				continue
			}
			w.modified = true
			break
		}
	}
	return len(w.missingReqs) == 0
}

func (w *appWizard) finish(action wizardAction, explicitYes bool) (bool, wizardOutcome, error) {
	// 1) Collect any missing required env vars first, then return to overview so
	// user can review the complete config before launching.
	if len(w.missingReqs) > 0 {
		if w.promptMissingRequiredEnvs() {
			fmt.Fprintln(w.out, "必填项已补全，请再次确认上方配置总览后回车继续。")
		}
		return false, wizardOutcome{}, nil
	}

	// 2) Unresolved port conflict blocks deployment until user fixes [3].
	if w.portError != "" && action == wizardActionDeploy {
		fmt.Fprintf(w.out, "\n! 存在端口冲突：%s\n  请输入 3 修改端口后再部署。\n", w.portError)
		return false, wizardOutcome{}, nil
	}

	// 3) Check existing compose.yaml overwrite before writing/deploying.
	if !w.opts.Overwrite {
		if _, err := os.Stat(w.preview.ComposePath); err == nil {
			fmt.Fprintf(w.out, "目标目录 %s 已存在 compose.yaml，是否覆盖？[y/N]: ", w.preview.Dir)
			ans, ok := readPromptLine(w.reader)
			if !ok || !isYesAnswer(ans) {
				fmt.Fprintln(w.out, "未覆盖已有文件，可输入 1 修改项目目录。")
				return false, wizardOutcome{}, nil
			}
			w.opts.Overwrite = true
		}
	}

	// 4) Risk acceptance for deploy action.
	if action == wizardActionDeploy && len(w.app.Risks) > 0 && !w.opts.AcceptRisks {
		if appHasDangerRisk(w.app.Risks) && !explicitYes {
			fmt.Fprint(w.out, "该应用包含高危权限风险，请输入 y 确认接受并立即部署 [y/N]: ")
			ans, ok := readPromptLine(w.reader)
			if !ok || !isYesAnswer(ans) {
				fmt.Fprintln(w.out, "未确认高危风险，已返回配置总览。")
				return false, wizardOutcome{}, nil
			}
		}
		w.opts.AcceptRisks = true
	}

	finalOpts := cloneStandaloneOptions(w.opts)
	finalOpts.RequireRiskAcceptance = action == wizardActionDeploy
	finalOpts.PortSnapshot = w.snapshotForPrepare()
	res, err := standalone.Prepare(w.ctx, w.src, finalOpts)
	if err != nil {
		return false, wizardOutcome{}, err
	}
	return true, wizardOutcome{
		Action: action,
		Opts:   finalOpts,
		Result: res,
	}, nil
}

func (w *appWizard) storageLinkedMounts() []string {
	var names []string
	for _, name := range sortedMapKeys(w.app.Mounts) {
		m := w.app.Mounts[name]
		if m.Type == "bind" && strings.Contains(m.Default, "${STORAGE}") {
			names = append(names, name)
		}
	}
	return names
}

func (w *appWizard) effectiveHostIP() string {
	if ip := strings.TrimSpace(w.opts.HostIP); ip != "" {
		return ip
	}
	return "0.0.0.0"
}

func (w *appWizard) effectiveTZ() string {
	if tz := strings.TrimSpace(w.opts.TZ); tz != "" {
		return tz
	}
	if tz := strings.TrimSpace(w.opts.Env["TZ"]); tz != "" {
		return tz
	}
	if tz := strings.TrimSpace(os.Getenv("TZ")); tz != "" {
		return tz
	}
	return "Asia/Shanghai"
}

func (w *appWizard) effectivePUID() int {
	if w.opts.PUID > 0 {
		return w.opts.PUID
	}
	if raw := strings.TrimSpace(w.opts.Env["PUID"]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	if uid := os.Getuid(); uid > 0 {
		return uid
	}
	return 1000
}

func (w *appWizard) effectivePGID() int {
	if w.opts.PGID > 0 {
		return w.opts.PGID
	}
	if raw := strings.TrimSpace(w.opts.Env["PGID"]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	if gid := os.Getgid(); gid > 0 {
		return gid
	}
	return 1000
}

func (w *appWizard) effectiveStorageRoot() string {
	if sr := strings.TrimSpace(w.opts.StorageRoot); sr != "" {
		if abs, err := filepath.Abs(sr); err == nil {
			return abs
		}
		return sr
	}
	dataRoot := w.preview.Dir
	if dr := strings.TrimSpace(w.opts.DataRoot); dr != "" {
		if abs, err := filepath.Abs(dr); err == nil {
			dataRoot = abs
		}
	}
	return filepath.Join(dataRoot, "storage")
}

func findMissingRequiredEnvs(app *catalog.App, opts standalone.Options) []string {
	var missing []string
	for _, name := range sortedMapKeys(app.Env) {
		spec := app.Env[name]
		if spec.Secret || !spec.Required {
			continue
		}
		if name == "PUID" || name == "PGID" || name == "TZ" {
			continue
		}
		if v, ok := opts.Env[name]; ok && strings.TrimSpace(v) != "" {
			continue
		}
		if spec.Default != nil && strings.TrimSpace(fmt.Sprint(spec.Default)) != "" {
			continue
		}
		missing = append(missing, name)
	}
	return missing
}

func placeholderForEnvType(envType string) string {
	switch envType {
	case "int":
		return "0"
	case "bool":
		return "false"
	default:
		return "__PENDING_REQUIRED__"
	}
}

func isPortConflictErr(err error) bool {
	if err == nil {
		return false
	}
	var portErr *ports.Error
	if errors.As(err, &portErr) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "端口") && (strings.Contains(msg, "占用") || strings.Contains(msg, "冲突"))
}

func appHasRisk(risks []catalog.Risk, riskID string) bool {
	for _, r := range risks {
		if r.ID == riskID {
			return true
		}
	}
	return false
}

func appHasDangerRisk(risks []catalog.Risk) bool {
	for _, r := range risks {
		if strings.EqualFold(strings.TrimSpace(r.Level), "danger") {
			return true
		}
	}
	return false
}

func cloneStandaloneOptions(opts standalone.Options) standalone.Options {
	cp := opts
	cp.Ports = make(map[string]int, len(opts.Ports))
	for k, v := range opts.Ports {
		cp.Ports[k] = v
	}
	cp.Mounts = make(map[string]string, len(opts.Mounts))
	for k, v := range opts.Mounts {
		cp.Mounts[k] = v
	}
	cp.Env = make(map[string]string, len(opts.Env))
	for k, v := range opts.Env {
		cp.Env[k] = v
	}
	return cp
}

func expandUserPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("无法解析家目录 ~: %w", err)
		}
		if trimmed == "~" {
			return home, nil
		}
		return filepath.Join(home, trimmed[2:]), nil
	}
	return trimmed, nil
}

func readPromptLine(reader *bufio.Reader) (string, bool) {
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", false
	}
	return strings.TrimRight(line, "\r\n"), true
}

func isYesAnswer(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}
