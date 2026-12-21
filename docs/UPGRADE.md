# 升级与回滚

## 一行命令快速更新（推荐，v1.0.13+）

服务端与客户端均已内置零依赖更新引擎（自动下载、强制 SHA-256 校验、备份旧版 `.bak-时间戳`、原子替换、自动重启服务，**绝不改动 `data/`**）：

- **Linux 服务端**：
  ```bash
  sudo /opt/aerotunnel-server/aerotunnel-server -update
  # 一键回滚：
  sudo /opt/aerotunnel-server/aerotunnel-server -rollback
  ```
- **Linux / OpenWrt 客户端**：
  ```bash
  sudo /opt/aerotunnel-client/aerotunnel-client -update
  # 一键回滚：
  sudo /opt/aerotunnel-client/aerotunnel-client -rollback
  ```
- **Windows 客户端（PowerShell）**：
  ```powershell
  .\aerotunnel-client.exe -update
  # 一键回滚：
  .\aerotunnel-client.exe -rollback
  ```

常用可选参数：
- `-update-url <URL>`：指定自定义 `latest.json` 地址（GitHub Releases 或自建静态站）。
- `-update-proxy <镜像前缀>`：加速下载（如 `-update-proxy https://ghfast.top/`）。
- `-update-force`：强制重新下载覆盖当前版本。
- `-update-no-restart`：仅替换二进制，不自动重启服务。

**存量旧版本（尚未内置 `-update`）远程一行升级**：
- Linux / OpenWrt：
  ```bash
  curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/update.sh | sudo bash -s -- server
  curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/update.sh | sudo bash -s -- client
  ```
- Windows PowerShell：
  ```powershell
  irm https://github.com/jet55555/AeroTunnel/releases/latest/download/update.ps1 | iex
  ```

## 通用原则

- 升级只替换程序文件，**不要删除、覆盖或改名 `data/`**。
- 配置、PSK、接入码、日志都在 `data/` 中；升级后不需要重新导入接入码。
- 升级需要重启客户端，现有矿机 TCP 连接会短暂断开，通常几秒内自动重连。
  当前客户端是单进程转发，无法做到真正 0 断线；建议在低峰时段操作。
- 先备份再升级；Windows 升级脚本会自动备份 exe。

## Windows

**一键自动升级（推荐）**：
1. 直接双击旧客户端目录的 **`更新客户端.bat`**（或执行 `update-client.bat`）。
2. 脚本调用客户端内置更新引擎：读取 GitHub 最新 Release 的 `latest.json`，自动下载 Windows 客户端包、校验 SHA-256、停止计划任务/进程、备份旧 exe、替换并重启。
3. 最后会显示新版本号；也可执行 `aerotunnel-client.exe -version` 确认版本。
4. `data/` 不会被修改，矿机通常几秒内自动重连。

> 旧版目录的 `update-client.ps1` 若尚未包含自动更新逻辑，可先执行
> `irm https://github.com/jet55555/AeroTunnel/releases/latest/download/update.ps1 | iex`，
> 或使用新包内的 `update-client.ps1` / `update-client.bat` 覆盖旧脚本后再双击。
> 网络无法直连 GitHub 时，可在同一命令行先设 `set AEROTUNNEL_PROXY=https://ghfast.top/` 再双击批处理。

**离线升级**：
1. 下载新版 `AeroTunnel-Client-Windows-x64-v<版本>.zip` 并解压。
2. 将包内 `aerotunnel-client.exe` 复制到旧客户端目录，改名为 `aerotunnel-client-windows-amd64.exe`。
3. 执行 `update-client.bat -NewExe .\aerotunnel-client-windows-amd64.exe`；旧批处理可直接执行
   `powershell -ExecutionPolicy Bypass -File .\update-client.ps1 -InstallDir . -NewExe .\aerotunnel-client-windows-amd64.exe`。
4. 脚本会自动停止计划任务/进程、备份旧 exe、替换并重启，最后显示版本号。

回滚：

```powershell
powershell -ExecutionPolicy Bypass -File .\update-client.ps1 -Rollback
```

更完整的说明见包内 `升级说明.txt`。

## Linux / OpenWrt

1. 下载新版 Linux 客户端包并解压。
2. 执行 `sudo bash install-client.sh`，选择“升级客户端（保留 data）”。
3. 脚本会备份旧二进制、替换并重启服务。
4. 执行 `systemctl status aerotunnel-client` 或 `/etc/init.d/aerotunnel-client status`
   确认运行状态。

## 服务端

服务端升级前必须备份：

```bash
cp -a /opt/aerotunnel /opt/aerotunnel.bak-$(date +%Y%m%d-%H%M%S)
systemctl stop aerotunnel
cp aerotunnel-server /opt/aerotunnel/aerotunnel-server
systemctl start aerotunnel
```

不要删除或覆盖 `data/`。回滚时停止服务，换回备份二进制，再启动服务。

## 检查更新

客户端控制台左侧导航有「检查更新」，发现新版本时会显示「发现新版本 vX」按钮。
点击后打开更新窗口：显示当前版本、最新版本、发布时间与「本次更新」摘要，推荐直接双击
`更新客户端.bat` 自动下载升级。**v1.6.3 起可直接点「立即自动更新」**：客户端调用同目录的
`update-client.ps1`（与 `更新客户端.bat` 同一套流程），窗口显示下载/校验进度和失败日志摘要，
成功后自动重启并刷新页面；命令行、旧版远程脚本与回滚仍可在窗口内展开使用。
客户端每 30 分钟及切回窗口时自动复查（无新版本缓存 10 分钟，发现新版本缓存 24 小时）。
**检查本身不会自动下载或替换程序**，需要点击「立即自动更新」、更新批处理或执行 `-update`。

![客户端更新弹窗 - 显示版本、本次更新要点与立即自动更新](screenshots/client-update-modal.png)

> **旧版 v1.1.1 为什么可能暂时不显示新版本？**
> v1.1.1 及更早版本会把“已是最新”的检查结果缓存 24 小时，而且只有页面打开时才按 6 小时轮询。
> 如果客户端在 v1.6.0 发布前已经检查过，就会继续认为 1.1.1 是最新，直到缓存过期。
> 先点一次「检查更新」强制刷新（或重启客户端）即可显示新版本；升级到 v1.6.1 后已改为短缓存并支持切回窗口自动复查。

检查地址默认是 GitHub Releases 的 `latest.json`，也可以在
`client-config.json` 中设置：

- `"update_check_disabled": true`：关闭更新检查；
- `"update_manifest_url": "https://.../latest.json"`：使用自定义更新清单地址。

## 开机自启设置（Windows）

Windows 客户端左侧导航新增「开机自启」：可读取计划任务 `AeroTunnelClient` 的当前状态，
通过开关一键开启或关闭。开启时会请求 Windows 管理员授权（UAC），注册为当前 Windows 用户
登录后无黑框后台启动当前目录的客户端；不会改动 `data\`，也不会重启或断开当前客户端。
若检测到旧目录遗留的任务，窗口会提示，重新开启即可改为绑定当前客户端目录。

## 联系与支持

- 技术支持与商用授权联系 QQ：**3440413**

Windows 客户端可直接双击 `更新客户端.bat` 自动从 GitHub 最新 Release 下载并校验升级；
Linux / OpenWrt 仍按下文步骤下载对应新包或执行 `-update`。发布页同时提供
`latest.json` 和 `SHA256SUMS`；如手动下载，建议先校验 SHA-256，不要运行来源不明的更新包。
