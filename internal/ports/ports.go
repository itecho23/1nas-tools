// Package ports collects host port usage from the Docker daemon and the host
// proc filesystem, then allocates free host ports with conflict detection.
package ports

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Protocol values used by the port allocator.
const (
	ProtocolTCP = "tcp"
	ProtocolUDP = "udp"
)

// DefaultRangeStart and DefaultRangeEnd bound the automatic allocation range.
// The range avoids the Linux ephemeral range (32768-60999).
const (
	DefaultRangeStart = 20000
	DefaultRangeEnd   = 29999
)

// Binding is one port that is already in use or reserved.
type Binding struct {
	Port     int    "json:\"port\""
	Protocol string "json:\"protocol\""
	IP       string "json:\"ip,omitempty\""
	Source   string "json:\"source,omitempty\""
	Owner    string "json:\"owner,omitempty\""
}

// Snapshot is one collection of port bindings.
type Snapshot struct {
	Bindings    []Binding "json:\"bindings\""
	Warnings    []string  "json:\"warnings,omitempty\""
	CollectedAt time.Time "json:\"collectedAt\""
}

// CollectOptions configures a port usage collection.
type CollectOptions struct {
	HostRoot   string
	DockerHost string
	PlatformID string
	Reserved   []Binding
	SkipProc   bool
	SkipDocker bool
}

// Collect gathers Docker published ports, host listening ports, explicit
// reserved ports and platform reserved ports. Sources that are unavailable
// become warnings instead of fatal errors.
func Collect(ctx context.Context, opts CollectOptions) *Snapshot {
	snapshot := &Snapshot{
		Bindings:    []Binding{},
		Warnings:    []string{},
		CollectedAt: time.Now().UTC(),
	}
	if !opts.SkipProc && strings.TrimSpace(opts.HostRoot) != "" {
		procBindings, err := CollectProcPorts(opts.HostRoot)
		if err != nil {
			snapshot.Warnings = append(snapshot.Warnings, "读取宿主监听端口失败："+err.Error())
		} else {
			snapshot.Bindings = append(snapshot.Bindings, procBindings...)
		}
	}
	if !opts.SkipDocker && strings.TrimSpace(opts.DockerHost) != "" {
		dockerBindings, err := CollectDockerPorts(ctx, opts.DockerHost)
		if err != nil {
			snapshot.Warnings = append(snapshot.Warnings, "读取 Docker 已发布端口失败："+err.Error())
		} else {
			snapshot.Bindings = append(snapshot.Bindings, dockerBindings...)
		}
	}
	for _, binding := range opts.Reserved {
		binding.Source = "reserved"
		snapshot.Bindings = append(snapshot.Bindings, normalizeBinding(binding))
	}
	for _, binding := range ReservedForPlatform(opts.PlatformID) {
		snapshot.Bindings = append(snapshot.Bindings, binding)
	}
	snapshot.Bindings = dedupeBindings(snapshot.Bindings)
	return snapshot
}

// ReservedForPlatform returns the ports reserved by a platform package.
func ReservedForPlatform(platformID string) []Binding {
	portsByPlatform := map[string][]int{
		"synology": {80, 443, 5000, 5001},
		"istoreos": {53, 80, 443},
		"openwrt":  {53, 80, 443},
		"fnos":     {80, 443},
		"unraid":   {80, 443},
		"truenas":  {80, 443},
	}
	reserved := portsByPlatform[strings.ToLower(strings.TrimSpace(platformID))]
	bindings := make([]Binding, 0, len(reserved))
	for _, port := range reserved {
		bindings = append(bindings, Binding{Port: port, Protocol: ProtocolTCP, Source: "platform", Owner: "platform:" + platformID})
	}
	return bindings
}

// NormalizeProtocol maps app-facing protocol names to tcp or udp.
func NormalizeProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "http", "https", "tcp", "tcp6":
		return ProtocolTCP
	case "udp", "udp6":
		return ProtocolUDP
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// Conflicts returns all bindings that conflict with the requested port.
func (s *Snapshot) Conflicts(port int, protocol, ip string) []Binding {
	if s == nil {
		return nil
	}
	return conflictsIn(s.Bindings, port, protocol, ip)
}

// IsFree reports whether a host port is free.
func (s *Snapshot) IsFree(port int, protocol, ip string) bool {
	return len(s.Conflicts(port, protocol, ip)) == 0
}

// Suggestion is the result of checking one preferred port.
type Suggestion struct {
	HostPort int    "json:\"hostPort\""
	Conflict bool   "json:\"conflict\""
	Message  string "json:\"message\""
}

