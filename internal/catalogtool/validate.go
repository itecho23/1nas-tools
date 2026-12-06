// Package catalogtool implements the maintainer checks behind cmd/catalogctl:
// full validation of a catalog directory, the "changed package must bump its
// version" rule against a base checkout, and image/architecture checks.
package catalogtool

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/renderer"
	"gopkg.in/yaml.v3"
)

// Problem is one validation finding. App is empty for catalog wide problems.
type Problem struct {
	App     string `json:"app,omitempty"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	if p.App == "" {
		return p.Message
	}
	return p.App + ": " + p.Message
}

// Validate loads dir with the same strict loader the panel uses and renders
// every application twice (defaults and overridden ports). It returns the
// loaded catalog (nil when loading failed) and every problem found.
func Validate(dir string) (*catalog.Catalog, []Problem) {
	loaded, err := catalog.LoadDir(dir)
	if err != nil {
		var problems []Problem
		for _, line := range strings.Split(err.Error(), "\n") {
			if strings.TrimSpace(line) != "" {
				problems = append(problems, Problem{Message: line})
			}
		}
		return nil, problems
	}
	var problems []Problem
	if loaded.Count() == 0 {
		problems = append(problems, Problem{Message: "目录中没有任何应用"})
	}
	for _, app := range loaded.List() {
		for _, message := range validateApp(app, filepath.Join(dir, "apps", app.ID)) {
			problems = append(problems, Problem{App: app.ID, Message: message})
		}
	}
	return loaded, problems
}

func validateApp(app catalog.App, appDir string) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	icon, err := os.ReadFile(filepath.Join(appDir, app.Icon))
	if err != nil {
		add("读取图标失败：%v", err)
	} else if err := catalog.ValidateIconSVG(icon); err != nil {
		add("图标不合法：%v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(appDir, app.Compose)); err == nil && strings.Contains(string(raw), "services: {}") {
		add("模板仍然是占位文件 services: {}")
	}
	if len(app.Arch) == 0 {
		add("arch 不能为空，至少声明 amd64 或 arm64")
	}

	params := SampleParams(app)
	plan, err := renderer.RenderDir(&app, appDir, params)
	if err != nil {
		add("模板渲染失败：%v", err)
		return problems
	}
	var document struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(plan.Compose), &document); err != nil {
		add("渲染结果不是合法 YAML：%v", err)
		return problems
	}
	mainServices := 0
	for _, service := range document.Services {
		if service["container_name"] == params.InstanceName {
			mainServices++
		}
	}
	if mainServices != 1 {
		add("模板必须恰好有 1 个主 service（container_name 为 ${INSTANCE_NAME}），实际 %d 个", mainServices)
	}
	for name, service := range document.Services {
		containerName, _ := service["container_name"].(string)
		if containerName != params.InstanceName && !renderer.IsAuxContainerName(containerName, params.InstanceName) {
			add("service %s 的 container_name 必须是 ${INSTANCE_NAME} 或 ${INSTANCE_NAME}-<后缀>", name)
		}
		if service["restart"] == nil {
			add("service %s 缺少 restart 策略", name)
		}
		image, _ := service["image"].(string)
		if err := CheckImageRef(image); err != nil {
			add("service %s：%v", name, err)
		}
	}
	if len(plan.Ports) != len(app.Ports) {
		add("渲染出 %d 个端口，app.yaml 声明了 %d 个", len(plan.Ports), len(app.Ports))
	}

	// A second render with different host ports proves the template uses
	// ${PORT:<name>} instead of hard coded host ports.
	override := map[string]renderer.PortOverride{}
	for name, port := range app.Ports {
		override[name] = renderer.PortOverride{HostPort: port.Prefer + 1000}
	}
	params.Ports = override
	plan2, err := renderer.RenderDir(&app, appDir, params)
	if err != nil {
		add("覆盖端口后渲染失败：%v", err)
		return problems
	}
	for _, port := range plan2.Ports {
		if !strings.Contains(plan2.Compose, fmt.Sprintf("%s:%d:", params.HostIP, port.HostPort)) {
			add("端口 %s 的宿主端口是写死的，模板必须使用 ${PORT:%s}", port.Name, port.Name)
		}
	}
	return problems
}

// SampleParams returns representative deployment parameters for app. Required
// variables without a default (for example an external service token the
// user types in the deploy wizard) get a sample value.
func SampleParams(app catalog.App) renderer.Params {
	secrets := map[string]string{}
	env := map[string]string{}
	for name, spec := range app.Env {
		if spec.Secret {
			secrets[name] = "SampleSecret0123456789"
		} else if spec.Required && (spec.Default == nil || spec.Default == "") {
			env[name] = "sample-value"
		}
	}
	return renderer.Params{
		InstanceID:   "inst_" + strings.ReplaceAll(app.ID, "-", "_"),
		InstanceName: app.ID,
		DataRoot:     "/volume1/app-panel",
		StorageRoot:  "/volume1",
		PUID:         1000,
		PGID:         1000,
		TZ:           "Asia/Shanghai",
		HostIP:       "192.168.1.20",
		Secrets:      secrets,
		Env:          env,
	}
}

// CheckImageRef enforces the catalog image policy: a prebuilt image with an
// explicit, non-latest tag or a digest.
func CheckImageRef(image string) error {
	image = strings.TrimSpace(image)
	if image == "" {
		return errors.New("缺少 image")
	}
	if strings.ContainsAny(image, "${} \t") {
		return fmt.Errorf("镜像 %q 不能包含变量或空白", image)
	}
	if strings.Contains(image, "@sha256:") {
		return nil
	}
	slash := strings.LastIndex(image, "/")
	colon := strings.LastIndex(image, ":")
	if colon <= slash {
		return fmt.Errorf("镜像 %q 必须写明版本 tag（不能省略）", image)
	}
	if tag := image[colon+1:]; tag == "latest" || tag == "" {
		return fmt.Errorf("镜像 %q 不能使用 latest，请固定版本", image)
	}
	return nil
}

// PackageHash hashes every regular file of an application package (relative
// path + content), so any change to app.yaml, the template or the icon is
// detected.
func PackageHash(appDir string) (string, error) {
	var files []string
	err := filepath.WalkDir(appDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(files)
	hash := sha256.New()
	for _, path := range files {
		rel, _ := filepath.Rel(appDir, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", filepath.ToSlash(rel), len(data))
		hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// CheckVersionBumps compares head against base. A package whose files changed
// must also change its version, otherwise installed instances would never see
// the update. Removed packages are reported as notes, not failures.
func CheckVersionBumps(baseDir, headDir string) (problems []Problem, notes []Problem, err error) {
	base, err := catalog.LoadDir(baseDir)
	if err != nil {
		return nil, nil, fmt.Errorf("加载基准目录失败: %w", err)
	}
	head, err := catalog.LoadDir(headDir)
	if err != nil {
		return nil, nil, fmt.Errorf("加载当前目录失败: %w", err)
	}
	for _, app := range head.List() {
		old, ok := base.App(app.ID)
		if !ok {
			notes = append(notes, Problem{App: app.ID, Message: "新增应用 " + app.Version})
			continue
		}
		oldHash, err := PackageHash(filepath.Join(baseDir, "apps", app.ID))
		if err != nil {
			return nil, nil, err
		}
		newHash, err := PackageHash(filepath.Join(headDir, "apps", app.ID))
		if err != nil {
			return nil, nil, err
		}
		if oldHash == newHash {
			continue
		}
		if old.Version == app.Version {
			problems = append(problems, Problem{App: app.ID, Message: fmt.Sprintf(
				"应用包有改动但 version 仍是 %q：请递增 version（只改模板时用 %s-r1、-r2 …）", app.Version, baseUpstream(app.Version))})
			continue
		}
		notes = append(notes, Problem{App: app.ID, Message: old.Version + " → " + app.Version})
	}
	for _, app := range base.List() {
		if _, ok := head.App(app.ID); !ok {
			notes = append(notes, Problem{App: app.ID, Message: "应用被移除：已安装的实例将不再收到更新"})
		}
	}
	return problems, notes, nil
}

func baseUpstream(version string) string {
	if index := strings.LastIndex(version, "-r"); index > 0 {
		return version[:index]
	}
	return version
}
