package standalone

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	catalogfs "github.com/itecho23/1nas-tools/catalog"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/ports"
)

type fakeExecutor struct {
	configCalls []compose.Project
	pullCalls   []compose.Project
	upCalls     []compose.Project
	downCalls   []compose.Project
}

func (f *fakeExecutor) Config(_ context.Context, p compose.Project) (string, error) {
	f.configCalls = append(f.configCalls, p)
	return "", nil
}
func (f *fakeExecutor) Pull(_ context.Context, p compose.Project) error {
	f.pullCalls = append(f.pullCalls, p)
	return nil
}
func (f *fakeExecutor) Up(_ context.Context, p compose.Project) error {
	f.upCalls = append(f.upCalls, p)
	return nil
}
func (f *fakeExecutor) Down(_ context.Context, p compose.Project) error {
	f.downCalls = append(f.downCalls, p)
	return nil
}
func (f *fakeExecutor) PS(_ context.Context, _ compose.Project) ([]compose.ServiceStatus, error) {
	return nil, nil
}
func (f *fakeExecutor) Health(_ context.Context, _ compose.Project) error { return nil }

func TestFilterAppsAndPrepareSingleAndMultiService(t *testing.T) {
	src := Source{FS: catalogfs.FS}
	cat, err := src.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := len(FilterApps(cat, "", "jellyfin")); got == 0 {
		t.Fatal("expected jellyfin in search results")
	}
	if got := len(FilterApps(cat, "media", "")); got < 10 {
		t.Fatalf("media count = %d, want >= 10", got)
	}
	if got := len(FilterAppsWithOptions(cat, FilterOptions{Category: "影音"})); got < 10 {
		t.Fatalf("Chinese category filter count = %d, want >= 10", got)
	}
	armApps := FilterAppsWithOptions(cat, FilterOptions{Arch: "aarch64"})
	if len(armApps) == 0 || len(armApps) >= cat.Count() {
		t.Fatalf("expected arm64 filter to return a strict subset of %d apps, got %d", cat.Count(), len(armApps))
	}
	for _, app := range armApps {
		if app.ID == "8mb-local" {
			t.Fatalf("8mb-local is amd64-only and should be filtered out for arm64")
		}
	}
	cats := SummarizeCategories(cat, "")
	if len(cats) < 10 {
		t.Fatalf("expected >= 10 categories, got %d", len(cats))
	}
	if got := SuggestApps(cat, "code-server", 3); len(got) == 0 || got[0].ID != "vscode" {
		t.Fatalf("SuggestApps(code-server) = %+v, want vscode first", got)
	}
	if got := SuggestApps(cat, "jelyfin", 3); len(got) == 0 || got[0].ID != "jellyfin" {
		t.Fatalf("SuggestApps(jelyfin) = %+v, want jellyfin first", got)
	}

	dir := filepath.Join(t.TempDir(), "tx-dufs")
	res, err := Prepare(context.Background(), src, Options{
		AppID:         "transmission-dufs",
		Name:          "my-tx",
		Dir:           dir,
		SkipPortCheck: true,
		Env:           map[string]string{"TZ": "UTC"},
	})
	if err != nil {
		t.Fatalf("Prepare multi-service: %v", err)
	}
	if res.GeneratedSecrets["USER"] == "" || len(res.GeneratedSecrets["PASS"]) < 12 {
		t.Fatalf("expected generated USER/PASS, got %+v", res.GeneratedSecrets)
	}
	if !strings.Contains(res.Plan.Compose, "container_name: my-tx\n") || !strings.Contains(res.Plan.Compose, "container_name: my-tx-dufs\n") {
		t.Fatalf("expected multi-service container names in compose:\n%s", res.Plan.Compose)
	}
	if res.Plan.Env["TZ"] != "UTC" {
		t.Fatalf("TZ = %q, want UTC", res.Plan.Env["TZ"])
	}
}

