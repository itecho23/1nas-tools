// Package hostfs translates host paths (the paths a NAS user types, such as
// /volume1/media) into paths the panel container can inspect through the
// read-only /host mount. It also enforces the path safety rules from the v1
// solution design:
//
//   - only absolute host paths are accepted;
//   - "..", control characters and Compose/shell interpolation characters are
//     rejected;
//   - existing paths are resolved with EvalSymlinks and must stay under /host;
//   - system directories, the Docker data-root and the manager data directory
//     are always denied;
//   - directories created by the panel default to 0750.
package hostfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/itecho23/1nas-tools/internal/datalayout"
	"syscall"
)

const (
	// DefaultDirMode is the mode used when the panel creates a directory.
	DefaultDirMode os.FileMode = 0o750
)

// defaultDeniedPaths are host directories that may never be used as app data,
// download or configuration paths. Resolved symlinks into these directories
// are denied as well.
var defaultDeniedPaths = []string{
	"/etc",
	"/proc",
	"/sys",
	"/dev",
	"/boot",
	"/bin",
	"/sbin",
	"/lib",
	"/lib64",
	"/usr",
	"/root",
	"/run",
	"/var/run",
	"/var/lib/docker",
	"/var/lib/containerd",
	"/var/lib/containers",
}

// Options configures a host filesystem view.
type Options struct {
	// HostRoot is the path where the host filesystem is visible, usually
	// /host in a container and / when the panel runs natively. Required;
	// callers pass cfg.HostRoot.
	HostRoot string
	// DataDir is the manager data directory. Host paths pointing at it are
	// rejected. Required; callers pass cfg.DataDir.
	DataDir string
	// DockerRoot is the host Docker data-root reported by the Docker daemon.
	// It is denied together with its subtree.
	DockerRoot string
	// ExtraDenied lists additional host paths that must be rejected.
	ExtraDenied []string
}

// FS is a safe view of the host filesystem.
type FS struct {
	hostRoot string
	dataDir  string
	denied   []string
}

// Owner is an optional numeric owner applied to a newly created directory.
type Owner struct {
	UID int
	GID int
}

// PathInfo is the result of inspecting one host path.
type PathInfo struct {
	// HostPath is the path exactly as requested by the caller.
	HostPath string "json:\"hostPath\""
	// ResolvedHostPath is the canonical host path after symlink resolution.
	ResolvedHostPath string "json:\"resolvedHostPath\""
	// InternalPath is the manager-visible path (/host/...).
	InternalPath string      "json:\"-\""
	Exists       bool        "json:\"exists\""
	IsDir        bool        "json:\"isDir\""
	Mode         os.FileMode "json:\"mode\""
	UID          int         "json:\"uid\""
	GID          int         "json:\"gid\""
	Writable     bool        "json:\"writable\""
}

// DiskUsage describes free space for the filesystem backing a host path.
type DiskUsage struct {
	Path           string "json:\"path\""
	TotalBytes     uint64 "json:\"totalBytes\""
	FreeBytes      uint64 "json:\"freeBytes\""
	AvailableBytes uint64 "json:\"availableBytes\""
	TotalInodes    uint64 "json:\"totalInodes\""
	FreeInodes     uint64 "json:\"freeInodes\""
}

// PathVars are the variables allowed inside mount path defaults.
type PathVars struct {
	AppData     string
	DataRoot    string
	StorageRoot string
}

