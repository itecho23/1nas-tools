package compose

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// LogReader reads container logs of a project. It is optional: executors
// that cannot read logs (test fakes) simply do not implement it.
type LogReader interface {
	Logs(ctx context.Context, project Project, opts LogOptions) ([]LogLine, error)
	Services(ctx context.Context, project Project) ([]string, error)
}

// LogOptions selects which log lines to return.
type LogOptions struct {
	Service string // empty = every service
	Tail    int    // last N lines per container; <=0 uses 200
	Since   string // RFC3339 timestamp or Go duration (e.g. 10m); optional
}

// LogLine is one parsed `docker compose logs --timestamps` line.
type LogLine struct {
	Container string `json:"container,omitempty"`
	Time      string `json:"time,omitempty"`
	Text      string `json:"text"`
}

// ErrLogsUnsupported is returned when the executor cannot read logs.
var ErrLogsUnsupported = errors.New("当前执行器不支持读取容器日志")

// MaxLogTail bounds the number of lines a single request can ask for.
const MaxLogTail = 2000

// Logs runs `docker compose logs`. Output is redacted and never written to the
// panel log.
func (e *ShellExecutor) Logs(ctx context.Context, project Project, opts LogOptions) ([]LogLine, error) {
	tail := opts.Tail
	if tail <= 0 {
		tail = 200
	}
	if tail > MaxLogTail {
		tail = MaxLogTail
	}
	args := []string{"--project-name", project.Name, "--file", "compose.yaml"}
	args = append(args, envFileArgs(project)...)
	args = append(args, "logs", "--no-color", "--timestamps", "--tail", strconv.Itoa(tail))
	if since := strings.TrimSpace(opts.Since); since != "" {
		args = append(args, "--since", since)
	}
	if service := strings.TrimSpace(opts.Service); service != "" {
		args = append(args, service)
	}
	output, err := e.runCommand(ctx, project.Dir, append(append([]string(nil), e.bin...), args...), "logs", true)
	if err != nil {
		return nil, err
	}
	return ParseLogs(output), nil
}

// Services lists the services of the project.
func (e *ShellExecutor) Services(ctx context.Context, project Project) ([]string, error) {
	args := []string{"--project-name", project.Name, "--file", "compose.yaml"}
	args = append(args, envFileArgs(project)...)
	args = append(args, "config", "--services")
	output, err := e.runCommand(ctx, project.Dir, append(append([]string(nil), e.bin...), args...), "config", true)
	if err != nil {
		return nil, err
	}
	var services []string
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			services = append(services, line)
		}
	}
	return services, nil
}

// ParseLogs splits "container  | 2026-12-03T00:47:00.123Z message" lines.
// Lines without the prefix (continuations, warnings) keep only Text.
func ParseLogs(output string) []LogLine {
	lines := []LogLine{}
	for _, raw := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		line := LogLine{Text: raw}
		if container, rest, ok := strings.Cut(raw, " | "); ok && !strings.Contains(strings.TrimSpace(container), " ") {
			line.Container = strings.TrimSpace(container)
			rest = strings.TrimPrefix(rest, " ")
			if stamp, text, ok := strings.Cut(rest, " "); ok && looksLikeTime(stamp) {
				line.Time = stamp
				line.Text = text
			} else if looksLikeTime(rest) {
				line.Time = rest
				line.Text = ""
			} else {
				line.Text = rest
			}
		}
		lines = append(lines, line)
	}
	return lines
}

func looksLikeTime(value string) bool {
	if len(value) < 20 {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}

// Logs forwards to the wrapped executor when it can read logs.
func (m *MirrorExecutor) Logs(ctx context.Context, project Project, opts LogOptions) ([]LogLine, error) {
	if reader, ok := m.Executor.(LogReader); ok {
		return reader.Logs(ctx, project, opts)
	}
	return nil, ErrLogsUnsupported
}

// Services forwards to the wrapped executor when it can read logs.
func (m *MirrorExecutor) Services(ctx context.Context, project Project) ([]string, error) {
	if reader, ok := m.Executor.(LogReader); ok {
		return reader.Services(ctx, project)
	}
	return nil, ErrLogsUnsupported
}

func envFileArgs(project Project) []string {
	if _, err := os.Stat(filepath.Join(project.Dir, ".env")); err == nil {
		return []string{"--env-file", ".env"}
	}
	return nil
}
