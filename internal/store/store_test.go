package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
)

func TestOpenMigratesAndPersists(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "panel.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	for _, table := range []string{"users", "sessions", "settings", "host_snapshots", "audit_events"} {
		var name string
		err := st.db.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&name)
		if err != nil {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}

	user, err := st.CreateInitialAdmin(ctx, InitialAdminParams{
		Username:     "admin",
		PasswordHash: "hash",
		Settings:     map[string]string{"setup_completed": "true"},
		Audit:        &model.AuditEvent{Action: "setup", Result: "success"},
	})
	if err != nil {
		t.Fatalf("CreateInitialAdmin: %v", err)
	}
	if user.ID == 0 || user.Username != "admin" {
		t.Fatalf("unexpected user: %+v", user)
	}
	got, err := st.GetUserByUsername(ctx, "admin")
	if err != nil || got.ID != user.ID {
		t.Fatalf("GetUserByUsername = %+v, %v", got, err)
	}
	if value, ok, err := st.GetSetting(ctx, "setup_completed"); err != nil || !ok || value != "true" {
		t.Fatalf("setting = %q %v %v", value, ok, err)
	}

	session := &model.Session{
		ID:        "abc",
		UserID:    user.ID,
		CSRF:      "csrf",
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(time.Hour),
		IP:        "127.0.0.1",
	}
	if err := st.CreateSession(ctx, session); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	loaded, err := st.GetSession(ctx, "abc")
	if err != nil || loaded.UserID != user.ID {
		t.Fatalf("GetSession = %+v, %v", loaded, err)
	}
	if _, err := st.GetSession(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing session err = %v", err)
	}
	if _, err := st.SaveHostSnapshot(ctx, "{}"); err != nil {
		t.Fatalf("SaveHostSnapshot: %v", err)
	}
	if err := st.InsertAudit(ctx, &model.AuditEvent{Action: "login", Result: "success"}); err != nil {
		t.Fatalf("InsertAudit: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if count, err := reopened.CountUsers(ctx); err != nil || count != 1 {
		t.Fatalf("CountUsers = %d, %v", count, err)
	}
}
