package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"aerotunnel/internal/gpucontrol"
)

type gpuAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *gpuAPIError) Error() string { return e.Message }

func newGPUAPIError(status int, code, msg string) *gpuAPIError {
	return &gpuAPIError{Status: status, Code: code, Message: msg}
}

type gpuPreflightResult struct {
	Eligible            bool                       `json:"eligible"`
	Action              string                     `json:"action"`
	Risk                string                     `json:"risk"`
	RequiresMaintenance bool                       `json:"requires_maintenance"`
	MaintenanceOk       bool                       `json:"maintenance_ok"`
	RequiresRiskAck     bool                       `json:"requires_risk_ack"`
	AcknowledgeRisk     bool                       `json:"acknowledge_risk"`
	Targets             []gpucontrol.Target        `json:"targets"`
	Params              gpucontrol.OperationParams `json:"params"`
	BlockedCode         string                     `json:"blocked_error_code,omitempty"`
	BlockedReason       string                     `json:"blocked_reason,omitempty"`
	MaxTargets          int                        `json:"max_targets"`
}

func normalizeGPUResults(targets []gpucontrol.Target, results []gpucontrol.OperationResult) ([]gpucontrol.OperationResult, gpucontrol.OperationSummary, string, error) {
	summary, state, err := gpucontrol.SummarizeResults(targets, results)
	if err != nil {
		return nil, gpucontrol.OperationSummary{}, gpucontrol.StateFailed, err
	}
	cleaned := make([]gpucontrol.OperationResult, 0, len(results))
	for _, r := range results {
		key := r.TargetKey
		if key == "" {
			key = gpucontrol.Target{HostID: r.HostID, MinerID: r.MinerID, DeviceID: r.DeviceID}.Key()
		}
		r.TargetKey = key
		r.HostID = gpucontrol.CleanText(r.HostID, 64)
		r.MinerID = gpucontrol.CleanText(r.MinerID, 64)
		r.DeviceID = gpucontrol.CleanText(r.DeviceID, 64)
		r.Code = gpucontrol.CleanText(r.Code, 48)
		r.Message = gpucontrol.CleanText(r.Message, 160)
		cleaned = append(cleaned, r)
	}
	if len(targets) == 0 {
		if len(cleaned) == 0 {
			return nil, summary, state, errors.New("缺少执行结果")
		}
		return cleaned, summary, state, nil
	}
	byKey := make(map[string]gpucontrol.OperationResult, len(cleaned))
	for _, r := range cleaned {
		byKey[r.TargetKey] = r
	}
	final := make([]gpucontrol.OperationResult, 0, len(targets))
	for _, t := range targets {
		r, ok := byKey[t.Key()]
		if !ok {
			r = gpucontrol.OperationResult{
				TargetKey: t.Key(), HostID: t.HostID, MinerID: t.MinerID, DeviceID: t.DeviceID,
				Status: gpucontrol.ResultFailed, Code: "missing_result", Message: "执行端未返回该目标结果",
			}
		} else {
			r.TargetKey = t.Key()
			r.HostID, r.MinerID, r.DeviceID = t.HostID, t.MinerID, t.DeviceID
		}
		final = append(final, r)
	}
	return final, summary, state, nil
}

func (h *GPUControlHub) Preflight(agentID, action string, targets []gpucontrol.Target, params gpucontrol.OperationParams, ackRisk bool) (gpuPreflightResult, error) {
	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked(now)
	return h.preflightLocked(now, agentID, action, targets, params, ackRisk)
}

