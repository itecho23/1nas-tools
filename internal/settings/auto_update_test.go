package settings

import (
	"context"
	"errors"
	"testing"
)

func strPtr(value string) *string { return &value }
func boolPtr(value bool) *bool    { return &value }

func TestAutoUpdateDefaults(t *testing.T) {
	service, _, _ := newTestService(t)
	value, err := service.Get(context.Background())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	want := DefaultAutoUpdate()
	if value.Updates.AutoUpdate != want {
		t.Fatalf("autoUpdate = %+v, want %+v", value.Updates.AutoUpdate, want)
	}
	if value.Updates.AutoUpdate.Enabled {
		t.Fatal("auto update must default to disabled")
	}
}

func TestAutoUpdateFillsDefaultsFromOldData(t *testing.T) {
	service, st, _ := newTestService(t)
	ctx := context.Background()
	// Data written before the autoUpdate field existed.
	if err := st.SetSetting(ctx, KeyUpdates, `{"enabled":true,"checkIntervalHours":6,"mirrors":[]}`); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	value, err := service.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if value.Updates.AutoUpdate != DefaultAutoUpdate() {
		t.Fatalf("autoUpdate = %+v, want defaults %+v", value.Updates.AutoUpdate, DefaultAutoUpdate())
	}
	if !value.Updates.Enabled || value.Updates.CheckIntervalHours != 6 {
		t.Fatalf("updates = %+v", value.Updates)
	}

	// Partially present fields keep the defaults for the missing ones.
	if err := st.SetSetting(ctx, KeyUpdates, `{"enabled":true,"autoUpdate":{"enabled":true,"windowStart":"04:30"}}`); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	value, err = service.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	auto := value.Updates.AutoUpdate
	if !auto.Enabled || auto.WindowStart != "04:30" || auto.WindowEnd != DefaultAutoUpdateWindowEnd || auto.Channel != DefaultAutoUpdateChannel {
		t.Fatalf("partial autoUpdate = %+v", auto)
	}
}

func TestAutoUpdatePatchValidation(t *testing.T) {
	service, _, _ := newTestService(t)
	ctx := context.Background()
	cases := []struct {
		name  string
		patch AutoUpdatePatch
		field string
	}{
		{name: "bad start", patch: AutoUpdatePatch{WindowStart: strPtr("3:00")}, field: "updates.autoUpdate.windowStart"},
		{name: "bad start hour", patch: AutoUpdatePatch{WindowStart: strPtr("24:00")}, field: "updates.autoUpdate.windowStart"},
		{name: "bad end", patch: AutoUpdatePatch{WindowEnd: strPtr("05:60")}, field: "updates.autoUpdate.windowEnd"},
		{name: "empty end", patch: AutoUpdatePatch{WindowEnd: strPtr("")}, field: "updates.autoUpdate.windowEnd"},
		{name: "equal times", patch: AutoUpdatePatch{WindowStart: strPtr("03:00"), WindowEnd: strPtr("03:00")}, field: "updates.autoUpdate.windowEnd"},
		{name: "equal via one side", patch: AutoUpdatePatch{WindowEnd: strPtr(DefaultAutoUpdateWindowStart)}, field: "updates.autoUpdate.windowEnd"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := service.Update(ctx, Patch{Updates: &UpdatesPatch{AutoUpdate: &tc.patch}})
			if err == nil {
				t.Fatal("expected validation error")
			}
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("error type = %T (%v)", err, err)
			}
			if validation.Code != "E_INVALID_REQUEST" || validation.Field != tc.field {
				t.Fatalf("code=%s field=%s, want E_INVALID_REQUEST %s (%v)", validation.Code, validation.Field, tc.field, err)
			}
		})
	}
}

func TestAutoUpdateWindowAllowsCrossMidnight(t *testing.T) {
	service, _, _ := newTestService(t)
	value, _, err := service.Update(context.Background(), Patch{Updates: &UpdatesPatch{AutoUpdate: &AutoUpdatePatch{
		WindowStart: strPtr("23:00"),
		WindowEnd:   strPtr("02:00"),
	}}})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	auto := value.Updates.AutoUpdate
	if auto.WindowStart != "23:00" || auto.WindowEnd != "02:00" || auto.Enabled || auto.Channel != DefaultAutoUpdateChannel {
		t.Fatalf("autoUpdate = %+v", auto)
	}
	reloaded, err := service.Get(context.Background())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if reloaded.Updates.AutoUpdate.WindowStart != "23:00" || reloaded.Updates.AutoUpdate.WindowEnd != "02:00" {
		t.Fatalf("persisted autoUpdate = %+v", reloaded.Updates.AutoUpdate)
	}
}

func TestAutoUpdateEnableRejectedWhenUnavailable(t *testing.T) {
	service, _, _ := newTestService(t)
	service.SetAutoUpdateAvailable(func(context.Context) (bool, string) {
		return false, "无法识别面板容器"
	})
	_, _, err := service.Update(context.Background(), Patch{Updates: &UpdatesPatch{AutoUpdate: &AutoUpdatePatch{Enabled: boolPtr(true)}}})
	if err == nil {
		t.Fatal("expected E_AUTO_UPDATE_UNAVAILABLE")
	}
	var validation *ValidationError
	if !errors.As(err, &validation) || validation.Code != CodeAutoUpdateUnavailable {
		t.Fatalf("error = %v", err)
	}
	if validation.Field != "updates.autoUpdate.enabled" {
		t.Fatalf("field = %s", validation.Field)
	}
	if validation.Details["reason"] != "无法识别面板容器" {
		t.Fatalf("details = %+v", validation.Details)
	}

	// The rejected enable must not be persisted.
	value, getErr := service.Get(context.Background())
	if getErr != nil {
		t.Fatalf("Get: %v", getErr)
	}
	if value.Updates.AutoUpdate.Enabled {
		t.Fatal("auto update enabled after a rejected patch")
	}
}

func TestAutoUpdateEnableAcceptedWhenAvailable(t *testing.T) {
	service, _, _ := newTestService(t)
	service.SetAutoUpdateAvailable(func(context.Context) (bool, string) { return true, "" })
	value, _, err := service.Update(context.Background(), Patch{Updates: &UpdatesPatch{AutoUpdate: &AutoUpdatePatch{
		Enabled:     boolPtr(true),
		WindowStart: strPtr("01:15"),
		WindowEnd:   strPtr("02:45"),
	}}})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	auto := value.Updates.AutoUpdate
	if !auto.Enabled || auto.WindowStart != "01:15" || auto.WindowEnd != "02:45" || auto.Channel != DefaultAutoUpdateChannel {
		t.Fatalf("autoUpdate = %+v", auto)
	}
	// Disabling never needs the probe.
	service.SetAutoUpdateAvailable(func(context.Context) (bool, string) { return false, "gone" })
	value, _, err = service.Update(context.Background(), Patch{Updates: &UpdatesPatch{AutoUpdate: &AutoUpdatePatch{Enabled: boolPtr(false)}}})
	if err != nil {
		t.Fatalf("disable: %v", err)
	}
	if value.Updates.AutoUpdate.Enabled {
		t.Fatal("auto update still enabled")
	}
}
