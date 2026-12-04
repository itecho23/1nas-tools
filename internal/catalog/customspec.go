package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Custom application creation modes.
const (
	// ModeForm builds app.yaml + compose template from structured fields.
	ModeForm = "form"
	// ModeCompose parses a user supplied Docker Compose document.
	ModeCompose = "compose"
)

// Default health timeout for generated custom applications.
const defaultCustomHealthTimeout = "120s"

var (
	imagePattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(?::[A-Za-z0-9][A-Za-z0-9._-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)
	nameKeyPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	mountDefaultOK     = regexp.MustCompile(`^(\$\{(APPDATA|DATA_ROOT|STORAGE)\}|/)[^"$\\\x00\n\r\t]*$`)
	allowedRestart     = map[string]bool{"unless-stopped": true, "always": true, "on-failure": true, "no": true}
	composeRisksNeeded = map[string]bool{"host_network": true, "cap_add": true, "docker_socket": true, "devices": true, "privileged": true}
)

// Default risk messages used when a compose document triggers a risk but the
// user did not describe it.
var defaultRiskMessages = map[string]string{
	"host_network":  "使用 host 网络模式，容器端口将直接暴露在宿主机上",
	"cap_add":       "额外申请了 Linux Capabilities",
	"docker_socket": "挂载了 Docker socket，容器可完全控制宿主机 Docker",
	"devices":       "直通了宿主机设备",
	"privileged":    "以特权模式运行容器",
}

// CustomPort is one structured port row of the "form" mode.
type CustomPort struct {
	Name      string `json:"name"`
	Container int    `json:"container"`
	Host      int    `json:"host"`
	Protocol  string `json:"protocol"`
	Bind      string `json:"bind"`
	Show      bool   `json:"show"`
}

// CustomMount is one structured mount row of the "form" mode.
type CustomMount struct {
	Name     string `json:"name"`
	Target   string `json:"target"`
	Default  string `json:"default"`
	Mode     string `json:"mode"`
	Required bool   `json:"required"`
	Type     string `json:"type"`
}

// CustomEnv is one structured environment variable row of the "form" mode.
type CustomEnv struct {
	Key      string `json:"key"`
	Default  string `json:"default"`
	Type     string `json:"type"`
	Secret   bool   `json:"secret"`
	Required bool   `json:"required"`
}

// CustomRisk is one declared risk of a custom application.
type CustomRisk struct {
	ID      string `json:"id"`
	Level   string `json:"level"`
	Message string `json:"message"`
}

// CustomHealth is the optional post-deploy probe of a custom application.
type CustomHealth struct {
	Type    string `json:"type"`
	Port    string `json:"port"`
	Path    string `json:"path"`
	Timeout string `json:"timeout"`
}

// CustomSpec is the JSON request body of the custom application API. Both
// creation modes share the basic identity fields; Mode selects whether the
// package is generated from structured fields or parsed from ComposeText.
type CustomSpec struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Arch        []string `json:"arch"`
	MinMemoryMB int      `json:"minMemoryMb"`
	License     string   `json:"license"`

	Source string `json:"source"`

	Mode        string        `json:"mode"`
	Image       string        `json:"image"`
	Restart     string        `json:"restart"`
	Ports       []CustomPort  `json:"ports"`
	Mounts      []CustomMount `json:"mounts"`
	Envs        []CustomEnv   `json:"envs"`
	Risks       []CustomRisk  `json:"risks"`
	Health      CustomHealth  `json:"health"`
	IconColor   string        `json:"iconColor"`
	IconSVG     string        `json:"iconSvg"`
	ComposeText string        `json:"composeText"`
	// Compose holds the Compose document as a YAML string so a YAML paste is
	// carried verbatim and converted to a panel template server side.
	ComposeYAML string `json:"composeYaml"`
}

// composeDocumentIn is the permissive shape accepted from users. Unknown
// fields are rejected so typos are caught early with a clear message.
type composeDocumentIn struct {
	Version  string                      `yaml:"version"`
	Name     string                      `yaml:"name"`
	Services map[string]composeServiceIn `yaml:"services"`
	Networks map[string]any              `yaml:"networks"`
	Volumes  map[string]any              `yaml:"volumes"`
}

