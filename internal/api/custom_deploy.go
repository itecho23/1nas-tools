package api

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
	"github.com/itecho23/1nas-tools/internal/renderer"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

// customDeploymentRequest is the body of POST /api/v1/deployments/custom.
//
// It merges the custom application definition (mode=form fields or
// composeText) with the same deployment parameters accepted by the built-in
// deployment endpoint. The generated package is never added to the app store:
// it is rendered, deployed through the standard task pipeline and recorded as a
// regular instance with source "custom".
type customDeploymentRequest struct {
	App catalog.CustomSpec `json:"app"`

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

	// Same optional customisation fields as POST /deployments.
	Env         map[string]string   `json:"env,omitempty"`
	ExtraEnv    map[string]string   `json:"extraEnv,omitempty"`
	Secrets     map[string]string   `json:"secrets,omitempty"`
	ExtraPorts  []extraPortRequest  `json:"extraPorts,omitempty"`
	ExtraMounts []extraMountRequest `json:"extraMounts,omitempty"`
}

// customMeta is persisted inside the instance compose directory
// (<DataDir>/compose/<instanceId>/custom.json) so the UI can show the icon
// colour and the definition source, and so uninstall removes it with the rest
// of the instance directory.
type customMeta struct {
	Source     string    `json:"source"`
	AppID      string    `json:"appId"`
	Name       string    `json:"name"`
	Image      string    `json:"image,omitempty"`
	Mode       string    `json:"mode"`
	IconColor  string    `json:"iconColor,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	Definition string    `json:"definition,omitempty"`
}

const customMetaFile = "custom.json"

func (s *Server) handleCustomDeployment(w http.ResponseWriter, r *http.Request) {
	var req customDeploymentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	spec := req.App
	if err := ensureTemplateID(&spec); err != nil {
		writeError(w, http.StatusBadRequest, CodeAppInvalid, err.Error(), map[string]any{"field": "app.id"})
		return
	}
	if strings.TrimSpace(spec.Mode) == "" {
		if strings.TrimSpace(spec.ComposeText) != "" || strings.TrimSpace(spec.ComposeYAML) != "" {
			spec.Mode = catalog.ModeCompose
		} else {
			spec.Mode = catalog.ModeForm
		}
	}

	// 1. Host target parameters (same validation as built-in deployments).
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "实例名称不能为空", map[string]any{"field": "name"})
		return
	}
	if err := s.checkInstanceName(r.Context(), name); err != nil {
		writeDeploymentError(w, err)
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
	capabilities := s.hostCapabilities(r.Context())
	fs, err := s.newHostFS(r.Context(), capabilities.Docker.RootDir)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, CodeHostUnavailable, "无法访问宿主文件系统："+err.Error(), nil)
		return
	}
	if _, err := fs.EnsureDir(dataRoot, hostfs.SharedDirMode, nil); err != nil {
		writeError(w, http.StatusBadRequest, CodePathInvalid, "dataRoot 不可用："+err.Error(), map[string]any{"field": "dataRoot", "path": dataRoot})
		return
	}
	if storageRoot == "" && customSpecNeedsStorageRoot(&spec, req.Mounts) {
		storageRoot = filepath.Join(hostfs.AppDataPath(dataRoot), "storage")
		if _, err := fs.EnsureDir(storageRoot, hostfs.SharedDirMode, nil); err != nil {
			writeError(w, http.StatusBadRequest, CodePathInvalid, "默认存储目录不可用："+err.Error(), map[string]any{"field": "storageRoot", "path": storageRoot})
			return
		}
	} else if storageRoot != "" {
		info, err := fs.Check(storageRoot)
		if err != nil || (!info.HostOnly && (!info.Exists || !info.IsDir || !info.Writable)) {
			writeError(w, http.StatusBadRequest, CodePathInvalid, "storageRoot 不存在、不是目录或不可写："+storageRoot, map[string]any{"field": "storageRoot", "path": storageRoot})
			return
		}
	}

	// 2. Build and validate the custom package (schema + real renderer
	//    pre-flight with the live host ports).
	app, template, err := s.buildCustomPackage(&spec, &customBuildOptions{
		DataRoot:    dataRoot,
		StorageRoot: storageRoot,
		PUID:        req.PUID,
		PGID:        req.PGID,
		TZ:          tz,
		HostIP:      hostIP,
		Ports:       req.Ports,
		Mounts:      req.Mounts,
		AllowAny:    req.AllowAnyBind,
	})
	if err != nil {
		writeCustomBuildError(w, err)
		return
	}

	// 3. Allocate ports exactly like a built-in deployment.
	instanceID, err := newInstanceID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "生成实例 ID 失败", nil)
		return
	}
	envParams := envRequest{Env: req.Env, ExtraEnv: req.ExtraEnv, Secrets: req.Secrets}
	declared, err := envParams.declaredEnv(app)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "环境变量无效："+cleanCustomError(err), map[string]any{"field": "env"})
		return
	}
	overrides, extraPorts, pending, err := s.allocateDeploymentPorts(r.Context(), app, req.Ports, req.ExtraPorts, hostIP, capabilities.Platform.ID, instanceID)
	if err != nil {
		writePortAllocationError(w, err)
		return
	}
	secrets, err := generateSecrets(app)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "生成应用密钥失败", nil)
		return
	}
	for key, value := range declared {
		secrets[key] = value
	}
	plan, err := renderer.Render(app, template, renderer.Params{
		InstanceID:   instanceID,
		InstanceName: name,
		DataRoot:     dataRoot,
		StorageRoot:  storageRoot,
		PUID:         req.PUID,
		PGID:         req.PGID,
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
		writeError(w, http.StatusBadRequest, CodeDeploymentInvalid, "部署参数无效："+cleanCustomError(err), nil)
		return
	}
	if err := s.preflightMounts(fs, app, plan); err != nil {
		writeDeploymentError(w, err)
		return
	}

	// 4. Queue the standard deployment task (validate → pull → prepare →
	//    apply → health → finalize).
	composeDir := datalayout.ComposeDir(s.cfg.DataDir, instanceID)
	payload := deployTaskPayload{
		AppID:           app.ID,
		InstanceID:      instanceID,
		InstanceName:    name,
		TemplateVersion: app.Version,
		DataRoot:        dataRoot,
		StorageRoot:     storageRoot,
		PUID:            req.PUID,
		PGID:            req.PGID,
		TZ:              tz,
		HostIP:          hostIP,
		AllowAnyBind:    req.AllowAnyBind,
		Ports:           overrides,
		Mounts:          req.Mounts,
		Env:             req.Env,
		ExtraEnv:        req.ExtraEnv,
		ExtraPorts:      extraPorts,
		ExtraMounts:     req.ExtraMounts,
		ComposeDir:      composeDir,
		CatalogVersion:  s.catalog().Version,
		Custom: &customTaskSpec{
			App:         *app,
			Template:    string(template),
			IconColor:   spec.IconColor,
			SourceMode:  spec.Mode,
			Definition:  spec.ComposeText,
			CustomImage: spec.Image,
			CreatedAt:   s.now().UTC(),
		},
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
	s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "deployment.custom", Target: instanceID, Result: "accepted", Detail: app.ID + " (" + spec.Mode + ")"})
	writeJSON(w, http.StatusAccepted, deploymentResponse{
		TaskID:     task.ID,
		Status:     task.Status,
		InstanceID: instanceID,
	})
}

// ensureTemplateID gives the generated package a private template id. Users
// never type it in the UI: custom apps are deployed as instances, so the id
// only names the compose project template (derived from name or image).
func ensureTemplateID(spec *catalog.CustomSpec) error {
	// The template id prefers an explicit app id, then the image name
	// (stable, ASCII), then the display name.
	base := strings.TrimSpace(spec.ID)
	if base == "" {
		base = strings.TrimSpace(spec.Image)
	}
	if base == "" && strings.TrimSpace(spec.ComposeText) != "" {
		if document, err := catalog.ParseCompose([]byte(spec.ComposeText)); err == nil {
			for _, service := range document.Services {
				base = service.Image
				break
			}
		}
	}
	if base == "" {
		base = spec.Name
	}
	spec.ID = catalog.SlugID(base)
	if spec.ID == "" {
		spec.ID = "custom-app"
	}
	return nil
}

// customBuildOptions carries the deployment parameters used for the
// pre-flight render of a custom package.
type customBuildOptions struct {
	DataRoot    string
	StorageRoot string
	PUID        int
	PGID        int
	TZ          string
	HostIP      string
	Ports       map[string]deploymentPortOverride
	Mounts      map[string]string
	AllowAny    bool
}

// buildCustomPackage validates a custom spec and renders it through the real
// deployment pipeline before anything is written to disk.
func (s *Server) buildCustomPackage(spec *catalog.CustomSpec, opts *customBuildOptions) (*catalog.App, []byte, error) {
	if opts == nil {
		opts = &customBuildOptions{TZ: "Asia/Shanghai", HostIP: "127.0.0.1"}
	}
	builder := &catalog.Builder{
		Render: func(app *catalog.App, template []byte, sample catalog.CustomRenderParams) error {
			return s.preflightCustomRender(app, template, sample, opts)
		},
	}
	result, err := builder.Build(*spec)
	if err != nil {
		return nil, nil, err
	}
	return result.App, result.Compose, nil
}

// preflightCustomRender re-renders the generated template against the real
// deployment target (host IP, bind address confirmation). The builder already
// rendered it once with sample values in its own Build call, so this only
// re-binds the network parameters that depend on the request.
func (s *Server) preflightCustomRender(app *catalog.App, template []byte, sample catalog.CustomRenderParams, opts *customBuildOptions) error {
	hostIP := strings.TrimSpace(opts.HostIP)
	if hostIP == "" {
		hostIP = "127.0.0.1"
	}
	params := renderer.Params{
		InstanceID:   sample.InstanceID,
		InstanceName: sample.InstanceName,
		DataRoot:     sample.DataRoot,
		StorageRoot:  sample.StorageRoot,
		PUID:         sample.PUID,
		PGID:         sample.PGID,
		TZ:           sample.TZ,
		HostIP:       hostIP,
		AllowAnyBind: opts.AllowAny,
		Ports:        samplePortOverrides(sample, hostIP),
		Mounts:       sample.Mounts,
		Secrets:      sample.Secrets,
	}
	_, err := renderer.Render(app, template, params)
	return err
}

// samplePortOverrides binds every sample port to the requested host IP.
func samplePortOverrides(sample catalog.CustomRenderParams, hostIP string) map[string]renderer.PortOverride {
	out := make(map[string]renderer.PortOverride, len(sample.Ports))
	for name, port := range sample.Ports {
		out[name] = renderer.PortOverride{HostPort: port, BindIP: hostIP}
	}
	return out
}

// cleanCustomError renders renderer errors for the API without the internal
// package prefix.
func cleanCustomError(err error) string {
	return strings.TrimPrefix(err.Error(), "renderer: ")
}

// writeCustomBuildError maps builder / renderer failures to the error envelope.
func writeCustomBuildError(w http.ResponseWriter, err error) {
	var perr *ports.Error
	if errors.As(err, &perr) {
		writeError(w, http.StatusConflict, CodePortConflict, "端口分配失败："+perr.Message, map[string]any{"port": perr.Port, "protocol": perr.Protocol})
		return
	}
	message := strings.TrimPrefix(err.Error(), catalog.ErrInvalidApp.Error()+": ")
	writeError(w, http.StatusBadRequest, CodeAppInvalid, "自定义应用校验失败："+message, map[string]any{"field": "app"})
}

// writeCustomMeta stores the instance metadata next to the rendered compose
// files. Failures are logged by the task, never fatal for the deployment.
func writeCustomMeta(dir string, meta customMeta) error {
	body, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, customMetaFile), body, 0o640)
}

// readCustomMeta returns the metadata of a custom instance (ok=false when the
// instance was deployed from the built-in catalog).
func readCustomMeta(composeDir string) (customMeta, bool) {
	if strings.TrimSpace(composeDir) == "" {
		return customMeta{}, false
	}
	data, err := os.ReadFile(filepath.Join(composeDir, customMetaFile))
	if err != nil {
		return customMeta{}, false
	}
	var meta customMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return customMeta{}, false
	}
	return meta, true
}

// removeCustomMeta deletes the instance metadata when an instance is removed.
func removeCustomMeta(composeDir string) error {
	if strings.TrimSpace(composeDir) == "" {
		return nil
	}
	if err := os.Remove(filepath.Join(composeDir, customMetaFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// customMetaFor exposes custom metadata for API responses.
func customMetaFor(composeDir string) *customMeta {
	meta, ok := readCustomMeta(composeDir)
	if !ok {
		return nil
	}
	return &meta
}

// handleInstanceIcon serves the icon of a custom instance (generated badge in
// the colour chosen at deployment time). Built-in instances are served by the
// catalog icon endpoint; the frontend only calls this for custom instances.
func (s *Server) handleInstanceIcon(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeInstanceNotFound, "实例不存在："+id, map[string]any{"instanceId": id})
		return
	}
	if meta := customMetaFor(detail.ComposeDir); meta != nil {
		color := strings.TrimSpace(meta.IconColor)
		if !catalog.IsColor(color) {
			color = catalog.FallbackColorForID(meta.AppID)
		}
		writeSVG(w, catalog.FallbackIcon(meta.Name, color))
		return
	}
	app, dir, _, ok := s.instanceApp(*detail)
	if !ok || dir == "" {
		writeError(w, http.StatusNotFound, CodeNotFound, "该实例没有自定义图标", map[string]any{"instanceId": id})
		return
	}
	s.serveCatalogIcon(w, r, &app, dir)
}

func writeSVG(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", catalog.CacheControlHeader)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	_, _ = w.Write(data)
}

// handleInstanceUninstall queues the uninstall task: `compose down` stops and
// removes the containers first, and only then is the instance marked
// uninstalled and its custom metadata cleared (a failed down keeps the
// instance as it was, so it can still be stopped or retried from the panel).
func (s *Server) handleInstanceUninstall(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if discovery.IsExternalID(id) {
		if _, err := s.findExternalApp(r.Context(), id, true); err != nil {
			writeInstanceLookupError(w, id, err)
			return
		}
		task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
			Type:           model.TaskTypeInstanceAction,
			TargetID:       id,
			Steps:          []string{stepValidate, stepApply, stepFinalize},
			Payload:        instanceActionPayload{InstanceID: id, Action: actionUninstall},
			IdempotencyKey: r.Header.Get("Idempotency-Key"),
		})
		if derr != nil {
			writeTaskCreateError(w, derr)
			return
		}
		s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "external.remove", Target: id, Result: "accepted"})
		writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeInstanceNotFound, "实例不存在："+id, map[string]any{"instanceId": id})
		return
	}
	if detail.Status == model.InstanceStatusUninstalled {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "实例已卸载", map[string]any{"instanceId": id})
		return
	}
	task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
		Type:           model.TaskTypeInstanceAction,
		TargetID:       id,
		Steps:          []string{stepValidate, stepApply, stepFinalize},
		Payload:        instanceActionPayload{InstanceID: id, Action: actionUninstall},
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if derr != nil {
		if derr.code == CodeTaskStateConflict {
			derr.message = strings.Replace(derr.message, "后再操作", "后再卸载", 1)
		}
		writeTaskCreateError(w, derr)
		return
	}
	s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "instance.uninstall", Target: id, Result: "accepted"})
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

func customSpecNeedsStorageRoot(spec *catalog.CustomSpec, mountOverrides map[string]string) bool {
	if spec == nil {
		return false
	}
	if strings.Contains(spec.ComposeText, "${STORAGE}") {
		return true
	}
	for _, mount := range spec.Mounts {
		raw := strings.TrimSpace(mount.Default)
		if override := strings.TrimSpace(mountOverrides[mount.Name]); override != "" {
			raw = override
		}
		if strings.Contains(raw, "${STORAGE}") {
			return true
		}
	}
	for _, env := range spec.Envs {
		if !env.Secret && strings.Contains(env.Default, "${STORAGE}") {
			return true
		}
	}
	return false
}
