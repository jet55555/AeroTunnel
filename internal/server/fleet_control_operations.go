package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"

	"aerotunnel/internal/fleetcontrol"
)

type fleetControlError struct {
	Status  int
	Code    string
	Message string
}

func (e *fleetControlError) Error() string { return e.Message }

func fleetErr(status int, code, message string) error {
	return &fleetControlError{Status: status, Code: code, Message: message}
}

type fleetSkippedTarget struct {
	IP    string `json:"ip"`
	Code  string `json:"error_code"`
	Error string `json:"error"`
}

type fleetPreflight struct {
	Eligible             bool                 `json:"eligible"`
	AgentID              string               `json:"agent_id"`
	Action               string               `json:"action"`
	AgentOnline          bool                 `json:"agent_online"`
	Total                int                  `json:"total"`
	EligibleTargets      int                  `json:"eligible_targets"`
	Targets              []string             `json:"targets"`
	Skipped              []fleetSkippedTarget `json:"skipped"`
	BlockedErrorCode     string               `json:"blocked_error_code,omitempty"`
	BlockedErrorMessage  string               `json:"blocked_error_message,omitempty"`
	MaxBatch             int                  `json:"max_batch"`
	ExpiresInSec         int                  `json:"expires_in_sec"`
	Risk                 string               `json:"risk"`
	ConfirmationRequired bool                 `json:"confirmation_required"`
	ConfirmationPhrase   string               `json:"confirmation_phrase,omitempty"`
	AcknowledgeRisk      bool                 `json:"acknowledge_risk,omitempty"`
}

func (h *FleetControlHub) operationCopyLocked(id string) *fleetOperation {
	if op := h.operations[id]; op != nil {
		cp := *op
		cp.Targets = append([]string(nil), op.Targets...)
		cp.Results = append([]fleetcontrol.OperationResult(nil), op.Results...)
		cp.Params = fleetcontrol.ClonePayload(op.Params)
		cp.ParamsPreview = fleetcontrol.ClonePayload(op.ParamsPreview)
		return &cp
	}
	return nil
}

func operationEntry(op *fleetOperation) fleetJournalEntry {
	cp := *op
	cp.Targets = append([]string(nil), op.Targets...)
	cp.Results = append([]fleetcontrol.OperationResult(nil), op.Results...)
	cp.Params = fleetcontrol.ClonePayload(op.Params)
	cp.ParamsPreview = fleetcontrol.ClonePayload(op.ParamsPreview)
	return fleetJournalEntry{SchemaVersion: fleetJournalSchema, Kind: "operation", Operation: &cp}
}

func eventEntry(e fleetAuditEvent) fleetJournalEntry {
	cp := e
	return fleetJournalEntry{SchemaVersion: fleetJournalSchema, Kind: "event", Event: &cp}
}

// sweepLocked applies time-based terminal transitions. It returns operation
// copies and newly-created audit entries; callers that mutate state persist the
// result, while read-only callers may simply expose the current derived state.
func (h *FleetControlHub) sweepLocked(now int64) ([]*fleetOperation, []fleetAuditEvent) {
	var changed []*fleetOperation
	var events []fleetAuditEvent
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op == nil || fleetcontrol.IsTerminalState(op.State) || op.ExpiresAtTs > now {
			continue
		}
		old := op.State
		if old == fleetcontrol.StateQueued || old == fleetcontrol.StateWaitingConfirmation {
			op.State = fleetcontrol.StateExpired
			op.ErrorCode = "expired"
			op.Error = "任务在确认/派发前已过期，不会在代理恢复后自动执行"
		} else if old == fleetcontrol.StateDispatched || old == fleetcontrol.StateRunning {
			op.State = fleetcontrol.StateUnknown
			op.ErrorCode = "result_timeout"
			op.Error = "代理未在有效期内回传结果，状态未知；不会自动重试"
		}
		op.EndedAtTs = now
		op.UpdatedAtTs = now
		op.SealedParams = ""
		changed = append(changed, h.operationCopyLocked(id))
		evID, _ := fleetcontrol.NewRandomID("ev_", 8)
		ev := fleetAuditEvent{
			ID: evID, Ts: now, Actor: "system", Kind: "operation_expired",
			SiteID: op.SiteID, AgentID: op.AgentID, OperationID: op.ID,
			Outcome: op.State, Message: fmt.Sprintf("任务 %s 从 %s 转为 %s", op.ID, old, op.State),
		}
		events = append(events, ev)
	}
	return changed, events
}

