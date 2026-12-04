package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Docker socket paths that trigger the docker_socket risk.
const dockerSocketPath = "/var/run/docker.sock"

// ComposeDocument is the validated raw form of a Compose document: top level
// keys, and one service per name.
type ComposeDocument struct {
	Services map[string]ComposeService
}

// ComposeService is the normalized, validated service definition.
type ComposeService struct {
	Name          string
	Image         string
	ContainerName string
	Restart       string
	Env           map[string]string
	EnvOrder      []string
	Ports         []string
	Volumes       []ComposeVolume
	NetworkMode   string
	Networks      []string
	Privileged    bool
	Devices       []string
	CapAdd        []string
	SecurityOpt   []string
	Healthcheck   *ComposeHealthRaw
}

// ComposeHealthRaw is the raw healthcheck of a compose service.
type ComposeHealthRaw struct {
	Test        []string
	Interval    string
	Timeout     string
	Retries     int
	StartPeriod string
}

// ParseCompose parses and normalizes a Compose document. It rejects unknown
// fields (the renderer whitelist), relative or unsafe mounts and ports without
// host mapping so the resulting template always passes the renderer.
func ParseCompose(data []byte) (*ComposeDocument, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("Compose 内容为空")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var raw composeDocumentIn
	if err := decoder.Decode(&raw); err != nil {
		return nil, fmt.Errorf("Compose YAML 解析失败：%s", friendlyYAMLError(err))
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("Compose 文件只能包含一个 YAML 文档")
	}
	if len(raw.Services) == 0 {
		return nil, errors.New("缺少 services：Compose 文件必须声明至少一个服务")
	}
	if len(raw.Services) > 1 {
		names := make([]string, 0, len(raw.Services))
		for name := range raw.Services {
			names = append(names, name)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("当前只支持单容器应用，检测到 %d 个服务（%s）；请拆分为多个自定义应用，或合并为一个服务", len(names), strings.Join(names, "、"))
	}
	for name := range raw.Volumes {
		return nil, fmt.Errorf("顶层 volumes 不能声明命名卷 %q：自定义应用请使用命名挂载行（type: volume）或绑定宿主目录", name)
	}
	for name := range raw.Networks {
		if !strings.HasPrefix(name, "default") && name != "app-panel" {
			return nil, fmt.Errorf("暂不支持自定义网络 %q：请移除顶层 networks 或使用 network_mode", name)
		}
	}
	document := &ComposeDocument{Services: map[string]ComposeService{}}
	for _, name := range sortedComposeServiceNames(raw.Services) {
		service, err := normalizeComposeService(name, raw.Services[name])
		if err != nil {
			return nil, err
		}
		document.Services[name] = *service
	}
	return document, nil
}

func sortedComposeServiceNames(services map[string]composeServiceIn) []string {
	names := make([]string, 0, len(services))
	for name := range services {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func normalizeComposeService(name string, raw composeServiceIn) (*ComposeService, error) {
	service := &ComposeService{Name: name, Env: map[string]string{}}
	if raw.Command != nil || raw.Entrypoint != nil {
		return nil, errors.New("暂不支持在 Compose 中自定义 command / entrypoint：请使用镜像的默认启动命令或通过环境变量调整")
	}
	if raw.DependsOn != nil {
		return nil, errors.New("单容器应用不能使用 depends_on")
	}
	if raw.Ulimits != nil {
		return nil, errors.New("暂不支持 ulimits")
	}
	image, err := validateImage(raw.Image)
	if err != nil {
		return nil, fmt.Errorf("service %s：%v", name, err)
	}
	service.Image = image
	// container_name is ignored on purpose: the panel always names the
	// container after the deployment instance so two instances of the same
	// template never collide (see composeTemplate, which writes
	// container_name: ${INSTANCE_NAME}).
	restart, err := normalizeRestartValue(raw.Restart)
	if err != nil {
		return nil, fmt.Errorf("service %s：%v", name, err)
	}
	service.Restart = restart
	service.NetworkMode = strings.ToLower(strings.TrimSpace(raw.NetworkMode))
	service.Networks = make([]string, 0, len(raw.Networks))
	for network := range raw.Networks {
		service.Networks = append(service.Networks, network)
	}
	sort.Strings(service.Networks)
	service.Privileged = raw.Privileged
	service.Devices = append([]string(nil), raw.Devices...)
	service.CapAdd = append([]string(nil), raw.CapAdd...)
	service.SecurityOpt = append([]string(nil), raw.SecurityOpt...)
	for _, option := range service.SecurityOpt {
		normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(option)), " ", "")
		if normalized != "no-new-privileges:true" && normalized != "no-new-privileges" {
			return nil, fmt.Errorf("service %s：security_opt %q 不受支持（仅允许 no-new-privileges）", name, option)
		}
	}
	for key := range raw.Labels {
		if !strings.HasPrefix(key, "io.app-panel.") {
			return nil, fmt.Errorf("service %s：标签 %q 不被允许（面板会写入 io.app-panel.* 管理标签）", name, key)
		}
	}

	// environment
	env, order, err := parseComposeEnvironment(raw.Environment)
	if err != nil {
		return nil, fmt.Errorf("service %s：%v", name, err)
	}
	service.Env = env
	service.EnvOrder = order

	// ports (a panel-style template line maps to one placeholder entry that
	// the template generator re-derives from app.yaml)
	for _, entry := range raw.Ports {
		if strings.Contains(entry, tokenPrefix("PORT:")) {
			service.Ports = append(service.Ports, entry)
			continue
		}
		normalized, message := normalizeComposePort(entry)
		if message != "" {
			return nil, fmt.Errorf("service %s：%s", name, message)
		}
		service.Ports = append(service.Ports, normalized)
	}

	// volumes
	for _, entry := range raw.Volumes {
		if strings.Contains(entry, tokenPrefix("MOUNT:")) {
			// Panel style mount line: re-derived from app.yaml.
			service.Volumes = append(service.Volumes, ComposeVolume{Target: templateMountTarget(entry), Mode: "rw"})
			continue
		}
		parsed, err := parseComposeVolume(entry)
		if err != nil {
			return nil, fmt.Errorf("service %s：%v", name, err)
		}
		service.Volumes = append(service.Volumes, parsed)
	}

	if raw.Healthcheck != nil {
		health, err := normalizeComposeHealth(raw.Healthcheck)
		if err != nil {
			return nil, fmt.Errorf("service %s：%v", name, err)
		}
		service.Healthcheck = health
	}
	return service, nil
}

// normalizeRestartValue validates restart: and returns the literal value; the
// template keeps a literal restart policy (never a template variable).
func normalizeRestartValue(value *string) (string, error) {
	if value == nil {
		return "unless-stopped", nil
	}
	text := strings.ToLower(strings.TrimSpace(*value))
	if strings.Contains(text, "${") {
		return "", errors.New("restart 不能使用变量，请填写 unless-stopped / always / on-failure / no")
	}
	if text == "" {
		return "unless-stopped", nil
	}
	if strings.HasPrefix(text, "on-failure:") {
		if _, err := strconv.Atoi(strings.TrimPrefix(text, "on-failure:")); err != nil {
			return "", fmt.Errorf("restart %q 的重试次数不合法", *value)
		}
		return text, nil
	}
	if !allowedRestart[text] {
		return "", fmt.Errorf("restart %q 不受支持（可选 unless-stopped / always / on-failure / no）", *value)
	}
	return text, nil
}

// templatePortTail parses "<container>[/proto]" from a panel style port line
// such as "${HOST_IP}:${PORT:web}:80/tcp".
func templatePortTail(entry string) (int, string, bool) {
	close := strings.Index(entry, "}")
	if close < 0 {
		return 0, "", false
	}
	rest := strings.TrimPrefix(entry[close+1:], ":")
	protocol := "tcp"
	if slash := strings.Index(rest, "/"); slash >= 0 {
		protocol = strings.ToLower(rest[slash+1:])
		rest = rest[:slash]
	}
	port, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil || port < 1 || port > 65535 {
		return 0, "", false
	}
	if protocol != "tcp" && protocol != "udp" {
		return 0, "", false
	}
	return port, protocol, true
}

// templateMountTarget extracts the container path of a panel style mount line.
func templateMountTarget(entry string) string {
	close := strings.Index(entry, "}")
	if close < 0 {
		return ""
	}
	rest := entry[close+1:]
	parts := strings.Split(rest, ":")
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "/") {
		return ""
	}
	return parts[0]
}

