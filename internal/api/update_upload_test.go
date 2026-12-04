package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/selfupdate"
	"github.com/itecho23/1nas-tools/internal/settings"
	"github.com/itecho23/1nas-tools/internal/updates"
)

func buildTestReleaseArchive(t *testing.T, version string) (name string, archive []byte, sha string) {
	t.Helper()
	name = "1nas-tools_" + version + "_linux_" + runtime.GOARCH + ".tar.gz"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	bin := []byte("#!/bin/sh\necho " + version + "\n")
	if err := tw.WriteHeader(&tar.Header{
		Name: "1nas-tools",
		Mode: 0o755,
		Size: int64(len(bin)),
	}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(bin); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	archive = buf.Bytes()
	sum := sha256.Sum256(archive)
	return name, archive, hex.EncodeToString(sum[:])
}

func multipartUploadUpdate(t *testing.T, env *testEnv, cookie *http.Cookie, csrf string, files map[string]struct {
	filename string
	data     []byte
}) *httpResult {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for field, item := range files {
		part, err := writer.CreateFormFile(field, item.filename)
		if err != nil {
			t.Fatalf("create form file %s: %v", field, err)
		}
		if _, err := part.Write(item.data); err != nil {
			t.Fatalf("write form file %s: %v", field, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/system/update/upload", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	return &httpResult{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
}

func TestSettingsDownloadMirrorsValidationAndApplyPropagation(t *testing.T) {
	var launched selfupdate.NativeLaunchOptions
	env, source := newUpdateTestEnv(t, "0.2.0", func(options *Options) {
		options.LaunchNative = func(_ context.Context, opts selfupdate.NativeLaunchOptions) error {
			launched = opts
			return nil
		}
	})
	cookie, csrf := checkPanelUpdate(t, env, source)

	// Invalid HTTP scheme is rejected.
	badScheme := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"updates": map[string]any{
			"downloadMirrors": []string{"http://ghfast.top"},
		},
	}, cookie, csrf)
	if badScheme.status != http.StatusBadRequest {
		t.Fatalf("http downloadMirror = %d, body = %s", badScheme.status, badScheme.body)
	}

	// More than 5 mirrors is rejected.
	tooMany := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"updates": map[string]any{
			"downloadMirrors": []string{
				"https://m1.example.com",
				"https://m2.example.com",
				"https://m3.example.com",
				"https://m4.example.com",
				"https://m5.example.com",
				"https://m6.example.com",
			},
		},
	}, cookie, csrf)
	if tooMany.status != http.StatusBadRequest {
		t.Fatalf("too many downloadMirrors = %d, body = %s", tooMany.status, tooMany.body)
	}

	// Valid HTTPS mirrors are normalized with trailing slash and persisted.
	okRes := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"updates": map[string]any{
			"downloadMirrors": []string{"https://ghfast.top", "https://gh-proxy.com/"},
		},
	}, cookie, csrf)
	if okRes.status != http.StatusOK {
		t.Fatalf("valid downloadMirrors = %d, body = %s", okRes.status, okRes.body)
	}
	var settingsResp settings.Settings
	if err := json.Unmarshal(okRes.body, &settingsResp); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	wantMirrors := []string{"https://ghfast.top/", "https://gh-proxy.com/"}
	if !reflect.DeepEqual(settingsResp.Updates.DownloadMirrors, wantMirrors) {
		t.Fatalf("downloadMirrors = %v, want %v", settingsResp.Updates.DownloadMirrors, wantMirrors)
	}

	// Verify persisted via GET /api/v1/settings.
	getRes := env.request(t, http.MethodGet, "/api/v1/settings", nil, cookie, "")
	if getRes.status != http.StatusOK {
		t.Fatalf("get settings = %d, body = %s", getRes.status, getRes.body)
	}
	var gotSettings settings.Settings
	if err := json.Unmarshal(getRes.body, &gotSettings); err != nil {
		t.Fatalf("decode get settings: %v", err)
	}
	if !reflect.DeepEqual(gotSettings.Updates.DownloadMirrors, wantMirrors) {
		t.Fatalf("persisted downloadMirrors = %v, want %v", gotSettings.Updates.DownloadMirrors, wantMirrors)
	}

	// PanelStatus exposes host Arch.
	status := decode[updates.PanelStatus](t, env.request(t, http.MethodGet, "/api/v1/system/update", nil, cookie, ""))
	if status.Arch != runtime.GOARCH {
		t.Fatalf("status.Arch = %q, want %q", status.Arch, runtime.GOARCH)
	}

	// Apply propagates DownloadMirrors and PublicationMirrors into UpdateState.
	applyRes := env.request(t, http.MethodPost, "/api/v1/system/update/apply", map[string]any{"version": "0.9.0"}, cookie, csrf)
	if applyRes.status != http.StatusAccepted {
		t.Fatalf("apply = %d, body = %s", applyRes.status, applyRes.body)
	}
	payload := decode[applyPayload](t, applyRes)
	if !reflect.DeepEqual(payload.State.DownloadMirrors, wantMirrors) {
		t.Fatalf("state.DownloadMirrors = %v, want %v", payload.State.DownloadMirrors, wantMirrors)
	}
	if len(payload.State.PublicationMirrors) != 1 || payload.State.PublicationMirrors[0] != source {
		t.Fatalf("state.PublicationMirrors = %v, want [%s]", payload.State.PublicationMirrors, source)
	}
	if launched.Target != "0.9.0" {
		t.Fatalf("launched = %+v", launched)
	}
}

