package server

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

func writeFleetAPIError(w http.ResponseWriter, err error) {
	var fe *fleetControlError
	if errors.As(err, &fe) {
		writeJSON(w, fe.Status, map[string]any{"ok": false, "error_code": fe.Code, "error": fe.Message})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error_code": "internal_error", "error": "服务端处理请求失败"})
}

func decodeFleetAPIJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	const maxBody = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(body) > maxBody {
		return fleetErr(http.StatusRequestEntityTooLarge, "body_too_large", "请求体超过大小上限")
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return fleetErr(http.StatusBadRequest, "invalid_json", "请求体不能为空")
	}
	if err := decodeStrictJSONBytes(body, dst); err != nil {
		return fleetErr(http.StatusBadRequest, "invalid_json", "请求 JSON 格式无效")
	}
	return nil
}

func fleetQueryInt(r *http.Request, name string, def int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fleetErr(http.StatusBadRequest, "invalid_query", "查询参数 "+name+" 必须是整数")
	}
	return n, nil
}

func fleetPathOperationID(path, suffix string) string {
	rest := strings.TrimPrefix(path, "/api/fleet-control/operations/")
	rest = strings.TrimSuffix(rest, suffix)
	return strings.Trim(rest, "/")
}

// handleFleetControlRoute serves all Stage A administrator control-plane
// routes. It is called only after the existing admin session check.
func (p *PanelServer) handleFleetControlRoute(w http.ResponseWriter, r *http.Request, path string) bool {
	const prefix = "/api/fleet-control/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	h := p.fleetControl
	if h == nil {
		writeFleetAPIError(w, fleetErr(http.StatusServiceUnavailable, "unavailable", "矿场群控控制面未初始化"))
		return true
	}
	now := h.nowMs()
	rest := strings.TrimPrefix(path, prefix)
	wrongMethod := func() {
		writeFleetAPIError(w, fleetErr(http.StatusMethodNotAllowed, "method_not_allowed", "请求方法不允许"))
	}
	switch {
	case rest == "overview":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		ov, err := h.Overview(now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "overview": ov})
		return true

	case rest == "pool-presets":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		ctx, err := h.PoolPresetContext(now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "now_ts": ctx.NowTs, "presets": ctx.Presets,
			"farm_coins": ctx.FarmCoins, "defaults": ctx.Defaults,
		})
		return true

	case rest == "agents":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		agents, err := h.ListAgents(now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "agents": agents, "now_ts": now})
		return true

	case rest == "agents/enroll-token":
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetASIC) {
			return true
		}
		var req struct {
			SiteName string `json:"site_name"`
			TTLSec   int    `json:"ttl_sec,omitempty"`
		}
		if err := decodeFleetAPIJSON(r, &req); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		info, err := h.IssueEnrollmentToken(req.SiteName, req.TTLSec, "admin")
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "token": info.Token, "site_id": info.SiteID, "expires_at_ts": info.ExpiresAtTs,
		})
		return true

	case strings.HasPrefix(rest, "agents/") && strings.HasSuffix(rest, "/purge"):
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		agentID := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(rest, "agents/"), "/purge"), "/")
		if !fleetcontrol.ValidAgentID(agentID) {
			writeFleetAPIError(w, fleetErr(http.StatusNotFound, "agent_not_found", "未找到该站点代理"))
			return true
		}
		if err := h.PurgeRevokedAgent(agentID, "admin"); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return true

	case strings.HasPrefix(rest, "agents/") && strings.HasSuffix(rest, "/revoke"):
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		agentID := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(rest, "agents/"), "/revoke"), "/")
		if !fleetcontrol.ValidAgentID(agentID) {
			writeFleetAPIError(w, fleetErr(http.StatusNotFound, "agent_not_found", "未找到该站点代理"))
			return true
		}
		if err := h.RevokeAgent(agentID, "admin"); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return true

	case rest == "miners":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		page, err := fleetQueryInt(r, "page", 1)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		pageSize, err := fleetQueryInt(r, "page_size", 50)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		qv := r.URL.Query()
		pinRaw := strings.ToLower(strings.TrimSpace(qv.Get("pin_mismatch")))
		pinMismatch := pinRaw == "1" || pinRaw == "true" || pinRaw == "on" || pinRaw == "yes"
		items, total, pg, ps := h.ListMiners(fleetMinerQuery{
			Site: qv.Get("site"), Agent: qv.Get("agent"), Search: qv.Get("q"), Status: qv.Get("status"),
			Writable: qv.Get("writable"), Sort: qv.Get("sort"), Order: qv.Get("order"),
			PinMismatch: pinMismatch,
			Page:        page, PageSize: pageSize,
		}, now)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "miners": items, "total": total, "page": pg, "page_size": ps, "now_ts": now,
		})
		return true

	case rest == "operations/preflight":
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetASIC) {
			return true
		}
		var req struct {
			AgentID string          `json:"agent_id"`
			Action  string          `json:"action"`
			Targets []string        `json:"targets"`
			Params  json.RawMessage `json:"params,omitempty"`
		}
		if err := decodeFleetAPIJSON(r, &req); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		pf, err := h.PreflightWithParams(req.AgentID, req.Action, req.Targets, req.Params)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preflight": pf})
		return true

	case rest == "operations":
		if r.Method == http.MethodGet {
			ops, err := h.ListOperations(r.URL.Query().Get("state"), r.URL.Query().Get("agent"), now)
			if err != nil {
				writeFleetAPIError(w, err)
				return true
			}
			page, err := fleetQueryInt(r, "page", 1)
			if err != nil {
				writeFleetAPIError(w, err)
				return true
			}
			pageSize, err := fleetQueryInt(r, "page_size", 50)
			if err != nil {
				writeFleetAPIError(w, err)
				return true
			}
			if page <= 0 {
				page = 1
			}
			if pageSize <= 0 {
				pageSize = 50
			}
			if pageSize > 200 {
				pageSize = 200
			}
			total := len(ops)
			start := (page - 1) * pageSize
			if start > total {
				start = total
			}
			end := start + pageSize
			if end > total {
				end = total
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "operations": ops[start:end], "total": total, "page": page, "page_size": pageSize,
			})
			return true
		}
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetASIC) {
			return true
		}
		var req struct {
			AgentID            string          `json:"agent_id"`
			Action             string          `json:"action"`
			Targets            []string        `json:"targets"`
			Params             json.RawMessage `json:"params,omitempty"`
			ConfirmationPhrase string          `json:"confirmation_phrase,omitempty"`
			AcknowledgeRisk    bool            `json:"acknowledge_risk,omitempty"`
			Idempotency        string          `json:"idempotency_key,omitempty"`
		}
		if err := decodeFleetAPIJSON(r, &req); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			key = req.Idempotency
		}
		op, replayed, err := h.CreateOperation(req.AgentID, req.Action, req.Targets, req.Params, req.ConfirmationPhrase, req.AcknowledgeRisk, key, "admin")
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		view, err := h.GetOperation(op.ID, now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		status := http.StatusCreated
		if replayed {
			status = http.StatusOK
		}
		writeJSON(w, status, map[string]any{"ok": true, "operation": view, "replayed": replayed})
		return true

	case strings.HasPrefix(rest, "operations/") && strings.HasSuffix(rest, "/confirm"):
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetASIC) {
			return true
		}
		id := fleetPathOperationID(path, "/confirm")
		var req struct {
			Phrase          string `json:"phrase"`
			AcknowledgeRisk bool   `json:"acknowledge_risk,omitempty"`
		}
		if err := decodeFleetAPIJSON(r, &req); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		op, err := h.ConfirmOperation(id, req.Phrase, req.AcknowledgeRisk, "admin")
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		view, err := h.GetOperation(op.ID, now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "operation": view})
		return true

	case strings.HasPrefix(rest, "operations/") && strings.HasSuffix(rest, "/cancel"):
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		id := fleetPathOperationID(path, "/cancel")
		op, err := h.CancelOperation(id, "admin")
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		view, err := h.GetOperation(op.ID, now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "operation": view})
		return true

	case strings.HasPrefix(rest, "operations/") && !strings.Contains(strings.TrimPrefix(rest, "operations/"), "/"):
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		id := strings.TrimPrefix(rest, "operations/")
		view, err := h.GetOperation(id, now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "operation": view})
		return true

	case rest == "audit":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		limit, err := fleetQueryInt(r, "limit", 100)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		events, err := h.ListAudit(limit, now)
		if err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "events": events})
		return true

	case rest == "export.csv":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		p.handleFleetExportCSV(w, h, now)
		return true

	case rest == "settings":
		if p.cfg == nil {
			writeFleetAPIError(w, fleetErr(http.StatusServiceUnavailable, "unavailable", "服务端配置不可用"))
			return true
		}
		if r.Method == http.MethodGet {
			p.cfg.RLock()
			settings := map[string]any{
				"network_control_enabled":    h.NetworkControlEnabled(),
				"maintenance_window_enabled": p.cfg.FleetMaintenanceWindowEnabled,
				"maintenance_window_start":   p.cfg.FleetMaintenanceWindowStart,
				"maintenance_window_end":     p.cfg.FleetMaintenanceWindowEnd,
			}
			p.cfg.RUnlock()
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": true, "settings": settings,
			})
			return true
		}
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetASIC) {
			return true
		}
		var req struct {
			NetworkControlEnabled    *bool   `json:"network_control_enabled"`
			MaintenanceWindowEnabled *bool   `json:"maintenance_window_enabled"`
			MaintenanceWindowStart   *string `json:"maintenance_window_start"`
			MaintenanceWindowEnd     *string `json:"maintenance_window_end"`
		}
		if err := decodeFleetAPIJSON(r, &req); err != nil {
			writeFleetAPIError(w, err)
			return true
		}
		if req.NetworkControlEnabled == nil && req.MaintenanceWindowEnabled == nil && req.MaintenanceWindowStart == nil && req.MaintenanceWindowEnd == nil {
			writeFleetAPIError(w, fleetErr(http.StatusBadRequest, "invalid_request", "缺少需要更新的设置"))
			return true
		}
		p.cfg.Lock()
		oldNetwork := p.cfg.FleetNetworkEnabled
		oldMaintEnabled := p.cfg.FleetMaintenanceWindowEnabled
		oldMaintStart := p.cfg.FleetMaintenanceWindowStart
		oldMaintEnd := p.cfg.FleetMaintenanceWindowEnd
		if req.NetworkControlEnabled != nil {
			p.cfg.FleetNetworkEnabled = *req.NetworkControlEnabled
		}
		if req.MaintenanceWindowEnabled != nil {
			p.cfg.FleetMaintenanceWindowEnabled = *req.MaintenanceWindowEnabled
		}
		if req.MaintenanceWindowStart != nil {
			p.cfg.FleetMaintenanceWindowStart = strings.TrimSpace(*req.MaintenanceWindowStart)
		}
		if req.MaintenanceWindowEnd != nil {
			p.cfg.FleetMaintenanceWindowEnd = strings.TrimSpace(*req.MaintenanceWindowEnd)
		}
		newNetwork := p.cfg.FleetNetworkEnabled
		newMaintEnabled := p.cfg.FleetMaintenanceWindowEnabled
		newMaintStart := p.cfg.FleetMaintenanceWindowStart
		newMaintEnd := p.cfg.FleetMaintenanceWindowEnd
		p.cfg.Unlock()
		if err := h.SetMaintenanceWindow(newMaintEnabled, newMaintStart, newMaintEnd); err != nil {
			p.cfg.Lock()
			p.cfg.FleetNetworkEnabled = oldNetwork
			p.cfg.FleetMaintenanceWindowEnabled = oldMaintEnabled
			p.cfg.FleetMaintenanceWindowStart = oldMaintStart
			p.cfg.FleetMaintenanceWindowEnd = oldMaintEnd
			p.cfg.Unlock()
			writeFleetAPIError(w, fleetErr(http.StatusUnprocessableEntity, "invalid_maintenance_window", err.Error()))
			return true
		}
		if err := p.cfg.Save(); err != nil {
			p.cfg.Lock()
			p.cfg.FleetNetworkEnabled = oldNetwork
			p.cfg.FleetMaintenanceWindowEnabled = oldMaintEnabled
			p.cfg.FleetMaintenanceWindowStart = oldMaintStart
			p.cfg.FleetMaintenanceWindowEnd = oldMaintEnd
			p.cfg.Unlock()
			_ = h.SetMaintenanceWindow(oldMaintEnabled, oldMaintStart, oldMaintEnd)
			writeFleetAPIError(w, fleetErr(http.StatusServiceUnavailable, "persist_failed", "保存网络控制开关失败"))
			return true
		}
		h.SetNetworkControlEnabled(newNetwork)
		_ = h.AuditSettingsChange("admin", fmt.Sprintf("更新群控安全设置：网络高风险=%t，维护窗口=%t %s-%s", newNetwork, newMaintEnabled, newMaintStart, newMaintEnd))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": map[string]any{
			"network_control_enabled":    h.NetworkControlEnabled(),
			"maintenance_window_enabled": newMaintEnabled,
			"maintenance_window_start":   newMaintStart,
			"maintenance_window_end":     newMaintEnd,
		}})
		return true
	default:
		writeFleetAPIError(w, fleetErr(http.StatusNotFound, "not_found", fmt.Sprintf("未知群控接口: %s", rest)))
		return true
	}
}

