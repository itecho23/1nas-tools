# 发布与更新

1NAS-TOOLS 有三条互相独立的发布线：

| 内容 | 触发 | 产物 | 用户侧 |
| --- | --- | --- | --- |
| 面板 | 推送到 `main`（自动打下一个补丁版本标签），或手动推送 `vX.Y.Z` 标签 | Docker Hub + GHCR 多架构镜像、GitHub Release（含 Release_Archive、`SHA256SUMS`、`SHA256SUMS.sig`、`install.sh`、`docker-compose.yml`、`.env.example`）、签名的 `panel/latest.json` | 「设置 › 软件更新」提示新版本，可直接更新或复制升级命令 |
| 应用目录 | `catalog/` 合并到 `main` | 签名的 `catalog/stable/index.json` + 压缩包（gh-pages） | 面板定时拉取、验签后热替换，无需升级面板 |
| 已安装应用 | 目录里某个应用的 `version` 变了 | — | 「我的应用」显示更新，备份后更新，失败自动回滚 |

```mermaid
flowchart LR
  PR[应用 PR] --> CI[ci.yml: catalogctl validate]
  CI -->|合并 main| PUB[catalog-publish.yml]
  PUB --> PAGES[gh-pages]
  MAIN[推送 main] --> AUTO[auto-release.yml: 打 vX.Y.Z+1 标签]
  AUTO --> REL[release.yml]
  TAG[手动 v* 标签] --> REL
  REL --> HUB[Docker Hub / GHCR]
  REL --> PAGES
  PAGES -->|GitHub Pages / jsDelivr / 镜像| PANEL[面板]
```

## 一次性配置

1. **生成目录签名密钥**（在可信的电脑上执行一次）：

   ```bash
   go run ./cmd/catalogctl keygen --id 1nas-2026 --private-out /tmp/catalog-key.txt
   ```

   - 公钥写入 `internal/catalog/signing/keys/1nas-2026.pub`，**提交到仓库**（它会编译进面板）。
   - 把 `/tmp/catalog-key.txt` 的内容存为仓库 Secret `CATALOG_SIGNING_KEY`，然后删除该文件。
   - 没有公钥的面板会拒绝所有远程目录与版本信息，只用内置目录。

2. **仓库设置 › Secrets and variables › Actions**：

   | 名称 | 类型 | 内容 |
   | --- | --- | --- |
   | `DOCKERHUB_NAMESPACE` | Variable | Docker Hub 用户名或组织名，镜像为 `<命名空间>/1nas-tools` |
   | `DOCKERHUB_USERNAME` | Secret | Docker Hub 登录名 |
   | `DOCKERHUB_TOKEN` | Secret | Docker Hub Access Token（Account Settings › Personal access tokens） |
   | `CATALOG_SIGNING_KEY` | Secret | 上一步生成的私钥 |
   | `CATALOG_MIN_PANEL_VERSION` | Variable（可选） | 新目录要求的最低面板版本，目录用到新字段时再设 |

   建议把签名 Secret 放进名为 `catalog-signing` 的 Environment，并限制只有 `main` 分支和 `v*` 标签可用。

3. **GitHub Pages**：Settings › Pages › Source 选择 `gh-pages` 分支根目录。第一次发布目录时工作流会自动创建该分支。

4. 仓库为 `itecho23/1nas-tools`，Docker Hub 镜像为 `echo2341/1nas-tools`（仓库变量 `DOCKERHUB_NAMESPACE` 未设置时默认 `echo2341`）。

## 发布面板

**自动发布（默认）**：每次推送到 `main`，`auto-release.yml` 会：

1. 找到最新的正式版本标签 `vX.Y.Z`，打下一个补丁版本 `vX.Y.(Z+1)`（还没有任何标签时用 `cmd/panel/main.go` 里 `version` 的数字部分，即 `v0.1.0`）；
2. 用 `workflow_call` 调用 `release.yml` 编译并发布这个版本（`GITHUB_TOKEN` 推送的标签不会再触发 tag 事件，所以直接调用）。

