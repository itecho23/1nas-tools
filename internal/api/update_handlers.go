package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/selfupdate"
	"github.com/itecho23/1nas-tools/internal/settings"
	"github.com/itecho23/1nas-tools/internal/updates"
	"github.com/itecho23/1nas-tools/internal/version"
)

// systemdRunProbe reports whether systemd-run is on PATH (native updates).
func systemdRunProbe() bool {
	_, err := exec.LookPath("systemd-run")
	return err == nil
}

// invocationIDProbe reads the systemd invocation ID that proves the panel runs
// under systemd (native updates).
func invocationIDProbe() string { return os.Getenv("INVOCATION_ID") }

// startUpdates builds the remote catalog updater and the panel release
// checker, activates a cached remote catalog and starts the background loops.
func (s *Server) startUpdates(opts Options, builtin *catalog.Catalog) error {
	keys := opts.TrustedKeys
	if keys == nil {
		embedded, err := signing.TrustedKeys()
		if err != nil {
			return fmt.Errorf("api: 读取内置目录公钥失败: %w", err)
		}
		keys = embedded
	}
	s.trustedKeys = keys
	fetcher := updates.Fetcher{UserAgent: "1NAS-TOOLS/" + s.version}
	if opts.UpdateFetcher != nil {
		fetcher = *opts.UpdateFetcher
	}
	configFn := func(ctx context.Context) updates.Config {
		value, err := s.settingsSvc.Get(ctx)
		if err != nil {
			return updates.Config{}
		}
		return updates.Config{
			Enabled:  value.Updates.Enabled,
			Interval: time.Duration(value.Updates.CheckIntervalHours) * time.Hour,
			Sources:  value.Updates.Sources(),
		}
	}
	catalogUpd, err := updates.NewCatalogUpdater(updates.CatalogOptions{
		Holder:       s.catalogs,
		Builtin:      builtin,
		Dir:          datalayout.CatalogRemoteDir(s.cfg.DataDir),
		Keys:         keys,
		PanelVersion: s.version,
		Config:       configFn,
		Fetcher:      fetcher,
		Logger:       s.logger,
		Now:          s.now,
	})
	if err != nil {
		return err
	}
	var autoScheduler *selfupdate.AutoScheduler
	panelUpd, err := updates.NewPanelChecker(updates.PanelOptions{
		Version:          s.version,
		Keys:             keys,
		Config:           configFn,
		Fetcher:          fetcher,
		Logger:           s.logger,
		Now:              s.now,
		Mode:             s.installDetection.Mode,
		Arch:             runtime.GOARCH,
		SelfInspect:      func() installmode.SelfInspect { return s.currentSelf(context.Background()) },
		SystemdRun:       s.systemdRun,
		InvocationID:     s.invocationID,
		UpdateInProgress: s.updateInProgress,
		OnChecked: func() {
			if autoScheduler != nil {
				autoScheduler.Notify()
			}
		},
	})
	if err != nil {
		return err
	}
	s.catalogUpd, s.panelUpd = catalogUpd, panelUpd
	s.settingsSvc.SetAutoUpdateAvailable(s.autoUpdateAvailability)
	autoScheduler, err = selfupdate.NewAutoScheduler(selfupdate.AutoSchedulerOptions{
		Store: s.selfStore,
		Settings: func(ctx context.Context) (settings.AutoUpdate, bool) {
			value, getErr := s.settingsSvc.Get(ctx)
			if getErr != nil {
				s.logger.Warn("读取自动更新设置失败", "error", getErr)
				return settings.AutoUpdate{}, false
			}
			return value.Updates.AutoUpdate, value.Updates.Enabled
		},
		Status: panelUpd.Status,
		Check:  panelUpd.Check,
		// Archive a terminal current.json written by the helper after startup
		// before the decision reads history, so the pause-after-failure rule
		// sees auto failures even if no one opened the update page.
		Reconcile: s.reconcileUpdates,
		// Automatic updates go through the same entry point as "立即更新".
		Apply: func(ctx context.Context, target, trigger string) error {
			_, err := s.applyUpdate(ctx, target, trigger)
			return err
		},
		Audit: func(ctx context.Context, action, target, result, detail string) {
			s.recordAudit(ctx, model.AuditEvent{Action: action, Target: target, Result: result, Detail: detail})
		},
		Publish: panelUpd.SetAutoStatus,
		Logger:  s.logger,
		Now:     s.now,
	})
	if err != nil {
		return err
	}
	if builtin.Count() > 0 && catalogUpd.LoadCached() {
		s.logger.Info("remote catalog activated from cache", "version", s.catalog().Version)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stopUpdates = cancel
	go catalogUpd.Run(ctx)
	go panelUpd.Run(ctx)
	go autoScheduler.Run(ctx)
	return nil
}

// autoUpdateAvailability reports whether this deployment can apply automatic
// updates (Requirement 13.6): docker needs a recognised panel container,
// native needs systemd conditions. The reason is surfaced by the settings API.
func (s *Server) autoUpdateAvailability(ctx context.Context) (bool, string) {
	reason := updates.AutoUpdateUnavailableReason(s.installDetection.Mode, s.currentSelf(ctx), s.systemdRun(), s.invocationID())
	return reason == "", reason
}

func (s *Server) handleCatalogSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.catalogUpd.Status(r.Context()))
}

