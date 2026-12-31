package web

import (
	"strings"
	"testing"
)

func TestAnodizedAluminiumShellAndFleetContract(t *testing.T) {
	html := string(ClientHTML)
	for _, want := range []string{
		`data-skin="aluminum"`,
		`<html lang="zh-CN" data-theme="dark" data-skin="aluminum">`,
		`id="aeroThemeToggle"`,
		`class="aero-theme-corner"`,
		`class="brand-mark brand-mark-client"`,
		`<path d="M12 2L2 7l10 5 10-5-10-5z"/>`,
		`data-view-set="fleet"`,
		`data-view-set="gpu"`,
		`<span>ASIC群控</span>`,
		`<span>GPU 管理</span>`,
		`id="controlAgentMount"`,
		`id="asicSubtabsBar"`,
		`id="asicSubtabMiners"`,
		`id="asicSubtabRemote"`,
		`id="gpuGatewayPanel"`,
		`const savedTheme =`,
		`applyTheme(savedTheme === 'light' ? 'light' : 'dark');`,
		`aeroThemeToggle.onclick =`,
		`client_fleet.js?v=2.1.11`,
		`client_control.js?v=2.1.11`,
		`client_gpu_gateway.js?v=2.1.11`,
		`id="aeroSidebar"`,
		`id="aeroPageTitle"`,
		`id="aeroPageSub"`,
		`id="sideRtt"`,
		`id="sideNode"`,
		`id="cliViewSwitch"`,
		`id="fleetNavCount"`,
		`font-family:-apple-system,BlinkMacSystemFont,"SF Pro Display","SF Pro Text","PingFang SC","Microsoft YaHei",sans-serif`,
		`.stat-val{font-family:inherit;font-weight:700;letter-spacing:-.6px}`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("client.html missing final aluminium shell contract: %s", want)
		}
	}
	for _, removed := range []string{
		`data-skin-set="aluminum"`,
		`data-skin-set="graphite"`,
		`data-skin-set="washi"`,
		`data-skin-set="morandi"`,
		`data-skin-set="apple"`,
		`data-skin-set="titanium"`,
		`data-skin-set="indigo"`,
		`data-skin-set="ember"`,
		`data-theme-set="light"`,
		`data-theme-set="dark"`,
		`id="cliThemeToggle"`,
		`SKIN_DEFAULT_THEME`,
		`function applySkin(`,
		`data-view-set="control"`,
	} {
		if strings.Contains(html, removed) {
			t.Fatalf("client.html still exposes removed skin option: %s", removed)
		}
	}

	js := string(ClientFleetJS)
	for _, want := range []string{
		`[data-skin="aluminum"] #fleetView`,
		`[data-skin="aluminum"][data-theme="dark"] #fleetView`,
		`--fl-ir:#5fd7d1`,
		`--fl-ir:#2c8a9d`,
		`--fl-ir:#70c6c2`,
		`k === 'iceriver') { col = 'var(--fl-ir)'`,
		`id="flBrandMore"`,
		`class="fl-more-select"`,
		`function syncBrandTabs`,
		`#flBrandSeg > button:nth-child(n+4)`,
		`@media (max-width:1200px)`,
		`option[data-count-id]`,
		`点击「扫描网段」自动探测本机局域网`,
		`tr.fl-row-zero { background:linear-gradient(90deg, rgba(255,128,128,.11), rgba(255,128,128,.025) 60%, transparent); }`,
		`tr.fl-row-zero td:first-child { box-shadow:inset 3px 0 0 var(--fl-err);`,
		`class="fl-model-cell"`,
		`id="flAttentionCount"`,
		`id="flPanelCount"`,
		`class="fl-panel-top"`,
		`class="fl-toolbar"`,
		`class="fl-panel-actions"`,
		`fl-qa-row`,
		`title="更多信息" aria-label="更多信息"`,
		`class="fl-group-row`,
		`fl-row-zero`,
		`fl-row-hot`,
		`rankCounts[minerIPSortRank(m)]++`,
		`const colCount = visibleColumnKeys.size + 2;`,
		`colspan="${colCount}"`,
		`#fleetView .fl-kpi-val .big { font-family:inherit; font-size:25px; line-height:1.05; font-weight:700; letter-spacing:-.5px; }`,
		`#fleetView .fl-kpi { min-height:102px; padding:10px 13px 10px; justify-content:flex-start; }`,
		`#fleetView .fl-kpi-row { display:flex; align-items:center; justify-content:space-between;`,
		`#fleetView .fl-kpi-side { display:flex; flex-direction:column; align-items:flex-end;`,
		`#fleetView .fl-triage-grid { grid-template-columns:repeat(4,minmax(0,1fr)); gap:4px; margin-top:6px; }`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_fleet.js missing final aluminium/grouping contract: %s", want)
		}
	}
	for _, removed := range []string{`[data-skin="indigo"]`, `[data-skin="ember"]`} {
		if strings.Contains(js, removed) {
			t.Fatalf("client_fleet.js still contains removed skin styles: %s", removed)
		}
	}
	if strings.Contains(js, `点击右上角「扫描网段」`) {
		t.Fatal("fleet scan hint must not say 右上角")
	}
	if strings.Contains(js, `k === 'iceriver') { col = 'var(--fl-err)'`) {
		t.Fatal("IceRiver brand colour must not use the danger/error colour")
	}
	if strings.Contains(js, `<th>散热</th>`) {
		t.Fatal("fl table must not expose the removed cooling column")
	}
}

