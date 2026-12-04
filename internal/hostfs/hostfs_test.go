package hostfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestFS(t *testing.T) (*FS, string) {
	t.Helper()
	root := t.TempDir()
	fs, err := New(Options{
		HostRoot:   root,
		DataDir:    "/data",
		DockerRoot: "/var/lib/docker",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return fs, root
}

func TestValidateHostPath(t *testing.T) {
	for _, valid := range []string{"/volume1/media", "/mnt/downloads/电影", "/srv/app-data"} {
		if got, err := ValidateHostPath(valid); err != nil || got != valid {
			t.Errorf("ValidateHostPath(%q) = %q, %v", valid, got, err)
		}
	}
	invalid := []string{
		"",
		"relative/path",
		"/",
		"/etc/passwd",
		"/proc/1",
		"/sys/class",
		"/dev/null",
		"/boot/vmlinuz",
		"/var/run/docker.sock",
		"/host/volume1",
		"/volume1/../etc",
		"/volume1/a$b",
		"/volume1/a:b",
		" /volume1/media ",
	}
	for _, value := range invalid {
		if _, err := ValidateHostPath(value); err == nil {
			t.Errorf("ValidateHostPath(%q) 应失败", value)
		}
	}
}

func TestTranslateMapsHostRoot(t *testing.T) {
	fs, plan := newTestFS(t)
	got, err := fs.Translate("/volume1/media")
	if err != nil {
		t.Fatalf("Translate: %v", err)
	}
	want := filepath.Join(fs.HostRoot(), "volume1", "media")
	if got != want {
		t.Fatalf("Translate = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, fs.HostRoot()+string(filepath.Separator)) {
		t.Fatalf("Translate 结果不在宿主根目录: %q", got)
	}
	if plan == "" {
		t.Fatal("temp root 不应为空")
	}
}

func TestDockerRootAndDataDirDenied(t *testing.T) {
	root := t.TempDir()
	fs, err := New(Options{HostRoot: root, DataDir: "/data", DockerRoot: "/volume1/docker"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, value := range []string{"/volume1/docker/volumes", "/volume1/docker", "/data/panel", "/data"} {
		if _, err := fs.Translate(value); err == nil {
			t.Errorf("Translate(%q) 应被拒绝", value)
		}
	}
	if _, err := fs.Translate("/volume1/dockerdata"); err != nil {
		t.Errorf("与 Docker 目录同前缀的兄弟目录不应被误杀: %v", err)
	}
}

func TestSymlinkEscapeRejected(t *testing.T) {
	fs, root := newTestFS(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatalf("创建符号链接: %v", err)
	}
	if _, err := fs.Check("/escape/secret.txt"); err == nil {
		t.Fatal("指向宿主根目录之外的符号链接必须被拒绝")
	}
	if _, err := fs.EnsureDir("/escape/new-dir", 0o750, nil); err == nil {
		t.Fatal("通过符号链接创建目录必须被拒绝")
	}
	if _, err := os.Stat(filepath.Join(outside, "new-dir")); !os.IsNotExist(err) {
		t.Fatalf("越界目录不应被创建: %v", err)
	}

	etcLink := filepath.Join(root, "etc-link")
	if err := os.Symlink("/etc", etcLink); err != nil {
		t.Fatalf("创建系统目录符号链接: %v", err)
	}
	if _, err := fs.Check("/etc-link/passwd"); err == nil {
		t.Fatal("解析后落入 /etc 的符号链接必须被拒绝")
	}
}

func TestSymlinkWithinRootAllowed(t *testing.T) {
	fs, root := newTestFS(t)
	real := filepath.Join(root, "volume1", "real")
	if err := os.MkdirAll(real, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root, "volume1", "alias")); err != nil {
		t.Fatal(err)
	}
	info, err := fs.Check("/volume1/alias")
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !info.Exists || info.ResolvedHostPath != "/volume1/real" {
		t.Fatalf("ResolvedHostPath = %q, exists = %v", info.ResolvedHostPath, info.Exists)
	}
}

func TestEnsureDirCreatesExpectedMode(t *testing.T) {
	fs, root := newTestFS(t)
	info, err := fs.EnsureDir("/volume1/appdata/qbittorrent", 0o750, nil)
	if err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	if !info.Exists || !info.IsDir {
		t.Fatalf("EnsureDir 返回 %+v", info)
	}
	stat, err := os.Stat(filepath.Join(root, "volume1", "appdata", "qbittorrent"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := stat.Mode().Perm(); perm != 0o750 {
		t.Fatalf("新建目录权限 = %o, want 750", perm)
	}

	existing := filepath.Join(root, "volume1", "existing")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.EnsureDir("/volume1/existing", 0o700, nil); err != nil {
		t.Fatalf("EnsureDir existing: %v", err)
	}
	stat, err = os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if perm := stat.Mode().Perm(); perm != 0o755 {
		t.Fatalf("已有目录不应被 chmod，权限 = %o", perm)
	}
}

func TestCheckMissingAndWritable(t *testing.T) {
	fs, root := newTestFS(t)
	missing, err := fs.Check("/volume1/missing")
	if err != nil {
		t.Fatalf("Check missing: %v", err)
	}
	if missing.Exists {
		t.Fatal("不存在的路径 Exists 应为 false")
	}
	dir := filepath.Join(root, "volume1", "writable")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := fs.Check("/volume1/writable")
	if err != nil || !info.Exists || !info.Writable {
		t.Fatalf("Check writable = %+v, %v", info, err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	// Root can write to a directory with mode 0500 regardless of the
	// permission bits, so the negative assertion only applies to non-root.
	if os.Geteuid() == 0 {
		t.Log("running as root: skip read-only permission assertion")
		return
	}
	info, err = fs.Check("/volume1/writable")
	if err != nil {
		t.Fatalf("Check readonly: %v", err)
	}
	if info.Writable {
		t.Fatal("只写位为 0 的目录不应报告可写")
	}
}

func TestDiskFree(t *testing.T) {
	fs, root := newTestFS(t)
	if err := os.MkdirAll(filepath.Join(root, "volume1"), 0o755); err != nil {
		t.Fatal(err)
	}
	usage, err := fs.DiskFree("/volume1")
	if err != nil {
		t.Fatalf("DiskFree: %v", err)
	}
	if usage.TotalBytes == 0 || usage.AvailableBytes > usage.TotalBytes {
		t.Fatalf("DiskFree = %+v", usage)
	}
	usage, err = fs.DiskFree("/volume1/not-created-yet")
	if err != nil {
		t.Fatalf("DiskFree 不存在路径应回退到最近祖先: %v", err)
	}
	if usage.TotalBytes == 0 {
		t.Fatalf("DiskFree = %+v", usage)
	}
	if _, err := fs.CheckDiskFree("/volume1", ^uint64(0)); err == nil {
		t.Fatal("不可能满足的磁盘阈值应报错")
	}
	if _, err := fs.CheckDiskFree("/volume1", 1); err != nil {
		t.Fatalf("CheckDiskFree: %v", err)
	}
}

func TestSameDeviceAndHardlinkGroup(t *testing.T) {
	fs, root := newTestFS(t)
	first := filepath.Join(root, "volume1", "a")
	second := filepath.Join(root, "volume1", "b")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	same, err := fs.SameDevice("/volume1/a", "/volume1/b")
	if err != nil || !same {
		t.Fatalf("SameDevice = %v, %v", same, err)
	}
	if err := fs.CheckHardlinkGroup("/volume1/a", "/volume1/b"); err != nil {
		t.Fatalf("CheckHardlinkGroup: %v", err)
	}
	if _, err := fs.SameDevice("/volume1/a", "/volume1/missing"); err == nil {
		t.Fatal("不存在的路径应报错")
	}
}

func TestExpandPath(t *testing.T) {
	vars := PathVars{
		AppData:     "/volume1/docker/appdata",
		DataRoot:    "/volume1/docker",
		StorageRoot: "/volume1",
	}
	cases := []struct {
		raw  string
		want string
	}{
		{"${APPDATA}/qbittorrent", "/volume1/docker/appdata/qbittorrent"},
		{"${DATA_ROOT}/appdata", "/volume1/docker/appdata"},
		{"${STORAGE}/downloads", "/volume1/downloads"},
	}
	for _, testCase := range cases {
		got, err := ExpandPath(testCase.raw, vars)
		if err != nil || got != testCase.want {
			t.Errorf("ExpandPath(%q) = %q, %v; want %q", testCase.raw, got, err, testCase.want)
		}
	}
	if _, err := ExpandPath("${APPDATA}/x", PathVars{}); err == nil {
		t.Fatal("未配置变量应报错")
	}
	if _, err := ExpandPath("${UNKNOWN}/x", vars); err == nil {
		t.Fatal("未知变量应报错")
	}
	if _, err := ExpandPath("relative", vars); err == nil {
		t.Fatal("相对路径应报错")
	}
}

func TestNewRejectsMissingRoot(t *testing.T) {
	if _, err := New(Options{HostRoot: filepath.Join(t.TempDir(), "missing-root"), DataDir: t.TempDir()}); err == nil {
		t.Fatal("不存在的宿主根目录应报错")
	}
}

func TestNewRequiresHostRootAndDataDir(t *testing.T) {
	root := t.TempDir()
	if _, err := New(Options{DataDir: t.TempDir()}); err == nil {
		t.Fatal("缺少 HostRoot 应报错")
	}
	if _, err := New(Options{HostRoot: root}); err == nil {
		t.Fatal("缺少 DataDir 应报错")
	}
}

func TestTranslateIdentityWhenHostRootIsSlash(t *testing.T) {
	fs, err := New(Options{HostRoot: "/", DataDir: filepath.Join(t.TempDir(), "data")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for _, path := range []string{"/volume1/media", "/mnt/downloads/电影", "/srv/app-data"} {
		got, err := fs.Translate(path)
		if err != nil {
			t.Fatalf("Translate(%q): %v", path, err)
		}
		if got != path {
			t.Fatalf("HostRoot=/ 时 Translate(%q) = %q, want 恒等映射", path, got)
		}
	}
}
