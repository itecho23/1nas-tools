package api

import (
	"context"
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
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
	"github.com/itecho23/1nas-tools/internal/renderer"
	"github.com/itecho23/1nas-tools/internal/tasks"
	"gopkg.in/yaml.v3"
)

// Task steps of a runtime configuration update.
const (
	stepBackup   = "backup"
	stepRollback = "rollback"
)

// instanceConfigResponse is the editable runtime configuration of one
// instance. Secret values are never part of the response: only their names.
type instanceConfigResponse struct {
	InstanceID        string                              `json:"instanceId"`
	AppID             string                              `json:"appId"`
	Name              string                              `json:"name"`
	Source            string                              `json:"source"`
	Status            string                              `json:"status"`
	ReadOnly          bool                                `json:"readOnly,omitempty"`
	Image             string                              `json:"image,omitempty"`
	HostIP            string                              `json:"hostIp"`
	AllowAnyBind      bool                                `json:"allowAnyBind"`
	PUID              int                                 `json:"puid"`
	PGID              int                                 `json:"pgid"`
	TZ                string                              `json:"tz"`
	DataRoot          string                              `json:"dataRoot,omitempty"`
	StorageRoot       string                              `json:"storageRoot,omitempty"`
	Ports             []configPort                        `json:"ports"`
	Mounts            []configMount                       `json:"mounts"`
	Env               map[string]string                   `json:"env"`
	ExtraEnv          map[string]string                   `json:"extraEnv"`
	SecretKeys        []string                            `json:"secretKeys"`
	ExternalEnv       []discovery.EnvItem                 `json:"externalEnv,omitempty"`
	Containers        []discovery.ContainerInspectSummary `json:"containers,omitempty"`
	ComposeProject    string                              `json:"composeProject,omitempty"`
	ComposeWorkingDir string                              `json:"composeWorkingDir,omitempty"`
	ComposeFiles      []string                            `json:"composeFiles,omitempty"`
	Snapshot          bool                                `json:"snapshot"`
	ComposeMirror     string                              `json:"-"`
}

