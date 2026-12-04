package files

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// DefaultMaxArchiveBytes is the default uncompressed byte limit for a single
	// ZIP compress, stream-download or extract operation (4 GiB).
	DefaultMaxArchiveBytes int64 = 4 << 30
	// DefaultMaxArchiveEntries caps how many entries one ZIP archive may hold.
	DefaultMaxArchiveEntries = 50_000
	// DefaultMaxArchiveInputs caps how many source paths one compress/download call accepts.
	DefaultMaxArchiveInputs = 1000
)

// CompressOptions describes a ZIP archive creation request.
type CompressOptions struct {
	Paths     []string
	Target    string
	Overwrite bool
}

// CompressResult reports the created ZIP file and archive statistics.
type CompressResult struct {
	Entry      Entry `json:"entry"`
	FileCount  int   `json:"fileCount"`
	TotalBytes int64 `json:"totalBytes"`
}

// ExtractOptions describes a ZIP extraction request.
type ExtractOptions struct {
	Path      string
	TargetDir string
	Overwrite bool
}

// ExtractResult reports where a ZIP archive was extracted and its statistics.
type ExtractResult struct {
	TargetDir  string `json:"targetDir"`
	FileCount  int    `json:"fileCount"`
	TotalBytes int64  `json:"totalBytes"`
}

// ZipStreamPlan holds pre-validated sources for streaming a ZIP download.
type ZipStreamPlan struct {
	Filename   string
	rootBase   string
	sources    []zipSource
	maxEntries int
	maxBytes   int64
}

type zipSource struct {
	resolved    string
	parts       []string
	archiveName string
}

// MaxArchiveBytesFromEnv reads PANEL_MAX_ARCHIVE_BYTES, falling back to the
// 4 GiB default when unset or invalid.
func MaxArchiveBytesFromEnv() int64 {
	raw := strings.TrimSpace(os.Getenv("PANEL_MAX_ARCHIVE_BYTES"))
	if raw == "" {
		return DefaultMaxArchiveBytes
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return DefaultMaxArchiveBytes
	}
	return value
}

var incompressibleExtensions = map[string]struct{}{
	".zip": {}, ".gz": {}, ".tgz": {}, ".7z": {}, ".rar": {}, ".xz": {}, ".bz2": {}, ".zst": {},
	".jpg": {}, ".jpeg": {}, ".png": {}, ".webp": {}, ".avif": {}, ".gif": {}, ".heic": {},
	".mp4": {}, ".mkv": {}, ".mov": {}, ".webm": {}, ".m4v": {}, ".avi": {},
	".mp3": {}, ".aac": {}, ".m4a": {}, ".flac": {}, ".ogg": {}, ".opus": {},
	".pdf": {}, ".woff": {}, ".woff2": {},
}

func zipMethodForName(name string) uint16 {
	ext := strings.ToLower(filepath.Ext(name))
	if _, ok := incompressibleExtensions[ext]; ok {
		return zip.Store
	}
	return zip.Deflate
}

func isZipFilename(name string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(name)), ".zip")
}

func isPanelTempName(name string) bool {
	return strings.HasPrefix(name, ".panel-zip-") ||
		strings.HasPrefix(name, ".panel-upload-") ||
		strings.HasPrefix(name, ".panel-edit-")
}

