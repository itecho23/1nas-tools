package api

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// handleFallback serves the frontend for every path not claimed by the API.
// Existing files are served as-is; other extension-less paths get index.html
// so client-side routes such as /settings work on reload. /api/* and unknown
// files with an extension stay 404. Without a frontend (API-only build)
// every non-API path is a JSON 404.
func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	notFound := func() { writeError(w, http.StatusNotFound, CodeNotFound, "资源不存在", nil) }
	if strings.HasPrefix(r.URL.Path, "/api/") || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		notFound()
		return
	}
	if s.webFS == nil {
		notFound()
		return
	}
	clean := path.Clean("/" + r.URL.Path)
	if clean != "/" && !strings.Contains(clean, "/.") {
		if s.serveWebFile(w, r, clean) {
			return
		}
		if path.Ext(clean) != "" {
			notFound()
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if !s.serveWebFile(w, r, "/index.html") {
		notFound()
	}
}

// serveWebFile serves rel (an absolute URL path) from the frontend fs.FS. The
// path is cleaned and validated with fs.ValidPath so a request cannot escape
// the filesystem root. It reports whether a file was written.
func (s *Server) serveWebFile(w http.ResponseWriter, r *http.Request, rel string) bool {
	name := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if name == "" || !fs.ValidPath(name) {
		return false
	}
	info, err := fs.Stat(s.webFS, name)
	if err != nil || info.IsDir() {
		return false
	}
	file, err := s.webFS.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	switch {
	case strings.HasPrefix(name, "assets/"):
		// Vite content-hashes everything under assets/.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case name == "index.html":
		w.Header().Set("Cache-Control", "no-store")
	default:
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	if name == "manifest.webmanifest" {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	// Embedded files carry a zero ModTime, for which ServeContent omits
	// Last-Modified. Generic fs.FS files are not guaranteed to implement
	// io.Seeker, so fall back to a buffered reader when needed.
	modTime := info.ModTime().Truncate(time.Second)
	if seeker, ok := file.(io.ReadSeeker); ok {
		http.ServeContent(w, r, info.Name(), modTime, seeker)
		return true
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return false
	}
	http.ServeContent(w, r, info.Name(), modTime, bytes.NewReader(data))
	return true
}