// composeServiceIn mirrors the renderer service schema. Optional fields are
// pointers so the builder can tell "absent" from a zero value.
type composeServiceIn struct {
	Image           string            `yaml:"image"`
	ContainerName   string            `yaml:"container_name"`
	Restart         *string           `yaml:"restart"`
	Environment     yaml.Node         `yaml:"environment"`
	Ports           []string          `yaml:"ports"`
	Volumes         []string          `yaml:"volumes"`
	Healthcheck     *composeHealthIn  `yaml:"healthcheck"`
	Labels          map[string]string `yaml:"labels"`
	NetworkMode     string            `yaml:"network_mode"`
	Networks        map[string]any    `yaml:"networks"`
	Privileged      bool              `yaml:"privileged"`
	Devices         []string          `yaml:"devices"`
	CapAdd          []string          `yaml:"cap_add"`
	SecurityOpt     []string          `yaml:"security_opt"`
	StopGracePeriod string            `yaml:"stop_grace_period"`
	Logging         map[string]any    `yaml:"logging"`
	DependsOn       map[string]any    `yaml:"depends_on"`
	Ulimits         map[string]any    `yaml:"ulimits"`
	User            string            `yaml:"user"`
	WorkingDir      string            `yaml:"working_dir"`
	Tmpfs           any               `yaml:"tmpfs"`
	Command         any               `yaml:"command"`
	Entrypoint      any               `yaml:"entrypoint"`
}

type composeHealthIn struct {
	Test        yaml.Node `yaml:"test"`
	Interval    string    `yaml:"interval"`
	Timeout     string    `yaml:"timeout"`
	Retries     int       `yaml:"retries"`
	StartPeriod string    `yaml:"start_period"`
	Disable     bool      `yaml:"disable"`
}

// ComposeDocumentSchema documents which Compose keys are accepted; the
// renderer enforces the same list when the template is rendered.
var composeDocumentSchema = []string{
	"version", "name", "services", "networks", "volumes",
}

// BuildResult is a validated, deployable custom package.
type BuildResult struct {
	App          *App
	Compose      []byte
	Icon         []byte
	Warnings     []string
	TemplateVars map[string]string
}

// Builder validates the generated template against the real deployment
// pipeline (renderer.Render) before anything is persisted. Render is optional:
// when nil only schema validation runs (the API always wires it).
type Builder struct {
	// Render runs the real deployment renderer for the pre-flight check.
	Render func(app *App, template []byte, params CustomRenderParams) error
	// ExpandPath mirrors the deployment "would this mount resolve?" check.
	ExpandPath func(defaultPath string) bool
}

// CustomRenderParams mirrors renderer.Params for the pre-flight render.
type CustomRenderParams struct {
	InstanceID   string
	InstanceName string
	DataRoot     string
	StorageRoot  string
	PUID         int
	PGID         int
	TZ           string
	HostIP       string
	Ports        map[string]int
	Mounts       map[string]string
	Secrets      map[string]string
	Env          map[string]string
}

// SampleRenderParams builds a representative deployment parameter set used to
// render the template. Every required mount resolves to a sample directory so
// the pre-flight render can not fail for environmental reasons.
func SampleRenderParams(app *App) CustomRenderParams {
	params := CustomRenderParams{
		InstanceID:   "inst_custompreview",
		InstanceName: app.ID,
		DataRoot:     "/volume1/app-panel",
		StorageRoot:  "/volume1",
		PUID:         1000,
		PGID:         1000,
		TZ:           "Asia/Shanghai",
		HostIP:       "127.0.0.1",
		Ports:        map[string]int{},
		Mounts:       map[string]string{},
		Secrets:      map[string]string{},
		Env:          map[string]string{},
	}
	for name, port := range app.Ports {
		hostPort := port.Prefer
		if hostPort == 0 {
			hostPort = port.Container
		}
		params.Ports[name] = hostPort
	}
	for name, mount := range app.Mounts {
		if mount.Type == "bind" && strings.TrimSpace(mount.Default) == "" {
			params.Mounts[name] = "/volume1/" + name
		}
	}
	for name, spec := range app.Env {
		if spec.Secret {
			params.Secrets[name] = "SampleSecret0123456789"
			continue
		}
		// Required variables without a default are supplied like a user would
		// in the wizard.
		raw, _ := stringifyDefault(spec.Default)
		raw = strings.TrimSpace(raw)
		if !spec.Required || (raw != "" && !strings.Contains(raw, "${")) {
			continue
		}
		switch spec.Type {
		case "int":
			params.Env[name] = "1"
		case "bool":
			params.Env[name] = "true"
		default:
			params.Env[name] = "sample"
		}
	}
	return params
}