// Compress packs one or more files/directories below root into a ZIP archive.
func (s *Service) Compress(ctx context.Context, rootID string, opts CompressOptions) (*CompressResult, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	parent, name, destParts, err := s.resolveNew(root, opts.Target)
	if err != nil {
		return nil, err
	}
	if !isZipFilename(name) {
		return nil, fmt.Errorf("%w: 压缩包文件名必须以 .zip 结尾", ErrInvalidPath)
	}
	destination := filepath.Join(parent, name)
	if !withinPath(destination, root.base) {
		return nil, fmt.Errorf("%w: 路径不在根目录内", ErrPathEscape)
	}
	if info, err := os.Lstat(destination); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("%w: 目标路径是一个目录，无法覆盖", ErrConflict)
		}
		if !opts.Overwrite {
			return nil, fmt.Errorf("%w: %s", ErrConflict, name)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}

	sources, err := s.prepareZipSources(root, opts.Paths, destination)
	if err != nil {
		return nil, err
	}

	temp, err := os.CreateTemp(parent, ".panel-zip-*")
	if err != nil {
		return nil, fmt.Errorf("%w: 无法创建临时压缩文件: %v", ErrInvalidPath, err)
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}

	zw := zip.NewWriter(temp)
	skip := map[string]bool{
		filepath.Clean(tempName): true,
	}
	fileCount, totalBytes, err := writeZipSources(ctx, zw, root.base, sources, skip, s.maxArchiveEntries, s.maxArchiveBytes)
	if err != nil {
		_ = zw.Close()
		cleanup()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 完成压缩文件失败: %v", ErrInvalidPath, err)
	}
	if err := temp.Chmod(0o644); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 设置压缩文件权限失败: %v", ErrInvalidPath, err)
	}
	if err := temp.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 同步压缩文件失败: %v", ErrInvalidPath, err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return nil, fmt.Errorf("%w: 关闭压缩文件失败: %v", ErrInvalidPath, err)
	}
	if !opts.Overwrite {
		if _, err := os.Lstat(destination); err == nil {
			_ = os.Remove(tempName)
			return nil, fmt.Errorf("%w: %s", ErrConflict, name)
		}
	}
	if err := os.Rename(tempName, destination); err != nil {
		_ = os.Remove(tempName)
		return nil, fmt.Errorf("%w: 保存压缩文件失败: %v", ErrInvalidPath, err)
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(info, name, slashPath(destParts))
	return &CompressResult{
		Entry:      entry,
		FileCount:  fileCount,
		TotalBytes: totalBytes,
	}, nil
}

// PrepareZipStream validates the root and all requested paths before headers
// are written for a streaming ZIP download. Read-only roots are allowed.
func (s *Service) PrepareZipStream(ctx context.Context, rootID string, rawPaths []string, requestedName string) (*ZipStreamPlan, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	sources, err := s.prepareZipSources(root, rawPaths, "")
	if err != nil {
		return nil, err
	}
	filename := normalizeZipDownloadName(requestedName, sources)
	return &ZipStreamPlan{
		Filename:   filename,
		rootBase:   root.base,
		sources:    sources,
		maxEntries: s.maxArchiveEntries,
		maxBytes:   s.maxArchiveBytes,
	}, nil
}

// WriteTo streams the prepared ZIP archive into w.
func (p *ZipStreamPlan) WriteTo(ctx context.Context, w io.Writer) (int, int64, error) {
	zw := zip.NewWriter(w)
	fileCount, totalBytes, err := writeZipSources(ctx, zw, p.rootBase, p.sources, nil, p.maxEntries, p.maxBytes)
	if err != nil {
		_ = zw.Close()
		return fileCount, totalBytes, err
	}
	if err := zw.Close(); err != nil {
		return fileCount, totalBytes, fmt.Errorf("%w: 输出压缩流失败: %v", ErrInvalidPath, err)
	}
	return fileCount, totalBytes, nil
}

func normalizeZipDownloadName(requested string, sources []zipSource) string {
	name := strings.TrimSpace(requested)
	if name != "" {
		name = strings.ReplaceAll(name, "\\", "/")
		name = path.Base(name)
		if err := validateName(name); err != nil {
			name = ""
		}
	}
	if name == "" {
		if len(sources) == 1 {
			base := sources[0].parts[len(sources[0].parts)-1]
			ext := filepath.Ext(base)
			if ext != "" && len(ext) < len(base) {
				base = strings.TrimSuffix(base, ext)
			}
			name = base + ".zip"
		} else {
			name = "archive.zip"
		}
	}
	if !isZipFilename(name) {
		name += ".zip"
	}
	return name
}

