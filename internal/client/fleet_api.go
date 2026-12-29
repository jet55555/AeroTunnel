package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/miner"
)

// ToMinerFleetConfig converts persisted config.ClientFleetConfig to miner.FleetConfig.
func ToMinerFleetConfig(src config.ClientFleetConfig) miner.FleetConfig {
	creds := make([]miner.Credential, 0, len(src.Credentials))
	for _, c := range src.Credentials {
		creds = append(creds, miner.Credential{
			Brand:    c.Brand,
			Model:    c.Model,
			CIDR:     c.CIDR,
			Username: c.Username,
			Password: c.Password,
		})
	}
	return miner.NormalizeFleetConfig(miner.FleetConfig{
		Enabled:               src.Enabled,
		Subnets:               append([]string(nil), src.Subnets...),
		Concurrency:           src.Concurrency,
		PollIntervalSec:       src.PollIntervalSec,
		AutoPoll:              src.AutoPoll,
		MaxTempC:              src.MaxTempC,
		TimeoutMS:             src.TimeoutMS,
		DisableAutoLoginProxy: src.DisableAutoLoginProxy,
		Credentials:           creds,
	})
}

// SetFleetManager attaches the local LAN miner fleet manager to the client web console.
func (wc *WebConsole) SetFleetManager(fm *miner.Manager) {
	wc.fleet = fm
}

// SetFaultReporter attaches the background fault reporter so the local
// console can expose its read-only local history buffer and queue status.
func (wc *WebConsole) SetFaultReporter(rep *FaultReporter) {
	wc.faultReporter = rep
}

func (wc *WebConsole) routeFleet(w http.ResponseWriter, r *http.Request, path string) bool {
	if !strings.HasPrefix(path, "/api/fleet") {
		return false
	}
	if wc.fleet == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "矿机群控模块未初始化"})
		return true
	}

	if strings.HasPrefix(path, "/api/fleet/webproxy/") {
		wc.handleFleetWebProxy(w, r, path)
		return true
	}

	switch {
	case path == "/api/fleet/state" && r.Method == http.MethodGet:
		wc.handleFleetState(w, r)
	case path == "/api/fleet/config" && r.Method == http.MethodPost:
		wc.handleFleetSaveConfig(w, r)
	case path == "/api/fleet/detect-subnets" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":           true,
			"subnets":      miner.DetectLocalSubnets(),
			"local_lan_ip": miner.DetectLocalLANIP(),
		})
	case path == "/api/fleet/scan" && r.Method == http.MethodPost:
		wc.handleFleetScan(w, r)
	case path == "/api/fleet/scan/stop" && r.Method == http.MethodPost:
		wc.fleet.StopScan()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case path == "/api/fleet/refresh" && r.Method == http.MethodPost:
		wc.handleFleetRefresh(w, r)
	case path == "/api/fleet/preview-pools" && r.Method == http.MethodPost:
		wc.handleFleetPreviewPools(w, r)
	case path == "/api/fleet/batch/pools" && r.Method == http.MethodPost:
		wc.handleFleetBatchPools(w, r)
	case path == "/api/fleet/batch/network" && r.Method == http.MethodPost:
		wc.handleFleetBatchNetwork(w, r)
	case path == "/api/fleet/batch/action" && r.Method == http.MethodPost:
		wc.handleFleetBatchAction(w, r)
	case path == "/api/fleet/miners/network" && r.Method == http.MethodPost:
		wc.handleFleetSetNetwork(w, r)
	case path == "/api/fleet/job/cancel" && r.Method == http.MethodPost:
		wc.fleet.CancelActiveJob()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case path == "/api/fleet/miners/tag" && r.Method == http.MethodPost:
		wc.handleFleetTag(w, r)
	case path == "/api/fleet/miners/delete" && r.Method == http.MethodPost:
		wc.handleFleetDelete(w, r)
	case path == "/api/fleet/export.csv" && r.Method == http.MethodGet:
		wc.handleFleetExportCSV(w, r)
	case path == "/api/fleet/diagnose" && r.Method == http.MethodGet:
		wc.handleFleetDiagnose(w, r)
	case path == "/api/fleet/faults" && r.Method == http.MethodGet:
		wc.handleFleetFaults(w, r)
	case path == "/api/fleet/faults/outcome" && r.Method == http.MethodPost:
		wc.handleFleetFaultOutcome(w, r)
	case path == "/api/fleet/faults/history" && r.Method == http.MethodGet:
		wc.handleFleetFaultHistory(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未知群控接口"})
	}
	return true
}

