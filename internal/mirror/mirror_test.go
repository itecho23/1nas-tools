package mirror

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProbeRanksAvailableByLatency(t *testing.T) {
	routes := map[string]func(http.ResponseWriter){
		"slow.test": func(w http.ResponseWriter) { time.Sleep(60 * time.Millisecond); w.WriteHeader(401) },
		"fast.test": func(w http.ResponseWriter) { w.WriteHeader(200) },
		"bad.test":  func(w http.ResponseWriter) { w.WriteHeader(525) },
		"hub.test":  func(w http.ResponseWriter) { time.Sleep(200 * time.Millisecond) },
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/" {
			t.Errorf("path = %s", r.URL.Path)
		}
		routes[strings.Split(r.Host, ":")[0]](w)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}}}
	p := NewProber(Options{
		Hosts:      []string{"slow.test", "bad.test", "fast.test", "https://fast.test/"},
		Client:     client,
		Scheme:     "http",
		DirectHost: "hub.test",
		Timeout:    100 * time.Millisecond,
	})
	snap := p.Probe(context.Background())
	if len(snap.Mirrors) != 3 {
		t.Fatalf("hosts not deduplicated: %+v", snap.Mirrors)
	}
	if snap.Mirrors[0].Host != "fast.test" || snap.Mirrors[1].Host != "slow.test" || snap.Mirrors[2].Available {
		t.Fatalf("ranking = %+v", snap.Mirrors)
	}
	if snap.Direct.Available {
		t.Fatalf("timed-out Docker Hub must be unavailable: %+v", snap.Direct)
	}
	if got := p.Ranked(context.Background()); len(got) != 2 || got[0] != "fast.test" {
		t.Fatalf("ranked = %v", got)
	}
	p.MarkFailed("fast.test")
	if got := p.Ranked(context.Background()); got[0] != "slow.test" || got[1] != "fast.test" {
		t.Fatalf("failed mirror must be demoted: %v", got)
	}
}

func TestHostsFromEnv(t *testing.T) {
	t.Setenv(EnvHosts, "https://a.example/, b.example  c.example")
	if got := HostsFromEnv(); strings.Join(got, ",") != "a.example,b.example,c.example" {
		t.Fatalf("hosts = %v", got)
	}
	t.Setenv(EnvHosts, "")
	if got := HostsFromEnv(); len(got) != len(DefaultHosts) {
		t.Fatalf("default hosts = %d", len(got))
	}
}
