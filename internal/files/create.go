package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// CreateFile creates a new regular file below root without overwriting any
// existing entry. Content is optional; when non-empty it is validated against
// MaxEditBytes and UTF-8 text checks.
func (s *Service) CreateFile(ctx context.Context, rootID, raw, content string) (*Entry, error) {
	root, err := s.findRoot(ctx, rootID)
	if err != nil {
		return nil, err
	}
	if err := s.ensureWritable(root); err != nil {
		return nil, err
	}
	parent, name, parts, err := s.resolveNew(root, raw)
	if err != nil {
		return nil, err
	}
	body := []byte(content)
	if len(body) > 0 {
		if int64(len(body)) > s.maxEditBytes {
			return nil, fmt.Errorf("%w: 初始内容超过 %d 字节限制", ErrTooLarge, s.maxEditBytes)
		}
		if err := validateTextBytes(body); err != nil {
			return nil, err
		}
	}
	destination := filepath.Join(parent, name)
	if !withinPath(destination, root.base) {
		return nil, fmt.Errorf("%w: 路径不在根目录内", ErrPathEscape)
	}
	if _, err := os.Lstat(destination); err == nil {
		return nil, fmt.Errorf("%w: %s", ErrConflict, name)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	file, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("%w: %s", ErrConflict, name)
		}
		return nil, fmt.Errorf("%w: 创建文件失败: %v", ErrInvalidPath, err)
	}
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(destination)
	}
	if len(body) > 0 {
		if _, err := file.Write(body); err != nil {
			cleanup()
			return nil, fmt.Errorf("%w: 写入文件失败: %v", ErrInvalidPath, err)
		}
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return nil, fmt.Errorf("%w: 同步文件失败: %v", ErrInvalidPath, err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(destination)
		return nil, fmt.Errorf("%w: 关闭文件失败: %v", ErrInvalidPath, err)
	}
	info, err := os.Lstat(destination)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	entry := entryFromInfo(info, name, slashPath(parts))
	return &entry, nil
}
