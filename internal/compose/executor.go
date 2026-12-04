// Package compose runs Docker Compose projects for the panel. The Executor
// interface is the seam used by the task engine: production uses ShellExecutor
// (os/exec, PANEL_COMPOSE_BIN) while tests inject a fake and never touch the
// host Docker daemon.
package compose

import (
	"context"
	"fmt"
)

// Project identifies one compose project on disk. Dir must contain a
// compose.yaml and an optional .env file.
type Project struct {
	Name string
	Dir  string
}

// ServiceStatus is the subset of `docker compose ps` used by health checks.
type ServiceStatus struct {
	Service  string `json:"Service"`
	Name     string `json:"Name"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
}

// Executor abstracts the compose binary. Implementations must be safe for
// concurrent use.
type Executor interface {
	// Config validates the rendered project and returns the resolved config.
	Config(ctx context.Context, project Project) (string, error)
	// Pull pulls every image referenced by the project.
	Pull(ctx context.Context, project Project) error
	// Up creates and starts the project, waiting for containers to converge.
	Up(ctx context.Context, project Project) error
	// Down stops and removes the containers and networks of the project while
	// keeping named volumes and bind mount data.
	Down(ctx context.Context, project Project) error
	// PS returns the current container states of the project.
	PS(ctx context.Context, project Project) ([]ServiceStatus, error)
	// Health waits until every service is running and healthy.
	Health(ctx context.Context, project Project) error
}

// Error is a structured compose failure.
type Error struct {
	Op      string
	Message string
	Output  string
}

func (e *Error) Error() string {
	if e.Output != "" {
		return fmt.Sprintf("compose %s 失败: %s（输出：%s）", e.Op, e.Message, e.Output)
	}
	return fmt.Sprintf("compose %s 失败: %s", e.Op, e.Message)
}

// IsTerminalState reports whether a compose service state means the container
// failed and can never become healthy again.
func IsTerminalState(state string) bool {
	switch state {
	case "exited", "dead", "removing":
		return true
	default:
		return false
	}
}
