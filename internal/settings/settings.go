// Package settings implements the persisted, effective panel settings exposed
// by GET/PATCH /api/v1/settings. Values are stored as JSON documents in the
// existing settings key-value table; defaults are derived from the panel
// configuration and the setup wizard's data/backup directories.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/store"
)

// Setting keys owned by this package.
const (
	KeySecurity = "settings.security"
	KeyBackup   = "settings.backup"
	KeyAudit    = "settings.audit"
	KeyFiles    = "settings.files"
	KeyUpdates  = "settings.updates"
)

// File root modes.
const (
	ModeReadWrite = "rw"
	ModeReadOnly  = "ro"
)

// Default values for the mutable settings sections.
const (
	DefaultAutoLockMinutes = 15
	DefaultRetentionCount  = 7
	DefaultRetentionDays   = 90
	DefaultCheckHours      = 6
	MaxUpdateMirrors       = 5

	// DefaultAutoUpdateWindowStart/End is the default Maintenance_Window of
	// the automatic update (Requirement 13.1): disabled, 03:00–05:00, stable.
	DefaultAutoUpdateWindowStart = "03:00"
	DefaultAutoUpdateWindowEnd   = "05:00"
	DefaultAutoUpdateChannel     = "stable"
)

// CodeAutoUpdateUnavailable is returned when automatic updates are enabled in
// an environment that cannot apply them (Requirement 13.6). The API maps it
// to 409.
const CodeAutoUpdateUnavailable = "E_AUTO_UPDATE_UNAVAILABLE"

// ValidationError is a user facing settings validation failure.
type ValidationError struct {
	Code    string
	Field   string
	Message string
	Details map[string]any
}

func (e *ValidationError) Error() string { return e.Message }

// Panel describes read-only panel identity and listener information.
type Panel struct {
	Version     string `json:"version"`
	BindAddress string `json:"bindAddress"`
	Port        int    `json:"port"`
	DataDir     string `json:"dataDir"`
	BackupDir   string `json:"backupDir"`
}

// Security holds session and authentication preferences.
type Security struct {
	AutoLockMinutes int  `json:"autoLockMinutes"`
	RequireAuth     bool `json:"requireAuth"`
}

// Backup schedules.
const (
	BackupScheduleOff    = "off"
	BackupScheduleDaily  = "daily"
	BackupScheduleWeekly = "weekly"

	DefaultBackupScheduleTime = "03:30"
)

// Backup holds the automatic backup policy.
type Backup struct {
	RetentionCount int  `json:"retentionCount"`
	AutoBackup     bool `json:"autoBackup"`
	// Schedule is off, daily or weekly: every installed app is backed up at
	// ScheduleTime (HH:MM, panel local time), weekly on ScheduleWeekday
	// (0 = Sunday ... 6 = Saturday).
	Schedule        string `json:"schedule"`
	ScheduleTime    string `json:"scheduleTime"`
	ScheduleWeekday int    `json:"scheduleWeekday"`
}

// ParseClock parses an HH:MM time of day.
func ParseClock(value string) (hour, minute int, ok bool) {
	if len(value) != 5 || value[2] != ':' {
		return 0, 0, false
	}
	parsed, err := time.Parse("15:04", value)
	if err != nil {
		return 0, 0, false
	}
	return parsed.Hour(), parsed.Minute(), true
}

// Audit holds audit retention.
type Audit struct {
	RetentionDays int `json:"retentionDays"`
}

// Root is one allowlisted files root. MountedPath is the manager-internal
// absolute path used for file IO and is never returned by the API.
type Root struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Path        string `json:"path"`
	Mode        string `json:"mode"`
	MountedPath string `json:"-"`
}

// Files holds file manager configuration.
type Files struct {
	Roots []Root `json:"roots"`
}

// AutoUpdate holds the automatic update preferences (Requirement 13.1).
// WindowStart/WindowEnd are local clock times "HH:MM"; WindowEnd earlier than
// WindowStart means the window crosses midnight. Channel is reserved for
// future release channels and is always "stable" today.
type AutoUpdate struct {
	Enabled     bool   `json:"enabled"`
	WindowStart string `json:"windowStart"`
	WindowEnd   string `json:"windowEnd"`
	Channel     string `json:"channel"`
}

// DefaultAutoUpdate returns the automatic update defaults.
func DefaultAutoUpdate() AutoUpdate {
	return AutoUpdate{
		Enabled:     false,
		WindowStart: DefaultAutoUpdateWindowStart,
		WindowEnd:   DefaultAutoUpdateWindowEnd,
		Channel:     DefaultAutoUpdateChannel,
	}
}

