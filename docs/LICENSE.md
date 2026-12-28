# AeroTunnel 2.0 矿场管理授权（License）

> 适用于 v2.0.0。客户端免费（包含可作为 GPU 网关接入的能力）；服务端「矿场管理」与 Windows GPU 主机群控按**功能**授权，**不限站点数、矿机数、GPU 主机数与网关数**。

## 1. 授权功能与套餐建议

| 功能标识 | 解锁内容 |
|---|---|
| `fleet_asic` | 服务端多站点 ASIC 矿场群控：站点纳管、库存、只读刷新、点灯/功耗/重启、矿池、网络/IP、标签、扫描、诊断包、审计、CSV |
| `fleet_gpu` | 服务端「Windows GPU 主机」群控：站点网关纳管、主机遥测、矿工启停/重启/模板切换、GPU 调参、主机重启 |

- 可单独签发 `fleet_asic` 或 `fleet_gpu`，也可以打包签发（例如 `pro` = 两者）。
- GPU 高风险动作（调参、主机重启）仍受服务端、站点、Agent 三层默认关闭开关与维护窗口约束，包含在 `fleet_gpu` 功能内。
- 免费范围：加密隧道、分账/DevFee、故障监测、免密后台、客户端本地单机/局域网群控。客户端不需要单独 License；免费客户端可作为 GPU 网关接入已授权的服务端。

## 2. 离线授权码

授权码由厂商用 Ed25519 离线私钥签名，服务端内置公钥校验，不依赖外网：

```text
AT2.<base64url(claims JSON)>.<base64url(ed25519 signature)>
```

Claims 字段：
- `v`: 固定 `2`
- `license_id`: 授权唯一 ID
- `customer`: 客户名称/站点标识（可选）
- `install_id`: 绑定服务端安装码 `inst_...`
- `edition`: 套餐标签（如 `trial` / `standard` / `pro` / `managed`）
- `features`: `fleet_asic` / `fleet_gpu` 的任意组合
- `issued_at` / `expires_at`（Unix 秒）
- `perpetual`: 永久授权（为 true 时忽略到期时间，适用于 2.x 买断）
- `trial`: 试用授权
- `managed`: 厂商代管/托管实例标记

说明：
- 服务端首次启动会在数据目录生成 `license.json`（0600），保存服务器安装码与已激活授权；安装码可在管理后台「授权」弹窗查看/复制。
- 服务端默认提供 **7 天续费宽限期**：到期后宽限期内功能仍可用并持续提示续费；超过宽限期后保留读取已有库存/任务/审计，但禁止新站点纳管、创建/确认任务、修改群控/GPU 设置等写操作，控制流也会拒绝新同步。
- 激活/续期只需在后台「授权」弹窗粘贴新的 `AT2...` 授权码并点击激活；新码覆盖旧码。
- 安装码与 `license.json` 绑定；如果复制数据目录到别的机器，安装码会随数据一起被复制（便于整机备份迁移）；如更换服务器，需要重新提供安装码由厂商重新签发。

## 3. 厂商签发工具

`cmd/aerotunnel-license-tool` 是厂商离线工具，**不包含私钥**，每次签发通过 `-key` 指定本地私钥文件路径；私钥绝不可提交到仓库或发给客户。

```powershell
# 生成新的 Ed25519 密钥对（只需一次；请离线备份私钥）
go run ./cmd/aerotunnel-license-tool keygen -out D:\secure\aerotunnel-vendor-private.key
# 输出 public_key 后，将其写入 internal/license/vendor_key.go 的默认公钥并重新构建服务端

# 签发 14 天全功能试用授权（绑定客户安装码）
go run ./cmd/aerotunnel-license-tool gen -key D:\secure\aerotunnel-vendor-private.key `
  -install-id inst_0123456789abcdef01234567 -customer "示例矿场" -edition trial `
  -features all -days 14 -trial

# 签发年订阅 ASIC 功能
go run ./cmd/aerotunnel-license-tool gen -key D:\secure\aerotunnel-vendor-private.key `
  -install-id inst_0123456789abcdef01234567 -customer "示例矿场" -edition standard `
  -features fleet_asic -days 365

# 签发 GPU 功能或全功能
go run ./cmd/aerotunnel-license-tool gen -key D:\secure\aerotunnel-vendor-private.key `
  -install-id inst_0123456789abcdef01234567 -features fleet_gpu -days 365

