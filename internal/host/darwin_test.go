//go:build darwin

package host

import (
	"testing"
	"time"
)

func TestDarwinParsers(t *testing.T) {
	vmSample := `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               12000.
Pages active:                            150000.
Pages inactive:                           80000.
Pages speculative:                         3000.
Pages purgeable:                           5000.
`
	if got := parseDarwinVMStatAvailable(vmSample); got != (12000+80000+3000+5000)*16384 {
		t.Fatalf("parseDarwinVMStatAvailable = %d", got)
	}

	topSample := `Processes: 420 total, 3 running, 417 sleeping, 2100 threads
CPU usage: 12.34% user, 7.66% sys, 80.00% idle
`
	if pct, ok := parseDarwinTopCPU(topSample); !ok || pct != 20.0 {
		t.Fatalf("parseDarwinTopCPU = (%v, %v), want (20, true)", pct, ok)
	}

	now := time.Unix(1700003600, 0)
	if up := parseDarwinBootUptime("{ sec = 1700000000, usec = 123456 } Tue Nov 14", now); up != 3600 {
		t.Fatalf("parseDarwinBootUptime = %d, want 3600", up)
	}

	netstatSample := `Name       Mtu   Network       Address            Ipkts Ierrs     Ibytes    Opkts Oerrs     Obytes  Coll
lo0        16384 <Link#1>                        100000     0   50000000   100000     0   50000000     0
en0        1500  <Link#14>     aa:bb:cc:dd:ee:ff 500000     0 1234567890   400000     0  987654321     0
utun0      1380  <Link#16>                        10000     0    1000000    10000     0    1000000     0
`
	nr := parseDarwinNetstat(netstatSample, "en0")
	if nr == nil || nr.iface != "en0" || nr.rxBytes != 1234567890 || nr.txBytes != 987654321 {
		t.Fatalf("parseDarwinNetstat = %+v", nr)
	}

	mountSample := `/dev/disk3s1s1 on / (apfs, sealed, local, read-only, journaled)
devfs on /dev (devfs, local, nobrowse)
/dev/disk3s5 on /System/Volumes/Data (apfs, local, journaled, nobrowse)
/dev/disk4s1 on /Volumes/BackupSSD (exfat, local, nodev, nosuid, noowners)
`
	mounts := parseDarwinMountOutput(mountSample)
	if len(mounts) != 2 || mounts[0].Target != "/" || mounts[1].Target != "/Volumes/BackupSSD" {
		t.Fatalf("parseDarwinMountOutput = %+v", mounts)
	}
}

func TestDetectDarwinNativeHost(t *testing.T) {
	p := DetectPlatform("/")
	if p.ID != "macos" || p.Name != "macOS" {
		t.Fatalf("DetectPlatform(\"/\") = %+v, want macos", p)
	}
	mem := readMemory("/")
	if mem.TotalBytes == 0 {
		t.Fatalf("expected non-zero macOS total memory, got %+v", mem)
	}
	if up := readUptimeSeconds("/"); up == 0 {
		t.Fatalf("expected non-zero macOS uptime")
	}
}
