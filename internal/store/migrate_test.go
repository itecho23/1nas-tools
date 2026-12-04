package store

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

// randomApplied returns a random subset of the embedded migrations plus zero
// or more names this binary does not know, which models a panel.db written by
// a newer panel.
func randomApplied(rnd *rand.Rand, supported []string) []string {
	applied := make([]string, 0, len(supported)+2)
	for _, name := range supported {
		if rnd.Intn(3) != 0 {
			applied = append(applied, name)
		}
	}
	extra := rnd.Intn(3)
	for i := 0; i < extra; i++ {
		applied = append(applied, fmt.Sprintf("9999_%08x_future.sql", rnd.Uint32()))
	}
	return applied
}

// schemaTemplate captures a structurally valid empty panel.db. The property
// test copies it per iteration instead of replaying every migration, which
// keeps MaxCount=200 affordable under -race.
func schemaTemplate(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "template.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	supported, err := SupportedMigrations()
	if err != nil {
		t.Fatalf("SupportedMigrations: %v", err)
	}
	for _, name := range supported {
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatalf("read migration %s: %v", name, err)
		}
		for _, stmt := range splitStatements(string(body)) {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("apply schema %s: %v", name, err)
			}
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close template: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	return data
}

// writeMigrationDB copies the schema template and records applied.
func writeMigrationDB(t testing.TB, template []byte, applied []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "panel.db")
	if err := os.WriteFile(path, template, 0o600); err != nil {
		t.Fatalf("write database template: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	for _, name := range applied {
		if _, err := db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)", name, "2026-01-01T00:00:00Z"); err != nil {
			t.Fatalf("insert %s: %v", name, err)
		}
	}
	return path
}

// Feature: docker-and-native-linux-install, Property 18: 数据版本检查
//
// For every set of applied migration names S and embedded list L, Open refuses
// the database if and only if S contains a name outside L; the error carries
// the highest applied and highest supported versions.
func TestSchemaTooNewProperty(t *testing.T) {
	supported, err := SupportedMigrations()
	if err != nil {
		t.Fatalf("SupportedMigrations: %v", err)
	}
	if len(supported) == 0 {
		t.Fatal("no embedded migrations")
	}
	supportedHighest := HighestMigration(supported)
	template := schemaTemplate(t)

	property := func(applied []string) bool {
		path := writeMigrationDB(t, template, applied)
		st, err := Open(path)
		known := make(map[string]struct{}, len(supported))
		for _, name := range supported {
			known[name] = struct{}{}
		}
		hasUnknown := false
		for _, name := range applied {
			if _, ok := known[name]; !ok {
				hasUnknown = true
				break
			}
		}
		if !hasUnknown {
			if err != nil {
				t.Logf("Open(%v) = %v, want success", applied, err)
				return false
			}
			st.Close()
			return true
		}
		if err == nil {
			st.Close()
			t.Logf("Open(%v) succeeded, want ErrSchemaTooNew", applied)
			return false
		}
		if !errors.Is(err, ErrSchemaTooNew) {
			t.Logf("Open(%v) error = %v, want ErrSchemaTooNew", applied, err)
			return false
		}
		var tooNew *SchemaTooNewError
		if !errors.As(err, &tooNew) {
			t.Logf("error %v does not carry SchemaTooNewError", err)
			return false
		}
		wantApplied := HighestMigration(applied)
		if tooNew.Applied != wantApplied || tooNew.Supported != supportedHighest {
			t.Logf("versions = %q/%q, want %q/%q", tooNew.Applied, tooNew.Supported, wantApplied, supportedHighest)
			return false
		}
		if !strings.Contains(err.Error(), wantApplied) || !strings.Contains(err.Error(), supportedHighest) {
			t.Logf("message %q lacks versions", err)
			return false
		}
		return true
	}

	config := &quick.Config{
		MaxCount: 200,
		Values: func(values []reflect.Value, rnd *rand.Rand) {
			values[0] = reflect.ValueOf(randomApplied(rnd, supported))
		},
	}
	if err := quick.Check(property, config); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaTooNewMessage(t *testing.T) {
	path := writeMigrationDB(t, schemaTemplate(t), append(mustSupported(t), "9999_future.sql"))
	st, err := Open(path)
	if err == nil {
		st.Close()
		t.Fatal("Open succeeded with a future migration")
	}
	var tooNew *SchemaTooNewError
	if !errors.As(err, &tooNew) {
		t.Fatalf("error = %v, want SchemaTooNewError", err)
	}
	if tooNew.Applied != "9999_future.sql" {
		t.Fatalf("applied = %q", tooNew.Applied)
	}
	if !strings.Contains(err.Error(), "9999_future.sql") || !strings.Contains(err.Error(), tooNew.Supported) {
		t.Fatalf("message = %q", err)
	}
}

func TestOpenReadOnlyReportsSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.db")
	st, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer ro.Close()
	applied, err := ro.AppliedMigrations(t.Context())
	if err != nil {
		t.Fatalf("AppliedMigrations: %v", err)
	}
	ok, appliedHighest, supportedHighest := SchemaSupported(applied, mustSupported(t))
	if !ok {
		t.Fatalf("schema not supported: %v", applied)
	}
	if appliedHighest == "" || appliedHighest != supportedHighest {
		t.Fatalf("highest applied = %q, supported = %q", appliedHighest, supportedHighest)
	}
}

func TestOpenReadOnlyMissingDatabase(t *testing.T) {
	if _, err := OpenReadOnly(filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("OpenReadOnly succeeded on a missing database")
	}
}

func mustSupported(t testing.TB) []string {
	t.Helper()
	names, err := SupportedMigrations()
	if err != nil {
		t.Fatalf("SupportedMigrations: %v", err)
	}
	return names
}
