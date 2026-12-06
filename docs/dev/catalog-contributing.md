# 应用商城投稿指南

应用商城的内容就是仓库里的 `catalog/` 目录。新增或修改应用走普通的 Pull Request：
CI 自动校验，维护者审核合并后，发布工作流会签名并发布新目录，用户的面板在几小时内自动拉取，不需要等面板发版。

## 流程

```mermaid
flowchart LR
  A[改 catalog/apps/<id>] --> B[本地 catalogctl validate]
  B --> C[提交 PR]
  C --> D[CI：结构 / 渲染 / 图标 / 版本号 / 镜像架构]
  D --> E[维护者审核合并]
  E --> F[catalog-publish：打包 + Ed25519 签名 → GitHub Pages]
  F --> G[面板定时拉取、验签、热替换]
```

## 一个应用包

```
catalog/apps/<id>/
├── app.yaml           # 元数据、端口、挂载、环境变量、健康检查、风险
├── compose.yaml.tmpl  # Compose 模板，只能使用白名单变量
└── icon.svg           # 项目官方图标
```

字段说明和模板变量白名单见 [catalog/README.md](../../catalog/README.md)。可以从相近的应用复制一份再改。

## 规则

1. **`id` 与目录名一致**，小写字母、数字和横线。
2. **镜像固定版本**：`name:tag` 或 `name@sha256:...`，禁止 `latest` 和省略 tag。
3. **架构要真实**：`arch` 里声明的每个架构，镜像都必须发布了对应的 `linux/<arch>` 版本，CI 会去镜像仓库核对。
4. **改动必须递增 `version`**：只要 `app.yaml`、模板或图标有任何改动，`version` 就必须变，否则已安装的用户收不到更新。
   - 升级上游版本：改成新的上游版本号，例如 `4.6.7` → `5.0.2`，同时改模板里的镜像 tag。
   - 只修模板或元数据：在上游版本后加修订号，例如 `4.6.7` → `4.6.7-r1` → `4.6.7-r2`。
5. **端口使用 `${PORT:<name>}`**，不能写死宿主端口；主 service 的容器名必须是 `${INSTANCE_NAME}`，多容器模板的辅助 service（如数据库、缓存、worker）容器名必须是 `${INSTANCE_NAME}-<后缀>`。
6. **声明风险**：特权模式、宿主网络、设备直通、`cap_add`、挂载 Docker socket 都要写进 `risks`，用户部署前会看到并确认。
7. **图标**：使用项目官方图标，不要自己重绘；SVG 不能含脚本、事件属性或外部引用。来源与许可写进 `catalog/README.md` 的图标表。
8. **删除应用要谨慎**：已安装的实例会继续运行，但不会再收到更新。PR 说明里写清原因。

## 本地校验

```bash
go run ./cmd/catalogctl validate                          # 结构、渲染、图标
git worktree add /tmp/base origin/main                     # 取一份基准目录
go run ./cmd/catalogctl validate --base /tmp/base/catalog  # 加上版本号递增检查
go run ./cmd/catalogctl validate --base /tmp/base/catalog --check-images --changed-only  # 需要 docker buildx
```

## 镜像版本自动升级

仓库启用了 Renovate（`renovate.json`），它只会改 `catalog/apps/*/compose.yaml.tmpl` 里的镜像 tag 并开 PR。
这类 PR 需要人工同步修改 `app.yaml` 的 `version`，CI 不通过就说明忘了改。
