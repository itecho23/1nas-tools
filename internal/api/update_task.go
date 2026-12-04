package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/backup"
	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

type instanceUpdateRequest struct {
	// TargetVersion must match the version shown in the preview, so a catalog
	// refresh between preview and confirm never applies an unseen version.
	TargetVersion string `json:"targetVersion"`
	AcceptRisks   bool   `json:"acceptRisks"`
}

type instanceUpdatePayload struct {
	InstanceID    string            `json:"instanceId"`
	TargetVersion string            `json:"targetVersion"`
	Secrets       map[string]string `json:"secrets,omitempty"`
}

// backupService returns the backup store at the configured backup directory.
func (s *Server) backupService(ctx context.Context) *backup.Service {
	return &backup.Service{Root: s.settingsSvc.BackupDirMounted(ctx), Now: s.now}
}

func (s *Server) handleInstanceUpdate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req instanceUpdateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	preview, plan := s.buildUpdatePreview(r.Context(), *detail, s.catalog())
	switch {
	case !preview.Available:
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "该应用已是最新版本", map[string]any{"instanceId": id})
		return
	case strings.TrimSpace(req.TargetVersion) != preview.LatestVersion:
		writeError(w, http.StatusConflict, "E_UPDATE_STALE", "应用目录已变化，请重新查看更新内容", map[string]any{"latestVersion": preview.LatestVersion})
		return
	case preview.Blocked != "":
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "无法用当前配置更新："+preview.Blocked, nil)
		return
	case len(preview.NewRisks) > 0 && !req.AcceptRisks:
		writeError(w, http.StatusBadRequest, "E_RISK_CONFIRM", "新版本需要额外权限，请确认风险后再更新", map[string]any{"risks": preview.NewRisks})
		return
	}
	// Secrets that only exist in the new version are generated now and stored
	// encrypted with the task (planOptions{Secrets: true} would also allocate
	// ports; the task re-plans with the same inputs).
	secrets := map[string]string{}
	stored, _ := s.instances.Secrets(r.Context(), id)
	for name, spec := range plan.app.Env {
		if spec.Secret && stored[name] == "" {
			value, err := generateSecretsFor(plan.app, name)
			if err != nil {
				writeError(w, http.StatusInternalServerError, CodeInternal, "生成应用密钥失败", nil)
				return
			}
			secrets[name] = value
		}
	}
	task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
		Type:           model.TaskTypeInstanceUpdate,
		TargetID:       id,
		Steps:          []string{stepValidate, stepPull, stepBackup, stepPrepare, stepApply, stepHealth, stepFinalize},
		Payload:        instanceUpdatePayload{InstanceID: id, TargetVersion: preview.LatestVersion, Secrets: secrets},
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if derr != nil {
		writeTaskCreateError(w, derr)
		return
	}
	s.auditRequest(r, "instance.update", id, "accepted", preview.CurrentVersion+" → "+preview.LatestVersion)
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