func wildcardToken(name string) string {
	return "$" + "{" + name + "}"
}

// tokenPrefix returns the opening form of a template namespace, e.g.
// tokenPrefix("MOUNT:") is the dollar sign, braces and "MOUNT:" without the
// closing brace.
func tokenPrefix(namespace string) string {
	return "$" + "{" + namespace
}

func parseComposeEnvironment(node yaml.Node) (map[string]string, []string, error) {
	env := map[string]string{}
	order := make([]string, 0, 4)
	add := func(key, value string) error {
		if !envNamePattern.MatchString(key) {
			return fmt.Errorf("环境变量名 %q 不合法", key)
		}
		if _, exists := env[key]; exists {
			return fmt.Errorf("环境变量 %s 重复声明", key)
		}
		if strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("环境变量 %s 的值不能包含换行", key)
		}
		env[key] = value
		order = append(order, key)
		return nil
	}
	switch {
	case node.Kind == 0 || (node.Kind == yaml.ScalarNode && node.Tag == "!!null"):
		return env, order, nil
	case node.Kind == yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := strings.TrimSpace(node.Content[index].Value)
			var decoded any
			if err := node.Content[index+1].Decode(&decoded); err != nil {
				return nil, nil, fmt.Errorf("环境变量 %s 的值无效：%v", key, err)
			}
			value := ""
			if decoded != nil {
				value = fmt.Sprint(decoded)
			}
			if err := add(key, value); err != nil {
				return nil, nil, err
			}
		}
		return env, order, nil
	case node.Kind == yaml.SequenceNode:
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode {
				return nil, nil, errors.New("environment 列表只能包含 KEY=VALUE 字符串")
			}
			key, value, ok := strings.Cut(item.Value, "=")
			if !ok {
				return nil, nil, fmt.Errorf("environment 项 %q 缺少 =（面板需要明确的默认值）", item.Value)
			}
			if err := add(strings.TrimSpace(key), value); err != nil {
				return nil, nil, err
			}
		}
		return env, order, nil
	default:
		return nil, nil, errors.New("environment 必须是映射或 KEY=VALUE 列表")
	}
}

