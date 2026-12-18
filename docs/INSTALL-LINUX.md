# Linux / OpenWrt 安装

## 系统要求

- Linux x86_64 / ARM64 / ARMv7，或 OpenWrt
- 使用 root 执行安装脚本
- 需要 systemd（常见 Linux）或 procd（OpenWrt）

## 安装步骤

1. 下载 `AeroTunnel-Client-Linux-v<版本>.zip`，解压后进入目录。
2. 执行：

```bash
chmod +x install-client.sh
sudo bash install-client.sh
```

3. 选择 `1. 安装客户端`。
4. 按提示粘贴 `AT1.xxx` 接入码，或安装后在本地控制台 `http://<设备IP>:43000/` 导入。
5. 矿机矿池地址填写：`客户端局域网IP:映射端口`。

## 服务管理

```bash
systemctl status aerotunnel-client
systemctl restart aerotunnel-client
journalctl -u aerotunnel-client -n 100 --no-pager
```

OpenWrt 使用：

```bash
/etc/init.d/aerotunnel-client status
/etc/init.d/aerotunnel-client restart
logread | grep aerotunnel
```

## 升级

将新版本二进制放到安装脚本同目录，执行 `sudo bash install-client.sh`，选择
“升级客户端（保留 data）”。脚本会备份旧二进制并重启服务，`data/` 不会改动。
详细说明见 [UPGRADE.md](UPGRADE.md)。

## 联系与支持

- 技术支持与商用授权联系 QQ：**3440413**
