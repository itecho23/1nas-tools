package api

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/settings"
)

// NativeConfigDir is the fixed configuration directory of a native install
// (panel.env and the service unit live here).
const NativeConfigDir = "/etc/1nas-tools"

// selfRetryInterval is how long a failed container inspection is cached
// before the next request tries again.
const selfRetryInterval = 60 * time.Second

// initInstall wires the deployment detection, inspects the panel container
// once at startup in docker mode and never blocks startup on failure.
func (s *Server) initInstall(opts Options) {
	s.installDetection = opts.InstallMode
	s.portControl = opts.PortControl
	s.procFS = opts.ProcFS
	if s.procFS == nil {
		s.procFS = os.DirFS("/")
	}
	// The mode-change notice is independent of how the panel itself runs, so
	// evaluate it before the docker-only self inspection below.
	s.initModeChange(context.Background())
	if s.installDetection.Mode != installmode.ModeDocker {
		return
	}
	s.dockerAPI = opts.DockerAPI
	if s.dockerAPI == nil {
		client, err := host.NewDockerClient(s.cfg.DockerHost)
		if err != nil {
			s.self = installmode.SelfInspect{Reason: err.Error()}
			s.selfAt = time.Now()
			s.selfCached = true
			s.logger.Warn("inspect panel container failed", "error", err)
			return
		}
		s.dockerAPI = client
	}
	result := s.refreshSelf(context.Background())
	if !result.OK {
		s.logger.Warn("inspect panel container failed", "reason", result.Reason)
	}
}

// currentSelf returns the cached container inspection, retrying a failed one
// after selfRetryInterval. A successful result is cached for the process
// lifetime.
func (s *Server) currentSelf(ctx context.Context) installmode.SelfInspect {
	if s.installDetection.Mode != installmode.ModeDocker {
		return installmode.SelfInspect{}
	}
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	if s.selfCached && (s.self.OK || time.Since(s.selfAt) < selfRetryInterval) {
		return s.self
	}
	return s.refreshSelfLocked(ctx)
}

func (s *Server) refreshSelf(ctx context.Context) installmode.SelfInspect {
	s.selfMu.Lock()
	defer s.selfMu.Unlock()
	return s.refreshSelfLocked(ctx)
}

func (s *Server) refreshSelfLocked(ctx context.Context) installmode.SelfInspect {
	inspectCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	s.self = installmode.InspectSelf(inspectCtx, s.dockerAPI, s.procFS)
	s.selfAt = time.Now()
	s.selfCached = true
	return s.self
}

// pathMapper builds the mapper for the current request. The returned value is
// cheap to construct and safe to use only within the request.
func (s *Server) pathMapper(ctx context.Context) *installmode.PathMapper {
	return installmode.NewPathMapper(s.installDetection, s.cfg.HostRoot, s.cfg.DataDir, s.currentSelf(ctx))
}

// applyHostPaths rewrites the user-visible paths of a settings document so
// the API never returns container-internal paths.
func (s *Server) applyHostPaths(ctx context.Context, value *settings.Settings) {
	if value == nil {
		return
	}
	mapper := s.pathMapper(ctx)
	value.Panel.DataDir = mapper.ToHost(value.Panel.DataDir)
	value.Panel.BackupDir = mapper.ToHost(value.Panel.BackupDir)
	for i := range value.Files.Roots {
		value.Files.Roots[i].Path = mapper.ToHost(value.Files.Roots[i].Path)
	}
}

// hostInstallInfo is the deployment section of GET /api/v1/host.
type hostInstallInfo struct {
	Mode         string          `json:"mode"`
	ModeSource   string          `json:"modeSource"`
	Self         hostInstallSelf `json:"self"`
	Layout       string          `json:"layout"`
	LegacyNotice string          `json:"legacyNotice,omitempty"`
	// ModeChange is set when panel.db recorded a different Install_Mode than
	// the one this process detected (Requirement 16.16).
	ModeChange *modeChangeInfo `json:"modeChange,omitempty"`
}

