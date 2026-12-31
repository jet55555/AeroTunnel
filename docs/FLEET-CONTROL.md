# 服务端矿场群控 — v2.0.0（Stage A/B/C）

v2.0.0 把「站点纳管 → 脱敏库存 → 受控任务 → 逐台结果与审计」做成可闭环运行的控制面。矿机访问始终发生在矿场侧；服务端只保存意图任务，不直连矿场内网，也不持有矿机或矿池凭据。

## 1. 开放范围

> 2.0 服务端矿场管理按功能授权：ASIC 群控需要 `fleet_asic`，Windows GPU 主机群控需要 `fleet_gpu`；不限制站点/矿机/GPU 主机数量。未授权/过期时仅保留只读查看，客户端免费可作为站点/GPU 网关接入。详见 `docs/LICENSE.md`。

- Stage A：一次性站点接入码、Ed25519 身份签名、心跳与只读库存、只读刷新（`refresh`）预检/创建/派发/取消未派发任务/逐台结果、审计、持久化与重启恢复。
- Stage B：点灯（`blink_on/blink_off`）、功耗模式（`power_normal/power_low/power_sleep`）、重启（`reboot`）。按风险分级；不再要求输入确认短语（界面保留按钮确认），维护窗口仍约束中高风险动作；旧版 `waiting_confirmation` 任务仍保留取消/过期兼容。
- Stage C：机位标签（`tag`，仅站点本地台账元数据）、矿池（`set_pools`：优先站点本地模板，也支持自定义参数）、网络/IP（`set_network`，双端独立默认关闭开关 + `acknowledge_risk=true`）、网段扫描（`scan`，无矿机目标）、站点本机诊断包（`diag`，单目标）、服务端库存 CSV 导出、可选维护窗口约束。
- 仍不开放：固件写入、故障自动处置、自动排程写动作、重启自动重试、网络配置失败自动回滚/重放到未知矿机。
- 所有控制交换复用既有 ATTP/Mux 私有控制流 `targetPort=0`，不新增监听端口，不修改分账/矿池数据面/Mux 自愈，不支持明文或非 Mux 回落。**群控绑定加密隧道**：配置加载/保存时 `mux_enabled=false` 会自动清除并落盘所有远程群控/网络/GPU 本地高风险开关；本地开启远程网络、GPU 调参或 GPU 主机重启前也会拒绝非 Mux 配置；客户端控制流仅接受 `route=mux`，服务端非 Mux 的 `targetPort=0` 连接仅作为加密探针，不进入控制路由。

## 2. 纳管与身份

1. 管理员在服务端「矿场群控 → 站点接入」生成一次性接入码。原始接入码是 32 字节随机值，默认 10 分钟有效（可配置 1–10 分钟），只显示一次；服务端只保存 SHA-256 哈希。
2. 在对应站点客户端本地控制台「ASIC群控 → 服务端接入与模板」子页签输入接入码（v2.0.9 起原「矿机群控」与「服务端群控接入」合并，旧 `control` 视图自动落到该子页签）。客户端本地生成 Ed25519 密钥对，在加密 Mux 内提交接入码、公钥和持有私钥的证明。
3. 服务端校验一次性接入码和证明，生成随机 `agent_id`，绑定站点、保存公钥，并返回带服务端签名的纳管响应。客户端固定服务端 `server_id` 与 Ed25519 公钥，之后每个响应都先验签。
4. **纳管成功不会自动开启远程群控**。`remote_control_enabled` 默认 `false`，必须在客户端本地控制台显式开启。`client-config.json` 只保存开关和轮询间隔（默认 10 秒）；私钥单独保存在数据目录的 `control-agent.json`（0600，Windows 使用当前用户数据目录权限）。
5. 网络/IP 远程配置还有第二个默认关闭的本地开关 `allow_remote_network`；服务端另有独立默认关闭的 `fleet_network_enabled`。只有双端都开启时，代理库存才上报 `can_set_network=true`，预检/最终执行才可能通过。

### 每次控制交换

