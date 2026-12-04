// Package store implements the SQLite persistence layer for the panel.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/itecho23/1nas-tools/internal/model"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("store: not found")

// ErrSchemaTooNew is the sentinel wrapped by SchemaTooNewError. Callers can
// test it with errors.Is when only the fact matters, or use errors.As to read
// the applied and supported versions for the user-facing message.
var ErrSchemaTooNew = errors.New("store: panel.db 由更高版本的面板写入")

// SchemaTooNewError reports that panel.db contains migration names this
// binary does not embed (Requirement 16.17). Applied is the highest applied
// migration name, Supported the highest embedded one; both are compared
// lexicographically, which is the order migrations are applied in.
type SchemaTooNewError struct {
	Applied   string
	Supported string
}

func (e *SchemaTooNewError) Error() string {
	return fmt.Sprintf("panel.db 的数据版本 %s 高于当前面板支持的 %s，请使用更高版本的面板", e.Applied, e.Supported)
}

// Unwrap exposes ErrSchemaTooNew.
func (e *SchemaTooNewError) Unwrap() error { return ErrSchemaTooNew }

const timeLayout = time.RFC3339Nano

// Store is a SQLite backed repository.
type Store struct {
	db   *sql.DB
	path string
}

// Open opens (and creates when needed) the SQLite database and applies
// embedded migrations.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("store: empty database path")
	}
	var dsn string
	if path == ":memory:" {
		dsn = "file:panel-memory?mode=memory&cache=shared&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"
	} else {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("store: resolve path: %w", err)
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
			return nil, fmt.Errorf("store: create data dir: %w", err)
		}
		u := url.URL{Scheme: "file", Path: abs}
		q := u.Query()
		q.Add("_pragma", "busy_timeout(5000)")
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "foreign_keys(ON)")
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	// SQLite writes must be serialized; a single connection also makes
	// in-memory databases deterministic in tests.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: ping sqlite: %w", err)
	}
	st := &Store{db: db, path: path}
	if err := st.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return st, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}
	supported, err := SupportedMigrations()
	if err != nil {
		return err
	}
	applied, err := s.AppliedMigrations(ctx)
	if err != nil {
		return err
	}
	if err := checkSchema(applied, supported); err != nil {
		return err
	}
	for _, name := range supported {
		var applied int
		if err := s.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM schema_migrations WHERE version = ?", name).Scan(&applied); err != nil {
			return fmt.Errorf("store: check migration %s: %w", name, err)
		}
		if applied > 0 {
			continue
		}
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("store: read migration %s: %w", name, err)
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin migration %s: %w", name, err)
		}
		for _, stmt := range splitStatements(string(body)) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: apply migration %s: %w", name, err)
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", name, nowUTC()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("store: record migration %s: %w", name, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %s: %w", name, err)
		}
	}
	return nil
}

// SupportedMigrations returns the embedded migration names in apply order
// (lexicographic).
func SupportedMigrations() ([]string, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("store: list migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// AppliedMigrations returns the names recorded in schema_migrations.
func (s *Store) AppliedMigrations(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return []string{}, nil
		}
		return nil, fmt.Errorf("store: list applied migrations: %w", err)
	}
	defer rows.Close()
	names := make([]string, 0, 8)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("store: scan applied migration: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list applied migrations: %w", err)
	}
	sort.Strings(names)
	return names, nil
}

// HighestMigration returns the lexicographically last name, i.e. the highest
// schema version, or "" when names is empty.
func HighestMigration(names []string) string {
	highest := ""
	for _, name := range names {
		if name > highest {
			highest = name
		}
	}
	return highest
}

// SchemaSupported reports whether every applied migration belongs to the
// embedded set (Requirement 16.17). It also returns the highest applied and
// highest supported names for diagnostics.
func SchemaSupported(applied, supported []string) (ok bool, appliedHighest, supportedHighest string) {
	supportedSet := make(map[string]struct{}, len(supported))
	for _, name := range supported {
		supportedSet[name] = struct{}{}
	}
	appliedHighest = HighestMigration(applied)
	supportedHighest = HighestMigration(supported)
	for _, name := range applied {
		if _, known := supportedSet[name]; !known {
			return false, appliedHighest, supportedHighest
		}
	}
	return true, appliedHighest, supportedHighest
}

// checkSchema returns SchemaTooNewError when an applied migration is unknown
// to this binary.
func checkSchema(applied, supported []string) error {
	ok, appliedHighest, supportedHighest := SchemaSupported(applied, supported)
	if ok {
		return nil
	}
	return &SchemaTooNewError{Applied: appliedHighest, Supported: supportedHighest}
}

