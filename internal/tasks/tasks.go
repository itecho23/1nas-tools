// Package tasks implements the persistent SQLite task engine: a FIFO queue,
// typed steps, redacted logs, an SSE event broker and crash recovery.
package tasks

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/model"
)

const timeLayout = time.RFC3339Nano

var (
	// ErrNotFound is returned when a task does not exist.
	ErrNotFound = errors.New("tasks: 任务不存在")
	// ErrStateConflict is returned when a task is in the wrong state for the
	// requested operation.
	ErrStateConflict = errors.New("tasks: 任务状态不允许该操作")
	// ErrNotCancellable is returned when a running task is in a step that
	// must not be interrupted (see RestrictCancel).
	ErrNotCancellable = errors.New("tasks: 任务当前步骤不允许取消")
)

// Failure is a handler error that carries a stable error code for the API and
// the UI remediation hints.
type Failure struct {
	Code    string
	Message string
}

func (f *Failure) Error() string { return f.Message }

// Fail builds a structured task failure.
func Fail(code, message string) *Failure { return &Failure{Code: code, Message: message} }

// Handler executes one task type. Handlers receive a Run that records steps and
// logs. Returning nil marks the task succeeded; returning *Failure preserves
// the error code; a canceled context marks the task canceled.
type Handler func(ctx context.Context, task model.Task, run *Run) error

// CreateParams describes a new task.
type CreateParams struct {
	Type           string
	TargetType     string
	TargetID       string
	Steps          []string
	Payload        any
	IdempotencyKey string
}

// Filter narrows List results.
type Filter struct {
	Status     string
	Type       string
	TargetType string
	TargetID   string
	Limit      int
	Offset     int
}

// Options configures the task service.
type Options struct {
	DB           *sql.DB
	LogDir       string
	Logger       *slog.Logger
	Now          func() time.Time
	HistoryLimit int
	MaxLogLine   int
}

// Service is the task engine.
type Service struct {
	db         *sql.DB
	logDir     string
	logger     *slog.Logger
	now        func() time.Time
	maxLogLine int
	broker     *broker
	queue      chan string

	handlersMu sync.RWMutex
	handlers   map[string]Handler

	startMu sync.Mutex
	started bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	runMu sync.Mutex

	cancelMu sync.Mutex
	cancels  map[string]context.CancelFunc
	// current is the running step of each running task; cancellable lists
	// the steps of a task type that may be interrupted (absent = any step).
	current     map[string]string
	cancellable map[string]map[string]bool
}

// New creates the task service. Start must be called before queued tasks are
// executed.
func New(opts Options) (*Service, error) {
	if opts.DB == nil {
		return nil, errors.New("tasks: 需要 database 句柄")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	maxLogLine := opts.MaxLogLine
	if maxLogLine <= 0 {
		maxLogLine = 4000
	}
	service := &Service{
		db:          opts.DB,
		logDir:      strings.TrimSpace(opts.LogDir),
		logger:      logger,
		now:         now,
		maxLogLine:  maxLogLine,
		broker:      newBroker(opts.HistoryLimit),
		queue:       make(chan string, 128),
		handlers:    map[string]Handler{},
		cancels:     map[string]context.CancelFunc{},
		current:     map[string]string{},
		cancellable: map[string]map[string]bool{},
	}
	if service.logDir != "" {
		if err := os.MkdirAll(service.logDir, 0o750); err != nil {
			return nil, fmt.Errorf("tasks: 创建日志目录 %s 失败: %w", service.logDir, err)
		}
	}
	return service, nil
}

// RestrictCancel limits cancellation of running taskType tasks to steps.
// Cancelling in any other step returns ErrNotCancellable, and once Cancel
// succeeded no further step starts.
func (s *Service) RestrictCancel(taskType string, steps ...string) {
	allowed := map[string]bool{}
	for _, step := range steps {
		allowed[step] = true
	}
	s.cancelMu.Lock()
	s.cancellable[taskType] = allowed
	s.cancelMu.Unlock()
}

// Register binds a handler to a task type.
func (s *Service) Register(taskType string, handler Handler) {
	s.handlersMu.Lock()
	defer s.handlersMu.Unlock()
	s.handlers[taskType] = handler
}

func (s *Service) handler(taskType string) Handler {
	s.handlersMu.RLock()
	defer s.handlersMu.RUnlock()
	return s.handlers[taskType]
}

// Start recovers interrupted tasks and starts the dispatcher.
func (s *Service) Start(ctx context.Context) error {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.started {
		return nil
	}
	child, cancel := context.WithCancel(ctx)
	recovered, err := s.recover(child)
	if err != nil {
		cancel()
		return err
	}
	s.ctx = child
	s.cancel = cancel
	s.started = true
	s.wg.Add(1)
	go s.dispatch()
	s.logger.Info("task engine started", "interrupted_recovered", recovered)
	return nil
}

// Close stops the dispatcher and waits for the running handler to exit.
func (s *Service) Close() {
	s.startMu.Lock()
	if !s.started {
		s.startMu.Unlock()
		return
	}
	s.started = false
	cancel := s.cancel
	s.startMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

func (s *Service) dispatch() {
	defer s.wg.Done()
	// Resume any tasks that were queued before the last panel restart.
	s.enqueueQueued(s.ctx)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case id := <-s.queue:
			s.run(id)
		case <-ticker.C:
			s.enqueueQueued(s.ctx)
		}
	}
}

