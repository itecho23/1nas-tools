package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

type healthResponse struct {
	Status   string    `json:"status"`
	Database string    `json:"database,omitempty"`
	Version  string    `json:"version"`
	Time     time.Time `json:"time"`
}

type readinessCheck struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type readinessResponse struct {
	Status  string                    `json:"status"`
	Checks  map[string]readinessCheck `json:"checks"`
	Version string                    `json:"version"`
	Time    time.Time                 `json:"time"`
}

// handleHealth is the liveness probe. It always returns 200 while the process
// is able to serve HTTP; a degraded dependency is reported in the payload but
// does not fail the liveness contract. Orchestrators should use /readyz before
// routing traffic here.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status := "ok"
	database := "ok"
	if err := s.store.Ping(ctx); err != nil {
		status = "degraded"
		database = "error"
	}
	writeJSON(w, http.StatusOK, healthResponse{
		Status:   status,
		Database: database,
		Version:  s.version,
		Time:     s.now().UTC(),
	})
}

// handleReady is the readiness probe. It returns 200 only when the process can
// serve real requests: the database answers a Ping and the configured data
// directory is present and writable. Otherwise it returns 503 with per-check
// details so operators can see which dependency is unhealthy.
func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	checks := map[string]readinessCheck{
		"database": {Status: "ok"},
		"dataDir":  {Status: "ok"},
	}
	healthy := true
	if err := s.store.Ping(ctx); err != nil {
		checks["database"] = readinessCheck{Status: "fail", Error: err.Error()}
		healthy = false
	}
	if err := s.checkDataDirWritable(); err != nil {
		checks["dataDir"] = readinessCheck{Status: "fail", Error: err.Error()}
		healthy = false
	}
	status := http.StatusOK
	overall := "ok"
	if !healthy {
		status = http.StatusServiceUnavailable
		overall = "unavailable"
	}
	writeJSON(w, status, readinessResponse{
		Status:  overall,
		Checks:  checks,
		Version: s.version,
		Time:    s.now().UTC(),
	})
}

// checkDataDirWritable verifies the required configuration for serving
// requests: a configured data directory that exists and accepts writes. The
// probe file is removed immediately.
func (s *Server) checkDataDirWritable() error {
	if s.cfg == nil || strings.TrimSpace(s.cfg.DataDir) == "" {
		return errors.New("data_dir 未配置")
	}
	info, err := os.Stat(s.cfg.DataDir)
	if err != nil {
		return fmt.Errorf("数据目录不可访问：%w", err)
	}
	if !info.IsDir() {
		return errors.New("数据目录不是目录")
	}
	probe, err := os.CreateTemp(s.cfg.DataDir, ".panel-ready-*")
	if err != nil {
		return fmt.Errorf("数据目录不可写：%w", err)
	}
	name := probe.Name()
	_, writeErr := probe.WriteString("ok")
	closeErr := probe.Close()
	_ = os.Remove(name)
	if writeErr != nil {
		return fmt.Errorf("数据目录写入失败：%w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("数据目录写入失败：%w", closeErr)
	}
	return nil
}
