package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/auth"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/store"
)

type setupStatusResponse struct {
	Initialized   bool   `json:"initialized"`
	SetupRequired bool   `json:"setupRequired"`
	Version       string `json:"version"`
	DataRoot      string `json:"dataRoot,omitempty"`
}

type setupRequest struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	DataRoot  string `json:"dataRoot"`
	BackupDir string `json:"backupDir"`
	// Port is the new listen port; 0 or the current port keeps it.
	Port int `json:"port"`
}

type setupResponse struct {
	Initialized bool        `json:"initialized"`
	User        userPayload `json:"user"`
	DataRoot    string      `json:"dataRoot"`
	BackupDir   string      `json:"backupDir"`
	Port        int         `json:"port"`
	PortChanged bool        `json:"portChanged"`
}

type validationError struct {
	code    string
	message string
	details map[string]any
}

func (e *validationError) Error() string { return e.message }

var forbiddenHostPaths = []string{"/", "/etc", "/proc", "/sys", "/dev", "/boot", "/var/run", "/var/lib/docker"}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	initialized := s.initialized.Load()
	response := setupStatusResponse{
		Initialized:   initialized,
		SetupRequired: !initialized,
		Version:       s.version,
	}
	if initialized {
		if dataRoot, ok, err := s.store.GetSetting(r.Context(), "data_root"); err == nil && ok {
			response.DataRoot = s.pathMapper(r.Context()).ToHost(dataRoot)
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	if s.initialized.Load() {
		writeError(w, http.StatusConflict, CodeAlreadyInitialized, "管理器已经完成初始化", nil)
		return
	}
	var req setupRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		username = "admin"
	}
	if err := auth.ValidateUsername(username); err != nil {
		writeError(w, http.StatusBadRequest, CodeInvalidUsername, "用户名格式不正确：3-32 位字母、数字、点、横线或下划线", nil)
		return
	}
	if err := auth.ValidatePassword(req.Password); err != nil {
		writeError(w, http.StatusBadRequest, CodeWeakPassword, fmt.Sprintf("密码至少需要 %d 位", auth.MinPasswordLength), map[string]any{"minLength": auth.MinPasswordLength})
		return
	}
	dataRoot, mountedDataRoot, err := s.resolveWritableDir(r.Context(), req.DataRoot, datalayout.AppDataDir(s.cfg.DataDir), "dataRoot")
	if err != nil {
		writeValidationError(w, err)
		return
	}
	backupDir, mountedBackupDir, err := s.resolveWritableDir(r.Context(), req.BackupDir, datalayout.BackupsDir(s.cfg.DataDir), "backupDir")
	if err != nil {
		writeValidationError(w, err)
		return
	}
	// Reserve the new port before anything is written, so a busy port fails
	// setup cleanly instead of leaving an admin on the old port.
	port := s.cfg.ListenPort()
	var commitPort func()
	if req.Port != 0 && req.Port != port {
		if req.Port < 1 || req.Port > 65535 {
			writeError(w, http.StatusBadRequest, CodePortUnavailable, "端口范围为 1-65535", map[string]any{"field": "port"})
			return
		}
		info := s.portInfo()
		if !info.Editable {
			writeError(w, http.StatusBadRequest, CodePortUnavailable, info.Reason, map[string]any{"field": "port"})
			return
		}
		commit, release, err := s.portControl.Reserve(req.Port)
		if err != nil {
			writeError(w, http.StatusBadRequest, CodePortUnavailable, fmt.Sprintf("端口 %d 已被占用", req.Port), map[string]any{"field": "port", "port": req.Port})
			return
		}
		committed := false
		defer func() {
			if !committed {
				release()
			}
		}()
		commitPort = func() {
			committed = true
			commit()
		}
		port = req.Port
	}
	passwordHash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.logger.Error("hash password failed", "error", err)
		writeError(w, http.StatusInternalServerError, CodeInternal, "创建管理员失败", nil)
		return
	}
	now := s.now().UTC()
	settings := map[string]string{
		"setup_completed":    "true",
		"data_root":          dataRoot,
		"data_root_mounted":  mountedDataRoot,
		"backup_dir":         backupDir,
		"backup_dir_mounted": mountedBackupDir,
		"initialized_at":     now.Format(time.RFC3339),
	}
	if commitPort != nil {
		settings["server_port"] = strconv.Itoa(port)
	}
	user, err := s.store.CreateInitialAdmin(r.Context(), store.InitialAdminParams{
		Username:     username,
		PasswordHash: passwordHash,
		Settings:     settings,
		Audit: &model.AuditEvent{
			IP:     clientIP(r),
			Action: "setup",
			Target: username,
			Result: "success",
		},
	})
	if err != nil {
		s.logger.Error("create initial admin failed", "error", err)
		writeError(w, http.StatusInternalServerError, CodeInternal, "创建管理员失败", nil)
		return
	}
	s.initialized.Store(true)
	if err := s.settingsSvc.EnsureDefaultRoots(r.Context()); err != nil {
		s.logger.Warn("ensure default file roots failed", "error", err)
	}
	if commitPort != nil {
		commitPort()
		s.cfg.SetListenPort(port)
	}
	writeJSON(w, http.StatusCreated, setupResponse{
		Initialized: true,
		User:        newUserPayload(user),
		DataRoot:    dataRoot,
		BackupDir:   backupDir,
		Port:        port,
		PortChanged: commitPort != nil,
	})
}

