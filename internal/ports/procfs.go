package ports

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// CollectProcPorts reads the host listening sockets from
// /host/proc/1/net/{tcp,tcp6,udp,udp6}. Only listening TCP sockets and bound
// UDP sockets are returned.
func CollectProcPorts(hostRoot string) ([]Binding, error) {
	hostRoot = strings.TrimSpace(hostRoot)
	if hostRoot == "" {
		return nil, fmt.Errorf("ports: 宿主根目录为空")
	}
	specs := []struct {
		file  string
		proto string
		ipv6  bool
	}{
		{"tcp", ProtocolTCP, false},
		{"tcp6", ProtocolTCP, true},
		{"udp", ProtocolUDP, false},
		{"udp6", ProtocolUDP, true},
	}
	bindings := make([]Binding, 0, 32)
	found := false
	var problems []string
	for _, spec := range specs {
		path := filepath.Join(hostRoot, "proc", "1", "net", spec.file)
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			problems = append(problems, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		found = true
		parsed, err := ParseProcNet(data, spec.proto, spec.ipv6)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", path, err))
			continue
		}
		bindings = append(bindings, parsed...)
	}
	if !found {
		message := "ports: 无法读取 " + filepath.Join(hostRoot, "proc", "1", "net") + " 下的监听端口表"
		if len(problems) > 0 {
			message += "：" + strings.Join(problems, "；")
		}
		return nil, fmt.Errorf("%s", message)
	}
	return dedupeBindings(bindings), nil
}

// ParseProcNet parses one /proc/net/{tcp,tcp6,udp,udp6} table.
func ParseProcNet(data []byte, protocol string, ipv6 bool) ([]Binding, error) {
	protocol = NormalizeProtocol(protocol)
	if protocol != ProtocolTCP && protocol != ProtocolUDP {
		return nil, fmt.Errorf("ports: 不支持的协议 %q", protocol)
	}
	listenState := "0A"
	if protocol == ProtocolUDP {
		listenState = "07"
	}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	bindings := make([]Binding, 0, 16)
	first := true
	for scanner.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 || fields[3] != listenState {
			continue
		}
		local := fields[1]
		index := strings.LastIndex(local, ":")
		if index < 0 {
			continue
		}
		port, err := strconv.ParseUint(local[index+1:], 16, 32)
		if err != nil || port == 0 {
			continue
		}
		address := decodeProcAddress(local[:index], ipv6)
		bindings = append(bindings, Binding{
			Port:     int(port),
			Protocol: protocol,
			IP:       address,
			Source:   "proc",
			Owner:    "host-listener",
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].Port != bindings[j].Port {
			return bindings[i].Port < bindings[j].Port
		}
		return bindings[i].IP < bindings[j].IP
	})
	return bindings, nil
}

func decodeProcAddress(hexAddress string, ipv6 bool) string {
	if ipv6 {
		if len(hexAddress) != 32 {
			return hexAddress
		}
		ip := make(net.IP, 16)
		for word := 0; word < 4; word++ {
			chunk := hexAddress[word*8 : (word+1)*8]
			for index := 0; index < 4; index++ {
				value, err := strconv.ParseUint(chunk[index*2:index*2+2], 16, 8)
				if err != nil {
					return hexAddress
				}
				ip[word*4+3-index] = byte(value)
			}
		}
		return ip.String()
	}
	if len(hexAddress) != 8 {
		return hexAddress
	}
	ip := make(net.IP, 4)
	for index := 0; index < 4; index++ {
		value, err := strconv.ParseUint(hexAddress[index*2:index*2+2], 16, 8)
		if err != nil {
			return hexAddress
		}
		ip[3-index] = byte(value)
	}
	return ip.String()
}
