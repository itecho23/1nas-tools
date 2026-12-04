package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
)

// TestSignVerifyFile covers the --file form used for release/SHA256SUMS:
// sign writes <file>.sig and verify checks only the detached signature.
func TestSignVerifyFile(t *testing.T) {
	dir := t.TempDir()
	key, err := signing.GenerateKey("test-key")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "key.txt")
	pubPath := filepath.Join(dir, "test-key.pub")
	if err := os.WriteFile(keyPath, []byte(key.Encode()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pubPath, []byte(key.PublicText()), 0o644); err != nil {
		t.Fatal(err)
	}
	sumsPath := filepath.Join(dir, "SHA256SUMS")
	sums := []byte(strings.Repeat("a", 64) + "  1nas-tools_0.4.0_linux_amd64.tar.gz\n")
	if err := os.WriteFile(sumsPath, sums, 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := run([]string{"sign", "--file", sumsPath, "--key-file", keyPath}, &stdout, &stderr); err != nil {
		t.Fatalf("sign --file: %v", err)
	}
	if _, err := os.Stat(sumsPath + ".sig"); err != nil {
		t.Fatalf("signature not written: %v", err)
	}

	stdout.Reset()
	if err := run([]string{"verify", "--file", sumsPath, "--pub", pubPath}, &stdout, &stderr); err != nil {
		t.Fatalf("verify --file: %v", err)
	}
	if !strings.Contains(stdout.String(), "签名有效") || !strings.Contains(stdout.String(), "test-key") {
		t.Fatalf("stdout = %q", stdout.String())
	}

	// Any change to the file invalidates the detached signature.
	if err := os.WriteFile(sumsPath, append([]byte("b"), sums[1:]...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "--file", sumsPath, "--pub", pubPath}, &stdout, &stderr); err == nil {
		t.Fatal("modified file accepted")
	}

	// A key outside the trusted ring is rejected.
	other, err := signing.GenerateKey("other-key")
	if err != nil {
		t.Fatal(err)
	}
	otherPub := filepath.Join(dir, "other-key.pub")
	if err := os.WriteFile(otherPub, []byte(other.PublicText()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sumsPath, sums, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"verify", "--file", sumsPath, "--pub", otherPub}, &stdout, &stderr); err == nil {
		t.Fatal("signature from an untrusted key accepted")
	}
}

// TestSignFileIsIndexAlias keeps the existing --index behavior working.
func TestSignFileIsIndexAlias(t *testing.T) {
	dir := t.TempDir()
	key, err := signing.GenerateKey("alias-key")
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "key.txt")
	if err := os.WriteFile(keyPath, []byte(key.Encode()), 0o600); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(dir, "index.json")
	if err := os.WriteFile(indexPath, []byte(`{"schema":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"sign", "--index", indexPath, "--key-file", keyPath}, &stdout, &stderr); err != nil {
		t.Fatalf("sign --index: %v", err)
	}
	if _, err := os.Stat(indexPath + ".sig"); err != nil {
		t.Fatalf("signature not written: %v", err)
	}
}
