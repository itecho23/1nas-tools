<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logo-dark.png">
    <img src="docs/brand/logo-light.png" alt="1NAS-TOOLS" width="310">
  </picture>
</p>

<p align="center">家庭 NAS、小主机与软路由上的 Docker 应用桌面。<br>源码公开，非商业许可。</p>

---

1NAS-TOOLS 是一个运行在你自己机器上的管理面板：在 macOS 风格的桌面里浏览应用商城、一键部署 Docker Compose 应用、
管理容器、浏览文件和配置备份策略。所有数据保存在本机，不依赖任何云服务。

## 功能

- **应用商城**：内置 198 个精选应用（Jellyfin、qBittorrent、Home Assistant、Vaultwarden、Immich、Nextcloud 等），部署前检查主机兼容性、端口冲突和权限风险。
  商城目录独立于面板发布，经 Ed25519 签名后由面板自动拉取更新；也支持**不部署面板直接运行单个 Docker 应用**。
- **自定义应用**：用表单或 Compose 描述自己的容器，走与内置应用相同的校验和部署流程。
- **我的应用**：启动、停止、重启、卸载，修改端口、挂载目录和环境变量。
- **文件**：浏览挂载目录，上传、下载、重命名、移动和废纸篓。
- **系统**：主机状态、诊断、设置与版本检测。

## 安装

三种方式任选其一。每种方式末尾的首次访问步骤相同。

### 下载 Release 直接运行

