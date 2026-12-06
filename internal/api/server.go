package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/itecho23/1nas-tools/internal/auth"
	"github.com/itecho23/1nas-tools/internal/catalog"
	"github.com/itecho23/1nas-tools/internal/catalog/signing"
	"github.com/itecho23/1nas-tools/internal/compose"
	"github.com/itecho23/1nas-tools/internal/config"
	"github.com/itecho23/1nas-tools/internal/datalayout"
	"github.com/itecho23/1nas-tools/internal/discovery"
	"github.com/itecho23/1nas-tools/internal/doctor"
	"github.com/itecho23/1nas-tools/internal/files"
	"github.com/itecho23/1nas-tools/internal/host"
	"github.com/itecho23/1nas-tools/internal/installmode"
	"github.com/itecho23/1nas-tools/internal/instances"
	"github.com/itecho23/1nas-tools/internal/logging"
	"github.com/itecho23/1nas-tools/internal/mirror"
	"github.com/itecho23/1nas-tools/internal/model"
	"github.com/itecho23/1nas-tools/internal/ports"
	"github.com/itecho23/1nas-tools/internal/selfupdate"
	"github.com/itecho23/1nas-tools/internal/settings"
	"github.com/itecho23/1nas-tools/internal/store"
	"github.com/itecho23/1nas-tools/internal/tasks"
	"github.com/itecho23/1nas-tools/internal/updates"
)

const sessionCookieName = "panel_session"

// Options configures the API server.
type Options struct {
	Config  *config.Config
	Store   *store.Store
	Auth    *auth.Service
	Logger  *slog.Logger
	Version string
	Catalog *catalog.Catalog
	Now     func() time.Time

	// Optional collaborators. When nil the server builds the production
	// implementations from Store and Config; tests inject fakes here.
	Tasks     *tasks.Service
	Instances *instances.Service
	Compose   compose.Executor
	SecretKey []byte
	Settings  *settings.Service
	Files     *files.Service
	Discovery *discovery.Service

	// UpdateRepo is the "owner/repo" GitHub repository the panel was built
	// from. It derives the default update sources (GitHub Pages + jsDelivr);
	// empty means only user mirrors are used.
	UpdateRepo string
	// TrustedKeys overrides the catalog/release public keys compiled into
	// the panel (tests).
	TrustedKeys signing.Keyring
	// UpdateFetcher overrides the HTTP fetcher used for update checks.
	UpdateFetcher *updates.Fetcher
	// WebFS is the frontend filesystem: a built web/dist (os.DirFS), the
	// embedded build. Nil (API-only build) disables static
	// serving so every non-API path returns 404 (tests).
	WebFS fs.FS

	// InstallMode is the detected deployment mode reported by
	// GET /api/v1/host and used for host path translation.
	InstallMode installmode.Detection
	// Mirrors probes Docker Hub mirrors; nil builds the default prober when
	// Compose is nil (tests that inject Compose get no mirror fallback).
	Mirrors *mirror.Prober
	// PortControl lets the setup assistant change the listen port. Nil disables it.
	PortControl *PortControl
	// DockerAPI overrides the Docker client used to inspect the panel
	// container (tests). Nil builds one from Config.DockerHost.
	DockerAPI installmode.DockerAPI
	// ProcFS is the filesystem root used to read /proc (tests). Nil means
	// os.DirFS("/").
	ProcFS fs.FS

	// SelfUpdateStore overrides the <Data_Dir>/updates state store (tests).
	// Nil builds one under DataDir with the server clock.
	SelfUpdateStore *selfupdate.Store
	// LaunchNative and StartDocker start the Update_Helper for each
	// Install_Mode. Nil uses selfupdate.LaunchNative and
	// selfupdate.StartDockerUpdate; tests inject blocking fakes.
	LaunchNative func(ctx context.Context, opts selfupdate.NativeLaunchOptions) error
	StartDocker  func(ctx context.Context, opts selfupdate.DockerStartOptions) (selfupdate.DockerStartResult, error)
	// SystemdRun and InvocationID override the native update probes (tests).
	// Nil uses systemd-run on PATH and the INVOCATION_ID environment variable.
	SystemdRun   func() bool
	InvocationID func() string
	// DisableBackupScheduler skips the scheduled-backup goroutine (tests
	// drive checkBackupSchedule directly).
	DisableBackupScheduler bool
	// HostRootReadOnly forces HostFS to treat HostRoot as a read-only mirror
	// in Docker mode (used by tests on platforms without Linux mountinfo).
	HostRootReadOnly bool
}

