package host

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DetectPlatform identifies the host platform from /host/etc. Detection is
// data driven: the core never branches on an OS name.
func DetectPlatform(hostRoot string) Platform {
	platform := Platform{
		ID:         "generic-linux",
		Name:       "通用 Linux",
		Tier:       2,
		Arch:       runtime.GOARCH,
		DetectedBy: "default",
	}
	if hostRoot == "" {
		platform.Name = "未知平台"
		platform.Tier = 0
		platform.DetectedBy = "none"
		return platform
	}
	if isNativeDarwinRoot(hostRoot) {
		return detectDarwinPlatform()
	}
	release := readOSRelease(filepath.Join(hostRoot, "etc/os-release"))
	platform.OSName = release["NAME"]
	platform.OSVersion = release["VERSION_ID"]
	if platform.OSName == "" {
		platform.OSName = release["PRETTY_NAME"]
	}

	switch {
	case fileExists(filepath.Join(hostRoot, "etc/istoreos_release")):
		platform = withPlatform(platform, "istoreos", "iStoreOS", 1, "istoreos_release")
	case fileExists(filepath.Join(hostRoot, "etc/openwrt_release")):
		data, _ := os.ReadFile(filepath.Join(hostRoot, "etc/openwrt_release"))
		if strings.Contains(string(data), "iStoreOS") || strings.Contains(string(data), "istore") {
			platform = withPlatform(platform, "istoreos", "iStoreOS", 1, "openwrt_release")
		} else {
			platform = withPlatform(platform, "openwrt", "OpenWrt", 3, "openwrt_release")
		}
	case fileExists(filepath.Join(hostRoot, "etc/synoinfo.conf")):
		platform = withPlatform(platform, "synology", "群晖 DSM", 1, "synoinfo.conf")
	case fileExists(filepath.Join(hostRoot, "etc/fnos-release")), fileExists(filepath.Join(hostRoot, "etc/fnos_release")):
		platform = withPlatform(platform, "fnos", "飞牛 fnOS", 1, "fnos-release")
	case fileExists(filepath.Join(hostRoot, "etc/unraid-version")):
		platform = withPlatform(platform, "unraid", "Unraid", 2, "unraid-version")
	case fileExists(filepath.Join(hostRoot, "etc/truenas-release")):
		platform = withPlatform(platform, "truenas", "TrueNAS SCALE", 3, "truenas-release")
	default:
		switch strings.ToLower(release["ID"]) {
		case "debian":
			platform.ID, platform.Name, platform.Tier, platform.DetectedBy = "debian", "Debian", 2, "os-release"
		case "ubuntu":
			platform.ID, platform.Name, platform.Tier, platform.DetectedBy = "ubuntu", "Ubuntu", 2, "os-release"
		case "centos", "rhel", "rocky", "almalinux", "fedora":
			platform.ID, platform.Name, platform.Tier, platform.DetectedBy = "rhel", "RHEL 系", 2, "os-release"
		case "openwrt":
			platform.ID, platform.Name, platform.Tier, platform.DetectedBy = "openwrt", "OpenWrt", 3, "os-release"
		case "synology":
			platform.ID, platform.Name, platform.Tier, platform.DetectedBy = "synology", "群晖 DSM", 1, "os-release"
		}
	}

	if kernel, err := os.ReadFile(filepath.Join(hostRoot, "proc/sys/kernel/osrelease")); err == nil {
		platform.Kernel = strings.TrimSpace(string(kernel))
	}
	if platform.Kernel == "" {
		platform.Kernel = runtime.GOOS
	}
	return platform
}

func withPlatform(base Platform, id, name string, tier int, detectedBy string) Platform {
	base.ID = id
	base.Name = name
	base.Tier = tier
	base.DetectedBy = detectedBy
	return base
}

func readOSRelease(path string) map[string]string {
	values := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return values
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), "\"'")
	}
	return values
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
