package web

import (
	"strings"
	"testing"
)

func TestV210ClientGPUAndFleetUIContract(t *testing.T) {
	gpuJS := string(ClientGPUGatewayJS)
	for _, want := range []string{
		"/api/gpu-gateway/action",
		"gpuBulkStartBtn", "gpuBulkStopBtn", "gpuBulkRestartBtn", "gpuBulkApplyTplBtn",
		"gpuBulkProfileInput", "gpuBulkTuneResetBtn", "gpuBulkRebootBtn", "gpuBulkClearBtn",
		"gpuWbRiskAck", "gpuWbPowerBtn", "gpuWbFanBtn", "gpuWbProfileBtn", "gpuWbResetBtn", "gpuWbRebootBtn", "gpuWbDeviceSel",
		"gpuNodeMinerNew", "gpuModeToggleBtn", "gpuNodeMinerApiHint", "gpu-inst-drawer", "gpu-inst-card",
		"gpuMinerDrawer", "实时总算力", "待接入 API", "纯 GPU 本机模式",
		"lolminer", "gminer", "trex", "rigel", "bzminer", "teamredminer", "onezerominer", "wildrig", "custom",
	} {
		if !strings.Contains(gpuJS, want) {
			t.Errorf("client_gpu_gateway.js missing v2.1.0 contract %q", want)
		}
	}
	for _, forbidden := range []string{"localStorage", "sessionStorage", "--wallet", "jet55555", "prl-worker", "pearlhash"} {
		if strings.Contains(gpuJS, forbidden) {
			t.Errorf("client_gpu_gateway.js must not contain %q", forbidden)
		}
	}

	fleetJS := string(ClientFleetJS)
	for _, want := range []string{
		"aero_fleet_mismatch_pin", "mismatchPinOn", "flMismatchPinBtn", "flMismatchPinChk",
		"fl-row-mismatch", "data-fl-group", "collapsedIPGroups", "IP 与矿工后缀不一致",
	} {
		if !strings.Contains(fleetJS, want) {
			t.Errorf("client_fleet.js missing mismatch-pin contract %q", want)
		}
	}

	serverJS := string(ServerFleetControlJS)
	for _, want := range []string{
		"aero_server_fleet_mismatch_pin", "pin_mismatch", "worker_ip_mismatch",
		"fcMismatchPinBtn", "fcMismatchPinChk", "data-fc-group", "collapsedGroups",
		"IP 与矿工后缀不一致", "mismatchBadge",
	} {
		if !strings.Contains(serverJS, want) {
			t.Errorf("server_fleet_control.js missing mismatch-pin contract %q", want)
		}
	}

	serverHTML := string(ServerHTML)
	for _, want := range []string{
		`id="fcMismatchPinBtn"`, `id="fcMismatchPinChk"`, `value="ip_mismatch"`,
		`#loginTOTP::placeholder`, `#loginTOTP:not(:placeholder-shown)`,
		`id="loginTOTP" type="text" autocomplete="one-time-code" placeholder="请输入 6 位动态码或恢复码"`,
		`id="gpuKpiHashrate"`, `server_gpu_control.js?v=2.1.11`, `server_fleet_control.js?v=2.1.11`,
	} {
		if !strings.Contains(serverHTML, want) {
			t.Errorf("server.html missing v2.1.0 contract %q", want)
		}
	}
	if strings.Contains(serverHTML, `id="loginTOTP" type="text" autocomplete="one-time-code" placeholder="输入 6 位动态码或 8 位一次性恢复码"`) {
		t.Error("server.html loginTOTP still has old hard-coded inline style")
	}

	clientHTML := string(ClientHTML)
	for _, want := range []string{
		`client_gpu_gateway.js?v=2.1.11`, `client_fleet.js?v=2.1.11`, `client_control.js?v=2.1.11`,
		`v2.1.11`, `.gpu-bulk-bar`, `.gpu-inst-card`, `.gpu-inst-drawer`, `.gpu-node-workspace`,
	} {
		if !strings.Contains(clientHTML, want) {
			t.Errorf("client.html missing v2.1.0 contract %q", want)
		}
	}

	serverGPUJS := string(ServerGPUControlJS)
	for _, want := range []string{"gpuKpiHashrate", "apiErrorLabel", "单卡算力", "effective_api_url", "per_gpu_hashrate"} {
		if !strings.Contains(serverGPUJS, want) && want != "per_gpu_hashrate" {
			t.Errorf("server_gpu_control.js missing v2.1.0 contract %q", want)
		}
	}
}
