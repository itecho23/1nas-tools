package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/installmode"
)

type modeChangePayload struct {
	Install struct {
		ModeChange *struct {
			Previous         string `json:"previous"`
			Current          string `json:"current"`
			MissingInstances []struct {
				ID    string   `json:"id"`
				Name  string   `json:"name"`
				Paths []string `json:"paths"`
			} `json:"missingInstances"`
		} `json:"modeChange"`
	} `json:"install"`
}

func fetchModeChange(t *testing.T, env *testEnv) *modeChangePayload {
	t.Helper()
	cookie, _ := env.login(t)
	result := env.request(t, http.MethodGet, "/api/v1/host", nil, cookie, "")
	if result.status != http.StatusOK {
		t.Fatalf("host status = %d, body = %s", result.status, result.body)
	}
	var payload modeChangePayload
	if err := json.Unmarshal(result.body, &payload); err != nil {
		t.Fatalf("decode host: %v", err)
	}
	return &payload
}

func seedInstanceForModeChange(t *testing.T, env *testEnv, id, composeDir, hostPath string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := env.store.DB().Exec(
		"INSERT INTO instances (id, app_id, template_version, name, suite_id, status, desired_json, compose_dir, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		id, "demo", "1.0.0", id, "", "running", "{}", composeDir, now, now); err != nil {
		t.Fatalf("insert instance: %v", err)
	}
	if _, err := env.store.DB().Exec(
		"INSERT INTO instance_mounts (instance_id, role, host_path, target, mode, hardlink_group) VALUES (?, ?, ?, ?, ?, ?)",
		id, "data", hostPath, "/data", "rw", ""); err != nil {
		t.Fatalf("insert mount: %v", err)
	}
}

func TestModeChangeFirstStartRecordsMode(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
	})
	value, ok, err := env.store.GetSetting(t.Context(), settingLastInstallMode)
	if err != nil || !ok || value != "native" {
		t.Fatalf("install.lastMode = %q, %v, %v", value, ok, err)
	}
	if change := env.server.currentModeChange(); change != nil {
		t.Fatalf("first start produced a mode change: %+v", change)
	}
}

func TestModeChangeSameModeIsSilent(t *testing.T) {
	var logs bytes.Buffer
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeDocker, Source: installmode.SourceDockerEnv}
		options.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		if err := options.Store.SetSetting(t.Context(), settingLastInstallMode, "docker"); err != nil {
			t.Fatalf("seed setting: %v", err)
		}
	})
	if change := env.server.currentModeChange(); change != nil {
		t.Fatalf("same mode produced a change: %+v", change)
	}
	if strings.Contains(logs.String(), "部署方式已从 docker 变更为 native") {
		t.Fatalf("unexpected warning: %s", logs.String())
	}
}

func TestModeChangeDifferentListsMissingPathsAndAck(t *testing.T) {
	var logs bytes.Buffer
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
		options.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		if err := options.Store.SetSetting(t.Context(), settingLastInstallMode, "docker"); err != nil {
			t.Fatalf("seed setting: %v", err)
		}
	})
	seedInstanceForModeChange(t, env, "inst_missing", "/srv/old/compose/inst_missing", "/srv/old/appdata")
	// Insert after New so the startup check sees it only through the notice
	// evaluation; re-run the check explicitly to model an instance present at
	// startup. In production rows exist before New.
	env.server.modeChangeMu.Lock()
	env.server.modeChange = nil
	env.server.modeChangeMu.Unlock()
	env.server.initModeChange(t.Context())

	change := env.server.currentModeChange()
	if change == nil || change.Previous != "docker" || change.Current != "native" {
		t.Fatalf("mode change = %+v", change)
	}
	if len(change.MissingInstances) != 1 {
		t.Fatalf("missing = %+v", change.MissingInstances)
	}
	missing := change.MissingInstances[0]
	if missing.ID != "inst_missing" || len(missing.Paths) != 2 {
		t.Fatalf("missing instance = %+v", missing)
	}
	if !strings.Contains(logs.String(), "部署方式已从 docker 变更为 native") {
		t.Fatalf("warning not logged: %s", logs.String())
	}

	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	host := fetchModeChange(t, env)
	if host.Install.ModeChange == nil || host.Install.ModeChange.Previous != "docker" {
		t.Fatalf("host modeChange = %+v", host.Install.ModeChange)
	}

	cookie, csrf := env.login(t)
	ack := env.request(t, http.MethodPost, "/api/v1/system/install/ack-mode-change", nil, cookie, csrf)
	if ack.status != http.StatusOK {
		t.Fatalf("ack status = %d, body = %s", ack.status, ack.body)
	}
	value, ok, err := env.store.GetSetting(t.Context(), settingLastInstallMode)
	if err != nil || !ok || value != "native" {
		t.Fatalf("install.lastMode after ack = %q, %v, %v", value, ok, err)
	}
	host = fetchModeChange(t, env)
	if host.Install.ModeChange != nil {
		t.Fatalf("notice not cleared: %+v", host.Install.ModeChange)
	}
}

func TestAckModeChangeRequiresCSRF(t *testing.T) {
	env := newTestEnvWith(t, nil, func(options *Options) {
		options.InstallMode = installmode.Detection{Mode: installmode.ModeNative, Source: installmode.SourceEnv}
	})
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d", result.status)
	}
	cookie, _ := env.login(t)
	result := env.request(t, http.MethodPost, "/api/v1/system/install/ack-mode-change", nil, cookie, "")
	if result.status != http.StatusForbidden {
		t.Fatalf("ack without CSRF = %d, want 403", result.status)
	}
}
