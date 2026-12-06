package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixture(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDetectPlatform(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "etc/os-release", "ID=debian\nNAME=\"Debian GNU/Linux\"\nVERSION_ID=\"12\"\n")
	writeFixture(t, root, "proc/sys/kernel/osrelease", "6.1.0-test\n")
	platform := DetectPlatform(root)
	if platform.ID != "debian" || platform.Tier != 2 {
		t.Fatalf("platform = %+v", platform)
	}
	if platform.Kernel != "6.1.0-test" {
		t.Fatalf("kernel = %q", platform.Kernel)
	}

	istore := t.TempDir()
	writeFixture(t, istore, "etc/openwrt_release", "DISTRIB_ID='iStoreOS'\n")
	platform = DetectPlatform(istore)
	if platform.ID != "istoreos" || platform.Tier != 1 {
		t.Fatalf("istoreos platform = %+v", platform)
	}

	synology := t.TempDir()
	writeFixture(t, synology, "etc/synoinfo.conf", "unique=\"synology_\"\n")
	platform = DetectPlatform(synology)
	if platform.ID != "synology" || platform.Tier != 1 {
		t.Fatalf("synology platform = %+v", platform)
	}
}

func TestReadMemory(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "proc/meminfo", "MemTotal:       16000000 kB\nMemFree:         1000 kB\nMemAvailable:    8000000 kB\n")
	info := readMemory(root)
	if info.TotalBytes != 16000000*1024 {
		t.Fatalf("total = %d", info.TotalBytes)
	}
	if info.AvailableBytes != 8000000*1024 {
		t.Fatalf("available = %d", info.AvailableBytes)
	}
}

func TestProbeWithoutDockerReturnsWarnings(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "etc/os-release", "ID=debian\nNAME=\"Debian\"\n")
	writeFixture(t, root, "proc/meminfo", "MemTotal: 1000 kB\nMemAvailable: 500 kB\n")
	writeFixture(t, root, "proc/mounts", "/dev/sda1 / ext4 rw,relatime 0 0\nproc /proc proc rw 0 0\n")
	dataDir := t.TempDir()
	caps := Probe(context.Background(), Options{
		HostRoot:   root,
		DockerHost: "unix://" + filepath.Join(t.TempDir(), "missing.sock"),
		DataDir:    dataDir,
	})
	if caps.Docker.Available {
		t.Fatal("docker must be unavailable")
	}
	if len(caps.Warnings) == 0 {
		t.Fatal("expected warnings")
	}
	found := false
	for _, warning := range caps.Warnings {
		if warning.Code == "DOCKER_UNAVAILABLE" {
			found = true
		}
	}
	if !found {
		t.Fatalf("DOCKER_UNAVAILABLE missing: %+v", caps.Warnings)
	}
	if len(caps.Mounts) != 1 || caps.Mounts[0].Target != "/" {
		t.Fatalf("mounts = %+v", caps.Mounts)
	}
	if len(caps.Disks) == 0 {
		t.Fatal("expected disk info")
	}
}

func TestReadPorts(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "proc/net/tcp", "  sl  local_address rem_address   st\n   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1\n")
	ports := readPorts(root)
	if len(ports) != 1 {
		t.Fatalf("ports = %+v", ports)
	}
	if ports[0].Port != 8080 || ports[0].Address != "127.0.0.1" {
		t.Fatalf("port = %+v", ports[0])
	}
	if !strings.EqualFold(ports[0].State, "listen") {
		t.Fatalf("state = %q", ports[0].State)
	}
}

func TestParseCPUAndCalcPercent(t *testing.T) {
	first := parseCPUStat("cpu  100 0 50 850 0 0 0 0 0 0\ncpu0 50 0 25 425 0 0 0 0 0 0\ncpu1 50 0 25 425 0 0 0 0 0 0\n")
	second := parseCPUStat("cpu  140 0 60 900 0 0 0 0 0 0\ncpu0 70 0 30 450 0 0 0 0 0 0\ncpu1 70 0 30 450 0 0 0 0 0 0\n")
	if first == nil || second == nil {
		t.Fatalf("expected parsed cpu stats, got %+v %+v", first, second)
	}
	if first.cores != 2 {
		t.Fatalf("cores = %d, want 2", first.cores)
	}
	pct := calcCPUPercent(*first, *second)
	// total delta = (140+60+900) - (100+50+850) = 100, idle delta = 50 -> 50%
	if pct < 49.9 || pct > 50.1 {
		t.Fatalf("cpu pct = %.2f, want 50.0", pct)
	}
}

func TestReadInterfaceIPv4PrefersOwnedAddress(t *testing.T) {
	root := t.TempDir()
	// brif lists every address owned by the interface; loopback/link-local
	// entries must never be reported as the primary IP.
	writeFixture(t, root, "sys/class/net/eth0/brif/127.0.0.1", "")
	writeFixture(t, root, "sys/class/net/eth0/brif/169.254.3.4", "")
	writeFixture(t, root, "sys/class/net/eth0/brif/192.168.100.2/ageing_time", "300")
	if got := readInterfaceIPv4(root, "eth0"); got != "192.168.100.2" {
		t.Fatalf("ip = %q, want 192.168.100.2", got)
	}
}

