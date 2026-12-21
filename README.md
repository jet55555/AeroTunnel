# AeroTunnel Mining — 加密隧道 + 矿机群控二合一矿场运维系统

### 🚀 核心定位：加密隧道 + 矿机群控，一个软件全搞定

> [!TIP]
> **独创「抗 DPI 双端矿池加密中转」与「跨品牌局域网矿机群控 + 免密进后台」深度融合的零依赖（~7 MB 单文件）矿场运维系统。**

**AeroTunnel Mining** 采用**纯 Go 标准库、零第三方依赖**构建，单文件静态编译，跨平台覆盖 Windows（原生无黑框系统托盘）、Linux `x86_64` / `ARM64` 及 `ARMv7 OpenWrt` 软路由，彻底终结矿场「装一套中转代理 + 再装两三套品牌群控工具」的割裂运维历史：

- **为什么与众不同（二合一闭环）**：客户端既是**抗 DPI 双端加密多路复用网关（`ATTP-Z` / `ATTP-TLS` + `Mux`）**，又是**全品牌局域网矿机群控中心（蚂蚁 / 神马 / 阿瓦隆 / 茉莉 / 金贝 / iPollo / 冰河 / Bitdeer SEALMINER / Auradine Teraflux / 通用 4028 + 本地免密进后台）**。粘贴服务端 `AT1.xxx` 接入码自动建好带本机局域网 IP 的加密端口 → 同界面扫出全网段矿机 → **批量改池一键指向本机加密端口下发** → 隧道延迟、算力、功耗、水冷温度、免密进矿机后台同屏闭环管理。
- **屏蔽矿机固件抽水后门**：针对第三方超频/改版矿机固件暗藏的抽水后门钱包，支持在服务端配置**多个合法钱包白名单**与**多条热替换规则**——合法矿机钱包原样放行并自动记忆每台矿机的真实 IP 归属；当固件偷切未知后门钱包时，优先按同连接/矿机真实 IP **自动精准返还回原客户自己的钱包**（共享 NAT 冲突或冷启动则回退兜底钱包），无需刷回原厂固件即可保护算力不流失。
- **完整覆盖鱼池（F2Pool）全量 17 大在运 PoW 主链 + 10+ 合并挖矿赠币**：原生内置 `BTC`、`FB`（分形比特币独立池）、`BCH`、`LTC`、`CKB`、`ETC`、`ETHW`、`CFX`、`KAS`、`ALPH`、`ALEO`、`ZEC`、`DASH`、`SC`、`QUAI`、`PRL`、`QTC` 官方预设与分账支持，无缝兼容 **LTC 一机多挖（DOGE/BELLS/LKY/PEP/JKC 等）**、**BTC 合并挖矿（FB/ELA/NMC 等）** 与**双挖（Dual Mining）**，并兼容任意标准 Stratum / 通用 TCP 矿池。

### 二合一架构 vs 传统矿场割裂方案

| 运维维度 | 传统方案（2～4 套软件拼凑） | AeroTunnel Mining（加密 + 群控二合一） |
|---|---|---|
| **软件数量与体积** | 中转代理 1 套 + 蚂蚁/神马/阿瓦隆官方群控各 1 套（或臃肿数据库监控平台） | **1 个 ~7 MB 单文件客户端**，零外部依赖、解压即用、Windows 无黑框常驻托盘 |
| **加密接入工作流** | 配好中转后查本机 IP → 切到各品牌群控软件重新扫网段 → 手工填本地代理 IP:端口 | 导入接入码或新增映射**自动带入本机局域网 IP** → 同界面扫全品牌矿机 → **批量改池一键关联本机加密端口** |
| **日常巡检与进后台** | 中转软件只见连接数，不见矿机高温/掉板/功耗；打开矿机网页每次都要查密码表弹窗输入 | **隧道流量/RTT + 算力/功耗/水冷均温峰值 + 点击 IP 本地免密反代直达矿机后台**同屏完成 |
| **多品牌混跑支持** | 蚂蚁、神马、阿瓦隆等混跑需同时开多个窗口来回切 | 一个表格统一纳管 **蚂蚁 + 神马（含 API 2.2.3 水冷）+ 阿瓦隆（水冷校准）+ 茉莉 Jasminer + 金贝 Goldshell + iPollo + 冰河 IceRiver + Bitdeer SEALMINER + Auradine Teraflux（新品牌只读）+ 通用 4028** |

