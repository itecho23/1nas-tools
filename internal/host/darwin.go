//go:build darwin

package host

import (
	"bufio"
	"context"
	"math"
	"net"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func isNativeDarwinRoot(hostRoot string) bool {
	trimmed := strings.TrimSpace(hostRoot)
	return trimmed == "" || filepath.Clean(trimmed) == "/"
}

func detectDarwinPlatform() Platform {
	p := Platform{
		ID:         "macos",
		Name:       "macOS",
		Tier:       2,
		OSName:     "macOS",
		Arch:       runtime.GOARCH,
		DetectedBy: "darwin",
	}
	if prod, err := runDarwinCmd("sw_vers", "-productName"); err == nil && prod != "" {
		p.OSName = prod
		p.DetectedBy = "sw_vers"
	}
	if ver, err := runDarwinCmd("sw_vers", "-productVersion"); err == nil && ver != "" {
		p.OSVersion = ver
		if p.OSName != "" && !strings.Contains(p.OSName, ver) {
			p.OSName = p.OSName + " " + ver
		}
	}
	if kern, err := runDarwinCmd("uname", "-sr"); err == nil && kern != "" {
		p.Kernel = kern
	} else {
		p.Kernel = "darwin"
	}
	return p
}

func readDarwinMemory() MemoryInfo {
	var info MemoryInfo
	totalStr, err := runDarwinCmd("sysctl", "-n", "hw.memsize")
	if err != nil {
		return info
	}
	total, err := strconv.ParseUint(strings.TrimSpace(totalStr), 10, 64)
	if err != nil || total == 0 {
		return info
	}
	info.TotalBytes = total

	vmOut, err := runDarwinCmd("vm_stat")
	if err != nil {
		return info
	}
	avail := parseDarwinVMStatAvailable(vmOut)
	if avail > total {
		avail = total
	}
	info.AvailableBytes = avail
	return info
}

func parseDarwinVMStatAvailable(output string) uint64 {
	var pageSize uint64 = 4096
	var freePages, inactivePages, speculativePages, purgeablePages uint64
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.Contains(line, "page size of") {
			for _, f := range strings.Fields(line) {
				if n, err := strconv.ParseUint(strings.TrimRight(f, "."), 10, 64); err == nil && n >= 4096 {
					pageSize = n
					break
				}
			}
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSpace(strings.TrimRight(val, ".")), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(key) {
		case "Pages free":
			freePages = n
		case "Pages inactive":
			inactivePages = n
		case "Pages speculative":
			speculativePages = n
		case "Pages purgeable":
			purgeablePages = n
		}
	}
	return (freePages + inactivePages + speculativePages + purgeablePages) * pageSize
}

var darwinTopCPURegex = regexp.MustCompile(`CPU usage:\s*([0-9.]+)%\s*user,\s*([0-9.]+)%\s*sys,\s*([0-9.]+)%\s*idle`)

func sampleDarwinCPU(ctx context.Context) CPUInfo {
	info := CPUInfo{
		Cores: runtime.NumCPU(),
	}
	topCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(topCtx, "top", "-l", "1", "-n", "0", "-s", "0").Output()
	if err != nil {
		return info
	}
	if used, ok := parseDarwinTopCPU(string(out)); ok {
		info.Available = true
		info.UsedPercent = used
	}
	return info
}

func parseDarwinTopCPU(output string) (float64, bool) {
	m := darwinTopCPURegex.FindStringSubmatch(output)
	if len(m) != 4 {
		return 0, false
	}
	idle, err := strconv.ParseFloat(m[3], 64)
	if err != nil || math.IsNaN(idle) {
		return 0, false
	}
	used := 100.0 - idle
	if used < 0 {
		used = 0
	}
	if used > 100 {
		used = 100
	}
	return math.Round(used*10) / 10, true
}

var darwinBootSecRegex = regexp.MustCompile(`sec\s*=\s*(\d+)`)

func readDarwinUptimeSeconds() uint64 {
	out, err := runDarwinCmd("sysctl", "-n", "kern.boottime")
	if err != nil {
		return 0
	}
	return parseDarwinBootUptime(out, time.Now())
}

func parseDarwinBootUptime(output string, now time.Time) uint64 {
	m := darwinBootSecRegex.FindStringSubmatch(output)
	if len(m) != 2 {
		return 0
	}
	bootSec, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || bootSec <= 0 {
		return 0
	}
	diff := now.Unix() - bootSec
	if diff <= 0 {
		return 0
	}
	return uint64(diff)
}

func readDarwinLoadAvg() *LoadAvg {
	out, err := runDarwinCmd("sysctl", "-n", "vm.loadavg")
	if err != nil {
		return nil
	}
	cleaned := strings.Trim(strings.TrimSpace(out), "{}")
	return parseLoadAvg(cleaned)
}

func readDarwinNetRaw() *netRaw {
	primaryIface, _ := detectDarwinPrimaryInterface()
	out, err := runDarwinCmd("netstat", "-ibn")
	if err != nil {
		return nil
	}
	return parseDarwinNetstat(out, primaryIface)
}

func detectDarwinPrimaryInterface() (string, string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", ""
	}
	var bestName, bestIP string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if skipDarwinInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if ip := validIPv4(ipnet.IP.String()); ip != "" {
				if strings.HasPrefix(iface.Name, "en") {
					return iface.Name, ip
				}
				if bestName == "" {
					bestName, bestIP = iface.Name, ip
				}
			}
		}
	}
	return bestName, bestIP
}

