package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// extractFunc receives every archive entry after its checksum was verified
// (regular files are passed with a reader that yields the verified content).
type extractFunc func(header *tar.Header, content io.Reader) error

// walkArchive streams the archive, checks the archive sha256/size and every
// file sha256 against manifest, and calls extract for each entry when given.
// Regular file content is checked before extract sees it: files are buffered
// to a temp file first, so a corrupted backup never writes partial data.
func walkArchive(archivePath string, manifest *Manifest, extract extractFunc) error {
	file, err := os.Open(archivePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: 缺少 %s", ErrCorrupted, archiveName)
		}
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.Size() != manifest.ArchiveSize {
		return fmt.Errorf("%w: 归档大小不一致", ErrCorrupted)
	}
	archiveHash := sha256.New()
	gz, err := gzip.NewReader(io.TeeReader(file, archiveHash))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupted, err)
	}
	expected := map[string]FileEntry{}
	for _, entry := range manifest.Files {
		expected[entry.Path] = entry
	}
	seen := 0
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrCorrupted, err)
		}
		if header.Typeflag != tar.TypeReg {
			if extract != nil {
				if err := extract(header, nil); err != nil {
					return err
				}
			}
			continue
		}
		want, ok := expected[header.Name]
		if !ok || want.Size != header.Size {
			return fmt.Errorf("%w: %s 不在清单中", ErrCorrupted, header.Name)
		}
		tmp, err := os.CreateTemp("", "1nas-restore-*")
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(tmp, hash), tr)
		if copyErr == nil && hex.EncodeToString(hash.Sum(nil)) != want.SHA256 {
			copyErr = fmt.Errorf("%w: %s 校验和不一致", ErrCorrupted, header.Name)
		}
		if copyErr == nil && extract != nil {
			if _, err := tmp.Seek(0, io.SeekStart); err != nil {
				copyErr = err
			} else {
				copyErr = extract(header, tmp)
			}
		}
		tmp.Close()
		os.Remove(tmp.Name())
		if copyErr != nil {
			return copyErr
		}
		seen++
	}
	// Drain trailing gzip data so the archive hash covers the whole file.
	if _, err := io.Copy(io.Discard, file); err != nil {
		return err
	}
	if seen != len(manifest.Files) {
		return fmt.Errorf("%w: 归档缺少文件", ErrCorrupted)
	}
	if hex.EncodeToString(archiveHash.Sum(nil)) != manifest.ArchiveSHA256 {
		return fmt.Errorf("%w: 归档校验和不一致", ErrCorrupted)
	}
	return nil
}

// Restore verifies a backup and replaces each source directory with its
// archived content. targets maps Source.Name to the panel-visible path to
// restore into (normally the same paths that were backed up). Every
// directory is extracted next to its target first and swapped in only after
// all extractions succeeded; on any error the previous content stays.
func (s *Service) Restore(ctx context.Context, manifest *Manifest, targets map[string]string) error {
	return s.restore(ctx, manifest, targets, false)
}

// RestoreSources restores only the sources listed in targets; the other
// sources of the backup are verified but left untouched on disk (a manual
// restore brings back application data and keeps the current compose
// configuration). At least one source must be selected.
func (s *Service) RestoreSources(ctx context.Context, manifest *Manifest, targets map[string]string) error {
	selected := 0
	for _, source := range manifest.Sources {
		if strings.TrimSpace(targets[source.Name]) != "" {
			selected++
		}
	}
	if selected == 0 {
		return errors.New("没有选择要恢复的备份内容")
	}
	return s.restore(ctx, manifest, targets, true)
}