// runInstanceUpdateTask moves an instance to a newer catalog package:
//
//	validate  re-plan with the current configuration and the new template
//	pull      pull the new images while the old version keeps running
//	backup    stop the app and archive the compose project + backup.paths
//	prepare   write the new compose.yaml/.env and pin the new package
//	apply     docker compose up
//	health    wait for health checks
//	finalize  record the new version, ports, mounts and images
//
// Any failure after the app was stopped rolls back: the new containers are
// removed, files and (after apply) data are restored from the backup, and the
// previous version is started again.
func (s *Server) runInstanceUpdateTask(ctx context.Context, task model.Task, run *tasks.Run) (retErr error) {
	var payload instanceUpdatePayload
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
	cat := s.catalog()
	target, targetDir, ok := s.updateCandidate(cat, *detail)
	if !ok || target.Version != payload.TargetVersion {
		return tasks.Fail("E_UPDATE_STALE", "应用目录已变化，目标版本 "+payload.TargetVersion+" 不再可用，请重新检查更新")
	}
	current, _, _, _ := s.instanceApp(*detail)
	dir := detail.ComposeDir
	project := compose.Project{Name: detail.ID, Dir: dir}
	wasRunning := detail.Status == model.InstanceStatusRunning
	settings, err := s.settingsSvc.Get(ctx)
	if err != nil {
		return tasks.Fail(CodeInternal, "读取设置失败："+err.Error())
	}
	backups := s.backupService(ctx)

	var plan *configPlan
	var saved *projectSnapshot
	var manifest *backup.Manifest
	targets := map[string]string{}
	stopped, written, applied := false, false, false
	defer func() {
		if retErr == nil || saved == nil || (!stopped && !written) {
			return
		}
		summary := s.rollback(run, rollbackPlan{
			detail:      *detail,
			project:     project,
			files:       saved,
			backups:     backups,
			manifest:    manifest,
			restoreData: applied,
			targets:     targets,
			restart:     wasRunning,
			action:      "instance.update",
		})
		retErr = withRollback(retErr, summary)
	}()

	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		built, derr := s.planInstanceConfig(stepCtx, *detail, instanceConfigRequest{Secrets: payload.Secrets}, planOptions{App: &target, AppDir: targetDir})
		if derr != nil {
			return errors.New(derr.message)
		}
		plan = built
		fs, err := hostfs.New(hostfs.Options{HostRoot: s.cfg.HostRoot, DataDir: s.cfg.DataDir, DockerRoot: s.hostCapabilities(stepCtx).Docker.RootDir})
		if err != nil {
			return err
		}
		owner := deploymentOwner(plan.snapshot.PUID, plan.snapshot.PGID)
		if err := s.ensureMountDirs(fs, &plan.app, plan.rendered, owner); err != nil {
			return err
		}
		if err := s.preflightMounts(fs, &plan.app, plan.rendered); err != nil {
			return err
		}
		snapshot, err := captureProject(dir)
		if err != nil {
			return fmt.Errorf("读取当前配置失败: %w", err)
		}
		saved = snapshot
		run.Log("info", fmt.Sprintf("准备把 %s 从 %s 更新到 %s", detail.Name, detail.TemplateVersion, target.Version))
		return nil
	}); err != nil {
		return tasks.Fail("E_UPDATE_VALIDATE", err.Error())
	}

	if err := run.Step(ctx, stepPull, func(stepCtx context.Context) error {
		// Pull from a staging project so the running version is untouched.
		staging := filepath.Join(dir, ".update")
		_ = os.RemoveAll(staging)
		if err := os.MkdirAll(staging, 0o750); err != nil {
			return err
		}
		defer os.RemoveAll(staging)
		if err := writeComposeFiles(staging, plan.rendered.Compose, plan.rendered.Env); err != nil {
			return err
		}
		run.Log("info", "拉取新版本镜像（旧版本继续运行）")
		return s.compose.Pull(stepCtx, compose.Project{Name: detail.ID, Dir: staging})
	}); err != nil {
		return tasks.Fail("E_COMPOSE_PULL", err.Error())
	}

	if err := run.Step(ctx, stepBackup, func(stepCtx context.Context) error {
		if !settings.Backup.AutoBackup {
			run.Log("warn", "「更新前自动备份」已关闭：不备份数据，失败时只能回滚配置文件")
			return nil
		}
		sources, err := s.backupSources(*detail, current)
		if err != nil {
			return err
		}
		run.Log("info", "停止应用以生成一致的备份")
		if err := s.compose.Down(stepCtx, project); err != nil {
			return fmt.Errorf("停止应用失败: %w", err)
		}
		stopped = true
		created, err := backups.Create(stepCtx, backupCreateParams(*detail, current, sources))
		if err != nil {
			return fmt.Errorf("备份失败: %w", err)
		}
		manifest = created
		for _, source := range sources {
			targets[source.Name] = source.Path
		}
		run.Log("info", fmt.Sprintf("已创建备份 %s（%d 个文件，%s）", created.ID, len(created.Files), humanBytes(created.ArchiveSize)))
		if removed, err := backups.Prune(detail.ID, settings.Backup.RetentionCount, created.ID); err != nil {
			run.Log("warn", "清理旧备份失败："+err.Error())
		} else if removed > 0 {
			run.Log("info", fmt.Sprintf("按保留份数清理了 %d 个旧备份", removed))
		}
		return nil
	}); err != nil {
		return tasks.Fail("E_BACKUP", err.Error())
	}

	if err := run.Step(ctx, stepPrepare, func(stepCtx context.Context) error {
		written = true
		if err := writeComposeFiles(dir, plan.rendered.Compose, plan.rendered.Env); err != nil {
			return err
		}
		if err := pinAppPackage(targetDir, &target, dir); err != nil {
			return err
		}
		_, err := s.compose.Config(stepCtx, project)
		return err
	}); err != nil {
		var composeErr *compose.Error
		if errors.As(err, &composeErr) && composeErr.Op == "config" {
			return tasks.Fail("E_COMPOSE_CONFIG", err.Error())
		}
		return tasks.Fail("E_COMPOSE_PREPARE", err.Error())
	}

	if err := run.Step(ctx, stepApply, func(stepCtx context.Context) error {
		applied = true
		run.Log("info", "启动新版本 "+target.Version)
		return s.compose.Up(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_UP", err.Error())
	}
	if err := run.Step(ctx, stepHealth, func(stepCtx context.Context) error {
		run.Log("info", "等待健康检查")
		return s.compose.Health(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_HEALTH", err.Error())
	}

	if err := run.Step(ctx, stepFinalize, func(stepCtx context.Context) error {
		secretUpdates := map[string]string{}
		for key, value := range payload.Secrets {
			if value != "" {
				secretUpdates[key] = value
			}
		}
		if err := s.instances.UpdateRuntimeConfig(stepCtx, detail.ID, instances.UpdateParams{
			Ports:           instancePorts(detail.ID, plan.rendered),
			Mounts:          instanceMounts(detail.ID, &plan.app, plan.rendered),
			Secrets:         secretUpdates,
			DesiredJSON:     desiredStateFromPlan(detail.ID, detail.AppID, plan.app, plan.rendered),
			TemplateVersion: target.Version,
		}); err != nil {
			return err
		}
		if err := writeConfigSnapshot(dir, plan.snapshot); err != nil {
			return err
		}
		updateMetadata(dir, map[string]any{
			"appVersion":      plan.rendered.AppVersion,
			"templateVersion": target.Version,
			"catalogVersion":  cat.Version,
			"images":          planImages(plan.rendered),
			"ports":           plan.rendered.Ports,
			"mounts":          plan.rendered.Mounts,
			"updatedAt":       s.now().UTC().Format(time.RFC3339),
		})
		if err := s.instances.UpdateStatus(stepCtx, detail.ID, model.InstanceStatusRunning); err != nil {
			return err
		}
		run.Log("info", fmt.Sprintf("%s 已更新到 %s", detail.Name, target.Version))
		s.recordAudit(context.Background(), model.AuditEvent{Action: "instance.update", Target: detail.ID, Result: "success", Detail: detail.TemplateVersion + " → " + target.Version})
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_WRITE", err.Error())
	}
	return nil
}

// backupSources lists the compose project and the mounts named by the
// installed package's backup.paths, resolved to panel-visible paths.
func (s *Server) backupSources(detail instances.Detail, app catalog.App) ([]backup.Source, error) {
	sources := []backup.Source{{Name: "compose", HostPath: detail.ComposeDir, Path: detail.ComposeDir}}
	fs, err := hostfs.New(hostfs.Options{HostRoot: s.cfg.HostRoot, DataDir: s.cfg.DataDir})
	if err != nil {
		return nil, err
	}
	byRole := map[string]string{}
	for _, mount := range detail.Mounts {
		byRole[mount.Role] = mount.HostPath
	}
	roles := append([]string(nil), app.Backup.Paths...)
	sort.Strings(roles)
	for _, role := range roles {
		hostPath := byRole[role]
		if hostPath == "" {
			continue // named volume or unknown role: not reachable from the panel
		}
		internal, _, err := fs.Resolve(hostPath)
		if err != nil {
			return nil, fmt.Errorf("无法访问挂载 %s（%s）: %w", role, hostPath, err)
		}
		sources = append(sources, backup.Source{Name: "mount:" + role, HostPath: hostPath, Path: internal})
	}
	return sources, nil
}

func backupCreateParams(detail instances.Detail, app catalog.App, sources []backup.Source) backup.CreateParams {
	return backup.CreateParams{InstanceID: detail.ID, AppID: detail.AppID, AppVersion: detail.TemplateVersion, Reason: "update", Sources: sources}
}

// writeComposeFiles writes compose.yaml and .env (sorted, mode 0600).
func writeComposeFiles(dir, composeText string, env map[string]string) error {
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(composeText), 0o640); err != nil {
		return fmt.Errorf("写入 compose.yaml 失败: %w", err)
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+"="+env[key])
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return fmt.Errorf("写入 .env 失败: %w", err)
	}
	return nil
}

// updateMetadata merges values into metadata.json (best effort).
func updateMetadata(dir string, values map[string]any) {
	path := filepath.Join(dir, "metadata.json")
	meta := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &meta)
	}
	for key, value := range values {
		meta[key] = value
	}
	if body, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(path, body, 0o640)
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	value, suffix := float64(n), "KMGT"
	i := -1
	for value >= unit && i < len(suffix)-1 {
		value /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", value, suffix[i])
}
