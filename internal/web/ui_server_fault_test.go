package web

import (
	"strings"
	"testing"
)

func TestServerFaultHubReadOnlyViewContractAndEscaping(t *testing.T) {
	html := string(ServerHTML)
	for _, want := range []string{
		`data-tab="fleet-management">矿场管理</button>`,
		`id="tab-fleet-management"`, `data-fc-panel="faults"`, `data-fc-sub="faults"`,
		`id="fhAgents"`, `id="fhFaultMiners"`, `id="fhStaleMiners"`, `id="fhOutcomeCount"`,
		`id="faultsTbody"`, `id="faultsDetailCard"`, `id="faultsDetailBody"`, `id="faultsOutcomes"`,
		`id="alertFaultNotify"`, `d.alert.fault_notify`, `fault_notify: document.getElementById('alertFaultNotify').checked`,
		`api('/api/faults')`,
		`api('/api/faults/detail?agent_id=' + encodeURIComponent(m.agent_id || '') + '&ip=' + encodeURIComponent(m.ip || '')`,
		`function renderFaultsOverview()`,
		`function renderServerFaultFinding(f)`,
		`async function loadFaultDetail(m)`,
		`else if (activeTab === 'fleet-management') { if (window.AeroFleetControl) window.AeroFleetControl.onShow(); }`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("server.html missing central fault view contract: %s", want)
		}
	}
	// The central page is read-only: no mutation/control API should be reachable
	// from the fault view JavaScript.
	for _, forbidden := range []string{
		`'/api/faults', 'POST'`, `'/api/faults/restart'`, `'/api/faults/command'`,
		`'/api/fleet/restart'`, `miner.powerMode =`,
	} {
		if strings.Contains(html, forbidden) {
			t.Fatalf("server fault UI unexpectedly contains mutation/control hook: %s", forbidden)
		}
	}
	// Static escaping contract complements backend tests and the inline-script
	// syntax check in scripts/verify.js.
	for _, want := range []string{
		`esc(m.agent_id || '-')`, `esc(m.site_id)`, `esc(m.ip || '-')`,
		`esc(m.brand || '未知品牌')`, `esc(m.model)`, `esc(m.mac)`,
		`esc(p.title || p.code || '故障线索')`, `esc(p.raw_code)`,
		`esc(f.title || f.code || '故障线索')`, `esc(f.summary || '')`, `esc(x)`,
		`esc(e.field || '-')`, `esc(e.value || '')`, `esc(e.source)`,
		`esc(o.agent_id || '-')`, `esc(o.miner_ip || '-')`, `esc(o.primary_code || '-')`,
		`esc(FAULT_ACTUAL_LABELS[o.actual_category] || o.actual_category || '-')`,
		`esc(rep.note || `, `只读监控：上报仅经加密隧道控制流`,
		`不会自动重启、改池、调频或修改网络`,
		`服务端不会自动重启、改池、调频、修改网络或下发任何矿机指令`,
		`推送矿场故障告警（严重/警告）`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("server fault UI missing escaped field contract: %s", want)
		}
	}
}
