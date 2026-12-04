package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/tasks"
)

// activeInstanceTask returns a queued or running task that targets the
// instance, if any.
func (s *Server) activeInstanceTask(ctx context.Context, instanceID string) (*model.Task, error) {
	for _, status := range []string{model.TaskStatusRunning, model.TaskStatusQueued} {
		list, err := s.tasks.List(ctx, tasks.Filter{TargetType: "instance", TargetID: instanceID, Status: status, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(list) > 0 {
			return &list[0], nil
		}
	}
	return nil, nil
}

// createInstanceTask creates a task for one instance unless another task for
// the same instance is still queued or running: two concurrent operations on
// one compose project (for example an update and a restart) would race.
// The check and the insert happen under instanceMu, so two requests cannot
// both pass the check. An idempotent replay of the active task is allowed.
func (s *Server) createInstanceTask(ctx context.Context, params tasks.CreateParams) (*model.Task, *deploymentError) {
	s.instanceMu.Lock()
	defer s.instanceMu.Unlock()
	active, err := s.activeInstanceTask(ctx, params.TargetID)
	if err != nil {
		return nil, &deploymentError{code: CodeInternal, message: "查询实例任务失败"}
	}
	if active != nil && (params.IdempotencyKey == "" || active.IdempotencyKey != params.IdempotencyKey) {
		return nil, &deploymentError{
			code:    CodeTaskStateConflict,
			message: fmt.Sprintf("该应用有正在进行的任务（%s），请等待它结束后再操作", taskTypeLabel(active.Type)),
			details: map[string]any{"instanceId": params.TargetID, "taskId": active.ID},
		}
	}
	params.TargetType = "instance"
	task, _, err := s.tasks.Create(ctx, params)
	if err != nil {
		return nil, &deploymentError{code: CodeInternal, message: "创建任务失败"}
	}
	return task, nil
}

func taskTypeLabel(taskType string) string {
	switch taskType {
	case model.TaskTypeInstanceAction:
		return "启动/停止/重启/卸载"
	case model.TaskTypeInstanceConfigUpdate:
		return "修改配置"
	case model.TaskTypeInstanceUpdate:
		return "更新"
	case model.TaskTypeDeploy:
		return "部署"
	case model.TaskTypeInstanceBackup:
		return "备份"
	case model.TaskTypeInstanceRestore:
		return "恢复备份"
	}
	return taskType
}

func writeTaskCreateError(w http.ResponseWriter, derr *deploymentError) {
	status := http.StatusInternalServerError
	if derr.code == CodeTaskStateConflict {
		status = http.StatusConflict
	}
	writeError(w, status, derr.code, derr.message, derr.details)
}
