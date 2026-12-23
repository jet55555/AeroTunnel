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
5. 脚本会询问客户端管理控制台的监听地址：
   - 直接回车或选 `1`：仅监听 `127.0.0.1`，不暴露到局域网；需在电脑端用 `ssh -N -L 127.0.0.1:14300:127.0.0.1:43000 root@<设备IP>` 转发后访问 `http://127.0.0.1:14300/`。
   - 选 `2`：脚本会列出探测到的本机 IPv4 地址，可输入设备实际使用的局域网 IP；随后必须设置并确认至少 4 位客户端管理密码。安装完成后局域网直接访问 `http://<设备局域网IP>:43000/`，用该管理密码登录。密码只以 PBKDF2 哈希保存，不出现在命令参数或日志中。
6. 矿机矿池地址填写：`客户端局域网IP:映射端口`。

> 局域网控制台仅应对可信 LAN 开放，不要将 `43000` 端口映射到公网 WAN。以后需要更改监听地址或密码，可在控制台「安全设置」修改后重启客户端；已完成初始化后重新运行升级不会改动监听地址、管理密码或 `data/`。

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

如果目标目录已有旧版客户端，也可在解压新包后选择 `1. 安装并启动客户端`：脚本会先停止旧服务、备份旧二进制并替换为发布包内的新程序，再进入接入码和控制台监听地址/管理密码配置；不会删除 `data/` 中的配置、密钥或矿机台账。

## 联系与支持

- 技术支持与商用授权联系 QQ：**3440413**
