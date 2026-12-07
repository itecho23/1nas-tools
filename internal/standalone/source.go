// Package standalone renders and runs single Docker Compose applications from
// the 1NAS-TOOLS catalog without starting the panel daemon, HTTP server, or
// SQLite database.
package standalone

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

// Source loads catalog metadata and compose templates from either an embedded
// fs.FS or an explicit on-disk catalog directory.
type Source struct {
	FS  fs.FS
	Dir string
}

// Load reads and validates the catalog.
func (s Source) Load() (*catalog.Catalog, error) {
	if dir := strings.TrimSpace(s.Dir); dir != "" {
		return catalog.LoadDir(dir)
	}
	if s.FS == nil {
		return nil, fmt.Errorf("standalone: 未配置应用目录来源")
	}
	return catalog.LoadFS(s.FS)
}

// ReadTemplate reads the compose template bytes for app.
func (s Source) ReadTemplate(app *catalog.App) ([]byte, error) {
	if app == nil {
		return nil, fmt.Errorf("standalone: 应用不能为空")
	}
	if dir := strings.TrimSpace(s.Dir); dir != "" {
		ref := strings.TrimSpace(app.Compose)
		if ref == "" {
			return nil, fmt.Errorf("standalone: 应用 %s 未声明 compose 模板", app.ID)
		}
		cleaned := filepath.Clean(ref)
		if filepath.IsAbs(cleaned) || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("standalone: 模板路径不合法: %q", ref)
		}
		return os.ReadFile(filepath.Join(dir, "apps", app.ID, cleaned))
	}
	return catalog.ReadComposeTemplateFS(s.FS, app)
}

// FilterApps returns catalog apps filtered by optional category and
// case-insensitive search term across ID, name, description, category, and tags.
func FilterApps(cat *catalog.Catalog, category, search string) []catalog.App {
	if cat == nil {
		return nil
	}
	wantCat := strings.ToLower(strings.TrimSpace(category))
	wantSearch := strings.ToLower(strings.TrimSpace(search))
	all := cat.List()
	out := make([]catalog.App, 0, len(all))
	for _, app := range all {
		if wantCat != "" && strings.ToLower(app.Category) != wantCat {
			continue
		}
		if wantSearch != "" && !matchesSearch(app, wantSearch) {
			continue
		}
		out = append(out, app)
	}
	return out
}

func matchesSearch(app catalog.App, needle string) bool {
	if strings.Contains(strings.ToLower(app.ID), needle) ||
		strings.Contains(strings.ToLower(app.Name), needle) ||
		strings.Contains(strings.ToLower(app.Description), needle) ||
		strings.Contains(strings.ToLower(app.Category), needle) {
		return true
	}
	for _, tag := range app.Tags {
		if strings.Contains(strings.ToLower(tag), needle) {
			return true
		}
	}
	return false
}