// handleCatalogRefresh checks the update sources now. Failures keep the
// active catalog and are reported with the per-source reasons.
func (s *Server) handleCatalogRefresh(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	before := s.catalog().Version
	status, err := s.catalogUpd.Refresh(ctx)
	if err != nil {
		s.auditRequest(r, "catalog.refresh", "catalog", "failure", err.Error())
		writeError(w, http.StatusBadGateway, "E_CATALOG_REFRESH", "检查应用目录更新失败："+err.Error(), map[string]any{"status": status})
		return
	}
	s.auditRequest(r, "catalog.refresh", "catalog", "success", before+" → "+status.Version)
	writeJSON(w, http.StatusOK, status)
}

// currentUpdate reads current.json; a missing file is nil.
func (s *Server) currentUpdate() *selfupdate.UpdateState {
	state, err := s.selfStore.Current()
	if err != nil {
		s.logger.Warn("读取更新状态失败", "error", err)
		return nil
	}
	return state
}

// updateInProgress reports whether an update is running. PanelOptions uses it
// for the "更新正在进行" branch of canApply (Requirement 12.11).
func (s *Server) updateInProgress() bool {
	state := s.currentUpdate()
	return state != nil && state.InProgress(s.now().UTC())
}

// panelStatus decorates the cached check result with the update in progress.
func (s *Server) panelStatus(ctx context.Context) updates.PanelStatus {
	status := s.panelUpd.Status(ctx)
	if state := s.currentUpdate(); state != nil {
		view := state.View()
		status.Current = &view
	}
	return status
}

// reconcileUpdates moves a terminal current.json into history and audits the
// final result (Requirement 12.7, 12.12). It runs at panel startup and again
// periodically (GET /system/update and the auto-update scheduler tick): the
// helper writes its terminal phase *after* the panel has restarted, so startup
// alone would leave current.json holding the result. reconcileMu serialises the
// calls so a record is audited once even when GETs race the scheduler.
func (s *Server) reconcileUpdates(ctx context.Context) {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	result, err := s.selfStore.Reconcile()
	if err != nil {
		s.logger.Warn("更新状态对账失败", "error", err)
		return
	}
	if record := result.Recovered; record != nil {
		s.logger.Info("更新结果已写入历史", "id", record.ID, "result", record.Result)
		s.auditUpdateRecord(ctx, record)
	}
	if record := result.Interrupted; record != nil {
		s.logger.Warn("发现中断的更新，已记为失败", "id", record.ID)
		s.auditUpdateRecord(ctx, record)
	}
}

// auditUpdateRecord writes the system.update event for a reconciled record.
func (s *Server) auditUpdateRecord(ctx context.Context, record *selfupdate.UpdateRecord) {
	result := "success"
	detail := record.From + " → " + record.To + "（" + record.Trigger + "）"
	if record.Result != selfupdate.PhaseSucceeded {
		result = "failure"
		if record.Error != "" {
			detail += "：" + record.Error
		}
	}
	s.recordAudit(ctx, model.AuditEvent{Action: "system.update", Target: "panel", Result: result, Detail: detail})
}

