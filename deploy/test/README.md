# Docker Test Environment

所有开发、构建、集成测试和 E2E 都在 Docker 内运行；不修改本地电脑的文件。

## 原则

- 不挂载 /Users、/Volumes、$HOME、宿主机系统目录、Docker data-root。
- 不使用宿主 Docker socket；Docker API 集成测试使用 compose 内的 dind 服务。
- 测试数据只放在命名卷：panel-test-appdata、panel-test-backups、panel-test-media。
- 文件管理测试只在命名卷内创建/删除文件，测试结束后删除测试卷。
- 前端 E2E 使用 Playwright 容器访问 panel-test，浏览器也在容器内。

## 服务

| 服务 | 用途 | 说明 |
| --- | --- | --- |
| panel-test | 被测管理器容器 | 镜像 runtime stage，监听容器内 9080，映射到 127.0.0.1:19080；healthcheck 使用 /readyz（DB Ping + 数据目录可写） |
| dind | 隔离的 Docker daemon | privileged 仅用于 dind 自身，通过 compose 网络 tcp://dind:2375 访问 |
| test-runner | Go 单元/接口测试容器 | 基于 Dockerfile 的 test stage，设置 PANEL_TEST_BASE_URL，内置 /healthz、/readyz、setup status 冒烟 |
| playwright | 前端 E2E（后续迭代） | 容器内浏览器访问 panel-test |

所有持久数据都在命名卷内：

- panel-test-appdata → /data
- panel-test-backups → /backups
- panel-test-media → /media
- dind-data → dind 的 /var/lib/docker

## 常用命令

    # 校验 compose 文件展开结果（CI 同样执行）
    make compose-config
    # 等价于 docker compose -f deploy/test/compose.yaml config --quiet

    # 构建并启动 dind + panel-test，然后从容器内探测 healthz/readyz/setup status
    make compose-smoke

    # 构建并在 test-runner 中运行全部 Go 测试，结束后清理容器与命名卷
    make compose-integration

    # 只启动服务，便于手工调试
    docker compose -f deploy/test/compose.yaml up -d --build dind panel-test

    # 在已启动环境中运行测试
    docker compose -f deploy/test/compose.yaml run --rm test-runner

    # 清理测试容器和命名卷（不会执行宿主 docker system prune）
    make compose-down

## 生产 runtime 镜像冒烟

runtime 镜像内置应用目录（`/app/catalog`，8 个应用）以及 `docker` CLI 和 `docker compose` 插件，
不连接任何 Docker daemon 即可验证 CLI/插件版本：

    # 受限网络可追加镜像源参数；官方网络可省略
    docker build \
      --build-arg GOPROXY=https://goproxy.cn,direct \
      --build-arg ALPINE_MIRROR=mirrors.aliyun.com \
      -t app-panel:test .

    # docker CLI + compose 插件（仅版本探测，不连接 daemon）
    docker run --rm --entrypoint docker app-panel:test version
    docker run --rm --entrypoint docker app-panel:test compose version

    # 启动后检查 healthz/readyz，再走 setup → login → catalog
    docker run -d --name panel-prod-check -p 127.0.0.1:19081:9080 app-panel:test
    curl -fsS http://127.0.0.1:19081/healthz
    curl -fsS http://127.0.0.1:19081/readyz
    # POST /api/v1/setup、POST /api/v1/auth/login 后
    # GET /api/v1/catalog/apps 应返回 count=8（catalogVersion=2026.11.1）

    docker rm -f panel-prod-check

## 健康检查语义

- `GET /healthz`：liveness，进程能响应即 200；数据库异常时 payload 中 `status=degraded`，但 HTTP 仍为 200，避免编排器无谓重启。
- `GET /readyz`：readiness，检查 SQLite Ping 与数据目录可写；全部通过返回 200，任一失败返回 503 并给出 `checks.database` / `checks.dataDir` 明细。
- compose 的 panel-test healthcheck 使用 `/readyz`，测试 runner 只有在面板真正可服务后才会启动。

## 只在 Docker 内跑单元测试

    docker build --target test -t app-panel:test .
    docker run --rm app-panel:test go test ./... -count=1

Dockerfile 的 test stage 已包含模块缓存和源码；不会读取宿主 GOPATH，也不需要宿主机安装 Go。

## CI

`.github/workflows/ci.yml` 在 GitHub Actions 中执行：

- gofmt check、go vet、go test -race、go build ./cmd/panel
- `docker compose -f deploy/test/compose.yaml config --quiet`
- casaos-demo 前端 build（pnpm 官方 action + setup-node）

CI 不引用任何宿主绝对路径；所有测试都在 runner/容器内完成。

## 安全约束

- 不挂载宿主 Docker socket；dind 只暴露在测试 compose 网络中。
- 不 bind mount 任何宿主目录；文件相关测试只能操作命名卷。
- 测试结束使用 down -v 清理命名卷；不要执行宿主 docker system prune。
- 不连接真实 NAS 或生产 Docker daemon。

## 故障排查

- dind 不健康：确认 Docker 29 可用且可以运行 privileged 容器；查看 docker compose logs dind。
- panel-test 退出：查看 docker compose logs panel-test，常见原因是 /data 数据卷不可写。
- readyz 返回 503：查看响应中的 checks.database / checks.dataDir 字段，分别对应 SQLite 与数据卷。
- test-runner 连接失败：确认 panel-test 已 healthy，且 PANEL_TEST_BASE_URL=http://panel-test:9080。
