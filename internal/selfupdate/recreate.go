package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// RecreateMethod is how the panel container is recreated during a docker
// update. See the design's "Docker：一次性 Helper 容器" section.
type RecreateMethod string

// Recreate methods written to UpdateState.Method.
const (
	RecreateCompose RecreateMethod = "compose"
	RecreateRaw     RecreateMethod = "raw"
)

// ComposeFile is one Compose_File named by the panel container labels together
// with the result of reading it inside the helper container. Read failures are
// reported through Err and force the raw method.
type ComposeFile struct {
	Path    string
	Content []byte
	Err     error
}

// ChooseRecreate decides between the compose and raw rebuild paths.
//
// It returns RecreateCompose only when the container carries a Compose project
// label, every named Compose file was readable, and the service's image uses
// the ${PANEL_IMAGE variable. A fixed image: value (for example the old
// compose.example.yaml) would rebuild the old image, so it falls back to raw.
func ChooseRecreate(inspect ContainerInspect, files []ComposeFile) RecreateMethod {
	labels := inspect.Config.Labels
	if strings.TrimSpace(labels[LabelComposeProject]) == "" {
		return RecreateRaw
	}
	service := strings.TrimSpace(labels[LabelComposeService])
	if service == "" || len(files) == 0 {
		return RecreateRaw
	}
	for _, file := range files {
		if file.Err != nil || len(file.Content) == 0 {
			return RecreateRaw
		}
	}
	for _, file := range files {
		image, found := composeServiceImage(file.Content, service)
		if found {
			if strings.Contains(image, "${PANEL_IMAGE") {
				return RecreateCompose
			}
			return RecreateRaw
		}
	}
	return RecreateRaw
}

// composeServiceImage returns the image: value of service in a Compose file.
func composeServiceImage(content []byte, service string) (string, bool) {
	var document struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &document); err != nil {
		return "", false
	}
	entry, ok := document.Services[service]
	if !ok {
		return "", false
	}
	return strings.TrimSpace(entry.Image), true
}

// ReadComposeFiles reads the Compose files listed in the container's
// com.docker.compose.project.config_files label.
func ReadComposeFiles(inspect ContainerInspect) []ComposeFile {
	paths := SplitComposeConfigFiles(inspect.Config.Labels[LabelComposeConfigFiles])
	files := make([]ComposeFile, 0, len(paths))
	for _, path := range paths {
		content, err := os.ReadFile(path)
		files = append(files, ComposeFile{Path: path, Content: content, Err: err})
	}
	return files
}

// SplitComposeConfigFiles splits the comma-separated config_files label.
func SplitComposeConfigFiles(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// BuildRecreate builds the create request for the raw path.
//
// Only the image changes: the container name, Cmd/Entrypoint/User/WorkingDir,
// HostConfig (ports, mounts, restart policy, SecurityOpt, ExtraHosts), the
// NetworkingConfig (aliases and static IP) and every label are copied verbatim.
// Environment entries equal to the old image's default take the new image's
// value; entries the user changed are kept.
func BuildRecreate(old ContainerInspect, oldImage, newImage ImageInspect) (ContainerCreateRequest, error) {
	config := old.Config
	if config.Image == "" {
		config.Image = strings.TrimSpace(old.Image)
	}
	config.Image = imageReference(newImage)
	if config.Image == "" {
		return ContainerCreateRequest{}, fmt.Errorf("新镜像没有可用的镜像引用")
	}
	config.Env = mergeImageEnv(config.Env, oldImage.Config.Env, newImage.Config.Env)

	hostConfig := old.HostConfig
	if len(hostConfig) == 0 || string(hostConfig) == "null" {
		hostConfig = json.RawMessage(`{}`)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(hostConfig, &probe); err != nil {
		return ContainerCreateRequest{}, fmt.Errorf("解析旧容器 HostConfig 失败: %w", err)
	}

	request := ContainerCreateRequest{
		Name:             strings.TrimPrefix(strings.TrimSpace(old.Name), "/"),
		ContainerConfig:  config,
		HostConfig:       append(json.RawMessage(nil), hostConfig...),
		NetworkingConfig: recreateNetworking(old.NetworkSettings),
	}
	return request, nil
}

// imageReference picks the reference to use for a rebuilt container.
func imageReference(image ImageInspect) string {
	for _, tag := range image.RepoTags {
		if tag = strings.TrimSpace(tag); tag != "" && tag != "<none>:<none>" {
			return tag
		}
	}
	return strings.TrimSpace(image.ID)
}

// mergeImageEnv replaces env entries whose value equals the old image default
// with the corresponding new image default. Everything else is preserved.
func mergeImageEnv(oldEnv, oldDefaults, newDefaults []string) []string {
	oldDefault := parseEnv(oldDefaults)
	newDefault := parseEnv(newDefaults)
	merged := make([]string, 0, len(oldEnv))
	for _, entry := range oldEnv {
		key, value, ok := splitEnv(entry)
		if ok {
			if defaultOld, has := oldDefault[key]; has && defaultOld == value {
				if defaultNew, hasNew := newDefault[key]; hasNew {
					merged = append(merged, key+"="+defaultNew)
					continue
				}
			}
		}
		merged = append(merged, entry)
	}
	return merged
}

func parseEnv(entries []string) map[string]string {
	out := make(map[string]string, len(entries))
	for _, entry := range entries {
		if key, value, ok := splitEnv(entry); ok {
			out[key] = value
		}
	}
	return out
}

func splitEnv(entry string) (string, string, bool) {
	idx := strings.IndexByte(entry, '=')
	if idx <= 0 {
		return "", "", false
	}
	return entry[:idx], entry[idx+1:], true
}

// recreateNetworking copies the aliases and static addresses of every network.
func recreateNetworking(settings ContainerNetworkSettings) *ContainerNetworkingConfig {
	if len(settings.Networks) == 0 {
		return nil
	}
	names := make([]string, 0, len(settings.Networks))
	for name := range settings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)

	endpoints := make(map[string]*ContainerEndpointSettings, len(names))
	for _, name := range names {
		network := settings.Networks[name]
		endpoint := &ContainerEndpointSettings{
			Aliases:    append([]string(nil), network.Aliases...),
			IPAMConfig: network.IPAMConfig,
		}
		if endpoint.IPAMConfig == nil && strings.TrimSpace(network.IPAddress) != "" {
			endpoint.IPAMConfig = &NetworkIPAM{IPv4Address: network.IPAddress}
		}
		endpoints[name] = endpoint
	}
	return &ContainerNetworkingConfig{EndpointsConfig: endpoints}
}

// ComposeProject returns the Compose project, working directory, service and
// files of the panel container.
type ComposeProject struct {
	Project    string
	WorkingDir string
	Service    string
	Files      []string
}

// ComposeProjectOf extracts the Compose coordinates from the labels.
func ComposeProjectOf(inspect ContainerInspect) ComposeProject {
	labels := inspect.Config.Labels
	return ComposeProject{
		Project:    strings.TrimSpace(labels[LabelComposeProject]),
		WorkingDir: strings.TrimSpace(labels[LabelComposeWorkingDir]),
		Service:    strings.TrimSpace(labels[LabelComposeService]),
		Files:      SplitComposeConfigFiles(labels[LabelComposeConfigFiles]),
	}
}
