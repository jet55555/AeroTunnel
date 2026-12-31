# Windows GPU 主机群控（GPU Control v1）

> 适用于 v2.0.3。范围：SRBMiner-MULTI / XMRig、只读库存与遥测、矿工进程启停重启、站点本地模板切换、Windows 主机重启（高风险门禁）、GPU 调参抽象（功耗/风扇/超频，先做安全抽象与模拟测试）。HiveOS 不接入。
>
> 服务端矿场管理按功能授权：GPU 群控需要 `fleet_gpu`（可与 `fleet_asic` 组合），不限制 GPU 主机数量；客户端免费可作为 GPU 网关或 GPU 主机节点。详见 `docs/LICENSE.md`。

## 1. 架构

```text
服务端 GPUControlHub (data/gpu-control/)
   ▲  加密 Mux target 0 短流（拉取式，protocol=aerotunnel-gpu-control-v1）
   │  challenge + Ed25519 双向签名；只下发 template_id 与非敏感参数
站点 tunnel-client ── GPU 网关组件（internal/client/gpu_gateway*.go）
   │  局域网 HTTP（默认 0.0.0.0:43600，仅私网 CIDR + HMAC-SHA256 签名 + 敏感体 AES-256-GCM）
   ▼
同一客户端内嵌的本机 GPU 主机（v2.0.3）或独立 aerotunnel-gpu-agent.exe（兼容保留）
```

- 与 ASIC 群控完全独立：`internal/gpucontrol` 独立协议/模型；服务端 `GPUControlHub` 独立状态目录 `data/gpu-control/`；ASIC `internal/fleetcontrol` 与 `FleetControlHub` 语义不变（仅给 `FleetControlHub` 增加了只读 `MaintenanceWindowActive` 供 GPU 复用共享维护窗口）。
- 不新增任何公网端口：服务端只复用既有 Mux target 0；GPU Agent 端口只开在矿场局域网。GPU 网关与 ASIC 群控同样强制绑定 Mux 加密隧道：`mux_enabled=false` 时配置加载/保存自动清除 `gpu_gateway_enabled`/`gpu_allow_tuning`/`gpu_allow_host_reboot` 等本地高风险开关，控制流打开时强制 `route=mux`，非 Mux 拒绝且不回落。
- 拉取模型：站点网关每 5–60 秒（默认 10 秒）同步一次；一个网关同时最多 1 个活动任务；服务端 30 秒租约重投同一任务 ID；网关按回执幂等，不自动重跑已中断任务。
- **同一 Windows 客户端 exe 支持两种 GPU 角色（v2.0.3）**：
  - **内嵌 GPU 主机**：客户端内直接运行 `internal/gpuagent` HTTP 服务（`gpu_node_enabled=true`）。单机时网关与主机在同一进程内，或作为纯主机节点供局域网网关扫描。无需再安装 `aerotunnel-gpu-agent.exe`。
  - **GPU 网关**：沿用既有 `GPUGateway`（`gpu_gateway_enabled=true`），负责服务端 Mux 纳管、模板集中管理、LAN 配对与任务下发。单机时网关自动登记进程内的本机主机，无需手动填写 IP 或令牌；多机时保留独立站点网关。
- 独立 `aerotunnel-gpu-agent.exe`、手动添加主机、既有已配对主机与模板数据全部继续兼容。

## 2. 纳管与运行

### 2.1 单机场景（推荐：只装一个客户端）

1. 服务端「矿场管理 → Windows GPU 主机」点击「生成网关接入码」，得到一次性 `gct_` 接入码（600 秒内有效，仅显示一次，服务端只存 SHA-256 哈希）。
2. 在该 Windows 主机的 AeroTunnel 客户端本地控制台切到「GPU 群控」视图：
   - 开启「本机 GPU 主机」；首次启动自动生成随机共享令牌并保存到 `data/gpu-agent.json`（0600，目录 0700），令牌不显示、不回显、不写日志。
   - 在「本地模板」保存钱包/矿池/密码；这些内容只留本机。
   - 粘贴 `gct_` 接入码完成「纳管 GPU 网关」，再显式打开「启用 GPU 网关」。
