# AeroTunnel Mining — 加密隧道 + 多品牌矿机群控二合一矿场运维系统

> 💼 **付费服务｜矿场收益体检**：48 小时出报告（矿池实收 vs 矿机算力的逐项对账、钱包 / 矿池 / 固件配置核对、修复清单 + 30 分钟解读），不索要私钥，不满意 7 天全退。前 5 家 **$199**（正价 $299）；上线陪跑 **$999/站**。
> 详情与免费自查清单：https://jet55555.github.io/aerotunnel-audit/
### 🚀 核心定位：加密隧道 + 多品牌矿机群控，一个软件全搞定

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

## 软件界面

> 以下为 v1.6.9 实际客户端 / 服务端界面（深 / 浅两套外观成对展示）。截图使用本地脱敏演示数据，不代表现场矿机、钱包或节点信息。

### 客户端 · 全品牌矿机群控
统一纳管蚂蚁 / 神马 / 阿瓦隆 / 茉莉 / 金贝 / iPollo / 冰河 / Bitdeer SEALMINER / Auradine Teraflux / 通用 4028；自动按「零算力 → 高温告警 → 运行正常」分组，异常优先置顶，组内按 IP 排序。

| 深色 | 浅色 |
|---|---|
| ![客户端矿机群控 · 深色](docs/screenshots/client-fleet-dark.png) | ![客户端矿机群控 · 浅色](docs/screenshots/client-fleet-light.png) |

- **概览 KPI**：矿机总数 / 在线率、实时总算力与平均算力、实时功耗与能效、需要关注（高温 / 零算力 / 掉板 / 离线）。
- **列表能力**：品牌筛选、状态筛选、搜索、实时算力进度条、算力板状态点、均温 / 峰值、功耗 / 模式、主矿工名、矿池地址、运行时间与单机操作。
- **批量操作**：勾选后弹出底部批量坞，支持批量改矿池、批量改网络（静态 IP / DHCP）、刷新、点灯 / 熄灯、切换功耗模式、标机位、批量重启与移出。
- **窄屏适配**：宽度 ≤1200px 时品牌只保留「全部 / 蚂蚁 / 神马」3 个，其余收入「更多品牌」下拉，并尽量让品牌、搜索框、状态下拉保持同一行；≤480px 自动换行避免溢出。

### 客户端 · 矿机详情与诊断
点击任意矿机行打开详情抽屉：实时 / 平均算力、均温 / 峰值、功耗 / 能效、网络配置、设备信息、算力板状态、矿池配置与单机维护操作同屏查看。

| 深色 | 浅色 |
|---|---|
| ![矿机详情与诊断 · 深色](docs/screenshots/client-miner-detail-dark.png) | ![矿机详情与诊断 · 浅色](docs/screenshots/client-miner-detail-light.png) |

- 支持单机刷新、修改矿池、网络设置、开启 / 关闭点灯、重启矿机、编辑机位与导出 AI 诊断包。
- 网络与矿池配置区分实时回读与历史下发记录；只读品牌（如 Bitdeer、Auradine）会明确标注能力边界。
- **可能故障提示（v1.6.14）**：状态列直接显示候选线索，详情抽屉分开展示已确认现象、可能原因、安全排查建议与原始证据；优先提示散热/水冷通道受阻线索，待配置矿池不算硬件故障，未知厂商码只保留原值；旧数据明确标注历史状态，不自动执行任何处置。规则与证据边界见 [docs/FAULT-HINTS.md](docs/FAULT-HINTS.md)。
- **故障诊断增强（v1.6.15）**：详情卡可记录现场实际处理原因（仅分类枚举、本地保存最多 500 条，供后续规则校准，不自动学习或控制设备）；诊断包附带结构化可能故障线索供与日志/遥测对照，接入 Jasminer 网络状态提示。
- **服务端矿场故障监控（v1.6.16）**：客户端启用 Mux 时默认经既有加密控制流周期上报脱敏故障摘要（可配置关闭/间隔/站点）；服务端管理后台新增只读「矿场故障」页签，集中查看多站点矿机、只读详情和历史/离线标记，并汇聚现场原因回填。服务端不下发矿机控制命令；详见 [docs/FAULT-HINTS.md](docs/FAULT-HINTS.md)。
- **矿场故障 Webhook 告警（v1.6.17）**：运维告警设置可选开启严重/警告故障通知（默认关闭）；新故障推送一次、持续不重复、恢复/过期发恢复通知、冷却期内防抖；待配置等 info 不告警，只通知不处置设备。
- **GPU 矿工实例/模板编辑与工作目录简化（v2.0.5）**：本机矿工实例和网关本地模板均支持编辑/取消编辑；模板矿池地址/钱包/密码保持只写不回显、留空保持原值；`work_dir` 改为可选，留空默认取 `exe_path` 所在目录。

