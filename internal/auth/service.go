package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/store"
)

var (
	// ErrInvalidCredentials is returned for a wrong username or password.
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	// ErrUnauthorized is returned when a session token is missing or stale.
	ErrUnauthorized = errors.New("auth: unauthorized")
)

// RateLimitError indicates that login attempts are throttled.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("auth: too many login attempts, retry after %s", e.RetryAfter)
}

// Service coordinates users, sessions and throttling.
type Service struct {
	store      *store.Store
	sessionTTL time.Duration
	limiter    *RateLimiter
	now        func() time.Time
}

// Options configures the auth service.
type Options struct {
	SessionTTL       time.Duration
	LoginMaxAttempts int
	LoginWindow      time.Duration
	Now              func() time.Time
}

// New creates the auth service.
func New(st *store.Store, opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 24 * time.Hour
	}
	if opts.LoginMaxAttempts <= 0 {
		opts.LoginMaxAttempts = 5
	}
	if opts.LoginWindow <= 0 {
		opts.LoginWindow = 5 * time.Minute
	}
	return &Service{
		store:      st,
		sessionTTL: opts.SessionTTL,
		limiter:    NewRateLimiter(opts.LoginMaxAttempts, opts.LoginWindow),
		now:        now,
	}
}

// SessionTTL returns the configured session lifetime.
func (s *Service) SessionTTL() time.Duration { return s.sessionTTL }

// Login validates credentials and creates a session. It returns the user, the
// session and the raw cookie token (only the hash is stored).
func (s *Service) Login(ctx context.Context, username, password, ip, userAgent string) (*model.User, *model.Session, string, error) {
	key := rateLimitKey(ip, username)
	if allowed, retry := s.limiter.Check(key); !allowed {
		return nil, nil, "", &RateLimitError{RetryAfter: retry}
	}
	user, err := s.store.GetUserByUsername(ctx, strings.TrimSpace(username))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.limiter.Fail(key)
			return nil, nil, "", ErrInvalidCredentials
		}
		return nil, nil, "", err
	}
	ok, err := VerifyPassword(user.PasswordHash, password)
	if err != nil || !ok {
		s.limiter.Fail(key)
		return nil, nil, "", ErrInvalidCredentials
	}
	s.limiter.Reset(key)

	rawToken, err := randomToken(32)
	if err != nil {
		return nil, nil, "", err
	}
	csrf, err := randomToken(32)
	if err != nil {
		return nil, nil, "", err
	}
	now := s.now().UTC()
	session := &model.Session{
		ID:        TokenID(rawToken),
		UserID:    user.ID,
		CSRF:      csrf,
		CreatedAt: now,
		ExpiresAt: now.Add(s.sessionTTL),
		IP:        ip,
		UserAgent: userAgent,
	}
	if err := s.store.CreateSession(ctx, session); err != nil {
		return nil, nil, "", err
	}
	return user, session, rawToken, nil
}

// Authenticate resolves a raw cookie token to a user and session.
func (s *Service) Authenticate(ctx context.Context, rawToken string) (*model.User, *model.Session, error) {
	if strings.TrimSpace(rawToken) == "" {
		return nil, nil, ErrUnauthorized
	}
	session, err := s.store.GetSession(ctx, TokenID(rawToken))
	if err != nil {
		return nil, nil, ErrUnauthorized
	}
	if !session.ExpiresAt.After(s.now().UTC()) {
		_ = s.store.DeleteSession(ctx, session.ID)
		return nil, nil, ErrUnauthorized
	}
	user, err := s.store.GetUserByID(ctx, session.UserID)
	if err != nil {
		return nil, nil, ErrUnauthorized
	}
	return user, session, nil
}

// Logout deletes a session.
func (s *Service) Logout(ctx context.Context, sessionID string) error {
	return s.store.DeleteSession(ctx, sessionID)
}

func rateLimitKey(ip, username string) string {
	return strings.ToLower(strings.TrimSpace(username)) + "|" + ip
}

// TokenID hashes a raw session token for storage.
func TokenID(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func randomToken(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("auth: generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