func (s *Server) handleSystemUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// Read the status first: if the helper already wrote a terminal phase the
	// response still carries it as `current` (the result card), then Reconcile
	// archives it into history and audits it once.
	status := s.panelStatus(r.Context())
	s.reconcileUpdates(r.Context())
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleSystemUpdateCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	status, err := s.panelUpd.Check(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, "E_UPDATE_CHECK", "检查面板新版本失败："+err.Error(), map[string]any{"status": status})
		return
	}
	if state := s.currentUpdate(); state != nil {
		view := state.View()
		status.Current = &view
	}
	writeJSON(w, http.StatusOK, status)
}

// updateApplyRequest is the "立即更新" body: only the version last returned by
// a check is accepted; download URLs come from the signed release manifest.
type updateApplyRequest struct {
	Version string `json:"version"`
}

// updateApplyResponse is the 202 body.
type updateApplyResponse struct {
	UpdateID string                  `json:"updateId"`
	State    *selfupdate.UpdateState `json:"state"`
}

// updateApplyError maps an apply failure to the design's HTTP error table.
type updateApplyError struct {
	status  int
	code    string
	message string
	details map[string]any
}

func (e *updateApplyError) Error() string { return e.message }

func (s *Server) handleSystemUpdateApply(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req updateApplyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	target := strings.TrimSpace(req.Version)
	if target == "" {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "缺少 version 参数", map[string]any{"field": "version"})
		return
	}
	if _, err := version.ParseSemver(target); err != nil {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "version 不是合法的版本号："+err.Error(), map[string]any{"field": "version"})
		return
	}
	state, err := s.applyUpdate(r.Context(), target, selfupdate.TriggerManual)
	if err != nil {
		var applyErr *updateApplyError
		if errors.As(err, &applyErr) {
			s.auditRequest(r, "system.update.apply", "panel", "failure", applyErr.message)
			writeError(w, applyErr.status, applyErr.code, applyErr.message, applyErr.details)
			return
		}
		s.auditRequest(r, "system.update.apply", "panel", "failure", err.Error())
		writeError(w, http.StatusInternalServerError, CodeUpdateStart, err.Error(), nil)
		return
	}
	s.auditRequest(r, "system.update.apply", "panel", "success", state.From+" → "+state.To)
	writeJSON(w, http.StatusAccepted, updateApplyResponse{UpdateID: state.ID, State: state})
}

