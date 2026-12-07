package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/migrate"
	"github.com/itecho23/1nas-tools/internal/release"
	"github.com/itecho23/1nas-tools/internal/selfupdate"
	"github.com/itecho23/1nas-tools/internal/store"
)

// usage is printed for help and for invalid invocations. Subcommands added
// later (verify-release, self-update, data-info, migrate-paths) register in
// commands and extend this text.
const usage = `1NAS-TOOLS — 家庭 NAS 的 Docker 应用面板

用法:
  1nas-tools [serve]    启动面板（默认）
  1nas-tools app <子命令> [参数]
                        无面板独立运行目录中的 Docker 应用（list / info / render / up / down）
  1nas-tools verify-release --sums <SHA256SUMS> --sig <SHA256SUMS.sig> [--file <压缩包>]...
                        校验发布签名与文件摘要（使用内置公钥）
  1nas-tools self-update --mode native|docker --target <版本> --state <文件>
                        [--service <单元>] [--health <URL>] [--container <ID>]
                        Update_Helper 入口，由面板在进程外启动
  1nas-tools data-info --data-dir <目录>
                        以只读方式输出 panel.db 的版本、账户、实例数与上次部署方式
  1nas-tools migrate-paths --data-dir <目录> --from <旧前缀> --to <新前缀>
                        --backup <目录> [--dry-run]
                        改写 Compose 文件与应用记录中的路径前缀（需先停止 Panel）
  1nas-tools version    打印版本号
  1nas-tools help       显示本帮助

别名:
  --version, -v         等同 version
  --help, -h            等同 help

退出码:
  0  成功
  1  面板启动失败，或校验失败
  2  参数或子命令无效
`

// commandFunc implements one subcommand. args are the arguments after the
// subcommand name; stdout and stderr receive user-facing output.
type commandFunc func(args []string, stdout, stderr io.Writer) int

// commands is the subcommand table.
var commands = map[string]commandFunc{
	"serve":          serveCommand,
	"app":            appCommand,
	"verify-release": verifyReleaseCommand,
	"self-update":    selfUpdateCommand,
	"data-info":      dataInfoCommand,
	"migrate-paths":  migratePathsCommand,
	"version":        versionCommand,
	"help":           helpCommand,
}

// releaseTrustedKeys is a variable so tests can supply a keyring without
// touching the keys embedded in the binary.
var releaseTrustedKeys = signing.TrustedKeys

// aliases maps flag-style names to the canonical subcommand.
var aliases = map[string]string{
	"--version": "version",
	"-v":        "version",
	"--help":    "help",
	"-h":        "help",
}

// servePanel starts the HTTP server. It is a variable so tests can exercise
// dispatch without starting a listener.
var servePanel = run

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdout, os.Stderr))
}

// runCLI dispatches a command line and returns the process exit code. It never
// calls os.Exit, which keeps the dispatcher testable.
func runCLI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return serveCommand(nil, stdout, stderr)
	}
	name := args[0]
	rest := args[1:]
	if canonical, ok := aliases[name]; ok {
		name = canonical
	} else if strings.HasPrefix(name, "-") {
		return usageError(stderr)
	}
	command, ok := commands[name]
	if !ok {
		return usageError(stderr)
	}
	return command(rest, stdout, stderr)
}

// userFacingError is printed verbatim without the "1nas-tools:" prefix, for
// notices such as the data-version-too-new message (Requirement 16.17).
type userFacingError struct{ message string }

func (e *userFacingError) Error() string { return e.message }

func serveCommand(args []string, _ io.Writer, stderr io.Writer) int {
	if len(args) > 0 {
		return usageError(stderr)
	}
	if err := servePanel(); err != nil {
		var plain *userFacingError
		if errors.As(err, &plain) {
			fmt.Fprintln(stderr, plain.message)
		} else {
			fmt.Fprintf(stderr, "1nas-tools: %v\n", err)
		}
		return 1
	}
	return 0
}