// Server is the HTTP API server.
type Server struct {
	cfg         *config.Config
	store       *store.Store
	auth        *auth.Service
	logger      *slog.Logger
	version     string
	initialized atomic.Bool
	portControl *PortControl
	setupMu     sync.Mutex // serializes POST /setup so only one admin is ever created
	now         func() time.Time
	catalogs    *catalog.Holder
	webFS       fs.FS
	catalogUpd  *updates.CatalogUpdater
	panelUpd    *updates.PanelChecker
	trustedKeys signing.Keyring
	stopUpdates context.CancelFunc
	stopBackups context.CancelFunc
	hostOpts    host.Options
	doctorOpts  doctor.Options
	handler     http.Handler

	tasks       *tasks.Service
	instances   *instances.Service
	compose     compose.Executor
	mirrors     *mirror.Prober
	settingsSvc *settings.Service
	filesSvc    *files.Service
	discovery   *discovery.Service

	pendingMu      sync.Mutex
	instanceMu     sync.Mutex
	externalPrefMu sync.Mutex
	pendingPorts   map[string][]ports.Binding

	installDetection installmode.Detection
	dockerAPI        installmode.DockerAPI
	procFS           fs.FS
	hostRootReadOnly bool
	selfMu           sync.Mutex
	self             installmode.SelfInspect
	selfAt           time.Time
	selfCached       bool

	modeChangeMu sync.Mutex
	modeChange   *modeChangeInfo

	selfStore    *selfupdate.Store
	launchNative func(ctx context.Context, opts selfupdate.NativeLaunchOptions) error
	startDocker  func(ctx context.Context, opts selfupdate.DockerStartOptions) (selfupdate.DockerStartResult, error)
	systemdRun   func() bool
	invocationID func() string
	// applyMu serialises "立即更新" inside this process; the flock in Store
	// covers other processes (Requirement 12.11).
	applyMu sync.Mutex
	// reconcileMu serialises archiving a terminal current.json into history so
	// each record is audited once.
	reconcileMu sync.Mutex
}

