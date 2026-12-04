package installmode

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// Layout classifies how the Data_Dir is mounted in a Docker deployment.
type Layout string

const (
	// LayoutSamePath means Data_Dir is bind mounted with identical source and
	// destination, so process-visible paths are already host paths.
	LayoutSamePath Layout = "same-path"
	// LayoutLegacy means the container-internal Data_Dir differs from its
	// host source (for example "./data:/data").
	LayoutLegacy Layout = "legacy"
	// LayoutUnknown means the panel container could not be inspected, so host
	// paths cannot be confirmed.
	LayoutUnknown Layout = "unknown"
)

// HostPathMapper converts a path visible to the panel process into the host
// path shown to users and stored in records.
type HostPathMapper interface {
	ToHost(p string) string
}

var _ HostPathMapper = (*PathMapper)(nil)

// PathMapper implements HostPathMapper. Native deployments and containers
// whose Data_Dir is a Same_Path_Mount simply return the input; legacy Compose
// layouts are translated through the inspected mount table using longest
// destination prefix matching. Paths below HostRoot lose that prefix.
type PathMapper struct {
	mode      Mode
	hostRoot  string
	dataDir   string
	layout    Layout
	mounts    []Mount
	dataMount *Mount
}

// NewPathMapper builds a mapper for the detected deployment. self is ignored
// for native deployments and when inspection failed.
func NewPathMapper(detection Detection, hostRoot, dataDir string, self SelfInspect) *PathMapper {
	m := &PathMapper{
		mode:     detection.Mode,
		hostRoot: filepath.Clean(strings.TrimSpace(hostRoot)),
		dataDir:  filepath.Clean(dataDir),
	}
	if m.hostRoot == "." || m.hostRoot == "" {
		m.hostRoot = ""
	}
	if m.mode == ModeNative {
		m.layout = LayoutSamePath
		return m
	}
	if !self.OK || self.Container == nil {
		m.layout = LayoutUnknown
		return m
	}
	m.mounts = normalizeMounts(self.Container.Mounts)
	for i := range m.mounts {
		if filepath.Clean(m.mounts[i].Destination) == m.dataDir {
			m.dataMount = &m.mounts[i]
			break
		}
	}
	switch {
	case m.dataMount == nil:
		m.layout = LayoutLegacy
	case filepath.Clean(m.dataMount.Source) == filepath.Clean(m.dataMount.Destination):
		m.layout = LayoutSamePath
	default:
		m.layout = LayoutLegacy
	}
	return m
}

// Layout returns the classified layout. It is "same-path" for native
// deployments, "unknown" when docker inspection failed and otherwise
// "same-path" or "legacy" depending on the Data_Dir mount.
func (m *PathMapper) Layout() Layout { return m.layout }

// ToHost converts a process-visible path to the host path.
func (m *PathMapper) ToHost(p string) string {
	if p == "" {
		return ""
	}
	if m.mode != ModeDocker || m.layout == LayoutUnknown {
		return filepath.Clean(p)
	}
	clean := filepath.Clean(p)
	result := clean
	for _, mount := range m.mounts {
		destination := filepath.Clean(mount.Destination)
		if destination == "" || destination == "/" {
			continue
		}
		if clean == destination || strings.HasPrefix(clean, destination+string(filepath.Separator)) {
			relative := strings.TrimPrefix(clean, destination)
			result = filepath.Clean(mount.Source + relative)
			break
		}
	}
	return m.trimHostRoot(result)
}

// trimHostRoot removes the read-only /host prefix. HostRoot "/" is identity.
func (m *PathMapper) trimHostRoot(p string) string {
	if m.hostRoot == "" || m.hostRoot == "/" || m.hostRoot == "." {
		return p
	}
	if p == m.hostRoot {
		return "/"
	}
	if strings.HasPrefix(p, m.hostRoot+string(filepath.Separator)) {
		return strings.TrimPrefix(p, m.hostRoot)
	}
	return p
}

// LegacyNotice returns the manual migration steps shown in 设置 › 关于本机
// when the Compose file uses the legacy container path layout. It is empty
// for same-path and unknown layouts.
func (m *PathMapper) LegacyNotice() string {
	if m.layout != LayoutLegacy {
		return ""
	}
	hostDataDir := m.ToHost(m.dataDir)
	var b strings.Builder
	b.WriteString("当前 Compose 配置为旧格式（容器内路径 ")
	b.WriteString(m.dataDir)
	b.WriteString("）。请按以下步骤改为宿主机同路径挂载：\n")
	if m.dataMount == nil {
		b.WriteString("警告：当前数据目录不在任何挂载中，数据随容器删除会丢失。\n")
	}
	fmt.Fprintf(&b, "1. 记下数据目录的宿主机路径：%s。\n", hostDataDir)
	fmt.Fprintf(&b, "2. 下载新的 docker-compose.yml 与 .env.example，在 .env 中设置 DATA_DIR=%s。\n", hostDataDir)
	b.WriteString("3. 执行 docker compose down && docker compose up -d。\n")
	b.WriteString("4. 旧格式下已部署的应用使用的是 ")
	b.WriteString(m.dataDir)
	b.WriteString("/appdata 等路径：在各应用的「配置」中检查挂载，或执行 install.sh migrate 迁移旧路径。")
	return b.String()
}

// normalizeMounts drops unusable entries and sorts by destination length
// descending so the first prefix hit is the longest one.
func normalizeMounts(mounts []Mount) []Mount {
	out := make([]Mount, 0, len(mounts))
	for _, mount := range mounts {
		source := filepath.Clean(strings.TrimSpace(mount.Source))
		destination := filepath.Clean(strings.TrimSpace(mount.Destination))
		if source == "" || source == "." || destination == "" || destination == "." || destination == "/" {
			continue
		}
		if !strings.HasPrefix(destination, "/") {
			continue
		}
		out = append(out, Mount{
			Type:        mount.Type,
			Source:      source,
			Destination: destination,
			RW:          mount.RW,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		return len(out[i].Destination) > len(out[j].Destination)
	})
	return out
}
