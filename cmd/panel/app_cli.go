package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	catalogfs "github.com/itecho23/1nas-tools/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/mirror"
	"github.com/itecho23/1nas-tools/internal/standalone"
)

const appUsage = `1nas-tools app — 无需部署 1NAS-TOOLS 面板，直接运行目录中的 Docker 应用

用法:
  1nas-tools app list [--category <分类>] [--search <关键词>] [--arch <auto|amd64|arm64>] [--categories] [--json]
                        列出、按分类/架构筛选或搜索内置应用目录（共 198 个应用）
  1nas-tools app info <应用ID> [--json]
                        查看应用的端口、挂载、环境变量与风险说明
  1nas-tools app render <应用ID> [选项]
                        仅渲染标准 compose.yaml（不启动容器）；传入 --dir 写入文件，加 -i 进入交互配置
  1nas-tools app up [<应用ID>] [选项]   (别名: install)
                        独立部署并启动指定 Docker 应用（终端下默认进入配置总览引导菜单，加 -y 直接部署）
  1nas-tools app down [目录] [--dir <目录>] [--name <项目名>] [--remove-files]
                        停止并移除独立部署的容器（默认保留数据目录）

常用选项（render / up）:
  --dir <目录>           项目目录（up 默认 ./<应用名>；render 不传则输出到标准输出）
  --name <名称>          容器与 Compose 项目名称（默认同应用 ID）
  --data-root <目录>     应用数据根目录（默认同项目目录）
  --storage-root <目录>  媒体/下载共享根目录（默认 <data-root>/storage）
  --bind <IP>            端口绑定 IP（默认 0.0.0.0）
  --port <名称>=<端口>   覆盖指定端口，可重复（如 --port web=8096）
  --mount <名称>=<路径>  覆盖指定挂载目录，可重复（如 --mount media=/mnt/media）
  --env <键>=<值>        覆盖环境变量或预设密钥，可重复（如 --env TZ=UTC）
  --puid <数字>          容器运行 UID（默认当前用户或 1000）
  --pgid <数字>          容器运行 GID（默认当前用户或 1000）
  --tz <时区>            时区（默认 Asia/Shanghai）
  --auto-port            端口被占用时自动顺延至空闲端口（up 默认开启）
  --no-port-check        跳过宿主机端口冲突检测
  --no-pull              up 前不单独拉取镜像
  --no-mirror            禁用国内 Docker 镜像加速回退
  --overwrite            允许覆盖目标目录中已有的 compose.yaml
  -i, --interactive      强制进入交互式配置总览菜单（亦可用于 render）
  --non-interactive      关闭交互引导菜单，直接按参数与默认值执行
  -y, --yes              跳过交互引导并确认高权限风险，直接部署（适合脚本自动化）
  --accept-risks         确认高权限风险声明
  --catalog-dir <目录>   使用外部应用目录替代二进制内嵌目录
  --json                 以 JSON 格式输出结果

示例:
  1nas-tools app up                                     # 交互搜索应用并进入配置引导
  1nas-tools app up moviepilot --dir /srv/moviepilot    # 引用已传参数并进入总览菜单确认/微调
  1nas-tools app up jellyfin --dir /srv/jellyfin -y     # 全自动非交互部署
  1nas-tools app render jellyfin -i                     # 交互调整端口/目录后仅导出 compose.yaml
  1nas-tools app list --categories
  1nas-tools app info gitea
`

// newStandaloneExecutor builds the compose executor for `app up` / `app down`.
// Tests replace it to avoid touching a real Docker daemon.
var newStandaloneExecutor = defaultStandaloneExecutor

// appStdin supplies interactive confirmation input for `app up`.
var appStdin io.Reader = os.Stdin

func defaultStandaloneExecutor(useMirrors bool, secrets []string, stderr io.Writer) (compose.Executor, error) {
	var extraEnv map[string]string
	if strings.TrimSpace(os.Getenv("DOCKER_HOST")) == "" {
		if resolved := host.ResolveDockerHost(""); resolved != "" && resolved != "unix://"+host.DefaultDockerSocket {
			extraEnv = map[string]string{"DOCKER_HOST": resolved}
		}
	}
	var sink deployLogSink
	if s, ok := stderr.(deployLogSink); ok {
		sink = s
	} else {
		sink = newDeployProgress(stderr)
	}
	shellExec, err := compose.NewShellExecutor(compose.ShellOptions{
		ExtraEnv: extraEnv,
		Logf:     sink.Log,
	})
	if err != nil {
		return nil, err
	}
	shellExec.AddSecrets(secrets...)
	if !useMirrors {
		return shellExec, nil
	}
	prober := mirror.NewProber(mirror.Options{Hosts: mirror.HostsFromEnv()})
	return compose.WithMirrorFallback(shellExec, shellExec, prober), nil
}

func appCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printBrandBanner(stdout, "无面板独立 Docker 应用部署器")
		fmt.Fprintln(stdout)
		fmt.Fprint(stdout, appUsage)
		return 0
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		return appListCommand(rest, stdout, stderr)
	case "info", "show":
		return appInfoCommand(rest, stdout, stderr)
	case "render", "export":
		return appRenderCommand(rest, stdout, stderr)
	case "up", "install", "run":
		return appUpCommand(rest, stdout, stderr)
	case "down", "stop", "rm":
		return appDownCommand(rest, stdout, stderr)
	case "help", "-h", "--help":
		printBrandBanner(stdout, "无面板独立 Docker 应用部署器")
		fmt.Fprintln(stdout)
		fmt.Fprint(stdout, appUsage)
		return 0
	default:
		t := newCLITheme(stderr)
		fmt.Fprintf(stderr, "%s app: 未知子命令 %q\n\n%s", t.boldRed("✗"), sub, appUsage)
		return 2
	}
}

