package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/version"
)

// Asset is one architecture-specific Release_Archive in panel/latest.json.
type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Checksums points at the signed SHA256SUMS file for a release.
type Checksums struct {
	URL          string `json:"url"`
	SignatureURL string `json:"signatureUrl"`
}

// Release is panel/latest.json, written (and signed) by the release workflow.
type Release struct {
	Version        string `json:"version"`
	PublishedAt    string `json:"publishedAt"`
	NotesURL       string `json:"notesUrl"`
	Image          string `json:"image"`
	UpgradeCommand string `json:"upgradeCommand"`
	// The fields below were added with native installs and in-app updates.
	// Older panels ignore them; the signature covers the whole document.
	UpgradeCommands map[string]string `json:"upgradeCommands,omitempty"`
	Assets          map[string]Asset  `json:"assets,omitempty"`
	Checksums       *Checksums        `json:"checksums,omitempty"`
	Prerelease      bool              `json:"prerelease"`
}

// AutoUpdateStatus is the automatic-update decision reported to the UI. The
// scheduler in internal/selfupdate fills it.
type AutoUpdateStatus struct {
	Enabled      bool       `json:"enabled"`
	Action       string     `json:"action,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	Target       string     `json:"target,omitempty"`
	NextWindowAt *time.Time `json:"nextWindowAt,omitempty"`
	// FailedError is the failure reason of the automatic update that paused
	// this target (Requirement 13.5); set with Reason "paused_after_failure".
	FailedError string `json:"failedError,omitempty"`
}

// UpdateStateView is the update in progress reported in PanelStatus.Current.
// It mirrors selfupdate.UpdateState field for field; the view exists because
// internal/selfupdate imports internal/updates (UpdateState embeds Asset and
// Checksums), so the dependency cannot point the other way.
type UpdateStateView struct {
	ID          string     `json:"id"`
	Mode        string     `json:"mode"`
	Trigger     string     `json:"trigger"`
	From        string     `json:"from"`
	To          string     `json:"to"`
	Phase       string     `json:"phase"`
	Method      string     `json:"method,omitempty"`
	StartedAt   time.Time  `json:"startedAt"`
	HeartbeatAt time.Time  `json:"heartbeatAt"`
	FinishedAt  *time.Time `json:"finishedAt,omitempty"`
	Error       string     `json:"error,omitempty"`
	Log         string     `json:"log,omitempty"`
	Asset       *Asset     `json:"asset,omitempty"`
	Checksums   *Checksums `json:"checksums,omitempty"`
	Image       string     `json:"image,omitempty"`
}

// PanelStatus is returned by GET /api/v1/system/update.
type PanelStatus struct {
	CurrentVersion string          `json:"currentVersion"`
	Development    bool            `json:"development"`
	Available      bool            `json:"available"`
	Latest         *Release        `json:"latest,omitempty"`
	Enabled        bool            `json:"enabled"`
	Checking       bool            `json:"checking"`
	LastCheckAt    *time.Time      `json:"lastCheckAt,omitempty"`
	LastError      string          `json:"lastError,omitempty"`
	Attempts       []SourceAttempt `json:"attempts,omitempty"`

	// Derived per request from the cached check result.
	InstallMode        string            `json:"installMode"`
	Arch               string            `json:"arch,omitempty"`
	UpgradeCommand     string            `json:"upgradeCommand"`
	CanApply           bool              `json:"canApply"`
	ApplyBlockedReason string            `json:"applyBlockedReason,omitempty"`
	MajorChange        bool              `json:"majorChange"`
	AutoUpdate         *AutoUpdateStatus `json:"autoUpdate,omitempty"`
	Current            *UpdateStateView  `json:"current,omitempty"`
}

// ApplyBlockedInProgress is PanelStatus.ApplyBlockedReason while an update is
// running (Requirement 12.11). The apply endpoint maps it to 409
// E_UPDATE_IN_PROGRESS.
const ApplyBlockedInProgress = "更新正在进行"

// DefaultUpgradeCommand is shown when latest.json does not provide one. It is
// kept for older clients; DefaultUpgradeCommands selects by Install_Mode.
const DefaultUpgradeCommand = "docker compose pull && docker compose up -d"

// DefaultUpgradeCommands holds the compiled-in manual update command per
// Install_Mode (Requirement 15.2–15.4).
var DefaultUpgradeCommands = map[installmode.Mode]string{
	installmode.ModeDocker: "docker compose pull && docker compose up -d",
	installmode.ModeNative: "curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- update",
}

// sha256Pattern matches a complete lowercase SHA-256 hexadecimal digest.
var sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// imageRefPattern is the Docker reference syntax accepted for the release
// image field (design 安全考虑: 命令与输入处理).
var imageRefPattern = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_.-]{1,128})?$`)

