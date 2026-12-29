package web

import (
	"strings"
	"testing"
)

// TestClientEmbeddedGPUNodeAndDiscoveryContract guards the client-side GPU
// node opt-in, LAN discovery and approval-based pairing UI contracts.
func TestClientEmbeddedGPUNodeAndDiscoveryContract(t *testing.T) {
	js := string(ClientGPUGatewayJS)
	for _, want := range []string{
		"/api/gpu-node/status",
		"/api/gpu-node/enabled",
		"/api/gpu-node/config",
		"/api/gpu-node/pairing-window",
		"/api/gpu-node/pairing/approve",
		"/api/gpu-gateway/discover",
		"/api/gpu-gateway/pair",
		"/api/gpu-gateway/pair/status",
		"gpuNodeEnabled",
		"gpuNodeDisp",
		"gpuNodeListen",
		"gpuNodeAllowTuning",
		"gpuNodeAllowReboot",
		"data-node-pair-allow",
		"data-node-pair-deny",
		"data-gpu-pair",
		"gpuNodePairWindow",
		"gpu-gw-pairbox",
		"本机 GPU 主机",
		"配对码",
		"data-gpu-role-tab",
		"gpu-role-tabs",
		"站点网关（管理端）",
		"GPU 主机（本机显卡）",
		"矿场管理 → Windows GPU 主机",
		"hasUnsavedFormDraft",
		"__gpuRenderedHtml",
		"updateNodePairWindowLabel",
		"parseMinerArgs",
		"formatMinerArgs",
		"--disable-cpu --api-enable --api-port 21550",
		"data-node-miner-edit",
		"data-gpu-tpl-edit",
		"gpuNodeMinerCancel",
		"gpuTplCancel",
		"更新矿工实例",
		"更新本地模板",
		"keep_if_empty",
		"正在编辑本地模板",
		"留空保持原值",
		"可选，留空默认取软件所在目录",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("client_gpu_gateway.js missing embedded node contract %q", want)
		}
	}
	for _, forbidden := range []string{"localStorage", "sessionStorage", "--wallet", "jet55555", "prl-worker", "pearlhash"} {
		if strings.Contains(js, forbidden) {
			t.Errorf("client_gpu_gateway.js must not contain %q", forbidden)
		}
	}
	// The local node token must never be an input field echoed back to the UI.
	if strings.Contains(js, "gpuNodeToken") || strings.Contains(js, "hostToken") {
		t.Error("client_gpu_gateway.js must not render or store the embedded node token")
	}

	html := string(ClientHTML)
	for _, want := range []string{
		"<div class=\"card-title\">GPU 群控</div>",
		"同一客户端可分别作为「站点网关（管理端）」和「GPU 主机（本机显卡）」",
		".gpu-role-tabs{",
		".gpu-role-tab.active{",
		".gpu-role-hint{",
		".gpu-edit-hint{",
		".gpu-row-editing{",
		".gpu-node-card{",
		".gpu-node-miner-form{",
		".gpu-gw-scanrow{",
		".gpu-gw-pairbox{",
		".gpu-node-enable input[type=checkbox]",
		"client_gpu_gateway.js?v=2.0.0-gpu4",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("client.html missing embedded GPU node UI contract %q", want)
		}
	}
}
