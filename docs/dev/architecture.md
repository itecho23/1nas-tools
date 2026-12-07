# 1NAS-TOOLS 架构说明

本文档描述当前 Go 管理器骨架的包职责、启动顺序、请求处理链、核心数据流与测试策略。产品范围见 `docs/product/v1-feature-plan.md`，HTTP 契约见 `docs/dev/api.md`。

## 1. 系统概览

1NAS-TOOLS 是一个单二进制、单进程的 NAS 应用管理器：

- HTTP API 与内嵌前端由同一个 Go 进程提供；未内嵌前端的构建只提供 API。
- 状态保存在 SQLite（纯 Go 驱动 `modernc.org/sqlite`，无 cgo）。
- 通过只读 `/host` 挂载探测宿主平台、磁盘、内存与端口。
- 通过 Docker API（`PANEL_DOCKER_HOST`）探测 Docker 状态。
- 通过 `docker compose`（`PANEL_COMPOSE_BIN`）执行应用部署与实例启停。
- 所有异步操作（部署、实例动作）都落库为任务，前端通过 SSE 观察进度。

```text
┌────────────┐   HTTP/JSON+SSE   ┌─────────────────────────────┐
│ 浏览器/前端 │ ────────────────▶ │ cmd/panel (net/http)        │
└────────────┘                   │  internal/api               │
                                 │   ├─ internal/auth          │
                                 │   ├─ internal/catalog       │
                                 │   ├─ internal/tasks         │
                                 │   ├─ internal/instances     │
                                 │   ├─ internal/host/doctor   │
                                 │   ├─ internal/hostfs/ports  │
                                 │   ├─ internal/renderer      │
                                 │   └─ internal/compose       │
                                 │  internal/store (SQLite)    │
                                 └───────┬──────────┬──────────┘
                                         │          │
                              /host (ro) │          │ Docker API / compose
                                         ▼          ▼
                                   宿主文件系统    Docker daemon
```

## 2. 代码结构

| 路径 | 职责 | 关键文件 |
| --- | --- | --- |
| `cmd/panel` | 进程入口：配置、日志、存储、目录、依赖装配、HTTP server、优雅退出与 `app` 无面板 CLI 子命令 | `main.go`、`app_cli.go` |
| `cmd/catalogctl` | 应用目录离线校验、版本递增检查、打包与 Ed25519 签名校验工具 | `main.go` |
| `internal/api` | 路由、中间件、认证/CSRF 接入、所有 handler、SSE、健康检查、错误 envelope | `server.go`、`middleware.go`、`errors.go`、`health.go`、各 `*_handlers.go` |
| `internal/auth` | Argon2id 密码哈希、会话、CSRF、登录内存限速 | `password.go`、`service.go`、`ratelimit.go` |
| `internal/config` | 默认值 + YAML + 环境变量覆盖 + 校验/归一化 | `config.go` |
| `internal/store` | SQLite 打开、WAL/pragma、嵌入式迁移、用户/会话/设置/审计/任务/实例仓储 | `store.go`、`migrations/*.sql` |
| `internal/model` | 跨包共享领域类型（User/Session/Task/Instance/审计等） | `model.go` |
| `internal/logging` | slog JSON/text logger 构造 | `logging.go` |
| `internal/host` | 宿主探测：平台、Docker、内存、挂载、磁盘、端口；失败降级为 warnings | `host.go`、`docker.go`、`procfs.go`、`disk.go` |
| `internal/doctor` | 4 类环境体检，输出证据与修复建议 | `doctor.go` |
| `internal/catalog` | `app.yaml` 解析/校验、目录版本与签名状态、兼容性引擎 | `loader.go`、`compat.go`、`types.go` |
| `internal/hostfs` | 宿主路径翻译（`/host` 前缀）、禁止系统目录、符号链接逃逸检查、可写/磁盘/硬链接检查 | `hostfs.go` |
| `internal/ports` | 汇总 Docker 已发布端口、`/host/proc` 监听端口、实例保留端口；冲突检测与自动分配 | `allocator.go`、`docker.go`、`procfs.go` |
| `internal/renderer` | 白名单变量渲染 compose 模板，输出 compose/env/端口/挂载/风险 | `renderer.go`、`compose.go` |
| `internal/compose` | Compose 执行器接口与 shell 实现（config/pull/up/down/ps/health），日志脱敏 | `executor.go`、`shell.go`、`redact.go` |
| `internal/tasks` | SQLite 任务队列、状态机、步骤、日志、SSE broker、重启恢复 | `tasks.go`、`broker.go` |
| `internal/instances` | 实例记录、端口/挂载/密钥名查询、AES-256-GCM 密钥存储、外部容器发现 | `instances.go`、`cipher.go` |
| `internal/files` | 授权根目录文件浏览、上传下载、在线文本编辑、重命名与废纸篓 | `files.go` |
| `internal/backup` | 应用配置与挂载目录打包备份、定时调度、保留轮转与一致性恢复 | `backup.go`、`archive.go` |
| `internal/updates`、`internal/selfupdate` | 远程签名版本检查、维护时段自动更新与健康检查失败自动回滚 | `panel.go`、`selfupdate.go` |
| `internal/mirror` | Docker 镜像仓库连通性与国内加速镜像自动探测 | `mirror.go` |
| `catalog/apps` | 内置应用定义（当前 198 个）与 Compose 模板、官方矢量图标 | `<app>/app.yaml`、`<app>/compose.yaml.tmpl`、`<app>/icon.svg` |
| `platforms` | NAS 平台元数据（Synology/FNOS/iStoreOS） | `*.yaml` |
| `deploy/test` | Docker 集成测试环境（panel-test + dind + test-runner） | `compose.yaml`、`README.md` |