func (wc *WebConsole) handleFleetFaults(w http.ResponseWriter, r *http.Request) {
	ip := strings.TrimSpace(r.URL.Query().Get("ip"))
	if ip == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少矿机 ip 参数"})
		return
	}
	report, ok := wc.fleet.FaultReport(ip)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未找到该矿机的台账记录"})
		return
	}
	now := time.Now().UnixMilli()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"ip":              ip,
		"generated_at_ts": now,
		"fault":           report,
	})
}

func (wc *WebConsole) handleFleetFaultOutcome(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var req struct {
		IP             string `json:"ip"`
		ActualCategory string `json:"actual_category"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式无效或过大"})
		return
	}
	if strings.TrimSpace(req.IP) == "" || strings.TrimSpace(req.ActualCategory) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "ip 与实际原因 actual_category 均必填"})
		return
	}
	outcome, err := wc.fleet.RecordFaultOutcome(req.IP, req.ActualCategory)
	if err != nil {
		switch {
		case errors.Is(err, miner.ErrFaultMinerNotFound):
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": err.Error()})
		case errors.Is(err, miner.ErrFaultActualCategoryInvalid):
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "记录实际原因失败"})
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "outcome": outcome})
}

// handleFleetFaultHistory exposes the client-local fault history buffer and
// offline upload queue as read-only status for the local operator panel.
func (wc *WebConsole) handleFleetFaultHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 20
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		var n int
		if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	onlyPending := q.Get("pending") == "1" || q.Get("pending") == "true"
	ip := strings.TrimSpace(q.Get("ip"))
	status := strings.ToLower(strings.TrimSpace(q.Get("status")))
	now := time.Now().UnixMilli()
	rep := wc.faultReporter
	if rep == nil || rep.history == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "available": false, "generated_at_ts": now,
			"events": []FaultHistoryEntry{}, "total": 0, "pending": 0, "open": 0,
		})
		return
	}
	buf := rep.history
	days, maxEvents := buf.Policy()
	entries := buf.Entries(limit, onlyPending, ip, status)
	if entries == nil {
		entries = []FaultHistoryEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "available": true, "generated_at_ts": now,
		"status":  rep.Status(),
		"policy":  map[string]any{"retention_days": days, "max_events": maxEvents},
		"total":   buf.Len(),
		"pending": buf.PendingCount(),
		"open":    buf.OpenCount(),
		"events":  entries,
	})
}

func (wc *WebConsole) handleFleetState(w http.ResponseWriter, _ *http.Request) {
	snap := wc.fleet.Snapshot()
	fcfg := wc.fleet.Config()

	redactedCreds := make([]map[string]any, 0, len(fcfg.Credentials))
	for _, c := range fcfg.Credentials {
		redactedCreds = append(redactedCreds, map[string]any{
			"brand":        c.Brand,
			"model":        c.Model,
			"cidr":         c.CIDR,
			"username":     c.Username,
			"has_password": c.Password != "",
		})
	}

	wc.cfg.RLock()
	mappings := make([]map[string]any, 0, len(wc.cfg.Mappings))
	for _, mp := range wc.cfg.Mappings {
		if !mp.Enabled {
			continue
		}
		mappings = append(mappings, map[string]any{
			"id":          mp.ID,
			"name":        mp.Name,
			"local_bind":  mp.LocalBind,
			"local_port":  mp.LocalPort,
			"remote_port": mp.RemotePort,
			"protocol":    mp.Protocol,
		})
	}
	wc.cfg.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"state":        snap,
		"local_lan_ip": miner.DetectLocalLANIP(),
		"mappings":     mappings,
		"config": map[string]any{
			"enabled":           fcfg.Enabled,
			"subnets":           fcfg.Subnets,
			"concurrency":       fcfg.Concurrency,
			"poll_interval_sec": fcfg.PollIntervalSec,
			"auto_poll":         fcfg.AutoPoll,
			"max_temp_c":        fcfg.MaxTempC,
			"timeout_ms":        fcfg.TimeoutMS,
			"auto_login_proxy":  !fcfg.DisableAutoLoginProxy,
			"credentials":       redactedCreds,
		},
	})
}

func (wc *WebConsole) handleFleetSaveConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled         bool     `json:"enabled"`
		Subnets         []string `json:"subnets"`
		Concurrency     int      `json:"concurrency"`
		PollIntervalSec int      `json:"poll_interval_sec"`
		AutoPoll        bool     `json:"auto_poll"`
		MaxTempC        float64  `json:"max_temp_c"`
		TimeoutMS       int      `json:"timeout_ms"`
		AutoLoginProxy  *bool    `json:"auto_login_proxy"`
		Credentials     []struct {
			Brand        string `json:"brand"`
			Model        string `json:"model"`
			CIDR         string `json:"cidr"`
			Username     string `json:"username"`
			Password     string `json:"password"`
			KeepPassword bool   `json:"keep_password"`
		} `json:"credentials"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "配置格式错误"})
		return
	}

	// Clean subnets list.
	cleanSubnets := make([]string, 0, len(req.Subnets))
	for _, s := range req.Subnets {
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
			if v := strings.TrimSpace(part); v != "" {
				cleanSubnets = append(cleanSubnets, v)
			}
		}
	}
	if len(cleanSubnets) > 0 {
		if _, err := miner.ExpandScanRanges(cleanSubnets, miner.MaxExpandIPs); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}

	wc.cfg.Lock()
	oldCreds := wc.cfg.Fleet.Credentials
	nextCreds := make([]config.FleetCredentialConfig, 0, len(req.Credentials))
	for idx, c := range req.Credentials {
		brand := strings.ToLower(strings.TrimSpace(c.Brand))
		if brand == "" {
			brand = "*"
		}
		user := strings.TrimSpace(c.Username)
		if user == "" && c.Password == "" && !c.KeepPassword {
			continue
		}
		modelPat := strings.TrimSpace(c.Model)
		cidrPat := strings.TrimSpace(c.CIDR)
		pwd := c.Password
		if (pwd == "" || pwd == "********") && c.KeepPassword {
			if idx < len(oldCreds) && strings.EqualFold(oldCreds[idx].Brand, brand) && oldCreds[idx].Model == modelPat && oldCreds[idx].Username == user && oldCreds[idx].CIDR == cidrPat {
				pwd = oldCreds[idx].Password
			} else {
				for _, oc := range oldCreds {
					if strings.EqualFold(oc.Brand, brand) && oc.Model == modelPat && oc.Username == user && oc.CIDR == cidrPat {
						pwd = oc.Password
						break
					}
				}
			}
		}
		nextCreds = append(nextCreds, config.FleetCredentialConfig{
			Brand:    brand,
			Model:    modelPat,
			CIDR:     cidrPat,
			Username: user,
			Password: pwd,
		})
	}

	norm := miner.NormalizeFleetConfig(miner.FleetConfig{
		Enabled:         req.Enabled,
		Subnets:         cleanSubnets,
		Concurrency:     req.Concurrency,
		PollIntervalSec: req.PollIntervalSec,
		AutoPoll:        req.AutoPoll,
		MaxTempC:        req.MaxTempC,
		TimeoutMS:       req.TimeoutMS,
	})
	disableProxy := wc.cfg.Fleet.DisableAutoLoginProxy
	if req.AutoLoginProxy != nil {
		disableProxy = !*req.AutoLoginProxy
	}
	wc.cfg.Fleet = config.ClientFleetConfig{
		Enabled:               norm.Enabled,
		Subnets:               norm.Subnets,
		Concurrency:           norm.Concurrency,
		PollIntervalSec:       norm.PollIntervalSec,
		AutoPoll:              norm.AutoPoll,
		MaxTempC:              norm.MaxTempC,
		TimeoutMS:             norm.TimeoutMS,
		DisableAutoLoginProxy: disableProxy,
		Credentials:           nextCreds,
	}
	fleetCfg := ToMinerFleetConfig(wc.cfg.Fleet)
	wc.cfg.Unlock()

	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存群控配置失败: " + err.Error()})
		return
	}
	wc.fleet.UpdateConfig(fleetCfg)
	wc.logger.Info("fleet", "已更新矿机群控配置（启用=%v, 自动轮询=%v, 并发=%d, 网段=%d）",
		fleetCfg.Enabled, fleetCfg.AutoPoll, fleetCfg.Concurrency, len(fleetCfg.Subnets))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (wc *WebConsole) handleFleetScan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Subnets []string `json:"subnets"`
	}
	_ = decodeJSON(r, &req)
	st, err := wc.fleet.StartScan(req.Subnets)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "scan": st})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "scan": st})
}

