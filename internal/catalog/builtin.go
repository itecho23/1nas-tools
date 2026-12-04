package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	versionpkg "github.com/itecho23/1nas-tools/internal/version"
	"gopkg.in/yaml.v3"
)

// builtinCompleteFile marks a fully extracted built-in catalog directory.
const builtinCompleteFile = ".complete"

// ExtractBuiltin extracts the embedded catalog src into
// root/<version>-<digest8>/ and returns that directory. A directory that
// already carries the .complete marker is reused unchanged, which makes
// extraction idempotent and safe for concurrent panel starts. Directories are
// created 0750 and files 0640.
//
// The optional logger receives warnings about cleanup failures only.
func ExtractBuiltin(src fs.FS, root string, loggers ...*slog.Logger) (string, error) {
	logger := slog.New(slog.DiscardHandler)
	if len(loggers) > 0 && loggers[0] != nil {
		logger = loggers[0]
	}

	version, digest, err := builtinIdentity(src)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, version+"-"+digest)
	if isCompleteDir(target) {
		return target, nil
	}

	if err := os.MkdirAll(root, 0o750); err != nil {
		return "", fmt.Errorf("catalog: 创建内置目录根 %s 失败: %w", root, err)
	}
	// A directory without the marker is an interrupted extraction; replace it.
	if _, err := os.Lstat(target); err == nil {
		if err := os.RemoveAll(target); err != nil {
			return "", fmt.Errorf("catalog: 清理不完整的内置目录 %s 失败: %w", target, err)
		}
	}

	staging, err := os.MkdirTemp(root, ".incoming-")
	if err != nil {
		return "", fmt.Errorf("catalog: 创建临时目录失败: %w", err)
	}
	defer os.RemoveAll(staging)
	if err := os.Chmod(staging, 0o750); err != nil {
		return "", fmt.Errorf("catalog: 设置临时目录权限失败: %w", err)
	}
	if err := writeBuiltinTree(src, staging); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(staging, builtinCompleteFile), nil, 0o640); err != nil {
		return "", fmt.Errorf("catalog: 写入完成标记失败: %w", err)
	}
	if err := os.Rename(staging, target); err != nil {
		// Another process may have won the race and produced a complete
		// directory in the meantime.
		if isCompleteDir(target) {
			cleanupBuiltin(root, target, logger)
			return target, nil
		}
		return "", fmt.Errorf("catalog: 安装内置目录 %s 失败: %w", target, err)
	}
	cleanupBuiltin(root, target, logger)
	return target, nil
}

// builtinIdentity derives the target directory name: the index.yaml version
// plus the first 8 hex characters of the SHA-256 over every regular file,
// sorted by path.
func builtinIdentity(src fs.FS) (string, string, error) {
	data, err := fs.ReadFile(src, "index.yaml")
	if err != nil {
		return "", "", fmt.Errorf("catalog: 读取内嵌 index.yaml 失败: %w", err)
	}
	var index indexFile
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&index); err != nil {
		return "", "", fmt.Errorf("catalog: 解析内嵌 index.yaml 失败: %w", err)
	}
	version := strings.TrimSpace(index.Version)
	if version == "" {
		return "", "", fmt.Errorf("catalog: 内嵌 index.yaml 缺少 version")
	}
	if _, err := versionpkg.ParseCatalog(version); err != nil {
		return "", "", fmt.Errorf("catalog: 内嵌 index.yaml 的 version 不合法: %w", err)
	}

	var files []string
	err = fs.WalkDir(src, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("catalog: %s 不是普通文件，不能解压", p)
		}
		files = append(files, p)
		return nil
	})
	if err != nil {
		return "", "", err
	}
	sort.Strings(files)

	hash := sha256.New()
	for _, name := range files {
		content, err := fs.ReadFile(src, name)
		if err != nil {
			return "", "", err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", path.Clean(name), len(content))
		hash.Write(content)
	}
	digest := hex.EncodeToString(hash.Sum(nil))[:8]
	return version, digest, nil
}

// writeBuiltinTree copies a read-only fs.FS tree into dest.
func writeBuiltinTree(src fs.FS, dest string) error {
	return fs.WalkDir(src, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := dest
		if p != "." {
			target = filepath.Join(dest, filepath.FromSlash(p))
		}
		if entry.IsDir() {
			if err := os.MkdirAll(target, 0o750); err != nil {
				return fmt.Errorf("catalog: 创建目录 %s 失败: %w", target, err)
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("catalog: %s 不是普通文件，不能解压", p)
		}
		data, err := fs.ReadFile(src, p)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return fmt.Errorf("catalog: 创建目录 %s 失败: %w", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, data, 0o640); err != nil {
			return fmt.Errorf("catalog: 写入 %s 失败: %w", target, err)
		}
		return nil
	})
}

func isCompleteDir(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, builtinCompleteFile))
	return err == nil && !info.IsDir()
}

// cleanupBuiltin keeps the current directory and the newest other complete
// version; older versions are removed. Failures only warn: a stale directory
// wastes space but does not affect the panel.
func cleanupBuiltin(root, current string, logger *slog.Logger) {
	entries, err := os.ReadDir(root)
	if err != nil {
		logger.Warn("cleanup built-in catalog failed", "root", root, "error", err)
		return
	}
	type candidate struct {
		path    string
		version string
	}
	var others []candidate
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if dir == current || !isCompleteDir(dir) {
			continue
		}
		version := catalogVersionFromDir(entry.Name())
		if version == "" {
			continue
		}
		others = append(others, candidate{path: dir, version: version})
	}
	if len(others) < 2 {
		return
	}
	sort.Slice(others, func(i, j int) bool {
		c, err := versionpkg.CompareCatalog(others[i].version, others[j].version)
		return err == nil && c > 0
	})
	for _, stale := range others[1:] {
		if err := os.RemoveAll(stale.path); err != nil {
			logger.Warn("remove old built-in catalog failed", "dir", stale.path, "error", err)
		}
	}
}

// catalogVersionFromDir splits "<version>-<hash8>" and returns the version
// when the trailing segment is a valid catalog version.
func catalogVersionFromDir(name string) string {
	index := strings.LastIndex(name, "-")
	if index <= 0 {
		return ""
	}
	candidate := name[:index]
	if _, err := versionpkg.ParseCatalog(candidate); err != nil {
		return ""
	}
	return candidate
}
