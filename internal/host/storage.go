package host

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

// StorageVolume is a host filesystem that can hold application data and
// backups. Path is the host path shown to users; free/total come from statfs
// on the panel-visible path.
type StorageVolume struct {
	Path       string `json:"path"`
	Source     string `json:"source,omitempty"`
	FSType     string `json:"fstype"`
	TotalBytes uint64 `json:"totalBytes"`
	FreeBytes  uint64 `json:"freeBytes"`
	// Writable reports whether the panel process can create directories here.
	// Docker deployments mount the host read-only, so volumes outside the
	// data directory usually need an extra bind mount first.
	Writable bool `json:"writable"`
	// Preferred marks NAS storage pools (e.g. /volume1, /mnt/user) as opposed
	// to generic mounts.
	Preferred bool `json:"preferred"`
}

// minVolumeBytes skips boot partitions and other tiny filesystems.
const minVolumeBytes = 1 << 30

// skippedVolumePrefixes are host paths that never make sense as storage for
// application data.
var skippedVolumePrefixes = []string{
	"/boot", "/etc", "/proc", "/sys", "/dev", "/run", "/var/run", "/var/lib/docker",
	"/var/lib/containerd", "/snap", "/tmp", "/usr", "/opt", "/lib", "/bin", "/sbin", "/efi",
	"/System/Volumes",
}

// preferredVolume matches common NAS storage pool and macOS external volume mount points.
var preferredVolume = regexp.MustCompile(`^/(volume\d+|vol\d+|Volumes/[^/]+|mnt/user|mnt/[A-Za-z0-9_.-]+|share/[A-Za-z0-9_.-]+|srv/dev-disk-[^/]+)$`)

// StorageVolumes lists host filesystems suitable for application data, NAS
// pools first and then by free space. It is best effort and returns an empty
// slice when the host mount table cannot be read.
func StorageVolumes(hostRoot string) []StorageVolume {
	if hostRoot == "" {
		return []StorageVolume{}
	}
	mounts := hostMounts(hostRoot)
	volumes := make([]StorageVolume, 0, len(mounts))
	seen := map[string]bool{}
	seenDevice := map[string]bool{}
	for _, mount := range mounts {
		path := filepath.Clean(mount.Target)
		if seen[path] || skipVolume(path, mount.FSType) {
			continue
		}
		visible := visiblePath(hostRoot, path)
		info, err := statDisk(visible)
		if err != nil || info.TotalBytes < minVolumeBytes {
			continue
		}
		seen[path] = true
		volumes = append(volumes, StorageVolume{
			Path:       path,
			Source:     mount.Source,
			FSType:     mount.FSType,
			TotalBytes: info.TotalBytes,
			FreeBytes:  info.FreeBytes,
			Writable:   writable(visible),
			Preferred:  preferredVolume.MatchString(path),
		})
	}
	sort.SliceStable(volumes, func(i, j int) bool {
		if volumes[i].Preferred != volumes[j].Preferred {
			return volumes[i].Preferred
		}
		if (volumes[i].Path == "/") != (volumes[j].Path == "/") {
			return volumes[j].Path == "/"
		}
		return volumes[i].FreeBytes > volumes[j].FreeBytes
	})
	// The same device is often mounted at several places (bind mounts, btrfs
	// subvolumes); keep the first, best-ranked entry for each source.
	out := volumes[:0]
	for _, volume := range volumes {
		key := volume.Source + "|" + volume.FSType
		if volume.Source != "" && volume.Source != "none" && seenDevice[key] {
			continue
		}
		seenDevice[key] = true
		out = append(out, volume)
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// hostMounts prefers the host init process' mount table: inside a container
// /host/proc/mounts resolves to the panel's own namespace, while
// /host/proc/1/mounts shows the real host layout. Container-namespace targets
// below hostRoot are translated back to host paths.
func hostMounts(hostRoot string) []Mount {
	root := filepath.Clean(hostRoot)
	if root != "/" {
		if mounts, err := readMountsFile(filepath.Join(root, "proc/1/mounts")); err == nil && len(mounts) > 0 {
			return mounts
		}
	}
	mounts, err := readMounts(hostRoot)
	if err != nil {
		return nil
	}
	if root == "/" {
		return mounts
	}
	translated := make([]Mount, 0, len(mounts))
	for _, mount := range mounts {
		target := filepath.Clean(mount.Target)
		if target == root {
			mount.Target = "/"
		} else if strings.HasPrefix(target, root+"/") {
			mount.Target = strings.TrimPrefix(target, root)
		} else {
			continue
		}
		translated = append(translated, mount)
	}
	return translated
}

func skipVolume(path, fstype string) bool {
	if fstype == "overlay" || fstype == "vfat" || strings.HasPrefix(fstype, "fuse.") && strings.Contains(fstype, "lxcfs") {
		return true
	}
	if strings.Contains(path, "/@") || strings.Contains(path, "/.") {
		return true
	}
	for _, prefix := range skippedVolumePrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func visiblePath(hostRoot, path string) string {
	if hostRoot == "" || hostRoot == "/" {
		return path
	}
	return filepath.Join(hostRoot, strings.TrimPrefix(path, "/"))
}

// writable reports whether the current process may create entries in dir.
// access(2) returns EROFS for read-only mounts, which is the common Docker
// case (/:/host:ro).
func writable(dir string) bool {
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	return syscall.Access(dir, 0x2) == nil
}