// stringList collects a repeatable string flag such as --file.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// verifyReleaseCommand implements `1nas-tools verify-release --sums <file>
// --sig <file> [--file <archive>]...`. It verifies the detached Ed25519
// signature over SHA256SUMS with the embedded public keys, then the digest of
// every listed archive. Exit 0 on success; 1 with the reason on failure.
// --pub overrides the embedded keyring for offline verification and tests.
func verifyReleaseCommand(args []string, stdout, stderr io.Writer) int {
	fail := func(format string, values ...any) int {
		fmt.Fprintf(stderr, "verify-release: "+format+"\n", values...)
		return 1
	}

	flags := flag.NewFlagSet("verify-release", flag.ContinueOnError)
	flags.SetOutput(stderr)
	sumsPath := flags.String("sums", "", "SHA256SUMS 路径")
	sigPath := flags.String("sig", "", "SHA256SUMS.sig 路径")
	pubPath := flags.String("pub", "", "公钥文件（默认使用编译进二进制的公钥）")
	var files stringList
	flags.Var(&files, "file", "需要校验摘要的压缩包，可重复")
	if err := flags.Parse(args); err != nil {
		return 1
	}
	if flags.NArg() > 0 {
		return fail("多余的参数 %q", flags.Args())
	}
	if *sumsPath == "" || *sigPath == "" {
		return fail("必须提供 --sums 与 --sig")
	}

	sumsBytes, err := os.ReadFile(*sumsPath)
	if err != nil {
		return fail("读取摘要文件失败：%v", err)
	}
	sigBytes, err := os.ReadFile(*sigPath)
	if err != nil {
		return fail("读取签名文件失败：%v", err)
	}
	sums, err := release.ParseSums(sumsBytes)
	if err != nil {
		return fail("%v", err)
	}

	ring, err := releaseTrustedKeys()
	if err != nil {
		return fail("加载内置公钥失败：%v", err)
	}
	if *pubPath != "" {
		data, err := os.ReadFile(*pubPath)
		if err != nil {
			return fail("读取公钥失败：%v", err)
		}
		key, err := signing.ParsePublicKey(string(data))
		if err != nil {
			return fail("公钥 %s：%v", *pubPath, err)
		}
		ring = signing.Keyring{strings.TrimSuffix(filepath.Base(*pubPath), ".pub"): key}
	}

	keyID, err := release.VerifySums(sumsBytes, sigBytes, ring)
	if err != nil {
		return fail("SHA256SUMS 签名校验失败：%v", err)
	}
	for _, path := range files {
		name := filepath.Base(path)
		if err := release.VerifyFile(sums, name, path); err != nil {
			return fail("%v", err)
		}
		fmt.Fprintf(stdout, "✓ %s\n", name)
	}
	if len(files) == 0 {
		fmt.Fprintf(stdout, "✓ SHA256SUMS 签名有效（%s）\n", keyID)
	} else {
		fmt.Fprintf(stdout, "✓ SHA256SUMS 签名有效（%s），%d 个文件摘要一致\n", keyID, len(files))
	}
	return 0
}