3. 网关会自动把进程内本机主机登记进「配对主机」列表（带「本机」标记，地址为回环地址，内部通过 `/v1/hello` 校验，不暴露令牌）；本机主机关闭或换端口/名称时会自动同步，关闭后自动移除本机条目。
4. 内嵌主机的监听地址默认 `0.0.0.0:43600`，可在本机主机面板修改显示名称、监听地址、SRBMiner-MULTI / XMRig 矿工实例、是否允许调参/重启主机。配置保存后自动热重启内嵌 Agent，`host_id` 保持不变。

> 仅作为 GPU 主机节点、不参与隧道或站点网关时，可用 `aerotunnel-client.exe --gpu-node` 启动：会启用内嵌 GPU 主机并关闭本机网关标志，不建立隧道映射、不运行矿场代理/网关循环，但仍提供本地控制台用于配置与配对确认。

### 2.2 多机场景（站点网关 + 同一客户端安装包作为节点）

1. 站点网关客户端按 2.1 第 1–2 步完成网关纳管、本地模板，但不要求开启网关本机的「本机 GPU 主机」。
2. 每台 Windows GPU 主机安装同一个 `aerotunnel-client.exe`，在本地控制台开启「本机 GPU 主机」（或使用 `--gpu-node` 节点模式），配置矿工实例。无需预先填写任何网关 IP / 令牌。
3. 在站点网关的「GPU 群控」视图点击「扫描局域网 GPU 主机」：网关并发探测本机每个私网 IPv4 接口所在 `/24` 的 TCP 43600，请求 `GET /v1/discover`（只返回 `host_id`、显示名称、版本、是否处于配对窗口、窗口剩余秒数，不含令牌）。仅内嵌客户端节点支持自动发现；独立 `aerotunnel-gpu-agent.exe` 继续使用下方手动添加。
4. 在发现的列表点击「配对」：
   - 网关生成一次性 `request_id` 与临时 X25519 密钥，调用主机 `POST /v1/pair/request`；主机临时 X25519 密钥与网关公钥做 ECDH，双方由共享密钥经 SHA-256 域分离派生 6 位配对码（SAS）和 AES-256-GCM 密钥。
   - 默认需要主机本机确认：节点客户端「本机 GPU 主机」面板显示待确认请求、来源网关名称与 6 位配对码，网关页面同时显示同一配对码；现场核对后在主机点击「允许」或「拒绝」。允许后主机用 AES-256-GCM 加密自己的共享令牌返回，网关解密后调用 `/v1/hello` 校验并写入 `data/gpu-gateway-hosts.json`（0600）完成配对。
   - 可临时开启主机「配对窗口」（UI 默认 2 分钟，接口上限 10 分钟）：窗口期内新配对请求自动通过；窗口关闭后恢复必须本机确认。窗口状态由 `/v1/discover` 只读告知网关。
5. 兼容路径：独立 `aerotunnel-gpu-agent.exe` 或固定令牌主机仍可在网关「手动添加主机」填写 `IP:端口` + 共享令牌完成配对；既有数据无需迁移。

### 2.3 配置文件与模板

- 内嵌主机配置 `data/gpu-agent.json`（0600）与独立 Agent 结构一致；内嵌主机状态 `data/gpu-agent-state.json` 保存 `host_id`、模板引用与调参基线。首次启用时自动生成 ≥32 字符随机令牌并落盘，不要求用户填写。
- 独立 Agent 使用 `-config` 指定的 `gpu-agent.json`（默认与 agent exe 同目录），结构与示例：

