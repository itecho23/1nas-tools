// Package selfupdate stores the state of in-app panel updates. The Update_Helper
// (native or docker) and the panel both read and write
// <Data_Dir>/updates/current.json; finished updates are moved to history.json
// so a rolled-back panel can still show the result.
package selfupdate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/updates"
)

// Files and limits below <Data_Dir>/updates/.
const (
	CurrentFileName = "current.json"
	HistoryFileName = "history.json"
	LockFileName    = "lock"
	StagingDirName  = "staging"
	UploadsDirName  = "uploads"

	// MaxHistory is the number of records kept in history.json
	// (Requirement 12.12); the UI shows the latest 10.
	MaxHistory = 50
	// MaxLogBytes caps UpdateState.Log at 16 KiB.
	MaxLogBytes = 16 << 10
	// DefaultHistoryLimit is used when the caller does not pass a limit.
	DefaultHistoryLimit = 10

	// InProgressHeartbeat is how recent a heartbeat must be for a
	// non-terminal current.json to count as an update in progress.
	InProgressHeartbeat = 2 * time.Minute
	// StaleHeartbeat marks a non-terminal current.json whose Update_Helper
	// died; startup reconciliation records it as failed.
	StaleHeartbeat = 10 * time.Minute
)

// ReasonInterrupted is recorded when a stale non-terminal update is reconciled.
const ReasonInterrupted = "更新进程意外中止"

// Phases written to UpdateState.Phase.
const (
	PhaseStarting    = "starting"
	PhaseDownloading = "downloading"
	PhaseVerifying   = "verifying"
	PhasePulling     = "pulling"
	PhaseInstalling  = "installing"
	PhaseRestarting  = "restarting"
	PhaseRecreating  = "recreating"
	PhaseHealth      = "health"
	PhaseRollingBack = "rolling_back"
	PhaseSucceeded   = "succeeded"
	PhaseRolledBack  = "rolled_back"
	PhaseFailed      = "failed"
)

// LocalPackageSpec describes a pre-uploaded release archive stored under
// <Data_Dir>/updates/uploads/<updateID>/ for offline or fallback native
// updates. The Update_Helper still verifies Ed25519 signatures and SHA-256
// digests against the built-in trusted keyring before touching the system.
type LocalPackageSpec struct {
	ArchivePath     string `json:"archivePath"`
	SumsPath        string `json:"sumsPath,omitempty"`
	SignaturePath   string `json:"signaturePath,omitempty"`
	ManifestPath    string `json:"manifestPath,omitempty"`
	ManifestSigPath string `json:"manifestSigPath,omitempty"`
}

// UpdateState is updates/current.json: the update in progress.
type UpdateState struct {
	ID                 string             `json:"id"`
	Mode               string             `json:"mode"`
	Trigger            string             `json:"trigger"`
	From               string             `json:"from"`
	To                 string             `json:"to"`
	Phase              string             `json:"phase"`
	Method             string             `json:"method,omitempty"`
	StartedAt          time.Time          `json:"startedAt"`
	HeartbeatAt        time.Time          `json:"heartbeatAt"`
	FinishedAt         *time.Time         `json:"finishedAt,omitempty"`
	Error              string             `json:"error,omitempty"`
	Log                string             `json:"log,omitempty"`
	Asset              *updates.Asset     `json:"asset,omitempty"`
	Checksums          *updates.Checksums `json:"checksums,omitempty"`
	Image              string             `json:"image,omitempty"`
	DownloadMirrors    []string           `json:"downloadMirrors,omitempty"`
	PublicationMirrors []string           `json:"publicationMirrors,omitempty"`
	LocalPackage       *LocalPackageSpec  `json:"localPackage,omitempty"`
}

// Terminal reports whether the update reached a final phase.
func (s UpdateState) Terminal() bool {
	switch s.Phase {
	case PhaseSucceeded, PhaseRolledBack, PhaseFailed:
		return true
	}
	return false
}

// InProgress reports whether s is a non-terminal update with a recent
// heartbeat (Requirement 12.11).
func (s UpdateState) InProgress(now time.Time) bool {
	return !s.Terminal() && !s.HeartbeatAt.IsZero() && now.Sub(s.HeartbeatAt) <= InProgressHeartbeat
}

