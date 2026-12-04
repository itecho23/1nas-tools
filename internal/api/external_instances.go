package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

const externalPrefsSettingKey = "external.apps.prefs"

// instanceCapabilities describes which management actions an instance supports.
type instanceCapabilities struct {
	StartStop  bool `json:"startStop"`
	Logs       bool `json:"logs"`
	EditConfig bool `json:"editConfig"`
	Update     bool `json:"update"`
	Backup     bool `json:"backup"`
	Remove     bool `json:"remove"`
}

// externalMeta is attached to instanceItem when Source == "external".
type externalMeta struct {
	Kind              string                   `json:"kind"`
	GroupKey          string                   `json:"groupKey"`
	DefaultName       string                   `json:"defaultName"`
	Image             string                   `json:"image"`
	ContainerCount    int                      `json:"containerCount"`
	Containers        []discovery.ContainerRef `json:"containers"`
	ComposeProject    string                   `json:"composeProject,omitempty"`
	ComposeWorkingDir string                   `json:"composeWorkingDir,omitempty"`
	ComposeFiles      []string                 `json:"composeFiles,omitempty"`
	WebURL            string                   `json:"webUrl,omitempty"`
	IconColor         string                   `json:"iconColor,omitempty"`
	ShowDesktopMode   int                      `json:"showDesktopMode"`
	ShowOnDesktop     bool                     `json:"showOnDesktop"`
	Hidden            bool                     `json:"hidden"`
}

type externalInstancePatchRequest struct {
	DisplayName *string `json:"displayName,omitempty"`
	WebURL      *string `json:"webUrl,omitempty"`
	IconColor   *string `json:"iconColor,omitempty"`
	ShowDesktop *int    `json:"showDesktop,omitempty"`
	Hidden      *bool   `json:"hidden,omitempty"`
}

func managedCapabilities(source string) *instanceCapabilities {
	return &instanceCapabilities{
		StartStop:  true,
		Logs:       true,
		EditConfig: true,
		Update:     source == catalogSourceBuiltin,
		Backup:     true,
		Remove:     true,
	}
}

func externalCapabilities() *instanceCapabilities {
	return &instanceCapabilities{
		StartStop:  true,
		Logs:       true,
		EditConfig: false,
		Update:     false,
		Backup:     false,
		Remove:     true,
	}
}

func (s *Server) loadExternalPrefs(ctx context.Context) map[string]discovery.Pref {
	raw, ok, err := s.store.GetSetting(ctx, externalPrefsSettingKey)
	if err != nil || !ok || strings.TrimSpace(raw) == "" {
		return map[string]discovery.Pref{}
	}
	var prefs map[string]discovery.Pref
	if err := json.Unmarshal([]byte(raw), &prefs); err != nil || prefs == nil {
		return map[string]discovery.Pref{}
	}
	return prefs
}

func (s *Server) saveExternalPref(ctx context.Context, groupKey string, mutate func(pref *discovery.Pref)) (discovery.Pref, error) {
	s.externalPrefMu.Lock()
	defer s.externalPrefMu.Unlock()
	prefs := s.loadExternalPrefs(ctx)
	pref, ok := prefs[groupKey]
	if !ok {
		pref = discovery.Pref{GroupKey: groupKey, ShowDesktop: discovery.ShowDesktopAuto}
	}
	pref.GroupKey = groupKey
	mutate(&pref)
	pref.UpdatedAt = s.now().UTC().Format(time.RFC3339)

	// Drop empty default entries so the setting table stays compact.
	if pref.DisplayName == "" && pref.IconColor == "" && pref.WebURL == "" && pref.ShowDesktop == discovery.ShowDesktopAuto && !pref.Hidden {
		delete(prefs, groupKey)
	} else {
		prefs[groupKey] = pref
	}
	encoded, err := json.Marshal(prefs)
	if err != nil {
		return discovery.Pref{}, err
	}
	if err := s.store.SetSetting(ctx, externalPrefsSettingKey, string(encoded)); err != nil {
		return discovery.Pref{}, err
	}
	return pref, nil
}

