package catalog

import (
	"strings"
	"testing"
)

func compatBaseApp() App {
	return App{
		ID:          "demo",
		Name:        "Demo",
		Version:     "1.0.0",
		Category:    "media",
		Description: "演示应用",
		Tags:        []string{"demo"},
		Icon:        "icon.svg",
		Arch:        []string{"amd64", "arm64"},
		MinMemoryMB: 512,
		Requires:    Requires{DockerAPI: ">=1.41"},
		Ports: map[string]Port{
			"web": {Container: 80, Prefer: 8080, Protocol: "http", Bind: "lan", Show: true},
		},
		Mounts: map[string]Mount{
			"config": {Target: "/config", Type: "bind", Default: "${APPDATA}/demo", Mode: "rw", Required: true, Create: true},
			"media":  {Target: "/media", Type: "bind", Default: "${STORAGE}/media", Mode: "rw", Required: true},
			"data":   {Target: "/data", Type: "bind", Default: "/srv/demo", Mode: "ro", Required: true},
		},
		Env:    map[string]EnvVar{"TZ": {Type: "string", Default: "Asia/Shanghai"}},
		Risks:  []Risk{},
		Health: Health{Type: "http", Port: "web", Path: "/", Timeout: "60s"},
		Backup: Backup{Paths: []string{"config"}},
	}
}

func goodHost() HostInfo {
	return HostInfo{
		Arch:        "amd64",
		PlatformID:  "debian",
		Docker:      DockerInfo{Available: true, Version: "27.0.0", APIVersion: "1.43"},
		Memory:      MemoryInfo{TotalBytes: 8 * 1024 * 1024 * 1024, AvailableBytes: 4 * 1024 * 1024 * 1024},
		PortsKnown:  true,
		DataRoot:    "/volume1/app-panel",
		StorageRoot: "/volume1",
		ProbePath: func(string) PathState {
			return PathState{Exists: true, Writable: true}
		},
	}
}

func hasCode(compat Compatibility, code string) bool {
	for _, reason := range compat.Reasons {
		if reason.Code == code {
			return true
		}
	}
	return false
}

func findCheck(compat Compatibility, id string) *Check {
	for i := range compat.Checks {
		if compat.Checks[i].ID == id {
			return &compat.Checks[i]
		}
	}
	return nil
}

