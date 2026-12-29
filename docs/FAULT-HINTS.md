# 矿机「可能故障」提示与矿场集中监控（第一至三阶段）

客户端群控会依据设备只读遥测和版本化规则，在列表状态列给出简短候选，在详情抽屉展示「可能故障」卡片：**已确认现象 → 可能原因 → 建议排查 → 原始证据与来源**。它不替代厂商诊断工具，不执行自动修复，也不把推测当作确诊。

## 1. 边界与安全

- 只读：不自动重启、改池、切功耗模式、改网络、升级固件或下发任何设备命令。
- 规则仍在客户端本地计算，不调用第三方云、AI 接口或新依赖。v1.6.16 起，启用 Mux 时客户端默认每 60 秒通过**用户已配置的 AeroTunnel 加密隧道控制流**向自己的 AeroTunnel 服务端上报脱敏故障摘要；这是同一条产品链路的服务端集中监控，不是公共云。可在客户端配置 `"disable_fault_report": true` 关闭，或调整 `"fault_report_interval_sec"`（15–3600）；非 Mux 客户端自动跳过。详细字段见第 7 节。
- 不把密码、token、钱包/矿工名、矿池 URL 写入故障报告；报告只含设备型号/固件、状态枚举、温度/功耗等读数和厂商原始码。
- 自动采集的故障证据与判定结果不写入 `fleet-state.json`（短时推断计数仍只在内存，关闭或重启客户端会清空，重启后需重新积累连续样本）；只保留 `last_success_ts` 和源遥测。人工在详情卡主动回填的“实际处理原因”分类仍以 `fault_outcomes` 写入 `fleet-state.json`（最多 500 条，仅枚举与设备/规则摘要标识，不含备注/日志/凭据）。v2.0.8 起客户端另维护独立的近期故障缓冲/离线队列 `data/fault-history.ndjson`（仅结构化脱敏摘要，默认保留 14 天，可通过 `fault_history_retention_days` 配置 7–30 天），上报成功后不清除本地近期缓冲，仅将事件移出离线待确认队列。
- 未知厂商码只保留原始字段和值，**不猜测释义**。

## 2. 分层

| 层 | 位置 | 职责 |
|---|---|---|
| 共享模型/规则 | `internal/fault` | 零依赖纯标准库：`Input` 结构化证据、规则目录 `CatalogVersion`、`Analyzer`、`Report/Brief` JSON。未来服务端可直接引用，不依赖矿机驱动/HTTP/页面。 |
| 边缘采集转换 | `internal/miner/fault_signals.go`、`fault_analysis.go` | 驱动读取只读遥测并提取可选字段、厂商原始码；将快照转为 `fault.Input`。 |
| 群控集成 | `internal/miner/manager.go`、`types.go`、`fault_outcome.go` | 成功轮询后评估；首次失败标记旧报告 stale，第二次连续失败转离线并清除旧码展示；配置热更新仅重算不增加样本计数。状态接口只带紧凑 `primary_fault` / `fault_count`。人工实际原因分类保存在 `fault_outcomes`（最多 500 条，重启保留），不影响当前判定。诊断包 `report.json` 附带 `fault_analysis` 供前后对照。 |
| 本地只读接口 | `GET /api/fleet/faults?ip=<矿机IP>` | 返回 `ok/ip/generated_at_ts/fault`，`fault` 为带 schema/catalog 版本的完整 `fault.Report`；缺参 400、未知 IP 404，不触发设备请求。 |
| 本地回填接口 | `POST /api/fleet/faults/outcome` | 仅接受 `{ip, actual_category}`（严格 JSON，字段/枚举校验，4 KiB 上限）；保存人工实际原因，未知 IP 404，不执行设备操作、不自动改规则。 |
| 客户端展示 | `internal/web/client_fleet.js` | 列表状态列候选提示；详情异步加载卡片，所有文本 `C.esc` 转义，时间走 `ts`/`fmtStamp`；卡片内可展开选择实际处理原因并保存，成功/失败状态通过 `textContent` 显示。 |
| 客户端上报 | `internal/client/fault_reporter.go` | v1.6.16：启动后约 5 秒首次上报，之后按周期读取本机台账/内存报告构造 `AgentSnapshot`；通过 `internal/crypto` Mux 的私有 `targetPort=0` 逻辑流发送，读服务端确认；失败只记录状态并按周期重试，不触达矿机。 |
| 服务端汇聚 | `internal/server/fault_hub.go`、`tunnel_listener.go`、`fault_api.go` | Mux 回调拦截逻辑流 0（不转发上游），每流限 8 MiB/截止 20 秒，校验 schema/agent/IP/枚举/字段长度后入库；按 agent 保存最新快照（上限 1024 个代理、每代理 5000 矿机），实际原因去重后全局最多 20000 条；每矿机报告最多 32 条 finding/32 条 fact、字符串裁剪；超过 5 分钟未收到新摘要自动标历史。 |
| 服务端页面/API | `internal/web/server.html`、`internal/web/server_fault_control.js`、`GET /api/faults`、`GET /api/faults/detail?agent_id=&ip=`、`GET /api/faults/history`、`GET /api/faults/history/stats`、`POST /api/faults/manual`、`GET /api/faults/history.csv` | 管理后台会话鉴权后的「故障监测」页签：默认仅列当前活跃故障矿机，行内展开 90 天单机时间线与最近人工确认；「历史故障与人工记录」视图提供近 30 天高频复发榜、人工确诊分布、事件明细/按矿机聚合、筛选分页与手动登记实际故障弹窗；所有动态字段 `esc()`，时间 `fmtClock/fmtStamp`。无写入矿机、重启、改池或命令下发入口（手动登记仅保存运维记录）。 |

