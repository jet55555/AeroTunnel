# AeroTunnel Mining — 加密货币矿池加密中转与算力运维系统

**AeroTunnel Mining** 是一套专为 **加密货币挖矿与矿场运维** 打造、**零外部依赖**（纯 Go 标准库实现）的双端**矿池加密中转**与 Stratum 代理加速系统，单文件静态编译，支持跨平台部署（Linux `x86_64` / `ARM64` / `ARMv7 OpenWrt` 及 Windows）。

- **核心场景**：矿机 / 矿场局域网 → 抗 DPI 双端加密压缩隧道（`ATTP-Z` / `ATTP-TLS`）→ 全球矿池，支持**屏蔽矿机固件抽水后门（合法钱包白名单护盾 + 多钱包在线热替换）**、多路复用收敛、主备矿池无缝容灾、精准时间片算力分账与 5,000+ 矿机高并发稳定运行。
- **屏蔽矿机固件抽水后门**：针对第三方超频/改版矿机固件暗藏的抽水后门钱包，支持在服务端配置**多个合法钱包白名单**与**多条热替换规则**——合法矿机钱包原样放行并自动记忆每台矿机的真实 IP 归属；当固件偷切未知后门钱包时，优先按同连接/矿机真实 IP **自动精准返还回原客户自己的钱包**（共享 NAT 冲突或冷启动则回退兜底钱包），无需刷回原厂固件即可保护客户算力不流失。
- **支持主流加密货币（PoW 挖矿币种）**：
  - **比特币 (BTC)**（SHA-256）、**莱特币 (LTC) + 狗狗币 (DOGE)**（Scrypt 合并挖矿）、**以太经典 (ETC)**（Etchash）
  - **Kaspa (KAS)**（kHeavyHash）、**比特现金 (BCH)**（SHA-256）、**大零币 (ZEC)**（Equihash）
  - **达世币 (DASH)**（X11）、**Alephium (ALPH)**（Blake3）、**Pearl (PRL)**（PearlHash）、**Quantus (QTC)**（Poseidon2），以及任意标准 Stratum / 通用 TCP 矿池协议。

> **源码可见、非开源**：本项目采用 [AeroTunnel Source-Available License 1.0](LICENSE)，允许查看、构建和自用；禁止去除 0.2% 软件服务费率，禁止未经授权的分发、转售或托管服务。商用授权与技术支持请联系 QQ：**3440413**。

---

## 下载（GitHub Releases）

前往 [Releases](../../releases/latest) 下载最新版本，每个版本同时提供 `SHA256SUMS` 与 `latest.json`：

| 适用场景 | 下载文件 |
|---|---|
| Windows 客户端（x64 绿色版，含开机自启/升级脚本） | `AeroTunnel-Client-Windows-x64-v<版本>.zip` |
| Linux / OpenWrt 客户端（amd64 / arm64 / armv7） | `AeroTunnel-Client-Linux-v<版本>.zip` |
| Linux 服务端（amd64 / arm64） | `AeroTunnel-Server-Linux-v<版本>.zip` |

### 3 步快速开始

1. **服务端**：Linux VPS 上解压服务端包，执行 `bash install-server.sh`，按提示完成安装并记录后台地址、密码和 `AT1.xxx` 接入码。
2. **客户端**：解压客户端包，Windows 双击 `双击启动客户端.bat`；Linux 执行 `sudo bash install-client.sh` 选择安装。
3. **接入**：打开客户端控制台，粘贴 `AT1.xxx` 接入码完成导入；矿机矿池地址填写 `客户端局域网IP:映射端口`。

更多文档：

- Windows 安装：[docs/INSTALL-WINDOWS.md](docs/INSTALL-WINDOWS.md)
- Linux / OpenWrt 安装：[docs/INSTALL-LINUX.md](docs/INSTALL-LINUX.md)
- 升级与回滚（升级保留 `data/`，矿机短暂重连）：[docs/UPGRADE.md](docs/UPGRADE.md)
- 更新日志：[CHANGELOG.md](CHANGELOG.md)
- 安全策略与漏洞上报：[SECURITY.md](SECURITY.md)
- 参与贡献：[CONTRIBUTING.md](CONTRIBUTING.md)

---

## 一、核心架构与自研加密协议（ATTP v1）

