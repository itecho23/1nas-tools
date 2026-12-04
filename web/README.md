# 1NAS-TOOLS Web

1NAS-TOOLS 的生产前端（Vue 3 + Vite + TypeScript + Naive UI），复用 `casaos-demo/public` 的壁纸、字体、应用图标与 CasaOS 视觉规范，接入真实 Go 管理器 API。

## 命令

```bash
cd web
pnpm install
pnpm dev      # http://127.0.0.1:3055
pnpm build    # vue-tsc --noEmit && vite build -> web/dist
pnpm preview  # 预览生产构建，默认 3055
```

根目录也提供 `make web-build`（等价于 `cd web && pnpm install --frozen-lockfile && pnpm build`）。

## API Base

- 生产构建默认：`http://127.0.0.1:19081/api/v1`
- 覆盖方式：构建或启动前设置 `VITE_API_BASE`，例如 `VITE_API_BASE=/api/v1 pnpm build`（同源部署 / 反向代理场景）。
- 开发服务器：自动使用 `/api/v1`，由 Vite 代理到 `VITE_PANEL_PROXY`（默认 `http://127.0.0.1:19081`）。
- 所有 fetch 都使用 `credentials: "include"`，登录 Cookie 为 HttpOnly 的 `panel_session`。

## 真实链路

1. `GET /api/v1/setup/status` 判断是否已初始化；未初始化访问任意页面都跳转 `/setup`。
2. `POST /api/v1/setup` 提交 `username / password / dataRoot / backupDir`；密码至少 8 位，只能成功一次，之后返回 409。
3. `POST /api/v1/auth/login` 登录后，再调用 `GET /api/v1/auth/me` 获取权威的 `csrfToken`。
4. 桌面调用 `GET /api/v1/host`、`GET /api/v1/instances`、`GET /api/v1/doctor/checks` 渲染真实 widgets；无实例时显示 empty state，不编造数据。
5. 退出登录调用 `POST /api/v1/auth/logout`，并携带 `X-CSRF-Token`。

## 目录

```text
web/
  public/            壁纸、字体、应用图标（复制自 casaos-demo/public）
  src/api/client.ts  fetch 封装、错误 envelope、API 类型
  src/stores/        auth / host 状态
  src/router.ts      路由守卫（setup / login / desktop）
  src/pages/         SetupWizard、LoginPage、DesktopPage、PlaceholderPage
  src/components/    DesktopLayout、WidgetColumn、AppIcon、BrandMark
  src/styles/        CasaOS 玻璃主题、shell、组件、页面与响应式
```

## 验证

- `pnpm build` 通过（`vue-tsc` 严格类型检查 + Vite 构建）。
- 使用真实 `app-panel:dev` 容器（19081）完成 Setup → Login → Desktop，Playwright 截图保存在 `.taste-skill/web-api/`。