> [!NOTE]
> **源码可见、非开源**：本项目采用 [AeroTunnel Source-Available License 1.0](LICENSE)，允许查看、构建和自用；禁止去除 0.2% 软件服务费率，禁止未经授权的分发、转售或托管服务。商用授权与技术支持请联系 QQ：**3440413**。

---

## 界面预览与核心卖点（v1.6.7）

### 1. 全品牌矿机局域网群控（蚂蚁 / 神马 / 阿瓦隆 / 茉莉 / 金贝 / iPollo / 冰河 / Bitdeer SEALMINER / Auradine Teraflux / 通用 4028 · 阳极铝 / 石墨 / 和纸三皮肤）
- **v1.6.7 阿瓦隆免密凭据对齐**：浏览器自动填充现在与 Go 的 IP 回读使用同一套选定逻辑——取第一条密码非空的匹配凭据；修复 UI 已保存 `root/空密码` 品牌规则时，后面的通配符/自定义密码被忽略、导致 IP 状态已能读取但浏览器仍提交错误默认密码的问题。仅 `root/root` 仍保留 `root/空密码` 单一兼容回退。
- **v1.6.6 阿瓦隆旧版页面兼容与免密缓存修复**：自动填充仅在独立隐藏 `#passwd` 标记存在时按 K230 哈希挑战处理，兼容可见密码框沿用 `id="passwd"` 的旧版登录页；矿机 Web 代理响应强制 `Cache-Control: no-store`，群控代理入口带防缓存参数，避免升级后 Edge/Chrome 复用旧注入脚本。校验通过后仍需在浏览器中通过本机代理 `/api/fleet/webproxy/<矿机IP>/` 打开后台。
- **v1.6.5 阿瓦隆 K230 真机固件适配**：按公开官方 15xHY/A1566HA 固件（`2025111202_773bb92`）修正免密后台——等待登录页 `get_auth.cgi` 挑战就绪后再按 `globalAuth + sha256(password)[:24]` 提交，K230 登录页不尝试空密码，并将页面脚本设置的 `auth` Cookie 经本机代理按矿机隔离转发；新增 `/updatenetwork.cgi` 实时回读静态/DHCP、IP、掩码、网关与 DNS（旧固件/鉴权失败时仍显示 IP未知且不影响算力遥测）。现场 `25070402_a664a0f`、`25102201_785effc` 真机待复测。
- **v1.6.4 阿瓦隆网络与批量静态 IP**：新增「最近一次本系统下发（非实时回读）」台账记录，列表、详情抽屉与单台表单明确区分历史记录与实时回读；群控批量坞新增「批量改网络」，支持批量静态 IP（默认保留当前 IP、逐台编辑目标 IP，统一掩码/网关/DNS）或 DHCP，任务串行执行并逐台显示结果；阿瓦隆免密后台兼容空密码、`root/root` 默认凭据、动态登录表单与有限重试（1566HA-512、15xHY 真机待现场验证）。
- **v1.6.3 一键更新与开机自启**：更新弹窗新增「立即自动更新」，点击即运行包内更新脚本并展示进度/失败日志，自动重启刷新；侧栏新增「开机自启」，可读取并一键开关 Windows 计划任务，支持检测并改写旧目录任务，不中断当前连接。
- **v1.6.2 笔记本布局与列表项设置**：宽度 ≤1600px 默认折叠为 74px 图标栏（可点侧栏边缘箭头展开并记住选择，≤1020px 保持图标栏）；≤1750px 自动收紧表格间距，1366×768 默认 13 列完整可见。矿机列表新增「列表项设置」，可勾选任意列，并可选显示 **12 个扩展信息列**：额定算力/达成率、散热/风扇、能效 J/T、份额/拒绝率、固件版本、MAC 地址、IP 获取方式、矿工名后缀、连续失败、首次发现、最后错误、最后刷新；设置自动保存并支持恢复默认列。
- **v1.6.1 更新体验**：修复新版本提醒不及时——无更新检查结果缓存由 24 小时缩短到 10 分钟，切回控制台自动复查；更新弹窗展示版本、发布时间与「本次更新」要点，推荐双击 `更新客户端.bat` 自动升级；Release 说明与 `latest.json` 更新摘要自动生成。
- **v1.6.0 UI 重设计**：左侧工作台侧栏 + 可见皮肤切换 **阳极铝 / 石墨 / 和纸**；阳极铝为银白与深空灰金属 + 钴蓝强调，石墨为石墨底 + 薄荷绿，和纸为暖米纸感 + 墨褐侧栏 + 苔绿与柿色；默认主题 **阳极铝夜间、石墨夜间、和纸日间**，可随时切换深浅；群控总览四张 KPI、矿机列表按「零算力 → 高温 → 正常」显式分组（组内 IP 升序），详情抽屉/模态/加密隧道页统一各皮肤材质；冰河品牌色采用独立极地青，避免与告警色混淆；阳极铝与石墨沿用原钛金工业中控的系统字体栈，KPI 与隧道状态大字为系统无衬线粗体，和纸使用衬线标题与数字；全部现有业务交互保留。
- 纯 Go 零依赖本地网段并发扫描与自动巡检，完整适配**蚂蚁 Antminer**（含 S21e Hyd / S21 Pro / L9 实测与能效估算功耗）、**神马 WhatsMiner**（含 API 2.2.3 / M63S++ 水冷采集）与**阿瓦隆 Avalon**（含 1566HA / 15xHY 水冷均温与峰值阈值校准）；v1.4.0 新增第一批 P0 **只读**品牌 **Jasminer（茉莉）**、**Goldshell（金贝）**、**iPollo**、**IceRiver（冰河）**，v1.5.0 新增第二批 P1 **只读**品牌 **Bitdeer SEALMINER**、**Auradine Teraflux**，支持识别、遥测、矿池、台账与诊断；写入控制待真实样机验证后开放。
- 矿机列表默认先按 IP 排序，但将 **0 算力（含离线）排在最前、高温告警其次、其余正常最后**；同组内按 IP 数值升序。
- 支持**批量改池（预览矿工名模板）、批量改网络（静态 IP / DHCP）、定位亮灯、批量重启/低功耗模式、机位标签、CSV 导出**，以及**点击 IP 本地免密反代直达矿机后台**（蚂蚁 HTTP Digest 零弹窗直通、神马/阿瓦隆自动填充；阿瓦隆支持空密码、`root/root` 与动态登录表单有限重试；私网防 SSRF 护栏、品牌/型号/网段默认密码管理）。