// templateVarNames is the compose-level whitelist accepted in a paste.
var templateVarNames = map[string]bool{
	"INSTANCE_ID": true, "INSTANCE_NAME": true, "APP_ID": true, "APP_VERSION": true,
	"APPDATA": true, "DATA_ROOT": true, "STORAGE": true,
	"HOST_UID": true, "HOST_GID": true, "TZ": true,
	"HOST_IP": true, "LAN_IP": true,
	"MOUNT:CONFIG": true, "MOUNT:DATA": true, "MOUNT:MEDIA": true,
}

// normalizeComposePort converts one ports entry into HOST_IP:HOST:CONTAINER/PROTO.
func normalizeComposePort(entry string) (string, string) {
	value := strings.TrimSpace(entry)
	if value == "" {
		return "", "存在空的端口映射"
	}
	protocol := "tcp"
	body := value
	if slash := strings.LastIndex(body, "/"); slash >= 0 {
		protocol = strings.ToLower(strings.TrimSpace(body[slash+1:]))
		body = body[:slash]
	}
	if protocol != "tcp" && protocol != "udp" {
		return "", fmt.Sprintf("端口映射 %q 的协议 %q 不受支持（tcp / udp）", entry, protocol)
	}
	if strings.Contains(body, "-") {
		return "", fmt.Sprintf("端口映射 %q 使用了端口区间，暂不支持", entry)
	}
	parts := strings.Split(body, ":")
	var hostRaw, containerRaw string
	switch len(parts) {
	case 3:
		ip := strings.TrimSpace(parts[0])
		if ip == "" {
			ip = "0.0.0.0"
		}
		if net.ParseIP(ip) == nil && ip != tokenPrefix("HOST_IP") && ip != tokenPrefix("LAN_IP") {
			return "", fmt.Sprintf("端口映射 %q 的宿主 IP 不合法", entry)
		}
		if parsed := net.ParseIP(ip); parsed.IsUnspecified() {
			ip = "0.0.0.0"
		}
		hostRaw, containerRaw = parts[1], parts[2]
	case 2:
		hostRaw, containerRaw = parts[0], parts[1]
	case 1:
		return "", fmt.Sprintf("端口映射 %q 缺少宿主端口：面板需要把宿主端口映射到容器端口才能分配访问地址", entry)
	default:
		return "", fmt.Sprintf("端口映射 %q 格式不正确", entry)
	}
	hostPort, err := strconv.Atoi(strings.TrimSpace(hostRaw))
	if err != nil || hostPort < 1 || hostPort > 65535 {
		return "", fmt.Sprintf("端口映射 %q 的宿主端口不合法", entry)
	}
	containerPort, err := strconv.Atoi(strings.TrimSpace(containerRaw))
	if err != nil || containerPort < 1 || containerPort > 65535 {
		return "", fmt.Sprintf("端口映射 %q 的容器端口不合法", entry)
	}
	return fmt.Sprintf("%d:%d/%s", hostPort, containerPort, protocol), ""
}

// ComposeVolume is one parsed volume entry.
type ComposeVolume struct {
	Source string
	Target string
	Mode   string
}

func parseComposeVolume(entry string) (ComposeVolume, error) {
	value := strings.TrimSpace(entry)
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 必须使用 宿主路径:容器路径[:rw|ro] 形式", entry)
	}
	source := strings.TrimSpace(parts[0])
	target := strings.TrimSpace(parts[1])
	mode := "rw"
	if len(parts) == 3 {
		mode = strings.TrimSpace(parts[2])
	}
	if mode != "rw" && mode != "ro" {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 的模式 %q 不受支持（rw / ro）", entry, mode)
	}
	if !strings.HasPrefix(target, "/") || strings.Contains(target, "..") {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 的容器路径必须是绝对路径且不能包含 ..", entry)
	}
	if strings.Contains(target, wildcardToken("SECRET")) {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 的路径不能使用密钥变量", entry)
	}
	if source == "" {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 缺少宿主路径（匿名卷无法备份，请改为命名挂载行或宿主目录）", entry)
	}
	if strings.Contains(source, wildcardToken("SECRET")) {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 的宿主路径不能使用密钥变量", entry)
	}
	if strings.Contains(source, tokenPrefix("MOUNT:")) {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 使用了挂载变量，请直接填写宿主绝对路径（例如 /volume1/appdata）或 ${APPDATA}/xxx", entry)
	}
	if !strings.HasPrefix(source, "/") && !strings.HasPrefix(source, tokenPrefix("APPDATA")) && !strings.HasPrefix(source, tokenPrefix("DATA_ROOT")) && !strings.HasPrefix(source, tokenPrefix("STORAGE")) {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 的宿主路径 %q 必须是绝对路径（例如 /volume1/appdata/app）或 ${APPDATA}/app", entry, source)
	}
	// Expand panel path variables for left-hand side safety checks.
	expanded := source
	for _, token := range []string{wildcardToken("APPDATA"), wildcardToken("DATA_ROOT"), wildcardToken("STORAGE")} {
		expanded = strings.ReplaceAll(expanded, token, "/volume1")
	}
	if start := strings.Index(expanded, "${"); start >= 0 {
		return ComposeVolume{}, fmt.Errorf("挂载 %q 使用了未知变量 %s（仅支持 ${APPDATA} / ${DATA_ROOT} / ${STORAGE}）", entry, expanded[start:])
	}
	for _, part := range strings.Split(expanded, "/") {
		if part == ".." {
			return ComposeVolume{}, fmt.Errorf("挂载 %q 的宿主路径不能包含 ..", entry)
		}
	}
	for _, denied := range []string{"/etc", "/proc", "/sys", "/dev", "/boot", "/bin", "/sbin", "/lib", "/lib64", "/usr", "/root", "/run", "/var/run/docker.sock"} {
		if expanded == denied || strings.HasPrefix(expanded, denied+"/") {
			if denied == "/var/run/docker.sock" {
				continue // allowed, it is a risk, not a path error
			}
			if strings.HasPrefix(expanded, "/dev/") {
				return ComposeVolume{}, fmt.Errorf("挂载 %q 指向系统设备目录；如需直通设备，请声明 devices 风险并联系管理员", entry)
			}
			return ComposeVolume{}, fmt.Errorf("挂载 %q 指向系统目录 %s，禁止使用", entry, denied)
		}
	}
	return ComposeVolume{Source: source, Target: target, Mode: mode}, nil
}

