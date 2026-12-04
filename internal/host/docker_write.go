package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Write operations on the Docker Engine API used by the docker Update_Helper
// (Requirement 12.6). They share the request plumbing below and are kept on
// the long-lived HTTP client because image pulls and container stops can take
// far longer than a read.

// httpRequest performs one Docker API request. body is nil, []byte or any value
// that is JSON encoded. out may be nil.
func (c *DockerClient) httpRequest(ctx context.Context, client *http.Client, method, path string, body any, out any) ([]byte, error) {
	var reader io.Reader
	switch value := body.(type) {
	case nil:
	case []byte:
		reader = bytes.NewReader(value)
	case string:
		reader = strings.NewReader(value)
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("编码 docker API 请求失败: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return nil, err
	}
	if reader != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, fmt.Errorf("docker API %s %s 返回 HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("解析 docker API %s 响应失败: %w", path, err)
		}
	}
	return data, nil
}

// longClient returns the HTTP client without a fixed timeout; callers pass a
// context that bounds the operation.
func (c *DockerClient) longClient() *http.Client {
	if c.long != nil {
		return c.long
	}
	return c.http
}

// ImagePull pulls ref into the local image store. The response is a stream of
// JSON progress messages; a message with an "error" field fails the pull.
func (c *DockerClient) ImagePull(ctx context.Context, ref string) error {
	fromImage, tag := splitImageRef(ref)
	if fromImage == "" {
		return errors.New("镜像引用为空")
	}
	path := "/images/create?fromImage=" + url.QueryEscape(fromImage)
	if tag != "" {
		path += "&tag=" + url.QueryEscape(tag)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.longClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return fmt.Errorf("拉取镜像 %s 返回 HTTP %d: %s", ref, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	decoder := json.NewDecoder(resp.Body)
	for {
		var message struct {
			Error  string `json:"error"`
			Status string `json:"status"`
		}
		if err := decoder.Decode(&message); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("读取镜像 %s 拉取结果失败: %w", ref, err)
		}
		if message.Error != "" {
			return fmt.Errorf("拉取镜像 %s 失败: %s", ref, message.Error)
		}
	}
}

// splitImageRef splits an image reference into the value for fromImage and the
// tag for tag. Digest references keep the digest in fromImage.
func splitImageRef(ref string) (string, string) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", ""
	}
	if strings.Contains(ref, "@") {
		return ref, ""
	}
	lastSlash := strings.LastIndex(ref, "/")
	lastColon := strings.LastIndex(ref, ":")
	if lastColon > lastSlash {
		return ref[:lastColon], ref[lastColon+1:]
	}
	return ref, "latest"
}

// ImageInspect decodes GET /images/{name}/json into out.
func (c *DockerClient) ImageInspect(ctx context.Context, ref string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := "/images/" + url.PathEscape(strings.TrimSpace(ref)) + "/json"
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodGet, path, nil, out)
	return err
}

// ContainerCreate creates a container from body (the Docker create payload)
// and returns its ID. Warnings are ignored.
func (c *DockerClient) ContainerCreate(ctx context.Context, name string, body []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	path := "/containers/create"
	if strings.TrimSpace(name) != "" {
		path += "?name=" + url.QueryEscape(strings.TrimSpace(name))
	}
	var response struct {
		ID       string   `json:"Id"`
		Warnings []string `json:"Warnings"`
	}
	if _, err := c.httpRequest(ctx, c.longClient(), http.MethodPost, path, body, &response); err != nil {
		return "", err
	}
	if strings.TrimSpace(response.ID) == "" {
		return "", errors.New("docker 创建容器未返回容器 ID")
	}
	return response.ID, nil
}

// ContainerStart starts a created container. An already running container is
// treated as success (Docker answers 304).
func (c *DockerClient) ContainerStart(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	path := "/containers/" + url.PathEscape(id) + "/start"
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodPost, path, nil, nil)
	return err
}

// ContainerStop stops a container, waiting up to timeout for it to exit.
func (c *DockerClient) ContainerStop(ctx context.Context, id string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	seconds := int(timeout / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	path := "/containers/" + url.PathEscape(id) + fmt.Sprintf("/stop?t=%d", seconds)
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodPost, path, nil, nil)
	return err
}

// ContainerRestart restarts a container, waiting up to timeout for graceful stop.
func (c *DockerClient) ContainerRestart(ctx context.Context, id string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	seconds := int(timeout / time.Second)
	if seconds < 0 {
		seconds = 0
	}
	path := "/containers/" + url.PathEscape(id) + fmt.Sprintf("/restart?t=%d", seconds)
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodPost, path, nil, nil)
	return err
}

// ContainerLogs reads container logs via GET /containers/{id}/logs.
func (c *DockerClient) ContainerLogs(ctx context.Context, id string, query url.Values) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	path := "/containers/" + url.PathEscape(strings.TrimSpace(id)) + "/logs"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return c.httpRequest(ctx, c.longClient(), http.MethodGet, path, nil, nil)
}

// ContainerRename renames a container.
func (c *DockerClient) ContainerRename(ctx context.Context, id, newName string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := "/containers/" + url.PathEscape(id) + "/rename?name=" + url.QueryEscape(strings.TrimSpace(newName))
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodPost, path, nil, nil)
	return err
}

// ContainerRemove removes a container. force also removes a running one.
func (c *DockerClient) ContainerRemove(ctx context.Context, id string, force bool) error {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	path := "/containers/" + url.PathEscape(id)
	if force {
		path += "?force=1"
	}
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodDelete, path, nil, nil)
	return err
}

// ContainerInspect decodes GET /containers/{id}/json into out.
func (c *DockerClient) ContainerInspect(ctx context.Context, id string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path := "/containers/" + url.PathEscape(strings.TrimSpace(id)) + "/json"
	_, err := c.httpRequest(ctx, c.longClient(), http.MethodGet, path, nil, out)
	return err
}