func (h *GPUControlHub) preflightLocked(now int64, agentID, action string, rawTargets []gpucontrol.Target, params gpucontrol.OperationParams, ackRisk bool) (gpuPreflightResult, error) {
	if !gpucontrol.IsAllowedAction(action) {
		return gpuPreflightResult{}, newGPUAPIError(400, "invalid_action", "不支持的 GPU 动作")
	}
	resolvedParams, err := gpucontrol.ResolveOperationParams(action, params)
	if err != nil {
		return gpuPreflightResult{}, newGPUAPIError(400, "invalid_params", err.Error())
	}
	params = resolvedParams
	targets, err := gpucontrol.NormalizeTargets(action, rawTargets)
	if err != nil {
		return gpuPreflightResult{}, newGPUAPIError(400, "invalid_targets", err.Error())
	}
	if err := gpucontrol.ValidateParams(action, params); err != nil {
		return gpuPreflightResult{}, newGPUAPIError(400, "invalid_params", err.Error())
	}
	if !gpucontrol.ValidGatewayID(agentID) {
		return gpuPreflightResult{}, newGPUAPIError(400, "invalid_agent_id", "GPU 网关 ID 无效")
	}
	pf := gpuPreflightResult{
		Action: action, Risk: gpucontrol.RiskForAction(action),
		RequiresMaintenance: gpucontrol.RequiresMaintenanceWindow(action),
		MaintenanceOk:       h.maintenanceAllows(now),
		RequiresRiskAck:     gpucontrol.RequiresRiskAck(action),
		AcknowledgeRisk:     ackRisk,
		Targets:             targets, Params: params, MaxTargets: gpucontrol.MaxTargetsPerOp,
	}
	blocked := func(code, reason string) (gpuPreflightResult, error) {
		pf.Eligible = false
		pf.BlockedCode = code
		pf.BlockedReason = reason
		return pf, nil
	}
	if action != gpucontrol.ActionRefresh && !h.enabled {
		return blocked("gpu_control_disabled", "服务端 GPU 群控总开关未开启")
	}
	if pf.RequiresMaintenance && !pf.MaintenanceOk {
		return blocked("outside_maintenance_window", "当前不在服务器维护窗口内")
	}
	if pf.RequiresRiskAck && !ackRisk {
		return blocked("risk_ack_required", "高风险动作需要勾选风险确认")
	}
	if action == gpucontrol.ActionHostReboot && !h.hostRebootEnabled {
		return blocked("host_reboot_disabled", "服务端主机重启开关未开启")
	}
	if strings.HasPrefix(action, "tune_") && !h.tuningEnabled {
		return blocked("tuning_disabled", "服务端 GPU 调参开关未开启")
	}
	agent := h.agents[agentID]
	if agent == nil {
		return gpuPreflightResult{}, newGPUAPIError(404, "unknown_agent", "GPU 网关不存在")
	}
	if agent.RevokedAtTs != 0 {
		return blocked("agent_revoked", "GPU 网关已撤销")
	}
	if !h.agentOnlineLocked(agent, now) {
		return blocked("gateway_offline", "GPU 网关离线")
	}
	if h.activeOperationsLocked(agentID) > 0 {
		return blocked("agent_busy", "该 GPU 网关已有活动任务")
	}
	inv := h.inventories[agentID]
	if inv == nil {
		return blocked("inventory_unavailable", "GPU 网关尚未上报主机库存")
	}
	if action != gpucontrol.ActionRefresh && now-inv.ReportedAtTs > gpucontrol.OfflineAfterMs/1000 {
		return blocked("inventory_stale", "GPU 主机库存已过期")
	}
	hostMap := make(map[string]*gpucontrol.GPUHost, len(inv.Snapshot.Hosts))
	for i := range inv.Snapshot.Hosts {
		hostMap[inv.Snapshot.Hosts[i].HostID] = &inv.Snapshot.Hosts[i]
	}
	if action == gpucontrol.ActionTuneReset && len(targets) == 0 {
		for _, host := range inv.Snapshot.Hosts {
			if host.Online && host.Capabilities.Tuning {
				pf.Eligible = true
				return pf, nil
			}
		}
		return blocked("capability_unsupported", "没有支持调参的在线 GPU 主机")
	}
	for _, t := range targets {
		host := hostMap[t.HostID]
		if host == nil {
			return blocked("host_not_found", "库存中不存在目标 GPU 主机")
		}
		if !host.Online {
			return blocked("host_offline", "目标 GPU 主机离线")
		}
		switch action {
		case gpucontrol.ActionRefresh, gpucontrol.ActionHostReboot:
			if action == gpucontrol.ActionHostReboot && !host.Capabilities.HostReboot {
				return blocked("capability_unsupported", "目标主机未开启主机重启能力")
			}
		case gpucontrol.ActionMinerStart, gpucontrol.ActionMinerStop, gpucontrol.ActionMinerRestart, gpucontrol.ActionApplyTemplate:
			var miner *gpucontrol.GPUMinerInstance
			for i := range host.Miners {
				if host.Miners[i].MinerID == t.MinerID {
					miner = &host.Miners[i]
					break
				}
			}
			if miner == nil {
				return blocked("miner_not_found", "目标矿工实例不存在")
			}
			if action == gpucontrol.ActionApplyTemplate {
				if !host.Capabilities.TemplateApply {
					return blocked("capability_unsupported", "目标主机不支持模板切换")
				}
				var tpl *gpucontrol.TemplateSummary
				for i := range agent.TemplateSummaries {
					if agent.TemplateSummaries[i].TemplateID == params.TemplateID {
						tpl = &agent.TemplateSummaries[i]
						break
					}
				}
				if tpl == nil {
					return blocked("template_not_found", "站点网关未同步该模板")
				}
				if miner.Kind != tpl.MinerKind {
					return blocked("template_kind_mismatch", "模板的挖矿软件类型与矿工实例不一致")
				}
			} else if !host.Capabilities.MinerControl {
				return blocked("capability_unsupported", "目标主机不支持矿工进程控制")
			}
		case gpucontrol.ActionTunePower, gpucontrol.ActionTuneFan, gpucontrol.ActionTuneClocks, gpucontrol.ActionTuneProfile, gpucontrol.ActionTuneReset:
			var dev *gpucontrol.GPUDevice
			for i := range host.GPUs {
				if host.GPUs[i].DeviceID == t.DeviceID {
					dev = &host.GPUs[i]
					break
				}
			}
			if dev == nil {
				return blocked("device_not_found", "目标 GPU 设备不存在")
			}
			if !host.Capabilities.Tuning {
				return blocked("capability_unsupported", "目标主机未开启 GPU 调参能力")
			}
			if code, reason := checkDeviceTuningCaps(dev, action, params); code != "" {
				return blocked(code, reason)
			}
		}
	}
	pf.Eligible = true
	return pf, nil
}