func (h *FleetControlHub) flushSweepLocked(now int64) error {
	ops, events := h.sweepLocked(now)
	if len(ops) == 0 && len(events) == 0 {
		return nil
	}
	entries := make([]fleetJournalEntry, 0, len(ops)+len(events))
	for _, op := range ops {
		entries = append(entries, operationEntry(op))
	}
	for _, ev := range events {
		cp := ev
		h.events = append(h.events, cp)
		entries = append(entries, eventEntry(cp))
	}
	h.trimHistoryLocked(now)
	return h.appendJournalEntriesLocked(entries...)
}

func uniqueTargetsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (h *FleetControlHub) activeOperationLocked(agentID string) *fleetOperation {
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op != nil && op.AgentID == agentID && fleetcontrol.IsActiveState(op.State) {
			return op
		}
	}
	return nil
}

// actionAvailableLocked is the server-side rollout gate. Stage B enables only
// refresh and the bounded write actions; Stage C actions are added explicitly.
func (h *FleetControlHub) actionAvailableLocked(action string) bool {
	switch action {
	case fleetcontrol.ActionRefresh, fleetcontrol.ActionBlinkOn, fleetcontrol.ActionBlinkOff,
		fleetcontrol.ActionPowerNormal, fleetcontrol.ActionPowerLow, fleetcontrol.ActionPowerSleep, fleetcontrol.ActionReboot,
		fleetcontrol.ActionTag, fleetcontrol.ActionSetPools, fleetcontrol.ActionScan, fleetcontrol.ActionDiag:
		return true
	case fleetcontrol.ActionSetNetwork:
		return h.networkEnabled
	default:
		return false
	}
}

func fleetTargetSupportsAction(m fleetcontrol.InventoryMiner, action string) bool {
	switch action {
	case fleetcontrol.ActionRefresh:
		return m.CanRefresh
	case fleetcontrol.ActionBlinkOn, fleetcontrol.ActionBlinkOff:
		return m.CanBlink
	case fleetcontrol.ActionPowerNormal, fleetcontrol.ActionPowerLow, fleetcontrol.ActionPowerSleep:
		return m.CanPowerMode
	case fleetcontrol.ActionReboot:
		return m.CanReboot
	case fleetcontrol.ActionTag:
		return m.CanTag
	case fleetcontrol.ActionSetPools:
		return m.CanSetPools
	case fleetcontrol.ActionSetNetwork:
		return m.CanSetNetwork
	case fleetcontrol.ActionDiag:
		return m.CanRefresh
	case fleetcontrol.ActionScan:
		return true
	default:
		return false
	}
}

func fleetActionCapabilityCode(action string) string {
	switch action {
	case fleetcontrol.ActionRefresh:
		return "refresh_unsupported"
	case fleetcontrol.ActionBlinkOn, fleetcontrol.ActionBlinkOff:
		return "blink_unsupported"
	case fleetcontrol.ActionPowerNormal, fleetcontrol.ActionPowerLow, fleetcontrol.ActionPowerSleep:
		return "power_unsupported"
	case fleetcontrol.ActionReboot:
		return "reboot_unsupported"
	case fleetcontrol.ActionTag:
		return "tag_unsupported"
	case fleetcontrol.ActionSetPools:
		return "pools_unsupported"
	case fleetcontrol.ActionSetNetwork:
		return "network_unsupported"
	default:
		return "action_unsupported"
	}
}

