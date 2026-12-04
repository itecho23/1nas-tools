package tasks

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
)

func waitStatus(t *testing.T, svc *Service, id, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := svc.Get(context.Background(), id)
		if got != nil && got.Status == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s status = %v, want %s", id, got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRestrictCancelBlocksUnsafeSteps(t *testing.T) {
	svc, _ := newTestService(t, t.TempDir())
	svc.RestrictCancel("guarded", "prepare")
	inApply := make(chan struct{})
	release := make(chan struct{})
	applied := make(chan bool, 1)
	svc.Register("guarded", func(ctx context.Context, task model.Task, run *Run) error {
		if err := run.Step(ctx, "prepare", func(context.Context) error { return nil }); err != nil {
			return err
		}
		return run.Step(ctx, "apply", func(context.Context) error {
			close(inApply)
			<-release
			applied <- true
			return nil
		})
	})
	if err := svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	task, _, err := svc.Create(context.Background(), CreateParams{Type: "guarded", Steps: []string{"prepare", "apply"}})
	if err != nil {
		t.Fatal(err)
	}
	<-inApply
	if err := svc.Cancel(context.Background(), task.ID); !errors.Is(err, ErrNotCancellable) {
		t.Fatalf("cancel during apply = %v", err)
	}
	close(release)
	waitStatus(t, svc, task.ID, model.TaskStatusSucceeded)
	if !<-applied {
		t.Fatal("apply must have completed")
	}
}

func TestCancelSkipsLaterSteps(t *testing.T) {
	svc, _ := newTestService(t, t.TempDir())
	svc.RestrictCancel("guarded2", "pull")
	inPull := make(chan struct{})
	applyRan := make(chan bool, 1)
	svc.Register("guarded2", func(ctx context.Context, task model.Task, run *Run) error {
		_ = run.Step(ctx, "pull", func(stepCtx context.Context) error {
			close(inPull)
			<-stepCtx.Done()
			return stepCtx.Err()
		})
		err := run.Step(ctx, "apply", func(context.Context) error { applyRan <- true; return nil })
		applyRan <- false
		return err
	})
	if err := svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	task, _, _ := svc.Create(context.Background(), CreateParams{Type: "guarded2", Steps: []string{"pull", "apply"}})
	<-inPull
	if err := svc.Cancel(context.Background(), task.ID); err != nil {
		t.Fatalf("cancel during pull = %v", err)
	}
	waitStatus(t, svc, task.ID, model.TaskStatusCanceled)
	if <-applyRan {
		t.Fatal("no step may start after a successful cancel")
	}
}
