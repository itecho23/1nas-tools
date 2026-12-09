<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logo-dark.png">
    <img src="docs/brand/logo-light.png" alt="1NAS-TOOLS" width="310">
  </picture>
</p>

<p align="center">
  <strong>家庭 NAS、迷你主机与软路由上的 macOS 风格 Docker 应用桌面</strong><br>
  <sub>单二进制自托管 · 内置 198 款签名校验应用 · 本地优先 · 非商业源码公开</sub>
</p>

<p align="center">
  <a href="https://github.com/itecho23/1nas-tools/releases"><img src="https://img.shields.io/github/v/release/itecho23/1nas-tools?style=flat-square&label=Release&color=0a84ff" alt="Latest Release"></a>
  <a href="https://github.com/itecho23/1nas-tools/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/itecho23/1nas-tools/ci.yml?branch=main&style=flat-square&label=CI" alt="CI Status"></a>
  <a href="catalog/APPS.md"><img src="https://img.shields.io/badge/%E5%86%85%E7%BD%AE%E5%BA%94%E7%94%A8-198%20%E6%AC%BE-30d158?style=flat-square" alt="198 Built-in Apps"></a>
  <img src="https://img.shields.io/badge/Linux%20%7C%20macOS-amd64%20%7C%20arm64-636366?style=flat-square&logo=linux&logoColor=white" alt="Linux & macOS amd64 | arm64">
  <a href="#%E6%96%B9%E5%BC%8F%E4%BA%8Cdocker-compose-%E9%83%A8%E7%BD%B2%E8%B7%A8%E7%B3%BB%E7%BB%9F%E9%80%9A%E7%94%A8"><img src="https://img.shields.io/badge/Docker-Hub%20%7C%20GHCR-2496ed?style=flat-square&logo=docker&logoColor=white" alt="Docker Hub | GHCR"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-PolyForm%20Noncommercial%201.0.0-ff9f0a?style=flat-square" alt="License"></a>
  <a href="https://linux.do"><img src="https://img.shields.io/badge/Community-LINUX%20DO-ffb000?style=flat-square" alt="LINUX DO Community"></a>
</p>

<p align="center">
  <a href="#%E7%95%8C%E9%9D%A2%E9%A2%84%E8%A7%88">界面预览</a> ·
  <a href="#%E6%A0%B8%E5%BF%83%E7%89%B9%E6%80%A7">核心特性</a> ·
  <a href="#%E5%BA%94%E7%94%A8%E7%94%9F%E6%80%81%E5%B1%95%E7%A4%BA">应用生态展示</a> ·
  <a href="#%E5%BF%AB%E9%80%9F%E5%AE%89%E8%A3%85">快速安装</a> ·
  <a href="#%E6%97%A0%E9%9D%A2%E6%9D%BF%E5%8D%95%E5%BA%94%E7%94%A8-cli">无面板单应用 CLI</a> ·
  <a href="#%E8%BF%90%E7%BB%B4%E4%B8%8E%E9%85%8D%E7%BD%AE">运维与配置</a> ·
  <a href="#%E6%96%87%E6%A1%A3%E4%B8%8E%E8%B4%A1%E7%8C%AE">文档与贡献</a>
</p>

---

**1NAS-TOOLS** 是一个运行在你自己设备上的轻量级 Docker 应用管理桌面。单个静态编译二进制即可提供 macOS 风格的 Web 桌面、内置 **198 款**精选 Docker Compose 应用商城、容器生命周期管理、访达式文件管理与时间机器式应用备份。所有配置、密钥与备份完全保存在本机，不依赖任何云账号或外部服务。

## 界面预览

<p align="center">
  <img src="docs/screenshots/desktop.webp" alt="1NAS-TOOLS macOS 风格桌面总览" width="100%">
  <br>
  <sub><b>macOS 风格桌面总览</b> — 顶部毛玻璃状态栏、左侧实时系统 / 多盘存储 / 网络速率小组件、全局搜索（⌘K）、已安装应用网格与 Dock 栏</sub>
</p>

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/store.webp" alt="App Store 应用商城" width="100%"><br>
      <sub><b>App Store 应用商城</b> — 198 款内置应用、10 大分类、兼容性与风险预检</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/launchpad.webp" alt="启动台（我的应用）" width="100%"><br>
      <sub><b>启动台（我的应用）</b> — 状态与端口速览、一键打开、日志与端口/挂载热更新</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/backups.webp" alt="时间机器（应用备份）" width="100%"><br>
      <sub><b>时间机器（应用备份）</b> — 定时与更新前自动备份、多版本回滚与归档导出</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/files.webp" alt="访达（文件管理）" width="100%"><br>
      <sub><b>访达（文件管理）</b> — 多挂载目录浏览、拖拽上传、在线文本编辑与废纸篓</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/settings.webp" alt="系统设置" width="100%"><br>
      <sub><b>系统设置</b> — 防抖自动保存、在线验签自更新、共享目录与备份策略</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/setup.webp" alt="首次部署设置助理" width="100%"><br>
      <sub><b>设置助理</b> — 首次启动自动检测环境、存储卷空间推荐与管理员初始化</sub>
    </td>
  </tr>
</table>

---

## 核心特性