func TestSystemUpdateUploadWithCachedSignedManifest(t *testing.T) {
	key, err := signing.GenerateKey("upload-test-key")
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	ring := signing.Keyring{"upload-test-key": key.Key.Public().(ed25519.PublicKey)}
	archiveName, archiveData, archiveSHA := buildTestReleaseArchive(t, "0.9.5")

	// Serve a signed panel/latest.json whose SHA-256 matches archiveData.
	releaseBytes, _ := json.Marshal(updates.Release{
		Version: "0.9.5",
		Assets: map[string]updates.Asset{
			"linux_" + runtime.GOARCH: {
				Name:   archiveName,
				URL:    "https://github.com/itecho23/1nas-tools/releases/download/v0.9.5/" + archiveName,
				SHA256: archiveSHA,
				Size:   int64(len(archiveData)),
			},
		},
		Checksums: &updates.Checksums{
			URL:          "https://github.com/itecho23/1nas-tools/releases/download/v0.9.5/SHA256SUMS",
			SignatureURL: "https://github.com/itecho23/1nas-tools/releases/download/v0.9.5/SHA256SUMS.sig",
		},
	})
	releaseSig, _ := signing.Sign(releaseBytes, key)
	pubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/panel/latest.json":
			_, _ = w.Write(releaseBytes)
		case "/panel/latest.json.sig":
			_, _ = w.Write(releaseSig)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(pubSrv.Close)

	var launched selfupdate.NativeLaunchOptions
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.TrustedKeys = ring
		options.Version = "0.2.0"
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
		options.SystemdRun = func() bool { return true }
		options.InvocationID = func() string { return "test-inv" }
		options.LaunchNative = func(_ context.Context, opts selfupdate.NativeLaunchOptions) error {
			launched = opts
			return nil
		}
	})
	if res := env.doSetup(t, testPassword); res.status != http.StatusCreated {
		t.Fatalf("setup = %d", res.status)
	}
	cookie, csrf := checkPanelUpdate(t, env, pubSrv.URL+"/")

	res := multipartUploadUpdate(t, env, cookie, csrf, map[string]struct {
		filename string
		data     []byte
	}{
		"archive": {filename: archiveName, data: archiveData},
	})
	if res.status != http.StatusAccepted {
		t.Fatalf("upload = %d, body = %s", res.status, res.body)
	}
	payload := decode[applyPayload](t, res)
	if payload.State.To != "0.9.5" || !strings.Contains(payload.State.Method, "本地安装包") {
		t.Fatalf("state = %+v", payload.State)
	}
	if payload.State.LocalPackage == nil || payload.State.LocalPackage.ManifestPath == "" || payload.State.LocalPackage.ManifestSigPath == "" {
		t.Fatalf("local package = %+v", payload.State.LocalPackage)
	}
	if !strings.HasPrefix(payload.State.LocalPackage.ArchivePath, env.server.selfStore.UploadsDir()+string(filepath.Separator)) {
		t.Fatalf("archive path %q not under uploads dir %q", payload.State.LocalPackage.ArchivePath, env.server.selfStore.UploadsDir())
	}
	if launched.Target != "0.9.5" {
		t.Fatalf("launched = %+v", launched)
	}
}

