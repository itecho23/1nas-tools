package compose

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// MirrorSource ranks Docker Hub mirrors (implemented by mirror.Prober).
type MirrorSource interface {
	DirectReachable(ctx context.Context) bool
	Ranked(ctx context.Context) []string
	MarkFailed(host string)
}

// DockerRunner runs the docker CLI. The production runner is ShellExecutor.
type DockerRunner interface {
	// Images lists the images referenced by the project (compose config --images).
	Images(ctx context.Context, project Project) ([]string, error)
	// Docker runs `docker <args...>`.
	Docker(ctx context.Context, args ...string) (string, error)
	// Log reports a progress line to the task log.
	Log(level, line string)
}

// MirrorExecutor wraps an Executor and makes Pull fall back to Docker Hub
// mirrors. When Docker Hub answers, the normal `compose pull` runs first and
// mirrors are only used after a network-type failure. When it does not, Hub
// images go straight through the mirrors: each image is pulled as
// <mirror>/<repo>:<tag>, retagged to the original name and the mirror tag is
// removed, so `compose up` finds it locally and never contacts Docker Hub.
type MirrorExecutor struct {
	Executor
	runner  DockerRunner
	mirrors MirrorSource
}

// WithMirrorFallback wraps exec. A nil source returns exec unchanged.
func WithMirrorFallback(exec Executor, runner DockerRunner, mirrors MirrorSource) Executor {
	if mirrors == nil || runner == nil {
		return exec
	}
	return &MirrorExecutor{Executor: exec, runner: runner, mirrors: mirrors}
}

// Pull pulls every image, falling back to mirrors for Docker Hub images.
func (m *MirrorExecutor) Pull(ctx context.Context, project Project) error {
	var directErr error
	directReachable := m.mirrors.DirectReachable(ctx)
	if directReachable {
		directErr = m.Executor.Pull(ctx, project)
		if directErr == nil {
			return nil
		}
		if !IsNetworkPullError(directErr) {
			return directErr
		}
		m.runner.Log("warn", "从 Docker Hub 拉取失败，改用镜像加速重试")
	}

	images, err := m.runner.Images(ctx, project)
	if err != nil {
		if directErr != nil {
			return directErr
		}
		return err
	}
	if !directReachable {
		for _, image := range images {
			if _, isHub := ParseHubRef(image); isHub {
				m.runner.Log("info", "Docker Hub 不可达，使用镜像加速拉取")
				break
			}
		}
	}
	for _, image := range images {
		if err := m.pullImage(ctx, image); err != nil {
			return &Error{Op: "pull", Message: err.Error()}
		}
	}
	return nil
}

func (m *MirrorExecutor) pullImage(ctx context.Context, image string) error {
	ref, ok := ParseHubRef(image)
	if !ok {
		// Not a Docker Hub image (ghcr.io, quay.io, ...): pull it directly.
		if _, err := m.runner.Docker(ctx, "pull", image); err != nil {
			return fmt.Errorf("拉取 %s 失败: %w", image, err)
		}
		return nil
	}
	mirrors := m.mirrors.Ranked(ctx)
	if len(mirrors) == 0 {
		return fmt.Errorf("拉取 %s 失败：Docker Hub 不可达，且没有可用的镜像加速（可在「系统」中重新检测）", image)
	}
	var tried []string
	var lastErr error
	for _, host := range mirrors {
		if err := ctx.Err(); err != nil {
			return err
		}
		mirrored := host + "/" + ref.Path()
		m.runner.Log("info", fmt.Sprintf("通过 %s 拉取 %s", host, image))
		if _, err := m.runner.Docker(ctx, "pull", mirrored); err != nil {
			m.mirrors.MarkFailed(host)
			tried = append(tried, host)
			lastErr = err
			m.runner.Log("warn", fmt.Sprintf("%s 拉取失败，尝试下一个镜像", host))
			continue
		}
		if !ref.IsDigest() {
			if _, err := m.runner.Docker(ctx, "tag", mirrored, image); err != nil {
				return fmt.Errorf("标记镜像 %s 失败: %w", image, err)
			}
			// Untag only: the image layers stay under the original name.
			_, _ = m.runner.Docker(ctx, "rmi", mirrored)
		}
		m.runner.Log("info", fmt.Sprintf("已通过 %s 拉取 %s", host, image))
		return nil
	}
	return fmt.Errorf("拉取 %s 失败：已尝试镜像 %s，最后错误：%v", image, strings.Join(tried, "、"), lastErr)
}

