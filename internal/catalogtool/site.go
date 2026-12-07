package catalogtool

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
)

//go:embed site_template.html
var siteIndexHTML string

// SiteData is the JSON schema emitted to apps.json / apps-data.js for the
// static GitHub Pages online app directory.
type SiteData struct {
	Version    string         `json:"version"`
	Repo       string         `json:"repo"`
	AppShURL   string         `json:"appShUrl"`
	Total      int            `json:"total"`
	Categories []SiteCategory `json:"categories"`
	Apps       []SiteApp      `json:"apps"`
}

// SiteCategory describes one filter category on the catalog site.
type SiteCategory struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// SiteApp is the public, UI-oriented metadata for one catalog app.
type SiteApp struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Category    string      `json:"category"`
	Description string      `json:"description"`
	Tags        []string    `json:"tags,omitempty"`
	Source      string      `json:"source,omitempty"`
	License     string      `json:"license,omitempty"`
	Icon        string      `json:"icon"`
	Arch        []string    `json:"arch,omitempty"`
	MinMemoryMB int         `json:"minMemoryMb,omitempty"`
	Ports       []SitePort  `json:"ports,omitempty"`
	Mounts      []SiteMount `json:"mounts,omitempty"`
	Env         []SiteEnv   `json:"env,omitempty"`
	Risks       []SiteRisk  `json:"risks,omitempty"`
}

// SitePort describes one exposed port.
type SitePort struct {
	Name      string `json:"name"`
	Container int    `json:"container"`
	Prefer    int    `json:"prefer"`
	Protocol  string `json:"protocol"`
	Show      bool   `json:"show"`
	Fixed     bool   `json:"fixed,omitempty"`
}

// SiteMount describes one mount path.
type SiteMount struct {
	Name     string `json:"name"`
	Default  string `json:"default,omitempty"`
	Target   string `json:"target"`
	Mode     string `json:"mode"`
	Required bool   `json:"required,omitempty"`
}

