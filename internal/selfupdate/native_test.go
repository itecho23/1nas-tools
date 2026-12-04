package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/quick"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/updates"
)

// Feature: docker-and-native-linux-install, Property 9: 直接安装更新的结果只有新旧两种

const (
	propertyTargetVersion = "0.2.0"
	propertyOldVersion    = "0.1.0"
)

// propertyFaultPoints are the injection points from the design's failure table.
var propertyFaultPoints = []string{
	"none",
	faultDownloadSums,
	faultDownloadSignature,
	faultDownloadArchive,
	faultVerifySignature,
	faultVerifyDigest,
	faultVerifyManifest,
	faultExtract,
	faultVersion,
	faultStop,
	faultSnapshot,
	faultReplace,
	faultStart,
	faultHealth,
	faultRollbackHealth,
}

type nativeTestCall struct {
	name string
	args []string
}

type nativeTestRunner struct {
	mu    sync.Mutex
	calls []nativeTestCall
}

func (r *nativeTestRunner) Run(_ context.Context, name string, args ...string) ([]byte, []byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, nativeTestCall{name: name, args: append([]string{}, args...)})
	r.mu.Unlock()

	switch name {
	case "systemctl":
		if len(args) < 2 {
			return nil, nil, fmt.Errorf("systemctl 参数不足")
		}
		return nil, nil, nil
	case "journalctl":
		return []byte("panel log line 1\npanel log line 2\n"), nil, nil
	}
	if len(args) == 1 && args[0] == "--version" {
		return []byte(propertyTargetVersion + "\n"), nil, nil
	}
	return nil, nil, fmt.Errorf("unexpected command %s %v", name, args)
}

func (r *nativeTestRunner) snapshot() []nativeTestCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]nativeTestCall{}, r.calls...)
}

// TestNativeUpdateResultIsOldOrNew is Property 9: for any failure injection
// point, the installed binary ends up either fully old or fully new, never
// partially written, and the helper never touches application containers.
func TestNativeUpdateResultIsOldOrNew(t *testing.T) {
	config := &quick.Config{MaxCount: 200}
	err := quick.Check(func(seed uint64) bool {
		return runNativePropertyCase(t, seed)
	}, config)
	if err != nil {
		t.Fatalf("Property 9 failed: %v", err)
	}
}

func runNativePropertyCase(t *testing.T, seed uint64) bool {
	t.Helper()
	random := rand.New(rand.NewSource(int64(seed)))
	point := propertyFaultPoints[random.Intn(len(propertyFaultPoints))]

	installDir := t.TempDir()
	dataDir := t.TempDir()
	binDir := filepath.Join(installDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}

	oldBinary := []byte("OLD-BINARY-v0.1.0")
	newBinary := []byte("NEW-BINARY-v0.2.0")
	binaryPath := filepath.Join(binDir, NativeBinaryName)
	if err := os.WriteFile(binaryPath, oldBinary, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}
	oldDatabase := []byte("SQLITE-PANEL-DB-OLD")
	if err := os.WriteFile(filepath.Join(dataDir, "panel.db"), oldDatabase, 0o600); err != nil {
		t.Fatalf("write panel.db: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "secret.key"), []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret.key: %v", err)
	}

	archiveName := "1nas-tools_" + propertyTargetVersion + "_linux_amd64.tar.gz"
	archive := buildNativeArchive(t, archiveName, newBinary)
	sumsBytes := []byte(digestBytes(archive) + "  " + archiveName + "\n")
	sigBytes, ring := signNativeSums(t, sumsBytes)

	store := NewAt(filepath.Join(dataDir, "updates"))
	if err := store.Ensure(); err != nil {
		t.Fatalf("ensure store: %v", err)
	}
	state := UpdateState{
		ID:    "property-9",
		Mode:  "native",
		From:  propertyOldVersion,
		To:    propertyTargetVersion,
		Phase: PhaseStarting,
		Asset: &updates.Asset{
			Name:   archiveName,
			URL:    "https://example.invalid/" + archiveName,
			SHA256: digestBytes(archive),
		},
		Checksums: &updates.Checksums{
			URL:          "https://example.invalid/SHA256SUMS",
			SignatureURL: "https://example.invalid/SHA256SUMS.sig",
		},
	}
	if err := store.WriteCurrent(state); err != nil {
		t.Fatalf("write current: %v", err)
	}

	files := map[string][]byte{
		state.Asset.URL:              archive,
		state.Checksums.URL:          sumsBytes,
		state.Checksums.SignatureURL: sigBytes,
	}
	download := func(_ context.Context, rawURL string, dest io.Writer, limit int64) (int64, error) {
		data, ok := files[rawURL]
		if !ok {
			return 0, fmt.Errorf("unknown url %s", rawURL)
		}
		if int64(len(data)) > limit {
			return 0, fmt.Errorf("too large")
		}
		written, err := dest.Write(data)
		return int64(written), err
	}

	health := func(context.Context) (NativeHealthStatus, error) {
		current, err := os.ReadFile(binaryPath)
		if err != nil {
			return NativeHealthStatus{}, err
		}
		if bytes.Equal(current, newBinary) {
			return NativeHealthStatus{Status: "ok", Version: propertyTargetVersion}, nil
		}
		return NativeHealthStatus{Status: "ok", Version: propertyOldVersion}, nil
	}

	runner := &nativeTestRunner{}
	opts := NativeOptions{
		StatePath:         store.CurrentPath(),
		Target:            propertyTargetVersion,
		Service:           NativeServiceName,
		InstallDir:        installDir,
		Runner:            runner,
		Download:          download,
		Health:            health,
		Keys:              ring,
		HeartbeatInterval: time.Hour,
		PollInterval:      time.Millisecond,
		HealthTimeout:     20 * time.Millisecond,
		LogLines:          50,
		Fault: func(got string) error {
			if point != "none" && got == point {
				return fmt.Errorf("injected failure at %s", got)
			}
			return nil
		},
	}

	result := RunNative(context.Background(), opts)

	current, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Errorf("seed %d point %s: read binary: %v", seed, point, err)
		return false
	}
	if !bytes.Equal(current, oldBinary) && !bytes.Equal(current, newBinary) {
		t.Errorf("seed %d point %s: binary is neither old nor new: %q", seed, point, current)
		return false
	}

	prev, prevErr := os.ReadFile(binaryPath + ".prev")
	if result.Phase == PhaseSucceeded {
		if !bytes.Equal(current, newBinary) {
			t.Errorf("seed %d point %s: succeeded but binary is not new", seed, point)
			return false
		}
		if prevErr != nil || !bytes.Equal(prev, oldBinary) {
			t.Errorf("seed %d point %s: succeeded but .prev is not the old binary (err=%v)", seed, point, prevErr)
			return false
		}
	} else if !bytes.Equal(current, oldBinary) {
		t.Errorf("seed %d point %s: phase %s but binary is not old", seed, point, result.Phase)
		return false
	}

	database, err := os.ReadFile(filepath.Join(dataDir, "panel.db"))
	if err != nil || !bytes.Equal(database, oldDatabase) {
		t.Errorf("seed %d point %s: panel.db changed (err=%v)", seed, point, err)
		return false
	}
	secret, err := os.ReadFile(filepath.Join(dataDir, "secret.key"))
	if err != nil || string(secret) != "secret" {
		t.Errorf("seed %d point %s: secret.key changed (err=%v)", seed, point, err)
		return false
	}

	for _, call := range runner.snapshot() {
		if violation := nativeCommandViolation(call); violation != "" {
			t.Errorf("seed %d point %s: %s", seed, point, violation)
			return false
		}
	}
	return true
}

