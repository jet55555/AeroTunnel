# Changelog

All notable changes to AeroTunnel are documented here.
The project uses a unified product version for server and client releases.

## v2.0.7
- **服务端 GPU 主机列表优化（纯前端，不改 API/协议/门禁）**：紧凑表格升级为 9 列——主机/IP 去重并显示运行时间，站点/网关隐藏内部 `agent_id`（移入悬停提示与展开区），状态列附带异常提示，GPU 列按型号聚合计数并展示最高温/总功耗/平均风扇，新增主机总算力/矿工运行数/A-R 份额/算法与当前模板/脱敏矿池列，最近上报改用相对时间；默认异常置顶（离线/过期/报错/停挖或 0 算力 → 高温 ≥80°C → 正常在线），并支持点击表头按主机、状态、最高温、总功耗、算力、最近上报升降序排序。
- **展开行逐卡遥测微表**：主机展开区改为逐卡微表（GPU、型号/显存、温度、风扇、功耗/上限进度、利用率、核心/显存频率、驱动/状态）并附矿工明细（状态/运行时长/算法、算力/份额、模板/矿池、PID/API/错误码）。
- **卡片视图同步增强并修复桌面样式 Bug**：将 `.gpu-card-metrics` 网格样式提取到基础 CSS，修复桌面切换卡片视图时指标区塌陷；卡片同步补充型号汇总、总算力、最高温/总功耗/风扇、模板/矿池与异常提示，保留全部快捷操作按钮。
- **回归**：更新 UI 静态契约测试，并通过无头 Chrome 桌面/移动回归（异常置顶、表头排序、逐卡微表、桌面卡片样式、390×844 无横向溢出）与完整 `node scripts/verify.js`。

## v2.0.6
- **GPU 一行参数调参（`tune_profile`）**：新增组合调参动作与前后端同构解析器，支持 `--coff/--cclk/--mclk/--moff/--pl/--fan`、Rigel 的 `--lock-cclock/--lock-mclock/--cclock/--mclock` 以及 `pl=150 cclk=1470 mclk=5001 fan=auto` 等 key=value 写法（兼容空格/换行/引号、SRBMiner `--gpu-*` 前缀）；前端实时预览并把当前驱动不支持的项标红，支持「仅提取当前驱动支持项」一键过滤；后端严格白名单解析、范围校验并继续走服务端预检、维护窗口、风险确认与失败回滚。单卡与批量调参均可用。
- **nvidia-smi 原生锁频**：新增 `core_clock_lock_mhz` / `mem_clock_lock_mhz` 字段与能力范围，`NVIDIASMIBackend` 通过 `-lgc <MHz>,<MHz>` / `-lmc <MHz>,<MHz>` 锁核心/显存频率，基线记录锁频重置标记并在恢复基线或回滚时执行 `-rgc` / `-rmc`；探测不到可读频率的显卡不会虚报锁频能力；保留白名单、范围预检、回读校验与失败回滚。
- **hashrate.no 内置离线预设库**：新增 `internal/web/server_gpu_presets.js`（嵌入服务端资源，不访问外网），内置 13 款 NVIDIA 显卡（RTX 3060~5090）× 7 个热门币种（CFX/RVN/ERG/XEL/ETC/NEXA/ALPH）共 84 条公开超频参数并标注来源链接；工作台按当前 GPU 型号默认推荐，支持型号/币种筛选，选择预设一键填入一行参数框，单卡/批量均可使用。
- **服务端 GPU 快捷操作**：紧凑表格行内新增「启动矿工 / 重启矿工 / 重启主机」（保留刷新、管理/调参），卡片视图同步；批量栏新增三项快捷按钮并补齐批量下拉 `host_reboot`；全部仍走服务端预检与确认框（主机重启/高风险调参需勾选风险确认）。
- **回归**：新增 Go 单测/端到端覆盖一行参数解析与拒绝非法项、`tune_profile` 预检/锁频字段网关转发/Agent 锁频与失败回滚/恢复基线、预设库静态校验；更新内嵌 HTML 资产路由与 UI 契约测试，并通过无头 Chrome 桌面/移动回归（预设筛选填入、实时支持预览、一键提取、单卡/批量提交、快捷按钮确认、移动端无溢出）与完整 `node scripts/verify.js`。

## v2.0.5
- **GPU 本机矿工实例支持编辑**：矿工实例列表操作列新增「编辑」，回填 `miner_id`/类型/名称/软件路径/工作目录/配置文件/API/启动参数；支持原地「更新矿工实例」与「取消编辑」，修改 `miner_id` 校验重名并保持行顺序；编辑期间暂停 3 秒自动轮询，切换角色页签保留未保存草稿，保存失败回滚草稿并保留输入。
- **GPU 本地模板支持编辑**：模板列表新增「编辑」，回填名称/软件类型/币种/算法/GPU 后端；矿池地址、钱包、密码保持只写不回显，留空保持原值、填写则覆盖。后端 `SaveTemplate` 在 `KeepIfEmpty=true` 时于校验前继承原 URL/钱包/密码，并保留未编辑的备用矿池槽位与原线程数；新建模板校验规则不变。
- **矿工工作目录改为可选**：`work_dir` 留空时后端自动取 `exe_path` 所在目录作为进程工作目录和 `config_path` 默认/安全边界；显式填写仍支持同 exe 多实例、独立数据目录等场景。

## v2.0.4
- **客户端菜单文案统一**：侧栏「服务端群控」改为「ASIC群控」，矿机群控页快捷入口显示「ASIC群控 · 状态」（窄屏为「ASIC群控」），移动端底部导航「服务端」改为「ASIC」，与「GPU」并列更直观。
- **矿工启动参数输入修正**：启动参数支持空格、Tab、换行分隔及单/双引号包裹含空格路径，引号未闭合会明确提示；占位示例移除钱包/矿池/密码等内容，改为普通命令行示例 `--disable-cpu --api-enable --api-port 21550`，旧版逐行写法仍兼容。

## v2.0.3
- **GPU 群控简化（单机免独立 Agent）**：`aerotunnel-client.exe` 内嵌 Windows GPU Agent 运行时（`internal/client/gpu_node*.go`），同一客户端支持「本机 GPU 主机」开关与 `--gpu-node` 纯主机节点模式。首次启用自动生成 ≥32 位随机令牌并保存到 `data/gpu-agent.json`（0600），令牌不回显、不写日志、不上传服务端；内嵌主机沿用既有 HMAC-SHA256 局域网协议、模板加密与调参/重启门禁，支持配置保存后热重启并保持 `host_id`。
- **单机自动登记**：同一客户端启用「本机 GPU 主机」后，GPU 网关自动经回环 `/v1/hello` 登记本机主机（主机列表标注「本机」，地址/令牌/名称随配置自动同步，关闭后自动移除），无需再安装 `aerotunnel-gpu-agent.exe` 或手动填写 IP/令牌；网关仍需显式纳管并启用后才同步服务端。
- **局域网 GPU 主机自动发现与安全配对**：网关新增「扫描局域网 GPU 主机」，扫描本机私网 `/24` 的 TCP 43600 并调用节点 `GET /v1/discover`（仅返回主机 ID、显示名、版本与配对窗口状态，不含令牌）；点击「配对」后通过 X25519 ECDH 派生共享密钥、6 位核对配对码与 AES-256-GCM 密钥，默认需主机本机核对配对码并点击允许/拒绝；也可由主机临时开启 2 分钟配对窗口免确认（接口上限 10 分钟），配对完成后令牌密文传回网关并落盘 0600。
- **兼容性与配置**：新增 `client-config.json` 字段 `gpu_node_enabled`（`omitempty`）与网关主机记录 `local` 标记（`omitempty`），旧配置/旧主机/模板自动兼容；独立 `aerotunnel-gpu-agent.exe`、手动添加主机、既有已配对主机与模板全部继续可用。本地控制台新增 `/api/gpu-node/*`、`/api/gpu-gateway/discover|pair|pair/status` 与「本机 GPU 主机」配置/矿工实例/待确认配对/扫描配对 UI，模板密码与令牌只写不回显，不使用 `localStorage`。
- **客户端 GPU 角色区分更清晰**：GPU 群控页改为「站点网关（管理端）」/「GPU 主机（本机显卡）」两个角色页签，页签直接显示启用状态与主机/矿工数量；每个角色页附职责与配置说明，并明确实际启停矿工、切换模板、调参和重启主机在服务端后台「矿场管理 → Windows GPU 主机」操作，避免把仅作网关的电脑误配为 GPU 主机。
- **GPU 群控面板轮询防闪烁**：3 秒轮询改为按内容差异更新，角色页签与未变化的主机/矿工列表不再整块重建；输入框/下拉框聚焦或存在未保存草稿时暂停自动刷新，配对窗口倒计时原位更新，修复编辑中的矿工/模板/手动主机表单被轮询清空以及页面频繁刷新跳动的问题。
- **Windows 内嵌 GPU Agent 隐藏子进程窗口**：修复显卡机客户端嵌入 GPU Agent 后调用 `nvidia-smi` / `amd-smi` / `tasklist` / `taskkill` / `shutdown.exe` 及受管矿工时反复闪现控制台窗口的问题；所有子进程统一使用 `HideWindow + CREATE_NO_WINDOW`，独立 `aerotunnel-gpu-agent.exe` 同样生效。
- **服务端故障监控过滤测试夹具**：FaultHub 汇聚时忽略回环地址（`127.0.0.0/8`、`::1`）或模型含 `Synthetic Mock` 的合成测试矿机，避免开发/演示 mock 混入生产矿场故障视图，真实内网矿机不受影响。
- **自有 VPS 独立测试更新源**：更新引擎支持构建期注入独立测试清单（`DefaultManifestURL` + `DefaultFallbackManifestURL` + `DefaultPublicMirrors=off`），测试通道严格锁定 VPS HTTPS 测试清单 → HTTP 测试兜底，不混入 GitHub 公共镜像或正式版 `latest.json`；构建/打包脚本支持自定义下载基址、输出目录与 HTTP 兜底清单，更新脚本在非 GitHub 默认通道下显式传递 `-update-url`，确保旧测试客户端也能切入测试源。
- **文档与测试**：更新 `docs/GPU-CONTROL.md` 单机/多机部署、配对安全模型、API 与验收命令；新增内嵌主机生命周期、自动登记、热重载、令牌不泄露、远程配对确认/窗口/拒绝测试及 UI 契约测试。

