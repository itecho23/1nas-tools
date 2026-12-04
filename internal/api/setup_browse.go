package api

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// setupBrowseResponse lists the sub-directories of one host path so the setup
// assistant can offer a folder picker. It is read-only: folders the user
// "creates" in the picker stay virtual until POST /setup creates them.
type setupBrowseResponse struct {
	Path     string             `json:"path"`
	Parent   string             `json:"parent,omitempty"`
	Writable bool               `json:"writable"`
	Entries  []setupBrowseEntry `json:"entries"`
	// Truncated is true when the directory had more entries than were returned.
	Truncated bool `json:"truncated,omitempty"`
}

type setupBrowseEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

const maxBrowseEntries = 500

// hiddenBrowseRoots are system trees the picker never lists.
var hiddenBrowseRoots = []string{"/proc", "/sys", "/dev", "/boot", "/run", "/var/run", "/etc", "/bin", "/sbin", "/lib", "/lib64", "/usr", "/snap", "/var/lib/docker", "/var/lib/containerd", "/efi", "/lost+found"}

func hiddenBrowsePath(path string) bool {
	for _, root := range hiddenBrowseRoots {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}
	return false
}

func (s *Server) handleSetupBrowse(w http.ResponseWriter, r *http.Request) {
	if s.initialized.Load() {
		writeError(w, http.StatusConflict, CodeAlreadyInitialized, "管理器已经完成初始化", nil)
		return
	}
	s.browseHostDir(w, r)
}

// handleHostBrowse is the logged-in variant used to pick mount directories.
func (s *Server) handleHostBrowse(w http.ResponseWriter, r *http.Request) {
	s.browseHostDir(w, r)
}

func (s *Server) browseHostDir(w http.ResponseWriter, r *http.Request) {
	logical := strings.TrimSpace(r.URL.Query().Get("path"))
	if logical == "" {
		logical = "/"
	}
	if !filepath.IsAbs(logical) || strings.Contains(logical, "..") {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "path 必须是不含 .. 的绝对路径", nil)
		return
	}
	logical = filepath.Clean(logical)
	if hiddenBrowsePath(logical) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "不能浏览系统目录", nil)
		return
	}

	hostRoot := s.cfg.HostRoot
	if hostRoot == "" {
		hostRoot = "/"
	}
	mounted := filepath.Join(hostRoot, strings.TrimPrefix(logical, "/"))
	// Symlinks must not lead the picker outside the host root.
	resolved, err := filepath.EvalSymlinks(mounted)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "目录不存在", map[string]any{"path": logical})
		return
	}
	if rootResolved, err := filepath.EvalSymlinks(hostRoot); err == nil && !pathWithin(resolved, rootResolved) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "目录超出宿主范围", nil)
		return
	}
	dir, err := os.ReadDir(resolved)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "无法读取目录", map[string]any{"path": logical})
		return
	}

	response := setupBrowseResponse{
		Path:     logical,
		Writable: syscall.Access(resolved, 0x2) == nil,
		Entries:  []setupBrowseEntry{},
	}
	if logical != "/" {
		response.Parent = filepath.Dir(logical)
	}
	for _, entry := range dir {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") || strings.HasPrefix(name, "#") {
			continue
		}
		child := filepath.Join(logical, name)
		if hiddenBrowsePath(child) {
			continue
		}
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(filepath.Join(resolved, name)); err == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		if len(response.Entries) >= maxBrowseEntries {
			response.Truncated = true
			break
		}
		response.Entries = append(response.Entries, setupBrowseEntry{Name: name, Path: child})
	}
	sort.Slice(response.Entries, func(i, j int) bool {
		return strings.ToLower(response.Entries[i].Name) < strings.ToLower(response.Entries[j].Name)
	})
	writeJSON(w, http.StatusOK, response)
}
