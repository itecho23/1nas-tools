package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/host"
)

type catalogListItem struct {
	catalog.App
	Compatibility catalog.Compatibility `json:"compatibility"`
}

// catalogDiagnostics explains an empty or partially loaded catalog so the
// store UI never has to guess why built-in apps are missing.
type catalogDiagnostics struct {
	Dir         string   `json:"dir,omitempty"`
	SearchPaths []string `json:"searchPaths,omitempty"`
	Error       string   `json:"error,omitempty"`
}

type catalogListResponse struct {
	CatalogVersion string                  `json:"catalogVersion"`
	Signature      catalog.SignatureStatus `json:"signature"`
	GeneratedAt    time.Time               `json:"generatedAt"`
	Count          int                     `json:"count"`
	Diagnostics    catalogDiagnostics      `json:"diagnostics"`
	Apps           []catalogListItem       `json:"apps"`
}

type catalogAppDetailResponse struct {
	CatalogVersion string                  `json:"catalogVersion"`
	Signature      catalog.SignatureStatus `json:"signature"`
	catalogListItem
}

// handleCatalogApps lists the built-in app store. Custom Docker applications
// are not part of the catalog: they are deployed directly to the system and
// show up as instances (see POST /api/v1/deployments/custom).
func (s *Server) handleCatalogApps(w http.ResponseWriter, r *http.Request) {
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	source := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	if status != "" && !validCatalogStatus(status) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "status 参数必须是 compatible、compatible_with_warnings 或 incompatible", map[string]any{"status": status})
		return
	}
	if source != "" && source != catalog.SourceBuiltin {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "应用中心只包含内置应用，source 仅支持 builtin", map[string]any{"source": source})
		return
	}
	cat := s.catalog()
	if count := cat.Count(); count == 0 {
		writeError(w, http.StatusServiceUnavailable, CodeCatalogUnavailable, catalogUnavailableMessage(cat), map[string]any{
			"searchPaths": cat.SearchPaths,
			"dir":         cat.Dir,
		})
		return
	}

	hostInfo := s.catalogHostInfo(r.Context())
	apps := cat.List()
	items := make([]catalogListItem, 0, len(apps))
	for i := range apps {
		app := apps[i]
		if category != "" && !strings.EqualFold(app.Category, category) {
			continue
		}
		compat := catalog.Evaluate(&app, hostInfo)
		if status != "" && compat.Status != status {
			continue
		}
		items = append(items, catalogListItem{App: app, Compatibility: compat})
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, catalogListResponse{
		CatalogVersion: cat.Version,
		Signature:      cat.Signature,
		GeneratedAt:    s.now().UTC(),
		Count:          len(items),
		Diagnostics: catalogDiagnostics{
			Dir:         cat.Dir,
			SearchPaths: cat.SearchPaths,
			Error:       cat.LoadError,
		},
		Apps: items,
	})
}

// catalogUnavailableMessage renders an actionable diagnostic for the store UI.
func catalogUnavailableMessage(cat *catalog.Catalog) string {
	paths := strings.Join(cat.SearchPaths, "、")
	if cat.LoadError != "" {
		return "内置应用目录加载失败：" + cat.LoadError + "（已尝试：" + paths + "）"
	}
	if paths == "" {
		return "内置应用目录为空：面板没有找到 catalog/apps，请设置 PANEL_CATALOG_DIR 指向随镜像发布的 catalog 目录"
	}
	return "内置应用目录为空：已尝试 " + paths + "，请确认镜像内包含 /app/catalog/apps，或设置 PANEL_CATALOG_DIR"
}

func (s *Server) handleCatalogApp(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	cat := s.catalog()
	app, ok := cat.App(id)
	if !ok {
		writeError(w, http.StatusNotFound, CodeNotFound, "应用不存在："+id, map[string]any{"appId": id})
		return
	}
	hostInfo := s.catalogHostInfo(r.Context())
	compatibility := catalog.Evaluate(&app, hostInfo)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, catalogAppDetailResponse{
		CatalogVersion: cat.Version,
		Signature:      cat.Signature,
		catalogListItem: catalogListItem{
			App:           app,
			Compatibility: compatibility,
		},
	})
}

func validCatalogStatus(status string) bool {
	switch status {
	case catalog.CompatibilityCompatible, catalog.CompatibilityWarnings, catalog.CompatibilityIncompatible:
		return true
	default:
		return false
	}
}

// hostCapabilities probes the host once per API call.
func (s *Server) hostCapabilities(ctx context.Context) *host.Capabilities {
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return host.Probe(probeCtx, s.hostOpts)
}

// catalogHostInfo turns the live host probe and stored path settings into the
// input expected by the compatibility engine.
func (s *Server) catalogHostInfo(ctx context.Context) catalog.HostInfo {
	return s.catalogHostInfoFrom(ctx, s.hostCapabilities(ctx))
}