- **v2.1.11 矿工进程接管防丢失**：GPU Agent 使用 Win32 API 三态校验持久化矿工 PID，瞬时查询失败不再删除接管记录或误报「矿工由外部启动」；外部进程报错补充手动处理指引；同步升至 `v2.1.11`。
- **v2.1.10 纯本机 GPU 调参门禁同步**：纯本机模式开启「允许本机调参」后自动同步网关级调参开关，修复本机 GPU 页面误显示「当前为只读」；只读提示精确指出原因；同步升至 `v2.1.10`。
- **v2.1.9 超频入口收敛与矿工参数预设**：单卡超频入口收敛为轻量文字入口/行末操作，移除风险勾选框与 confirm 弹窗仅保留静态提示；矿工实例编辑新增 SRBMiner-MULTI 超频预设（RTX 2060/3060 Ti/3070/4070/4090，默认/静音/均衡/性能/自定义），预览并一键幂等填入 `--gpu-*` 参数；同步升至 `v2.1.9`。
- **v2.1.8 NVML 锁频能力降级与回滚容错**：不支持项（如 RTX 2060 显存锁频）运行中自动从库存隐藏，基线恢复跳过不支持的复位，不再误报「恢复基线失败」；同步升至 `v2.1.8`。
- **v2.1.7 客户端默认管理员运行**：Windows 安装脚本创建的计划任务默认最高权限；一行更新脚本检测到任务缺失/非最高权限时自动请求 UAC 提权并创建/修正 `AeroTunnelClient` 最高权限任务，再更新启动客户端；同步升至 `v2.1.7`。
- **v2.1.6 矿工进程跨客户端重启接管**：Agent 持久化自己启动的矿工 PID，客户端在线升级/重启后自动校验程序名并重新接管运行中的矿工，停止/重启按钮继续可用；手动外部启动的进程仍保持安全保护；同步升至 `v2.1.6`。
- **v2.1.5 GPU 调参白名单默认修复**：Agent `tuning_guards.allowed_devices` 留空时允许全部已探测设备（仍受总开关/风险确认约束），修复单卡超频提示「该设备未加入 Agent 调参白名单」；显式白名单保持严格校验；同步升至 `v2.1.5`。
- **v2.1.4 矿工启动失败诊断与本机启停恢复**：GPU Agent 启动矿工前校验程序文件与工作目录并返回具体失败原因/写入日志，不再只提示「启动矿工进程失败」；客户端本机模式工具栏补回启动/停止/重启矿工按钮；同步升至 `v2.1.4`。
- **v2.1.3 GPU 模式界面与逐卡超频**：客户端右上角与列表顶部改为醒目的「GPU 本机模式 / GPU 网关模式」模式徽标与状态条，无模板时隐藏批量栏与详情弹窗的模板控件；本机模式直接列出全部显卡，本机与网关模式均支持单卡超频抽屉（核心/显存偏移、功耗墙、风扇策略，独立应用/恢复默认，离线或无权限只读禁用）；Windows NVIDIA GPU Agent 新增纯 Go NVML 后端（零 CGO，缺少 NVML 时自动回退 `nvidia-smi`），补齐逐卡偏移/风扇/状态与失败自动回滚，AMD 暂保持只读/不支持提示；同步升至 `v2.1.3`。
- **v2.1.2 GPU 网关统一矿机头与按网关分组**：纯网关不再占 GPU 矿机行与 KPI；客户端列表顶部显示当前网关名称/局域网 IP/在线/角色/站点，服务端 GPU 主机按网关分组头展示并移除重复站点网关列，带卡或带矿工的网关本机仍保留列出；同步升至 `v2.1.2`。
- **v2.1.1 服务端故障监测页视觉降噪**：取消故障列表整行红/黄/蓝铺底与彩色硬边框胶囊，改为留白底色 + 活跃故障左侧 3px 语义细线 + 状态圆点文字；顶部 KPI 合并为一体化分段指标带，展开档案压平为两栏时间线，历史统计去除彩虹进度条与卡片套框，底部客户端回填记录默认折叠；同步升至 `v2.1.1`。
- **v2.1.0 GPU 真实算力与网关本地控制**：SRBMiner-MULTI 原生 API 与 XMRig `/2/summary` 真实算力/逐卡/份额解析，新增 lolMiner、GMiner、T-Rex、Rigel、BzMiner、TeamRedMiner、OneZeroMiner、WildRig Multi 与自定义；`api_url` 留空自动从 `--api-port`/`--http-port` 推导；客户端 GPU 管理补齐实时总算力 KPI、主机多选批量控制与单机管理/调参工作台，网关与节点设置纯本机模式默认隐藏模板区并改为实例卡片 + 编辑抽屉；ASIC 双端新增 2 档「IP/矿工后缀不一致」置顶与靛紫分组（仅上报脱敏布尔 `worker_ip_mismatch`）；修复登录页 2FA 验证码输入框样式。
- **客户端导航合并与 GPU 管理列表/设置分离（v2.0.9）**：桌面一级菜单精简为「加密隧道 / ASIC群控 / GPU 管理」，移动端底栏精简为「隧道 / ASIC群控 / GPU管理 / 设置」；原「矿机群控」与「ASIC群控」合并为统一 `ASIC群控`，页内分「本地矿机 / 服务端接入与模板」双子页签及右上「服务端远控」状态胶囊（旧 `control` 视图自动落到服务端接入）；「GPU 管理」拆分为「GPU 矿机列表 / 网关与节点设置」双子页签、右上「GPU 网关」状态胶囊，列表展示 4 格 KPI、异常优先排序与逐卡遥测，设置页集中网关接入、安全门禁、站点本地模板与本机内嵌 GPU 主机配置；客户端 GPU 网关新增脱敏遥测缓存与 `POST /api/gpu-gateway/hosts/refresh` 主动刷新接口（未纳管服务端也可实时查看，不返回主机令牌）。
- **故障监测改版与故障历史混合存储（v2.0.8）**：服务端新增权威故障历史 `data/fault-history.ndjson`（追加写/0600/崩溃截断尾行恢复/默认 90 天最多 5 万条轮转）与人工登记实际故障（绑定当前/历史事件或独立巡检，记录分类/部件/备注/处置状态/操作人，支持 `POST /api/faults/manual/update` 编辑/追加补录并保留不可变 `manual_edit` 审计、`GET /api/faults/manual/audit` 查询）；服务端每 10 分钟自动维护，关闭过期代理遗留的进行中事件并按保留策略轮转压缩；FaultHub 自动对比快照开启/关闭事件并幂等合并客户端增量事件批次；新增管理员会话接口 `GET /api/faults/history`（筛选/分页/事件/按矿机聚合）、`GET /api/faults/history/stats`、`POST /api/faults/manual`、`GET /api/faults/history.csv`，保留既有故障汇总/详情/客户端回填接口兼容；客户端新增 `data/fault-history.ndjson` 本地近期缓冲（默认 14 天、可配 7–30 天、限长轮转）与离线队列，摘要携带 `events`（≤50/批、`omitempty`）上报并在 ack 后清理，兼容旧服务端/旧客户端，本地控制台新增只读 `GET /api/fleet/faults/history` 与群控页可折叠本地缓冲/上报队列面板；默认「当前故障矿机」只列活跃故障并隐藏正常矿机，行内展开单机历史与最近人工确认，历史视图提供近 30 天高频复发榜、人工确诊实际故障分布、事件明细/按矿机聚合切换与手动登记/编辑补录弹窗。详见 [docs/FAULT-HINTS.md](docs/FAULT-HINTS.md)。
- **服务端 GPU 主机列表优化（v2.0.7）**：紧凑表格新增型号聚合/最高温功耗、总算力与份额、模板/矿池、相对上报时间等列；默认异常置顶并支持表头排序；展开区改为逐卡遥测微表与矿工明细；同步增强卡片视图并修复桌面 `.gpu-card-metrics` 样式缺失。纯前端改动，不改后端 API/协议/门禁。
- **GPU 一行参数调参、nvidia-smi 锁频与 hashrate.no 预设（v2.0.6）**：服务端 GPU 工作台新增 `tune_profile` 一行参数调参（支持 lolMiner/Rigel/key=value 写法，实时预览并标记当前驱动支持项，可一键仅提取支持项），单卡与批量均可；`nvidia-smi` 新增 `-lgc/-lmc` 核心/显存锁频与 `-rgc/-rmc` 基线恢复；内置 hashrate.no 离线预设（RTX 3060~5090 × CFX/RVN/ERG/XEL/ETC/NEXA/ALPH）按型号/币种筛选一键填入；主机列表/卡片与批量栏新增启动矿工、重启矿工、重启主机快捷按钮，继续走服务端预检与风险确认。
- **客户端菜单与 GPU 矿工参数交互（v2.0.4）**：「服务端群控」文案统一为「ASIC群控」（移动端底部导航为「ASIC」）；矿工启动参数支持空格/换行分隔与引号包裹含空格路径，占位示例去除钱包/矿池等敏感内容。
- **GPU 群控简化（v2.0.3）**：同一 Windows `aerotunnel-client.exe` 内嵌 GPU Agent，单机开启「本机 GPU 主机」即可由本机网关自动登记，无需另装 `aerotunnel-gpu-agent.exe` 或手填 IP/令牌；`--gpu-node` 可作为纯主机节点只监听局域网 43600。网关新增「扫描局域网 GPU 主机」，发现后通过 X25519 + 6 位配对码 + AES-256-GCM 密文传输令牌完成安全配对（默认需主机本机允许，可临时开启 2 分钟配对窗口）；独立 Agent、手动配对与既有模板继续兼容，令牌不上传、不写日志、不回显。详见 [docs/GPU-CONTROL.md](docs/GPU-CONTROL.md)。
- **群控界面统一改版（v2.0.2）**：客户端与服务端顶部概览压缩为 2 行（标题操作 + 4 组紧凑指标），LOGO/favicon 统一为三层堆叠图形（服务端蓝、客户端琥珀橙）；矿机列表统一 13 列（服务端 IP 单元格前置矿场/站点代理前缀），快捷操作统一为纯文字「重启 / 定位 / 矿池 / IP / ⋯」；客户端列表去标题块并把筛选/搜索（约 270px）/状态与操作按钮上移同一区域；服务端工具栏含矿场选择、刷新数据及扫描网段/默认密码/网段设置/列表项设置/刷新所选/CSV/紧凑按钮，移动端保留底部导航且矿场/状态选择同排、列表卡片化；客户端「服务端群控」独立入口，已保存模板默认横向排列；刷新保留主视图/页签并统一「矿场接入」文案。
- **服务端 GPU 群控页重构（v2.0.2）**：4 子页签（主机与显卡 / 任务中心 / 网关与模板 / 操作审计），顶部 5 项 KPI 与安全门禁条；主机列表表格/卡片切换、双「全选当前列表」选择框、一键展开显卡温/功/扇/频率/利用率遥测；原生 `<dialog>` 主机工作台支持矿工启停/重启/切模板、单卡与多卡批次调参（功耗墙滑块、风扇、核心/显存偏移、恢复基线）、延迟主机重启；高风险操作先经服务端 preflight 并在确认弹窗展示阻断原因与风险勾选，底部任务状态条 2 秒追踪；网关在线/总主机顺序修正、脱敏模板目录与 GPU 操作审计接入。
- **手机端 390px 重排（v2.0.2）**：四页（服务端矿场管理 / GPU 群控、客户端矿机群控 / 服务端群控接入）统一顶栏（品牌 + 版本 + 方形图标按钮）、2×2 高可读 KPI 卡片与瘦身工具栏（全宽搜索 + 双下拉 + 刷新 / 扫描 / 更多，桌面按钮收入「更多」菜单）；客户端改为底部 5 格固定导航并新增移动端品牌筛选；矿机卡片 3 列指标 + 5 个等宽操作（桌面表格保持 ⋯），GPU 主机卡片 3 列指标 + 4 个等宽操作；控制面板信息条改为逐行键值表（长 ID 独占一行）、开关卡片与模板卡片重排。
- **矿场管理列表排序与异常展示（v2.0.2）**：异常行改为整行统一渐变背景；服务端矿场管理表头支持点击/键盘升序、降序排序（覆盖全部数据列，带排序箭头），排序由服务端跨全部分页执行；默认及任意列排序始终将 0 算力 / 异常告警矿机按全站全局置顶到第 1 页顶部，修复异常矿机落到第二页头部的问题。
- **登录 2FA 稳定性修复（v2.0.2）**：后台刷新与任务轮询仅在主界面可见时执行，登录页收到后台 401 时不再清空或隐藏正在填写的二次验证动态码输入框。
- **节点名称展示缩短（v2.0.2，方案 A）**：默认节点名「AeroTunnel 加密隧道节点」在服务端矿场管理列表及 GPU 群控展示中折叠为「隧道节点」（如 `ZR · 隧道节点 · 192.168.8.90`），自定义节点名保持原样、超长省略且悬停可看完整名称；矿场接入管理表与后端数据不变。
- **服务端矿场群控 Stage A/B/C（v2.0.0）**：在既有加密 Mux 控制流上新增站点代理纳管与受控任务控制面。一次性接入码 + Ed25519 challenge 签名；客户端默认关闭，本地显式启用后才接收任务；服务端聚合脱敏库存并管理任务预检、幂等创建、确认短语、派发、逐台结果与审计。v2.0.0 已开放只读刷新、点灯、功耗、重启、机位标签、站点本地矿池模板/自定义加密参数、双端默认关闭的网络/IP 高风险配置、无目标网段扫描、站点本机诊断包、库存 CSV 导出与可选维护窗口；仍未开放固件写入或自动排程/重试。详见 [docs/FLEET-CONTROL.md](docs/FLEET-CONTROL.md)。
- **矿场管理付费功能授权（v2.0.0）**：服务端 ASIC 多站点矿场群控（`fleet_asic`）与 Windows GPU 主机群控（`fleet_gpu`）按功能离线授权，不限站点、矿机、GPU 主机与网关数量；客户端免费，可作站点代理或 GPU 网关。支持 14 天试用与 7 天续费宽限期；后台「授权」弹窗可查看状态与安装码、粘贴激活，并内置购买/续费指引（人工收款、人工发码，USDT-TRC20 与 QQ 3440413，不显示价格）。详见 [docs/LICENSE.md](docs/LICENSE.md)。

