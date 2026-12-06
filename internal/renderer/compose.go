package renderer

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/model"
	"gopkg.in/yaml.v3"
)

var serviceNamePattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")

type composeDocument struct {
	Version  string                    "yaml:\"version\""
	Name     string                    "yaml:\"name\""
	Services map[string]composeService "yaml:\"services\""
	Networks map[string]any            "yaml:\"networks\""
	Volumes  map[string]any            "yaml:\"volumes\""
}

type composeService struct {
	Image           string              "yaml:\"image\""
	ContainerName   string              "yaml:\"container_name\""
	Restart         string              "yaml:\"restart\""
	Environment     yaml.Node           "yaml:\"environment\""
	Ports           []string            "yaml:\"ports\""
	Volumes         []string            "yaml:\"volumes\""
	Healthcheck     *composeHealthcheck "yaml:\"healthcheck\""
	Labels          map[string]string   "yaml:\"labels\""
	NetworkMode     string              "yaml:\"network_mode\""
	Networks        map[string]any      "yaml:\"networks\""
	Privileged      bool                "yaml:\"privileged\""
	Devices         []string            "yaml:\"devices\""
	CapAdd          []string            "yaml:\"cap_add\""
	SecurityOpt     []string            "yaml:\"security_opt\""
	StopGracePeriod string              "yaml:\"stop_grace_period\""
	Logging         map[string]any      "yaml:\"logging\""
	DependsOn       map[string]any      "yaml:\"depends_on\""
	Ulimits         map[string]any      "yaml:\"ulimits\""
	User            string              "yaml:\"user\""
	WorkingDir      string              "yaml:\"working_dir\""
	Tmpfs           any                 "yaml:\"tmpfs\""
	// Command / Entrypoint / Init / Hostname / ShmSize / ReadOnly /
	// StdinOpen / Tty only change how the process starts inside the
	// container; they grant no extra host access. Built-in templates are
	// maintainer reviewed; user supplied custom compose files reject
	// command/entrypoint before they reach the renderer.
	Command    any    "yaml:\"command\""
	Entrypoint any    "yaml:\"entrypoint\""
	Init       *bool  "yaml:\"init\""
	Hostname   string "yaml:\"hostname\""
	ShmSize    any    "yaml:\"shm_size\""
	ReadOnly   bool   "yaml:\"read_only\""
	StdinOpen  bool   "yaml:\"stdin_open\""
	Tty        bool   "yaml:\"tty\""
	// Sysctls is only accepted together with a declared cap_add risk.
	Sysctls any "yaml:\"sysctls\""
}

// auxContainerNamePattern is the suffix allowed after "<INSTANCE_NAME>-" for
// the container_name of auxiliary services (databases, caches, workers) in
// multi-service templates.
var auxContainerNamePattern = regexp.MustCompile("^[a-z0-9][a-z0-9_.-]{0,40}$")

// IsAuxContainerName reports whether name is a valid container_name for an
// auxiliary service of instanceName: "<instanceName>-<suffix>".
func IsAuxContainerName(name, instanceName string) bool {
	suffix, ok := strings.CutPrefix(name, instanceName+"-")
	return ok && auxContainerNamePattern.MatchString(suffix)
}

// embedsSecret reports whether value contains one of the rendered secrets.
func embedsSecret(value string, secrets map[string]string) bool {
	for _, secret := range secrets {
		if len(secret) >= 8 && strings.Contains(value, secret) {
			return true
		}
	}
	return false
}

type composeHealthcheck struct {
	Test        yaml.Node "yaml:\"test\""
	Interval    string    "yaml:\"interval\""
	Timeout     string    "yaml:\"timeout\""
	Retries     int       "yaml:\"retries\""
	StartPeriod string    "yaml:\"start_period\""
	Disable     bool      "yaml:\"disable\""
}

// decodeCompose parses a rendered document with the strict field whitelist.
func decodeCompose(data []byte, document *composeDocument) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(document); err != nil {
		return fmt.Errorf("renderer: 生成的 compose YAML 无法解析或包含不允许的字段: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("renderer: compose 模板只能包含一个 YAML 文档")
	}
	return nil
}

