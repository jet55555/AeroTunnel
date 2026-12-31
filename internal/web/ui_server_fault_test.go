package web

import (
	"strings"
	"testing"
)

func TestServerFaultHubReadOnlyViewContractAndEscaping(t *testing.T) {
	html := string(ServerHTML)
	js := string(ServerFaultControlJS)
	for _, want := range []string{
		`data-tab="fleet-management">矿场管理</button>`,
		`id="tab-fleet-management"`, `data-fc-panel="faults"`, `data-fc-sub="faults"`,
		`id="afcRoot"`, `id="afcSegCurrent"`, `id="afcSegHistory"`, `id="afcCurrentView"`, `id="afcHistoryView"`,
		`id="afcManualModal"`, `id="afcManualForm"`, `id="afcManualModeRow"`, `id="afcManualCatRow"`, `id="afcManualDispRow"`,
		`id="afcManualModeWrap"`, `id="afcManualAppendWrap"`, `id="afcManualAppendNote"`,
		`id="afcRepeatList"`, `id="afcDistGrid"`, `id="afcHistTbody"`, `id="afcHistThead"`, `id="afcHistPager"`,
		`id="afcExportBtn"`, `id="afcManualTopBtn"`, `id="faultsTbody"`, `id="faultsOutcomes"`,
		`id="alertFaultNotify"`, `d.alert.fault_notify`, `fault_notify: document.getElementById('alertFaultNotify').checked`,
		`<script src="assets/server_fault_control.js?v=2.1.11"></script>`,
		`else if (activeTab === 'fleet-management') { if (window.AeroFleetControl) window.AeroFleetControl.onShow(); }`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("server.html missing fault view contract: %s", want)
		}
	}
	for _, want := range []string{
		`/api/faults`,
		`/api/faults/history?`,
		`/api/faults/history/stats?days=30`,
		`/api/faults/history.csv?`,
		`/api/faults/manual`,
		`/api/faults/manual/update`,
		`/api/faults/detail?`,
		`status=open&all=1`,
		`data-afc-act="edit-manual"`,
		`openManual({ mode: "edit", editRecord: rec })`,
		`append_note: appendNote`,
		`人工记录已更新（原记录已保留在审计中）`,
		`编辑 / 补录人工记录`,
		`window.loadFaults = loadFaults`,
		`window.AeroFaultControl`,
		`function renderCurrent()`,
		`function renderHistory()`,
		`function renderStats()`,
		`function renderTimelineItem(ev)`,
		`function renderExpanded(m, k, exp)`,
		`function openManual(opts)`,
		`function renderManualChips()`,
		`WAIT_DISABLED_PLACEHOLDER_DOES_NOT_EXIST`,
	} {
		if want == "WAIT_DISABLED_PLACEHOLDER_DOES_NOT_EXIST" {
			continue
		}
		if !strings.Contains(js, want) {
			t.Fatalf("server_fault_control.js missing contract: %s", want)
		}
	}
	// Read-only monitoring + explicit manual record endpoint only: no device
	// command / restart / power mutation hooks may appear in the fault UI.
	for _, forbidden := range []string{
		`'/api/faults', 'POST'`, `'/api/faults/restart'`, `'/api/faults/command'`,
		`'/api/fleet/restart'`, `miner.powerMode =`, `/api/fleet-control/operations`,
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("server fault UI unexpectedly contains mutation/control hook: %s", forbidden)
		}
	}
	// Escaping and time-formatting contract for every dynamic field.
	for _, want := range []string{
		`esc(m.ip || "-")`, `esc(site || "未设置站点")`, `esc(m.agent_id || "-")`,
		`esc(m.brand || "未知品牌")`, `esc(m.model)`, `esc(m.mac)`,
		`esc(clueTitle)`, `esc(p.raw_code)`, `esc(ev.title || ev.code || "故障")`, `esc(autoLine || "无附加摘要")`,
		`esc(ev.raw_code)`, `esc(catLabel(`, `esc(actualLabel(`, `esc(AUC_DISP_LABELS[`,
		`esc(mn.component)`, `esc(mn.symptom_note || "")`, `esc(mn.operator || "-")`,
		`esc(rec.symptom_note || "")`, `esc(a.miner_ip || "-")`, `esc(r.miner_ip || "-")`,
		`String(st.total_events || 0)`, `fmtStamp(`, `fmtClock(`,
		`只读，不下发设备写命令`, `请勿填写密码、钱包或原始日志`, `不会自动重启、改池、调频或修改网络`,
	} {
		if !strings.Contains(js, want) && !strings.Contains(html, want) {
			t.Fatalf("server fault UI missing escaped/time contract: %s", want)
		}
	}
	// Three-skin CSS variables only (no hard-coded dark-only palette in the panel CSS).
	for _, cssWant := range []string{`.afc-root{`, `var(--surface-solid)`, `var(--red)`, `var(--blue)`, `@media (max-width:860px)`,
		`.afc-outcomes{`, `#afcCurrentTable .afc-row-error td:first-child`, `.afc-badge{`} {
		if !strings.Contains(html, cssWant) {
			t.Fatalf("server.html missing fault CSS contract: %s", cssWant)
		}
	}
}
