# Catalog

内置应用目录，随镜像发布，保证离线可用。目录版本 `2026.12.0`，当前包含 **198 个应用**（全部为可直接部署的真实 Docker Compose 模板，含 25 个首批精修应用及 173 个适配自 [besoeasy/yantr](https://github.com/besoeasy/yantr) 的应用，支持单容器与多容器组合模板）。

本目录始终只读，只承载应用中心的内置应用商店。用户在「应用中心 → 新增自定义应用」中描述自己的容器时，
面板会临时生成一套同样的包定义（`app.yaml` + `compose.yaml.tmpl` + 图标徽章）、走完全相同的渲染 / 部署流水线，
**直接部署到系统**并记录为实例（`source: "custom"`，元信息在 `<数据目录>/compose/<实例>/custom.json`）。
自定义应用不会写入本目录，也不会出现在应用中心列表中。

本目录在编译时通过 `catalog/embed.go`（包名 `catalogfs`）编进面板。运行时如果设置了 `PANEL_CATALOG_DIR`
且该目录含 `apps/`，面板直接加载它；否则把内嵌目录解压到 `<数据目录>/catalog/builtin/<版本>-<摘要>/`
后加载（旧 Compose 文件里的 `PANEL_CATALOG_DIR=/app/catalog` 视为未设置）。解压或加载失败时
`GET /api/v1/catalog/apps` 返回 503 并列出尝试过的路径。远程目录更新写入 `<数据目录>/catalog/remote/`。

## 目录结构

    catalog/
    ├── index.yaml               # 目录版本（远程目录由发布工作流递增）
    ├── apps/
    │   └── <app-id>/
    │       ├── app.yaml          # 应用元数据、端口、挂载、env、健康检查、风险
    │       ├── compose.yaml.tmpl # 真实 Docker Compose 模板，仅使用白名单变量
    │       └── icon.svg
    ├── suites/
    │   └── <suite-id>/
    │       └── suite.yaml        # 引用 app 包、共享路径/wiring/checks
    └── README.md

## 内置应用

按分类共 198 个内置应用（具体名单见 `catalog/apps/<id>/app.yaml`）：

| 分类 | 数量 | 代表应用 |
| --- | --- | --- |
| 影音 media | 25 | Jellyfin、Emby、Plex、Immich、PhotoPrism、Navidrome、Audiobookshelf、Komga、MoviePilot、Jellyseerr、Overseerr、Calibre-Web 等 |
| 下载 downloads | 14 | qBittorrent、Transmission、Deluge、SABnzbd、MeTube、Autobrr、Bazarr、Jackett、Pinchflat、pyLoad-ng 等 |
| 网络 network | 20 | AdGuard Home、Nginx Proxy Manager、DDNS-Go、WireGuard、Cloudflared、Zoraxy、SearXNG、LibreSpeed、Element、ntfy 等 |
| 存储 storage | 23 | OpenList、Syncthing、FileBrowser、Nextcloud、ownCloud、Seafile、MinIO、Duplicati、Dufs、Samba、MariaDB、MongoDB、InfluxDB 等 |
| 效率 productivity | 30 | Memos、Gitea、Forgejo、Paperless-ngx、OnlyOffice、Stirling PDF、Trilium Notes、Flatnotes、Excalidraw、Wiki.js、FreshRSS、Ghost 等 |
| 监控 monitoring | 14 | Uptime Kuma、Dozzle、Beszel、Glances、Grafana、Prometheus、Pi.Alert、Lunalytics、SiteWatcher 等 |
| 自动化 automation | 19 | 青龙面板、n8n、Ollama、Open WebUI、AnythingLLM、Node-RED、changedetection.io、Appsmith、Budibase、Semaphore 等 |
| 家庭 home | 22 | Home Assistant、Actual Budget、Wallos、Mealie、Grocy、Homebox、LubeLogger、OctoPrint、Donetick、Baïkal 等 |
| 安全 security | 7 | Vaultwarden、PrivateBin、Enclosed、fCaptcha 等 |
| 工具 tools | 24 | IT Tools、Homepage、Homarr、Portainer、code-server (VS Code)、JupyterLab、Remmina、ConvertX、BentoPDF、Bifrost 等 |

其中 173 个扩展应用基于 [besoeasy/yantr](https://github.com/besoeasy/yantr)（Apache-2.0，提交 `64718b7912e0`）适配：已将浮动 `:latest` 镜像固定为真实版本 tag / digest 并核验架构、将命名卷改为 `${APPDATA}` / `${STORAGE}` 绑定挂载、弱口令改为自动生成密钥，并补全中文元数据与风险声明。

所有内置应用都必须在 `internal/renderer` 的 `TestEveryBuiltinAppRenders` 中真实渲染通过（含端口覆盖渲染）。

`app.yaml` 字段：

- 身份：`id`、`name`、`version`、`category`、`description`、`tags`、`source`、`license`、`icon`。
- 兼容：`arch`、`min_memory_mb`、`requires.docker_api`、`requires.mounts`、`requires.platforms`。
- 端口：容器端口、建议宿主端口、协议、绑定范围、是否展示、是否固定。
- 挂载：目标路径、类型（bind/volume）、默认宿主路径、读写模式、是否必需/自动创建、硬链接组。
- 配置：`env` 类型、默认值、secret 与生成器。
- 健康与备份：`health`、`backup.paths`。
- 风险：`risks`（privileged、devices、host_network、docker_socket、cap_add）。

## 约束

- 模板只允许 docs/product/v1-solution-design.md `4.1 列出的白名单变量。
- 镜像引用为预构建镜像 `name[:tag]`；不接受 build:。内置目录暂未固定 digest（自定义应用同样只接受 name[:tag] 或 name@sha256:<digest>）。
- 模板中的非 secret 环境变量必须全部以 `KEY=` 形式出现（值来自 `app.yaml` 的 env 默认值，渲染时由面板填充）；留空默认值渲染为空字符串。
- 只有声明了 `docker_socket` 风险的应用才允许挂载 `/var/run/docker.sock`。
- 合并到 main 后由 `.github/workflows/catalog-publish.yml` 打包、生成 `index.json` 并用 Ed25519 签名（`index.json.sig`），
  发布到 gh-pages 的 `catalog/stable/`；公钥在 `internal/catalog/signing/keys/`，编译进面板。
- 面板拉取远程目录时拒绝签名无效、版本回退或无法通过完整校验的目录，拉取失败时继续使用当前目录。
- 改动应用包必须递增 `version`（只改模板用 `<上游版本>-rN`），否则已安装的用户收不到更新。投稿流程见
  [docs/dev/catalog-contributing.md](../docs/dev/catalog-contributing.md)，发布流程见 [docs/dev/release.md](../docs/dev/release.md)。

## 图标来源

`apps/<id>/icon.svg` 使用各项目自己的图标，不重绘、不加统一底板。处理只限于：把 viewBox 调成以图形为中心的正方形、统一视觉大小，去掉编辑器元数据，设置 `role="img"` 与 `aria-label`，以及在原文件依赖系统深浅色或 CSS 变量时固定成官方颜色。每个文件根节点后的注释记录了固定到提交的来源地址和全部改动。

各 logo 是对应项目的商标，这里只用来标识应用。来源一列链接到固定提交；许可一列是该图标文件所在仓库的许可。Homepage、MeTube、Navidrome 的矢量来自 [selfh.st icons](https://github.com/selfhst/icons)（CC BY 4.0），已与项目官方位图核对。

| 应用 | 来源 | 许可 | 处理 |
| --- | --- | --- | --- |
| AdGuard Home | [AdguardTeam/AdGuardHome](https://raw.githubusercontent.com/AdguardTeam/AdGuardHome/069dd70115cc8df8bc15c68dd692b2cef634a8c1/client_v2/public/assets/favicon.svg) | GPL-3.0（AdGuardHome 仓库） | 官方 SVG，只改 viewBox 与根节点属性 |
| Audiobookshelf | [advplyr/audiobookshelf](https://raw.githubusercontent.com/advplyr/audiobookshelf/2730a0c838c27b2a4b3de5cdc2a9def74fe1f64a/client/static/icon.svg) | GPL-3.0（audiobookshelf 仓库） | 官方 SVG，删除未使用的样式规则与编辑器属性 |
| DDNS-Go | [jeessy2/ddns-go](https://raw.githubusercontent.com/jeessy2/ddns-go/448bb32f6c910c423fb30e3c9c2970390c6edd26/favicon.ico) | MIT（ddns-go 仓库） | 项目只有 16/32/48px favicon.ico，按 48px 帧构图与颜色（#2a95e0）重绘为矢量 |
| Dozzle | [amir20/dozzle](https://raw.githubusercontent.com/amir20/dozzle/140c699192f7b99a30b712167f2241a57320708b/assets/logo.svg) | MIT（dozzle 仓库） | 官方 SVG，只改 viewBox 与根节点属性 |
| FileBrowser | [filebrowser/filebrowser](https://raw.githubusercontent.com/filebrowser/filebrowser/833d908884d5c801f30f5c098d7977177eb3a36b/branding/icon.svg) | Apache-2.0（filebrowser 仓库） | 官方应用图标（自带圆角底板），只改 viewBox 与根节点属性 |
| Gitea | [go-gitea/gitea](https://raw.githubusercontent.com/go-gitea/gitea/2256e819c93aa1a98d6df8fb913adb67c2fd26cc/assets/logo.svg) | MIT（gitea 仓库） | 官方 SVG，删除编辑器属性 |
| Home Assistant | [home-assistant/frontend](https://raw.githubusercontent.com/home-assistant/frontend/f2b2c92bddb4bce5955d93de14bb4f8e62215df3/public/static/images/home-assistant-logo-loading.svg) | Apache-2.0（home-assistant/frontend 仓库） | 官方 SVG，去掉加载动画，保留静止状态；与官方 favicon-512x512.png 核对 |
| Homepage | [selfhst/icons](https://raw.githubusercontent.com/selfhst/icons/b7abf9bc98f22bd2b29993b6260a4e73fcd32a58/svg/homepage.svg) | 矢量 CC BY 4.0（selfh.st icons）；项目 GPL-3.0 | 仓库没有彩色 SVG，用社区矢量，已与官方 PNG 核对 |
| IT Tools | [CorentinTh/it-tools](https://raw.githubusercontent.com/CorentinTh/it-tools/d505845f918e946ec300af7b36efc107e2f66e9e/public/safari-pinned-tab.svg) | GPL-3.0（it-tools 仓库） | 官方 safari-pinned-tab.svg（彩色），与官方 PNG 一致，颜色未改 |
| Jellyfin | [jellyfin/jellyfin-ux](https://raw.githubusercontent.com/jellyfin/jellyfin-ux/69a2b7b1237732a134dd501ff55b9404cf2d1601/branding/SVG/icon-transparent.svg) | CC BY-SA 4.0（jellyfin-ux 品牌资源；原许可注释块原样保留在文件内） | 官方 SVG，CC BY-SA 4.0 许可注释块移入根节点保留 |
| Komga | [gotson/komga](https://raw.githubusercontent.com/gotson/komga/da85ce5dd8288f58c259932537f8acdce1216775/komga-webui/src/assets/logo.svg) | MIT（komga 仓库） | 官方 SVG，删除 Inkscape 元数据 |
| Memos | [usememos/memos](https://raw.githubusercontent.com/usememos/memos/96e7f87cbd278a80e0512ca548806d95d55d79a8/web/public/logo.svg) | MIT（memos 仓库） | 官方 SVG 原本随系统深浅色变色，按官方 logo.webp 固定为 #b9c9ba 底、#253b36 线条 |
| MeTube | [selfhst/icons](https://raw.githubusercontent.com/selfhst/icons/b7abf9bc98f22bd2b29993b6260a4e73fcd32a58/svg/metube.svg) | 矢量 CC BY 4.0（selfh.st icons）；项目 AGPL-3.0 | 仓库没有彩色 SVG，用社区矢量，按官方 PNG 固定红色 #ff4d43 并补白色箭头 |
| MoviePilot | [jxxghp/MoviePilot-Frontend](https://raw.githubusercontent.com/jxxghp/MoviePilot-Frontend/539789b8d81bbdfada8e30d099e97228d42561b9/public/logo.svg) | MIT（MoviePilot-Frontend 仓库；后端 jxxghp/MoviePilot 仓库没有图片） | 官方 SVG（MoviePilot-Frontend），删除多余命名空间 |
| n8n | [n8n-io/n8n](https://raw.githubusercontent.com/n8n-io/n8n/66bb0bb0273c8938099b0a733ebd7e444d0d7b37/packages/frontend/@n8n/design-system/src/components/N8nLogo/logo-icon.svg) | Sustainable Use License（n8n 仓库） | 官方标志路径，按官方 favicon 填充粉色 #ff91ac |
| Navidrome | [selfhst/icons](https://raw.githubusercontent.com/selfhst/icons/b7abf9bc98f22bd2b29993b6260a4e73fcd32a58/svg/navidrome.svg) | 矢量 CC BY 4.0（selfh.st icons）；项目 GPL-3.0 | 仓库没有彩色 SVG，用社区矢量，颜色与官方 PNG 逐像素一致 |
| Nginx Proxy Manager | [NginxProxyManager/nginx-proxy-manager](https://raw.githubusercontent.com/NginxProxyManager/nginx-proxy-manager/ed29cccd26422e5cc7118251f87d707737ba856f/frontend/public/images/logo-no-text.svg) | MIT（nginx-proxy-manager 仓库） | 官方 SVG，只改 viewBox 与根节点属性 |
| OpenList | [OpenListTeam/OpenList-Docs](https://raw.githubusercontent.com/OpenListTeam/OpenList-Docs/4613ff71087b58d8df9924fc403b716f6c25fa73/assets/logo.svg) | AGPL-3.0（OpenList-Docs 仓库，与 public/favicon.svg 相同） | 官方文档仓库 logo.svg，CSS 变量与 oklch 颜色固定为文件内的十六进制颜色 |
| qBittorrent | [qbittorrent/qBittorrent](https://raw.githubusercontent.com/qbittorrent/qBittorrent/7502f6cfa6d62579a8ec372d068bde0b947a28c8/dist/unix/menuicons/scalable/apps/qbittorrent.svg) | GPL-3.0+（qBittorrent COPYING：图片等资源按 GPLv3+ 授权） | 官方 SVG，只改 viewBox 与根节点属性 |
| 青龙面板 | [青龙 README 图片](https://user-images.githubusercontent.com/22700758/191449379-f9f56204-0e31-4a16-be5a-331f52696a73.png) | Apache-2.0（qinglong 仓库） | 仓库没有图片文件，内嵌 README 引用的官方 240px PNG（256 色调色板，未重采样） |
| Stirling PDF | [Stirling-Tools/Stirling-PDF](https://raw.githubusercontent.com/Stirling-Tools/Stirling-PDF/86368808d3099937dc29aa79b48fa5ed4b79cd04/app/core/src/main/resources/static/favicon.svg) | MIT（Stirling-PDF 仓库） | 官方 SVG（自带圆角底板），只改 viewBox 与根节点属性 |
| Syncthing | [syncthing/syncthing](https://raw.githubusercontent.com/syncthing/syncthing/76540b6d21c800b81bfd464459ee464b986a3bf3/assets/logo-only.svg) | MPL-2.0（syncthing 仓库） | 官方 SVG，删除编辑器注释与属性 |
| Transmission | [transmission/transmission](https://raw.githubusercontent.com/transmission/transmission/be6b9f4db11ee63fb3bc9d7122626656e6299f0c/icons/hicolor_apps_scalable_transmission.svg) | GPL-2.0 / GPL-3.0（transmission 仓库 COPYING） | 官方 SVG，只改 viewBox 与根节点属性 |
| Uptime Kuma | [louislam/uptime-kuma](https://raw.githubusercontent.com/louislam/uptime-kuma/2578ee7b2fab2b6c3b3aed327c8b8e3bfd287a09/public/icon.svg) | MIT（uptime-kuma 仓库） | 官方 SVG，只改 viewBox 与根节点属性 |
| Vaultwarden | [dani-garcia/vaultwarden](https://raw.githubusercontent.com/dani-garcia/vaultwarden/2545ee1c310d15e3475e9cadd420d01acf34cafc/resources/vaultwarden-icon-white.svg) | AGPL-3.0（vaultwarden 仓库 LICENSE.txt） | 选用官方白色版（黑色版在深色主题上看不见），删除 Inkscape 元数据 |

其余 173 个适配自 [besoeasy/yantr](https://github.com/besoeasy/yantr)（Apache-2.0，提交 `64718b7912e0`）的应用图标分别来自 `besoeasy/yantr` 对应应用目录的 `logo.svg`（142 个，超限光栅内嵌 SVG 已缩放至 64KB 以内）、上游项目官方仓库 SVG（18 个）、[selfh.st icons](https://github.com/selfhst/icons)（11 个，CC BY 4.0），以及 2 个尚无官方 SVG 的项目使用面板字母徽章兜底。

`web/public/apps/` 里 adguard-home、home-assistant、jellyfin、moviepilot、openlist、qbittorrent、uptime-kuma、vaultwarden 的兜底图标与这里逐字节相同；改目录图标时一起复制过去。