func (s *Service) enqueue(id string) {
	select {
	case s.queue <- id:
	default:
	}
}

func (s *Service) enqueueQueued(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM tasks WHERE status = ? ORDER BY seq ASC LIMIT 100", model.TaskStatusQueued)
	if err != nil {
		s.logger.Warn("list queued tasks failed", "error", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			s.logger.Warn("scan queued task failed", "error", err)
			continue
		}
		select {
		case s.queue <- id:
		default:
			// The dispatcher is the only consumer; keep the DB handle free and
			// retry on the next poll instead of blocking inside this loop.
		}
	}
}

func (s *Service) run(taskID string) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	task, err := s.Get(context.Background(), taskID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			s.logger.Warn("load task failed", "task_id", taskID, "error", err)
		}
		return
	}
	if task.Status != model.TaskStatusQueued {
		return
	}
	handler := s.handler(task.Type)
	if handler == nil {
		s.finishTask(task, model.TaskStatusFailed, "E_TASK_HANDLER", "任务类型没有注册执行器: "+task.Type)
		return
	}
	started := s.now().UTC()
	if err := s.updateTaskRunning(taskID, started); err != nil {
		s.logger.Error("mark task running failed", "task_id", taskID, "error", err)
		return
	}
	task.Status = model.TaskStatusRunning
	task.StartedAt = &started
	task.Step = ""
	s.publishTask(task)

	runCtx, cancel := context.WithCancel(s.ctx)
	s.setCancel(taskID, cancel)
	defer s.clearCancel(taskID)
	defer cancel()

	run := &Run{svc: s, taskID: taskID}
	handlerErr := func() (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("任务执行器 panic: %v", recovered)
			}
		}()
		return handler(runCtx, *task, run)
	}()

	status := model.TaskStatusSucceeded
	code, message := "", ""
	var failure *Failure
	switch {
	case handlerErr == nil:
	case errors.Is(handlerErr, context.Canceled) || (runCtx.Err() != nil && s.ctx.Err() == nil):
		// Cancelled by the user. Handlers usually wrap the context error in
		// a Failure, so the run context decides, not the error type.
		status = model.TaskStatusCanceled
		code, message = "E_TASK_CANCELED", "任务已取消"
	case errors.As(handlerErr, &failure):
		status = model.TaskStatusFailed
		code = failure.Code
		message = failure.Message
	default:
		status = model.TaskStatusFailed
		code = "E_TASK_FAILED"
		message = handlerErr.Error()
	}
	s.finishTask(task, status, code, message)
}

func (s *Service) setCancel(taskID string, cancel context.CancelFunc) {
	s.cancelMu.Lock()
	defer s.cancelMu.Unlock()
	s.cancels[taskID] = cancel
}

func (s *Service) clearCancel(taskID string) {
	s.cancelMu.Lock()
	defer s.cancelMu.Unlock()
	delete(s.cancels, taskID)
	delete(s.current, taskID)
}

