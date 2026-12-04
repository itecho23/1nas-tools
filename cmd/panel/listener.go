package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/itecho23/1nas-tools/internal/api"
	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/store"
)

// defaultPanelEnvFile is the systemd EnvironmentFile written by install.sh.
const defaultPanelEnvFile = "/etc/1nas-tools/panel.env"

// oldListenerGrace keeps the previous port serving after a port change so the
// setup assistant can finish logging in before it moves to the new address.
const oldListenerGrace = 30 * time.Second

// listeners owns the panel's HTTP servers. Normally there is one; right after
// a port change the old one keeps serving for oldListenerGrace.
type listeners struct {
	mu      sync.Mutex
	handler http.Handler
	host    string
	servers []*http.Server
	errCh   chan error
	logger  *slog.Logger
}

func newListeners(host string, logger *slog.Logger) *listeners {
	return &listeners{host: host, errCh: make(chan error, 2), logger: logger}
}

func (l *listeners) newServer() *http.Server {
	return &http.Server{
		Handler:           l.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func (l *listeners) serve(srv *http.Server, ln net.Listener) {
	l.mu.Lock()
	l.servers = append(l.servers, srv)
	l.mu.Unlock()
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			l.errCh <- err
		}
	}()
}

func (l *listeners) listen(port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort(l.host, strconv.Itoa(port)))
}

// start serves on the configured port.
func (l *listeners) start(port int) error {
	ln, err := l.listen(port)
	if err != nil {
		return err
	}
	l.serve(l.newServer(), ln)
	return nil
}

// switchTo starts serving on ln and retires the current servers after the
// grace period.
func (l *listeners) switchTo(ln net.Listener) {
	l.mu.Lock()
	old := append([]*http.Server(nil), l.servers...)
	l.mu.Unlock()
	l.serve(l.newServer(), ln)
	go func() {
		time.Sleep(oldListenerGrace)
		for _, srv := range old {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = srv.Shutdown(ctx)
			cancel()
			l.mu.Lock()
			for i, s := range l.servers {
				if s == srv {
					l.servers = append(l.servers[:i], l.servers[i+1:]...)
					break
				}
			}
			l.mu.Unlock()
		}
		l.logger.Info("previous listener closed after port change")
	}()
}

func (l *listeners) shutdown(ctx context.Context) error {
	l.mu.Lock()
	servers := append([]*http.Server(nil), l.servers...)
	l.mu.Unlock()
	var firstErr error
	for _, srv := range servers {
		if err := srv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// portControl lets the setup assistant move the listener. Docker deployments
// publish a fixed container port through Compose, so it is read-only there.
func (l *listeners) portControl(mode installmode.Mode, cfg *config.Config) *api.PortControl {
	if mode == installmode.ModeDocker {
		return &api.PortControl{
			Editable: false,
			Reason:   "Docker 部署的端口由 docker-compose 的 PANEL_PORT 决定，修改 .env 后重建容器",
		}
	}
	return &api.PortControl{
		Editable: true,
		Reserve: func(port int) (func(), func(), error) {
			ln, err := l.listen(port)
			if err != nil {
				return nil, nil, err
			}
			commit := func() {
				l.switchTo(ln)
				l.logger.Info("listen port changed", "port", port)
				if err := persistPortEnv(port); err != nil {
					l.logger.Warn("update panel.env port failed; the port is kept in panel.db", "error", err)
				}
			}
			release := func() { _ = ln.Close() }
			return commit, release, nil
		},
	}
}

// persistPortEnv rewrites PANEL_PORT in the systemd environment file so the
// service, the installer and its health checks agree on the new port. A
// missing file (direct run) is not an error: panel.db keeps the port.
func persistPortEnv(port int) error {
	path := firstNonEmpty(os.Getenv("PANEL_ENV_FILE"), defaultPanelEnvFile)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	line := "PANEL_PORT=" + strconv.Itoa(port)
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	found := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "PANEL_PORT=") {
			lines[i] = line
			found = true
		}
	}
	if !found {
		lines = append(lines, line)
	}
	tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".panel.env.%d", os.Getpid()))
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// applyStoredPort uses the port chosen in the setup assistant when neither the
// environment nor the config file set one explicitly.
func applyStoredPort(ctx context.Context, st *store.Store, cfg *config.Config, logger *slog.Logger) {
	if os.Getenv("PANEL_PORT") != "" || cfg.Server.Port != config.DefaultPort {
		return
	}
	value, ok, err := st.GetSetting(ctx, "server_port")
	if err != nil || !ok {
		return
	}
	port, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || port < 1 || port > 65535 {
		logger.Warn("ignoring invalid stored server_port", "value", value)
		return
	}
	cfg.SetListenPort(port)
}
