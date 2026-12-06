package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
	"github.com/itecho23/1nas-tools/internal/renderer"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

// Deployment step names shared with the frontend task timeline.
const (
	stepValidate = "validate"
	stepPull     = "pull"
	stepPrepare  = "prepare"
	stepApply    = "apply"
	stepHealth   = "health"
	stepFinalize = "finalize"
)

type deploymentPortOverride struct {
	HostPort int    `json:"hostPort"`
	BindIP   string `json:"bindIp,omitempty"`
}

// extraPortRequest is one user defined port mapping (not declared in
// app.yaml) bound to the deployment hostIp.
type extraPortRequest struct {
	Name          string `json:"name,omitempty"`
	HostPort      int    `json:"hostPort"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol,omitempty"`
}

// extraMountRequest is one user defined bind mount (not declared in app.yaml).
type extraMountRequest struct {
	Name     string `json:"name,omitempty"`
	HostPath string `json:"hostPath"`
	Target   string `json:"target"`
	Mode     string `json:"mode,omitempty"`
}

type deploymentRequest struct {
	AppID        string                            `json:"appId"`
	Name         string                            `json:"name"`
	DataRoot     string                            `json:"dataRoot"`
	StorageRoot  string                            `json:"storageRoot"`
	PUID         int                               `json:"puid"`
	PGID         int                               `json:"pgid"`
	TZ           string                            `json:"tz"`
	HostIP       string                            `json:"hostIp"`
	AllowAnyBind bool                              `json:"allowAnyBind"`
	Ports        map[string]deploymentPortOverride `json:"ports"`
	Mounts       map[string]string                 `json:"mounts"`

	// Env overrides declared non-secret variables and may also carry custom
	// variables (which are appended to the main service environment).
	Env map[string]string `json:"env,omitempty"`
	// ExtraEnv appends custom environment variables.
	ExtraEnv map[string]string `json:"extraEnv,omitempty"`
	// Secrets sets declared secret variables; empty values are generated.
	Secrets     map[string]string   `json:"secrets,omitempty"`
	ExtraPorts  []extraPortRequest  `json:"extraPorts,omitempty"`
	ExtraMounts []extraMountRequest `json:"extraMounts,omitempty"`
}

type deploymentResponse struct {
	TaskID     string           `json:"taskId"`
	Status     string           `json:"status"`
	InstanceID string           `json:"instanceId,omitempty"`
	Idempotent bool             `json:"idempotent,omitempty"`
	Warnings   []catalog.Reason `json:"warnings,omitempty"`
}

// deployTaskPayload is the persisted task input. It never contains secrets:
// app secrets are generated when the prepare step runs and are encrypted in
// the instance repository immediately afterwards.
type deployTaskPayload struct {
	AppID           string                            `json:"appId"`
	InstanceID      string                            `json:"instanceId"`
	InstanceName    string                            `json:"instanceName"`
	TemplateVersion string                            `json:"templateVersion"`
	DataRoot        string                            `json:"dataRoot"`
	StorageRoot     string                            `json:"storageRoot"`
	PUID            int                               `json:"puid"`
	PGID            int                               `json:"pgid"`
	TZ              string                            `json:"tz"`
	HostIP          string                            `json:"hostIp"`
	AllowAnyBind    bool                              `json:"allowAnyBind"`
	Ports           map[string]deploymentPortOverride `json:"ports"`
	Mounts          map[string]string                 `json:"mounts"`
	Env             map[string]string                 `json:"env,omitempty"`
	ExtraEnv        map[string]string                 `json:"extraEnv,omitempty"`
	ExtraPorts      []extraPortRequest                `json:"extraPorts,omitempty"`
	ExtraMounts     []extraMountRequest               `json:"extraMounts,omitempty"`
	ComposeDir      string                            `json:"composeDir"`
	CatalogVersion  string                            `json:"catalogVersion"`
	// Custom carries the generated package of a user created Docker app
	// (POST /deployments/custom). It is empty for catalog deployments.
	Custom *customTaskSpec `json:"custom,omitempty"`
}

// customTaskSpec is the custom application package embedded in a deploy task.
// Custom apps are not stored in the catalog: the task renders this template,
// writes the instance metadata and cleans up on failure.
type customTaskSpec struct {
	App         catalog.App `json:"app"`
	Template    string      `json:"template"`
	IconColor   string      `json:"iconColor,omitempty"`
	SourceMode  string      `json:"sourceMode"`
	Definition  string      `json:"definition,omitempty"`
	CustomImage string      `json:"image,omitempty"`
	CreatedAt   time.Time   `json:"createdAt"`
}

type deploymentError struct {
	code    string
	message string
	details map[string]any
}

func (e *deploymentError) Error() string { return e.message }