func (s *Service) prepareZipSources(root *rootView, rawPaths []string, destAbs string) ([]zipSource, error) {
	if len(rawPaths) == 0 {
		return nil, fmt.Errorf("%w: 请至少选择一个要压缩的文件或文件夹", ErrInvalidPath)
	}
	if len(rawPaths) > DefaultMaxArchiveInputs {
		return nil, fmt.Errorf("%w: 单次最多选择 %d 个项目", ErrInvalidPath, DefaultMaxArchiveInputs)
	}
	seenResolved := make(map[string]struct{}, len(rawPaths))
	sources := make([]zipSource, 0, len(rawPaths))
	baseCounts := make(map[string]int, len(rawPaths))
	for _, raw := range rawPaths {
		resolved, parts, err := s.resolveExisting(root, raw)
		if err != nil {
			return nil, err
		}
		if len(parts) == 0 {
			return nil, fmt.Errorf("%w: 不能直接压缩整个根目录", ErrInvalidPath)
		}
		cleanResolved := filepath.Clean(resolved)
		if _, dup := seenResolved[cleanResolved]; dup {
			continue
		}
		if destAbs != "" && withinPath(destAbs, cleanResolved) {
			return nil, fmt.Errorf("%w: 不能将压缩包保存到待压缩目录内部", ErrInvalidPath)
		}
		seenResolved[cleanResolved] = struct{}{}
		base := parts[len(parts)-1]
		baseCounts[base]++
		sources = append(sources, zipSource{
			resolved: cleanResolved,
			parts:    parts,
		})
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("%w: 请至少选择一个要压缩的文件或文件夹", ErrInvalidPath)
	}
	hasCollision := false
	for _, count := range baseCounts {
		if count > 1 {
			hasCollision = true
			break
		}
	}
	for index := range sources {
		if hasCollision {
			sources[index].archiveName = slashPath(sources[index].parts)
		} else {
			sources[index].archiveName = sources[index].parts[len(sources[index].parts)-1]
		}
	}
	return sources, nil
}

type zipWalkState struct {
	ctx        context.Context
	zw         *zip.Writer
	rootBase   string
	skip       map[string]bool
	maxEntries int
	maxBytes   int64
	entries    int
	fileCount  int
	totalBytes int64
}