// Updates controls the background checks for new catalog and panel versions.
// DefaultSources are derived from the GitHub repository the panel was built
// from (GitHub Pages first, then jsDelivr) and are read-only; Mirrors are user
// supplied publication roots tried after them. Every source must serve the
// gh-pages layout (catalog/stable/index.json, panel/latest.json). Content is
// trusted only after its Ed25519 signature verifies, whatever the source.
type Updates struct {
	Enabled            bool       `json:"enabled"`
	CheckIntervalHours int        `json:"checkIntervalHours"`
	Mirrors            []string   `json:"mirrors"`
	DownloadMirrors    []string   `json:"downloadMirrors"`
	DefaultSources     []string   `json:"defaultSources"`
	AutoUpdate         AutoUpdate `json:"autoUpdate"`
}

// Sources returns the effective publication roots in the order they are tried.
func (u Updates) Sources() []string {
	out := make([]string, 0, len(u.DefaultSources)+len(u.Mirrors))
	seen := map[string]bool{}
	for _, list := range [][]string{u.DefaultSources, u.Mirrors} {
		for _, source := range list {
			if source != "" && !seen[source] {
				seen[source] = true
				out = append(out, source)
			}
		}
	}
	return out
}

// Settings is the effective settings document returned by the API.
type Settings struct {
	Panel    Panel    `json:"panel"`
	Security Security `json:"security"`
	Backup   Backup   `json:"backup"`
	Audit    Audit    `json:"audit"`
	Files    Files    `json:"files"`
	Updates  Updates  `json:"updates"`
}

// SecurityPatch updates Security. Only non-nil fields are applied.
type SecurityPatch struct {
	AutoLockMinutes *int  `json:"autoLockMinutes"`
	RequireAuth     *bool `json:"requireAuth"`
}

// BackupPatch updates Backup.
type BackupPatch struct {
	RetentionCount  *int    `json:"retentionCount"`
	AutoBackup      *bool   `json:"autoBackup"`
	Schedule        *string `json:"schedule"`
	ScheduleTime    *string `json:"scheduleTime"`
	ScheduleWeekday *int    `json:"scheduleWeekday"`
}

// AuditPatch updates Audit.
type AuditPatch struct {
	RetentionDays *int `json:"retentionDays"`
}

// FilesPatch updates Files.
type FilesPatch struct {
	Roots *[]Root `json:"roots"`
}

// AutoUpdatePatch updates the automatic update preferences. Channel cannot be
// changed yet; it stays "stable".
type AutoUpdatePatch struct {
	Enabled     *bool   `json:"enabled"`
	WindowStart *string `json:"windowStart"`
	WindowEnd   *string `json:"windowEnd"`
}

// UpdatesPatch updates Updates. DefaultSources cannot be changed.
type UpdatesPatch struct {
	Enabled            *bool            `json:"enabled"`
	CheckIntervalHours *int             `json:"checkIntervalHours"`
	Mirrors            *[]string        `json:"mirrors"`
	DownloadMirrors    *[]string        `json:"downloadMirrors"`
	AutoUpdate         *AutoUpdatePatch `json:"autoUpdate"`
}

// Patch is the PATCH /api/v1/settings request body.
type Patch struct {
	Security *SecurityPatch `json:"security"`
	Backup   *BackupPatch   `json:"backup"`
	Audit    *AuditPatch    `json:"audit"`
	Files    *FilesPatch    `json:"files"`
	Updates  *UpdatesPatch  `json:"updates"`
}

// Options configures the settings service.
type Options struct {
	Config  *config.Config
	Version string
	Now     func() time.Time
	// DefaultUpdateSources are the built-in publication roots (derived from
	// the GitHub repository at build time); empty disables them.
	DefaultUpdateSources []string
}

// Service reads and updates panel settings.
type Service struct {
	store          *store.Store
	cfg            *config.Config
	version        string
	now            func() time.Time
	defaultSources []string

	// autoUpdateAvailable reports whether this deployment can apply an
	// automatic update (Requirement 13.6). Nil treats it as available; the
	// API installs the real probe after the container inspection is wired.
	autoUpdateAvailable func(context.Context) (bool, string)
}

// New creates a settings service.
func New(st *store.Store, opts Options) (*Service, error) {
	if st == nil {
		return nil, errors.New("settings: store is required")
	}
	if opts.Config == nil {
		return nil, errors.New("settings: config is required")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, cfg: opts.Config, version: opts.Version, now: now, defaultSources: append([]string(nil), opts.DefaultUpdateSources...)}, nil
}

