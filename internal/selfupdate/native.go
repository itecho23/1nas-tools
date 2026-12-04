package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/release"
	"github.com/itecho23/1nas-tools/internal/updates"
	"github.com/itecho23/1nas-tools/internal/version"
)

// Native update constants (Requirements 11.4–11.8, 12.3–12.5, 12.9, 12.10).
const (
	// NativeHelperName is the copy of the panel binary the launcher runs.
	NativeHelperName = "1nas-tools.helper"
	// NativeServiceName is the default systemd unit of a native install.
	NativeServiceName = "1nas-tools"
	// NativeBinaryName is the installed binary inside <Install_Dir>/bin.
	NativeBinaryName = "1nas-tools"

	// NativeMaxArtifactSize caps every downloaded file and the extracted
	// binary at 200 MiB.
	NativeMaxArtifactSize int64 = 200 << 20

	nativeHeartbeatInterval = 5 * time.Second
	nativePollInterval      = 2 * time.Second
	nativeHealthTimeout     = 60 * time.Second
	nativeLogLines          = 50
)

// Exit codes of `self-update` (design 二进制命令行): 0 success, 1 failed and
// rolled back, 2 failed without changing the installation.
const (
	NativeExitSucceeded  = 0
	NativeExitRolledBack = 1
	NativeExitFailed     = 2
)

// Fault injection points used by tests; production never installs a Fault.
const (
	faultDownloadSums      = "download-sums"
	faultDownloadSignature = "download-signature"
	faultDownloadArchive   = "download-archive"
	faultVerifySignature   = "verify-signature"
	faultVerifyDigest      = "verify-digest"
	faultVerifyManifest    = "verify-manifest"
	faultExtract           = "extract"
	faultVersion           = "version"
	faultStop              = "stop"
	faultSnapshot          = "snapshot"
	faultReplace           = "replace"
	faultStart             = "start"
	faultHealth            = "health"
	faultRollbackHealth    = "rollback-health"
)

// NativeRunner executes external programs with an argv array (never a shell).
type NativeRunner interface {
	Run(ctx context.Context, name string, args ...string) (stdout, stderr []byte, err error)
}

// ExecNativeRunner runs programs with os/exec.
type ExecNativeRunner struct{}

// Run implements NativeRunner.
func (ExecNativeRunner) Run(ctx context.Context, name string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return []byte(stdout.String()), []byte(stderr.String()), err
}

// NativeDownloadFunc downloads rawURL into dest, failing when the body exceeds
// limit bytes.
type NativeDownloadFunc func(ctx context.Context, rawURL string, dest io.Writer, limit int64) (int64, error)

// NativeHealthStatus is the subset of /healthz the helper checks.
type NativeHealthStatus struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

// NativeHealthChecker performs one health probe.
type NativeHealthChecker func(ctx context.Context) (NativeHealthStatus, error)

// NativeOptions configures RunNative. Zero values select the production
// defaults; tests replace Runner, Download, Health and the timeouts.
type NativeOptions struct {
	// StatePath is <Data_Dir>/updates/current.json written by the panel.
	StatePath string
	// Target is the version to install; empty falls back to state.To.
	Target string
	// Service is the systemd unit name; defaults to 1nas-tools.
	Service string
	// HealthURL is the /healthz endpoint; ignored when Health is set.
	HealthURL string
	// InstallDir is the install prefix containing bin/1nas-tools.
	InstallDir string
	// BinaryName overrides bin/1nas-tools (tests).
	BinaryName string

	Runner   NativeRunner
	Download NativeDownloadFunc
	Health   NativeHealthChecker

	// Keys verifies SHA256SUMS.sig; defaults to signing.TrustedKeys.
	Keys signing.Keyring

	// ReleaseMirrors overrides built-in GitHub release fallback proxies.
	// Nil uses ReleaseMirrorsFromEnv(); an empty non-nil slice disables them.
	ReleaseMirrors []string
	// Arch overrides runtime.GOARCH for local manifest verification (tests).
	Arch string

	Now               func() time.Time
	HeartbeatInterval time.Duration
	PollInterval      time.Duration
	HealthTimeout     time.Duration
	IdleTimeout       time.Duration
	SlowCheckAfter    time.Duration
	MinFallbackSpeed  int64
	AttemptTimeout    time.Duration
	LogLines          int
	HTTPClient        *http.Client

	// Fault injects a failure at a named point (tests only).
	Fault func(point string) error
}

// NativeResult reports the final phase and process exit code.
type NativeResult struct {
	ExitCode int
	Phase    string
	Err      error
}

func (o NativeOptions) withDefaults() NativeOptions {
	if o.Service == "" {
		o.Service = NativeServiceName
	}
	if o.BinaryName == "" {
		o.BinaryName = NativeBinaryName
	}
	if o.Runner == nil {
		o.Runner = ExecNativeRunner{}
	}
	if o.Health == nil && o.HealthURL != "" {
		o.Health = NewHTTPHealthChecker(o.HTTPClient, o.HealthURL)
	}
	if o.Arch == "" {
		o.Arch = runtime.GOARCH
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = nativeHeartbeatInterval
	}
	if o.PollInterval <= 0 {
		o.PollInterval = nativePollInterval
	}
	if o.HealthTimeout <= 0 {
		o.HealthTimeout = nativeHealthTimeout
	}
	if o.LogLines <= 0 {
		o.LogLines = nativeLogLines
	}
	if o.InstallDir == "" {
		if exe, err := os.Executable(); err == nil {
			o.InstallDir = filepath.Dir(filepath.Dir(exe))
		}
	}
	return o
}

