package tasks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/store"
)

func newTestService(t *testing.T, logDir string) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	service, err := New(Options{DB: st.DB(), LogDir: logDir})
	if err != nil {
		t.Fatalf("tasks.New: %v", err)
	}
	return service, st
}

func waitForStatus(t *testing.T, service *Service, taskID, status string) *model.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		task, err := service.Get(context.Background(), taskID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if task.Status == status {
			return task
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s still %s, want %s", taskID, task.Status, status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTaskLifecycleStepsAndLogs(t *testing.T) {
	logDir := t.TempDir()
	service, _ := newTestService(t, logDir)
	service.Register("demo", func(ctx context.Context, task model.Task, run *Run) error {
		run.Log("info", "开始执行 password=s3cr3t-value")
		if err := run.Step(ctx, "validate", func(ctx context.Context) error {
			run.Log("debug", "校验通过")
			return nil
		}); err != nil {
			return err
		}
		return run.Step(ctx, "apply", func(ctx context.Context) error {
			run.Log("info", "应用完成")
			return nil
		})
	})
	if err := service.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer service.Close()

	task, created, err := service.Create(context.Background(), CreateParams{
		Type: "demo", TargetType: "app", TargetID: "demo-app",
		Steps: []string{"validate", "apply"},
	})
	if err != nil || !created {
		t.Fatalf("Create: %v created=%t", err, created)
	}
	if task.Status != model.TaskStatusQueued || len(task.Steps) != 2 {
		t.Fatalf("created task = %+v", task)
	}
	finished := waitForStatus(t, service, task.ID, model.TaskStatusSucceeded)
	if finished.Progress != 100 || finished.StartedAt == nil || finished.FinishedAt == nil {
		t.Fatalf("finished task = %+v", finished)
	}
	for _, step := range finished.Steps {
		if step.State != model.TaskStepSucceeded || step.StartedAt == nil || step.FinishedAt == nil {
			t.Fatalf("step = %+v", step)
		}
	}
	logs, err := service.Logs(context.Background(), task.ID, 100)
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if len(logs) != 3 {
		t.Fatalf("logs = %+v", logs)
	}
	for _, entry := range logs {
		if strings.Contains(entry.Line, "s3cr3t-value") {
			t.Fatalf("log line was not redacted: %s", entry.Line)
		}
	}
	file, err := os.ReadFile(filepath.Join(logDir, task.ID+".log"))
	if err != nil {
		t.Fatalf("task log file: %v", err)
	}
	if strings.Contains(string(file), "s3cr3t-value") {
		t.Fatalf("log file leaked secret: %s", file)
	}
}

func TestTaskFailureCarriesCode(t *testing.T) {
	service, _ := newTestService(t, t.TempDir())
	service.Register("failing", func(ctx context.Context, task model.Task, run *Run) error {
		return run.Step(ctx, "pull", func(ctx context.Context) error {
			return Fail("E_TEST_PULL", "拉取镜像失败")
		})
	})
	if err := service.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer service.Close()
	task, _, err := service.Create(context.Background(), CreateParams{Type: "failing", Steps: []string{"pull", "apply"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	finished := waitForStatus(t, service, task.ID, model.TaskStatusFailed)
	if finished.ErrorCode != "E_TEST_PULL" || finished.ErrorMessage != "拉取镜像失败" {
		t.Fatalf("failure = %s / %s", finished.ErrorCode, finished.ErrorMessage)
	}
	if finished.Steps[0].State != model.TaskStepFailed || finished.Steps[1].State != model.TaskStepSkipped {
		t.Fatalf("steps = %+v", finished.Steps)
	}
}

func TestRecoverMarksRunningInterrupted(t *testing.T) {
	service, st := newTestService(t, t.TempDir())
	task, _, err := service.Create(context.Background(), CreateParams{Type: "demo", Steps: []string{"validate", "apply"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := st.DB().Exec("UPDATE tasks SET status = ?, started_at = ? WHERE id = ?", model.TaskStatusRunning, time.Now().UTC().Format(time.RFC3339Nano), task.ID); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	if _, err := st.DB().Exec("UPDATE task_steps SET state = ? WHERE task_id = ? AND step = ?", model.TaskStepRunning, task.ID, "validate"); err != nil {
		t.Fatalf("mark step running: %v", err)
	}
	count, err := service.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if count != 1 {
		t.Fatalf("recovered = %d", count)
	}
	recovered, err := service.Get(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if recovered.Status != model.TaskStatusInterrupted || recovered.ErrorCode != "E_TASK_INTERRUPTED" {
		t.Fatalf("recovered task = %+v", recovered)
	}
	if recovered.Steps[0].State != model.TaskStepInterrupted {
		t.Fatalf("recovered step = %+v", recovered.Steps[0])
	}
}

func TestBrokerReplayAndSubscription(t *testing.T) {
	service, _ := newTestService(t, t.TempDir())
	task, _, err := service.Create(context.Background(), CreateParams{Type: "demo", Steps: []string{"validate"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	replay, subscription := service.Subscribe(task.ID, 0)
	defer subscription.Close()
	if len(replay) == 0 {
		t.Fatal("expected the initial task event in history")
	}
	firstID := replay[0].ID
	if err := service.AppendLog(context.Background(), task.ID, "info", "hello"); err != nil {
		t.Fatalf("AppendLog: %v", err)
	}
	select {
	case event := <-subscription.C:
		if event.Type != EventLog || event.ID <= firstID {
			t.Fatalf("live event = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live event")
	}
	recent := service.broker.historyAfter(task.ID, firstID)
	if len(recent) == 0 || recent[len(recent)-1].Type != EventLog {
		t.Fatalf("history after = %+v", recent)
	}
}

func TestCancelQueuedTaskAndRetry(t *testing.T) {
	service, _ := newTestService(t, t.TempDir())
	task, _, err := service.Create(context.Background(), CreateParams{Type: "demo", Steps: []string{"validate"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := service.Cancel(context.Background(), task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	canceled, _ := service.Get(context.Background(), task.ID)
	if canceled.Status != model.TaskStatusCanceled {
		t.Fatalf("canceled = %+v", canceled)
	}
	retried, err := service.Retry(context.Background(), task.ID)
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if retried.ID == task.ID || retried.Status != model.TaskStatusQueued {
		t.Fatalf("retried = %+v", retried)
	}
	if _, err := service.Retry(context.Background(), retried.ID); !errors.Is(err, ErrStateConflict) {
		t.Fatalf("retry queued task error = %v", err)
	}
}
