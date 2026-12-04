package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
)

// testKey derives a deterministic Ed25519 key so the exported OpenSSL sample
// and the property test never depend on random key material.
func testKey(id string, seedByte byte) signing.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = seedByte
	}
	return signing.PrivateKey{ID: id, Key: ed25519.NewKeyFromSeed(seed)}
}

func sumsText(name string, archive []byte) []byte {
	sum := sha256.Sum256(archive)
	return []byte(hex.EncodeToString(sum[:]) + "  " + name + "\n")
}

// Feature: docker-and-native-linux-install, Property 5: 发布完整性往返
func TestProperty5ReleaseIntegrityRoundTrip(t *testing.T) {
	signer := testKey("test-key", 0x11)
	outsider := testKey("other-key", 0x22)
	ring := signing.Keyring{"test-key": signer.Key.Public().(ed25519.PublicKey)}
	const name = "1nas-tools_0.4.0_linux_amd64.tar.gz"
	dir := t.TempDir()
	archivePath := filepath.Join(dir, name)

	property := func(archive []byte) bool {
		sumsBytes := sumsText(name, archive)
		sig, err := signing.Sign(sumsBytes, signer)
		if err != nil {
			t.Errorf("Sign: %v", err)
			return false
		}
		sums, err := ParseSums(sumsBytes)
		if err != nil {
			t.Errorf("ParseSums: %v", err)
			return false
		}
		if keyID, err := VerifySums(sumsBytes, sig, ring); err != nil || keyID != signer.ID {
			t.Errorf("VerifySums(%d bytes) = %q, %v", len(archive), keyID, err)
			return false
		}
		if err := os.WriteFile(archivePath, archive, 0o600); err != nil {
			t.Errorf("WriteFile: %v", err)
			return false
		}
		if err := VerifyFile(sums, name, archivePath); err != nil {
			t.Errorf("VerifyFile(%d bytes): %v", len(archive), err)
			return false
		}
		// Unknown entries are never accepted as verified.
		if err := VerifyFile(sums, "1nas-tools_0.4.0_linux_arm64.tar.gz", archivePath); err == nil {
			t.Error("VerifyFile accepted a file missing from SHA256SUMS")
			return false
		}
		// Flipping any byte of the archive breaks the digest.
		if len(archive) > 0 {
			tamperedArchive := append([]byte(nil), archive...)
			pos := (len(tamperedArchive) * 7) / 11
			tamperedArchive[pos] ^= 0xFF
			if err := os.WriteFile(archivePath, tamperedArchive, 0o600); err != nil {
				t.Errorf("WriteFile: %v", err)
				return false
			}
			if err := VerifyFile(sums, name, archivePath); err == nil {
				t.Errorf("VerifyFile accepted archive with byte %d flipped", pos)
				return false
			}
		}
		// Flipping a byte of SHA256SUMS breaks the signature.
		tamperedSums := append([]byte(nil), sumsBytes...)
		tamperedSums[0] ^= 0x01
		if _, err := VerifySums(tamperedSums, sig, ring); err == nil {
			t.Error("VerifySums accepted modified SHA256SUMS")
			return false
		}
		// A signature from a key outside the keyring is rejected.
		outsiderSig, err := signing.Sign(sumsBytes, outsider)
		if err != nil {
			t.Errorf("Sign outsider: %v", err)
			return false
		}
		if _, err := VerifySums(sumsBytes, outsiderSig, ring); !errors.Is(err, signing.ErrUnknownKey) {
			t.Errorf("VerifySums with outsider key = %v, want ErrUnknownKey", err)
			return false
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

// TestExportOpenSSLSample writes a fixed, valid Property 5 sample (SHA256SUMS,
// its JSON signature, the raw signature bytes and the PEM public key) to
// $SAMPLE_DIR so CI can reproduce the same conclusion with
// `openssl pkeyutl -verify -rawin`. It does nothing when SAMPLE_DIR is unset.
func TestExportOpenSSLSample(t *testing.T) {
	dir := os.Getenv("SAMPLE_DIR")
	if dir == "" {
		t.Skip("SAMPLE_DIR 未设置，跳过导出 OpenSSL 样本")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	key := testKey("sample-key", 0x33)
	const name = "1nas-tools_0.4.0_linux_amd64.tar.gz"
	archive := []byte("1nas-tools release archive sample\n\x00\x01\x02")
	sums := sumsText(name, archive)
	sig, err := signing.Sign(sums, key)
	if err != nil {
		t.Fatal(err)
	}
	rawSig := ed25519.Sign(key.Key, sums)
	modified := append([]byte(nil), sums...)
	modified[0] ^= 0x01

	files := map[string][]byte{
		"SHA256SUMS":          sums,
		"SHA256SUMS.sig":      sig,
		"SHA256SUMS.sig.bin":  rawSig,
		"SHA256SUMS.modified": modified,
		"pub.pem":             publicKeyPEM(key.Key.Public().(ed25519.PublicKey)),
		name:                  archive,
	}
	for fileName, body := range files {
		if err := os.WriteFile(filepath.Join(dir, fileName), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// The exported sample must satisfy the Go verifier as well.
	ring := signing.Keyring{key.ID: key.Key.Public().(ed25519.PublicKey)}
	parsed, err := ParseSums(sums)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySums(sums, sig, ring); err != nil {
		t.Fatalf("exported sample does not verify: %v", err)
	}
	if err := VerifyFile(parsed, name, filepath.Join(dir, name)); err != nil {
		t.Fatalf("exported sample file does not verify: %v", err)
	}
	if _, err := VerifySums(modified, sig, ring); err == nil {
		t.Fatal("modified sample must not verify")
	}
	t.Logf("OpenSSL 样本已写入 %s（keyId %s）", dir, key.ID)
}

// publicKeyPEM renders an Ed25519 public key as SubjectPublicKeyInfo. The DER
// prefix is fixed for Ed25519: SEQUENCE { SEQUENCE { OID 1.3.101.112 },
// BIT STRING (32 bytes) }.
func publicKeyPEM(pub ed25519.PublicKey) []byte {
	der := append([]byte{0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00}, pub...)
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func TestParseSums(t *testing.T) {
	good := strings.Repeat("a", 64) + "  one.tar.gz\n" + strings.Repeat("B", 64) + " *two.tar.gz\n\n"
	sums, err := ParseSums([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 || sums["one.tar.gz"] != strings.Repeat("a", 64) || sums["two.tar.gz"] != strings.Repeat("b", 64) {
		t.Fatalf("sums = %v", sums)
	}
	cases := map[string]string{
		"duplicate":  strings.Repeat("a", 64) + "  x\n" + strings.Repeat("b", 64) + "  x\n",
		"short hex":  strings.Repeat("a", 63) + "  x\n",
		"non-hex":    strings.Repeat("z", 64) + "  x\n",
		"one space":  strings.Repeat("a", 64) + " x\n",
		"empty name": strings.Repeat("a", 64) + "  \n",
		"empty file": "\n\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseSums([]byte(body)); err == nil {
				t.Fatalf("ParseSums accepted %q", body)
			}
		})
	}
}

func TestVerifyFileErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.tar.gz")
	if err := os.WriteFile(path, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("content"))
	sums := map[string]string{"a.tar.gz": hex.EncodeToString(sum[:])}
	if err := VerifyFile(sums, "a.tar.gz", path); err != nil {
		t.Fatal(err)
	}
	if err := VerifyFile(sums, "missing.tar.gz", path); err == nil || !strings.Contains(err.Error(), "不在 SHA256SUMS") {
		t.Fatalf("missing entry: %v", err)
	}
	if err := VerifyFile(map[string]string{"a.tar.gz": strings.Repeat("0", 64)}, "a.tar.gz", path); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	if err := VerifyFile(sums, "a.tar.gz", filepath.Join(dir, "nope")); err == nil {
		t.Fatal("missing file accepted")
	}
}

// TestSignatureJSONShape keeps the exported sample compatible with the sig
// format catalogctl writes (and the installer parses with sed/jq).
func TestSignatureJSONShape(t *testing.T) {
	key := testKey("shape-key", 0x44)
	sig, err := signing.Sign([]byte("data"), key)
	if err != nil {
		t.Fatal(err)
	}
	var parsed signing.Signature
	if err := json.Unmarshal(sig, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.KeyID != key.ID || parsed.Algorithm != "Ed25519" {
		t.Fatalf("signature = %+v", parsed)
	}
	raw, err := base64.StdEncoding.DecodeString(parsed.Value)
	if err != nil || len(raw) != ed25519.SignatureSize {
		t.Fatalf("signature value: %d bytes, %v", len(raw), err)
	}
}