// New creates a host filesystem view rooted at opts.HostRoot. The root is
// resolved with EvalSymlinks so every later comparison uses a canonical path.
// Both HostRoot and DataDir are required.
func New(opts Options) (*FS, error) {
	hostRoot := strings.TrimSpace(opts.HostRoot)
	if hostRoot == "" {
		return nil, errors.New("hostfs: 宿主根目录不能为空")
	}
	absolute, err := filepath.Abs(hostRoot)
	if err != nil {
		return nil, fmt.Errorf("hostfs: 无法解析宿主根目录 %q: %w", hostRoot, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, fmt.Errorf("hostfs: 无法访问宿主根目录 %s: %w", absolute, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("hostfs: 宿主根目录 %s 不是目录", absolute)
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, fmt.Errorf("hostfs: 无法解析宿主根目录 %s: %w", absolute, err)
	}
	dataDir := strings.TrimSpace(opts.DataDir)
	if dataDir == "" {
		return nil, errors.New("hostfs: 数据目录不能为空")
	}
	if !filepath.IsAbs(dataDir) {
		dataDir, err = filepath.Abs(dataDir)
		if err != nil {
			return nil, fmt.Errorf("hostfs: 无法解析数据目录 %q: %w", dataDir, err)
		}
	}
	denied := make([]string, 0, len(opts.ExtraDenied)+1)
	if dockerRoot := strings.TrimSpace(opts.DockerRoot); dockerRoot != "" {
		if !filepath.IsAbs(dockerRoot) {
			return nil, fmt.Errorf("hostfs: Docker data-root 必须是绝对路径: %q", dockerRoot)
		}
		denied = append(denied, filepath.Clean(dockerRoot))
	}
	for _, extra := range opts.ExtraDenied {
		extra = strings.TrimSpace(extra)
		if extra == "" {
			continue
		}
		if !filepath.IsAbs(extra) {
			return nil, fmt.Errorf("hostfs: 额外禁止路径必须是绝对路径: %q", extra)
		}
		denied = append(denied, filepath.Clean(extra))
	}
	return &FS{
		hostRoot: resolved,
		dataDir:  filepath.Clean(dataDir),
		denied:   denied,
	}, nil
}

// HostRoot returns the canonical host root used for translation.
func (fs *FS) HostRoot() string { return fs.hostRoot }

// HostFS is an alias for FS, matching the component name used in the product
// design.
type HostFS = FS

// Resolve validates a host path and returns its canonical manager-visible
// path and canonical host path after EvalSymlinks.
func (fs *FS) Resolve(hostPath string) (string, string, error) {
	return fs.resolve(hostPath)
}

// ValidateHostPath performs lexical validation only. It rejects relative
// paths, "..", the host root itself, system directories, the manager /host
// namespace, and characters that would break YAML or Compose interpolation.
func ValidateHostPath(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("hostfs: 路径不能为空")
	}
	if raw != strings.TrimSpace(raw) {
		return "", fmt.Errorf("hostfs: 路径不能包含首尾空白: %q", raw)
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("hostfs: 路径必须是绝对路径: %q", raw)
	}
	if index := strings.IndexAny(raw, "\x00\n\r\t\"\\$:"); index >= 0 {
		return "", fmt.Errorf("hostfs: 路径包含不安全字符 %q: %q", raw[index], raw)
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return "", fmt.Errorf("hostfs: 路径不能包含 ..: %q", raw)
		}
	}
	cleaned := filepath.Clean(raw)
	if cleaned == "/" {
		return "", errors.New("hostfs: 不允许使用宿主根目录 /")
	}
	if cleaned == "/host" || strings.HasPrefix(cleaned, "/host/") {
		return "", fmt.Errorf("hostfs: %q 是管理器内部挂载路径，请填写宿主真实路径", raw)
	}
	for _, denied := range defaultDeniedPaths {
		if pathWithin(cleaned, denied) {
			return "", fmt.Errorf("hostfs: 路径 %q 位于系统目录 %q，禁止使用", raw, denied)
		}
	}
	return cleaned, nil
}

