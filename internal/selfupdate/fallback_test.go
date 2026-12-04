package selfupdate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/updates"
)

func TestBuildDownloadCandidatesOrdering(t *testing.T) {
	origin := "https://github.com/itecho23/1nas-tools/releases/download/v0.1.6/1nas-tools_0.1.6_linux_amd64.tar.gz"

	candidates := BuildDownloadCandidates(
		origin,
		[]string{"https://custom-proxy.example.com"},
		[]string{"https://mirror.example.com/1nas"},
		[]string{"https://ghfast.top/", "https://gh-proxy.com/"},
	)

	wantURLs := []string{
		"https://custom-proxy.example.com/" + origin,
		origin,
		"https://ghfast.top/" + origin,
		"https://gh-proxy.com/" + origin,
		"https://mirror.example.com/1nas/releases/download/v0.1.6/1nas-tools_0.1.6_linux_amd64.tar.gz",
	}
	gotURLs := make([]string, 0, len(candidates))
	for _, c := range candidates {
		gotURLs = append(gotURLs, c.URL)
	}
	if !reflect.DeepEqual(gotURLs, wantURLs) {
		t.Fatalf("candidates =\n%v\nwant\n%v", gotURLs, wantURLs)
	}

	// Non-GitHub origin must not append built-in GitHub proxy mirrors.
	nonGitHub := BuildDownloadCandidates(
		"https://example.invalid/releases/v0.1.6/1nas-tools_0.1.6_linux_amd64.tar.gz",
		nil,
		nil,
		DefaultReleaseMirrors,
	)
	if len(nonGitHub) != 1 || nonGitHub[0].URL != "https://example.invalid/releases/v0.1.6/1nas-tools_0.1.6_linux_amd64.tar.gz" {
		t.Fatalf("non-github candidates = %+v", nonGitHub)
	}
}

func TestReleaseMirrorsFromEnv(t *testing.T) {
	t.Setenv(EnvReleaseMirrors, "off")
	if got := ReleaseMirrorsFromEnv(); len(got) != 0 {
		t.Fatalf("off env = %v, want empty", got)
	}

	t.Setenv(EnvReleaseMirrors, "https://a.example.com, http://insecure.example.com, https://b.example.com/proxy/")
	want := []string{"https://a.example.com/", "https://b.example.com/proxy/"}
	if got := ReleaseMirrorsFromEnv(); !reflect.DeepEqual(got, want) {
		t.Fatalf("custom env = %v, want %v", got, want)
	}
}

func TestDownloadToFileResilientRejectsHTMLAndResumesRange(t *testing.T) {
	payload := bytes.Repeat([]byte("1NAS-TOOLS-ARCHIVE-PAYLOAD-"), 4096) // ~110 KiB
	split := len(payload) / 2

	htmlSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<html><body>502 Bad Gateway</body></html>"))
	}))
	defer htmlSrv.Close()

	var attempts atomic.Int32
	resumeSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			// Send half the payload then abruptly close the connection via hijack.
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", "110592")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:split])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
				}
			}
			return
		}
		if gotRange := r.Header.Get("Range"); gotRange == "" {
			t.Errorf("expected Range header on resume attempt, got empty")
			http.Error(w, "missing range", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Range", "bytes 55296-110591/110592")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[split:])
	}))
	defer resumeSrv.Close()

	tmp := t.TempDir()
	// 1. HTML response must be rejected cleanly.
	_, err := downloadToFileResilient(context.Background(), htmlSrv.URL+"/pkg.tar.gz", filepath.Join(tmp, "html.tar.gz"), 10<<20, downloadConfig{
		client:       htmlSrv.Client(),
		idleTimeout:  5 * time.Second,
		expectBinary: true,
	})
	if err == nil || !strings.Contains(err.Error(), "HTML") {
		t.Fatalf("html error = %v, want HTML rejection", err)
	}

	// 2. Mid-stream drop must resume via HTTP 206 and assemble exact payload.
	dest := filepath.Join(tmp, "resumed.tar.gz")
	written, err := downloadToFileResilient(context.Background(), resumeSrv.URL+"/pkg.tar.gz", dest, 10<<20, downloadConfig{
		client:       resumeSrv.Client(),
		idleTimeout:  5 * time.Second,
		allowResume:  true,
		expectBinary: true,
	})
	if err != nil {
		t.Fatalf("resumed download failed: %v", err)
	}
	if written != int64(len(payload)) {
		t.Fatalf("written = %d, want %d", written, len(payload))
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("resumed content mismatch: len=%d err=%v", len(got), err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2", attempts.Load())
	}
}