func appListCommand(args []string, stdout, stderr io.Writer) int {
	norm := reorderFlags(args, map[string]bool{
		"--category": true, "-c": true,
		"--search": true, "-s": true,
		"--arch": true, "-a": true,
		"--catalog-dir": true,
	})
	flags := flag.NewFlagSet("app list", flag.ContinueOnError)
	flags.SetOutput(stderr)
	category := flags.String("category", "", "按分类筛选（ID 或中文名）")
	flags.StringVar(category, "c", "", "按分类筛选（ID 或中文名）")
	search := flags.String("search", "", "按名称/ID/标签关键词搜索")
	flags.StringVar(search, "s", "", "按名称/ID/标签关键词搜索")
	arch := flags.String("arch", "", "按 CPU 架构筛选（auto / amd64 / arm64 / arm）")
	flags.StringVar(arch, "a", "", "按 CPU 架构筛选（auto / amd64 / arm64 / arm）")
	showCategories := flags.Bool("categories", false, "列出所有应用分类及数量")
	catalogDir := flags.String("catalog-dir", "", "自定义应用目录")
	asJSON := flags.Bool("json", false, "输出 JSON")
	if err := flags.Parse(norm); err != nil {
		return 2
	}
	if flags.NArg() > 0 && *search == "" {
		*search = flags.Arg(0)
	}

	src := standalone.Source{FS: catalogfs.FS, Dir: *catalogDir}
	cat, err := src.Load()
	if err != nil {
		fmt.Fprintf(stderr, "app list: %v\n", err)
		return 1
	}

	t := newCLITheme(stdout)
	resolvedArch := standalone.NormalizeArch(*arch)
	if *showCategories {
		summaries := standalone.SummarizeCategories(cat, resolvedArch)
		if *asJSON {
			return writeJSONOutput(stdout, stderr, map[string]any{
				"catalogVersion": cat.Version,
				"arch":           resolvedArch,
				"categories":     summaries,
			})
		}
		printBrandBanner(stdout, fmt.Sprintf("应用目录分类 · v%s", cat.Version))
		fmt.Fprintln(stdout)
		fmt.Fprintf(stdout, "  %s  %s  %s  %s\n",
			t.bold(padRightDisplay("分类ID", 14)),
			t.bold(padRightDisplay("名称", 12)),
			t.bold(padRightDisplay("数量", 6)),
			t.bold("代表应用ID"),
		)
		fmt.Fprintln(stdout, "  "+t.dim(strings.Repeat("─", 66)))
		total := 0
		for _, item := range summaries {
			total += item.Count
			fmt.Fprintf(stdout, "  %s  %s  %s  %s\n",
				t.boldCyan(padRightDisplay(item.ID, 14)),
				padRightDisplay(item.Name, 12),
				t.green(padRightDisplay(strconv.Itoa(item.Count), 6)),
				t.dim(strings.Join(item.Samples, ", ")),
			)
		}
		archNote := ""
		if resolvedArch != "" {
			archNote = fmt.Sprintf("，已按架构 %s 过滤", resolvedArch)
		}
		fmt.Fprintf(stdout, "\n  %s\n", t.dim(fmt.Sprintf("共 %d 个分类、%d 个应用（目录版本 %s%s）。运行 `1nas-tools app list --category <分类ID>` 查看该分类应用。", len(summaries), total, cat.Version, archNote)))
		return 0
	}

	apps := standalone.FilterAppsWithOptions(cat, standalone.FilterOptions{
		Category: *category,
		Search:   *search,
		Arch:     resolvedArch,
	})
	if *asJSON {
		return writeJSONOutput(stdout, stderr, map[string]any{
			"catalogVersion": cat.Version,
			"arch":           resolvedArch,
			"count":          len(apps),
			"apps":           apps,
		})
	}
	if len(apps) == 0 {
		fmt.Fprintf(stdout, "%s 未找到匹配的应用。可运行 %s 查看全部分类。\n",
			t.yellow("⚠"),
			t.cyan("1nas-tools app list --categories"),
		)
		return 0
	}

	idW, nameW, catW, archW, portW := 16, 16, 10, 11, 10
	for _, app := range apps {
		if w := displayWidth(app.ID); w > idW && w <= 26 {
			idW = w
		}
		if w := displayWidth(truncateRunes(app.Name, 18)); w > nameW && w <= 20 {
			nameW = w
		}
		if w := displayWidth(app.Category); w > catW && w <= 14 {
			catW = w
		}
		if w := displayWidth(formatPortBrief(app.Ports)); w > portW && w <= 14 {
			portW = w
		}
	}

	fmt.Fprintf(stdout, "\n  %s  %s  %s  %s  %s  %s\n",
		t.bold(padRightDisplay("ID", idW)),
		t.bold(padRightDisplay("名称", nameW)),
		t.bold(padRightDisplay("分类", catW)),
		t.bold(padRightDisplay("架构", archW)),
		t.bold(padRightDisplay("默认端口", portW)),
		t.bold("简介"),
	)
	fmt.Fprintln(stdout, "  "+t.dim(strings.Repeat("─", idW+nameW+catW+archW+portW+34)))
	for _, app := range apps {
		archBrief := "通用"
		if len(app.Arch) > 0 {
			archBrief = strings.Join(app.Arch, "/")
		}
		fmt.Fprintf(stdout, "  %s  %s  %s  %s  %s  %s\n",
			t.boldCyan(padRightDisplay(app.ID, idW)),
			padRightDisplay(truncateRunes(app.Name, 18), nameW),
			t.dim(padRightDisplay(app.Category, catW)),
			t.dim(padRightDisplay(archBrief, archW)),
			t.green(padRightDisplay(formatPortBrief(app.Ports), portW)),
			t.dim(truncateRunes(app.Description, 34)),
		)
	}
	archNote := ""
	if resolvedArch != "" {
		archNote = fmt.Sprintf("，已按架构 %s 过滤", resolvedArch)
	}
	fmt.Fprintf(stdout, "\n  %s\n", t.dim(fmt.Sprintf("共 %d 个应用（目录版本 %s%s）。运行 `1nas-tools app info <ID>` 查看详情，`1nas-tools app up <ID>` 进入交互部署。", len(apps), cat.Version, archNote)))
	return 0
}

