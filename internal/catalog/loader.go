package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	appIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

var allowedCategories = map[string]bool{
	"downloads":    true,
	"media":        true,
	"network":      true,
	"security":     true,
	"monitoring":   true,
	"automation":   true,
	"home":         true,
	"storage":      true,
	"productivity": true,
	"tools":        true,
}

var allowedArch = map[string]bool{
	"amd64": true,
	"arm64": true,
	"arm":   true,
}

var allowedProtocols = map[string]bool{
	"tcp":   true,
	"udp":   true,
	"http":  true,
	"https": true,
}

var allowedBind = map[string]bool{
	"lan": true,
	"any": true,
}

var allowedEnvTypes = map[string]bool{
	"string":   true,
	"int":      true,
	"bool":     true,
	"password": true,
}

var allowedGenerators = map[string]bool{
	"password": true,
	"username": true,
	"hex":      true,
	"uuid":     true,
}

var allowedRiskIDs = map[string]bool{
	"privileged":    true,
	"devices":       true,
	"host_network":  true,
	"docker_socket": true,
	"cap_add":       true,
}

var allowedRiskLevels = map[string]bool{
	"info":    true,
	"warning": true,
	"danger":  true,
}

var allowedHealthTypes = map[string]bool{
	"http": true,
	"tcp":  true,
	"none": true,
}

type indexFile struct {
	Version string `yaml:"version"`
	// Signature is accepted for compatibility with older index.yaml files and
	// ignored: trust is decided by the caller (built-in vs. verified remote).
	Signature *SignatureStatus `yaml:"signature"`
}

// LoadDir loads and validates every application package under dir/apps. The
// optional dir/index.yaml declares the catalog version. The returned catalog
// reports the built-in signature status; callers that verified a remote
// bundle replace it with VerifiedSignature.
func LoadDir(dir string) (*Catalog, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("catalog: 目录不能为空")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("catalog: 无法访问目录 %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("catalog: %s 不是目录", dir)
	}

	catalog := &Catalog{
		Version:   DefaultVersion,
		Signature: BuiltinSignature(),
		LoadedAt:  time.Now().UTC(),
		Dir:       dir,
		Apps:      []App{},
		byID:      map[string]int{},
	}
	index, err := loadIndex(dir)
	switch {
	case err == nil:
		catalog.Version = index.Version
	case errors.Is(err, os.ErrNotExist):
		// The built-in defaults apply.
	default:
		return nil, err
	}

	apps, err := loadAppsDir(filepath.Join(dir, "apps"), SourceBuiltin)
	if err != nil {
		return nil, err
	}
	catalog.Apps = apps
	sort.SliceStable(catalog.Apps, func(i, j int) bool { return catalog.Apps[i].ID < catalog.Apps[j].ID })
	catalog.reindexLocked()
	return catalog, nil
}

// LoadFS loads and validates every application package under apps/ directly
// from an fs.FS (such as the embedded catalogfs.FS) without extracting files to
// disk.
func LoadFS(fsys fs.FS) (*Catalog, error) {
	if fsys == nil {
		return nil, errors.New("catalog: 文件系统不能为空")
	}
	catalog := &Catalog{
		Version:   DefaultVersion,
		Signature: BuiltinSignature(),
		LoadedAt:  time.Now().UTC(),
		Apps:      []App{},
		byID:      map[string]int{},
	}
	if data, err := fs.ReadFile(fsys, "index.yaml"); err == nil {
		index, err := parseIndexBytes(data, "index.yaml")
		if err != nil {
			return nil, err
		}
		catalog.Version = index.Version
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("catalog: 读取 index.yaml 失败: %w", err)
	}

	entries, err := fs.ReadDir(fsys, "apps")
	if err != nil {
		return nil, fmt.Errorf("catalog: 无法读取内嵌应用目录 apps: %w", err)
	}
	var problems []error
	apps := make([]App, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		app, err := loadAppFS(fsys, entry.Name())
		if err != nil {
			problems = append(problems, err)
			continue
		}
		app.Origin = SourceBuiltin
		if seen[app.ID] {
			problems = append(problems, fmt.Errorf("catalog: 应用 ID %q 重复", app.ID))
			continue
		}
		seen[app.ID] = true
		apps = append(apps, *app)
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	catalog.Apps = apps
	sort.SliceStable(catalog.Apps, func(i, j int) bool { return catalog.Apps[i].ID < catalog.Apps[j].ID })
	catalog.reindexLocked()
	return catalog, nil
}

// ReadComposeTemplateFS reads app.Compose relative to apps/<app.ID>/ from fsys.
func ReadComposeTemplateFS(fsys fs.FS, app *App) ([]byte, error) {
	if fsys == nil || app == nil {
		return nil, errors.New("catalog: 文件系统或应用不能为空")
	}
	ref := strings.TrimSpace(app.Compose)
	if ref == "" {
		return nil, errors.New("catalog: 应用未声明 compose 模板")
	}
	if strings.HasPrefix(ref, "/") || strings.Contains(ref, "\\") {
		return nil, fmt.Errorf("catalog: compose 模板路径不合法: %q", ref)
	}
	cleaned := path.Clean(ref)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return nil, fmt.Errorf("catalog: compose 模板不能跳出应用目录: %q", ref)
	}
	full := path.Join("apps", app.ID, cleaned)
	data, err := fs.ReadFile(fsys, full)
	if err != nil {
		return nil, fmt.Errorf("catalog: 读取模板 %s 失败: %w", full, err)
	}
	return data, nil
}