以下推送不发布：只改了 `docs/**`、`.kiro/**`、`*.md`、`LICENSE`、`NOTICE`；或提交信息含 `[skip release]`。

**发布次版本 / 主版本**：手动推送标签，之后的自动版本从它继续递增：

```bash
git tag v0.2.0 && git push origin v0.2.0
```

也可以在 Actions › Release › Run workflow 里填写一个已存在的标签重新发布。

**镜像仓库**：未配置 `DOCKERHUB_USERNAME` / `DOCKERHUB_TOKEN` 时镜像只推送到 `ghcr.io/<owner>/1nas-tools`，`latest.json` 与发布说明也使用 GHCR 镜像；配置后同时推送 Docker Hub（命名空间默认取 `DOCKERHUB_USERNAME`，可用变量 `DOCKERHUB_NAMESPACE` 覆盖）。

`release.yml` 依次执行：测试 → `build`（用 `build.sh --archive` 产出制品）→ `sign`（签名 `SHA256SUMS`）与 `image`（多架构镜像）→ `release`（创建 GitHub Release 并上传资产）→ `latest-json`（仅正式版）与 `dockerhub-readme`。
预发布标签（`v0.3.0-rc.1`）只推送同名镜像和预发布 Release，不会写入 `latest.json`，也不会提示给用户。

构建时注入 `-X main.version=<版本> -X main.updateRepo=<owner/repo>`，后者决定面板默认的更新源：

- `https://<owner>.github.io/<repo>/`
- `https://cdn.jsdelivr.net/gh/<owner>/<repo>@gh-pages/`

用户还可以在设置里添加最多 5 个镜像地址（同样的目录结构）。所有来源的内容都要通过签名校验。

### release.yml 各 job

| job | 内容 |
| --- | --- |
| `test` | `go vet ./...`、`go test -race ./...`、`catalogctl validate --dir catalog` |
| `build` | setup-go（`go-version-file: go.mod`）、Node 22、`pnpm/action-setup` 读取 `web/package.json` 的 `packageManager`；执行 `VERSION=${GITHUB_REF_NAME#v} UPDATE_REPO=${{ github.repository }} ./build.sh --archive`，上传整个 `release/` |
| `sign` | 在 `catalog-signing` environment 中用 `CATALOG_SIGNING_KEY`：先 `sha256sum -c SHA256SUMS` 复核，再 `catalogctl sign --file release/SHA256SUMS` 生成 `SHA256SUMS.sig`，最后 `catalogctl verify --file` 自检；只上传 `.sig` |
| `image` | 用 `Dockerfile.release` 把 `release/1nas-tools_linux_${TARGETARCH}` 复制进镜像，推送 `X.Y.Z`、`X.Y`、`latest` 标签（预发布只推送同名标签） |
| `release` | 用 `deploy/release-notes.tmpl` 渲染说明；`gh release create` 后上传两个 `tar.gz`、`SHA256SUMS`、`SHA256SUMS.sig`、`deploy/install.sh`、`deploy/docker-compose.yml`、`deploy/.env.example`；预发布标签加 `--prerelease` |
| `latest-json` | 仅正式版；从 `SHA256SUMS` 读取两个压缩包的 `sha256` 与大小，写入 `assets.linux_*`、`checksums.url`、`checksums.signatureUrl`、`upgradeCommands.docker`、`upgradeCommands.native`、`prerelease: false`，签名后发布到 gh-pages 的 `panel/latest.json` |
| `dockerhub-readme` | 仅正式版；把 `README.md` 同步为 Docker Hub 说明 |

## 发布产物

`build.sh` 的产物目录固定为 `release/`。Release 中的资产：

| 资产 | 说明 |
| --- | --- |
| `1nas-tools_<ver>_linux_amd64.tar.gz`、`1nas-tools_<ver>_linux_arm64.tar.gz` | Release_Archive，`<ver>` 不带 `v` 前缀 |
| `SHA256SUMS` | Checksum_File，`sha256sum` 格式：`<64 位小写十六进制>  <文件名>`，覆盖二进制与压缩包 |
| `SHA256SUMS.sig` | Checksum_Signature，`catalogctl sign --file SHA256SUMS` 生成的 JSON：`{keyId, algorithm:"Ed25519", signature}`，`signature` 是 Ed25519 签名的 base64 |
| `install.sh` | Installer，与仓库 `deploy/install.sh` 相同 |
| `docker-compose.yml`、`.env.example` | Compose_File，与 `deploy/` 下同名文件相同 |

