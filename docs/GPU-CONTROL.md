# Windows GPU 主机群控（GPU Control v1）

> 适用于 v2.0.0。范围：SRBMiner-MULTI / XMRig、只读库存与遥测、矿工进程启停重启、站点本地模板切换、Windows 主机重启（高风险门禁）、GPU 调参抽象（功耗/风扇/超频，先做安全抽象与模拟测试）。HiveOS 不接入。
>
> 服务端矿场管理按功能授权：GPU 群控需要 `fleet_gpu`（可与 `fleet_asic` 组合），不限制 GPU 主机数量；客户端免费可作为 GPU 网关。详见 `docs/LICENSE.md`。

## 1. 架构

```text
服务端 GPUControlHub (data/gpu-control/)
   ▲  加密 Mux target 0 短流（拉取式，protocol=aerotunnel-gpu-control-v1）
   │  challenge + Ed25519 双向签名；只下发 template_id 与非敏感参数
站点 tunnel-client  ── GPU 网关组件（internal/client/gpu_gateway*.go）
   │  局域网 HTTP（默认 0.0.0.0:43600，仅私网 CIDR + HMAC-SHA256 签名 + 敏感体 AES-256-GCM）
   ▼
每台 Windows 矿机 aerotunnel-gpu-agent.exe
```

- 与 ASIC 群控完全独立：`internal/gpucontrol` 独立协议/模型；服务端 `GPUControlHub` 独立状态目录 `data/gpu-control/`；ASIC `internal/fleetcontrol` 与 `FleetControlHub` 语义不变（仅给 `FleetControlHub` 增加了只读 `MaintenanceWindowActive` 供 GPU 复用共享维护窗口）。
- 不新增任何公网端口：服务端只复用既有 Mux target 0；GPU Agent 端口只开在矿场局域网。GPU 网关与 ASIC 群控同样强制绑定 Mux 加密隧道：`mux_enabled=false` 时配置加载/保存自动清除 `gpu_gateway_enabled`/`gpu_allow_tuning`/`gpu_allow_host_reboot` 等本地高风险开关，控制流打开时强制 `route=mux`，非 Mux 拒绝且不回落。
- 拉取模型：站点网关每 5–60 秒（默认 10 秒）同步一次；一个网关同时最多 1 个活动任务；服务端 30 秒租约重投同一任务 ID；网关按回执幂等，不自动重跑已中断任务。

## 2. 纳管与运行

1. 服务端「矿场管理 → Windows GPU 主机」点击「生成网关接入码」，得到一次性 `gct_` 接入码（600 秒内有效，仅显示一次，服务端只存 SHA-256 哈希）。
2. 站点客户端本地控制台切到「矿场」视图 →「局域网 GPU 网关」，粘贴接入码完成纳管。纳管本身不会启用网关或任何写能力；需显式打开「启用 GPU 网关」。
3. 在每台 Windows 矿机准备 `gpu-agent.json`（0600），示例结构（token 请使用 32 位以上随机串，两端一致）：