func (p *PanelServer) handleFleetExportCSV(w http.ResponseWriter, h *FleetControlHub, now int64) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // Excel-friendly UTF-8 BOM
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"站点", "代理", "代理ID", "矿机IP", "品牌", "型号", "固件", "状态",
		"算力(GH/s)", "功耗(W)", "功耗模式", "芯片最高温(C)", "机位标签",
		"可写", "可刷新", "可点灯", "可调功耗", "可重启", "可改矿池", "可改网络",
		"采集合计时间(Unix ms)", "库存上报时间(Unix ms)",
	})
	h.mu.Lock()
	for _, id := range h.sortedAgentIDsLocked() {
		a := h.agents[id]
		inv := h.inventories[id]
		if a == nil || inv == nil {
			continue
		}
		siteName := ""
		if s := h.sites[a.SiteID]; s != nil {
			siteName = s.Name
		}
		for _, m := range inv.Snapshot.Miners {
			_ = cw.Write([]string{
				siteName, a.Name, a.AgentID, m.IP, m.Brand, m.Model, m.Firmware, m.Status,
				fmt.Sprintf("%.2f", m.HashrateGHS), strconv.Itoa(m.PowerWatts), m.PowerMode,
				fmt.Sprintf("%.2f", m.TempChipMax), m.Tag,
				fmt.Sprintf("%t", m.CanWrite), fmt.Sprintf("%t", m.CanRefresh), fmt.Sprintf("%t", m.CanBlink),
				fmt.Sprintf("%t", m.CanPowerMode), fmt.Sprintf("%t", m.CanReboot), fmt.Sprintf("%t", m.CanSetPools),
				fmt.Sprintf("%t", m.CanSetNetwork),
				fmt.Sprintf("%d", m.LastSuccessTs), fmt.Sprintf("%d", inv.ReportedAtTs),
			})
		}
	}
	h.mu.Unlock()
	cw.Flush()
	filename := "aerotunnel-fleet-control-" + time.UnixMilli(now).UTC().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}