func writeZipSources(
	ctx context.Context,
	zw *zip.Writer,
	rootBase string,
	sources []zipSource,
	skip map[string]bool,
	maxEntries int,
	maxBytes int64,
) (int, int64, error) {
	state := &zipWalkState{
		ctx:        ctx,
		zw:         zw,
		rootBase:   rootBase,
		skip:       skip,
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
	for _, src := range sources {
		if err := state.addPath(src.resolved, src.archiveName, map[string]bool{}); err != nil {
			return state.fileCount, state.totalBytes, err
		}
	}
	return state.fileCount, state.totalBytes, nil
}

func (st *zipWalkState) addPath(source, archiveName string, stack map[string]bool) error {
	if err := st.ctx.Err(); err != nil {
		return err
	}
	cleanSource := filepath.Clean(source)
	if st.skip[cleanSource] {
		return nil
	}
	if stack[cleanSource] {
		return fmt.Errorf("%w: 符号链接或目录形成循环", ErrInvalidPath)
	}
	stack[cleanSource] = true
	defer delete(stack, cleanSource)

	info, err := os.Lstat(cleanSource)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(cleanSource)
		if err != nil {
			return fmt.Errorf("%w: 无法解析符号链接: %v", ErrInvalidPath, err)
		}
		if !withinPath(resolved, st.rootBase) {
			return fmt.Errorf("%w: 符号链接指向根目录之外", ErrPathEscape)
		}
		return st.addPath(resolved, archiveName, stack)
	}
	if info.IsDir() {
		st.entries++
		if st.maxEntries > 0 && st.entries > st.maxEntries {
			return fmt.Errorf("%w: 压缩项目数超过 %d 上限", ErrTooLarge, st.maxEntries)
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return fmt.Errorf("%w: 构造目录头失败: %v", ErrInvalidPath, err)
		}
		header.Name = strings.TrimSuffix(archiveName, "/") + "/"
		header.Method = zip.Store
		if _, err := st.zw.CreateHeader(header); err != nil {
			return fmt.Errorf("%w: 写入目录条目失败: %v", ErrInvalidPath, err)
		}
		children, err := os.ReadDir(cleanSource)
		if err != nil {
			return fmt.Errorf("%w: 读取目录失败: %v", ErrInvalidPath, err)
		}
		for _, child := range children {
			childName := child.Name()
			if cleanSource == st.rootBase && childName == trashDirName {
				continue
			}
			if isPanelTempName(childName) {
				continue
			}
			childPath := filepath.Join(cleanSource, childName)
			if st.skip[filepath.Clean(childPath)] {
				continue
			}
			if err := st.addPath(childPath, path.Join(archiveName, childName), stack); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: 不支持压缩非常规文件 %s", ErrUnsupported, filepath.Base(cleanSource))
	}
	st.entries++
	if st.maxEntries > 0 && st.entries > st.maxEntries {
		return fmt.Errorf("%w: 压缩项目数超过 %d 上限", ErrTooLarge, st.maxEntries)
	}
	if st.maxBytes > 0 && info.Size() > st.maxBytes-st.totalBytes {
		return fmt.Errorf("%w: 待压缩文件总大小超过 %d 字节上限", ErrTooLarge, st.maxBytes)
	}
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return fmt.Errorf("%w: 构造文件头失败: %v", ErrInvalidPath, err)
	}
	header.Name = archiveName
	header.Method = zipMethodForName(archiveName)
	writer, err := st.zw.CreateHeader(header)
	if err != nil {
		return fmt.Errorf("%w: 写入压缩条目失败: %v", ErrInvalidPath, err)
	}
	srcFile, err := os.Open(cleanSource)
	if err != nil {
		return fmt.Errorf("%w: 打开文件失败: %v", ErrInvalidPath, err)
	}
	defer srcFile.Close()

	var reader io.Reader = &contextReader{ctx: st.ctx, r: srcFile}
	if st.maxBytes > 0 {
		remaining := st.maxBytes - st.totalBytes
		reader = io.LimitReader(reader, remaining+1)
	}
	written, err := io.Copy(writer, reader)
	if err != nil {
		return fmt.Errorf("%w: 压缩文件失败: %v", ErrInvalidPath, err)
	}
	if st.maxBytes > 0 && st.totalBytes+written > st.maxBytes {
		return fmt.Errorf("%w: 待压缩文件总大小超过 %d 字节上限", ErrTooLarge, st.maxBytes)
	}
	st.fileCount++
	st.totalBytes += written
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *contextReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

// Extract safely extracts a ZIP archive below root into targetDir (created if
// missing). It rejects zip-slip paths, symlinks inside the archive, and archives
// exceeding entry or uncompressed byte caps.
func (s *Service) Extract(ctx context.Context, rootID string, opts ExtractOptions) (*ExtractResult, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	resolvedArchive, parts, err := s.resolveExisting(root, opts.Path)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("%w: 必须指定一个 ZIP 文件", ErrInvalidPath)
	}
	archiveInfo, err := os.Stat(resolvedArchive)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	if archiveInfo.IsDir() || !archiveInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: 仅支持解压普通 ZIP 文件", ErrUnsupported)
	}
	if !isZipFilename(parts[len(parts)-1]) {
		return nil, fmt.Errorf("%w: 仅支持解压 .zip 格式压缩包", ErrUnsupported)
	}

	targetParts, err := splitRel(opts.TargetDir)
	if err != nil {
		return nil, err
	}

	reader, err := zip.OpenReader(resolvedArchive)
	if err != nil {
		return nil, fmt.Errorf("%w: 无法读取 ZIP 文件: %v", ErrUnsupported, err)
	}
	defer reader.Close()

	if s.maxArchiveEntries > 0 && len(reader.File) > s.maxArchiveEntries {
		return nil, fmt.Errorf("%w: 压缩包内项目数超过 %d 上限", ErrTooLarge, s.maxArchiveEntries)
	}

	type plannedEntry struct {
		file  *zip.File
		parts []string
		isDir bool
	}
	planned := make([]plannedEntry, 0, len(reader.File))
	var declaredBytes uint64
	for _, f := range reader.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: 压缩包包含符号链接，已拒绝解压", ErrUnsupported)
		}
		if err := validateZipEntryRawName(f.Name); err != nil {
			return nil, err
		}
		entryParts, err := splitRel(f.Name)
		if err != nil {
			return nil, err
		}
		if len(entryParts) == 0 {
			continue
		}
		for _, segment := range entryParts {
			if err := validateName(segment); err != nil {
				return nil, err
			}
		}
		isDir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") || strings.HasSuffix(f.Name, "\\")
		if !isDir {
			if s.maxArchiveBytes > 0 {
				if f.UncompressedSize64 > uint64(s.maxArchiveBytes) || declaredBytes+f.UncompressedSize64 > uint64(s.maxArchiveBytes) {
					return nil, fmt.Errorf("%w: 解压总大小超过 %d 字节上限", ErrTooLarge, s.maxArchiveBytes)
				}
				declaredBytes += f.UncompressedSize64
			}
		}
		planned = append(planned, plannedEntry{file: f, parts: entryParts, isDir: isDir})
	}

	targetDirAbs, err := ensureExtractDir(root.base, targetParts)
	if err != nil {
		return nil, err
	}

	// Pre-flight conflict & symlink checks before writing any files.
	for _, item := range planned {
		current := targetDirAbs
		for _, parentSeg := range item.parts[:len(item.parts)-1] {
			current = filepath.Join(current, parentSeg)
			pInfo, pErr := os.Lstat(current)
			if pErr == nil {
				if pInfo.Mode()&os.ModeSymlink != 0 {
					return nil, fmt.Errorf("%w: 解压路径包含符号链接", ErrPathEscape)
				}
				if !pInfo.IsDir() {
					return nil, fmt.Errorf("%w: %s 已存在且不是目录", ErrConflict, parentSeg)
				}
			} else if !errors.Is(pErr, fs.ErrNotExist) {
				return nil, fmt.Errorf("%w: %v", ErrInvalidPath, pErr)
			}
		}
		destPath := joinUnder(targetDirAbs, item.parts)
		if !withinPath(destPath, targetDirAbs) {
			return nil, fmt.Errorf("%w: 解压路径逃逸目标目录", ErrPathEscape)
		}
		info, err := os.Lstat(destPath)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("%w: 目标路径存在符号链接，已拒绝覆盖", ErrPathEscape)
			}
			if item.isDir {
				if !info.IsDir() {
					return nil, fmt.Errorf("%w: %s 已存在且不是目录", ErrConflict, slashPath(item.parts))
				}
				continue
			}
			if info.IsDir() {
				return nil, fmt.Errorf("%w: %s 已存在同名目录", ErrConflict, slashPath(item.parts))
			}
			if !opts.Overwrite {
				return nil, fmt.Errorf("%w: %s", ErrConflict, slashPath(item.parts))
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
		}
	}

	var fileCount int
	var totalBytes int64
	for _, item := range planned {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if item.isDir {
			if _, err := ensureExtractDir(targetDirAbs, item.parts); err != nil {
				return nil, err
			}
			continue
		}
		parentAbs, err := ensureExtractDir(targetDirAbs, item.parts[:len(item.parts)-1])
		if err != nil {
			return nil, err
		}
		destPath := filepath.Join(parentAbs, item.parts[len(item.parts)-1])
		if !withinPath(destPath, targetDirAbs) {
			return nil, fmt.Errorf("%w: 解压路径逃逸目标目录", ErrPathEscape)
		}
		if info, err := os.Lstat(destPath); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("%w: 目标路径存在符号链接，已拒绝覆盖", ErrPathEscape)
			}
			if info.IsDir() {
				return nil, fmt.Errorf("%w: %s 已存在同名目录", ErrConflict, slashPath(item.parts))
			}
			if !opts.Overwrite {
				return nil, fmt.Errorf("%w: %s", ErrConflict, slashPath(item.parts))
			}
		}

		rc, err := item.file.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: 打开压缩条目失败: %v", ErrUnsupported, err)
		}
		perm := item.file.Mode().Perm()
		if perm == 0 {
			perm = 0o644
		}
		flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
		if !opts.Overwrite {
			flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
		}
		outFile, err := os.OpenFile(destPath, flags, perm)
		if err != nil {
			_ = rc.Close()
			if errors.Is(err, fs.ErrExist) {
				return nil, fmt.Errorf("%w: %s", ErrConflict, slashPath(item.parts))
			}
			return nil, fmt.Errorf("%w: 写入解压文件失败: %v", ErrInvalidPath, err)
		}
		var src io.Reader = &contextReader{ctx: ctx, r: rc}
		if s.maxArchiveBytes > 0 {
			remaining := s.maxArchiveBytes - totalBytes
			src = io.LimitReader(src, remaining+1)
		}
		written, copyErr := io.Copy(outFile, src)
		closeSrcErr := rc.Close()
		closeOutErr := outFile.Close()
		if copyErr != nil {
			_ = os.Remove(destPath)
			return nil, fmt.Errorf("%w: 解压文件失败: %v", ErrInvalidPath, copyErr)
		}
		if closeSrcErr != nil {
			_ = os.Remove(destPath)
			return nil, fmt.Errorf("%w: 读取压缩流失败: %v", ErrUnsupported, closeSrcErr)
		}
		if closeOutErr != nil {
			_ = os.Remove(destPath)
			return nil, fmt.Errorf("%w: 保存解压文件失败: %v", ErrInvalidPath, closeOutErr)
		}
		if s.maxArchiveBytes > 0 && totalBytes+written > s.maxArchiveBytes {
			_ = os.Remove(destPath)
			return nil, fmt.Errorf("%w: 解压总大小超过 %d 字节上限", ErrTooLarge, s.maxArchiveBytes)
		}
		if !item.file.Modified.IsZero() {
			_ = os.Chtimes(destPath, item.file.Modified, item.file.Modified)
		}
		fileCount++
		totalBytes += written
	}

	return &ExtractResult{
		TargetDir:  slashPath(targetParts),
		FileCount:  fileCount,
		TotalBytes: totalBytes,
	}, nil
}

