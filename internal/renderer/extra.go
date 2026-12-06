package renderer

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
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/model"
	"gopkg.in/yaml.v3"
)

// ExtraPort is one user defined port mapping that is not declared in
// app.yaml. HostPort is the host port; ContainerPort is the port inside the
// container; Protocol is tcp (default) or udp.
type ExtraPort struct {
	HostPort      int
	ContainerPort int
	Protocol      string
	Name          string
}

// ExtraMount is one user defined bind mount that is not declared in
// app.yaml. HostPath is a host absolute path (path variables are expanded
// like declared mounts); Target is the container path; Mode is rw or ro.
type ExtraMount struct {
	HostPath string
	Target   string
	Mode     string
	Name     string
}

var (
	envNamePattern        = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")
	extraMountNamePattern = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,47}$")
	// reservedInstanceEnv are injected by the panel itself (labels, .env, the
	// wizard). User environment variables may never shadow them.
	reservedInstanceEnv = []string{
		"PATH", "HOME", "HOSTNAME",
		"COMPOSE_PROJECT_NAME", "COMPOSE_FILE", "COMPOSE_PROFILES", "COMPOSE_PATH_SEPARATOR",
		"COMPOSE_VERSION", "COMPOSE_PROJECT_NAME_HASH", "COMPOSE_CONVERT_WINDOWS_PATHS",
		"INSTANCE_ID", "PANEL_COMPOSE_BIN",
	}
)

// ValidateEnvName reports whether name is a legal environment variable name.
// Empty names, names starting with a digit and names containing anything but
// [A-Za-z0-9_] are rejected; names longer than 128 characters are rejected too.
func ValidateEnvName(name string) error {
	if !envNamePattern.MatchString(name) {
		return fmt.Errorf("renderer: 环境变量名 %q 不合法，必须匹配 ^[A-Za-z_][A-Za-z0-9_]*$", name)
	}
	for _, reserved := range reservedInstanceEnv {
		if name == reserved {
			return fmt.Errorf("renderer: 环境变量 %s 由面板保留，不能自定义", name)
		}
	}
	return nil
}

// ValidateEnvValue rejects values containing NUL, CR or LF.
func ValidateEnvValue(name, value string) error {
	return validateEnvValue(name, value, "")
}

