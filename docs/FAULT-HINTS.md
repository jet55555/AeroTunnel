# 矿机「可能故障」提示（第一、二阶段基础）

客户端群控会依据设备只读遥测和版本化规则，在列表状态列给出简短候选，在详情抽屉展示「可能故障」卡片：**已确认现象 → 可能原因 → 建议排查 → 原始证据与来源**。它不替代厂商诊断工具，不执行自动修复，也不把推测当作确诊。

## 1. 边界与安全

- 只读：不自动重启、改池、切功耗模式、改网络、升级固件或下发任何设备命令。
- 默认只在客户端本地计算和展示，不上传云端、不调用 AI 接口、不引入第三方依赖。
- 不把密码、token、钱包/矿工名、矿池 URL 写入故障报告；报告只含设备型号/固件、状态枚举、温度/功耗等读数和厂商原始码。
- 自动采集的故障证据与判定结果不写入持久化台账；只保留 `last_success_ts` 和源遥测。关闭或重启客户端会清空短时推断计数，重启后需重新积累连续样本。只有人工在详情卡主动回填的“实际处理原因”分类会以 `fault_outcomes` 写入台账（最多 500 条，仅枚举与设备/规则摘要标识，不含备注/日志/凭据），用于后续校准。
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

## 7. 为服务端群控预留

`fault.Input/Report/Brief/Finding/EvidenceItem/Outcome` 均为可序列化结构，`SchemaVersion`/`CatalogVersion` 可追踪规则版本；`Input` 保留站点/代理接入所需的矿机标识字段（客户端当前使用 IP/MAC，服务端实现时应由接入层关联 `site_id/agent_id` 与稳定设备标识）。未来服务端可以复用 `internal/fault.Analyzer` 接收同一批脱敏证据做集中聚合、告警生命周期和处理结果统计，而无需解析页面文字或重复解码厂商码；`Outcome` 提供人工标注基础。当前未添加服务端上报、群控任务、自动告警或自动重排规则。

## 8. 验收与测试

- `internal/fault/engine_test.go`：正常/休眠、待配置不误报、离线 stale 抑制旧证据、低算力两样本防抖与配置重算不计样本、温差/高温、零算力上下文、WhatsMiner/SealMiner/IceRiver/Jasminer 原始码映射与未知码、报告隐私、schema、实际原因枚举校验。
- `internal/miner/fault_analysis_test.go`：水温字段缺失 vs 值、厂商字段桥接、错误码解析、WhatsMiner 驱动 fixture、Jasminer 网络状态、管理器摘要/详情/持久化隔离、失败后 stale→离线、实际原因枚举/未知矿机/持久化/500 条上限。
- `internal/miner/diagnose_bundle_test.go`：诊断包版本、`fault_analysis` 包含及日志脱敏。
- `internal/client/fleet_faults_test.go`：只读详情接口、紧凑摘要兼容、缺参/未知 IP、报告隐私；POST 实际原因的合法记录与严格校验（未知字段/无效枚举/未知 IP/缺失字段/超大请求）。
- `internal/web/ui_fleet_fault_test.go`、`client_fleet_fault_test.js`（`node internal/web/client_fleet_fault_test.js`）：卡片与提示契约、回填表单、转义、置信度/时间/stale 展示、前端不解码厂商码。
- 发版前工作区根运行 `node scripts/verify.js` 全绿。