func (o NativeOptions) fault(point string) error {
	if o.Fault == nil {
		return nil
	}
	return o.Fault(point)
}

// NewHTTPDownloadFunc returns an HTTPS-only downloader tuned for release
// artifacts (no tight whole-body timeout, up to 8 HTTPS redirects).
func NewHTTPDownloadFunc(client *http.Client) NativeDownloadFunc {
	if client == nil {
		client = NewArtifactHTTPClient()
	}
	return func(ctx context.Context, rawURL string, dest io.Writer, limit int64) (int64, error) {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme != "https" {
			return 0, fmt.Errorf("拒绝非 https 地址 %q", rawURL)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return 0, fmt.Errorf("构造下载请求失败：%w", err)
		}
		req.Header.Set("User-Agent", "1NAS-TOOLS")
		req.Header.Set("Cache-Control", "no-cache")
		resp, err := client.Do(req)
		if err != nil {
			return 0, fmt.Errorf("下载 %s 失败：%w", parsed.Redacted(), err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return 0, fmt.Errorf("下载 %s 返回 HTTP %d", parsed.Redacted(), resp.StatusCode)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/html") {
			return 0, fmt.Errorf("镜像 %s 返回 HTML 页面而非发布文件", parsed.Redacted())
		}
		if resp.ContentLength > limit {
			return 0, fmt.Errorf("下载 %s 超过大小上限", parsed.Redacted())
		}
		written, err := io.Copy(dest, io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return written, fmt.Errorf("下载 %s 失败：%w", parsed.Redacted(), err)
		}
		if written > limit {
			return written, fmt.Errorf("下载 %s 超过大小上限", parsed.Redacted())
		}
		return written, nil
	}
}

// NewHTTPHealthChecker probes rawURL until it answers or the per-request
// timeout expires.
func NewHTTPHealthChecker(client *http.Client, rawURL string) NativeHealthChecker {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return func(ctx context.Context) (NativeHealthStatus, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return NativeHealthStatus{}, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return NativeHealthStatus{}, err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return NativeHealthStatus{}, err
		}
		if resp.StatusCode != http.StatusOK {
			return NativeHealthStatus{}, fmt.Errorf("健康检查返回 HTTP %d", resp.StatusCode)
		}
		var status NativeHealthStatus
		if err := json.Unmarshal(body, &status); err != nil {
			return NativeHealthStatus{}, fmt.Errorf("解析健康检查响应失败：%w", err)
		}
		return status, nil
	}
}

// RunNative executes the native Update_Helper: download, verify, extract,
// stop/snapshot/swap/start, health check and rollback. It never touches
// application containers; only systemctl, journalctl and the new binary are
// executed (Requirements 11.4–11.8, 12.9).
func RunNative(ctx context.Context, opts NativeOptions) NativeResult {
	opts = opts.withDefaults()

	if opts.StatePath == "" {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: errors.New("缺少更新状态文件路径")}
	}
	if filepath.Base(opts.StatePath) != CurrentFileName {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: fmt.Errorf("更新状态文件必须是 %s", CurrentFileName)}
	}
	if opts.Health == nil {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: errors.New("缺少健康检查地址")}
	}
	if opts.Keys == nil {
		keys, err := signing.TrustedKeys()
		if err != nil {
			return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: fmt.Errorf("加载内置公钥失败：%w", err)}
		}
		opts.Keys = keys
	}

	store := NewAt(filepath.Dir(opts.StatePath), WithClock(opts.Now))
	state, err := store.Current()
	if err != nil {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: err}
	}
	if state == nil {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: errors.New("更新状态文件不存在")}
	}

	target := strings.TrimSpace(opts.Target)
	if target == "" {
		target = state.To
	}
	if target == "" {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: errors.New("缺少目标版本")}
	}
	if state.To != "" && state.To != target {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: fmt.Errorf("目标版本 %s 与状态文件中的 %s 不一致", target, state.To)}
	}
	if _, err := version.ParseSemver(target); err != nil {
		return NativeResult{ExitCode: NativeExitFailed, Phase: PhaseFailed, Err: fmt.Errorf("目标版本 %q 不是合法版本号", target)}
	}

	h := &nativeHelper{
		opts:   opts,
		store:  store,
		state:  *state,
		target: target,
		stop:   make(chan struct{}),
	}
	h.state.Mode = "native"
	h.state.Method = "native"

	h.startHeartbeat()
	defer h.stopHeartbeat()

	result := h.run(ctx)
	h.cleanupStaging()
	result.Phase = h.phase()
	return result
}

// nativeHelper is the stateful executor for one native update.
type nativeHelper struct {
	opts        NativeOptions
	store       *Store
	target      string
	archivePath string

	mu    sync.Mutex
	state UpdateState

	stop chan struct{}
	wg   sync.WaitGroup
}

func (h *nativeHelper) phase() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.Phase
}

func (h *nativeHelper) startHeartbeat() {
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		ticker := time.NewTicker(h.opts.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-h.stop:
				return
			case <-ticker.C:
				h.touch()
			}
		}
	}()
}

func (h *nativeHelper) stopHeartbeat() {
	close(h.stop)
	h.wg.Wait()
}

// touch refreshes heartbeatAt without changing the phase.
func (h *nativeHelper) touch() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.state.HeartbeatAt = h.opts.Now().UTC()
	_ = h.store.WriteCurrent(h.state)
}