```json
{
  "display_name": "Rig A",
  "listen": "0.0.0.0:43600",
  "token": "<至少32位随机共享令牌>",
  "allowed_cidrs": ["127.0.0.0/8", "192.168.0.0/16"],
  "allow_host_reboot": false,
  "allow_tuning": false,
  "tuning_guards": { "min_power_limit_watts": 50, "max_power_limit_watts": 1000, "allowed_devices": ["nvidia:0"] }, // allowed_devices 留空表示允许全部已探测设备（仍受 allow_tuning 总开关约束）
  "miners": [{
    "miner_id": "xmrig-main",
    "kind": "xmrig",
    "name": "XMRig Main",
    "exe_path": "C:\\miners\\xmrig\\xmrig.exe",
    "work_dir": "C:\\miners\\xmrig",
    "config_path": "C:\\miners\\xmrig\\config.json",
    "api_url": "http://127.0.0.1:18080"
  }]
}
```

- 本地模板保存钱包/矿池/密码；服务端只收到模板 ID/名称/软件类型/币种/池数量摘要，任务只携带 `template_id`；执行时网关用该主机令牌 AES-256-GCM 封装完整模板，经 LAN 推给 Agent，Agent 原子写入受管矿工配置并重启矿工（失败恢复旧配置）。
- 新增配置字段全部向后兼容：`client-config.json` 增加 `gpu_node_enabled`（`omitempty`）；`gpu-gateway-hosts.json` 增加 `local` 标记（`omitempty`）。旧配置与旧主机记录按非本机/默认关闭处理。

## 3. 安全门禁

| 动作 | 风险 | 服务端开关 | 站点本地开关 | Agent 本地开关 | 额外 |
|---|---|---|---|---|---|
| `refresh` | low | 无（只读刷新） | 网关启用 | — | — |
| `miner_start/stop/restart` | medium | `enabled` + 维护窗口 | 网关启用 | 实例存在 | — |
| `apply_template` | high | `enabled` + 维护窗口 + 模板摘要存在 | 网关启用 + 本地模板存在 | 模板类型匹配 | — |
| `host_reboot` | high | `host_reboot_enabled` + 维护窗口 + `acknowledge_risk` | `allow_gpu_host_reboot` | `allow_host_reboot` | `shutdown.exe /r /t N /f` |
| `tune_power_limit/tune_fan/tune_clocks/tune_reset` | high | `tuning_enabled` + 维护窗口 + `acknowledge_risk` + 粗范围 | `allow_gpu_tuning` | `allow_tuning` + 设备白名单 + 探测能力/范围 | 基线快照与失败回滚 |

- 所有服务端开关默认关闭并持久化在 `server-config.json`；站点本地开关默认关闭并持久化在 `client-config.json`；内嵌主机与独立 Agent 的 `allow_tuning`/`allow_host_reboot` 默认关闭。
- 维护窗口复用现有服务端 `fleet_maintenance_window_*` 设置（服务器本地时间）。
- 不需要输入确认短语，使用按钮/勾选风险确认。
- 服务端最终只保存：网关公钥/能力/模板摘要、主机库存/遥测（矿池脱敏）、任务与逐目标结果、审计。绝不接收钱包、矿池密码、矿工配置或 LAN 令牌。
- 内嵌主机默认只有网关可经本机回环自动登记；远程配对必须由主机本机确认或处于用户显式开启的临时配对窗口，不默认允许任意局域网主机无确认接管。

## 4. 局域网鉴权与加密

- 配对完成后的所有 `/v1/*` 业务请求：`X-Aero-Gpu-Timestamp`（Unix 秒，±60 秒）+ `X-Aero-Gpu-Nonce`（≥16 字符，120 秒防重放缓存）+ `X-Aero-Gpu-Signature = HMAC-SHA256(token, method\npath\nts\nnonce\nsha256(body))`；响应带 `X-Aero-Gpu-Response-Signature`。
- 配对前仅新增两个受限端点：`GET /v1/discover`（只读非敏感元数据）与 `POST /v1/pair/request`（X25519 + request_id）。它们不需要令牌签名（此时网关尚无令牌），但同样只接受 `allowed_cidrs` 内来源、限制请求体 ≤4 KiB；令牌只以 AES-256-GCM 密文返回，密钥由一次性 X25519 共享密钥派生，且需主机本机允许或临时配对窗口开启。配对请求 180 秒过期、最多 8 个待确认，拒绝记录短期保留；网关不跟随 HTTP 重定向。
- 令牌不上线，仅存放在 Agent 配置（`data/gpu-agent.json` 或独立 `gpu-agent.json`，0600）与网关 `data/gpu-gateway-hosts.json`（0600）。本机内嵌登记使用进程内读取的令牌调用回环 `/v1/hello`，不经过控制台 API、页面、日志或服务端。
- 模板内容使用令牌派生密钥（HMAC-SHA256 域分离）AES-256-GCM 封装，格式 `v1.<base64url>`。
- Agent 仅接受 `allowed_cidrs` 内来源（默认私网 + 回环）；业务请求体上限 1 MiB；HTTP 客户端禁止重定向。