func pathWithin(path, root string) bool {
	if root == "/" {
		return true
	}
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

// Translate converts a host path to the manager-visible /host path. It applies
// lexical validation and denial rules but does not resolve symlinks.
func (fs *FS) Translate(hostPath string) (string, error) {
	cleaned, err := ValidateHostPath(hostPath)
	if err != nil {
		return "", err
	}
	if err := fs.checkDenied(cleaned); err != nil {
		return "", err
	}
	internal := filepath.Join(fs.hostRoot, strings.TrimPrefix(cleaned, "/"))
	if err := fs.ensureWithinRoot(internal); err != nil {
		return "", err
	}
	return internal, nil
}

func (fs *FS) ensureWithinRoot(path string) error {
	relative, err := filepath.Rel(fs.hostRoot, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return fmt.Errorf("hostfs: 路径 %s 逃逸出宿主根目录 %s", path, fs.hostRoot)
	}
	return nil
}

func (fs *FS) checkDenied(hostPath string) error {
	if hostPath == "/host" || strings.HasPrefix(hostPath, "/host/") {
		return fmt.Errorf("hostfs: %s 是管理器内部路径，禁止作为宿主路径", hostPath)
	}
	for _, denied := range defaultDeniedPaths {
		if pathWithin(hostPath, denied) {
			return fmt.Errorf("hostfs: 路径 %s 位于系统目录 %s，禁止使用", hostPath, denied)
		}
	}
	for _, denied := range fs.denied {
		if pathWithin(hostPath, denied) {
			return fmt.Errorf("hostfs: 路径 %s 位于保留目录 %s（Docker data-root 或额外禁止目录），禁止使用", hostPath, denied)
		}
	}
	if fs.dataDir != "" && pathWithin(hostPath, fs.dataDir) {
		return fmt.Errorf("hostfs: 路径 %s 位于管理器数据目录 %s，禁止使用", hostPath, fs.dataDir)
	}
	return nil
}

// resolve validates a host path, resolves symlinks in its deepest existing
// ancestor and returns the canonical internal path and canonical host path.
func (fs *FS) resolve(hostPath string) (string, string, error) {
	internal, err := fs.Translate(hostPath)
	if err != nil {
		return "", "", err
	}
	candidate := internal
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err == nil {
			if err := fs.ensureWithinRoot(resolved); err != nil {
				return "", "", fmt.Errorf("hostfs: 路径 %q 的符号链接逃逸出宿主根目录", hostPath)
			}
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			if err := fs.ensureWithinRoot(resolved); err != nil {
				return "", "", err
			}
			relative, err := filepath.Rel(fs.hostRoot, resolved)
			if err != nil {
				return "", "", fmt.Errorf("hostfs: 无法计算 %q 的相对路径: %w", hostPath, err)
			}
			resolvedHost := "/" + filepath.ToSlash(relative)
			if err := fs.checkDenied(resolvedHost); err != nil {
				return "", "", fmt.Errorf("hostfs: 路径 %q 的解析结果 %s 被拒绝: %w", hostPath, resolvedHost, err)
			}
			return resolved, resolvedHost, nil
		}
		if !os.IsNotExist(err) {
			return "", "", fmt.Errorf("hostfs: 无法解析路径 %q: %w", hostPath, err)
		}
		parent := filepath.Dir(candidate)
		if parent == candidate {
			return "", "", fmt.Errorf("hostfs: 无法解析路径 %q", hostPath)
		}
		missing = append(missing, filepath.Base(candidate))
		candidate = parent
	}
}

// Check inspects a host path. A missing path is reported with Exists=false and
// no error so callers can decide whether to create it.
func (fs *FS) Check(hostPath string) (PathInfo, error) {
	internal, resolvedHost, err := fs.resolve(hostPath)
	if err != nil {
		return PathInfo{}, err
	}
	info := PathInfo{
		HostPath:         hostPath,
		ResolvedHostPath: resolvedHost,
		InternalPath:     internal,
	}
	stat, err := os.Stat(internal)
	if err != nil {
		if os.IsNotExist(err) {
			return info, nil
		}
		return PathInfo{}, fmt.Errorf("hostfs: 无法读取路径 %q: %w", hostPath, err)
	}
	info.Exists = true
	info.IsDir = stat.IsDir()
	info.Mode = stat.Mode().Perm()
	if owner, ok := ownerOf(stat); ok {
		info.UID = owner.UID
		info.GID = owner.GID
	}
	if stat.IsDir() {
		if writable, err := probeDirWritable(internal); err == nil {
			info.Writable = writable
		}
	} else {
		if writable, err := probeFileWritable(internal); err == nil {
			info.Writable = writable
		}
	}
	return info, nil
}