// setState updates the phase, optional error, heartbeat and finished time. A
// terminal phase is also appended to history.json so the panel (which may not
// restart after a helper failure that happened before the service was stopped)
// and the auto-update scheduler see the result. AppendHistory dedupes by ID, so
// the panel's later Reconcile stays idempotent.
func (h *nativeHelper) setState(phase, errMsg string, finished bool) {
	h.mu.Lock()
	h.state.Phase = phase
	if errMsg != "" {
		h.state.Error = errMsg
	}
	now := h.opts.Now().UTC()
	h.state.HeartbeatAt = now
	if finished {
		h.state.FinishedAt = &now
	}
	state := h.state
	h.mu.Unlock()

	_ = h.store.WriteCurrent(state)
	if finished {
		_ = h.store.AppendHistory(state.Record())
	}
}

func (h *nativeHelper) setLog(text string) {
	h.mu.Lock()
	h.state.Log = text
	state := h.state
	h.mu.Unlock()
	_ = h.store.WriteCurrent(state)
}

func (h *nativeHelper) setMethod(method string) {
	h.mu.Lock()
	h.state.Method = method
	h.state.HeartbeatAt = h.opts.Now().UTC()
	state := h.state
	h.mu.Unlock()
	_ = h.store.WriteCurrent(state)
}

func (h *nativeHelper) builtinReleaseMirrors() []string {
	if h.opts.ReleaseMirrors != nil {
		return h.opts.ReleaseMirrors
	}
	return ReleaseMirrorsFromEnv()
}

// binaryPath is <Install_Dir>/bin/<BinaryName>.
func (h *nativeHelper) binaryPath() string {
	return filepath.Join(h.opts.InstallDir, "bin", h.opts.BinaryName)
}

func (h *nativeHelper) stagingDir() string { return h.store.StagingDir() }

func (h *nativeHelper) dataDir() string { return filepath.Dir(h.store.Dir()) }

func (h *nativeHelper) cleanupStaging() {
	_ = os.RemoveAll(h.stagingDir())
	if h.state.LocalPackage != nil {
		if uploadDir, ok := h.safeUploadSubdir(h.state.LocalPackage.ArchivePath); ok {
			_ = os.RemoveAll(uploadDir)
		}
	}
}

