package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/model"
)

type instanceLogsResponse struct {
	InstanceID string            `json:"instanceId"`
	Services   []string          `json:"services"`
	Service    string            `json:"service,omitempty"`
	Tail       int               `json:"tail"`
	Lines      []compose.LogLine `json:"lines"`
	FetchedAt  time.Time         `json:"fetchedAt"`
}

var (
	serviceNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	sincePattern       = regexp.MustCompile(`^([0-9]{1,5}[smh]|[0-9T:.+\-Z]{10,40})$`)
)

// GET /api/v1/instances/{id}/logs?service=&tail=&since=
func (s *Server) handleInstanceLogs(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if discovery.IsExternalID(id) {
		s.handleExternalInstanceLogs(w, r, id)
		return
	}
	detail, err := s.instances.Get(r.Context(), id)
	if err != nil {
		writeInstanceLookupError(w, id, err)
		return
	}
	if detail.Status == model.InstanceStatusUninstalled || strings.TrimSpace(detail.ComposeDir) == "" {
		writeError(w, http.StatusConflict, CodeTaskStateConflict, "实例没有可读取日志的容器", map[string]any{"instanceId": id})
		return
	}
	reader, ok := s.compose.(compose.LogReader)
	if !ok {
		writeError(w, http.StatusNotImplemented, CodeInternal, compose.ErrLogsUnsupported.Error(), nil)
		return
	}
	query := r.URL.Query()
	tail := 200
	if raw := strings.TrimSpace(query.Get("tail")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > compose.MaxLogTail {
			writeError(w, http.StatusBadRequest, CodeInvalidRequest, "tail 范围为 1-"+strconv.Itoa(compose.MaxLogTail), map[string]any{"field": "tail"})
			return
		}
		tail = n
	}
	service := strings.TrimSpace(query.Get("service"))
	if service != "" && !serviceNamePattern.MatchString(service) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "service 名称不合法", map[string]any{"field": "service"})
		return
	}
	since := strings.TrimSpace(query.Get("since"))
	if since != "" && !sincePattern.MatchString(since) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "since 需为时间戳或 10m 这类时长", map[string]any{"field": "since"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	project := compose.Project{Name: detail.ID, Dir: detail.ComposeDir}
	services, err := reader.Services(ctx, project)
	if err != nil {
		writeLogsError(w, err)
		return
	}
	if service != "" && !contains(services, service) {
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "实例没有服务："+service, map[string]any{"field": "service", "services": services})
		return
	}
	lines, err := reader.Logs(ctx, project, compose.LogOptions{Service: service, Tail: tail, Since: since})
	if err != nil {
		writeLogsError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, instanceLogsResponse{
		InstanceID: detail.ID,
		Services:   services,
		Service:    service,
		Tail:       tail,
		Lines:      lines,
		FetchedAt:  time.Now().UTC(),
	})
}

func writeLogsError(w http.ResponseWriter, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusGatewayTimeout, CodeInternal, "读取日志超时", nil)
		return
	}
	writeError(w, http.StatusBadGateway, CodeInternal, "读取日志失败："+err.Error(), nil)
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