// instanceConfigRequest is the body of PUT /api/v1/instances/{id}/config.
type instanceConfigRequest struct {
	HostIP       *string           `json:"hostIp,omitempty"`
	AllowAnyBind *bool             `json:"allowAnyBind,omitempty"`
	Ports        *[]configPort     `json:"ports,omitempty"`
	Mounts       *[]configMount    `json:"mounts,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Secrets      map[string]string `json:"secrets,omitempty"`
}

// instanceConfigPayload is the persisted task input of a configuration
// update. Secrets are resolved when the task runs and are stored encrypted.
type instanceConfigPayload struct {
	InstanceID   string            `json:"instanceId"`
	HostIP       string            `json:"hostIp"`
	AllowAnyBind bool              `json:"allowAnyBind"`
	Ports        []configPort      `json:"ports"`
	Mounts       []configMount     `json:"mounts"`
	Env          map[string]string `json:"env"`
	Secrets      map[string]string `json:"secrets,omitempty"`
}

// configPlan is the validated update plan shared by the request handler and
// the task runner.
type configPlan struct {
	app        catalog.App
	detail     instances.Detail
	snapshot   configSnapshot
	hostIP     string
	allowAny   bool
	rendered   *renderer.Plan
	secrets    map[string]string // plaintext secrets to store
	extraPorts []renderer.ExtraPort
	mountKinds map[string]string // mount role -> bind|volume
}

// handleInstanceConfig returns the current editable configuration.
func (s *Server) handleInstanceConfig(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if discovery.IsExternalID(id) {
		s.handleExternalInstanceConfig(w, r, id)
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	response, err := s.loadInstanceConfig(r.Context(), *detail)
	if err != nil {
		if errors.Is(err, errInstanceUnsupported) {
			writeError(w, http.StatusConflict, CodeTaskStateConflict, err.Error(), map[string]any{"instanceId": id})
			return
		}
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例配置失败："+err.Error(), map[string]any{"instanceId": id})
		return
	}
	response.Source = s.instanceSource(*detail)
	response.Status = detail.Status
	response.Mounts = s.hostPathConfigMounts(r.Context(), response.Mounts)
	writeJSON(w, http.StatusOK, response)
}

// handleInstanceSecretsReveal decrypts and returns the stored generated secrets
// of a managed instance when the logged-in administrator explicitly requests to
// view them (CSRF-protected, uncached, audited).
func (s *Server) handleInstanceSecretsReveal(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if discovery.IsExternalID(id) {
		writeError(w, http.StatusNotFound, CodeInstanceNotFound, "外部容器未托管应用密钥", map[string]any{"instanceId": id})
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	secrets, err := s.instances.Secrets(r.Context(), detail.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例密钥失败", map[string]any{"instanceId": id})
		return
	}
	if secrets == nil {
		secrets = map[string]string{}
	}
	s.recordAudit(r.Context(), model.AuditEvent{
		IP:     clientIP(r),
		Action: "instance.secrets.reveal",
		Target: detail.ID,
		Result: "success",
		Detail: detail.AppID,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"instanceId": detail.ID,
		"secrets":    secrets,
	})
}

var errInstanceUnsupported = errors.New("实例缺少可编辑的 compose 配置")

func writeInstanceLookupError(w http.ResponseWriter, id string, err error) {
	if errors.Is(err, instances.ErrNotFound) {
		writeError(w, http.StatusNotFound, CodeInstanceNotFound, "实例不存在："+id, map[string]any{"instanceId": id})
		return
	}
	writeError(w, http.StatusInternalServerError, CodeInternal, "读取实例失败", nil)
}

func (s *Server) instanceSource(detail instances.Detail) string {
	if _, ok := readCustomMeta(detail.ComposeDir); ok {
		return catalogSourceCustom
	}
	return catalogSourceBuiltin
}

// loadInstanceConfig builds the editable configuration from config.json when
// present and falls back to compose.yaml + the instance tables for instances
// deployed before the snapshot existed.
func (s *Server) loadInstanceConfig(ctx context.Context, detail instances.Detail) (*instanceConfigResponse, error) {
	app, _, _, ok := s.instanceApp(detail)
	custom, isCustom := readCustomMeta(detail.ComposeDir)
	if !ok && !isCustom {
		return nil, fmt.Errorf("应用 %s 不在目录中", detail.AppID)
	}
	if isCustom {
		app = catalog.App{ID: custom.AppID, Name: custom.Name}
	}
	composePath := filepath.Join(detail.ComposeDir, "compose.yaml")
	document, err := os.ReadFile(composePath)
	if err != nil {
		return nil, errInstanceUnsupported
	}
	service, err := decodeInstanceService(document, detail.Name)
	if err != nil {
		return nil, errInstanceUnsupported
	}
	snapshot, fromSnapshot := readConfigSnapshot(detail.ComposeDir)
	if !fromSnapshot {
		snapshot = s.deriveConfigSnapshot(detail, app, document, service)
	}
	snapshot = mergeStoredConfig(snapshot, detail)
	if storedSecrets, secErr := s.instances.Secrets(ctx, detail.ID); secErr == nil && len(storedSecrets) > 0 {
		scrubEmbeddedSecrets(snapshot.Env, storedSecrets)
		scrubEmbeddedSecrets(snapshot.ExtraEnv, storedSecrets)
	}
	response := &instanceConfigResponse{
		InstanceID:   detail.ID,
		AppID:        detail.AppID,
		Name:         detail.Name,
		Source:       s.instanceSource(detail),
		Status:       detail.Status,
		HostIP:       snapshot.HostIP,
		AllowAnyBind: snapshot.AllowAnyBind,
		PUID:         snapshot.PUID,
		PGID:         snapshot.PGID,
		TZ:           snapshot.TZ,
		DataRoot:     snapshot.DataRoot,
		StorageRoot:  snapshot.StorageRoot,
		Ports:        snapshot.Ports,
		Mounts:       snapshot.Mounts,
		Env:          snapshot.Env,
		ExtraEnv:     snapshot.ExtraEnv,
		SecretKeys:   snapshot.SecretKeys,
		Snapshot:     fromSnapshot,
	}
	if response.Ports == nil {
		response.Ports = []configPort{}
	}
	if response.Mounts == nil {
		response.Mounts = []configMount{}
	}
	if response.Env == nil {
		response.Env = map[string]string{}
	}
	if response.ExtraEnv == nil {
		response.ExtraEnv = map[string]string{}
	}
	if response.SecretKeys == nil {
		response.SecretKeys = []string{}
	}
	return response, nil
}

// mergeStoredConfig overlays the authoritative rows of the instance tables on
// a snapshot (a snapshot from an older version may be stale).
func mergeStoredConfig(snapshot configSnapshot, detail instances.Detail) configSnapshot {
	if len(detail.Ports) > 0 {
		known := map[string]configPort{}
		for _, port := range snapshot.Ports {
			known[port.Name] = port
		}
		ports := make([]configPort, 0, len(detail.Ports))
		for _, port := range detail.Ports {
			entry := configPort{Name: port.Name, HostPort: port.HostPort, ContainerPort: port.ContainerPort, Protocol: port.Protocol, BindIP: port.BindIP}
			if old, ok := known[port.Name]; ok {
				entry.Extra = old.Extra
			}
			ports = append(ports, entry)
		}
		snapshot.Ports = ports
	}
	if len(detail.Mounts) > 0 {
		known := map[string]configMount{}
		for _, mount := range snapshot.Mounts {
			known[mount.Role] = mount
		}
		mounts := make([]configMount, 0, len(detail.Mounts))
		for _, mount := range detail.Mounts {
			entry := configMount{Role: mount.Role, HostPath: mount.HostPath, Target: mount.Target, Mode: mount.Mode, Type: "bind"}
			if old, ok := known[mount.Role]; ok {
				entry.Type = old.Type
				entry.Extra = old.Extra
			}
			if entry.HostPath == "" {
				entry.Type = "volume"
			}
			mounts = append(mounts, entry)
		}
		snapshot.Mounts = mounts
	}
	if len(detail.SecretKeys) > 0 {
		keys := append([]string(nil), detail.SecretKeys...)
		for _, key := range snapshot.SecretKeys {
			duplicate := false
			for _, existing := range keys {
				if existing == key {
					duplicate = true
					break
				}
			}
			if !duplicate {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		snapshot.SecretKeys = keys
	}
	return snapshot
}

// deriveConfigSnapshot reconstructs the editable configuration of a legacy
// instance from its compose.yaml and stored rows.
func (s *Server) deriveConfigSnapshot(detail instances.Detail, app catalog.App, document []byte, service instanceService) configSnapshot {
	snapshot := configSnapshot{
		Version:      1,
		InstanceID:   detail.ID,
		AppID:        detail.AppID,
		Source:       s.instanceSource(detail),
		InstanceName: detail.Name,
		HostIP:       "127.0.0.1",
		PUID:         1000,
		PGID:         1000,
		TZ:           "Asia/Shanghai",
		Ports:        []configPort{},
		Mounts:       []configMount{},
		Env:          map[string]string{},
		ExtraEnv:     map[string]string{},
		SecretKeys:   []string{},
		AllowAnyBind: false,
	}
	for name, value := range service.Environment {
		switch name {
		case "PUID":
			snapshot.PUID, _ = parsePositiveInt(value, snapshot.PUID)
		case "PGID":
			snapshot.PGID, _ = parsePositiveInt(value, snapshot.PGID)
		case "TZ":
			if strings.TrimSpace(value) != "" {
				snapshot.TZ = value
			}
		}
	}
	bindResolved := false
	declaredPorts := map[string]struct {
		name string
		port catalog.Port
	}{}
	for name, port := range app.Ports {
		declaredPorts[fmt.Sprintf("%d/%s", port.Container, normalizeProtocolName(port.Protocol))] = struct {
			name string
			port catalog.Port
		}{name, port}
	}
	for _, entry := range service.Ports {
		bindIP, hostPort, containerPort, protocol, ok := parseComposePort(entry)
		if !ok {
			continue
		}
		if bindIP != "" && !bindResolved {
			snapshot.HostIP = bindIP
			bindResolved = true
			if ip := net.ParseIP(bindIP); ip != nil && ip.IsUnspecified() {
				snapshot.AllowAnyBind = true
			}
		}
		item := configPort{HostPort: hostPort, ContainerPort: containerPort, Protocol: protocol, BindIP: bindIP}
		if declared, found := declaredPorts[fmt.Sprintf("%d/%s", containerPort, protocol)]; found {
			item.Name = declared.name
		} else {
			item.Name = fmt.Sprintf("extra-%d", hostPort)
			item.Extra = true
		}
		snapshot.Ports = append(snapshot.Ports, item)
	}
	declaredMounts := map[string]catalog.Mount{}
	for _, mount := range app.Mounts {
		declaredMounts[mount.Target] = mount
	}
	for _, entry := range service.Volumes {
		source, target, mode, ok := parseComposeVolume(entry)
		if !ok {
			continue
		}
		item := configMount{HostPath: source, Target: target, Mode: mode, Type: "bind"}
		if declared, found := declaredMounts[target]; found {
			item.Type = declared.Type
		} else {
			item.Type = "bind"
			item.Extra = true
		}
		snapshot.Mounts = append(snapshot.Mounts, item)
	}
	secretNames := map[string]bool{}
	for _, key := range detail.SecretKeys {
		secretNames[key] = true
		snapshot.SecretKeys = append(snapshot.SecretKeys, key)
	}
	for name, value := range service.Environment {
		if secretNames[name] {
			continue
		}
		spec, declared := app.Env[name]
		if strings.HasPrefix(value, "$") || value == "" {
			continue
		}
		// Keep declared values even when they equal the default, exactly like
		// configSnapshotFromPlan does for instances with a config.json.
		if declared && !spec.Secret {
			snapshot.Env[name] = value
			continue
		}
		if !declared {
			snapshot.ExtraEnv[name] = value
		}
	}
	// Stored rows win: they carry the runtime values the container uses.
	return mergeStoredConfig(snapshot, detail)
}

// scrubEmbeddedSecrets removes any non-secret environment entry whose value
// embeds a stored secret plaintext (for example a template-derived composite
// variable like DUFS_AUTH or DATABASE_URL read from legacy compose.yaml or an
// older config.json).
func scrubEmbeddedSecrets(entries map[string]string, secrets map[string]string) {
	if len(entries) == 0 || len(secrets) == 0 {
		return
	}
	for key, value := range entries {
		for _, secret := range secrets {
			if len(secret) >= 8 && strings.Contains(value, secret) {
				delete(entries, key)
				break
			}
		}
	}
}

func stringifyDefault(value any) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		return typed, nil
	case int:
		return fmt.Sprintf("%d", typed), nil
	case int64:
		return fmt.Sprintf("%d", typed), nil
	case float64:
		return fmt.Sprintf("%v", typed), nil
	case bool:
		return fmt.Sprintf("%t", typed), nil
	default:
		return fmt.Sprint(typed), nil
	}
}

func parsePositiveInt(value string, fallback int) (int, bool) {
	parsed := 0
	if _, err := fmt.Sscanf(strings.TrimSpace(value), "%d", &parsed); err != nil || parsed <= 0 {
		return fallback, false
	}
	return parsed, true
}

func parseEnvBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// instanceService is the subset of the compose service needed to rebuild a
// configuration.
type instanceService struct {
	Image       string
	Environment map[string]string
	Ports       []string
	Volumes     []string
}

func decodeInstanceService(document []byte, instanceName string) (instanceService, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(document, &root); err != nil {
		return instanceService{}, err
	}
	if len(root.Content) == 0 {
		return instanceService{}, errors.New("compose 文档为空")
	}
	services := mappingValueNode(root.Content[0], "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return instanceService{}, errors.New("compose 文档缺少 services")
	}
	var main *yaml.Node
	var first *yaml.Node
	for index := 0; index+1 < len(services.Content); index += 2 {
		value := services.Content[index+1]
		if first == nil {
			first = value
		}
		if name := mappingValueNode(value, "container_name"); name != nil && name.Value == instanceName {
			main = value
			break
		}
	}
	if main == nil {
		main = first
	}
	if main == nil || main.Kind != yaml.MappingNode {
		return instanceService{}, errors.New("compose 文档没有 service")
	}
	service := instanceService{Environment: map[string]string{}}
	if image := mappingValueNode(main, "image"); image != nil {
		service.Image = image.Value
	}
	if environment := mappingValueNode(main, "environment"); environment != nil {
		entries, err := decodeEnvironment(environment)
		if err != nil {
			return instanceService{}, err
		}
		service.Environment = entries
	}
	for _, key := range []string{"ports", "volumes"} {
		node := mappingValueNode(main, key)
		if node == nil || node.Kind != yaml.SequenceNode {
			continue
		}
		values := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			values = append(values, item.Value)
		}
		if key == "ports" {
			service.Ports = values
		} else {
			service.Volumes = values
		}
	}
	return service, nil
}

func mappingValueNode(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}
	return nil
}

func decodeEnvironment(node *yaml.Node) (map[string]string, error) {
	entries := map[string]string{}
	switch node.Kind {
	case yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := strings.TrimSpace(node.Content[index].Value)
			var raw any
			if err := node.Content[index+1].Decode(&raw); err != nil {
				return nil, err
			}
			value := fmt.Sprint(raw)
			if raw == nil {
				value = ""
			}
			entries[key] = value
		}
	case yaml.SequenceNode:
		for _, item := range node.Content {
			key, value, ok := strings.Cut(item.Value, "=")
			if !ok {
				entries[strings.TrimSpace(item.Value)] = ""
				continue
			}
			entries[strings.TrimSpace(key)] = value
		}
	}
	return entries, nil
}

func normalizeProtocolName(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "udp", "udp6":
		return "udp"
	default:
		return "tcp"
	}
}

// parseComposePort parses "[ip:]<host>:<container>[/protocol]".
func parseComposePort(entry string) (string, int, int, string, bool) {
	value := strings.TrimSpace(entry)
	if value == "" {
		return "", 0, 0, "", false
	}
	protocol := "tcp"
	if slash := strings.LastIndex(value, "/"); slash >= 0 {
		protocol = normalizeProtocolName(value[slash+1:])
		value = value[:slash]
	}
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "", 0, 0, "", false
	}
	ip := ""
	hostRaw, containerRaw := parts[len(parts)-2], parts[len(parts)-1]
	if len(parts) == 3 {
		ip = parts[0]
	}
	hostPort := 0
	containerPort := 0
	if _, err := fmt.Sscanf(strings.TrimSpace(hostRaw), "%d", &hostPort); err != nil {
		return "", 0, 0, "", false
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(containerRaw), "%d", &containerPort); err != nil {
		return "", 0, 0, "", false
	}
	return ip, hostPort, containerPort, protocol, true
}

// parseComposeVolume parses "source:target[:mode]".
func parseComposeVolume(entry string) (string, string, string, bool) {
	parts := strings.Split(strings.TrimSpace(entry), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "", "", "", false
	}
	mode := "rw"
	if len(parts) == 3 {
		mode = strings.TrimSpace(parts[2])
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), mode, true
}

// handleInstanceConfigUpdate validates the new runtime configuration, renders
// the updated compose document and queues the asynchronous re-apply task.
func (s *Server) handleInstanceConfigUpdate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if discovery.IsExternalID(id) {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "外部 Docker 容器暂不支持直接修改配置重建，请通过原启动方式调整", map[string]any{"instanceId": id})
		return
	}
	var req instanceConfigRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	if detail.Status == model.InstanceStatusUninstalled {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "实例已卸载，无法修改运行配置", map[string]any{"instanceId": id})
		return
	}
	// A running instance is updated in place: the config task rewrites the
	// compose files and `compose up` recreates the changed containers (and
	// rolls back to the previous files when that fails).
	plan, derr := s.planInstanceConfigUpdate(r.Context(), *detail, req)
	if derr != nil {
		status := http.StatusBadRequest
		switch derr.code {
		case CodeInternal:
			status = http.StatusInternalServerError
		case CodePortConflict, CodeTaskStateConflict:
			status = http.StatusConflict
		}
		writeError(w, status, derr.code, derr.message, derr.details)
		return
	}
	// The task re-plans from this payload, so carry every resolved non-secret
	// declared variable (including variables reset back to their default, which
	// must override any stale custom value still in config.json) plus user
	// added variables.
	taskEnv := map[string]string{}
	for key, value := range plan.snapshot.ExtraEnv {
		taskEnv[key] = value
	}
	for key, value := range plan.rendered.Env {
		if spec, declared := plan.app.Env[key]; declared && !spec.Secret {
			taskEnv[key] = value
		}
	}
	for key, value := range plan.snapshot.Env {
		taskEnv[key] = value
	}
	payload := instanceConfigPayload{
		InstanceID:   detail.ID,
		HostIP:       plan.hostIP,
		AllowAnyBind: plan.allowAny,
		Ports:        plan.snapshot.Ports,
		Mounts:       plan.snapshot.Mounts,
		Env:          taskEnv,
		Secrets:      plan.secrets,
	}
	task, derr := s.createInstanceTask(r.Context(), tasks.CreateParams{
		Type:           model.TaskTypeInstanceConfigUpdate,
		TargetID:       detail.ID,
		Steps:          []string{stepValidate, stepBackup, stepPrepare, stepApply, stepHealth, stepFinalize},
		Payload:        payload,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if derr != nil {
		writeTaskCreateError(w, derr)
		return
	}
	s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), Action: "instance.config", Target: detail.ID, Result: "accepted", Detail: plan.app.ID})
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

// planInstanceConfigUpdate resolves the request against the current
// configuration and validates paths, ports and environment variables.
func (s *Server) planInstanceConfigUpdate(ctx context.Context, detail instances.Detail, req instanceConfigRequest) (*configPlan, *deploymentError) {
	return s.planInstanceConfig(ctx, detail, req, planOptions{Secrets: true})
}

// planOptions tunes the validation for its caller: the read-only preview used
// by the task runner skips secret generation and host port allocation, while
// the API handler performs the complete validation.
type planOptions struct {
	Secrets bool
	// App and AppDir re-render the instance with another package version
	// (app updates). Nil keeps the pinned package.
	App    *catalog.App
	AppDir string
}

func (s *Server) planInstanceConfig(ctx context.Context, detail instances.Detail, req instanceConfigRequest, options planOptions) (*configPlan, *deploymentError) {
	current, err := s.loadInstanceConfig(ctx, detail)
	if err != nil {
		if errors.Is(err, errInstanceUnsupported) {
			return nil, &deploymentError{code: CodeTaskStateConflict, message: "实例缺少可编辑的 compose 配置：" + detail.ID}
		}
		return nil, &deploymentError{code: CodeInternal, message: "读取实例配置失败：" + err.Error()}
	}
	target := configSnapshot{
		Version:      1,
		InstanceID:   detail.ID,
		AppID:        detail.AppID,
		Source:       current.Source,
		InstanceName: detail.Name,
		HostIP:       current.HostIP,
		AllowAnyBind: current.AllowAnyBind,
		PUID:         current.PUID,
		PGID:         current.PGID,
		TZ:           current.TZ,
		DataRoot:     current.DataRoot,
		StorageRoot:  current.StorageRoot,
	}
	if req.HostIP != nil {
		target.HostIP = strings.TrimSpace(*req.HostIP)
	}
	if req.AllowAnyBind != nil {
		target.AllowAnyBind = *req.AllowAnyBind
	}
	if target.HostIP == "" {
		target.HostIP = "127.0.0.1"
	}
	ip := net.ParseIP(target.HostIP)
	if ip == nil {
		return nil, &deploymentError{code: CodeDeploymentInvalid, message: "hostIp 不是合法 IP", details: map[string]any{"hostIp": target.HostIP}}
	}
	if ip.IsUnspecified() && !target.AllowAnyBind {
		return nil, &deploymentError{code: ports.CodeBindAnyConfirm, message: "绑定 0.0.0.0/:: 会暴露到所有网卡，需要显式确认", details: map[string]any{"hostIp": target.HostIP}}
	}
	app, appDir, _, ok := s.instanceApp(detail)
	if options.App != nil {
		app, appDir, ok = *options.App, options.AppDir, true
	}
	custom, isCustom := readCustomMeta(detail.ComposeDir)
	if !ok && !isCustom {
		return nil, &deploymentError{code: CodeAppNotFound, message: "应用不存在：" + detail.AppID}
	}
	if isCustom {
		app = catalog.App{ID: custom.AppID, Name: custom.Name}
	}

	// Ports keep the request order (declared ports first) so synthetic names
	// of extra ports stay stable. Duplicate container ports are rejected:
	// the template is rewritten by container port.
	portsList := portRequests(current.Ports)
	if req.Ports != nil {
		portsList = portRequests(*req.Ports)
	}
	portsList = orderConfigPorts(app, portsList)
	seenContainer := map[string]bool{}
	hostOverrides := map[string]renderer.PortOverride{}
	for _, port := range portsList {
		protocol := normalizeProtocolName(port.Protocol)
		key := fmt.Sprintf("%d/%s", port.ContainerPort, protocol)
		if seenContainer[key] {
			return nil, &deploymentError{code: ports.CodePortConflict, message: fmt.Sprintf("容器端口 %d/%s 被重复映射", port.ContainerPort, protocol), details: map[string]any{"containerPort": port.ContainerPort, "protocol": protocol}}
		}
		seenContainer[key] = true
		if !port.Extra {
			hostOverrides[port.Name] = renderer.PortOverride{HostPort: port.HostPort}
		}
	}

	mountsList := mountInputs(current.Mounts)
	if req.Mounts != nil {
		mountsList = mountInputs(*req.Mounts)
	}

	mountOverrides := map[string]string{}
	extraMounts := []renderer.ExtraMount{}
	seenTarget := map[string]bool{}
	for _, mount := range mountsList {
		if seenTarget[mount.Target] {
			return nil, &deploymentError{code: CodePathInvalid, message: "挂载的容器内路径重复：" + mount.Target, details: map[string]any{"target": mount.Target}}
		}
		seenTarget[mount.Target] = true
		target.DataRoot = s.normalizeDeployHostPath(ctx, target.DataRoot)
		target.StorageRoot = s.normalizeDeployHostPath(ctx, target.StorageRoot)
		extraMount := isExtraMount(app, mount)
		if extraMount {
			extraMounts = append(extraMounts, renderer.ExtraMount{Name: mount.Role, HostPath: s.normalizeDeployHostPath(ctx, mount.HostPath), Target: mount.Target, Mode: mount.Mode})
			continue
		}
		if mount.Type == "volume" {
			continue
		}
		hostPath := s.normalizeDeployHostPath(ctx, mount.HostPath)
		if hostfs.IsDockerSocketPath(hostPath) {
			mountOverrides[declaredMountRole(app, mount)] = hostPath
			continue
		}
		if cleaned, err := hostfs.ValidateHostPath(hostPath); err == nil {
			mountOverrides[declaredMountRole(app, mount)] = cleaned
		} else if strings.Contains(hostPath, "${") {
			mountOverrides[declaredMountRole(app, mount)] = hostPath
		} else {
			return nil, &deploymentError{code: CodePathInvalid, message: fmt.Sprintf("挂载 %s 的宿主路径无效：%v", mount.Role, err), details: map[string]any{"mount": mount.Role, "path": mount.HostPath}}
		}
	}

	envOverrides := declaredEnvInputs(app, current, req.Env)
	if tzVal := strings.TrimSpace(envOverrides["TZ"]); tzVal != "" {
		target.TZ = tzVal
	}
	extraEnv := extraEnvInputs(app, current, req.Env)
	if badPort := validatePortRanges(portsList); badPort != nil {
		return nil, &deploymentError{code: ports.CodePortInvalid, message: fmt.Sprintf("端口 %d 不合法（1-65535）", badPort.HostPort), details: map[string]any{"field": "ports", "hostPort": badPort.HostPort, "containerPort": badPort.ContainerPort}}
	}
	secrets := map[string]string{}
	for key, value := range req.Secrets {
		spec, declared := app.Env[key]
		if !declared || !spec.Secret {
			return nil, &deploymentError{code: CodeDeploymentInvalid, message: "密钥未在 app.yaml 中声明：" + key, details: map[string]any{"key": key}}
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		secrets[key] = value
	}
	for key, value := range req.Env {
		if spec, declared := app.Env[key]; declared && spec.Secret && strings.TrimSpace(value) != "" {
			secrets[key] = value
		}
	}

	capabilities := s.hostCapabilities(ctx)
	fs, err := s.newHostFS(ctx, capabilities.Docker.RootDir)
	if err != nil {
		return nil, &deploymentError{code: CodeHostUnavailable, message: "无法访问宿主文件系统：" + err.Error()}
	}
	allocator := s.instanceAllocator(ctx, detail, target.HostIP, capabilities.Platform.ID)
	extraRequests := []extraPortRequest{}
	for _, port := range portsList {
		if port.Extra {
			extraRequests = append(extraRequests, extraPortRequest{Name: port.Name, HostPort: port.HostPort, ContainerPort: port.ContainerPort, Protocol: port.Protocol})
		}
	}
	resolvedPorts, err := allocator.Allocate(declaredPortRequests(app, portsList, target.HostIP))
	if err != nil {
		return nil, portDeploymentError(err)
	}
	extraResolved, _, err := allocateExtraPorts(allocator, extraRequests, target.HostIP, detail.ID)
	if err != nil {
		return nil, portDeploymentError(err)
	}
	for _, allocation := range resolvedPorts {
		hostOverrides[allocation.Name] = renderer.PortOverride{HostPort: allocation.HostPort}
	}
	extraRendererPorts := toRendererExtraPorts(extraResolved)

	storedSecrets, err := s.instances.Secrets(ctx, detail.ID)
	if err != nil {
		return nil, &deploymentError{code: CodeInternal, message: "读取实例密钥失败：" + err.Error()}
	}
	renderSecrets := map[string]string{}
	for key, spec := range app.Env {
		if !spec.Secret {
			continue
		}
		if value, ok := secrets[key]; ok && value != "" {
			renderSecrets[key] = value
			continue
		}
		if value, ok := storedSecrets[key]; ok && value != "" {
			renderSecrets[key] = value
			continue
		}
		if options.Secrets {
			generated, err := generateSecretsFor(app, key)
			if err != nil {
				return nil, &deploymentError{code: CodeInternal, message: "生成应用密钥失败：" + err.Error()}
			}
			renderSecrets[key] = generated
			secrets[key] = generated
		}
	}
	params := renderer.Params{
		InstanceID:   detail.ID,
		InstanceName: detail.Name,
		DataRoot:     target.DataRoot,
		StorageRoot:  target.StorageRoot,
		PUID:         target.PUID,
		PGID:         target.PGID,
		TZ:           target.TZ,
		HostIP:       target.HostIP,
		AllowAnyBind: target.AllowAnyBind,
		Ports:        hostOverrides,
		Mounts:       mountOverrides,
		Secrets:      renderSecrets,
		Env:          envOverrides,
		ExtraEnv:     extraEnv,
		ExtraPorts:   extraRendererPorts,
		ExtraMounts:  extraMounts,
	}
	template, ok := instanceTemplate(appDir, app.Compose, detail.ComposeDir, isCustom)
	if !ok {
		return nil, &deploymentError{code: CodeTaskStateConflict, message: "实例缺少可编辑的 compose 配置：" + detail.ID}
	}
	rendered, err := renderer.Render(&app, template, params)
	if err != nil {
		return nil, &deploymentError{code: CodeDeploymentInvalid, message: "运行配置无效：" + cleanCustomError(err)}
	}
	// Reference render without env overrides: the difference lists the
	// variables the user actually customised.
	baseParams := params
	baseParams.Env = nil
	baseParams.ExtraEnv = nil
	baseParams.ExtraPorts = nil
	baseParams.ExtraMounts = nil
	var baseRender *renderer.Plan
	if len(params.Env) > 0 {
		if reference, err := renderer.Render(&app, template, baseParams); err == nil {
			baseRender = reference
		}
	}
	if err := s.preflightMounts(fs, &app, rendered); err != nil {
		return nil, portDeploymentError(err)
	}

	snapshot := configSnapshot{
		Version:      1,
		InstanceID:   detail.ID,
		AppID:        detail.AppID,
		Source:       current.Source,
		InstanceName: detail.Name,
		HostIP:       target.HostIP,
		AllowAnyBind: target.AllowAnyBind,
		PUID:         target.PUID,
		PGID:         target.PGID,
		TZ:           target.TZ,
		DataRoot:     target.DataRoot,
		StorageRoot:  target.StorageRoot,
		Ports:        []configPort{},
		Mounts:       []configMount{},
		Env:          overriddenDeclaredEnv(app, rendered, baseRender),
		ExtraEnv:     extraEnv,
		SecretKeys:   []string{},
		UpdatedAt:    s.now().UTC().Format(time.RFC3339),
	}
	for _, port := range rendered.Ports {
		snapshot.Ports = append(snapshot.Ports, configPort{Name: port.Name, HostPort: port.HostPort, ContainerPort: port.ContainerPort, Protocol: port.Protocol, BindIP: port.BindIP})
	}
	for _, mount := range rendered.Mounts {
		kind := "bind"
		if mount.Type == "volume" {
			kind = "volume"
		}
		snapshot.Mounts = append(snapshot.Mounts, configMount{Role: mount.Name, HostPath: mount.HostPath, Target: mount.Target, Mode: mount.Mode, Type: kind})
	}
	seenSecret := map[string]bool{}
	for _, key := range rendered.SecretKeys {
		spec, declared := app.Env[key]
		if !declared || !spec.Secret || seenSecret[key] {
			continue
		}
		seenSecret[key] = true
		snapshot.SecretKeys = append(snapshot.SecretKeys, key)
	}
	sort.Strings(snapshot.SecretKeys)
	return &configPlan{
		app:      app,
		detail:   detail,
		snapshot: snapshot,
		hostIP:   target.HostIP,
		allowAny: target.AllowAnyBind,
		rendered: rendered,
		secrets:  secrets,
	}, nil
}

// declaredPortRequests builds the allocator requests of app.yaml ports using
// the requested host ports.
func declaredPortRequests(app catalog.App, requested []configPort, hostIP string) []ports.Request {
	hosts := map[string]int{}
	for _, port := range requested {
		if !port.Extra {
			hosts[port.Name] = port.HostPort
		}
	}
	names := make([]string, 0, len(app.Ports))
	for name := range app.Ports {
		names = append(names, name)
	}
	sort.Strings(names)
	requests := make([]ports.Request, 0, len(names))
	for _, name := range names {
		spec := app.Ports[name]
		prefer := spec.Prefer
		if host, ok := hosts[name]; ok && host > 0 {
			prefer = host
		}
		requests = append(requests, ports.Request{Name: name, ContainerPort: spec.Container, Prefer: prefer, Protocol: spec.Protocol, BindIP: hostIP, Fixed: spec.Fixed})
	}
	return requests
}

// instanceAllocator snapshots the host ports while excluding the bindings of
// the instance being updated (database reservations, its own running Docker
// container(s), and the matching host /proc listener sockets held by
// docker-proxy), so changing other fields never causes its own ports to drift.
func (s *Server) instanceAllocator(ctx context.Context, detail instances.Detail, hostIP, platformID string) *ports.Allocator {
	reserved := []ports.Binding{}
	for _, binding := range s.reservedPortBindings(ctx) {
		if binding.Owner == detail.ID {
			continue
		}
		reserved = append(reserved, binding)
	}
	snapshot := ports.Collect(ctx, ports.CollectOptions{
		HostRoot:   s.cfg.HostRoot,
		DockerHost: s.cfg.DockerHost,
		PlatformID: platformID,
		Reserved:   reserved,
	})
	snapshot.Bindings = filterOwnBindings(snapshot.Bindings, detail)
	return ports.NewAllocator(snapshot, ports.AllocatorOptions{DefaultBindIP: hostIP, AllowAnyBind: true})
}

func filterOwnBindings(bindings []ports.Binding, detail instances.Detail) []ports.Binding {
	otherDocker := make([]ports.Binding, 0)
	for _, binding := range bindings {
		if binding.Source == "docker" && !isOwnDockerBinding(binding, detail) {
			otherDocker = append(otherDocker, binding)
		}
	}
	filtered := make([]ports.Binding, 0, len(bindings))
	for _, binding := range bindings {
		if binding.Owner == detail.ID {
			continue
		}
		if binding.Source == "docker" && isOwnDockerBinding(binding, detail) {
			continue
		}
		if binding.Source == "proc" && matchesOwnPort(binding, detail.Ports) && !matchesAnyBinding(binding, otherDocker) {
			continue
		}
		filtered = append(filtered, binding)
	}
	return filtered
}

func isOwnDockerBinding(binding ports.Binding, detail instances.Detail) bool {
	if binding.Owner == detail.ID {
		return true
	}
	if !matchesOwnPort(binding, detail.Ports) {
		return false
	}
	if detail.Name == "" {
		return false
	}
	return binding.Owner == detail.Name || strings.HasPrefix(binding.Owner, detail.Name+"-")
}

func matchesOwnPort(binding ports.Binding, own []model.InstancePort) bool {
	proto := normalizeProtocolName(string(binding.Protocol))
	for _, port := range own {
		if port.HostPort != binding.Port || normalizeProtocolName(port.Protocol) != proto {
			continue
		}
		if sameBindScope(binding.IP, port.BindIP) {
			return true
		}
	}
	return false
}

func matchesAnyBinding(target ports.Binding, list []ports.Binding) bool {
	proto := normalizeProtocolName(string(target.Protocol))
	for _, item := range list {
		if item.Port == target.Port && normalizeProtocolName(string(item.Protocol)) == proto && sameBindScope(target.IP, item.IP) {
			return true
		}
	}
	return false
}

func sameBindScope(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" || a == b {
		return true
	}
	ipA, ipB := net.ParseIP(a), net.ParseIP(b)
	if ipA != nil && ipB != nil {
		if ipA.Equal(ipB) {
			return true
		}
		if ipA.IsUnspecified() && ipB.IsUnspecified() {
			return true
		}
	}
	return false
}

func portDeploymentError(err error) *deploymentError {
	var perr *ports.Error
	if errors.As(err, &perr) {
		code := perr.Code
		if code == ports.CodePortConflict {
			code = CodePortConflict
		}
		return &deploymentError{code: code, message: perr.Message, details: map[string]any{"port": perr.Port, "protocol": perr.Protocol}}
	}
	var derr *deploymentError
	if errors.As(err, &derr) {
		return derr
	}
	return &deploymentError{code: CodeDeploymentInvalid, message: err.Error()}
}

// validatePortRanges returns the first port mapping outside 1-65535.
// isExtraMount reports whether a mount is a user defined bind mount: either
// flagged as extra, or carrying a role app.yaml does not declare (a mount the
// app stopped declaring). A role that app.yaml still declares at the same
// container target stays a declared mount.
func isExtraMount(app catalog.App, mount configMount) bool {
	role, knownRole := app.Mounts[mount.Role]
	if knownRole && strings.TrimRight(role.Target, "/") == strings.TrimRight(mount.Target, "/") {
		return false
	}
	return mount.Extra || !knownRole
}

func declaredMountRole(app catalog.App, mount configMount) string {
	if _, ok := app.Mounts[mount.Role]; ok {
		return mount.Role
	}
	for name, spec := range app.Mounts {
		if strings.TrimRight(spec.Target, "/") == strings.TrimRight(mount.Target, "/") {
			return name
		}
	}
	return mount.Role
}

func validatePortRanges(input []configPort) *configPort {
	for index := range input {
		port := input[index]
		if port.HostPort < 1 || port.HostPort > 65535 || port.ContainerPort < 1 || port.ContainerPort > 65535 {
			return &input[index]
		}
	}
	return nil
}

// overriddenDeclaredEnv lists declared variables whose rendered value is not
// the one derived from app.yaml alone. It is computed by rendering once with
// the same parameters but without env overrides, so plain identity values
// (PUID/PGID/TZ) are not reported as user customisations.
func overriddenDeclaredEnv(app catalog.App, plan *renderer.Plan, base *renderer.Plan) map[string]string {
	out := map[string]string{}
	for key, value := range plan.Env {
		spec, declared := app.Env[key]
		if !declared || spec.Secret {
			continue
		}
		if base != nil {
			if original, ok := base.Env[key]; ok && original == value {
				continue
			}
		}
		out[key] = value
	}
	return out
}

// orderConfigPorts lists declared ports of app.yaml first (with their
// requested host port) and appends the extra mappings.
func orderConfigPorts(app catalog.App, requested []configPort) []configPort {
	extra := make([]configPort, 0, len(requested))
	byName := map[string]configPort{}
	for _, port := range requested {
		if port.Extra {
			extra = append(extra, port)
			continue
		}
		byName[port.Name] = port
	}
	names := make([]string, 0, len(app.Ports))
	for name := range app.Ports {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]configPort, 0, len(names)+len(extra))
	for _, name := range names {
		spec := app.Ports[name]
		protocol := normalizeProtocolName(spec.Protocol)
		entry, ok := byName[name]
		if !ok {
			entry = configPort{Name: name, HostPort: spec.Prefer, ContainerPort: spec.Container, Protocol: protocol}
		}
		entry.ContainerPort = spec.Container
		entry.Protocol = protocol
		out = append(out, entry)
		delete(byName, name)
	}
	for _, name := range sortedPortNames(byName) {
		// Port names that are not declared any more are treated as extras so
		// they are still rendered (and can be removed by the user).
		entry := byName[name]
		entry.Extra = true
		out = append(out, entry)
	}
	return append(out, extra...)
}

func sortedPortNames(input map[string]configPort) []string {
	names := make([]string, 0, len(input))
	for name := range input {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func portRequests(input []configPort) []configPort {
	out := make([]configPort, 0, len(input))
	out = append(out, input...)
	return out
}

func mountInputs(input []configMount) []configMount {
	out := make([]configMount, 0, len(input))
	for _, mount := range input {
		out = append(out, mount)
	}
	return out
}

func declaredEnvInputs(app catalog.App, current *instanceConfigResponse, sent map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range current.Env {
		if spec, ok := app.Env[key]; ok && !spec.Secret {
			out[key] = value
		}
	}
	for key, value := range sent {
		spec, ok := app.Env[key]
		if !ok || spec.Secret {
			continue
		}
		out[key] = value
	}
	return out
}

func extraEnvInputs(app catalog.App, current *instanceConfigResponse, sent map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range current.ExtraEnv {
		if _, declared := app.Env[key]; !declared {
			out[key] = value
		}
	}
	for key, value := range sent {
		if _, declared := app.Env[key]; declared {
			continue
		}
		if strings.TrimSpace(value) == "" {
			continue
		}
		out[key] = value
	}
	return out
}

// instanceTemplate resolves the compose template used to re-render an
// instance: the pinned (or, for legacy instances, catalog) template for
// built-in apps and the original definition (or the rendered compose.yaml)
// for custom apps.
func instanceTemplate(appDir, composeName, composeDir string, custom bool) ([]byte, bool) {
	if composeName == "" {
		composeName = "compose.yaml.tmpl"
	}
	if !custom && appDir != "" {
		if data, err := os.ReadFile(filepath.Join(appDir, composeName)); err == nil {
			return data, true
		}
	}
	if data, err := os.ReadFile(filepath.Join(composeDir, "compose.yaml")); err == nil {
		return data, true
	}
	return nil, false
}

// generateSecretsFor produces a single secret value for app key.
func generateSecretsFor(app catalog.App, key string) (string, error) {
	spec, ok := app.Env[key]
	if !ok || !spec.Secret {
		return "", fmt.Errorf("环境变量 %s 不是密钥", key)
	}
	switch spec.Generator {
	case "", "password":
		return randomString("abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789", 20)
	case "hex":
		return randomHex(24)
	case "uuid":
		return randomUUID()
	case "username":
		return randomString("abcdefghijklmnopqrstuvwxyz0123456789", 10)
	default:
		return "", fmt.Errorf("不支持的密钥生成器 %q", spec.Generator)
	}
}

// runInstanceConfigTask re-applies an updated runtime configuration: the
// previous compose.yaml and config.json are backed up, the new document is
// written, compose up -d --remove-orphans runs, and the instance tables are
// updated only after the health check passes. On failure the backups are
// restored so a later start/restart keeps using the last good configuration.
func (s *Server) runInstanceConfigTask(ctx context.Context, task model.Task, run *tasks.Run) (retErr error) {
	var payload instanceConfigPayload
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
	plan, derr := s.planInstanceConfig(ctx, *detail, instanceConfigRequest{
		HostIP:       &payload.HostIP,
		AllowAnyBind: &payload.AllowAnyBind,
		Ports:        &payload.Ports,
		Mounts:       &payload.Mounts,
		Env:          payload.Env,
		Secrets:      payload.Secrets,
	}, planOptions{})
	if derr != nil {
		return tasks.Fail(derr.code, derr.message)
	}
	dir := detail.ComposeDir
	project := compose.Project{Name: detail.ID, Dir: dir}
	composePath := filepath.Join(dir, "compose.yaml")
	envPath := filepath.Join(dir, ".env")
	var saved *projectSnapshot
	written, applied := false, false
	defer func() {
		if retErr == nil || saved == nil || !written {
			return
		}
		if !applied {
			// The running containers still use the old configuration: only
			// the rewritten files need to go back.
			if err := saved.restore(); err != nil {
				run.Log("error", "恢复配置文件失败："+err.Error())
			} else {
				run.Log("warn", "已恢复更新前的 compose.yaml 与 .env")
			}
			return
		}
		summary := s.rollback(run, rollbackPlan{
			detail:  *detail,
			project: project,
			files:   saved,
			restart: detail.Status != model.InstanceStatusStopped,
			action:  "instance.config",
		})
		retErr = withRollback(retErr, summary)
	}()
	fs, err := s.newHostFS(ctx, s.hostCapabilities(ctx).Docker.RootDir)
	if err != nil {
		return tasks.Fail(CodeHostUnavailable, "无法访问宿主文件系统："+err.Error())
	}
	owner := deploymentOwner(plan.snapshot.PUID, plan.snapshot.PGID)

	if err := run.Step(ctx, stepValidate, func(stepCtx context.Context) error {
		if err := s.ensureMountDirs(fs, &plan.app, plan.rendered, owner); err != nil {
			return err
		}
		if err := s.preflightMounts(fs, &plan.app, plan.rendered); err != nil {
			return err
		}
		run.Log("info", "运行配置校验通过：端口、挂载与环境变量合法")
		return nil
	}); err != nil {
		return tasks.Fail("E_CONFIG_VALIDATE", err.Error())
	}
	if err := run.Step(ctx, stepBackup, func(stepCtx context.Context) error {
		snapshot, err := captureProject(dir)
		if err != nil {
			return fmt.Errorf("备份当前配置失败: %w", err)
		}
		saved = snapshot
		run.Log("info", "已备份 compose.yaml、.env、config.json、metadata.json 与固定模板")
		return nil
	}); err != nil {
		return tasks.Fail("E_CONFIG_BACKUP", err.Error())
	}
	if err := run.Step(ctx, stepPrepare, func(stepCtx context.Context) error {
		written = true
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(composePath, []byte(plan.rendered.Compose), 0o640); err != nil {
			return fmt.Errorf("写入 compose.yaml 失败: %w", err)
		}
		keys := make([]string, 0, len(plan.rendered.Env))
		for key := range plan.rendered.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		lines := make([]string, 0, len(keys))
		for _, key := range keys {
			lines = append(lines, key+"="+plan.rendered.Env[key])
		}
		if err := os.WriteFile(envPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			return fmt.Errorf("写入 .env 失败: %w", err)
		}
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
		applied = true
		run.Log("info", "重新应用 Compose 项目 "+detail.ID)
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
		secretUpdates := map[string]string{}
		for key, value := range plan.secrets {
			if value != "" {
				secretUpdates[key] = value
			}
		}
		desired := desiredStateFromPlan(detail.ID, detail.AppID, plan.app, plan.rendered)
		if err := s.instances.UpdateRuntimeConfig(stepCtx, detail.ID, instances.UpdateParams{
			Ports:       instancePorts(detail.ID, plan.rendered),
			Mounts:      instanceMounts(detail.ID, &plan.app, plan.rendered),
			Secrets:     secretUpdates,
			DesiredJSON: desired,
		}); err != nil {
			return err
		}
		if err := writeConfigSnapshot(dir, plan.snapshot); err != nil {
			return err
		}
		metaPath := filepath.Join(dir, "metadata.json")
		var meta map[string]any
		if data, err := os.ReadFile(metaPath); err == nil {
			if err := json.Unmarshal(data, &meta); err != nil {
				meta = map[string]any{}
			}
		}
		if meta == nil {
			meta = map[string]any{}
		}
		meta["ports"] = plan.rendered.Ports
		meta["mounts"] = plan.rendered.Mounts
		meta["updatedAt"] = s.now().UTC().Format(time.RFC3339)
		if body, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = os.WriteFile(metaPath, body, 0o640)
		}
		if detail.Status == model.InstanceStatusStopped {
			if err := s.instances.UpdateStatus(stepCtx, detail.ID, model.InstanceStatusRunning); err != nil {
				return err
			}
		}
		run.Log("info", "运行配置已更新：端口、挂载与环境变量已生效")
		s.recordAudit(context.Background(), model.AuditEvent{Action: "instance.config", Target: detail.ID, Result: "success", Detail: plan.app.ID})
		return nil
	}); err != nil {
		return tasks.Fail("E_INSTANCE_WRITE", err.Error())
	}
	return nil
}

// desiredStateFromPlan builds the desired_json of an updated instance.
func desiredStateFromPlan(instanceID, appID string, app catalog.App, plan *renderer.Plan) string {
	state := map[string]any{
		"appId":           appID,
		"appVersion":      plan.AppVersion,
		"templateVersion": app.Version,
		"instanceId":      instanceID,
		"instanceName":    plan.InstanceName,
		"composeSha256":   renderer.ComposeHash(plan.Compose),
		"images":          planImages(plan),
		"ports":           plan.Ports,
		"mounts":          plan.Mounts,
		"risks":           app.Risks,
		"updatedInstance": true,
	}
	body, _ := json.Marshal(state)
	return string(body)
}