Release_Archive 解压后得到同名顶层目录：

```text
1nas-tools_<ver>_linux_<arch>/
  1nas-tools          # 0755，CGO_ENABLED=0
  1nas-tools.service  # 已替换为默认路径的 Service_Unit
  install.sh          # 便于离线安装
  LICENSE
  NOTICE
  README.md
```

`1nas-tools.service` 由 `deploy/systemd/1nas-tools.service` 渲染，`@INSTALL_DIR@` → `/opt/1nas-tools`，`@DATA_DIR@` → `/var/lib/1nas-tools`。

### build.sh 发布流程

```bash
VERSION=0.4.0 UPDATE_REPO=itecho23/1nas-tools ./build.sh --archive
# 等价：make release BUILD_FLAGS=--archive
```

1. `VERSION` 未设置时取 `git describe --tags --always --dirty` 并去掉 `v`，再失败则回退 `0.0.0-dev`；`UPDATE_REPO` 默认 `itecho23/1nas-tools`。
2. 检查 `go`（始终）与 `pnpm`（未加 `--skip-web` 时）；`--archive` 还要求 GNU tar（macOS 用 `gtar`，`brew install gnu-tar`）与 `gzip`。
3. `cd web && pnpm install --frozen-lockfile && pnpm build`。
4. 把 `web/dist/` 同步到 `internal/webassets/dist/`（保留 `.gitkeep`），使前端内嵌进二进制。
5. 每个架构执行 `CGO_ENABLED=0 GOOS=linux GOARCH=<arch> go build -trimpath -ldflags "-s -w -X main.version=$VERSION -X main.updateRepo=$UPDATE_REPO" -o release/1nas-tools_linux_<arch> ./cmd/panel`。
6. `--archive` 时为每个架构组装上面列出的目录并打包，tar 使用 `--sort=name --mtime=@0 --owner=0 --group=0 --numeric-owner`，`gzip -n` 不写时间戳，保证可复现。
7. 按文件名排序生成 `SHA256SUMS`（`sha256sum`，否则 `shasum -a 256`）。

可选参数：`--arch amd64|arm64`（可重复，默认两者）、`--skip-web`、`--archive`、`--out <目录>`（默认 `release/`）。任一步骤失败时输出 `build.sh: 步骤 <名称> 失败` 并以非零码退出。

`make release` 只是调用 `./build.sh $(BUILD_FLAGS)`，产物与直接执行 `./build.sh` 相同；`make build` 是本地开发用的 `./build.sh --arch $(go env GOARCH) --skip-web`。

### Installer 与 Compose_File

`deploy/install.sh` 是 POSIX sh 脚本，发布时原样上传为 `install.sh`：

- 子命令：`install`、`update`（别名 `upgrade`）、`uninstall`、`migrate`、`help`；退出码 0 成功、1 安装/更新/校验失败、2 参数无效。
- `install` 默认从 `https://github.com/itecho23/1nas-tools/releases` 的 `latest/download` 下载；`--version` 改用 `download/v<版本>`，`--mirror` 替换基地址。先下载 `SHA256SUMS` 与 `SHA256SUMS.sig`，用内嵌的 `INSTALLER_KEY_<n>` 校验签名，再核对压缩包 SHA-256；任一步失败都在修改系统前退出。
- 签名校验器按顺序选择：OpenSSL 3.0+ 的 `pkeyutl -verify -rawin` → `update` 时已安装二进制的 `verify-release` → `migrate --to native` 时容器内的 Panel 二进制；都不可用时输出 `openssl version` 与升级/改用 Docker 的提示。
- 安装到 `/opt/1nas-tools/bin/1nas-tools`，写入 `/etc/1nas-tools/panel.env` 与 `install.conf`，渲染并启用 `1nas-tools.service`，最后做 60 秒健康检查。`update` 保留 `1nas-tools.prev`，健康检查失败自动回滚；`uninstall` 默认保留配置与数据。
- CI 的 `installer` job 对它执行 `shellcheck -s sh`、`dash deploy/test/installer/run.sh` 与属性测试；`ci.yml` 还会解压 Release_Archive 启动一次做冒烟检查。