// CheckWritable reports whether an existing host path is writable.
func (fs *FS) CheckWritable(hostPath string) (bool, error) {
	info, err := fs.Check(hostPath)
	if err != nil {
		return false, err
	}
	if !info.Exists {
		return false, fmt.Errorf("hostfs: 路径不存在: %s", hostPath)
	}
	return info.Writable, nil
}

// EnsureDir creates a host directory with the given mode when missing. An
// existing directory is only checked, never chowned or chmodded.
func (fs *FS) EnsureDir(hostPath string, mode os.FileMode, owner *Owner) (PathInfo, error) {
	if mode == 0 {
		mode = DefaultDirMode
	}
	if mode.Perm() != mode || mode == 0 {
		return PathInfo{}, fmt.Errorf("hostfs: 目录权限 %o 不合法", mode)
	}
	info, err := fs.Check(hostPath)
	if err != nil {
		return PathInfo{}, err
	}
	if info.Exists {
		if !info.IsDir {
			return PathInfo{}, fmt.Errorf("hostfs: 路径 %s 已存在但不是目录", hostPath)
		}
		return info, nil
	}
	internal, _, err := fs.resolve(hostPath)
	if err != nil {
		return PathInfo{}, err
	}
	if err := os.MkdirAll(internal, mode); err != nil {
		return PathInfo{}, fmt.Errorf("hostfs: 创建目录 %s 失败: %w", hostPath, err)
	}
	if err := os.Chmod(internal, mode); err != nil {
		return PathInfo{}, fmt.Errorf("hostfs: 设置目录 %s 权限失败: %w", hostPath, err)
	}
	if owner != nil {
		if owner.UID < 0 || owner.GID < 0 {
			return PathInfo{}, errors.New("hostfs: 目录归属 UID/GID 不能为负数")
		}
		if err := os.Chown(internal, owner.UID, owner.GID); err != nil {
			return PathInfo{}, fmt.Errorf("hostfs: 设置目录 %s 归属 %d:%d 失败: %w", hostPath, owner.UID, owner.GID, err)
		}
	}
	return fs.Check(hostPath)
}

// DiskFree returns free space and inode counts for the filesystem backing a
// host path. Missing leaf directories are resolved to their existing ancestor.
func (fs *FS) DiskFree(hostPath string) (DiskUsage, error) {
	internal, _, err := fs.resolve(hostPath)
	if err != nil {
		return DiskUsage{}, err
	}
	existing := internal
	for {
		if _, err := os.Stat(existing); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return DiskUsage{}, fmt.Errorf("hostfs: 无法检查路径 %q: %w", hostPath, err)
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return DiskUsage{}, fmt.Errorf("hostfs: 无法找到 %q 所在的文件系统", hostPath)
		}
		existing = parent
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(existing, &stat); err != nil {
		return DiskUsage{}, fmt.Errorf("hostfs: 读取 %q 所在文件系统失败: %w", hostPath, err)
	}
	blockSize := uint64(stat.Bsize)
	return DiskUsage{
		Path:           hostPath,
		TotalBytes:     stat.Blocks * blockSize,
		FreeBytes:      stat.Bfree * blockSize,
		AvailableBytes: stat.Bavail * blockSize,
		TotalInodes:    stat.Files,
		FreeInodes:     stat.Ffree,
	}, nil
}

// CheckDiskFree verifies that the filesystem backing hostPath has at least
// minFreeBytes available. A zero threshold disables the check.
func (fs *FS) CheckDiskFree(hostPath string, minFreeBytes uint64) (DiskUsage, error) {
	usage, err := fs.DiskFree(hostPath)
	if err != nil {
		return DiskUsage{}, err
	}
	if minFreeBytes > 0 && usage.AvailableBytes < minFreeBytes {
		return usage, fmt.Errorf("hostfs: %s 可用空间 %s，低于最低要求 %s", hostPath, formatBytes(usage.AvailableBytes), formatBytes(minFreeBytes))
	}
	return usage, nil
}