系统由两个独立程序组成：
- **服务端 (`aerotunnel-server`)**：部署在公网 VPS，负责接收加密隧道连接、解密路由到目标上游（支持主备上游自动切换、Stratum 份额被动监控、僵死会话单点熔断），并提供 HTTPS 隐蔽路径 Web 管理后台。
- **客户端 (`aerotunnel-client`)**：部署在本地局域网机器、Linux 软路由或 OpenWrt 路由器，提供本地 Web 控制台（默认端口 `43000`），支持粘贴服务端一键接入码 `AT1.xxx`，将本地明文/业务流量经强加密隧道发往远端服务端。

### ATTP v1 加密隧道协议安全特性
1. **无明文魔数 & 双向独立密钥**：每次连接生成 32 字节随机 `ClientSalt` + 16 字节 `ServerSalt`，通过 **HKDF-SHA256 (RFC 5869)** 派生独立的握手密钥与上/下行会话密钥（`C2SKey` / `S2CKey`）。
2. **双段 AEAD 认证加密**：支持 **AES-256-GCM**（默认）与 **AES-128-GCM**（轻量 ARM/OpenWrt 优化）。每帧的长度头（Header）与载荷体（Payload）均独立加密并附带 128-bit 认证标签，使用严格递增 96-bit Nonce，彻底杜绝明文长度特征与篡改。
3. **抗 DPI 随机长度填充**：开启后自动对小包（如 Stratum `submit`/`notify`）附加随机长度混淆填充，抹平固定包长指纹。
4. **防重放与抗主动探测**：握手包内含加密时间戳（±120s 校验）+ 服务端 `ClientSalt` 防重放缓存；遇到扫描器/非法探测包时静默随机延迟后断开，无错误特征回显。
5. **可选外层 TLS 1.3 伪装**：可在「加密隧道」页一键切换为 `ATTP-over-TLS 1.3`，支持自定义 SNI 域名，形成双重加密。

---

## 二、功能清单

- **服务端管理后台**：
  - 隐蔽自定义路径（如 `/a1b2c3/`）+ 自动生成 ECDSA P-256 自签名 HTTPS 证书 + PBKDF2-HMAC-SHA256 加盐密码哈希 + 可选 **2FA / TOTP 二次验证**（RFC 6238、8 组一次性 SHA-256 恢复码、纯 Go 离线 SVG 二维码）
  - 实时总览仪表盘 + 60 秒上下行实时波形图
  - 多端口转发规则管理：支持 `TCP直连`、`TLS监听`、`仅加密隧道（不暴露公网端口）` 三种模式；支持主备上游自动切换与一键测速
  - **屏蔽矿机固件抽水后门 & 多钱包在线热替换**：支持配置多个合法钱包白名单放行与多条「匹配 → 目标钱包」映射规则，自动拦截并将第三方固件暗藏的抽水后门钱包透明热替换回自有钱包
  - 非侵入式 Stratum 协议增强：被动识别矿机 Worker 名称、统计份额（提交/接受/拒绝），上游响应僵死时仅断开受影响单条会话
  - 一键生成/复制 `AT1.xxx` 客户端接入码（含 SHA-256 完整性校验）
- **客户端本地控制台**：
  - 一键导入 `AT1.xxx` 接入码自动同步密钥与端口映射表
  - 一键测试加密隧道连通性与真实 RTT 延迟（执行完整 ATTP 加密握手 + 加密 PING/PONG）
  - 支持主备隧道节点自动故障切换、实时流量监控与运行日志

---

## 三、快速编译与运行

### 1. 交叉编译多平台二进制（Windows PowerShell）
```powershell
.\scripts\build.ps1
```
编译产物位于 `dist/` 目录：
- `aerotunnel-server-linux-amd64` / `arm64` / `armv7` / `windows-amd64.exe`
- `aerotunnel-client-linux-amd64` / `arm64` / `armv7` / `windows-amd64.exe`

### 2. 本地测试运行
```powershell
# 启动服务端（首次运行会在控制台打印后台访问路径与随机初始密码）
.\dist\aerotunnel-server-windows-amd64.exe -config .\data\server-config.json

# 启动客户端（默认打开 http://127.0.0.1:43000/）
.\dist\aerotunnel-client-windows-amd64.exe -config .\data\client-config.json
```

### 3. Linux 服务器 / OpenWrt 一键部署
- **服务端**：将 `dist/aerotunnel-server-linux-amd64` 与 `scripts/install-server.sh` 上传到 VPS 同目录，执行 `bash install-server.sh` 选择 `1` 即可自动配置 BBR、连接数优化与 systemd 开机自启。
- **客户端**：将对应架构的 `aerotunnel-client-linux-*` 与 `scripts/install-client.sh` 上传到 Linux/OpenWrt，执行 `bash install-client.sh` 即可完成部署；升级时选择 `6. 升级客户端（保留 data）`。