func stringifyDefault(value any) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		return typed, nil
	case int:
		return strconv.Itoa(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case bool:
		return strconv.FormatBool(typed), nil
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), nil
	default:
		return fmt.Sprint(typed), nil
	}
}

// Build validates spec and produces a deployable custom application package.
func (b *Builder) Build(spec CustomSpec) (*BuildResult, error) {
	mode := strings.ToLower(strings.TrimSpace(spec.Mode))
	if mode == "" {
		if strings.TrimSpace(spec.ComposeText) != "" || strings.TrimSpace(spec.ComposeYAML) != "" {
			mode = ModeCompose
		} else {
			mode = ModeForm
		}
	}
	switch mode {
	case ModeForm:
		return b.buildForm(spec)
	case ModeCompose:
		return b.buildCompose(spec)
	default:
		return nil, fmt.Errorf("%w: mode %q 不受支持（可选 form / compose）", ErrInvalidApp, spec.Mode)
	}
}

// ---------------------------------------------------------------------------
// identity / shared validation
// ---------------------------------------------------------------------------

type issueList struct {
	items []string
}

func (l *issueList) add(format string, args ...any) {
	l.items = append(l.items, fmt.Sprintf(format, args...))
}

func (l *issueList) err(prefix string) error {
	if len(l.items) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s%s", ErrInvalidApp, prefix, strings.Join(l.items, "；"))
}

func normalizeTags(tags []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		value := strings.TrimSpace(tag)
		if value == "" || seen[strings.ToLower(value)] {
			continue
		}
		seen[strings.ToLower(value)] = true
		out = append(out, value)
		if len(out) == 8 {
			break
		}
	}
	return out
}

