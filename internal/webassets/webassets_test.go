package webassets

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestPickPrefersBuiltDist(t *testing.T) {
	root := fstest.MapFS{
		"dist/.gitkeep":      {},
		"dist/index.html":    {Data: []byte("<!doctype html>built")},
		"dist/assets/app.js": {Data: []byte("console.log(1)")},
	}
	fsys, ok := pick(root)
	if !ok {
		t.Fatal("pick() ok = false, want true when dist/index.html exists")
	}
	data, err := fs.ReadFile(fsys, "index.html")
	if err != nil || string(data) != "<!doctype html>built" {
		t.Fatalf("index.html = %q, %v", data, err)
	}
}

func TestPickWithoutBuild(t *testing.T) {
	if fsys, ok := pick(fstest.MapFS{"dist/.gitkeep": {}}); ok || fsys != nil {
		t.Fatalf("pick() = %v, %v; want nil, false without a build", fsys, ok)
	}
}