func (s *Server) discoverExternalApps(ctx context.Context, managed []instances.Detail, forceRefresh bool) []discovery.ExternalApp {
	if s.discovery == nil {
		return nil
	}
	managedIDs := make(map[string]struct{}, len(managed))
	for _, detail := range managed {
		if detail.Status == model.InstanceStatusUninstalled {
			continue
		}
		managedIDs[detail.ID] = struct{}{}
	}
	selfID := ""
	if self := s.currentSelf(ctx); self.Container != nil {
		selfID = self.Container.ID
	}
	prefs := s.loadExternalPrefs(ctx)
	apps, err := s.discovery.Discover(ctx, discovery.DiscoverParams{
		ManagedIDs:      managedIDs,
		SelfContainerID: selfID,
		Catalog:         s.catalog(),
		Prefs:           prefs,
		ForceRefresh:    forceRefresh,
	})
	if err != nil {
		s.logger.Debug("discover external docker containers failed", "error", err)
		return nil
	}
	return apps
}

func (s *Server) findExternalApp(ctx context.Context, id string, forceRefresh bool) (*discovery.ExternalApp, error) {
	if s.discovery == nil {
		return nil, instances.ErrNotFound
	}
	managed, err := s.instances.List(ctx)
	if err != nil {
		return nil, err
	}
	apps := s.discoverExternalApps(ctx, managed, forceRefresh)
	for i := range apps {
		if apps[i].ID == id {
			app := apps[i]
			return &app, nil
		}
	}
	return nil, instances.ErrNotFound
}

func (s *Server) externalInstanceItem(ctx context.Context, app discovery.ExternalApp) instanceItem {
	mapper := s.pathMapper(ctx)
	mounts := make([]model.InstanceMount, len(app.Mounts))
	for i, mount := range app.Mounts {
		if strings.HasPrefix(mount.HostPath, "/") {
			mount.HostPath = mapper.ToHost(mount.HostPath)
		}
		mounts[i] = mount
	}
	workDir := app.ComposeWorkingDir
	if strings.HasPrefix(workDir, "/") {
		workDir = mapper.ToHost(workDir)
	}
	composeFiles := make([]string, len(app.ComposeFiles))
	for i, file := range app.ComposeFiles {
		if strings.HasPrefix(file, "/") {
			composeFiles[i] = mapper.ToHost(file)
		} else {
			composeFiles[i] = file
		}
	}
	appID := app.MatchedAppID
	iconURL := ""
	if appID != "" {
		iconURL = "/api/v1/catalog/apps/" + appID + "/icon"
	} else {
		appID = app.DefaultName
	}
	detail := instances.Detail{
		Instance: model.Instance{
			ID:              app.ID,
			AppID:           appID,
			TemplateVersion: imageTagForDisplay(app.Image),
			Name:            app.Name,
			Status:          app.Status,
			ComposeDir:      workDir,
			CreatedAt:       app.CreatedAt,
		},
		Ports:  app.Ports,
		Mounts: mounts,
	}
	return instanceItem{
		Detail:  detail,
		Source:  catalogSourceExternal,
		IconURL: iconURL,
		External: &externalMeta{
			Kind:              app.Kind,
			GroupKey:          app.GroupKey,
			DefaultName:       app.DefaultName,
			Image:             app.Image,
			ContainerCount:    len(app.Containers),
			Containers:        app.Containers,
			ComposeProject:    app.ComposeProject,
			ComposeWorkingDir: workDir,
			ComposeFiles:      composeFiles,
			WebURL:            app.WebURL,
			IconColor:         app.IconColor,
			ShowDesktopMode:   app.ShowDesktopMode,
			ShowOnDesktop:     app.ShowOnDesktop,
			Hidden:            app.Hidden,
		},
		Capabilities: externalCapabilities(),
	}
}

func imageTagForDisplay(image string) string {
	image = strings.TrimSpace(image)
	if image == "" {
		return ""
	}
	if at := strings.IndexByte(image, '@'); at > 0 {
		image = image[:at]
	}
	lastSlash := strings.LastIndexByte(image, '/')
	lastColon := strings.LastIndexByte(image, ':')
	if lastColon > lastSlash {
		return image[lastColon+1:]
	}
	return ""
}

