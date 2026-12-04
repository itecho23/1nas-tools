// Package installmode 识别 Panel 的部署方式（Install_Mode）：运行在容器内时为
// docker，直接运行在宿主机上时为 native。判定结果决定配置默认值（HostRoot、
// DataDir）以及更新方式与诊断信息。
package installmode

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// EnvInstallMode 是显式声明部署方式的环境变量。Docker 镜像设置为 docker，
// Service_Unit 的 panel.env 设置为 native。
const EnvInstallMode = "PANEL_INSTALL_MODE"

// Mode 是 Panel 的部署方式。
type Mode string

const (
	// ModeDocker 表示 Panel 运行在容器内。
	ModeDocker Mode = "docker"
	// ModeNative 表示 Panel 直接运行在宿主机上。
	ModeNative Mode = "native"
)

// Valid 报告 m 是否是已知的部署方式。
func (m Mode) Valid() bool {
	return m == ModeDocker || m == ModeNative
}

// Detection.Source 的取值，表示判定依据。
const (
	// SourceEnv 表示来自 PANEL_INSTALL_MODE。
	SourceEnv = "env"
	// SourceDockerEnv 表示存在 /.dockerenv 或 /run/.containerenv。
	SourceDockerEnv = "dockerenv"
	// SourceCgroup 表示 /proc/1/cgroup 含容器特征。
	SourceCgroup = "cgroup"
	// SourceMountInfo 表示 /proc/self/mountinfo 含容器挂载。
	SourceMountInfo = "mountinfo"
	// SourceDefault 表示未命中任何容器特征，判定为 native。
	SourceDefault = "default"
)

// Detection 是部署方式判定结果。
type Detection struct {
	Mode   Mode
	Source string
}

// 容器特征标记。cgroup v1 的 /proc/1/cgroup 会带上运行时名称；cgroup v2 下
// 该文件只有 0::/，需要靠 mountinfo 中的挂载源路径识别。
var (
	cgroupMarkers    = []string{"docker", "containerd", "kubepods", "libpod"}
	mountInfoMarkers = []string{"/docker/containers/", "/containers/storage/"}
)

// Detect 判定部署方式。fsys 是只读文件系统视图，生产环境使用 os.DirFS("/")，
// 测试可传入 fstest.MapFS；其中的路径是相对路径（如 ".dockerenv"、
// "proc/1/cgroup"）。getenv 用于读取环境变量，传 nil 视为未设置。
//
// 优先级：PANEL_INSTALL_MODE（去首尾空白）合法时直接采用；非空非法值返回错误；
// 未设置时依次探测 /.dockerenv、/run/.containerenv、/proc/1/cgroup 与
// /proc/self/mountinfo，任一命中为 docker，都未命中为 native。
func Detect(fsys fs.FS, getenv func(string) string) (Detection, error) {
	if getenv != nil {
		if raw := getenv(EnvInstallMode); raw != "" {
			if v := strings.TrimSpace(raw); v != "" {
				mode := Mode(v)
				if !mode.Valid() {
					return Detection{}, fmt.Errorf(`PANEL_INSTALL_MODE 的值 "%s" 不合法，允许取值：docker、native`, v)
				}
				return Detection{Mode: mode, Source: SourceEnv}, nil
			}
		}
	}

	if exists(fsys, ".dockerenv") || exists(fsys, "run/.containerenv") {
		return Detection{Mode: ModeDocker, Source: SourceDockerEnv}, nil
	}
	if containsAny(readFile(fsys, "proc/1/cgroup"), cgroupMarkers) {
		return Detection{Mode: ModeDocker, Source: SourceCgroup}, nil
	}
	if containsAny(readFile(fsys, "proc/self/mountinfo"), mountInfoMarkers) {
		return Detection{Mode: ModeDocker, Source: SourceMountInfo}, nil
	}
	return Detection{Mode: ModeNative, Source: SourceDefault}, nil
}

// DetectSystem 对真实宿主机执行 Detect。
func DetectSystem() (Detection, error) {
	return Detect(os.DirFS("/"), os.Getenv)
}

func exists(fsys fs.FS, name string) bool {
	_, err := fs.Stat(fsys, name)
	return err == nil
}

func readFile(fsys fs.FS, name string) string {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return ""
	}
	return string(data)
}

func containsAny(s string, markers []string) bool {
	s = strings.ToLower(s)
	for _, marker := range markers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}