## 3. 当前分类与置信度

- 分类（稳定英文 ID）：`connectivity` 离线/连接、`cooling` 散热/水冷、`hashboard` 芯片/算力板、`power` 电源/供电、`config` 配置/待配置、`network` 网络/矿池、`performance` 算力/性能、`firmware` 固件/模式、`unknown` 未知错误码。
- 严重度：`error` / `warn` / `info`。未配置矿池为 `info` 的「待配置，不是硬件故障」，不归入零算力硬件异常。
- 置信度：`reported`（设备明确回报或直接测量）、`likely`（多项遥测吻合，原因仍待排除）、`possible`（线索）。不使用未经校准的概率百分比；`rule_id/code/category` 是稳定标识，中文标题/建议是展示层内容。

## 4. 已接入的证据与规则来源

| 来源 | 当前利用 | 说明 |
|---|---|---|
| 通用遥测 | 高温、温度达阈值、进出水温差、风扇、在线板不足、零算力、明显低算力、矿池状态 | `cooling_blockage_suspected` 的散热通道受阻优先级来自现场复盘，不是概率承诺；高水温/高板温/温差须与其他证据交叉判断。 |
| 离线/采集失败 | `offline_unreachable` | 保留最后成功采集时间，stale 时只显示历史；旧厂商码/旧温度不再作为当前结论。 |
| 待配置 | `pool_unconfigured` / `pool_incomplete` / `pool_disabled` | 仅在设备明确返回过矿池列表（`pools_known`）或确认列表条目时判定；字段缺失不报「未配置」。 |
| WhatsMiner | `get_error_code` 原始码、摘要中可选的升频完成、有效芯片数、功耗上限/原值模式、可选水温别名 | `540/541/543/2050` 为现场日志经验，尚未以各型号官方文档完整核验；其他码只展示原始值。错误码额外命令默认每 IP 最多 60 秒一次且不持有共享锁做网络请求，失败不影响轮询。 |
| SealMiner（Bitdeer） | `Error Code`、非零 `PSU Error`、异常 `PM State` | 保留原始值；`E_TEMP` 仅保守标为温度相关线索；`PSU Error` 非零报告供电相关异常但不猜位定义。`Running` 与良性模式不报错。 |
| IceRiver | `online/powstate/netstate/fanstate` | 仅明确的 false 布尔进入规则；缺失字段不报。未配置/休眠时不把 `powstate=false` 报告为故障。 |
| Jasminer | summary 的 `network` 非 `connected/online` 字段 | 作为设备报告网络状态异常（`network`），保留原值；仅网络字段，不推断具体交换机/矿池根因。 |

