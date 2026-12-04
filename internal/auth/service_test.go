package auth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/store"
)

func newAuthFixture(t *testing.T, maxAttempts int) (*Service, *store.Store, func() time.Time) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hash, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if _, err := st.CreateInitialAdmin(context.Background(), store.InitialAdminParams{
		Username:     "admin",
		PasswordHash: hash,
		Settings:     map[string]string{"setup_completed": "true"},
	}); err != nil {
		t.Fatalf("CreateInitialAdmin: %v", err)
	}
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := base
	clock := func() time.Time { return now }
	svc := New(st, Options{
		SessionTTL:       time.Hour,
		LoginMaxAttempts: maxAttempts,
		LoginWindow:      time.Minute,
		Now:              clock,
	})
	svc.limiter.now = clock
	return svc, st, func() time.Time { return now }
}

func TestLoginCreatesSessionAndAuthenticate(t *testing.T) {
	svc, _, _ := newAuthFixture(t, 5)
	ctx := context.Background()
	user, session, rawToken, err := svc.Login(ctx, "admin", "correct horse battery", "127.0.0.1", "test")
	if err != nil {
		t.Fatalf("Login: %v", err)
	}
	if user.Username != "admin" || rawToken == "" || session.CSRF == "" {
		t.Fatalf("unexpected login result: %+v %+v %q", user, session, rawToken)
	}
	authUser, authSession, err := svc.Authenticate(ctx, rawToken)
	if err != nil || authUser.ID != user.ID || authSession.ID != session.ID {
		t.Fatalf("Authenticate = %+v %+v %v", authUser, authSession, err)
	}
	if _, _, err := svc.Authenticate(ctx, "wrong-token"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("wrong token err = %v", err)
	}
	if err := svc.Logout(ctx, session.ID); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if _, _, err := svc.Authenticate(ctx, rawToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("session after logout err = %v", err)
	}
}

func TestLoginRejectsWrongPassword(t *testing.T) {
	svc, _, _ := newAuthFixture(t, 5)
	if _, _, _, err := svc.Login(context.Background(), "admin", "wrong password", "127.0.0.1", "test"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoginRateLimit(t *testing.T) {
	svc, _, _ := newAuthFixture(t, 2)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, _, _, err := svc.Login(ctx, "admin", "wrong password", "127.0.0.1", "test"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d err = %v", i, err)
		}
	}
	_, _, _, err := svc.Login(ctx, "admin", "wrong password", "127.0.0.1", "test")
	var limitErr *RateLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("expected RateLimitError, got %v", err)
	}
	if limitErr.RetryAfter <= 0 {
		t.Fatalf("retry after = %s", limitErr.RetryAfter)
	}
}
