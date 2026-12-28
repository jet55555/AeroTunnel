package web

import (
	"bytes"
	"strings"
	"testing"
)

func TestServerGPUControlUIAssetsAndContract(t *testing.T) {
	js := string(ServerGPUControlJS)
	for _, want := range []string{
		"/api/gpu-control/overview",
		"/api/gpu-control/hosts",
		"/api/gpu-control/operations",
		"/api/gpu-control/operations?page_size=30",
		"/api/gpu-control/templates",
		"/api/gpu-control/settings",
		"/api/gpu-control/gateways/enroll-token",
		"/api/gpu-control/gateways/",
		"esc(",
		"fmtStamp(",
		"gpu-gw-table-wrap",
		"acknowledge_risk",
		"gpuAckRisk",
		"miner_start",
		"miner_stop",
		"miner_restart",
		"apply_template",
		"tune_power_limit",
		"tune_fan",
		"tune_clocks",
		"tune_reset",
		"host_reboot",
		"data-gpu-op-detail",
		"window.confirm",
		"AeroGPUControl",
		`data-label="站点"`,
		"gpu-risk-check",
		"gpu-gate-pills",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("server_gpu_control.js missing contract %q", want)
		}
	}
	if strings.Contains(js, "localStorage") {
		t.Error("server_gpu_control.js must not persist tokens/templates in localStorage")
	}
	html := string(ServerHTML)
	for _, want := range []string{
		`id="gpuControlCard"`,
		`id="gpuControlRoot"`,
		`id="gpuSettingsModal"`,
		`id="gpuOpDetail"`,
		`id="gpuEnrollModal"`,
		`data-tab="gpu-management"`,
		`id="tab-gpu-management"`,
		`id="mobileAppearBtn"`,
		`@media (max-width:680px)`,
		`assets/server_gpu_control.js`,
		`assets/server_fleet_control.js`,
		`gpu-summary-grid`,
		`gpu-gw-table-wrap`,
		`@media (max-width:640px)`,
		`AeroGPUControl`,
		`gpu_control`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("server.html missing GPU contract %q", want)
		}
	}
	// Existing ASIC fleet UI contract stays present; GPU management must be its own top-level page.
	if !strings.Contains(html, `id="tab-fleet-management"`) || !strings.Contains(html, `id="fcTaskStatus"`) {
		t.Error("server.html lost existing fleet management UI")
	}
	if !strings.Contains(html, `data-tab="fleet-management"`) || !strings.Contains(html, `data-tab="gpu-management"`) {
		t.Error("server.html must expose fleet-management and gpu-management as sibling main navigation items")
	}
	// Modals must live outside the GPU card: .card uses backdrop-filter, which creates a
	// containing block and would offset position:fixed modals downward. The modal must be
	// declared after the card root (a headless UI check asserts actual viewport centering).
	cardStart := strings.Index(html, `id="gpuControlCard"`)
	sectionStart := strings.Index(html, `id="tab-gpu-management"`)
	rootPos := strings.Index(html, `id="gpuControlRoot"`)
	modalPos := strings.Index(html, `id="gpuSettingsModal"`)
	if cardStart < 0 || sectionStart < 0 || rootPos < 0 || modalPos < 0 {
		t.Error("server.html missing GPU management section or settings modal marker")
	}
	if modalPos < rootPos {
		t.Error("GPU settings modal must not be nested before gpuControlRoot")
	}
	if modalPos < sectionStart {
		t.Error("GPU settings modal must be inside the top-level GPU management section")
	}
}

func TestClientGPUGatewayUIAssetsAndContract(t *testing.T) {
	js := string(ClientGPUGatewayJS)
	for _, want := range []string{
		"/api/gpu-gateway/status",
		"/api/gpu-gateway/enroll",
		"/api/gpu-gateway/unenroll",
		"/api/gpu-gateway/enabled",
		"/api/gpu-gateway/tuning-enabled",
		"/api/gpu-gateway/host-reboot-enabled",
		"/api/gpu-gateway/poll-interval",
		"/api/gpu-gateway/hosts",
		"/api/gpu-gateway/hosts/test",
		"/api/gpu-gateway/hosts/delete",
		"/api/gpu-gateway/templates",
		"/api/gpu-gateway/templates/delete",
		`type="password"`,
		"autocomplete=\"off\"",
		"esc(",
		"fmtStamp(",
		"gpu-gw-table-wrap",
		"type=\"checkbox\"",
		"AeroGPUGateway",
		`data-label="主机"`,
		`data-label="操作"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("client_gpu_gateway.js missing contract %q", want)
		}
	}
	if strings.Contains(js, "localStorage") {
		t.Error("client_gpu_gateway.js must not persist secrets in localStorage")
	}
	html := string(ClientHTML)
	for _, want := range []string{
		`id="gpuGatewayMount"`,
		`id="gpuGatewayPanel"`,
		`data-view-set="gpu"`,
		`aero-side-links`,
		`html[data-sidebar] .topbar.aero-sidebar`,
		`assets/client_gpu_gateway.js`,
		`assets/client_fleet.js`,
		`assets/client_control.js`,
		`AeroGPUGateway`,
		`gpu-gw-table-wrap`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("client.html missing GPU gateway contract %q", want)
		}
	}
}

func TestEmbeddedGPUAssetsNonEmpty(t *testing.T) {
	if len(bytes.TrimSpace(ServerGPUControlJS)) == 0 || len(bytes.TrimSpace(ClientGPUGatewayJS)) == 0 {
		t.Fatal("embedded GPU assets are empty")
	}
}