依赖方向：`cmd/panel` → `internal/api` → 业务包；业务包不反向依赖 HTTP。`internal/model` 只依赖标准库；`internal/store` 只被 auth/api/tasks/instances 使用。

## 3. 启动顺序

`cmd/panel.main.run()` 的顺序：

1. `config.Load("")`：默认值 →（`PANEL_CONFIG` / `./config.yaml` / `/data/config.yaml`）→ 环境变量 → `Validate` → `Normalize`（DataDir/HostRoot 转绝对路径）。
2. `logging.New(level, format)` 并 `slog.SetDefault`。
3. `os.MkdirAll(cfg.DataDir, 0750)`。
4. 建立 `signal.NotifyContext(SIGINT, SIGTERM)`。
5. `store.Open(<data_dir>/panel.db)`：打开 SQLite（WAL、busy_timeout、foreign_keys），执行嵌入迁移。
6. `loadCatalog`：按 `PANEL_CATALOG_DIR` → `catalog` → `/app/catalog` → `/data/catalog` 查找；失败则使用空目录继续启动（API 仍有版本与签名信息）。
7. 构造 `auth.Service`（SessionTTL、登录限速参数）。
8. `loadSecretKey(<data_dir>/secret.key)`：首次生成 32 字节 AES 密钥（0600），用于实例 secret 加密。
9. `api.New(...)`：创建 API server、任务服务、实例服务与 Compose 执行器；注册 deploy/instance_action 两种任务 handler；`tasks.Start` 恢复上次中断的任务并启动调度 goroutine。
10. 启动 `http.Server`（ReadHeaderTimeout 10s、IdleTimeout 120s）监听 `cfg.Address()`。
11. 收到 SIGINT/SIGTERM 后 `httpServer.Shutdown(10s)` → `apiServer.Close()`（等待任务 goroutine）→ `store.Close()`。

配置优先级：环境变量 > YAML 文件 > 默认值。启动失败（配置非法、存储打不开、端口占用）直接退出并由外层打印错误。

## 4. 请求处理链

路由装配在 `internal/api/server.go:routes()`：

```text
recoverer
  └─ requestID
       └─ securityHeaders
            └─ accessLog
                 └─ http.ServeMux
                      ├─ healthz / readyz / setup / login  (public)
                      ├─ requireAuth → requireCSRF → handler  (mutating)
                      └─ requireAuth → handler               (read-only)
```

