// Package renderer turns a catalog application and user supplied deployment
// parameters into a compose YAML file. It only supports the variable whitelist
// from the v1 solution design, never executes a shell, and rejects templates or
// user input that would inject arbitrary environment variables, mounts or
// privileged settings.
package renderer

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/model"
)

var (
	instanceIDPattern       = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}$")
	containerNamePattern    = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
	timezonePattern         = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_+\\-]*(/[A-Za-z0-9_+\\-]+)*$")
	envValuePattern         = regexp.MustCompile("^[^\\x00\\r\\n]*$")
	secretPattern           = regexp.MustCompile("^[A-Za-z0-9._~!@#%^&*+=:?/-]{8,256}$")
	templateVariablePattern = regexp.MustCompile("\\$\\{([^}]*)\\}")
	secretReferencePattern  = regexp.MustCompile("\\$\\{SECRET:([A-Za-z_][A-Za-z0-9_]*)\\}")
	envReferencePattern     = regexp.MustCompile("\\$\\{ENV:([^}]*)\\}")
)

// PortOverride overrides one app port during rendering.
type PortOverride struct {
	HostPort int
	BindIP   string
}

// Params are the user supplied deployment parameters.
type Params struct {
	InstanceID   string
	InstanceName string
	DataRoot     string
	StorageRoot  string
	PUID         int
	PGID         int
	TZ           string
	HostIP       string
	AllowAnyBind bool
	Ports        map[string]PortOverride
	Mounts       map[string]string
	Secrets      map[string]string

	// Env overrides the values of non-secret variables declared in app.yaml.
	// Unknown keys are appended to the main service environment instead (so
	// a client may send one flat map); keys declared as secret are treated
	// like Secrets. Values are validated against the declared type and may
	// not contain NUL/CR/LF.
	Env map[string]string
	// ExtraEnv appends custom environment variables to the main service.
	// Names must match ^[A-Za-z_][A-Za-z0-9_]*$; declared names are rejected.
	ExtraEnv map[string]string
	// ExtraPorts appends port mappings (tcp/udp) bound to HostIP.
	ExtraPorts []ExtraPort
	// ExtraMounts appends bind mounts to the main service.
	ExtraMounts []ExtraMount

	// EnvRefs lists the declared variables a template references through the
	// ${ENV:<key>} placeholder. It lets templates opt into the rendered value
	// (default or user override) instead of a hard-coded literal.
	EnvRefs map[string]string
}

// IsSecret reports whether an environment variable of the plan carries a
// secret value.
func (p *Plan) IsSecret(key string) bool {
	if p == nil {
		return false
	}
	for _, name := range p.SecretKeys {
		if name == key {
			return true
		}
	}
	return false
}

// Plan is the fully resolved deployment plan.
type Plan struct {
	AppID        string               "json:\"appId\""
	AppVersion   string               "json:\"appVersion\""
	InstanceID   string               "json:\"instanceId\""
	InstanceName string               "json:\"instanceName\""
	Compose      string               "json:\"compose\""
	Env          map[string]string    "json:\"env\""
	Risks        []catalog.Risk       "json:\"risks\""
	Ports        []model.PortMapping  "json:\"ports\""
	Mounts       []model.MountMapping "json:\"mounts\""
	// SecretKeys lists the names of environment variables whose values are
	// secrets (declared secret: true or appended through ExtraEnv). Values are
	// never part of the plan.
	SecretKeys []string "json:\"secretKeys,omitempty\""
	Warnings   []string "json:\"warnings,omitempty\""
}