// safeUploadSubdir returns the immediate subdirectory under <Data_Dir>/updates/uploads/
// containing path, or ("", false) when path is outside UploadsDir.
func (h *nativeHelper) safeUploadSubdir(target string) (string, bool) {
	uploadsRoot := filepath.Clean(h.store.UploadsDir())
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(uploadsRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 || parts[0] == "" || parts[0] == "." || parts[0] == ".." {
		return "", false
	}
	return filepath.Join(uploadsRoot, parts[0]), true
}

func (h *nativeHelper) validateUploadPath(target string) error {
	if _, ok := h.safeUploadSubdir(target); !ok {
		return fmt.Errorf("本地更新文件路径无效：%q", target)
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("读取本地更新文件失败：%w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("本地更新文件不是普通文件：%q", filepath.Base(target))
	}
	return nil
}

func (h *nativeHelper) run(ctx context.Context) NativeResult {
	if err := h.download(ctx); err != nil {
		return h.failUnchanged(err)
	}
	if err := h.verify(); err != nil {
		return h.failUnchanged(err)
	}
	newBinary, err := h.extract()
	if err != nil {
		return h.failUnchanged(err)
	}
	if err := h.checkVersion(ctx, newBinary); err != nil {
		return h.failUnchanged(err)
	}

	// From here on the service is stopped and must be brought back up.
	if err := h.install(ctx, newBinary); err != nil {
		return h.failAfterStop(err)
	}
	if err := h.startService(ctx); err != nil {
		return h.rollback(ctx, fmt.Errorf("启动新版本失败：%w", err))
	}
	if err := h.waitHealthy(ctx, h.target, faultHealth, PhaseHealth); err != nil {
		return h.rollback(ctx, err)
	}
	h.setState(PhaseSucceeded, "", true)
	return NativeResult{ExitCode: NativeExitSucceeded}
}

// download fetches SHA256SUMS, its signature and the release archive from the
// signed manifest stored in current.json (automatically falling back across
// configured download mirrors and built-in GitHub accelerators), or prepares a
// pre-uploaded local package when LocalPackage is set.
func (h *nativeHelper) download(ctx context.Context) error {
	h.setState(PhaseDownloading, "", false)

	if local := h.state.LocalPackage; local != nil {
		if err := h.store.Ensure(); err != nil {
			return err
		}
		if err := h.validateUploadPath(local.ArchivePath); err != nil {
			return err
		}
		for _, extra := range []string{local.SumsPath, local.SignaturePath, local.ManifestPath, local.ManifestSigPath} {
			if extra != "" {
				if err := h.validateUploadPath(extra); err != nil {
					return err
				}
			}
		}
		h.archivePath = local.ArchivePath
		h.setMethod("native · 本地安装包")
		return nil
	}

	asset, checksums := h.state.Asset, h.state.Checksums
	if asset == nil || checksums == nil {
		return errors.New("更新状态缺少发布信息")
	}
	if err := requireHTTPS(checksums.URL); err != nil {
		return err
	}
	if err := requireHTTPS(checksums.SignatureURL); err != nil {
		return err
	}
	if err := requireHTTPS(asset.URL); err != nil {
		return err
	}
	if err := h.store.Ensure(); err != nil {
		return err
	}

	var attemptLogs []string
	preferredKey := ""

	if err := h.opts.fault(faultDownloadSums); err != nil {
		return fmt.Errorf("下载 SHA256SUMS 失败：%w", err)
	}
	sumsPath := filepath.Join(h.stagingDir(), "SHA256SUMS")
	sumsKey, err := h.fetchWithFallback(ctx, "SHA256SUMS", checksums.URL, sumsPath, false, preferredKey, &attemptLogs, func(path string) error {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		_, parseErr := release.ParseSums(data)
		return parseErr
	})
	if err != nil {
		return fmt.Errorf("下载 SHA256SUMS 失败：%w", err)
	}
	preferredKey = sumsKey

	if err := h.opts.fault(faultDownloadSignature); err != nil {
		return fmt.Errorf("下载 SHA256SUMS.sig 失败：%w", err)
	}
	sigPath := filepath.Join(h.stagingDir(), "SHA256SUMS.sig")
	sigKey, err := h.fetchWithFallback(ctx, "SHA256SUMS.sig", checksums.SignatureURL, sigPath, false, preferredKey, &attemptLogs, func(path string) error {
		sumsBytes, readErr := os.ReadFile(sumsPath)
		if readErr != nil {
			return readErr
		}
		sigBytes, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		_, verifyErr := release.VerifySums(sumsBytes, sigBytes, h.opts.Keys)
		return verifyErr
	})
	if err != nil {
		return fmt.Errorf("下载 SHA256SUMS.sig 失败：%w", err)
	}
	if sigKey != "" {
		preferredKey = sigKey
	}

	name, err := archiveName(asset.Name)
	if err != nil {
		return err
	}
	if err := h.opts.fault(faultDownloadArchive); err != nil {
		return fmt.Errorf("下载安装包失败：%w", err)
	}
	archivePath := filepath.Join(h.stagingDir(), name)
	if _, err := h.fetchWithFallback(ctx, name, asset.URL, archivePath, true, preferredKey, &attemptLogs, func(path string) error {
		if strings.TrimSpace(asset.SHA256) == "" {
			return nil
		}
		return release.VerifyFile(map[string]string{name: asset.SHA256}, name, path)
	}); err != nil {
		return fmt.Errorf("下载安装包失败：%w", err)
	}
	h.archivePath = archivePath
	return nil
}

// fetchWithFallback tries each candidate mirror in order. When more than one
// candidate exists and validate is non-nil (and no test fault injection is
// active), mirror responses that fail format/checksum validation are discarded
// so broken or HTML-intercepted mirrors seamlessly fail over to the next source.
func (h *nativeHelper) fetchWithFallback(
	ctx context.Context,
	label string,
	originURL string,
	dest string,
	isArchive bool,
	preferredKey string,
	logs *[]string,
	validate func(path string) error,
) (string, error) {
	candidates := BuildDownloadCandidates(originURL, h.state.DownloadMirrors, h.state.PublicationMirrors, h.builtinReleaseMirrors())
	if len(candidates) == 0 {
		return "", fmt.Errorf("发布信息中的下载地址 %q 无效", originURL)
	}
	candidates = preferCandidateKey(candidates, preferredKey)

	validatePerSource := len(candidates) > 1 && validate != nil && h.opts.Fault == nil
	var lastErr error
	for idx, cand := range candidates {
		hasMore := idx < len(candidates)-1
		if len(candidates) > 1 || cand.Key != "direct" {
			h.setMethod("native · " + cand.Label)
		}
		err := h.fetchCandidate(ctx, cand, dest, isArchive, hasMore)
		if err == nil && validatePerSource {
			if valErr := validate(dest); valErr != nil {
				_ = os.Remove(dest)
				err = fmt.Errorf("镜像 %s 内容校验未通过：%w", cand.Label, valErr)
			}
		}
		if err == nil {
			*logs = append(*logs, fmt.Sprintf("✓ %s：%s", label, cand.Label))
			if idx > 0 {
				h.setLog(strings.Join(*logs, "\n"))
			}
			return cand.Key, nil
		}
		lastErr = err
		*logs = append(*logs, fmt.Sprintf("✗ %s（%s）：%v", label, cand.Label, err))
		if ctx.Err() != nil {
			break
		}
	}
	if len(*logs) > 0 {
		h.setLog(strings.Join(*logs, "\n"))
	}
	if len(candidates) == 1 {
		return "", lastErr
	}
	return "", fmt.Errorf("已尝试 %d 个下载源均失败（最后错误：%w）；可在「软件更新」添加下载镜像或手动上传安装包", len(candidates), lastErr)
}

func (h *nativeHelper) fetchCandidate(ctx context.Context, cand DownloadCandidate, dest string, isArchive, hasMore bool) error {
	if h.opts.Download != nil {
		return h.fetchToFile(ctx, cand.URL, dest)
	}
	attemptTimeout := h.opts.AttemptTimeout
	if attemptTimeout <= 0 {
		if isArchive {
			attemptTimeout = archiveAttemptTimeout
		} else {
			attemptTimeout = smallFileAttemptTimeout
		}
	}
	cfg := downloadConfig{
		client:            h.opts.HTTPClient,
		idleTimeout:       h.opts.IdleTimeout,
		attemptTimeout:    attemptTimeout,
		hasMoreCandidates: hasMore,
		allowResume:       isArchive,
		expectBinary:      isArchive,
	}
	if isArchive {
		cfg.slowCheckAfter = h.opts.SlowCheckAfter
		if cfg.slowCheckAfter <= 0 {
			cfg.slowCheckAfter = artifactSlowCheckAfter
		}
		cfg.minFallbackSpeed = h.opts.MinFallbackSpeed
		if cfg.minFallbackSpeed <= 0 {
			cfg.minFallbackSpeed = artifactMinFallbackSpeed
		}
		cfg.onProgress = func(downloaded, total int64) {
			if total > 0 {
				h.setMethod(fmt.Sprintf("native · %s（%s / %s）", cand.Label, formatBytesHuman(downloaded), formatBytesHuman(total)))
			} else {
				h.setMethod(fmt.Sprintf("native · %s（已下载 %s）", cand.Label, formatBytesHuman(downloaded)))
			}
		}
	}
	_, err := downloadToFileResilient(ctx, cand.URL, dest, NativeMaxArtifactSize, cfg)
	return err
}

// fetchToFile downloads rawURL into a new file below staging using opts.Download.
func (h *nativeHelper) fetchToFile(ctx context.Context, rawURL, dest string) error {
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	written, err := h.opts.Download(ctx, rawURL, file, NativeMaxArtifactSize)
	if syncErr := file.Sync(); err == nil && syncErr != nil {
		err = syncErr
	}
	if closeErr := file.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(dest)
		return err
	}
	if written <= 0 {
		_ = os.Remove(dest)
		return errors.New("下载内容为空")
	}
	return nil
}

// verify checks the signature, the archive digest and the manifest version.
func (h *nativeHelper) verify() error {
	h.setState(PhaseVerifying, "", false)
	if local := h.state.LocalPackage; local != nil {
		return h.verifyLocal(local)
	}
	asset := h.state.Asset
	sumsPath := filepath.Join(h.stagingDir(), "SHA256SUMS")
	sigPath := filepath.Join(h.stagingDir(), "SHA256SUMS.sig")

	sumsBytes, err := os.ReadFile(sumsPath)
	if err != nil {
		return fmt.Errorf("读取 SHA256SUMS 失败：%w", err)
	}
	sigBytes, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("读取 SHA256SUMS.sig 失败：%w", err)
	}
	sums, err := release.ParseSums(sumsBytes)
	if err != nil {
		return err
	}

	if err := h.opts.fault(faultVerifySignature); err != nil {
		return fmt.Errorf("SHA256SUMS 签名校验失败：%w", err)
	}
	if _, err := release.VerifySums(sumsBytes, sigBytes, h.opts.Keys); err != nil {
		return fmt.Errorf("SHA256SUMS 签名校验失败：%w", err)
	}

	name, err := archiveName(asset.Name)
	if err != nil {
		return err
	}
	if err := h.opts.fault(faultVerifyDigest); err != nil {
		return fmt.Errorf("安装包摘要校验失败：%w", err)
	}
	if err := release.VerifyFile(sums, name, h.archivePath); err != nil {
		return err
	}

	// The signed manifest digest must match the signed checksum file.
	if err := h.opts.fault(faultVerifyManifest); err != nil {
		return fmt.Errorf("发布信息校验失败：%w", err)
	}
	got, ok := sums[name]
	if !ok {
		return fmt.Errorf("%s 不在 SHA256SUMS 中", name)
	}
	if !strings.EqualFold(got, asset.SHA256) {
		return fmt.Errorf("SHA256SUMS 中 %s 的摘要与发布信息不一致", name)
	}
	archiveVersion, err := versionFromArchiveName(name)
	if err != nil {
		return err
	}
	if cmp, err := version.CompareSemver(archiveVersion, h.target); err != nil || cmp != 0 {
		return fmt.Errorf("安装包版本 %s 与目标版本 %s 不一致", archiveVersion, h.target)
	}
	return nil
}