| 阳极铝 · 默认夜间 | 石墨 · 默认夜间 | 和纸 · 默认日间 |
|---|---|---|
| ![阳极铝群控](docs/screenshots/client-fleet-aluminum.png) | ![石墨群控](docs/screenshots/client-fleet-graphite.png) | ![和纸群控](docs/screenshots/client-fleet-washi.png) |

| 笔记本默认折叠侧栏（1366×768） | 列表项设置（可选扩展列） |
|---|---|
| ![笔记本折叠侧栏](docs/screenshots/client-fleet-laptop-collapsed.png) | ![列表项设置](docs/screenshots/client-column-settings.png) |

### 2. 客户端加密隧道控制台 & Windows 无黑框系统托盘
- **Windows 原生无黑框运行**：直接双击 `aerotunnel-client.exe` 或 `双击启动客户端.bat` 即自动驻留任务栏右下角系统托盘（绿蓝叠片高清图标），单击打开控制台、右键一键查看日志/数据目录/优雅退出，内置单实例防重复保护。
- **ATTP-TLS / Mux 多路复用**：单节点汇聚上百台矿机仅占 4 条加密长连接，原地 PING/PONG 心跳自愈，一键粘贴 `AT1.xxx` 接入码即可同步全部端口映射与密钥。

| 阳极铝 · 默认夜间 | 石墨 · 默认夜间 | 和纸 · 默认日间 |
|---|---|---|
| ![阳极铝隧道](docs/screenshots/client-tunnel-aluminum.png) | ![石墨隧道](docs/screenshots/client-tunnel-graphite.png) | ![和纸隧道](docs/screenshots/client-tunnel-washi.png) |