- **macOS 桌面与移动端自适应**：遵循 Apple HIG 视觉与交互规范，桌面端提供毛玻璃菜单栏、可编辑实时监控小组件、Dock 与窗口分栏；手机端（≤899px）自动切换为 iOS 导航栏、触控防误触底栏与大热区控件。
- **198 款 Ed25519 签名应用商城**：应用目录独立于面板发布，合并更新后自动签名推送、面板后台验签热更新；部署前自动检测 CPU 架构、可用内存、端口占用（支持冲突自动顺延）、自动生成高强度随机密钥，并显式披露特权容器、`host` 网络、硬件直通与 `docker.sock` 等权限风险。
- **标准 Compose 驱动，零平台锁定**：无论是商城应用还是通过表单 / YAML 部署的自定义应用，底层均渲染为干净标准的 `compose.yaml`；同时支持**无感发现并纳管宿主机已有外部 Docker 容器**，停用面板也不影响任何业务容器运行。
- **时间机器式应用备份与恢复**：支持每日 / 每周定时备份、应用升级前自动备份、恢复前安全快照与保留份数自动轮转；备份期间可选短暂暂停容器确保数据库磁盘一致性，支持下载标准 `.tar.gz` 备份包跨机恢复。
- **访达式文件管理器**：按授权根目录安全浏览宿主机文件，内置路径越界与符号链接逃逸防护，支持图标 / 列表视图切换、上传下载、配置文件在线编辑、重命名、移动与回收站恢复。
- **无守护进程单应用 CLI**：不想安装或常驻运行 Web 面板时，可通过 `1nas-tools app` 或一键脚本 `deploy/app.sh` 直接搜索应用、导出 `compose.yaml` 或一键拉起单个容器（含国内镜像源自动探测加速）。
- **单二进制部署与安全自更新**：纯 Go 编译（无 CGO），内嵌前端静态资源、SQLite（WAL）与离线应用目录；采用 Argon2id 密码哈希、HttpOnly 会话 + CSRF 保护与 AES-256-GCM 密钥加密；支持在线一键升级，60 秒内 `/healthz` 未就绪自动回滚旧版本。

---

## 应用生态展示

内置应用目录（当前版本 `2026.12.2`）收录 **10 大分类、共 198 款**开箱即用的自托管 Docker 应用，覆盖影音媒体库、PT/BT 下载、智能家居、私有网盘、AI 工作流、代码托管、密码管理与监控运维等常见家庭服务器场景。

### 精选热门应用

<table>
  <tr>
    <td align="center" width="16.6%">
      <img src="catalog/apps/jellyfin/icon.svg" width="36" height="36" alt="Jellyfin"><br>
      <b>Jellyfin</b><br><sub>开源影音媒体库</sub>
    </td>
    <td align="center" width="16.6%">
      <img src="catalog/apps/immich/icon.svg" width="36" height="36" alt="Immich"><br>
      <b>Immich</b><br><sub>AI 自托管相册</sub>
    </td>
    <td align="center" width="16.6%">
      <img src="catalog/apps/moviepilot/icon.svg" width="36" height="36" alt="MoviePilot"><br>
      <b>MoviePilot</b><br><sub>影视自动化订阅刮削</sub>
    </td>
    <td align="center" width="16.6%">
      <img src="catalog/apps/emby/icon.svg" width="36" height="36" alt="Emby"><br>
      <b>Emby</b><br><sub>家庭多媒体服务器</sub>
    </td>
    <td align="center" width="16.6%">
      <img src="catalog/apps/plex/icon.svg" width="36" height="36" alt="Plex"><br>
      <b>Plex</b><br><sub>跨平台流媒体中心</sub>
    </td>
    <td align="center" width="16.6%">
      <img src="catalog/apps/navidrome/icon.svg" width="36" height="36" alt="Navidrome"><br>
      <b>Navidrome</b><br><sub>轻量无损音乐服务</sub>
    </td>
  </tr>
  <tr>
    <td align="center">
      <img src="catalog/apps/audiobookshelf/icon.svg" width="36" height="36" alt="Audiobookshelf"><br>
      <b>Audiobookshelf</b><br><sub>有声书与播客库</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/qbittorrent/icon.svg" width="36" height="36" alt="qBittorrent"><br>
      <b>qBittorrent</b><br><sub>BT / PT 下载主力</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/transmission/icon.svg" width="36" height="36" alt="Transmission"><br>
      <b>Transmission</b><br><sub>低占用挂机下载</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/metube/icon.svg" width="36" height="36" alt="MeTube"><br>
      <b>MeTube</b><br><sub>在线视频离线下载</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/openlist/icon.svg" width="36" height="36" alt="OpenList"><br>
      <b>OpenList</b><br><sub>多网盘聚合挂载</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/nextcloud/icon.svg" width="36" height="36" alt="Nextcloud"><br>
      <b>Nextcloud</b><br><sub>私有云盘与协作套件</sub>
    </td>
  </tr>
  <tr>
    <td align="center">
      <img src="catalog/apps/syncthing/icon.svg" width="36" height="36" alt="Syncthing"><br>
      <b>Syncthing</b><br><sub>端到端多设备同步</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/filebrowser/icon.svg" width="36" height="36" alt="FileBrowser"><br>
      <b>FileBrowser</b><br><sub>轻量网页文件管理器</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/adguard-home/icon.svg" width="36" height="36" alt="AdGuard Home"><br>
      <b>AdGuard Home</b><br><sub>全屋 DNS 去广告</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/nginx-proxy-manager/icon.svg" width="36" height="36" alt="Nginx Proxy Manager"><br>
      <b>Nginx Proxy</b><br><sub>可视化反向代理与证书</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/wireguard/icon.svg" width="36" height="36" alt="WireGuard"><br>
      <b>WireGuard</b><br><sub>异地组网安全隧道</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/ddns-go/icon.svg" width="36" height="36" alt="DDNS-Go"><br>
      <b>DDNS-Go</b><br><sub>公网动态域名解析</sub>
    </td>
  </tr>
  <tr>
    <td align="center">
      <img src="catalog/apps/home-assistant/icon.svg" width="36" height="36" alt="Home Assistant"><br>
      <b>Home Assistant</b><br><sub>本地智能家居中枢</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/actual-budget/icon.svg" width="36" height="36" alt="Actual Budget"><br>
      <b>Actual Budget</b><br><sub>本地优先家庭记账</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/mealie/icon.svg" width="36" height="36" alt="Mealie"><br>
      <b>Mealie</b><br><sub>家庭食谱与膳食计划</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/gitea/icon.svg" width="36" height="36" alt="Gitea"><br>
      <b>Gitea</b><br><sub>轻量私有 Git 托管</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/memos/icon.svg" width="36" height="36" alt="Memos"><br>
      <b>Memos</b><br><sub>隐私优先碎片笔记</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/paperless-ngx/icon.svg" width="36" height="36" alt="Paperless-ngx"><br>
      <b>Paperless-ngx</b><br><sub>OCR 电子文档归档</sub>
    </td>
  </tr>
  <tr>
    <td align="center">
      <img src="catalog/apps/stirling-pdf/icon.svg" width="36" height="36" alt="Stirling PDF"><br>
      <b>Stirling PDF</b><br><sub>全功能本地 PDF 工具箱</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/n8n/icon.svg" width="36" height="36" alt="n8n"><br>
      <b>n8n</b><br><sub>可视化自动化工作流</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/uptime-kuma/icon.svg" width="36" height="36" alt="Uptime Kuma"><br>
      <b>Uptime Kuma</b><br><sub>服务可用性拨测告警</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/grafana/icon.svg" width="36" height="36" alt="Grafana"><br>
      <b>Grafana</b><br><sub>指标可视化监控看板</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/it-tools/icon.svg" width="36" height="36" alt="IT Tools"><br>
      <b>IT Tools</b><br><sub>开发者在线工具集</sub>
    </td>
    <td align="center">
      <img src="catalog/apps/vscode/icon.svg" width="36" height="36" alt="code-server"><br>
      <b>code-server</b><br><sub>浏览器端 VS Code</sub>
    </td>
  </tr>