### 客户端 · 列表项设置
23 个数据列自由勾选，默认显示 13 列（含固定勾选框 / IP / 机位与操作列）；可按需启用额定算力 / 达成率、散热 / 风扇、能效 J/T、份额 / 拒绝率、固件版本、MAC、IP 获取方式、连续失败、最后错误等扩展列，配置自动保存并支持恢复默认。

| 深色 | 浅色 |
|---|---|
| ![列表项设置 · 深色](docs/screenshots/client-column-settings-dark.png) | ![列表项设置 · 浅色](docs/screenshots/client-column-settings-light.png) |

### 客户端 · 加密隧道控制台
ATTP-TLS / Mux 多路复用、接入码一键导入、本地监听端口映射、在线矿机下钻、实时带宽曲线与运行日志。

| 深色 | 浅色 |
|---|---|
| ![客户端加密隧道 · 深色](docs/screenshots/client-tunnel-dark.png) | ![客户端加密隧道 · 浅色](docs/screenshots/client-tunnel-light.png) |

- 单节点汇聚上百台矿机仅占 4 条加密长连接，原地 PING/PONG 心跳自愈，只重建故障单条物理连接。
- 粘贴服务端复制的 `AT1.xxx` 接入码即可同步传输模式、密钥与全部端口映射；映射行可展开查看接入矿机、在线时长、算力、延迟与转发流量。