func checkDeviceTuningCaps(dev *gpucontrol.GPUDevice, action string, params gpucontrol.OperationParams) (string, string) {
	caps := dev.TuningCaps
	rangeCheck := func(r *gpucontrol.TuningRange, value int64, label string) (string, string) {
		if r == nil || !r.Supported {
			return "capability_unsupported", fmt.Sprintf("目标 GPU 不支持调整%s", label)
		}
		if value < r.Min || value > r.Max {
			return "out_of_range", fmt.Sprintf("%s超出设备允许范围（%d-%d）", label, r.Min, r.Max)
		}
		return "", ""
	}
	switch action {
	case gpucontrol.ActionTunePower:
		if params.Watts == nil {
			return "invalid_params", "缺少 watts"
		}
		return rangeCheck(caps.PowerLimit, int64(*params.Watts), "功耗墙")
	case gpucontrol.ActionTuneFan:
		if caps.Fan == nil || !caps.Fan.Supported {
			return "capability_unsupported", "目标 GPU 不支持调整风扇"
		}
		if params.FanMode == "manual" && params.FanPercent != nil {
			return rangeCheck(caps.Fan, int64(*params.FanPercent), "风扇转速")
		}
		return "", ""
	case gpucontrol.ActionTuneClocks:
		if params.CoreOffsetMHz != nil {
			if code, reason := rangeCheck(caps.CoreClockOffset, int64(*params.CoreOffsetMHz), "核心频率偏移"); code != "" {
				return code, reason
			}
		}
		if params.MemOffsetMHz != nil {
			if code, reason := rangeCheck(caps.MemClockOffset, int64(*params.MemOffsetMHz), "显存频率偏移"); code != "" {
				return code, reason
			}
		}
		return "", ""
	case gpucontrol.ActionTuneProfile:
		if params.Watts != nil {
			if code, reason := rangeCheck(caps.PowerLimit, int64(*params.Watts), "功耗墙"); code != "" {
				return code, reason
			}
		}
		if params.FanMode != "" {
			if caps.Fan == nil || !caps.Fan.Supported {
				return "capability_unsupported", "目标 GPU 不支持调整风扇"
			}
			if params.FanMode == "manual" && params.FanPercent != nil {
				if code, reason := rangeCheck(caps.Fan, int64(*params.FanPercent), "风扇转速"); code != "" {
					return code, reason
				}
			}
		}
		if params.CoreOffsetMHz != nil {
			if code, reason := rangeCheck(caps.CoreClockOffset, int64(*params.CoreOffsetMHz), "核心频率偏移"); code != "" {
				return code, reason
			}
		}
		if params.MemOffsetMHz != nil {
			if code, reason := rangeCheck(caps.MemClockOffset, int64(*params.MemOffsetMHz), "显存频率偏移"); code != "" {
				return code, reason
			}
		}
		if params.CoreClockLockMHz != nil {
			if code, reason := rangeCheck(caps.CoreClockLock, int64(*params.CoreClockLockMHz), "核心锁频"); code != "" {
				return code, reason
			}
		}
		if params.MemClockLockMHz != nil {
			if code, reason := rangeCheck(caps.MemClockLock, int64(*params.MemClockLockMHz), "显存锁频"); code != "" {
				return code, reason
			}
		}
		return "", ""
	case gpucontrol.ActionTuneReset:
		return "", ""
	}
	return "", ""
}