1. 客户端在同一短 Mux 流发送 `challenge` 请求（仅 `agent_id` + `request_id`）。
2. 服务端返回带服务端签名的一次性 32 字节 challenge（有效期 30 秒）。
3. 客户端验证会话仍有效后，在同一流上发送 `sync` 或 `unenroll` 签名请求。签名输入为规范化的 `type / agent_id / challenge / request_id / SHA-256(payload)`，域分隔为 `aerotunnel-fleet-control-client-v1`。
4. 服务端按 `agent_id` 查找公钥验签，并检查 challenge 完全一致。challenge 只存在当前处理流内、不可跨流复用，因此不依赖客户端时钟或持久递增 sequence。
5. 服务端所有响应（含错误）用持久化 Ed25519 服务端私钥签名，域分隔 `aerotunnel-fleet-control-server-v1`；客户端用纳管时固定的服务端公钥验证。

管理员撤销立即阻止该代理获取新 challenge；客户端本地解除纳管先停用并清除本地私钥/回执，同时尽力发送 `unenroll` 通知；若通知失败，必须由管理员在后台再次撤销。新客户端遇到旧服务端（旧 FaultHub 返回的普通 ack）会识别为不支持并停止群控轮询，原故障上报不受影响。

## 3. 协议兼容（Mux targetPort 0）

- 旧 `aerotunnel-agent-fault-v1` 快照仍按 v1.6.17 原样进入 `FaultHub`，校验、过期、持久化与页面不变。
- 带 `protocol: aerotunnel-fleet-control-v1` 的信封才进入 `FleetControlHub`；未知或损坏的控制信封被拒绝，不会写入故障汇聚。
- 旧服务端把新信封当普通故障快照解析会拒绝且不改状态；新控制代理识别后停用群控，不会回退到其他通道。

## 4. 库存、任务与持久化

- 库存上行含白名单遥测：IP、MAC、品牌、型号、固件、状态、算力、额定算力、功耗/模式、温度、运行时长、标签、可写/刷新/点灯/功耗/重启/改矿池/改网络/标签能力标记和更新时间；以及脱敏主矿池摘要（首个矿池 URL 与按矿池用户名派生的矿工名模板，可能含钱包前缀，绝不含矿池密码）和最近观测网络配置摘要（模式、IP、掩码、网关、DNS、主机名），仅管理员鉴权接口返回并随 `inventory.json` 0600 持久化，用于同币种默认值与固定 IP 表单预填。网络/矿池摘要不写入审计、任务参数预览或库存 CSV；本地凭据、原始厂商证据与日志仍不上报。旧客户端不发送新字段时按空值兼容。
- 心跳节拍 10 秒；超过 45 秒无心跳为离线。离线代理的库存明确标为缓存；离线/撤销代理不可选作新任务目标。
- 单任务最多 100 台、有效期 10 分钟（扫描无目标）；同一代理同时仅一个活动任务。创建使用 `Idempotency-Key`（8–100 个安全字符）；同键同内容返回原任务，同键不同内容返回 `idempotency_conflict`。包含敏感参数的动作用原始参数摘要，模板/标签/扫描等使用验证后的规范摘要。
- 状态：`waiting_confirmation → queued → dispatched → running → succeeded | partial | failed`，另含 `cancelled / expired / interrupted / unknown`。
- 风险分级：`low`（refresh、点灯、标签、扫描、诊断）；`medium`（功耗模式，按钮确认、无需输入确认短语，仍受维护窗口约束）；`high`（重启、改矿池、改网络，无需输入确认短语；改网络仍需 `acknowledge_risk=true`）。
- 所有新动作直接进入 `queued` 并等待站点下一次同步领取；接口仍兼容旧版 `waiting_confirmation` 任务的 `POST /operations/{id}/confirm` 处理；缺少必要风险勾选不会创建网络任务。维护窗口对中高风险动作的创建继续保持门禁。
- 客户端收到任务后先把 `running` 回执原子落盘，再告知服务端，之后才调用本地执行器。终态结果同样先落盘后上报，只有收到服务端确认才删除回执。重复派发同一 `operation_id` 只返回/上报原结果，不再执行。进程重启时已落盘的 `running` 回执转为 `interrupted` 上报，不盲跑。
- 本地执行器再次检查：远程启用、本地无活动批量任务/扫描、目标存在、可写能力、网络独立本地开关等；服务端预检只作 advisory。执行成功/失败/跳过逐台上报，原始驱动/HTTP 错误只写站点本地日志，服务端只收泛化原因。
- 批量写动作等待站点既有 `miner.Manager.StartBatchAction` 批次结束再汇总逐台结果；不自动重试。矿池使用 `StartBatchPools`；网络使用 `StartBatchNetwork`（沿用现有品牌能力矩阵，未开启本地开关或未验证品牌直接拒绝）。
- 服务端持久化目录 `data/fleet-control/`（0700）：`sites-agents.json`（站点/代理/公钥/接入码哈希/服务端签名身份）、`inventory.json`、`operations.ndjson`（任务状态与审计事件日志，支持截断尾行恢复、条数/90 天保留与压缩）。文件 0600。原始接入码、客户端私钥、矿池凭据与原始日志不落服务端。
- **敏感参数**：自定义矿池载荷与网络/IP 载荷不写 `params` 明文；服务端用持久化 Ed25519 seed 派生的 AES-256-GCM 密钥加密为 `sealed_params` 后随任务日志持久化，只在下发给已纳管代理的加密 Mux 派发时解密。任务终态/取消/过期后清除密文。管理员任务视图只返回 `params_preview`（如矿池槽位数、网络模式、是否脱敏载荷），不含矿池密码、钱包/矿工名模板、目标新 IP。服务端审计不写这些内容。
- 管理员 API 均复用既有会话鉴权，只交给管理员路由，不开放给 `/api/v1` 只读 API key：
  `GET /api/fleet-control/overview`、`agents`、`miners`、`operations`、`operations/{id}`、`audit`、`settings`、`export.csv`；
  `POST /api/fleet-control/agents/enroll-token`、`agents/{id}/revoke`、`operations/preflight`、`operations`、`operations/{id}/cancel`、`operations/{id}/confirm`、`settings`。