func normalizeComposeHealth(raw *composeHealthIn) (*ComposeHealthRaw, error) {
	health := &ComposeHealthRaw{
		Interval:    strings.TrimSpace(raw.Interval),
		Timeout:     strings.TrimSpace(raw.Timeout),
		Retries:     raw.Retries,
		StartPeriod: strings.TrimSpace(raw.StartPeriod),
	}
	if raw.Disable {
		return nil, nil
	}
	if raw.Test.Kind == 0 {
		return nil, nil
	}
	var test []string
	if err := raw.Test.Decode(&test); err != nil {
		return nil, fmt.Errorf("healthcheck.test 必须是字符串数组：%v", err)
	}
	if len(test) == 0 {
		return nil, errors.New("healthcheck.test 不能为空")
	}
	switch strings.ToUpper(test[0]) {
	case "NONE":
		return nil, nil
	case "CMD":
	case "CMD-SHELL":
		return nil, errors.New("禁止使用 CMD-SHELL 健康检查：请改为 [\"CMD\", 程序, 参数] 形式")
	default:
		return nil, fmt.Errorf("healthcheck.test 的第一个元素必须是 CMD 或 NONE，实际为 %q", test[0])
	}
	health.Test = test
	return health, nil
}

// friendlyYAMLError turns yaml.v3 errors into a short Chinese message that
// names the line where possible.
func friendlyYAMLError(err error) string {
	message := err.Error()
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		return "字段不受支持或类型错误：" + strings.Join(typeErr.Errors, "；")
	}
	for _, prefix := range []string{"yaml: unmarshal errors:\n  ", "yaml: "} {
		message = strings.TrimPrefix(message, prefix)
	}
	return strings.ReplaceAll(message, "\n  ", "；")
}

// slugID derives a valid application id from a name.
func slugID(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var builder strings.Builder
	lastDash := false
	for _, r := range lower {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			builder.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.' || r == ':' || r == '/':
			if !lastDash && builder.Len() > 0 {
				builder.WriteByte('-')
				lastDash = true
			}
		}
	}
	value := strings.Trim(builder.String(), "-")
	if len(value) > 60 {
		value = strings.Trim(value[:60], "-")
	}
	if value == "" || value[0] == '-' {
		value = "custom-app"
	}
	if value[0] < 'a' || value[0] > 'z' {
		value = "app-" + value
	}
	return value
}

// slugPortName derives a port row name from a container port/protocol pair.
func slugPortName(container int, protocol string) string {
	if protocol == "http" || protocol == "https" || protocol == "tcp" {
		return "port-" + strconv.Itoa(container)
	}
	return "port-" + strconv.Itoa(container) + "-" + protocol
}

// slugMountName derives a mount row name from a container path.
func slugMountName(target string) string {
	name := slugFromTarget(target)
	if name == "data" || name == "" {
		sum := sha256.Sum256([]byte(target))
		name = "data-" + hex.EncodeToString(sum[:2])
	}
	return name
}

