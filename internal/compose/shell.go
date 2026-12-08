package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ShellOptions configures the production compose executor.
type ShellOptions struct {
	// Bin is the compose command line. Empty reads PANEL_COMPOSE_BIN and then
	// falls back to "docker compose".
	Bin string
	// Logger receives command lifecycle messages.
	Logger *slog.Logger
	// Logf receives redacted output lines. When nil they go to Logger at info
	// level.
	Logf func(level, line string)
	// Redactor masks secrets in captured output.
	Redactor *Redactor
	// ExtraEnv adds environment variables to the compose process.
	ExtraEnv map[string]string
	// HealthInterval is the poll interval used by Health. Defaults to 2s.
	HealthInterval time.Duration
}

// ShellExecutor runs a fixed compose binary through os/exec. The binary and
// its arguments are never derived from user input.
type ShellExecutor struct {
	bin            []string
	logger         *slog.Logger
	logf           func(level, line string)
	redactor       *Redactor
	extraEnv       map[string]string
	healthInterval time.Duration
	logMu          sync.Mutex
}

// NewShellExecutor builds the production compose executor.
func NewShellExecutor(opts ShellOptions) (*ShellExecutor, error) {
	bin := strings.TrimSpace(opts.Bin)
	if bin == "" {
		bin = strings.TrimSpace(os.Getenv("PANEL_COMPOSE_BIN"))
	}
	if bin == "" {
		bin = "docker compose"
	}
	parts, err := splitCommandLine(bin)
	if err != nil {
		return nil, fmt.Errorf("compose: 无法解析 compose 命令 %q: %w", bin, err)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	redactor := opts.Redactor
	if redactor == nil {
		redactor = NewRedactor()
	}
	interval := opts.HealthInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &ShellExecutor{
		bin:            parts,
		logger:         logger,
		logf:           opts.Logf,
		redactor:       redactor,
		extraEnv:       opts.ExtraEnv,
		healthInterval: interval,
	}, nil
}

// Redactor returns the executor redactor so callers can register app secrets.
func (e *ShellExecutor) Redactor() *Redactor { return e.redactor }

// AddSecrets registers generated app secrets so they never appear in compose
// logs or error output.
func (e *ShellExecutor) AddSecrets(values ...string) { e.redactor.Add(values...) }

// Config renders and validates the compose project.
func (e *ShellExecutor) Config(ctx context.Context, project Project) (string, error) {
	return e.runQuiet(ctx, project, "config")
}

// Pull pulls all service images.
func (e *ShellExecutor) Pull(ctx context.Context, project Project) error {
	_, err := e.run(ctx, project, "pull")
	return err
}

// Up creates and starts containers, waiting for convergence.
func (e *ShellExecutor) Up(ctx context.Context, project Project) error {
	_, err := e.run(ctx, project, "up", "-d", "--wait", "--remove-orphans")
	return err
}

// Down stops and removes containers and networks, keeping volumes and data.
func (e *ShellExecutor) Down(ctx context.Context, project Project) error {
	_, err := e.run(ctx, project, "down", "--remove-orphans")
	return err
}

// PS lists the project containers.
func (e *ShellExecutor) PS(ctx context.Context, project Project) ([]ServiceStatus, error) {
	output, err := e.runQuiet(ctx, project, "ps", "--all", "--format", "json")
	if err != nil {
		return nil, err
	}
	return parsePSOutput(output)
}

// Health polls compose ps until every service is running and healthy.
func (e *ShellExecutor) Health(ctx context.Context, project Project) error {
	healthCtx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		healthCtx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	var lastErr error
	for {
		statuses, err := e.PS(healthCtx, project)
		if err == nil {
			lastErr = evaluateHealth(statuses)
			if lastErr == nil {
				return nil
			}
		} else {
			lastErr = err
		}
		select {
		case <-healthCtx.Done():
			if lastErr == nil {
				lastErr = healthCtx.Err()
			}
			return &Error{Op: "health", Message: "等待健康检查超时: " + lastErr.Error()}
		case <-time.After(e.healthInterval):
		}
	}
}

func evaluateHealth(statuses []ServiceStatus) error {
	if len(statuses) == 0 {
		return errors.New("没有容器状态")
	}
	var unhealthy []string
	for _, status := range statuses {
		if IsTerminalState(strings.ToLower(status.State)) {
			unhealthy = append(unhealthy, fmt.Sprintf("%s=%s", status.Service, status.State))
			continue
		}
		if state := strings.ToLower(status.State); state != "" && state != "running" {
			unhealthy = append(unhealthy, fmt.Sprintf("%s=%s", status.Service, status.State))
			continue
		}
		if health := strings.ToLower(status.Health); health != "" && health != "healthy" {
			unhealthy = append(unhealthy, fmt.Sprintf("%s health=%s", status.Service, status.Health))
		}
	}
	if len(unhealthy) > 0 {
		return fmt.Errorf("服务未就绪: %s", strings.Join(unhealthy, ", "))
	}
	return nil
}

func parsePSOutput(output string) ([]ServiceStatus, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return []ServiceStatus{}, nil
	}
	var statuses []ServiceStatus
	if err := json.Unmarshal([]byte(trimmed), &statuses); err == nil {
		return statuses, nil
	}
	// Older compose versions emit one JSON object per line.
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var status ServiceStatus
		if err := json.Unmarshal([]byte(line), &status); err != nil {
			return nil, fmt.Errorf("compose: 无法解析 ps 输出: %w", err)
		}
		statuses = append(statuses, status)
	}
	return statuses, nil
}

