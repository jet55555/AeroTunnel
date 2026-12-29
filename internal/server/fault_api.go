package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/fault"
)

// SetFaultStore configures the server-local JSON persistence file for fault
// snapshots received from authenticated agents and derives the authoritative
// NDJSON history path (fault-history.ndjson in the same data directory).
// Call before serving requests.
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

func parseFaultHistoryFilter(r *http.Request, now int64) (FaultHistoryFilter, int, error) {
	q := r.URL.Query()
	f := FaultHistoryFilter{
		Q:        strings.TrimSpace(q.Get("q")),
		Status:   strings.ToLower(strings.TrimSpace(q.Get("status"))),
		Severity: strings.ToLower(strings.TrimSpace(q.Get("severity"))),
		Category: strings.ToLower(strings.TrimSpace(q.Get("category"))),
		SiteID:   strings.TrimSpace(q.Get("site_id")),
		AgentID:  strings.TrimSpace(q.Get("agent_id")),
		IP:       strings.TrimSpace(q.Get("ip")),
		Manual:   strings.ToLower(strings.TrimSpace(q.Get("manual"))),
		View:     strings.ToLower(strings.TrimSpace(q.Get("view"))),
	}
	switch f.Status {
	case "", "all":
		f.Status = "all"
	case "open", "recovered":
	default:
		return f, 0, fmt.Errorf("status 参数无效")
	}
	switch f.Manual {
	case "", "any":
		f.Manual = "any"
	case "confirmed", "unconfirmed", "false_positive":
	default:
		return f, 0, fmt.Errorf("manual 参数无效")
	}
	if f.View != "miners" {
		f.View = "events"
	}
	days := 30
	if raw := strings.TrimSpace(q.Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 3650 {
			return f, 0, fmt.Errorf("days 参数无效")
		}
		days = n
	}
	all := q.Get("all") == "1" || q.Get("all") == "true" || days == 0
	if raw := strings.TrimSpace(q.Get("from_ts")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			f.FromTs = n
		}
	}
	if raw := strings.TrimSpace(q.Get("to_ts")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			f.ToTs = n
		}
	}
	if f.FromTs <= 0 && !all {
		f.FromTs = f.ToTs - int64(days)*24*60*60*1000
		if f.FromTs < 0 {
			f.FromTs = 0
		}
	}
	if f.ToTs <= 0 {
		f.ToTs = now
	}
	if f.FromTs <= 0 && all {
		f.FromTs = 1
	}
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			f.Page = n
		}
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	pageSize := 20
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			pageSize = n
		}
	}
	if pageSize > 100 {
		pageSize = 100
	}
	f.PageSize = pageSize
	return f, days, nil
}

func (p *PanelServer) handleFaultHistory(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	now := time.Now().UnixMilli()
	f, _, err := parseFaultHistoryFilter(r, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "history": p.faultHub.QueryHistory(f, now)})
}

func (p *PanelServer) handleFaultHistoryStats(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	now := time.Now().UnixMilli()
	q := r.URL.Query()
	days := 30
	if raw := strings.TrimSpace(q.Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 3650 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "days 参数无效"})
			return
		}
		days = n
	}
	all := q.Get("all") == "1" || q.Get("all") == "true" || days == 0
	var fromTs int64
	if raw := strings.TrimSpace(q.Get("from_ts")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			fromTs = n
		}
	}
	toTs := now
	if raw := strings.TrimSpace(q.Get("to_ts")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			toTs = n
		}
	}
	if fromTs <= 0 && !all {
		fromTs = toTs - int64(days)*24*60*60*1000
		if fromTs < 0 {
			fromTs = 0
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stats": p.faultHub.HistoryStats(fromTs, toTs, now)})
}

func (p *PanelServer) handleFaultManual(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req fault.ManualRecord
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体 JSON 无效或字段不受支持"})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体只能包含一个 JSON 对象"})
		return
	}
	operator := strings.TrimSpace(req.Operator)
	if operator == "" {
		if user, ok := p.verifyAuth(r); ok {
			operator = user
		}
	}
	rec, err := p.faultHub.AddManual(req, time.Now().UnixMilli(), operator)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrFaultEventNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "record": rec})
}

func (p *PanelServer) handleFaultManualUpdate(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req struct {
		ID             string  `json:"id"`
		ActualCategory *string `json:"actual_category,omitempty"`
		Component      *string `json:"component,omitempty"`
		SymptomNote    *string `json:"symptom_note,omitempty"`
		AppendNote     string  `json:"append_note,omitempty"`
		Disposition    *string `json:"disposition,omitempty"`
		Operator       string  `json:"operator,omitempty"`
	}
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体 JSON 无效或字段不受支持"})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体只能包含一个 JSON 对象"})
		return
	}
	operator := strings.TrimSpace(req.Operator)
	if operator == "" {
		if user, ok := p.verifyAuth(r); ok {
			operator = user
		}
	}
	rec, err := p.faultHub.UpdateManual(FaultManualUpdate{
		ID: req.ID, ActualCategory: req.ActualCategory, Component: req.Component,
		SymptomNote: req.SymptomNote, AppendNote: req.AppendNote, Disposition: req.Disposition, Operator: operator,
	}, time.Now().UnixMilli(), operator)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrFaultManualNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "record": rec})
}

func (p *PanelServer) handleFaultManualAudit(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少人工记录 id 参数"})
		return
	}
	edits, err := p.faultHub.ManualAudit(id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrFaultManualNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "edits": edits})
}

func (p *PanelServer) handleFaultHistoryCSV(w http.ResponseWriter, r *http.Request) {
	if p.faultHub == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "故障汇聚未初始化"})
		return
	}
	now := time.Now().UnixMilli()
	f, _, err := parseFaultHistoryFilter(r, now)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	f.Page = 1
	f.PageSize = 100000
	data, err := p.faultHub.HistoryCSV(f, now)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	filename := "aerotunnel-fault-history-" + time.UnixMilli(now).UTC().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
