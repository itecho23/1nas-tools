package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/host"
)

// setupEnvironmentResponse is what the setup assistant learns about the
// device before asking where to store data. It is only served while the
// panel is not initialized.
type setupEnvironmentResponse struct {
	Mode     string               `json:"mode"`
	Platform setupPlatform        `json:"platform"`
	Docker   setupDocker          `json:"docker"`
	Default  setupDefaultStorage  `json:"default"`
	Volumes  []setupStorageVolume `json:"volumes"`
	Port     setupPortInfo        `json:"port"`
	// Recommended is "default" or the path of the volume the assistant should
	// preselect.
	Recommended string `json:"recommended"`
}

type setupPlatform struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	OSName    string `json:"osName,omitempty"`
	OSVersion string `json:"osVersion,omitempty"`
	Arch      string `json:"arch"`
}

type setupDocker struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Error     string `json:"error,omitempty"`
}

type setupDefaultStorage struct {
	DataRoot   string `json:"dataRoot"`
	BackupDir  string `json:"backupDir"`
	TotalBytes uint64 `json:"totalBytes"`
	FreeBytes  uint64 `json:"freeBytes"`
	// Volume is the detected volume that holds the data directory, if any.
	Volume string `json:"volume,omitempty"`
}

type setupStorageVolume struct {
	host.StorageVolume
	SuggestedDataRoot  string `json:"suggestedDataRoot"`
	SuggestedBackupDir string `json:"suggestedBackupDir"`
	// Usable is false when setup would reject the suggested paths
	// (read-only mount, or the volume is the root filesystem of a system path).
	Usable bool   `json:"usable"`
	Reason string `json:"reason,omitempty"`
}

func (s *Server) handleSetupEnvironment(w http.ResponseWriter, r *http.Request) {
	if s.initialized.Load() {
		writeError(w, http.StatusConflict, CodeAlreadyInitialized, "管理器已经完成初始化", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	opts := s.hostOpts
	platform := host.DetectPlatform(opts.HostRoot)
	docker, dockerErr := host.ProbeDocker(ctx, opts.DockerHost)

	response := setupEnvironmentResponse{
		Mode: string(s.installDetection.Mode),
		Platform: setupPlatform{
			ID:        platform.ID,
			Name:      platform.Name,
			OSName:    platform.OSName,
			OSVersion: platform.OSVersion,
			Arch:      platform.Arch,
		},
		Docker:  setupDocker{Available: docker.Available, Version: docker.Version},
		Volumes: []setupStorageVolume{},
		Port:    s.portInfo(),
	}
	if dockerErr != nil {
		response.Docker.Error = dockerErr.Error()
	}

	dataDir := s.cfg.DataDir
	mapper := s.pathMapper(r.Context())
	response.Default = setupDefaultStorage{
		DataRoot:  mapper.ToHost(datalayout.AppDataDir(dataDir)),
		BackupDir: mapper.ToHost(datalayout.BackupsDir(dataDir)),
	}
	if info, err := host.DiskUsage(dataDir); err == nil {
		response.Default.TotalBytes = info.TotalBytes
		response.Default.FreeBytes = info.FreeBytes
	}

	for _, volume := range host.StorageVolumes(opts.HostRoot) {
		item := setupStorageVolume{
			StorageVolume:      volume,
			SuggestedDataRoot:  filepath.Join(volume.Path, "1nas"),
			SuggestedBackupDir: filepath.Join(volume.Path, "1nas", "backups"),
			Usable:             true,
		}
		switch {
		case !volume.Writable:
			item.Usable = false
			item.Reason = "只读：面板没有写入权限"
			if response.Mode == "docker" {
				item.Reason = "只读：Docker 部署需要先把它挂载进面板容器"
			}
		case s.forbiddenSetupPath(item.SuggestedDataRoot) || s.forbiddenSetupPath(item.SuggestedBackupDir):
			item.Usable = false
			item.Reason = "该位置不能存放应用数据"
		}
		if within(dataDir, volume.Path) && len(volume.Path) > len(response.Default.Volume) {
			response.Default.Volume = volume.Path
		}
		response.Volumes = append(response.Volumes, item)
	}

	response.Recommended = "default"
	// Prefer a NAS storage pool when the data directory is not already on one
	// (e.g. it sits on the system disk).
	if !s.defaultOnPreferredVolume(response) {
		for _, volume := range response.Volumes {
			if volume.Usable && volume.Preferred {
				response.Recommended = volume.Path
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) defaultOnPreferredVolume(response setupEnvironmentResponse) bool {
	for _, volume := range response.Volumes {
		if volume.Path == response.Default.Volume {
			return volume.Preferred
		}
	}
	// The data directory's volume was not detected; keep the default rather
	// than guess.
	return true
}

// forbiddenSetupPath mirrors the rules enforced by resolveWritableDir.
func (s *Server) forbiddenSetupPath(path string) bool {
	clean := filepath.Clean(path)
	for _, forbidden := range forbiddenHostPaths {
		if clean == forbidden || (forbidden != "/" && strings.HasPrefix(clean, forbidden+"/")) {
			return true
		}
	}
	return within(clean, s.cfg.DataDir)
}

func within(path, root string) bool {
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	return path == root || root == "/" || strings.HasPrefix(path, root+"/")
}