// New builds the API server and its routes.
func New(opts Options) (*Server, error) {
	if opts.Config == nil || opts.Store == nil || opts.Auth == nil {
		return nil, errors.New("api: config, store and auth are required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = logging.Discard()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	version := opts.Version
	if version == "" {
		version = "0.1.0-dev"
	}
	catalogService := opts.Catalog
	if catalogService == nil {
		catalogService = catalog.Empty()
	}
	instanceService := opts.Instances
	if instanceService == nil {
		created, err := instances.New(opts.Store.DB(), instances.Options{SecretKey: opts.SecretKey})
		if err != nil {
			return nil, fmt.Errorf("api: 初始化实例仓库失败: %w", err)
		}
		instanceService = created
	}
	taskService := opts.Tasks
	if taskService == nil {
		created, err := tasks.New(tasks.Options{
			DB:     opts.Store.DB(),
			LogDir: datalayout.TasksDir(opts.Config.DataDir),
			Logger: logger,
		})
		if err != nil {
			return nil, fmt.Errorf("api: 初始化任务引擎失败: %w", err)
		}
		taskService = created
	}
	mirrors := opts.Mirrors
	executor := opts.Compose
	if executor == nil {
		var extraEnv map[string]string
		if dockerHost := strings.TrimSpace(opts.Config.DockerHost); dockerHost != "" {
			extraEnv = map[string]string{"DOCKER_HOST": dockerHost}
		}
		created, err := compose.NewShellExecutor(compose.ShellOptions{
			Logger:   logger,
			ExtraEnv: extraEnv,
		})
		if err != nil {
			return nil, fmt.Errorf("api: 初始化 Compose 执行器失败: %w", err)
		}
		if mirrors == nil {
			mirrors = mirror.NewProber(mirror.Options{Hosts: mirror.HostsFromEnv()})
			go func() {
				snap := mirrors.Probe(context.Background())
				available := 0
				for _, r := range snap.Mirrors {
					if r.Available {
						available++
					}
				}
				logger.Info("registry mirrors probed", "docker_hub", snap.Direct.Available, "available", available, "total", len(snap.Mirrors))
			}()
		}
		executor = compose.WithMirrorFallback(created, created, mirrors)
	}
	settingsService := opts.Settings
	if settingsService == nil {
		created, err := settings.New(opts.Store, settings.Options{Config: opts.Config, Version: version, DefaultUpdateSources: settings.DefaultSourcesForRepo(opts.UpdateRepo)})
		if err != nil {
			return nil, fmt.Errorf("api: 初始化设置服务失败: %w", err)
		}
		settingsService = created
	}
	filesService := opts.Files
	if filesService == nil {
		created, err := files.New(files.Options{
			Roots:           settingsService.FileRoots,
			MaxUploadBytes:  files.MaxUploadBytesFromEnv(),
			MaxEditBytes:    files.MaxEditBytesFromEnv(),
			MaxArchiveBytes: files.MaxArchiveBytesFromEnv(),
		})
		if err != nil {
			return nil, fmt.Errorf("api: 初始化文件服务失败: %w", err)
		}
		filesService = created
	}
	discoveryService := opts.Discovery
	if discoveryService == nil {
		discoveryService = discovery.New(discovery.Options{
			DockerHost: opts.Config.DockerHost,
			Now:        now,
		})
	}
	server := &Server{
		cfg:      opts.Config,
		store:    opts.Store,
		auth:     opts.Auth,
		logger:   logger,
		version:  version,
		now:      now,
		catalogs: catalog.NewHolder(catalogService),
		webFS:    opts.WebFS,
		hostOpts: host.Options{
			HostRoot:      opts.Config.HostRoot,
			DockerHost:    opts.Config.DockerHost,
			DataDir:       opts.Config.DataDir,
			MinFreeBytes:  opts.Config.Doctor.MinFreeBytes,
			WarnFreeBytes: opts.Config.Doctor.WarnFreeBytes,
		},
		doctorOpts: doctor.Options{
			HostRoot:      opts.Config.HostRoot,
			DataDir:       opts.Config.DataDir,
			DockerHost:    opts.Config.DockerHost,
			MinFreeBytes:  opts.Config.Doctor.MinFreeBytes,
			WarnFreeBytes: opts.Config.Doctor.WarnFreeBytes,
		},
		tasks:            taskService,
		instances:        instanceService,
		compose:          executor,
		mirrors:          mirrors,
		settingsSvc:      settingsService,
		filesSvc:         filesService,
		discovery:        discoveryService,
		pendingPorts:     map[string][]ports.Binding{},
		hostRootReadOnly: opts.HostRootReadOnly,
	}
	server.selfStore = opts.SelfUpdateStore
	if server.selfStore == nil {
		server.selfStore = selfupdate.New(opts.Config.DataDir, selfupdate.WithClock(now))
	}
	server.launchNative = opts.LaunchNative
	if server.launchNative == nil {
		server.launchNative = selfupdate.LaunchNative
	}
	server.startDocker = opts.StartDocker
	if server.startDocker == nil {
		server.startDocker = selfupdate.StartDockerUpdate
	}
	server.systemdRun = opts.SystemdRun
	if server.systemdRun == nil {
		server.systemdRun = systemdRunProbe
	}
	server.invocationID = opts.InvocationID
	if server.invocationID == nil {
		server.invocationID = invocationIDProbe
	}
	server.initInstall(opts)
	// A finished current.json left by the Update_Helper is moved to history and
	// audited before the scheduler starts reading it (Requirement 12.7, 12.12).
	server.reconcileUpdates(context.Background())
	if err := settingsService.EnsureDefaultRoots(context.Background()); err != nil {
		logger.Warn("ensure default file roots failed", "error", err)
	}
	value, ok, err := opts.Store.GetSetting(context.Background(), "setup_completed")
	if err != nil {
		return nil, fmt.Errorf("api: read setup state: %w", err)
	}
	server.initialized.Store(ok && value == "true")
	server.tasks.Register(model.TaskTypeDeploy, server.runDeploymentTask)
	server.tasks.Register(model.TaskTypeInstanceAction, server.runInstanceActionTask)
	server.tasks.Register(model.TaskTypeInstanceConfigUpdate, server.runInstanceConfigTask)
	server.tasks.Register(model.TaskTypeInstanceUpdate, server.runInstanceUpdateTask)
	server.tasks.Register(model.TaskTypeInstanceBackup, server.runBackupTask)
	server.tasks.Register(model.TaskTypeInstanceRestore, server.runRestoreTask)
	// An update may only be cancelled before it changes anything.
	server.tasks.RestrictCancel(model.TaskTypeInstanceUpdate, stepValidate, stepBackup, stepPull)
	server.tasks.RestrictCancel(model.TaskTypeInstanceConfigUpdate, stepValidate, stepBackup)
	// A restore may be cancelled until it starts replacing data.
	server.tasks.RestrictCancel(model.TaskTypeInstanceRestore, stepValidate)
	server.tasks.RestrictCancel(model.TaskTypeInstanceBackup, stepValidate)
	if err := server.tasks.Start(context.Background()); err != nil {
		return nil, fmt.Errorf("api: 启动任务引擎失败: %w", err)
	}
	if err := server.startUpdates(opts, catalogService); err != nil {
		return nil, err
	}
	backupCtx, stopBackups := context.WithCancel(context.Background())
	server.stopBackups = stopBackups
	if !opts.DisableBackupScheduler {
		go server.runBackupScheduler(backupCtx)
	}
	server.handler = server.routes()
	return server, nil
}

// Handler returns the composed HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// Tasks exposes the task engine (tests and wiring use it).
func (s *Server) Tasks() *tasks.Service { return s.tasks }

// Instances exposes the instance repository.
func (s *Server) Instances() *instances.Service { return s.instances }

// Catalogs exposes the active catalog holder (remote refresh swaps it).
func (s *Server) Catalogs() *catalog.Holder { return s.catalogs }

// catalog returns a snapshot of the active catalog. Take it once per request
// or task so a concurrent refresh never mixes two catalog versions.
func (s *Server) catalog() *catalog.Catalog { return s.catalogs.Current() }

// Close stops the task engine and waits for the running task to exit.
func (s *Server) Close() {
	if s.stopUpdates != nil {
		s.stopUpdates()
	}
	if s.stopBackups != nil {
		s.stopBackups()
	}
	if s.tasks != nil {
		s.tasks.Close()
	}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatus)
	mux.HandleFunc("GET /api/v1/setup/environment", s.handleSetupEnvironment)
	mux.HandleFunc("GET /api/v1/setup/browse", s.handleSetupBrowse)
	mux.HandleFunc("GET /api/v1/setup/port-check", s.handleSetupPortCheck)
	mux.HandleFunc("POST /api/v1/setup", s.handleSetup)
	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.Handle("POST /api/v1/auth/logout", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleLogout))))
	mux.Handle("GET /api/v1/auth/me", s.requireAuth(http.HandlerFunc(s.handleMe)))
	mux.Handle("GET /api/v1/host", s.requireAuth(http.HandlerFunc(s.handleHost)))
	mux.Handle("GET /api/v1/doctor/checks", s.requireAuth(http.HandlerFunc(s.handleDoctorChecks)))
	mux.Handle("GET /api/v1/doctor", s.requireAuth(http.HandlerFunc(s.handleDoctorChecks)))
	mux.Handle("GET /api/v1/catalog/apps", s.requireAuth(http.HandlerFunc(s.handleCatalogApps)))
	mux.Handle("GET /api/v1/catalog/apps/{id}", s.requireAuth(http.HandlerFunc(s.handleCatalogApp)))
	mux.Handle("GET /api/v1/catalog/apps/{id}/icon", s.requireAuth(http.HandlerFunc(s.handleCatalogIcon)))
	mux.Handle("HEAD /api/v1/catalog/apps/{id}/icon", s.requireAuth(http.HandlerFunc(s.handleCatalogIcon)))
	mux.Handle("GET /api/v1/catalog/categories", s.requireAuth(http.HandlerFunc(s.handleCatalogCategories)))
	mux.Handle("GET /api/v1/catalog/source", s.requireAuth(http.HandlerFunc(s.handleCatalogSource)))
	mux.Handle("POST /api/v1/catalog/refresh", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleCatalogRefresh))))
	mux.Handle("GET /api/v1/system/update", s.requireAuth(http.HandlerFunc(s.handleSystemUpdate)))
	mux.Handle("POST /api/v1/system/update/check", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleSystemUpdateCheck))))
	mux.Handle("POST /api/v1/system/update/apply", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleSystemUpdateApply))))
	mux.Handle("POST /api/v1/system/update/upload", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleSystemUpdateUpload))))
	mux.Handle("GET /api/v1/system/update/history", s.requireAuth(http.HandlerFunc(s.handleSystemUpdateHistory)))
	mux.Handle("POST /api/v1/system/update/history/seen", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleSystemUpdateHistorySeen))))
	mux.Handle("GET /api/v1/host/browse", s.requireAuth(http.HandlerFunc(s.handleHostBrowse)))
	mux.Handle("GET /api/v1/system/registry-mirrors", s.requireAuth(http.HandlerFunc(s.handleRegistryMirrors)))
	mux.Handle("POST /api/v1/system/registry-mirrors/probe", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleRegistryMirrorsProbe))))
	mux.Handle("POST /api/v1/system/install/ack-mode-change", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleAckModeChange))))
	mux.Handle("POST /api/v1/deployments", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleDeployments))))
	mux.Handle("POST /api/v1/deployments/custom", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleCustomDeployment))))
	mux.Handle("GET /api/v1/tasks", s.requireAuth(http.HandlerFunc(s.handleTasks)))
	mux.Handle("GET /api/v1/tasks/{id}", s.requireAuth(http.HandlerFunc(s.handleTask)))
	mux.Handle("GET /api/v1/tasks/{id}/events", s.requireAuth(http.HandlerFunc(s.handleTaskEvents)))
	mux.Handle("POST /api/v1/tasks/{id}/retry", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleTaskRetry))))
	mux.Handle("POST /api/v1/tasks/{id}/cancel", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleTaskCancel))))
	mux.Handle("GET /api/v1/instances", s.requireAuth(http.HandlerFunc(s.handleInstances)))
	mux.Handle("GET /api/v1/instances/updates", s.requireAuth(http.HandlerFunc(s.handleInstanceUpdates)))
	mux.Handle("GET /api/v1/instances/{id}", s.requireAuth(http.HandlerFunc(s.handleInstance)))
	mux.Handle("GET /api/v1/instances/{id}/update/preview", s.requireAuth(http.HandlerFunc(s.handleInstanceUpdatePreview)))
	mux.Handle("POST /api/v1/instances/{id}/update", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleInstanceUpdate))))
	mux.Handle("GET /api/v1/backups", s.requireAuth(http.HandlerFunc(s.handleBackupsOverview)))
	mux.Handle("GET /api/v1/instances/{id}/backups", s.requireAuth(http.HandlerFunc(s.handleInstanceBackups)))
	mux.Handle("POST /api/v1/instances/{id}/backups", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleBackupCreate))))
	mux.Handle("POST /api/v1/instances/{id}/backups/{backupId}/restore", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleBackupRestore))))
	mux.Handle("DELETE /api/v1/instances/{id}/backups/{backupId}", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleBackupDelete))))
	mux.Handle("GET /api/v1/instances/{id}/backups/{backupId}/download", s.requireAuth(http.HandlerFunc(s.handleBackupDownload)))
	mux.Handle("POST /api/v1/instances/{id}/actions", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleInstanceActions))))
	mux.Handle("DELETE /api/v1/instances/{id}", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleInstanceUninstall))))
	mux.Handle("GET /api/v1/instances/{id}/logs", s.requireAuth(http.HandlerFunc(s.handleInstanceLogs)))
	mux.Handle("GET /api/v1/instances/{id}/icon", s.requireAuth(http.HandlerFunc(s.handleInstanceIcon)))
	mux.Handle("GET /api/v1/instances/{id}/config", s.requireAuth(http.HandlerFunc(s.handleInstanceConfig)))
	mux.Handle("PUT /api/v1/instances/{id}/config", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleInstanceConfigUpdate))))
	mux.Handle("POST /api/v1/instances/{id}/secrets/reveal", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleInstanceSecretsReveal))))
	mux.Handle("PATCH /api/v1/instances/{id}/external", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleExternalInstancePatch))))
	mux.Handle("GET /api/v1/settings", s.requireAuth(http.HandlerFunc(s.handleSettingsGet)))
	mux.Handle("PATCH /api/v1/settings", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleSettingsPatch))))
	mux.Handle("GET /api/v1/files", s.requireAuth(http.HandlerFunc(s.handleFilesList)))
	mux.Handle("GET /api/v1/files/roots", s.requireAuth(http.HandlerFunc(s.handleFilesRoots)))
	mux.Handle("GET /api/v1/files/stat", s.requireAuth(http.HandlerFunc(s.handleFilesStat)))
	mux.Handle("GET /api/v1/files/download", s.requireAuth(http.HandlerFunc(s.handleFilesDownload)))
	mux.Handle("GET /api/v1/files/download-zip", s.requireAuth(http.HandlerFunc(s.handleFilesDownloadZip)))
	mux.Handle("GET /api/v1/files/content", s.requireAuth(http.HandlerFunc(s.handleFilesContentGet)))
	mux.Handle("PUT /api/v1/files/content", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesContentPut))))
	mux.Handle("GET /api/v1/files/trash", s.requireAuth(http.HandlerFunc(s.handleFilesTrashList)))
	mux.Handle("POST /api/v1/files/upload", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesUpload))))
	mux.Handle("POST /api/v1/files/mkdir", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesMkdir))))
	mux.Handle("POST /api/v1/files/create", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesCreate))))
	mux.Handle("POST /api/v1/files/compress", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesCompress))))
	mux.Handle("POST /api/v1/files/extract", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesExtract))))
	mux.Handle("PATCH /api/v1/files/rename", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesRename))))
	mux.Handle("POST /api/v1/files/move", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesMove))))
	mux.Handle("POST /api/v1/files/copy", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesCopy))))
	mux.Handle("DELETE /api/v1/files", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesTrash))))
	mux.Handle("POST /api/v1/files/trash/restore", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesTrashRestore))))
	mux.Handle("POST /api/v1/files/trash/empty", s.requireAuth(s.requireCSRF(http.HandlerFunc(s.handleFilesTrashEmpty))))
	mux.HandleFunc("/", s.handleFallback)
	return s.recoverer(s.requestID(s.securityHeaders(s.accessLog(mux))))
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "未登录或会话已过期", nil)
			return
		}
		user, session, err := s.auth.Authenticate(r.Context(), cookie.Value)
		if err != nil {
			s.clearSessionCookie(w)
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "未登录或会话已过期", nil)
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyUser, user)
		ctx = context.WithValue(ctx, ctxKeySession, session)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		session, ok := sessionFromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, CodeUnauthorized, "未登录或会话已过期", nil)
			return
		}
		token := r.Header.Get("X-CSRF-Token")
		if token == "" {
			writeError(w, http.StatusForbidden, CodeCSRFRequired, "缺少 X-CSRF-Token 请求头", nil)
			return
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(session.CSRF)) != 1 {
			writeError(w, http.StatusForbidden, CodeCSRFInvalid, "CSRF token 不匹配", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sessionFromContext(ctx context.Context) (*model.Session, bool) {
	session, ok := ctx.Value(ctxKeySession).(*model.Session)
	return session, ok
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.Server.SecureCookies || r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   maxAge,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) recordAudit(ctx context.Context, event model.AuditEvent) {
	if event.TS.IsZero() {
		event.TS = s.now().UTC()
	}
	if err := s.store.InsertAudit(ctx, &event); err != nil {
		s.logger.Warn("audit write failed", "error", err, "action", event.Action)
	}
}
