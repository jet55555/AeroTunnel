package client

import (
	"net/http"
	"strings"
)

func (wc *WebConsole) SetGPUNode(n *GPUNode) {
	if wc == nil {
		return
	}
	wc.gpuNode = n
}

// routeGPUNode exposes the local console API for the embedded GPU host node.
// It sits behind the same local console authentication gate as the other APIs.
func (wc *WebConsole) routeGPUNode(w http.ResponseWriter, r *http.Request, path string) bool {
	if !strings.HasPrefix(path, "/api/gpu-node/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if wc.gpuNode == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "本机 GPU 主机节点未初始化"})
		return true
	}
	n := wc.gpuNode
	badRet := func(err error, code int) {
		if code == 0 {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"ok": false, "error": err.Error(), "status": n.Status()})
	}
	needPost := func() bool {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return false
		}
		return true
	}
	switch path {
	case "/api/gpu-node/status":
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": n.Status()})
		return true
	case "/api/gpu-node/enabled":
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
		if err := n.SetEnabled(req.Enabled); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": n.Status()})
		return true
	case "/api/gpu-node/config":
		if !needPost() {
			return true
		}
		var req GPUNodeConfigInput
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := n.UpdateConfig(req); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": n.Status()})
		return true
	case "/api/gpu-node/pairing-window":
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
		st := n.SetPairingWindow(req.Seconds)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st})
		return true
	case "/api/gpu-node/pairing/approve":
		if !needPost() {
			return true
		}
		var req struct {
			RequestID string `json:"request_id"`
			Allow     bool   `json:"allow"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
			return true
		}
		if err := n.ApprovePairing(req.RequestID, req.Allow); err != nil {
			badRet(err, http.StatusBadRequest)
			return true
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": n.Status()})
		return true
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "接口不存在"})
	return true
}