// selfUpdateCommand implements `1nas-tools self-update --mode native|docker
// --target <版本> --state <文件> [--service <单元>] [--health <URL>]
// [--container <ID>]`, the Update_Helper entry point started by the panel.
// Exit 0 on success, 1 after a rollback, 2 when nothing changed.
func selfUpdateCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("self-update", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "", "native 或 docker")
	target := flags.String("target", "", "目标版本")
	statePath := flags.String("state", "", "更新状态文件（current.json）")
	service := flags.String("service", selfupdate.NativeServiceName, "systemd 单元名")
	healthURL := flags.String("health", "http://127.0.0.1:9080/healthz", "面板健康检查地址")
	container := flags.String("container", "", "旧 Panel 容器 ID（docker 模式）")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "self-update: 多余的参数 %q\n", flags.Args())
		return 2
	}
	if *target == "" || *statePath == "" {
		fmt.Fprintln(stderr, "self-update: 必须提供 --target 与 --state")
		return 2
	}

	switch *mode {
	case "native":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(stderr, "self-update: 定位当前二进制失败：%v\n", err)
			return 2
		}
		// The helper runs from <Install_Dir>/bin/1nas-tools.helper, so the
		// install prefix is two levels up from the executable.
		installDir := filepath.Dir(filepath.Dir(exe))
		defer selfupdate.RemoveHelperCopy(exe)

		result := selfupdate.RunNative(context.Background(), selfupdate.NativeOptions{
			StatePath:  *statePath,
			Target:     *target,
			Service:    *service,
			HealthURL:  *healthURL,
			InstallDir: installDir,
		})
		if result.Err != nil {
			fmt.Fprintf(stderr, "self-update: %v\n", result.Err)
		} else {
			fmt.Fprintf(stdout, "self-update: 已更新到 %s\n", *target)
		}
		return result.ExitCode
	case "docker":
		if strings.TrimSpace(*container) == "" {
			fmt.Fprintln(stderr, "self-update: docker 模式必须提供 --container（旧 Panel 容器 ID）")
			return 2
		}
		dockerHost := strings.TrimSpace(os.Getenv("PANEL_DOCKER_HOST"))
		if dockerHost == "" {
			dockerHost = "unix://" + selfupdate.DockerSocketPath
		}
		client, err := host.NewDockerClient(dockerHost)
		if err != nil {
			fmt.Fprintf(stderr, "self-update: 连接 Docker 失败：%v\n", err)
			return 2
		}
		return selfupdate.RunDocker(context.Background(), selfupdate.DockerOptions{
			Docker:      client,
			StatePath:   *statePath,
			ContainerID: *container,
			Target:      *target,
			Health:      selfupdate.HTTPHealthProbe(nil),
		})
	default:
		fmt.Fprintln(stderr, "self-update: --mode 必须是 native 或 docker")
		return 2
	}
}

// dataInfo mirrors the JSON printed by `data-info` (design: deployment
// migration, auxiliary commands).
type dataInfo struct {
	Schema          string `json:"schema"`
	SchemaSupported bool   `json:"schemaSupported"`
	Users           int    `json:"users"`
	Instances       int    `json:"instances"`
	LastInstallMode string `json:"lastInstallMode"`
}