func TestReadInterfaceIPv4OmitsUnknownInterface(t *testing.T) {
	root := t.TempDir()

	if got := interfaceIPv4(root, "zz-nic-unknown0"); got != "" {
		t.Fatalf("per-interface ip = %q, want empty for unknown interface", got)
	}
	if got := validIPv4("fe80::1"); got != "" {
		t.Fatalf("ipv6 must be rejected, got %q", got)
	}
	if got := validIPv4("10.0.0.256"); got != "" {
		t.Fatalf("invalid ipv4 must be rejected, got %q", got)
	}
}

func TestReadNetworkPrefersPhysicalInterfaces(t *testing.T) {
	root := t.TempDir()
	netDev := strings.Join([]string{
		"Inter-|   Receive                                                |  Transmit",
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed",
		"    lo: 9999999   100    0    0    0     0          0         0  9999999   100    0    0    0     0       0          0",
		"docker0: 500000    50    0    0    0     0          0         0   200000    20    0    0    0     0       0          0",
		"  eth0: 1200000   800    0    0    0     0          0         0   600000   400    0    0    0     0       0          0",
		"veth1a: 300000     30    0    0    0     0          0         0   100000    10    0    0    0     0       0          0",
	}, "\n") + "\n"
	writeFixture(t, root, "proc/net/dev", netDev)
	writeFixture(t, root, "sys/class/net/eth0/operstate", "up\n")

	netInfo := readNetRaw(root)
	if netInfo == nil {
		t.Fatal("expected network info")
	}
	if netInfo.iface != "eth0" || netInfo.status != "up" {
		t.Fatalf("iface/status = %+v", netInfo)
	}
	if netInfo.rxBytes != 1200000 || netInfo.txBytes != 600000 {
		t.Fatalf("rx/tx = %d/%d, want 1200000/600000", netInfo.rxBytes, netInfo.txBytes)
	}
}

func TestClassifyContainers(t *testing.T) {
	containers := []dockerContainerSummary{
		{State: "running", Status: "Up 2 hours (healthy)"},
		{State: "running", Status: "Up 5 minutes"},
		{State: "running", Status: "Up 1 hour (unhealthy)"},
		{State: "exited", Status: "Exited (0) 3 minutes ago"},
		{State: "created", Status: "Created"},
		{State: "exited", Status: "Exited (137) 10 seconds ago"},
		{State: "restarting", Status: "Restarting (1) 2 seconds ago"},
		{State: "dead", Status: "Dead"},
	}
	running, stopped, abnormal := classifyContainers(containers)
	if running != 2 || stopped != 2 || abnormal != 4 {
		t.Fatalf("classify = (%d, %d, %d), want (2, 2, 4)", running, stopped, abnormal)
	}
}

func TestReadUptimeAndLoadAvg(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "proc/uptime", "1234567.89 2400000.12\n")
	writeFixture(t, root, "proc/loadavg", "0.42 0.37 0.29 2/198 1024\n")

	if got := readUptimeSeconds(root); got != 1234567 {
		t.Fatalf("uptime = %d, want 1234567", got)
	}
	load := readLoadAvg(root)
	if load == nil || !load.Available || load.Load1 != 0.42 || load.Load5 != 0.37 || load.Load15 != 0.29 {
		t.Fatalf("load = %+v", load)
	}

	empty := t.TempDir()
	if got := readUptimeSeconds(empty); got != 0 {
		t.Fatalf("missing uptime = %d, want 0", got)
	}
	if got := readLoadAvg(empty); got != nil {
		t.Fatalf("missing load = %+v, want nil", got)
	}
}

func TestReadThermalPrefersCPUSensors(t *testing.T) {
	root := t.TempDir()
	// Lower-priority NVMe sensor vs higher-priority coretemp Package id 0.
	writeFixture(t, root, "sys/class/hwmon/hwmon0/name", "nvme\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon0/temp1_input", "38000\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/name", "coretemp\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/temp1_label", "Core 0\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/temp1_input", "47000\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/temp2_label", "Package id 0\n")
	writeFixture(t, root, "sys/class/hwmon/hwmon1/temp2_input", "51500\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/type", "acpitz\n")
	writeFixture(t, root, "sys/class/thermal/thermal_zone0/temp", "44000\n")

	thermal := readThermal(root)
	if thermal == nil || !thermal.Available || thermal.TemperatureC != 51.5 {
		t.Fatalf("thermal = %+v, want 51.5", thermal)
	}
	if !strings.Contains(thermal.Source, "coretemp") {
		t.Fatalf("source = %q, want coretemp", thermal.Source)
	}

	// Fallback to thermal_zone when hwmon is absent, rejecting bogus 0°C / 255°C readings.
	tzRoot := t.TempDir()
	writeFixture(t, tzRoot, "sys/class/thermal/thermal_zone0/type", "x86_pkg_temp\n")
	writeFixture(t, tzRoot, "sys/class/thermal/thermal_zone0/temp", "0\n")
	writeFixture(t, tzRoot, "sys/class/thermal/thermal_zone1/type", "cpu-thermal\n")
	writeFixture(t, tzRoot, "sys/class/thermal/thermal_zone1/temp", "46250\n")
	writeFixture(t, tzRoot, "sys/class/thermal/thermal_zone2/type", "bad-zone\n")
	writeFixture(t, tzRoot, "sys/class/thermal/thermal_zone2/temp", "255000\n")

	tz := readThermal(tzRoot)
	if tz == nil || !tz.Available || tz.TemperatureC != 46.3 || tz.Source != "cpu-thermal" {
		t.Fatalf("tz thermal = %+v, want 46.3 cpu-thermal", tz)
	}
}