// validateCompose validates a rendered or updated document. extraEnv lists
// user supplied environment variables that are not declared in app.yaml.
func validateCompose(data []byte, app *catalog.App, params Params, ports []model.PortMapping, mounts []model.MountMapping, env map[string]string, extraEnv []string) error {
	var document composeDocument
	if err := decodeCompose(data, &document); err != nil {
		return err
	}
	if err := validateComposeDocument(document, app, params, ports, mounts, env); err != nil {
		return err
	}
	return validateExtraEnvKeys(document, extraEnv)
}

func validateComposeDocument(document composeDocument, app *catalog.App, params Params, ports []model.PortMapping, mounts []model.MountMapping, env map[string]string) error {
	if len(document.Services) == 0 {
		return errors.New("renderer: compose 模板必须声明至少一个 service")
	}
	portIndex := map[string]model.PortMapping{}
	for _, port := range ports {
		portIndex[fmt.Sprintf("%d/%s", port.ContainerPort, port.Protocol)] = port
	}
	mountIndex := map[string]model.MountMapping{}
	for _, mount := range mounts {
		mountIndex[mount.Target+"|"+mount.HostPath] = mount
		if mount.Type == "volume" {
			mountIndex[mount.Target+"|"+volumeName(params.InstanceID, mount.Name)] = mount
		}
	}
	mainServices := 0
	for _, service := range document.Services {
		if service.ContainerName == params.InstanceName {
			mainServices++
		}
	}
	if mainServices != 1 {
		return fmt.Errorf("renderer: compose 模板必须恰好有 1 个主 service 的 container_name 为实例名称 %q，实际 %d 个", params.InstanceName, mainServices)
	}
	usedPorts := map[string]bool{}
	usedMounts := map[string]bool{}
	usedEnvironment := map[string]bool{}
	for _, name := range sortedKeys(document.Services) {
		if err := validateService(name, document.Services[name], app, params, portIndex, mountIndex, usedPorts, usedMounts, env, usedEnvironment, document); err != nil {
			return err
		}
	}
	for _, port := range ports {
		if !usedPorts[port.Name] {
			return fmt.Errorf("renderer: compose 模板缺少端口 %s 的映射", port.Name)
		}
	}
	for _, mount := range mounts {
		if !usedMounts[mount.Name] {
			return fmt.Errorf("renderer: compose 模板缺少挂载 %s", mount.Name)
		}
	}
	for key, value := range env {
		if satisfiedEnv(app, params, document, usedEnvironment, key, value) {
			continue
		}
		return fmt.Errorf("renderer: compose 模板缺少环境变量 %s", key)
	}
	return nil
}

// satisfiedEnv reports whether a rendered variable is accounted for: it is
// written by a service (rendered placeholder or literal), it is a declared
// optional variable, the template references ${ENV:<key>}, the user overrode
// it (rewritten into the main service by applyExtras), or it renders empty.
func satisfiedEnv(app *catalog.App, params Params, document composeDocument, used map[string]bool, key, value string) bool {
	if used[key] || declaredServiceVariable(document, key) {
		return true
	}
	spec, declared := app.Env[key]
	if !declared {
		// Extra variables are appended by applyExtras.
		return true
	}
	if !spec.Required {
		return true
	}
	if _, overridden := params.Env[key]; overridden {
		return true
	}
	if _, referenced := params.EnvRefs[key]; referenced {
		return true
	}
	return value == ""
}

// declaredServiceVariable reports whether at least one service fixes the
// value of this variable itself (a template literal, e.g. WEBUI_PORT="8080").
// Such literals have always been accepted by the renderer for declared
// variables; only undeclared variables are rejected as injections.
func declaredServiceVariable(document composeDocument, key string) bool {
	for _, service := range document.Services {
		entries, err := parseEnvironment(service.Environment)
		if err != nil {
			continue
		}
		if value, ok := entries[key]; ok && value != "" {
			return true
		}
	}
	return false
}

// validateExtraEnvKeys makes sure user appended environment variables were
// actually written into at least one service.
func validateExtraEnvKeys(document composeDocument, extraEnv []string) error {
	present := map[string]bool{}
	for _, service := range document.Services {
		entries, err := parseEnvironment(service.Environment)
		if err != nil {
			continue
		}
		for key := range entries {
			present[key] = true
		}
	}
	for _, key := range extraEnv {
		if !present[key] {
			return fmt.Errorf("renderer: 自定义环境变量 %s 未写入 service environment", key)
		}
	}
	return nil
}