func normalizeArchList(arch []string, issues *issueList) []string {
	if len(arch) == 0 {
		return []string{"amd64", "arm64"}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(arch))
	for _, item := range arch {
		value := NormalizeArch(item)
		if !allowedArch[value] {
			issues.add("架构 %q 不受支持（仅 amd64 / arm64 / arm）", item)
			continue
		}
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	if len(out) == 0 {
		return []string{"amd64", "arm64"}
	}
	return out
}

// identity applies the shared identity fields (id/name/version/category/...)
// and returns the normalized base App.
func (b *Builder) identity(spec CustomSpec, fallbackDemo string) (*App, *issueList) {
	issues := &issueList{}
	app := &App{
		ID:       strings.ToLower(strings.TrimSpace(spec.ID)),
		Name:     strings.TrimSpace(spec.Name),
		Version:  strings.TrimSpace(spec.Version),
		Category: strings.ToLower(strings.TrimSpace(spec.Category)),
		Arch:     normalizeArchList(spec.Arch, issues),
		Icon:     iconFileName,
		Compose:  composeFileName,
		Origin:   SourceCustom,
		License:  strings.TrimSpace(spec.License),
		Source:   "custom",
		Tags:     normalizeTags(spec.Tags),
		Risks:    []Risk{},
		Requires: Requires{DockerAPI: ">=1.41"},
		Ports:    map[string]Port{},
		Mounts:   map[string]Mount{},
		Env:      map[string]EnvVar{},
		Health:   Health{Type: "none"},
		Backup:   Backup{Paths: []string{}},
	}
	if app.ID == "" {
		return nil, &issueList{items: []string{"应用 ID 不能为空"}}
	}
	if !appIDPattern.MatchString(app.ID) {
		issues.add("应用 ID %q 不合法：只能包含小写字母、数字和横线，且以字母或数字开头（不超过 64 位）", app.ID)
	}
	if app.Name == "" {
		issues.add("应用名称不能为空")
	}
	if len([]rune(app.Name)) > 48 {
		issues.add("应用名称不能超过 48 个字符")
	}
	if app.Version == "" {
		app.Version = "latest"
	}
	if len(app.Version) > 64 {
		issues.add("版本号不能超过 64 个字符")
	}
	if !allowedCategories[app.Category] {
		issues.add("分类 %q 不在允许的分类中（%s）", spec.Category, strings.Join(Categories(), " / "))
	}
	app.Description = strings.TrimSpace(spec.Description)
	if app.Description == "" {
		app.Description = fallbackDemo
	}
	if len([]rune(app.Description)) > 200 {
		app.Description = string([]rune(app.Description)[:200])
	}
	if len(app.Tags) == 0 {
		app.Tags = []string{app.Category}
	}
	if spec.MinMemoryMB < 0 || spec.MinMemoryMB > 65536 {
		issues.add("最低内存必须在 0 - 65536 MB 之间")
	}
	app.MinMemoryMB = spec.MinMemoryMB
	if app.MinMemoryMB == 0 {
		app.MinMemoryMB = 64
	}
	return app, issues
}

func validateImage(image string) (string, error) {
	value := strings.TrimSpace(image)
	if value == "" {
		return "", errors.New("Docker 镜像不能为空，例如 nginx:1.27-alpine")
	}
	if strings.ContainsAny(value, " \t\n\"'\\$") {
		return "", fmt.Errorf("Docker 镜像 %q 包含非法字符", value)
	}
	if !imagePattern.MatchString(value) {
		return "", fmt.Errorf("Docker 镜像 %q 格式不正确，应为 name[:tag] 或 name@sha256:<digest>", value)
	}
	return value, nil
}

func normalizeRestart(value string) (string, error) {
	restart := strings.TrimSpace(value)
	if restart == "" {
		return "unless-stopped", nil
	}
	if strings.HasPrefix(restart, "on-failure:") {
		count := strings.TrimPrefix(restart, "on-failure:")
		if _, err := strconv.Atoi(count); err != nil {
			return "", fmt.Errorf("重启策略 %q 的重试次数不合法", restart)
		}
		return restart, nil
	}
	if !allowedRestart[restart] {
		return "", fmt.Errorf("重启策略 %q 不受支持（可选 unless-stopped / always / on-failure / no）", restart)
	}
	return restart, nil
}

// finish validates the assembled app and renders its template through the
// deployment pipeline.
func (b *Builder) finish(app *App, template []byte, icon []byte, notes []string) (*BuildResult, error) {
	NormalizeApp(app)
	if err := ValidateCustomApp(app); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidApp, err)
	}
	result := &BuildResult{App: app, Compose: template, Warnings: notes}
	if icon != nil {
		result.Icon = icon
	} else {
		result.Icon = FallbackIcon(app.Name, FallbackColorForID(app.ID))
	}
	if err := b.renderCheck(app, template); err != nil {
		return nil, err
	}
	return result, nil
}

// renderCheck verifies the template with the real deployment renderer using a
// sample parameter set. The persist step repeats the check from disk.
func (b *Builder) renderCheck(app *App, template []byte) error {
	if _, err := ParseCompose(template); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidApp, err)
	}
	if b.Render == nil {
		return nil
	}
	params := SampleRenderParams(app)
	if err := b.Render(app, template, params); err != nil {
		message := cleanRenderError(err)
		if errors.Is(err, ErrRenderUnsupportedParams) {
			return fmt.Errorf("%w: 模板需要面板暂不支持的能力：%s", ErrInvalidApp, message)
		}
		return fmt.Errorf("%w: 试渲染失败：%s", ErrInvalidApp, message)
	}
	return nil
}

// ErrRenderUnsupportedParams marks sample parameters the renderer rejects for
// reasons unrelated to the template (for example a required secret).
var ErrRenderUnsupportedParams = errors.New("renderer: 参数不受支持")

// cleanRenderError strips the internal "renderer: " prefix so the API message
// reads naturally in the store UI.
func cleanRenderError(err error) string {
	text := err.Error()
	text = strings.ReplaceAll(text, "renderer: ", "")
	return text
}

// ---------------------------------------------------------------------------
// form mode
// ---------------------------------------------------------------------------

