package compose

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseHubRef(t *testing.T) {
	cases := map[string]string{
		"nginx":                              "library/nginx:latest",
		"nginx:1.25":                         "library/nginx:1.25",
		"adguard/adguardhome:v0.107.52":      "adguard/adguardhome:v0.107.52",
		"docker.io/library/redis:7":          "library/redis:7",
		"index.docker.io/foo/bar":            "foo/bar:latest",
		"foo/bar@sha256:abc":                 "foo/bar@sha256:abc",
		"localhost:5000/x":                   "",
		"ghcr.io/home-assistant/home:stable": "",
		"lscr.io/linuxserver/jellyfin":       "",
	}
	for in, want := range cases {
		ref, ok := ParseHubRef(in)
		if want == "" {
			if ok {
				t.Errorf("%s: want non-hub, got %+v", in, ref)
			}
			continue
		}
		if !ok || ref.Path() != want {
			t.Errorf("%s: got %q %v, want %q", in, ref.Path(), ok, want)
		}
	}
}

type fakeMirrors struct {
	direct bool
	ranked []string
	failed []string
}

func (f *fakeMirrors) DirectReachable(context.Context) bool { return f.direct }
func (f *fakeMirrors) Ranked(context.Context) []string      { return f.ranked }
func (f *fakeMirrors) MarkFailed(h string)                  { f.failed = append(f.failed, h) }

type fakeRunner struct {
	images []string
	fail   map[string]bool // "pull <ref>" that fail
	calls  []string
}

func (f *fakeRunner) Images(context.Context, Project) ([]string, error) { return f.images, nil }
func (f *fakeRunner) Docker(_ context.Context, args ...string) (string, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if f.fail[call] {
		return "", errors.New("dial tcp: i/o timeout")
	}
	return "", nil
}
func (f *fakeRunner) Log(string, string) {}

type fakeExec struct {
	Executor
	pullErr error
	pulls   int
}

func (f *fakeExec) Pull(context.Context, Project) error { f.pulls++; return f.pullErr }

func TestMirrorFallbackWhenHubUnreachable(t *testing.T) {
	inner := &fakeExec{}
	runner := &fakeRunner{
		images: []string{"adguard/adguardhome:v0.107.52", "ghcr.io/x/y:1"},
		fail:   map[string]bool{"pull bad.mirror/adguard/adguardhome:v0.107.52": true},
	}
	mirrors := &fakeMirrors{ranked: []string{"bad.mirror", "good.mirror"}}
	exec := WithMirrorFallback(inner, runner, mirrors)
	if err := exec.Pull(context.Background(), Project{Name: "p", Dir: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	if inner.pulls != 0 {
		t.Fatal("compose pull must be skipped when Docker Hub is unreachable")
	}
	want := []string{
		"pull bad.mirror/adguard/adguardhome:v0.107.52",
		"pull good.mirror/adguard/adguardhome:v0.107.52",
		"tag good.mirror/adguard/adguardhome:v0.107.52 adguard/adguardhome:v0.107.52",
		"rmi good.mirror/adguard/adguardhome:v0.107.52",
		"pull ghcr.io/x/y:1",
	}
	if strings.Join(runner.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s", strings.Join(runner.calls, "\n"))
	}
	if len(mirrors.failed) != 1 || mirrors.failed[0] != "bad.mirror" {
		t.Fatalf("failed = %v", mirrors.failed)
	}
}

func TestMirrorFallbackAfterNetworkError(t *testing.T) {
	inner := &fakeExec{pullErr: &Error{Op: "pull", Message: "退出码 1", Output: `Head "https://registry-1.docker.io/v2/...": dial tcp 75.126.33.156:443: i/o timeout`}}
	runner := &fakeRunner{images: []string{"nginx:1.25"}}
	exec := WithMirrorFallback(inner, runner, &fakeMirrors{direct: true, ranked: []string{"m.test"}})
	if err := exec.Pull(context.Background(), Project{}); err != nil {
		t.Fatal(err)
	}
	if inner.pulls != 1 || runner.calls[0] != "pull m.test/library/nginx:1.25" {
		t.Fatalf("pulls=%d calls=%v", inner.pulls, runner.calls)
	}
}

func TestMirrorFallbackKeepsNonNetworkErrors(t *testing.T) {
	inner := &fakeExec{pullErr: &Error{Op: "pull", Message: "退出码 1", Output: "manifest unknown: manifest unknown"}}
	runner := &fakeRunner{images: []string{"nginx:nope"}}
	exec := WithMirrorFallback(inner, runner, &fakeMirrors{direct: true, ranked: []string{"m.test"}})
	if err := exec.Pull(context.Background(), Project{}); err == nil || len(runner.calls) != 0 {
		t.Fatalf("err=%v calls=%v", err, runner.calls)
	}
}

func TestMirrorFallbackNoMirrors(t *testing.T) {
	runner := &fakeRunner{images: []string{"nginx"}}
	err := WithMirrorFallback(&fakeExec{}, runner, &fakeMirrors{}).Pull(context.Background(), Project{})
	if err == nil || !strings.Contains(err.Error(), "没有可用的镜像加速") {
		t.Fatalf("err = %v", err)
	}
}