// validateSecretKeys enforces that secret variables are only injected as
// ${SECRET:<name>} values: a template that references a secret elsewhere
// would print the plaintext secret into every occurrence. Generated custom
// app templates write each secret once; maintainer reviewed built-in
// templates may hand the same secret to several services or embed it in a
// composite value (for example a database URL). Every occurrence is still
// redacted from task logs.
func validateSecretKeys(app *catalog.App, params Params, reference []byte, services int) error {
	if !app.IsCustom() {
		return nil
	}
	if services < 1 {
		services = 1
	}
	for _, name := range declaredSecretOrder(app) {
		if params.Secrets[name] == "" {
			continue
		}
		var occurrences int
		for _, entry := range secretReferencePattern.FindAllStringSubmatch(string(reference), -1) {
			if entry[1] == name {
				occurrences++
			}
		}
		if occurrences > services {
			return fmt.Errorf("renderer: 模板多次引用密钥 %s，每个 service 最多写入一次", name)
		}
	}
	return nil
}

func validateService(name string, service composeService, app *catalog.App, params Params, portIndex map[string]model.PortMapping, mountIndex map[string]model.MountMapping, usedPorts, usedMounts map[string]bool, env map[string]string, usedEnvironment map[string]bool, document composeDocument) error {
	if !serviceNamePattern.MatchString(name) {
		return fmt.Errorf("renderer: service 名称 %q 不合法", name)
	}
	if strings.TrimSpace(service.Image) == "" {
		return fmt.Errorf("renderer: service %s 缺少 image", name)
	}
	isMain := service.ContainerName == params.InstanceName
	if !isMain && !IsAuxContainerName(service.ContainerName, params.InstanceName) {
		return fmt.Errorf("renderer: service %s 的 container_name %q 必须是实例名称 %q 或 %q-<后缀>", name, service.ContainerName, params.InstanceName, params.InstanceName)
	}
	if err := validateRestart(service.Restart); err != nil {
		return fmt.Errorf("renderer: service %s: %w", name, err)
	}
	entries, err := parseEnvironment(service.Environment)
	if err != nil {
		return fmt.Errorf("renderer: service %s 的 environment 无效: %w", name, err)
	}
	for key, value := range entries {
		if !isMain {
			// Auxiliary services (databases, caches, workers) take values
			// fixed by the maintainer reviewed template, for example a
			// worker listening on its own PORT. User overrides only ever
			// apply to the main service.
			continue
		}
		expected, ok := env[key]
		if !ok {
			if value != "" && !app.IsCustom() && embedsSecret(value, params.Secrets) {
				// Built-in templates are maintainer reviewed: the main
				// service may carry a composite value built around a
				// generated secret, e.g.
				// DATABASE_URL=postgres://u:${SECRET:DB_PASSWORD}@db/x.
				// Plain undeclared literals are still rejected as
				// injections.
				continue
			}
			if value != "" {
				return fmt.Errorf("renderer: 模板注入了未声明的环境变量 %s", key)
			}
			// A valueless KEY= line left by a ${ENV:<key>} placeholder.
			continue
		}
		if value != expected {
			if referenced, ok := params.EnvRefs[key]; ok && referenced == "" && value == "" {
				// Overridden declared variables are rewritten with the
				// overridden value by applyExtras.
				continue
			}
			if _, overridden := params.Env[key]; overridden && !app.Env[key].Secret {
				// Overridden declared variables are rewritten with the
				// overridden value by applyExtras.
				continue
			}
			return fmt.Errorf("renderer: 环境变量 %s 的值与渲染计划不一致，禁止在模板中硬编码", key)
		}
		usedEnvironment[key] = true
	}
	if err := validateServicePorts(service.Ports, params, portIndex, usedPorts); err != nil {
		return fmt.Errorf("renderer: service %s: %w", name, err)
	}
	if err := validateServiceVolumes(service.Volumes, mountIndex, usedMounts, document); err != nil {
		return fmt.Errorf("renderer: service %s: %w", name, err)
	}
	if service.Healthcheck != nil {
		if err := validateHealthcheck(service.Healthcheck); err != nil {
			return fmt.Errorf("renderer: service %s: %w", name, err)
		}
	}
	if err := validateLabels(service.Labels, app, params); err != nil {
		return fmt.Errorf("renderer: service %s: %w", name, err)
	}
	for _, option := range service.SecurityOpt {
		normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(option)), " ", "")
		if normalized != "no-new-privileges:true" && normalized != "no-new-privileges" {
			return fmt.Errorf("renderer: service %s 使用了不允许的 security_opt %q", name, option)
		}
	}
	if service.StopGracePeriod != "" {
		if _, err := time.ParseDuration(service.StopGracePeriod); err != nil {
			return fmt.Errorf("renderer: service %s 的 stop_grace_period %q 不是合法时长", name, service.StopGracePeriod)
		}
	}
	for network := range service.Networks {
		if _, ok := document.Networks[network]; !ok {
			return fmt.Errorf("renderer: service %s 引用了未声明的网络 %s", name, network)
		}
	}
	if err := validateRisks(name, service, app); err != nil {
		return err
	}
	return nil
}