# 签发永久 2.x 买断（features 可指定）
go run ./cmd/aerotunnel-license-tool gen -key D:\secure\aerotunnel-vendor-private.key `
  -install-id inst_0123456789abcdef01234567 -features all -perpetual -edition pro

# 校验授权码（可选指定 -install-id 查看状态）
go run ./cmd/aerotunnel-license-tool verify -code "AT2..." -install-id inst_0123456789abcdef01234567
```

默认签发的功能为 `fleet_asic`（不传 `-features` 时），请按订单明确传入 `fleet_asic`、`fleet_gpu` 或 `all`。

## 4. 服务端管理与 API

- 管理后台：顶部「授权」按钮与未授权/即将到期/宽限期顶部横幅；弹窗显示状态、客户、功能、到期时间、安装码，并提供授权码粘贴激活/续期；弹窗右侧内置「购买 / 续费 / 升级」面板（人工收款、人工发码流程、USDT-TRC20 收款码与地址复制、QQ 联系/复制/打开对话），不显示价格、不提供在线支付或自动发码；具体套餐与价格由 QQ 人工确认。
- `GET /api/license/status`：管理员会话鉴权；返回 `state`、`active`、`install_id`、`license_id`、`customer`、`edition`、`features`、`issued_at`、`expires_at`、`grace_until`、`days_remaining`、`trial`、`managed` 等。
- `POST /api/license/activate`：管理员会话鉴权；请求 `{"code":"AT2..."}`；校验签名、安装码和到期时间并持久化。
- 写接口门禁：未授权/过期时返回 HTTP 403 与 `error_code`：
  - `license_required`（未激活）、`license_invalid`（签名/内容无效）、`license_install_mismatch`（安装码不匹配）、`license_expired`（超过宽限期）、`license_feature_required`（已授权但不包含该功能）。
- 门禁覆盖：`/api/fleet-control/*` 的公共写接口（生成接入码、预检、创建任务、确认、设置）与 Mux 控制流；`/api/gpu-control/*` 的对应写接口与 Mux 控制流。GET 查看接口与取消/撤销清理接口保持可用。
- 其他隧道、分账、故障、客户端本地功能不受 License 状态影响。

## 5. 交付与收款流程（第一阶段）

1. 客户部署服务端或在托管实例中打开管理后台，进入「授权」弹窗复制安装码；
2. 客户通过弹窗内「购买 / 续费 / 升级」面板的 QQ 联系供应商，确认套餐、期限与最终价格；通过 USDT-TRC20 收款码付款（其他付款方式以 QQ 确认为准）；
3. 厂商人工核对到账后，使用 `license-tool gen` 签发授权码并交付；
4. 客户粘贴激活，后台显示有效与功能列表。
5. 后续可选二期：私有授权服务 + USDT-TRC20 订单监听自动发码，不放进公开仓库（当前不自动发码，价格也不写进程序代码）。

## 6. 安全注意事项

- 本仓库为开源项目；离线授权码用于诚实的商业客户与功能门禁，不能阻止有人修改源码重新编译绕过校验。若需要更强防破解，可把 2.0 矿场管理核心模块改为不公开分发的独立构建件或增加在线授权心跳校验。
- 服务端数据目录的 `license.json` 与原 `server-config.json` 同属敏感数据，请限制权限并纳入备份；私钥文件与备份严禁上传公开仓库、网盘或聊天记录。
- 支持托管交付时建议一客一独立服务端实例（独立目录/端口/数据），默认不提供多租户共享实例。
