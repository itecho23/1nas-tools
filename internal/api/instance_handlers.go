package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

// instanceItem is one instance with its source ("builtin" catalog app,
// "custom" Docker app deployed from the store, or "external" host Docker
// container discovered seamlessly) so clients can render the matching icon,
// badge and supported management capabilities.
type instanceItem struct {
	instances.Detail
	Source       string                `json:"source"`
	Custom       *customMeta           `json:"custom,omitempty"`
	External     *externalMeta         `json:"external,omitempty"`
	Capabilities *instanceCapabilities `json:"capabilities,omitempty"`
	IconURL      string                `json:"iconUrl"`
}

type instanceListResponse struct {
	Instances           []instanceItem `json:"instances"`
	Count               int            `json:"count"`
	HiddenExternalCount int            `json:"hiddenExternalCount,omitempty"`
}

// decorateInstance annotates one instance with source metadata and converts
// the user-visible paths of the detail to Host_Path.
func (s *Server) decorateInstance(ctx context.Context, detail instances.Detail) instanceItem {
	item := instanceItem{
		Detail:       s.hostPathDetail(ctx, detail),
		Source:       catalogSourceBuiltin,
		Capabilities: managedCapabilities(catalogSourceBuiltin),
		IconURL:      "/api/v1/catalog/apps/" + detail.AppID + "/icon",
	}
	// The custom metadata lives next to the compose file, so it is read from
	// the process-visible path before host path conversion.
	if meta := customMetaFor(detail.ComposeDir); meta != nil {
		item.Source = catalogSourceCustom
		item.Custom = meta
		item.Capabilities = managedCapabilities(catalogSourceCustom)
		item.IconURL = "/api/v1/instances/" + detail.ID + "/icon"
	}
	return item
}

// hostPathDetail rewrites the display paths of one instance detail to
// Host_Path for an API response. Stored values are never modified: ComposeDir
// is a string copy and Mounts is cloned before its HostPath entries change.
func (s *Server) hostPathDetail(ctx context.Context, detail instances.Detail) instances.Detail {
	mapper := s.pathMapper(ctx)
	detail.ComposeDir = mapper.ToHost(detail.ComposeDir)
	if len(detail.Mounts) > 0 {
		mounts := make([]model.InstanceMount, len(detail.Mounts))
		for i, mount := range detail.Mounts {
			mount.HostPath = mapper.ToHost(mount.HostPath)
			mounts[i] = mount
		}
		detail.Mounts = mounts
	}
	return detail
}

// hostPathConfigMounts rewrites the host paths of an instance config response
// to Host_Path. The stored snapshot is never modified: the slice is cloned.
func (s *Server) hostPathConfigMounts(ctx context.Context, mounts []configMount) []configMount {
	if len(mounts) == 0 {
		return mounts
	}
	mapper := s.pathMapper(ctx)
	out := make([]configMount, len(mounts))
	for i, mount := range mounts {
		mount.HostPath = mapper.ToHost(mount.HostPath)
		out[i] = mount
	}
	return out
}

type instanceActionRequest struct {
	Action string `json:"action"`
}

// actionUninstall is the internal action of DELETE /instances/{id}; it is
// not accepted by POST /instances/{id}/actions.
const actionUninstall = "uninstall"

type instanceActionPayload struct {
	InstanceID string `json:"instanceId"`
	Action     string `json:"action"`
}

func (s *Server) handleInstances(w http.ResponseWriter, r *http.Request) {
	list, err := s.instances.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例列表失败", nil)
		return
	}
	includeHidden := parseBool(r.URL.Query().Get("includeHidden"))
	externalApps := s.discoverExternalApps(r.Context(), list, false)
	items := make([]instanceItem, 0, len(list)+len(externalApps))
	for _, detail := range list {
		items = append(items, s.decorateInstance(r.Context(), detail))
	}
	hiddenCount := 0
	for _, ext := range externalApps {
		if ext.Hidden {
			hiddenCount++
			if !includeHidden {
				continue
			}
		}
		items = append(items, s.externalInstanceItem(r.Context(), ext))
	}
	writeJSON(w, http.StatusOK, instanceListResponse{
		Instances:           items,
		Count:               len(items),
		HiddenExternalCount: hiddenCount,
	})
}

func (s *Server) handleInstance(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if discovery.IsExternalID(id) {
		app, err := s.findExternalApp(r.Context(), id, true)
		if err != nil {
			writeInstanceLookupError(w, id, err)
			return
		}
		writeJSON(w, http.StatusOK, s.externalInstanceItem(r.Context(), *app))
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, instances.ErrNotFound) {
			writeError(w, http.StatusNotFound, CodeInstanceNotFound, "实例不存在："+id, map[string]any{"instanceId": id})
			return
		}
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, s.decorateInstance(r.Context(), *detail))
}

