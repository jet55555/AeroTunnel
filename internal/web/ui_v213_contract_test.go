package web

import (
	"strings"
	"testing"
)

func TestClientGPUModeAndPerCardOCContract(t *testing.T) {
	htmlDoc := string(ClientHTML)
	js := string(ClientGPUGatewayJS)
	for _, want := range []string{
		`id="gpuGatewayEntryLabel"`,
		`.aero-remote-pill.mode-local{`,
		`.aero-remote-pill.mode-gw-online{`,
		`.aero-remote-pill.mode-gw-paused{`,
		`.aero-remote-pill.mode-gw-unenrolled{`,
		`.gpu-oc-sheet{`,
	} {
		if !strings.Contains(htmlDoc, want) {
			t.Fatalf("client.html missing v2.1.3 contract token: %s", want)
		}
	}
	for _, want := range []string{
		"function resolveGpuMode(",
		"GPU 本机模式",
		"GPU 网关模式",
		"未纳管服务端",
		"mode-local",
		"mode-gw-online",
		"mode-gw-paused",
		"mode-gw-unenrolled",
		"function renderLocalGpuWorkbench(",
		"function renderOcModal(",
		"data-gpu-oc-open",
		"data-gpu-oc-reset",
		"data-gpu-oc-enable",
		"gpuOcCoreOffset",
		"gpuOcMemOffset",
		"gpuOcCoreLock",
		"gpuOcMemLock",
		"core_clock_lock_mhz",
		"mem_clock_lock_mhz",
		"gpuOcWatts",
		"gpuOcFanMode",
		"gpuOcFanPct",
		"gpuOcApplyBtn",
		"gpuOcResetBtn",
		"gpu-oc-static-notice",
		"data-gpu-oc-top",
		"btn-text-quiet",
		"gpuOcPresetModel",
		"gpuOcPresetKey",
		"gpuOcPresetFillBtn",
		"applyGpuOcPresetToArgs",
		"--gpu-reset-oc",
		"gpuWbRiskAck",
		"oc_state",
		"core_offset_mhz",
		"mem_offset_mhz",
		"fan_mode",
		"acknowledge_risk: true",
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_gpu_gateway.js missing v2.1.3 contract token: %s", want)
		}
	}
	if strings.Contains(js, "gpuOcRiskAck") {
		t.Fatal("OC modal must not render risk acknowledgment checkbox anymore")
	}
	for _, forbid := range []string{"localStorage", "sessionStorage"} {
		if strings.Contains(js, forbid) {
			t.Fatalf("client_gpu_gateway.js must not use %s", forbid)
		}
	}
}