func (s *Service) nowUTC() time.Time { return s.now().UTC() }

// SetAutoUpdateAvailable installs the environment probe used when a patch
// enables automatic updates. It must be called before the server starts
// serving requests.
func (s *Service) SetAutoUpdateAvailable(probe func(context.Context) (bool, string)) {
	s.autoUpdateAvailable = probe
}

// Get returns the effective settings, filling defaults for missing sections.
func (s *Service) Get(ctx context.Context) (*Settings, error) {
	security := Security{AutoLockMinutes: DefaultAutoLockMinutes, RequireAuth: true}
	if err := s.loadSection(ctx, KeySecurity, &security); err != nil {
		return nil, err
	}
	backup := Backup{RetentionCount: DefaultRetentionCount, AutoBackup: true, Schedule: BackupScheduleOff, ScheduleTime: DefaultBackupScheduleTime}
	if err := s.loadSection(ctx, KeyBackup, &backup); err != nil {
		return nil, err
	}
	switch backup.Schedule {
	case BackupScheduleDaily, BackupScheduleWeekly:
	default:
		backup.Schedule = BackupScheduleOff
	}
	if _, _, ok := ParseClock(backup.ScheduleTime); !ok {
		backup.ScheduleTime = DefaultBackupScheduleTime
	}
	if backup.ScheduleWeekday < 0 || backup.ScheduleWeekday > 6 {
		backup.ScheduleWeekday = 0
	}
	audit := Audit{RetentionDays: DefaultRetentionDays}
	if err := s.loadSection(ctx, KeyAudit, &audit); err != nil {
		return nil, err
	}
	roots, err := s.loadRoots(ctx)
	if err != nil {
		return nil, err
	}
	updates := Updates{Enabled: true, CheckIntervalHours: DefaultCheckHours, Mirrors: []string{}, DownloadMirrors: []string{}, AutoUpdate: DefaultAutoUpdate()}
	if err := s.loadSection(ctx, KeyUpdates, &updates); err != nil {
		return nil, err
	}
	if updates.Mirrors == nil {
		updates.Mirrors = []string{}
	}
	if updates.DownloadMirrors == nil {
		updates.DownloadMirrors = []string{}
	}
	updates.AutoUpdate = normalizeAutoUpdate(updates.AutoUpdate)
	updates.DefaultSources = append([]string{}, s.defaultSources...)
	return &Settings{
		Panel: Panel{
			Version:     s.version,
			BindAddress: s.cfg.Server.Host,
			Port:        s.cfg.ListenPort(),
			DataDir:     s.dataRootLogical(ctx),
			BackupDir:   s.backupDirLogical(ctx),
		},
		Security: security,
		Backup:   backup,
		Audit:    audit,
		Files:    Files{Roots: roots},
		Updates:  updates,
	}, nil
}

func (s *Service) loadSection(ctx context.Context, key string, dst any) error {
	raw, ok, err := s.store.GetSetting(ctx, key)
	if err != nil {
		return err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return fmt.Errorf("settings: 设置 %s 已损坏: %w", key, err)
	}
	return nil
}

func (s *Service) loadRoots(ctx context.Context) ([]Root, error) {
	raw, ok, err := s.store.GetSetting(ctx, KeyFiles)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return s.defaultRoots(ctx), nil
	}
	var state Files
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return nil, fmt.Errorf("settings: 设置 %s 已损坏: %w", KeyFiles, err)
	}
	if state.Roots == nil {
		return []Root{}, nil
	}
	return state.Roots, nil
}

// defaultRoots returns the resolved appdata directory plus backupDir.
func (s *Service) defaultRoots(ctx context.Context) []Root {
	dataRoot := s.dataRootLogical(ctx)
	backupDir := s.backupDirLogical(ctx)
	return []Root{
		{ID: "appdata", Label: "应用数据", Path: datalayout.ResolveAppDataDir(dataRoot), Mode: ModeReadWrite},
		{ID: "backups", Label: "备份", Path: backupDir, Mode: ModeReadWrite},
	}
}

func (s *Service) dataRootLogical(ctx context.Context) string {
	if value, ok, err := s.store.GetSetting(ctx, "data_root"); err == nil && ok && strings.TrimSpace(value) != "" {
		return filepath.Clean(value)
	}
	return filepath.Clean(s.cfg.DataDir)
}

