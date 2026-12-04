package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	// artifactDialTimeout / TLS / Header timeouts keep unreachable hosts fast to fail.
	artifactDialTimeout           = 12 * time.Second
	artifactTLSHandshakeTimeout   = 12 * time.Second
	artifactResponseHeaderTimeout = 25 * time.Second

	// artifactIdleTimeout aborts a download if no bytes arrive for this long.
	artifactIdleTimeout = 25 * time.Second

	// artifactSlowCheckAfter and artifactMinFallbackSpeed switch away from a
	// severely throttled source when fallback mirrors are still available.
	artifactSlowCheckAfter   = 18 * time.Second
	artifactMinFallbackSpeed = 40 << 10 // 40 KiB/s

	// Per-attempt total time limits.
	smallFileAttemptTimeout = 35 * time.Second
	archiveAttemptTimeout   = 8 * time.Minute

	// artifactMaxRedirects accommodates GitHub Releases + CDN / mirror hops.
	artifactMaxRedirects = 8
)

var (
	errDownloadStalled = errors.New("下载长时间无响应")
	errDownloadTooSlow = errors.New("下载速度过慢，切换备用镜像")
)

// DownloadProgressCallback reports downloaded bytes and total bytes (-1 if unknown).
type DownloadProgressCallback func(downloaded, total int64)

// NewArtifactHTTPClient returns an HTTP client tuned for streaming large
// release artifacts over slow or unstable links: bounded connect/TLS/header
// timeouts, no tight whole-body Client.Timeout, HTTPS-only redirects (up to 8
// hops), and HTTP(S)_PROXY environment support.
func NewArtifactHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: artifactDialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   artifactTLSHandshakeTimeout,
		ResponseHeaderTimeout: artifactResponseHeaderTimeout,
		MaxIdleConns:          8,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   0, // managed per-read via stall/slow/context timers
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= artifactMaxRedirects {
				return errors.New("重定向次数过多")
			}
			if req.URL.Scheme != "https" {
				return errors.New("拒绝重定向到非 https 地址")
			}
			return nil
		},
	}
}

type downloadConfig struct {
	client            *http.Client
	idleTimeout       time.Duration
	attemptTimeout    time.Duration
	slowCheckAfter    time.Duration
	minFallbackSpeed  int64
	hasMoreCandidates bool
	allowResume       bool
	expectBinary      bool
	onProgress        DownloadProgressCallback
}

// downloadToFileResilient downloads rawURL to destPath with:
//   - HTTPS-only validation
//   - HTML error-page rejection (common on rate-limited/broken public proxies)
//   - Idle/stall watchdog (aborts if no bytes arrive for idleTimeout)
//   - Optional slow-speed cutover when fallback mirrors remain
//   - Up to 1 HTTP Range resume retry if a mid-stream transfer drops after
//     partial progress and the server honors 206 Partial Content
func downloadToFileResilient(ctx context.Context, rawURL, destPath string, limit int64, cfg downloadConfig) (int64, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return 0, fmt.Errorf("拒绝非 https 地址 %q", rawURL)
	}
	client := cfg.client
	if client == nil {
		client = NewArtifactHTTPClient()
	}
	idleTimeout := cfg.idleTimeout
	if idleTimeout <= 0 {
		idleTimeout = artifactIdleTimeout
	}
	attemptTimeout := cfg.attemptTimeout
	if attemptTimeout <= 0 {
		attemptTimeout = archiveAttemptTimeout
	}

	attemptCtx, cancelAttempt := context.WithTimeout(ctx, attemptTimeout)
	defer cancelAttempt()

	file, err := os.OpenFile(destPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, err
	}

	var written int64
	var totalSize int64 = -1
	startTime := time.Now()
	maxPasses := 1
	if cfg.allowResume {
		maxPasses = 2
	}

	var lastErr error
	for pass := 0; pass < maxPasses; pass++ {
		resuming := pass > 0 && written > 0
		nextWritten, contentTotal, resumableErr := streamHTTPPass(attemptCtx, client, rawURL, parsed, file, written, limit, startTime, idleTimeout, cfg, resuming)
		written = nextWritten
		if contentTotal > 0 {
			totalSize = contentTotal
		}
		if resumableErr == nil {
			lastErr = nil
			break
		}
		lastErr = resumableErr
		if !cfg.allowResume || written == 0 || attemptCtx.Err() != nil {
			break
		}
		if errors.Is(resumableErr, errDownloadTooSlow) || errors.Is(resumableErr, errDownloadStalled) {
			break
		}
		if totalSize > 0 && written >= totalSize {
			break
		}
		// Only retry once via Range when partial bytes were received.
	}

	if syncErr := file.Sync(); lastErr == nil && syncErr != nil {
		lastErr = syncErr
	}
	if closeErr := file.Close(); lastErr == nil && closeErr != nil {
		lastErr = closeErr
	}
	if lastErr != nil {
		_ = os.Remove(destPath)
		return written, lastErr
	}
	if written <= 0 {
		_ = os.Remove(destPath)
		return 0, errors.New("下载内容为空")
	}
	return written, nil
}

