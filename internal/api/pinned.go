package api

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/instances"
)

// pinnedDir holds the copy of the application package an instance was
// deployed (or last updated) from: <composeDir>/.template/{app.yaml,
// compose template, icon}. Config edits re-render from this copy so a newer
// remote catalog never silently upgrades an instance; only an explicit
// update replaces it.
const pinnedDir = ".template"

// pinAppPackage copies app.yaml, the compose template and the icon of app
// from srcDir into composeDir/.template, replacing an older pin atomically.
func pinAppPackage(srcDir string, app *catalog.App, composeDir string) error {
	if srcDir == "" {
		return errors.New("应用目录不可用，无法固定模板")
	}
	staging, err := os.MkdirTemp(composeDir, ".template-")
	if err != nil {
		return fmt.Errorf("固定模板失败: %w", err)
	}
	defer os.RemoveAll(staging)
	for _, name := range []string{"app.yaml", app.Compose, app.Icon} {
		if name == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			return fmt.Errorf("固定模板失败：读取 %s: %w", name, err)
		}
		target := filepath.Join(staging, filepath.Clean(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o640); err != nil {
			return fmt.Errorf("固定模板失败：写入 %s: %w", name, err)
		}
	}
	dest := filepath.Join(composeDir, pinnedDir)
	old := dest + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(dest); err == nil {
		if err := os.Rename(dest, old); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, dest); err != nil {
		_ = os.Rename(old, dest)
		return fmt.Errorf("固定模板失败: %w", err)
	}
	_ = os.RemoveAll(old)
	return nil
}

// readPinnedApp loads the pinned package of an instance. ok is false for
// instances deployed before pinning existed (or custom apps).
func readPinnedApp(composeDir string) (app catalog.App, dir string, ok bool) {
	dir = filepath.Join(composeDir, pinnedDir)
	data, err := os.ReadFile(filepath.Join(dir, "app.yaml"))
	if err != nil {
		return catalog.App{}, "", false
	}
	parsed, err := catalog.ParseAppYAML(data)
	if err != nil {
		return catalog.App{}, "", false
	}
	if _, err := os.Stat(filepath.Join(dir, parsed.Compose)); err != nil {
		return catalog.App{}, "", false
	}
	parsed.Origin = catalog.SourceBuiltin
	return *parsed, dir, true
}

// instanceApp resolves the package definition of a built-in instance: the
// pinned copy when present, otherwise the active catalog (legacy instances).
func (s *Server) instanceApp(detail instances.Detail) (app catalog.App, dir string, pinned bool, ok bool) {
	if app, dir, ok := readPinnedApp(detail.ComposeDir); ok && app.ID == detail.AppID {
		return app, dir, true, true
	}
	cat := s.catalog()
	app, ok = cat.App(detail.AppID)
	if !ok {
		return catalog.App{}, "", false, false
	}
	return app, cat.AppDir(detail.AppID), false, true
}