// parseEnvironment decodes an environment mapping or KEY=VALUE list.
//
// Sequence entries are read from their raw scalar text rather than from
// yaml.Node.Value: yaml.v3 does not strip quotes inside block sequence items
// when the sequence node is decoded as a field, so `KEY="value"` must be
// unquoted explicitly to compare equal to the rendered plan value.
func parseEnvironment(node yaml.Node) (map[string]string, error) {
	entries := map[string]string{}
	switch {
	case node.Kind == 0:
		return entries, nil
	case node.Kind == yaml.ScalarNode && node.Tag == "!!null":
		return entries, nil
	case node.Kind == yaml.MappingNode:
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := strings.TrimSpace(node.Content[index].Value)
			if key == "" {
				return nil, errors.New("环境变量名为空")
			}
			var raw any
			if err := node.Content[index+1].Decode(&raw); err != nil {
				return nil, fmt.Errorf("环境变量 %s 的值无效: %w", key, err)
			}
			value := fmt.Sprint(raw)
			if raw == nil {
				value = ""
			}
			entries[key] = unquoteScalar(value)
		}
	case node.Kind == yaml.SequenceNode:
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode {
				return nil, errors.New("environment 列表只能包含 KEY=VALUE 字符串")
			}
			key, value, ok := strings.Cut(item.Value, "=")
			if !ok {
				return nil, fmt.Errorf("environment 项 %q 缺少 =", item.Value)
			}
			key = strings.TrimSpace(key)
			if key == "" {
				return nil, errors.New("环境变量名为空")
			}
			entries[key] = unquoteScalar(value)
		}
	default:
		return nil, errors.New("environment 必须是映射或 KEY=VALUE 列表")
	}
	return entries, nil
}

// unquoteScalar removes one matching pair of surrounding single or double
// quotes, matching the YAML flow-scalar rules for environment values.
func unquoteScalar(value string) string {
	if len(value) >= 2 {
		if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
			inner := value[1 : len(value)-1]
			if value[0] == '"' {
				return inner
			}
			return strings.ReplaceAll(inner, "''", "'")
		}
	}
	return value
}

func validateServicePorts(entries []string, params Params, portIndex map[string]model.PortMapping, used map[string]bool) error {
	for _, entry := range entries {
		ip, hostPort, containerPort, protocol, err := parsePortEntry(entry)
		if err != nil {
			return err
		}
		if ip == "" {
			if !isWildcardIP(params.HostIP) {
				return fmt.Errorf("端口映射 %q 必须显式绑定 IP %s", entry, params.HostIP)
			}
		} else if parsed := net.ParseIP(ip); parsed == nil || !parsed.Equal(net.ParseIP(params.HostIP)) {
			return fmt.Errorf("端口映射 %q 的绑定 IP 与部署参数 %s 不一致", entry, params.HostIP)
		}
		key := fmt.Sprintf("%d/%s", containerPort, protocol)
		mapping, ok := portIndex[key]
		if !ok {
			return fmt.Errorf("端口映射 %q 未在 app.yaml 中声明", entry)
		}
		if hostPort != mapping.HostPort {
			return fmt.Errorf("端口映射 %q 的宿主端口与渲染计划 %d 不一致", entry, mapping.HostPort)
		}
		used[mapping.Name] = true
	}
	return nil
}

