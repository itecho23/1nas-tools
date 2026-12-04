package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/settings"
)

type settingsResponse struct {
	*settings.Settings
	Updated         bool `json:"updated"`
	RestartRequired bool `json:"restartRequired"`
}

func (s *Server) handleSettingsGet(w http.ResponseWriter, r *http.Request) {
	value, err := s.settingsSvc.Get(r.Context())
	if err != nil {
		s.logger.Error("read settings failed", "error", err)
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取设置失败", nil)
		return
	}
	s.applyHostPaths(r.Context(), value)
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) handleSettingsPatch(w http.ResponseWriter, r *http.Request) {
	var patch settings.Patch
	if err := decodeJSON(w, r, &patch); err != nil {
		writeDecodeError(w, err)
		return
	}
	updated, restartRequired, err := s.settingsSvc.Update(r.Context(), patch)
	if err != nil {
		s.auditRequest(r, "settings.update", "settings", "failure", err.Error())
		writeSettingsError(w, err)
		return
	}
	detail := ""
	if body, marshalErr := json.Marshal(patch); marshalErr == nil {
		detail = string(body)
	}
	s.auditRequest(r, "settings.update", "settings", "success", detail)
	s.applyHostPaths(r.Context(), updated)
	writeJSON(w, http.StatusOK, settingsResponse{Settings: updated, Updated: true, RestartRequired: restartRequired})
}

func writeSettingsError(w http.ResponseWriter, err error) {
	var validation *settings.ValidationError
	if errors.As(err, &validation) {
		status := http.StatusBadRequest
		switch validation.Code {
		case CodeFileRootNotFound:
			status = http.StatusNotFound
		case settings.CodeAutoUpdateUnavailable:
			status = http.StatusConflict
		}
		details := validation.Details
		if details == nil {
			details = map[string]any{}
		}
		if validation.Field != "" {
			details["field"] = validation.Field
		}
		writeError(w, status, validation.Code, validation.Message, details)
		return
	}
	writeError(w, http.StatusInternalServerError, CodeInternal, "更新设置失败", nil)
}

// auditRequest records an audit event attributed to the current session user.
func (s *Server) auditRequest(r *http.Request, action, target, result, detail string) {
	event := model.AuditEvent{
		IP:     clientIP(r),
		Action: action,
		Target: target,
		Result: result,
		Detail: detail,
	}
	if user, ok := userFromContext(r.Context()); ok {
		id := user.ID
		event.UserID = &id
	}
	s.recordAudit(r.Context(), event)
}