// verifyLocal cryptographically verifies a user-uploaded archive against the
// built-in Ed25519 keyring using either uploaded SHA256SUMS + SHA256SUMS.sig
// or the cached signed panel/latest.json + panel/latest.json.sig.
func (h *nativeHelper) verifyLocal(local *LocalPackageSpec) error {
	if err := h.validateUploadPath(local.ArchivePath); err != nil {
		return err
	}
	name, err := archiveName(filepath.Base(local.ArchivePath))
	if err != nil {
		return err
	}
	archiveVersion, err := versionFromArchiveName(name)
	if err != nil {
		return err
	}
	if cmp, err := version.CompareSemver(archiveVersion, h.target); err != nil || cmp != 0 {
		return fmt.Errorf("安装包版本 %s 与目标版本 %s 不一致", archiveVersion, h.target)
	}

	switch {
	case local.SumsPath != "" && local.SignaturePath != "":
		if err := h.validateUploadPath(local.SumsPath); err != nil {
			return err
		}
		if err := h.validateUploadPath(local.SignaturePath); err != nil {
			return err
		}
		sumsBytes, err := os.ReadFile(local.SumsPath)
		if err != nil {
			return fmt.Errorf("读取 SHA256SUMS 失败：%w", err)
		}
		sigBytes, err := os.ReadFile(local.SignaturePath)
		if err != nil {
			return fmt.Errorf("读取 SHA256SUMS.sig 失败：%w", err)
		}
		sums, err := release.ParseSums(sumsBytes)
		if err != nil {
			return err
		}
		if err := h.opts.fault(faultVerifySignature); err != nil {
			return fmt.Errorf("SHA256SUMS 签名校验失败：%w", err)
		}
		if _, err := release.VerifySums(sumsBytes, sigBytes, h.opts.Keys); err != nil {
			return fmt.Errorf("SHA256SUMS 签名校验失败：%w", err)
		}
		if err := h.opts.fault(faultVerifyDigest); err != nil {
			return fmt.Errorf("安装包摘要校验失败：%w", err)
		}
		if err := release.VerifyFile(sums, name, h.archivePath); err != nil {
			return err
		}
		return nil

	case local.ManifestPath != "" && local.ManifestSigPath != "":
		if err := h.validateUploadPath(local.ManifestPath); err != nil {
			return err
		}
		if err := h.validateUploadPath(local.ManifestSigPath); err != nil {
			return err
		}
		manifestBytes, err := os.ReadFile(local.ManifestPath)
		if err != nil {
			return fmt.Errorf("读取发布清单失败：%w", err)
		}
		sigBytes, err := os.ReadFile(local.ManifestSigPath)
		if err != nil {
			return fmt.Errorf("读取发布清单签名失败：%w", err)
		}
		if err := h.opts.fault(faultVerifySignature); err != nil {
			return fmt.Errorf("发布清单签名校验失败：%w", err)
		}
		if _, err := signing.VerifyDetached(manifestBytes, sigBytes, h.opts.Keys); err != nil {
			return fmt.Errorf("发布清单签名校验失败：%w", err)
		}
		var rel updates.Release
		if err := json.Unmarshal(manifestBytes, &rel); err != nil {
			return fmt.Errorf("发布清单格式错误：%w", err)
		}
		if cmp, err := version.CompareSemver(rel.Version, h.target); err != nil || cmp != 0 {
			return fmt.Errorf("发布清单版本 %s 与目标版本 %s 不一致", rel.Version, h.target)
		}
		asset := updates.SelectAsset(&rel, "linux", h.opts.Arch)
		if asset == nil {
			return fmt.Errorf("发布清单缺少 linux_%s 安装包信息", h.opts.Arch)
		}
		if asset.Name != name {
			return fmt.Errorf("上传文件名 %s 与发布清单中的 %s 不一致", name, asset.Name)
		}
		if err := h.opts.fault(faultVerifyDigest); err != nil {
			return fmt.Errorf("安装包摘要校验失败：%w", err)
		}
		if err := release.VerifyFile(map[string]string{name: asset.SHA256}, name, h.archivePath); err != nil {
			return err
		}
		return nil

	default:
		return errors.New("本地更新包缺少签名校验文件")
	}
}

