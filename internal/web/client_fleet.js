(function () {
  'use strict';

  const C = window.AeroClient;
  if (!C) return;

  const BRAND_LABELS = {
    antminer: '蚂蚁',
    whatsminer: '神马',
    avalon: '阿瓦隆',
    jasminer: '茉莉',
    goldshell: '金贝',
    ipollo: 'iPollo',
    iceriver: '冰河',
    bitdeer: '比特小鹿',
    auradine: 'Auradine',
    generic: '通用'
  };

  const BRAND_FULL = {
    antminer: '蚂蚁 Antminer',
    whatsminer: '神马 WhatsMiner',
    avalon: '阿瓦隆 Avalon',
    jasminer: '茉莉 Jasminer（只读）',
    goldshell: '金贝 Goldshell（只读）',
    ipollo: 'iPollo（只读）',
    iceriver: '冰河 IceRiver（只读）',
    bitdeer: 'Bitdeer SEALMINER（只读）',
    auradine: 'Auradine Teraflux（只读）',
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

  const IP_MODE_LABELS = {
    static: '静态 IP',
    dhcp: 'DHCP'
  };

  const FLEET_COLUMN_DEFS = [
    { key: 'ip', label: 'IP / 机位', hint: 'IP、机位标签、网络与后缀提示', default: true, locked: true },
    { key: 'model', label: '品牌 / 型号', hint: '品牌胶囊与设备型号', default: true },
    { key: 'status', label: '状态', hint: '运行状态与告警标签；存在故障分析时，悬停状态标签或 0 算力查看', default: true },
    { key: 'hash', label: '实时算力', hint: '实时算力与额定进度条', default: true },
    { key: 'avg_hash', label: '平均算力', hint: '设备上报的平均算力', default: true },
    { key: 'rated', label: '额定算力 / 达成率', hint: '标称算力与实时达成比例' },
    { key: 'chains', label: '算力板', hint: '在线算力板数量与状态点', default: true },
    { key: 'temp', label: '均温 / 峰值', hint: '芯片均温与最高芯片 / 板温', default: true },
    { key: 'cooling', label: '散热 / 风扇', hint: '风冷 / 水冷与风扇转速' },
    { key: 'power', label: '功耗 / 模式', hint: '实时或估算功耗与功耗模式', default: true },
    { key: 'efficiency', label: '能效 J/T', hint: '每 TH 算力功耗 J/TH' },
    { key: 'pool_user', label: '主矿工名', hint: '主矿池矿工名 / 钱包', default: true },
    { key: 'pool_url', label: '矿池地址', hint: '主矿池地址', default: true },
    { key: 'shares', label: '份额 / 拒绝率', hint: '接受 / 拒绝份额与拒绝率' },
    { key: 'uptime', label: '运行时间', hint: '矿机自启动以来运行时间', default: true },
    { key: 'firmware', label: '固件版本', hint: '矿机固件 / 系统版本' },
    { key: 'mac', label: 'MAC 地址', hint: '设备网卡 MAC' },
    { key: 'net_mode', label: 'IP 获取方式', hint: '静态 IP / DHCP，部分品牌可读' },
    { key: 'worker_suffix', label: '矿工名后缀', hint: '主矿池矿工名末段' },
    { key: 'failures', label: '连续失败', hint: '连续采集失败次数' },
    { key: 'first_seen', label: '首次发现', hint: '台账首次发现时间' },
    { key: 'last_error', label: '最后错误', hint: '最近一次采集错误信息' },
    { key: 'updated_at', label: '最后刷新', hint: '最近一次成功刷新时间' }
  ];
  const FLEET_COLUMN_STORAGE = 'aero_fleet_visible_columns';
  const FLEET_DEFAULT_COLUMN_KEYS = FLEET_COLUMN_DEFS.filter(c => c.default).map(c => c.key);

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
  let jobModalJobID = '';
  let jobModalMinimized = false;
  let jobModalObservedRunning = false;
  let jobModalFinishedNotified = false;
  let compactMode = localStorage.getItem('aero_fleet_density') === 'compact';
  const FLEET_MISMATCH_PIN_STORAGE = 'aero_fleet_mismatch_pin';
  let mismatchPinOn = localStorage.getItem(FLEET_MISMATCH_PIN_STORAGE) !== '0';
  const collapsedIPGroups = new Set();
  let lastUpdatedTs = 0;
  let mounted = false;
  let pollTimer = null;
  let poolModalTargetIPs = [];
  let batchNetTargetIPs = [];
  let drawerIP = '';
  let netTargetIP = '';
  let netTargetCaps = null;
  let visibleColumnKeys = loadVisibleColumnKeys();
  const FAULT_POPOVER_CACHE_TTL_MS = 15000;
  const FAULT_PREVIEW_LIST_LIMIT = 4;
  const faultPreviewCache = new Map();
  let faultPopoverIP = '';
  let faultPopoverAnchorRect = null;
  let faultPopoverHideTimer = null;
  let faultPopoverRequestSeq = 0;

  function loadVisibleColumnKeys() {
    let saved = null;
    try { saved = JSON.parse(localStorage.getItem(FLEET_COLUMN_STORAGE) || 'null'); } catch (e) {}
    if (!Array.isArray(saved)) return new Set(FLEET_DEFAULT_COLUMN_KEYS);
    const known = new Set(FLEET_COLUMN_DEFS.map(c => c.key));
    const set = new Set(saved.filter(k => known.has(k)));
    FLEET_COLUMN_DEFS.forEach(c => { if (c.locked) set.add(c.key); });
    if (!set.has('ip')) set.add('ip');
    return set;
  }
  function persistVisibleColumnKeys() {
    try { localStorage.setItem(FLEET_COLUMN_STORAGE, JSON.stringify(Array.from(visibleColumnKeys))); } catch (e) {}
  }
  function visibleFleetColumnDefs() {
    return FLEET_COLUMN_DEFS.filter(c => visibleColumnKeys.has(c.key));
  }

  function injectStyles() {
    if (document.getElementById('aeroFleetStyles')) return;
    const style = document.createElement('style');
    style.id = 'aeroFleetStyles';
    style.textContent = `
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
      .fl-status-cell { display:flex; align-items:center; gap:6px; min-width:0; max-width:236px; white-space:nowrap; overflow:hidden; }
      .fl-status-cell > .fl-status-pill { flex:none; }
      .fl-fault-hint { display:inline-flex; align-items:center; gap:4px; min-width:0; max-width:none; margin-top:0; white-space:nowrap; overflow:hidden; font-size:10.5px; line-height:1.35; color:var(--fl-text-2); }
      .fl-fault-hint-dot { width:6px; height:6px; flex:none; margin-top:0; border-radius:50%; display:inline-block; }
      .fl-fault-hint-title { display:block; min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; overflow-wrap:normal; }
      .fl-fault-more { flex:none; font-size:9.5px; font-weight:700; color:var(--fl-warn); background:var(--fl-warn-soft); border-radius:999px; padding:0 4px; line-height:16px; }
      .fl-fault-trigger { cursor: help; }
      .fl-fault-trigger .fl-status-pill { text-decoration: underline dotted; text-underline-offset: 3px; text-decoration-thickness: 1px; }
      .fl-hash-cell.fl-fault-trigger > .fl-num:first-child { text-decoration: underline dotted; text-underline-offset: 3px; text-decoration-thickness: 1px; text-decoration-color: var(--fl-warn); }
      .fl-fault-popover { position: fixed; z-index: 45; width: 400px; max-width: calc(100vw - 20px); max-height: min(520px, 74vh); overflow-y: auto; padding: 12px 14px; border-radius: 12px; border: 1px solid var(--fl-border-strong); background: var(--fl-surface); color: var(--fl-text); box-shadow: 0 16px 44px rgba(0,0,0,.32); font-size: 12px; line-height: 1.55; }
      .fl-fault-popover .fl-fault-title { margin-top: 4px; font-size: 13px; line-height: 1.45; }
      .fl-fault-popover .fl-fault-summary { margin-top: 4px; font-size: 11.5px; line-height: 1.6; }
      .fl-fault-popover .fl-fault-section-title { margin-top: 8px; font-size: 11px; }
      .fl-fault-popover .fl-fault-list { margin-top: 3px; font-size: 11.5px; line-height: 1.55; }
      .fl-fault-popover .fl-fault-stale { margin-top: 6px; font-size: 11px; }
      .fl-fault-popover-note { margin-top: 7px; font-size: 11px; line-height: 1.5; color: var(--fl-text-2); }
      .fl-fault-popover-foot { margin-top: 8px; padding-top: 7px; border-top: 1px dashed var(--fl-border-strong); font-size: 10.5px; color: var(--fl-muted); }
      .fl-fault-popover-loading { color: var(--fl-text-2); font-size: 11.5px; line-height: 1.6; }
      .fl-fault-card { border: 1px solid var(--fl-border); border-left: 3px solid var(--fl-accent); border-radius: var(--fl-r-btn); background: var(--fl-accent-soft); padding: 12px; min-width: 0; }
      .fl-fault-card.is-error { border-left-color: var(--fl-err); background: var(--fl-err-soft); }
      .fl-fault-card.is-warn { border-left-color: var(--fl-warn); background: var(--fl-warn-soft); }
      .fl-fault-card.is-info { border-left-color: var(--fl-accent); background: var(--fl-accent-soft); }
      .fl-fault-card.is-stale { border-left-color: var(--fl-muted); background: var(--fl-surface-2); }
      .fl-fault-head { display: flex; align-items: center; justify-content: space-between; gap: 8px; flex-wrap: wrap; }
      .fl-fault-kicker { font-size: 11.5px; font-weight: 650; color: var(--fl-text-2); letter-spacing: .02em; }
      .fl-fault-badge { display: inline-flex; align-items: center; gap: 4px; padding: 1px 7px; border-radius: 999px; font-size: 10.5px; font-weight: 600; background: var(--fl-surface); color: var(--fl-text-2); border: 1px solid var(--fl-border); }
      .fl-fault-title { margin-top: 6px; font-size: 14px; line-height: 1.45; font-weight: 680; color: var(--fl-text); overflow-wrap: anywhere; }
      .fl-fault-summary { margin-top: 5px; font-size: 12px; line-height: 1.65; color: var(--fl-text-2); overflow-wrap: anywhere; }
      .fl-fault-meta { margin-top: 5px; font-size: 11px; line-height: 1.5; color: var(--fl-muted); overflow-wrap: anywhere; }
      .fl-fault-stale { margin-top: 7px; padding: 6px 8px; border: 1px dashed var(--fl-border-strong); border-radius: 6px; font-size: 11.5px; line-height: 1.5; color: var(--fl-text-2); background: var(--fl-surface); }
      .fl-fault-section-title { margin-top: 10px; font-size: 11.5px; font-weight: 650; color: var(--fl-text-2); }
      .fl-fault-facts { margin-top: 4px; display: grid; gap: 2px; }
      .fl-fault-list { margin: 4px 0 0; padding-left: 18px; font-size: 12px; line-height: 1.65; color: var(--fl-text); }
      .fl-fault-list li { margin: 2px 0; overflow-wrap: anywhere; }
      .fl-fault-card details { margin-top: 9px; font-size: 11.5px; color: var(--fl-text-2); }
      .fl-fault-card summary { cursor: pointer; font-weight: 600; color: var(--fl-text-2); overflow-wrap: anywhere; }
      .fl-fault-evidence { margin-top: 6px; padding: 7px 8px; border-radius: 6px; background: var(--fl-surface); border: 1px solid var(--fl-border); display: grid; gap: 3px; }
      .fl-fault-ev-row { display: flex; justify-content: space-between; gap: 8px; font-size: 11px; line-height: 1.5; }
      .fl-fault-ev-row > span:first-child { color: var(--fl-muted); flex: none; }
      .fl-fault-ev-row > span:last-child { text-align: right; overflow-wrap: anywhere; }
      .fl-fault-other { margin-top: 8px; padding: 8px 9px; border: 1px solid var(--fl-border); border-radius: 6px; background: var(--fl-surface); }
      .fl-fault-other-title { font-size: 12px; font-weight: 650; color: var(--fl-text); }
      .fl-fault-other details { margin-top: 5px; }
      .fl-fault-outcome { margin-top: 10px; padding-top: 8px; border-top: 1px dashed var(--fl-border-strong); }
      .fl-fault-outcome-row { margin-top: 7px; display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
      .fl-fault-outcome-row .fl-select { min-width: 0; max-width: 100%; flex: 1 1 152px; padding: 4px 6px; font-size: 11.5px; }
      .fl-fault-outcome-msg { font-size: 11px; color: var(--fl-text-2); line-height: 1.5; overflow-wrap: anywhere; }
      @media (max-width: 520px) {
        .fl-status-cell { max-width: 180px; }
        .fl-fault-hint { max-width: none; }
        .fl-fault-card { padding: 10px; }
      }

      /* ================================================================
         v1.6 final UI — Anodized Aluminium (with Graphite Mint backup)
         These rules intentionally sit after the legacy skins so the two
         selectable palettes share the reviewed layout.
         ================================================================ */
      [data-skin="aluminum"] #fleetView {
        --fl-surface:#ffffff; --fl-surface-2:#f5f9fd; --fl-hover:#eaf3fd;
        --fl-border:rgba(112,139,166,.17); --fl-border-strong:rgba(98,125,153,.27);
        --fl-text:#162536; --fl-text-2:#40536a; --fl-muted:#788a9f;
        --fl-accent:#2868c8; --fl-accent-solid:#2868c8; --fl-accent-soft:rgba(46,112,210,.10);
        --fl-ok:#1a9d77; --fl-ok-soft:rgba(26,157,119,.10);
        --fl-warn:#d18a24; --fl-warn-soft:rgba(212,145,37,.11);
        --fl-err:#df6b32; --fl-err-soft:rgba(228,111,53,.10);
        --fl-ba:#2f7fb8; --fl-ba-soft:rgba(47,127,184,.10);
        --fl-bw:#6b56a8; --fl-bw-soft:rgba(107,86,168,.10);
        --fl-bm:#1a9d77; --fl-bm-soft:rgba(26,157,119,.10);
        --fl-ir:#2c8a9d; --fl-ir-soft:rgba(44,138,157,.11);
        --fl-dock:rgba(255,255,255,.96);
        --fl-shadow:0 8px 24px rgba(51,75,110,.08),0 1px 2px rgba(28,48,73,.05);
        --fl-r-card:14px; --fl-r-btn:8px; --fl-kpi-bar:none;
        --fl-brushed:transparent; --fl-primary-ink:#ffffff;
      }
      [data-skin="aluminum"][data-theme="dark"] #fleetView {
        --fl-surface:#102027; --fl-surface-2:#14272e; --fl-hover:#192f38;
        --fl-border:rgba(143,196,190,.115); --fl-border-strong:rgba(143,196,190,.22);
        --fl-text:#edf6f3; --fl-text-2:#b6cbc7; --fl-muted:#809691;
        --fl-accent:#63dfc1; --fl-accent-solid:#63dfc1; --fl-accent-soft:rgba(99,223,193,.115);
        --fl-ok:#65dbb8; --fl-ok-soft:rgba(101,219,184,.12);
        --fl-warn:#ffc56f; --fl-warn-soft:rgba(255,197,111,.11);
        --fl-err:#ff9a63; --fl-err-soft:rgba(255,154,99,.11);
        --fl-ba:#72bde4; --fl-ba-soft:rgba(114,189,228,.12);
        --fl-bw:#aaa2e8; --fl-bw-soft:rgba(170,162,232,.11);
        --fl-bm:#65dbb8; --fl-bm-soft:rgba(101,219,184,.12);
        --fl-ir:#5fd7d1; --fl-ir-soft:rgba(95,215,209,.12);
        --fl-dock:rgba(12,26,32,.96);
        --fl-shadow:0 16px 38px rgba(0,0,0,.16),inset 0 1px 0 rgba(255,255,255,.032);
        --fl-r-card:14px; --fl-r-btn:8px; --fl-kpi-bar:none;
        --fl-brushed:transparent; --fl-primary-ink:#06251e;
      }
      [data-skin="graphite"] #fleetView {
        --fl-surface:#111b21; --fl-surface-2:#18262e; --fl-hover:#1f3039;
        --fl-border:rgba(185,219,221,.085); --fl-border-strong:rgba(185,219,221,.16);
        --fl-text:#edf5f3; --fl-text-2:#a4b9b5; --fl-muted:#708884;
        --fl-accent:#70e4c1; --fl-accent-solid:#70e4c1; --fl-accent-soft:rgba(112,228,193,.105);
        --fl-ok:#76ddb9; --fl-ok-soft:rgba(118,221,185,.105);
        --fl-warn:#ffc16a; --fl-warn-soft:rgba(255,193,106,.105);
        --fl-err:#ff818c; --fl-err-soft:rgba(255,129,140,.105);
        --fl-ba:#76c7e3; --fl-ba-soft:rgba(118,199,227,.10);
        --fl-bw:#b4a7ff; --fl-bw-soft:rgba(180,167,255,.10);
        --fl-bm:#77d7ad; --fl-bm-soft:rgba(119,215,173,.105);
        --fl-ir:#5ad9d2; --fl-ir-soft:rgba(90,217,210,.105);
        --fl-dock:rgba(13,24,30,.94);
        --fl-shadow:0 22px 60px rgba(0,0,0,.20),inset 0 1px 0 rgba(255,255,255,.028);
        --fl-r-card:16px; --fl-r-btn:9px; --fl-kpi-bar:none;
        --fl-brushed:transparent; --fl-primary-ink:#07241d;
      }
      [data-skin="graphite"][data-theme="light"] #fleetView {
        --fl-surface:#ffffff; --fl-surface-2:#f2f7f5; --fl-hover:#e9f3ef;
        --fl-border:rgba(27,57,48,.09); --fl-border-strong:rgba(27,57,48,.16);
        --fl-text:#152720; --fl-text-2:#526961; --fl-muted:#80938c;
        --fl-accent:#178b76; --fl-accent-solid:#178b76; --fl-accent-soft:rgba(23,139,118,.10);
        --fl-ok:#168367; --fl-ok-soft:rgba(22,131,103,.10);
        --fl-warn:#ba751b; --fl-warn-soft:rgba(186,117,27,.10);
        --fl-err:#ce5260; --fl-err-soft:rgba(206,82,96,.09);
        --fl-ba:#2574ae; --fl-ba-soft:rgba(37,116,174,.09);
        --fl-bw:#6551b4; --fl-bw-soft:rgba(101,81,180,.09);
        --fl-bm:#197c5b; --fl-bm-soft:rgba(25,124,91,.09);
        --fl-ir:#0e7c86; --fl-ir-soft:rgba(14,124,134,.10);
        --fl-dock:rgba(248,252,250,.96);
        --fl-shadow:0 16px 44px rgba(31,60,51,.07),0 1px 2px rgba(31,60,51,.04);
        --fl-r-card:16px; --fl-r-btn:8px; --fl-kpi-bar:none;
        --fl-brushed:transparent; --fl-primary-ink:#ffffff;
      }
      [data-skin="washi"] #fleetView {
        --fl-surface:#f8f1e4; --fl-surface-2:#f3e9d8; --fl-hover:#eee2cf;
        --fl-border:rgba(76,59,42,.17); --fl-border-strong:rgba(76,59,42,.32);
        --fl-text:#2e2923; --fl-text-2:#5e5346; --fl-muted:#8b7c6a;
        --fl-accent:#a85034; --fl-accent-solid:#a85034; --fl-accent-soft:rgba(168,80,52,.11);
        --fl-ok:#607b57; --fl-ok-soft:rgba(96,123,87,.12);
        --fl-warn:#a57625; --fl-warn-soft:rgba(165,118,37,.12);
        --fl-err:#a63f32; --fl-err-soft:rgba(166,63,50,.11);
        --fl-ba:#49667c; --fl-ba-soft:rgba(73,102,124,.11);
        --fl-bw:#74658a; --fl-bw-soft:rgba(116,101,138,.11);
        --fl-bm:#566d4b; --fl-bm-soft:rgba(86,109,75,.12);
        --fl-ir:#2f7e7d; --fl-ir-soft:rgba(47,126,125,.11);
        --fl-dock:rgba(246,237,221,.96);
        --fl-shadow:0 14px 34px rgba(82,59,35,.10),inset 0 1px 0 rgba(255,249,233,.62);
        --fl-r-card:16px; --fl-r-btn:9px; --fl-kpi-bar:none;
        --fl-brushed:rgba(255,255,255,.08); --fl-primary-ink:#fff8ec;
      }
      [data-skin="washi"][data-theme="dark"] #fleetView {
        --fl-surface:#27211b; --fl-surface-2:#2e261f; --fl-hover:#3a2f26;
        --fl-border:rgba(238,222,196,.15); --fl-border-strong:rgba(238,222,196,.27);
        --fl-text:#f0e6d4; --fl-text-2:#c7b7a0; --fl-muted:#92826e;
        --fl-accent:#d99a74; --fl-accent-solid:#d99a74; --fl-accent-soft:rgba(217,154,116,.12);
        --fl-ok:#9abb8d; --fl-ok-soft:rgba(154,187,141,.12);
        --fl-warn:#e0b060; --fl-warn-soft:rgba(224,176,96,.12);
        --fl-err:#f08a78; --fl-err-soft:rgba(240,138,120,.12);
        --fl-ba:#91b8d1; --fl-ba-soft:rgba(145,184,209,.13);
        --fl-bw:#b8a8d4; --fl-bw-soft:rgba(184,168,212,.13);
        --fl-bm:#a7c49a; --fl-bm-soft:rgba(167,196,154,.13);
        --fl-ir:#70c6c2; --fl-ir-soft:rgba(112,198,194,.13);
        --fl-dock:rgba(28,22,17,.94);
        --fl-shadow:0 18px 44px rgba(0,0,0,.26),inset 0 1px 0 rgba(255,244,222,.07);
        --fl-r-card:16px; --fl-r-btn:9px; --fl-kpi-bar:none;
        --fl-brushed:rgba(255,255,255,.025); --fl-primary-ink:#24150d;
      }
      #fleetView { padding-bottom:72px; }
      #fleetView .fl-card {
        background-color:var(--fl-surface);
        background-image:repeating-linear-gradient(112deg,var(--fl-brushed) 0 1px,transparent 1px 5px),linear-gradient(150deg,var(--fl-surface-2),var(--fl-surface));
        border:1px solid var(--fl-border); border-radius:var(--fl-r-card); box-shadow:var(--fl-shadow);
      }
      #fleetView .fl-kpi-grid { grid-template-columns:repeat(4,minmax(0,1fr)); gap:13px; margin-bottom:17px; }
      #fleetView .fl-triage-card { grid-column:auto; }
      #fleetView .fl-kpi { min-height:102px; padding:10px 13px 10px; justify-content:flex-start; }
      #fleetView .fl-kpi-top { font-size:11px; font-weight:560; color:var(--fl-text-2); }
      #fleetView .fl-kpi-icon { width:24px; height:24px; border-radius:8px; display:grid; place-items:center; flex:0 0 auto; background:var(--fl-accent-soft); color:var(--fl-accent); }
      #fleetView .fl-kpi-icon svg { width:13px; height:13px; display:block; }
      #fleetView .fl-kpi-icon.power { background:var(--fl-warn-soft); color:var(--fl-warn); }
      #fleetView .fl-kpi-icon.alert { background:var(--fl-err-soft); color:var(--fl-err); }
      #fleetView .fl-kpi-row { display:flex; align-items:center; justify-content:space-between; gap:8px; margin-top:5px; min-width:0; }
      #fleetView .fl-kpi-val { margin-top:0; align-items:baseline; gap:4px; min-width:0; }
      #fleetView .fl-kpi-val .big { font-family:inherit; font-size:25px; line-height:1.05; font-weight:700; letter-spacing:-.5px; }
      #fleetView .fl-kpi-unit { font-size:10.5px; color:var(--fl-muted); font-weight:550; }
      #fleetView .fl-kpi-side { display:flex; flex-direction:column; align-items:flex-end; justify-content:center; gap:2px; min-width:0; text-align:right; }
      #fleetView .fl-kpi-side-main { font-family:ui-monospace,Consolas,monospace; font-size:9.5px; font-weight:600; color:var(--fl-text-2); white-space:nowrap; }
      #fleetView .fl-kpi-side-sub { font-size:9.5px; color:var(--fl-muted); white-space:nowrap; }
      #fleetView .fl-kpi-trend { margin-left:0; display:inline-flex; align-items:center; gap:3px; font-family:ui-monospace,Consolas,monospace; font-size:9.5px; font-weight:600; color:var(--fl-ok); background:var(--fl-ok-soft); padding:1px 6px; border-radius:999px; }
      #fleetView .fl-kpi-trend.danger { color:var(--fl-err); background:var(--fl-err-soft); }
      #fleetView .fl-kpi-foot { display:flex; align-items:center; justify-content:space-between; gap:8px; margin-top:5px; font-size:9.5px; color:var(--fl-muted); white-space:nowrap; }
      #fleetView .fl-kpi-foot b { font-size:10px; }
      #fleetView .fl-kpi-note { font-family:ui-monospace,Consolas,monospace; font-size:9.5px; color:var(--fl-text-2); white-space:nowrap; }
      #fleetView .fl-ratio-bar { height:3px; margin-top:6px; gap:2px; background:var(--fl-surface); }
      #fleetView .fl-triage-card { background-image:repeating-linear-gradient(112deg,var(--fl-brushed) 0 1px,transparent 1px 5px),radial-gradient(125% 140% at 100% 0%,var(--fl-err-soft),transparent 63%),linear-gradient(150deg,var(--fl-surface-2),var(--fl-surface)); }
      #fleetView .fl-triage-card .fl-kpi-val .big { color:var(--fl-err); }
      #fleetView .fl-triage-grid { grid-template-columns:repeat(4,minmax(0,1fr)); gap:4px; margin-top:6px; }
      #fleetView .fl-triage-btn { flex-direction:row; align-items:center; justify-content:space-between; gap:4px; min-height:20px; padding:2px 6px; border-radius:999px; background:transparent; border-color:transparent; }
      #fleetView .fl-triage-btn .tl { font-size:9px; font-weight:620; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; min-width:0; }
      #fleetView .fl-triage-btn .tv { font-size:10.5px; font-weight:720; flex:none; }
      #fleetView .fl-kpi-strip { display:grid; grid-template-columns:1.1fr 1.1fr 1.05fr 1.2fr; margin-bottom:14px; padding:0; overflow:hidden; }
      #fleetView .fl-ks-item { padding:14px 16px; border-right:1px solid var(--fl-border); min-width:0; }
      #fleetView .fl-ks-item:last-child { border-right:0; }
      #fleetView .fl-ks-l { display:flex; align-items:center; justify-content:space-between; gap:8px; color:var(--fl-text-2); font-size:10.5px; font-weight:650; white-space:nowrap; }
      #fleetView .fl-ks-l em { font-style:normal; font-size:9.5px; font-weight:600; }
      #fleetView .fl-ks-ok { color:var(--fl-ok); }
      #fleetView .fl-ks-muted { color:var(--fl-muted); }
      #fleetView .fl-ks-red { color:var(--fl-err); }
      #fleetView .fl-ks-v { display:flex; align-items:baseline; gap:5px; margin-top:4px; white-space:nowrap; overflow:hidden; }
      #fleetView .fl-ks-v b { font-size:21px; line-height:1.05; letter-spacing:-.03em; font-weight:800; color:var(--fl-text); font-variant-numeric:tabular-nums; }
      #fleetView .fl-ks-v > span:not(.fl-ks-triage):not(.fl-ks-m-sub) { font-size:10.5px; color:var(--fl-text-2); }
      #fleetView .fl-ks-v i { font-style:normal; font-size:10px; color:var(--fl-muted); overflow:hidden; text-overflow:ellipsis; }
      #fleetView .fl-ks-triage { display:inline-flex; align-items:center; gap:3px; padding:2px 6px; border-radius:6px; border:1px solid transparent; font-size:10px; font-weight:650; cursor:pointer; }
      #fleetView .fl-ks-triage b { font-size:10px; font-weight:750; color:inherit; }
      #fleetView .fl-ks-triage.red { background:var(--fl-err-soft); color:var(--fl-err); }
      #fleetView .fl-ks-triage.amber { background:var(--fl-warn-soft); color:var(--fl-warn); }
      #fleetView .fl-ks-triage.gray { background:var(--fl-surface-2); color:var(--fl-muted); }
      #fleetView .fl-ks-triage.is-active { border-color:currentColor; }
      #fleetView .fl-ks-short, #fleetView .fl-ks-m-sub { display:none; }
      #fleetView .fl-sync-meta { display:flex; align-items:center; gap:7px; margin-top:4px; color:var(--fl-muted); font-size:10.5px; }
      #fleetView .fl-sync-dot { width:6px; height:6px; border-radius:50%; background:var(--fl-ok); box-shadow:0 0 0 3px var(--fl-ok-soft); flex:0 0 auto; }
      #fleetView .fl-selection-row { display:flex; align-items:center; justify-content:space-between; gap:10px; flex-wrap:wrap; padding:9px 20px; border-bottom:1px solid var(--fl-border); }
      #fleetView .fl-sel-left { display:flex; align-items:center; gap:8px; flex-wrap:wrap; }
      #fleetView .fl-sel-text { font-size:11.5px; color:var(--fl-text-2); }
      #fleetView .fl-sel-text b { color:var(--fl-text); font-variant-numeric:tabular-nums; }
      #fleetView .fl-select-zero { display:inline-flex; align-items:center; gap:6px; height:29px; padding:0 10px; border-radius:9px; border:1px solid rgba(255,128,128,.32); background:var(--fl-err-soft); color:var(--fl-err); font-size:11.5px; font-weight:700; cursor:pointer; }
      #fleetView .fl-select-zero:hover { filter:brightness(1.06); }
      #fleetView .fl-select-zero .n { padding:1px 6px; border-radius:999px; background:rgba(255,128,128,.20); font-size:10px; font-variant-numeric:tabular-nums; }
      #fleetView .fl-sel-note { color:var(--fl-muted); font-size:11px; }
      #fleetView .fl-qa-row { display:inline-flex; align-items:center; gap:3px; flex-wrap:nowrap; justify-content:flex-end; }
      #fleetView .fl-qa { display:inline-flex; align-items:center; justify-content:center; height:25px; padding:0 7px; border-radius:6px; border:1px solid transparent; background:transparent; color:var(--fl-text-2); font-size:11px; font-weight:600; white-space:nowrap; cursor:pointer; }
      #fleetView .fl-qa:hover:not(:disabled) { background:var(--fl-surface-2); border-color:var(--fl-border); color:var(--fl-text); }
      #fleetView .fl-qa:disabled { opacity:.38; cursor:not-allowed; }
      #fleetView .fl-qa.restart { color:var(--fl-err); }
      #fleetView .fl-qa.locate { color:var(--fl-warn); }
      #fleetView .fl-qa.locate.is-on { background:var(--fl-warn-soft); border-color:var(--fl-warn); }
      #fleetView .fl-qa.pool { color:var(--fl-accent); }
      #fleetView .fl-qa.ip { color:var(--fl-ok); }
      #fleetView .fl-qa.more { color:var(--fl-text-2); }
      #fleetView .fl-mobile-cards { display:none; }
      #fleetView .fl-panel-head { display:flex; align-items:flex-start; justify-content:space-between; gap:16px; padding:16px 20px 11px; flex-wrap:wrap; }
      #fleetView .fl-panel-title-row { display:flex; align-items:center; gap:8px; }
      #fleetView .fl-panel-title { font-size:16px; font-weight:680; letter-spacing:-.2px; color:var(--fl-text); }
      #fleetView .fl-panel-count { font-family:ui-monospace,Consolas,monospace; font-size:10px; line-height:1.25; padding:2px 7px; border:1px solid var(--fl-border); border-radius:999px; color:var(--fl-text-2); background:var(--fl-surface-2); }
      #fleetView .fl-panel-sub { margin-top:4px; color:var(--fl-muted); font-size:11px; }
      #fleetView .fl-panel-actions { display:flex; align-items:center; justify-content:flex-end; gap:6px; flex-wrap:wrap; }
      #fleetView .fl-btn { border:1px solid var(--fl-border); border-radius:var(--fl-r-btn); background:transparent; color:var(--fl-text-2); padding:5px 10px; font-size:11.5px; font-weight:550; }
      #fleetView .fl-btn:hover { background:var(--fl-surface-2); color:var(--fl-text); }
      #fleetView .fl-btn-primary { border-color:transparent; background:linear-gradient(135deg,var(--fl-accent-solid),var(--fl-accent-solid)); color:var(--fl-primary-ink); font-weight:650; }
      #fleetView .fl-btn-primary:hover { filter:brightness(1.04); background:linear-gradient(135deg,var(--fl-accent-solid),var(--fl-accent-solid)); color:var(--fl-primary-ink); }
      #fleetView .fl-btn-soft { border-color:transparent; background:var(--fl-accent-soft); color:var(--fl-accent); font-weight:620; }
      #fleetView .fl-btn-danger { border-color:transparent; background:var(--fl-err-soft); color:var(--fl-err); font-weight:620; }
      #fleetView .fl-btn-xs { padding:4px 8px; font-size:10.5px; }
      #fleetView .fl-toolbar { padding:10px 20px 11px; border-top:1px solid var(--fl-border); border-bottom:1px solid var(--fl-border); gap:10px; }
      #fleetView .fl-toolbar-left { gap:7px; flex:1; }
      #fleetView .fl-seg { flex-wrap:wrap; padding:0; gap:3px; border:0; background:transparent; border-radius:0; }
      #fleetView .fl-seg button { padding:5px 9px; border-radius:999px; font-size:10.5px; color:var(--fl-text-2); font-weight:550; }
      #fleetView .fl-seg button:hover { background:var(--fl-surface-2); color:var(--fl-text); }
      #fleetView .fl-seg button.active { background:var(--fl-accent-soft); color:var(--fl-accent); font-weight:680; box-shadow:none; }
      #fleetView .fl-input, #fleetView .fl-select { background:var(--fl-surface-2); border:1px solid var(--fl-border); color:var(--fl-text); border-radius:8px; padding:6px 10px; font-size:11.5px; }
      #fleetView .fl-table-wrap { border-bottom:1px solid var(--fl-border); }
      #fleetView .fl-table { font-size:12px; }
      #fleetView .fl-table th, #fleetView .fl-table td { padding:11px 9px; border-bottom:1px solid var(--fl-border); }
      #fleetView .fl-table.is-compact th, #fleetView .fl-table.is-compact td { padding:7px 8px; }
      #fleetView .fl-table th { background:var(--fl-surface-2); color:var(--fl-muted); font-size:10px; font-weight:650; letter-spacing:.25px; padding-top:9px; padding-bottom:9px; }
      #fleetView .fl-table tbody tr:hover td { background:var(--fl-hover); }
      #fleetView .fl-table tbody tr.fl-sel td { background:var(--fl-accent-soft); }
      #fleetView .fl-brand-pill { padding:2px 8px; border-radius:999px; font-size:10.5px; font-weight:620; margin-right:5px; }
      #fleetView .fl-tag-pill { border-radius:5px; font-size:9.5px; padding:0 5px; background:var(--fl-surface); }
      #fleetView .fl-status-pill { padding:3px 8px; font-size:10.5px; font-weight:620; }
      #fleetView .fl-hash-bar { width:64px; height:3px; background:var(--fl-surface-2); }
      @media (max-width:1750px) {
        #fleetView .fl-table { font-size:11px; }
        #fleetView .fl-table th, #fleetView .fl-table td { padding:7px 4px; }
        #fleetView .fl-table th:first-child, #fleetView .fl-table td:first-child { padding-left:10px!important; }
        #fleetView .fl-table th:last-child, #fleetView .fl-table td:last-child { padding-right:8px!important; }
        #fleetView .fl-act-row { gap:2px; }
        #fleetView .fl-act-row .fl-btn-xs { padding:3px 5px; font-size:10px; }
        #fleetView .fl-table .fl-tag-pill { font-size:9px; padding:0 4px; margin-left:3px; }
        #fleetView .fl-table .fl-brand-pill { font-size:9.5px; margin-right:4px; }
        #fleetView .fl-hash-bar { width:40px; }
        #fleetView .fl-status-cell { max-width:190px; }
      }
      #fleetView .fl-footer { padding:11px 20px; background:transparent; border-top:0; font-size:10.5px; color:var(--fl-muted); }
      #fleetView .fl-group-row td { padding:6px 20px; background:var(--fl-surface-2); border-top:1px solid var(--fl-border); border-bottom:1px solid var(--fl-border); }
      #fleetView .fl-table tbody tr.fl-group-row { cursor:default; }
      #fleetView .fl-table tbody tr.fl-group-row:hover td { background:var(--fl-surface-2); }
      #fleetView .fl-group-row.zero td { background:linear-gradient(90deg,var(--fl-err-soft),transparent 55%); }
      #fleetView .fl-table tbody tr.fl-group-row.zero:hover td { background:linear-gradient(90deg,var(--fl-err-soft),transparent 55%); }
      #fleetView .fl-group-row.hot td { background:linear-gradient(90deg,var(--fl-warn-soft),transparent 55%); }
      #fleetView .fl-table tbody tr.fl-group-row.hot:hover td { background:linear-gradient(90deg,var(--fl-warn-soft),transparent 55%); }
      #fleetView .fl-group-line { display:flex; align-items:center; gap:8px; min-height:20px; }
      #fleetView .fl-group-dot { width:6px; height:6px; border-radius:50%; flex:0 0 auto; }
      #fleetView .fl-group-row.zero .fl-group-dot { background:var(--fl-err); box-shadow:0 0 0 3px var(--fl-err-soft); }
      #fleetView .fl-group-row.hot .fl-group-dot { background:var(--fl-warn); box-shadow:0 0 0 3px var(--fl-warn-soft); }
      #fleetView .fl-group-row.normal .fl-group-dot { background:var(--fl-ok); box-shadow:0 0 0 3px var(--fl-ok-soft); }
      #fleetView .fl-group-name { font-size:11.5px; font-weight:680; }
      #fleetView .fl-group-row.zero .fl-group-name { color:var(--fl-err); }
      #fleetView .fl-group-row.hot .fl-group-name { color:var(--fl-warn); }
      #fleetView .fl-group-row.normal .fl-group-name { color:var(--fl-text-2); }
      #fleetView .fl-group-count { font-family:ui-monospace,Consolas,monospace; font-size:10px; color:var(--fl-muted); }
      #fleetView .fl-group-hint { margin-left:auto; font-size:10px; color:var(--fl-muted); }
      #fleetView .fl-table tbody tr.fl-row-zero { background:linear-gradient(90deg, rgba(255,128,128,.11), rgba(255,128,128,.025) 60%, transparent); }
      #fleetView .fl-table tbody tr.fl-row-hot { background:linear-gradient(90deg, rgba(246,191,90,.10), rgba(246,191,90,.02) 60%, transparent); }
      #fleetView .fl-table tbody tr.fl-row-zero td, #fleetView .fl-table tbody tr.fl-row-hot td { background:transparent; }
      #fleetView .fl-table tbody tr.fl-row-zero td:first-child { box-shadow:inset 3px 0 0 var(--fl-err); border-radius:3px 0 0 3px; }
      #fleetView .fl-table tbody tr.fl-row-hot td:first-child { box-shadow:inset 3px 0 0 var(--fl-warn); border-radius:3px 0 0 3px; }
      #fleetView .fl-table tbody tr.fl-row-zero:hover td, #fleetView .fl-table tbody tr.fl-row-hot:hover td { background:var(--fl-hover); }
      #fleetView { --fl-mismatch:#6f5bd6; --fl-mismatch-soft:rgba(111,91,214,.13); }
      [data-theme="dark"] #fleetView { --fl-mismatch:#b3a4ff; --fl-mismatch-soft:rgba(179,164,255,.14); }
      #fleetView .fl-group-row.mismatch td { background:linear-gradient(90deg,var(--fl-mismatch-soft),transparent 55%); }
      #fleetView .fl-table tbody tr.fl-group-row.mismatch:hover td { background:linear-gradient(90deg,var(--fl-mismatch-soft),transparent 55%); }
      #fleetView .fl-group-row.mismatch .fl-group-dot { background:var(--fl-mismatch); box-shadow:0 0 0 3px var(--fl-mismatch-soft); }
      #fleetView .fl-group-row.mismatch .fl-group-name { color:var(--fl-mismatch); }
      #fleetView .fl-table tbody tr.fl-row-mismatch { background:linear-gradient(90deg, rgba(111,91,214,.10), rgba(111,91,214,.02) 60%, transparent); }
      #fleetView .fl-table tbody tr.fl-row-mismatch td { background:transparent; }
      #fleetView .fl-table tbody tr.fl-row-mismatch td:first-child { box-shadow:inset 3px 0 0 var(--fl-mismatch); border-radius:3px 0 0 3px; }
      #fleetView .fl-table tbody tr.fl-row-mismatch:hover td { background:var(--fl-hover); }
      #fleetView .fl-group-row[data-fl-group], #fleetView .fl-m-group-label[data-fl-group] { cursor:pointer; }
      #fleetView .fl-group-row[data-fl-group]:hover .fl-group-name { text-decoration:underline; }
      #fleetView .fl-m-group-label.mismatch { color:var(--fl-mismatch); }
      #fleetView .fl-m-group-label.mismatch::before { background:var(--fl-mismatch); }
      #fleetView .fl-m-card.mismatch { border-color:var(--fl-mismatch); }
      #fleetView .fl-tag-pill.fl-mismatch-badge { background:var(--fl-mismatch-soft); color:var(--fl-mismatch); }
      #fleetView #flMismatchPinBtn[aria-pressed="true"] { border-color:var(--fl-mismatch); color:var(--fl-mismatch); background:var(--fl-mismatch-soft); font-weight:650; }
      #fleetView .fl-mismatch-setting { display:flex; align-items:center; gap:8px; padding:9px 11px; border-radius:10px; border:1px solid var(--fl-border); background:var(--fl-surface-2); font-size:12px; color:var(--fl-text-2); margin-top:10px; cursor:pointer; }
      #fleetView .fl-mismatch-setting input { width:auto; accent-color:var(--fl-mismatch); }
      #fleetView .fl-drawer-mask { padding:10px; background:var(--scrim); backdrop-filter:blur(4px); }
      #fleetView .fl-drawer { max-width:452px; height:calc(100vh - 20px); border:1px solid var(--fl-border-strong); border-radius:15px; background-color:var(--fl-surface); background-image:repeating-linear-gradient(112deg,var(--fl-brushed) 0 1px,transparent 1px 5px),linear-gradient(180deg,var(--fl-surface-2),var(--fl-surface)); box-shadow:-28px 26px 90px rgba(0,0,0,.34); }
      #fleetView .fl-d-box { border-radius:10px; }
      #fleetView .fl-dock { background:var(--fl-dock); border-radius:15px; }
      /* 和纸 (Washi): warm paper cards, serif display, moss / persimmon accents */
      [data-skin="washi"] #fleetView .fl-card {
        background-image:repeating-linear-gradient(25deg,rgba(255,255,255,.10) 0 1px,transparent 1px 6px),repeating-linear-gradient(155deg,rgba(112,85,54,.025) 0 1px,transparent 1px 9px),linear-gradient(150deg,var(--fl-surface-2),var(--fl-surface));
        border-color:var(--fl-border); border-radius:17px 17px 17px 5px;
      }
      [data-skin="washi"] #fleetView section.fl-card { border-radius:20px 20px 20px 7px; }
      [data-skin="washi"] #fleetView .fl-triage-card {
        background-image:radial-gradient(125% 140% at 100% 0%,var(--fl-err-soft),transparent 63%),repeating-linear-gradient(25deg,rgba(255,255,255,.10) 0 1px,transparent 1px 6px),linear-gradient(150deg,var(--fl-surface-2),var(--fl-surface));
        border-color:var(--fl-err-soft);
      }
      [data-skin="washi"] #fleetView .fl-kpi-icon { border-radius:50%; }
      [data-skin="washi"] #fleetView .fl-kpi-val .big { font-family:Georgia,"Noto Serif SC","Songti SC","SimSun",serif; font-weight:600; letter-spacing:-.4px; }
      [data-skin="washi"] #fleetView .fl-panel-title,
      [data-skin="washi"] #fleetView .fl-group-name,
      [data-skin="washi"] #fleetView .fl-table th { font-family:Georgia,"Noto Serif SC","Songti SC","SimSun",serif; font-weight:600; letter-spacing:.3px; }
      [data-skin="washi"] #fleetView .fl-table th { background:rgba(228,214,192,.62); color:#6b5e4e; font-size:10px; }
      [data-skin="washi"] #fleetView .fl-btn,
      [data-skin="washi"] #fleetView .fl-input,
      [data-skin="washi"] #fleetView .fl-select { border-radius:999px; }
      [data-skin="washi"] #fleetView .fl-btn-primary { background:linear-gradient(135deg,#b15a3d,#9a452d); color:#fff8ec; box-shadow:0 6px 18px rgba(104,54,34,.18); }
      [data-skin="washi"] #fleetView .fl-btn-primary:hover { background:linear-gradient(135deg,#b15a3d,#9a452d); color:#fff8ec; }
      [data-skin="washi"] #fleetView .fl-seg button.active { background:rgba(96,123,87,.14); color:#536d4c; }
      [data-skin="washi"] #fleetView .fl-group-row.normal td { background:rgba(228,214,192,.36); }
      [data-skin="washi"] #fleetView .fl-drawer { border-radius:20px 20px 20px 8px; background-image:repeating-linear-gradient(25deg,rgba(255,255,255,.10) 0 1px,transparent 1px 6px),repeating-linear-gradient(155deg,rgba(112,85,54,.025) 0 1px,transparent 1px 9px),linear-gradient(180deg,var(--fl-surface-2),var(--fl-surface)); }
      [data-skin="washi"] #fleetView .fl-dock { border-radius:16px; }
      [data-skin="washi"][data-theme="dark"] #fleetView .fl-card,
      [data-skin="washi"][data-theme="dark"] #fleetView .fl-drawer { background-image:repeating-linear-gradient(25deg,rgba(255,255,255,.025) 0 1px,transparent 1px 6px),repeating-linear-gradient(155deg,rgba(0,0,0,.08) 0 1px,transparent 1px 9px),linear-gradient(150deg,var(--fl-surface-2),var(--fl-surface)); }
      [data-skin="washi"][data-theme="dark"] #fleetView .fl-triage-card { background-image:radial-gradient(125% 140% at 100% 0%,var(--fl-err-soft),transparent 63%),repeating-linear-gradient(25deg,rgba(255,255,255,.025) 0 1px,transparent 1px 6px),linear-gradient(150deg,var(--fl-surface-2),var(--fl-surface)); }
      [data-skin="washi"][data-theme="dark"] #fleetView .fl-table th { background:rgba(255,244,222,.045); color:var(--fl-muted); }
      [data-skin="washi"][data-theme="dark"] #fleetView .fl-seg button.active { background:rgba(154,187,141,.16); color:#b9d1ad; }
      [data-skin="washi"][data-theme="dark"] #fleetView .fl-group-row.normal td { background:rgba(255,244,222,.035); }
      #fleetView .fl-col-off { display:none!important; }
      #fleetView .fl-col-summary { font-size:11px; color:var(--fl-text-2); padding:8px 10px; margin-bottom:8px; border-radius:8px; background:var(--fl-accent-soft); }
      #fleetView .fl-col-grid { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:6px; max-height:min(64vh,660px); overflow-y:auto; padding-right:2px; }
      #fleetView .fl-col-option { display:flex; align-items:flex-start; gap:8px; min-width:0; padding:7px 9px; border:1px solid var(--fl-border); border-radius:8px; background:var(--fl-surface-2); cursor:pointer; }
      #fleetView .fl-col-option:hover { border-color:var(--fl-border-strong); background:var(--fl-hover); }
      #fleetView .fl-col-option.is-locked { cursor:default; opacity:.82; }
      #fleetView .fl-col-option input { width:14px!important; height:14px; margin:1px 0 0; flex:0 0 auto; accent-color:var(--fl-accent); cursor:pointer; }
      #fleetView .fl-col-option.is-locked input { cursor:default; }
      #fleetView .fl-col-option-text { min-width:0; display:block; }
      #fleetView .fl-col-option-name { display:flex; align-items:center; gap:5px; font-size:11.5px; font-weight:620; color:var(--fl-text); line-height:1.35; }
      #fleetView .fl-col-option.is-optional .fl-col-option-name::after { content:"可选"; font-size:8.5px; font-weight:600; color:var(--fl-accent); background:var(--fl-accent-soft); border-radius:999px; padding:1px 5px; line-height:1.35; }
      #fleetView .fl-col-option-hint { display:block; margin-top:2px; font-size:9.5px; color:var(--fl-muted); line-height:1.35; }
      @media (max-width:640px) { #fleetView .fl-col-grid { grid-template-columns:1fr; } }
      @media (max-width:960px) {
        #fleetView .fl-kpi-grid { grid-template-columns:repeat(2,minmax(0,1fr)); }
        #fleetView .fl-kpi { min-height:102px; }
      }
      @media (max-width:640px) {
        #fleetView .fl-kpi-grid { grid-template-columns:1fr; }
        #fleetView .fl-panel-head { padding:15px 14px 10px; }
        #fleetView .fl-toolbar { padding-left:14px; padding-right:14px; }
        #fleetView .fl-footer { padding-left:14px; padding-right:14px; }
      }
      /* Narrow: keep 3 brand tabs + dropdown; keep brands, search and status in one row. */
      #fleetView .fl-more-select { display:none; flex:0 0 auto; height:28px; max-width:124px; padding:0 22px 0 8px; border:1px solid var(--fl-border); border-radius:var(--fl-r-btn); background:var(--fl-surface-2); color:var(--fl-text-2); font-size:11px; }
      #fleetView .fl-more-select.active { background:var(--fl-accent-soft); color:var(--fl-accent); border-color:transparent; font-weight:600; }
      [data-skin="aluminum"][data-theme="dark"] #fleetView .fl-seg button.active { background:linear-gradient(180deg,#315a6c,#254757); color:#e6fbf5; }
      #fleetView td[data-fl-col="model"] { white-space:nowrap; }
      #fleetView .fl-model-cell { display:inline-flex; align-items:center; white-space:nowrap; max-width:100%; }
      #fleetView .fl-model-cell .fl-brand-pill { flex:0 0 auto; margin-right:5px; }
      #fleetView .fl-model-cell .fl-model-name { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; font-weight:550; }
      #fleetView .fl-model-link { display:inline-flex; align-items:center; max-width:100%; color:inherit; text-decoration:none; cursor:pointer; }
      #fleetView .fl-model-link:hover .fl-model-name { color:var(--fl-accent); text-decoration:underline; text-underline-offset:2px; }
      #flBrandSeg > button:nth-child(n+7) { display:none; }
      #fleetView .fl-more-select { display:inline-block; height:28px; padding:0 22px 0 8px; border-radius:999px; border:1px dashed var(--fl-border-strong); background:transparent; color:var(--fl-muted); font-size:10.5px; font-weight:600; cursor:pointer; }
      #fleetView .fl-more-select.active { border-style:solid; border-color:var(--fl-accent); background:var(--fl-accent-soft); color:var(--fl-accent); }
      #fleetView .fl-toolbar-left { flex-wrap:nowrap; gap:8px; width:100%; }
      #fleetView #flBrandSeg { flex:0 0 auto; flex-wrap:nowrap; }
      #fleetView #flBrandSeg button { flex:0 0 auto; white-space:nowrap; }
      #fleetView #flSearchInput { flex:0 0 270px; width:270px; min-width:0!important; }
      #fleetView #flStatusFilter { flex:0 0 auto; max-width:155px; }
      @media (max-width:1200px) {
        #flBrandSeg > button:nth-child(n+4) { display:none; }
        #fleetView .fl-more-select { display:inline-block; }
        #fleetView .fl-toolbar-left { flex-wrap:nowrap; gap:6px; width:100%; }
        #fleetView #flBrandSeg { flex:0 0 auto; flex-wrap:nowrap; }
        #fleetView #flBrandSeg button { flex:0 0 auto; white-space:nowrap; }
        #fleetView #flSearchInput { flex:0 0 220px; width:220px; min-width:0!important; }
        #fleetView #flStatusFilter { flex:0 0 auto; max-width:128px; }
      }
      @media (max-width:1020px) {
        #fleetView .fl-kpi-strip { grid-template-columns:repeat(4,minmax(0,1fr)); }
        #fleetView .fl-ks-item { padding:10px 10px; }
        #fleetView .fl-ks-v i { display:none; }
      }
      @media (max-width:860px) {
        #fleetView .fl-kpi-strip { grid-template-columns:repeat(4,minmax(0,1fr)); margin-bottom:10px; }
        #fleetView .fl-ks-item { padding:10px 7px; border-right:1px solid var(--fl-border); border-bottom:0; min-width:0; }
        #fleetView .fl-ks-l { font-size:9px; gap:2px; justify-content:flex-start; overflow:hidden; }
        #fleetView .fl-ks-l em { display:none; }
        #fleetView .fl-ks-l em.fl-ks-red { display:inline; font-size:8.5px; margin-left:auto; flex:none; }
        #fleetView .fl-ks-full { display:none; }
        #fleetView .fl-ks-short { display:inline; }
        #fleetView .fl-ks-v { margin-top:3px; gap:2px; overflow:hidden; }
        #fleetView .fl-ks-v b { font-size:17px; }
        #fleetView .fl-ks-v > span:not(.fl-ks-triage):not(.fl-ks-m-sub) { font-size:8.5px; }
        #fleetView .fl-ks-v i, #fleetView .fl-ks-v .fl-ks-triage { display:none; }
        #fleetView .fl-ks-v .fl-ks-m-sub { display:inline; font-size:8.5px; color:var(--fl-text-2); white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
        #fleetView .fl-panel-head { padding:13px 12px 10px; gap:10px; }
        #fleetView .fl-panel-actions { width:100%; justify-content:flex-start; }
        #fleetView .fl-panel-actions .fl-btn { font-size:11px; padding:5px 9px; }
        #fleetView .fl-toolbar { padding:9px 12px; }
        #fleetView .fl-toolbar-left { flex-wrap:wrap; gap:6px; }
        #fleetView #flBrandSeg { flex:1 1 100%; overflow-x:auto; scrollbar-width:none; }
        #fleetView #flBrandSeg::-webkit-scrollbar { display:none; }
        #fleetView #flSearchInput { flex:1 1 100%; width:auto; min-width:0!important; }
        #fleetView #flStatusFilter { flex:1 1 100%; max-width:none; }
        #fleetView .fl-selection-row { padding:9px 12px; }
        #fleetView .fl-sel-note { display:none; }
        #fleetView .fl-table-wrap { display:none; }
        #fleetView .fl-mobile-cards { display:flex; flex-direction:column; gap:8px; padding:10px 12px 4px; }
        #fleetView .fl-m-group-label { display:flex; align-items:center; gap:6px; margin:4px 2px 0; font-size:11px; font-weight:700; }
        #fleetView .fl-m-group-label::before { content:""; width:6px; height:6px; border-radius:50%; background:currentColor; }
        #fleetView .fl-m-group-label.zero { color:var(--fl-err); }
        #fleetView .fl-m-group-label.warn { color:var(--fl-warn); }
        #fleetView .fl-m-group-label.ok { color:var(--fl-ok); }
        #fleetView .fl-m-group-label span { color:var(--fl-muted); font-weight:500; font-size:10px; margin-left:auto; }
        #fleetView .fl-m-card { border:1px solid var(--fl-border); border-radius:13px; padding:11px 12px; background:var(--fl-surface-2); }
        #fleetView .fl-m-card.zero { border-color:rgba(255,128,128,.30); background:linear-gradient(135deg, rgba(255,128,128,.12), var(--fl-surface-2) 55%); box-shadow:inset 3px 0 0 var(--fl-err); }
        #fleetView .fl-m-card.warn { border-color:rgba(246,191,90,.28); background:linear-gradient(135deg, rgba(246,191,90,.10), var(--fl-surface-2) 55%); box-shadow:inset 3px 0 0 var(--fl-warn); }
        #fleetView .fl-m-card.fl-sel { border-color:var(--fl-accent); }
        #fleetView .fl-m-top { display:flex; align-items:flex-start; justify-content:space-between; gap:8px; }
        #fleetView .fl-m-title { display:flex; align-items:center; gap:6px; flex-wrap:wrap; font-size:13px; font-weight:700; }
        #fleetView .fl-m-meta { display:flex; align-items:center; gap:6px; flex-wrap:wrap; margin-top:4px; color:var(--fl-muted); font-size:10.5px; }
        #fleetView .fl-m-stats { display:flex; align-items:center; gap:10px; flex-wrap:wrap; margin-top:8px; }
        #fleetView .fl-m-stat { display:inline-flex; align-items:baseline; gap:4px; font-size:10.5px; color:var(--fl-muted); }
        #fleetView .fl-m-stat b { font-family:ui-monospace,Consolas,monospace; font-size:12px; color:var(--fl-text); font-weight:650; }
        #fleetView .fl-m-stat b.red { color:var(--fl-err); }
        #fleetView .fl-m-stat b.amber { color:var(--fl-warn); }
        #fleetView .fl-m-card .fl-qa-row { display:flex; justify-content:flex-start; flex-wrap:wrap; margin-top:9px; padding-top:8px; border-top:1px solid var(--fl-border); gap:5px; }
        #fleetView .fl-m-card .fl-qa { height:27px; padding:0 9px; font-size:11px; border-color:var(--fl-border); background:var(--fl-surface); }
        #fleetView .fl-footer { padding:10px 12px; }
      }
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
    else if (k === 'jasminer') { col = 'var(--fl-warn)'; bg = 'var(--fl-warn-soft)'; }
    else if (k === 'goldshell') { col = 'var(--fl-ok)'; bg = 'var(--fl-ok-soft)'; }
    else if (k === 'ipollo') { col = 'var(--fl-accent)'; bg = 'var(--fl-accent-soft)'; }
    else if (k === 'iceriver') { col = 'var(--fl-ir)'; bg = 'var(--fl-ir-soft)'; }
    else if (k === 'bitdeer') { col = 'var(--fl-accent)'; bg = 'var(--fl-accent-soft)'; }
    else if (k === 'auradine') { col = 'var(--fl-warn)'; bg = 'var(--fl-warn-soft)'; }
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

  const FAULT_CONFIDENCE_LABELS = { reported: '明确证据', likely: '高度疑似', possible: '可能' };
  const FAULT_CATEGORY_LABELS = {
    connectivity: '离线/连接', cooling: '散热/水冷', hashboard: '芯片/算力板', power: '电源/供电',
    config: '配置/待配置', network: '网络/矿池', performance: '算力/性能', firmware: '固件/模式', unknown: '未知错误码'
  };

  function faultToneClass(severity, stale) {
    if (stale) return 'is-stale';
    if (severity === 'error') return 'is-error';
    if (severity === 'warn') return 'is-warn';
    return 'is-info';
  }

  function faultHintColor(severity, stale) {
    if (stale) return 'var(--fl-muted)';
    if (severity === 'error') return 'var(--fl-err)';
    if (severity === 'warn') return 'var(--fl-warn)';
    return 'var(--fl-accent)';
  }

  function faultBriefHintHTML(m) {
    const f = m && m.primary_fault;
    if (!f || !f.title) return '';
    const stale = !!f.stale;
    const shown = (stale ? '上次：' : '') + String(f.title || '');
    const faultCount = Math.max(0, Number(m.fault_count || 0));
    const extra = faultCount > 1 ? `<span class="fl-fault-more">+${faultCount - 1}</span>` : '';
    const tip = (stale ? '历史状态（非当前）：' : '疑似故障提示：') + String(f.title || '') + (faultCount > 1 ? `（共 ${faultCount} 条故障）` : '') + '；点击行查看依据与排查建议';
    return `<span class="fl-fault-hint" title="${C.esc(tip)}"><i class="fl-fault-hint-dot" style="background:${faultHintColor(f.severity, stale)}"></i><span class="fl-fault-hint-title">${C.esc(shown)}</span>${extra}</span>`;
  }

  function minerHasFaultInfo(m) {
    return !!(m && ((m.primary_fault && m.primary_fault.title) || Number(m.fault_count || 0) > 0));
  }

  function faultPreviewListHTML(items, ordered, limit) {
    const list = (items || []).map(x => String(x || '')).filter(Boolean);
    if (!list.length) return '';
    const shown = list.slice(0, limit);
    const more = list.length - shown.length;
    const tag = ordered ? 'ol' : 'ul';
    const moreLi = more > 0 ? `<li>…另有 ${more} 项，点击该行查看完整内容</li>` : '';
    return `<${tag} class="fl-fault-list">${shown.map(x => `<li>${C.esc(x)}</li>`).join('')}${moreLi}</${tag}>`;
  }

  function renderFaultPreviewHTML(report, fallbackBrief) {
    const findings = Array.isArray(report && report.findings) ? report.findings : [];
    const brief = (report && report.primary_fault) || fallbackBrief || null;
    if (!findings.length) {
      if (brief && brief.title) {
        const stale = !!(brief.stale || (report && report.stale));
        const conf = FAULT_CONFIDENCE_LABELS[brief.confidence] || brief.confidence || '可能';
        const cat = FAULT_CATEGORY_LABELS[brief.category] || brief.category || '未知';
        const staleHTML = stale ? `<div class="fl-fault-stale">当前为历史状态，最后一次采集结果可能已过期；请以最新遥测为准。</div>` : '';
        const note = (report && report.note) ? `<div class="fl-fault-summary">${C.esc(String(report.note))}</div>` : '';
        const facts = faultFactsHTML(report);
        return `<div class="fl-fault-head"><span class="fl-fault-kicker">故障分析</span><span class="fl-fault-badge">${C.esc(conf)} · ${C.esc(cat)}</span></div>
          <div class="fl-fault-title">${C.esc(String(brief.title || ''))}</div>
          ${note}${staleHTML}${facts}
          <div class="fl-fault-popover-foot">点击该行查看完整故障分析、证据与规则来源</div>`;
      }
      if (report) {
        const note = report.note ? String(report.note) : '未发现符合当前规则的异常证据。';
        return `<div class="fl-fault-head"><span class="fl-fault-kicker">故障分析</span><span class="fl-fault-badge">无异常线索</span></div>
          <div class="fl-fault-summary">${C.esc(note)}</div>
          ${faultFactsHTML(report)}
          <div class="fl-fault-popover-foot">仅作只读排查参考，不会自动重启、改池、调频或修改网络</div>`;
      }
      return '<div class="fl-fault-popover-loading">暂无可用的故障分析结果。</div>';
    }
    const primary = findings[0];
    const stale = !!(primary.stale || report.stale);
    const conf = FAULT_CONFIDENCE_LABELS[primary.confidence] || primary.confidence || '可能';
    const cat = FAULT_CATEGORY_LABELS[primary.category] || primary.category || '未知';
    const staleHTML = stale
      ? `<div class="fl-fault-stale">当前为历史状态，最后一次成功采集：${C.esc(report.observed_at_ts ? C.fmtStamp(report.observed_at_ts) : '-')}；旧数据仅作参考。</div>` : '';
    const summary = primary.summary ? `<div class="fl-fault-summary">${C.esc(String(primary.summary))}</div>` : '';
    const causes = (primary.possible_causes || []).length
      ? `<div class="fl-fault-section-title">可能原因</div>${faultPreviewListHTML(primary.possible_causes, true, FAULT_PREVIEW_LIST_LIMIT)}` : '';
    const checks = (primary.checks || []).length
      ? `<div class="fl-fault-section-title">建议排查</div>${faultPreviewListHTML(primary.checks, true, FAULT_PREVIEW_LIST_LIMIT)}` : '';
    const otherCount = findings.length - 1;
    const others = otherCount > 0
      ? `<div class="fl-fault-popover-note">另有 ${otherCount} 条其他故障线索，点击该行查看完整分析。</div>` : '';
    const rawCode = primary.raw_code ? ` <span class="fl-num" style="font-size:11px;font-weight:500">原始码 ${C.esc(String(primary.raw_code))}</span>` : '';
    return `<div class="fl-fault-head"><span class="fl-fault-kicker">故障分析</span><span class="fl-fault-badge">${C.esc(conf)} · ${C.esc(cat)}</span></div>
      <div class="fl-fault-title">${C.esc(String(primary.title || ''))}${rawCode}</div>
      ${summary}${staleHTML}${causes}${checks}${others}
      <div class="fl-fault-popover-foot">点击该行查看完整分析、原始证据与处理原因记录；仅作只读排查参考</div>`;
  }

  function faultPopoverFallbackHTML(m, loading) {
    const hasBrief = m && m.primary_fault && m.primary_fault.title;
    const briefHTML = hasBrief ? renderFaultPreviewHTML(null, m.primary_fault) : '<div class="fl-fault-popover-loading">正在读取故障分析…</div>';
    return briefHTML + (loading ? '<div class="fl-fault-popover-note">正在读取完整故障分析…</div>' : '');
  }

  function positionFaultPopover(rect) {
    const pop = document.getElementById('flFaultPopover');
    if (!pop || !rect) return;
    const vw = Number(window.innerWidth || 1280);
    const vh = Number(window.innerHeight || 800);
    const pw = pop.offsetWidth || 400;
    const ph = pop.offsetHeight || 220;
    let left = Number(rect.left || 0);
    if (left + pw > vw - 10) left = vw - pw - 10;
    if (left < 10) left = 10;
    let top = Number(rect.bottom || 0) + 8;
    if (top + ph > vh - 10) {
      const above = Number(rect.top || 0) - 8 - ph;
      top = above >= 10 ? above : Math.max(10, vh - ph - 10);
    }
    pop.style.left = left + 'px';
    pop.style.top = top + 'px';
  }

  function hideFaultPopover() {
    if (faultPopoverHideTimer) { clearTimeout(faultPopoverHideTimer); faultPopoverHideTimer = null; }
    faultPopoverIP = '';
    faultPopoverAnchorRect = null;
    faultPopoverRequestSeq += 1;
    const pop = document.getElementById('flFaultPopover');
    if (pop) {
      pop.classList.add('hidden');
      pop.setAttribute('aria-hidden', 'true');
      pop.dataset.ip = '';
      pop.innerHTML = '';
    }
  }

  function scheduleHideFaultPopover() {
    if (faultPopoverHideTimer) clearTimeout(faultPopoverHideTimer);
    faultPopoverHideTimer = setTimeout(() => { faultPopoverHideTimer = null; hideFaultPopover(); }, 160);
  }

  function cancelHideFaultPopover() {
    if (faultPopoverHideTimer) { clearTimeout(faultPopoverHideTimer); faultPopoverHideTimer = null; }
  }

  function showFaultPopover(ip, anchor) {
    const m = (fleetState && fleetState.miners || []).find(x => x.ip === ip);
    const pop = document.getElementById('flFaultPopover');
    if (!m || !pop || !minerHasFaultInfo(m)) { hideFaultPopover(); return; }
    cancelHideFaultPopover();
    if (anchor && anchor.getBoundingClientRect) faultPopoverAnchorRect = anchor.getBoundingClientRect();
    const isNewIP = faultPopoverIP !== ip;
    faultPopoverIP = ip;
    pop.classList.remove('hidden');
    pop.setAttribute('aria-hidden', 'false');
    pop.dataset.ip = ip;
    if (!isNewIP && pop.innerHTML) {
      positionFaultPopover(faultPopoverAnchorRect);
      return;
    }
    pop.innerHTML = faultPopoverFallbackHTML(m, true);
    positionFaultPopover(faultPopoverAnchorRect);
    const seq = ++faultPopoverRequestSeq;
    const cached = faultPreviewCache.get(ip);
    let request;
    if (cached && (Date.now() - cached.ts) < FAULT_POPOVER_CACHE_TTL_MS) {
      request = Promise.resolve(cached.report);
    } else {
      request = C.api('/api/fleet/faults?ip=' + encodeURIComponent(ip)).then(d => {
        if (!d || !d.ok || !d.fault) throw new Error((d && d.error) || '暂无故障分析结果');
        faultPreviewCache.set(ip, { ts: Date.now(), report: d.fault });
        return d.fault;
      });
    }
    request.then(report => {
      if (seq !== faultPopoverRequestSeq || faultPopoverIP !== ip) return;
      pop.innerHTML = renderFaultPreviewHTML(report, m.primary_fault);
      positionFaultPopover(faultPopoverAnchorRect);
    }).catch(err => {
      if (seq !== faultPopoverRequestSeq || faultPopoverIP !== ip) return;
      const msg = String((err && err.message) || err || '读取失败');
      if (m.primary_fault && m.primary_fault.title) {
        pop.innerHTML = renderFaultPreviewHTML(null, m.primary_fault) +
          `<div class="fl-fault-popover-note">完整故障分析读取失败：${C.esc(msg)}</div>`;
      } else {
        pop.innerHTML = `<div class="fl-fault-popover-loading">读取故障分析失败：${C.esc(msg)}</div>`;
      }
      positionFaultPopover(faultPopoverAnchorRect);
    });
  }

  function faultListHTML(items, ordered) {
    const list = (items || []).map(x => String(x || '')).filter(Boolean);
    if (!list.length) return '';
    const tag = ordered ? 'ol' : 'ul';
    return `<${tag} class="fl-fault-list">${list.map(x => `<li>${C.esc(x)}</li>`).join('')}</${tag}>`;
  }

  function faultEvidenceHTML(items) {
    const list = (items || []).filter(x => x && (x.label || x.value));
    if (!list.length) return '';
    return `<div class="fl-fault-evidence">${list.map(x => `<div class="fl-fault-ev-row"><span>${C.esc(String(x.label || x.field || ''))}</span><span>${C.esc(String(x.value || ''))}</span></div>`).join('')}</div>`;
  }

  function faultFactsHTML(report) {
    const facts = (report && report.facts) || [];
    if (!facts.length) return '';
    return `<div class="fl-fault-section-title">已确认现象</div>${faultEvidenceHTML(facts)}`;
  }

  function renderOtherFaultHTML(f) {
    if (!f) return '';
    const conf = FAULT_CONFIDENCE_LABELS[f.confidence] || f.confidence || '可能';
    const cat = FAULT_CATEGORY_LABELS[f.category] || f.category || '未知';
    const summary = f.summary ? `<div class="fl-fault-summary">${C.esc(f.summary)}</div>` : '';
    const causes = (f.possible_causes || []).length
      ? `<div class="fl-fault-section-title">可能原因</div>${faultListHTML(f.possible_causes, true)}` : '';
    const checks = (f.checks || []).length
      ? `<div class="fl-fault-section-title">建议排查</div>${faultListHTML(f.checks, true)}` : '';
    const ev = faultEvidenceHTML(f.evidence || []);
    return `<div class="fl-fault-other">
      <div class="fl-fault-other-title">${C.esc(String(f.title || ''))}</div>
      <div class="fl-fault-meta">${C.esc(cat)} · ${C.esc(conf)}${f.raw_code ? ' · 原始码 ' + C.esc(String(f.raw_code)) : ''}</div>
      ${summary}
      <details><summary>展开该线索的原因与排查建议</summary>${causes}${checks}${ev ? '<div class="fl-fault-section-title">原始证据</div>' + ev : ''}${f.source ? `<div class="fl-fault-meta">依据：${C.esc(String(f.source))}</div>` : ''}</details>
    </div>`;
  }

  function renderFaultReportHTML(report) {
    const findings = Array.isArray(report && report.findings) ? report.findings : [];
    const observedText = report && report.observed_at_ts ? C.fmtStamp(report.observed_at_ts) : '-';
    const catalog = report && report.catalog_version ? String(report.catalog_version) : '-';
    if (!findings.length) {
      const note = (report && report.note) ? report.note : '未发现符合当前规则的异常证据。';
      const facts = faultFactsHTML(report);
      return `<div class="fl-fault-head"><span class="fl-fault-kicker">可能故障</span><span class="fl-fault-badge">规则库 ${C.esc(catalog)}</span></div>
        <div class="fl-fault-summary">${C.esc(note)}</div>
        ${facts}
        <div class="fl-fault-meta">采集时间 ${C.esc(observedText)} · 本结果来自设备只读遥测，不执行自动处置</div>`;
    }
    const primary = findings[0];
    const stale = !!(primary.stale || report.stale);
    const conf = FAULT_CONFIDENCE_LABELS[primary.confidence] || primary.confidence || '可能';
    const cat = FAULT_CATEGORY_LABELS[primary.category] || primary.category || '未知';
    const staleHTML = stale
      ? `<div class="fl-fault-stale">当前为历史状态，最后一次成功采集：${C.esc(observedText)}。离线/采集失败后不会把旧错误码或旧温度当作当前结论。</div>` : '';
    const summary = primary.summary ? `<div class="fl-fault-summary">${C.esc(primary.summary)}</div>` : '';
    const causes = (primary.possible_causes || []).length
      ? `<div class="fl-fault-section-title">可能原因（按排查优先级）</div>${faultListHTML(primary.possible_causes, true)}` : '';
    const checks = (primary.checks || []).length
      ? `<div class="fl-fault-section-title">建议排查（先做安全、低成本项）</div>${faultListHTML(primary.checks, true)}` : '';
    const ev = faultEvidenceHTML(primary.evidence || []);
    const rawSource = `${primary.source ? '依据：' + String(primary.source) : ''}${primary.rule_id ? ' · 规则 ' + String(primary.rule_id) : ''}`;
    const others = findings.slice(1).map(renderOtherFaultHTML).join('');
    const outcomeOptions = FAULT_ACTUAL_CATEGORY_OPTIONS.map(o => `<option value="${C.esc(o.value)}">${C.esc(o.label)}</option>`).join('');
    const outcomeForm = `<details class="fl-fault-outcome"><summary>记录实际处理原因（本地保存，供后续规则校准）</summary>
      <div class="fl-fault-outcome-row">
        <select id="flFaultOutcomeSel" class="fl-select" aria-label="实际处理原因">${outcomeOptions}</select>
        <button type="button" class="fl-btn fl-btn-soft fl-btn-xs" id="flFaultOutcomeBtn">保存实际原因</button>
      </div>
      <div class="fl-fault-outcome-msg" id="flFaultOutcomeMsg">仅记录所选分类及当前故障摘要标识，不保存备注、密码或钱包；不会自动修改规则或设备。</div>
    </details>`;
    return `<div class="fl-fault-head"><span class="fl-fault-kicker">可能故障</span><span class="fl-fault-badge">${C.esc(conf)} · ${C.esc(cat)}</span></div>
      <div class="fl-fault-title">${C.esc(String(primary.title || ''))}${primary.raw_code ? ` <span class="fl-num" style="font-size:11.5px;font-weight:500">原始码 ${C.esc(String(primary.raw_code))}</span>` : ''}</div>
      ${summary}
      ${staleHTML}
      ${faultFactsHTML(report)}
      ${causes}
      ${checks}
      ${others ? `<div class="fl-fault-section-title">其他线索（${findings.length - 1} 项）</div>${others}` : ''}
      <details><summary>原始证据与规则来源</summary>
        ${ev}
        <div class="fl-fault-meta">${C.esc(rawSource)}</div>
        <div class="fl-fault-meta">规则库 ${C.esc(catalog)} · 采集 ${C.esc(observedText)}${report.analyzed_at_ts ? ' · 分析 ' + C.esc(C.fmtClock(report.analyzed_at_ts)) : ''}</div>
      </details>
      <div class="fl-fault-meta">仅作只读排查参考，不代表已确诊；不会自动重启、改池、调频或修改网络。</div>
      ${outcomeForm}`;
  }

  const FAULT_ACTUAL_CATEGORY_OPTIONS = [
    ['', '请选择实际处理发现的原因'],
    ['cooling', '散热/水冷通道堵塞、风扇或散热不足'],
    ['hashboard', '芯片/算力板或排线槽位故障'],
    ['power', '电源/供电或保护策略'],
    ['config', '未配置/矿池或模式配置错误'],
    ['firmware', '固件/版本或升级问题'],
    ['network', '网络/交换机/代理/矿池链路'],
    ['performance', '升频/调频/性能受限'],
    ['connectivity', '矿机离线/无法连接'],
    ['unknown', '其他或暂时无法确认']
  ].map(pair => ({ value: pair[0], label: pair[1] }));

  function bindFaultOutcomeActions(ip) {
    const btn = document.getElementById('flFaultOutcomeBtn');
    const sel = document.getElementById('flFaultOutcomeSel');
    const msg = document.getElementById('flFaultOutcomeMsg');
    if (!btn || !sel || !msg) return;
    btn.onclick = async () => {
      if (!sel.value) {
        msg.textContent = '请先选择实际原因，再保存。';
        return;
      }
      btn.disabled = true;
      msg.textContent = '正在保存…';
      try {
        const d = await C.api('/api/fleet/faults/outcome', 'POST', { ip: String(ip || ''), actual_category: sel.value });
        if (!d || !d.ok) {
          msg.textContent = (d && d.error) || '保存失败，请稍后重试';
          return;
        }
        msg.textContent = '已记录实际原因（仅本地保存，用于后续校准；不会自动改动规则或设备）。';
        btn.disabled = true;
        sel.disabled = true;
      } catch (e) {
        msg.textContent = '保存失败：' + String((e && e.message) || e || '请求错误');
      } finally {
        if (!btn.disabled) btn.disabled = false;
      }
    };
  }

  async function loadDrawerFault(ip) {
    const expectedIP = String(ip || '');
    if (!expectedIP) return;
    let d;
    try {
      d = await C.api('/api/fleet/faults?ip=' + encodeURIComponent(expectedIP));
    } catch (e) {
      if (drawerIP !== expectedIP) return;
      const card = document.getElementById('flDrawerFaultCard');
      if (!card) return;
      card.className = 'fl-fault-card is-stale';
      card.innerHTML = `<div class="fl-fault-kicker">可能故障</div><div class="fl-fault-summary">读取故障提示失败：${C.esc(String((e && e.message) || e || '请求失败'))}。不影响矿机运行，刷新后重试。</div>`;
      return;
    }
    if (drawerIP !== expectedIP) return;
    const card = document.getElementById('flDrawerFaultCard');
    if (!card) return;
    if (!d || !d.ok || !d.fault) {
      card.className = 'fl-fault-card is-stale';
      card.innerHTML = `<div class="fl-fault-kicker">可能故障</div><div class="fl-fault-summary">${C.esc((d && d.error) || '暂无故障分析结果')}</div>`;
      return;
    }
    const rep = d.fault;
    const primary = rep.primary_fault || ((rep.findings || [])[0]);
    const stale = !!(rep.stale || (primary && primary.stale));
    const tone = faultToneClass(primary ? primary.severity : 'info', stale);
    card.className = 'fl-fault-card ' + tone;
    card.innerHTML = renderFaultReportHTML(rep);
    bindFaultOutcomeActions(expectedIP);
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

  function hashCellHTML(m, opts) {
    const triggerIP = (opts && opts.faultTriggerIP) ? String(opts.faultTriggerIP) : '';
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
    return `<div class="fl-hash-cell${triggerIP ? ' fl-fault-trigger' : ''}"${triggerIP ? ` data-fault-ip="${C.esc(triggerIP)}"` : ''}>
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

  function ratedCellHTML(m) {
    const ghs = Number(m.rated_hash_ghs || 0);
    if (!(ghs > 0)) return '<span style="color:var(--fl-muted)">-</span>';
    const unit = m.hash_unit || 'TH/s';
    let val = ghs;
    if (unit === 'TH/s') val = ghs / 1000;
    else if (unit === 'MH/s') val = ghs * 1000;
    else if (unit === 'PH/s') val = ghs / 1e6;
    const rt = Number(m.hashrate_ghs || 0);
    const pct = rt > 0 ? `<span style="color:var(--fl-muted);margin-left:5px">达成 ${Math.round(rt / ghs * 100)}%</span>` : '';
    return `<span class="fl-num">${val.toFixed(2)} <span style="font-weight:400;color:var(--fl-muted)">${C.esc(unit)}</span></span>${pct}`;
  }

  function efficiencyCellHTML(m) {
    let jt = Number(m.power_rate_jt || 0);
    if (!(jt > 0) && Number(m.power_watts) > 0 && Number(m.hashrate_ghs) > 0) {
      jt = Number(m.power_watts) / (Number(m.hashrate_ghs) / 1000);
    }
    return jt > 0 ? `<span class="fl-num">${jt.toFixed(1)} <span style="font-weight:400;color:var(--fl-muted)">J/T</span></span>` : '<span style="color:var(--fl-muted)">-</span>';
  }

  function sharesCellHTML(m) {
    const acc = Number(m.accepted || 0), rej = Number(m.rejected || 0);
    if (acc + rej <= 0) return '<span style="color:var(--fl-muted)">-</span>';
    const rate = Number(m.reject_rate || 0);
    return `<span class="fl-num">${acc} / ${rej}</span><span style="color:var(--fl-muted);margin-left:4px">${rate.toFixed(2)}%</span>`;
  }

  function netModeCellHTML(m) {
    const mode = m.network && m.network.mode;
    if (mode) {
      return `<span class="fl-tag-pill" style="background:${mode === 'static' ? 'var(--fl-accent-soft)' : 'var(--fl-surface-2)'};color:${mode === 'static' ? 'var(--fl-accent)' : 'var(--fl-text-2)'}">${C.esc(IP_MODE_LABELS[mode] || mode)}</span>`;
    }
    const savedMode = m.network_applied && m.network_applied.config && m.network_applied.config.mode;
    if (!savedMode) return '<span style="color:var(--fl-muted)">-</span>';
    return `<span class="fl-tag-pill" style="background:var(--fl-surface-2);color:var(--fl-muted)" title="未读取到当前分配方式">IP未知</span><span class="fl-tag-pill" style="margin-left:4px;background:var(--fl-surface-2);color:var(--fl-text-2)" title="最近一次本系统下发（非实时回读），不代表当前状态">下发：${C.esc(IP_MODE_LABELS[savedMode] || savedMode)}（非实时）</span>`;
  }

  function networkAppliedHTML(m) {
    const rec = m.network_applied;
    const cfg = (rec && rec.config) || {};
    if (!rec || !cfg.mode) return '';
    const modeLabel = IP_MODE_LABELS[cfg.mode] || cfg.mode;
    const dnsText = (Array.isArray(cfg.dns) && cfg.dns.length) ? cfg.dns.join(' / ') : '-';
    const sourceLabels = { single: '单台设置', batch: '批量任务' };
    const rebootLabels = {
      requested: '已请求重启',
      automatic: '设备自动重启',
      failed: '重启响应异常',
      not_required: '无需额外重启'
    };
    const source = sourceLabels[rec.source] || rec.source || '-';
    const reboot = rebootLabels[rec.reboot_status] || rec.reboot_status || '-';
    const staticRows = cfg.mode === 'static' ? `
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">下发 IP / 掩码</span><span class="fl-num">${C.esc(cfg.ip || '-')} / ${C.esc(cfg.netmask || '-')}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">下发网关</span><span class="fl-num">${C.esc(cfg.gateway || '-')}</span></div>` : '';
    const hostRow = cfg.hostname ? `<div class="fl-d-kv"><span style="color:var(--fl-muted)">下发主机名</span><span class="fl-num">${C.esc(cfg.hostname)}</span></div>` : '';
    const appliesAt = rec.applied_at_ts ? C.fmtStamp(rec.applied_at_ts) : '-';
    const hasLive = !!(m.network && m.network.mode);
    const note = hasLive
      ? '上方为矿机实时回读；本记录仅表示本系统最近一次成功下发，不替代实时状态。'
      : '仅表示本系统最近一次成功下发的配置，不代表矿机当前已生效；本次未取得实时回读。';
    return `
        <div style="margin-top:9px;padding-top:9px;border-top:1px dashed var(--fl-border-strong)">
          <div style="display:flex;justify-content:space-between;gap:8px;flex-wrap:wrap;align-items:center">
            <span style="font-size:11.5px;font-weight:650;color:var(--fl-accent)">最近一次本系统下发（非实时回读）</span>
            <span class="fl-num" style="font-size:10.5px;color:var(--fl-muted)">${C.esc(appliesAt)}</span>
          </div>
          <div class="fl-d-kv"><span style="color:var(--fl-muted)">下发内容</span><span style="font-weight:600">${C.esc(modeLabel)}</span></div>
          ${staticRows}
          <div class="fl-d-kv"><span style="color:var(--fl-muted)">下发 DNS</span><span class="fl-num" style="word-break:break-all;text-align:right">${C.esc(dnsText)}</span></div>
          ${hostRow}
          <div class="fl-d-kv"><span style="color:var(--fl-muted)">来源 / 重启</span><span>${C.esc(source)} · ${C.esc(reboot)}</span></div>
          <div style="font-size:11px;color:${netCaps.read ? 'var(--fl-muted)' : 'var(--fl-warn)'};line-height:1.5;margin-top:4px">${C.esc(note)}</div>
        </div>`;
  }

  function lastErrorCellHTML(m) {
    if (!m.last_error) return '<span style="color:var(--fl-muted)">-</span>';
    return `<span class="fl-trunc" style="max-width:180px;color:var(--fl-err)" title="${C.esc(m.last_error)}">${C.esc(m.last_error)}</span>`;
  }

  function mountUI() {
    if (mounted) return;
    mounted = true;
    injectStyles();
    const root = document.getElementById('fleetView');
    if (!root) return;

    root.innerHTML = `
      <!-- COMPACT 2-ROW KPI STRIP -->
      <section class="fl-card fl-kpi-strip" id="flKpiStrip">
        <div class="fl-ks-item">
          <div class="fl-ks-l"><span>矿机总数</span><em class="fl-ks-ok">在线 <span id="flOnlineRate">0%</span></em></div>
          <div class="fl-ks-v"><b id="flTotal">0</b><span>台</span><i>· 在线 <span id="flOnline">0</span> · <span id="flOnlineRateSub">0%</span> 在线率</i><span class="fl-ks-m-sub" id="flOnlineMobileSub">在线 0 · 0%</span></div>
        </div>
        <div class="fl-ks-item">
          <div class="fl-ks-l"><span>实时总算力</span><em class="fl-ks-muted" id="flHashUnitTop">TH/s</em></div>
          <div class="fl-ks-v"><b id="flHashVal">0.00</b><span id="flHashUnit">TH/s</span><i id="flHashSub">· 平均 0.00 TH/s</i><span class="fl-ks-m-sub" id="flHashMobileSub">均 0.00</span></div>
        </div>
        <div class="fl-ks-item">
          <div class="fl-ks-l"><span>实时功耗</span><em class="fl-ks-muted" id="flPowerUnitTop">W</em></div>
          <div class="fl-ks-v"><b id="flPowerVal">0</b><span id="flPowerUnit">W</span><i>· <span id="flCoolingSub">风冷 0 台</span> · <span id="flEfficiency">- J/T</span></i><span class="fl-ks-m-sub" id="flEffMobileSub">- J/T</span></div>
        </div>
        <div class="fl-ks-item">
          <div class="fl-ks-l"><span>需要关注</span><em class="fl-ks-red"><span class="fl-ks-full"><span id="flAttentionCount">0</span> 台</span><span class="fl-ks-short"><span id="flAttentionShort">0</span>台</span></em></div>
          <div class="fl-ks-v fl-ks-mobile-value"><b id="flAttentionMobileCount">0</b><span>台</span></div>
          <div class="fl-ks-v fl-ks-triage-row">
            <button type="button" class="fl-ks-triage red" data-fl-quick="zero_hash">零算力 <b id="flZeroHash">0</b></button>
            <button type="button" class="fl-ks-triage amber" data-fl-quick="high_temp">高温告警 <b id="flHighTemp">0</b></button>
            <button type="button" class="fl-ks-triage gray" data-fl-quick="offline">离线 <b id="flOffline">0</b></button>
            <span class="hidden" id="flChainFault">0</span>
            <span class="fl-ks-m-sub" id="flAlertMobileSub">零算力 0 · 高温 0</span>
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
            <button type="button" class="fl-btn fl-btn-xs" id="flJobViewBtn">查看进度</button>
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

      <!-- LOCAL FAULT HISTORY BUFFER / OFFLINE QUEUE (read-only) -->
      <details class="fl-card" id="flLocalFaultCard" style="margin-bottom:14px;padding:10px 14px">
        <summary style="cursor:pointer;font-size:12.5px;font-weight:650;color:var(--fl-text-2);display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;list-style:none">
          <span>本地故障历史缓冲与上报队列（只读）</span>
          <span class="fl-num" id="flLocalFaultSummary" style="font-size:11px;font-weight:500;color:var(--fl-muted)">展开查看</span>
        </summary>
        <div id="flLocalFaultBody" style="margin-top:8px;font-size:11.5px;color:var(--fl-text-2);line-height:1.55">正在加载本地故障缓冲状态…</div>
      </details>

      <!-- MAIN WIDE TABLE CARD -->
      <section class="fl-card fl-list-card">
        <div class="fl-panel-top">
          <div class="fl-toolbar">
          <div class="fl-toolbar-left">
            <div class="fl-seg" id="flBrandSeg">
              <button type="button" data-fl-brand="all" class="active">全部型号 <span class="fl-num" id="flCntAll">0</span></button>
              <button type="button" data-fl-brand="antminer">蚂蚁 <span class="fl-num" id="flCntAnt">0</span></button>
              <button type="button" data-fl-brand="whatsminer">神马 <span class="fl-num" id="flCntWm">0</span></button>
              <button type="button" data-fl-brand="avalon">阿瓦隆 <span class="fl-num" id="flCntAv">0</span></button>
              <button type="button" data-fl-brand="iceriver">冰河 <span class="fl-num" id="flCntIr">0</span></button>
              <button type="button" data-fl-brand="jasminer">茉莉 <span class="fl-num" id="flCntJas">0</span></button>
              <button type="button" data-fl-brand="goldshell">金贝 <span class="fl-num" id="flCntGold">0</span></button>
              <button type="button" data-fl-brand="ipollo">iPollo <span class="fl-num" id="flCntIpollo">0</span></button>
              <button type="button" data-fl-brand="bitdeer">Bitdeer <span class="fl-num" id="flCntBitdeer">0</span></button>
              <button type="button" data-fl-brand="auradine">Auradine <span class="fl-num" id="flCntAuradine">0</span></button>
              <button type="button" data-fl-brand="generic">通用 <span class="fl-num" id="flCntGen">0</span></button>
              <select id="flBrandMore" class="fl-more-select" aria-label="更多型号筛选">
                <option value="more">更多型号 ▾</option>
                <option value="avalon" data-count-id="flCntAv" data-label="阿瓦隆">阿瓦隆</option>
                <option value="iceriver" data-count-id="flCntIr" data-label="冰河">冰河</option>
                <option value="jasminer" data-count-id="flCntJas" data-label="茉莉">茉莉</option>
                <option value="goldshell" data-count-id="flCntGold" data-label="金贝">金贝</option>
                <option value="ipollo" data-count-id="flCntIpollo" data-label="iPollo">iPollo</option>
                <option value="bitdeer" data-count-id="flCntBitdeer" data-label="Bitdeer">Bitdeer</option>
                <option value="auradine" data-count-id="flCntAuradine" data-label="Auradine">Auradine</option>
                <option value="generic" data-count-id="flCntGen" data-label="通用">通用</option>
              </select>
            </div>
            <input id="flSearchInput" class="fl-input" style="min-width:180px" placeholder="搜索 IP / 型号 / 矿工名 / 矿池 / 机位..." />
            <select id="flStatusFilter" class="fl-select">
              <option value="all">状态：全部</option>
              <option value="online">仅正常在线</option>
              <option value="abnormal">告警 / 异常</option>
              <option value="offline">仅离线</option>
              <option value="high_temp">仅高温</option>
              <option value="zero_hash">仅零算力</option>
              <option value="chain_fault">仅掉板</option>
              <option value="ip_mismatch">仅 IP/后缀不一致</option>
            </select>
            <button type="button" class="fl-btn fl-btn-xs" id="flMismatchPinBtn" aria-pressed="true" title="IP 与矿工后缀不一致的矿机置顶并提示（点击切换）">后缀≠IP：置顶中</button>
            <select id="flMobileBrandSelect" class="fl-mobile-brand-select" aria-label="筛选品牌型号">
              <option value="all">全部型号</option>
              <option value="antminer">蚂蚁</option>
              <option value="whatsminer">神马</option>
              <option value="avalon">阿瓦隆</option>
              <option value="iceriver">冰河</option>
              <option value="jasminer">茉莉</option>
              <option value="goldshell">金贝</option>
              <option value="ipollo">iPollo</option>
              <option value="bitdeer">Bitdeer</option>
              <option value="auradine">Auradine</option>
              <option value="generic">通用</option>
            </select>
          </div>
          </div>
          <div class="fl-panel-actions">
            <button type="button" class="fl-btn fl-btn-primary" id="flReloadStateBtn" title="立即重新拉取最新矿机状态">↻ 刷新数据</button>
            <button type="button" class="fl-btn" id="flScanBtn">扫描网段</button>
            <button type="button" class="fl-btn fl-btn-danger hidden" id="flStopScanBtn">停止扫描</button>
            <button type="button" class="fl-btn" id="flPwdQuickBtn" title="配置蚂蚁/神马/阿瓦隆/冰河/Auradine 默认密码与免密后台">默认密码</button>
            <button type="button" class="fl-btn" id="flCfgBtn">网段设置</button>
            <button type="button" class="fl-btn" id="flColumnsBtn" title="选择要显示的列">列表项设置</button>
            <button type="button" class="fl-btn" id="flRefreshBtn" title="只刷新当前勾选的矿机">↻ 刷新所选</button>
            <button type="button" class="fl-btn" id="flExportCsvBtn">↓ CSV</button>
            <button type="button" class="fl-btn" id="flDensityBtn" title="切换表格行高密度">舒适</button>
            <div class="fl-mobile-more-wrap">
              <button type="button" class="fl-btn fl-mobile-more-btn" id="flMobileMoreBtn" aria-haspopup="true" aria-expanded="false">更多 ▾</button>
              <div class="fl-mobile-more-menu hidden" id="flMobileMoreMenu">
                <button type="button" data-fl-more-trigger="flPwdQuickBtn">默认密码</button>
                <button type="button" data-fl-more-trigger="flCfgBtn">网段设置</button>
                <button type="button" data-fl-more-trigger="flColumnsBtn">列表项设置</button>
                <button type="button" data-fl-more-trigger="flRefreshBtn">刷新所选</button>
                <button type="button" data-fl-more-trigger="flExportCsvBtn">导出 CSV</button>
                <button type="button" data-fl-more-trigger="flDensityBtn">切换紧凑/舒适</button>
              </div>
            </div>
          </div>
        </div>
        <span id="flPanelCount" class="hidden">0</span>

        <div class="fl-selection-row">
          <div class="fl-sel-left">
            <span class="fl-sel-text">已选 <b id="flSelBarCount">0</b> 台</span>
            <button type="button" class="fl-select-zero" id="flSelectZeroBtn">选择全部 0 算力 <span class="n" id="flZeroBtnCount">0</span></button>
            <span class="fl-sel-note">一键勾选 0 算力矿机，不改动其他已选项</span>
          </div>
          <div class="fl-sel-right">
            <span class="fl-sync-meta" id="flSyncMeta"><span class="fl-sync-dot"></span>自动刷新 2.5 秒 · 最后更新 <b id="flLastUpdated">--:--:--</b></span>
            <button type="button" class="fl-btn fl-btn-xs" id="flSelClearBtn">取消选择</button>
          </div>
        </div>

        <div class="fl-table-wrap">
          <table class="fl-table" id="flMainTable">
            <thead>
              <tr>
                <th style="width:32px;padding-left:14px"><input type="checkbox" id="flCheckAll" style="width:auto;cursor:pointer" /></th>
                <th class="th-sort" data-fl-col="ip" data-fl-sort="ip" title="默认排序：0 算力 → 高温 → 正常，同组内按 IP">IP / 机位</th>
                <th class="th-sort" data-fl-col="model" data-fl-sort="model">品牌 / 型号</th>
                <th class="th-sort" data-fl-col="status" data-fl-sort="status">状态</th>
                <th class="th-sort fl-r" data-fl-col="hash" data-fl-sort="hash">实时算力</th>
                <th class="fl-r" data-fl-col="avg_hash">平均算力</th>
                <th class="fl-r fl-col-off" data-fl-col="rated">额定算力 / 达成率</th>
                <th data-fl-col="chains">算力板</th>
                <th class="th-sort" data-fl-col="temp" data-fl-sort="temp">均温 / 峰值</th>
                <th class="fl-col-off" data-fl-col="cooling">散热 / 风扇</th>
                <th class="fl-r" data-fl-col="power">功耗 / 模式</th>
                <th class="fl-r fl-col-off" data-fl-col="efficiency">能效 J/T</th>
                <th data-fl-col="pool_user">主矿工名</th>
                <th data-fl-col="pool_url">矿池地址</th>
                <th class="fl-r fl-col-off" data-fl-col="shares">份额 / 拒绝率</th>
                <th class="fl-r" data-fl-col="uptime">运行时间</th>
                <th class="fl-col-off" data-fl-col="firmware">固件版本</th>
                <th class="fl-col-off" data-fl-col="mac">MAC 地址</th>
                <th class="fl-col-off" data-fl-col="net_mode">IP 获取方式</th>
                <th class="fl-col-off" data-fl-col="worker_suffix">矿工名后缀</th>
                <th class="fl-r fl-col-off" data-fl-col="failures">连续失败</th>
                <th class="fl-col-off" data-fl-col="first_seen">首次发现</th>
                <th class="fl-col-off" data-fl-col="last_error">最后错误</th>
                <th class="fl-col-off" data-fl-col="updated_at">最后刷新</th>
                <th class="fl-r" style="padding-right:14px">快捷操作</th>
              </tr>
            </thead>
            <tbody id="flMinerTbody"></tbody>
          </table>
        </div>
        <div id="flMobileCards" class="fl-mobile-cards"></div>

        <div class="fl-footer">
          <span id="flTableMeta">显示 0 台矿机 · 勾选任意行弹出批量操作栏 · 点击行查看右侧详情与诊断</span>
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
          <button type="button" class="fl-btn" id="flBatchNetBtn">🌐 批量改网络</button>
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
            <button type="button" class="fl-btn" id="flDrawerDiagBtn" title="导出当前状态与可用矿机日志（神马含官方完整日志包），供 AI / 技术支持分析">导出 AI 诊断包（状态+日志）</button>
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
                <input id="flDefAvPass" type="password" class="mono" style="flex:1" placeholder="留空按出厂默认（root 或空密码）" />
                <span class="stat-label" style="width:74px;text-align:right">自动填充</span>
              </div>
              <div class="row" style="gap:6px">
                <span class="fl-brand-pill" style="margin:0;width:62px;text-align:center;color:var(--fl-ir);background:var(--fl-ir-soft)">冰河</span>
                <input id="flDefIrUser" class="mono" style="flex:1" placeholder="默认账号 (admin)" value="admin" />
                <input id="flDefIrPass" type="password" class="mono" style="flex:1" placeholder="出厂默认 12345678 (留空用默认)" />
                <span class="stat-label" style="width:74px;text-align:right">Cookie 会话</span>
              </div>
              <div class="row" style="gap:6px">
                <span class="fl-brand-pill" style="margin:0;width:62px;text-align:center;color:var(--fl-warn);background:var(--fl-warn-soft)">Auradine</span>
                <input id="flDefAuUser" class="mono" style="flex:1" placeholder="默认账号 (admin)" value="admin" />
                <input id="flDefAuPass" type="password" class="mono" style="flex:1" placeholder="出厂默认 admin (留空用默认)" />
                <span class="stat-label" style="width:74px;text-align:right">Token 会话</span>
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
          <div class="stat-label" style="margin:-2px 0 10px 0;line-height:1.55">推荐只填写矿池 1。矿池 2/3 默认全部留空；留空下发时会清空矿机原有的备用池与矿工名，不会保留旧值。</div>
          <div class="field">
            <label>矿池 2（备用池 1，可选）</label>
            <div class="row-3">
              <input id="flPool2Url" class="mono" placeholder="可选" />
              <input id="flPool2User" class="mono" placeholder="默认留空" />
              <input id="flPool2Pass" class="mono" placeholder="默认留空" />
            </div>
          </div>
          <div class="field">
            <label>矿池 3（备用池 2，可选）</label>
            <div class="row-3">
              <input id="flPool3Url" class="mono" placeholder="可选" />
              <input id="flPool3User" class="mono" placeholder="默认留空" />
              <input id="flPool3Pass" class="mono" placeholder="默认留空" />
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

      <!-- MINER NETWORK MODAL -->
      <div id="flNetModal" class="modal-mask hidden">
        <div class="sheet" style="max-width:580px;max-height:92vh;overflow-y:auto">
          <div class="card-head">
            <div class="card-title">矿机网络配置 — <span id="flNetMiner" class="fl-num"></span></div>
            <button type="button" class="btn-sm" id="flCloseNetBtn">✕</button>
          </div>
          <div id="flNetHint" class="stat-label" style="line-height:1.6;margin-bottom:12px"></div>
          <div class="field">
            <label>IP 分配方式</label>
            <select id="flNetMode" style="width:100%"></select>
          </div>
          <div id="flNetStaticFields">
            <div class="field">
              <label>IP 地址</label>
              <input id="flNetIP" class="mono" placeholder="192.168.2.50" autocomplete="off" />
            </div>
            <div class="row-2">
              <div class="field"><label>子网掩码</label><input id="flNetMask" class="mono" placeholder="255.255.255.0" autocomplete="off" /></div>
              <div class="field"><label>默认网关</label><input id="flNetGateway" class="mono" placeholder="192.168.2.1" autocomplete="off" /></div>
            </div>
          </div>
          <div id="flNetDnsWrap">
            <div class="row-2">
              <div class="field"><label>首选 DNS <span id="flNetDnsReq">*</span></label><input id="flNetDNS1" class="mono" placeholder="192.168.2.1" autocomplete="off" /></div>
              <div class="field" id="flNetDNS2Wrap"><label>备用 DNS（可选）</label><input id="flNetDNS2" class="mono" placeholder="8.8.8.8" autocomplete="off" /></div>
            </div>
          </div>
          <div class="field" id="flNetHostWrap">
            <label>设备主机名（可选）</label>
            <input id="flNetHostname" class="mono" placeholder="miner-50" maxlength="63" autocomplete="off" />
          </div>
          <div class="card" style="padding:10px 12px;margin-bottom:14px;background:var(--surface-2)">
            <div id="flNetWarn" style="font-size:12px;color:var(--fl-warn);line-height:1.6"></div>
          </div>
          <div class="row" style="justify-content:flex-end">
            <button type="button" id="flCancelNetBtn">取消</button>
            <button type="button" class="btn-primary" id="flSaveNetBtn">确认下发</button>
          </div>
        </div>
      </div>

      <!-- BATCH NETWORK MODAL -->
      <div id="flBatchNetModal" class="modal-mask hidden">
        <div class="sheet" style="max-width:760px;max-height:92vh;overflow-y:auto">
          <div class="card-head">
            <div class="card-title">批量网络配置（已选 <span id="flBatchNetSelCnt">0</span> 台）</div>
            <button type="button" class="btn-sm" id="flCloseBatchNetBtn">✕</button>
          </div>
          <div id="flBatchNetHint" class="stat-label" style="line-height:1.6;margin-bottom:10px"></div>
          <div class="field">
            <label>IP 分配方式（统一）</label>
            <select id="flBatchNetMode" style="width:100%">
              <option value="static">静态 IP</option>
              <option value="dhcp">DHCP 自动获取（由路由器分配）</option>
            </select>
          </div>
          <div id="flBatchNetStaticFields">
            <div class="row-2">
              <div class="field"><label>统一子网掩码</label><input id="flBatchNetMask" class="mono" placeholder="255.255.255.0" autocomplete="off" /></div>
              <div class="field"><label>统一默认网关</label><input id="flBatchNetGateway" class="mono" placeholder="192.168.2.1" autocomplete="off" /></div>
            </div>
          </div>
          <div id="flBatchNetDnsWrap">
            <div class="row-2">
              <div class="field"><label>首选 DNS <span id="flBatchNetDnsReq">*</span></label><input id="flBatchNetDNS1" class="mono" placeholder="192.168.2.1" autocomplete="off" /></div>
              <div class="field" id="flBatchNetDNS2Wrap"><label>备用 DNS（可选）</label><input id="flBatchNetDNS2" class="mono" placeholder="8.8.8.8" autocomplete="off" /></div>
            </div>
            <div id="flBatchNetDnsHint" class="stat-label" style="line-height:1.5;margin:-4px 0 8px"></div>
          </div>
          <div class="field">
            <label>逐台目标 IP（静态模式默认保留当前 IP，可逐台修改）</label>
            <div style="max-height:270px;overflow:auto;border:1px solid var(--fl-border);border-radius:var(--fl-r-btn);background:var(--fl-surface-2)">
              <table style="width:100%;border-collapse:collapse;font-size:12px">
                <thead><tr style="color:var(--fl-muted);font-weight:500">
                  <th style="padding:7px 9px;text-align:left">当前台账 IP</th>
                  <th style="padding:7px 9px;text-align:left">型号</th>
                  <th style="padding:7px 9px;text-align:left">目标 IP（静态）</th>
                  <th style="padding:7px 9px;text-align:left">本次状态</th>
                </tr></thead>
                <tbody id="flBatchNetRows"></tbody>
              </table>
            </div>
          </div>
          <div class="card" style="padding:10px 12px;margin-bottom:14px;background:var(--surface-2)">
            <div id="flBatchNetWarn" style="font-size:12px;color:var(--fl-warn);line-height:1.6"></div>
          </div>
          <div class="row" style="justify-content:flex-end">
            <button type="button" id="flCancelBatchNetBtn">取消</button>
            <button type="button" class="btn-primary" id="flDoBatchNetBtn">确认批量下发</button>
          </div>
        </div>
      </div>

      <!-- COLUMN VISIBILITY SETTINGS -->
      <div id="flColsModal" class="modal-mask hidden">
        <div class="sheet" style="max-width:620px;max-height:90vh;overflow-y:auto">
          <div class="card-head">
            <div>
              <div class="card-title">列表项设置</div>
              <div class="stat-label" style="margin-top:3px;line-height:1.55">勾选要在矿机列表中显示的列，修改立即生效并自动记住；勾选框、IP / 机位与操作列固定显示。</div>
            </div>
            <button type="button" class="btn-sm" id="flCloseColsBtn">✕</button>
          </div>
          <div class="fl-col-summary" id="flColsSummary"></div>
          <div class="fl-col-grid" id="flColsGrid"></div>
          <label class="fl-mismatch-setting">
            <input type="checkbox" id="flMismatchPinChk" checked />
            <span>IP 与矿工后缀不一致时置顶并提示（关闭后不置顶、不显示徽章与详情提醒）</span>
          </label>
          <div class="row" style="justify-content:space-between;margin-top:12px">
            <button type="button" class="btn-sm" id="flResetColsBtn">恢复默认列</button>
            <button type="button" class="btn-primary" id="flDoneColsBtn">完成</button>
          </div>
        </div>
      </div>

      <!-- BATCH JOB PROGRESS / RESULT MODAL -->
      <div id="flJobModal" class="modal-mask hidden" role="dialog" aria-modal="true" aria-labelledby="flJobModalTitle">
        <div class="sheet" style="max-width:820px;max-height:92vh;display:flex;flex-direction:column;gap:12px;padding:0;overflow:hidden">
          <div style="padding:16px 18px 12px;border-bottom:1px solid var(--fl-border);display:flex;align-items:flex-start;justify-content:space-between;gap:10px;flex-wrap:wrap">
            <div style="min-width:0">
              <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
                <span class="fl-status-pill" id="flJobModalBadge" style="background:var(--fl-accent-soft);color:var(--fl-accent)">执行中</span>
                <span id="flJobModalTitle" style="font-weight:700;font-size:15px;color:var(--fl-text)">批量任务</span>
              </div>
              <div id="flJobModalSub" class="stat-label" style="margin-top:4px;line-height:1.5"></div>
            </div>
            <button type="button" class="fl-btn fl-btn-xs" id="flJobModalCloseX" aria-label="关闭">✕</button>
          </div>
          <div style="padding:0 18px;display:flex;flex-direction:column;gap:9px">
            <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;font-size:12px;color:var(--fl-text-2)">
              <span class="fl-num" id="flJobModalCounts">0/0 · 成功 0 · 失败 0</span>
              <span class="fl-num" id="flJobModalPct">0%</span>
            </div>
            <div style="height:8px;border-radius:999px;background:var(--fl-surface-2);overflow:hidden">
              <div id="flJobModalBar" style="height:100%;width:0%;background:var(--fl-accent-solid);transition:width .25s"></div>
            </div>
            <div id="flJobModalResult" class="hidden" style="padding:9px 11px;border-radius:10px;font-size:12.5px;font-weight:600;line-height:1.55"></div>
          </div>
          <div style="padding:0 18px;overflow-y:auto;overflow-x:auto;flex:1;min-height:90px">
            <table class="fl-table">
              <thead><tr><th>IP</th><th>型号</th><th>结果</th><th>说明</th><th>时间</th></tr></thead>
              <tbody id="flJobModalItems"></tbody>
            </table>
          </div>
          <div style="padding:12px 18px 16px;border-top:1px solid var(--fl-border);display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
            <span class="stat-label" id="flJobModalHint" style="line-height:1.5">关闭弹窗不会中断任务，任务继续在后台执行；结束后会再次弹窗提示结果。</span>
            <div style="display:flex;gap:8px;flex-wrap:wrap">
              <button type="button" class="fl-btn fl-btn-danger hidden" id="flJobModalCancelBtn">取消任务</button>
              <button type="button" class="fl-btn hidden" id="flJobModalBgBtn">后台运行</button>
              <button type="button" class="fl-btn fl-btn-primary hidden" id="flJobModalOkBtn">关闭</button>
            </div>
          </div>
        </div>
      </div>
      <!-- FAULT ANALYSIS HOVER POPOVER -->
      <div id="flFaultPopover" class="fl-fault-popover hidden" role="tooltip" aria-hidden="true"></div>
    `;

    applyDensity();
    applyFleetColumnVisibility();
    bindEvents();
  }

  function applyDensity() {
    const tbl = document.getElementById('flMainTable');
    const btn = document.getElementById('flDensityBtn');
    if (tbl) {
      tbl.classList.toggle('is-compact', compactMode);
      tbl.classList.toggle('is-comfortable', !compactMode);
    }
    if (btn) btn.textContent = compactMode ? '紧凑' : '舒适';
    localStorage.setItem('aero_fleet_density', compactMode ? 'compact' : 'comfortable');
  }

  function updateColumnSettingsSummary() {
    const dataVisible = visibleFleetColumnDefs().length;
    const total = FLEET_COLUMN_DEFS.length;
    const summary = document.getElementById('flColsSummary');
    if (summary) summary.textContent = `当前显示 ${dataVisible + 2} 列 / 最多 ${total + 2} 列（含固定勾选框与操作列；IP / 机位固定）`;
    const btn = document.getElementById('flColumnsBtn');
    if (btn) btn.title = `当前显示 ${dataVisible + 2} 列，点击设置列表项`;
  }

  function applyFleetColumnVisibility() {
    const table = document.getElementById('flMainTable');
    if (!table) return;
    table.querySelectorAll('[data-fl-col]').forEach(el => {
      el.classList.toggle('fl-col-off', !visibleColumnKeys.has(el.dataset.flCol));
    });
    document.querySelectorAll('#flColsGrid [data-fl-col-choice]').forEach(cb => {
      if (cb.dataset.flColChoice === 'ip') return;
      cb.checked = visibleColumnKeys.has(cb.dataset.flColChoice);
    });
    updateColumnSettingsSummary();
  }

  function renderColumnSettings() {
    const grid = document.getElementById('flColsGrid');
    if (!grid) return;
    grid.innerHTML = '';
    FLEET_COLUMN_DEFS.forEach(col => {
      const label = document.createElement('label');
      label.className = 'fl-col-option' + (col.default ? '' : ' is-optional') + (col.locked ? ' is-locked' : '');
      const cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.dataset.flColChoice = col.key;
      cb.checked = visibleColumnKeys.has(col.key) || !!col.locked;
      cb.disabled = !!col.locked;
      if (!col.locked) cb.onchange = () => {
        if (cb.checked) visibleColumnKeys.add(col.key);
        else visibleColumnKeys.delete(col.key);
        persistVisibleColumnKeys();
        if (sortField !== 'ip' && !visibleColumnKeys.has(sortField)) { sortField = 'ip'; sortDir = 'asc'; }
        applyFleetColumnVisibility();
        renderTable();
      };
      const text = document.createElement('span');
      text.className = 'fl-col-option-text';
      const name = document.createElement('span');
      name.className = 'fl-col-option-name';
      name.textContent = col.label + (col.locked ? ' · 固定' : '');
      const hint = document.createElement('span');
      hint.className = 'fl-col-option-hint';
      hint.textContent = col.hint || '';
      text.appendChild(name);
      text.appendChild(hint);
      label.appendChild(cb);
      label.appendChild(text);
      grid.appendChild(label);
    });
    updateColumnSettingsSummary();
  }

  function openColumnSettings() {
    renderColumnSettings();
    syncMismatchPinUI();
    document.getElementById('flColsModal').classList.remove('hidden');
  }

  function syncQuickButtons() {
    document.querySelectorAll('[data-fl-quick]').forEach(btn => {
      btn.classList.toggle('is-active', filterStatus === btn.dataset.flQuick);
    });
  }

  function syncBrandTabs() {
    document.querySelectorAll('[data-fl-brand]').forEach(b => {
      b.classList.toggle('active', b.dataset.flBrand === filterBrand);
    });
    const mobile = document.getElementById('flMobileBrandSelect');
    if (mobile) mobile.value = filterBrand;
    const more = document.getElementById('flBrandMore');
    if (!more) return;
    const extra = !['all', 'antminer', 'whatsminer'].includes(filterBrand);
    more.value = extra ? filterBrand : 'more';
    more.classList.toggle('active', extra);
  }

  function bindEvents() {
    document.getElementById('flDensityBtn').onclick = () => { compactMode = !compactMode; applyDensity(); };
    document.getElementById('flColumnsBtn').onclick = openColumnSettings;
    const mismatchPinBtn = document.getElementById('flMismatchPinBtn');
    if (mismatchPinBtn) mismatchPinBtn.onclick = () => setMismatchPin(!mismatchPinOn);
    const mismatchPinChk = document.getElementById('flMismatchPinChk');
    if (mismatchPinChk) mismatchPinChk.onchange = e => setMismatchPin(e.target.checked);
    syncMismatchPinUI();
    document.getElementById('flCloseColsBtn').onclick = () => document.getElementById('flColsModal').classList.add('hidden');
    document.getElementById('flDoneColsBtn').onclick = () => document.getElementById('flColsModal').classList.add('hidden');
    document.getElementById('flColsModal').onclick = e => { if (e.target.id === 'flColsModal') document.getElementById('flColsModal').classList.add('hidden'); };
    document.getElementById('flResetColsBtn').onclick = () => {
      visibleColumnKeys = new Set(FLEET_DEFAULT_COLUMN_KEYS);
      persistVisibleColumnKeys();
      if (!visibleColumnKeys.has(sortField)) { sortField = 'ip'; sortDir = 'asc'; }
      renderColumnSettings();
      applyFleetColumnVisibility();
      renderTable();
      C.toast('已恢复默认列表项');
    };

    document.querySelectorAll('[data-fl-brand]').forEach(btn => {
      btn.onclick = () => {
        filterBrand = btn.dataset.flBrand;
        syncBrandTabs();
        renderTable();
      };
    });
    document.getElementById('flBrandMore').onchange = e => {
      filterBrand = e.target.value === 'more' ? 'all' : e.target.value;
      syncBrandTabs();
      renderTable();
    };

    document.getElementById('flStatusFilter').onchange = e => {
      filterStatus = e.target.value;
      syncQuickButtons();
      renderTable();
    };
    const mobileBrandSel = document.getElementById('flMobileBrandSelect');
    if (mobileBrandSel) mobileBrandSel.onchange = e => {
      filterBrand = e.target.value || 'all';
      syncBrandTabs();
      renderTable();
    };
    (function bindMobileMoreMenu() {
      const btn = document.getElementById('flMobileMoreBtn');
      const menu = document.getElementById('flMobileMoreMenu');
      if (!btn || !menu) return;
      const close = () => { menu.classList.add('hidden'); btn.setAttribute('aria-expanded', 'false'); };
      btn.onclick = e => {
        e.stopPropagation();
        const open = menu.classList.contains('hidden');
        menu.classList.toggle('hidden', !open);
        btn.setAttribute('aria-expanded', open ? 'true' : 'false');
      };
      menu.onclick = e => {
        const item = e.target.closest('[data-fl-more-trigger]');
        if (!item) return;
        close();
        const target = document.getElementById(item.getAttribute('data-fl-more-trigger'));
        if (target) target.click();
      };
      document.addEventListener('click', e => {
        if (!menu.contains(e.target) && e.target !== btn) close();
      });
    })();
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
    document.getElementById('flSelClearBtn').onclick = () => { selectedIPs.clear(); renderTable(); };
    document.getElementById('flSelectZeroBtn').onclick = () => {
      const zeros = filteredMiners().filter(m => minerIPSortRank(m) === 0);
      if (!zeros.length) { C.toast('当前列表没有 0 算力矿机', true); return; }
      zeros.forEach(m => selectedIPs.add(m.ip));
      renderTable();
      C.toast(`已勾选 ${zeros.length} 台 0 算力矿机`);
    };
    document.getElementById('flReloadStateBtn').onclick = async () => {
      const btn = document.getElementById('flReloadStateBtn');
      if (btn) btn.disabled = true;
      try {
        await fetchState(true);
        if (document.getElementById('flLocalFaultCard') && document.getElementById('flLocalFaultCard').open) loadLocalFaultHistory();
        C.toast('矿机数据已刷新');
      } finally {
        if (btn) btn.disabled = false;
      }
    };
    const localFaultCard = document.getElementById('flLocalFaultCard');
    if (localFaultCard) {
      localFaultCard.addEventListener('toggle', () => { if (localFaultCard.open) loadLocalFaultHistory(); });
      const lfBtn = document.getElementById('flLocalFaultRefreshBtn');
      if (lfBtn) lfBtn.addEventListener('click', (e) => { e.preventDefault(); loadLocalFaultHistory(); });
    }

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
      const ips = Array.from(selectedIPs);
      if (!ips.length) { C.toast('请先勾选需要刷新的矿机', true); return; }
      try {
        C.toast(`正在刷新所选 ${ips.length} 台矿机状态...`);
        const d = await C.api('/api/fleet/refresh', 'POST', { ips });
        C.toast(`已刷新 ${ips.length} 台（在线 ${d.online || 0}，失败 ${d.failed || 0}）`);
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

    // Single-miner network configuration modal
    document.getElementById('flNetMode').onchange = syncNetworkModalFields;
    document.getElementById('flCloseNetBtn').onclick = closeNetworkModal;
    document.getElementById('flCancelNetBtn').onclick = closeNetworkModal;
    document.getElementById('flSaveNetBtn').onclick = submitNetworkConfig;
    document.getElementById('flNetModal').onclick = e => { if (e.target.id === 'flNetModal') closeNetworkModal(); };

    // Batch network configuration modal
    document.getElementById('flBatchNetBtn').onclick = () => openBatchNetworkModal(Array.from(selectedIPs));
    document.getElementById('flBatchNetMode').onchange = syncBatchNetworkFields;
    document.getElementById('flCloseBatchNetBtn').onclick = closeBatchNetworkModal;
    document.getElementById('flCancelBatchNetBtn').onclick = closeBatchNetworkModal;
    document.getElementById('flDoBatchNetBtn').onclick = submitBatchNetwork;
    document.getElementById('flBatchNetModal').onclick = e => { if (e.target.id === 'flBatchNetModal') closeBatchNetworkModal(); };

    // Job card controls
    document.getElementById('flJobToggleDetail').onclick = () => {
      jobDetailOpen = !jobDetailOpen;
      document.getElementById('flJobDetailWrap').classList.toggle('hidden', !jobDetailOpen);
      document.getElementById('flJobToggleDetail').textContent = jobDetailOpen ? '收起明细' : '展开明细';
    };
    document.getElementById('flJobCancelBtn').onclick = cancelActiveJob;
    document.getElementById('flJobViewBtn').onclick = () => {
      const job = fleetState && fleetState.active_job;
      if (!job) return C.toast('当前没有批量任务', true);
      openJobModal();
      renderJobModal(job);
    };
    document.getElementById('flJobCloseBtn').onclick = () => document.getElementById('flJobCard').classList.add('hidden');

    const faultPop = document.getElementById('flFaultPopover');
    if (faultPop) {
      faultPop.onmouseenter = cancelHideFaultPopover;
      faultPop.onmouseleave = scheduleHideFaultPopover;
    }
    if (document.addEventListener) {
      document.addEventListener('mousemove', e => {
        if (!faultPopoverIP) return;
        const t = e && e.target;
        if (t && t.closest) {
          if (t.closest('#flFaultPopover')) { cancelHideFaultPopover(); return; }
          const trig = t.closest('.fl-fault-trigger');
          if (trig && String(trig.dataset.faultIp || '') === faultPopoverIP) { cancelHideFaultPopover(); return; }
        }
        scheduleHideFaultPopover();
      });
      document.addEventListener('scroll', e => {
        const t = e && e.target;
        if (t && t.closest && t.closest('#flFaultPopover')) return;
        if (faultPopoverIP) hideFaultPopover();
      }, true);
      document.addEventListener('keydown', e => {
        if (e.key === 'Escape' && faultPopoverIP) hideFaultPopover();
      });
    }
    if (window.addEventListener) {
      window.addEventListener('resize', () => { if (faultPopoverIP) hideFaultPopover(); });
    }

    // Job progress / result modal controls
    document.getElementById('flJobModalCancelBtn').onclick = cancelActiveJob;
    document.getElementById('flJobModalBgBtn').onclick = minimizeJobModal;
    document.getElementById('flJobModalOkBtn').onclick = closeJobResultModal;
    document.getElementById('flJobModalCloseX').onclick = dismissJobModal;
    document.getElementById('flJobModal').onclick = e => { if (e.target.id === 'flJobModal') dismissJobModal(); };
    document.addEventListener('keydown', e => {
      if (e.key !== 'Escape') return;
      const modal = document.getElementById('flJobModal');
      if (!modal || modal.classList.contains('hidden')) return;
      dismissJobModal();
    });

    // Drawer controls
    document.getElementById('flDrawerCloseBtn').onclick = closeDrawer;
    document.getElementById('flDrawerMask').onclick = e => { if (e.target.id === 'flDrawerMask') closeDrawer(); };
    document.getElementById('flDrawerDiagBtn').onclick = () => {
      if (!drawerIP) return;
      const symptom = window.prompt('可选：简述故障现象，便于 AI 重点分析（例如：算力掉零 / 频繁重启 / 网络不通；留空直接确定）', '');
      if (symptom === null) return;
      C.toast('正在采集当前状态与矿机日志；神马完整日志包较大，可能需要数十秒，请保持页面打开…');
      window.location.href = C.apiURL('/api/fleet/diagnose?ip=' + encodeURIComponent(drawerIP) + '&symptom=' + encodeURIComponent(symptom.trim()));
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
    hideFaultPopover();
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

    // Bust any pre-v1.6.6 cached proxied login page; the server also sends no-store now.
    const proxyHref = C.apiURL('/api/fleet/webproxy/' + encodeURIComponent(m.ip) + '/?aero_proxy=1');
    const directHref = 'http://' + m.ip + '/';
    const pwrValText = m.power_watts > 0 ? ((m.power_estimated ? '~' : '') + m.power_watts + ' W' + (m.power_estimated ? ' (估)' : '')) : '-';
    const net = m.network || {};
    const netCaps = ((fleetState && fleetState.network_capabilities) || {})[m.brand] || {};
    const canNet = !!(netCaps.static_ip || netCaps.dhcp);
    const netModeText = IP_MODE_LABELS[net.mode] || '未知';
    const netDNS = (net.dns && net.dns.length) ? net.dns.join(' / ') : '-';
    let netReadHint = '';
    if (!netCaps.read) {
      netReadHint = canNet
        ? '该品牌接口只支持下发网络配置，不提供当前分配方式/网关/DNS 回读；“未知”不代表 DHCP。'
        : '该品牌当前驱动不支持读取或修改网络配置。';
    } else if (!net.mode) {
      netReadHint = '本次未读到网络参数，可能受认证或固件限制。';
    }
    const ipParts = String(m.ip || '').split('.');
    const ipLast = ipParts[ipParts.length - 1] || '';
    const ipLastTwo = ipParts.length >= 2 ? ipParts.slice(-2).join('x') : '';
    const suffixWarnHTML = (mismatchPinOn && m.worker_ip_mismatch) ? `
      <div class="fl-d-box" style="border-color:var(--fl-mismatch);background:var(--fl-mismatch-soft)">
        <div style="font-size:12px;font-weight:650;color:var(--fl-mismatch);margin-bottom:4px">矿工名后缀与 IP 不一致</div>
        <div style="font-size:11.5px;line-height:1.6">当前主矿池后缀：<b class="fl-num">${C.esc(m.worker_suffix || '-')}</b>；本机 IP：<b class="fl-num">${safeIP}</b>。<br/>一致后缀示例：<span class="fl-num">${C.esc(ipLast)}</span>、<span class="fl-num">${C.esc(ipLastTwo)}</span>、完整 IP 或 x 分隔完整 IP。</div>
      </div>` : '';
    const netInfoHTML = `
      <div class="fl-d-box">
        <div style="font-size:12px;font-weight:650;margin-bottom:6px">网络配置</div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">IP 分配方式</span><span style="font-weight:600">${C.esc(netModeText)}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">IP 地址 / 掩码</span><span class="fl-num">${C.esc(net.ip || m.ip || '-')} / ${C.esc(net.netmask || '-')}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">默认网关</span><span class="fl-num">${C.esc(net.gateway || '-')}</span></div>
        <div class="fl-d-kv"><span style="color:var(--fl-muted)">DNS 服务器</span><span class="fl-num" style="word-break:break-all;text-align:right">${C.esc(netDNS)}</span></div>
        ${(net.hostname || netCaps.hostname) ? `<div class="fl-d-kv"><span style="color:var(--fl-muted)">主机名</span><span class="fl-num">${C.esc(net.hostname || '-')}</span></div>` : ''}
        ${netReadHint ? `<div style="font-size:11px;color:var(--fl-muted);line-height:1.5;margin-top:4px">${C.esc(netReadHint)}</div>` : ''}
        ${networkAppliedHTML(m)}
      </div>`;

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
      ${suffixWarnHTML}
      <div id="flDrawerFaultCard" class="fl-fault-card is-info">
        <div class="fl-fault-kicker">可能故障</div>
        <div class="fl-fault-summary">正在读取本地故障规则分析…</div>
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
      ${netInfoHTML}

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
        ${canNet ? '<button type="button" class="fl-btn" id="flDrvNetBtn">🌐 网络设置</button>' : ''}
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
    const drvNetBtn = document.getElementById('flDrvNetBtn');
    if (drvNetBtn) drvNetBtn.onclick = () => openNetworkModal(m.ip);
    document.getElementById('flDrvRebootBtn').onclick = () => runBatchAction([m.ip], 'reboot', true);

    document.getElementById('flDrawerMask').classList.remove('hidden');
    loadDrawerFault(m.ip);
  }

  function syncNetworkModalFields() {
    if (!netTargetCaps) return;
    const caps = netTargetCaps;
    const mode = document.getElementById('flNetMode').value;
    const isStatic = mode === 'static';
    document.getElementById('flNetStaticFields').classList.toggle('hidden', !isStatic);
    document.getElementById('flNetDnsWrap').classList.toggle('hidden', !(isStatic || caps.dns_on_dhcp));
    document.getElementById('flNetDnsReq').style.display = isStatic ? '' : 'none';
    document.getElementById('flNetDNS2Wrap').classList.toggle('hidden', (caps.dns_max || 0) < 2);
    document.getElementById('flNetHostWrap').classList.toggle('hidden', !caps.hostname);
  }

  function closeNetworkModal() {
    const el = document.getElementById('flNetModal');
    if (el) el.classList.add('hidden');
    netTargetIP = '';
    netTargetCaps = null;
  }

  function openNetworkModal(ip) {
    const m = ((fleetState && fleetState.miners) || []).find(x => x.ip === ip);
    if (!m) return C.toast('未找到这台矿机的台账记录', true);
    const caps = ((fleetState && fleetState.network_capabilities) || {})[m.brand] || {};
    if (!(caps.static_ip || caps.dhcp)) return C.toast('该品牌/固件暂不支持下发网络配置', true);
    netTargetIP = ip;
    netTargetCaps = caps;
    const liveNet = m.network || {};
    const savedNet = (m.network_applied && m.network_applied.config) || {};
    const useSaved = !liveNet.mode && !!savedNet.mode;
    const net = useSaved ? savedNet : liveNet;
    document.getElementById('flNetMiner').textContent = `${m.ip} · ${m.model || BRAND_FULL[m.brand] || m.brand || ''}`;
    const modes = [];
    if (caps.static_ip) modes.push(['static', '静态 IP']);
    if (caps.dhcp) modes.push(['dhcp', 'DHCP 自动获取（由路由器分配）']);
    document.getElementById('flNetMode').innerHTML = modes.map(([value, label]) => `<option value="${value}">${C.esc(label)}</option>`).join('');
    const wanted = (net.mode === 'dhcp' && caps.dhcp) || !caps.static_ip ? 'dhcp' : 'static';
    document.getElementById('flNetMode').value = wanted;
    document.getElementById('flNetIP').value = net.ip || m.ip || '';
    document.getElementById('flNetMask').value = net.netmask || '255.255.255.0';
    document.getElementById('flNetGateway').value = net.gateway || '';
    const dnses = Array.isArray(net.dns) ? net.dns : [];
    document.getElementById('flNetDNS1').value = dnses[0] || '';
    document.getElementById('flNetDNS2').value = (caps.dns_max >= 2 && dnses[1]) ? dnses[1] : '';
    document.getElementById('flNetHostname').value = net.hostname || '';
    let hint = '';
    if (!caps.read) {
      hint = '该品牌固件不提供当前网络参数回读：显示“未知”不代表 DHCP；仍可按实际支持的字段下发配置。';
      if (useSaved) hint += ' 表单已带入最近一次本系统下发记录（非实时回读），请按现场情况核对后再下发。';
    } else if (!net.mode) {
      hint = '暂未读取到当前网络参数，请手动确认后下发。';
    } else {
      hint = `${useSaved ? '表单已带入最近一次本系统下发记录（非实时回读）' : '已读取当前配置'}：${net.mode === 'static' ? '静态 IP' : 'DHCP 自动获取'}。`;
    }
    hint += (caps.auto_reboot || caps.reboot_required) ? ' 下发后矿机将重启并短暂断线；如 IP 变化，请重新扫描新网段。' : ' 修改网络可能立即断开当前连接，请确认参数无误。';
    if (!caps.hostname) hint += ' 该品牌不支持设置主机名。';
    document.getElementById('flNetHint').textContent = hint;
    document.getElementById('flNetWarn').textContent = '仅对当前单台矿机生效。请确保 IP 未被占用，并与网关/掩码处于同一网段；错误配置可能导致矿机失联，需要现场恢复。';
    syncNetworkModalFields();
    document.getElementById('flNetModal').classList.remove('hidden');
  }

  async function submitNetworkConfig() {
    if (!netTargetIP || !netTargetCaps) return;
    const caps = netTargetCaps;
    const mode = document.getElementById('flNetMode').value;
    const showDNS = mode === 'static' || caps.dns_on_dhcp;
    const dns = [];
    if (showDNS) {
      const d1 = document.getElementById('flNetDNS1').value.trim();
      if (d1) dns.push(d1);
      if ((caps.dns_max || 0) >= 2) {
        const d2 = document.getElementById('flNetDNS2').value.trim();
        if (d2) dns.push(d2);
      }
    }
    const cfg = { mode };
    if (mode === 'static') {
      cfg.ip = document.getElementById('flNetIP').value.trim();
      cfg.netmask = document.getElementById('flNetMask').value.trim();
      cfg.gateway = document.getElementById('flNetGateway').value.trim();
      if (!cfg.ip || !cfg.netmask || !cfg.gateway) return C.toast('静态 IP 模式必须填写 IP 地址、子网掩码和网关', true);
      if (!dns.length) return C.toast('静态 IP 模式至少填写首选 DNS', true);
    }
    if (showDNS && dns.length) cfg.dns = dns;
    if (caps.hostname) {
      const hostname = document.getElementById('flNetHostname').value.trim();
      if (hostname) cfg.hostname = hostname;
    }
    const target = netTargetIP;
    const actionText = mode === 'static'
      ? `将 ${target} 设置为静态 IP ${cfg.ip} / ${cfg.netmask}，网关 ${cfg.gateway}${dns.length ? '，DNS ' + dns.join(' / ') : ''}`
      : `将 ${target} 切换为 DHCP 自动获取${dns.length ? '，DNS ' + dns.join(' / ') : ''}`;
    const riskText = (caps.auto_reboot || caps.reboot_required) ? '矿机将重启并短暂断线。' : '网络参数变更可能立即断开连接。';
    if (!window.confirm(`确认${actionText}？\n${riskText}\n错误配置可能导致矿机失联。`)) return;
    const btn = document.getElementById('flSaveNetBtn');
    const oldText = btn.textContent;
    btn.disabled = true;
    btn.textContent = '下发中...';
    try {
      const d = await C.api('/api/fleet/miners/network', 'POST', { ip: target, config: cfg });
      if (!d.ok) {
        C.toast(d.error || '网络配置下发失败', true);
        return;
      }
      C.toast(d.message || '网络配置已下发');
      closeNetworkModal();
      await fetchState();
    } catch (e) {
      C.toast(e.message || '网络配置下发失败', true);
    } finally {
      btn.disabled = false;
      btn.textContent = oldText;
    }
  }

  function batchNetworkSelectedMiners() {
    const all = (fleetState && fleetState.miners) || [];
    const byIP = new Map(all.map(m => [m.ip, m]));
    return batchNetTargetIPs.map(ip => byIP.get(ip)).filter(Boolean);
  }

  function openBatchNetworkModal(ips) {
    if (!ips.length) return C.toast('请先勾选至少一台矿机', true);
    const all = (fleetState && fleetState.miners) || [];
    const byIP = new Map(all.map(m => [m.ip, m]));
    const chosen = ips.map(ip => byIP.get(ip)).filter(Boolean);
    if (!chosen.length) return C.toast('所选矿机已不在台账中，请刷新后重试', true);
    const capsMap = (fleetState && fleetState.network_capabilities) || {};
    const supports = (m, mode) => {
      const c = capsMap[m.brand] || {};
      return mode === 'static' ? !!c.static_ip : !!c.dhcp;
    };
    const anyStatic = chosen.some(m => supports(m, 'static'));
    const anyDHCP = chosen.some(m => supports(m, 'dhcp'));
    if (!anyStatic && !anyDHCP) return C.toast('所选矿机均不支持下发网络配置', true);

    batchNetTargetIPs = chosen.map(m => m.ip);
    document.getElementById('flBatchNetSelCnt').textContent = String(chosen.length);
    const modeSel = document.getElementById('flBatchNetMode');
    modeSel.value = anyStatic ? 'static' : 'dhcp';

    // Prefill shared fields from the first live readback (preferred) or from a
    // clearly-labelled local history record. Target IPs always default to each
    // miner's current ledger IP and stay individually editable.
    let seed = chosen.map(m => m.network).find(n => n && n.mode) ||
      chosen.map(m => m.network_applied && m.network_applied.config).find(c => c && c.mode) || {};
    document.getElementById('flBatchNetMask').value = seed.netmask || '255.255.255.0';
    document.getElementById('flBatchNetGateway').value = seed.gateway || '';
    const dnses = Array.isArray(seed.dns) ? seed.dns : [];
    document.getElementById('flBatchNetDNS1').value = dnses[0] || '';
    document.getElementById('flBatchNetDNS2').value = dnses[1] || '';

    document.getElementById('flBatchNetRows').innerHTML = chosen.map(m => {
      const c = capsMap[m.brand] || {};
      return `<tr data-batch-net-ip="${C.esc(m.ip)}" data-static="${c.static_ip ? '1' : '0'}" data-dhcp="${c.dhcp ? '1' : '0'}" style="border-top:1px solid var(--fl-border)">
        <td class="fl-num" style="padding:6px 9px">${C.esc(m.ip)}</td>
        <td style="padding:6px 9px">${C.esc(m.model || BRAND_FULL[m.brand] || m.brand || '-')}</td>
        <td style="padding:6px 9px"><input type="text" class="mono fl-batch-net-target" data-ip="${C.esc(m.ip)}" value="${C.esc(m.ip)}" autocomplete="off" style="width:140px" /></td>
        <td class="fl-batch-net-state" style="padding:6px 9px;color:var(--fl-muted)"></td>
      </tr>`;
    }).join('');
    document.getElementById('flBatchNetModal').classList.remove('hidden');
    syncBatchNetworkFields();
  }

  function closeBatchNetworkModal() {
    const el = document.getElementById('flBatchNetModal');
    if (el) el.classList.add('hidden');
    batchNetTargetIPs = [];
  }

  function syncBatchNetworkFields() {
    const modeEl = document.getElementById('flBatchNetMode');
    if (!modeEl) return;
    const mode = modeEl.value === 'dhcp' ? 'dhcp' : 'static';
    const isStatic = mode === 'static';
    const capsMap = (fleetState && fleetState.network_capabilities) || {};
    const chosen = batchNetworkSelectedMiners();
    const capsFor = m => capsMap[m.brand] || {};
    const supports = (m, want) => {
      const c = capsFor(m);
      return want === 'static' ? !!c.static_ip : !!c.dhcp;
    };
    const eligible = chosen.filter(m => supports(m, mode));
    const allCanDnsOnDHCP = eligible.length > 0 && eligible.every(m => !!capsFor(m).dns_on_dhcp);
    const showDNS = isStatic || allCanDnsOnDHCP;
    const anyDNS2 = eligible.some(m => (capsFor(m).dns_max || 0) >= 2);

    document.getElementById('flBatchNetStaticFields').classList.toggle('hidden', !isStatic);
    document.getElementById('flBatchNetDnsWrap').classList.toggle('hidden', !showDNS);
    document.getElementById('flBatchNetDnsReq').style.display = isStatic ? '' : 'none';
    document.getElementById('flBatchNetDNS2Wrap').classList.toggle('hidden', !showDNS || !anyDNS2);

    const dnsHint = document.getElementById('flBatchNetDnsHint');
    if (isStatic) {
      const limited = eligible.filter(m => (capsFor(m).dns_max || 0) < 2).length;
      dnsHint.textContent = (limited > 0 && anyDNS2)
        ? '所选品牌 DNS 上限不同：部分品牌最多 1 个 DNS，填写备用 DNS 时这些矿机会逐项报错，不会中断其他矿机。'
        : '静态模式必须填写首选 DNS；品牌支持时可填写备用 DNS。';
    } else if (showDNS) {
      dnsHint.textContent = '所选可下发品牌均支持 DHCP 同时设置 DNS；DNS 可留空。';
    } else {
      dnsHint.textContent = '所选可下发品牌并非都支持 DHCP 下设置 DNS，本次不发送 DNS 字段。';
    }

    document.querySelectorAll('#flBatchNetRows tr[data-batch-net-ip]').forEach(tr => {
      const m = chosen.find(x => x.ip === tr.dataset.batchNetIp);
      const ok = !!m && supports(m, mode);
      const input = tr.querySelector('.fl-batch-net-target');
      if (input) input.disabled = !isStatic || !ok;
      tr.style.opacity = ok ? '1' : '.68';
      const state = tr.querySelector('.fl-batch-net-state');
      if (!state) return;
      if (ok) {
        state.textContent = isStatic ? '将下发静态 IP' : '将切换 DHCP';
        state.style.color = 'var(--fl-accent)';
      } else {
        state.textContent = '不支持此模式，将逐项报错';
        state.style.color = 'var(--fl-warn)';
      }
    });

    const ignored = chosen.length - eligible.length;
    let hint = `已选 ${chosen.length} 台，可下发 ${eligible.length} 台。任务将按列表顺序串行执行：逐台写入并等待重启结果后再处理下一台。`;
    if (ignored > 0) hint += ` 另有 ${ignored} 台不支持当前模式，将在任务明细中逐项报错。`;
    if (!isStatic && eligible.length > 0 && !showDNS) hint += ' 本次不会下发 DNS。';
    document.getElementById('flBatchNetHint').textContent = hint;
    document.getElementById('flBatchNetWarn').textContent = isStatic
      ? '仅对所选矿机生效。静态模式默认保留每台当前 IP，可逐台修改目标 IP；请确认掩码/网关同网段且 DNS 可用。沿用当前 DHCP 地址转静态时，请在路由器 DHCP 池中排除这些地址，避免后续再次分配冲突。下发后矿机将重启/短暂断线，错误配置可能导致失联，改 IP 后需重新扫描新网段。'
      : '仅对所选矿机生效。切换 DHCP 后矿机将重启并从路由器重新获取地址，原静态地址可能失效；请在路由器确认地址后重新扫描网段。';
    document.getElementById('flDoBatchNetBtn').disabled = eligible.length === 0;
  }

  async function submitBatchNetwork() {
    const chosen = batchNetworkSelectedMiners();
    if (!chosen.length || !batchNetTargetIPs.length) return C.toast('请先选择要配置的矿机', true);
    const mode = document.getElementById('flBatchNetMode').value === 'dhcp' ? 'dhcp' : 'static';
    const isStatic = mode === 'static';
    const capsMap = (fleetState && fleetState.network_capabilities) || {};
    const eligible = chosen.filter(m => {
      const c = capsMap[m.brand] || {};
      return isStatic ? !!c.static_ip : !!c.dhcp;
    });
    if (!eligible.length) return C.toast('所选矿机没有支持当前模式的设备', true);

    const showDNS = !document.getElementById('flBatchNetDnsWrap').classList.contains('hidden');
    const dns = [];
    if (showDNS) {
      const d1 = document.getElementById('flBatchNetDNS1').value.trim();
      if (d1) dns.push(d1);
      if (!document.getElementById('flBatchNetDNS2Wrap').classList.contains('hidden')) {
        const d2 = document.getElementById('flBatchNetDNS2').value.trim();
        if (d2) dns.push(d2);
      }
    }

    const cfg = { mode };
    const targets = {};
    if (isStatic) {
      cfg.netmask = document.getElementById('flBatchNetMask').value.trim();
      cfg.gateway = document.getElementById('flBatchNetGateway').value.trim();
      if (!cfg.netmask || !cfg.gateway) return C.toast('静态 IP 模式必须填写子网掩码和默认网关', true);
      if (!dns.length) return C.toast('静态 IP 模式至少填写首选 DNS', true);
      cfg.dns = dns;
      const inputs = {};
      document.querySelectorAll('#flBatchNetRows .fl-batch-net-target').forEach(inp => { inputs[inp.dataset.ip] = inp; });
      const seen = new Map();
      for (const m of eligible) {
        const inp = inputs[m.ip];
        const target = inp ? inp.value.trim() : '';
        if (!target) return C.toast(`请填写 ${m.ip} 的目标 IP`, true);
        if (C.parseIPv4Num(target) === null) return C.toast(`目标 IP 格式无效：${target}`, true);
        if (seen.has(target)) return C.toast(`目标 IP 重复：${target}（${seen.get(target)} 与 ${m.ip}）`, true);
        seen.set(target, m.ip);
        targets[m.ip] = target;
      }
    } else if (showDNS && dns.length) {
      cfg.dns = dns;
    }

    let targetSummary = '';
    if (isStatic) {
      const preview = eligible.slice(0, 8).map(m => `${m.ip} → ${targets[m.ip]}`).join('\n');
      targetSummary = `\n目标 IP（前 ${Math.min(eligible.length, 8)} 台）：\n${preview}` +
        (eligible.length > 8 ? `\n… 其余 ${eligible.length - 8} 台按弹窗列表执行` : '');
    }
    const modeLine = isStatic
      ? `静态 IP，掩码 ${cfg.netmask}，网关 ${cfg.gateway}，DNS ${dns.join(' / ')}`
      : `DHCP 自动获取${showDNS && dns.length ? '，DNS ' + dns.join(' / ') : ''}`;
    const ignored = chosen.length - eligible.length;
    const ignoredLine = ignored > 0 ? `\n另有 ${ignored} 台不支持当前模式，将在任务明细中逐项报错。` : '';
    const dhcpPoolWarn = isStatic ? '\n如沿用当前 DHCP 地址转静态，请在路由器 DHCP 池中排除这些地址，以免后续再分配冲突。' : '';
    const confirmText = `确认向 ${eligible.length} 台矿机批量下发以下配置？\n${modeLine}${targetSummary}${ignoredLine}\n任务将串行执行；矿机将重启/短暂断线，错误配置可能导致失联。${dhcpPoolWarn}`;
    if (!window.confirm(confirmText)) return;

    const btn = document.getElementById('flDoBatchNetBtn');
    const oldText = btn.textContent;
    btn.disabled = true;
    btn.textContent = '下发中...';
    try {
      const d = await C.api('/api/fleet/batch/network', 'POST', {
        ips: batchNetTargetIPs,
        config: cfg,
        targets: isStatic ? targets : {}
      });
      if (!d.ok) {
        C.toast(d.error || '批量网络配置下发失败', true);
        return;
      }
      closeBatchNetworkModal();
      document.getElementById('flJobCard').classList.remove('hidden');
      C.toast('批量改网络任务已启动（串行执行）');
      trackStartedJob(d);
      fetchState();
    } catch (e) {
      C.toast(e.message || '批量网络配置下发失败', true);
    } finally {
      btn.textContent = oldText;
      syncBatchNetworkFields();
    }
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

    // Always start from a clean form: only pool 1 is prefilled from the first
    // selected miner; backup pools 2/3 (URL, worker, password) stay empty.
    document.getElementById('flPool1Url').value = '';
    document.getElementById('flPool1User').value = '';
    document.getElementById('flPool1Pass').value = 'x';
    for (let i = 2; i <= 3; i++) {
      document.getElementById(`flPool${i}Url`).value = '';
      document.getElementById(`flPool${i}User`).value = '';
      document.getElementById(`flPool${i}Pass`).value = '';
    }
    document.getElementById('flPoolPreviewBox').textContent = '填写矿池后点击「刷新预览」核对每台矿机最终矿工名';
    const first = (fleetState && fleetState.miners || []).find(m => m.ip === ips[0]);
    if (first && first.pools && first.pools.length) {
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
    if (!window.confirm(`确认向 ${poolModalTargetIPs.length} 台矿机批量下发新矿池配置？\n矿池 2/3 留空会清空矿机原有的备用池；矿机应用后通常会短暂重连。`)) return;
    try {
      const d = await C.api('/api/fleet/batch/pools', 'POST', { ips: poolModalTargetIPs, targets });
      if (!d.ok) return C.toast(d.error || '下发失败', true);
      document.getElementById('flPoolModal').classList.add('hidden');
      document.getElementById('flJobCard').classList.remove('hidden');
      C.toast('批量改矿池任务已启动');
      trackStartedJob(d);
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
      trackStartedJob(d);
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
    const brandDefs = { antminer: null, whatsminer: null, avalon: null, iceriver: null, auradine: null };
    const overrides = [];
    (cfg.credentials || []).forEach(c => {
      const b = String(c.brand || '').toLowerCase();
      if ((b === 'antminer' || b === 'whatsminer' || b === 'avalon' || b === 'iceriver' || b === 'auradine') && !c.model && !c.cidr && !brandDefs[b]) {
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
    fillDef('flDefAvUser', 'flDefAvPass', brandDefs.avalon, 'root', '出厂常见 root 或空密码');
    fillDef('flDefIrUser', 'flDefIrPass', brandDefs.iceriver, 'admin', '出厂默认 12345678 (留空用默认)');
    fillDef('flDefAuUser', 'flDefAuPass', brandDefs.auradine, 'admin', '出厂默认 admin (留空用默认)');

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
        <option value="iceriver"${c.brand === 'iceriver' ? ' selected' : ''}>冰河</option>
        <option value="auradine"${c.brand === 'auradine' ? ' selected' : ''}>Auradine</option>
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
    collectBrandDef('iceriver', 'flDefIrUser', 'flDefIrPass', '12345678');
    collectBrandDef('auradine', 'flDefAuUser', 'flDefAuPass', 'admin');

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

  function minerIPSortRank(m) {
    const alerts = (m && Array.isArray(m.alerts)) ? m.alerts : [];
    const ghs = Number(m && m.hashrate_ghs);
    const rt = Number(m && m.hashrate_rt);
    const zeroHash = alerts.includes('zero_hash') ||
      ((!Number.isFinite(ghs) || ghs <= 0.001) && (!Number.isFinite(rt) || rt <= 0.001));
    if (zeroHash) return 0;
    if (alerts.includes('high_temp')) return 1;
    if (mismatchPinOn && m && m.worker_ip_mismatch) return 2;
    return mismatchPinOn ? 3 : 2;
  }

  function syncMismatchPinUI() {
    const btn = document.getElementById('flMismatchPinBtn');
    if (btn) {
      btn.setAttribute('aria-pressed', mismatchPinOn ? 'true' : 'false');
      btn.textContent = mismatchPinOn ? '后缀≠IP：置顶中' : '后缀≠IP：不使用';
    }
    const chk = document.getElementById('flMismatchPinChk');
    if (chk) chk.checked = mismatchPinOn;
    const opt = document.querySelector('#flStatusFilter option[value="ip_mismatch"]');
    if (opt) {
      opt.hidden = !mismatchPinOn;
      opt.disabled = !mismatchPinOn;
    }
  }

  function setMismatchPin(on) {
    mismatchPinOn = !!on;
    try { localStorage.setItem(FLEET_MISMATCH_PIN_STORAGE, mismatchPinOn ? '1' : '0'); } catch (e) {}
    if (!mismatchPinOn && filterStatus === 'ip_mismatch') {
      filterStatus = 'all';
      const sel = document.getElementById('flStatusFilter');
      if (sel) sel.value = 'all';
    }
    syncMismatchPinUI();
    syncQuickButtons();
    renderTable();
  }

  function compareMinersByIP(a, b, dir) {
    const rankCmp = minerIPSortRank(a) - minerIPSortRank(b);
    if (rankCmp !== 0) return rankCmp;
    const na = C.parseIPv4Num(a.ip), nb = C.parseIPv4Num(b.ip);
    const ipCmp = (na !== null && nb !== null) ? (na - nb) : String(a.ip || '').localeCompare(String(b.ip || ''));
    return dir === 'desc' ? -ipCmp : ipCmp;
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
      if (filterStatus === 'ip_mismatch' && (!mismatchPinOn || !m.worker_ip_mismatch)) return false;
      if (filterQuery) {
        const pool0 = (m.pools && m.pools[0]) || {};
        const net = m.network || {};
        const appliedNet = (m.network_applied && m.network_applied.config) || {};
        const hay = `${m.ip} ${m.model || ''} ${m.brand || ''} ${m.tag || ''} ${m.mac || ''} ${m.worker_suffix || ''} ${pool0.url || ''} ${pool0.user || ''} ${net.ip || ''} ${net.gateway || ''} ${net.hostname || ''} ${(net.dns || []).join(' ')} ${appliedNet.ip || ''} ${appliedNet.gateway || ''} ${appliedNet.hostname || ''} ${(appliedNet.dns || []).join(' ')}`.toLowerCase();
        if (!hay.includes(filterQuery)) return false;
      }
      return true;
    });

    out.sort((a, b) => {
      if (sortField === 'ip') {
        return compareMinersByIP(a, b, sortDir);
      }
      let cmp = 0;
      if (sortField === 'model') {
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

  function cancelActiveJob() {
    C.api('/api/fleet/job/cancel', 'POST', {}).then(() => {
      C.toast('已发送取消指令，等待当前目标结束…');
    }).catch(e => C.toast(e.message || '取消失败', true));
  }

  function jobResultSummary(job) {
    const total = Number(job.total || 0);
    const done = Number(job.done || 0);
    const ok = Number(job.succeeded || 0);
    const failed = Number(job.failed || 0);
    if (job.cancelled) {
      return `任务已取消：成功 ${ok} 台 · 失败 ${failed} 台 · 未完成 ${Math.max(0, total - done)} 台`;
    }
    if (failed > 0 && ok > 0) return `部分成功：成功 ${ok} 台 · 失败 ${failed} 台（共 ${total} 台）`;
    if (failed > 0 && ok === 0) return `执行失败：共 ${failed} 台失败（目标 ${total} 台）`;
    if (done < total) return `任务已结束：完成 ${done}/${total} 台 · 成功 ${ok} 台 · 失败 ${failed} 台`;
    return total > 0 ? `全部成功：${ok}/${total} 台执行成功` : '任务已完成';
  }

  function openJobModal() {
    const modal = document.getElementById('flJobModal');
    if (!modal) return;
    jobModalMinimized = false;
    modal.classList.remove('hidden');
  }
  function minimizeJobModal() {
    jobModalMinimized = true;
    const modal = document.getElementById('flJobModal');
    if (modal) modal.classList.add('hidden');
  }
  function closeJobResultModal() {
    jobModalMinimized = true;
    jobModalFinishedNotified = true;
    const modal = document.getElementById('flJobModal');
    if (modal) modal.classList.add('hidden');
  }
  function dismissJobModal() {
    const job = fleetState && fleetState.active_job;
    if (job && job.running) minimizeJobModal();
    else closeJobResultModal();
  }

  function trackStartedJob(resp) {
    const job = resp && resp.job;
    if (!job || !job.id) return;
    syncJobModal(job, true);
  }

  function syncJobModal(job, fromStart) {
    const modal = document.getElementById('flJobModal');
    if (!modal || !job) return;
    if (jobModalJobID !== job.id) {
      jobModalJobID = job.id;
      jobModalMinimized = false;
      jobModalObservedRunning = !!(job.running || fromStart);
      jobModalFinishedNotified = false;
      if (job.running || fromStart) openJobModal();
    }
    if (job.running) {
      jobModalObservedRunning = true;
    } else if (jobModalObservedRunning && !jobModalFinishedNotified) {
      jobModalFinishedNotified = true;
      openJobModal();
      C.toast(`${job.summary || '批量任务'}：${jobResultSummary(job)}`);
    }
    renderJobModal(job);
  }

  function renderJobModal(job) {
    const modal = document.getElementById('flJobModal');
    if (!modal || !job) return;
    const total = Number(job.total || 0);
    const done = Number(job.done || 0);
    const ok = Number(job.succeeded || 0);
    const failed = Number(job.failed || 0);
    const pct = total > 0 ? Math.min(100, Math.round(done * 100 / total)) : (job.running ? 0 : 100);
    const badge = document.getElementById('flJobModalBadge');
    let stateLabel = '执行中';
    let badgeBg = 'var(--fl-accent-soft)';
    let badgeColor = 'var(--fl-accent)';
    if (job.running) {
      if (job.cancelled) {
        stateLabel = '正在取消…';
        badgeBg = 'var(--fl-warn-soft)';
        badgeColor = 'var(--fl-warn)';
      }
    } else if (job.cancelled) {
      stateLabel = '已取消';
      badgeBg = 'var(--fl-warn-soft)';
      badgeColor = 'var(--fl-warn)';
    } else if (failed === 0) {
      stateLabel = '全部成功';
      badgeBg = 'var(--fl-ok-soft)';
      badgeColor = 'var(--fl-ok)';
    } else if (ok > 0) {
      stateLabel = '部分成功';
      badgeBg = 'var(--fl-warn-soft)';
      badgeColor = 'var(--fl-warn)';
    } else {
      stateLabel = '执行失败';
      badgeBg = 'var(--fl-err-soft)';
      badgeColor = 'var(--fl-err)';
    }
    badge.textContent = stateLabel;
    badge.style.background = badgeBg;
    badge.style.color = badgeColor;

    document.getElementById('flJobModalTitle').textContent = job.summary || '批量任务';
    const metaParts = [`任务 ${job.id || '-'}`, `开始 ${C.fmtClock(job.started_at_ts)}`];
    if (job.ended_at_ts) metaParts.push(`结束 ${C.fmtClock(job.ended_at_ts)}`);
    document.getElementById('flJobModalSub').textContent = metaParts.join(' · ');
    document.getElementById('flJobModalCounts').textContent = `${done}/${total} · 成功 ${ok} · 失败 ${failed}`;
    const shownPct = job.running ? pct : (job.cancelled ? pct : 100);
    document.getElementById('flJobModalPct').textContent = `${shownPct}%`;
    const bar = document.getElementById('flJobModalBar');
    bar.style.width = shownPct + '%';
    bar.style.background = job.running ? 'var(--fl-accent-solid)' : (failed > 0 ? 'var(--fl-err)' : 'var(--fl-ok)');

    const resultEl = document.getElementById('flJobModalResult');
    if (job.running) {
      if (job.cancelled) {
        resultEl.classList.remove('hidden');
        resultEl.textContent = '正在取消任务，等待当前目标结束…';
        resultEl.style.background = 'var(--fl-warn-soft)';
        resultEl.style.color = 'var(--fl-warn)';
      } else {
        resultEl.classList.add('hidden');
        resultEl.textContent = '';
      }
    } else {
      resultEl.classList.remove('hidden');
      resultEl.textContent = jobResultSummary(job);
      if (job.cancelled) {
        resultEl.style.background = 'var(--fl-warn-soft)';
        resultEl.style.color = 'var(--fl-warn)';
      } else if (failed > 0 && ok > 0) {
        resultEl.style.background = 'var(--fl-warn-soft)';
        resultEl.style.color = 'var(--fl-warn)';
      } else if (failed > 0) {
        resultEl.style.background = 'var(--fl-err-soft)';
        resultEl.style.color = 'var(--fl-err)';
      } else {
        resultEl.style.background = 'var(--fl-ok-soft)';
        resultEl.style.color = 'var(--fl-ok)';
      }
    }

    const tbody = document.getElementById('flJobModalItems');
    const items = Array.isArray(job.items) ? job.items : [];
    if (!items.length) {
      tbody.innerHTML = '<tr><td colspan="5" style="text-align:center;color:var(--fl-muted);padding:18px">暂无目标明细</td></tr>';
    } else {
      tbody.innerHTML = items.map(it => {
        const st = it.status || 'pending';
        const col = st === 'ok' ? 'var(--fl-ok)' : (st === 'failed' ? 'var(--fl-err)' : (st === 'running' ? 'var(--fl-accent)' : 'var(--fl-muted)'));
        const bg = st === 'ok' ? 'var(--fl-ok-soft)' : (st === 'failed' ? 'var(--fl-err-soft)' : (st === 'running' ? 'var(--fl-accent-soft)' : 'var(--fl-surface-2)'));
        const lbl = st === 'ok' ? '成功' : (st === 'failed' ? '失败' : (st === 'running' ? '执行中' : (st === 'skipped' ? '跳过' : '等待')));
        return `<tr>
          <td class="fl-num">${C.esc(it.ip)}</td>
          <td>${C.esc(it.model || '-')}</td>
          <td><span class="fl-status-pill" style="background:${bg};color:${col}">${C.esc(lbl)}</span></td>
          <td>${C.esc(it.message || '-')}</td>
          <td class="fl-num">${C.fmtClock(it.finished_ts)}</td>
        </tr>`;
      }).join('');
    }

    const canCancel = !!job.running && !job.cancelled;
    document.getElementById('flJobModalCancelBtn').classList.toggle('hidden', !canCancel);
    document.getElementById('flJobModalBgBtn').classList.toggle('hidden', !job.running);
    document.getElementById('flJobModalOkBtn').classList.toggle('hidden', !!job.running);
    document.getElementById('flJobModalHint').textContent = job.running
      ? '关闭弹窗不会中断任务，任务继续在后台执行；结束后会再次弹窗提示结果。'
      : '任务已结束，逐台结果以站点实际上报为准；关闭弹窗后可在页面上方状态卡片重新查看。';
  }

  function renderAll() {
    if (!fleetState) return;
    const sum = fleetState.summary || {};
    const total = Number(sum.total || 0);
    const onlineLike = Number(sum.online || 0) + Number(sum.warn || 0) + Number(sum.error || 0);
    const navBadge = document.getElementById('fleetNavCount');
    if (navBadge) navBadge.textContent = String(total);
    const bottomFleetBadge = document.getElementById('cliBottomFleetCount');
    if (bottomFleetBadge) {
      bottomFleetBadge.textContent = String(total);
      bottomFleetBadge.classList.toggle('hidden', !(total > 0));
    }
    const subMinersChip = document.getElementById('asicSubMinersChip');
    if (subMinersChip) {
      subMinersChip.innerHTML = `<span class="sub-desk">${total} 台 · ${onlineLike} 在线</span><span class="sub-mob">${total}</span>`;
    }
    if (!mounted) return;

    const attentionCount = (fleetState.miners || []).filter(m => m.status !== 'online').length;
    const attentionEl = document.getElementById('flAttentionCount');
    if (attentionEl) attentionEl.textContent = String(attentionCount);
    const attentionShortEl = document.getElementById('flAttentionShort');
    if (attentionShortEl) attentionShortEl.textContent = String(attentionCount);
    const attentionMobileEl = document.getElementById('flAttentionMobileCount');
    if (attentionMobileEl) attentionMobileEl.textContent = String(attentionCount);
    const panelCountEl = document.getElementById('flPanelCount');
    if (panelCountEl) panelCountEl.textContent = String(total);
    const rateNum = total > 0 ? ((onlineLike * 100) / total) : 0;
    const rate = total > 0 ? rateNum.toFixed(1) + '%' : '0%';
    const rateShort = total > 0 ? Math.round(rateNum) + '%' : '0%';
    document.getElementById('flTotal').textContent = String(total);
    document.getElementById('flOnline').textContent = String(onlineLike);
    document.getElementById('flOnlineRate').textContent = rate;
    const rateSubEl = document.getElementById('flOnlineRateSub');
    if (rateSubEl) rateSubEl.textContent = rate;
    const onlineMobEl = document.getElementById('flOnlineMobileSub');
    if (onlineMobEl) onlineMobEl.textContent = `在线 ${onlineLike} 台 · 在线率 ${rateShort}`;
    const barOk = document.getElementById('flBarOk');
    const barWarn = document.getElementById('flBarWarn');
    const barErr = document.getElementById('flBarErr');
    if (barOk) barOk.style.width = total > 0 ? ((sum.online || 0) * 100 / total) + '%' : '0%';
    if (barWarn) barWarn.style.width = total > 0 ? ((sum.warn || 0) * 100 / total) + '%' : '0%';
    if (barErr) barErr.style.width = total > 0 ? ((sum.error || 0) * 100 / total) + '%' : '0%';

    const h = formatTotalTHS(sum.total_hash_ths || 0);
    const hAvg = formatTotalTHS(sum.total_avg_hash_ths || sum.total_hash_ths || 0);
    document.getElementById('flHashVal').textContent = h.val;
    document.getElementById('flHashUnit').textContent = h.unit;
    const hUnitTop = document.getElementById('flHashUnitTop');
    if (hUnitTop) hUnitTop.textContent = h.unit;
    document.getElementById('flHashSub').textContent = `· 平均 ${hAvg.val} ${hAvg.unit}`;
    const hMob = document.getElementById('flHashMobileSub');
    if (hMob) hMob.textContent = `均算力 ${hAvg.val} ${hAvg.unit}`;

    const pw = formatPower(sum.total_power_w || 0);
    document.getElementById('flPowerVal').textContent = pw.val;
    document.getElementById('flPowerUnit').textContent = pw.unit;
    const pUnitTop = document.getElementById('flPowerUnitTop');
    if (pUnitTop) pUnitTop.textContent = pw.unit;
    const eff = (sum.total_power_w > 0 && sum.total_hash_ths > 0) ? (sum.total_power_w / sum.total_hash_ths).toFixed(1) + ' J/T' : '- J/T';
    document.getElementById('flEfficiency').textContent = eff;
    const effMob = document.getElementById('flEffMobileSub');
    if (effMob) effMob.textContent = `平均能效 ${eff}`;
    const hydro = Number(sum.hydro_count || 0), air = Number(sum.air_count || 0);
    document.getElementById('flCoolingSub').textContent = hydro > 0 && air > 0
      ? `水冷 ${hydro} 台 · 风冷 ${air} 台`
      : (hydro > 0 ? `水冷 ${hydro} 台` : `风冷 ${air} 台`);

    const highTempCnt = Number(sum.high_temp_count || 0);
    const zeroHashCnt = Number(sum.zero_hash_count || 0);
    const offlineCnt = Number(sum.offline || 0);
    document.getElementById('flHighTemp').textContent = String(highTempCnt);
    document.getElementById('flZeroHash').textContent = String(zeroHashCnt);
    const chainEl = document.getElementById('flChainFault');
    if (chainEl) chainEl.textContent = String(sum.chain_fault_count || 0);
    document.getElementById('flOffline').textContent = String(offlineCnt);
    const alertMob = document.getElementById('flAlertMobileSub');
    if (alertMob) alertMob.textContent = `零算力 ${zeroHashCnt} · 高温 ${highTempCnt}`;
    const lastUpd = document.getElementById('flLastUpdated');
    if (lastUpd && lastUpdatedTs) lastUpd.textContent = C.fmtClock(lastUpdatedTs);
    const mismatchOption = document.querySelector('#flStatusFilter option[value="ip_mismatch"]');
    if (mismatchOption) mismatchOption.textContent = `仅 IP/后缀不一致 (${sum.worker_ip_mismatch_count || 0})`;
    syncMismatchPinUI();

    const byBrand = sum.by_brand || {};
    document.getElementById('flCntAll').textContent = String(total);
    document.getElementById('flCntAnt').textContent = String(byBrand.antminer || 0);
    document.getElementById('flCntWm').textContent = String(byBrand.whatsminer || 0);
    document.getElementById('flCntAv').textContent = String(byBrand.avalon || 0);
    document.getElementById('flCntJas').textContent = String(byBrand.jasminer || 0);
    document.getElementById('flCntGold').textContent = String(byBrand.goldshell || 0);
    document.getElementById('flCntIpollo').textContent = String(byBrand.ipollo || 0);
    document.getElementById('flCntIr').textContent = String(byBrand.iceriver || 0);
    document.getElementById('flCntBitdeer').textContent = String(byBrand.bitdeer || 0);
    document.getElementById('flCntAuradine').textContent = String(byBrand.auradine || 0);
    document.getElementById('flCntGen').textContent = String(byBrand.generic || 0);
    document.querySelectorAll('#flBrandMore option[data-count-id]').forEach(opt => {
      const c = document.getElementById(opt.dataset.countId);
      if (c) opt.textContent = `${opt.dataset.label} ${c.textContent}`;
    });
    const mobBrandCounts = {
      all: total, antminer: byBrand.antminer || 0, whatsminer: byBrand.whatsminer || 0,
      avalon: byBrand.avalon || 0, iceriver: byBrand.iceriver || 0, jasminer: byBrand.jasminer || 0,
      goldshell: byBrand.goldshell || 0, ipollo: byBrand.ipollo || 0, bitdeer: byBrand.bitdeer || 0,
      auradine: byBrand.auradine || 0, generic: byBrand.generic || 0
    };
    const mobBrandLabels = {
      all: '全部型号', antminer: '蚂蚁', whatsminer: '神马', avalon: '阿瓦隆', iceriver: '冰河',
      jasminer: '茉莉', goldshell: '金贝', ipollo: 'iPollo', bitdeer: 'Bitdeer', auradine: 'Auradine', generic: '通用'
    };
    const mobBrandSel = document.getElementById('flMobileBrandSelect');
    if (mobBrandSel) {
      Array.from(mobBrandSel.options).forEach(opt => {
        const v = opt.value;
        if (mobBrandLabels[v]) opt.textContent = `${mobBrandLabels[v]} (${Number(mobBrandCounts[v] || 0)})`;
      });
    }
    syncBrandTabs();

    // Scan status
    const sc = fleetState.scan || {};
    document.getElementById('flScanBtn').classList.toggle('hidden', !!sc.running);
    document.getElementById('flStopScanBtn').classList.toggle('hidden', !sc.running);
    const scanInfo = document.getElementById('flScanInfo');
    const scanShort = document.getElementById('flScanShort');
    if (sc.running) {
      const pct = sc.total_ips > 0 ? Math.round((sc.scanned_ips * 100) / sc.total_ips) : 0;
      scanInfo.textContent = `扫描中 ${sc.scanned_ips}/${sc.total_ips} (${pct}%) · 已发现 ${sc.found_count} 台`;
      if (scanShort) scanShort.textContent = `扫描 ${pct}%`;
    } else if (sc.ended_at_ts) {
      scanInfo.textContent = `上次扫描 ${C.fmtClock(sc.ended_at_ts)} · 扫 ${sc.total_ips} IP 发现 ${sc.found_count} 台`;
      if (scanShort) scanShort.textContent = C.fmtClock(sc.ended_at_ts);
    } else if (fleetConfig && fleetConfig.subnets && fleetConfig.subnets.length) {
      scanInfo.textContent = `网段: ${fleetConfig.subnets.join(', ')}`;
      if (scanShort) scanShort.textContent = '就绪';
    } else {
      scanInfo.textContent = '点击「扫描网段」自动探测本机局域网';
      if (scanShort) scanShort.textContent = '待配置';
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
      if (job.running && job.cancelled) {
        stBadge.textContent = '正在取消…';
        stBadge.style.background = 'var(--fl-warn-soft)';
        stBadge.style.color = 'var(--fl-warn)';
      } else {
        stBadge.textContent = job.running ? '执行中' : (job.cancelled ? '已取消' : (job.failed > 0 ? '已完成(含失败)' : '已完成'));
        stBadge.style.background = job.running ? 'var(--fl-accent-soft)' : (job.failed > 0 || job.cancelled ? 'var(--fl-warn-soft)' : 'var(--fl-ok-soft)');
        stBadge.style.color = job.running ? 'var(--fl-accent)' : (job.failed > 0 || job.cancelled ? 'var(--fl-warn)' : 'var(--fl-ok)');
      }
      document.getElementById('flJobViewBtn').textContent = job.running ? '查看进度' : '查看结果';
      document.getElementById('flJobCancelBtn').classList.toggle('hidden', !job.running || !!job.cancelled);

      document.getElementById('flJobItemsTbody').innerHTML = (job.items || []).map(it => {
        const col = it.status === 'ok' ? 'var(--fl-ok)' : (it.status === 'failed' ? 'var(--fl-err)' : 'var(--fl-accent)');
        const bg = it.status === 'ok' ? 'var(--fl-ok-soft)' : (it.status === 'failed' ? 'var(--fl-err-soft)' : 'var(--fl-accent-soft)');
        const lbl = it.status === 'ok' ? '成功' : (it.status === 'failed' ? '失败' : (it.status === 'running' ? '执行中' : (it.status === 'skipped' ? '跳过' : '等待')));
        return `<tr>
          <td class="fl-num">${C.esc(it.ip)}</td>
          <td>${C.esc(it.model || '-')}</td>
          <td><span class="fl-status-pill" style="background:${bg};color:${col}">${C.esc(lbl)}</span></td>
          <td>${C.esc(it.message || '-')}</td>
          <td class="fl-num">${C.fmtClock(it.finished_ts)}</td>
        </tr>`;
      }).join('');
      syncJobModal(job, false);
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
    if (faultPopoverIP && !existingSet.has(faultPopoverIP)) hideFaultPopover();

    document.getElementById('flSelCount').textContent = String(selectedIPs.size);
    const selBarEl = document.getElementById('flSelBarCount');
    if (selBarEl) selBarEl.textContent = String(selectedIPs.size);
    const zeroBtnCnt = document.getElementById('flZeroBtnCount');
    const zeroRowCount = rows.filter(m => minerIPSortRank(m) === 0).length;
    if (zeroBtnCnt) zeroBtnCnt.textContent = String(zeroRowCount);
    document.getElementById('flBatchDock').classList.toggle('hidden', selectedIPs.size === 0);
    document.getElementById('flCheckAll').checked = rows.length > 0 && rows.every(m => selectedIPs.has(m.ip));
    document.getElementById('flTableMeta').textContent = `显示 ${rows.length} / ${totalAll} 台矿机 · 勾选任意行弹出批量操作栏 · 点击行查看右侧详情与诊断`;

    const colCount = visibleColumnKeys.size + 2;
    applyFleetColumnVisibility();
    const tb = document.getElementById('flMinerTbody');
    const mobileWrap = document.getElementById('flMobileCards');
    if (!rows.length) {
      tb.innerHTML = `<tr><td colspan="${colCount}" style="text-align:center;color:var(--fl-muted);padding:38px">暂无符合条件的矿机，点击上方「扫描网段」自动发现局域网内的蚂蚁 / 神马 / 阿瓦隆矿机。</td></tr>`;
      if (mobileWrap) mobileWrap.innerHTML = `<div style="text-align:center;color:var(--fl-muted);padding:24px 10px;font-size:12px">暂无符合条件的矿机，点击上方「扫描网段」自动发现局域网矿机。</div>`;
      return;
    }

    const rankCounts = [0, 0, 0, 0];
    rows.forEach(m => { rankCounts[minerIPSortRank(m)]++; });
    const rankMeta = mismatchPinOn ? [
      { cls: 'zero', mobCls: 'zero', name: '0 算力', hint: '置顶高亮' },
      { cls: 'hot', mobCls: 'warn', name: '异常 / 告警', hint: '优先处理' },
      { cls: 'mismatch', mobCls: 'mismatch', name: 'IP 与矿工后缀不一致', hint: '建议核对主矿工名后缀' },
      { cls: 'normal', mobCls: 'ok', name: '运行正常', hint: '' }
    ] : [
      { cls: 'zero', mobCls: 'zero', name: '0 算力', hint: '置顶高亮' },
      { cls: 'hot', mobCls: 'warn', name: '异常 / 告警', hint: '优先处理' },
      { cls: 'normal', mobCls: 'ok', name: '运行正常', hint: '' }
    ];
    const ipGroupKey = r => (mismatchPinOn ? ['zero', 'warn', 'mismatch', 'normal'][r] : ['zero', 'warn', 'normal'][r]) || 'normal';
    let lastRank = -1;
    let lastMobRank = -1;
    const mobParts = [];
    tb.innerHTML = rows.map(m => {
      const isSel = selectedIPs.has(m.ip);
      const rank = minerIPSortRank(m);
      const groupKey = ipGroupKey(rank);
      const collapsed = sortField === 'ip' && collapsedIPGroups.has(groupKey);
      let groupHTML = '';
      if (sortField === 'ip' && rank !== lastRank) {
        lastRank = rank;
        const gm = rankMeta[rank];
        groupHTML = `<tr class="fl-group-row ${gm.cls}" data-fl-group="${groupKey}" title="点击折叠/展开"><td colspan="${colCount}"><div class="fl-group-line"><span class="fl-group-dot"></span><span class="fl-group-name">${collapsed ? '▸' : '▾'} ${gm.name}</span><span class="fl-group-count">${rankCounts[rank]} 台${gm.hint ? ' · ' + gm.hint : ''}</span></div></td></tr>`;
      }
      const rowCls = [isSel ? 'fl-sel' : '', rank === 0 ? 'fl-row-zero' : (rank === 1 ? 'fl-row-hot' : (rank === 2 && mismatchPinOn ? 'fl-row-mismatch' : ''))].filter(Boolean).join(' ');
      const pool0 = (m.pools && m.pools[0]) || {};
      const safeIP = C.esc(m.ip);
      const hasFault = minerHasFaultInfo(m);
      const statusHTML = statusChipHTML(m);
      const statusCell = hasFault ? `<span class="fl-fault-trigger" data-fault-ip="${safeIP}">${statusHTML}</span>` : statusHTML;
      const hashOpts = { faultTriggerIP: (hasFault && rank === 0) ? m.ip : '' };
      const pwrMode = C.esc(POWER_LABELS[m.power_mode] || m.power_mode || '-');
      const blinkDot = m.blink_on ? ' <span class="fl-brand-pill" style="margin:0 0 0 4px;background:var(--fl-warn-soft);color:var(--fl-warn)">灯</span>' : '';
      const net = m.network || {};
      const netCaps = ((fleetState && fleetState.network_capabilities) || {})[m.brand] || {};
      const canNet = !!(netCaps.static_ip || netCaps.dhcp);
      let netBadge = '';
      if (net.mode === 'static') {
        netBadge = '<span class="fl-tag-pill" style="background:var(--fl-ok-soft);color:var(--fl-ok)" title="当前由矿机报告为静态 IP">静态IP</span>';
      } else if (net.mode === 'dhcp') {
        netBadge = '<span class="fl-tag-pill" style="background:var(--fl-accent-soft);color:var(--fl-accent)" title="当前由矿机报告为 DHCP 自动获取">DHCP</span>';
      } else {
        const title = netCaps.read === false ? '该品牌固件不支持回读分配方式' : '本次未读取到分配方式';
        netBadge = `<span class="fl-tag-pill" style="background:var(--fl-surface-2);color:var(--fl-muted)" title="${title}">IP未知</span>`;
      }
      const suffixBadge = (mismatchPinOn && m.worker_ip_mismatch)
        ? `<span class="fl-tag-pill fl-mismatch-badge" title="${C.esc('主矿池矿工名后缀 ' + (m.worker_suffix || '-') + ' 与本机 IP 尾段不一致')}">后缀≠IP</span>`
        : '';

      const useProxy = !fleetConfig || fleetConfig.auto_login_proxy !== false;
      const webHref = useProxy ? C.apiURL('/api/fleet/webproxy/' + encodeURIComponent(m.ip) + '/?aero_proxy=1') : ('http://' + m.ip + '/');
      const webTip = useProxy ? '本机代理免密打开矿机后台（点击行右侧详情可切换原始直连）' : '直连打开矿机原厂后台';
      const directBackendHref = 'http://' + m.ip + '/';
      const pwrHTML = m.power_watts > 0
        ? (m.power_estimated
            ? `<span title="原厂固件未上报实测功率，按型号标称能效估算">~${m.power_watts} W</span><span class="fl-tag-pill" style="margin-left:3px;padding:0 4px;font-size:10px">估</span>`
            : `<span>${m.power_watts} W</span>`)
        : '-';
      const qaButtonsHTML = `
          <div class="fl-act-row fl-qa-row">
            <button type="button" class="fl-qa restart fl-act-reboot" data-ip="${safeIP}" title="重启矿机">重启</button>
            <button type="button" class="fl-qa locate fl-act-blink${m.blink_on ? ' is-on' : ''}" data-ip="${safeIP}" data-on="${m.blink_on ? '1' : '0'}" title="${m.blink_on ? '关闭点灯' : '开启定位点灯'}">定位</button>
            <button type="button" class="fl-qa pool fl-act-pool" data-ip="${safeIP}" title="修改矿池">矿池</button>
            <button type="button" class="fl-qa ip fl-act-net" data-ip="${safeIP}"${canNet ? '' : ' disabled'} title="${canNet ? '设置 IP / DNS / 网关' : '该品牌暂不支持远程网络配置'}">IP</button>
            <button type="button" class="fl-qa more fl-act-more" data-ip="${safeIP}" title="更多信息" aria-label="更多信息"><span class="fl-qa-more-dots">⋯</span><span class="fl-qa-more-label">详情</span></button>
          </div>`;

      if (mobileWrap) {
        if (sortField === 'ip' && rank !== lastMobRank) {
          lastMobRank = rank;
          const gm = rankMeta[rank];
          mobParts.push(`<div class="fl-m-group-label ${gm.mobCls}" data-fl-group="${groupKey}" title="点击折叠/展开">${collapsed ? '▸' : '▾'} ${gm.name}<span>${rankCounts[rank]} 台${gm.hint ? ' · ' + gm.hint : ''}</span></div>`);
        }
        if (!collapsed) {
        const mCardCls = ['fl-m-card', isSel ? 'fl-sel' : '', rank === 0 ? 'zero' : (rank === 1 ? 'warn' : (rank === 2 && mismatchPinOn ? 'mismatch' : ''))].filter(Boolean).join(' ');
        const rtVal = Number(m.hashrate_rt || 0).toFixed(2) + ' ' + C.esc(m.hash_unit || 'TH/s');
        const hashCls = rank === 0 ? 'red' : (rank === 1 ? 'amber' : '');
        const tAvg = Number(m.temp_chip_avg || 0);
        const tMax = Number(m.temp_chip_max || 0);
        const tempStr = tAvg > 0 ? `${tAvg.toFixed(0)}° / ${tMax.toFixed(0)}°` : (tMax > 0 ? `${tMax.toFixed(0)}°` : '—');
        const pwrStr = m.power_watts > 0 ? `${m.power_estimated ? '~' : ''}${m.power_watts} W` : '—';
        const isOffline = m.status === 'offline';
        const lastSeenTs = m.updated_at_ts || m.last_seen_at_ts || 0;
        const lastSeenStr = lastSeenTs > 0 ? C.fmtClock(lastSeenTs) : '—';
        const stat3 = isOffline ? `<span class="fl-m-stat"><span class="fl-m-stat-k">最后在线</span><b>${C.esc(lastSeenStr)}</b></span>` : `<span class="fl-m-stat"><span class="fl-m-stat-k">功耗</span><b>${pwrStr}</b></span>`;
        mobParts.push(`<div class="${mCardCls}" data-ip="${safeIP}">
          <div class="fl-m-top">
            <div>
              <div class="fl-m-title" onclick="event.stopPropagation()">
                <input type="checkbox" class="fl-row-chk" data-ip="${safeIP}" style="width:auto;cursor:pointer"${isSel ? ' checked' : ''} />
                <a href="${C.esc(webHref)}" target="_blank" rel="noopener" class="fl-num" style="color:var(--fl-accent);font-weight:700;text-decoration:none">${safeIP}</a>${netBadge}${suffixBadge}${blinkDot}
              </div>
              <div class="fl-m-meta">${brandBadgeHTML(m.brand)}<span>${C.esc(m.model || '-')}</span>${m.tag ? `<span>· 机位 ${C.esc(m.tag)}</span>` : ''}</div>
            </div>
            <div>${statusCell}</div>
          </div>
          <div class="fl-m-stats">
            <span class="fl-m-stat"><span class="fl-m-stat-k">实时算力</span><b class="${hashCls}">${rtVal}</b></span>
            <span class="fl-m-stat"><span class="fl-m-stat-k">温度</span><b>${tempStr}</b></span>
            ${stat3}
          </div>
          ${hasFault ? `<div class="fl-m-fault">${faultBriefHintHTML(m)}</div>` : ''}
          <div class="fl-m-qa-wrap" onclick="event.stopPropagation()">${qaButtonsHTML}</div>
        </div>`);
        }
      }
      if (collapsed) return groupHTML;

      return groupHTML + `<tr class="${rowCls}" data-ip="${safeIP}">
        <td style="padding-left:14px" onclick="event.stopPropagation()">
          <input type="checkbox" class="fl-row-chk" data-ip="${safeIP}" style="width:auto;cursor:pointer"${isSel ? ' checked' : ''} />
        </td>
        <td data-fl-col="ip">
          <a href="${C.esc(webHref)}" target="_blank" rel="noopener" onclick="event.stopPropagation()" class="fl-num" style="color:var(--fl-accent);font-weight:650;text-decoration:none" title="${C.esc(webTip)}">${safeIP}</a>${netBadge}${suffixBadge}${blinkDot}${m.tag ? `<span class="fl-tag-pill">${C.esc(m.tag)}</span>` : ''}
        </td>
        <td data-fl-col="model"><a href="${C.esc(directBackendHref)}" target="_blank" rel="noopener" onclick="event.stopPropagation()" class="fl-model-link" title="${C.esc('直连矿机原厂后台 ' + directBackendHref)}"><span class="fl-model-cell">${brandBadgeHTML(m.brand)}<span class="fl-model-name">${C.esc(m.model || '-')}</span></span></a></td>
        <td data-fl-col="status"><div class="fl-status-cell">${statusCell}</div></td>
        <td class="fl-r" data-fl-col="hash">${hashCellHTML(m, hashOpts)}</td>
        <td class="fl-r fl-num" data-fl-col="avg_hash" style="color:var(--fl-text-2)">${Number(m.hashrate_avg || 0).toFixed(2)} ${C.esc(m.hash_unit || 'TH/s')}</td>
        <td class="fl-r fl-col-off" data-fl-col="rated">${ratedCellHTML(m)}</td>
        <td data-fl-col="chains">${chainDotsHTML(m)}</td>
        <td data-fl-col="temp">${tempCellHTML(m)}</td>
        <td class="fl-col-off" data-fl-col="cooling">${coolingCellHTML(m)}</td>
        <td class="fl-r fl-num" data-fl-col="power">
          ${pwrHTML}
          <span style="font-size:11px;color:var(--fl-muted);margin-left:4px">${pwrMode}</span>
        </td>
        <td class="fl-r fl-col-off" data-fl-col="efficiency">${efficiencyCellHTML(m)}</td>
        <td data-fl-col="pool_user"><span class="fl-num fl-trunc" title="${C.esc(pool0.user || '')}">${C.esc(pool0.user || '-')}</span></td>
        <td data-fl-col="pool_url"><span class="fl-num" style="color:var(--fl-text-2)" title="${C.esc(pool0.url || '')}">${C.esc(shortPoolURL(pool0.url) || '-')}</span></td>
        <td class="fl-r fl-col-off" data-fl-col="shares">${sharesCellHTML(m)}</td>
        <td class="fl-r fl-num" data-fl-col="uptime" style="color:var(--fl-text-2)">${m.uptime_sec > 0 ? C.fmtDur(m.uptime_sec) : '-'}</td>
        <td class="fl-col-off" data-fl-col="firmware"><span class="fl-trunc" style="max-width:140px" title="${C.esc(m.firmware || '')}">${C.esc(m.firmware || '-')}</span></td>
        <td class="fl-col-off" data-fl-col="mac"><span class="fl-num" style="color:var(--fl-text-2)">${C.esc(m.mac || '-')}</span></td>
        <td class="fl-col-off" data-fl-col="net_mode">${netModeCellHTML(m)}</td>
        <td class="fl-col-off" data-fl-col="worker_suffix"><span class="fl-num" style="color:var(--fl-text-2)">${C.esc(m.worker_suffix || '-')}</span></td>
        <td class="fl-r fl-col-off fl-num" data-fl-col="failures" style="${Number(m.consec_failures || 0) >= 2 ? 'color:var(--fl-err)' : 'color:var(--fl-text-2)'}">${Number(m.consec_failures || 0)}</td>
        <td class="fl-col-off" data-fl-col="first_seen"><span class="fl-num" style="color:var(--fl-text-2);white-space:nowrap">${m.first_seen_ts ? C.esc(C.fmtStamp(m.first_seen_ts)) : '-'}</span></td>
        <td class="fl-col-off" data-fl-col="last_error">${lastErrorCellHTML(m)}</td>
        <td class="fl-col-off" data-fl-col="updated_at"><span class="fl-num" style="color:var(--fl-text-2);white-space:nowrap">${m.updated_at_ts ? C.esc(C.fmtStamp(m.updated_at_ts)) : '-'}</span></td>
        <td class="fl-r" style="padding-right:14px" onclick="event.stopPropagation()">${qaButtonsHTML}</td>
      </tr>`;
    }).join('');
    if (mobileWrap) mobileWrap.innerHTML = mobParts.join('');

    applyFleetColumnVisibility();
    const bindRowScope = (scope) => {
      if (!scope) return;
      scope.querySelectorAll('tr[data-ip], .fl-m-card[data-ip]').forEach(el => {
        el.onclick = () => openDrawer(el.dataset.ip);
      });
      scope.querySelectorAll('.fl-row-chk').forEach(chk => {
        chk.onchange = () => {
          if (chk.checked) selectedIPs.add(chk.dataset.ip);
          else selectedIPs.delete(chk.dataset.ip);
          renderTable();
        };
      });
      scope.querySelectorAll('.fl-fault-trigger').forEach(el => {
        el.onmouseenter = () => showFaultPopover(el.dataset.faultIp, el);
        el.onmouseleave = scheduleHideFaultPopover;
      });
      scope.querySelectorAll('.fl-act-pool').forEach(btn => { btn.onclick = () => openPoolModal([btn.dataset.ip]); });
      scope.querySelectorAll('.fl-act-net').forEach(btn => { btn.onclick = () => { if (!btn.disabled) openNetworkModal(btn.dataset.ip); }; });
      scope.querySelectorAll('.fl-act-blink').forEach(btn => {
        btn.onclick = () => runBatchAction([btn.dataset.ip], btn.dataset.on === '1' ? 'blink_off' : 'blink_on', false);
      });
      scope.querySelectorAll('.fl-act-reboot').forEach(btn => { btn.onclick = () => runBatchAction([btn.dataset.ip], 'reboot', true); });
      scope.querySelectorAll('.fl-act-more').forEach(btn => { btn.onclick = () => openDrawer(btn.dataset.ip); });
      scope.querySelectorAll('[data-fl-group]').forEach(el => {
        el.onclick = (ev) => {
          ev.stopPropagation();
          const key = el.dataset.flGroup;
          if (!key) return;
          if (collapsedIPGroups.has(key)) collapsedIPGroups.delete(key);
          else collapsedIPGroups.add(key);
          renderTable();
        };
      });
    };
    bindRowScope(tb);
    bindRowScope(mobileWrap);
  }

  // Read-only client-local fault history buffer and offline queue panel.
  function localFaultHistoryHTML(d) {
    if (!d || !d.ok || !d.available) {
      return { summary: '未启用', html: '<div style="color:var(--fl-muted)">本地故障上报未启用或尚未初始化（需启用 Mux 且未设置 disable_fault_report）。</div>' };
    }
    const st = d.status || {};
    const pol = d.policy || {};
    const events = Array.isArray(d.events) ? d.events : [];
    const summary = `缓冲 ${Number(d.total || 0)} 条 · 待上报 ${Number(d.pending || 0)} 条 · 进行中 ${Number(d.open || 0)} 条`;
    const statusText = st.LastError
      ? `最近上报失败（连续 ${Number(st.ConsecutiveFailures || 0)} 次）：${C.esc(String(st.LastError))}`
      : (st.LastSuccessAtTs ? `最近上报成功：${C.esc(C.fmtStamp(st.LastSuccessAtTs, '-'))}` : '尚未完成首次上报');
    const head = `<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap;margin-bottom:6px">
      <span>保留策略：${C.esc(String(Number(pol.retention_days || 14)))} 天 / 最多 ${C.esc(String(Number(pol.max_events || 5000)))} 条 · 已上报确认仅在服务端返回 <span class="fl-num">accepted_event_ids</span> 后清理队列</span>
      <button type="button" class="fl-btn fl-btn-xs" id="flLocalFaultRefreshBtn">↻ 刷新缓冲状态</button>
    </div>
    <div style="margin-bottom:6px;color:${st.LastError ? 'var(--fl-err)' : 'var(--fl-muted)'}">${statusText} · 最近成功 ${Number(st.LastEventsAccepted || 0)} 条 · 本地缓冲 ${C.esc(C.fmtStamp(d.generated_at_ts, '-'))}</div>`;
    if (!events.length) {
      return { summary, html: head + '<div style="color:var(--fl-muted)">本地近期缓冲暂无故障事件（仅保存结构化脱敏摘要，不含密码/钱包/原始日志）。</div>' };
    }
    const rows = events.map(ev => {
      const open = ev.status === 'open';
      const badge = open
        ? '<span class="fl-status-pill" style="background:var(--fl-warn-soft);color:var(--fl-warn)">进行中</span>'
        : '<span class="fl-status-pill" style="background:var(--fl-ok-soft,var(--fl-accent-soft));color:var(--fl-ok,var(--fl-accent))">已恢复</span>';
      const sync = ev.synced
        ? '<span style="color:var(--fl-ok,var(--fl-accent))">已上报</span>'
        : '<span style="color:var(--fl-warn)">待上报</span>';
      return `<tr>
        <td class="fl-num" style="white-space:nowrap">${C.esc(C.fmtStamp(ev.opened_at_ts, '-'))}</td>
        <td class="fl-num">${C.esc(String(ev.miner_ip || '-'))}</td>
        <td>${badge} ${sync}</td>
        <td><b style="color:var(--fl-text)">${C.esc(String(ev.title || ev.code || '故障线索'))}</b>${ev.raw_code ? ` <span class="fl-num" style="color:var(--fl-muted)">${C.esc(String(ev.raw_code))}</span>` : ''}<div style="color:var(--fl-muted);font-size:11px">${C.esc(String(ev.site_id || '-'))} · ${C.esc(String(ev.model || '-'))} · ${C.esc(String(ev.category || '-'))}/${C.esc(String(ev.severity || '-'))}</div></td>
        <td class="fl-num" style="white-space:nowrap">${ev.recovered_at_ts ? C.esc(C.fmtStamp(ev.recovered_at_ts, '-')) : '-'}</td>
      </tr>`;
    }).join('');
    const html = head + `<div style="overflow-x:auto"><table class="fl-table" style="min-width:620px"><thead><tr><th>出现时间</th><th>矿机 IP</th><th>状态 / 上报队列</th><th>故障线索</th><th>恢复时间</th></tr></thead><tbody>${rows}</tbody></table></div>
      <div style="margin-top:6px;color:var(--fl-muted);font-size:11px">只读状态：本地缓冲保存在客户端 data/fault-history.ndjson，离线时保留最近事件并在恢复后按确定性事件 ID 幂等重发；此处不提供下发设备命令。</div>`;
    return { summary, html };
  }

  function renderLocalFaultHistory(d) {
    const body = document.getElementById('flLocalFaultBody');
    const summary = document.getElementById('flLocalFaultSummary');
    if (!body) return;
    const out = localFaultHistoryHTML(d);
    if (summary) summary.textContent = out.summary;
    body.innerHTML = out.html;
    const refreshBtn = document.getElementById('flLocalFaultRefreshBtn');
    if (refreshBtn) refreshBtn.onclick = (e) => { e.preventDefault(); loadLocalFaultHistory(); };
  }

  async function loadLocalFaultHistory() {
    const body = document.getElementById('flLocalFaultBody');
    if (!body) return;
    try {
      const d = await C.api('/api/fleet/faults/history?limit=10');
      renderLocalFaultHistory(d);
    } catch (e) {
      body.innerHTML = `<div style="color:var(--fl-err)">读取本地故障缓冲状态失败：${C.esc(String((e && e.message) || e || '请求失败'))}</div>`;
    }
  }

  async function fetchState() {
    try {
      const d = await C.api('/api/fleet/state');
      if (!d.ok) return;
      fleetState = d.state;
      fleetConfig = d.config;
      tunnelMappings = d.mappings || [];
      localLanIP = d.local_lan_ip || '';
      lastUpdatedTs = Date.now();
      renderAll();
      const lfCard = document.getElementById('flLocalFaultCard');
      if (lfCard && lfCard.open) loadLocalFaultHistory();
    } catch {}
  }

  function ensurePolling() {
    if (pollTimer) return;
    pollTimer = setInterval(() => {
      const loginEl = document.getElementById('cliLoginView');
      if (loginEl && !loginEl.classList.contains('hidden')) return;
      const busy = fleetState && ((fleetState.scan && fleetState.scan.running) || (fleetState.active_job && fleetState.active_job.running));
      const minersVisible = C.getActiveView() === 'fleet' && (!C.getAsicSub || C.getAsicSub() === 'miners');
      if (minersVisible || busy) fetchState();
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
  if (window.__AERO_FLEET_TEST_HOOKS__) {
    window.AeroFleet._testCompareMinersByIP = compareMinersByIP;
    window.AeroFleet._testMinerIPSortRank = minerIPSortRank;
    window.AeroFleet._testRenderFaultReportHTML = renderFaultReportHTML;
    window.AeroFleet._testRenderFaultPreviewHTML = renderFaultPreviewHTML;
    window.AeroFleet._testFaultBriefHintHTML = faultBriefHintHTML;
    window.AeroFleet._testLocalFaultHistoryHTML = localFaultHistoryHTML;
  }

  setTimeout(() => {
    const loginEl = document.getElementById('cliLoginView');
    if (!loginEl || loginEl.classList.contains('hidden')) {
      fetchState();
      ensurePolling();
    }
  }, 800);
})();