**待校准/未覆盖**：蚂蚁、阿瓦隆、茉莉、金贝、iPollo、Auradine 等其他品牌目前走通用遥测规则，尚未逐型号映射 kernel 日志/位掩码；水冷进/出水温度只有在设备只读字段确实提供且字段别名识别成功时才显示，缺失时不会从环境温度推算。真实厂商码版本、字段名与阈值需要用脱敏现场回报/日志交叉验证后更新 `CatalogVersion` 和回归样本。

## 5. 推断与防误报

- 明确厂商码、直接测得的告警（如高温阈值、在线板不足）可立即显示；低算力、仅温差偏高的推断需同一台稳定身份连续两次评估，恢复后清零，配置仅变更不增加计数。
- 休眠/停挖直接抑制硬件故障推断（仍需先看是否待配置）。
- 矿机离线两次连续失败后切换为离线报告并标 stale；首次失败只将已有报告标 stale，不清空最后证据。
- 输出按严重度、内部优先级、置信度稳定排序；`primary_fault` 是列表唯一提示。完整报告可包含多个候选，不能让低严重度的信息挤压明确错误码。
- `BuildFacts` 只输出读数/状态/原始码，不输出凭据或钱包名；报告 JSON 不包含矿池 URL/矿工名。

## 6. 实际处理原因回填

- 入口位于“可能故障”卡片底部（存在 findings 时才显示）：人工选择“散热/水冷通道堵塞、芯片/算力板、电源/供电、未配置/配置、固件、网络/矿池、升频/性能、离线/连接、其他/未确定”之一，按钮提交到本地控制台。
- 记录 `aerotunnel-fault-outcome-v1`：当前规则/模型/固件/主要故障标识 + 实际类别 + 时间戳；不接受备注或未知 JSON 字段，避免把自由文本秘密写入台账。
- 最多保留最近 500 条，自动淘汰最旧记录；不改变显示中的判定，也不做自动“学习”或降权。后续需要按厂商/型号/规则聚合核对并人工评审后校准目录版本。
- 导出诊断包 `report.json` 新增 `fault_analysis`（`aerotunnel-fault-v1`），与原始遥测/日志一起提供；`README-AI.md` 明确将其视为可能线索而非确诊，避免把仅遥测推断或未知码当作根因。

## 7. 服务端集中汇聚与隐私边界

### 7.1 上报链路

- 客户端在 `cmd/tunnel-client/main.go` 启动 `FaultReporter`。依赖既有 `MuxEnabled`（默认开启）与已配置的 `ServerAddr/PSK`；不新增公网端口、不新增依赖、不改变普通矿池流转发。
- `fault.ControlStreamPort=0` 是保留的 Mux 私有控制流：物理握手已完成 ATTP 加密与 PSK 鉴权，服务端 Mux 回调直接交给 `FaultHub.HandleStream`，不会 dial 任何上游主机；非 Mux 的 0 仍保持原有 PING/PONG 探测语义。
- 每个周期新建一条短生命周期 Mux 流，发送一行 `aerotunnel-agent-fault-v1` JSON、读一行 `AgentAck` 后关闭；超时 15 秒。失败不影响矿机隧道数据流，也不落任何待补发秘密。

### 7.2 字段与不发送内容

