package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/itecho23/1nas-tools/internal/settings"
)

// DefaultMaxEditBytes is the default size limit for in-browser text editing (2 MiB).
const DefaultMaxEditBytes int64 = 2 << 20

// FileContent is returned by ReadContent for viewing or editing a text file.
type FileContent struct {
	Root     settings.Root `json:"root"`
	Entry    Entry         `json:"entry"`
	Content  string        `json:"content"`
	Version  string        `json:"version"`
	Encoding string        `json:"encoding"`
	ReadOnly bool          `json:"readOnly"`
	MaxBytes int64         `json:"maxBytes"`
}

// SaveResult is returned by WriteContent after persisting edited file content.
type SaveResult struct {
	Entry   Entry  `json:"entry"`
	Version string `json:"version"`
}

// MaxEditBytesFromEnv reads PANEL_MAX_EDIT_BYTES, falling back to the 2 MiB
// default when unset or invalid.
func MaxEditBytesFromEnv() int64 {
	raw := strings.TrimSpace(os.Getenv("PANEL_MAX_EDIT_BYTES"))
	if raw == "" {
		return DefaultMaxEditBytes
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return DefaultMaxEditBytes
	}
	return value
}

var editableExtensions = map[string]struct{}{
	// Plain text, docs, logs, tables, subtitles
	".txt": {}, ".md": {}, ".markdown": {}, ".mdx": {}, ".rst": {}, ".log": {},
	".out": {}, ".csv": {}, ".tsv": {}, ".nfo": {}, ".srt": {}, ".vtt": {},
	".ass": {}, ".sub": {}, ".lrc": {}, ".tex": {},

	// Structured data & configuration
	".json": {}, ".jsonc": {}, ".json5": {}, ".jsonl": {}, ".ndjson": {},
	".yaml": {}, ".yml": {}, ".toml": {}, ".ini": {}, ".cfg": {}, ".conf": {},
	".cnf": {}, ".config": {}, ".properties": {}, ".prop": {}, ".env": {},
	".xml": {}, ".xsl": {}, ".xslt": {}, ".plist": {}, ".hcl": {}, ".tf": {},
	".tfvars": {}, ".caddy": {}, ".nginx": {}, ".service": {}, ".timer": {},
	".socket": {}, ".mount": {}, ".target": {}, ".rules": {}, ".list": {},
	".sources": {}, ".repo": {}, ".desktop": {}, ".reg": {}, ".inf": {},

	// Programming languages & scripts
	".py": {}, ".pyw": {}, ".pyi": {},
	".sh": {}, ".bash": {}, ".zsh": {}, ".fish": {}, ".ksh": {},
	".bat": {}, ".cmd": {}, ".ps1": {}, ".psm1": {},
	".js": {}, ".mjs": {}, ".cjs": {}, ".jsx": {},
	".ts": {}, ".mts": {}, ".cts": {}, ".tsx": {},
	".vue": {}, ".svelte": {}, ".astro": {},
	".go": {}, ".mod": {}, ".sum": {},
	".rs": {}, ".c": {}, ".h": {}, ".cpp": {}, ".cc": {}, ".cxx": {}, ".hpp": {}, ".hh": {},
	".cs": {}, ".java": {}, ".kt": {}, ".kts": {}, ".scala": {}, ".groovy": {}, ".gradle": {},
	".rb": {}, ".php": {}, ".pl": {}, ".pm": {}, ".lua": {}, ".r": {},
	".sql": {}, ".graphql": {}, ".gql": {}, ".proto": {},
	".swift": {}, ".dart": {}, ".ex": {}, ".exs": {}, ".erl": {}, ".hrl": {},
	".zig": {}, ".nim": {}, ".awk": {}, ".sed": {}, ".vim": {}, ".el": {},
	".clj": {}, ".hs": {}, ".ml": {}, ".f90": {}, ".m": {},

	// Web & markup
	".html": {}, ".htm": {}, ".xhtml": {}, ".css": {}, ".scss": {}, ".sass": {}, ".less": {}, ".svg": {},

	// Build, templates & diffs
	".mk": {}, ".cmake": {}, ".dockerfile": {}, ".diff": {}, ".patch": {}, ".tmpl": {}, ".tpl": {},
}

