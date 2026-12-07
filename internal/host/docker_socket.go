package host

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// DefaultDockerSocket is the conventional Linux Docker daemon socket.
const DefaultDockerSocket = "/var/run/docker.sock"

// ResolveDockerHost determines the Docker daemon endpoint to dial.
//
// Precedence:
//  1. Explicit caller-provided host (e.g. PANEL_DOCKER_HOST / flag)
//  2. Standard DOCKER_HOST environment variable
//  3. Active Docker CLI context endpoint (~/.docker/config.json currentContext)
//  4. First existing local Unix socket across Linux & macOS runtimes
//     (/var/run/docker.sock, Docker Desktop, OrbStack, Colima, Rancher Desktop,
//     Lima, rootless XDG_RUNTIME_DIR)
//  5. Fallback "unix:///var/run/docker.sock"
func ResolveDockerHost(explicit string) string {
	if h := strings.TrimSpace(explicit); h != "" {
		return h
	}
	if h := strings.TrimSpace(os.Getenv("DOCKER_HOST")); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return resolveDockerHostWithEnv(home, os.Getenv("XDG_RUNTIME_DIR"))
}

// DefaultDockerHost resolves the best available Docker endpoint for the host.
func DefaultDockerHost() string {
	return ResolveDockerHost("")
}

func resolveDockerHostWithEnv(home, xdgRuntimeDir string) string {
	if home != "" {
		if ctxHost := readDockerContextHost(home); ctxHost != "" {
			if isUsableDockerEndpoint(ctxHost) {
				return ctxHost
			}
		}
	}
	for _, sock := range candidateDockerSockets(home, xdgRuntimeDir) {
		if isUnixSocket(sock) {
			return "unix://" + sock
		}
	}
	return "unix://" + DefaultDockerSocket
}

func candidateDockerSockets(home, xdgRuntimeDir string) []string {
	candidates := []string{DefaultDockerSocket}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".docker", "run", "docker.sock"),          // Docker Desktop (macOS)
			filepath.Join(home, ".orbstack", "run", "docker.sock"),        // OrbStack (macOS)
			filepath.Join(home, ".colima", "default", "docker.sock"),      // Colima (macOS)
			filepath.Join(home, ".colima", "docker.sock"),                 // Colima legacy
			filepath.Join(home, ".rd", "docker.sock"),                     // Rancher Desktop (macOS)
			filepath.Join(home, ".lima", "docker", "sock", "docker.sock"), // Lima (macOS)
			filepath.Join(home, ".docker", "desktop", "docker.sock"),      // Docker Desktop (Linux)
		)
	}
	if xdg := strings.TrimSpace(xdgRuntimeDir); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "docker.sock")) // Rootless Docker
	}
	return candidates
}

// readDockerContextHost inspects ~/.docker/config.json for currentContext and
// returns its configured Docker endpoint (when non-default).
func readDockerContextHost(home string) string {
	cfgPath := filepath.Join(home, ".docker", "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return ""
	}
	var cfg struct {
		CurrentContext string `json:"currentContext"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return ""
	}
	ctxName := strings.TrimSpace(cfg.CurrentContext)
	if ctxName == "" || ctxName == "default" {
		return ""
	}
	sum := sha256.Sum256([]byte(ctxName))
	metaPath := filepath.Join(home, ".docker", "contexts", "meta", hex.EncodeToString(sum[:]), "meta.json")
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		return ""
	}
	var meta struct {
		Endpoints struct {
			Docker struct {
				Host string `json:"Host"`
			} `json:"docker"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.Endpoints.Docker.Host)
}

func isUsableDockerEndpoint(endpoint string) bool {
	if strings.HasPrefix(endpoint, "unix://") {
		return isUnixSocket(strings.TrimPrefix(endpoint, "unix://"))
	}
	return strings.HasPrefix(endpoint, "tcp://") || strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://")
}

func isUnixSocket(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSocket != 0
}