func (s *Server) handleDeployments(w http.ResponseWriter, r *http.Request) {
	var req deploymentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	appID := strings.TrimSpace(req.AppID)
	if appID == "" {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "appId 不能为空", map[string]any{"field": "appId"})
		return
	}
	cat := s.catalog()
	app, ok := cat.App(appID)
	if !ok {
		writeError(w, http.StatusNotFound, CodeAppNotFound, "应用不存在："+appID, map[string]any{"appId": appID})
		return
	}
	capabilities := s.hostCapabilities(r.Context())
	compatibility := catalog.Evaluate(&app, s.catalogHostInfoFrom(r.Context(), capabilities))
	if compatibility.Status == catalog.CompatibilityIncompatible {
		writeError(w, http.StatusConflict, CodeAppIncompatible, "应用与当前主机不兼容："+compatibility.BlockingReason, map[string]any{
			"appId":          appID,
			"status":         compatibility.Status,
			"reasons":        compatibility.Reasons,
			"blockingReason": compatibility.BlockingReason,
		})
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = app.ID
	}
	if err := s.checkInstanceName(r.Context(), name); err != nil {
		writeDeploymentError(w, err)
		return
	}
	puid, pgid := req.PUID, req.PGID
	if _, usesPUID := app.Env["PUID"]; usesPUID && puid <= 0 {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "PUID 必须大于 0", map[string]any{"field": "puid"})
		return
	}
	if _, usesPGID := app.Env["PGID"]; usesPGID && pgid <= 0 {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "PGID 必须大于 0", map[string]any{"field": "pgid"})
		return
	}
	dataRoot := strings.TrimSpace(req.DataRoot)
	if dataRoot == "" {
		dataRoot, _, _ = s.store.GetSetting(r.Context(), "data_root")
	}
	dataRoot = s.normalizeDeployHostPath(r.Context(), dataRoot)
	if dataRoot == "" {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "dataRoot 不能为空", map[string]any{"field": "dataRoot"})
		return
	}
	storageRoot := strings.TrimSpace(req.StorageRoot)
	if storageRoot == "" {
		storageRoot, _, _ = s.store.GetSetting(r.Context(), "storage_root")
	}
	storageRoot = s.normalizeDeployHostPath(r.Context(), storageRoot)
	req.Mounts = s.normalizeMountMap(r.Context(), req.Mounts)
	req.ExtraMounts = s.normalizeExtraMounts(r.Context(), req.ExtraMounts)
	tz := strings.TrimSpace(req.TZ)
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	hostIP := strings.TrimSpace(req.HostIP)
	if hostIP == "" {
		hostIP = "127.0.0.1"
	}
	if ip := net.ParseIP(hostIP); ip == nil {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "hostIp 不是合法 IP", map[string]any{"hostIp": hostIP})
		return
	} else if ip.IsUnspecified() && !req.AllowAnyBind {
		writeError(w, http.StatusBadRequest, ports.CodeBindAnyConfirm, "绑定 0.0.0.0/:: 会暴露到所有网卡，需要显式确认", map[string]any{"hostIp": hostIP})
		return
	}
	fs, err := s.newHostFS(r.Context(), capabilities.Docker.RootDir)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, CodeHostUnavailable, "无法访问宿主文件系统："+err.Error(), nil)
		return
	}
	if _, err := fs.EnsureDir(dataRoot, hostfs.SharedDirMode, nil); err != nil {
		writeError(w, http.StatusBadRequest, CodePathInvalid, "dataRoot 不可用："+err.Error(), map[string]any{"field": "dataRoot", "path": dataRoot})
		return
	}
	if storageRoot == "" && appNeedsStorageRoot(&app, req.Mounts) {
		storageRoot = filepath.Join(hostfs.AppDataPath(dataRoot), "storage")
		if _, err := fs.EnsureDir(storageRoot, hostfs.SharedDirMode, nil); err != nil {
			writeError(w, http.StatusBadRequest, CodePathInvalid, "默认存储目录不可用："+err.Error(), map[string]any{"field": "storageRoot", "path": storageRoot})
			return
		}
	} else if storageRoot != "" {
		info, err := fs.Check(storageRoot)
		if err != nil {
			writeError(w, http.StatusBadRequest, CodePathInvalid, "storageRoot 不可用："+err.Error(), map[string]any{"field": "storageRoot", "path": storageRoot})
			return
		}
		if !info.HostOnly {
			if !info.Exists || !info.IsDir {
				writeError(w, http.StatusBadRequest, CodePathInvalid, "storageRoot 不存在或不是目录："+storageRoot, map[string]any{"field": "storageRoot", "path": storageRoot})
				return
			}
			if !info.Writable {
				writeError(w, http.StatusBadRequest, CodePathInvalid, "storageRoot 不可写："+storageRoot, map[string]any{"field": "storageRoot", "path": storageRoot})
				return
			}
		}
	}

	instanceID, err := newInstanceID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "生成实例 ID 失败", nil)
		return
	}
	envParams := envRequest{Env: req.Env, ExtraEnv: req.ExtraEnv, Secrets: req.Secrets}
	declared, err := envParams.declaredEnv(&app)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "环境变量无效："+cleanCustomError(err), map[string]any{"field": "env"})
		return
	}
	secrets, err := generateSecrets(&app)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "生成应用密钥失败", nil)
		return
	}
	for key, value := range declared {
		secrets[key] = value
	}
	overrides, extraPorts, pending, err := s.allocateDeploymentPorts(r.Context(), &app, req.Ports, req.ExtraPorts, hostIP, capabilities.Platform.ID, instanceID)
	if err != nil {
		writePortAllocationError(w, err)
		return
	}
	plan, err := renderer.RenderDir(&app, cat.AppDir(app.ID), renderer.Params{
		InstanceID:   instanceID,
		InstanceName: name,
		DataRoot:     dataRoot,
		StorageRoot:  storageRoot,
		PUID:         puid,
		PGID:         pgid,
		TZ:           tz,
		HostIP:       hostIP,
		AllowAnyBind: req.AllowAnyBind,
		Ports:        toRendererPorts(overrides),
		Mounts:       req.Mounts,
		Secrets:      secrets,
		Env:          req.Env,
		ExtraEnv:     req.ExtraEnv,
		ExtraPorts:   toRendererExtraPorts(extraPorts),
		ExtraMounts:  toRendererExtraMounts(req.ExtraMounts),
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "部署参数无效："+err.Error(), nil)
		return
	}
	if err := s.preflightMounts(fs, &app, plan); err != nil {
		writeDeploymentError(w, err)
		return
	}
	payload := deployTaskPayload{
		AppID:           app.ID,
		InstanceID:      instanceID,
		InstanceName:    name,
		TemplateVersion: app.Version,
		DataRoot:        dataRoot,
		StorageRoot:     storageRoot,
		PUID:            puid,
		PGID:            pgid,
		TZ:              tz,
		HostIP:          hostIP,
		AllowAnyBind:    req.AllowAnyBind,
		Ports:           overrides,
		Mounts:          req.Mounts,
		Env:             req.Env,
		ExtraEnv:        req.ExtraEnv,
		ExtraPorts:      extraPorts,
		ExtraMounts:     req.ExtraMounts,
		ComposeDir:      datalayout.ComposeDir(s.cfg.DataDir, instanceID),
		CatalogVersion:  cat.Version,
	}
	task, created, err := s.tasks.Create(r.Context(), tasks.CreateParams{
		Type:           model.TaskTypeDeploy,
		TargetType:     "app",
		TargetID:       app.ID,
		Steps:          []string{stepValidate, stepPull, stepPrepare, stepApply, stepHealth, stepFinalize},
		Payload:        payload,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "创建部署任务失败", nil)
		return
	}
	if created {
		s.addPendingPorts(task.ID, pending)
	}
	s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "deployment.request", Target: instanceID, Result: "accepted", Detail: app.ID})
	response := deploymentResponse{TaskID: task.ID, Status: task.Status, Idempotent: !created}
	if compatibility.Status == catalog.CompatibilityWarnings {
		response.Warnings = compatibility.Reasons
	}
	writeJSON(w, http.StatusAccepted, response)
}