func (h *FleetControlHub) preflightLocked(agentID, action string, targets []string, params json.RawMessage, now int64) (fleetPreflight, []string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action == fleetcontrol.ActionSetNetwork && !h.networkEnabled {
		return fleetPreflight{}, nil, fleetErr(http.StatusUnprocessableEntity, "network_control_disabled", "网络/IP 远程配置未启用（独立高风险开关默认关闭）")
	}
	if !h.actionAvailableLocked(action) {
		return fleetPreflight{}, nil, fleetErr(http.StatusUnprocessableEntity, "unsupported_action", "该群控动作尚未开放")
	}
	prepared, err := h.prepareActionParamsLocked(action, params)
	if err != nil {
		return fleetPreflight{}, nil, err
	}
	var norm []string
	if action == fleetcontrol.ActionScan {
		if len(targets) > 0 {
			return fleetPreflight{}, nil, fleetErr(http.StatusUnprocessableEntity, "invalid_targets", "网段扫描任务不接受矿机目标")
		}
		norm = []string{}
	} else {
		var err error
		norm, err = fleetcontrol.NormalizeTargets(targets)
		if err != nil {
			return fleetPreflight{}, nil, fleetErr(http.StatusUnprocessableEntity, "invalid_targets", err.Error())
		}
	}
	if action == fleetcontrol.ActionDiag && len(norm) != 1 {
		return fleetPreflight{}, nil, fleetErr(http.StatusUnprocessableEntity, "invalid_targets", "诊断包任务一次只能选择一个矿机目标")
	}
	agent := h.agents[strings.TrimSpace(agentID)]
	if agent == nil {
		return fleetPreflight{}, nil, fleetErr(http.StatusNotFound, "agent_not_found", "未找到该站点代理")
	}
	pf := fleetPreflight{
		AgentID: agent.AgentID, Action: action, Total: len(norm),
		MaxBatch: fleetcontrol.MaxTargetsPerOp, ExpiresInSec: fleetcontrol.OperationTTLSec,
		Risk:                 fleetcontrol.RiskForAction(action),
		ConfirmationRequired: fleetcontrol.RequiresConfirmation(action),
		AcknowledgeRisk:      fleetcontrol.RequiresRiskAck(action),
	}
	if pf.ConfirmationRequired {
		pf.ConfirmationPhrase = fleetcontrol.ConfirmationPhrase(action, len(norm))
	}
	pf.AgentOnline = h.agentOnlineLocked(agent, now)
	if fleetcontrol.RequiresMaintenanceWindow(action) && !h.maintenanceWindowAllowsLocked(now) {
		pf.BlockedErrorCode = "outside_maintenance_window"
		pf.BlockedErrorMessage = "当前不在管理员配置的维护窗口内"
	} else if agent.RevokedAtTs != 0 {
		pf.BlockedErrorCode = "agent_revoked"
		pf.BlockedErrorMessage = "该代理凭据已撤销，需重新纳管"
	} else if !pf.AgentOnline {
		pf.BlockedErrorCode = "agent_offline"
		pf.BlockedErrorMessage = "代理当前离线，无法创建或派发任务"
	} else if active := h.activeOperationLocked(agent.AgentID); active != nil {
		pf.BlockedErrorCode = "agent_busy"
		pf.BlockedErrorMessage = "该代理已有进行中的任务"
	}
	miners := make(map[string]fleetcontrol.InventoryMiner)
	if inv := h.inventories[agent.AgentID]; inv != nil {
		for _, m := range inv.Snapshot.Miners {
			miners[m.IP] = m
		}
	}
	for _, ip := range norm {
		if pf.BlockedErrorCode != "" {
			pf.Skipped = append(pf.Skipped, fleetSkippedTarget{IP: ip, Code: pf.BlockedErrorCode, Error: pf.BlockedErrorMessage})
			continue
		}
		m, ok := miners[ip]
		if !ok {
			pf.Skipped = append(pf.Skipped, fleetSkippedTarget{IP: ip, Code: "target_not_found", Error: "目标不在该代理最近一次库存中"})
			continue
		}
		if !fleetTargetSupportsAction(m, action) {
			code := fleetActionCapabilityCode(action)
			msg := "该目标当前不具备此群控能力"
			if action == fleetcontrol.ActionRefresh {
				msg = "该目标当前不具备刷新能力"
			}
			pf.Skipped = append(pf.Skipped, fleetSkippedTarget{IP: ip, Code: code, Error: msg})
			continue
		}
		pf.Targets = append(pf.Targets, ip)
	}
	if action == fleetcontrol.ActionSetNetwork && pf.BlockedErrorCode == "" && len(prepared.Secret) > 0 {
		var np fleetcontrol.NetworkParams
		if json.Unmarshal(prepared.Secret, &np) == nil && np.Mode == "static" && len(np.TargetIPs) > 0 {
			targetSet := make(map[string]bool, len(norm))
			for _, ip := range norm {
				targetSet[ip] = true
			}
			for oldIP := range np.TargetIPs {
				if !targetSet[oldIP] {
					return fleetPreflight{}, nil, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "网络目标 IP 映射包含不属于本任务的矿机")
				}
			}
			newOwners := map[string]string{}
			for _, oldIP := range norm {
				if newIP := strings.TrimSpace(np.TargetIPs[oldIP]); newIP != "" {
					newIP = net.ParseIP(newIP).To4().String()
					if prev, dup := newOwners[newIP]; dup && prev != oldIP {
						pf.BlockedErrorCode = "target_ip_conflict"
						pf.BlockedErrorMessage = "同批矿机的目标 IP 不能重复"
						break
					}
					newOwners[newIP] = oldIP
					if existing, ok := miners[newIP]; ok && !targetSet[newIP] && existing.IP == newIP {
						pf.BlockedErrorCode = "target_ip_conflict"
						pf.BlockedErrorMessage = "目标 IP 已被其他纳管矿机占用: " + newIP
						break
					}
				}
			}
		}
	}
	pf.EligibleTargets = len(pf.Targets)
	pf.Eligible = pf.EligibleTargets == len(norm) && pf.BlockedErrorCode == ""
	return pf, norm, nil
}