### 3. 服务端实时算力大盘与精准分账监控（莫兰迪深色）
- 实时 / 15 分钟 / 24 小时多口径算力趋势曲线、八类拒绝原因细分、主备矿池容灾、服务器 CPU/内存/协程资源监控，5,000+ 矿机并发内存占用低于 50 MB 级轻量水平。
- 精准时间片分账引擎（跨周期累计信用、短 Job ID 无损路由、重复份额本地去重），软件服务费（`dev_{client_wallet}`）与规则分账（`{client_wallet}`）矿工号完全独立统计。

![服务端实时概览仪表盘 - 莫兰迪深色](docs/screenshots/server-overview-dark.png)

### 4. 端口转发、固件抽水后门护盾与三皮肤宽屏 UI（钛金工业深色）
- 点击任意端口行即展开在线矿机明细（支持按矿工名排序），直观查看每台矿机的接入协议（`ATTP-Z` / `ATTP-TLS`）、算力、延迟、主份额与分账份额。
- 双端顶栏内置一体外观胶囊，支持 **浅色 / 深色 × 清透莫兰迪 / 苹果霜白 / 钛金工业** 6 套主题实时切换。

![服务端端口转发与矿机下钻 - 钛金工业深色](docs/screenshots/server-rules-titanium.png)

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
2. **客户端**：解压客户端包，Windows 直接双击 `aerotunnel-client.exe` 或 `双击启动客户端.bat`（无黑框自动驻留右下角托盘）；Linux 执行 `sudo bash install-client.sh` 选择安装。
3. **接入**：打开客户端控制台，粘贴 `AT1.xxx` 接入码完成导入（映射列表与新增映射均自动识别并展示 `本机局域网IP:端口` 可一键复制）；直接在「矿机群控」页扫描局域网并一键将矿池指向本机加密映射端口。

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
- **客户端本地控制台 & 局域网矿机群控**：
  - **多品牌局域网矿机群控（v1.1.0，v1.4.0 增加第一批 P0 只读品牌，v1.5.0 增加第二批 P1 只读品牌）**：零依赖并发扫描与自动巡检蚂蚁（Antminer）、神马（WhatsMiner API v2/2.2.3）、阿瓦隆（Avalon 水冷校准）、茉莉 Jasminer、金贝 Goldshell、iPollo、冰河 IceRiver、Bitdeer SEALMINER、Auradine Teraflux 及通用 CGMiner 4028 矿机；前三品牌支持完整写入/控制，P0/P1 新品牌当前只读遥测/矿池/诊断（写操作明确拒绝，待样机验证）；支持功耗实测与能效估算、水冷/风冷告警自动校准、批量改池（模板预览）、定位亮灯、重启、机位标签、CSV 导出
  - **本地免密后台反代 & 默认密码管理（v1.1.0，v1.1.2 修复神马 LuCI 根路径）**：支持点击矿机 IP 通过本机反代免密直达矿机 Web 后台（蚂蚁 HTTP Digest 零弹窗直通，神马/阿瓦隆自动填充，私网防 SSRF 护栏），支持「品牌默认 + 型号/网段覆盖」分级凭证；修复神马后台根路径/动态资源逃逸误入客户端控制台返回“未知接口”，并按矿机隔离代理 Cookie
  - **矿机网络识别与品牌化配置（v1.2.0，v1.6.5 扩展）**：自动标识主矿池矿工名后缀与本机 IP 不一致的矿机（如 IP 末段 `.50` 却使用 `.2x51`），支持筛选与数量统计；展示当前为静态 IP、DHCP 或未知，以及掩码、网关、DNS、主机名；支持按品牌实际能力单机下发静态 IP / DHCP、网关、DNS，蚂蚁与神马可回读；阿瓦隆可写，旧固件无可靠回读（显示未知并提示重启生效），K230 新版 Web 固件通过 `updatenetwork.cgi` 回读实时状态；错误配置前强制确认并提示断线风险
  - **AI 故障诊断包（v1.3.0）**：抽屉内可填写故障现象后一键导出脱敏 ZIP，内含 `README-AI.md`、`report.json`、状态/网络/功耗/错误码与可用日志。神马通过官方加密 `download_logs` 导出完整日志包，覆盖 `system.log`、`miner.log`、`power.log`、`upfreq_test.log`、`api.log`；蚂蚁尽力导出当前/历史日志，阿瓦隆无可靠日志接口时仍导出状态并注明原因。密码/Token/PSK/Authorization/Cookie 等会脱敏，可直接交给 AI 分阶段定位故障
  - **Windows 无黑框原生系统托盘（v1.1.0）**：纯 Go Win32 API 零依赖实现，高清绿蓝 Logo 图标、单实例防重复、左键打开控制台、右键查看日志/数据目录/优雅退出
  - **统一三皮肤宽屏控制台（v1.1.0）**：双端顶栏一体外观胶囊，支持浅色/深色 × 清透莫兰迪 / 苹果霜白 / 钛金工业主题实时切换
  - 一键导入 `AT1.xxx` 接入码自动同步密钥与端口映射表；手动新增本地监听映射时**自动识别并带入本机真实局域网 IP**（智能过滤虚拟网卡，支持多网卡点选与一键复制矿机接入地址）；本地监听 IP 明确为本机网卡 IP（不是矿机 IP），`0.0.0.0` 表示监听全部本机网卡
  - **矿池建议（v1.3.0）**：批量改池默认仅预填矿池 1，矿池 2/3 的 URL/矿工名/密码全部留空；留空下发会真正清除旧备用池（含阿瓦隆 3 槽写入）