func TestSystemUpdateUploadOfflineWithSumsAndSig(t *testing.T) {
	key, err := signing.GenerateKey("offline-key")
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	ring := signing.Keyring{"offline-key": key.Key.Public().(ed25519.PublicKey)}
	archiveName, archiveData, archiveSHA := buildTestReleaseArchive(t, "0.9.6")
	sumsData := []byte(archiveSHA + "  " + archiveName + "\n")
	sigData, err := signing.Sign(sumsData, key)
	if err != nil {
		t.Fatalf("sign sums: %v", err)
	}

	var launched selfupdate.NativeLaunchOptions
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.TrustedKeys = ring
		options.Version = "0.2.0"
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
		options.SystemdRun = func() bool { return true }
		options.InvocationID = func() string { return "test-inv" }
		options.LaunchNative = func(_ context.Context, opts selfupdate.NativeLaunchOptions) error {
			launched = opts
			return nil
		}
	})
	if res := env.doSetup(t, testPassword); res.status != http.StatusCreated {
		t.Fatalf("setup = %d", res.status)
	}
	cookie, csrf := env.login(t)

	// No online update check was ever performed — air-gapped upload with SHA256SUMS + .sig!
	res := multipartUploadUpdate(t, env, cookie, csrf, map[string]struct {
		filename string
		data     []byte
	}{
		"archive":   {filename: archiveName, data: archiveData},
		"sums":      {filename: "SHA256SUMS", data: sumsData},
		"signature": {filename: "SHA256SUMS.sig", data: sigData},
	})
	if res.status != http.StatusAccepted {
		t.Fatalf("offline upload = %d, body = %s", res.status, res.body)
	}
	payload := decode[applyPayload](t, res)
	if payload.State.To != "0.9.6" || payload.State.LocalPackage == nil || payload.State.LocalPackage.SumsPath == "" || payload.State.LocalPackage.SignaturePath == "" {
		t.Fatalf("offline state = %+v", payload.State)
	}
	if launched.Target != "0.9.6" {
		t.Fatalf("launched = %+v", launched)
	}
}

func TestSystemUpdateUploadRejectionsAndCleanup(t *testing.T) {
	key, _ := signing.GenerateKey("reject-key")
	ring := signing.Keyring{"reject-key": key.Key.Public().(ed25519.PublicKey)}
	archiveName, archiveData, archiveSHA := buildTestReleaseArchive(t, "0.9.7")
	sumsData := []byte(archiveSHA + "  " + archiveName + "\n")
	sigData, _ := signing.Sign(sumsData, key)

	env := newTestEnvWith(t, nil, func(options *Options) {
		options.TrustedKeys = ring
		options.Version = "0.2.0"
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
		options.SystemdRun = func() bool { return true }
		options.InvocationID = func() string { return "test-inv" }
		options.LaunchNative = func(context.Context, selfupdate.NativeLaunchOptions) error { return nil }
	})
	if res := env.doSetup(t, testPassword); res.status != http.StatusCreated {
		t.Fatalf("setup = %d", res.status)
	}
	cookie, csrf := env.login(t)

	// 1. Missing CSRF -> 403.
	noCSRF := multipartUploadUpdate(t, env, cookie, "", map[string]struct {
		filename string
		data     []byte
	}{
		"archive": {filename: archiveName, data: archiveData},
	})
	if noCSRF.status != http.StatusForbidden {
		t.Fatalf("missing csrf = %d, want 403", noCSRF.status)
	}

	// 2. Wrong architecture -> 400.
	otherArch := "arm64"
	if runtime.GOARCH == "arm64" {
		otherArch = "amd64"
	}
	wrongArch := multipartUploadUpdate(t, env, cookie, csrf, map[string]struct {
		filename string
		data     []byte
	}{
		"archive": {filename: "1nas-tools_0.9.7_linux_" + otherArch + ".tar.gz", data: archiveData},
	})
	if wrongArch.status != http.StatusBadRequest {
		t.Fatalf("wrong arch = %d, body = %s", wrongArch.status, wrongArch.body)
	}

	// 3. Tampered archive bytes against valid signed sums -> 400.
	tampered := append([]byte(nil), archiveData...)
	tampered[len(tampered)-1] ^= 0xff
	tamperedRes := multipartUploadUpdate(t, env, cookie, csrf, map[string]struct {
		filename string
		data     []byte
	}{
		"archive":   {filename: archiveName, data: tampered},
		"sums":      {filename: "SHA256SUMS", data: sumsData},
		"signature": {filename: "SHA256SUMS.sig", data: sigData},
	})
	if tamperedRes.status != http.StatusBadRequest {
		t.Fatalf("tampered = %d, body = %s", tamperedRes.status, tamperedRes.body)
	}

	// Failed uploads must leave UploadsDir empty (no leaked temp files).
	entries, err := os.ReadDir(env.server.selfStore.UploadsDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read uploads dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("leaked upload dirs after rejections: %v", entries)
	}

	// 4. Non-native (Docker) mode -> 409 E_UPDATE_UNAVAILABLE.
	dockerEnv := newTestEnvWith(t, nil, func(options *Options) {
		options.TrustedKeys = ring
		options.Version = "0.2.0"
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceEnv}
	})
	if res := dockerEnv.doSetup(t, testPassword); res.status != http.StatusCreated {
		t.Fatalf("docker setup = %d", res.status)
	}
	dCookie, dCSRF := dockerEnv.login(t)
	dockerRes := multipartUploadUpdate(t, dockerEnv, dCookie, dCSRF, map[string]struct {
		filename string
		data     []byte
	}{
		"archive": {filename: archiveName, data: archiveData},
	})
	if dockerRes.status != http.StatusConflict || decodeError(t, dockerRes).Code != CodeUpdateUnavailable {
		t.Fatalf("docker upload = %d, body = %s", dockerRes.status, dockerRes.body)
	}
}
