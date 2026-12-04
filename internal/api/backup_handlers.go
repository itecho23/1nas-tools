package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/backup"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

// Backup reasons recorded in the manifest.
const (
	backupReasonManual     = "manual"
	backupReasonScheduled  = "scheduled"
	backupReasonPreRestore = "pre-restore"
)

// backupSummary is one backup in list responses (the per-file list of the
// manifest is omitted).
type backupSummary struct {
	ID          string          `json:"id"`
	InstanceID  string          `json:"instanceId"`
	AppID       string          `json:"appId"`
	AppVersion  string          `json:"appVersion"`
	Reason      string          `json:"reason"`
	CreatedAt   string          `json:"createdAt"`
	Sources     []backup.Source `json:"sources"`
	FileCount   int             `json:"fileCount"`
	ArchiveSize int64           `json:"archiveSize"`
}

func summarizeBackup(m backup.Manifest) backupSummary {
	return backupSummary{
		ID: m.ID, InstanceID: m.InstanceID, AppID: m.AppID, AppVersion: m.AppVersion, Reason: m.Reason,
		CreatedAt: m.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), Sources: m.Sources,
		FileCount: len(m.Files), ArchiveSize: m.ArchiveSize,
	}
}

// backupOverviewItem is one instance in GET /api/v1/backups.
type backupOverviewItem struct {
	InstanceID      string `json:"instanceId"`
	Name            string `json:"name"`
	AppID           string `json:"appId"`
	TemplateVersion string `json:"templateVersion"`
	Status          string `json:"status"`
	Source          string `json:"source"`
	// Scope lists what a new backup would contain (empty for uninstalled
	// instances); ScopeError explains why it could not be computed.
	Scope      []backup.Source `json:"scope"`
	ScopeError string          `json:"scopeError,omitempty"`
	Backups    []backupSummary `json:"backups"`
	TotalSize  int64           `json:"totalSize"`
}

type backupCreateRequest struct {
	// StopApp pauses a running app while archiving so databases are
	// consistent on disk (default true).
	StopApp *bool `json:"stopApp,omitempty"`
}

type backupTaskPayload struct {
	InstanceID string `json:"instanceId"`
	Reason     string `json:"reason"`
	StopApp    bool   `json:"stopApp"`
}

type restoreTaskPayload struct {
	InstanceID string `json:"instanceId"`
	BackupID   string `json:"backupId"`
}

// handleBackupsOverview lists every instance with its backups and the
// content a new backup would include.
func (s *Server) handleBackupsOverview(w http.ResponseWriter, r *http.Request) {
	list, err := s.instances.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例列表失败", nil)
		return
	}
	svc := s.backupService(r.Context())
	items := make([]backupOverviewItem, 0, len(list))
	var total int64
	for _, detail := range list {
		item := backupOverviewItem{
			InstanceID: detail.ID, Name: detail.Name, AppID: detail.AppID, TemplateVersion: detail.TemplateVersion,
			Status: detail.Status, Source: s.instanceSource(detail), Scope: []backup.Source{}, Backups: []backupSummary{},
		}
		manifests, err := svc.List(detail.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, CodeInternal, "读取备份失败："+err.Error(), nil)
			return
		}
		for _, m := range manifests {
			item.Backups = append(item.Backups, summarizeBackup(m))
			item.TotalSize += m.ArchiveSize
		}
		total += item.TotalSize
		if detail.Status == model.InstanceStatusUninstalled {
			if len(item.Backups) == 0 {
				continue // nothing left to manage
			}
		} else {
			app, _, _, _ := s.instanceApp(detail)
			if scope, err := s.backupSources(detail, app); err != nil {
				item.ScopeError = err.Error()
			} else {
				for _, source := range scope {
					item.Scope = append(item.Scope, backup.Source{Name: source.Name, HostPath: source.HostPath})
				}
			}
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": items, "totalSize": total})
}

// handleBackupCreate queues a manual backup of one instance.
func (s *Server) handleBackupCreate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req backupCreateRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	if detail.Status == model.InstanceStatusUninstalled {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "实例已卸载，无法备份", map[string]any{"instanceId": id})
		return
	}
	stop := req.StopApp == nil || *req.StopApp
	task, derr := s.queueBackup(r.Context(), detail.ID, backupReasonManual, stop, r.Header.Get("Idempotency-Key"))
	if derr != nil {
		writeTaskCreateError(w, derr)
		return
	}
	s.auditRequest(r, "instance.backup", id, "accepted", "")
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

