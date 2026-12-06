package host

import (
	"path/filepath"
	"strings"
	"syscall"
)

// DiskUsage returns the disk usage for an arbitrary path.
func DiskUsage(path string) (DiskInfo, error) {
	return statDisk(path)
}

func statDisk(path string) (DiskInfo, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return DiskInfo{}, err
	}
	blockSize := uint64(stat.Bsize)
	total := stat.Blocks * blockSize
	free := stat.Bavail * blockSize
	used := uint64(0)
	if total >= free {
		used = total - free
	}
	percent := 0.0
	if total > 0 {
		percent = float64(used) / float64(total) * 100
	}
	return DiskInfo{Path: path, TotalBytes: total, FreeBytes: free, UsedPercent: percent}, nil
}

func probeDisks(opts Options) []DiskInfo {
	if volumes := StorageVolumes(opts.HostRoot); len(volumes) > 0 {
		disks := make([]DiskInfo, 0, len(volumes))
		for _, vol := range volumes {
			used := uint64(0)
			if vol.TotalBytes >= vol.FreeBytes {
				used = vol.TotalBytes - vol.FreeBytes
			}
			percent := 0.0
			if vol.TotalBytes > 0 {
				percent = float64(used) / float64(vol.TotalBytes) * 100
			}
			disks = append(disks, DiskInfo{
				Path:        vol.Path,
				FSType:      vol.FSType,
				TotalBytes:  vol.TotalBytes,
				FreeBytes:   vol.FreeBytes,
				UsedPercent: percent,
			})
		}
		return disks
	}

	disks := make([]DiskInfo, 0, 4)
	seen := map[string]bool{}
	add := func(path string) {
		if path == "" || seen[path] {
			return
		}
		info, err := statDisk(path)
		if err != nil {
			return
		}
		seen[path] = true
		disks = append(disks, info)
	}
	if opts.HostRoot != "" {
		add(opts.HostRoot)
	}
	add(opts.DataDir)
	mounts, err := readMounts(opts.HostRoot)
	if err == nil {
		for _, mount := range mounts {
			if len(disks) >= 6 {
				break
			}
			add(filepath.Join(opts.HostRoot, strings.TrimPrefix(mount.Target, "/")))
		}
	}
	return disks
}