// extract unpacks only <topdir>/1nas-tools from the archive.
func (h *nativeHelper) extract() (string, error) {
	if err := h.opts.fault(faultExtract); err != nil {
		return "", fmt.Errorf("解压安装包失败：%w", err)
	}
	dest := filepath.Join(h.stagingDir(), "1nas-tools.new")
	if err := extractNativeBinary(h.archivePath, dest, NativeMaxArtifactSize); err != nil {
		return "", err
	}
	return dest, nil
}

// checkVersion executes the new binary with --version.
func (h *nativeHelper) checkVersion(ctx context.Context, binaryPath string) error {
	if err := h.opts.fault(faultVersion); err != nil {
		return fmt.Errorf("新版本自检失败：%w", err)
	}
	stdout, stderr, err := h.opts.Runner.Run(ctx, binaryPath, "--version")
	if err != nil {
		return fmt.Errorf("新版本自检失败：%w（%s）", err, strings.TrimSpace(string(stderr)))
	}
	got := strings.TrimSpace(string(stdout))
	if got != h.target {
		return fmt.Errorf("新版本自检输出 %q，期望 %q", got, h.target)
	}
	return nil
}

// install stops the service, snapshots panel.db*, keeps .prev and atomically
// swaps the binary (design: stop → snapshot → replace → start).
func (h *nativeHelper) install(ctx context.Context, newBinary string) error {
	h.setState(PhaseInstalling, "", false)

	if err := h.opts.fault(faultStop); err != nil {
		return fmt.Errorf("停止服务失败：%w", err)
	}
	if _, stderr, err := h.opts.Runner.Run(ctx, "systemctl", "stop", h.opts.Service); err != nil {
		return fmt.Errorf("停止服务失败：%w（%s）", err, strings.TrimSpace(string(stderr)))
	}

	if err := h.opts.fault(faultSnapshot); err != nil {
		return fmt.Errorf("备份数据库失败：%w", err)
	}
	if err := snapshotDatabase(h.dataDir(), filepath.Join(h.stagingDir(), "db")); err != nil {
		return fmt.Errorf("备份数据库失败：%w", err)
	}

	if err := h.opts.fault(faultReplace); err != nil {
		return fmt.Errorf("替换二进制失败：%w", err)
	}
	if err := swapBinary(h.binaryPath(), newBinary); err != nil {
		return fmt.Errorf("替换二进制失败：%w", err)
	}
	return nil
}

func (h *nativeHelper) startService(ctx context.Context) error {
	h.setState(PhaseRestarting, "", false)
	if err := h.opts.fault(faultStart); err != nil {
		return err
	}
	if _, stderr, err := h.opts.Runner.Run(ctx, "systemctl", "start", h.opts.Service); err != nil {
		return fmt.Errorf("%w（%s）", err, strings.TrimSpace(string(stderr)))
	}
	return nil
}

