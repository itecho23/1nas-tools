package api

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/itecho23/1nas-tools/internal/hostfs"
	"github.com/itecho23/1nas-tools/internal/installmode"
)

// newHostFS constructs a HostFS tailored to the panel's deployment mode.
//
// In Docker mode (Docker-out-of-Docker / sibling containers on host Docker):
//   - Inspected bind mounts of the panel container (and a guaranteed fallback
//     mount for DataDir) are passed to hostfs so paths inside DATA_DIR/appdata
//     or user-added mounts resolve directly to writable container paths instead
//     of hitting the read-only /host mirror.
//   - Both the host-side DataDir and container-side DataDir are protected from
//     arbitrary app mounts (except their dedicated appdata subdirectory).
//   - Missing /host does not block deployments: host paths still pass lexical
//     safety validation and are mounted directly by the host Docker daemon.
func (s *Server) newHostFS(ctx context.Context, dockerRoot string) (*hostfs.FS, error) {
	dockerMode := s.installDetection.Mode == installmode.ModeDocker
	if !dockerMode {
		return hostfs.New(hostfs.Options{
			HostRoot:   s.cfg.HostRoot,
			DataDir:    s.cfg.DataDir,
			DockerRoot: dockerRoot,
		})
	}

	self := s.currentSelf(ctx)
	mapper := installmode.NewPathMapper(s.installDetection, s.cfg.HostRoot, s.cfg.DataDir, self)
	hostDataDir := mapper.ToHost(s.cfg.DataDir)
	if hostDataDir == "" {
		hostDataDir = s.cfg.DataDir
	}

	mounts := collectContainerBindMounts(self, s.cfg.DataDir, hostDataDir)
	var extraDataDirs []string
	if filepath.Clean(s.cfg.DataDir) != filepath.Clean(hostDataDir) {
		extraDataDirs = append(extraDataDirs, s.cfg.DataDir)
	}

	return hostfs.New(hostfs.Options{
		HostRoot:         s.cfg.HostRoot,
		DataDir:          hostDataDir,
		ExtraDataDirs:    extraDataDirs,
		DockerRoot:       dockerRoot,
		Mounts:           mounts,
		DockerMode:       true,
		HostRootReadOnly: s.hostRootReadOnly,
	})
}

func collectContainerBindMounts(self installmode.SelfInspect, containerDataDir, hostDataDir string) []hostfs.BindMount {
	var mounts []hostfs.BindMount
	if self.OK && self.Container != nil {
		for _, m := range self.Container.Mounts {
			if m.Type != "" && !strings.EqualFold(m.Type, "bind") {
				continue
			}
			src := strings.TrimSpace(m.Source)
			dst := strings.TrimSpace(m.Destination)
			if !filepath.IsAbs(src) || !filepath.IsAbs(dst) {
				continue
			}
			mounts = append(mounts, hostfs.BindMount{
				Source:      filepath.Clean(src),
				Destination: filepath.Clean(dst),
				RW:          m.RW,
			})
		}
	}
	// Always include the panel's own DataDir mapping as writable so Same_Path_Mount
	// deployments work even when Docker self-inspection is unavailable.
	if filepath.IsAbs(hostDataDir) && filepath.IsAbs(containerDataDir) {
		mounts = append(mounts, hostfs.BindMount{
			Source:      filepath.Clean(hostDataDir),
			Destination: filepath.Clean(containerDataDir),
			RW:          true,
		})
	}
	return mounts
}

// normalizeDeployHostPath converts container-internal paths (e.g. legacy
// /data/appdata or accidental /host/mnt/media) into real host paths in Docker
// mode so compose.yaml sent to the host Docker daemon always binds exact host
// paths. Template expressions containing "${" are returned unchanged.
func (s *Server) normalizeDeployHostPath(ctx context.Context, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "${") || !filepath.IsAbs(trimmed) {
		return trimmed
	}
	if s.installDetection.Mode != installmode.ModeDocker {
		return trimmed
	}
	if hostfs.IsDockerSocketPath(trimmed) {
		return filepath.Clean(trimmed)
	}
	mapped := s.pathMapper(ctx).ToHost(trimmed)
	if mapped == "" {
		return trimmed
	}
	return mapped
}

func (s *Server) normalizeMountMap(ctx context.Context, mounts map[string]string) map[string]string {
	if len(mounts) == 0 || s.installDetection.Mode != installmode.ModeDocker {
		return mounts
	}
	out := make(map[string]string, len(mounts))
	for key, value := range mounts {
		out[key] = s.normalizeDeployHostPath(ctx, value)
	}
	return out
}

func (s *Server) normalizeExtraMounts(ctx context.Context, mounts []extraMountRequest) []extraMountRequest {
	if len(mounts) == 0 || s.installDetection.Mode != installmode.ModeDocker {
		return mounts
	}
	out := make([]extraMountRequest, len(mounts))
	for i, item := range mounts {
		item.HostPath = s.normalizeDeployHostPath(ctx, item.HostPath)
		out[i] = item
	}
	return out
}

// containerWritablePath maps a validated host path to a writable container path
// when running in Docker mode (preferring RW container bind mounts over /host).
func (s *Server) containerWritablePath(ctx context.Context, hostPath string) (string, bool) {
	if s.installDetection.Mode != installmode.ModeDocker {
		if s.cfg.HostRoot != "" {
			return filepath.Join(s.cfg.HostRoot, strings.TrimPrefix(hostPath, "/")), false
		}
		return hostPath, false
	}
	self := s.currentSelf(ctx)
	mapper := installmode.NewPathMapper(s.installDetection, s.cfg.HostRoot, s.cfg.DataDir, self)
	hostDataDir := mapper.ToHost(s.cfg.DataDir)
	if hostDataDir == "" {
		hostDataDir = s.cfg.DataDir
	}
	clean := filepath.Clean(hostPath)
	bestLen := -1
	bestPath := ""
	for _, m := range collectContainerBindMounts(self, s.cfg.DataDir, hostDataDir) {
		if !m.RW || m.Source == "/" || m.Destination == "/" {
			continue
		}
		if s.cfg.HostRoot != "" && s.cfg.HostRoot != "/" && filepath.Clean(m.Destination) == filepath.Clean(s.cfg.HostRoot) {
			continue
		}
		if pathWithin(clean, m.Source) && len(m.Source) > bestLen {
			rel, err := filepath.Rel(m.Source, clean)
			if err != nil {
				continue
			}
			target := m.Destination
			if rel != "." {
				target = filepath.Join(m.Destination, rel)
			}
			bestLen = len(m.Source)
			bestPath = target
		}
	}
	if bestPath != "" {
		return bestPath, true
	}
	if s.cfg.HostRoot != "" {
		return filepath.Join(s.cfg.HostRoot, strings.TrimPrefix(clean, "/")), false
	}
	return clean, false
}