func (s *Service) backupDirLogical(ctx context.Context) string {
	if value, ok, err := s.store.GetSetting(ctx, "backup_dir"); err == nil && ok && strings.TrimSpace(value) != "" {
		return filepath.Clean(value)
	}
	return datalayout.BackupsDir(s.cfg.DataDir)
}

func (s *Service) dataRootMounted(ctx context.Context) string {
	if value, ok, err := s.store.GetSetting(ctx, "data_root_mounted"); err == nil && ok && strings.TrimSpace(value) != "" {
		return filepath.Clean(value)
	}
	return s.mapHostPath(s.dataRootLogical(ctx))
}

// BackupDirMounted returns the panel-visible path of the backup directory
// (used for IO; the logical path is shown to users).
func (s *Service) BackupDirMounted(ctx context.Context) string { return s.backupDirMounted(ctx) }

func (s *Service) backupDirMounted(ctx context.Context) string {
	if value, ok, err := s.store.GetSetting(ctx, "backup_dir_mounted"); err == nil && ok && strings.TrimSpace(value) != "" {
		return filepath.Clean(value)
	}
	return s.mapHostPath(s.backupDirLogical(ctx))
}

// mountFor translates a logical host path into the path visible to the panel
// process: data/backup roots use their mounted counterparts, manager data
// directory paths stay as-is, everything else is joined below HostRoot.
func (s *Service) mountFor(ctx context.Context, logical string) string {
	logical = filepath.Clean(logical)
	dataRoot := s.dataRootLogical(ctx)
	if withinPath(logical, dataRoot) {
		return joinRelative(s.dataRootMounted(ctx), dataRoot, logical)
	}
	backupDir := s.backupDirLogical(ctx)
	if withinPath(logical, backupDir) {
		return joinRelative(s.backupDirMounted(ctx), backupDir, logical)
	}
	return s.mapHostPath(logical)
}

func (s *Service) mapHostPath(logical string) string {
	logical = filepath.Clean(logical)
	if withinPath(logical, s.cfg.DataDir) {
		return logical
	}
	if hostRoot := s.hostRootResolved(); hostRoot != "" {
		return filepath.Join(hostRoot, strings.TrimPrefix(logical, string(filepath.Separator)))
	}
	return logical
}

func (s *Service) hostRootResolved() string {
	if strings.TrimSpace(s.cfg.HostRoot) == "" {
		return ""
	}
	absolute, err := filepath.Abs(s.cfg.HostRoot)
	if err != nil {
		return filepath.Clean(s.cfg.HostRoot)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved
	}
	return filepath.Clean(absolute)
}