// waitHealthy polls /healthz until status is ok and, when expectVersion is
// non-empty, the reported version matches. point is the fault injection name
// so the forward and rollback checks can fail independently.
func (h *nativeHelper) waitHealthy(ctx context.Context, expectVersion, point, phase string) error {
	h.setState(phase, "", false)
	if err := h.opts.fault(point); err != nil {
		return fmt.Errorf("健康检查失败：%w", err)
	}
	deadline := h.opts.Now().Add(h.opts.HealthTimeout)
	var last error
	for {
		status, err := h.opts.Health(ctx)
		if err == nil && status.Status == "ok" && (expectVersion == "" || status.Version == expectVersion) {
			return nil
		}
		if err != nil {
			last = err
		} else {
			last = fmt.Errorf("status=%q version=%q", status.Status, status.Version)
		}
		if !h.opts.Now().Before(deadline) {
			return fmt.Errorf("健康检查 %s 内未通过：%v", h.opts.HealthTimeout, last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(h.opts.PollInterval):
		}
	}
}

// rollback restores the previous binary and database snapshot, restarts the
// service and checks health again (design step R).
func (h *nativeHelper) rollback(ctx context.Context, cause error) NativeResult {
	h.setState(PhaseRollingBack, cause.Error(), false)
	_, _, _ = h.opts.Runner.Run(ctx, "systemctl", "stop", h.opts.Service)

	restoreErr := h.restore()
	_, stderr, startErr := h.opts.Runner.Run(ctx, "systemctl", "restart", h.opts.Service)
	logText := h.collectLog(ctx)
	if logText != "" {
		h.setLog(logText)
	}

	healthErr := error(nil)
	if startErr == nil && restoreErr == nil {
		healthErr = h.waitHealthy(ctx, "", faultRollbackHealth, PhaseRollingBack)
	}

	if restoreErr != nil || startErr != nil || healthErr != nil {
		reason := cause.Error()
		details := []string{"回滚后面板仍未恢复健康，需要人工处理"}
		if restoreErr != nil {
			details = append(details, fmt.Sprintf("恢复旧二进制或数据库失败：%v", restoreErr))
		}
		if startErr != nil {
			details = append(details, fmt.Sprintf("重启服务失败：%v（%s）", startErr, strings.TrimSpace(string(stderr))))
		}
		if healthErr != nil {
			details = append(details, fmt.Sprintf("健康检查失败：%v", healthErr))
		}
		details = append(details, fmt.Sprintf("请执行：sudo sh install.sh update --force；查看日志：journalctl -u %s -n 50 --no-pager", h.opts.Service))
		message := reason + "；" + strings.Join(details, "；")
		h.setState(PhaseFailed, message, true)
		return NativeResult{ExitCode: NativeExitRolledBack, Err: errors.New(message)}
	}

	message := fmt.Sprintf("%s；已回滚到旧版本，新版本运行期间（最多约 60 秒）写入的数据已丢弃", cause.Error())
	h.setState(PhaseRolledBack, message, true)
	return NativeResult{ExitCode: NativeExitRolledBack, Err: errors.New(message)}
}

// failUnchanged records a failure before the installation was modified.
func (h *nativeHelper) failUnchanged(err error) NativeResult {
	h.setState(PhaseFailed, err.Error(), true)
	return NativeResult{ExitCode: NativeExitFailed, Err: err}
}

// failAfterStop records a failure after the service was stopped: the old
// binary is still in place, so restart it and report exit 1.
func (h *nativeHelper) failAfterStop(err error) NativeResult {
	_, _, _ = h.opts.Runner.Run(context.Background(), "systemctl", "restart", h.opts.Service)
	message := err.Error()
	h.setState(PhaseFailed, message, true)
	return NativeResult{ExitCode: NativeExitRolledBack, Err: errors.New(message)}
}

// restore puts back the previous binary and the database snapshot.
func (h *nativeHelper) restore() error {
	binaryPath := h.binaryPath()
	prevPath := binaryPath + ".prev"
	if _, err := os.Stat(prevPath); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("找不到旧二进制 %s", prevPath)
	} else if err != nil {
		return err
	}
	if err := copyFileAtomic(prevPath, binaryPath, 0o755); err != nil {
		return err
	}
	return restoreDatabase(h.dataDir(), filepath.Join(h.stagingDir(), "db"))
}

// collectLog reads the last log lines from journalctl.
func (h *nativeHelper) collectLog(ctx context.Context) string {
	stdout, _, err := h.opts.Runner.Run(ctx, "journalctl", "-u", h.opts.Service, "-n", fmt.Sprint(h.opts.LogLines), "--no-pager")
	if err != nil {
		return ""
	}
	return string(stdout)
}

// requireHTTPS rejects download URLs that are not HTTPS.
func requireHTTPS(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return fmt.Errorf("发布信息中的下载地址 %q 不是 https 地址", rawURL)
	}
	return nil
}

// archiveName validates an asset file name and returns its base name.
func archiveName(name string) (string, error) {
	base := filepath.Base(name)
	if base == "." || base == "/" || base == "" || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("安装包文件名 %q 不合法", name)
	}
	if base != name {
		return "", fmt.Errorf("安装包文件名 %q 不合法", name)
	}
	if !strings.HasSuffix(base, ".tar.gz") {
		return "", fmt.Errorf("安装包 %q 不是 .tar.gz", base)
	}
	return base, nil
}

// versionFromArchiveName extracts <ver> from 1nas-tools_<ver>_linux_<arch>.tar.gz.
func versionFromArchiveName(name string) (string, error) {
	trimmed := strings.TrimSuffix(name, ".tar.gz")
	if !strings.HasPrefix(trimmed, NativeBinaryName+"_") {
		return "", fmt.Errorf("无法从安装包名 %q 识别版本号", name)
	}
	rest := strings.TrimPrefix(trimmed, NativeBinaryName+"_")
	index := strings.LastIndex(rest, "_linux_")
	if index <= 0 {
		return "", fmt.Errorf("无法从安装包名 %q 识别版本号", name)
	}
	return rest[:index], nil
}