// dataInfoCommand implements `data-info --data-dir <dir>`. It opens panel.db
// read-only so it also works while the target panel is running. Exit 1 when
// the database does not exist or cannot be opened.
func dataInfoCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("data-info", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dataDir := flags.String("data-dir", "", "数据目录")
	if err := flags.Parse(args); err != nil {
		return 1
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "data-info: 多余的参数 %q\n", flags.Args())
		return 1
	}
	if strings.TrimSpace(*dataDir) == "" {
		fmt.Fprintln(stderr, "data-info: 必须提供 --data-dir")
		return 1
	}
	ctx := context.Background()
	st, err := store.OpenReadOnly(datalayout.DBPath(*dataDir))
	if err != nil {
		fmt.Fprintf(stderr, "data-info: %v\n", err)
		return 1
	}
	defer st.Close()

	applied, err := st.AppliedMigrations(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "data-info: %v\n", err)
		return 1
	}
	supported, err := store.SupportedMigrations()
	if err != nil {
		fmt.Fprintf(stderr, "data-info: %v\n", err)
		return 1
	}
	ok, appliedHighest, _ := store.SchemaSupported(applied, supported)
	users, err := st.CountUsers(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "data-info: %v\n", err)
		return 1
	}
	instances, err := st.CountInstances(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "data-info: %v\n", err)
		return 1
	}
	lastMode, _, err := st.GetSetting(ctx, "install.lastMode")
	if err != nil {
		fmt.Fprintf(stderr, "data-info: %v\n", err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(dataInfo{
		Schema:          appliedHighest,
		SchemaSupported: ok,
		Users:           users,
		Instances:       instances,
		LastInstallMode: lastMode,
	}); err != nil {
		fmt.Fprintf(stderr, "data-info: 输出失败：%v\n", err)
		return 1
	}
	return 0
}

// migratePathsCommand implements `migrate-paths --data-dir <dir> --from <old>
// --to <new> --backup <dir> [--dry-run]`. Bad arguments exit 2; a locked
// database or any other failure exits 1 after restoring the previous state.
func migratePathsCommand(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("migrate-paths", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dataDir := flags.String("data-dir", "", "数据目录")
	from := flags.String("from", "", "旧路径前缀")
	to := flags.String("to", "", "新路径前缀")
	backup := flags.String("backup", "", "原文件备份目录")
	dryRun := flags.Bool("dry-run", false, "只显示将改动的条目，不写入")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	failArgs := func(format string, values ...any) int {
		fmt.Fprintf(stderr, "migrate-paths: "+format+"\n", values...)
		return 2
	}
	if flags.NArg() > 0 {
		return failArgs("多余的参数 %q", flags.Args())
	}
	if strings.TrimSpace(*dataDir) == "" || strings.TrimSpace(*from) == "" || strings.TrimSpace(*to) == "" || strings.TrimSpace(*backup) == "" {
		return failArgs("必须提供 --data-dir、--from、--to 与 --backup")
	}
	if !filepath.IsAbs(*dataDir) {
		return failArgs("--data-dir 必须是绝对路径：%q", *dataDir)
	}
	if !filepath.IsAbs(*backup) {
		return failArgs("--backup 必须是绝对路径：%q", *backup)
	}
	rule, err := migrate.NewRule(*from, *to)
	if err != nil {
		return failArgs("%v", err)
	}

	dbPath := datalayout.DBPath(*dataDir)
	if info, err := os.Stat(dbPath); err != nil || info.IsDir() {
		fmt.Fprintf(stderr, "migrate-paths: 数据库 %s 不存在或无法读取\n", dbPath)
		return 1
	}
	st, err := store.Open(dbPath)
	if err != nil {
		if isDatabaseLocked(err) {
			fmt.Fprintln(stderr, "migrate-paths: panel.db 被占用，请先停止 Panel 后重试")
		}
		fmt.Fprintf(stderr, "migrate-paths: %v\n", err)
		return 1
	}
	defer st.Close()

	result, err := migrate.Run(context.Background(), st.DB(), migrate.Options{
		DataDir:   *dataDir,
		Rule:      rule,
		BackupDir: *backup,
		DryRun:    *dryRun,
	})
	if err != nil {
		if isDatabaseLocked(err) {
			fmt.Fprintln(stderr, "migrate-paths: panel.db 被占用，请先停止 Panel 后重试")
		}
		fmt.Fprintf(stderr, "migrate-paths: %v\n", err)
		return 1
	}
	if !result.Changed {
		fmt.Fprintln(stdout, "migrate-paths: 没有需要改写的路径")
		return 0
	}
	for _, detail := range result.Details {
		fmt.Fprintln(stdout, "  "+detail)
	}
	verb := "已改写"
	if *dryRun {
		verb = "将改写"
	}
	fmt.Fprintf(stdout, "%s %s -> %s：instances=%d mounts=%d settings=%d files=%d\n",
		verb, rule.From(), rule.To(), result.Instances, result.Mounts, result.Settings, result.Files)
	if !*dryRun {
		fmt.Fprintf(stdout, "原文件已备份到 %s\n", *backup)
	}
	return 0
}

// isDatabaseLocked reports whether err is SQLite's busy/locked error.
func isDatabaseLocked(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked") ||
		strings.Contains(message, "sqlite_busy")
}

func versionCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		return usageError(stderr)
	}
	fmt.Fprintln(stdout, version)
	return 0
}

func helpCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		return usageError(stderr)
	}
	fmt.Fprint(stdout, usage)
	return 0
}

func usageError(stderr io.Writer) int {
	fmt.Fprint(stderr, usage)
	fmt.Fprintln(stderr, "无效的命令行参数，请运行 1nas-tools help 查看用法。")
	return 2
}
