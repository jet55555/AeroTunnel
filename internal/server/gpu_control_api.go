package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"aerotunnel/internal/gpucontrol"
)

func writeGPUAPIError(w http.ResponseWriter, err error) {
	status, code, msg := 500, "internal_error", "服务器内部错误"
	var ae *gpuAPIError
	if errors.As(err, &ae) {
		status, code, msg = ae.Status, ae.Code, ae.Message
	} else if err != nil {
		msg = gpucontrol.SafeError(err.Error())
	}
	writeJSON(w, status, map[string]any{"ok": false, "error_code": code, "error": msg})
}

func decodeGPUAPIJSON(r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return newGPUAPIError(400, "invalid_request", "请求体为空")
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return newGPUAPIError(400, "invalid_request", "请求体无效或超过大小上限")
	}
	if err := decodeGPUStrictJSON(raw, dst); err != nil {
		return newGPUAPIError(400, "invalid_request", err.Error())
	}
	return nil
}

func gpuQueryInt(r *http.Request, key string, def int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, newGPUAPIError(400, "invalid_query", "查询参数无效")
	}
	return v, nil
}

func gpuPathID(rest, prefix, suffix string) string {
	id := strings.TrimPrefix(rest, prefix)
	if suffix != "" {
		id = strings.TrimSuffix(id, suffix)
	}
	return strings.Trim(id, "/")
}