// RenderDir reads app.Compose from dir and renders it.
func RenderDir(app *catalog.App, dir string, params Params) (*Plan, error) {
	if app == nil {
		return nil, errors.New("renderer: 应用不能为空")
	}
	reference := strings.TrimSpace(app.Compose)
	if reference == "" {
		return nil, errors.New("renderer: 应用未声明 compose 模板")
	}
	if filepath.IsAbs(reference) {
		return nil, fmt.Errorf("renderer: compose 模板必须是应用目录内的相对路径: %q", reference)
	}
	cleaned := filepath.Clean(reference)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("renderer: compose 模板不能跳出应用目录: %q", reference)
	}
	template, err := os.ReadFile(filepath.Join(dir, cleaned))
	if err != nil {
		return nil, fmt.Errorf("renderer: 读取 compose 模板失败: %w", err)
	}
	return Render(app, template, params)
}

// Render renders a compose template with the strict variable whitelist.
func Render(app *catalog.App, template []byte, params Params) (*Plan, error) {
	if app == nil {
		return nil, errors.New("renderer: 应用不能为空")
	}
	if len(bytes.TrimSpace(template)) == 0 {
		return nil, errors.New("renderer: compose 模板为空")
	}
	normalized, err := normalizeParams(app, params)
	if err != nil {
		return nil, err
	}
	mounts, mountValues, err := resolveMounts(app, normalized)
	if err != nil {
		return nil, err
	}
	ports, portValues, err := resolvePorts(app, normalized)
	if err != nil {
		return nil, err
	}
	env, err := resolveEnv(app, normalized, portValues)
	if err != nil {
		return nil, err
	}
	envRefs, err := resolveEnvRefs(app, normalized, template)
	if err != nil {
		return nil, err
	}
	normalized.EnvRefs = envRefs
	variables := buildVariables(app, normalized, portValues, mountValues)
	rendered, err := substitute(template, variables)
	if err != nil {
		return nil, err
	}

	var document composeDocument
	if err := decodeCompose(rendered, &document); err != nil {
		return nil, err
	}
	if err := validateComposeDocument(document, app, normalized, ports, mounts, env); err != nil {
		return nil, err
	}
	if err := validateSecretKeys(app, normalized, template, len(document.Services)); err != nil {
		return nil, err
	}
	secretKeys := declaredSecretOrder(app)
	rendered, ports, mounts, env, secretKeys, err = applyExtras(rendered, document, app, normalized, ports, mounts, env, secretKeys)
	if err != nil {
		return nil, err
	}
	return &Plan{
		AppID:        app.ID,
		AppVersion:   app.Version,
		InstanceID:   normalized.InstanceID,
		InstanceName: normalized.InstanceName,
		Compose:      string(rendered),
		Env:          env,
		Risks:        append([]catalog.Risk(nil), app.Risks...),
		Ports:        ports,
		Mounts:       mounts,
		SecretKeys:   secretKeys,
		Warnings:     []string{},
	}, nil
}

