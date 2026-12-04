package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Service manages the backups stored under Root.
type Service struct {
	Root string
	Now  func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) instanceDir(instanceID string) (string, error) {
	if !idPattern.MatchString(instanceID) {
		return "", fmt.Errorf("实例 ID %q 不合法", instanceID)
	}
	if strings.TrimSpace(s.Root) == "" {
		return "", errors.New("未配置备份目录")
	}
	return filepath.Join(s.Root, instanceID), nil
}

// sourcePrefix is the archive directory of source i.
func sourcePrefix(source Source) string {
	name := strings.NewReplacer(":", "-", "/", "-", "\\", "-", "..", "-").Replace(source.Name)
	return name
}

// Create archives every source into a new backup. Missing source directories
// are recorded as empty (a mount that was never written to). Callers stop the
// application first so databases are consistent on disk.
func (s *Service) Create(ctx context.Context, params CreateParams) (*Manifest, error) {
	dir, err := s.instanceDir(params.InstanceID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, source := range params.Sources {
		prefix := sourcePrefix(source)
		if prefix == "" || seen[prefix] {
			return nil, fmt.Errorf("备份来源 %q 重复或为空", source.Name)
		}
		seen[prefix] = true
	}
	id, err := newID(s.now())
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("创建备份目录失败: %w", err)
	}
	staging, err := os.MkdirTemp(dir, ".incoming-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)

	manifest := &Manifest{Schema: schema, ID: id, InstanceID: params.InstanceID, AppID: params.AppID, AppVersion: params.AppVersion, Reason: params.Reason, CreatedAt: s.now(), Sources: params.Sources, Files: []FileEntry{}}
	archive, err := os.OpenFile(filepath.Join(staging, archiveName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	counter := &countingWriter{w: io.MultiWriter(archive, hash)}
	gz := gzip.NewWriter(counter)
	tw := tar.NewWriter(gz)
	writeErr := func() error {
		for _, source := range params.Sources {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := addSource(tw, source, manifest); err != nil {
				return fmt.Errorf("备份 %s 失败: %w", source.Name, err)
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		return gz.Close()
	}()
	closeErr := archive.Close()
	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	manifest.ArchiveSize = counter.n
	manifest.ArchiveSHA256 = hex.EncodeToString(hash.Sum(nil))
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(staging, manifestName), append(body, '\n'), 0o640); err != nil {
		return nil, err
	}
	if err := os.Rename(staging, filepath.Join(dir, id)); err != nil {
		return nil, err
	}
	return manifest, nil
}

func addSource(tw *tar.Writer, source Source, manifest *Manifest) error {
	prefix := sourcePrefix(source)
	root := filepath.Clean(source.Path)
	info, err := os.Lstat(root)
	if errors.Is(err, os.ErrNotExist) {
		return tw.WriteHeader(&tar.Header{Name: prefix + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: time.Unix(0, 0), Format: tar.FormatPAX})
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录", source.HostPath)
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := prefix
		if rel != "." {
			name = prefix + "/" + filepath.ToSlash(rel)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = name
		header.Format = tar.FormatPAX
		header.Uname, header.Gname = "", ""
		switch {
		case info.IsDir():
			header.Name += "/"
			return tw.WriteHeader(header)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			header.Linkname = target
			return tw.WriteHeader(header)
		case info.Mode().IsRegular():
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			if err := tw.WriteHeader(header); err != nil {
				return err
			}
			hash := sha256.New()
			written, err := io.Copy(io.MultiWriter(tw, hash), file)
			if err != nil {
				return err
			}
			if written != header.Size {
				return fmt.Errorf("%s 在备份过程中被修改", name)
			}
			manifest.Files = append(manifest.Files, FileEntry{Path: name, Size: written, SHA256: hex.EncodeToString(hash.Sum(nil))})
			return nil
		default:
			// Sockets, pipes and devices cannot be restored meaningfully.
			return nil
		}
	})
}

// List returns the backups of an instance, newest first. Unreadable entries
// are skipped.
func (s *Service) List(instanceID string) ([]Manifest, error) {
	dir, err := s.instanceDir(instanceID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Manifest{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Manifest{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		manifest, err := readManifest(filepath.Join(dir, entry.Name()))
		if err != nil || manifest.InstanceID != instanceID {
			continue
		}
		out = append(out, *manifest)
	}
	// Newest first. IDs only carry second precision plus a random suffix,
	// so order by the creation time and fall back to the ID.
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Get returns one backup.
func (s *Service) Get(instanceID, backupID string) (*Manifest, error) {
	dir, err := s.instanceDir(instanceID)
	if err != nil {
		return nil, err
	}
	if !idPattern.MatchString(backupID) {
		return nil, ErrNotFound
	}
	manifest, err := readManifest(filepath.Join(dir, backupID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	return manifest, err
}

// Prune deletes the oldest backups beyond keep (keep <= 0 keeps everything).
// The backup named except is never deleted.
func (s *Service) Prune(instanceID string, keep int, except string) (int, error) {
	if keep <= 0 {
		return 0, nil
	}
	list, err := s.List(instanceID)
	if err != nil {
		return 0, err
	}
	dir, _ := s.instanceDir(instanceID)
	removed := 0
	for index, manifest := range list {
		if index < keep || manifest.ID == except {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, manifest.ID)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Delete removes one backup.
func (s *Service) Delete(instanceID, backupID string) error {
	dir, err := s.instanceDir(instanceID)
	if err != nil {
		return err
	}
	if !idPattern.MatchString(backupID) {
		return ErrNotFound
	}
	target := filepath.Join(dir, backupID)
	if _, err := os.Stat(filepath.Join(target, manifestName)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	return os.RemoveAll(target)
}

// ArchivePath returns the path of the data.tar.gz of a backup.
func (s *Service) ArchivePath(manifest *Manifest) (string, error) {
	dir, err := s.instanceDir(manifest.InstanceID)
	if err != nil {
		return "", err
	}
	if !idPattern.MatchString(manifest.ID) {
		return "", ErrNotFound
	}
	return filepath.Join(dir, manifest.ID, archiveName), nil
}

// Verify recomputes the archive checksum and every file checksum.
func (s *Service) Verify(manifest *Manifest) error {
	dir, err := s.instanceDir(manifest.InstanceID)
	if err != nil {
		return err
	}
	return walkArchive(filepath.Join(dir, manifest.ID, archiveName), manifest, nil)
}

func readManifest(dir string) (*Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, err
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("%w: manifest.json 无法解析", ErrCorrupted)
	}
	if manifest.Schema != schema || manifest.ID != filepath.Base(dir) {
		return nil, fmt.Errorf("%w: manifest.json 不匹配", ErrCorrupted)
	}
	return &manifest, nil
}

func newID(now time.Time) (string, error) {
	buf := make([]byte, 3)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return now.Format("20060102-150405") + "-" + hex.EncodeToString(buf), nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