var editableExactNames = map[string]struct{}{
	"dockerfile": {}, "containerfile": {}, "makefile": {}, "gnumakefile": {},
	"caddyfile": {}, "procfile": {}, "jenkinsfile": {}, "vagrantfile": {},
	"gemfile": {}, "rakefile": {}, "justfile": {}, "brewfile": {},
	"readme": {}, "license": {}, "licence": {}, "notice": {},
	"changelog": {}, "authors": {}, "contributing": {}, "codeowners": {},
	"crontab": {}, "hosts": {}, "fstab": {},
	".env": {}, ".gitignore": {}, ".gitattributes": {}, ".gitconfig": {},
	".dockerignore": {}, ".editorconfig": {}, ".npmrc": {}, ".yarnrc": {},
	".nvmrc": {}, ".prettierrc": {}, ".eslintrc": {}, ".babelrc": {},
	".bashrc": {}, ".zshrc": {}, ".profile": {}, ".bash_profile": {},
	".vimrc": {}, ".htaccess": {}, ".htpasswd": {},
}

var editableWrapperSuffixes = []string{
	".example", ".sample", ".template", ".dist", ".default", ".bak", ".orig",
}

// IsEditableFilename reports whether name refers to a supported plain-text
// editable file (such as .txt, .json, .py, .yaml, config/script files, or
// well-known extensionless text files like Dockerfile or Makefile).
func IsEditableFilename(name string) bool {
	base := strings.TrimSpace(filepath.Base(name))
	if base == "" || base == "." || base == ".." {
		return false
	}
	lower := strings.ToLower(base)
	if _, ok := editableExactNames[lower]; ok {
		return true
	}
	if strings.HasPrefix(lower, ".env.") && len(lower) > len(".env.") {
		return true
	}
	if strings.HasPrefix(lower, "dockerfile.") && len(lower) > len("dockerfile.") {
		return true
	}
	if strings.HasPrefix(lower, "containerfile.") && len(lower) > len("containerfile.") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(lower))
	if ext != "" {
		if _, ok := editableExtensions[ext]; ok {
			return true
		}
		for _, suffix := range editableWrapperSuffixes {
			if ext == suffix {
				inner := strings.TrimSuffix(lower, suffix)
				if inner != "" && inner != lower {
					return IsEditableFilename(inner)
				}
			}
		}
	}
	return false
}

func validateTextBytes(data []byte) error {
	if bytes.IndexByte(data, 0) >= 0 {
		return fmt.Errorf("%w: 文件包含二进制数据，不支持在线编辑", ErrUnsupported)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("%w: 文件不是有效的 UTF-8 编码，暂不支持在线编辑", ErrUnsupported)
	}
	return nil
}

func contentVersion(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ReadContent reads an editable plain-text file below root. Read-only roots
// are permitted so users can inspect files while the UI disables saving.
func (s *Service) ReadContent(ctx context.Context, rootID, raw string) (*FileContent, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	resolved, parts, err := s.resolveExisting(root, raw)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: 目录不能作为文件编辑", ErrInvalidPath)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: 目录不能作为文件编辑", ErrInvalidPath)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: 仅支持编辑普通文件", ErrUnsupported)
	}
	name := parts[len(parts)-1]
	resolvedName := filepath.Base(resolved)
	if !IsEditableFilename(name) || !IsEditableFilename(resolvedName) {
		return nil, fmt.Errorf("%w: 该文件类型暂不支持在线编辑", ErrUnsupported)
	}
	if info.Size() > s.maxEditBytes {
		return nil, fmt.Errorf("%w: 文件超过 %d 字节在线编辑上限", ErrTooLarge, s.maxEditBytes)
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: 打开文件失败: %v", ErrInvalidPath, err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, s.maxEditBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: 读取文件失败: %v", ErrInvalidPath, err)
	}
	if int64(len(data)) > s.maxEditBytes {
		return nil, fmt.Errorf("%w: 文件超过 %d 字节在线编辑上限", ErrTooLarge, s.maxEditBytes)
	}
	if err := validateTextBytes(data); err != nil {
		return nil, err
	}
	entry := entryFromInfo(info, name, slashPath(parts))
	entry.Size = int64(len(data))
	return &FileContent{
		Root:     root.Root,
		Entry:    entry,
		Content:  string(data),
		Version:  contentVersion(data),
		Encoding: "utf-8",
		ReadOnly: root.Mode != settings.ModeReadWrite,
		MaxBytes: s.maxEditBytes,
	}, nil
}

