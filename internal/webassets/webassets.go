// Package webassets embeds the built web frontend.
package webassets

import (
	"embed"
	"io/fs"
)

// files holds dist/ (copied from web/dist by build.sh or make web-embed; only
// .gitkeep when the frontend has not been built).
//
//go:embed all:dist
var files embed.FS

// FS returns the embedded frontend and whether one was built in. Without a
// build (no dist/index.html) it returns nil, false and the panel serves only
// the API.
func FS() (fsys fs.FS, ok bool) {
	return pick(files)
}

func pick(root fs.FS) (fs.FS, bool) {
	dist, err := fs.Sub(root, "dist")
	if err != nil {
		return nil, false
	}
	if info, err := fs.Stat(dist, "index.html"); err != nil || info.IsDir() {
		return nil, false
	}
	return dist, true
}