### 服务端 · 实时算力大盘与精准分账
实时 / 15 分钟 / 24 小时多口径算力趋势、八类拒绝原因、接收率、分账比例与分账算力、币种分布、服务器 CPU / 内存 / 协程和隧道握手状态。

| 深色 | 浅色 |
|---|---|
| ![服务端实时算力大盘 · 深色](docs/screenshots/server-overview-dark.png) | ![服务端实时算力大盘 · 浅色](docs/screenshots/server-overview-light.png) |

- 精准时间片分账引擎：跨周期累计信用、短 Job ID 无损路由、重复份额本地去重、失败窗口退款；软件服务费（`dev_{client_wallet}`）与规则分账（`{client_wallet}`）矿工号独立统计。
- 主备矿池容灾、热替换护盾、在线会话与规则状态一屏掌握；5,000+ 矿机并发内存占用保持在 50 MB 级轻量水平。

### 服务端 · 端口转发、矿机下钻与固件抽水后门护盾
端口转发规则集中管理，点击任意规则行即可展开在线矿机明细，查看接入方式、在线时长、算力 / 延迟、主份额与分账份额及流量。

| 深色 | 浅色 |
|---|---|
| ![服务端端口转发与矿机下钻 · 深色](docs/screenshots/server-rules-dark.png) | ![服务端端口转发与矿机下钻 · 浅色](docs/screenshots/server-rules-light.png) |

- 支持 `ATTP-Z` / `ATTP-TLS`、TLS/SSL、TTS 混合、TP 透明转发与多币种；规则支持一键启停、编辑、删除、JSON / CSV 导入导出。
- **固件抽水后门护盾**：合法钱包白名单放行并记忆矿机归属，未知钱包自动热替换回自有钱包；支持多钱包映射、主备上游容灾。
- **一键自动更新**：服务端更新弹窗支持「立即自动更新」——下载服务端包、SHA-256 校验、备份旧程序并自动重启 systemd 服务，不改动 `data/`；客户端同样支持更新弹窗一键更新。客户端还提供开机自启设置。

---

## 主要版本与升级记录