## v2.0.2
- **群控界面统一改版（客户端 + 服务端）**：LOGO / favicon 统一为「三层堆叠」图形，服务端蓝色渐变 `#4aa8ff → #1f6cf0`、客户端琥珀橙渐变 `#fbbf24 → #ea580c`；两端顶部概览在桌面与移动端均严格压缩为 2 行（第 1 行标题 + 操作、第 2 行 4 组紧凑指标条）；PC 页面全宽展示、不再限制固定最大宽度。
- **矿机列表统一列与操作**：两端统一为 IP/机位、品牌/型号、状态、实时算力、平均算力、算力板、均温/峰值、功耗/模式、主矿工名、矿池地址、运行时间、快捷操作（含勾选列共 13 列）；服务端将矿场/站点代理信息作为 IP/机位单元格前缀。快捷操作统一为纯文字按钮「重启 / 定位 / 矿池 / IP / ⋯」（重启淡红底、定位淡琥珀底，其余无背景；⋯ 的 title/aria-label 为「更多信息」）；保留 0 算力 / 异常分组置顶高亮与一键全选。
- **客户端矿机群控布局**：移除「矿机列表 / 排序说明」标题块，型号筛选、搜索（约 270px 固定短宽度）、状态筛选与右侧刷新/扫描/默认密码/网段设置/列表项设置/刷新所选/CSV/紧凑按钮合并到列表顶部区域，窄屏保持 3 个主要型号 + 更多型号下拉，移动端列表卡片化且无横向溢出。
- **服务端矿场管理布局**：工具栏加入 `矿场：全部矿场 N ▾` 下拉选择、品牌型号筛选、搜索、状态选择与刷新数据 / 扫描网段 / 默认密码 / 网段设置 / 列表项设置 / 刷新所选 / CSV / 紧凑按钮；移动端保留底部导航栏，矿场选择与状态选择同一行，其后依次为搜索框、型号筛选与操作按钮；新增列表项设置弹窗与行高密度切换（均本地持久化）。
- **客户端「服务端群控」独立入口**：桌面侧栏与移动端顶部页签独立展示；已保存模板各项默认横向排列、窄屏自动换行；保留模板字段说明、编辑模板及矿池密码留空保持旧密码逻辑。刷新页面保持当前主视图/页签（客户端含 `control` 视图，服务端含主页面签与矿场管理子页签）；「站点接入」统一改称「矿场接入」。
- **库存遥测补充**：服务端库存模型新增平均算力、算力板总数/在线数、芯片均温与板温字段（均 `omitempty`，兼容旧客户端），由客户端 ControlAgent 从既有矿机快照白名单上报，用于统一列展示。
- **服务端 GPU 群控页面重构（Windows GPU 主机）**：对齐矿场管理视觉体系，改为「紧凑顶部概览（5 项 KPI + 安全门禁条）+ 4 子页签（主机与显卡 / 任务中心 / 网关与模板 / 操作审计）」；主机列表提供表头与批量栏双「全选当前列表」选择框、紧凑表格/卡片视图切换、主机多条件筛选与一键展开显卡遥测；新增原生 `<dialog>` 主机工作台（矿工实例启停/重启/切换模板 + 每卡遥测与功耗墙滑块/风扇/核心与显存偏移/恢复基线 + 同主机多卡全选批量调参 + 延迟主机重启）；所有非只读操作先走 `POST /api/gpu-control/operations/preflight`，确认框展示风险/维护窗口/阻止原因并支持勾选风险确认，提交后底部状态条 2 秒轮询追踪成功自动收起/失败可查看详情；补齐任务中心筛选分页与详情、网关在线/总主机顺序修正与撤销、脱敏模板列表、审计列表接入、接入码与安全设置弹窗；修复 `--panel-2` 未定义、硬编码错误色、多主机选择器冲突、轮询清空表单输入等缺陷；全流程无 `localStorage` 持久化，移动端 390×844 卡片化无横向溢出。
- **手机端 390px 重排（四页）**：服务端矿场管理 / GPU 群控与客户端矿机群控 / 服务端群控接入统一 390px 手机端顶栏（品牌 + 版本胶囊 + 主题/刷新/更多方形图标按钮）；KPI 统一为 2×2 高可读卡片（正文字号更大、辅助说明不截断；GPU 原 5 项合并为 4 格，在线 GPU 主机含在线网关、GPU 显卡含最高温/功耗；矿场管理第 4 格突出异常台数）。客户端移除顶部 5 格横排导航，改为底部固定 5 格等宽导航（隧道 / 群控 / 服务端 / GPU / 设置，设置复用既有移动功能面板），保留视图切换与群控数量徽标。服务端与客户端矿机卡片统一为 3 列指标条 + 5 个等宽操作（重启 / 定位 / 矿池 / IP / 详情；桌面表格仍显示 ⋯ + 更多信息）；GPU 主机卡片改为 3 列指标 + 4 个等宽操作（切换模板 / 启动或重启矿工 / 调参 / 详情）；工具栏瘦身为全宽搜索 + 双下拉筛选 + 刷新 / 扫描 / 更多，桌面专用按钮收进移动端「更多」菜单，客户端新增移动端品牌下拉并保留筛选；客户端服务端群控接入页去掉重复标题/说明，信息条改为逐行键值表（长 ID 独占一行），开关卡片改为单行标题 + 外置标签胶囊 + 右上开关，模板卡片按名称+槽位胶囊 / 矿池地址独立框 / 矿工模板 / 密码状态 / 双列操作重排；修复开关切换请求完成后复选框未重新启用的问题。
- **矿场管理列表排序与异常置顶修复**：异常/0 算力行改为整行统一渐变背景（不再逐列重复渐变），客户端矿机列表同步修复；服务端矿场管理表头支持点击/键盘列排序（IP / 机位、品牌 / 型号、状态、实时算力、平均算力、算力板、均温 / 峰值、功耗 / 模式、主矿工名、矿池地址、运行时间），带升降序箭头与服务端跨全部页排序，切换排序自动回到第 1 页并清空勾选；默认及任意排序均先按 0 算力 → 异常 / 告警 → 运行正常全局置顶后再分页，确保所有矿场的异常矿机集中在首页顶部，不再出现在第二页头部。
- **修复登录 2FA 输入框几秒内消失**：GPU 页签后台 10 秒刷新、任务状态轮询及矿场初始加载均仅在主界面可见时运行；`showLogin()` 在已处于登录页时不再重置或隐藏正在填写的二次验证输入框与验证码，避免从 GPU 页退出或会话过期后重新登录时后台 401 清空动态码输入框。
- **节点名称展示缩短（方案 A）**：服务端矿场管理矿机列表的 IP / 机位列、移动卡片以及 GPU 群控的站点 / 网关展示中，默认节点名「AeroTunnel 加密隧道节点」（兼容大小写与多余空格）折叠显示为「隧道节点」，例如 `ZR · 隧道节点 · 192.168.8.90`；自定义节点名保持原样，过长时 CSS 省略，悬停仍显示完整 `站点 · 完整节点名`。矿场接入管理表继续显示完整节点名，不修改后端保存名称与纳管数据。
- **回归**：更新静态契约测试并补充 `internal/fleetcontrol` / `internal/client` 覆盖；无头 Chrome 覆盖 1920×1080 与 390×844 的客户端/服务端群控列表、服务端群控接入面板、模板横向排列、页签持久化、GPU 群控主机/工作台/预检确认/任务状态条/子页签与无横向溢出；新增 390×844 手机端四页回归（顶栏、2×2 KPI、底部 5 格导航、移动端更多菜单与品牌筛选、卡片 3 列指标与等宽操作、GPU 卡片快捷启停/调参、控制面板信息条/开关卡/模板卡与编辑保留密码逻辑、无重叠与无横向溢出）；新增服务端矿场列表排序/跨页异常置顶/整行渐变背景回归（含后端多站点分页排序单测与桌面无头交互回归）；`node scripts/verify.js` 全绿。

## v2.0.1
- **客户端「服务端群控接入」版本显示修正**：标题改为读取客户端实际版本号（显示为「服务端群控接入 · v2.0.1」），不再写死为 v1.7；同步更新 `client_control.js` 资源版本避免旧缓存。
- **站点本地矿池模板表单逐项说明**：模板表单改为两列（移动端单列）带标签布局，逐项说明模板名称（同步给管理员选择、最多 64 字）、矿池地址（完整协议/主机/端口示例）、矿工名/钱包模板（可选，支持 `{ip4}`、`{ip3}`、`{tag}`、`{mac4}` 等占位符及示例）、矿池密码（可选，只存本机、不回显；新建留空表示无密码，编辑留空保持原密码）；增加字段级中文错误提示与取消编辑。
- **已保存模板详情卡片与编辑**：已保存模板改为信息卡片，显示模板名称、模板 ID、矿池地址、矿工名模板、矿池密码状态（已设置/未设置，绝不回显密码）与矿池槽位数量；新增「编辑模板」（复用既有本机接口，`id` 不变、密码留空保持原密码，多槽位模板保留其余槽位）与「删除模板」；空状态与移动端适配优化。不涉及 API/协议/存储格式变化；`node scripts/verify.js` 全绿并补充客户端面板无头浏览器回归。