// applyExtras injects the user supplied extra ports, extra mounts and extra
// environment variables into the rendered compose document through a YAML
// node round trip (never string concatenation) and re-validates the result
// with the same strict checks used for templates.
func applyExtras(rendered []byte, document composeDocument, app *catalog.App, params Params, ports []model.PortMapping, mounts []model.MountMapping, env map[string]string, secretKeys []string) ([]byte, []model.PortMapping, []model.MountMapping, map[string]string, []string, error) {
	if len(params.ExtraPorts) == 0 && len(params.ExtraMounts) == 0 && len(params.ExtraEnv) == 0 && len(params.EnvRefs) == 0 && len(params.Env) == 0 {
		return rendered, ports, mounts, env, secretKeys, nil
	}
	var root yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(rendered))
	decoder.KnownFields(true)
	if err := decoder.Decode(&root); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 无法解析生成的 compose YAML: %w", err)
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil, nil, nil, nil, nil, errors.New("renderer: 生成的 compose YAML 结构不受支持")
	}
	services := mappingValue(root.Content[0], "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return nil, nil, nil, nil, nil, errors.New("renderer: 生成的 compose YAML 缺少 services")
	}
	main := mainServiceNode(services, params.InstanceName)
	if main == nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 找不到实例 %s 的主 service", params.InstanceName)
	}

	ports = append([]model.PortMapping(nil), ports...)
	mounts = append([]model.MountMapping(nil), mounts...)
	env = copyStringMap(env)
	secretKeys = append([]string(nil), secretKeys...)

	// Extra ports: bind the same hostIp as the declared ports.
	for _, extra := range params.ExtraPorts {
		protocol := normalizeProtocol(extra.Protocol)
		if protocol == "" {
			protocol = "tcp"
		}
		name := extraPortName(extra, ports)
		mapping := model.PortMapping{
			Name:          name,
			HostPort:      extra.HostPort,
			ContainerPort: extra.ContainerPort,
			Protocol:      protocol,
			BindIP:        params.HostIP,
			URL:           buildExtraURL(extra, protocol, params.HostIP),
		}
		ensureKeyedSequence(main, "ports")
		list := mappingValue(main, "ports")
		list.Style = yaml.FlowStyle
		list.Content = append(list.Content, quotedNode(fmt.Sprintf("%s:%d:%d/%s", params.HostIP, extra.HostPort, extra.ContainerPort, protocol)))
		ports = append(ports, mapping)
	}

	// Extra mounts: bind paths, validated and created by the caller.
	for _, extra := range params.ExtraMounts {
		target := strings.TrimSpace(extra.Target)
		mode := strings.TrimSpace(extra.Mode)
		name := extraMountName(extra, mounts)
		mapping := model.MountMapping{
			Name:     name,
			Type:     "bind",
			HostPath: strings.TrimSpace(extra.HostPath),
			Target:   target,
			Mode:     mode,
		}
		ensureKeyedSequence(main, "volumes")
		list := mappingValue(main, "volumes")
		list.Style = yaml.FlowStyle
		list.Content = append(list.Content, quotedNode(fmt.Sprintf("%s:%s:%s", mapping.HostPath, target, mode)))
		mounts = append(mounts, mapping)
	}

	// Declared variables referenced through ${ENV:<key>} and declared variables
	// the user overrides are written to the main service environment with the
	// rendered value, so a template literal (for example WEBUI_PORT=8080) can
	// never disagree with the plan.
	rewrite := map[string]bool{}
	for key := range params.EnvRefs {
		rewrite[key] = true
	}
	for key := range params.Env {
		if spec, ok := app.Env[key]; ok && !spec.Secret {
			rewrite[key] = true
		}
	}
	if len(rewrite) > 0 {
		entries, err := mainEnvironment(main)
		if err != nil {
			return nil, nil, nil, nil, nil, err
		}
		for key := range rewrite {
			if value, ok := env[key]; ok {
				entries[key] = value
			}
		}
		for _, key := range sortedKeys(params.EnvRefs) {
			value, ok := env[key]
			if !ok || value == "" {
				return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 环境变量 %s 的值为空，模板变量 ${ENV:%s} 需要非空值", key, key)
			}
			entries[key] = value
		}
		applyEnvironment(main, entries, declaredEnvOrder(app, nil))
	}

	// Extra environment variables: converted to the keyed sequence form the
	// templates use (KEY=value) and checked like every other entry.
	extraEntries, err := mainEnvironment(main)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	extraKeys := make([]string, 0, len(params.ExtraEnv))
	for _, key := range sortedKeys(params.ExtraEnv) {
		if err := ValidateEnvName(key); err != nil {
			return nil, nil, nil, nil, nil, err
		}
		value := params.ExtraEnv[key]
		if err := ValidateEnvValue(key, value); err != nil {
			return nil, nil, nil, nil, nil, err
		}
		if _, ok := app.Env[key]; ok {
			continue
		}
		if _, ok := env[key]; ok {
			return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 环境变量 %s 重复定义", key)
		}
		if _, ok := extraEntries[key]; ok {
			return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 环境变量 %s 重复定义", key)
		}
		extraEntries[key] = value
		extraKeys = append(extraKeys, key)
		env[key] = value
	}
	if len(extraKeys) > 0 {
		applyEnvironment(main, extraEntries, extraEnvOrder(app, params.ExtraEnv))
	}

	var out bytes.Buffer
	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)
	if err := encoder.Encode(&root); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 编码 compose YAML 失败: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 编码 compose YAML 失败: %w", err)
	}
	updated := out.Bytes()
	document = composeDocument{}
	decoder = yaml.NewDecoder(bytes.NewReader(updated))
	decoder.KnownFields(true)
	if err := decoder.Decode(&document); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("renderer: 生成的 compose YAML 无法解析: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, nil, nil, nil, nil, errors.New("renderer: compose 模板只能包含一个 YAML 文档")
	}
	if err := validateCompose(updated, app, params, ports, mounts, env, secretKeys); err != nil {
		return nil, nil, nil, nil, nil, err
	}
	return updated, ports, mounts, env, secretKeys, nil
}