func loadAppFS(fsys fs.FS, dirName string) (*App, error) {
	yamlPath := path.Join("apps", dirName, "app.yaml")
	data, err := fs.ReadFile(fsys, yamlPath)
	if err != nil {
		return nil, fmt.Errorf("catalog: 读取 %s 失败: %w", yamlPath, err)
	}
	app, err := ParseAppYAML(data)
	if err != nil {
		return nil, fmt.Errorf("catalog: %s 校验失败: %w", yamlPath, err)
	}
	if app.ID != dirName {
		return nil, fmt.Errorf("catalog: %s 的 id %q 与目录名 %q 不一致", yamlPath, app.ID, dirName)
	}
	if err := checkAppFileFS(fsys, path.Join("apps", dirName), app.Compose, "compose"); err != nil {
		return nil, fmt.Errorf("catalog: %s: %w", yamlPath, err)
	}
	if err := checkAppFileFS(fsys, path.Join("apps", dirName), app.Icon, "icon"); err != nil {
		return nil, fmt.Errorf("catalog: %s: %w", yamlPath, err)
	}
	return app, nil
}

func checkAppFileFS(fsys fs.FS, appDir, reference, field string) error {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return fmt.Errorf("%s 不能为空", field)
	}
	if strings.HasPrefix(reference, "/") || strings.Contains(reference, "\\") {
		return fmt.Errorf("%s 必须是相对路径: %q", field, reference)
	}
	cleaned := path.Clean(reference)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("%s 不能跳出应用目录: %q", field, reference)
	}
	info, err := fs.Stat(fsys, path.Join(appDir, cleaned))
	if err != nil {
		return fmt.Errorf("%s 文件 %q 不存在", field, reference)
	}
	if info.IsDir() {
		return fmt.Errorf("%s 指向了目录而非文件: %q", field, reference)
	}
	return nil
}

// loadAppsDir loads every package directory below appsDir, marking them with
// the given origin and rejecting ids that clash inside the same directory.
func loadAppsDir(appsDir, origin string) ([]App, error) {
	entries, err := os.ReadDir(appsDir)
	if err != nil {
		return nil, fmt.Errorf("catalog: 无法读取应用目录 %s: %w", appsDir, err)
	}
	var problems []error
	apps := make([]App, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		app, err := loadApp(filepath.Join(appsDir, entry.Name()), entry.Name())
		if err != nil {
			problems = append(problems, err)
			continue
		}
		app.Origin = origin
		if seen[app.ID] {
			problems = append(problems, fmt.Errorf("catalog: 应用 ID %q 重复", app.ID))
			continue
		}
		seen[app.ID] = true
		apps = append(apps, *app)
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	return apps, nil
}

func loadIndex(dir string) (indexFile, error) {
	path := filepath.Join(dir, "index.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return indexFile{}, err
	}
	return parseIndexBytes(data, path)
}

func parseIndexBytes(data []byte, path string) (indexFile, error) {
	var index indexFile
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&index); err != nil {
		return indexFile{}, fmt.Errorf("catalog: 解析 %s 失败: %w", path, err)
	}
	if strings.TrimSpace(index.Version) == "" {
		return indexFile{}, fmt.Errorf("catalog: %s 缺少 version", path)
	}
	return index, nil
}