func normalizeParams(app *catalog.App, params Params) (Params, error) {
	params.InstanceID = strings.TrimSpace(params.InstanceID)
	if !instanceIDPattern.MatchString(params.InstanceID) {
		return Params{}, fmt.Errorf("renderer: 实例 ID %q 不合法，应为小写字母、数字、横线或下划线", params.InstanceID)
	}
	params.InstanceName = strings.TrimSpace(params.InstanceName)
	if params.InstanceName == "" {
		params.InstanceName = app.ID
	}
	if !containerNamePattern.MatchString(params.InstanceName) {
		return Params{}, fmt.Errorf("renderer: 实例名称 %q 不合法，只能包含字母、数字、点、横线或下划线", params.InstanceName)
	}
	if params.DataRoot != "" {
		if _, err := hostfs.ValidateHostPath(params.DataRoot); err != nil {
			return Params{}, fmt.Errorf("renderer: 数据根目录无效: %w", err)
		}
	}
	if params.StorageRoot != "" {
		if _, err := hostfs.ValidateHostPath(params.StorageRoot); err != nil {
			return Params{}, fmt.Errorf("renderer: 存储根目录无效: %w", err)
		}
	}
	if _, usesPUID := app.Env["PUID"]; usesPUID && params.PUID <= 0 {
		return Params{}, errors.New("renderer: 必须配置有效的 PUID")
	}
	if _, usesPGID := app.Env["PGID"]; usesPGID && params.PGID <= 0 {
		return Params{}, errors.New("renderer: 必须配置有效的 PGID")
	}
	if params.PUID < 0 || params.PUID > 2147483647 {
		return Params{}, fmt.Errorf("renderer: PUID %d 不合法", params.PUID)
	}
	if params.PGID < 0 || params.PGID > 2147483647 {
		return Params{}, fmt.Errorf("renderer: PGID %d 不合法", params.PGID)
	}
	if strings.TrimSpace(params.TZ) == "" {
		params.TZ = "Asia/Shanghai"
	}
	params.TZ = strings.TrimSpace(params.TZ)
	if !timezonePattern.MatchString(params.TZ) || len(params.TZ) > 64 {
		return Params{}, fmt.Errorf("renderer: 时区 %q 不合法", params.TZ)
	}
	params.HostIP = strings.TrimSpace(params.HostIP)
	if params.HostIP == "" {
		return Params{}, errors.New("renderer: 必须指定端口绑定 IP")
	}
	if strings.Contains(params.HostIP, ":") {
		return Params{}, errors.New("renderer: 当前 compose 模板暂不支持 IPv6 绑定地址")
	}
	ip := net.ParseIP(params.HostIP)
	if ip == nil {
		return Params{}, fmt.Errorf("renderer: 端口绑定 IP %q 不合法", params.HostIP)
	}
	if ip.IsUnspecified() && !params.AllowAnyBind {
		return Params{}, errors.New("renderer: 绑定 0.0.0.0 会暴露到所有网卡，需要显式确认")
	}
	params.Ports = copyStringMap(params.Ports)
	params.Mounts = copyStringMap(params.Mounts)
	params.Secrets = copyStringMap(params.Secrets)
	if err := normalizeEnvParams(app, &params); err != nil {
		return Params{}, err
	}
	return params, nil
}

// normalizeEnvParams folds the flat Env map into declared overrides, secrets
// and extra variables, then validates every category.
func normalizeEnvParams(app *catalog.App, params *Params) error {
	env := copyStringMap(params.Env)
	secrets := copyStringMap(params.Secrets)
	extra := copyStringMap(params.ExtraEnv)
	overrides := map[string]string{}
	for key, value := range env {
		spec, ok := app.Env[key]
		if !ok {
			extra[key] = value
			continue
		}
		if spec.Secret {
			if strings.TrimSpace(value) != "" {
				if _, exists := secrets[key]; !exists {
					secrets[key] = value
				}
			}
			continue
		}
		overrides[key] = value
	}
	validatedOverrides, err := ValidateEnvOverrides(overrides, app)
	if err != nil {
		return err
	}
	validatedExtra, err := ValidateExtraEnv(extra, app)
	if err != nil {
		return err
	}
	for key := range secrets {
		spec, ok := app.Env[key]
		if !ok || !spec.Secret {
			return fmt.Errorf("renderer: 密钥 %q 未在 app.yaml 中声明为 secret", key)
		}
	}
	declared, _, err := resolveMountsStatic(*params, app)
	if err != nil {
		return err
	}
	validatedMounts, err := ValidateExtraMounts(params.ExtraMounts, *params, declared)
	if err != nil {
		return err
	}
	params.EnvRefs = copyStringMap(params.EnvRefs)
	params.Env = validatedOverrides
	params.ExtraEnv = validatedExtra
	params.Secrets = secrets
	params.ExtraMounts = validatedMounts

	// Extra ports are checked against the declared ports of app.yaml.
	declaredPorts := make([]model.PortMapping, 0, len(app.Ports))
	for _, name := range sortedKeys(app.Ports) {
		declaredPorts = append(declaredPorts, model.PortMapping{
			Name:          name,
			HostPort:      app.Ports[name].Prefer,
			ContainerPort: app.Ports[name].Container,
			Protocol:      normalizeProtocol(app.Ports[name].Protocol),
			BindIP:        params.HostIP,
		})
	}
	validatedPorts, err := ValidateExtraPorts(params.ExtraPorts, declaredPorts, params.HostIP)
	if err != nil {
		return err
	}
	params.ExtraPorts = validatedPorts
	return nil
}

