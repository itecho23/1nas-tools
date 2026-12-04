package api

import (
	"net/http"
	"testing"

	"github.com/itecho23/1nas-tools/internal/settings"
)

func TestSettingsAutoUpdateValidationAndAvailability(t *testing.T) {
	env := newTestEnv(t, nil)
	if result := env.doSetup(t, testPassword); result.status != http.StatusCreated {
		t.Fatalf("setup = %d, body = %s", result.status, result.body)
	}
	cookie, csrf := env.login(t)

	invalid := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"updates": map[string]any{"autoUpdate": map[string]any{"windowStart": "3:00"}},
	}, cookie, csrf)
	if invalid.status != http.StatusBadRequest {
		t.Fatalf("invalid window status = %d, body = %s", invalid.status, invalid.body)
	}
	if body := decodeError(t, invalid); body.Code != CodeInvalidRequest || body.Details["field"] != "updates.autoUpdate.windowStart" {
		t.Fatalf("invalid window error = %+v", body)
	}

	crossMidnight := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"updates": map[string]any{"autoUpdate": map[string]any{"windowStart": "23:00", "windowEnd": "02:00"}},
	}, cookie, csrf)
	if crossMidnight.status != http.StatusOK {
		t.Fatalf("cross-midnight status = %d, body = %s", crossMidnight.status, crossMidnight.body)
	}
	payload := decode[settingsResponse](t, crossMidnight)
	auto := payload.Updates.AutoUpdate
	if auto.WindowStart != "23:00" || auto.WindowEnd != "02:00" || auto.Enabled {
		t.Fatalf("autoUpdate = %+v", auto)
	}

	// The test deployment has no recognised install mode, so it cannot apply
	// updates: enabling must be rejected with 409 E_AUTO_UPDATE_UNAVAILABLE.
	unavailable := env.request(t, http.MethodPatch, "/api/v1/settings", map[string]any{
		"updates": map[string]any{"autoUpdate": map[string]any{"enabled": true}},
	}, cookie, csrf)
	if unavailable.status != http.StatusConflict {
		t.Fatalf("enable status = %d, body = %s", unavailable.status, unavailable.body)
	}
	if body := decodeError(t, unavailable); body.Code != settings.CodeAutoUpdateUnavailable {
		t.Fatalf("enable error = %+v", body)
	}
}