func appInfoCommand(args []string, stdout, stderr io.Writer) int {
	norm := reorderFlags(args, map[string]bool{"--catalog-dir": true})
	flags := flag.NewFlagSet("app info", flag.ContinueOnError)
	flags.SetOutput(stderr)
	catalogDir := flags.String("catalog-dir", "", "自定义应用目录")
	asJSON := flags.Bool("json", false, "输出 JSON")
	if err := flags.Parse(norm); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "app info: 用法 1nas-tools app info <应用ID>")
		return 2
	}
	src := standalone.Source{FS: catalogfs.FS, Dir: *catalogDir}
	cat, err := src.Load()
	if err != nil {
		fmt.Fprintf(stderr, "app info: %v\n", err)
		return 1
	}
	app, ok := cat.App(flags.Arg(0))
	if !ok {
		fmt.Fprintf(stderr, "app info: %v\n", standalone.FormatNotFoundError(cat, flags.Arg(0)))
		return 1
	}
	if *asJSON {
		return writeJSONOutput(stdout, stderr, app)
	}

	t := newCLITheme(stdout)
	printBrandBanner(stdout, "应用规格详情")
	fmt.Fprintln(stdout)
	t.cardTop(stdout, fmt.Sprintf("%s (%s)  v%s", app.Name, app.ID, app.Version))
	t.cardLine(stdout, "%s %s   %s %s   %s %d MB",
		t.dim("分类:"), t.badgeMuted(app.Category),
		t.dim("架构:"), strings.Join(app.Arch, ", "),
		t.dim("最低内存:"), app.MinMemoryMB,
	)
	if app.Source != "" {
		t.cardLine(stdout, "%s %s", t.dim("上游:"), t.url(app.Source))
	}
	t.cardWrappedText(stdout, t.dim("简介: "), "      ", app.Description, nil, cardBodyWidth-6)

	if len(app.Ports) > 0 {
		t.cardDivider(stdout, "端口")
		keys := sortedMapKeys(app.Ports)
		for i, key := range keys {
			p := app.Ports[key]
			flagNote := ""
			if p.Fixed {
				flagNote = " " + t.badgeWarn("固定")
			}
			t.cardLine(stdout, "%s%s 默认 %s %s%s",
				t.treeBranch(i == len(keys)-1),
				padRightDisplay(key, 12),
				t.boldCyan(strconv.Itoa(p.Prefer)),
				t.dim(fmt.Sprintf("→ 容器 %d/%s", p.Container, p.Protocol)),
				flagNote,
			)
		}
	}
	if len(app.Mounts) > 0 {
		t.cardDivider(stdout, "挂载目录")
		keys := sortedMapKeys(app.Mounts)
		for i, key := range keys {
			m := app.Mounts[key]
			t.cardLine(stdout, "%s%s %s %s",
				t.treeBranch(i == len(keys)-1),
				padRightDisplay(key, 12),
				m.Default,
				t.dim(fmt.Sprintf("→ %s (%s)", m.Target, m.Mode)),
			)
		}
	}
	if len(app.Env) > 0 {
		t.cardDivider(stdout, "环境变量")
		keys := sortedMapKeys(app.Env)
		for i, key := range keys {
			e := app.Env[key]
			tag := ""
			if e.Secret {
				tag = " " + t.badgeInfo("自动生成密钥")
			} else if e.Required {
				tag = " " + t.badgeWarn("必填")
			} else if e.Default != nil && fmt.Sprint(e.Default) != "" {
				tag = t.dim(fmt.Sprintf(" (默认: %v)", e.Default))
			}
			desc := ""
			if e.Description != "" {
				desc = t.dim(" — " + e.Description)
			}
			t.cardLine(stdout, "%s%s%s%s", t.treeBranch(i == len(keys)-1), t.bold(key), tag, desc)
		}
	}
	if len(app.Risks) > 0 {
		t.cardDivider(stdout, "风险提示")
		for _, r := range app.Risks {
			badge := t.badgeWarn(r.ID)
			if strings.EqualFold(r.Level, "danger") {
				badge = t.badgeErr(r.ID)
			}
			t.cardLine(stdout, "%s %s %s", t.yellow("⚠"), badge, r.Message)
		}
	}
	t.cardDivider(stdout, "部署示例")
	t.cardLine(stdout, "%s  %s",
		t.boldCyan(fmt.Sprintf("1nas-tools app up %s", app.ID)),
		t.dim("# 进入总览菜单交互确认/修改端口与目录"),
	)
	t.cardLine(stdout, "%s  %s",
		t.cyan(fmt.Sprintf("1nas-tools app up %s --dir ./%s -y", app.ID, app.ID)),
		t.dim("# 跳过交互直接部署"),
	)
	t.cardLine(stdout, "%s  %s",
		t.cyan(fmt.Sprintf("1nas-tools app render %s --dir ./%s", app.ID, app.ID)),
		t.dim("# 仅导出 compose.yaml 与 .env"),
	)
	t.cardBottom(stdout)
	return 0
}