func parsePortEntry(entry string) (string, int, int, string, error) {
	value := strings.TrimSpace(entry)
	if value == "" {
		return "", 0, 0, "", errors.New("端口映射为空")
	}
	protocol := "tcp"
	if slash := strings.LastIndex(value, "/"); slash >= 0 {
		protocol = strings.ToLower(strings.TrimSpace(value[slash+1:]))
		value = value[:slash]
	}
	if protocol != "tcp" && protocol != "udp" {
		return "", 0, 0, "", fmt.Errorf("端口映射 %q 的协议 %q 不受支持", entry, protocol)
	}
	if strings.Contains(value, "[") {
		return "", 0, 0, "", fmt.Errorf("端口映射 %q 暂不支持 IPv6 地址", entry)
	}
	parts := strings.Split(value, ":")
	var ip, hostRaw, containerRaw string
	switch len(parts) {
	case 3:
		ip, hostRaw, containerRaw = parts[0], parts[1], parts[2]
	case 2:
		hostRaw, containerRaw = parts[0], parts[1]
	default:
		return "", 0, 0, "", fmt.Errorf("端口映射 %q 必须包含宿主端口和容器端口", entry)
	}
	hostPort, err := strconv.Atoi(strings.TrimSpace(hostRaw))
	if err != nil || hostPort < 1 || hostPort > 65535 {
		return "", 0, 0, "", fmt.Errorf("端口映射 %q 的宿主端口不合法", entry)
	}
	containerPort, err := strconv.Atoi(strings.TrimSpace(containerRaw))
	if err != nil || containerPort < 1 || containerPort > 65535 {
		return "", 0, 0, "", fmt.Errorf("端口映射 %q 的容器端口不合法", entry)
	}
	return strings.TrimSpace(ip), hostPort, containerPort, protocol, nil
}

func validateServiceVolumes(entries []string, mountIndex map[string]model.MountMapping, used map[string]bool, document composeDocument) error {
	for _, entry := range entries {
		source, target, mode, err := parseVolumeEntry(entry)
		if err != nil {
			return err
		}
		mapping, ok := mountIndex[target+"|"+source]
		if !ok {
			return fmt.Errorf("挂载 %q 未在 app.yaml 中声明或与渲染结果不一致", entry)
		}
		if mapping.Mode != mode {
			return fmt.Errorf("挂载 %q 的读写模式应为 %s", entry, mapping.Mode)
		}
		if mapping.Type == "volume" {
			if _, ok := document.Volumes[source]; !ok {
				return fmt.Errorf("命名卷 %s 未在顶层 volumes 中声明", source)
			}
		}
		used[mapping.Name] = true
	}
	return nil
}

func parseVolumeEntry(entry string) (string, string, string, error) {
	value := strings.TrimSpace(entry)
	if value == "" {
		return "", "", "", errors.New("挂载为空")
	}
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return "", "", "", fmt.Errorf("挂载 %q 必须使用 source:target[:mode] 形式", entry)
	}
	source := strings.TrimSpace(parts[0])
	target := strings.TrimSpace(parts[1])
	mode := "rw"
	if len(parts) == 3 {
		mode = strings.TrimSpace(parts[2])
	}
	if source == "" || target == "" {
		return "", "", "", fmt.Errorf("挂载 %q 的 source/target 不能为空", entry)
	}
	if !strings.HasPrefix(target, "/") {
		return "", "", "", fmt.Errorf("挂载 %q 的容器路径必须是绝对路径", entry)
	}
	if mode != "rw" && mode != "ro" {
		return "", "", "", fmt.Errorf("挂载 %q 的模式 %q 不受支持", entry, mode)
	}
	return source, target, mode, nil
}

func validateLabels(labels map[string]string, app *catalog.App, params Params) error {
	required := map[string]string{
		"io.app-panel.managed":          "true",
		"io.app-panel.instance":         params.InstanceID,
		"io.app-panel.app":              app.ID,
		"io.app-panel.template-version": app.Version,
	}
	for key, want := range required {
		got, ok := labels[key]
		if !ok || got != want {
			return fmt.Errorf("缺少管理器标签 %s=%s", key, want)
		}
	}
	for key := range labels {
		if !strings.HasPrefix(key, "io.app-panel.") {
			return fmt.Errorf("不允许的容器标签 %q", key)
		}
	}
	return nil
}