func (s *Service) updateTaskRunning(taskID string, started time.Time) error {
	_, err := s.db.ExecContext(context.Background(),
		"UPDATE tasks SET status = ?, started_at = ?, finished_at = '', error_code = '', error_message = '' WHERE id = ? AND status = ?",
		model.TaskStatusRunning, started.UTC().Format(timeLayout), taskID, model.TaskStatusQueued)
	if err != nil {
		return fmt.Errorf("tasks: 更新任务状态失败: %w", err)
	}
	return nil
}

func (s *Service) finishTask(task *model.Task, status, code, message string) {
	finished := s.now().UTC()
	stepState := model.TaskStepSkipped
	switch status {
	case model.TaskStatusCanceled:
		stepState = model.TaskStepCanceled
	case model.TaskStatusInterrupted:
		stepState = model.TaskStepInterrupted
	}
	runningState := model.TaskStepFailed
	detail := message
	if status == model.TaskStatusCanceled {
		runningState = model.TaskStepCanceled
		detail = "任务已取消"
	}
	_, _ = s.db.ExecContext(context.Background(),
		"UPDATE task_steps SET state = ?, finished_at = ?, detail = CASE WHEN detail = '' THEN ? ELSE detail END WHERE task_id = ? AND state = ?",
		runningState, finished.Format(timeLayout), detail, task.ID, model.TaskStepRunning)
	_, _ = s.db.ExecContext(context.Background(),
		"UPDATE task_steps SET state = ?, detail = '未执行' WHERE task_id = ? AND state = ?",
		stepState, task.ID, model.TaskStepPending)
	progress := 100
	if status != model.TaskStatusSucceeded {
		progress = s.progressOf(context.Background(), task.ID)
	}
	_, err := s.db.ExecContext(context.Background(),
		"UPDATE tasks SET status = ?, finished_at = ?, error_code = ?, error_message = ?, progress = ?, step = '' WHERE id = ?",
		status, finished.Format(timeLayout), code, message, progress, task.ID)
	if err != nil {
		s.logger.Error("finish task failed", "task_id", task.ID, "error", err)
		return
	}
	task.Status = status
	task.FinishedAt = &finished
	task.ErrorCode = code
	task.ErrorMessage = message
	task.Progress = progress
	task.Step = ""
	if refreshed, err := s.Get(context.Background(), task.ID); err == nil {
		task = refreshed
	}
	s.publishTask(task)
}

func (s *Service) recover(ctx context.Context) (int, error) {
	now := s.now().UTC().Format(timeLayout)
	if _, err := s.db.ExecContext(ctx,
		"UPDATE task_steps SET state = ?, finished_at = ?, detail = CASE WHEN detail = '' THEN '管理器重启，任务被中断' ELSE detail END WHERE state = ?",
		model.TaskStepInterrupted, now, model.TaskStepRunning); err != nil {
		return 0, fmt.Errorf("tasks: 恢复任务步骤失败: %w", err)
	}
	result, err := s.db.ExecContext(ctx,
		"UPDATE tasks SET status = ?, finished_at = ?, error_code = 'E_TASK_INTERRUPTED', error_message = '管理器重启，任务被中断', step = '' WHERE status = ?",
		model.TaskStatusInterrupted, now, model.TaskStatusRunning)
	if err != nil {
		return 0, fmt.Errorf("tasks: 恢复任务失败: %w", err)
	}
	count, _ := result.RowsAffected()
	return int(count), nil
}

// Recover exposes crash recovery for callers that manage Start themselves.
func (s *Service) Recover(ctx context.Context) (int, error) { return s.recover(ctx) }