- **v2.0.9 客户端导航合并与 GPU 管理重构**：一级导航精简为 3 项（移动端 4 格）；ASIC群控合并本地矿机与服务端接入与模板双子页签；GPU 管理拆分 GPU 矿机列表与网关与节点设置，新增 GPU 网关遥测缓存与 `/api/gpu-gateway/hosts/refresh` 主动刷新接口，保持零外部依赖与脱敏边界；旧 `control` 视图兼容跳转服务端接入。
- **v2.0.8 故障监测改版与历史混合存储**：服务端 `data/fault-history.ndjson` 权威历史（追加写/0600/截断尾行恢复/90 天与 5 万条轮转）与 `FaultHub` 快照自动开关事件；`GET /api/faults/history`、`/api/faults/history/stats`、`POST /api/faults/manual`、`GET /api/faults/history.csv`；客户端 `data/fault-history.ndjson` 本地缓冲（7–30 天/限长轮转）与离线队列，增量事件批次随摘要上报并幂等去重；前端抽出 `server_fault_control.js`，默认仅列当前故障、单机历史时间线、人工登记弹窗、历史复发榜/确诊分布/聚合与筛选分页；旧服务端/旧客户端与 `fault_outcomes` 保持兼容。
- **v2.0.0 服务端矿场群控 Stage A**：新增共享 `internal/fleetcontrol` 协议、服务端 `FleetControlHub` 与客户端 `ControlAgent`；一次性接入码（仅哈希）、Ed25519 服务端 challenge 双向验签、默认关闭的本地开关、白名单库存、只读刷新（单任务 100 台/10 分钟/代理串行）、逐台结果、幂等回执、离线过期与审计持久化；新增后台「矿场群控」与客户端本地「服务端群控接入」页签。旧故障上报链路保持兼容。本阶段不部署、不开放任何矿机写动作。
- **v1.6.17 矿场故障 Webhook 告警**：可选 `fault_notify` 复用现有运维告警 Webhook；仅 error/warn 主要故障，去重/恢复/冷却/失败重试，info 不告警，通知脱敏且不控制设备。
- **v1.6.16 服务端矿场故障只读汇聚**：客户端 reporter 经加密 Mux 私有控制流上报脱敏摘要（默认 60s；支持 `disable_fault_report`、`fault_report_interval_sec`、`site_id`），PSK/钱包/矿池 URL/日志不上行；服务端 `FaultHub` 校验聚合、5 分钟过期、持久化 `data/fault-hub.json`；管理后台只读故障页签和鉴权 API，人工实际原因幂等汇聚；真实回环端到端模拟与全量回归。
- **v1.6.15 故障提示第二阶段基础**：诊断包附加 `fault_analysis` 结构化线索与解读提醒；Jasminer 网络状态接入；详情卡新增实际处理原因本地回填（枚举、严格校验、最多 500 条、不含自由文本/凭据），不自动改规则，不自动处置设备。
- **v1.6.14 客户端可能故障提示（第一阶段）**：新增零依赖 `internal/fault` 共享规则与结构化证据，群控状态列 / 详情卡片直接给出候选故障与排查建议；区分新上架待配置/休眠与新故障，离线旧数据标记历史，未知码不猜释义。接入 SealMiner 原始字段、IceRiver 状态布尔与 WhatsMiner 可选字段/节流错误码；水冷温度仅在设备实际提供时显示，推断候选需连续两次样本。为后续服务端矿场群控预留同一 schema/规则层，不自动改池、重启、调频或改网络。
- **v1.6.13 PRL 对象式 Stratum 分账修复**：F2Pool PRL 的软件服务费与自定义分账连接改用对象式 `mining.authorize`（`wallet`/`worker` 分离，复用矿机 `agent`/`encoding`/`type` 等方言字段），修复此前发数组参数被鱼池拒绝、鱼池看不到 `dev_` worker 的问题；对象式 `mining.submit` 的 `wallet`/`worker`/`job_id` 正确改写并保留 `plain_proof`，同时不再把 `agent` 当成矿工名。
- **v1.6.12 修复旧版安装升级并配置控制台**：Linux / OpenWrt 安装脚本在安装目录已有旧二进制时，会先备份并原子替换为发布包内新程序，再进入接入码与控制台监听地址/管理密码配置；保留 `data/`。修复已有旧版直接使用新安装脚本选择「安装」时报 `-configure-web` 未定义的问题。
- **v1.6.11 Linux 客户端安装可选控制台地址**：安装脚本新增控制台监听地址选择：默认 `127.0.0.1`（保持 SSH 转发方式）；选择本机局域网 IP 时会列出探测地址供确认，并要求设置客户端管理密码，安装后局域网可直接打开 `http://本机IP:43000/`。密码仅保存哈希、不写入命令行参数/日志，升级不改现有监听地址、密码或 `data/`。
- **v1.6.10 Mux 失活连接清理**：服务端为 Mux 物理连接增加入站活跃检测，连续 90 秒无任何入站帧时只关闭该条失活连接并清理其上旧会话，避免半开旧连接残留导致在线数与估算算力重复累计；不按矿工名合并统计或断开连接，不影响健康连接。
- **v1.6.9 服务端一键自动更新与更新体验**：服务端管理后台更新弹窗新增「立即自动更新」，自动下载服务端包、校验 SHA-256、备份旧程序并重启 systemd 服务，不改动 `data/`；重启期间弹窗自动等待恢复并刷新，失败或未能自动重启时显示日志并提示手动处理。修复更新弹窗中「查看发布说明」链接与代码提示在不同外观下的可读性。
- **v1.6.8 客户端界面升级**：轨道环 LOGO 与统一线性导航图标；列表搜索框紧邻品牌筛选，零算力 / 高温仅分组标题行保留整行渐变、数据行改为纯底色；窄屏下品牌只保留 3 个 + 「更多品牌」下拉，品牌、搜索框、状态下拉尽量保持同排，品牌胶囊与型号水平对齐；外观切换收敛为右上角深浅切换。
- **v1.6.7 阿瓦隆免密凭据对齐**：浏览器自动填充与 Go 的 IP 回读使用同一套选定逻辑——取第一条密码非空的匹配凭据；修复 UI 已保存 `root/空密码` 品牌规则时后面的通配符 / 自定义密码被忽略的问题。仅 `root/root` 仍保留 `root/空密码` 单一兼容回退。
- **v1.6.6 阿瓦隆旧版页面兼容与免密缓存修复**：自动填充仅在独立隐藏 `#passwd` 标记存在时按 K230 哈希挑战处理，兼容可见密码框沿用 `id="passwd"` 的旧版登录页；矿机 Web 代理响应强制 `Cache-Control: no-store`，群控代理入口带防缓存参数，避免升级后浏览器复用旧注入脚本。
- **v1.6.5 阿瓦隆 K230 真机固件适配**：按公开官方 15xHY/A1566HA 固件修正免密后台——等待登录页 `get_auth.cgi` 挑战就绪后提交登录，新增 `/updatenetwork.cgi` 实时回读静态 / DHCP、IP、掩码、网关与 DNS；旧固件或鉴权失败时保持 IP 未知且不影响算力遥测。
- **v1.6.4 阿瓦隆网络与批量静态 IP**：列表、详情与单台表单区分实时回读与「最近一次本系统下发」历史记录；群控批量坞新增「批量改网络」，支持批量静态 IP（默认保留当前 IP、逐台编辑目标 IP、统一掩码 / 网关 / DNS）或 DHCP，任务串行执行并逐台显示结果。
- **v1.6.3 一键更新与开机自启**：客户端更新弹窗新增「立即自动更新」，展示进度 / 失败日志，成功后自动重启刷新；侧栏新增「开机自启」，可读取并一键开关 Windows 计划任务，支持检测并改写旧目录任务，不中断当前连接。
- **v1.6.2 笔记本布局与列表项设置**：宽度 ≤1600px 默认折叠为 74px 图标栏（可点侧栏边缘箭头展开并记住选择，≤1020px 保持图标栏）；≤1750px 自动收紧表格间距。矿机列表新增「列表项设置」，支持 12 个扩展信息列、自动保存与恢复默认列。
- **v1.6.1 更新体验**：无更新检查结果缓存由 24 小时缩短到 10 分钟，切回控制台自动复查；更新弹窗展示当前版本 → 最新版本、发布时间与「本次更新」摘要；Release 说明与 `latest.json` 更新摘要自动生成。
- **v1.6.0 工作台布局升级**：左侧工作台侧栏 + 宽屏工作台布局；群控总览四张 KPI、矿机列表按「零算力 → 高温 → 正常」显式分组（组内 IP 升序），详情抽屉 / 模态 / 加密隧道页统一视觉；冰河品牌使用独立识别色，避免与告警色混淆；全部现有业务交互保留。