type commonAppFlags struct {
	dir            string
	name           string
	dataRoot       string
	storageRoot    string
	bind           string
	tz             string
	puid           int
	pgid           int
	ports          stringList
	mounts         stringList
	envs           stringList
	autoPort       bool
	noPortCheck    bool
	noPull         bool
	noMirror       bool
	overwrite      bool
	yes            bool
	acceptRisks    bool
	interactive    bool
	nonInteractive bool
	catalogDir     string
	asJSON         bool
}

var valueTakingFlags = map[string]bool{
	"--dir": true, "-d": true,
	"--name": true, "-n": true,
	"--data-root":    true,
	"--storage-root": true,
	"--bind":         true,
	"--tz":           true,
	"--puid":         true,
	"--pgid":         true,
	"--port":         true, "-p": true,
	"--mount": true, "-m": true,
	"--env": true, "-e": true,
	"--catalog-dir": true,
}

func bindCommonAppFlags(fs *flag.FlagSet, cfg *commonAppFlags, defaultAutoPort, defaultNoPortCheck bool) {
	fs.StringVar(&cfg.dir, "dir", "", "项目目录")
	fs.StringVar(&cfg.dir, "d", "", "项目目录")
	fs.StringVar(&cfg.name, "name", "", "容器与项目名称")
	fs.StringVar(&cfg.name, "n", "", "容器与项目名称")
	fs.StringVar(&cfg.dataRoot, "data-root", "", "数据根目录")
	fs.StringVar(&cfg.storageRoot, "storage-root", "", "共享存储根目录")
	fs.StringVar(&cfg.bind, "bind", "0.0.0.0", "端口绑定 IP")
	fs.StringVar(&cfg.tz, "tz", "", "容器时区")
	fs.IntVar(&cfg.puid, "puid", 0, "运行 UID")
	fs.IntVar(&cfg.pgid, "pgid", 0, "运行 GID")
	fs.Var(&cfg.ports, "port", "覆盖端口（名称=宿主机端口，可重复）")
	fs.Var(&cfg.ports, "p", "覆盖端口（名称=宿主机端口，可重复）")
	fs.Var(&cfg.mounts, "mount", "覆盖挂载（名称=宿主机路径，可重复）")
	fs.Var(&cfg.mounts, "m", "覆盖挂载（名称=宿主机路径，可重复）")
	fs.Var(&cfg.envs, "env", "覆盖环境变量（KEY=VALUE，可重复）")
	fs.Var(&cfg.envs, "e", "覆盖环境变量（KEY=VALUE，可重复）")
	fs.BoolVar(&cfg.autoPort, "auto-port", defaultAutoPort, "端口冲突时自动顺延")
	fs.BoolVar(&cfg.noPortCheck, "no-port-check", defaultNoPortCheck, "跳过宿主机端口检测")
	fs.BoolVar(&cfg.noPull, "no-pull", false, "跳过单独镜像拉取")
	fs.BoolVar(&cfg.noMirror, "no-mirror", false, "禁用镜像加速回退")
	fs.BoolVar(&cfg.overwrite, "overwrite", false, "允许覆盖已有 compose.yaml")
	fs.BoolVar(&cfg.yes, "y", false, "跳过交互引导并确认高权限风险")
	fs.BoolVar(&cfg.yes, "yes", false, "跳过交互引导并确认高权限风险")
	fs.BoolVar(&cfg.acceptRisks, "accept-risks", false, "确认高权限风险")
	fs.BoolVar(&cfg.interactive, "i", false, "进入交互式配置引导菜单")
	fs.BoolVar(&cfg.interactive, "interactive", false, "进入交互式配置引导菜单")
	fs.BoolVar(&cfg.nonInteractive, "non-interactive", false, "关闭交互引导，直接按参数与默认值执行")
	fs.StringVar(&cfg.catalogDir, "catalog-dir", "", "自定义应用目录")
	fs.BoolVar(&cfg.asJSON, "json", false, "输出 JSON")
}

func flagWasSet(fs *flag.FlagSet, names ...string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		for _, n := range names {
			if f.Name == n {
				set = true
				return
			}
		}
	})
	return set
}