</table>

### 十大应用分类总览

| 分类 | 标识 | 数量 | 代表应用 |
| --- | --- | ---: | --- |
| **效率办公** | `productivity` | 30 | Gitea、Forgejo、Memos、Paperless-ngx、ONLYOFFICE、Stirling PDF、Trilium Notes、Excalidraw、Wiki.js、FreshRSS、Ghost 等 |
| **影音娱乐** | `media` | 25 | Jellyfin、Emby、Plex、Immich、PhotoPrism、MoviePilot、Navidrome、Audiobookshelf、Komga、Jellyseerr、Calibre-Web 等 |
| **实用工具** | `tools` | 24 | IT Tools、Homepage、Homarr、Portainer、code-server、JupyterLab、Remmina、ConvertX、BentoPDF 等 |
| **存储网盘** | `storage` | 23 | OpenList、Nextcloud、ownCloud、Seafile、Syncthing、FileBrowser、MinIO、Duplicati、Dufs、Samba、MariaDB 等 |
| **智能家居与生活** | `home` | 22 | Home Assistant、Actual Budget、Wallos、Mealie、Grocy、Homebox、LubeLogger、OctoPrint、Donetick、Baïkal 等 |
| **网络与代理** | `network` | 20 | AdGuard Home、Nginx Proxy Manager、DDNS-Go、WireGuard、Cloudflared、Zoraxy、SearXNG、LibreSpeed、Element、ntfy 等 |
| **AI 与自动化** | `automation` | 19 | 青龙面板、n8n、Ollama、Open WebUI、AnythingLLM、Agent Zero、Node-RED、changedetection.io、Appsmith、Budibase 等 |
| **下载工具** | `downloads` | 14 | qBittorrent、Transmission、Deluge、SABnzbd、MeTube、Autobrr、Bazarr、Jackett、Pinchflat、pyLoad-ng 等 |
| **监控运维** | `monitoring` | 14 | Uptime Kuma、Grafana、Prometheus、Dozzle、Beszel、Glances、Pi.Alert、Lunalytics、SiteWatcher 等 |
| **安全与密钥** | `security` | 7 | Vaultwarden、PrivateBin、Enclosed、fCaptcha 等 |

<!-- CATALOG_INDEX:START -->
<details>
<summary><b>展开查看全部 198 款内置应用与无面板 CLI 安装 ID（支持页面 Ctrl+F 搜索）</b></summary>