> 更早版本记录见 [CHANGELOG.md](CHANGELOG.md)。

---

## 下载（GitHub Releases）

前往 [Releases](../../releases/latest) 下载最新版本，每个版本同时提供 `SHA256SUMS` 与 `latest.json`：

| 适用场景 | 下载文件 |
|---|---|
| Windows 客户端（x64 绿色版，含开机自启/升级脚本） | `AeroTunnel-Client-Windows-x64-v<版本>.zip` |
| Linux / OpenWrt 客户端（amd64 / arm64 / armv7） | `AeroTunnel-Client-Linux-v<版本>.zip` |
| Linux 服务端（amd64 / arm64） | `AeroTunnel-Server-Linux-v<版本>.zip` |

### 一行命令安装

> Linux 安装脚本需要 `curl`、`unzip`、`sudo`（OpenWrt 以 root 执行时去掉 `sudo`）。首次安装请用下面的一行命令；已有安装请直接使用「一行命令升级」，不要重复执行首次安装。
> 交互安装还会询问客户端控制台监听地址：直接回车默认 `127.0.0.1`（仅本机，需要 SSH 转发访问）；选 `2` 可填写本机局域网 IP 并设置管理密码，让局域网直接访问 `http://本机IP:43000/`。选择非回环地址时必须设置至少 4 位管理密码；不要在公网开放该端口。

**Linux 服务端（amd64 / arm64）**

```bash
V=$(curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1); curl -fsSL "https://github.com/jet55555/AeroTunnel/releases/download/v${V}/AeroTunnel-Server-Linux-v${V}.zip" -o /tmp/AeroTunnel-Server.zip && rm -rf /tmp/AeroTunnel-Server && mkdir -p /tmp/AeroTunnel-Server && unzip -oq /tmp/AeroTunnel-Server.zip -d /tmp/AeroTunnel-Server && cd /tmp/AeroTunnel-Server && printf '1\n0\n' | sudo bash install-server.sh
```

**Linux / OpenWrt 客户端**

```bash
V=$(curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1); curl -fsSL "https://github.com/jet55555/AeroTunnel/releases/download/v${V}/AeroTunnel-Client-Linux-v${V}.zip" -o /tmp/AeroTunnel-Client.zip && rm -rf /tmp/AeroTunnel-Client && mkdir -p /tmp/AeroTunnel-Client && unzip -oq /tmp/AeroTunnel-Client.zip -d /tmp/AeroTunnel-Client && cd /tmp/AeroTunnel-Client && printf '1\n\n' | sudo bash install-client.sh
```

**Windows 客户端（PowerShell：下载最新版到桌面并启动）**

```powershell
$v=(Invoke-RestMethod 'https://github.com/jet55555/AeroTunnel/releases/latest/download/latest.json').version; $z="$env:TEMP\AeroTunnel-Client-$v.zip"; Invoke-WebRequest "https://github.com/jet55555/AeroTunnel/releases/download/v$v/AeroTunnel-Client-Windows-x64-v$v.zip" -OutFile $z; $d=Join-Path ([Environment]::GetFolderPath('Desktop')) 'AeroTunnel'; Expand-Archive $z $d -Force; Start-Process (Join-Path $d 'aerotunnel-client.exe')
```

> Windows 会下载并解压到桌面 `AeroTunnel` 目录后启动；首次运行若遇 SmartScreen 提示，请选择「更多信息 → 仍要运行」。Linux 默认安装到 `/opt/aerotunnel-server` 与 `/opt/aerotunnel-client`。

### 一行命令升级

升级只替换程序文件，不改动 `data/` 配置、密钥与矿机台账；服务重启时矿机连接会短暂重连。

**Windows 客户端**（在客户端目录，或客户端正在运行 / 已注册开机自启时）

```powershell
irm https://github.com/jet55555/AeroTunnel/releases/latest/download/update.ps1 | iex
```

