// Run with: node internal/web/client_fleet_fault_test.js
// Verifies the client fault hint/card renderer escapes API strings and preserves
// evidence/confidence/timestamp details without doing rule decoding in JS.
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

function esc(v) {
  return String(v === null || v === undefined ? '' : v)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
}

const src = fs.readFileSync(path.join(__dirname, 'client_fleet.js'), 'utf8');
const context = {
  window: {
    __AERO_FLEET_TEST_HOOKS__: true,
    AeroClient: {
      esc,
      fmtStamp: ts => 'STAMP:' + ts,
      fmtClock: ts => 'CLOCK:' + ts,
      parseIPv4Num(ip) {
        const parts = String(ip || '').split('.');
        if (parts.length !== 4 || parts.some(p => !/^\d+$/.test(p))) return null;
        return parts.reduce((n, p) => n * 256 + Number(p), 0);
      }
    }
  },
  localStorage: { getItem: () => null },
  setTimeout: () => {},
  console
};
vm.createContext(context);
new vm.Script(src, { filename: 'client_fleet.js' }).runInContext(context);

const F = context.window.AeroFleet;
assert.strictEqual(typeof F._testRenderFaultReportHTML, 'function');
assert.strictEqual(typeof F._testFaultBriefHintHTML, 'function');

const evil = '<img src=x onerror=alert(1)>';
const report = {
  schema_version: 'aerotunnel-fault-v1',
  catalog_version: 'test-rules-1',
  observed_at_ts: 1798070000000,
  analyzed_at_ts: 1798070001234,
  facts: [{ label: '水温', value: '进水 30 / 出水 47 <b>温差17</b>' }],
  primary_fault: { code: 'cooling_blockage_suspected', severity: 'error', category: 'cooling', confidence: 'likely', title: '疑似散热受阻 ' + evil },
  findings: [
    {
      rule_id: 'cooling.telemetry', code: 'cooling_blockage_suspected', severity: 'error', category: 'cooling',
      confidence: 'likely', title: '疑似散热受阻 ' + evil, raw_code: '541',
      summary: '<script>alert(1)</script> 水冷板/水路排查',
      possible_causes: ['散热板/水路堵塞', '风扇 ' + evil],
      checks: ['检查阀门 ' + evil],
      evidence: [{ field: 'water_temperature', value: '温差 17°C <x>' }],
      source: '设备遥测 <source>'
    },
    {
      rule_id: 'vendor.whatsminer.board.541', code: 'whatsminer_board_chip_id_541', severity: 'warn', category: 'hashboard',
      confidence: 'reported', title: '设备错误码 541 ' + evil, raw_code: '541',
      summary: 'Slot1 读取芯片 ID 失败', possible_causes: ['算力板/芯片'], checks: ['检查排线']
    }
  ]
};
const html = F._testRenderFaultReportHTML(report);
for (const raw of ['<img src=x', '<script>', '<b>温差', '<b>散热', '<source>', '<x>']) {
  assert.ok(!html.includes(raw), 'unescaped API string leaked: ' + raw + '\n' + html);
}
for (const want of ['明确证据', '散热/水冷', '已确认现象', '可能原因（按排查优先级）', '建议排查', '原始证据与规则来源',
  '其他线索（1 项）', '规则库 test-rules-1', 'STAMP:1798070000000', 'CLOCK:1798070001234',
  '不会自动重启、改池、调频或修改网络', '原始码 541', '记录实际处理原因', 'id="flFaultOutcomeSel"',
  'id="flFaultOutcomeBtn"', 'value="cooling"', 'value="hashboard"', 'value="power"', 'value="unknown"',
  '不会自动修改规则或设备']) {
  assert.ok(html.includes(want), 'missing rendered text: ' + want + '\n' + html);
}
assert.ok(html.includes('&lt;img src=x onerror=alert(1)&gt;'));
assert.ok(html.includes('&lt;script&gt;alert(1)&lt;/script&gt;'));

const stale = F._testRenderFaultReportHTML({
  catalog_version: 'test-rules-1', observed_at_ts: 123, stale: true,
  facts: [{ label: '温度', value: '101°C' }],
  findings: [{ ...report.findings[0], stale: true, title: '矿机离线（最后一次温度 101°C）' }]
});
assert.ok(stale.includes('当前为历史状态'), 'stale report must warn old data is not current');
assert.ok(stale.includes('STAMP:123'));
assert.ok(!stale.includes('<img src=x'));

const healthy = F._testRenderFaultReportHTML({
  catalog_version: 'test-rules-1', observed_at_ts: 456, findings: [], note: '矿机处于休眠/停挖模式，不判定硬件故障。',
  facts: [{ label: '工作模式', value: '休眠/停挖' }]
});
assert.ok(healthy.includes('休眠/停挖模式'), healthy);
assert.ok(healthy.includes('已确认现象'), healthy);
assert.ok(!healthy.includes('可能原因（按排查优先级）'), healthy);
assert.ok(!healthy.includes('flFaultOutcomeBtn'), 'healthy report must not ask for actual-failure feedback');