func (s *Server) checkInstanceName(ctx context.Context, name string) error {
	exists, err := s.instances.ExistsByName(ctx, name)
	if err != nil {
		return &deploymentError{code: CodeInternal, message: "查询实例名称失败"}
	}
	if exists {
		return &deploymentError{code: CodeInstanceConflict, message: "实例名称已存在：" + name, details: map[string]any{"name": name}}
	}
	return nil
}

// allocateDeploymentPorts resolves declared port overrides and user defined
// extra port mappings against the live host port snapshot. Extra ports are
// allocated with Fixed=true so a conflict is reported (409) instead of being
// silently moved to another port.
func (s *Server) allocateDeploymentPorts(ctx context.Context, app *catalog.App, requested map[string]deploymentPortOverride, extra []extraPortRequest, hostIP, platformID, instanceID string) (map[string]deploymentPortOverride, []extraPortRequest, []ports.Binding, error) {
	snapshot := ports.Collect(ctx, ports.CollectOptions{
		HostRoot:   s.cfg.HostRoot,
		DockerHost: s.cfg.DockerHost,
		PlatformID: platformID,
		Reserved:   s.reservedPortBindings(ctx),
	})
	allocator := ports.NewAllocator(snapshot, ports.AllocatorOptions{DefaultBindIP: hostIP, AllowAnyBind: true})
	names := make([]string, 0, len(app.Ports))
	for name := range app.Ports {
		names = append(names, name)
	}
	sort.Strings(names)
	requests := make([]ports.Request, 0, len(names)+len(extra))
	for _, name := range names {
		spec := app.Ports[name]
		prefer := spec.Prefer
		bindIP := hostIP
		if override, ok := requested[name]; ok {
			if override.HostPort > 0 {
				prefer = override.HostPort
			}
			if strings.TrimSpace(override.BindIP) != "" {
				bindIP = strings.TrimSpace(override.BindIP)
			}
		}
		requests = append(requests, ports.Request{
			Name:          name,
			ContainerPort: spec.Container,
			Prefer:        prefer,
			Protocol:      spec.Protocol,
			BindIP:        bindIP,
			Fixed:         spec.Fixed,
		})
	}
	allocations, err := allocator.Allocate(requests)
	if err != nil {
		return nil, nil, nil, err
	}
	overrides := make(map[string]deploymentPortOverride, len(allocations))
	pending := make([]ports.Binding, 0, len(allocations))
	for _, allocation := range allocations {
		overrides[allocation.Name] = deploymentPortOverride{HostPort: allocation.HostPort, BindIP: allocation.BindIP}
		pending = append(pending, ports.Binding{Port: allocation.HostPort, Protocol: allocation.Protocol, IP: allocation.BindIP, Source: "pending", Owner: instanceID})
	}
	resolvedExtras, extraPending, err := allocateExtraPorts(allocator, extra, hostIP, instanceID)
	if err != nil {
		return nil, nil, nil, err
	}
	return overrides, resolvedExtras, append(pending, extraPending...), nil
}