- 发送：随机非秘密 `agent_id`（`ag_`+随机 hex，首次生成后保存于客户端配置）、可选运维填写的 `site_id`（最多 64 字节）、客户端版本、时间/序号、矿机 IP/MAC/品牌/型号/固件/在线状态/最后成功时间、该矿机 `fault.Report`（读数事实、findings、原始码、建议）及人工实际原因枚举记录（附规则版本、主要故障码、时间）。
- **不发送**：PSK、JWT、管理密码、矿机登录口令/cookie、矿工/钱包名、矿池 URL、原始日志、诊断包文件。上报仅在已加密的 ATTP 隧道内传输。
- 服务端会用 `agent_id` 为记录补上真实归属，拒绝路径字符/非法 IP/重复矿机 IP/非法 schema/超限数组；未知 JSON 字段被丢弃，不保存原始请求体。服务端页面与服务端持久化只保存结构化裁剪后的字段，`esc()` 负责展示转义。
- 关闭：在客户端 `client-config.json` 设置 `"disable_fault_report": true` 重启；若配置 `mux_enabled=false` 则不启用该通道。修改 `site_id` 可用于区分不同站点/机房。

### 7.3 服务端存储、接口与校验

- 服务端仅当 Web 管理面板初始化时启用 `data/fault-hub.json`（部署目录的数据文件，0600 原子写入）；加载坏版本/坏文件时告警并仅用内存，不影响隧道。文件包含最新脱敏摘要和人工回填原因，不包含客户端原始配置/凭据/日志。需要清理旧站点数据时，停服备份后删除该文件；测试全部用 `TempDir`。
- `GET /api/faults`（需管理员 Bearer 会话，未登录 401）返回 `{ok,overview}`：schema/生成时间、汇总、代理接入时间/过期状态、按非过期严重度（error→warn→info→健康→历史）排序的矿机只读视图及最近最多 100 条实际原因。超过 `FaultAgentStaleAfterMs=300000`（5 分钟）无新快照的代理及其矿机自动标记 stale，历史不纳入当前严重度统计。
- `GET /api/faults/detail?agent_id=&ip=` 返回单矿机完整脱敏报告；缺参 400、未知 404、错误方法 404；同样要求会话。不提供删除/控制/调整阈值接口。
- 服务端最多 1024 个代理、单代理 5000 矿机、单流原始摘要 8 MiB、人工原因最多 20000 条（超出裁剪最旧并重建去重索引）。不写矿机、不改变 `proxy` 分账/控制逻辑。

### 7.4 当前边界

`internal/fault.Analyzer` 仍可被未来集中分析直接复用；服务端暂未实现按现场结果自动调整规则、工单流程、专用移动端推送、自动修复或向矿机下发群控命令。已支持的可选运维 Webhook 通知见 7.5；真实设备/官方错误码校准仍需脱敏现场样本。

### 7.5 矿场故障 Webhook 通知（v1.6.17，可选）

- 复用现有运维告警的 `AlertConfig.WebhookURL` 与 `Enabled` 总开关，新增 `fault_notify`（默认 `false`，旧配置/旧请求兼容）。必须同时开启总开关、填写合法 URL 且打开 `fault_notify`；单独 `fault_notify=true` 而总开关关闭会被保存接口拒绝。设置页提供同名开关及测试通知按钮。
- 仅通知当前非历史、非过期的 `error/warn` **主要故障**（`FaultHub.ActiveFaultAlerts`）；待配置/休眠/一般 info 提示不推送，避免把未配置矿池当硬件告警。新故障首次出现立即按原有 15 秒监控节拍推送；同一活动故障不重复；每轮最多 8 条。
- 矿机恢复、报告清除、代理断联超过 5 分钟或报告进入过期状态后，发送一次“线索解除/过期”恢复通知；恢复通知不代表已自动修复，请以管理后台最新只读详情为准。同一故障恢复后受冷却时间（沿用告警设置的 `cooldown_min`，默认 15 分钟）保护，冷却期内不立刻重发。
- Webhook 失败不记为已通知，下一个巡检周期重试；恢复通知发送失败也保留待通知状态重试。通知去重状态仅在服务端内存中，重启后仍处于活动状态的故障会重新提示一次；不新增敏感持久化内容。
- 通知仅含节点标题、站点/代理 ID、矿机 IP/品牌/型号、主要故障标题/代码/规则/原始码、严重度/置信度/类别与只读建议；**不包含** PSK、密码、钱包/矿工名、矿池 URL 或日志。通知仅走管理员配置的 Webhook，不会触发任何设备或分矿操作；Webhook URL 不作为日志内容输出。
- 模拟：`internal/server/fault_alerts_test.go` 用 `httptest` 模拟 Webhook，覆盖新故障单发、持续不重复、恢复、冷却、过期、失败重试、info 排除、总开关/通知开关关闭、并发串行化和配置保存兼容。