---

## 二（附）、支持币种全景矩阵 & 合并挖矿 / 双挖处理机制

### 1. 鱼池（F2Pool）全量 17 大在运 PoW 主链内置支持表

系统已同步鱼池最新在运 PoW 矿池清单（已自动剔除鱼池已关停的 RVN / HNS / IRON / ZEN / KDA / SPACE / NEXA 失效矿池），开箱提供官方 Stratum 预设与精准时间片分账支持：

| 币种代号 | 名称与算法 | 内置鱼池官方预设地址 | 挖矿账户模式 & 合并挖矿生态说明 |
|---|---|---|---|
| **BTC** | Bitcoin (`SHA-256d`) | `stratum+tcp://btc-asia.f2pool.com:1314` | 鱼池账户名 · **自动合并挖矿 `FB` + `ELA` + `NMC` + `HTR`**（高难度 `suggest_difficulty` 自适应对齐） |
| **FB** | Fractal Bitcoin (`SHA-256d`) | `stratum+tcp://fb.f2pool.com:5700` | 鱼池账户名 · 分形比特币无许可独立算力池（已启用 SHA-256 高难度自适应对齐） |
| **BCH** | Bitcoin Cash (`SHA-256d`) | `stratum+tcp://b4c.f2pool.com:1228` | 鱼池账户名 · 已启用 SHA-256 高难度自适应对齐 |
| **LTC** | Litecoin (`Scrypt`) | `stratum+tcp://ltc-asia.f2pool.com:3335` | 鱼池账户名 · **自动合并挖矿 `DOGE` + `BELLS` + `LKY` + `PEP` + `JKC` + `DINGO` + `SHIC`** |
| **CKB** | Nervos Network (`Eaglesong`) | `stratum+tcp://ckb.f2pool.com:4300` | 鱼池账户名 · 蚂蚁 K7 / 金贝 CK 系列主力币种 |
| **ETC** | Ethereum Classic (`Etchash`) | `stratum+tcp://etc-asia.f2pool.com:8008` | 鱼池账户名 · 兼容 Stratum 与 `eth_submitLogin` / `eth_submitWork` |
| **ETHW** | EthereumPoW (`Ethash`) | `stratum+tcp://ethw.f2pool.com:6688` | 鱼池账户名 · 蚂蚁 E9 Pro / 茉莉 X16 系列直连 |
| **CFX** | Conflux (`Octopus`) | `stratum+tcp://cfx.f2pool.com:6800` | 鱼池账户名 · 标准 / Eth 系 Stratum 兼容 |
| **KAS** | Kaspa (`kHeavyHash`) | `stratum+tcp://kas.f2pool.com:1430` | 鱼池账户名 · 蚂蚁 KS 系列 / 冰河 KS 系列直连 |
| **ALPH** | Alephium (`Blake3`) | `stratum+tcp://alph-asia.f2pool.com:5630` | 鱼池账户名 · 蚂蚁 AL1 / 金贝 AL 系列 / 冰河 AL 系列直连 |
| **ALEO** | Aleo (`zkSNARK PoW`) | `stratum+tcp://aleo.f2pool.com:4430` | 鱼池账户名 · 标准 TCP Stratum（SSL 端口为 `aleo.f2pool.com:4420`） |
| **ZEC** | Zcash (`Equihash`) | `stratum+tcp://zec.f2pool.com:3357` | 鱼池账户名 · 蚂蚁 Z15 Pro 等 Equihash ASIC 直连 |
| **DASH** | Dash (`X11`) | `stratum+tcp://dash.f2pool.com:5588` | 鱼池账户名 · 蚂蚁 D9 / D7 等 X11 ASIC 直连 |
| **SC** | Siacoin (`Blake2b-Sia`) | `stratum+tcp://sc.f2pool.com:7788` | **免登录纯 76 位钱包地址挖矿**（系统自动豁免账户名内置服务费，自定义分账需填 SC 钱包地址） |
| **QUAI** | Quai Network (`ProgPoW`) | `stratum+tcp://quai.f2pool.com:6900` | 鱼池账户名 · 标准 Stratum 直连 |
| **PRL** | Pearl (`PearlHash`) | `stratum+tcp://pearl.f2pool.com:5500` | 鱼池账户名 · 原生支持对象式 `mining.notify` / `target` 难度解析 |
| **QTC** | Quantus (`Poseidon2`) | `stratum+tcp://qtc.f2pool.com:4500` | 鱼池账户名 · 标准 Stratum 直连 |

