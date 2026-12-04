package installmode

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"testing/quick"
)

// 接近真实的 cgroup v2 容器挂载表：/proc/1/cgroup 只有 "0::/"，只能靠
// /proc/self/mountinfo 中挂载源路径的 /var/lib/docker/containers/<id>/...
// 识别 Docker 容器。
const dockerMountInfo = `1188 1186 0:54 / / rw,relatime master:1 - overlay overlay rw,lowerdir=/var/lib/docker/overlay2/l/ABCDEF123456,upperdir=/var/lib/docker/overlay2/789XYZ/diff,workdir=/var/lib/docker/overlay2/789XYZ/work
1189 1188 0:55 / /proc rw,nosuid,nodev,noexec,relatime - proc proc rw
1190 1188 0:56 / /dev rw,nosuid - tmpfs tmpfs rw,size=65536k,mode=755
1191 1188 0:57 / /sys ro,nosuid,nodev,noexec,relatime - sysfs sysfs ro
1192 1188 0:58 / /dev/pts rw,nosuid,noexec,relatime - devpts devpts rw,gid=5,mode=620,ptmxmode=000
1193 1188 0:59 / /sys/fs/cgroup ro,nosuid,nodev,noexec,relatime - cgroup2 cgroup2 rw
1194 1186 8:1 /var/lib/docker/containers/3f2a1b2c3d4e5f60718293a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4/hostname /etc/hostname rw,relatime - ext4 /dev/sda1 rw,errors=remount-ro
1195 1186 8:1 /var/lib/docker/containers/3f2a1b2c3d4e5f60718293a4b5c6d7e8f9a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4/hosts /etc/hosts rw,relatime - ext4 /dev/sda1 rw,errors=remount-ro
1196 1188 8:1 /var/lib/docker/volumes/1nas-data/_data /data rw,relatime - ext4 /dev/sda1 rw,errors=remount-ro
`