## v2.0.0
- **2.0 矿场管理功能授权（离线 License）**：新增纯标准库 `internal/license`（安装码、`AT2.` Ed25519 签名授权码、功能开关、试用/到期/7 天宽限期、状态评估、`data/license.json` 0600 持久化）；新增厂商离线工具 `cmd/aerotunnel-license-tool`。服务端「矿场管理」按 `fleet_asic` / `fleet_gpu` 功能授权，不限制站点/矿机/GPU 主机数量；未授权/过期时保留只读查看但拒绝纳管、任务创建/确认、设置修改与 Mux 控制流同步，管理员后台新增「授权」入口/横幅/激活弹窗及 `/api/license/status`、`/api/license/activate`，授权弹窗内置购买/续费/升级指引、USDT-TRC20 收款码与地址复制、QQ 联系入口（不显示价格、不提供在线支付或自动发码，具体套餐与价格由 QQ 人工确认）；客户端免费（可作为 GPU 网关），不校验客户端 License。详见 `docs/LICENSE.md`。
- **矿场群控强制绑定 Mux 加密隧道（安全加固）**：客户端配置加载与保存时，只要 `mux_enabled=false` 就自动清除并落盘 `remote_control_enabled`、`allow_remote_network`、`gpu_gateway_enabled`、`gpu_allow_tuning`、`gpu_allow_host_reboot`，同时唤醒群控代理与 GPU 网关停止轮询；本地开启远程网络、GPU 调参或 GPU 主机重启前也会强制校验 Mux 已启用。`ControlAgent` / `GPUGateway` 每次打开控制流仍强制 `route=mux`，非 Mux 直接拒绝且不回落；服务端仅 Mux 会话的 `targetPort=0` 进入群控/GPU 控制路由，非 Mux 的 `targetPort=0` 仅作加密探针并关闭，新增回归测试确认其无法向控制 Hub 投递信封。同步更新 `docs/FLEET-CONTROL.md`、`docs/GPU-CONTROL.md`。
- **免密后台强制中文 + 阿瓦隆免密登录修复**：反代上游统一请求 `Accept-Language: zh-CN,zh;q=0.9`，并在所有矿机 HTML 页面注入中文翻译层（覆盖阿瓦隆 K230 全站静态/JS 文案以及蚂蚁/神马等常见英文界面词，MutationObserver 继续翻译动态 DOM 文本、placeholder、title 与按钮值）。阿瓦隆 K230 哈希登录页改为自包含免密流程：不再依赖原页 `globalAuth` 变量或 `sha256.min.js`，由注入脚本自行请求 `get_auth.cgi` 获取挑战、内嵌 SHA-256 计算 token、写入命名空间 `auth` Cookie 并直接提交登录表单；旧版可见 `#passwd` 页面仍走通用自动填充。HTML 响应 Content-Type 缺失/异常时按内容嗅探仍注入脚本与翻译。客户端矿机列表「品牌 / 型号」单元格改为直连 `http://矿机IP/`（新窗口，不触发打开详情；IP 与其它免密/操作入口保持不变）。同步提升 `client_fleet.js?v=1.6.11`。
- **矿机列表故障描述改为悬停查看**：列表「状态 / 故障描述」列更名为「状态」，只保留状态胶囊，移除行内故障描述文本以释放列宽；存在故障分析时，悬停状态胶囊（如「零算力」/「高温」/告警）或零算力行的实时算力数值会弹出悬浮分析卡片，展示标题、置信度/分类、摘要、可能原因（最多 4 项）、建议排查（最多 4 项）、其他线索数量与历史状态提示，按需请求 `/api/fleet/faults?ip=` 并做 15 秒内存缓存；弹层位于表格外固定定位、不随轮询重绘消失，离开/滚动/按 Esc/打开详情时隐藏，点击行仍打开完整详情抽屉。同步提升 `client_fleet.js?v=1.6.10` 并新增预览渲染转义与契约测试。
- **Windows GPU 主机群控（独立 GPU Agent + 站点网关 + 服务端 GPUControlHub）**：新增零依赖共享协议包 `internal/gpucontrol`、独立 Agent `cmd/tunnel-gpu-agent` + `internal/gpuagent`、站点网关 `internal/client/gpu_gateway*.go`、服务端 `internal/server/gpu_control*.go` 与 `data/gpu-control/` 持久化；复用既有加密 Mux target 0（新协议 `aerotunnel-gpu-control-v1`，与 ASIC fleet 路由/状态/前端资产隔离，`FleetControlHub` 仅新增只读维护窗口判断复用）。
- **首批支持 SRBMiner-MULTI / XMRig**：只读库存/遥测（主机、GPU 型号/温度/功耗/风扇、矿工算力/份额/脱敏矿池摘要）、矿工进程启动/停止/重启、站点本地模板切换（钱包/矿池/密码只存站点与 Agent 本地，服务端只见模板 ID/名称/软件/币种/池数摘要，任务仅携带 `template_id`）、Windows 主机重启与 GPU 调参（能力矩阵 + 白名单/范围校验 + 基线快照 + 失败回滚；NVIDIA 先支持 `nvidia-smi` 功耗墙，AMD/风扇/超频暂报告不支持）。
- **安全门禁与脱敏**：服务端总开关/调参/主机重启、站点网关开关/调参/重启、Agent 本地开关全部默认关闭；高风险动作需 `acknowledge_risk` 与维护窗口；LAN 使用 HMAC-SHA256 请求/响应签名（时间戳 + nonce 防重放，令牌不上线）与模板 AES-256-GCM 封装；Agent 默认仅私网 CIDR；诊断/审计/接口/日志不含钱包、矿池密码或令牌。新增服务端「矿场管理 → Windows GPU 主机」页签（概览、网关接入码/撤销、主机遥测与操作、任务中心详情弹窗、GPU 安全设置，移动端适配）与客户端本地「局域网 GPU 网关」面板（纳管、开关、主机配对、本地模板 CRUD，密码/令牌只写不回显）。
- **门禁/存储/回环测试与回归**：新增协议签名/LAN 鉴权/封装、Agent Mock XMRig/SRB API 与 fake GPU 工具/进程/重启、模板写入与回滚、调参越界/回读失败/回滚、网关模板脱敏/配对/回执中断恢复、服务端挑战/重放/撤销/幂等/租约/过期/维护窗口/门禁/存储恢复/路由隔离/HTTP API、`GPUControlHub ↔ GPUGateway ↔ 真实 gpuagent 回环` 端到端与 UI 契约测试；ASIC 群控与旧故障路由回归保持通过，完整 `node scripts/verify.js` 全绿。构建/打包新增 `aerotunnel-gpu-agent.exe` 与 `install-gpu-agent-windows.ps1` 脚本。详见 `docs/GPU-CONTROL.md`。
- **任务执行反馈简化**：创建矿池/网络/通用群控任务后不再自动弹出完整任务详情，改为底部简版状态条（排队中 / 执行中 / 成功 / 失败），成功后自动关闭；失败或部分成功时保留状态条并提供「查看详情」。矿机列表同时显示管理 IP 与最近上报的网络 IP，便于核对网络修改后的当前地址。
- **群控任务进度与结果弹窗（客户端 + 服务端）**：批量重启、修改矿池、修改网络/IP、点灯、功耗、只读刷新等任务创建后弹出居中进度弹窗，显示动作/目标、实时进度条、成功/失败计数与逐台状态（IP/型号/结果/说明/时间）；任务结束后自动切换为结果摘要（全部成功 / 部分成功 / 执行失败 / 已取消）并保留逐台明细与错误信息；执行中可点「后台运行」收起，完成时仍会再次弹窗返回结果，也可从页面状态条重新打开；支持弹窗内取消待派发任务、遮罩/关闭按钮/Esc 关闭；底部简版状态条保留为最小化入口。同步提升 `client_fleet.js` 与 `server_fleet_control.js` 资产查询版本以避免旧缓存。
- **确认交互简化与移动端适配**：所有群控动作（功耗、重启、修改矿池、修改网络/IP）不再要求输入确认短语，改为按钮/提交确认；网络/IP 仍强制 `acknowledge_risk=true`、双端高风险开关与维护窗口约束。服务端「矿场管理」原生对话框补充移动端响应式样式（全宽、内容可滚动、底部按钮不被遮挡），并增加「一键沿用当前 DHCP 并设为固定 IP」（来自站点最近上报的网络摘要，非实时回读；固件不支持读回时需手动填写）。回归测试同步更新，完整 `node scripts/verify.js` 全绿。
- **矿场管理统一重构 + 矿池/固定 IP 对话框**：服务端后台将「矿场故障（只读）」与「矿场群控」合并为一级「矿场管理」页签（矿机总览 / 任务中心 / 故障监测（只读）/ 站点接入 / 审计）；矿场管理页横向铺满、矿机表紧凑单行（实测行高约 31–34px）。`set_pools`/`set_network` 不再使用 `window.prompt`，改用原生 `<dialog>`：支持常用矿池目录（F2Pool 现行活跃币种，剔除已下线 FB/QUAI）、同币种矿场默认值（脱敏主矿池 URL + 派生矿工名模板，绝不含矿池密码）、站点本地模板、自定义参数、能力过滤、当前网络摘要预填（站点最近上报，非实时回读）、IP 冲突校验、确认短语与风险勾选。库存新增 `coin`/`pool`/`network` 摘要（仅管理员会话接口可见、随 `inventory.json` 0600 持久化，不写入审计/CSV；旧客户端字段为空兼容）；新增 `GET /api/fleet-control/pool-presets` 只读接口。
- **修复（自有环境 mock 回归发现）**：`ControlAgent.localBlockReason` 误将矿机管理器保留的“上一批已结束 `ActiveJob` 指针”当作运行中任务，导致首个批量写动作成功后，后续点灯/功耗/重启任务被客户端以 `local_job_active` 跳过。现已改为仅在 `ActiveJob.Running=true` 时阻塞，并新增 `TestControlLocalBlockAllowsFinishedActiveJobPointer` 回归。
- **群控页布局与说明优化**：把“网络/IP 服务端高风险开关”和“维护窗口”从标题行移到独立的“群控安全设置”卡片；复选框改为紧凑开关样式，时间输入限制为固定宽度；清楚标出它们只是安全门禁、不会自动执行任务、维护窗口约束哪些动作/按服务器本地时间/可跨午夜，以及网络修改需服务端开关 + 站点本地开关 + 确认短语 + 风险勾选同时满足。
- **群控页交互整理**：安全设置与维护窗口收入顶部“安全设置”按钮打开的居中弹窗，不再占用第一屏；矿机总览新增独立“批量动作”工具栏，动作下拉框加宽、主执行按钮放大为高对比主按钮；任务中心“详情”改为居中弹窗，支持关闭按钮、遮罩点击和 Esc 关闭；通知/统计等第一屏仅保留主要操作按钮与页签。
- **修复同名 IP 跨代理串选**：矿机选择键从仅 IP 改为 `agent_id|ip`，同一 IP 出现在多个代理库存时只勾选被点击的那一行；已撤销、离线或不可刷新记录不可选。另修正矿机能力徽标：可写矿机不再错误显示“仅刷新”，按实际能力显示点灯/功耗/重启/矿池/网络/标签；无任务提示移除过时的“仅开放只读刷新”。
- **Stage B 安全写群控**：新增点灯、功耗模式与重启；共享协议加入风险等级、确认短语、`waiting_confirmation` 与目标能力。服务端预检/创建/确认 API、待确认取消/过期、能力门禁与逐台部分成功；客户端复用既有 `miner.Manager.StartBatchAction`，等待本地批次汇总结果，沿用手动回执先落盘、中断不重跑、重启不自动重试。后台页新增动作下拉、确认短语与待确认任务确认。
- **Stage C 矿池、网络与低频运维**：支持站点本地矿池模板（服务端只同步 ID/名称，密码/矿工名模板留本机）和自定义矿池参数（AES-256-GCM 密封后仅随任务持久化与加密 Mux 下发，终态清除，视图/审计不含明文）；新增机位标签、无目标网段扫描、站点本机诊断包、服务端只读库存 CSV 导出。网络/IP 配置必须双端独立开关都启用，并需确认短语与风险勾选，支持静态/DHCP/逐台目标 IP 冲突预检，最终仍由站点能力矩阵裁决。新增服务器本地时间维护窗口约束需确认的写动作；不自动排程/确认/重试。

- **Stage A 服务端矿场群控地基**：新增零依赖共享 `internal/fleetcontrol`（版本化信封、任务/库存模型、规范化签名输入、状态与结果汇总）；新增服务端 `FleetControlHub` 与 `targetPort=0` 兼容分发器，旧 `aerotunnel-agent-fault-v1` 故障快照仍原样进入 `FaultHub`，新控制信封仅由签名校验后处理。无新监听端口、无新依赖、不改分账与 Mux 自愈。
- **身份与本地开关**：管理端生成 32 字节一次性接入码（默认 10 分钟、只存 SHA-256）；站点客户端生成 Ed25519 密钥对，经加密 Mux 提交持有证明完成纳管；服务端只存代理公钥并返回签名的纳管/控制回复，客户端固定服务端公钥并逐次验签。每次交换用 30 秒一次性 challenge，不依赖客户端时钟或持久 sequence。`remote_control_enabled` 默认 `false`，纳管本身不启用，需本地控制台显式开启；暂停/解除先在本地生效。
- **只读刷新闭环**：当前仅开放 `refresh`；预检/创建校验代理在线、目标归属与能力、每任务上限 100 台、10 分钟有效期、同代理活动任务互斥与 `Idempotency-Key` 幂等。客户端把 `running` 与终态回执原子落盘，重复派发不重复执行，进程重启未完成只报 `interrupted`；结果逐台保留并按 `succeeded/partial/failed` 汇总，离线/过期不补执行。
- **库存、存储与页面**：只上报白名单遥测（Stage A 初版不含矿池/网络；后续已按管理员确认扩展脱敏主矿池 URL/矿工名模板/最近观测网络摘要，仍绝不含矿池密码、本地凭据或原始日志）。服务端 `data/fleet-control/` 原子持久化（0700/0600），NDJSON 日志可恢复截断尾行、限制条数/90 天；管理员会话 API 覆盖概览/代理/库存/预检/任务/审计与撤销。后台新增「矿场群控」页签（站点接入/矿机总览/任务中心/操作审计），客户端本地新增「服务端群控接入」面板；全部动态文本走 `esc()`/`textContent`，时间走 `fmtStamp`/`fmtClock`，仅提供 Stage A 已开放动作。
- **回归**：新增共享协议固定向量与篡改拒绝、服务端一次性/过期/撤销/challenge 重放、任务幂等/离线/过期/未知/部分成功、Stage B 确认/风险/能力/过期、Stage C 标签/扫描/诊断/导出/矿池密文/模板引用/网络双开关与风险勾选/IP 冲突/维护窗口、存储重启/截断/权限/写盘失败、管理员 API、旧故障快照兼容、逐 IP 刷新明细、客户端默认关闭/非 Mux/旧服务端/回执恢复/库存白名单/本地 API 脱敏与模板密码不回显，以及真实回环 ATTP/Mux E2E（覆盖刷新、写动作、模板/自定义矿池、网络、扫描与诊断）与无头 Chrome UI 回归。详见 `docs/FLEET-CONTROL.md`。
- **合并 1.x 修复**：包含 v1.6.18 PRL 0.2% 内置软件服务费低比例分账窗口聚集/抽水 worker 频繁掉线修复（`feeTargetMinWindow` 自适应有效窗口 + 规则级 `feeWindowGate` 窗口错峰，长期抽水比例严格不变）；并同步 v1.6.19：客户端矿机列表刷新按钮改为仅刷新当前勾选矿机（未勾选时提示），PRL 分账信用共享银行（`feeCreditBank.Deposit` + 各会话存入零头并供并发/新重连会话领取补足最小窗口，重启/重连首个窗口由约 20 分钟缩短至约 5–6 分钟并保持约每 4 分钟一次，长期比例仍严格 0.2%，新增 `TestSharedFeeCreditPoolStartsWindowsPromptly` 与 `internal/web/ui_fleet_refresh_test.go`）。
- **客户端界面一键自动更新扩展支持 Linux / OpenWrt**：`/api/update/apply` 在非 Windows 平台改为进程内调用 `updater.Run`（`RoleClient`：下载 `linux-client` 包、SHA-256 与 Linux ELF 校验、备份旧二进制并原子替换、自动重启 `systemd` / OpenWrt `init.d` 服务，不改 `data/`），不再依赖 `update-client.ps1`；未检测到托管服务时明确提示手动重启。Windows 仍走原包内 PowerShell 更新脚本路径不变；更新弹窗文案改为跨平台。新增非 Windows 进程内更新成功、下载失败与重启未完成回归测试。
- **合并 v1.6.21 客户端列表与 KPI 紧凑化**：矿机列表列头改为「状态 / 故障描述」，状态胶囊与故障描述单行显示（过长省略、`+N` 折叠多条故障）；群控概览四张 KPI 卡片压缩至约 108px（图标 24px、主数字 25px，平均算力/能效/水冷风冷移入主值右侧，关注项改单行 4 列），保留全部信息；同步更新静态契约测试。
- **合并 v1.6.22 安装脚本菜单调整**：Linux / OpenWrt `install-client.sh` 将「升级客户端（保留 data）」移至第 2 项（3 重启、4 停止、5 查看日志、6 卸载）；升级只替换二进制并重启服务，不修改 `data/`，不重复询问监听地址/管理密码/接入码。
- **更新通道多级回退 + 阿里默认 DNS + 自有 VPS 镜像保底**：`internal/updater` 新增阿里公共 DNS 优先解析（`223.5.5.5/223.6.6.6`，失败回退系统 DNS，可由 `AEROTUNNEL_DNS` 覆盖）；默认更新源改为 GitHub 直连 + 多个公共镜像前缀并发探测，全部失败后回退自有 VPS 镜像（HTTPS `latest.json` / HTTP `latest-http.json`）；安装包下载失败或 SHA-256 不匹配时自动切换下一源；支持自建镜像 `latest.json` 相对资源路径；客户端/服务端更新检查与一键更新、CLI 更新共用该回退链，并支持 `AEROTUNNEL_MIRRORS` / `AEROTUNNEL_VPS_MANIFEST` 覆盖。新增 DNS、源链路、镜像/ VPS 回退与跨源下载失败回归测试。
- **Linux / OpenWrt 安装脚本菜单调整**：`install-client.sh` 将「升级客户端（保留 data）」从第 6 项提前至第 2 项，重启/停止/查看日志/卸载顺延为第 3–6 项，菜单显示与 `case` 分支同步调整；安装与升级行为不变（升级仍不改动 `data/`）。