> [!TIP]
> 除以上 17 大鱼池预设币种外，AeroTunnel 同样支持接入 ViaBTC、AntPool、SpiderPool、Binance Pool、2Miners、WoolyPooly 等任意全球矿池，或使用 **`TP 透明直转 / 通用 TCP`** 模式承载任意私有协议流量。

### 2. 合并挖矿（Merged Mining）与双挖（Dual Mining）处理机制

AeroTunnel 针对**合并挖矿（单连接一机多收）**与**双挖（单机双算法双连接）**两种完全不同的底层协议模型做了原生适配：

1. **合并挖矿（Merged Mining / AuxPoW）—— 如 `LTC + DOGE/BELLS/LKY/PEP/JKC`、`BTC + FB/ELA/NMC`**
   - **协议原理**：矿机（如蚂蚁 L9 / L7、S21）全程**只建立 1 条 Stratum 连接、只提交 1 份主链 Share**，所有赠币均由矿池服务端按接收该份额的**子账户**自动同步核算派发，无需开启第二个端口，也不增加任何网络带宽。
   - **转发与分账归属**：
     - 正常挖矿窗口：份额以客户矿工号送达矿池，客户子账户自动获得 100% 主币 + 全部合并赠币收益；
     - 分账时间窗口：时间片切至分账子账户时，矿池按时间片比例将主币**连同全部合并赠币（DOGE / BELLS / PEP / FB / ELA 等）**自动结算至分账鱼池子账户。
   - **运维必读提醒**：使用合并挖矿分账时，**请务必提前在鱼池后台为你的分账收款子账户绑定好 DOGE、BELLS、LKY、PEP、FB、ELA 等全部赠币的收款钱包地址**，避免因未绑定地址导致矿池无法派发赠币。

2. **双挖（Dual Mining）—— 如 `ETC + KAS`、`ETC + ALPH`、`CFX + KAS` 或 `+ ZIL`**
   - **主流独立双连接双挖**：双挖矿机/内核会同时向 **2 个不同矿池端口** 发起 2 条独立 Stratum 连接。
     - **标准配法**：在服务端分别创建主币规则（如 `15801` 选 `ETC`）与副币规则（如 `15802` 选 `KAS`）→ 复制**同一个 `AT1.xxx` 接入码**导入客户端，客户端自动在本地同时监听 `<本机局域网IP>:15801` 与 `<本机局域网IP>:15802` → 矿机主算法填 `:15801`、副算法（Dual Pool）填 `:15802`。
     - **底层优势**：两条算法流在客户端自动汇入**同一个 `ATTP / Mux` 加密连接池**出境（无需部署两套客户端），在服务端按各自币种**独立统计算力曲线、独立按时间片分账到对应币种鱼池预设**（ETC 进 ETC 池，KAS 进 KAS 池，绝不跨币种串流）。
   - **单端口分时混流代理（如部分第三方 `+ ZIL` 单端口切换池）**：若上游矿池本身在单条 TCP 连接内混发两种异构协议报文，建议将该服务端端口设为 `TP 透明直转` 或 `通用 TCP` 模式走纯加密隧道直通，避免单币种分账状态机干扰切币帧。
   - **群控批量改池防呆**：标准 ASIC 矿机的 `矿池 1 / 矿池 2 / 矿池 3` 均为**同一算法的主备容灾槽位**；合并挖矿机型只需填主币端口，双挖机型的第二算法请配置到其专属副币矿池栏位。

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
新版包文件名带版本号，例如 `AeroTunnel-Client-Windows-x64-v1.6.7.zip`，包内附 **《升级说明.txt》**。

