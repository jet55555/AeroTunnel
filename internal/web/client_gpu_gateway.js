/* AeroTunnel 客户端 GPU 管理（列表与设置分离：GPU 矿机列表 + 网关与节点设置，原生 JS，零外部依赖）。
 * 安全约定：所有插入 DOM 的文本必须经 esc()；模板密码、本机 Agent 令牌只写不回显，
 * 仅保存在本机 data 目录（0600），不上传服务端，也不使用浏览器持久化存储保存任何凭据或配置。 */
(function () {
  'use strict';

  function esc(v) {
    return String(v == null ? '' : v).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function fmtStamp(v) {
    if (!v) return '-';
    var n = Number(v);
    if (isNaN(n)) return String(v);
    if (n < 1e12) n *= 1000;
    var d = new Date(n);
    if (isNaN(d.getTime())) return String(v);
    function p(x) { return x < 10 ? '0' + x : '' + x; }
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }
  function fmtClock(v) {
    if (!v) return '-';
    var n = Number(v);
    if (isNaN(n)) return String(v);
    if (n < 1e12) n *= 1000;
    var d = new Date(n);
    if (isNaN(d.getTime())) return String(v);
    function p(x) { return x < 10 ? '0' + x : '' + x; }
    return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }
  function fmtHash(hs) {
    var v = Number(hs || 0);
    if (!isFinite(v) || v <= 0) return '0.00 H/s';
    var u = ['H/s', 'KH/s', 'MH/s', 'GH/s', 'TH/s', 'PH/s'];
    var i = 0;
    while (v >= 1000 && i < u.length - 1) { v /= 1000; i++; }
    return v.toFixed(2) + ' ' + u[i];
  }
  function fmtWatts(w) {
    var v = Number(w || 0);
    if (!isFinite(v) || v <= 0) return '—';
    return Math.round(v).toLocaleString('en-US') + ' W';
  }
  function fmtDur(sec) {
    var s = Math.max(0, Math.floor(Number(sec || 0)));
    if (!s) return '-';
    var d = Math.floor(s / 86400);
    var h = Math.floor((s % 86400) / 3600);
    var m = Math.floor((s % 3600) / 60);
    if (d > 0) return d + 'd ' + (h < 10 ? '0' + h : h) + 'h';
    if (h > 0) return h + 'h ' + (m < 10 ? '0' + m : m) + 'm';
    return m + 'm';
  }
  function parseIPv4Num(addr) {
    var host = String(addr || '').trim().replace(/:[0-9]+$/, '');
    var m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(host);
    if (!m) return null;
    var a = +m[1], b = +m[2], c = +m[3], d = +m[4];
    if (a > 255 || b > 255 || c > 255 || d > 255) return null;
    return ((a * 256 + b) * 256 + c) * 256 + d;
  }
  function apiCall(path, method, body) {
    return window.AeroClient.api(path, method || 'GET', body === undefined ? null : body).then(function (res) {
      if (res && res.ok === false) {
        throw new Error(res.error || '操作失败');
      }
      return res;
    });
  }
  function toastMsg(msg, isErr) {
    if (window.AeroClient && typeof window.AeroClient.toast === 'function') {
      try { window.AeroClient.toast(msg, !!isErr); } catch (e) {}
    }
  }
  function getAppVersion() {
    var el = document.getElementById('verTag');
    var v = el ? String(el.textContent || '').trim().replace(/^v/i, '') : '';
    return v ? 'v' + v : '';
  }

  var root = null;
  var gatewayStatus = null;
  var nodeStatus = null;
  var nodeDraft = null;
  var nodeDraftDirty = false;
  var discoveredHosts = null;
  var scanBusy = false;
  var refreshHostsBusy = false;
  var didInitialInventoryRefresh = false;
  var pairState = null;
  var pairPollSeq = 0;
  var minerForm = null;
  var templateEdit = null;
  var activeSubTab = 'miners'; // 'miners' | 'settings'
  var filterKind = 'all';      // 'all' | 'srb' | 'xmrig' | 'local' | 'alert'
  var filterStatus = 'all';    // 'all' | 'ok' | 'stopped' | 'hot' | 'offline'
  var searchQuery = '';
  var detailHostId = '';
  var manualModalOpen = false;
  var colsModalOpen = false;

  var GPU_COL_DEFS = [
    { key: 'gpus', label: '显卡配置', defaultOn: true },
    { key: 'status', label: '状态', defaultOn: true },
    { key: 'miner', label: '矿工 / 算法', defaultOn: true },
    { key: 'hashrate', label: '实时算力', defaultOn: true },
    { key: 'temp', label: '均温 / 峰值', defaultOn: true },
    { key: 'power', label: '功耗', defaultOn: true },
    { key: 'pool', label: '当前模板 / 矿池', defaultOn: true },
    { key: 'last_seen', label: '最近在线', defaultOn: true }
  ];
  var visibleCols = {};
  GPU_COL_DEFS.forEach(function (c) { visibleCols[c.key] = c.defaultOn; });

  function emptyMinerForm() {
    return {
      miner_id: '', kind: 'srb', name: '', exe_path: '', work_dir: '',
      config_path: '', api_url: '', args_text: '', editIndex: -1
    };
  }
  function ensureMinerForm() {
    if (!minerForm) minerForm = emptyMinerForm();
    return minerForm;
  }
  function copyMinerForm(f) {
    if (!f) return emptyMinerForm();
    return {
      miner_id: f.miner_id || '', kind: f.kind || 'srb', name: f.name || '',
      exe_path: f.exe_path || '', work_dir: f.work_dir || '', config_path: f.config_path || '',
      api_url: f.api_url || '', args_text: f.args_text || '', editIndex: f.editIndex
    };
  }
  function minerFormFromItem(m, idx) {
    m = m || {};
    return {
      miner_id: m.miner_id || '',
      kind: m.kind === 'xmrig' ? 'xmrig' : 'srb',
      name: m.name || '',
      exe_path: m.exe_path || '',
      work_dir: m.work_dir || '',
      config_path: m.config_path || '',
      api_url: m.api_url || '',
      args_text: formatMinerArgs(m.args || []),
      editIndex: typeof idx === 'number' ? idx : -1
    };
  }
  function syncMinerFormFromDom(el) {
    if (!el) return;
    var id = el.querySelector('#gpuNodeMinerId');
    if (!id) return;
    var f = ensureMinerForm();
    f.miner_id = String(id.value || '').trim();
    f.kind = (el.querySelector('#gpuNodeMinerKind') || {}).value || 'srb';
    f.name = String((el.querySelector('#gpuNodeMinerName') || {}).value || '').trim();
    f.exe_path = String((el.querySelector('#gpuNodeMinerExe') || {}).value || '').trim();
    f.work_dir = String((el.querySelector('#gpuNodeMinerWork') || {}).value || '').trim();
    f.config_path = String((el.querySelector('#gpuNodeMinerCfg') || {}).value || '').trim();
    f.api_url = String((el.querySelector('#gpuNodeMinerApi') || {}).value || '').trim();
    f.args_text = String((el.querySelector('#gpuNodeMinerArgs') || {}).value || '');
  }
  function syncTemplateFormFromDom(el) {
    if (!el || !templateEdit) return;
    var name = el.querySelector('#gpuTplName');
    if (!name) return;
    templateEdit.name = String(name.value || '').trim();
    templateEdit.miner_kind = (el.querySelector('#gpuTplKind') || {}).value || 'xmrig';
    templateEdit.coin = String((el.querySelector('#gpuTplCoin') || {}).value || '').trim();
    templateEdit.algo = String((el.querySelector('#gpuTplAlgo') || {}).value || '').trim();
    templateEdit.gpu_backend = (el.querySelector('#gpuTplBackend') || {}).value || '';
  }

  function ensureRoot() {
    if (root) return root;
    root = document.getElementById('gpuGatewayPanel');
    return root;
  }
  function showError(e) {
    var msg = (e && e.message) ? e.message : String(e);
    toastMsg(msg, true);
    var el = ensureRoot();
    if (!el) return;
    var box = el.querySelector('.gpu-gw-error');
    if (!box) { box = document.createElement('div'); box.className = 'gpu-gw-error'; el.insertBefore(box, el.firstChild); }
    box.textContent = msg;
  }
  function cloneMiners(list) {
    return (list || []).map(function (m) {
      return {
        miner_id: m.miner_id || '',
        kind: m.kind || 'srb',
        name: m.name || '',
        exe_path: m.exe_path || '',
        work_dir: m.work_dir || '',
        config_path: m.config_path || '',
        api_url: m.api_url || '',
        args: Array.isArray(m.args) ? m.args.slice() : []
      };
    });
  }
  function draftFromNode(st) {
    st = st || {};
    return {
      display_name: st.display_name || '',
      listen: st.listen || '0.0.0.0:43600',
      allow_tuning: !!st.allow_tuning,
      allow_host_reboot: !!st.allow_host_reboot,
      miners: cloneMiners(st.miners)
    };
  }
  function isTypingInPanel(el) {
    var ae = document.activeElement;
    if (!ae || !el || !el.contains(ae)) return false;
    var tag = (ae.tagName || '').toLowerCase();
    if (tag === 'textarea' || tag === 'select') return true;
    if (tag === 'input') {
      var t = (ae.type || 'text').toLowerCase();
      return t !== 'checkbox' && t !== 'radio' && t !== 'button';
    }
    return !!ae.isContentEditable;
  }
  function hasUnsavedFormDraft(el) {
    if (!el) return false;
    var fields = el.querySelectorAll('input, textarea');
    for (var i = 0; i < fields.length; i++) {
      var f = fields[i];
      if (f.id === 'gpuNodeDisp' || f.id === 'gpuNodeListen' || f.id === 'gpuHostSearch') continue;
      var t = String(f.type || 'text').toLowerCase();
      if (t === 'checkbox' || t === 'radio' || t === 'button' || t === 'number') continue;
      if (String(f.value || '').trim() !== '') return true;
    }
    return false;
  }
  function syncDraftFromDom(el) {
    if (!el || !nodeDraft) return;
    var disp = el.querySelector('#gpuNodeDisp');
    if (disp) nodeDraft.display_name = disp.value.trim();
    var listen = el.querySelector('#gpuNodeListen');
    if (listen) nodeDraft.listen = listen.value.trim();
    var tu = el.querySelector('#gpuNodeAllowTuning');
    if (tu) nodeDraft.allow_tuning = !!tu.checked;
    var rb = el.querySelector('#gpuNodeAllowReboot');
    if (rb) nodeDraft.allow_host_reboot = !!rb.checked;
  }
  function parseMinerArgs(raw) {
    var s = String(raw || '');
    var out = [];
    var cur = '';
    var quote = '';
    var hasToken = false;
    for (var i = 0; i < s.length; i++) {
      var ch = s.charAt(i);
      if (quote) {
        if (ch === quote) quote = '';
        else cur += ch;
      } else if (ch === '"' || ch === "'") {
        quote = ch;
        hasToken = true;
      } else if (/\s/.test(ch)) {
        if (hasToken) {
          out.push(cur);
          cur = '';
          hasToken = false;
        }
      } else {
        cur += ch;
        hasToken = true;
      }
    }
    if (quote) return { error: '启动参数引号未闭合，请检查' };
    if (hasToken) out.push(cur);
    return { args: out };
  }
  function formatMinerArgs(args) {
    return (args || []).map(function (a) {
      var s = String(a == null ? '' : a);
      if (s === '') return '""';
      if (!/[\s"']/.test(s)) return s;
      if (s.indexOf('"') === -1) return '"' + s + '"';
      if (s.indexOf("'") === -1) return "'" + s + "'";
      return '"' + s.replace(/"/g, '') + '"';
    }).join(' ');
  }

  /* ===== Host Telemetry Aggregation & Triage ===== */
  function analyzeHost(h) {
    var tel = h && h.telemetry ? h.telemetry : null;
    var gpus = (tel && Array.isArray(tel.gpus)) ? tel.gpus : [];
    var miners = (tel && Array.isArray(tel.miners)) ? tel.miners : [];
    var online = !!h.online;
    var gpuCount = gpus.length;
    var vendor = '';
    var modelCounts = {};
    var modelOrder = [];
    var tempSum = 0, tempN = 0, maxTemp = 0;
    var totalPower = 0, powerN = 0;
    gpus.forEach(function (g) {
      var v = String(g.vendor || '').toLowerCase();
      if (!vendor) {
        if (v.indexOf('nv') !== -1 || String(g.model || '').toLowerCase().indexOf('rtx') !== -1 || String(g.model || '').toLowerCase().indexOf('gtx') !== -1) vendor = 'nv';
        else if (v.indexOf('amd') !== -1 || v.indexOf('radeon') !== -1 || String(g.model || '').toLowerCase().indexOf('rx ') !== -1) vendor = 'amd';
        else if (v) vendor = 'other';
      }
      var m = String(g.model || 'GPU').trim().replace(/^NVIDIA\s+GeForce\s+/i, '').replace(/^AMD\s+Radeon\s+/i, '');
      if (!modelCounts[m]) { modelCounts[m] = 0; modelOrder.push(m); }
      modelCounts[m]++;
      if (g.temp_c != null && isFinite(Number(g.temp_c))) {
        var tc = Number(g.temp_c);
        tempSum += tc; tempN++;
        if (tc > maxTemp) maxTemp = tc;
      }
      if (g.power_w != null && isFinite(Number(g.power_w))) {
        totalPower += Number(g.power_w); powerN++;
      }
    });
    var gpuSummary = modelOrder.length
      ? modelOrder.slice(0, 2).map(function (m) { return modelCounts[m] + '× ' + m; }).join(' + ') + (modelOrder.length > 2 ? '…' : '')
      : (online ? (tel ? '未检测到显卡' : '点击刷新采集') : '—');
    var runningMiners = 0;
    var totalHash = 0;
    var primaryKind = '';
    var primaryAlgo = '';
    var primaryTpl = '';
    var primaryPool = '';
    var minerErr = '';
    var hasSRB = false, hasXMRig = false;
    miners.forEach(function (m) {
      var k = String(m.kind || '').toLowerCase();
      if (k === 'srb') hasSRB = true;
      if (k === 'xmrig') hasXMRig = true;
      if (!primaryKind && k) primaryKind = k;
      if (m.running) {
        runningMiners++;
        if (m.algorithm && !primaryAlgo) primaryAlgo = m.algorithm;
        if (m.hashrate_hs != null && isFinite(Number(m.hashrate_hs))) totalHash += Number(m.hashrate_hs);
        if (m.active_template_name && !primaryTpl) primaryTpl = m.active_template_name;
        if (m.pool_summary && m.pool_summary.pool_host_masked && !primaryPool) primaryPool = m.pool_summary.pool_host_masked;
      } else {
        if (m.algorithm && !primaryAlgo) primaryAlgo = m.algorithm;
        if (m.active_template_name && !primaryTpl) primaryTpl = m.active_template_name;
        if (m.last_error_code && !minerErr) minerErr = m.last_error_code;
      }
    });
    var avgTemp = tempN > 0 ? Math.round(tempSum / tempN) : 0;
    var maxTempRound = tempN > 0 ? Math.round(maxTemp) : 0;
    var statusKind = 'ok'; // 'stopped' | 'hot' | 'ok' | 'idle' | 'offline'
    var statusLabel = '● 运行正常';
    var rank = 2; // 0=stopped/err, 1=hot, 2=ok/idle, 3=offline
    if (!online) {
      statusKind = 'offline';
      statusLabel = '○ 离线';
      rank = 3;
    } else if (miners.length > 0 && runningMiners === 0) {
      statusKind = 'stopped';
      statusLabel = '● 矿工已停止';
      rank = 0;
    } else if (runningMiners > 0 && totalHash <= 0 && minerErr) {
      statusKind = 'stopped';
      statusLabel = '● 矿工异常';
      rank = 0;
    } else if (maxTempRound >= 80) {
      statusKind = 'hot';
      statusLabel = '▲ 高温 ' + maxTempRound + '°C';
      rank = 1;
    } else if (miners.length === 0) {
      statusKind = 'idle';
      statusLabel = tel ? '● 在线待命' : '● 在线';
      rank = 2;
    }
    return {
      raw: h,
      tel: tel,
      name: h.display_name || h.hostname || h.host_id,
      addr: h.addr || '',
      online: online,
      local: !!h.local,
      gpuCount: gpuCount,
      vendor: vendor,
      gpuSummary: gpuSummary,
      miners: miners,
      runningMiners: runningMiners,
      hasSRB: hasSRB,
      hasXMRig: hasXMRig,
      primaryKind: primaryKind,
      primaryAlgo: primaryAlgo,
      primaryTpl: primaryTpl,
      primaryPool: primaryPool,
      totalHash: totalHash,
      avgTemp: avgTemp,
      maxTemp: maxTempRound,
      hasTemp: tempN > 0,
      totalPower: totalPower,
      hasPower: powerN > 0,
      statusKind: statusKind,
      statusLabel: statusLabel,
      rank: rank,
      lastError: h.last_error || minerErr || ''
    };
  }

  function updateGpuHeaderBadges() {
    var st = gatewayStatus || {};
    var hosts = Array.isArray(st.hosts) ? st.hosts : [];
    var enrolled = !!st.enrolled;
    var enabled = !!st.enabled;
    var label = !enrolled ? '未纳管' : (enabled ? '已启用' : '已暂停');

    var navCount = document.getElementById('gpuNavCount');
    if (navCount) navCount.textContent = String(hosts.length);
    var bottomCount = document.getElementById('cliBottomGpuCount');
    if (bottomCount) {
      bottomCount.textContent = String(hosts.length);
      bottomCount.classList.toggle('hidden', !(hosts.length > 0));
    }
    var navDot = document.getElementById('gpuNavGatewayDot');
    if (navDot) navDot.classList.toggle('hidden', !(enrolled && enabled));

    var entryBtn = document.getElementById('gpuSettingsEntryBtn');
    if (entryBtn) {
      entryBtn.classList.toggle('is-on', enrolled && enabled);
      entryBtn.classList.toggle('is-warn', enrolled && !enabled);
      entryBtn.classList.toggle('is-off', !enrolled);
    }
    var entryState = document.getElementById('gpuGatewayEntryState');
    if (entryState) entryState.textContent = label;
    var siteName = st.site_name ? String(st.site_name).trim() : '';
    var siteSep = document.getElementById('gpuGatewaySiteSep');
    var siteEl = document.getElementById('gpuGatewaySiteName');
    if (siteSep) siteSep.classList.toggle('hidden', !(enrolled && siteName));
    if (siteEl) {
      siteEl.textContent = siteName;
      siteEl.classList.toggle('hidden', !(enrolled && siteName));
    }
  }

  /* ===== Sub-Tabs Bar ===== */
  function renderSubTabs(analyzed) {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var total = analyzed.length;
    var online = analyzed.filter(function (x) { return x.online; }).length;
    var tpls = Array.isArray(st.templates) ? st.templates.length : 0;
    var gwState = !st.enrolled ? '未纳管' : (st.enabled ? '已启用' : '已暂停');
    var nodeBit = ns.enabled ? (ns.running ? ' · 本机节点运行中' : ' · 本机节点未运行') : '';
    var settingsDesk = gwState + (tpls ? ' · ' + tpls + ' 模板' : '') + nodeBit;
    var settingsChipCls = (st.enrolled && st.enabled) ? ' ok' : (st.enrolled ? ' warn' : '');

    return '<div class="aero-subtabs-bar gpu-subtabs-bar" role="tablist" aria-label="GPU 管理子视图">' +
      '<div class="aero-subtabs-group">' +
        '<button type="button" role="tab" id="gpuSubtabMiners" aria-selected="' + (activeSubTab === 'miners' ? 'true' : 'false') + '" class="aero-subtab' + (activeSubTab === 'miners' ? ' active' : '') + '" data-gpu-sub="miners">' +
          '<svg viewBox="0 0 24 24"><rect x="3.5" y="6" width="17" height="12" rx="2.5"/><rect x="8.5" y="10" width="7" height="4" rx="1"/><path d="M8 6V4M16 6V4M8 20v-2M16 20v-2"/></svg>' +
          '<span><span class="sub-desk">GPU 矿机列表</span><span class="sub-mob">GPU 矿机</span></span>' +
          '<span class="aero-sub-chip nums"><span class="sub-desk">' + total + ' 台 · ' + online + ' 在线</span><span class="sub-mob">' + total + '</span></span>' +
        '</button>' +
        '<button type="button" role="tab" id="gpuSubtabSettings" aria-selected="' + (activeSubTab === 'settings' ? 'true' : 'false') + '" class="aero-subtab' + (activeSubTab === 'settings' ? ' active' : '') + '" data-gpu-sub="settings">' +
          '<svg viewBox="0 0 24 24"><circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M4.9 4.9l2.1 2.1M17.6 17.6l2.1 2.1M2 12h3M19 12h3M4.9 19.1l2.1-2.1M17.6 6.4l2.1-2.1"/></svg>' +
          '<span><span class="sub-desk">网关与节点设置</span><span class="sub-mob">网关与设置</span></span>' +
          '<span class="aero-sub-chip' + settingsChipCls + '"><span class="sub-desk">' + esc(settingsDesk) + '</span><span class="sub-mob">' + esc(gwState) + '</span></span>' +
        '</button>' +
      '</div>' +
      '<div class="aero-subtabs-meta">' +
        '<span>局域网通道：<b>HMAC + AES-GCM :43600</b></span><span>·</span><span>远控通道：<b>加密 Mux Target 0</b></span>' +
      '</div></div>';
  }

  /* ===== Tab 1: GPU Miner / Host List ===== */
  function renderDiscoveryAndPairing() {
    var pairHtml = '';
    if (pairState) {
      if (pairState.state === 'waiting') {
        var codeText = pairState.code
          ? '请在主机客户端「网关与节点设置 → 本机 GPU 主机」核对配对码 <b class="mono gpu-node-paircode">' + esc(pairState.code) + '</b> 并点击允许；若主机已开启配对窗口会自动通过。'
          : '正在向主机发起配对请求…';
        pairHtml = '<div class="gpu-gw-pairbox">配对 ' + esc(pairState.addr || '') + '：' + codeText + '</div>';
      } else if (pairState.state === 'failed') {
        pairHtml = '<div class="gpu-gw-pairbox gpu-gw-pairbox-err">配对失败：' + esc(pairState.error || '未知错误') + '</div>';
      } else if (pairState.state === 'paired') {
        pairHtml = '<div class="gpu-gw-pairbox gpu-gw-pairbox-ok">配对成功：' + esc(pairState.addr || '') + '</div>';
      }
    }
    var scanHtml = '';
    if (scanBusy) {
      scanHtml = '<div class="gpu-gw-scanhint">正在扫描局域网 TCP 43600 上的客户端 GPU 主机…</div>';
    } else if (discoveredHosts !== null) {
      var closeBtn = '<button type="button" class="btn-sm" id="gpuScanCloseBtn" style="margin-left:auto">收起结果</button>';
      if (!discoveredHosts.length) {
        scanHtml = '<div class="gpu-gw-scanrow"><span class="gpu-gw-scanhint" style="margin:0">未发现可自动配对的 GPU 主机（确认对方已运行 AeroTunnel 客户端、启用「本机 GPU 主机」，并放行 TCP 43600）。</span>' + closeBtn + '</div>';
      } else {
        var rows = discoveredHosts.map(function (h) {
          var action = h.paired
            ? '<span class="gpu-node-muted">已配对</span>'
            : '<button type="button" class="btn-primary btn-sm" data-gpu-pair="' + esc(h.addr) + '" data-gpu-pair-name="' + esc(h.display_name || '') + '">配对</button>';
          var openTag = h.pairing_open ? '<span class="badge b-green">配对窗口开启</span>' : '<span class="badge b-gray">需主机确认</span>';
          return '<tr><td data-label="主机"><span class="gpu-gw-val">' + esc(h.display_name || h.host_id) + '</span></td>' +
            '<td data-label="地址"><span class="gpu-gw-val mono">' + esc(h.addr) + '</span></td>' +
            '<td data-label="状态"><span class="gpu-gw-val">' + openTag + '</span></td>' +
            '<td data-label="操作"><span class="gpu-gw-val">' + action + '</span></td></tr>';
        }).join('');
        scanHtml = '<div class="gpu-gw-scanrow"><b>局域网发现 ' + discoveredHosts.length + ' 台 GPU 主机</b>' + closeBtn + '</div>' +
          '<div class="gpu-gw-table-wrap"><table><thead><tr><th>主机</th><th>地址</th><th>状态</th><th>操作</th></tr></thead><tbody>' + rows + '</tbody></table></div>';
      }
    }
    if (!pairHtml && !scanHtml) return '';
    return '<div class="gpu-scan-panel">' + pairHtml + scanHtml + '</div>';
  }

  function renderMinersTab(analyzed) {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var total = analyzed.length;
    var onlineN = 0, offlineN = 0, localN = 0, stoppedN = 0, hotN = 0;
    var gpuTotal = 0, activeGpuEst = 0, runningMinersTotal = 0;
    var powerTotalW = 0, tempSum = 0, tempN = 0, maxTempAll = 0;
    var srbN = 0, xmrigN = 0, alertN = 0;
    analyzed.forEach(function (x) {
      if (x.online) onlineN++; else offlineN++;
      if (x.local) localN++;
      if (x.statusKind === 'stopped') stoppedN++;
      if (x.statusKind === 'hot') hotN++;
      if (x.statusKind === 'stopped' || x.statusKind === 'hot' || x.statusKind === 'offline') alertN++;
      if (x.hasSRB) srbN++;
      if (x.hasXMRig) xmrigN++;
      gpuTotal += x.gpuCount;
      runningMinersTotal += x.runningMiners;
      if (x.online && x.runningMiners > 0) activeGpuEst += x.gpuCount;
      if (x.online && x.hasPower) powerTotalW += x.totalPower;
      if (x.online && x.hasTemp) {
        tempSum += x.avgTemp; tempN++;
        if (x.maxTemp > maxTempAll) maxTempAll = x.maxTemp;
      }
    });
    var onlineRate = total > 0 ? ((onlineN * 100) / total).toFixed(1) + '%' : '0%';
    var powerVal = powerTotalW >= 1000 ? (powerTotalW / 1000).toFixed(2) : String(Math.round(powerTotalW));
    var powerUnit = powerTotalW >= 1000 ? 'kW' : 'W';
    var avgTempAll = tempN > 0 ? Math.round(tempSum / tempN) : 0;
    var pendingPairs = (ns.pending_pairings && ns.pending_pairings.length) ? ns.pending_pairings.length : 0;

    // Filter + sort (anomaly first, IP ascending)
    var q = String(searchQuery || '').trim().toLowerCase();
    var filtered = analyzed.filter(function (x) {
      if (filterKind === 'srb' && !x.hasSRB) return false;
      if (filterKind === 'xmrig' && !x.hasXMRig) return false;
      if (filterKind === 'local' && !x.local) return false;
      if (filterKind === 'alert' && !(x.statusKind === 'stopped' || x.statusKind === 'hot' || x.statusKind === 'offline')) return false;
      if (filterStatus === 'ok' && !(x.statusKind === 'ok' || x.statusKind === 'idle')) return false;
      if (filterStatus === 'stopped' && x.statusKind !== 'stopped') return false;
      if (filterStatus === 'hot' && x.statusKind !== 'hot') return false;
      if (filterStatus === 'offline' && x.statusKind !== 'offline') return false;
      if (q) {
        var hay = [x.name, x.addr, x.raw.host_id, x.gpuSummary, x.primaryAlgo, x.primaryTpl, x.primaryPool, x.primaryKind].join(' ').toLowerCase();
        if (hay.indexOf(q) === -1) return false;
      }
      return true;
    }).sort(function (a, b) {
      if (a.rank !== b.rank) return a.rank - b.rank;
      var na = parseIPv4Num(a.addr), nb = parseIPv4Num(b.addr);
      if (na !== null && nb !== null && na !== nb) return na - nb;
      return String(a.addr || a.name).localeCompare(String(b.addr || b.name));
    });

    var colCls = function (k) { return visibleCols[k] ? '' : ' gpu-col-off'; };
    var syncTs = st.last_inventory_ts || st.last_sync_ts || 0;

    var kpiHtml = '<section class="gpu-card gpu-kpi-strip">' +
      '<div class="gpu-ks-item">' +
        '<div class="gpu-ks-l"><span>GPU 主机总数</span><em class="gpu-ks-ok nums">在线 ' + esc(onlineRate) + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + total + '</b><span>台</span><i>· 在线 ' + onlineN + ' · 离线 ' + offlineN + (localN ? ' · 本机 ' + localN : '') + '</i></div>' +
      '</div>' +
      '<div class="gpu-ks-item">' +
        '<div class="gpu-ks-l"><span>显卡总数</span><em class="gpu-ks-muted">NV / AMD</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + gpuTotal + '</b><span>张卡</span><i>· ' + activeGpuEst + ' 张出算 · ' + runningMinersTotal + ' 个矿工运行</i></div>' +
      '</div>' +
      '<div class="gpu-ks-item">' +
        '<div class="gpu-ks-l"><span>实时总功耗</span><em class="gpu-ks-muted">' + powerUnit + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + esc(powerVal) + '</b><span>' + powerUnit + '</span><i>' + (tempN ? '· 均温 ' + avgTempAll + '°C · 峰值 ' + maxTempAll + '°C' : '· 等待遥测采集') + '</i></div>' +
      '</div>' +
      '<div class="gpu-ks-item">' +
        '<div class="gpu-ks-l"><span>需要关注</span><em class="' + (alertN ? 'gpu-ks-red' : 'gpu-ks-ok') + ' nums">' + alertN + ' 台</em></div>' +
        '<div class="gpu-triage-row">' +
          (stoppedN ? '<button type="button" class="gpu-triage-pill red nums" data-gpu-triage="stopped">矿工停止 ' + stoppedN + '</button>' : '') +
          (hotN ? '<button type="button" class="gpu-triage-pill amber nums" data-gpu-triage="hot">高温 ' + hotN + '</button>' : '') +
          (offlineN ? '<button type="button" class="gpu-triage-pill gray nums" data-gpu-triage="offline">离线 ' + offlineN + '</button>' : '') +
          (!alertN ? '<span class="gpu-triage-pill gray">全部运行稳定</span>' : '') +
        '</div>' +
      '</div></section>';

    var nodeSummary = ns.enabled
      ? (ns.running ? '本机内嵌 Agent 运行中（<span class="mono">' + esc(ns.listen || '0.0.0.0:43600') + '</span>，已自动登记）' : '本机内嵌 Agent 已启用但未运行')
      : '本机 GPU 主机未启用（纯网关模式）';
    var pairNotice = pendingPairs > 0
      ? ' · <b style="color:var(--warn)">有 ' + pendingPairs + ' 条待确认配对请求</b>'
      : '';
    var stripHtml = '<div class="gpu-card gpu-status-strip">' +
      '<span>▸ <b>局域网主机发现与本机节点状态</b> · ' + nodeSummary + pairNotice + '；远控启停、切换模板与调参请在服务端「矿场管理 → Windows GPU 主机」执行</span>' +
      '<button type="button" class="gpu-strip-link" id="gpuJumpSettingsBtn">' + (pendingPairs > 0 ? '处理配对请求 ↗' : '前往网关与节点设置 ↗') + '</button>' +
    '</div>';

    var rowsHtml = '';
    var mobCardsHtml = '';
    if (!filtered.length) {
      var emptyMsg = total === 0
        ? '尚未配对 GPU 主机。点击上方「扫描 GPU 主机」自动发现局域网主机，或在「网关与节点设置」启用本机 GPU 主机。'
        : '当前筛选条件下没有匹配的 GPU 主机。';
      rowsHtml = '<tr><td colspan="10" style="text-align:center;color:var(--muted);padding:26px">' + esc(emptyMsg) + '</td></tr>';
      mobCardsHtml = '<div class="gpu-mob-card" style="text-align:center;color:var(--muted);padding:20px">' + esc(emptyMsg) + '</div>';
    } else {
      filtered.forEach(function (x) {
        var rowCls = x.statusKind === 'stopped' ? ' class="row-err"' : (x.statusKind === 'hot' ? ' class="row-warn"' : '');
        var cardCls = x.statusKind === 'stopped' ? ' err' : (x.statusKind === 'hot' ? ' warn' : '');
        var vpHtml = x.vendor === 'nv'
          ? '<span class="gpu-vendor-pill vp-nv">NV</span>'
          : (x.vendor === 'amd' ? '<span class="gpu-vendor-pill vp-amd">AMD</span>'
            : (x.gpuCount > 0 ? '<span class="gpu-vendor-pill vp-other">GPU</span>' : ''));
        var localBadge = x.local ? '<span class="gpu-local-tag">本机</span>' : '';
        var stCls = x.statusKind === 'stopped' ? 'st-err' : (x.statusKind === 'hot' ? 'st-warn' : (x.statusKind === 'offline' ? 'st-off' : 'st-ok'));
        var swName = x.primaryKind === 'srb' ? 'SRBMiner' : (x.primaryKind === 'xmrig' ? 'XMRig' : (x.miners.length ? x.primaryKind : '—'));
        var hashBarCls = x.statusKind === 'stopped' ? ' err' : (x.statusKind === 'hot' ? ' warn' : '');
        var hashPct = !x.online ? 0 : (x.totalHash > 0 ? (x.statusKind === 'hot' ? 91 : 98) : (x.statusKind === 'stopped' ? 4 : 0));
        var hashHtml = x.online
          ? '<b' + (x.statusKind === 'stopped' ? ' style="color:var(--red)"' : '') + '>' + esc(fmtHash(x.totalHash)) + '</b>' +
            (hashPct > 0 ? '<div class="gpu-hash-bar' + hashBarCls + '"><i style="width:' + hashPct + '%"></i></div>' : '')
          : '<span style="color:var(--muted)">0.00 H/s</span>';
        var tempHtml = (x.online && x.hasTemp)
          ? (x.maxTemp >= 80 ? '<b style="color:var(--warn)">' + x.avgTemp + '° / ' + x.maxTemp + '°</b>' : (x.avgTemp + '° / ' + x.maxTemp + '°'))
          : '<span style="color:var(--muted)">—</span>';
        var powerHtml = (x.online && x.hasPower) ? esc(fmtWatts(x.totalPower)) : '<span style="color:var(--muted)">—</span>';
        var poolCell = '';
        if (!x.online && x.lastError) {
          poolCell = '<span style="color:var(--red);font-size:11.5px">' + esc(x.lastError) + '</span>';
        } else if (x.primaryTpl || x.primaryPool) {
          poolCell = '<span>' + esc(x.primaryTpl || '自定义') + '</span>' +
            (x.primaryPool ? ' <span class="mono" style="font-size:11px;color:var(--muted)">· ' + esc(x.primaryPool) + '</span>' : '');
        } else {
          poolCell = '<span style="color:var(--muted)">' + (x.online ? '未配置模板' : '—') + '</span>';
        }
        var delAct = x.local
          ? '<span class="gpu-qa muted">自动登记</span>'
          : '<button type="button" class="gpu-qa del" data-gpu-host-del="' + esc(x.raw.host_id) + '">删除</button>';
        var delMob = x.local
          ? '<button type="button" class="gpu-qa muted" disabled>自动登记</button>'
          : '<button type="button" class="gpu-qa del" data-gpu-host-del="' + esc(x.raw.host_id) + '">删除</button>';

        rowsHtml += '<tr' + rowCls + '>' +
          '<td data-label="主机"><b class="mono">' + esc(x.name) + '</b>' + localBadge + '<div class="mono" style="font-size:10.5px;color:var(--muted)">' + esc(x.addr) + '</div></td>' +
          '<td class="' + colCls('gpus') + '">' + vpHtml + esc(x.gpuSummary) + '</td>' +
          '<td class="' + colCls('status') + '"><span class="gpu-st-pill ' + stCls + '">' + esc(x.statusLabel) + '</span></td>' +
          '<td class="' + colCls('miner') + '">' + (swName !== '—' ? '<span class="gpu-sw-tag">' + esc(swName) + '</span>' : '') + '<span class="mono" style="font-size:11.5px;color:var(--muted)">' + esc(x.primaryAlgo || '—') + '</span></td>' +
          '<td class="nums' + colCls('hashrate') + '">' + hashHtml + '</td>' +
          '<td class="nums' + colCls('temp') + '">' + tempHtml + '</td>' +
          '<td class="nums' + colCls('power') + '">' + powerHtml + '</td>' +
          '<td class="' + colCls('pool') + '">' + poolCell + '</td>' +
          '<td class="nums' + colCls('last_seen') + '" style="color:var(--muted)">' + esc(x.raw.last_seen_ts ? fmtClock(x.raw.last_seen_ts) : '—') + '</td>' +
          '<td data-label="操作"><span class="gpu-qa-group">' +
            '<button type="button" class="gpu-qa" data-gpu-host-detail="' + esc(x.raw.host_id) + '">详情</button>' +
            '<button type="button" class="gpu-qa test" data-gpu-host-test="' + esc(x.raw.host_id) + '">' + (x.online ? '测试' : '重试') + '</button>' +
            delAct +
          '</span></td></tr>';

        mobCardsHtml += '<div class="gpu-mob-card' + cardCls + '">' +
          '<div class="gpu-mob-top"><div><b class="mono">' + esc(x.name) + '</b>' + localBadge + ' ' + vpHtml + '</div>' +
            '<span class="gpu-st-pill ' + stCls + '">' + esc(x.statusLabel) + '</span></div>' +
          '<div class="gpu-mob-sub">' + esc(x.gpuSummary) + ' · <span class="mono">' + esc(x.addr) + '</span>' + (x.primaryAlgo ? ' · ' + esc(x.primaryAlgo) : '') + '</div>' +
          '<div class="gpu-mob-grid nums">' +
            '<div><span>实时算力</span><b' + (x.statusKind === 'stopped' ? ' style="color:var(--red)"' : '') + '>' + esc(x.online ? fmtHash(x.totalHash) : '离线') + '</b></div>' +
            '<div><span>均温 / 峰值</span><b' + (x.maxTemp >= 80 ? ' style="color:var(--warn)"' : '') + '>' + (x.online && x.hasTemp ? (x.avgTemp + '° / ' + x.maxTemp + '°') : '—') + '</b></div>' +
            '<div><span>功耗</span><b>' + (x.online && x.hasPower ? esc(fmtWatts(x.totalPower)) : '—') + '</b></div>' +
          '</div>' +
          '<div class="gpu-mob-actions">' +
            '<button type="button" class="gpu-qa" data-gpu-host-detail="' + esc(x.raw.host_id) + '">详情</button>' +
            '<button type="button" class="gpu-qa test" data-gpu-host-test="' + esc(x.raw.host_id) + '">' + (x.online ? '测试' : '重试') + '</button>' +
            delMob +
          '</div></div>';
      });
    }

    var toolbarHtml = '<div class="gpu-panel-top">' +
      '<div class="gpu-toolbar-left">' +
        '<div class="gpu-seg" role="group" aria-label="主机类型筛选">' +
          '<button type="button" class="' + (filterKind === 'all' ? 'active' : '') + '" data-gpu-kind="all">全部主机 <span>' + total + '</span></button>' +
          '<button type="button" class="' + (filterKind === 'srb' ? 'active' : '') + '" data-gpu-kind="srb">SRBMiner <span>' + srbN + '</span></button>' +
          '<button type="button" class="' + (filterKind === 'xmrig' ? 'active' : '') + '" data-gpu-kind="xmrig">XMRig <span>' + xmrigN + '</span></button>' +
          '<button type="button" class="' + (filterKind === 'local' ? 'active' : '') + '" data-gpu-kind="local">本机 <span>' + localN + '</span></button>' +
          '<button type="button" class="' + (filterKind === 'alert' ? 'active' : '') + '" data-gpu-kind="alert">异常 <span>' + alertN + '</span></button>' +
        '</div>' +
        '<input class="gpu-input" id="gpuHostSearch" value="' + esc(searchQuery) + '" placeholder="搜索主机名 / IP / 显卡型号 / 算法 / 模板..." />' +
        '<select class="gpu-select gpu-mob-kind-sel" id="gpuMobKindSelect">' +
          '<option value="all"' + (filterKind === 'all' ? ' selected' : '') + '>全部主机 (' + total + ')</option>' +
          '<option value="srb"' + (filterKind === 'srb' ? ' selected' : '') + '>SRBMiner (' + srbN + ')</option>' +
          '<option value="xmrig"' + (filterKind === 'xmrig' ? ' selected' : '') + '>XMRig (' + xmrigN + ')</option>' +
          '<option value="local"' + (filterKind === 'local' ? ' selected' : '') + '>本机 (' + localN + ')</option>' +
          '<option value="alert"' + (filterKind === 'alert' ? ' selected' : '') + '>异常 (' + alertN + ')</option>' +
        '</select>' +
        '<select class="gpu-select" id="gpuHostStatusFilter">' +
          '<option value="all"' + (filterStatus === 'all' ? ' selected' : '') + '>状态：全部</option>' +
          '<option value="ok"' + (filterStatus === 'ok' ? ' selected' : '') + '>状态：运行正常</option>' +
          '<option value="hot"' + (filterStatus === 'hot' ? ' selected' : '') + '>状态：高温告警</option>' +
          '<option value="stopped"' + (filterStatus === 'stopped' ? ' selected' : '') + '>状态：矿工停止</option>' +
          '<option value="offline"' + (filterStatus === 'offline' ? ' selected' : '') + '>状态：离线</option>' +
        '</select>' +
      '</div>' +
      '<div class="gpu-actions">' +
        '<button type="button" class="btn-primary btn-sm" id="gpuScanBtn"' + (scanBusy ? ' disabled' : '') + '>' + (scanBusy ? '扫描中…' : '◎ 扫描 GPU 主机') + '</button>' +
        '<button type="button" class="btn-sm" id="gpuRefreshHostsBtn"' + (refreshHostsBusy ? ' disabled' : '') + '>' + (refreshHostsBusy ? '刷新中…' : '↻ 刷新全部') + '</button>' +
        '<button type="button" class="btn-soft btn-sm" id="gpuManualAddOpenBtn">＋ 手动添加</button>' +
        '<button type="button" class="btn-sm mob-hide" id="gpuColsBtn">⚙ 列设置</button>' +
      '</div></div>';

    var selRowHtml = '<div class="gpu-sel-row">' +
      '<span>' + (filtered.length === total ? ('已配对 <b style="color:var(--text)">' + total + '</b> 台主机') : ('筛选显示 <b style="color:var(--text)">' + filtered.length + '</b> / ' + total + ' 台')) +
      '<span class="sub-desk"> · 默认排序：矿工异常/停止 → 高温 → 正常 → 离线（组内按 IP 升序）</span></span>' +
      '<span class="nums">最近同步 ' + esc(syncTs ? fmtClock(syncTs) : '尚未同步') + '</span></div>';

    var tableHtml = '<div class="gpu-table-wrap gpu-desktop-only"><table class="gpu-host-table"><thead><tr>' +
      '<th>主机 / 地址</th>' +
      '<th class="' + colCls('gpus') + '">显卡配置</th>' +
      '<th class="' + colCls('status') + '">状态</th>' +
      '<th class="' + colCls('miner') + '">矿工 / 算法</th>' +
      '<th class="' + colCls('hashrate') + '">实时算力</th>' +
      '<th class="' + colCls('temp') + '">均温 / 峰值</th>' +
      '<th class="' + colCls('power') + '">功耗</th>' +
      '<th class="' + colCls('pool') + '">当前模板 / 矿池</th>' +
      '<th class="' + colCls('last_seen') + '">最近在线</th>' +
      '<th>快捷操作</th>' +
      '</tr></thead><tbody>' + rowsHtml + '</tbody></table></div>';

    return kpiHtml + stripHtml +
      '<section class="gpu-card">' + toolbarHtml + selRowHtml + renderDiscoveryAndPairing() + tableHtml +
      '<div class="gpu-mob-cards">' + mobCardsHtml + '</div></section>';
  }

  /* ===== Tab 2: Settings (Gateway + Templates + Embedded Local GPU Host) ===== */
  function renderPendingPairings(st) {
    var list = (st && st.pending_pairings) || [];
    if (!list.length) return '';
    var rows = list.map(function (p) {
      return '<tr>' +
        '<td data-label="来源"><span class="gpu-gw-val">' + esc(p.gateway_name || '未知网关') + '<br><span class="gpu-node-muted">' + esc(p.source_addr || '') + '</span></span></td>' +
        '<td data-label="配对码"><span class="gpu-gw-val"><b class="mono gpu-node-paircode">' + esc(p.code) + '</b></span></td>' +
        '<td data-label="有效期"><span class="gpu-gw-val">' + esc(fmtStamp(p.expires_at_ts)) + '</span></td>' +
        '<td data-label="操作"><span class="gpu-gw-val">' +
          '<button type="button" class="btn-primary btn-sm" data-node-pair-allow="' + esc(p.request_id) + '">允许</button> ' +
          '<button type="button" class="btn-sm" data-node-pair-deny="' + esc(p.request_id) + '">拒绝</button>' +
        '</span></td></tr>';
    }).join('');
    return '<div class="gpu-node-pending"><div class="gpu-node-pending-title">有新的网关配对请求，请核对网关显示的配对码后确认：</div>' +
      '<div class="gpu-gw-table-wrap"><table><thead><tr><th>来源</th><th>配对码</th><th>有效期</th><th>操作</th></tr></thead><tbody>' + rows + '</tbody></table></div></div>';
  }

  function renderMinerRows(list) {
    if (!list || !list.length) return '<tr><td colspan="6" style="text-align:center;color:var(--muted);padding:16px">尚未配置矿工实例（在下方添加 SRBMiner-MULTI 或 XMRig）</td></tr>';
    return list.map(function (m, idx) {
      var editing = minerForm && minerForm.editIndex === idx;
      return '<tr' + (editing ? ' class="gpu-row-editing"' : '') + '>' +
        '<td data-label="ID"><span class="gpu-gw-val mono"><b>' + esc(m.miner_id) + '</b></span></td>' +
        '<td data-label="类型"><span class="gpu-gw-val"><span class="gpu-sw-tag">' + esc(m.kind === 'srb' ? 'SRBMiner-MULTI' : 'XMRig') + '</span></span></td>' +
        '<td data-label="名称"><span class="gpu-gw-val">' + esc(m.name || '-') + '</span></td>' +
        '<td data-label="程序"><span class="gpu-gw-val mono">' + esc(m.exe_path || '-') + '</span></td>' +
        '<td data-label="接口"><span class="gpu-gw-val mono" style="color:var(--muted)">' + esc(m.api_url || '-') + '</span></td>' +
        '<td data-label="操作"><span class="gpu-gw-val"><button type="button" class="btn-sm" data-node-miner-edit="' + idx + '">' + (editing ? '编辑中' : '编辑') + '</button> ' +
        '<button type="button" class="btn-sm btn-danger" data-node-miner-del="' + idx + '">删除</button></span></td></tr>';
    }).join('');
  }

  function renderSettingsTab() {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var d = nodeDraft || draftFromNode(ns);
    var ver = getAppVersion();
    var tpls = Array.isArray(st.templates) ? st.templates : [];

    var tplCardsHtml = tpls.length ? tpls.map(function (t) {
      var editingTpl = templateEdit && templateEdit.template_id === t.template_id;
      var swBadge = t.miner_kind === 'srb' ? '<span class="badge b-blue">SRBMiner-MULTI</span>' : '<span class="badge b-cyan">XMRig</span>';
      var beBadge = t.gpu_backend ? '<span class="badge b-gray">' + esc(String(t.gpu_backend).toUpperCase()) + '</span>' : '';
      return '<div class="gpu-tpl-card' + (editingTpl ? ' gpu-row-editing' : '') + '">' +
        '<div style="min-width:0;flex:1 1 320px">' +
          '<div class="gpu-tpl-name">' + esc(t.name) + ' ' + swBadge + ' ' + beBadge + '</div>' +
          '<div class="gpu-tpl-meta">' +
            '<span>模板 ID：<b class="mono">' + esc(t.template_id) + '</b></span>' +
            '<span>币种 / 算法：<b class="mono">' + esc((t.coin || '-') + ' / ' + (t.algo || '-')) + '</b></span>' +
            '<span>脱敏矿池：<b class="mono">' + esc((t.pool_hosts || []).join(', ') || '-') + '</b></span>' +
            '<span>密码：<b style="color:' + (t.has_pass ? 'var(--ok)' : 'var(--muted)') + '">' + (t.has_pass ? '已设置（仅本地）' : '未设置') + '</b></span>' +
          '</div>' +
        '</div>' +
        '<div style="display:flex;gap:6px;flex:0 0 auto">' +
          '<button type="button" class="btn-sm" data-gpu-tpl-edit="' + esc(t.template_id) + '">' + (editingTpl ? '编辑中' : '编辑') + '</button>' +
          '<button type="button" class="btn-sm btn-danger" data-gpu-tpl-del="' + esc(t.template_id) + '">删除</button>' +
        '</div></div>';
    }).join('') : '<div class="ca-tpl-empty">暂无本地 GPU 矿池模板。请填写上方信息保存；钱包、矿池地址与密码仅留本机，绝不上传服务端。</div>';

    var enrollOrInfoHtml = st.enrolled
      ? '<div class="gpu-ca-info-strip">' +
          '<div><div class="gpu-ca-info-k">网关代理 ID</div><div class="gpu-ca-info-v mono">' + esc(st.agent_id || '—') + '</div></div>' +
          '<div><div class="gpu-ca-info-k">所属站点</div><div class="gpu-ca-info-v">' + esc(st.site_name || '—') + '</div></div>' +
          '<div><div class="gpu-ca-info-k">服务端实例</div><div class="gpu-ca-info-v mono">' + esc(st.server_id || '—') + '</div></div>' +
          '<div><div class="gpu-ca-info-k">最后成功同步</div><div class="gpu-ca-info-v nums">' + esc(st.last_sync_ts ? fmtStamp(st.last_sync_ts) : '尚未同步') + '</div></div>' +
          '<div><div class="gpu-ca-info-k">轮询间隔（5–60 秒）</div><div class="gpu-ca-info-v nums"><input type="number" class="gpu-inline-num" id="gpuGwPoll" min="5" max="60" value="' + esc(st.poll_interval_sec || 10) + '" /> <span style="font-size:11.5px;color:var(--muted)">秒</span></div></div>' +
        '</div>' +
        '<div class="gpu-toggles-3">' +
          '<label class="gpu-toggle-card' + (st.enabled ? ' is-on' : '') + '">' +
            '<input type="checkbox" id="gpuGwEnabled"' + (st.enabled ? ' checked' : '') + ' />' +
            '<span class="gpu-toggle-sw" aria-hidden="true"><i></i></span>' +
            '<div><div class="gpu-tg-title">启用 GPU 网关 <span class="gpu-chip">库存</span><span class="gpu-chip">启停</span><span class="gpu-chip">模板</span></div>' +
            '<div class="gpu-tg-desc">开启后经加密 Mux 轮询领取服务端下发的 GPU 群控任务；关闭后立即暂停同步与执行。</div></div>' +
          '</label>' +
          '<label class="gpu-toggle-card risk">' +
            '<input type="checkbox" id="gpuGwTuning"' + (st.allow_tuning ? ' checked' : '') + ' />' +
            '<span class="gpu-toggle-sw" aria-hidden="true"><i></i></span>' +
            '<div><div class="gpu-tg-title">允许 GPU 调参 <span class="gpu-chip warn">高风险</span></div>' +
            '<div class="gpu-tg-desc">功耗墙 / 风扇 / 频率调参本地门禁，默认关闭。需服务端、网关与目标主机三端同时开启。</div></div>' +
          '</label>' +
          '<label class="gpu-toggle-card risk">' +
            '<input type="checkbox" id="gpuGwReboot"' + (st.allow_host_reboot ? ' checked' : '') + ' />' +
            '<span class="gpu-toggle-sw" aria-hidden="true"><i></i></span>' +
            '<div><div class="gpu-tg-title">允许重启 GPU 主机 <span class="gpu-chip warn">高风险</span></div>' +
            '<div class="gpu-tg-desc">Windows 主机远程重启门禁，默认关闭。需三端同时开启并在服务端勾选风险确认。</div></div>' +
          '</label>' +
        '</div>'
      : '<div style="margin-bottom:13px"><div class="gpu-field"><label for="gpuGwEnrollToken">一次性 GPU 网关接入码（由服务端「矿场管理 → Windows GPU 主机 → 网关与模板」生成）</label>' +
        '<div class="gpu-gw-form"><input id="gpuGwEnrollToken" class="mono" autocomplete="off" placeholder="粘贴服务端生成的一次性 GPU 网关接入码 (gct_...)" style="min-width:260px;flex:1" />' +
        '<button type="button" class="btn-primary btn-sm" id="gpuGwEnrollBtn">纳管 GPU 网关</button></div></div></div>';

    var gwRiskBadge = (st.allow_tuning || st.allow_host_reboot)
      ? '<span class="badge b-warn">⚠ 高风险项已开启</span>'
      : '<span class="badge b-gray">调参 / 重启关闭</span>';

    var card1 = '<section class="gpu-card gpu-ca-card">' +
      '<div class="gpu-ca-head">' +
        '<div><div class="gpu-ca-title">服务端 GPU 网关接入与安全门禁' + (ver ? ' · ' + esc(ver) : '') + '</div>' +
        '<div class="gpu-ca-desc">通过既有加密 Mux Target 0 与服务端 GPUControlHub 通信；负责上报已配对 GPU 主机库存、保存站点本地加密模板并转发远控任务。钱包、矿池密码与局域网主机令牌仅留本机（0600），绝不上传服务端。</div></div>' +
        '<div style="display:flex;gap:6px;flex-wrap:wrap;flex:0 0 auto">' +
          '<span class="badge ' + (st.enrolled ? 'b-green' : 'b-gray') + '">' + (st.enrolled ? '● 已纳管' : '未纳管') + '</span>' +
          '<span class="badge ' + (st.enabled ? 'b-blue' : 'b-gray') + '">' + (st.enabled ? 'GPU 网关已启用' : 'GPU 网关已关闭') + '</span>' +
          gwRiskBadge +
        '</div></div>' +
      (st.last_error ? '<div class="gpu-gw-error">最近错误：' + esc(st.last_error) + '</div>' : '') +
      enrollOrInfoHtml +
      '<div class="gpu-tpl-panel">' +
        '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">' +
          '<div style="font-size:14px;font-weight:750">站点本地 GPU 矿池模板 <span style="font-size:11.5px;font-weight:500;color:var(--muted);margin-left:6px">共 ' + tpls.length + ' 个 · 钱包与密码仅留本机，服务端仅见模板名称与脱敏矿池</span></div>' +
          '<div style="display:flex;gap:6px">' +
            '<button type="button" class="btn-primary btn-sm" id="gpuTplSave">' + (templateEdit ? '更新本地模板' : '＋ 保存本地模板') + '</button>' +
            (templateEdit ? '<button type="button" class="btn-sm" id="gpuTplCancel">取消编辑</button>' : '') +
          '</div>' +
        '</div>' +
        (templateEdit ? '<div class="gpu-edit-hint">正在编辑本地模板 <b class="mono">' + esc(templateEdit.template_id) + '</b>：矿池地址、钱包/用户名、密码不会回显，留空保持原值，填写则覆盖；未编辑的其余备用矿池会保留。</div>' : '') +
        '<div class="gpu-tpl-grid-5">' +
          '<div class="gpu-field"><label for="gpuTplName">模板名称 *</label><input id="gpuTplName" value="' + esc(templateEdit ? templateEdit.name : '') + '" placeholder="例：ERG 主池（SRBMiner）" /></div>' +
          '<div class="gpu-field"><label for="gpuTplKind">挖矿软件</label><select id="gpuTplKind"><option value="xmrig"' + (templateEdit && templateEdit.miner_kind === 'xmrig' ? ' selected' : '') + '>XMRig</option><option value="srb"' + ((!templateEdit || templateEdit.miner_kind === 'srb') ? ' selected' : '') + '>SRBMiner-MULTI</option></select></div>' +
          '<div class="gpu-field"><label for="gpuTplCoin">币种</label><input id="gpuTplCoin" value="' + esc(templateEdit ? templateEdit.coin : '') + '" placeholder="ERG / XMR" /></div>' +
          '<div class="gpu-field"><label for="gpuTplAlgo">算法</label><input id="gpuTplAlgo" class="mono" value="' + esc(templateEdit ? templateEdit.algo : '') + '" placeholder="autolykos2 / rx/0" /></div>' +
          '<div class="gpu-field"><label for="gpuTplBackend">GPU 后端</label><select id="gpuTplBackend"><option value="">GPU 后端自动</option><option value="cuda"' + (templateEdit && templateEdit.gpu_backend === 'cuda' ? ' selected' : '') + '>CUDA</option><option value="opencl"' + (templateEdit && templateEdit.gpu_backend === 'opencl' ? ' selected' : '') + '>OpenCL</option><option value="hip"' + (templateEdit && templateEdit.gpu_backend === 'hip' ? ' selected' : '') + '>HIP</option><option value="cpu"' + (templateEdit && templateEdit.gpu_backend === 'cpu' ? ' selected' : '') + '>CPU</option></select></div>' +
        '</div>' +
        '<div class="gpu-tpl-grid-3">' +
          '<div class="gpu-field"><label for="gpuTplUrl">矿池地址 *</label><input id="gpuTplUrl" class="mono" placeholder="' + esc(templateEdit ? ('留空保持原值' + (templateEdit.pool_host ? '：' + templateEdit.pool_host : '')) : 'stratum+tcp://erg.f2pool.com:7200') + '" /></div>' +
          '<div class="gpu-field"><label for="gpuTplUser">钱包 / 用户名</label><input id="gpuTplUser" class="mono" placeholder="' + esc(templateEdit ? ('留空保持原值' + (templateEdit.user_masked ? '：' + templateEdit.user_masked : '')) : 'wallet.{host_name}') + '" /></div>' +
          '<div class="gpu-field"><label for="gpuTplPass">矿池密码（只写不回显）</label><input id="gpuTplPass" type="password" autocomplete="off" placeholder="' + esc(templateEdit ? (templateEdit.has_pass ? '已设置，留空保持原值；填写则覆盖' : '留空保持原值；填写则覆盖') : '留空表示无密码') + '" /></div>' +
        '</div>' +
        tplCardsHtml +
      '</div>' +
      '<div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap">' +
        '<div style="display:flex;gap:8px;flex-wrap:wrap">' +
          '<button type="button" class="btn-sm" id="gpuGwRefreshBtn">↻ 刷新接入状态</button>' +
          (st.enrolled ? '<button type="button" class="btn-sm btn-danger" id="gpuGwUnenroll">解除网关纳管（保留本地模板与配对）</button>' : '') +
        '</div>' +
        '<span style="font-size:11.5px;color:var(--muted)">安全说明：仅在本地 data\\ 存 Ed25519 私钥、主机令牌与模板凭据（0600）。</span>' +
      '</div></section>';

    var remaining = 0;
    if (ns.pairing_window_until_ts) remaining = Math.max(0, Math.round(Number(ns.pairing_window_until_ts) - Date.now() / 1000));
    var pairWindowLabel = remaining > 0 ? ('配对窗口开启中（剩余 ' + remaining + ' 秒）· 点击关闭') : '开启 2 分钟配对窗口';
    var nodeBadge = ns.enabled
      ? (ns.running ? '<span class="badge b-green">运行中 · ' + esc(ns.listen || '') + '</span>' : '<span class="badge b-warn">已启用未运行</span>')
      : '<span class="badge b-gray">未启用</span>';
    var mf = ensureMinerForm();
    var editingMiner = mf.editIndex >= 0;

    var card2 = '<section class="gpu-card gpu-ca-card">' +
      '<div class="gpu-ca-head">' +
        '<div><div class="gpu-ca-title">本机 GPU 主机（内嵌 Agent）与矿工实例 ' + nodeBadge + '</div>' +
        '<div class="gpu-ca-desc">仅当本机装有独立显卡并需要挖矿时启用；启用后会自动登记到本机网关，也可被同局域网其他网关通过 6 位码安全配对，无需单独安装 gpu-agent.exe。纯网关机可保持关闭。</div></div>' +
        '<label class="gpu-node-enable"><input type="checkbox" id="gpuNodeEnabled"' + (ns.enabled ? ' checked' : '') + ' /><span>启用本机 GPU 主机</span></label>' +
      '</div>' +
      (ns.last_error ? '<div class="gpu-gw-error">本机节点错误：' + esc(ns.last_error) + '</div>' : '') +
      (ns.pending_pairings && ns.pending_pairings.length ? renderPendingPairings(ns) : '') +
      '<div class="gpu-node-config-bar">' +
        '<div class="gpu-field"><label for="gpuNodeDisp">本机显示名称</label><input id="gpuNodeDisp" value="' + esc(d.display_name || '') + '" placeholder="本机 GPU 主机" maxlength="64" /></div>' +
        '<div class="gpu-field"><label for="gpuNodeListen">局域网监听地址</label><input id="gpuNodeListen" class="mono" value="' + esc(d.listen || '') + '" placeholder="0.0.0.0:43600" /></div>' +
        '<label class="gpu-inline-check"><input type="checkbox" id="gpuNodeAllowTuning"' + (d.allow_tuning ? ' checked' : '') + ' /><span>允许本机调参</span></label>' +
        '<label class="gpu-inline-check"><input type="checkbox" id="gpuNodeAllowReboot"' + (d.allow_host_reboot ? ' checked' : '') + ' /><span>允许本机重启</span></label>' +
        '<div style="display:flex;gap:7px;flex-wrap:wrap">' +
          '<button type="button" class="btn-primary btn-sm" id="gpuNodeSaveCfg">保存本机配置</button>' +
          '<button type="button" class="btn-soft btn-sm" id="gpuNodePairWindow">' + esc(pairWindowLabel) + '</button>' +
        '</div>' +
      '</div>' +
      '<div class="gpu-mini-table-wrap">' +
        '<div class="gpu-mini-table-head"><span>本机矿工实例 <span style="font-size:11.5px;font-weight:500;color:var(--muted);margin-left:6px">共 ' + (d.miners || []).length + ' 个 · 钱包与矿池请在上方的站点本地模板配置</span></span></div>' +
        '<div class="gpu-gw-table-wrap" style="margin:0"><table><thead><tr><th>miner_id</th><th>软件类型</th><th>显示名称</th><th>可执行程序路径</th><th>摘要接口</th><th>操作</th></tr></thead><tbody>' +
          renderMinerRows(d.miners) +
        '</tbody></table></div>' +
        '<div style="padding:12px 14px;border-top:1px solid var(--line)">' +
          (editingMiner ? '<div class="gpu-edit-hint">正在编辑矿工实例 <b class="mono">' + esc(mf.miner_id) + '</b>：修改后点击「更新矿工实例」原地保存；修改 miner_id 时不能与其他实例重复。</div>' : '') +
          '<div class="gpu-node-miner-form">' +
            '<input id="gpuNodeMinerId" value="' + esc(mf.miner_id) + '" placeholder="miner_id，如 srb-main" class="mono">' +
            '<select id="gpuNodeMinerKind"><option value="srb"' + (mf.kind === 'srb' ? ' selected' : '') + '>SRBMiner-MULTI</option><option value="xmrig"' + (mf.kind === 'xmrig' ? ' selected' : '') + '>XMRig</option></select>' +
            '<input id="gpuNodeMinerName" value="' + esc(mf.name) + '" placeholder="显示名称（可选）">' +
            '<input id="gpuNodeMinerExe" value="' + esc(mf.exe_path) + '" placeholder="exe_path 绝对路径，如 C:\\miners\\SRBMiner-MULTI.exe" class="mono">' +
            '<input id="gpuNodeMinerWork" value="' + esc(mf.work_dir) + '" placeholder="work_dir 工作目录（可选，留空默认取软件所在目录）" class="mono">' +
            '<input id="gpuNodeMinerCfg" value="' + esc(mf.config_path) + '" placeholder="config_path（可选，默认工作目录\\config.json）" class="mono">' +
            '<input id="gpuNodeMinerApi" value="' + esc(mf.api_url) + '" placeholder="api_url（可选，SRBMiner/XMRig 汇总接口）" class="mono">' +
            '<textarea id="gpuNodeMinerArgs" rows="2" placeholder="附加启动参数（可选，勿填钱包/矿池/密码，请在站点网关本地模板配置）&#10;示例：--disable-cpu --api-enable --api-port 21550（空格或换行分隔，含空格路径请加引号）">' + esc(mf.args_text) + '</textarea>' +
            '<button type="button" class="btn-primary btn-sm" id="gpuNodeMinerAdd">' + (editingMiner ? '更新矿工实例' : '＋ 添加矿工实例') + '</button>' +
            (editingMiner ? '<button type="button" class="btn-sm" id="gpuNodeMinerCancel">取消编辑</button>' : '') +
          '</div>' +
        '</div>' +
      '</div></section>';

    return '<div class="gpu-settings-stack">' + card1 + card2 + '</div>';
  }

  /* ===== Modals (Host Detail, Manual Add Host, Column Settings) ===== */
  function renderModals(analyzed) {
    var html = '';
    if (detailHostId) {
      var item = null;
      for (var i = 0; i < analyzed.length; i++) {
        if (analyzed[i].raw.host_id === detailHostId) { item = analyzed[i]; break; }
      }
      if (item) {
        var tel = item.tel || {};
        var gpus = Array.isArray(tel.gpus) ? tel.gpus : [];
        var miners = Array.isArray(tel.miners) ? tel.miners : [];
        var gpuRows = gpus.length ? gpus.map(function (g) {
          return '<tr><td class="mono">' + esc(g.device_id) + '</td><td>' + esc((g.vendor ? g.vendor + ' ' : '') + (g.model || '-')) + (g.vram_mb ? ' (' + Math.round(g.vram_mb / 1024) + 'G)' : '') + '</td>' +
            '<td class="nums">' + (g.temp_c != null ? Math.round(g.temp_c) + '°C' : '—') + '</td>' +
            '<td class="nums">' + (g.fan_pct != null ? Math.round(g.fan_pct) + '%' : '—') + '</td>' +
            '<td class="nums">' + (g.power_w != null ? Math.round(g.power_w) + 'W' + (g.power_limit_w ? '/' + Math.round(g.power_limit_w) + 'W' : '') : '—') + '</td>' +
            '<td class="nums">' + (g.util_pct != null ? Math.round(g.util_pct) + '%' : '—') + '</td>' +
            '<td class="nums">' + (g.core_clock_mhz ? Math.round(g.core_clock_mhz) : '—') + ' / ' + (g.mem_clock_mhz ? Math.round(g.mem_clock_mhz) : '—') + ' MHz</td></tr>';
        }).join('') : '<tr><td colspan="7" style="text-align:center;color:var(--muted);padding:14px">暂无逐卡遥测数据（点击「刷新全部」采集）</td></tr>';
        var minerRows = miners.length ? miners.map(function (m) {
          var pool = (m.pool_summary && m.pool_summary.pool_host_masked) ? m.pool_summary.pool_host_masked : '—';
          var shares = (m.accepted_shares != null || m.rejected_shares != null) ? ((m.accepted_shares || 0) + ' / ' + (m.rejected_shares || 0)) : '—';
          return '<tr><td class="mono">' + esc(m.miner_id) + '</td><td>' + esc(m.kind === 'srb' ? 'SRBMiner-MULTI' : (m.kind === 'xmrig' ? 'XMRig' : m.kind)) + '</td>' +
            '<td>' + (m.running ? '<span class="badge b-green">运行中</span>' : '<span class="badge b-red">已停止</span>') + '</td>' +
            '<td class="mono">' + esc(m.algorithm || '—') + '</td><td class="nums">' + esc(m.hashrate_hs != null ? fmtHash(m.hashrate_hs) : '—') + '</td>' +
            '<td class="nums">' + esc(shares) + '</td><td>' + esc(m.active_template_name || '—') + ' <span class="mono" style="color:var(--muted)">' + esc(pool) + '</span></td></tr>';
        }).join('') : '<tr><td colspan="7" style="text-align:center;color:var(--muted);padding:14px">尚未配置或未上报矿工实例</td></tr>';
        html += '<div class="modal-mask" id="gpuDetailModal"><div class="sheet" style="max-width:860px;max-height:88vh;overflow:auto">' +
          '<div class="card-head"><div><div class="card-title">' + esc(item.name) + (item.local ? ' <span class="gpu-local-tag">本机</span>' : '') + '</div>' +
          '<div class="stat-label mono" style="margin-top:3px">' + esc(item.raw.host_id) + ' · ' + esc(item.addr) + '</div></div>' +
          '<button type="button" class="btn-sm" id="gpuDetailCloseBtn">关闭</button></div>' +
          '<div class="gpu-detail-grid">' +
            '<div class="gpu-detail-kv"><span>状态</span><b>' + esc(item.statusLabel) + '</b></div>' +
            '<div class="gpu-detail-kv"><span>系统 / Agent</span><b>' + esc((tel.os_version || 'Windows') + (tel.agent_version ? ' · v' + tel.agent_version : '')) + '</b></div>' +
            '<div class="gpu-detail-kv"><span>运行时间 / 最近在线</span><b class="nums">' + esc(fmtDur(tel.uptime_sec) + ' · ' + (item.raw.last_seen_ts ? fmtStamp(item.raw.last_seen_ts) : '—')) + '</b></div>' +
          '</div>' +
          '<div style="font-size:13px;font-weight:700;margin:8px 0 6px">逐卡遥测（只读）</div>' +
          '<div class="gpu-gw-table-wrap"><table><thead><tr><th>GPU</th><th>型号 / 显存</th><th>温度</th><th>风扇</th><th>功耗 / 上限</th><th>利用率</th><th>核心 / 显存频率</th></tr></thead><tbody>' + gpuRows + '</tbody></table></div>' +
          '<div style="font-size:13px;font-weight:700;margin:10px 0 6px">矿工实例明细（启停/调参请在服务端后台执行）</div>' +
          '<div class="gpu-gw-table-wrap"><table><thead><tr><th>ID</th><th>软件</th><th>状态</th><th>算法</th><th>算力</th><th>A / R</th><th>模板 / 脱敏矿池</th></tr></thead><tbody>' + minerRows + '</tbody></table></div>' +
          '</div></div>';
      }
    }
    if (manualModalOpen) {
      html += '<div class="modal-mask" id="gpuManualModal"><div class="sheet" style="max-width:480px">' +
        '<div class="card-head"><div><div class="card-title">手动添加 GPU 主机</div>' +
        '<div class="stat-label" style="margin-top:3px">兼容独立 aerotunnel-gpu-agent.exe 或固定令牌主机；令牌只写不回显。</div></div>' +
        '<button type="button" class="btn-sm" id="gpuManualCloseBtn">关闭</button></div>' +
        '<div class="field"><label for="gpuHostAddr">主机地址（IP:端口，默认 43600）</label><input id="gpuHostAddr" class="mono" placeholder="192.168.10.61:43600" /></div>' +
        '<div class="field"><label for="gpuHostToken">主机共享令牌（只写不回显）</label><input id="gpuHostToken" type="password" autocomplete="off" placeholder="输入 32-256 位共享令牌" /></div>' +
        '<div class="field"><label for="gpuHostName">显示名称（可选）</label><input id="gpuHostName" placeholder="例：GPU-RIG-01" maxlength="64" /></div>' +
        '<div class="row" style="justify-content:flex-end;gap:8px;margin-top:12px">' +
          '<button type="button" class="btn-sm" id="gpuManualCancelBtn">取消</button>' +
          '<button type="button" class="btn-primary btn-sm" id="gpuHostAdd">添加并测试主机</button>' +
        '</div></div></div>';
    }
    if (colsModalOpen) {
      var colItems = GPU_COL_DEFS.map(function (c) {
        return '<label style="display:flex;align-items:center;gap:8px;padding:7px 9px;border:1px solid var(--line);border-radius:9px;background:var(--panel-2);cursor:pointer">' +
          '<input type="checkbox" data-gpu-col-toggle="' + esc(c.key) + '"' + (visibleCols[c.key] ? ' checked' : '') + ' style="width:15px;height:15px;margin:0;accent-color:var(--accent)" />' +
          '<span style="font-size:12.5px;font-weight:600">' + esc(c.label) + '</span></label>';
      }).join('');
      html += '<div class="modal-mask" id="gpuColsModal"><div class="sheet" style="max-width:440px">' +
        '<div class="card-head"><div class="card-title">GPU 列表列设置</div><button type="button" class="btn-sm" id="gpuColsCloseBtn">关闭</button></div>' +
        '<div style="display:grid;grid-template-columns:1fr 1fr;gap:8px;margin:10px 0 14px">' + colItems + '</div>' +
        '<div class="row" style="justify-content:space-between">' +
          '<button type="button" class="btn-sm" id="gpuColsResetBtn">恢复默认列</button>' +
          '<button type="button" class="btn-primary btn-sm" id="gpuColsDoneBtn">完成</button>' +
        '</div></div></div>';
    }
    return html;
  }

  function updateNodePairWindowLabel(el) {
    if (!el || !nodeStatus) return;
    var btn = el.querySelector('#gpuNodePairWindow');
    if (!btn) return;
    var remaining = 0;
    if (nodeStatus.pairing_window_until_ts) {
      remaining = Math.max(0, Math.round(Number(nodeStatus.pairing_window_until_ts) - Date.now() / 1000));
    }
    btn.textContent = remaining > 0
      ? ('配对窗口开启中（剩余 ' + remaining + ' 秒）· 点击关闭')
      : '开启 2 分钟配对窗口';
  }

  function render() {
    updateGpuHeaderBadges();
    var el = ensureRoot();
    if (!el) return;
    if (!nodeDraft) nodeDraft = draftFromNode(nodeStatus || {});
    if (!nodeDraftDirty && nodeStatus) nodeDraft = draftFromNode(nodeStatus);

    var rawHosts = (gatewayStatus && Array.isArray(gatewayStatus.hosts)) ? gatewayStatus.hosts : [];
    var analyzed = rawHosts.map(analyzeHost);
    var body = activeSubTab === 'settings'
      ? (gatewayStatus || nodeStatus ? renderSettingsTab() : '<p class="stat-label">正在读取 GPU 网关与本机节点设置…</p>')
      : (gatewayStatus ? renderMinersTab(analyzed) : '<p class="stat-label">正在读取 GPU 矿机列表…</p>');
    var html = renderSubTabs(analyzed) + body + renderModals(analyzed);
    if (el.__gpuRenderedHtml !== html) {
      el.innerHTML = html;
      el.__gpuRenderedHtml = html;
      bindActions(el);
    }
    updateNodePairWindowLabel(el);
  }

  function startPairPoll(requestId) {
    var seq = ++pairPollSeq;
    function tick() {
      if (seq !== pairPollSeq || !pairState || pairState.request_id !== requestId) return;
      apiCall('/api/gpu-gateway/pair/status?request_id=' + encodeURIComponent(requestId)).then(function (res) {
        if (seq !== pairPollSeq) return;
        if (res && res.pair) {
          pairState = res.pair;
          if (pairState.state === 'paired') discoveredHosts = null;
          render();
          if (pairState.state === 'waiting') { setTimeout(tick, 900); return; }
          if (pairState.state === 'paired') {
            toastMsg('GPU 主机配对成功');
            refreshHosts();
            setTimeout(function () { if (pairState && pairState.request_id === requestId) { pairState = null; refresh(true); } }, 3500);
          }
        }
      }).catch(function (e) {
        if (seq !== pairPollSeq) return;
        pairState = { request_id: requestId, state: 'failed', error: (e && e.message) || '配对查询失败' };
        render();
      });
    }
    setTimeout(tick, 500);
  }

  function saveNodeConfig(el, after) {
    syncDraftFromDom(el);
    return apiCall('/api/gpu-node/config', 'POST', nodeDraft).then(function () {
      nodeDraftDirty = false;
      toastMsg(after || '本机 GPU 主机配置已保存');
      return refresh(true);
    });
  }

  function setSubTab(next) {
    var el = ensureRoot();
    if (el && activeSubTab === 'settings') {
      syncDraftFromDom(el);
      syncMinerFormFromDom(el);
      syncTemplateFormFromDom(el);
    }
    activeSubTab = next === 'settings' ? 'settings' : 'miners';
    render();
  }

  function refreshHosts() {
    if (refreshHostsBusy) return Promise.resolve();
    refreshHostsBusy = true;
    render();
    return apiCall('/api/gpu-gateway/hosts/refresh', 'POST', {}).then(function (res) {
      refreshHostsBusy = false;
      if (res && res.status) gatewayStatus = res.status;
      return apiCall('/api/gpu-node/status').then(function (nr) {
        if (nr && nr.status) nodeStatus = nr.status;
      }).catch(function () {}).then(function () {
        render();
        toastMsg('已刷新局域网 GPU 主机遥测');
      });
    }).catch(function (e) {
      refreshHostsBusy = false;
      render();
      showError(e);
    });
  }

  function bindActions(el) {
    el.querySelectorAll('[data-gpu-sub]').forEach(function (b) {
      b.onclick = function () { setSubTab(b.getAttribute('data-gpu-sub')); };
    });
    var jumpSet = el.querySelector('#gpuJumpSettingsBtn');
    if (jumpSet) jumpSet.onclick = function () { setSubTab('settings'); };

    el.querySelectorAll('[data-gpu-kind]').forEach(function (b) {
      b.onclick = function () { filterKind = b.getAttribute('data-gpu-kind') || 'all'; render(); };
    });
    el.querySelectorAll('[data-gpu-triage]').forEach(function (b) {
      b.onclick = function () {
        var st = b.getAttribute('data-gpu-triage') || 'all';
        filterStatus = filterStatus === st ? 'all' : st;
        render();
      };
    });
    var mobKind = el.querySelector('#gpuMobKindSelect');
    if (mobKind) mobKind.onchange = function () { filterKind = mobKind.value || 'all'; render(); };
    var stSel = el.querySelector('#gpuHostStatusFilter');
    if (stSel) stSel.onchange = function () { filterStatus = stSel.value || 'all'; render(); };
    var srch = el.querySelector('#gpuHostSearch');
    if (srch) {
      srch.addEventListener('input', function () {
        searchQuery = srch.value || '';
        var pos = srch.selectionStart;
        render();
        var nextIn = ensureRoot() && ensureRoot().querySelector('#gpuHostSearch');
        if (nextIn) {
          nextIn.focus();
          try { nextIn.setSelectionRange(pos, pos); } catch (e) {}
        }
      });
    }

    var scanBtn = el.querySelector('#gpuScanBtn');
    if (scanBtn) scanBtn.onclick = function () {
      scanBusy = true;
      discoveredHosts = null;
      render();
      apiCall('/api/gpu-gateway/discover', 'POST', {}).then(function (res) {
        scanBusy = false;
        discoveredHosts = (res && res.hosts) || [];
        toastMsg(discoveredHosts.length ? ('发现 ' + discoveredHosts.length + ' 台 GPU 主机') : '未发现可配对的 GPU 主机');
        render();
      }).catch(function (e) {
        scanBusy = false;
        render();
        showError(e);
      });
    };
    var scanClose = el.querySelector('#gpuScanCloseBtn');
    if (scanClose) scanClose.onclick = function () { discoveredHosts = null; render(); };

    var refHostsBtn = el.querySelector('#gpuRefreshHostsBtn');
    if (refHostsBtn) refHostsBtn.onclick = function () { refreshHosts(); };

    var manualOpen = el.querySelector('#gpuManualAddOpenBtn');
    if (manualOpen) manualOpen.onclick = function () { manualModalOpen = true; render(); };
    var manualClose = el.querySelector('#gpuManualCloseBtn');
    if (manualClose) manualClose.onclick = function () { manualModalOpen = false; render(); };
    var manualCancel = el.querySelector('#gpuManualCancelBtn');
    if (manualCancel) manualCancel.onclick = function () { manualModalOpen = false; render(); };
    var manualMask = el.querySelector('#gpuManualModal');
    if (manualMask) manualMask.addEventListener('click', function (ev) { if (ev.target === manualMask) { manualModalOpen = false; render(); } });

    var colsOpen = el.querySelector('#gpuColsBtn');
    if (colsOpen) colsOpen.onclick = function () { colsModalOpen = true; render(); };
    var colsClose = el.querySelector('#gpuColsCloseBtn');
    if (colsClose) colsClose.onclick = function () { colsModalOpen = false; render(); };
    var colsDone = el.querySelector('#gpuColsDoneBtn');
    if (colsDone) colsDone.onclick = function () { colsModalOpen = false; render(); };
    var colsReset = el.querySelector('#gpuColsResetBtn');
    if (colsReset) colsReset.onclick = function () {
      GPU_COL_DEFS.forEach(function (c) { visibleCols[c.key] = c.defaultOn; });
      render();
    };
    var colsMask = el.querySelector('#gpuColsModal');
    if (colsMask) colsMask.addEventListener('click', function (ev) { if (ev.target === colsMask) { colsModalOpen = false; render(); } });
    el.querySelectorAll('[data-gpu-col-toggle]').forEach(function (chk) {
      chk.onchange = function () {
        var k = chk.getAttribute('data-gpu-col-toggle');
        if (k) visibleCols[k] = !!chk.checked;
        render();
      };
    });

    el.querySelectorAll('[data-gpu-host-detail]').forEach(function (b) {
      b.onclick = function () { detailHostId = b.getAttribute('data-gpu-host-detail') || ''; render(); };
    });
    var detClose = el.querySelector('#gpuDetailCloseBtn');
    if (detClose) detClose.onclick = function () { detailHostId = ''; render(); };
    var detMask = el.querySelector('#gpuDetailModal');
    if (detMask) detMask.addEventListener('click', function (ev) { if (ev.target === detMask) { detailHostId = ''; render(); } });

    el.querySelectorAll('[data-gpu-pair]').forEach(function (b) {
      b.onclick = function () {
        var addr = b.getAttribute('data-gpu-pair');
        var name = b.getAttribute('data-gpu-pair-name') || '';
        b.disabled = true;
        apiCall('/api/gpu-gateway/pair', 'POST', { addr: addr, display_name: name }).then(function (res) {
          pairState = (res && res.pair) || null;
          render();
          if (pairState && pairState.request_id) startPairPoll(pairState.request_id);
        }).catch(function (e) { showError(e); render(); });
      };
    });

    var ha = el.querySelector('#gpuHostAdd');
    if (ha) ha.onclick = function () {
      apiCall('/api/gpu-gateway/hosts', 'POST', {
        addr: el.querySelector('#gpuHostAddr').value.trim(),
        token: el.querySelector('#gpuHostToken').value.trim(),
        display_name: el.querySelector('#gpuHostName').value.trim()
      }).then(function () {
        manualModalOpen = false;
        toastMsg('GPU 主机已配对');
        return refresh(true);
      }).catch(showError);
    };

    el.querySelectorAll('[data-gpu-host-test]').forEach(function (b) {
      b.onclick = function () {
        apiCall('/api/gpu-gateway/hosts/test', 'POST', { host_id: b.getAttribute('data-gpu-host-test') }).then(function () {
          toastMsg('主机连通性测试通过');
          return refresh(true);
        }).catch(showError);
      };
    });
    el.querySelectorAll('[data-gpu-host-del]').forEach(function (b) {
      b.onclick = function () {
        if (!window.confirm('确认移除该 GPU 主机配对？')) return;
        var id = b.getAttribute('data-gpu-host-del');
        apiCall('/api/gpu-gateway/hosts/delete', 'POST', { host_id: id }).then(function () {
          if (detailHostId === id) detailHostId = '';
          toastMsg('已移除 GPU 主机');
          return refresh(true);
        }).catch(showError);
      };
    });

    // Settings Tab: Gateway Controls
    var en = el.querySelector('#gpuGwEnabled');
    if (en) en.onchange = function () { apiCall('/api/gpu-gateway/enabled', 'POST', { enabled: en.checked }).then(function () { toastMsg(en.checked ? 'GPU 网关已启用' : 'GPU 网关已关闭'); return refresh(true); }).catch(function (e) { en.checked = !en.checked; showError(e); }); };
    var tu = el.querySelector('#gpuGwTuning');
    if (tu) tu.onchange = function () { apiCall('/api/gpu-gateway/tuning-enabled', 'POST', { enabled: tu.checked }).then(function () { toastMsg(tu.checked ? '已开启本地 GPU 调参门禁' : '已关闭本地 GPU 调参门禁'); return refresh(true); }).catch(function (e) { tu.checked = !tu.checked; showError(e); }); };
    var rb = el.querySelector('#gpuGwReboot');
    if (rb) rb.onchange = function () { apiCall('/api/gpu-gateway/host-reboot-enabled', 'POST', { enabled: rb.checked }).then(function () { toastMsg(rb.checked ? '已开启本地 GPU 主机重启门禁' : '已关闭本地 GPU 主机重启门禁'); return refresh(true); }).catch(function (e) { rb.checked = !rb.checked; showError(e); }); };
    var po = el.querySelector('#gpuGwPoll');
    if (po) po.onchange = function () { apiCall('/api/gpu-gateway/poll-interval', 'POST', { seconds: Number(po.value) }).then(function () { toastMsg('轮询间隔已更新'); return refresh(true); }).catch(showError); };
    var un = el.querySelector('#gpuGwUnenroll');
    if (un) un.onclick = function () {
      if (!window.confirm('确认解除 GPU 网关纳管？本地模板和主机配对会保留。')) return;
      apiCall('/api/gpu-gateway/unenroll', 'POST', {}).then(function () { toastMsg('已解除 GPU 网关纳管'); return refresh(true); }).catch(showError);
    };
    var eb = el.querySelector('#gpuGwEnrollBtn');
    if (eb) eb.onclick = function () {
      var tokEl = el.querySelector('#gpuGwEnrollToken');
      apiCall('/api/gpu-gateway/enroll', 'POST', { token: tokEl ? tokEl.value.trim() : '' }).then(function () {
        if (tokEl) tokEl.value = '';
        toastMsg('GPU 网关纳管成功');
        return refresh(true);
      }).catch(showError);
    };
    var gwRef = el.querySelector('#gpuGwRefreshBtn');
    if (gwRef) gwRef.onclick = function () { refresh(true).then(function () { toastMsg('已刷新 GPU 网关与节点状态'); }); };

    // Settings Tab: Templates
    el.querySelectorAll('[data-gpu-tpl-edit]').forEach(function (b) {
      b.onclick = function () {
        var id = b.getAttribute('data-gpu-tpl-edit');
        var list = (gatewayStatus && gatewayStatus.templates) || [];
        var t = null;
        for (var i = 0; i < list.length; i++) {
          if (list[i].template_id === id) { t = list[i]; break; }
        }
        if (!t) { toastMsg('模板不存在', true); return; }
        templateEdit = {
          template_id: t.template_id, threads: Number(t.threads || 0),
          name: t.name || '', miner_kind: t.miner_kind || 'xmrig', coin: t.coin || '',
          algo: t.algo || '', gpu_backend: t.gpu_backend || '',
          pool_host: (t.pool_hosts || [])[0] || '',
          user_masked: (t.pool_users_masked || [])[0] || '',
          has_pass: !!t.has_pass
        };
        render();
        var nameInput = ensureRoot() && ensureRoot().querySelector('#gpuTplName');
        if (nameInput) { try { nameInput.focus(); nameInput.scrollIntoView({ block: 'nearest' }); } catch (e) {} }
      };
    });
    ['gpuTplName', 'gpuTplCoin', 'gpuTplAlgo', 'gpuTplKind', 'gpuTplBackend'].forEach(function (id) {
      var f = el.querySelector('#' + id);
      if (!f) return;
      f.addEventListener('input', function () { syncTemplateFormFromDom(el); });
      f.addEventListener('change', function () { syncTemplateFormFromDom(el); });
    });
    var ts = el.querySelector('#gpuTplSave');
    if (ts) ts.onclick = function () {
      syncTemplateFormFromDom(el);
      var te = templateEdit;
      var payload = {
        name: el.querySelector('#gpuTplName').value.trim(),
        miner_kind: el.querySelector('#gpuTplKind').value,
        coin: el.querySelector('#gpuTplCoin').value.trim(),
        algo: el.querySelector('#gpuTplAlgo').value.trim(),
        gpu_backend: el.querySelector('#gpuTplBackend').value,
        pools: [{
          url: el.querySelector('#gpuTplUrl').value.trim(),
          user: el.querySelector('#gpuTplUser').value.trim(),
          pass: el.querySelector('#gpuTplPass').value
        }]
      };
      if (te && te.template_id) {
        payload.template_id = te.template_id;
        payload.threads = te.threads || 0;
        payload.pools[0].keep_if_empty = true;
      }
      apiCall('/api/gpu-gateway/templates', 'POST', payload).then(function () {
        toastMsg(te && te.template_id ? '本地模板已更新' : '本地模板已保存');
        templateEdit = null;
        return refresh(true);
      }).catch(showError);
    };
    var tc = el.querySelector('#gpuTplCancel');
    if (tc) tc.onclick = function () { templateEdit = null; render(); };
    el.querySelectorAll('[data-gpu-tpl-del]').forEach(function (b) {
      b.onclick = function () {
        var delId = b.getAttribute('data-gpu-tpl-del');
        if (templateEdit && templateEdit.template_id === delId) templateEdit = null;
        apiCall('/api/gpu-gateway/templates/delete', 'POST', { template_id: delId }).then(function () {
          toastMsg('本地模板已删除');
          return refresh(true);
        }).catch(showError);
      };
    });

    // Settings Tab: Embedded Local GPU Node
    var nodeToggle = el.querySelector('#gpuNodeEnabled');
    if (nodeToggle) nodeToggle.onchange = function () {
      apiCall('/api/gpu-node/enabled', 'POST', { enabled: nodeToggle.checked }).then(function () {
        toastMsg(nodeToggle.checked ? '本机 GPU 主机已启用' : '本机 GPU 主机已关闭');
        return refresh(true);
      }).catch(function (e) { nodeToggle.checked = !nodeToggle.checked; showError(e); });
    };
    var nodeSave = el.querySelector('#gpuNodeSaveCfg');
    if (nodeSave) nodeSave.onclick = function () { saveNodeConfig(el).catch(showError); };
    var nodeWindow = el.querySelector('#gpuNodePairWindow');
    if (nodeWindow) nodeWindow.onclick = function () {
      var active = nodeStatus && nodeStatus.pairing_window_until_ts && Number(nodeStatus.pairing_window_until_ts) > Date.now() / 1000;
      apiCall('/api/gpu-node/pairing-window', 'POST', { seconds: active ? 0 : 120 }).then(function () {
        toastMsg(active ? '配对窗口已关闭' : '配对窗口已开启（2 分钟内新网关配对免确认）');
        return refresh(true);
      }).catch(showError);
    };
    ['gpuNodeDisp', 'gpuNodeListen', 'gpuNodeAllowTuning', 'gpuNodeAllowReboot'].forEach(function (id) {
      var f = el.querySelector('#' + id);
      if (f) {
        f.addEventListener('input', function () { nodeDraftDirty = true; syncDraftFromDom(el); });
        f.addEventListener('change', function () { nodeDraftDirty = true; syncDraftFromDom(el); });
      }
    });
    function persistNodeDraft(okMsg, prevMiners, prevForm) {
      return apiCall('/api/gpu-node/config', 'POST', nodeDraft).then(function () {
        nodeDraftDirty = false;
        minerForm = emptyMinerForm();
        toastMsg(okMsg);
        return refresh(true);
      }).catch(function (e) {
        nodeDraft.miners = prevMiners;
        minerForm = copyMinerForm(prevForm);
        nodeDraftDirty = true;
        showError(e);
      });
    }
    var minerAdd = el.querySelector('#gpuNodeMinerAdd');
    if (minerAdd) minerAdd.onclick = function () {
      syncDraftFromDom(el);
      syncMinerFormFromDom(el);
      var f = ensureMinerForm();
      var id = f.miner_id;
      var exe = f.exe_path;
      if (!id || id === '.' || id === '..' || !/^[A-Za-z0-9_.-]{1,64}$/.test(id) || !exe) {
        toastMsg('请填写有效 miner_id 和 exe_path（工作目录可留空）', true);
        return;
      }
      var editing = f.editIndex;
      if (nodeDraft.miners.some(function (m, i) { return i !== editing && m.miner_id === id; })) {
        toastMsg('miner_id 已存在', true);
        return;
      }
      var parsedArgs = parseMinerArgs(f.args_text || '');
      if (parsedArgs.error) {
        toastMsg(parsedArgs.error, true);
        return;
      }
      var item = {
        miner_id: id, kind: f.kind, name: f.name, exe_path: exe, work_dir: f.work_dir,
        config_path: f.config_path, api_url: f.api_url, args: parsedArgs.args
      };
      var prevMiners = cloneMiners(nodeDraft.miners);
      var prevForm = copyMinerForm(f);
      var okMsg;
      if (editing >= 0 && editing < nodeDraft.miners.length) {
        nodeDraft.miners[editing] = item;
        okMsg = '矿工实例已更新';
      } else {
        nodeDraft.miners.push(item);
        okMsg = '矿工实例已添加';
      }
      nodeDraftDirty = true;
      persistNodeDraft(okMsg, prevMiners, prevForm);
    };
    el.querySelectorAll('[data-node-miner-edit]').forEach(function (b) {
      b.onclick = function () {
        syncDraftFromDom(el);
        syncMinerFormFromDom(el);
        var idx = Number(b.getAttribute('data-node-miner-edit'));
        if (!nodeDraft || !nodeDraft.miners || isNaN(idx) || idx < 0 || idx >= nodeDraft.miners.length) return;
        minerForm = minerFormFromItem(nodeDraft.miners[idx], idx);
        render();
        var exeInput = ensureRoot() && ensureRoot().querySelector('#gpuNodeMinerExe');
        if (exeInput) { try { exeInput.focus(); exeInput.scrollIntoView({ block: 'nearest' }); } catch (e) {} }
      };
    });
    var minerCancel = el.querySelector('#gpuNodeMinerCancel');
    if (minerCancel) minerCancel.onclick = function () { minerForm = emptyMinerForm(); render(); };
    el.querySelectorAll('[data-node-miner-del]').forEach(function (b) {
      b.onclick = function () {
        syncDraftFromDom(el);
        syncMinerFormFromDom(el);
        var idx = Number(b.getAttribute('data-node-miner-del'));
        if (!nodeDraft || !nodeDraft.miners || isNaN(idx) || idx < 0 || idx >= nodeDraft.miners.length) return;
        var prevMiners = cloneMiners(nodeDraft.miners);
        var prevForm = copyMinerForm(minerForm);
        nodeDraft.miners.splice(idx, 1);
        if (minerForm && minerForm.editIndex >= 0) {
          if (minerForm.editIndex === idx) minerForm = emptyMinerForm();
          else if (minerForm.editIndex > idx) minerForm.editIndex -= 1;
        }
        nodeDraftDirty = true;
        persistNodeDraft('矿工实例已删除', prevMiners, prevForm);
      };
    });
    ['gpuNodeMinerId', 'gpuNodeMinerKind', 'gpuNodeMinerName', 'gpuNodeMinerExe', 'gpuNodeMinerWork', 'gpuNodeMinerCfg', 'gpuNodeMinerApi', 'gpuNodeMinerArgs'].forEach(function (id) {
      var f = el.querySelector('#' + id);
      if (!f) return;
      f.addEventListener('input', function () { syncMinerFormFromDom(el); });
      f.addEventListener('change', function () { syncMinerFormFromDom(el); });
    });
    el.querySelectorAll('[data-node-pair-allow]').forEach(function (b) {
      b.onclick = function () {
        apiCall('/api/gpu-node/pairing/approve', 'POST', { request_id: b.getAttribute('data-node-pair-allow'), allow: true }).then(function () {
          toastMsg('已允许网关配对');
          return refresh(true);
        }).catch(showError);
      };
    });
    el.querySelectorAll('[data-node-pair-deny]').forEach(function (b) {
      b.onclick = function () {
        apiCall('/api/gpu-node/pairing/approve', 'POST', { request_id: b.getAttribute('data-node-pair-deny'), allow: false }).then(function () {
          toastMsg('已拒绝网关配对');
          return refresh(true);
        }).catch(showError);
      };
    });
  }

  function refresh(force) {
    var el = ensureRoot();
    if (!el || !window.AeroClient) return Promise.resolve();
    if (!force && (isTypingInPanel(el) || hasUnsavedFormDraft(el) || (minerForm && minerForm.editIndex >= 0) || templateEdit || manualModalOpen || colsModalOpen || detailHostId)) {
      return Promise.resolve();
    }
    var gwP = apiCall('/api/gpu-gateway/status').then(function (res) {
      if (res && res.status) gatewayStatus = res.status;
    }).catch(showError);
    var nodeP = apiCall('/api/gpu-node/status').then(function (res) {
      if (res && res.status) nodeStatus = res.status;
    }).catch(function () {});
    return Promise.all([gwP, nodeP]).then(function () {
      var errBox = el.querySelector('.gpu-gw-error');
      if (errBox) errBox.remove();
      render();
      if (!didInitialInventoryRefresh && gatewayStatus && Array.isArray(gatewayStatus.hosts) && gatewayStatus.hosts.length > 0) {
        var anyTel = gatewayStatus.hosts.some(function (h) { return !!h.telemetry; });
        didInitialInventoryRefresh = true;
        if (!anyTel) {
          apiCall('/api/gpu-gateway/hosts/refresh', 'POST', {}).then(function (r) {
            if (r && r.status) { gatewayStatus = r.status; render(); }
          }).catch(function () {});
        }
      }
    });
  }

  function syncBadge() {
    if (!window.AeroClient) return;
    apiCall('/api/gpu-gateway/status').then(function (res) {
      if (res && res.status) {
        gatewayStatus = res.status;
        updateGpuHeaderBadges();
      }
    }).catch(function () {});
  }

  function onShow() {
    refresh(true);
  }

  document.addEventListener('keydown', function (ev) {
    if (ev.key === 'Escape' && (detailHostId || manualModalOpen || colsModalOpen)) {
      detailHostId = '';
      manualModalOpen = false;
      colsModalOpen = false;
      render();
    }
  });

  window.AeroGPUGateway = {
    onShow: onShow,
    refresh: refresh,
    refreshHosts: refreshHosts,
    syncBadge: syncBadge,
    setSubTab: setSubTab,
    getSubTab: function () { return activeSubTab; },
    renderStatus: function (st) { if (st) gatewayStatus = st; render(); },
    renderStatuses: function (gw, node) { if (gw) gatewayStatus = gw; if (node) nodeStatus = node; render(); },
    parseMinerArgs: parseMinerArgs,
    formatMinerArgs: formatMinerArgs,
    esc: esc,
    fmtStamp: fmtStamp
  };

  setTimeout(function () {
    var login = document.getElementById('cliLoginView');
    if (!login || login.classList.contains('hidden')) syncBadge();
  }, 700);

  setInterval(function () {
    var m = document.getElementById('gpuGatewayMount');
    var login = document.getElementById('cliLoginView');
    if (m && !m.classList.contains('hidden') && (!login || login.classList.contains('hidden'))) {
      refresh(false);
    }
  }, 3000);
})();