// Preflight returns advisory checks. The client agent remains the final
// authority on whether a target can actually be refreshed.
func (h *FleetControlHub) Preflight(agentID, action string, targets []string) (fleetPreflight, error) {
	return h.PreflightWithParams(agentID, action, targets, nil)
}

// PreflightWithParams validates action-specific parameters as well as target
// ownership/capability so the UI can show accurate preflight feedback.
func (h *FleetControlHub) PreflightWithParams(agentID, action string, targets []string, params json.RawMessage) (fleetPreflight, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.nowMs()
	if err := h.flushSweepLocked(now); err != nil {
		return fleetPreflight{}, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	pf, _, err := h.preflightLocked(agentID, action, targets, params, now)
	return pf, err
}

func operationRequestDigest(action string, targets []string, params []byte) string {
	h := sha256.New()
	h.Write([]byte(action))
	for _, ip := range targets {
		h.Write([]byte{0})
		h.Write([]byte(ip))
	}
	h.Write([]byte{0})
	h.Write(params)
	return hex.EncodeToString(h.Sum(nil))
}

type fleetPreparedParams struct {
	Safe    json.RawMessage
	Secret  json.RawMessage
	Preview json.RawMessage
}

func (h *FleetControlHub) prepareActionParamsLocked(action string, raw json.RawMessage) (fleetPreparedParams, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		switch action {
		case fleetcontrol.ActionTag, fleetcontrol.ActionSetPools, fleetcontrol.ActionSetNetwork, fleetcontrol.ActionScan:
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "该群控动作必须提供参数")
		}
		return fleetPreparedParams{}, nil
	}
	switch action {
	case fleetcontrol.ActionRefresh, fleetcontrol.ActionBlinkOn, fleetcontrol.ActionBlinkOff,
		fleetcontrol.ActionPowerNormal, fleetcontrol.ActionPowerLow, fleetcontrol.ActionPowerSleep, fleetcontrol.ActionReboot:
		return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "该群控动作不接受额外参数")
	case fleetcontrol.ActionTag:
		var req struct {
			Tag string `json:"tag"`
		}
		if err := decodeStrictJSONBytes(trimmed, &req); err != nil {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "标签参数格式无效")
		}
		req.Tag = fleetcontrol.CleanText(req.Tag, 32)
		if req.Tag == "" {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "请填写机位标签（最多 32 字）")
		}
		rawSafe, err := json.Marshal(fleetcontrol.TagParams{Tag: req.Tag})
		return fleetPreparedParams{Safe: rawSafe, Preview: rawSafe}, err
	case fleetcontrol.ActionDiag:
		var req fleetcontrol.DiagParams
		if err := decodeStrictJSONBytes(trimmed, &req); err != nil {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "诊断参数格式无效")
		}
		req.Symptom = fleetcontrol.CleanText(req.Symptom, 120)
		rawSafe, err := json.Marshal(req)
		return fleetPreparedParams{Safe: rawSafe, Preview: rawSafe}, err
	case fleetcontrol.ActionScan:
		var req fleetcontrol.ScanParams
		if err := decodeStrictJSONBytes(trimmed, &req); err != nil {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "扫描网段参数格式无效")
		}
		if len(req.Subnets) == 0 || len(req.Subnets) > 8 {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "请提供 1–8 个扫描网段")
		}
		clean := make([]string, 0, len(req.Subnets))
		seen := map[string]bool{}
		for _, s := range req.Subnets {
			s = fleetcontrol.CleanText(s, 64)
			if s == "" || seen[s] {
				continue
			}
			if _, _, err := net.ParseCIDR(s); err != nil && net.ParseIP(s) == nil {
				return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "扫描网段必须是 IPv4 或 CIDR")
			}
			seen[s] = true
			clean = append(clean, s)
		}
		if len(clean) == 0 {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "请提供至少一个有效扫描网段")
		}
		rawSafe, err := json.Marshal(fleetcontrol.ScanParams{Subnets: clean})
		return fleetPreparedParams{Safe: rawSafe, Preview: rawSafe}, err
	case fleetcontrol.ActionSetPools:
		var req fleetcontrol.SetPoolsParams
		if err := decodeStrictJSONBytes(trimmed, &req); err != nil {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "矿池参数格式无效")
		}
		req.TemplateID = strings.TrimSpace(req.TemplateID)
		if req.TemplateID != "" && len(req.Pools) > 0 {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "矿池模板与自定义矿池只能二选一")
		}
		if req.TemplateID != "" {
			if !strings.HasPrefix(req.TemplateID, "pt_") || len(req.TemplateID) < 8 || len(req.TemplateID) > 64 {
				return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "矿池模板标识无效")
			}
			rawSafe, _ := json.Marshal(map[string]string{"template_id": req.TemplateID})
			return fleetPreparedParams{Safe: rawSafe, Preview: rawSafe}, nil
		}
		if len(req.Pools) == 0 || len(req.Pools) > 3 {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "请选择一个站点矿池模板，或提供 1–3 个自定义矿池槽位")
		}
		for i := range req.Pools {
			p := &req.Pools[i]
			p.URL = strings.TrimSpace(p.URL)
			p.UserTemplate = strings.TrimSpace(p.UserTemplate)
			if p.URL == "" || len(p.URL) > 300 || len(p.UserTemplate) > 256 || len(p.Pass) > 256 {
				return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", fmt.Sprintf("第 %d 个矿池槽位参数无效", i+1))
			}
		}
		rawSecret, err := json.Marshal(fleetcontrol.SetPoolsParams{Pools: req.Pools})
		if err != nil {
			return fleetPreparedParams{}, err
		}
		preview, _ := json.Marshal(map[string]any{"mode": "custom", "pool_count": len(req.Pools)})
		return fleetPreparedParams{Secret: rawSecret, Preview: preview}, nil
	case fleetcontrol.ActionSetNetwork:
		if !h.networkEnabled {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "network_control_disabled", "网络/IP 远程配置未启用（独立高风险开关默认关闭）")
		}
		var req fleetcontrol.NetworkParams
		if err := decodeStrictJSONBytes(trimmed, &req); err != nil {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "网络参数格式无效")
		}
		req.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
		if req.Mode != "static" && req.Mode != "dhcp" {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "网络模式仅支持 static 或 dhcp")
		}
		req.Netmask = strings.TrimSpace(req.Netmask)
		req.Gateway = strings.TrimSpace(req.Gateway)
		req.Hostname = fleetcontrol.CleanText(req.Hostname, 63)
		if len(req.DNS) > 2 {
			return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "最多填写 2 个 DNS")
		}
		for _, d := range req.DNS {
			if ip := net.ParseIP(strings.TrimSpace(d)); ip == nil || ip.To4() == nil {
				return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "DNS 必须是 IPv4 地址")
			}
		}
		if req.Mode == "dhcp" {
			if len(req.TargetIPs) > 0 {
				return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "DHCP 模式不需要逐台目标 IP")
			}
		} else {
			if req.Netmask != "" {
				if ip := net.ParseIP(req.Netmask).To4(); ip == nil {
					return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "子网掩码无效")
				} else if ones, bits := net.IPMask(ip).Size(); bits != 32 || ones == 0 {
					return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "子网掩码无效")
				}
			}
			if req.Gateway != "" && net.ParseIP(req.Gateway).To4() == nil {
				return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "默认网关无效")
			}
			for oldIP, newIP := range req.TargetIPs {
				if net.ParseIP(strings.TrimSpace(oldIP)).To4() == nil || net.ParseIP(strings.TrimSpace(newIP)).To4() == nil {
					return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "invalid_params", "目标 IP 映射必须使用 IPv4")
				}
			}
		}
		rawSecret, err := json.Marshal(req)
		if err != nil {
			return fleetPreparedParams{}, err
		}
		preview, _ := json.Marshal(map[string]any{"mode": req.Mode, "target_ip_count": len(req.TargetIPs), "load_redacted": true})
		return fleetPreparedParams{Secret: rawSecret, Preview: preview}, nil
	default:
		return fleetPreparedParams{}, fleetErr(http.StatusUnprocessableEntity, "unsupported_action", "该群控动作尚未开放")
	}
}