// v2.0.8 local fault history buffer / offline queue read-only panel.
assert.strictEqual(typeof F._testLocalFaultHistoryHTML, 'function');
const lfh = F._testLocalFaultHistoryHTML({
  ok: true, available: true, generated_at_ts: 1798070000000, total: 2, pending: 1, open: 1,
  policy: { retention_days: 14, max_events: 5000 },
  status: { Enabled: true, LastError: '<img src=x onerror=alert(1)>', ConsecutiveFailures: 2, LastEventsAccepted: 1 },
  events: [
    { miner_ip: '192.0.2.10 ' + evil, status: 'open', synced: false, opened_at_ts: 1798070000001, title: '故障 ' + evil, raw_code: '<b>541</b>', site_id: '<i>site</i>', model: 'M63', category: 'cooling', severity: 'error' },
    { miner_ip: '192.0.2.11', status: 'recovered', synced: true, opened_at_ts: 1798060000000, recovered_at_ts: 1798060100000, title: '已恢复', code: 'offline' }
  ]
});
for (const raw of ['<img src=x', '<b>541', '<i>site', '<script>', '<b>散热']) {
  assert.ok(!lfh.html.includes(raw), 'local fault history leaked unescaped API string: ' + raw + '\n' + lfh.html);
}
for (const want of ['缓冲 2 条 · 待上报 1 条', 'accepted_event_ids', '保留策略：14 天 / 最多 5000 条',
  'STAMP:1798070000000', 'STAMP:1798070000001', 'STAMP:1798060100000', 'data/fault-history.ndjson',
  '待上报', '已上报', '进行中', '已恢复', 'id="flLocalFaultRefreshBtn"', '最近上报失败']) {
  assert.ok(lfh.summary.includes(want) || lfh.html.includes(want), 'local fault history missing: ' + want + '\n' + JSON.stringify(lfh));
}
const lfhEmpty = F._testLocalFaultHistoryHTML({ ok: true, available: false });
assert.strictEqual(lfhEmpty.summary, '未启用');
assert.ok(lfhEmpty.html.includes('本地故障上报未启用'));
const lfhNone = F._testLocalFaultHistoryHTML({ ok: true, available: true, total: 0, pending: 0, open: 0, policy: { retention_days: 21, max_events: 200 }, status: {}, events: [] });
assert.ok(lfhNone.html.includes('本地近期缓冲暂无故障事件'));
assert.ok(lfhNone.html.includes('21 天 / 最多 200 条'));

const hint = F._testFaultBriefHintHTML({
  primary_fault: { title: '待配置矿池 ' + evil, severity: 'info', category: 'config', confidence: 'reported' }
});
assert.ok(hint.includes('fl-fault-hint'));
assert.ok(hint.includes('var(--fl-accent)'));
assert.ok(hint.includes('&lt;img src=x onerror=alert(1)&gt;'));
assert.ok(!hint.includes('<img src=x'));
const staleHint = F._testFaultBriefHintHTML({
  primary_fault: { title: '矿机离线', severity: 'error', stale: true }
});
assert.ok(staleHint.includes('上次：矿机离线'));
assert.ok(staleHint.includes('var(--fl-muted)'));
assert.strictEqual(F._testFaultBriefHintHTML({}), '');

assert.strictEqual(typeof F._testRenderFaultPreviewHTML, 'function');
const preview = F._testRenderFaultPreviewHTML(report);
for (const raw of ['<img src=x', '<script>', '<b>温差', '<b>散热', '<source>', '<x>']) {
  assert.ok(!preview.includes(raw), 'preview leaked unescaped API string: ' + raw + '\n' + preview);
}
for (const want of ['故障分析', '高度疑似', '散热/水冷', '可能原因', '建议排查', '检查阀门',
  '另有 1 条其他故障线索', '点击该行查看完整分析', '原始码 541']) {
  assert.ok(preview.includes(want), 'preview missing rendered text: ' + want + '\n' + preview);
}
assert.ok(preview.includes('&lt;img src=x onerror=alert(1)&gt;'));
const many = F._testRenderFaultPreviewHTML({
  catalog_version: 'x',
  findings: [{ ...report.findings[0], possible_causes: ['a', 'b', 'c', 'd', 'e', 'f'], checks: ['x1', 'x2', 'x3', 'x4', 'x5'] }]
});
assert.ok(many.includes('…另有 2 项，点击该行查看完整内容'), many);
assert.ok(many.includes('x4') && !many.includes('<li>x5</li>'), many);
const stalePreview = F._testRenderFaultPreviewHTML({
  catalog_version: 'x', observed_at_ts: 123, stale: true,
  findings: [{ ...report.findings[0], stale: true }]
});
assert.ok(stalePreview.includes('当前为历史状态'), stalePreview);
assert.ok(stalePreview.includes('STAMP:123'), stalePreview);
const fallbackPreview = F._testRenderFaultPreviewHTML(null, {
  title: '待配置矿池 ' + evil, severity: 'info', category: 'config', confidence: 'reported'
});
assert.ok(fallbackPreview.includes('待配置矿池'), fallbackPreview);
assert.ok(fallbackPreview.includes('配置/待配置'), fallbackPreview);
assert.ok(fallbackPreview.includes('&lt;img src=x onerror=alert(1)&gt;'), fallbackPreview);
assert.ok(!fallbackPreview.includes('<img'), fallbackPreview);
const healthyPreview = F._testRenderFaultPreviewHTML({
  catalog_version: 'x', findings: [], note: '休眠模式 ' + evil, facts: []
});
assert.ok(healthyPreview.includes('无异常线索'), healthyPreview);
assert.ok(healthyPreview.includes('休眠模式'), healthyPreview);
assert.ok(!healthyPreview.includes('<img'), healthyPreview);
assert.ok(F._testRenderFaultPreviewHTML(null, null).includes('暂无可用的故障分析结果'));

console.log('client_fleet_fault_test: OK (escaping, confidence, evidence, stale, pending-config hints and hover preview)');
