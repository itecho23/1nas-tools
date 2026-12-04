# 受信任的目录公钥

这里的每个 `<key-id>.pub` 文件是一把 Ed25519 公钥（base64），编译进面板，用于校验远程应用目录的签名。

- 生成：`go run ./cmd/catalogctl keygen --id 1nas-2026`，详见 docs/dev/release.md。
- 轮换：先加入新公钥并发布一版面板，再改用新私钥签名；等大部分用户升级后删除旧公钥。
- 这里只放公钥。私钥只保存在 GitHub Actions Secret `CATALOG_SIGNING_KEY`。

没有任何 `.pub` 文件时，面板会拒绝所有远程目录，只使用内置目录。