// Create persists a new task and enqueues it. The bool is false when an
// existing task was returned for the same Idempotency-Key.
func (s *Service) Create(ctx context.Context, params CreateParams) (*model.Task, bool, error) {
	params.Type = strings.TrimSpace(params.Type)
	if params.Type == "" {
		return nil, false, errors.New("tasks: 任务类型不能为空")
	}
	steps := make([]string, 0, len(params.Steps))
	seen := map[string]bool{}
	for _, step := range params.Steps {
		step = strings.TrimSpace(step)
		if step == "" || seen[step] {
			continue
		}
		seen[step] = true
		steps = append(steps, step)
	}
	if len(steps) == 0 {
		return nil, false, errors.New("tasks: 任务至少需要一个步骤")
	}
	payload := ""
	if params.Payload != nil {
		encoded, err := json.Marshal(params.Payload)
		if err != nil {
			return nil, false, fmt.Errorf("tasks: 序列化任务参数失败: %w", err)
		}
		payload = string(encoded)
	}
	key := strings.TrimSpace(params.IdempotencyKey)
	if key != "" {
		existing, err := s.byIdempotencyKey(ctx, key)
		if err == nil {
			return existing, false, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, false, err
		}
	}
	id, err := newID("task")
	if err != nil {
		return nil, false, err
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("tasks: 开始事务失败: %w", err)
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO tasks (id, type, target_type, target_id, status, step, progress, error_code, error_message, payload_json, idempotency_key, created_at) VALUES (?, ?, ?, ?, ?, '', 0, '', '', ?, ?, ?)",
		id, params.Type, params.TargetType, params.TargetID, model.TaskStatusQueued, payload, key, now.Format(timeLayout))
	if err != nil {
		_ = tx.Rollback()
		if key != "" {
			if existing, lookupErr := s.byIdempotencyKey(ctx, key); lookupErr == nil {
				return existing, false, nil
			}
		}
		return nil, false, fmt.Errorf("tasks: 创建任务失败: %w", err)
	}
	for index, step := range steps {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO task_steps (task_id, step, seq, state) VALUES (?, ?, ?, ?)",
			id, step, index, model.TaskStepPending); err != nil {
			_ = tx.Rollback()
			return nil, false, fmt.Errorf("tasks: 创建任务步骤失败: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("tasks: 提交任务失败: %w", err)
	}
	task := &model.Task{
		ID:             id,
		Type:           params.Type,
		TargetType:     params.TargetType,
		TargetID:       params.TargetID,
		Status:         model.TaskStatusQueued,
		PayloadJSON:    payload,
		IdempotencyKey: key,
		CreatedAt:      now,
		Steps:          make([]model.TaskStep, 0, len(steps)),
	}
	for _, step := range steps {
		task.Steps = append(task.Steps, model.TaskStep{Step: step, State: model.TaskStepPending})
	}
	s.publishTask(task)
	s.enqueue(id)
	return task, true, nil
}

func (s *Service) byIdempotencyKey(ctx context.Context, key string) (*model.Task, error) {
	var id string
	err := s.db.QueryRowContext(ctx, "SELECT id FROM tasks WHERE idempotency_key = ?", key).Scan(&id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("tasks: 查询幂等任务失败: %w", err)
	}
	return s.Get(ctx, id)
}

// Get loads one task with its steps.
func (s *Service) Get(ctx context.Context, id string) (*model.Task, error) {
	row := s.db.QueryRowContext(ctx,
		"SELECT id, type, target_type, target_id, status, step, progress, error_code, error_message, payload_json, idempotency_key, created_at, started_at, finished_at FROM tasks WHERE id = ?", id)
	task, err := scanTask(row)
	if err != nil {
		return nil, err
	}
	steps, err := s.steps(ctx, id)
	if err != nil {
		return nil, err
	}
	task.Steps = steps
	return task, nil
}

func scanTask(row interface{ Scan(dest ...any) error }) (*model.Task, error) {
	var task model.Task
	var created, started, finished string
	err := row.Scan(&task.ID, &task.Type, &task.TargetType, &task.TargetID, &task.Status, &task.Step,
		&task.Progress, &task.ErrorCode, &task.ErrorMessage, &task.PayloadJSON, &task.IdempotencyKey,
		&created, &started, &finished)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("tasks: 读取任务失败: %w", err)
	}
	task.CreatedAt = parseTime(created)
	if started != "" {
		value := parseTime(started)
		task.StartedAt = &value
	}
	if finished != "" {
		value := parseTime(finished)
		task.FinishedAt = &value
	}
	return &task, nil
}