// allocateExtraPorts validates and reserves the user defined port mappings.
func allocateExtraPorts(allocator *ports.Allocator, extra []extraPortRequest, hostIP, instanceID string) ([]extraPortRequest, []ports.Binding, error) {
	if len(extra) == 0 {
		return nil, nil, nil
	}
	requests := make([]ports.Request, 0, len(extra))
	names := make([]string, 0, len(extra))
	seenName := map[string]bool{}
	seenMapping := map[string]bool{}
	for index, item := range extra {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = fmt.Sprintf("extra-%d-%d", item.HostPort, index+1)
		}
		if seenName[name] {
			return nil, nil, &ports.Error{Code: ports.CodePortInvalid, Message: "额外端口名称重复：" + name, Port: item.HostPort}
		}
		seenName[name] = true
		protocol := strings.ToLower(strings.TrimSpace(item.Protocol))
		if protocol == "" {
			protocol = "tcp"
		}
		if protocol != "tcp" && protocol != "udp" {
			return nil, nil, &ports.Error{Code: ports.CodePortInvalid, Message: fmt.Sprintf("额外端口 %s 的协议 %q 不受支持（仅 tcp / udp）", name, item.Protocol), Port: item.HostPort, Protocol: protocol}
		}
		mapping := fmt.Sprintf("%d/%s", item.HostPort, protocol)
		if seenMapping[mapping] {
			return nil, nil, &ports.Error{Code: ports.CodePortConflict, Message: fmt.Sprintf("额外端口 %d/%s 重复配置", item.HostPort, protocol), Port: item.HostPort, Protocol: protocol}
		}
		seenMapping[mapping] = true
		names = append(names, name)
		requests = append(requests, ports.Request{
			Name:          name,
			ContainerPort: item.ContainerPort,
			Prefer:        item.HostPort,
			Protocol:      protocol,
			BindIP:        hostIP,
			Fixed:         true,
		})
	}
	allocations, err := allocator.Allocate(requests)
	if err != nil {
		return nil, nil, err
	}
	resolved := make([]extraPortRequest, 0, len(allocations))
	pending := make([]ports.Binding, 0, len(allocations))
	for _, allocation := range allocations {
		resolved = append(resolved, extraPortRequest{
			Name:          allocation.Name,
			HostPort:      allocation.HostPort,
			ContainerPort: allocation.ContainerPort,
			Protocol:      allocation.Protocol,
		})
		pending = append(pending, ports.Binding{Port: allocation.HostPort, Protocol: allocation.Protocol, IP: allocation.BindIP, Source: "pending", Owner: instanceID})
	}
	return resolved, pending, nil
}

func toRendererExtraPorts(input []extraPortRequest) []renderer.ExtraPort {
	out := make([]renderer.ExtraPort, 0, len(input))
	for _, item := range input {
		out = append(out, renderer.ExtraPort{Name: item.Name, HostPort: item.HostPort, ContainerPort: item.ContainerPort, Protocol: item.Protocol})
	}
	return out
}

func toRendererExtraMounts(input []extraMountRequest) []renderer.ExtraMount {
	out := make([]renderer.ExtraMount, 0, len(input))
	for _, item := range input {
		out = append(out, renderer.ExtraMount{Name: item.Name, HostPath: item.HostPath, Target: item.Target, Mode: item.Mode})
	}
	return out
}

// envRequest carries the environment variables of one deployment or update.
type envRequest struct {
	Env      map[string]string
	ExtraEnv map[string]string
	// Secrets holds declared secrets; empty values keep the generated value.
	Secrets map[string]string
}

// declaredEnv validates the secret values of an env request: only declared
// secrets are accepted, forbidding injection of arbitrary secrets.
func (r envRequest) declaredEnv(app *catalog.App) (map[string]string, error) {
	out := map[string]string{}
	for key, value := range r.Secrets {
		spec, ok := app.Env[key]
		if !ok || !spec.Secret {
			return nil, fmt.Errorf("renderer: 密钥 %q 未在 app.yaml 中声明为 secret", key)
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		out[key] = value
	}
	// Secrets supplied through the flat env map are merged as well.
	for key, value := range r.Env {
		spec, ok := app.Env[key]
		if !ok || !spec.Secret || strings.TrimSpace(value) == "" {
			continue
		}
		out[key] = value
	}
	return out, nil
}

func toRendererPorts(input map[string]deploymentPortOverride) map[string]renderer.PortOverride {
	out := make(map[string]renderer.PortOverride, len(input))
	for name, override := range input {
		out[name] = renderer.PortOverride{HostPort: override.HostPort, BindIP: override.BindIP}
	}
	return out
}

// appNeedsStorageRoot reports whether any effective mount or non-secret env
// default references ${STORAGE}, so fresh installs without a configured
// storage_root can safely fall back to <appdata>/storage.
func appNeedsStorageRoot(app *catalog.App, mountOverrides map[string]string) bool {
	if app == nil {
		return false
	}
	for name, mount := range app.Mounts {
		raw := strings.TrimSpace(mount.Default)
		if override := strings.TrimSpace(mountOverrides[name]); override != "" {
			raw = override
		}
		if strings.Contains(raw, "${STORAGE}") {
			return true
		}
	}
	for _, env := range app.Env {
		if env.Secret || env.Default == nil {
			continue
		}
		if strings.Contains(fmt.Sprint(env.Default), "${STORAGE}") {
			return true
		}
	}
	return false
}

func (s *Server) reservedPortBindings(ctx context.Context) []ports.Binding {
	bindings := make([]ports.Binding, 0, 8)
	if stored, err := s.instances.ListPorts(ctx); err == nil {
		for _, port := range stored {
			bindings = append(bindings, ports.Binding{Port: port.HostPort, Protocol: port.Protocol, IP: port.BindIP, Source: "instance", Owner: port.InstanceID})
		}
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for _, list := range s.pendingPorts {
		bindings = append(bindings, list...)
	}
	return bindings
}

func (s *Server) addPendingPorts(taskID string, bindings []ports.Binding) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	s.pendingPorts[taskID] = append([]ports.Binding(nil), bindings...)
}

func (s *Server) releasePendingPorts(taskID string) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	delete(s.pendingPorts, taskID)
}