func (s *Server) catalogHostInfoFrom(ctx context.Context, capabilities *host.Capabilities) catalog.HostInfo {
	info := catalog.HostInfo{
		Arch:       capabilities.Platform.Arch,
		PlatformID: capabilities.Platform.ID,
		Docker: catalog.DockerInfo{
			Available:  capabilities.Docker.Available,
			Version:    capabilities.Docker.Version,
			APIVersion: capabilities.Docker.APIVersion,
		},
		Memory: catalog.MemoryInfo{
			TotalBytes:     capabilities.Memory.TotalBytes,
			AvailableBytes: capabilities.Memory.AvailableBytes,
		},
		Ports:      make([]catalog.PortUsage, 0, len(capabilities.Ports)),
		PortsKnown: hostRootReadable(s.cfg.HostRoot),
	}
	for _, port := range capabilities.Ports {
		info.Ports = append(info.Ports, catalog.PortUsage{Port: port.Port, Protocol: port.Protocol})
	}
	if value, ok, err := s.store.GetSetting(ctx, "data_root"); err == nil && ok {
		info.DataRoot = value
	}
	if value, ok, err := s.store.GetSetting(ctx, "storage_root"); err == nil && ok {
		info.StorageRoot = value
	}
	info.ProbePath = func(hostPath string) catalog.PathState {
		return probeHostPath(s.cfg.HostRoot, hostPath)
	}
	return info
}

func hostRootReadable(hostRoot string) bool {
	if strings.TrimSpace(hostRoot) == "" {
		return false
	}
	info, err := os.Stat(hostRoot)
	return err == nil && info.IsDir()
}

func probeHostPath(hostRoot, hostPath string) catalog.PathState {
	path := hostPath
	if strings.TrimSpace(hostRoot) != "" {
		path = filepath.Join(hostRoot, strings.TrimPrefix(hostPath, "/"))
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return catalog.PathState{Exists: false}
		}
		return catalog.PathState{Error: err.Error()}
	}
	if !info.IsDir() {
		return catalog.PathState{Exists: true, Writable: false, Error: "路径不是目录"}
	}
	probe, err := os.CreateTemp(path, ".panel-path-probe-*")
	if err != nil {
		return catalog.PathState{Exists: true, Writable: false, Error: err.Error()}
	}
	name := probe.Name()
	probe.Close()
	_ = os.Remove(name)
	return catalog.PathState{Exists: true, Writable: true}
}

// catalogCategory is one category entry returned to the store UI.
type catalogCategory struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (s *Server) handleCatalogCategories(w http.ResponseWriter, r *http.Request) {
	counts := map[string]int{}
	for _, app := range s.catalog().List() {
		counts[app.Category]++
	}
	items := make([]catalogCategory, 0, len(counts))
	for _, id := range catalog.Categories() {
		items = append(items, catalogCategory{ID: id, Name: catalog.CategoryChineseName(id), Count: counts[id]})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"categories": items})
}

// handleCatalogIcon serves the icon.svg of a built-in application. Icons are
// immutable per catalog release, so they are cacheable; custom applications are
// not part of the catalog and are served by /instances/{id}/icon.
func (s *Server) handleCatalogIcon(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	cat := s.catalog()
	app, ok := cat.App(id)
	if !ok {
		writeError(w, http.StatusNotFound, CodeNotFound, "应用不存在："+id, map[string]any{"appId": id})
		return
	}
	s.serveCatalogIcon(w, r, &app, cat.AppDir(app.ID))
}

// serveCatalogIcon reads the icon file declared by app.yaml and writes it with
// the right content type, cache policy and a restrictive CSP.
func (s *Server) serveCatalogIcon(w http.ResponseWriter, r *http.Request, app *catalog.App, dir string) {
	if dir == "" {
		writeError(w, http.StatusNotFound, CodeNotFound, "应用目录不存在："+app.ID, map[string]any{"appId": app.ID})
		return
	}
	reference := strings.TrimSpace(app.Icon)
	path := filepath.Join(dir, filepath.Clean(reference))
	if !pathWithinDir(path, dir) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "图标路径不合法", map[string]any{"appId": app.ID})
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "图标文件不存在", map[string]any{"appId": app.ID})
		return
	}
	contentType := "image/svg+xml; charset=utf-8"
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		contentType = "image/png"
	case ".jpg", ".jpeg":
		contentType = "image/jpeg"
	case ".webp":
		contentType = "image/webp"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", catalog.CacheControlHeader)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

// pathWithinDir reports whether path stays inside dir after cleaning.
func pathWithinDir(path, dir string) bool {
	clean := filepath.Clean(path)
	root := filepath.Clean(dir)
	return clean != root && strings.HasPrefix(clean, root+string(filepath.Separator))
}
