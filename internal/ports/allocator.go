package ports

import (
	"fmt"
	"net"
	"strings"
	"sync"
)

// Error codes returned by the allocator.
const (
	CodePortConflict   = "E_PORT_CONFLICT"
	CodePortInvalid    = "E_PORT_INVALID"
	CodePortExhausted  = "E_PORT_EXHAUSTED"
	CodeBindAnyConfirm = "E_BIND_ANY_CONFIRM"
	CodeBindIPInvalid  = "E_BIND_IP_INVALID"
)

// Error is a structured port allocation error.
type Error struct {
	Code     string "json:\"code\""
	Message  string "json:\"message\""
	Port     int    "json:\"port,omitempty\""
	Protocol string "json:\"protocol,omitempty\""
}

func (err *Error) Error() string { return err.Message }

// Request asks the allocator for one host port.
type Request struct {
	Name          string
	ContainerPort int
	Prefer        int
	Protocol      string
	BindIP        string
	Fixed         bool
	HostNetwork   bool
}

// Allocation is one resolved port mapping.
type Allocation struct {
	Name          string "json:\"name\""
	HostPort      int    "json:\"hostPort\""
	ContainerPort int    "json:\"containerPort\""
	Protocol      string "json:\"protocol\""
	BindIP        string "json:\"bindIp\""
	Requested     int    "json:\"requested,omitempty\""
	Suggested     bool   "json:\"suggested\""
	Conflict      bool   "json:\"conflict\""
	Message       string "json:\"message,omitempty\""
}

// AllocatorOptions configures an Allocator.
type AllocatorOptions struct {
	DefaultBindIP string
	AllowAnyBind  bool
	RangeStart    int
	RangeEnd      int
}

// Allocator serialises port allocation with a host level mutex.
type Allocator struct {
	mu            sync.Mutex
	bindings      []Binding
	defaultBindIP string
	allowAnyBind  bool
	rangeStart    int
	rangeEnd      int
}

// NewAllocator builds an allocator seeded with currently used ports.
func NewAllocator(snapshot *Snapshot, opts AllocatorOptions) *Allocator {
	defaultBindIP := strings.TrimSpace(opts.DefaultBindIP)
	if defaultBindIP == "" {
		defaultBindIP = "127.0.0.1"
	}
	rangeStart := opts.RangeStart
	if rangeStart < 1 {
		rangeStart = DefaultRangeStart
	}
	rangeEnd := opts.RangeEnd
	if rangeEnd < rangeStart || rangeEnd > 65535 {
		rangeEnd = DefaultRangeEnd
	}
	allocator := &Allocator{
		defaultBindIP: defaultBindIP,
		allowAnyBind:  opts.AllowAnyBind,
		rangeStart:    rangeStart,
		rangeEnd:      rangeEnd,
	}
	if snapshot != nil {
		allocator.bindings = append([]Binding(nil), snapshot.Bindings...)
	}
	return allocator
}

// Snapshot returns a copy of the allocator's current view.
func (a *Allocator) Snapshot() *Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return &Snapshot{Bindings: append([]Binding(nil), a.bindings...)}
}

// Allocate resolves all requests atomically. If any request fails, no port is
// reserved.
func (a *Allocator) Allocate(requests []Request) ([]Allocation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	working := append([]Binding(nil), a.bindings...)
	allocations := make([]Allocation, 0, len(requests))
	for _, request := range requests {
		allocation, next, err := allocateOne(working, request, a.defaultBindIP, a.allowAnyBind, a.rangeStart, a.rangeEnd)
		if err != nil {
			return nil, err
		}
		allocations = append(allocations, allocation)
		working = next
	}
	a.bindings = working
	return allocations, nil
}

// Reserve marks existing bindings as used, for example after recovering
// instances from the database.
func (a *Allocator) Reserve(bindings ...Binding) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	working := append([]Binding(nil), a.bindings...)
	for _, binding := range bindings {
		binding = normalizeBinding(binding)
		if binding.Port < 1 || binding.Port > 65535 {
			return &Error{Code: CodePortInvalid, Message: fmt.Sprintf("端口 %d 不合法", binding.Port), Port: binding.Port}
		}
		if len(conflictsIn(working, binding.Port, binding.Protocol, binding.IP)) > 0 {
			return &Error{Code: CodePortConflict, Message: fmt.Sprintf("端口 %d/%s 已被占用", binding.Port, binding.Protocol), Port: binding.Port, Protocol: binding.Protocol}
		}
		working = append(working, binding)
	}
	a.bindings = working
	return nil
}

// Release removes one binding from the allocator view.
func (a *Allocator) Release(port int, protocol, ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	protocol = NormalizeProtocol(protocol)
	kept := a.bindings[:0]
	for _, binding := range a.bindings {
		if binding.Port == port && NormalizeProtocol(binding.Protocol) == protocol && strings.TrimSpace(binding.IP) == strings.TrimSpace(ip) {
			continue
		}
		kept = append(kept, binding)
	}
	a.bindings = kept
}

