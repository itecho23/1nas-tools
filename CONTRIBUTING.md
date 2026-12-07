# 参与贡献

感谢你愿意改进 1NAS-TOOLS。

## 授权

本项目以 [PolyForm Noncommercial License 1.0.0](LICENSE) 授权。提交 Pull Request 即表示你同意：
你的贡献以同一许可证授权给项目及所有使用者，并且你有权这样授权（代码是你自己写的，或来源许可允许）。

请不要提交从 GPL / AGPL 等强制开源许可的项目复制的代码，也不要提交来源不明的图标与图片。

## 开发环境

- Go（版本见 `go.mod`）
- Node.js 22 + pnpm（版本见 `web/package.json` 的 `packageManager`）

```bash
# 后端检查与测试
gofmt -l ./cmd ./internal
go vet ./...
go test -race ./... -count=1

# 内置应用目录校验（改动 catalog/ 时必跑）
go run ./cmd/catalogctl validate

# 前端类型检查、单测与生产构建
cd web && pnpm install --frozen-lockfile && pnpm test && pnpm build
```

提交前请确保 `gofmt -l ./cmd ./internal` 无输出且以上命令全部通过，GitHub Actions CI 会执行相同检查。

## 应用商城投稿

新增或修改商城应用请看 [docs/dev/catalog-contributing.md](docs/dev/catalog-contributing.md)。
改动 `catalog/` 的 PR 需要维护者审核，CI 会校验模板、图标、版本号和镜像架构。

## Pull Request

- 一个 PR 只做一件事，标题说明改了什么。
- 界面改动请附截图。
- 新功能或修复请附测试。
