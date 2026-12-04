package api

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/auth"
	"github.com/itecho23/1nas-tools/internal/model"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type userPayload struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func newUserPayload(user *model.User) userPayload {
	return userPayload{ID: user.ID, Username: user.Username}
}

type loginResponse struct {
	User      userPayload `json:"user"`
	CSRF      string      `json:"csrfToken"`
	ExpiresAt time.Time   `json:"expiresAt"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	username := strings.TrimSpace(req.Username)
	if username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "用户名和密码不能为空", nil)
		return
	}
	ip := clientIP(r)
	user, session, token, err := s.auth.Login(r.Context(), username, req.Password, ip, r.UserAgent())
	if err != nil {
		var limitErr *auth.RateLimitError
		if errors.As(err, &limitErr) {
			seconds := int(math.Ceil(limitErr.RetryAfter.Seconds()))
			if seconds < 1 {
				seconds = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			s.recordAudit(r.Context(), model.AuditEvent{IP: ip, Action: "login", Target: username, Result: "rate_limited"})
			writeError(w, http.StatusTooManyRequests, CodeRateLimited, "登录尝试过于频繁，请稍后再试", map[string]any{"retryAfterSeconds": seconds})
			return
		}
		if errors.Is(err, auth.ErrInvalidCredentials) {
			s.recordAudit(r.Context(), model.AuditEvent{IP: ip, Action: "login", Target: username, Result: "failure"})
			writeError(w, http.StatusUnauthorized, CodeInvalidCredentials, "用户名或密码错误", nil)
			return
		}
		s.logger.Error("login failed", "error", err, "username", username)
		writeError(w, http.StatusInternalServerError, CodeInternal, "登录处理失败", nil)
		return
	}
	userID := user.ID
	s.recordAudit(r.Context(), model.AuditEvent{IP: ip, UserID: &userID, Action: "login", Target: user.Username, Result: "success"})
	s.setSessionCookie(w, r, token, session.ExpiresAt)
	writeJSON(w, http.StatusOK, loginResponse{
		User:      newUserPayload(user),
		CSRF:      session.CSRF,
		ExpiresAt: session.ExpiresAt,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, CodeUnauthorized, "未登录或会话已过期", nil)
		return
	}
	session, ok := sessionFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, CodeUnauthorized, "未登录或会话已过期", nil)
		return
	}
	writeJSON(w, http.StatusOK, loginResponse{
		User:      newUserPayload(user),
		CSRF:      session.CSRF,
		ExpiresAt: session.ExpiresAt,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	session, ok := sessionFromContext(r.Context())
	if ok {
		if err := s.auth.Logout(r.Context(), session.ID); err != nil {
			s.logger.Warn("logout failed", "error", err)
		}
	}
	if user, ok := userFromContext(r.Context()); ok {
		userID := user.ID
		s.recordAudit(r.Context(), model.AuditEvent{IP: clientIP(r), UserID: &userID, Action: "logout", Target: user.Username, Result: "success"})
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}
