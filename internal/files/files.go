// Package files implements the allowlist-confined file manager used by the
// /api/v1/files endpoints. Every operation resolves its path below a
// configured root, rejects "..", control characters and symlink escapes, and
// enforces read-only roots. Deletions are moved into <root>/.trash/<id>/ and
// can be restored or purged.
package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/itecho23/1nas-tools/internal/settings"
)

// DefaultMaxUploadBytes is the default per-file upload limit (2 GiB).
const DefaultMaxUploadBytes int64 = 2 << 30

// trashDirName is the reserved directory holding deleted files.
const trashDirName = ".trash"

const trashMetaName = ".trash-meta.json"

// Sentinel errors mapped to API error codes by the handlers.
var (
	ErrRootNotFound    = errors.New("files: 根目录不存在")
	ErrRootUnavailable = errors.New("files: 根目录不可用")
	ErrReadOnly        = errors.New("files: 根目录为只读")
	ErrPathEscape      = errors.New("files: 路径不安全")
	ErrInvalidPath     = errors.New("files: 路径无效")
	ErrNotFound        = errors.New("files: 文件不存在")
	ErrConflict        = errors.New("files: 目标已存在")
	ErrTooLarge        = errors.New("files: 文件过大")
	ErrUnsupported     = errors.New("files: 不支持的文件类型")
)

// Entry is one file or directory in the API representation.
type Entry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Type       string    `json:"type"`
	IsDir      bool      `json:"isDir"`
	Editable   bool      `json:"editable"`
	Size       int64     `json:"size"`
	Mode       uint32    `json:"mode"`
	ModifiedAt time.Time `json:"modifiedAt"`
	UID        int       `json:"uid,omitempty"`
	GID        int       `json:"gid,omitempty"`
}

// ListResult is the GET /api/v1/files response payload.
type ListResult struct {
	Root    settings.Root `json:"root"`
	Path    string        `json:"path"`
	Entries []Entry       `json:"entries"`
	Total   int           `json:"total"`
}

