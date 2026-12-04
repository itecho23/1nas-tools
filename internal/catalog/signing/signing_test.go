package signing

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func testIndex(t *testing.T, bundle []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(bundle)
	body, err := json.Marshal(Index{
		Schema:  Schema,
		Version: "2026.12.1",
		Bundle:  BundleRef{Path: "catalog-2026.12.1.tar.gz", Size: int64(len(bundle)), SHA256: hex.EncodeToString(sum[:])},
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestSignVerifyRoundTrip(t *testing.T) {
	key, err := GenerateKey("test-key")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParsePrivateKey(key.Encode())
	if err != nil || parsed.ID != "test-key" {
		t.Fatalf("ParsePrivateKey = %+v, %v", parsed, err)
	}
	public, err := ParsePublicKey(key.PublicText())
	if err != nil {
		t.Fatal(err)
	}
	ring := Keyring{"test-key": public}
	bundle := []byte("bundle bytes")
	index := testIndex(t, bundle)
	sig, err := Sign(index, parsed)
	if err != nil {
		t.Fatal(err)
	}
	got, keyID, err := Verify(index, sig, ring)
	if err != nil || keyID != "test-key" || got.Version != "2026.12.1" {
		t.Fatalf("Verify = %+v %q %v", got, keyID, err)
	}
	if err := CheckBundle(got, bundle); err != nil {
		t.Fatalf("CheckBundle: %v", err)
	}

	// One flipped byte in the index breaks the signature.
	tampered := bytes.Replace(index, []byte("2026.12.1"), []byte("2026.12.9"), 1)
	if _, _, err := Verify(tampered, sig, ring); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered index: %v", err)
	}
	// A bundle that does not match the signed sha256 is rejected.
	if err := CheckBundle(got, []byte("bundle bytez")); err == nil {
		t.Fatal("tampered bundle must be rejected")
	}
	// Unknown key ids and empty rings are rejected.
	other, _ := GenerateKey("other-key")
	otherSig, _ := Sign(index, other)
	if _, _, err := Verify(index, otherSig, ring); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key: %v", err)
	}
	if _, _, err := Verify(index, sig, Keyring{}); !errors.Is(err, ErrNoTrustedKeys) {
		t.Fatalf("empty ring: %v", err)
	}
	// A key with the right id but different bytes must fail too.
	impostor := Keyring{"test-key": other.Key.Public().(ed25519.PublicKey)}
	if _, _, err := Verify(index, sig, impostor); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("impostor key: %v", err)
	}
}

func TestLoadKeyring(t *testing.T) {
	key, _ := GenerateKey("k-1")
	fsys := fstest.MapFS{
		"keys/k-1.pub":    {Data: []byte(key.PublicText())},
		"keys/README.md":  {Data: []byte("ignored")},
		"keys/broken.txt": {Data: []byte("ignored")},
	}
	ring, err := LoadKeyring(fsys, "keys")
	if err != nil || len(ring) != 1 || ring["k-1"] == nil {
		t.Fatalf("ring = %v, %v", ring.IDs(), err)
	}
	bad := fstest.MapFS{"keys/x.pub": {Data: []byte("not base64!")}}
	if _, err := LoadKeyring(bad, "keys"); err == nil {
		t.Fatal("broken .pub must fail")
	}
	if _, err := TrustedKeys(); err != nil {
		t.Fatalf("embedded keys: %v", err)
	}
}

func TestBundleReproducibleAndExtract(t *testing.T) {
	src := t.TempDir()
	write := func(rel, body string) {
		path := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("apps/demo/app.yaml", "id: demo\n")
	write("apps/demo/icon.svg", "<svg/>")
	write("apps/demo/.DS_Store", "junk")
	first, err := WriteBundle(src, "2026.12.1")
	if err != nil {
		t.Fatal(err)
	}
	second, _ := WriteBundle(src, "2026.12.1")
	if !bytes.Equal(first, second) {
		t.Fatal("bundle must be reproducible")
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := ExtractBundle(first, dest); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dest, "index.yaml")); !strings.Contains(string(data), "2026.12.1") {
		t.Fatalf("index.yaml = %q", data)
	}
	if _, err := os.Stat(filepath.Join(dest, "apps", "demo", ".DS_Store")); err == nil {
		t.Fatal("hidden files must be skipped")
	}
	if err := ExtractBundle(first, dest); err == nil {
		t.Fatal("existing destination must be rejected")
	}
}

func evilBundle(t *testing.T, header tar.Header, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	header.Size = int64(len(body))
	if header.Typeflag != tar.TypeReg {
		header.Size = 0
	}
	if err := tw.WriteHeader(&header); err != nil {
		t.Fatal(err)
	}
	if header.Typeflag == tar.TypeReg {
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestExtractRejectsUnsafeEntries(t *testing.T) {
	cases := map[string]tar.Header{
		"parent":   {Name: "../escape", Typeflag: tar.TypeReg, Mode: 0o644},
		"nested":   {Name: "apps/../../escape", Typeflag: tar.TypeReg, Mode: 0o644},
		"absolute": {Name: "/etc/passwd", Typeflag: tar.TypeReg, Mode: 0o644},
		"symlink":  {Name: "apps/link", Typeflag: tar.TypeSymlink, Linkname: "/etc", Mode: 0o777},
		"hardlink": {Name: "apps/hard", Typeflag: tar.TypeLink, Linkname: "index.yaml"},
		"outside":  {Name: "other/file", Typeflag: tar.TypeReg, Mode: 0o644},
	}
	for name, header := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "out")
			if err := ExtractBundle(evilBundle(t, header, "x"), dest); err == nil {
				t.Fatal("unsafe entry accepted")
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("destination must be removed after a failure")
			}
			if _, err := os.Stat(filepath.Join(root, "escape")); err == nil {
				t.Fatal("file escaped the destination")
			}
		})
	}
}