## v1.6.26

- **免密后台强制中文**：矿机 Web 代理向上游统一请求 `Accept-Language: zh-CN,zh;q=0.9`，并在所有代理返回的矿机 HTML 页面注入中文翻译层（覆盖阿瓦隆 K230 全站静态/JS 文案与蚂蚁/神马等常见英文界面词，MutationObserver 继续翻译动态 DOM、placeholder、title 与按钮值，跳过脚本/样式/日志区与隐藏字段）。HTML 响应 Content-Type 缺失或异常时按内容嗅探仍注入脚本。
- **阿瓦隆免密登录自包含修复**：K230 隐藏 `#passwd` 哈希登录页不再依赖原页面 `globalAuth` 变量或 `sha256.min.js`——注入脚本自行请求 `get_auth.cgi` 获取挑战、内嵌 SHA-256 计算 `challenge + sha256(password)[:24]`、写入命名空间 `auth` Cookie 并直接提交登录表单；旧版可见 `#passwd` 登录页仍走通用自动填充，空密码候选在 K230 页面自动跳过且失败不循环重试。
- **矿机列表品牌/型号改为直连**：客户端矿机列表「品牌 / 型号」单元格改为新窗口直连 `http://矿机IP/`，不触发打开详情；IP 链接仍走本机免密代理，其他操作入口不变。同步提升 `client_fleet.js?v=1.6.11`。
- **回归**：新增强制中文/HTML 嗅探/翻译注入与代理单测、K230 直连哈希登录 harness 场景（含自包含 SHA-256 校验），并用官方 15xHY K230 固件真实登录页/概览页做无头 Chrome 回归；`node scripts/verify.js` 全绿。

## v1.6.25

- **客户端矿机列表故障描述改为悬停查看**：列表「状态 / 故障描述」列更名为「状态」，只保留状态胶囊，移除行内故障描述文本以释放列宽；存在故障分析时，悬停状态胶囊（如「零算力」/「高温」/告警）或零算力行实时算力数值会弹出悬浮分析卡片，展示标题、置信度/分类、摘要、可能原因（最多 4 项）、建议排查（最多 4 项）、其他线索数量与历史状态提示；按需请求 `/api/fleet/faults?ip=` 并做 15 秒内存缓存，弹层位于表格外固定定位、不随轮询重绘消失，离开/滚动/按 Esc/打开详情时隐藏；点击行仍打开完整详情抽屉。
- **回归**：新增故障预览渲染转义、置信度/历史状态与条数折叠测试及 UI 契约断言；同步提升 `client_fleet.js?v=1.6.10` 以防旧缓存；`node scripts/verify.js` 全绿。

## v1.6.24

- **客户端本地群控批量任务进度与结果弹窗**：批量重启、修改矿池、修改网络/IP、点灯、功耗等任务启动后弹出居中进度弹窗，显示任务摘要/开始时间、实时进度条、成功/失败计数与逐台状态（IP/型号/结果/说明/时间）；任务结束后自动切换为结果摘要（全部成功 / 部分成功 / 执行失败 / 已取消）并保留逐台明细与说明；执行中可点「后台运行」收起，结束时会再次弹窗提示结果，也可随时从页面状态卡片「查看进度 / 查看结果」重新打开；支持弹窗内取消进行中任务、遮罩/关闭按钮/Esc 关闭，底部简版状态卡片保留为最小化入口。同步提升 `client_fleet.js?v=1.6.9` 以避免旧缓存。
- **回归**：新增 `TestClientFleetJobProgressAndResultModalContract` 静态契约测试并更新既有 UI 契约测试；`node scripts/verify.js` 全绿。

## v1.6.23

- **更新检查/一键更新多级回退**：默认并发尝试 GitHub 直连与公共镜像前缀（`gh-proxy.com`、`gh-proxy.org`、`ghproxy.net`、`ghfast.top`），全部失败后按顺序回退到自有 VPS 镜像（`https://45.197.150.11/aerotunnel/latest.json` 与 `http://45.197.150.11/aerotunnel/latest-http.json`）；下载安装包失败或 SHA-256 不匹配时自动切换下一个源，所有安装包最终均按清单 SHA-256 校验。可用 `AEROTUNNEL_MIRRORS` / `AEROTUNNEL_VPS_MANIFEST` 覆盖或 `off` 关闭。
- **默认使用阿里公共 DNS**：更新器 HTTP 请求优先通过 `223.5.5.5` / `223.6.6.6` 解析（失败回退系统 DNS），可用 `AEROTUNNEL_DNS` 覆盖或设为 `system` 关闭；自建更新镜像 `latest.json` 支持相对资源路径。
- **脚本同步**：`scripts/update.sh` 同步支持公共镜像与 VPS 保底回退；`update-client.ps1` / `update.ps1` / 客户端/服务端界面与 CLI 更新均复用内置更新器的多源回退逻辑。
- **回归**：新增 DNS 默认值、默认源顺序、公共镜像回退、VPS 保底回退、相对资源路径、下载失败跨源切换测试；`bash -n scripts/update.sh` 与 `node scripts/verify.js` 全绿。

## v1.6.22

- **Linux / OpenWrt 客户端安装脚本菜单调整**：将「升级客户端（保留 data）」调整为第 2 项，方便直接升级；其余菜单顺延为 3. 重启客户端、4. 停止客户端、5. 查看日志、6. 卸载客户端。选择「升级客户端（保留 data）」只替换二进制并重启服务，不改动 `data/`，也不会再次询问控制台监听地址、管理密码或接入码；选择「安装并启动客户端」才会进入控制台监听地址/密码/接入码配置流程。
- **回归**：`bash -n scripts/install-client.sh` 语法检查通过；`node scripts/verify.js` 全绿。

## v1.6.21

- **矿机列表「状态」列改为「状态 / 故障描述」并尽量单行显示**：状态胶囊与故障描述合并到同一行，列头更新为「状态 / 故障描述」；故障描述过长时单行省略（保留完整 `title` 悬停提示），多条故障折叠显示 `+N` 并提示总条数，点击行仍可查看全部故障依据；行高随单行描述收紧。
- **群控概览 KPI 卡片紧凑化（保留全部信息）**：四张卡片高度由约 132px 压缩到约 108px（省约 1–2 行高度）：图标 29→24px、主数字 29→25px、内边距收紧；平均算力/就绪、能效 J/T、水冷/风冷等副信息合并到主数值右侧双行；在线台数与实时汇总收进进度条下方一行；「需要关注」四项入口由 2×2 改为单行 4 列紧凑胶囊。
- **回归**：更新 `internal/web/ui_aluminum_test.go` 与 `ui_fleet_fault_test.go` 的样式/标记契约；无头 Chrome 实测 1960×1050 确认状态胶囊与故障描述同一水平线、单行省略、`+N` 显示、行高约 43px、KPI 高度约 108px、关注项单行 4 列、无控制台错误；`node scripts/verify.js` 全绿。

## v1.6.20

- **客户端界面一键自动更新扩展支持 Linux / OpenWrt**：`/api/update/apply` 在非 Windows 平台不再返回“仅支持 Windows 客户端”，改为在客户端进程内调用 `updater.Run(RoleClient)`：读取 `latest.json` 的 `linux-client` 资产、下载并校验 SHA-256 与 Linux ELF 头、备份旧二进制并原子替换（不改动 `data/`），随后自动探测并重启 `systemd` 服务或 OpenWrt `/etc/init.d/aerotunnel-client`。若未检测到托管服务，界面会明确提示「程序文件已替换，请手动重启客户端」。Windows 仍走原包内 `update-client.ps1` 脚本路径不变；更新弹窗文案改为跨平台。
- **回归**：`internal/client/update_apply_test.go` 新增非 Windows 进程内更新成功（校验 `Role=client`、清单地址、日志与状态轮询）、下载失败、自动重启未完成提示，以及无需 `update-client.ps1` 即可启动更新的测试；现有 Windows PowerShell 路径测试继续通过；`node scripts/verify.js` 全绿。

## v1.6.19

- **客户端矿机列表刷新改为只刷新所选矿机**：顶部「↻ 刷新」按钮改为「↻ 刷新所选」，只对当前勾选的矿机调用 `/api/fleet/refresh`；未勾选任何矿机时提示「请先勾选需要刷新的矿机」，不再默认刷新全部台账。批量悬浮坞的单选/批量刷新入口保持不变。
- **优化 PRL 分账窗口启动与重连恢复（开发费比例不变）**：同一转发端口的并发会话现在把未攒满最小窗口的零头信用存入共享 `feeCreditBank`，新接入或重连的会话可领取已赚取的零头补足窗口，不再各自等待 4 个周期（约 20 分钟）才开第一个窗口；窗口连接失败或未就绪时退回的额度也进入共享银行由其他会话尽快服务。严格只消费已累计信用，长期比例仍严格等于配置值（0.2%）。
- **回归**：新增 `internal/web/ui_fleet_refresh_test.go` 与 `TestSharedFeeCreditPoolStartsWindowsPromptly`（5 会话 0.2% 模拟首个窗口约 6 分钟内出现、窗口间隔不小于错峰间距、已服务 + 银行余额与累计信用逐毫秒相等），原有分账/错峰/银行精确性测试全部通过；`node scripts/verify.js` 全绿。

## v1.6.18

- **修复 PRL 抽水（内置 0.2% 软件服务费）worker 频繁掉线的问题**：当单个周期的应得份额小于 `FeeMinWindow`（例如 PRL 默认 300s 周期 × 0.2% = 0.6s）时，旧逻辑要累计 4 个周期（20 分钟）才集中开一次 2.4s 窗口；并发矿机逐个接入时又都拿到完整周期相位，所有会话在同一秒切换，矿池侧 fee worker 因超过 10 分钟没有新份额而反复离线。现按目标比例与活跃会话数自适应计算有效窗口（仍只消费已累计信用，长期平均严格等于后台配置比例，不做向上取整），并新增规则级 `feeWindowGate`，把同一目标各会话的窗口起点均匀错开（默认不超过 `feeMaxWindowGap` 300s）。PRL 5 个会话从每 20 分钟同秒集中切换改为约每 4 分钟一次 2.4s 窗口，长期抽水比例仍为 0.2%。
- **回归**：新增 `internal/proxy/fee_gate_test.go`，覆盖 0.2% 目标在 1–8 个会话下的窗口/间距、只消费累计信用（40 个周期合计 24s 严格等于 0.2%）、并发错峰与上下文取消；`go test ./... -count=1`、`go vet ./...`、`go build ./...` 与完整 `node scripts/verify.js` 通过。