func TestEvaluateCompatible(t *testing.T) {
	app := compatBaseApp()
	compat := Evaluate(&app, goodHost())
	if compat.Status != CompatibilityCompatible {
		t.Fatalf("status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}
	if compat.Summary.Failed != 0 || compat.Summary.Warnings != 0 {
		t.Fatalf("summary = %+v", compat.Summary)
	}
	if findCheck(compat, "arch") == nil || findCheck(compat, "docker.api") == nil || findCheck(compat, "memory") == nil {
		t.Fatalf("缺少核心检查项: %+v", compat.Checks)
	}
}

func TestEvaluateArchUnsupported(t *testing.T) {
	app := compatBaseApp()
	host := goodHost()
	host.Arch = "arm"
	compat := Evaluate(&app, host)
	if compat.Status != CompatibilityIncompatible {
		t.Fatalf("status = %s", compat.Status)
	}
	if !hasCode(compat, "E_ARCH_UNSUPPORTED") {
		t.Fatalf("reasons = %+v", compat.Reasons)
	}
	if compat.BlockingReason == "" {
		t.Fatal("缺少 blockingReason")
	}
}

func TestEvaluateDockerChecks(t *testing.T) {
	app := compatBaseApp()

	unavailable := goodHost()
	unavailable.Docker = DockerInfo{Available: false}
	compat := Evaluate(&app, unavailable)
	if compat.Status != CompatibilityIncompatible || !hasCode(compat, "E_DOCKER_UNAVAILABLE") {
		t.Fatalf("docker unavailable: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}

	tooOld := goodHost()
	tooOld.Docker.APIVersion = "1.40"
	compat = Evaluate(&app, tooOld)
	if compat.Status != CompatibilityIncompatible || !hasCode(compat, "E_DOCKER_VERSION") {
		t.Fatalf("docker too old: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}

	unknown := goodHost()
	unknown.Docker.APIVersion = ""
	compat = Evaluate(&app, unknown)
	if compat.Status != CompatibilityWarnings || !hasCode(compat, "E_DOCKER_VERSION") {
		t.Fatalf("docker unknown: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}
}

func TestEvaluateMemoryChecks(t *testing.T) {
	app := compatBaseApp()

	lowTotal := goodHost()
	lowTotal.Memory = MemoryInfo{TotalBytes: 256 * 1024 * 1024}
	compat := Evaluate(&app, lowTotal)
	if compat.Status != CompatibilityIncompatible || !hasCode(compat, "E_MEMORY_LOW") {
		t.Fatalf("low total: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}

	lowAvailable := goodHost()
	lowAvailable.Memory.AvailableBytes = 256 * 1024 * 1024
	compat = Evaluate(&app, lowAvailable)
	if compat.Status != CompatibilityWarnings || !hasCode(compat, "E_MEMORY_LOW") {
		t.Fatalf("low available: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}
}

func TestEvaluatePortConflict(t *testing.T) {
	app := compatBaseApp()
	host := goodHost()
	host.Ports = []PortUsage{{Port: 8080, Protocol: "tcp"}}
	compat := Evaluate(&app, host)
	if compat.Status != CompatibilityWarnings {
		t.Fatalf("status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}
	if !hasCode(compat, "E_PORT_CONFLICT") {
		t.Fatalf("reasons = %+v", compat.Reasons)
	}
	check := findCheck(compat, "port.web")
	if check == nil {
		t.Fatal("缺少 port.web 检查")
	}
	suggested, _ := check.Evidence["suggestedPort"].(int)
	if suggested <= 8080 {
		t.Fatalf("suggestedPort = %v", check.Evidence["suggestedPort"])
	}
}

func TestEvaluateFixedPortConflictIsBlocking(t *testing.T) {
	app := compatBaseApp()
	port := app.Ports["web"]
	port.Fixed = true
	app.Ports["web"] = port
	host := goodHost()
	host.Ports = []PortUsage{{Port: 8080, Protocol: "tcp"}}
	compat := Evaluate(&app, host)
	if compat.Status != CompatibilityIncompatible || !hasCode(compat, "E_PORT_CONFLICT") {
		t.Fatalf("status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}
}

func TestEvaluatePathChecks(t *testing.T) {
	app := compatBaseApp()

	missing := goodHost()
	missing.ProbePath = func(string) PathState { return PathState{Exists: false} }
	compat := Evaluate(&app, missing)
	if compat.Status != CompatibilityWarnings || !hasCode(compat, "E_PATH_NOT_FOUND") {
		t.Fatalf("missing path: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}

	notWritable := goodHost()
	notWritable.ProbePath = func(string) PathState { return PathState{Exists: true, Writable: false} }
	compat = Evaluate(&app, notWritable)
	if compat.Status != CompatibilityWarnings || !hasCode(compat, "E_PATH_PERMISSION") {
		t.Fatalf("not writable: status = %s, reasons = %+v", compat.Status, compat.Reasons)
	}

	unresolved := goodHost()
	unresolved.StorageRoot = ""
	compat = Evaluate(&app, unresolved)
	mediaCheck := findCheck(compat, "path.media")
	if mediaCheck == nil || mediaCheck.Status != CheckSkip {
		t.Fatalf("path.media = %+v", mediaCheck)
	}
}

func TestVersionSatisfaction(t *testing.T) {
	cases := []struct {
		current    string
		constraint string
		want       bool
	}{
		{"1.43", ">=1.41", true},
		{"1.40", ">=1.41", false},
		{"1.41.0", ">=1.41", true},
		{"1.41", "<=1.41", true},
		{"2.0", ">1.41", true},
		{"1.43", "1.41", true},
		{"1.43", "==1.43", true},
	}
	for _, testCase := range cases {
		got, err := satisfiesVersion(testCase.current, testCase.constraint)
		if err != nil {
			t.Fatalf("satisfiesVersion(%q, %q): %v", testCase.current, testCase.constraint, err)
		}
		if got != testCase.want {
			t.Errorf("satisfiesVersion(%q, %q) = %v, want %v", testCase.current, testCase.constraint, got, testCase.want)
		}
	}
	if _, _, err := parseConstraint("abc"); err == nil || !strings.Contains(err.Error(), "abc") {
		t.Fatalf("非法约束应报错: %v", err)
	}
}