func validIdempotencyKey(key string) bool {
	if len(key) < 8 || len(key) > 100 {
		return false
	}
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func cloneGPUOperation(op *gpuOperation) *gpuOperation {
	if op == nil {
		return nil
	}
	cp := *op
	cp.Targets = append([]gpucontrol.Target(nil), op.Targets...)
	cp.Results = append([]gpucontrol.OperationResult(nil), op.Results...)
	return &cp
}

func (h *GPUControlHub) CreateOperation(actor, agentID, action string, targets []gpucontrol.Target, params gpucontrol.OperationParams, ackRisk bool, idemKey string) (*gpuOperation, bool, error) {
	actor = gpucontrol.CleanText(actor, 64)
	if actor == "" {
		actor = "admin"
	}
	idemKey = strings.TrimSpace(idemKey)
	if !validIdempotencyKey(idemKey) {
		return nil, false, newGPUAPIError(400, "invalid_idempotency_key", "缺少或无效的 Idempotency-Key（8-100 位安全字符）")
	}
	if !gpucontrol.IsAllowedAction(action) {
		return nil, false, newGPUAPIError(400, "invalid_action", "不支持的 GPU 动作")
	}
	resolvedParams, err := gpucontrol.ResolveOperationParams(action, params)
	if err != nil {
		return nil, false, newGPUAPIError(400, "invalid_params", err.Error())
	}
	params = resolvedParams
	normTargets, err := gpucontrol.NormalizeTargets(action, targets)
	if err != nil {
		return nil, false, newGPUAPIError(400, "invalid_targets", err.Error())
	}
	if err := gpucontrol.ValidateParams(action, params); err != nil {
		return nil, false, newGPUAPIError(400, "invalid_params", err.Error())
	}
	digestRaw, _ := json.Marshal(struct {
		AgentID string                     `json:"agent_id"`
		Action  string                     `json:"action"`
		Targets []gpucontrol.Target        `json:"targets"`
		Params  gpucontrol.OperationParams `json:"params"`
	}{agentID, action, normTargets, params})
	sum := sha256.Sum256(digestRaw)
	digest := hex.EncodeToString(sum[:])

	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked(now)
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op != nil && op.AgentID == agentID && op.IdempotencyKey == idemKey {
			if op.RequestDigest != digest {
				return nil, false, newGPUAPIError(409, "idempotency_conflict", "相同 Idempotency-Key 对应了不同的任务参数")
			}
			return cloneGPUOperation(op), true, nil
		}
	}
	pf, err := h.preflightLocked(now, agentID, action, normTargets, params, ackRisk)
	if err != nil {
		return nil, false, err
	}
	if !pf.Eligible {
		return nil, false, newGPUAPIError(422, pf.BlockedCode, pf.BlockedReason)
	}
	agent := h.agents[agentID]
	opID, err := gpucontrol.NewOperationID()
	if err != nil {
		return nil, false, newGPUAPIError(500, "internal_error", "生成任务 ID 失败")
	}
	op := &gpuOperation{
		ID: opID, IdempotencyKey: idemKey, Action: action, AgentID: agentID, SiteID: agent.SiteID,
		Targets: normTargets, Params: params, RequestDigest: digest, AcknowledgedRisk: ackRisk,
		State: gpucontrol.StateQueued, Summary: gpucontrol.OperationSummary{Total: len(normTargets)},
		CreatedBy: actor, CreatedAtTs: now, ExpiresAtTs: now + gpucontrol.OperationTTLSec, UpdatedAtTs: now,
	}
	h.operations[op.ID] = op
	h.opOrder = append(h.opOrder, op.ID)
	if err := h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: op}); err != nil {
		delete(h.operations, op.ID)
		h.opOrder = h.opOrder[:len(h.opOrder)-1]
		return nil, false, newGPUAPIError(500, "persist_failed", "保存 GPU 任务失败")
	}
	h.appendAuditLocked(actor, "operation_created", op.SiteID, op.AgentID, op.ID, "ok",
		fmt.Sprintf("创建 GPU 任务：%s，目标 %d 个，风险 %s", op.Action, len(op.Targets), gpucontrol.RiskForAction(op.Action)))
	return cloneGPUOperation(op), false, nil
}