// buildCompose converts a pasted Docker Compose document into a package.
// Base identity fields (when present) win over the derived defaults.
func (b *Builder) buildCompose(spec CustomSpec) (*BuildResult, error) {
	text := strings.TrimSpace(spec.ComposeText)
	if text == "" {
		text = strings.TrimSpace(spec.ComposeYAML)
	}
	if text == "" {
		return nil, fmt.Errorf("%w: Compose YAML 不能为空", ErrInvalidApp)
	}
	document, err := ParseCompose([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidApp, err.Error())
	}
	var service ComposeService
	for _, item := range document.Services {
		service = item
	}

	repo, tag := splitImageRef(service.Image)
	// The template id is private to the generated package: instances carry
	// their own id and name, so no uniqueness dance is needed here (several
	// "it-tools" deployments must all be possible).
	if strings.TrimSpace(spec.ID) == "" {
		spec.ID = slugID(repo)
	}
	if strings.TrimSpace(spec.Name) == "" {
		spec.Name = repo
	}
	if strings.TrimSpace(spec.Version) == "" {
		spec.Version = tag
	}

	// Network mode → risk + port strategy.
	hostNetwork := service.NetworkMode == "host"
	if service.NetworkMode != "" && service.NetworkMode != "host" && service.NetworkMode != "bridge" {
		return nil, fmt.Errorf("%w: network_mode %q 不受支持（仅 host / bridge，或使用默认网络）", ErrInvalidApp, service.NetworkMode)
	}
	app, issues := b.identity(spec, "自定义 Docker 应用（来自 Compose 镜像 "+service.Image+"）")
	notes := make([]string, 0, 4)

	portNames := map[string]bool{}
	portIndexByKey := map[string]string{}
	for index, entry := range service.Ports {
		if strings.Contains(entry, tokenPrefix("PORT:")) {
			containerPort, protocol, ok := templatePortTail(entry)
			if !ok {
				continue
			}
			name := slugPortName(containerPort, protocol)
			for portNames[name] {
				name += "b"
			}
			portNames[name] = true
			portIndexByKey[fmt.Sprintf("%d/%s", containerPort, protocol)] = name
			hostPort := containerPort
			if containerPort < 1024 {
				hostPort = 10000 + containerPort
			}
			app.Ports[name] = Port{Container: containerPort, Prefer: hostPort, Protocol: protocol, Bind: "lan", Show: index == 0 || containerPort < 10000}
			continue
		}
		hostPort, containerPort, protocol, _ := splitNormalizedPort(entry)
		name := slugPortName(containerPort, protocol)
		for portNames[name] {
			name += "b"
		}
		portNames[name] = true
		portIndexByKey[fmt.Sprintf("%d/%s", containerPort, protocol)] = name
		app.Ports[name] = Port{Container: containerPort, Prefer: hostPort, Protocol: protocol, Bind: "lan", Show: index == 0 || containerPort < 10000}
	}
	if hostNetwork {
		// Host networking owns the real ports: expose the container ports so
		// links and health checks point at the right numbers.
		for name, port := range app.Ports {
			port.Prefer = port.Container
			port.Bind = "any"
			port.Fixed = true
			app.Ports[name] = port
		}
		if len(app.Ports) == 0 {
			notes = append(notes, "host 网络模式下无法从 Compose 推断端口，请在健康检查中按需补充")
		}
	}

	mountNames := map[string]bool{}
	for _, volume := range service.Volumes {
		name := slugMountName(volume.Target)
		for mountNames[name] {
			name += "b"
		}
		mountNames[name] = true
		defaultPath := volume.Source
		app.Mounts[name] = Mount{
			Target:   volume.Target,
			Type:     "bind",
			Default:  defaultPath,
			Mode:     volume.Mode,
			Required: volume.Mode == "rw",
			Create:   strings.HasPrefix(volume.Source, wildcardToken("APPDATA")),
		}
	}

	risks := map[string]Risk{}
	addRisk := func(id, message string) {
		if _, exists := risks[id]; exists {
			return
		}
		level := "warning"
		if id == "docker_socket" || id == "privileged" {
			level = "danger"
		}
		risks[id] = Risk{ID: id, Level: level, Message: message}
	}
	if hostNetwork {
		addRisk("host_network", defaultRiskMessages["host_network"])
	}
	if service.Privileged {
		addRisk("privileged", defaultRiskMessages["privileged"])
	}
	if len(service.CapAdd) > 0 {
		addRisk("cap_add", defaultRiskMessages["cap_add"]+"："+strings.Join(service.CapAdd, ", "))
	}
	if len(service.Devices) > 0 {
		addRisk("devices", defaultRiskMessages["devices"]+"："+strings.Join(service.Devices, ", "))
	}
	for _, volume := range service.Volumes {
		if volume.Source == dockerSocketPath {
			addRisk("docker_socket", defaultRiskMessages["docker_socket"])
		}
	}
	for _, risk := range spec.Risks {
		id := strings.TrimSpace(risk.ID)
		if !allowedRiskIDs[id] {
			if id != "" {
				issues.add("风险项 %q 不受支持", id)
			}
			continue
		}
		if !composeRisksNeeded[id] {
			continue
		}
		message := strings.TrimSpace(risk.Message)
		if message == "" {
			message = defaultRiskMessages[id]
		}
		if existing, ok := risks[id]; ok {
			existing.Message = message
			risks[id] = existing
			continue
		}
		level := strings.TrimSpace(risk.Level)
		if level == "" {
			level = "warning"
		}
		risks[id] = Risk{ID: id, Level: level, Message: message}
	}
	for _, risk := range risks {
		app.Risks = append(app.Risks, risk)
	}
	sort.Slice(app.Risks, func(i, j int) bool { return app.Risks[i].ID < app.Risks[j].ID })

	// Template-style port lines without a resolvable container port fall back
	// to the first declared port or are dropped by validation with a hint.
	if len(app.Ports) == 0 {
		for _, portName := range []string{"web", "http", "port"} {
			if _, ok := app.Ports[portName]; ok {
				break
			}
		}
	}
	// Environment: TZ / PUID / PGID map to the panel's global parameters;
	// every other variable becomes a string variable with its pasted default.
	for _, key := range service.EnvOrder {
		value := service.Env[key]
		switch key {
		case "TZ":
			app.Env["TZ"] = EnvVar{Type: "string", Default: "Asia/Shanghai"}
			if tz := strings.TrimSpace(value); tz != "" && !isTemplateDefault(tz) {
				// Keep TZ under the panel's control so users can change it in
				// the wizard, but respect the pasted zone as the default.
				app.Env["TZ"] = EnvVar{Type: "string", Default: tz}
			}
			continue
		case "PUID", "PGID":
			app.Env[key] = EnvVar{Type: "int", Default: wildcardToken("HOST_UID")}
			if key == "PGID" {
				app.Env[key] = EnvVar{Type: "int", Default: wildcardToken("HOST_GID")}
			}
			continue
		}
		if ref, ok := templateRefValue(value, app); ok {
			app.Env[key] = EnvVar{Type: "string", Default: ref}
			continue
		}
		specEnv := EnvVar{Type: "string"}
		clean := value
		for _, token := range []string{wildcardToken("HOST_UID"), wildcardToken("HOST_GID"), wildcardToken("TZ"), wildcardToken("APPDATA"), wildcardToken("DATA_ROOT"), wildcardToken("STORAGE")} {
			clean = strings.ReplaceAll(clean, token, "")
		}
		if strings.Contains(clean, "${") {
			// Unknown variables are kept as literal text; the braces are
			// dropped so the template engine never sees an undefined token.
			notes = append(notes, "环境变量 "+key+" 中的未知变量已按字面保留")
			specEnv.Default = stripTemplateBraces(value)
			app.Env[key] = specEnv
			continue
		}
		if value != "" {
			if isTemplateEnvRef(value) {
				specEnv.Required = true
			} else {
				specEnv.Default = value
			}
		}
		app.Env[key] = specEnv
	}
	if _, ok := app.Env["TZ"]; !ok {
		app.Env["TZ"] = EnvVar{Type: "string", Default: "Asia/Shanghai"}
	}

	// Health: prefer the pasted healthcheck, but only when its probe
	// binaries exist inside the image. Derived probes use the panel's own
	// CMD-form wget / nc commands so they always pass the renderer rules.
	if service.Healthcheck != nil && len(service.Healthcheck.Test) > 1 {
		if portName := healthPortFromTest(service.Healthcheck.Test, app); portName != "" && probeBinariesAvailable(service.Healthcheck.Test) {
			health := Health{Type: ifHTTP(service.Healthcheck.Test), Port: portName, Timeout: defaultCustomHealthTimeout}
			if health.Type == "http" {
				health.Path = healthPathFromTest(service.Healthcheck.Test, app.Ports[portName].Container)
			}
			app.Health = health
		} else {
			notes = append(notes, "Compose 中的 healthcheck 依赖镜像内不存在的命令，已改为面板默认的端口探测")
		}
	}
	if app.Health.Type == "none" {
		if portName := firstShownPort(app); portName != "" {
			protocol := strings.ToLower(app.Ports[portName].Protocol)
			if protocol == "http" || protocol == "https" {
				app.Health = Health{Type: "http", Port: portName, Path: "/", Timeout: defaultCustomHealthTimeout}
			} else {
				app.Health = Health{Type: "tcp", Port: portName, Timeout: defaultCustomHealthTimeout}
			}
		}
	}

	backupPaths := make([]string, 0, len(app.Mounts))
	for name, mount := range app.Mounts {
		if mount.Type == "bind" && (strings.Contains(mount.Default, wildcardToken("APPDATA")) || mount.Create) {
			backupPaths = append(backupPaths, name)
		}
	}
	sort.Strings(backupPaths)
	app.Backup = Backup{Paths: backupPaths}

	if err := issues.err("请修正以下问题："); err != nil {
		return nil, err
	}

	template := composeTemplate(app, service, hostNetwork)
	// Pass 1: structural check (renderer schema, labels, risks).
	if _, err := ParseCompose(template); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidApp, err)
	}
	template = b.normalizeTemplatePorts(app, template)
	// Pass 2: full renderer validation; ports declared later by the panel
	// (e.g. from host_network) are appended when the renderer rejects them.
	if err := b.renderCheck(app, template); err != nil {
		if extended, ok := appendPanelPorts(template, err); ok {
			template = extended
			if err2 := b.renderCheck(app, template); err2 == nil {
				return b.finish(app, template, decodeIconSVG(spec.IconSVG), notes)
			}
		}
		return nil, err
	}
	return b.finish(app, template, decodeIconSVG(spec.IconSVG), notes)
}