// PanelOptions configures a PanelChecker.
type PanelOptions struct {
	Version      string
	Keys         signing.Keyring
	Config       func(context.Context) Config
	Fetcher      Fetcher
	Logger       *slog.Logger
	Now          func() time.Time
	InitialDelay time.Duration
	// MinInterval rate limits forced checks.
	MinInterval time.Duration
	// Mode and Arch decide which release asset and update command apply.
	Mode installmode.Mode
	Arch string

	// Environment probes for "立即更新". Nil uses the production checks;
	// tests inject fakes.
	SelfInspect  func() installmode.SelfInspect
	SystemdRun   func() bool
	InvocationID func() string
	// UpdateInProgress reports whether an update is currently running.
	UpdateInProgress func() bool
	// OnChecked runs after a successful check that actually fetched the
	// release manifest. It must not call Check (the auto-update scheduler
	// only wakes its loop from here).
	OnChecked func()
}

// PanelChecker looks for newer panel releases. It never upgrades anything:
// the UI shows the release notes and the upgrade command.
type PanelChecker struct {
	opts  PanelOptions
	runMu sync.Mutex

	mu           sync.Mutex
	status       PanelStatus
	autoStatus   *AutoUpdateStatus
	rawManifest  []byte
	rawSignature []byte
}

// NewPanelChecker returns a checker for the running panel version.
func NewPanelChecker(opts PanelOptions) (*PanelChecker, error) {
	if opts.Config == nil {
		return nil, errors.New("updates: config 不能为空")
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(ioDiscard{}, nil))
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.InitialDelay == 0 {
		opts.InitialDelay = 2 * time.Minute
	}
	if opts.MinInterval == 0 {
		opts.MinInterval = 30 * time.Second
	}
	if opts.Arch == "" {
		opts.Arch = runtime.GOARCH
	}
	if opts.SelfInspect == nil {
		opts.SelfInspect = func() installmode.SelfInspect { return installmode.SelfInspect{} }
	}
	if opts.SystemdRun == nil {
		available := systemdRunAvailable()
		opts.SystemdRun = func() bool { return available }
	}
	if opts.InvocationID == nil {
		opts.InvocationID = func() string { return os.Getenv("INVOCATION_ID") }
	}
	current, err := version.ParseSemver(opts.Version)
	dev := err != nil || current.Prerelease()
	return &PanelChecker{opts: opts, status: PanelStatus{CurrentVersion: opts.Version, Development: dev}}, nil
}

// Status returns the cached result decorated with the Install_Mode specific
// command, the "立即更新" decision and the major-change flag.
func (p *PanelChecker) Status(ctx context.Context) PanelStatus {
	cfg := p.opts.Config(ctx)
	p.mu.Lock()
	status := p.status
	status.Attempts = append([]SourceAttempt(nil), status.Attempts...)
	if p.autoStatus != nil {
		auto := *p.autoStatus
		status.AutoUpdate = &auto
	}
	p.mu.Unlock()
	status.Enabled = cfg.Enabled
	p.decorate(&status)
	return status
}

// SignedManifest returns defensive copies of the most recently verified
// panel/latest.json payload and its detached Ed25519 signature, or false if no
// check has succeeded yet.
func (p *PanelChecker) SignedManifest() (body, sig []byte, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.rawManifest) == 0 || len(p.rawSignature) == 0 {
		return nil, nil, false
	}
	return append([]byte(nil), p.rawManifest...), append([]byte(nil), p.rawSignature...), true
}

// SetAutoStatus replaces the automatic-update decision returned in
// PanelStatus.AutoUpdate. The scheduler in internal/selfupdate calls it after
// every evaluation; a nil value clears it.
func (p *PanelChecker) SetAutoStatus(status *AutoUpdateStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if status == nil {
		p.autoStatus = nil
		return
	}
	copied := *status
	p.autoStatus = &copied
}

