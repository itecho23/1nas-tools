package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/itecho23/1nas-tools/internal/host"
)

// hostResponse extends the host capability snapshot with deployment
// information so the frontend needs no extra request.
type hostResponse struct {
	*host.Capabilities
	Install hostInstallInfo `json:"install"`
	Paths   hostPaths       `json:"paths"`
}

func (s *Server) handleHost(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	capabilities := host.Probe(ctx, s.hostOpts)
	if payload, err := json.Marshal(capabilities); err == nil {
		if _, err := s.store.SaveHostSnapshot(r.Context(), string(payload)); err != nil {
			s.logger.Warn("save host snapshot failed", "error", err)
		}
	}
	install, paths := s.installInfo(r.Context())
	writeJSON(w, http.StatusOK, hostResponse{
		Capabilities: capabilities,
		Install:      install,
		Paths:        paths,
	})
}
