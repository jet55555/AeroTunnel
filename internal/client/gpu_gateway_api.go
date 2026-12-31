package client

import (
	"context"
	"net/http"
	"strings"
	"time"

	"aerotunnel/internal/gpucontrol"
)

func (wc *WebConsole) SetGPUGateway(g *GPUGateway) {
	if wc == nil {
		return
	}
	wc.gpuGateway = g
}

// routeGPUGateway exposes the local GPU gateway management surface. It is
// reached only after the existing local console authentication gate. Template
// secrets and host tokens are write-only through this API.
func (wc *WebConsole) routeGPUGateway(w http.ResponseWriter, r *http.Request, path string) bool {
	if !strings.HasPrefix(path, "/api/gpu-gateway/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if wc.gpuGateway == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "GPU 网关未初始化"})
		return true
	}
	g := wc.gpuGateway
	badRet := func(err error, code int) {
		writeJSON(w, code, map[string]any{"ok": false, "error": gpucontrol.CleanText(err.Error(), 160), "status": g.Status()})
	}
	needPost := func() bool {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return false
		}
		return true
	}
	switch path {
	case "/api/gpu-gateway/status":
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/enroll":
		if !needPost() {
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
		err := g.Enroll(ctx, req.Token)
		cancel()
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/unenroll":
		if !needPost() {
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		err := g.Unenroll(ctx)
		cancel()
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/enabled":
		if !needPost() {
			return true
		}
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := g.SetEnabled(req.Enabled); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/tuning-enabled":
		if !needPost() {
			return true
		}
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := g.SetAllowTuning(req.Enabled); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/host-reboot-enabled":
		if !needPost() {
			return true
		}
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := g.SetAllowHostReboot(req.Enabled); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/poll-interval":
		if !needPost() {
			return true
		}
		var req struct {
			Seconds int `json:"seconds"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := g.SetPollInterval(req.Seconds); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/discover":
		if !needPost() {
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		hosts, err := g.DiscoverHosts(ctx)
		cancel()
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hosts": hosts})
		return true
	case "/api/gpu-gateway/pair":
		if !needPost() {
			return true
		}
		var req struct {
			Addr        string `json:"addr"`
			DisplayName string `json:"display_name"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		pair, err := g.StartPairing(req.Addr, req.DisplayName)
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pair": pair})
		return true
	case "/api/gpu-gateway/pair/status":
		requestID := strings.TrimSpace(r.URL.Query().Get("request_id"))
		if r.Method == http.MethodPost {
			var req struct {
				RequestID string `json:"request_id"`
			}
			if err := decodeJSON(r, &req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "??????"})
				return true
			}
			requestID = strings.TrimSpace(req.RequestID)
		} else if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		pair, err := g.PairStatus(requestID)
		if err != nil {
			badRet(err, http.StatusNotFound)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pair": pair})
		return true
	case "/api/gpu-gateway/hosts":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hosts": g.Status().Hosts})
			return true
		}
		if !needPost() {
			return true
		}
		var req struct {
			Addr        string `json:"addr"`
			Token       string `json:"token"`
			DisplayName string `json:"display_name"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		host, err := g.AddHost(ctx, req.Addr, req.Token, req.DisplayName)
		cancel()
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "host": host, "status": g.Status()})
		return true
	case "/api/gpu-gateway/hosts/delete":
		if !needPost() {
			return true
		}
		var req struct {
			HostID string `json:"host_id"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := g.DeleteHost(req.HostID); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/action":
		if !needPost() {
			return true
		}
		var req GPULocalActionRequest
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		report, err := g.ExecuteLocalAction(ctx, req)
		cancel()
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "report": report, "status": g.Status()})
		return true
	case "/api/gpu-gateway/hosts/refresh":
		if !needPost() {
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		g.RefreshHosts(ctx)
		cancel()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": g.Status()})
		return true
	case "/api/gpu-gateway/hosts/test":
		if !needPost() {
			return true
		}
		var req struct {
			HostID string `json:"host_id"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		host, err := g.TestHost(ctx, req.HostID)
		cancel()
		if err != nil {
			badRet(err, http.StatusBadGateway)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "host": host, "status": g.Status()})
		return true
	case "/api/gpu-gateway/templates":
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "templates": g.ListTemplates()})
			return true
		}
		if !needPost() {
			return true
		}
		var tpl gpucontrol.MinerTemplate
		if err := decodeJSON(r, &tpl); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		saved, err := g.SaveTemplate(tpl)
		if err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "template": saved, "templates": g.ListTemplates()})
		return true
	case "/api/gpu-gateway/templates/delete":
		if !needPost() {
			return true
		}
		var req struct {
			TemplateID string `json:"template_id"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := g.DeleteTemplate(req.TemplateID); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "templates": g.ListTemplates()})
		return true
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "接口不存在"})
	return true
}