// CreateRefresh is retained for Stage A callers and tests. New code uses
// CreateOperation with action-specific params and confirmation data.
func (h *FleetControlHub) CreateRefresh(agentID, action string, targets []string, idempotencyKey, actor string) (*fleetOperation, bool, error) {
	return h.CreateOperation(agentID, action, targets, nil, "", false, idempotencyKey, actor)
}

// CreateOperation validates one control-plane intent. Typed confirmation
// phrases are no longer required; all allowed actions are queued directly.
// Remote network changes still require explicit risk acknowledgement and the
// maintenance window still constrains all medium/high-risk writes.
func (h *FleetControlHub) CreateOperation(agentID, action string, targets []string, params json.RawMessage, confirmationPhrase string, acknowledgeRisk bool, idempotencyKey, actor string) (*fleetOperation, bool, error) {
	key := strings.TrimSpace(idempotencyKey)
	if !fleetcontrol.ValidRequestID(key) {
		return nil, false, fleetErr(http.StatusBadRequest, "invalid_idempotency_key", "缺少有效的 Idempotency-Key（8–100 个安全字符）")
	}
	action = strings.ToLower(strings.TrimSpace(action))
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.nowMs()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, false, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	if !h.actionAvailableLocked(action) {
		if action == fleetcontrol.ActionSetNetwork {
			return nil, false, fleetErr(http.StatusUnprocessableEntity, "network_control_disabled", "网络/IP 远程配置未启用（独立高风险开关默认关闭）")
		}
		return nil, false, fleetErr(http.StatusUnprocessableEntity, "unsupported_action", "该群控动作尚未开放")
	}
	if fleetcontrol.RequiresMaintenanceWindow(action) && !h.maintenanceWindowAllowsLocked(now) {
		return nil, false, fleetErr(http.StatusLocked, "outside_maintenance_window", "当前不在管理员配置的维护窗口内，写动作未创建")
	}
	rawParams := append([]byte(nil), bytes.TrimSpace(params)...)
	var norm []string
	if action == fleetcontrol.ActionScan {
		if len(targets) > 0 {
			return nil, false, fleetErr(http.StatusUnprocessableEntity, "invalid_targets", "网段扫描任务不接受矿机目标")
		}
		norm = []string{}
	} else {
		var err error
		norm, err = fleetcontrol.NormalizeTargets(targets)
		if err != nil {
			return nil, false, fleetErr(http.StatusUnprocessableEntity, "invalid_targets", err.Error())
		}
	}
	prepared, err := h.prepareActionParamsLocked(action, rawParams)
	if err != nil {
		return nil, false, err
	}
	digestParams := rawParams
	if len(prepared.Secret) == 0 {
		// Non-sensitive actions use their validated/canonical representation so
		// harmless field ordering/whitespace differences do not change replay semantics.
		digestParams = prepared.Safe
	}
	digest := operationRequestDigest(action, norm, digestParams)
	for _, id := range h.opOrder {
		old := h.operations[id]
		if old == nil || old.IdempotencyKey != key {
			continue
		}
		same := old.AgentID == strings.TrimSpace(agentID) && old.Action == action && uniqueTargetsEqual(old.Targets, norm) && (old.RequestDigest == "" || old.RequestDigest == digest)
		if same {
			return h.operationCopyLocked(old.ID), true, nil
		}
		return nil, false, fleetErr(http.StatusConflict, "idempotency_conflict", "同一 Idempotency-Key 已用于不同的任务内容")
	}
	pf, norm, err := h.preflightLocked(agentID, action, targets, rawParams, now)
	if err != nil {
		return nil, false, err
	}
	if !pf.Eligible {
		code := pf.BlockedErrorCode
		msg := pf.BlockedErrorMessage
		status := http.StatusConflict
		if code == "" {
			code = "targets_ineligible"
			for _, s := range pf.Skipped {
				msg = fmt.Sprintf("目标 %s 不可执行（%s）: %s", s.IP, s.Code, s.Error)
				code = s.Code
				break
			}
			status = http.StatusUnprocessableEntity
		}
		return nil, false, fleetErr(status, code, msg)
	}
	// Risk acknowledgement for remote network changes remains mandatory for API
	// callers even though typed confirmation phrases were removed.
	if fleetcontrol.RequiresRiskAck(action) && !acknowledgeRisk {
		return nil, false, fleetErr(http.StatusUnprocessableEntity, "risk_ack_required", "需要明确勾选已知晓该高风险操作的风险")
	}
	state := fleetcontrol.StateQueued
	confirmedAt := int64(0)
	opID, err := fleetcontrol.NewRandomID("op_", 12)
	if err != nil {
		return nil, false, err
	}
	agent := h.agents[strings.TrimSpace(agentID)]
	sealedParams := ""
	if len(prepared.Secret) > 0 {
		sealedParams, err = h.sealSensitiveLocked(prepared.Secret)
		if err != nil {
			return nil, false, fleetErr(http.StatusInternalServerError, "seal_failed", "服务端加密敏感任务参数失败")
		}
	}
	op := &fleetOperation{
		ID: opID, IdempotencyKey: key, Action: action,
		AgentID: agent.AgentID, SiteID: agent.SiteID, Targets: append([]string(nil), norm...),
		Params: fleetcontrol.ClonePayload(prepared.Safe), SealedParams: sealedParams,
		ParamsPreview: fleetcontrol.ClonePayload(prepared.Preview), RequestDigest: digest,
		State: state, Summary: fleetcontrol.OperationSummary{Total: len(norm)},
		CreatedBy: actor, CreatedAtTs: now, ExpiresAtTs: now + fleetcontrol.OperationTTLSec*1000, UpdatedAtTs: now,
		ConfirmedAtTs: confirmedAt,
	}
	evID, err := fleetcontrol.NewRandomID("ev_", 8)
	if err != nil {
		return nil, false, err
	}
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: actor, Kind: "operation_created", SiteID: agent.SiteID,
		AgentID: agent.AgentID, OperationID: op.ID, Outcome: op.State,
		Message: fmt.Sprintf("创建群控任务 %s（%d 台，10 分钟有效，风险=%s）", action, len(norm), fleetcontrol.RiskForAction(action)),
	}
	if err := h.appendJournalEntriesLocked(operationEntry(op), eventEntry(ev)); err != nil {
		return nil, false, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	h.operations[op.ID] = op
	h.opOrder = append(h.opOrder, op.ID)
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return h.operationCopyLocked(op.ID), false, nil
}