func (b *Builder) buildForm(spec CustomSpec) (*BuildResult, error) {
	image, err := validateImage(spec.Image)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidApp, err)
	}
	restart, err := normalizeRestart(spec.Restart)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidApp, err)
	}
	app, issues := b.identity(spec, "自定义 Docker 应用（镜像："+image+"）")
	if app == nil {
		return nil, issues.err("请修正以下问题：")
	}
	// identity returns nil for an empty id; maps are (re)initialised here so a
	// caller passing an empty id/drifted struct can never panic.
	if app.Ports == nil {
		app.Ports = map[string]Port{}
	}
	if app.Mounts == nil {
		app.Mounts = map[string]Mount{}
	}
	if app.Env == nil {
		app.Env = map[string]EnvVar{}
	}

	portNames := map[string]bool{}
	usedContainer := map[string]int{}
	for index, row := range spec.Ports {
		label := fmt.Sprintf("第 %d 行端口", index+1)
		name := strings.ToLower(strings.TrimSpace(row.Name))
		if name == "" {
			issues.add("%s：名称不能为空", label)
			continue
		}
		if !nameKeyPattern.MatchString(name) {
			issues.add("%s：名称 %q 只能包含小写字母、数字、横线和下划线", label, row.Name)
			continue
		}
		if portNames[name] {
			issues.add("%s：名称 %q 重复", label, name)
			continue
		}
		portNames[name] = true
		if row.Container < 1 || row.Container > 65535 {
			issues.add("%s：容器端口必须在 1-65535 之间", label)
			continue
		}
		protocol := strings.ToLower(strings.TrimSpace(row.Protocol))
		if protocol == "" {
			protocol = "tcp"
		}
		if !allowedProtocols[protocol] {
			issues.add("%s：协议 %q 不受支持（tcp / udp / http / https）", label, row.Protocol)
			continue
		}
		bind := strings.ToLower(strings.TrimSpace(row.Bind))
		if bind == "" {
			bind = "lan"
		}
		if !allowedBind[bind] {
			issues.add("%s：绑定范围 %q 不受支持（lan / any）", label, row.Bind)
			continue
		}
		host := row.Host
		if host == 0 {
			host = 10000 + row.Container
			if host > 65535 {
				host = row.Container
			}
		}
		if host < 1 || host > 65535 {
			issues.add("%s：宿主端口必须在 1-65535 之间", label)
			continue
		}
		key := fmt.Sprintf("%d/%s", row.Container, normalizeProtocolName(protocol))
		if previous, ok := usedContainer[key]; ok {
			issues.add("%s：容器端口 %d/%s 与第 %d 行重复", label, row.Container, protocol, previous)
			continue
		}
		usedContainer[key] = index + 1
		app.Ports[name] = Port{Container: row.Container, Prefer: host, Protocol: protocol, Bind: bind, Show: row.Show || index == 0, Fixed: false}
	}

	mountNames := map[string]bool{}
	usedTargets := map[string]bool{}
	for index, row := range spec.Mounts {
		label := fmt.Sprintf("第 %d 行挂载", index+1)
		name := strings.ToLower(strings.TrimSpace(row.Name))
		target := strings.TrimSpace(row.Target)
		mountType := strings.ToLower(strings.TrimSpace(row.Type))
		if mountType == "" {
			mountType = "bind"
		}
		if name == "" {
			if target == "" {
				continue
			}
			name = slugFromTarget(target)
		}
		if !nameKeyPattern.MatchString(name) {
			issues.add("%s：名称 %q 只能包含小写字母、数字、横线和下划线", label, name)
			continue
		}
		if mountNames[name] {
			issues.add("%s：名称 %q 重复", label, name)
			continue
		}
		mountNames[name] = true
		if target == "" {
			issues.add("%s：容器路径不能为空", label)
			continue
		}
		if !strings.HasPrefix(target, "/") || strings.Contains(target, "..") || strings.Contains(target, ":") {
			issues.add("%s：容器路径 %q 必须是绝对路径且不能包含 .. 或冒号", label, target)
			continue
		}
		if usedTargets[target] {
			issues.add("%s：容器路径 %q 重复", label, target)
			continue
		}
		usedTargets[target] = true
		mode := strings.ToLower(strings.TrimSpace(row.Mode))
		if mode == "" {
			mode = "rw"
		}
		if mode != "rw" && mode != "ro" {
			issues.add("%s：读写模式 %q 不受支持（rw / ro）", label, row.Mode)
			continue
		}
		mount := Mount{Target: target, Type: mountType, Mode: mode, Required: row.Required || mode == "rw", Create: true}
		switch mountType {
		case "bind":
			defaultPath := strings.TrimSpace(row.Default)
			if defaultPath == "" {
				defaultPath = "${APPDATA}/" + app.ID + "/" + name
			}
			if !mountDefaultOK.MatchString(defaultPath) || strings.Contains(defaultPath, "..") {
				issues.add("%s：默认宿主路径 %q 必须为绝对路径，或以 ${APPDATA} / ${DATA_ROOT} / ${STORAGE} 开头", label, defaultPath)
				continue
			}
			mount.Default = defaultPath
		case "volume":
			mount.Default = ""
			mount.Create = false
			mount.Required = false
		default:
			issues.add("%s：挂载类型 %q 不受支持（bind / volume）", label, row.Type)
			continue
		}
		app.Mounts[name] = mount
	}

	envKeys := map[string]bool{}
	hasTZ := false
	for index, row := range spec.Envs {
		label := fmt.Sprintf("第 %d 个环境变量", index+1)
		key := strings.TrimSpace(row.Key)
		if key == "" {
			continue
		}
		if !envNamePattern.MatchString(key) {
			issues.add("%s：变量名 %q 不合法（字母或下划线开头，仅含字母、数字、下划线）", label, key)
			continue
		}
		if envKeys[key] {
			issues.add("%s：变量 %s 重复", label, key)
			continue
		}
		envKeys[key] = true
		envType := strings.ToLower(strings.TrimSpace(row.Type))
		if envType == "" {
			envType = "string"
		}
		if !allowedEnvTypes[envType] {
			issues.add("%s：类型 %q 不受支持（string / int / bool / password）", label, row.Type)
			continue
		}
		specEnv := EnvVar{Type: envType, Secret: row.Secret, Required: row.Required}
		if row.Secret {
			specEnv.Type = "password"
			specEnv.Generator = "password"
			specEnv.Required = false
			if key == "TZ" || key == "PUID" || key == "PGID" {
				issues.add("%s：%s 是面板内置变量，不能声明为密钥", label, key)
				continue
			}
		}
		value := strings.TrimSpace(row.Default)
		if !row.Secret && value != "" {
			if !mountDefaultOK.MatchString(value) && strings.Contains(value, "${") {
				issues.add("%s：默认值 %q 使用了未知变量（仅支持 ${HOST_UID} / ${HOST_GID} / ${TZ} / ${APPDATA} / ${DATA_ROOT} / ${STORAGE}）", label, value)
				continue
			}
			if envType == "int" {
				if _, err := strconv.Atoi(value); err != nil {
					issues.add("%s：默认值 %q 不是整数", label, value)
					continue
				}
			}
			if envType == "bool" {
				if _, err := strconv.ParseBool(value); err != nil {
					issues.add("%s：默认值 %q 不是布尔值（true / false）", label, value)
					continue
				}
			}
			specEnv.Default = value
		}
		if key == "TZ" {
			hasTZ = true
		}
		app.Env[key] = specEnv
	}
	if app.Env == nil {
		app.Env = map[string]EnvVar{}
	}
	if !hasTZ {
		app.Env["TZ"] = EnvVar{Type: "string", Default: "Asia/Shanghai"}
	}

	risks := map[string]bool{}
	for index, risk := range spec.Risks {
		id := strings.TrimSpace(risk.ID)
		if id == "" {
			continue
		}
		if !allowedRiskIDs[id] {
			issues.add("第 %d 项风险：%q 不受支持（privileged / devices / host_network / docker_socket / cap_add）", index+1, id)
			continue
		}
		level := strings.ToLower(strings.TrimSpace(risk.Level))
		if level == "" {
			level = "warning"
		}
		if !allowedRiskLevels[level] {
			issues.add("第 %d 项风险：级别 %q 不受支持（info / warning / danger）", index+1, risk.Level)
			continue
		}
		message := strings.TrimSpace(risk.Message)
		if message == "" {
			message = defaultRiskMessages[id]
		}
		risks[id] = true
		app.Risks = append(app.Risks, Risk{ID: id, Level: level, Message: message})
	}

	// health
	healthType := strings.ToLower(strings.TrimSpace(spec.Health.Type))
	if healthType == "" {
		healthType = "none"
	}
	switch healthType {
	case "none":
		app.Health = Health{Type: "none"}
	case "http", "tcp":
		portName := strings.TrimSpace(spec.Health.Port)
		if _, ok := app.Ports[portName]; !ok {
			issues.add("健康检查引用了未声明的端口 %q", portName)
			break
		}
		timeout := strings.TrimSpace(spec.Health.Timeout)
		if timeout == "" {
			timeout = defaultCustomHealthTimeout
		}
		path := strings.Trim(strings.TrimSpace(spec.Health.Path), " ")
		if path != "" && !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		app.Health = Health{Type: healthType, Port: portName, Timeout: timeout}
		if healthType == "http" && path != "" {
			app.Health.Path = path
		}
	default:
		issues.add("健康检查类型 %q 不受支持（none / http / tcp）", spec.Health.Type)
	}

	// backup: configuration style mounts (located under appdata) are backed up.
	backupPaths := make([]string, 0, len(app.Mounts))
	for name, mount := range app.Mounts {
		if mount.Type != "bind" {
			continue
		}
		if strings.Contains(mount.Default, "${APPDATA}") || mount.Create {
			backupPaths = append(backupPaths, name)
		}
	}
	sort.Strings(backupPaths)
	app.Backup = Backup{Paths: backupPaths}

	if err := issues.err("请修正以下问题："); err != nil {
		return nil, err
	}
	if len(app.Ports) == 0 {
		return nil, fmt.Errorf("%w: 请添加至少一个端口映射", ErrInvalidApp)
	}
	// A container without persistent data is perfectly valid (stateless tools),
	// so mounts are optional here: validateApp is designed for catalog packages
	// and requires them, which would reject simple images like a static web UI.
	if len(app.Mounts) == 0 {
		app.Mounts = nil
	}

	template, err := formTemplate(app, image, restart)
	if err != nil {
		return nil, err
	}
	template = b.normalizeTemplatePorts(app, template)
	return b.finish(app, template, decodeIconSVG(spec.IconSVG), nil)
}