## v1.6.17

- **服务端矿场故障 Webhook 告警（可选）**：在现有运维告警设置新增 `fault_notify` 开关（需同时开启告警总开关与 Webhook URL，默认关闭，旧配置/旧请求兼容）。客户端汇聚的非过期/非历史 `error/warn` 主要故障首次推送；`info` 待配置不告警；持续活动不重复，恢复/解除/过期发送恢复通知；同一故障在冷却期内不立刻重发，发送失败不误标已通知、下周期重试；每轮最多 8 条（按 15 秒巡检节拍，调用带超时）。复用企微/钉钉/飞书/Telegram/Slack/Discord/通用 JSON Webhook，仅发送站点/代理/矿机/故障元数据与只读提醒，不含凭据、钱包、矿池 URL 或日志，不执行任何设备操作。
- **设置页/API/测试**：`AlertConfig.FaultNotify`、告警配置保存/读取校验与设置页开关；新增 httptest 模拟 Webhook 生命周期（新故障、单次、恢复、冷却、过期、失败重试、仅 info、总开关关闭、并发去重）与配置 API 回归，完整工作区校验全绿。

## v1.6.16

- **服务端矿场故障集中只读监控（第三阶段）**：客户端后台 reporter 通过既有加密 ATTP/Mux 的私有控制流（targetPort 0，不新增端口、不转发上游、不影响矿池数据流）每 60 秒上传脱敏摘要；不发送 PSK、密码、钱包/矿工名、矿池 URL 或日志。`disable_fault_report` 可关闭，`fault_report_interval_sec` 可调（15–3600），可选 `site_id` 做站点分组。非 Mux 跳过且不降级为明文。
- **服务端汇聚与持久化**：`FaultHub` 校验版本/随机 AgentID/矿机 IP 去重/数组与字段长度，最多 1024 个代理、每代理 5000 矿机；持久化运行期 `data/fault-hub.json`（0600 原子写入），每 5 分钟无新摘要标为历史且不计当前严重度。人工实际原因回填随快照幂等汇聚（最多 20000 条），补服务端归属的 AgentID/SiteID。未知 JSON 字段和原始请求体不入库；不改变分账、ATTP 数据面、Mux 自愈或矿机写控制。
- **服务端页面/API**：管理员会话鉴权的 `GET /api/faults` 与 `GET /api/faults/detail?agent_id=&ip=`；后台新增「矿场故障」页签：汇总、筛选、严重度排序、完整脱敏可能故障详情、最近现场原因回填。全部动态字段 `esc()`，时间 `fmtClock/fmtStamp`；只读，无矿机命令入口。
- **模拟与回归**：新增服务端汇聚/校验/隐私持久化/API 鉴权测试、客户端 reporter 边界测试、UI 只读/转义契约，以及真实回环 ATTP 加密 Mux 端到端测试（合成台账→客户端 reporter→服务端 Hub→详情→人工实际原因幂等同步）。详见 `docs/FAULT-HINTS.md`。

## v1.6.15

- **故障提示第二阶段基础**：诊断包 `report.json` 新增版本化 `fault_analysis`（可能故障线索/证据），`README-AI.md` 明确它与原始遥测、日志的对照方式，不能把推断或未知码当确诊；接入 Jasminer `network` 状态原始字段；新增只读无副作用的人工实际原因回填：详情卡可选择散热/芯片/电源/配置/固件/网络/性能/离线/其他等枚举分类，`POST /api/fleet/faults/outcome` 严格校验请求，`fault_outcomes` 最多保留 500 条并跨重启保留，仅保存分类与最小稳定标识，不含备注/日志/凭据，不自动调整规则或设备。
- **回归**：新增实际原因枚举与 schema、未知/非法输入、持久化/重启/数量上限、Jasminer 网络 signal、诊断包含 `fault_analysis` 与脱敏的回归测试；`go test ./... -count=1`、前端渲染/转义/排序测试与 `node scripts/verify.js` 全绿。

## v1.6.14

- **客户端矿机「可能故障」提示（第一阶段）**：新增零依赖共享 `internal/fault`（版本化规则库、结构化证据、时间防抖与分析报告），矿机群控列表状态列直接显示候选线索，详情抽屉新增「可能故障」卡片，分开展示已确认现象、可能原因（散热/水冷通道堵塞优先提示）、建议排查、原始证据与来源。
- **待配置与硬件故障分离**：只有设备确认返回矿池列表时才识别「未配置/配置不完整/矿池禁用」，以 `info` 提示待配置，不误报零算力或硬件故障；休眠/停挖不判硬件故障，低算力与仅水温差偏高的推断需连续两次样本，配置热更新重算不计为样本。
- **厂商字段与离线保护**：接入 SealMiner `Error Code` / 非零 `PSU Error` / 异常 `PM State`、IceRiver 四个状态布尔、WhatsMiner 官方字段形状可选的升频完成/有效芯片/功耗上限及节流只读 `get_error_code` 原始码；540/541/543/2050 只作为现场经验线索，未知码保留原值不猜测。首次采集失败将报告标为 stale/历史状态，第二次连续失败转为离线并抑制旧码与旧温度；不自动重启、改池、调频或改网络，不写派生的故障数据进持久化台账。
- **接口/隐私/兼容**：新增只读 `GET /api/fleet/faults?ip=` 返回完整 `fault.Report`（含 schema/catalog 版本与证据）；`/api/fleet/state` 仅新增紧凑 `primary_fault`/`fault_count`/`last_success_ts`（`omitempty`），原有字段与操作契约不变，报告不含密码、钱包/矿工名、矿池 URL。详见 `docs/FAULT-HINTS.md`。
- **回归**：新增 `internal/fault` 规则/隐私测试、矿机字段桥接与管理器 stale/离线/持久化测试、客户端只读接口测试、前端转义/提示契约与 `client_fleet_fault_test.js`；相关包测试与 `node scripts/verify.js` 全绿。

## v1.6.13

- **修复 PRL / PearlHash 对象式 Stratum 导致软件服务费与自定义分账 worker 不上线**：F2Pool PRL 的 `mining.authorize` 参数是对象（`wallet` / `worker`），此前分账专用上游连接仍发送普通币种的数组参数，被鱼池拒绝；软件服务费因此不出现在鱼池 worker 列表。现在 PRL 分账连接复用矿机授权里的方言字段（如 `agent` / `encoding` / `type`）并只替换 `wallet` / `worker` 身份，不再向 PRL 发送数组式 configure/subscribe/authorize。
- **修正 PRL 对象授权与份额身份解析**：观察器与 `origLogin` 支持对象里的 `wallet`/`worker`（不再把 `agent` 如 `SRBMiner-MULTI/3.9.2` 当成矿工名）；对象式分账提交同步改写 `wallet`、`worker`、`job_id` 并保留 `plain_proof`，兼容只带 `job_id/plain_proof` 的提交；普通币种的数组协议不变。
- **回归**：新增 PRL 对象协议单测与严格只接受对象参数的模拟鱼池集成测试，覆盖主连接、内置软件服务费对象授权（含模板字段透传）、主/费份额提交与窗口切换；`go test ./internal/proxy -count=1`、`go vet ./internal/proxy` 与 `node scripts/verify.js` 全绿。

## v1.6.12

- **修复已有旧版客户端时「安装」分支不替换程序导致 `-configure-web` 不可用**：Linux / OpenWrt 安装脚本在目标目录已有旧二进制时，现会先把发布包内的新程序写到 `.new`、停止服务、备份旧二进制并原子替换，再继续安装问题/接入码/控制台监听地址/管理密码流程。`data/` 目录与已有配置保持不变；全新安装与独立升级分支行为不变。修复已有 v1.6.10 安装上直接使用 v1.6.11 新安装脚本选择「安装」时报 `flag provided but not defined: -configure-web` 的问题。
- **回归**：`bash -n scripts/install-client.sh`、`git diff --check`、`node scripts/verify.js`（frontend / fmt / vet / test / build）通过；Release 包内脚本同步并验证。

## v1.6.11

- **Linux / OpenWrt 客户端安装时可选管理控制台监听地址**：交互安装新增「仅本机 `127.0.0.1`（默认，继续使用 SSH 转发）」与「本机局域网 IP（局域网可直接访问）」两种选择。选择局域网 IP 时会自动列出探测到的本机 IPv4 地址供确认，并要求设置至少 4 位客户端管理密码；配置由客户端自身的 `-configure-web` 初始化入口写入，管理密码经标准输入传递并仅保存 PBKDF2 哈希，不进入进程参数、服务文件或日志。默认回车仍为 `127.0.0.1`，既有非交互安装命令保持兼容；升级路径不改监听地址、密码或 `data/`。
- **回归**：新增控制台配置单测覆盖「非回环无密码拒绝」「局域网 IP + 密码写入、哈希/JWT 轮换、保存重载」「仅改回环时保留原密码」「非法/非本机 IPv4 拒绝」「密码长度校验」；安装脚本通过 `bash -n`。

## v1.6.10

- **修复服务端残留旧 Mux 会话导致在线数与算力重复累计**：服务端 Mux 物理连接新增入站活跃检测，每个成功解密的入站帧（包括客户端每 25 秒发送的 PING / PONG）都会刷新活跃时间；连续 90 秒收不到任何入站帧时，仅关闭这一条失活的 Mux 物理连接。现有清理链会结束其上的逻辑流并移除对应会话，释放连接配额并停止旧会话在 10 分钟滑动窗口内继续贡献估算算力。不改变协议，不按矿工名合并统计或断开连接，不重置健康连接。
- **回归**：新增半开静默 Mux 连接超时回收、流读取被唤醒并释放、持续 PING 的健康空闲连接不被误关的测试；`node scripts/verify.js` 全量通过。

## v1.6.9

- **服务端后台支持一键自动更新**：服务端更新弹窗新增「立即自动更新」按钮（仅在有新版本时显示）。点击后由内置更新器执行：强制检查最新版本 → 下载对应 Linux 服务端发布包 → SHA-256 校验 → 备份旧程序 → 原子替换 → 自动重启 systemd 服务；不修改 `data/` 配置与密钥。状态接口 `POST /api/update/apply`、`GET /api/update/apply/status` 均要求管理员登录并禁止并发重复触发；界面实时显示进度与失败日志，服务重启期间自动等待恢复并刷新页面；若程序文件已替换但自动重启未完成，会明确提示手动重启。原有手动一行命令、远程脚本与回滚入口继续保留为备用。
- **修复服务端更新弹窗深色主题可读性**：为「查看发布说明」链接补充按钮化样式，避免浏览器默认链接色在深色背景上发暗；为行内 `<code>`（包括 `https://镜像地址/` 提示）增加高对比底色与文字颜色，浅色 / 深色主题下均清晰可读。
- **回归**：新增服务端更新状态机、成功 / 下载失败 / 重启未完成、路由鉴权与 HTML 契约测试；真实服务端页面深 / 浅主题静态验证链接与代码提示高对比，弹窗显示「立即自动更新」按钮；`node scripts/verify.js` 全量通过。

## v1.6.8

- **参考配色双主题正式接入客户端**：客户端外观从「阳极铝 / 石墨 / 和纸」三皮肤收敛为参考深色、浅色两套配色——深色为石墨青底 + 薄荷青 / 暖橙警示，浅色为银蓝白卡 + 钴蓝 / 琥珀橙。移除侧栏三皮肤面板，外观切换上移至页面右上角太阳 / 月亮按钮；旧 `aero_client_skin` 自动忽略，深浅偏好继续沿用 `aero_client_theme`。群控 KPI、列表、抽屉、批量坞与加密隧道页共用同一套色板，原布局与功能按钮保持不变。
- **LOGO 与图标统一**：侧栏 LOGO 改为参考轨道环标志（深色青绿→蓝渐变、浅色岩蓝渐变）；导航图标统一为参考线性图标（隧道双胶囊、群控仪表罩、齿轮设置，电源 / 测速 / 导入 / 刷新沿用统一线性风格）。
- **矿机列表细节**：列表搜索框紧邻品牌筛选右侧、状态下拉之前；零算力 / 高温**分组标题行**保留整行渐变，矿机数据行保持纯底色（仅保留左侧状态条与状态胶囊）；窄屏下品牌胶囊与型号统一水平对齐。宽度 ≤1200px 时品牌仅保留「全部 / 蚂蚁 / 神马」3 个，其余 8 个收入「更多品牌」下拉，并尽量让品牌、搜索框、状态下拉保持在同一行；≤480px 自动换行避免横向溢出。
- **提示文案与缓存**：底部提示改为「点击『扫描网段』自动探测本机局域网」；群控脚本资源参数更新为 `v=1.6.8`，避免热更新后沿用旧脚本。
- **回归**：`node scripts/verify.js` 全量通过；前端契约测试更新至新主题与窄屏下拉；真实客户端临时实例无 JS 报错，1680 / 1201 / 1200 / 1024 / 760 宽度下工具栏同排且无横向溢出。

