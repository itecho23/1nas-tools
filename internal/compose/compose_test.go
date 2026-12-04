package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactorMasksSecrets(t *testing.T) {
	redactor := NewRedactor("known-secret-value")
	cases := []struct {
		name  string
		input string
		want  []string
		bad   []string
	}{
		{
			name:  "assignment",
			input: "starting PASSWORD=abc123 and API_KEY=xyz",
			want:  []string{"PASSWORD=***", "API_KEY=***"},
			bad:   []string{"abc123", "xyz"},
		},
		{
			name:  "url credentials",
			input: "connecting postgres://user:supersecret@db:5432/app",
			want:  []string{"postgres://***:***@db:5432/app"},
			bad:   []string{"supersecret"},
		},
		{
			name:  "known value",
			input: "config has known-secret-value inside",
			want:  []string{"config has *** inside"},
			bad:   []string{"known-secret-value"},
		},
		{
			name:  "bearer",
			input: "Authorization: Bearer abc.def.ghi",
			want:  []string{"Authorization: Bearer ***"},
			bad:   []string{"abc.def.ghi"},
		},
		{
			name:  "plain",
			input: "container started successfully",
			want:  []string{"container started successfully"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := redactor.Redact(test.input)
			for _, want := range test.want {
				if !strings.Contains(got, want) {
					t.Fatalf("Redact(%q) = %q, want substring %q", test.input, got, want)
				}
			}
			for _, bad := range test.bad {
				if strings.Contains(got, bad) {
					t.Fatalf("Redact(%q) leaked %q: %q", test.input, bad, got)
				}
			}
		})
	}
}

func TestSplitCommandLine(t *testing.T) {
	parts, err := splitCommandLine("docker compose --project-directory '/tmp/a b'")
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	want := []string{"docker", "compose", "--project-directory", "/tmp/a b"}
	if len(parts) != len(want) {
		t.Fatalf("parts = %#v", parts)
	}
	for index := range want {
		if parts[index] != want[index] {
			t.Fatalf("parts[%d] = %q, want %q", index, parts[index], want[index])
		}
	}
	if _, err := splitCommandLine("'unterminated"); err == nil {
		t.Fatal("expected quote error")
	}
}

func writeFakeCompose(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-compose.sh")
	if err := os.WriteFile(path, []byte(script), 0o750); err != nil {
		t.Fatalf("write fake compose: %v", err)
	}
	return path
}

func TestShellExecutorCommandAndLogging(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "compose.yaml"), []byte("services: {}\n"), 0o640); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	argsFile := filepath.Join(t.TempDir(), "args.txt")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + argsFile + "\"\necho 'PASSWORD=topsecret'\nexit 0\n"
	executor, err := NewShellExecutor(ShellOptions{Bin: writeFakeCompose(t, script)})
	if err != nil {
		t.Fatalf("NewShellExecutor: %v", err)
	}
	var logs []string
	executor.logf = func(level, line string) { logs = append(logs, line) }
	if err := executor.Pull(context.Background(), Project{Name: "testproj", Dir: projectDir}); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	raw, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	args := string(raw)
	for _, want := range []string{"--project-name", "testproj", "--file", "compose.yaml", "pull"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args %q missing %q", args, want)
		}
	}
	foundRedacted := false
	for _, line := range logs {
		if strings.Contains(line, "topsecret") {
			t.Fatalf("log leaked secret: %q", line)
		}
		if strings.Contains(line, "PASSWORD=***") {
			foundRedacted = true
		}
	}
	if !foundRedacted {
		t.Fatalf("expected redacted log line, got %+v", logs)
	}
}

func TestShellExecutorFailure(t *testing.T) {
	projectDir := t.TempDir()
	script := "#!/bin/sh\necho 'TOKEN=leaked-token'\necho 'boom' >&2\nexit 3\n"
	executor, err := NewShellExecutor(ShellOptions{Bin: writeFakeCompose(t, script)})
	if err != nil {
		t.Fatalf("NewShellExecutor: %v", err)
	}
	err = executor.Up(context.Background(), Project{Name: "testproj", Dir: projectDir})
	if err == nil {
		t.Fatal("expected compose error")
	}
	var composeErr *Error
	if !errors.As(err, &composeErr) {
		t.Fatalf("error type = %T", err)
	}
	if composeErr.Op != "up" {
		t.Fatalf("op = %q", composeErr.Op)
	}
	if strings.Contains(err.Error(), "leaked-token") {
		t.Fatalf("error leaked token: %v", err)
	}
	if !strings.Contains(err.Error(), "***") {
		t.Fatalf("error should contain redaction marker: %v", err)
	}
}

func TestEvaluateHealth(t *testing.T) {
	if err := evaluateHealth([]ServiceStatus{{Service: "app", State: "running", Health: "healthy"}}); err != nil {
		t.Fatalf("healthy: %v", err)
	}
	if err := evaluateHealth([]ServiceStatus{{Service: "app", State: "exited"}}); err == nil {
		t.Fatal("expected exited state error")
	}
	if err := evaluateHealth([]ServiceStatus{{Service: "app", State: "running", Health: "unhealthy"}}); err == nil {
		t.Fatal("expected unhealthy state error")
	}
}