func (h *GPUControlHub) CancelOperation(id, actor string) error {
	actor = gpucontrol.CleanText(actor, 64)
	if actor == "" {
		actor = "admin"
	}
	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked(now)
	op := h.operations[id]
	if op == nil {
		return newGPUAPIError(404, "unknown_operation", "GPU 任务不存在")
	}
	if op.State != gpucontrol.StateQueued {
		return newGPUAPIError(409, "operation_not_cancellable", "仅未派发的任务可以取消")
	}
	op.State = gpucontrol.StateCancelled
	op.EndedAtTs = now
	op.UpdatedAtTs = now
	op.ErrorCode = "cancelled"
	op.Error = "任务已取消"
	_ = h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: op})
	h.appendAuditLocked(actor, "operation_cancelled", op.SiteID, op.AgentID, op.ID, "ok", "取消未派发的 GPU 任务")
	return nil
}

func (h *GPUControlHub) operationView(op *gpuOperation) gpuOperationView {
	return gpuOperationView{
		ID: op.ID, Action: op.Action, Risk: gpucontrol.RiskForAction(op.Action),
		AgentID: op.AgentID, SiteID: op.SiteID,
		Targets: append([]gpucontrol.Target(nil), op.Targets...), Params: op.Params,
		AcknowledgedRisk: op.AcknowledgedRisk, State: op.State, Terminal: gpucontrol.IsTerminalState(op.State),
		Summary: op.Summary, Results: append([]gpucontrol.OperationResult(nil), op.Results...),
		CreatedBy: op.CreatedBy, CreatedAtTs: op.CreatedAtTs, ExpiresAtTs: op.ExpiresAtTs,
		DispatchedAtTs: op.DispatchedAtTs, StartedAtTs: op.StartedAtTs, EndedAtTs: op.EndedAtTs,
		UpdatedAtTs: op.UpdatedAtTs, DeliveryAttempts: op.DeliveryAttempts,
		ErrorCode: op.ErrorCode, Error: op.Error,
	}
}