## v1.6.7

- **阿瓦隆免密候选凭据与 IP 回读对齐**：现场已确认 v1.6.5 的 Go Web 回读可以成功登录并显示 IP 状态，但浏览器自动填充仍可能使用不同凭据——配置界面保存的 Avalon 品牌默认规则常为 `root/空密码`，而真正可用的密码可能在其后的通配符/通用规则中。Go 回读会跳过空密码并选第一条非空匹配凭据，而旧自动填充 helper 只从 `root/root`、`root/空密码` 中选，导致浏览器拿到错误密码。现浏览器首个凭据改为与 Go 回读完全一致（第一条非空密码匹配），仅当它恰好是 `root/root` 时仍允许 `root/空密码` 单一回退；自定义/通配符密码不再被忽略。
- **回归**：新增“保存的空密码品牌规则 + 通配符自定义密码/管理员密码”两组候选回归，确保浏览器自动填充与已成功的 Web 回读使用相同有效凭据。

## v1.6.6

- **阿瓦隆旧版登录页兼容**：v1.6.5 用 `document.getElementById('passwd')` 判断 K230 哈希挑战页，但旧版 `index.html` 把可见密码输入框本身命名为 `id="passwd"`，会被误判为“等待 globalAuth”而永不提交。现仅当存在**独立的隐藏 `#passwd` 标记**时才按哈希挑战页等待；旧版页面仍走通用自动填充并提交，不再卡住。
- **免密代理禁止缓存**：所有矿机 Web 代理响应强制 `Cache-Control: no-store`（不沿用上游缓存头），且群控的代理链接带一次性版本查询参数，防止 Edge/Chrome 在客户端升级后继续使用旧注入脚本；直连矿机地址的链接保持不变，仍不自动注入凭据。
- **回归**：自动登录 Fake DOM 场景增至 7 个（新增旧版可见 `#passwd` 页面），并断言代理登录页返回 `Cache-Control: no-store`。

## v1.6.5

- **阿瓦隆 K230 真实固件免密登录修复**：只读分析公开官方 15xHY/A1566HA 固件（`2025111202_773bb92`）发现，登录页载入 1 秒后才由 `get_auth.cgi` 注入 `globalAuth` 挑战，登录提交值为 `globalAuth + sha256(password).hex[:24]`，且 `checkLogin()` 明确拒绝空密码。自动填充脚本现等待该挑战就绪后再填写并点击，并在此哈希登录页跳过空密码候选，不再提前提交错误哈希或触发空密码 alert。另为代理页面注入 `document.cookie` 按矿机前缀命名空间（Path 限定到该矿机代理路径），使登录页脚本设置的 `auth` Cookie 经代理还原后送达矿机，同时不与其他矿机/控制台 Cookie 混用。
- **阿瓦隆 IP 状态真实回读**：新增 `internal/miner/avalon_web.go`，按固件真实流程执行 `get_auth.cgi` → 挑战 + SHA-256 截断 → `login.cgi` → `updatenetwork.cgi`，解析 `NetworkCallback({ip,mask,gateway,dns,dnsbak,protocal,apssid})`（`protocal` 0=DHCP、1=Static）并回填台账的实时 `network`。仅使用最高优先级的非空匹配凭据（自动跳过 UI 保存的 root/空密码规则后使用 root/root），单次轮询最多登录一次；Web 回读为 best-effort，旧固件或鉴权失败时保持 `IP未知` 且不影响 4028 算力/温度遥测。Avalon 能力矩阵 `read` 调整为 `true`，界面历史记录提示按是否实际取得实时回读区分。
- **验证**：新增阿瓦隆 K230 哈希登录/挑战等待、Cookie 命名空间、`updatenetwork.cgi` 静态/DHCP 解析、遥测不被 Web 失败拖垮等回归；用真实公开固件 `login.html` + `sha256.min.js` 在无头 Chrome 中端到端通过，并验证代理场景只发送带 `aero_wp_<hex>_` 前缀的 auth Cookie。用户现场 `25070402_a664a0f`、`25102201_785effc` 真机尚未实际联机复测。

## v1.6.4

- **阿瓦隆最近下发记录（非实时回读）**：矿机台账新增 `network_applied`（下发配置、时间、单台/批量来源、重启状态，新字段 `omitempty` 向后兼容）；仅在品牌驱动成功提交网络配置后记录，刷新、重启与落盘后保留。列表、详情抽屉与单台表单明确区分矿机实时回读和本系统最近一次成功下发，阿瓦隆实时分配方式仍显示“未知”，不会用历史记录冒充当前状态。
- **批量修改网络**：新增 `POST /api/fleet/batch/network` 与群控批量坞「批量改网络」弹窗；静态模式默认保留每台当前 IP、可逐台修改目标 IP，统一设置掩码、网关与最多两个 DNS，也支持批量切换 DHCP。下发前校验 IPv4、掩码、网关同网段、DNS 与重复/已被台账占用的目标 IP；任务串行执行（并发 1），逐台展示成功或失败，按品牌能力自动重启。不支持品牌或品牌限制在任务明细中逐项报错，不阻断其他矿机；界面提示 DHCP 地址池排除、重启及失联风险。
- **阿瓦隆免密后台**：重写注入的自动填充脚本，轮询等待动态登录表单，精准选择登录按钮，通过原生 value setter 触发 input/change，空密码也会自动提交；对 `root/root` 与 `root/空密码` 两份公开默认凭据做有限尝试（失败/刷新后继续下一候选，5 分钟冷却；自定义非默认强密码不扩散尝试），并补充 `root/root` 工厂默认凭据。已用 mock 登录页和 Fake DOM 回归验证；AvalonMiner 1566HA-512、15xHY 及实际固件登录页尚未真机验证。
- **验证**：新增批量接口、串行执行、台账持久化、目标冲突、逐项失败、自动登录注入/候选与脚本行为回归及前端契约测试，完整 `node scripts/verify.js` 通过。

## v1.6.3