func (s *Service) steps(ctx context.Context, taskID string) ([]model.TaskStep, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT step, state, started_at, finished_at, detail FROM task_steps WHERE task_id = ? ORDER BY seq ASC", taskID)
	if err != nil {
		return nil, fmt.Errorf("tasks: 读取任务步骤失败: %w", err)
	}
	defer rows.Close()
	steps := make([]model.TaskStep, 0, 8)
	for rows.Next() {
		var step model.TaskStep
		var started, finished string
		if err := rows.Scan(&step.Step, &step.State, &started, &finished, &step.Detail); err != nil {
			return nil, fmt.Errorf("tasks: 扫描任务步骤失败: %w", err)
		}
		if started != "" {
			value := parseTime(started)
			step.StartedAt = &value
		}
		if finished != "" {
			value := parseTime(finished)
			step.FinishedAt = &value
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

// List returns tasks newest first.
func (s *Service) List(ctx context.Context, filter Filter) ([]model.Task, error) {
	query := strings.Builder{}
	query.WriteString("SELECT id, type, target_type, target_id, status, step, progress, error_code, error_message, payload_json, idempotency_key, created_at, started_at, finished_at FROM tasks WHERE 1 = 1")
	args := make([]any, 0, 6)
	if filter.Status != "" {
		query.WriteString(" AND status = ?")
		args = append(args, filter.Status)
	}
	if filter.Type != "" {
		query.WriteString(" AND type = ?")
		args = append(args, filter.Type)
	}
	if filter.TargetType != "" {
		query.WriteString(" AND target_type = ?")
		args = append(args, filter.TargetType)
	}
	if filter.TargetID != "" {
		query.WriteString(" AND target_id = ?")
		args = append(args, filter.TargetID)
	}
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	query.WriteString(" ORDER BY seq DESC LIMIT ? OFFSET ?")
	args = append(args, limit, offset)
	rows, err := s.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("tasks: 查询任务列表失败: %w", err)
	}
	defer rows.Close()
	tasks := make([]model.Task, 0, limit)
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, *task)
	}
	return tasks, rows.Err()
}

// Logs returns the most recent log lines of a task (oldest first).
func (s *Service) Logs(ctx context.Context, taskID string, limit int) ([]model.TaskLog, error) {
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, ts, level, line FROM task_logs WHERE task_id = ? ORDER BY id DESC LIMIT ?", taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("tasks: 读取任务日志失败: %w", err)
	}
	defer rows.Close()
	logs := make([]model.TaskLog, 0, limit)
	for rows.Next() {
		var entry model.TaskLog
		var ts string
		if err := rows.Scan(&entry.Seq, &ts, &entry.Level, &entry.Line); err != nil {
			return nil, fmt.Errorf("tasks: 扫描任务日志失败: %w", err)
		}
		entry.TS = parseTime(ts)
		entry.TaskID = taskID
		logs = append(logs, entry)
	}
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}
	return logs, rows.Err()
}

// Subscribe returns buffered events after the given event id plus a live
// subscription.
func (s *Service) Subscribe(taskID string, after int64) ([]Event, *Subscription) {
	return s.broker.subscribe(taskID, after)
}

// NextEventID reserves an event id for a manually sent snapshot.
func (s *Service) NextEventID() int64 { return s.broker.NextID() }

// Cancel stops a queued or running task.
func (s *Service) Cancel(ctx context.Context, taskID string) error {
	task, err := s.Get(ctx, taskID)
	if err != nil {
		return err
	}
	switch task.Status {
	case model.TaskStatusQueued:
		finished := s.now().UTC()
		if _, err := s.db.ExecContext(ctx,
			"UPDATE tasks SET status = ?, finished_at = ?, error_code = 'E_TASK_CANCELED', error_message = '任务已取消' WHERE id = ? AND status = ?",
			model.TaskStatusCanceled, finished.Format(timeLayout), taskID, model.TaskStatusQueued); err != nil {
			return fmt.Errorf("tasks: 取消任务失败: %w", err)
		}
		_, _ = s.db.ExecContext(ctx,
			"UPDATE task_steps SET state = ?, detail = '任务已取消' WHERE task_id = ? AND state = ?",
			model.TaskStepCanceled, taskID, model.TaskStepPending)
		task.Status = model.TaskStatusCanceled
		task.FinishedAt = &finished
		s.publishTask(task)
		return nil
	case model.TaskStatusRunning:
		s.cancelMu.Lock()
		defer s.cancelMu.Unlock()
		cancel := s.cancels[taskID]
		if cancel == nil {
			return ErrStateConflict
		}
		if allowed, restricted := s.cancellable[task.Type]; restricted && s.current[taskID] != "" && !allowed[s.current[taskID]] {
			return fmt.Errorf("%w（%s）", ErrNotCancellable, s.current[taskID])
		}
		cancel()
		return nil
	default:
		return ErrStateConflict
	}
}