## 5. GPU 调参与回滚

- 能力矩阵由 `TuningBackend.Probe` 真实探测决定；未实现/不支持的项目明确返回 `capability_unsupported`，UI 禁用并标注。
- 首版后端：`nvidia-smi` 提供遥测与功耗墙（`nvidia-smi -i N -pl W`，范围取探测 min/max 与 Agent `tuning_guards` 交集）；风扇/超频偏移未声明支持；`amd-smi` 仅做存在性探测，不猜测命令语法。
- 每次调参：校验范围 → 首次改动前保存基线（`gpu-agent-state.json`）→ 执行单条固定参数命令（不经 shell）→ 回读校验 → 失败/不一致自动恢复基线并返回 `*_rolled_back` 或 `rollback_failed`；支持 `tune_reset` 恢复基线。
- 测试全部注入 fake `CommandRunner` / fake 进程管理器 / fake 系统信息 / Mock XMRig/SRB HTTP API，**绝不调用真实 GPU 工具、真实矿工或 `shutdown`**。

## 6. 文件与数据位置

- 服务端：`<certDir>/gpu-control/{sites-agents.json,inventory.json,operations.ndjson}`（0600 / 0700）。
- 站点网关（客户端 `data/`）：`gpu-gateway.json`（网关凭据）、`gpu-gateway-state.json`（任务回执）、`gpu-gateway-hosts.json`（主机配对与令牌，含 `local` 标记）、`gpu-templates.json`（完整本地模板）。
- 内嵌 GPU 主机（客户端 `data/`）：`gpu-agent.json`（配置与自动生成令牌）、`gpu-agent-state.json`（`host_id`、当前模板引用、调参基线）、矿工受管配置及 `*.bak-<时间戳>` 备份。
- 独立 GPU Agent（配置目录）：`gpu-agent.json`、`gpu-agent-state.json`、`gpu-agent.log`、矿工受管配置及备份。

## 7. 接口

- 服务端管理 API（需管理员会话，`/api/gpu-control/`）：`overview`、`gateways`、`gateways/enroll-token`、`gateways/{id}/revoke`、`hosts`、`hosts/{id}`、`templates`、`operations/preflight`、`operations`（GET/POST，支持 `Idempotency-Key`）、`operations/{id}`、`operations/{id}/cancel`、`audit`、`settings`（GET/POST）。
- 客户端内嵌主机本地 API（需本地控制台鉴权，`/api/gpu-node/`）：`status`、`enabled`、`config`、`pairing-window`、`pairing/approve`。返回体永不包含共享令牌。
- 站点本地网关 API（需本地控制台鉴权，`/api/gpu-gateway/`）：`status`、`enroll`、`unenroll`、`enabled`、`tuning-enabled`、`host-reboot-enabled`、`poll-interval`、`hosts`（GET/POST）、`hosts/test`、`hosts/delete`、`templates`（GET/POST）、`templates/delete`、`discover`、`pair`、`pair/status`。
- Agent LAN API（`/v1/`，除下列两个配对端点外全部 HMAC 签名）：`GET /v1/hello`、`GET /v1/inventory`、`POST /v1/miners/{id}/start|stop|restart`、`POST /v1/miners/{id}/apply-template`、`POST /v1/host/reboot`、`POST /v1/tuning/apply`、`POST /v1/tuning/reset`；内嵌节点额外提供 `GET /v1/discover`、`POST /v1/pair/request`（同 `allowed_cidrs` 来源限制）。

