package signing

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Bundle limits enforced while extracting a downloaded archive.
const (
	MaxBundleBytes   = 32 << 20 // compressed archive
	MaxExtractBytes  = 64 << 20 // sum of all files
	MaxFileBytes     = 4 << 20
	MaxBundleEntries = 4000
)

// WriteBundle packs srcDir/apps/** plus a generated index.yaml declaring
// version into a reproducible tar.gz (sorted entries, fixed timestamps,
// numeric owner 0, fixed modes). Only regular files and directories are
// included; hidden files are skipped.
func WriteBundle(srcDir, version string) ([]byte, error) {
	type item struct {
		name string
		dir  bool
		path string
	}
	var items []item
	appsDir := filepath.Join(srcDir, "apps")
	err := filepath.WalkDir(appsDir, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(entry.Name(), ".") && p != appsDir {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Only data files belong to a package. Excluding Go sources keeps a
		// stray embed.go (or any other helper) out of published bundles.
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		rel, _ := filepath.Rel(srcDir, p)
		rel = filepath.ToSlash(rel)
		switch {
		case entry.IsDir():
			items = append(items, item{name: rel + "/", dir: true})
		case entry.Type().IsRegular():
			items = append(items, item{name: rel, path: p})
		default:
			return fmt.Errorf("%s 不是普通文件，不能放进目录包", rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })

	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	gz.ModTime = time.Unix(0, 0)
	tw := tar.NewWriter(gz)
	epoch := time.Unix(0, 0).UTC()
	writeFile := func(name string, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := writeFile("index.yaml", []byte(fmt.Sprintf("version: %q\n", version))); err != nil {
		return nil, err
	}
	for _, it := range items {
		if it.dir {
			if err := tw.WriteHeader(&tar.Header{Name: it.name, Mode: 0o755, ModTime: epoch, Typeflag: tar.TypeDir, Format: tar.FormatPAX}); err != nil {
				return nil, err
			}
			continue
		}
		data, err := os.ReadFile(it.path)
		if err != nil {
			return nil, err
		}
		if err := writeFile(it.name, data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ExtractBundle safely unpacks a bundle into dest (which must not exist yet).
// Absolute paths, "..", links, devices and oversized content are rejected; on
// any error dest is removed.
func ExtractBundle(data []byte, dest string) (retErr error) {
	if len(data) > MaxBundleBytes {
		return fmt.Errorf("压缩包超过 %d MiB 上限", MaxBundleBytes>>20)
	}
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("目标目录 %s 已存在", dest)
	}
	if err := os.MkdirAll(dest, 0o750); err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			_ = os.RemoveAll(dest)
		}
	}()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("压缩包不是 gzip: %w", err)
	}
	tr := tar.NewReader(gz)
	var total int64
	entries := 0
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取压缩包失败: %w", err)
		}
		entries++
		if entries > MaxBundleEntries {
			return errors.New("压缩包条目过多")
		}
		name, err := safeEntryName(header.Name)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
		case tar.TypeReg:
			if header.Size > MaxFileBytes {
				return fmt.Errorf("%s 超过单文件大小上限", name)
			}
			total += header.Size
			if total > MaxExtractBytes {
				return errors.New("解压后内容超过大小上限")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(file, io.LimitReader(tr, header.Size+1))
			closeErr := file.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("压缩包包含不允许的条目类型（%s）", name)
		}
	}
	return nil
}

func safeEntryName(raw string) (string, error) {
	name := strings.TrimPrefix(raw, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("压缩包条目路径不合法：%q", raw)
	}
	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
		return "", fmt.Errorf("压缩包条目路径越界：%q", raw)
	}
	if clean != "index.yaml" && clean != "apps" && !strings.HasPrefix(clean, "apps/") {
		return "", fmt.Errorf("压缩包只能包含 index.yaml 与 apps/：%q", raw)
	}
	return clean, nil
}