func skipDarwinInterface(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{"lo", "utun", "awdl", "llw", "anpi", "ap", "bridge", "gif", "stf", "vmnet", "veth", "docker", "br-"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func parseDarwinNetstat(output, preferIface string) *netRaw {
	type totals struct {
		rx uint64
		tx uint64
	}
	byIface := map[string]totals{}
	scanner := bufio.NewScanner(strings.NewReader(output))
	var ibytesIdx, obytesIdx int = -1, -1
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 10 {
			continue
		}
		if fields[0] == "Name" {
			for i, col := range fields {
				if col == "Ibytes" {
					ibytesIdx = i
				} else if col == "Obytes" {
					obytesIdx = i
				}
			}
			continue
		}
		if !strings.HasPrefix(fields[2], "<Link#") {
			continue
		}
		name := strings.TrimSuffix(fields[0], "*")
		if skipDarwinInterface(name) {
			continue
		}
		// Link rows sometimes omit the Address column, shifting columns left by 1
		// compared to the header. Count from the right when Ibytes/Obytes header
		// positions don't align cleanly.
		var rx, tx uint64
		var ok bool
		if ibytesIdx >= 0 && obytesIdx >= 0 && len(fields) > obytesIdx {
			r, err1 := strconv.ParseUint(fields[ibytesIdx], 10, 64)
			t, err2 := strconv.ParseUint(fields[obytesIdx], 10, 64)
			if err1 == nil && err2 == nil {
				rx, tx, ok = r, t, true
			}
		}
		if !ok && len(fields) >= 10 {
			// Standard macOS netstat -ibn link row (10 or 11 fields):
			// Name Mtu Network [Address] Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll
			r, err1 := strconv.ParseUint(fields[len(fields)-5], 10, 64)
			t, err2 := strconv.ParseUint(fields[len(fields)-2], 10, 64)
			if err1 == nil && err2 == nil {
				rx, tx, ok = r, t, true
			}
		}
		if !ok {
			continue
		}
		cur := byIface[name]
		if rx > cur.rx {
			cur.rx = rx
		}
		if tx > cur.tx {
			cur.tx = tx
		}
		byIface[name] = cur
	}

	if preferIface != "" {
		if t, ok := byIface[preferIface]; ok {
			return &netRaw{iface: preferIface, status: "up", rxBytes: t.rx, txBytes: t.tx}
		}
	}
	var bestName string
	var best totals
	for name, t := range byIface {
		if bestName == "" || (t.rx+t.tx) > (best.rx+best.tx) {
			bestName = name
			best = t
		}
	}
	if bestName == "" {
		return nil
	}
	return &netRaw{iface: bestName, status: "up", rxBytes: best.rx, txBytes: best.tx}
}

func readDarwinMounts() ([]Mount, error) {
	out, err := runDarwinCmd("mount")
	if err != nil {
		return nil, err
	}
	return parseDarwinMountOutput(out), nil
}

var darwinMountLineRegex = regexp.MustCompile(`^(.+?)\s+on\s+(.+?)\s+\(([^,)]+)`)

func parseDarwinMountOutput(output string) []Mount {
	mounts := make([]Mount, 0, 8)
	seen := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		m := darwinMountLineRegex.FindStringSubmatch(strings.TrimSpace(scanner.Text()))
		if len(m) != 4 {
			continue
		}
		source := strings.TrimSpace(m[1])
		target := strings.TrimSpace(m[2])
		fstype := strings.ToLower(strings.TrimSpace(m[3]))
		if !interestingFS(fstype) && fstype != "msdos" && fstype != "smbfs" && fstype != "hfs" {
			continue
		}
		if strings.HasPrefix(target, "/System/Volumes/") || strings.HasPrefix(target, "/dev") {
			continue
		}
		if seen[target] {
			continue
		}
		seen[target] = true
		mounts = append(mounts, Mount{
			Source: source,
			Target: target,
			FSType: fstype,
		})
	}
	return mounts
}

func runDarwinCmd(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