func (s *Server) preflightMounts(fs *hostfs.FS, app *catalog.App, plan *renderer.Plan) error {
	groups := map[string][]string{}
	for _, mount := range plan.Mounts {
		if mount.Type == "volume" {
			continue
		}
		if hostfs.IsDockerSocketPath(mount.HostPath) {
			continue
		}
		spec, ok := app.Mounts[mount.Name]
		if !ok {
			continue
		}
		info, err := fs.Check(mount.HostPath)
		if err != nil {
			return &deploymentError{code: CodePathInvalid, message: fmt.Sprintf("挂载 %s 的宿主路径无效：%v", mount.Name, err), details: map[string]any{"mount": mount.Name, "path": mount.HostPath}}
		}
		if info.HostOnly {
			continue
		}
		if !info.Exists {
			if !spec.Create {
				return &deploymentError{code: CodePathInvalid, message: fmt.Sprintf("挂载 %s 的宿主路径不存在：%s", mount.Name, mount.HostPath), details: map[string]any{"mount": mount.Name, "path": mount.HostPath}}
			}
			continue
		}
		if !info.IsDir {
			return &deploymentError{code: CodePathInvalid, message: fmt.Sprintf("挂载 %s 的宿主路径不是目录：%s", mount.Name, mount.HostPath), details: map[string]any{"mount": mount.Name, "path": mount.HostPath}}
		}
		if spec.Mode == "rw" && !info.Writable {
			return &deploymentError{code: CodePathInvalid, message: fmt.Sprintf("挂载 %s 的宿主路径不可写：%s", mount.Name, mount.HostPath), details: map[string]any{"mount": mount.Name, "path": mount.HostPath}}
		}
		if spec.HardlinkGroup != "" {
			groups[spec.HardlinkGroup] = append(groups[spec.HardlinkGroup], mount.HostPath)
		}
	}
	for group, paths := range groups {
		if len(paths) < 2 {
			continue
		}
		if err := fs.CheckHardlinkGroup(paths...); err != nil {
			return &deploymentError{code: CodePathInvalid, message: "硬链接分组 " + group + " 校验失败：" + err.Error(), details: map[string]any{"hardlinkGroup": group, "paths": paths}}
		}
	}
	return nil
}

// deploymentDirMode picks 0750 when the app explicitly owns the directory via
// PUID/PGID and 0755 otherwise so official non-root images (nginx, postgres,
// grafana, etc.) can traverse and read the mount without hitting 403/EACCES.
func deploymentDirMode(owner *hostfs.Owner) os.FileMode {
	if owner != nil {
		return hostfs.DefaultDirMode
	}
	return hostfs.SharedDirMode
}

func (s *Server) ensureMountDirs(fs *hostfs.FS, app *catalog.App, plan *renderer.Plan, owner *hostfs.Owner) error {
	mode := deploymentDirMode(owner)
	for _, mount := range plan.Mounts {
		if mount.Type == "volume" {
			continue
		}
		if hostfs.IsDockerSocketPath(mount.HostPath) {
			continue
		}
		spec, ok := app.Mounts[mount.Name]
		if !ok || !spec.Create {
			continue
		}
		if _, err := fs.EnsureDir(mount.HostPath, mode, owner); err != nil {
			return fmt.Errorf("创建挂载 %s 的宿主目录失败: %w", mount.Name, err)
		}
	}
	return nil
}

func writeDeploymentError(w http.ResponseWriter, err error) {
	var derr *deploymentError
	if errors.As(err, &derr) {
		status := http.StatusBadRequest
		switch derr.code {
		case CodeInternal:
			status = http.StatusInternalServerError
		case CodeInstanceConflict:
			status = http.StatusConflict
		}
		writeError(w, status, derr.code, derr.message, derr.details)
		return
	}
	writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, err.Error(), nil)
}

func writePortAllocationError(w http.ResponseWriter, err error) {
	var perr *ports.Error
	if errors.As(err, &perr) {
		status := http.StatusBadRequest
		switch perr.Code {
		case ports.CodePortConflict, ports.CodePortExhausted:
			status = http.StatusConflict
		}
		writeError(w, status, perr.Code, perr.Message, map[string]any{"port": perr.Port, "protocol": perr.Protocol})
		return
	}
	writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, err.Error(), nil)
}

