package web

import (
	"strings"
	"testing"
)

func TestAnodizedAluminiumShellAndFleetContract(t *testing.T) {
	html := string(ClientHTML)
	for _, want := range []string{
		`data-skin="aluminum"`,
		`data-skin-set="aluminum"`,
		`data-skin-set="graphite"`,
		`data-skin-set="washi"`,
		`title="阳极铝"`,
		`title="石墨"`,
		`title="和纸"`,
		`data-theme-set="light"`,
		`data-theme-set="dark"`,
		`<html lang="zh-CN" data-theme="dark" data-skin="aluminum">`,
		`const SKIN_DEFAULT_THEME = { aluminum: 'dark', graphite: 'dark', washi: 'light' };`,
		`applyTheme(localStorage.getItem('aero_client_theme') || SKIN_DEFAULT_THEME[savedSkin] || 'dark');`,
		`applyTheme(SKIN_DEFAULT_THEME[b.dataset.skinSet] || 'dark');`,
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
		`data-skin-set="morandi"`,
		`data-skin-set="apple"`,
		`data-skin-set="titanium"`,
		`data-skin-set="indigo"`,
		`data-skin-set="ember"`,
	} {
		if strings.Contains(html, removed) {
			t.Fatalf("client.html still exposes removed skin option: %s", removed)
		}
	}

	js := string(ClientFleetJS)
	for _, want := range []string{
		`[data-skin="aluminum"] #fleetView`,
		`[data-skin="graphite"] #fleetView`,
		`[data-skin="washi"] #fleetView`,
		`--fl-ir:#5fd7d1`,
		`--fl-ir:#0e7c86`,
		`--fl-ir:#70c6c2`,
		`k === 'iceriver') { col = 'var(--fl-ir)'`,
		`id="flAttentionCount"`,
		`id="flPanelCount"`,
		`class="fl-panel-head"`,
		`class="fl-group-row`,
		`fl-row-zero`,
		`fl-row-hot`,
		`rankCounts[minerIPSortRank(m)]++`,
		`colspan="13"`,
		`#fleetView .fl-kpi-val .big { font-family:inherit; font-size:29px; line-height:1; font-weight:700; letter-spacing:-.7px; }`,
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
	if strings.Contains(js, `k === 'iceriver') { col = 'var(--fl-err)'`) {
		t.Fatal("IceRiver brand colour must not use the danger/error colour")
	}
	if strings.Contains(js, `<th>散热</th>`) {
		t.Fatal("fl table must not expose the removed cooling column")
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
	for _, want := range []string{`id="updHighlights"`, `d.highlights`, `visibilitychange`} {
		if !strings.Contains(server, want) {
			t.Fatalf("server update UI missing contract: %s", want)
		}
	}
}
