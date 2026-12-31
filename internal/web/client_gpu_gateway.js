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
  var clientStatus = null;
  var nodeDraft = null;
  var nodeDraftDirty = false;
  var discoveredHosts = null;
  var scanBusy = false;
  var refreshHostsBusy = false;
  var didInitialInventoryRefresh = false;
  var pairState = null;
  var pairPollSeq = 0;
  var minerForm = null;
  var minerDrawerOpen = false;
  var templateEdit = null;
  var activeSubTab = 'miners'; // 'miners' | 'settings'
  var filterKind = 'all';      // 'all' | 'srb' | 'xmrig' | 'local' | 'alert'
  var filterStatus = 'all';    // 'all' | 'ok' | 'stopped' | 'hot' | 'offline'
  var searchQuery = '';
  var detailHostId = '';
  var manualModalOpen = false;
  var colsModalOpen = false;
  var selectedHosts = {};
  var settingsGatewayExpanded = false;
  var wbActionBusy = false;
  var ocHostId = '';
  var ocDeviceId = '';
  var ocDrafts = {};
  var ocEnabled = {};
  var minerOcModel = '';
  var minerOcPreset = 'balanced';
  var GPU_OC_PRESET_MODELS = [
    { key: 'rtx2060', label: 'RTX 2060 6G', match: /2060/i, presets: {
      stock: '--gpu-reset-oc',
      eco: '--gpu-cclock 1140 --gpu-coffset 60 --gpu-moffset 400 --gpu-plimit 100 --gpu-fan 55 --gpu-reset-oc',
      balanced: '--gpu-cclock 1260 --gpu-coffset 90 --gpu-moffset 600 --gpu-plimit 115 --gpu-fan 65 --gpu-reset-oc',
      perf: '--gpu-cclock 1380 --gpu-coffset 120 --gpu-moffset 800 --gpu-plimit 130 --gpu-fan 75 --gpu-reset-oc'
    } },
    { key: 'rtx3060ti', label: 'RTX 3060 Ti 8G', match: /3060\s*ti/i, presets: {
      stock: '--gpu-reset-oc',
      eco: '--gpu-cclock 1150 --gpu-coffset 90 --gpu-moffset 500 --gpu-plimit 115 --gpu-fan 55 --gpu-reset-oc',
      balanced: '--gpu-cclock 1300 --gpu-coffset 120 --gpu-moffset 750 --gpu-plimit 130 --gpu-fan 65 --gpu-reset-oc',
      perf: '--gpu-cclock 1425 --gpu-coffset 135 --gpu-moffset 900 --gpu-plimit 145 --gpu-fan 75 --gpu-reset-oc'
    } },
    { key: 'rtx3070', label: 'RTX 3070 8G', match: /3070/i, presets: {
      stock: '--gpu-reset-oc',
      eco: '--gpu-cclock 1170 --gpu-coffset 90 --gpu-moffset 500 --gpu-plimit 120 --gpu-fan 55 --gpu-reset-oc',
      balanced: '--gpu-cclock 1320 --gpu-coffset 120 --gpu-moffset 800 --gpu-plimit 140 --gpu-fan 65 --gpu-reset-oc',
      perf: '--gpu-cclock 1470 --gpu-coffset 150 --gpu-moffset 950 --gpu-plimit 160 --gpu-fan 75 --gpu-reset-oc'
    } },
    { key: 'rtx4070', label: 'RTX 4070 12G', match: /4070/i, presets: {
      stock: '--gpu-reset-oc',
      eco: '--gpu-cclock 1800 --gpu-coffset 120 --gpu-moffset 600 --gpu-plimit 115 --gpu-fan 50 --gpu-reset-oc',
      balanced: '--gpu-cclock 2050 --gpu-coffset 150 --gpu-moffset 900 --gpu-plimit 135 --gpu-fan 60 --gpu-reset-oc',
      perf: '--gpu-cclock 2250 --gpu-coffset 180 --gpu-moffset 1100 --gpu-plimit 155 --gpu-fan 70 --gpu-reset-oc'
    } },
    { key: 'rtx4090', label: 'RTX 4090 24G', match: /4090/i, presets: {
      stock: '--gpu-reset-oc',
      eco: '--gpu-cclock 2100 --gpu-coffset 120 --gpu-moffset 750 --gpu-plimit 220 --gpu-fan 55 --gpu-reset-oc',
      balanced: '--gpu-cclock 2350 --gpu-coffset 150 --gpu-moffset 1000 --gpu-plimit 265 --gpu-fan 65 --gpu-reset-oc',
      perf: '--gpu-cclock 2550 --gpu-coffset 180 --gpu-moffset 1200 --gpu-plimit 300 --gpu-fan 75 --gpu-reset-oc'
    } }
  ];
  var GPU_OC_PRESET_LABELS = { stock: '默认基线', eco: '静音低功耗', balanced: '均衡推荐', perf: '性能档', custom: '自定义' };
  function findOcPresetModel(key) {
    for (var i = 0; i < GPU_OC_PRESET_MODELS.length; i++) if (GPU_OC_PRESET_MODELS[i].key === key) return GPU_OC_PRESET_MODELS[i];
    return GPU_OC_PRESET_MODELS[0];
  }
  function detectLocalGpuModelKey() {
    var hosts = (gatewayStatus && Array.isArray(gatewayStatus.hosts)) ? gatewayStatus.hosts : [];
    var model = '';
    for (var i = 0; i < hosts.length && !model; i++) {
      var h = hosts[i];
      if (!h || !h.local || !h.telemetry) continue;
      var gpus = Array.isArray(h.telemetry.gpus) ? h.telemetry.gpus : [];
      if (gpus.length && gpus[0] && gpus[0].model) model = String(gpus[0].model);
    }
    for (var j = 0; j < GPU_OC_PRESET_MODELS.length; j++) {
      if (GPU_OC_PRESET_MODELS[j].match.test(model)) return GPU_OC_PRESET_MODELS[j].key;
    }
    return 'rtx2060';
  }
  function stripGpuOcArgsFromText(text) {
    return String(text || '')
      .replace(/--gpu-(?:cclock|mclock|coffset|moffset|plimit|fan)[01]?\s+\S+/gi, ' ')
      .replace(/--gpu-reset-oc\b/gi, ' ')
      .replace(/\s+/g, ' ')
      .trim();
  }
  function applyGpuOcPresetToArgs(text, snippet) {
    var base = stripGpuOcArgsFromText(text);
    if (!snippet) return base;
    return (base ? base + ' ' : '') + snippet;
  }
  var MINER_KIND_OPTIONS = [
    ['srb', 'SRBMiner-MULTI'], ['xmrig', 'XMRig'], ['lolminer', 'lolMiner'], ['gminer', 'GMiner'],
    ['trex', 'T-Rex'], ['rigel', 'Rigel'], ['bzminer', 'BzMiner'], ['teamredminer', 'TeamRedMiner'],
    ['onezerominer', 'OneZeroMiner'], ['wildrig', 'WildRig Multi'], ['custom', '自定义']
  ];
  function kindLabel(k) {
    var key = String(k || '').toLowerCase();
    for (var i = 0; i < MINER_KIND_OPTIONS.length; i++) if (MINER_KIND_OPTIONS[i][0] === key) return MINER_KIND_OPTIONS[i][1];
    return key || '—';
  }
  function minerKindOptionsHtml(selected) {
    var sel = String(selected || 'srb').toLowerCase();
    return MINER_KIND_OPTIONS.map(function (k) {
      return '<option value="' + k[0] + '"' + (k[0] === sel ? ' selected' : '') + '>' + esc(k[1]) + '</option>';
    }).join('');
  }
  function currentAnalyzedHosts() {
    var rawHosts = (gatewayStatus && Array.isArray(gatewayStatus.hosts)) ? gatewayStatus.hosts : [];
    return rawHosts.map(analyzeHost);
  }
  function resolveGpuMode(st, hostList, ns) {
    st = st || {};
    ns = ns || {};
    var analyzed = (hostList || []).map(function (x) { return (x && x.raw) ? x : analyzeHost(x); });
    var localHost = null;
    analyzed.forEach(function (x) {
      if (x && x.local && !localHost) localHost = x;
    });
    var hasRemoteHost = analyzed.some(function (x) { return x && !x.local; });
    var localGpus = localHost ? (localHost.gpus || []).length : 0;
    var localMiners = localHost ? (localHost.miners || []).length : 0;
    var hasLocalTelemetry = !!(localHost && localHost.raw && localHost.raw.telemetry);
    var hasLocalNodeMiner = !!(ns.enabled || (ns.miners && ns.miners.length));
    var pureGateway = !!(localHost && hasLocalTelemetry && localGpus === 0 && localMiners === 0 && !hasLocalNodeMiner);
    if (st.enrolled && st.enabled) return { kind: 'gw-online', label: 'GPU 网关模式', state: '在线', localHost: localHost };
    if (st.enrolled && !st.enabled) return { kind: 'gw-paused', label: 'GPU 网关模式', state: '已暂停', localHost: localHost };
    if (!st.enrolled && (hasRemoteHost || pureGateway)) return { kind: 'gw-unenrolled', label: 'GPU 网关模式', state: '未纳管服务端', localHost: localHost };
    return { kind: 'local', label: 'GPU 本机模式', state: '', localHost: localHost };
  }
  function hostTuneReady(host) {
    var caps = host && host.tel && host.tel.capabilities;
    return !!(caps && caps.tuning === true);
  }
  function isPureLocalGpuMode(st, hosts) {
    var mode = resolveGpuMode(st, hosts || [], nodeStatus || {});
    if (mode.kind !== 'local') return false;
    return !(st && Array.isArray(st.templates) && st.templates.length > 0);
  }
  function ocKey(hostId, deviceId) { return String(hostId || '') + '|' + String(deviceId || ''); }
  function gpuOcEnabled(hostId, deviceId) {
    var key = ocKey(hostId, deviceId);
    return ocEnabled[key] !== false;
  }
  function gpuOcStateInfo(g, hostId, deviceId) {
    var key = ocKey(hostId, deviceId);
    var draft = ocDrafts[key];
    if (draft && draft.dirty) return { cls: 'warn', label: '待应用', title: '已修改参数，点击应用' };
    var state = String((g && g.oc_state) || '');
    if (state === 'failed') return { cls: 'err', label: '失败', title: String((g && g.oc_error) || '上次调参失败') };
    if (state === 'applied') return { cls: 'ok', label: '已应用', title: g && g.oc_updated_ts ? ('更新于 ' + fmtStamp(g.oc_updated_ts)) : '已应用超频配置' };
    return { cls: 'muted', label: '默认基线', title: '尚未应用超频配置' };
  }
  function gpuHashFor(host, g) {
    if (g && g.hashrate_hs != null && isFinite(Number(g.hashrate_hs)) && Number(g.hashrate_hs) > 0) return Number(g.hashrate_hs);
    var miners = host && host.tel && Array.isArray(host.tel.miners) ? host.tel.miners : [];
    for (var i = 0; i < miners.length; i++) {
      var pm = miners[i] && miners[i].per_gpu_hashrate_hs;
      if (pm && pm[g.device_id] != null && isFinite(Number(pm[g.device_id]))) return Number(pm[g.device_id]);
    }
    return 0;
  }
  function ocRange(cap, defMin, defMax, defStep) {
    if (cap && cap.supported) {
      return { supported: true, min: Number(cap.min), max: Number(cap.max), step: Number(cap.step || defStep), backend: cap.backend || '' };
    }
    return { supported: false, min: defMin, max: defMax, step: defStep, backend: '' };
  }
  function ocDraftFor(host, g) {
    var hostId = host.raw.host_id;
    var key = ocKey(hostId, g.device_id);
    if (!ocDrafts[key]) {
      ocDrafts[key] = {
        dirty: false,
        core_offset_mhz: g.core_offset_mhz != null ? Math.round(Number(g.core_offset_mhz)) : 0,
        mem_offset_mhz: g.mem_offset_mhz != null ? Math.round(Number(g.mem_offset_mhz)) : 0,
        core_clock_lock_mhz: '',
        mem_clock_lock_mhz: '',
        watts: g.power_limit_w != null ? Math.round(Number(g.power_limit_w)) : (g.power_w != null ? Math.round(Number(g.power_w)) : ''),
        fan_mode: g.fan_mode === 'manual' ? 'manual' : 'auto',
        fan_percent: g.fan_pct != null ? Math.round(Number(g.fan_pct)) : 60,
        fan_dirty: false
      };
    }
    if (ocDrafts[key].core_clock_lock_mhz === undefined) ocDrafts[key].core_clock_lock_mhz = '';
    if (ocDrafts[key].mem_clock_lock_mhz === undefined) ocDrafts[key].mem_clock_lock_mhz = '';
    return ocDrafts[key];
  }
  function reportSummary(res) {
    var rep = (res && res.report) || {};
    var sum = rep.summary || {};
    var failedMsg = '';
    (rep.results || []).some(function (r) {
      if (r && r.status === 'failed') { failedMsg = r.message || r.code || ''; return true; }
      return false;
    });
    return { ok: Number(sum.ok || 0), failed: Number(sum.failed || 0), skipped: Number(sum.skipped || 0), failedMsg: failedMsg };
  }
  function sendGatewayAction(req, okPrefix) {
    if (wbActionBusy) return Promise.resolve();
    wbActionBusy = true;
    return apiCall('/api/gpu-gateway/action', 'POST', req).then(function (res) {
      wbActionBusy = false;
      var s = reportSummary(res);
      var msg = (okPrefix || '动作已执行') + '：成功 ' + s.ok + ' · 失败 ' + s.failed + (s.skipped ? ' · 跳过 ' + s.skipped : '');
      if (s.failed > 0) msg += (s.failedMsg ? '（' + s.failedMsg + '）' : '');
      toastMsg(msg, s.failed > 0);
      return refresh(true).then(function () { return res; });
    }).catch(function (e) {
      wbActionBusy = false;
      showError(e);
    });
  }
  function workbenchRiskAck() {
    var chk = root && root.querySelector('#gpuWbRiskAck');
    if (!chk || !chk.checked) {
      toastMsg('高风险操作：请先勾选「我已知晓高风险并确认执行」', true);
      return false;
    }
    return true;
  }
  function selectedHostList(analyzed) {
    return analyzed.filter(function (x) { return !!selectedHosts[x.raw.host_id] && x.online; });
  }
  function findAnalyzedHost(id) {
    var list = currentAnalyzedHosts();
    for (var i = 0; i < list.length; i++) if (list[i].raw.host_id === id) return list[i];
    return null;
  }
  function minerTargetsFor(hosts, action) {
    var targets = [];
    (hosts || []).forEach(function (x) {
      if (!x.online) return;
      (x.miners || []).forEach(function (m) {
        if (!m || !m.miner_id) return;
        if (action === 'miner_start' && m.running) return;
        if (action === 'miner_stop' && !m.running) return;
        targets.push({ host_id: x.raw.host_id, miner_id: m.miner_id });
      });
    });
    return targets;
  }
  function runMinerActionOnHosts(hosts, action) {
    var targets = minerTargetsFor(hosts, action);
    if (!targets.length) { toastMsg('没有可执行该动作的矿工实例（请先刷新采集主机矿工信息）', true); return; }
    var label = action === 'miner_start' ? '启动矿工' : (action === 'miner_stop' ? '停止矿工' : '重启矿工');
    sendGatewayAction({ action: action, targets: targets, params: {} }, label);
  }
  function gpuTargetsFor(hosts) {
    var targets = [];
    (hosts || []).forEach(function (x) {
      if (!x.online) return;
      (x.gpus || []).forEach(function (g) { if (g && g.device_id) targets.push({ host_id: x.raw.host_id, device_id: g.device_id }); });
    });
    return targets;
  }
  function applyTemplateToHosts(hosts, templateId) {
    var tpls = (gatewayStatus && Array.isArray(gatewayStatus.templates)) ? gatewayStatus.templates : [];
    var tpl = null;
    tpls.forEach(function (t) { if (t && t.template_id === templateId) tpl = t; });
    if (!tpl) { toastMsg('请选择有效的本地矿池模板', true); return; }
    var targets = [];
    (hosts || []).forEach(function (x) {
      if (!x.online) return;
      (x.miners || []).forEach(function (m) {
        if (m && m.miner_id && String(m.kind || '').toLowerCase() === String(tpl.miner_kind || '').toLowerCase()) {
          targets.push({ host_id: x.raw.host_id, miner_id: m.miner_id });
        }
      });
    });
    if (!targets.length) { toastMsg('没有与模板软件类型匹配的矿工实例', true); return; }
    sendGatewayAction({ action: 'apply_template', targets: targets, params: { template_id: tpl.template_id } }, '切换模板');
  }
  function localMinerTelemetry(minerId) {
    var rawHosts = (gatewayStatus && Array.isArray(gatewayStatus.hosts)) ? gatewayStatus.hosts : [];
    for (var i = 0; i < rawHosts.length; i++) {
      var h = rawHosts[i];
      if (!h || !h.local || !h.telemetry) continue;
      var miners = Array.isArray(h.telemetry.miners) ? h.telemetry.miners : [];
      for (var j = 0; j < miners.length; j++) if (miners[j] && miners[j].miner_id === minerId) return miners[j];
    }
    return null;
  }
  function minerApiHintText(argsText, apiURL) {
    if (String(apiURL || '').trim()) return { text: '已填写接口地址', muted: false };
    var s = String(argsText || '');
    var m = /--(?:api-port|http-port)\s+(\d{2,5})/.exec(s) || /--(?:api-port|http-port)=(\d{2,5})/.exec(s);
    if (m) return { text: '自动推导：127.0.0.1:' + m[1], muted: false };
    if (/--api-enable|--http-enabled|--http-api/i.test(s)) return { text: '检测到 API 参数，端口将自动推导', muted: false };
    return { text: '留空自动推导（识别 --api-port / --http-port）', muted: true };
  }
  function syncMinerApiHint(el) {
    if (!el || !minerForm) return;
    var hint = el.querySelector('#gpuNodeMinerApiHint');
    if (!hint) return;
    var h = minerApiHintText(minerForm.args_text, minerForm.api_url);
    hint.textContent = h.text;
    hint.className = 'gpu-api-hint' + (h.muted ? ' muted' : '');
  }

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
      gpus: gpus,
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

  function isPureGatewayHost(x) {
    return !!(x && x.local && x.tel && x.gpuCount === 0 && (x.miners || []).length === 0);
  }
  function gatewayIdentity() {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var rawHosts = Array.isArray(st.hosts) ? st.hosts : [];
    var analyzedAll = rawHosts.map(analyzeHost);
    var localHost = null;
    analyzedAll.forEach(function (x) { if (x.local && !localHost) localHost = x; });
    var name = (localHost && (localHost.raw.hostname || localHost.name)) || ns.display_name ||
      (clientStatus && clientStatus.config && clientStatus.config.title) || 'GPU 网关';
    var ip = (clientStatus && String(clientStatus.local_lan_ip || '').trim()) || '';
    var hasGpu = !!(localHost && localHost.gpuCount > 0);
    var minerCount = localHost ? (localHost.miners || []).length : 0;
    var role = hasGpu
      ? ('网关兼矿机 · 本机含 ' + localHost.gpuCount + ' 张 GPU')
      : (minerCount > 0 ? ('网关兼矿工 · ' + minerCount + ' 个本机实例') : '纯网关 · 无独立 GPU');
    return { st: st, ns: ns, localHost: localHost, name: name, ip: ip, role: role, hasGpu: hasGpu, minerCount: minerCount };
  }

  function updateGpuHeaderBadges() {
    var st = gatewayStatus || {};
    var hosts = Array.isArray(st.hosts) ? st.hosts : [];
    var analyzedAll = hosts.map(analyzeHost);
    var mode = resolveGpuMode(st, analyzedAll, nodeStatus || {});
    var displayCount = analyzedAll.filter(function (x) { return !isPureGatewayHost(x); }).length;
    var enrolled = !!st.enrolled;
    var enabled = !!st.enabled;

    var navCount = document.getElementById('gpuNavCount');
    if (navCount) navCount.textContent = String(displayCount);
    var bottomCount = document.getElementById('cliBottomGpuCount');
    if (bottomCount) {
      bottomCount.textContent = String(displayCount);
      bottomCount.classList.toggle('hidden', !(displayCount > 0));
    }
    var navDot = document.getElementById('gpuNavGatewayDot');
    if (navDot) navDot.classList.toggle('hidden', !(enrolled && enabled));

    var entryBtn = document.getElementById('gpuSettingsEntryBtn');
    if (entryBtn) {
      entryBtn.classList.remove('mode-local', 'mode-gw-online', 'mode-gw-paused', 'mode-gw-unenrolled');
      entryBtn.classList.add('mode-' + mode.kind);
      entryBtn.classList.toggle('is-on', mode.kind === 'gw-online');
      entryBtn.classList.toggle('is-warn', mode.kind === 'gw-paused');
      entryBtn.classList.toggle('is-off', mode.kind === 'local' || mode.kind === 'gw-unenrolled');
    }
    var entryLabel = document.getElementById('gpuGatewayEntryLabel');
    if (entryLabel) entryLabel.textContent = mode.label;
    var entryState = document.getElementById('gpuGatewayEntryState');
    if (entryState) {
      entryState.textContent = mode.state || '';
      entryState.classList.toggle('hidden', !mode.state);
    }
    var gwIdentity = gatewayIdentity();
    var gwNameEl = document.getElementById('gpuGatewayName');
    var gwNameSep = document.getElementById('gpuGatewayNameSep');
    var siteName = st.site_name ? String(st.site_name).trim() : '';
    var metaName = mode.kind === 'local' ? gwIdentity.name : ((siteName ? siteName + ' · ' : '') + gwIdentity.name);
    if (gwNameEl) {
      gwNameEl.textContent = metaName;
      gwNameEl.classList.toggle('hidden', !metaName);
    }
    if (gwNameSep) gwNameSep.classList.toggle('hidden', !metaName);
    if (entryBtn) entryBtn.title = mode.label + (mode.state ? ' · ' + mode.state : '') + '：' + gwIdentity.name + ' · 点击切换至网关与节点设置';
    var siteSep = document.getElementById('gpuGatewaySiteSep');
    var siteEl = document.getElementById('gpuGatewaySiteName');
    var localIP = mode.kind === 'local' ? gwIdentity.ip : '';
    if (siteSep) siteSep.classList.toggle('hidden', !localIP);
    if (siteEl) {
      siteEl.textContent = localIP || '';
      siteEl.classList.toggle('hidden', !localIP);
    }
  }

  /* ===== Sub-Tabs Bar ===== */
  function renderSubTabs(analyzed) {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var mode = resolveGpuMode(st, analyzed, ns);
    var total = analyzed.length;
    var online = analyzed.filter(function (x) { return x.online; }).length;
    var tpls = Array.isArray(st.templates) ? st.templates.length : 0;
    var localGpuCount = mode.localHost ? (mode.localHost.gpus || []).length : 0;
    var gwState = mode.kind === 'local' ? '本机模式' : (mode.kind === 'gw-online' ? '在线' : (mode.kind === 'gw-paused' ? '已暂停' : '未纳管服务端'));
    var nodeBit = mode.kind === 'local'
      ? (ns.running ? ' · 本机节点运行中' : (ns.enabled ? ' · 本机节点未运行' : ''))
      : (ns.enabled ? (ns.running ? ' · 本机节点运行中' : ' · 本机节点未运行') : '');
    var settingsDesk = gwState + (tpls ? ' · ' + tpls + ' 模板' : '') + nodeBit;
    var settingsChipCls = mode.kind === 'local' ? ' ok' : (mode.kind === 'gw-online' ? ' ok' : (mode.kind === 'gw-paused' ? ' warn' : ''));
    var minersLabelDesk = mode.kind === 'local' ? '本机显卡列表' : 'GPU 矿机列表';
    var minersLabelMob = mode.kind === 'local' ? '本机显卡' : 'GPU 矿机';
    var minersChipDesk = mode.kind === 'local' ? (localGpuCount + ' 张卡') : (total + ' 台 · ' + online + ' 在线');
    var minersChipMob = mode.kind === 'local' ? String(localGpuCount) : String(total);

    return '<div class="aero-subtabs-bar gpu-subtabs-bar" role="tablist" aria-label="GPU 管理子视图">' +
      '<div class="aero-subtabs-group">' +
        '<button type="button" role="tab" id="gpuSubtabMiners" aria-selected="' + (activeSubTab === 'miners' ? 'true' : 'false') + '" class="aero-subtab' + (activeSubTab === 'miners' ? ' active' : '') + '" data-gpu-sub="miners">' +
          '<svg viewBox="0 0 24 24"><rect x="3.5" y="6" width="17" height="12" rx="2.5"/><rect x="8.5" y="10" width="7" height="4" rx="1"/><path d="M8 6V4M16 6V4M8 20v-2M16 20v-2"/></svg>' +
          '<span><span class="sub-desk">' + esc(minersLabelDesk) + '</span><span class="sub-mob">' + esc(minersLabelMob) + '</span></span>' +
          '<span class="aero-sub-chip nums"><span class="sub-desk">' + esc(minersChipDesk) + '</span><span class="sub-mob">' + esc(minersChipMob) + '</span></span>' +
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

  function renderLocalGpuWorkbench(localHost, allAnalyzed, mode) {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var gpus = Array.isArray(localHost.gpus) ? localHost.gpus : [];
    var miners = Array.isArray(localHost.miners) ? localHost.miners : [];
    var hostId = localHost.raw.host_id;
    var totalHash = 0, totalPower = 0, maxTemp = 0, tempN = 0, ocApplied = 0, ocFailed = 0;
    gpus.forEach(function (g) {
      totalHash += gpuHashFor(localHost, g);
      if (g.power_w != null && isFinite(Number(g.power_w))) totalPower += Number(g.power_w);
      if (g.temp_c != null && isFinite(Number(g.temp_c))) {
        tempN++;
        if (Number(g.temp_c) > maxTemp) maxTemp = Number(g.temp_c);
      }
      if (g.oc_state === 'applied') ocApplied++;
      if (g.oc_state === 'failed') ocFailed++;
    });
    var runningMiners = miners.filter(function (m) { return m && m.running; }).length;
    var gid = gatewayIdentity();
    var canGatewayTune = st.allow_tuning !== false && hostTuneReady(localHost);
    var stripHtml = '<div class="gpu-gw-head">' +
      '<div class="gpu-gw-head-main">' +
        '<span class="gpu-gw-dot local"></span>' +
        '<b class="gpu-gw-name">GPU 本机模式</b>' +
        '<span class="gpu-gw-ip mono">' + esc(gid.name) + (gid.ip ? ' · ' + esc(gid.ip) : '') + '</span>' +
        '<span class="gpu-gw-role">' + esc('本机 GPU · ' + gpus.length + ' 张显卡' + (miners.length ? ' · ' + miners.length + ' 个矿工实例' : '')) + '</span>' +
      '</div>' +
      '<button type="button" class="gpu-strip-link" id="gpuJumpSettingsBtn">网关与节点设置 ↗</button>' +
    '</div>';
    var kpiHtml = '<section class="gpu-card gpu-kpi-strip">' +
      '<div class="gpu-ks-item"><div class="gpu-ks-l"><span>本机显卡</span><em class="gpu-ks-ok nums">' + (runningMiners ? runningMiners + ' 矿工运行' : '本机节点') + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + gpus.length + '</b><span>张卡</span><i>· ' + esc(localHost.addr || '本机') + '</i></div></div>' +
      '<div class="gpu-ks-item"><div class="gpu-ks-l"><span>实时总算力</span><em class="gpu-ks-muted nums">API ' + miners.filter(function (m) { return m && m.api_ok; }).length + '/' + miners.length + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + esc(fmtHash(totalHash)) + '</b><i>· 逐卡算力来自矿工 API</i></div></div>' +
      '<div class="gpu-ks-item"><div class="gpu-ks-l"><span>实时总功耗</span><em class="gpu-ks-muted">W</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + esc(fmtWatts(totalPower)) + '</b><i>· ' + (tempN ? '最高温度 ' + Math.round(maxTemp) + '°C' : '等待遥测采集') + '</i></div></div>' +
      '<div class="gpu-ks-item"><div class="gpu-ks-l"><span>超频配置</span><em class="' + (ocFailed ? 'gpu-ks-red' : 'gpu-ks-ok') + ' nums">' + (ocFailed ? '失败 ' + ocFailed : '正常') + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + ocApplied + '</b><span>张已应用</span><i>· ' + (gpus.length - ocApplied) + ' 张默认/待处理</i></div></div>' +
      '<div class="gpu-ks-item"><div class="gpu-ks-l"><span>调参门禁</span><em class="' + (canGatewayTune && localHost.online ? 'gpu-ks-ok' : 'gpu-ks-muted') + ' nums">' + (canGatewayTune && localHost.online ? '可写' : '只读') + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + (gpus.length ? Math.round((ocApplied * 100) / gpus.length) : 0) + '%</b><span>已调优</span><i>· 失败自动回滚</i></div></div>' +
    '</section>';
    var minerBtnsHtml = miners.length
      ? '<button type="button" class="btn-primary btn-sm" data-gpu-host-quick="miner_start" data-gpu-host-key="' + esc(hostId) + '"' + (localHost.online && runningMiners < miners.length ? '' : ' disabled') + '>启动矿工</button>' +
        '<button type="button" class="btn-sm" data-gpu-host-quick="miner_stop" data-gpu-host-key="' + esc(hostId) + '"' + (localHost.online && runningMiners > 0 ? '' : ' disabled') + '>停止矿工</button>' +
        '<button type="button" class="btn-sm" data-gpu-host-quick="miner_restart" data-gpu-host-key="' + esc(hostId) + '"' + (localHost.online ? '' : ' disabled') + '>重启矿工</button>'
      : '';
    var toolbarHtml = '<div class="gpu-panel-top">' +
      '<div class="gpu-toolbar-left">' +
        '<span class="gpu-gw-role">本机全部显卡 · 点击行末「超频」单独设置偏移/锁频/功耗墙与风扇' + (miners.length ? ' · 矿工 ' + runningMiners + '/' + miners.length + ' 运行中' : '') + '</span>' +
      '</div>' +
      '<div class="gpu-actions">' +
        (gpus.length ? '<button type="button" class="btn-text-quiet" data-gpu-oc-top="1">单卡超频</button>' : '') +
        minerBtnsHtml +
        '<button type="button" class="btn-sm" id="gpuRefreshHostsBtn"' + (refreshHostsBusy ? ' disabled' : '') + '>' + (refreshHostsBusy ? '刷新中…' : '↻ 刷新遥测') + '</button>' +
      '</div></div>';
    var rowsHtml = gpus.map(function (g) {
      var key = ocKey(hostId, g.device_id);
      var oc = gpuOcStateInfo(g, hostId, g.device_id);
      var enabled = gpuOcEnabled(hostId, g.device_id);
      var hash = gpuHashFor(localHost, g);
      var coreOff = g.core_offset_mhz != null ? (Math.round(Number(g.core_offset_mhz)) > 0 ? '+' : '') + Math.round(Number(g.core_offset_mhz)) + ' MHz' : '—';
      var memOff = g.mem_offset_mhz != null ? (Math.round(Number(g.mem_offset_mhz)) > 0 ? '+' : '') + Math.round(Number(g.mem_offset_mhz)) + ' MHz' : '—';
      var statusTitle = oc.title;
      return '<tr' + (g.oc_state === 'failed' ? ' class="row-err"' : '') + '>' +
        '<td><input type="checkbox" class="gpu-cb" data-gpu-oc-enable="1" data-gpu-host="' + esc(hostId) + '" data-gpu-device="' + esc(g.device_id) + '"' + (enabled ? ' checked' : '') + ' aria-label="启用 ' + esc(g.device_id) + ' 超频" /></td>' +
        '<td><b class="mono">' + esc(g.device_id || ('GPU ' + key)) + '</b><div style="font-size:11px;color:var(--muted)">' + esc((g.vendor ? g.vendor + ' ' : '') + (g.model || 'GPU')) + (g.vram_mb ? ' · ' + Math.round(g.vram_mb / 1024) + 'G' : '') + '</div></td>' +
        '<td class="nums" style="color:var(--ok);font-weight:600">' + esc(hash > 0 ? fmtHash(hash) : '—') + '</td>' +
        '<td class="nums">' + (g.temp_c != null ? Math.round(g.temp_c) + '°C' : '—') + '</td>' +
        '<td class="nums">' + (g.fan_pct != null ? Math.round(g.fan_pct) + '%' : '—') + (g.fan_mode ? '<div style="font-size:10.5px;color:var(--muted)">' + esc(g.fan_mode === 'manual' ? '手动' : '自动') + '</div>' : '') + '</td>' +
        '<td class="nums">' + (g.power_w != null ? Math.round(g.power_w) + 'W' : '—') + (g.power_limit_w != null ? ' / ' + Math.round(g.power_limit_w) + 'W' : '') + '</td>' +
        '<td class="nums">' + (g.core_clock_mhz ? Math.round(g.core_clock_mhz) : '—') + ' / ' + (g.mem_clock_mhz ? Math.round(g.mem_clock_mhz) : '—') + ' MHz</td>' +
        '<td class="nums">' + esc(coreOff) + ' / ' + esc(memOff) + '</td>' +
        '<td title="' + esc(statusTitle) + '"><span class="gpu-oc-badge ' + oc.cls + '">' + esc(oc.label) + '</span></td>' +
        '<td style="white-space:nowrap"><button type="button" class="gpu-qa" data-gpu-oc-open="' + esc(hostId) + '" data-gpu-device="' + esc(g.device_id) + '">超频</button> ' +
          '<button type="button" class="gpu-qa muted" data-gpu-oc-reset="' + esc(hostId) + '" data-gpu-device="' + esc(g.device_id) + '"' + (localHost.online && canGatewayTune && enabled ? '' : ' disabled') + '>恢复默认</button></td>' +
      '</tr>';
    }).join('');
    var tableHtml = '<div class="gpu-table-wrap gpu-desktop-only"><table class="gpu-host-table"><thead><tr>' +
      '<th style="width:32px">启用</th><th>GPU / 型号显存</th><th>实时算力</th><th>温度</th><th>风扇</th><th>功耗 / 上限</th><th>核心 / 显存频率</th><th>超频偏移</th><th>状态</th><th>操作</th>' +
    '</tr></thead><tbody>' + rowsHtml + '</tbody></table></div>';
    var mobCardsHtml = gpus.map(function (g) {
      var oc = gpuOcStateInfo(g, hostId, g.device_id);
      var hash = gpuHashFor(localHost, g);
      var coreOff = g.core_offset_mhz != null ? Math.round(Number(g.core_offset_mhz)) + ' MHz' : '—';
      var memOff = g.mem_offset_mhz != null ? Math.round(Number(g.mem_offset_mhz)) + ' MHz' : '—';
      return '<div class="gpu-mob-card' + (g.oc_state === 'failed' ? ' err' : '') + '">' +
        '<div class="gpu-mob-top"><div><b class="mono">' + esc(g.device_id) + '</b> <span class="gpu-oc-badge ' + oc.cls + '">' + esc(oc.label) + '</span></div></div>' +
        '<div class="gpu-mob-sub">' + esc((g.vendor ? g.vendor + ' ' : '') + (g.model || 'GPU')) + (g.vram_mb ? ' · ' + Math.round(g.vram_mb / 1024) + 'G' : '') + '</div>' +
        '<div class="gpu-mob-grid nums">' +
          '<div><span>实时算力</span><b>' + esc(hash > 0 ? fmtHash(hash) : '—') + '</b></div>' +
          '<div><span>温度 / 风扇</span><b>' + (g.temp_c != null ? Math.round(g.temp_c) + '°C' : '—') + ' / ' + (g.fan_pct != null ? Math.round(g.fan_pct) + '%' : '—') + '</b></div>' +
          '<div><span>功耗 / 上限</span><b>' + (g.power_w != null ? Math.round(g.power_w) + 'W' : '—') + (g.power_limit_w != null ? ' / ' + Math.round(g.power_limit_w) + 'W' : '') + '</b></div>' +
        '</div>' +
        '<div class="gpu-mob-sub nums">核心偏移 ' + esc(coreOff) + ' · 显存偏移 ' + esc(memOff) + '</div>' +
        '<div class="gpu-mob-actions">' +
          '<button type="button" class="gpu-qa" data-gpu-oc-open="' + esc(hostId) + '" data-gpu-device="' + esc(g.device_id) + '">超频</button>' +
          '<button type="button" class="gpu-qa muted" data-gpu-oc-reset="' + esc(hostId) + '" data-gpu-device="' + esc(g.device_id) + '"' + (localHost.online && canGatewayTune ? '' : ' disabled') + '>恢复默认</button>' +
        '</div></div>';
    }).join('');
    return kpiHtml + '<section class="gpu-card">' + stripHtml + toolbarHtml + tableHtml + '<div class="gpu-mob-cards">' + mobCardsHtml + '</div></section>';
  }

  function renderOcModal() {
    if (!ocHostId || !ocDeviceId) return '';
    var host = findAnalyzedHost(ocHostId);
    if (!host) return '';
    var gpu = null;
    (host.gpus || []).some(function (g) { if (g && g.device_id === ocDeviceId) { gpu = g; return true; } return false; });
    if (!gpu) return '';
    var key = ocKey(ocHostId, ocDeviceId);
    var draft = ocDraftFor(host, gpu);
    var caps = gpu.tuning_caps || {};
    var coreCap = ocRange(caps.core_clock_offset, -500, 300, 5);
    var memCap = ocRange(caps.mem_clock_offset, -1000, 1500, 5);
    var coreLockCap = ocRange(caps.core_clock_lock, 300, 3500, 1);
    var memLockCap = ocRange(caps.mem_clock_lock, 400, 16000, 1);
    var powerCap = ocRange(caps.power_limit, 50, 1200, 1);
    var fanCap = ocRange(caps.fan, 25, 100, 1);
    var st = gatewayStatus || {};
    var allowed = host.online && st.allow_tuning !== false && hostTuneReady(host);
    var enabled = gpuOcEnabled(ocHostId, ocDeviceId);
    var oc = gpuOcStateInfo(gpu, ocHostId, ocDeviceId);
    var hash = gpuHashFor(host, gpu);
    var roleBadge = host.local ? '<span class="gpu-local-tag">本机</span>' : '<span class="badge b-gray">局域网</span>';
    var blockedReason = !host.online ? '主机当前离线' :
      (st.allow_tuning === false ? '网关尚未开启「允许 GPU 调参」开关' :
        (!hostTuneReady(host) ? '该主机 Agent 未开启本地调参或当前驱动不支持调参' : ''));
    var hint = !allowed ? '<div class="gpu-wb-error">当前为只读：' + esc(blockedReason) + '。</div>' :
      (!enabled ? '<div class="gpu-wb-error">该显卡超频开关未启用，请先在列表中勾选启用。</div>' : '');
    var coreDisabled = (!allowed || !enabled || !coreCap.supported) ? ' disabled' : '';
    var memDisabled = (!allowed || !enabled || !memCap.supported) ? ' disabled' : '';
    var coreLockDisabled = (!allowed || !enabled || !coreLockCap.supported) ? ' disabled' : '';
    var memLockDisabled = (!allowed || !enabled || !memLockCap.supported) ? ' disabled' : '';
    var powerDisabled = (!allowed || !enabled || !powerCap.supported) ? ' disabled' : '';
    var fanDisabled = (!allowed || !enabled || !fanCap.supported) ? ' disabled' : '';
    var offsetHint = (!coreCap.supported && !memCap.supported && (coreLockCap.supported || memLockCap.supported))
      ? '<div class="gpu-oc-hint">当前驱动不支持核心/显存偏移，可使用下方「核心锁频 / 显存锁频」实现定频超频（RTX 20 系等常见）。</div>'
      : '';
    var curCoreOff = gpu.core_offset_mhz != null ? Math.round(Number(gpu.core_offset_mhz)) + ' MHz' : '—';
    var curMemOff = gpu.mem_offset_mhz != null ? Math.round(Number(gpu.mem_offset_mhz)) + ' MHz' : '—';
    var rangeText = function (cap, unit) {
      if (!cap.supported) return '当前工具不支持';
      return cap.min + ' ~ ' + cap.max + (unit || '') + ' · 步进 ' + cap.step;
    };
    return '<div class="modal-mask" id="gpuOcModal"><div class="sheet gpu-oc-sheet">' +
      '<div class="card-head"><div><div class="card-title">单卡超频 · <span class="mono">' + esc(gpu.device_id) + '</span> ' + roleBadge + '</div>' +
      '<div class="stat-label" style="margin-top:3px">' + esc(host.name) + ' · ' + esc((gpu.vendor ? gpu.vendor + ' ' : '') + (gpu.model || 'GPU')) + (gpu.vram_mb ? ' · ' + Math.round(gpu.vram_mb / 1024) + 'G' : '') + '</div></div>' +
      '<button type="button" class="btn-sm" id="gpuOcCloseBtn">关闭</button></div>' +
      '<div class="gpu-detail-grid">' +
        '<div class="gpu-detail-kv"><span>实时算力 / 状态</span><b class="nums">' + esc(hash > 0 ? fmtHash(hash) : '—') + ' · <span class="gpu-oc-badge ' + oc.cls + '">' + esc(oc.label) + '</span></b></div>' +
        '<div class="gpu-detail-kv"><span>温度 / 风扇 / 功耗</span><b class="nums">' + (gpu.temp_c != null ? Math.round(gpu.temp_c) + '°C' : '—') + ' / ' + (gpu.fan_pct != null ? Math.round(gpu.fan_pct) + '%' : '—') + ' / ' + (gpu.power_w != null ? Math.round(gpu.power_w) + 'W' : '—') + '</b></div>' +
        '<div class="gpu-detail-kv"><span>当前偏移（核心 / 显存）</span><b class="nums">' + esc(curCoreOff) + ' / ' + esc(curMemOff) + '</b></div>' +
      '</div>' +
      (oc.cls === 'err' ? '<div class="gpu-wb-error">上次调参失败：' + esc(gpu.oc_error || '未知错误') + '（已自动回滚基线）</div>' : '') +
      hint + offsetHint +
      '<div class="gpu-oc-grid">' +
        '<div class="gpu-oc-field"><label for="gpuOcCoreOffset">核心频率偏移 (MHz) <span>' + esc(rangeText(coreCap)) + '</span></label>' +
          '<input id="gpuOcCoreOffset" type="number" class="mono" min="' + coreCap.min + '" max="' + coreCap.max + '" step="' + coreCap.step + '" value="' + esc(coreCap.supported ? draft.core_offset_mhz : '') + '"' + coreDisabled + ' /></div>' +
        '<div class="gpu-oc-field"><label for="gpuOcMemOffset">显存频率偏移 (MHz) <span>' + esc(rangeText(memCap)) + '</span></label>' +
          '<input id="gpuOcMemOffset" type="number" class="mono" min="' + memCap.min + '" max="' + memCap.max + '" step="' + memCap.step + '" value="' + esc(memCap.supported ? draft.mem_offset_mhz : '') + '"' + memDisabled + ' /></div>' +
        '<div class="gpu-oc-field"><label for="gpuOcCoreLock">核心锁频 (MHz) <span>' + esc(rangeText(coreLockCap, ' MHz')) + '</span></label>' +
          '<input id="gpuOcCoreLock" type="number" class="mono" min="' + coreLockCap.min + '" max="' + coreLockCap.max + '" step="' + coreLockCap.step + '" placeholder="留空不锁定，如 1470" value="' + esc(draft.core_clock_lock_mhz) + '"' + coreLockDisabled + ' /></div>' +
        '<div class="gpu-oc-field"><label for="gpuOcMemLock">显存锁频 (MHz) <span>' + esc(rangeText(memLockCap, ' MHz')) + '</span></label>' +
          '<input id="gpuOcMemLock" type="number" class="mono" min="' + memLockCap.min + '" max="' + memLockCap.max + '" step="' + memLockCap.step + '" placeholder="留空不锁定，如 5001" value="' + esc(draft.mem_clock_lock_mhz) + '"' + memLockDisabled + ' /></div>' +
        '<div class="gpu-oc-field"><label for="gpuOcWatts">功耗墙 (W) <span>' + esc(rangeText(powerCap, ' W')) + '</span></label>' +
          '<input id="gpuOcWatts" type="number" min="' + powerCap.min + '" max="' + powerCap.max + '" step="1" value="' + esc(draft.watts) + '"' + powerDisabled + ' /></div>' +
        '<div class="gpu-oc-field"><label for="gpuOcFanMode">风扇策略 <span>' + esc(rangeText(fanCap, '%')) + '</span></label>' +
          '<div style="display:flex;gap:7px"><select id="gpuOcFanMode"' + fanDisabled + '><option value="auto"' + (draft.fan_mode !== 'manual' ? ' selected' : '') + '>自动</option><option value="manual"' + (draft.fan_mode === 'manual' ? ' selected' : '') + '>手动 %</option></select>' +
          '<input id="gpuOcFanPct" type="number" class="mono" min="' + fanCap.min + '" max="' + fanCap.max + '" step="1" value="' + esc(draft.fan_percent) + '"' + (fanDisabled || draft.fan_mode !== 'manual' ? ' disabled' : '') + ' /></div></div>' +
      '</div>' +
      '<div class="gpu-oc-static-notice">提示：超频/调功耗可能影响稳定性，应用失败会自动恢复基线。</div>' +
      '<div class="gpu-wb-foot gpu-oc-actions">' +
        '<div style="display:flex;gap:7px;flex-wrap:wrap">' +
          '<button type="button" class="btn-sm" id="gpuOcResetBtn"' + (allowed && enabled ? '' : ' disabled') + '>恢复默认基线</button>' +
          '<button type="button" class="btn-primary btn-sm" id="gpuOcApplyBtn"' + (allowed && enabled ? '' : ' disabled') + '>应用超频</button>' +
        '</div></div>' +
      '<div style="font-size:11px;color:var(--muted);margin-top:8px">应用前会校验参数范围与能力位；不使用电压偏移；AMD 或旧版 Agent 不支持的项会自动禁用。</div>' +
    '</div></div>';
  }

  function renderMinersTab(analyzed, allAnalyzed) {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var mode = resolveGpuMode(st, allAnalyzed && allAnalyzed.length ? allAnalyzed : analyzed, ns);
    if (mode.kind === 'local' && mode.localHost && mode.localHost.gpus && mode.localHost.gpus.length) {
      return renderLocalGpuWorkbench(mode.localHost, allAnalyzed || analyzed, mode);
    }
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
    var totalHashHS = 0, apiOkMiners = 0, allMinersCount = 0, runningAll = 0;
    analyzed.forEach(function (x) {
      if (!x.online) return;
      (x.miners || []).forEach(function (m) {
        allMinersCount++;
        if (m.running) runningAll++;
        if (m.api_ok) apiOkMiners++;
        if (m.running && m.hashrate_hs != null && isFinite(Number(m.hashrate_hs)) && Number(m.hashrate_hs) > 0) totalHashHS += Number(m.hashrate_hs);
      });
    });
    // Drop selections for hosts that disappeared.
    Object.keys(selectedHosts).forEach(function (id) {
      if (!analyzed.some(function (x) { return x.raw.host_id === id; })) delete selectedHosts[id];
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
        '<div class="gpu-ks-l"><span>实时总算力</span><em class="' + (runningAll > 0 && apiOkMiners < allMinersCount ? 'gpu-ks-warn' : 'gpu-ks-ok') + ' nums">API ' + apiOkMiners + '/' + allMinersCount + '</em></div>' +
        '<div class="gpu-ks-v"><b class="nums">' + esc(fmtHash(totalHashHS)) + '</b><i>' + (runningAll > 0 ? (apiOkMiners < allMinersCount ? '· 部分矿工待接入 API' : '· ' + runningAll + ' 个矿工运行中') : '· 暂无运行矿工') + '</i></div>' +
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

    var gid = gatewayIdentity();
    var gwOnline = mode.kind === 'gw-online';
    var gwStateLabel = mode.kind === 'gw-online' ? '在线' : (mode.kind === 'gw-paused' ? '已暂停' : (mode.kind === 'gw-unenrolled' ? '未纳管服务端' : '本机模式'));
    var gwDotCls = mode.kind === 'gw-online' ? 'on' : (mode.kind === 'gw-paused' ? 'warn' : (mode.kind === 'local' ? 'local' : 'off'));
    var gwStateCls = mode.kind === 'gw-online' ? 'on' : (mode.kind === 'gw-paused' ? 'warn' : '');
    var pairNotice = pendingPairs > 0
      ? '<span class="gpu-gw-pair-notice">· 有 ' + pendingPairs + ' 条待确认配对请求</span>'
      : '';
    var stripHtml = '<div class="gpu-gw-head">' +
      '<div class="gpu-gw-head-main">' +
        '<span class="gpu-gw-dot ' + gwDotCls + '"></span>' +
        '<b class="gpu-gw-name">' + (mode.kind === 'local' ? 'GPU 本机模式' : 'GPU 网关模式') + '</b>' +
        '<span class="gpu-gw-state ' + gwStateCls + '">' + esc(gwStateLabel) + '</span>' +
        (mode.kind === 'local'
          ? '<span class="gpu-gw-ip mono">' + esc(gid.name) + (gid.ip ? ' · ' + esc(gid.ip) : '') + '</span>'
          : '<span class="gpu-gw-ip mono">当前网关：' + esc(gid.name) + (gid.ip ? ' · ' + esc(gid.ip) : '') + '</span>') +
        '<span class="gpu-gw-role">' + esc(gid.role) + '</span>' +
        (gid.st.site_name ? '<span class="gpu-gw-site">站点 ' + esc(gid.st.site_name) + '</span>' : '') +
        pairNotice +
      '</div>' +
      '<button type="button" class="gpu-strip-link" id="gpuJumpSettingsBtn">' + (pendingPairs > 0 ? '处理配对请求 ↗' : '网关与节点设置 ↗') + '</button>' +
    '</div>';

    var rowsHtml = '';
    var mobCardsHtml = '';
    if (!filtered.length) {
      var emptyMsg = total === 0
        ? '尚未配对 GPU 主机。点击上方「扫描 GPU 主机」自动发现局域网主机，或在「网关与节点设置」启用本机 GPU 主机。'
        : '当前筛选条件下没有匹配的 GPU 主机。';
      rowsHtml = '<tr><td colspan="11" style="text-align:center;color:var(--muted);padding:26px">' + esc(emptyMsg) + '</td></tr>';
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
        var swName = x.primaryKind ? kindLabel(x.primaryKind) : (x.miners.length ? '—' : '—');
        var runningMs = (x.miners || []).filter(function (m) { return m.running; });
        var stoppedMs = (x.miners || []).filter(function (m) { return !m.running; });
        var apiWarn = x.online && runningMs.length > 0 && runningMs.every(function (m) { return !m.api_ok; });
        var hashBarCls = x.statusKind === 'stopped' ? ' err' : (x.statusKind === 'hot' ? ' warn' : '');
        var hashPct = !x.online ? 0 : (x.totalHash > 0 ? (x.statusKind === 'hot' ? 91 : 98) : (x.statusKind === 'stopped' ? 4 : 0));
        var hashHtml = x.online
          ? '<b' + (x.statusKind === 'stopped' ? ' style="color:var(--red)"' : '') + '>' + esc(fmtHash(x.totalHash)) + '</b>' +
            (apiWarn ? '<div style="font-size:10.5px;color:var(--warn);font-weight:600">待接入 API</div>' : '') +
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

        var hid = esc(x.raw.host_id);
        var checkedAttr = selectedHosts[x.raw.host_id] ? ' checked' : '';
        var disabledCb = x.online ? '' : ' disabled';
        var quickHtml = '<button type="button" class="gpu-qa primary" data-gpu-host-quick="miner_start" data-gpu-host-key="' + hid + '"' + (stoppedMs.length && x.online ? '' : ' disabled') + '>启动</button>' +
          '<button type="button" class="gpu-qa warn" data-gpu-host-quick="miner_stop" data-gpu-host-key="' + hid + '"' + (runningMs.length && x.online ? '' : ' disabled') + '>停止</button>' +
          '<button type="button" class="gpu-qa" data-gpu-host-quick="miner_restart" data-gpu-host-key="' + hid + '"' + (x.miners.length && x.online ? '' : ' disabled') + '>重启</button>';
        rowsHtml += '<tr' + rowCls + '>' +
          '<td data-label="选择"><input type="checkbox" class="gpu-cb gpu-host-cb" data-gpu-host-select="' + hid + '"' + checkedAttr + disabledCb + ' aria-label="选择主机 ' + esc(x.name) + '" /></td>' +
          '<td data-label="主机"><b class="mono">' + esc(x.name) + '</b>' + localBadge + '<div class="mono" style="font-size:10.5px;color:var(--muted)">' + esc(x.addr) + '</div></td>' +
          '<td class="' + colCls('gpus') + '">' + vpHtml + esc(x.gpuSummary) + '</td>' +
          '<td class="' + colCls('status') + '"><span class="gpu-st-pill ' + stCls + '">' + esc(x.statusLabel) + '</span></td>' +
          '<td class="' + colCls('miner') + '">' + (swName !== '—' ? '<span class="gpu-sw-tag">' + esc(swName) + '</span>' : '') + '<span class="mono" style="font-size:11.5px;color:var(--muted)">' + esc(x.primaryAlgo || '—') + '</span></td>' +
          '<td class="nums' + colCls('hashrate') + '">' + hashHtml + '</td>' +
          '<td class="nums' + colCls('temp') + '">' + tempHtml + '</td>' +
          '<td class="nums' + colCls('power') + '">' + powerHtml + '</td>' +
          '<td class="' + colCls('pool') + '">' + poolCell + '</td>' +
          '<td class="nums' + colCls('last_seen') + '" style="color:var(--muted)">' + esc(x.raw.last_seen_ts ? fmtClock(x.raw.last_seen_ts) : '—') + '</td>' +
          '<td data-label="操作"><span class="gpu-qa-group">' + quickHtml +
            '<button type="button" class="gpu-qa" data-gpu-host-detail="' + hid + '">管理</button>' +
            '<button type="button" class="gpu-qa test" data-gpu-host-test="' + hid + '">' + (x.online ? '测试' : '重试') + '</button>' +
            delAct +
          '</span></td></tr>';

        mobCardsHtml += '<div class="gpu-mob-card' + cardCls + '">' +
          '<div class="gpu-mob-top"><div><input type="checkbox" class="gpu-cb gpu-host-cb" data-gpu-host-select="' + hid + '"' + checkedAttr + disabledCb + ' style="margin-right:6px" aria-label="选择主机" /><b class="mono">' + esc(x.name) + '</b>' + localBadge + ' ' + vpHtml + '</div>' +
            '<span class="gpu-st-pill ' + stCls + '">' + esc(x.statusLabel) + '</span></div>' +
          '<div class="gpu-mob-sub">' + esc(x.gpuSummary) + ' · <span class="mono">' + esc(x.addr) + '</span>' + (x.primaryAlgo ? ' · ' + esc(x.primaryAlgo) : '') + '</div>' +
          '<div class="gpu-mob-grid nums">' +
            '<div><span>实时算力</span><b' + (x.statusKind === 'stopped' ? ' style="color:var(--red)"' : '') + '>' + esc(x.online ? fmtHash(x.totalHash) : '离线') + '</b>' + (apiWarn ? '<div style="font-size:10px;color:var(--warn)">待接入 API</div>' : '') + '</div>' +
            '<div><span>均温 / 峰值</span><b' + (x.maxTemp >= 80 ? ' style="color:var(--warn)"' : '') + '>' + (x.online && x.hasTemp ? (x.avgTemp + '° / ' + x.maxTemp + '°') : '—') + '</b></div>' +
            '<div><span>功耗</span><b>' + (x.online && x.hasPower ? esc(fmtWatts(x.totalPower)) : '—') + '</b></div>' +
          '</div>' +
          '<div class="gpu-mob-actions">' + quickHtml +
            '<button type="button" class="gpu-qa" data-gpu-host-detail="' + hid + '">管理</button>' +
            '<button type="button" class="gpu-qa test" data-gpu-host-test="' + hid + '">' + (x.online ? '测试' : '重试') + '</button>' +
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

    var selList = selectedHostList(analyzed);
    var tpls = Array.isArray(st.templates) ? st.templates : [];
    var tplOpts = tpls.map(function (t) {
      return '<option value="' + esc(t.template_id) + '">' + esc(t.name || t.template_id) + ' · ' + esc(kindLabel(t.miner_kind)) + '</option>';
    }).join('');
    var bulkHtml = selList.length ? '<div class="gpu-bulk-bar">' +
      '<div class="gpu-bulk-left">已选 <b class="nums">' + selList.length + '</b> 台主机</div>' +
      '<div class="gpu-bulk-btns">' +
        '<button type="button" class="btn-primary btn-sm" id="gpuBulkStartBtn">启动矿工</button>' +
        '<button type="button" class="btn-sm" id="gpuBulkStopBtn">停止矿工</button>' +
        '<button type="button" class="btn-sm" id="gpuBulkRestartBtn">重启矿工</button>' +
        (tpls.length ? '<select id="gpuBulkTplSel" class="gpu-select" style="height:32px" title="选择本地矿池模板">' + tplOpts + '</select>' +
        '<button type="button" class="btn-sm" id="gpuBulkApplyTplBtn">应用模板</button>' : '') +
        '<input id="gpuBulkProfileInput" class="mono" style="height:32px;padding:0 8px;border-radius:8px;border:1px solid var(--line-strong);background:var(--panel);color:var(--text);font-size:12px;width:190px" placeholder="一行调参：--pl 150 --cclk 1470" />' +
        '<button type="button" class="btn-sm" id="gpuBulkTuneProfileBtn">应用一行调参</button>' +
        '<button type="button" class="btn-sm" id="gpuBulkTuneResetBtn">恢复基线</button>' +
        '<button type="button" class="btn-sm btn-danger" id="gpuBulkRebootBtn">重启主机</button>' +
        '<button type="button" class="btn-sm" id="gpuBulkClearBtn">取消选择</button>' +
      '</div></div>' : '';

    var tableHtml = '<div class="gpu-table-wrap gpu-desktop-only"><table class="gpu-host-table"><thead><tr>' +
      '<th style="width:32px">选</th>' +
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

    return kpiHtml +
      '<section class="gpu-card">' + stripHtml + toolbarHtml + bulkHtml + selRowHtml + renderDiscoveryAndPairing() + tableHtml +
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
    if (!list || !list.length) return '<div class="ca-tpl-empty" style="padding:18px 12px">尚未配置矿工实例。点击右上角「＋ 添加矿工实例」配置 SRBMiner-MULTI、XMRig 等矿工程序。</div>';
    return '<div class="gpu-inst-list">' + list.map(function (m, idx) {
      var editing = minerForm && minerForm.editIndex === idx;
      var tel = localMinerTelemetry(m.miner_id);
      var runBadge = '';
      if (tel) {
        if (tel.running) {
          runBadge = '<span class="badge b-green">运行中</span>';
          if (tel.api_ok && tel.hashrate_hs != null) runBadge += ' <b class="nums" style="font-size:12px">' + esc(fmtHash(tel.hashrate_hs)) + '</b>';
          else if (!tel.api_ok) runBadge += ' <span class="badge b-warn" title="' + esc(tel.last_error_code || '') + '">待接入 API</span>';
        } else {
          runBadge = '<span class="badge b-gray">已停止</span>';
        }
      }
      var argsText = formatMinerArgs(m.args || []);
      var apiText = m.api_url || '自动推导（留空时识别 --api-port / --http-port）';
      var workText = m.work_dir || '默认（程序所在目录）';
      var cfgText = m.config_path || '默认（工作目录\\config.json）';
      var poolTpl = m.active_template_name || '';
      return '<div class="gpu-inst-card' + (editing ? ' gpu-row-editing' : '') + '">' +
        '<div class="gpu-inst-head"><div style="min-width:0"><b class="mono" style="font-size:14px">' + esc(m.miner_id) + '</b> ' +
          '<span class="gpu-sw-tag">' + esc(kindLabel(m.kind)) + '</span>' + (m.name ? ' <span style="color:var(--muted);font-size:12px">' + esc(m.name) + '</span>' : '') +
          ' ' + runBadge + '</div>' +
          '<div style="display:flex;gap:6px;flex:0 0 auto">' +
            '<button type="button" class="btn-sm" data-node-miner-edit="' + idx + '">' + (editing ? '编辑中' : '编辑') + '</button>' +
            '<button type="button" class="btn-sm btn-danger" data-node-miner-del="' + idx + '">删除</button>' +
          '</div></div>' +
        '<div class="gpu-inst-kv">' +
          '<span>程序路径</span><code>' + esc(m.exe_path || '-') + '</code>' +
          '<span>启动参数</span><code>' + esc(argsText || '（无）') + '</code>' +
          '<span>算力接口</span><code>' + esc(apiText) + '</code>' +
        '</div>' +
        '<div style="margin-top:7px;font-size:11px;color:var(--muted);overflow-wrap:anywhere">工作目录：<span class="mono">' + esc(workText) + '</span> · 配置文件：<span class="mono">' + esc(cfgText) + '</span>' + (poolTpl ? ' · 当前模板：' + esc(poolTpl) : '') + '</div>' +
      '</div>';
    }).join('') + '</div>';
  }

  function renderSettingsTab() {
    var st = gatewayStatus || {};
    var ns = nodeStatus || {};
    var d = nodeDraft || draftFromNode(ns);
    var ver = getAppVersion();
    var tpls = Array.isArray(st.templates) ? st.templates : [];
    var hosts = Array.isArray(st.hosts) ? st.hosts : [];
    var pureLocal = isPureLocalGpuMode(st, hosts);
    var settingsMode = resolveGpuMode(st, hosts, ns);
    var showGateway = !pureLocal || settingsGatewayExpanded;
    var modeBadgeText = settingsMode.kind === 'local' ? 'GPU 本机模式' : (settingsMode.kind === 'gw-unenrolled' ? '未纳管服务端' : (st.enrolled ? '● 已纳管' : '未纳管服务端'));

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
          '<span class="badge ' + (settingsMode.kind === 'local' ? 'b-blue' : (st.enrolled ? 'b-green' : 'b-gray')) + '">' + esc(modeBadgeText) + '</span>' +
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
    var editingMiner = minerDrawerOpen && mf.editIndex >= 0;

    var drawerHtml = '';
    if (minerDrawerOpen) {
      var apiHint = minerApiHintText(mf.args_text, mf.api_url);
      var ocModelKey = minerOcModel || detectLocalGpuModelKey();
      var ocModelDef = findOcPresetModel(ocModelKey);
      var ocPresetKey = minerOcPreset || 'balanced';
      var ocSnippet = ocPresetKey === 'custom' ? '' : (ocModelDef.presets[ocPresetKey] || '');
      var ocKindSupported = mf.kind === 'srb';
      var ocPresetHint = !ocKindSupported
        ? (mf.kind === 'xmrig' ? 'XMRig 不支持 GPU 启动参数超频' : '当前仅支持 SRBMiner-MULTI 预设')
        : '预设仅作参考，受显卡体质/驱动/算法影响；需保存并重启矿工生效';
      var ocModelOpts = GPU_OC_PRESET_MODELS.map(function (m) {
        return '<option value="' + esc(m.key) + '"' + (m.key === ocModelKey ? ' selected' : '') + '>' + esc(m.label) + '</option>';
      }).join('');
      var ocPresetOpts = ['stock', 'eco', 'balanced', 'perf', 'custom'].map(function (k) {
        return '<option value="' + esc(k) + '"' + (k === ocPresetKey ? ' selected' : '') + '>' + esc(GPU_OC_PRESET_LABELS[k] || k) + '</option>';
      }).join('');
      var ocPresetHtml = '<div class="gpu-miner-preset-box" id="gpuMinerOcPresetBox">' +
        '<div class="gpu-miner-preset-head"><b>矿工参数超频预设</b><span class="gpu-preset-note">SRBMiner-MULTI 启动参数</span></div>' +
        '<div class="gpu-drawer-grid">' +
          '<div class="gpu-drawer-field"><label for="gpuOcPresetModel">参考显卡型号</label><select id="gpuOcPresetModel">' + ocModelOpts + '</select></div>' +
          '<div class="gpu-drawer-field"><label for="gpuOcPresetKey">超频档位</label><select id="gpuOcPresetKey">' + ocPresetOpts + '</select></div>' +
        '</div>' +
        '<div class="gpu-drawer-field"><label>将填入的启动参数片段</label><div class="gpu-preset-preview" id="gpuOcPresetPreview">' + esc(ocSnippet || '（自定义：保留当前启动参数，请手动维护）') + '</div></div>' +
        '<div class="gpu-preset-actions"><button type="button" class="btn-sm" id="gpuOcPresetFillBtn"' + (ocKindSupported && ocSnippet ? '' : ' disabled') + '>填入启动参数</button>' +
          '<span class="gpu-preset-hint" id="gpuOcPresetHint">' + esc(ocPresetHint) + '</span></div>' +
      '</div>';
      drawerHtml = '<div class="gpu-inst-drawer" id="gpuMinerDrawer">' +
        '<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;margin-bottom:10px"><b style="font-size:13.5px">' + (editingMiner ? '编辑矿工实例' : '添加矿工实例') + '</b><button type="button" class="btn-sm" id="gpuNodeMinerCancel">取消</button></div>' +
        (editingMiner ? '<div class="gpu-edit-hint">正在编辑矿工实例 <b class="mono">' + esc(mf.miner_id) + '</b>：修改后点击「更新矿工实例」原地保存；修改 miner_id 时不能与其他实例重复。</div>' : '') +
        '<div class="gpu-drawer-grid">' +
          '<div class="gpu-drawer-field"><label for="gpuNodeMinerId">矿工 ID *</label><input id="gpuNodeMinerId" class="mono" value="' + esc(mf.miner_id) + '" placeholder="如 srb-main" /></div>' +
          '<div class="gpu-drawer-field"><label for="gpuNodeMinerName">显示名称</label><input id="gpuNodeMinerName" value="' + esc(mf.name) + '" placeholder="显示名称（可选）" /></div>' +
        '</div>' +
        '<div class="gpu-drawer-field"><label for="gpuNodeMinerKind">挖矿软件</label><select id="gpuNodeMinerKind">' + minerKindOptionsHtml(mf.kind) + '</select></div>' +
        '<div class="gpu-drawer-field"><label for="gpuNodeMinerExe">可执行程序绝对路径 *</label><input id="gpuNodeMinerExe" class="mono" value="' + esc(mf.exe_path) + '" placeholder="D:\\miners\\SRBMiner-MULTI.exe" /></div>' +
        '<div class="gpu-drawer-field"><label for="gpuNodeMinerArgs">启动参数 <span style="font-weight:500;color:var(--muted)">（空格或换行分隔，含空格路径请加引号）</span></label><textarea id="gpuNodeMinerArgs" rows="3" placeholder="附加启动参数（以及矿池/钱包参数）；示例：--disable-cpu --api-enable --api-port 21550">' + esc(mf.args_text) + '</textarea></div>' +
        ocPresetHtml +
        '<div class="gpu-drawer-field"><label for="gpuNodeMinerApi">算力摘要接口 <span id="gpuNodeMinerApiHint" class="gpu-api-hint' + (apiHint.muted ? ' muted' : '') + '">' + esc(apiHint.text) + '</span></label><input id="gpuNodeMinerApi" class="mono" value="' + esc(mf.api_url) + '" placeholder="留空自动推导，或 http://127.0.0.1:21550" /></div>' +
        '<details class="gpu-adv-details" id="gpuNodeMinerAdv"><summary>高级路径设置（可选，默认自动推导）</summary><div class="gpu-adv-details-body">' +
          '<div class="gpu-drawer-field"><label for="gpuNodeMinerWork">work_dir 工作目录（可选，留空默认取软件所在目录）</label><input id="gpuNodeMinerWork" class="mono" value="' + esc(mf.work_dir) + '" placeholder="work_dir 工作目录（可选，留空默认取软件所在目录）" /></div>' +
          '<div class="gpu-drawer-field"><label for="gpuNodeMinerCfg">配置文件路径</label><input id="gpuNodeMinerCfg" class="mono" value="' + esc(mf.config_path) + '" placeholder="留空默认 工作目录\\config.json" /></div>' +
        '</div></details>' +
        '<div style="display:flex;gap:8px;justify-content:flex-end">' +
          '<button type="button" class="btn-sm" id="gpuNodeMinerCancelBottom">取消</button>' +
          '<button type="button" class="btn-primary btn-sm" id="gpuNodeMinerAdd">' + (editingMiner ? '更新矿工实例' : '保存矿工实例') + '</button>' +
        '</div>' +
      '</div>';
    }

    var minerListHint = pureLocal
      ? '共 ' + (d.miners || []).length + ' 个 · 纯 GPU 本机模式，可直接通过启动参数配置矿池与钱包'
      : '共 ' + (d.miners || []).length + ' 个 · 钱包与矿池可在上方站点本地模板或启动参数中配置';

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
          '<button type="button" class="btn-soft btn-sm" id="gpuNodeSaveCfg">保存本机配置</button>' +
          '<button type="button" class="btn-soft btn-sm" id="gpuNodePairWindow">' + esc(pairWindowLabel) + '</button>' +
        '</div>' +
      '</div>' +
      '<div class="gpu-mini-table-wrap">' +
        '<div class="gpu-mini-table-head"><span>本机矿工实例 <span style="font-size:11.5px;font-weight:500;color:var(--muted);margin-left:6px">' + esc(minerListHint) + '</span></span>' +
          '<button type="button" class="btn-primary btn-sm" id="gpuNodeMinerNew">＋ 添加矿工实例</button></div>' +
        '<div class="gpu-node-workspace" style="padding:12px 14px">' +
          renderMinerRows(d.miners) +
          drawerHtml +
        '</div>' +
      '</div></section>';

    var modeBarHtml = pureLocal
      ? '<div class="gpu-settings-modebar"><div class="gpu-modebar-left"><span class="gpu-modebar-dot"></span><b>纯 GPU 本机模式</b><span>仅本机显卡管理；可展开接入服务端或配置本地矿池模板</span></div>' +
        '<button type="button" class="btn-sm" id="gpuModeToggleBtn">' + (settingsGatewayExpanded ? '收起服务端接入与矿池模板 ▴' : '接入服务端 或 配置矿池模板 ▾') + '</button></div>'
      : '';
    return '<div class="gpu-settings-stack">' + modeBarHtml + (showGateway ? card1 : '') + card2 + '</div>';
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
          var gHashN = gpuHashFor(item, g);
          var gHash = gHashN > 0 ? fmtHash(gHashN) : '—';
          var oc = gpuOcStateInfo(g, item.raw.host_id, g.device_id);
          var coreOff = g.core_offset_mhz != null ? Math.round(Number(g.core_offset_mhz)) + ' MHz' : '—';
          var memOff = g.mem_offset_mhz != null ? Math.round(Number(g.mem_offset_mhz)) + ' MHz' : '—';
          return '<tr' + (g.oc_state === 'failed' ? ' class="row-err"' : '') + '>' +
            '<td class="mono">' + esc(g.device_id) + '</td>' +
            '<td>' + esc((g.vendor ? g.vendor + ' ' : '') + (g.model || '-')) + (g.vram_mb ? ' (' + Math.round(g.vram_mb / 1024) + 'G)' : '') + '</td>' +
            '<td class="nums" style="color:var(--ok);font-weight:600">' + esc(gHash) + '</td>' +
            '<td class="nums">' + (g.temp_c != null ? Math.round(g.temp_c) + '°C' : '—') + '</td>' +
            '<td class="nums">' + (g.fan_pct != null ? Math.round(g.fan_pct) + '%' : '—') + '</td>' +
            '<td class="nums">' + (g.power_w != null ? Math.round(g.power_w) + 'W' + (g.power_limit_w ? '/' + Math.round(g.power_limit_w) + 'W' : '') : '—') + '</td>' +
            '<td class="nums">' + (g.core_clock_mhz ? Math.round(g.core_clock_mhz) : '—') + ' / ' + (g.mem_clock_mhz ? Math.round(g.mem_clock_mhz) : '—') + ' MHz</td>' +
            '<td class="nums">' + esc(coreOff) + ' / ' + esc(memOff) + '<div style="margin-top:2px"><span class="gpu-oc-badge ' + oc.cls + '" title="' + esc(oc.title) + '">' + esc(oc.label) + '</span></div></td>' +
            '<td style="white-space:nowrap"><button type="button" class="gpu-qa" data-gpu-oc-open="' + esc(item.raw.host_id) + '" data-gpu-device="' + esc(g.device_id) + '">超频</button></td></tr>';
        }).join('') : '<tr><td colspan="9" style="text-align:center;color:var(--muted);padding:14px">暂无逐卡遥测数据（点击「刷新全部」采集）</td></tr>';
        var minerRows = miners.length ? miners.map(function (m) {
          var pool = (m.pool_summary && m.pool_summary.pool_host_masked) ? m.pool_summary.pool_host_masked : '—';
          var shares = (m.accepted_shares != null || m.rejected_shares != null) ? ((m.accepted_shares || 0) + ' / ' + (m.rejected_shares || 0)) : '—';
          var apiBadge = m.api_ok ? '<span class="gpu-api-dot"></span>正常' : (m.running ? '<span class="gpu-api-dot err"></span>待接入' : '—');
          var apiNote = m.effective_api_url || m.last_error_code || '';
          var disabledOps = item.online ? '' : ' disabled';
          return '<tr><td class="mono">' + esc(m.miner_id) + '</td><td>' + esc(kindLabel(m.kind)) + '</td>' +
            '<td>' + (m.running ? '<span class="badge b-green">运行中</span>' : '<span class="badge b-red">已停止</span>') + '</td>' +
            '<td class="mono">' + esc(m.algorithm || '—') + '</td><td class="nums">' + esc(m.hashrate_hs != null ? fmtHash(m.hashrate_hs) : (m.running && !m.api_ok ? '待接入' : '—')) + '</td>' +
            '<td class="nums">' + esc(shares) + '</td>' +
            '<td title="' + esc(apiNote) + '">' + apiBadge + '</td>' +
            '<td>' + esc(m.active_template_name || '—') + ' <span class="mono" style="color:var(--muted)">' + esc(pool) + '</span></td>' +
            '<td style="white-space:nowrap"><button type="button" class="btn-sm" data-gpu-wb-op="miner_start" data-gpu-wb-miner="' + esc(m.miner_id) + '"' + (m.running ? ' disabled' : disabledOps) + '>启动</button> ' +
              '<button type="button" class="btn-sm" data-gpu-wb-op="miner_stop" data-gpu-wb-miner="' + esc(m.miner_id) + '"' + (!m.running ? ' disabled' : disabledOps) + '>停止</button> ' +
              '<button type="button" class="btn-sm" data-gpu-wb-op="miner_restart" data-gpu-wb-miner="' + esc(m.miner_id) + '"' + disabledOps + '>重启</button></td></tr>';
        }).join('') : '<tr><td colspan="9" style="text-align:center;color:var(--muted);padding:14px">尚未配置或未上报矿工实例</td></tr>';
        var tpls = Array.isArray(gatewayStatus && gatewayStatus.templates) ? gatewayStatus.templates : [];
        var tplOpts = tpls.map(function (t) {
          return '<option value="' + esc(t.template_id) + '" data-tpl-kind="' + esc(t.miner_kind || '') + '">' + esc(t.name || t.template_id) + ' · ' + esc(kindLabel(t.miner_kind)) + '</option>';
        }).join('');
        var devOpts = gpus.map(function (g, gi) {
          return '<option value="' + esc(g.device_id) + '">' + esc((g.device_id || ('GPU ' + gi)) + ' · ' + (g.model || 'GPU') + (g.temp_c != null ? ' · ' + Math.round(g.temp_c) + '°C' : '')) + '</option>';
        }).join('');
        html += '<div class="modal-mask" id="gpuDetailModal"><div class="sheet" style="max-width:920px;max-height:90vh;overflow:auto">' +
          '<div class="card-head"><div><div class="card-title">' + esc(item.name) + (item.local ? ' <span class="gpu-local-tag">本机</span>' : ' <span class="badge b-gray">局域网</span>') + ' · 主机管理与单卡调参</div>' +
          '<div class="stat-label mono" style="margin-top:3px">' + esc(item.raw.host_id) + ' · ' + esc(item.addr) + '</div></div>' +
          '<button type="button" class="btn-sm" id="gpuDetailCloseBtn">关闭</button></div>' +
          '<div class="gpu-detail-grid">' +
            '<div class="gpu-detail-kv"><span>状态</span><b>' + esc(item.statusLabel) + '</b></div>' +
            '<div class="gpu-detail-kv"><span>系统 / Agent</span><b>' + esc((tel.os_version || 'Windows') + (tel.agent_version ? ' · v' + tel.agent_version : '')) + '</b></div>' +
            '<div class="gpu-detail-kv"><span>运行时间 / 最近在线</span><b class="nums">' + esc(fmtDur(tel.uptime_sec) + ' · ' + (item.raw.last_seen_ts ? fmtStamp(item.raw.last_seen_ts) : '—')) + '</b></div>' +
          '</div>' +
          '<div style="font-size:13px;font-weight:700;margin:8px 0 6px">逐卡遥测与单卡超频 <span style="font-size:11px;font-weight:500;color:var(--muted)">点击任意显卡行「超频」单独设置偏移 / 功耗墙 / 风扇</span></div>' +
          '<div class="gpu-gw-table-wrap"><table><thead><tr><th>GPU</th><th>型号 / 显存</th><th>单卡算力</th><th>温度</th><th>风扇</th><th>功耗 / 上限</th><th>核心 / 显存频率</th><th>超频偏移 / 状态</th><th>操作</th></tr></thead><tbody>' + gpuRows + '</tbody></table></div>' +
          '<div style="font-size:13px;font-weight:700;margin:10px 0 6px">矿工实例（远程启停）</div>' +
          '<div class="gpu-gw-table-wrap"><table><thead><tr><th>ID</th><th>软件</th><th>状态</th><th>算法</th><th>算力</th><th>A / R</th><th>API</th><th>模板 / 脱敏矿池</th><th>操作</th></tr></thead><tbody>' + minerRows + '</tbody></table></div>' +
          (tpls.length ? '<div class="gpu-wb-sec"><div class="gpu-wb-sec-h">切换本地矿池模板</div>' +
            '<div class="gpu-wb-row"><select id="gpuWbTemplateSel" style="min-width:240px">' + tplOpts + '</select>' +
            '<button type="button" class="btn-primary btn-sm" id="gpuWbApplyTplBtn"' + (item.online ? '' : ' disabled') + '>应用到匹配矿工</button>' +
            '<span style="font-size:11.5px;color:var(--muted)">按模板的挖矿软件类型匹配矿工实例；模板在「网关与节点设置」保存</span></div></div>' : '') +
          '<div class="gpu-wb-sec"><div class="gpu-wb-sec-h">单卡超频管理 <span style="font-size:11px;font-weight:500;color:var(--muted)">每张显卡独立配置、独立回滚；离线主机只读</span></div>' +
            '<div style="font-size:11.5px;color:var(--muted)">在上方逐卡列表点击「超频」打开单卡抽屉，可设置核心频率偏移、显存频率偏移、功耗墙、风扇策略，并独立应用或恢复默认基线。调参需先在「网关与节点设置」开启网关允许调参及目标主机本地门禁；应用失败或回读不一致会自动恢复基线。</div></div>' +
          '<div class="gpu-wb-foot"><label class="gpu-risk-ack"><input type="checkbox" id="gpuWbRiskAck" /> <span>我已知晓高风险并确认执行（重启主机前必须勾选）</span></label>' +
            '<div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap"><label style="font-size:12px;color:var(--text-2)">延迟秒</label><input id="gpuWbDelay" type="number" min="0" max="60" value="0" style="width:72px;height:30px;border-radius:8px;border:1px solid var(--line-strong);background:var(--panel);color:var(--text);padding:0 7px" />' +
            '<button type="button" class="btn-sm btn-danger" id="gpuWbRebootBtn"' + (item.online ? '' : ' disabled') + '>重启 GPU 主机</button></div></div>' +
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
    html += renderOcModal();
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
    var allAnalyzed = rawHosts.map(analyzeHost);
    var analyzed = allAnalyzed.filter(function (x) { return !isPureGatewayHost(x); });
    var body = activeSubTab === 'settings'
      ? (gatewayStatus || nodeStatus ? renderSettingsTab() : '<p class="stat-label">正在读取 GPU 网关与本机节点设置…</p>')
      : (gatewayStatus ? renderMinersTab(analyzed, allAnalyzed) : '<p class="stat-label">正在读取 GPU 矿机列表…</p>');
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
    var wantLocalTuning = !!(nodeDraft && nodeDraft.allow_tuning);
    var localOnly = !(gatewayStatus && gatewayStatus.enrolled);
    return apiCall('/api/gpu-node/config', 'POST', nodeDraft).then(function () {
      if (!localOnly) return null;
      return apiCall('/api/gpu-gateway/tuning-enabled', 'POST', { enabled: wantLocalTuning }).then(function () {
        if (gatewayStatus) gatewayStatus.allow_tuning = wantLocalTuning;
      }).catch(function () {});
    }).then(function () {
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
    var modeToggle = el.querySelector('#gpuModeToggleBtn');
    if (modeToggle) modeToggle.onclick = function () { settingsGatewayExpanded = !settingsGatewayExpanded; render(); };
    el.querySelectorAll('[data-gpu-host-select]').forEach(function (cb) {
      cb.onchange = function () {
        var id = cb.getAttribute('data-gpu-host-select');
        if (id) { if (cb.checked) selectedHosts[id] = true; else delete selectedHosts[id]; }
        render();
      };
    });
    el.querySelectorAll('[data-gpu-host-quick]').forEach(function (b) {
      b.onclick = function () {
        var id = b.getAttribute('data-gpu-host-key');
        var act = b.getAttribute('data-gpu-host-quick');
        var x = findAnalyzedHost(id);
        if (!x) { toastMsg('主机不存在或已离线', true); return; }
        runMinerActionOnHosts([x], act);
      };
    });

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

    function bulkHosts() { return selectedHostList(currentAnalyzedHosts()); }
    var bStart = el.querySelector('#gpuBulkStartBtn');
    if (bStart) bStart.onclick = function () { runMinerActionOnHosts(bulkHosts(), 'miner_start'); };
    var bStop = el.querySelector('#gpuBulkStopBtn');
    if (bStop) bStop.onclick = function () { runMinerActionOnHosts(bulkHosts(), 'miner_stop'); };
    var bRestart = el.querySelector('#gpuBulkRestartBtn');
    if (bRestart) bRestart.onclick = function () { runMinerActionOnHosts(bulkHosts(), 'miner_restart'); };
    var bApplyTpl = el.querySelector('#gpuBulkApplyTplBtn');
    if (bApplyTpl) bApplyTpl.onclick = function () {
      var sel = el.querySelector('#gpuBulkTplSel');
      applyTemplateToHosts(bulkHosts(), sel ? sel.value : '');
    };
    var bProf = el.querySelector('#gpuBulkTuneProfileBtn');
    if (bProf) bProf.onclick = function () {
      var hosts = bulkHosts();
      var targets = gpuTargetsFor(hosts);
      var input = el.querySelector('#gpuBulkProfileInput');
      var text = String(input ? input.value : '').trim();
      if (!targets.length) { toastMsg('所选主机暂无 GPU 遥测设备，请先刷新全部', true); return; }
      if (!text) { toastMsg('请填写一行调参参数，如 --pl 150 --cclk 1470 --mclk 5001', true); return; }
      if (!window.confirm('高风险：确认对所选主机的 ' + targets.length + ' 张 GPU 应用一行调参？失败会自动回滚基线。')) return;
      sendGatewayAction({ action: 'tune_profile', targets: targets, params: { profile_text: text }, acknowledge_risk: true }, '应用一行调参');
    };
    var bReset = el.querySelector('#gpuBulkTuneResetBtn');
    if (bReset) bReset.onclick = function () {
      var targets = gpuTargetsFor(bulkHosts());
      if (!targets.length) { toastMsg('所选主机暂无 GPU 遥测设备，请先刷新全部', true); return; }
      if (!window.confirm('高风险：确认将所选主机 ' + targets.length + ' 张 GPU 恢复到基线参数？')) return;
      sendGatewayAction({ action: 'tune_reset', targets: targets, params: {}, acknowledge_risk: true }, '恢复基线');
    };
    var bReboot = el.querySelector('#gpuBulkRebootBtn');
    if (bReboot) bReboot.onclick = function () {
      var hosts = bulkHosts();
      if (!hosts.length) return;
      if (!window.confirm('高风险：确认重启所选 ' + hosts.length + ' 台 GPU 主机？主机会立即断开。')) return;
      sendGatewayAction({ action: 'host_reboot', targets: hosts.map(function (x) { return { host_id: x.raw.host_id }; }), params: { delay_sec: 0 }, acknowledge_risk: true }, '重启 GPU 主机');
    };
    var bClear = el.querySelector('#gpuBulkClearBtn');
    if (bClear) bClear.onclick = function () { selectedHosts = {}; render(); };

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

    function wbHost() { return findAnalyzedHost(detailHostId); }
    function wbDevice() {
      var dsel = el.querySelector('#gpuWbDeviceSel');
      return dsel ? String(dsel.value || '') : '';
    }
    el.querySelectorAll('[data-gpu-wb-op]').forEach(function (b) {
      b.onclick = function () {
        var host = wbHost();
        if (!host) { toastMsg('主机不存在或已离线', true); return; }
        var act = b.getAttribute('data-gpu-wb-op');
        var mid = b.getAttribute('data-gpu-wb-miner');
        var label = act === 'miner_start' ? '启动矿工' : (act === 'miner_stop' ? '停止矿工' : '重启矿工');
        sendGatewayAction({ action: act, targets: [{ host_id: host.raw.host_id, miner_id: mid }], params: {} }, label);
      };
    });
    var wbApplyTpl = el.querySelector('#gpuWbApplyTplBtn');
    if (wbApplyTpl) wbApplyTpl.onclick = function () {
      var host = wbHost();
      if (!host) return;
      var sel = el.querySelector('#gpuWbTemplateSel');
      applyTemplateToHosts([host], sel ? sel.value : '');
    };
    var wbPower = el.querySelector('#gpuWbPowerBtn');
    if (wbPower) wbPower.onclick = function () {
      var host = wbHost(); if (!host) return;
      var dev = wbDevice(); if (!dev) { toastMsg('暂无 GPU 设备', true); return; }
      var raw = String((el.querySelector('#gpuWbWatts') || {}).value || '').trim();
      var watts = Number(raw);
      if (!raw || !isFinite(watts) || watts < 50 || watts > 1200) { toastMsg('功耗墙必须在 50-1200 W 之间', true); return; }
      if (!workbenchRiskAck()) return;
      sendGatewayAction({ action: 'tune_power_limit', targets: [{ host_id: host.raw.host_id, device_id: dev }], params: { watts: Math.round(watts) }, acknowledge_risk: true }, '应用功耗墙');
    };
    var wbFan = el.querySelector('#gpuWbFanBtn');
    if (wbFan) wbFan.onclick = function () {
      var host = wbHost(); if (!host) return;
      var dev = wbDevice(); if (!dev) { toastMsg('暂无 GPU 设备', true); return; }
      var mode = String((el.querySelector('#gpuWbFanMode') || {}).value || 'auto');
      var params = { fan_mode: mode };
      if (mode === 'manual') {
        var raw = String((el.querySelector('#gpuWbFanPct') || {}).value || '').trim();
        var pct = Number(raw);
        if (!raw || !isFinite(pct) || pct < 20 || pct > 100) { toastMsg('手动风扇转速必须在 20-100 之间', true); return; }
        params.fan_percent = Math.round(pct);
      }
      if (!workbenchRiskAck()) return;
      sendGatewayAction({ action: 'tune_fan', targets: [{ host_id: host.raw.host_id, device_id: dev }], params: params, acknowledge_risk: true }, '应用风扇设置');
    };
    var wbProfile = el.querySelector('#gpuWbProfileBtn');
    if (wbProfile) wbProfile.onclick = function () {
      var host = wbHost(); if (!host) return;
      var dev = wbDevice(); if (!dev) { toastMsg('暂无 GPU 设备', true); return; }
      var text = String((el.querySelector('#gpuWbProfile') || {}).value || '').trim();
      if (!text) { toastMsg('请填写一行调参参数，如 --pl 150 --cclk 1470 --mclk 5001', true); return; }
      if (!workbenchRiskAck()) return;
      sendGatewayAction({ action: 'tune_profile', targets: [{ host_id: host.raw.host_id, device_id: dev }], params: { profile_text: text }, acknowledge_risk: true }, '应用一行调参');
    };
    var wbReset = el.querySelector('#gpuWbResetBtn');
    if (wbReset) wbReset.onclick = function () {
      var host = wbHost(); if (!host) return;
      var dev = wbDevice(); if (!dev) { toastMsg('暂无 GPU 设备', true); return; }
      if (!workbenchRiskAck()) return;
      sendGatewayAction({ action: 'tune_reset', targets: [{ host_id: host.raw.host_id, device_id: dev }], params: {}, acknowledge_risk: true }, '恢复基线');
    };
    var wbReboot = el.querySelector('#gpuWbRebootBtn');
    if (wbReboot) wbReboot.onclick = function () {
      var host = wbHost(); if (!host) return;
      var raw = String((el.querySelector('#gpuWbDelay') || {}).value || '0').trim();
      var delay = Number(raw || 0);
      if (!isFinite(delay) || delay < 0 || delay > 60) { toastMsg('延迟重启秒数必须在 0-60 之间', true); return; }
      if (!workbenchRiskAck()) return;
      if (!window.confirm('确认重启 GPU 主机 ' + host.name + '？主机会立即断开。')) return;
      sendGatewayAction({ action: 'host_reboot', targets: [{ host_id: host.raw.host_id }], params: { delay_sec: Math.round(delay) }, acknowledge_risk: true }, '重启 GPU 主机');
    };

    function ocTarget() {
      var host = findAnalyzedHost(ocHostId);
      if (!host) return null;
      var gpu = null;
      (host.gpus || []).some(function (g) { if (g && g.device_id === ocDeviceId) { gpu = g; return true; } return false; });
      if (!gpu) return null;
      return { host: host, gpu: gpu };
    }
    function ocWritable(host) {
      var st = gatewayStatus || {};
      return !!(host && host.online && st.allow_tuning !== false && hostTuneReady(host));
    }
    function closeOc() { ocHostId = ''; ocDeviceId = ''; render(); }
    function syncOcDraft(sel) {
      if (!ocHostId || !ocDeviceId) return;
      var key = ocKey(ocHostId, ocDeviceId);
      var d = ocDrafts[key] || {};
      var coreEl = el.querySelector('#gpuOcCoreOffset');
      var memEl = el.querySelector('#gpuOcMemOffset');
      var coreLockEl = el.querySelector('#gpuOcCoreLock');
      var memLockEl = el.querySelector('#gpuOcMemLock');
      var wattsEl = el.querySelector('#gpuOcWatts');
      var fanModeEl = el.querySelector('#gpuOcFanMode');
      var fanPctEl = el.querySelector('#gpuOcFanPct');
      if (coreEl && !coreEl.disabled) d.core_offset_mhz = coreEl.value;
      if (memEl && !memEl.disabled) d.mem_offset_mhz = memEl.value;
      if (coreLockEl && !coreLockEl.disabled) d.core_clock_lock_mhz = coreLockEl.value;
      if (memLockEl && !memLockEl.disabled) d.mem_clock_lock_mhz = memLockEl.value;
      if (wattsEl && !wattsEl.disabled) d.watts = wattsEl.value;
      if (fanModeEl && !fanModeEl.disabled) d.fan_mode = fanModeEl.value;
      if (fanPctEl && !fanPctEl.disabled) d.fan_percent = fanPctEl.value;
      if (sel === '#gpuOcFanMode' || sel === '#gpuOcFanPct') d.fan_dirty = true;
      d.dirty = true;
      ocDrafts[key] = d;
    }
    el.querySelectorAll('[data-gpu-oc-open]').forEach(function (b) {
      b.onclick = function () {
        ocHostId = b.getAttribute('data-gpu-oc-open') || '';
        ocDeviceId = b.getAttribute('data-gpu-device') || '';
        render();
      };
    });
    var ocTop = el.querySelector('[data-gpu-oc-top]');
    if (ocTop) ocTop.onclick = function () {
      var gid = gatewayIdentity();
      var lh = gid.localHost;
      if (!lh || !(lh.gpus || []).length) { toastMsg('尚未采集到本机显卡', true); return; }
      var first = lh.gpus[0];
      ocHostId = lh.raw.host_id;
      ocDeviceId = first.device_id;
      render();
    };
    el.querySelectorAll('[data-gpu-oc-enable]').forEach(function (cb) {
      cb.onchange = function () {
        var hid = cb.getAttribute('data-gpu-host') || '';
        var did = cb.getAttribute('data-gpu-device') || '';
        var key = ocKey(hid, did);
        if (cb.checked) delete ocEnabled[key]; else ocEnabled[key] = false;
        if (ocHostId === hid && ocDeviceId === did && !cb.checked) { /* keep drawer open as read-only */ }
        render();
      };
    });
    el.querySelectorAll('[data-gpu-oc-reset]').forEach(function (b) {
      b.onclick = function () {
        var hid = b.getAttribute('data-gpu-oc-reset') || '';
        var did = b.getAttribute('data-gpu-device') || '';
        var host = findAnalyzedHost(hid);
        if (!host) { toastMsg('主机不存在或已离线', true); return; }
        if (!ocWritable(host)) { toastMsg('当前不可写：请确认主机在线且已开启允许调参', true); return; }
        if (!gpuOcEnabled(hid, did)) { toastMsg('该显卡超频开关未启用', true); return; }
        sendGatewayAction({ action: 'tune_reset', targets: [{ host_id: hid, device_id: did }], params: {}, acknowledge_risk: true }, '恢复默认基线').then(function (res) {
          if (res && reportSummary(res).failed === 0) { delete ocDrafts[ocKey(hid, did)]; render(); }
        });
      };
    });
    var ocClose = el.querySelector('#gpuOcCloseBtn');
    if (ocClose) ocClose.onclick = closeOc;
    var ocCancel = el.querySelector('#gpuOcCancelBtn');
    if (ocCancel) ocCancel.onclick = closeOc;
    var ocMask = el.querySelector('#gpuOcModal');
    if (ocMask) ocMask.addEventListener('click', function (ev) { if (ev.target === ocMask) closeOc(); });
    ['#gpuOcCoreOffset', '#gpuOcMemOffset', '#gpuOcCoreLock', '#gpuOcMemLock', '#gpuOcWatts', '#gpuOcFanMode', '#gpuOcFanPct'].forEach(function (sel) {
      var inp = el.querySelector(sel);
      if (!inp) return;
      var onEdit = function () { syncOcDraft(sel); };
      inp.addEventListener('input', onEdit);
      inp.addEventListener('change', function () {
        if (sel === '#gpuOcFanMode') {
          var pct = el.querySelector('#gpuOcFanPct');
          var cap = ocTarget();
          var fanCap = ocRange(cap && cap.gpu && cap.gpu.tuning_caps ? cap.gpu.tuning_caps.fan : null, 25, 100, 1);
          if (pct) pct.disabled = !fanCap.supported || inp.value !== 'manual';
        }
        onEdit();
      });
    });
    var ocApply = el.querySelector('#gpuOcApplyBtn');
    if (ocApply) ocApply.onclick = function () {
      var target = ocTarget();
      if (!target) { toastMsg('显卡不存在或已离线', true); return; }
      var host = target.host, gpu = target.gpu;
      if (!ocWritable(host)) { toastMsg('当前不可写：请确认主机在线且已开启允许调参', true); return; }
      if (!gpuOcEnabled(host.raw.host_id, gpu.device_id)) { toastMsg('该显卡超频开关未启用，请先在列表勾选启用', true); return; }
      var caps = gpu.tuning_caps || {};
      var coreCap = ocRange(caps.core_clock_offset, -500, 300, 5);
      var memCap = ocRange(caps.mem_clock_offset, -1000, 1500, 5);
      var coreLockCap = ocRange(caps.core_clock_lock, 300, 3500, 1);
      var memLockCap = ocRange(caps.mem_clock_lock, 400, 16000, 1);
      var powerCap = ocRange(caps.power_limit, 50, 1200, 1);
      var fanCap = ocRange(caps.fan, 25, 100, 1);
      var params = {};
      function numVal(sel) {
        var inp = el.querySelector(sel);
        var raw = inp ? String(inp.value || '').trim() : '';
        if (raw === '') return null;
        var v = Number(raw);
        return isFinite(v) ? v : NaN;
      }
      if (coreCap.supported) {
        var cv = numVal('#gpuOcCoreOffset');
        if (cv === null || isNaN(cv)) { toastMsg('请填写核心频率偏移', true); return; }
        if (cv < coreCap.min || cv > coreCap.max) { toastMsg('核心频率偏移必须在 ' + coreCap.min + ' ~ ' + coreCap.max + ' MHz 之间', true); return; }
        params.core_offset_mhz = Math.round(cv);
      }
      if (memCap.supported) {
        var mv = numVal('#gpuOcMemOffset');
        if (mv === null || isNaN(mv)) { toastMsg('请填写显存频率偏移', true); return; }
        if (mv < memCap.min || mv > memCap.max) { toastMsg('显存频率偏移必须在 ' + memCap.min + ' ~ ' + memCap.max + ' MHz 之间', true); return; }
        params.mem_offset_mhz = Math.round(mv);
      }
      if (coreLockCap.supported) {
        var clv = numVal('#gpuOcCoreLock');
        if (clv !== null) {
          if (isNaN(clv) || clv < coreLockCap.min || clv > coreLockCap.max) { toastMsg('核心锁频必须在 ' + coreLockCap.min + ' ~ ' + coreLockCap.max + ' MHz 之间', true); return; }
          params.core_clock_lock_mhz = Math.round(clv);
        }
      }
      if (memLockCap.supported) {
        var mlv = numVal('#gpuOcMemLock');
        if (mlv !== null) {
          if (isNaN(mlv) || mlv < memLockCap.min || mlv > memLockCap.max) { toastMsg('显存锁频必须在 ' + memLockCap.min + ' ~ ' + memLockCap.max + ' MHz 之间', true); return; }
          params.mem_clock_lock_mhz = Math.round(mlv);
        }
      }
      if (powerCap.supported) {
        var wv = numVal('#gpuOcWatts');
        if (wv === null || isNaN(wv)) { toastMsg('请填写功耗墙', true); return; }
        if (wv < powerCap.min || wv > powerCap.max) { toastMsg('功耗墙必须在 ' + powerCap.min + ' ~ ' + powerCap.max + ' W 之间', true); return; }
        params.watts = Math.round(wv);
      }
      var curDraft = ocDrafts[ocKey(host.raw.host_id, gpu.device_id)] || {};
      if (fanCap.supported && curDraft.fan_dirty) {
        var fm = el.querySelector('#gpuOcFanMode');
        var mode = fm ? String(fm.value || 'auto') : 'auto';
        params.fan_mode = mode === 'manual' ? 'manual' : 'auto';
        if (params.fan_mode === 'manual') {
          var fv = numVal('#gpuOcFanPct');
          if (fv === null || isNaN(fv) || fv < fanCap.min || fv > fanCap.max) { toastMsg('手动风扇转速必须在 ' + fanCap.min + ' ~ ' + fanCap.max + '% 之间', true); return; }
          params.fan_percent = Math.round(fv);
        }
      }
      if (!Object.keys(params).length) { toastMsg('当前显卡不支持任何可下发调参项', true); return; }
      var key = ocKey(host.raw.host_id, gpu.device_id);
      sendGatewayAction({ action: 'tune_profile', targets: [{ host_id: host.raw.host_id, device_id: gpu.device_id }], params: params, acknowledge_risk: true }, '应用 GPU 超频').then(function (res) {
        if (res && reportSummary(res).failed === 0) {
          delete ocDrafts[key];
          ocHostId = ''; ocDeviceId = '';
          render();
        }
      });
    };
    var ocReset = el.querySelector('#gpuOcResetBtn');
    if (ocReset) ocReset.onclick = function () {
      var target = ocTarget();
      if (!target) { toastMsg('显卡不存在或已离线', true); return; }
      var host = target.host, gpu = target.gpu;
      if (!ocWritable(host)) { toastMsg('当前不可写：请确认主机在线且已开启允许调参', true); return; }
      var key = ocKey(host.raw.host_id, gpu.device_id);
      sendGatewayAction({ action: 'tune_reset', targets: [{ host_id: host.raw.host_id, device_id: gpu.device_id }], params: {}, acknowledge_risk: true }, '恢复默认基线').then(function (res) {
        if (res && reportSummary(res).failed === 0) {
          delete ocDrafts[key];
          ocHostId = ''; ocDeviceId = '';
          render();
        }
      });
    };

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
        minerDrawerOpen = false;
        toastMsg(okMsg);
        return refresh(true);
      }).catch(function (e) {
        nodeDraft.miners = prevMiners;
        minerForm = copyMinerForm(prevForm);
        minerDrawerOpen = true;
        nodeDraftDirty = true;
        showError(e);
      });
    }
    var minerNew = el.querySelector('#gpuNodeMinerNew');
    if (minerNew) minerNew.onclick = function () {
      syncDraftFromDom(el);
      syncMinerFormFromDom(el);
      minerForm = emptyMinerForm();
      minerOcModel = '';
      minerOcPreset = 'balanced';
      minerDrawerOpen = true;
      render();
      var exeInput = ensureRoot() && ensureRoot().querySelector('#gpuNodeMinerExe');
      if (exeInput) { try { exeInput.focus(); exeInput.scrollIntoView({ block: 'nearest' }); } catch (e) {} }
    };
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
        minerOcModel = '';
        minerOcPreset = 'balanced';
        minerDrawerOpen = true;
        render();
        var exeInput = ensureRoot() && ensureRoot().querySelector('#gpuNodeMinerExe');
        if (exeInput) { try { exeInput.focus(); exeInput.scrollIntoView({ block: 'nearest' }); } catch (e) {} }
      };
    });
    var minerCancel = el.querySelector('#gpuNodeMinerCancel');
    if (minerCancel) minerCancel.onclick = function () { minerForm = emptyMinerForm(); minerDrawerOpen = false; render(); };
    var minerCancelBottom = el.querySelector('#gpuNodeMinerCancelBottom');
    if (minerCancelBottom) minerCancelBottom.onclick = function () { minerForm = emptyMinerForm(); minerDrawerOpen = false; render(); };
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
      f.addEventListener('input', function () { syncMinerFormFromDom(el); syncMinerApiHint(el); });
      f.addEventListener('change', function () { syncMinerFormFromDom(el); syncMinerApiHint(el); });
    });
    var ocPresetModelSel = el.querySelector('#gpuOcPresetModel');
    if (ocPresetModelSel) ocPresetModelSel.onchange = function () {
      syncDraftFromDom(el);
      syncMinerFormFromDom(el);
      minerOcModel = ocPresetModelSel.value || detectLocalGpuModelKey();
      render();
    };
    var ocPresetKeySel = el.querySelector('#gpuOcPresetKey');
    if (ocPresetKeySel) ocPresetKeySel.onchange = function () {
      syncDraftFromDom(el);
      syncMinerFormFromDom(el);
      minerOcPreset = ocPresetKeySel.value || 'balanced';
      render();
    };
    var ocPresetFillBtn = el.querySelector('#gpuOcPresetFillBtn');
    if (ocPresetFillBtn) ocPresetFillBtn.onclick = function () {
      syncMinerFormFromDom(el);
      var f = ensureMinerForm();
      if (f.kind !== 'srb') { toastMsg('当前矿工软件不支持该预设', true); return; }
      var modelDef = findOcPresetModel(minerOcModel || detectLocalGpuModelKey());
      var key = minerOcPreset || 'balanced';
      var snippet = key === 'custom' ? '' : (modelDef.presets[key] || '');
      if (!snippet) { toastMsg('自定义档位请手动维护启动参数', true); return; }
      var ta = el.querySelector('#gpuNodeMinerArgs');
      var next = applyGpuOcPresetToArgs(ta ? String(ta.value || '') : '', snippet);
      if (ta) ta.value = next;
      f.args_text = next;
      syncMinerApiHint(el);
      toastMsg('已填入超频预设参数，请保存并重启矿工生效');
    };
    var ocPresetKindSel = el.querySelector('#gpuNodeMinerKind');
    if (ocPresetKindSel) ocPresetKindSel.addEventListener('change', function () {
      syncMinerFormFromDom(el);
      render();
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
    if (!force && (isTypingInPanel(el) || hasUnsavedFormDraft(el) || (minerForm && minerForm.editIndex >= 0) || templateEdit || manualModalOpen || colsModalOpen || (ocHostId && ocDeviceId))) {
      return Promise.resolve();
    }
    var gwP = apiCall('/api/gpu-gateway/status').then(function (res) {
      if (res && res.status) gatewayStatus = res.status;
    }).catch(showError);
    var nodeP = apiCall('/api/gpu-node/status').then(function (res) {
      if (res && res.status) nodeStatus = res.status;
    }).catch(function () {});
    var statusP = apiCall('/api/status').then(function (res) {
      if (res && res.ok) clientStatus = res;
    }).catch(function () {});
    return Promise.all([gwP, nodeP, statusP]).then(function () {
      var errBox = el.querySelector('.gpu-gw-error');
      if (errBox) errBox.remove();
      // Pure local mode has two historical tuning switches: the embedded GPU
      // node's allow_tuning and the gateway's GPUAllowTuning. If the user has
      // already enabled the local node gate, keep the redundant gateway gate
      // in sync so local single-card OC is not shown as read-only.
      if (gatewayStatus && nodeStatus && !gatewayStatus.enrolled && nodeStatus.allow_tuning && gatewayStatus.allow_tuning === false) {
        apiCall('/api/gpu-gateway/tuning-enabled', 'POST', { enabled: true }).then(function () {
          gatewayStatus.allow_tuning = true;
          render();
        }).catch(function () {});
      }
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
    if (ev.key === 'Escape' && (detailHostId || manualModalOpen || colsModalOpen || (ocHostId && ocDeviceId))) {
      if (ocHostId && ocDeviceId) {
        ocHostId = '';
        ocDeviceId = '';
      } else {
        detailHostId = '';
        manualModalOpen = false;
        colsModalOpen = false;
      }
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