## 7.6 故障监测改版与故障历史混合存储（v2.0.8）

### 7.6.1 存储与兼容

- **服务端权威历史 `data/fault-history.ndjson`**：位于 `fault-hub.json` 同目录（`SetFaultStore` 自动推导），NDJSON 逐行追加、文件权限 0600（目录 0700，非 Windows 校验）、每次写入 `Sync`；每行信封 `aerotunnel-server-fault-history-v1`，`kind=event|manual|manual_edit`，同 ID 后写覆盖先写（用于事件恢复关闭与人工记录更新），`manual_edit` 为不可变审计行（修改前后完整快照）不参与覆盖。加载时忽略没有换行结尾的崩溃截断尾行与坏行；内存按确定性事件 ID 去重。默认保留策略 90 天 / 最多 50000 条（事件+人工记录合计），超出或行数超过上限 2 倍（或超过记录数 2 倍 +128）时按时间裁剪并原子重写压缩（审计行随对应人工记录保留或一起裁剪）。`data/fault-hub.json` 的 `aerotunnel-server-fault-hub-v1` schema、最新快照与 `outcomes` 结构完全不变。
- **后台维护与过期开事件收口**：`FaultHub.Maintain(now)` 由 `cmd/tunnel-server` 主循环默认每 10 分钟（`server.FaultMaintenanceInterval`）调用：关闭代理最后接收时间超过 `FaultAgentStaleAfterMs`（5 分钟）或已从 hub 移除但事件最后出现超过 5 分钟的 `open` 事件（写入 `recovered_at_ts`/`duration_ms` 并追加 NDJSON）；随后按保留策略轮转/压缩历史，因此长期无新快照/写入时过期开事件与过期历史也会被收口。
- **客户端近期缓冲 `data/fault-history.ndjson`**：`aerotunnel-client-fault-history-v1`，按确定性事件 ID 去重、加载时同样恢复截断尾行；默认 14 天、最多 5000 条，`fault_history_retention_days` 限制在 7–30 天（默认 14，旧配置缺省自动补齐）；超过限长或行数上限 2 倍时裁剪最旧并按时间原子重写。`fleet-state.json` 的 `fault_outcomes` 保留不变。
- **事件批次与幂等**：`fault.AgentSnapshot` 新增 `events`（`omitempty`，每批最多 50 条 `MaxSnapshotEvents`），旧服务端 `json.Unmarshal` 自动忽略未知字段；新服务端校验后以服务端计算的确定性 ID（`fault.EventID(agent_id, miner_ip, fault_key, opened_at_ts)`，`fe_` + 24 hex）幂等 upsert，并把接受的 ID 放进 `AgentAck.accepted_event_ids`。客户端只有收到 `accepted_event_ids` 才将对应事件标记为已确认并清出离线队列；旧服务端无该字段时保留队列（受 7–30 天/限长轮转约束）并随下个周期有限重试。服务端事件批次与客户端事件批次（`origin=client`）按事件 ID 及同矿机/故障键时间窗口合并，重复上报不会产生重复历史。

### 7.6.2 事件与人工登记模型（`internal/fault/history.go`）