func allocateOne(bindings []Binding, request Request, defaultBindIP string, allowAny bool, rangeStart, rangeEnd int) (Allocation, []Binding, error) {
	if strings.TrimSpace(request.Name) == "" {
		return Allocation{}, nil, &Error{Code: CodePortInvalid, Message: "端口请求缺少名称"}
	}
	if request.ContainerPort < 1 || request.ContainerPort > 65535 {
		return Allocation{}, nil, &Error{Code: CodePortInvalid, Message: fmt.Sprintf("%s 的容器端口 %d 不合法", request.Name, request.ContainerPort), Port: request.ContainerPort}
	}
	protocol := NormalizeProtocol(request.Protocol)
	if protocol != ProtocolTCP && protocol != ProtocolUDP {
		return Allocation{}, nil, &Error{Code: CodePortInvalid, Message: fmt.Sprintf("%s 的协议 %q 不受支持", request.Name, request.Protocol), Protocol: request.Protocol}
	}
	allocation := Allocation{
		Name:          request.Name,
		ContainerPort: request.ContainerPort,
		Protocol:      protocol,
		Requested:     request.Prefer,
	}
	if request.HostNetwork {
		conflicts := conflictsIn(bindings, request.ContainerPort, protocol, "")
		if len(conflicts) > 0 {
			allocation.Conflict = true
			allocation.Message = fmt.Sprintf("host network 模式下容器端口 %d/%s 与%s冲突", request.ContainerPort, protocol, describeConflict(conflicts))
			return allocation, bindings, nil
		}
		allocation.Message = fmt.Sprintf("host network 模式下容器端口 %d/%s 未被宿主占用", request.ContainerPort, protocol)
		return allocation, bindings, nil
	}
	bindIP, err := normalizeBindIP(request.BindIP, defaultBindIP, allowAny)
	if err != nil {
		return Allocation{}, nil, err
	}
	allocation.BindIP = bindIP
	if request.Prefer < 0 || request.Prefer > 65535 {
		return Allocation{}, nil, &Error{Code: CodePortInvalid, Message: fmt.Sprintf("%s 的建议端口 %d 不合法", request.Name, request.Prefer), Port: request.Prefer}
	}
	hostPort := request.Prefer
	if hostPort == 0 {
		hostPort = nextFreeInRange(bindings, rangeStart, rangeEnd, protocol, bindIP)
		if hostPort == 0 {
			return Allocation{}, nil, &Error{Code: CodePortExhausted, Message: fmt.Sprintf("%s 没有可自动分配的端口", request.Name)}
		}
		allocation.Suggested = true
		allocation.Message = fmt.Sprintf("%s 未指定宿主端口，已自动分配 %d/%s", request.Name, hostPort, protocol)
	} else if conflicts := conflictsIn(bindings, hostPort, protocol, bindIP); len(conflicts) > 0 {
		if request.Fixed {
			return Allocation{}, nil, &Error{
				Code:     CodePortConflict,
				Message:  fmt.Sprintf("%s 的固定端口 %d/%s 已被%s占用", request.Name, hostPort, protocol, describeConflict(conflicts)),
				Port:     hostPort,
				Protocol: protocol,
			}
		}
		next := nextFreeAfter(bindings, hostPort, protocol, bindIP)
		if next == 0 {
			return Allocation{}, nil, &Error{Code: CodePortExhausted, Message: fmt.Sprintf("%s 建议端口 %d/%s 冲突且没有可用端口", request.Name, hostPort, protocol), Port: hostPort, Protocol: protocol}
		}
		allocation.Suggested = true
		allocation.Message = fmt.Sprintf("%s 建议端口 %d/%s 已被%s占用，已改用 %d", request.Name, hostPort, protocol, describeConflict(conflicts), next)
		hostPort = next
	} else {
		allocation.Message = fmt.Sprintf("%s 使用端口 %d/%s", request.Name, hostPort, protocol)
	}
	allocation.HostPort = hostPort
	binding := Binding{Port: hostPort, Protocol: protocol, IP: bindIP, Source: "allocated", Owner: request.Name}
	return allocation, append(bindings, binding), nil
}

func normalizeBindIP(raw, fallback string, allowAny bool) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = strings.TrimSpace(fallback)
	}
	ip := net.ParseIP(value)
	if ip == nil {
		return "", &Error{Code: CodeBindIPInvalid, Message: fmt.Sprintf("绑定 IP %q 不合法", value)}
	}
	if ip.IsUnspecified() {
		if !allowAny {
			return "", &Error{Code: CodeBindAnyConfirm, Message: "绑定 0.0.0.0/:: 会暴露到所有网卡，需要显式确认"}
		}
		if ip.To4() != nil {
			return "0.0.0.0", nil
		}
		return "::", nil
	}
	return value, nil
}
