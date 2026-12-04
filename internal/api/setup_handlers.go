package api

import (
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
			response.DataRoot = dataRoot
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
	dataRoot, mountedDataRoot, err := s.resolveWritableDir(req.DataRoot, datalayout.AppDataDir(s.cfg.DataDir), "dataRoot")
	if err != nil {
		writeValidationError(w, err)
		return
	}
	backupDir, mountedBackupDir, err := s.resolveWritableDir(req.BackupDir, datalayout.BackupsDir(s.cfg.DataDir), "backupDir")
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
// sure it is creatable and writable. Empty input falls back to a manager path.
func (s *Server) resolveWritableDir(input, fallback, field string) (string, string, error) {
	logical := strings.TrimSpace(input)
	provided := logical != ""
	mounted := ""
	if logical == "" {
		logical = fallback
		mounted = fallback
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
		if clean == s.cfg.DataDir || strings.HasPrefix(clean, s.cfg.DataDir+"/") {
			return "", "", &validationError{code: CodeInvalidDataRoot, message: field + " 不能位于管理器数据目录内", details: map[string]any{"field": field}}
		}
		logical = clean
		mounted = clean
		if s.cfg.HostRoot != "" {
			mounted = filepath.Join(s.cfg.HostRoot, strings.TrimPrefix(clean, "/"))
		}
	}
	if err := os.MkdirAll(mounted, 0o750); err != nil {
		return "", "", &validationError{code: CodeDataRootNotWritable, message: fmt.Sprintf("%s 无法创建：%v", field, err), details: map[string]any{"field": field, "path": logical}}
	}
	resolved, err := filepath.EvalSymlinks(mounted)
	if err != nil {
		return "", "", &validationError{code: CodeDataRootNotWritable, message: fmt.Sprintf("%s 无法解析：%v", field, err), details: map[string]any{"field": field, "path": logical}}
	}
	if provided && s.cfg.HostRoot != "" {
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
