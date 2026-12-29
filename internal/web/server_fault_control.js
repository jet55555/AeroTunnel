/* AeroTunnel v2.0.8 服务端故障监测与历史诊断（当前故障 / 历史与人工记录）。
   所有服务端/客户端文本插入 DOM 前必须经过 esc()；时间统一走 fmtStamp/fmtClock。 */
(function () {
  "use strict";
  if (!document.getElementById("afcRoot")) return;

  const FAULT_SEV_LABELS = { error: "严重", warn: "警告", info: "提示" };
  const FAULT_CONF_LABELS = { reported: "明确证据", likely: "高度疑似", possible: "可能线索" };
  const FAULT_CAT_LABELS = {
    connectivity: "离线/连接", cooling: "散热/水冷", hashboard: "芯片/算力板", power: "电源/供电",
    config: "配置", network: "网络/矿池", performance: "性能/算力", firmware: "固件/模式", unknown: "未知/其他"
  };
  const FAULT_ACTUAL_LABELS = {
    connectivity: "离线/连接", cooling: "散热/水冷", hashboard: "芯片/算力板", power: "电源/供电",
    config: "固件/配置", network: "网络/矿池", performance: "性能/算力", firmware: "固件/模式", unknown: "其他/误报"
  };
  const AUC_MANUAL_CATS = [
    ["cooling", "散热 / 水冷"], ["hashboard", "芯片 / 算力板"], ["power", "电源 / 供电"], ["network", "网络 / 矿池"],
    ["connectivity", "离线 / 连接"], ["performance", "性能 / 算力"], ["config", "固件 / 配置"], ["unknown", "其他 / 误报"]
  ];
  const AUC_DISPOSITIONS = [
    ["fixed", "已修复"], ["observing", "观察中（防复发）"], ["pending_repair", "待下架送修"], ["false_positive", "系统误报"]
  ];
  const AUC_DISP_LABELS = { fixed: "已修复", observing: "观察中（防复发）", pending_repair: "待下架送修", false_positive: "系统误报" };
  const AUC_MODE_LABELS = { current: "当前故障", history: "历史事件", standalone: "独立巡检" };

  const S = {
    overview: null,
    stats: null,
    minerAgg: new Map(),
    openEvents: new Map(),
    view: "current",
    histView: "events",
    loading: false,
    lastLoadTs: 0,
    filters: { q: "", severity: "", site: "" },
    hist: { q: "", days: 30, status: "all", manual: "any", manualOverride: null, page: 1, pageSize: 20, ip: "" },
    history: null,
    expanded: new Map(), // key -> {loading, events, detail, error, standalone}
    expandedOrder: [],
    manual: { mode: "standalone", eventId: "", ip: "", category: "", disposition: "observing", operator: "", editId: "", editRecord: null },
    manualEventOptions: [],
    manualById: new Map(),
    manualBusy: false
  };
  function registerManual(rec) {
    if (rec && rec.id) S.manualById.set(String(rec.id), copyManual(rec));
  }
  function copyManual(rec) {
    return Object.assign({}, rec || {});
  }

  function $id(id) { return document.getElementById(id); }
  function keyOf(agentId, ip) { return String(agentId || "") + "|" + String(ip || ""); }
  function sevLabel(sev) { return FAULT_SEV_LABELS[String(sev || "")] || String(sev || "未知"); }
  function sevCls(sev) { return sev === "error" ? "afc-badge-error" : (sev === "warn" ? "afc-badge-warn" : "afc-badge-info"); }
  function catLabel(cat) { return FAULT_CAT_LABELS[String(cat || "")] || String(cat || "未知"); }
  function actualLabel(cat) { return FAULT_ACTUAL_LABELS[String(cat || "")] || String(cat || "未知"); }
  function confLabel(c) { return FAULT_CONF_LABELS[String(c || "")] || String(c || "未知"); }
  function durText(ms) {
    let s = Math.max(0, Math.floor(Number(ms || 0) / 1000));
    const d = Math.floor(s / 86400); s -= d * 86400;
    const h = Math.floor(s / 3600); s -= h * 3600;
    const m = Math.floor(s / 60); s -= m * 60;
    if (d > 0) return `${d}d ${h}h`;
    if (h > 0) return `${h}h ${m}m`;
    if (m > 0) return `${m}m ${s}s`;
    return `${s}s`;
  }
  function eventDurMs(ev) {
    if (ev.status === "recovered" && ev.recovered_at_ts > 0) {
      return ev.duration_ms > 0 ? ev.duration_ms : Math.max(0, ev.recovered_at_ts - ev.opened_at_ts);
    }
    return Math.max(0, Date.now() - Number(ev.opened_at_ts || 0));
  }
  function shortLocal(ts, fallback) {
    const n = Number(ts || 0);
    if (n > 0) {
      try {
        return new Date(n).toLocaleString([], { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
      } catch (e) {}
    }
    return fallback || "";
  }
  function copyEvent(ev) {
    const out = Object.assign({}, ev || {});
    out.clues = Array.isArray(ev && ev.clues) ? ev.clues.slice() : [];
    out.facts = Array.isArray(ev && ev.facts) ? ev.facts.slice() : [];
    out.manuals = Array.isArray(ev && ev.manuals) ? ev.manuals.slice() : [];
    out.outcomes = Array.isArray(ev && ev.outcomes) ? ev.outcomes.slice() : [];
    return out;
  }

  /* ---------------- Loading ---------------- */

  function historyQuery(extra) {
    const h = S.hist;
    const params = new URLSearchParams();
    if (h.q) params.set("q", h.q);
    if (h.days > 0) params.set("days", String(h.days)); else params.set("all", "1");
    if (h.status && h.status !== "all") params.set("status", h.status);
    if (h.manualOverride) params.set("manual", h.manualOverride);
    else if (h.manual && h.manual !== "any") params.set("manual", h.manual);
    if (h.ip) params.set("ip", h.ip);
    params.set("view", S.histView === "miners" ? "miners" : "events");
    params.set("page", String(h.page || 1));
    params.set("page_size", String(h.pageSize || 20));
    if (extra) {
      Object.keys(extra).forEach(k => { if (extra[k] !== null && extra[k] !== undefined && extra[k] !== "") params.set(k, String(extra[k])); else params.delete(k); });
    }
    return params.toString();
  }

  async function loadFaults(force) {
    if (S.loading) return;
    const now = Date.now();
    if (!force && now - S.lastLoadTs < 8000) return;
    S.loading = true;
    try {
      const histUrl = "/api/faults/history?" + historyQuery();
      const aggUrl = "/api/faults/history?view=miners&days=30&status=all&page_size=100&page=1";
      const openUrl = "/api/faults/history?status=open&all=1&page_size=100&page=1&view=events";
      const results = await Promise.all([
        api("/api/faults"),
        api("/api/faults/history/stats?days=30"),
        api(histUrl),
        api(aggUrl),
        api(openUrl)
      ]);
      if (results[0] && results[0].ok) S.overview = results[0].overview || null;
      if (results[1] && results[1].ok) S.stats = results[1].stats || null;
      if (results[2] && results[2].ok) S.history = results[2].history || null;
      S.minerAgg = new Map();
      if (results[3] && results[3].ok && results[3].history && Array.isArray(results[3].history.miners)) {
        results[3].history.miners.forEach(a => S.minerAgg.set(keyOf(a.agent_id, a.miner_ip), a));
      }
      S.openEvents = new Map();
      if (results[4] && results[4].ok && results[4].history && Array.isArray(results[4].history.events)) {
        results[4].history.events.forEach(ev => {
          if (ev.status !== "open") return;
          S.openEvents.set(keyOf(ev.agent_id, ev.miner_ip) + "|" + (ev.fault_key || ""), ev);
          if (!S.openEvents.has(keyOf(ev.agent_id, ev.miner_ip))) S.openEvents.set(keyOf(ev.agent_id, ev.miner_ip), ev);
        });
      }
      S.lastLoadTs = Date.now();
      renderAll();
    } catch (e) {
      toast((e && e.message) || "加载故障监测数据失败", true);
    } finally {
      S.loading = false;
    }
  }

  async function reloadHistory() {
    try {
      const url = "/api/faults/history?" + historyQuery();
      const d = await api(url);
      if (!d.ok) { toast(d.error || "加载历史故障失败", true); return; }
      S.history = d.history || null;
      renderHistory();
    } catch (e) {
      toast((e && e.message) || "加载历史故障失败", true);
    }
  }

  async function reloadStats() {
    try {
      const d = await api("/api/faults/history/stats?days=30");
      if (d.ok) { S.stats = d.stats || null; renderStats(); }
    } catch (e) {}
  }

  /* ---------------- Render: header / KPI / overview ---------------- */

  function renderAll() {
    renderHeader();
    renderKpi();
    renderFaultsOutcomes((S.overview && Array.isArray(S.overview.outcomes)) ? S.overview.outcomes : []);
    renderCurrent();
    renderStats();
    renderHistory();
  }

  function renderHeader() {
    const ov = S.overview;
    const sum = (ov && ov.summary) || {};
    $id("fhUpdated").textContent = ov && ov.last_ingest_ts ? "最近接收 " + fmtStamp(ov.last_ingest_ts, "-") : "尚未接收";
    $id("fhAgents").textContent = String(sum.agents || 0);
    $id("fhMiners").textContent = String(sum.miners || 0);
    $id("fhFaultMiners").textContent = String(sum.fault_miners || 0);
    $id("fhSeverity").textContent = `严重 ${sum.error_miners || 0} · 警告 ${sum.warn_miners || 0} · 提示 ${sum.info_miners || 0}`;
    const healthy = Number(sum.healthy_miners || 0);
    $id("fhHealthy").textContent = "未见异常 " + String(healthy);
    $id("afcKpiAgentsTotal").textContent = String(sum.agents || 0);
    $id("afcKpiAgentsNote").textContent = `${healthy} 台未见异常 · ${sum.stale_agents || 0} 台代理上报过期 · ${sum.stale_miners || 0} 台历史/离线`;
    const faultCount = Number(sum.fault_miners || 0);
    const totalMiners = Number(sum.miners || 0);
    const hidden = Math.max(0, totalMiners - faultCount);
    $id("afcKpiCurrentNote").textContent = `本页默认只列 ${faultCount} 台活跃故障，其余 ${hidden} 台已自动隐藏`;
    $id("afcSegCurrentCnt").textContent = String(faultCount);
    const hubState = $id("afcHubState");
    if (hubState) {
      hubState.className = "afc-pill " + (ov && ov.last_ingest_ts ? "afc-pill-on" : "afc-pill-red");
      hubState.innerHTML = `<span class="afc-dot"></span>${ov && ov.last_ingest_ts ? "汇聚正常" : "尚未接收"}`;
    }
    const outcomeEl = $id("fhOutcomeCount");
    if (outcomeEl) outcomeEl.textContent = "共 " + String(sum.outcomes || 0) + " 条";
  }

  function renderKpi() {
    const st = S.stats || {};
    $id("afcKpiEvents30").textContent = String(st.total_events || 0);
    $id("afcKpiEventsSplit").textContent = `已恢复 ${st.recovered_events || 0} · 进行中 ${st.open_events || 0}`;
    $id("afcKpiRepeatNote").textContent = `高频复发矿机 ${st.high_frequency_miners || 0} 台（近30天 ≥ 3 次）`;
    $id("afcKpiManual30").textContent = String(st.total_manual || 0);
    $id("afcKpiManualSplit").textContent = `已确认 ${st.manual_confirmed || 0} · 误报 ${st.false_positive || 0}`;
    $id("afcSegHistoryCnt").textContent = String(st.total_events || 0);
    // site filter options
    const sel = $id("faultsSiteSel");
    if (sel) {
      const cur = sel.value;
      const sites = [];
      const seen = {};
      const miners = (S.overview && Array.isArray(S.overview.miners)) ? S.overview.miners : [];
      miners.forEach(m => {
        const sid = m.site_id || "";
        if (!seen[sid]) { seen[sid] = true; sites.push(sid); }
      });
      sel.innerHTML = `<option value="">全部站点</option>` + sites.map(s => `<option value="${esc(s)}">${esc(s || "未设置站点")}</option>`).join("");
      if (seen[cur]) sel.value = cur;
    }
  }

  function renderFaultsOutcomes(outcomes) {
    const el = $id("faultsOutcomes");
    if (!el) return;
    if (!outcomes.length) {
      el.className = "stat-label";
      el.textContent = "暂无现场原因回填。";
      return;
    }
    el.className = "";
    el.innerHTML = `<div class="afc-table-wrap"><table class="afc-table"><thead><tr><th>记录时间</th><th>站点 / 代理</th><th>矿机 IP / 型号</th><th>当时主要线索</th><th>现场确认实际原因</th></tr></thead><tbody>${outcomes.map(o => `<tr><td class="nums">${esc(fmtStamp(o.recorded_at_ts, "-"))}</td><td><div>${o.site_id ? esc(o.site_id) + " / " : ""}<span class="afc-mono">${esc(o.agent_id || "-")}</span></div></td><td><div class="afc-mono">${esc(o.miner_ip || "-")}</div><div class="afc-subline">${esc([o.miner_brand, o.miner_model].filter(Boolean).join(" · ") || "-")}</div></td><td>${esc(o.primary_code || "-")}<div class="afc-subline">${esc(catLabel(o.primary_category))}</div></td><td><b>${esc(FAULT_ACTUAL_LABELS[o.actual_category] || o.actual_category || "-")}</b></td></tr>`).join("")}</tbody></table></div>`;
  }

  /* ---------------- Current faults view ---------------- */

  function activeMiners() {
    const miners = (S.overview && Array.isArray(S.overview.miners)) ? S.overview.miners : [];
    return miners.filter(m => !m.stale && Number(m.finding_count || 0) > 0);
  }

  function currentFilteredRows() {
    const q = String(S.filters.q || "").trim().toLowerCase();
    return activeMiners().filter(m => {
      const p = m.primary_fault || {};
      if (S.filters.severity && String(p.severity || "") !== S.filters.severity) return false;
      if (S.filters.site && String(m.site_id || "") !== S.filters.site) return false;
      if (!q) return true;
      const hay = [m.site_id, m.agent_id, m.ip, m.mac, m.brand, m.model, m.firmware, m.status, p.code, p.rule_id, p.title, p.category, p.raw_code].join(" ").toLowerCase();
      return hay.includes(q);
    });
  }

  function openEventFor(m) {
    const p = m.primary_fault || {};
    const k = keyOf(m.agent_id, m.ip);
    const byKey = S.openEvents.get(k + "|" + (p.rule_id && p.code ? (p.rule_id + "|" + p.code) : (p.code || "")));
    return byKey || S.openEvents.get(k) || null;
  }

  function renderCurrent() {
    const tbody = $id("faultsTbody");
    const empty = $id("faultsEmpty");
    if (!tbody) return;
    const sum = (S.overview && S.overview.summary) || {};
    const active = activeMiners();
    const rows = currentFilteredRows();
    const hidden = Math.max(0, Number(sum.miners || 0) - active.length);
    const foot = $id("afcCurrentFoot");
    if (foot) {
      foot.textContent = active.length
        ? `当前仅列出 ${active.length} 台存在活跃故障的矿机（其余 ${hidden} 台正常/历史矿机已自动隐藏；若需查看已恢复机器的过往故障，请切换上方「历史故障与人工记录」）`
        : `当前没有活跃故障矿机（已隐藏 ${hidden} 台正常/历史矿机）。`;
    }
    if (!rows.length) {
      tbody.innerHTML = "";
      if (empty) {
        empty.classList.remove("hidden");
        empty.textContent = active.length
          ? "当前筛选条件没有匹配的故障矿机。"
          : ((S.overview && S.overview.last_ingest_ts) ? "当前没有活跃故障矿机，所有已上报矿机均未见异常或已进入历史。" : "暂无客户端故障摘要。请确认客户端已启用 Mux 与故障摘要上报；点击刷新可重新查询服务端汇聚。");
      }
      return;
    }
    if (empty) empty.classList.add("hidden");
    let html = "";
    rows.forEach((m, i) => {
      const k = keyOf(m.agent_id, m.ip);
      const p = m.primary_fault || null;
      const sev = p ? p.severity : "info";
      const ev = openEventFor(m);
      const agg = S.minerAgg.get(k) || null;
      const exp = S.expanded.get(k);
      const open = !!exp;
      const openedTs = ev ? ev.opened_at_ts : 0;
      const dur = openedTs > 0 ? durText(Date.now() - openedTs) : "当前活跃";
      const raw = p && p.raw_code ? `<span class="afc-rawcode">${esc(p.raw_code)}</span>` : "";
      const clueTitle = p ? (p.title || p.code || "故障线索") : "故障线索";
      const subParts = [
        p ? confLabel(p.confidence) : "",
        p ? catLabel(p.category) : "",
        ev && ev.raw_code && p && ev.raw_code !== p.raw_code ? "原始码 " + ev.raw_code : "",
        "线索 " + Number(m.finding_count || 0) + " 条"
      ].filter(Boolean);
      const histTags = [];
      const evCount = agg ? Number(agg.event_count || 0) : (ev ? 1 : 0);
      if (evCount >= 3) histTags.push(`<span class="afc-tag afc-tag-repeat">近30天 ${evCount} 次 · 复发</span>`);
      else if (evCount > 0) histTags.push(`<span class="afc-tag afc-tag-pending">历史 ${evCount} 次</span>`);
      if (agg && agg.primary_manual_category) histTags.push(`<span class="afc-tag afc-tag-actual">上次实证：${esc(actualLabel(agg.primary_manual_category))}</span>`);
      const lastNote = agg && agg.latest_manual_summary
        ? agg.latest_manual_summary
        : ((agg && agg.latest_disposition) ? ("最近处置：" + (AUC_DISP_LABELS[agg.latest_disposition] || "已回填")) : "暂无历史人工故障记录");
      const site = m.site_id || "";
      html += `<tr class="afc-row afc-row-${esc(sev)}${open ? " afc-row-open" : ""}" data-afc-row="${esc(k)}" data-afc-idx="${i}">
        <td><div class="afc-miner-cell"><span class="afc-expand${open ? " open" : ""}">${open ? "▾" : "▸"}</span><div class="afc-min-w"><div class="afc-ip">${esc(m.ip || "-")}</div><div class="afc-subline">${esc(m.brand || "未知品牌")}${m.model ? " · " + esc(m.model) : ""}${m.mac ? " · " + esc(m.mac) : ""}</div></div></div></td>
        <td><div class="afc-strong">${esc(site || "未设置站点")}</div><div class="afc-subline afc-mono">${esc(m.agent_id || "-")}</div></td>
        <td><span class="afc-badge ${sevCls(sev)}"><span class="afc-bd"></span>${esc(sevLabel(sev))}</span><div class="afc-dur${sev === "error" ? " hot" : ""}">持续 ${esc(dur)}</div></td>
        <td><div class="afc-clue-title">${esc(clueTitle)} ${raw}</div><div class="afc-subline">${esc(subParts.join(" · "))}</div></td>
        <td><div class="afc-hist-summary">${histTags.join("") || '<span class="afc-tag afc-tag-pending">暂无历史事件</span>'}</div><div class="afc-subline">${esc(String(lastNote || ""))}</div></td>
        <td><div class="afc-mono afc-strong">${esc(fmtClock(m.observed_at_ts || m.last_success_ts, "-"))}</div><div class="afc-subline">接收 ${esc(fmtClock(m.received_at_ts, "-"))}</div></td>
        <td><div class="afc-actions"><button type="button" class="btn-sm afc-btn-soft-blue" data-afc-act="toggle">${open ? "收起档案" : "历史档案" + (evCount ? " (" + evCount + ")" : "")}</button><button type="button" class="btn-sm btn-soft" data-afc-act="manual">＋ 记实际故障</button></div></td>
      </tr>`;
      if (open) {
        html += `<tr class="afc-expand-row"><td colspan="7">${renderExpanded(m, k, exp)}</td></tr>`;
      }
    });
    tbody.innerHTML = html;
    // Load expanded details if needed.
    S.expanded.forEach((exp, k) => {
      if (exp && exp.pending) loadMinerDetail(k);
    });
  }

  function renderExpanded(m, k, exp) {
    const facts = [];
    const detRep = exp.detail && exp.detail.report ? exp.detail.report : null;
    if (detRep && Array.isArray(detRep.facts)) {
      detRep.facts.slice(0, 8).forEach(f => facts.push(`<span class="afc-fact-chip"><span>${esc(f.label || "")}</span><b>${esc(f.value || "")}</b></span>`));
    }
    const events = exp.events || [];
    const standalone = exp.standalone || [];
    let timeline = "";
    if (exp.loading) {
      timeline = `<div class="afc-muted afc-pad">正在加载单机历史档案…</div>`;
    } else if (exp.error) {
      timeline = `<div class="afc-muted afc-pad">${esc(exp.error)}</div>`;
    } else {
      events.forEach(ev => { timeline += renderTimelineItem(ev); });
      standalone.forEach(rec => { timeline += renderStandaloneTimeline(rec); });
      if (!timeline) timeline = `<div class="afc-muted afc-pad">该矿机近 90 天暂无归档故障事件。当前线索与人工记录将在下一次快照/登记后出现在这里。</div>`;
    }
    const recent = [];
    events.forEach(ev => {
      (ev.manuals || []).forEach(mn => recent.push({ ts: mn.created_at_ts, html: `<div class="afc-mini-manual"><b>${esc(actualLabel(mn.actual_category))}</b>${mn.component ? " · " + esc(mn.component) : ""} · ${esc(AUC_DISP_LABELS[mn.disposition] || mn.disposition || "")}<div class="afc-subline">${esc(mn.symptom_note || "")}</div><div class="afc-subline">${esc(mn.operator || "-")} · ${esc(fmtStamp(mn.created_at_ts, "-"))}${mn.source === "client" ? " · 客户端回填" : " · 服务端登记"}</div></div>` }));
      (ev.outcomes || []).forEach(o => recent.push({ ts: o.recorded_at_ts, html: `<div class="afc-mini-manual"><b>客户端回填：${esc(actualLabel(o.actual_category))}</b><div class="afc-subline">${esc(fmtStamp(o.recorded_at_ts, "-"))} · 当时线索 ${esc(o.primary_code || "-")}</div></div>` }));
    });
    standalone.forEach(rec => recent.push({ ts: rec.created_at_ts, html: `<div class="afc-mini-manual"><b>独立巡检：${esc(actualLabel(rec.actual_category))}</b>${rec.component ? " · " + esc(rec.component) : ""}<div class="afc-subline">${esc(rec.symptom_note || "")}</div><div class="afc-subline">${esc(rec.operator || "-")} · ${esc(fmtStamp(rec.created_at_ts, "-"))}</div></div>` }));
    recent.sort((a, b) => Number(b.ts || 0) - Number(a.ts || 0));
    const recentHtml = recent.length ? recent.slice(0, 4).map(x => x.html).join("") : `<div class="afc-muted">暂无人工确认记录</div>`;
    const activeEv = openEventFor(m);
    const activeEvId = activeEv ? activeEv.id : "";
    return `<div class="afc-diag-grid">
      <div class="afc-diag-box">
        <div class="afc-diag-head"><div class="afc-diag-title">单机故障档案 · <span class="afc-mono">${esc(m.ip || "-")}</span></div><div class="afc-muted afc-mono">${esc(m.model || "")}${m.mac ? " · MAC " + esc(m.mac) : ""}</div></div>
        <div class="afc-diag-body">
          <div class="afc-facts-strip">${facts.join("") || '<span class="afc-muted">展开后读取当前遥测事实</span>'}</div>
          <div class="afc-timeline">${timeline}</div>
        </div>
      </div>
      <div class="afc-diag-box">
        <div class="afc-diag-head"><div class="afc-diag-title">最近人工确认</div><button type="button" class="btn-sm btn-soft" data-afc-act="manual" data-afc-event-id="${esc(activeEvId)}" data-afc-ip="${esc(m.ip || "")}" data-afc-mode="current">＋ 登记实际故障</button></div>
        <div class="afc-diag-body">${recentHtml}</div>
      </div>
    </div>`;
  }

  function renderTimelineItem(ev) {
    const open = ev.status === "open";
    const sev = ev.severity || "warn";
    const dot = open ? "red" : (sev === "error" ? "amber" : "green");
    const manuals = Array.isArray(ev.manuals) ? ev.manuals : [];
    const outcomes = Array.isArray(ev.outcomes) ? ev.outcomes : [];
    let manualHtml = "";
    if (manuals.length) {
      manuals.forEach(mn => {
        registerManual(mn);
        const rev = Number(mn.revision || 0) > 1 ? ` · 第 ${Number(mn.revision)} 版${mn.updated_by ? "（" + esc(mn.updated_by) + " 修改）" : ""}` : "";
        manualHtml += `<div class="afc-tl-manual${mn.disposition === "false_positive" ? " falsepos" : ""}"><div><b>人工实际故障：${esc(catLabel(mn.actual_category))} / ${esc(actualLabel(mn.actual_category))}</b>${mn.component ? " · 部件：<span class=\"afc-mono\">" + esc(mn.component) + "</span>" : ""}${mn.symptom_note ? " · " + esc(mn.symptom_note) : ""}<div class="afc-subline">结果：${esc(AUC_DISP_LABELS[mn.disposition] || mn.disposition || "-")} · ${mn.source === "client" ? "客户端回填" : "服务端登记"}${mn.operator ? "（" + esc(mn.operator) + "）" : ""} · ${esc(fmtStamp(mn.created_at_ts, "-"))}${rev}</div></div><span class="afc-row-gap"><button type="button" class="btn-sm" data-afc-act="edit-manual" data-afc-manual-id="${esc(mn.id || "")}">编辑/补录</button><span class="afc-badge ${mn.disposition === "false_positive" ? "afc-badge-purple" : "afc-badge-ok"}">${esc(AUC_DISP_LABELS[mn.disposition] || "-")}</span></span></div>`;
      });
    }
    outcomes.forEach(o => {
      manualHtml += `<div class="afc-tl-manual"><div><b>人工实际故障（客户端回填）：${esc(actualLabel(o.actual_category))}</b><div class="afc-subline">当时主要线索 ${esc(o.primary_code || "-")} · ${esc(fmtStamp(o.recorded_at_ts, "-"))}</div></div><span class="afc-badge afc-badge-ok">已回填</span></div>`;
    });
    if (!manualHtml && open) {
      manualHtml = `<div class="afc-tl-pending"><span>⚠ 本次故障尚未登记现场实际原因</span><button type="button" class="btn-sm afc-btn-soft-green" data-afc-act="manual" data-afc-event-id="${esc(ev.id || "")}" data-afc-ip="${esc(ev.miner_ip || "")}" data-afc-mode="current">登记实际故障</button></div>`;
    } else if (!manualHtml && !open) {
      manualHtml = `<div class="afc-tl-pending"><span>本次事件尚未人工登记实际原因</span><button type="button" class="btn-sm afc-btn-soft-green" data-afc-act="manual" data-afc-event-id="${esc(ev.id || "")}" data-afc-ip="${esc(ev.miner_ip || "")}" data-afc-mode="history">补录实际故障</button></div>`;
    }
    const raw = ev.raw_code ? `<span class="afc-rawcode">${esc(ev.raw_code)}</span>` : `<span class="afc-rawcode afc-blue">${esc(ev.code || "-")}</span>`;
    const autoLine = [ev.summary || "", ev.summary ? "" : (Array.isArray(ev.clues) && ev.clues.length ? ev.clues.map(c => `${c.field || ""}=${c.value || ""}`).join("，") : "")].filter(Boolean).join(" ");
    return `<div class="afc-tl-item${open ? " active" : ""}"><span class="afc-tl-dot ${dot}"></span>
      <div class="afc-tl-top"><div class="afc-tl-title"><span class="afc-badge ${open ? sevCls(sev) : "afc-badge-ok"}">${open ? "进行中" : "已恢复"}</span><span>${esc(ev.title || ev.code || "故障")}</span>${raw}</div><span class="afc-tl-time">${esc(fmtStamp(ev.opened_at_ts, "-"))} ~ ${open ? "进行中" : esc(fmtStamp(ev.recovered_at_ts, "-"))} (${esc(durText(eventDurMs(ev)))})</span></div>
      <div class="afc-tl-auto">系统线索：${esc(autoLine || "无附加摘要")} · ${esc(confLabel(ev.confidence))} · ${esc(catLabel(ev.category))}${ev.origin === "client" ? " · 客户端事件" : ""}</div>
      ${manualHtml}</div>`;
  }

  function renderStandaloneTimeline(rec) {
    registerManual(rec);
    const rev = Number(rec.revision || 0) > 1 ? ` · 第 ${Number(rec.revision)} 版${rec.updated_by ? "（" + esc(rec.updated_by) + " 修改）" : ""}` : "";
    return `<div class="afc-tl-item"><span class="afc-tl-dot"></span><div class="afc-tl-top"><div class="afc-tl-title"><span class="afc-badge afc-badge-purple">独立巡检</span><span>${esc(actualLabel(rec.actual_category))}</span></div><span class="afc-row-gap"><span class="afc-tl-time">${esc(fmtStamp(rec.created_at_ts, "-"))}</span><button type="button" class="btn-sm" data-afc-act="edit-manual" data-afc-manual-id="${esc(rec.id || "")}">编辑/补录</button></span></div><div class="afc-tl-auto">${rec.component ? "部件：" + esc(rec.component) + " · " : ""}${esc(rec.symptom_note || "人工巡检登记")}</div><div class="afc-subline">${esc(AUC_DISP_LABELS[rec.disposition] || rec.disposition || "")} · ${esc(rec.operator || "-")} · 服务端登记${rev}</div></div>`;
  }

  async function loadMinerDetail(k) {
    const exp = S.expanded.get(k);
    if (!exp || !exp.pending) return;
    const m = exp.miner;
    exp.pending = false;
    exp.loading = true;
    renderCurrent();
    try {
      const qs = new URLSearchParams({ agent_id: m.agent_id || "", ip: m.ip || "", days: "90", status: "all", page_size: "50", page: "1", view: "events" });
      const detailQs = new URLSearchParams({ agent_id: m.agent_id || "", ip: m.ip || "" });
      const [histRes, detRes] = await Promise.all([
        api("/api/faults/history?" + qs.toString()),
        api("/api/faults/detail?" + detailQs.toString()).catch(() => null)
      ]);
      exp.loading = false;
      if (histRes && histRes.ok && histRes.history) {
        exp.events = Array.isArray(histRes.history.events) ? histRes.history.events.map(copyEvent) : [];
        exp.standalone = Array.isArray(histRes.history.standalone_manuals) ? histRes.history.standalone_manuals : [];
      } else {
        exp.events = [];
        exp.standalone = [];
        exp.error = (histRes && histRes.error) || "读取单机历史失败";
      }
      exp.detail = (detRes && detRes.ok) ? detRes.detail : null;
      renderCurrent();
    } catch (e) {
      exp.loading = false;
      exp.error = "请求网络或会话异常，请稍后重试";
      renderCurrent();
    }
  }

  function toggleExpand(m, k) {
    if (S.expanded.has(k)) {
      S.expanded.delete(k);
      renderCurrent();
      return;
    }
    // Keep only one expanded row on narrow screens to avoid excessive vertical growth.
    if (window.matchMedia && window.matchMedia("(max-width: 768px)").matches) S.expanded.clear();
    S.expanded.set(k, { pending: true, loading: false, miner: { agent_id: m.agent_id, ip: m.ip }, events: [], standalone: [], detail: null, error: "" });
    renderCurrent();
  }

  /* ---------------- History stats / repeat / distribution ---------------- */

  function renderStats() {
    const st = S.stats || {};
    const repeatEl = $id("afcRepeatList");
    if (repeatEl) {
      const list = Array.isArray(st.repeat_miners) ? st.repeat_miners : [];
      if (!list.length) {
        repeatEl.innerHTML = `<div class="afc-muted afc-pad">近 30 天暂无复发矿机（同一矿机 ≥ 2 次故障会出现在这里）。</div>`;
      } else {
        const maxN = Math.max.apply(null, list.map(x => Number(x.event_count || 0)).concat([1]));
        repeatEl.innerHTML = list.slice(0, 6).map(r => {
          const pct = Math.max(8, Math.round(Number(r.event_count || 0) * 100 / maxN));
          const badge = r.current_fault
            ? `<span class="afc-badge afc-badge-error">当前故障中</span>`
            : (r.open_count > 0 ? `<span class="afc-badge afc-badge-warn">当前警告</span>` : `<span class="afc-badge afc-badge-ok">当前正常</span>`);
          const main = r.primary_manual_category ? `<span class="afc-tag afc-tag-actual">主因：${esc(actualLabel(r.primary_manual_category))}</span>` : `<span class="afc-tag afc-tag-pending">待人工确认</span>`;
          return `<button type="button" class="afc-rank-row" data-afc-repeat-ip="${esc(r.miner_ip || "")}">
            <span class="afc-rank-who"><span class="afc-mono afc-strong">${esc(r.miner_ip || "-")}</span><span class="afc-subline">${esc([r.model, r.site_id].filter(Boolean).join(" · ") || "-")}</span></span>
            <span class="afc-rank-bar-wrap"><span class="afc-rank-bar"><i style="width:${pct}%"></i></span><b class="afc-mono nums">${Number(r.event_count || 0)} 次</b></span>
            ${main}${badge}</button>`;
        }).join("");
      }
    }
    const distTitle = $id("afcDistTitle");
    if (distTitle) distTitle.textContent = `人工确诊实际故障分布（近 30 天 · 共 ${st.manual_confirmed || 0} 条已确认）`;
    const distEl = $id("afcDistGrid");
    if (distEl) {
      const dist = Array.isArray(st.category_distribution) ? st.category_distribution : [];
      const colors = ["linear-gradient(90deg,var(--blue),var(--cyan))", "linear-gradient(90deg,var(--amber),var(--red))", "linear-gradient(90deg,var(--red),var(--amber))", "linear-gradient(90deg,var(--green),var(--cyan))", "linear-gradient(90deg,var(--blue),var(--green))"];
      const maxC = Math.max.apply(null, dist.map(x => Number(x.count || 0)).concat([1]));
      let html = dist.map((d, i) => {
        const w = Math.max(6, Math.round(Number(d.count || 0) * 100 / maxC));
        return `<div class="afc-dist-item"><div class="afc-dist-top"><span>${esc(actualLabel(d.category))}</span><b>${Number(d.count || 0)} 条 · ${Number(d.percent || 0).toFixed(1)}%</b></div><div class="afc-dist-bar"><i style="width:${w}%;background:${colors[i % colors.length]}"></i></div></div>`;
      }).join("");
      if (Number(st.false_positive || 0) > 0) {
        html += `<div class="afc-dist-item"><div class="afc-dist-top"><span>系统规则误报（已标记）</span><b>${Number(st.false_positive)} 条</b></div><div class="afc-dist-bar"><i style="width:30%;background:var(--blue)"></i></div></div>`;
      }
      if (!html) html = `<div class="afc-muted afc-pad">近 30 天暂无人工确诊记录，可在当前故障或历史事件中登记实际故障。</div>`;
      distEl.innerHTML = html;
    }
    const extra = $id("afcDistExtra");
    if (extra) {
      extra.textContent = `待人工补录事件 ${st.unconfirmed_events || 0} 条 · 记录来源：服务端登记 ${st.manual_records || 0} 条 / 客户端回填 ${st.outcome_records || 0} 条`;
    }
  }

  /* ---------------- History list ---------------- */

  function renderHistory() {
    const showHistory = S.view === "history";
    $id("afcCurrentView").classList.toggle("hidden", showHistory);
    $id("afcHistoryView").classList.toggle("hidden", !showHistory);
    $id("afcCurrentToolbar").classList.toggle("hidden", showHistory);
    $id("afcHistoryToolbar").classList.toggle("hidden", !showHistory);
    $id("afcSegCurrent").classList.toggle("active", !showHistory);
    $id("afcSegHistory").classList.toggle("active", showHistory);
    document.querySelectorAll("[data-afc-histview]").forEach(btn => {
      btn.classList.toggle("active", btn.getAttribute("data-afc-histview") === S.histView);
    });
    if (!showHistory) return;
    const hist = S.history || {};
    const thead = $id("afcHistThead");
    const tbody = $id("afcHistTbody");
    const empty = $id("afcHistEmpty");
    const pager = $id("afcHistPager");
    const pageInfo = $id("afcHistPageInfo");
    const prevBtn = $id("afcHistPrevBtn");
    const nextBtn = $id("afcHistNextBtn");
    const foot = $id("afcHistFoot");
    const page = Number(hist.page || 1);
    const totalPages = Number(hist.total_pages || 0);
    pageInfo.textContent = hist.total ? `第 ${page} / ${Math.max(1, totalPages)} 页 · 共 ${hist.total} ${S.histView === "miners" ? "台矿机" : "条事件"}` : "暂无记录";
    prevBtn.disabled = page <= 1;
    nextBtn.disabled = totalPages <= 0 || page >= totalPages;
    pager.classList.toggle("hidden", !hist.total);
    if (S.histView === "miners") {
      thead.innerHTML = `<tr><th>矿机 IP / 型号</th><th>站点 / 代理</th><th>30 天窗口事件数</th><th>当前状态</th><th>人工确诊</th><th>主因分类</th><th>最近故障</th><th style="text-align:right">操作</th></tr>`;
      const miners = Array.isArray(hist.miners) ? hist.miners : [];
      if (!miners.length) {
        tbody.innerHTML = "";
        empty.classList.remove("hidden");
        empty.textContent = "当前筛选条件下暂无历史故障矿机。";
      } else {
        empty.classList.add("hidden");
        tbody.innerHTML = miners.map(a => {
          const confirmed = Number(a.manual_count || 0) + Number(a.outcome_count || 0);
          const statusBadge = a.current_fault ? `<span class="afc-badge afc-badge-error"><span class="afc-bd"></span>当前故障中</span>` : `<span class="afc-badge afc-badge-ok">当前正常</span>`;
          return `<tr class="afc-row${a.current_fault ? " afc-row-error" : ""}">
            <td><div class="afc-ip">${esc(a.miner_ip || "-")}</div><div class="afc-subline">${esc([a.brand, a.model].filter(Boolean).join(" · ") || "-")}</div></td>
            <td><div class="afc-strong">${esc(a.site_id || "-")}</div><div class="afc-subline afc-mono">${esc(a.agent_id || "-")}</div></td>
            <td><b class="nums">${Number(a.event_count || 0)}</b> 次<div class="afc-subline nums">进行中 ${Number(a.open_count || 0)} · 已恢复 ${Number(a.recovered_count || 0)}</div></td>
            <td>${statusBadge}${a.false_positive_count ? `<div class="afc-subline">含误报 ${Number(a.false_positive_count)} 次</div>` : ""}</td>
            <td>${confirmed ? `<b class="nums">${confirmed}</b> 条` : '<span class="afc-tag afc-tag-pending">未登记</span>'}</td>
            <td>${a.primary_manual_category ? `<span class="afc-tag afc-tag-actual">${esc(actualLabel(a.primary_manual_category))}</span>` : '<span class="afc-muted">-</span>'}</td>
            <td><div class="nums">${esc(fmtStamp(a.last_opened_at_ts, "-"))}</div><div class="afc-subline">${esc(a.latest_title || a.latest_code || "")}</div></td>
            <td><div class="afc-actions"><button type="button" class="btn-sm afc-btn-soft-blue" data-afc-show-miner="${esc(a.miner_ip || "")}">查看事件</button><button type="button" class="btn-sm btn-soft" data-afc-act="manual" data-afc-ip="${esc(a.miner_ip || "")}" data-afc-mode="standalone">＋ 登记</button></div></td>
          </tr>`;
        }).join("");
      }
      if (foot) foot.textContent = `按矿机聚合当前筛选时间范围内的历史故障事件；点击「查看事件」可回到事件明细并按该矿机过滤。`;
      return;
    }
    thead.innerHTML = `<tr><th>起止时间 / 持续</th><th>矿机 IP / 站点</th><th>事件状态</th><th>系统自动检测线索</th><th>人工记录实际故障 &amp; 维修处置</th><th>记录来源</th><th style="text-align:right">操作</th></tr>`;
    const events = Array.isArray(hist.events) ? hist.events : [];
    const standalone = Array.isArray(hist.standalone_manuals) ? hist.standalone_manuals : [];
    let html = "";
    events.forEach(ev => {
      const open = ev.status === "open";
      const sev = ev.severity || "warn";
      const manuals = Array.isArray(ev.manuals) ? ev.manuals : [];
      const outcomes = Array.isArray(ev.outcomes) ? ev.outcomes : [];
      manuals.forEach(registerManual);
      let manualCell = "";
      if (manuals.length || outcomes.length) {
        const lastM = manuals.length ? manuals[manuals.length - 1] : null;
        const lastO = outcomes.length ? outcomes[outcomes.length - 1] : null;
        if (lastM) {
          const rev = Number(lastM.revision || 0) > 1 ? ` · 第 ${Number(lastM.revision)} 版${lastM.updated_by ? "（" + esc(lastM.updated_by) + " 修改）" : ""}` : "";
          manualCell = `<div class="afc-manual-line"><span class="afc-tag ${lastM.disposition === "false_positive" ? "afc-tag-repeat" : "afc-tag-actual"}">${esc(catLabel(lastM.actual_category))}</span><b>${esc(lastM.component || actualLabel(lastM.actual_category))}</b><span class="afc-badge ${lastM.disposition === "false_positive" ? "afc-badge-purple" : "afc-badge-ok"}">${esc(AUC_DISP_LABELS[lastM.disposition] || "-")}</span></div><div class="afc-subline">${esc(lastM.symptom_note || "无备注")}</div><div class="afc-subline">${manuals.length > 1 ? "共 " + manuals.length + " 条人工记录 · " : ""}${esc(lastM.operator || "-")} · ${esc(fmtStamp(lastM.created_at_ts, "-"))}${rev}</div>`;
        } else if (lastO) {
          manualCell = `<div class="afc-manual-line"><span class="afc-tag afc-tag-actual">${esc(actualLabel(lastO.actual_category))}</span><b>客户端回填实际原因</b></div><div class="afc-subline">${esc(fmtStamp(lastO.recorded_at_ts, "-"))} · 当时线索 ${esc(lastO.primary_code || "-")}</div>`;
        }
      } else {
        manualCell = `<span class="afc-tag afc-tag-pending">待人工登记实际原因</span><div class="afc-subline">该机当前窗口内第 ${Number(ev.recurrence_count || 0)} 次告警</div>`;
      }
      let source = "系统自动";
      let sourceTime = fmtStamp(ev.opened_at_ts, "-");
      if (manuals.length) {
        const lastM = manuals[manuals.length - 1];
        source = lastM.source === "client" ? "客户端回填" : "服务端登记";
        sourceTime = fmtStamp(lastM.created_at_ts, "-");
      } else if (outcomes.length) {
        source = "客户端回填";
        sourceTime = fmtStamp(outcomes[outcomes.length - 1].recorded_at_ts, "-");
      }
      const latestManualId = manuals.length ? (manuals[manuals.length - 1].id || "") : "";
      const actBtn = latestManualId
        ? `<button type="button" class="btn-sm" data-afc-act="edit-manual" data-afc-manual-id="${esc(latestManualId)}">编辑 / 补录</button>`
        : `<button type="button" class="btn-sm btn-soft" data-afc-act="manual" data-afc-event-id="${esc(ev.id || "")}" data-afc-ip="${esc(ev.miner_ip || "")}" data-afc-mode="${open ? "current" : "history"}">登记实际故障</button>`;
      const raw = ev.raw_code ? `<span class="afc-rawcode">${esc(ev.raw_code)}</span>` : `<span class="afc-rawcode afc-blue">${esc(ev.code || "-")}</span>`;
      html += `<tr class="afc-row afc-row-${esc(sev)}">
        <td><div class="afc-mono afc-strong">${esc(fmtStamp(ev.opened_at_ts, "-"))}</div><div class="afc-dur${open && sev === "error" ? " hot" : ""}">${open ? "进行中" : "已恢复"} · ${esc(durText(eventDurMs(ev)))}</div></td>
        <td><div class="afc-ip">${esc(ev.miner_ip || "-")}</div><div class="afc-subline">${esc([ev.model, ev.site_id].filter(Boolean).join(" · ") || "-")}</div></td>
        <td><span class="afc-badge ${open ? sevCls(sev) : "afc-badge-ok"}"><span class="afc-bd"></span>${open ? "进行中" : "已恢复"}</span><div class="afc-subline">${esc(ev.origin === "client" ? "客户端事件" : "服务端归档")}</div></td>
        <td><div class="afc-clue-title">${esc(ev.title || ev.code || "故障线索")} ${raw}</div><div class="afc-subline">${esc(confLabel(ev.confidence))} · ${esc(catLabel(ev.category))}${Number(ev.finding_count || 0) > 1 ? " · 线索 " + Number(ev.finding_count) + " 条" : ""}</div></td>
        <td>${manualCell}</td>
        <td><div>${esc(source)}</div><div class="afc-subline">${esc(sourceTime)}</div></td>
        <td><div class="afc-actions">${actBtn}</div></td>
      </tr>`;
    });
    standalone.forEach(rec => {
      registerManual(rec);
      const disp = AUC_DISP_LABELS[rec.disposition] || rec.disposition || "-";
      const recRev = Number(rec.revision || 0) > 1 ? ` · 第 ${Number(rec.revision)} 版${rec.updated_by ? "（" + esc(rec.updated_by) + " 修改）" : ""}` : "";
      html += `<tr class="afc-row afc-row-open">
        <td><div class="afc-mono afc-strong">${esc(fmtStamp(rec.created_at_ts, "-"))}</div><div class="afc-dur">独立巡检</div></td>
        <td><div class="afc-ip">${esc(rec.miner_ip || "-")}</div><div class="afc-subline">${esc([rec.brand, rec.model, rec.site_id].filter(Boolean).join(" · ") || "-")}</div></td>
        <td><span class="afc-badge afc-badge-purple">人工巡检</span><div class="afc-subline">独立手动录入</div></td>
        <td><span class="afc-muted">无系统自动告警（人工巡检发现）</span><div class="afc-subline">保留至单机故障履历</div></td>
        <td><div class="afc-manual-line"><span class="afc-tag afc-tag-actual">${esc(catLabel(rec.actual_category))}</span><b>${esc(rec.component || actualLabel(rec.actual_category))}</b><span class="afc-badge ${rec.disposition === "false_positive" ? "afc-badge-purple" : "afc-badge-ok"}">${esc(disp)}</span></div><div class="afc-subline">${esc(rec.symptom_note || "无备注")}</div><div class="afc-subline">${esc(rec.operator || "-")} · ${esc(fmtStamp(rec.created_at_ts, "-"))}${recRev}</div></td>
        <td><div>服务端登记</div><div class="afc-subline">${esc(fmtStamp(rec.created_at_ts, "-"))}</div></td>
        <td><div class="afc-actions"><button type="button" class="btn-sm" data-afc-act="edit-manual" data-afc-manual-id="${esc(rec.id || "")}">编辑 / 补录</button></div></td>
      </tr>`;
    });
    if (!html) {
      tbody.innerHTML = "";
      empty.classList.remove("hidden");
      empty.textContent = "当前筛选条件下暂无历史故障或人工记录。";
    } else {
      empty.classList.add("hidden");
      tbody.innerHTML = html;
    }
    if (foot) foot.textContent = `共 ${Number(hist.total || 0)} 条历史故障事件${standalone.length ? " + " + standalone.length + " 条独立巡检记录" : ""}（含已恢复事件、独立巡检手工记录、误报标注）；可点击任意矿机切换筛选查看单机档案。`;
  }

  /* ---------------- Manual record modal ---------------- */

  function renderManualChips() {
    const catRow = $id("afcManualCatRow");
    if (catRow) {
      catRow.innerHTML = AUC_MANUAL_CATS.map(([v, label]) => `<button type="button" class="afc-chip${S.manual.category === v ? " selected" : ""}" data-afc-cat="${esc(v)}">${esc(label)}</button>`).join("");
    }
    const dispRow = $id("afcManualDispRow");
    if (dispRow) {
      dispRow.innerHTML = AUC_DISPOSITIONS.map(([v, label]) => `<button type="button" class="afc-chip${S.manual.disposition === v ? " selected" : ""}" data-afc-disp="${esc(v)}">${esc(label)}</button>`).join("");
    }
    document.querySelectorAll("#afcManualModeRow [data-afc-mode]").forEach(btn => {
      btn.classList.toggle("selected", btn.getAttribute("data-afc-mode") === S.manual.mode);
    });
  }

  function renderManualEventOptions() {
    const wrap = $id("afcManualEventWrap");
    const sel = $id("afcManualEventSel");
    const hint = $id("afcManualEventHint");
    if (!wrap || !sel) return;
    const standalone = S.manual.mode === "standalone";
    wrap.classList.toggle("hidden", standalone);
    if (standalone) { hint.textContent = ""; return; }
    const opts = S.manualEventOptions || [];
    if (!opts.length) {
      sel.innerHTML = `<option value="">该矿机暂无可关联的故障事件</option>`;
      hint.textContent = "请填写正确矿机 IP 或切换为“独立巡检”登记。";
      return;
    }
    sel.innerHTML = opts.map(ev => {
      const state = ev.status === "open" ? "进行中" : "已恢复";
      const label = `[${state}] ${shortLocal(ev.opened_at_ts, "-")} · ${ev.title || ev.code || "故障"} (${ev.code || ""})`;
      return `<option value="${esc(ev.id || "")}">${esc(label)}</option>`;
    }).join("");
    if (S.manual.eventId && opts.some(ev => ev.id === S.manual.eventId)) sel.value = S.manual.eventId;
    else S.manual.eventId = sel.value;
    const chosen = opts.find(ev => ev.id === sel.value);
    hint.textContent = chosen ? `${chosen.miner_ip || ""} · ${chosen.model || ""} · ${catLabel(chosen.category)} · ${sevLabel(chosen.severity)}` : "";
  }

  async function loadManualEventOptions(ip, preferStatus) {
    const targetIp = String(ip || "").trim();
    S.manualEventOptions = [];
    if (!targetIp || S.manual.mode === "standalone") { renderManualEventOptions(); return; }
    try {
      const paramDays = S.manual.mode === "current" ? "30" : "365";
      const qs = new URLSearchParams({ ip: targetIp, days: paramDays, status: "all", view: "events", page: "1", page_size: "50" });
      const d = await api("/api/faults/history?" + qs.toString());
      if (d && d.ok && d.history && Array.isArray(d.history.events)) {
        let list = d.history.events;
        if (S.manual.mode === "current") {
          const open = list.filter(ev => ev.status === "open");
          if (open.length) list = open;
        } else if (preferStatus === "recovered") {
          const rec = list.filter(ev => ev.status === "recovered");
          if (rec.length) list = rec;
        }
        S.manualEventOptions = list;
      }
    } catch (e) {
      S.manualEventOptions = [];
    }
    renderManualEventOptions();
  }

  function openManual(opts) {
    opts = opts || {};
    const editRec = opts.editRecord ? copyManual(opts.editRecord) : null;
    S.manual.editId = editRec ? String(editRec.id || "") : "";
    S.manual.editRecord = editRec;
    const ipInput = $id("afcManualIp");
    const opInput = $id("afcManualOperator");
    const appendNote = $id("afcManualAppendNote");
    if (editRec) {
      S.manual.mode = editRec.mode || "history";
      S.manual.eventId = editRec.event_id || "";
      S.manual.ip = editRec.miner_ip || "";
      S.manual.category = editRec.actual_category || "";
      S.manual.disposition = editRec.disposition || "observing";
      S.manual.operator = "";
      $id("afcManualTitle").textContent = "编辑 / 补录人工记录";
      $id("afcManualSaveBtn").textContent = "保存修改";
      $id("afcManualModeWrap").classList.add("hidden");
      $id("afcManualEventWrap").classList.add("hidden");
      $id("afcManualAppendWrap").classList.remove("hidden");
      appendNote.value = "";
      ipInput.value = S.manual.ip;
      ipInput.readOnly = true;
      $id("afcManualComponent").value = editRec.component || "";
      $id("afcManualNote").value = editRec.symptom_note || "";
      opInput.value = "";
      opInput.placeholder = editRec.operator ? `原记录人 ${editRec.operator}，留空默认当前管理员` : "默认当前管理员账号";
      $id("afcManualEventId").value = S.manual.eventId;
      $id("afcManualMsg").textContent = `正在编辑${editRec.mode === "standalone" ? "独立巡检" : "事件关联"}人工记录（当前第 ${Math.max(1, Number(editRec.revision || 1))} 版）；原记录保留在审计历史中，请勿填写密码/钱包/原始日志`;
      renderManualChips();
      $id("afcManualModal").classList.remove("hidden");
      setTimeout(() => { try { $id("afcManualComponent").focus(); } catch (e) {} }, 30);
      return;
    }
    $id("afcManualTitle").textContent = "手动登记实际故障";
    $id("afcManualSaveBtn").textContent = "保存实际故障";
    $id("afcManualModeWrap").classList.remove("hidden");
    $id("afcManualAppendWrap").classList.add("hidden");
    appendNote.value = "";
    ipInput.readOnly = false;
    opInput.placeholder = "默认当前管理员账号";
    S.manual.mode = opts.mode || "standalone";
    S.manual.eventId = opts.eventId || "";
    S.manual.ip = opts.ip || "";
    S.manual.category = "";
    S.manual.disposition = "observing";
    S.manual.operator = "";
    ipInput.value = "";
    $id("afcManualComponent").value = "";
    $id("afcManualNote").value = "";
    opInput.value = "";
    $id("afcManualMsg").textContent = "保存后自动挂接到该机历史时间线（请勿填写密码/钱包/原始日志）";
    $id("afcManualEventId").value = S.manual.eventId;
    renderManualChips();
    const modal = $id("afcManualModal");
    modal.classList.remove("hidden");
    if (S.manual.mode === "current" || S.manual.mode === "history") {
      if (!S.manual.ip) {
        // Fall back to IP input then event select.
        S.manual.mode = "standalone";
        renderManualChips();
      }
    }
    if (S.manual.ip) {
      $id("afcManualIp").value = S.manual.ip;
      if (S.manual.mode !== "standalone") {
        loadManualEventOptions(S.manual.ip, S.manual.mode === "history" ? "recovered" : "");
      } else {
        renderManualEventOptions();
      }
    } else {
      renderManualEventOptions();
    }
    setTimeout(() => { try { $id("afcManualIp").focus(); } catch (e) {} }, 30);
  }

  function closeManual() {
    $id("afcManualModal").classList.add("hidden");
    S.manual.editId = "";
    S.manual.editRecord = null;
  }

  async function submitManual(ev) {
    if (ev) ev.preventDefault();
    if (S.manualBusy) return;
    const editId = String(S.manual.editId || "");
    const editMode = !!editId;
    const ip = String($id("afcManualIp").value || "").trim();
    const mode = S.manual.mode;
    const eventId = mode === "standalone" ? "" : String($id("afcManualEventSel").value || S.manual.eventId || "").trim();
    const category = S.manual.category;
    const disposition = S.manual.disposition;
    const msg = $id("afcManualMsg");
    if (!editMode) {
      if (!ip) { msg.textContent = "请填写矿机 IP"; return; }
      if (mode !== "standalone" && !eventId) { msg.textContent = "请选择关联故障事件，或切换为独立巡检"; return; }
    }
    if (!category) { msg.textContent = "请选择现场确诊的实际故障分类"; return; }
    if (!disposition) { msg.textContent = "请选择处置结果状态"; return; }
    const component = String($id("afcManualComponent").value || "").trim();
    const note = String($id("afcManualNote").value || "").trim();
    const operator = String($id("afcManualOperator").value || "").trim();
    const appendNote = String($id("afcManualAppendNote").value || "").trim();
    const payload = editMode
      ? { id: editId, actual_category: category, component, symptom_note: note, append_note: appendNote, disposition, operator }
      : { mode, event_id: eventId, miner_ip: ip, actual_category: category, component, symptom_note: note, disposition, operator };
    const endpoint = editMode ? "/api/faults/manual/update" : "/api/faults/manual";
    S.manualBusy = true;
    const btn = $id("afcManualSaveBtn");
    btn.disabled = true;
    msg.textContent = editMode ? "正在保存修改…" : "正在保存…";
    try {
      const d = await api(endpoint, "POST", payload);
      if (!d || !d.ok) { msg.textContent = (d && d.error) || "保存失败"; toast(msg.textContent, true); return; }
      closeManual();
      toast(editMode ? "人工记录已更新（原记录已保留在审计中）" : "实际故障记录已保存并挂接到单机历史");
      S.expanded.clear();
      S.lastLoadTs = 0;
      S.loading = false;
      loadFaults(true);
    } catch (e2) {
      msg.textContent = (e2 && e2.message) || "请求失败，请稍后重试";
      toast(msg.textContent, true);
    } finally {
      S.manualBusy = false;
      btn.disabled = false;
    }
  }

  /* ---------------- Export CSV ---------------- */

  async function exportCsv() {
    try {
      const qs = new URLSearchParams();
      if (S.hist.q) qs.set("q", S.hist.q);
      if (S.hist.days > 0) qs.set("days", String(S.hist.days)); else qs.set("all", "1");
      if (S.hist.status && S.hist.status !== "all") qs.set("status", S.hist.status);
      if (S.hist.manual && S.hist.manual !== "any") qs.set("manual", S.hist.manual);
      if (S.hist.ip) qs.set("ip", S.hist.ip);
      const url = (typeof apiURL === "function" ? apiURL("/api/faults/history.csv?" + qs.toString()) : "/api/faults/history.csv?" + qs.toString());
      const headers = {};
      if (typeof authToken === "string" && authToken) headers.Authorization = "Bearer " + authToken;
      const res = await fetch(url, { headers });
      if (res.status === 401) { if (typeof showLogin === "function") showLogin(); toast("会话已过期", true); return; }
      if (!res.ok) { toast("导出失败（HTTP " + res.status + "）", true); return; }
      const blob = await res.blob();
      const link = document.createElement("a");
      const href = URL.createObjectURL(blob);
      link.href = href;
      link.download = "aerotunnel-fault-history-" + new Date().toISOString().slice(0, 10) + ".csv";
      document.body.appendChild(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(href), 2000);
      toast("已导出故障历史 CSV");
    } catch (e) {
      toast("导出失败，请稍后重试", true);
    }
  }

  /* ---------------- Events ---------------- */

  function bindEvents() {
    document.querySelectorAll("[data-afc-view]").forEach(btn => {
      btn.addEventListener("click", () => {
        S.view = btn.getAttribute("data-afc-view") === "history" ? "history" : "current";
        renderHistory();
      });
    });
    const segCurrent = $id("afcSegCurrent");
    if (segCurrent) segCurrent.addEventListener("click", () => { S.view = "current"; renderHistory(); });
    const segHistory = $id("afcSegHistory");
    if (segHistory) segHistory.addEventListener("click", () => { S.view = "history"; renderHistory(); reloadHistory(); reloadStats(); });
    const filterInput = $id("faultsFilter");
    if (filterInput) filterInput.addEventListener("input", () => { S.filters.q = filterInput.value; renderCurrent(); });
    const sevSel = $id("faultsSeveritySel");
    if (sevSel) sevSel.addEventListener("change", () => { S.filters.severity = sevSel.value; renderCurrent(); });
    const siteSel = $id("faultsSiteSel");
    if (siteSel) siteSel.addEventListener("change", () => { S.filters.site = siteSel.value; renderCurrent(); });
    const refreshBtn = $id("refreshFaultsBtn");
    if (refreshBtn) refreshBtn.addEventListener("click", () => { S.lastLoadTs = 0; loadFaults(true); });
    const histRefresh = $id("afcHistRefreshBtn");
    if (histRefresh) histRefresh.addEventListener("click", () => { S.lastLoadTs = 0; loadFaults(true); });
    const exportBtn = $id("afcExportBtn");
    if (exportBtn) exportBtn.addEventListener("click", exportCsv);
    const topManual = $id("afcManualTopBtn");
    if (topManual) topManual.addEventListener("click", () => openManual({ mode: "standalone" }));

    const tbody = $id("faultsTbody");
    if (tbody) {
      tbody.addEventListener("click", ev => {
        const act = ev.target && ev.target.closest ? ev.target.closest("[data-afc-act]") : null;
        const tr = ev.target && ev.target.closest ? ev.target.closest("tr[data-afc-row]") : null;
        const rows = currentFilteredRows();
        const rowKey = tr ? tr.getAttribute("data-afc-row") : "";
        const rowMiner = rows.find(m => keyOf(m.agent_id, m.ip) === rowKey);
        if (act) {
          const action = act.getAttribute("data-afc-act");
          ev.stopPropagation();
          if (action === "manual") {
            openManual({
              mode: act.getAttribute("data-afc-mode") || "current",
              eventId: act.getAttribute("data-afc-event-id") || "",
              ip: act.getAttribute("data-afc-ip") || (rowMiner ? rowMiner.ip : "")
            });
          } else if (action === "edit-manual") {
            const rec = S.manualById.get(String(act.getAttribute("data-afc-manual-id") || ""));
            if (rec) openManual({ mode: "edit", editRecord: rec });
          } else if (action === "toggle" && rowMiner) {
            toggleExpand(rowMiner, rowKey);
          }
          return;
        }
        if (rowMiner) toggleExpand(rowMiner, rowKey);
      });
    }

    const histSearch = $id("afcHistSearch");
    let searchTimer = null;
    if (histSearch) histSearch.addEventListener("input", () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => {
        S.hist.q = histSearch.value;
        S.hist.ip = "";
        S.hist.page = 1;
        reloadHistory();
      }, 280);
    });
    const histDays = $id("afcHistDays");
    if (histDays) histDays.addEventListener("change", () => { S.hist.days = Number(histDays.value || 30); S.hist.page = 1; reloadHistory(); });
    const histStatus = $id("afcHistStatus");
    if (histStatus) histStatus.addEventListener("change", () => { S.hist.status = histStatus.value || "all"; S.hist.page = 1; reloadHistory(); });
    const histManual = $id("afcHistManual");
    if (histManual) histManual.addEventListener("change", () => { S.hist.manual = histManual.value || "any"; S.hist.manualOverride = null; S.hist.page = 1; reloadHistory(); });
    document.querySelectorAll("[data-afc-histview]").forEach(btn => {
      btn.addEventListener("click", () => {
        S.histView = btn.getAttribute("data-afc-histview") === "miners" ? "miners" : "events";
        S.hist.page = 1;
        reloadHistory();
        renderHistory();
      });
    });
    const prevBtn = $id("afcHistPrevBtn");
    if (prevBtn) prevBtn.addEventListener("click", () => { if (S.hist.page > 1) { S.hist.page -= 1; reloadHistory(); } });
    const nextBtn = $id("afcHistNextBtn");
    if (nextBtn) nextBtn.addEventListener("click", () => { const tp = Number((S.history && S.history.total_pages) || 0); if (S.hist.page < tp) { S.hist.page += 1; reloadHistory(); } });
    const histTbody = $id("afcHistTbody");
    if (histTbody) {
      histTbody.addEventListener("click", ev => {
        const repeatBtn = ev.target && ev.target.closest ? ev.target.closest("[data-afc-repeat-ip]") : null;
        if (repeatBtn) {
          const ip = repeatBtn.getAttribute("data-afc-repeat-ip") || "";
          S.hist.q = ip; S.hist.ip = ip; S.hist.manualOverride = null; S.hist.status = "all"; S.hist.days = S.hist.days || 30; S.hist.page = 1;
          S.histView = "events";
          if (histSearch) histSearch.value = ip;
          if (histStatus) histStatus.value = "all";
          reloadHistory(); renderHistory();
          return;
        }
        const showMiner = ev.target && ev.target.closest ? ev.target.closest("[data-afc-show-miner]") : null;
        if (showMiner) {
          const ip = showMiner.getAttribute("data-afc-show-miner") || "";
          S.hist.q = ip; S.hist.ip = ip; S.hist.status = "all"; S.hist.manual = "any"; S.hist.manualOverride = null; S.hist.page = 1; S.histView = "events";
          if (histSearch) histSearch.value = ip;
          if (histStatus) histStatus.value = "all";
          if (histManual) histManual.value = "any";
          reloadHistory(); renderHistory();
          return;
        }
        const act = ev.target && ev.target.closest ? ev.target.closest("[data-afc-act]") : null;
        if (act && act.getAttribute("data-afc-act") === "manual") {
          openManual({ mode: act.getAttribute("data-afc-mode") || "history", eventId: act.getAttribute("data-afc-event-id") || "", ip: act.getAttribute("data-afc-ip") || "" });
        } else if (act && act.getAttribute("data-afc-act") === "edit-manual") {
          const rec = S.manualById.get(String(act.getAttribute("data-afc-manual-id") || ""));
          if (rec) openManual({ mode: "edit", editRecord: rec });
        }
      });
    }
    const repeatList = $id("afcRepeatList");
    if (repeatList) {
      repeatList.addEventListener("click", ev => {
        const btn = ev.target && ev.target.closest ? ev.target.closest("[data-afc-repeat-ip]") : null;
        if (!btn) return;
        const ip = btn.getAttribute("data-afc-repeat-ip") || "";
        S.hist.q = ip; S.hist.ip = ip; S.hist.page = 1; S.histView = "events"; S.hist.manualOverride = null;
        if (histSearch) histSearch.value = ip;
        reloadHistory(); renderHistory();
      });
    }

    // Manual modal events.
    const modal = $id("afcManualModal");
    if (modal) {
      modal.addEventListener("click", ev => { if (ev.target === modal) closeManual(); });
      const form = $id("afcManualForm");
      if (form) form.addEventListener("submit", submitManual);
    }
    const closeBtn = $id("afcManualCloseBtn");
    if (closeBtn) closeBtn.addEventListener("click", closeManual);
    const resetBtn = $id("afcManualResetBtn");
    if (resetBtn) resetBtn.addEventListener("click", () => {
      $id("afcManualAppendNote").value = "";
      if (S.manual.editId && S.manual.editRecord) {
        const rec = S.manual.editRecord;
        $id("afcManualComponent").value = rec.component || "";
        $id("afcManualNote").value = rec.symptom_note || "";
        $id("afcManualOperator").value = "";
        S.manual.category = rec.actual_category || "";
        S.manual.disposition = rec.disposition || "observing";
        renderManualChips();
        $id("afcManualMsg").textContent = "已恢复为记录原值（追加补录已清空）";
        return;
      }
      $id("afcManualComponent").value = "";
      $id("afcManualNote").value = "";
      $id("afcManualOperator").value = "";
      S.manual.category = ""; S.manual.disposition = "observing";
      renderManualChips();
      $id("afcManualMsg").textContent = "表单已重置";
    });
    const modeRow = $id("afcManualModeRow");
    if (modeRow) modeRow.addEventListener("click", ev => {
      const btn = ev.target && ev.target.closest ? ev.target.closest("[data-afc-mode]") : null;
      if (!btn) return;
      S.manual.mode = btn.getAttribute("data-afc-mode") || "standalone";
      S.manual.eventId = "";
      renderManualChips();
      const ip = String($id("afcManualIp").value || "").trim();
      if (S.manual.mode !== "standalone" && ip) loadManualEventOptions(ip, S.manual.mode === "history" ? "recovered" : "");
      else renderManualEventOptions();
    });
    const catRow = $id("afcManualCatRow");
    if (catRow) catRow.addEventListener("click", ev => {
      const btn = ev.target && ev.target.closest ? ev.target.closest("[data-afc-cat]") : null;
      if (!btn) return;
      S.manual.category = btn.getAttribute("data-afc-cat") || "";
      renderManualChips();
    });
    const dispRow = $id("afcManualDispRow");
    if (dispRow) dispRow.addEventListener("click", ev => {
      const btn = ev.target && ev.target.closest ? ev.target.closest("[data-afc-disp]") : null;
      if (!btn) return;
      S.manual.disposition = btn.getAttribute("data-afc-disp") || "";
      renderManualChips();
    });
    const eventSel = $id("afcManualEventSel");
    if (eventSel) eventSel.addEventListener("change", () => { S.manual.eventId = eventSel.value; renderManualEventOptions(); });
    const ipInput = $id("afcManualIp");
    let ipTimer = null;
    if (ipInput) ipInput.addEventListener("input", () => {
      S.manual.eventId = "";
      clearTimeout(ipTimer);
      ipTimer = setTimeout(() => {
        if (S.manual.mode !== "standalone") loadManualEventOptions(String(ipInput.value || "").trim(), S.manual.mode === "history" ? "recovered" : "");
      }, 350);
    });
    document.addEventListener("keydown", ev => {
      if (ev.key === "Escape" && modal && !modal.classList.contains("hidden")) closeManual();
    });
  }

  window.loadFaults = loadFaults;
  window.AeroFaultControl = {
    onShow: function () { loadFaults(true); },
    refresh: function (force) { return loadFaults(!!force); },
    openManual: openManual
  };

  bindEvents();
  const initialTab = $id("tab-fleet-management");
  const initialPanel = document.querySelector('[data-fc-panel="faults"]');
  if (initialTab && initialPanel && !initialTab.classList.contains("hidden") && !initialPanel.classList.contains("hidden")) {
    loadFaults(true);
  }
})();