func TestDownloadToFileResilientSlowSpeedCutover(t *testing.T) {
	payload := bytes.Repeat([]byte("S"), 64*1024)
	slowSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		flusher, _ := w.(http.Flusher)
		chunk := 1024
		for off := 0; off < len(payload); off += chunk {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			end := off + chunk
			if end > len(payload) {
				end = len(payload)
			}
			_, _ = w.Write(payload[off:end])
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(40 * time.Millisecond) // ~25 KiB/s
		}
	}))
	defer slowSrv.Close()

	dest := filepath.Join(t.TempDir(), "slow.tar.gz")
	_, err := downloadToFileResilient(context.Background(), slowSrv.URL+"/pkg.tar.gz", dest, 10<<20, downloadConfig{
		client:            slowSrv.Client(),
		idleTimeout:       5 * time.Second,
		slowCheckAfter:    120 * time.Millisecond,
		minFallbackSpeed:  200 * 1024, // 200 KiB/s threshold
		hasMoreCandidates: true,
		expectBinary:      true,
	})
	if err == nil || !strings.Contains(err.Error(), "过慢") {
		t.Fatalf("slow cutover error = %v, want slow-speed error", err)
	}
}

func TestRunNativeFallsBackAcrossMirrorsOnCorruptAndHTMLErrors(t *testing.T) {
	installDir := t.TempDir()
	dataDir := t.TempDir()
	binDir := filepath.Join(installDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	binaryPath := filepath.Join(binDir, NativeBinaryName)
	oldBinary := []byte("OLD-BINARY-0.1.0")
	newBinary := []byte("NEW-BINARY-0.2.0")
	if err := os.WriteFile(binaryPath, oldBinary, 0o755); err != nil {
		t.Fatalf("write old binary: %v", err)
	}

	archiveName := "1nas-tools_" + propertyTargetVersion + "_linux_amd64.tar.gz"
	archive := buildNativeArchive(t, archiveName, newBinary)
	sumsBytes := []byte(digestBytes(archive) + "  " + archiveName + "\n")
	sigBytes, ring := signNativeSums(t, sumsBytes)

	// Bad mirror 1: serves HTML error page for everything.
	badHTML := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>proxy blocked</html>"))
	}))
	defer badHTML.Close()

	// Bad mirror 2: serves valid sums/sig, but corrupt archive bytes.
	badCorrupt := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "SHA256SUMS"):
			_, _ = w.Write(sumsBytes)
		case strings.HasSuffix(r.URL.Path, "SHA256SUMS.sig"):
			_, _ = w.Write(sigBytes)
		case strings.HasSuffix(r.URL.Path, archiveName):
			_, _ = w.Write([]byte("corrupt-archive-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer badCorrupt.Close()

	// Good mirror 3: serves valid signed artifacts.
	goodMirror := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "SHA256SUMS"):
			_, _ = w.Write(sumsBytes)
		case strings.HasSuffix(r.URL.Path, "SHA256SUMS.sig"):
			_, _ = w.Write(sigBytes)
		case strings.HasSuffix(r.URL.Path, archiveName):
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer goodMirror.Close()

	// Shared client trusting all three test TLS servers.
	client := &http.Client{
		Transport: multiTLSTransport(badHTML, badCorrupt, goodMirror),
	}

	store := NewAt(filepath.Join(dataDir, "updates"))
	if err := store.Ensure(); err != nil {
		t.Fatalf("ensure store: %v", err)
	}
	originBase := "https://github.com/itecho23/1nas-tools/releases/download/v" + propertyTargetVersion
	state := UpdateState{
		ID:              "mirror-fallback-1",
		Mode:            "native",
		Trigger:         TriggerManual,
		From:            propertyOldVersion,
		To:              propertyTargetVersion,
		Phase:           PhaseStarting,
		DownloadMirrors: []string{badHTML.URL + "/", badCorrupt.URL + "/", goodMirror.URL + "/"},
		Asset: &updates.Asset{
			Name:   archiveName,
			URL:    originBase + "/" + archiveName,
			SHA256: digestBytes(archive),
			Size:   int64(len(archive)),
		},
		Checksums: &updates.Checksums{
			URL:          originBase + "/SHA256SUMS",
			SignatureURL: originBase + "/SHA256SUMS.sig",
		},
	}
	if err := store.WriteCurrent(state); err != nil {
		t.Fatalf("write current: %v", err)
	}

	runner := &nativeTestRunner{}
	opts := NativeOptions{
		Target:         propertyTargetVersion,
		StatePath:      store.CurrentPath(),
		InstallDir:     installDir,
		Keys:           ring,
		HTTPClient:     client,
		ReleaseMirrors: []string{}, // disable real internet mirrors in unit test
		Runner:         runner,
		Health: func(context.Context) (NativeHealthStatus, error) {
			return NativeHealthStatus{Status: "ok", Version: propertyTargetVersion}, nil
		},
		HealthTimeout: 5 * time.Second,
		PollInterval:  time.Millisecond,
	}

	res := RunNative(context.Background(), opts)
	if res.Err != nil || res.Phase != PhaseSucceeded {
		t.Fatalf("RunNative fallback failed: res=%+v", res)
	}
	gotBinary, err := os.ReadFile(binaryPath)
	if err != nil || !bytes.Equal(gotBinary, newBinary) {
		t.Fatalf("installed binary mismatch: got %q err %v", gotBinary, err)
	}
	finalState, err := store.Current()
	if err != nil || finalState == nil || finalState.Phase != PhaseSucceeded {
		t.Fatalf("final state = %+v, err=%v", finalState, err)
	}
	if !strings.Contains(finalState.Log, "HTML") || !strings.Contains(finalState.Log, "SHA-256") || !strings.Contains(finalState.Log, "✓ "+archiveName) {
		t.Fatalf("expected mirror attempt log in state.Log, got %q", finalState.Log)
	}
}