// decorate fills the per-request fields that depend on the install mode and
// the current environment rather than on the cached check result.
func (p *PanelChecker) decorate(status *PanelStatus) {
	status.InstallMode = string(p.opts.Mode)
	status.Arch = p.opts.Arch
	status.UpgradeCommand = SelectUpgradeCommand(status.Latest, p.opts.Mode)
	status.MajorChange = false
	if status.Latest != nil {
		status.MajorChange = majorChange(p.opts.Version, status.Latest.Version)
	}
	self := p.opts.SelfInspect()
	image := ""
	if status.Latest != nil {
		image = status.Latest.Image
	}
	status.CanApply, status.ApplyBlockedReason = decideApply(applyInput{
		Available:    status.Available,
		Development:  status.Development,
		Mode:         p.opts.Mode,
		Arch:         p.opts.Arch,
		Asset:        SelectAsset(status.Latest, "linux", p.opts.Arch),
		Self:         self,
		Image:        image,
		InProgress:   p.opts.UpdateInProgress != nil && p.opts.UpdateInProgress(),
		SystemdRun:   p.opts.SystemdRun != nil && p.opts.SystemdRun(),
		InvocationID: p.opts.InvocationID(),
	})
}

// applyInput is the canApply decision table (design「检查更新」).
type applyInput struct {
	Available    bool
	Development  bool
	Mode         installmode.Mode
	Arch         string
	Asset        *Asset
	Self         installmode.SelfInspect
	Image        string
	InProgress   bool
	SystemdRun   bool
	InvocationID string
}

// decideApply reports whether "立即更新" may run and why not.
func decideApply(in applyInput) (bool, string) {
	if !in.Available {
		return false, "已是最新版本"
	}
	if in.Development {
		return false, "开发构建不支持立即更新"
	}
	switch in.Mode {
	case installmode.ModeNative:
		if in.Asset == nil {
			return false, fmt.Sprintf("发布信息缺少 linux_%s 安装包", in.Arch)
		}
		if !in.SystemdRun || strings.TrimSpace(in.InvocationID) == "" {
			return false, "面板不是由 systemd 托管，请使用手动更新命令"
		}
	case installmode.ModeDocker:
		if !in.Self.OK {
			reason := strings.TrimSpace(in.Self.Reason)
			if reason == "" {
				reason = "无法识别面板容器"
			}
			return false, reason
		}
		if strings.TrimSpace(in.Image) == "" {
			return false, "发布信息缺少镜像地址"
		}
	}
	if in.InProgress {
		return false, ApplyBlockedInProgress
	}
	return true, ""
}

// AutoUpdateUnavailableReason reports why this deployment cannot apply an
// automatic update, or "" when it can (Requirement 13.6). Only the
// environmental conditions are checked: whether a newer release exists is
// decided later, so the setting can be enabled while already up to date.
func AutoUpdateUnavailableReason(mode installmode.Mode, self installmode.SelfInspect, systemdRun bool, invocationID string) string {
	switch mode {
	case installmode.ModeNative:
		if !systemdRun || strings.TrimSpace(invocationID) == "" {
			return "面板不是由 systemd 托管，请使用手动更新命令"
		}
	case installmode.ModeDocker:
		if !self.OK {
			reason := strings.TrimSpace(self.Reason)
			if reason == "" {
				reason = "无法识别面板容器"
			}
			return reason
		}
	default:
		return "无法识别部署方式"
	}
	return ""
}

// SelectAsset returns the release archive for osName/arch, or nil when it is
// missing or fails validation (the design only accepts https URLs and a full
// lowercase SHA-256 digest).
func SelectAsset(release *Release, osName, arch string) *Asset {
	if release == nil {
		return nil
	}
	asset, ok := release.Assets[osName+"_"+arch]
	if !ok {
		return nil
	}
	if !validAsset(asset) {
		return nil
	}
	return &asset
}

func validAsset(asset Asset) bool {
	return isHTTPS(asset.URL) && sha256Pattern.MatchString(asset.SHA256)
}

func isHTTPS(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != ""
}

// SelectUpgradeCommand returns upgradeCommands[mode] when it is non-empty after
// trimming, else the compiled-in default for the mode.
func SelectUpgradeCommand(release *Release, mode installmode.Mode) string {
	if release != nil {
		if cmd := strings.TrimSpace(release.UpgradeCommands[string(mode)]); cmd != "" {
			return cmd
		}
	}
	if cmd := DefaultUpgradeCommands[mode]; cmd != "" {
		return cmd
	}
	return DefaultUpgradeCommand
}

// majorChange reports whether target is a Major_Version_Change of current:
// a different major version, or (while major is 0) a different minor version.
func majorChange(current, target string) bool {
	c, err := version.ParseSemver(current)
	if err != nil {
		return false
	}
	t, err := version.ParseSemver(target)
	if err != nil {
		return false
	}
	if c.Major != t.Major {
		return true
	}
	if c.Major == 0 && t.Major == 0 {
		return c.Minor != t.Minor
	}
	return false
}