```json
{
  "display_name": "Rig A",
  "listen": "0.0.0.0:43600",
  "token": "<至少32位随机共享令牌>",
  "allowed_cidrs": ["127.0.0.0/8", "192.168.0.0/16"],
  "allow_host_reboot": false,
  "allow_tuning": false,
  "tuning_guards": { "min_power_limit_watts": 50, "max_power_limit_watts": 1000, "allowed_devices": ["nvidia:0"] },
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

4. 启动 Agent（当前目录或 `-config` 指定）：`aerotunnel-gpu-agent.exe -config C:\aerotunnel-gpu-agent\gpu-agent.json`。`scripts/install-gpu-agent-windows.ps1` 可注册开机计划任务（需管理员；不生成/打印密钥，不操作 GPU）。
5. 在站点客户端本地「GPU 网关」面板填写主机 `IP:端口` + 共享令牌，点击「添加并测试主机」，网关通过签名 `GET /v1/hello` 校验后才保存配对。
6. 站点本地「本地模板」保存钱包/矿池/密码；服务端只会收到模板 ID/名称/软件类型/币种/池数量摘要，任务也只携带 `template_id`；执行时网关用该主机令牌 AES-GCM 封装完整模板，经 LAN 推给 Agent，Agent 原子写入受管矿工配置并重启矿工（失败恢复旧配置）。

## 3. 安全门禁

| 动作 | 风险 | 服务端开关 | 站点本地开关 | Agent 本地开关 | 额外 |
|---|---|---|---|---|---|
| `refresh` | low | 无（只读刷新） | 网关启用 | — | — |
| `miner_start/stop/restart` | medium | `enabled` + 维护窗口 | 网关启用 | 实例存在 | — |
| `apply_template` | high | `enabled` + 维护窗口 + 模板摘要存在 | 网关启用 + 本地模板存在 | 模板类型匹配 | — |
| `host_reboot` | high | `host_reboot_enabled` + 维护窗口 + `acknowledge_risk` | `allow_gpu_host_reboot` | `allow_host_reboot` | `shutdown.exe /r /t N /f` |
| `tune_power_limit/tune_fan/tune_clocks/tune_reset` | high | `tuning_enabled` + 维护窗口 + `acknowledge_risk` + 粗范围 | `allow_gpu_tuning` | `allow_tuning` + 设备白名单 + 探测能力/范围 | 基线快照与失败回滚 |

- 所有服务端开关默认关闭并持久化在 `server-config.json`；站点本地开关默认关闭并持久化在 `client-config.json`。
- 维护窗口复用现有服务端 `fleet_maintenance_window_*` 设置（服务器本地时间）。
- 不需要输入确认短语，使用按钮/勾选风险确认。
- 服务端最终只保存：网关公钥/能力/模板摘要、主机库存/遥测（矿池脱敏）、任务与逐目标结果、审计。绝不接收钱包、矿池密码、矿工配置或 LAN 令牌。

## 4. 局域网鉴权与加密

- 所有 `/v1/*` 请求：`X-Aero-Gpu-Timestamp`（Unix 秒，±60 秒）+ `X-Aero-Gpu-Nonce`（≥16 字符，120 秒防重放缓存）+ `X-Aero-Gpu-Signature = HMAC-SHA256(token, method\npath\nts\nnonce\nsha256(body))`；响应带 `X-Aero-Gpu-Response-Signature`。
- 令牌不上线，仅存放在 Agent 配置（0600）与网关 `data/gpu-gateway-hosts.json`（0600）。
- 模板内容使用令牌派生密钥（HMAC-SHA256 域分离）AES-256-GCM 封装，格式 `v1.<base64url>`。
- Agent 仅接受 `allowed_cidrs` 内来源（默认私网 + 回环）；请求体上限 1 MiB；HTTP 客户端禁止重定向。

## 5. GPU 调参与回滚

- 能力矩阵由 `TuningBackend.Probe` 真实探测决定；未实现/不支持的项目明确返回 `capability_unsupported`，UI 禁用并标注。
- 首版后端：`nvidia-smi` 提供遥测与功耗墙（`nvidia-smi -i N -pl W`，范围取探测 min/max 与 Agent `tuning_guards` 交集）；风扇/超频偏移未声明支持；`amd-smi` 仅做存在性探测，不猜测命令语法。
- 每次调参：校验范围 → 首次改动前保存基线（`gpu-agent-state.json`）→ 执行单条固定参数命令（不经 shell）→ 回读校验 → 失败/不一致自动恢复基线并返回 `*_rolled_back` 或 `rollback_failed`；支持 `tune_reset` 恢复基线。
- 测试全部注入 fake `CommandRunner` / fake 进程管理器 / fake 系统信息 / Mock XMRig/SRB HTTP API，**绝不调用真实 GPU 工具、真实矿工或 `shutdown`**。

## 6. 文件与数据位置

- 服务端：`<certDir>/gpu-control/{sites-agents.json,inventory.json,operations.ndjson}`（0600 / 0700）。
- 站点网关（客户端 `data/`）：`gpu-gateway.json`（网关凭据）、`gpu-gateway-state.json`（任务回执）、`gpu-gateway-hosts.json`（主机配对与令牌）、`gpu-templates.json`（完整本地模板）。
- GPU Agent（配置目录）：`gpu-agent.json`（配置）、`gpu-agent-state.json`（host_id、当前模板引用、调参基线）、`gpu-agent.log`、矿工受管配置及 `*.bak-<时间戳>` 备份。

## 7. 接口

- 服务端管理 API（需管理员会话，`/api/gpu-control/`）：`overview`、`gateways`、`gateways/enroll-token`、`gateways/{id}/revoke`、`hosts`、`hosts/{id}`、`templates`、`operations/preflight`、`operations`（GET/POST，支持 `Idempotency-Key`）、`operations/{id}`、`operations/{id}/cancel`、`audit`、`settings`（GET/POST）。
- 站点本地 API（需本地控制台鉴权，`/api/gpu-gateway/`）：`status`、`enroll`、`unenroll`、`enabled`、`tuning-enabled`、`host-reboot-enabled`、`poll-interval`、`hosts`（GET/POST）、`hosts/test`、`hosts/delete`、`templates`（GET/POST）、`templates/delete`。
- Agent LAN API（`/v1/`，全部签名）：`GET /v1/hello`、`GET /v1/inventory`、`POST /v1/miners/{id}/start|stop|restart`、`POST /v1/miners/{id}/apply-template`、`POST /v1/host/reboot`、`POST /v1/tuning/apply`、`POST /v1/tuning/reset`。

## 8. 真实矿机适配注意

- XMRig 适配器读取 `/2/summary`；SRBMiner-MULTI 适配器当前读取配置 URL 上的归一化 summary 接口，解析集中在 `internal/gpuagent/miner_srb.go`，首次真机验证时只需调整该适配器。
- `amd-smi` 设备查询/调参命令与 `nvidia-smi` 风扇/超频能力需在真实 Windows 矿机验证后再扩展；未验证前一律报告不支持。

## 9. 验收测试

- `go test ./internal/gpucontrol/... ./internal/gpuagent/... ./internal/server -run 'TestGPU' ./internal/client -run 'TestGPUGateway' ./internal/web -run 'GPU'`
- 完整 `node scripts/verify.js`（frontend / fmt / vet / test / build）与 `git diff --check`。