func writeValidationError(w http.ResponseWriter, err error) {
	var verr *validationError
	if errors.As(err, &verr) {
		writeError(w, http.StatusBadRequest, verr.code, verr.message, verr.details)
		return
	}
	writeError(w, http.StatusBadRequest, CodeInvalidRequest, err.Error(), nil)
}

// resolveWritableDir validates a user supplied absolute host path and makes
// sure it is creatable and writable. Empty input falls back to a manager path
// (mapped to the real host path in Docker mode so deployed sibling containers
// always bind-mount host directories).
func (s *Server) resolveWritableDir(ctx context.Context, input, fallback, field string) (string, string, error) {
	logical := strings.TrimSpace(input)
	provided := logical != ""
	mounted := ""
	viaDirectMount := false
	mapper := s.pathMapper(ctx)
	hostDataDir := mapper.ToHost(s.cfg.DataDir)
	if logical == "" {
		mounted = fallback
		logical = mapper.ToHost(fallback)
		if logical == "" {
			logical = fallback
		}
	} else {
		if !filepath.IsAbs(logical) {
			return "", "", &validationError{code: CodeInvalidDataRoot, message: field + " 必须是绝对路径", details: map[string]any{"field": field}}
		}
		if strings.Contains(logical, "..") {
			return "", "", &validationError{code: CodeInvalidDataRoot, message: field + " 不能包含 ..", details: map[string]any{"field": field}}
		}
		clean := filepath.Clean(logical)
		for _, forbidden := range forbiddenHostPaths {
			if clean == forbidden || (forbidden != "/" && strings.HasPrefix(clean, forbidden+"/")) {
				return "", "", &validationError{code: CodeInvalidDataRoot, message: field + " 不能指向系统目录：" + clean, details: map[string]any{"field": field, "forbidden": forbidden}}
			}
		}
		allowedSubdir := func(base string) bool {
			if base == "" {
				return false
			}
			if field == "dataRoot" && pathWithin(clean, datalayout.AppDataDir(base)) {
				return true
			}
			if field == "backupDir" && pathWithin(clean, datalayout.BackupsDir(base)) {
				return true
			}
			return false
		}
		if (pathWithin(clean, s.cfg.DataDir) && !allowedSubdir(s.cfg.DataDir)) ||
			(hostDataDir != "" && pathWithin(clean, hostDataDir) && !allowedSubdir(hostDataDir)) {
			return "", "", &validationError{code: CodeInvalidDataRoot, message: field + " 不能位于管理器数据目录内", details: map[string]any{"field": field}}
		}
		logical = s.normalizeDeployHostPath(ctx, clean)
		mounted, viaDirectMount = s.containerWritablePath(ctx, logical)
		if !viaDirectMount && s.installDetection.Mode == installmode.ModeDocker && s.cfg.HostRoot != "" {
			if _, statErr := os.Stat(s.cfg.HostRoot); statErr != nil {
				return "", "", &validationError{code: CodeDataRootNotWritable, message: field + " 无法在容器内写入：未挂载 /host 且该目录未挂载进面板容器，请留空使用默认目录或挂载该目录", details: map[string]any{"field": field, "path": logical}}
			}
		}
	}
	dirMode := os.FileMode(0o750)
	if field == "dataRoot" {
		// Shared appdata parent must be traversable (0755) so official non-root
		// containers without PUID/PGID (nginx, postgres, grafana, etc.) can reach
		// their mounted subdirectory without 403/EACCES.
		dirMode = 0o755
	}
	_, statBeforeErr := os.Stat(mounted)
	if err := os.MkdirAll(mounted, dirMode); err != nil {
		return "", "", &validationError{code: CodeDataRootNotWritable, message: fmt.Sprintf("%s 无法创建：%v", field, err), details: map[string]any{"field": field, "path": logical}}
	}
	if os.IsNotExist(statBeforeErr) {
		_ = os.Chmod(mounted, dirMode)
	}
	resolved, err := filepath.EvalSymlinks(mounted)
	if err != nil {
		return "", "", &validationError{code: CodeDataRootNotWritable, message: fmt.Sprintf("%s 无法解析：%v", field, err), details: map[string]any{"field": field, "path": logical}}
	}
	if provided && !viaDirectMount && s.cfg.HostRoot != "" {
		hostRootResolved, err := filepath.EvalSymlinks(s.cfg.HostRoot)
		if err == nil && !pathWithin(resolved, hostRootResolved) {
			return "", "", &validationError{code: CodeInvalidDataRoot, message: field + " 解析符号链接后超出 /host 范围", details: map[string]any{"field": field, "path": logical}}
		}
	}
	mounted = resolved
	probe, err := os.CreateTemp(mounted, ".panel-setup-*")
	if err != nil {
		return "", "", &validationError{code: CodeDataRootNotWritable, message: fmt.Sprintf("%s 不可写：%v", field, err), details: map[string]any{"field": field, "path": logical}}
	}
	name := probe.Name()
	if _, err := probe.WriteString("ok"); err != nil {
		probe.Close()
		os.Remove(name)
		return "", "", &validationError{code: CodeDataRootNotWritable, message: fmt.Sprintf("%s 写入失败：%v", field, err), details: map[string]any{"field": field, "path": logical}}
	}
	probe.Close()
	os.Remove(name)
	return logical, mounted, nil
}

func pathWithin(path, root string) bool {
	if path == root {
		return true
	}
	root = strings.TrimSuffix(root, string(filepath.Separator))
	return strings.HasPrefix(path, root+string(filepath.Separator))
}