- **界面一键自动更新**：更新弹窗新增「立即自动更新」，点击后自动调用包内 `update-client.ps1`（与 `更新客户端.bat` 同一套流程），窗口内显示下载 / 校验状态与失败日志摘要，成功后自动重启并刷新页面；命令行、离线与回滚入口继续保留。
- **开机自启设置**：侧栏新增「开机自启」，可查看 Windows 计划任务 `AeroTunnelClient` 状态并一键开启 / 关闭（UAC 授权）；能检测旧目录任务并改写绑定当前客户端目录，不改 `data\`、不中断当前连接。
- **更新与启动脚本**：新增 `autostart-client.ps1` 随 Windows 包发布；`update-client.ps1` 继续作为界面一键更新与批处理更新的统一入口。
- **说明与测试**：README、UPGRADE、包内升级 / 使用说明同步；新增一键更新与自启接口测试、界面契约测试。

## v1.6.2

- **可折叠侧栏**：宽度 ≤1600px 默认收起为 74px 图标栏（≤1020px 保持纯图标栏）；点击侧栏边缘箭头展开/收起并记住选择，1366/1440/1536/1600 笔记本上默认给列表多出约 125–152px。
- **列表项设置**：矿机列表新增「列表项设置」按钮，可勾选默认列并启用 12 个扩展信息列：额定算力/达成率、散热/风扇、能效 J/T、份额/拒绝率、固件版本、MAC 地址、IP 获取方式、矿工名后缀、连续失败、首次发现、最后错误、最后刷新；设置自动保存，支持恢复默认列。
- **笔记本列表自适应**：≤1750px 自动收紧表格字号、列间距与操作按钮；1366×768 下默认 13 列（含勾选框与操作列）完整可见，启用扩展列时保留横向滚动。
- **预览与文档同步**：UI 预览页同步折叠侧栏与列表项设置，新增笔记本折叠与列表项设置截图，README 补充扩展列清单。

## v1.6.1

- **新版本提醒更及时**：修复“已是最新”缓存 24 小时导致新版本发布后不提示；无更新缓存缩短为 10 分钟，发现新版本缓存 24 小时，切回控制台或每 30 分钟自动复查。
- **更新弹窗升级**：发现新版本时显示当前版本 → 最新版本、发布时间和「本次更新」摘要；推荐双击 `更新客户端.bat` 自动下载升级，命令行、旧版远程脚本与回滚移入可展开区域。
- **更新清单与 Release 说明**：`latest.json` 新增 `highlights` 更新摘要；GitHub Release 正文改用 `CHANGELOG.md` 对应版本自动生成，不再只有提交列表；服务端控制台同步展示更新摘要。
- **升级说明优化**：README、UPGRADE、Windows 安装说明与包内升级说明统一为自动更新流程，补充旧版脚本一次性更新与离线升级说明。

## v1.6.0

- **UI 重设计正式落地 — 阳极铝 / 石墨 / 和纸三皮肤定稿**：
  - 客户端改为左侧固定工作台侧栏：品牌、站点、可见的「界面皮肤」切换 阳极铝 / 石墨 / 和纸、浅色 / 深色、加密隧道 / 矿机群控、系统操作、加密隧道状态与版本；顶部主区增加随视图切换的页面标题/说明（FLEET OVERVIEW / TUNNEL OVERVIEW）。
  - 阳极铝采用银白浅色与深空灰夜间两套材质，细拉丝纹理、缎面金属渐变、内高光与阳极钴蓝强调色；石墨采用石墨底 + 薄荷绿；和纸采用暖米纸感 + 墨褐侧栏 + 苔绿与柿色、衬线标题与柔和不对称圆角。旧莫兰迪/霜白/钛金不再在界面提供，历史本地皮肤值自动回退到阳极铝，不丢配置。
  - **冰河品牌色调整**：IceRiver 从红/粉系改为独立的极地青（深色 #5fd7d1 / 浅色 #0e7c86），与高温琥珀、零算力红色等告警色清楚区分；品牌胶囊与默认密码区域同步。
  - **定稿皮肤字体**：阳极铝、石墨恢复原「钛金工业中控」字体栈（`-apple-system, BlinkMacSystemFont, SF Pro Display, SF Pro Text, PingFang SC, Microsoft YaHei`），KPI 大数字与加密隧道状态大字改为系统无衬线粗体（原为等宽字体），表格数值继续使用等宽字体保证对齐；和纸保持自身衬线风格。
  - **默认主题**：阳极铝与石墨默认使用夜间模式，分别为深空灰与深色；和纸默认日间模式。仍可通过右上角太阳/月亮切换深浅，已保存的用户主题偏好继续优先。
  - 群控总览：四张等宽 KPI（矿机总数 / 实时总算力 / 实时功耗 / 需要关注），新增需要关注总数，异常快筛 chips 2×2 排列；扫描/默认密码/网段设置/刷新/CSV/密度按钮移到矿机列表面板头。
  - 矿机列表：保留 13 列业务信息，按反馈移除「散热」列，散热/风扇信息仍保留在详情抽屉；默认 IP 排序时新增显式分组行「零算力 → 高温告警 → 运行正常」，组内仍按 IP 数值升序；异常行增加状态色左竖线和浅色提示；新的品牌胶囊、状态标签、面板/表格/底部悬浮批量坞/详情抽屉统一各皮肤材质。
  - 加密隧道页沿用同一壳层与材质变量，KPI/日志/带宽图/配置表单随皮肤与深浅切换；带宽图改用当前主题的强调色。
  - **Windows 客户端一键升级**：`更新客户端.bat` 现在默认调用客户端内置更新引擎，自动从 GitHub 最新 Release 的 `latest.json` 下载 Windows 客户端包、SHA-256 校验、备份旧 exe、替换并重启，无需先手动下载新版；支持 `AEROTUNNEL_PROXY` 镜像、`-UpdateUrl` 自定义源与 `-NewExe` 离线升级。
- 测试：新增 `internal/web/ui_aluminum_test.go` 校验最终壳层、三皮肤切换、默认主题、分组/面板契约；Node 排序回归继续通过；隔离临时客户端实际渲染并验证三皮肤/深浅主题切换、视图切换、高温筛选、矿机详情抽屉与无 JS 异常；根目录全量 verify 通过。

## v1.5.0

- Miner fleet expansion — **第二批 P1 只读品牌**：
  - **Bitdeer SEALMINER**：新增 `internal/miner/driver_bitdeer.go`，通过 TCP 4028 `VERSION` 的 `BDMiner` 识别；解析 `SUMMARY/STATS/POOLS`，支持 `MHS(2m)` 实时算力与 `MHS(Avg)` 均值（MH/s→GH/s）、`MHS(Rated)` 额定值、逐板在线/温度、`Fan Count`+`N Speed` 风扇、`PSU Input Power` 功耗、`MAC/Firmware/Model`（如 A2→Bitdeer SEALMINER A2）、运行时间、份额与拒绝率、矿池、`Mining Mode`（低功/正常/休眠）及错误码/PSU 故障/PM 状态提示。
  - **Auradine Teraflux**：新增 `internal/miner/driver_auradine.go`，通过 4028 `VERSION` 的 `GCMiner`/`FluxOS` 标记识别；读取 `summary/devs/devdetails/pools` 核心遥测，并以令牌认证后的 HTTP 8080（`/token` 获取 Token，GET `ipreport/fan/psu/mode/temperature/led`）补充板卡/芯片温度、风扇、功耗、功耗模式、定位灯、MAC/固件/型号；Web 认证/固件接口不可用时保留核心 4028 数据并给出脱敏提示。
  - 两品牌均为 **P1 只读**，`CanWrite=false`，改池/重启/点灯/功耗模式返回清晰的中文 P1 只读拒绝；主驱动链在 Generic 前注册，Generic 4028 继续兜底。Auradine 默认密码配置加入“默认密码”弹窗，诊断额外采集脱敏的 Auradine Web 8080 响应；Bitdeer 诊断复用 4028 全量样本。
- **矿机列表默认排序升级**：默认 IP 排序仍是升序，但先按分组：**0 算力（含离线）最前 → 高温告警其次 → 其余正常最后**；每个分组内按 IPv4 数值升序（如 .2 在 .10 前）。点击 IP 表头切换方向时仅反转组内 IP 顺序，不改变 0 算力/高温优先规则；其他排序字段保持原逻辑。表头增加排序说明提示。
- 测试：新增 Bitdeer/Auradine 真实参考字段 mock（含 Auradine token 会话、无 token 拒绝、核心遥测在 Web 认证失败时保留且不泄露凭据）、非目标拒绝、只读与注册顺序；新增 Node 排序回归 `internal/web/client_fleet_sort_test.js` 覆盖 0 算力/离线、高温、正常分组与组内 IP 数值排序。

## v1.4.0

- Miner fleet expansion — **第一批 P0 只读品牌**：
  - **Jasminer（茉莉）**：新增 `internal/miner/driver_jasminer.go`，读取原厂 4028 裸 JSON API `groupctrl`（summary+pools+boards），回退 `summary`/`pools`；解析 `miner/version/rt/avg/work_mode/temp_max/rejectRate`、矿池与板卡/风扇信息，并保留标准 CGMiner `VERSION` 标记固件的兼容回退。
  - **Goldshell（金贝）**：新增 `internal/miner/driver_goldshell.go`，通过 4028 `version/summary/stats/devs/pools` 识别并读取 BFGMiner 风格遥测；支持 `MHS 20s/5s/1m/av`→GH/s 归一化（当前值无效不回退旧均值）、DEVS 板卡温度 `tstemp-0/1/2`、多风扇去重、算力板、功耗、份额与矿池；模型/固件可从未认证的 `/mcb/status` 补充。
  - **iPollo**：新增 `internal/miner/driver_ipollo.go`，识别修改版 CGMiner 的 `VERSION`（iPollo/Nano Labs）并支持从 HTTP 首页品牌字样兜底；解析 `SUMMARY/STATS/POOLS`，补充温度、风扇、算力板、功耗与矿池。
  - **IceRiver（冰河）**：新增 `internal/miner/driver_iceriver.go`，接入仅 HTTP 80 的原厂 `userpanel`：先以首页品牌字样识别（非目标页面不尝试登录），支持匿名只读固件与 Cookie 会话登录（用户自定义凭据优先、公开出厂默认凭据兜底，每 IP 独立 Cookie，错误信息不泄露凭据）；解析 `userpanel.data` 的 `rtpow/avgpow/unit`→GH/s、`runtime`、`fans`、`boards`（`outtmp/intmp/state`）、`pools`、MAC、模型/固件与当前网络读取参数，`CanWrite=false`；HTTP-only 设备可被扫描发现。
  - 四品牌均为 **P0 只读**，`CanWrite=false`；改池/重启/点灯/功耗模式返回“只读驱动（P0）暂不支持”的清晰提示，Generic 4028 只读兜底继续保留在最后。已更新群控品牌徽标、筛选按钮/计数、品牌中文名与默认密码配置（冰河可填自定义 HTTP 登录密码）；Jasminer 诊断额外采样原始 `groupctrl/summary/pools`，IceRiver 诊断额外采样脱敏的 `/user/userpanel` 会话响应，通用诊断增加 `devs/devdetails`。
  - 使用公开原厂/开源协议资料与 httptest/mock TCP 测试覆盖（含非目标品牌拒绝、速率单位换算、只读能力/凭据不泄露、IceRiver 登录会话与匿名只读、驱动注册顺序）；**未在真实样机验证，暂不开放写入**。这是“先只读遥测与诊断”的第一批落地，后续再按批次加 Bitdeer/Auradine、固件生态及更多旧品牌。

## v1.3.0

- Upgraded miner fault diagnosis export to an AI-ready ZIP bundle (`GET /api/fleet/diagnose` default `application/zip`; optional `symptom`; `format=json` retained):
  - Bundle contains `README-AI.md` (symptom, file guide, WhatsMiner log-role explanations and staged analysis instructions), `report.json` (latest snapshot, live 4028/HTTP samples, log manifest/errors) and sanitized `logs/<brand>/...` files.
  - **WhatsMiner** downloads the complete official log package via encrypted v2 `download_logs` with `get_token` authentication. Parses JSON header + length-prefixed binary stream even when header/binary are coalesced or split, rejects truncation/empty/oversize streams (32 MiB wire limit), and handles tar.gz/zip/plain-text archives. The official tool package logs are all exported when present: `system.log`（系统/网络事件）、`miner.log`（btminer 算力/矿池/重启主日志）、`power.log`（电源/功耗/温控）、`upfreq_test.log`（调频/升频）、`api.log`（API/权限/Token）。
  - **Antminer** attempts current/history logs via Digest CGI (`log.cgi`/`hlog.cgi`) best-effort; **Avalon** has no reliable log API and reports status plus a clear “日志未导出” reason. Failed/unavailable logs never discard the status report.
  - Diagnostics additionally queries WhatsMiner `status`/`get_error_code`/`get_psu`/`get_miner_info`, Antminer HTTP stats/pools/PSU/network endpoints. Text logs are redacted for password/passwd/pass/pwd/secret/token/API key/PSK/Authorization/Cookie and embedded URL passwords; unknown binary payloads are never copied into the bundle. Limits protect memory (32 MiB/file、64 MiB total、64 entries).
  - Drawer button now asks for an optional symptom description and warns that WhatsMiner full log collection may take tens of seconds.
- Pool defaults & clearing:
  - Batch pool modal now always resets on open: pool 1 prefilled from the first selected miner, pools 2/3 URL/worker/password are all blank. UI notes that only pool 1 is recommended and blank backup slots clear old values.
  - Avalon `SetPools` now always writes all 3 slots (empty URL/user/password for omitted slots), so leaving pools 2/3 blank truly clears old failover pools like Antminer/WhatsMiner already did.
- Local mapping modal copy clarified: local listen IP is an IP of the computer running the client (prefer physical NIC / recommended chip), not the miner IP; `0.0.0.0` listens on all local interfaces. Quick chips now distinguish recommended/other local IPs.
- Added regression coverage for WhatsMiner log framing/truncation/permission errors, redaction and ZIP contents, failure-tolerant diagnostics, Antminer log CGI, client ZIP/JSON endpoint and Avalon 3-slot clearing.

## v1.2.0

- Added LAN network inventory and per-brand network configuration to the client miner fleet (`internal/miner/network.go`, drivers, `internal/web/client_fleet.js`):
  - Fleet rows now flag when the primary pool worker suffix does not match the miner IPv4 address. Canonical suffixes `{ip4}`, `{ip3}x{ip4}`, `{ip_x}` and `{ip}` are recognized (optional leading zeroes, x/X); the worker suffix, expected IP suffixes and a dedicated "IP/后缀不一致" filter/count are shown so operators can review without guessing.
  - Snapshots now carry observed network state (`network.mode`, IP, netmask, gateway, DNS, hostname). The UI labels **静态IP / DHCP / IP未知** and shows full details in the miner drawer.
  - Added `POST /api/fleet/miners/network` with strict IPv4/子网掩码/网关同网段/广播地址/DNS 数量与主机名校验, per-miner confirmation, disconnect/reboot warnings, and no automatic ledger-IP rewrite for a changed static address.
  - Brand capability matrix (`network_capabilities` in `/api/fleet/state`): **Antminer** reads `get_network_info.cgi` (falling back to `get_system_info.cgi`) and writes `set_network_conf.cgi` via Digest (静态/DHCP, IP/掩码/网关, 1 DNS, 主机名, 无需额外重启指令); **WhatsMiner** reads `get_miner_info` and writes encrypted `net_config` (静态/DHCP, IP/掩码/网关, 最多 2 DNS, 主机名, 自动重启); **Avalon** supports `ascset` ip/static|dhcp + dns writes (最多 2 DNS, 新语法失败回退旧 s/d 语法, 自动请求重启) but official firmware does not provide reliable network readback, so its mode is shown as unknown rather than guessed; **Generic CGMiner** remains read-only/unknown.
  - CSV export now includes network mode, mask, gateway, DNS, hostname, worker suffix and suffix/IP consistency. Added table-driven validation, suffix matching, manager dispatch and mock TCP/HTTP Digest regression tests (`internal/miner/network_test.go`, `internal/client/fleet_network_test.go`).

## v1.1.2

- Fixed the client's passwordless WhatsMiner Web UI reverse proxy (`internal/client/fleet_webproxy.go`, `internal/client/http_api.go`) returning `{"error":"未知接口","ok":false}`:
  - Rewrote root `<base href="/">` and remaining root-relative attributes so miner LuCI static files, AJAX calls and dynamic navigation stay inside `/api/fleet/webproxy/<ip>/` (including custom console base paths).
  - Propagated same-origin Referer for proxied pages and redirected escaped root-relative requests (including top-level navigation and POSTs) back under the per-miner proxy with HTTP 307 instead of letting them hit the client console API.
  - Namespaced upstream cookies per miner, forced `Path=/; HttpOnly`, and filtered cookies before forwarding so sessions survive escaped-request recovery without leaking the console session or other miners' cookies. Removed restrictive upstream `no-referrer` policies/meta tags for proxied pages.
- Fixed inaccurate WhatsMiner power-mode telemetry while the miner is idle/suspended (`internal/miner/driver_whatsminer.go`):
  - Reads the plaintext `status` command and treats `mineroff`/`btmineroff` or `power_mode` sleep/off as `sleep`, overriding the stale `Power Mode` still reported by `summary`.
  - Supports Msg-wrapped, top-level and legacy SUMMARY status shapes while retaining summary mode as a fallback for older firmware; updated the client fleet UI to show `-` rather than assuming `正常` when a mode is genuinely unknown.
- Added regression coverage for WhatsMiner status shapes, stale summary after power-off, LuCI root-path rewriting, namespaced cookie round-trips, escaped-request 307 recovery and custom console base paths (`internal/miner/miner_test.go`, `internal/client/fleet_webproxy_test.go`).

## v1.1.1

- Highlighted the core 2-in-1 product positioning (**"Encrypted Tunnel + Multi-Brand LAN Miner Fleet in One ~7 MB Zero-Dependency Binary"**) in `README.md`, adding a head-to-head comparison table against fragmented multi-tool setups and a complete Merged Mining (`AuxPoW`) & Dual Mining architecture and configuration guide.
- Expanded built-in F2Pool active PoW mainchain presets from 10 to **17 coins** (`BTC`, `FB`, `BCH`, `LTC`, `CKB`, `ETC`, `ETHW`, `CFX`, `KAS`, `ALPH`, `ALEO`, `ZEC`, `DASH`, `SC`, `QUAI`, `PRL`, `QTC`), excluding delisted F2Pool pools (`RVN`, `HNS`, `IRON`, `ZEN`, `KDA`, `SPACE`, `NEXA`):
  - Added Fractal Bitcoin (`FB`) standalone SHA-256d pool to dynamic `mining.suggest_difficulty` high-difficulty alignment in `internal/proxy/splitter.go` alongside `BTC` and `BCH`.
  - Automatically exempted pure wallet-address mining coin Siacoin (`SC`) from account-based built-in service fee resolution in `internal/config/devfee.go` so `sc.f2pool.com` never receives an F2Pool account username.
  - Updated `server.html` currency selector with merged-mining ecosystem annotations (`LTC + DOGE/BELLS/LKY/PEP/JKC`, `BTC + FB/ELA/NMC`) and F2Pool subaccount bonus-coin payout address reminders.
- Natural local LAN IP integration for client port mappings (`internal/miner/types.go`, `internal/client/http_api.go`, `internal/web/client.html`, `internal/web/client_fleet.js`):
  - Upgraded `DetectLocalLANIP()` / `DetectLocalLANIPs()` to prioritize the kernel's primary outbound private IPv4 route ahead of WSL / Hyper-V / Docker / VMware virtual adapters and exposed them in `/api/status`.
  - Pre-filled the detected local LAN IP automatically when adding a new local port mapping in `client.html` with one-click NIC / `0.0.0.0` selector chips, live `stratum+tcp://<LAN_IP>:<Port>` preview, and direct `<LAN_IP>:<Port>` display + one-click copy in the mappings table.

