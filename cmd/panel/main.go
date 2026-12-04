// Command panel is the app panel manager: a Go single binary that serves the
// HTTP API and stores state in SQLite.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	catalogfs "github.com/itecho23/1nas-tools/catalog"
	"github.com/itecho23/1nas-tools/internal/api"
	"github.com/itecho23/1nas-tools/internal/auth"
	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/logging"
	"github.com/itecho23/1nas-tools/internal/store"
	"github.com/itecho23/1nas-tools/internal/webassets"
)

// version is overridden with -ldflags "-X main.version=...".
var version = "0.1.0-dev"

// updateRepo is the "owner/repo" GitHub repository of official builds, set by
// the release workflow with -ldflags "-X main.updateRepo=...". It derives the
// default update sources; PANEL_UPDATE_REPO overrides it.
var updateRepo = "itecho23/1nas-tools"

func run() error {
	// Install_Mode decides the baseline HostRoot and DataDir, so it must be
	// known before the configuration is loaded.
	detection, err := installmode.DetectSystem()
	if err != nil {
		return err
	}
	cfg, err := config.Load("", config.LoadOptions{Mode: detection.Mode})
	if err != nil {
		return err
	}
	logger, err := logging.New(cfg.Log.Level, cfg.Log.Format)
	if err != nil {
		return err
	}
	slog.SetDefault(logger)
	if os.Geteuid() != 0 {
		logger.Warn("面板未以 root 运行，可能无法访问 Docker socket 与应用目录")
	}
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return fmt.Errorf("create data dir %s: %w", cfg.DataDir, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(datalayout.DBPath(cfg.DataDir))
	if err != nil {
		var tooNew *store.SchemaTooNewError
		if errors.As(err, &tooNew) {
			return &userFacingError{message: fmt.Sprintf(
				"panel.db 的数据版本 %s 高于当前面板支持的 %s（面板版本 %s），请使用更高版本的面板",
				tooNew.Applied, tooNew.Supported, version)}
		}
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Warn("close store failed", "error", err)
		}
	}()

	applyStoredPort(ctx, st, cfg, logger)
	lns := newListeners(cfg.Server.Host, logger)

	catalogStore, tried, err := loadCatalog(logger, cfg.DataDir)
	if err != nil {
		// Never start silently with an empty store: the error is logged with
		// every probed path and surfaced by GET /api/v1/catalog/apps so the
		// store UI can explain what is missing instead of showing nothing.
		logger.Error("catalog unavailable, starting with an empty catalog",
			"error", err,
			"tried", tried,
			"hint", "设置 PANEL_CATALOG_DIR 指向随镜像发布的 catalog 目录（需包含 apps/<id>/app.yaml）",
		)
		catalogStore = catalog.Empty().WithDiagnostics(tried, err.Error())
	}
	if catalogStore.Count() == 0 && catalogStore.LoadError == "" {
		logger.Warn("catalog contains no applications", "dir", catalogStore.Dir)
	}
	logger.Info("catalog ready",
		"version", catalogStore.Version,
		"apps", catalogStore.Count(),
		"dir", catalogStore.Dir,
	)

	authService := auth.New(st, auth.Options{
		SessionTTL:       cfg.Auth.SessionTTL.Value(),
		LoginMaxAttempts: cfg.Auth.LoginMaxAttempts,
		LoginWindow:      cfg.Auth.LoginWindow.Value(),
	})
	secretKey, err := loadSecretKey(cfg.DataDir)
	if err != nil {
		return err
	}
	webFS := resolveWebFS(os.Getenv, logger)
	apiServer, err := api.New(api.Options{
		Config:      cfg,
		Store:       st,
		Auth:        authService,
		Logger:      logger,
		Version:     version,
		Catalog:     catalogStore,
		SecretKey:   secretKey,
		UpdateRepo:  firstNonEmpty(os.Getenv("PANEL_UPDATE_REPO"), updateRepo),
		WebFS:       webFS,
		InstallMode: detection,
		PortControl: lns.portControl(detection.Mode, cfg),
	})
	if err != nil {
		return err
	}
	defer apiServer.Close()

	lns.handler = apiServer.Handler()
	logger.Info("1NAS-TOOLS starting",
		"version", version,
		"address", cfg.Address(),
		"data_dir", cfg.DataDir,
		"host_root", cfg.HostRoot,
		"docker_host", cfg.DockerHost,
		"install_mode", string(detection.Mode),
		"install_mode_source", detection.Source,
	)

	if err := lns.start(cfg.Server.Port); err != nil {
		return fmt.Errorf("http server: %w", err)
	}

	select {
	case err := <-lns.errCh:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := lns.shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	logger.Info("1NAS-TOOLS stopped")
	return nil
}

// loadSecretKey returns the persistent AES key used for instance secrets,
// creating it with 0600 permissions on first start.
func loadSecretKey(dataDir string) ([]byte, error) {
	path := datalayout.SecretKeyPath(dataDir)
	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) < 16 {
			return nil, fmt.Errorf("secret key %s is too short", path)
		}
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read secret key %s: %w", path, err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		return nil, fmt.Errorf("write secret key %s: %w", path, err)
	}
	return buf, nil
}

// legacyCatalogDir is the catalog path baked into old Docker Compose files.
// The new image no longer ships it, so it falls back to the embedded catalog.
const legacyCatalogDir = "/app/catalog"

