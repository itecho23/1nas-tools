package host

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"testing"
)

func createTempUnixSocket(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen unix %s: %v", path, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
}

func TestResolveDockerHostPrecedence(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://10.0.0.5:2375")
	if got := ResolveDockerHost("unix:///custom/docker.sock"); got != "unix:///custom/docker.sock" {
		t.Fatalf("explicit host lost: got %q", got)
	}
	if got := ResolveDockerHost(""); got != "tcp://10.0.0.5:2375" {
		t.Fatalf("DOCKER_HOST env lost: got %q", got)
	}
}

func TestResolveDockerHostContextAndSockets(t *testing.T) {
	// Keep paths short for macOS/Linux unix socket sun_path limit (104 bytes).
	base, err := os.MkdirTemp("/tmp", "1nas-sock-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	// 1) Active Docker CLI context (e.g. orbstack / colima / desktop-linux) wins when its socket exists.
	ctxSock := filepath.Join(base, "orb.sock")
	createTempUnixSocket(t, ctxSock)

	dockerDir := filepath.Join(base, ".docker")
	sum := sha256.Sum256([]byte("orbstack"))
	metaDir := filepath.Join(dockerDir, "contexts", "meta", hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dockerDir, "config.json"), []byte(`{"currentContext":"orbstack"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"Name":"orbstack","Endpoints":{"docker":{"Host":"unix://` + ctxSock + `"}}}`
	if err := os.WriteFile(filepath.Join(metaDir, "meta.json"), []byte(metaJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := resolveDockerHostWithEnv(base, ""); got != "unix://"+ctxSock {
		t.Fatalf("context host = %q, want unix://%s", got, ctxSock)
	}

	// 2) Candidate socket list includes macOS Docker Desktop, OrbStack, Colima, Rancher Desktop.
	cands := candidateDockerSockets("/Users/demo", "/run/user/1000")
	wantSubstrings := []string{
		"/var/run/docker.sock",
		".docker/run/docker.sock",
		".orbstack/run/docker.sock",
		".colima/default/docker.sock",
		".rd/docker.sock",
		"/run/user/1000/docker.sock",
	}
	for _, want := range wantSubstrings {
		found := false
		for _, c := range cands {
			if filepath.ToSlash(c) == want || filepath.ToSlash(c) == "/Users/demo/"+want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("candidateDockerSockets missing %q (got %v)", want, cands)
		}
	}
}
