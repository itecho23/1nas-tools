package hostfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppDataSubdirAllowedWhilePanelInternalDirsDenied(t *testing.T) {
	root := t.TempDir()
	fs, err := New(Options{
		HostRoot:      root,
		DataDir:       "/srv/1nas-tools",
		ExtraDataDirs: []string{"/data"},
		DockerRoot:    "/var/lib/docker",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	allowed := []string{
		"/srv/1nas-tools/appdata",
		"/srv/1nas-tools/appdata/qbittorrent",
		"/srv/1nas-tools/appdata/appdata/qbittorrent",
		"/data/appdata",
		"/data/appdata/nginx",
	}
	for _, p := range allowed {
		if _, err := fs.Translate(p); err != nil {
			t.Errorf("Translate(%q) should be allowed, got error: %v", p, err)
		}
	}

	denied := []string{
		"/srv/1nas-tools",
		"/srv/1nas-tools/panel.db",
		"/srv/1nas-tools/secret.key",
		"/srv/1nas-tools/compose/inst1",
		"/srv/1nas-tools/backups",
		"/srv/1nas-tools/updates",
		"/data",
		"/data/panel.db",
		"/data/compose/inst1",
	}
	for _, p := range denied {
		if _, err := fs.Translate(p); err == nil {
			t.Errorf("Translate(%q) should be denied", p)
		}
	}
}

func TestBindMountOverridesReadOnlyHostRoot(t *testing.T) {
	hostRoot := t.TempDir()
	containerDataDir := t.TempDir()
	hostDataDir := "/opt/1nas-tools"

	fs, err := New(Options{
		HostRoot:         hostRoot,
		DataDir:          hostDataDir,
		ExtraDataDirs:    []string{containerDataDir},
		DockerMode:       true,
		HostRootReadOnly: true,
		Mounts: []BindMount{
			{Source: hostDataDir, Destination: containerDataDir, RW: true},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	target := hostDataDir + "/appdata/qbittorrent"
	info, err := fs.EnsureDir(target, DefaultDirMode, nil)
	if err != nil {
		t.Fatalf("EnsureDir(%q): %v", target, err)
	}
	if !info.Exists || !info.IsDir || !info.Writable || info.DeferredToHostDocker {
		t.Fatalf("EnsureDir info = %+v, want real writable dir via bind mount", info)
	}
	wantDisk := filepath.Join(containerDataDir, "appdata", "qbittorrent")
	if _, err := os.Stat(wantDisk); err != nil {
		t.Fatalf("expected dir created inside container bind mount %s: %v", wantDisk, err)
	}
	// Resolve (used by backup/restore) must return the writable container path, not /host.
	internal, resolvedHost, err := fs.Resolve(target)
	if err != nil {
		t.Fatalf("Resolve(%q): %v", target, err)
	}
	evalWant, _ := filepath.EvalSymlinks(wantDisk)
	if internal != evalWant || resolvedHost != target {
		t.Fatalf("Resolve = (%q, %q), want (%q, %q)", internal, resolvedHost, evalWant, target)
	}
}

func TestBindMountSymlinkEscapeRejected(t *testing.T) {
	hostRoot := t.TempDir()
	containerDataDir := t.TempDir()
	outside := t.TempDir()
	hostDataDir := "/opt/1nas-tools"

	if err := os.MkdirAll(filepath.Join(containerDataDir, "appdata"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(containerDataDir, "appdata", "escape")); err != nil {
		t.Fatal(err)
	}

	fs, err := New(Options{
		HostRoot:   hostRoot,
		DataDir:    hostDataDir,
		DockerMode: true,
		Mounts: []BindMount{
			{Source: hostDataDir, Destination: containerDataDir, RW: true},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := fs.Check(hostDataDir + "/appdata/escape/secret"); err == nil {
		t.Fatal("symlink escaping bind mount destination must be rejected")
	}
}

func TestDockerModeReadOnlyHostRootConsultsHostMountTable(t *testing.T) {
	hostRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(hostRoot, "proc", "1"), 0o755); err != nil {
		t.Fatal(err)
	}
	mountsContent := strings.Join([]string{
		"/dev/sda1 / ext4 rw,relatime 0 0",
		"/dev/sdb1 /mnt/media ext4 rw,relatime 0 0",
		"//nas/archive /mnt/readonly nfs ro,relatime 0 0",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(hostRoot, "proc", "1", "mounts"), []byte(mountsContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hostRoot, "mnt", "media", "downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hostRoot, "mnt", "readonly", "iso"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostRoot, "mnt", "media", "afile"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	fs, err := New(Options{
		HostRoot:         hostRoot,
		DataDir:          "/srv/1nas-tools",
		DockerMode:       true,
		HostRootReadOnly: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Existing dir on rw host filesystem must report Writable=true despite /host:ro.
	rwInfo, err := fs.Check("/mnt/media/downloads")
	if err != nil {
		t.Fatalf("Check rw host dir: %v", err)
	}
	if !rwInfo.Exists || !rwInfo.IsDir || !rwInfo.Writable || !rwInfo.HostReadOnlyView {
		t.Fatalf("rwInfo = %+v, want exists+dir+writable+HostReadOnlyView", rwInfo)
	}

	// Existing dir on truly ro host filesystem must report Writable=false.
	roInfo, err := fs.Check("/mnt/readonly/iso")
	if err != nil {
		t.Fatalf("Check ro host dir: %v", err)
	}
	if !roInfo.Exists || roInfo.Writable {
		t.Fatalf("roInfo = %+v, want exists and Writable=false", roInfo)
	}

	// Missing dir on rw host filesystem defers creation to host Docker daemon.
	deferred, err := fs.EnsureDir("/mnt/media/new-app-dir", DefaultDirMode, nil)
	if err != nil {
		t.Fatalf("EnsureDir deferred rw host dir: %v", err)
	}
	if !deferred.DeferredToHostDocker || !deferred.Writable {
		t.Fatalf("deferred = %+v, want DeferredToHostDocker+Writable", deferred)
	}

	// Missing dir on truly ro host filesystem is rejected.
	if _, err := fs.EnsureDir("/mnt/readonly/new-dir", DefaultDirMode, nil); err == nil {
		t.Fatal("EnsureDir on truly read-only host mount must fail")
	}

	// Existing file or child under existing file is rejected.
	if _, err := fs.EnsureDir("/mnt/media/afile", DefaultDirMode, nil); err == nil {
		t.Fatal("EnsureDir on existing regular file must fail")
	}
	if _, err := fs.EnsureDir("/mnt/media/afile/child", DefaultDirMode, nil); err == nil {
		t.Fatal("EnsureDir with regular file ancestor must fail")
	}
}

func TestDockerModeWithoutHostRootStillDeploys(t *testing.T) {
	containerDataDir := t.TempDir()
	hostDataDir := "/srv/1nas-tools"

	fs, err := New(Options{
		HostRoot:   filepath.Join(t.TempDir(), "missing-host-root"),
		DataDir:    hostDataDir,
		DockerMode: true,
		Mounts: []BindMount{
			{Source: hostDataDir, Destination: containerDataDir, RW: true},
		},
	})
	if err != nil {
		t.Fatalf("New in DockerMode without /host should succeed, got: %v", err)
	}

	// Path inside DATA_DIR/appdata works natively via bind mount.
	appInfo, err := fs.EnsureDir(hostDataDir+"/appdata/nginx", DefaultDirMode, nil)
	if err != nil {
		t.Fatalf("EnsureDir appdata: %v", err)
	}
	if !appInfo.Exists || !appInfo.Writable || appInfo.HostOnly {
		t.Fatalf("appInfo = %+v", appInfo)
	}

	// Unmounted external host path passes lexical/security checks and defers to host Docker.
	extInfo, err := fs.Check("/mnt/movies")
	if err != nil {
		t.Fatalf("Check unmounted host path: %v", err)
	}
	if !extInfo.HostOnly || !extInfo.Writable {
		t.Fatalf("extInfo = %+v, want HostOnly+Writable", extInfo)
	}
	extEnsure, err := fs.EnsureDir("/mnt/movies/sub", DefaultDirMode, nil)
	if err != nil {
		t.Fatalf("EnsureDir unmounted host path: %v", err)
	}
	if !extEnsure.HostOnly || !extEnsure.DeferredToHostDocker {
		t.Fatalf("extEnsure = %+v, want HostOnly+DeferredToHostDocker", extEnsure)
	}

	// Security boundaries remain enforced even without /host.
	for _, bad := range []string{"/etc/passwd", "/var/run/docker.sock", hostDataDir + "/compose/x", "/host/mnt/a"} {
		if _, err := fs.Check(bad); err == nil {
			t.Errorf("Check(%q) should still be denied without /host", bad)
		}
	}
}

func TestAppDataPathAvoidsDoubleNesting(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/srv/1nas-tools", "/srv/1nas-tools/appdata"},
		{"/srv/1nas-tools/appdata", "/srv/1nas-tools/appdata"},
		{"/srv/1nas-tools/appdata/", "/srv/1nas-tools/appdata"},
		{"/volume1/docker", "/volume1/docker/appdata"},
		{"/appdata", "/appdata"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := AppDataPath(tc.in); got != tc.want {
			t.Errorf("AppDataPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