### 4. Windows 客户端升级（配置不动，矿机自动重连）
新版包文件名带版本号，例如 `AeroTunnel-Client-Windows-x64-v1.0.9.zip`，包内附 **《升级说明.txt》**。

1. 把新版 `aerotunnel-client.exe` 复制到旧客户端目录，并改名为 `aerotunnel-client-windows-amd64.exe`（不要直接覆盖正在运行的 exe）。
2. 把包内 `update-client.ps1`、`update-client.bat`、`stop-client.ps1`、`stop-client.bat` 复制到旧目录（旧目录已有可跳过）。
3. 双击 **`更新客户端.bat`**（或 `update-client.bat`）：自动停止计划任务/进程 → 备份旧文件为 `aerotunnel-client.exe.bak-<时间戳>` → 替换 → 重启 → 打印**新版本号**、`client.log` 末尾和到隧道服务器的连接数。

- **连接影响**：客户端是单进程 TCP 转发，替换 exe 必须重启，现有矿机 TCP 连接会短暂断开（通常几秒），矿机会自动重连；请安排在低峰时段，无法做到真正 0 断线。
- **配置保留**：`data/` 目录（`client-config.json`、PSK、日志、`node-token.txt`）全程不改动，不需要重新导入接入码。
- 只想先停客户端（手动替换 exe）：双击 **`stop-client.bat`**，或执行 `stop-client.ps1`；它只停止计划任务与进程，**不删除**计划任务。
- 回滚：`powershell -ExecutionPolicy Bypass -File .\update-client.ps1 -Rollback`。
- 升级后用 `aerotunnel-client.exe -version` 确认版本；当前客户端版本见包内 `版本信息.txt`。

### 5. 常用命令行参数与一行更新
- 服务端一行更新 / 回滚：`sudo ./aerotunnel-server -update` / `sudo ./aerotunnel-server -rollback`
- 客户端一行更新 / 回滚：`.\aerotunnel-client.exe -update`（Linux: `sudo ./aerotunnel-client -update`）/ `-rollback`
- 自定义源与镜像加速：追加 `-update-url <latest.json地址>` 或 `-update-proxy <镜像前缀>`
- 服务端重置管理员密码：`./aerotunnel-server -config data/server-config.json -reset-password`
- 服务端终端应急关闭 2FA：`./aerotunnel-server -config data/server-config.json -reset-2fa`
- 客户端启动时直接导入接入码：`./aerotunnel-client -token "AT1.xxxx..."`


## SSL / HTTPS 证书中心（消除浏览器“不安全”警告）

服务端后台 **「设置 → SSL / HTTPS 证书中心」** 内置零依赖 ACME v2 客户端与无锁证书热替换引擎，更换证书后**无需重启服务**，同时热生效于 Web 管理后台、TLS/TTS 矿机端口以及 ATTP-TLS 加密隧道。

支持 3 种配置方式：

1. **一键免费申请 Let's Encrypt 权威证书（支持域名与纯公网 IP）**
   - **纯公网 IP 模式**（无需购买域名）：直接填写服务器公网 IPv4（如 `203.0.113.10`），自动采用 Let's Encrypt `shortlived` 短期证书规范（约 6 天有效），开启「后台自动续签」后，系统每 6 小时检查一次并在剩余不足 3 天时自动无感续签。
   - **域名模式**：先将域名 A 记录解析到服务器公网 IP，填写域名（如 `tun.example.com`，支持逗号分隔多个），签发 90 天证书并在剩余不足 30 天时自动续签。
   - **前提条件**：服务器 TCP `80` 端口未被 Nginx/Apache 等程序占用，且云厂商安全组/防火墙已放行 `80` 端口（验证完成后自动关闭 80 端口，不常驻监听）。
2. **粘贴 / 上传自定义 PEM 证书**
   - 支持直接粘贴或选择本地 `.crt/.pem`（完整证书链）与 `.key`（私钥）文件，后台自动校验匹配性并持久化到 `data/server.crt`、`data/server.key` 后热生效。
3. **加载服务器本地已有证书路径**
   - 若服务器已通过 `acme.sh` / `Certbot` / `x-ui` 等工具签发了证书，可直接填入服务器上的绝对路径（例如 `/root/cert.crt` 与 `/root/private.key`）一键复用并热生效。
4. **重置为自签名证书**
   - 点击右上角「重置自签名」可随时恢复为内置 ECDSA P-256 自签名证书。


## 商用运维与安全特性

