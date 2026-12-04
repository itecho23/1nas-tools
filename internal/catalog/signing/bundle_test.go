package signing

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteBundleExcludesGoSources verifies that the catalog bundler only packs
// index.yaml and apps/**, never Go sources such as the embed.go that sits next
// to the built-in catalog.
func TestWriteBundleExcludesGoSources(t *testing.T) {
	src := t.TempDir()
	writeFile := func(rel, data string) {
		t.Helper()
		path := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("index.yaml", "version: \"2026.12.0\"\n")
	writeFile("embed.go", "package catalogfs\n")
	writeFile("apps/demo/app.yaml", "id: demo\n")
	writeFile("apps/demo/compose.yaml.tmpl", "services: {}\n")
	// A stray Go file inside a package must be skipped as well.
	writeFile("apps/demo/helper.go", "package demo\n")

	data, err := WriteBundle(src, "2026.12.3")
	if err != nil {
		t.Fatalf("WriteBundle: %v", err)
	}

	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	tr := tar.NewReader(gz)
	var names []string
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		names = append(names, header.Name)
		if strings.HasSuffix(header.Name, ".go") {
			t.Errorf("bundle contains Go source %q", header.Name)
		}
		if header.Name != "index.yaml" && header.Name != "apps" && header.Name != "apps/" &&
			!strings.HasPrefix(header.Name, "apps/") {
			t.Errorf("bundle contains unexpected entry %q", header.Name)
		}
	}
	for _, want := range []string{"index.yaml", "apps/demo/app.yaml", "apps/demo/compose.yaml.tmpl"} {
		found := false
		for _, name := range names {
			if name == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("bundle misses %q; entries: %v", want, names)
		}
	}
	if strings.Contains(string(data), "embed.go") {
		t.Error("bundle bytes mention embed.go")
	}

	// The bundle must also extract cleanly (ExtractBundle rejects anything
	// outside index.yaml and apps/).
	if err := ExtractBundle(data, filepath.Join(t.TempDir(), "out")); err != nil {
		t.Fatalf("ExtractBundle: %v", err)
	}
}