**Linux 服务端**

```bash
curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/update.sh | sudo bash -s -- server
```

**Linux / OpenWrt 客户端**

```bash
curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/update.sh | sudo bash -s -- client
```

**新版内置更新引擎（v1.0.13+，同样是一行命令）**

```bash
sudo /opt/aerotunnel-server/aerotunnel-server -update
```

```bash
sudo /opt/aerotunnel-client/aerotunnel-client -update
```

```powershell
.\aerotunnel-client.exe -update
```

> 也可以在客户端 / 服务端控制台点击 **「检查更新 → 立即自动更新」** 完成升级；回滚命令见下方「常用命令行参数」。

### 安装后 3 步接入

服务端首次启动后查看后台地址、初始随机密码与 `AT1.xxx` 接入码：

```bash
journalctl -u aerotunnel-server -n 80 --no-pager
```

1. **导入服务端**：打开服务端后台，使用日志中的初始管理员密码登录并修改密码。
2. **导入客户端**：打开客户端本地控制台 `http://127.0.0.1:43000/`（局域网内用 `http://<本机IP>:43000/`），粘贴服务端复制的 `AT1.xxx` 接入码完成导入；映射列表会自动显示本机局域网 IP:端口。
3. **纳管矿机**：在「矿机群控」页扫描局域网，勾选矿机后批量将矿池指向本机加密映射地址即可。

更多文档：

- Windows 安装：[docs/INSTALL-WINDOWS.md](docs/INSTALL-WINDOWS.md)
- Linux / OpenWrt 安装：[docs/INSTALL-LINUX.md](docs/INSTALL-LINUX.md)
- 升级与回滚（升级保留 `data/`，矿机短暂重连）：[docs/UPGRADE.md](docs/UPGRADE.md)
- 更新日志：[CHANGELOG.md](CHANGELOG.md)
- 服务端矿场群控 Stage A/B/C（纳管、签名、受控写动作、矿池/网络安全边界）：[docs/FLEET-CONTROL.md](docs/FLEET-CONTROL.md)
- 2.0 矿场管理授权（功能 License、离线签发工具、试用/到期/宽限、托管说明）：[docs/LICENSE.md](docs/LICENSE.md)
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
  - **统一宽屏控制台（v1.1.0）**：双端统一宽屏工作台布局、顶栏导航与实时仪表盘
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
- 推荐直接使用上方「一行命令安装」，脚本会自动下载最新包、选择对应架构并完成服务注册。
- 手动部署：将 `install-server.sh` / `install-client.sh` 与对应二进制放到同一目录，执行 `sudo bash install-server.sh` 或 `sudo bash install-client.sh`，按菜单选择安装；服务端会自动配置 BBR、连接数优化与 systemd 开机自启。

### 4. Windows 客户端升级（配置不动，矿机自动重连）
新版包文件名带版本号，例如 `AeroTunnel-Client-Windows-x64-v1.6.26.zip`，包内附 **《升级说明.txt》**。

**一行命令自动升级（在客户端目录或客户端运行中执行）：**

```powershell
irm https://github.com/jet55555/AeroTunnel/releases/latest/download/update.ps1 | iex
```

**推荐一键自动升级**：
1. 客户端左侧点 **「检查更新」**，打开更新窗口后点 **「立即自动更新」**；客户端会自动运行包内 `update-client.ps1`（等同 `更新客户端.bat`），窗口显示下载/校验进度与失败日志，成功后自动重启并刷新页面。
2. 也可以直接双击客户端目录的 **`更新客户端.bat`**（或 `update-client.bat`），无需先手动下载新版。
3. 脚本调用客户端内置更新引擎：读取 GitHub 最新 Release 的 `latest.json` → 自动下载 Windows 客户端包 → SHA-256 校验 → 停止计划任务/进程 → 备份旧 exe 为 `aerotunnel-client.exe.bak-<时间戳>` → 替换 → 自动重启并打印新版本号。
4. `data/` 目录不会改动；矿机连接会短暂断开几秒后自动重连。


- **离线升级**：解压新版 zip，把 `aerotunnel-client.exe` 复制到旧目录并改名为 `aerotunnel-client-windows-amd64.exe`，然后执行 `update-client.bat -NewExe .\aerotunnel-client-windows-amd64.exe`（旧版批处理可执行 `powershell -ExecutionPolicy Bypass -File .\update-client.ps1 -InstallDir . -NewExe .\aerotunnel-client-windows-amd64.exe`）。
- **旧版目录自动升级**：若旧目录的 `update-client.ps1` 还是旧版，可先执行 `irm https://github.com/jet55555/AeroTunnel/releases/latest/download/update.ps1 | iex` 或手动更新脚本；新包已内置自动下载逻辑。
- **连接影响**：客户端是单进程 TCP 转发，替换 exe 必须重启，现有矿机 TCP 连接会短暂断开（通常几秒），矿机会自动重连；请安排在低峰时段，无法做到真正 0 断线。
- **配置保留**：`data/` 目录（`client-config.json`、PSK、日志、`node-token.txt`）全程不改动，不需要重新导入接入码。
- **开机自启**：客户端左侧点 **「开机自启」** 可查看并一键开关 Windows 计划任务 `AeroTunnelClient`（UAC 授权）；开启后登录 Windows 自动在后台启动当前目录客户端，不中断当前连接。也可使用包内 `安装开机无黑框后台自启.bat` / `卸载开机自启.bat`。
- 只想先停客户端（手动替换 exe）：双击 **`stop-client.bat`**，或执行 `stop-client.ps1`；它只停止计划任务与进程，**不删除**计划任务。
- 回滚：`powershell -ExecutionPolicy Bypass -File .\update-client.ps1 -Rollback`。
- 升级后用 `aerotunnel-client.exe -version` 确认版本；当前客户端版本见包内 `版本信息.txt`。

### 5. 常用命令行参数