- `recoverer`：捕获 panic，记录日志，返回 500 `E_INTERNAL` envelope。
- `requestID`：复用或生成 `X-Request-ID`，写入 context 与响应头。
- `securityHeaders`：nosniff、DENY、no-referrer、CSP。
- `accessLog`：记录 method/path/status/bytes/duration_ms/ip/request_id；`statusRecorder` 透传 `Flush` 与 `Unwrap`，保证 SSE 正常。
- `requireAuth`：读取 `panel_session` Cookie，调用 `auth.Authenticate`，失败清 Cookie 并返回 401。
- `requireCSRF`：比较 `X-CSRF-Token` 与会话 CSRF（常量时间比较），失败 403。
- Handler 通过 `writeJSON` / `writeError` 输出统一 JSON；JSON body 统一走 `decodeJSON`（1 MiB 上限，413 映射）。
- 未匹配路由统一返回 404 `E_NOT_FOUND`。

## 5. 数据模型与迁移

SQLite 文件：`<data_dir>/panel.db`。`store.Open` 设置：

- `journal_mode=WAL`，`busy_timeout=5000`，`foreign_keys=ON`
- `SetMaxOpenConns(1)`：串行化 SQLite 写入，并让 `:memory:` 测试库可预测
- 迁移表 `schema_migrations(version, applied_at)`，按文件名排序逐个事务执行 `internal/store/migrations/*.sql`

| 迁移 | 表 | 用途 |
| --- | --- | --- |
| 0001_init.sql | `users`、`sessions`、`settings`、`host_snapshots`、`audit_events` | 初始化、登录会话、键值设置、宿主快照、审计 |
| 0002_tasks_instances.sql | `tasks`、`task_steps`、`task_logs`、`instances`、`instance_ports`、`instance_mounts`、`secrets` | 任务引擎与实例数据 |

关键约束：

- `users.username` 唯一；`instances.name` 唯一；`task.id`、`instance.id` 由服务端生成。
- `tasks.idempotency_key` 在非空时唯一（部分索引），保证部署重复提交幂等。
- 任务步骤主键 `(task_id, step)`；日志按 `(task_id, id)` 索引。
- 实例端口主键 `(instance_id, name)`；挂载主键 `(instance_id, role)`；secret 按 `(instance_id, key)` 唯一，值只存密文。

## 6. 核心数据流

### 6.1 部署任务

```text
POST /api/v1/deployments (auth + CSRF, Idempotency-Key 可选)
  │
  ├─ 解码 & 参数校验（appId、名称、PUID/PGID、TZ、hostIp、端口/挂载覆盖）
  ├─ catalog.App(appId)                        404 E_APP_NOT_FOUND
  ├─ host.Probe + catalog.Evaluate             409 E_APP_INCOMPATIBLE
  ├─ instances.ExistsByName                    409 E_INSTANCE_NAME_CONFLICT
  ├─ hostfs.New + EnsureDir/Check/硬链接校验    400 E_PATH_INVALID / 503 E_HOST_UNAVAILABLE
  ├─ ports.Collect + Allocator.Allocate        409 E_PORT_CONFLICT / E_PORT_EXHAUSTED
  ├─ renderer.RenderDir（白名单渲染）            400 E_DEPLOYMENT_INVALID
  └─ tasks.Create(type=deploy, steps=validate/pull/prepare/apply/health/finalize)
        │                                         202 {taskId, status:"queued"}
        ▼
  tasks 调度 goroutine → runDeploymentTask
        ├─ validate  : 生成 secrets、再次渲染、创建挂载目录、preflight
        ├─ pull      : compose pull
        ├─ prepare   : 写 compose.yaml/.env/metadata.json，compose config 校验
        ├─ apply     : compose up
        ├─ health    : compose health
        └─ finalize  : instances.Create（端口/挂载/密文）+ audit
  任一步失败：tasks.Fail(code, message)，attempted 后执行 compose down 清理
```

部署生成的目录：`<data_dir>/compose/<instance_id>/`，包含 `compose.yaml`（0640）、`.env`（0600）、`metadata.json`（0640，记录应用/目录版本、端口、挂载、创建时间）。

### 6.2 实例动作任务

`POST /api/v1/instances/{id}/actions` 校验实例存在且未卸载后，创建 `instance_action` 任务：

- start：validate（compose 文件存在）→ apply（compose up）→ health → finalize（实例状态 running）
- stop：validate → apply（compose down）→ finalize（stopped）
- restart：validate → apply（down + up）→ health → finalize（running）

### 6.3 任务引擎

