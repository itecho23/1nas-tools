package ports

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const procHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

func TestParseProcNetTCP(t *testing.T) {
	data := []byte(procHeader +
		"   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000 0 123 1\n" +
		"   1: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0 0 124 1\n" +
		"   2: 0100007F:1F90 0100007F:1234 01 00000000:00000000 00:00000000 00000000     0 0 125 1\n")
	bindings, err := ParseProcNet(data, "tcp", false)
	if err != nil {
		t.Fatalf("ParseProcNet: %v", err)
	}
	if len(bindings) != 2 {
		t.Fatalf("绑定数 = %d, want 2: %+v", len(bindings), bindings)
	}
	if bindings[0].Port != 22 || bindings[0].IP != "0.0.0.0" {
		t.Fatalf("bindings[0] = %+v", bindings[0])
	}
	if bindings[1].Port != 8080 || bindings[1].IP != "127.0.0.1" {
		t.Fatalf("bindings[1] = %+v", bindings[1])
	}
	if bindings[1].Protocol != ProtocolTCP || bindings[1].Source != "proc" {
		t.Fatalf("bindings[1] = %+v", bindings[1])
	}
}

func TestParseProcNetIPv6AndUDP(t *testing.T) {
	tcp6 := []byte(procHeader +
		"   0: 00000000000000000000000000000000:0050 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 1 1\n")
	bindings, err := ParseProcNet(tcp6, "tcp6", true)
	if err != nil {
		t.Fatalf("ParseProcNet tcp6: %v", err)
	}
	if len(bindings) != 1 || bindings[0].Port != 80 || bindings[0].IP != "::" {
		t.Fatalf("tcp6 bindings = %+v", bindings)
	}

	udp := []byte(procHeader +
		"   0: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000 0 0 2 1\n")
	bindings, err = ParseProcNet(udp, "udp", false)
	if err != nil {
		t.Fatalf("ParseProcNet udp: %v", err)
	}
	if len(bindings) != 1 || bindings[0].Port != 53 || bindings[0].Protocol != ProtocolUDP {
		t.Fatalf("udp bindings = %+v", bindings)
	}
}

