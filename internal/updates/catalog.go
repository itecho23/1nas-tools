package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/version"
)

// Config is read before every check so settings changes apply without a
// restart.
type Config struct {
	Enabled  bool
	Interval time.Duration
	Sources  []string
}

// Limits for the signed documents (the bundle limit lives in signing).
const (
	maxIndexBytes     = 1 << 20
	maxSignatureBytes = 16 << 10
	keepRemote        = 2
)

// Catalog check results.
const (
	ResultUpdated = "updated"
	ResultCurrent = "current"
	ResultFailed  = "failed"
)

// SourceAttempt records why one publication root failed.
type SourceAttempt struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

// CatalogStatus is returned by GET /api/v1/catalog/source.
type CatalogStatus struct {
	Source         string          `json:"source"` // builtin | remote
	Version        string          `json:"version"`
	BuiltinVersion string          `json:"builtinVersion"`
	AppCount       int             `json:"appCount"`
	KeyID          string          `json:"keyId,omitempty"`
	SignedAt       string          `json:"signedAt,omitempty"`
	LoadedFrom     string          `json:"loadedFrom,omitempty"`
	Enabled        bool            `json:"enabled"`
	Sources        []string        `json:"sources"`
	TrustedKeys    []string        `json:"trustedKeys"`
	Checking       bool            `json:"checking"`
	LastCheckAt    *time.Time      `json:"lastCheckAt,omitempty"`
	LastSuccessAt  *time.Time      `json:"lastSuccessAt,omitempty"`
	LastResult     string          `json:"lastResult,omitempty"`
	LastError      string          `json:"lastError,omitempty"`
	Attempts       []SourceAttempt `json:"attempts,omitempty"`
}

// remoteState is persisted at <dir>/current.json.
type remoteState struct {
	Version         string `json:"version"`
	KeyID           string `json:"keyId"`
	SignedAt        string `json:"signedAt"`
	Source          string `json:"source"`
	MinPanelVersion string `json:"minPanelVersion,omitempty"`
	InstalledAt     string `json:"installedAt"`
}

// CatalogOptions configures a CatalogUpdater.
type CatalogOptions struct {
	Holder       *catalog.Holder
	Builtin      *catalog.Catalog
	Dir          string // <data>/catalog/remote
	Keys         signing.Keyring
	PanelVersion string
	Config       func(context.Context) Config
	Fetcher      Fetcher
	Logger       *slog.Logger
	Now          func() time.Time
	// InitialDelay postpones the first background check after start.
	InitialDelay time.Duration
}

// CatalogUpdater downloads, verifies and activates remote catalogs.
type CatalogUpdater struct {
	opts  CatalogOptions
	runMu sync.Mutex

	mu     sync.Mutex
	status CatalogStatus
}

// NewCatalogUpdater validates options and returns an updater serving the
// built-in catalog until LoadCached or Refresh installs a remote one.
func NewCatalogUpdater(opts CatalogOptions) (*CatalogUpdater, error) {
	if opts.Holder == nil || opts.Builtin == nil || opts.Dir == "" || opts.Config == nil {
		return nil, errors.New("updates: holder、builtin、dir 与 config 不能为空")
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(ioDiscard{}, nil))
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.InitialDelay == 0 {
		opts.InitialDelay = 45 * time.Second
	}
	u := &CatalogUpdater{opts: opts}
	u.status = CatalogStatus{Source: catalog.SignatureBuiltin, Version: opts.Builtin.Version, BuiltinVersion: opts.Builtin.Version, AppCount: opts.Builtin.Count(), TrustedKeys: opts.Keys.IDs()}
	return u, nil
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }

// Status returns a copy of the current status (with fresh settings).
func (u *CatalogUpdater) Status(ctx context.Context) CatalogStatus {
	cfg := u.opts.Config(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	status := u.status
	status.Enabled = cfg.Enabled
	status.Sources = append([]string{}, cfg.Sources...)
	status.Attempts = append([]SourceAttempt(nil), u.status.Attempts...)
	return status
}

// LoadCached activates the previously installed remote catalog when it is
// newer than the built-in one and still compatible with this panel (the
// panel may have been downgraded). It reports whether one was activated.
func (u *CatalogUpdater) LoadCached() bool {
	data, err := os.ReadFile(filepath.Join(u.opts.Dir, "current.json"))
	if err != nil {
		return false
	}
	var state remoteState
	if err := json.Unmarshal(data, &state); err != nil {
		u.opts.Logger.Warn("remote catalog state corrupt", "error", err)
		return false
	}
	if c, err := version.CompareCatalog(state.Version, u.opts.Builtin.Version); err != nil || c <= 0 {
		return false
	}
	if ok, err := version.AtLeast(u.opts.PanelVersion, state.MinPanelVersion); err != nil || !ok {
		u.opts.Logger.Info("cached remote catalog needs a newer panel", "version", state.Version, "minPanel", state.MinPanelVersion)
		return false
	}
	if _, ok := u.opts.Keys[state.KeyID]; !ok {
		// The key was removed from this panel build (rotation or revocation).
		return false
	}
	loaded, err := catalog.LoadDir(filepath.Join(u.opts.Dir, state.Version))
	if err != nil {
		u.opts.Logger.Warn("cached remote catalog invalid", "version", state.Version, "error", err)
		return false
	}
	u.activate(loaded, state)
	return true
}

func (u *CatalogUpdater) activate(loaded *catalog.Catalog, state remoteState) {
	loaded.Signature = catalog.VerifiedSignature(state.KeyID, state.SignedAt)
	loaded.SearchPaths = u.opts.Builtin.SearchPaths
	u.opts.Holder.Swap(loaded)
	u.mu.Lock()
	u.status.Source = "remote"
	u.status.Version = loaded.Version
	u.status.AppCount = loaded.Count()
	u.status.KeyID = state.KeyID
	u.status.SignedAt = state.SignedAt
	u.status.LoadedFrom = state.Source
	u.mu.Unlock()
}

// Refresh checks every source in order and installs the first newer, valid
// catalog. A failure leaves the active catalog untouched.
func (u *CatalogUpdater) Refresh(ctx context.Context) (CatalogStatus, error) {
	u.runMu.Lock()
	defer u.runMu.Unlock()
	u.setChecking(true)

	cfg := u.opts.Config(ctx)
	result, attempts, err := u.refresh(ctx, cfg.Sources)
	now := u.opts.Now().UTC()
	u.mu.Lock()
	u.status.Checking = false
	u.status.LastCheckAt = &now
	u.status.Attempts = attempts
	if err != nil {
		u.status.LastResult = ResultFailed
		u.status.LastError = err.Error()
	} else {
		u.status.LastResult = result
		u.status.LastError = ""
		u.status.LastSuccessAt = &now
	}
	u.mu.Unlock()
	return u.Status(ctx), err
}

func (u *CatalogUpdater) setChecking(value bool) {
	u.mu.Lock()
	u.status.Checking = value
	u.mu.Unlock()
}

func (u *CatalogUpdater) refresh(ctx context.Context, sources []string) (string, []SourceAttempt, error) {
	if len(u.opts.Keys) == 0 {
		return "", nil, signing.ErrNoTrustedKeys
	}
	if len(sources) == 0 {
		return "", nil, errors.New("没有配置更新源：请在设置中添加镜像地址，或使用官方发布的面板镜像")
	}
	var attempts []SourceAttempt
	for _, source := range sources {
		result, err := u.trySource(ctx, source)
		if err == nil {
			return result, attempts, nil
		}
		if ctx.Err() != nil {
			return "", attempts, ctx.Err()
		}
		attempts = append(attempts, SourceAttempt{Source: source, Error: err.Error()})
		u.opts.Logger.Warn("catalog source failed", "source", source, "error", err)
	}
	if len(attempts) == 1 {
		return "", attempts, errors.New(attempts[0].Error)
	}
	return "", attempts, fmt.Errorf("全部 %d 个更新源都失败，最后一个错误：%s", len(attempts), attempts[len(attempts)-1].Error)
}

func (u *CatalogUpdater) trySource(ctx context.Context, source string) (string, error) {
	indexURL, err := join(source, "catalog/stable/index.json")
	if err != nil {
		return "", fmt.Errorf("更新源地址无效: %w", err)
	}
	indexBytes, err := u.opts.Fetcher.Get(ctx, indexURL, maxIndexBytes)
	if err != nil {
		return "", err
	}
	sigBytes, err := u.opts.Fetcher.Get(ctx, indexURL+".sig", maxSignatureBytes)
	if err != nil {
		return "", err
	}
	index, keyID, err := signing.Verify(indexBytes, sigBytes, u.opts.Keys)
	if err != nil {
		return "", err
	}
	current := u.opts.Holder.Current().Version
	cmp, err := version.CompareCatalog(index.Version, current)
	if err != nil {
		return "", err
	}
	if cmp <= 0 {
		// Equal: already installed. Older: a stale mirror or a replayed
		// index; never roll back.
		return ResultCurrent, nil
	}
	if ok, err := version.AtLeast(u.opts.PanelVersion, index.MinPanelVersion); err != nil {
		return "", fmt.Errorf("无法比较面板版本: %w", err)
	} else if !ok {
		return "", fmt.Errorf("目录 %s 需要面板 %s 或更高版本（当前 %s），请先升级面板", index.Version, index.MinPanelVersion, u.opts.PanelVersion)
	}
	bundleURL, err := join(source, "catalog/stable/"+index.Bundle.Path)
	if err != nil {
		return "", err
	}
	bundle, err := u.opts.Fetcher.Get(ctx, bundleURL, signing.MaxBundleBytes)
	if err != nil {
		return "", err
	}
	if err := signing.CheckBundle(index, bundle); err != nil {
		return "", err
	}
	loaded, err := u.install(index, bundle)
	if err != nil {
		return "", err
	}
	state := remoteState{
		Version:         index.Version,
		KeyID:           keyID,
		SignedAt:        index.PublishedAt,
		Source:          source,
		MinPanelVersion: index.MinPanelVersion,
		InstalledAt:     u.opts.Now().UTC().Format(time.RFC3339),
	}
	if err := writeJSONFile(filepath.Join(u.opts.Dir, "current.json"), state); err != nil {
		return "", err
	}
	u.activate(loaded, state)
	u.prune(index.Version)
	u.opts.Logger.Info("remote catalog installed", "version", index.Version, "apps", loaded.Count(), "source", source, "key", keyID)
	return ResultUpdated, nil
}

// install extracts and fully validates the bundle in a staging directory and
// moves it to <dir>/<version>.
func (u *CatalogUpdater) install(index *signing.Index, bundle []byte) (*catalog.Catalog, error) {
	if err := os.MkdirAll(u.opts.Dir, 0o750); err != nil {
		return nil, err
	}
	staging, err := os.MkdirTemp(u.opts.Dir, ".incoming-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	extracted := filepath.Join(staging, "catalog")
	if err := signing.ExtractBundle(bundle, extracted); err != nil {
		return nil, err
	}
	loaded, err := catalog.LoadDir(extracted)
	if err != nil {
		return nil, fmt.Errorf("远程目录校验失败: %w", err)
	}
	if loaded.Version != index.Version {
		return nil, fmt.Errorf("压缩包内版本 %s 与签名记录 %s 不一致", loaded.Version, index.Version)
	}
	if loaded.Count() == 0 || loaded.Count() != len(index.Apps) {
		return nil, fmt.Errorf("压缩包内有 %d 个应用，签名记录为 %d 个", loaded.Count(), len(index.Apps))
	}
	for _, summary := range index.Apps {
		app, ok := loaded.App(summary.ID)
		if !ok || app.Version != summary.Version {
			return nil, fmt.Errorf("应用 %s 与签名记录不一致", summary.ID)
		}
	}
	final := filepath.Join(u.opts.Dir, index.Version)
	if err := os.RemoveAll(final); err != nil {
		return nil, err
	}
	if err := os.Rename(extracted, final); err != nil {
		return nil, err
	}
	return catalog.LoadDir(final)
}

// prune keeps the newest keepRemote catalog versions on disk. Instances do not
// depend on these directories: each instance pins its own template copy.
func (u *CatalogUpdater) prune(active string) {
	entries, err := os.ReadDir(u.opts.Dir)
	if err != nil {
		return
	}
	var versions []string
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			if _, err := version.ParseCatalog(entry.Name()); err == nil {
				versions = append(versions, entry.Name())
			}
		}
	}
	sort.Slice(versions, func(i, j int) bool {
		c, _ := version.CompareCatalog(versions[i], versions[j])
		return c > 0
	})
	for i, name := range versions {
		if i >= keepRemote && name != active {
			_ = os.RemoveAll(filepath.Join(u.opts.Dir, name))
		}
	}
}

// Run performs background checks until ctx is cancelled.
func (u *CatalogUpdater) Run(ctx context.Context) {
	wait := u.opts.InitialDelay
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		cfg := u.opts.Config(ctx)
		wait = cfg.Interval
		if wait <= 0 {
			wait = 6 * time.Hour
		}
		if !cfg.Enabled || len(cfg.Sources) == 0 {
			if wait > 30*time.Minute {
				wait = 30 * time.Minute // re-read the settings soon
			}
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		_, _ = u.Refresh(checkCtx)
		cancel()
	}
}

func writeJSONFile(path string, value any) error {
	body, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(body, '\n'), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