- **防暴力破解与安全响应头**：服务端与客户端登录接口均内置基于源 IP 的滑动窗口防爆破锁定器（10 分钟内连续输错 5 次自动锁定该 IP 15 分钟），并下发 `X-Frame-Options: DENY`、`X-Content-Type-Options: nosniff` 等安全响应头。
- **7×24h 异常告警中心（Webhook）**：服务端 **「设置 → 运维异常告警通知」** 原生支持企业微信、钉钉、飞书、Telegram 及通用 JSON Webhook，在线设备持续低于阈值、恢复上线或主备矿池触发故障切换时自动推送通知。
- **整机配置一键备份与跨机秒级迁移**：服务端 **「设置 → 整机配置备份与跨机迁移」** 支持一键导出包含隧道 PSK 密钥、全部端口规则、分账预设与告警配置的 `.json` 快照，在新 VPS 上一键导入热恢复即可免重配迁移所有客户端。
- **时间显示跟随浏览器时区**：服务端概览图表、会话时间和控制台日志均以 Unix 毫秒时间戳下发，Web 控制台按访问者浏览器所在时区渲染，不同时区的客户看到的都是自己的本地时间；服务端日志文件仍按服务器系统时区（当前 VPS 为 UTC）记录，便于统一排障。
- **客户端主动心跳巡检与 Mux 连接池自愈**：客户端启动 5 秒后及每 30 秒自动执行一次心跳探测。v1.0.1 起改为**在现有 Mux 物理连接上原地 PING/PONG**（不再每次新建 TCP+TLS 探测连接），并只对连续 2 次无响应的**单条**物理连接做重建；连续失败阈值提高到 4 次并指数退避（30s→60s→120s→240s）。这样就避免了过去“新建探测连接失败 2 次 → 清空整个连接池 → 全部矿机同一秒掉线”的放大问题。
- **内置日志大小轮转防爆盘**：支持 `-log-file <path>` 参数，进程内自动按 `20 MB × 3` 滚动轮转日志文件，长期运行绝不撑满磁盘。
- **一键打包分发版**：执行 `.\scripts\package-release.ps1 -Repo https://github.com/<owner>/aerotunnel` 自动在 `release/` 生成版本化的 Windows 客户端包、Linux 客户端包、Linux 服务端包，以及 `SHA256SUMS` 和 `latest.json`。

### 本地校验

```powershell
node scripts/verify.js
```


## 可靠性与安全加固（当前版本）