// Retry clones a failed, canceled or interrupted task into a fresh queued task.
func (s *Service) Retry(ctx context.Context, taskID string) (*model.Task, error) {
	task, err := s.Get(ctx, taskID)
	if err != nil {
		return nil, err
	}
	switch task.Status {
	case model.TaskStatusFailed, model.TaskStatusCanceled, model.TaskStatusInterrupted:
	default:
		return nil, ErrStateConflict
	}
	steps := make([]string, 0, len(task.Steps))
	for _, step := range task.Steps {
		steps = append(steps, step.Step)
	}
	var payload any
	if task.PayloadJSON != "" {
		var raw json.RawMessage
		if err := json.Unmarshal([]byte(task.PayloadJSON), &raw); err == nil {
			payload = raw
		}
	}
	created, _, err := s.Create(ctx, CreateParams{
		Type:       task.Type,
		TargetType: task.TargetType,
		TargetID:   task.TargetID,
		Steps:      steps,
		Payload:    payload,
	})
	return created, err
}

// Run records the progress of one handler invocation.
type Run struct {
	svc    *Service
	taskID string
}

// Log appends a redacted log line.
func (r *Run) Log(level, line string) {
	_ = r.svc.AppendLog(context.Background(), r.taskID, level, line)
}

// Step runs fn as a named task step, recording its state transitions.
func (r *Run) Step(ctx context.Context, name string, fn func(context.Context) error) error {
	// Record the step under cancelMu: a Cancel that won the race has already
	// cancelled ctx, so the step is skipped instead of being interrupted.
	r.svc.cancelMu.Lock()
	r.svc.current[r.taskID] = name
	r.svc.cancelMu.Unlock()
	if err := r.svc.beginStep(ctx, r.taskID, name); err != nil {
		return err
	}
	var err error
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	} else {
		err = fn(ctx)
	}
	state := model.TaskStepSucceeded
	detail := ""
	if err != nil {
		if errors.Is(err, context.Canceled) {
			state = model.TaskStepCanceled
			detail = "任务已取消"
		} else {
			state = model.TaskStepFailed
			detail = err.Error()
		}
	}
	if finishErr := r.svc.finishStep(context.Background(), r.taskID, name, state, detail); finishErr != nil {
		r.svc.logger.Warn("finish step failed", "task_id", r.taskID, "step", name, "error", finishErr)
	}
	return err
}

func (s *Service) beginStep(ctx context.Context, taskID, name string) error {
	now := s.now().UTC().Format(timeLayout)
	result, err := s.db.ExecContext(ctx,
		"UPDATE task_steps SET state = ?, started_at = ? WHERE task_id = ? AND step = ? AND state IN (?, ?)",
		model.TaskStepRunning, now, taskID, name, model.TaskStepPending, model.TaskStepRunning)
	if err != nil {
		return fmt.Errorf("tasks: 开始步骤失败: %w", err)
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		var count int
		if err := s.db.QueryRowContext(ctx,
			"SELECT COUNT(1) FROM task_steps WHERE task_id = ? AND step = ?", taskID, name).Scan(&count); err != nil {
			return fmt.Errorf("tasks: 检查任务步骤失败: %w", err)
		}
		if count == 0 {
			return fmt.Errorf("tasks: 未定义的任务步骤 %q", name)
		}
		if _, err := s.db.ExecContext(ctx,
			"UPDATE task_steps SET state = ?, started_at = ? WHERE task_id = ? AND step = ?",
			model.TaskStepRunning, now, taskID, name); err != nil {
			return fmt.Errorf("tasks: 开始步骤失败: %w", err)
		}
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE tasks SET step = ? WHERE id = ?", name, taskID); err != nil {
		return fmt.Errorf("tasks: 更新任务步骤失败: %w", err)
	}
	if step, err := s.step(ctx, taskID, name); err == nil {
		s.publishStep(taskID, step)
	}
	if task, err := s.Get(ctx, taskID); err == nil {
		s.publishTask(task)
	}
	return nil
}