func normalizeProtocolName(protocol string) string {
	switch protocol {
	case "http", "https":
		return "tcp"
	default:
		return protocol
	}
}

func slugFromTarget(target string) string {
	trimmed := strings.Trim(strings.TrimSpace(target), "/")
	if trimmed == "" {
		return "data"
	}
	parts := strings.Split(trimmed, "/")
	last := strings.ToLower(parts[len(parts)-1])
	replacer := strings.NewReplacer(".", "-", "_", "-", " ", "-")
	slug := replacer.Replace(last)
	cleaned := make([]rune, 0, len(slug))
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			cleaned = append(cleaned, r)
		}
	}
	value := strings.Trim(string(cleaned), "-")
	if value == "" {
		return "data"
	}
	if value[0] < 'a' || value[0] > 'z' {
		value = "m-" + value
	}
	if len(value) > 32 {
		value = value[:32]
	}
	return value
}

// SlugID derives a valid application id from arbitrary text (app name, image
// or compose body). Custom deployments use it for the private template id.
func SlugID(value string) string { return slugID(value) }

// normalizeTemplatePorts rewrites ${PORT:<name>}:<container> placeholders so
// the container port matches app.yaml (a stale compose draft, for example).
func (b *Builder) normalizeTemplatePorts(app *App, template []byte) []byte {
	pattern := regexp.MustCompile(`\$\{PORT:([a-z0-9_-]+)\}:([0-9]+)(/[a-z]+)?`)
	return pattern.ReplaceAllFunc(template, func(match []byte) []byte {
		parts := pattern.FindSubmatch(match)
		name := string(parts[1])
		port, ok := app.Ports[name]
		if !ok {
			return match
		}
		return []byte(fmt.Sprintf("${PORT:%s}:%d", name, port.Container))
	})
}

