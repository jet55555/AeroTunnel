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
		`<td data-fl-col="status"><div class="fl-status-cell">${statusCell}</div></td>`,
		`{ key: 'status', label: '状态', hint: '运行状态与告警标签；存在故障分析时，悬停状态标签或 0 算力查看', default: true }`,
		`data-fl-sort="status">状态</th>`,
		`id="flFaultPopover"`,
		`function renderFaultPreviewHTML(report, fallbackBrief)`,
		`function showFaultPopover(ip, anchor)`,
		`function hideFaultPopover()`,
		`function positionFaultPopover(rect)`,
		`'/api/fleet/faults?ip='`,
		`class="fl-fault-trigger" data-fault-ip="${safeIP}"`,
		`class="fl-hash-cell${triggerIP ? ' fl-fault-trigger' : ''}"`,
		`_testRenderFaultPreviewHTML`,
		`fl-fault-popover`,
		`正在读取完整故障分析…`,
		`.fl-status-cell { display:flex; align-items:center;`,
		`.fl-fault-hint-title { display:block; min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap;`,
		`class="fl-fault-more">+${faultCount - 1}</span>`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_fleet.js missing fault hint/detail contract: %s", want)
		}
	}
	// v2.0.8 local fault history buffer / offline queue read-only panel.
	for _, want := range []string{
		`id="flLocalFaultCard"`, `id="flLocalFaultSummary"`, `id="flLocalFaultBody"`,
		`function renderLocalFaultHistory(d)`, `function loadLocalFaultHistory()`,
		`'/api/fleet/faults/history?limit=10'`,
		`本地故障历史缓冲与上报队列（只读）`,
		`accepted_event_ids`,
		`${C.esc(String(ev.miner_ip || '-'))}`,
		`${C.esc(String(ev.title || ev.code || '故障线索'))}`,
		`${C.esc(C.fmtStamp(ev.opened_at_ts, '-'))}`,
		`${C.esc(String((e && e.message) || e || '请求失败'))}`,
		`不会自动修改规则或设备`,
		`data/fault-history.ndjson`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_fleet.js missing local fault history panel contract: %s", want)
		}
	}
	if strings.Contains(js, `${statusChipHTML(m)}${faultBriefHintHTML(m)}`) {
		t.Fatal("client_fleet.js must not render inline fault description in the status column anymore")
	}
	for _, forbidden := range []string{
		`状态 / 故障描述`,
		`switch (primary.code)`,
		`switch (f.code)`,
		`vendor_code_unknown` + `(`,
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("client_fleet.js should render structured findings rather than decode fault codes in JS: %s", forbidden)
		}
	}
}
