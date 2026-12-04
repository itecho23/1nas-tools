package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/itecho23/1nas-tools/internal/hostfs"
)

// settingLastInstallMode records the Install_Mode the data directory was last
// started with (Requirement 16.16).
const settingLastInstallMode = "install.lastMode"

// modeChangeInfo tells the UI that the deployment mode changed since the last
// acknowledged start.
type modeChangeInfo struct {
	Previous         string               `json:"previous"`
	Current          string               `json:"current"`
	MissingInstances []modeChangeInstance `json:"missingInstances,omitempty"`
}

// modeChangeInstance lists the stored paths of one instance that are not
// valid on the current host.
type modeChangeInstance struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Paths []string `json:"paths"`
}

// initModeChange compares the detected mode with settings.install.lastMode.
// It writes the setting on first start, and on a change logs a warning, checks
// every recorded path and publishes the result through GET /api/v1/host.
func (s *Server) initModeChange(ctx context.Context) {
	mode := s.installDetection.Mode
	if !mode.Valid() {
		return
	}
	current := string(mode)
	previous, ok, err := s.store.GetSetting(ctx, settingLastInstallMode)
	if err != nil {
		s.logger.Warn("read install.lastMode failed", "error", err)
		return
	}
	previous = strings.TrimSpace(previous)
	if !ok || previous == "" {
		if err := s.store.SetSetting(ctx, settingLastInstallMode, current); err != nil {
			s.logger.Warn("write install.lastMode failed", "error", err)
		}
		return
	}
	if previous == current {
		return
	}

	missing := s.missingInstancePaths(ctx)
	info := &modeChangeInfo{Previous: previous, Current: current, MissingInstances: missing}
	s.modeChangeMu.Lock()
	s.modeChange = info
	s.modeChangeMu.Unlock()

	s.logger.Warn(fmt.Sprintf("部署方式已从 %s 变更为 %s", previous, current), "from", previous, "to", current)
	for _, instance := range missing {
		s.logger.Warn("部署方式变更后实例路径不存在",
			"instance", instance.ID, "name", instance.Name, "paths", instance.Paths)
	}
	// The recorded mode stays unchanged until the administrator acknowledges
	// the notice, so a restart before then shows it again.
}

// currentModeChange returns a copy of the pending notice, or nil.
func (s *Server) currentModeChange() *modeChangeInfo {
	s.modeChangeMu.Lock()
	defer s.modeChangeMu.Unlock()
	if s.modeChange == nil {
		return nil
	}
	copy := *s.modeChange
	return &copy
}

// missingInstancePaths checks the stored compose_dir and mount host paths of
// every instance against the host filesystem.
func (s *Server) missingInstancePaths(ctx context.Context) []modeChangeInstance {
	details, err := s.instances.List(ctx)
	if err != nil {
		s.logger.Warn("list instances for mode change check failed", "error", err)
		return nil
	}
	if len(details) == 0 {
		return nil
	}
	fs, err := hostfs.New(hostfs.Options{HostRoot: s.cfg.HostRoot, DataDir: s.cfg.DataDir})
	if err != nil {
		s.logger.Warn("host filesystem unavailable for mode change check", "error", err)
		return nil
	}
	missing := make([]modeChangeInstance, 0, len(details))
	for _, detail := range details {
		var paths []string
		if path := strings.TrimSpace(detail.ComposeDir); path != "" && !hostPathExists(fs, path) {
			paths = append(paths, path)
		}
		for _, mount := range detail.Mounts {
			path := strings.TrimSpace(mount.HostPath)
			if path == "" || path == "..." || containsString(paths, path) {
				continue
			}
			if !hostPathExists(fs, path) {
				paths = append(paths, path)
			}
		}
		if len(paths) > 0 {
			missing = append(missing, modeChangeInstance{ID: detail.ID, Name: detail.Name, Paths: paths})
		}
	}
	return missing
}

func hostPathExists(fs *hostfs.FS, path string) bool {
	info, err := fs.Check(path)
	return err == nil && info.Exists
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// handleAckModeChange records the current mode and clears the notice
// (POST /api/v1/system/install/ack-mode-change).
func (s *Server) handleAckModeChange(w http.ResponseWriter, r *http.Request) {
	mode := s.installDetection.Mode
	if !mode.Valid() {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "无法识别当前部署方式", nil)
		return
	}
	if err := s.store.SetSetting(r.Context(), settingLastInstallMode, string(mode)); err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "保存部署方式失败", nil)
		return
	}
	s.modeChangeMu.Lock()
	s.modeChange = nil
	s.modeChangeMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
