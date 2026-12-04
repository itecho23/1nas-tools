package selfupdate

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// DockerAPI is the part of the Docker Engine API the docker Update_Helper
// depends on (Requirement 12.6). *host.DockerClient implements it and
// FakeDocker is the in-memory implementation used by tests.
type DockerAPI interface {
	ImagePull(ctx context.Context, ref string) error
	ImageInspect(ctx context.Context, ref string, out any) error
	ContainerCreate(ctx context.Context, name string, body []byte) (string, error)
	ContainerStart(ctx context.Context, id string) error
	ContainerStop(ctx context.Context, id string, timeout time.Duration) error
	ContainerRename(ctx context.Context, id, newName string) error
	ContainerRemove(ctx context.Context, id string, force bool) error
	ContainerInspect(ctx context.Context, id string, out any) error
}

// Labels read from Docker inspect responses and written on the helper
// container.
const (
	LabelComposeProject     = "com.docker.compose.project"
	LabelComposeWorkingDir  = "com.docker.compose.project.working_dir"
	LabelComposeConfigFiles = "com.docker.compose.project.config_files"
	LabelComposeService     = "com.docker.compose.service"
	LabelRole               = "io.1nas-tools.role"
	LabelUpdateID           = "io.1nas-tools.update-id"
	LabelImageVersion       = "org.opencontainers.image.version"

	// RoleUpdateHelper marks the one-shot container that recreates the panel.
	RoleUpdateHelper = "update-helper"
	// HelperContainerPrefix is the name prefix of the helper container.
	HelperContainerPrefix = "1nas-tools-update-"
	// PreviousContainerPrefix prefixes the renamed old panel container.
	PreviousContainerPrefix = "1nas-tools-prev-"
	// DockerSocketPath is the default bind mount of the Docker API socket.
	DockerSocketPath = "/var/run/docker.sock"
	// DefaultPanelPort is used for the health check when the old container
	// does not declare a TCP port.
	DefaultPanelPort = 9080
)

// ContainerInspect is the subset of GET /containers/{id}/json used to rebuild
// the panel container. Unmodelled HostConfig fields are preserved verbatim.
type ContainerInspect struct {
	ID              string                   `json:"Id"`
	Name            string                   `json:"Name"`
	Image           string                   `json:"Image"`
	State           ContainerState           `json:"State"`
	Config          ContainerConfig          `json:"Config"`
	HostConfig      json.RawMessage          `json:"HostConfig"`
	Mounts          []ContainerMount         `json:"Mounts"`
	NetworkSettings ContainerNetworkSettings `json:"NetworkSettings"`
}

// ContainerState is the runtime state of a container.
type ContainerState struct {
	Status   string `json:"Status"`
	Running  bool   `json:"Running"`
	ExitCode int    `json:"ExitCode"`
	Error    string `json:"Error,omitempty"`
}

// ContainerConfig mirrors the fields of the Docker container Config object
// that must survive a rebuild. Every field is copied verbatim.
type ContainerConfig struct {
	Hostname     string              `json:"Hostname,omitempty"`
	Domainname   string              `json:"Domainname,omitempty"`
	User         string              `json:"User,omitempty"`
	AttachStdin  bool                `json:"AttachStdin,omitempty"`
	AttachStdout bool                `json:"AttachStdout,omitempty"`
	AttachStderr bool                `json:"AttachStderr,omitempty"`
	Tty          bool                `json:"Tty,omitempty"`
	OpenStdin    bool                `json:"OpenStdin,omitempty"`
	StdinOnce    bool                `json:"StdinOnce,omitempty"`
	Env          []string            `json:"Env,omitempty"`
	Cmd          []string            `json:"Cmd,omitempty"`
	Healthcheck  json.RawMessage     `json:"Healthcheck,omitempty"`
	Image        string              `json:"Image,omitempty"`
	Volumes      map[string]struct{} `json:"Volumes,omitempty"`
	WorkingDir   string              `json:"WorkingDir,omitempty"`
	Entrypoint   []string            `json:"Entrypoint,omitempty"`
	MacAddress   string              `json:"MacAddress,omitempty"`
	OnBuild      []string            `json:"OnBuild,omitempty"`
	Labels       map[string]string   `json:"Labels,omitempty"`
	StopSignal   string              `json:"StopSignal,omitempty"`
	StopTimeout  *int                `json:"StopTimeout,omitempty"`
	Shell        []string            `json:"Shell,omitempty"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts,omitempty"`
}

// ContainerMount is one bind/volume mount.
type ContainerMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name,omitempty"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	Driver      string `json:"Driver,omitempty"`
	Mode        string `json:"Mode,omitempty"`
	RW          bool   `json:"RW"`
	Propagation string `json:"Propagation,omitempty"`
}