`deploy/docker-compose.yml` 与 `deploy/.env.example` 原样作为 Compose_File 上传。前者使用 `image: ${PANEL_IMAGE:-echo2341/1nas-tools:latest}`、`container_name: 1nas-tools`、`restart: unless-stopped`、`${PANEL_BIND_IP:-0.0.0.0}:${PANEL_PORT:-9080}:9080`、docker.sock、`/:/host:ro`、`${DATA_DIR}:${DATA_DIR}` 与 `PANEL_DATA_DIR`（Same_Path_Mount）。CI 的 compose job 用 `.env.example` 执行 `docker compose config --quiet`。

## 验证发布产物

把 `SHA256SUMS`、`SHA256SUMS.sig` 与压缩包放在同一目录。

```bash
# 1. 摘要（不验签，仅确认文件未损坏）
sha256sum -c SHA256SUMS

# 2. 签名 + 摘要，使用面板内置公钥
1nas-tools verify-release --sums SHA256SUMS --sig SHA256SUMS.sig \
  --file 1nas-tools_0.4.0_linux_amd64.tar.gz \
  --file 1nas-tools_0.4.0_linux_arm64.tar.gz

# 3. 用指定公钥离线校验（--pub 接受 <key-id>.pub 的 base64 内容）
1nas-tools verify-release --sums SHA256SUMS --sig SHA256SUMS.sig \
  --pub internal/catalog/signing/keys/<key-id>.pub
```

`verify-release` 先校验 `SHA256SUMS.sig` 对 `SHA256SUMS` 原始字节的 Ed25519 签名，再校验每个 `--file` 的 SHA-256；通过时退出 0 并打印 `✓`，失败时输出原因并退出 1。`--file` 可重复，文件不在 `SHA256SUMS` 中视为失败。

OpenSSL 3.0 及以上可用同一份签名做独立校验（`-rawin` 是 3.0 才加入的选项）：

```bash
# 取出 JSON 中的 signature 并解码
sed -n 's/.*"signature"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' SHA256SUMS.sig \
  | openssl base64 -d -A > sig.bin

# 公钥 PEM：可从 deploy/install.sh 的 INSTALLER_KEY_<n>_PEM 复制，
# 或用内部公钥换算（Ed25519 SPKI 前缀 + 32 字节原始公钥）
printf '\060\052\060\005\006\003\053\145\160\003\041\000' > pub.der
openssl base64 -d -A -in internal/catalog/signing/keys/<key-id>.pub >> pub.der
openssl pkey -pubin -inform DER -in pub.der -out pub.pem

openssl pkeyutl -verify -pubin -inkey pub.pem -rawin -in SHA256SUMS -sigfile sig.bin
# 输出 Signature Verified Successfully
```

OpenSSL 1.1.1 的 `pkeyutl` 没有 `-rawin`，无法这样校验 Ed25519 签名；此时只能用面板二进制的 `verify-release`（即 Installer 的校验器 b/c）。

## 签名密钥与占位公钥

