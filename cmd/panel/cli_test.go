package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func runCLIForTest(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = runCLI(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRunCLIVersion(t *testing.T) {
	original := version
	version = "9.9.9"
	t.Cleanup(func() { version = original })

	for _, arg := range []string{"--version", "-v", "version"} {
		t.Run(arg, func(t *testing.T) {
			code, stdout, stderr := runCLIForTest(arg)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0", code)
			}
			if stdout != "9.9.9\n" {
				t.Fatalf("stdout = %q, want %q", stdout, "9.9.9\n")
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
		})
	}
}

func TestRunCLIHelp(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		t.Run(arg, func(t *testing.T) {
			code, stdout, stderr := runCLIForTest(arg)
			if code != 0 {
				t.Fatalf("exit code = %d, want 0", code)
			}
			if !strings.Contains(stdout, "用法") || !strings.Contains(stdout, "1nas-tools") {
				t.Fatalf("stdout = %q, want usage text", stdout)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
		})
	}
}

func TestRunCLIUnknownCommand(t *testing.T) {
	for _, arg := range []string{"bogus", "--bogus", "-x", "-"} {
		t.Run(arg, func(t *testing.T) {
			code, stdout, stderr := runCLIForTest(arg)
			if code != 2 {
				t.Fatalf("exit code = %d, want 2", code)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, "用法") {
				t.Fatalf("stderr = %q, want usage text", stderr)
			}
		})
	}
}

func TestRunCLIServe(t *testing.T) {
	original := servePanel
	t.Cleanup(func() { servePanel = original })

	called := 0
	servePanel = func() error {
		called++
		return nil
	}

	for _, args := range [][]string{nil, {"serve"}} {
		called = 0
		code, stdout, stderr := runCLIForTest(args...)
		if code != 0 {
			t.Fatalf("%v: exit code = %d, want 0", args, code)
		}
		if called != 1 {
			t.Fatalf("%v: servePanel called %d times, want 1", args, called)
		}
		if stdout != "" || stderr != "" {
			t.Fatalf("%v: stdout = %q, stderr = %q, want both empty", args, stdout, stderr)
		}
	}
}

func TestRunCLIServeError(t *testing.T) {
	original := servePanel
	t.Cleanup(func() { servePanel = original })
	servePanel = func() error { return errors.New("boom") }

	code, stdout, stderr := runCLIForTest("serve")
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "boom") {
		t.Fatalf("stderr = %q, want the startup error", stderr)
	}
}

func TestRunCLIRejectsExtraArgs(t *testing.T) {
	original := servePanel
	t.Cleanup(func() { servePanel = original })
	servePanel = func() error {
		t.Fatal("servePanel must not be called for invalid arguments")
		return nil
	}

	for _, args := range [][]string{{"serve", "extra"}, {"version", "extra"}, {"help", "extra"}} {
		code, _, stderr := runCLIForTest(args...)
		if code != 2 {
			t.Fatalf("%v: exit code = %d, want 2", args, code)
		}
		if !strings.Contains(stderr, "用法") {
			t.Fatalf("%v: stderr = %q, want usage text", args, stderr)
		}
	}
}