func systemdRunAvailable() bool {
	_, err := exec.LookPath("systemd-run")
	return err == nil
}

// Check fetches latest.json now unless the last check is more recent than
// MinInterval. A successful fetch calls PanelOptions.OnChecked after releasing
// the check lock.
func (p *PanelChecker) Check(ctx context.Context) (PanelStatus, error) {
	p.runMu.Lock()
	status, fetched, err := p.checkLocked(ctx)
	p.runMu.Unlock()
	if fetched && err == nil && p.opts.OnChecked != nil {
		p.opts.OnChecked()
	}
	return status, err
}

func (p *PanelChecker) checkLocked(ctx context.Context) (PanelStatus, bool, error) {
	p.mu.Lock()
	if last := p.status.LastCheckAt; last != nil && p.opts.Now().Sub(*last) < p.opts.MinInterval && p.status.LastError == "" {
		p.mu.Unlock()
		return p.Status(ctx), false, nil
	}
	p.status.Checking = true
	p.mu.Unlock()

	release, rawManifest, rawSig, attempts, err := p.fetch(ctx, p.opts.Config(ctx).Sources)
	now := p.opts.Now().UTC()
	p.mu.Lock()
	p.status.Checking = false
	p.status.LastCheckAt = &now
	p.status.Attempts = attempts
	if err != nil {
		p.status.LastError = err.Error()
	} else {
		p.status.LastError = ""
		p.status.Latest = release
		p.rawManifest = rawManifest
		p.rawSignature = rawSig
		newer, cmpErr := version.CompareSemver(release.Version, p.opts.Version)
		p.status.Available = cmpErr == nil && newer > 0
	}
	p.mu.Unlock()
	return p.Status(ctx), true, err
}

func (p *PanelChecker) fetch(ctx context.Context, sources []string) (*Release, []byte, []byte, []SourceAttempt, error) {
	if len(p.opts.Keys) == 0 {
		return nil, nil, nil, nil, signing.ErrNoTrustedKeys
	}
	if len(sources) == 0 {
		return nil, nil, nil, nil, errors.New("没有配置更新源")
	}
	var attempts []SourceAttempt
	for _, source := range sources {
		release, body, sig, err := p.trySource(ctx, source)
		if err == nil {
			return release, body, sig, attempts, nil
		}
		if ctx.Err() != nil {
			return nil, nil, nil, attempts, ctx.Err()
		}
		attempts = append(attempts, SourceAttempt{Source: source, Error: err.Error()})
	}
	return nil, nil, nil, attempts, fmt.Errorf("无法获取最新版本信息：%s", attempts[len(attempts)-1].Error)
}

func (p *PanelChecker) trySource(ctx context.Context, source string) (*Release, []byte, []byte, error) {
	latestURL, err := join(source, "panel/latest.json")
	if err != nil {
		return nil, nil, nil, err
	}
	body, err := p.opts.Fetcher.Get(ctx, latestURL, 64<<10)
	if err != nil {
		return nil, nil, nil, err
	}
	sig, err := p.opts.Fetcher.Get(ctx, latestURL+".sig", maxSignatureBytes)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err := signing.VerifyDetached(body, sig, p.opts.Keys); err != nil {
		return nil, nil, nil, err
	}
	var release Release
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, nil, nil, fmt.Errorf("latest.json 格式错误: %w", err)
	}
	if _, err := version.ParseSemver(release.Version); err != nil {
		return nil, nil, nil, err
	}
	if release.NotesURL != "" {
		parsed, err := url.Parse(release.NotesURL)
		if err != nil || parsed.Scheme != "https" {
			release.NotesURL = ""
		}
	}
	if !imageRefPattern.MatchString(release.Image) {
		release.Image = ""
	}
	if release.Checksums != nil && (!isHTTPS(release.Checksums.URL) || !isHTTPS(release.Checksums.SignatureURL)) {
		release.Checksums = nil
	}
	if strings.TrimSpace(release.UpgradeCommand) == "" {
		release.UpgradeCommand = DefaultUpgradeCommand
	}
	return &release, body, sig, nil
}

// Run performs background checks until ctx is cancelled.
func (p *PanelChecker) Run(ctx context.Context) {
	wait := p.opts.InitialDelay
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		cfg := p.opts.Config(ctx)
		wait = cfg.Interval
		if wait <= 0 {
			wait = 6 * time.Hour
		}
		if !cfg.Enabled || len(cfg.Sources) == 0 {
			if wait > 30*time.Minute {
				wait = 30 * time.Minute
			}
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		_, _ = p.Check(checkCtx)
		cancel()
	}
}