// NewUpdateID returns a random 16-byte hexadecimal update ID (design 更新记录).
func NewUpdateID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf[:])
}

// View converts the state to the API-facing view embedded in PanelStatus.
func (s UpdateState) View() updates.UpdateStateView {
	view := updates.UpdateStateView{
		ID:          s.ID,
		Mode:        s.Mode,
		Trigger:     s.Trigger,
		From:        s.From,
		To:          s.To,
		Phase:       s.Phase,
		Method:      s.Method,
		StartedAt:   s.StartedAt,
		HeartbeatAt: s.HeartbeatAt,
		FinishedAt:  s.FinishedAt,
		Error:       s.Error,
		Log:         s.Log,
		Image:       s.Image,
	}
	if s.Asset != nil {
		asset := *s.Asset
		view.Asset = &asset
	}
	if s.Checksums != nil {
		checksums := *s.Checksums
		view.Checksums = &checksums
	}
	return view
}

// Record converts a terminal state to the history record.
func (s UpdateState) Record() UpdateRecord {
	finished := s.HeartbeatAt
	if s.FinishedAt != nil {
		finished = *s.FinishedAt
	}
	return recordFor(s, finished)
}

// UpdateRecord is one entry in history.json.
type UpdateRecord struct {
	ID         string     `json:"id"`
	Mode       string     `json:"mode"`
	Trigger    string     `json:"trigger"`
	From       string     `json:"from"`
	To         string     `json:"to"`
	Result     string     `json:"result"`
	Error      string     `json:"error,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt time.Time  `json:"finishedAt"`
	SeenAt     *time.Time `json:"seenAt,omitempty"`
}

// HistoryPage is a slice of history ordered newest first.
type HistoryPage struct {
	Records []UpdateRecord `json:"records"`
	Total   int            `json:"total"`
}

// ReconcileResult reports the state moved to history at startup.
type ReconcileResult struct {
	Recovered   *UpdateRecord `json:"recovered,omitempty"`
	Interrupted *UpdateRecord `json:"interrupted,omitempty"`
}

// ErrLocked is returned by TryLock when another update holds the lock.
var ErrLocked = errors.New("已有更新正在进行")

// processLocks serialises TryLock within this process per updates directory.
// flock alone does not stop a second Store value in the same process on all
// platforms, and the design requires both.
var processLocks sync.Map // map[string]*sync.Mutex

func processMutex(dir string) *sync.Mutex {
	value, _ := processLocks.LoadOrStore(dir, &sync.Mutex{})
	return value.(*sync.Mutex)
}

// Store reads and writes the update state files below <Data_Dir>/updates/.
type Store struct {
	dir string
	now func() time.Time

	mu     sync.Mutex
	locked bool
	file   *os.File
	proc   *sync.Mutex
}

// Option customises a Store.
type Option func(*Store)

// WithClock replaces time.Now (tests).
func WithClock(now func() time.Time) Option {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// New returns a Store for dataDir.
func New(dataDir string, opts ...Option) *Store {
	s := &Store{dir: datalayout.UpdatesDir(dataDir), now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// NewAt returns a Store whose directory is dir itself (already the updates
// directory), which keeps tests and helpers independent of the data layout.
func NewAt(dir string, opts ...Option) *Store {
	s := &Store{dir: dir, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Dir returns the updates directory.
func (s *Store) Dir() string { return s.dir }

// CurrentPath returns the path of current.json.
func (s *Store) CurrentPath() string { return filepath.Join(s.dir, CurrentFileName) }

// HistoryPath returns the path of history.json.
func (s *Store) HistoryPath() string { return filepath.Join(s.dir, HistoryFileName) }

// LockPath returns the path of the flock file.
func (s *Store) LockPath() string { return filepath.Join(s.dir, LockFileName) }

// StagingDir returns the helper's staging directory.
func (s *Store) StagingDir() string { return filepath.Join(s.dir, StagingDirName) }

// UploadsDir returns the directory holding user-uploaded fallback release packages.
func (s *Store) UploadsDir() string { return filepath.Join(s.dir, UploadsDirName) }

// Ensure creates the updates and staging directories.
func (s *Store) Ensure() error {
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		return fmt.Errorf("创建更新目录失败: %w", err)
	}
	if err := os.MkdirAll(s.StagingDir(), 0o750); err != nil {
		return fmt.Errorf("创建更新暂存目录失败: %w", err)
	}
	return nil
}

// TryLock takes the in-process and flock update lock without blocking.
func (s *Store) TryLock() error {
	s.mu.Lock()
	if s.locked {
		s.mu.Unlock()
		return ErrLocked
	}
	s.mu.Unlock()

	proc := processMutex(s.dir)
	if !proc.TryLock() {
		return ErrLocked
	}
	if err := s.Ensure(); err != nil {
		proc.Unlock()
		return err
	}
	file, err := os.OpenFile(s.LockPath(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		proc.Unlock()
		return fmt.Errorf("打开更新锁文件失败: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		proc.Unlock()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return ErrLocked
		}
		return fmt.Errorf("更新加锁失败: %w", err)
	}

	s.mu.Lock()
	s.locked = true
	s.file = file
	s.proc = proc
	s.mu.Unlock()
	return nil
}

// Unlock releases the update lock. It is safe to call when not locked.
func (s *Store) Unlock() error {
	s.mu.Lock()
	if !s.locked {
		s.mu.Unlock()
		return nil
	}
	file, proc := s.file, s.proc
	s.locked, s.file, s.proc = false, nil, nil
	s.mu.Unlock()

	unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	closeErr := file.Close()
	proc.Unlock()
	if unlockErr != nil {
		return fmt.Errorf("更新解锁失败: %w", unlockErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭更新锁文件失败: %w", closeErr)
	}
	return nil
}

// Current reads current.json. A missing file is (nil, nil).
func (s *Store) Current() (*UpdateState, error) {
	data, err := os.ReadFile(s.CurrentPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取更新状态失败: %w", err)
	}
	var state UpdateState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("解析更新状态失败: %w", err)
	}
	return &state, nil
}

// WriteCurrent atomically replaces current.json (temp → fsync → rename).
func (s *Store) WriteCurrent(state UpdateState) error {
	if len(state.Log) > MaxLogBytes {
		state.Log = state.Log[len(state.Log)-MaxLogBytes:]
	}
	data, err := marshalJSON(state)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.CurrentPath(), data, 0o640)
}

// DeleteCurrent removes current.json; a missing file is not an error.
func (s *Store) DeleteCurrent() error {
	if err := os.Remove(s.CurrentPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除更新状态失败: %w", err)
	}
	return nil
}

// History returns the newest records, ordered by StartedAt descending.
// limit defaults to 10 and is capped at MaxHistory; offset skips records.
func (s *Store) History(limit, offset int) (HistoryPage, error) {
	records, err := s.readHistory()
	if err != nil {
		return HistoryPage{}, err
	}
	all := normalizeHistory(records, MaxHistory)
	total := len(all)
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = DefaultHistoryLimit
	}
	if limit > MaxHistory {
		limit = MaxHistory
	}
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := HistoryPage{Records: append([]UpdateRecord{}, all[offset:end]...), Total: total}
	return page, nil
}

// AppendHistory adds record and rewrites history.json bounded to MaxHistory.
func (s *Store) AppendHistory(record UpdateRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.readHistory()
	if err != nil {
		return err
	}
	merged := mergeHistory(records, record, MaxHistory)
	data, err := marshalJSON(merged)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.HistoryPath(), data, 0o640)
}

// MarkSeen stamps SeenAt on the history records whose IDs are listed. Unknown
// IDs and records already marked are left untouched.
func (s *Store) MarkSeen(ids []string, at time.Time) error {
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.readHistory()
	if err != nil {
		return err
	}
	changed := false
	for i := range records {
		if !wanted[records[i].ID] || records[i].SeenAt != nil {
			continue
		}
		seen := at
		records[i].SeenAt = &seen
		changed = true
	}
	if !changed {
		return nil
	}
	data, err := marshalJSON(records)
	if err != nil {
		return err
	}
	return writeFileAtomic(s.HistoryPath(), data, 0o640)
}

// Reconcile archives a terminal current.json and records a stale non-terminal
// one as failed. It is safe to call repeatedly: history is deduped by ID, so
// the panel calls it at startup, on GET /system/update and from the auto-update
// scheduler tick (the helper writes its terminal phase after the restart).
// A recent non-terminal update is left alone (a helper may still be running).
func (s *Store) Reconcile() (ReconcileResult, error) {
	state, err := s.Current()
	if err != nil || state == nil {
		return ReconcileResult{}, err
	}
	now := s.now().UTC()
	if state.Terminal() {
		record := recordFor(*state, now)
		if err := s.AppendHistory(record); err != nil {
			return ReconcileResult{}, err
		}
		if err := s.DeleteCurrent(); err != nil {
			return ReconcileResult{}, err
		}
		return ReconcileResult{Recovered: &record}, nil
	}
	if !state.HeartbeatAt.IsZero() && now.Sub(state.HeartbeatAt) <= StaleHeartbeat {
		return ReconcileResult{}, nil
	}
	failed := *state
	failed.Phase = PhaseFailed
	failed.Error = ReasonInterrupted
	finished := now
	failed.FinishedAt = &finished
	record := recordFor(failed, now)
	if err := s.AppendHistory(record); err != nil {
		return ReconcileResult{}, err
	}
	if err := s.DeleteCurrent(); err != nil {
		return ReconcileResult{}, err
	}
	return ReconcileResult{Interrupted: &record}, nil
}

func (s *Store) readHistory() ([]UpdateRecord, error) {
	data, err := os.ReadFile(s.HistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取更新历史失败: %w", err)
	}
	var records []UpdateRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("解析更新历史失败: %w", err)
	}
	return records, nil
}

// recordFor converts a state to a record using finished for FinishedAt.
func recordFor(state UpdateState, finished time.Time) UpdateRecord {
	if state.FinishedAt != nil {
		finished = *state.FinishedAt
	}
	return UpdateRecord{
		ID:         state.ID,
		Mode:       state.Mode,
		Trigger:    state.Trigger,
		From:       state.From,
		To:         state.To,
		Result:     state.Phase,
		Error:      state.Error,
		StartedAt:  state.StartedAt,
		FinishedAt: finished,
	}
}

// normalizeHistory sorts records newest first, drops duplicate IDs (first
// occurrence wins) and caps the result at limit. A non-positive limit keeps
// no records.
func normalizeHistory(records []UpdateRecord, limit int) []UpdateRecord {
	sorted := make([]UpdateRecord, 0, len(records))
	sorted = append(sorted, records...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].StartedAt.After(sorted[j].StartedAt)
	})

	seen := make(map[string]struct{}, len(sorted))
	deduped := sorted[:0]
	for _, record := range sorted {
		if record.ID != "" {
			if _, ok := seen[record.ID]; ok {
				continue
			}
			seen[record.ID] = struct{}{}
		}
		deduped = append(deduped, record)
	}
	if limit <= 0 {
		return []UpdateRecord{}
	}
	if len(deduped) > limit {
		deduped = deduped[:limit]
	}
	return deduped
}

// mergeHistory inserts record into existing and normalises the result.
func mergeHistory(existing []UpdateRecord, record UpdateRecord, limit int) []UpdateRecord {
	combined := make([]UpdateRecord, 0, len(existing)+1)
	combined = append(combined, existing...)
	combined = append(combined, record)
	return normalizeHistory(combined, limit)
}

func marshalJSON(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("编码更新状态失败: %w", err)
	}
	return append(data, '\n'), nil
}

// writeFileAtomic writes data to path via a temporary file in the same
// directory, fsyncs it and renames it into place.
func writeFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("创建更新目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("同步临时文件失败: %w", err)
	}
	if err = tmp.Chmod(perm); err != nil {
		return fmt.Errorf("设置临时文件权限失败: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if err = os.Rename(name, path); err != nil {
		return fmt.Errorf("替换文件失败: %w", err)
	}
	if dirHandle, dirErr := os.Open(dir); dirErr == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}
	return nil
}