func (wc *WebConsole) handleFleetRefresh(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs []string `json:"ips"`
	}
	_ = decodeJSON(r, &req)
	okCnt, failCnt := wc.fleet.RefreshIPs(req.IPs)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"online": okCnt,
		"failed": failCnt,
	})
}

func (wc *WebConsole) handleFleetPreviewPools(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs     []string                `json:"ips"`
		Targets []miner.BatchPoolTarget `json:"targets"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	snap := wc.fleet.Snapshot()
	byIP := make(map[string]miner.MinerSnapshot, len(snap.Miners))
	for _, mn := range snap.Miners {
		byIP[mn.IP] = mn
	}

	previews := make([]map[string]any, 0, 5)
	for _, ip := range req.IPs {
		if len(previews) >= 5 {
			break
		}
		mn, ok := byIP[strings.TrimSpace(ip)]
		if !ok {
			mn = miner.MinerSnapshot{IP: strings.TrimSpace(ip)}
		}
		rendered := make([]map[string]string, 0, len(req.Targets))
		for idx, t := range req.Targets {
			if strings.TrimSpace(t.URL) == "" {
				continue
			}
			rendered = append(rendered, map[string]string{
				"url":  strings.TrimSpace(t.URL),
				"user": miner.RenderWorkerName(t.UserTemplate, mn, idx),
				"pass": t.Pass,
			})
		}
		previews = append(previews, map[string]any{
			"ip":    mn.IP,
			"model": mn.Model,
			"pools": rendered,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "previews": previews})
}

func (wc *WebConsole) handleFleetBatchPools(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs     []string                `json:"ips"`
		Targets []miner.BatchPoolTarget `json:"targets"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "批量改矿池请求格式错误"})
		return
	}
	job, err := wc.fleet.StartBatchPools(req.IPs, req.Targets)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": job})
}