- **分账 worker 常在线**：分账矿池连接在会话期间保持长连接，不再每个分账窗口结束后关闭，避免鱼池等矿池将抽水 worker 判定为频繁上下线。
- **分账窗口自动错峰**：同一条规则的多条矿机会话会领取不同相位，窗口按 `min(配置周期, 会话数 × 5 分钟)` 均匀铺开；单会话时周期自动压到 5 分钟。每条会话的切换频率不变，但矿池侧任意 5 分钟都能看到分账份额，不再整段周期“离线”。首次窗口只按已等待时间结算，长期比例仍精确等于后台设置。分账上游断线后由后台巡检主动重连，不再等到窗口前 3 秒。
- **重复份额本地拦截**：矿机固件在没及时收到份额回执时会重发同一份份额，矿池对第二份回 `duplicate` 并计入拒绝率。服务端现在按 `job_id + 份额参数` 缓存矿池对该份额的真实回执，重发时直接回放原回执、不再转发，矿池与矿机两侧的拒绝计数都保持干净。授权确认前到达的份额也会先缓冲，避免重连瞬间被判 `unauthorized-user`。
- **短 Job ID 无损路由**：分账窗口下发给矿机的 `job_id` 使用 8 字符不透明短 ID，规避部分 ASIC 固件对长 job_id 的截断；晚到的在途份额仍按短 ID 精确回传到对应分账矿池，不再误投主矿池造成 `job not found` 拒绝。
- **分账比例按时间片精确执行（v1.0.12 增强）**：每个分账目标按 `周期 × 比例` 累计时间信用，低于最小窗口的小比例（如 0.2%）跨周期累计；短连接在首次开窗前断开时，已产生有效份额但未结算的时间信用会归入该端口余量池由同端口活跃会话平滑补齐，同时分账长连接在非活跃期自动跟随大算力矿机的主池高难度原地补发 `suggest_difficulty`，避免低难度份额洪峰与断连漏抽；长期平均比例严格与后台设置一致。
- **后台改比例即时生效**：在管理后台修改分账比例、调度模式或分账矿池并保存后，服务端会自动重建该规则监听并断开其现有会话，矿机数秒内自动重连并按新比例运行；分账逻辑全部在服务端，**客户端无需更新**。分账周期（`fee_cycle_sec`）仅在服务端配置中设置，后台保存规则时会保留该值，不会被重置。
- **更合理的超时**：Stratum 规则的 `idle_timeout_sec` 最低按 15 分钟处理（新规则默认 1800 秒），避免比特币出块间隔内被误判断线并触发重连/陈旧份额。
- **上游 TLS 默认校验证书**：上游矿池 TLS 连接默认启用证书校验；如确需连接自签名矿池，可在 `server-config.json` 顶层设置 `"insecure_upstream_tls": true`。
- **客户端控制台默认不出网**：未设置管理密码时，客户端 Web 控制台强制仅监听 `127.0.0.1`（即使配置仍写着 `0.0.0.0`）；如需局域网访问，请先在控制台设置管理密码。
- **更强密码哈希**：新设置的管理密码使用 PBKDF2-HMAC-SHA256 600,000 次迭代；旧哈希仍可正常验证，并在下次改密时自动升级。
- **分账算力口径可解释**：概览「平均分账」默认按 15 分钟平均算力折算，并同时显示 24 小时口径与所用基准。分账只占每周期 3–10 秒，用 24 小时均值做分母会把瞬时算力显示成偏低，容易误判为「抽少了」。
- **拒绝原因分类统计**：按矿池回执把拒绝归入 `duplicate`、`stale-work`、`H-not-zero`、`unauthorized`、`low-diff`、`job-not-found`、`other`、`unknown` 八类（键固定，内存有界），概览页与在线设备表均可查看分布，用于确认拒绝率治理效果。
- **分账窗口同秒开窗计数**：同一规则在同一秒内打开多个分账窗口时会累加计数，并在概览的分账卡片上提示「同秒开窗 N 次」，用于量化矿池侧分账算力尖峰的来源（仅统计，不影响调度）。
- **只读集成 API（监控对接）**：服务端 **「设置 → 只读 API」** 可生成 `atk_` 前缀的 API Key，提供 `GET /api/v1/status`、`/api/v1/sessions`、`/api/v1/rules`、`/api/v1/logs?limit=N` 四个只读端点。密钥仅以 SHA-256 哈希落盘、生成后只显示一次，可随时吊销；只接受 `Authorization: Bearer`，只允许 GET/HEAD，默认关闭（关闭时返回 404），支持来源 IP / CIDR 白名单，且不下发 CORS 头。规则接口中的分账钱包做首尾掩码。
- **站点图标**：后台新增 `favicon.ico`（16/32/48/64/128/256 六种尺寸，渐变圆角方块 + 白色分层图形，与左上角品牌标识同款配色），随二进制内嵌，仅在后台基路径下提供，根路径 `/favicon.ico` 仍返回 404 以避免暴露后台位置。
- **端口下钻与排序（v1.0.11）**：服务端 **「端口转发」** 页点击任意端口行可展开在线矿机明细，支持点击表头按**矿工名**排序；客户端 **「本地监听端口映射」** 页同样支持点击映射行展开当前接入矿机列表（直显**矿机真实局域网 IP**、被动识别**矿工名**、在线时长与上下行流量），并支持按**局域网 IP** 和**矿工名**点击排序，展开与排序状态在自动刷新时保持不变。
- **单端口唯一分账矿工号与清爽列表（v1.0.10）**：分账矿工名使用 `{client_wallet}`（默认）时按转发端口自动收敛为唯一主客户子账户（矿池侧每个端口固定显示 1 个 `子账户.客户子账户` 矿工号，不受同端口杂散钱包或短矿工名提交影响）；服务端列表隐藏纯分账连接并移除「分账中」状态干扰。
- **客户端升级说明与版本化分发包（v1.0.9）**：Windows 客户端包文件名带版本号，包内新增《升级说明.txt》，明确自动备份/替换/回滚流程；升级不修改 `data\` 配置与令牌，重启时矿机连接会短暂断开并自动重连。客户端控制台内置「检查更新」，每天最多检查一次 Release 清单并提示新版本（只提示，不自动替换）。


## 软件服务费率说明

本软件免费提供下载与部署使用，费率标准公开透明：
- **矿池代理中转（Stratum 代理与加密隧道）**：按接入算力收取 **`2‰`（即 `0.2%`）** 作为软件持续研发与维护技术回报（源码配置位于 `internal/config/devfee.go`）。
- **纯 TCP 透明转发（`TP` 模式 / 通用 `TCP` 业务）**：**`0%`**，仅做底层字节转发，不解析协议且不收取任何费用。

## 联系与支持

- 联系 QQ：**3440413**（技术支持、定制与商用授权）