func TestRunNativeLocalPackageVerifiedModes(t *testing.T) {
	for _, tc := range []struct {
		name        string
		useManifest bool
		tamper      bool
		outsideDir  bool
		wantErr     bool
	}{
		{name: "signed_manifest", useManifest: true},
		{name: "offline_sums", useManifest: false},
		{name: "tampered_archive", useManifest: true, tamper: true, wantErr: true},
		{name: "outside_uploads_dir", useManifest: false, outsideDir: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installDir := t.TempDir()
			dataDir := t.TempDir()
			binDir := filepath.Join(installDir, "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatalf("mkdir bin: %v", err)
			}
			binaryPath := filepath.Join(binDir, NativeBinaryName)
			oldBinary := []byte("OLD-BINARY-0.1.0")
			newBinary := []byte("NEW-BINARY-0.2.0")
			if err := os.WriteFile(binaryPath, oldBinary, 0o755); err != nil {
				t.Fatalf("write old binary: %v", err)
			}

			archiveName := "1nas-tools_" + propertyTargetVersion + "_linux_amd64.tar.gz"
			archive := buildNativeArchive(t, archiveName, newBinary)
			archiveSum := digestBytes(archive)

			key, err := signing.GenerateKey("local-test")
			if err != nil {
				t.Fatalf("generate key: %v", err)
			}
			ring := signing.Keyring{"local-test": key.Key.Public().(ed25519.PublicKey)}

			store := NewAt(filepath.Join(dataDir, "updates"))
			if err := store.Ensure(); err != nil {
				t.Fatalf("ensure store: %v", err)
			}
			uploadDir := filepath.Join(store.UploadsDir(), "u-"+tc.name)
			if err := os.MkdirAll(uploadDir, 0o750); err != nil {
				t.Fatalf("mkdir uploadDir: %v", err)
			}

			archivePath := filepath.Join(uploadDir, archiveName)
			if tc.outsideDir {
				archivePath = filepath.Join(t.TempDir(), archiveName)
			}
			diskArchive := archive
			if tc.tamper {
				diskArchive = append([]byte(nil), archive...)
				diskArchive[len(diskArchive)-1] ^= 0xff
			}
			if err := os.WriteFile(archivePath, diskArchive, 0o600); err != nil {
				t.Fatalf("write archive: %v", err)
			}

			local := &LocalPackageSpec{ArchivePath: archivePath}
			if tc.useManifest {
				relBytes, _ := json.Marshal(updates.Release{
					Version: propertyTargetVersion,
					Assets: map[string]updates.Asset{
						"linux_amd64": {
							Name:   archiveName,
							URL:    "https://github.com/itecho23/1nas-tools/releases/download/v" + propertyTargetVersion + "/" + archiveName,
							SHA256: archiveSum,
							Size:   int64(len(archive)),
						},
					},
				})
				relSig, _ := signing.Sign(relBytes, key)
				local.ManifestPath = filepath.Join(uploadDir, "latest.json")
				local.ManifestSigPath = filepath.Join(uploadDir, "latest.json.sig")
				if err := os.WriteFile(local.ManifestPath, relBytes, 0o600); err != nil {
					t.Fatalf("write manifest: %v", err)
				}
				if err := os.WriteFile(local.ManifestSigPath, relSig, 0o600); err != nil {
					t.Fatalf("write manifest sig: %v", err)
				}
			} else {
				sumsBytes := []byte(archiveSum + "  " + archiveName + "\n")
				sumsSig, _ := signing.Sign(sumsBytes, key)
				local.SumsPath = filepath.Join(uploadDir, "SHA256SUMS")
				local.SignaturePath = filepath.Join(uploadDir, "SHA256SUMS.sig")
				if err := os.WriteFile(local.SumsPath, sumsBytes, 0o600); err != nil {
					t.Fatalf("write sums: %v", err)
				}
				if err := os.WriteFile(local.SignaturePath, sumsSig, 0o600); err != nil {
					t.Fatalf("write sums sig: %v", err)
				}
			}

			state := UpdateState{
				ID:           "u-" + tc.name,
				Mode:         "native",
				Trigger:      TriggerManual,
				From:         propertyOldVersion,
				To:           propertyTargetVersion,
				Phase:        PhaseStarting,
				Method:       "离线上传",
				LocalPackage: local,
				Asset: &updates.Asset{
					Name:   archiveName,
					SHA256: archiveSum,
					Size:   int64(len(archive)),
				},
			}
			if err := store.WriteCurrent(state); err != nil {
				t.Fatalf("write current: %v", err)
			}

			res := RunNative(context.Background(), NativeOptions{
				Target:     propertyTargetVersion,
				StatePath:  store.CurrentPath(),
				InstallDir: installDir,
				Arch:       "amd64",
				Keys:       ring,
				Runner:     &nativeTestRunner{},
				Health: func(context.Context) (NativeHealthStatus, error) {
					return NativeHealthStatus{Status: "ok", Version: propertyTargetVersion}, nil
				},
				HealthTimeout: 5 * time.Second,
				PollInterval:  time.Millisecond,
			})
			if tc.wantErr {
				if res.Err == nil || res.Phase == PhaseSucceeded {
					t.Fatalf("expected error for %s, got res=%+v", tc.name, res)
				}
				gotBinary, _ := os.ReadFile(binaryPath)
				if !bytes.Equal(gotBinary, oldBinary) {
					t.Fatalf("binary modified on failed local update: %q", gotBinary)
				}
				return
			}
			if res.Err != nil || res.Phase != PhaseSucceeded {
				t.Fatalf("RunNative local (%s) failed: res=%+v", tc.name, res)
			}
			gotBinary, _ := os.ReadFile(binaryPath)
			if !bytes.Equal(gotBinary, newBinary) {
				t.Fatalf("binary = %q, want %q", gotBinary, newBinary)
			}
			if _, statErr := os.Stat(uploadDir); !os.IsNotExist(statErr) {
				t.Fatalf("upload dir %s should be cleaned up, stat err=%v", uploadDir, statErr)
			}
		})
	}
}

