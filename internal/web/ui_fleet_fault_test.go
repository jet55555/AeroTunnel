package web

import (
	"strings"
	"testing"
)

func TestFleetFaultHintAndDrawerCardContract(t *testing.T) {
	js := string(ClientFleetJS)
	for _, want := range []string{
		`id="flDrawerFaultCard"`,
		`loadDrawerFault(m.ip);`,
		`'/api/fleet/faults?ip='`,
		`'/api/fleet/faults/outcome', 'POST'`,
		`function faultBriefHintHTML(m)`,
		`function renderFaultReportHTML(report)`,
		`function loadDrawerFault(ip)`,
		`function bindFaultOutcomeActions(ip)`,
		`id="flFaultOutcomeSel"`,
		`id="flFaultOutcomeBtn"`,
		`记录实际处理原因（本地保存，供后续规则校准）`,
		`不会自动修改规则或设备`,
		`FAULT_CONFIDENCE_LABELS = { reported: '明确证据', likely: '高度疑似', possible: '可能' }`,
		`config: '配置/待配置'`,
		`散热/水冷`,
		`已确认现象`,
		`可能原因（按排查优先级）`,
		`建议排查（先做安全、低成本项）`,
		`其他线索（`,
		`原始证据与规则来源`,
		`当前为历史状态，最后一次成功采集`,
		`不会自动重启、改池、调频或修改网络`,
		`_testRenderFaultReportHTML`,
		`_testFaultBriefHintHTML`,
		`${C.esc(shown)}`,
		`${C.esc(String(primary.title || ''))}`,
		`const ev = faultEvidenceHTML(primary.evidence || []);`,
		`<td data-fl-col="status"><div class="fl-status-cell">${statusChipHTML(m)}${faultBriefHintHTML(m)}</div></td>`,
		`状态 / 故障描述`,
		`.fl-status-cell { display:flex; align-items:center;`,
		`.fl-fault-hint-title { display:block; min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;`,
		`class="fl-fault-more">+${faultCount - 1}</span>`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_fleet.js missing fault hint/detail contract: %s", want)
		}
	}
	for _, forbidden := range []string{
		`switch (primary.code)`,
		`switch (f.code)`,
		`vendor_code_unknown` + `(`,
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("client_fleet.js should render structured findings rather than decode fault codes in JS: %s", forbidden)
		}
	}
}
