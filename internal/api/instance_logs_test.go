package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/itecho23/1nas-tools/internal/compose"
)

type logsExecutor struct {
	*fakeExecutor
	last compose.LogOptions
}

func (e *logsExecutor) Services(context.Context, compose.Project) ([]string, error) {
	return []string{"web", "db"}, nil
}

func (e *logsExecutor) Logs(_ context.Context, _ compose.Project, opts compose.LogOptions) ([]compose.LogLine, error) {
	e.last = opts
	return compose.ParseLogs("x-web-1  | 2026-12-03T00:47:01Z started\n"), nil
}

func TestInstanceLogs(t *testing.T) {
	exec := &logsExecutor{fakeExecutor: &fakeExecutor{}}
	env := newDeployEnvWith(t, exec)
	cookie, csrf := env.login(t)
	instance := deployAndWait(t, env, cookie, csrf, deploymentBody("qb-logs"))
	base := "/api/v1/instances/" + instance.ID + "/logs"

	if anon := env.request(t, http.MethodGet, base, nil, nil, ""); anon.status != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d", anon.status)
	}
	ok := env.request(t, http.MethodGet, base+"?service=web&tail=50&since=10m", nil, cookie, "")
	if ok.status != http.StatusOK {
		t.Fatalf("logs = %d %s", ok.status, ok.body)
	}
	payload := decode[instanceLogsResponse](t, ok)
	if len(payload.Services) != 2 || len(payload.Lines) != 1 || payload.Lines[0].Text != "started" {
		t.Fatalf("payload = %+v", payload)
	}
	if exec.last.Service != "web" || exec.last.Tail != 50 || exec.last.Since != "10m" {
		t.Fatalf("options = %+v", exec.last)
	}
	for _, bad := range []string{"?tail=0", "?tail=99999", "?service=nope", "?service=a%3Brm", "?since=yesterday"} {
		if res := env.request(t, http.MethodGet, base+bad, nil, cookie, ""); res.status != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, res.status)
		}
	}
}
