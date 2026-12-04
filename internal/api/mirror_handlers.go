package api

import (
	"context"
	"net/http"
	"time"

	"github.com/itecho23/1nas-tools/internal/mirror"
)

type registryMirrorsResponse struct {
	Enabled bool `json:"enabled"`
	mirror.Snapshot
	// Active is the mirror the next Docker Hub pull will try first.
	Active string `json:"active,omitempty"`
}

func (s *Server) mirrorsResponse(snap mirror.Snapshot) registryMirrorsResponse {
	resp := registryMirrorsResponse{Enabled: s.mirrors != nil, Snapshot: snap}
	for _, r := range snap.Mirrors {
		if r.Available && !r.Failed {
			resp.Active = r.Host
			break
		}
	}
	return resp
}

// GET /api/v1/system/registry-mirrors: cached probe of Docker Hub and mirrors.
func (s *Server) handleRegistryMirrors(w http.ResponseWriter, r *http.Request) {
	if s.mirrors == nil {
		writeJSON(w, http.StatusOK, registryMirrorsResponse{Snapshot: mirror.Snapshot{Mirrors: []mirror.Result{}}})
		return
	}
	writeJSON(w, http.StatusOK, s.mirrorsResponse(s.mirrors.Snapshot()))
}

// POST /api/v1/system/registry-mirrors/probe: probe every mirror now.
func (s *Server) handleRegistryMirrorsProbe(w http.ResponseWriter, r *http.Request) {
	if s.mirrors == nil {
		writeError(w, http.StatusConflict, CodeInvalidRequest, "镜像加速未启用", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.mirrorsResponse(s.mirrors.Probe(ctx)))
}
