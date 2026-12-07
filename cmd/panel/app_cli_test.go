package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/itecho23/1nas-tools/internal/compose"
)

type cliFakeExecutor struct {
	pulled []compose.Project
	upped  []compose.Project
	downed []compose.Project
}

func (f *cliFakeExecutor) Config(_ context.Context, _ compose.Project) (string, error) {
	return "", nil
}
func (f *cliFakeExecutor) Pull(_ context.Context, p compose.Project) error {
	f.pulled = append(f.pulled, p)
	return nil
}
func (f *cliFakeExecutor) Up(_ context.Context, p compose.Project) error {
	f.upped = append(f.upped, p)
	return nil
}
func (f *cliFakeExecutor) Down(_ context.Context, p compose.Project) error {
	f.downed = append(f.downed, p)
	return nil
}
func (f *cliFakeExecutor) PS(_ context.Context, _ compose.Project) ([]compose.ServiceStatus, error) {
	return nil, nil
}
func (f *cliFakeExecutor) Health(_ context.Context, _ compose.Project) error { return nil }

func TestAppCLIListInfoRenderAndUpDown(t *testing.T) {
	// 1) app list --json
	var out, errOut bytes.Buffer
	code := runCLI([]string{"app", "list", "--search", "jellyfin", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app list code=%d stderr=%s", code, errOut.String())
	}
	var listResp struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || listResp.Count < 1 {
		t.Fatalf("unexpected list json: %s (err=%v)", out.String(), err)
	}

	// 2) app info with positional before flags
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "info", "gitea"}, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "Gitea") {
		t.Fatalf("app info code=%d out=%s err=%s", code, out.String(), errOut.String())
	}

	// 3) app render to stdout
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "render", "jellyfin", "--port", "web=18096"}, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "18096:8096") {
		t.Fatalf("app render stdout code=%d out=%s err=%s", code, out.String(), errOut.String())
	}

	// 4) app up + down using fake executor (positional app id before flags!)
	fake := &cliFakeExecutor{}
	origFactory := newStandaloneExecutor
	newStandaloneExecutor = func(_ bool, _ []string, _ io.Writer) (compose.Executor, error) {
		return fake, nil
	}
	t.Cleanup(func() { newStandaloneExecutor = origFactory })

	dir := filepath.Join(t.TempDir(), "my-memos")
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "up", "memos", "--dir", dir, "--no-port-check", "--port", "web=15230"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app up code=%d out=%s err=%s", code, out.String(), errOut.String())
	}
	if len(fake.pulled) != 1 || len(fake.upped) != 1 {
		t.Fatalf("expected pull=1 up=1, got pull=%d up=%d", len(fake.pulled), len(fake.upped))
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err != nil {
		t.Fatalf("compose.yaml missing: %v", err)
	}
	if !strings.Contains(out.String(), "15230") {
		t.Fatalf("expected port 15230 in output:\n%s", out.String())
	}

	// High-risk app without -y in non-interactive stdin must refuse with exit 1.
	origStdin := appStdin
	appStdin = strings.NewReader("")
	t.Cleanup(func() { appStdin = origStdin })
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "up", "dozzle", "--dir", filepath.Join(t.TempDir(), "doz"), "--no-port-check"}, &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "--accept-risks") {
		t.Fatalf("expected risk refusal exit 1, got code=%d err=%s", code, errOut.String())
	}

	// app down --remove-files
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "down", dir, "--remove-files"}, &out, &errOut)
	if code != 0 || len(fake.downed) != 1 {
		t.Fatalf("app down code=%d downed=%d err=%s", code, len(fake.downed), errOut.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); !os.IsNotExist(err) {
		t.Fatalf("compose.yaml should have been removed")
	}

	// 5) app list --categories and --arch filtering
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "list", "--categories"}, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "media") || !strings.Contains(out.String(), "影音") {
		t.Fatalf("app list --categories code=%d out=%s err=%s", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "list", "--arch", "arm64", "--search", "8mb-local", "--json"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("app list --arch arm64 code=%d err=%s", code, errOut.String())
	}
	listResp.Count = -1
	if err := json.Unmarshal(out.Bytes(), &listResp); err != nil || listResp.Count != 0 {
		t.Fatalf("expected 0 results for amd64-only app on arm64, got %s", out.String())
	}

	// 6) app info suggests closest ID on mismatch
	out.Reset()
	errOut.Reset()
	code = runCLI([]string{"app", "info", "code-server"}, &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "vscode") {
		t.Fatalf("expected vscode suggestion for code-server, got code=%d err=%s", code, errOut.String())
	}
}