- **故障事件 `aerotunnel-fault-event-v1`**：`id`、`site_id/agent_id/miner_ip/miner_mac/brand/model/firmware`、`fault_key/code/rule_id/category/severity/confidence/title/summary/raw_code`、`clues`（最多 16 条结构化原始证据）、`facts`（最多 12 条遥测摘要）、`finding_count`、`observed_at_ts/opened_at_ts/last_seen_at_ts/recovered_at_ts/duration_ms/status(open|recovered)/origin(agent 侧为 client，服务端为 server)`。只保存裁剪后的结构化脱敏摘要，不含钱包/密码/矿池凭据/原始日志。
- **人工记录 `aerotunnel-fault-manual-v1`**：`mode=current|history|standalone`（绑定当前事件、关联历史事件或独立巡检）、`event_id`（独立巡检为空）、`actual_category`（复用 `fault` 9 类稳定分类枚举）、`component`（≤120 字）、`symptom_note`（≤600 字，保留换行并裁剪其他控制字符）、`disposition=fixed|observing|pending_repair|false_positive`、`operator`（首记录人，≤60 字，缺省为管理员会话用户名）、`source=server`、`revision`（新建为 1，每次编辑递增）、`updated_at_ts`/`updated_by`（最近修改时间与修改人，原 `operator` 保留）、关联的矿机/站点/代理身份由服务端根据事件或最新快照补全。`current` 模式仅允许绑定仍为 `open` 的事件；`history` 可绑定任意事件；`standalone` 不要求事件且保留用户填写/快照补全的矿机信息。编辑/追加补录采用追加写：原记录不被覆盖，新增 `manual_edit`（`aerotunnel-fault-manual-edit-v1`）审计行保存 `before`/`after` 完整快照与 `editor`；`append_note` 追加到原备注末尾（换行分隔，合计超 600 字拒绝），空字段更新不产生新版本/审计。
- **FaultHub 自动事件**：每次 `Ingest` 对比最新快照（含旧客户端不带 `events` 的上报），对非 stale 报告的每条 finding 按 `rule_id|code` 开启/更新事件（`last_seen_at_ts` 仅在变化 ≥10 分钟时落盘以减少 NDJSON 写入），finding 消失、报告转 stale 或矿机移除时关闭事件并计算持续时长；人工登记不会修改自动规则或设备。

### 7.6.3 服务端 API（均需管理员会话 Bearer/Cookie，未登录 401）

- `GET /api/faults/history?days=30&status=all|open|recovered&severity=&category=&site_id=&agent_id=&ip=&manual=any|confirmed|unconfirmed|false_positive&q=&view=events|miners&page=1&page_size=20`（也支持 `all=1`/`days=0` 全部时间、`from_ts`/`to_ts` Unix ms；`page_size` 上限 100）。事件视图返回分页 `events`（含内嵌事件字段 + 关联 `manuals`、客户端回填 `outcomes`、`manual_count`、`last_manual`、`last_outcome`、`recurrence_count`、`false_positive`）及 `standalone_manuals`（独立巡检记录）；`view=miners` 返回按 `agent_id|miner_ip` 聚合的 `miners`（事件/进行中/已恢复计数、人工/回填计数、误报计数、主因分类、最近处置/摘要、首次/最近故障时间、`current_fault`）并按事件数降序分页。`summary` 给出时间范围内的总数/进行中/已恢复/人工/回填/误报/待人工登记计数。非法 `status`/`manual`/`days` 返回 400。
- `GET /api/faults/history/stats?days=30`（或 `all=1`、`from_ts`/`to_ts`）：返回时间范围、事件总数/进行中/已恢复、人工记录/客户端回填/已确认（非误报人工 + 回填数）/误报、待人工补录事件数、`repeat_miners`（范围内同矿机 ≥2 次，含 `high_frequency` ≥3 次、主因分类、最近处置、`current_fault` 等，最多 10 台）与 `high_frequency_miners` 计数、`category_distribution`（非误报确诊分类计数与百分比，百分比按已确认总数计算）。
- `POST /api/faults/manual`：严格 JSON（`DisallowUnknownFields`、16 KiB 上限，拒绝多余 token/未知字段/非法分类/处置/绑定模式/回环 IP 或合成 mock 矿机/事件与 IP 不一致；`current` 绑定已恢复事件返回 400，关联事件不存在返回 404）；成功返回 `{ok, record}` 并追加到 `fault-history.ndjson`。
- `POST /api/faults/manual/update`：严格 JSON（16 KiB 上限，未知字段/多余 token 400），请求 `{id, actual_category?, component?, symptom_note?, append_note?, disposition?, operator?}`；省略的可选字段保持不变，`operator` 为修改人（缺省管理员会话用户名），`append_note` 追加到备注末尾并保留换行；备注合计超过 600 字/非法分类或处置 400，记录不存在 404；成功返回更新后的 `{ok, record}`（`revision` 递增、`updated_by` 为修改人），并追加新的 `manual` 行 + `manual_edit` 审计行；无实际变化时不新增版本。
- `GET /api/faults/manual/audit?id=<manual_id>`：返回该人工记录的不可变审计列表 `{ok, edits}`（按修改时间升序，每条含 `editor`/`edited_at_ts`/`before`/`after`）；缺参 400、不存在 404。
- `GET /api/faults/history.csv`：与历史列表相同筛选参数（忽略分页，导出全部匹配事件含独立巡检行），UTF-8 BOM、表头含事件/线索/遥测/人工字段/客户端回填；文本以 `csvSafeCell` 中和 `= + - @` 开头的公式注入并去除换行/控制字符。
- 既有 `GET /api/faults`、`GET /api/faults/detail`、客户端 `POST /api/fleet/faults/outcome` 与快照 `outcomes` 同步保持兼容。