// runDeploymentTask is the task engine handler for deploy tasks.
func (s *Server) runDeploymentTask(ctx context.Context, task model.Task, run *tasks.Run) (retErr error) {
	var payload deployTaskPayload
	if err := json.Unmarshal([]byte(task.PayloadJSON), &payload); err != nil {
		return tasks.Fail("E_TASK_PAYLOAD", "任务参数已损坏："+err.Error())
	}
	// The application definition comes from the catalog (built-in) or from the
	// generated package embedded in the task payload (custom Docker app). One
	// catalog snapshot is used for the whole task.
	cat := s.catalog()
	var app catalog.App
	var customTemplate []byte
	if payload.Custom != nil {
		app = payload.Custom.App
		customTemplate = []byte(payload.Custom.Template)
	} else {
		loaded, ok := cat.App(payload.AppID)
		if !ok {
			return tasks.Fail(CodeAppNotFound, "应用不存在："+payload.AppID)
		}
		app = loaded
		// The catalog may have been refreshed since the request was accepted:
		// record the version that is actually deployed.
		payload.TemplateVersion = app.Version
	}
	render := func(params renderer.Params) (*renderer.Plan, error) {
		if payload.Custom != nil {
			return renderer.Render(&app, customTemplate, params)
		}
		return renderer.RenderDir(&app, cat.AppDir(app.ID), params)
	}
	fs, err := s.newHostFS(ctx, "")
	if err != nil {
		return tasks.Fail(CodeHostUnavailable, "无法访问宿主文件系统："+err.Error())
	}
	project := compose.Project{Name: payload.InstanceID, Dir: payload.ComposeDir}
	var plan *renderer.Plan
	var secrets map[string]string
	attempted := false
	defer func() {
		s.releasePendingPorts(task.ID)
		if retErr == nil {
			return
		}
		s.recordAudit(context.Background(), model.AuditEvent{Action: "deployment", Target: payload.InstanceID, Result: "failure", Detail: payload.AppID})
		if attempted {
			run.Log("warn", "部署失败，清理本次创建的容器和网络")
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			defer cancel()
			if err := s.compose.Down(cleanupCtx, project); err != nil {
				run.Log("warn", "清理失败："+err.Error())
			}
			if payload.Custom != nil {
				if err := removeCustomMeta(payload.ComposeDir); err != nil {
					run.Log("warn", "清理自定义应用元信息失败："+err.Error())
				}
			}
		}
	}()
	owner := deploymentOwner(payload.PUID, payload.PGID)
	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		generated, err := generateSecrets(&app)
		if err != nil {
			return err
		}
		secrets = generated
		if registrar, ok := s.compose.(interface{ AddSecrets(...string) }); ok {
			values := make([]string, 0, len(generated))
			for _, value := range generated {
				values = append(values, value)
			}
			registrar.AddSecrets(values...)
		}
		built, err := render(renderer.Params{
			InstanceID:   payload.InstanceID,
			InstanceName: payload.InstanceName,
			DataRoot:     payload.DataRoot,
			StorageRoot:  payload.StorageRoot,
			PUID:         payload.PUID,
			PGID:         payload.PGID,
			TZ:           payload.TZ,
			HostIP:       payload.HostIP,
			AllowAnyBind: payload.AllowAnyBind,
			Ports:        toRendererPorts(payload.Ports),
			Mounts:       payload.Mounts,
			Secrets:      secrets,
			Env:          payload.Env,
			ExtraEnv:     payload.ExtraEnv,
			ExtraPorts:   toRendererExtraPorts(payload.ExtraPorts),
			ExtraMounts:  toRendererExtraMounts(payload.ExtraMounts),
		})
		if err != nil {
			return err
		}
		plan = built
		if err := s.ensureMountDirs(fs, &app, plan, owner); err != nil {
			return err
		}
		if err := s.preflightMounts(fs, &app, plan); err != nil {
			return err
		}
		// Materialize the compose project before "pull": every docker compose
		// command runs with the project directory as its working directory, so
		// the directory (compose.yaml + .env) must exist already. The prepare
		// step rewrites both files with identical content.
		if err := writeDeploymentFiles(plan, payload.ComposeDir, payload, app); err != nil {
			return err
		}
		run.Log("info", "部署参数与宿主路径校验通过")
		return nil
	}); err != nil {
		return tasks.Fail("E_DEPLOY_VALIDATE", err.Error())
	}
	if err := run.Step(ctx, stepPull, func(stepCtx context.Context) error {
		run.Log("info", "拉取镜像："+app.ID)
		return s.compose.Pull(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_PULL", err.Error())
	}
	if err := run.Step(ctx, stepPrepare, func(stepCtx context.Context) error {
		if err := writeDeploymentFiles(plan, payload.ComposeDir, payload, app); err != nil {
			return err
		}
		if payload.Custom != nil {
			meta := customMeta{
				Source:     catalog.SourceCustom,
				AppID:      app.ID,
				Name:       payload.InstanceName,
				Image:      payload.Custom.CustomImage,
				Mode:       payload.Custom.SourceMode,
				IconColor:  payload.Custom.IconColor,
				CreatedAt:  payload.Custom.CreatedAt,
				Definition: payload.Custom.Definition,
			}
			if meta.Mode == "" {
				meta.Mode = catalog.ModeForm
			}
			if err := writeCustomMeta(payload.ComposeDir, meta); err != nil {
				return err
			}
			run.Log("info", "自定义应用元信息已写入 custom.json")
		} else {
			// Pin the package next to the instance: later config edits
			// re-render from this copy, never from a newer catalog.
			if err := pinAppPackage(cat.AppDir(app.ID), &app, payload.ComposeDir); err != nil {
				return err
			}
		}
		run.Log("info", "Compose 文件已写入 "+payload.ComposeDir)
		output, err := s.compose.Config(stepCtx, project)
		if err != nil {
			return err
		}
		if strings.TrimSpace(output) != "" {
			run.Log("debug", "compose config 校验通过")
		}
		return nil
	}); err != nil {
		var composeErr *compose.Error
		if errors.As(err, &composeErr) && composeErr.Op == "config" {
			return tasks.Fail("E_COMPOSE_CONFIG", err.Error())
		}
		return tasks.Fail("E_COMPOSE_PREPARE", err.Error())
	}
	if err := run.Step(ctx, stepApply, func(stepCtx context.Context) error {
		attempted = true
		run.Log("info", "启动 Compose 项目 "+payload.InstanceID)
		return s.compose.Up(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_UP", err.Error())
	}
	if err := run.Step(ctx, stepHealth, func(stepCtx context.Context) error {
		run.Log("info", "等待容器健康检查")
		return s.compose.Health(stepCtx, project)
	}); err != nil {
		return tasks.Fail("E_COMPOSE_HEALTH", err.Error())
	}
	if err := run.Step(ctx, stepFinalize, func(stepCtx context.Context) error {
		detail, err := s.instances.Create(stepCtx, instances.CreateParams{
			ID:              payload.InstanceID,
			AppID:           payload.AppID,
			TemplateVersion: payload.TemplateVersion,
			Name:            payload.InstanceName,
			Status:          model.InstanceStatusRunning,
			DesiredJSON:     desiredStateJSON(payload, app, plan),
			ComposeDir:      payload.ComposeDir,
			Ports:           instancePorts(payload.InstanceID, plan),
			Mounts:          instanceMounts(payload.InstanceID, &app, plan),
			Secrets:         secrets,
		})
		if err != nil {
			return err
		}
		run.Log("info", "实例已写入："+detail.ID)
		s.recordAudit(context.Background(), model.AuditEvent{Action: "deployment", Target: payload.InstanceID, Result: "success", Detail: payload.AppID})
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_WRITE", err.Error())
	}
	return nil
}

func writeDeploymentFiles(plan *renderer.Plan, dir string, payload deployTaskPayload, app catalog.App) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("创建 compose 目录失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(plan.Compose), 0o640); err != nil {
		return fmt.Errorf("写入 compose.yaml 失败: %w", err)
	}
	keys := make([]string, 0, len(plan.Env))
	for key := range plan.Env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+"="+plan.Env[key])
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return fmt.Errorf("写入 .env 失败: %w", err)
	}
	metadata := map[string]any{
		"instanceId":      payload.InstanceID,
		"appId":           payload.AppID,
		"appVersion":      plan.AppVersion,
		"templateVersion": payload.TemplateVersion,
		"catalogVersion":  payload.CatalogVersion,
		"images":          planImages(plan),
		"createdAt":       time.Now().UTC().Format(time.RFC3339),
		"ports":           plan.Ports,
		"mounts":          plan.Mounts,
	}
	body, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return fmt.Errorf("编码 metadata.json 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "metadata.json"), body, 0o640); err != nil {
		return fmt.Errorf("写入 metadata.json 失败: %w", err)
	}
	if err := writeConfigSnapshot(dir, configSnapshotFromPlan(payload, app, plan)); err != nil {
		return err
	}
	return nil
}

// configFile is the editable runtime configuration stored next to the
// rendered compose.yaml. It never contains secret values, only their names.
const configFile = "config.json"

// configSnapshot is persisted at <composeDir>/config.json and returned by
// GET /api/v1/instances/{id}/config.
type configSnapshot struct {
	Version      int               `json:"version"`
	InstanceID   string            `json:"instanceId"`
	AppID        string            `json:"appId"`
	Source       string            `json:"source"`
	InstanceName string            `json:"instanceName"`
	HostIP       string            `json:"hostIp"`
	AllowAnyBind bool              `json:"allowAnyBind"`
	PUID         int               `json:"puid"`
	PGID         int               `json:"pgid"`
	TZ           string            `json:"tz"`
	DataRoot     string            `json:"dataRoot,omitempty"`
	StorageRoot  string            `json:"storageRoot,omitempty"`
	Ports        []configPort      `json:"ports"`
	Mounts       []configMount     `json:"mounts"`
	Env          map[string]string `json:"env"`
	ExtraEnv     map[string]string `json:"extraEnv,omitempty"`
	SecretKeys   []string          `json:"secretKeys"`
	UpdatedAt    string            `json:"updatedAt"`
}

// configPort is one editable port mapping. Name is the app.yaml port name for
// declared ports and extra-* for user defined mappings.
type configPort struct {
	Name          string `json:"name"`
	HostPort      int    `json:"hostPort"`
	ContainerPort int    `json:"containerPort"`
	Protocol      string `json:"protocol"`
	BindIP        string `json:"bindIp,omitempty"`
	LoopbackOnly  bool   `json:"loopbackOnly,omitempty"`
	Extra         bool   `json:"extra,omitempty"`
}

// configMount is one editable mount. Role is the app.yaml mount name for
// declared mounts; extra mounts use a synthetic role.
type configMount struct {
	Role     string `json:"role"`
	HostPath string `json:"hostPath,omitempty"`
	Target   string `json:"target"`
	Mode     string `json:"mode"`
	Type     string `json:"type"`
	Extra    bool   `json:"extra,omitempty"`
}

func configSnapshotFromPlan(payload deployTaskPayload, app catalog.App, plan *renderer.Plan) configSnapshot {
	snapshot := configSnapshot{
		Version:      1,
		InstanceID:   payload.InstanceID,
		AppID:        payload.AppID,
		Source:       catalogSourceBuiltin,
		InstanceName: payload.InstanceName,
		HostIP:       payload.HostIP,
		AllowAnyBind: payload.AllowAnyBind,
		PUID:         payload.PUID,
		PGID:         payload.PGID,
		TZ:           payload.TZ,
		DataRoot:     payload.DataRoot,
		StorageRoot:  payload.StorageRoot,
		Ports:        []configPort{},
		Mounts:       []configMount{},
		Env:          map[string]string{},
		ExtraEnv:     map[string]string{},
		SecretKeys:   []string{},
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339),
	}
	if plan == nil {
		return snapshot
	}
	if payload.Custom != nil {
		snapshot.Source = catalogSourceCustom
	}
	declaredExtra := map[string]bool{}
	for _, mount := range payload.ExtraMounts {
		declaredExtra[mount.Name] = true
	}
	declaredExtraPort := map[string]bool{}
	for _, port := range payload.ExtraPorts {
		declaredExtraPort[port.Name] = true
	}
	for _, port := range plan.Ports {
		snapshot.Ports = append(snapshot.Ports, configPort{
			Name:          port.Name,
			HostPort:      port.HostPort,
			ContainerPort: port.ContainerPort,
			Protocol:      port.Protocol,
			BindIP:        port.BindIP,
			Extra:         declaredExtraPort[port.Name],
		})
	}
	for _, mount := range plan.Mounts {
		snapshot.Mounts = append(snapshot.Mounts, configMount{
			Role:     mount.Name,
			HostPath: mount.HostPath,
			Target:   mount.Target,
			Mode:     mount.Mode,
			Type:     mount.Type,
			Extra:    declaredExtra[mount.Name],
		})
	}
	for key, value := range plan.Env {
		if plan.IsSecret(key) {
			continue
		}
		if spec, declared := app.Env[key]; declared && !spec.Secret {
			snapshot.Env[key] = value
			continue
		}
		snapshot.ExtraEnv[key] = value
	}
	seen := map[string]bool{}
	for _, key := range plan.SecretKeys {
		if seen[key] {
			continue
		}
		seen[key] = true
		snapshot.SecretKeys = append(snapshot.SecretKeys, key)
	}
	sort.Strings(snapshot.SecretKeys)
	return snapshot
}