// OpenReadOnly opens an existing panel.db with mode=ro without applying
// migrations. It is used by the data-info subcommand, which must be able to
// run while another panel process owns the database (Requirement 16.10).
func OpenReadOnly(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("store: empty database path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("store: resolve path: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("store: %s 是目录，不是数据库文件", path)
	}
	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: ping sqlite: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

func splitStatements(script string) []string {
	raw := strings.Split(script, ";")
	statements := make([]string, 0, len(raw))
	for _, part := range raw {
		stmt := strings.TrimSpace(part)
		if stmt != "" {
			statements = append(statements, stmt)
		}
	}
	return statements
}

func nowUTC() string { return time.Now().UTC().Format(timeLayout) }

func parseTime(raw string) time.Time {
	t, err := time.Parse(timeLayout, raw)
	if err == nil {
		return t
	}
	t, _ = time.Parse(time.RFC3339, raw)
	return t
}

// Ping verifies the database connection.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// InitialAdminParams groups the writes performed by the first-run setup.
type InitialAdminParams struct {
	Username     string
	PasswordHash string
	Settings     map[string]string
	Audit        *model.AuditEvent
}

// CreateInitialAdmin atomically creates the first administrator, writes the
// initial settings and records an audit event.
func (s *Store) CreateInitialAdmin(ctx context.Context, params InitialAdminParams) (*model.User, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin setup: %w", err)
	}
	now := time.Now().UTC()
	res, err := tx.ExecContext(ctx,
		"INSERT INTO users (username, password_hash, created_at, updated_at) VALUES (?, ?, ?, ?)",
		params.Username, params.PasswordHash, now.Format(timeLayout), now.Format(timeLayout))
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("store: insert admin: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("store: admin id: %w", err)
	}
	for key, value := range params.Settings {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
			key, value, now.Format(timeLayout)); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("store: write setting %s: %w", key, err)
		}
	}
	if params.Audit != nil {
		if err := insertAuditTx(ctx, tx, params.Audit); err != nil {
			_ = tx.Rollback()
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit setup: %w", err)
	}
	return &model.User{ID: id, Username: params.Username, PasswordHash: params.PasswordHash, CreatedAt: now}, nil
}

// GetUserByUsername loads a user by name.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*model.User, error) {
	row := s.db.QueryRowContext(ctx, "SELECT id, username, password_hash, created_at FROM users WHERE username = ?", username)
	return scanUser(row)
}

// GetUserByID loads a user by id.
func (s *Store) GetUserByID(ctx context.Context, id int64) (*model.User, error) {
	row := s.db.QueryRowContext(ctx, "SELECT id, username, password_hash, created_at FROM users WHERE id = ?", id)
	return scanUser(row)
}

func scanUser(row *sql.Row) (*model.User, error) {
	var user model.User
	var created string
	if err := row.Scan(&user.ID, &user.Username, &user.PasswordHash, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("store: scan user: %w", err)
	}
	user.CreatedAt = parseTime(created)
	return &user, nil
}

// CountUsers returns the number of administrators.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM users").Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count users: %w", err)
	}
	return count, nil
}

// CountInstances returns the number of deployed application instances.
func (s *Store) CountInstances(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM instances").Scan(&count); err != nil {
		return 0, fmt.Errorf("store: count instances: %w", err)
	}
	return count, nil
}

// CreateSession persists a session.
func (s *Store) CreateSession(ctx context.Context, session *model.Session) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO sessions (id, user_id, csrf_token, created_at, expires_at, ip, user_agent) VALUES (?, ?, ?, ?, ?, ?, ?)",
		session.ID, session.UserID, session.CSRF, session.CreatedAt.UTC().Format(timeLayout),
		session.ExpiresAt.UTC().Format(timeLayout), session.IP, session.UserAgent)
	if err != nil {
		return fmt.Errorf("store: create session: %w", err)
	}
	return nil
}

// GetSession loads a session by hashed id.
func (s *Store) GetSession(ctx context.Context, id string) (*model.Session, error) {
	var session model.Session
	var created, expires string
	err := s.db.QueryRowContext(ctx,
		"SELECT id, user_id, csrf_token, created_at, expires_at, ip, user_agent FROM sessions WHERE id = ?", id).
		Scan(&session.ID, &session.UserID, &session.CSRF, &created, &expires, &session.IP, &session.UserAgent)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("store: get session: %w", err)
	}
	session.CreatedAt = parseTime(created)
	session.ExpiresAt = parseTime(expires)
	return &session, nil
}

// DeleteSession removes one session.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	return nil
}

// DeleteExpiredSessions removes expired sessions and returns the row count.
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at < ?", now.UTC().Format(timeLayout))
	if err != nil {
		return 0, fmt.Errorf("store: delete expired sessions: %w", err)
	}
	count, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return count, nil
}

// GetSetting returns a setting value and whether it exists.
func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&value)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("store: get setting %s: %w", key, err)
	}
	return value, true, nil
}

// SetSetting upserts a setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
		key, value, nowUTC())
	if err != nil {
		return fmt.Errorf("store: set setting %s: %w", key, err)
	}
	return nil
}

// SaveHostSnapshot persists a host capability probe as JSON.
func (s *Store) SaveHostSnapshot(ctx context.Context, capabilitiesJSON string) (int64, error) {
	res, err := s.db.ExecContext(ctx, "INSERT INTO host_snapshots (capabilities_json, created_at) VALUES (?, ?)", capabilitiesJSON, nowUTC())
	if err != nil {
		return 0, fmt.Errorf("store: save host snapshot: %w", err)
	}
	return res.LastInsertId()
}

// InsertAudit records an audit event.
func (s *Store) InsertAudit(ctx context.Context, event *model.AuditEvent) error {
	return insertAuditTx(ctx, s.db, event)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertAuditTx(ctx context.Context, db execer, event *model.AuditEvent) error {
	ts := event.TS
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx,
		"INSERT INTO audit_events (ts, user_id, ip, action, target, result, detail) VALUES (?, ?, ?, ?, ?, ?, ?)",
		ts.UTC().Format(timeLayout), event.UserID, event.IP, event.Action, event.Target, event.Result, event.Detail)
	if err != nil {
		return fmt.Errorf("store: insert audit event: %w", err)
	}
	return nil
}