func loadApp(dir, dirName string) (*App, error) {
	path := filepath.Join(dir, "app.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("catalog: 读取 %s 失败: %w", path, err)
	}
	app, err := ParseAppYAML(data)
	if err != nil {
		return nil, fmt.Errorf("catalog: %s 校验失败: %w", path, err)
	}
	if app.ID != dirName {
		return nil, fmt.Errorf("catalog: %s 的 id %q 与目录名 %q 不一致", path, app.ID, dirName)
	}
	if err := checkAppFile(dir, app.Compose, "compose"); err != nil {
		return nil, fmt.Errorf("catalog: %s: %w", path, err)
	}
	if err := checkAppFile(dir, app.Icon, "icon"); err != nil {
		return nil, fmt.Errorf("catalog: %s: %w", path, err)
	}
	return app, nil
}

// ParseAppYAML decodes and validates one app.yaml document. Unknown fields are
// rejected. The result is normalized (protocol/type/mode defaults) but not yet
// checked against an on-disk package directory.
func ParseAppYAML(data []byte) (*App, error) {
	var app App
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&app); err != nil {
		return nil, fmt.Errorf("解析 app.yaml 失败: %w", err)
	}
	app.Origin = ""
	NormalizeApp(&app)
	if err := ValidateApp(&app); err != nil {
		return nil, err
	}
	return &app, nil
}

// ExportAppYAML renders one application as a canonical app.yaml document.
func ExportAppYAML(app *App) ([]byte, error) {
	clone := *app
	clone.Origin = ""
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(&clone); err != nil {
		return nil, fmt.Errorf("编码 app.yaml 失败: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("编码 app.yaml 失败: %w", err)
	}
	return buffer.Bytes(), nil
}

// NormalizeApp applies the documented defaults (tcp/lan for ports, bind/rw
// for mounts, string for env) before validation.
func NormalizeApp(app *App) { normalizeApp(app) }

// ValidateApp runs the app.yaml validation rules and returns one aggregated
// error whose message lists every problem.
func ValidateApp(app *App) error { return validateApp(app) }

// ValidateCustomApp applies the app.yaml rules with the relaxations that fit
// user created Docker apps: a stateless container needs neither bind mounts nor
// a backup list (the catalog rules require at least one mount).
func ValidateCustomApp(app *App) error {
	mounts, backup := app.Mounts, app.Backup
	if len(app.Mounts) == 0 {
		app.Mounts = map[string]Mount{"_optional": {Target: "/_optional", Type: "volume", Mode: "ro"}}
		app.Backup = Backup{Paths: []string{}}
	}
	err := validateApp(app)
	app.Mounts, app.Backup = mounts, backup
	return err
}

func checkAppFile(dir, ref, field string) error {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return fmt.Errorf("%s 不能为空", field)
	}
	if filepath.IsAbs(ref) {
		return fmt.Errorf("%s 必须是应用目录内的相对路径", field)
	}
	clean := filepath.Clean(ref)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s 不能跳出应用目录", field)
	}
	info, err := os.Stat(filepath.Join(dir, clean))
	if err != nil {
		return fmt.Errorf("%s 文件不存在: %s", field, ref)
	}
	if info.IsDir() {
		return fmt.Errorf("%s 不能是目录: %s", field, ref)
	}
	return nil
}

func normalizeApp(app *App) {
	for name, port := range app.Ports {
		if port.Protocol == "" {
			port.Protocol = "tcp"
		}
		if port.Bind == "" {
			port.Bind = "lan"
		}
		app.Ports[name] = port
	}
	for name, mount := range app.Mounts {
		if mount.Type == "" {
			mount.Type = "bind"
		}
		if mount.Mode == "" {
			mount.Mode = "rw"
		}
		app.Mounts[name] = mount
	}
	for name, env := range app.Env {
		if env.Type == "" {
			env.Type = "string"
		}
		app.Env[name] = env
	}
}