- `export.csv` 在服务端内存中把已上报库存导出 UTF-8 BOM CSV，只含站点/代理/白名单遥测/能力/标签字段；不触发任何矿机访问，不包含矿池或网络凭据。

## 5. 本地开关与状态

- 本地接口（受现有客户端控制台鉴权保护）：`GET /api/control-agent/status`、`POST /api/control-agent/enroll`、`POST /api/control-agent/enabled`、`POST /api/control-agent/network-enabled`、`POST /api/control-agent/unenroll`。
- 本地矿池模板接口：`GET/POST /api/control-agent/pool-templates`、`POST /api/control-agent/pool-templates/delete`。模板保存在客户端数据目录 `control-pool-templates.json`（0600），只保存本机；状态 API 只返回模板 ID/名称，服务端同步也只接收 ID/名称摘要。**保存后密码不回显**，更新同一模板而密码留空则保留旧密码。
- `GET status` 只返回纳管/启用状态、`allow_remote_network`、标识、心跳/成功时间、待确认回执计数与脱敏错误；不返回私钥、公钥原文、接入码或矿池密码。
- 暂停在本地立即生效，停止领取新任务；已开始的刷新/批量动作会收尾并如实上报，不伪报取消。高风险写动作不自动重试；重启不会在状态未知时重放。
- 服务端「矿场管理」统一页签整合只读「故障监测」与受控群控，提供概览 KPI、站点接入、纳管库存、动作下拉（刷新/点灯/功耗/重启/标签/矿池/网络/诊断/网段扫描）、按钮确认、任务确认/取消（兼容旧待确认任务）、任务详情与脱敏参数预览、审计、库存导出、服务端网络开关与维护窗口。矿机库存表格横向铺满并采用紧凑行，提供行内「矿池 / IP」快捷入口；「修改矿池」与「设置固定 IP」使用原生对话框（含移动端适配），支持常用矿池目录、同币种默认值、站点本地模板、能力过滤、当前网络摘要预填、一键沿用当前 DHCP 并设为固定 IP、冲突校验。站点本地「服务端群控接入」面板（标题版本随客户端版本显示）提供启用、网络高风险开关、本地矿池模板新增/编辑/删除；模板表单逐字段说明（模板名称、矿池地址、矿工名/钱包模板及占位符、矿池密码），保存后的模板以详情卡片展示模板 ID、矿池地址、矿工名模板、密码状态（已设置/未设置，不回显）与矿池槽位数量；编辑复用既有本机接口且密码留空保持原密码。
- 网络开关：服务端 `fleet_network_enabled` 默认 false（配置/`/api/fleet-control/settings` 可切换）；客户端 `allow_remote_network` 默认 false（本地面板可切换）。站点本地开关关闭后，库存能力上报为不可改网络，服务端预检不可用；即使绕过预检，客户端最终执行仍拒绝。
- 维护窗口：`fleet_maintenance_window_enabled/start/end` 默认关闭，使用**服务器本地时间**（可跨午夜），只约束中高风险动作（功耗模式、重启、矿池、网络/IP）的创建/确认；不自动排程、不自动确认、不自动重试。低风险刷新/点灯/标签/扫描/诊断不受限。远端网络操作在页面上提交即视为已知晓可能短暂失联风险（接口仍要求 `acknowledge_risk=true`）。
- 网段扫描：目标列表为空，参数为 1–8 个 IPv4/CIDR；站点调用既有 `StartScan` 并等待结束，结果只回传计数/成功状态，不把发现的矿机自动加入任何任务。
- 诊断包：单目标，症状可选（最多 120 字）；站点调用既有 `BuildDiagnosticBundle`，生成成功后保存在**站点本机** `control-artifacts/diag-<opID>-<ip>.zip`（0600，单包上限 16 MiB）。服务端任务结果只回传大小/泛化错误，不把 ZIP 上传到服务端。管理员如需分析，请从站点本机授权取得该文件。
- 矿池自定义参数使用现有加密 Mux 下发并在站点内存解析；不写入客户端回执/状态文件、日志或服务端审计。标签只写本地台账元数据并随库存上报，不访问矿机写接口。