// Update validates and persists a settings patch. It returns the effective
// settings and whether a restart is required to apply them.
func (s *Service) Update(ctx context.Context, patch Patch) (*Settings, bool, error) {
	current, err := s.Get(ctx)
	if err != nil {
		return nil, false, err
	}
	if patch.Security != nil {
		if patch.Security.AutoLockMinutes != nil {
			value := *patch.Security.AutoLockMinutes
			if value < 0 || value > 1440 {
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "security.autoLockMinutes", Message: "自动锁定时长必须在 0-1440 分钟之间"}
			}
			current.Security.AutoLockMinutes = value
		}
		if patch.Security.RequireAuth != nil {
			current.Security.RequireAuth = *patch.Security.RequireAuth
		}
	}
	if patch.Backup != nil {
		if patch.Backup.RetentionCount != nil {
			value := *patch.Backup.RetentionCount
			if value < 0 || value > 3650 {
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "backup.retentionCount", Message: "备份保留数量必须在 0-3650 之间"}
			}
			current.Backup.RetentionCount = value
		}
		if patch.Backup.AutoBackup != nil {
			current.Backup.AutoBackup = *patch.Backup.AutoBackup
		}
		if patch.Backup.Schedule != nil {
			switch value := strings.TrimSpace(*patch.Backup.Schedule); value {
			case BackupScheduleOff, BackupScheduleDaily, BackupScheduleWeekly:
				current.Backup.Schedule = value
			default:
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "backup.schedule", Message: "定时备份只能是 off、daily 或 weekly"}
			}
		}
		if patch.Backup.ScheduleTime != nil {
			value := strings.TrimSpace(*patch.Backup.ScheduleTime)
			if _, _, ok := ParseClock(value); !ok {
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "backup.scheduleTime", Message: "定时备份时间必须是 HH:MM"}
			}
			current.Backup.ScheduleTime = value
		}
		if patch.Backup.ScheduleWeekday != nil {
			value := *patch.Backup.ScheduleWeekday
			if value < 0 || value > 6 {
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "backup.scheduleWeekday", Message: "定时备份的星期必须在 0-6 之间"}
			}
			current.Backup.ScheduleWeekday = value
		}
	}
	if patch.Audit != nil {
		if patch.Audit.RetentionDays != nil {
			value := *patch.Audit.RetentionDays
			if value < 1 || value > 3650 {
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "audit.retentionDays", Message: "审计保留天数必须在 1-3650 天之间"}
			}
			current.Audit.RetentionDays = value
		}
	}
	if patch.Updates != nil {
		if patch.Updates.Enabled != nil {
			current.Updates.Enabled = *patch.Updates.Enabled
		}
		if patch.Updates.CheckIntervalHours != nil {
			value := *patch.Updates.CheckIntervalHours
			if value < 1 || value > 168 {
				return nil, false, &ValidationError{Code: "E_INVALID_REQUEST", Field: "updates.checkIntervalHours", Message: "检查间隔必须在 1-168 小时之间"}
			}
			current.Updates.CheckIntervalHours = value
		}
		if patch.Updates.Mirrors != nil {
			mirrors, err := NormalizeMirrors(*patch.Updates.Mirrors)
			if err != nil {
				return nil, false, err
			}
			current.Updates.Mirrors = mirrors
		}
		if patch.Updates.DownloadMirrors != nil {
			mirrors, err := NormalizeDownloadMirrors(*patch.Updates.DownloadMirrors)
			if err != nil {
				return nil, false, err
			}
			current.Updates.DownloadMirrors = mirrors
		}
		if patch.Updates.AutoUpdate != nil {
			auto, err := s.applyAutoUpdate(ctx, current.Updates.AutoUpdate, *patch.Updates.AutoUpdate)
			if err != nil {
				return nil, false, err
			}
			current.Updates.AutoUpdate = auto
		}
	}
	restartRequired := false
	if patch.Files != nil && patch.Files.Roots != nil {
		roots, err := s.normalizeRoots(ctx, *patch.Files.Roots)
		if err != nil {
			return nil, false, err
		}
		current.Files.Roots = roots
	}
	if err := s.persist(ctx, current); err != nil {
		return nil, false, err
	}
	updated, err := s.Get(ctx)
	if err != nil {
		return nil, false, err
	}
	return updated, restartRequired, nil
}