// stripTemplateBraces removes the surrounding braces of ${...} references,
// leaving the variable name as plain text.
func stripTemplateBraces(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, tokenPrefix(""), ""), "}", "")
}

func isTemplateDefault(value string) bool {
	return strings.Contains(value, "${")
}

// isTemplateEnvRef reports values that still contain a variable reference
// after the whitelisted tokens were stripped; those become required variables
// without a default.
func isTemplateEnvRef(value string) bool {
	return strings.Contains(value, "${")
}

func splitImageRef(image string) (string, string) {
	ref := image
	if at := strings.Index(ref, "@"); at >= 0 {
		ref = ref[:at]
	}
	lastSlash := strings.LastIndex(ref, "/")
	if colon := strings.LastIndex(ref, ":"); colon > lastSlash {
		repo := ref[:colon]
		short := repo
		if slash := strings.LastIndex(short, "/"); slash >= 0 {
			short = short[slash+1:]
		}
		return short, ref[colon+1:]
	}
	short := ref
	if slash := strings.LastIndex(short, "/"); slash >= 0 {
		short = short[slash+1:]
	}
	return short, "latest"
}

func splitNormalizedPort(entry string) (host, container int, protocol string, ok bool) {
	value := entry
	protocol = "tcp"
	if slash := strings.LastIndex(value, "/"); slash >= 0 {
		protocol = value[slash+1:]
		value = value[:slash]
	}
	parts := strings.Split(value, ":")
	if len(parts) != 2 {
		return 0, 0, "", false
	}
	hostPort, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, "", false
	}
	containerPort, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, "", false
	}
	return hostPort, containerPort, protocol, true
}

