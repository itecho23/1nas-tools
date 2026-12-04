package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
)

const sampleArchiveName = "1nas-tools_0.4.0_linux_amd64.tar.gz"

type releaseSample struct {
	dir         string
	sumsPath    string
	sigPath     string
	archivePath string
	pubText     string
	ring        signing.Keyring
}

// writeReleaseSample writes an archive, SHA256SUMS and its detached signature
// into a temporary directory and returns their paths and the trusted keyring.
func writeReleaseSample(t *testing.T, archive []byte) releaseSample {
	t.Helper()
	dir := t.TempDir()
	key, err := signing.GenerateKey("test-key")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + sampleArchiveName + "\n")
	sig, err := signing.Sign(sums, key)
	if err != nil {
		t.Fatal(err)
	}
	sample := releaseSample{
		dir:         dir,
		sumsPath:    filepath.Join(dir, "SHA256SUMS"),
		sigPath:     filepath.Join(dir, "SHA256SUMS.sig"),
		archivePath: filepath.Join(dir, sampleArchiveName),
		pubText:     key.PublicText(),
		ring:        signing.Keyring{"test-key": key.Key.Public().(ed25519.PublicKey)},
	}
	for path, body := range map[string][]byte{sample.sumsPath: sums, sample.sigPath: sig, sample.archivePath: archive} {
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sample
}

func useKeyring(t *testing.T, ring signing.Keyring) {
	t.Helper()
	original := releaseTrustedKeys
	releaseTrustedKeys = func() (signing.Keyring, error) { return ring, nil }
	t.Cleanup(func() { releaseTrustedKeys = original })
}

func TestVerifyReleaseCommandSuccess(t *testing.T) {
	sample := writeReleaseSample(t, []byte("archive bytes"))
	useKeyring(t, sample.ring)

	code, stdout, stderr := runCLIForTest("verify-release",
		"--sums", sample.sumsPath, "--sig", sample.sigPath, "--file", sample.archivePath)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "签名有效") || !strings.Contains(stdout, sampleArchiveName) {
		t.Fatalf("stdout = %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
}

func TestVerifyReleaseCommandBadSignature(t *testing.T) {
	sample := writeReleaseSample(t, []byte("archive bytes"))
	outsider, err := signing.GenerateKey("other-key")
	if err != nil {
		t.Fatal(err)
	}
	useKeyring(t, sample.ring)
	// Re-sign with a key outside the keyring.
	sums, err := os.ReadFile(sample.sumsPath)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := signing.Sign(sums, outsider)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sample.sigPath, sig, 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLIForTest("verify-release",
		"--sums", sample.sumsPath, "--sig", sample.sigPath)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1; stdout = %q", code, stdout)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "签名校验失败") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestVerifyReleaseCommandDigestMismatch(t *testing.T) {
	sample := writeReleaseSample(t, []byte("archive bytes"))
	useKeyring(t, sample.ring)
	if err := os.WriteFile(sample.archivePath, []byte("tampered bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runCLIForTest("verify-release",
		"--sums", sample.sumsPath, "--sig", sample.sigPath, "--file", sample.archivePath)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr, "摘要不符") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestVerifyReleaseCommandFileNotListed(t *testing.T) {
	sample := writeReleaseSample(t, []byte("archive bytes"))
	useKeyring(t, sample.ring)
	unlisted := filepath.Join(sample.dir, "1nas-tools_0.4.0_linux_arm64.tar.gz")
	if err := os.WriteFile(unlisted, []byte("archive bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runCLIForTest("verify-release",
		"--sums", sample.sumsPath, "--sig", sample.sigPath, "--file", unlisted)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr, "不在 SHA256SUMS 中") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestVerifyReleaseCommandMissingFlags(t *testing.T) {
	code, stdout, stderr := runCLIForTest("verify-release", "--sums", "SHA256SUMS")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "--sig") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestVerifyReleaseCommandPubOverride(t *testing.T) {
	sample := writeReleaseSample(t, []byte("archive bytes"))
	// Deliberately keep an empty embedded keyring: --pub must provide the key.
	useKeyring(t, signing.Keyring{})
	pubPath := filepath.Join(sample.dir, "test-key.pub")
	if err := os.WriteFile(pubPath, []byte(sample.pubText), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runCLIForTest("verify-release",
		"--sums", sample.sumsPath, "--sig", sample.sigPath, "--pub", pubPath, "--file", sample.archivePath)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "test-key") {
		t.Fatalf("stdout = %q", stdout)
	}
}
