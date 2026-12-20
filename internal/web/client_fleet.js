(function () {
  'use strict';

  const C = window.AeroClient;
  if (!C) return;

  const BRAND_LABELS = {
    antminer: '蚂蚁',
    whatsminer: '神马',
    avalon: '阿瓦隆',
    generic: '通用'
  };

  const BRAND_FULL = {
    antminer: '蚂蚁 Antminer',
    whatsminer: '神马 WhatsMiner',
    avalon: '阿瓦隆 Avalon',
    generic: '通用 CGMiner'
  };

  const ALERT_LABELS = {
    offline: '离线',
    high_temp: '高温',
    zero_hash: '零算力',
    chain_fault: '掉板',
    fan_fault: '风扇'
  };

  const POWER_LABELS = {
    normal: '正常',
    low: '低功',
    sleep: '休眠'
  };

  let fleetState = null;
  let fleetConfig = null;
  let tunnelMappings = [];
  let localLanIP = '';
  let selectedIPs = new Set();
  let filterBrand = 'all';
  let filterStatus = 'all';
  let filterQuery = '';
  let sortField = 'ip';
  let sortDir = 'asc';
  let jobDetailOpen = false;
  let compactMode = localStorage.getItem('aero_fleet_density') !== 'comfortable';
  let mounted = false;
  let pollTimer = null;
  let poolModalTargetIPs = [];
  let drawerIP = '';

  function injectStyles() {
    if (document.getElementById('aeroFleetStyles')) return;
    const style = document.createElement('style');
    style.id = 'aeroFleetStyles';
    style.textContent = `
      /* Wide fluid layout exclusively when Fleet view is active */
      body.view-fleet .container { max-width: 1920px; width: 100%; padding: 14px 22px 84px; }
      body.view-fleet .topbar { padding: 9px 22px; }

      /* ========== SKIN 1: 清透莫兰迪 (Crisp Morandi) ========== */
      [data-skin="morandi"] #fleetView {
        --fl-surface: #ffffff; --fl-surface-2: #eef1f5; --fl-hover: #f2f6fb;
        --fl-border: rgba(30,41,59,.09); --fl-border-strong: rgba(30,41,59,.16);
        --fl-text: #1f2631; --fl-text-2: #546070; --fl-muted: #8691a1;
        --fl-accent: #4c7fb3; --fl-accent-solid: #4c7fb3; --fl-accent-soft: rgba(76,127,179,.13);
        --fl-ok: #3d9274; --fl-ok-soft: rgba(61,146,116,.13);
        --fl-warn: #c48f3a; --fl-warn-soft: rgba(196,143,58,.14);
        --fl-err: #c96464; --fl-err-soft: rgba(201,100,100,.13);
        --fl-ba: #4589a3; --fl-ba-soft: rgba(69,137,163,.13);
        --fl-bw: #7e68ad; --fl-bw-soft: rgba(126,104,173,.13);
        --fl-bm: #3d9274; --fl-bm-soft: rgba(61,146,116,.13);
        --fl-dock: rgba(255,255,255,.94);
        --fl-shadow: 0 1px 3px rgba(15,23,42,.05), 0 6px 18px rgba(15,23,42,.03);
        --fl-r-card: 12px; --fl-r-btn: 8px; --fl-kpi-bar: transparent;
      }
      [data-skin="morandi"][data-theme="dark"] #fleetView {
        --fl-surface: #242933; --fl-surface-2: #2c333f; --fl-hover: #333b49;
        --fl-border: rgba(236,241,248,.10); --fl-border-strong: rgba(236,241,248,.18);
        --fl-text: #f2f4f8; --fl-text-2: #b8c1ce; --fl-muted: #848f9f;
        --fl-accent: #7cb0df; --fl-accent-solid: #5b8fc2; --fl-accent-soft: rgba(124,176,223,.17);
        --fl-ok: #6ec4a3; --fl-ok-soft: rgba(110,196,163,.16);
        --fl-warn: #e2b86b; --fl-warn-soft: rgba(226,184,107,.17);
        --fl-err: #e07f7f; --fl-err-soft: rgba(224,127,127,.17);
        --fl-ba: #74bad2; --fl-ba-soft: rgba(116,186,210,.17);
        --fl-bw: #b29dd8; --fl-bw-soft: rgba(178,157,216,.17);
        --fl-bm: #6ec4a3; --fl-bm-soft: rgba(110,196,163,.16);
        --fl-dock: rgba(34,40,50,.93);
        --fl-shadow: 0 2px 12px rgba(0,0,0,.22);
      }

      /* ========== SKIN 2: 苹果霜白极简 (Apple Pro Studio) ========== */
      [data-skin="apple"] #fleetView {
        --fl-surface: rgba(255,255,255,.92); --fl-surface-2: #f2f2f5; --fl-hover: #f4f8ff;
        --fl-border: rgba(0,0,0,.075); --fl-border-strong: rgba(0,0,0,.13);
        --fl-text: #1d1d1f; --fl-text-2: #515154; --fl-muted: #86868b;
        --fl-accent: #0071e3; --fl-accent-solid: #0071e3; --fl-accent-soft: rgba(0,113,227,.10);
        --fl-ok: #1b8a3e; --fl-ok-soft: rgba(40,205,65,.12);
        --fl-warn: #b86e00; --fl-warn-soft: rgba(255,159,10,.13);
        --fl-err: #d93025; --fl-err-soft: rgba(224,49,49,.10);
        --fl-ba: #0077b6; --fl-ba-soft: rgba(0,119,182,.10);
        --fl-bw: #6b4fbb; --fl-bw-soft: rgba(107,79,187,.10);
        --fl-bm: #1b8a3e; --fl-bm-soft: rgba(40,205,65,.11);
        --fl-dock: rgba(255,255,255,.88);
        --fl-shadow: 0 1px 2px rgba(0,0,0,.04), 0 8px 24px rgba(0,0,0,.035);
        --fl-r-card: 16px; --fl-r-btn: 999px; --fl-kpi-bar: transparent;
      }
      [data-skin="apple"][data-theme="dark"] #fleetView {
        --fl-surface: rgba(28,28,32,.88); --fl-surface-2: #252529; --fl-hover: rgba(10,132,255,.10);
        --fl-border: rgba(255,255,255,.09); --fl-border-strong: rgba(255,255,255,.16);
        --fl-text: #f5f5f7; --fl-text-2: #b8b8be; --fl-muted: #86868b;
        --fl-accent: #2997ff; --fl-accent-solid: #0a84ff; --fl-accent-soft: rgba(10,132,255,.16);
        --fl-ok: #30d158; --fl-ok-soft: rgba(48,209,88,.15);
        --fl-warn: #ffd60a; --fl-warn-soft: rgba(255,214,10,.14);
        --fl-err: #ff6961; --fl-err-soft: rgba(255,69,58,.15);
        --fl-ba: #5ac8fa; --fl-ba-soft: rgba(90,200,250,.14);
        --fl-bw: #bf5af2; --fl-bw-soft: rgba(191,90,242,.14);
        --fl-bm: #30d158; --fl-bm-soft: rgba(48,209,88,.14);
        --fl-dock: rgba(34,34,38,.88);
        --fl-shadow: 0 4px 20px rgba(0,0,0,.34), inset 0 1px 0 rgba(255,255,255,.06);
      }

      /* ========== SKIN 3: 钛金工业中控 (Titanium Ops) ========== */
      [data-skin="titanium"] #fleetView {
        --fl-surface: #fbfcfd; --fl-surface-2: #edf1f5; --fl-hover: #e8f2f5;
        --fl-border: rgba(15,23,42,.12); --fl-border-strong: rgba(15,23,42,.20);
        --fl-text: #0f172a; --fl-text-2: #475569; --fl-muted: #7b8798;
        --fl-accent: #0f766e; --fl-accent-solid: #0f766e; --fl-accent-soft: rgba(15,118,110,.11);
        --fl-ok: #059669; --fl-ok-soft: rgba(5,150,105,.11);
        --fl-warn: #b45309; --fl-warn-soft: rgba(217,119,6,.12);
        --fl-err: #be123c; --fl-err-soft: rgba(190,18,60,.10);
        --fl-ba: #0369a1; --fl-ba-soft: rgba(3,105,161,.11);
        --fl-bw: #4338ca; --fl-bw-soft: rgba(67,56,202,.10);
        --fl-bm: #047857; --fl-bm-soft: rgba(4,120,87,.11);
        --fl-dock: rgba(248,250,252,.96);
        --fl-shadow: 0 1px 2px rgba(15,23,42,.06);
        --fl-r-card: 6px; --fl-r-btn: 5px;
        --fl-kpi-bar: linear-gradient(90deg, #0f766e, #0284c7);
      }
      [data-skin="titanium"][data-theme="dark"] #fleetView {
        --fl-surface: #161d27; --fl-surface-2: #1d2633; --fl-hover: #222e3d;
        --fl-border: rgba(148,163,184,.14); --fl-border-strong: rgba(148,163,184,.24);
        --fl-text: #e8eef5; --fl-text-2: #9fb0c4; --fl-muted: #6c7e95;
        --fl-accent: #2dd4bf; --fl-accent-solid: #0d9488; --fl-accent-soft: rgba(45,212,191,.14);
        --fl-ok: #34d399; --fl-ok-soft: rgba(52,211,153,.14);
        --fl-warn: #fbbf24; --fl-warn-soft: rgba(251,191,36,.15);
        --fl-err: #fb7185; --fl-err-soft: rgba(251,113,133,.15);
        --fl-ba: #38bdf8; --fl-ba-soft: rgba(56,189,248,.14);
        --fl-bw: #818cf8; --fl-bw-soft: rgba(129,140,248,.15);
        --fl-bm: #34d399; --fl-bm-soft: rgba(52,211,153,.14);
        --fl-dock: rgba(17,24,35,.95);
        --fl-shadow: 0 4px 16px rgba(0,0,0,.32);
        --fl-kpi-bar: linear-gradient(90deg, #14b8a6, #38bdf8);
      }

      /* KPI 5-column strip */
      .fl-kpi-grid { display: grid; grid-template-columns: repeat(5, minmax(0, 1fr)); gap: 12px; margin-bottom: 14px; }
      @media (max-width: 1180px) { .fl-kpi-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
      @media (max-width: 640px) { .fl-kpi-grid { grid-template-columns: 1fr; } }

      .fl-card {
        background: var(--fl-surface); border: 1px solid var(--fl-border);
        border-radius: var(--fl-r-card); box-shadow: var(--fl-shadow);
        position: relative; overflow: hidden;
      }
      .fl-kpi { padding: 13px 16px; display: flex; flex-direction: column; justify-content: space-between; min-height: 102px; }
      [data-skin="titanium"] #fleetView .fl-kpi::before {
        content: ""; position: absolute; top: 0; left: 0; right: 0; height: 2px; background: var(--fl-kpi-bar); opacity: .82;
      }
      .fl-kpi-top { display: flex; align-items: center; justify-content: space-between; gap: 8px; font-size: 12px; color: var(--fl-text-2); }
      .fl-kpi-val { display: flex; align-items: baseline; gap: 6px; margin-top: 6px; }
      .fl-kpi-val .big { font-size: 25px; font-weight: 700; letter-spacing: -.5px; color: var(--fl-text); font-variant-numeric: tabular-nums; }
      .fl-kpi-sub { font-size: 12px; color: var(--fl-text-2); margin-top: 7px; font-variant-numeric: tabular-nums; }
      .fl-ratio-bar { width: 100%; height: 6px; border-radius: 999px; background: var(--fl-surface-2); overflow: hidden; display: flex; gap: 2px; margin-top: 10px; }

      .fl-triage-card { grid-column: span 2; }
      @media (max-width: 1180px) { .fl-triage-card { grid-column: span 2; } }
      @media (max-width: 640px) { .fl-triage-card { grid-column: span 1; } }
      .fl-triage-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 8px; margin-top: 8px; }
      .fl-triage-btn {
        border: 1px solid var(--fl-border); border-radius: var(--fl-r-btn);
        padding: 7px 10px; text-align: left; background: var(--fl-surface-2);
        display: flex; flex-direction: column; gap: 2px; transition: filter .15s, border-color .15s;
      }
      .fl-triage-btn:hover { filter: brightness(1.06); }
      .fl-triage-btn .tl { font-size: 11.5px; font-weight: 500; }
      .fl-triage-btn .tv { font-size: 17px; font-weight: 700; font-family: ui-monospace, Consolas, monospace; font-variant-numeric: tabular-nums; }
      .fl-triage-btn.is-active { box-shadow: inset 0 0 0 1.5px currentColor; }

      /* Unified toolbar */
      .fl-toolbar {
        padding: 10px 14px; border-bottom: 1px solid var(--fl-border);
        display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap;
      }
      .fl-toolbar-left, .fl-toolbar-right { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
      .fl-seg {
        display: inline-flex; padding: 2px; background: var(--fl-surface-2);
        border: 1px solid var(--fl-border); border-radius: var(--fl-r-btn); gap: 2px;
      }
      .fl-seg button {
        border: none; background: transparent; border-radius: calc(var(--fl-r-btn) - 2px);
        padding: 4px 10px; font-size: 12px; color: var(--fl-text-2); font-weight: 500;
      }
      .fl-seg button.active { background: var(--fl-surface); color: var(--fl-text); font-weight: 600; box-shadow: 0 1px 3px rgba(0,0,0,.12); }

      /* Compact skin selector tucked on the right */
      .fl-skin-seg {
        display: inline-flex; align-items: center; padding: 2px; background: var(--fl-surface-2);
        border: 1px solid var(--fl-border); border-radius: var(--fl-r-btn); gap: 1px;
      }
      .fl-skin-seg button {
        border: none; background: transparent; border-radius: calc(var(--fl-r-btn) - 2px);
        padding: 3px 7px; font-size: 11px; color: var(--fl-muted); font-weight: 500; line-height: 1.3;
      }
      .fl-skin-seg button.active {
        background: var(--fl-accent-soft); color: var(--fl-accent); font-weight: 600;
      }

      .fl-btn {
        border: 1px solid var(--fl-border); border-radius: var(--fl-r-btn);
        background: var(--fl-surface-2); color: var(--fl-text);
        padding: 6px 11px; font-size: 12px; font-weight: 500; white-space: nowrap;
      }
      .fl-btn:hover { background: var(--fl-hover); }
      .fl-btn-primary { background: var(--fl-accent-solid); border-color: transparent; color: #fff; font-weight: 600; }
      .fl-btn-primary:hover { filter: brightness(1.08); background: var(--fl-accent-solid); }
      .fl-btn-soft { background: var(--fl-accent-soft); border-color: transparent; color: var(--fl-accent); font-weight: 600; }
      .fl-btn-danger { background: var(--fl-err-soft); border-color: transparent; color: var(--fl-err); font-weight: 600; }
      .fl-btn-xs { padding: 3px 8px; font-size: 11.5px; }

      .fl-input, .fl-select {
        background: var(--fl-surface-2); border: 1px solid var(--fl-border); color: var(--fl-text);
        border-radius: var(--fl-r-btn); padding: 6px 10px; font-size: 12px; width: auto;
      }
      .fl-input:focus, .fl-select:focus { border-color: var(--fl-accent); box-shadow: 0 0 0 2px var(--fl-accent-soft); }

      /* Wide single-line data table */
      .fl-table-wrap { width: 100%; overflow-x: auto; }
      .fl-table { width: 100%; border-collapse: collapse; font-size: 12.5px; }
      .fl-table th, .fl-table td {
        white-space: nowrap; padding: 8px 10px; border-bottom: 1px solid var(--fl-border); vertical-align: middle;
      }
      .fl-table.is-comfortable th, .fl-table.is-comfortable td { padding: 11px 10px; }
      .fl-table th {
        background: var(--fl-surface-2); color: var(--fl-text-2); font-size: 11.5px;
        font-weight: 600; text-transform: none; position: sticky; top: 0; z-index: 2;
      }
      .fl-table tbody tr { cursor: pointer; transition: background .1s; }
      .fl-table tbody tr:hover td { background: var(--fl-hover); }
      .fl-table tbody tr.fl-sel td { background: var(--fl-accent-soft); }
      [data-skin="titanium"] #fleetView .fl-table th,
      [data-skin="titanium"] #fleetView .fl-table td { border-right: 1px solid var(--fl-border); }
      [data-skin="titanium"] #fleetView .fl-table th:last-child,
      [data-skin="titanium"] #fleetView .fl-table td:last-child { border-right: none; }

      .fl-num { font-family: ui-monospace, "SF Mono", Consolas, monospace; font-variant-numeric: tabular-nums; }
      .fl-r { text-align: right !important; }
      .fl-tag-pill {
        display: inline-block; padding: 1px 6px; border-radius: 4px; font-size: 11px;
        background: var(--fl-surface-2); color: var(--fl-text-2); margin-left: 6px; font-family: ui-monospace, Consolas, monospace;
      }
      .fl-brand-pill {
        display: inline-block; padding: 1px 6px; border-radius: 4px; font-size: 11px; font-weight: 600; margin-right: 6px;
      }
      .fl-status-pill {
        display: inline-flex; align-items: center; gap: 5px; padding: 2px 8px; border-radius: 999px; font-size: 11.5px; font-weight: 600;
      }
      .fl-dot { width: 6px; height: 6px; border-radius: 50%; display: inline-block; }

      .fl-hash-cell { display: inline-flex; flex-direction: column; align-items: flex-end; gap: 3px; }
      .fl-hash-bar { width: 74px; height: 4px; border-radius: 999px; background: var(--fl-surface-2); overflow: hidden; }
      .fl-hash-bar > i { display: block; height: 100%; border-radius: 999px; }

      .fl-chains { display: inline-flex; align-items: center; gap: 6px; }
      .fl-chain-dots { display: inline-flex; gap: 2px; }
      .fl-chain-dots > i { display: inline-block; width: 7px; height: 10px; border-radius: 2px; }

      .fl-trunc { max-width: 220px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; display: inline-block; vertical-align: bottom; }
      .fl-act-row { display: inline-flex; align-items: center; gap: 4px; }

      .fl-footer {
        padding: 8px 14px; background: var(--fl-surface-2); border-top: 1px solid var(--fl-border);
        display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap;
        font-size: 11.5px; color: var(--fl-text-2);
      }

      /* Floating Batch Action Dock */
      .fl-dock-wrap { position: fixed; bottom: 18px; left: 50%; transform: translateX(-50%); z-index: 45; max-width: 96vw; }
      .fl-dock {
        background: var(--fl-dock); backdrop-filter: blur(18px); -webkit-backdrop-filter: blur(18px);
        border: 1px solid var(--fl-border-strong); border-radius: calc(var(--fl-r-card) + 2px);
        box-shadow: 0 18px 46px rgba(0,0,0,.32); padding: 9px 14px;
        display: flex; align-items: center; gap: 7px; flex-wrap: wrap;
      }
      .fl-dock-sep { width: 1px; height: 18px; background: var(--fl-border-strong); margin: 0 4px; }

      /* Slide-over Inspector Drawer */
      .fl-drawer-mask {
        position: fixed; inset: 0; z-index: 55; background: rgba(10,14,20,.44); backdrop-filter: blur(4px);
        display: flex; justify-content: flex-end;
      }
      .fl-drawer {
        width: 100%; max-width: 440px; height: 100%; background: var(--fl-surface);
        border-left: 1px solid var(--fl-border-strong); box-shadow: -16px 0 48px rgba(0,0,0,.28);
        display: flex; flex-direction: column; justify-content: space-between; padding: 18px 20px; overflow-y: auto;
      }
      .fl-d-box { background: var(--fl-surface-2); border: 1px solid var(--fl-border); border-radius: var(--fl-r-btn); padding: 11px 12px; }
      .fl-d-grid3 { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 8px; }
      .fl-d-kv { display: flex; justify-content: space-between; gap: 10px; font-size: 12px; padding: 3px 0; }
    `;
    document.head.appendChild(style);
  }

  function formatTotalTHS(ths) {
    const v = Number(ths || 0);
    if (!isFinite(v) || v <= 0) return { val: '0.00', unit: 'TH/s' };
    if (v >= 1000) return { val: (v / 1000).toFixed(2), unit: 'PH/s' };
    return { val: v.toFixed(2), unit: 'TH/s' };
  }

  function formatPower(w) {
    const v = Number(w || 0);
    if (!isFinite(v) || v <= 0) return { val: '0', unit: 'W' };
    if (v >= 1000) return { val: (v / 1000).toFixed(1), unit: 'kW' };
    return { val: String(Math.round(v)), unit: 'W' };
  }

  function shortPoolURL(u) {
    return String(u || '').replace(/^stratum\+tcp:\/\//i, '').replace(/^stratum\+ssl:\/\//i, 'ssl://');
  }

  function brandBadgeHTML(b) {
    const k = String(b || 'generic').toLowerCase();
    const lbl = BRAND_LABELS[k] || '通用';
    let col = 'var(--fl-text-2)', bg = 'var(--fl-surface-2)';
    if (k === 'avalon') { col = 'var(--fl-ba)'; bg = 'var(--fl-ba-soft)'; }
    else if (k === 'whatsminer') { col = 'var(--fl-bw)'; bg = 'var(--fl-bw-soft)'; }
    else if (k === 'antminer') { col = 'var(--fl-bm)'; bg = 'var(--fl-bm-soft)'; }
    return `<span class="fl-brand-pill" style="color:${col};background:${bg}">${C.esc(lbl)}</span>`;
  }

  function statusChipHTML(m) {
    if (m.status === 'online') {
      return `<span class="fl-status-pill" style="background:var(--fl-ok-soft);color:var(--fl-ok)"><i class="fl-dot" style="background:var(--fl-ok)"></i>正常</span>`;
    }
    if (m.status === 'offline') {
      return `<span class="fl-status-pill" style="background:var(--fl-surface-2);color:var(--fl-muted)">离线</span>`;
    }
    const isErr = m.status === 'error';
    const col = isErr ? 'var(--fl-err)' : 'var(--fl-warn)';
    const bg = isErr ? 'var(--fl-err-soft)' : 'var(--fl-warn-soft)';
    const tag = (m.alerts || []).map(a => ALERT_LABELS[a] || a).join('·') || (isErr ? '异常' : '告警');
    return `<span class="fl-status-pill" style="background:${bg};color:${col}"><i class="fl-dot" style="background:${col}"></i>${C.esc(tag)}</span>`;
  }

  function chainDotsHTML(m) {
    const total = Number(m.chains_total || 0);
    const alive = Number(m.chains_alive || 0);
    if (total <= 0) return '<span style="color:var(--fl-muted)">-</span>';
    const capped = Math.min(total, 8);
    let dots = '';
    for (let i = 0; i < capped; i++) {
      const ok = i < alive;
      dots += `<i style="background:${ok ? 'var(--fl-ok)' : 'var(--fl-err)'}"></i>`;
    }
    return `<span class="fl-chains"><span class="fl-chain-dots">${dots}</span><span class="fl-num" style="color:var(--fl-text-2)">${alive}/${total}</span></span>`;
  }

  function hashCellHTML(m) {
    const rt = Number(m.hashrate_rt || 0);
    const unit = m.hash_unit || 'TH/s';
    let pct = 0;
    if (m.status !== 'offline' && rt > 0) {
      if (m.rated_hash_ghs > 0 && m.hashrate_ghs > 0) {
        pct = Math.min(100, Math.round((m.hashrate_ghs / m.rated_hash_ghs) * 100));
      } else if (m.hashrate_avg > 0) {
        pct = Math.min(100, Math.round((rt / m.hashrate_avg) * 100));
      } else {
        pct = 100;
      }
    }
    const barCol = pct >= 90 ? 'var(--fl-ok)' : (pct >= 60 ? 'var(--fl-warn)' : 'var(--fl-err)');
    return `<div class="fl-hash-cell">
      <span class="fl-num" style="font-weight:650">${rt.toFixed(2)} <span style="font-weight:400;color:var(--fl-muted)">${C.esc(unit)}</span></span>
      <span class="fl-hash-bar"><i style="width:${pct}%;background:${barCol}"></i></span>
    </div>`;
  }

  function tempCellHTML(m) {
    const tMax = Number(m.temp_chip_max || 0);
    const tAvg = Number(m.temp_chip_avg || 0);
    const tBoard = Number(m.temp_board_max || 0);
    if (tMax <= 0 && tAvg <= 0 && tBoard <= 0) return '<span style="color:var(--fl-muted)">-</span>';

    const cfgLimit = (fleetConfig && fleetConfig.max_temp_c) || 85;
    const peakLimit = m.cooling_type === 'hydro' ? Math.max(cfgLimit + 10, 95) : cfgLimit;
    const maxCol = tMax >= peakLimit ? 'var(--fl-err)' : (tMax >= peakLimit - 6 ? 'var(--fl-warn)' : 'var(--fl-text-2)');
    if (tAvg > 0) {
      const avgCol = tAvg >= cfgLimit ? 'var(--fl-err)' : (tAvg >= cfgLimit - 8 ? 'var(--fl-warn)' : 'var(--fl-text)');
      return `<span class="fl-num" style="font-weight:600;color:${avgCol}">均 ${tAvg.toFixed(0)}°</span><span style="color:var(--fl-muted);margin:0 4px">·</span><span class="fl-num" style="color:${maxCol}">峰 ${tMax.toFixed(0)}°</span>`;
    }
    const primary = tMax > 0 ? tMax : tBoard;
    const col = primary >= peakLimit ? 'var(--fl-err)' : 'var(--fl-text)';
    const sub = tBoard > 0 && tMax > 0 ? `<span style="color:var(--fl-muted);margin:0 4px">/</span><span class="fl-num" style="color:var(--fl-text-2)">板 ${tBoard.toFixed(0)}°</span>` : '';
    return `<span class="fl-num" style="font-weight:600;color:${col}">${primary.toFixed(1)}°</span>${sub}`;
  }

  function coolingCellHTML(m) {
    if (m.fan_rpms && m.fan_rpms.length) {
      return `<span class="fl-num" style="color:var(--fl-text-2)">${C.esc(m.fan_rpms.slice(0, 2).join('/'))}</span>`;
    }
    if (m.cooling_type === 'hydro') {
      return `<span class="fl-brand-pill" style="margin:0;color:var(--fl-ba);background:var(--fl-ba-soft)">水冷</span>`;
    }
    return '<span style="color:var(--fl-muted)">-</span>';
  }

  function mountUI() {
    if (mounted) return;
    mounted = true;
    injectStyles();
    const root = document.getElementById('fleetView');
    if (!root) return;

    root.innerHTML = `
      <!-- TOP 5-COLUMN KPI STRIP -->
      <section class="fl-kpi-grid">
        <div class="fl-card fl-kpi">
          <div class="fl-kpi-top">
            <span>纳管矿机 / 在线率</span>
            <span class="fl-num" style="font-weight:650;color:var(--fl-ok)" id="flOnlineRate">0%</span>
          </div>
          <div class="fl-kpi-val">
            <span class="big" id="flTotal">0</span>
            <span style="font-size:12px;color:var(--fl-text-2)">台 · 在线 <b style="color:var(--fl-ok)" id="flOnline">0</b></span>
          </div>
          <div class="fl-ratio-bar">
            <i id="flBarOk" style="width:0%;background:var(--fl-ok)"></i>
            <i id="flBarWarn" style="width:0%;background:var(--fl-warn)"></i>
            <i id="flBarErr" style="width:0%;background:var(--fl-err)"></i>
          </div>
        </div>

        <div class="fl-card fl-kpi">
          <div class="fl-kpi-top">
            <span>实时总算力</span>
            <span class="fl-num" style="font-weight:600;color:var(--fl-accent)" id="flScanShort">未扫描</span>
          </div>
          <div class="fl-kpi-val">
            <span class="big" id="flHashVal">0.00</span>
            <span style="font-size:12px;font-weight:600;color:var(--fl-text-2)" id="flHashUnit">TH/s</span>
          </div>
          <div class="fl-kpi-sub" id="flHashSub">平均 0.00 TH/s</div>
        </div>

        <div class="fl-card fl-kpi">
          <div class="fl-kpi-top">
            <span>实时总功耗 / 能效</span>
            <span class="fl-num" style="color:var(--fl-text-2)" id="flEfficiency">- J/T</span>
          </div>
          <div class="fl-kpi-val">
            <span class="big" id="flPowerVal">0</span>
            <span style="font-size:12px;font-weight:600;color:var(--fl-text-2)" id="flPowerUnit">W</span>
          </div>
          <div class="fl-kpi-sub" id="flCoolingSub">水冷 0 台 · 风冷 0 台</div>
        </div>

        <div class="fl-card fl-kpi fl-triage-card">
          <div class="fl-kpi-top">
            <span>异常巡检快筛（水冷已自动校准温度阈值）</span>
            <div style="display:flex;align-items:center;gap:6px">
              <button type="button" class="fl-btn fl-btn-primary fl-btn-xs" id="flScanBtn">⟳ 扫描网段</button>
              <button type="button" class="fl-btn fl-btn-danger fl-btn-xs hidden" id="flStopScanBtn">停止扫描</button>
              <button type="button" class="fl-btn fl-btn-xs" id="flPwdQuickBtn" title="配置蚂蚁/神马/阿瓦隆默认密码与免密后台">🔑 默认密码</button>
              <button type="button" class="fl-btn fl-btn-xs" id="flCfgBtn">网段设置</button>
            </div>
          </div>
          <div class="fl-triage-grid">
            <button type="button" class="fl-triage-btn" data-fl-quick="high_temp" style="background:var(--fl-err-soft);color:var(--fl-err)">
              <span class="tl">高温告警</span><span class="tv" id="flHighTemp">0</span>
            </button>
            <button type="button" class="fl-triage-btn" data-fl-quick="zero_hash" style="background:var(--fl-warn-soft);color:var(--fl-warn)">
              <span class="tl">零算力</span><span class="tv" id="flZeroHash">0</span>
            </button>
            <button type="button" class="fl-triage-btn" data-fl-quick="chain_fault" style="background:var(--fl-warn-soft);color:var(--fl-warn)">
              <span class="tl">掉板故障</span><span class="tv" id="flChainFault">0</span>
            </button>
            <button type="button" class="fl-triage-btn" data-fl-quick="offline" style="background:var(--fl-surface-2);color:var(--fl-text-2)">
              <span class="tl">离线失联</span><span class="tv" id="flOffline">0</span>
            </button>
          </div>
        </div>
      </section>

      <!-- ACTIVE BATCH JOB PROGRESS CARD -->
      <div id="flJobCard" class="fl-card hidden" style="margin-bottom:14px;padding:12px 16px;border-color:var(--fl-accent)">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:8px">
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
            <span class="fl-status-pill" id="flJobStatusBadge" style="background:var(--fl-accent-soft);color:var(--fl-accent)">执行中</span>
            <span style="font-weight:650;font-size:13px" id="flJobTitle">批量任务</span>
            <span class="fl-num" style="font-size:12px;color:var(--fl-text-2)" id="flJobProgressText">0 / 0</span>
          </div>
          <div style="display:flex;align-items:center;gap:6px">
            <button type="button" class="fl-btn fl-btn-xs" id="flJobToggleDetail">展开明细</button>
            <button type="button" class="fl-btn fl-btn-danger fl-btn-xs hidden" id="flJobCancelBtn">取消任务</button>
            <button type="button" class="fl-btn fl-btn-xs" id="flJobCloseBtn">收起</button>
          </div>
        </div>
        <div style="height:5px;border-radius:999px;background:var(--fl-surface-2);overflow:hidden">
          <div id="flJobBar" style="height:100%;width:0%;background:var(--fl-accent);transition:width .25s"></div>
        </div>
        <div id="flJobDetailWrap" class="hidden" style="margin-top:10px;max-height:220px;overflow-y:auto">
          <table class="fl-table">
            <thead><tr><th>IP</th><th>型号</th><th>结果</th><th>说明</th><th>时间</th></tr></thead>
            <tbody id="flJobItemsTbody"></tbody>
          </table>
        </div>
      </div>

      <!-- MAIN WIDE TABLE CARD -->
      <section class="fl-card">
        <div class="fl-toolbar">
          <div class="fl-toolbar-left">
            <div class="fl-seg" id="flBrandSeg">
              <button type="button" data-fl-brand="all" class="active">全部 <span class="fl-num" id="flCntAll">0</span></button>
              <button type="button" data-fl-brand="antminer">蚂蚁 <span class="fl-num" id="flCntAnt">0</span></button>
              <button type="button" data-fl-brand="whatsminer">神马 <span class="fl-num" id="flCntWm">0</span></button>
              <button type="button" data-fl-brand="avalon">阿瓦隆 <span class="fl-num" id="flCntAv">0</span></button>
              <button type="button" data-fl-brand="generic">通用 <span class="fl-num" id="flCntGen">0</span></button>
            </div>
            <select id="flStatusFilter" class="fl-select">
              <option value="all">状态：全部</option>
              <option value="online">仅正常在线</option>
              <option value="abnormal">告警 / 异常</option>
              <option value="offline">仅离线</option>
              <option value="high_temp">仅高温</option>
              <option value="zero_hash">仅零算力</option>
              <option value="chain_fault">仅掉板</option>
            </select>
            <input id="flSearchInput" class="fl-input" style="min-width:220px" placeholder="搜索 IP / 型号 / 矿工名 / 矿池 / 机位..." />
          </div>
          <div class="fl-toolbar-right">
            <button type="button" class="fl-btn" id="flRefreshBtn">↻ 刷新</button>
            <button type="button" class="fl-btn" id="flExportCsvBtn">↓ CSV</button>
            <button type="button" class="fl-btn" id="flDensityBtn" title="切换表格行高密度">紧凑</button>
          </div>
        </div>

        <div class="fl-table-wrap">
          <table class="fl-table" id="flMainTable">
            <thead>
              <tr>
                <th style="width:32px;padding-left:14px"><input type="checkbox" id="flCheckAll" style="width:auto;cursor:pointer" /></th>
                <th class="th-sort" data-fl-sort="ip">IP / 机位</th>
                <th class="th-sort" data-fl-sort="model">品牌 / 型号</th>
                <th class="th-sort" data-fl-sort="status">状态</th>
                <th class="th-sort fl-r" data-fl-sort="hash">实时算力</th>
                <th class="fl-r">平均算力</th>
                <th>算力板</th>
                <th class="th-sort" data-fl-sort="temp">均温 / 峰值</th>
                <th>散热</th>
                <th class="fl-r">功耗 / 模式</th>
                <th>主矿工名</th>
                <th>矿池地址</th>
                <th class="fl-r">运行时间</th>
                <th class="fl-r" style="padding-right:14px">操作</th>
              </tr>
            </thead>
            <tbody id="flMinerTbody"></tbody>
          </table>
        </div>

        <div class="fl-footer">
          <span id="flTableMeta">显示 0 台矿机 · 勾选任意行弹出底部悬浮批量坞 · 点击行查看右侧详情与诊断</span>
          <span class="fl-num" id="flScanInfo">尚未扫描</span>
        </div>
      </section>

      <!-- FLOATING BATCH ACTION DOCK -->
      <div id="flBatchDock" class="fl-dock-wrap hidden">
        <div class="fl-dock">
          <span style="font-size:12px;font-weight:600;display:inline-flex;align-items:center;gap:6px">
            <i class="fl-dot" style="background:var(--fl-accent)"></i>
            已选 <b class="fl-num" style="color:var(--fl-accent);font-size:13.5px" id="flSelCount">0</b> 台
          </span>
          <span class="fl-dock-sep"></span>
          <button type="button" class="fl-btn fl-btn-primary" id="flBatchPoolBtn">⚡ 批量改矿池</button>
          <button type="button" class="fl-btn" id="flBatchRefreshBtn">↻ 刷新</button>
          <button type="button" class="fl-btn" id="flBatchBlinkOnBtn">💡 点灯</button>
          <button type="button" class="fl-btn" id="flBatchBlinkOffBtn">熄灯</button>
          <select id="flBatchPowerSelect" class="fl-select" style="padding:5px 9px">
            <option value="">功耗模式...</option>
            <option value="power_normal">正常模式</option>
            <option value="power_low">低功耗模式</option>
            <option value="power_sleep">休眠停挖</option>
          </select>
          <button type="button" class="fl-btn" id="flBatchTagBtn">标机位</button>
          <button type="button" class="fl-btn fl-btn-danger" id="flBatchRebootBtn">批量重启</button>
          <button type="button" class="fl-btn fl-btn-danger" id="flBatchDelBtn">移出</button>
          <button type="button" class="fl-btn" id="flSelNoneBtn">✕ 取消</button>
        </div>
      </div>

      <!-- SLIDE-OVER INSPECTOR DRAWER -->
      <div id="flDrawerMask" class="fl-drawer-mask hidden">
        <div class="fl-drawer">
          <div id="flDrawerBody" style="display:flex;flex-direction:column;gap:12px"></div>
          <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;padding-top:14px;margin-top:14px;border-top:1px solid var(--fl-border)">
            <button type="button" class="fl-btn" id="flDrawerDiagBtn">导出脱敏诊断包</button>
            <div style="display:flex;gap:8px">
              <button type="button" class="fl-btn fl-btn-primary" id="flDrawerPoolBtn">修改矿池</button>
              <button type="button" class="fl-btn" id="flDrawerCloseBtn">关闭</button>
            </div>
          </div>
        </div>
      </div>

      <!-- CONFIG & SUBNET MODAL -->
      <div id="flCfgModal" class="modal-mask hidden">
        <div class="sheet" style="max-width:650px;max-height:90vh;overflow-y:auto">
          <div class="card-head">
            <div class="card-title">矿机群控 — 网段扫描与凭证配置</div>
            <button type="button" class="btn-sm" id="flCloseCfgBtn">✕</button>
          </div>
          <div class="field">
            <div class="row" style="justify-content:space-between;margin-bottom:5px">
              <label style="margin:0">扫描网段（支持 CIDR / 范围 / 单 IP，每行或逗号分隔）</label>
              <button type="button" class="btn-soft btn-sm" id="flDetectSubnetsBtn">一键探测本机网段</button>
            </div>
            <textarea id="flCfgSubnets" rows="3" class="mono" placeholder="192.168.8.0/24&#10;192.168.2.1-254"></textarea>
          </div>
          <div class="row-3">
            <div class="field"><label>并发扫描数 (Windows 64 / 软路由 24)</label><input id="flCfgConc" type="number" min="4" max="256" value="64" /></div>
            <div class="field"><label>定时轮询间隔 (秒)</label><input id="flCfgPollSec" type="number" min="10" max="3600" value="30" /></div>
            <div class="field"><label>基准高温阈值 (℃，水冷自动 +10℃)</label><input id="flCfgMaxTemp" type="number" min="50" max="120" value="85" /></div>
          </div>
          <div class="row-2" style="margin-bottom:12px">
            <div class="switch-row">
              <span style="font-size:13px">启用已发现矿机后台定时轮询</span>
              <label class="ios-switch"><input type="checkbox" id="flCfgAutoPoll" /><span class="ios-slider"></span></label>
            </div>
            <div class="switch-row">
              <span style="font-size:13px">点击矿机 IP 本机代理免密进后台</span>
              <label class="ios-switch"><input type="checkbox" id="flCfgAutoLogin" checked /><span class="ios-slider"></span></label>
            </div>
          </div>
          <div class="field" style="max-width:220px"><label>单机探测超时 (毫秒)</label><input id="flCfgTimeout" type="number" min="500" max="15000" value="2500" /></div>
          <div class="field" style="margin-top:8px">
            <label style="font-weight:600;margin-bottom:8px">品牌默认登录密码（用于批量改池 / 重启 / 一键免密进后台）</label>
            <div style="display:flex;flex-direction:column;gap:7px">
              <div class="row" style="gap:6px">
                <span class="fl-brand-pill" style="margin:0;width:62px;text-align:center;color:var(--fl-bm);background:var(--fl-bm-soft)">蚂蚁</span>
                <input id="flDefAntUser" class="mono" style="flex:1" placeholder="默认账号 (root)" value="root" />
                <input id="flDefAntPass" type="password" class="mono" style="flex:1" placeholder="默认密码 (root)" />
                <span class="stat-label" style="width:74px;text-align:right">Digest 免密</span>
              </div>
              <div class="row" style="gap:6px">
                <span class="fl-brand-pill" style="margin:0;width:62px;text-align:center;color:var(--fl-bw);background:var(--fl-bw-soft)">神马</span>
                <input id="flDefWmUser" class="mono" style="flex:1" placeholder="默认账号 (admin)" value="admin" />
                <input id="flDefWmPass" type="password" class="mono" style="flex:1" placeholder="默认密码 (admin)" />
                <span class="stat-label" style="width:74px;text-align:right">自动填充</span>
              </div>
              <div class="row" style="gap:6px">
                <span class="fl-brand-pill" style="margin:0;width:62px;text-align:center;color:var(--fl-ba);background:var(--fl-ba-soft)">阿瓦隆</span>
                <input id="flDefAvUser" class="mono" style="flex:1" placeholder="默认账号 (root)" value="root" />
                <input id="flDefAvPass" type="password" class="mono" style="flex:1" placeholder="出厂留空或自定义" />
                <span class="stat-label" style="width:74px;text-align:right">自动填充</span>
              </div>
            </div>
          </div>
          <div class="field" style="margin-top:10px">
            <div class="row" style="justify-content:space-between;margin-bottom:6px">
              <label style="margin:0">特定机型 / 网段专属密码覆盖（优先级高于上方品牌默认）</label>
              <button type="button" class="btn-sm" id="flAddCredBtn">+ 新增专属规则</button>
            </div>
            <div id="flCredList" style="display:flex;flex-direction:column;gap:8px"></div>
          </div>
          <div class="row" style="justify-content:flex-end;margin-top:16px">
            <button type="button" id="flCancelCfgBtn">取消</button>
            <button type="button" class="btn-soft" id="flSaveAndScanBtn">保存并立即扫描</button>
            <button type="button" class="btn-primary" id="flSaveCfgBtn">保存配置</button>
          </div>
        </div>
      </div>

      <!-- BATCH POOL MODAL -->
      <div id="flPoolModal" class="modal-mask hidden">
        <div class="sheet" style="max-width:680px;max-height:92vh;overflow-y:auto">
          <div class="card-head">
            <div class="card-title">批量修改矿池（已选 <span id="flPoolSelCnt">0</span> 台）</div>
            <button type="button" class="btn-sm" id="flClosePoolBtn">✕</button>
          </div>
          <div class="card" style="padding:12px 14px;margin-bottom:12px;background:var(--surface-2)">
            <div style="font-size:12px;font-weight:600;margin-bottom:8px">⚡ 一键指向本机 AeroTunnel 加密隧道端口（独家联动）</div>
            <div class="row" style="gap:8px">
              <input id="flTunnelLanIP" class="mono" style="max-width:155px" placeholder="本机局域网 IP" />
              <select id="flTunnelMapSel" style="flex:1;min-width:200px"></select>
              <button type="button" class="btn-soft btn-sm" id="flApplyTunnelPoolBtn">填入矿池 1</button>
            </div>
            <div class="stat-label" style="margin-top:6px;line-height:1.5">提示：<b>合并挖矿</b>（如 LTC+DOGE/BELLS、BTC+FB/ELA）仅需连接单一主币端口；下方矿池 1/2/3 为同算法主备容灾槽，<b>双挖机型</b>的第二算法请指向本机第二个对应币种映射端口。</div>
          </div>
          <div style="margin-bottom:10px">
            <div class="stat-label" style="margin-bottom:6px">矿工名规则快捷插入（点击追加至矿池 1 矿工名模板）：</div>
            <div class="row" style="gap:6px">
              <button type="button" class="btn-sm" data-fl-tpl=".{ip3}x{ip4}">.{ip3}x{ip4} (IP后两段)</button>
              <button type="button" class="btn-sm" data-fl-tpl=".{ip4}">.{ip4} (末段)</button>
              <button type="button" class="btn-sm" data-fl-tpl=".{orig_suffix}">.{orig_suffix} (保留原后缀)</button>
              <button type="button" class="btn-sm" data-fl-tpl=".{mac4}">.{mac4} (MAC后4位)</button>
              <button type="button" class="btn-sm" data-fl-tpl=".{tag}">.{tag} (机位备注)</button>
            </div>
          </div>
          <div class="field">
            <label>矿池 1（主池，必填）</label>
            <div class="row-3">
              <input id="flPool1Url" class="mono" placeholder="stratum+tcp://192.168.8.8:15800" />
              <input id="flPool1User" class="mono" placeholder="钱包名.{ip3}x{ip4}" />
              <input id="flPool1Pass" class="mono" value="x" placeholder="密码 (默认 x)" />
            </div>
          </div>
          <div class="field">
            <label>矿池 2（备用池 1，可选）</label>
            <div class="row-3">
              <input id="flPool2Url" class="mono" placeholder="可选" />
              <input id="flPool2User" class="mono" placeholder="留空则跟随或清空" />
              <input id="flPool2Pass" class="mono" value="x" placeholder="密码" />
            </div>
          </div>
          <div class="field">
            <label>矿池 3（备用池 2，可选）</label>
            <div class="row-3">
              <input id="flPool3Url" class="mono" placeholder="可选" />
              <input id="flPool3User" class="mono" placeholder="留空则跟随或清空" />
              <input id="flPool3Pass" class="mono" value="x" placeholder="密码" />
            </div>
          </div>
          <div class="card" style="padding:10px 12px;margin-bottom:14px;background:var(--surface-2)">
            <div class="row" style="justify-content:space-between;margin-bottom:6px">
              <span style="font-size:12px;font-weight:600">下发矿工名实时预览（前 5 台）</span>
              <button type="button" class="btn-sm" id="flPreviewPoolBtn">刷新预览</button>
            </div>
            <div id="flPoolPreviewBox" class="mono" style="font-size:11.5px;color:var(--text-2);line-height:1.6">填写矿池后点击「刷新预览」核对每台矿机最终矿工名</div>
          </div>
          <div class="row" style="justify-content:flex-end">
            <button type="button" id="flCancelPoolBtn">取消</button>
            <button type="button" class="btn-primary" id="flDoBatchPoolBtn">确认批量下发</button>
          </div>
        </div>
      </div>
    `;

    applyDensity();
    bindEvents();
  }

  function applyDensity() {
    const tbl = document.getElementById('flMainTable');
    const btn = document.getElementById('flDensityBtn');
    if (tbl) tbl.classList.toggle('is-comfortable', !compactMode);
    if (btn) btn.textContent = compactMode ? '紧凑' : '舒适';
    localStorage.setItem('aero_fleet_density', compactMode ? 'compact' : 'comfortable');
  }

  function syncQuickButtons() {
    document.querySelectorAll('[data-fl-quick]').forEach(btn => {
      btn.classList.toggle('is-active', filterStatus === btn.dataset.flQuick);
    });
  }

  function bindEvents() {
    document.getElementById('flDensityBtn').onclick = () => { compactMode = !compactMode; applyDensity(); };

    document.querySelectorAll('[data-fl-brand]').forEach(btn => {
      btn.onclick = () => {
        filterBrand = btn.dataset.flBrand;
        document.querySelectorAll('[data-fl-brand]').forEach(b => b.classList.toggle('active', b === btn));
        renderTable();
      };
    });

    document.getElementById('flStatusFilter').onchange = e => {
      filterStatus = e.target.value;
      syncQuickButtons();
      renderTable();
    };
    document.getElementById('flSearchInput').oninput = e => {
      filterQuery = e.target.value.trim().toLowerCase();
      renderTable();
    };

    document.querySelectorAll('[data-fl-quick]').forEach(btn => {
      btn.onclick = () => {
        const q = btn.dataset.flQuick;
        filterStatus = filterStatus === q ? 'all' : q;
        document.getElementById('flStatusFilter').value = filterStatus;
        syncQuickButtons();
        renderTable();
      };
    });

    document.querySelectorAll('[data-fl-sort]').forEach(th => {
      th.onclick = () => {
        const f = th.dataset.flSort;
        if (sortField === f) sortDir = sortDir === 'asc' ? 'desc' : 'asc';
        else { sortField = f; sortDir = f === 'hash' || f === 'temp' ? 'desc' : 'asc'; }
        renderTable();
      };
    });

    document.getElementById('flCheckAll').onchange = e => {
      const checked = e.target.checked;
      for (const m of filteredMiners()) {
        if (checked) selectedIPs.add(m.ip);
        else selectedIPs.delete(m.ip);
      }
      renderTable();
    };
    document.getElementById('flSelNoneBtn').onclick = () => { selectedIPs.clear(); renderTable(); };

    document.getElementById('flScanBtn').onclick = async () => {
      const subnets = (fleetConfig && fleetConfig.subnets) || [];
      if (!subnets.length) {
        openConfigModal(true);
        C.toast('请先确认或探测要扫描的局域网网段');
        return;
      }
      await startScan(subnets);
    };
    document.getElementById('flStopScanBtn').onclick = async () => {
      try {
        await C.api('/api/fleet/scan/stop', 'POST', {});
        C.toast('已发送停止扫描指令');
        fetchState();
      } catch (e) { C.toast(e.message || '停止失败', true); }
    };
    document.getElementById('flRefreshBtn').onclick = async () => {
      try {
        C.toast('正在刷新全部已知矿机状态...');
        const d = await C.api('/api/fleet/refresh', 'POST', { ips: [] });
        C.toast(`刷新完成：在线 ${d.online || 0} 台，失败 ${d.failed || 0} 台`);
        fetchState();
      } catch (e) { C.toast(e.message || '刷新失败', true); }
    };

    document.getElementById('flCfgBtn').onclick = () => openConfigModal(false);
    document.getElementById('flPwdQuickBtn').onclick = () => openConfigModal(false);
    document.getElementById('flCloseCfgBtn').onclick = () => document.getElementById('flCfgModal').classList.add('hidden');
    document.getElementById('flCancelCfgBtn').onclick = () => document.getElementById('flCfgModal').classList.add('hidden');
    document.getElementById('flDetectSubnetsBtn').onclick = detectSubnets;
    document.getElementById('flAddCredBtn').onclick = () => appendCredRow({ brand: 'antminer', model: '', cidr: '', username: 'root', has_password: false });
    document.getElementById('flSaveCfgBtn').onclick = () => saveConfig(false);
    document.getElementById('flSaveAndScanBtn').onclick = () => saveConfig(true);
    document.getElementById('flExportCsvBtn').onclick = () => { window.location.href = C.apiURL('/api/fleet/export.csv'); };

    // Floating dock batch actions
    document.getElementById('flBatchPoolBtn').onclick = () => openPoolModal(Array.from(selectedIPs));
    document.getElementById('flBatchRefreshBtn').onclick = async () => {
      const ips = Array.from(selectedIPs);
      if (!ips.length) return;
      try {
        const d = await C.api('/api/fleet/refresh', 'POST', { ips });
        C.toast(`已刷新 ${ips.length} 台（在线 ${d.online || 0}，失败 ${d.failed || 0}）`);
        fetchState();
      } catch (e) { C.toast(e.message || '刷新失败', true); }
    };
    document.getElementById('flBatchBlinkOnBtn').onclick = () => runBatchAction(Array.from(selectedIPs), 'blink_on', false);
    document.getElementById('flBatchBlinkOffBtn').onclick = () => runBatchAction(Array.from(selectedIPs), 'blink_off', false);
    document.getElementById('flBatchPowerSelect').onchange = e => {
      const act = e.target.value; e.target.value = '';
      if (act) runBatchAction(Array.from(selectedIPs), act, true);
    };
    document.getElementById('flBatchRebootBtn').onclick = () => runBatchAction(Array.from(selectedIPs), 'reboot', true);
    document.getElementById('flBatchTagBtn').onclick = async () => {
      const ips = Array.from(selectedIPs);
      if (!ips.length) return;
      const tag = window.prompt(`为选中的 ${ips.length} 台矿机设置机位/备注（留空清除）：`, '');
      if (tag === null) return;
      try {
        await C.api('/api/fleet/miners/tag', 'POST', { ips, tag });
        C.toast('已更新机位备注');
        fetchState();
      } catch (e) { C.toast(e.message || '更新失败', true); }
    };
    document.getElementById('flBatchDelBtn').onclick = async () => {
      const ips = Array.from(selectedIPs);
      if (!ips.length) return;
      if (!window.confirm(`确认将选中的 ${ips.length} 台矿机从本地台账中移除？（不会影响矿机本身运行）`)) return;
      try {
        await C.api('/api/fleet/miners/delete', 'POST', { ips });
        ips.forEach(ip => selectedIPs.delete(ip));
        C.toast('已从台账移除');
        fetchState();
      } catch (e) { C.toast(e.message || '移除失败', true); }
    };

    // Job card controls
    document.getElementById('flJobToggleDetail').onclick = () => {
      jobDetailOpen = !jobDetailOpen;
      document.getElementById('flJobDetailWrap').classList.toggle('hidden', !jobDetailOpen);
      document.getElementById('flJobToggleDetail').textContent = jobDetailOpen ? '收起明细' : '展开明细';
    };
    document.getElementById('flJobCancelBtn').onclick = async () => {
      try { await C.api('/api/fleet/job/cancel', 'POST', {}); C.toast('已发送取消指令'); }
      catch (e) { C.toast(e.message || '取消失败', true); }
    };
    document.getElementById('flJobCloseBtn').onclick = () => document.getElementById('flJobCard').classList.add('hidden');

    // Drawer controls
    document.getElementById('flDrawerCloseBtn').onclick = closeDrawer;
    document.getElementById('flDrawerMask').onclick = e => { if (e.target.id === 'flDrawerMask') closeDrawer(); };
    document.getElementById('flDrawerDiagBtn').onclick = () => {
      if (drawerIP) window.location.href = C.apiURL('/api/fleet/diagnose?ip=' + encodeURIComponent(drawerIP));
    };
    document.getElementById('flDrawerPoolBtn').onclick = () => {
      if (drawerIP) { closeDrawer(); openPoolModal([drawerIP]); }
    };

    // Pool modal controls
    document.getElementById('flClosePoolBtn').onclick = () => document.getElementById('flPoolModal').classList.add('hidden');
    document.getElementById('flCancelPoolBtn').onclick = () => document.getElementById('flPoolModal').classList.add('hidden');
    document.getElementById('flApplyTunnelPoolBtn').onclick = () => {
      const ip = document.getElementById('flTunnelLanIP').value.trim();
      const port = document.getElementById('flTunnelMapSel').value;
      if (!ip || !port) return C.toast('请先在「加密隧道」中启用至少一个本地端口映射并填写本机局域网 IP', true);
      document.getElementById('flPool1Url').value = `stratum+tcp://${ip}:${port}`;
      previewPools();
    };
    document.querySelectorAll('[data-fl-tpl]').forEach(btn => {
      btn.onclick = () => {
        const suffix = btn.dataset.flTpl;
        const el = document.getElementById('flPool1User');
        if (!el.value.includes(suffix)) el.value = (el.value || 'wallet') + suffix;
        previewPools();
      };
    });
    document.getElementById('flPreviewPoolBtn').onclick = previewPools;
    document.getElementById('flDoBatchPoolBtn').onclick = submitBatchPools;
  }

  function closeDrawer() {
    drawerIP = '';
    document.getElementById('flDrawerMask').classList.add('hidden');
  }

  function openDrawer(ip) {
    const m = (fleetState && fleetState.miners || []).find(x => x.ip === ip);
    if (!m) return;
    drawerIP = ip;
    const safeIP = C.esc(m.ip);
    const total = Number(m.chains_total || 0);
    const alive = Number(m.chains_alive || 0);
    let chainCards = '';
    for (let i = 0; i < total; i++) {
      const ok = i < alive;
      chainCards += `<div style="border-radius:6px;padding:7px 4px;text-align:center;font-size:11.5px;font-family:ui-monospace,Consolas,monospace;background:${ok ? 'var(--fl-ok-soft)' : 'var(--fl-err-soft)'};color:${ok ? 'var(--fl-ok)' : 'var(--fl-err)'}">板 #${i + 1}<br><b>${ok ? '正常' : '异常'}</b></div>`;
    }
    const poolsHTML = (m.pools && m.pools.length) ? m.pools.map((p, idx) => `
      <div style="padding:6px 0;${idx > 0 ? 'border-top:1px solid var(--fl-border)' : ''}">
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">矿池 #${idx + 1} (${C.esc(p.status || '-')})</span><span class="fl-num">${C.esc(p.url || '-')}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">矿工名</span><span class="fl-num" style="word-break:break-all;text-align:right">${C.esc(p.user || '-')}</span></div>
      </div>`).join('') : '<div style="font-size:12px;color:var(--fl-muted)">暂无矿池信息</div>';

    const proxyHref = C.apiURL('/api/fleet/webproxy/' + encodeURIComponent(m.ip) + '/');
    const directHref = 'http://' + m.ip + '/';
    const pwrValText = m.power_watts > 0 ? ((m.power_estimated ? '~' : '') + m.power_watts + ' W' + (m.power_estimated ? ' (估)' : '')) : '-';

    document.getElementById('flDrawerBody').innerHTML = `
      <div style="display:flex;align-items:flex-start;justify-content:space-between;gap:10px">
        <div>
          <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">
            <a href="${C.esc(proxyHref)}" target="_blank" rel="noopener" class="fl-num" style="font-size:16px;font-weight:700;color:var(--fl-accent);text-decoration:none" title="本机代理免密打开后台">${safeIP}</a>
            <a href="${C.esc(proxyHref)}" target="_blank" rel="noopener" class="fl-btn fl-btn-soft fl-btn-xs" style="text-decoration:none">⚡ 免密后台</a>
            <a href="${C.esc(directHref)}" target="_blank" rel="noopener" class="fl-btn fl-btn-xs" style="text-decoration:none">直连 ↗</a>
            ${m.tag ? `<span class="fl-tag-pill" style="margin:0">${C.esc(m.tag)}</span>` : ''}
          </div>
          <div style="font-size:12px;color:var(--fl-text-2);margin-top:4px">${C.esc(m.model || '-')} · ${C.esc(BRAND_FULL[m.brand] || m.brand)}</div>
          <div class="fl-num" style="font-size:11.5px;color:var(--fl-muted);margin-top:2px">固件: ${C.esc(m.firmware || '-')}</div>
        </div>
        ${statusChipHTML(m)}
      </div>

      <div class="fl-d-grid3">
        <div class="fl-d-box">
          <div style="font-size:11px;color:var(--fl-muted)">实时 / 平均算力</div>
          <div class="fl-num" style="font-size:14px;font-weight:700;margin-top:3px">${Number(m.hashrate_rt || 0).toFixed(2)} ${C.esc(m.hash_unit || 'TH/s')}</div>
          <div class="fl-num" style="font-size:11px;color:var(--fl-text-2)">均 ${Number(m.hashrate_avg || 0).toFixed(2)}</div>
        </div>
        <div class="fl-d-box">
          <div style="font-size:11px;color:var(--fl-muted)">温度 (均/峰)</div>
          <div class="fl-num" style="font-size:14px;font-weight:700;margin-top:3px">${m.temp_chip_avg > 0 ? m.temp_chip_avg.toFixed(0) + '° / ' : ''}${m.temp_chip_max > 0 ? m.temp_chip_max.toFixed(1) + '°' : '-'}</div>
          <div class="fl-num" style="font-size:11px;color:var(--fl-text-2)">${m.cooling_type === 'hydro' ? '水冷散热' : ((m.fan_rpms || []).join('/') || '风冷')}</div>
        </div>
        <div class="fl-d-box">
          <div style="font-size:11px;color:var(--fl-muted)">功耗 / 能效</div>
          <div class="fl-num" style="font-size:14px;font-weight:700;margin-top:3px">${C.esc(pwrValText)}</div>
          <div class="fl-num" style="font-size:11px;color:var(--fl-text-2)">${m.power_rate_jt > 0 ? m.power_rate_jt.toFixed(1) + ' J/T' : C.esc(POWER_LABELS[m.power_mode] || m.power_mode || '-')}</div>
        </div>
      </div>

      <div class="fl-d-box">
        <div style="font-size:12px;font-weight:650;margin-bottom:6px">设备信息</div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">MAC 地址</span><span class="fl-num">${C.esc(m.mac || '-')}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">运行时间</span><span class="fl-num">${m.uptime_sec > 0 ? C.fmtDur(m.uptime_sec) : '-'}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">份额 (接受/拒绝)</span><span class="fl-num">${m.accepted || 0} / ${m.rejected || 0} (${Number(m.reject_rate || 0).toFixed(2)}%)</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">最后更新</span><span class="fl-num">${C.fmtStamp(m.updated_at_ts)}</span></div>
        ${m.last_error ? `<div class="fl-d-kv"><span style="color:var(--fl-err)">最近错误</span><span style="color:var(--fl-err);text-align:right">${C.esc(m.last_error)}</span></div>` : ''}
      </div>

      ${total > 0 ? `<div class="fl-d-box">
        <div style="font-size:12px;font-weight:650;margin-bottom:8px">算力板状态 (${alive}/${total})</div>
        <div style="display:grid;grid-template-columns:repeat(${Math.min(total, 4)},minmax(0,1fr));gap:6px">${chainCards}</div>
      </div>` : ''}

      <div class="fl-d-box">
        <div style="font-size:12px;font-weight:650;margin-bottom:4px">矿池配置</div>
        ${poolsHTML}
      </div>

      <div style="display:flex;gap:6px;flex-wrap:wrap">
        <button type="button" class="fl-btn" id="flDrvTagBtn">编辑机位</button>
        <button type="button" class="fl-btn" id="flDrvRefreshBtn">单机刷新</button>
        <button type="button" class="fl-btn" id="flDrvBlinkBtn">${m.blink_on ? '关闭点灯' : '开启点灯'}</button>
        <button type="button" class="fl-btn fl-btn-danger" id="flDrvRebootBtn">重启矿机</button>
      </div>
    `;

    document.getElementById('flDrvTagBtn').onclick = async () => {
      const tag = window.prompt(`设置 ${m.ip} 的机位/备注：`, m.tag || '');
      if (tag === null) return;
      await C.api('/api/fleet/miners/tag', 'POST', { ips: [m.ip], tag });
      C.toast('已更新机位');
      await fetchState();
      openDrawer(m.ip);
    };
    document.getElementById('flDrvRefreshBtn').onclick = async () => {
      await C.api('/api/fleet/refresh', 'POST', { ips: [m.ip] });
      C.toast('已刷新 ' + m.ip);
      await fetchState();
      openDrawer(m.ip);
    };
    document.getElementById('flDrvBlinkBtn').onclick = () => runBatchAction([m.ip], m.blink_on ? 'blink_off' : 'blink_on', false);
    document.getElementById('flDrvRebootBtn').onclick = () => runBatchAction([m.ip], 'reboot', true);

    document.getElementById('flDrawerMask').classList.remove('hidden');
  }

  function openPoolModal(ips) {
    if (!ips.length) return C.toast('请先勾选至少一台矿机', true);
    poolModalTargetIPs = ips.slice();
    document.getElementById('flPoolSelCnt').textContent = String(ips.length);
    document.getElementById('flTunnelLanIP').value = localLanIP || '';

    const sel = document.getElementById('flTunnelMapSel');
    if (tunnelMappings.length) {
      sel.innerHTML = tunnelMappings.map(m => `<option value="${C.esc(m.local_port)}">${C.esc(m.name || ('端口 ' + m.local_port))} (:${C.esc(m.local_port)} → 远端:${C.esc(m.remote_port)})</option>`).join('');
    } else {
      sel.innerHTML = '<option value="">当前无已启用的本地隧道映射</option>';
    }

    const first = (fleetState && fleetState.miners || []).find(m => m.ip === ips[0]);
    if (first && first.pools && first.pools.length && !document.getElementById('flPool1Url').value) {
      document.getElementById('flPool1Url').value = first.pools[0].url || '';
      const u = first.pools[0].user || '';
      const prefix = u.includes('.') ? u.slice(0, u.indexOf('.')) : (u || 'wallet');
      document.getElementById('flPool1User').value = prefix + '.{ip3}x{ip4}';
    }

    document.getElementById('flPoolModal').classList.remove('hidden');
    if (document.getElementById('flPool1Url').value.trim()) previewPools();
  }

  function collectPoolTargets() {
    const out = [];
    for (let i = 1; i <= 3; i++) {
      const url = document.getElementById(`flPool${i}Url`).value.trim();
      const user = document.getElementById(`flPool${i}User`).value.trim();
      const pass = document.getElementById(`flPool${i}Pass`).value;
      if (url) out.push({ url, user_template: user, pass });
    }
    return out;
  }

  async function previewPools() {
    const targets = collectPoolTargets();
    const box = document.getElementById('flPoolPreviewBox');
    if (!targets.length) { box.textContent = '请先填写矿池 1 地址'; return; }
    try {
      const d = await C.api('/api/fleet/preview-pools', 'POST', { ips: poolModalTargetIPs.slice(0, 5), targets });
      if (!d.ok) { box.textContent = d.error || '预览失败'; return; }
      box.innerHTML = (d.previews || []).map(p => {
        const p0 = (p.pools && p.pools[0]) || {};
        return `<div><b>${C.esc(p.ip)}</b> (${C.esc(p.model || '-')}) → ${C.esc(p0.url || '-')} | 矿工: <b>${C.esc(p0.user || '-')}</b></div>`;
      }).join('') || '无可预览项';
    } catch (e) { box.textContent = e.message || '预览失败'; }
  }

  async function submitBatchPools() {
    const targets = collectPoolTargets();
    if (!targets.length) return C.toast('请填写至少一个矿池地址', true);
    if (!window.confirm(`确认向 ${poolModalTargetIPs.length} 台矿机批量下发新矿池配置？矿机应用后通常会短暂重连。`)) return;
    try {
      const d = await C.api('/api/fleet/batch/pools', 'POST', { ips: poolModalTargetIPs, targets });
      if (!d.ok) return C.toast(d.error || '下发失败', true);
      document.getElementById('flPoolModal').classList.add('hidden');
      document.getElementById('flJobCard').classList.remove('hidden');
      C.toast('批量改矿池任务已启动');
      fetchState();
    } catch (e) { C.toast(e.message || '下发失败', true); }
  }

  async function runBatchAction(ips, action, needConfirm) {
    if (!ips.length) return C.toast('请先勾选至少一台矿机', true);
    const labelMap = {
      reboot: '重启', blink_on: '开启定位点灯', blink_off: '关闭定位点灯',
      power_normal: '切换至正常功耗', power_low: '切换至低功耗模式', power_sleep: '切换至休眠停挖'
    };
    const lbl = labelMap[action] || action;
    if (needConfirm && !window.confirm(`确认对选中的 ${ips.length} 台矿机执行「${lbl}」？`)) return;
    try {
      const d = await C.api('/api/fleet/batch/action', 'POST', { ips, action });
      if (!d.ok) return C.toast(d.error || '执行失败', true);
      document.getElementById('flJobCard').classList.remove('hidden');
      C.toast(`批量${lbl}任务已启动`);
      fetchState();
    } catch (e) { C.toast(e.message || '执行失败', true); }
  }

  async function startScan(subnets) {
    try {
      const d = await C.api('/api/fleet/scan', 'POST', { subnets });
      if (!d.ok) return C.toast(d.error || '启动扫描失败', true);
      C.toast('已启动网段扫描');
      fetchState();
    } catch (e) { C.toast(e.message || '启动扫描失败', true); }
  }

  function openConfigModal(autoDetectIfEmpty) {
    const cfg = fleetConfig || { enabled: true, concurrency: 64, poll_interval_sec: 30, max_temp_c: 85, timeout_ms: 2500, auto_login_proxy: true, subnets: [], credentials: [] };
    document.getElementById('flCfgSubnets').value = (cfg.subnets || []).join('\n');
    document.getElementById('flCfgConc').value = cfg.concurrency || 64;
    document.getElementById('flCfgPollSec').value = cfg.poll_interval_sec || 30;
    document.getElementById('flCfgMaxTemp').value = cfg.max_temp_c || 85;
    document.getElementById('flCfgTimeout').value = cfg.timeout_ms || 2500;
    document.getElementById('flCfgAutoPoll').checked = !!cfg.auto_poll;
    document.getElementById('flCfgAutoLogin').checked = cfg.auto_login_proxy !== false;

    // Split brand-level defaults vs per-model/CIDR override rules.
    const brandDefs = { antminer: null, whatsminer: null, avalon: null };
    const overrides = [];
    (cfg.credentials || []).forEach(c => {
      const b = String(c.brand || '').toLowerCase();
      if ((b === 'antminer' || b === 'whatsminer' || b === 'avalon') && !c.model && !c.cidr && !brandDefs[b]) {
        brandDefs[b] = c;
      } else {
        overrides.push(c);
      }
    });
    const fillDef = (idU, idP, rec, defU, defHint) => {
      const uEl = document.getElementById(idU);
      const pEl = document.getElementById(idP);
      uEl.value = rec ? (rec.username || defU) : defU;
      pEl.value = '';
      pEl.dataset.hasPwd = (rec && rec.has_password) ? '1' : '0';
      pEl.placeholder = (rec && rec.has_password) ? '已保存(留空保持原密码)' : defHint;
    };
    fillDef('flDefAntUser', 'flDefAntPass', brandDefs.antminer, 'root', '出厂默认 root (留空用默认)');
    fillDef('flDefWmUser', 'flDefWmPass', brandDefs.whatsminer, 'admin', '出厂默认 admin (留空用默认)');
    fillDef('flDefAvUser', 'flDefAvPass', brandDefs.avalon, 'root', '出厂默认空密码');

    const list = document.getElementById('flCredList');
    list.innerHTML = '';
    overrides.forEach(c => appendCredRow(c));

    document.getElementById('flCfgModal').classList.remove('hidden');
    if (autoDetectIfEmpty && !(cfg.subnets || []).length) detectSubnets();
  }

  function appendCredRow(c) {
    const list = document.getElementById('flCredList');
    const row = document.createElement('div');
    row.className = 'row';
    row.style.gap = '6px';
    row.innerHTML = `
      <select class="fl-c-brand" style="width:112px">
        <option value="antminer"${c.brand === 'antminer' ? ' selected' : ''}>蚂蚁</option>
        <option value="whatsminer"${c.brand === 'whatsminer' ? ' selected' : ''}>神马</option>
        <option value="avalon"${c.brand === 'avalon' ? ' selected' : ''}>阿瓦隆</option>
        <option value="*"${c.brand === '*' ? ' selected' : ''}>通用 (*)</option>
      </select>
      <input class="fl-c-model mono" style="width:92px" placeholder="型号(如S21)" value="${C.esc(c.model || '')}" />
      <input class="fl-c-cidr mono" style="width:118px" placeholder="网段(可选)" value="${C.esc(c.cidr || '')}" />
      <input class="fl-c-user mono" style="flex:1;min-width:75px" placeholder="账号" value="${C.esc(c.username || '')}" />
      <input class="fl-c-pass mono" type="password" style="flex:1;min-width:85px" placeholder="${c.has_password ? '已保存(留空不变)' : '密码'}" data-has-pwd="${c.has_password ? '1' : '0'}" />
      <button type="button" class="btn-danger btn-sm fl-c-del">删</button>
    `;
    row.querySelector('.fl-c-del').onclick = () => row.remove();
    list.appendChild(row);
  }

  async function detectSubnets() {
    try {
      const d = await C.api('/api/fleet/detect-subnets');
      if (d.ok && d.subnets && d.subnets.length) {
        const ta = document.getElementById('flCfgSubnets');
        const existing = ta.value.split(/[\n,;]+/).map(s => s.trim()).filter(Boolean);
        ta.value = Array.from(new Set(existing.concat(d.subnets))).join('\n');
        C.toast(`探测到 ${d.subnets.length} 个本机局域网网段`);
      } else {
        C.toast('未自动探测到私有局域网网段，请手动输入', true);
      }
    } catch (e) { C.toast(e.message || '探测失败', true); }
  }

  async function saveConfig(andScan) {
    const subnets = document.getElementById('flCfgSubnets').value.split(/[\n,;]+/).map(s => s.trim()).filter(Boolean);
    const creds = [];
    const collectBrandDef = (brand, idU, idP, factoryPwd) => {
      const u = document.getElementById(idU).value.trim();
      const pEl = document.getElementById(idP);
      const pwd = pEl.value;
      const keep = !pwd && pEl.dataset.hasPwd === '1';
      if (u || pwd || keep) {
        creds.push({ brand, model: '', cidr: '', username: u, password: pwd || (keep ? '' : factoryPwd), keep_password: keep });
      }
    };
    collectBrandDef('antminer', 'flDefAntUser', 'flDefAntPass', 'root');
    collectBrandDef('whatsminer', 'flDefWmUser', 'flDefWmPass', 'admin');
    collectBrandDef('avalon', 'flDefAvUser', 'flDefAvPass', '');

    Array.from(document.querySelectorAll('#flCredList > div')).forEach(row => {
      const passEl = row.querySelector('.fl-c-pass');
      const pwd = passEl.value;
      creds.push({
        brand: row.querySelector('.fl-c-brand').value,
        model: row.querySelector('.fl-c-model').value.trim(),
        cidr: row.querySelector('.fl-c-cidr').value.trim(),
        username: row.querySelector('.fl-c-user').value.trim(),
        password: pwd,
        keep_password: !pwd && passEl.dataset.hasPwd === '1'
      });
    });
    const payload = {
      enabled: true,
      subnets,
      concurrency: Number(document.getElementById('flCfgConc').value) || 64,
      poll_interval_sec: Number(document.getElementById('flCfgPollSec').value) || 30,
      auto_poll: document.getElementById('flCfgAutoPoll').checked,
      auto_login_proxy: document.getElementById('flCfgAutoLogin').checked,
      max_temp_c: Number(document.getElementById('flCfgMaxTemp').value) || 85,
      timeout_ms: Number(document.getElementById('flCfgTimeout').value) || 2500,
      credentials: creds
    };
    try {
      const d = await C.api('/api/fleet/config', 'POST', payload);
      if (!d.ok) return C.toast(d.error || '保存失败', true);
      document.getElementById('flCfgModal').classList.add('hidden');
      C.toast('群控配置已保存');
      await fetchState();
      if (andScan) await startScan(subnets);
    } catch (e) { C.toast(e.message || '保存失败', true); }
  }

  function filteredMiners() {
    const list = (fleetState && fleetState.miners) ? fleetState.miners.slice() : [];
    const out = list.filter(m => {
      if (filterBrand !== 'all' && m.brand !== filterBrand) return false;
      if (filterStatus === 'online' && m.status !== 'online') return false;
      if (filterStatus === 'abnormal' && m.status !== 'warn' && m.status !== 'error') return false;
      if (filterStatus === 'offline' && m.status !== 'offline') return false;
      if (filterStatus === 'high_temp' && !(m.alerts || []).includes('high_temp')) return false;
      if (filterStatus === 'zero_hash' && !(m.alerts || []).includes('zero_hash')) return false;
      if (filterStatus === 'chain_fault' && !(m.alerts || []).includes('chain_fault')) return false;
      if (filterQuery) {
        const pool0 = (m.pools && m.pools[0]) || {};
        const hay = `${m.ip} ${m.model || ''} ${m.brand || ''} ${m.tag || ''} ${m.mac || ''} ${pool0.url || ''} ${pool0.user || ''}`.toLowerCase();
        if (!hay.includes(filterQuery)) return false;
      }
      return true;
    });

    out.sort((a, b) => {
      let cmp = 0;
      if (sortField === 'ip') {
        const na = C.parseIPv4Num(a.ip), nb = C.parseIPv4Num(b.ip);
        cmp = (na !== null && nb !== null) ? (na - nb) : String(a.ip).localeCompare(String(b.ip));
      } else if (sortField === 'model') {
        cmp = String(a.model || '').localeCompare(String(b.model || ''));
      } else if (sortField === 'status') {
        const rank = { error: 0, warn: 1, offline: 2, online: 3 };
        cmp = (rank[a.status] ?? 9) - (rank[b.status] ?? 9);
      } else if (sortField === 'hash') {
        cmp = (a.hashrate_ghs || 0) - (b.hashrate_ghs || 0);
      } else if (sortField === 'temp') {
        cmp = (a.temp_chip_max || 0) - (b.temp_chip_max || 0);
      }
      return sortDir === 'desc' ? -cmp : cmp;
    });
    return out;
  }

  function renderAll() {
    if (!fleetState) return;
    const sum = fleetState.summary || {};
    const navBadge = document.getElementById('fleetNavCount');
    if (navBadge) navBadge.textContent = String(sum.total || 0);
    if (!mounted) return;

    const total = Number(sum.total || 0);
    const onlineLike = Number(sum.online || 0) + Number(sum.warn || 0) + Number(sum.error || 0);
    const rate = total > 0 ? ((onlineLike * 100) / total).toFixed(1) + '%' : '0%';
    document.getElementById('flTotal').textContent = String(total);
    document.getElementById('flOnline').textContent = String(onlineLike);
    document.getElementById('flOnlineRate').textContent = rate;
    document.getElementById('flBarOk').style.width = total > 0 ? ((sum.online || 0) * 100 / total) + '%' : '0%';
    document.getElementById('flBarWarn').style.width = total > 0 ? ((sum.warn || 0) * 100 / total) + '%' : '0%';
    document.getElementById('flBarErr').style.width = total > 0 ? ((sum.error || 0) * 100 / total) + '%' : '0%';

    const h = formatTotalTHS(sum.total_hash_ths || 0);
    const hAvg = formatTotalTHS(sum.total_avg_hash_ths || sum.total_hash_ths || 0);
    document.getElementById('flHashVal').textContent = h.val;
    document.getElementById('flHashUnit').textContent = h.unit;
    document.getElementById('flHashSub').textContent = `平均 ${hAvg.val} ${hAvg.unit}`;

    const pw = formatPower(sum.total_power_w || 0);
    document.getElementById('flPowerVal').textContent = pw.val;
    document.getElementById('flPowerUnit').textContent = pw.unit;
    const eff = (sum.total_power_w > 0 && sum.total_hash_ths > 0) ? (sum.total_power_w / sum.total_hash_ths).toFixed(1) + ' J/T' : '- J/T';
    document.getElementById('flEfficiency').textContent = eff;
    document.getElementById('flCoolingSub').textContent = `水冷 ${sum.hydro_count || 0} 台 · 风冷 ${sum.air_count || 0} 台`;

    document.getElementById('flHighTemp').textContent = String(sum.high_temp_count || 0);
    document.getElementById('flZeroHash').textContent = String(sum.zero_hash_count || 0);
    document.getElementById('flChainFault').textContent = String(sum.chain_fault_count || 0);
    document.getElementById('flOffline').textContent = String(sum.offline || 0);

    const byBrand = sum.by_brand || {};
    document.getElementById('flCntAll').textContent = String(total);
    document.getElementById('flCntAnt').textContent = String(byBrand.antminer || 0);
    document.getElementById('flCntWm').textContent = String(byBrand.whatsminer || 0);
    document.getElementById('flCntAv').textContent = String(byBrand.avalon || 0);
    document.getElementById('flCntGen').textContent = String(byBrand.generic || 0);

    // Scan status
    const sc = fleetState.scan || {};
    document.getElementById('flScanBtn').classList.toggle('hidden', !!sc.running);
    document.getElementById('flStopScanBtn').classList.toggle('hidden', !sc.running);
    const scanInfo = document.getElementById('flScanInfo');
    const scanShort = document.getElementById('flScanShort');
    if (sc.running) {
      const pct = sc.total_ips > 0 ? Math.round((sc.scanned_ips * 100) / sc.total_ips) : 0;
      scanInfo.textContent = `扫描中 ${sc.scanned_ips}/${sc.total_ips} (${pct}%) · 已发现 ${sc.found_count} 台`;
      scanShort.textContent = `扫描 ${pct}%`;
    } else if (sc.ended_at_ts) {
      scanInfo.textContent = `上次扫描 ${C.fmtClock(sc.ended_at_ts)} · 扫 ${sc.total_ips} IP 发现 ${sc.found_count} 台`;
      scanShort.textContent = C.fmtClock(sc.ended_at_ts);
    } else if (fleetConfig && fleetConfig.subnets && fleetConfig.subnets.length) {
      scanInfo.textContent = `网段: ${fleetConfig.subnets.join(', ')}`;
      scanShort.textContent = '就绪';
    } else {
      scanInfo.textContent = '点击右上角「扫描网段」自动探测本机局域网';
      scanShort.textContent = '待配置';
    }

    // Active batch job
    const job = fleetState.active_job;
    const jobCard = document.getElementById('flJobCard');
    if (job) {
      if (job.running) jobCard.classList.remove('hidden');
      const pct = job.total > 0 ? Math.round((job.done * 100) / job.total) : 0;
      document.getElementById('flJobTitle').textContent = job.summary || job.action;
      document.getElementById('flJobProgressText').textContent = `${job.done}/${job.total} · 成功 ${job.succeeded} · 失败 ${job.failed}`;
      document.getElementById('flJobBar').style.width = pct + '%';
      const stBadge = document.getElementById('flJobStatusBadge');
      stBadge.textContent = job.running ? '执行中' : (job.failed > 0 ? '已完成(含失败)' : '已完成');
      stBadge.style.background = job.running ? 'var(--fl-accent-soft)' : (job.failed > 0 ? 'var(--fl-warn-soft)' : 'var(--fl-ok-soft)');
      stBadge.style.color = job.running ? 'var(--fl-accent)' : (job.failed > 0 ? 'var(--fl-warn)' : 'var(--fl-ok)');
      document.getElementById('flJobCancelBtn').classList.toggle('hidden', !job.running);

      document.getElementById('flJobItemsTbody').innerHTML = (job.items || []).map(it => {
        const col = it.status === 'ok' ? 'var(--fl-ok)' : (it.status === 'failed' ? 'var(--fl-err)' : 'var(--fl-accent)');
        const bg = it.status === 'ok' ? 'var(--fl-ok-soft)' : (it.status === 'failed' ? 'var(--fl-err-soft)' : 'var(--fl-accent-soft)');
        const lbl = it.status === 'ok' ? '成功' : (it.status === 'failed' ? '失败' : (it.status === 'running' ? '执行中' : it.status));
        return `<tr>
          <td class="fl-num">${C.esc(it.ip)}</td>
          <td>${C.esc(it.model || '-')}</td>
          <td><span class="fl-status-pill" style="background:${bg};color:${col}">${C.esc(lbl)}</span></td>
          <td>${C.esc(it.message || '-')}</td>
          <td class="fl-num">${C.fmtClock(it.finished_ts)}</td>
        </tr>`;
      }).join('');
    }

    renderTable();
  }

  function renderTable() {
    if (!mounted) return;
    const rows = filteredMiners();
    const totalAll = (fleetState && fleetState.miners) ? fleetState.miners.length : 0;
    const existingSet = new Set((fleetState && fleetState.miners || []).map(m => m.ip));
    for (const ip of Array.from(selectedIPs)) {
      if (!existingSet.has(ip)) selectedIPs.delete(ip);
    }

    document.getElementById('flSelCount').textContent = String(selectedIPs.size);
    document.getElementById('flBatchDock').classList.toggle('hidden', selectedIPs.size === 0);
    document.getElementById('flCheckAll').checked = rows.length > 0 && rows.every(m => selectedIPs.has(m.ip));
    document.getElementById('flTableMeta').textContent = `显示 ${rows.length} / ${totalAll} 台矿机 · 勾选任意行弹出底部批量坞 · 点击行查看详情与诊断`;

    const tb = document.getElementById('flMinerTbody');
    if (!rows.length) {
      tb.innerHTML = '<tr><td colspan="14" style="text-align:center;color:var(--fl-muted);padding:38px">暂无符合条件的矿机，点击上方「扫描网段」自动发现局域网内的蚂蚁 / 神马 / 阿瓦隆矿机。</td></tr>';
      return;
    }

    tb.innerHTML = rows.map(m => {
      const isSel = selectedIPs.has(m.ip);
      const pool0 = (m.pools && m.pools[0]) || {};
      const safeIP = C.esc(m.ip);
      const pwrMode = C.esc(POWER_LABELS[m.power_mode] || m.power_mode || '-');
      const blinkDot = m.blink_on ? ' <span class="fl-brand-pill" style="margin:0 0 0 4px;background:var(--fl-warn-soft);color:var(--fl-warn)">灯</span>' : '';

      const useProxy = !fleetConfig || fleetConfig.auto_login_proxy !== false;
      const webHref = useProxy ? C.apiURL('/api/fleet/webproxy/' + encodeURIComponent(m.ip) + '/') : ('http://' + m.ip + '/');
      const webTip = useProxy ? '本机代理免密打开矿机后台（点击行右侧详情可切换原始直连）' : '直连打开矿机原厂后台';
      const pwrHTML = m.power_watts > 0
        ? (m.power_estimated
            ? `<span title="原厂固件未上报实测功率，按型号标称能效估算">~${m.power_watts} W</span><span class="fl-tag-pill" style="margin-left:3px;padding:0 4px;font-size:10px">估</span>`
            : `<span>${m.power_watts} W</span>`)
        : '-';

      return `<tr class="${isSel ? 'fl-sel' : ''}" data-ip="${safeIP}">
        <td style="padding-left:14px" onclick="event.stopPropagation()">
          <input type="checkbox" class="fl-row-chk" data-ip="${safeIP}" style="width:auto;cursor:pointer"${isSel ? ' checked' : ''} />
        </td>
        <td>
          <a href="${C.esc(webHref)}" target="_blank" rel="noopener" onclick="event.stopPropagation()" class="fl-num" style="color:var(--fl-accent);font-weight:650;text-decoration:none" title="${C.esc(webTip)}">${safeIP}</a>${blinkDot}${m.tag ? `<span class="fl-tag-pill">${C.esc(m.tag)}</span>` : ''}
        </td>
        <td>${brandBadgeHTML(m.brand)}<span style="font-weight:550">${C.esc(m.model || '-')}</span></td>
        <td>${statusChipHTML(m)}</td>
        <td class="fl-r">${hashCellHTML(m)}</td>
        <td class="fl-r fl-num" style="color:var(--fl-text-2)">${Number(m.hashrate_avg || 0).toFixed(2)} ${C.esc(m.hash_unit || 'TH/s')}</td>
        <td>${chainDotsHTML(m)}</td>
        <td>${tempCellHTML(m)}</td>
        <td>${coolingCellHTML(m)}</td>
        <td class="fl-r fl-num">
          ${pwrHTML}
          <span style="font-size:11px;color:var(--fl-muted);margin-left:4px">${pwrMode}</span>
        </td>
        <td><span class="fl-num fl-trunc" title="${C.esc(pool0.user || '')}">${C.esc(pool0.user || '-')}</span></td>
        <td><span class="fl-num" style="color:var(--fl-text-2)" title="${C.esc(pool0.url || '')}">${C.esc(shortPoolURL(pool0.url) || '-')}</span></td>
        <td class="fl-r fl-num" style="color:var(--fl-text-2)">${m.uptime_sec > 0 ? C.fmtDur(m.uptime_sec) : '-'}</td>
        <td class="fl-r" style="padding-right:14px" onclick="event.stopPropagation()">
          <div class="fl-act-row">
            <button type="button" class="fl-btn fl-btn-soft fl-btn-xs fl-act-pool" data-ip="${safeIP}">改池</button>
            <button type="button" class="fl-btn fl-btn-xs fl-act-blink" data-ip="${safeIP}" data-on="${m.blink_on ? '1' : '0'}" title="${m.blink_on ? '关闭点灯' : '开启定位点灯'}">💡</button>
            <button type="button" class="fl-btn fl-btn-xs fl-act-reboot" data-ip="${safeIP}" title="重启矿机">↻</button>
            <button type="button" class="fl-btn fl-btn-xs fl-act-more" data-ip="${safeIP}" title="详情与诊断">⋯</button>
          </div>
        </td>
      </tr>`;
    }).join('');

    tb.querySelectorAll('tr[data-ip]').forEach(tr => {
      tr.onclick = () => openDrawer(tr.dataset.ip);
    });
    tb.querySelectorAll('.fl-row-chk').forEach(chk => {
      chk.onchange = () => {
        if (chk.checked) selectedIPs.add(chk.dataset.ip);
        else selectedIPs.delete(chk.dataset.ip);
        renderTable();
      };
    });
    tb.querySelectorAll('.fl-act-pool').forEach(btn => { btn.onclick = () => openPoolModal([btn.dataset.ip]); });
    tb.querySelectorAll('.fl-act-blink').forEach(btn => {
      btn.onclick = () => runBatchAction([btn.dataset.ip], btn.dataset.on === '1' ? 'blink_off' : 'blink_on', false);
    });
    tb.querySelectorAll('.fl-act-reboot').forEach(btn => { btn.onclick = () => runBatchAction([btn.dataset.ip], 'reboot', true); });
    tb.querySelectorAll('.fl-act-more').forEach(btn => { btn.onclick = () => openDrawer(btn.dataset.ip); });
  }

  async function fetchState() {
    try {
      const d = await C.api('/api/fleet/state');
      if (!d.ok) return;
      fleetState = d.state;
      fleetConfig = d.config;
      tunnelMappings = d.mappings || [];
      localLanIP = d.local_lan_ip || '';
      renderAll();
    } catch {}
  }

  function ensurePolling() {
    if (pollTimer) return;
    pollTimer = setInterval(() => {
      const loginEl = document.getElementById('cliLoginView');
      if (loginEl && !loginEl.classList.contains('hidden')) return;
      const busy = fleetState && ((fleetState.scan && fleetState.scan.running) || (fleetState.active_job && fleetState.active_job.running));
      if (C.getActiveView() === 'fleet' || busy) fetchState();
    }, 2500);
  }

  window.AeroFleet = {
    onShow: () => {
      mountUI();
      ensurePolling();
      fetchState();
    },
    refresh: fetchState
  };

  setTimeout(() => {
    const loginEl = document.getElementById('cliLoginView');
    if (!loginEl || loginEl.classList.contains('hidden')) {
      fetchState();
      ensurePolling();
    }
  }, 800);
})();