func (e *ShellExecutor) run(ctx context.Context, project Project, args ...string) (string, error) {
	return e.runWithMode(ctx, project, false, args...)
}

func (e *ShellExecutor) runQuiet(ctx context.Context, project Project, args ...string) (string, error) {
	return e.runWithMode(ctx, project, true, args...)
}

func (e *ShellExecutor) runWithMode(ctx context.Context, project Project, quiet bool, args ...string) (string, error) {
	if strings.TrimSpace(project.Dir) == "" {
		return "", &Error{Op: args[0], Message: "compose 目录为空"}
	}
	commandArgs := []string{"--project-name", project.Name, "--file", "compose.yaml"}
	if _, err := os.Stat(filepath.Join(project.Dir, ".env")); err == nil {
		commandArgs = append(commandArgs, "--env-file", ".env")
	}
	commandArgs = append(commandArgs, args...)
	e.logMessage("debug", fmt.Sprintf("compose %s (%s)", strings.Join(args, " "), project.Name))
	return e.runCommand(ctx, project.Dir, append(append([]string(nil), e.bin...), commandArgs...), args[0], quiet)
}

// runCommand runs argv in dir, streaming redacted output to the task log, and
// returns the redacted output. op names the operation in errors.
func (e *ShellExecutor) runCommand(ctx context.Context, dir string, argv []string, op string, quiet bool) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for key, value := range e.extraEnv {
		cmd.Env = append(cmd.Env, key+"="+value)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", &Error{Op: op, Message: err.Error()}
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", &Error{Op: op, Message: err.Error()}
	}
	var buffer bytes.Buffer
	var writeMu sync.Mutex
	collector := func(reader io.Reader) {
		logf := e.logMessage
		if quiet {
			logf = func(string, string) {}
		}
		writer := &lineWriter{redactor: e.redactor, logf: logf, buffer: &buffer, mu: &writeMu}
		_, _ = io.Copy(writer, reader)
		writer.flush()
	}
	// Start before reading, and drain both pipes before Wait: Wait closes the
	// pipes, so calling it first can drop the last output lines.
	if runErr := cmd.Start(); runErr != nil {
		return "", &Error{Op: op, Message: runErr.Error()}
	}
	done := make(chan struct{}, 2)
	go func() { defer func() { done <- struct{}{} }(); collector(stdout) }()
	go func() { defer func() { done <- struct{}{} }(); collector(stderr) }()
	<-done
	<-done
	waitErr := cmd.Wait()
	writeMu.Lock()
	output := strings.TrimSpace(buffer.String())
	writeMu.Unlock()
	redacted := e.redactor.Redact(output)
	if waitErr != nil {
		message := waitErr.Error()
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			message = fmt.Sprintf("退出码 %d", exitErr.ExitCode())
		}
		if tail := tailLines(redacted, 20); tail != "" {
			return redacted, &Error{Op: op, Message: message, Output: tail}
		}
		return redacted, &Error{Op: op, Message: message}
	}
	return redacted, nil
}

func (e *ShellExecutor) logMessage(level, line string) {
	line = e.redactor.Redact(line)
	e.logMu.Lock()
	defer e.logMu.Unlock()
	if e.logf != nil {
		e.logf(level, line)
		return
	}
	switch level {
	case "error":
		e.logger.Error("compose", "line", line)
	case "warn":
		e.logger.Warn("compose", "line", line)
	case "debug":
		e.logger.Debug("compose", "line", line)
	default:
		e.logger.Info("compose", "line", line)
	}
}

type lineWriter struct {
	redactor *Redactor
	logf     func(level, line string)
	buffer   *bytes.Buffer
	mu       *sync.Mutex
	pending  bytes.Buffer
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.buffer.Write(p)
	w.mu.Unlock()
	w.pending.Write(p)
	for {
		line, err := w.pending.ReadString('\n')
		if err != nil {
			w.pending.WriteString(line)
			break
		}
		w.emit(line)
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	if w.pending.Len() > 0 {
		w.emit(w.pending.String())
		w.pending.Reset()
	}
}

func (w *lineWriter) emit(line string) {
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return
	}
	w.logf("info", line)
}

func tailLines(text string, count int) string {
	lines := strings.Split(text, "\n")
	if len(lines) <= count {
		return strings.Join(lines, "\n")
	}
	return strings.Join(lines[len(lines)-count:], "\n")
}

// splitCommandLine splits a configured command line into argv. It supports
// single and double quotes so paths with spaces keep working.
func splitCommandLine(input string) ([]string, error) {
	var parts []string
	var current strings.Builder
	var quote rune
	escaped := false
	hasToken := false
	for _, r := range input {
		switch {
		case escaped:
			current.WriteRune(r)
			escaped = false
			hasToken = true
		case r == '\\':
			escaped = true
			hasToken = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			hasToken = true
		case r == ' ' || r == '\t' || r == '\n':
			if hasToken {
				parts = append(parts, current.String())
				current.Reset()
				hasToken = false
			}
		default:
			current.WriteRune(r)
			hasToken = true
		}
	}
	if escaped {
		return nil, errors.New("命令以未完成的转义结尾")
	}
	if quote != 0 {
		return nil, errors.New("命令包含未闭合的引号")
	}
	if hasToken {
		parts = append(parts, current.String())
	}
	if len(parts) == 0 {
		return nil, errors.New("命令为空")
	}
	return parts, nil
}