func (s *Server) runExternalActionTask(ctx context.Context, run *tasks.Run, payload instanceActionPayload) error {
	action := strings.ToLower(strings.TrimSpace(payload.Action))
	var app *discovery.ExternalApp
	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		switch action {
		case "start", "stop", "restart", actionUninstall:
		default:
			return errors.New("不支持的操作：" + action)
		}
		found, err := s.findExternalApp(stepCtx, payload.InstanceID, true)
		if err != nil {
			if errors.Is(err, instances.ErrNotFound) {
				return errors.New("外部容器不存在或已被移除：" + payload.InstanceID)
			}
			return err
		}
		app = found
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_ACTION_INVALID", err.Error())
	}

	if err := run.Step(ctx, stepApply, func(stepCtx context.Context) error {
		switch action {
		case "start":
			run.Log("info", fmt.Sprintf("启动外部容器 %s（%d 个容器）", app.Name, len(app.Containers)))
			return s.discovery.Start(stepCtx, *app)
		case "stop":
			run.Log("info", fmt.Sprintf("停止外部容器 %s（%d 个容器）", app.Name, len(app.Containers)))
			return s.discovery.Stop(stepCtx, *app)
		case "restart":
			run.Log("info", fmt.Sprintf("重启外部容器 %s（%d 个容器）", app.Name, len(app.Containers)))
			return s.discovery.Restart(stepCtx, *app)
		case actionUninstall:
			run.Log("info", fmt.Sprintf("移除外部容器 %s（保留宿主机挂载文件与数据卷）", app.Name))
			return s.discovery.Remove(stepCtx, *app)
		}
		return nil
	}); err != nil {
		code := "E_COMPOSE_UP"
		if action == "stop" || action == actionUninstall {
			code = "E_COMPOSE_DOWN"
		}
		return tasks.Fail(code, err.Error())
	}

	if err := run.Step(ctx, stepFinalize, func(stepCtx context.Context) error {
		s.discovery.Invalidate()
		if action == actionUninstall {
			run.Log("info", "外部容器已移除，数据目录与数据卷保留在本机")
		} else {
			run.Log("info", "外部容器状态已同步")
		}
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_WRITE", err.Error())
	}
	return nil
}

func (s *Server) handleExternalInstanceLogs(w http.ResponseWriter, r *http.Request, id string) {
	app, err := s.findExternalApp(r.Context(), id, false)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	query := r.URL.Query()
	tail := 200
	if raw := strings.TrimSpace(query.Get("tail")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > compose.MaxLogTail {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "tail 范围为 1-"+strconv.Itoa(compose.MaxLogTail), map[string]any{"field": "tail"})
			return
		}
		tail = n
	}
	service := strings.TrimSpace(query.Get("service"))
	if service != "" && !serviceNamePattern.MatchString(service) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "service 名称不合法", map[string]any{"field": "service"})
		return
	}
	since := strings.TrimSpace(query.Get("since"))
	if since != "" && !sincePattern.MatchString(since) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "since 需为时间戳或 10m 这类时长", map[string]any{"field": "since"})
		return
	}

	services := make([]string, 0, len(app.Containers))
	for _, ctr := range app.Containers {
		services = append(services, ctr.Service)
	}
	if service != "" && !contains(services, service) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "实例没有服务："+service, map[string]any{"field": "service", "services": services})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	lines, err := s.discovery.Logs(ctx, *app, compose.LogOptions{Service: service, Tail: tail, Since: since})
	if err != nil {
		writeLogsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, instanceLogsResponse{
		InstanceID: app.ID,
		Services:   services,
		Service:    service,
		Tail:       tail,
		Lines:      lines,
		FetchedAt:  time.Now().UTC(),
	})
}