func (s *Service) restore(ctx context.Context, manifest *Manifest, targets map[string]string, partial bool) error {
	dir, err := s.instanceDir(manifest.InstanceID)
	if err != nil {
		return err
	}
	archivePath := filepath.Join(dir, manifest.ID, archiveName)
	if err := walkArchive(archivePath, manifest, nil); err != nil {
		return err
	}
	plans := map[string]*restorePlan{}
	skipped := map[string]bool{}
	for _, source := range manifest.Sources {
		target, ok := targets[source.Name]
		if !ok || strings.TrimSpace(target) == "" {
			if partial {
				skipped[sourcePrefix(source)] = true
				continue
			}
			return fmt.Errorf("没有指定 %s 的恢复位置", source.Name)
		}
		target = filepath.Clean(target)
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		staging := target + ".restore-" + manifest.ID
		_ = os.RemoveAll(staging)
		if err := os.Mkdir(staging, 0o750); err != nil {
			return err
		}
		plans[sourcePrefix(source)] = &restorePlan{prefix: sourcePrefix(source), target: target, staging: staging, previous: target + ".pre-restore-" + manifest.ID}
	}
	cleanupStaging := func() {
		for _, p := range plans {
			_ = os.RemoveAll(p.staging)
		}
	}
	type dirMeta struct {
		path   string
		header tar.Header
	}
	var dirs []dirMeta
	err = walkArchive(archivePath, manifest, func(header *tar.Header, content io.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		prefix, rel, _ := strings.Cut(strings.TrimSuffix(header.Name, "/"), "/")
		p, ok := plans[prefix]
		if !ok && skipped[prefix] {
			// Not selected: walkArchive already verified the content and
			// discards the buffered copy.
			return nil
		}
		if !ok {
			return fmt.Errorf("%w: 未知的备份来源 %s", ErrCorrupted, prefix)
		}
		target, err := extractEntry(p.staging, rel, header, content)
		if err == nil && header.Typeflag == tar.TypeDir {
			dirs = append(dirs, dirMeta{path: target, header: *header})
		}
		return err
	})
	if err == nil {
		// Directory permissions last: a read-only directory must not block
		// writing its children.
		for i := len(dirs) - 1; i >= 0 && err == nil; i-- {
			err = applyMeta(dirs[i].path, &dirs[i].header)
		}
	}
	if err != nil {
		cleanupStaging()
		return err
	}
	// Swap every directory in; roll back the swaps already done on failure.
	var swapped []*restorePlan
	for _, p := range plans {
		if _, err := os.Lstat(p.target); err == nil {
			_ = os.RemoveAll(p.previous)
			if err := os.Rename(p.target, p.previous); err != nil {
				err = fmt.Errorf("替换 %s 失败: %w", p.target, err)
				rollbackSwaps(swapped)
				cleanupStaging()
				return err
			}
		} else {
			p.previous = ""
		}
		if err := os.Rename(p.staging, p.target); err != nil {
			if p.previous != "" {
				_ = os.Rename(p.previous, p.target)
			}
			rollbackSwaps(swapped)
			cleanupStaging()
			return fmt.Errorf("恢复 %s 失败: %w", p.target, err)
		}
		swapped = append(swapped, p)
	}
	for _, p := range swapped {
		if p.previous != "" {
			_ = os.RemoveAll(p.previous)
		}
	}
	return nil
}

type restorePlan struct {
	prefix, target, staging, previous string
}

// rollbackSwaps undoes completed swaps in reverse order.
func rollbackSwaps(swapped []*restorePlan) {
	for i := len(swapped) - 1; i >= 0; i-- {
		p := swapped[i]
		_ = os.RemoveAll(p.target)
		if p.previous != "" {
			_ = os.Rename(p.previous, p.target)
		}
	}
}

// extractEntry writes one entry below root. Paths are confined to root and no
// parent component may be a symlink, so archived symlinks cannot redirect
// later writes outside the directory.
func extractEntry(root, rel string, header *tar.Header, content io.Reader) (string, error) {
	if rel == "" {
		if header.Typeflag == tar.TypeDir {
			return root, nil
		}
		return "", fmt.Errorf("%w: 条目 %s 不合法", ErrCorrupted, header.Name)
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
		return "", fmt.Errorf("%w: 条目路径越界 %s", ErrCorrupted, header.Name)
	}
	target := filepath.Join(root, filepath.FromSlash(clean))
	if err := ensureRealParents(root, filepath.Dir(target)); err != nil {
		return "", err
	}
	switch header.Typeflag {
	case tar.TypeDir:
		if info, err := os.Lstat(target); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return "", fmt.Errorf("%w: %s 不是目录", ErrCorrupted, header.Name)
		}
		return target, os.MkdirAll(target, 0o750)
	case tar.TypeSymlink:
		if err := os.Symlink(header.Linkname, target); err != nil {
			return "", err
		}
		if os.Geteuid() == 0 {
			_ = os.Lchown(target, header.Uid, header.Gid)
		}
		return target, nil
	case tar.TypeReg:
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(file, content)
		closeErr := file.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		return target, applyMeta(target, header)
	default:
		return target, nil
	}
}

func ensureRealParents(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return fmt.Errorf("%w: 路径越界", ErrCorrupted)
	}
	current := root
	if rel == "." {
		return nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(current, 0o750); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s 不是目录", ErrCorrupted, current)
		}
	}
	return nil
}

func applyMeta(target string, header *tar.Header) error {
	if os.Geteuid() == 0 {
		_ = os.Lchown(target, header.Uid, header.Gid)
	}
	if err := os.Chmod(target, os.FileMode(header.Mode).Perm()); err != nil {
		return err
	}
	return os.Chtimes(target, header.ModTime, header.ModTime)
}
