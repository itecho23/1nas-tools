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
	"text/tabwriter"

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
                        仅渲染标准 compose.yaml（不启动容器）；传入 --dir 时同时写入 .env
  1nas-tools app up <应用ID> [选项]     (别名: install)
                        独立部署并启动指定 Docker 应用（不安装面板、不建数据库）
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
  --accept-risks, -y     确认高权限风险并跳过交互询问
  --catalog-dir <目录>   使用外部应用目录替代二进制内嵌目录
  --json                 以 JSON 格式输出结果

示例:
  1nas-tools app list --categories
  1nas-tools app list --arch auto --category media
  1nas-tools app list --search jellyfin
  1nas-tools app info gitea
  1nas-tools app render jellyfin --dir ./jellyfin --port web=8096
  1nas-tools app up memos --dir /srv/memos
  1nas-tools app up dozzle --dir /srv/dozzle -y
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
	shellExec, err := compose.NewShellExecutor(compose.ShellOptions{
		ExtraEnv: extraEnv,
		Logf: func(level, line string) {
			if level == "debug" {
				return
			}
			fmt.Fprintf(stderr, "  [%s] %s\n", level, line)
		},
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
		fmt.Fprint(stdout, appUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "app: 未知子命令 %q\n\n%s", sub, appUsage)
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
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "分类ID\t名称\t数量\t代表应用ID")
		total := 0
		for _, item := range summaries {
			total += item.Count
			fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", item.ID, item.Name, item.Count, strings.Join(item.Samples, ", "))
		}
		_ = tw.Flush()
		archNote := ""
		if resolvedArch != "" {
			archNote = fmt.Sprintf("，已按架构 %s 过滤", resolvedArch)
		}
		fmt.Fprintf(stdout, "\n共 %d 个分类、%d 个应用（目录版本 %s%s）。使用 `1nas-tools app list --category <分类ID>` 查看该分类应用。\n", len(summaries), total, cat.Version, archNote)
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
		fmt.Fprintln(stdout, "未找到匹配的应用。可运行 `1nas-tools app list --categories` 查看全部分类。")
		return 0
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\t名称\t分类\t架构\t默认端口\t简介")
	for _, app := range apps {
		archBrief := "通用"
		if len(app.Arch) > 0 {
			archBrief = strings.Join(app.Arch, "/")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			app.ID, app.Name, app.Category, archBrief, formatPortBrief(app.Ports), truncateRunes(app.Description, 40))
	}
	_ = tw.Flush()
	archNote := ""
	if resolvedArch != "" {
		archNote = fmt.Sprintf("，已按架构 %s 过滤", resolvedArch)
	}
	fmt.Fprintf(stdout, "\n共 %d 个应用（目录版本 %s%s）。使用 `1nas-tools app info <ID>` 查看详情，`1nas-tools app up <ID>` 直接部署。\n", len(apps), cat.Version, archNote)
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

	fmt.Fprintf(stdout, "%s (%s)  v%s\n", app.Name, app.ID, app.Version)
	fmt.Fprintf(stdout, "分类: %s  |  架构: %s  |  最低内存: %d MB\n", app.Category, strings.Join(app.Arch, ", "), app.MinMemoryMB)
	if app.Source != "" {
		fmt.Fprintf(stdout, "上游: %s\n", app.Source)
	}
	fmt.Fprintf(stdout, "简介: %s\n", app.Description)

	if len(app.Ports) > 0 {
		fmt.Fprintln(stdout, "\n端口:")
		for _, key := range sortedMapKeys(app.Ports) {
			p := app.Ports[key]
			flagNote := ""
			if p.Fixed {
				flagNote = " (固定)"
			}
			fmt.Fprintf(stdout, "  - %-12s 默认 %d -> 容器 %d/%s%s\n", key, p.Prefer, p.Container, p.Protocol, flagNote)
		}
	}
	if len(app.Mounts) > 0 {
		fmt.Fprintln(stdout, "\n挂载目录:")
		for _, key := range sortedMapKeys(app.Mounts) {
			m := app.Mounts[key]
			fmt.Fprintf(stdout, "  - %-12s %s -> %s (%s)\n", key, m.Default, m.Target, m.Mode)
		}
	}
	if len(app.Env) > 0 {
		fmt.Fprintln(stdout, "\n环境变量:")
		for _, key := range sortedMapKeys(app.Env) {
			e := app.Env[key]
			tag := ""
			if e.Secret {
				tag = " [自动生成密钥]"
			} else if e.Required {
				tag = " [必填]"
			} else if e.Default != nil && fmt.Sprint(e.Default) != "" {
				tag = fmt.Sprintf(" (默认: %v)", e.Default)
			}
			desc := e.Description
			if desc != "" {
				desc = " — " + desc
			}
			fmt.Fprintf(stdout, "  - %s%s%s\n", key, tag, desc)
		}
	}
	if len(app.Risks) > 0 {
		fmt.Fprintln(stdout, "\n高权限风险提示:")
		for _, r := range app.Risks {
			fmt.Fprintf(stdout, "  ! [%s] %s\n", r.ID, r.Message)
		}
		fmt.Fprintf(stdout, "\n直接部署示例:\n  1nas-tools app up %s --dir ./%s -y\n  1nas-tools app render %s --dir ./%s\n", app.ID, app.ID, app.ID, app.ID)
	} else {
		fmt.Fprintf(stdout, "\n直接部署示例:\n  1nas-tools app up %s --dir ./%s\n  1nas-tools app render %s --dir ./%s\n", app.ID, app.ID, app.ID, app.ID)
	}
	return 0
}

