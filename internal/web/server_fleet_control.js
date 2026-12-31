/* AeroTunnel v1.7 Stage A 服务端矿场群控（只读刷新）。所有服务端值插入 DOM 前均走 esc()。 */
(function () {
  "use strict";
  if (!document.getElementById("tab-fleet-management")) return;

  const FC_SUB_STORAGE_KEY = "aero_server_fleet_sub";
  const FC_VALID_SUBS = ["miners", "ops", "faults", "agents", "audit"];
  function loadSavedSub() {
    for (const store of [window.localStorage, window.sessionStorage]) {
      try {
        const v = store && store.getItem(FC_SUB_STORAGE_KEY);
        if (v && FC_VALID_SUBS.includes(v)) return v;
      } catch (e) {}
    }
    return "miners";
  }
  function saveSub(sub) {
    for (const store of [window.localStorage, window.sessionStorage]) {
      try { if (store) store.setItem(FC_SUB_STORAGE_KEY, sub); } catch (e) {}
    }
  }

  const FC_COLUMN_STORAGE = "aero_server_fleet_columns";
  const FC_COLUMN_DEFS = [
    { key: "ip", label: "IP / 机位", hint: "管理 IP、机位、矿场/站点代理前缀与网络标签", default: true, locked: true },
    { key: "model", label: "品牌 / 型号", hint: "品牌胶囊、设备型号与币种", default: true },
    { key: "status", label: "状态", hint: "运行状态、故障与缓存标签", default: true },
    { key: "hash", label: "实时算力", hint: "最近一次上报的实时算力", default: true },
    { key: "avg_hash", label: "平均算力", hint: "最近一次上报的平均算力", default: true },
    { key: "chains", label: "算力板", hint: "在线算力板数量与状态点", default: true },
    { key: "temp", label: "均温 / 峰值", hint: "芯片均温与最高芯片温度", default: true },
    { key: "power", label: "功耗 / 模式", hint: "上报功耗与功耗模式", default: true },
    { key: "pool_user", label: "主矿工名", hint: "主矿池矿工名模板（脱敏）", default: true },
    { key: "pool_url", label: "矿池地址", hint: "主矿池地址（脱敏）", default: true },
    { key: "uptime", label: "运行时间", hint: "矿机自启动以来的运行时间", default: true }
  ];
  const FC_DEFAULT_COLUMNS = FC_COLUMN_DEFS.filter((c) => c.default !== false).map((c) => c.key);
  function loadVisibleCols() {
    let saved = null;
    try { saved = JSON.parse(localStorage.getItem(FC_COLUMN_STORAGE) || "null"); } catch (e) {}
    if (!Array.isArray(saved)) return new Set(FC_DEFAULT_COLUMNS);
    const known = new Set(FC_COLUMN_DEFS.map((c) => c.key));
    const set = new Set(saved.filter((k) => known.has(k)));
    FC_COLUMN_DEFS.forEach((c) => { if (c.locked) set.add(c.key); });
    return set;
  }

  const S = {
    initialized: false,
    sub: loadSavedSub(),
    overview: null,
    agents: [],
    miners: [],
    minersTotal: 0,
    page: 1,
    pageSize: 50,
    selected: new Set(),
    ops: [],
    audit: [],
    detail: null,
    moreMiner: null,
    busy: false,
    visibleCols: loadVisibleCols(),
    pinMismatch: localStorage.getItem("aero_server_fleet_mismatch_pin") !== "0",
    collapsedGroups: new Set(),
    compact: localStorage.getItem("aero_server_fleet_density") === "compact",
    settings: null,
    catalog: null,
    pool: null,
    net: null,
    track: null,
    trackTimer: null,
  };
  const stateMeta = {
    waiting_confirmation: ["待确认", "b-orange"],
    queued: ["排队中", "b-blue"],
    dispatched: ["已派发", "b-blue"],
    running: ["执行中", "b-blue"],
    succeeded: ["成功", "b-green"],
    partial: ["部分成功", "b-orange"],
    failed: ["失败", "b-red"],
    cancelled: ["已取消", "b-gray"],
    expired: ["已过期", "b-gray"],
    interrupted: ["已中断", "b-orange"],
    unknown: ["结果未知", "b-orange"],
  };
  const kindMeta = {
    enrollment_token_issued: "生成接入码",
    agent_enrolled: "代理纳管",
    agent_revoked: "代理撤销",
    agent_unenrolled: "客户端解除纳管",
    agent_purged: "清理撤销记录",
    operation_created: "创建任务",
    operation_confirmed: "确认任务",
    operation_started: "开始执行",
    operation_finished: "任务结束",
    operation_cancelled: "取消任务",
    operation_expired: "任务过期",
    settings_changed: "安全设置变更",
  };
  const actionLabel = {
    refresh: "只读刷新",
    blink_on: "开启定位点灯",
    blink_off: "关闭定位点灯",
    power_normal: "切换正常功耗",
    power_low: "切换低功耗",
    power_sleep: "切换休眠模式",
    reboot: "重启矿机",
    tag: "设置机位标签",
    set_pools: "修改矿池",
    set_network: "修改网络/IP",
    diag: "生成站点诊断包",
    scan: "扫描网段",
  };
  const $ = (id) => document.getElementById(id);
  const minerKey = (m) => `${m.agent_id || ""}|${m.ip || ""}`;
  const asError = (d, fallback) => {
    const code = d && d.error_code ? ` [${d.error_code}]` : "";
    return ((d && d.error) || fallback || "请求失败") + code;
  };
  const stamp = (ts, fallback) => fmtStamp(Number(ts || 0), fallback || "—");
  const clock = (ts, fallback) => fmtClock(Number(ts || 0), fallback || "—");
  const pct = (v) => `${Math.round(Number(v || 0) * 100)}%`;
  const num = (v) => Number(v || 0).toLocaleString("zh-CN");
  const stateBadge = (state) => {
    const m = stateMeta[state] || [state || "未知", "b-gray"];
    return `<span class="badge ${m[1]}">${esc(m[0])}</span>`;
  };
  const resultLabel = (s) => (s === "ok" ? "成功" : s === "skipped" ? "跳过" : "失败");
  const randomKey = () => {
    const a = new Uint8Array(16);
    if (window.crypto && window.crypto.getRandomValues) window.crypto.getRandomValues(a);
    else for (let i = 0; i < a.length; i++) a[i] = Math.floor(Math.random() * 256);
    return "ui-action-" + Array.from(a, (x) => x.toString(16).padStart(2, "0")).join("");
  };

  const isZeroHashMiner = (m) => Number((m && m.hashrate_ghs) || 0) <= 0;
  const isWarnMiner = (m) => {
    if (!m || isZeroHashMiner(m)) return false;
    const st = String(m.status || "").toLowerCase();
    return st === "error" || st === "warn" || st === "offline" || !!m.stale;
  };
  const updateLastSync = () => {
    const el = $("fcLastSync");
    if (el) el.textContent = clock(Date.now());
  };
  const shortAgentLabel = (name) => {
    const raw = String(name || "").trim();
    if (!raw) return "";
    const compact = raw.replace(/\s+/g, "").toLowerCase();
    if (compact === "aerotunnel加密隧道节点" || compact === "加密隧道节点") return "隧道节点";
    return raw;
  };
  const brandChipHtml = (brand) => {
    const raw = String(brand || "").trim();
    const u = raw.toUpperCase();
    if (u.includes("ANT") || raw.includes("蚂蚁") || u.includes("BITMAIN")) return `<span class="fc-brand-chip amber">ANT</span>`;
    if (u.includes("WHATS") || raw.includes("神马") || u.includes("MICROBT")) return `<span class="fc-brand-chip green">WH</span>`;
    if (u.includes("AVALON") || raw.includes("阿瓦隆") || u.includes("CANAAN")) return `<span class="fc-brand-chip purple">AV</span>`;
    if (u.includes("ICERIVER") || raw.includes("冰河")) return `<span class="fc-brand-chip">IR</span>`;
    const short = raw ? raw.slice(0, 3).toUpperCase() : "DEV";
    return `<span class="fc-brand-chip">${esc(short)}</span>`;
  };

  const serverHashText = (ghs) => {
    const n = Number(ghs || 0);
    if (!(n > 0)) return "0.00 TH/s";
    return fmtHash(n * 1e9);
  };
  const serverAvgHashText = (ghs) => {
    const n = Number(ghs || 0);
    return n > 0 ? fmtHash(n * 1e9) : "—";
  };
  function serverChainHtml(m) {
    const total = Number(m.chains_total || 0);
    const alive = Number(m.chains_alive || 0);
    if (total <= 0) return '<span class="fc-muted-val">—</span>';
    const cap = Math.min(total, 8);
    let dots = "";
    for (let i = 0; i < cap; i++) dots += `<i class="${i < alive ? "" : "off"}"></i>`;
    return `<span class="fc-chain-dots">${dots}<b>${alive}/${total}</b></span>`;
  }
  function serverTempText(m) {
    const avg = Number(m.temp_chip_avg || 0);
    const max = Number(m.temp_chip_max || 0);
    const board = Number(m.temp_board_max || 0);
    if (avg > 0) return `均 ${Math.round(avg)}° · 峰 ${Math.round(max > 0 ? max : avg)}°`;
    if (max > 0 || board > 0) return `${Math.round(max > 0 ? max : board)}°`;
    return "—";
  }
  function serverTempShort(m) {
    const avg = Number(m.temp_chip_avg || 0);
    const max = Number(m.temp_chip_max || 0);
    if (avg > 0) return `${Math.round(avg)}° / ${Math.round(max > 0 ? max : avg)}°`;
    if (max > 0) return `${Math.round(max)}°`;
    return "—";
  }
  function serverPowerText(m) {
    const pw = Number(m.power_watts || 0);
    const mode = m.power_mode ? String(m.power_mode) : "";
    if (pw > 0) return `${num(pw)} W${mode ? " · " + mode : ""}`;
    return mode || "—";
  }
  function serverUptimeText(m) {
    const sec = Number(m.uptime_sec || 0);
    return sec > 0 ? fmtDur(sec) : "—";
  }
  function serverStatusInfo(m, tier) {
    const st = String(m.status || "").toLowerCase();
    const offline = st === "offline" || !m.agent_online;
    if (tier === "zero") {
      if (offline) return { label: "离线", cls: "off" };
      return { label: "零算力", cls: "err" };
    }
    if (tier === "warn") {
      if (st === "error") return { label: "异常", cls: "err" };
      if (offline) return { label: "离线", cls: "off" };
      return { label: "告警", cls: "warn" };
    }
    if (offline) return { label: "离线", cls: "off" };
    if (st === "online") return { label: "正常", cls: "ok" };
    if (st === "error") return { label: "异常", cls: "err" };
    if (st === "warn") return { label: "告警", cls: "warn" };
    return { label: m.status ? String(m.status) : "未上报", cls: "off" };
  }
  function syncMismatchPinUI() {
    const btn = $("fcMismatchPinBtn");
    if (btn) {
      btn.setAttribute("aria-pressed", S.pinMismatch ? "true" : "false");
      btn.textContent = S.pinMismatch ? "后缀≠IP：置顶中" : "后缀≠IP：不使用";
    }
    const chk = $("fcMismatchPinChk");
    if (chk) chk.checked = !!S.pinMismatch;
    const opt = document.querySelector('#fcMinerStatus option[value="ip_mismatch"]');
    if (opt) {
      opt.hidden = !S.pinMismatch;
      opt.disabled = !S.pinMismatch;
    }
  }

  function setMismatchPin(on) {
    S.pinMismatch = !!on;
    try { localStorage.setItem("aero_server_fleet_mismatch_pin", S.pinMismatch ? "1" : "0"); } catch (e) {}
    if (!S.pinMismatch && $("fcMinerStatus") && $("fcMinerStatus").value === "ip_mismatch") {
      $("fcMinerStatus").value = "";
    }
    S.page = 1;
    S.selected.clear();
    syncMismatchPinUI();
    if (S.sub === "miners") loadMiners().catch((e) => toast(e.message || "加载失败", true));
  }

  function applyServerColumnVisibility() {
    const table = $("fcMinersTable");
    if (!table) return;
    table.querySelectorAll("[data-fc-col]").forEach((el) => {
      el.classList.toggle("fc-col-off", !S.visibleCols.has(el.dataset.fcCol));
    });
  }
  function applyServerDensity() {
    const table = $("fcMinersTable");
    if (table) table.classList.toggle("is-compact", !!S.compact);
    const btn = $("fcDensityBtn");
    if (btn) btn.textContent = S.compact ? "紧凑" : "舒适";
  }
  function syncRunBtn() {
    const btn = $("fcRefreshSelBtn");
    if (!btn) return;
    const action = $("fcActionSelect") ? $("fcActionSelect").value : "refresh";
    const onlineAgents = S.agents.filter((a) => a.online && !a.revoked).length;
    btn.disabled = !!S.busy || (action === "scan" ? onlineAgents === 0 : S.selected.size === 0);
  }
  const brandChipFor = (brand) => brandChipHtml(brand);

  function updateAnomalySummary() {
    let zeroCnt = 0;
    let warnCnt = 0;
    let offCnt = 0;
    for (const m of S.miners) {
      const st = String(m.status || "").toLowerCase();
      if (st === "offline" || !m.agent_online) offCnt++;
      if (isZeroHashMiner(m)) zeroCnt++;
      else if (isWarnMiner(m)) warnCnt++;
    }
    const anomCnt = zeroCnt + warnCnt;
    const fullEl = $("fcKpiAlertFull");
    const shortEl = $("fcKpiAlertShort");
    const badgeEl = $("fcKpiAlertBadge");
    const triageEl = $("fcKpiTriage");
    const mobileSub = $("fcKpiMobileSub");
    const mobileNum = $("fcKpiFaultNum");
    const faultsCnt = $("fcSubCntFaults");
    if (faultsCnt) faultsCnt.textContent = num(anomCnt);
    if (mobileNum) mobileNum.textContent = num(anomCnt);
    if (badgeEl) badgeEl.className = anomCnt > 0 ? "fc-ks-red" : "fc-ks-ok";
    if (fullEl) fullEl.textContent = anomCnt > 0 ? `${num(anomCnt)} 台异常` : "运行良好";
    if (shortEl) shortEl.textContent = anomCnt > 0 ? `${num(anomCnt)}异常` : "正常";
    if (triageEl) {
      const pills = [];
      if (zeroCnt > 0) pills.push(`<span class="fc-triage red">零算力 ${num(zeroCnt)}</span>`);
      if (warnCnt > 0) pills.push(`<span class="fc-triage amber">告警 ${num(warnCnt)}</span>`);
      if (offCnt > 0) pills.push(`<span class="fc-triage gray">离线 ${num(offCnt)}</span>`);
      triageEl.innerHTML = pills.length ? pills.join("") : `<span class="fc-triage gray">无异常</span>`;
    }
    if (mobileSub) {
      mobileSub.textContent = anomCnt > 0
        ? `零算力 ${num(zeroCnt)}${warnCnt > 0 ? ` · 告警 ${num(warnCnt)}` : ""}`
        : "运行正常";
    }
  }

  function applyOverview(ov) {
    S.overview = ov || null;
    const x = (ov && ov.summary) || {};
    const agents = Number(x.agents || 0);
    const online = Number(x.online_agents || 0);
    const revoked = Number(x.revoked_agents || 0);
    const offline = Math.max(0, agents - online - revoked);
    if ($("fcKpiAgents")) $("fcKpiAgents").textContent = num(online);
    if ($("fcKpiAgentsTotal")) $("fcKpiAgentsTotal").textContent = num(agents);
    if ($("fcKpiAgentsSub")) $("fcKpiAgentsSub").textContent = `· ${num(online)} 在线 · ${num(offline)} 离线缓存`;
    const agentState = $("fcKpiAgentsState");
    if (agentState) {
      agentState.textContent = online > 0 ? "在线" : "待接入";
      agentState.className = online > 0 ? "fc-ks-ok" : "fc-ks-muted";
    }
    const miners = Number(x.miners || 0);
    let writable = 0;
    for (const a of (ov && ov.agents) || []) writable += Number(a.writable_count || 0);
    const readonly = Math.max(0, miners - writable);
    const offlineMiners = Math.max(0, miners - Number(x.online_miners || 0));
    if ($("fcKpiMiners")) $("fcKpiMiners").textContent = num(miners);
    if ($("fcKpiMinersSub")) $("fcKpiMinersSub").textContent = `· ${num(writable)} 可写 · ${num(readonly)} 只读 · ${num(offlineMiners)} 离线`;
    if ($("fcKpiOps")) $("fcKpiOps").textContent = num(x.active_operations);
    if ($("fcKpiOpsSub")) $("fcKpiOpsSub").textContent = `· 近 24h ${num(x.finished_24h)} 单 · 成功率 ${pct(x.success_rate)}`;
    if ($("fcSubCntMiners")) $("fcSubCntMiners").textContent = num(x.miners);
    if ($("fcSubCntOps")) $("fcSubCntOps").textContent = num(x.active_operations);
    updateAnomalySummary();
    renderSitePicker();
  }

  function renderSitePicker() {
    const sel = $("fcMinerAgent");
    const btn = $("fcSitePickerBtn");
    const menu = $("fcSitePickerMenu");
    const lbl = $("fcSitePickerLabel");
    const cnt = $("fcSitePickerCount");
    if (!sel || !btn || !menu || !lbl || !cnt) return;
    const active = S.agents.filter((a) => !a.revoked);
    const curVal = sel.value || "";
    const totalMiners = active.reduce((acc, a) => acc + Number(a.miner_count || 0), 0) || Number((S.overview && S.overview.summary && S.overview.summary.miners) || S.minersTotal || 0);
    const curAgent = active.find((a) => a.agent_id === curVal);
    if (curAgent) {
      lbl.textContent = `矿场：${curAgent.site_name || curAgent.name || curAgent.agent_id}`;
      cnt.textContent = num(curAgent.miner_count || 0);
    } else {
      lbl.textContent = "矿场：全部矿场";
      cnt.textContent = num(totalMiners);
    }
    const items = [
      `<button type="button" class="fc-site-opt${curVal === "" ? " active" : ""}" data-fc-site-val=""><span>全部矿场<span class="fc-site-opt-sub">(${num(active.length)} 个站点)</span></span><span class="fc-site-opt-cnt nums">${num(totalMiners)}</span></button>`,
    ];
    for (const a of active) {
      const siteTitle = a.site_name || "未命名矿场";
      const subName = a.name || a.agent_id;
      const offBadge = a.online ? "" : " · 离线";
      items.push(`<button type="button" class="fc-site-opt${curVal === a.agent_id ? " active" : ""}" data-fc-site-val="${esc(a.agent_id)}"><span>${esc(siteTitle)}<span class="fc-site-opt-sub">${esc(subName)}${offBadge}</span></span><span class="fc-site-opt-cnt nums">${num(a.miner_count || 0)}</span></button>`);
    }
    menu.innerHTML = items.join("");
  }

  function closeSitePicker() {
    const menu = $("fcSitePickerMenu");
    const btn = $("fcSitePickerBtn");
    if (menu) menu.classList.add("hidden");
    if (btn) btn.setAttribute("aria-expanded", "false");
  }

  function renderBrandChips(list, cur) {
    const box = $("fcBrandChips");
    if (!box) return;
    const total = S.miners.length;
    const chips = [`<button type="button" class="fc-model-chip${cur ? "" : " active"}" data-fc-brand="">全部型号 <b>${num(total)}</b></button>`];
    for (const it of list) {
      const active = cur && cur.toLowerCase() === it.label.toLowerCase() ? " active" : "";
      chips.push(`<button type="button" class="fc-model-chip${active}" data-fc-brand="${esc(it.label)}">${esc(it.label)} <b>${num(it.count)}</b></button>`);
    }
    box.innerHTML = chips.join("");
  }

  function syncBrandOptions() {
    const sel = $("fcMinerBrand");
    if (!sel) return;
    const old = sel.value;
    const map = new Map();
    for (const m of S.miners) {
      const b = String(m.brand || "").trim();
      if (!b) continue;
      const k = b.toLowerCase();
      if (!map.has(k)) map.set(k, { label: b, count: 0 });
      map.get(k).count++;
    }
    const list = Array.from(map.values()).sort((a, b) => a.label.localeCompare(b.label));
    sel.innerHTML = `<option value="">全部型号</option>` + list.map((b) => `<option value="${esc(b.label)}">${esc(b.label)}</option>`).join("");
    sel.value = Array.from(sel.options).some((o) => o.value.toLowerCase() === old.toLowerCase()) ? old : "";
    renderBrandChips(list, sel.value);
  }

  function renderAgents() {
    const body = $("fcAgentsBody");
    if (!S.agents.length) {
      body.innerHTML = `<tr><td colspan="7" class="stat-label">尚无纳管站点。先生成一次性接入码，再在站点客户端本地控制台输入并显式开启。</td></tr>`;
    } else {
      body.innerHTML = S.agents.map((a) => {
        const online = !!a.online;
        const status = a.revoked
          ? `<span class="badge b-gray">已撤销</span>`
          : online
            ? `<span class="badge b-green">在线</span>`
            : `<span class="badge b-orange">离线</span>`;
        const revoke = a.revoked
          ? `<button class="btn-sm" data-fc-purge-agent="${esc(a.agent_id)}">清理记录</button>`
          : `<button class="btn-sm btn-danger" data-fc-revoke="${esc(a.agent_id)}">撤销</button>`;
        return `<tr>
          <td><b>${esc(a.site_name || "未命名矿场")}</b><div class="stat-label">代理：${esc(a.name || "—")}</div></td>
          <td class="mono">${esc(a.agent_id)}<div class="stat-label">${esc(a.version || "—")}</div></td>
          <td>${status}</td>
          <td class="nums">${num(a.miner_count)} <span class="stat-label">可写 ${num(a.writable_count)}</span></td>
          <td class="nums">${esc(stamp(a.last_seen_at_ts, "尚未同步"))}</td>
          <td class="mono">${a.active_operation_id ? esc(a.active_operation_id) : "—"}</td>
          <td>${revoke}</td>
        </tr>`;
      }).join("");
    }
    const activeSites = [];
    for (const a of S.agents) {
      if (a.revoked) continue;
      const site = a.site_name || "未命名矿场";
      if (!activeSites.includes(site)) activeSites.push(site);
    }
    if ($("fcSiteSummary")) $("fcSiteSummary").textContent = activeSites.length ? `当前矿场：${activeSites.join("、")}` : "尚未纳管矿场";
    const sel = $("fcMinerAgent");
    const old = sel.value;
    sel.innerHTML = `<option value="">全部矿场与代理</option>` + S.agents.filter((a) => !a.revoked).map((a) =>
      `<option value="${esc(a.agent_id)}">${esc((a.site_name || "未命名矿场") + " · " + (a.name || a.agent_id))}</option>`
    ).join("");
    sel.value = Array.from(sel.options).some((o) => o.value === old) ? old : "";
    renderSitePicker();
  }

  function filteredMiners() {
    const q = $("fcMinerSearch").value.trim().toLowerCase();
    const brandVal = $("fcMinerBrand") ? $("fcMinerBrand").value.trim().toLowerCase() : "";
    return S.miners.filter((m) => {
      if (brandVal) {
        const bm = `${m.brand || ""} ${m.model || ""}`.toLowerCase();
        if (!bm.includes(brandVal)) return false;
      }
      if (!q) return true;
      const p = m.pool || {};
      return [m.ip, m.mac, m.brand, m.model, m.firmware, m.tag, m.agent_name, m.site_name, m.coin, p.url, p.worker_template]
        .join(" ").toLowerCase().includes(q);
    });
  }

  function renderMiners() {
    const body = $("fcMinersBody");
    const cards = $("fcMinersCards");
    const rows = filteredMiners();
    const zeroRows = [];
    const warnRows = [];
    const mismatchRows = [];
    const okRows = [];
    for (const m of rows) {
      if (isZeroHashMiner(m)) zeroRows.push(m);
      else if (isWarnMiner(m)) warnRows.push(m);
      else if (S.pinMismatch && m.worker_ip_mismatch) mismatchRows.push(m);
      else okRows.push(m);
    }
    const byKey = new Map(S.miners.map((m) => [minerKey(m), m]));
    for (const key of Array.from(S.selected)) {
      const m = byKey.get(key);
      if (!m || !m.can_refresh || !m.agent_online || m.agent_revoked) S.selected.delete(key);
    }
    let firstMiner = null;
    for (const key of S.selected) {
      const m = byKey.get(key);
      if (!m) continue;
      if (!firstMiner) firstMiner = m;
      else if (m.agent_id !== firstMiner.agent_id) S.selected.delete(key);
    }
    const firstAgent = firstMiner ? S.agents.find((a) => a.agent_id === firstMiner.agent_id) : null;
    if ($("fcZeroCount")) $("fcZeroCount").textContent = num(zeroRows.length);
    if ($("fcSelectZeroBtn")) $("fcSelectZeroBtn").disabled = zeroRows.length === 0 || S.busy;
    updateAnomalySummary();

    const colCount = 2 + FC_COLUMN_DEFS.filter((c) => S.visibleCols.has(c.key)).length;
    const renderQa = (m, key, canQuick, compact) => {
      const cls = compact ? "fc-qa-row" : "fc-qa-row";
      return `<div class="${cls}">
        <button type="button" class="fc-qa restart" data-fc-row-reboot="${esc(key)}"${m.can_reboot && canQuick ? "" : " disabled"} title="重启该矿机">重启</button>
        <button type="button" class="fc-qa locate" data-fc-row-locate="${esc(key)}"${m.can_blink && canQuick ? "" : " disabled"} title="开启定位点灯">定位</button>
        <button type="button" class="fc-qa pool" data-fc-row-pool="${esc(key)}"${m.can_set_pools && canQuick ? "" : " disabled"} title="修改该矿机的矿池">矿池</button>
        <button type="button" class="fc-qa ip" data-fc-row-net="${esc(key)}"${m.can_set_network && canQuick ? "" : " disabled"} title="修改该矿机的网络/IP">IP</button>
        <button type="button" class="fc-qa more" data-fc-row-more="${esc(key)}" title="更多信息" aria-label="更多信息"><span class="fc-qa-more-dots">⋯</span><span class="fc-qa-more-label">详情</span></button>
      </div>`;
    };
    const renderRow = (m, tier) => {
      const canPick = !!m.can_refresh && !!m.agent_online && !m.agent_revoked &&
        (!firstAgent || firstAgent.agent_id === m.agent_id);
      const key = minerKey(m);
      const isSel = S.selected.has(key);
      const checked = isSel ? " checked" : "";
      const disabled = canPick ? "" : " disabled";
      const canQuick = !!m.can_refresh && !!m.agent_online && !m.agent_revoked;
      const st = serverStatusInfo(m, tier);
      const netMode = m.network && m.network.mode ? String(m.network.mode).toLowerCase() : "";
      const netTag = netMode === "dhcp" ? `<span class="fc-net dhcp">DHCP</span>` : (netMode === "static" ? `<span class="fc-net static">静态</span>` : "");
      const siteName = m.site_name || "未命名矿场";
      const agentFull = m.agent_name || m.agent_id || "—";
      const agentName = shortAgentLabel(agentFull) || agentFull;
      const agentBadge = m.agent_revoked ? `<span class="fc-mini-tag err">已撤销</span>` : (!m.agent_online ? `<span class="fc-mini-tag warn">离线缓存</span>` : (m.stale ? `<span class="fc-mini-tag">缓存</span>` : ""));
      const tagHTML = m.tag ? `<span class="sep">·</span><span class="fc-cell-soft">机位 ${esc(m.tag)}</span>` : "";
      const coin = String(m.coin || "").trim();
      const hashCls = tier === "zero" ? " red" : (tier === "warn" ? " amber" : "");
      const chainTotal = Number(m.chains_total || 0);
      const chainAlive = Number(m.chains_alive || 0);
      let faultTags = "";
      if (tier === "zero" && chainTotal > 0 && chainAlive < chainTotal) {
        faultTags += `<span class="fc-fault-tag">掉板 ${chainAlive}/${chainTotal}</span>`;
      }
      if (tier === "warn") {
        const tmax = Number(m.temp_chip_max || 0);
        if (tmax > 0) faultTags += `<span class="fc-fault-tag amber">高温 ${Math.round(tmax)}°</span>`;
        else faultTags += `<span class="fc-fault-tag amber">${esc(st.label)}</span>`;
      }
      const pool = m.pool || {};
      const mismatchBadge = (S.pinMismatch && m.worker_ip_mismatch)
        ? `<span class="fc-mini-tag mismatch" title="主矿池矿工名后缀与本机 IP 尾段不一致（仅本地比对，不上传原始后缀）">后缀≠IP</span>`
        : "";
      const rowCls = ["fc-miner-row", tier, isSel ? "sel" : ""].filter(Boolean).join(" ");
      return `<tr class="${rowCls}" data-fc-miner-row="${esc(key)}" data-fc-miner-key="${esc(key)}">
        <td onclick="event.stopPropagation()"><input type="checkbox" data-fc-miner="${esc(m.ip)}" data-fc-miner-key="${esc(key)}"${checked}${disabled} aria-label="选择 ${esc(siteName)} / ${esc(m.ip)}" /></td>
        <td data-fc-col="ip" title="MAC ${esc(m.mac || "—")} · 固件 ${esc(m.firmware || "—")}">
          <div class="fc-cell-line">
            <span class="fc-site-prefix" title="${esc(siteName + " · " + agentFull)}">${esc(siteName)} · ${esc(agentName)}</span>${agentBadge}
            <span class="sep">·</span><span class="fc-ip-main">${esc(m.ip)}</span>${netTag}${mismatchBadge}${tagHTML}
          </div>
        </td>
        <td data-fc-col="model"><div class="fc-cell-line">${brandChipHtml(m.brand)}<span class="fc-model-name">${esc(m.model || m.brand || "—")}</span>${coin ? `<span class="fc-coin">${esc(coin)}</span>` : ""}</div></td>
        <td data-fc-col="status"><div class="fc-cell-line"><span class="fc-status-pill ${st.cls}">${esc(st.label)}</span>${faultTags}</div></td>
        <td class="r" data-fc-col="hash"><span class="fc-hash${hashCls}">${esc(serverHashText(m.hashrate_ghs))}</span></td>
        <td class="r" data-fc-col="avg_hash"><span class="fc-muted-val nums">${esc(serverAvgHashText(m.hashrate_avg_ghs))}</span></td>
        <td data-fc-col="chains">${serverChainHtml(m)}</td>
        <td data-fc-col="temp"><span class="fc-cell-soft">${esc(serverTempText(m))}</span></td>
        <td class="r" data-fc-col="power"><span class="fc-cell-soft">${esc(serverPowerText(m))}</span></td>
        <td data-fc-col="pool_user"><span class="fc-cell-soft fc-trunc" title="${esc(pool.worker_template || "")}">${esc(pool.worker_template || "—")}</span></td>
        <td data-fc-col="pool_url"><span class="fc-cell-soft fc-trunc" title="${esc(pool.url || "")}">${esc(pool.url || "—")}</span></td>
        <td class="r" data-fc-col="uptime"><span class="fc-cell-soft">${esc(serverUptimeText(m))}</span></td>
        <td class="r">${renderQa(m, key, canQuick, false)}</td>
      </tr>`;
    };
    const renderCard = (m, tier) => {
      const canPick = !!m.can_refresh && !!m.agent_online && !m.agent_revoked &&
        (!firstAgent || firstAgent.agent_id === m.agent_id);
      const key = minerKey(m);
      const isSel = S.selected.has(key);
      const checked = isSel ? " checked" : "";
      const disabled = canPick ? "" : " disabled";
      const canQuick = !!m.can_refresh && !!m.agent_online && !m.agent_revoked;
      const st = serverStatusInfo(m, tier);
      const netMode = m.network && m.network.mode ? String(m.network.mode).toLowerCase() : "";
      const netTag = netMode === "dhcp" ? `<span class="fc-net dhcp">DHCP</span>` : (netMode === "static" ? `<span class="fc-net static">静态</span>` : "");
      const siteName = m.site_name || "未命名矿场";
      const agentFull = m.agent_name || m.agent_id || "—";
      const agentName = shortAgentLabel(agentFull) || agentFull;
      const agentBadge = m.agent_revoked ? `<span class="fc-mini-tag err">已撤销</span>` : (!m.agent_online ? `<span class="fc-mini-tag warn">离线缓存</span>` : (m.stale ? `<span class="fc-mini-tag">缓存</span>` : ""));
      const hashCls = tier === "zero" ? "red" : (tier === "warn" ? "amber" : "");
      const pwrTxt = Number(m.power_watts || 0) > 0 ? `${num(m.power_watts)} W` : "—";
      const isOffline = st.key === "offline" || st.key === "revoked" || st.key === "stale" || tier === "offline";
      const lastSeen = m.updated_at_ts || m.last_seen_at_ts || m.reported_at_ts;
      const metrics = isOffline
        ? [
            { k: "实时算力", v: serverHashText(m.hashrate_ghs), cls: hashCls },
            { k: "站点代理", v: agentName, cls: "" },
            { k: "最后在线", v: lastSeen ? clock(lastSeen, "—") : "—", cls: "" },
          ]
        : [
            { k: "实时算力", v: serverHashText(m.hashrate_ghs), cls: hashCls },
            { k: "温度", v: serverTempShort(m), cls: "" },
            { k: "功耗", v: pwrTxt, cls: "" },
          ];
      let faultLine = "";
      const chainTotal = Number(m.chains_total || 0);
      const chainAlive = Number(m.chains_alive || 0);
      if (tier === "zero" && chainTotal > 0 && chainAlive < chainTotal) {
        faultLine = `<div class="fc-m-fault"><span class="fc-fault-tag">掉板 ${chainAlive}/${chainTotal}</span><span>算力板异常${agentName ? " · 代理 " + esc(agentName) : ""}</span></div>`;
      } else if (tier === "warn") {
        const tmax = Number(m.temp_chip_max || 0);
        faultLine = `<div class="fc-m-fault warn"><span class="fc-fault-tag amber">${esc(st.label)}${tmax > 0 ? ` · ${Math.round(tmax)}°` : ""}</span><span>优先排查</span></div>`;
      }
      const mismatchBadge = (S.pinMismatch && m.worker_ip_mismatch)
        ? `<span class="fc-mini-tag mismatch" title="主矿池矿工名后缀与本机 IP 尾段不一致">后缀≠IP</span>`
        : "";
      const mCls = ["fc-m-card", tier === "zero" ? "zero" : (tier === "warn" ? "warn" : (tier === "mismatch" ? "mismatch" : "")), isSel ? "sel" : ""].filter(Boolean).join(" ");
      return `<div class="${mCls}" data-fc-miner-row="${esc(key)}" data-fc-miner-key="${esc(key)}">
        <div class="fc-m-top">
          <div>
            <div class="fc-m-title">
              <input type="checkbox" data-fc-miner="${esc(m.ip)}" data-fc-miner-key="${esc(key)}"${checked}${disabled} onclick="event.stopPropagation()" aria-label="选择 ${esc(siteName)} / ${esc(m.ip)}" />
              <span class="fc-ip-main">${esc(m.ip)}</span>${netTag}${mismatchBadge}${agentBadge}
            </div>
            <div class="fc-m-meta">${brandChipHtml(m.brand)}<span>${esc(m.model || m.brand || "—")}</span><span>· ${esc(siteName)}${m.tag ? " · 机位 " + esc(m.tag) : ""}</span></div>
          </div>
          <span class="fc-status-pill ${st.cls}">${esc(st.label)}</span>
        </div>
        <div class="fc-m-metrics">${metrics.map((x) => `<div class="fc-m-metric"><span>${esc(x.k)}</span><b class="${x.cls}">${esc(x.v)}</b></div>`).join("")}</div>
        ${faultLine}
        <div class="fc-m-qa-wrap">${renderQa(m, key, canQuick, true)}</div>
      </div>`;
    };

    if (!rows.length) {
      if (body) body.innerHTML = `<tr><td colspan="${colCount}" class="stat-label" style="text-align:center;padding:28px">暂无符合筛选条件的库存。库存由站点 ControlAgent 通过加密 Mux 上报（不含矿池密码与原始日志）。</td></tr>`;
      if (cards) cards.innerHTML = `<div style="text-align:center;color:var(--muted);padding:22px 10px;font-size:12px">暂无符合筛选条件的库存。</div>`;
    } else {
      const parts = [];
      const cardParts = [];
      const groups = [
        { key: "zero", tier: "zero", rows: zeroRows, cls: "zero", label: "0 算力", hint: "优先排查 · 已置顶", mobHint: "置顶高亮" },
        { key: "warn", tier: "warn", rows: warnRows, cls: "warn", label: "异常 / 告警", hint: "优先处理 · 已置顶", mobHint: "优先处理" }
      ];
      if (S.pinMismatch) {
        groups.push({ key: "mismatch", tier: "mismatch", rows: mismatchRows, cls: "mismatch", label: "IP 与矿工后缀不一致", hint: "建议核对主矿工名后缀", mobHint: "建议核对后缀" });
      }
      groups.push({ key: "ok", tier: "ok", rows: okRows, cls: "ok", label: "运行正常", hint: "其余设备按 IP 排列", mobHint: "" });
      for (const g of groups) {
        if (!g.rows.length) continue;
        const collapsed = S.collapsedGroups.has(g.key);
        parts.push(`<tr class="fc-group-row ${g.cls}" data-fc-group="${g.key}" title="点击折叠/展开"><td colspan="${colCount}"><span class="fc-gdot"></span>${collapsed ? "▸" : "▾"} ${esc(g.label)}<span class="fc-gsub">${num(g.rows.length)} 台 · ${esc(g.hint)}</span></td></tr>`);
        if (!collapsed) {
          for (const m of g.rows) parts.push(renderRow(m, g.tier));
        }
        if (cards) {
          cardParts.push(`<div class="fc-m-group-label ${g.cls}" data-fc-group="${g.key}" title="点击折叠/展开">${collapsed ? "▸" : "▾"} ${esc(g.label)}<span>${num(g.rows.length)} 台${g.mobHint ? " · " + esc(g.mobHint) : ""}</span></div>`);
          if (!collapsed) {
            for (const m of g.rows) cardParts.push(renderCard(m, g.tier));
          }
        }
      }
      if (body) body.innerHTML = parts.join("");
      if (cards) cards.innerHTML = cardParts.join("");
    }
    syncMismatchPinUI();

    const selCount = S.selected.size;
    if ($("fcBulkSelInfo")) $("fcBulkSelInfo").textContent = String(selCount);
    if ($("fcSelectedInfo")) $("fcSelectedInfo").textContent = `已选 ${selCount} 台`;
    if ($("fcClearSelBtn")) $("fcClearSelBtn").disabled = selCount === 0;
    syncRunBtn();
    const selectable = rows.filter((m) => !!m.can_refresh && !!m.agent_online && !m.agent_revoked);
    const checkAll = $("fcCheckAll");
    if (checkAll) {
      const pickedCount = selectable.filter((m) => S.selected.has(minerKey(m))).length;
      checkAll.checked = selectable.length > 0 && pickedCount === selectable.length;
      checkAll.indeterminate = pickedCount > 0 && pickedCount < selectable.length;
      checkAll.disabled = selectable.length === 0 || S.busy;
    }
    const pages = Math.max(1, Math.ceil(S.minersTotal / S.pageSize));
    if ($("fcMinerPager")) $("fcMinerPager").textContent = `显示 ${num(rows.length)} / ${num(S.minersTotal)} 台 · 第 ${S.page} / ${pages} 页`;
    if ($("fcMinerPrev")) $("fcMinerPrev").disabled = S.page <= 1;
    if ($("fcMinerNext")) $("fcMinerNext").disabled = S.page >= pages;
    syncMinerSortHeaders();
    applyServerColumnVisibility();
    applyServerDensity();
  }

  const MINER_SORT_DESC_DEFAULT = { hashrate: 1, avg_hash: 1, chains: 1, temp: 1, power: 1, uptime: 1 };
  function syncMinerSortHeaders() {
    const sortEl = $("fcMinerSort");
    const orderEl = $("fcMinerOrder");
    const sort = sortEl && sortEl.value ? sortEl.value : "ip";
    const order = orderEl && orderEl.value === "desc" ? "desc" : "asc";
    document.querySelectorAll("#fcMinersTable thead th[data-fc-sort]").forEach((th) => {
      const active = th.getAttribute("data-fc-sort") === sort;
      th.classList.toggle("sort-asc", active && order === "asc");
      th.classList.toggle("sort-desc", active && order === "desc");
      th.setAttribute("aria-sort", active ? (order === "asc" ? "ascending" : "descending") : "none");
    });
  }
  function applyMinerSort(field) {
    if (!field) return;
    const sortEl = $("fcMinerSort");
    const orderEl = $("fcMinerOrder");
    if (!sortEl || !orderEl) return;
    if (sortEl.value === field) {
      orderEl.value = orderEl.value === "asc" ? "desc" : "asc";
    } else {
      sortEl.value = field;
      orderEl.value = MINER_SORT_DESC_DEFAULT[field] ? "desc" : "asc";
    }
    S.selected.clear();
    S.page = 1;
    syncMinerSortHeaders();
    loadMiners().catch((e) => toast(e.message || "加载失败", true));
  }

  function selectAllZeroMiners() {
    const candidates = filteredMiners().filter((m) => isZeroHashMiner(m) && !!m.can_refresh && !!m.agent_online && !m.agent_revoked);
    if (!candidates.length) {
      toast("当前列表没有可选的 0 算力矿机（离线或已撤销代理的矿机不可选）", true);
      return;
    }
    const byAgent = new Map();
    for (const m of candidates) {
      if (!byAgent.has(m.agent_id)) byAgent.set(m.agent_id, []);
      byAgent.get(m.agent_id).push(m);
    }
    let targetAgentId = "";
    const curSelMiner = S.selected.size ? S.miners.find((x) => S.selected.has(minerKey(x))) : null;
    if (curSelMiner && byAgent.has(curSelMiner.agent_id)) {
      targetAgentId = curSelMiner.agent_id;
    } else if ($("fcMinerAgent") && $("fcMinerAgent").value && byAgent.has($("fcMinerAgent").value)) {
      targetAgentId = $("fcMinerAgent").value;
    } else {
      let bestCount = -1;
      for (const [aid, arr] of byAgent.entries()) {
        if (arr.length > bestCount) { bestCount = arr.length; targetAgentId = aid; }
      }
    }
    const picked = (byAgent.get(targetAgentId) || []).slice(0, 100);
    S.selected.clear();
    for (const m of picked) S.selected.add(minerKey(m));
    renderMiners();
    const siteName = (picked[0] && (picked[0].site_name || picked[0].agent_name)) || targetAgentId;
    if (byAgent.size > 1) {
      toast(`已勾选「${siteName}」${picked.length} 台 0 算力矿机（同一任务仅限同一站点代理，其余矿场请切换矿场后选择）`);
    } else {
      toast(`已勾选 ${picked.length} 台 0 算力矿机`);
    }
  }

  function closeMinerMoreModal() {
    S.moreMiner = null;
    const modal = $("fcMinerMoreModal");
    if (modal) modal.classList.add("hidden");
  }

  function openMinerMoreModal(m) {
    if (!m) return;
    S.moreMiner = m;
    const modal = $("fcMinerMoreModal");
    if (!modal) return;
    const canQuick = !!m.can_refresh && !!m.agent_online && !m.agent_revoked;
    const net = m.network || {};
    const pool = m.pool || {};
    const caps = [];
    if (m.can_refresh) caps.push(`<span class="fc-cap">只读刷新</span>`);
    if (m.can_blink) caps.push(`<span class="fc-cap w">定位点灯</span>`);
    if (m.can_power_mode) caps.push(`<span class="fc-cap w">功耗模式</span>`);
    if (m.can_reboot) caps.push(`<span class="fc-cap w">远程重启</span>`);
    if (m.can_set_pools) caps.push(`<span class="fc-cap w">修改矿池</span>`);
    if (m.can_set_network) caps.push(`<span class="fc-cap w">网络/IP</span>`);
    if (m.can_tag) caps.push(`<span class="fc-cap">机位标签</span>`);
    const stKey = String(m.status || "").toLowerCase();
    const stLabel = isZeroHashMiner(m) && stKey !== "offline"
      ? "零算力"
      : ({ online: "运行正常", warn: "告警", error: "异常", offline: "离线" }[stKey] || (m.status || "未上报"));
    const dnsText = Array.isArray(net.dns) && net.dns.length ? net.dns.join(", ") : "—";
    const netModeLabel = net.mode === "dhcp" ? "DHCP 自动获取" : net.mode === "static" ? "静态固定 IP" : (net.mode || "—");
    $("fcMinerMoreTitle").textContent = `${m.ip || "矿机"} · ${[m.brand, m.model].filter(Boolean).join(" ") || "详细信息"}`;
    $("fcMinerMoreMeta").textContent = `${m.site_name || "未命名矿场"} / ${m.agent_name || m.agent_id || "—"} · ${m.agent_online ? "代理在线" : "代理离线（缓存）"}${m.stale ? " · 数据缓存" : ""}`;
    const mismatchWarn = (S.pinMismatch && m.worker_ip_mismatch)
      ? `<div class="fc-more-kv full" style="border-color:var(--purple,#6f5bd6);background:rgba(111,91,214,.08)"><span>IP 与矿工后缀不一致</span><b>主矿池矿工名后缀与本机 IP 尾段不一致；建议核对矿工名模板或使用 {ip4} / {ip3}x{ip4}（仅本地比对，不上传原始后缀）</b></div>`
      : "";
    $("fcMinerMoreBody").innerHTML = `<div class="fc-more-grid">
      ${mismatchWarn}
      <div class="fc-more-kv"><span>管理 IP / 机位</span><b class="mono">${esc(m.ip || "—")} · ${esc(m.tag || "未设置机位")}</b></div>
      <div class="fc-more-kv"><span>状态 / 功耗模式</span><b>${esc(stLabel)}${m.power_mode ? " · " + esc(m.power_mode) : ""}</b></div>
      <div class="fc-more-kv"><span>实时算力 / 平均算力</span><b class="mono">${esc(serverHashText(m.hashrate_ghs))} · ${esc(serverAvgHashText(m.hashrate_avg_ghs))}</b></div>
      <div class="fc-more-kv"><span>算力板 / 温度</span><b class="mono">${esc(m.chains_total > 0 ? `${Number(m.chains_alive || 0)}/${Number(m.chains_total)}` : "—")} · ${esc(serverTempText(m))}</b></div>
      <div class="fc-more-kv"><span>功耗 / 运行时间</span><b class="mono">${esc(serverPowerText(m))} · ${esc(serverUptimeText(m))}</b></div>
      <div class="fc-more-kv"><span>品牌 / 型号 / 币种</span><b>${esc([m.brand, m.model].filter(Boolean).join(" ") || "—")}${m.coin ? " · " + esc(m.coin) : ""}</b></div>
      <div class="fc-more-kv"><span>MAC 地址 / 固件</span><b class="mono">${esc(m.mac || "—")} · ${esc(m.firmware || "—")}</b></div>
      <div class="fc-more-kv"><span>网络模式 / 观测 IP</span><b class="mono">${esc(netModeLabel)}${net.ip && net.ip !== m.ip ? " · " + esc(net.ip) : ""}</b></div>
      <div class="fc-more-kv"><span>子网掩码 / 网关</span><b class="mono">${esc(net.netmask || "—")} / ${esc(net.gateway || "—")}</b></div>
      <div class="fc-more-kv"><span>DNS / 主机名</span><b class="mono">${esc(dnsText)} · ${esc(net.hostname || "—")}</b></div>
      <div class="fc-more-kv full"><span>主矿池摘要（脱敏，不含密码）</span><b class="mono">${esc(pool.url || "—")}${pool.worker_template ? " · 矿工模板：" + esc(pool.worker_template) : ""}</b></div>
      <div class="fc-more-kv full"><span>受控能力</span><div>${caps.length ? caps.join("") : '<span class="fc-cap">仅只读</span>'}</div></div>
      <div class="fc-more-kv full"><span>最后上报时间</span><b class="nums">${esc(stamp(m.updated_at_ts || m.last_seen_at_ts, "—"))}</b></div>
    </div>`;
    const key = minerKey(m);
    $("fcMinerMoreActions").innerHTML = `
      <button type="button" class="btn-sm btn-danger" data-fc-more-act="reboot" data-fc-more-key="${esc(key)}"${m.can_reboot && canQuick ? "" : " disabled"}>重启</button>
      <button type="button" class="btn-sm" data-fc-more-act="locate" data-fc-more-key="${esc(key)}"${m.can_blink && canQuick ? "" : " disabled"}>定位</button>
      <button type="button" class="btn-sm" data-fc-more-act="pool" data-fc-more-key="${esc(key)}"${m.can_set_pools && canQuick ? "" : " disabled"}>矿池</button>
      <button type="button" class="btn-sm" data-fc-more-act="ip" data-fc-more-key="${esc(key)}"${m.can_set_network && canQuick ? "" : " disabled"}>IP</button>
      <button type="button" class="btn-primary btn-sm" id="fcMinerMoreDone">关闭</button>
    `;
    modal.classList.remove("hidden");
  }

  async function runSingleMinerAction(m, action) {
    if (!m || S.busy) return;
    if (!m.can_refresh || !m.agent_online || m.agent_revoked) {
      toast("该矿机所属代理离线或已撤销，无法下发任务", true);
      return;
    }
    const label = actionLabel[action] || action;
    S.busy = true;
    try {
      const pre = await api("/api/fleet-control/operations/preflight", "POST", {
        agent_id: m.agent_id,
        action,
        targets: [m.ip],
        params: null,
      });
      if (!pre.ok) throw new Error(asError(pre, "预检失败"));
      const pf = pre.preflight || {};
      if (!pf.eligible) {
        const skipped = (pf.skipped || []).slice(0, 3).map((s) => `${s.ip}：${s.error}`).join("\n");
        throw new Error((pf.blocked_error_message || "目标矿机不满足执行条件") + (skipped ? "\n" + skipped : ""));
      }
      const dialog = `确认对 ${m.ip}（${m.site_name || m.agent_name || m.agent_id}）执行「${label}」？\n风险等级：${pf.risk || "—"}。此动作会改变矿机状态。`;
      if (!window.confirm(dialog)) return;
      let ack = false;
      if (pf.acknowledge_risk) {
        if (!window.confirm("该操作可能导致矿机暂时失联，请确认已了解风险并具备现场恢复条件。")) return;
        ack = true;
      }
      const created = await api("/api/fleet-control/operations", "POST", {
        agent_id: m.agent_id,
        action,
        targets: [m.ip],
        idempotency_key: randomKey(),
        params: null,
        confirmation_phrase: "",
        acknowledge_risk: ack,
      });
      if (!created.ok) throw new Error(asError(created, "创建群控任务失败"));
      S.detail = null;
      trackOperation(created.operation || { id: created.id || "", action, state: "queued" });
      await loadOverview().catch(() => {});
    } catch (err) {
      toast(err.message || "创建任务失败", true);
    } finally {
      S.busy = false;
      renderMiners();
    }
  }

  function renderOps() {
    const body = $("fcOpsBody");
    if (!S.ops.length) {
      body.innerHTML = `<tr><td colspan="7" class="stat-label">暂无群控任务。</td></tr>`;
    } else {
      body.innerHTML = S.ops.map((op) => {
        const sum = op.summary || {};
        const progress = (op.state === "queued" || op.state === "waiting_confirmation") ? "待派发" :
          `${num(sum.ok)} / ${num(sum.total)} 成功${sum.failed ? ` · ${num(sum.failed)} 失败` : ""}${sum.skipped ? ` · ${num(sum.skipped)} 跳过` : ""}`;
        return `<tr>
          <td class="mono">${esc(op.id)}<div class="stat-label">${esc(op.action)}</div></td>
          <td>${esc(op.site_name || "—")}<div class="stat-label">${esc(op.agent_name || op.agent_id)}</div></td>
          <td>${stateBadge(op.state)}</td>
          <td class="nums">${esc(progress)}</td>
          <td class="nums">${esc(stamp(op.created_at_ts))}<div class="stat-label">到期 ${esc(stamp(op.expires_at_ts))}</div></td>
          <td class="nums">${esc(stamp(op.ended_at_ts, "—"))}</td>
          <td><button class="btn-sm" data-fc-op-detail="${esc(op.id)}">详情</button>${op.state === "waiting_confirmation" ? ` <button class="btn-sm btn-primary" data-fc-op-confirm="${esc(op.id)}">确认</button>` : ""}${op.state === "queued" || op.state === "waiting_confirmation" ? ` <button class="btn-sm btn-danger" data-fc-op-cancel="${esc(op.id)}">取消</button>` : ""}</td>
        </tr>`;
      }).join("");
    }
    if (S.detail) renderOpDetail();
  }

  function renderOpDetail() {
    const box = $("fcOpDetail");
    const op = S.detail;
    if (!op) { box.classList.add("hidden"); return; }
    box.classList.remove("hidden");
    $("fcOpDetailTitle").textContent = `${actionLabel[op.action] || op.action}任务 ${op.id}`;
    $("fcOpDetailMeta").textContent = `${op.site_name || ""} / ${op.agent_name || op.agent_id} · ${stateMeta[op.state] ? stateMeta[op.state][0] : op.state} · 创建 ${stamp(op.created_at_ts)} · 到期 ${stamp(op.expires_at_ts)}`;
    const targets = (op.targets || []).map((ip) => `<span class="badge b-gray mono">${esc(ip)}</span>`).join(" ");
    const rows = (op.results || []).map((r) => `<tr><td class="mono">${esc(r.ip)}</td><td>${esc(resultLabel(r.status))}</td><td class="mono">${esc(r.code || "—")}</td><td>${esc(r.message || "—")}</td></tr>`).join("");
    const err = op.error ? `<div class="stat-label" style="color:var(--red)">${esc(op.error_code || "")} · ${esc(op.error)}</div>` : "";
    const safeParams = op.params_preview || op.params;
    const paramsText = safeParams ? JSON.stringify(safeParams) : "—";
    $("fcOpDetailBody").innerHTML = `
      ${err}
      <div class="stat-label" style="margin:8px 0">动作：${esc(actionLabel[op.action] || op.action)} · 风险：${esc(op.risk || "—")} · 目标（${(op.targets || []).length} 台）：${targets}</div>
      <div class="stat-label mono" style="margin:8px 0">参数预览：${esc(paramsText)}</div>
      <div class="table-wrap"><table>
        <thead><tr><th>目标 IP</th><th>结果</th><th>代码</th><th>说明</th></tr></thead>
        <tbody>${rows || `<tr><td colspan="4" class="stat-label">尚无逐台结果。</td></tr>`}</tbody>
      </table></div>
      <div class="stat-label" style="margin-top:8px">派发 ${esc(stamp(op.dispatched_at_ts, "未派发"))} · 开始 ${esc(stamp(op.started_at_ts, "未开始"))} · 结束 ${esc(stamp(op.ended_at_ts, "—"))} · 投递尝试 ${num(op.delivery_attempts || 0)} 次</div>`;
  }

  function renderAudit() {
    const body = $("fcAuditBody");
    if (!S.audit.length) {
      body.innerHTML = `<tr><td colspan="6" class="stat-label">暂无审计事件。</td></tr>`;
      return;
    }
    body.innerHTML = S.audit.map((ev) => `<tr>
      <td class="nums">${esc(stamp(ev.ts))}</td>
      <td>${esc(ev.actor || "—")}</td>
      <td>${esc(kindMeta[ev.kind] || ev.kind || "—")}</td>
      <td class="mono">${esc(ev.agent_id || ev.site_id || "—")}</td>
      <td class="mono">${esc(ev.operation_id || "—")}</td>
      <td>${esc(ev.outcome || "—")}${ev.message ? `<div class="stat-label">${esc(ev.message)}</div>` : ""}</td>
    </tr>`).join("");
  }

  async function loadOverview() {
    const [d, settings] = await Promise.all([
      api("/api/fleet-control/overview"),
      api("/api/fleet-control/settings"),
    ]);
    if (!d.ok) throw new Error(asError(d, "加载群控概览失败"));
    if (!settings.ok) throw new Error(asError(settings, "加载群控安全开关失败"));
    S.settings = settings.settings || {};
    $("fcNetworkSwitch").checked = !!S.settings.network_control_enabled;
    $("fcMaintEnabled").checked = !!S.settings.maintenance_window_enabled;
    $("fcMaintStart").value = S.settings.maintenance_window_start || "";
    $("fcMaintEnd").value = S.settings.maintenance_window_end || "";
    applyOverview(d.overview || {});
  }
  async function loadAgents() {
    const d = await api("/api/fleet-control/agents");
    if (!d.ok) throw new Error(asError(d, "加载站点代理失败"));
    S.agents = d.agents || [];
    renderAgents();
  }
  async function loadMiners() {
    const q = new URLSearchParams();
    q.set("page", String(S.page));
    q.set("page_size", String(S.pageSize));
    q.set("sort", $("fcMinerSort").value);
    q.set("order", $("fcMinerOrder").value);
    q.set("pin_mismatch", S.pinMismatch ? "1" : "0");
    if ($("fcMinerStatus").value) q.set("status", $("fcMinerStatus").value);
    if ($("fcMinerWritable").value) q.set("writable", $("fcMinerWritable").value);
    if ($("fcMinerAgent").value) q.set("agent", $("fcMinerAgent").value);
    if ($("fcMinerSearch").value.trim()) q.set("q", $("fcMinerSearch").value.trim());
    const d = await api("/api/fleet-control/miners?" + q.toString());
    if (!d.ok) throw new Error(asError(d, "加载库存失败"));
    S.miners = d.miners || [];
    S.minersTotal = Number(d.total || 0);
    syncBrandOptions();
    updateLastSync();
    renderMiners();
  }
  async function loadOps() {
    const d = await api("/api/fleet-control/operations?page=1&page_size=100");
    if (!d.ok) throw new Error(asError(d, "加载任务失败"));
    S.ops = d.operations || [];
    renderOps();
  }
  async function loadAudit() {
    const d = await api("/api/fleet-control/audit?limit=200");
    if (!d.ok) throw new Error(asError(d, "加载审计失败"));
    S.audit = d.events || [];
    renderAudit();
  }
  async function loadCatalog() {
    const d = await api("/api/fleet-control/pool-presets");
    if (!d.ok) throw new Error(asError(d, "加载常用矿池目录失败"));
    S.catalog = { presets: d.presets || [], farm_coins: d.farm_coins || {}, defaults: d.defaults || [] };
  }

  async function loadSub() {
    if (S.sub === "agents") await loadAgents();
    else if (S.sub === "miners") { await loadAgents(); await loadMiners(); }
    else if (S.sub === "ops") await loadOps();
    else if (S.sub === "faults") { if (typeof window.loadFaults === "function") await window.loadFaults(true); }
    else if (S.sub === "audit") await loadAudit();
  }
  async function reloadAll(manual) {
    if (S.busy) return;
    S.busy = true;
    try {
      await loadOverview();
      await loadSub();
      updateLastSync();
      if (manual) toast("群控数据已刷新");
    } catch (e) {
      toast(e.message || "加载群控数据失败", true);
    } finally {
      S.busy = false;
      renderMiners();
    }
  }
  function showSub(sub) {
    if (!FC_VALID_SUBS.includes(sub)) sub = "miners";
    if (sub !== "ops" && S.detail) {
      S.detail = null;
      renderOpDetail();
    }
    S.sub = sub;
    saveSub(sub);
    document.querySelectorAll("[data-fc-sub]").forEach((b) => b.classList.toggle("active", b.dataset.fcSub === sub));
    document.querySelectorAll("[data-fc-panel]").forEach((p) => p.classList.toggle("hidden", p.dataset.fcPanel !== sub));
    if (S.initialized) loadSub().catch((e) => toast(e.message || "加载失败", true));
  }

  function closeSafetyModal() {
    $("fcSafetyModal").classList.add("hidden");
  }

  function closeOpDetail() {
    S.detail = null;
    renderOpDetail();
  }

  async function exportCsv() {
    try {
      const headers = {};
      if (typeof authToken !== "undefined" && authToken) headers.Authorization = "Bearer " + authToken;
      const res = await fetch(apiURL("/api/fleet-control/export.csv"), { headers });
      if (!res.ok) throw new Error("导出请求失败（HTTP " + res.status + "）");
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "aerotunnel-fleet-control.csv";
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1500);
      toast("库存 CSV 已生成并下载（仅白名单字段，不访问矿机）");
    } catch (err) {
      toast(err.message || "库存 CSV 导出失败", true);
    }
  }

  function bindMobileMoreMenu() {
    var btn = $("fcMoreBtn");
    var menu = $("fcMoreMenu");
    if (!btn || !menu) return;
    var close = function () { menu.classList.add("hidden"); btn.setAttribute("aria-expanded", "false"); };
    btn.addEventListener("click", function (e) {
      e.stopPropagation();
      var open = menu.classList.contains("hidden");
      menu.classList.toggle("hidden", !open);
      btn.setAttribute("aria-expanded", open ? "true" : "false");
    });
    menu.addEventListener("click", function (e) {
      var item = e.target.closest("[data-fc-more-trigger]");
      if (!item) return;
      close();
      var target = $(item.getAttribute("data-fc-more-trigger"));
      if (target) target.click();
    });
    document.addEventListener("click", function (e) {
      if (!menu.contains(e.target) && e.target !== btn) close();
    });
  }

  function bind() {
    document.querySelectorAll("[data-fc-sub]").forEach((b) => { b.addEventListener("click", () => showSub(b.dataset.fcSub)); });
    const minersThead = document.querySelector("#fcMinersTable thead");
    if (minersThead) {
      minersThead.addEventListener("click", (e) => {
        const th = e.target.closest("th[data-fc-sort]");
        if (!th) return;
        applyMinerSort(th.getAttribute("data-fc-sort"));
      });
      minersThead.addEventListener("keydown", (e) => {
        if (e.key !== "Enter" && e.key !== " ") return;
        const th = e.target.closest("th[data-fc-sort]");
        if (!th) return;
        e.preventDefault();
        applyMinerSort(th.getAttribute("data-fc-sort"));
      });
    }
    if ($("fcEnrollJumpBtn")) {
      $("fcEnrollJumpBtn").addEventListener("click", () => {
        showSub("agents");
        setTimeout(() => { if ($("fcSiteName")) $("fcSiteName").focus(); }, 60);
      });
    }
    if ($("fcSitePickerBtn") && $("fcSitePickerMenu")) {
      $("fcSitePickerBtn").addEventListener("click", (e) => {
        e.stopPropagation();
        const menu = $("fcSitePickerMenu");
        const willOpen = menu.classList.contains("hidden");
        menu.classList.toggle("hidden", !willOpen);
        $("fcSitePickerBtn").setAttribute("aria-expanded", willOpen ? "true" : "false");
      });
      $("fcSitePickerMenu").addEventListener("click", (e) => {
        const opt = e.target.closest("[data-fc-site-val]");
        if (!opt) return;
        $("fcMinerAgent").value = opt.dataset.fcSiteVal || "";
        renderSitePicker();
        closeSitePicker();
        $("fcMinerAgent").dispatchEvent(new Event("change"));
      });
      document.addEventListener("click", (e) => {
        const picker = $("fcSitePicker");
        if (picker && !picker.contains(e.target)) closeSitePicker();
      });
    }
    if ($("fcSelectZeroBtn")) $("fcSelectZeroBtn").addEventListener("click", selectAllZeroMiners);
    if ($("fcClearSelBtn")) $("fcClearSelBtn").addEventListener("click", () => { S.selected.clear(); renderMiners(); });
    if ($("fcMinerMoreClose")) $("fcMinerMoreClose").addEventListener("click", closeMinerMoreModal);
    if ($("fcMinerMoreModal")) {
      $("fcMinerMoreModal").addEventListener("click", (e) => {
        if (e.target === e.currentTarget || e.target.id === "fcMinerMoreDone") { closeMinerMoreModal(); return; }
        const actBtn = e.target.closest("[data-fc-more-act]");
        if (!actBtn) return;
        const m = S.miners.find((x) => minerKey(x) === actBtn.dataset.fcMoreKey) || S.moreMiner;
        const act = actBtn.dataset.fcMoreAct;
        closeMinerMoreModal();
        if (!m) return;
        if (act === "reboot") runSingleMinerAction(m, "reboot");
        else if (act === "locate") runSingleMinerAction(m, "blink_on");
        else if (act === "pool") openPoolDialog([m]);
        else if (act === "ip") openNetDialog([m]);
      });
    }
    $("fcRefreshBtn").addEventListener("click", () => reloadAll(true));
    if ($("fcBrandChips")) {
      $("fcBrandChips").addEventListener("click", (e) => {
        const chip = e.target.closest("[data-fc-brand]");
        if (!chip) return;
        if ($("fcMinerBrand")) $("fcMinerBrand").value = chip.dataset.fcBrand || "";
        $("fcBrandChips").querySelectorAll(".fc-model-chip").forEach((el) => el.classList.toggle("active", el === chip));
        renderMiners();
      });
    }
    if ($("fcScanBtn")) {
      $("fcScanBtn").addEventListener("click", () => {
        if ($("fcActionSelect")) $("fcActionSelect").value = "scan";
        syncRunBtn();
        const runBtn = $("fcRefreshSelBtn");
        if (runBtn && !runBtn.disabled) runBtn.click();
        else toast("当前没有在线且未撤销的站点代理可执行扫描", true);
      });
    }
    if ($("fcPwdQuickBtn")) {
      $("fcPwdQuickBtn").addEventListener("click", () => toast("默认密码与免密后台保存在站点客户端本地控制台「矿机群控 → 默认密码」；服务端不下发或保存矿机登录密码。"));
    }
    if ($("fcCfgBtn")) {
      $("fcCfgBtn").addEventListener("click", () => toast("网段设置保存在站点客户端本地控制台「矿机群控 → 网段设置」；服务端仅下发受控扫描任务。"));
    }
    if ($("fcToolbarRefreshSelBtn")) {
      $("fcToolbarRefreshSelBtn").addEventListener("click", () => {
        if (!S.selected.size) return toast("请先勾选矿机", true);
        if ($("fcActionSelect")) $("fcActionSelect").value = "refresh";
        syncRunBtn();
        const runBtn = $("fcRefreshSelBtn");
        if (runBtn) runBtn.click();
      });
    }
    if ($("fcDensityBtn")) {
      $("fcDensityBtn").addEventListener("click", () => {
        S.compact = !S.compact;
        try { localStorage.setItem("aero_server_fleet_density", S.compact ? "compact" : "comfortable"); } catch (err) {}
        applyServerDensity();
      });
    }
    const renderColsModal = () => {
      const grid = $("fcColsGrid");
      if (!grid) return;
      grid.innerHTML = FC_COLUMN_DEFS.map((c) => {
        const checked = S.visibleCols.has(c.key) ? " checked" : "";
        const locked = c.locked ? " disabled" : "";
        return `<label class="fc-col-option${c.locked ? " is-locked" : ""}"><input type="checkbox" data-fc-col-toggle="${esc(c.key)}"${checked}${locked} /><span><span class="fc-col-option-name">${esc(c.label)}</span><span class="fc-col-option-hint">${esc(c.hint)}</span></span></label>`;
      }).join("");
    };
    if ($("fcColumnsBtn")) {
      $("fcColumnsBtn").addEventListener("click", () => {
        syncMismatchPinUI();
        renderColsModal();
        $("fcColumnsModal").classList.remove("hidden");
      });
    }
    if ($("fcMismatchPinBtn")) {
      $("fcMismatchPinBtn").addEventListener("click", () => setMismatchPin(!S.pinMismatch));
    }
    if ($("fcMismatchPinChk")) {
      $("fcMismatchPinChk").addEventListener("change", (e) => setMismatchPin(!!e.target.checked));
    }
    syncMismatchPinUI();
    if ($("fcColumnsClose")) $("fcColumnsClose").addEventListener("click", () => $("fcColumnsModal").classList.add("hidden"));
    if ($("fcColsDone")) $("fcColsDone").addEventListener("click", () => $("fcColumnsModal").classList.add("hidden"));
    if ($("fcColumnsModal")) {
      $("fcColumnsModal").addEventListener("click", (e) => {
        if (e.target === e.currentTarget) e.currentTarget.classList.add("hidden");
      });
    }
    if ($("fcColsGrid")) {
      $("fcColsGrid").addEventListener("change", (e) => {
        const cb = e.target.closest("[data-fc-col-toggle]");
        if (!cb) return;
        const key = cb.dataset.fcColToggle;
        if (cb.checked) S.visibleCols.add(key);
        else S.visibleCols.delete(key);
        FC_COLUMN_DEFS.forEach((c) => { if (c.locked) S.visibleCols.add(c.key); });
        try { localStorage.setItem(FC_COLUMN_STORAGE, JSON.stringify(Array.from(S.visibleCols))); } catch (err) {}
        applyServerColumnVisibility();
      });
    }
    if ($("fcColsReset")) {
      $("fcColsReset").addEventListener("click", () => {
        S.visibleCols = new Set(FC_DEFAULT_COLUMNS);
        try { localStorage.setItem(FC_COLUMN_STORAGE, JSON.stringify(Array.from(S.visibleCols))); } catch (err) {}
        renderColsModal();
        applyServerColumnVisibility();
      });
    }
    $("fcSafetyBtn").addEventListener("click", async () => {
      try {
        await loadOverview();
      } catch (err) {
        toast(err.message || "加载群控安全设置失败", true);
        return;
      }
      $("fcSafetyModal").classList.remove("hidden");
    });
    $("fcSafetyCloseBtn").addEventListener("click", closeSafetyModal);
    $("fcSafetyModal").addEventListener("click", (e) => {
      if (e.target === e.currentTarget) closeSafetyModal();
    });
    $("fcOpDetail").addEventListener("click", (e) => {
      if (e.target === e.currentTarget) closeOpDetail();
    });
    document.addEventListener("keydown", (e) => {
      if (e.key !== "Escape") return;
      closeSitePicker();
      if ($("fcColumnsModal") && !$("fcColumnsModal").classList.contains("hidden")) $("fcColumnsModal").classList.add("hidden");
      else if ($("fcMinerMoreModal") && !$("fcMinerMoreModal").classList.contains("hidden")) closeMinerMoreModal();
      else if (!$("fcTaskModal").classList.contains("hidden")) dismissTaskModal();
      else if (!$("fcSafetyModal").classList.contains("hidden")) closeSafetyModal();
      else if (!$("fcOpDetail").classList.contains("hidden")) closeOpDetail();
    });
    if ($("fcExportBtn")) $("fcExportBtn").addEventListener("click", exportCsv);
    if ($("fcCsvBtn")) $("fcCsvBtn").addEventListener("click", exportCsv);
    $("fcNetworkSwitch").addEventListener("change", async (e) => {
      const wanted = !!e.target.checked;
      if (wanted && !window.confirm("远程修改矿机网络/IP 可能导致矿机暂时失联。必须先确认站点已具备现场恢复条件；站点本地开关也必须单独开启。是否开启服务端高风险开关？")) {
        e.target.checked = false;
        return;
      }
      try {
        const d = await api("/api/fleet-control/settings", "POST", { network_control_enabled: wanted });
        if (!d.ok) throw new Error(asError(d, "保存网络配置开关失败"));
        S.settings = d.settings || {};
        e.target.checked = !!S.settings.network_control_enabled;
        toast(wanted ? "服务端网络/IP 高风险开关已开启（站点本地仍须单独开启）" : "服务端网络/IP 高风险开关已关闭");
      } catch (err) {
        e.target.checked = !wanted;
        toast(err.message || "保存网络配置开关失败", true);
      }
    });
    $("fcMaintSave").addEventListener("click", async () => {
      const enabled = $("fcMaintEnabled").checked;
      const start = $("fcMaintStart").value;
      const end = $("fcMaintEnd").value;
      if (enabled && (!start || !end)) return toast("启用维护窗口时必须填写开始与结束时间", true);
      if (enabled && start === end) return toast("维护窗口开始与结束时间不能相同", true);
      try {
        const d = await api("/api/fleet-control/settings", "POST", {
          maintenance_window_enabled: enabled, maintenance_window_start: start, maintenance_window_end: end,
        });
        if (!d.ok) throw new Error(asError(d, "保存维护窗口失败"));
        S.settings = d.settings || {};
        $("fcNetworkSwitch").checked = !!S.settings.network_control_enabled;
        $("fcMaintEnabled").checked = !!S.settings.maintenance_window_enabled;
        $("fcMaintStart").value = S.settings.maintenance_window_start || "";
        $("fcMaintEnd").value = S.settings.maintenance_window_end || "";
        toast(enabled ? "维护窗口已保存（服务器本地时间；不会自动创建或重试任务）" : "维护窗口已关闭");
      } catch (err) { toast(err.message || "保存维护窗口失败", true); }
    });
    $("fcEnrollForm").addEventListener("submit", async (e) => {
      e.preventDefault();
      if (S.busy) return;
      S.busy = true;
      try {
        const d = await api("/api/fleet-control/agents/enroll-token", "POST", {
          site_name: $("fcSiteName").value.trim(),
          ttl_sec: Number($("fcTokenTTL").value || 600),
        });
        if (!d.ok) throw new Error(asError(d, "生成接入码失败"));
        $("fcTokenValue").textContent = d.token;
        $("fcTokenMeta").textContent = `站点 ${d.site_id} · 有效至 ${stamp(d.expires_at_ts)} · 仅显示一次，仅存哈希`;
        $("fcTokenBox").classList.remove("hidden");
        await loadOverview();
        await loadAgents();
        toast("一次性接入码已生成");
      } catch (err) {
        toast(err.message || "生成接入码失败", true);
      } finally { S.busy = false; renderMiners(); }
    });
    $("fcAgentsBody").addEventListener("click", async (e) => {
      const purgeBtn = e.target.closest("[data-fc-purge-agent]");
      if (purgeBtn) {
        const a = S.agents.find((x) => x.agent_id === purgeBtn.dataset.fcPurgeAgent);
        if (!a) return;
        if (!window.confirm(`确认清理已撤销代理「${a.site_name || "未命名矿场"} / ${a.name || a.agent_id}」的记录和缓存库存？不会影响其他矿场。`)) return;
        try {
          const d = await api("/api/fleet-control/agents/" + encodeURIComponent(a.agent_id) + "/purge", "POST", {});
          if (!d.ok) throw new Error(asError(d, "清理撤销记录失败"));
          toast("已清理撤销代理记录及缓存库存");
          await reloadAll(false);
        } catch (err) { toast(err.message || "清理撤销记录失败", true); }
        return;
      }
      const btn = e.target.closest("[data-fc-revoke]");
      if (!btn) return;
      const a = S.agents.find((x) => x.agent_id === btn.dataset.fcRevoke);
      if (!a || !window.confirm(`确认撤销「${a.site_name || ""} / ${a.name || a.agent_id}」？撤销后该代理必须重新纳管。`)) return;
      try {
        const d = await api("/api/fleet-control/agents/" + encodeURIComponent(a.agent_id) + "/revoke", "POST", {});
        if (!d.ok) throw new Error(asError(d, "撤销失败"));
        toast("代理凭据已撤销");
        await reloadAll(false);
      } catch (err) { toast(err.message || "撤销失败", true); }
    });
    if ($("fcCheckAll")) {
      $("fcCheckAll").addEventListener("change", (e) => {
        const want = !!e.target.checked;
        if (!want) { S.selected.clear(); renderMiners(); return; }
        const rows = filteredMiners().filter((m) => !!m.can_refresh && !!m.agent_online && !m.agent_revoked);
        if (!rows.length) { e.target.checked = false; toast("当前列表没有可选的矿机", true); return; }
        let targetAgentId = rows[0].agent_id;
        if (S.selected.size) {
          const existing = S.miners.find((x) => S.selected.has(minerKey(x)));
          if (existing) targetAgentId = existing.agent_id;
        }
        const picked = rows.filter((m) => m.agent_id === targetAgentId).slice(0, 100);
        S.selected.clear();
        for (const m of picked) S.selected.add(minerKey(m));
        renderMiners();
        if (new Set(rows.map((m) => m.agent_id)).size > 1) toast(`同一任务只能选择一个站点代理，已勾选 ${picked.length} 台`);
      });
    }
    const handleMinerCheckChange = (e) => {
      const cb = e.target.closest("input[data-fc-miner-key]");
      if (!cb) return;
      const key = cb.dataset.fcMinerKey;
      const m = S.miners.find((x) => minerKey(x) === key);
      if (!m) { renderMiners(); return; }
      if (cb.checked) {
        if (!m.can_refresh || !m.agent_online || m.agent_revoked) {
          cb.checked = false;
          renderMiners();
          return;
        }
        const first = S.selected.size ? S.miners.find((x) => S.selected.has(minerKey(x))) : null;
        if (first && first.agent_id !== m.agent_id) {
          cb.checked = false;
          toast("一次群控任务只能选择一个站点代理名下的矿机", true);
          return;
        }
        if (S.selected.size >= 100 && !S.selected.has(key)) {
          cb.checked = false;
          toast("每次任务最多选择 100 台矿机", true);
          return;
        }
        S.selected.add(key);
      } else S.selected.delete(key);
      renderMiners();
    };
    const handleMinerClick = (e) => {
      const grp = e.target.closest("[data-fc-group]");
      if (grp) {
        const key = grp.dataset.fcGroup;
        if (key) {
          if (S.collapsedGroups.has(key)) S.collapsedGroups.delete(key);
          else S.collapsedGroups.add(key);
          renderMiners();
        }
        return;
      }
      const br = e.target.closest("[data-fc-row-reboot]");
      if (br) {
        const m = S.miners.find((x) => minerKey(x) === br.dataset.fcRowReboot);
        if (m) runSingleMinerAction(m, "reboot");
        return;
      }
      const bl = e.target.closest("[data-fc-row-locate]");
      if (bl) {
        const m = S.miners.find((x) => minerKey(x) === bl.dataset.fcRowLocate);
        if (m) runSingleMinerAction(m, "blink_on");
        return;
      }
      const bp = e.target.closest("[data-fc-row-pool]");
      if (bp) {
        const m = S.miners.find((x) => minerKey(x) === bp.dataset.fcRowPool);
        if (m) openPoolDialog([m]);
        return;
      }
      const bn = e.target.closest("[data-fc-row-net]");
      if (bn) {
        const m = S.miners.find((x) => minerKey(x) === bn.dataset.fcRowNet);
        if (m) openNetDialog([m]);
        return;
      }
      const bm = e.target.closest("[data-fc-row-more]");
      if (bm) {
        const m = S.miners.find((x) => minerKey(x) === bm.dataset.fcRowMore);
        if (m) openMinerMoreModal(m);
        return;
      }
      if (e.target.closest("button,input,a,label,select,textarea")) return;
      const rowEl = e.target.closest("[data-fc-miner-row]");
      if (rowEl) {
        const m = S.miners.find((x) => minerKey(x) === rowEl.dataset.fcMinerRow);
        if (m) openMinerMoreModal(m);
      }
    };
    ["fcMinersBody", "fcMinersCards"].forEach((id) => {
      const el = $(id);
      if (!el) return;
      el.addEventListener("change", handleMinerCheckChange);
      el.addEventListener("click", handleMinerClick);
    });
    const applyFilter = () => {
      S.selected.clear();
      S.page = 1;
      renderSitePicker();
      updateFilterCount();
      loadMiners().catch((e) => toast(e.message || "加载失败", true));
    };
    const openFilter = () => {
      $("fcFilterPanel").classList.add("mobile-open");
      $("fcFilterBackdrop").classList.remove("hidden");
    };
    const closeFilter = () => {
      $("fcFilterPanel").classList.remove("mobile-open");
      $("fcFilterBackdrop").classList.add("hidden");
    };
    const updateFilterCount = () => {
      let n = 0;
      if ($("fcMinerAgent").value) n++;
      if ($("fcMinerStatus").value) n++;
      if ($("fcMinerBrand") && $("fcMinerBrand").value) n++;
      if ($("fcMinerWritable").value) n++;
      if ($("fcMinerSort").value !== "ip") n++;
      if ($("fcMinerOrder").value !== "asc") n++;
      const badge = $("fcFilterCount");
      if (!badge) return;
      badge.textContent = String(n);
      badge.classList.toggle("hidden", n === 0);
    };
    if ($("fcMobileFilterBtn")) $("fcMobileFilterBtn").addEventListener("click", openFilter);
    if ($("fcFilterClose")) $("fcFilterClose").addEventListener("click", closeFilter);
    if ($("fcFilterBackdrop")) $("fcFilterBackdrop").addEventListener("click", closeFilter);
    if ($("fcFilterApply")) $("fcFilterApply").addEventListener("click", () => { applyFilter(); closeFilter(); });
    if ($("fcFilterReset")) $("fcFilterReset").addEventListener("click", () => {
      $("fcMinerAgent").value = "";
      $("fcMinerStatus").value = "";
      if ($("fcMinerBrand")) $("fcMinerBrand").value = "";
      $("fcMinerWritable").value = "";
      $("fcMinerSort").value = "ip";
      $("fcMinerOrder").value = "asc";
      applyFilter();
    });
    let searchTimer = null;
    $("fcMinerSearch").addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); clearTimeout(searchTimer); applyFilter(); } });
    $("fcMinerSearch").addEventListener("input", () => {
      clearTimeout(searchTimer);
      searchTimer = setTimeout(() => applyFilter(), 320);
    });
    if ($("fcMinerBrand")) $("fcMinerBrand").addEventListener("change", () => { updateFilterCount(); renderMiners(); });
    ["fcMinerStatus", "fcMinerWritable", "fcMinerAgent", "fcMinerSort", "fcMinerOrder"].forEach((id) => {
      $(id).addEventListener("change", applyFilter);
    });
    updateFilterCount();
    $("fcMinerPrev").addEventListener("click", () => { if (S.page > 1) { S.page--; S.selected.clear(); loadMiners().catch((e) => toast(e.message, true)); } });
    $("fcMinerNext").addEventListener("click", () => {
      if (S.page * S.pageSize < S.minersTotal) { S.page++; S.selected.clear(); loadMiners().catch((e) => toast(e.message, true)); }
    });
    if ($("fcActionSelect")) $("fcActionSelect").addEventListener("change", syncRunBtn);
    $("fcRefreshSelBtn").addEventListener("click", async () => {
      if (S.busy) return;
      const rows = S.miners.filter((m) => S.selected.has(minerKey(m)));
      const agentIDs = Array.from(new Set(rows.map((m) => m.agent_id)));
      const action = $("fcActionSelect").value;
      const label = actionLabel[action] || action;
      let targets = rows.map((m) => m.ip);
      let agentID = agentIDs.length === 1 ? agentIDs[0] : "";
      if (action === "scan") {
        if (!agentID) {
          const candidates = S.agents.filter((a) => a.online && !a.revoked);
          if (!candidates.length) return toast("当前没有在线且未撤销的站点代理可执行扫描", true);
          const listing = candidates.map((a, i) => `${i + 1}. ${a.name || a.agent_id}（${a.site_name || "—"}）`).join("\n");
          const picked = window.prompt("扫描不需要勾选矿机。请选择站点代理序号：\n" + listing, "1");
          if (picked === null) return;
          const idx = Number(picked.trim()) - 1;
          if (!Number.isInteger(idx) || idx < 0 || idx >= candidates.length) throw new Error("站点代理序号无效");
          agentID = candidates[idx].agent_id;
        }
        targets = [];
      } else {
        if (!S.selected.size) return toast("请先勾选矿机", true);
        if (agentIDs.length !== 1) return toast("一次任务只能选择一个站点代理", true);
        if (action === "diag" && targets.length !== 1) return toast("诊断包任务一次只能选择一台矿机", true);
      }
      if (action === "set_pools") { openPoolDialog(rows); return; }
      if (action === "set_network") { openNetDialog(rows); return; }
      S.busy = true;
      try {
        let params = null;
        if (action === "tag") {
          const value = window.prompt("请输入机位标签（最多 32 字，仅写入站点本地台账，不访问矿机控制接口）");
          if (value === null) return;
          const tag = value.trim();
          if (!tag) throw new Error("机位标签不能为空");
          if (Array.from(tag).length > 32) throw new Error("机位标签最多 32 字");
          params = { tag };
        } else if (action === "scan") {
          const rawSubnets = window.prompt("请输入要扫描的 IPv4/CIDR 网段，多个用逗号或空格分隔（最多 8 个）", "192.168.1.0/24");
          if (rawSubnets === null) return;
          const subnets = rawSubnets.split(/[\s,，]+/).map((x) => x.trim()).filter(Boolean);
          if (!subnets.length) throw new Error("请至少填写一个扫描网段");
          params = { subnets };
        } else if (action === "diag") {
          const symptom = window.prompt("症状简述（可选，最多 120 字；仅随任务下发到站点本机，不写服务端明文日志）", "");
          if (symptom === null) return;
          params = { symptom: symptom.trim() };
        }
        const pre = await api("/api/fleet-control/operations/preflight", "POST", { agent_id: agentID, action, targets, params });
        if (!pre.ok) throw new Error(asError(pre, "预检失败"));
        const pf = pre.preflight || {};
        if (!pf.eligible) {
          const skipped = (pf.skipped || []).slice(0, 3).map((s) => `${s.ip}：${s.error}`).join("\n");
          throw new Error((pf.blocked_error_message || "所选目标不满足执行条件") + (skipped ? "\n" + skipped : ""));
        }
        const dialog = action === "scan"
          ? "确认创建网段扫描任务？扫描仅使用站点已配置的局域网凭据，结果由站点本地执行器上报。"
          : action === "refresh"
          ? `确认对 ${pf.eligible_targets} 台矿机创建只读刷新任务？\n仅读取矿机状态，不修改矿池、功耗、网络或重启。`
          : `确认对 ${pf.eligible_targets} 台矿机执行「${label}」？\n风险等级：${pf.risk || "—"}。此动作会改变矿机状态。`;
        if (!window.confirm(dialog)) return;
        let phrase = "";
        let ack = false;
        if (pf.acknowledge_risk) {
          if (!window.confirm("该操作可能导致矿机暂时失联，请确认已了解风险并具备现场恢复条件。")) return;
          ack = true;
        }
        const created = await api("/api/fleet-control/operations", "POST", {
          agent_id: agentID, action, targets, idempotency_key: randomKey(),
          params, confirmation_phrase: phrase, acknowledge_risk: ack,
        });
        if (!created.ok) throw new Error(asError(created, "创建群控任务失败"));
        S.selected.clear();
        S.detail = null;
        trackOperation(created.operation || { id: created.id || "", action, state: "queued" });
        renderMiners();
        await loadOverview().catch(() => {});
      } catch (err) {
        toast(err.message || "创建任务失败", true);
      } finally { S.busy = false; renderMiners(); }
    });
    $("fcOpsBody").addEventListener("click", async (e) => {
      const detailBtn = e.target.closest("[data-fc-op-detail]");
      const cancelBtn = e.target.closest("[data-fc-op-cancel]");
      const confirmBtn = e.target.closest("[data-fc-op-confirm]");
      try {
        if (detailBtn) {
          const d = await api("/api/fleet-control/operations/" + encodeURIComponent(detailBtn.dataset.fcOpDetail));
          if (!d.ok) throw new Error(asError(d, "加载任务详情失败"));
          S.detail = d.operation;
          renderOpDetail();
        } else if (confirmBtn) {
          const op = S.ops.find((x) => x.id === confirmBtn.dataset.fcOpConfirm);
          if (!op) return;
          if (!window.confirm(`确认执行「${actionLabel[op.action] || op.action}」任务？`)) return;
          const phrase = op.confirmation_phrase || "";
          let ack = false;
          if (op.acknowledge_risk) {
            if (!window.confirm("该操作可能导致矿机暂时失联，确认已了解风险？")) return;
            ack = true;
          }
          const d = await api("/api/fleet-control/operations/" + encodeURIComponent(op.id) + "/confirm", "POST", { phrase, acknowledge_risk: ack });
          if (!d.ok) throw new Error(asError(d, "确认任务失败"));
          S.detail = null;
          renderOpDetail();
          trackOperation(d.operation || { id: op.id, action: op.action, state: "queued" });
          toast("任务已确认并进入排队");
          await reloadAll(false);
        } else if (cancelBtn) {
          if (!window.confirm("确认取消该尚未派发的群控任务？")) return;
          const d = await api("/api/fleet-control/operations/" + encodeURIComponent(cancelBtn.dataset.fcOpCancel) + "/cancel", "POST", {});
          if (!d.ok) throw new Error(asError(d, "取消任务失败"));
          S.detail = d.operation || null;
          toast("任务已取消");
          await reloadAll(false);
        }
      } catch (err) { toast(err.message || "操作失败", true); }
    });
    $("fcCloseOpDetailBtn").addEventListener("click", closeOpDetail);
    bindFleetDialogs();
    bindMobileMoreMenu();
    applyServerColumnVisibility();
    applyServerDensity();
    syncRunBtn();
  }

  const IPV4_RE = /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/;
  function showFcError(id, msg) {
    const el = $(id);
    if (!el) return;
    if (!msg) { el.classList.add("hidden"); el.textContent = ""; return; }
    el.classList.remove("hidden");
    el.textContent = msg;
  }
  function closeFcDialog(id) {
    const d = $(id);
    if (d && d.open) d.close();
  }
  function parseDNSList(raw) {
    return String(raw || "").split(/[\s,，;；]+/).map((s) => s.trim()).filter(Boolean);
  }

  /* ================= 修改矿池对话框 ================= */
  function poolEligible() {
    return (S.pool ? S.pool.targets : []).filter((m) => m.can_set_pools && m.agent_online && !m.agent_revoked);
  }
  function catalogCoins() {
    const seen = new Set();
    const out = [];
    for (const p of (S.catalog && S.catalog.presets) || []) {
      if (!p.coin || seen.has(p.coin)) continue;
      seen.add(p.coin);
      out.push(p.coin);
    }
    return out;
  }
  function presetsForCoin(coin) {
    return ((S.catalog && S.catalog.presets) || []).filter((p) => p.coin === coin);
  }
  function farmCount(coin) {
    return Number((S.catalog && S.catalog.farm_coins && S.catalog.farm_coins[coin]) || 0);
  }
  function defaultForCoin(coin) {
    return ((S.catalog && S.catalog.defaults) || []).find((d) => d.coin === coin) || null;
  }
  function expandPoolWorker(tpl, m) {
    const oct = String(m.ip || "").split(".");
    return String(tpl || "")
      .replace(/\{ip4\}/g, oct[3] || "0")
      .replace(/\{ip3\}/g, oct[2] || "0")
      .replace(/\{ip\}/g, m.ip || "")
      .replace(/\{tag\}/g, m.tag || "miner");
  }
  function renderPoolTargets() {
    if (!S.pool) return;
    const elig = poolEligible();
    const skipped = S.pool.targets.filter((m) => !elig.includes(m));
    $("fcPoolTargets").textContent = `已选 ${S.pool.targets.length} 台 · 可执行 ${elig.length} 台 · 跳过 ${skipped.length} 台` +
      (skipped.length ? `（${skipped.map((m) => m.ip).join("、")}：不支持修改矿池或离线）` : "");
  }
  function renderPoolTemplateOptions() {
    if (!S.pool) return;
    const agent = S.agents.find((a) => a.agent_id === S.pool.agentID) || {};
    const tpls = agent.pool_templates || [];
    $("fcPoolTemplate").innerHTML = tpls.length
      ? tpls.map((t) => `<option value="${esc(t.id)}">${esc(t.name)} (${esc(t.id)})</option>`).join("")
      : `<option value="">该站点尚未上报本地矿池模板</option>`;
    $("fcPoolTemplateHint").textContent = tpls.length
      ? "模板内的钱包与密码仅保存在矿场本地，不经服务端；执行时由客户端解析。"
      : "请切换至常用矿池或自定义参数，或在站点客户端本地控制台创建模板。";
  }
  function renderPoolCoins() {
    if (!S.pool) return;
    const coins = catalogCoins();
    $("fcPoolCoins").innerHTML = coins.map((c) => {
      const n = farmCount(c);
      return `<button type="button" class="btn-sm${S.pool.coin === c ? " active" : ""}" data-fc-pool-coin="${esc(c)}">${esc(c)}${n ? ` · 矿场 ${n} 台` : ""}</button>`;
    }).join("") || `<span class="fc-muted-note">暂无常用矿池目录，请使用自定义参数或站点本地模板。</span>`;
  }
  function renderPoolPresets() {
    if (!S.pool) return;
    const list = presetsForCoin(S.pool.coin);
    $("fcPoolPresets").innerHTML = list.map((p, idx) => `
      <button type="button" class="fc-preset-btn${S.pool.presetIdx === idx ? " active" : ""}" data-fc-pool-preset="${idx}">
        <b>${esc(p.name)}</b><code>${esc(p.url)}</code>
      </button>`).join("") || `<span class="fc-muted-note">暂无该币种常用矿池，请使用自定义参数或站点本地模板。</span>`;
  }
  function applyPoolCoin(coin, autoFill) {
    if (!S.pool) return;
    S.pool.coin = coin;
    S.pool.presetIdx = 0;
    renderPoolCoins();
    renderPoolPresets();
    const presets = presetsForCoin(coin);
    const preset = presets[0] || null;
    const n = farmCount(coin);
    const def = defaultForCoin(coin);
    const banner = $("fcPoolSmart");
    banner.classList.remove("hidden");
    if (n > 0) {
      banner.className = "fc-banner";
      banner.innerHTML = `检测到矿场已有 <b>${n}</b> 台 ${esc(coin)} 矿机，` +
        (def && def.url ? `已自动填入默认矿池与矿工名模板（密码不上传）。` : `已选择常用矿池地址，请补充矿工名模板。`);
    } else {
      banner.className = "fc-banner neutral";
      banner.innerHTML = `当前矿场暂无运行中的 ${esc(coin)} 矿机，已选用常用矿池地址作为起点，请确认矿工名模板后再提交。`;
    }
    if (autoFill) {
      if (def && def.url) {
        $("fcPoolUrl").value = def.url;
        $("fcPoolWorker").value = def.worker_template || "";
      } else if (preset) {
        $("fcPoolUrl").value = preset.url;
        $("fcPoolWorker").value = "";
      }
      $("fcPoolUrl2").value = "";
      $("fcPoolUrl3").value = "";
    }
    updatePoolGate();
  }
  function setPoolMode(mode) {
    if (!S.pool) return;
    S.pool.mode = ["preset", "template", "custom"].includes(mode) ? mode : "preset";
    document.querySelectorAll("[data-fc-pool-mode]").forEach((b) => b.classList.toggle("active", b.dataset.fcPoolMode === S.pool.mode));
    $("fcPoolPresetPane").classList.toggle("hidden", S.pool.mode !== "preset");
    $("fcPoolTemplatePane").classList.toggle("hidden", S.pool.mode !== "template");
    $("fcPoolFields").classList.toggle("hidden", S.pool.mode === "template");
    $("fcPoolSmart").classList.toggle("hidden", S.pool.mode !== "preset");
    updatePoolGate();
  }
  function updatePoolGate() {
    if (!S.pool) return;
    const elig = poolEligible();
    const worker = $("fcPoolWorker").value.trim();
    const url = $("fcPoolUrl").value.trim();
    if (S.pool.mode !== "template" && elig.length && worker) {
      const sample = elig.slice(0, 2).map((m) => `${m.ip} → ${expandPoolWorker(worker, m)}`).join(" | ");
      $("fcPoolWorkerPreview").textContent = `矿工名展开预览：${sample}${elig.length > 2 ? " 等" : ""}`;
    } else {
      $("fcPoolWorkerPreview").textContent = "";
    }
    let paramsReady = false;
    if (S.pool.mode === "template") {
      paramsReady = !!$("fcPoolTemplate").value;
      const tplName = $("fcPoolTemplate").selectedOptions && $("fcPoolTemplate").selectedOptions[0] ? $("fcPoolTemplate").selectedOptions[0].textContent : "未选择";
      $("fcPoolSummary").textContent = `方式：矿场本地模板（钱包/密码不离开矿场） · 模板：${tplName} · 目标：${elig.length} 台可执行`;
    } else {
      const urls = [url, $("fcPoolUrl2").value.trim(), $("fcPoolUrl3").value.trim()].filter(Boolean);
      paramsReady = urls.length > 0 && !!worker;
      $("fcPoolSummary").textContent = `方式：${S.pool.mode === "preset" ? "常用矿池" : "自定义参数"}（${S.pool.coin || "未选币种"}） · 目标：${elig.length} 台可执行 · 主矿池：${url || "未填写"} · 矿工模板：${worker || "未填写"} · 密码：${$("fcPoolPass").value ? "已填写（掩码，不回显）" : "未填写/留空"}`;
    }
    $("fcPoolSubmit").disabled = !(paramsReady && elig.length > 0 && !S.busy);
  }
  async function openPoolDialog(rows) {
    if (!rows || !rows.length) return toast("请先勾选矿机", true);
    const agentID = rows[0].agent_id;
    if (rows.some((m) => m.agent_id !== agentID)) return toast("一次任务只能选择一个站点代理", true);
    try {
      if (!S.catalog) await loadCatalog();
    } catch (e) {
      toast(e.message || "加载常用矿池目录失败，可使用自定义参数", true);
    }
    S.pool = { targets: rows.slice(), agentID, mode: "preset", coin: "", presetIdx: 0 };
    showFcError("fcPoolErr", "");
    $("fcPoolPass").value = "";
    $("fcPoolPass").type = "password";
    renderPoolTargets();
    renderPoolTemplateOptions();
    const agent = S.agents.find((a) => a.agent_id === agentID) || {};
    $("fcPoolSub").textContent = `目标矿场：${agent.site_name || "未命名矿场"}（${agent.name || agentID}）· 常用矿池 / 矿场本地模板 / 自定义参数`;
    const coins = catalogCoins();
    const targetCoins = rows.map((m) => m.coin).filter((c) => coins.includes(c));
    if (!coins.length) {
      S.pool.mode = "custom";
      setPoolMode("custom");
      renderPoolCoins();
    } else {
      const coin = targetCoins[0] || coins.find((c) => farmCount(c) > 0) || coins[0];
      setPoolMode("preset");
      applyPoolCoin(coin, true);
    }
    $("fcPoolDialog").showModal();
    updatePoolGate();
  }
  async function submitPoolDialog() {
    if (S.busy || !S.pool) return;
    showFcError("fcPoolErr", "");
    const rows = S.pool.targets;
    const elig = poolEligible();
    if (!elig.length) return showFcError("fcPoolErr", "所选矿机均不支持修改矿池或离线");
    let params;
    if (S.pool.mode === "template") {
      const templateID = $("fcPoolTemplate").value;
      if (!templateID) return showFcError("fcPoolErr", "请选择矿场本地矿池模板");
      params = { template_id: templateID };
    } else {
      const worker = $("fcPoolWorker").value.trim();
      const pass = $("fcPoolPass").value;
      const urls = [$("fcPoolUrl").value.trim(), $("fcPoolUrl2").value.trim(), $("fcPoolUrl3").value.trim()].filter(Boolean);
      if (!urls.length) return showFcError("fcPoolErr", "请填写主矿池 URL");
      if (!worker) return showFcError("fcPoolErr", "请填写矿工名模板（例如 钱包.{ip4}）");
      params = { pools: urls.map((u) => ({ url: u, user_template: worker, pass })) };
    }
    try {
      S.busy = true;
      $("fcPoolSubmit").disabled = true;
      const agentID = S.pool.agentID;
      const targets = rows.map((m) => m.ip);
      const pre = await api("/api/fleet-control/operations/preflight", "POST", { agent_id: agentID, action: "set_pools", targets, params });
      if (!pre.ok) throw new Error(asError(pre, "预检失败"));
      const pf = pre.preflight || {};
      if (!pf.eligible) {
        const skipped = (pf.skipped || []).slice(0, 3).map((s) => `${s.ip}：${s.error}`).join("；");
        throw new Error((pf.blocked_error_message || "所选目标不满足执行条件") + (skipped ? "；" + skipped : ""));
      }
      const created = await api("/api/fleet-control/operations", "POST", {
        agent_id: agentID, action: "set_pools", targets, idempotency_key: randomKey(),
        params, confirmation_phrase: "", acknowledge_risk: false,
      });
      if (!created.ok) throw new Error(asError(created, "创建修改矿池任务失败"));
      $("fcPoolPass").value = "";
      closeFcDialog("fcPoolDialog");
      S.selected.clear();
      S.detail = null;
      trackOperation(created.operation || { id: created.id || "", action: "set_pools", state: "queued" });
      renderMiners();
      await loadOverview().catch(() => {});
    } catch (err) {
      showFcError("fcPoolErr", err.message || "提交失败");
      toast(err.message || "创建任务失败", true);
    } finally {
      S.busy = false;
      updatePoolGate();
      renderMiners();
    }
  }

  /* ================= 设置固定 IP / 网络配置对话框 ================= */
  function netEligible() {
    return (S.net ? S.net.rows : []).filter((m) => m.can_set_network && m.agent_online && !m.agent_revoked);
  }
  function renderNetGates() {
    if (!S.net) return;
    const srvOn = !!(S.settings && S.settings.network_control_enabled);
    const elig = netEligible();
    $("fcNetGates").innerHTML = `<h4>安全门禁状态</h4>
      <div class="row" style="gap:8px;flex-wrap:wrap">
        <span class="badge ${srvOn ? "b-green" : "b-red"}">服务端高风险网络开关：${srvOn ? "已开启" : "已关闭"}</span>
        <span class="badge ${elig.length ? "b-green" : "b-red"}">目标网络可写：${elig.length}/${S.net.rows.length} 台（由站点本地开关与品牌能力决定）</span>
      </div>
      <div class="fc-muted-note" style="margin-top:6px">必须同时满足：服务端开关开启 + 站点客户端本地允许远程修改网络 + 目标品牌支持；执行器最终裁决。</div>`;
  }
  function renderNetTargets() {
    if (!S.net) return;
    const elig = netEligible();
    const skipped = S.net.rows.filter((m) => !elig.includes(m));
    $("fcNetTargets").textContent = `已选 ${S.net.rows.length} 台 · 可执行 ${elig.length} 台 · 跳过 ${skipped.length} 台` +
      (skipped.length ? `（${skipped.map((m) => m.ip).join("、")}：不支持网络修改/离线/站点本地网络开关未开）` : "");
    const single = elig.length <= 1;
    $("fcNetIpWrap").classList.toggle("hidden", !single);
    $("fcNetBatchWrap").classList.toggle("hidden", single);
    if (!single) {
      $("fcNetBatchBody").innerHTML = elig.map((m) => `
        <tr>
          <td><span class="mono">${esc(m.ip)}</span><span class="fc-inline">${esc(m.brand || "")} ${esc(m.model || "")}</span></td>
          <td><input class="mono" data-fc-net-batch="${esc(m.ip)}" value="${esc(S.net.batch[m.ip] || "")}" style="width:160px" /></td>
          <td id="fcNetBt-${esc(m.ip.replace(/\./g, "_"))}">—</td>
        </tr>`).join("");
    }
  }
  function renderNetCurrent() {
    if (!S.net) return;
    const ref = netEligible()[0] || S.net.rows[0];
    const n = ref && ref.network;
    if (!n) {
      S.net.current = null;
      $("fcNetCurrent").innerHTML = `<div class="fc-muted-note">站点最近上报未包含该矿机的网络配置（该品牌/固件可能不支持读回或尚未刷新）。当前管理 IP：${esc((ref && ref.ip) || "—")}；仍可手动填写静态参数，提交前请确认。</div>`;
      return;
    }
    S.net.current = n;
    $("fcNetCurrent").innerHTML = `<div class="fc-current-grid">
        <div class="fc-kv"><span>当前模式</span><b>${n.mode === "dhcp" ? "DHCP（自动获取）" : n.mode === "static" ? "静态（固定 IP）" : "未知/未上报"}</b></div>
        <div class="fc-kv"><span>当前 IP</span><b class="mono">${esc(n.ip || (ref && ref.ip) || "—")}</b></div>
        <div class="fc-kv"><span>子网掩码</span><b class="mono">${esc(n.netmask || "—")}</b></div>
        <div class="fc-kv"><span>默认网关</span><b class="mono">${esc(n.gateway || "—")}</b></div>
        <div class="fc-kv"><span>DNS 服务器</span><b class="mono">${esc((n.dns || []).join(", ") || "—")}</b></div>
        <div class="fc-kv"><span>主机名</span><b class="mono">${esc(n.hostname || "—")}</b></div>
      </div>
      <div class="fc-muted-note" style="margin-top:6px">来源：站点最近一次库存上报（非实时回读）；如需确认最新状态，请先执行只读刷新或点击「刷新当前配置」。</div>`;
  }
  function fillNetFromObserved(net, includeIP) {
    if (!net || !S.net) return;
    $("fcNetMask").value = net.netmask || "";
    $("fcNetGateway").value = net.gateway || "";
    $("fcNetDns").value = (net.dns || []).join(", ");
    $("fcNetHostname").value = net.hostname || "";
    if (includeIP) {
      const elig = netEligible();
      if (elig.length <= 1) {
        $("fcNetIp").value = net.ip || (elig[0] && elig[0].ip) || "";
      } else {
        elig.forEach((m) => {
          if (!S.net.batch[m.ip]) S.net.batch[m.ip] = (m.network && m.network.ip) || m.ip;
        });
      }
    }
  }
  function setNetMode(mode) {
    if (!S.net) return;
    S.net.mode = mode === "dhcp" ? "dhcp" : "static";
    document.querySelectorAll("[data-fc-net-mode]").forEach((b) => b.classList.toggle("active", b.dataset.fcNetMode === S.net.mode));
    $("fcNetStaticFields").classList.toggle("hidden", S.net.mode !== "static");
    $("fcNetDhcpNote").classList.toggle("hidden", S.net.mode !== "dhcp");
    updateNetGate();
  }
  function findNetConflict(target, ip) {
    return S.miners.find((m) => m.agent_id === target.agent_id && m.ip !== target.ip && m.ip === ip);
  }
  function updateNetGate() {
    if (!S.net) return;
    const srvOn = !!(S.settings && S.settings.network_control_enabled);
    const elig = netEligible();
    let formOk = elig.length > 0;
    if (S.net.mode === "static") {
      const mask = $("fcNetMask").value.trim();
      const gw = $("fcNetGateway").value.trim();
      const dns = parseDNSList($("fcNetDns").value);
      if (mask && !IPV4_RE.test(mask)) formOk = false;
      if (gw && !IPV4_RE.test(gw)) formOk = false;
      if (dns.length > 2 || dns.some((d) => !IPV4_RE.test(d))) formOk = false;
      if (elig.length <= 1) {
        const t = elig[0];
        const ip = $("fcNetIp").value.trim();
        const errEl = $("fcNetIpErr");
        errEl.classList.add("hidden");
        if (t && ip) {
          const conflict = findNetConflict(t, ip);
          if (!IPV4_RE.test(ip)) { formOk = false; errEl.textContent = "IPv4 格式不正确"; errEl.classList.remove("hidden"); }
          else if (conflict) { formOk = false; errEl.textContent = `IP 冲突：${ip} 已被 ${conflict.brand || "矿机"} ${conflict.model || ""} 占用`; errEl.classList.remove("hidden"); }
        }
      } else {
        const seen = new Set();
        for (const m of elig) {
          const val = String(S.net.batch[m.ip] || "").trim();
          const stEl = $("fcNetBt-" + m.ip.replace(/\./g, "_"));
          let ok = true;
          let msg = "—";
          if (val) {
            const conflict = findNetConflict(m, val);
            if (!IPV4_RE.test(val)) { ok = false; msg = "格式错误"; }
            else if (seen.has(val)) { ok = false; msg = "批内重复"; }
            else if (conflict) { ok = false; msg = "冲突"; }
            else msg = "无冲突";
            seen.add(val);
          }
          if (stEl) { stEl.textContent = msg; stEl.style.color = ok ? "var(--green)" : "var(--red)"; }
          if (!ok) formOk = false;
        }
      }
    }
    $("fcNetFootHint").textContent = !srvOn
      ? "服务端高风险网络开关未开启，当前禁止提交（请先在安全设置中开启）。"
      : "提交不会直接操作设备；点击提交即表示已知晓远程网络变更可能导致矿机暂时失联，并确认站点具备现场恢复条件。";
    $("fcNetSubmit").disabled = !(srvOn && formOk && !S.busy);
  }
  async function openNetDialog(rows) {
    if (!rows || !rows.length) return toast("请先勾选矿机", true);
    const agentID = rows[0].agent_id;
    if (rows.some((m) => m.agent_id !== agentID)) return toast("一次任务只能选择一个站点代理", true);
    try { await loadOverview(); } catch (e) {}
    S.net = { rows: rows.slice(), agentID, mode: "static", current: null, batch: {} };
    const elig = netEligible();
    elig.forEach((m) => { S.net.batch[m.ip] = (m.network && m.network.ip) || m.ip; });
    showFcError("fcNetErr", "");
    $("fcNetMask").value = "";
    $("fcNetGateway").value = "";
    $("fcNetDns").value = "";
    $("fcNetHostname").value = "";
    $("fcNetIp").value = "";
    const ref = elig[0] || rows[0];
    if (ref && ref.network) fillNetFromObserved(ref.network, true);
    else if (elig.length <= 1 && elig[0]) $("fcNetIp").value = elig[0].ip || "";
    const agent = S.agents.find((a) => a.agent_id === agentID) || {};
    $("fcNetSub").textContent = `目标矿场：${agent.site_name || "未命名矿场"}（${agent.name || agentID}）· 当前信息来自矿场最近上报，非实时回读`;
    renderNetGates();
    renderNetTargets();
    renderNetCurrent();
    setNetMode("static");
    $("fcNetDialog").showModal();
    updateNetGate();
  }
  async function reloadNetObserved() {
    if (!S.net) return;
    showFcError("fcNetErr", "");
    try {
      const d = await api("/api/fleet-control/miners?page=1&page_size=500");
      if (!d.ok) throw new Error(asError(d, "刷新当前配置失败"));
      const byKey = new Map((d.miners || []).map((m) => [minerKey(m), m]));
      S.net.rows = S.net.rows.map((m) => byKey.get(minerKey(m)) || m);
      const elig = netEligible();
      const ref = elig[0] || S.net.rows[0];
      if (ref && ref.network) fillNetFromObserved(ref.network, true);
      renderNetGates();
      renderNetTargets();
      renderNetCurrent();
      updateNetGate();
      toast("已刷新站点最近上报的当前网络配置（非实时回读）");
    } catch (err) {
      showFcError("fcNetErr", err.message || "刷新当前配置失败");
    }
  }
  async function submitNetDialog() {
    if (S.busy || !S.net) return;
    showFcError("fcNetErr", "");
    const elig = netEligible();
    if (!elig.length) return showFcError("fcNetErr", "所选矿机均不支持网络修改或站点本地网络开关未开启");
    if (!S.settings || !S.settings.network_control_enabled) return showFcError("fcNetErr", "请先开启服务端「网络/IP 高风险开关」");
    const params = { mode: S.net.mode };
    const hostname = $("fcNetHostname").value.trim();
    if (hostname) params.hostname = hostname;
    const dns = parseDNSList($("fcNetDns").value);
    if (dns.length) params.dns = dns;
    if (S.net.mode === "static") {
      const mask = $("fcNetMask").value.trim();
      const gw = $("fcNetGateway").value.trim();
      if (mask) params.netmask = mask;
      if (gw) params.gateway = gw;
      const targetIPs = {};
      if (elig.length <= 1) {
        const t = elig[0];
        const ip = $("fcNetIp").value.trim();
        if (ip) targetIPs[t.ip] = ip;
      } else {
        for (const t of elig) {
          const ip = String(S.net.batch[t.ip] || "").trim();
          if (ip) targetIPs[t.ip] = ip;
        }
      }
      if (Object.keys(targetIPs).length) params.target_ips = targetIPs;
    }
    try {
      S.busy = true;
      $("fcNetSubmit").disabled = true;
      const agentID = S.net.agentID;
      const targets = S.net.rows.map((m) => m.ip);
      const pre = await api("/api/fleet-control/operations/preflight", "POST", { agent_id: agentID, action: "set_network", targets, params });
      if (!pre.ok) throw new Error(asError(pre, "预检失败"));
      const pf = pre.preflight || {};
      if (!pf.eligible) {
        const skipped = (pf.skipped || []).slice(0, 3).map((s) => `${s.ip}：${s.error}`).join("；");
        throw new Error((pf.blocked_error_message || "所选目标不满足网络修改条件") + (skipped ? "；" + skipped : ""));
      }
      const created = await api("/api/fleet-control/operations", "POST", {
        agent_id: agentID, action: "set_network", targets, idempotency_key: randomKey(),
        params, confirmation_phrase: "", acknowledge_risk: true,
      });
      if (!created.ok) throw new Error(asError(created, "创建网络配置任务失败"));
      closeFcDialog("fcNetDialog");
      S.selected.clear();
      S.detail = null;
      trackOperation(created.operation || { id: created.id || "", action: "set_network", state: "queued" });
      renderMiners();
      await loadOverview().catch(() => {});
    } catch (err) {
      showFcError("fcNetErr", err.message || "提交失败");
      toast(err.message || "创建任务失败", true);
    } finally {
      S.busy = false;
      updateNetGate();
      renderMiners();
    }
  }
  function bindFleetDialogs() {
    $("fcTaskStatusClose").addEventListener("click", hideTaskStatus);
    $("fcTaskStatusView").addEventListener("click", openTrackedTaskDetail);
    $("fcTaskModalCancel").addEventListener("click", cancelTrackedTask);
    $("fcTaskModalBg").addEventListener("click", () => hideTaskModal(true));
    $("fcTaskModalClose").addEventListener("click", () => hideTaskModal(false));
    $("fcTaskModalX").addEventListener("click", dismissTaskModal);
    $("fcTaskModal").addEventListener("click", (e) => {
      if (e.target === e.currentTarget) dismissTaskModal();
    });
    document.querySelectorAll("[data-fc-close]").forEach((b) => b.addEventListener("click", () => closeFcDialog(b.dataset.fcClose)));
    document.querySelectorAll("dialog.fc-dialog").forEach((d) => d.addEventListener("click", (e) => { if (e.target === d) d.close(); }));
    $("fcPoolCoins").addEventListener("click", (e) => { const b = e.target.closest("[data-fc-pool-coin]"); if (b) applyPoolCoin(b.dataset.fcPoolCoin, true); });
    $("fcPoolPresets").addEventListener("click", (e) => {
      const b = e.target.closest("[data-fc-pool-preset]");
      if (!b || !S.pool) return;
      S.pool.presetIdx = Number(b.dataset.fcPoolPreset);
      const p = presetsForCoin(S.pool.coin)[S.pool.presetIdx];
      if (p) $("fcPoolUrl").value = p.url;
      renderPoolPresets();
      updatePoolGate();
    });
    document.querySelectorAll("[data-fc-pool-mode]").forEach((b) => b.addEventListener("click", () => setPoolMode(b.dataset.fcPoolMode)));
    ["fcPoolUrl", "fcPoolWorker", "fcPoolPass", "fcPoolUrl2", "fcPoolUrl3"].forEach((id) => $(id).addEventListener("input", updatePoolGate));
    $("fcPoolTemplate").addEventListener("change", updatePoolGate);
    $("fcPoolSubmit").addEventListener("click", submitPoolDialog);
    document.querySelectorAll("[data-fc-net-mode]").forEach((b) => b.addEventListener("click", () => setNetMode(b.dataset.fcNetMode)));
    ["fcNetMask", "fcNetGateway", "fcNetDns", "fcNetHostname", "fcNetIp"].forEach((id) => $(id).addEventListener("input", updateNetGate));
    $("fcNetBatchBody").addEventListener("input", (e) => {
      const inp = e.target.closest("[data-fc-net-batch]");
      if (!inp || !S.net) return;
      S.net.batch[inp.dataset.fcNetBatch] = inp.value;
      updateNetGate();
    });
    $("fcNetUseCurrent").addEventListener("click", () => {
      if (!S.net) return;
      const ref = netEligible()[0] || S.net.rows[0];
      if (!ref || !ref.network) return showFcError("fcNetErr", "暂无该矿机最近上报的网络配置，请手动填写");
      fillNetFromObserved(ref.network, true);
      setNetMode("static");
      updateNetGate();
      toast("已沿用最近上报的当前 DHCP/网络配置并切换为固定 IP（非实时回读）");
    });
    $("fcNetReload").addEventListener("click", reloadNetObserved);
    $("fcNetSubmit").addEventListener("click", submitNetDialog);
  }

  /* ================= 创建任务后的进度 / 结果弹窗 + 简版状态条 ================= */
  const TERMINAL_OP_STATES = ["succeeded", "partial", "failed", "cancelled", "expired", "interrupted", "unknown"];
  function isTerminalOpState(st) { return TERMINAL_OP_STATES.includes(st); }
  function taskResultBadge(status, pendingLabel) {
    if (status === "ok") return ["成功", "b-green"];
    if (status === "skipped") return ["跳过", "b-gray"];
    if (status === "failed") return ["失败", "b-red"];
    return [pendingLabel || "待上报", "b-blue"];
  }

  function taskResultSummaryText(op, st, sum) {
    const total = Number(sum.total || ((op && op.targets) || []).length || 0);
    const ok = Number(sum.ok || 0), failed = Number(sum.failed || 0), skipped = Number(sum.skipped || 0);
    if (st === "succeeded") return `执行成功${total ? `：成功 ${ok}/${total} 台` : ""}${skipped ? `，跳过 ${skipped} 台` : ""}`;
    if (st === "partial") return `部分成功：成功 ${ok} 台 · 失败 ${failed} 台${skipped ? ` · 跳过 ${skipped} 台` : ""}（共 ${total} 台）`;
    if (st === "failed") return `执行失败：成功 ${ok} 台 · 失败 ${failed} 台${(op && op.error) ? ` · ${op.error}` : ""}`;
    if (st === "cancelled") return failed || ok ? `任务已取消：成功 ${ok} 台 · 失败 ${failed} 台` : "任务已取消，未派发执行";
    if (st === "expired") return "任务已过期，未执行";
    if (st === "interrupted") return "任务执行中断，未自动重试";
    if (st === "unknown") return "结果未知，未自动重试（站点代理可能离线或重启）";
    if (st === "waiting_confirmation") return "等待确认（旧版任务）：请在任务中心确认后才会派发。";
    if (st === "queued") return "任务已创建并进入队列，等待站点代理领取执行…";
    if (st === "dispatched") return "已派发至站点代理，等待站点代理开始执行…";
    if (st === "running") return "站点代理正在执行，等待上报逐台结果（通常数秒至数十秒）…";
    return (stateMeta[st] && stateMeta[st][0]) || st || "未知状态";
  }

  function openTaskModal() {
    const modal = $("fcTaskModal");
    if (!modal) return;
    if (S.track) S.track.minimized = false;
    modal.classList.remove("hidden");
  }
  function hideTaskModal(minimized) {
    const modal = $("fcTaskModal");
    if (!modal) return;
    if (S.track) S.track.minimized = !!minimized;
    modal.classList.add("hidden");
  }
  function dismissTaskModal() {
    if (S.track && S.track.op && !isTerminalOpState(S.track.op.state || "")) hideTaskModal(true);
    else hideTaskModal(false);
  }

  function renderTaskModal() {
    const modal = $("fcTaskModal");
    if (!modal || !S.track) return;
    const op = S.track.op || {};
    const st = op.state || "";
    const terminal = isTerminalOpState(st);
    const meta = stateMeta[st] || [st || "未知", "b-gray"];
    const sum = op.summary || {};
    const targets = Array.isArray(op.targets) ? op.targets : [];
    const total = Number(sum.total || targets.length || 0);
    const ok = Number(sum.ok || 0), failed = Number(sum.failed || 0), skipped = Number(sum.skipped || 0);
    const label = actionLabel[op.action] || S.track.label || "群控";
    $("fcTaskModalTitle").textContent = `${label}任务`;
    const badge = $("fcTaskModalBadge");
    badge.textContent = meta[0];
    badge.className = `badge ${meta[1]}`;
    const agentLine = [op.site_name, op.agent_name || op.agent_id].filter(Boolean).join(" / ");
    $("fcTaskModalMeta").textContent = `任务 ${op.id || S.track.id}${agentLine ? " · " + agentLine : ""}${total ? ` · 目标 ${total} 台` : ""}`;

    const banner = $("fcTaskModalBanner");
    banner.textContent = taskResultSummaryText(op, st, sum);
    let bannerBg = "var(--blue-soft)", bannerColor = "var(--blue)";
    if (st === "succeeded") { bannerBg = "var(--green-soft)"; bannerColor = "var(--green-text)"; }
    else if (st === "partial") { bannerBg = "var(--amber-soft)"; bannerColor = "var(--amber)"; }
    else if (st === "failed" || st === "interrupted") { bannerBg = "var(--red-soft)"; bannerColor = "var(--red)"; }
    else if (st === "cancelled" || st === "expired" || st === "unknown") { bannerBg = "var(--surface-2)"; bannerColor = "var(--text-2)"; }
    banner.style.background = bannerBg;
    banner.style.color = bannerColor;

    const bar = $("fcTaskModalBar");
    const pctEl = $("fcTaskModalPct");
    const progEl = $("fcTaskModalProgress");
    if (terminal) {
      bar.style.width = "100%";
      bar.classList.remove("is-running");
      pctEl.textContent = "100%";
      progEl.textContent = st === "succeeded"
        ? `${ok}/${total || ok} 台成功${skipped ? ` · 跳过 ${skipped} 台` : ""}`
        : `成功 ${ok} 台 · 失败 ${failed} 台 · 跳过 ${skipped} 台`;
    } else {
      bar.style.width = "100%";
      bar.classList.add("is-running");
      pctEl.textContent = "执行中";
      progEl.textContent = (st === "queued" || st === "waiting_confirmation") ? `等待派发 · 目标 ${total} 台` : `执行中 · 目标 ${total} 台`;
    }

    const results = Array.isArray(op.results) ? op.results : [];
    const byIP = new Map(results.map((r) => [r.ip, r]));
    const ips = [];
    targets.forEach((ip) => { if (!ips.includes(ip)) ips.push(ip); });
    results.forEach((r) => { if (r && r.ip && !ips.includes(r.ip)) ips.push(r.ip); });
    const pendingLabel = (st === "queued" || st === "waiting_confirmation") ? "待执行" : (terminal ? "待上报" : "执行中");
    if (!ips.length) {
      $("fcTaskModalResults").innerHTML = `<tr><td colspan="4" class="stat-label">尚无可展示的目标。</td></tr>`;
    } else {
      $("fcTaskModalResults").innerHTML = ips.map((ip) => {
        const r = byIP.get(ip);
        const status = r ? r.status : "pending";
        const [lbl, cls] = taskResultBadge(status, pendingLabel);
        const msg = r && r.message ? r.message : (terminal ? "站点未上报该目标结果" : "等待站点上报");
        return `<tr><td class="mono">${esc(ip)}</td><td><span class="badge ${cls}">${esc(lbl)}</span></td><td class="mono">${esc((r && r.code) || "—")}</td><td>${esc(msg)}</td></tr>`;
      }).join("");
    }

    $("fcTaskModalFoot").textContent = `创建 ${stamp(op.created_at_ts)} · 派发 ${stamp(op.dispatched_at_ts, "未派发")} · 开始 ${stamp(op.started_at_ts, "未开始")} · 结束 ${stamp(op.ended_at_ts, "—")}${op.delivery_attempts ? ` · 投递尝试 ${num(op.delivery_attempts)} 次` : ""}`;
    const canCancel = st === "queued" || st === "waiting_confirmation";
    $("fcTaskModalCancel").classList.toggle("hidden", !canCancel);
    $("fcTaskModalBg").classList.toggle("hidden", terminal);
    $("fcTaskModalClose").classList.toggle("hidden", !terminal);
    $("fcTaskModalHint").textContent = terminal
      ? "任务已结束，逐台结果以站点实际上报为准；关闭弹窗后可在任务中心查看历史记录。"
      : "关闭弹窗不会中断任务，任务继续在后台执行；结束后会再次弹窗提示结果。";
  }

  function trackOperation(op) {
    if (!op || !op.id) return;
    if (S.trackTimer) { clearTimeout(S.trackTimer); S.trackTimer = null; }
    const label = actionLabel[op.action] || op.action || "群控";
    S.track = { id: op.id, action: op.action || "", label, finished: false, minimized: false, op: null };
    const box = $("fcTaskStatus");
    box.classList.remove("hidden");
    $("fcTaskStatusTitle").textContent = `${label}任务`;
    $("fcTaskStatusState").textContent = "排队中，等待站点领取…";
    $("fcTaskStatusState").style.color = "";
    $("fcTaskStatusView").classList.add("hidden");
    $("fcTaskStatusClose").classList.remove("hidden");
    openTaskModal();
    applyTrackedOp(op);
  }
  function applyTrackedOp(op) {
    if (!S.track || !op || op.id !== S.track.id) return;
    S.track.op = op;
    const st = op.state || "";
    const terminal = isTerminalOpState(st);
    const meta = stateMeta[st] || [st || "未知", "b-gray"];
    const sum = op.summary || {};
    let text = meta[0];
    if (st === "succeeded") {
      text = `执行成功${sum.total ? `（${sum.ok || sum.total}/${sum.total} 台）` : ""}`;
    } else if (st === "running" || st === "dispatched") {
      const done = Number(sum.ok || 0) + Number(sum.failed || 0) + Number(sum.skipped || 0);
      text = `执行中${sum.total ? `（${done}/${sum.total} 台）` : "…"}`;
    } else if (st === "queued") {
      text = "排队中，等待站点领取…";
    } else if (st === "waiting_confirmation") {
      text = "等待确认（旧版任务）";
    } else if (st === "failed") {
      text = "执行失败" + (op.error ? `：${op.error}` : "");
    } else if (st === "partial") {
      text = `部分成功（成功 ${sum.ok || 0} / 失败 ${sum.failed || 0} / 跳过 ${sum.skipped || 0}）`;
    } else if (st === "cancelled") {
      text = "任务已取消";
    } else if (st === "expired") {
      text = "任务已过期，未执行";
    } else if (st === "interrupted") {
      text = "任务执行中断";
    } else if (st === "unknown") {
      text = "结果未知，未自动重试";
    }
    $("fcTaskStatusState").textContent = text;
    $("fcTaskStatusState").style.color = st === "succeeded" ? "var(--green)" : (terminal ? "var(--red)" : "");
    if (!terminal) {
      $("fcTaskStatusView").classList.add("hidden");
    } else if (!S.track.finished) {
      S.track.finished = true;
      openTaskModal();
      if (st === "succeeded") {
        $("fcTaskStatusView").classList.add("hidden");
        S.trackTimer = setTimeout(hideTaskStatus, 1400);
      } else {
        $("fcTaskStatusView").classList.remove("hidden");
      }
      const label = actionLabel[op.action] || S.track.label || "群控";
      toast(`${label}：${taskResultSummaryText(op, st, sum)}`);
    } else if (st !== "succeeded") {
      $("fcTaskStatusView").classList.remove("hidden");
    } else {
      $("fcTaskStatusView").classList.add("hidden");
    }
    renderTaskModal();
  }
  function hideTaskStatus() {
    if (S.trackTimer) { clearTimeout(S.trackTimer); S.trackTimer = null; }
    $("fcTaskStatus").classList.add("hidden");
  }
  function cancelTrackedTask() {
    if (!S.track || !S.track.op) return;
    const id = S.track.id;
    const st = S.track.op.state || "";
    if (st !== "queued" && st !== "waiting_confirmation") return;
    if (!window.confirm("确认取消该尚未派发的群控任务？")) return;
    api("/api/fleet-control/operations/" + encodeURIComponent(id) + "/cancel", "POST", {}).then(async (d) => {
      if (!d.ok) throw new Error(asError(d, "取消任务失败"));
      toast("任务已取消");
      if (S.track && S.track.id === id) {
        if (d.operation) applyTrackedOp(d.operation);
        else refreshTrackedTask();
      }
      await reloadAll(false);
    }).catch((e) => toast(e.message || "取消任务失败", true));
  }
  function refreshTrackedTask() {
    if (!S.track || S.track.finished) return;
    const id = S.track.id;
    api("/api/fleet-control/operations/" + encodeURIComponent(id)).then((d) => {
      if (d.ok && d.operation && S.track && S.track.id === id) applyTrackedOp(d.operation);
    }).catch(() => {});
  }
  function openTrackedTaskDetail() {
    if (!S.track) return;
    const id = S.track.id;
    api("/api/fleet-control/operations/" + encodeURIComponent(id)).then((d) => {
      if (!d.ok) { toast(asError(d, "加载任务详情失败"), true); return; }
      S.detail = d.operation;
      renderOpDetail();
    }).catch((e) => toast(e.message || "加载任务详情失败", true));
  }

  function onShow() {
    if (!S.initialized) {
      bind();
      S.initialized = true;
      showSub(S.sub);
      loadOverview().catch((e) => toast(e.message || "加载群控概览失败", true));
      return;
    }
    reloadAll(false);
  }
  function onRefresh() {
    if (!S.initialized || S.busy || document.hidden) return;
    refreshTrackedTask();
    const sub = S.sub;
    loadOverview().catch(() => {});
    if (sub === "faults") { if (typeof window.loadFaults === "function") window.loadFaults(false); return; }
    if (sub === "miners" && S.selected.size > 0) return;
    loadSub().catch(() => {});
  }
  window.AeroFleetControl = { onShow, onRefresh, onTick: onRefresh };
  // Handle the case where the saved active tab was already shown before this
  // deferred external script finished loading (auth check can resolve first).
  const initialApp = document.getElementById("appView");
  const initialFleetTab = document.getElementById("tab-fleet-management");
  if (initialApp && !initialApp.classList.contains("hidden") && initialFleetTab && !initialFleetTab.classList.contains("hidden") && !S.initialized) {
    onShow();
  }
})();