func (s *Server) queueBackup(ctx context.Context, instanceID, reason string, stop bool, key string) (*model.Task, *deploymentError) {
	return s.createInstanceTask(ctx, tasks.CreateParams{
		Type:           model.TaskTypeInstanceBackup,
		TargetID:       instanceID,
		Steps:          []string{stepValidate, stepBackup, stepApply, stepFinalize},
		Payload:        backupTaskPayload{InstanceID: instanceID, Reason: reason, StopApp: stop},
		IdempotencyKey: key,
	})
}

// handleBackupRestore queues the restore of one backup.
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	backupID := strings.TrimSpace(r.PathValue("backupId"))
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	if detail.Status == model.InstanceStatusUninstalled {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "实例已卸载，无法恢复；请重新部署后再恢复数据", map[string]any{"instanceId": id})
		return
	}
	manifest, err := s.backupService(r.Context()).Get(id, backupID)
	if err != nil {
		writeBackupLookupError(w, backupID, err)
		return
	}
	if _, err := s.restoreTargets(*detail, manifest); err != nil {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, err.Error(), map[string]any{"backupId": backupID})
		return
	}
	task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
		Type:           model.TaskTypeInstanceRestore,
		TargetID:       id,
		Steps:          []string{stepValidate, stepBackup, stepApply, stepHealth, stepFinalize},
		Payload:        restoreTaskPayload{InstanceID: id, BackupID: manifest.ID},
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if derr != nil {
		writeTaskCreateError(w, derr)
		return
	}
	s.auditRequest(r, "instance.restore", id, "accepted", manifest.ID)
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

// handleBackupDelete removes one backup. Refused while a task of the
// instance runs (it may be reading the archive).
func (s *Server) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	backupID := strings.TrimSpace(r.PathValue("backupId"))
	if _, err := s.instances.Get(r.Context(), id); err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	if active, err := s.activeInstanceTask(r.Context(), id); err == nil && active != nil {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "该应用有正在进行的任务（"+taskTypeLabel(active.Type)+"），请等待它结束后再删除备份", map[string]any{"taskId": active.ID})
		return
	}
	if err := s.backupService(r.Context()).Delete(id, backupID); err != nil {
		writeBackupLookupError(w, backupID, err)
		return
	}
	s.auditRequest(r, "instance.backup.delete", id, "success", backupID)
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": backupID})
}

// handleBackupDownload streams the data.tar.gz of a backup.
func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	backupID := strings.TrimSpace(r.PathValue("backupId"))
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	svc := s.backupService(r.Context())
	manifest, err := svc.Get(id, backupID)
	if err != nil {
		writeBackupLookupError(w, backupID, err)
		return
	}
	path, err := svc.ArchivePath(manifest)
	if err != nil {
		writeBackupLookupError(w, backupID, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeBackupNotFound, "备份归档不存在："+backupID, nil)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取备份失败", nil)
		return
	}
	name := safeFileName(detail.AppID) + "-" + manifest.ID + ".tar.gz"
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Backup-Sha256", manifest.ArchiveSHA256)
	s.auditRequest(r, "instance.backup.download", id, "success", manifest.ID)
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func safeFileName(value string) string {
	var b strings.Builder
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			b.WriteRune(c)
		}
	}
	if b.Len() == 0 {
		return "backup"
	}
	return b.String()
}

func writeBackupLookupError(w http.ResponseWriter, backupID string, err error) {
	if errors.Is(err, backup.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, CodeBackupNotFound, "备份不存在："+backupID, map[string]any{"backupId": backupID})
		return
	}
	if errors.Is(err, backup.ErrCorrupted) {
		writeError(w, http.StatusConflict, CodeBackupCorrupted, err.Error(), map[string]any{"backupId": backupID})
		return
	}
	writeError(w, http.StatusInternalServerError, CodeInternal, "读取备份失败："+err.Error(), nil)
}

// restoreTargets maps the data sources (mount:<role>) of a backup to the
// panel-visible directories to restore into: the current host path of the
// role, or the path recorded in the backup when the role is gone. The
// compose project is never restored by a manual restore: the current
// configuration (ports, mounts, version) stays authoritative.
func (s *Server) restoreTargets(detail instances.Detail, manifest *backup.Manifest) (map[string]string, error) {
	byRole := map[string]string{}
	for _, mount := range detail.Mounts {
		byRole[mount.Role] = mount.HostPath
	}
	fs, err := hostfs.New(hostfs.Options{HostRoot: s.cfg.HostRoot, DataDir: s.cfg.DataDir})
	if err != nil {
		return nil, err
	}
	targets := map[string]string{}
	for _, source := range manifest.Sources {
		role, ok := strings.CutPrefix(source.Name, "mount:")
		if !ok {
			continue
		}
		hostPath := byRole[role]
		if hostPath == "" {
			hostPath = source.HostPath
		}
		if hostPath == "" {
			continue
		}
		internal, _, err := fs.Resolve(hostPath)
		if err != nil {
			return nil, fmt.Errorf("无法访问挂载 %s（%s）: %w", role, hostPath, err)
		}
		targets[source.Name] = internal
	}
	if len(targets) == 0 {
		return nil, errors.New("该备份只包含应用配置，没有可恢复的数据目录")
	}
	return targets, nil
}

