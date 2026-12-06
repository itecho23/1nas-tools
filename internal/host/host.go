// Package host probes the host machine through the read-only /host mount and
// the Docker API. Every probe is best effort: an unavailable source becomes a
// structured warning instead of an error so the API never crashes without
// Docker.
package host

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// Options configures a host probe.
type Options struct {
	HostRoot      string
	DockerHost    string
	DataDir       string
	MinFreeBytes  uint64
	WarnFreeBytes uint64
}

// Warning describes a degraded capability.
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Platform describes the detected host platform.
type Platform struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Tier       int    `json:"tier"`
	OSName     string `json:"osName,omitempty"`
	OSVersion  string `json:"osVersion,omitempty"`
	Kernel     string `json:"kernel,omitempty"`
	Arch       string `json:"arch"`
	DetectedBy string `json:"detectedBy"`
}

// DockerStatus describes the Docker daemon reachability.
type DockerStatus struct {
	Available          bool   `json:"available"`
	Version            string `json:"version,omitempty"`
	APIVersion         string `json:"apiVersion,omitempty"`
	StorageDriver      string `json:"storageDriver,omitempty"`
	RootDir            string `json:"rootDir,omitempty"`
	ContainersRunning  int    `json:"containersRunning"`
	ContainersStopped  int    `json:"containersStopped"`
	ContainersAbnormal int    `json:"containersAbnormal"`
	Error              string `json:"error,omitempty"`
}

// CPUInfo summarises host CPU utilisation.
type CPUInfo struct {
	Available   bool    `json:"available"`
	UsedPercent float64 `json:"usedPercent"`
	Cores       int     `json:"cores,omitempty"`
}

// LoadAvg reports Linux 1/5/15 minute load averages from /proc/loadavg.
type LoadAvg struct {
	Available bool    `json:"available"`
	Load1     float64 `json:"load1"`
	Load5     float64 `json:"load5"`
	Load15    float64 `json:"load15"`
}

// ThermalInfo reports host CPU or system temperature in degrees Celsius when a
// real Linux sensor is readable.
type ThermalInfo struct {
	Available    bool    `json:"available"`
	TemperatureC float64 `json:"temperatureC"`
	Source       string  `json:"source,omitempty"`
}

// NetworkInfo summarises real-time host network activity.
type NetworkInfo struct {
	Available bool   `json:"available"`
	Interface string `json:"interface,omitempty"`
	// IP is the primary non-loopback IPv4 address of Interface
	// (or of any up, non-virtual interface when Interface has none).
	// It is omitted when no real address could be read.
	IP            string  `json:"ip,omitempty"`
	Status        string  `json:"status,omitempty"`
	RxBytes       uint64  `json:"rxBytes"`
	TxBytes       uint64  `json:"txBytes"`
	RxBytesPerSec float64 `json:"rxBytesPerSec"`
	TxBytesPerSec float64 `json:"txBytesPerSec"`
}

// MemoryInfo summarises host memory.
type MemoryInfo struct {
	TotalBytes     uint64 `json:"totalBytes"`
	AvailableBytes uint64 `json:"availableBytes"`
}

// Mount is one real filesystem mount visible on the host.
type Mount struct {
	Source  string `json:"source"`
	Target  string `json:"target"`
	FSType  string `json:"fstype"`
	Options string `json:"options,omitempty"`
}

// DiskInfo describes free space on a path.
type DiskInfo struct {
	Path        string  `json:"path"`
	FSType      string  `json:"fstype,omitempty"`
	TotalBytes  uint64  `json:"totalBytes"`
	FreeBytes   uint64  `json:"freeBytes"`
	UsedPercent float64 `json:"usedPercent"`
}

// PortInfo is one listening host port.
type PortInfo struct {
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Port     int    `json:"port"`
	State    string `json:"state"`
}

// Capabilities is the host summary returned by GET /api/v1/host.
type Capabilities struct {
	Platform      Platform     `json:"platform"`
	Docker        DockerStatus `json:"docker"`
	CPU           CPUInfo      `json:"cpu"`
	Memory        MemoryInfo   `json:"memory"`
	Network       NetworkInfo  `json:"network"`
	UptimeSeconds uint64       `json:"uptimeSeconds,omitempty"`
	Load          *LoadAvg     `json:"load,omitempty"`
	Thermal       *ThermalInfo `json:"thermal,omitempty"`
	Mounts        []Mount      `json:"mounts"`
	Disks         []DiskInfo   `json:"disks"`
	Ports         []PortInfo   `json:"ports"`
	Warnings      []Warning    `json:"warnings"`
	GeneratedAt   time.Time    `json:"generatedAt"`
}

// Probe collects a host capability snapshot. It never fails because a single
// data source is missing.
func Probe(ctx context.Context, opts Options) *Capabilities {
	caps := &Capabilities{
		GeneratedAt: time.Now().UTC(),
		Mounts:      []Mount{},
		Disks:       []DiskInfo{},
		Ports:       []PortInfo{},
		Warnings:    []Warning{},
	}
	caps.Platform = DetectPlatform(opts.HostRoot)
	if opts.HostRoot == "" {
		addWarning(caps, "HOST_ROOT_UNAVAILABLE", "宿主根目录未配置，无法读取宿主平台、挂载与端口信息")
	} else if _, err := readDir(opts.HostRoot); err != nil {
		addWarning(caps, "HOST_ROOT_UNAVAILABLE", fmt.Sprintf("无法读取宿主根目录 %s：%s", opts.HostRoot, err))
	}

	caps.Memory = readMemory(opts.HostRoot)
	caps.CPU, caps.Network = sampleTelemetry(ctx, opts.HostRoot)
	caps.UptimeSeconds = readUptimeSeconds(opts.HostRoot)
	caps.Load = readLoadAvg(opts.HostRoot)
	caps.Thermal = readThermal(opts.HostRoot)
	mounts, mountErr := readMounts(opts.HostRoot)
	if mountErr != nil {
		addWarning(caps, "HOST_PROC_UNAVAILABLE", fmt.Sprintf("无法读取 %s：%s", filepath.Join(opts.HostRoot, "proc/mounts"), mountErr))
	} else {
		caps.Mounts = mounts
	}
	caps.Ports = readPorts(opts.HostRoot)

	dockerStatus, dockerErr := ProbeDocker(ctx, opts.DockerHost)
	caps.Docker = dockerStatus
	if dockerErr != nil {
		addWarning(caps, "DOCKER_UNAVAILABLE", "Docker 不可用："+dockerErr.Error())
	}

	caps.Disks = probeDisks(opts)
	return caps
}

func addWarning(caps *Capabilities, code, message string) {
	caps.Warnings = append(caps.Warnings, Warning{Code: code, Message: message})
}
