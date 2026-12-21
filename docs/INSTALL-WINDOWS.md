# Windows 客户端安装

## 系统要求

- Windows 10 / 11 / Server 2016 及以上（x64）
- 无需安装 Go 或 Node.js，直接使用发布包

## 安装步骤

1. 下载 `AeroTunnel-Client-Windows-x64-v<版本>.zip` 并解压到固定目录，例如
   `C:\AeroTunnel-Client`。
2. 双击 **`双击启动客户端.bat`**。
   - 如防火墙弹窗，请允许专用网络访问。
   - 浏览器会打开 `http://127.0.0.1:43000/`。
3. 在首页顶部粘贴服务端提供的 `AT1.xxx` 接入码，点击“一键导入并测速”。
4. 矿机 / HiveOS 飞行表的矿池地址填写：`客户端局域网IP:映射端口`。
5. 需要开机无黑框自启时，双击 **`安装开机无黑框后台自启.bat`**，在 UAC 弹窗点“是”。

## 目录说明

```text
AeroTunnel-Client\
├── aerotunnel-client.exe
├── data\
│   ├── client-config.json   # 配置、PSK、映射
│   ├── node-token.txt       # 接入码（如有）
│   └── client.log           # 运行日志
├── 双击启动客户端.bat
├── 安装开机无黑框后台自启.bat
├── 停止客户端.bat
├── 更新客户端.bat
└── 升级说明.txt
```

`data\` 是唯一需要长期保留的目录。升级只替换 exe，不会修改 `data\`。

## 常见问题

- **控制台打不开**：检查 43000 端口是否被其他程序占用，或查看 `data\client.log`。
- **矿机连不上**：确认矿机填写的是客户端局域网 IP 和正确映射端口，并检查 Windows 防火墙。
- **需要重装**：解压新包后保留原来的 `data\` 即可；不要删除配置和令牌。
- **升级**：直接双击目录里的 **`更新客户端.bat`** 即可自动检查 GitHub 最新 Release、下载校验并升级；详细说明见包内 `升级说明.txt` 或 [UPGRADE.md](UPGRADE.md)。
- **技术支持**：联系 QQ **3440413**。