// resolveMountsStatic lists the mounts of app.yaml without resolving host
// paths (used to detect container target collisions before validation).
func resolveMountsStatic(params Params, app *catalog.App) ([]model.MountMapping, map[string]bool, error) {
	mounts := make([]model.MountMapping, 0, len(app.Mounts))
	required := map[string]bool{}
	for _, name := range sortedKeys(app.Mounts) {
		mount := app.Mounts[name]
		mode := mount.Mode
		if mode == "" {
			mode = "rw"
		}
		mounts = append(mounts, model.MountMapping{Name: name, Type: mount.Type, Target: mount.Target, Mode: mode})
		if mount.Required {
			required[name] = true
		}
	}
	return mounts, required, nil
}

// declaredSecretOrder lists the declared secret variables in a stable order.
func declaredSecretOrder(app *catalog.App) []string {
	names := make([]string, 0, 2)
	for _, name := range sortedKeys(app.Env) {
		if app.Env[name].Secret {
			names = append(names, name)
		}
	}
	return names
}

// dockerSocketPath is the default Docker daemon socket on Linux hosts.
const dockerSocketPath = "/var/run/docker.sock"

// isDockerSocketPath reports whether a mount default points at the Docker
// daemon socket (optionally under the /host mount root).
func isDockerSocketPath(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == strings.TrimPrefix(dockerSocketPath, "/") {
		value = dockerSocketPath
	}
	return filepath.Clean(value) == dockerSocketPath
}

func copyStringMap[V any](input map[string]V) map[string]V {
	if input == nil {
		return map[string]V{}
	}
	output := make(map[string]V, len(input))
	for key, value := range input {
		output[key] = value
	}
	return output
}

func resolveMounts(app *catalog.App, params Params) ([]model.MountMapping, map[string]string, error) {
	mounts := make([]model.MountMapping, 0, len(app.Mounts))
	values := map[string]string{}
	for _, name := range sortedKeys(app.Mounts) {
		mount := app.Mounts[name]
		mode := mount.Mode
		if mode == "" {
			mode = "rw"
		}
		override, hasOverride := params.Mounts[name]
		if hasOverride && mount.Type != "bind" {
			return nil, nil, fmt.Errorf("renderer: 挂载 %s 是命名卷，不能覆盖宿主路径", name)
		}
		switch mount.Type {
		case "volume":
			values[name] = volumeName(params.InstanceID, name)
			mounts = append(mounts, model.MountMapping{
				Name:   name,
				Type:   "volume",
				Target: mount.Target,
				Mode:   mode,
			})
		case "bind":
			raw := strings.TrimSpace(mount.Default)
			if hasOverride {
				raw = strings.TrimSpace(override)
			}
			if raw == "" {
				if mount.Required {
					return nil, nil, fmt.Errorf("renderer: 必填挂载 %s 没有提供宿主路径", name)
				}
				continue
			}
			if isDockerSocketPath(raw) {
				// The Docker socket is the one host path that lives in a
				// denied system directory: it is an elevated capability, so
				// the renderer accepts it as-is and validateRisks requires the
				// docker_socket risk declaration before the container starts.
				values[name] = raw
				mounts = append(mounts, model.MountMapping{
					Name:     name,
					Type:     "bind",
					HostPath: raw,
					Target:   mount.Target,
					Mode:     mode,
				})
				continue
			}
			expanded, err := hostfs.ExpandPath(raw, hostfs.PathVars{
				AppData:     hostfs.AppDataPath(params.DataRoot),
				DataRoot:    params.DataRoot,
				StorageRoot: params.StorageRoot,
			})
			if err != nil {
				return nil, nil, fmt.Errorf("renderer: 挂载 %s 的宿主路径无效: %w", name, err)
			}
			values[name] = expanded
			mounts = append(mounts, model.MountMapping{
				Name:     name,
				Type:     "bind",
				HostPath: expanded,
				Target:   mount.Target,
				Mode:     mode,
			})
		default:
			return nil, nil, fmt.Errorf("renderer: 挂载 %s 的类型 %q 不受支持", name, mount.Type)
		}
	}
	for name := range params.Mounts {
		if _, ok := app.Mounts[name]; !ok {
			return nil, nil, fmt.Errorf("renderer: 挂载覆盖 %q 未在 app.yaml 中声明", name)
		}
	}
	return mounts, values, nil
}

