package web

import (
	"strings"
	"testing"
)

// TestMobileV202StaticContract locks the 390px mobile redesign markers so a
// later desktop cleanup cannot silently drop the mobile structure again.
func TestMobileV202StaticContract(t *testing.T) {
	server := string(ServerHTML)
	for _, want := range []string{
		`id="mobileV202Server"`,
		`id="mobileThemeBtn"`,
		`id="mobileRefreshBtn"`,
		`class="fc-mobile-subrow"`,
		`class="gpu-mobile-subrow"`,
		`id="fcKpiFaultNum"`,
		`id="fcMoreBtn"`,
		`id="fcMoreMenu"`,
		`data-fc-more-trigger="fcDensityBtn"`,
		`id="gpuLastSyncMobile"`,
		`id="gpuKpiHostsSubMobile"`,
		`.fc-panel-top .fc-toolbar .fc-search-input{grid-column:1/-1!important;grid-row:1!important;`,
		`.fc-qa-more-label{display:none}`,
		`.gpu-kpi-strip .gpu-ks-v i.gpu-sub-desktop{display:none!important}`,
	} {
		if !strings.Contains(server, want) {
			t.Fatalf("server.html missing mobile marker %q", want)
		}
	}

	client := string(ClientHTML)
	for _, want := range []string{
		`id="clientMobileV202"`,
		`id="cliMobileVer"`,
		`id="cliMobileThemeBtn"`,
		`id="cliMobileRefreshBtn"`,
		`id="cliBottomNav"`,
		`<span>ASIC群控</span>`,
		`<span>GPU管理</span>`,
		`id="cliBottomFleetCount"`,
		`id="caHeadStatus"`,
		`data-cli-bottom-more="1"`,
		`.aero-fleet-control-btn.hidden{display:none!important}`,
		`body.view-control .ca-head-status:not(.hidden){display:inline-flex!important}`,
		`.cli-bottom-nav{display:grid!important;position:fixed;left:0;right:0;bottom:0;`,
	} {
		if !strings.Contains(client, want) {
			t.Fatalf("client.html missing mobile marker %q", want)
		}
	}

	fleet := string(ClientFleetJS)
	for _, want := range []string{
		`id="flMobileBrandSelect"`,
		`id="flMobileMoreBtn"`,
		`id="flMobileMoreMenu"`,
		`id="flAttentionMobileCount"`,
		`fl-m-fault`,
		`fl-qa-more-label`,
	} {
		if !strings.Contains(fleet, want) {
			t.Fatalf("client_fleet.js missing mobile marker %q", want)
		}
	}

	control := string(ClientControlJS)
	for _, want := range []string{
		`$("caHeadStatus")`,
		`class="ca-toggle-card"`,
		`class="ca-switch"`,
		`ca-tpl-count-pill`,
		`密码状态`,
		`矿工模板`,
	} {
		if !strings.Contains(control, want) {
			t.Fatalf("client_control.js missing mobile marker %q", want)
		}
	}

	serverFleet := string(ServerFleetControlJS)
	for _, want := range []string{
		`fcKpiFaultNum`,
		`bindMobileMoreMenu`,
		`data-fc-more-trigger`,
		`fc-m-metrics`,
		`fc-qa-more-label`,
	} {
		if !strings.Contains(serverFleet, want) {
			t.Fatalf("server_fleet_control.js missing mobile marker %q", want)
		}
	}

	serverGPU := string(ServerGPUControlJS)
	for _, want := range []string{
		`gpu-card-metrics`,
		`gpu-card-actions`,
		`data-gpu-host-quick-miner`,
		`data-gpu-host-focus="tune"`,
		`gpu-pill-short`,
		`quickMinerAction`,
	} {
		if !strings.Contains(serverGPU, want) {
			t.Fatalf("server_gpu_control.js missing mobile marker %q", want)
		}
	}
}
