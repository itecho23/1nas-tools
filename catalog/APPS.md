# 1NAS-TOOLS 完整应用目录（198 款）

> 目录版本：`2026.12.2` · 共 **10 大分类、198 款**开箱即用的 Docker Compose 应用。  
> 想按关键词/架构交互式筛选并一键复制部署命令？可访问 [**在线应用目录（GitHub Pages）**](https://itecho23.github.io/1nas-tools/)；返回项目首页见 [**README.md**](../README.md)，模板规范与图标许可见 [**catalog/README.md**](README.md)。

## 无面板一键部署用法

下表第二列 **`CLI ID`** 即为无面板单应用 CLI 使用的 `<应用ID>`（标注 `⚠️` 的应用包含高权限声明，交互确认或加 `-y` 即可）：

```bash
# 查看应用端口、挂载目录、环境变量与权限风险
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- info <应用ID>

# 无需部署 1NAS-TOOLS 面板，直接独立启动单个应用（自动处理端口冲突与随机密钥）
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- up <应用ID> --dir /srv/<应用ID>

# 在终端中按本机架构或关键词筛选可安装应用
curl -fsSL https://raw.githubusercontent.com/itecho23/1nas-tools/main/deploy/app.sh | sh -s -- list --arch auto
```

## 分类导航

[影音娱乐 (25)](#cat-media) · [下载工具 (14)](#cat-downloads) · [网络与代理 (20)](#cat-network) · [存储网盘 (23)](#cat-storage) · [效率办公 (30)](#cat-productivity) · [监控运维 (14)](#cat-monitoring) · [AI 与自动化 (19)](#cat-automation) · [智能家居与生活 (22)](#cat-home) · [安全与密钥 (7)](#cat-security) · [实用工具 (24)](#cat-tools)

---

<a id="cat-media"></a>

## 影音娱乐（`media` · 25 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/8mb-local/icon.svg" width="20" height="20" align="absmiddle"> [**8mb.local**](https://github.com/JMS1717/8mb.local) | `8mb-local` | `142` | `8001` | amd64 · ≥1G | 自托管本地视频压缩工具，基于 FFmpeg 提供简洁网页界面，可将大视频批量压缩至指定体积，无需上传云端。 |
| <img src="apps/audiobookshelf/icon.svg" width="20" height="20" align="absmiddle"> [**Audiobookshelf**](https://github.com/advplyr/audiobookshelf) | `audiobookshelf` | `2.17.5` | `13378` | amd64/arm64 · ≥256M | 自托管有声书与播客库，支持元数据刮削、多用户进度同步与移动 App 播放。 |
| <img src="apps/bazarr/icon.svg" width="20" height="20" align="absmiddle"> [**Bazarr**](https://github.com/morpheus65535/bazarr) | `bazarr` | `1.6.2` | `6767` | amd64/arm64 · ≥256M | 面向 Sonarr 与 Radarr 的自动化字幕管理工具，可按语言偏好自动搜索、下载、时间轴同步与升级影视字幕。 |
| <img src="apps/calibre-web/icon.svg" width="20" height="20" align="absmiddle"> [**Calibre-Web**](https://github.com/janeczku/calibre-web) | `calibre-web` | `0.6.27` | `8083` | amd64/arm64 · ≥256M | 基于 Calibre 书库的自托管电子书管理与在线阅读器，支持元数据编辑、OPDS 订阅、多用户权限与格式下载。 |
| <img src="apps/emby/icon.svg" width="20" height="20" align="absmiddle"> [**Emby**](https://emby.media/) | `emby` | `4.10.3` | `8096` | amd64/arm64 · ≥1G | 全功能家庭媒体中心，自动刮削电影、剧集、音乐与相册元数据，支持多端串流播放、直播电视与视频转码。 |
| <img src="apps/fireshare/icon.svg" width="20" height="20" align="absmiddle"> [**Fireshare**](https://github.com/ShaneIsrael/fireshare) | `fireshare` | `1.9.0-lite` | `8085` | amd64/arm64 · ≥512M | 自托管视频与图片分享平台，支持自动扫描媒体库、生成缩略图并通过专属短链分享游戏剪辑与视频。 |
| <img src="apps/foldergram/icon.svg" width="20" height="20" align="absmiddle"> [**Foldergram**](https://github.com/foldergram/foldergram) | `foldergram` | `1.4.2` | `4141` | amd64/arm64 · ≥512M | 类 Instagram 风格的自托管照片与视频相册，直接扫描本地文件夹生成信息流与短视频视图，并可选只读接入 Immich。 |
| <img src="apps/immich/icon.svg" width="20" height="20" align="absmiddle"> [**Immich**](https://github.com/immich-app/immich) | `immich` | `2.5.6` | `2283` | amd64/arm64 · ≥2G | 自托管的照片与视频备份相册，支持移动端自动同步、人脸识别、智能搜索与共享相册，是私有化云相册方案。 |
| <img src="apps/jellyfin/icon.svg" width="20" height="20" align="absmiddle"> [**Jellyfin**](https://github.com/jellyfin/jellyfin) | `jellyfin` ⚠️ | `10.10.3` | `8096` | amd64/arm64 · ≥1G | 开源媒体服务器，为电影、剧集与音乐提供统一的浏览、转码和播放体验。 |
| <img src="apps/jellyseerr/icon.svg" width="20" height="20" align="absmiddle"> [**Jellyseerr**](https://github.com/seerr-team/seerr) | `jellyseerr` | `3.5.2` | `5055` | amd64/arm64 · ≥512M | 面向 Jellyfin、Plex 和 Emby 的影视片单请求中心（Seerr），支持影片发现、审批队列与 Sonarr/Radarr 自动联动。 |
| <img src="apps/komga/icon.svg" width="20" height="20" align="absmiddle"> [**Komga**](https://github.com/gotson/komga) | `komga` | `1.19.0` | `25600` | amd64/arm64 · ≥512M | 漫画、杂志与电子书服务器，自动识别 CBZ/CBR/PDF，支持 OPDS 与 Tachiyomi 阅读。 |
| <img src="apps/moviepilot/icon.svg" width="20" height="20" align="absmiddle"> [**MoviePilot**](https://github.com/jxxghp/MoviePilot) | `moviepilot` ⚠️ | `2.6.1` | `3000` | amd64/arm64 · ≥512M | 影视自动化管理器，自动完成订阅、下载、刮削、整理与媒体库联动。 |
| <img src="apps/navidrome/icon.svg" width="20" height="20" align="absmiddle"> [**Navidrome**](https://github.com/navidrome/navidrome) | `navidrome` | `0.54.3` | `4533` | amd64/arm64 · ≥256M | 轻量音乐流媒体服务器，兼容 Subsonic 协议，为整个音乐库提供网页与移动端播放。 |
| <img src="apps/overseerr/icon.svg" width="20" height="20" align="absmiddle"> [**Overseerr**](https://github.com/sct/overseerr) | `overseerr` | `1.35.0` | `5055` | amd64/arm64 · ≥512M | 面向 Plex 的影音点播与发现管理平台，支持用户请求审批、新片探索，并联动 Sonarr 与 Radarr 自动下载入库。 |
| <img src="apps/photoprism/icon.svg" width="20" height="20" align="absmiddle"> [**PhotoPrism**](https://github.com/photoprism/photoprism) | `photoprism` | `261029` | `2342` | amd64/arm64 · ≥2G | AI 驱动的自托管照片库，支持人脸识别、场景自动分类、地图检索、RAW 预览与家庭相册分享。 |
| <img src="apps/pigallery2/icon.svg" width="20" height="20" align="absmiddle"> [**PiGallery2**](https://github.com/bpatrik/pigallery2) | `pigallery2` | `3.8.0` | `8280` | amd64/arm64 · ≥512M | 轻量高速的自托管照片与视频相册，直接按现有目录结构呈现画廊，支持缩略图生成、地图位置、元数据检索与加密分享。 |
| <img src="apps/plex/icon.svg" width="20" height="20" align="absmiddle"> [**Plex**](https://www.plex.tv/) | `plex` | `1.43.6` | `32400` | amd64/arm64 · ≥1G | 功能完善的个人媒体服务器，自动刮削影视海报、简介与字幕，支持将电影、剧集和音乐串流至电视、手机与网页客户端。 |
| <img src="apps/questarr/icon.svg" width="20" height="20" align="absmiddle"> [**Questarr**](https://github.com/Doezer/Questarr) | `questarr` | `1.6.0` | `5000` | amd64/arm64 · ≥512M | 类 *arr 风格的自托管游戏库管理工具，支持游戏发现、元数据追踪、索引器搜索并与下载客户端联动。 |
| <img src="apps/romarr/icon.svg" width="20" height="20" align="absmiddle"> [**ROMarr**](https://github.com/BlizzHacker/romarr) | `romarr` | `1.21.6` | `6868` | amd64/arm64/arm · ≥256M | 类 *arr 风格的游戏 ROM 自动化管理工具，联动索引器与下载客户端搜寻、评分并按平台归档游戏库。 |
| <img src="apps/shelfmark/icon.svg" width="20" height="20" align="absmiddle"> [**Shelfmark**](https://github.com/calibrain/shelfmark) | `shelfmark` | `1.8.0` | `8084` | amd64/arm64 · ≥512M | 自托管电子书与有声书搜索下载工具，支持聚合元数据检索与队列管理，可直接导入 Calibre-Web 或 Audiobookshelf 书库。 |
| <img src="apps/slink/icon.svg" width="20" height="20" align="absmiddle"> [**Slink**](https://github.com/andrii-kryvoviaz/slink) | `slink` | `1.14.6` | `3000` | amd64/arm64 · ≥512M | 注重隐私的自托管图床与图片分享平台，支持相册整理、短链接、密码保护、定时过期，以及上传自动压缩和清除 EXIF 信息。 |
| <img src="apps/stremio/icon.svg" width="20" height="20" align="absmiddle"> [**Stremio**](https://github.com/Stremio/server-docker) | `stremio` | `4.23.0` | `12470` `11470` | amd64/arm64/arm · ≥512M | 自托管 Stremio 后端流媒体与转码服务端，为 Stremio 桌面端、网页端及社区插件提供本地流媒体接入点。 |
| <img src="apps/swingmusic/icon.svg" width="20" height="20" align="absmiddle"> [**Swing Music**](https://github.com/swingmx/swingmusic) | `swingmusic` | `3.0.0` | `1970` | amd64/arm64 · ≥512M | 现代界面自托管本地音乐流媒体播放器，支持自动读取元数据、专辑与歌手视图、歌单管理、无缝播放及每日推荐歌单。 |
| <img src="apps/tautulli/icon.svg" width="20" height="20" align="absmiddle"> [**Tautulli**](https://github.com/Tautulli/Tautulli) | `tautulli` | `2.19.1` | `8181` | amd64/arm64 · ≥256M | 面向 Plex 媒体服务器的监控与统计面板，提供实时播放流状态、观影历史、媒体库分析及新片入库与异常告警通知。 |
| <img src="apps/wizarr/icon.svg" width="20" height="20" align="absmiddle"> [**Wizarr**](https://github.com/wizarrrr/wizarr) | `wizarr` | `2026.12.0` | `5690` | amd64/arm64 · ≥256M | 面向 Plex、Jellyfin、Emby 等媒体服务器的自动邀请与用户引导系统，通过链接轻松分享媒体库。 |

<a id="cat-downloads"></a>

## 下载工具（`downloads` · 14 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/autobrr/icon.svg" width="20" height="20" align="absmiddle"> [**autobrr**](https://github.com/autobrr/autobrr) | `autobrr` | `1.92.0` | `7474` | amd64/arm64/arm · ≥128M | 轻量级种子自动化抓取工具，实时监听站点 IRC 公告与 RSS，按规则过滤并推送至 qBittorrent、Sonarr 等客户端。 |
| <img src="apps/bitmagnet/icon.svg" width="20" height="20" align="absmiddle"> [**Bitmagnet**](https://github.com/bitmagnet-io/bitmagnet) | `bitmagnet` | `0.10.1` | `3333` | amd64/arm64/arm · ≥1G | 自托管的 BitTorrent 索引器与 DHT 爬虫搜索引擎，支持自动分类、网页检索及对接 Radarr/Sonarr 等工具。 |
| <img src="apps/cloud-torrent/icon.svg" width="20" height="20" align="absmiddle"> [**Cloud Torrent**](https://github.com/jpillora/cloud-torrent) | `cloud-torrent` | `0.0.0-2ae384f5f4b5` | `3000` | amd64 · ≥128M | 轻量级自托管 BitTorrent 下载器，提供简洁 Web 界面，支持磁力链接、种子上传、文件筛选与边下边播。 |
| <img src="apps/deluge/icon.svg" width="20" height="20" align="absmiddle"> [**Deluge**](https://deluge-torrent.org/) | `deluge` | `2.2.0` | `8112` | amd64/arm64 · ≥256M | 轻量跨平台 BitTorrent 下载客户端，提供 Web UI、插件生态、远程管理与限速调度，适合 NAS 长期做种。 |
| <img src="apps/downtify/icon.svg" width="20" height="20" align="absmiddle"> [**Downtify**](https://github.com/henriquesebastiao/downtify) | `downtify` | `3.15.0` | `8000` | amd64/arm64 · ≥512M | 自托管音乐与歌单下载工具，支持拉取 Spotify 曲目并自动补全封面与元数据，提供队列与历史管理面板。 |
| <img src="apps/jackett/icon.svg" width="20" height="20" align="absmiddle"> [**Jackett**](https://github.com/Jackett/Jackett) | `jackett` | `0.25.97` | `9117` | amd64/arm64 · ≥256M | 开源 BT 种子索引代理服务，聚合数百个公开与私有站点并提供标准 Torznab 接口，可与 Sonarr、Radarr 等联动自动化下载。 |
| <img src="apps/metube/icon.svg" width="20" height="20" align="absmiddle"> [**MeTube**](https://github.com/alexta69/metube) | `metube` | `2024.11.6` | `8081` | amd64/arm64 · ≥256M | 基于 yt-dlp 的网页版视频下载器，粘贴链接即可下载 B 站、YouTube 等站点视频到本地目录。 |
| <img src="apps/pinchflat/icon.svg" width="20" height="20" align="absmiddle"> [**Pinchflat**](https://github.com/kieraneglin/pinchflat) | `pinchflat` | `2025.6.6` | `8945` | amd64/arm64 · ≥512M | 基于 yt-dlp 的 YouTube 频道与播放列表定时下载工具，自动刮削元数据并整理目录，可直接对接 Plex、Jellyfin 与播客 RSS。 |
| <img src="apps/pyload-ng/icon.svg" width="20" height="20" align="absmiddle"> [**pyLoad**](https://github.com/pyload/pyload) | `pyload-ng` | `0.5.0` | `8000` | amd64/arm64 · ≥256M | 轻量级网络文件与网盘下载管理器，支持多站点插件、队列调度、自动重试与 Web 后台管理。 |
| <img src="apps/qbittorrent/icon.svg" width="20" height="20" align="absmiddle"> [**qBittorrent**](https://github.com/qbittorrent/qBittorrent) | `qbittorrent` | `4.6.7` | `8080` | amd64/arm64 · ≥256M | 轻量级 BitTorrent 客户端，提供 Web UI、队列、限速与 RSS 管理，适合家庭下载机。 |
| <img src="apps/qbitwebui/icon.svg" width="20" height="20" align="absmiddle"> [**qbitwebui**](https://github.com/mkbula/qbitwebui) | `qbitwebui` | `2.45.0` | `3000` | amd64/arm64 · ≥256M | 现代化的 qBittorrent 多实例网页管理界面，适配移动端，支持实时种子监控、交叉做种与 Prowlarr 集成。 |
| <img src="apps/sabnzbd/icon.svg" width="20" height="20" align="absmiddle"> [**SABnzbd**](https://github.com/sabnzbd/sabnzbd) | `sabnzbd` | `5.1.3` | `8080` | amd64/arm64 · ≥512M | 开源 Usenet 自动化下载客户端，支持队列管理、PAR2 校验修复、自动解压并与 Sonarr/Radarr 联动。 |
| <img src="apps/transmission/icon.svg" width="20" height="20" align="absmiddle"> [**Transmission**](https://github.com/transmission/transmission) | `transmission` | `4.0.6` | `51413` `51414` `9091` | amd64/arm64 · ≥128M | 轻量稳定的 BitTorrent 客户端，内置 Web UI，适合长期挂机做种与 RSS 自动下载。 |
| <img src="apps/transmission-dufs/icon.svg" width="20" height="20" align="absmiddle"> [**Transmission + Dufs**](https://github.com/transmission/transmission) | `transmission-dufs` | `4.1.4` | `5000` `9091` | amd64/arm64 · ≥256M | 集成 Transmission 与 Dufs 的 BT 下载套件，支持网页管理种子并通过同一账号在线浏览或下载文件。 |

<a id="cat-network"></a>

## 网络与代理（`network` · 20 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/adguard-home/icon.svg" width="20" height="20" align="absmiddle"> [**AdGuard Home**](https://github.com/AdguardTeam/AdGuardHome) | `adguard-home` | `0.107.52` | `53` `3000` | amd64/arm64/arm · ≥128M | 全网络广告与追踪拦截的 DNS 服务器，提供查询日志、过滤规则与家长控制。 |
| <img src="apps/c0mpute/icon.svg" width="20" height="20" align="absmiddle"> [**c0mpute**](https://github.com/profullstack/c0mpute) | `c0mpute` | `0.3.103` | `8080` | amd64/arm64 · ≥2G | 去中心化算力网络 c0mpute 的工作节点，贡献本机算力执行 AI 推理、语音与转码任务，并提供本地状态管理界面。 |
| <img src="apps/cloudflared/icon.svg" width="20" height="20" align="absmiddle"> [**Cloudflared**](https://github.com/cloudflare/cloudflared) | `cloudflared` | `2026.12.0` | `20241` | amd64/arm64 · ≥128M | Cloudflare Tunnel 内网穿透客户端，无需公网 IP 或开放防火墙端口即可通过零信任加密隧道安全发布本地服务。 |
| <img src="apps/databag/icon.svg" width="20" height="20" align="absmiddle"> [**Databag**](https://github.com/balzack/databag) | `databag` | `0.1.18` | `7000` | amd64/arm64 · ≥256M | 轻量自托管的联邦式即时通讯服务，支持端到端加密、话题群聊与音视频通话，无需外部数据库。 |
| <img src="apps/ddns-go/icon.svg" width="20" height="20" align="absmiddle"> [**DDNS-Go**](https://github.com/jeessy/ddns-go) | `ddns-go` ⚠️ | `6.7.7` | `9876` | amd64/arm64/arm · ≥64M | 自动把公网 IP 同步到域名解析，支持阿里云、腾讯云、Cloudflare 等主流 DNS 服务商。 |
| <img src="apps/element/icon.svg" width="20" height="20" align="absmiddle"> [**Element**](https://github.com/element-hq/element-web) | `element` | `1.12.36` | `8087` | amd64/arm64 · ≥128M | 开源 Matrix 网页聊天客户端，支持端到端加密聊天室、社区空间与音视频通话，可连接公有或自建 Synapse 服务器。 |
| <img src="apps/gupt/icon.svg" width="20" height="20" align="absmiddle"> [**GUPT**](https://github.com/besoeasy/gupt) | `gupt` | `2026.11.30` | `8000` | amd64/arm64 · ≥128M | 基于 Nostr 协议的无服务器端到端加密聊天客户端，支持私聊、群组、笔记分享与浏览器 WebRTC 音视频通话。 |
| <img src="apps/librespeed/icon.svg" width="20" height="20" align="absmiddle"> [**LibreSpeed**](https://github.com/librespeed/speedtest) | `librespeed` | `6.3.1` | `8080` | amd64/arm64/arm · ≥128M | 开源无追踪的自托管网络测速工具，在浏览器中即可测试局域网或宽带的下载、上传速率、延迟与抖动。 |
| <img src="apps/networking-toolbox/icon.svg" width="20" height="20" align="absmiddle"> [**Networking Toolbox**](https://github.com/Lissy93/networking-toolbox) | `networking-toolbox` | `1.6.0` | `3000` | amd64/arm64 · ≥256M | 集成上百款网络诊断与计算工具的自托管工具箱，支持子网划分、CIDR 计算、DNS 查询、TLS 证书检测与连通性排查。 |
| <img src="apps/nginx-proxy-manager/icon.svg" width="20" height="20" align="absmiddle"> [**Nginx Proxy Manager**](https://github.com/NginxProxyManager/nginx-proxy-manager) | `nginx-proxy-manager` ⚠️ | `2.11.3` | `81` | amd64/arm64 · ≥512M | 可视化反向代理与免费 SSL 证书管理，用界面轻松把域名转发到内网服务。 |
| <img src="apps/nostrudel/icon.svg" width="20" height="20" align="absmiddle"> [**noStrudel**](https://github.com/hzrd149/nostrudel) | `nostrudel` | `1.1.0` | `8093` | amd64/arm64 · ≥256M | 去中心化 Nostr 协议网页客户端，支持浏览发布动态、私信、列表管理与闪电网络打赏，内置 CORS 代理方便连接中继。 |
| <img src="apps/ntfy/icon.svg" width="20" height="20" align="absmiddle"> [**ntfy**](https://github.com/binwiederhier/ntfy) | `ntfy` | `2.38.3` | `8095` | amd64/arm64/arm · ≥128M | 轻量自托管 HTTP 推送通知服务，通过简单 PUT/POST 请求即可向手机、桌面与网页实时发送脚本、监控和自动化告警。 |
| <img src="apps/nuvirahub/icon.svg" width="20" height="20" align="absmiddle"> [**NuviraHub**](https://github.com/nuvira-hub/nuvira) | `nuvirahub` | `0.99.1` | `21216` | amd64/arm64 · ≥128M | 自托管 NuviraHub 远程桌面信令与中继服务器，支持跨平台客户端优先直连并在受限网络下自动中继。 |
| <img src="apps/remmina/icon.svg" width="20" height="20" align="absmiddle"> [**Remmina**](https://gitlab.com/Remmina/Remmina) | `remmina` | `1.4.43` | `3001` | amd64/arm64 · ≥1G | 基于浏览器的容器化 Remmina 远程桌面客户端，支持 RDP、VNC、SSH 与 SPICE 协议及会话配置持久化。 |
| <img src="apps/snapdrop/icon.svg" width="20" height="20" align="absmiddle"> [**Snapdrop**](https://github.com/RobinLinus/snapdrop) | `snapdrop` | `version-b8b78cc2` | `8085` | amd64/arm64 · ≥128M | 类苹果 AirDrop 的局域网跨平台文件互传工具，同一网络下打开浏览器即可发现设备并点对点收发文件，无需注册或安装客户端。 |
| <img src="apps/snort/icon.svg" width="20" height="20" align="absmiddle"> [**Snort**](https://github.com/v0l/snort) | `snort` | `0.3.0` | `8080` | amd64/arm64 · ≥64M | 轻量快速的 Nostr 去中心化社交网络 Web 客户端，支持连接多个中继节点浏览动态、发帖互动、私信及闪电网络打赏。 |
| <img src="apps/thelounge/icon.svg" width="20" height="20" align="absmiddle"> [**The Lounge**](https://thelounge.chat) | `thelounge` | `4.5.2` | `9000` | amd64/arm64/arm · ≥256M | 现代自托管网页 IRC 客户端，支持离线保持在线连接、消息历史同步、链接预览与推送提醒，适配桌面与移动端。 |
| <img src="apps/web-check/icon.svg" width="20" height="20" align="absmiddle"> [**Web-Check**](https://github.com/Lissy93/web-check) | `web-check` | `2.4.7` | `3000` | amd64/arm64 · ≥512M | 一站式网站安全与网络诊断面板，支持检测 SSL 证书、DNS、HTTP 响应头、WHOIS 及技术栈等三十余项指标。 |
| <img src="apps/wireguard/icon.svg" width="20" height="20" align="absmiddle"> [**WireGuard**](https://github.com/wg-easy/wg-easy) | `wireguard` ⚠️ | `15` | `51821` | amd64/arm64 · ≥256M | 基于 wg-easy 的 WireGuard VPN 服务端与 Web 管理面板，支持一键增删客户端、生成二维码与远程安全访问内网。 |
| <img src="apps/zoraxy/icon.svg" width="20" height="20" align="absmiddle"> [**Zoraxy**](https://github.com/tobychui/zoraxy) | `zoraxy` | `3.3.5` | `8000` | amd64/arm64 · ≥256M | Go 编写的可视化 HTTP/HTTPS 反向代理管理器，支持自动签发续期 SSL 证书、流量路由、TCP/UDP 转发与访问控制。 |

<a id="cat-storage"></a>

## 存储网盘（`storage` · 23 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/archivebox/icon.svg" width="20" height="20" align="absmiddle"> [**ArchiveBox**](https://github.com/ArchiveBox/ArchiveBox) | `archivebox` | `0.0.0-f63170551ec4` | `5797` | amd64/arm64 · ≥1G | 自托管网页归档与离线备份工具，支持将书签和网页保存为 HTML、PDF、截图与文本快照，防止链接失效。 |
| <img src="apps/drivepanel/icon.svg" width="20" height="20" align="absmiddle"> [**DrivePanel**](https://github.com/pctecnikk/drivepanel) | `drivepanel` | `1.0.9` | `8090` | amd64/arm64/arm · ≥256M | 轻量级自托管个人云盘，支持文件分片上传、媒体预览、多用户配额、链接分享与 WebDAV 手机相册备份。 |
| <img src="apps/dropgate-server/icon.svg" width="20" height="20" align="absmiddle"> [**Dropgate Server**](https://github.com/diamonddigitaldev/Dropgate) | `dropgate-server` | `3.0.13` | `52443` | amd64/arm64 · ≥256M | 注重隐私的自托管临时文件分享服务，支持端到端加密上传、阅后即焚定时过期与浏览器点对点（P2P）直传。 |
| <img src="apps/dufs/icon.svg" width="20" height="20" align="absmiddle"> [**Dufs**](https://github.com/sigoden/dufs) | `dufs` | `0.47.0` | `5000` | amd64/arm64/arm · ≥64M | Rust 编写的极轻文件服务器，支持网页拖拽上传、全文搜索、打包下载与 WebDAV 挂载，默认启用账号认证保护。 |
| <img src="apps/duplicati/icon.svg" width="20" height="20" align="absmiddle"> [**Duplicati**](https://github.com/duplicati/duplicati) | `duplicati` | `2.4.1` | `8200` | amd64/arm64 · ≥512M | 开源增量加密备份客户端，支持 AES-256 加密、数据去重与定时策略，可备份至本地、SFTP、WebDAV 及各类云存储。 |
| <img src="apps/filebrowser/icon.svg" width="20" height="20" align="absmiddle"> [**FileBrowser**](https://github.com/filebrowser/filebrowser) | `filebrowser` | `2.31.2` | `8088` | amd64/arm64/arm · ≥128M | 轻量网页文件管理器，支持上传下载、在线预览、多用户权限与分享链接，适合管理共享目录。 |
| <img src="apps/filex/icon.svg" width="20" height="20" align="absmiddle"> [**filex**](https://github.com/BRF-Tech/filex) | `filex` | `0.62.1` | `5212` | amd64/arm64 · ≥512M | 现代化自托管文件管理与网盘工具，统一管理本地目录及 S3、SFTP、WebDAV、FTP、SMB 存储并支持外链分享。 |
| <img src="apps/gitea-mirror/icon.svg" width="20" height="20" align="absmiddle"> [**Gitea Mirror**](https://github.com/RayLabsHQ/gitea-mirror) | `gitea-mirror` | `3.68.3` | `4321` | amd64/arm64 · ≥256M | 定时将 GitHub 公开与私有仓库镜像备份至自建 Gitea 或 Forgejo，支持同步议题、PR、Wiki、发布版本与 Git LFS。 |
| <img src="apps/influxdb/icon.svg" width="20" height="20" align="absmiddle"> [**InfluxDB**](https://github.com/influxdata/influxdb) | `influxdb` | `2.10.1` | `8086` | amd64/arm64 · ≥512M | 高性能开源时序数据库，专为物联网传感器、监控指标与实时事件分析设计，自带 Web 控制台并可对接 Grafana。 |
| <img src="apps/mariadb/icon.svg" width="20" height="20" align="absmiddle"> [**MariaDB**](https://github.com/MariaDB/server) | `mariadb` | `13.1.2` | `3306` | amd64/arm64 · ≥512M | 高性能开源关系型数据库，高度兼容 MySQL 协议与工具生态，适合作为 WordPress、Nextcloud 等自托管应用的后端存储。 |
| <img src="apps/minio/icon.svg" width="20" height="20" align="absmiddle"> [**MinIO**](https://github.com/minio/minio) | `minio` | `RELEASE.2026-08-04T00-00-00Z` | `9000` `9001` | amd64/arm64 · ≥512M | 高性能开源 S3 兼容对象存储服务，内置 Web 管理控制台，支持存储桶管理、权限控制与多客户端备份接入。 |
| <img src="apps/mongodb/icon.svg" width="20" height="20" align="absmiddle"> [**MongoDB**](https://github.com/mongodb/mongo) | `mongodb` | `9.0.8` | `27017` | amd64/arm64 · ≥512M | 流行开源 NoSQL 文档数据库，采用灵活的 JSON 文档模型，支持索引、聚合查询与副本集，适合现代应用与数据分析后端。 |
| <img src="apps/nextcloud/icon.svg" width="20" height="20" align="absmiddle"> [**Nextcloud**](https://github.com/nextcloud/server) | `nextcloud` | `34.0.6` | `8092` | amd64/arm64 · ≥1G | 开源私有云盘与协同办公平台，支持多端文件同步、在线分享、日历联系人管理以及丰富的插件生态。 |
| <img src="apps/openlist/icon.svg" width="20" height="20" align="absmiddle"> [**OpenList**](https://github.com/OpenListTeam/OpenList) | `openlist` | `4.0.0` | `5244` | amd64/arm64/arm · ≥256M | 支持多种存储驱动的文件列表与 WebDAV 网关，用于聚合网盘和本地目录。 |
| <img src="apps/originless/icon.svg" width="20" height="20" align="absmiddle"> [**Originless**](https://github.com/besoeasy/Originless) | `originless` | `20260917` | `3232` | amd64/arm64 · ≥512M | 基于 IPFS 的自托管匿名文件存储与托管服务，无需账号即可通过网页或 REST API 上传文件并按 CID 内容地址访问。 |
| <img src="apps/owncloud/icon.svg" width="20" height="20" align="absmiddle"> [**ownCloud**](https://github.com/owncloud/core) | `owncloud` | `10.16.8` | `8080` | amd64/arm64 · ≥1G | 开源自托管私有云盘，支持桌面与移动端文件同步、WebDAV、密码分享链接与版本管理。 |
| <img src="apps/pingvin-share/icon.svg" width="20" height="20" align="absmiddle"> [**Pingvin Share**](https://github.com/stonith404/pingvin-share) | `pingvin-share` | `1.13.0` | `3000` | amd64/arm64 · ≥512M | 自托管文件分享平台，支持生成带有效期、下载次数限制与密码保护的分享链接，适合作为私有 WeTransfer 替代方案。 |
| <img src="apps/pocketbase/icon.svg" width="20" height="20" align="absmiddle"> [**PocketBase**](https://github.com/pocketbase/pocketbase) | `pocketbase` | `0.43.0` | `8090` | amd64/arm64/arm · ≥128M | 轻量开源单文件后端服务，内置 SQLite 数据库、用户认证、文件存储、实时订阅与可视化管理后台，适合快速搭建应用后端。 |
| <img src="apps/rabta/icon.svg" width="20" height="20" align="absmiddle"> [**Rabta**](https://github.com/rabta-protocol/rabta) | `rabta` | `0.0.2` | `3232` | amd64/arm64 · ≥128M | 面向本地优先应用的自愈式同步中继服务，支持 Ed25519 签名事件、零知识加密对象存储与 P2P 节点互同步。 |
| <img src="apps/samba/icon.svg" width="20" height="20" align="absmiddle"> [**Samba**](https://github.com/dockur/samba) | `samba` | `4.23.10` | `445` | amd64/arm64/arm · ≥128M | 基于 SMB/CIFS 的局域网文件共享服务，支持 Windows、macOS 与 Linux 直接挂载访问共享目录。 |
| <img src="apps/seafile/icon.svg" width="20" height="20" align="absmiddle"> [**Seafile**](https://github.com/haiwen/seafile) | `seafile` | `14.0.11` | `8002` | amd64 · ≥1G | 高性能自托管企业与团队云盘，支持增量文件同步、资料库加密、版本控制与在线协作预览。 |
| <img src="apps/syncthing/icon.svg" width="20" height="20" align="absmiddle"> [**Syncthing**](https://github.com/syncthing/syncthing) | `syncthing` | `1.28.1` | `22000` `22001` `8384` | amd64/arm64 · ≥256M | 开源多端 P2P 文件同步工具，数据端到端加密、不经过第三方服务器，适合多台 NAS 与电脑互同步。 |
| <img src="apps/void/icon.svg" width="20" height="20" align="absmiddle"> [**Void**](https://github.com/AlphaNecron/Void) | `void` | `1` | `3000` | amd64 · ≥512M | 自托管的极简文件托管与短链接分享服务，支持拖拽上传图片与文档并生成直链，内置用户权限管理与配额控制。 |

<a id="cat-productivity"></a>

## 效率办公（`productivity` · 30 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/baikal/icon.svg" width="20" height="20" align="absmiddle"> [**Baikal**](https://github.com/sabre-io/Baikal) | `baikal` | `0.13.0` | `8091` | amd64/arm64/arm · ≥128M | 轻量级开源 CalDAV 与 CardDAV 同步服务器，提供网页后台管理，可在手机和电脑间自托管同步日历与通讯录。 |
| <img src="apps/bentopdf/icon.svg" width="20" height="20" align="absmiddle"> [**BentoPDF**](https://github.com/alam00000/bentopdf) | `bentopdf` | `2.8.12` | `8080` | amd64/arm64 · ≥64M | 隐私优先的浏览器端 PDF 工具箱，支持合并、拆分、压缩、转换与签名等处理，文件完全在本地浏览器完成无需上传。 |
| <img src="apps/dumbpad/icon.svg" width="20" height="20" align="absmiddle"> [**DumbPad**](https://github.com/DumbWareio/DumbPad) | `dumbpad` | `1.0.5` | `3000` | amd64/arm64 · ≥128M | 极简自托管在线记事本，支持 Markdown 实时渲染、多文档切换、模糊搜索与链接分享，免注册开箱即用。 |
| <img src="apps/excalidraw/icon.svg" width="20" height="20" align="absmiddle"> [**Excalidraw**](https://github.com/ozencb/excalidraw-persist) | `excalidraw` | `1.0.3` | `8084` | amd64/arm64 · ≥256M | 手绘风格的虚拟白板工具，适合绘制架构图、原型线框与头脑风暴，此自托管版本支持多画板与 SQLite 持久化。 |
| <img src="apps/flatnotes/icon.svg" width="20" height="20" align="absmiddle"> [**Flatnotes**](https://github.com/dullage/flatnotes) | `flatnotes` | `5.5.5` | `8080` | amd64/arm64 · ≥256M | 无数据库的轻量自托管 Markdown 笔记应用，笔记直接存为纯文本文件，支持全文搜索、标签、双链与所见即所得编辑。 |
| <img src="apps/foliowiki/icon.svg" width="20" height="20" align="absmiddle"> [**Folio Wiki**](https://github.com/evergreen-it-dev/folio) | `foliowiki` | `0.4.6` | `4870` | amd64/arm64 · ≥1G | 基于 Git 存储的开源团队知识库与 AI Wiki，支持多人实时协作、表格与白板，并通过 MCP 协议供 AI 代理读写。 |
| <img src="apps/forgejo/icon.svg" width="20" height="20" align="absmiddle"> [**Forgejo**](https://codeberg.org/forgejo/forgejo) | `forgejo` | `16-rootless` | `3000` | amd64/arm64 · ≥512M | 轻量级自托管 Git 代码托管平台，支持仓库管理、议题、合并请求、软件包仓库及兼容 GitHub 语法的 Actions 流水线。 |
| <img src="apps/freshrss/icon.svg" width="20" height="20" align="absmiddle"> [**FreshRSS**](https://github.com/FreshRSS/FreshRSS) | `freshrss` | `1.31.0` | `8087` | amd64/arm64 · ≥256M | 轻量高效的自托管 RSS 与 Atom 订阅聚合阅读器，支持多用户、OPML 导入导出、规则过滤、定时抓取与移动端 API。 |
| <img src="apps/gathergate/icon.svg" width="20" height="20" align="absmiddle"> [**GatherGate**](https://github.com/FAAS19/gathergate) | `gathergate` | `1.1.1` | `3080` | amd64/arm64 · ≥256M | 自托管客户文档收集门户，通过免密魔法链接清单接收上传文件，内置税号银行号校验与 AES-256-GCM 静态加密存储。 |
| <img src="apps/ghost/icon.svg" width="20" height="20" align="absmiddle"> [**Ghost**](https://github.com/TryGhost/Ghost) | `ghost` | `6.81.2` | `2368` | amd64/arm64 · ≥1G | 面向创作者的开源博客与内容发布平台，内置主题、会员订阅与邮件通讯功能，支持自托管独立站点。 |
| <img src="apps/gitea/icon.svg" width="20" height="20" align="absmiddle"> [**Gitea**](https://github.com/go-gitea/gitea) | `gitea` | `1.22.6` | `30300` | amd64/arm64/arm · ≥512M | 开箱即用的轻量自托管 Git 服务，内置代码托管、Issues、PR 与 Actions，适合个人与小型团队。 |
| <img src="apps/jotty/icon.svg" width="20" height="20" align="absmiddle"> [**Jotty**](https://github.com/fccview/jotty) | `jotty` | `1.30.0` | `3000` | amd64/arm64 · ≥512M | 轻量级自托管笔记与待办清单应用，基于本地 Markdown 文件存储，支持富文本编辑、看板进度、PGP 加密与多用户分享。 |
| <img src="apps/leafwiki/icon.svg" width="20" height="20" align="absmiddle"> [**LeafWiki**](https://github.com/perber/leafwiki) | `leafwiki` | `0.15.1` | `8080` | amd64/arm64 · ≥128M | 轻量级自托管 Markdown 知识库，采用单 Go 程序与本地文件存储，支持多级目录树、全文搜索、反向链接与角色权限管理。 |
| <img src="apps/memos/icon.svg" width="20" height="20" align="absmiddle"> [**Memos**](https://github.com/usememos/memos) | `memos` | `0.22.5` | `5230` | amd64/arm64 · ≥64M | 极简的隐私优先笔记与碎片记录工具，支持 Markdown、标签检索与公开分享，数据完全自持。 |
| <img src="apps/notediscovery/icon.svg" width="20" height="20" align="absmiddle"> [**NoteDiscovery**](https://github.com/gamosoft/NoteDiscovery) | `notediscovery` | `0.36.2` | `8000` | amd64/arm64 · ≥256M | 轻量自托管 Markdown 笔记与个人知识库，以纯文本存储笔记，支持全文检索、标签、双向链接图谱、绘图与 MCP 接入。 |
| <img src="apps/obsidian/icon.svg" width="20" height="20" align="absmiddle"> [**Obsidian**](https://obsidian.md) | `obsidian` | `1.15.1` | `3001` | amd64/arm64 · ≥1G | 在浏览器中运行的容器化 Obsidian 笔记桌面端，支持 Markdown 双向链接、关系图谱、插件与持久化笔记库。 |
| <img src="apps/onlyoffice/icon.svg" width="20" height="20" align="absmiddle"> [**ONLYOFFICE Docs**](https://github.com/ONLYOFFICE/DocumentServer) | `onlyoffice` | `10.0.0.1` | `8080` | amd64/arm64 · ≥2G | 开源在线办公文档协作服务端，高度兼容 Word、Excel 与 PowerPoint 格式，可与 Nextcloud 等网盘集成实现多人实时编辑。 |
| <img src="apps/opengist/icon.svg" width="20" height="20" align="absmiddle"> [**Opengist**](https://github.com/thomiceli/opengist) | `opengist` | `1.16.0` | `6157` | amd64/arm64 · ≥256M | 基于 Git 的自托管代码片段管理平台，类似私有版 GitHub Gist，支持语法高亮、版本历史、分叉与 HTTP/SSH 推拉。 |
| <img src="apps/paperless-ngx/icon.svg" width="20" height="20" align="absmiddle"> [**Paperless-ngx**](https://github.com/paperless-ngx/paperless-ngx) | `paperless-ngx` | `3.5.1` | `8000` | amd64/arm64 · ≥1G | 开源无纸化文档管理系统，支持扫描件 OCR 文字识别、全文检索、邮件导入与自动分类归档。 |
| <img src="apps/papra/icon.svg" width="20" height="20" align="absmiddle"> [**Papra**](https://github.com/papra-hq/papra) | `papra` | `0.0.0-d1f596a35332` | `1221` | amd64/arm64 · ≥512M | 极简开源文档归档与管理平台，支持多组织协作、标签规则、OCR 文字提取与全文检索，适合长期整理个人和家庭文档。 |
| <img src="apps/pastefy/icon.svg" width="20" height="20" align="absmiddle"> [**Pastefy**](https://github.com/interaapps/pastefy) | `pastefy` | `7.2.7` | `9999` | amd64 · ≥768M | 现代开源代码与文本剪贴板服务，支持 190 余种语言高亮、文件夹归类、加密分享、阅后即焚与 API 调用。 |
| <img src="apps/pinned/icon.svg" width="20" height="20" align="absmiddle"> [**Pinned**](https://github.com/pinned-cc/pinned) | `pinned` | `0.1.12` | `8080` | amd64/arm64 · ≥64M | 极简自托管书签管理与家庭服务导航起始页，支持嵌套文件夹归类、快速检索、浏览器导入导出与每日自动备份。 |
| <img src="apps/readeck/icon.svg" width="20" height="20" align="absmiddle"> [**Readeck**](https://codeberg.org/readeck/readeck) | `readeck` | `0.23.6` | `8000` | amd64/arm64 · ≥256M | 简洁的自托管稍后阅读与书签管理工具，自动提取网页正文，支持高亮批注、标签整理与 RSS 订阅。 |
| <img src="apps/stash/icon.svg" width="20" height="20" align="absmiddle"> [**Stash**](https://github.com/savewithstash/stash) | `stash` | `1.0.1` | `5173` | amd64/arm64 · ≥4G | 本地 AI 驱动的自托管个人收藏箱，保存链接、截图与笔记后自动分类、摘要并建立语义索引，支持基于个人资料的引用式问答。 |
| <img src="apps/stirling-pdf/icon.svg" width="20" height="20" align="absmiddle"> [**Stirling PDF**](https://github.com/Stirling-Tools/Stirling-PDF) | `stirling-pdf` | `0.36.6` | `18080` | amd64/arm64 · ≥1G | 功能齐全的本地 PDF 工具箱，支持合并拆分、加解密、OCR、格式转换，文件不出局域网。 |
| <img src="apps/super-productivity/icon.svg" width="20" height="20" align="absmiddle"> [**Super Productivity**](https://github.com/super-productivity/super-productivity) | `super-productivity` | `20.2.0` | `8086` | amd64/arm64 · ≥64M | 离线优先的开源任务与时间管理工具，集成待办清单、番茄钟、工时统计与项目管理，并支持通过 WebDAV 等方式跨设备同步。 |
| <img src="apps/thinkdashboard/icon.svg" width="20" height="20" align="absmiddle"> [**ThinkDashboard**](https://github.com/MatiasDesuu/ThinkDashboard) | `thinkdashboard` | `0.7.6` | `8080` | amd64/arm64 · ≥128M | 基于 Go 的极简自托管书签导航页，支持键盘快捷键直达、分类搜索、多页面管理与自定义深浅配色主题。 |
| <img src="apps/trilium-notes/icon.svg" width="20" height="20" align="absmiddle"> [**Trilium Notes**](https://github.com/TriliumNext/Trilium) | `trilium-notes` | `0.108.0` | `8080` | amd64/arm64/arm · ≥512M | 面向个人知识库的树形层次笔记应用（TriliumNext），支持富文本、代码笔记、白板画布、笔记克隆与全文检索。 |
| <img src="apps/wikijs/icon.svg" width="20" height="20" align="absmiddle"> [**Wiki.js**](https://github.com/Requarks/wiki) | `wikijs` | `2.5.317` | `3000` | amd64/arm64 · ≥512M | 现代开源 Wiki 知识库系统，支持 Markdown 编辑、图表绘制、全文检索、权限管理与 Git 同步备份。 |
| <img src="apps/zen/icon.svg" width="20" height="20" align="absmiddle"> [**Zen**](https://github.com/sheshbabu/zen) | `zen` | `2.0.0` | `8080` | amd64/arm64 · ≥128M | 极简高速的自托管 Markdown 笔记应用，基于本地 SQLite 存储，支持标签整理、专注视图、全文搜索与图片管理。 |

<a id="cat-monitoring"></a>

## 监控运维（`monitoring` · 14 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/beszel/icon.svg" width="20" height="20" align="absmiddle"> [**Beszel**](https://github.com/henrygd/beszel) | `beszel` | `0.21.2` | `8090` | amd64/arm64/arm · ≥128M | 轻量级服务器与容器资源监控中心，记录 CPU、内存、磁盘、网络与温度历史曲线，支持多主机集中管理与阈值告警。 |
| <img src="apps/bitwatch/icon.svg" width="20" height="20" align="absmiddle"> [**Bitwatch**](https://github.com/zapomatic/bitwatch) | `bitwatch` | `1.8.0` | `3117` | amd64/arm64 · ≥256M | 自托管比特币地址与余额实时监控面板，支持链上与内存池变动追踪、自定义标签及 Telegram 推送告警。 |
| <img src="apps/changedetection-io/icon.svg" width="20" height="20" align="absmiddle"> [**changedetection.io**](https://github.com/dgtlmoon/changedetection.io) | `changedetection-io` | `0.71.1` | `5000` | amd64/arm64/arm · ≥256M | 自托管网页变更监控与通知工具，支持 CSS/XPath 精准区域监测与价格追踪，可通过邮件、Webhook 或多平台推送告警。 |
| <img src="apps/dozzle/icon.svg" width="20" height="20" align="absmiddle"> [**Dozzle**](https://github.com/amir20/dozzle) | `dozzle` ⚠️ | `8.5.3` | `8089` | amd64/arm64 · ≥64M | 轻量实时的 Docker 容器日志查看器，网页中即可搜索与跟踪全部容器日志，无需登录别的面板。 |
| <img src="apps/gibsons-broadband-monitor/icon.svg" width="20" height="20" align="absmiddle"> [**Gibson's Broadband Monitor**](https://github.com/gibbo1973/gibsons-broadband-monitor) | `gibsons-broadband-monitor` | `0.4.1` | `8765` | amd64/arm64 · ≥256M | 自托管宽带质量监控面板，定时测试上下行速率、延迟与断网记录，提供多时段统计图表、CSV 导出及运营商 PDF 报告。 |
| <img src="apps/glances/icon.svg" width="20" height="20" align="absmiddle"> [**Glances**](https://github.com/nicolargo/glances) | `glances` ⚠️ | `5.0.0.1` | `61208` | amd64/arm64 · ≥256M | 跨平台实时系统监控面板，集中展示 CPU、内存、磁盘、网络、硬件传感器与 Docker 容器资源占用。 |
| <img src="apps/grafana/icon.svg" width="20" height="20" align="absmiddle"> [**Grafana**](https://github.com/grafana/grafana) | `grafana` | `13.3.2` | `3000` | amd64/arm64/arm · ≥512M | 开源可观测性与数据可视化平台，可接入 Prometheus、InfluxDB 与 Loki 等数据源，构建监控仪表盘与告警。 |
| <img src="apps/lunalytics/icon.svg" width="20" height="20" align="absmiddle"> [**Lunalytics**](https://github.com/KSJaay/Lunalytics) | `lunalytics` | `0.10.24` | `2308` | amd64/arm64 · ≥256M | 轻量级服务可用性与状态监控面板，支持 HTTP、TCP、Ping 与推送式检测，提供故障告警、多用户权限与公开状态页。 |
| <img src="apps/myspeed/icon.svg" width="20" height="20" align="absmiddle"> [**MySpeed**](https://github.com/gnmyt/myspeed) | `myspeed` | `1.0.9` | `5216` | amd64/arm64/arm · ≥256M | 自托管宽带测速与趋势分析面板，支持按 Cron 定时自动测速，记录下载、上传与延迟历史并提供告警通知和图表统计。 |
| <img src="apps/pi-alert/icon.svg" width="20" height="20" align="absmiddle"> [**Pi.Alert**](https://github.com/jokob-sk/NetAlertX) | `pi-alert` ⚠️ | `25.2.8` | `20211` | amd64/arm64/arm · ≥512M | 局域网设备扫描与入侵监控工具，通过 ARP 发现网络内全部主机与厂商信息，新设备接入即时告警并记录在线历史。 |
| <img src="apps/prometheus/icon.svg" width="20" height="20" align="absmiddle"> [**Prometheus**](https://github.com/prometheus/prometheus) | `prometheus` | `3.16.0` | `9090` | amd64/arm64/arm · ≥512M | 开源时序监控与告警系统，通过拉取方式采集服务器与容器指标，支持 PromQL 查询并常与 Grafana 搭配。 |
| <img src="apps/sitewatcher/icon.svg" width="20" height="20" align="absmiddle"> [**SiteWatcher**](https://github.com/NikKurkov/sitewatcher) | `sitewatcher` | `0.0.0-c66f8916f531` | `8080` | amd64/arm64 · ≥512M | 自托管网站监控面板，支持可用性、TLS 证书与域名到期检测，提供历史记录、告警推送及公开状态页。 |
| <img src="apps/solidping/icon.svg" width="20" height="20" align="absmiddle"> [**SolidPing**](https://github.com/fclairamb/solidping) | `solidping` | `0.64.0` | `4000` | amd64/arm64 · ≥256M | 单二进制自托管可用性监控平台，支持 HTTP、TCP、Ping、DNS、TLS 证书与数据库等 40 余种检测类型，内置状态页、事件管理与告警通知。 |
| <img src="apps/uptime-kuma/icon.svg" width="20" height="20" align="absmiddle"> [**Uptime Kuma**](https://github.com/louislam/uptime-kuma) | `uptime-kuma` | `1.23.16` | `3001` | amd64/arm64 · ≥256M | 自托管的可用性监控面板，支持 HTTP、TCP、Ping、DNS 与推送式心跳告警。 |

<a id="cat-automation"></a>

## AI 与自动化（`automation` · 19 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/agent-zero/icon.svg" width="20" height="20" align="absmiddle"> [**Agent Zero**](https://github.com/agent0ai/agent-zero) | `agent-zero` | `2.16` | `8085` | amd64/arm64 · ≥2G | 自托管自主 AI 智能体框架，内置 Linux 工具执行环境与网页控制台，可接入多种大模型完成自动化任务。 |
| <img src="apps/anything-llm/icon.svg" width="20" height="20" align="absmiddle"> [**AnythingLLM**](https://github.com/Mintplex-Labs/anything-llm) | `anything-llm` | `1.20.0` | `3001` | amd64/arm64 · ≥2G | 私有化 AI 对话与知识库工作空间，支持文档 RAG 检索、多工作区隔离与智能体技能，可对接本地或云端大模型。 |
| <img src="apps/appsmith/icon.svg" width="20" height="20" align="absmiddle"> [**Appsmith**](https://github.com/appsmithorg/appsmith) | `appsmith` | `2.7.3` | `8087` | amd64/arm64 · ≥2G | 开源低代码内部工具搭建平台，通过拖拽组件与 JS 查询连接各类数据库和 REST API，快速构建后台管理面板。 |
| <img src="apps/bifrost/icon.svg" width="20" height="20" align="absmiddle"> [**Bifrost**](https://github.com/maximhq/bifrost) | `bifrost` | `2.8.0` | `8080` | amd64/arm64 · ≥256M | 高性能自托管 AI 模型网关，提供统一 OpenAI 兼容接口与网页控制台，支持多服务商路由、负载均衡、故障转移与缓存。 |
| <img src="apps/budibase/icon.svg" width="20" height="20" align="absmiddle"> [**Budibase**](https://github.com/Budibase/budibase) | `budibase` | `4.3.0` | `10000` | amd64/arm64 · ≥2G | 开源低代码内部应用开发平台，可连接多种数据库与 API 快速搭建管理后台、数据看板及自动化工作流。 |
| <img src="apps/deepseek-harness/icon.svg" width="20" height="20" align="absmiddle"> [**DeepSeek Harness**](https://github.com/deepseek-ai/deepseek-harness) | `deepseek-harness` | `0.0.0-50bc18a7356f` | `3080` | amd64/arm64 · ≥2G | 开源插件化 AI 智能体工作台，可在浏览器中对话、调用工具、管理工作区文件与运行终端，支持接入多模型 API。 |
| <img src="apps/kaeso/icon.svg" width="20" height="20" align="absmiddle"> [**Kaeso**](https://github.com/logicplanes/kaeso) | `kaeso` | `0.7.7` | `8080` | amd64/arm64 · ≥2G | Rust 编写的自托管 AI 网关，将 OpenAI、Anthropic、Gemini 等模型统一为单一接口，支持项目密钥、预算限额、请求日志与 MCP 门户。 |
| <img src="apps/kwant/icon.svg" width="20" height="20" align="absmiddle"> [**kwant**](https://github.com/alexsergivan/kwant) | `kwant` | `0.9.58` | `8799` | amd64/arm64 · ≥512M | 自托管多 AI 机器人协作工作区，支持群聊分工、定时任务与结果校验，可将自有 AI 账号与文件数据保留在本地。 |
| <img src="apps/n8n/icon.svg" width="20" height="20" align="absmiddle"> [**n8n**](https://github.com/n8n-io/n8n) | `n8n` | `1.72.1` | `5678` | amd64/arm64 · ≥1G | 可视化自动化工作流平台，用拖拽节点把各类 API、消息与 NAS 服务串联成自动化流程。 |
| <img src="apps/node-red/icon.svg" width="20" height="20" align="absmiddle"> [**Node-RED**](https://github.com/node-red/node-red) | `node-red` | `5.0.10` | `1880` | amd64/arm64 · ≥256M | 基于浏览器的可视化低代码流程编排工具，通过拖拽节点串联物联网设备、MQTT、HTTP API 与各类自动化任务。 |
| <img src="apps/ollama/icon.svg" width="20" height="20" align="absmiddle"> [**Ollama**](https://github.com/ollama/ollama) | `ollama` | `0.40.21` | `11434` | amd64/arm64 · ≥4G | 本地开源大语言模型运行引擎，支持按需拉取并托管主流 LLM，提供 OpenAI 兼容 API 与文本嵌入接口。 |
| <img src="apps/omniroute/icon.svg" width="20" height="20" align="absmiddle"> [**OmniRoute**](https://github.com/cheaper-inference/OmniRoute) | `omniroute` | `3.8.54` | `20128` | amd64/arm64 · ≥1G | 自托管 AI 模型统一路由网关，通过单一 OpenAI 兼容接口聚合多服务商模型，支持故障切换、Token 压缩与用量控制。 |
| <img src="apps/open-webui/icon.svg" width="20" height="20" align="absmiddle"> [**Open WebUI**](https://github.com/open-webui/open-webui) | `open-webui` | `0.6.18` | `8080` | amd64/arm64 · ≥2G | 自托管 AI 大模型对话界面，支持对接 Ollama 与 OpenAI 兼容接口，内置文档 RAG 检索、联网搜索与多用户权限管理。 |
| <img src="apps/openchamber/icon.svg" width="20" height="20" align="absmiddle"> [**OpenChamber**](https://github.com/openchamber/openchamber) | `openchamber` | `2.9.0` | `3000` | amd64/arm64 · ≥2G | 基于浏览器的 AI 智能体编程工作区，支持运行编程 Agent、审查代码差异、内置终端与开发服务器实时预览。 |
| <img src="apps/opencode/icon.svg" width="20" height="20" align="absmiddle"> [**OpenCode**](https://github.com/anomalyco/opencode) | `opencode` | `2.4.1` | `4096` | amd64/arm64 · ≥2G | 开源浏览器端 AI 编程智能体工作台，提供文件编辑、终端命令执行、Git 协作与多模型代码辅助开发能力。 |
| <img src="apps/openhands/icon.svg" width="20" height="20" align="absmiddle"> [**OpenHands**](https://github.com/OpenHands/OpenHands) | `openhands` | `1.18.0` | `8000` | amd64/arm64 · ≥2G | 自托管 OpenHands AI 软件工程智能体画布，支持在浏览器中规划任务、编写与调试代码并管理项目开发全流程。 |
| <img src="apps/qinglong/icon.svg" width="20" height="20" align="absmiddle"> [**青龙面板**](https://github.com/whyour/qinglong) | `qinglong` | `2.18.2` | `5700` | amd64/arm64 · ≥512M | 定时脚本管理平台，用 Cron 调度 Python/JavaScript/Shell 脚本，社区生态丰富，常用于各类签到与自动化。 |
| <img src="apps/semaphore/icon.svg" width="20" height="20" align="absmiddle"> [**Semaphore UI**](https://github.com/semaphoreui/semaphore) | `semaphore` | `2.20.24` | `3000` | amd64/arm64 · ≥512M | 开源基础设施自动化 Web 平台，支持管理并调度 Ansible、Terraform 与 OpenTofu 任务，提供加密凭证库与实时执行日志。 |
| <img src="apps/valeria-one/icon.svg" width="20" height="20" align="absmiddle"> [**Valeria One**](https://github.com/valeriaone/valeria-one) | `valeria-one` | `0.67.7` | `8000` | amd64/arm64 · ≥1G | 自托管中小企业后台系统，集成建站、预约、CRM、开票、消息收件箱与可选 AI 助手，数据完全自主掌控。 |

<a id="cat-home"></a>

## 智能家居与生活（`home` · 22 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/actual-budget/icon.svg" width="20" height="20" align="absmiddle"> [**Actual Budget**](https://github.com/actualbudget/actual) | `actual-budget` | `26.12.0` | `5006` | amd64/arm64 · ≥256M | 本地优先的开源个人与家庭记账工具，采用信封预算法，支持多币种账本、端到端加密与多设备同步。 |
| <img src="apps/bitboard/icon.svg" width="20" height="20" align="absmiddle"> [**BitBoard**](https://github.com/egzola/bitboard) | `bitboard` | `1.0.0` | `3711` | amd64/arm64 · ≥128M | 轻量级加密货币实时行情看板，基于 CoinGecko 公开数据展示价格，支持搜索币种、拖拽排序与多计价货币切换。 |
| <img src="apps/delta/icon.svg" width="20" height="20" align="absmiddle"> [**Delta**](https://github.com/zeapsu/Delta) | `delta` | `1.6.0` | `3000` | amd64/arm64 · ≥512M | 自托管个人财务看板，通过 Plaid 同步银行与投资账户，追踪支出、预算与净资产，并提供 MCP 接口供 AI 代理访问。 |
| <img src="apps/donetick/icon.svg" width="20" height="20" align="absmiddle"> [**Donetick**](https://github.com/donetick/donetick) | `donetick` | `0.1.91` | `2021` | amd64/arm64/arm · ≥256M | 面向家庭与合租场景的家务与待办管理工具，支持周期排班、成员轮值分配与积分追踪，内置 SQLite 无需外部数据库。 |
| <img src="apps/fedimintcard-till/icon.svg" width="20" height="20" align="absmiddle"> [**Fedimint Card 4.0 Till**](https://github.com/fedimintcard/fedimintcard) | `fedimintcard-till` | `0.1.0` | `9878` | amd64/arm64 · ≥256M | 自托管的 Fedimint Card 4.0 商户收银台，支持配对 POS 手机收款、查看销售记录及提现 eCash 至闪电网络。 |
| <img src="apps/glasshome/icon.svg" width="20" height="20" align="absmiddle"> [**GlassHome**](https://glasshome.app) | `glasshome` | `1.5.1` | `3123` | amd64/arm64 · ≥256M | 专为 Home Assistant 打造的本地优先智能家居面板，支持按房间分组展示灯光、传感器并拖拽编排卡片。 |
| <img src="apps/grocy/icon.svg" width="20" height="20" align="absmiddle"> [**Grocy**](https://github.com/grocy/grocy) | `grocy` | `4.7.1` | `9283` | amd64/arm64 · ≥256M | 面向家庭的食材库存与家务管理中心，支持购物清单、保质期提醒、食谱规划、电池记录与日常待办管理。 |
| <img src="apps/home-assistant/icon.svg" width="20" height="20" align="absmiddle"> [**Home Assistant**](https://github.com/home-assistant/core) | `home-assistant` ⚠️ | `2024.12.5` | `8123` | amd64/arm64/arm · ≥1G | 本地优先的开源智能家居中枢，统一接入灯光、传感器、摄像头与自动化场景。 |
| <img src="apps/homebox/icon.svg" width="20" height="20" align="absmiddle"> [**HomeBox**](https://github.com/sysadminsmedia/homebox) | `homebox` | `0.27.1` | `7745` | amd64/arm64 · ≥256M | 轻量级家庭物品与资产清点管理系统，支持按位置和标签归档设备与日用品，并记录保修、附件与照片以便检索。 |
| <img src="apps/inkvoice/icon.svg" width="20" height="20" align="absmiddle"> [**Inkvoice**](https://github.com/pigontech/inkvoice) | `inkvoice` | `0.3.8` | `3000` | amd64/arm64 · ≥512M | 面向自由职业者与小团队的开源账单发票系统，支持报价单、周期账单、支出记录、多币种统计与自定义 PDF 导出。 |
| <img src="apps/lubelogger/icon.svg" width="20" height="20" align="absmiddle"> [**LubeLogger**](https://github.com/hargata/lubelog) | `lubelogger` | `1.7.5` | `8080` | amd64/arm64 · ≥256M | 自托管车辆保养与油耗记录工具，支持记录保养维修、加油里程、保险开销与定期提醒，适合多车家庭管理用车成本。 |
| <img src="apps/mealie/icon.svg" width="20" height="20" align="absmiddle"> [**Mealie**](https://github.com/mealie-recipes/mealie) | `mealie` | `3.32.0` | `9925` | amd64/arm64 · ≥512M | 自托管家庭食谱与膳食计划管理工具，支持从网页抓取食谱、管理食材库存、规划每周菜单并自动生成购物清单。 |
| <img src="apps/monido/icon.svg" width="20" height="20" align="absmiddle"> [**Monido**](https://github.com/stanislav-petryashov/monido) | `monido` | `1.15.0` | `8080` | amd64/arm64 · ≥128M | 隐私优先的自托管个人与家庭财务管理工具，手动记录净资产、现金流与储蓄目标，分析财务健康度并支持可选 AI 顾问。 |
| <img src="apps/openfamily/icon.svg" width="20" height="20" align="absmiddle"> [**OpenFamily**](https://github.com/NexaFlowFrance/OpenFamily) | `openfamily` | `2.2.0` | `3000` | amd64/arm64 · ≥512M | 自托管家庭生活协作中心，集共享日历、家务清单、购物清单、菜谱膳食规划与家庭预算记账于一体，支持多成员使用。 |
| <img src="apps/rotki/icon.svg" width="20" height="20" align="absmiddle"> [**Rotki**](https://github.com/rotki/rotki) | `rotki` | `1.44.3` | `4242` | amd64/arm64 · ≥1G | 注重隐私的自托管加密资产组合追踪与会计工具，支持多交易所、链上钱包、DeFi 持仓分析与税务报表生成。 |
| <img src="apps/securo/icon.svg" width="20" height="20" align="absmiddle"> [**Securo**](https://github.com/securo-finance/securo) | `securo` | `0.21.0` | `8080` | amd64/arm64 · ≥1G | 开源自托管个人与家庭财务管理应用，支持账单对账、预算规划、发票管理与净资产统计。 |
| <img src="apps/trip/icon.svg" width="20" height="20" align="absmiddle"> [**TRIP**](https://github.com/itskovacs/trip) | `trip` | `1.50.1` | `8000` | amd64/arm64 · ≥256M | 极简自托管旅行规划与地点标记工具，支持在交互式地图上收藏兴趣点、编排多日行程并与同行伙伴协作分享。 |
| <img src="apps/valorgrid/icon.svg" width="20" height="20" align="absmiddle"> [**ValorGrid**](https://github.com/aivm23/ValorGrid) | `valorgrid` | `3.36.4` | `1325` | amd64/arm64 · ≥256M | 本地优先的个人投资组合追踪面板，基于 SQLite 存储持仓、股息与交易流水，支持 Excel 导入与收益分析。 |
| <img src="apps/wallos/icon.svg" width="20" height="20" align="absmiddle"> [**Wallos**](https://github.com/ellite/Wallos) | `wallos` | `5.13.1` | `8282` | amd64/arm64/arm · ≥256M | 自托管的个人订阅与周期性账单管理工具，支持多币种换算、消费统计图表、续费到期提醒及自定义图标与分类。 |
| <img src="apps/wealthfolio/icon.svg" width="20" height="20" align="absmiddle"> [**Wealthfolio**](https://wealthfolio.app) | `wealthfolio` | `3.13.1` | `8088` | amd64/arm64 · ≥256M | 本地优先的个人资产与投资组合追踪工具，支持股票、基金与加密货币持仓统计、净资产核算、预算管理及收益分析。 |
| <img src="apps/wingfit/icon.svg" width="20" height="20" align="absmiddle"> [**WingFit**](https://github.com/itskovacs/wingfit) | `wingfit` | `5.3.1` | `8000` | amd64/arm64 · ≥256M | 自托管健身训练记录与计划管理工具，支持编排训练课程、追踪个人最佳成绩与导入运动手表数据。 |
| <img src="apps/yuvomi/icon.svg" width="20" height="20" align="absmiddle"> [**Yuvomi**](https://github.com/ulsklyc/yuvomi) | `yuvomi` | `2.98.0` | `3000` | amd64/arm64 · ≥256M | 自托管一体化家庭生活规划面板，集成任务看板、家庭日历、食谱与购物清单、预算分账、健康追踪等二十项模块。 |

<a id="cat-security"></a>

## 安全与密钥（`security` · 7 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/enclosed/icon.svg" width="20" height="20" align="absmiddle"> [**Enclosed**](https://github.com/CorentinTh/enclosed) | `enclosed` | `1.16.1` | `8787` | amd64/arm64/arm · ≥256M | 端到端加密的临时笔记与文件分享工具，支持密码保护、有效期与阅后即焚，内容仅在浏览器端加解密。 |
| <img src="apps/fcaptcha/icon.svg" width="20" height="20" align="absmiddle"> [**FCaptcha**](https://github.com/WebDecoy/FCaptcha) | `fcaptcha` | `1.52.0` | `3000` | amd64/arm64 · ≥128M | 自托管开源人机验证服务，结合工作量证明与行为信号拦截机器人，提供兼容 Turnstile 与 reCAPTCHA 的接口。 |
| <img src="apps/hermitstash/icon.svg" width="20" height="20" align="absmiddle"> [**HermitStash**](https://github.com/dotCooCoo/hermitstash) | `hermitstash` | `1.16.2` | `3000` | amd64/arm64 · ≥512M | 采用后量子加密的自托管安全文件分享工具，支持阅后即焚与限时下载链接，接收方无需注册即可取件。 |
| <img src="apps/privatebin/icon.svg" width="20" height="20" align="absmiddle"> [**PrivateBin**](https://github.com/PrivateBin/PrivateBin) | `privatebin` | `2.1.1` | `8080` | amd64/arm64/arm · ≥128M | 极简开源零知识加密剪贴板，内容在浏览器端通过 AES 加密后再上传，服务器无法解密，支持阅后即焚、密码保护与定时过期。 |
| <img src="apps/specter-desktop/icon.svg" width="20" height="20" align="absmiddle"> [**Specter Desktop**](https://github.com/cryptoadvance/specter-desktop) | `specter-desktop` | `2.1.1` | `25441` | amd64/arm64 · ≥256M | 专注硬件钱包与自托管安全的比特币钱包管理面板，支持连接比特币节点、多签金库配置与离线冷签名交易。 |
| <img src="apps/standby/icon.svg" width="20" height="20" align="absmiddle"> [**Standby**](https://github.com/thefuckisalommy/Standby) | `standby` | `0.8.29` | `3100` | amd64/arm64 · ≥256M | 自托管比特币预签名交易托管工具，不保存私钥，支持按失联签到、币价、区块高度或日期自动广播交易。 |
| <img src="apps/vaultwarden/icon.svg" width="20" height="20" align="absmiddle"> [**Vaultwarden**](https://github.com/dani-garcia/vaultwarden) | `vaultwarden` | `1.32.4` | `30001` | amd64/arm64/arm · ≥256M | 兼容 Bitwarden 客户端的轻量密码库，支持个人与家庭共享、附件和两步验证。 |

<a id="cat-tools"></a>

## 实用工具（`tools` · 24 款）

| 应用 | CLI ID | 版本 | 默认端口 | 架构 / 内存 | 简介 |
| --- | --- | --- | --- | --- | --- |
| <img src="apps/blisspoint/icon.svg" width="20" height="20" align="absmiddle"> [**Blisspoint**](https://github.com/heatpunk/blisspoint) | `blisspoint` | `0.6.5` | `8180` | amd64/arm64 · ≥128M | 面向家庭取暖场景的比特币 ASIC 矿机控制面板，支持滑动调节功率与发热量、启停控制及实时算力温度监控。 |
| <img src="apps/brave/icon.svg" width="20" height="20" align="absmiddle"> [**Brave**](https://github.com/linuxserver/docker-brave) | `brave` | `1.100.62` | `3001` | amd64/arm64 · ≥1G | 在浏览器中运行的容器化 Brave 桌面浏览器，基于 Selkies 串流画面，提供隔离浏览环境与持久化配置。 |
| <img src="apps/christianpure-bible-search/icon.svg" width="20" height="20" align="absmiddle"> [**Christian Pure Bible Search**](https://github.com/christianpure/bible-search) | `christianpure-bible-search` | `0.1.0` | `8417` | amd64/arm64 · ≥128M | 支持离线运行的本地圣经经文与祷告检索工具，可按主题、问题或章节快速查询经文及上下文阅读。 |
| <img src="apps/convertx/icon.svg" width="20" height="20" align="absmiddle"> [**ConvertX**](https://github.com/C4illin/ConvertX) | `convertx` | `0.20.0` | `3000` | amd64/arm64 · ≥1G | 自托管全能在线文件格式转换工具，支持上千种视频、音频、图片、文档与压缩包格式的本地批量转换。 |
| <img src="apps/hashforge/icon.svg" width="20" height="20" align="absmiddle"> [**HashForge**](https://github.com/owenashurst/HashForge) | `hashforge` | `0.1.7` | `8080` | amd64/arm64 · ≥1G | 自托管比特币矿池，对接自有 Bitcoin Core 节点，支持 Solo 与共享矿池、实时算力监控及无托管直付区块奖励。 |
| <img src="apps/homarr/icon.svg" width="20" height="20" align="absmiddle"> [**Homarr**](https://github.com/homarr-labs/homarr) | `homarr` ⚠️ | `2.16.0` | `7575` | amd64/arm64 · ≥512M | 可拖拽定制的家庭实验室导航仪表盘，内置丰富图标库与服务集成，集中展示应用入口、容器状态与系统指标。 |
| <img src="apps/homepage/icon.svg" width="20" height="20" align="absmiddle"> [**Homepage**](https://github.com/gethomepage/homepage) | `homepage` | `0.10.9` | `3030` | amd64/arm64 · ≥128M | 高度可定制的 NAS 导航首页，聚合书签、Docker 容器状态、资源用量与常用服务入口。 |
| <img src="apps/horn-signal-studio/icon.svg" width="20" height="20" align="absmiddle"> [**Horn Signal Studio**](https://github.com/bosshorncom-cmd/horn-signal-studio) | `horn-signal-studio` | `1.0.0` | `8080` | amd64/arm64 · ≥128M | 铁路与航海鸣笛信号练习工具，内置标准鸣笛规范参考、静音音频预览、道口起鸣计时校验与距离声压级估算。 |
| <img src="apps/it-tools/icon.svg" width="20" height="20" align="absmiddle"> [**IT Tools**](https://github.com/CorentinTh/it-tools) | `it-tools` | `2024.10.22` | `8082` | amd64/arm64 · ≥64M | 面向开发与运维的在线工具箱，内置哈希、Base64、时间戳、正则、JSON 等上百个实用小工具。 |
| <img src="apps/jupyterlab/icon.svg" width="20" height="20" align="absmiddle"> [**JupyterLab**](https://jupyter.org/) | `jupyterlab` | `0.0.0-1db47ab37567` | `8888` | amd64/arm64 · ≥512M | 基于浏览器的交互式 JupyterLab 开发环境，支持 Python Notebook、在线终端与代码编辑，适合数据分析与实验。 |
| <img src="apps/libretranslate/icon.svg" width="20" height="20" align="absmiddle"> [**LibreTranslate**](https://github.com/LibreTranslate/LibreTranslate) | `libretranslate` | `1.10.0` | `5000` | amd64/arm64 · ≥2G | 开源离线机器翻译服务，提供 Web 界面与标准 REST API，支持多语种本地化推理，无需依赖云端翻译接口。 |
| <img src="apps/linkstack/icon.svg" width="20" height="20" align="absmiddle"> [**LinkStack**](https://github.com/LinkStackOrg/LinkStack) | `linkstack` | `4.8.8` | `8190` | amd64/arm64/arm · ≥256M | 开源个人链接聚合主页，可集中展示社交账号、项目与联系方式，支持自定义主题、多用户管理与点击统计。 |
| <img src="apps/mazanoke/icon.svg" width="20" height="20" align="absmiddle"> [**Mazanoke**](https://github.com/civilblur/mazanoke) | `mazanoke` | `1.1.7` | `3474` | amd64/arm64 · ≥64M | 纯浏览器本地运行的图片压缩与格式转换工具，支持 JPG、PNG、WebP、HEIC 等格式互转并清除 EXIF，文件无需上传服务器。 |
| <img src="apps/morphos/icon.svg" width="20" height="20" align="absmiddle"> [**Morphos**](https://github.com/danvergara/morphos) | `morphos` | `0.6.0` | `8080` | amd64/arm64 · ≥512M | 轻量自托管本地文件格式转换服务，提供简洁 Web 界面与 REST API，支持图片、PDF、Office 文档与电子书格式互转。 |
| <img src="apps/mqttx-web/icon.svg" width="20" height="20" align="absmiddle"> [**MQTTX Web**](https://github.com/emqx/MQTTX) | `mqttx-web` | `1.13.3` | `8183` | amd64/arm64 · ≥64M | 基于浏览器的 MQTT 5.0 调试客户端，通过 WebSocket 连接各类 MQTT Broker，支持主题订阅、消息发布与物联网协议测试。 |
| <img src="apps/octoprint/icon.svg" width="20" height="20" align="absmiddle"> [**OctoPrint**](https://github.com/OctoPrint/OctoPrint) | `octoprint` | `2.0.2` | `5000` | amd64/arm64/arm · ≥256M | 开源 3D 打印机网页控制与监控中心，支持实时温度曲线、打印进度查看、任务暂停取消、插件扩展与打印历史管理。 |
| <img src="apps/portainer/icon.svg" width="20" height="20" align="absmiddle"> [**Portainer**](https://github.com/portainer/portainer) | `portainer` ⚠️ | `2.45.4` | `9443` | amd64/arm64/arm · ≥128M | 直观易用的 Docker 容器管理面板，通过网页统一管理容器、镜像、数据卷、网络与 Compose 编排，并支持实时日志与监控。 |
| <img src="apps/searxng/icon.svg" width="20" height="20" align="absmiddle"> [**SearXNG**](https://github.com/searxng/searxng) | `searxng` | `2026.12.4-e734a72f5` | `8080` | amd64/arm64/arm · ≥256M | 注重隐私的自托管元搜索引擎，聚合 80 余个搜索引擎结果且不记录查询历史，支持主题定制与引擎筛选。 |
| <img src="apps/telegrapho/icon.svg" width="20" height="20" align="absmiddle"> [**Telegrapho**](https://github.com/egzola/telegrapho) | `telegrapho` | `1.0.1` | `3712` | amd64/arm64 · ≥128M | 轻量的跨设备实时文本同步工具，无需账号与数据库，通过私密频道和二维码在手机与电脑间即时传输文本。 |
| <img src="apps/transmute/icon.svg" width="20" height="20" align="absmiddle"> [**Transmute**](https://transmute.sh) | `transmute` | `2.2.1` | `3313` | amd64/arm64 · ≥1G | 本地自托管的多格式文件转换与压缩工具，支持图片、音视频、文档、表格与字体互转，后台队列处理且无文件大小限制。 |
| <img src="apps/vert/icon.svg" width="20" height="20" align="absmiddle"> [**VERT**](https://vert.sh) | `vert` | `0.0.0-67cc0ecfcc81` | `8095` | amd64/arm64 · ≥64M | 基于 WebAssembly 的本地文件格式转换工具，支持 250 多种图片、音频、文档与视频在浏览器端本地转换，无需上传云端。 |
| <img src="apps/vscode/icon.svg" width="20" height="20" align="absmiddle"> [**code-server**](https://github.com/coder/code-server) | `vscode` | `4.146.0` | `8443` | amd64/arm64 · ≥1G | 基于 code-server 的浏览器版 VS Code 开发环境，内置终端、Git、调试与插件生态，随时随地通过网页编码。 |
| <img src="apps/whoami/icon.svg" width="20" height="20" align="absmiddle"> [**Whoami**](https://github.com/traefik/whoami) | `whoami` | `1.12.0` | `8088` | amd64/arm64/arm · ≥64M | Traefik 官方轻量 HTTP 回显服务，返回请求头、客户端 IP 与主机信息，适合调试反向代理与网络转发。 |
| <img src="apps/whoogle/icon.svg" width="20" height="20" align="absmiddle"> [**Whoogle**](https://github.com/benbusby/whoogle-search) | `whoogle` | `1.2.4` | `5000` | amd64/arm64 · ≥256M | 自托管无广告 Google 搜索代理，过滤追踪脚本与 Cookie，支持暗色主题、结果筛选与隐私浏览。 |

---

> 本清单由 `go run ./cmd/catalogctl docs` 根据 `catalog/apps/*/app.yaml` 自动生成，请勿手工编辑。