func validateZipEntryRawName(raw string) error {
	if strings.ContainsRune(raw, 0) {
		return fmt.Errorf("%w: 压缩包路径包含空字符", ErrPathEscape)
	}
	normalized := strings.ReplaceAll(raw, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return fmt.Errorf("%w: 压缩包不能包含绝对路径", ErrPathEscape)
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return fmt.Errorf("%w: 压缩包包含非法驱动器路径", ErrPathEscape)
	}
	return nil
}

// ensureExtractDir creates any missing segments below base and refuses to
// follow symlinks along the path.
func ensureExtractDir(base string, parts []string) (string, error) {
	current := base
	for _, part := range parts {
		next := filepath.Join(current, part)
		info, err := os.Lstat(next)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("%w: 解压路径包含符号链接", ErrPathEscape)
			}
			if !info.IsDir() {
				return "", fmt.Errorf("%w: 路径不是目录", ErrConflict)
			}
			current = next
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %v", ErrInvalidPath, err)
		}
		if err := os.Mkdir(next, 0o750); err != nil {
			return "", fmt.Errorf("%w: 创建解压目录失败: %v", ErrInvalidPath, err)
		}
		current = next
	}
	if !withinPath(current, base) {
		return "", fmt.Errorf("%w: 解压目录不在根目录内", ErrPathEscape)
	}
	return current, nil
}