func (s *Server) handleInstanceActions(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var req instanceActionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "start", "stop", "restart":
	default:
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "action 必须是 start、stop 或 restart", map[string]any{"action": req.Action})
		return
	}
	if discovery.IsExternalID(id) {
		if _, err := s.findExternalApp(r.Context(), id, true); err != nil {
			writeInstanceLookupError(w, id, err)
			return
		}
		task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
			Type:           model.TaskTypeInstanceAction,
			TargetID:       id,
			Steps:          []string{stepValidate, stepApply, stepFinalize},
			Payload:        instanceActionPayload{InstanceID: id, Action: action},
			IdempotencyKey: r.Header.Get("Idempotency-Key"),
		})
		if derr != nil {
			writeTaskCreateError(w, derr)
			return
		}
		s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "external." + action, Target: id, Result: "accepted"})
		writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeInstanceNotFound, "实例不存在："+id, map[string]any{"instanceId": id})
		return
	}
	if detail.Status == model.InstanceStatusUninstalled {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "实例已卸载，无法执行操作", map[string]any{"instanceId": id})
		return
	}
	steps := []string{stepValidate, stepApply, stepFinalize}
	if action != "stop" {
		steps = []string{stepValidate, stepApply, stepHealth, stepFinalize}
	}
	task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
		Type:           model.TaskTypeInstanceAction,
		TargetID:       id,
		Steps:          steps,
		Payload:        instanceActionPayload{InstanceID: id, Action: action},
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if derr != nil {
		writeTaskCreateError(w, derr)
		return
	}
	s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "instance." + action, Target: id, Result: "accepted"})
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

// runInstanceActionTask executes start/stop/restart/uninstall through the
// compose executor (or Docker Engine API for discovered external workloads) and
// updates the instance status on success.
func (s *Server) runInstanceActionTask(ctx context.Context, task model.Task, run *tasks.Run) (retErr error) {
	var payload instanceActionPayload
	if err := json.Unmarshal([]byte(task.PayloadJSON), &payload); err != nil {
		return tasks.Fail("E_TASK_PAYLOAD", "任务参数已损坏："+err.Error())
	}
	if discovery.IsExternalID(payload.InstanceID) {
		return s.runExternalActionTask(ctx, run, payload)
	}
	detail, err := s.instances.Get(ctx, payload.InstanceID)
	if err != nil {
		return tasks.Fail(CodeInstanceNotFound, "实例不存在："+payload.InstanceID)
	}
	if detail.Status == model.InstanceStatusUninstalled {
		return tasks.Fail(CodeTaskStateConflict, "实例已卸载")
	}
	project := compose.Project{Name: detail.ID, Dir: detail.ComposeDir}
	action := strings.ToLower(strings.TrimSpace(payload.Action))
	// An uninstall of an instance whose compose file is gone has nothing to
	// stop: it only marks the instance uninstalled.
	skipDown := false
	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		switch action {
		case "start", "stop", "restart", actionUninstall:
		default:
			return errors.New("不支持的操作：" + action)
		}
		composePath := filepath.Join(detail.ComposeDir, "compose.yaml")
		if _, err := os.Stat(composePath); err != nil {
			if action == actionUninstall {
				skipDown = true
				run.Log("warn", "实例 compose 文件不存在，跳过停止容器："+composePath)
				return nil
			}
			return errors.New("实例 compose 文件不存在：" + composePath)
		}
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_ACTION_INVALID", err.Error())
	}
	if err := run.Step(ctx, stepApply, func(stepCtx context.Context) error {
		switch action {
		case actionUninstall:
			if skipDown {
				return nil
			}
			run.Log("info", "停止并移除实例容器 "+detail.ID)
			return s.compose.Down(stepCtx, project)
		case "stop":
			run.Log("info", "停止实例 "+detail.ID)
			return s.compose.Down(stepCtx, project)
		case "start":
			run.Log("info", "启动实例 "+detail.ID)
			return s.compose.Up(stepCtx, project)
		case "restart":
			run.Log("info", "重启实例 "+detail.ID)
			if err := s.compose.Down(stepCtx, project); err != nil {
				return err
			}
			return s.compose.Up(stepCtx, project)
		}
		return nil
	}); err != nil {
		if action == "stop" || action == actionUninstall {
			return tasks.Fail("E_COMPOSE_DOWN", err.Error())
		}
		return tasks.Fail("E_COMPOSE_UP", err.Error())
	}
	if action != "stop" && action != actionUninstall {
		if err := run.Step(ctx, stepHealth, func(stepCtx context.Context) error {
			return s.compose.Health(stepCtx, project)
		}); err != nil {
			return tasks.Fail("E_COMPOSE_HEALTH", err.Error())
		}
	}
	if err := run.Step(ctx, stepFinalize, func(stepCtx context.Context) error {
		status := model.InstanceStatusRunning
		switch action {
		case "stop":
			status = model.InstanceStatusStopped
		case actionUninstall:
			if err := s.instances.UpdateStatus(stepCtx, detail.ID, model.InstanceStatusUninstalled); err != nil {
				return err
			}
			if err := removeCustomMeta(detail.ComposeDir); err != nil {
				run.Log("warn", "清理自定义应用元信息失败："+err.Error())
			}
			run.Log("info", "实例已卸载，数据目录保留在本机")
			return nil
		}
		return s.instances.UpdateStatus(stepCtx, detail.ID, status)
	}); err != nil {
		return tasks.Fail("E_INSTANCE_WRITE", err.Error())
	}
	return nil
}