func validateRisks(name string, service composeService, app *catalog.App) error {
	hasRisk := func(id string) bool {
		for _, risk := range app.Risks {
			if risk.ID == id {
				return true
			}
		}
		return false
	}
	if service.Privileged && !hasRisk("privileged") {
		return fmt.Errorf("renderer: service %s 使用了 privileged 但应用未声明该风险", name)
	}
	if len(service.Devices) > 0 && !hasRisk("devices") {
		return fmt.Errorf("renderer: service %s 挂载了 devices 但应用未声明该风险", name)
	}
	if len(service.CapAdd) > 0 && !hasRisk("cap_add") {
		return fmt.Errorf("renderer: service %s 使用了 cap_add 但应用未声明该风险", name)
	}
	if service.Sysctls != nil && !hasRisk("cap_add") {
		return fmt.Errorf("renderer: service %s 使用了 sysctls 但应用未声明 cap_add 风险", name)
	}
	if strings.EqualFold(strings.TrimSpace(service.NetworkMode), "host") && !hasRisk("host_network") {
		return fmt.Errorf("renderer: service %s 使用了 host network 但应用未声明该风险", name)
	}
	for _, volume := range service.Volumes {
		source, _, _, err := parseVolumeEntry(volume)
		if err != nil {
			continue
		}
		if isDockerSocketPath(source) && !hasRisk("docker_socket") {
			return fmt.Errorf("renderer: service %s 挂载了 Docker socket 但应用未声明该风险", name)
		}
	}
	return nil
}

func validateHealthcheck(healthcheck *composeHealthcheck) error {
	test, err := parseHealthcheckTest(healthcheck.Test)
	if err != nil {
		return err
	}
	if len(test) == 0 {
		return errors.New("healthcheck.test 不能为空")
	}
	switch strings.ToUpper(strings.TrimSpace(test[0])) {
	case "NONE", "CMD":
	case "CMD-SHELL":
		return errors.New("禁止使用 CMD-SHELL 健康检查")
	default:
		return fmt.Errorf("healthcheck.test 的第一个元素必须是 CMD、CMD-SHELL 或 NONE，实际为 %q", test[0])
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{"interval", healthcheck.Interval},
		{"timeout", healthcheck.Timeout},
		{"start_period", healthcheck.StartPeriod},
	} {
		if strings.TrimSpace(field.value) == "" {
			continue
		}
		if _, err := time.ParseDuration(field.value); err != nil {
			return fmt.Errorf("healthcheck.%s %q 不是合法时长", field.name, field.value)
		}
	}
	if healthcheck.Retries < 0 {
		return errors.New("healthcheck.retries 不能为负数")
	}
	return nil
}

func parseHealthcheckTest(node yaml.Node) ([]string, error) {
	switch node.Kind {
	case yaml.SequenceNode:
		var test []string
		if err := node.Decode(&test); err != nil {
			return nil, fmt.Errorf("healthcheck.test 必须是字符串数组: %w", err)
		}
		return test, nil
	case yaml.ScalarNode:
		var test string
		if err := node.Decode(&test); err != nil {
			return nil, fmt.Errorf("healthcheck.test 必须是字符串: %w", err)
		}
		return []string{test}, nil
	default:
		return nil, errors.New("healthcheck.test 必须是字符串或字符串数组")
	}
}

func validateRestart(value string) error {
	switch value {
	case "", "no", "always", "unless-stopped":
		return nil
	}
	if strings.HasPrefix(value, "on-failure") {
		parts := strings.SplitN(value, ":", 2)
		if len(parts) == 1 {
			return nil
		}
		if _, err := strconv.Atoi(parts[1]); err != nil {
			return fmt.Errorf("restart %q 的重试次数不合法", value)
		}
		return nil
	}
	return fmt.Errorf("restart %q 不受支持", value)
}

func isWildcardIP(value string) bool {
	ip := net.ParseIP(strings.TrimSpace(value))
	return ip != nil && ip.IsUnspecified()
}