// mainServiceNode returns the service whose container_name equals the
// instance name (templates may name the service after the app instead).
func mainServiceNode(services *yaml.Node, instanceName string) *yaml.Node {
	var fallback *yaml.Node
	var first *yaml.Node
	for index := 0; index+1 < len(services.Content); index += 2 {
		value := services.Content[index+1]
		if first == nil {
			first = value
		}
		if services.Content[index].Value == instanceName {
			return value
		}
		if value.Kind == yaml.MappingNode && mappingValue(value, "container_name") != nil {
			if name := strings.TrimSpace(mappingValue(value, "container_name").Value); name == instanceName {
				fallback = value
			}
		}
	}
	if fallback != nil {
		return fallback
	}
	if first != nil && first.Kind == yaml.MappingNode {
		return first
	}
	return nil
}

func extraPortName(extra ExtraPort, existing []model.PortMapping) string {
	if name := strings.TrimSpace(extra.Name); name != "" {
		return name
	}
	base := fmt.Sprintf("extra-%d", extra.HostPort)
	name := base
	for index := 2; portNameTaken(name, existing); index++ {
		name = fmt.Sprintf("%s-%d", base, index)
	}
	return name
}

func portNameTaken(name string, existing []model.PortMapping) bool {
	for _, port := range existing {
		if port.Name == name {
			return true
		}
	}
	return false
}

func extraMountName(extra ExtraMount, existing []model.MountMapping) string {
	slug := slugify(extra.Target)
	if slug == "" {
		slug = "mount"
	}
	base := strings.TrimPrefix("extra-"+slug, "extra-")
	if len(base) > 40 {
		base = base[:40]
	}
	name := "extra-" + base
	for index := 2; mountNameTaken(name, existing); index++ {
		name = fmt.Sprintf("extra-%s-%d", base, index)
	}
	return name
}

func mountNameTaken(name string, existing []model.MountMapping) bool {
	for _, mount := range existing {
		if mount.Name == name {
			return true
		}
	}
	return false
}

