package server

import (
	"net/http"
	"strings"
	"time"
)

// SetFaultStore configures the server-local JSON persistence file for fault
// snapshots received from authenticated agents. Call before serving requests.
func (p *PanelServer) SetFaultStore(path string) error {
	if p == nil || p.faultHub == nil {
		return nil
	}
	return p.faultHub.SetStorePath(path)
}

func (p *PanelServer) handleFaultOverview(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "overview": p.faultHub.Overview(time.Now().UnixMilli())})
}

func (p *PanelServer) handleFaultDetail(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	ip := strings.TrimSpace(r.URL.Query().Get("ip"))
	if agentID == "" || ip == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少 agent_id 或 ip 参数"})
		return
	}
	detail, ok := p.faultHub.Detail(agentID, ip, time.Now().UnixMilli())
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未找到该矿机的服务端故障摘要"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "detail": detail})
}