// WriteContent atomically overwrites an existing editable text file below root.
// When expectedVersion is non-empty, the current file contents must match that
// version hash or ErrConflict is returned.
func (s *Service) WriteContent(ctx context.Context, rootID, raw, content, expectedVersion string) (*SaveResult, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	resolved, parts, err := s.resolveExisting(root, raw)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: 不能编辑根目录", ErrInvalidPath)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%w: 目录不能作为文件编辑", ErrInvalidPath)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: 仅支持编辑普通文件", ErrUnsupported)
	}
	name := parts[len(parts)-1]
	resolvedName := filepath.Base(resolved)
	if !IsEditableFilename(name) || !IsEditableFilename(resolvedName) {
		return nil, fmt.Errorf("%w: 该文件类型暂不支持在线编辑", ErrUnsupported)
	}
	body := []byte(content)
	if int64(len(body)) > s.maxEditBytes {
		return nil, fmt.Errorf("%w: 内容超过 %d 字节在线编辑上限", ErrTooLarge, s.maxEditBytes)
	}
	if err := validateTextBytes(body); err != nil {
		return nil, err
	}
	expected := strings.TrimSpace(expectedVersion)
	if expected != "" {
		current, readErr := readFileBounded(resolved, s.maxEditBytes)
		if readErr != nil {
			if errors.Is(readErr, ErrTooLarge) {
				return nil, fmt.Errorf("%w: 文件在打开后已被外部修改，请重新加载后再保存", ErrConflict)
			}
			return nil, fmt.Errorf("%w: 读取当前文件失败: %v", ErrInvalidPath, readErr)
		}
		if contentVersion(current) != expected {
			return nil, fmt.Errorf("%w: 文件在打开后已被外部修改，请重新加载后再保存", ErrConflict)
		}
	}
	parentDir := filepath.Dir(resolved)
	if !withinPath(parentDir, root.base) {
		return nil, fmt.Errorf("%w: 路径不在根目录内", ErrPathEscape)
	}
	temp, err := os.CreateTemp(parentDir, ".panel-edit-*")
	if err != nil {
		return nil, fmt.Errorf("%w: 无法创建临时文件: %v", ErrInvalidPath, err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if _, err := temp.Write(body); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 写入文件失败: %v", ErrInvalidPath, err)
	}
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 设置文件权限失败: %v", ErrInvalidPath, err)
	}
	if owner, ok := ownerOf(info); ok {
		// Best-effort preserve ownership when running with CAP_CHOWN (e.g. Docker root).
		_ = temp.Chown(owner.UID, owner.GID)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 同步文件失败: %v", ErrInvalidPath, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return nil, fmt.Errorf("%w: 关闭文件失败: %v", ErrInvalidPath, err)
	}
	if err := os.Rename(tempName, resolved); err != nil {
		_ = os.Remove(tempName)
		return nil, fmt.Errorf("%w: 保存文件失败: %v", ErrInvalidPath, err)
	}
	updatedInfo, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(updatedInfo, name, slashPath(parts))
	return &SaveResult{
		Entry:   entry,
		Version: contentVersion(body),
	}, nil
}

func readFileBounded(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}