### 7.6.4 前端与版本

- `internal/web/server_fault_control.js`（`go:embed`，路由 `/assets/server_fault_control.js`，`<script ...?v=2.0.8>`）提供 `window.AeroFaultControl` 与兼容的 `window.loadFaults`；`server.html` 保留 `data-fc-panel="faults"` 注入点并新增 `.afc-*` 样式（全部使用三套皮肤 CSS 变量，≤860px 折叠 KPI/网格、表格容器横向滚动，390×844 无页面横向溢出）。
- 「当前故障矿机」默认只渲染 `!stale && finding_count>0` 的行并提示已隐藏正常/历史台数；行内展开加载 `/api/faults/detail` 与单机 90 天历史，展示遥测事实条、事件时间线（自动线索、关联人工记录、客户端回填、独立巡检）、未登记提示与最近人工确认；「记实际故障」按钮打开手动登记弹窗（绑定当前/历史事件或独立巡检，分类/部件/备注/处置/操作人，前端必填校验与错误回显）。
- 「历史故障与人工记录」视图顶部展示近 30 天高频复发榜（可点击矿机过滤历史）与人工确诊实际故障分布（含误报与待补录提示），支持搜索、近 7/30/90 天/全部、状态、人工结论筛选与按事件明细/按矿机聚合切换、分页；工具栏「导出 CSV」通过带会话头的 `fetch` 下载。
- 人工记录历史表/时间线提供「编辑 / 补录」按钮：弹窗回填原记录字段（IP/绑定方式只读），支持修改分类/部件/备注/处置状态、可选追加补录与重置；保存调用 `POST /api/faults/manual/update`，成功后刷新并在界面展示版次/修改人。
- 客户端本地控制台（`internal/client/fleet_api.go`、`internal/web/client_fleet.js`）新增只读 `GET /api/fleet/faults/history?limit=&pending=&ip=&status=`（沿用客户端控制台鉴权，不返回文件路径/凭据），返回 `available`、上报器 `status`、保留策略 `policy`、`total`/`pending`/`open` 与带 `synced` 标记的事件列表；矿场群控页新增可折叠「本地故障历史缓冲与上报队列（只读）」面板，展开/刷新时读取并展示缓冲/待上报/进行中数量、保留策略、最近上报结果与最近事件（全部经 `C.esc` 与 `C.fmtStamp`）。
- 版本号：`cmd/tunnel-server/main.go`、`cmd/tunnel-client/main.go`、`cmd/tunnel-gpu-agent/main.go` 的 `AppVersion` 均为 `2.0.8`。