func TestCollapsibleSidebarAndColumnSettings(t *testing.T) {
	html := string(ClientHTML)
	for _, want := range []string{
		`id="aeroSidebarToggle"`,
		`aero_sidebar_state`,
		`max-width:1600px`,
		`data-sidebar`,
		`收起侧栏`,
		`展开侧栏`,
		`html[data-sidebar="collapsed"] .aero-view-switch button span`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("client sidebar missing contract: %s", want)
		}
	}
	js := string(ClientFleetJS)
	for _, want := range []string{
		`id="flColumnsBtn"`,
		`id="flColsModal"`,
		`id="flColsGrid"`,
		`列表项设置`,
		`恢复默认列`,
		`FLEET_COLUMN_DEFS`,
		`aero_fleet_visible_columns`,
		`const FLEET_COLUMN_STORAGE = 'aero_fleet_visible_columns';`,
		`{ key: 'cooling', label: '散热 / 风扇', hint: '风冷 / 水冷与风扇转速' }`,
		`{ key: 'rated', label: '额定算力 / 达成率', hint: '标称算力与实时达成比例' }`,
		`{ key: 'last_error', label: '最后错误', hint: '最近一次采集错误信息' }`,
		`{ key: 'updated_at', label: '最后刷新', hint: '最近一次成功刷新时间' }`,
		`data-fl-col="cooling"`,
		`data-fl-col="last_error"`,
		`#fleetView .fl-col-off { display:none!important; }`,
		`max-width:1750px`,
		`applyFleetColumnVisibility()`,
		`persistVisibleColumnKeys()`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("fleet column settings missing contract: %s", want)
		}
	}
	if strings.Contains(js, `{ key: 'cooling', label: '散热 / 风扇', hint: '风冷 / 水冷与风扇转速', default: true }`) {
		t.Fatal("cooling column must stay opt-in, not a default column")
	}
}

func TestUpdatePromptHighlightsAndFasterRefresh(t *testing.T) {
	html := string(ClientHTML)
	for _, want := range []string{
		`id="cliUpdTitle"`,
		`id="cliUpdPublished"`,
		`id="cliUpdHighlights"`,
		`id="cliUpdHighlightsEmpty"`,
		`id="cliUpdAutoTip"`,
		`d.highlights`,
		`30 * 60 * 1000`,
		`visibilitychange`,
		`更新客户端.bat`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("client update UI missing contract: %s", want)
		}
	}
	server := string(ServerHTML)
	for _, want := range []string{`id="updHighlights"`, `d.highlights`, `visibilitychange`, `syncServerVersion`, `id="verTag"`} {
		if !strings.Contains(server, want) {
			t.Fatalf("server update UI missing contract: %s", want)
		}
	}
	if strings.Contains(server, `>v1.1.0<`) || strings.Contains(string(ClientHTML), `>v1.1.0<`) {
		t.Fatal("version badges must not keep the stale v1.1.0 placeholder")
	}
}

func TestUpdateOneClickAndAutoStartSettings(t *testing.T) {
	html := string(ClientHTML)
	for _, want := range []string{
		`id="cliApplyUpdBtn"`,
		`id="cliUpdApplyStatus"`,
		`id="openStartupBtn"`,
		`id="startupModal"`,
		`id="startupSwitch"`,
		`id="startupStateDesc"`,
		`id="startupTaskLine"`,
		`id="startupStatusBadge"`,
		`id="closeStartupBtn"`,
		`id="startupRefreshBtn"`,
		`/api/update/apply`,
		`/api/update/apply/status`,
		`/api/autostart`,
		`立即自动更新`,
		`客户端正在重启，正在等待新版本就绪`,
		`开机自启`,
		`AeroTunnelClient`,
		`不会断开当前连接`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("one-click update / autostart UI missing contract: %s", want)
		}
	}
}
