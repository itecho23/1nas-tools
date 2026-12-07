// Command catalogctl maintains the application catalog: it validates packages
// (used by CI on every pull request), builds the reproducible bundle and
// index.json, signs and verifies them, and generates signing keys.
//
//	catalogctl validate [--dir catalog] [--base DIR] [--check-images] [--changed-only]
//	catalogctl docs [--dir catalog] [--out catalog/APPS.md] [--readme README.md] [--repo owner/repo] [--check]
//	catalogctl site [--dir catalog] [--out dist/site] [--repo owner/repo]
//	catalogctl next-version [--previous VERSION] [--date YYYY-MM]
//	catalogctl bundle --version VERSION [--dir catalog] [--min-panel X.Y.Z] [--out DIR]
//	catalogctl sign --index DIR/index.json            (key from $CATALOG_SIGNING_KEY or --key-file)
//	catalogctl sign --file FILE                       (alias: sign any file, e.g. release/SHA256SUMS)
//	catalogctl verify --index DIR/index.json [--pub FILE]
//	catalogctl verify --file FILE [--pub FILE]        (detached signature only, e.g. SHA256SUMS)
//	catalogctl keygen --id KEY_ID [--private-out FILE]
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/catalogtool"
	"github.com/itecho23/1nas-tools/internal/version"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "catalogctl:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("缺少子命令：validate | docs | site | next-version | bundle | sign | verify | keygen")
	}
	switch args[0] {
	case "validate":
		return cmdValidate(args[1:], stdout)
	case "docs":
		return cmdDocs(args[1:], stdout)
	case "site":
		return cmdSite(args[1:], stdout)
	case "next-version":
		return cmdNextVersion(args[1:], stdout)
	case "bundle":
		return cmdBundle(args[1:], stdout)
	case "sign":
		return cmdSign(args[1:], stdout)
	case "verify":
		return cmdVerify(args[1:], stdout)
	case "keygen":
		return cmdKeygen(args[1:], stdout, stderr)
	}
	return fmt.Errorf("未知子命令 %q", args[0])
}

func cmdValidate(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	dir := fs.String("dir", "catalog", "目录路径")
	base := fs.String("base", "", "基准目录（通常是目标分支的 catalog/），用于检查版本号是否递增")
	checkImages := fs.Bool("check-images", false, "检查镜像是否存在且发布了 app.yaml 声明的架构（需要 docker buildx）")
	changedOnly := fs.Bool("changed-only", false, "配合 --base：镜像检查只针对有改动的应用")
	if err := fs.Parse(args); err != nil {
		return err
	}
	loaded, problems := catalogtool.Validate(*dir)
	if loaded != nil {
		fmt.Fprintf(stdout, "已加载 %d 个应用（目录版本 %s）\n", loaded.Count(), loaded.Version)
	}
	changed := map[string]bool{}
	if *base != "" && loaded != nil {
		bumps, notes, err := catalogtool.CheckVersionBumps(*base, *dir)
		if err != nil {
			return err
		}
		problems = append(problems, bumps...)
		for _, note := range notes {
			fmt.Fprintln(stdout, "  ·", note)
			changed[note.App] = true
		}
		for _, bump := range bumps {
			changed[bump.App] = true
		}
	}
	if *checkImages && loaded != nil {
		var only map[string]bool
		if *changedOnly {
			only = changed
		}
		if !*changedOnly || len(only) > 0 {
			problems = append(problems, catalogtool.CheckImages(context.Background(), *dir, loaded, catalogtool.BuildxInspector{}, only)...)
		}
	}
	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintln(stdout, "✗", problem)
			// GitHub Actions annotation, shown on the pull request.
			if os.Getenv("GITHUB_ACTIONS") == "true" {
				file := filepath.ToSlash(filepath.Join(*dir, "apps", problem.App, "app.yaml"))
				if problem.App == "" {
					file = filepath.ToSlash(*dir)
				}
				fmt.Fprintf(stdout, "::error file=%s::%s\n", file, strings.ReplaceAll(problem.String(), "\n", " "))
			}
		}
		return fmt.Errorf("校验失败：%d 个问题", len(problems))
	}
	fmt.Fprintln(stdout, "✓ 校验通过")
	return nil
}