// hostInstallSelf summarises the inspected panel container. Reason explains
// why ok is false.
type hostInstallSelf struct {
	OK                 bool                                 `json:"ok"`
	ID                 string                               `json:"id,omitempty"`
	Name               string                               `json:"name,omitempty"`
	Image              string                               `json:"image,omitempty"`
	ImageID            string                               `json:"imageId,omitempty"`
	ComposeProject     string                               `json:"composeProject,omitempty"`
	ComposeWorkingDir  string                               `json:"composeWorkingDir,omitempty"`
	ComposeConfigFiles string                               `json:"composeConfigFiles,omitempty"`
	ComposeService     string                               `json:"composeService,omitempty"`
	RestartPolicy      string                               `json:"restartPolicy,omitempty"`
	Networks           []string                             `json:"networks,omitempty"`
	Mounts             []installmode.Mount                  `json:"mounts,omitempty"`
	PortBindings       map[string][]installmode.PortBinding `json:"portBindings,omitempty"`
	Reason             string                               `json:"reason,omitempty"`
}

// hostPaths holds the host paths shown in 设置 › 关于本机.
type hostPaths struct {
	InstallMode string `json:"installMode"`
	DataDir     string `json:"dataDir"`
	InstallDir  string `json:"installDir,omitempty"`
	ConfigDir   string `json:"configDir,omitempty"`
	ComposeDir  string `json:"composeDir"`
	BackupDir   string `json:"backupDir"`
}

// installInfo builds the install and paths sections for GET /api/v1/host.
func (s *Server) installInfo(ctx context.Context) (hostInstallInfo, hostPaths) {
	self := s.currentSelf(ctx)
	mapper := installmode.NewPathMapper(s.installDetection, s.cfg.HostRoot, s.cfg.DataDir, self)

	install := hostInstallInfo{
		Mode:         string(s.installDetection.Mode),
		ModeSource:   s.installDetection.Source,
		Self:         selfInfo(self),
		Layout:       string(mapper.Layout()),
		LegacyNotice: mapper.LegacyNotice(),
		ModeChange:   s.currentModeChange(),
	}
	paths := hostPaths{
		InstallMode: string(s.installDetection.Mode),
		DataDir:     mapper.ToHost(s.cfg.DataDir),
		ComposeDir:  mapper.ToHost(datalayout.ComposeRoot(s.cfg.DataDir)),
		BackupDir:   mapper.ToHost(datalayout.BackupsDir(s.cfg.DataDir)),
	}
	if s.installDetection.Mode == installmode.ModeNative {
		paths.InstallDir = nativeInstallDir()
		paths.ConfigDir = NativeConfigDir
	}
	return install, paths
}

func selfInfo(self installmode.SelfInspect) hostInstallSelf {
	info := hostInstallSelf{OK: self.OK, Reason: self.Reason}
	if container := self.Container; container != nil {
		info.ID = container.ID
		info.Name = container.Name
		info.Image = container.Image
		info.ImageID = container.ImageID
		info.ComposeProject = container.ComposeProject
		info.ComposeWorkingDir = container.ComposeWorkingDir
		info.ComposeConfigFiles = container.ComposeConfigFiles
		info.ComposeService = container.ComposeService
		info.RestartPolicy = container.RestartPolicy
		info.Networks = container.Networks
		info.Mounts = container.Mounts
		info.PortBindings = container.PortBindings
	}
	return info
}

// nativeInstallDir derives Install_Dir from the running executable,
// <Install_Dir>/bin/1nas-tools.
func nativeInstallDir() string {
	executable, err := os.Executable()
	if err != nil || executable == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	dir := filepath.Dir(executable)
	if filepath.Base(executable) == "1nas-tools" && filepath.Base(dir) == "bin" {
		dir = filepath.Dir(dir)
	}
	return dir
}