// ConfirmOperation moves a waiting_confirmation operation to queued only with
// the exact target-count phrase, and for high-risk network changes an explicit
// risk acknowledgement.
func (h *FleetControlHub) ConfirmOperation(id, phrase string, acknowledgeRisk bool, actor string) (*fleetOperation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.nowMs()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	op := h.operations[id]
	if op == nil {
		return nil, fleetErr(http.StatusNotFound, "operation_not_found", "未找到该任务")
	}
	if op.State != fleetcontrol.StateWaitingConfirmation {
		return nil, fleetErr(http.StatusConflict, "not_waiting_confirmation", "该任务不在待确认状态")
	}
	if fleetcontrol.RequiresMaintenanceWindow(op.Action) && !h.maintenanceWindowAllowsLocked(now) {
		return nil, fleetErr(http.StatusLocked, "outside_maintenance_window", "当前不在管理员配置的维护窗口内，任务不能确认")
	}
	want := fleetcontrol.ConfirmationPhrase(op.Action, len(op.Targets))
	if strings.TrimSpace(phrase) != want {
		return nil, fleetErr(http.StatusUnprocessableEntity, "confirmation_mismatch", "确认短语不匹配")
	}
	if fleetcontrol.RequiresRiskAck(op.Action) && !acknowledgeRisk {
		return nil, fleetErr(http.StatusUnprocessableEntity, "risk_ack_required", "需要明确勾选已知晓该高风险操作的风险")
	}
	updated := *op
	updated.State = fleetcontrol.StateQueued
	updated.ConfirmedAtTs = now
	updated.UpdatedAtTs = now
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: actor, Kind: "operation_confirmed", SiteID: op.SiteID,
		AgentID: op.AgentID, OperationID: op.ID, Outcome: updated.State,
		Message: fmt.Sprintf("管理员确认群控任务 %s（%d 台）", op.Action, len(op.Targets)),
	}
	if err := h.appendJournalEntriesLocked(operationEntry(&updated), eventEntry(ev)); err != nil {
		return nil, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	*op = updated
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return h.operationCopyLocked(op.ID), nil
}

