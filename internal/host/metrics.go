package host

import (
	"bufio"
	"context"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cpuRaw struct {
	total uint64
	idle  uint64
	cores int
}

type netRaw struct {
	iface   string
	status  string
	rxBytes uint64
	txBytes uint64
}

type telemetrySample struct {
	at  time.Time
	cpu *cpuRaw
	net *netRaw
}

var (
	telemetryMu      sync.Mutex
	telemetryHistory = map[string]telemetrySample{}
)

// sampleTelemetry collects host CPU usage and real-time network throughput.
// When no recent baseline exists for hostRoot it takes a brief second reading
// (up to 120ms) so the very first /api/v1/host call can already report live
// percentages and byte rates.
func sampleTelemetry(ctx context.Context, hostRoot string) (CPUInfo, NetworkInfo) {
	now := time.Now()
	curCPU := readCPURaw(hostRoot)
	curNet := readNetRaw(hostRoot)

	key := strings.TrimSpace(hostRoot)
	telemetryMu.Lock()
	prev, hasPrev := telemetryHistory[key]
	telemetryMu.Unlock()

	usePrev := hasPrev && now.Sub(prev.at) >= 150*time.Millisecond && now.Sub(prev.at) <= 60*time.Second
	if !usePrev && (curCPU != nil || curNet != nil) {
		select {
		case <-ctx.Done():
		case <-time.After(120 * time.Millisecond):
			prev = telemetrySample{at: now, cpu: curCPU, net: curNet}
			now = time.Now()
			curCPU = readCPURaw(hostRoot)
			curNet = readNetRaw(hostRoot)
			usePrev = true
		}
	}

	var netInfo NetworkInfo
	if curNet != nil {
		// Read IP before taking the telemetry lock: sysfs reads must never
		// serialise concurrent /host polls.
		ip := readInterfaceIPv4(hostRoot, curNet.iface)
		telemetryMu.Lock()
		telemetryHistory[key] = telemetrySample{at: now, cpu: curCPU, net: curNet}
		telemetryMu.Unlock()
		netInfo.Available = true
		netInfo.Interface = curNet.iface
		netInfo.Status = curNet.status
		netInfo.IP = ip
		netInfo.RxBytes = curNet.rxBytes
		netInfo.TxBytes = curNet.txBytes
		if usePrev && prev.net != nil {
			elapsed := now.Sub(prev.at).Seconds()
			if elapsed > 0 {
				if curNet.rxBytes >= prev.net.rxBytes {
					netInfo.RxBytesPerSec = float64(curNet.rxBytes-prev.net.rxBytes) / elapsed
				}
				if curNet.txBytes >= prev.net.txBytes {
					netInfo.TxBytesPerSec = float64(curNet.txBytes-prev.net.txBytes) / elapsed
				}
			}
		}
	} else {
		telemetryMu.Lock()
		telemetryHistory[key] = telemetrySample{at: now, cpu: curCPU, net: curNet}
		telemetryMu.Unlock()
	}

	var cpuInfo CPUInfo
	if curCPU != nil {
		cpuInfo.Available = true
		cpuInfo.Cores = curCPU.cores
		if usePrev && prev.cpu != nil {
			cpuInfo.UsedPercent = calcCPUPercent(*prev.cpu, *curCPU)
		}
	} else if isNativeDarwinRoot(hostRoot) {
		cpuInfo = sampleDarwinCPU(ctx)
	}

	return cpuInfo, netInfo
}

func calcCPUPercent(prev, cur cpuRaw) float64 {
	if cur.total <= prev.total {
		return 0
	}
	totalDelta := cur.total - prev.total
	var idleDelta uint64
	if cur.idle >= prev.idle {
		idleDelta = cur.idle - prev.idle
	}
	if idleDelta >= totalDelta {
		return 0
	}
	pct := (float64(totalDelta-idleDelta) / float64(totalDelta)) * 100
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func readCPURaw(hostRoot string) *cpuRaw {
	var data []byte
	var err error
	if strings.TrimSpace(hostRoot) != "" {
		data, err = os.ReadFile(filepath.Join(hostRoot, "proc/stat"))
	} else if runtime.GOOS == "linux" {
		data, err = os.ReadFile("/proc/stat")
	} else {
		return nil
	}
	if err != nil {
		return nil
	}
	return parseCPUStat(string(data))
}

func parseCPUStat(content string) *cpuRaw {
	scanner := bufio.NewScanner(strings.NewReader(content))
	var result *cpuRaw
	cores := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "cpu ") {
			fields := strings.Fields(line)
			if len(fields) < 5 {
				continue
			}
			var values []uint64
			for _, field := range fields[1:] {
				v, err := strconv.ParseUint(field, 10, 64)
				if err != nil {
					break
				}
				values = append(values, v)
			}
			if len(values) < 4 {
				continue
			}
			var total uint64
			for _, v := range values {
				total += v
			}
			idle := values[3]
			if len(values) > 4 {
				idle += values[4] // iowait
			}
			result = &cpuRaw{total: total, idle: idle}
		} else if len(line) > 3 && strings.HasPrefix(line, "cpu") && line[3] >= '0' && line[3] <= '9' {
			cores++
		}
	}
	if result == nil {
		return nil
	}
	if cores == 0 {
		cores = runtime.NumCPU()
	}
	result.cores = cores
	return result
}