// writeConfigSnapshot writes config.json atomically (never containing secret
// values).
func writeConfigSnapshot(dir string, snapshot configSnapshot) error {
	body, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("编码 config.json 失败: %w", err)
	}
	target := filepath.Join(dir, configFile)
	temp := target + ".tmp"
	if err := os.WriteFile(temp, body, 0o640); err != nil {
		return fmt.Errorf("写入 config.json 失败: %w", err)
	}
	if err := os.Rename(temp, target); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("写入 config.json 失败: %w", err)
	}
	return nil
}

// readConfigSnapshot loads config.json; ok=false when the instance predates
// the snapshot and must be derived from compose.yaml and the database.
func readConfigSnapshot(dir string) (configSnapshot, bool) {
	if strings.TrimSpace(dir) == "" {
		return configSnapshot{}, false
	}
	data, err := os.ReadFile(filepath.Join(dir, configFile))
	if err != nil {
		return configSnapshot{}, false
	}
	var snapshot configSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return configSnapshot{}, false
	}
	if snapshot.Ports == nil {
		snapshot.Ports = []configPort{}
	}
	if snapshot.Mounts == nil {
		snapshot.Mounts = []configMount{}
	}
	if snapshot.Env == nil {
		snapshot.Env = map[string]string{}
	}
	if snapshot.ExtraEnv == nil {
		snapshot.ExtraEnv = map[string]string{}
	}
	return snapshot, true
}

