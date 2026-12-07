# 安全策略

1NAS-TOOLS 通过 Docker socket 管理宿主机容器，权限相当于宿主机 root。请把安全问题当作高优先级处理。

## 报告漏洞

**请不要在公开 Issue 里报告漏洞。** 请使用 GitHub 私密安全通告提交：
[Report a vulnerability](https://github.com/itecho23/1nas-tools/security/advisories/new)（仓库页面 → `Security` → `Report a vulnerability`）。

请尽量提供：受影响的版本、复现步骤、影响范围，以及你建议的修复方式（如有）。
我们会在 7 天内确认收到，修复后在 Release 说明中致谢（除非你希望匿名）。

## 支持的版本

只有最新的次版本（例如 `0.3.x`）会收到安全修复。

## 范围

特别欢迎以下方面的报告：

- 认证、会话与 CSRF 绕过
- 文件管理中的路径越界、符号链接逃逸
- 应用目录签名校验绕过、远程目录投毒、版本回退
- Compose 模板注入，或绕过风险确认挂载 Docker socket、特权模式
- 任务日志或接口中泄露密钥

## 应用目录签名密钥

远程应用目录由 Ed25519 私钥签名，私钥只保存在 GitHub Actions Secret `CATALOG_SIGNING_KEY` 中。
如果怀疑私钥泄露，请立即报告；维护者会发布新的公钥（新 `key_id`），并在下一个面板版本中移除旧公钥。
