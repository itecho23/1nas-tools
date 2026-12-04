package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/renderer"
)

// instanceUpdateItem is one entry of GET /api/v1/instances/updates.
type instanceUpdateItem struct {
	InstanceID     string `json:"instanceId"`
	Name           string `json:"name"`
	AppID          string `json:"appId"`
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion"`
}

type instanceUpdatesResponse struct {
	CatalogVersion string               `json:"catalogVersion"`
	Updates        []instanceUpdateItem `json:"updates"`
}

// imageChange is one service image difference.
type imageChange struct {
	Service string `json:"service"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
}

// updatePreview is returned by GET /api/v1/instances/{id}/update/preview.
type updatePreview struct {
	InstanceID     string         `json:"instanceId"`
	Name           string         `json:"name"`
	AppID          string         `json:"appId"`
	CurrentVersion string         `json:"currentVersion"`
	LatestVersion  string         `json:"latestVersion"`
	CatalogVersion string         `json:"catalogVersion"`
	Available      bool           `json:"available"`
	Images         []imageChange  `json:"images"`
	NewRisks       []catalog.Risk `json:"newRisks"`
	NewEnv         []string       `json:"newEnv"`
	AddedPorts     []string       `json:"addedPorts"`
	RemovedPorts   []string       `json:"removedPorts"`
	AddedMounts    []string       `json:"addedMounts"`
	RemovedMounts  []string       `json:"removedMounts"`
	AutoBackup     bool           `json:"autoBackup"`
	BackupPaths    []string       `json:"backupPaths"`
	// Blocked explains why the update cannot be applied with the current
	// configuration (for example a new required variable without default).
	Blocked string `json:"blocked,omitempty"`
}

// updateCandidate returns the catalog package an instance can be updated to.
// Custom apps never update from the catalog; an equal version means current.
func (s *Server) updateCandidate(cat *catalog.Catalog, detail instances.Detail) (catalog.App, string, bool) {
	if detail.Status == model.InstanceStatusUninstalled {
		return catalog.App{}, "", false
	}
	if _, custom := readCustomMeta(detail.ComposeDir); custom {
		return catalog.App{}, "", false
	}
	app, ok := cat.App(detail.AppID)
	if !ok || app.Version == detail.TemplateVersion {
		return catalog.App{}, "", false
	}
	return app, cat.AppDir(app.ID), true
}

func (s *Server) handleInstanceUpdates(w http.ResponseWriter, r *http.Request) {
	list, err := s.instances.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例失败", nil)
		return
	}
	cat := s.catalog()
	out := instanceUpdatesResponse{CatalogVersion: cat.Version, Updates: []instanceUpdateItem{}}
	for _, detail := range list {
		if app, _, ok := s.updateCandidate(cat, detail); ok {
			out.Updates = append(out.Updates, instanceUpdateItem{InstanceID: detail.ID, Name: detail.Name, AppID: detail.AppID, CurrentVersion: detail.TemplateVersion, LatestVersion: app.Version})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleInstanceUpdatePreview(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	preview, _ := s.buildUpdatePreview(r.Context(), *detail, s.catalog())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, preview)
}

// buildUpdatePreview renders the new package with the instance's current
// configuration and lists what changes. The plan is returned for callers that
// go on to apply the update.
func (s *Server) buildUpdatePreview(ctx context.Context, detail instances.Detail, cat *catalog.Catalog) (updatePreview, *configPlan) {
	preview := updatePreview{
		InstanceID: detail.ID, Name: detail.Name, AppID: detail.AppID,
		CurrentVersion: detail.TemplateVersion, CatalogVersion: cat.Version,
		Images: []imageChange{}, NewRisks: []catalog.Risk{}, NewEnv: []string{},
		AddedPorts: []string{}, RemovedPorts: []string{}, AddedMounts: []string{}, RemovedMounts: []string{}, BackupPaths: []string{},
	}
	target, targetDir, ok := s.updateCandidate(cat, detail)
	if !ok {
		preview.LatestVersion = detail.TemplateVersion
		return preview, nil
	}
	preview.Available = true
	preview.LatestVersion = target.Version
	current, _, _, _ := s.instanceApp(detail)
	if settings, err := s.settingsSvc.Get(ctx); err == nil {
		preview.AutoBackup = settings.Backup.AutoBackup
	}
	preview.BackupPaths = append(preview.BackupPaths, current.Backup.Paths...)

	known := map[string]bool{}
	for _, risk := range current.Risks {
		known[risk.ID] = true
	}
	for _, risk := range target.Risks {
		if !known[risk.ID] {
			preview.NewRisks = append(preview.NewRisks, risk)
		}
	}
	for name, spec := range target.Env {
		if _, existed := current.Env[name]; !existed && !spec.Secret {
			preview.NewEnv = append(preview.NewEnv, name)
		}
	}
	preview.AddedPorts, preview.RemovedPorts = keyDiff(current.Ports, target.Ports)
	preview.AddedMounts, preview.RemovedMounts = keyDiff(current.Mounts, target.Mounts)
	sort.Strings(preview.NewEnv)

	// Secrets that only the new version declares get placeholders here; the
	// update request generates the real values.
	stored, _ := s.instances.Secrets(ctx, detail.ID)
	placeholders := map[string]string{}
	for name, spec := range target.Env {
		if spec.Secret && stored[name] == "" {
			placeholders[name] = "PreviewSecret00000000"
		}
	}
	plan, derr := s.planInstanceConfig(ctx, detail, instanceConfigRequest{Secrets: placeholders}, planOptions{App: &target, AppDir: targetDir})
	if derr != nil {
		preview.Blocked = derr.message
		return preview, nil
	}
	before := map[string]string{}
	if data, err := os.ReadFile(filepath.Join(detail.ComposeDir, "compose.yaml")); err == nil {
		before, _ = renderer.Images(string(data))
	}
	after := planImages(plan.rendered)
	services := map[string]bool{}
	for name := range before {
		services[name] = true
	}
	for name := range after {
		services[name] = true
	}
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if before[name] != after[name] {
			preview.Images = append(preview.Images, imageChange{Service: name, From: before[name], To: after[name]})
		}
	}
	return preview, plan
}

func keyDiff[V any](before, after map[string]V) (added, removed []string) {
	added, removed = []string{}, []string{}
	for key := range after {
		if _, ok := before[key]; !ok {
			added = append(added, key)
		}
	}
	for key := range before {
		if _, ok := after[key]; !ok {
			removed = append(removed, key)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

func (s *Server) handleInstanceBackups(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if _, err := s.instances.Get(r.Context(), id); err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	list, err := s.backupService(r.Context()).List(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取备份失败："+err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": list})
}