> 复制括号内的 `CLI ID` 即可无面板一键部署：`curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- up <CLI ID>`  
> 查看含图标、端口、支持架构、内存要求与中文简介的完整清单：[**catalog/APPS.md**](catalog/APPS.md) · [**在线应用目录（支持筛选与复制命令）**](https://itecho23.github.io/1nas-tools/)

| 分类 | 应用名称（`CLI ID`） |
| --- | --- |
| **影音娱乐**<br><sub>`media` · 25 款</sub> | 8mb.local (`8mb-local`) · Audiobookshelf (`audiobookshelf`) · Bazarr (`bazarr`) · Calibre-Web (`calibre-web`) · Emby (`emby`) · Fireshare (`fireshare`) · Foldergram (`foldergram`) · Immich (`immich`) · Jellyfin (`jellyfin`) · Jellyseerr (`jellyseerr`) · Komga (`komga`) · MoviePilot (`moviepilot`) · Navidrome (`navidrome`) · Overseerr (`overseerr`) · PhotoPrism (`photoprism`) · PiGallery2 (`pigallery2`) · Plex (`plex`) · Questarr (`questarr`) · ROMarr (`romarr`) · Shelfmark (`shelfmark`) · Slink (`slink`) · Stremio (`stremio`) · Swing Music (`swingmusic`) · Tautulli (`tautulli`) · Wizarr (`wizarr`) |
| **下载工具**<br><sub>`downloads` · 14 款</sub> | autobrr (`autobrr`) · Bitmagnet (`bitmagnet`) · Cloud Torrent (`cloud-torrent`) · Deluge (`deluge`) · Downtify (`downtify`) · Jackett (`jackett`) · MeTube (`metube`) · Pinchflat (`pinchflat`) · pyLoad (`pyload-ng`) · qBittorrent (`qbittorrent`) · qbitwebui (`qbitwebui`) · SABnzbd (`sabnzbd`) · Transmission (`transmission`) · Transmission + Dufs (`transmission-dufs`) |
| **网络与代理**<br><sub>`network` · 20 款</sub> | AdGuard Home (`adguard-home`) · c0mpute (`c0mpute`) · Cloudflared (`cloudflared`) · Databag (`databag`) · DDNS-Go (`ddns-go`) · Element (`element`) · GUPT (`gupt`) · LibreSpeed (`librespeed`) · Networking Toolbox (`networking-toolbox`) · Nginx Proxy Manager (`nginx-proxy-manager`) · noStrudel (`nostrudel`) · ntfy (`ntfy`) · NuviraHub (`nuvirahub`) · Remmina (`remmina`) · Snapdrop (`snapdrop`) · Snort (`snort`) · The Lounge (`thelounge`) · Web-Check (`web-check`) · WireGuard (`wireguard`) · Zoraxy (`zoraxy`) |
| **存储网盘**<br><sub>`storage` · 23 款</sub> | ArchiveBox (`archivebox`) · DrivePanel (`drivepanel`) · Dropgate Server (`dropgate-server`) · Dufs (`dufs`) · Duplicati (`duplicati`) · FileBrowser (`filebrowser`) · filex (`filex`) · Gitea Mirror (`gitea-mirror`) · InfluxDB (`influxdb`) · MariaDB (`mariadb`) · MinIO (`minio`) · MongoDB (`mongodb`) · Nextcloud (`nextcloud`) · OpenList (`openlist`) · Originless (`originless`) · ownCloud (`owncloud`) · Pingvin Share (`pingvin-share`) · PocketBase (`pocketbase`) · Rabta (`rabta`) · Samba (`samba`) · Seafile (`seafile`) · Syncthing (`syncthing`) · Void (`void`) |
| **效率办公**<br><sub>`productivity` · 30 款</sub> | Baikal (`baikal`) · BentoPDF (`bentopdf`) · DumbPad (`dumbpad`) · Excalidraw (`excalidraw`) · Flatnotes (`flatnotes`) · Folio Wiki (`foliowiki`) · Forgejo (`forgejo`) · FreshRSS (`freshrss`) · GatherGate (`gathergate`) · Ghost (`ghost`) · Gitea (`gitea`) · Jotty (`jotty`) · LeafWiki (`leafwiki`) · Memos (`memos`) · NoteDiscovery (`notediscovery`) · Obsidian (`obsidian`) · ONLYOFFICE Docs (`onlyoffice`) · Opengist (`opengist`) · Paperless-ngx (`paperless-ngx`) · Papra (`papra`) · Pastefy (`pastefy`) · Pinned (`pinned`) · Readeck (`readeck`) · Stash (`stash`) · Stirling PDF (`stirling-pdf`) · Super Productivity (`super-productivity`) · ThinkDashboard (`thinkdashboard`) · Trilium Notes (`trilium-notes`) · Wiki.js (`wikijs`) · Zen (`zen`) |
| **监控运维**<br><sub>`monitoring` · 14 款</sub> | Beszel (`beszel`) · Bitwatch (`bitwatch`) · changedetection.io (`changedetection-io`) · Dozzle (`dozzle`) · Gibson's Broadband Monitor (`gibsons-broadband-monitor`) · Glances (`glances`) · Grafana (`grafana`) · Lunalytics (`lunalytics`) · MySpeed (`myspeed`) · Pi.Alert (`pi-alert`) · Prometheus (`prometheus`) · SiteWatcher (`sitewatcher`) · SolidPing (`solidping`) · Uptime Kuma (`uptime-kuma`) |
| **AI 与自动化**<br><sub>`automation` · 19 款</sub> | Agent Zero (`agent-zero`) · AnythingLLM (`anything-llm`) · Appsmith (`appsmith`) · Bifrost (`bifrost`) · Budibase (`budibase`) · DeepSeek Harness (`deepseek-harness`) · Kaeso (`kaeso`) · kwant (`kwant`) · n8n (`n8n`) · Node-RED (`node-red`) · Ollama (`ollama`) · OmniRoute (`omniroute`) · Open WebUI (`open-webui`) · OpenChamber (`openchamber`) · OpenCode (`opencode`) · OpenHands (`openhands`) · 青龙面板 (`qinglong`) · Semaphore UI (`semaphore`) · Valeria One (`valeria-one`) |
| **智能家居与生活**<br><sub>`home` · 22 款</sub> | Actual Budget (`actual-budget`) · BitBoard (`bitboard`) · Delta (`delta`) · Donetick (`donetick`) · Fedimint Card 4.0 Till (`fedimintcard-till`) · GlassHome (`glasshome`) · Grocy (`grocy`) · Home Assistant (`home-assistant`) · HomeBox (`homebox`) · Inkvoice (`inkvoice`) · LubeLogger (`lubelogger`) · Mealie (`mealie`) · Monido (`monido`) · OpenFamily (`openfamily`) · Rotki (`rotki`) · Securo (`securo`) · TRIP (`trip`) · ValorGrid (`valorgrid`) · Wallos (`wallos`) · Wealthfolio (`wealthfolio`) · WingFit (`wingfit`) · Yuvomi (`yuvomi`) |
| **安全与密钥**<br><sub>`security` · 7 款</sub> | Enclosed (`enclosed`) · FCaptcha (`fcaptcha`) · HermitStash (`hermitstash`) · PrivateBin (`privatebin`) · Specter Desktop (`specter-desktop`) · Standby (`standby`) · Vaultwarden (`vaultwarden`) |
| **实用工具**<br><sub>`tools` · 24 款</sub> | Blisspoint (`blisspoint`) · Brave (`brave`) · Christian Pure Bible Search (`christianpure-bible-search`) · ConvertX (`convertx`) · HashForge (`hashforge`) · Homarr (`homarr`) · Homepage (`homepage`) · Horn Signal Studio (`horn-signal-studio`) · IT Tools (`it-tools`) · JupyterLab (`jupyterlab`) · LibreTranslate (`libretranslate`) · LinkStack (`linkstack`) · Mazanoke (`mazanoke`) · Morphos (`morphos`) · MQTTX Web (`mqttx-web`) · OctoPrint (`octoprint`) · Portainer (`portainer`) · SearXNG (`searxng`) · Telegrapho (`telegrapho`) · Transmute (`transmute`) · VERT (`vert`) · code-server (`vscode`) · Whoami (`whoami`) · Whoogle (`whoogle`) |

</details>
<!-- CATALOG_INDEX:END -->

> 完整 198 款应用清单（含图标、CLI ID、默认端口、支持架构与中文简介）见 [**catalog/APPS.md**](catalog/APPS.md) 或交互式 [**在线应用目录（支持搜索与一键复制部署命令）**](https://itecho23.github.io/1nas-tools/)；模板规范与图标许可来源见 [**catalog/README.md**](catalog/README.md)。欢迎通过 Pull Request 提交新应用或更新版本，详见 [**应用商城投稿指南**](docs/dev/catalog-contributing.md)。

---

## 快速安装

### 环境要求

| 项目 | 要求说明 |
| --- | --- |
| **操作系统** | **Linux**（Debian / Ubuntu / CentOS / Rocky / Arch / 群晖 DSM / 飞牛 fnOS / iStoreOS / OpenWrt 等）与 **macOS**（Apple Silicon / Intel） |
| **CPU 架构** | `x86_64`（`amd64`）或 `ARM64`（`aarch64` / Apple Silicon） |
| **容器引擎** | Linux：Docker Engine `20.10+` 与 Docker Compose `v2`；macOS：**Docker Desktop** / **OrbStack** / **Colima** / **Rancher Desktop**（自动识别当前 `docker context` 与 Socket 路径） |
| **部署模式建议** | 具备 `systemd` 的 Linux 推荐**方式一（一键脚本）**；NAS / OpenWrt / **macOS Docker** 推荐**方式二（Docker Compose）**；macOS 也可直接运行原生 `darwin` 二进制或使用**无面板单应用 CLI** |

> **首次访问说明**：以下任一方式启动后，在浏览器打开 `http://<主机IP>:9080/`，跟随**设置助理**完成管理员账户与存储位置初始化。面板**没有默认用户名或密码**。

### 方式一：一键脚本安装（推荐 · systemd Linux）

自动完成对应架构包下载、`SHA256SUMS` 摘要与 `SHA256SUMS.sig` Ed25519 签名校验、目录初始化及 `systemd` 服务托管：

```bash
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- install
```

日常更新与卸载（也可直接在面板「设置 › 软件更新」中一键在线升级）：

```bash
# 升级到最新正式版
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- update

# 卸载程序与服务（默认保留配置与数据目录；加 --purge 才会彻底清理数据）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- uninstall
```

### 方式二：Docker Compose 部署（跨系统通用）

镜像同时发布在 Docker Hub（`echo2341/1nas-tools`）与 GitHub Container Registry（`ghcr.io/itecho23/1nas-tools`）。

1. 下载官方编排文件并指定数据目录（`DATA_DIR` **必须为宿主机绝对路径**，并以相同路径挂载进容器）：

   ```bash
   mkdir -p 1nas-tools && cd 1nas-tools
   curl -fsSLO https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/docker-compose.yml
   curl -fsSLO https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/.env.example
   cp .env.example .env
   # 编辑 .env，将 DATA_DIR 改为宿主机绝对路径（例如 /srv/1nas-tools）
   docker compose up -d
   ```

2. 或直接使用以下 `docker-compose.yml`：

   ```yaml
   services:
     panel:
       image: echo2341/1nas-tools:latest
       # 也可使用 ghcr.io/itecho23/1nas-tools:latest
       container_name: 1nas-tools
       restart: unless-stopped
       ports:
         - "${PANEL_BIND_IP:-0.0.0.0}:${PANEL_PORT:-9080}:9080"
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

3. **macOS（Docker Desktop / OrbStack / Colima）专用部署**：

   Docker Desktop for Mac 默认不允许挂载宿主机根目录（`/:/host:ro`），请使用专用的 [`deploy/docker-compose.macos.yml`](deploy/docker-compose.macos.yml)，并将 `DATA_DIR` 设为共享目录下的绝对路径（如 `/Users/<用户名>/1nas-tools-data` 或外接硬盘 `/Volumes/...`）：

   ```bash
   mkdir -p ~/1nas-tools && cd ~/1nas-tools
   curl -fsSLO https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/docker-compose.macos.yml
   printf 'DATA_DIR=%s/1nas-tools-data\n' "$HOME" > .env
   docker compose -f docker-compose.macos.yml up -d
   ```

   > 若 Colima / OrbStack 未创建 `/var/run/docker.sock` 软链，可在 `.env` 中补充一行 `DOCKER_SOCK=/Users/<用户名>/.orbstack/run/docker.sock`（或对应 Socket 路径）。

4. 更新与卸载：

   ```bash
   docker compose pull && docker compose up -d   # 更新镜像（或在面板「设置 › 软件更新」操作）
   docker compose down                            # 停止并移除面板容器（DATA_DIR 数据保留）
   ```

<details>
<summary><b>方式三：手动下载 Release 压缩包运行（支持 Linux 与 macOS 原生运行）</b></summary>

1. 前往 [Releases](https://github.com/itecho23/1nas-tools/releases) 下载对应系统与架构的压缩包：
   - Linux：`1nas-tools_<版本>_linux_amd64.tar.gz` / `1nas-tools_<版本>_linux_arm64.tar.gz`
   - macOS：`1nas-tools_<版本>_darwin_arm64.tar.gz`（Apple Silicon）/ `1nas-tools_<版本>_darwin_amd64.tar.gz`（Intel）
2. 解压并直接运行（Linux 需具备 `/var/run/docker.sock` 访问权限；macOS 会自动探测 Docker Desktop / OrbStack / Colima Socket 及当前 `docker context`，并直接采集本机 CPU、内存、网络与外接磁盘数据）：

   ```bash
   tar -xzf 1nas-tools_<版本>_darwin_arm64.tar.gz   # Linux 请替换为对应 linux 包名
   cd 1nas-tools_<版本>_darwin_arm64
   ./1nas-tools
   ```

   前端静态资源与内置应用目录均已内嵌至单二进制中，默认数据目录为 `./data`。
3. 如需手动注册 `systemd` 服务（压缩包内附带的 `1nas-tools.service` 默认指向 `/opt/1nas-tools` 与 `/var/lib/1nas-tools`）：

   ```bash
   sudo install -d -m 0755 /opt/1nas-tools/bin
   sudo install -m 0755 1nas-tools /opt/1nas-tools/bin/1nas-tools
   sudo install -d -m 0750 /var/lib/1nas-tools
   sudo install -m 0644 1nas-tools.service /etc/systemd/system/1nas-tools.service
   sudo systemctl daemon-reload
   sudo systemctl enable --now 1nas-tools
   journalctl -u 1nas-tools -f
   ```

</details>

<details>
<summary><b>方式四：从源码编译构建</b></summary>

1. 环境要求：Go 版本与 [`go.mod`](go.mod) 一致（`go 1.26.5`）、Node.js `22+`、`pnpm` 版本与 [`web/package.json`](web/package.json) 一致（`pnpm@10.33.0`）。
2. 克隆仓库并执行统一构建入口 `./build.sh`：

   ```bash
   git clone https://github.com/itecho23/1nas-tools.git
   cd 1nas-tools
   ./build.sh            # 等同于 make release，自动安装构建前端并交叉编译 linux/amd64 与 linux/arm64
   ```

   产物输出至 `release/`（`1nas-tools_linux_amd64`、`1nas-tools_linux_arm64` 及 `SHA256SUMS`）。常用构建参数：
   - `--os <linux|darwin>`：目标操作系统（可重复指定，默认 `linux`）
   - `--arch <amd64|arm64>`：仅构建指定架构
   - `--skip-web`：复用已有 `web/dist` 跳过前端编译
   - `--archive`：额外打包 Release `.tar.gz`（macOS 需 `brew install gnu-tar`）
   - `--out <目录>`：指定产物输出目录

</details>

---

## 无面板单应用 CLI

如果你只想快速部署商城中的某一款 Docker 应用、**不想安装或常驻运行 1NAS-TOOLS 面板**，可以直接使用内置的无守护 CLI 模式（**原生支持 Linux 与 macOS（Apple Silicon / Intel）**，自动识别 Docker Desktop / OrbStack / Colima Socket，并在 macOS 上自动探测避让 AirPlay `5000/7000` 等本机占用端口）。

### 如何查看哪些应用可以安装？

1. **网页在线挑选（推荐）**：访问 [**在线应用目录**](https://itecho23.github.io/1nas-tools/)，按分类、CPU 架构（`amd64` / `arm64`）或关键词搜索，点击任意应用即可自定义端口并**一键复制部署命令**。
2. **GitHub 完整清单**：直接浏览 [**catalog/APPS.md**](catalog/APPS.md) 或展开上方 **198 款应用速查表** 获取每款应用的 `CLI ID`。
3. **终端直接查询**：使用下方 `list` 命令可查看全部分类、按本机架构自动过滤（`--arch auto`）或搜索关键词；输错 ID 时 CLI 也会自动推荐最接近的应用 ID（例如误输 `code-server` 会提示 `vscode`）。

### 零安装一键脚本（自动验签、总览引导菜单、无数据库）

```bash
# 1. 交互式引导部署（终端下默认先展示配置总览，按编号微调目录/挂载/端口/环境变量，回车确认部署）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up moviepilot --dir /srv/moviepilot
# 不传应用 ID 也可直接搜索并挑选应用：
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up

# 2. 浏览可安装应用（全量 / 分类统计 / 按本机架构筛选 / 关键词搜索）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache list --categories
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache list --arch auto --category media
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache list --search 相册

# 3. 查看应用的架构、端口、挂载目录、环境变量与权限说明
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache info jellyfin

# 4. 仅渲染并导出标准 compose.yaml 与 .env（不启动容器；加 -i 可先进入总览菜单微调）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache render jellyfin --dir ./jellyfin

# 5. 非交互自动化部署（加 -y 跳过总览菜单与风险确认，适合脚本/CI）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- --cache up jellyfin --dir /srv/jellyfin --port web=8096 -y
```

> - **交互引导支持管道模式**：即使通过 `curl ... | sh` 执行，脚本在终端下也会自动绑定 `/dev/tty` 进入总览菜单；命令行已传入的参数（如 `--dir`、`--port`、`--mount`）会自动作为预填值，未传的项则自动生成预配置（含空闲端口检测与顺延）。
> - **国内网络加速与本地缓存复用**：国内服务器若直连 `raw.githubusercontent.com` 较慢，可改用代理拉取脚本（如 `https://ghfast.top/https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh`）；首次下载二进制直连超时会自动快速回退国内镜像。传入 `--cache` 后二进制会缓存到 `~/.cache/1nas-tools/bin/latest/1nas-tools`，后续可直接调用本地二进制或软链到 `/usr/local/bin/1nas-tools`，完全无需每次再 `curl` GitHub。
> - **零锁定管理**：部署完成后生成的目录即标准 Docker Compose 项目，后续直接用原生 `docker compose -f /srv/jellyfin/compose.yaml ps / logs / down` 管理即可。

### 使用本地二进制子命令

```bash
1nas-tools app up [<应用ID>] [--dir ./app] [-y]               # 终端下默认进入总览引导菜单，加 -y 直接非交互部署
1nas-tools app list [--categories] [--category media] [--arch auto|amd64|arm64] [--search jellyfin]
1nas-tools app info <应用ID>
1nas-tools app render <应用ID> [--dir ./app] [--port web=8096] [--mount media=/mnt/media] [-i]
1nas-tools app down ./app [--remove-files]
```

---

## 运维与配置

### 环境变量与监听范围

| 环境变量 | 说明 | 默认值 |
| --- | --- | --- |
| `PANEL_DATA_DIR` | 数据根目录（数据库、应用配置、备份等） | 直接运行为 `./data`，Docker 为 `/data`（Docker 下须为绝对路径） |
| `PANEL_PORT` | HTTP 监听端口 | `9080` |
| `PANEL_BIND_ADDR` | HTTP 监听网卡地址 | `0.0.0.0`（局域网可访问） |
| `PANEL_CONFIG` | YAML 配置文件路径 | 未指定时依次尝试 `./config.yaml` 与 `/data/config.yaml` |

若通过反向代理暴露服务、希望面板**仅限本机访问**：
- **一键脚本 / 二进制**：设置 `PANEL_BIND_ADDR=127.0.0.1`（写入 `/etc/1nas-tools/panel.env` 或环境变量），或安装时传入 `install --bind 127.0.0.1`。
- **Docker Compose**：在 `.env` 中设置 `PANEL_BIND_IP=127.0.0.1`。

### 目录布局说明

`install.sh` 默认目录如下（可通过 `--prefix`、`--data-dir` 自定义；实际生效路径可在面板「设置 › 关于本机」随时查看与复制）：

| 目录角色 | 默认路径 | 说明 |
| --- | --- | --- |
| **程序目录** | `/opt/1nas-tools` | 存放面板可执行文件 `bin/1nas-tools` |
| **配置目录** | `/etc/1nas-tools` | 存放环境配置 `panel.env` 与安装记录 `install.conf` |
| **数据目录** | `/var/lib/1nas-tools` | Docker 部署时由 `.env` 中的 `DATA_DIR` 决定 |

数据目录内部结构：

| 子路径 | 用途说明 |
| --- | --- |
| `panel.db` | SQLite 主数据库（用户、会话、设置、实例与审计记录） |
| `secret.key` | 实例主密钥（用于加密应用的敏感环境变量） |
| `catalog/builtin/`、`catalog/remote/` | 内嵌离线应用目录与远程签名热更新目录 |
| `compose/<实例ID>/` | 各已部署应用的 `compose.yaml` 与环境配置 |
| `appdata/` | 默认应用持久化数据目录（可在设置助理或应用部署时指向大盘） |
| `backups/` | 时间机器应用备份归档与元数据 |
| `tasks/`、`updates/` | 异步任务执行日志、面板自更新状态与回滚历史 |

### 软件更新与自动回滚

- **签名检查更新**：默认开启（启动 2 分钟后首次检查，此后每 6 小时检查一次），也可在「设置 › 软件更新」手动检查。仅接受通过内置公钥 Ed25519 验签的发布清单，第三方镜像站无法篡改升级包。
- **在线一键更新**：支持由 `systemd` 托管的直接安装与可自识别容器的 Docker 安装。升级后 60 秒内若 `/healthz` 未通过，自动回滚至升级前版本；面板重启期间已部署的业务容器保持运行不中断。
- **维护时段自动更新**：默认关闭（默认窗口 `03:00–05:00`），开启后仅在维护时段升级正式版；遇到跨主版本变更（`0.x` 阶段为跨次版本）或同版本曾升级失败时会自动暂停并等待人工确认。

### 原生安装与 Docker 部署互迁

`install.sh` 支持在原生 `systemd` 与 Docker Compose 两种部署形态之间无损迁移数据与实例，迁移期间已运行的业务容器不中断：

```bash
# Docker 部署 → 原生 systemd 部署
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --to native

# 原生 systemd 部署 → Docker 部署（--compose-dir 必填，绝对路径）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --to docker --compose-dir /srv/1nas-tools

# 迁移后如需一键回退或清理旧部署残留
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --rollback
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/install.sh | sudo sh -s -- migrate --cleanup
```

---

## 文档与贡献

### 本地开发常用命令

```bash
make test                            # 运行全部 Go 单元测试
make web-build                       # 安装前端依赖并执行 TypeScript 类型检查 + Vite 生产构建
make build                           # 编译当前宿主架构二进制到 bin/1nas-tools
go run ./cmd/catalogctl validate     # 校验全部 198 款内置应用元数据、Compose 渲染与 SVG 图标规范
go run ./cmd/catalogctl docs         # 根据 catalog/ 自动同步 catalog/APPS.md 与 README 速查表
go run ./cmd/catalogctl site         # 构建 GitHub Pages 静态在线应用目录（输出至 dist/site）
```

### 仓库文档导航

| 文档 | 内容说明 |
| --- | --- |
| [catalog/APPS.md](catalog/APPS.md) | 全部 198 款内置应用完整清单（含图标、CLI ID、默认端口、架构与内存要求） |
| [catalog/README.md](catalog/README.md) | 应用目录结构、`app.yaml` 字段约束与第三方图标许可明细 |
| [docs/dev/catalog-contributing.md](docs/dev/catalog-contributing.md) | 应用商城投稿指南：新增/更新应用包规范、本地 `catalogctl` 校验与自动发布流程 |
| [docs/dev/architecture.md](docs/dev/architecture.md) | 系统架构说明：Go 包分层职责、启动链路、任务引擎与安全边界 |
| [docs/dev/api.md](docs/dev/api.md) | HTTP REST API 与 SSE 实时事件流接口契约 |
| [docs/dev/release.md](docs/dev/release.md) | 版本发布、Ed25519 签名与多架构镜像构建流程 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 代码与文档贡献须知、开发环境与 PR 规范 |
| [SECURITY.md](SECURITY.md) | 安全漏洞私密报告渠道、支持版本策略与重点关注范围 |

---

## 许可协议

1NAS-TOOLS 源码以 [**PolyForm Noncommercial License 1.0.0**](LICENSE) 授权发布：

- **允许**：个人用户与非商业组织免费使用、阅读源码、修改及非商业再分发。
- **禁止**：**任何形式的商业用途**，包括但不限于出售本软件、预装硬件商业售卖，或基于本软件对外提供收费托管与商业技术服务（该协议不属于 OSI 定义的开源许可证）。

应用商城内收录的第三方应用镜像、名称与矢量图标归各自上游项目所有并沿用其原始许可证，完整来源与版权声明见 [NOTICE](NOTICE) 与 [catalog/README.md](catalog/README.md)。

---

## 社区与致谢

感谢 [**LINUX DO**](https://linux.do) 社区（*真诚、友善、团结、专业，共建你我引以为荣之社区*）提供的开源技术交流氛围与佬友们的反馈支持。
