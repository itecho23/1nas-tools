package ports

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

type dockerPort struct {
	IP          string "json:\"IP\""
	PrivatePort int    "json:\"PrivatePort\""
	PublicPort  int    "json:\"PublicPort\""
	Type        string "json:\"Type\""
}

type dockerContainer struct {
	Names  []string          "json:\"Names\""
	Labels map[string]string "json:\"Labels\""
	Ports  []dockerPort      "json:\"Ports\""
}

type dockerHTTPClient struct {
	http *http.Client
	base string
}

func newDockerHTTPClient(dockerHost string) (*dockerHTTPClient, error) {
	host := strings.TrimSpace(dockerHost)
	if host == "" {
		return nil, fmt.Errorf("ports: DOCKER_HOST 未配置")
	}
	if strings.HasPrefix(host, "unix://") {
		socket := strings.TrimPrefix(host, "unix://")
		dialer := &net.Dialer{Timeout: 2 * time.Second}
		transport := &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socket)
			},
		}
		return &dockerHTTPClient{http: &http.Client{Transport: transport, Timeout: 5 * time.Second}, base: "http://docker"}, nil
	}
	if strings.HasPrefix(host, "tcp://") {
		return &dockerHTTPClient{http: &http.Client{Timeout: 5 * time.Second}, base: "http://" + strings.TrimPrefix(host, "tcp://")}, nil
	}
	if strings.HasPrefix(host, "http://") || strings.HasPrefix(host, "https://") {
		return &dockerHTTPClient{http: &http.Client{Timeout: 5 * time.Second}, base: strings.TrimRight(host, "/")}, nil
	}
	return nil, fmt.Errorf("ports: 不支持的 DOCKER_HOST %q", dockerHost)
}

func (client *dockerHTTPClient) get(ctx context.Context, path string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, client.base+path, nil)
	if err != nil {
		return err
	}
	response, err := client.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("Docker API %s 返回 HTTP %d: %s", path, response.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("解析 Docker API %s 响应失败: %w", path, err)
	}
	return nil
}

// CollectDockerPorts lists published ports of all containers, including
// stopped containers, so a stopped container still blocks its host port until
// it is removed.
func CollectDockerPorts(ctx context.Context, dockerHost string) ([]Binding, error) {
	client, err := newDockerHTTPClient(dockerHost)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var containers []dockerContainer
	if err := client.get(probeCtx, "/containers/json?all=1", &containers); err != nil {
		return nil, err
	}
	bindings := make([]Binding, 0, 16)
	for _, container := range containers {
		owner := strings.TrimSpace(container.Labels["io.app-panel.instance"])
		if owner == "" && len(container.Names) > 0 {
			owner = strings.TrimPrefix(container.Names[0], "/")
		}
		for _, port := range container.Ports {
			if port.PublicPort < 1 || port.PublicPort > 65535 {
				continue
			}
			bindings = append(bindings, Binding{
				Port:     port.PublicPort,
				Protocol: NormalizeProtocol(port.Type),
				IP:       strings.TrimSpace(port.IP),
				Source:   "docker",
				Owner:    owner,
			})
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].Port != bindings[j].Port {
			return bindings[i].Port < bindings[j].Port
		}
		return bindings[i].Protocol < bindings[j].Protocol
	})
	return bindings, nil
}