type commonAppFlags struct {
	dir         string
	name        string
	dataRoot    string
	storageRoot string
	bind        string
	tz          string
	puid        int
	pgid        int
	ports       stringList
	mounts      stringList
	envs        stringList
	autoPort    bool
	noPortCheck bool
	noPull      bool
	noMirror    bool
	overwrite   bool
	acceptRisks bool
	catalogDir  string
	asJSON      bool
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
	fs.BoolVar(&cfg.acceptRisks, "accept-risks", false, "确认高权限风险")
	fs.BoolVar(&cfg.acceptRisks, "y", false, "确认高权限风险")
	fs.StringVar(&cfg.catalogDir, "catalog-dir", "", "自定义应用目录")
	fs.BoolVar(&cfg.asJSON, "json", false, "输出 JSON")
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
	envMap, err := parseKVFlags(cfg.envs, "--env")
	if err != nil {
		return standalone.Options{}, err
	}
	return standalone.Options{
		AppID:         appID,
		Name:          cfg.name,
		Dir:           cfg.dir,
		DataRoot:      cfg.dataRoot,
		StorageRoot:   cfg.storageRoot,
		HostIP:        cfg.bind,
		PUID:          cfg.puid,
		PGID:          cfg.pgid,
		TZ:            cfg.tz,
		Ports:         portMap,
		Mounts:        mountMap,
		Env:           envMap,
		AutoPort:      cfg.autoPort,
		SkipPortCheck: cfg.noPortCheck,
		AcceptRisks:   cfg.acceptRisks,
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
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "app render: 用法 1nas-tools app render <应用ID> [选项]")
		return 2
	}
	opts, err := buildStandaloneOptions(flags.Arg(0), cfg)
	if err != nil {
		fmt.Fprintf(stderr, "app render: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	src := standalone.Source{FS: catalogfs.FS, Dir: cfg.catalogDir}
	res, err := standalone.Prepare(ctx, src, opts)
	if err != nil {
		fmt.Fprintf(stderr, "app render: %v\n", err)
		return 1
	}

	writeToDisk := strings.TrimSpace(cfg.dir) != ""
	if writeToDisk {
		if err := standalone.WriteProject(res, cfg.overwrite, opts.PUID, opts.PGID); err != nil {
			fmt.Fprintf(stderr, "app render: %v\n", err)
			return 1
		}
	}

	if cfg.asJSON {
		return writeJSONOutput(stdout, stderr, res)
	}
	if !writeToDisk {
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

	fmt.Fprintf(stdout, "✓ 已导出 %s (%s)\n", res.App.Name, res.App.ID)
	fmt.Fprintf(stdout, "  Compose: %s\n", res.ComposePath)
	fmt.Fprintf(stdout, "  环境文件: %s\n", res.EnvPath)
	printPostInfo(stdout, res, false)
	fmt.Fprintf(stdout, "\n手动启动命令:\n  docker compose -p %s -f %s up -d\n", res.ProjectName, res.ComposePath)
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
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "app up: 用法 1nas-tools app up <应用ID> [选项]")
		return 2
	}
	opts, err := buildStandaloneOptions(flags.Arg(0), cfg)
	if err != nil {
		fmt.Fprintf(stderr, "app up: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	src := standalone.Source{FS: catalogfs.FS, Dir: cfg.catalogDir}
	opts.RequireRiskAcceptance = true
	res, err := standalone.Prepare(ctx, src, opts)
	var riskErr *standalone.RisksRequiredError
	if errors.As(err, &riskErr) {
		fmt.Fprintf(stderr, "应用 %s 包含以下高权限风险声明：\n", riskErr.AppID)
		for _, r := range riskErr.Risks {
			fmt.Fprintf(stderr, "  ! [%s] %s\n", r.ID, r.Message)
		}
		if !isInteractiveStdin(appStdin) {
			fmt.Fprintf(stderr, "非交互终端下需显式确认，请添加 -y 或 --accept-risks 后重试。\n")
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

	secretValues := make([]string, 0, len(res.GeneratedSecrets))
	for _, v := range res.GeneratedSecrets {
		secretValues = append(secretValues, v)
	}
	exec, err := newStandaloneExecutor(!cfg.noMirror, secretValues, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "app up: 初始化 Docker Compose 失败：%v\n", err)
		return 1
	}

	fmt.Fprintf(stderr, "==> 正在部署 %s (%s) 到 %s ...\n", res.App.Name, res.App.ID, res.Dir)
	if err := standalone.Apply(ctx, exec, res, opts); err != nil {
		fmt.Fprintf(stderr, "app up: %v\n", err)
		return 1
	}

	if cfg.asJSON {
		return writeJSONOutput(stdout, stderr, res)
	}

	fmt.Fprintf(stdout, "\n✓ %s (%s) 已启动完成（独立 Docker Compose 运行，未安装 1NAS-TOOLS 面板）\n", res.App.Name, res.App.ID)
	fmt.Fprintf(stdout, "  项目目录: %s\n", res.Dir)
	printPostInfo(stdout, res, true)
	fmt.Fprintf(stdout, "\n日常管理（原生 docker compose 即可）:\n")
	fmt.Fprintf(stdout, "  查看状态: docker compose -p %s -f %s ps\n", res.ProjectName, res.ComposePath)
	fmt.Fprintf(stdout, "  查看日志: docker compose -p %s -f %s logs -f\n", res.ProjectName, res.ComposePath)
	fmt.Fprintf(stdout, "  停止移除: docker compose -p %s -f %s down\n", res.ProjectName, res.ComposePath)
	return 0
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
	fmt.Fprintf(stdout, "✓ 已停止并移除项目容器（目录：%s，应用数据目录已保留）\n", absDir)
	return 0
}

func printPostInfo(w io.Writer, res *standalone.Result, started bool) {
	if len(res.PortAdjustments) > 0 {
		fmt.Fprintln(w, "\n端口自动顺延:")
		for _, adj := range res.PortAdjustments {
			fmt.Fprintf(w, "  - %s: %d -> %d/%s（原端口已占用）\n", adj.Name, adj.Preferred, adj.Allocated, adj.Protocol)
		}
	}
	if len(res.AccessURLs) > 0 {
		label := "访问地址:"
		if !started {
			label = "预计访问地址:"
		}
		fmt.Fprintf(w, "\n%s\n", label)
		for _, u := range res.AccessURLs {
			fmt.Fprintf(w, "  - %s\n", u)
		}
	}
	if len(res.Plan.Mounts) > 0 {
		fmt.Fprintln(w, "\n数据挂载:")
		for _, m := range res.Plan.Mounts {
			if m.HostPath != "" {
				fmt.Fprintf(w, "  - %-12s %s -> %s (%s)\n", m.Name, m.HostPath, m.Target, m.Mode)
			}
		}
	}
	if len(res.GeneratedSecrets) > 0 {
		fmt.Fprintf(w, "\n自动生成的初始凭据（已写入 %s，权限 0600，请妥善保存）:\n", res.EnvPath)
		keys := make([]string, 0, len(res.GeneratedSecrets))
		for k := range res.GeneratedSecrets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(w, "  - %s = %s\n", k, res.GeneratedSecrets[k])
		}
	}
	if len(res.Warnings) > 0 {
		fmt.Fprintln(w, "\n提示:")
		for _, warn := range res.Warnings {
			fmt.Fprintf(w, "  ! %s\n", warn)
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