func buildStandaloneOptions(appID string, cfg commonAppFlags) (standalone.Options, error) {
	portMap, err := parsePortFlags(cfg.ports)
	if err != nil {
		return standalone.Options{}, err
	}
	mountMap, err := parseKVFlags(cfg.mounts, "--mount")
	if err != nil {
		return standalone.Options{}, err
	}
	for k, v := range mountMap {
		if expanded, err := expandUserPath(v); err == nil {
			mountMap[k] = expanded
		} else {
			return standalone.Options{}, err
		}
	}
	envMap, err := parseKVFlags(cfg.envs, "--env")
	if err != nil {
		return standalone.Options{}, err
	}
	dir := cfg.dir
	if strings.TrimSpace(dir) != "" {
		dir, err = expandUserPath(dir)
		if err != nil {
			return standalone.Options{}, err
		}
	}
	dataRoot := cfg.dataRoot
	if strings.TrimSpace(dataRoot) != "" {
		dataRoot, err = expandUserPath(dataRoot)
		if err != nil {
			return standalone.Options{}, err
		}
	}
	storageRoot := cfg.storageRoot
	if strings.TrimSpace(storageRoot) != "" {
		storageRoot, err = expandUserPath(storageRoot)
		if err != nil {
			return standalone.Options{}, err
		}
	}
	return standalone.Options{
		AppID:         appID,
		Name:          cfg.name,
		Dir:           dir,
		DataRoot:      dataRoot,
		StorageRoot:   storageRoot,
		HostIP:        cfg.bind,
		PUID:          cfg.puid,
		PGID:          cfg.pgid,
		TZ:            cfg.tz,
		Ports:         portMap,
		Mounts:        mountMap,
		Env:           envMap,
		AutoPort:      cfg.autoPort,
		SkipPortCheck: cfg.noPortCheck,
		AcceptRisks:   cfg.acceptRisks || cfg.yes,
		Overwrite:     cfg.overwrite,
		Pull:          !cfg.noPull,
	}, nil
}

func appRenderCommand(args []string, stdout, stderr io.Writer) int {
	norm := reorderFlags(args, valueTakingFlags)
	flags := flag.NewFlagSet("app render", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var cfg commonAppFlags
	bindCommonAppFlags(flags, &cfg, false, true)
	if err := flags.Parse(norm); err != nil {
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	src := standalone.Source{FS: catalogfs.FS, Dir: cfg.catalogDir}

	if cfg.interactive && !cfg.asJSON && !cfg.nonInteractive {
		if flags.NArg() > 1 {
			fmt.Fprintln(stderr, "app render: 用法 1nas-tools app render [<应用ID>] [选项]")
			return 2
		}
		inReader, cleanup, isTTY := appOpenInteractiveInput(true)
		defer cleanup()
		if !isTTY {
			fmt.Fprintln(stderr, "app render: 当前无可用交互终端（TTY），无法进入引导模式；请直接在终端中运行，或使用命令行参数导出。")
			return 1
		}
		cat, err := src.Load()
		if err != nil {
			fmt.Fprintf(stderr, "app render: %v\n", err)
			return 1
		}
		reader := bufio.NewReader(inReader)
		appID := ""
		if flags.NArg() == 0 {
			var ok bool
			appID, ok = promptAppSelection(cat, reader, stderr)
			if !ok {
				return 1
			}
		} else {
			appID = flags.Arg(0)
		}
		app, exists := cat.App(appID)
		if !exists {
			fmt.Fprintf(stderr, "app render: %v\n", standalone.FormatNotFoundError(cat, appID))
			return 1
		}
		opts, err := buildStandaloneOptions(app.ID, cfg)
		if err != nil {
			fmt.Fprintf(stderr, "app render: %v\n", err)
			return 2
		}
		// Interactive render enables port check by default unless user explicitly skipped it.
		if !flagWasSet(flags, "no-port-check") {
			opts.SkipPortCheck = false
		}
		if !flagWasSet(flags, "auto-port") {
			opts.AutoPort = true
		}
		outcome, err := runAppWizard(ctx, src, &app, opts, flagWasSet(flags, "bind"), true, reader, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "app render: %v\n", err)
			return 1
		}
		switch outcome.Action {
		case wizardActionCancel:
			return 1
		case wizardActionDeploy:
			return executeStandaloneDeploy(ctx, outcome.Result, outcome.Opts, cfg, true, stdout, stderr)
		default:
			return writeRenderedProject(outcome.Result, outcome.Opts, cfg.asJSON, true, stdout, stderr)
		}
	}

	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "app render: 用法 1nas-tools app render <应用ID> [选项]")
		return 2
	}
	opts, err := buildStandaloneOptions(flags.Arg(0), cfg)
	if err != nil {
		fmt.Fprintf(stderr, "app render: %v\n", err)
		return 2
	}

	res, err := standalone.Prepare(ctx, src, opts)
	if err != nil {
		fmt.Fprintf(stderr, "app render: %v\n", err)
		return 1
	}

	writeToDisk := strings.TrimSpace(cfg.dir) != ""
	if writeToDisk {
		return writeRenderedProject(res, opts, cfg.asJSON, false, stdout, stderr)
	}

	if cfg.asJSON {
		return writeJSONOutput(stdout, stderr, res)
	}
	fmt.Fprint(stdout, res.Plan.Compose)
	if !strings.HasSuffix(res.Plan.Compose, "\n") {
		fmt.Fprintln(stdout)
	}
	if len(res.Plan.Env) > 0 {
		fmt.Fprintln(stderr, "# 提示：该应用包含 .env 变量，传入 --dir <目录> 可自动一并生成 compose.yaml 与 .env：")
		fmt.Fprint(stderr, standalone.FormatEnvFile(res.Plan.Env))
	}
	return 0
}

