// Package installer tests the shell Installer (deploy/install.sh) from Go.
package installer

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/quick"

	"github.com/itecho23/1nas-tools/internal/version"
)

// installScript returns the absolute path of deploy/install.sh.
func installScript(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "..", "deploy", "install.sh"))
	if err != nil {
		t.Fatalf("解析脚本路径失败: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("找不到 %s: %v", path, err)
	}
	return path
}

// dashVersionCmp loads version_cmp from install.sh (INSTALLER_SOURCED=1 skips
// main) and returns its output for a and b.
func dashVersionCmp(t *testing.T, dash, script, a, b string) string {
	t.Helper()
	cmd := exec.Command(dash, "-c", `. "$1"; version_cmp "$2" "$3"`, "sh", script, a, b)
	cmd.Env = append(os.Environ(), "INSTALLER_SOURCED=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("dash 调用 version_cmp(%q, %q) 失败: %v", a, b, err)
	}
	return strings.TrimSpace(string(out))
}

// randomVersion derives a valid semantic version from seed.
func randomVersion(seed uint64) string {
	var b strings.Builder
	if seed&1 == 1 {
		b.WriteString("v")
	}
	fmt.Fprintf(&b, "%d.%d.%d", (seed>>3)%10, (seed>>7)%20, (seed>>11)%30)
	if seed&0x80 != 0 {
		b.WriteString("-")
		count := int((seed>>13)%3) + 1
		for i := 0; i < count; i++ {
			if i > 0 {
				b.WriteString(".")
			}
			ident := (seed >> (17 + 4*uint(i))) % 5
			if ident == 0 {
				fmt.Fprintf(&b, "%d", (seed>>(23+4*uint(i)))%12)
				continue
			}
			switch ident {
			case 1:
				b.WriteString("rc")
			case 2:
				b.WriteString("alpha")
			case 3:
				b.WriteString("beta")
			default:
				b.WriteString("dev")
			}
		}
	}
	if seed&0x100 != 0 {
		fmt.Fprintf(&b, "+build.%d", (seed>>29)%1000)
	}
	return b.String()
}

// TestVersionCmpKnownExamples pins the cases that matter for update decisions.
func TestVersionCmpKnownExamples(t *testing.T) {
	dash, err := exec.LookPath("dash")
	if err != nil {
		t.Skip("dash 不可用，跳过 Installer 版本比较测试")
	}
	script := installScript(t)
	cases := []struct{ a, b, want string }{
		{"0.4.0", "0.3.2", "1"},
		{"0.3.2", "0.4.0", "-1"},
		{"0.4.0", "0.4.0", "0"},
		{"v0.4.0", "0.4.0", "0"},
		{"0.4.0-rc.1", "0.4.0", "-1"},
		{"0.4.0-rc.2", "0.4.0-rc.10", "-1"},
		{"0.4.0-alpha", "0.4.0-beta", "-1"},
		{"0.4.0-1", "0.4.0-alpha", "-1"},
		{"0.4.0-alpha", "0.4.0-alpha.1", "-1"},
		{"1.0.0", "0.99.99", "1"},
		{"0.4.0+build.5", "0.4.0", "0"},
	}
	for _, tc := range cases {
		if got := dashVersionCmp(t, dash, script, tc.a, tc.b); got != tc.want {
			t.Errorf("version_cmp(%q, %q) = %s, want %s", tc.a, tc.b, got, tc.want)
		}
	}
}

// TestVersionCmpProperty compares the shell implementation with
// version.CompareSemver for random version pairs.
//
// Feature: docker-and-native-linux-install, Property 8: Installer 版本比较与 Go 实现一致
func TestVersionCmpProperty(t *testing.T) {
	dash, err := exec.LookPath("dash")
	if err != nil {
		t.Skip("dash 不可用，跳过 Property 8 测试（CI 安装 dash 后运行）")
	}
	script := installScript(t)
	property := func(seed uint64) bool {
		a := randomVersion(seed)
		b := randomVersion(seed*6364136223846793005 + 1442695040888963407)
		want, err := version.CompareSemver(a, b)
		if err != nil {
			t.Errorf("生成的版本不合法: %q, %q: %v", a, b, err)
			return false
		}
		got := dashVersionCmp(t, dash, script, a, b)
		if got != fmt.Sprint(want) {
			t.Errorf("version_cmp(%q, %q) = %s, Go 为 %d", a, b, got, want)
			return false
		}
		return true
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}
