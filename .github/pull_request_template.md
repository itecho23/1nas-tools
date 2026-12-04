## 改了什么

<!-- 一两句话说明改动和原因。界面改动请附截图。 -->

## 检查

- [ ] `go test ./... -count=1` 与 `go vet ./...` 通过
- [ ] 前端有改动时 `cd web && pnpm build` 通过
- [ ] 我同意本次贡献以 PolyForm Noncommercial 1.0.0 授权（见 CONTRIBUTING.md）

### 应用商城改动（改了 `catalog/` 才需要填）

- [ ] `go run ./cmd/catalogctl validate` 通过
- [ ] 改动的应用已递增 `version`（只改模板时用 `<上游版本>-r1`、`-r2` …）
- [ ] 镜像固定了版本 tag，且发布了 `arch` 中声明的全部架构
- [ ] 图标来自项目官方，来源与许可已写进 `catalog/README.md`
- [ ] 需要特权、宿主网络、Docker socket 等权限时已在 `risks` 中声明