func (wc *WebConsole) handleFleetBatchAction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs    []string `json:"ips"`
		Action string   `json:"action"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "批量操作请求格式错误"})
		return
	}
	job, err := wc.fleet.StartBatchAction(req.IPs, req.Action)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": job})
}

func (wc *WebConsole) handleFleetBatchNetwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs     []string            `json:"ips"`
		Config  miner.NetworkConfig `json:"config"`
		Targets map[string]string   `json:"targets"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "批量网络配置请求格式错误"})
		return
	}
	job, err := wc.fleet.StartBatchNetwork(req.IPs, req.Config, req.Targets)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "job": job})
}

func (wc *WebConsole) handleFleetSetNetwork(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IP     string              `json:"ip"`
		Config miner.NetworkConfig `json:"config"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "网络配置请求格式错误"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	message, err := wc.fleet.SetMinerNetwork(ctx, req.IP, req.Config)
	if err != nil {
		code := http.StatusBadRequest
		if strings.HasPrefix(err.Error(), "未找到已纳管矿机") {
			code = http.StatusNotFound
		}
		writeJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": message})
}

func (wc *WebConsole) handleFleetTag(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs []string `json:"ips"`
		Tag string   `json:"tag"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	n := wc.fleet.SetMinerTag(req.IPs, req.Tag)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": n})
}

func (wc *WebConsole) handleFleetDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IPs []string `json:"ips"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	n := wc.fleet.DeleteMiners(req.IPs)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": n})
}

func (wc *WebConsole) handleFleetExportCSV(w http.ResponseWriter, _ *http.Request) {
	data := wc.fleet.ExportCSV()
	filename := fmt.Sprintf("aerotunnel-fleet-%s.csv", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (wc *WebConsole) handleFleetDiagnose(w http.ResponseWriter, r *http.Request) {
	ip := strings.TrimSpace(r.URL.Query().Get("ip"))
	if ip == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少 ip 参数"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	stamp := time.Now().Format("20060102-150405")
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "json") {
		report := wc.fleet.DiagnoseMiner(ctx, ip)
		data, _ := json.MarshalIndent(report, "", "  ")
		filename := fmt.Sprintf("miner-diagnose-%s.json", strings.ReplaceAll(ip, ".", "_"))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
		return
	}
	symptom := strings.TrimSpace(r.URL.Query().Get("symptom"))
	data, err := wc.fleet.BuildDiagnosticBundle(ctx, ip, symptom, wc.version)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "生成诊断包失败: " + err.Error()})
		return
	}
	filename := fmt.Sprintf("aerotunnel-diagnose-%s-%s.zip", strings.ReplaceAll(ip, ".", "_"), stamp)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}