// extractNativeBinary safely extracts the single <topdir>/1nas-tools regular
// file, rejecting links, absolute paths and ".." components.
func extractNativeBinary(archivePath, dest string, limit int64) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("打开安装包失败：%w", err)
	}
	defer func() { _ = file.Close() }()

	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("解压安装包失败：%w", err)
	}
	defer func() { _ = gzipReader.Close() }()

	reader := tar.NewReader(gzipReader)
	found := false
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取安装包失败：%w", err)
		}
		if header.Name == "" || path.IsAbs(header.Name) || strings.HasPrefix(header.Name, "/") || !filepath.IsLocal(filepath.FromSlash(header.Name)) {
			return fmt.Errorf("安装包包含不安全路径 %q", header.Name)
		}
		switch header.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg, tar.TypeRegA:
		default:
			// Reject symlinks, hard links, devices and other special entries.
			return fmt.Errorf("安装包包含不支持的条目 %q", header.Name)
		}
		clean := path.Clean(header.Name)
		parts := strings.Split(clean, "/")
		if len(parts) != 2 || parts[1] != NativeBinaryName {
			continue
		}
		if found {
			return fmt.Errorf("安装包包含多个 %s", NativeBinaryName)
		}
		written, err := writeLimited(dest, reader, limit)
		if err != nil {
			return err
		}
		_ = written
		found = true
	}
	if !found {
		return fmt.Errorf("安装包中缺少顶层目录下的 %s", NativeBinaryName)
	}
	return nil
}

// writeLimited writes r to path with mode 0755, fsyncing before close.
func writeLimited(dest string, r io.Reader, limit int64) (int64, error) {
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return 0, fmt.Errorf("写入新二进制失败：%w", err)
	}
	written, err := io.Copy(file, io.LimitReader(r, limit+1))
	if err == nil && written > limit {
		err = fmt.Errorf("安装包解压后超过大小上限")
	}
	if syncErr := file.Sync(); err == nil && syncErr != nil {
		err = syncErr
	}
	if chmodErr := file.Chmod(0o755); err == nil && chmodErr != nil {
		err = chmodErr
	}
	if closeErr := file.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(dest)
		return written, fmt.Errorf("写入新二进制失败：%w", err)
	}
	return written, nil
}

// swapBinary keeps the current binary as .prev and atomically installs newPath.
func swapBinary(binaryPath, newPath string) error {
	binDir := filepath.Dir(binaryPath)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	prevPath := binaryPath + ".prev"
	prevTemp := prevPath + ".new"
	if err := copyFileTo(binaryPath, prevTemp, 0o755); err != nil {
		return fmt.Errorf("保存旧二进制失败：%w", err)
	}
	if err := os.Rename(prevTemp, prevPath); err != nil {
		_ = os.Remove(prevTemp)
		return fmt.Errorf("保存旧二进制失败：%w", err)
	}

	newTemp := filepath.Join(binDir, "."+filepath.Base(binaryPath)+".new")
	if err := copyFileTo(newPath, newTemp, 0o755); err != nil {
		return fmt.Errorf("写入新二进制失败：%w", err)
	}
	if err := os.Rename(newTemp, binaryPath); err != nil {
		_ = os.Remove(newTemp)
		return fmt.Errorf("替换二进制失败：%w", err)
	}
	syncDir(binDir)
	return nil
}

// snapshotDatabase copies panel.db* into destDir.
func snapshotDatabase(dataDir, destDir string) error {
	if err := os.MkdirAll(destDir, 0o750); err != nil {
		return err
	}
	for _, name := range databaseFiles() {
		source := filepath.Join(dataDir, name)
		if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := copyFileTo(source, filepath.Join(destDir, name), 0o640); err != nil {
			return err
		}
	}
	return nil
}

// restoreDatabase overwrites panel.db* from the snapshot, removing files that
// did not exist when the snapshot was taken.
func restoreDatabase(dataDir, snapshotDir string) error {
	for _, name := range databaseFiles() {
		source := filepath.Join(snapshotDir, name)
		target := filepath.Join(dataDir, name)
		if _, err := os.Stat(source); err == nil {
			if err := copyFileAtomic(source, target, 0o640); err != nil {
				return err
			}
		} else if errors.Is(err, os.ErrNotExist) {
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		} else {
			return err
		}
	}
	return nil
}

func databaseFiles() []string {
	return []string{datalayout.DB, datalayout.DB + "-wal", datalayout.DB + "-shm"}
}

// copyFileAtomic copies src over dst via a temporary file and rename.
func copyFileAtomic(src, dst string, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	remove := true
	defer func() {
		if remove {
			_ = os.Remove(name)
		}
	}()

	source, err := os.Open(src)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, source)
	closeSourceErr := source.Close()
	if copyErr == nil && closeSourceErr != nil {
		copyErr = closeSourceErr
	}
	if copyErr == nil {
		copyErr = tmp.Sync()
	}
	if copyErr == nil {
		copyErr = tmp.Chmod(perm)
	}
	if closeErr := tmp.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return copyErr
	}
	if err := os.Rename(name, dst); err != nil {
		return err
	}
	remove = false
	syncDir(dir)
	return nil
}

// copyFileTo copies src to a fresh temp path (dst itself), fsyncing.
func copyFileTo(src, dst string, perm os.FileMode) error {
	source, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	file, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, source)
	if copyErr == nil {
		copyErr = file.Sync()
	}
	if copyErr == nil {
		copyErr = file.Chmod(perm)
	}
	if closeErr := file.Close(); copyErr == nil && closeErr != nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	return nil
}

func syncDir(dir string) {
	if handle, err := os.Open(dir); err == nil {
		_ = handle.Sync()
		_ = handle.Close()
	}
}

// digestBytes returns the lowercase hex SHA-256 of data (tests and callers
// that need to compare a manifest digest).
func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
