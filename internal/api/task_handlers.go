package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

type taskDetailResponse struct {
	model.Task
	Logs []model.TaskLog `json:"logs"`
}

type taskListResponse struct {
	Tasks []model.Task `json:"tasks"`
	Count int          `json:"count"`
}

type taskActionResponse struct {
	TaskID string `json:"taskId"`
	Status string `json:"status"`
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := 50
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limit = parsed
		}
	}
	offset := 0
	if raw := strings.TrimSpace(query.Get("offset")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			offset = parsed
		}
	}
	list, err := s.tasks.List(r.Context(), tasks.Filter{
		Status:     strings.TrimSpace(query.Get("status")),
		Type:       strings.TrimSpace(query.Get("type")),
		TargetType: strings.TrimSpace(query.Get("targetType")),
		TargetID:   strings.TrimSpace(query.Get("targetId")),
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取任务列表失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, taskListResponse{Tasks: list, Count: len(list)})
}

func (s *Server) handleTask(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	task, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, tasks.ErrNotFound) {
			writeError(w, http.StatusNotFound, CodeTaskNotFound, "任务不存在："+id, map[string]any{"taskId": id})
			return
		}
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取任务失败", nil)
		return
	}
	logs, err := s.tasks.Logs(r.Context(), id, 200)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取任务日志失败", nil)
		return
	}
	writeJSON(w, http.StatusOK, taskDetailResponse{Task: *task, Logs: logs})
}

func (s *Server) handleTaskRetry(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	task, err := s.tasks.Retry(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, tasks.ErrNotFound):
			writeError(w, http.StatusNotFound, CodeTaskNotFound, "任务不存在："+id, map[string]any{"taskId": id})
		case errors.Is(err, tasks.ErrStateConflict):
			writeError(w, http.StatusConflict, CodeTaskStateConflict, "当前任务状态不允许重试", map[string]any{"taskId": id})
		default:
			writeError(w, http.StatusInternalServerError, CodeInternal, "重试任务失败", nil)
		}
		return
	}
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: task.ID, Status: task.Status})
}

func (s *Server) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if err := s.tasks.Cancel(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, tasks.ErrNotFound):
			writeError(w, http.StatusNotFound, CodeTaskNotFound, "任务不存在："+id, map[string]any{"taskId": id})
		case errors.Is(err, tasks.ErrNotCancellable):
			writeError(w, http.StatusConflict, CodeTaskStateConflict, "任务正在应用变更，此步骤不能取消，请等待它结束", map[string]any{"taskId": id})
		case errors.Is(err, tasks.ErrStateConflict):
			writeError(w, http.StatusConflict, CodeTaskStateConflict, "当前任务状态不允许取消", map[string]any{"taskId": id})
		default:
			writeError(w, http.StatusInternalServerError, CodeInternal, "取消任务失败", nil)
		}
		return
	}
	writeJSON(w, http.StatusAccepted, taskActionResponse{TaskID: id, Status: "canceling"})
}

// handleTaskEvents streams task state, step transitions and logs as SSE. It
// supports Last-Event-ID for reconnects: buffered events after that id are
// replayed and a fresh snapshot is always sent.
func (s *Server) handleTaskEvents(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	task, err := s.tasks.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, tasks.ErrNotFound) {
			writeError(w, http.StatusNotFound, CodeTaskNotFound, "任务不存在："+id, map[string]any{"taskId": id})
			return
		}
		writeError(w, http.StatusInternalServerError, CodeInternal, "读取任务失败", nil)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, CodeInternal, "当前连接不支持 SSE", nil)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, ": connected\n\n"); err == nil {
		flusher.Flush()
	}

	lastID := parseLastEventID(r)
	replay, subscription := s.tasks.Subscribe(id, lastID)
	defer subscription.Close()
	if lastID == 0 {
		// A fresh connection only needs the snapshot; replay is for reconnects.
		replay = nil
	}
	for _, event := range replay {
		if err := writeSSE(w, flusher, event); err != nil {
			return
		}
	}
	logs, _ := s.tasks.Logs(r.Context(), id, 200)
	snapshot := tasks.Event{
		ID:     s.tasks.NextEventID(),
		Type:   tasks.EventSnapshot,
		TaskID: id,
		Data:   taskDetailResponse{Task: *task, Logs: logs},
	}
	if err := writeSSE(w, flusher, snapshot); err != nil {
		return
	}
	if terminalTaskStatus(task.Status) {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case event, ok := <-subscription.C:
			if !ok {
				return
			}
			if err := writeSSE(w, flusher, event); err != nil {
				return
			}
			if event.Type == tasks.EventTask {
				if status := taskEventStatus(event.Data); terminalTaskStatus(status) {
					return
				}
			}
		}
	}
}

func parseLastEventID(r *http.Request) int64 {
	raw := strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	if raw == "" {
		raw = strings.TrimSpace(r.URL.Query().Get("lastEventId"))
	}
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event tasks.Event) error {
	payload, err := json.Marshal(event.Data)
	if err != nil {
		payload = []byte("{}")
	}
	if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.ID, event.Type, payload); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func taskEventStatus(data any) string {
	switch value := data.(type) {
	case *model.Task:
		if value != nil {
			return value.Status
		}
	case model.Task:
		return value.Status
	case map[string]any:
		if status, ok := value["status"].(string); ok {
			return status
		}
	}
	return ""
}

func terminalTaskStatus(status string) bool {
	switch status {
	case model.TaskStatusSucceeded, model.TaskStatusFailed, model.TaskStatusCanceled, model.TaskStatusInterrupted:
		return true
	default:
		return false
	}
}
