package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPersistPortEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "panel.env")
	t.Setenv("PANEL_ENV_FILE", path)
	if err := persistPortEnv(9443); err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("missing env file must not be created")
	}
	if err := os.WriteFile(path, []byte("# c\nPANEL_PORT=9080\nPANEL_BIND_ADDR=0.0.0.0\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := persistPortEnv(9443); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "# c\nPANEL_PORT=9443\nPANEL_BIND_ADDR=0.0.0.0\n" {
		t.Fatalf("env = %q", data)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v", info.Mode())
	}
}