type netDevEntry struct {
	name    string
	rxBytes uint64
	txBytes uint64
	virtual bool
}

func readNetRaw(hostRoot string) *netRaw {
	if isNativeDarwinRoot(hostRoot) {
		return readDarwinNetRaw()
	}
	var data []byte
	var err error
	trimmed := strings.TrimSpace(hostRoot)
	if trimmed != "" {
		data, err = readFirstFile(trimmed, []string{
			filepath.Join("proc", "net", "dev"),
			filepath.Join("proc", "1", "net", "dev"),
		})
	} else if runtime.GOOS == "linux" {
		data, err = os.ReadFile("/proc/net/dev")
	} else {
		return nil
	}
	if err != nil {
		return nil
	}
	entries := parseNetDev(string(data))
	if len(entries) == 0 {
		return nil
	}

	hasPhysical := false
	for _, entry := range entries {
		if !entry.virtual {
			hasPhysical = true
			break
		}
	}

	var totalRx, totalTx uint64
	var primaryName string
	var primaryTraffic uint64
	for _, entry := range entries {
		if hasPhysical && entry.virtual {
			continue
		}
		totalRx += entry.rxBytes
		totalTx += entry.txBytes
		traffic := entry.rxBytes + entry.txBytes
		if primaryName == "" || traffic > primaryTraffic {
			primaryName = entry.name
			primaryTraffic = traffic
		}
	}

	status := detectInterfaceStatus(trimmed, primaryName, totalRx+totalTx > 0)
	return &netRaw{
		iface:   primaryName,
		status:  status,
		rxBytes: totalRx,
		txBytes: totalTx,
	}
}

func parseNetDev(content string) []netDevEntry {
	scanner := bufio.NewScanner(strings.NewReader(content))
	entries := make([]netDevEntry, 0, 8)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.TrimSpace(line[:colon])
		if name == "" || name == "lo" {
			continue
		}
		fields := strings.Fields(line[colon+1:])
		if len(fields) < 9 {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		entries = append(entries, netDevEntry{
			name:    name,
			rxBytes: rx,
			txBytes: tx,
			virtual: isVirtualInterface(name),
		})
	}
	return entries
}

func isVirtualInterface(name string) bool {
	prefixes := []string{
		"veth", "docker", "br-", "virbr", "cni", "flannel", "cali", "tunl",
		"kube-", "podman", "wg", "tailscale", "zt", "dummy", "sit", "ip6tnl",
	}
	lower := strings.ToLower(name)
	for _, prefix := range prefixes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// readInterfaceIPv4 resolves the primary non-loopback IPv4 address of iface
// through the standard library (net.InterfaceByName / Addrs), using the
// kernel's per-interface address list as an extra source. Only addresses
// genuinely owned by iface (or, failing that, by the first candidate NIC the
// kernel reports) are returned; otherwise "" is yielded so the UI never shows
// a fabricated IP.
func readInterfaceIPv4(hostRoot, iface string) string {
	root := strings.TrimSpace(hostRoot)
	if root == "" {
		root = "/"
	}
	if ip := interfaceIPv4(root, iface); ip != "" {
		return ip
	}
	// readNetRaw may fall back to a host-looking name that this namespace
	// cannot map; then the first real uplink is the best honest answer.
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for i := range ifaces {
		flags := ifaces[i].Flags
		if flags&net.FlagLoopback != 0 || flags&net.FlagUp == 0 {
			continue
		}
		if ip := interfaceIPv4(root, ifaces[i].Name); ip != "" {
			return ip
		}
	}
	return ""
}

// interfaceIPv4 returns the first non-loopback IPv4 address of iface. It
// prefers the kernel's sysfs view (when a /host mount exists) and falls back
// to the standard library's net.InterfaceByName / Addrs.
func interfaceIPv4(root, iface string) string {
	if entries, err := os.ReadDir(filepath.Join(root, "sys/class/net", iface, "brif")); err == nil {
		for _, entry := range entries {
			if ip := validIPv4(entry.Name()); ip != "" {
				return ip
			}
		}
	}
	ifaceObj, err := net.InterfaceByName(iface)
	if err != nil || ifaceObj == nil || ifaceObj.Flags&net.FlagLoopback != 0 {
		return ""
	}
	addrs, err := ifaceObj.Addrs()
	if err != nil {
		return ""
	}
	fallback := ""
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok || ipnet.IP.To4() == nil {
			continue
		}
		ip := validIPv4(ipnet.IP.String())
		if ip == "" {
			continue
		}
		if ones, bits := ipnet.Mask.Size(); bits == 32 && ones >= 24 {
			return ip
		}
		if fallback == "" {
			fallback = ip
		}
	}
	return fallback
}