func appUpCommand(args []string, stdout, stderr io.Writer) int {
	norm := reorderFlags(args, valueTakingFlags)
	flags := flag.NewFlagSet("app up", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var cfg commonAppFlags
	bindCommonAppFlags(flags, &cfg, true, false)
	if err := flags.Parse(norm); err != nil {
		return 2
	}
	if flags.NArg() > 1 {
		fmt.Fprintln(stderr, "app up: 用法 1nas-tools app up [<应用ID>] [选项]")
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	src := standalone.Source{FS: catalogfs.FS, Dir: cfg.catalogDir}

	wantInteractive := !cfg.asJSON && !cfg.yes && !cfg.nonInteractive
	if wantInteractive || cfg.interactive {
		inReader, cleanup, isTTY := appOpenInteractiveInput(cfg.interactive)
		defer cleanup()
		if cfg.interactive && !isTTY {
			fmt.Fprintln(stderr, "app up: 当前无可用交互终端（TTY），无法进入引导模式；请直接在终端中运行，或使用命令行参数并添加 -y 非交互部署。")
			return 1
		}
		if isTTY && wantInteractive {
			cat, err := src.Load()
			if err != nil {
				fmt.Fprintf(stderr, "app up: %v\n", err)
				return 1
			}
			reader := bufio.NewReader(inReader)
			appID := ""
			if flags.NArg() == 0 {
				var ok bool
				appID, ok = promptAppSelection(cat, reader, stderr)
				if !ok {
					return 1
				}
			} else {
				appID = flags.Arg(0)
			}
			app, exists := cat.App(appID)
			if !exists {
				fmt.Fprintf(stderr, "app up: %v\n", standalone.FormatNotFoundError(cat, appID))
				return 1
			}
			opts, err := buildStandaloneOptions(app.ID, cfg)
			if err != nil {
				fmt.Fprintf(stderr, "app up: %v\n", err)
				return 2
			}
			outcome, err := runAppWizard(ctx, src, &app, opts, flagWasSet(flags, "bind"), false, reader, stderr)
			if err != nil {
				fmt.Fprintf(stderr, "app up: %v\n", err)
				return 1
			}
			switch outcome.Action {
			case wizardActionCancel:
				return 1
			case wizardActionRender:
				return writeRenderedProject(outcome.Result, outcome.Opts, false, true, stdout, stderr)
			default:
				return executeStandaloneDeploy(ctx, outcome.Result, outcome.Opts, cfg, true, stdout, stderr)
			}
		}
	}

	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "app up: 用法 1nas-tools app up <应用ID> [选项]")
		return 2
	}
	opts, err := buildStandaloneOptions(flags.Arg(0), cfg)
	if err != nil {
		fmt.Fprintf(stderr, "app up: %v\n", err)
		return 2
	}

	opts.RequireRiskAcceptance = true
	res, err := standalone.Prepare(ctx, src, opts)
	var riskErr *standalone.RisksRequiredError
	if errors.As(err, &riskErr) {
		t := newCLITheme(stderr)
		fmt.Fprintf(stderr, "%s 应用 %s 包含以下高权限风险声明：\n", t.boldYellow("⚠"), t.bold(riskErr.AppID))
		for _, r := range riskErr.Risks {
			fmt.Fprintf(stderr, "  %s %s\n", t.badgeWarn(r.ID), r.Message)
		}
		if cfg.nonInteractive || !isInteractiveStdin(appStdin) {
			fmt.Fprintf(stderr, "%s\n", t.dim("非交互终端下需显式确认，请添加 -y 或 --accept-risks 后重试。"))
			return 1
		}
		fmt.Fprint(stderr, "是否确认上述风险并继续部署？[y/N]: ")
		reader := bufio.NewReader(appStdin)
		answer, _ := reader.ReadString('\n')
		answer = strings.ToLower(strings.TrimSpace(answer))
		if answer != "y" && answer != "yes" {
			fmt.Fprintln(stderr, "已取消部署。")
			return 1
		}
		opts.AcceptRisks = true
		res, err = standalone.Prepare(ctx, src, opts)
	}
	if err != nil {
		fmt.Fprintf(stderr, "app up: %v\n", err)
		return 1
	}

	return executeStandaloneDeploy(ctx, res, opts, cfg, false, stdout, stderr)
}

func writeRenderedProject(res *standalone.Result, opts standalone.Options, asJSON bool, fromWizard bool, stdout, stderr io.Writer) int {
	puid, pgid := resolveEffectiveUIDGID(opts.PUID, opts.PGID)
	if err := standalone.WriteProject(res, opts.Overwrite, puid, pgid); err != nil {
		fmt.Fprintf(stderr, "app render: %v\n", err)
		return 1
	}
	if asJSON {
		return writeJSONOutput(stdout, stderr, res)
	}
	t := newCLITheme(stdout)
	if fromWizard {
		t.clearScreen(stdout)
		printBrandBanner(stdout, "导出完成")
	}
	fmt.Fprintln(stdout)
	t.cardTopOK(stdout, fmt.Sprintf("已导出 %s (%s)", res.App.Name, res.App.ID))
	t.cardLine(stdout, "%s  %s", t.dim("Compose "), res.ComposePath)
	t.cardLine(stdout, "%s  %s", t.dim("环境文件"), res.EnvPath)
	printPostInfoCard(stdout, t, res, false)
	t.cardDivider(stdout, "手动启动")
	t.cardLine(stdout, "%s", t.boldCyan(fmt.Sprintf("docker compose -p %s -f %s up -d", res.ProjectName, res.ComposePath)))
	printLocalReuseHintCard(stdout, t, res.App.ID)
	t.cardBottom(stdout)
	return 0
}