func TestPrepareAutoShiftsConflictingPortAndRejectsFixedConflict(t *testing.T) {
	src := Source{FS: catalogfs.FS}
	snap := &ports.Snapshot{
		Bindings: []ports.Binding{
			{Port: 8096, Protocol: ports.ProtocolTCP, IP: "0.0.0.0", Source: "proc"},
		},
	}

	res, err := Prepare(context.Background(), src, Options{
		AppID:        "jellyfin",
		Dir:          filepath.Join(t.TempDir(), "jf"),
		AutoPort:     true,
		PortSnapshot: snap,
	})
	if err != nil {
		t.Fatalf("Prepare with AutoPort: %v", err)
	}
	if len(res.PortAdjustments) != 1 || res.PortAdjustments[0].Preferred != 8096 || res.PortAdjustments[0].Allocated == 8096 {
		t.Fatalf("expected port 8096 shifted, got %+v", res.PortAdjustments)
	}

	_, err = Prepare(context.Background(), src, Options{
		AppID:        "jellyfin",
		Dir:          filepath.Join(t.TempDir(), "jf2"),
		AutoPort:     true,
		Ports:        map[string]int{"web": 8096},
		PortSnapshot: snap,
	})
	if err == nil || !strings.Contains(err.Error(), "8096") {
		t.Fatalf("explicit busy port must fail, got err=%v", err)
	}
}

func TestPrepareAllBuiltinAppsSucceed(t *testing.T) {
	src := Source{FS: catalogfs.FS}
	cat, err := src.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	baseDir := t.TempDir()
	for _, app := range cat.List() {
		reqEnv := map[string]string{}
		for key, spec := range app.Env {
			if spec.Required && !spec.Secret && spec.Default == nil {
				reqEnv[key] = "demo-required-value-1234"
			}
		}
		res, err := Prepare(context.Background(), src, Options{
			AppID:         app.ID,
			Dir:           filepath.Join(baseDir, app.ID),
			Env:           reqEnv,
			SkipPortCheck: true,
			AcceptRisks:   true,
		})
		if err != nil {
			t.Errorf("Prepare(%s) failed: %v", app.ID, err)
			continue
		}
		if !strings.Contains(res.Plan.Compose, "services:") {
			t.Errorf("Prepare(%s) empty compose", app.ID)
		}
	}
}

func TestUpRequiresRiskAcceptanceAndWritesFiles(t *testing.T) {
	src := Source{FS: catalogfs.FS}
	exec := &fakeExecutor{}
	dir := filepath.Join(t.TempDir(), "dozzle-test")

	// dozzle declares docker_socket risk.
	_, err := Up(context.Background(), exec, src, Options{
		AppID:         "dozzle",
		Dir:           dir,
		SkipPortCheck: true,
		Pull:          true,
	})
	var riskErr *RisksRequiredError
	if !errors.As(err, &riskErr) || len(riskErr.Risks) == 0 {
		t.Fatalf("expected RisksRequiredError for dozzle, got %v", err)
	}

	res, err := Up(context.Background(), exec, src, Options{
		AppID:         "dozzle",
		Dir:           dir,
		SkipPortCheck: true,
		AcceptRisks:   true,
		Pull:          true,
	})
	if err != nil {
		t.Fatalf("Up with AcceptRisks: %v", err)
	}
	if len(exec.configCalls) != 1 || len(exec.pullCalls) != 1 || len(exec.upCalls) != 1 {
		t.Fatalf("unexpected executor calls: config=%d pull=%d up=%d", len(exec.configCalls), len(exec.pullCalls), len(exec.upCalls))
	}
	if _, err := os.Stat(res.ComposePath); err != nil {
		t.Fatalf("compose.yaml missing: %v", err)
	}
	if _, err := os.Stat(res.EnvPath); err != nil {
		t.Fatalf(".env missing: %v", err)
	}

	// Refuses overwrite unless Overwrite is set.
	if _, err := Up(context.Background(), exec, src, Options{
		AppID:         "dozzle",
		Dir:           dir,
		SkipPortCheck: true,
		AcceptRisks:   true,
	}); err == nil || !strings.Contains(err.Error(), "--overwrite") {
		t.Fatalf("expected overwrite error, got %v", err)
	}

	// Down with removeFiles removes compose.yaml and .env cleanly.
	if err := Down(context.Background(), exec, dir, "", true); err != nil {
		t.Fatalf("Down: %v", err)
	}
	if len(exec.downCalls) != 1 {
		t.Fatalf("downCalls = %d, want 1", len(exec.downCalls))
	}
	if _, err := os.Stat(res.ComposePath); !os.IsNotExist(err) {
		t.Fatalf("compose.yaml should be removed, err=%v", err)
	}
}
