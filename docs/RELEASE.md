# 发布流程（维护者）

## 版本号

- 客户端与服务端统一使用一个产品版本号，定义在：
  - `cmd/tunnel-client/main.go` 的 `var AppVersion`
  - `cmd/tunnel-server/main.go` 的 `var AppVersion`
- 构建时可被 `-Version x.y.z` 通过 `-ldflags -X main.AppVersion=...` 覆盖。
- 发布前同步更新 `CHANGELOG.md`，并确认两个 `AppVersion` 与 git tag 一致
  （`release.yml` 会校验，不一致直接失败）。

## 本地打包

```powershell
.\scripts\package-release.ps1 -Version 1.0.9 -Repo https://github.com/<owner>/aerotunnel
```

产物位于 `release/`：

- `AeroTunnel-Client-Windows-x64-v<版本>.zip`
- `AeroTunnel-Client-Linux-v<版本>.zip`
- `AeroTunnel-Server-Linux-v<版本>.zip`
- `SHA256SUMS`
- `latest.json`

`-UpdateManifestURL` 会在构建时注入客户端默认更新检查地址；正常打包时由
`-Repo` 自动生成 `https://github.com/<owner>/<repo>/releases/latest/download/latest.json`。

## 发布步骤

```bash
# 1. 修改版本号与 CHANGELOG 后提交
git add -A
git commit -m "release: v1.0.9"
git push origin main

# 2. 打 tag 推送，触发 GitHub Actions Release 工作流
git tag v1.0.9
git push origin v1.0.9
```

工作流会自动重新构建、打包、生成 `SHA256SUMS` 与 `latest.json`，并创建 GitHub Release。

## 发布前检查清单

- [ ] `node scripts/verify.js` 全绿
- [ ] 两个 `AppVersion` 与 tag 一致
- [ ] `CHANGELOG.md` 已更新
- [ ] 仓库内不含 `data/`、`client-local/`、`1.txt`、私钥/证书、真实 IP/密钥/日志
- [ ] 客户端默认更新地址/README 中的仓库地址已替换为真实仓库
- [ ] Windows 包内 `.ps1` 为 UTF-8 BOM，`.bat` 无 BOM 且为 CRLF
- [ ] 发布包不包含 `data/` 目录