// validIPv4 normalises a textual address and rejects loopback, link-local,
// unspecified and malformed values, so callers can omit instead of guessing.
func validIPv4(value string) string {
	ip := net.ParseIP(strings.TrimSpace(value))
	if ip == nil || ip.To4() == nil {
		return ""
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return ""
	}
	return ip.String()
}

func detectInterfaceStatus(hostRoot, iface string, hasTraffic bool) string {
	if iface != "" {
		var path string
		if hostRoot != "" {
			path = filepath.Join(hostRoot, "sys/class/net", iface, "operstate")
		} else if runtime.GOOS == "linux" {
			path = filepath.Join("/sys/class/net", iface, "operstate")
		}
		if path != "" {
			if raw, err := os.ReadFile(path); err == nil {
				state := strings.ToLower(strings.TrimSpace(string(raw)))
				switch state {
				case "up":
					return "up"
				case "down", "lowerlayerdown", "notpresent":
					return "down"
				}
			}
		}
	}
	if hasTraffic {
		return "up"
	}
	return "unknown"
}

func readProcMetricFile(hostRoot, rel string) ([]byte, error) {
	trimmed := strings.TrimSpace(hostRoot)
	if trimmed != "" {
		return os.ReadFile(filepath.Join(trimmed, rel))
	}
	if runtime.GOOS == "linux" {
		return os.ReadFile(filepath.Join("/", rel))
	}
	return nil, os.ErrNotExist
}

// readUptimeSeconds reads host uptime in whole seconds from /proc/uptime.
func readUptimeSeconds(hostRoot string) uint64 {
	if isNativeDarwinRoot(hostRoot) {
		return readDarwinUptimeSeconds()
	}
	data, err := readProcMetricFile(hostRoot, "proc/uptime")
	if err != nil {
		return 0
	}
	return parseUptimeSeconds(string(data))
}

func parseUptimeSeconds(content string) uint64 {
	fields := strings.Fields(content)
	if len(fields) == 0 {
		return 0
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return 0
	}
	return uint64(math.Floor(seconds))
}

// readLoadAvg reads Linux 1/5/15 minute load averages from /proc/loadavg.
func readLoadAvg(hostRoot string) *LoadAvg {
	if isNativeDarwinRoot(hostRoot) {
		return readDarwinLoadAvg()
	}
	data, err := readProcMetricFile(hostRoot, "proc/loadavg")
	if err != nil {
		return nil
	}
	return parseLoadAvg(string(data))
}

func parseLoadAvg(content string) *LoadAvg {
	fields := strings.Fields(content)
	if len(fields) < 3 {
		return nil
	}
	vals := make([]float64, 3)
	for i := 0; i < 3; i++ {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil
		}
		vals[i] = math.Round(v*100) / 100
	}
	return &LoadAvg{
		Available: true,
		Load1:     vals[0],
		Load5:     vals[1],
		Load15:    vals[2],
	}
}

type thermalCandidate struct {
	priority int
	tempC    float64
	source   string
}