// SiteEnv describes one configurable environment variable.
type SiteEnv struct {
	Name        string `json:"name"`
	Default     string `json:"default,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Description string `json:"description,omitempty"`
}

// SiteRisk describes one elevated privilege warning.
type SiteRisk struct {
	ID      string `json:"id"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`
}

// BuildSiteData transforms a loaded catalog into deterministic SiteData.
func BuildSiteData(cat *catalog.Catalog, repo string) SiteData {
	if strings.TrimSpace(repo) == "" {
		repo = DefaultRepo
	}
	groups := GroupAppsByCategory(cat)
	cats := make([]SiteCategory, 0, len(groups))
	for _, g := range groups {
		cats = append(cats, SiteCategory{
			ID:    g.ID,
			Name:  g.Name,
			Count: len(g.Apps),
		})
	}

	rawApps := cat.List()
	sort.Slice(rawApps, func(i, j int) bool { return rawApps[i].ID < rawApps[j].ID })

	apps := make([]SiteApp, 0, len(rawApps))
	for _, app := range rawApps {
		sa := SiteApp{
			ID:          app.ID,
			Name:        app.Name,
			Version:     app.Version,
			Category:    app.Category,
			Description: strings.TrimSpace(app.Description),
			Tags:        append([]string(nil), app.Tags...),
			Source:      strings.TrimSpace(app.Source),
			License:     strings.TrimSpace(app.License),
			Icon:        fmt.Sprintf("icons/%s.svg", app.ID),
			Arch:        append([]string(nil), app.Arch...),
			MinMemoryMB: app.MinMemoryMB,
		}
		if len(app.Ports) > 0 {
			keys := make([]string, 0, len(app.Ports))
			for k := range app.Ports {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				p := app.Ports[k]
				sa.Ports = append(sa.Ports, SitePort{
					Name:      k,
					Container: p.Container,
					Prefer:    p.Prefer,
					Protocol:  p.Protocol,
					Show:      p.Show,
					Fixed:     p.Fixed,
				})
			}
		}
		if len(app.Mounts) > 0 {
			keys := make([]string, 0, len(app.Mounts))
			for k := range app.Mounts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				m := app.Mounts[k]
				sa.Mounts = append(sa.Mounts, SiteMount{
					Name:     k,
					Default:  m.Default,
					Target:   m.Target,
					Mode:     m.Mode,
					Required: m.Required,
				})
			}
		}
		if len(app.Env) > 0 {
			keys := make([]string, 0, len(app.Env))
			for k := range app.Env {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				e := app.Env[k]
				def := ""
				if !e.Secret && e.Default != nil {
					def = fmt.Sprint(e.Default)
				}
				sa.Env = append(sa.Env, SiteEnv{
					Name:        k,
					Default:     def,
					Required:    e.Required,
					Secret:      e.Secret,
					Description: strings.TrimSpace(e.Description),
				})
			}
		}
		for _, r := range app.Risks {
			sa.Risks = append(sa.Risks, SiteRisk{
				ID:      r.ID,
				Level:   r.Level,
				Message: strings.TrimSpace(r.Message),
			})
		}
		apps = append(apps, sa)
	}

	return SiteData{
		Version:    cat.Version,
		Repo:       strings.Trim(strings.TrimSpace(repo), "/"),
		AppShURL:   RawAppScriptURL(repo),
		Total:      len(apps),
		Categories: cats,
		Apps:       apps,
	}
}

// BuildSite writes the static online catalog site (index.html, apps.json,
// apps-data.js, and icons/<id>.svg) into outDir.
func BuildSite(catalogDir, outDir, repo string) (*SiteData, error) {
	cat, err := catalog.LoadDir(catalogDir)
	if err != nil {
		return nil, err
	}
	data := BuildSiteData(cat, repo)

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建输出目录失败: %w", err)
	}
	iconsOut := filepath.Join(outDir, "icons")
	if err := os.RemoveAll(iconsOut); err != nil {
		return nil, fmt.Errorf("清理旧图标目录失败: %w", err)
	}
	if err := os.MkdirAll(iconsOut, 0o755); err != nil {
		return nil, fmt.Errorf("创建图标目录失败: %w", err)
	}

	for _, app := range cat.List() {
		iconName := strings.TrimSpace(app.Icon)
		if iconName == "" {
			iconName = "icon.svg"
		}
		srcPath := filepath.Join(catalogDir, "apps", app.ID, filepath.Clean(iconName))
		dstPath := filepath.Join(iconsOut, app.ID+".svg")
		if err := copyFile(srcPath, dstPath); err != nil {
			return nil, fmt.Errorf("复制应用 %s 图标失败: %w", app.ID, err)
		}
	}

	// Copy wallpaper & favicon from repo web/public when available so the
	// GitHub Pages site shares the exact desktop backdrop and brand favicon.
	if absCat, err := filepath.Abs(catalogDir); err == nil {
		repoRoot := filepath.Dir(absCat)
		for _, asset := range []struct{ src, dst string }{
			{filepath.Join(repoRoot, "web", "public", "wallpaper.jpg"), filepath.Join(outDir, "wallpaper.jpg")},
			{filepath.Join(repoRoot, "web", "public", "favicon.svg"), filepath.Join(outDir, "favicon.svg")},
		} {
			if _, statErr := os.Stat(asset.src); statErr == nil {
				if err := copyFile(asset.src, asset.dst); err != nil {
					return nil, fmt.Errorf("复制静态资源 %s 失败: %w", filepath.Base(asset.src), err)
				}
			}
		}
	}

	prettyJSON, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "apps.json"), append(prettyJSON, '\n'), 0o644); err != nil {
		return nil, err
	}

	compactJSON, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	// Escape </script> defensively in JS payload.
	safeJS := strings.ReplaceAll(string(compactJSON), "</", `<\/`)
	jsBody := "window.__CATALOG_DATA__ = " + safeJS + ";\n"
	if err := os.WriteFile(filepath.Join(outDir, "apps-data.js"), []byte(jsBody), 0o644); err != nil {
		return nil, err
	}

	htmlBody := strings.ReplaceAll(siteIndexHTML, "__APP_COUNT__", fmt.Sprintf("%d", data.Total))
	htmlBody = strings.ReplaceAll(htmlBody, "__CATALOG_VERSION__", data.Version)
	htmlBody = strings.ReplaceAll(htmlBody, "__REPO__", data.Repo)
	if err := os.WriteFile(filepath.Join(outDir, "index.html"), []byte(htmlBody), 0o644); err != nil {
		return nil, err
	}

	return &data, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