// 接近真实的普通宿主机（systemd + cgroup v2）挂载表，不含任何容器特征。
const hostMountInfo = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw,errors=remount-ro
23 22 0:5 / /proc rw,nosuid,nodev,noexec,relatime shared:12 - proc proc rw
24 22 0:6 / /dev rw,nosuid shared:7 - devtmpfs udev rw,size=8123456k,nr_inodes=2030614,mode=755
25 22 0:7 / /sys ro,nosuid,nodev,noexec,relatime shared:8 - sysfs sysfs rw
26 22 0:8 / /run tmpfs tmpfs rw,nosuid,nodev,noexec,relatime shared:9 - tmpfs tmpfs rw,size=1623456k,mode=755
27 22 0:9 / /sys/fs/cgroup rw,nosuid,nodev,noexec,relatime shared:10 - cgroup2 cgroup2 rw,nsdelegate,memory_recursiveprot
28 22 8:1 / /boot/efi rw,relatime shared:2 - vfat /dev/sda1 rw,fmask=0077,dmask=0077,codepage=437,iocharset=ascii,shortname=mixed,utf8,errors=remount-ro
`

// 接近真实的 Podman（cgroup v2）挂载表。
const podmanMountInfo = `1100 1099 0:54 / / rw,relatime - overlay overlay rw,lowerdir=/var/lib/containers/storage/overlay/l/ABCDEF,upperdir=/var/lib/containers/storage/overlay/XYZ/diff,workdir=/var/lib/containers/storage/overlay/XYZ/work
1101 1100 0:55 / /proc rw,nosuid,nodev,noexec,relatime - proc proc rw
1102 1099 8:1 /var/lib/containers/storage/overlay-containers/abcdef/userdata/hostname /etc/hostname rw,relatime - ext4 /dev/sda1 rw
`

// envValue 生成带边界情况的环境变量取值。
type envValue string

func (envValue) Generate(rand *rand.Rand, size int) reflect.Value {
	choices := []string{
		"",
		"docker",
		"native",
		"  docker  ",
		"\tnative\n",
		" docker",
		"native ",
		"Docker",
		"DOCKER",
		" docker\n",
		" podman ",
		"linux",
		"容器",
		"d o c k e r",
	}
	if rand.Intn(4) == 0 {
		n := rand.Intn(10)
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(rand.Intn(256))
		}
		return reflect.ValueOf(envValue(b))
	}
	return reflect.ValueOf(envValue(choices[rand.Intn(len(choices))]))
}

// probeSample 随机组合容器特征文件的内容。
type probeSample struct {
	DockerEnv    bool
	ContainerEnv bool
	Cgroup       string
	MountInfo    string
}

func (probeSample) Generate(rand *rand.Rand, size int) reflect.Value {
	cgroups := []string{
		"",
		"0::/\n",
		"11:memory:/docker/3f2a1b2c3d4e\n10:cpu:/docker/3f2a1b2c3d4e\n",
		"1:name=systemd:/user.slice/user-1000.slice/session-2.scope\n0::/user.slice\n",
		"0::/kubepods.slice/kubepods-besteffort.slice/kubepods-besteffort-pod1.slice\n",
		"0::/libpod_parent/libpod-0123456789abcdef\n",
		"0::/containerd/abcdef\n",
	}
	mounts := []string{"", hostMountInfo, dockerMountInfo, podmanMountInfo}
	return reflect.ValueOf(probeSample{
		DockerEnv:    rand.Intn(2) == 0,
		ContainerEnv: rand.Intn(2) == 0,
		Cgroup:       cgroups[rand.Intn(len(cgroups))],
		MountInfo:    mounts[rand.Intn(len(mounts))],
	})
}

func (s probeSample) mapFS() fstest.MapFS {
	fsys := fstest.MapFS{}
	if s.DockerEnv {
		fsys[".dockerenv"] = &fstest.MapFile{}
	}
	if s.ContainerEnv {
		fsys["run/.containerenv"] = &fstest.MapFile{}
	}
	if s.Cgroup != "" {
		fsys["proc/1/cgroup"] = &fstest.MapFile{Data: []byte(s.Cgroup)}
	}
	if s.MountInfo != "" {
		fsys["proc/self/mountinfo"] = &fstest.MapFile{Data: []byte(s.MountInfo)}
	}
	return fsys
}

func getenvFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// Feature: docker-and-native-linux-install, Property 1: 部署方式识别的优先级
func TestDetectPriority(t *testing.T) {
	property := func(env envValue, sample probeSample) bool {
		got, err := Detect(sample.mapFS(), getenvFrom(map[string]string{EnvInstallMode: string(env)}))

		trimmed := strings.TrimSpace(string(env))
		if trimmed == string(ModeDocker) || trimmed == string(ModeNative) {
			return err == nil && got.Mode == Mode(trimmed) && got.Source == SourceEnv
		}
		if trimmed != "" {
			if err == nil {
				return false
			}
			msg := err.Error()
			return strings.Contains(msg, trimmed) &&
				strings.Contains(msg, string(ModeDocker)) &&
				strings.Contains(msg, string(ModeNative))
		}

		wantMode, wantSource := ModeNative, SourceDefault
		switch {
		case sample.DockerEnv || sample.ContainerEnv:
			wantMode, wantSource = ModeDocker, SourceDockerEnv
		case containsAny(sample.Cgroup, cgroupMarkers):
			wantMode, wantSource = ModeDocker, SourceCgroup
		case containsAny(sample.MountInfo, mountInfoMarkers):
			wantMode, wantSource = ModeDocker, SourceMountInfo
		}
		return err == nil && got.Mode == wantMode && got.Source == wantSource
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestDetectExamples(t *testing.T) {
	tests := []struct {
		name      string
		fsys      fstest.MapFS
		env       string
		want      Detection
		wantErr   bool
		errSubstr []string
	}{
		{
			name: "空文件系统默认 native",
			fsys: fstest.MapFS{},
			want: Detection{Mode: ModeNative, Source: SourceDefault},
		},
		{
			name: "环境变量 docker 优先于容器特征缺失",
			fsys: fstest.MapFS{},
			env:  "docker",
			want: Detection{Mode: ModeDocker, Source: SourceEnv},
		},
		{
			name: "环境变量去空白后采用",
			fsys: fstest.MapFS{".dockerenv": &fstest.MapFile{}},
			env:  "  native\t",
			want: Detection{Mode: ModeNative, Source: SourceEnv},
		},
		{
			name:      "环境变量非法值返回错误且优先于容器特征",
			fsys:      fstest.MapFS{".dockerenv": &fstest.MapFile{}},
			env:       " podman ",
			wantErr:   true,
			errSubstr: []string{"podman", "docker", "native", "PANEL_INSTALL_MODE"},
		},
		{
			name:      "环境变量大小写敏感 Docker 视为非法",
			fsys:      fstest.MapFS{},
			env:       "Docker",
			wantErr:   true,
			errSubstr: []string{"Docker", "docker", "native"},
		},
		{
			name: "仅空白环境变量视为未设置",
			fsys: fstest.MapFS{".dockerenv": &fstest.MapFile{}},
			env:  "   ",
			want: Detection{Mode: ModeDocker, Source: SourceDockerEnv},
		},
		{
			name: ".dockerenv 标记",
			fsys: fstest.MapFS{".dockerenv": &fstest.MapFile{}},
			want: Detection{Mode: ModeDocker, Source: SourceDockerEnv},
		},
		{
			name: "Podman 的 run/.containerenv 标记",
			fsys: fstest.MapFS{"run/.containerenv": &fstest.MapFile{}},
			want: Detection{Mode: ModeDocker, Source: SourceDockerEnv},
		},
		{
			name: "cgroup v1 的 docker 条目",
			fsys: fstest.MapFS{
				"proc/1/cgroup": &fstest.MapFile{Data: []byte("11:memory:/docker/3f2a1b2c3d4e\n10:pids:/docker/3f2a1b2c3d4e\n")},
			},
			want: Detection{Mode: ModeDocker, Source: SourceCgroup},
		},
		{
			name: "cgroup 标记大小写不敏感",
			fsys: fstest.MapFS{
				"proc/1/cgroup": &fstest.MapFile{Data: []byte("0::/KUBEPODS.slice/abc\n")},
			},
			want: Detection{Mode: ModeDocker, Source: SourceCgroup},
		},
		{
			name: "cgroup 文件缺失内容为空时继续探测 mountinfo",
			fsys: fstest.MapFS{
				"proc/1/cgroup":       &fstest.MapFile{Data: []byte("0::/\n")},
				"proc/self/mountinfo": &fstest.MapFile{Data: []byte(dockerMountInfo)},
			},
			want: Detection{Mode: ModeDocker, Source: SourceMountInfo},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Detect(tt.fsys, getenvFrom(map[string]string{EnvInstallMode: tt.env}))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Detect() 未返回错误，got = %+v", got)
				}
				for _, sub := range tt.errSubstr {
					if !strings.Contains(err.Error(), sub) {
						t.Fatalf("错误信息 %q 不包含 %q", err, sub)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("Detect() 返回错误：%v", err)
			}
			if got != tt.want {
				t.Fatalf("Detect() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// 真实 cgroup v2 的 Docker 容器：/proc/1/cgroup 只有 0::/，靠 mountinfo 识别。
func TestDetectCgroupV2DockerContainer(t *testing.T) {
	fsys := fstest.MapFS{
		"proc/1/cgroup":       &fstest.MapFile{Data: []byte("0::/\n")},
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte(dockerMountInfo)},
	}
	got, err := Detect(fsys, getenvFrom(nil))
	if err != nil {
		t.Fatalf("Detect() 返回错误：%v", err)
	}
	if want := (Detection{Mode: ModeDocker, Source: SourceMountInfo}); got != want {
		t.Fatalf("Detect() = %+v, want %+v", got, want)
	}
}

// 真实 cgroup v2 的普通宿主机：无任何容器特征，判定为 native。
func TestDetectCgroupV2PlainHost(t *testing.T) {
	fsys := fstest.MapFS{
		"proc/1/cgroup":       &fstest.MapFile{Data: []byte("0::/\n")},
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte(hostMountInfo)},
	}
	got, err := Detect(fsys, getenvFrom(nil))
	if err != nil {
		t.Fatalf("Detect() 返回错误：%v", err)
	}
	if want := (Detection{Mode: ModeNative, Source: SourceDefault}); got != want {
		t.Fatalf("Detect() = %+v, want %+v", got, want)
	}
}

func TestDetectPodmanMountInfo(t *testing.T) {
	fsys := fstest.MapFS{
		"proc/1/cgroup":       &fstest.MapFile{Data: []byte("0::/\n")},
		"proc/self/mountinfo": &fstest.MapFile{Data: []byte(podmanMountInfo)},
	}
	got, err := Detect(fsys, getenvFrom(nil))
	if err != nil {
		t.Fatalf("Detect() 返回错误：%v", err)
	}
	if want := (Detection{Mode: ModeDocker, Source: SourceMountInfo}); got != want {
		t.Fatalf("Detect() = %+v, want %+v", got, want)
	}
}

// DetectSystem 的封装在环境变量显式声明时不必读取真实文件系统。
func TestDetectSystemEnvOverride(t *testing.T) {
	t.Setenv(EnvInstallMode, "docker")
	got, err := DetectSystem()
	if err != nil {
		t.Fatalf("DetectSystem() 返回错误：%v", err)
	}
	if want := (Detection{Mode: ModeDocker, Source: SourceEnv}); got != want {
		t.Fatalf("DetectSystem() = %+v, want %+v", got, want)
	}
}
