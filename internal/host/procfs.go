package host

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func readDir(path string) ([]os.DirEntry, error) {
	return os.ReadDir(path)
}

func readMemory(hostRoot string) MemoryInfo {
	var info MemoryInfo
	if hostRoot == "" {
		return info
	}
	if isNativeDarwinRoot(hostRoot) {
		return readDarwinMemory()
	}
	data, err := os.ReadFile(filepath.Join(hostRoot, "proc/meminfo"))
	if err != nil {
		return info
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			info.TotalBytes = value * 1024
		case "MemAvailable":
			info.AvailableBytes = value * 1024
		}
	}
	return info
}

func readMounts(hostRoot string) ([]Mount, error) {
	if hostRoot == "" {
		return nil, fmt.Errorf("host root is empty")
	}
	if isNativeDarwinRoot(hostRoot) {
		return readDarwinMounts()
	}
	return readMountsFile(filepath.Join(hostRoot, "proc/mounts"))
}

func readMountsFile(path string) ([]Mount, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	mounts := make([]Mount, 0, 16)
	seen := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 {
			continue
		}
		fstype := fields[2]
		if !interestingFS(fstype) {
			continue
		}
		target := unescapeMountField(fields[1])
		if target == "/proc" || target == "/sys" || target == "/dev" || strings.HasPrefix(target, "/proc/") || strings.HasPrefix(target, "/sys/") {
			continue
		}
		source := unescapeMountField(fields[0])
		key := source + "|" + target
		if seen[key] {
			continue
		}
		seen[key] = true
		mounts = append(mounts, Mount{
			Source:  source,
			Target:  target,
			FSType:  fstype,
			Options: fields[3],
		})
		if len(mounts) >= 64 {
			break
		}
	}
	return mounts, nil
}

func interestingFS(fstype string) bool {
	if strings.HasPrefix(fstype, "fuse") {
		return true
	}
	switch fstype {
	case "ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "f2fs", "vfat", "exfat", "ntfs", "ntfs3",
		"cifs", "smb3", "nfs", "nfs4", "overlay", "apfs":
		return true
	default:
		return false
	}
}

func unescapeMountField(value string) string {
	replacer := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	return replacer.Replace(value)
}

func readPorts(hostRoot string) []PortInfo {
	if hostRoot == "" {
		return []PortInfo{}
	}
	type spec struct {
		file  string
		proto string
		state string
	}
	specs := []spec{
		{"tcp", "tcp", "0A"},
		{"tcp6", "tcp6", "0A"},
		{"udp", "udp", "07"},
		{"udp6", "udp6", "07"},
	}
	seen := map[string]bool{}
	ports := make([]PortInfo, 0, 32)
	for _, item := range specs {
		data, err := readFirstFile(hostRoot, []string{
			filepath.Join("proc", "net", item.file),
			filepath.Join("proc", "1", "net", item.file),
		})
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(strings.NewReader(string(data)))
		first := true
		for scanner.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(scanner.Text())
			if len(fields) < 4 || fields[3] != item.state {
				continue
			}
			local := fields[1]
			pos := strings.LastIndex(local, ":")
			if pos < 0 {
				continue
			}
			port, err := strconv.ParseUint(local[pos+1:], 16, 32)
			if err != nil {
				continue
			}
			address := decodeAddress(local[:pos], strings.HasSuffix(item.file, "6"))
			key := fmt.Sprintf("%s:%d", item.proto, port)
			if seen[key] {
				continue
			}
			seen[key] = true
			ports = append(ports, PortInfo{
				Protocol: item.proto,
				Address:  address,
				Port:     int(port),
				State:    "listen",
			})
		}
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Port != ports[j].Port {
			return ports[i].Port < ports[j].Port
		}
		return ports[i].Protocol < ports[j].Protocol
	})
	if len(ports) > 200 {
		ports = ports[:200]
	}
	return ports
}

func readFirstFile(hostRoot string, relative []string) ([]byte, error) {
	var lastErr error
	for _, rel := range relative {
		data, err := os.ReadFile(filepath.Join(hostRoot, rel))
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func decodeAddress(hexAddress string, ipv6 bool) string {
	if ipv6 {
		if len(hexAddress) != 32 {
			return hexAddress
		}
		ip := make(net.IP, 16)
		for word := 0; word < 4; word++ {
			chunk := hexAddress[word*8 : (word+1)*8]
			for i := 0; i < 4; i++ {
				value, err := strconv.ParseUint(chunk[i*2:i*2+2], 16, 8)
				if err != nil {
					return hexAddress
				}
				ip[word*4+3-i] = byte(value)
			}
		}
		return ip.String()
	}
	if len(hexAddress) != 8 {
		return hexAddress
	}
	ip := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		value, err := strconv.ParseUint(hexAddress[i*2:i*2+2], 16, 8)
		if err != nil {
			return hexAddress
		}
		ip[3-i] = byte(value)
	}
	return ip.String()
}