func healthPortFromTest(test []string, app *App) string {
	names := make([]string, 0, len(app.Ports))
	for name := range app.Ports {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, token := range test {
		for _, candidate := range names {
			port := app.Ports[candidate]
			if token == ":"+strconv.Itoa(port.Container) || strings.HasSuffix(token, ":"+strconv.Itoa(port.Container)) {
				return candidate
			}
			if strings.Contains(token, fmt.Sprintf(":%d/", port.Container)) {
				return candidate
			}
		}
	}
	for _, candidate := range names {
		return candidate
	}
	return ""
}

func ifHTTP(test []string) string {
	for _, token := range test {
		if strings.HasPrefix(token, "http://") || strings.HasPrefix(token, "https://") {
			return "http"
		}
	}
	return "tcp"
}

func healthPathFromTest(test []string, containerPort int) string {
	for _, token := range test {
		trimmed := token
		switch {
		case strings.HasPrefix(trimmed, "http://"):
			trimmed = strings.TrimPrefix(trimmed, "http://")
		case strings.HasPrefix(trimmed, "https://"):
			trimmed = strings.TrimPrefix(trimmed, "https://")
		default:
			continue
		}
		slash := strings.Index(trimmed, "/")
		if slash < 0 {
			return "/"
		}
		return trimmed[slash:]
	}
	return "/"
}

// probeBinariesAvailable reports whether the probe commands of a pasted
// healthcheck (wget / curl / nc / busybox) are likely present in the image.
func probeBinariesAvailable(test []string) bool {
	if len(test) < 2 {
		return false
	}
	switch strings.ToLower(test[1]) {
	case "wget", "curl", "nc", "netcat", "busybox":
		return true
	}
	return false
}

// templateRefValue resolves a literal ${VAR} inside an env value against the
// panel ports (${PORT:web} of a matching protocol) or returns a literal default
// with ${} stripped so the go template engine never sees an unknown variable.
func templateRefValue(value string, app *App) (string, bool) {
	trimmed := strings.TrimSpace(value)
	prefix := wildcardToken("")
	if !strings.HasPrefix(trimmed, prefix) || strings.Count(trimmed, wildcardToken("")) != 1 || !strings.HasSuffix(trimmed, "}") {
		return "", false
	}
	name := trimmed[len(prefix) : len(trimmed)-1]
	if strings.HasPrefix(name, "PORT:") {
		portName := strings.TrimPrefix(name, "PORT:")
		port, ok := app.Ports[portName]
		if !ok {
			// Fall back to the first http-ish port, otherwise keep it literal.
			if candidate := firstShownPort(app); candidate != "" && (portName == "web" || portName == "http") {
				port = app.Ports[candidate]
			} else {
				return "", false
			}
		}
		return strconv.Itoa(port.Container), true
	}
	switch name {
	case "TZ":
		return "Asia/Shanghai", true
	case "HOST_UID", "HOST_GID":
		return "1000", true
	case "APPDATA", "DATA_ROOT", "STORAGE", "HOST_IP", "LAN_IP", "INSTANCE_ID", "INSTANCE_NAME", "APP_ID", "APP_VERSION":
		return "", false
	}
	return strings.ReplaceAll(trimmed, wildcardToken(""), ""), true
}

func firstShownPort(app *App) string {
	names := make([]string, 0, len(app.Ports))
	for name := range app.Ports {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		left, right := app.Ports[names[i]], app.Ports[names[j]]
		if left.Show != right.Show {
			return left.Show
		}
		return left.Container < right.Container
	})
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// composeTemplate turns the parsed service back into a panel template with
// the mandatory manager labels and the whitelisted variables.
func composeTemplate(app *App, service ComposeService, hostNetwork bool) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "# 自定义应用 %s 的部署模板（由应用中心的 Compose YAML 转换）。\n", app.Name)
	out.WriteString("# 面板会把容器名称、端口、挂载、管理标签统一下发；请勿手工修改生成结果。\n")
	out.WriteString("services:\n")
	fmt.Fprintf(&out, "  %s:\n", app.ID)
	fmt.Fprintf(&out, "    image: %s\n", service.Image)
	out.WriteString("    container_name: ${INSTANCE_NAME}\n")
	fmt.Fprintf(&out, "    restart: %s\n", service.Restart)
	if hostNetwork {
		out.WriteString("    network_mode: host\n")
	}
	if len(service.EnvOrder) > 0 {
		out.WriteString("    environment:\n")
		for _, key := range service.EnvOrder {
			spec := app.Env[key]
			switch {
			case key == "TZ":
				out.WriteString("      - TZ=${TZ}\n")
			case key == "PUID":
				out.WriteString("      - PUID=${HOST_UID}\n")
			case key == "PGID":
				out.WriteString("      - PGID=${HOST_GID}\n")
			default:
				raw, _ := stringifyDefault(spec.Default)
				fmt.Fprintf(&out, "      - %s=%s\n", key, yamlQuote(raw))
			}
		}
	}
	if len(app.Ports) > 0 {
		if hostNetwork {
			out.WriteString("    # host 网络：容器直接使用宿主端口，无需 ports 映射\n")
		} else {
			out.WriteString("    ports:\n")
			for _, name := range sortedKeys(app.Ports) {
				port := app.Ports[name]
				fmt.Fprintf(&out, "      - \"${HOST_IP}:${PORT:%s}:%d/%s\"\n", name, port.Container, normalizeProtocolName(port.Protocol))
			}
		}
	}
	if len(app.Mounts) > 0 {
		out.WriteString("    volumes:\n")
		for _, name := range sortedKeys(app.Mounts) {
			mount := app.Mounts[name]
			fmt.Fprintf(&out, "      - \"${MOUNT:%s}:%s:%s\"\n", name, mount.Target, mount.Mode)
		}
	}
	if len(service.Devices) > 0 {
		out.WriteString("    devices:\n")
		for _, device := range service.Devices {
			fmt.Fprintf(&out, "      - %s\n", yamlQuote(device))
		}
	}
	if len(service.CapAdd) > 0 {
		out.WriteString("    cap_add:\n")
		for _, capability := range service.CapAdd {
			fmt.Fprintf(&out, "      - %s\n", strings.ToUpper(strings.TrimSpace(capability)))
		}
	}
	if service.Privileged {
		out.WriteString("    privileged: true\n")
	}
	out.WriteString("    labels:\n")
	out.WriteString("      io.app-panel.managed: \"true\"\n")
	out.WriteString("      io.app-panel.instance: \"${INSTANCE_ID}\"\n")
	out.WriteString("      io.app-panel.app: \"${APP_ID}\"\n")
	out.WriteString("      io.app-panel.template-version: \"${APP_VERSION}\"\n")
	if !service.Privileged {
		out.WriteString("    security_opt:\n")
		out.WriteString("      - no-new-privileges:true\n")
	}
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
			fmt.Fprintf(&out, "      test: [\"CMD\", \"wget\", \"-q\", \"--spider\", %s]\n", yamlQuote(fmt.Sprintf("http://127.0.0.1:%d%s", port.Container, path)))
		} else {
			fmt.Fprintf(&out, "      test: [\"CMD\", \"nc\", \"-z\", \"127.0.0.1\", %s]\n", yamlQuote(strconv.Itoa(port.Container)))
		}
		out.WriteString("      interval: 30s\n")
		out.WriteString("      timeout: 10s\n")
		out.WriteString("      retries: 5\n")
		out.WriteString("      start_period: 60s\n")
	}
	return out.Bytes()
}

// undeclaredPortPattern matches the renderer error raised for a port line that
// is not described by app.yaml.
var undeclaredPortPattern = regexp.MustCompile(`端口映射 "([^"]+)" 未在 app\.yaml 中声明`)

// appendPanelPorts adds the ports named by a renderer error to the template so
// the declaration created from a pasted Compose file can not drift from the
// generated template.
func appendPanelPorts(template []byte, renderErr error) ([]byte, bool) {
	if renderErr == nil {
		return nil, false
	}
	matches := undeclaredPortPattern.FindAllStringSubmatch(renderErr.Error(), -1)
	if len(matches) == 0 {
		return nil, false
	}
	text := string(template)
	insertAt := strings.LastIndex(text, "\n    volumes:")
	if insertAt < 0 {
		insertAt = strings.LastIndex(text, "\n    labels:")
	}
	if insertAt < 0 {
		return nil, false
	}
	var extra strings.Builder
	if !strings.Contains(text, "\n    ports:") {
		extra.WriteString("\n    ports:")
	}
	for _, match := range matches {
		extra.WriteString("\n      - \"")
		extra.WriteString(match[1])
		extra.WriteString("\"")
	}
	return []byte(text[:insertAt] + extra.String() + text[insertAt:]), true
}