func streamHTTPPass(
	ctx context.Context,
	client *http.Client,
	rawURL string,
	parsed *url.URL,
	file *os.File,
	offset int64,
	limit int64,
	startTime time.Time,
	idleTimeout time.Duration,
	cfg downloadConfig,
	resuming bool,
) (int64, int64, error) {
	reqCtx, cancelReq := context.WithCancel(ctx)
	defer cancelReq()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return offset, -1, fmt.Errorf("构造下载请求失败：%w", err)
	}
	req.Header.Set("User-Agent", "1NAS-TOOLS")
	req.Header.Set("Cache-Control", "no-cache")
	if resuming && offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	resp, err := client.Do(req)
	if err != nil {
		return offset, -1, fmt.Errorf("下载 %s 失败：%w", parsed.Redacted(), err)
	}
	defer func() { _ = resp.Body.Close() }()

	var totalSize int64 = -1
	if resuming {
		if resp.StatusCode == http.StatusPartialContent {
			if resp.ContentLength > 0 {
				totalSize = offset + resp.ContentLength
			}
		} else if resp.StatusCode == http.StatusOK {
			// Server ignored Range header; restart from offset 0 cleanly.
			if err := file.Truncate(0); err != nil {
				return offset, -1, err
			}
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return offset, -1, err
			}
			offset = 0
			totalSize = resp.ContentLength
		} else {
			return offset, -1, fmt.Errorf("断点续传 %s 返回 HTTP %d", parsed.Redacted(), resp.StatusCode)
		}
	} else {
		if resp.StatusCode != http.StatusOK {
			return offset, -1, fmt.Errorf("下载 %s 返回 HTTP %d", parsed.Redacted(), resp.StatusCode)
		}
		totalSize = resp.ContentLength
	}

	contentType := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "text/html") {
		return offset, totalSize, fmt.Errorf("镜像 %s 返回 HTML 页面而非发布文件", parsed.Redacted())
	}
	if totalSize > limit {
		return offset, totalSize, fmt.Errorf("下载 %s 超过大小上限", parsed.Redacted())
	}

	// Watchdog monitors idle stalls and (when fallback mirrors exist) slow throughput.
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())
	var totalWritten atomic.Int64
	totalWritten.Store(offset)
	var watchdogReason atomic.Pointer[error]

	watchDone := make(chan struct{})
	go func() {
		tickInterval := time.Second
		if idleTimeout < tickInterval {
			tickInterval = idleTimeout / 2
			if tickInterval < 5*time.Millisecond {
				tickInterval = 5 * time.Millisecond
			}
		}
		ticker := time.NewTicker(tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchDone:
				return
			case <-reqCtx.Done():
				return
			case now := <-ticker.C:
				last := time.Unix(0, lastActivity.Load())
				if now.Sub(last) >= idleTimeout {
					reason := errDownloadStalled
					watchdogReason.CompareAndSwap(nil, &reason)
					cancelReq()
					return
				}
				if cfg.hasMoreCandidates && cfg.slowCheckAfter > 0 && cfg.minFallbackSpeed > 0 {
					elapsed := now.Sub(startTime)
					if elapsed >= cfg.slowCheckAfter {
						bytesSoFar := totalWritten.Load()
						bytesPerSec := float64(bytesSoFar) / elapsed.Seconds()
						if bytesPerSec < float64(cfg.minFallbackSpeed) {
							reason := errDownloadTooSlow
							watchdogReason.CompareAndSwap(nil, &reason)
							cancelReq()
							return
						}
					}
				}
			}
		}
	}()
	defer close(watchDone)

	buf := make([]byte, 32<<10)
	var passWritten int64
	remaining := limit - offset + 1
	limited := io.LimitReader(resp.Body, remaining)
	lastProgressAt := time.Time{}

	for {
		n, readErr := limited.Read(buf)
		if n > 0 {
			lastActivity.Store(time.Now().UnixNano())
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				return offset + passWritten, totalSize, fmt.Errorf("写入下载文件失败：%w", writeErr)
			}
			passWritten += int64(n)
			curTotal := offset + passWritten
			totalWritten.Store(curTotal)
			if curTotal > limit {
				return curTotal, totalSize, fmt.Errorf("下载 %s 超过大小上限", parsed.Redacted())
			}
			if cfg.onProgress != nil && (lastProgressAt.IsZero() || time.Since(lastProgressAt) >= 800*time.Millisecond) {
				lastProgressAt = time.Now()
				cfg.onProgress(curTotal, totalSize)
			}
		}
		if readErr == io.EOF {
			curTotal := offset + passWritten
			if cfg.onProgress != nil {
				cfg.onProgress(curTotal, totalSize)
			}
			// Guard against silent truncated body when Content-Length is known.
			if totalSize > 0 && curTotal < totalSize {
				return curTotal, totalSize, fmt.Errorf("下载 %s 未完成（已接收 %d / %d 字节）：%w", parsed.Redacted(), curTotal, totalSize, io.ErrUnexpectedEOF)
			}
			return curTotal, totalSize, nil
		}
		if readErr != nil {
			curTotal := offset + passWritten
			if ptr := watchdogReason.Load(); ptr != nil {
				return curTotal, totalSize, fmt.Errorf("下载 %s 失败：%w", parsed.Redacted(), *ptr)
			}
			return curTotal, totalSize, fmt.Errorf("下载 %s 失败：%w", parsed.Redacted(), readErr)
		}
	}
}