func (s *Service) persist(ctx context.Context, value *Settings) error {
	type filesState struct {
		Roots []Root `json:"roots"`
	}
	sections := []struct {
		key   string
		value any
	}{
		{KeySecurity, value.Security},
		{KeyBackup, value.Backup},
		{KeyAudit, value.Audit},
		{KeyFiles, filesState{Roots: value.Files.Roots}},
		{KeyUpdates, struct {
			Enabled            bool       `json:"enabled"`
			CheckIntervalHours int        `json:"checkIntervalHours"`
			Mirrors            []string   `json:"mirrors"`
			DownloadMirrors    []string   `json:"downloadMirrors"`
			AutoUpdate         AutoUpdate `json:"autoUpdate"`
		}{value.Updates.Enabled, value.Updates.CheckIntervalHours, value.Updates.Mirrors, value.Updates.DownloadMirrors, value.Updates.AutoUpdate}},
	}
	for _, section := range sections {
		body, err := json.Marshal(section.value)
		if err != nil {
			return fmt.Errorf("settings: 编码 %s 失败: %w", section.key, err)
		}
		if err := s.store.SetSetting(ctx, section.key, string(body)); err != nil {
			return err
		}
	}
	return nil
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,31}$`)

func (s *Service) normalizeRoots(ctx context.Context, input []Root) ([]Root, error) {
	out := make([]Root, 0, len(input))
	seenPaths := map[string]bool{}
	seenIDs := map[string]bool{}
	for index, root := range input {
		field := fmt.Sprintf("files.roots[%d]", index)
		rawPath := strings.TrimSpace(root.Path)
		if rawPath == "" {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field + ".path", Message: "根目录路径不能为空"}
		}
		clean, err := hostfs.ValidateHostPath(rawPath)
		if err != nil {
			return nil, &ValidationError{Code: "E_PATH_INVALID", Field: field + ".path", Message: "根目录无效：" + err.Error(), Details: map[string]any{"path": rawPath}}
		}
		mode := strings.ToLower(strings.TrimSpace(root.Mode))
		if mode == "" {
			mode = ModeReadWrite
		}
		if mode != ModeReadWrite && mode != ModeReadOnly {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field + ".mode", Message: "根目录模式必须是 rw 或 ro", Details: map[string]any{"mode": root.Mode}}
		}
		if seenPaths[clean] {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field + ".path", Message: "根目录重复：" + clean}
		}
		seenPaths[clean] = true
		label := strings.TrimSpace(root.Label)
		if label == "" {
			label = filepath.Base(clean)
			if label == "." || label == string(filepath.Separator) || label == "" {
				label = "根目录"
			}
		}
		id := strings.TrimSpace(root.ID)
		if !idPattern.MatchString(id) {
			id = slug(clean)
		}
		if seenIDs[id] {
			base := id
			for suffix := 2; ; suffix++ {
				candidate := base + "-" + strconv.Itoa(suffix)
				if !seenIDs[candidate] {
					id = candidate
					break
				}
			}
		}
		seenIDs[id] = true
		if err := s.ensureRootUsable(ctx, clean, mode); err != nil {
			return nil, err
		}
		out = append(out, Root{ID: id, Label: label, Path: clean, Mode: mode})
	}
	return out, nil
}

func (s *Service) ensureRootUsable(ctx context.Context, path, mode string) error {
	mounted := s.mountFor(ctx, path)
	info, err := os.Stat(mounted)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: fmt.Sprintf("根目录 %s 无法访问：%v", path, err), Details: map[string]any{"path": path}}
		}
		if mode == ModeReadOnly {
			return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: "只读根目录不存在：" + path, Details: map[string]any{"path": path}}
		}
		if err := ensureDirWithin(mounted, s.expectedBase(ctx, path), 0o750); err != nil {
			return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: fmt.Sprintf("根目录 %s 无法创建：%v", path, err), Details: map[string]any{"path": path}}
		}
		info, err = os.Stat(mounted)
		if err != nil {
			return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: fmt.Sprintf("根目录 %s 无法访问：%v", path, err), Details: map[string]any{"path": path}}
		}
	}
	if !info.IsDir() {
		return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: "根目录不是目录：" + path, Details: map[string]any{"path": path}}
	}
	resolved, err := filepath.EvalSymlinks(mounted)
	if err != nil {
		return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: fmt.Sprintf("根目录 %s 无法解析：%v", path, err), Details: map[string]any{"path": path}}
	}
	expected := s.expectedBase(ctx, path)
	if expected == "" || !withinPath(resolved, expected) {
		return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: "根目录解析符号链接后逃逸出允许范围：" + path, Details: map[string]any{"path": path}}
	}
	if mode == ModeReadWrite {
		probe, err := os.CreateTemp(resolved, ".panel-root-probe-*")
		if err != nil {
			return &ValidationError{Code: "E_PATH_INVALID", Field: "files.roots", Message: "根目录不可写：" + path, Details: map[string]any{"path": path}}
		}
		name := probe.Name()
		_ = probe.Close()
		_ = os.Remove(name)
	}
	return nil
}

func (s *Service) expectedBase(ctx context.Context, path string) string {
	candidates := []struct {
		logical string
		mounted string
	}{
		{s.dataRootLogical(ctx), s.dataRootMounted(ctx)},
		{s.backupDirLogical(ctx), s.backupDirMounted(ctx)},
	}
	for _, candidate := range candidates {
		if withinPath(path, candidate.logical) {
			return resolveExistingPath(candidate.mounted)
		}
	}
	if withinPath(path, s.cfg.DataDir) {
		return resolveExistingPath(s.cfg.DataDir)
	}
	if hostRoot := s.hostRootResolved(); hostRoot != "" {
		return hostRoot
	}
	return string(filepath.Separator)
}

// ensureDirWithin creates missing path segments below an existing ancestor
// while verifying that every existing ancestor (including symlink targets)
// stays inside base. This prevents a symlinked parent from redirecting the
// creation outside the allowlisted base.
func ensureDirWithin(target, base string, mode fs.FileMode) error {
	if mode == 0 {
		mode = 0o750
	}
	current := filepath.Clean(target)
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			if base != "" && !withinPath(resolved, base) {
				return fmt.Errorf("路径 %s 的现有祖先 %s 逃逸出 %s", target, resolved, base)
			}
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
				if err := os.Mkdir(resolved, mode); err != nil {
					if !errors.Is(err, fs.ErrExist) {
						return err
					}
					continue
				}
				_ = os.Chmod(resolved, mode)
			}
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return fmt.Errorf("无法解析路径 %s", target)
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

// resolveExistingPath resolves symlinks in an existing path, falling back to a
// cleaned absolute path when the path is missing.
func resolveExistingPath(value string) string {
	absolute, err := filepath.Abs(value)
	if err != nil {
		return filepath.Clean(value)
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		return resolved
	}
	return filepath.Clean(absolute)
}

// EnsureDefaultRoots creates the built-in dataRoot/appdata and backupDir
// directories when the panel still uses the default root list. Custom roots
// are not touched here because PATCH already created and validated them.
func (s *Service) EnsureDefaultRoots(ctx context.Context) error {
	raw, ok, err := s.store.GetSetting(ctx, KeyFiles)
	if err != nil {
		return err
	}
	if ok && strings.TrimSpace(raw) != "" {
		return nil
	}
	value, err := s.Get(ctx)
	if err != nil {
		return err
	}
	for _, root := range value.Files.Roots {
		if root.Mode != ModeReadWrite {
			continue
		}
		mounted := s.mountFor(ctx, root.Path)
		if _, statErr := os.Stat(mounted); statErr == nil {
			continue
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return statErr
		}
		dirMode := fs.FileMode(0o750)
		if root.ID == "appdata" {
			// Shared appdata parent must be traversable (0755) so official non-root
			// containers without PUID/PGID (nginx, postgres, grafana, etc.) can reach
			// their mounted subdirectory without 403/EACCES.
			dirMode = 0o755
		}
		if err := ensureDirWithin(mounted, s.expectedBase(ctx, root.Path), dirMode); err != nil {
			return fmt.Errorf("settings: 创建默认文件根目录 %s 失败: %w", root.Path, err)
		}
	}
	return nil
}

// FileRoots returns the allowlisted roots with their mounted paths filled in.
// A mounted root is only exposed when its current symlink resolution still
// stays inside the allowed base, which blocks a later symlink swap from
// escaping the HostRoot.
func (s *Service) FileRoots(ctx context.Context) ([]Root, error) {
	value, err := s.Get(ctx)
	if err != nil {
		return nil, err
	}
	roots := make([]Root, len(value.Files.Roots))
	copy(roots, value.Files.Roots)
	for index := range roots {
		mounted := s.mountFor(ctx, roots[index].Path)
		resolved, err := filepath.EvalSymlinks(mounted)
		if err != nil {
			roots[index].MountedPath = mounted
			continue
		}
		expected := s.expectedBase(ctx, roots[index].Path)
		if expected == "" || !withinPath(resolved, expected) {
			// Leave the logical path in place; the file service will report
			// the root as unavailable instead of following the escape.
			roots[index].MountedPath = ""
			continue
		}
		roots[index].MountedPath = resolved
	}
	return roots, nil
}

func withinPath(path, root string) bool {
	path = filepath.Clean(path)
	root = filepath.Clean(root)
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative))
}

func joinRelative(base, logicalRoot, logicalPath string) string {
	relative, err := filepath.Rel(logicalRoot, logicalPath)
	if err != nil || relative == "." {
		return base
	}
	return filepath.Join(base, relative)
}

func slug(value string) string {
	trimmed := strings.Trim(filepath.ToSlash(value), "/")
	var builder strings.Builder
	for _, char := range strings.ToLower(trimmed) {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			builder.WriteRune(char)
		case char == '/', char == '.', char == '_', char == '-':
			if builder.Len() > 0 && !strings.HasSuffix(builder.String(), "-") {
				builder.WriteByte('-')
			}
		}
		if builder.Len() >= 24 {
			break
		}
	}
	result := strings.Trim(builder.String(), "-")
	if result == "" {
		return "root"
	}
	return result
}

// clockPattern matches a 24-hour "HH:MM" clock time.
var clockPattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// normalizeAutoUpdate fills the defaults for fields missing from older stored
// documents (Requirement 13.1). Invalid values are left untouched; PATCH is
// the only writer and validates them.
func normalizeAutoUpdate(value AutoUpdate) AutoUpdate {
	if strings.TrimSpace(value.WindowStart) == "" {
		value.WindowStart = DefaultAutoUpdateWindowStart
	}
	if strings.TrimSpace(value.WindowEnd) == "" {
		value.WindowEnd = DefaultAutoUpdateWindowEnd
	}
	if strings.TrimSpace(value.Channel) == "" {
		value.Channel = DefaultAutoUpdateChannel
	}
	return value
}

// applyAutoUpdate validates an AutoUpdatePatch against current and returns the
// effective value. Errors carry the offending field (Requirement 13.1/13.6).
func (s *Service) applyAutoUpdate(ctx context.Context, current AutoUpdate, patch AutoUpdatePatch) (AutoUpdate, error) {
	current = normalizeAutoUpdate(current)
	if patch.WindowStart != nil {
		value := strings.TrimSpace(*patch.WindowStart)
		if !clockPattern.MatchString(value) {
			return AutoUpdate{}, &ValidationError{Code: "E_INVALID_REQUEST", Field: "updates.autoUpdate.windowStart", Message: "维护时段开始时间必须是 HH:MM 格式", Details: map[string]any{"value": *patch.WindowStart}}
		}
		current.WindowStart = value
	}
	if patch.WindowEnd != nil {
		value := strings.TrimSpace(*patch.WindowEnd)
		if !clockPattern.MatchString(value) {
			return AutoUpdate{}, &ValidationError{Code: "E_INVALID_REQUEST", Field: "updates.autoUpdate.windowEnd", Message: "维护时段结束时间必须是 HH:MM 格式", Details: map[string]any{"value": *patch.WindowEnd}}
		}
		current.WindowEnd = value
	}
	if current.WindowStart == current.WindowEnd {
		return AutoUpdate{}, &ValidationError{Code: "E_INVALID_REQUEST", Field: "updates.autoUpdate.windowEnd", Message: "维护时段的开始与结束时间不能相同", Details: map[string]any{"windowStart": current.WindowStart, "windowEnd": current.WindowEnd}}
	}
	if patch.Enabled != nil {
		current.Enabled = *patch.Enabled
	}
	if current.Enabled && s.autoUpdateAvailable != nil {
		if ok, reason := s.autoUpdateAvailable(ctx); !ok {
			if strings.TrimSpace(reason) == "" {
				reason = "当前部署方式无法自动更新"
			}
			return AutoUpdate{}, &ValidationError{Code: CodeAutoUpdateUnavailable, Field: "updates.autoUpdate.enabled", Message: "无法开启自动更新：" + reason, Details: map[string]any{"reason": reason}}
		}
	}
	return current, nil
}

// NormalizeMirrors validates user supplied publication roots: absolute http(s)
// URLs without credentials, query or fragment, normalized to end with "/".
func NormalizeMirrors(input []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for index, raw := range input {
		field := fmt.Sprintf("updates.mirrors[%d]", index)
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field, Message: "镜像地址必须是 http(s):// 开头的完整地址", Details: map[string]any{"url": value}}
		}
		if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || len(value) > 512 {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field, Message: "镜像地址不能包含账号、查询参数或锚点", Details: map[string]any{"url": value}}
		}
		if !strings.HasSuffix(parsed.Path, "/") {
			parsed.Path += "/"
		}
		normalized := parsed.String()
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	if len(out) > MaxUpdateMirrors {
		return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: "updates.mirrors", Message: fmt.Sprintf("最多添加 %d 个镜像地址", MaxUpdateMirrors)}
	}
	return out, nil
}

// NormalizeDownloadMirrors validates user-supplied GitHub Release download
// mirrors / acceleration prefixes: absolute https:// URLs without credentials,
// query or fragment, normalized to end with "/".
func NormalizeDownloadMirrors(input []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for index, raw := range input {
		field := fmt.Sprintf("updates.downloadMirrors[%d]", index)
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field, Message: "下载镜像地址必须是 https:// 开头的完整地址", Details: map[string]any{"url": value}}
		}
		if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || len(value) > 512 {
			return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: field, Message: "下载镜像地址不能包含账号、查询参数或锚点", Details: map[string]any{"url": value}}
		}
		if !strings.HasSuffix(parsed.Path, "/") {
			parsed.Path += "/"
		}
		normalized := parsed.String()
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		out = append(out, normalized)
	}
	if len(out) > MaxUpdateMirrors {
		return nil, &ValidationError{Code: "E_INVALID_REQUEST", Field: "updates.downloadMirrors", Message: fmt.Sprintf("最多添加 %d 个下载镜像地址", MaxUpdateMirrors)}
	}
	return out, nil
}

// DefaultSourcesForRepo returns the GitHub Pages and jsDelivr publication
// roots of an "owner/repo" GitHub repository ("" yields none).
func DefaultSourcesForRepo(repo string) []string {
	owner, name, ok := strings.Cut(strings.TrimSpace(repo), "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(owner+name, "/ ?#@") {
		return nil
	}
	return []string{
		"https://" + strings.ToLower(owner) + ".github.io/" + name + "/",
		"https://cdn.jsdelivr.net/gh/" + owner + "/" + name + "@gh-pages/",
	}
}