// formTemplate generates the strictly whitelisted compose template.
func formTemplate(app *App, image, restart string) ([]byte, error) {
	var out bytes.Buffer
	fmt.Fprintf(&out, "# 自定义应用 %s 的部署模板（由应用中心根据可视化表单生成）。\n", app.Name)
	fmt.Fprintf(&out, "# 只允许面板白名单变量：INSTANCE_ID / INSTANCE_NAME / APP_ID / APP_VERSION / APPDATA /\n")
	fmt.Fprintf(&out, "# DATA_ROOT / STORAGE / HOST_UID / HOST_GID / TZ / PORT:<name> / MOUNT:<name> /\n")
	fmt.Fprintf(&out, "# SECRET:<name> / HOST_IP / LAN_IP（渲染时以花括号包裹）。\n")
	out.WriteString("services:\n")
	fmt.Fprintf(&out, "  %s:\n", app.ID)
	fmt.Fprintf(&out, "    image: %s\n", image)
	out.WriteString("    container_name: ${INSTANCE_NAME}\n")
	fmt.Fprintf(&out, "    restart: %s\n", restart)
	if len(app.Env) > 0 {
		out.WriteString("    environment:\n")
		for _, name := range sortedKeys(app.Env) {
			spec := app.Env[name]
			switch {
			case spec.Secret:
				fmt.Fprintf(&out, "      - %s=${SECRET:%s}\n", name, name)
			case name == "PUID":
				out.WriteString("      - PUID=${HOST_UID}\n")
			case name == "PGID":
				out.WriteString("      - PGID=${HOST_GID}\n")
			case name == "TZ":
				out.WriteString("      - TZ=${TZ}\n")
			default:
				raw, _ := stringifyDefault(spec.Default)
				// 没有默认值的普通变量（留空待部署时填写）也必须出现在
				// environment 中：渲染器要求模板内的变量都有渲染值。
				fmt.Fprintf(&out, "      - %s=%s\n", name, yamlQuote(raw))
			}
		}
	}
	if len(app.Ports) > 0 {
		out.WriteString("    ports:\n")
		for _, name := range sortedKeys(app.Ports) {
			port := app.Ports[name]
			fmt.Fprintf(&out, "      - \"${HOST_IP}:${PORT:%s}:%d/%s\"\n", name, port.Container, normalizeProtocolName(port.Protocol))
		}
	}
	if len(app.Mounts) > 0 {
		out.WriteString("    volumes:\n")
		for _, name := range sortedKeys(app.Mounts) {
			mount := app.Mounts[name]
			fmt.Fprintf(&out, "      - \"${MOUNT:%s}:%s:%s\"\n", name, mount.Target, mount.Mode)
		}
	}
	out.WriteString("    labels:\n")
	out.WriteString("      io.app-panel.managed: \"true\"\n")
	out.WriteString("      io.app-panel.instance: \"${INSTANCE_ID}\"\n")
	out.WriteString("      io.app-panel.app: \"${APP_ID}\"\n")
	out.WriteString("      io.app-panel.template-version: \"${APP_VERSION}\"\n")
	out.WriteString("    security_opt:\n")
	out.WriteString("      - no-new-privileges:true\n")
	out.WriteString("    logging:\n")
	out.WriteString("      driver: json-file\n")
	out.WriteString("      options:\n")
	out.WriteString("        max-size: \"10m\"\n")
	out.WriteString("        max-file: \"3\"\n")
	if app.Health.Type == "http" || app.Health.Type == "tcp" {
		port := app.Ports[app.Health.Port]
		out.WriteString("    healthcheck:\n")
		if app.Health.Type == "http" {
			path := app.Health.Path
			if path == "" {
				path = "/"
			}
			args := ""
			for _, arg := range []string{"CMD", "wget", "-q", "--spider", fmt.Sprintf("http://127.0.0.1:%d%s", port.Container, path)} {
				args += ", " + yamlQuote(arg)
			}
			fmt.Fprintf(&out, "      test: [%s]\n", strings.TrimPrefix(args, ", "))
		} else {
			args := ""
			for _, arg := range []string{"CMD", "nc", "-z", "127.0.0.1", strconv.Itoa(port.Container)} {
				args += ", " + yamlQuote(arg)
			}
			fmt.Fprintf(&out, "      test: [%s]\n", strings.TrimPrefix(args, ", "))
		}
		out.WriteString("      interval: 30s\n")
		out.WriteString("      timeout: 10s\n")
		out.WriteString("      retries: 5\n")
		out.WriteString("      start_period: 60s\n")
	}
	return out.Bytes(), nil
}

func yamlQuote(value string) string {
	quoted := strings.ReplaceAll(value, `\`, `\\`)
	quoted = strings.ReplaceAll(quoted, `"`, `\"`)
	return `"` + quoted + `"`
}

func decodeIconSVG(raw string) []byte {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "<svg") {
		return nil
	}
	data := []byte(trimmed)
	if ValidateIconSVG(data) != nil {
		return nil
	}
	return data
}

func sortedKeys[V any](input map[string]V) []string {
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