// handleGPUControlRoute serves administrator GPU control APIs. It is called
// only after the existing admin session authentication check.
func (p *PanelServer) handleGPUControlRoute(w http.ResponseWriter, r *http.Request, path string) bool {
	const prefix = "/api/gpu-control/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	h := p.gpuControl
	if h == nil {
		writeGPUAPIError(w, newGPUAPIError(http.StatusServiceUnavailable, "unavailable", "GPU 控制面未初始化"))
		return true
	}
	rest := strings.TrimPrefix(path, prefix)
	wrongMethod := func() {
		writeGPUAPIError(w, newGPUAPIError(http.StatusMethodNotAllowed, "method_not_allowed", "请求方法不允许"))
	}
	now := h.nowSec()
	switch {
	case rest == "overview":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "overview": h.Overview(now)})
		return true
	case rest == "gateways":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "gateways": h.ListGateways(now)})
		return true
	case rest == "gateways/enroll-token":
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetGPU) {
			return true
		}
		var req struct {
			TTLSec int `json:"ttl_sec,omitempty"`
		}
		if r.ContentLength != 0 {
			if err := decodeGPUAPIJSON(r, &req); err != nil {
				writeGPUAPIError(w, err)
				return true
			}
		}
		token, siteID, expires, err := h.IssueEnrollmentToken("admin", req.TTLSec)
		if err != nil {
			writeGPUAPIError(w, newGPUAPIError(http.StatusBadRequest, "invalid_request", gpucontrol.SafeError(err.Error())))
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "token": token, "site_id": siteID, "expires_at_ts": expires,
		})
		return true
	case strings.HasPrefix(rest, "gateways/") && strings.HasSuffix(rest, "/revoke"):
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		id := gpuPathID(rest, "gateways/", "/revoke")
		if err := h.RevokeAgent(id, "admin"); err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return true
	case rest == "hosts":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hosts": h.ListHosts(now, r.URL.Query().Get("agent_id"))})
		return true
	case strings.HasPrefix(rest, "hosts/"):
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		id := gpuPathID(rest, "hosts/", "")
		host, ok := h.GetHost(now, id)
		if !ok {
			writeGPUAPIError(w, newGPUAPIError(http.StatusNotFound, "unknown_host", "GPU 主机不存在"))
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "host": host})
		return true
	case rest == "templates":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "templates": h.ListTemplateSummaries()})
		return true
	case rest == "operations/preflight":
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetGPU) {
			return true
		}
		var req struct {
			AgentID         string                     `json:"agent_id"`
			Action          string                     `json:"action"`
			Targets         []gpucontrol.Target        `json:"targets,omitempty"`
			Params          gpucontrol.OperationParams `json:"params,omitempty"`
			AcknowledgeRisk bool                       `json:"acknowledge_risk,omitempty"`
		}
		if err := decodeGPUAPIJSON(r, &req); err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		pf, err := h.Preflight(req.AgentID, req.Action, req.Targets, req.Params, req.AcknowledgeRisk)
		if err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "preflight": pf})
		return true
	case rest == "operations":
		if r.Method == http.MethodGet {
			ops := h.ListOperations(r.URL.Query().Get("state"), r.URL.Query().Get("agent"))
			page, err := gpuQueryInt(r, "page", 1)
			if err != nil {
				writeGPUAPIError(w, err)
				return true
			}
			pageSize, err := gpuQueryInt(r, "page_size", 50)
			if err != nil {
				writeGPUAPIError(w, err)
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
		if !p.requireFeatureLicense(w, featureFleetGPU) {
			return true
		}
		var req struct {
			AgentID         string                     `json:"agent_id"`
			Action          string                     `json:"action"`
			Targets         []gpucontrol.Target        `json:"targets,omitempty"`
			Params          gpucontrol.OperationParams `json:"params,omitempty"`
			AcknowledgeRisk bool                       `json:"acknowledge_risk,omitempty"`
			IdempotencyKey  string                     `json:"idempotency_key,omitempty"`
		}
		if err := decodeGPUAPIJSON(r, &req); err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			key = req.IdempotencyKey
		}
		op, replayed, err := h.CreateOperation("admin", req.AgentID, req.Action, req.Targets, req.Params, req.AcknowledgeRisk, key)
		if err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		view, err := h.GetOperation(op.ID)
		if err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		status := http.StatusCreated
		if replayed {
			status = http.StatusOK
		}
		writeJSON(w, status, map[string]any{"ok": true, "operation": view, "replayed": replayed})
		return true
	case strings.HasPrefix(rest, "operations/") && strings.HasSuffix(rest, "/cancel"):
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		id := gpuPathID(rest, "operations/", "/cancel")
		if err := h.CancelOperation(id, "admin"); err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		view, err := h.GetOperation(id)
		if err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "operation": view})
		return true
	case strings.HasPrefix(rest, "operations/"):
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		id := gpuPathID(rest, "operations/", "")
		view, err := h.GetOperation(id)
		if err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "operation": view})
		return true
	case rest == "audit":
		if r.Method != http.MethodGet {
			wrongMethod()
			return true
		}
		limit, err := gpuQueryInt(r, "limit", 100)
		if err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "events": h.ListAudit(limit)})
		return true
	case rest == "settings":
		if p.cfg == nil {
			writeGPUAPIError(w, newGPUAPIError(http.StatusServiceUnavailable, "unavailable", "服务端配置不可用"))
			return true
		}
		if r.Method == http.MethodGet {
			enabled, tuning, reboot := h.Switches()
			p.cfg.RLock()
			settings := map[string]any{
				"enabled":                    enabled,
				"tuning_enabled":             tuning,
				"host_reboot_enabled":        reboot,
				"maintenance_window_enabled": p.cfg.FleetMaintenanceWindowEnabled,
				"maintenance_window_start":   p.cfg.FleetMaintenanceWindowStart,
				"maintenance_window_end":     p.cfg.FleetMaintenanceWindowEnd,
				"maintenance_window_active":  h.maintenanceAllows(now),
			}
			p.cfg.RUnlock()
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": settings})
			return true
		}
		if r.Method != http.MethodPost {
			wrongMethod()
			return true
		}
		if !p.requireFeatureLicense(w, featureFleetGPU) {
			return true
		}
		var req struct {
			Enabled           *bool `json:"enabled"`
			TuningEnabled     *bool `json:"tuning_enabled"`
			HostRebootEnabled *bool `json:"host_reboot_enabled"`
		}
		if err := decodeGPUAPIJSON(r, &req); err != nil {
			writeGPUAPIError(w, err)
			return true
		}
		if req.Enabled == nil && req.TuningEnabled == nil && req.HostRebootEnabled == nil {
			writeGPUAPIError(w, newGPUAPIError(http.StatusBadRequest, "invalid_request", "缺少需要更新的设置"))
			return true
		}
		oldEnabled, oldTuning, oldReboot := h.Switches()
		newEnabled, newTuning, newReboot := oldEnabled, oldTuning, oldReboot
		p.cfg.Lock()
		oldCfgEnabled, oldCfgTuning, oldCfgReboot := p.cfg.GPUControlEnabled, p.cfg.GPUTuningEnabled, p.cfg.GPUHostRebootEnabled
		if req.Enabled != nil {
			p.cfg.GPUControlEnabled = *req.Enabled
		}
		if req.TuningEnabled != nil {
			p.cfg.GPUTuningEnabled = *req.TuningEnabled
		}
		if req.HostRebootEnabled != nil {
			p.cfg.GPUHostRebootEnabled = *req.HostRebootEnabled
		}
		newEnabled, newTuning, newReboot = p.cfg.GPUControlEnabled, p.cfg.GPUTuningEnabled, p.cfg.GPUHostRebootEnabled
		p.cfg.Unlock()
		if err := p.cfg.Save(); err != nil {
			p.cfg.Lock()
			p.cfg.GPUControlEnabled, p.cfg.GPUTuningEnabled, p.cfg.GPUHostRebootEnabled = oldCfgEnabled, oldCfgTuning, oldCfgReboot
			p.cfg.Unlock()
			writeGPUAPIError(w, newGPUAPIError(http.StatusServiceUnavailable, "persist_failed", "保存 GPU 控制设置失败"))
			return true
		}
		h.SetSwitches(newEnabled, newTuning, newReboot)
		_ = h.AuditSettingsChange("admin", "更新 GPU 控制安全设置：总开关="+boolTextZH(newEnabled)+"，调参="+boolTextZH(newTuning)+"，主机重启="+boolTextZH(newReboot))
		p.cfg.RLock()
		settings := map[string]any{
			"enabled":                    newEnabled,
			"tuning_enabled":             newTuning,
			"host_reboot_enabled":        newReboot,
			"maintenance_window_enabled": p.cfg.FleetMaintenanceWindowEnabled,
			"maintenance_window_start":   p.cfg.FleetMaintenanceWindowStart,
			"maintenance_window_end":     p.cfg.FleetMaintenanceWindowEnd,
			"maintenance_window_active":  h.maintenanceAllows(now),
		}
		p.cfg.RUnlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": settings})
		return true
	}
	writeGPUAPIError(w, newGPUAPIError(http.StatusNotFound, "not_found", "接口不存在"))
	return true
}

func boolTextZH(v bool) string {
	if v {
		return "开"
	}
	return "关"
}