// readThermal probes Linux hwmon and thermal_zone sysfs nodes for a real CPU
// or system temperature sensor. Returns nil when no valid sensor is exposed.
func readThermal(hostRoot string) *ThermalInfo {
	root := strings.TrimSpace(hostRoot)
	if root == "" {
		if runtime.GOOS != "linux" {
			return nil
		}
		root = "/"
	}

	var candidates []thermalCandidate
	candidates = append(candidates, readHwmonThermals(root)...)
	candidates = append(candidates, readThermalZones(root)...)
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].priority != candidates[j].priority {
			return candidates[i].priority > candidates[j].priority
		}
		return candidates[i].source < candidates[j].source
	})
	best := candidates[0]
	return &ThermalInfo{
		Available:    true,
		TemperatureC: math.Round(best.tempC*10) / 10,
		Source:       best.source,
	}
}

func readHwmonThermals(root string) []thermalCandidate {
	base := filepath.Join(root, "sys/class/hwmon")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []thermalCandidate
	for _, entry := range entries {
		dir := filepath.Join(base, entry.Name())
		nameBytes, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(nameBytes))
		basePrio := thermalSensorPriority(name)
		for idx := 1; idx <= 6; idx++ {
			tempBytes, err := os.ReadFile(filepath.Join(dir, "temp"+strconv.Itoa(idx)+"_input"))
			if err != nil {
				continue
			}
			tempC, ok := parseSysfsTemp(string(tempBytes))
			if !ok {
				continue
			}
			prio := basePrio
			source := name
			if labelBytes, err := os.ReadFile(filepath.Join(dir, "temp"+strconv.Itoa(idx)+"_label")); err == nil {
				label := strings.TrimSpace(string(labelBytes))
				if label != "" {
					source = name + ":" + label
					lowerLabel := strings.ToLower(label)
					if strings.Contains(lowerLabel, "package") || strings.Contains(lowerLabel, "tctl") ||
						strings.Contains(lowerLabel, "tdie") || strings.Contains(lowerLabel, "cpu") {
						prio += 2
					} else if strings.Contains(lowerLabel, "core 0") {
						prio += 1
					}
				}
			}
			out = append(out, thermalCandidate{priority: prio, tempC: tempC, source: source})
		}
	}
	return out
}

func readThermalZones(root string) []thermalCandidate {
	base := filepath.Join(root, "sys/class/thermal")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []thermalCandidate
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "thermal_zone") {
			continue
		}
		dir := filepath.Join(base, entry.Name())
		tempBytes, err := os.ReadFile(filepath.Join(dir, "temp"))
		if err != nil {
			continue
		}
		tempC, ok := parseSysfsTemp(string(tempBytes))
		if !ok {
			continue
		}
		zoneType := entry.Name()
		if typeBytes, err := os.ReadFile(filepath.Join(dir, "type")); err == nil {
			if trimmed := strings.TrimSpace(string(typeBytes)); trimmed != "" {
				zoneType = trimmed
			}
		}
		out = append(out, thermalCandidate{
			priority: thermalSensorPriority(zoneType),
			tempC:    tempC,
			source:   zoneType,
		})
	}
	return out
}

func parseSysfsTemp(raw string) (float64, bool) {
	val, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	// Linux sysfs normally exposes millidegrees Celsius (e.g. 42500 -> 42.5°C).
	if math.Abs(val) >= 200 {
		val = val / 1000.0
	}
	if val <= 0 || val >= 130 {
		return 0, false
	}
	return val, true
}

func thermalSensorPriority(name string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch {
	case strings.Contains(lower, "coretemp"),
		strings.Contains(lower, "k10temp"),
		strings.Contains(lower, "zenpower"),
		strings.Contains(lower, "x86_pkg_temp"),
		strings.Contains(lower, "cpu_thermal"),
		strings.Contains(lower, "cpu-thermal"),
		strings.Contains(lower, "soc_thermal"),
		strings.Contains(lower, "soc-thermal"),
		strings.Contains(lower, "bcm2835_thermal"),
		strings.Contains(lower, "rockchip_thermal"),
		strings.Contains(lower, "armada_thermal"),
		strings.Contains(lower, "scpi_sensors"),
		lower == "tcpu":
		return 30
	case strings.Contains(lower, "acpitz"),
		strings.Contains(lower, "thinkpad"),
		strings.Contains(lower, "dell_smm"),
		strings.HasPrefix(lower, "nct"),
		strings.HasPrefix(lower, "it87"):
		return 20
	case strings.Contains(lower, "nvme"),
		strings.Contains(lower, "drivetemp"),
		strings.Contains(lower, "iwlwifi"),
		strings.Contains(lower, "bat"):
		return 5
	default:
		return 10
	}
}