func executeStandaloneDeploy(ctx context.Context, res *standalone.Result, opts standalone.Options, cfg commonAppFlags, fromWizard bool, stdout, stderr io.Writer) int {
	secretValues := make([]string, 0, len(res.GeneratedSecrets))
	for _, v := range res.GeneratedSecrets {
		secretValues = append(secretValues, v)
	}
	progress := newDeployProgress(stderr)
	exec, err := newStandaloneExecutor(!cfg.noMirror, secretValues, progress)
	if err != nil {
		fmt.Fprintf(stderr, "app up: 初始化 Docker Compose 失败：%v\n", err)
		return 1
	}

	errTheme := newCLITheme(stderr)
	if !cfg.asJSON {
		if fromWizard {
			errTheme.clearScreen(stderr)
		}
		printBrandBanner(stderr, "正在部署应用")
		fmt.Fprintln(stderr)
		errTheme.cardTop(stderr, fmt.Sprintf("正在部署 · %s (%s)", res.App.Name, res.App.ID))
		errTheme.cardLine(stderr, "%s  %s", errTheme.dim("目标目录"), res.Dir)
		errTheme.cardDivider(stderr, "")
	}
	opts.OnStep = progress.OnStep
	if err := standalone.Apply(ctx, exec, res, opts); err != nil {
		if !cfg.asJSON {
			errTheme.cardBottom(stderr)
		}
		fmt.Fprintf(stderr, "\n%s%s app up: %v\n", uiMargin, errTheme.boldRed("✗"), err)
		return 1
	}
	if !cfg.asJSON {
		errTheme.cardBottom(stderr)
	}

	if cfg.asJSON {
		return writeJSONOutput(stdout, stderr, res)
	}

	t := newCLITheme(stdout)
	if fromWizard {
		t.clearScreen(stdout)
		printBrandBanner(stdout, "部署完成")
	}
	fmt.Fprintln(stdout)
	t.cardTopOK(stdout, fmt.Sprintf("%s (%s) 已启动完成", res.App.Name, res.App.ID))
	t.cardLine(stdout, "%s  %s", t.dim("项目目录"), res.Dir)
	printPostInfoCard(stdout, t, res, true)
	t.cardDivider(stdout, "常用命令")
	t.cardLine(stdout, "%s  %s", t.dim("状态"), t.cyan(fmt.Sprintf("docker compose -p %s -f %s ps", res.ProjectName, res.ComposePath)))
	t.cardLine(stdout, "%s  %s", t.dim("日志"), t.cyan(fmt.Sprintf("docker compose -p %s -f %s logs -f", res.ProjectName, res.ComposePath)))
	t.cardLine(stdout, "%s  %s", t.dim("停止"), t.cyan(fmt.Sprintf("docker compose -p %s -f %s down", res.ProjectName, res.ComposePath)))
	printLocalReuseHintCard(stdout, t, res.App.ID)
	t.cardBottom(stdout)
	return 0
}

func resolveEffectiveUIDGID(puid, pgid int) (int, int) {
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
	return puid, pgid
}

func printLocalReuseHintCard(w io.Writer, t cliTheme, appID string) {
	if os.Getenv("NAS_TOOLS_APP_SH") != "1" {
		return
	}
	binPath := strings.TrimSpace(os.Getenv("NAS_TOOLS_BIN_PATH"))
	cached := os.Getenv("NAS_TOOLS_BIN_CACHED") == "1"
	if cached && binPath != "" {
		t.cardDivider(w, "本地快捷命令（无需再通过 curl 拉取脚本）")
		if filepath.Dir(binPath) == "/usr/local/bin" || filepath.Dir(binPath) == "/opt/homebrew/bin" || filepath.Dir(binPath) == "/usr/bin" {
			t.cardLine(w, "%s  %s", t.dim("直接运行"), t.boldCyan(fmt.Sprintf("1nas-tools app up %s", appID)))
			return
		}
		t.cardLine(w, "%s  %s", t.dim("直接运行"), t.boldCyan(fmt.Sprintf("%s app up %s", binPath, appID)))
		t.cardLine(w, "%s  %s", t.dim("全局软链"), t.dim(fmt.Sprintf("ln -sf %s /usr/local/bin/1nas-tools", binPath)))
		return
	}
	t.cardDivider(w, "提示")
	t.cardLine(w, "%s", t.dim("通过 app.sh 添加 --cache 可将二进制缓存到本地，下次部署无需重复从 GitHub 下载。"))
}