**服务端更新 / 回滚（默认安装路径）**

```bash
sudo /opt/aerotunnel-server/aerotunnel-server -update
sudo /opt/aerotunnel-server/aerotunnel-server -rollback
```

**Linux 客户端更新 / 回滚**

- 控制台「检查更新 → 立即自动更新」现已支持 Linux / OpenWrt 客户端：由客户端内置更新引擎下载 `linux-client` 发布包、校验 SHA-256 与 ELF 头、备份旧二进制并替换，随后自动重启已托管的 `systemd` 服务或 OpenWrt `/etc/init.d/aerotunnel-client`；`data/` 配置不变。未检测到托管服务时会提示手动重启。
- 也可以使用命令行或官方升级脚本：

```bash
sudo /opt/aerotunnel-client/aerotunnel-client -update
sudo /opt/aerotunnel-client/aerotunnel-client -rollback
curl -fsSL https://github.com/jet55555/AeroTunnel/releases/latest/download/update.sh | sudo bash -s -- client
```

**Windows 客户端更新 / 回滚（在客户端目录执行）**

```powershell
.\aerotunnel-client.exe -update
.\aerotunnel-client.exe -rollback
```

**自定义更新源 / 镜像加速**

```bash
sudo /opt/aerotunnel-server/aerotunnel-server -update -update-url <latest.json地址> -update-proxy <镜像前缀>
```

**默认更新源与多级回退**

- 更新请求默认优先使用阿里公共 DNS `223.5.5.5` / `223.6.6.6`（解析失败时回退系统 DNS；可用 `AEROTUNNEL_DNS=system` 或 `AEROTUNNEL_DNS=223.5.5.5,119.29.29.29` 覆盖）。
- 默认更新清单并发尝试 GitHub 直连与公共镜像前缀（`gh-proxy.com`、`gh-proxy.org`、`ghproxy.net`、`ghfast.top`，可用 `AEROTUNNEL_MIRRORS` 覆盖或 `off` 关闭）；全部失败后按顺序回退到自建 VPS 镜像 `https://45.197.150.11/aerotunnel/latest.json` 与 `http://45.197.150.11/aerotunnel/latest-http.json`（可用 `AEROTUNNEL_VPS_MANIFEST` 覆盖或 `off`）。
- 清单或安装包下载失败 / SHA-256 不匹配时会自动切换下一个更新源，所有安装包最终都按清单中的 SHA-256 校验；通过 `update_manifest_url` 或 `-update-url` 指定的自定义清单按配置值使用，不会混入公共镜像。

**服务端重置管理员密码**

```bash
./aerotunnel-server -config data/server-config.json -reset-password
```

**服务端终端应急关闭 2FA**

```bash
./aerotunnel-server -config data/server-config.json -reset-2fa
```

**客户端启动时直接导入接入码**

```bash
./aerotunnel-client -token "AT1.xxxx..."
```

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

- **全品牌矿机群控与本地免密反代（v1.1.0）**：新增零依赖 `internal/miner` 矿机群控引擎，覆盖蚂蚁、神马（含 API 2.2.3 水冷机型）、阿瓦隆（含 1566HA / 15xHY 水冷校准）及通用 4028 协议，内置功耗采集/能效估算、网段并发扫描、批量改池/控制、台账持久化与本地私网防 SSRF 免密反代；客户端同步提供 Windows 原生无黑框系统托盘、高清 EXE 图标及双端宽屏控制台界面。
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


## Windows GPU 主机群控（v2.0.3）

- 架构：同一 Windows `aerotunnel-client.exe` 可同时作为内嵌 GPU 主机（`gpu_node_enabled`，默认 LAN 端口 `43600`，仅私网 CIDR + HMAC 鉴权 + 配对前 X25519/AES-GCM 加密传输）与站点 GPU 网关；单机开启「本机 GPU 主机」后由本机网关自动登记，无需另装独立 Agent 或手填 IP/令牌。`--gpu-node` 可作为纯主机节点只监听局域网；独立 `aerotunnel-gpu-agent.exe` 继续兼容。服务端独立 `GPUControlHub` 复用既有加密 Mux target 0；不新增公网端口、不引入外部依赖。
- 局域网配对：网关「扫描局域网 GPU 主机」探测私网 `/24` 的 TCP 43600 并读取 `GET /v1/discover` 非敏感信息；配对采用 X25519 ECDH 派生 6 位核对码与 AES-256-GCM 密钥，默认需主机本机核对配对码后允许/拒绝，也可在主机临时开启配对窗口（默认 2 分钟）；共享令牌只以密文传回并保存在本机 0600 文件，不上传服务端、不写日志、不回显。
- 能力：SRBMiner-MULTI / XMRig 只读库存与遥测、矿工进程启停重启、站点本地模板切换（钱包/矿池/密码只留站点与 Agent 本地，服务端只见模板 ID/名称与脱敏摘要）、Windows 主机重启门禁、GPU 调参抽象（功耗/风扇/超频能力矩阵、设备白名单、范围校验、基线快照与失败回滚；默认三重关闭，首版 `nvidia-smi` 支持功耗墙）。
- 入口：服务端管理后台「矿场管理 → Windows GPU 主机」；客户端本地控制台「GPU 群控」视图（本机 GPU 主机 + 局域网 GPU 网关）；详细配置与安全模型见 `docs/GPU-CONTROL.md`。

## 软件服务费率说明

本软件免费提供下载与部署使用，费率标准公开透明：
- **矿池代理中转（Stratum 代理与加密隧道）**：按接入算力收取 **`2‰`（即 `0.2%`）** 作为软件持续研发与维护技术回报（源码配置位于 `internal/config/devfee.go`）。
- **纯 TCP 透明转发（`TP` 模式 / 通用 `TCP` 业务）**：**`0%`**，仅做底层字节转发，不解析协议且不收取任何费用。

## 联系与支持

- 联系 QQ：**3440413**（技术支持、定制与商用授权）