// applyUpdate is the single entry point of manual and automatic updates: it
// validates the target against the latest check, re-checks canApply, takes the
// process mutex and flock, writes current.json(phase=starting) and launches the
// Update_Helper for the install mode (Requirement 12.3, 12.11).
func (s *Server) applyUpdate(ctx context.Context, target, trigger string) (*selfupdate.UpdateState, error) {
	// The process mutex only covers setup (validation, lock, current.json).
	// It is released before the Helper starts so concurrent requests get an
	// immediate 409 instead of waiting for a slow image pull or download.
	s.applyMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.applyMu.Unlock()
		}
	}()

	status := s.panelStatus(ctx)
	if status.Latest == nil || !sameVersion(target, status.Latest.Version) {
		latest := ""
		if status.Latest != nil {
			latest = status.Latest.Version
		}
		return nil, &updateApplyError{
			status:  http.StatusConflict,
			code:    CodeUpdateVersionMismatch,
			message: "请求的版本与最近一次检查结果不一致，请重新检查更新",
			details: map[string]any{"latest": latest},
		}
	}
	if !s.installDetection.Mode.Valid() {
		reason := "无法识别部署方式"
		return nil, &updateApplyError{
			status:  http.StatusConflict,
			code:    CodeUpdateUnavailable,
			message: reason,
			details: map[string]any{"reason": reason},
		}
	}
	if !status.CanApply {
		if status.ApplyBlockedReason == updates.ApplyBlockedInProgress {
			return nil, s.inProgressError()
		}
		return nil, &updateApplyError{
			status:  http.StatusConflict,
			code:    CodeUpdateUnavailable,
			message: "当前部署无法立即更新：" + status.ApplyBlockedReason,
			details: map[string]any{"reason": status.ApplyBlockedReason},
		}
	}

	if err := s.selfStore.TryLock(); err != nil {
		if errors.Is(err, selfupdate.ErrLocked) {
			return nil, s.inProgressError()
		}
		return nil, &updateApplyError{
			status:  http.StatusInternalServerError,
			code:    CodeUpdateStart,
			message: "获取更新锁失败：" + err.Error(),
			details: map[string]any{"error": err.Error()},
		}
	}
	defer s.selfStore.Unlock()

	// Archive a terminal current.json left by the previous helper before this
	// update overwrites it; otherwise its record (and its audit event) is lost.
	s.reconcileUpdates(ctx)

	now := s.now().UTC()
	if current, err := s.selfStore.Current(); err != nil {
		return nil, &updateApplyError{
			status:  http.StatusInternalServerError,
			code:    CodeUpdateStart,
			message: "读取更新状态失败：" + err.Error(),
			details: map[string]any{"error": err.Error()},
		}
	} else if current != nil && current.InProgress(now) {
		return nil, s.inProgressError()
	}

	state := selfupdate.UpdateState{
		ID:          selfupdate.NewUpdateID(),
		Mode:        string(s.installDetection.Mode),
		Trigger:     trigger,
		From:        s.version,
		To:          status.Latest.Version,
		Phase:       selfupdate.PhaseStarting,
		StartedAt:   now,
		HeartbeatAt: now,
	}
	if s.installDetection.Mode == installmode.ModeNative {
		if asset := updates.SelectAsset(status.Latest, "linux", runtime.GOARCH); asset != nil {
			copied := *asset
			state.Asset = &copied
		}
		if status.Latest.Checksums != nil {
			checksums := *status.Latest.Checksums
			state.Checksums = &checksums
		}
		if cfg, cfgErr := s.settingsSvc.Get(ctx); cfgErr == nil && cfg != nil {
			state.DownloadMirrors = append([]string(nil), cfg.Updates.DownloadMirrors...)
			state.PublicationMirrors = append([]string(nil), cfg.Updates.Mirrors...)
		}
	} else {
		state.Image = status.Latest.Image
	}
	if err := s.selfStore.WriteCurrent(state); err != nil {
		return nil, &updateApplyError{
			status:  http.StatusInternalServerError,
			code:    CodeUpdateStart,
			message: "写入更新状态失败：" + err.Error(),
			details: map[string]any{"error": err.Error()},
		}
	}
	s.applyMu.Unlock()
	locked = false
	if err := s.launchUpdate(ctx, &state, status.Latest); err != nil {
		s.failUpdate(state, err)
		return nil, &updateApplyError{
			status:  http.StatusInternalServerError,
			code:    CodeUpdateStart,
			message: "启动更新失败：" + err.Error(),
			details: map[string]any{"error": err.Error()},
		}
	}
	return &state, nil
}

// inProgressError returns the 409 carrying the current UpdateState.
func (s *Server) inProgressError() *updateApplyError {
	details := map[string]any{}
	if state := s.currentUpdate(); state != nil {
		details["state"] = state
	}
	return &updateApplyError{
		status:  http.StatusConflict,
		code:    CodeUpdateInProgress,
		message: "已有更新正在进行",
		details: details,
	}
}

