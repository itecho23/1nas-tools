package installmode

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DockerAPI is the part of the Docker Engine API used to identify the panel
// container. host.DockerClient implements it; tests inject fakes.
type DockerAPI interface {
	Get(ctx context.Context, path string, out any) ([]byte, error)
}

// Mount is one container mount as reported by Docker inspect.
type Mount struct {
	Type        string `json:"type"`
	Source      string `json:"source"`
	Destination string `json:"destination"`
	RW          bool   `json:"rw"`
}

// PortBinding is one host port bound to a container port.
type PortBinding struct {
	HostIP   string `json:"hostIp"`
	HostPort string `json:"hostPort"`
}

// SelfContainer is the panel's own container as reported by Docker inspect.
type SelfContainer struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	ImageID string            `json:"imageId"`
	Mounts  []Mount           `json:"mounts"`
	Labels  map[string]string `json:"labels,omitempty"`

	ComposeProject     string `json:"composeProject,omitempty"`
	ComposeWorkingDir  string `json:"composeWorkingDir,omitempty"`
	ComposeConfigFiles string `json:"composeConfigFiles,omitempty"`
	ComposeService     string `json:"composeService,omitempty"`

	RestartPolicy string                   `json:"restartPolicy,omitempty"`
	Networks      []string                 `json:"networks,omitempty"`
	PortBindings  map[string][]PortBinding `json:"portBindings,omitempty"`
	Env           []string                 `json:"env,omitempty"`
}

// SelfInspect is the outcome of identifying the panel container. Reason is
// non-empty when OK is false and is safe to show in the UI.
type SelfInspect struct {
	OK        bool           `json:"ok"`
	Container *SelfContainer `json:"container,omitempty"`
	Reason    string         `json:"reason,omitempty"`
}

// DefaultContainerName is the fixed container name declared by the Compose
// file. It is the last candidate when nothing else identifies the container.
const DefaultContainerName = "1nas-tools"

// Compose label keys read from the inspect response.
const (
	labelComposeProject     = "com.docker.compose.project"
	labelComposeWorkingDir  = "com.docker.compose.project.working_dir"
	labelComposeConfigFiles = "com.docker.compose.project.config_files"
	labelComposeService     = "com.docker.compose.service"
)

var (
	mountInfoContainerID = regexp.MustCompile(`(?:^|/)containers/([0-9a-fA-F]{64})/(?:hostname|hosts|resolv\.conf)(?:\s|$)`)
	cgroupDockerScope    = regexp.MustCompile(`docker-([0-9a-fA-F]{64})\.scope`)
	cgroupDockerPath     = regexp.MustCompile(`/(?:docker|libpod)/([0-9a-fA-F]{64})`)
)

// InspectSelf identifies the panel container through the Docker API.
//
// Candidate IDs are tried in this order: container IDs found in
// /proc/self/mountinfo, IDs found in /proc/self/cgroup, os.Hostname() (the
// default 12-character container ID) and finally the fixed container name
// "1nas-tools". The first inspect that succeeds and whose mount destinations
// appear in /proc/self/mountinfo is adopted, so an unrelated container with
// the same name is rejected. procFS is rooted at /, so mountinfo is read from
// "proc/self/mountinfo".
func InspectSelf(ctx context.Context, docker DockerAPI, procFS fs.FS) SelfInspect {
	if docker == nil {
		return SelfInspect{Reason: "Docker API 不可用，无法识别面板容器"}
	}
	mounts := parseSelfMountInfo(readFile(procFS, "proc/self/mountinfo"))

	candidates := append([]string{}, mounts.containerIDs...)
	candidates = append(candidates, cgroupContainerIDs(readFile(procFS, "proc/self/cgroup"))...)
	if hostname, err := os.Hostname(); err == nil && strings.TrimSpace(hostname) != "" {
		candidates = append(candidates, strings.TrimSpace(hostname))
	}
	candidates = append(candidates, DefaultContainerName)
	candidates = dedupeStrings(candidates)

	var lastErr error
	for _, id := range candidates {
		var raw inspectResponse
		path := "/containers/" + url.PathEscape(id) + "/json"
		if _, err := docker.Get(ctx, path, &raw); err != nil {
			lastErr = err
			continue
		}
		container := raw.toSelfContainer()
		if !mountDestinationsVisible(container.Mounts, mounts.destinations) {
			lastErr = fmt.Errorf("容器 %s 的挂载目标未出现在 /proc/self/mountinfo 中", id)
			continue
		}
		return SelfInspect{OK: true, Container: &container}
	}

	reason := "无法通过 Docker API 识别面板容器"
	if lastErr != nil {
		reason += "：" + lastErr.Error()
	}
	return SelfInspect{Reason: reason}
}