**推荐一键自动升级**：
1. 客户端左侧点 **「检查更新」**，打开更新窗口后点 **「立即自动更新」**；客户端会自动运行包内 `update-client.ps1`（等同 `更新客户端.bat`），窗口显示下载/校验进度与失败日志，成功后自动重启并刷新页面。
2. 也可以直接双击客户端目录的 **`更新客户端.bat`**（或 `update-client.bat`），无需先手动下载新版。
3. 脚本调用客户端内置更新引擎：读取 GitHub 最新 Release 的 `latest.json` → 自动下载 Windows 客户端包 → SHA-256 校验 → 停止计划任务/进程 → 备份旧 exe 为 `aerotunnel-client.exe.bak-<时间戳>` → 替换 → 自动重启并打印新版本号。
4. `data/` 目录不会改动；矿机连接会短暂断开几秒后自动重连。

![客户端新版本弹窗 - 展示发布时间、本次更新要点与立即自动更新](docs/screenshots/client-update-modal.png)

- **离线升级**：解压新版 zip，把 `aerotunnel-client.exe` 复制到旧目录并改名为 `aerotunnel-client-windows-amd64.exe`，然后执行 `update-client.bat -NewExe .\aerotunnel-client-windows-amd64.exe`（旧版批处理可执行 `powershell -ExecutionPolicy Bypass -File .\update-client.ps1 -InstallDir . -NewExe .\aerotunnel-client-windows-amd64.exe`）。
- **旧版目录自动升级**：若旧目录的 `update-client.ps1` 还是旧版，可先执行 `irm https://github.com/jet55555/AeroTunnel/releases/latest/download/update.ps1 | iex` 或手动更新脚本；新包已内置自动下载逻辑。
- **连接影响**：客户端是单进程 TCP 转发，替换 exe 必须重启，现有矿机 TCP 连接会短暂断开（通常几秒），矿机会自动重连；请安排在低峰时段，无法做到真正 0 断线。
- **配置保留**：`data/` 目录（`client-config.json`、PSK、日志、`node-token.txt`）全程不改动，不需要重新导入接入码。
- **开机自启**：客户端左侧点 **「开机自启」** 可查看并一键开关 Windows 计划任务 `AeroTunnelClient`（UAC 授权）；开启后登录 Windows 自动在后台启动当前目录客户端，不中断当前连接。也可使用包内 `安装开机无黑框后台自启.bat` / `卸载开机自启.bat`。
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

- **全品牌矿机群控与本地免密反代（v1.1.0）**：新增零依赖 `internal/miner` 矿机群控引擎，覆盖蚂蚁、神马（含 API 2.2.3 水冷机型）、阿瓦隆（含 1566HA / 15xHY 水冷校准）及通用 4028 协议，内置功耗采集/能效估算、网段并发扫描、批量改池/控制、台账持久化与本地私网防 SSRF 免密反代；客户端同步提供 Windows 原生无黑框系统托盘、高清 EXE 图标及双端三皮肤（莫兰迪 / 霜白 / 钛金）宽屏界面。
- **服务费矿工号独立与完整性自检（v1.1.0）**：内置 0.2% 软件服务费使用独立矿工模板 `dev_{client_wallet}`，与规则分账默认模板 `{client_wallet}` 彻底分离（支持带前后缀的占位符与端口级收敛，超长钱包仍保留 `dev_` 前缀不撞名）；服务费配置采用 AES-256-GCM 密文封装 + HMAC-SHA256 完整性签名，服务端启动时强制校验防篡改。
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