// catalogSource resolves the built-in application catalog from either an
// explicit PANEL_CATALOG_DIR or the catalog embedded in the binary. The
// embedded copy is extracted once into <Data_Dir>/catalog/builtin so the
// renderer and pinned templates can keep reading real files.
//
// Fields are injectable so the loader can be tested without touching the
// process environment or the embed.FS.
type catalogSource struct {
	getenv  func(string) string
	logger  *slog.Logger
	dataDir string
	builtin fs.FS
	extract func(fs.FS, string, ...*slog.Logger) (string, error)
}

func loadCatalog(logger *slog.Logger, dataDir string) (*catalog.Catalog, []string, error) {
	source := &catalogSource{
		getenv:  os.Getenv,
		logger:  logger,
		dataDir: dataDir,
		builtin: catalogfs.FS,
		extract: catalog.ExtractBuiltin,
	}
	return source.load()
}

// load applies the resolution rules:
//
//	PANEL_CATALOG_DIR set and usable   -> LoadDir that directory
//	PANEL_CATALOG_DIR=/app/catalog      -> embedded (Info; old Compose file)
//	PANEL_CATALOG_DIR invalid otherwise -> embedded (Warn + diagnostics)
//	unset                               -> extract embedded, then LoadDir
func (s *catalogSource) load() (*catalog.Catalog, []string, error) {
	configured := strings.TrimSpace(s.getenv("PANEL_CATALOG_DIR"))
	if configured == "" {
		return s.loadEmbedded(nil, "")
	}

	if err := catalogAppsProblem(configured); err == nil {
		loaded, err := catalog.LoadDir(configured)
		if err == nil {
			s.logger.Info("catalog loaded from PANEL_CATALOG_DIR",
				"dir", configured, "version", loaded.Version, "apps", loaded.Count())
			return loaded, []string{configured}, nil
		}
		return s.loadFallback(configured, err.Error())
	} else {
		return s.loadFallback(configured, err.Error())
	}
}

// loadFallback uses the embedded catalog after an unusable explicit directory.
func (s *catalogSource) loadFallback(configured, reason string) (*catalog.Catalog, []string, error) {
	if configured == legacyCatalogDir {
		// Requirement 4.9: an old Compose file still sets this path. It is
		// expected to be absent, so this is not an error.
		s.logger.Info("PANEL_CATALOG_DIR 指向旧镜像路径，改用内嵌应用目录", "dir", configured, "reason", reason)
		return s.loadEmbedded([]string{configured}, "")
	}
	s.logger.Warn("PANEL_CATALOG_DIR 不可用，改用内嵌应用目录", "dir", configured, "error", reason)
	return s.loadEmbedded([]string{configured}, reason)
}

// loadEmbedded extracts the embedded catalog and loads it. prefix is prepended
// to the diagnostic path list; diagnostic, when set, is attached to the loaded
// catalog so GET /api/v1/catalog/apps can explain the fallback even though the
// embedded catalog is usable.
func (s *catalogSource) loadEmbedded(prefix []string, diagnostic string) (*catalog.Catalog, []string, error) {
	root := datalayout.CatalogBuiltinDir(s.dataDir)
	tried := append(append([]string(nil), prefix...), root)
	dir, err := s.extract(s.builtin, root, s.logger)
	if err != nil {
		return nil, tried, fmt.Errorf("解压内嵌应用目录到 %s 失败: %w", root, err)
	}
	tried = append(tried, dir)
	loaded, err := catalog.LoadDir(dir)
	if err != nil {
		return nil, tried, fmt.Errorf("加载内嵌应用目录 %s 失败: %w", dir, err)
	}
	if diagnostic != "" {
		loaded.WithDiagnostics(tried, diagnostic)
	}
	s.logger.Info("catalog loaded from embedded assets",
		"dir", dir, "version", loaded.Version, "apps", loaded.Count())
	return loaded, tried, nil
}

// catalogAppsProblem reports why dir cannot be used as a catalog directory.
func catalogAppsProblem(dir string) error {
	info, err := os.Stat(filepath.Join(dir, "apps"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s 不存在或缺少 apps/", dir)
		}
		return fmt.Errorf("无法访问 %s: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录", filepath.Join(dir, "apps"))
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// resolveWebFS chooses the frontend source. With no PANEL_WEB_DIR the embedded
// frontend is used; without one the panel serves only the API. A set
// PANEL_WEB_DIR that contains index.html is served from disk via os.DirFS; the
// old image path /app/web falls back quietly, any other invalid value falls
// back with a warning. Executable-relative and working-directory web/dist are
// no longer probed: the build embeds them at compile time.
func resolveWebFS(getenv func(string) string, logger *slog.Logger) fs.FS {
	dir := strings.TrimSpace(getenv("PANEL_WEB_DIR"))
	if dir == "" {
		return embeddedWeb(logger)
	}
	if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !info.IsDir() {
		absolute, err := filepath.Abs(dir)
		if err != nil {
			absolute = dir
		}
		logger.Info("serving web frontend", "dir", absolute)
		return os.DirFS(absolute)
	}
	webFS := embeddedWeb(logger)
	if dir == "/app/web" {
		logger.Info("PANEL_WEB_DIR=/app/web 已不再需要，使用内嵌前端")
	} else {
		logger.Warn("PANEL_WEB_DIR 无效，回退到内嵌前端",
			"dir", dir,
			"hint", "目录需包含 index.html；开发时可设置 PANEL_WEB_DIR=web/dist")
	}
	return webFS
}

// embeddedWeb returns the built-in frontend, or nil for an API-only build.
func embeddedWeb(logger *slog.Logger) fs.FS {
	webFS, ok := webassets.FS()
	if !ok {
		logger.Warn("未内嵌前端，仅提供 API", "hint", "先运行 make web-build web-embed 或 build.sh")
		return nil
	}
	return webFS
}