## 6. 验收与回归

- `internal/fleetcontrol/*_test.go`：固定签名向量、各字段/载荷篡改、服务端响应验签、目标/库存规范化、汇总终态。
- `internal/server/fleet_control_*_test.go`、`control_stream_router_test.go`：一次性/过期/重放/错签名/撤销；任务生命周期、幂等、离线、过期、失联未知、逐台部分成功；Stage B 确认/风险/能力/过期；Stage C 标签/扫描/诊断/导出、矿池自定义参数密文与审计/视图不留明文、模板引用、网络默认关闭/风险勾选/IP 冲突、维护窗口创建/确认门禁；存储 0700/0600、重启、截断尾行、写盘失败不误报成功、审计定界；管理员 API 稳定错误码；旧故障快照兼容与新信封被旧 FaultHub 拒绝。
- `internal/client/control_agent_*_test.go`：真实回环 ATTP/Mux 端到端（纳管→本地开启→库存→预检→幂等创建→刷新/点灯/功耗/重启/标签/矿池模板与自定义参数/双端开关网络/无目标扫描/诊断包→部分成功→审计→旧 reporter 并存→重启恢复）；默认关闭、非 Mux 拒绝、旧服务端响应拒绝、回执中断不重跑、库存白名单、本地 API 鉴权/脱敏、模板密码不回显。
- `internal/miner/refresh_result_test.go`：逐 IP 成功/失败/缺失；既有汇总计数兼容。
- `internal/web/ui_server_fleet_control_test.go`：新页签/脚本契约、动作/开关/矿池模板契约、动态字段 `esc()`、时间格式与内嵌；无头 Chrome 合成数据回归覆盖刷新/功耗确认/转义/客户端开关与模板接口。
- 合并前运行完整 `node scripts/verify.js`（frontend / fmt / vet / test / build）与 `git diff --check`。测试只用临时目录、回环与合成数据，不操作真实矿机、真实站点数据或线上 VPS。

## v2.1.0 后缀与 IP 不一致提示
- 客户端本地比对主矿池矿工名后缀与本机 IP（支持 `{ip4}`、`{ip3}x{ip4}`、`{ip_x}`、完整 IP），仅上报脱敏布尔字段 `worker_ip_mismatch`（`omitempty`），绝不上传原始后缀或钱包明文。
- 服务端 `GET /api/fleet-control/miners` 支持 `pin_mismatch=1/0`（跨页 4 级置顶：0 算力 → 异常/告警 → IP/后缀不一致 → 运行正常）与 `status=ip_mismatch` 筛选；双端前端提供「后缀≠IP：置顶中 / 不使用」2 档开关（首次默认开启，按浏览器本地记忆），靛紫分组默认展开且可点击折叠，关闭时不置顶、不显示徽章与详情提示。