// TrashEntry is one item inside a root's trash.
type TrashEntry struct {
	TrashID    string    `json:"trashId"`
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	IsDir      bool      `json:"isDir"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// TrashResult is returned when a deletion moves an entry to the trash.
type TrashResult struct {
	TrashID string `json:"trashId"`
	Path    string `json:"path"`
}

type trashMeta struct {
	Path      string    `json:"path"`
	DeletedAt time.Time `json:"deletedAt"`
}

type rootView struct {
	settings.Root
	base string
}

// Options configures the file service.
type Options struct {
	Roots             func(ctx context.Context) ([]settings.Root, error)
	MaxUploadBytes    int64
	MaxEditBytes      int64
	MaxArchiveBytes   int64
	MaxArchiveEntries int
	Now               func() time.Time
}

// Service implements allowlist-confined file operations.
type Service struct {
	roots             func(ctx context.Context) ([]settings.Root, error)
	maxUploadBytes    int64
	maxEditBytes      int64
	maxArchiveBytes   int64
	maxArchiveEntries int
	now               func() time.Time
}

// New creates a file service.
func New(opts Options) (*Service, error) {
	if opts.Roots == nil {
		return nil, errors.New("files: roots provider is required")
	}
	limit := opts.MaxUploadBytes
	if limit <= 0 {
		limit = DefaultMaxUploadBytes
	}
	editLimit := opts.MaxEditBytes
	if editLimit <= 0 {
		editLimit = DefaultMaxEditBytes
	}
	archiveLimit := opts.MaxArchiveBytes
	if archiveLimit <= 0 {
		archiveLimit = DefaultMaxArchiveBytes
	}
	archiveEntries := opts.MaxArchiveEntries
	if archiveEntries <= 0 {
		archiveEntries = DefaultMaxArchiveEntries
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		roots:             opts.Roots,
		maxUploadBytes:    limit,
		maxEditBytes:      editLimit,
		maxArchiveBytes:   archiveLimit,
		maxArchiveEntries: archiveEntries,
		now:               now,
	}, nil
}

// MaxUploadBytes returns the configured per-file upload limit.
func (s *Service) MaxUploadBytes() int64 { return s.maxUploadBytes }

// MaxEditBytes returns the configured per-file text edit limit.
func (s *Service) MaxEditBytes() int64 { return s.maxEditBytes }

// MaxArchiveBytes returns the configured uncompressed byte limit for archive operations.
func (s *Service) MaxArchiveBytes() int64 { return s.maxArchiveBytes }

// MaxUploadBytesFromEnv reads PANEL_MAX_UPLOAD_BYTES, falling back to the
// 2 GiB default when unset or invalid.
func MaxUploadBytesFromEnv() int64 {
	raw := strings.TrimSpace(os.Getenv("PANEL_MAX_UPLOAD_BYTES"))
	if raw == "" {
		return DefaultMaxUploadBytes
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return DefaultMaxUploadBytes
	}
	return value
}

func (s *Service) nowUTC() time.Time { return s.now().UTC() }

func (s *Service) findRoot(ctx context.Context, rootID string) (*rootView, error) {
	roots, err := s.roots(ctx)
	if err != nil {
		return nil, err
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("%w: 尚未配置文件根目录", ErrRootNotFound)
	}
	var selected *settings.Root
	if strings.TrimSpace(rootID) == "" {
		if len(roots) != 1 {
			return nil, fmt.Errorf("%w: 存在多个根目录时必须指定 root", ErrInvalidPath)
		}
		selected = &roots[0]
	} else {
		for index := range roots {
			if roots[index].ID == rootID {
				selected = &roots[index]
				break
			}
		}
	}
	if selected == nil {
		return nil, fmt.Errorf("%w: %s", ErrRootNotFound, rootID)
	}
	base := selected.MountedPath
	if strings.TrimSpace(base) == "" {
		base = selected.Path
	}
	if !filepath.IsAbs(base) {
		return nil, fmt.Errorf("%w: 根目录不是绝对路径", ErrRootUnavailable)
	}
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRootUnavailable, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: 根目录不可用", ErrRootUnavailable)
	}
	mode := selected.Mode
	if mode == "" {
		mode = settings.ModeReadWrite
	}
	return &rootView{Root: settings.Root{ID: selected.ID, Label: selected.Label, Path: selected.Path, Mode: mode}, base: resolved}, nil
}

func (s *Service) ensureWritable(root *rootView) error {
	if root.Mode != settings.ModeReadWrite {
		return fmt.Errorf("%w: %s", ErrReadOnly, root.Path)
	}
	return nil
}

func splitRel(raw string) ([]string, error) {
	if strings.ContainsRune(raw, 0) {
		return nil, fmt.Errorf("%w: 路径包含空字符", ErrInvalidPath)
	}
	normalized := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		normalized = strings.TrimLeft(normalized, "/")
	}
	if normalized == "" || normalized == "." {
		return nil, nil
	}
	var parts []string
	for _, part := range strings.Split(normalized, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			return nil, fmt.Errorf("%w: 路径不能包含 ..", ErrPathEscape)
		case trashDirName:
			return nil, fmt.Errorf("%w: .trash 是保留目录", ErrInvalidPath)
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func slashPath(parts []string) string { return path.Join(parts...) }

func joinUnder(base string, parts []string) string {
	all := append([]string{base}, parts...)
	return filepath.Join(all...)
}

func withinPath(target, root string) bool {
	relative, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative))
}

// resolveExisting resolves an existing path below the root and rejects any
// symlink escape.
func (s *Service) resolveExisting(root *rootView, raw string) (string, []string, error) {
	parts, err := splitRel(raw)
	if err != nil {
		return "", nil, err
	}
	candidate := joinUnder(root.base, parts)
	if !withinPath(candidate, root.base) {
		return "", nil, fmt.Errorf("%w: 路径不在根目录内", ErrPathEscape)
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil, fmt.Errorf("%w: 路径不存在", ErrNotFound)
		}
		return "", nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	if !withinPath(resolved, root.base) {
		return "", nil, fmt.Errorf("%w: 符号链接指向根目录之外", ErrPathEscape)
	}
	return resolved, parts, nil
}

// resolveNew validates a not-yet-existing target and returns its parent
// directory, leaf name and relative parts.
func (s *Service) resolveNew(root *rootView, raw string) (string, string, []string, error) {
	parts, err := splitRel(raw)
	if err != nil {
		return "", "", nil, err
	}
	if len(parts) == 0 {
		return "", "", nil, fmt.Errorf("%w: 不能对根目录执行该操作", ErrInvalidPath)
	}
	name := parts[len(parts)-1]
	if err := validateName(name); err != nil {
		return "", "", nil, err
	}
	parent := joinUnder(root.base, parts[:len(parts)-1])
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", nil, fmt.Errorf("%w: 父目录不存在", ErrNotFound)
		}
		return "", "", nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	if !withinPath(resolvedParent, root.base) {
		return "", "", nil, fmt.Errorf("%w: 父目录符号链接逃逸", ErrPathEscape)
	}
	info, err := os.Stat(resolvedParent)
	if err != nil || !info.IsDir() {
		return "", "", nil, fmt.Errorf("%w: 父目录不是目录", ErrInvalidPath)
	}
	return resolvedParent, name, parts, nil
}

func validateName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("%w: 文件名无效", ErrInvalidPath)
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("%w: 文件名不能包含路径分隔符", ErrInvalidPath)
	}
	if name == trashDirName {
		return fmt.Errorf("%w: .trash 是保留目录", ErrInvalidPath)
	}
	return nil
}

func entryFromInfo(info os.FileInfo, name, relative string) Entry {
	entryType := "other"
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		entryType = "symlink"
	case info.IsDir():
		entryType = "dir"
	case info.Mode().IsRegular():
		entryType = "file"
	}
	entry := Entry{
		Name:       name,
		Path:       relative,
		Type:       entryType,
		IsDir:      info.IsDir(),
		Editable:   info.Mode().IsRegular() && IsEditableFilename(name),
		Size:       info.Size(),
		Mode:       uint32(info.Mode().Perm()),
		ModifiedAt: info.ModTime().UTC(),
	}
	if owner, ok := ownerOf(info); ok {
		entry.UID = owner.UID
		entry.GID = owner.GID
	}
	return entry
}

type fileOwner struct {
	UID int
	GID int
}

func ownerOf(info os.FileInfo) (fileOwner, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileOwner{}, false
	}
	return fileOwner{UID: int(stat.Uid), GID: int(stat.Gid)}, true
}

// List returns the directory entries below root at raw path, hiding .trash at
// the root level.
func (s *Service) List(ctx context.Context, rootID, raw string) (*ListResult, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	resolved, parts, err := s.resolveExisting(root, raw)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: 不是目录", ErrInvalidPath)
	}
	dirEntries, err := os.ReadDir(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	entries := make([]Entry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		if len(parts) == 0 && dirEntry.Name() == trashDirName {
			continue
		}
		info, err := dirEntry.Info()
		if err != nil {
			info, err = os.Lstat(filepath.Join(resolved, dirEntry.Name()))
			if err != nil {
				continue
			}
		}
		entries = append(entries, entryFromInfo(info, dirEntry.Name(), slashPath(append(append([]string{}, parts...), dirEntry.Name()))))
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return &ListResult{Root: root.Root, Path: slashPath(parts), Entries: entries, Total: len(entries)}, nil
}

// Stat returns metadata for one path.
func (s *Service) Stat(ctx context.Context, rootID, raw string) (*Entry, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	resolved, parts, err := s.resolveExisting(root, raw)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	name := filepath.Base(resolved)
	if len(parts) == 0 {
		name = filepath.Base(root.Path)
	}
	entry := entryFromInfo(info, name, slashPath(parts))
	if info.IsDir() {
		entry.Size = 0
	}
	return &entry, nil
}

// Open opens a regular file for download.
func (s *Service) Open(ctx context.Context, rootID, raw string) (*os.File, os.FileInfo, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, nil, err
	}
	resolved, _, err := s.resolveExisting(root, raw)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if info.IsDir() {
		return nil, nil, fmt.Errorf("%w: 目录不能下载", ErrInvalidPath)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: 仅支持下载普通文件", ErrUnsupported)
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	return file, info, nil
}

// Upload streams one file into the destination directory.
func (s *Service) Upload(ctx context.Context, rootID, dir, filename string, reader io.Reader, overwrite bool) (*Entry, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	if err := validateName(filename); err != nil {
		return nil, err
	}
	parts, err := splitRel(dir)
	if err != nil {
		return nil, err
	}
	targetDir, err := resolveDir(root.base, parts)
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(targetDir, filename)
	if _, err := os.Lstat(destination); err == nil && !overwrite {
		return nil, fmt.Errorf("%w: %s", ErrConflict, filename)
	}
	mode := os.FileMode(0o644)
	if info, err := os.Lstat(destination); err == nil && info.Mode().IsRegular() {
		mode = info.Mode().Perm()
	}
	temp, err := os.CreateTemp(targetDir, ".panel-upload-*")
	if err != nil {
		return nil, fmt.Errorf("%w: 无法创建临时文件: %v", ErrInvalidPath, err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	written, copyErr := io.Copy(temp, io.LimitReader(reader, s.maxUploadBytes+1))
	if copyErr != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 上传中断: %v", ErrInvalidPath, copyErr)
	}
	if written > s.maxUploadBytes {
		cleanup()
		return nil, fmt.Errorf("%w: 单文件超过 %d 字节限制", ErrTooLarge, s.maxUploadBytes)
	}
	if err := temp.Chmod(mode); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 设置文件权限失败: %v", ErrInvalidPath, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return nil, fmt.Errorf("%w: 关闭上传文件失败: %v", ErrInvalidPath, err)
	}
	if overwrite {
		_ = os.RemoveAll(destination)
	}
	if err := os.Rename(tempName, destination); err != nil {
		_ = os.Remove(tempName)
		return nil, fmt.Errorf("%w: 保存上传文件失败: %v", ErrInvalidPath, err)
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(info, filename, slashPath(append(append([]string{}, parts...), filename)))
	return &entry, nil
}

// Mkdir creates a directory (including parents) below the root.
func (s *Service) Mkdir(ctx context.Context, rootID, raw string) (*Entry, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	parts, err := splitRel(raw)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: 目录路径不能为空", ErrInvalidPath)
	}
	destination, err := mkdirAllUnder(root.base, parts)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(destination, 0o750); err != nil {
		return nil, fmt.Errorf("%w: 设置目录权限失败: %v", ErrInvalidPath, err)
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(info, parts[len(parts)-1], slashPath(parts))
	return &entry, nil
}

// mkdirAllUnder creates each missing path segment below base. Existing
// segments must be directories (symlinks are resolved and must stay inside
// base); an existing final segment is reported as a conflict.
func mkdirAllUnder(base string, parts []string) (string, error) {
	current := base
	for index, part := range parts {
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if index == len(parts)-1 {
					return "", fmt.Errorf("%w: 目标已存在", ErrConflict)
				}
				resolved, resolveErr := filepath.EvalSymlinks(next)
				if resolveErr != nil {
					return "", fmt.Errorf("%w: 无法解析符号链接: %v", ErrInvalidPath, resolveErr)
				}
				if !withinPath(resolved, base) {
					return "", fmt.Errorf("%w: 符号链接指向根目录之外", ErrPathEscape)
				}
				resolvedInfo, statErr := os.Stat(resolved)
				if statErr != nil || !resolvedInfo.IsDir() {
					return "", fmt.Errorf("%w: 路径不是目录", ErrInvalidPath)
				}
				current = resolved
				continue
			}
			if !info.IsDir() {
				return "", fmt.Errorf("%w: 路径不是目录", ErrInvalidPath)
			}
			if index == len(parts)-1 {
				return "", fmt.Errorf("%w: 目标已存在", ErrConflict)
			}
			current = next
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %v", ErrInvalidPath, err)
		}
		if err := os.Mkdir(next, 0o750); err != nil {
			return "", fmt.Errorf("%w: 创建目录失败: %v", ErrInvalidPath, err)
		}
		current = next
	}
	return current, nil
}

// Rename renames an entry inside its parent directory.
func (s *Service) Rename(ctx context.Context, rootID, raw, newName string) (*Entry, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	if err := validateName(newName); err != nil {
		return nil, err
	}
	resolved, parts, err := s.resolveExisting(root, raw)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: 不能重命名根目录", ErrInvalidPath)
	}
	if parts[len(parts)-1] == newName {
		info, err := os.Lstat(resolved)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
		}
		entry := entryFromInfo(info, newName, slashPath(parts))
		return &entry, nil
	}
	destination := filepath.Join(filepath.Dir(resolved), newName)
	if !withinPath(destination, root.base) {
		return nil, fmt.Errorf("%w: 路径不在根目录内", ErrPathEscape)
	}
	if _, err := os.Lstat(destination); err == nil {
		return nil, fmt.Errorf("%w: 目标已存在", ErrConflict)
	}
	if err := os.Rename(resolved, destination); err != nil {
		return nil, fmt.Errorf("%w: 重命名失败: %v", ErrInvalidPath, err)
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	newParts := append(append([]string{}, parts[:len(parts)-1]...), newName)
	entry := entryFromInfo(info, newName, slashPath(newParts))
	return &entry, nil
}

// Move moves an entry between allowlisted roots (or within one root).
func (s *Service) Move(ctx context.Context, fromRootID, from, toRootID, to string, overwrite bool) (*Entry, error) {
	sourceRoot, err := s.findRoot(ctx, fromRootID)
	if err != nil {
		return nil, err
	}
	destinationRoot, err := s.findRoot(ctx, toRootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(sourceRoot); err != nil {
		return nil, err
	}
	if err := s.ensureWritable(destinationRoot); err != nil {
		return nil, err
	}
	source, sourceParts, err := s.resolveExisting(sourceRoot, from)
	if err != nil {
		return nil, err
	}
	if len(sourceParts) == 0 {
		return nil, fmt.Errorf("%w: 不能移动根目录", ErrInvalidPath)
	}
	parent, name, destParts, err := s.resolveNew(destinationRoot, to)
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(parent, name)
	if withinPath(destination, source) {
		return nil, fmt.Errorf("%w: 不能把目录移动到自身内部", ErrInvalidPath)
	}
	return s.transfer(source, destination, sourceRoot.base, destParts, overwrite)
}

// Copy copies an entry between allowlisted roots (or within one root).
func (s *Service) Copy(ctx context.Context, fromRootID, from, toRootID, to string, overwrite bool) (*Entry, error) {
	sourceRoot, err := s.findRoot(ctx, fromRootID)
	if err != nil {
		return nil, err
	}
	destinationRoot, err := s.findRoot(ctx, toRootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(destinationRoot); err != nil {
		return nil, err
	}
	source, _, err := s.resolveExisting(sourceRoot, from)
	if err != nil {
		return nil, err
	}
	parent, name, destParts, err := s.resolveNew(destinationRoot, to)
	if err != nil {
		return nil, err
	}
	destination := filepath.Join(parent, name)
	if withinPath(destination, source) {
		return nil, fmt.Errorf("%w: 不能把目录复制到自身内部", ErrInvalidPath)
	}
	if _, err := os.Lstat(destination); err == nil {
		if !overwrite {
			return nil, fmt.Errorf("%w: %s", ErrConflict, name)
		}
		if err := os.RemoveAll(destination); err != nil {
			return nil, fmt.Errorf("%w: 覆盖目标失败: %v", ErrInvalidPath, err)
		}
	}
	if err := copyEntry(source, destination, sourceRoot.base); err != nil {
		return nil, err
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(info, name, slashPath(destParts))
	return &entry, nil
}

func (s *Service) transfer(source, destination, sourceBase string, destParts []string, overwrite bool) (*Entry, error) {
	if _, err := os.Lstat(destination); err == nil {
		if !overwrite {
			return nil, fmt.Errorf("%w: %s", ErrConflict, filepath.Base(destination))
		}
		if err := os.RemoveAll(destination); err != nil {
			return nil, fmt.Errorf("%w: 覆盖目标失败: %v", ErrInvalidPath, err)
		}
	}
	if err := os.Rename(source, destination); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return nil, fmt.Errorf("%w: 移动失败: %v", ErrInvalidPath, err)
		}
		if err := copyEntry(source, destination, sourceBase); err != nil {
			return nil, err
		}
		if err := os.RemoveAll(source); err != nil {
			return nil, fmt.Errorf("%w: 删除源文件失败: %v", ErrInvalidPath, err)
		}
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(info, filepath.Base(destination), slashPath(destParts))
	return &entry, nil
}

func copyEntry(source, destination, sourceBase string) error {
	return copyEntryRec(source, destination, sourceBase, map[string]bool{})
}

func copyEntryRec(source, destination, sourceBase string, stack map[string]bool) error {
	source = filepath.Clean(source)
	if stack[source] {
		return fmt.Errorf("%w: 符号链接或目录形成循环", ErrInvalidPath)
	}
	stack[source] = true
	defer delete(stack, source)
	info, err := os.Lstat(source)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(source)
		if err != nil {
			return fmt.Errorf("%w: 无法解析符号链接: %v", ErrInvalidPath, err)
		}
		if !withinPath(resolved, sourceBase) {
			return fmt.Errorf("%w: 符号链接指向根目录之外", ErrPathEscape)
		}
		return copyEntryRec(resolved, destination, sourceBase, stack)
	}
	switch {
	case info.IsDir():
		if err := os.Mkdir(destination, info.Mode().Perm()); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: 创建目录失败: %v", ErrInvalidPath, err)
		}
		children, err := os.ReadDir(source)
		if err != nil {
			return fmt.Errorf("%w: 读取目录失败: %v", ErrInvalidPath, err)
		}
		for _, child := range children {
			if err := copyEntryRec(filepath.Join(source, child.Name()), filepath.Join(destination, child.Name()), sourceBase, stack); err != nil {
				return err
			}
		}
		if err := os.Chmod(destination, info.Mode().Perm()); err != nil {
			return fmt.Errorf("%w: 设置目录权限失败: %v", ErrInvalidPath, err)
		}
		_ = os.Chtimes(destination, time.Now(), info.ModTime())
		return nil
	case info.Mode().IsRegular():
		sourceFile, err := os.Open(source)
		if err != nil {
			return fmt.Errorf("%w: 打开源文件失败: %v", ErrInvalidPath, err)
		}
		defer sourceFile.Close()
		targetFile, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return fmt.Errorf("%w: 创建目标文件失败: %v", ErrInvalidPath, err)
		}
		if _, err := io.Copy(targetFile, sourceFile); err != nil {
			targetFile.Close()
			return fmt.Errorf("%w: 复制文件失败: %v", ErrInvalidPath, err)
		}
		if err := targetFile.Close(); err != nil {
			return fmt.Errorf("%w: 关闭目标文件失败: %v", ErrInvalidPath, err)
		}
		if err := os.Chmod(destination, info.Mode().Perm()); err != nil {
			return fmt.Errorf("%w: 设置文件权限失败: %v", ErrInvalidPath, err)
		}
		if err := os.Chtimes(destination, time.Now(), info.ModTime()); err != nil {
			return fmt.Errorf("%w: 设置文件时间失败: %v", ErrInvalidPath, err)
		}
		return nil
	default:
		return fmt.Errorf("%w: 不支持复制该类型文件", ErrUnsupported)
	}
}

func resolveDir(base string, parts []string) (string, error) {
	candidate := joinUnder(base, parts)
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: 目录不存在", ErrNotFound)
		}
		return "", fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	if !withinPath(resolved, base) {
		return "", fmt.Errorf("%w: 目录符号链接逃逸", ErrPathEscape)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: 不是目录", ErrInvalidPath)
	}
	return resolved, nil
}

// ensureTrashRoot returns the canonical trash directory of a root. It refuses
// to follow a symlinked .trash, which would move files outside the root.
func ensureTrashRoot(root *rootView, create bool) (string, error) {
	trashRoot := filepath.Join(root.base, trashDirName)
	info, err := os.Lstat(trashRoot)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: 无法访问回收站: %v", ErrInvalidPath, err)
		}
		if !create {
			return "", nil
		}
		if err := os.Mkdir(trashRoot, 0o750); err != nil {
			return "", fmt.Errorf("%w: 创建回收站失败: %v", ErrInvalidPath, err)
		}
		return trashRoot, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: .trash 不能是符号链接", ErrPathEscape)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: .trash 不是目录", ErrInvalidPath)
	}
	return trashRoot, nil
}

// Trash moves an entry into <root>/.trash/<id>/.
func (s *Service) Trash(ctx context.Context, rootID, raw string) (*TrashResult, error) {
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
		return nil, fmt.Errorf("%w: 不能删除根目录", ErrInvalidPath)
	}
	trashRoot, err := ensureTrashRoot(root, true)
	if err != nil {
		return nil, err
	}
	trashID := s.newTrashID(trashRoot)
	trashDir := filepath.Join(trashRoot, trashID)
	destination := joinUnder(trashDir, parts)
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		return nil, fmt.Errorf("%w: 创建回收站目录失败: %v", ErrInvalidPath, err)
	}
	if err := os.Rename(resolved, destination); err != nil {
		if !errors.Is(err, syscall.EXDEV) {
			return nil, fmt.Errorf("%w: 移动到回收站失败: %v", ErrInvalidPath, err)
		}
		if err := copyEntry(resolved, destination, root.base); err != nil {
			return nil, err
		}
		if err := os.RemoveAll(resolved); err != nil {
			return nil, fmt.Errorf("%w: 删除源文件失败: %v", ErrInvalidPath, err)
		}
	}
	meta := trashMeta{Path: slashPath(parts), DeletedAt: s.nowUTC()}
	body, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(trashDir, trashMetaName), body, 0o600); err != nil {
		_ = os.Rename(destination, resolved)
		return nil, fmt.Errorf("%w: 写入回收站元数据失败: %v", ErrInvalidPath, err)
	}
	return &TrashResult{TrashID: trashID, Path: slashPath(parts)}, nil
}

func (s *Service) newTrashID(trashRoot string) string {
	base := s.nowUTC().Format("20060102T150405.000000000Z")
	candidate := base
	for suffix := 2; ; suffix++ {
		if _, err := os.Stat(filepath.Join(trashRoot, candidate)); errors.Is(err, fs.ErrNotExist) {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, suffix)
	}
}

// ListTrash returns the deleted items of one root, newest first.
func (s *Service) ListTrash(ctx context.Context, rootID string) ([]TrashEntry, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	trashRoot, err := ensureTrashRoot(root, false)
	if err != nil {
		return nil, err
	}
	if trashRoot == "" {
		return []TrashEntry{}, nil
	}
	dirEntries, err := os.ReadDir(trashRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []TrashEntry{}, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	items := make([]TrashEntry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		if !dirEntry.IsDir() {
			continue
		}
		trashID := dirEntry.Name()
		trashDir := filepath.Join(trashRoot, trashID)
		meta, ok := readTrashMeta(trashDir)
		if !ok || meta.Path == "" {
			continue
		}
		parts, err := splitRel(meta.Path)
		if err != nil {
			continue
		}
		info, err := os.Lstat(joinUnder(trashDir, parts))
		if err != nil {
			continue
		}
		items = append(items, TrashEntry{
			TrashID:    trashID,
			Path:       meta.Path,
			Name:       filepath.Base(meta.Path),
			IsDir:      info.IsDir(),
			Size:       info.Size(),
			ModifiedAt: info.ModTime().UTC(),
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].TrashID > items[j].TrashID })
	return items, nil
}

// Restore moves a trashed entry back to its original path.
func (s *Service) Restore(ctx context.Context, rootID, raw, trashID string) (string, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return "", err
	}
	if err := s.ensureWritable(root); err != nil {
		return "", err
	}
	parts, err := splitRel(raw)
	if err != nil {
		return "", err
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("%w: 恢复路径不能为空", ErrInvalidPath)
	}
	trashRoot, err := ensureTrashRoot(root, false)
	if err != nil {
		return "", err
	}
	if trashRoot == "" {
		return "", fmt.Errorf("%w: 回收站为空", ErrNotFound)
	}
	selectedID := strings.TrimSpace(trashID)
	if selectedID != "" {
		if err := validateName(selectedID); err != nil {
			return "", err
		}
		if _, err := os.Stat(filepath.Join(trashRoot, selectedID)); err != nil {
			return "", fmt.Errorf("%w: 回收站条目不存在", ErrNotFound)
		}
	} else {
		selectedID, err = findTrashID(trashRoot, slashPath(parts))
		if err != nil {
			return "", err
		}
	}
	trashDir := filepath.Join(trashRoot, selectedID)
	if meta, ok := readTrashMeta(trashDir); ok && meta.Path != "" && meta.Path != slashPath(parts) {
		return "", fmt.Errorf("%w: 回收站条目与路径不匹配", ErrNotFound)
	}
	source := joinUnder(trashDir, parts)
	if _, err := os.Lstat(source); err != nil {
		return "", fmt.Errorf("%w: 回收站中不存在该路径", ErrNotFound)
	}
	destination := joinUnder(root.base, parts)
	parent := filepath.Dir(destination)
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return "", fmt.Errorf("%w: 恢复父目录失败: %v", ErrInvalidPath, err)
	}
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	if !withinPath(resolvedParent, root.base) {
		return "", fmt.Errorf("%w: 父目录符号链接逃逸", ErrPathEscape)
	}
	destination = filepath.Join(resolvedParent, parts[len(parts)-1])
	if _, err := os.Lstat(destination); err == nil {
		return "", fmt.Errorf("%w: 原位置已有同名文件", ErrConflict)
	}
	if err := os.Rename(source, destination); err != nil {
		return "", fmt.Errorf("%w: 恢复失败: %v", ErrInvalidPath, err)
	}
	_ = os.Remove(filepath.Join(trashDir, trashMetaName))
	removeEmptyDirs(trashRoot, trashDir)
	return slashPath(parts), nil
}

// EmptyTrash removes every item in one root's trash and reports how many
// top-level trash entries were removed.
func (s *Service) EmptyTrash(ctx context.Context, rootID string) (int, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return 0, err
	}
	if err := s.ensureWritable(root); err != nil {
		return 0, err
	}
	trashRoot, err := ensureTrashRoot(root, false)
	if err != nil {
		return 0, err
	}
	if trashRoot == "" {
		return 0, nil
	}
	dirEntries, err := os.ReadDir(trashRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	count := 0
	for _, dirEntry := range dirEntries {
		if !dirEntry.IsDir() {
			continue
		}
		if _, ok := readTrashMeta(filepath.Join(trashRoot, dirEntry.Name())); ok {
			count++
		}
	}
	if err := os.RemoveAll(trashRoot); err != nil {
		return 0, fmt.Errorf("%w: 清空回收站失败: %v", ErrInvalidPath, err)
	}
	return count, nil
}

func readTrashMeta(trashDir string) (trashMeta, bool) {
	body, err := os.ReadFile(filepath.Join(trashDir, trashMetaName))
	if err != nil {
		return trashMeta{}, false
	}
	var meta trashMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return trashMeta{}, false
	}
	return meta, true
}

func findTrashID(trashRoot, relPath string) (string, error) {
	dirEntries, err := os.ReadDir(trashRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: 回收站为空", ErrNotFound)
		}
		return "", fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	ids := make([]string, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		if dirEntry.IsDir() {
			ids = append(ids, dirEntry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	for _, id := range ids {
		meta, ok := readTrashMeta(filepath.Join(trashRoot, id))
		if !ok {
			continue
		}
		if meta.Path == relPath {
			return id, nil
		}
	}
	return "", fmt.Errorf("%w: 回收站中没有 %s", ErrNotFound, relPath)
}

func removeEmptyDirs(trashRoot, dir string) {
	if !withinPath(dir, trashRoot) || dir == trashRoot {
		return
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				removeEmptyDirs(trashRoot, filepath.Join(dir, entry.Name()))
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) > 0 {
		return
	}
	if err := os.Remove(dir); err != nil {
		return
	}
	removeEmptyDirs(trashRoot, filepath.Dir(dir))
}