- 任务创建时写 `tasks` 与 `task_steps`，状态 `queued`，通过内存 channel 入队；调度 goroutine 同时每 3 秒扫描 queued 任务，保证重启后继续。
- 运行中任务状态 `running`，步骤状态逐项推进，进度 = 成功步骤数 / 总步骤数 × 100。
- 启动时 `recover` 把上次遗留的 `running` 任务与步骤标记为 `interrupted`，不会自动重跑。
- `Retry` 只接受 `failed/canceled/interrupted`，克隆成新任务；`Cancel` 取消 queued/running 任务的 context。
- 日志写入 `task_logs` 并追加 `<data_dir>/tasks/<id>.log`；写库前按正则脱敏 password/secret/token/URL 凭据。
- SSE broker 为每个任务保留最近 256 条事件；慢消费者丢事件，重连后用 snapshot 校准。

### 6.4 宿主探测与体检

- `GET /api/v1/host` 每次实时 `host.Probe`：平台（`/host/etc/os-release`）、Docker（`/info`）、内存（`/host/proc/meminfo`）、挂载（`/host/proc/mounts`）、监听端口（`/host/proc/1/net/tcp*`）、磁盘（`statfs`）。
- 任一数据源不可用不报 500，转为 `warnings[]`。
- `GET /api/v1/doctor/checks` 运行 4 项检查：`docker.online`、`host.readable`、`data.writable`、`disk.free`，输出 `pass/warn/fail`、证据与修复建议。

### 6.5 目录与兼容性

- 启动时 `catalog.LoadDir` 读取 `catalog/index.yaml` 与 `apps/*/app.yaml`，校验必备字段、端口、挂载、环境变量与 compose 模板引用。
- 兼容性引擎输入 `catalog.HostInfo`（架构、Docker 版本/API、内存、端口、路径可写性），输出 `compatible / compatible_with_warnings / incompatible` 与逐项 checks。
- 部署接口复用同一引擎；`incompatible` 直接 409，`warnings` 放入 202 响应。

## 7. 安全设计

| 主题 | 设计 |
| --- | --- |
| 密码 | Argon2id（64 MiB、3 pass、4 lane、16B salt、32B key），PHC 字符串存 SQLite；密码至少 8 字符 |
| 会话 | 随机 token 只返回给客户端，服务端存 SHA-256；HttpOnly + SameSite=Lax + 条件 Secure；默认 24h |
| CSRF | 每个会话独立 token，常量时间比较；所有写操作强制要求 |
| 登录限速 | 进程内按 IP 滑动窗口（默认 5 次/5 分钟），超限 429 + Retry-After |
| 首次初始化 | `POST /api/v1/setup` 只能成功一次，之后返回 409；没有默认账户 |
| 宿主路径 | `hostfs` 只允许 `/host` 范围内的绝对路径；拒绝系统目录；`EvalSymlinks` 后再校验；禁止越过 `/host` |
| Compose 渲染 | 模板变量白名单，不接受任意 env/路径/命令；用户输入只通过结构化参数注入 |
| Compose 执行 | 固定二进制（`PANEL_COMPOSE_BIN` 或 `docker compose`），参数由程序构造，不经过 shell 拼接 |
| 密钥 | 实例 secret 使用 AES-256-GCM 加密后入库；密钥来自 `<data_dir>/secret.key`（0600） |
| 日志 | 任务日志与 compose 输出双向脱敏（password/secret/token/URL 凭据） |
| 响应头 | CSP、nosniff、DENY、no-referrer；API 默认 JSON |
| 审计 | 登录、初始化、部署、实例操作、退出写入 `audit_events`（auth 失败含 IP） |

## 8. 配置与运行

| 环境变量 | 默认 | 说明 |
| --- | --- | --- |
| PANEL_PORT | 9080 | HTTP 端口 |
| PANEL_BIND_ADDR | 0.0.0.0 | 监听地址 |
| PANEL_DATA_DIR | ./data | SQLite、compose 文件、任务日志、secret key |
| PANEL_HOST_ROOT | /host | 宿主根目录只读挂载点 |
| PANEL_DOCKER_HOST | unix:///var/run/docker.sock | Docker API |
| PANEL_LOG_LEVEL | info | debug/info/warn/error |
| PANEL_LOG_FORMAT | json | json/text |
| PANEL_SECURE_COOKIES | false | HTTPS 部署时设为 true |
| PANEL_SESSION_TTL | 24h | 会话有效期 |
| PANEL_COMPOSE_BIN | docker compose | compose 命令 |
| PANEL_CATALOG_DIR | 自动查找 | 应用目录路径 |
| PANEL_CONFIG | 空 | 显式 YAML 配置路径 |