func appDownCommand(args []string, stdout, stderr io.Writer) int {
	norm := reorderFlags(args, map[string]bool{
		"--dir": true, "-d": true,
		"--name": true, "-n": true,
	})
	flags := flag.NewFlagSet("app down", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "项目目录")
	flags.StringVar(dir, "d", "", "项目目录")
	name := flags.String("name", "", "Compose 项目名（默认取目录名）")
	flags.StringVar(name, "n", "", "Compose 项目名")
	removeFiles := flags.Bool("remove-files", false, "同时删除 compose.yaml 与 .env（保留应用数据目录）")
	if err := flags.Parse(norm); err != nil {
		return 2
	}
	targetDir := strings.TrimSpace(*dir)
	if targetDir == "" && flags.NArg() > 0 {
		targetDir = flags.Arg(0)
	}
	if targetDir == "" {
		targetDir = "."
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	exec, err := newStandaloneExecutor(false, nil, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "app down: 初始化 Docker Compose 失败：%v\n", err)
		return 1
	}
	if err := standalone.Down(ctx, exec, targetDir, *name, *removeFiles); err != nil {
		fmt.Fprintf(stderr, "app down: %v\n", err)
		return 1
	}
	absDir, _ := filepath.Abs(targetDir)
	t := newCLITheme(stdout)
	fmt.Fprintf(stdout, "%s 已停止并移除项目容器 %s\n",
		t.boldGreen("✓"),
		t.dim(fmt.Sprintf("（目录：%s，应用数据目录已保留）", absDir)),
	)
	return 0
}

func printPostInfoCard(w io.Writer, t cliTheme, res *standalone.Result, started bool) {
	if len(res.PortAdjustments) > 0 {
		t.cardDivider(w, "端口自动顺延")
		for i, adj := range res.PortAdjustments {
			t.cardLine(w, "%s%s: %s → %s/%s %s",
				t.treeBranch(i == len(res.PortAdjustments)-1),
				adj.Name,
				t.dim(strconv.Itoa(adj.Preferred)),
				t.boldYellow(strconv.Itoa(adj.Allocated)),
				adj.Protocol,
				t.dim("（原端口已占用）"),
			)
		}
	}
	if len(res.AccessURLs) > 0 {
		label := "访问地址"
		if !started {
			label = "预计访问"
		}
		for i, u := range res.AccessURLs {
			if i == 0 {
				t.cardLine(w, "%s  %s", t.dim(label), t.url(u))
			} else {
				t.cardLine(w, "          %s", t.url(u))
			}
		}
	}
	var bindMounts []struct{ Name, HostPath, Target, Mode string }
	for _, m := range res.Plan.Mounts {
		if m.HostPath != "" {
			bindMounts = append(bindMounts, struct{ Name, HostPath, Target, Mode string }{m.Name, m.HostPath, m.Target, m.Mode})
		}
	}
	if len(bindMounts) > 0 {
		t.cardDivider(w, "数据挂载")
		for i, m := range bindMounts {
			t.cardLine(w, "%s%s %s %s",
				t.treeBranch(i == len(bindMounts)-1),
				padRightDisplay(m.Name, 12),
				m.HostPath,
				t.dim(fmt.Sprintf("→ %s (%s)", m.Target, m.Mode)),
			)
		}
	}
	if len(res.GeneratedSecrets) > 0 {
		t.cardDivider(w, "自动生成的初始凭据（已写入 .env，权限 0600，请妥善保存）")
		keys := make([]string, 0, len(res.GeneratedSecrets))
		for k := range res.GeneratedSecrets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			t.cardLine(w, "%s%s = %s",
				t.treeBranch(i == len(keys)-1),
				t.bold(k),
				t.boldYellow(res.GeneratedSecrets[k]),
			)
		}
	}
	if len(res.Warnings) > 0 {
		t.cardDivider(w, "提示")
		for _, warn := range res.Warnings {
			t.cardLine(w, "%s %s", t.yellow("⚠"), warn)
		}
	}
}

func parsePortFlags(items []string) (map[string]int, error) {
	out := map[string]int{}
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("--port 参数格式应为 <端口名>=<宿主机端口>，收到 %q", item)
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("--port %s 的端口号 %q 不合法（范围 1-65535）", k, v)
		}
		out[k] = n
	}
	return out, nil
}

func parseKVFlags(items []string, flagName string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("%s 参数格式应为 KEY=VALUE，收到 %q", flagName, item)
		}
		out[k] = v
	}
	return out, nil
}

// reorderFlags moves flag tokens ahead of positional args so users can write
// either `app up jellyfin --dir ./jf -y` or `app up --dir ./jf -y jellyfin`.
func reorderFlags(args []string, takesValue map[string]bool) []string {
	var flagsOut []string
	var posOut []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posOut = append(posOut, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flagsOut = append(flagsOut, arg)
			if !strings.Contains(arg, "=") && takesValue[arg] && i+1 < len(args) {
				i++
				flagsOut = append(flagsOut, args[i])
			}
			continue
		}
		posOut = append(posOut, arg)
	}
	return append(flagsOut, posOut...)
}

func isInteractiveStdin(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil || (info.Mode()&os.ModeCharDevice) == 0 {
		return false
	}
	if devNull, err := os.Stat(os.DevNull); err == nil && os.SameFile(info, devNull) {
		return false
	}
	return true
}

func writeJSONOutput(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "编码 JSON 失败：%v\n", err)
		return 1
	}
	return 0
}

func formatPortBrief(ports map[string]catalog.Port) string {
	if len(ports) == 0 {
		return "-"
	}
	keys := sortedMapKeys(ports)
	var shown []string
	for _, k := range keys {
		p := ports[k]
		if p.Show && p.Prefer > 0 {
			shown = append(shown, strconv.Itoa(p.Prefer))
		}
	}
	if len(shown) == 0 {
		for _, k := range keys {
			if ports[k].Prefer > 0 {
				shown = append(shown, strconv.Itoa(ports[k].Prefer))
				break
			}
		}
	}
	if len(shown) == 0 {
		return "-"
	}
	return strings.Join(shown, ",")
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max-1]) + "…"
}
