package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/itecho23/1nas-tools/internal/installmode"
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

	resolved := ""
	viaDirectMount := false
	directMountRW := false
	if s.installDetection.Mode == installmode.ModeDocker {
		if path, base, rw, ok := s.resolveDockerBrowseMount(r.Context(), logical); ok {
			eval, err := filepath.EvalSymlinks(path)
			if err != nil {
				writeError(w, http.StatusNotFound, CodeNotFound, "目录不存在", map[string]any{"path": logical})
				return
			}
			if baseResolved, err := filepath.EvalSymlinks(base); err == nil && !pathWithin(eval, baseResolved) {
				writeError(w, http.StatusBadRequest, CodeInvalidRequest, "目录超出宿主范围", nil)
				return
			}
			resolved = eval
			viaDirectMount = true
			directMountRW = rw
		}
	}

	if !viaDirectMount {
		mounted := filepath.Join(hostRoot, strings.TrimPrefix(logical, "/"))
		// Symlinks must not lead the picker outside the host root.
		eval, err := filepath.EvalSymlinks(mounted)
		if err != nil {
			if s.installDetection.Mode == installmode.ModeDocker {
				if entries := s.virtualMountBrowseEntries(r.Context(), logical); len(entries) > 0 {
					resp := setupBrowseResponse{Path: logical, Writable: false, Entries: entries}
					if logical != "/" {
						resp.Parent = filepath.Dir(logical)
					}
					writeJSON(w, http.StatusOK, resp)
					return
				}
			}
			writeError(w, http.StatusNotFound, CodeNotFound, "目录不存在", map[string]any{"path": logical})
			return
		}
		if rootResolved, err := filepath.EvalSymlinks(hostRoot); err == nil && !pathWithin(eval, rootResolved) {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "目录超出宿主范围", nil)
			return
		}
		resolved = eval
	}

	dir, err := os.ReadDir(resolved)
	if err != nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "无法读取目录", map[string]any{"path": logical})
		return
	}

	writable := syscall.Access(resolved, 0x2) == nil
	if viaDirectMount {
		writable = directMountRW && writable
	} else if !writable && s.installDetection.Mode == installmode.ModeDocker && logical != "/" {
		if fs, fsErr := s.newHostFS(r.Context(), ""); fsErr == nil {
			if info, checkErr := fs.Check(logical); checkErr == nil {
				writable = info.Writable
			}
		}
	}

	response := setupBrowseResponse{
		Path:     logical,
		Writable: writable,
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

func (s *Server) resolveDockerBrowseMount(ctx context.Context, logical string) (containerPath, baseDest string, rw, ok bool) {
	self := s.currentSelf(ctx)
	mapper := installmode.NewPathMapper(s.installDetection, s.cfg.HostRoot, s.cfg.DataDir, self)
	hostDataDir := mapper.ToHost(s.cfg.DataDir)
	if hostDataDir == "" {
		hostDataDir = s.cfg.DataDir
	}
	bestLen := -1
	for _, m := range collectContainerBindMounts(self, s.cfg.DataDir, hostDataDir) {
		if m.Source == "/" || m.Destination == "/" {
			continue
		}
		if s.cfg.HostRoot != "" && s.cfg.HostRoot != "/" && filepath.Clean(m.Destination) == filepath.Clean(s.cfg.HostRoot) {
			continue
		}
		if pathWithin(logical, m.Source) && (len(m.Source) > bestLen || (len(m.Source) == bestLen && m.RW && !rw)) {
			rel, err := filepath.Rel(m.Source, logical)
			if err != nil {
				continue
			}
			target := m.Destination
			if rel != "." {
				target = filepath.Join(m.Destination, rel)
			}
			bestLen = len(m.Source)
			containerPath = target
			baseDest = m.Destination
			rw = m.RW
			ok = true
		}
	}
	return containerPath, baseDest, rw, ok
}

// virtualMountBrowseEntries synthesizes intermediate directories leading to the
// panel container's bind mounts when /host is not mounted in Docker mode.
func (s *Server) virtualMountBrowseEntries(ctx context.Context, logical string) []setupBrowseEntry {
	self := s.currentSelf(ctx)
	mapper := installmode.NewPathMapper(s.installDetection, s.cfg.HostRoot, s.cfg.DataDir, self)
	hostDataDir := mapper.ToHost(s.cfg.DataDir)
	if hostDataDir == "" {
		hostDataDir = s.cfg.DataDir
	}
	prefix := logical
	if prefix != "/" {
		prefix += "/"
	}
	seen := map[string]bool{}
	var entries []setupBrowseEntry
	for _, m := range collectContainerBindMounts(self, s.cfg.DataDir, hostDataDir) {
		if m.Source == "/" || m.Destination == "/" {
			continue
		}
		if s.cfg.HostRoot != "" && s.cfg.HostRoot != "/" && filepath.Clean(m.Destination) == filepath.Clean(s.cfg.HostRoot) {
			continue
		}
		if !strings.HasPrefix(m.Source, prefix) || m.Source == logical {
			continue
		}
		rest := strings.TrimPrefix(m.Source, prefix)
		seg := strings.SplitN(rest, "/", 2)[0]
		if seg == "" || seen[seg] {
			continue
		}
		child := filepath.Join(logical, seg)
		if hiddenBrowsePath(child) {
			continue
		}
		seen[seg] = true
		entries = append(entries, setupBrowseEntry{Name: seg, Path: child})
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries
}