// launchUpdate starts the Update_Helper for the detected install mode.
func (s *Server) launchUpdate(ctx context.Context, state *selfupdate.UpdateState, latest *updates.Release) error {
	switch s.installDetection.Mode {
	case installmode.ModeNative:
		return s.launchNative(ctx, selfupdate.NativeLaunchOptions{
			InstallDir: nativeInstallDir(),
			DataDir:    s.cfg.DataDir,
			Target:     state.To,
			StatePath:  s.selfStore.CurrentPath(),
			HealthURL:  s.healthURL(),
			ExtraEnv:   nativeUpdateForwardEnv(),
		})
	case installmode.ModeDocker:
		self := s.currentSelf(ctx)
		if !self.OK || self.Container == nil {
			reason := strings.TrimSpace(self.Reason)
			if reason == "" {
				reason = "无法识别面板容器"
			}
			return errors.New(reason)
		}
		dockerAPI, ok := s.dockerAPI.(selfupdate.DockerAPI)
		if !ok {
			return errors.New("Docker API 不可用")
		}
		_, err := s.startDocker(ctx, selfupdate.DockerStartOptions{
			Docker:      dockerAPI,
			Store:       s.selfStore,
			StatePath:   s.selfStore.CurrentPath(),
			UpdateID:    state.ID,
			Target:      state.To,
			Image:       latest.Image,
			ContainerID: self.Container.ID,
			DataDir:     s.cfg.DataDir,
			Arch:        runtime.GOARCH,
			Now:         s.now,
		})
		return err
	default:
		return errors.New("无法识别部署方式")
	}
}

// nativeUpdateForwardEnv collects non-empty proxy and release-mirror settings
// from the panel's environment so systemd-run forwards them to Update_Helper.
func nativeUpdateForwardEnv() []string {
	keys := []string{
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "no_proxy",
		selfupdate.EnvReleaseMirrors,
	}
	var out []string
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			out = append(out, key+"="+value)
		}
	}
	return out
}

// failUpdate records a Helper start failure as failed in history and removes
// current.json so a retry can start immediately.
func (s *Server) failUpdate(state selfupdate.UpdateState, cause error) {
	finished := s.now().UTC()
	state.Phase = selfupdate.PhaseFailed
	state.Error = cause.Error()
	state.FinishedAt = &finished
	state.HeartbeatAt = finished
	if err := s.selfStore.WriteCurrent(state); err != nil {
		s.logger.Warn("写入失败的更新状态失败", "error", err)
	}
	if err := s.selfStore.AppendHistory(state.Record()); err != nil {
		s.logger.Warn("写入更新历史失败", "error", err)
	}
	if err := s.selfStore.DeleteCurrent(); err != nil {
		s.logger.Warn("删除更新状态失败", "error", err)
	}
	s.recordAudit(context.Background(), model.AuditEvent{
		Action: "system.update",
		Target: "panel",
		Result: "failure",
		Detail: state.From + " → " + state.To + "：" + cause.Error(),
	})
}

// healthURL is the /healthz URL the native helper polls. Native installs may
// bind a specific LAN address (install.sh --bind / PANEL_BIND_ADDR); polling
// 127.0.0.1 would then always fail and every update would roll back. Wildcard
// addresses map to loopback, a bare IPv6 address is bracketed.
func (s *Server) healthURL() string {
	host := strings.TrimSpace(s.cfg.Server.Host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::", "0:0:0:0:0:0:0:0":
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(s.cfg.ListenPort())) + "/healthz"
}

// sameVersion compares two version strings, accepting a leading "v".
func sameVersion(a, b string) bool {
	if strings.TrimSpace(a) == strings.TrimSpace(b) {
		return true
	}
	compared, err := version.CompareSemver(a, b)
	return err == nil && compared == 0
}

// updateHistoryResponse is the GET /api/v1/system/update/history body.
type updateHistoryResponse struct {
	Records []selfupdate.UpdateRecord `json:"records"`
}

func (s *Server) handleSystemUpdateHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	limit := selfupdate.DefaultHistoryLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > selfupdate.MaxHistory {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "limit 必须是 1–50 的整数", map[string]any{"field": "limit"})
			return
		}
		limit = parsed
	}
	page, err := s.selfStore.History(limit, 0)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取更新历史失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, updateHistoryResponse{Records: page.Records})
}

// updateSeenRequest carries the history IDs the administrator has viewed.
type updateSeenRequest struct {
	IDs []string `json:"ids"`
}

func (s *Server) handleSystemUpdateHistorySeen(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req updateSeenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	ids := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "ids 不能为空", map[string]any{"field": "ids"})
		return
	}
	if err := s.selfStore.MarkSeen(ids, s.now().UTC()); err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "标记更新记录失败", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
