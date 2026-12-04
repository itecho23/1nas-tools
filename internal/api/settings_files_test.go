package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/files"
	"github.com/itecho23/1nas-tools/internal/settings"
)

func (e *testEnv) multipartUpload(t *testing.T, path, filename string, content []byte, cookie *http.Cookie, csrf string) *httpResult {
	t.Helper()
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &buffer)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, req)
	return &httpResult{status: recorder.Code, header: recorder.Header(), body: recorder.Body.Bytes(), cookies: recorder.Result().Cookies()}
}

func TestSettingsAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	for _, path := range []string{"/api/v1/settings", "/api/v1/files", "/api/v1/files/roots", "/api/v1/files/trash"} {
		result := env.request(t, http.MethodGet, path, nil, nil, "")
		if result.status != http.StatusUnauthorized {
			t.Fatalf("%s unauthorized status = %d", path, result.status)
		}
		if body := decodeError(t, result); body.Code != CodeUnauthorized {
			t.Fatalf("%s unauthorized code = %s", path, body.Code)
		}
	}

	cookie, csrf := env.login(t)
	current := env.request(t, http.MethodGet, "/api/v1/settings", nil, cookie, "")
	if current.status != http.StatusOK {
		t.Fatalf("GET settings = %d, body = %s", current.status, current.body)
	}
	value := decode[settings.Settings](t, current)
	if value.Panel.Port != env.cfg.Server.Port || value.Panel.Version != "test" {
		t.Fatalf("panel settings = %+v", value.Panel)
	}
	if len(value.Files.Roots) != 2 || value.Files.Roots[0].Path != "/volume1/app-panel/appdata" {
		t.Fatalf("default roots = %+v", value.Files.Roots)
	}
	if value.Files.Roots[1].Path != filepath.Join(env.cfg.DataDir, "backups") {
		t.Fatalf("default backup root = %+v", value.Files.Roots[1])
	}

	missingCSRF := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"security": map[string]any{"autoLockMinutes": 45},
	}, cookie, "")
	if missingCSRF.status != http.StatusForbidden {
		t.Fatalf("PATCH settings without csrf = %d", missingCSRF.status)
	}
	if body := decodeError(t, missingCSRF); body.Code != CodeCSRFRequired {
		t.Fatalf("PATCH settings csrf code = %s", body.Code)
	}

	invalidRoot := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"files": map[string]any{"roots": []map[string]any{{"path": "/etc", "mode": "rw"}}},
	}, cookie, csrf)
	if invalidRoot.status != http.StatusBadRequest {
		t.Fatalf("invalid root status = %d, body = %s", invalidRoot.status, invalidRoot.body)
	}
	if body := decodeError(t, invalidRoot); body.Code != CodePathInvalid {
		t.Fatalf("invalid root code = %s", body.Code)
	}

	appdata := filepath.Join(env.cfg.HostRoot, "volume1", "app-panel", "appdata")
	media := filepath.Join(env.cfg.HostRoot, "media")
	for _, dir := range []string{appdata, media} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	patch := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"security": map[string]any{"autoLockMinutes": 45, "requireAuth": false},
		"backup":   map[string]any{"retentionCount": 21, "autoBackup": false},
		"audit":    map[string]any{"retentionDays": 365},
		"files": map[string]any{"roots": []map[string]any{
			{"id": "appdata", "label": "应用数据", "path": "/volume1/app-panel/appdata", "mode": "rw"},
			{"id": "media", "label": "媒体", "path": "/media", "mode": "ro"},
		}},
	}, cookie, csrf)
	if patch.status != http.StatusOK {
		t.Fatalf("PATCH settings = %d, body = %s", patch.status, patch.body)
	}
	var patchPayload struct {
		Security        settings.Security `json:"security"`
		Backup          settings.Backup   `json:"backup"`
		Audit           settings.Audit    `json:"audit"`
		Files           settings.Files    `json:"files"`
		Updated         bool              `json:"updated"`
		RestartRequired bool              `json:"restartRequired"`
	}
	if err := decodeInto(patch.body, &patchPayload); err != nil {
		t.Fatalf("decode PATCH settings: %v", err)
	}
	if !patchPayload.Updated || patchPayload.RestartRequired {
		t.Fatalf("patch flags = updated:%v restart:%v", patchPayload.Updated, patchPayload.RestartRequired)
	}
	if patchPayload.Security.AutoLockMinutes != 45 || patchPayload.Security.RequireAuth {
		t.Fatalf("patched security = %+v", patchPayload.Security)
	}
	if patchPayload.Backup.RetentionCount != 21 || patchPayload.Backup.AutoBackup || patchPayload.Audit.RetentionDays != 365 {
		t.Fatalf("patched backup/audit = %+v / %+v", patchPayload.Backup, patchPayload.Audit)
	}
	if len(patchPayload.Files.Roots) != 2 || patchPayload.Files.Roots[1].Mode != settings.ModeReadOnly {
		t.Fatalf("patched roots = %+v", patchPayload.Files.Roots)
	}

	reloaded := decode[settings.Settings](t, env.request(t, http.MethodGet, "/api/v1/settings", nil, cookie, ""))
	if reloaded.Security.AutoLockMinutes != 45 || len(reloaded.Files.Roots) != 2 {
		t.Fatalf("persisted settings = %+v", reloaded)
	}

	// A root whose symlink target leaves HostRoot must be rejected.
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(env.cfg.HostRoot, "escape-root")); err != nil {
		t.Fatalf("symlink root: %v", err)
	}
	escape := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"files": map[string]any{"roots": []map[string]any{{"path": "/escape-root", "mode": "rw"}}},
	}, cookie, csrf)
	if escape.status != http.StatusBadRequest {
		t.Fatalf("escaping root status = %d, body = %s", escape.status, escape.body)
	}
	if body := decodeError(t, escape); body.Code != CodePathInvalid {
		t.Fatalf("escaping root code = %s", body.Code)
	}
}

func TestFilesAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	cookie, csrf := env.login(t)
	appdata := filepath.Join(env.cfg.HostRoot, "volume1", "app-panel", "appdata")
	if err := os.MkdirAll(appdata, 0o750); err != nil {
		t.Fatalf("mkdir appdata: %v", err)
	}

	rootsResult := env.request(t, http.MethodGet, "/api/v1/files/roots", nil, cookie, "")
	if rootsResult.status != http.StatusOK {
		t.Fatalf("GET files/roots = %d, body = %s", rootsResult.status, rootsResult.body)
	}
	var rootsPayload struct {
		Roots          []settings.Root `json:"roots"`
		MaxUploadBytes int64           `json:"maxUploadBytes"`
	}
	if err := decodeInto(rootsResult.body, &rootsPayload); err != nil {
		t.Fatalf("decode roots: %v", err)
	}
	if len(rootsPayload.Roots) != 2 || rootsPayload.MaxUploadBytes <= 0 {
		t.Fatalf("roots payload = %+v", rootsPayload)
	}

	missingCSRF := env.request(t, http.MethodPost, "/api/v1/files/mkdir", map[string]any{"root": "appdata", "path": "docs"}, cookie, "")
	if missingCSRF.status != http.StatusForbidden {
		t.Fatalf("mkdir without csrf = %d", missingCSRF.status)
	}
	uploadNoCSRF := env.multipartUpload(t, "/api/v1/files/upload?root=appdata&path=docs", "x.txt", []byte("x"), cookie, "")
	if uploadNoCSRF.status != http.StatusForbidden {
		t.Fatalf("upload without csrf = %d", uploadNoCSRF.status)
	}
	if body := decodeError(t, uploadNoCSRF); body.Code != CodeCSRFRequired {
		t.Fatalf("upload csrf code = %s", body.Code)
	}

	mkdir := env.request(t, http.MethodPost, "/api/v1/files/mkdir", map[string]any{"root": "appdata", "path": "docs"}, cookie, csrf)
	if mkdir.status != http.StatusCreated {
		t.Fatalf("mkdir = %d, body = %s", mkdir.status, mkdir.body)
	}
	var mkdirPayload fileEntryResponse
	if err := decodeInto(mkdir.body, &mkdirPayload); err != nil {
		t.Fatalf("decode mkdir: %v", err)
	}
	if !mkdirPayload.Entry.IsDir || mkdirPayload.Entry.Path != "docs" {
		t.Fatalf("mkdir entry = %+v", mkdirPayload.Entry)
	}

	upload := env.multipartUpload(t, "/api/v1/files/upload?root=appdata&path=docs", "hello.txt", []byte("hello"), cookie, csrf)
	if upload.status != http.StatusCreated {
		t.Fatalf("upload = %d, body = %s", upload.status, upload.body)
	}
	var uploadPayload fileUploadResponse
	if err := decodeInto(upload.body, &uploadPayload); err != nil {
		t.Fatalf("decode upload: %v", err)
	}
	if len(uploadPayload.Uploaded) != 1 || uploadPayload.Uploaded[0].Entry.Path != "docs/hello.txt" {
		t.Fatalf("upload payload = %+v", uploadPayload)
	}

	conflict := env.multipartUpload(t, "/api/v1/files/upload?root=appdata&path=docs", "hello.txt", []byte("hello2"), cookie, csrf)
	if conflict.status != http.StatusConflict {
		t.Fatalf("duplicate upload = %d, body = %s", conflict.status, conflict.body)
	}
	if body := decodeError(t, conflict); body.Code != CodeFileConflict {
		t.Fatalf("duplicate upload code = %s", body.Code)
	}
	overwrite := env.multipartUpload(t, "/api/v1/files/upload?root=appdata&path=docs&overwrite=true", "hello.txt", []byte("hello2"), cookie, csrf)
	if overwrite.status != http.StatusCreated {
		t.Fatalf("overwrite upload = %d, body = %s", overwrite.status, overwrite.body)
	}

	list := env.request(t, http.MethodGet, "/api/v1/files?root=appdata&path=docs", nil, cookie, "")
	if list.status != http.StatusOK {
		t.Fatalf("list = %d, body = %s", list.status, list.body)
	}
	var listPayload files.ListResult
	if err := decodeInto(list.body, &listPayload); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listPayload.Total != 1 || listPayload.Entries[0].Name != "hello.txt" || listPayload.Entries[0].Size != 6 {
		t.Fatalf("list payload = %+v", listPayload)
	}

	download := env.request(t, http.MethodGet, "/api/v1/files/download?root=appdata&path=docs/hello.txt", nil, cookie, "")
	if download.status != http.StatusOK {
		t.Fatalf("download = %d, body = %s", download.status, download.body)
	}
	if string(download.body) != "hello2" {
		t.Fatalf("download body = %q", string(download.body))
	}
	disposition := download.header.Get("Content-Disposition")
	if !strings.Contains(disposition, "attachment") || !strings.Contains(disposition, "hello.txt") {
		t.Fatalf("Content-Disposition = %q", disposition)
	}

	rename := env.request(t, http.MethodPatch, "/api/v1/files/rename", map[string]any{
		"root": "appdata", "path": "docs/hello.txt", "newName": "hi.txt",
	}, cookie, csrf)
	if rename.status != http.StatusOK {
		t.Fatalf("rename = %d, body = %s", rename.status, rename.body)
	}

	escape := env.request(t, http.MethodGet, "/api/v1/files?root=appdata&path=../", nil, cookie, "")
	if escape.status != http.StatusBadRequest {
		t.Fatalf("path escape status = %d, body = %s", escape.status, escape.body)
	}
	if body := decodeError(t, escape); body.Code != CodePathInvalid {
		t.Fatalf("path escape code = %s", body.Code)
	}

	secret := filepath.Join(env.cfg.HostRoot, "outside-secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Symlink(secret, filepath.Join(appdata, "escape.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	symlinkStat := env.request(t, http.MethodGet, "/api/v1/files/stat?root=appdata&path=escape.txt", nil, cookie, "")
	if symlinkStat.status != http.StatusBadRequest {
		t.Fatalf("symlink stat status = %d, body = %s", symlinkStat.status, symlinkStat.body)
	}
	symlinkDownload := env.request(t, http.MethodGet, "/api/v1/files/download?root=appdata&path=escape.txt", nil, cookie, "")
	if symlinkDownload.status != http.StatusBadRequest {
		t.Fatalf("symlink download status = %d, body = %s", symlinkDownload.status, symlinkDownload.body)
	}

	deleteNoCSRF := env.request(t, http.MethodDelete, "/api/v1/files?root=appdata&path=docs/hi.txt", nil, cookie, "")
	if deleteNoCSRF.status != http.StatusForbidden {
		t.Fatalf("delete without csrf = %d", deleteNoCSRF.status)
	}
	deleted := env.request(t, http.MethodDelete, "/api/v1/files?root=appdata&path=docs/hi.txt", nil, cookie, csrf)
	if deleted.status != http.StatusOK {
		t.Fatalf("delete = %d, body = %s", deleted.status, deleted.body)
	}
	var deletePayload fileTrashResponse
	if err := decodeInto(deleted.body, &deletePayload); err != nil {
		t.Fatalf("decode delete: %v", err)
	}
	if !deletePayload.Trashed || deletePayload.TrashID == "" {
		t.Fatalf("delete payload = %+v", deletePayload)
	}
	rootList := decode[files.ListResult](t, env.request(t, http.MethodGet, "/api/v1/files?root=appdata&path=", nil, cookie, ""))
	for _, entry := range rootList.Entries {
		if entry.Name == ".trash" {
			t.Fatal(".trash must be hidden from list")
		}
	}
	if _, err := os.Stat(filepath.Join(appdata, "docs", "hi.txt")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still exists: %v", err)
	}

	trashList := env.request(t, http.MethodGet, "/api/v1/files/trash?root=appdata", nil, cookie, "")
	if trashList.status != http.StatusOK {
		t.Fatalf("trash list = %d, body = %s", trashList.status, trashList.body)
	}
	var trashPayload fileTrashListResponse
	if err := decodeInto(trashList.body, &trashPayload); err != nil {
		t.Fatalf("decode trash list: %v", err)
	}
	if len(trashPayload.Entries) != 1 || trashPayload.Entries[0].Path != "docs/hi.txt" {
		t.Fatalf("trash payload = %+v", trashPayload)
	}

	restore := env.request(t, http.MethodPost, "/api/v1/files/trash/restore", map[string]any{
		"root": "appdata", "path": "docs/hi.txt",
	}, cookie, csrf)
	if restore.status != http.StatusOK {
		t.Fatalf("restore = %d, body = %s", restore.status, restore.body)
	}
	if string(env.request(t, http.MethodGet, "/api/v1/files/download?root=appdata&path=docs/hi.txt", nil, cookie, "").body) != "hello2" {
		t.Fatal("restored content mismatch")
	}

	if result := env.request(t, http.MethodDelete, "/api/v1/files?root=appdata&path=docs/hi.txt", nil, cookie, csrf); result.status != http.StatusOK {
		t.Fatalf("delete again = %d", result.status)
	}
	emptyNoConfirm := env.request(t, http.MethodPost, "/api/v1/files/trash/empty", map[string]any{"root": "appdata"}, cookie, csrf)
	if emptyNoConfirm.status != http.StatusBadRequest {
		t.Fatalf("empty without confirm = %d", emptyNoConfirm.status)
	}
	empty := env.request(t, http.MethodPost, "/api/v1/files/trash/empty", map[string]any{"root": "appdata", "confirm": true}, cookie, csrf)
	if empty.status != http.StatusOK {
		t.Fatalf("empty trash = %d, body = %s", empty.status, empty.body)
	}
	var emptyPayload fileEmptyTrashResponse
	if err := decodeInto(empty.body, &emptyPayload); err != nil {
		t.Fatalf("decode empty: %v", err)
	}
	if !emptyPayload.Emptied || emptyPayload.Removed != 1 {
		t.Fatalf("empty payload = %+v", emptyPayload)
	}

	var auditCount int
	if err := env.store.DB().QueryRow("SELECT COUNT(1) FROM audit_events WHERE action LIKE 'files.%'").Scan(&auditCount); err != nil {
		t.Fatalf("audit query: %v", err)
	}
	if auditCount < 8 {
		t.Fatalf("expected file audit events, got %d", auditCount)
	}
}

func TestFilesReadOnlyRootAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, csrf := env.login(t)
	appdata := filepath.Join(env.cfg.HostRoot, "volume1", "app-panel", "appdata")
	media := filepath.Join(env.cfg.HostRoot, "media")
	for _, dir := range []string{appdata, media} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	patch := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"files": map[string]any{"roots": []map[string]any{
			{"id": "appdata", "label": "应用数据", "path": "/volume1/app-panel/appdata", "mode": "rw"},
			{"id": "media", "label": "媒体", "path": "/media", "mode": "ro"},
		}},
	}, cookie, csrf)
	if patch.status != http.StatusOK {
		t.Fatalf("patch roots = %d, body = %s", patch.status, patch.body)
	}
	mkdir := env.request(t, http.MethodPost, "/api/v1/files/mkdir", map[string]any{"root": "media", "path": "nope"}, cookie, csrf)
	if mkdir.status != http.StatusForbidden {
		t.Fatalf("mkdir read-only status = %d, body = %s", mkdir.status, mkdir.body)
	}
	if body := decodeError(t, mkdir); body.Code != CodeFilesReadOnly {
		t.Fatalf("mkdir read-only code = %s", body.Code)
	}
	upload := env.multipartUpload(t, "/api/v1/files/upload?root=media&path=", "nope.txt", []byte("x"), cookie, csrf)
	if upload.status != http.StatusForbidden {
		t.Fatalf("upload read-only status = %d, body = %s", upload.status, upload.body)
	}
	list := env.request(t, http.MethodGet, "/api/v1/files?root=media&path=", nil, cookie, "")
	if list.status != http.StatusOK {
		t.Fatalf("list read-only = %d, body = %s", list.status, list.body)
	}
}

func TestFilesUploadLimitAPI(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		settingsService, err := settings.New(options.Store, settings.Options{Config: options.Config, Version: "test"})
		if err != nil {
			t.Fatalf("settings.New: %v", err)
		}
		filesService, err := files.New(files.Options{Roots: settingsService.FileRoots, MaxUploadBytes: 8})
		if err != nil {
			t.Fatalf("files.New: %v", err)
		}
		options.Settings = settingsService
		options.Files = filesService
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, csrf := env.login(t)
	appdata := filepath.Join(env.cfg.HostRoot, "volume1", "app-panel", "appdata")
	if err := os.MkdirAll(appdata, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	upload := env.multipartUpload(t, "/api/v1/files/upload?root=appdata&path=", "big.bin", []byte(strings.Repeat("x", 32)), cookie, csrf)
	if upload.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload status = %d, body = %s", upload.status, upload.body)
	}
	if body := decodeError(t, upload); body.Code != CodePayloadTooLarge {
		t.Fatalf("oversized upload code = %s", body.Code)
	}
}

// decodeInto decodes a JSON response body into dst.
func decodeInto(body []byte, dst any) error {
	return json.Unmarshal(body, dst)
}