// CancelOperation cancels only an operation that has never been dispatched.
func (h *FleetControlHub) CancelOperation(id, actor string) (*fleetOperation, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.nowMs()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	op := h.operations[id]
	if op == nil {
		return nil, fleetErr(http.StatusNotFound, "operation_not_found", "未找到该任务")
	}
	if op.State != fleetcontrol.StateQueued && op.State != fleetcontrol.StateWaitingConfirmation {
		return nil, fleetErr(http.StatusConflict, "not_cancellable", "仅尚未派发的排队任务可以取消")
	}
	updated := *op
	updated.State = fleetcontrol.StateCancelled
	updated.ErrorCode = "cancelled"
	updated.Error = "管理员已取消"
	updated.EndedAtTs = now
	updated.UpdatedAtTs = now
	updated.SealedParams = ""
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: actor, Kind: "operation_cancelled", SiteID: op.SiteID,
		AgentID: op.AgentID, OperationID: op.ID, Outcome: updated.State, Message: "管理员取消了未派发的群控任务",
	}
	if err := h.appendJournalEntriesLocked(operationEntry(&updated), eventEntry(ev)); err != nil {
		return nil, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	*op = updated
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return h.operationCopyLocked(op.ID), nil
}

func sortedOperationIDsForState(ops map[string]*fleetOperation) []string {
	ids := make([]string, 0, len(ops))
	for id := range ops {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := ops[ids[i]], ops[ids[j]]
		if a.CreatedAtTs != b.CreatedAtTs {
			return a.CreatedAtTs > b.CreatedAtTs
		}
		return ids[i] > ids[j]
	})
	return ids
}
