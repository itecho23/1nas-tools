package updates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog/signing"
)

const builtinDir = "../../catalog"

// publication is a fake gh-pages root served by httptest.
type publication struct {
	mu    sync.Mutex
	files map[string][]byte
	hits  map[string]int
	delay time.Duration
}

func (p *publication) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	data, ok := p.files[strings.TrimPrefix(r.URL.Path, "/")]
	p.hits[r.URL.Path]++
	delay := p.delay
	p.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write(data)
}

func copyCatalog(t *testing.T, version string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(builtinDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(builtinDir, path)
		if entry.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = version
	return dst
}

// publish builds a signed index + bundle for the catalog at dir.
func publish(t *testing.T, key signing.PrivateKey, dir, ver, minPanel string, bundle []byte) map[string][]byte {
	t.Helper()
	if bundle == nil {
		var err error
		bundle, err = signing.WriteBundle(dir, ver)
		if err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := catalog.LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(bundle)
	index := signing.Index{Schema: signing.Schema, Version: ver, PublishedAt: "2026-12-01T00:00:00Z", MinPanelVersion: minPanel,
		Bundle: signing.BundleRef{Path: "catalog-" + ver + ".tar.gz", Size: int64(len(bundle)), SHA256: hex.EncodeToString(sum[:])}}
	for _, app := range loaded.List() {
		index.Apps = append(index.Apps, signing.AppSummary{ID: app.ID, Name: app.Name, Version: app.Version, Category: app.Category})
	}
	body, _ := json.Marshal(index)
	sig, err := signing.Sign(body, key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		"catalog/stable/index.json":                 body,
		"catalog/stable/index.json.sig":             sig,
		"catalog/stable/catalog-" + ver + ".tar.gz": bundle,
	}
}

type fixture struct {
	key     signing.PrivateKey
	ring    signing.Keyring
	holder  *catalog.Holder
	builtin *catalog.Catalog
	dataDir string
	sources []string
	panel   string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	key, err := signing.GenerateKey("test-key")
	if err != nil {
		t.Fatal(err)
	}
	builtin, err := catalog.LoadDir(builtinDir)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{key: key, ring: signing.Keyring{"test-key": key.Key.Public().(ed25519.PublicKey)}, holder: catalog.NewHolder(builtin), builtin: builtin, dataDir: t.TempDir(), panel: "0.2.0"}
}

func (f *fixture) serve(t *testing.T, files map[string][]byte) (*publication, string) {
	t.Helper()
	pub := &publication{files: files, hits: map[string]int{}}
	server := httptest.NewServer(pub)
	t.Cleanup(server.Close)
	return pub, server.URL + "/"
}

func (f *fixture) updater(t *testing.T) *CatalogUpdater {
	t.Helper()
	u, err := NewCatalogUpdater(CatalogOptions{
		Holder: f.holder, Builtin: f.builtin, Dir: filepath.Join(f.dataDir, "catalog", "remote"), Keys: f.ring,
		PanelVersion: f.panel,
		Config: func(context.Context) Config {
			return Config{Enabled: true, Interval: time.Hour, Sources: f.sources}
		},
		Fetcher: Fetcher{Client: &http.Client{Timeout: 2 * time.Second}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestRefreshInstallsSignedCatalog(t *testing.T) {
	f := newFixture(t)
	dir := copyCatalog(t, "")
	_, url := f.serve(t, publish(t, f.key, dir, "2026.12.3", "0.2.0", nil))
	f.sources = []string{url}
	u := f.updater(t)
	status, err := u.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if status.LastResult != ResultUpdated || status.Source != "remote" || status.Version != "2026.12.3" || status.KeyID != "test-key" {
		t.Fatalf("status = %+v", status)
	}
	active := f.holder.Current()
	if active.Version != "2026.12.3" || !active.Signature.Verified || active.Count() != f.builtin.Count() {
		t.Fatalf("active catalog = %s %+v", active.Version, active.Signature)
	}
	// A second check finds nothing new.
	if status, err := u.Refresh(context.Background()); err != nil || status.LastResult != ResultCurrent {
		t.Fatalf("second refresh = %+v %v", status, err)
	}

	// After a restart the cached catalog is activated without network.
	restarted := &fixture{key: f.key, ring: f.ring, holder: catalog.NewHolder(f.builtin), builtin: f.builtin, dataDir: f.dataDir, panel: f.panel}
	if !restarted.updater(t).LoadCached() || restarted.holder.Current().Version != "2026.12.3" {
		t.Fatal("cached catalog not loaded after restart")
	}
	// A downgraded panel that is too old for the cached catalog ignores it.
	old := &fixture{key: f.key, ring: f.ring, holder: catalog.NewHolder(f.builtin), builtin: f.builtin, dataDir: f.dataDir, panel: "0.1.0"}
	if old.updater(t).LoadCached() {
		t.Fatal("panel older than minPanelVersion must not load the cached catalog")
	}
}

// TestLoadCachedRequiresNewerThanBuiltin verifies Requirement 2.4: a cached
// remote catalog is only activated when its version is strictly newer than the
// built-in catalog (a panel upgrade may ship a newer built-in catalog than the
// one downloaded by the previous install).
func TestLoadCachedRequiresNewerThanBuiltin(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.dataDir, "catalog", "remote")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	writeState := func(ver string) {
		t.Helper()
		body, err := json.Marshal(remoteState{
			Version: ver, KeyID: "test-key", SignedAt: "2026-12-01T00:00:00Z", Source: "test",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "current.json"), body, 0o640); err != nil {
			t.Fatal(err)
		}
	}

	for _, ver := range []string{"2026.11.9", f.builtin.Version} {
		writeState(ver)
		updater := f.updater(t)
		if updater.LoadCached() {
			t.Fatalf("cached catalog %s is not newer than builtin %s and must not activate", ver, f.builtin.Version)
		}
		if got := f.holder.Current().Version; got != f.builtin.Version {
			t.Fatalf("active catalog = %s, want builtin %s", got, f.builtin.Version)
		}
	}

	// A newer cached version is activated without network access.
	target := filepath.Join(dir, "2026.12.3")
	copyTree(t, copyCatalog(t, ""), target)
	if err := os.WriteFile(filepath.Join(target, "index.yaml"), []byte("version: \"2026.12.3\"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	writeState("2026.12.3")
	if !f.updater(t).LoadCached() {
		t.Fatal("newer cached catalog was not activated")
	}
	if got := f.holder.Current().Version; got != "2026.12.3" {
		t.Fatalf("active catalog = %s, want 2026.12.3", got)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o750)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o640)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRefreshRejectsBadInput(t *testing.T) {
	cases := []struct {
		name  string
		build func(t *testing.T, f *fixture) map[string][]byte
		want  string
	}{
		{"tampered index", func(t *testing.T, f *fixture) map[string][]byte {
			files := publish(t, f.key, copyCatalog(t, ""), "2026.12.3", "", nil)
			files["catalog/stable/index.json"] = bytes.Replace(files["catalog/stable/index.json"], []byte("2026.12.3"), []byte("2026.12.4"), 1)
			return files
		}, "签名校验失败"},
		{"unknown key", func(t *testing.T, f *fixture) map[string][]byte {
			other, _ := signing.GenerateKey("other-key")
			return publish(t, other, copyCatalog(t, ""), "2026.12.3", "", nil)
		}, "不认识的公钥"},
		{"tampered bundle", func(t *testing.T, f *fixture) map[string][]byte {
			files := publish(t, f.key, copyCatalog(t, ""), "2026.12.3", "", nil)
			bundle := files["catalog/stable/catalog-2026.12.3.tar.gz"]
			bundle[len(bundle)-1] ^= 0xff
			return files
		}, "sha256"},
		{"panel too old", func(t *testing.T, f *fixture) map[string][]byte {
			return publish(t, f.key, copyCatalog(t, ""), "2026.12.3", "9.0.0", nil)
		}, "需要面板 9.0.0"},
		{"path traversal in a signed bundle", func(t *testing.T, f *fixture) map[string][]byte {
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			tw := tar.NewWriter(gz)
			_ = tw.WriteHeader(&tar.Header{Name: "apps/../../../escape", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1})
			_, _ = tw.Write([]byte("x"))
			_ = tw.Close()
			_ = gz.Close()
			return publish(t, f.key, copyCatalog(t, ""), "2026.12.3", "", buf.Bytes())
		}, "越界"},
		{"broken app in a signed bundle", func(t *testing.T, f *fixture) map[string][]byte {
			dir := copyCatalog(t, "")
			files := publish(t, f.key, dir, "2026.12.3", "", nil)
			if err := os.WriteFile(filepath.Join(dir, "apps", "memos", "app.yaml"), []byte("id: memos\nbogus: 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			bundle, err := signing.WriteBundle(dir, "2026.12.3")
			if err != nil {
				t.Fatal(err)
			}
			// Re-sign the broken bundle with the index of the good catalog.
			var index signing.Index
			_ = json.Unmarshal(files["catalog/stable/index.json"], &index)
			sum := sha256.Sum256(bundle)
			index.Bundle.Size, index.Bundle.SHA256 = int64(len(bundle)), hex.EncodeToString(sum[:])
			body, _ := json.Marshal(index)
			sig, _ := signing.Sign(body, f.key)
			files["catalog/stable/index.json"], files["catalog/stable/index.json.sig"] = body, sig
			files["catalog/stable/catalog-2026.12.3.tar.gz"] = bundle
			return files
		}, "远程目录校验失败"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, url := f.serve(t, tc.build(t, f))
			f.sources = []string{url}
			u := f.updater(t)
			status, err := u.Refresh(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if status.LastResult != ResultFailed || status.LastError == "" {
				t.Fatalf("status = %+v", status)
			}
			if f.holder.Current() != f.builtin {
				t.Fatal("a failed refresh must keep the active catalog")
			}
			if entries, _ := os.ReadDir(filepath.Join(f.dataDir, "catalog", "remote")); len(entries) != 0 {
				t.Fatalf("nothing may be left on disk: %v", entries)
			}
			if _, err := os.Stat(filepath.Join(f.dataDir, "escape")); err == nil {
				t.Fatal("file escaped")
			}
		})
	}
}

func TestRefreshNeverRollsBack(t *testing.T) {
	f := newFixture(t)
	_, url := f.serve(t, publish(t, f.key, copyCatalog(t, ""), "2026.11.9", "", nil))
	f.sources = []string{url}
	status, err := f.updater(t).Refresh(context.Background())
	if err != nil || status.LastResult != ResultCurrent || f.holder.Current() != f.builtin {
		t.Fatalf("older catalog must be ignored: %+v %v", status, err)
	}
}

func TestRefreshFallsBackToNextSource(t *testing.T) {
	f := newFixture(t)
	slow, slowURL := f.serve(t, map[string][]byte{})
	slow.delay = 5 * time.Second // longer than the 2s client timeout
	_, missingURL := f.serve(t, map[string][]byte{})
	good, goodURL := f.serve(t, publish(t, f.key, copyCatalog(t, ""), "2026.12.3", "", nil))
	f.sources = []string{slowURL, missingURL, goodURL}
	status, err := f.updater(t).Refresh(context.Background())
	if err != nil || status.LastResult != ResultUpdated || status.LoadedFrom != goodURL {
		t.Fatalf("status = %+v, err = %v", status, err)
	}
	if len(status.Attempts) != 2 || !strings.Contains(status.Attempts[1].Error, "404") {
		t.Fatalf("attempts = %+v", status.Attempts)
	}
	if good.hits["/catalog/stable/catalog-2026.12.3.tar.gz"] != 1 {
		t.Fatalf("bundle hits = %v", good.hits)
	}
}

func TestRefreshWithoutKeysOrSources(t *testing.T) {
	f := newFixture(t)
	if _, err := f.updater(t).Refresh(context.Background()); err == nil || !strings.Contains(err.Error(), "没有配置更新源") {
		t.Fatalf("no sources: %v", err)
	}
	f.ring = signing.Keyring{}
	f.sources = []string{"http://127.0.0.1:1/"}
	if _, err := f.updater(t).Refresh(context.Background()); err == nil || !strings.Contains(err.Error(), "公钥") {
		t.Fatalf("no keys: %v", err)
	}
}

func TestFetcherLimits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
	}))
	defer server.Close()
	if _, err := (Fetcher{}).Get(context.Background(), server.URL, 1024); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("limit not enforced: %v", err)
	}
	if data, err := (Fetcher{}).Get(context.Background(), server.URL, 4096); err != nil || len(data) != 2048 {
		t.Fatalf("Get = %d %v", len(data), err)
	}
}
