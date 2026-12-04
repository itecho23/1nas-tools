// Package mirror probes Docker Hub registry mirrors so image pulls can fall
// back to a reachable one when Docker Hub itself is blocked or rate limited.
//
// A mirror counts as available when GET /v2/ answers 200 or 401 (the registry
// API is there, anonymous pulls get a token). Results are cached for TTL and
// ranked by latency; a mirror that fails during a pull is demoted until the
// next probe.
package mirror

import (
	"context"
	"crypto/tls"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultHosts are the candidate Docker Hub mirrors: the list maintained by
// xiaoyaDev/xiaoya-alist plus the Tencent Cloud (in-cloud only) and DaoCloud
// mirrors. Order does not matter; probing ranks them.
var DefaultHosts = []string{
	"mirror.ccs.tencentyun.com",
	"docker.m.daocloud.io",
	"docker.1ms.run",
	"hub.rat.dev",
	"dockerhub.ggbox.us.kg",
	"docker.fxxk.dedyn.io",
	"docker.jsdelivr.fyi",
	"dockerhub.anzu.vip",
	"freeno.xyz",
	"docker.anyhub.us.kg",
	"dockerhub.icu",
	"dk.nastool.de",
	"func.ink",
	"proxy.1panel.live",
	"docker-0.unsee.tech",
	"docker.zhai.cm",
	"a.ussh.net",
	"lispy.org",
	"docker.kejilion.pro",
}

// DirectHost is Docker Hub's registry endpoint.
const DirectHost = "registry-1.docker.io"

// EnvHosts overrides the candidate list (comma or space separated hosts).
const EnvHosts = "PANEL_REGISTRY_MIRRORS"

// HostsFromEnv returns the hosts from PANEL_REGISTRY_MIRRORS, or DefaultHosts.
func HostsFromEnv() []string {
	raw := strings.TrimSpace(os.Getenv(EnvHosts))
	if raw == "" {
		return append([]string(nil), DefaultHosts...)
	}
	var hosts []string
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		if host := normalizeHost(field); host != "" {
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		return append([]string(nil), DefaultHosts...)
	}
	return hosts
}

func normalizeHost(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "https://")
	value = strings.TrimPrefix(value, "http://")
	return strings.TrimRight(value, "/")
}

// Result is the probe outcome for one host.
type Result struct {
	Host      string    `json:"host"`
	Available bool      `json:"available"`
	Status    int       `json:"status,omitempty"`
	LatencyMs int64     `json:"latencyMs"`
	Error     string    `json:"error,omitempty"`
	Failed    bool      `json:"failed,omitempty"` // demoted after a failed pull
	CheckedAt time.Time `json:"checkedAt"`
}