## v1.1.0

- Added zero-dependency multi-brand LAN miner fleet management (`internal/miner`, integrated into `tunnel-client` and `internal/web/client_fleet.js`):
  - Full drivers for Antminer (including S21e Hyd / S21 Pro / L9 power measurement & model-efficiency power estimation), WhatsMiner (including API v2 / 2.2.3 hydro telemetry), Avalon (including 1566HA / 15xHY hydro average & peak temperature threshold calibration), and generic CGMiner port-4028 fallback.
  - Concurrent subnet discovery, auto-polling, anomaly quick-filters (high-temp, zero-hash, chain fault, offline), batch pool switching with worker template preview, LED blink locator, reboot/power-mode control, rack tags, CSV export, and persistent state migration.
- Added local passwordless miner Web UI reverse proxy (`/api/fleet/webproxy/<ip>/` in `internal/client/fleet_webproxy.go`) with private-LAN anti-SSRF guardrails, seamless Antminer HTTP Digest pass-through, one-shot auto-fill for WhatsMiner/Avalon login forms, and hierarchical "brand default + model/CIDR override" credential management.
- Added native windowless Windows GUI + system tray mode (`-H=windowsgui`, pure Go Win32 API in `cmd/tunnel-client/tray_windows.go`):
  - Crisp DPI-aware tray icon loaded from embedded `client_favicon.ico`, single-instance per-port mutex (re-launching opens the browser cleanly), left-click console open, right-click menu (open console / view log / open data folder / graceful quit), `TaskbarCreated` auto-recovery, and CLI parent-console attachment (`-version`, `-update`, `-rollback`, `-no-tray`, `-no-open`).
  - Added 5-size HD `client_favicon.ico` and Windows EXE icon resource (`cmd/tunnel-client/rsrc_windows_amd64.syso`).
- Upgraded both client and server Web consoles to a unified widescreen layout with a header theme capsule supporting Light/Dark × 3 skins (**Morandi / Frost White / Titanium**).
- Separated server 0.2% built-in software service fee worker naming (`dev_{client_wallet}`) from rule split-fee workers (`{client_wallet}`), extended `resolveWorkerTemplate` in `internal/proxy/splitter.go` to support prefixed/suffixed placeholders with port-level convergence and 32-char safe truncation, and sealed built-in service fee parameters with AES-256-GCM + HMAC-SHA256 startup integrity verification (`internal/config/devfee.go`).

## v1.0.15

- Added zero-dependency two-factor authentication (2FA / RFC 6238 TOTP) for the server
  management panel:
  - Implemented standard RFC 6238 TOTP (`internal/crypto/totp.go`: HMAC-SHA1, 30s period,
    6-digit codes, ±1 time-step tolerance, constant-time comparison, and single-code
    anti-replay via persisted `totp_last_step`), 8 one-time recovery codes stored strictly
    as SHA-256 hashes, and a pure Go offline ISO/IEC 18004 SVG QR code encoder
    (`internal/crypto/qrcode.go`, zero external CDN or third-party dependencies).
  - Added backward-compatible `omitempty` 2FA fields to `WebConfig`, protected setup/enable/
    disable endpoints (`/api/2fa/setup`, `/api/2fa/enable`, `/api/2fa/disable`), and two-step
    2FA/recovery login verification integrated with `LoginLimiter` brute-force lockout.
  - Added 2FA dynamic code input to the server login view and a 2FA management card
    (offline QR binding, one-time recovery code copy/download, and disable flow) to the
    server settings page (`internal/web/server.html`).
  - Added `-reset-2fa` emergency CLI flag to `aerotunnel-server` to disable 2FA locally
    when an authenticator device is lost.
- Upgraded wallet/worker hot-replacement into a multi-rule + legitimate wallet whitelist
  shield (`hot_replace_rules`, `hot_replace_whitelist` with full legacy compatibility) to
  block hidden devfee backdoors in third-party miner firmware: whitelisted wallets pass
  through untouched while recording per-connection and per-miner-IP ownership (with shared
  NAT ambiguity protection), automatically returning intercepted firmware backdoor logins
  directly back to the affected customer's own wallet (or fallback rule when unknown).
- Updated new forwarding rule default protocol in `server.html` to `ATTP-Z` compressed
  encrypted tunnel (`attp_z`), while keeping legacy config compatibility intact.
- Refined product branding and descriptions to **AeroTunnel Mining** across Web consoles,
  default config titles, and `README.md`, highlighting encrypted mining-pool relay,
  miner firmware backdoor shielding, and supported PoW coins (BTC, LTC, DOGE, ETC, KAS,
  BCH, ZEC, DASH, ALPH, PRL, QTC).

## v1.0.14

- High-concurrency memory and CPU optimizations for 5,000+ miner deployments:
  - Reduced initial Stratum scanner buffers in `internal/proxy/splitter.go` from 64 KB to
    4 KB (retaining 512 KB max dynamic growth) and copy buffer pools in `manager.go` /
    `client/engine.go` from 32 KB to 8 KB, cutting live heap footprint by ~58% (~900 MB
    saved at 5,000 concurrent sessions) and reducing P95 share RTT under load.
  - Pooled `MuxStream.Write` frame buffers (`sync.Pool`), switched `TunnelConn.readRawFrame`
    to in-place AEAD decryption with reusable receive scratch buffers, and capped idle
    per-stream read buffers in `internal/crypto/mux.go`.
  - Replaced full-session slice copy + sort in `/api/overview` with zero-sort
    `Manager.OverviewStats()` (2 allocs / ~1.7 ms at 5,000 miners).
  - Added server-side filtering and pagination (`page`, `page_size`, `q`, `rule_id` /
    `mapping_id`) to `/api/sessions` on both server and client, on-demand session loading
    for expanded port rows, and pagination controls in `server.html`.
  - Added reproducible Go concurrency stress benchmark (`scripts/bench/main.go`).

## v1.0.13

- Added zero-dependency one-line self-update and rollback (`-update`, `-rollback`,
  `-update-url`, `-update-proxy`, `-update-force`, `-update-no-restart`) to both
  `aerotunnel-server` and `aerotunnel-client` via shared `internal/updater`: downloads
  the matching release bundle, enforces SHA-256 verification, extracts the matching
  architecture binary, backs up the old binary (`.bak-<timestamp>`), atomically swaps
  without touching `data/`, and auto-restarts systemd / OpenWrt / Windows scheduled task.
- Added `/api/update/check` to server panel and copyable one-line update modals to both
  server and client Web consoles.
- Added remote one-line upgrade scripts `scripts/update.sh` (Linux/OpenWrt) and
  `scripts/update.ps1` (Windows) and bundled them into GitHub Release assets for upgrading
  legacy deployments.

## v1.0.12

- Port-level disconnect fee-credit bank (`feeCreditBank`): unserved fee time from short-lived
  miner connections that disconnect before their scheduled fee window is now preserved at the
  port level and smoothly claimed (up to 1x nominal slice per cycle) by active sessions on the
  same port; zero-work probe connections do not accrue credit.
- Dynamic in-place fee difficulty alignment: persistent BTC/BCH fee sockets now send an updated
  `mining.suggest_difficulty` hint during background upkeep / 3s pre-warm once the primary
  session's VarDiff ramps up, eliminating 8192-diff share floods and `stale-work` burst rejects
  on high-hashrate ASICs without closing the persistent fee socket.

## v1.0.11

- Client console port mapping drill-down: click any local listening mapping row to expand
  live connected miners with their real LAN IP (`miner_ip`), passively extracted Stratum
  worker name, online duration, and traffic; supports sorting by LAN IP (IPv4 numeric order)
  and worker name.
- Server console port forwarding drill-down: added clickable worker-name header sorting
  (ascending / descending / default hashrate order).

## v1.0.10

- Port-level single fee worker ID (`<subaccount>.<client_subaccount>`): all sessions on one
  forwarding port now converge `{client_wallet}` to that port's canonical customer subaccount,
  and `mining.submit` always reuses the exact authorized fee login so stray/rogue miner logins
  or short submit worker names no longer spawn extra workers on F2Pool.
- Server console no longer lists dedicated compatible-mode fee sessions as extra miners and
  removes the `分账中` badge from customer miner rows.

## v1.0.9

- Client package names now include the version, e.g.
  `AeroTunnel-Client-Windows-x64-v1.0.9.zip`.
- Added `升级说明.txt` / `docs/UPGRADE.md` covering safe upgrade, rollback,
  data preservation, and the expected short miner reconnect.
- Windows installer now requests UAC elevation automatically when registering or
  unregistering the logon scheduled task.
- Added versioned release manifest and checksum generation for GitHub Releases.
- Unified server/client display version at 1.0.9.
- Client console now checks the release manifest for a newer version (at most once
  per day, or manually via "检查更新") and shows a link to the release notes. It
  never downloads or replaces binaries automatically.
- Added Linux/OpenWrt client upgrade option (`6. 升级客户端（保留 data）`) with
  automatic binary backup and service restart.
- Added CI (Linux + Windows) and tag-driven GitHub Release workflows.

## v1.0.7

- Server panel port drill-down: expand a forwarding rule to list its online
  miners, hashrate, latency, shares, fee shares, and traffic.
- Frontend refresh preserves expanded rows.

## v1.0.6

- Added embedded favicon under the panel base path; root `/favicon.ico` remains 404.
- Windows client package fixes: UTF-8 without BOM for `.bat` files, version stamp,
  and clearer support instructions.

## v1.0.5

- Read-only integration API with `atk_` bearer keys, optional IP/CIDR allowlist,
  GET/HEAD only, disabled-by-default 404 behavior, and wallet masking.
- Added API key management card to the settings page.

## v1.0.4

- Structured reject-reason buckets, same-second fee-window collision counter,
  and fee hashrate baseline selection.
- Added regression tests for reject classification and fee-window counters.