// SameDevice reports whether two existing host paths live on the same
// filesystem by comparing st_dev.
func (fs *FS) SameDevice(first, second string) (bool, error) {
	firstInternal, _, err := fs.resolve(first)
	if err != nil {
		return false, err
	}
	secondInternal, _, err := fs.resolve(second)
	if err != nil {
		return false, err
	}
	firstStat, err := os.Stat(firstInternal)
	if err != nil {
		return false, fmt.Errorf("hostfs: 无法读取 %q: %w", first, err)
	}
	secondStat, err := os.Stat(secondInternal)
	if err != nil {
		return false, fmt.Errorf("hostfs: 无法读取 %q: %w", second, err)
	}
	firstDevice, ok := deviceOf(firstStat)
	if !ok {
		return false, errors.New("hostfs: 当前平台无法读取 st_dev")
	}
	secondDevice, ok := deviceOf(secondStat)
	if !ok {
		return false, errors.New("hostfs: 当前平台无法读取 st_dev")
	}
	return firstDevice == secondDevice, nil
}

// CheckHardlinkGroup blocks a deployment when paths in one hardlink group are
// not on the same filesystem, because hardlinks and renames would silently
// degrade to copies.
func (fs *FS) CheckHardlinkGroup(paths ...string) error {
	if len(paths) < 2 {
		return nil
	}
	first := paths[0]
	for _, other := range paths[1:] {
		if strings.TrimSpace(other) == "" {
			continue
		}
		same, err := fs.SameDevice(first, other)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("hostfs: 路径 %s 与 %s 不在同一文件系统（st_dev 不同），硬链接和重命名会退化为复制", first, other)
		}
	}
	return nil
}

// ExpandPath expands the whitelisted path variables ${APPDATA}, ${DATA_ROOT}
// and ${STORAGE}, then validates the result as a host path.
func ExpandPath(raw string, vars PathVars) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", errors.New("hostfs: 路径模板不能为空")
	}
	replacements := []struct {
		token string
		value string
	}{
		{"${APPDATA}", strings.TrimSpace(vars.AppData)},
		{"${DATA_ROOT}", strings.TrimSpace(vars.DataRoot)},
		{"${STORAGE}", strings.TrimSpace(vars.StorageRoot)},
	}
	for _, replacement := range replacements {
		if !strings.Contains(value, replacement.token) {
			continue
		}
		if replacement.value == "" {
			return "", fmt.Errorf("hostfs: 无法展开 %s：对应变量未配置", replacement.token)
		}
		value = strings.ReplaceAll(value, replacement.token, replacement.value)
	}
	if start := strings.Index(value, "${"); start >= 0 {
		end := strings.Index(value[start:], "}")
		token := value[start:]
		if end >= 0 {
			token = value[start : start+end+1]
		}
		return "", fmt.Errorf("hostfs: 路径包含未知变量 %s", token)
	}
	return ValidateHostPath(value)
}

// AppDataPath returns the conventional appdata directory below a data root.
func AppDataPath(dataRoot string) string {
	dataRoot = strings.TrimSpace(dataRoot)
	if dataRoot == "" {
		return ""
	}
	return datalayout.AppDataDir(dataRoot)
}

func probeDirWritable(path string) (bool, error) {
	probe, err := os.CreateTemp(path, ".panel-write-probe-*")
	if err != nil {
		return false, err
	}
	name := probe.Name()
	if err := probe.Close(); err != nil {
		_ = os.Remove(name)
		return false, err
	}
	_ = os.Remove(name)
	return true, nil
}

func probeFileWritable(path string) (bool, error) {
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false, err
	}
	return true, file.Close()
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

func deviceOf(info os.FileInfo) (uint64, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(stat.Dev), true
}

func formatBytes(bytes uint64) string {
	const (
		kib = 1024
		mib = kib * 1024
		gib = mib * 1024
		tib = gib * 1024
	)
	switch {
	case bytes >= tib:
		return fmt.Sprintf("%.1f TiB", float64(bytes)/float64(tib))
	case bytes >= gib:
		return fmt.Sprintf("%.1f GiB", float64(bytes)/float64(gib))
	case bytes >= mib:
		return fmt.Sprintf("%.0f MiB", float64(bytes)/float64(mib))
	case bytes >= kib:
		return fmt.Sprintf("%.0f KiB", float64(bytes)/float64(kib))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}