// ContainerNetworkSettings is the network section of inspect.
type ContainerNetworkSettings struct {
	Networks map[string]ContainerNetwork `json:"Networks"`
}

// ContainerNetwork is one attached network as reported by inspect.
type ContainerNetwork struct {
	Aliases     []string          `json:"Aliases,omitempty"`
	NetworkID   string            `json:"NetworkID,omitempty"`
	EndpointID  string            `json:"EndpointID,omitempty"`
	Gateway     string            `json:"Gateway,omitempty"`
	IPAddress   string            `json:"IPAddress,omitempty"`
	IPPrefixLen int               `json:"IPPrefixLen,omitempty"`
	MacAddress  string            `json:"MacAddress,omitempty"`
	IPAMConfig  *NetworkIPAM      `json:"IPAMConfig,omitempty"`
	Links       []string          `json:"Links,omitempty"`
	DriverOpts  map[string]string `json:"DriverOpts,omitempty"`
}

// NetworkIPAM is the requested static address of an endpoint.
type NetworkIPAM struct {
	IPv4Address  string   `json:"IPv4Address,omitempty"`
	IPv6Address  string   `json:"IPv6Address,omitempty"`
	LinkLocalIPs []string `json:"LinkLocalIPs,omitempty"`
}

// ImageInspect is the subset of GET /images/{name}/json used here.
type ImageInspect struct {
	ID           string      `json:"Id"`
	RepoTags     []string    `json:"RepoTags"`
	Architecture string      `json:"Architecture"`
	OS           string      `json:"Os"`
	Config       ImageConfig `json:"Config"`
}

// ImageConfig is the image defaults needed to merge environment variables.
type ImageConfig struct {
	Env        []string          `json:"Env"`
	Labels     map[string]string `json:"Labels"`
	Cmd        []string          `json:"Cmd"`
	Entrypoint []string          `json:"Entrypoint"`
}

// ContainerCreateRequest is the body of POST /containers/create. The embedded
// Config fields are flattened by encoding/json and HostConfig is passed through
// untouched so ports, mounts, restart policy and security options survive.
type ContainerCreateRequest struct {
	// Name is the create API's ?name= query value; it is not part of the body.
	Name string `json:"-"`
	ContainerConfig
	HostConfig       json.RawMessage            `json:"HostConfig,omitempty"`
	NetworkingConfig *ContainerNetworkingConfig `json:"NetworkingConfig,omitempty"`
}

// ContainerNetworkingConfig is the NetworkingConfig field of a create request.
type ContainerNetworkingConfig struct {
	EndpointsConfig map[string]*ContainerEndpointSettings `json:"EndpointsConfig,omitempty"`
}

// ContainerEndpointSettings preserves Aliases and the static IP of an endpoint.
type ContainerEndpointSettings struct {
	Aliases    []string     `json:"Aliases,omitempty"`
	IPAMConfig *NetworkIPAM `json:"IPAMConfig,omitempty"`
}

// Body encodes req as the Docker create payload.
func (req ContainerCreateRequest) Body() ([]byte, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// TargetImageRef returns the image reference to pull for target: the repository
// part of currentRef plus ":"+target. When currentRef has no recognisable
// repository (for example it is a bare image ID) fallback is used unchanged.
func TargetImageRef(currentRef, target, fallback string) string {
	currentRef = strings.TrimSpace(currentRef)
	target = strings.TrimSpace(target)
	fallback = strings.TrimSpace(fallback)
	if currentRef == "" || target == "" {
		return fallback
	}
	if strings.HasPrefix(currentRef, "sha256:") || looksLikeImageID(currentRef) {
		return fallback
	}
	repo := strings.TrimSpace(stripImageTag(currentRef))
	if repo == "" || looksLikeImageID(repo) {
		return fallback
	}
	return repo + ":" + target
}

// stripImageTag removes a trailing :tag or @digest from ref.
func stripImageTag(ref string) string {
	if ref == "" {
		return ""
	}
	if at := strings.Index(ref, "@"); at >= 0 {
		return ref[:at]
	}
	lastSlash := strings.LastIndex(ref, "/")
	lastColon := strings.LastIndex(ref, ":")
	if lastColon > lastSlash {
		return ref[:lastColon]
	}
	return ref
}

// looksLikeImageID reports whether ref is a bare image ID rather than a name.
func looksLikeImageID(ref string) bool {
	if strings.HasPrefix(ref, "sha256:") {
		return true
	}
	if len(ref) < 12 || strings.ContainsAny(ref, "./") {
		return false
	}
	for _, r := range ref {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// VersionMatches reports whether two version strings name the same release,
// tolerating a leading "v" and surrounding whitespace.
func VersionMatches(got, want string) bool {
	normalize := func(v string) string {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "v")
		return v
	}
	return normalize(got) == normalize(want)
}