常用 Make 目标：`make build`、`make test`、`make test-race`、`make coverage`、`make vet`、`make fmt-check`、`make compose-config`、`make compose-smoke`、`make compose-integration`、`make ci`。

## 9. 测试策略

| 层级 | 方式 | 覆盖 |
| --- | --- | --- |
| 单元测试 | 各包 `*_test.go`，使用临时目录/临时 SQLite | 配置、store 迁移、auth 哈希/限速、catalog 加载与兼容性、hostfs、ports、renderer、compose 解析、tasks 状态机、instances |
| API 测试 | `httptest` + `newTestEnv`（临时 DataDir、假 Docker socket、真实 SQLite） | setup、登录/退出/me、401/403/400/404/409/413/500 envelope、CSRF、限速、host/doctor/catalog、部署任务创建（fake executor）、任务/实例查询 |
| 健康测试 | `/healthz` liveness、`/readyz` 正常/数据目录失败/数据库关闭 | 200/503 与 checks 字段 |
| 竞态 | `go test -race ./...` | 并发任务/SSE/限速 |
| 覆盖率 | `make coverage`（atomic coverprofile） | 汇总各包覆盖率 |
| 容器集成 | `deploy/test/compose.yaml`：panel-test + dind + test-runner | 真实容器启动、`/healthz`/`/readyz`/setup status 冒烟、Go 测试连接 panel-test |
| E2E（后续） | Playwright 容器访问 panel-test | 浏览器与页面都在容器内 |

约束：

- 测试不读取宿主 Docker socket；Docker 集成只连 compose 内 dind（`tcp://dind:2375`）。
- 测试不 bind mount 宿主目录；数据只写命名卷（`panel-test-appdata`、`panel-test-backups`、`panel-test-media`）与临时目录。
- `newTestEnv` 默认把 DockerHost 指向不存在的临时 socket，避免测试机 Docker 状态影响结果。

## 10. CI 与构建

`.github/workflows/ci.yml` 包含三个 job：

1. **Go checks**：`gofmt -l` 检查、`go vet ./...`、`go test -race ./... -count=1`、`go build ./cmd/panel`。
2. **Docker compose config**：`docker compose -f deploy/test/compose.yaml config --quiet`。
3. **casaos-demo build**：`pnpm/action-setup@v4` + `actions/setup-node@v4`（Node 22，pnpm cache），`pnpm install --frozen-lockfile && pnpm build`。

CI 不依赖宿主绝对路径或预装工具；Go 版本来自 `go.mod`，pnpm 版本来自 `casaos-demo/package.json` 的 `packageManager` 字段。

Dockerfile 多阶段：

- `build`：`golang:1.26-alpine`，`CGO_ENABLED=0` 静态编译。
- `test`：在 build 基础上运行 `go test ./... -count=1`，供 test-runner 使用。
- `runtime`：`alpine:3.22` + ca-certificates/tzdata，非 root 不可用（需要访问 DOCKER socket），HEALTHCHECK 使用 `/healthz`。

## 11. 可观测性

- 结构化日志（slog）字段：`method/path/status/bytes/duration_ms/ip/request_id`。
- 每个响应带 `X-Request-ID`；错误 envelope 与日志可通过 request id 关联。
- 任务日志持久化在 SQLite 与 `<data_dir>/tasks/<task_id>.log`，SSE 实时推送。
- 审计事件写入 `audit_events`（登录、初始化、部署、实例动作、退出）。

## 12. 当前边界与后续迭代

已实现：初始化、会话认证、宿主探测、体检、应用目录/兼容性、qBittorrent 部署任务、任务 SSE、实例记录与启停动作、Docker 测试环境、CI。

尚未实现（按产品计划后续迭代）：套件、备份/恢复、完整文件管理、设置/审计查询 API、实例日志/事件 API、Docker 容器观测与漂移检测、多架构发布流水线、真实前端 E2E。扩展时应沿用现有分层：handler 只做参数与 HTTP 映射，业务规则落在对应 internal 包，持久化只经 `internal/store`，异步动作一律走 `internal/tasks`。