// nativeCommandViolation reports commands that target anything other than the
// panel service, its journal or the extracted binary's --version.
func nativeCommandViolation(call nativeTestCall) string {
	if call.name == "docker" || call.name == "docker-compose" {
		return "runner received a docker command"
	}
	switch call.name {
	case "systemctl":
		if len(call.args) != 2 || call.args[1] != NativeServiceName {
			return fmt.Sprintf("systemctl target changed: %v", call.args)
		}
		switch call.args[0] {
		case "stop", "start", "restart":
		default:
			return fmt.Sprintf("unexpected systemctl verb %q", call.args[0])
		}
	case "journalctl":
		if len(call.args) != 5 || call.args[0] != "-u" || call.args[1] != NativeServiceName {
			return fmt.Sprintf("journalctl target changed: %v", call.args)
		}
	default:
		if len(call.args) != 1 || call.args[0] != "--version" {
			return fmt.Sprintf("unexpected command %s %v", call.name, call.args)
		}
		if filepath.Base(call.name) != "1nas-tools.new" {
			return fmt.Sprintf("version check ran unexpected binary %q", call.name)
		}
	}
	for _, arg := range call.args {
		lower := strings.ToLower(arg)
		if strings.Contains(lower, "docker") || strings.Contains(lower, "compose") {
			return fmt.Sprintf("command touches application containers: %s %v", call.name, call.args)
		}
	}
	return ""
}

// buildNativeArchive returns a release-style tar.gz containing the binary.
func buildNativeArchive(t *testing.T, archiveName string, binary []byte) []byte {
	t.Helper()
	top := strings.TrimSuffix(archiveName, ".tar.gz")
	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)

	writeEntry := func(name string, mode int64, data []byte) {
		header := &tar.Header{Name: name, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := tarWriter.WriteHeader(header); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tarWriter.Write(data); err != nil {
			t.Fatalf("tar data %s: %v", name, err)
		}
	}
	if err := tarWriter.WriteHeader(&tar.Header{Name: top + "/", Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
		t.Fatalf("tar dir: %v", err)
	}
	writeEntry(top+"/README.md", 0o644, []byte("# release\n"))
	writeEntry(top+"/1nas-tools.service", 0o644, []byte("[Unit]\n"))
	writeEntry(top+"/1nas-tools", 0o755, binary)

	if err := tarWriter.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buffer.Bytes()
}

// signNativeSums signs sums with a throwaway Ed25519 key.
func signNativeSums(t *testing.T, sums []byte) ([]byte, signing.Keyring) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signature := signing.Signature{
		KeyID:     "property-9",
		Algorithm: signing.Algorithm,
		Value:     base64.StdEncoding.EncodeToString(ed25519.Sign(private, sums)),
	}
	encoded, err := json.Marshal(signature)
	if err != nil {
		t.Fatalf("marshal signature: %v", err)
	}
	return encoded, signing.Keyring{"property-9": public}
}