// HubRef is a Docker Hub image reference split into repository and tag/digest.
type HubRef struct {
	Repo   string // e.g. library/nginx, adguard/adguardhome
	Tag    string // e.g. 1.25 (empty when Digest is set)
	Digest string // e.g. sha256:...
}

// Path is the reference without a registry host, e.g. library/nginx:1.25.
func (r HubRef) Path() string {
	if r.Digest != "" {
		return r.Repo + "@" + r.Digest
	}
	return r.Repo + ":" + r.Tag
}

// IsDigest reports whether the reference pins a digest.
func (r HubRef) IsDigest() bool { return r.Digest != "" }

// ParseHubRef parses image and reports whether it lives on Docker Hub.
func ParseHubRef(image string) (HubRef, bool) {
	image = strings.TrimSpace(image)
	if image == "" {
		return HubRef{}, false
	}
	name, digest, _ := strings.Cut(image, "@")
	first, rest, hasSlash := strings.Cut(name, "/")
	if hasSlash && (strings.ContainsAny(first, ".:") || first == "localhost") {
		switch first {
		case "docker.io", "index.docker.io", "registry-1.docker.io":
			name = rest
		default:
			return HubRef{}, false
		}
	}
	tag := ""
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	if !strings.Contains(name, "/") {
		name = "library/" + name
	}
	if digest == "" && tag == "" {
		tag = "latest"
	}
	if digest != "" {
		tag = ""
	}
	return HubRef{Repo: name, Tag: tag, Digest: digest}, true
}

var networkMarkers = []string{
	"i/o timeout", "connection reset", "connection refused", "tls handshake timeout",
	"no such host", "network is unreachable", "context deadline exceeded",
	"client.timeout", "toomanyrequests", "429 too many requests", "unexpected eof",
	"failed to do request", "dial tcp",
}

// IsNetworkPullError reports whether a pull failed because the registry could
// not be reached (as opposed to a wrong image name or missing credentials).
func IsNetworkPullError(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	var composeErr *Error
	if errors.As(err, &composeErr) {
		text += " " + composeErr.Output
	}
	text = strings.ToLower(text)
	for _, marker := range networkMarkers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// ---- ShellExecutor as DockerRunner ----

// Images lists the images of the project.
func (e *ShellExecutor) Images(ctx context.Context, project Project) ([]string, error) {
	output, err := e.runQuiet(ctx, project, "config", "--images")
	if err != nil {
		return nil, err
	}
	var images []string
	seen := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !seen[line] {
			seen[line] = true
			images = append(images, line)
		}
	}
	return images, nil
}

// Docker runs the docker CLI (PANEL_DOCKER_BIN, default "docker").
func (e *ShellExecutor) Docker(ctx context.Context, args ...string) (string, error) {
	bin := strings.TrimSpace(os.Getenv("PANEL_DOCKER_BIN"))
	if bin == "" {
		bin = "docker"
		if len(e.bin) > 0 && e.bin[0] != "docker-compose" && !strings.HasSuffix(e.bin[0], "/docker-compose") {
			bin = e.bin[0]
		}
	}
	quiet := len(args) > 0 && (args[0] == "tag" || args[0] == "rmi")
	return e.runCommand(ctx, "", append([]string{bin}, args...), args[0], quiet)
}

// Log writes a progress line.
func (e *ShellExecutor) Log(level, line string) { e.logMessage(level, line) }