## 8. 真实矿机适配注意

- XMRig 适配器读取 `/2/summary`；SRBMiner-MULTI 适配器当前读取配置 URL 上的归一化 summary 接口，解析集中在 `internal/gpuagent/miner_srb.go`，首次真机验证时只需调整该适配器。
- `amd-smi` 设备查询/调参命令与 `nvidia-smi` 风扇/超频能力需在真实 Windows 矿机验证后再扩展；未验证前一律报告不支持。
- 内嵌主机支持热重启监听；在 Windows 上监听已占用端口会显示启动错误并保持开关状态，修正端口后保存即可恢复。局域网自动发现固定探测 TCP 43600，若修改了内嵌主机监听端口，请使用手动添加主机。

## 9. 验收测试

- `go test ./internal/gpucontrol/... ./internal/gpuagent/... ./internal/server -run 'TestGPU' ./internal/client -run 'TestGPUGateway|TestGPUNode' ./internal/web -run 'GPU'`
- 重点回归：`TestGPUNodeEmbeddedSingleHostLifecycle`（单机内嵌主机、令牌不泄露、自动登记、热重载、关闭移除）、`TestGPUNodeRemotePairingApprovalAndWindow`（发现、配对码确认、加密传输、配对窗口自动通过、拒绝）。
- 完整 `node scripts/verify.js`（frontend / fmt / vet / test / build）与 `git diff --check`。

## 10. 一行参数调参、锁频与离线预设（v2.0.6）
- 高风险动作新增 `tune_profile`，服务端与站点网关会用同一白名单解析器展开 `profile_text`（如 `--pl 150 --cclk 1470 --mclk 5001` 或 `pl=150 cclk=1470 mclk=5001 fan=auto`），非法项/混合写入直接拒绝；预检、维护窗口、风险勾选、Agent 能力守卫与失败回滚规则不变。
- `nvidia-smi` 后端新增原生锁频 `core_clock_lock_mhz` / `mem_clock_lock_mhz`（`-lgc <MHz>,<MHz>` / `-lmc <MHz>,<MHz>`）；首次修改锁频会在 `gpu-agent-state.json` 基线中记录重置标记，恢复基线或回滚时执行 `-rgc` / `-rmc`。功耗墙、锁频、风扇/偏移能力仍按探测结果上报，不会虚报。
- 服务端「Windows GPU 主机」工作台内置 `server_gpu_presets.js` 离线预设（整理自 hashrate.no 公开页面，含各预设来源链接），按 GPU 型号/币种筛选后一键填入一行参数框，并实时标记当前驱动支持/不支持的参数；可一键仅提取当前驱动支持项。
- 预设为社区公开参数，实际稳定性因显卡体质/散热/驱动而异；应用前仍会经过服务端预检与风险确认，失败自动回滚基线。

## 11. GPU 主机列表优化（v2.0.7）
- 服务端「Windows GPU 主机」列表升级：9 列紧凑展示（主机/IP、站点/网关、状态、GPU 型号聚合与温度/功耗/风扇、算力/矿工/份额、模板/脱敏矿池、相对上报时间、操作）；不展示内部 `agent_id`（移至悬停与展开区），不改变任何后端 API/协议/门禁。
- 默认异常置顶：离线/过期/报错/停挖或 0 算力 → 高温（≥80°C）→ 正常在线；表头支持按主机、状态、最高温、总功耗、算力、最近上报升降序排序。
- 展开行提供逐卡遥测微表（温度、风扇、功耗/上限、利用率、核心/显存频率、驱动/状态）与矿工明细；卡片视图同步展示汇总并保留全部快捷操作按钮。