func validateApp(app *App) error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !appIDPattern.MatchString(app.ID) {
		add("id %q 不合法，应为小写字母、数字或横线", app.ID)
	}
	if strings.TrimSpace(app.Name) == "" {
		add("name 不能为空")
	}
	if strings.TrimSpace(app.Version) == "" {
		add("version 不能为空")
	}
	if !allowedCategories[app.Category] {
		add("category %q 不在允许的分类中", app.Category)
	}
	if strings.TrimSpace(app.Description) == "" {
		add("description 不能为空")
	}
	if len(app.Tags) == 0 {
		add("tags 至少需要一个标签")
	}
	if strings.TrimSpace(app.Icon) == "" {
		add("icon 不能为空")
	}
	if len(app.Arch) == 0 {
		add("arch 至少需要声明一个架构")
	}
	for _, arch := range app.Arch {
		if !allowedArch[strings.ToLower(strings.TrimSpace(arch))] {
			add("arch %q 不受支持（仅 amd64/arm64/arm）", arch)
		}
	}
	if app.MinMemoryMB < 0 {
		add("min_memory_mb 不能为负数")
	}
	if strings.TrimSpace(app.Compose) == "" {
		add("compose 不能为空")
	}
	if app.Requires.DockerAPI != "" {
		if _, _, err := parseConstraint(app.Requires.DockerAPI); err != nil {
			add("requires.docker_api %q 无法解析: %v", app.Requires.DockerAPI, err)
		}
	}
	for _, mountName := range app.Requires.Mounts {
		if _, ok := app.Mounts[mountName]; !ok {
			add("requires.mounts 引用了未声明的挂载 %q", mountName)
		}
	}
	if len(app.Ports) == 0 {
		add("ports 至少需要声明一个端口")
	}
	for name, port := range app.Ports {
		if strings.TrimSpace(name) == "" {
			add("ports 存在空名称")
			continue
		}
		if port.Container < 1 || port.Container > 65535 {
			add("端口 %s 的 container 必须在 1-65535 之间", name)
		}
		if port.Prefer < 0 || port.Prefer > 65535 {
			add("端口 %s 的 prefer 必须在 0-65535 之间", name)
		}
		if !allowedProtocols[port.Protocol] {
			add("端口 %s 的 protocol %q 不受支持", name, port.Protocol)
		}
		if !allowedBind[port.Bind] {
			add("端口 %s 的 bind %q 不受支持", name, port.Bind)
		}
	}
	if len(app.Mounts) == 0 {
		add("mounts 至少需要声明一个挂载")
	}
	for name, mount := range app.Mounts {
		if strings.TrimSpace(name) == "" {
			add("mounts 存在空名称")
			continue
		}
		if !filepath.IsAbs(mount.Target) {
			add("挂载 %s 的 target 必须是绝对路径", name)
		}
		if strings.Contains(mount.Target, "..") {
			add("挂载 %s 的 target 不能包含 ..", name)
		}
		if mount.Type != "bind" && mount.Type != "volume" {
			add("挂载 %s 的 type %q 不受支持", name, mount.Type)
		}
		if mount.Mode != "rw" && mount.Mode != "ro" {
			add("挂载 %s 的 mode %q 不受支持", name, mount.Mode)
		}
		if mount.Type == "bind" && strings.TrimSpace(mount.Default) == "" {
			add("挂载 %s 是 bind，必须声明 default 宿主路径", name)
		}
		if mount.Type == "volume" && mount.HardlinkGroup != "" {
			add("挂载 %s 是命名卷，不能声明 hardlink_group", name)
		}
	}
	if len(app.Env) == 0 {
		add("env 至少需要声明一个变量")
	}
	for name, env := range app.Env {
		if !envNamePattern.MatchString(name) {
			add("环境变量名 %q 不合法", name)
		}
		if !allowedEnvTypes[env.Type] {
			add("环境变量 %s 的 type %q 不受支持", name, env.Type)
		}
		if env.Generator != "" && !allowedGenerators[env.Generator] {
			add("环境变量 %s 的 generator %q 不受支持", name, env.Generator)
		}
		if env.Generator != "" && !env.Secret {
			add("环境变量 %s 使用 generator 时必须声明 secret: true", name)
		}
	}
	for _, risk := range app.Risks {
		if !allowedRiskIDs[risk.ID] {
			add("风险项 %q 不受支持", risk.ID)
		}
		if !allowedRiskLevels[risk.Level] {
			add("风险项 %s 的 level %q 不受支持", risk.ID, risk.Level)
		}
		if strings.TrimSpace(risk.Message) == "" {
			add("风险项 %s 缺少说明", risk.ID)
		}
	}
	if !allowedHealthTypes[app.Health.Type] {
		add("health.type %q 不受支持", app.Health.Type)
	}
	if app.Health.Type == "http" || app.Health.Type == "tcp" {
		if _, ok := app.Ports[app.Health.Port]; !ok {
			add("health.port 引用了未声明的端口 %q", app.Health.Port)
		}
	}
	if app.Health.Timeout != "" {
		if _, err := time.ParseDuration(app.Health.Timeout); err != nil {
			add("health.timeout %q 不是合法时长", app.Health.Timeout)
		}
	}
	for _, path := range app.Backup.Paths {
		if _, ok := app.Mounts[path]; !ok {
			add("backup.paths 引用了未声明的挂载 %q", path)
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "；"))
	}
	return nil
}
