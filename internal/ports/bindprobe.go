package ports

import (
	"net"
	"strconv"
	"strings"
)

// CheckLocalPortBusy probes whether a host port is currently bound by a local
// process using a non-destructive bind-and-close check. It is particularly
// useful on macOS and other non-Linux hosts where /proc/net/tcp is absent and
// system services (e.g. AirPlay Receiver on ports 5000/7000) listen on the host.
func CheckLocalPortBusy(protocol, bindIP string, port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	proto := NormalizeProtocol(protocol)
	ip := strings.TrimSpace(bindIP)
	if ip == "" {
		ip = "0.0.0.0"
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(port))

	switch proto {
	case ProtocolUDP:
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return true
		}
		_ = pc.Close()
		return false
	default:
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return true
		}
		_ = ln.Close()
		// On macOS a service bound to 127.0.0.1 or ::1 may allow binding
		// 0.0.0.0 separately, yet Docker port publishing to 0.0.0.0 will still
		// collide on loopback. Check loopback as well when binding wildcard.
		if ip == "0.0.0.0" || ip == "::" {
			ln4, err4 := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err4 != nil {
				return true
			}
			_ = ln4.Close()
		}
		return false
	}
}