func (s *Server) handleExternalInstanceConfig(w http.ResponseWriter, r *http.Request, id string) {
	app, err := s.findExternalApp(r.Context(), id, false)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	inspect, err := s.discovery.Inspect(r.Context(), *app)
	if err != nil {
		writeError(w, http.StatusBadGateway, CodeInternal, "读取外部容器详情失败："+err.Error(), map[string]any{"instanceId": id})
		return
	}
	mapper := s.pathMapper(r.Context())
	ports := make([]configPort, 0, len(inspect.Ports))
	for _, p := range inspect.Ports {
		ports = append(ports, configPort{
			Name:          p.Name,
			HostPort:      p.HostPort,
			ContainerPort: p.ContainerPort,
			Protocol:      p.Protocol,
			BindIP:        p.BindIP,
			LoopbackOnly:  p.LoopbackOnly,
		})
	}
	mounts := make([]configMount, 0, len(inspect.Mounts))
	for _, m := range inspect.Mounts {
		hostPath := m.HostPath
		if m.Type == "bind" && strings.HasPrefix(hostPath, "/") {
			hostPath = mapper.ToHost(hostPath)
		}
		mounts = append(mounts, configMount{
			Role:     m.Role,
			HostPath: hostPath,
			Target:   m.Target,
			Mode:     m.Mode,
			Type:     m.Type,
		})
	}
	workDir := app.ComposeWorkingDir
	if strings.HasPrefix(workDir, "/") {
		workDir = mapper.ToHost(workDir)
	}
	composeFiles := make([]string, len(app.ComposeFiles))
	for i, file := range app.ComposeFiles {
		if strings.HasPrefix(file, "/") {
			composeFiles[i] = mapper.ToHost(file)
		} else {
			composeFiles[i] = file
		}
	}
	appID := app.MatchedAppID
	if appID == "" {
		appID = app.DefaultName
	}
	writeJSON(w, http.StatusOK, instanceConfigResponse{
		InstanceID:        app.ID,
		AppID:             appID,
		Name:              app.Name,
		Source:            catalogSourceExternal,
		Status:            app.Status,
		ReadOnly:          true,
		Image:             app.Image,
		Ports:             ports,
		Mounts:            mounts,
		Env:               map[string]string{},
		ExtraEnv:          map[string]string{},
		SecretKeys:        []string{},
		ExternalEnv:       inspect.Env,
		Containers:        inspect.Containers,
		ComposeProject:    app.ComposeProject,
		ComposeWorkingDir: workDir,
		ComposeFiles:      composeFiles,
	})
}

func (s *Server) handleExternalInstancePatch(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !discovery.IsExternalID(id) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "仅支持修改外部 Docker 容器的面板偏好", map[string]any{"instanceId": id})
		return
	}
	var req externalInstancePatchRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.DisplayName != nil && len([]rune(strings.TrimSpace(*req.DisplayName))) > 64 {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "显示名称不能超过 64 个字符", map[string]any{"field": "displayName"})
		return
	}
	if req.WebURL != nil {
		rawURL := strings.TrimSpace(*req.WebURL)
		if rawURL != "" {
			parsed, err := url.Parse(rawURL)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "访问地址必须以 http:// 或 https:// 开头", map[string]any{"field": "webUrl"})
				return
			}
		}
	}
	if req.IconColor != nil {
		color := strings.TrimSpace(*req.IconColor)
		if color != "" && !catalog.IsColor(color) {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "图标颜色格式无效，应为 #RRGGBB", map[string]any{"field": "iconColor"})
			return
		}
	}
	if req.ShowDesktop != nil {
		mode := *req.ShowDesktop
		if mode != discovery.ShowDesktopAuto && mode != discovery.ShowDesktopHide && mode != discovery.ShowDesktopShow {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "showDesktop 必须为 -1（自动）、0（隐藏）或 1（显示）", map[string]any{"field": "showDesktop"})
			return
		}
	}

	app, err := s.findExternalApp(r.Context(), id, true)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	if _, err := s.saveExternalPref(r.Context(), app.GroupKey, func(pref *discovery.Pref) {
		if req.DisplayName != nil {
			pref.DisplayName = strings.TrimSpace(*req.DisplayName)
		}
		if req.WebURL != nil {
			pref.WebURL = strings.TrimSpace(*req.WebURL)
		}
		if req.IconColor != nil {
			pref.IconColor = strings.TrimSpace(*req.IconColor)
		}
		if req.ShowDesktop != nil {
			pref.ShowDesktop = *req.ShowDesktop
		}
		if req.Hidden != nil {
			pref.Hidden = *req.Hidden
		}
	}); err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "保存外部应用偏好失败", nil)
		return
	}
	s.discovery.Invalidate()
	updated, err := s.findExternalApp(r.Context(), id, true)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	s.auditRequest(r, "external.prefs", app.GroupKey, "success", "")
	writeJSON(w, http.StatusOK, s.externalInstanceItem(r.Context(), *updated))
}