## 12. 客户端 GPU 管理列表与设置分离（v2.0.9）
- 客户端一级导航精简为「加密隧道 / ASIC群控 / GPU 管理」（移动端底栏 4 格：隧道 / ASIC群控 / GPU管理 / 设置）；原「矿机群控」与「ASIC群控」合并为 `ASIC群控`（子页签：本地矿机 / 服务端接入与模板）；`GPU 管理` 拆分为同构双子页签：`GPU 矿机列表` 与 `网关与节点设置`，页头右上「GPU 网关」状态胶囊可直达设置页。
- `GPU 矿机列表` 展示 4 格 KPI（主机总数与在线率 / 显卡总数与运行矿工 / 实时总功耗与均温 / 需要关注计数与零算力、高温、离线、矿工停止筛选）、本机内嵌节点与待确认配对状态提示条、按矿工软件/本机/异常筛选与搜索、`扫描 GPU 主机（TCP 43600）`、`刷新全部`、`手动添加主机`、`列设置`、异常优先排序桌面表格与 390×844 移动端卡片（确保底部导航不遮挡卡片操作），点击主机可查看逐卡遥测与矿工只读详情。
- `网关与节点设置` 集中「服务端 GPU 网关接入与安全门禁」（代理/站点/服务端状态、轮询间隔、启用网关/允许调参/允许重启主机三枚独立开关、站点本地 GPU 矿池模板 CRUD、解除纳管）与「本机 GPU 主机（内嵌 Agent）与矿工实例」（总开关、显示名称/监听地址、本机调参与重启开关、2 分钟配对窗口、待确认配对请求处理、矿工实例 CRUD）；保留防轮询闪烁与未保存草稿保护，不改变后端协议、鉴权与双端门禁。
- `GPUGateway` 缓存每台已配对主机的脱敏 `gpucontrol.GPUHost` 遥测摘要并通过 `GPUGatewayHostView.Telemetry`（`omitempty`）返回，`GPUGatewayStatus.LastInventoryTs` 记录最近遥测刷新时间；`AddHost`/`TestHost` 在配对/测试时同步缓存遥测。新增 `POST /api/gpu-gateway/hosts/refresh`（仅本地控制台鉴权、25 秒超时）主动同步本机节点并轮询所有已配对局域网主机，未纳管服务端时也可实时查看；离线主机保留最后一次缓存遥测但状态投影为离线；状态与接口绝不返回主机令牌，遥测只包含脱敏库存摘要。相应回归测试 `TestGPUGatewayTelemetryCacheRefreshAPIAndRedaction`。

## 13. v2.1.0 GPU 真实算力、网关直控与节点设置重构
- 支持挖矿软件：SRBMiner-MULTI、XMRig、lolMiner、GMiner、T-Rex、Rigel、BzMiner、TeamRedMiner、OneZeroMiner、WildRig Multi 与自定义（Custom）；SRBMiner-MULTI 解析原生 HTTP API（总算力/逐卡/算法/份额/矿池/运行时间），XMRig 读取 `/2/summary` 并容错空值。`api_url` 留空时从 `--api-port`/`--http-port` 等启动参数自动推导本地 API 地址；未知/未连通时矿工明细返回 `api_not_configured` 等诊断，前端提示「待接入 API」。
- 客户端新增本地直控 `POST /api/gpu-gateway/action`（仅本地控制台鉴权，复用 HMAC+AES-GCM 局域网通道与既有门禁/风险确认）；本地内嵌主机在本地控制台允许调参/重启但仍要求 `acknowledge_risk=true`，远端主机仍受网关 `allow_tuning`/`allow_host_reboot` 门禁约束。支持动作：`miner_start|stop|restart`、`apply_template`、`tune_power_limit`、`tune_fan`、`tune_clocks`、`tune_profile`、`tune_reset`、`host_reboot`、`refresh`。
- 客户端 GPU 管理：列表新增实时总算力 KPI、主机多选批量控制条、单机管理与调参工作台；网关与节点设置中纯 GPU 本机模式（未纳管网关、无远端主机、无模板）默认隐藏网关与模板区，矿工实例改为卡片列表 + 右侧编辑抽屉，路径字段全宽、高级路径默认折叠。
- 新增/变更响应字段均带 `omitempty` 向后兼容：`per_gpu_hashrate_hs`、`effective_api_url`、`gpu.hashrate_hs`。