func cmdDocs(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("docs", flag.ContinueOnError)
	dir := fs.String("dir", "catalog", "目录路径")
	out := fs.String("out", "catalog/APPS.md", "完整应用清单 Markdown 输出路径")
	readme := fs.String("readme", "README.md", "同步折叠速查表的 README 路径（传空则跳过）")
	repo := fs.String("repo", catalogtool.DefaultRepo, "GitHub 仓库标识（owner/repo）")
	check := fs.Bool("check", false, "仅校验文档是否与 catalog/ 一致，不写入文件")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cat, err := catalog.LoadDir(*dir)
	if err != nil {
		return err
	}

	wantAppsMD := catalogtool.RenderAppsMarkdown(cat, *repo)
	if *check {
		gotBytes, err := os.ReadFile(*out)
		if err != nil {
			return fmt.Errorf("缺少 %s（请运行 `go run ./cmd/catalogctl docs` 生成）: %w", *out, err)
		}
		if string(gotBytes) != wantAppsMD {
			return fmt.Errorf("%s 已过时，请运行 `go run ./cmd/catalogctl docs` 重新生成", *out)
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(*out, []byte(wantAppsMD), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "已生成 %s（%d 款应用，目录版本 %s）\n", *out, cat.Count(), cat.Version)
	}

	if strings.TrimSpace(*readme) != "" {
		rawReadme, err := os.ReadFile(*readme)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", *readme, err)
		}
		block := catalogtool.RenderReadmeIndexBlock(cat, *repo)
		updated, err := catalogtool.UpdateMarkedBlock(string(rawReadme), catalogtool.ReadmeIndexStartMarker, catalogtool.ReadmeIndexEndMarker, block)
		if err != nil {
			return fmt.Errorf("更新 %s 失败: %w", *readme, err)
		}
		if *check {
			if string(rawReadme) != updated {
				return fmt.Errorf("%s 中的应用速查块已过时，请运行 `go run ./cmd/catalogctl docs` 同步", *readme)
			}
		} else {
			if err := os.WriteFile(*readme, []byte(updated), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(stdout, "已同步 %s 应用速查块（%d 款应用）\n", *readme, cat.Count())
		}
	}

	if *check {
		fmt.Fprintf(stdout, "✓ 目录文档与 catalog/ 一致（%d 款应用）\n", cat.Count())
	}
	return nil
}

func cmdSite(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("site", flag.ContinueOnError)
	dir := fs.String("dir", "catalog", "目录路径")
	out := fs.String("out", "dist/site", "静态站点输出目录")
	repo := fs.String("repo", catalogtool.DefaultRepo, "GitHub 仓库标识（owner/repo）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	data, err := catalogtool.BuildSite(*dir, *out, *repo)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已生成静态应用目录站点 %s（%d 款应用，目录版本 %s）\n", *out, data.Total, data.Version)
	return nil
}

func cmdNextVersion(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("next-version", flag.ContinueOnError)
	previous := fs.String("previous", "", "当前已发布的目录版本（为空时从本月 .0 开始）")
	date := fs.String("date", "", "YYYY-MM，默认当前 UTC 月份")
	floor := fs.String("floor", "", "结果必须大于该版本（通常是内置目录版本）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	now := time.Now().UTC()
	if *date != "" {
		parsed, err := time.Parse("2006-01", *date)
		if err != nil {
			return fmt.Errorf("--date 格式应为 YYYY-MM: %w", err)
		}
		now = parsed
	}
	prev := *previous
	if *floor != "" {
		if prev == "" {
			prev = *floor
		} else if c, err := version.CompareCatalog(*floor, prev); err == nil && c > 0 {
			prev = *floor
		}
	}
	next, err := version.NextCatalog(prev, now.Year(), int(now.Month()))
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, next)
	return nil
}

func cmdBundle(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("bundle", flag.ContinueOnError)
	dir := fs.String("dir", "catalog", "目录路径")
	ver := fs.String("version", "", "目录版本（必填）")
	minPanel := fs.String("min-panel", "", "能使用该目录的最低面板版本")
	out := fs.String("out", "dist/catalog", "输出目录")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := version.ParseCatalog(*ver); err != nil {
		return fmt.Errorf("--version: %w", err)
	}
	if *minPanel != "" {
		if _, err := version.ParseSemver(*minPanel); err != nil {
			return fmt.Errorf("--min-panel: %w", err)
		}
	}
	loaded, problems := catalogtool.Validate(*dir)
	if len(problems) > 0 {
		return fmt.Errorf("目录校验未通过，拒绝打包：%s", problems[0])
	}
	data, err := signing.WriteBundle(*dir, *ver)
	if err != nil {
		return err
	}
	// The bundle must load exactly like the panel will load it.
	if err := checkBundleLoads(data); err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	name := "catalog-" + *ver + ".tar.gz"
	if err := os.WriteFile(filepath.Join(*out, name), data, 0o644); err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	index := signing.Index{
		Schema:          signing.Schema,
		Version:         *ver,
		PublishedAt:     time.Now().UTC().Format(time.RFC3339),
		MinPanelVersion: *minPanel,
		Bundle:          signing.BundleRef{Path: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])},
	}
	for _, app := range loaded.List() {
		index.Apps = append(index.Apps, signing.AppSummary{ID: app.ID, Name: app.Name, Version: app.Version, Category: app.Category})
	}
	body, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "index.json"), append(body, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已生成 %s（%d 字节，sha256 %s）与 index.json，共 %d 个应用\n", name, len(data), index.Bundle.SHA256, len(index.Apps))
	return nil
}