func (h *GPUControlHub) GetOperation(id string) (gpuOperationView, error) {
	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked(now)
	op := h.operations[id]
	if op == nil {
		return gpuOperationView{}, newGPUAPIError(404, "unknown_operation", "GPU 任务不存在")
	}
	return h.operationView(op), nil
}

func (h *GPUControlHub) ListOperations(stateFilter, agentFilter string) []gpuOperationView {
	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sweepLocked(now)
	out := make([]gpuOperationView, 0)
	for i := len(h.opOrder) - 1; i >= 0; i-- {
		op := h.operations[h.opOrder[i]]
		if op == nil {
			continue
		}
		if stateFilter != "" && op.State != stateFilter {
			continue
		}
		if agentFilter != "" && op.AgentID != agentFilter {
			continue
		}
		out = append(out, h.operationView(op))
	}
	return out
}

func (h *GPUControlHub) sweepLocked(now int64) {
	var changed []*gpuOperation
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op == nil {
			continue
		}
		if op.State == gpucontrol.StateQueued && now >= op.ExpiresAtTs {
			op.State = gpucontrol.StateExpired
			op.ErrorCode = "operation_expired"
			op.Error = "任务在派发前过期"
			op.EndedAtTs = now
			op.UpdatedAtTs = now
			changed = append(changed, op)
			h.appendAuditLocked("server", "operation_finished", op.SiteID, op.AgentID, op.ID, op.State, "GPU 任务过期")
		} else if (op.State == gpucontrol.StateDispatched || op.State == gpucontrol.StateRunning) && now >= op.ExpiresAtTs {
			op.State = gpucontrol.StateUnknown
			op.ErrorCode = "result_timeout"
			op.Error = "执行端未在有效期内返回结果"
			op.EndedAtTs = now
			op.UpdatedAtTs = now
			changed = append(changed, op)
			h.appendAuditLocked("server", "operation_finished", op.SiteID, op.AgentID, op.ID, op.State, "GPU 任务结果超时")
		}
	}
	for _, op := range changed {
		_ = h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: op})
	}
}

func (h *GPUControlHub) selectDispatchLocked(agent *gpuAgent, now int64) ([]gpucontrol.OperationDispatch, int) {
	var active []*gpuOperation
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op != nil && op.AgentID == agent.AgentID && gpucontrol.IsActiveState(op.State) {
			active = append(active, op)
		}
	}
	var chosen *gpuOperation
	for _, op := range active {
		if op.State == gpucontrol.StateQueued && now < op.ExpiresAtTs {
			chosen = op
			break
		}
		if op.State == gpucontrol.StateDispatched && now-op.LastDeliveryAtTs >= gpucontrol.LeaseAfterMs/1000 && now < op.ExpiresAtTs {
			chosen = op
			break
		}
	}
	if chosen == nil {
		return nil, len(active)
	}
	if chosen.State == gpucontrol.StateQueued {
		chosen.State = gpucontrol.StateDispatched
		chosen.DispatchedAtTs = now
	}
	chosen.LastDeliveryAtTs = now
	chosen.DeliveryAttempts++
	chosen.UpdatedAtTs = now
	_ = h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: chosen})
	pending := []gpucontrol.OperationDispatch{{
		ID: chosen.ID, Action: chosen.Action, Targets: append([]gpucontrol.Target(nil), chosen.Targets...),
		Params: chosen.Params, CreatedAtTs: chosen.CreatedAtTs, ExpiresAtTs: chosen.ExpiresAtTs,
	}}
	return pending, len(active) - 1
}

func sortGPUResultsByTarget(results []gpucontrol.OperationResult) []gpucontrol.OperationResult {
	out := append([]gpucontrol.OperationResult(nil), results...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].TargetKey < out[j].TargetKey })
	return out
}
