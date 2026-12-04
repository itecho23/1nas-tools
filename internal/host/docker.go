package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// DockerClient is a minimal Docker Engine API client over a unix socket,
// tcp:// or http(s):// endpoint. It is safe for concurrent use.
type DockerClient struct {
	http *http.Client
	// long is the same transport without a fixed timeout; write operations
	// (image pull, container stop) bound themselves through the request
	// context instead.
	long *http.Client
	base string
}

// NewDockerClient dials the Docker API described by dockerHost.
func NewDockerClient(dockerHost string) (*DockerClient, error) {
	host := strings.TrimSpace(dockerHost)
	if host == "" {
		return nil, fmt.Errorf("DOCKER_HOST 未配置")
	}
	if strings.HasPrefix(host, "unix://") {
		socket := strings.TrimPrefix(host, "unix://")
		dialer := &net.Dialer{Timeout: 2 * time.Second}
		transport := &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
		}
		return &DockerClient{
			http: &http.Client{Transport: transport, Timeout: 4 * time.Second},
			long: &http.Client{Transport: transport},
			base: "http://docker",
		}, nil
	}
	if strings.HasPrefix(host, "tcp://") {
		return &DockerClient{
			http: &http.Client{Timeout: 4 * time.Second},
			long: &http.Client{},
			base: "http://" + strings.TrimPrefix(host, "tcp://"),
		}, nil
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return &DockerClient{
			http: &http.Client{Timeout: 4 * time.Second},
			long: &http.Client{},
			base: strings.TrimRight(host, "/"),
		}, nil
	}
	return nil, fmt.Errorf("不支持的 DOCKER_HOST %q", host)
}

// Get performs a GET against the Docker API and optionally decodes the JSON
// body into out. Paths are relative to the API version root, e.g.
// "/containers/{id}/json".
func (c *DockerClient) Get(ctx context.Context, path string, out any) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("docker API %s 返回 HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, fmt.Errorf("解析 docker API %s 响应失败: %w", path, err)
		}
	}
	return body, nil
}

func (c *DockerClient) ping(ctx context.Context) error {
	body, err := c.Get(ctx, "/_ping", nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(body)) != "OK" {
		return fmt.Errorf("docker ping 返回异常响应")
	}
	return nil
}

type dockerVersionInfo struct {
	Version    string `json:"Version"`
	APIVersion string `json:"ApiVersion"`
}

type dockerInfo struct {
	ServerVersion     string `json:"ServerVersion"`
	StorageDriver     string `json:"Driver"`
	DockerRootDir     string `json:"DockerRootDir"`
	ContainersRunning int    `json:"ContainersRunning"`
	ContainersStopped int    `json:"ContainersStopped"`
	ContainersPaused  int    `json:"ContainersPaused"`
}

type dockerContainerSummary struct {
	State  string `json:"State"`
	Status string `json:"Status"`
}

// ProbeDocker checks the Docker API and returns its summary. The error is
// only non-nil when the daemon cannot be reached at all.
func ProbeDocker(ctx context.Context, dockerHost string) (DockerStatus, error) {
	client, err := NewDockerClient(dockerHost)
	if err != nil {
		return DockerStatus{Error: err.Error()}, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if err := client.ping(probeCtx); err != nil {
		return DockerStatus{Error: err.Error()}, err
	}
	status := DockerStatus{Available: true}
	if version, err := client.getVersion(probeCtx); err == nil {
		status.Version = version.Version
		status.APIVersion = version.APIVersion
	}
	if info, err := client.getInfo(probeCtx); err == nil {
		status.StorageDriver = info.StorageDriver
		status.RootDir = info.DockerRootDir
		status.ContainersRunning = info.ContainersRunning
		status.ContainersStopped = info.ContainersStopped
	}
	if containers, err := client.listContainers(probeCtx); err == nil {
		running, stopped, abnormal := classifyContainers(containers)
		status.ContainersRunning = running
		status.ContainersStopped = stopped
		status.ContainersAbnormal = abnormal
	}
	return status, nil
}

func classifyContainers(containers []dockerContainerSummary) (running, stopped, abnormal int) {
	for _, container := range containers {
		state := strings.ToLower(strings.TrimSpace(container.State))
		statusText := strings.ToLower(strings.TrimSpace(container.Status))
		switch state {
		case "running":
			if strings.Contains(statusText, "(unhealthy)") {
				abnormal++
			} else {
				running++
			}
		case "restarting", "dead", "removing":
			abnormal++
		case "exited":
			if exitedAbnormally(statusText) {
				abnormal++
			} else {
				stopped++
			}
		default:
			stopped++
		}
	}
	return running, stopped, abnormal
}

func exitedAbnormally(statusText string) bool {
	idx := strings.Index(statusText, "exited (")
	if idx < 0 {
		return false
	}
	rest := statusText[idx+len("exited ("):]
	end := strings.IndexByte(rest, ')')
	if end <= 0 {
		return false
	}
	code := strings.TrimSpace(rest[:end])
	return code != "" && code != "0"
}

func (c *DockerClient) listContainers(ctx context.Context) ([]dockerContainerSummary, error) {
	var containers []dockerContainerSummary
	if _, err := c.Get(ctx, "/containers/json?all=1", &containers); err != nil {
		return nil, err
	}
	return containers, nil
}

func (c *DockerClient) getVersion(ctx context.Context) (*dockerVersionInfo, error) {
	var info dockerVersionInfo
	if _, err := c.Get(ctx, "/version", &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (c *DockerClient) getInfo(ctx context.Context) (*dockerInfo, error) {
	var info dockerInfo
	if _, err := c.Get(ctx, "/info", &info); err != nil {
		return nil, err
	}
	return &info, nil
}