## 8. 验收与测试

- `internal/fault/engine_test.go`：正常/休眠、待配置不误报、离线 stale 抑制旧证据、低算力两样本防抖与配置重算不计样本、温差/高温、零算力上下文、WhatsMiner/SealMiner/IceRiver/Jasminer 原始码映射与未知码、报告隐私、schema、实际原因枚举校验。
- `internal/miner/fault_analysis_test.go`：水温字段缺失 vs 值、厂商字段桥接、错误码解析、WhatsMiner 驱动 fixture、Jasminer 网络状态、管理器摘要/详情/持久化隔离、失败后 stale→离线、实际原因枚举/未知矿机/持久化/500 条上限。
- `internal/miner/diagnose_bundle_test.go`：诊断包版本、`fault_analysis` 包含及日志脱敏。
- `internal/client/fleet_faults_test.go`：只读详情接口、紧凑摘要兼容、缺参/未知 IP、报告隐私；POST 实际原因的合法记录与严格校验（未知字段/无效枚举/未知 IP/缺失字段/超大请求）。
- `internal/server/fault_hub_test.go`：聚合摘要/严重度/过期投影、去重、持久化重载、未知 JSON 字段不落盘、非法 schema/IP/重复 IP/超限拒绝、管理 API 鉴权/校验/详情。
- `internal/server/fault_alerts_test.go`：httptest Webhook 模拟通知生命周期、冷却、失败重试、info/禁用不发送与配置兼容验证。
- `internal/client/fault_reporter_test.go`：关闭/非 Mux 边界、AgentID 持久化与快照 schema。
- `internal/client/fault_sync_e2e_test.go`：真实回环 ATTP 加密 Mux 上报端到端模拟：合成矿机台账→客户端 reporter→服务端 Hub→Overview/Detail→人工实际原因幂等同步，验证秘密/矿池字段不上行、不落服务端展示。
- `internal/web/ui_server_fault_test.go`：服务端故障页签/API 契约、只读红线与所有动态字段转义（v2.0.8 更新为检查 `server.html` 面板 + `server_fault_control.js` 抽取脚本及历史/人工弹窗 DOM）。
- v2.0.8 新增：`internal/fault/history_test.go`（确定性事件 ID、规范化与枚举校验）；`internal/server/fault_history_test.go`（快照自动开/关事件、重复快照幂等、截断尾行恢复、0600 与 90 天/最大条数轮转、客户端事件批次幂等/归属覆盖/≤50 限制、旧版无 events 快照与流式兼容、人工登记校验与关联、筛选/分页/聚合/统计/CSV 公式中和、API 鉴权与错误码、静态资源路由）；`internal/client/fault_history_test.go`（本地缓冲持久化、截断恢复、7–30 天/限长轮转、离线队列分批≤50、确定性 ID、旧服务端 ack 不清队列/新服务端 ack 清理、矿机恢复关闭事件、本地只读 `/api/fleet/faults/history` 接口）；`fault_sync_e2e_test.go` 扩展校验真实回环加密 Mux 下历史事件归档、ack 清理与敏感字段不上行；`internal/server/fault_legacy_e2e_test.go` 验证真实加密 Mux 从旧服务端（忽略 events、无 accepted_event_ids）升级到 v2.0.8 服务端的队列保留/幂等清理流程；`internal/server/fault_history_test.go` 增加定期维护（过期开事件收口与无写入轮转）、人工编辑/追加补录/审计持久化与 API 校验测试；`internal/web/client_fleet_fault_test.js` 增加本地缓冲面板转义/时间/空状态渲染用例。
- `internal/web/ui_fleet_fault_test.go`、`client_fleet_fault_test.js`（`node internal/web/client_fleet_fault_test.js`）：卡片与提示契约、回填表单、转义、置信度/时间/stale 展示、前端不解码厂商码。
- 发版前工作区根运行 `node scripts/verify.js` 全绿。