// inspectResponse is the subset of GET /containers/{id}/json used here.
type inspectResponse struct {
	ID     string `json:"Id"`
	Name   string `json:"Name"`
	Image  string `json:"Image"`
	Config struct {
		Image  string            `json:"Image"`
		Env    []string          `json:"Env"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	Mounts []struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
	HostConfig struct {
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]json.RawMessage `json:"Networks"`
	} `json:"NetworkSettings"`
}

func (raw *inspectResponse) toSelfContainer() SelfContainer {
	labels := raw.Config.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	container := SelfContainer{
		ID:                 raw.ID,
		Name:               strings.TrimPrefix(raw.Name, "/"),
		Image:              raw.Config.Image,
		ImageID:            raw.Image,
		Labels:             labels,
		ComposeProject:     labels[labelComposeProject],
		ComposeWorkingDir:  labels[labelComposeWorkingDir],
		ComposeConfigFiles: labels[labelComposeConfigFiles],
		ComposeService:     labels[labelComposeService],
		RestartPolicy:      raw.HostConfig.RestartPolicy.Name,
		Env:                append([]string(nil), raw.Config.Env...),
		Mounts:             make([]Mount, 0, len(raw.Mounts)),
	}
	for _, m := range raw.Mounts {
		container.Mounts = append(container.Mounts, Mount{
			Type:        m.Type,
			Source:      m.Source,
			Destination: m.Destination,
			RW:          m.RW,
		})
	}
	for name := range raw.NetworkSettings.Networks {
		container.Networks = append(container.Networks, name)
	}
	sort.Strings(container.Networks)
	if len(raw.HostConfig.PortBindings) > 0 {
		container.PortBindings = make(map[string][]PortBinding, len(raw.HostConfig.PortBindings))
		for port, bindings := range raw.HostConfig.PortBindings {
			list := make([]PortBinding, 0, len(bindings))
			for _, b := range bindings {
				list = append(list, PortBinding{HostIP: b.HostIP, HostPort: b.HostPort})
			}
			container.PortBindings[port] = list
		}
	}
	return container
}

// selfMountInfo is the part of /proc/self/mountinfo relevant here.
type selfMountInfo struct {
	destinations map[string]bool
	containerIDs []string
}

// parseSelfMountInfo extracts mount destinations and container IDs from
// mountinfo lines. Each line has the form:
//
//	36 35 98:0 /root /mnt rw,noatime shared:1 - ext4 /dev/sda1 rw
//
// field 5 is the mount point. Docker publishes /etc/hostname, /etc/hosts and
// /etc/resolv.conf from /var/lib/docker/containers/<id>/..., which appears as
// the mount root (field 4) and is matched against the whole line.
func parseSelfMountInfo(data string) selfMountInfo {
	info := selfMountInfo{destinations: map[string]bool{}}
	seen := map[string]bool{}
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		if dest := unescapeMountPath(fields[4]); dest != "" {
			info.destinations[filepath.Clean(dest)] = true
		}
		for _, match := range mountInfoContainerID.FindAllStringSubmatch(line, -1) {
			id := strings.ToLower(match[1])
			if !seen[id] {
				seen[id] = true
				info.containerIDs = append(info.containerIDs, id)
			}
		}
	}
	return info
}

// unescapeMountPath decodes the octal escapes (\040, \011, \134) used by
// procfs for whitespace and backslashes.
func unescapeMountPath(value string) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+3 < len(value) {
			if n, err := strconv.ParseUint(value[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(value[i])
	}
	return b.String()
}

func cgroupContainerIDs(data string) []string {
	var ids []string
	for _, re := range []*regexp.Regexp{cgroupDockerScope, cgroupDockerPath} {
		for _, match := range re.FindAllStringSubmatch(data, -1) {
			ids = append(ids, strings.ToLower(match[1]))
		}
	}
	return dedupeStrings(ids)
}

func dedupeStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// mountDestinationsVisible reports whether at least one inspected mount
// destination is mounted inside the current mount namespace. The panel
// container always has at least its Data_Dir bind mount, so this rejects a
// same-named container that is not the panel.
func mountDestinationsVisible(mounts []Mount, destinations map[string]bool) bool {
	for _, mount := range mounts {
		if destinations[filepath.Clean(mount.Destination)] {
			return true
		}
	}
	return false
}
