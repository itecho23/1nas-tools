// Package updates keeps the panel current: it refreshes the signed remote
// application catalog and checks for new panel releases. Both read the same
// publication roots (GitHub Pages, jsDelivr, user mirrors) and trust content
// only after verification, so any mirror is as safe as the origin.
package updates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Fetcher downloads small documents with strict limits.
type Fetcher struct {
	Client    *http.Client
	UserAgent string
}

// NewHTTPClient returns the default client: honours HTTP(S)_PROXY, bounded
// timeouts and at most 3 redirects (jsDelivr and Pages redirect to
// canonical paths).
func NewHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   90 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("重定向次数过多")
			}
			if req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
				return errors.New("拒绝从 https 重定向到 http")
			}
			return nil
		},
	}
}

// ErrTooLarge is returned when a response exceeds its size limit.
var ErrTooLarge = errors.New("响应超过大小上限")

// Get downloads rawURL, failing for non-200 responses and bodies larger than
// limit bytes.
func (f Fetcher) Get(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	client := f.Client
	if client == nil {
		client = NewHTTPClient()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	agent := f.UserAgent
	if agent == "" {
		agent = "1NAS-TOOLS"
	}
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", redact(rawURL), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s 返回 HTTP %d", redact(rawURL), resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("%s: %w", redact(rawURL), ErrTooLarge)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", redact(rawURL), err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s: %w", redact(rawURL), ErrTooLarge)
	}
	return data, nil
}

// join resolves rel against a publication root.
func join(base, rel string) (string, error) {
	root, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(root.Path, "/") {
		root.Path += "/"
	}
	ref, err := url.Parse(rel)
	if err != nil {
		return "", err
	}
	return root.ResolveReference(ref).String(), nil
}

func redact(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	parsed.User = nil
	parsed.RawQuery = ""
	return parsed.String()
}
