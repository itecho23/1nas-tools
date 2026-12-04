package catalogtool

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/renderer"
)

// Inspector resolves the platforms (for example "linux/arm64") an image
// reference is published for.
type Inspector interface {
	Platforms(ctx context.Context, image string) ([]string, error)
}

// BuildxInspector shells out to `docker buildx imagetools inspect`, which reads
// the registry directly and needs no local daemon pull.
type BuildxInspector struct {
	// Run executes a command and returns stdout; nil uses os/exec.
	Run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func (b BuildxInspector) run(ctx context.Context, args ...string) ([]byte, error) {
	if b.Run != nil {
		return b.Run(ctx, "docker", args...)
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.Output()
	if exitErr, ok := err.(*exec.ExitError); ok {
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
	}
	return out, err
}

// Platforms implements Inspector.
func (b BuildxInspector) Platforms(ctx context.Context, image string) ([]string, error) {
	raw, err := b.run(ctx, "buildx", "imagetools", "inspect", "--raw", image)
	if err != nil {
		return nil, fmt.Errorf("镜像不存在或无法访问：%w", err)
	}
	var index struct {
		Manifests []struct {
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
				Variant      string `json:"variant"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, fmt.Errorf("无法解析镜像清单：%w", err)
	}
	if len(index.Manifests) > 0 {
		var out []string
		for _, manifest := range index.Manifests {
			p := manifest.Platform
			if p.OS == "" || p.OS == "unknown" {
				continue // attestation manifests
			}
			out = append(out, p.OS+"/"+p.Architecture)
		}
		return out, nil
	}
	// Single platform image: read os/architecture from the image config.
	config, err := b.run(ctx, "buildx", "imagetools", "inspect", "--format", "{{json .Image}}", image)
	if err != nil {
		return nil, fmt.Errorf("无法读取镜像配置：%w", err)
	}
	var single struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	}
	if err := json.Unmarshal(config, &single); err != nil || single.Architecture == "" {
		return nil, fmt.Errorf("无法确定镜像架构")
	}
	return []string{single.OS + "/" + single.Architecture}, nil
}

// CheckImages verifies that every image of every app exists and is published
// for each architecture declared in app.yaml. Only apps listed in only (when
// non-empty) are checked, so CI can limit the check to changed packages.
func CheckImages(ctx context.Context, dir string, loaded *catalog.Catalog, inspector Inspector, only map[string]bool) []Problem {
	var problems []Problem
	for _, app := range loaded.List() {
		if len(only) > 0 && !only[app.ID] {
			continue
		}
		plan, err := renderer.RenderDir(&app, filepath.Join(dir, "apps", app.ID), SampleParams(app))
		if err != nil {
			problems = append(problems, Problem{App: app.ID, Message: "模板渲染失败：" + err.Error()})
			continue
		}
		images, err := renderer.Images(plan.Compose)
		if err != nil {
			problems = append(problems, Problem{App: app.ID, Message: err.Error()})
			continue
		}
		names := make([]string, 0, len(images))
		for name := range images {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			image := images[name]
			checkCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			platforms, err := inspector.Platforms(checkCtx, image)
			cancel()
			if err != nil {
				problems = append(problems, Problem{App: app.ID, Message: image + "：" + err.Error()})
				continue
			}
			have := map[string]bool{}
			for _, platform := range platforms {
				have[platform] = true
			}
			for _, arch := range app.Arch {
				platform := "linux/" + arch
				if !have[platform] {
					problems = append(problems, Problem{App: app.ID, Message: fmt.Sprintf("%s 没有发布 %s 架构（app.yaml 声明了 %s）", image, platform, arch)})
				}
			}
		}
	}
	return problems
}