// Snapshot is the latest probe of Docker Hub and every mirror. Mirrors are
// ordered best first: available ones by latency, then unavailable ones.
type Snapshot struct {
	Direct    Result    `json:"direct"`
	Mirrors   []Result  `json:"mirrors"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Options configures a Prober.
type Options struct {
	Hosts   []string
	Timeout time.Duration // per host; default 6s
	TTL     time.Duration // cache lifetime; default 10m
	// Client and Scheme are for tests (httptest TLS servers).
	Client *http.Client
	Scheme string
	// DirectHost overrides registry-1.docker.io (tests).
	DirectHost string
}

// Prober probes and ranks mirrors. It is safe for concurrent use.
type Prober struct {
	hosts   []string
	direct  string
	timeout time.Duration
	ttl     time.Duration
	client  *http.Client
	scheme  string

	mu       sync.Mutex
	snapshot Snapshot
	probing  chan struct{} // non-nil while a probe runs
}

// NewProber builds a prober.
func NewProber(opts Options) *Prober {
	hosts := opts.Hosts
	if len(hosts) == 0 {
		hosts = DefaultHosts
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				TLSHandshakeTimeout: timeout,
				TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
				MaxIdleConnsPerHost: 2,
			},
			// A 30x on /v2/ still proves a registry front door answered.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	scheme := opts.Scheme
	if scheme == "" {
		scheme = "https"
	}
	direct := opts.DirectHost
	if direct == "" {
		direct = DirectHost
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(hosts))
	for _, h := range hosts {
		h = normalizeHost(h)
		if h != "" && !seen[h] {
			seen[h] = true
			clean = append(clean, h)
		}
	}
	return &Prober{hosts: clean, direct: direct, timeout: timeout, ttl: ttl, client: client, scheme: scheme}
}

// Snapshot returns the cached probe result without probing.
func (p *Prober) Snapshot() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return cloneSnapshot(p.snapshot)
}

// Fresh returns the cached snapshot, probing first when it is older than TTL.
func (p *Prober) Fresh(ctx context.Context) Snapshot {
	p.mu.Lock()
	stale := p.snapshot.CheckedAt.IsZero() || time.Since(p.snapshot.CheckedAt) > p.ttl
	p.mu.Unlock()
	if stale {
		return p.Probe(ctx)
	}
	return p.Snapshot()
}

// Probe tests Docker Hub and every mirror concurrently and caches the result.
// Concurrent callers share one probe.
func (p *Prober) Probe(ctx context.Context) Snapshot {
	p.mu.Lock()
	if wait := p.probing; wait != nil {
		p.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
		}
		return p.Snapshot()
	}
	done := make(chan struct{})
	p.probing = done
	p.mu.Unlock()

	results := make([]Result, len(p.hosts))
	var direct Result
	var wg sync.WaitGroup
	for i, host := range p.hosts {
		wg.Add(1)
		go func(i int, host string) {
			defer wg.Done()
			results[i] = p.check(ctx, host)
		}(i, host)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		direct = p.check(ctx, p.direct)
	}()
	wg.Wait()
	rank(results)

	snap := Snapshot{Direct: direct, Mirrors: results, CheckedAt: time.Now().UTC()}
	p.mu.Lock()
	p.snapshot = snap
	p.probing = nil
	p.mu.Unlock()
	close(done)
	return cloneSnapshot(snap)
}

func (p *Prober) check(ctx context.Context, host string) Result {
	result := Result{Host: host, CheckedAt: time.Now().UTC()}
	reqCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.scheme+"://"+host+"/v2/", nil)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	start := time.Now()
	resp, err := p.client.Do(req)
	result.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		result.Error = shortError(err)
		return result
	}
	_ = resp.Body.Close()
	result.Status = resp.StatusCode
	switch {
	case resp.StatusCode == http.StatusOK, resp.StatusCode == http.StatusUnauthorized:
		result.Available = true
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		// Some mirrors redirect /v2/ to a landing page; pulls still work.
		result.Available = true
	default:
		result.Error = http.StatusText(resp.StatusCode)
	}
	return result
}

func shortError(err error) string {
	msg := err.Error()
	for _, marker := range []string{"i/o timeout", "context deadline exceeded", "connection refused", "connection reset", "no such host", "certificate", "EOF", "Client.Timeout"} {
		if strings.Contains(msg, marker) {
			return marker
		}
	}
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return msg
}

func rank(results []Result) {
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.Available != b.Available {
			return a.Available
		}
		if a.Available {
			return a.LatencyMs < b.LatencyMs
		}
		return false
	})
}

// DirectReachable reports whether Docker Hub answered the last probe.
func (p *Prober) DirectReachable(ctx context.Context) bool {
	return p.Fresh(ctx).Direct.Available
}

// Ranked returns available mirror hosts, best first, with demoted ones last.
func (p *Prober) Ranked(ctx context.Context) []string {
	snap := p.Fresh(ctx)
	var good, demoted []string
	for _, r := range snap.Mirrors {
		if !r.Available {
			continue
		}
		if r.Failed {
			demoted = append(demoted, r.Host)
		} else {
			good = append(good, r.Host)
		}
	}
	return append(good, demoted...)
}

// MarkFailed demotes host until the next probe (a pull through it failed).
func (p *Prober) MarkFailed(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.snapshot.Mirrors {
		if p.snapshot.Mirrors[i].Host == host {
			p.snapshot.Mirrors[i].Failed = true
		}
	}
}

func cloneSnapshot(s Snapshot) Snapshot {
	s.Mirrors = append([]Result(nil), s.Mirrors...)
	if s.Mirrors == nil {
		s.Mirrors = []Result{}
	}
	return s
}
