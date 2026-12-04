package hostfs

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// BindMount describes one host directory bind-mounted into the panel container.
type BindMount struct {
	// Source is the absolute host path.
	Source string
	// Destination is the absolute container path.
	Destination string
	// RW reports whether the bind mount is writable inside the panel container.
	RW bool
}

// IsDockerSocketPath reports whether raw points at the host Docker daemon
// socket. Renderer only accepts it for apps declaring the docker_socket risk;
// preflight mount checks skip hostfs system-directory denial for it.
func IsDockerSocketPath(raw string) bool {
	cleaned := filepath.Clean(strings.TrimSpace(raw))
	return cleaned == "/var/run/docker.sock" || cleaned == "/run/docker.sock"
}

type normalizedMount struct {
	source      string
	destination string
	rw          bool
}

func normalizeBindMounts(mounts []BindMount, resolvedHostRoot string) []normalizedMount {
	if len(mounts) == 0 {
		return nil
	}
	out := make([]normalizedMount, 0, len(mounts))
	seen := map[string]bool{}
	for _, m := range mounts {
		src := strings.TrimSpace(m.Source)
		dst := strings.TrimSpace(m.Destination)
		if !filepath.IsAbs(src) || !filepath.IsAbs(dst) {
			continue
		}
		src = filepath.Clean(src)
		dst = filepath.Clean(dst)
		// Skip root mounts and the /host mirror itself; those are handled via
		// hostRoot fallback rather than as direct container mounts.
		if src == "/" || dst == "/" {
			continue
		}
		if resolvedHostRoot != "" && resolvedHostRoot != "/" && dst == resolvedHostRoot {
			continue
		}
		// Resolve destination symlinks when accessible so containment checks
		// compare canonical paths (e.g. /var -> /private/var on macOS tests).
		if resolved, err := filepath.EvalSymlinks(dst); err == nil {
			dst = resolved
		}
		key := src + "|" + dst
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, normalizedMount{
			source:      src,
			destination: dst,
			rw:          m.RW,
		})
	}
	// Prefer writable mounts over read-only mounts, then longest source prefix
	// so nested bind mounts win over parent mounts.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].rw != out[j].rw {
			return out[i].rw
		}
		return len(out[i].source) > len(out[j].source)
	})
	return out
}

// detectReadOnlyMount checks /proc/self/mountinfo to see whether path lives on
// a read-only mount inside the current mount namespace. Returns false on
// non-Linux platforms or when mountinfo cannot be read.
func detectReadOnlyMount(path string) bool {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	return isMountInfoReadOnly(string(data), path)
}

func isMountInfoReadOnly(content, target string) bool {
	clean := filepath.Clean(target)
	bestLen := -1
	bestRO := false
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := scanner.Text()
		// mountinfo format: id parent major:minor root mountPoint mountOpts ... - fstype source superOpts
		parts := strings.SplitN(line, " - ", 2)
		left := strings.Fields(parts[0])
		if len(left) < 6 {
			continue
		}
		mp := unescapeMountPath(left[4])
		if !pathWithin(clean, mp) {
			continue
		}
		if len(mp) >= bestLen {
			bestLen = len(mp)
			ro := hasMountOption(left[5], "ro")
			if !ro && len(parts) == 2 {
				right := strings.Fields(parts[1])
				if len(right) >= 3 && hasMountOption(right[2], "ro") {
					ro = true
				}
			}
			bestRO = ro
		}
	}
	return bestLen >= 0 && bestRO
}

// hostMountWritable inspects the real host mount table (<hostRoot>/proc/1/mounts,
// falling back to <hostRoot>/proc/mounts) to check whether hostPath's backing
// filesystem is mounted read-write on the host. When no mount table is
// available, known is false.
func hostMountWritable(hostRoot, hostPath string) (writable bool, known bool) {
	if hostRoot == "" {
		return false, false
	}
	var data []byte
	var err error
	if hostRoot != "/" {
		data, err = os.ReadFile(filepath.Join(hostRoot, "proc/1/mounts"))
	}
	if err != nil || len(data) == 0 {
		data, err = os.ReadFile(filepath.Join(hostRoot, "proc/mounts"))
	}
	if err != nil || len(data) == 0 {
		return false, false
	}
	return parseProcMountsWritable(string(data), hostPath)
}

func parseProcMountsWritable(content, hostPath string) (writable bool, known bool) {
	clean := filepath.Clean(hostPath)
	bestLen := -1
	bestWritable := false
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 {
			continue
		}
		target := filepath.Clean(unescapeMountPath(fields[1]))
		if !pathWithin(clean, target) {
			continue
		}
		if len(target) >= bestLen {
			bestLen = len(target)
			opts := fields[3]
			bestWritable = !hasMountOption(opts, "ro")
		}
	}
	if bestLen < 0 {
		return false, false
	}
	return bestWritable, true
}

func hasMountOption(options, name string) bool {
	for _, opt := range strings.Split(options, ",") {
		if strings.TrimSpace(opt) == name {
			return true
		}
	}
	return false
}

func unescapeMountPath(value string) string {
	replacer := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	return replacer.Replace(value)
}