func resolvePorts(app *catalog.App, params Params) ([]model.PortMapping, map[string]string, error) {
	ports := make([]model.PortMapping, 0, len(app.Ports))
	values := map[string]string{}
	for _, name := range sortedKeys(app.Ports) {
		port := app.Ports[name]
		hostPort := port.Prefer
		if override, ok := params.Ports[name]; ok {
			if override.HostPort > 0 {
				hostPort = override.HostPort
			}
			if strings.TrimSpace(override.BindIP) != "" && strings.TrimSpace(override.BindIP) != params.HostIP {
				return nil, nil, fmt.Errorf("renderer: 端口 %s 的绑定 IP %q 与全局绑定 IP %q 不一致，当前模板不支持逐端口绑定", name, override.BindIP, params.HostIP)
			}
		}
		if hostPort < 1 || hostPort > 65535 {
			return nil, nil, fmt.Errorf("renderer: 端口 %s 未分配合法宿主端口", name)
		}
		protocol := normalizeProtocol(port.Protocol)
		mapping := model.PortMapping{
			Name:          name,
			HostPort:      hostPort,
			ContainerPort: port.Container,
			Protocol:      protocol,
			BindIP:        params.HostIP,
			URL:           buildURL(app, name, port, hostPort, params.HostIP),
		}
		ports = append(ports, mapping)
		values[name] = strconv.Itoa(hostPort)
	}
	for name := range params.Ports {
		if _, ok := app.Ports[name]; !ok {
			return nil, nil, fmt.Errorf("renderer: 端口覆盖 %q 未在 app.yaml 中声明", name)
		}
	}
	return ports, values, nil
}

func resolveEnv(app *catalog.App, params Params, portValues map[string]string) (map[string]string, error) {
	env := make(map[string]string, len(app.Env))
	for name := range params.EnvRefs {
		if _, ok := app.Env[name]; !ok {
			return nil, fmt.Errorf("renderer: 环境变量 %s 未在 app.yaml 中声明", name)
		}
	}
	for name := range params.Secrets {
		spec, ok := app.Env[name]
		if !ok || !spec.Secret {
			return nil, fmt.Errorf("renderer: 密钥 %q 未在 app.yaml 中声明为 secret", name)
		}
	}
	for _, name := range sortedKeys(app.Env) {
		spec := app.Env[name]
		var value string
		if spec.Secret {
			secret, ok := params.Secrets[name]
			if !ok || secret == "" {
				return nil, fmt.Errorf("renderer: 应用需要密钥 %s", name)
			}
			if !secretPattern.MatchString(secret) {
				return nil, fmt.Errorf("renderer: 密钥 %s 包含不安全字符或长度不合规", name)
			}
			value = secret
		} else {
			if _, ok := params.Secrets[name]; ok {
				return nil, fmt.Errorf("renderer: 环境变量 %s 不是 secret，不能通过密钥注入", name)
			}
			switch name {
			case "PUID":
				if params.PUID > 0 {
					value = strconv.Itoa(params.PUID)
				}
			case "PGID":
				if params.PGID > 0 {
					value = strconv.Itoa(params.PGID)
				}
			case "TZ":
				if params.TZ != "" {
					value = params.TZ
				}
			}
			if override, ok := params.Env[name]; ok {
				value = override
			}
			if _, overridden := params.Env[name]; !overridden && value == "" {
				raw, err := stringifyValue(spec.Default)
				if err != nil {
					return nil, fmt.Errorf("renderer: 环境变量 %s 的默认值无效: %w", name, err)
				}
				if raw == "" {
					if spec.Required {
						return nil, fmt.Errorf("renderer: 环境变量 %s 为必填项", name)
					}
					// Optional variables without a default are still resolved
					// (to an empty value): templates reference every declared
					// non-secret variable, and the composer accepts KEY="".
					env[name] = ""
					continue
				}
				value, err = expandEnvValue(raw, params, portValues)
				if err != nil {
					return nil, fmt.Errorf("renderer: 环境变量 %s: %w", name, err)
				}
			}
		}
		if err := validateEnvValue(name, value, spec.Type); err != nil {
			return nil, err
		}
		env[name] = value
	}
	return env, nil
}