func desiredStateJSON(payload deployTaskPayload, app catalog.App, plan *renderer.Plan) string {
	sum := sha256.Sum256([]byte(plan.Compose))
	state := map[string]any{
		"appId":           payload.AppID,
		"appVersion":      plan.AppVersion,
		"templateVersion": payload.TemplateVersion,
		"instanceId":      payload.InstanceID,
		"instanceName":    payload.InstanceName,
		"composeSha256":   hex.EncodeToString(sum[:]),
		"images":          planImages(plan),
		"ports":           plan.Ports,
		"mounts":          plan.Mounts,
		"risks":           app.Risks,
	}
	body, _ := json.Marshal(state)
	return string(body)
}

func instancePorts(instanceID string, plan *renderer.Plan) []model.InstancePort {
	out := make([]model.InstancePort, 0, len(plan.Ports))
	for _, port := range plan.Ports {
		out = append(out, model.InstancePort{
			InstanceID:    instanceID,
			Name:          port.Name,
			HostPort:      port.HostPort,
			ContainerPort: port.ContainerPort,
			Protocol:      port.Protocol,
			BindIP:        port.BindIP,
		})
	}
	return out
}

func instanceMounts(instanceID string, app *catalog.App, plan *renderer.Plan) []model.InstanceMount {
	out := make([]model.InstanceMount, 0, len(plan.Mounts))
	for _, mount := range plan.Mounts {
		spec := app.Mounts[mount.Name]
		out = append(out, model.InstanceMount{
			InstanceID:    instanceID,
			Role:          mount.Name,
			HostPath:      mount.HostPath,
			Target:        mount.Target,
			Mode:          mount.Mode,
			HardlinkGroup: spec.HardlinkGroup,
		})
	}
	return out
}

// generateSecrets fills every secret environment variable of an app.
func generateSecrets(app *catalog.App) (map[string]string, error) {
	secrets := map[string]string{}
	names := make([]string, 0, len(app.Env))
	for name := range app.Env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		spec := app.Env[name]
		if !spec.Secret {
			continue
		}
		var value string
		var err error
		switch spec.Generator {
		case "", "password":
			value, err = randomString("abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789", 20)
		case "hex":
			value, err = randomHex(24)
		case "uuid":
			value, err = randomUUID()
		case "username":
			value, err = randomString("abcdefghijklmnopqrstuvwxyz0123456789", 10)
		default:
			err = fmt.Errorf("不支持的密钥生成器 %q", spec.Generator)
		}
		if err != nil {
			return nil, fmt.Errorf("生成 %s 失败: %w", name, err)
		}
		secrets[name] = value
	}
	return secrets, nil
}

func randomString(alphabet string, length int) (string, error) {
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i := range buf {
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(out), nil
}

func randomHex(length int) (string, error) {
	buf := make([]byte, length)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func randomUUID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", buf[0:4], buf[4:6], buf[6:8], buf[8:10], buf[10:16]), nil
}

// deploymentOwner only applies a numeric owner when the panel runs as root;
// an unprivileged development process cannot chown host paths.
func deploymentOwner(puid, pgid int) *hostfs.Owner {
	if puid <= 0 || pgid <= 0 || os.Geteuid() != 0 {
		return nil
	}
	return &hostfs.Owner{UID: puid, GID: pgid}
}

// appDir returns the on-disk directory of one catalog application, resolving
// the read-only built-in directory or the writable custom directory by the
// application origin (see catalog.AppDir).
func (s *Server) appDir(appID string) string {
	return s.catalog().AppDir(appID)
}

func newInstanceID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "inst_" + hex.EncodeToString(buf), nil
}

// planImages lists the image of every service of a rendered plan.
func planImages(plan *renderer.Plan) map[string]string {
	if plan == nil {
		return map[string]string{}
	}
	images, err := renderer.Images(plan.Compose)
	if err != nil {
		return map[string]string{}
	}
	return images
}