1. 在 [Releases](https://github.com/itecho23/1nas-tools/releases) 下载对应架构的压缩包：`1nas-tools_<版本>_linux_amd64.tar.gz`（x86_64）或 `1nas-tools_<版本>_linux_arm64.tar.gz`（ARM64）。
2. 解压并运行（需要能访问 `/var/run/docker.sock` 的用户，通常是 root 或 docker 组）：

   ```bash
   tar -xzf 1nas-tools_<版本>_linux_amd64.tar.gz
   cd 1nas-tools_<版本>_linux_amd64
   ./1nas-tools
   ```

   前端和应用目录已内嵌在二进制中，无需额外的 `web/dist` 或应用目录文件。默认数据目录为当前目录下的 `./data`。
3. 可选：交给 systemd 托管。压缩包内的 `1nas-tools.service` 已填入默认路径 `/opt/1nas-tools` 与 `/var/lib/1nas-tools`：

   ```bash
   sudo install -d -m 0755 /opt/1nas-tools/bin
   sudo install -m 0755 1nas-tools /opt/1nas-tools/bin/1nas-tools
   sudo install -d -m 0750 /var/lib/1nas-tools
   sudo install -m 0644 1nas-tools.service /etc/systemd/system/1nas-tools.service
   sudo systemctl daemon-reload
   sudo systemctl enable --now 1nas-tools
   journalctl -u 1nas-tools -f
   ```
4. 可选快捷方式：安装脚本自动完成下载、`SHA256SUMS` 与 `SHA256SUMS.sig` 校验、安装到默认目录并配置 systemd：

   ```bash
   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- install
   ```
5. 首次访问：浏览器打开 `http://<主机IP>:9080/`，按设置助理创建管理员账户。面板没有默认用户名和密码。
6. 更新与卸载：

   ```bash
   # 设置 › 软件更新 › 检查更新；满足条件时可直接「立即更新」
   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- update
   curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- uninstall
   ```

   `uninstall` 保留配置目录与数据目录，加 `--purge` 才会删除（需输入 `yes` 确认），`--purge --yes` 跳过确认。

### 源码编译

1. 克隆仓库：

   ```bash
   git clone https://github.com/itecho23/1nas-tools.git
   cd 1nas-tools
   ```

2. 准备工具链：Go 版本与 `go.mod` 一致（当前 `go 1.26.5`），Node.js 22，pnpm 版本与 `web/package.json` 的 `packageManager` 一致（当前 `pnpm@10.33.0`）。
3. 构建前端与二进制：

   ```bash
   cd web && pnpm install && pnpm build && cd ..
   ./build.sh            # 或 make release
   ```

   `./build.sh` 默认同时编译 `linux/amd64` 与 `linux/arm64`，产物写入 `release/`：`1nas-tools_linux_amd64`、`1nas-tools_linux_arm64` 与覆盖全部产物的 `SHA256SUMS`。加 `--archive` 另生成 Release 压缩包（需要 GNU tar，macOS 上为 `gtar`）；`--arch` 可重复指定架构，`--skip-web` 复用已有 `web/dist`，`--out` 改变输出目录。
4. 在目标 Linux 主机上运行对应架构的二进制（构建产物为 `GOOS=linux`）：

   ```bash
   ./release/1nas-tools_linux_amd64
   ```
5. 首次访问：浏览器打开 `http://<主机IP>:9080/`，按设置助理创建管理员账户。面板没有默认用户名和密码。
6. 更新与卸载：`git pull` 后重复上面的构建步骤；卸载时停止进程并删除程序文件即可（数据目录 `./data` 按需保留）。

可用环境变量覆盖默认值：

| 变量 | 含义 | 默认值 |
| --- | --- | --- |
| `PANEL_DATA_DIR` | 数据目录（数据库、应用配置、备份） | 直接运行为 `./data`，Docker 为 `/data`；Docker 下必须是绝对路径 |
| `PANEL_PORT` | 监听端口 | `9080` |
| `PANEL_BIND_ADDR` | 监听地址 | `0.0.0.0` |
| `PANEL_CONFIG` | YAML 配置文件路径 | 未设置时尝试 `./config.yaml` 与 `/data/config.yaml` |

### Docker

1. 下载部署文件并配置数据目录：

   ```bash
   mkdir -p 1nas-tools && cd 1nas-tools
   curl -fsSLO https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/docker-compose.yml
   curl -fsSLO https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/.env.example
   cp .env.example .env
   # 编辑 .env，把 DATA_DIR 设为绝对路径，例如 /srv/1nas-tools
   docker compose up -d
   ```

   `deploy/docker-compose.yml` 与 `deploy/.env.example` 就是下面片段的可下载形式。需要 Docker Engine 20.10+ 与 Docker Compose v2。
2. 或把下面片段保存为 `docker-compose.yml`，与 `.env` 一起使用（`DATA_DIR` 必须是绝对路径，会以相同路径挂载进容器）：

   ```yaml
   services:
     panel:
       image: echo2341/1nas-tools:latest
       container_name: 1nas-tools
       restart: unless-stopped
       ports:
         - "9080:9080"
       volumes:
         - /var/run/docker.sock:/var/run/docker.sock
         - /:/host:ro
         - ${DATA_DIR}:${DATA_DIR}
       environment:
         PANEL_DATA_DIR: ${DATA_DIR}
         TZ: Asia/Shanghai
       security_opt:
         - no-new-privileges:true
   ```

   官方 `docker-compose.yml` 的端口行是 `${PANEL_BIND_IP:-0.0.0.0}:${PANEL_PORT:-9080}:9080`，可用 `.env` 中的 `PANEL_BIND_IP`、`PANEL_PORT` 控制监听地址与宿主机端口。
3. 启动：`docker compose up -d`。镜像发布在 Docker Hub：`echo2341/1nas-tools`，同时同步到 `ghcr.io/itecho23/1nas-tools`。
4. 首次访问：浏览器打开 `http://<主机IP>:9080/`，按设置助理创建管理员账户。面板没有默认用户名和密码。
5. 更新与卸载：

   ```bash
   docker compose pull && docker compose up -d   # 或在「设置 › 软件更新」中更新
   docker compose down                            # 卸载；数据目录 DATA_DIR 需手动删除
   ```

### 不部署面板，直接安装单个 Docker 应用

如果你只想快速安装目录里的某一个 Docker 应用、**不想安装或常驻运行 1NAS-TOOLS 面板**，可以直接使用内置的无守护 CLI 模式或一键脚本：

- **一键脚本（自动校验 Ed25519 签名与摘要，不建数据库、不装 systemd、运行完自动清理）**：

  ```bash
  # 搜索应用目录
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- list --search jellyfin

  # 查看应用端口、挂载与环境变量说明
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- info jellyfin

  # 仅导出标准 compose.yaml 与 .env（不启动容器）
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- render jellyfin --dir ./jellyfin

  # 直接独立安装并启动单个应用（支持端口自动顺延、强密钥自动生成与国内镜像加速）
  curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- up jellyfin --dir /srv/jellyfin --port web=8096
  ```

  加上 `--cache` 可将校验通过的组件缓存到 `~/.cache/1nas-tools/bin` 方便下次秒启；后续直接用原生 `docker compose -f <目录>/compose.yaml ps / logs / down` 即可日常管理，完全不依赖 1NAS-TOOLS。

- **直接使用已有二进制**：

  ```bash
  1nas-tools app list [--category media] [--search jellyfin]
  1nas-tools app info <应用ID>
  1nas-tools app render <应用ID> [--dir ./app] [--port web=8096] [--mount media=/mnt/media] [--env TZ=Asia/Shanghai]
  1nas-tools app up <应用ID> [--dir ./app] [-y]
  1nas-tools app down ./app [--remove-files]
  ```

### 检查更新与自动更新

- **检查更新**：默认开启，启动约 2 分钟后首次检查，之后每 6 小时检查一次；也可在「设置 › 软件更新」手动触发。面板只使用通过 Ed25519 签名校验的发布信息，镜像地址或镜像站无法替换内容。
- **立即更新**：在「设置 › 软件更新」中下载、校验签名与摘要、替换并重启面板，60 秒内 `healthz` 未通过时自动回滚。面板重启约 1 分钟，已部署的应用容器不会停止。直接安装需要由 systemd 托管；Docker 安装需要面板能识别自身容器。
- **自动更新**：默认关闭，默认维护时段为 `03:00`–`05:00`。只在维护时段内触发，每个维护时段最多一次；只安装正式版，不会更新到预发布版；主版本变化（主版本为 0 时指次版本变化）需要手动点击「立即更新」确认；某次自动更新失败后，同一目标版本会暂停，直到手动尝试一次。自动更新与「立即更新」的环境条件相同。

### 监听地址

默认监听 `0.0.0.0`，即所有网卡，同一局域网内的其他设备可以访问 `http://<主机IP>:9080/`。只允许本机访问时：

- 直接安装 / 源码编译：设置 `PANEL_BIND_ADDR=127.0.0.1`（`panel.env` 或环境变量），或安装时执行 `install --bind 127.0.0.1`。
- Docker：在 `.env` 中设置 `PANEL_BIND_IP=127.0.0.1`。

### 目录与数据

安装脚本默认使用以下路径，可用 `--prefix`、`--data-dir` 修改；Docker 安装通过 `.env` 的 `DATA_DIR` 指定数据目录。实际路径可在「设置 › 关于本机」查看。

| 目录 | 默认路径 |
| --- | --- |
| Install_Dir（程序） | `/opt/1nas-tools` |
| Config_Dir（配置） | `/etc/1nas-tools`（`panel.env`、`install.conf`） |
| Data_Dir（数据） | `/var/lib/1nas-tools`（Docker 由 `.env` 的 `DATA_DIR` 决定） |

Data_Dir 内的固定布局：

| 路径 | 内容 |
| --- | --- |
| `panel.db` | SQLite 数据库 |
| `secret.key` | 实例密钥 |
| `catalog/remote`、`catalog/builtin` | 远程与内置应用目录 |
| `compose/<实例ID>/` | 每个应用实例的 Compose 项目 |
| `tasks/` | 任务日志 |
| `backups/` | 备份 |
| `appdata/` | 应用数据目录 |
| `updates/` | 更新状态与历史 |

### 迁移部署方式

安装脚本可在 Docker 安装与直接安装之间迁移，迁移期间应用容器保持运行：

```bash
# Docker → 直接安装
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --to native
# 直接安装 → Docker（--compose-dir 必填，绝对路径）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --to docker --compose-dir /srv/1nas-tools
# 迁移成功后如需回退或删除源部署
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --rollback
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --cleanup
```

`migrate` 还支持 `--data-dir`（目标数据目录）、`--image`（迁移到 Docker 时使用的镜像）、`--version` 与 `--mirror`。

### 支持的宿主机

Supported_Host 需同时满足：Linux 内核；架构为 `amd64` 或 `arm64`；Init_System 为 systemd；已安装 Docker Engine 20.10 及以上与 Docker Compose v2。

iStoreOS、OpenWrt 等非 systemd 系统暂不支持 `install.sh` 直接安装与 systemd 托管，可以使用上面的 Docker 方式。

## 开发

```bash
make test          # Go 单元测试
make build         # 构建 bin/1nas-tools
make web-build     # 构建前端 web/dist
```

- 架构与接口：[docs/dev/architecture.md](docs/dev/architecture.md)、[docs/dev/api.md](docs/dev/api.md)
- 发版流程：[docs/dev/release.md](docs/dev/release.md)
- 给应用商城投稿：[docs/dev/catalog-contributing.md](docs/dev/catalog-contributing.md)
- 参与贡献：[CONTRIBUTING.md](CONTRIBUTING.md)；安全问题：[SECURITY.md](SECURITY.md)

## 许可

1NAS-TOOLS 以 [PolyForm Noncommercial License 1.0.0](LICENSE) 授权：允许个人和非商业组织使用、修改与再分发，
**禁止任何商业用途，包括出售本软件或基于它提供收费服务**。它不是 OSI 定义的开源许可证。

商城里的应用图标、应用镜像等第三方内容沿用各自的许可，见 [NOTICE](NOTICE) 与 [catalog/README.md](catalog/README.md)。