// resolveEnvRefs validates the ${ENV:<key>} placeholders of a template. Only
// declared, non-secret variables may be referenced; their rendered value is
// written into the main service environment by applyExtras.
func resolveEnvRefs(app *catalog.App, params Params, template []byte) (map[string]string, error) {
	refs := map[string]string{}
	for _, match := range envReferencePattern.FindAllStringSubmatch(string(template), -1) {
		name := strings.TrimSpace(match[0][len("${ENV:"):])
		name = strings.TrimSuffix(name, "}")
		spec, ok := app.Env[name]
		if !ok {
			return nil, fmt.Errorf("renderer: 模板变量 ${ENV:%s} 未在 app.yaml 中声明", name)
		}
		if spec.Secret {
			return nil, fmt.Errorf("renderer: 模板变量 ${ENV:%s} 不能引用密钥，请使用 ${SECRET:%s}", name, name)
		}
		if value, ok := params.Env[name]; ok {
			refs[name] = value
			continue
		}
		refs[name] = ""
	}
	return refs, nil
}

func expandEnvValue(raw string, params Params, portValues map[string]string) (string, error) {
	value := raw
	host := params.HostIP
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	replacements := []struct {
		token string
		value string
	}{
		{"${HOST_UID}", strconv.Itoa(params.PUID)},
		{"${HOST_GID}", strconv.Itoa(params.PGID)},
		{"${TZ}", params.TZ},
		{"${APPDATA}", hostfs.AppDataPath(params.DataRoot)},
		{"${DATA_ROOT}", params.DataRoot},
		{"${STORAGE}", params.StorageRoot},
		{"${HOST_IP}", host},
		{"${LAN_IP}", host},
	}
	for name, port := range portValues {
		replacements = append(replacements, struct {
			token string
			value string
		}{"${PORT:" + name + "}", port})
	}
	for _, replacement := range replacements {
		if !strings.Contains(value, replacement.token) {
			continue
		}
		if replacement.value == "" {
			return "", fmt.Errorf("无法展开 %s：变量未配置", replacement.token)
		}
		value = strings.ReplaceAll(value, replacement.token, replacement.value)
	}
	if strings.Contains(value, "${") {
		return "", errors.New("环境变量默认值包含未知变量")
	}
	return value, nil
}

func validateEnvValue(name, value, envType string) error {
	if !envValuePattern.MatchString(value) {
		return fmt.Errorf("renderer: 环境变量 %s 包含换行或控制字符", name)
	}
	switch envType {
	case "int":
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("renderer: 环境变量 %s 必须是整数", name)
		}
	case "bool":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("renderer: 环境变量 %s 必须是布尔值", name)
		}
	}
	return nil
}

func stringifyValue(value any) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		return typed, nil
	case int:
		return strconv.Itoa(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case uint64:
		return strconv.FormatUint(typed, 10), nil
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(typed), nil
	default:
		return fmt.Sprint(typed), nil
	}
}