func (s *Service) finishStep(ctx context.Context, taskID, name, state, detail string) error {
	now := s.now().UTC().Format(timeLayout)
	if _, err := s.db.ExecContext(ctx,
		"UPDATE task_steps SET state = ?, finished_at = ?, detail = ? WHERE task_id = ? AND step = ?",
		state, now, detail, taskID, name); err != nil {
		return fmt.Errorf("tasks: 完成步骤失败: %w", err)
	}
	progress := s.progressOf(ctx, taskID)
	if _, err := s.db.ExecContext(ctx, "UPDATE tasks SET progress = ? WHERE id = ?", progress, taskID); err != nil {
		return fmt.Errorf("tasks: 更新任务进度失败: %w", err)
	}
	if step, err := s.step(ctx, taskID, name); err == nil {
		s.publishStep(taskID, step)
	}
	if task, err := s.Get(ctx, taskID); err == nil {
		s.publishTask(task)
	}
	return nil
}

func (s *Service) step(ctx context.Context, taskID, name string) (model.TaskStep, error) {
	var step model.TaskStep
	var started, finished string
	err := s.db.QueryRowContext(ctx,
		"SELECT step, state, started_at, finished_at, detail FROM task_steps WHERE task_id = ? AND step = ?", taskID, name).
		Scan(&step.Step, &step.State, &started, &finished, &step.Detail)
	if err != nil {
		return step, err
	}
	if started != "" {
		value := parseTime(started)
		step.StartedAt = &value
	}
	if finished != "" {
		value := parseTime(finished)
		step.FinishedAt = &value
	}
	return step, nil
}

func (s *Service) progressOf(ctx context.Context, taskID string) int {
	var total, done int
	err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(1), COALESCE(SUM(CASE WHEN state = ? THEN 1 ELSE 0 END), 0) FROM task_steps WHERE task_id = ?",
		model.TaskStepSucceeded, taskID).Scan(&total, &done)
	if err != nil || total == 0 {
		return 0
	}
	return done * 100 / total
}

// AppendLog persists one redacted log line and publishes it over SSE.
func (s *Service) AppendLog(ctx context.Context, taskID, level, line string) error {
	level = strings.ToLower(strings.TrimSpace(level))
	switch level {
	case "debug", "info", "warn", "error":
	default:
		level = "info"
	}
	line = redactLine(line)
	if len(line) > s.maxLogLine {
		line = line[:s.maxLogLine] + "...(truncated)"
	}
	ts := s.now().UTC()
	result, err := s.db.ExecContext(ctx,
		"INSERT INTO task_logs (task_id, ts, level, line) VALUES (?, ?, ?, ?)",
		taskID, ts.Format(timeLayout), level, line)
	if err != nil {
		return fmt.Errorf("tasks: 写入任务日志失败: %w", err)
	}
	seq, _ := result.LastInsertId()
	if s.logDir != "" {
		path := filepath.Join(s.logDir, filepath.Base(taskID)+".log")
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "%s %-5s %s\n", ts.Format(time.RFC3339), level, line)
			_ = file.Close()
		} else {
			s.logger.Warn("append task log file failed", "task_id", taskID, "error", err)
		}
	}
	s.publishLog(model.TaskLog{Seq: seq, TS: ts, Level: level, Line: line, TaskID: taskID})
	return nil
}

func (s *Service) publishTask(task *model.Task) {
	if task == nil {
		return
	}
	s.broker.publish(Event{Type: EventTask, TaskID: task.ID, Data: task})
}

func (s *Service) publishStep(taskID string, step model.TaskStep) {
	s.broker.publish(Event{Type: EventStep, TaskID: taskID, Data: step})
}

func (s *Service) publishLog(entry model.TaskLog) {
	s.broker.publish(Event{Type: EventLog, TaskID: entry.TaskID, Data: entry})
}

var (
	logSecretPattern = regexp.MustCompile(`(?i)([A-Za-z0-9_.-]*(?:password|passwd|secret|token|api[_-]?key|access[_-]?key)[A-Za-z0-9_.-]*\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s,;]+)`)
	logURLPattern    = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s:@]+:[^/\s@]+@`)
)

func redactLine(line string) string {
	line = logSecretPattern.ReplaceAllString(line, "$1***")
	line = logURLPattern.ReplaceAllString(line, "$1***:***@")
	return line
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(timeLayout, raw)
	if err == nil {
		return t
	}
	t, _ = time.Parse(time.RFC3339, raw)
	return t
}

func newID(prefix string) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("tasks: 生成 ID 失败: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(buf), nil
}
