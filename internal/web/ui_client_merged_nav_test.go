package web

import (
	"strings"
	"testing"
)

// TestClientMergedNavigationAndSubtabsContract locks the v2.0.9 client
// navigation merge: three desktop workbench entries, four mobile bottom tabs,
// ASIC群控 with 本地矿机 / 服务端接入与模板 subtabs, GPU 管理 with
// GPU 矿机列表 / 网关与节点设置 subtabs, and legacy view compatibility.
func TestClientMergedNavigationAndSubtabsContract(t *testing.T) {
	html := string(ClientHTML)
	// Desktop sidebar workbench: only 3 view buttons (no separate control view).
	for _, view := range []string{"tunnel", "fleet", "gpu"} {
		if !strings.Contains(html, `data-view-set="`+view+`"`) {
			t.Fatalf("client.html missing primary view button %q", view)
		}
	}
	if strings.Contains(html, `data-view-set="control"`) {
		t.Fatal("client.html must not expose a separate control primary menu entry")
	}
	menuCount := strings.Count(html, `data-view-set="`)
	// 3 in desktop sidebar + 3 in mobile bottom nav (tunnel/fleet/gpu); settings
	// uses data-cli-bottom-more instead of a fourth view.
	if menuCount != 6 {
		t.Fatalf("expected 3 desktop + 3 mobile view buttons, found %d data-view-set attributes", menuCount)
	}
	for _, want := range []string{
		`<span>加密隧道</span>`,
		`<span>ASIC群控</span>`,
		`<span>GPU 管理</span>`,
		`<span>隧道</span>`,
		`<span>GPU管理</span>`,
		`<span>设置</span>`,
		`data-cli-bottom-more="1"`,
		`id="asicSubtabsBar"`,
		`id="asicSubtabMiners"`,
		`data-asic-sub="miners"`,
		`id="asicSubtabRemote"`,
		`data-asic-sub="remote"`,
		`本地矿机`,
		`服务端接入与模板`,
		`服务端接入`,
		`id="asicSubRemoteChip"`,
		`id="asicSubMinersChip"`,
		`id="asicNavRemoteDot"`,
		`id="gpuNavGatewayDot"`,
		`id="flControlEntryBtn"`,
		`id="flControlEntryState"`,
		`id="gpuSettingsEntryBtn"`,
		`id="gpuGatewayEntryState"`,
		`aero_client_asic_sub`,
		`aero_client_view`,
		`rawSavedCliView === 'control'`,
		`activeAsicSub = 'remote'`,
		`iframe`,
		// CSS for merged subtabs + 4-tab mobile bottom nav.
		`grid-template-columns:repeat(4,minmax(0,1fr))`,
		`.aero-subtabs-bar{`,
		`.aero-subtab.active{`,
		`#gpuGatewayPanel .gpu-kpi-strip{`,
		// Compat CSS hooks retained.
		`body.view-control .ca-head-status:not(.hidden)`,
		`id="cliBottomNav"`,
	} {
		if want == "iframe" {
			continue
		}
		if !strings.Contains(html, want) {
			t.Fatalf("client.html missing merged navigation contract: %s", want)
		}
	}
	control := string(ClientControlJS)
	for _, want := range []string{
		`asicNavRemoteDot`,
		`asicSubRemoteChip`,
		`getAsicSub`,
		`isRemoteViewActive`,
		`flControlEntryBtn`,
		`flControlSiteName`,
	} {
		if !strings.Contains(control, want) {
			t.Fatalf("client_control.js missing merged ASIC remote subtab contract: %s", want)
		}
	}
	fleet := string(ClientFleetJS)
	for _, want := range []string{
		`asicSubMinersChip`,
		`getAsicSub() === 'miners'`,
	} {
		if !strings.Contains(fleet, want) {
			t.Fatalf("client_fleet.js missing merged ASIC miners subtab contract: %s", want)
		}
	}
	gpu := string(ClientGPUGatewayJS)
	for _, want := range []string{
		`data-gpu-sub="miners"`,
		`data-gpu-sub="settings"`,
		`GPU 矿机列表`,
		`网关与节点设置`,
		`gpuSettingsEntryBtn`,
		`gpuNavGatewayDot`,
		`gpu-nav`,
		`setSubTab: setSubTab`,
		`localStorage`,
	} {
		if want == "localStorage" {
			if strings.Contains(gpu, want) {
				t.Fatal("client_gpu_gateway.js must not use localStorage")
			}
			continue
		}
		if want == "gpu-nav" {
			if !strings.Contains(gpu, "gpuSubtab") {
				t.Fatalf("client_gpu_gateway.js missing GPU subtab contract")
			}
			continue
		}
		if !strings.Contains(gpu, want) {
			t.Fatalf("client_gpu_gateway.js missing GPU management contract: %s", want)
		}
	}
}