func TestCollectProcPorts(t *testing.T) {
	root := t.TempDir()
	netDir := filepath.Join(root, "proc", "1", "net")
	if err := os.MkdirAll(netDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"tcp":  procHeader + "   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 1 1\n",
		"tcp6": procHeader + "   0: 00000000000000000000000000000000:0050 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 2 1\n",
		"udp":  procHeader + "   0: 00000000:0035 00000000:0000 07 00000000:00000000 00:00000000 00000000 0 0 3 1\n",
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(netDir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bindings, err := CollectProcPorts(root)
	if err != nil {
		t.Fatalf("CollectProcPorts: %v", err)
	}
	if len(bindings) != 3 {
		t.Fatalf("绑定数 = %d, want 3: %+v", len(bindings), bindings)
	}
	if _, err := CollectProcPorts(t.TempDir()); err == nil {
		t.Fatal("缺少 proc/1/net 时应报错")
	}
}

func TestSnapshotSuggest(t *testing.T) {
	snapshot := &Snapshot{Bindings: []Binding{
		{Port: 8080, Protocol: ProtocolTCP, IP: "0.0.0.0", Source: "docker", Owner: "qbittorrent"},
	}}
	suggestion := snapshot.Suggest(8080, "http", "127.0.0.1")
	if !suggestion.Conflict || suggestion.HostPort != 8081 {
		t.Fatalf("Suggest = %+v", suggestion)
	}
	if !strings.Contains(suggestion.Message, "qbittorrent") {
		t.Fatalf("冲突提示缺少占用者: %q", suggestion.Message)
	}
	free := snapshot.Suggest(9000, "tcp", "127.0.0.1")
	if free.Conflict || free.HostPort != 9000 {
		t.Fatalf("Suggest free = %+v", free)
	}
	if !snapshot.IsFree(9000, "tcp", "127.0.0.1") {
		t.Fatal("9000 应为空闲端口")
	}
	if !snapshot.IsFree(8080, "udp", "127.0.0.1") {
		t.Fatal("8080/udp 与 8080/tcp 不应互相冲突")
	}
}

func TestAllocatorAllocatesAndResolvesConflicts(t *testing.T) {
	snapshot := &Snapshot{Bindings: []Binding{
		{Port: 8080, Protocol: ProtocolTCP, IP: "0.0.0.0", Owner: "old-qb"},
	}}
	allocator := NewAllocator(snapshot, AllocatorOptions{DefaultBindIP: "127.0.0.1"})
	allocations, err := allocator.Allocate([]Request{
		{Name: "web", ContainerPort: 8080, Prefer: 8080, Protocol: "http"},
		{Name: "metrics", ContainerPort: 9000, Protocol: "tcp"},
	})
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if allocations[0].HostPort != 8081 || !allocations[0].Suggested {
		t.Fatalf("web allocation = %+v", allocations[0])
	}
	if allocations[1].HostPort < DefaultRangeStart || allocations[1].HostPort > DefaultRangeEnd {
		t.Fatalf("metrics allocation = %+v", allocations[1])
	}
	if allocator.Snapshot().IsFree(8081, "tcp", "127.0.0.1") {
		t.Fatal("8081 应已被 allocator 预留")
	}
}

func TestAllocatorFixedConflictIsAtomic(t *testing.T) {
	snapshot := &Snapshot{Bindings: []Binding{{Port: 8080, Protocol: ProtocolTCP, IP: "0.0.0.0", Owner: "old-qb"}}}
	allocator := NewAllocator(snapshot, AllocatorOptions{DefaultBindIP: "127.0.0.1"})
	_, err := allocator.Allocate([]Request{
		{Name: "ok", ContainerPort: 9000, Prefer: 9000, Protocol: "tcp"},
		{Name: "fixed", ContainerPort: 8080, Prefer: 8080, Protocol: "tcp", Fixed: true},
	})
	if err == nil {
		t.Fatal("固定端口冲突应报错")
	}
	if !strings.Contains(err.Error(), "固定端口") {
		t.Fatalf("err = %v", err)
	}
	if allocator.Snapshot().IsFree(9000, "tcp", "127.0.0.1") == false {
		t.Fatal("失败批次不应预留 9000")
	}
}

func TestAllocatorBindIP(t *testing.T) {
	snapshot := &Snapshot{Bindings: []Binding{
		{Port: 8080, Protocol: ProtocolTCP, IP: "127.0.0.1", Owner: "loopback-service"},
	}}
	allocator := NewAllocator(snapshot, AllocatorOptions{DefaultBindIP: "127.0.0.1"})
	allocations, err := allocator.Allocate([]Request{
		{Name: "lan", ContainerPort: 8080, Prefer: 8080, Protocol: "tcp", BindIP: "192.168.1.5"},
	})
	if err != nil {
		t.Fatalf("不同具体 IP 不应冲突: %v", err)
	}
	if allocations[0].HostPort != 8080 || allocations[0].BindIP != "192.168.1.5" {
		t.Fatalf("allocation = %+v", allocations[0])
	}
	loopback := NewAllocator(snapshot, AllocatorOptions{DefaultBindIP: "127.0.0.1"})
	if _, err := loopback.Allocate([]Request{{Name: "loop", ContainerPort: 8080, Prefer: 8080, Protocol: "tcp", Fixed: true}}); err == nil {
		t.Fatal("相同 IP 的固定端口应冲突")
	}
	if _, err := loopback.Allocate([]Request{{Name: "any", ContainerPort: 8080, Prefer: 9000, Protocol: "tcp", BindIP: "0.0.0.0"}}); err == nil {
		t.Fatal("0.0.0.0 未确认时应报错")
	}
	allowed := NewAllocator(nil, AllocatorOptions{DefaultBindIP: "127.0.0.1", AllowAnyBind: true})
	allocations, err = allowed.Allocate([]Request{{Name: "any", ContainerPort: 8080, Prefer: 9000, Protocol: "tcp", BindIP: "0.0.0.0"}})
	if err != nil || allocations[0].BindIP != "0.0.0.0" {
		t.Fatalf("allow any: %+v, %v", allocations, err)
	}
}

func TestAllocatorHostNetwork(t *testing.T) {
	snapshot := &Snapshot{Bindings: []Binding{{Port: 8080, Protocol: ProtocolTCP, IP: "0.0.0.0"}}}
	allocator := NewAllocator(snapshot, AllocatorOptions{})
	allocations, err := allocator.Allocate([]Request{{Name: "hostnet", ContainerPort: 8080, Protocol: "tcp", HostNetwork: true}})
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	if !allocations[0].Conflict || allocations[0].HostPort != 0 {
		t.Fatalf("host network allocation = %+v", allocations[0])
	}
}

func TestCollectDockerPorts(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/containers/json" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("all") != "1" {
			t.Errorf("all query = %q", r.URL.Query().Get("all"))
		}
		fmt.Fprint(w, `[
  {"Names":["/qbittorrent"],"Labels":{"io.app-panel.instance":"inst_qb"},"Ports":[
    {"IP":"0.0.0.0","PrivatePort":8080,"PublicPort":8080,"Type":"tcp"},
    {"IP":"","PrivatePort":8081,"PublicPort":0,"Type":"tcp"}
  ]},
  {"Names":["/other"],"Labels":{},"Ports":[{"IP":"127.0.0.1","PrivatePort":3000,"PublicPort":3000,"Type":"tcp"}]}
]`)
	}))
	defer server.Close()
	bindings, err := CollectDockerPorts(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("CollectDockerPorts: %v", err)
	}
	if len(bindings) != 2 {
		t.Fatalf("绑定数 = %d: %+v", len(bindings), bindings)
	}
	if bindings[0].Port != 3000 || bindings[0].Owner != "other" {
		t.Fatalf("bindings[0] = %+v", bindings[0])
	}
	if bindings[1].Port != 8080 || bindings[1].Owner != "inst_qb" {
		t.Fatalf("bindings[1] = %+v", bindings[1])
	}
}

func TestCollectAggregatesSources(t *testing.T) {
	root := t.TempDir()
	netDir := filepath.Join(root, "proc", "1", "net")
	if err := os.MkdirAll(netDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tcpData := procHeader + "   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000 0 0 1 1\n"
	if err := os.WriteFile(filepath.Join(netDir, "tcp"), []byte(tcpData), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot := Collect(context.Background(), CollectOptions{
		HostRoot:   root,
		PlatformID: "synology",
		Reserved:   []Binding{{Port: 9090, Protocol: "tcp"}},
	})
	if len(snapshot.Bindings) != 6 {
		t.Fatalf("绑定数 = %d: %+v", len(snapshot.Bindings), snapshot.Bindings)
	}
	seen := map[int]bool{}
	for _, binding := range snapshot.Bindings {
		seen[binding.Port] = true
	}
	for _, port := range []int{8080, 9090, 5000} {
		if !seen[port] {
			t.Errorf("缺少端口 %d: %+v", port, snapshot.Bindings)
		}
	}
}

func TestReservedForPlatform(t *testing.T) {
	bindings := ReservedForPlatform("synology")
	if len(bindings) != 4 {
		t.Fatalf("synology reserved = %+v", bindings)
	}
	if len(ReservedForPlatform("unknown")) != 0 {
		t.Fatal("未知平台不应返回保留端口")
	}
}
