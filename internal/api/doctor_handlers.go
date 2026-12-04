package api

import (
	"context"
	"net/http"
	"time"

	"github.com/itecho23/1nas-tools/internal/doctor"
)

func (s *Server) handleDoctorChecks(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	report := doctor.Run(ctx, s.doctorOpts)
	writeJSON(w, http.StatusOK, report)
}