// Suggest checks a preferred port and proposes the next free port on conflict.
func (s *Snapshot) Suggest(prefer int, protocol, ip string) Suggestion {
	protocol = NormalizeProtocol(protocol)
	if prefer < 1 || prefer > 65535 {
		return Suggestion{HostPort: prefer, Conflict: true, Message: fmt.Sprintf("端口 %d 不合法", prefer)}
	}
	if s.IsFree(prefer, protocol, ip) {
		return Suggestion{HostPort: prefer, Message: fmt.Sprintf("端口 %d/%s 可用", prefer, protocol)}
	}
	owner := describeConflict(s.Conflicts(prefer, protocol, ip))
	next := s.NextAvailable(prefer, protocol, ip)
	if next == 0 {
		return Suggestion{HostPort: prefer, Conflict: true, Message: fmt.Sprintf("端口 %d/%s 已被%s占用，且没有找到可用端口", prefer, protocol, owner)}
	}
	return Suggestion{
		HostPort: next,
		Conflict: true,
		Message:  fmt.Sprintf("端口 %d/%s 已被%s占用，建议改用 %d", prefer, protocol, owner, next),
	}
}

// NextAvailable returns the next free port after start, or 0 when exhausted.
func (s *Snapshot) NextAvailable(start int, protocol, ip string) int {
	if s == nil {
		return 0
	}
	return nextFreeAfter(s.Bindings, start, NormalizeProtocol(protocol), ip)
}

// Clone returns a deep copy of the snapshot.
func (s *Snapshot) Clone() *Snapshot {
	if s == nil {
		return &Snapshot{Bindings: []Binding{}, Warnings: []string{}}
	}
	clone := &Snapshot{
		Bindings:    append([]Binding(nil), s.Bindings...),
		Warnings:    append([]string(nil), s.Warnings...),
		CollectedAt: s.CollectedAt,
	}
	return clone
}

func normalizeBinding(binding Binding) Binding {
	binding.Protocol = NormalizeProtocol(binding.Protocol)
	if binding.Protocol == "" {
		binding.Protocol = ProtocolTCP
	}
	binding.IP = strings.TrimSpace(binding.IP)
	return binding
}

func dedupeBindings(bindings []Binding) []Binding {
	seen := map[string]bool{}
	out := make([]Binding, 0, len(bindings))
	for _, binding := range bindings {
		binding = normalizeBinding(binding)
		if binding.Port < 1 || binding.Port > 65535 {
			continue
		}
		key := bindingKey(binding.Port, binding.Protocol, binding.IP, binding.Owner)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, binding)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Port != out[j].Port {
			return out[i].Port < out[j].Port
		}
		if out[i].Protocol != out[j].Protocol {
			return out[i].Protocol < out[j].Protocol
		}
		return out[i].IP < out[j].IP
	})
	return out
}

func bindingKey(port int, protocol, ip, owner string) string {
	return protocol + ":" + strconv.Itoa(port) + ":" + ip + ":" + owner
}

func conflictsIn(bindings []Binding, port int, protocol, ip string) []Binding {
	protocol = NormalizeProtocol(protocol)
	var matches []Binding
	for _, binding := range bindings {
		if binding.Port != port {
			continue
		}
		if NormalizeProtocol(binding.Protocol) != protocol {
			continue
		}
		if !ipOverlaps(binding.IP, ip) {
			continue
		}
		matches = append(matches, binding)
	}
	return matches
}

func ipOverlaps(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if left == "" || right == "" {
		return true
	}
	leftIP := net.ParseIP(left)
	rightIP := net.ParseIP(right)
	if leftIP == nil || rightIP == nil {
		return left == right
	}
	if leftIP.IsUnspecified() || rightIP.IsUnspecified() {
		return true
	}
	return leftIP.Equal(rightIP)
}

func describeConflict(bindings []Binding) string {
	if len(bindings) == 0 {
		return "未知服务"
	}
	binding := bindings[0]
	switch {
	case binding.Owner != "":
		return "「" + binding.Owner + "」"
	case binding.Source != "":
		return " " + binding.Source + " "
	default:
		return "其他服务"
	}
}

func nextFreeAfter(bindings []Binding, start int, protocol, ip string) int {
	if start < 0 {
		start = 0
	}
	limit := start + 1000
	if limit > 65535 {
		limit = 65535
	}
	for candidate := start + 1; candidate <= limit; candidate++ {
		if len(conflictsIn(bindings, candidate, protocol, ip)) == 0 {
			return candidate
		}
	}
	return 0
}

func nextFreeInRange(bindings []Binding, start, end int, protocol, ip string) int {
	if start < 1 {
		start = DefaultRangeStart
	}
	if end < start || end > 65535 {
		end = DefaultRangeEnd
	}
	for candidate := start; candidate <= end; candidate++ {
		if len(conflictsIn(bindings, candidate, protocol, ip)) == 0 {
			return candidate
		}
	}
	return 0
}