func slugify(value string) string {
	var out strings.Builder
	lastDash := false
	for _, char := range strings.ToLower(value) {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			out.WriteRune(char)
			lastDash = false
		default:
			if !lastDash && out.Len() > 0 {
				out.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(out.String(), "-")
}

func buildExtraURL(extra ExtraPort, protocol, hostIP string) string {
	if protocol != "tcp" {
		return ""
	}
	host := hostIP
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s:%d/", host, extra.HostPort)
}

func extraEnvOrder(app *catalog.App, extra map[string]string) []string {
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// declaredEnvOrder lists every rendered declared variable in app.yaml order
// and appends the extra variable names, so rewrites keep a stable layout.
func declaredEnvOrder(app *catalog.App, extra map[string]string) []string {
	order := make([]string, 0, len(app.Env)+len(extra))
	for _, name := range sortedKeys(app.Env) {
		order = append(order, name)
	}
	keys := make([]string, 0, len(extra))
	for key := range extra {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return append(order, keys...)
}

// applyEnvironment rewrites the environment node as a flow-style sequence of
// KEY=value scalars, keeping the order of keys and appending new keys.
// ensureEnvironmentKeys appends the missing keys to a service environment
// (used when a declared variable referenced by ${ENV:<key>} was never written
// literally by the template).
func ensureEnvironmentKeys(service *yaml.Node, entries map[string]string) {
	list, err := parseEnvironment(*mappingValue(service, "environment"))
	if err != nil {
		return
	}
	for key, value := range entries {
		if _, ok := list[key]; !ok {
			list[key] = value
		}
	}
	order := make([]string, 0, len(list))
	for key := range list {
		order = append(order, key)
	}
	applyEnvironment(service, list, order)
}

// mainEnvironment returns the parsed environment of the main service,
// creating an empty sequence when the template has none.
func mainEnvironment(service *yaml.Node) (map[string]string, error) {
	ensureKeyedSequence(service, "environment")
	entries, err := parseEnvironment(*mappingValue(service, "environment"))
	if err != nil {
		return nil, fmt.Errorf("renderer: 主 service 的 environment 无效: %w", err)
	}
	return entries, nil
}

func applyEnvironment(service *yaml.Node, entries map[string]string, order []string) {
	keys := make([]string, 0, len(entries))
	seen := map[string]bool{}
	for _, key := range order {
		if _, ok := entries[key]; ok && !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	rest := make([]string, 0, len(entries))
	for key := range entries {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	keys = append(keys, rest...)
	list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, key := range keys {
		list.Content = append(list.Content, scalarNode(key+"="+entries[key]))
	}
	setMappingValue(service, "environment", list)
}

// quotedNode keeps the double quoted style the shipped templates use for
// port and volume entries ("host:container"), matching the renderer contract.
func quotedNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle}
}

func scalarNode(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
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

// ensureKeyedSequence makes sure the service has a sequence node for key. A
// missing key is created; a null value is replaced by an empty sequence; a
// mapping node is converted to the KEY=value sequence form.
func ensureKeyedSequence(service *yaml.Node, key string) {
	value := mappingValue(service, key)
	if value == nil {
		setMappingValue(service, key, &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
		return
	}
	switch {
	case value.Kind == yaml.ScalarNode && value.Tag == "!!null":
		replaceNode(service, key, &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
	case value.Kind == yaml.MappingNode && key == "environment":
		entries, err := parseEnvironment(*value)
		if err != nil {
			return
		}
		order := make([]string, 0, len(entries))
		for index := 0; index+1 < len(value.Content); index += 2 {
			order = append(order, value.Content[index].Value)
		}
		applyEnvironment(service, entries, order)
	}
}

func replaceNode(mapping *yaml.Node, key string, value *yaml.Node) {
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			mapping.Content[index+1] = value
			return
		}
	}
}

// setMappingValue upserts key in a mapping node, keeping the existing order.
func setMappingValue(mapping *yaml.Node, key string, value *yaml.Node) {
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			mapping.Content[index+1] = value
			return
		}
	}
	mapping.Content = append(mapping.Content, scalarNode(key), value)
}

// validateExtraMount validates the container target, host path and mode of a
// user supplied extra mount before rendering. System directories, relative
// paths and target collisions are rejected.
func validateExtraMount(mount ExtraMount, params Params, declared []model.MountMapping) (ExtraMount, error) {
	name := strings.TrimSpace(mount.Name)
	if name != "" && !extraMountNamePattern.MatchString(name) {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载名称 %q 不合法，只能包含小写字母、数字、横线或下划线", name)
	}
	target := strings.TrimSpace(mount.Target)
	if target == "" {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 缺少容器内路径", displayName(name))
	}
	if !strings.HasPrefix(target, "/") {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 的容器内路径必须是绝对路径: %q", displayName(name), target)
	}
	if target == "/" || strings.Contains(target, "..") || strings.ContainsAny(target, ":\"\x00\n\r\t ") {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 的容器内路径不合法: %q", displayName(name), target)
	}
	cleaned := strings.TrimRight(target, "/")
	if cleaned == "" {
		cleaned = "/"
	}
	for _, declaredMount := range declared {
		if declaredMount.Target == cleaned {
			return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 的容器内路径 %s 已被应用声明占用，请换一个目录", displayName(name), cleaned)
		}
	}
	mode := strings.ToLower(strings.TrimSpace(mount.Mode))
	if mode == "" {
		mode = "rw"
	}
	if mode != "rw" && mode != "ro" {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 的读写模式 %q 不受支持（仅 rw / ro）", displayName(name), mount.Mode)
	}
	hostPath := strings.TrimSpace(mount.HostPath)
	if hostPath == "" {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 缺少宿主机路径", displayName(name))
	}
	if isDockerSocketPath(hostPath) {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 不允许挂载 Docker socket", displayName(name))
	}
	expanded, err := hostfs.ExpandPath(hostPath, hostfs.PathVars{
		AppData:     hostfs.AppDataPath(params.DataRoot),
		DataRoot:    params.DataRoot,
		StorageRoot: params.StorageRoot,
	})
	if err != nil {
		return ExtraMount{}, fmt.Errorf("renderer: 额外挂载 %s 的宿主路径无效: %w", displayName(name), err)
	}
	return ExtraMount{Name: name, HostPath: expanded, Target: cleaned, Mode: mode}, nil
}

func validateExtraPort(port ExtraPort) (ExtraPort, error) {
	name := strings.TrimSpace(port.Name)
	if name != "" && !serviceNamePattern.MatchString(name) {
		return ExtraPort{}, fmt.Errorf("renderer: 额外端口名称 %q 不合法", name)
	}
	if port.HostPort < 1 || port.HostPort > 65535 {
		return ExtraPort{}, fmt.Errorf("renderer: 额外端口 %s 的宿主端口 %d 不合法（1-65535）", displayName(name), port.HostPort)
	}
	if port.ContainerPort < 1 || port.ContainerPort > 65535 {
		return ExtraPort{}, fmt.Errorf("renderer: 额外端口 %s 的容器端口 %d 不合法（1-65535）", displayName(name), port.ContainerPort)
	}
	protocol := normalizeProtocol(port.Protocol)
	if protocol == "" {
		protocol = "tcp"
	}
	if protocol != "tcp" && protocol != "udp" {
		return ExtraPort{}, fmt.Errorf("renderer: 额外端口 %s 的协议 %q 不受支持（仅 tcp / udp）", displayName(name), port.Protocol)
	}
	return ExtraPort{Name: name, HostPort: port.HostPort, ContainerPort: port.ContainerPort, Protocol: protocol}, nil
}

func displayName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "（未命名）"
	}
	return name
}

// ValidateExtraPorts validates the user supplied port mappings against each
// other, against the declared ports and against the host IP.
func ValidateExtraPorts(extras []ExtraPort, declared []model.PortMapping, hostIP string) ([]ExtraPort, error) {
	out := make([]ExtraPort, 0, len(extras))
	type key struct {
		port     int
		protocol string
	}
	usedHost := map[key]bool{}
	for _, port := range declared {
		usedHost[key{port.HostPort, normalizeProtocol(port.Protocol)}] = true
	}
	for _, raw := range extras {
		port, err := validateExtraPort(raw)
		if err != nil {
			return nil, err
		}
		hostKey := key{port.HostPort, port.Protocol}
		if usedHost[hostKey] {
			return nil, fmt.Errorf("renderer: 额外端口 %s 的宿主端口 %d/%s 与已有端口冲突", displayName(port.Name), port.HostPort, port.Protocol)
		}
		usedHost[hostKey] = true
		out = append(out, port)
	}
	return out, nil
}

// ValidateExtraMounts validates the user supplied bind mounts against the
// declared mounts (container target collisions) and the host path rules.
func ValidateExtraMounts(extras []ExtraMount, params Params, declared []model.MountMapping) ([]ExtraMount, error) {
	out := make([]ExtraMount, 0, len(extras))
	seenTarget := map[string]bool{}
	for _, raw := range extras {
		mount, err := validateExtraMount(raw, params, declared)
		if err != nil {
			return nil, err
		}
		if seenTarget[mount.Target] {
			return nil, fmt.Errorf("renderer: 额外挂载的容器内路径 %s 重复", mount.Target)
		}
		seenTarget[mount.Target] = true
		out = append(out, mount)
	}
	return out, nil
}

// ValidateExtraEnv validates user supplied environment variables that are not
// declared in app.yaml. Names must match ^[A-Za-z_][A-Za-z0-9_]*$, values may
// not contain NUL/CR/LF, and reserved or declared names are rejected.
func ValidateExtraEnv(extra map[string]string, app *catalog.App) (map[string]string, error) {
	out := make(map[string]string, len(extra))
	for _, key := range sortedKeys(extra) {
		if err := ValidateEnvName(key); err != nil {
			return nil, err
		}
		value := extra[key]
		if err := ValidateEnvValue(key, value); err != nil {
			return nil, err
		}
		if spec, ok := app.Env[key]; ok && !spec.Secret {
			return nil, fmt.Errorf("renderer: 环境变量 %s 已在 app.yaml 中声明，请通过 env 覆盖", key)
		}
		out[key] = value
	}
	return out, nil
}

// ValidateEnvOverrides checks the values of declared non-secret variables the
// user wants to override.
func ValidateEnvOverrides(overrides map[string]string, app *catalog.App) (map[string]string, error) {
	out := make(map[string]string, len(overrides))
	for _, key := range sortedKeys(overrides) {
		spec, ok := app.Env[key]
		if !ok {
			return nil, fmt.Errorf("renderer: 环境变量 %s 未在 app.yaml 中声明，请作为自定义环境变量提交", key)
		}
		if spec.Secret {
			return nil, fmt.Errorf("renderer: 环境变量 %s 是密钥，请通过 secrets 提交", key)
		}
		value := overrides[key]
		if err := validateEnvValue(key, value, spec.Type); err != nil {
			return nil, err
		}
		if spec.Required && strings.TrimSpace(value) == "" {
			return nil, fmt.Errorf("renderer: 环境变量 %s 为必填项", key)
		}
		out[key] = value
	}
	return out, nil
}

// SecretsFromEnv extracts the declared secret variables from an env map (used
// when a deployment request passes secrets in the generic env map).
func SecretsFromEnv(env map[string]string, app *catalog.App) map[string]string {
	out := map[string]string{}
	for key, value := range env {
		if spec, ok := app.Env[key]; ok && spec.Secret {
			out[key] = value
		}
	}
	return out
}

// splitEnv partitions an env map into declared non-secret overrides and
// undeclared extra variables.
func splitEnv(env map[string]string, app *catalog.App) (overrides, extra map[string]string) {
	overrides = map[string]string{}
	extra = map[string]string{}
	for key, value := range env {
		if spec, ok := app.Env[key]; ok {
			if !spec.Secret {
				overrides[key] = value
			}
			continue
		}
		extra[key] = value
	}
	return overrides, extra
}

// ComposeHash returns the sha256 of a rendered compose document.
func ComposeHash(compose string) string {
	sum := sha256.Sum256([]byte(compose))
	return hex.EncodeToString(sum[:])
}

// Images returns the image reference of every service in a rendered compose
// document, sorted by service name. Services without an image are skipped.
func Images(compose string) (map[string]string, error) {
	var document struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(compose), &document); err != nil {
		return nil, fmt.Errorf("renderer: 无法解析 compose YAML: %w", err)
	}
	out := map[string]string{}
	for name, service := range document.Services {
		if image := strings.TrimSpace(service.Image); image != "" {
			out[name] = image
		}
	}
	return out, nil
}