func buildVariables(app *catalog.App, params Params, portValues, mountValues map[string]string) map[string]string {
	variables := map[string]string{
		"INSTANCE_ID":   params.InstanceID,
		"INSTANCE_NAME": params.InstanceName,
		"APP_ID":        app.ID,
		"APP_VERSION":   app.Version,
		"APPDATA":       hostfs.AppDataPath(params.DataRoot),
		"DATA_ROOT":     params.DataRoot,
		"STORAGE":       params.StorageRoot,
		"HOST_UID":      strconv.Itoa(params.PUID),
		"HOST_GID":      strconv.Itoa(params.PGID),
		"TZ":            params.TZ,
		"HOST_IP":       params.HostIP,
		"LAN_IP":        params.HostIP,
	}
	for name, value := range portValues {
		variables["PORT:"+name] = value
	}
	for name, value := range mountValues {
		variables["MOUNT:"+name] = value
	}
	for name, value := range params.Secrets {
		variables["SECRET:"+name] = value
	}
	return variables
}

func substitute(template []byte, variables map[string]string) ([]byte, error) {
	text := string(template)
	matches := templateVariablePattern.FindAllStringSubmatchIndex(text, -1)
	if strings.Count(text, "${") != len(matches) {
		return nil, errors.New("renderer: 模板包含未闭合的变量占位符")
	}
	for _, match := range matches {
		name := strings.TrimSpace(text[match[0]+2 : match[1]-1])
		if name == "" {
			return nil, errors.New("renderer: 模板包含空变量名")
		}
		if _, ok := variables[name]; !ok {
			// ${ENV:<key>} carries a declared variable value. The line is
			// rewritten by applyExtras into the main service environment
			// after rendering, so an empty expansion is replaced below.
			if envKey, ok := strings.CutPrefix(name, "ENV:"); ok && envKey != "" {
				continue
			}
			return nil, fmt.Errorf("renderer: 模板变量 ${%s} 不在白名单内", name)
		}
	}
	rendered := templateVariablePattern.ReplaceAllStringFunc(text, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-1])
		value, ok := variables[name]
		if !ok {
			// Keep the line a valueless environment entry (KEY=) so the
			// document still parses; applyExtras rewrites ENV:<key> lines with
			// the rendered value after substitution.
			return ""
		}
		return yamlEscape(value)
	})
	return []byte(rendered), nil
}

func yamlEscape(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	value = strings.ReplaceAll(value, "\"", "\\\"")
	value = strings.ReplaceAll(value, "\r", "\\r")
	value = strings.ReplaceAll(value, "\n", "\\n")
	value = strings.ReplaceAll(value, "\t", "\\t")
	return value
}

func buildURL(app *catalog.App, portName string, port catalog.Port, hostPort int, hostIP string) string {
	protocol := normalizeProtocol(port.Protocol)
	scheme := ""
	switch protocol {
	case "tcp":
		if strings.EqualFold(port.Protocol, "https") {
			scheme = "https"
		} else if strings.EqualFold(port.Protocol, "http") {
			scheme = "http"
		}
	}
	if scheme == "" {
		return ""
	}
	host := hostIP
	if ip := net.ParseIP(host); ip != nil && (ip.IsUnspecified() || ip.Equal(net.IPv4zero)) {
		host = "127.0.0.1"
	}
	path := "/"
	if strings.EqualFold(app.Health.Type, "http") && app.Health.Port == portName && strings.TrimSpace(app.Health.Path) != "" {
		path = strings.TrimSpace(app.Health.Path)
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
	}
	return fmt.Sprintf("%s://%s:%d%s", scheme, host, hostPort, path)
}

func volumeName(instanceID, mountName string) string {
	return "app-panel-" + instanceID + "-" + mountName
}

func normalizeProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "http", "https", "tcp", "tcp6":
		return "tcp"
	case "udp", "udp6":
		return "udp"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func sortedKeys[V any](input map[string]V) []string {
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
