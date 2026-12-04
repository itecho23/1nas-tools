package main

import (
	"strings"
	"testing"
)

func TestSelfUpdateRejectsMissingFlags(t *testing.T) {
	cases := [][]string{
		{"self-update"},
		{"self-update", "--mode", "native", "--target", "0.2.0"},
		{"self-update", "--mode", "native", "--state", "/tmp/current.json"},
		{"self-update", "--mode", "bogus", "--target", "0.2.0", "--state", "/tmp/current.json"},
	}
	for _, args := range cases {
		code, stdout, stderr := runCLIForTest(args...)
		if code != 2 {
			t.Fatalf("%v: exit code = %d, want 2", args, code)
		}
		if stdout != "" {
			t.Fatalf("%v: stdout = %q, want empty", args, stdout)
		}
		if stderr == "" {
			t.Fatalf("%v: stderr is empty", args)
		}
	}
}

func TestSelfUpdateDockerRequiresContainer(t *testing.T) {
	code, stdout, stderr := runCLIForTest(
		"self-update", "--mode", "docker",
		"--target", "0.2.0", "--state", "/tmp/current.json",
	)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "--container") {
		t.Fatalf("stderr = %q, want the missing --container message", stderr)
	}
}
