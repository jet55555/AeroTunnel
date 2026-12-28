package client

import (
	"context"
	"net/http"
	"strings"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

func (wc *WebConsole) SetControlAgent(agent *ControlAgent) {
	if wc == nil {
		return
	}
	wc.controlAgent = agent
}

// routeControlAgent exposes the minimal local enrollment/enable surface. It is
// reached only after the existing local console authentication gate.
func (wc *WebConsole) routeControlAgent(w http.ResponseWriter, r *http.Request, path string) bool {
	if !strings.HasPrefix(path, "/api/control-agent/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if wc.controlAgent == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "服务端群控代理未初始化"})
		return true
	}
	agent := wc.controlAgent
	switch path {
	case "/api/control-agent/status":
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": agent.Status()})
		return true
	case "/api/control-agent/enroll":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		var req struct {
			Token string `json:"token"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
		err := agent.Enroll(ctx, req.Token)
		cancel()
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "status": agent.Status()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": agent.Status()})
		return true
	case "/api/control-agent/enabled":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := agent.SetEnabled(req.Enabled); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "status": agent.Status()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": agent.Status()})
		return true
	case "/api/control-agent/network-enabled":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := agent.SetAllowRemoteNetwork(req.Enabled); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": agent.Status()})
		return true
	case "/api/control-agent/unenroll":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		err := agent.Unenroll(ctx)
		cancel()
		resp := map[string]any{"ok": true, "status": agent.Status()}
		if err != nil {
			resp["warning"] = err.Error()
		}
		writeJSON(w, http.StatusOK, resp)
		return true
	case "/api/control-agent/pool-templates":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "templates": agent.PoolTemplateViews()})
			return true
		}
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		var req struct {
			ID    string                  `json:"id,omitempty"`
			Name  string                  `json:"name"`
			Pools []fleetcontrol.PoolSlot `json:"pools"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		tpl, err := agent.SavePoolTemplate(fleetcontrol.PoolTemplate{ID: req.ID, Name: req.Name, Pools: req.Pools})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": map[string]any{"id": tpl.ID, "name": tpl.Name}, "templates": agent.PoolTemplateViews()})
		return true
	case "/api/control-agent/pool-templates/delete":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		var req struct {
			ID string `json:"id"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := agent.DeletePoolTemplate(req.ID); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "templates": agent.PoolTemplateViews()})
		return true
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未知接口"})
		return true
	}
}