// runBackupTask creates one backup:
//
//	validate  resolve the backup content
//	backup    pause the app (optional) and archive it
//	apply     start the app again if it was paused
//	finalize  prune old backups by the retention setting
func (s *Server) runBackupTask(ctx context.Context, task model.Task, run *tasks.Run) (retErr error) {
	var payload backupTaskPayload
	if err := json.Unmarshal([]byte(task.PayloadJSON), &payload); err != nil {
		return tasks.Fail("E_TASK_PAYLOAD", "任务参数已损坏："+err.Error())
	}
	detail, err := s.instances.Get(ctx, payload.InstanceID)
	if err != nil {
		return tasks.Fail(CodeInstanceNotFound, "实例不存在："+payload.InstanceID)
	}
	if detail.Status == model.InstanceStatusUninstalled {
		return tasks.Fail(CodeTaskStateConflict, "实例已卸载")
	}
	project := compose.Project{Name: detail.ID, Dir: detail.ComposeDir}
	backups := s.backupService(ctx)
	app, _, _, _ := s.instanceApp(*detail)
	var sources []backup.Source
	var created *backup.Manifest
	stopped, restarted := false, false
	// A paused app is started again whatever happens.
	defer func() {
		if stopped && !restarted {
			run.Log("warn", "备份未完成，重新启动应用")
			if err := s.compose.Up(context.Background(), project); err != nil {
				run.Log("error", "重新启动应用失败："+err.Error())
			}
		}
	}()
	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		list, err := s.backupSources(*detail, app)
		if err != nil {
			return err
		}
		sources = list
		names := make([]string, 0, len(sources))
		for _, source := range sources {
			names = append(names, source.Name)
		}
		run.Log("info", "备份内容："+strings.Join(names, "、"))
		return nil
	}); err != nil {
		return tasks.Fail("E_BACKUP_VALIDATE", err.Error())
	}
	if err := run.Step(ctx, stepBackup, func(stepCtx context.Context) error {
		if payload.StopApp && detail.Status == model.InstanceStatusRunning {
			run.Log("info", "暂停应用以生成一致的备份")
			if err := s.compose.Down(stepCtx, project); err != nil {
				return fmt.Errorf("暂停应用失败: %w", err)
			}
			stopped = true
		}
		manifest, err := backups.Create(stepCtx, backup.CreateParams{
			InstanceID: detail.ID, AppID: detail.AppID, AppVersion: detail.TemplateVersion, Reason: payload.Reason, Sources: sources,
		})
		if err != nil {
			return fmt.Errorf("备份失败: %w", err)
		}
		created = manifest
		run.Log("info", fmt.Sprintf("已创建备份 %s（%d 个文件，%s）", manifest.ID, len(manifest.Files), humanBytes(manifest.ArchiveSize)))
		return nil
	}); err != nil {
		return tasks.Fail("E_BACKUP", err.Error())
	}
	if err := run.Step(ctx, stepApply, func(stepCtx context.Context) error {
		if !stopped {
			run.Log("info", "应用未暂停，无需重新启动")
			return nil
		}
		restarted = true
		run.Log("info", "重新启动应用")
		if err := s.compose.Up(stepCtx, project); err != nil {
			return err
		}
		return s.compose.Health(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_UP", "备份已创建，但重新启动应用失败："+err.Error())
	}
	if err := run.Step(ctx, stepFinalize, func(stepCtx context.Context) error {
		settings, err := s.settingsSvc.Get(stepCtx)
		if err != nil {
			return err
		}
		if removed, err := backups.Prune(detail.ID, settings.Backup.RetentionCount, created.ID); err != nil {
			run.Log("warn", "清理旧备份失败："+err.Error())
		} else if removed > 0 {
			run.Log("info", fmt.Sprintf("按保留份数清理了 %d 个旧备份", removed))
		}
		s.recordAudit(context.Background(), model.AuditEvent{Action: "instance.backup", Target: detail.ID, Result: "success", Detail: created.ID + " " + payload.Reason})
		return nil
	}); err != nil {
		return tasks.Fail("E_BACKUP_FINALIZE", err.Error())
	}
	return nil
}

// runRestoreTask restores the data directories of one backup:
//
//	validate  verify the archive checksums and resolve the targets
//	backup    stop the app and back up the current data (pre-restore)
//	apply     replace the data directories with the backup content
//	health    start the app again if it was running
//	finalize  audit
//
// Directories are swapped only after the whole archive extracted, so a
// failed restore leaves the current data in place; the app is started
// again in every case.
func (s *Server) runRestoreTask(ctx context.Context, task model.Task, run *tasks.Run) (retErr error) {
	var payload restoreTaskPayload
	if err := json.Unmarshal([]byte(task.PayloadJSON), &payload); err != nil {
		return tasks.Fail("E_TASK_PAYLOAD", "任务参数已损坏："+err.Error())
	}
	detail, err := s.instances.Get(ctx, payload.InstanceID)
	if err != nil {
		return tasks.Fail(CodeInstanceNotFound, "实例不存在："+payload.InstanceID)
	}
	if detail.Status == model.InstanceStatusUninstalled {
		return tasks.Fail(CodeTaskStateConflict, "实例已卸载")
	}
	project := compose.Project{Name: detail.ID, Dir: detail.ComposeDir}
	backups := s.backupService(ctx)
	wasRunning := detail.Status == model.InstanceStatusRunning
	app, _, _, _ := s.instanceApp(*detail)
	var manifest *backup.Manifest
	var targets map[string]string
	stopped, started := false, false
	defer func() {
		if stopped && wasRunning && !started {
			run.Log("warn", "恢复未完成，重新启动应用")
			if err := s.compose.Up(context.Background(), project); err != nil {
				run.Log("error", "重新启动应用失败："+err.Error())
			}
		}
	}()
	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		m, err := backups.Get(detail.ID, payload.BackupID)
		if err != nil {
			return err
		}
		if err := backups.Verify(m); err != nil {
			return err
		}
		resolved, err := s.restoreTargets(*detail, m)
		if err != nil {
			return err
		}
		manifest, targets = m, resolved
		if m.AppVersion != "" && detail.TemplateVersion != "" && m.AppVersion != detail.TemplateVersion {
			run.Log("warn", fmt.Sprintf("备份来自版本 %s，当前版本是 %s；新版本应用可能需要自行迁移旧数据", m.AppVersion, detail.TemplateVersion))
		}
		names := make([]string, 0, len(targets))
		for name := range targets {
			names = append(names, name)
		}
		sort.Strings(names)
		run.Log("info", fmt.Sprintf("备份 %s 校验通过，将恢复：%s", m.ID, strings.Join(names, "、")))
		return nil
	}); err != nil {
		if errors.Is(err, backup.ErrCorrupted) {
			return tasks.Fail(CodeBackupCorrupted, err.Error())
		}
		return tasks.Fail("E_RESTORE_VALIDATE", err.Error())
	}
	if err := run.Step(ctx, stepBackup, func(stepCtx context.Context) error {
		if wasRunning {
			run.Log("info", "停止应用")
			if err := s.compose.Down(stepCtx, project); err != nil {
				return fmt.Errorf("停止应用失败: %w", err)
			}
			stopped = true
		}
		sources, err := s.backupSources(*detail, app)
		if err != nil {
			return err
		}
		safety, err := backups.Create(stepCtx, backup.CreateParams{
			InstanceID: detail.ID, AppID: detail.AppID, AppVersion: detail.TemplateVersion, Reason: backupReasonPreRestore, Sources: sources,
		})
		if err != nil {
			return fmt.Errorf("恢复前备份当前数据失败: %w", err)
		}
		run.Log("info", fmt.Sprintf("已把当前数据备份为 %s，可用它撤销这次恢复", safety.ID))
		return nil
	}); err != nil {
		return tasks.Fail("E_BACKUP", err.Error())
	}
	if err := run.Step(ctx, stepApply, func(stepCtx context.Context) error {
		run.Log("info", "恢复数据目录")
		return backups.RestoreSources(stepCtx, manifest, targets)
	}); err != nil {
		return tasks.Fail("E_RESTORE", "恢复失败，当前数据未改动："+err.Error())
	}
	if err := run.Step(ctx, stepHealth, func(stepCtx context.Context) error {
		if !wasRunning {
			run.Log("info", "应用原本已停止，保持停止状态")
			return nil
		}
		started = true
		run.Log("info", "启动应用")
		if err := s.compose.Up(stepCtx, project); err != nil {
			return err
		}
		return s.compose.Health(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_UP", "数据已恢复，但启动应用失败："+err.Error())
	}
	if err := run.Step(ctx, stepFinalize, func(stepCtx context.Context) error {
		run.Log("info", fmt.Sprintf("%s 已恢复到备份 %s", detail.Name, manifest.ID))
		s.recordAudit(context.Background(), model.AuditEvent{Action: "instance.restore", Target: detail.ID, Result: "success", Detail: manifest.ID})
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_WRITE", err.Error())
	}
	return nil
}