- 面板与 Installer 共用 `internal/catalog/signing/keys/<key-id>.pub`（32 字节 Ed25519 公钥的 base64）与 CI Secret `CATALOG_SIGNING_KEY`；`SHA256SUMS.sig` 与 `panel/latest.json.sig`、目录签名使用同一把私钥。
- `deploy/install.sh` 内嵌 `INSTALLER_KEY_<n>_ID`、`INSTALLER_KEY_<n>_PEM`、`INSTALLER_KEY_<n>_RAW`。PEM 是原始公钥加 `302a300506032b6570032100` 前缀后的 base64；`RAW` 是同一把公钥的原始 base64，供 `verify-release --pub` 使用。
- 当前公钥：`1nas-2026`（`internal/catalog/signing/keys/1nas-2026.pub`，2026-12 生成），`install.sh` 的 `INSTALLER_KEY_1_*` 已替换为同一把公钥；私钥保存在 Environment `catalog-signing` 的 Secret `CATALOG_SIGNING_KEY`。
- CI 的 `pubkey-consistency` job 执行 `sh deploy/test/installer/pubkey_check.sh`：没有 `.pub` 时只打印提示并通过；一旦存在真实公钥，它会逐字节比较 `install.sh` 的 PEM/RAW 与 `.pub`，不一致就让 CI 失败。
- 轮换公钥时在 `install.sh` 追加一组 `INSTALLER_KEY_<n+1>_*`，旧公钥至少保留一个版本，等大部分用户升级后再删除。

## 发布前人工验证清单

在下列宿主机上各执行一遍 `install`、「设置 › 软件更新 › 立即更新」与 `uninstall`：

- [ ] Debian 12
- [ ] Ubuntu 22.04
- [ ] fnOS
- [ ] 群晖 DSM 7

补充检查：

- [ ] `systemd-analyze verify /etc/systemd/system/1nas-tools.service` 无报错。
- [ ] `systemd-analyze security 1nas-tools` 输出无报错；较旧 systemd 忽略不认识的加固项即可，服务应正常启动。
- [ ] OpenSSL 1.1.1 宿主机（如 DSM 7 自带版本）首次 `install` 在修改系统前退出，输出检测到的 `openssl` 版本与「安装 OpenSSL 3.0 及以上」或「改用 Docker 安装」的提示；Docker 安装可用。这是设计决策 D6 的预期行为。
- [ ] 安装后 `/healthz` 返回 200，浏览器打开后进入设置助理。
- [ ] 「立即更新」能完成升级并在健康检查失败时自动回滚；`uninstall` 保留数据，`uninstall --purge` 需要 `yes` 确认。

## 发布应用目录

合并改动 `catalog/` 的 PR 即可。`catalog-publish.yml` 会：

1. 校验目录；
2. 计算下一个目录版本 `YYYY.M.N`（同月递增 N，且大于内置版本）；
3. `catalogctl bundle` 生成可复现的压缩包与 `index.json`，`catalogctl sign` 签名，再用面板内置公钥 `verify` 一次；
4. 先上传压缩包、最后替换 `index.json`，并保留最近 5 个压缩包与 `catalog/archive/<版本>/` 历史；
5. 刷新 jsDelivr 缓存。

面板侧：拒绝签名错误、未知公钥、版本不高于当前、要求更高面板版本、压缩包 sha256 不符、含越界路径或无法通过完整校验的目录；任何一步失败都保持当前目录。

## 应用更新

- 每个实例部署时把当时的 `app.yaml`、模板和图标复制到 `<composeDir>/.template/`，修改配置只用这份副本，目录更新不会悄悄改变已安装的应用。
- 目录中应用的 `version` 与实例记录不同即视为可更新。预览会列出镜像、新权限、新设置项、端口与挂载变化。
- 更新任务：校验 → 拉取新镜像（旧版本继续运行）→ 停止并备份（`backup.paths` + compose 目录，按保留份数清理）→ 写入新模板 → 启动 → 健康检查 → 记录。
- 启动或健康检查失败：删除新容器，从备份恢复配置与数据，重新启动旧版本，任务日志记录回滚结果。备份关闭时只回滚配置文件。
- 更新只能在校验、拉取、备份阶段取消；同一实例同时只允许一个任务。

## 本地演练

```bash
T=$(mktemp -d)
go run ./cmd/catalogctl keygen --id local-test --keys-dir "$T" --private-out "$T/key.txt"
go run ./cmd/catalogctl bundle --version 2026.12.1 --out "$T/out"
go run ./cmd/catalogctl sign --index "$T/out/index.json" --key-file "$T/key.txt"
go run ./cmd/catalogctl verify --index "$T/out/index.json" --pub "$T/local-test.pub"
```