func TestLaunchNativeForwardsExtraEnv(t *testing.T) {
	installDir := t.TempDir()
	dataDir := t.TempDir()
	executable := filepath.Join(t.TempDir(), "1nas-tools")
	if err := os.WriteFile(executable, []byte("panel-binary"), 0o755); err != nil {
		t.Fatalf("write executable: %v", err)
	}

	runner := &fakeLaunchRunner{}
	opts := NativeLaunchOptions{
		InstallDir: installDir,
		DataDir:    dataDir,
		Target:     "0.2.0",
		HealthURL:  "http://127.0.0.1:9080/healthz",
		Executable: executable,
		ExtraEnv: []string{
			"HTTPS_PROXY=http://127.0.0.1:7890",
			"PANEL_RELEASE_MIRRORS=https://ghfast.top/",
			"NO_EQUALS_IGNORED",
		},
		Runner: runner,
	}
	if err := LaunchNative(context.Background(), opts); err != nil {
		t.Fatalf("LaunchNative: %v", err)
	}
	args := runner.calls[0].args
	wantPrefix := []string{
		"--unit=1nas-tools-update",
		"--collect",
		"--quiet",
		"--property=After=1nas-tools.service",
		"--setenv=PANEL_DATA_DIR=" + dataDir,
		"--setenv=HTTPS_PROXY=http://127.0.0.1:7890",
		"--setenv=PANEL_RELEASE_MIRRORS=https://ghfast.top/",
	}
	if len(args) < len(wantPrefix) || !reflect.DeepEqual(args[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("args prefix =\n%v\nwant\n%v", args, wantPrefix)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// multiTLSTransport routes requests to the matching httptest.Server transport so
// a single http.Client can hit multiple self-signed test TLS servers.
func multiTLSTransport(servers ...*httptest.Server) http.RoundTripper {
	byHost := make(map[string]http.RoundTripper, len(servers))
	for _, s := range servers {
		host := strings.TrimPrefix(s.URL, "https://")
		byHost[host] = s.Client().Transport
	}
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if rt, ok := byHost[r.URL.Host]; ok {
			return rt.RoundTrip(r)
		}
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Body:       io.NopCloser(strings.NewReader("offline host")),
			Header:     make(http.Header),
		}, nil
	})
}