func checkBundleLoads(data []byte) error {
	tmp, err := os.MkdirTemp("", "catalogctl-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "x")
	if err := signing.ExtractBundle(data, dest); err != nil {
		return fmt.Errorf("打包结果无法解压: %w", err)
	}
	if _, err := catalog.LoadDir(dest); err != nil {
		return fmt.Errorf("打包结果无法加载: %w", err)
	}
	return nil
}

func readPrivateKey(keyFile string) (signing.PrivateKey, error) {
	text := os.Getenv("CATALOG_SIGNING_KEY")
	if keyFile != "" {
		data, err := os.ReadFile(keyFile)
		if err != nil {
			return signing.PrivateKey{}, err
		}
		text = string(data)
	}
	if strings.TrimSpace(text) == "" {
		return signing.PrivateKey{}, errors.New("没有私钥：设置环境变量 CATALOG_SIGNING_KEY 或使用 --key-file")
	}
	return signing.ParsePrivateKey(text)
}

func cmdSign(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	indexPath := fs.String("index", "dist/catalog/index.json", "index.json 路径")
	filePath := fs.String("file", "", "任意文件路径（--index 的别名，签名为同目录的 <文件>.sig）")
	keyFile := fs.String("key-file", "", "私钥文件（默认读取 $CATALOG_SIGNING_KEY）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := *indexPath
	if *filePath != "" {
		target = *filePath
	}
	key, err := readPrivateKey(*keyFile)
	if err != nil {
		return err
	}
	body, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	sig, err := signing.Sign(body, key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(target+".sig", sig, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "已用 %s 签名 %s\n", key.ID, target)
	return nil
}

func cmdVerify(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	indexPath := fs.String("index", "dist/catalog/index.json", "index.json 路径（签名为同目录的 index.json.sig）")
	filePath := fs.String("file", "", "任意文件路径：只校验分离签名，不解析目录与压缩包")
	pub := fs.String("pub", "", "公钥文件 <key-id>.pub（默认使用编译进面板的公钥）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := *indexPath
	detachedOnly := false
	if *filePath != "" {
		target = *filePath
		detachedOnly = true
	}
	ring, err := signing.TrustedKeys()
	if err != nil {
		return err
	}
	if *pub != "" {
		data, err := os.ReadFile(*pub)
		if err != nil {
			return err
		}
		key, err := signing.ParsePublicKey(string(data))
		if err != nil {
			return err
		}
		ring = signing.Keyring{strings.TrimSuffix(filepath.Base(*pub), ".pub"): key}
	}
	body, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(target + ".sig")
	if err != nil {
		return err
	}
	if detachedOnly {
		keyID, err := signing.VerifyDetached(body, sig, ring)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "✓ %s 签名有效（%s）\n", target, keyID)
		return nil
	}
	index, keyID, err := signing.Verify(body, sig, ring)
	if err != nil {
		return err
	}
	bundle, err := os.ReadFile(filepath.Join(filepath.Dir(*indexPath), index.Bundle.Path))
	if err != nil {
		return err
	}
	if err := signing.CheckBundle(index, bundle); err != nil {
		return err
	}
	if err := checkBundleLoads(bundle); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "✓ 目录 %s 签名有效（%s），压缩包校验通过，%d 个应用\n", index.Version, keyID, len(index.Apps))
	return nil
}

func cmdKeygen(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	id := fs.String("id", "", "key id，例如 1nas-2026（必填）")
	keysDir := fs.String("keys-dir", "internal/catalog/signing/keys", "公钥输出目录（编译进面板）")
	privateOut := fs.String("private-out", "", "私钥输出文件（权限 0600）；为空时打印到标准输出")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key, err := signing.GenerateKey(*id)
	if err != nil {
		return err
	}
	pubPath := filepath.Join(*keysDir, key.ID+".pub")
	if _, err := os.Stat(pubPath); err == nil {
		return fmt.Errorf("%s 已存在，换一个 key id", pubPath)
	}
	if err := os.WriteFile(pubPath, []byte(key.PublicText()), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "公钥已写入", pubPath, "（提交到仓库）")
	if *privateOut != "" {
		if err := os.WriteFile(*privateOut, []byte(key.Encode()+"\n"), 0o600); err != nil {
			return err
		}
		fmt.Fprintln(stderr, "私钥已写入", *privateOut, "—— 存入 GitHub Secret CATALOG_SIGNING_KEY 后删除该文件，切勿提交")
		return nil
	}
	fmt.Fprintln(stderr, "下面一行是私钥，存入 GitHub Secret CATALOG_SIGNING_KEY，不要提交或分享：")
	fmt.Fprintln(stdout, key.Encode())
	return nil
}
