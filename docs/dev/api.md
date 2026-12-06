# 1NAS-TOOLS API 规范

本文档描述 `cmd/panel` 当前对外暴露的 HTTP API（v1 迭代）。所有新增或修改的接口必须同步更新本文档、错误码清单与 `docs/dev/architecture.md`。

- 默认监听：`0.0.0.0:9080`（`PANEL_PORT` 可覆盖）
- API 前缀：`/api/v1`；健康检查位于根路径
- 数据格式：`application/json; charset=utf-8`，时间为 RFC3339 UTC
- 请求追踪：响应头 `X-Request-ID`；客户端可传入同名请求头复用

## 1. 接口总览

| 分组 | 方法与路径 | 认证 | 说明 |
| --- | --- | --- | --- |
| 健康 | GET /healthz | 否 | 存活探针，始终 200 |
| 健康 | GET /readyz | 否 | 就绪探针，DB/数据目录，200 或 503 |
| 系统 | GET /api/v1/system/registry-mirrors | 是 | Docker Hub 与各镜像加速的最近检测结果（按延迟排序，`active` 为下次优先使用的镜像） |
| 系统 | POST /api/v1/system/registry-mirrors/probe | 是（CSRF） | 立即重新检测全部镜像加速 |
| Setup | GET /api/v1/setup/status | 否 | 初始化状态 |
| Setup | GET /api/v1/setup/browse?path= | 否（仅未初始化时可用） | 列出宿主目录的子目录，供设置助理的目录选择器使用 |
| Setup | GET /api/v1/setup/port-check?port= | 否（仅未初始化时可用） | 检查端口是否可用 |
| Setup | GET /api/v1/setup/environment | 否（仅未初始化时可用） | 设备、Docker 与存储卷信息，供设置助理推荐存储位置 |
| Setup | POST /api/v1/setup | 否（仅未初始化时可用） | 创建管理员并初始化 |
| Auth | POST /api/v1/auth/login | 否 | 登录，返回 CSRF token 并种 Cookie |
| Auth | POST /api/v1/auth/logout | 是 + CSRF | 退出并清除会话 |
| Auth | GET /api/v1/auth/me | 是 | 当前用户与 CSRF token |
| Host | GET /api/v1/host | 是 | 宿主能力快照 |
| Doctor | GET /api/v1/doctor/checks | 是 | 环境体检（`/api/v1/doctor` 为别名） |
| Catalog | GET /api/v1/catalog/apps | 是 | 内置应用商店 + 兼容性；`category` / `status`；目录不可用时 503 并给出诊断 |
| Catalog | GET /api/v1/catalog/apps/{id} | 是 | 应用详情 + 兼容性 |
| Catalog | GET /api/v1/catalog/apps/{id}/icon | 是 | 内置应用图标（SVG/PNG，带缓存头） |
| Catalog | GET /api/v1/catalog/categories | 是 | 分类元数据（中文名与数量） |
| Catalog | GET /api/v1/catalog/source | 是 | 当前目录来源（内置 / 已验签远程）、版本、更新源与最近一次检查结果 |
| Catalog | POST /api/v1/catalog/refresh | 是 + CSRF | 立即检查远程目录；失败 502 `E_CATALOG_REFRESH`，`details.status` 含每个更新源的错误 |
| System | GET /api/v1/system/update | 是 | 面板新版本检查的缓存结果与当前更新状态（`PanelStatus`，含 `current`） |
| System | POST /api/v1/system/update/check | 是 + CSRF | 立即检查面板新版本（读取签名的 `panel/latest.json`）；失败 502 `E_UPDATE_CHECK` |
| System | POST /api/v1/system/update/apply | 是 + CSRF | 「立即更新」`{version}`，202；版本不一致 / 更新进行中 / 不可用 409，启动失败 500 |
| System | GET /api/v1/system/update/history | 是 | 更新记录 `?limit=`（1–50，默认 10），按开始时间倒序 |
| System | POST /api/v1/system/update/history/seen | 是 + CSRF | `{ids:[…]}` 将自动更新记录标记为已查看，204 |
| System | POST /api/v1/system/install/ack-mode-change | 是 + CSRF | 确认部署方式变更提示并清除，200 `{"ok":true}` |
| Settings | GET /api/v1/settings | 是 | 有效设置（panel / security / backup / audit / files / updates） |
| Settings | PATCH /api/v1/settings | 是 + CSRF | 局部更新设置；`updates.mirrors` 为自定义更新源，`updates.autoUpdate` 为自动更新设置 |
| Deployments | POST /api/v1/deployments/custom | 是 + CSRF | **新增自定义 Docker 应用并直接部署到系统**，202 |
| Deployments | POST /api/v1/deployments | 是 + CSRF | 创建异步部署任务，202 |
| Tasks | GET /api/v1/tasks | 是 | 任务列表 |
| Tasks | GET /api/v1/tasks/{id} | 是 | 任务详情与日志 |
| Tasks | GET /api/v1/tasks/{id}/events | 是 | 任务 SSE 事件流 |
| Tasks | POST /api/v1/tasks/{id}/retry | 是 + CSRF | 重试任务，202 |
| Tasks | POST /api/v1/tasks/{id}/cancel | 是 + CSRF | 取消任务，202 |
| Instances | GET /api/v1/instances | 是 | 实例列表 |
| Instances | GET /api/v1/instances/{id} | 是 | 实例详情（含来源与自定义元信息） |
| Instances | POST /api/v1/instances/{id}/actions | 是 + CSRF | start/stop/restart，202 |
| Instances | DELETE /api/v1/instances/{id} | 是 + CSRF | 卸载实例（异步任务，202 + taskId）：先 compose down，成功后标记已卸载、清理自定义元信息 |
| Instances | GET /api/v1/instances/{id}/icon | 是 | 实例图标（自定义实例为生成的徽章） |
| Instances | GET / PUT /api/v1/instances/{id}/config | 是（PUT + CSRF） | 读取 / 修改端口、挂载与环境变量；PUT 返回 202 任务 |
| Instances | POST /api/v1/instances/{id}/secrets/reveal | 是 + CSRF | 解密查看实例自动生成并加密保存的密钥明文（`Cache-Control: no-store`，写审计日志） |
| Instances | GET /api/v1/instances/updates | 是 | 可更新的实例（目录中的应用版本与实例记录不同） |
| Instances | GET /api/v1/instances/{id}/update/preview | 是 | 更新预览：镜像、新增权限、新设置项、端口 / 挂载变化、备份策略；`blocked` 说明无法更新的原因 |
| Instances | POST /api/v1/instances/{id}/update | 是 + CSRF | `{targetVersion, acceptRisks}`，202 任务；版本与预览不符 409 `E_UPDATE_STALE`，新权限未确认 400 `E_RISK_CONFIRM` |
| Instances | GET /api/v1/instances/{id}/backups | 是 | 该实例的备份清单（manifest，最新在前） |
| Backups | GET /api/v1/backups | 是 | 所有应用的备份列表、占用空间与新备份会包含的内容（含仍有备份的已卸载应用） |
| Backups | POST /api/v1/instances/{id}/backups | 是 + CSRF | 立即备份，`{stopApp}`（默认 true），202 任务 |
| Backups | POST /api/v1/instances/{id}/backups/{backupId}/restore | 是 + CSRF | 从备份恢复数据目录，202 任务 |
| Backups | DELETE /api/v1/instances/{id}/backups/{backupId} | 是 + CSRF | 删除一份备份 |
| Backups | GET /api/v1/instances/{id}/backups/{backupId}/download | 是 | 下载备份归档（`.tar.gz`） |
| Files | /api/v1/files* | 是（写操作 + CSRF） | 文件根、列表、上传、下载、重命名、移动、复制、废纸篓 |
| 静态 | GET /、其他非 /api 路径 | 否 | 提供内嵌前端（或 `PANEL_WEB_DIR` 指定的目录），前端路由回退 index.html；未内嵌前端时一律返回 JSON 404 |
| 兜底 | /api/* 未匹配路径 | - | JSON 404 错误 envelope |

同一实例同时只允许一个排队或运行中的任务（操作、修改配置、更新、卸载、备份、恢复），冲突返回 409 `E_TASK_STATE_CONFLICT`。
更新任务只能在 validate / pull / backup 步骤取消，修改配置任务只能在 validate / backup 步骤取消，备份与恢复任务只能在 validate 步骤取消，其余步骤取消返回 409。

## 2. 认证、会话与 CSRF

### 2.1 首次初始化

1. `GET /api/v1/setup/status` 返回 `setupRequired=true`。
2. `POST /api/v1/setup` 提交管理员用户名/密码与数据目录；成功后返回 201。
3. 初始化完成后 `POST /api/v1/setup` 再次调用返回 409 `E_ALREADY_INITIALIZED`。

### 2.2 会话 Cookie

登录成功设置 Cookie：

| 属性 | 值 |
| --- | --- |
| 名称 | `panel_session` |
| HttpOnly | 是 |
| SameSite | Lax |
| Path | / |
| Secure | `PANEL_SECURE_COOKIES=true` 或请求为 TLS 时为是 |
| 有效期 | 默认 24h（`auth.session_ttl` 可配置） |

服务端只保存 Cookie token 的 SHA-256，原始 token 不落库。退出或会话过期后 Cookie 被清除。

### 2.3 CSRF

- 登录响应与 `GET /api/v1/auth/me` 都返回 `csrfToken`。
- 所有改变状态的请求必须带请求头 `X-CSRF-Token: <token>`，且与当前会话绑定。
- 缺少 token：403 `E_CSRF_REQUIRED`；token 不匹配：403 `E_CSRF_INVALID`。
- 先认证后校验 CSRF：未登录访问受保护接口一律 401 `E_UNAUTHORIZED`。
- 需要 CSRF 的接口：`POST /api/v1/auth/logout`、`POST /api/v1/deployments`、`POST /api/v1/deployments/custom`、`POST /api/v1/tasks/{id}/retry`、`POST /api/v1/tasks/{id}/cancel`、`POST /api/v1/instances/{id}/actions`、`DELETE /api/v1/instances/{id}`。
- 登录与初始化接口不需要 CSRF（此时还没有会话）。

### 2.4 登录限速

默认同一 IP 在 5 分钟内最多 5 次失败尝试。超限返回：

- HTTP 429
- 错误码 `E_RATE_LIMITED`
- `Retry-After` 响应头（秒）与 `details.retryAfterSeconds` 字段

## 3. 请求约定

- JSON 请求体上限 **1 MiB（1048576 字节）**。超限返回 413 `E_PAYLOAD_TOO_LARGE`，`details.limitBytes = 1048576`。
- 请求体必须是单个 JSON 对象；空体、畸形 JSON、多个对象均返回 400 `E_INVALID_REQUEST`。
- 可选 `Idempotency-Key` 请求头：`POST /api/v1/deployments`、`POST /api/v1/deployments/custom` 与 `POST /api/v1/instances/{id}/actions` 使用；相同 key 返回同一任务并带 `idempotent: true`（部署接口）。
- 安全响应头默认包含：`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`、CSP `default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'`。

## 4. 错误 envelope 与状态码

所有 API 错误（含 404 兜底与 panic 恢复）都使用同一 envelope：

```json
{
  "error": {
    "code": "E_DEPLOYMENT_INVALID",
    "message": "dataRoot 不能为空",
    "details": { "field": "dataRoot" }
  }
}
```

| 字段 | 类型 | 必填 | 说明 |
| --- | --- | --- | --- |
| error.code | string | 是 | 稳定错误码，见第 5 节 |
| error.message | string | 是 | 面向用户的中文说明，可能随版本调整 |
| error.details | object | 否 | 结构化上下文（字段名、端口、路径等） |
| error.taskId | string | 否 | 与异步任务相关的错误（保留字段，当前仅在任务内部使用） |
| error.docs | string | 否 | 文档链接（保留字段，当前不填充） |

HTTP 状态码约定：

| 状态码 | 使用场景 |
| --- | --- |
| 200 | 查询成功、健康检查成功 |
| 201 | 初始化成功 |
| 202 | 已创建异步任务（部署/重试/取消/实例操作） |
| 204 | 退出成功，无响应体 |
| 400 | JSON 解码失败或业务参数校验失败 |
| 401 | 未登录、会话过期、登录凭据错误 |
| 403 | CSRF 失败 |
| 404 | 资源不存在或路由不存在 |
| 409 | 状态冲突、名称冲突、应用不兼容、端口冲突 |
| 413 | 请求体超过 1 MiB |
| 429 | 登录限速 |
| 500 | 未预期内部错误（已 panic 恢复的也走此格式） |
| 503 | 依赖不可用（宿主文件系统）或就绪检查失败 |

## 5. 错误码清单

### 5.1 HTTP API 错误码

| 错误码 | HTTP | 含义 |
| --- | --- | --- |
| E_INVALID_REQUEST | 400 | 请求体非法或必填参数缺失 |
| E_UNAUTHORIZED | 401 | 未登录或会话已过期 |
| E_FORBIDDEN | 403 | 通用禁止（保留，当前未使用） |
| E_CSRF_REQUIRED | 403 | 缺少 X-CSRF-Token |
| E_CSRF_INVALID | 403 | CSRF token 不匹配 |
| E_ALREADY_INITIALIZED | 409 | 已经完成初始化 |
| E_WEAK_PASSWORD | 400 | 密码少于 8 位或超过 1024 字节 |
| E_INVALID_USERNAME | 400 | 用户名不符合 3-32 位字母/数字/点/横线/下划线 |
| E_INVALID_CREDENTIALS | 401 | 用户名或密码错误 |
| E_RATE_LIMITED | 429 | 登录尝试过于频繁 |
| E_INVALID_DATA_ROOT | 400 | 数据目录/备份目录不是绝对路径、包含 ..、位于系统目录或数据目录内、符号链接逃逸 |
| E_DATA_ROOT_NOT_WRITABLE | 400 | 数据目录无法创建、解析或写入 |
| E_NOT_FOUND | 404 | 资源或路由不存在 |
| E_PAYLOAD_TOO_LARGE | 413 | JSON 请求体超过 1 MiB |
| E_INTERNAL | 500 | 服务器内部错误 |
| E_APP_NOT_FOUND | 404 | 应用 ID 不存在 |
| E_APP_INCOMPATIBLE | 409 | 应用与当前主机不兼容 |
| E_APP_INVALID | 400 | 自定义应用定义或 Compose 非法（消息内含具体字段与原因） |
| E_CATALOG_UNAVAILABLE | 503 | 内置应用目录缺失或加载失败（details.searchPaths 列出尝试路径） |
| E_DEPLOYMENT_INVALID | 400 | 部署参数无效 |
| E_INSTANCE_NOT_FOUND | 404 | 实例不存在 |
| E_INSTANCE_NAME_CONFLICT | 409 | 实例名称已存在 |
| E_TASK_NOT_FOUND | 404 | 任务不存在 |
| E_TASK_STATE_CONFLICT | 409 | 任务或实例状态不允许当前操作 |
| E_PORT_CONFLICT | 409 | 端口冲突 |
| E_PORT_EXHAUSTED | 409 | 自动端口范围耗尽 |
| E_PORT_INVALID | 400 | 端口参数非法 |
| E_BIND_ANY_CONFIRM | 400 | 绑定 0.0.0.0/:: 未显式确认 |
| E_BIND_IP_INVALID | 400 | 绑定 IP 非法 |
| E_PATH_INVALID | 400 | 宿主路径不存在、不可写或硬链接校验失败 |
| E_HOST_UNAVAILABLE | 503 | 无法访问宿主文件系统 |
| E_COMPOSE_UNAVAILABLE | 503 | Compose 执行器不可用（保留，当前未使用） |
| E_UPDATE_CHECK | 502 | 检查面板新版本失败（所有更新源失败或签名错误） |
| E_UPDATE_VERSION_MISMATCH | 409 | `apply` 的 `version` 与最近一次检查的 `latest.version` 不一致；`details.latest` |
| E_UPDATE_IN_PROGRESS | 409 | 已有更新正在进行；`details.state` 为当前 `UpdateState` |
| E_UPDATE_UNAVAILABLE | 409 | 当前部署无法立即更新（`canApply=false`）；`details.reason` |
| E_UPDATE_START | 500 | 写状态文件、`systemd-run` 或创建 Helper 容器失败；`details.error`，状态记为 `failed` |
| E_AUTO_UPDATE_UNAVAILABLE | 409 | 当前部署无法自动更新（`settings.autoUpdate.enabled=true` 时）；`details.reason` |

### 5.2 任务级错误码（写入 task.errorCode，不出现在 HTTP envelope）

部署/实例任务失败时，错误码保存在 `task.errorCode` 字段，前端应按任务错误展示：

| 错误码 | 含义 |
| --- | --- |
| E_TASK_PAYLOAD | 任务参数损坏 |
| E_DEPLOY_VALIDATE | 部署前校验失败 |
| E_COMPOSE_PULL | 镜像拉取失败 |
| E_COMPOSE_PREPARE | compose 文件写入失败 |
| E_COMPOSE_CONFIG | compose config 校验失败 |
| E_COMPOSE_UP | compose up 失败 |
| E_COMPOSE_DOWN | compose down 失败 |
| E_COMPOSE_HEALTH | 容器健康检查失败 |
| E_INSTANCE_WRITE | 实例记录写入失败 |
| E_INSTANCE_ACTION_INVALID | 实例操作参数非法 |

### 5.3 兼容性原因码（出现在 compatibility.reasons / details.reasons）

E_ARCH_UNSUPPORTED、E_DOCKER_UNAVAILABLE、E_DOCKER_VERSION、E_MEMORY_LOW、E_PLATFORM_UNSUPPORTED、E_PATH_NOT_FOUND、E_PATH_PERMISSION、E_PORT_CONFLICT。

## 6. 健康检查

### GET /healthz（liveness）

进程存活即返回 200。数据库异常时 HTTP 仍为 200，但 payload 中 `status=degraded`，避免编排器因依赖抖动反复重启。

```json
{
  "status": "ok",
  "database": "ok",
  "version": "0.1.0-dev",
  "time": "2026-11-26T01:46:43Z"
}
```

### GET /readyz（readiness）

检查 SQLite Ping 与数据目录可写。全部通过返回 200；任一失败返回 503，并逐项给出结果：

```json
{
  "status": "unavailable",
  "checks": {
    "dataDir": { "status": "fail", "error": "数据目录不可访问：stat /data: no such file or directory" },
    "database": { "status": "ok" }
  },
  "version": "0.1.0-dev",
  "time": "2026-11-26T01:46:43Z"
}
```

健康接口不需要认证，不写审计。

## 7. Setup API

### GET /api/v1/setup/status

响应：

```json
{
  "initialized": false,
  "setupRequired": true,
  "version": "0.1.0-dev"
}
```

初始化完成后额外返回 `dataRoot`（来自 settings）。

### GET /api/v1/setup/environment

仅在未初始化时可用，初始化后返回 409 `E_ALREADY_INITIALIZED`。设置助理在「了解这台设备」一步调用，结果用于「存储位置」一步。

```json
{
  "mode": "native",
  "platform": { "id": "fnos", "name": "飞牛 fnOS", "osVersion": "0.9.12", "arch": "amd64" },
  "docker": { "available": true, "version": "27.3.1" },
  "default": { "dataRoot": "/var/lib/1nas-tools/appdata", "backupDir": "/var/lib/1nas-tools/backups", "totalBytes": 63350767616, "freeBytes": 41231686042, "volume": "/" },
  "volumes": [
    { "path": "/vol1", "source": "/dev/md0", "fstype": "btrfs", "totalBytes": 7916483043328, "freeBytes": 5212783493120,
      "writable": true, "preferred": true, "suggestedDataRoot": "/vol1/1nas", "suggestedBackupDir": "/vol1/1nas/backups", "usable": true }
  ],
  "recommended": "/vol1"
}
```

- `volumes` 来自宿主挂载表（优先 `<host_root>/proc/1/mounts`），过滤系统目录、overlay、vfat、小于 1 GiB 的文件系统与 btrfs `@` 子卷；同一设备只保留一项；NAS 存储池（`/volume1`、`/vol1`、`/mnt/user` 等）优先，其次按可用空间排序，最多 8 项。
- `writable=false`（如 Docker 部署的只读 `/host`）或建议路径会被 `POST /setup` 拒绝时，`usable=false` 并给出 `reason`。
- `recommended`：数据目录不在 NAS 存储池上（例如在系统盘）时推荐第一个可用的存储池，否则为 `"default"`。

### GET /api/v1/setup/browse

仅在未初始化时可用，初始化后返回 409。只读：设置助理里「新建文件夹」只记录在前端，目录由 `POST /setup` 创建。

`?path=/vol1` → `{"path":"/vol1","parent":"/","writable":true,"entries":[{"name":"media","path":"/vol1/media"}]}`

- 只返回目录；跳过以 `.`、`@`、`#` 开头的项（群晖 `@eaDir`、`#recycle` 等）与系统目录（`/proc`、`/sys`、`/dev`、`/etc`、`/usr`、`/var/lib/docker` 等），这些路径本身也不能浏览。
- 路径解析符号链接后不能超出 host_root；不存在返回 404；最多 500 项（`truncated=true`）。

### POST /api/v1/setup

请求：

```json
{
  "username": "admin",
  "password": "至少12位密码",
  "dataRoot": "/volume1/app-panel",
  "backupDir": "/volume1/app-panel-backups"
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| username | 否 | 默认 `admin`；3-32 位字母/数字/点/横线/下划线 |
| password | 是 | 至少 8 个字符，最多 1024 字节；Argon2id 存储 |
| dataRoot | 否 | 宿主绝对路径；默认 `<data_dir>/appdata` |
| backupDir | 否 | 宿主绝对路径；默认 `<data_dir>/backups` |
| port | 否 | 新的访问端口；0 或与当前相同表示不改。仅直接安装可改（Docker 部署由 Compose 的 PANEL_PORT 决定，返回 400 `E_PORT_UNAVAILABLE`）。成功后立即在新端口服务，旧端口保留 30 秒；写入 `server_port` 设置与 `/etc/1nas-tools/panel.env`（`PANEL_ENV_FILE` 可覆盖）的 `PANEL_PORT` |

成功 201：

```json
{
  "initialized": true,
  "user": { "id": 1, "username": "admin" },
  "dataRoot": "/volume1/app-panel",
  "backupDir": "/volume1/app-panel-backups"
}
```

错误：400 `E_INVALID_REQUEST`/`E_WEAK_PASSWORD`/`E_INVALID_USERNAME`/`E_INVALID_DATA_ROOT`/`E_DATA_ROOT_NOT_WRITABLE`；409 `E_ALREADY_INITIALIZED`。

## 8. Auth API

### POST /api/v1/auth/login

请求：`{"username":"admin","password":"..."}`

成功 200：

```json
{
  "user": { "id": 1, "username": "admin" },
  "csrfToken": "csrf-token",
  "expiresAt": "2026-11-27T01:46:43Z"
}
```

同时设置 `panel_session` Cookie。错误：400 `E_INVALID_REQUEST`；401 `E_INVALID_CREDENTIALS`；429 `E_RATE_LIMITED`（含 `Retry-After`）。

### GET /api/v1/auth/me

需要登录。响应结构与登录成功一致（含当前会话的 `csrfToken`）。未登录 401 `E_UNAUTHORIZED`。

### POST /api/v1/auth/logout

需要登录 + CSRF。成功 204 无响应体，并清除 Cookie。缺少/错误 CSRF 返回 403。

## 9. Host 与 Doctor API

### GET /api/v1/host

需要登录。返回最近一次实时探测的宿主能力（同时写入 `host_snapshots`）：

```json
{
  "platform": { "id": "synology", "name": "Synology DSM", "tier": 1, "arch": "amd64", "detectedBy": "os-release" },
  "docker": { "available": true, "version": "29.3.1", "apiVersion": "1.52", "containersRunning": 3, "containersStopped": 1 },
  "memory": { "totalBytes": 8589934592, "availableBytes": 4294967296 },
  "mounts": [],
  "disks": [],
  "ports": [],
  "warnings": [],
  "generatedAt": "2026-11-26T01:46:43Z",
  "install": {
    "mode": "docker",
    "modeSource": "dockerenv",
    "self": {
      "ok": true,
      "id": "0123456789abcdef…",
      "name": "1nas-tools",
      "image": "echo2341/1nas-tools:latest",
      "imageId": "sha256:…",
      "composeProject": "1nas",
      "composeWorkingDir": "/opt/1nas-tools",
      "composeConfigFiles": "/opt/1nas-tools/docker-compose.yml",
      "composeService": "panel",
      "restartPolicy": "unless-stopped",
      "networks": ["bridge"],
      "mounts": [{ "type": "bind", "source": "/volume1/app-panel", "destination": "/data", "rw": true }],
      "portBindings": { "9080/tcp": [{ "hostIp": "0.0.0.0", "hostPort": "9080" }] }
    },
    "layout": "standard",
    "legacyNotice": "",
    "modeChange": {
      "previous": "docker",
      "current": "native",
      "missingInstances": [{ "id": "qbittorrent", "name": "qBittorrent", "paths": ["/volume1/docker/qbittorrent"] }]
    }
  },
  "paths": {
    "installMode": "docker",
    "dataDir": "/volume1/app-panel",
    "composeDir": "/volume1/app-panel/compose",
    "backupDir": "/volume1/app-panel/backups"
  }
}
```

Docker 或 `/host` 不可用时对应字段为默认值，`warnings` 中给出 `DOCKER_UNAVAILABLE`、`HOST_ROOT_UNAVAILABLE` 等结构化告警，接口仍返回 200。

`install`：

| 字段 | 说明 |
| --- | --- |
| `mode` | `docker` 或 `native` |
| `modeSource` | 判定来源：`env`、`dockerenv`、`containerenv`、`cgroup`、`mountinfo`、`default` |
| `self` | 面板容器的自省结果；`ok=false` 时 `reason` 说明原因（此时「立即更新」「自动更新」禁用） |
| `layout` | 路径布局：`standard`、`legacy`、`unknown` |
| `legacyNotice` | 旧格式数据目录的提示（无则省略） |
| `modeChange` | 部署方式与 `install.lastMode` 不一致时出现：`previous`、`current`、`missingInstances`（`id`、`name`、`paths`） |

`paths` 一律是宿主路径（面板已完成换算，前端不再转换）：`installMode`、`dataDir`、`composeDir`、`backupDir`，直接安装时另有 `installDir`、`configDir`。

`POST /api/v1/system/install/ack-mode-change`：需要登录 + CSRF。把当前部署方式写入 `install.lastMode` 并清除 `install.modeChange`，成功 200 `{"ok":true}`。

### GET /api/v1/doctor/checks

需要登录。运行 4 类检查：Docker 在线、`/host` 可读、数据目录可写、数据盘剩余空间。`/api/v1/doctor` 是同一 handler 的别名。

```json
{
  "status": "warn",
  "checkedAt": "2026-11-26T01:46:43Z",
  "durationMs": 12,
  "summary": { "status": "warn", "passed": 3, "warnings": 1, "failed": 0 },
  "checks": [
    {
      "id": "docker.online",
      "category": "docker",
      "title": "Docker 守护进程在线",
      "status": "pass",
      "message": "Docker API 可用",
      "evidence": { "version": "29.3.1" },
      "durationMs": 3
    }
  ]
}
```

`checks[].status` 为 `pass`/`warn`/`fail`；失败项包含 `remediation` 修复建议。

## 10. Catalog API（应用中心 = 内置 Docker 应用商店）

产品心智：**应用中心只陈列内置应用商店（随镜像发布的 Docker Compose 应用目录）**。用户在应用中心
「新增自定义应用」时输入自己的容器定义，会**直接部署到系统**（见 11.3），作为实例出现在桌面与「我的应用」，
**不会写入应用中心目录**。

内置应用包位于只读目录 `catalog/apps/<id>/`（`app.yaml` + `compose.yaml.tmpl` + `icon.svg`），加载器自动标记
`origin: "builtin"`。面板按以下顺序解析目录：`PANEL_CATALOG_DIR` → `/app/catalog` → `/data/catalog` →
可执行文件所在目录及其父目录下的 `catalog/` → 当前工作目录 `catalog/`。找不到时日志记录全部尝试路径，
并让 `GET /api/v1/catalog/apps` 返回 503 `E_CATALOG_UNAVAILABLE`（附带 `searchPaths` / `dir`），而不是静默返回空列表。

### GET /api/v1/catalog/apps

需要登录。查询参数：

| 参数 | 说明 |
| --- | --- |
| category | 可选，分类过滤（不区分大小写）：media / downloads / network / storage / productivity / monitoring / automation / home / security / tools |
| status | 可选，`compatible` / `compatible_with_warnings` / `incompatible`；非法值 400 |

响应：

```json
{
  "catalogVersion": "2026.12.0",
  "signature": { "status": "builtin", "verified": false, "message": "随面板版本发布的内置目录。" },
  "generatedAt": "2026-11-26T01:46:43Z",
  "count": 25,
  "diagnostics": { "dir": "/app/catalog" },
  "apps": [
    {
      "id": "qbittorrent", "name": "qBittorrent", "version": "4.6.7", "category": "downloads",
      "origin": "builtin", "icon": "icon.svg", "compose": "compose.yaml.tmpl",
      "arch": ["amd64", "arm64"], "minMemoryMb": 256,
      "ports": {}, "mounts": {}, "env": {}, "risks": [], "health": {}, "backup": {},
      "compatibility": { "status": "compatible", "summary": { "passed": 4, "warnings": 0, "failed": 0, "skipped": 0 }, "reasons": [], "checks": [] }
    }
  ]
}
```

目录不可用（未找到 `catalog/apps` 或加载失败）时返回 503：

```json
{ "error": { "code": "E_CATALOG_UNAVAILABLE", "message": "内置应用目录为空：已尝试 …", "details": { "searchPaths": ["/app/catalog"], "dir": "" } } }
```

### GET /api/v1/catalog/apps/{id}

需要登录。返回单个内置应用的完整字段与 `compatibility`。应用不存在 404 `E_NOT_FOUND`。

### GET /api/v1/catalog/apps/{id}/icon

需要登录。返回 `icon.svg`，`Cache-Control: public, max-age=300, must-revalidate`，附 `nosniff` 与仅允许内联样式的 CSP。

### GET /api/v1/catalog/categories

需要登录。返回 10 个分类的中文名与数量。

## 11. 部署 API

### POST /api/v1/deployments

需要登录 + CSRF。创建异步部署任务，立即返回 202。

请求：

```json
{
  "appId": "qbittorrent",
  "name": "qbittorrent",
  "dataRoot": "/volume1/app-panel/appdata",
  "storageRoot": "/volume1/media",
  "puid": 1000,
  "pgid": 1000,
  "tz": "Asia/Shanghai",
  "hostIp": "127.0.0.1",
  "allowAnyBind": false,
  "ports": { "webui": { "hostPort": 8080, "bindIp": "127.0.0.1" } },
  "mounts": { "downloads": "/volume1/downloads" }
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| appId | 是 | 目录中的应用 ID |
| name | 否 | 实例名称，默认 appId；全局唯一 |
| dataRoot | 否 | 宿主绝对路径；默认 settings.data_root |
| storageRoot | 否 | 可选媒体/存储根路径 |
| puid / pgid | 条件 | 应用声明 PUID/PGID 环境变量时必须 > 0 |
| tz | 否 | 默认 `Asia/Shanghai` |
| hostIp | 否 | 默认 `127.0.0.1`；必须为合法 IP |
| allowAnyBind | 否 | 绑定 `0.0.0.0`/`::` 时必须为 true，否则 400 `E_BIND_ANY_CONFIRM` |
| ports | 否 | 按目录端口名覆盖 `{hostPort, bindIp}` |
| mounts | 否 | 按目录挂载名覆盖宿主路径 |

响应 202：

```json
{
  "taskId": "task_ab12...",
  "status": "queued",
  "idempotent": false,
  "warnings": [{ "code": "E_DOCKER_VERSION", "message": "..." }]
}
```

`Idempotency-Key` 相同且任务已存在时返回同一 {taskId} 且 `idempotent=true`。

错误：400 `E_INVALID_REQUEST`、`E_DEPLOYMENT_INVALID`、`E_PATH_INVALID`、`E_PORT_INVALID`、`E_BIND_ANY_CONFIRM`、`E_BIND_IP_INVALID`；404 `E_APP_NOT_FOUND`；409 `E_APP_INCOMPATIBLE`、`E_INSTANCE_NAME_CONFLICT`、`E_PORT_CONFLICT`、`E_PORT_EXHAUSTED`；503 `E_HOST_UNAVAILABLE`。

部署任务步骤固定为 `validate → pull → prepare → apply → health → finalize`，通过任务 SSE 观察进度。

### POST /api/v1/deployments/custom

需要登录 + CSRF。**应用中心「新增自定义应用」直接部署到系统**的唯一入口，支持两种定义方式，最终都生成合规
`compose.yaml` 并进入与内置应用完全相同的部署任务流水线（validate → pull → prepare → apply → health → finalize）。

请求：

```json
{
  "app": {
    "mode": "form",
    "name": "我的 Nginx",
    "category": "tools",
    "image": "nginx:1.27-alpine",
    "restart": "unless-stopped",
    "iconColor": "#8b5cf6",
    "ports": [{ "name": "web", "container": 80, "host": 8080, "protocol": "http", "bind": "lan", "show": true }],
    "mounts": [{ "name": "config", "target": "/etc/nginx/conf.d", "default": "", "mode": "rw", "required": true, "type": "bind" }],
    "envs": [{ "key": "SERVER_NAME", "default": "nas.local", "type": "string" }],
    "risks": [{ "id": "host_network", "level": "warning", "message": "" }],
    "health": { "type": "http", "port": "web", "path": "/", "timeout": "120s" }
  },
  "name": "nginx",
  "dataRoot": "/volume1/app-panel",
  "storageRoot": "/volume1/media",
  "puid": 1000,
  "pgid": 1000,
  "tz": "Asia/Shanghai",
  "hostIp": "127.0.0.1",
  "allowAnyBind": false,
  "ports": { "web": { "hostPort": 8080 } },
  "mounts": { "config": "/volume1/appdata/nginx" }
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| app.mode | 否 | `form`（镜像表单）或 `compose`（粘贴 Compose YAML，字段 `composeText`）；缺省时按是否携带 `composeText` 推断 |
| app.* | 是 | 表单模式的镜像 / 端口 / 挂载 / 环境变量 / 风险 / 健康检查；Compose 模式只需 `composeText`，镜像、端口、挂载、环境变量、network_mode 与风险会从 YAML 解析 |
| app.iconColor | 否 | `#RRGGBB`，自定义实例图标的徽章配色 |
| name | 是 | 实例名称（全局唯一），部署后在桌面与「我的应用」中显示 |
| dataRoot / storageRoot / puid / pgid / tz / hostIp / allowAnyBind | 否 | 与 `POST /deployments` 相同语义 |
| ports / mounts | 否 | 按行名覆盖宿主端口与宿主路径 |

安全与校验：生成模板只使用白名单变量；镜像只接受 `name[:tag]` / `name@sha256:…`（拒绝 `build:`）；挂载必须是
宿主绝对路径或 `${APPDATA}` 等白名单变量，系统目录、`./` 相对路径、命名卷被拒绝；`privileged` / `devices` /
`host_network` / `docker_socket` / `cap_add` 自动生成风险声明；生成后先执行一次完整的试渲染（含实时端口分配），
失败返回 400 `E_APP_INVALID`（消息含具体字段）。**没有持久数据目录的轻量容器可以不声明挂载。**

成功 202：

```json
{ "taskId": "task_7f3c…", "status": "queued", "instanceId": "inst_ab12…" }
```

部署成功后写入普通实例（`source: "custom"`），元信息保存在 `<data_dir>/compose/<instanceId>/custom.json`；
不会写入应用中心目录，`GET /api/v1/catalog/apps` 数量保持不变。

### DELETE /api/v1/instances/{id}

需要登录 + CSRF。卸载实例，返回 `202 {"taskId","status"}`，任务类型为 `instance_action`：

1. `docker compose down` 停止并移除容器（compose 文件不存在时跳过）；
2. 成功后标记实例 `uninstalled`，删除实例的 `custom.json`（数据目录保留）。

`compose down` 失败时任务以 `E_COMPOSE_DOWN` 失败，实例保持原状态，仍可在面板中启动、停止或再次卸载。
实例已卸载返回 409；该实例有正在进行的任务时返回 409。

### GET /api/v1/instances/{id}/icon

需要登录。自定义实例返回按 `iconColor` 生成的 SVG 徽章；内置实例返回对应目录图标。

## 12. 任务 API

### GET /api/v1/tasks

需要登录。查询参数：`status`、`type`、`targetType`、`targetId`、`limit`（默认 50）、`offset`（默认 0）。

```json
{
  "tasks": [
    {
      "id": "task_...",
      "type": "deploy",
      "targetType": "app",
      "targetId": "qbittorrent",
      "status": "running",
      "step": "pull",
      "progress": 33,
      "createdAt": "2026-11-26T01:46:43Z"
    }
  ],
  "count": 1
}
```

任务字段：`id/type/targetType/targetId/status/step/progress/errorCode/errorMessage/createdAt/startedAt/finishedAt/steps`。状态：`queued/running/succeeded/failed/canceled/interrupted`。

### GET /api/v1/tasks/{id}

需要登录。返回任务完整字段加 `logs`（最近 200 条）：

```json
{
  "id": "task_...",
  "status": "succeeded",
  "progress": 100,
  "steps": [{ "step": "validate", "state": "succeeded" }],
  "logs": [{ "seq": 1, "ts": "2026-11-26T01:46:43Z", "level": "info", "line": "..." }]
}
```

不存在返回 404 `E_TASK_NOT_FOUND`。

### POST /api/v1/tasks/{id}/retry

需要登录 + CSRF。只允许 `failed/canceled/interrupted`。成功 202：

`{"taskId":"task_new...","status":"queued"}`

错误：404 `E_TASK_NOT_FOUND`；409 `E_TASK_STATE_CONFLICT`。

### POST /api/v1/tasks/{id}/cancel

需要登录 + CSRF。成功 202 `{"taskId":"task_...","status":"canceling"}`；404/409 同上。

### GET /api/v1/tasks/{id}/events（SSE）

需要登录（Cookie 会话；EventSource 同源请求自动携带）。

响应头：

```text
Content-Type: text/event-stream; charset=utf-8
Cache-Control: no-cache
Connection: keep-alive
X-Accel-Buffering: no
```

连接后首先收到注释帧 `: connected`，之后是事件帧；每 15 秒发送 `: keepalive` 心跳。事件格式：

```text
id: 42
event: task
data: {"id":"task_...","status":"running","progress":33,...}

```

事件类型：

| event | data | 说明 |
| --- | --- | --- |
| snapshot | {task, logs} | 连接后的第一帧完整快照；也用于断线重连后的校准 |
| task | Task 对象 | 任务状态/进度变化 |
| step | TaskStep 对象 `{step,state,startedAt,finishedAt,detail}` | 步骤状态变化 |
| log | TaskLog 对象 `{seq,ts,level,line}` | 新增日志（服务端已脱敏） |

断线重连：

- 客户端可发送 `Last-Event-ID: <id>` 请求头，或使用查询参数 `?lastEventId=<id>`。
- 服务端按任务保留最近 256 条事件，重放 id 大于该值的事件，然后发送新的 snapshot。
- 慢消费者可能丢事件；重连后以 snapshot 为准。
- 任务进入终态（`succeeded/failed/canceled/interrupted`）后，发送完终态事件即关闭连接。
- 任务不存在时在建立流前返回 404 `E_TASK_NOT_FOUND`；未登录 401。

当前没有实例日志/实例事件接口；实例相关操作通过任务事件观察。

## 13. 实例 API

### GET /api/v1/instances

需要登录。响应：

```json
{
  "instances": [
    {
      "id": "inst_...",
      "appId": "qbittorrent",
      "templateVersion": "5.0.4",
      "name": "qbittorrent",
      "status": "running",
      "composeDir": "/data/compose/inst_...",
      "createdAt": "2026-11-26T01:46:43Z",
      "ports": [{ "instanceId": "inst_...", "name": "webui", "hostPort": 8080, "containerPort": 8080, "protocol": "tcp" }],
      "mounts": [],
      "secretKeys": ["WEBUI_PASSWORD"],
      "source": "builtin",
      "iconUrl": "/api/v1/catalog/apps/qbittorrent/icon"
    }
  ],
  "count": 1
}
```

`source` 为 `builtin`（内置应用）或 `custom`（应用中心直接部署的自定义 Docker 应用）。自定义实例额外返回：

```json
"custom": {
  "source": "custom",
  "appId": "nginx-1-27-alpine",
  "name": "nginx",
  "image": "nginx:1.27-alpine",
  "mode": "form",
  "iconColor": "#8b5cf6",
  "createdAt": "2026-11-26T01:46:43Z",
  "definition": "services: …（compose 模式时保存原始定义）"
},
"iconUrl": "/api/v1/instances/inst_.../icon"
```

前端据此渲染「自定义」标识、按配色生成的首字母徽章、Web 访问入口以及卸载入口。

### GET /api/v1/instances/{id}

需要登录。返回单个实例详情（同上结构）。不存在 404 `E_INSTANCE_NOT_FOUND`。

### POST /api/v1/instances/{id}/actions

需要登录 + CSRF。请求：

`{"action":"start"}`

`action` 只能是 `start`、`stop`、`restart`。成功 202 `{"taskId":"task_...","status":"queued"}`，实际执行通过任务引擎与 compose 执行器完成。已卸载实例返回 409 `E_TASK_STATE_CONFLICT`；不存在 404 `E_INSTANCE_NOT_FOUND`；参数非法 400 `E_INVALID_REQUEST`。

## 13A. 备份 API

备份保存在备份目录（`settings.panel.backupDir`）下：`<backupDir>/<instanceId>/<backupId>/{data.tar.gz,manifest.json}`。
一份备份包含应用配置（`compose`：compose 项目目录）和应用模板 `backup.paths` 声明的数据目录（`mount:<role>`）。
没有声明数据目录的应用（例如自定义应用）只备份应用配置。manifest 记录每个文件和整个归档的 sha256。

`reason` 取值：`update`（更新前自动）、`manual`（立即备份）、`scheduled`（定时）、`pre-restore`（恢复前的安全备份）。
每次备份完成后按 `settings.backup.retentionCount` 删除该应用最旧的备份。

### GET /api/v1/backups

```json
{
  "totalSize": 12345678,
  "instances": [
    {
      "instanceId": "inst_xxx", "name": "qBittorrent", "appId": "qbittorrent", "templateVersion": "4.6.7",
      "status": "running", "source": "builtin",
      "scope": [{ "name": "compose", "hostPath": "/var/lib/1nas-tools/compose/inst_xxx" }, { "name": "mount:config", "hostPath": "/vol1/appdata/qbittorrent/config" }],
      "backups": [{ "id": "20261203-161000-a1b2c3", "reason": "manual", "appVersion": "4.6.7", "createdAt": "2026-12-03T08:10:00Z", "sources": [], "fileCount": 12, "archiveSize": 4300000 }],
      "totalSize": 4300000
    }
  ]
}
```

已卸载且没有备份的实例不出现；已卸载但仍有备份的实例 `scope` 为空。`scopeError` 说明无法计算备份内容的原因（例如挂载目录不可访问）。

### POST /api/v1/instances/{id}/backups

请求体可省略，或 `{"stopApp": false}`。202 `{taskId, status}`，任务类型 `instance_backup`，步骤：

1. `validate`：计算备份内容；
2. `backup`：`stopApp` 为 true 且应用运行中时先 `compose down`，再打包；
3. `apply`：如果暂停过应用，`compose up` 并等待健康检查（打包失败也会重新启动）；
4. `finalize`：按保留份数清理旧备份。

实例已卸载返回 409。

### POST /api/v1/instances/{id}/backups/{backupId}/restore

202 `{taskId, status}`，任务类型 `instance_restore`。**只恢复数据目录（`mount:*`），应用配置（端口、挂载、版本）保持当前值。**
数据目录优先恢复到该角色当前的挂载路径，角色已不存在时恢复到备份记录的路径。步骤：

1. `validate`：校验归档和每个文件的 sha256，损坏时以 `E_BACKUP_CORRUPTED` 失败，不停止应用；
2. `backup`：停止运行中的应用，把当前数据备份为一份 `pre-restore` 备份；
3. `apply`：解压到目标目录旁，全部成功后才替换；失败时当前数据不变（`E_RESTORE`）；
4. `health`：应用原本在运行时重新启动并等待健康检查；
5. `finalize`：记录审计。

只含应用配置的备份、已卸载的实例返回 409；备份不存在返回 404 `E_BACKUP_NOT_FOUND`。

### DELETE /api/v1/instances/{id}/backups/{backupId}

200 `{"deleted": true, "id": "..."}`。该实例有进行中的任务时返回 409，备份不存在返回 404。

### GET /api/v1/instances/{id}/backups/{backupId}/download

返回 `data.tar.gz`（`Content-Type: application/gzip`，`Content-Disposition: attachment; filename="<appId>-<backupId>.tar.gz"`），
响应头 `X-Backup-Sha256` 为归档的 sha256。支持 Range。

### 定时备份（PATCH /api/v1/settings）

```json
{ "backup": { "schedule": "weekly", "scheduleTime": "03:30", "scheduleWeekday": 6 } }
```

- `schedule`：`off`（默认）/ `daily` / `weekly`；`scheduleTime`：`HH:MM`，面板本地时间；`scheduleWeekday`：0（周日）到 6（周六）。
- 面板每分钟检查一次：到达时间点后为每个已安装的应用排一个 `scheduled` 备份任务（暂停应用后备份）。
- 面板停机错过的时间点在启动后补跑一次；刚开启定时备份时不会立即执行。

## 14. 面板更新 API（软件更新）

覆盖「检查更新」「立即更新」「自动更新」与更新记录。全部接口需要登录，写操作需要 CSRF，响应都带 `Cache-Control: no-store`。更新状态保存在 `<Data_Dir>/updates/current.json`，结束的记录追加到 `history.json`（最多 50 条，界面展示最近 10 条）。更新过程中会重启面板，前端应轮询 `GET /api/v1/system/update` 并在连接失败时视为重启中。

### GET /api/v1/system/update

返回最近一次检查的缓存结果（`POST …/check` 触发）并附带当前部署方式与「立即更新」判定：

```json
{
  "currentVersion": "0.2.0",
  "development": false,
  "available": true,
  "latest": {
    "version": "0.9.0",
    "publishedAt": "2026-12-01T00:00:00Z",
    "notesUrl": "https://github.com/itecho23/1nas-tools/releases/tag/v0.9.0",
    "image": "ghcr.io/itecho23/1nas-tools:0.9.0",
    "upgradeCommand": "docker compose pull && docker compose up -d",
    "upgradeCommands": { "docker": "…", "native": "…" },
    "assets": { "linux_arm64": { "name": "1nas-tools_linux_arm64.tar.gz", "url": "https://…", "sha256": "…", "size": 123 } },
    "checksums": { "url": "https://…/SHA256SUMS", "signatureUrl": "https://…/SHA256SUMS.sig" },
    "prerelease": false
  },
  "enabled": true,
  "checking": false,
  "lastCheckAt": "2026-12-01T01:46:43Z",
  "attempts": [],
  "installMode": "native",
  "upgradeCommand": "curl -fsSL https://…/install.sh | sudo sh -s -- update",
  "canApply": true,
  "applyBlockedReason": "",
  "majorChange": false,
  "autoUpdate": {
    "enabled": true,
    "action": "skip",
    "reason": "outside_window",
    "target": "0.9.0",
    "nextWindowAt": "2026-12-02T03:00:00+08:00"
  },
  "current": {
    "id": "6f1c…",
    "mode": "native",
    "trigger": "manual",
    "from": "0.2.0",
    "to": "0.9.0",
    "phase": "downloading",
    "method": "native",
    "startedAt": "2026-12-01T01:47:00Z",
    "heartbeatAt": "2026-12-01T01:47:05Z",
    "asset": { "name": "…", "url": "https://…", "sha256": "…", "size": 123 },
    "checksums": { "url": "https://…", "signatureUrl": "https://…" }
  }
}
```

- `canApply=false` 时 `applyBlockedReason` 给出原因（已是最新、开发构建、缺少安装包或镜像、面板不是由 systemd 托管、无法识别容器、更新正在进行等）。
- `current` 仅在存在进行中或刚结束的 `current.json` 时出现；`phase` 取值：`starting`、`downloading`、`verifying`、`pulling`、`installing`、`restarting`、`recreating`、`health`、`rolling_back`、`succeeded`、`rolled_back`、`failed`。
- `autoUpdate` 的 `reason` 取值：`disabled`、`outside_window`、`no_update`、`prerelease`、`major_change`、`paused_after_failure`、`unavailable`、`in_progress`。

### POST /api/v1/system/update/check

立即检查新版本，成功 200 返回与 GET 相同的 `PanelStatus`。所有源失败或签名错误返回 502 `E_UPDATE_CHECK`，`details.status` 为保留的上次结果。

### POST /api/v1/system/update/apply（立即更新）

请求只能携带最近一次检查得到的版本，Helper 的下载地址与摘要全部来自已验签的 `panel/latest.json`：

```json
{ "version": "0.9.0" }
```

`version` 必须与最近一次检查的 `latest.version` 一致（semver 相等）。成功返回 202：

```json
{
  "updateId": "6f1c…",
  "state": {
    "id": "6f1c…",
    "mode": "native",
    "trigger": "manual",
    "from": "0.2.0",
    "to": "0.9.0",
    "phase": "starting",
    "startedAt": "2026-12-01T01:47:00Z",
    "heartbeatAt": "2026-12-01T01:47:00Z",
    "asset": { "name": "…", "url": "https://…", "sha256": "…", "size": 123 },
    "checksums": { "url": "https://…", "signatureUrl": "https://…" }
  }
}
```

错误：

| HTTP | code | 条件 | details |
| --- | --- | --- | --- |
| 400 | `E_INVALID_REQUEST` | `version` 缺失或不是合法 semver | `{"field":"version"}` |
| 409 | `E_UPDATE_VERSION_MISMATCH` | `version` 与最近一次检查不一致 | `{"latest":"…"}` |
| 409 | `E_UPDATE_IN_PROGRESS` | 已有更新进行中（同一时刻只允许一次） | `{"state":UpdateState}` |
| 409 | `E_UPDATE_UNAVAILABLE` | `canApply=false` | `{"reason":"…"}` |
| 500 | `E_UPDATE_START` | 写 `current.json`、`systemd-run` 或创建 Helper 容器失败 | `{"error":"…"}`，历史中记为 `failed` |

成功表示 Helper 已启动并写入了 `current.json(phase=starting)`；最终结果由重启后的新进程在启动时对账写入历史（旧版本回滚恢复后同样执行），审计事件为 `system.update`。启动请求本身审计为 `system.update.apply`。

### GET /api/v1/system/update/history

`?limit=` 取 1–50，默认 10，按 `startedAt` 倒序：

```json
{
  "records": [
    {
      "id": "6f1c…",
      "mode": "native",
      "trigger": "auto",
      "from": "0.2.0",
      "to": "0.9.0",
      "result": "succeeded",
      "error": "",
      "startedAt": "2026-12-01T01:47:00Z",
      "finishedAt": "2026-12-01T01:49:30Z",
      "seenAt": "2026-12-01T08:00:00Z"
    }
  ]
}
```

`result` 为 `succeeded`、`rolled_back`、`failed`；`trigger` 为 `manual` 或 `auto`；`seenAt` 仅自动更新记录在管理员查看后出现。`limit` 非 1–50 的整数返回 400 `E_INVALID_REQUEST`。

### POST /api/v1/system/update/history/seen

```json
{ "ids": ["6f1c…"] }
```

把对应记录标记为已查看，成功 204 无响应体；`ids` 为空或全为空白返回 400 `E_INVALID_REQUEST`。

### PATCH /api/v1/settings（自动更新）

```json
{ "updates": { "autoUpdate": { "enabled": true, "windowStart": "03:00", "windowEnd": "05:00" } } }
```

`windowStart` / `windowEnd` 为 `HH:MM`，`windowEnd` 早于 `windowStart` 表示跨午夜。当前部署无法自动更新时（Docker 无法识别面板容器、直接安装不由 systemd 托管）开启返回 409 `E_AUTO_UPDATE_UNAVAILABLE`；格式错误返回 400 `E_INVALID_REQUEST`（`details.field` 指向具体字段）。设置写入审计 `settings.update`。自动更新由后台调度器在维护时段内以 `trigger=auto` 调用与 `POST …/apply` 相同的入口，不会在发布预发布版本、Major_Version_Change 或该版本上次自动更新失败时触发。

## 15. 静态首页与兜底

- 设置 `PANEL_WEB_DIR` 时：存在的文件直接返回（`/assets/*` 长缓存 immutable，`index.html` no-store），
  无扩展名的路径返回 `index.html`（前端路由），带扩展名的缺失文件 404。
- 未设置时使用内嵌前端；构建时没有内嵌前端则只提供 API，非 /api 路径返回 JSON 404。
- `/api/*` 未匹配路径：404 `E_NOT_FOUND` JSON envelope。

远程目录、面板更新与应用更新的完整流程见 [release.md](release.md)。签名状态：内置目录为
`{"status":"builtin","verified":false}`，远程目录为 `{"status":"signed","verified":true,"keyId":"…","signedAt":"…"}`。

## 16. 版本与兼容策略

- URL 前缀 `/api/v1` 表示接口大版本；破坏性变更必须升级前缀。
- 新增字段属于兼容变更；客户端必须忽略未知字段。
- 错误码是稳定契约；message 文案可能调整。
- 新增 endpoint 时必须补：handler 测试、本文件、`docs/dev/architecture.md` 中的数据流说明。

## 镜像加速（Docker Hub 回退）

部署与更新应用时 `compose pull` 经过镜像加速回退：

1. 面板启动时并发检测 Docker Hub 与候选镜像的 `/v2/`（200/401/3xx 视为可用），按延迟排序，结果缓存 10 分钟。
2. Docker Hub 可达：先正常 `compose pull`；只有网络类错误（超时、连接重置、429 等）才改走镜像。镜像名写错这类错误照常返回。
3. Docker Hub 不可达：Docker Hub 上的镜像直接从镜像拉取：`docker pull <镜像>/<repo>:<tag>` → `docker tag` 回原名 → 删除镜像标签，`compose up` 使用本地镜像。某个镜像失败就降级并换下一个。ghcr.io、quay.io 等其他仓库直接拉取。
4. 候选列表内置 xiaoya-alist 维护的镜像加上腾讯云、DaoCloud（`internal/mirror` 的 `DefaultHosts`），可用环境变量 `PANEL_REGISTRY_MIRRORS`（逗号或空格分隔）替换。
