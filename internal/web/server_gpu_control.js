/* AeroTunnel v2.0.2 服务端「GPU 群控」统一工作台（原生 JS，无第三方依赖）。
 * 安全约定：所有服务端字符串插入 DOM 前必须经 esc()；时间统一走浏览器时区 fmtStamp；
 * 服务端只接收/展示模板 ID、名称与脱敏摘要，绝不保存或回显钱包、矿池密码、令牌。
 * 禁止在浏览器本地持久化任何令牌/模板/凭据。 */
(function () {
  'use strict';

  function esc(v) {
    return String(v == null ? '' : v).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }

  // GPU 后端时间戳为 Unix 秒；fmtStamp 同时兼容秒与毫秒，并按浏览器本地时区显示。
  function fmtStamp(v) {
    if (v == null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n) || n <= 0) return String(v);
    if (n < 1e12) n *= 1000;
    var d = new Date(n);
    if (isNaN(d.getTime())) return String(v);
    function p(x) { return x < 10 ? '0' + x : '' + x; }
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }

  function fmtClock(v) {
    if (v == null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n) || n <= 0) return '—';
    if (n < 1e12) n *= 1000;
    var d = new Date(n);
    if (isNaN(d.getTime())) return '—';
    function p(x) { return x < 10 ? '0' + x : '' + x; }
    return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }

  function fmtDur(sec) {
    var s = Math.max(0, Math.floor(Number(sec) || 0));
    if (!s) return '—';
    var d = Math.floor(s / 86400);
    var h = Math.floor((s % 86400) / 3600);
    var m = Math.floor((s % 3600) / 60);
    if (d > 0) return d + '天 ' + h + '小时';
    if (h > 0) return h + 'h ' + m + 'm';
    if (m > 0) return m + 'm ' + Math.floor(s % 60) + 's';
    return s + 's';
  }

  function fmtInt(v) {
    var n = Number(v);
    if (!isFinite(n)) return '—';
    return Math.round(n).toLocaleString('zh-CN');
  }

  function fmtHashHs(v) {
    if (v == null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n)) return '—';
    if (n <= 0) return '0 H/s';
    var units = ['H/s', 'KH/s', 'MH/s', 'GH/s', 'TH/s', 'PH/s', 'EH/s'];
    var i = 0;
    while (n >= 1000 && i < units.length - 1) { n /= 1000; i++; }
    return (i === 0 ? n.toFixed(0) : n.toFixed(2)) + ' ' + units[i];
  }

  function fmtMem(mb) {
    var n = Number(mb);
    if (!isFinite(n) || n <= 0) return '—';
    if (n >= 1024) return (n / 1024).toFixed(n >= 10240 ? 0 : 1) + ' GB';
    return Math.round(n) + ' MB';
  }

  function pctText(v) {
    var n = Number(v);
    if (!isFinite(n)) return '—';
    if (n > 0 && n <= 1 && n !== Math.round(n)) return Math.round(n * 100) + '%';
    if (n >= 0 && n <= 1 && v !== '' && typeof v === 'number') return Math.round(n * 100) + '%';
    return Math.round(n) + '%';
  }

  function apiCall(path, method, body) {
    return api(path, method || 'GET', body === undefined ? null : body);
  }

  function toastMsg(msg, isErr) {
    if (typeof window.toast === 'function') { try { window.toast(msg, !!isErr); } catch (e) {} }
  }

  function errText(d, fallback) {
    if (d && d.error) return String(d.error) + (d.error_code ? ' [' + String(d.error_code) + ']' : '');
    return fallback || '请求失败';
  }

  function newIdemKey() {
    var a = new Uint8Array(16);
    if (window.crypto && window.crypto.getRandomValues) window.crypto.getRandomValues(a);
    else for (var i = 0; i < a.length; i++) a[i] = Math.floor(Math.random() * 256);
    return 'gpu-' + Array.from(a, function (x) { return x.toString(16).padStart(2, '0'); }).join('');
  }

  function setText(id, value) {
    var el = document.getElementById(id);
    if (el) el.textContent = value == null ? '' : String(value);
  }

  function $(id) { return document.getElementById(id); }
  function root() { return $('gpuControlRoot'); }

  var STATE_META = {
    queued: ['排队中', 'b-blue'],
    dispatched: ['已派发', 'b-blue'],
    running: ['执行中', 'b-blue'],
    succeeded: ['成功', 'b-green'],
    partial: ['部分成功', 'b-orange'],
    failed: ['失败', 'b-red'],
    cancelled: ['已取消', 'b-gray'],
    expired: ['已过期', 'b-gray'],
    interrupted: ['已中断', 'b-orange'],
    unknown: ['结果未知', 'b-orange']
  };

  var ACTION_LABEL = {
    refresh: '只读刷新',
    miner_start: '启动矿工',
    miner_stop: '停止矿工',
    miner_restart: '重启矿工',
    apply_template: '切换模板',
    host_reboot: '重启 GPU 主机',
    tune_power_limit: '设置功耗墙',
    tune_fan: '调整风扇',
    tune_clocks: '调整频率',
    tune_profile: '一行参数调参',
    tune_reset: '恢复基线'
  };

  var RISK_LABEL = { low: '低风险', medium: '中风险', high: '高风险' };

  var AUDIT_KIND = {
    operation_created: '创建任务',
    operation_finished: '任务结束',
    operation_cancelled: '取消任务',
    settings_changed: '安全设置变更',
    gpu_enroll_token_issued: '生成接入码',
    gpu_gateway_enrolled: '网关纳管',
    gpu_gateway_revoked: '网关撤销',
    gpu_gateway_unenrolled: '网关解除纳管'
  };

  var KIND_LABEL = {
    srb: 'SRBMiner-MULTI',
    xmrig: 'XMRig',
    lolminer: 'lolMiner',
    gminer: 'GMiner',
    trex: 'T-Rex',
    rigel: 'Rigel',
    bzminer: 'BzMiner',
    teamredminer: 'TeamRedMiner',
    onezerominer: 'OneZeroMiner',
    wildrig: 'WildRig Multi',
    custom: '自定义'
  };

  function apiErrorLabel(code) {
    var map = {
      api_not_configured: '未配置算力 API（可填 API URL 或在启动参数加端口）',
      api_timeout: '算力 API 超时',
      api_request_failed: '算力 API 不可达',
      api_http_status: '算力 API HTTP 异常',
      api_decode_failed: '算力 API 响应解析失败',
      miner_kind_unsupported: '挖矿软件类型不支持'
    };
    return map[code] || code || '';
  }

  var GPU_OPS_BASE = '/api/gpu-control/operations?page_size=30';

  var state = {
    overview: null,
    hosts: [],
    templates: [],
    operations: [],
    opsTotal: 0,
    opsPage: 1,
    opsPageSize: 30,
    opsState: '',
    opsAgent: '',
    audit: [],
    sub: 'hosts',
    hostSearch: '',
    hostGateway: '',
    hostStatus: '',
    hostCap: '',
    hostView: 'table',
    hostSort: { key: '', dir: '' },
    expandedHosts: {},
    selectedHosts: {},
    bulkAction: '',
    bulkMiner: '',
    bulkTemplate: '',
    workbenchHostKey: '',
    selectedDevices: {},
    confirm: null,
    trackedOpId: '',
    trackedOp: null,
    trackTimer: null,
    hideTimer: null,
    refreshPromise: null,
    refreshing: false,
    loadError: '',
    lastSync: 0,
    inited: false
  };

  function actionLabel(action) { return ACTION_LABEL[action] || action || '未知动作'; }
  function stateMeta(st) { return STATE_META[st] || [st || '未知', 'b-gray']; }
  function riskLabel(r) { return RISK_LABEL[r] || r || '未知'; }

  function agentsList() {
    return (state.overview && state.overview.gateways) || [];
  }

  function hostKey(h) { return (h && h.agent_id ? h.agent_id : '') + '|' + (h && h.host_id ? h.host_id : ''); }
  function deviceKey(hostK, devId) { return hostK + '|' + (devId || ''); }

  function shortAgentLabel(name) {
    var raw = String(name || '').trim();
    if (!raw) return '';
    var compact = raw.replace(/\s+/g, '').toLowerCase();
    if (compact === 'aerotunnel加密隧道节点' || compact === '加密隧道节点') return '隧道节点';
    return raw;
  }

  function gatewayLabel(agentID) {
    var ag = agentsList().filter(function (a) { return a.agent_id === agentID; })[0];
    if (!ag) {
      var h = state.hosts.filter(function (x) { return x.agent_id === agentID; })[0];
      if (h) return (h.site_name || '未命名站点') + ' / ' + (shortAgentLabel(h.agent_name) || h.agent_name || agentID);
      return agentID || '—';
    }
    return (ag.site_name || '未命名站点') + ' / ' + (shortAgentLabel(ag.name) || ag.name || ag.agent_id);
  }

  function hostDisplayName(h) {
    return h.display_name || h.hostname || h.host_id || 'GPU 主机';
  }

  function isPureGatewayHost(h) {
    return !!(h && h.local && !(h.gpus || []).length && !(h.miners || []).length);
  }

  function hostStatusMeta(h) {
    if (h.agent_revoked) return { key: 'revoked', label: '网关已撤销', cls: 'b-red' };
    if (h.stale) return { key: 'stale', label: '库存已过期', cls: 'b-orange' };
    if (h.agent_online === false) return { key: 'offline', label: '网关离线', cls: 'b-gray' };
    if (!h.online) return { key: 'offline', label: '主机离线', cls: 'b-gray' };
    return { key: 'online', label: '在线', cls: 'b-green' };
  }

  function hostWritable(h) {
    return !!(h && h.online && !h.stale && h.agent_online !== false && !h.agent_revoked);
  }

  function hostBlockedReason(h) {
    var st = hostStatusMeta(h);
    return '主机当前不可写：' + st.label + '（需网关在线、主机在线且库存未过期）';
  }

  function capsOf(h) { return (h && h.capabilities) || {}; }

  function hostGpuCount(h) { return (h && h.gpus ? h.gpus.length : 0); }
  function hostMinerCounts(h) {
    var total = 0, running = 0;
    (h && h.miners || []).forEach(function (m) { total++; if (m.running) running++; });
    return { total: total, running: running };
  }

  function hostGpuPower(h) {
    var sum = 0;
    (h && h.gpus || []).forEach(function (d) { var p = Number(d.power_w); if (isFinite(p) && p > 0) sum += p; });
    return sum;
  }

  function hostMaxTemp(h) {
    var max = null;
    (h && h.gpus || []).forEach(function (d) {
      var t = Number(d.temp_c);
      if (isFinite(t) && (max === null || t > max)) max = t;
    });
    return max;
  }

  function tempClass(temp) {
    if (temp == null || !isFinite(Number(temp))) return 'off';
    var t = Number(temp);
    if (t >= 85) return 'hot';
    if (t >= 75) return 'warm';
    return 'ok';
  }

  function tempText(temp) {
    if (temp == null || !isFinite(Number(temp))) return '—';
    return Math.round(Number(temp)) + '°C';
  }

  function minerRunningText(m) { return m.running ? '运行中' : '已停止'; }

  function templateLabel(t) {
    if (!t) return '—';
    return (t.name || t.template_id || '未命名模板') + '（' + (KIND_LABEL[t.miner_kind] || t.miner_kind || '—') + ' · ' + (t.coin || '—') + ' · ' + (Number(t.pool_count) || 0) + '池）';
  }

  function templatesForHost(h) {
    var ag = agentsList().filter(function (a) { return a.agent_id === h.agent_id; })[0];
    if (ag && Array.isArray(ag.templates) && ag.templates.length) return ag.templates;
    return state.templates || [];
  }

  function templatesForGateway(agentID) {
    var ag = agentsList().filter(function (a) { return a.agent_id === agentID; })[0];
    if (ag && Array.isArray(ag.templates) && ag.templates.length) return ag.templates;
    return state.templates || [];
  }

  function findTemplate(agentID, templateID) {
    var list = templatesForGateway(agentID);
    for (var i = 0; i < list.length; i++) if (list[i].template_id === templateID) return list[i];
    for (var j = 0; j < state.templates.length; j++) if (state.templates[j].template_id === templateID) return state.templates[j];
    return null;
  }

  // ========== One-line tuning profile parser (mirrors internal/gpucontrol/tune_profile.go) ==========

  var TUNE_FIELD_ORDER = ['watts', 'core_clock_lock_mhz', 'mem_clock_lock_mhz', 'core_offset_mhz', 'mem_offset_mhz', 'fan_mode'];
  var TUNE_FIELD_META = {
    watts: { label: '功耗墙', cap: 'power_limit', min: 50, max: 1200 },
    fan_mode: { label: '风扇', cap: 'fan', min: 20, max: 100 },
    core_offset_mhz: { label: '核心偏移', cap: 'core_clock_offset', min: -500, max: 300 },
    mem_offset_mhz: { label: '显存偏移', cap: 'mem_clock_offset', min: -1000, max: 1500 },
    core_clock_lock_mhz: { label: '核心锁频', cap: 'core_clock_lock', min: 300, max: 3500 },
    mem_clock_lock_mhz: { label: '显存锁频', cap: 'mem_clock_lock', min: 400, max: 16000 }
  };

  function tokenizeTuneProfile(raw) {
    var s = String(raw == null ? '' : raw).trim();
    if (!s) return { tokens: [] };
    var out = [], cur = '', quote = '', hasToken = false;
    for (var i = 0; i < s.length; i++) {
      var ch = s.charAt(i);
      if (quote) {
        if (ch === quote) quote = '';
        else cur += ch;
        continue;
      }
      if (ch === '"' || ch === "'") { quote = ch; hasToken = true; continue; }
      if (ch === ' ' || ch === '\t' || ch === '\r' || ch === '\n') {
        if (hasToken) { out.push(cur); cur = ''; hasToken = false; }
        continue;
      }
      cur += ch;
      hasToken = true;
    }
    if (quote) return { error: '调参参数引号未闭合' };
    if (hasToken) out.push(cur);
    return { tokens: out };
  }

  function parseTuneProfile(raw) {
    var tk = tokenizeTuneProfile(raw);
    if (tk.error) return { ok: false, error: tk.error, fields: {} };
    var tokens = tk.tokens || [];
    if (!tokens.length) return { ok: false, error: '调参参数为空', fields: {} };
    var fields = {};
    var seen = false;
    function fail(msg) { return { ok: false, error: msg, fields: {} }; }
    function parseIntStrict(val, label) {
      if (!/^[+-]?\d+$/.test(val)) return { error: label + ' 必须是整数: "' + val + '"' };
      var num = Number(val);
      if (!isFinite(num) || Math.floor(num) !== num) return { error: label + ' 必须是整数: "' + val + '"' };
      return { value: num };
    }
    for (var i = 0; i < tokens.length; i++) {
      var tok = tokens[i];
      if (!String(tok).replace(/\s+/g, '')) continue;
      var key = '', val = '';
      if (tok.charAt(0) === '-') {
        var body = tok.replace(/^-+/, '');
        var eq = body.indexOf('=');
        if (eq >= 0) { key = body.slice(0, eq); val = body.slice(eq + 1); }
        else {
          key = body;
          if (i + 1 >= tokens.length) return fail('调参参数 ' + tok + ' 缺少值');
          i++;
          val = tokens[i];
        }
      } else {
        var eq2 = tok.indexOf('=');
        if (eq2 < 0) return fail('无法识别的调参项: ' + tok);
        key = tok.slice(0, eq2);
        val = tok.slice(eq2 + 1);
      }
      key = key.trim().toLowerCase().replace(/_/g, '-');
      val = String(val).trim();
      if (!key || !val) return fail('调参项名称或数值为空');
      if (key.indexOf('gpu-moffset') === 0) key = 'moff';
      else if (key.indexOf('gpu-mclock') === 0) key = 'mclk';
      else if (key.indexOf('gpu-plimit') === 0) key = 'pl';
      else if (key.indexOf('gpu-coffset') === 0) key = 'coff';
      else if (key.indexOf('gpu-cclock') === 0) key = 'cclk';
      var res;
      if (key === 'pl' || key === 'power' || key === 'power-limit' || key === 'plimit') {
        res = parseIntStrict(val, '功耗墙');
        if (res.error) return fail(res.error);
        fields.watts = res.value;
      } else if (key === 'coff' || key === 'cclock' || key === 'core-offset' || key === 'coffset') {
        res = parseIntStrict(val, '核心偏移');
        if (res.error) return fail(res.error);
        fields.core_offset_mhz = res.value;
      } else if (key === 'moff' || key === 'mclock' || key === 'mem-offset' || key === 'moffset') {
        res = parseIntStrict(val, '显存偏移');
        if (res.error) return fail(res.error);
        fields.mem_offset_mhz = res.value;
      } else if (key === 'cclk' || key === 'lock-cclock' || key === 'core-clock-lock' || key === 'lock-core-clock') {
        res = parseIntStrict(val, '核心锁频');
        if (res.error) return fail(res.error);
        fields.core_clock_lock_mhz = res.value;
      } else if (key === 'mclk' || key === 'lock-mclock' || key === 'mem-clock-lock' || key === 'lock-mem-clock') {
        res = parseIntStrict(val, '显存锁频');
        if (res.error) return fail(res.error);
        fields.mem_clock_lock_mhz = res.value;
      } else if (key === 'fan' || key === 'fan-speed') {
        if (val.toLowerCase() === 'auto') {
          fields.fan_mode = 'auto';
          delete fields.fan_percent;
        } else {
          res = parseIntStrict(val, '风扇');
          if (res.error) return fail(res.error);
          fields.fan_mode = 'manual';
          fields.fan_percent = res.value;
        }
      } else {
        return fail('不支持的调参参数: ' + key);
      }
      seen = true;
    }
    if (!seen) return fail('未识别到支持的调参参数');
    return { ok: true, error: '', fields: fields };
  }

  function tuneFieldPresent(key, fields) {
    var f = fields || {};
    if (key === 'fan_mode') return f.fan_mode === 'auto' || f.fan_mode === 'manual';
    var v = f[key];
    return v != null && v !== '' && isFinite(Number(v));
  }

  function signedNum(v, unit) {
    if (v == null || v === '' || !isFinite(Number(v))) return '';
    var n = Number(v);
    return (n > 0 ? '+' : '') + n + unit;
  }

  function tuneProfileValueText(key, fields) {
    var f = fields || {};
    if (key === 'watts') return f.watts != null ? f.watts + ' W' : '';
    if (key === 'fan_mode') {
      if (f.fan_mode === 'manual') return f.fan_percent != null ? f.fan_percent + '%' : '手动';
      if (f.fan_mode === 'auto') return '自动';
      return '';
    }
    if (key === 'core_offset_mhz') return signedNum(f.core_offset_mhz, ' MHz');
    if (key === 'mem_offset_mhz') return signedNum(f.mem_offset_mhz, ' MHz');
    if (key === 'core_clock_lock_mhz') return f.core_clock_lock_mhz != null ? f.core_clock_lock_mhz + ' MHz' : '';
    if (key === 'mem_clock_lock_mhz') return f.mem_clock_lock_mhz != null ? f.mem_clock_lock_mhz + ' MHz' : '';
    return '';
  }

  function describeTuneFields(fields) {
    var parts = [];
    TUNE_FIELD_ORDER.forEach(function (key) {
      if (!tuneFieldPresent(key, fields)) return;
      var val = tuneProfileValueText(key, fields);
      if (val) parts.push(TUNE_FIELD_META[key].label + ' ' + val);
    });
    return parts.join(' · ');
  }

  function tuneFieldsToParams(fields) {
    var f = fields || {};
    var p = {};
    if (tuneFieldPresent('watts', f)) p.watts = Number(f.watts);
    if (tuneFieldPresent('fan_mode', f)) {
      p.fan_mode = f.fan_mode;
      if (f.fan_mode === 'manual' && f.fan_percent != null) p.fan_percent = Number(f.fan_percent);
    }
    if (tuneFieldPresent('core_offset_mhz', f)) p.core_offset_mhz = Number(f.core_offset_mhz);
    if (tuneFieldPresent('mem_offset_mhz', f)) p.mem_offset_mhz = Number(f.mem_offset_mhz);
    if (tuneFieldPresent('core_clock_lock_mhz', f)) p.core_clock_lock_mhz = Number(f.core_clock_lock_mhz);
    if (tuneFieldPresent('mem_clock_lock_mhz', f)) p.mem_clock_lock_mhz = Number(f.mem_clock_lock_mhz);
    return p;
  }

  function deviceFieldSupported(dev, key) {
    var meta = TUNE_FIELD_META[key];
    if (!meta) return false;
    var caps = (dev && dev.tuning_caps) || {};
    var cap = caps[meta.cap];
    return !!(cap && cap.supported);
  }

  function tuneFieldSupport(fields, devices) {
    var out = {};
    var list = devices || [];
    TUNE_FIELD_ORDER.forEach(function (key) {
      if (!tuneFieldPresent(key, fields)) return;
      if (!list.length) { out[key] = false; return; }
      out[key] = list.every(function (d) { return deviceFieldSupported(d, key); });
    });
    return out;
  }

  function tuneFieldRangeError(key, fields) {
    var meta = TUNE_FIELD_META[key];
    if (!meta) return '';
    if (key === 'fan_mode') {
      if (fields.fan_mode === 'manual') {
        var pct = Number(fields.fan_percent);
        if (!isFinite(pct) || Math.floor(pct) !== pct || pct < 20 || pct > 100) return '风扇转速必须在 20 到 100 之间';
      } else if (fields.fan_mode !== 'auto') {
        return '风扇模式必须是 auto 或 manual';
      }
      return '';
    }
    var v = Number(fields[key]);
    if (!isFinite(v) || Math.floor(v) !== v) return meta.label + ' 必须是整数';
    if (v < meta.min || v > meta.max) return meta.label + ' 必须在 ' + meta.min + ' 到 ' + meta.max + ' 之间';
    return '';
  }

  function supportedFieldNames(devices) {
    if (!devices || !devices.length) return [];
    return TUNE_FIELD_ORDER.filter(function (key) {
      return devices.every(function (d) { return deviceFieldSupported(d, key); });
    }).map(function (key) { return TUNE_FIELD_META[key].label; });
  }

  function profilePreviewHtml(raw, devices) {
    var list = devices || [];
    var html = '';
    if (list.length) {
      var names = supportedFieldNames(list);
      html += '<div class="gpu-profile-support">当前' + (list.length > 1 ? '所选显卡共同' : '显卡') + '支持：' + esc(names.length ? names.join(' · ') : '无匹配调参能力') + '</div>';
    } else {
      html += '<div class="gpu-profile-support">请先勾选要调参的显卡，再预览驱动支持状态。</div>';
    }
    var text = String(raw == null ? '' : raw).trim();
    if (!text) return html + '<div class="gpu-muted-note">输入一行参数后实时解析并标记支持状态；可点「仅提取当前驱动支持项」剔除不支持的参数。</div>';
    var parsed = parseTuneProfile(text);
    if (!parsed.ok) return html + '<div class="gpu-profile-chip off">解析失败：' + esc(parsed.error) + '</div>';
    var support = tuneFieldSupport(parsed.fields, list);
    var chips = [];
    TUNE_FIELD_ORDER.forEach(function (key) {
      if (!tuneFieldPresent(key, parsed.fields)) return;
      var val = tuneProfileValueText(key, parsed.fields);
      var rangeErr = tuneFieldRangeError(key, parsed.fields);
      var cls = 'gpu-profile-chip';
      var suffix = '';
      if (rangeErr) { cls += ' range'; suffix = ' · 超范围'; }
      else if (!list.length) { cls += ' neutral'; }
      else if (support[key]) { cls += ' ok'; suffix = ' · 支持'; }
      else { cls += ' off'; suffix = ' · 驱动不支持'; }
      chips.push('<span class="' + cls + '" title="' + esc(rangeErr || '') + '">' + esc(TUNE_FIELD_META[key].label + ' ' + val + suffix) + '</span>');
    });
    return html + '<div class="gpu-profile-chips">' + chips.join('') + '</div>';
  }

  function extractSupportedProfile(raw, devices) {
    var parsed = parseTuneProfile(raw);
    if (!parsed.ok) return { ok: false, error: parsed.error };
    if (!devices || !devices.length) return { ok: false, error: '请先选择要调参的显卡' };
    var support = tuneFieldSupport(parsed.fields, devices);
    var f = parsed.fields;
    var bits = [];
    TUNE_FIELD_ORDER.forEach(function (key) {
      if (!tuneFieldPresent(key, f)) return;
      if (!support[key]) return;
      if (tuneFieldRangeError(key, f)) return;
      if (key === 'watts') bits.push('--pl ' + f.watts);
      else if (key === 'core_offset_mhz') bits.push('--coff ' + f.core_offset_mhz);
      else if (key === 'mem_offset_mhz') bits.push('--moff ' + f.mem_offset_mhz);
      else if (key === 'core_clock_lock_mhz') bits.push('--cclk ' + f.core_clock_lock_mhz);
      else if (key === 'mem_clock_lock_mhz') bits.push('--mclk ' + f.mem_clock_lock_mhz);
      else if (key === 'fan_mode') bits.push('--fan ' + (f.fan_mode === 'auto' ? 'auto' : f.fan_percent));
    });
    if (!bits.length) return { ok: false, error: '当前驱动不支持已填写的任何参数' };
    return { ok: true, error: '', profile: bits.join(' ') };
  }

  function validateTuneProfileForDevices(raw, devices, batch) {
    var parsed = parseTuneProfile(raw);
    if (!parsed.ok) return { error: parsed.error };
    if (!devices || !devices.length) return { error: batch ? '请先勾选要调参的显卡' : '未找到目标显卡' };
    var support = tuneFieldSupport(parsed.fields, devices);
    var badRanges = [], badCaps = [];
    TUNE_FIELD_ORDER.forEach(function (key) {
      if (!tuneFieldPresent(key, parsed.fields)) return;
      var rerr = tuneFieldRangeError(key, parsed.fields);
      if (rerr) badRanges.push(rerr);
      else if (!support[key]) badCaps.push(TUNE_FIELD_META[key].label);
    });
    if (badRanges.length) return { error: badRanges[0] };
    if (badCaps.length) return { error: (batch ? '所选显卡并非都支持：' : '当前驱动不支持：') + badCaps.join('、') + '；请点击「仅提取当前驱动支持项」后重试' };
    return { error: '', params: tuneFieldsToParams(parsed.fields), fields: parsed.fields };
  }

  // ========== hashrate.no offline preset library ==========

  function presetStore() {
    var ps = window.AeroGPUPresets;
    if (!ps || !Array.isArray(ps.presets)) return null;
    return ps;
  }

  function presetModelMatch(deviceModel) {
    var store = presetStore();
    if (!store) return '';
    var text = ' ' + String(deviceModel || '').toLowerCase().replace(/[^a-z0-9]+/g, ' ').trim() + ' ';
    var matches = (store.models || []).filter(function (m) {
      return text.indexOf(' ' + m.toLowerCase() + ' ') >= 0;
    }).sort(function (a, b) { return b.length - a.length; });
    return matches[0] || '';
  }

  function presetsForModel(model) {
    var store = presetStore();
    if (!store) return [];
    if (!model) return (store.presets || []).slice();
    return (store.presets || []).filter(function (p) { return p.model === model; });
  }

  function presetById(id) {
    var store = presetStore();
    if (!store || !id) return null;
    for (var i = 0; i < store.presets.length; i++) if (store.presets[i].id === id) return store.presets[i];
    return null;
  }

  function presetOptionLabel(p, withModel) {
    return (withModel ? p.model + ' · ' : '') + p.coin + ' · ' + p.miner + ' · ' + p.profile;
  }

  function hostPrimaryGpuModel(h) {
    var gpus = (h && h.gpus) || [];
    for (var i = 0; i < gpus.length; i++) {
      var m = presetModelMatch(gpus[i].model);
      if (m) return m;
    }
    return '';
  }

  function presetFilteredList(model, coin) {
    return presetsForModel(model).filter(function (p) { return !coin || p.coin === coin; });
  }

  function batchPresetOptionsHtml(model, coin) {
    var list = presetFilteredList(model, coin);
    if (!list.length) return '<option value="">没有符合条件的预设</option>';
    return '<option value="">选择预设即填入一行参数…</option>' + list.map(function (p) {
      return '<option value="' + esc(p.id) + '">' + esc(presetOptionLabel(p, !model)) + '</option>';
    }).join('');
  }

  function batchPresetFiltersHtml(h) {
    var store = presetStore();
    if (!store) return '<span class="gpu-muted-note">未加载预设库脚本。</span>';
    var currentModel = hostPrimaryGpuModel(h);
    var modelOpts = ['<option value=""' + (currentModel ? '' : ' selected') + '>全部型号</option>'].concat((store.models || []).map(function (m) {
      return '<option value="' + esc(m) + '"' + (m === currentModel ? ' selected' : '') + '>' + esc(m) + '</option>';
    })).join('');
    var coinOpts = ['<option value="">全部币种</option>'].concat((store.coins || []).map(function (c) {
      return '<option value="' + esc(c) + '">' + esc(c) + '</option>';
    })).join('');
    return '<select id="gpuPresetModel" aria-label="预设型号筛选">' + modelOpts + '</select>' +
      '<select id="gpuPresetCoin" aria-label="预设币种筛选">' + coinOpts + '</select>' +
      '<select id="gpuPresetPick" aria-label="选择 hashrate.no 预设">' + batchPresetOptionsHtml(currentModel, '') + '</select>';
  }

  function devicePresetOptionsHtml(d) {
    var model = presetModelMatch(d && d.model);
    if (!model) return '';
    var list = presetsForModel(model);
    if (!list.length) return '';
    return '<option value="">预设：' + esc(model) + '（' + list.length + '）…</option>' + list.map(function (p) {
      return '<option value="' + esc(p.id) + '">' + esc(presetOptionLabel(p, false)) + '</option>';
    }).join('');
  }

  function profileDevicesForInput(inputEl) {
    var h = currentWorkbenchHost();
    if (!h) return [];
    if (inputEl && inputEl.id === 'gpuBatchProfile') {
      var picked = selectedWorkbenchDevices(h);
      // Before any device is checked, preview/extraction falls back to all
      // host GPUs so users can still see which fields the local driver supports.
      return picked.length ? picked : (h.gpus || []);
    }
    var did = inputEl ? (inputEl.getAttribute('data-gpu-profile-input') || '') : '';
    if (!did) return [];
    return (h.gpus || []).filter(function (d) { return d.device_id === did; });
  }

  function updateProfilePreviewFor(inputEl) {
    if (!inputEl) return;
    var wrap = inputEl.closest('[data-gpu-profile-wrap]');
    if (!wrap) return;
    var prev = wrap.querySelector('[data-gpu-profile-preview]');
    var devices = profileDevicesForInput(inputEl);
    if (prev) prev.innerHTML = profilePreviewHtml(inputEl.value, devices);
    var ex = wrap.querySelector('[data-gpu-profile-extract]');
    if (ex) {
      var exOk = false;
      if (devices.length && !inputEl.disabled) exOk = !!extractSupportedProfile(inputEl.value, devices).ok;
      ex.disabled = !exOk;
      ex.title = exOk ? '仅保留当前驱动支持的参数并填入输入框' : (devices.length ? '没有可提取的当前驱动支持参数' : '请先勾选要调参的显卡');
    }
  }

  function applyPresetValue(presetId, inputEl) {
    var p = presetById(presetId);
    if (!p || !inputEl) return;
    inputEl.value = p.profile;
    updateProfilePreviewFor(inputEl);
    toastMsg('已填入预设：' + p.model + ' · ' + p.coin + '（' + p.miner + '）');
  }

  function handleProfileExtract(target) {
    var h = currentWorkbenchHost();
    if (!h) return;
    var inputEl = target === 'batch' ? $('gpuBatchProfile') : document.querySelector('#gpuHostDialogBody [data-gpu-profile-input="' + String(target).replace(/["\\]/g, '\\$&') + '"]');
    if (!inputEl) return;
    var devices = profileDevicesForInput(inputEl);
    if (!devices.length) return toastMsg(target === 'batch' ? '请先勾选要调参的显卡' : '未找到目标显卡', true);
    var res = extractSupportedProfile(inputEl.value, devices);
    if (!res.ok) return toastMsg(res.error, true);
    inputEl.value = res.profile;
    updateProfilePreviewFor(inputEl);
    toastMsg('已仅保留当前驱动支持的参数');
  }

  function refreshBatchPresetPick() {
    var pick = $('gpuPresetPick');
    if (!pick) return;
    var model = $('gpuPresetModel') ? $('gpuPresetModel').value : '';
    var coin = $('gpuPresetCoin') ? $('gpuPresetCoin').value : '';
    pick.innerHTML = batchPresetOptionsHtml(model, coin);
  }

  function describeParams(action, params) {
    var p = params || {};
    if (action === 'apply_template') {
      var t = findTemplate('', p.template_id) || state.templates.filter(function (x) { return x.template_id === p.template_id; })[0];
      return t ? '切换模板：' + templateLabel(t) : '切换模板：' + (p.template_id || '—');
    }
    if (action === 'host_reboot') {
      var d = Number(p.delay_sec) || 0;
      return d > 0 ? '延迟重启：' + d + ' 秒' : '立即重启（delay_sec=0）';
    }
    if (action === 'tune_power_limit') return '功耗墙：' + (p.watts != null ? p.watts + ' W' : '—');
    if (action === 'tune_fan') {
      if (p.fan_mode === 'manual') return '风扇：手动 ' + (p.fan_percent != null ? p.fan_percent + '%' : '—');
      if (p.fan_mode === 'auto') return '风扇：自动';
      return '风扇：—';
    }
    if (action === 'tune_clocks') {
      var parts = [];
      if (p.core_offset_mhz != null) parts.push('核心偏移 ' + (p.core_offset_mhz > 0 ? '+' : '') + p.core_offset_mhz + ' MHz');
      if (p.mem_offset_mhz != null) parts.push('显存偏移 ' + (p.mem_offset_mhz > 0 ? '+' : '') + p.mem_offset_mhz + ' MHz');
      return parts.join(' · ') || '无频率偏移';
    }
    if (action === 'tune_profile') {
      var pf = p;
      if (typeof p.profile_text === 'string' && p.profile_text.trim()) {
        var pr = parseTuneProfile(p.profile_text);
        if (pr.ok) pf = pr.fields;
      }
      return describeTuneFields(pf) || '一行参数调参';
    }
    if (action === 'tune_reset') return '恢复设备默认基线';
    return '无额外参数';
  }

  function labelForTarget(agentID, t) {
    if (!t) return '—';
    var host = state.hosts.filter(function (h) { return h.agent_id === agentID && h.host_id === t.host_id; })[0];
    if (!host) {
      var fallback = [t.host_id || '—'];
      if (t.miner_id) fallback.push(t.miner_id);
      if (t.device_id) fallback.push(t.device_id);
      return fallback.join(' / ');
    }
    var parts = [hostDisplayName(host)];
    if (t.miner_id) {
      var m = (host.miners || []).filter(function (x) { return x.miner_id === t.miner_id; })[0];
      parts.push(m ? (m.name || m.miner_id) : t.miner_id);
    }
    if (t.device_id) {
      var d = (host.gpus || []).filter(function (x) { return x.device_id === t.device_id; })[0];
      parts.push(d ? (d.model || d.device_id) + ' (' + d.device_id + ')' : t.device_id);
    }
    return parts.join(' / ');
  }

  function gatePill(cls, shortText, fullText) {
    return '<span class="gpu-pill ' + cls + '"><span class="gpu-pill-full">' + fullText + '</span><span class="gpu-pill-short">' + shortText + '</span></span>';
  }

  function gatesHtml(set) {
    set = set || {};
    var out = [];
    out.push(gatePill(set.enabled ? 'on' : 'off', '群控: ' + (set.enabled ? '开' : '关'), 'GPU 群控：' + (set.enabled ? '开' : '关')));
    out.push(gatePill(set.tuning_enabled ? 'on' : 'off', '调参: ' + (set.tuning_enabled ? '开' : '关'), '调参：' + (set.tuning_enabled ? '开' : '关')));
    out.push(gatePill(set.host_reboot_enabled ? 'on' : 'off', '重启: ' + (set.host_reboot_enabled ? '开' : '关'), '主机重启：' + (set.host_reboot_enabled ? '开' : '关')));
    out.push(gatePill(set.maintenance_window_active ? 'on' : 'warn', '维护窗: ' + (set.maintenance_window_active ? '允许' : '未生效'), '维护窗口：' + (set.maintenance_window_active ? '允许中' : '未生效')));
    return out.join('');
  }

  function updateHeader() {
    var ov = state.overview || {};
    var s = ov.summary || {};
    var set = ov.settings || {};
    var gateways = Number(s.gateways || 0);
    var onlineGateways = Number(s.online_gateways || 0);
    var revokedGateways = Number(s.revoked_gateways || 0);
    var hosts = Number(s.hosts || 0);
    var onlineHosts = Number(s.online_hosts || 0);
    var totalPower = 0;
    var totalMinerInstances = 0;
    var totalHashHS = 0;
    var apiOkMiners = 0;
    var runningMiners = 0;
    var maxTemp = null;
    var minerKinds = [];
    state.hosts.forEach(function (h) {
      totalPower += hostGpuPower(h);
      totalMinerInstances += (h.miners || []).length;
      (h.gpus || []).forEach(function (d) {
        var tv = Number(d.temp_c);
        if (isFinite(tv) && tv > 0 && (maxTemp === null || tv > maxTemp)) maxTemp = tv;
      });
      (h.miners || []).forEach(function (m) {
        var kl = KIND_LABEL[m.kind] || m.kind || '';
        if (kl && minerKinds.indexOf(kl) < 0) minerKinds.push(kl);
        if (m.running) runningMiners++;
        if (m.api_ok) apiOkMiners++;
        var hv = Number(m.hashrate_hs);
        if (m.running && isFinite(hv) && hv > 0) totalHashHS += hv;
      });
    });
    setText('gpuKpiGateways', onlineGateways);
    setText('gpuKpiGatewaysTotal', gateways);
    setText('gpuKpiGatewaysSub', '· ' + onlineGateways + ' 在线' + (revokedGateways > 0 ? ' · ' + revokedGateways + ' 已撤销' : ''));
    var gwState = $('gpuKpiGwState');
    if (gwState) {
      gwState.textContent = onlineGateways > 0 ? '在线' : (gateways > 0 ? '离线' : '待接入');
      gwState.className = onlineGateways > 0 ? 'gpu-ks-ok' : (gateways > 0 ? 'gpu-ks-red' : 'gpu-ks-muted');
    }
    setText('gpuKpiHosts', onlineHosts);
    setText('gpuKpiHostsTotal', hosts);
    setText('gpuKpiHostsSub', '· ' + onlineHosts + ' 在线');
    setText('gpuKpiHostsSubMobile', '在线网关 ' + onlineGateways + ' / ' + gateways + ' 个');
    setText('gpuKpiGpus', Number(s.gpus || 0));
    setText('gpuKpiGpusSub', '最高 ' + (maxTemp !== null ? Math.round(maxTemp) + '°C' : '—') + ' · ' + fmtInt(totalPower) + ' W');
    setText('gpuKpiMiners', Number(s.miners_running || 0));
    setText('gpuKpiMinersSub', '· 共 ' + totalMinerInstances + ' 实例 · API ' + apiOkMiners + '/' + totalMinerInstances);
    setText('gpuKpiHashrate', totalHashHS > 0 ? fmtHashHs(totalHashHS) : '0 H/s');
    setText('gpuKpiHashrateSub', runningMiners > 0 ? ('API 正常 ' + apiOkMiners + '/' + totalMinerInstances + (minerKinds.length ? ' · ' + minerKinds.slice(0, 2).join('/') : '')) : '暂无运行矿工');
    setText('gpuKpiOps', Number(s.active_operations || 0));
    var rate = Number(s.success_rate || 0);
    if (!isFinite(rate)) rate = 0;
    setText('gpuKpiOpsSub', '· 24h ' + Number(s.finished_24h || 0) + ' 单 · ' + Math.round(rate * 100) + '%');
    var gatePills = $('gpuGatePills');
    if (gatePills) gatePills.innerHTML = gatesHtml(set);
    setText('gpuSubCntHosts', state.hosts.length);
    setText('gpuSubCntOps', Number(s.active_operations || 0));
    setText('gpuSubCntGateways', gateways);
    var siteSum = $('gpuSiteSummary');
    if (siteSum) {
      siteSum.textContent = gateways > 0 ? 'GPU 网关：' + onlineGateways + ' 在线 / ' + gateways + ' 已纳管' : '尚未纳管 GPU 网关';
      siteSum.classList.remove('hidden');
    }
    var syncText = state.lastSync ? fmtClock(state.lastSync) : '—';
    setText('gpuLastSync', syncText);
    setText('gpuLastSyncMobile', syncText);
    document.querySelectorAll('#tab-gpu-management [data-gpu-sub]').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-gpu-sub') === state.sub);
    });
  }

  function hostStatusOptions() {
    return [
      ['', '全部状态'],
      ['online', '在线'],
      ['offline', '离线'],
      ['stale', '库存已过期'],
      ['revoked', '网关已撤销']
    ];
  }

  function fmtRelative(ts) {
    var sec = Number(ts) || 0;
    if (!sec) return '—';
    var now = Date.now() / 1000;
    var diff = Math.max(0, now - sec);
    if (diff < 10) return '刚刚';
    if (diff < 60) return Math.floor(diff) + ' 秒前';
    if (diff < 3600) return Math.floor(diff / 60) + ' 分钟前';
    if (diff < 86400) return Math.floor(diff / 3600) + ' 小时前';
    return Math.floor(diff / 86400) + ' 天前';
  }

  function gpuModelShort(model, fallback) {
    var s = String(model || '').trim();
    s = s.replace(/^NVIDIA\s+GeForce\s+/i, '').replace(/^NVIDIA\s+/i, '').replace(/^AMD\s+Radeon\s+/i, '').replace(/^AMD\s+/i, '');
    if (!s) s = String(fallback || '').trim() || '未知 GPU';
    return s;
  }

  function hostGpuModels(h) {
    var counts = {};
    (h && h.gpus || []).forEach(function (d) {
      var label = gpuModelShort(d.model, d.device_id);
      counts[label] = (counts[label] || 0) + 1;
    });
    return Object.keys(counts).sort(function (a, b) {
      return counts[b] - counts[a] || a.localeCompare(b, 'zh-CN');
    }).map(function (k) { return { model: k, count: counts[k] }; });
  }

  function hostAvgFan(h) {
    var sum = 0, n = 0;
    (h && h.gpus || []).forEach(function (d) {
      var f = Number(d.fan_pct);
      if (isFinite(f) && f > 0) { sum += f; n++; }
    });
    return n ? Math.round(sum / n) : null;
  }

  function hostTotalHash(h) {
    var sum = 0;
    (h && h.miners || []).forEach(function (m) {
      if (!m.running) return;
      var v = Number(m.hashrate_hs);
      if (isFinite(v) && v > 0) sum += v;
    });
    return sum;
  }

  function hostTotalShares(h) {
    var a = null, r = null;
    (h && h.miners || []).forEach(function (m) {
      if (m.accepted_shares != null && isFinite(Number(m.accepted_shares))) {
        a = (a == null ? 0 : a) + Number(m.accepted_shares);
      }
      if (m.rejected_shares != null && isFinite(Number(m.rejected_shares))) {
        r = (r == null ? 0 : r) + Number(m.rejected_shares);
      }
    });
    return (a == null && r == null) ? null : { a: a == null ? 0 : a, r: r == null ? 0 : r };
  }

  function hostErrorCodes(h) {
    var out = [];
    (h && h.miners || []).forEach(function (m) {
      var code = String(m.last_error_code || '').trim();
      if (code && out.indexOf(code) < 0) out.push(code);
    });
    return out;
  }

  function hostTemplateNames(h) {
    var out = [];
    (h && h.miners || []).forEach(function (m) {
      var name = String(m.active_template_name || m.active_template_id || '').trim();
      if (name && out.indexOf(name) < 0) out.push(name);
    });
    return out;
  }

  function hostPoolSummary(h) {
    var hosts = [], pools = 0;
    (h && h.miners || []).forEach(function (m) {
      var ps = m.pool_summary;
      if (!ps) return;
      var host = String(ps.pool_host_masked || '').trim();
      if (host && hosts.indexOf(host) < 0) hosts.push(host);
      var n = Number(ps.pool_count);
      if (isFinite(n) && n > pools) pools = n;
    });
    return { hosts: hosts, poolCount: pools };
  }

  function hostIsAnomaly(h) {
    if (hostStatusMeta(h).key !== 'online') return true;
    var miners = h && h.miners || [];
    var mc = hostMinerCounts(h);
    if (hostErrorCodes(h).length) return true;
    if (mc.total > 0 && mc.running < mc.total) return true;
    if (mc.total > 0 && mc.running > 0 && hostTotalHash(h) <= 0) return true;
    return false;
  }

  function hostIsHot(h) {
    var mt = hostMaxTemp(h);
    return mt !== null && mt >= 80;
  }

  function hostSortPriority(h) {
    if (hostIsAnomaly(h)) return 0;
    if (hostIsHot(h)) return 1;
    return 2;
  }

  function hostSortValue(h, key) {
    if (key === 'host') return String(hostDisplayName(h) + ' ' + (h.lan_ip || '')).toLowerCase();
    if (key === 'status') return hostSortPriority(h) * 100 + (hostStatusMeta(h).key === 'online' ? 0 : 1);
    if (key === 'temp') { var mt = hostMaxTemp(h); return mt === null ? -1 : mt; }
    if (key === 'power') return hostGpuPower(h);
    if (key === 'hashrate') return hostTotalHash(h);
    if (key === 'reported') return Number(h.reported_at_ts) || 0;
    return 0;
  }

  function compareHostsBy(a, b, key, dir) {
    var va = hostSortValue(a, key), vb = hostSortValue(b, key);
    var cmp = 0;
    if (typeof va === 'number' && typeof vb === 'number') cmp = va - vb;
    else cmp = String(va).localeCompare(String(vb), 'zh-CN');
    if (cmp === 0) cmp = hostSortPriority(a) - hostSortPriority(b);
    if (cmp === 0) cmp = String(hostDisplayName(a) + '|' + (a.lan_ip || '')).localeCompare(String(hostDisplayName(b) + '|' + (b.lan_ip || '')), 'zh-CN');
    return dir === 'desc' ? -cmp : cmp;
  }

  function sortHosts(rows) {
    var sort = state.hostSort || {};
    var out = rows.slice();
    if (sort.key) {
      out.sort(function (a, b) { return compareHostsBy(a, b, sort.key, sort.dir || 'asc'); });
      return out;
    }
    out.sort(function (a, b) {
      var pa = hostSortPriority(a), pb = hostSortPriority(b);
      if (pa !== pb) return pa - pb;
      return String(hostDisplayName(a) + '|' + (a.lan_ip || '')).localeCompare(String(hostDisplayName(b) + '|' + (b.lan_ip || '')), 'zh-CN');
    });
    return out;
  }

  function toggleHostSort(key) {
    var allowed = { host: 1, status: 1, temp: 1, power: 1, hashrate: 1, reported: 1 };
    if (!allowed[key]) return;
    var cur = state.hostSort || { key: '', dir: '' };
    if (cur.key === key) {
      state.hostSort = { key: key, dir: cur.dir === 'asc' ? 'desc' : 'asc' };
    } else {
      state.hostSort = { key: key, dir: (key === 'host' || key === 'status') ? 'asc' : 'desc' };
    }
    updateHostsListDom();
  }

  function sortHeaderHtml(key, label, extraClass) {
    var cur = state.hostSort || {};
    var active = cur.key === key;
    var dir = active ? cur.dir : '';
    var cls = 'gpu-sort-btn' + (active ? ' sorted ' + (dir === 'desc' ? 'sort-desc' : 'sort-asc') : '') + (extraClass ? ' ' + extraClass : '');
    return '<button type="button" class="' + cls + '" data-gpu-sort="' + esc(key) + '" title="点击按' + esc(label) + '排序">' + esc(label) + ' <span class="gpu-sort-ic">' + (active ? (dir === 'desc' ? '↓' : '↑') : '⇅') + '</span></button>';
  }

  function filteredHosts() {
    var q = String(state.hostSearch || '').trim().toLowerCase();
    var rows = state.hosts.filter(function (h) {
      if (isPureGatewayHost(h)) return false;
      if (state.hostGateway && h.agent_id !== state.hostGateway) return false;
      if (state.hostStatus && hostStatusMeta(h).key !== state.hostStatus) return false;
      var caps = capsOf(h);
      if (state.hostCap) {
        if (state.hostCap === 'miner_control' && !caps.miner_control) return false;
        if (state.hostCap === 'template_apply' && !caps.template_apply) return false;
        if (state.hostCap === 'tuning' && !caps.tuning) return false;
        if (state.hostCap === 'host_reboot' && !caps.host_reboot) return false;
      }
      if (!q) return true;
      var hay = [h.host_id, h.hostname, h.display_name, h.lan_ip, h.site_name, h.agent_name, h.agent_id, h.os_version];
      (h.gpus || []).forEach(function (d) { hay.push(d.device_id, d.vendor, d.model, d.driver_version); });
      (h.miners || []).forEach(function (m) { hay.push(m.miner_id, m.name, m.kind, m.algorithm, m.active_template_name, m.active_template_id); });
      return hay.join(' ').toLowerCase().indexOf(q) >= 0;
    });
    return sortHosts(rows);
  }

  function selectedHostsList() {
    return state.hosts.filter(function (h) { return !!state.selectedHosts[hostKey(h)]; });
  }

  function pruneHostState() {
    var valid = {};
    state.hosts.forEach(function (h) { valid[hostKey(h)] = true; });
    Object.keys(state.selectedHosts).forEach(function (k) { if (!valid[k]) delete state.selectedHosts[k]; });
    Object.keys(state.expandedHosts).forEach(function (k) { if (!valid[k]) delete state.expandedHosts[k]; });
  }

  function capsPillsHtml(h) {
    var caps = capsOf(h);
    var items = [
      ['miner_control', '矿工控制', 'ok'],
      ['template_apply', '模板切换', 'ok'],
      ['tuning', 'GPU 调参', 'warn'],
      ['host_reboot', '主机重启', 'warn']
    ];
    return items.map(function (it) {
      return '<span class="gpu-cap ' + (caps[it[0]] ? it[2] : 'off') + '">' + it[1] + '</span>';
    }).join('');
  }

  function hostStatusSubHtml(h) {
    var st = hostStatusMeta(h);
    var bits = [];
    if (st.key === 'revoked') bits.push({ t: '网关已撤销', cls: 'red' });
    else if (st.key === 'stale') bits.push({ t: '库存已过期', cls: 'warn' });
    else if (st.key === 'offline') bits.push({ t: h.reported_at_ts ? ('最近上报 ' + fmtRelative(h.reported_at_ts)) : '尚无上报记录', cls: 'red' });
    var errs = hostErrorCodes(h);
    if (errs.length) bits.push({ t: '错误 ' + errs[0], cls: 'red' });
    var mc = hostMinerCounts(h);
    if (st.key === 'online' && mc.total > 0 && mc.running < mc.total) bits.push({ t: (mc.total - mc.running) + ' 个矿工已停止', cls: 'warn' });
    else if (st.key === 'online' && mc.total > 0 && mc.running > 0 && hostTotalHash(h) <= 0 && !errs.length) bits.push({ t: '总算力为 0', cls: 'warn' });
    var mt = hostMaxTemp(h);
    if (mt !== null && mt >= 80) bits.unshift({ t: Math.round(mt) + '°C 高温', cls: 'red' });
    return bits.slice(0, 2).map(function (b) {
      return '<div class="gpu-status-sub ' + b.cls + '">' + esc(b.t) + '</div>';
    }).join('');
  }

  function gpuSummaryCellHtml(h) {
    var gpus = h.gpus || [];
    if (!gpus.length) return '<span class="gpu-muted-note">未识别到 GPU</span>';
    var models = hostGpuModels(h);
    var chips = models.slice(0, 2).map(function (m) {
      return '<span class="gpu-model-chip" title="' + esc(m.model) + '">' + esc(m.count + '× ' + m.model) + '</span>';
    });
    if (models.length > 2) chips.push('<span class="gpu-model-chip">+' + (models.length - 2) + ' 型号</span>');
    var mt = hostMaxTemp(h), pw = hostGpuPower(h), fan = hostAvgFan(h);
    var metrics = [];
    if (mt !== null) metrics.push('<span class="gpu-metric-chip' + (mt >= 85 ? ' hot' : (mt >= 70 ? ' warm' : '')) + '">' + esc(Math.round(mt)) + '°C</span>');
    if (pw > 0) metrics.push('<span class="gpu-metric-chip">' + esc(fmtInt(pw)) + 'W</span>');
    if (fan !== null) metrics.push('<span class="gpu-metric-chip">扇 ' + esc(fan) + '%</span>');
    return '<div class="gpu-model-chips" title="' + esc(gpus.map(function (d) { return d.model || d.device_id || ''; }).join(' / ')) + '">' + chips.join('') + '</div>' +
      (metrics.length ? '<div class="gpu-metric-chips">' + metrics.join('') + '</div>' : '');
  }

  function minerSummaryCellHtml(h) {
    var miners = h.miners || [];
    if (!miners.length) return '<span class="gpu-muted-note">无矿工实例</span>';
    var c = hostMinerCounts(h);
    var total = hostTotalHash(h);
    var shares = hostTotalShares(h);
    var apiOk = miners.filter(function (m) { return !!m.api_ok; }).length;
    var head = '<div class="gpu-hash-main">' + esc(total > 0 ? fmtHashHs(total) : (c.running > 0 ? '0 H/s' : '—')) + '</div>';
    var sub = '矿工 ' + c.running + ' / ' + c.total + ' 运行 · API ' + apiOk + '/' + c.total;
    if (shares) sub += ' · A ' + shares.a + ' / R ' + shares.r;
    var algos = [];
    miners.forEach(function (m) {
      var piece = (m.algorithm ? m.algorithm + ' · ' : '') + (KIND_LABEL[m.kind] || m.kind || '');
      if (piece && algos.indexOf(piece) < 0) algos.push(piece);
    });
    var errs = hostErrorCodes(h);
    return head + '<div class="gpu-cell-sub">' + esc(sub) + '</div>' +
      (algos.length ? '<div class="gpu-cell-sub gpu-muted-note">' + esc(algos.slice(0, 2).join(' | ')) + (algos.length > 2 ? ' 等' : '') + '</div>' : '') +
      (errs.length ? '<div class="gpu-cell-sub gpu-err-text" title="' + esc(apiErrorLabel(errs[0])) + '">' + esc(apiErrorLabel(errs[0])) + '</div>' : '');
  }

  function templatePoolCellHtml(h) {
    var tpls = hostTemplateNames(h);
    var tplText = tpls.length ? tpls[0] + (tpls.length > 1 ? ' +' + (tpls.length - 1) : '') : '未应用模板';
    var pool = hostPoolSummary(h);
    var poolBits = [];
    if (pool.hosts.length) {
      poolBits.push(pool.hosts[0]);
      if (pool.hosts.length > 1) poolBits.push('等 ' + pool.hosts.length + ' 个矿池');
      if (pool.poolCount > 0) poolBits.push(pool.poolCount + ' 池');
    }
    var poolText = poolBits.length ? poolBits.join(' · ') : '矿池未知';
    return '<div class="gpu-tpl-name" title="' + esc(tpls.join(' / ') || '未应用模板') + '">' + esc(tplText) + '</div>' +
      '<div class="gpu-pool-sub" title="' + esc(poolText) + '">' + esc(poolText) + '</div>';
  }

  function hostReportedCellHtml(h) {
    var ts = Number(h.reported_at_ts) || 0;
    var stale = hostStatusMeta(h).key !== 'online' || h.stale;
    return '<div class="gpu-report-time' + (stale ? ' stale' : '') + '" title="' + esc(ts ? fmtStamp(ts) : '尚无上报') + '">' + esc(fmtRelative(ts)) + '</div>';
  }

  function gpuGpuStatusBadge(d) {
    var t = Number(d.temp_c);
    if (!isFinite(t)) return '<span class="gpu-mini-status off">无遥测</span>';
    if (t >= 80) return '<span class="gpu-mini-status hot">高温</span>';
    return '<span class="gpu-mini-status ok">正常</span>';
  }

  function expandHostHtml(h) {
    var gpus = h.gpus || [];
    var miners = h.miners || [];
    var parts = [];
    var caps = capsOf(h);
    parts.push('<div class="gpu-expand-box">');
    parts.push('<div class="gpu-caps">' + capsPillsHtml(h) +
      '<span class="gpu-cap ' + (h.agent_online ? 'ok' : 'off') + '">网关：' + (h.agent_online ? '在线' : '离线') + '</span>' +
      '<span class="gpu-cap ' + (h.stale ? 'warn' : 'ok') + '">上报：' + esc(fmtStamp(h.reported_at_ts)) + '</span>' +
      '<span class="gpu-cap off">Agent：' + esc(h.agent_version || '—') + '</span>' +
      '<span class="gpu-cap off">网关 ID：' + esc(h.agent_id || '—') + '</span>' +
      '<span class="gpu-cap off">内存：' + esc(fmtMem(h.mem_used_mb)) + ' / ' + esc(fmtMem(h.mem_total_mb)) + '</span>' +
      '<span class="gpu-cap off">运行：' + esc(fmtDur(h.uptime_sec)) + '</span>' +
      '<span class="gpu-cap off">OS：' + esc(h.os_version || '—') + '</span></div>');
    if (gpus.length) {
      var microRows = gpus.map(function (d, idx) {
        var t = Number(d.temp_c);
        var tempCls = !isFinite(t) ? '' : (t >= 85 ? 'hot' : (t >= 80 ? 'warn' : (t >= 70 ? 'warm' : 'ok')));
        var pw = Number(d.power_w), lim = Number(d.power_limit_w);
        var pct = (isFinite(pw) && isFinite(lim) && lim > 0) ? Math.max(0, Math.min(100, Math.round(pw * 100 / lim))) : null;
        var powerTxt = d.power_w != null ? (Math.round(pw) + ' W' + (d.power_limit_w != null ? ' / ' + Math.round(lim) + ' W' : '')) : '—';
        var fanTxt = d.fan_pct != null ? Math.round(Number(d.fan_pct)) + '%' : '—';
        var utilTxt = d.util_pct != null ? Math.round(Number(d.util_pct)) + '%' : '—';
        var coreTxt = d.core_clock_mhz != null ? Math.round(Number(d.core_clock_mhz)) + ' MHz' : '—';
        var memTxt = d.mem_clock_mhz != null ? Math.round(Number(d.mem_clock_mhz)) + ' MHz' : '—';
        var vram = d.vram_mb ? ' · ' + fmtMem(d.vram_mb) : '';
        var hashTxt = (d.hashrate_hs != null && isFinite(Number(d.hashrate_hs)) && Number(d.hashrate_hs) > 0) ? fmtHashHs(d.hashrate_hs) : '—';
        return '<tr>' +
          '<td class="mono">' + esc(d.device_id || ('GPU ' + idx)) + '</td>' +
          '<td>' + esc(gpuModelShort(d.model, d.device_id)) + esc(vram) + '</td>' +
          '<td class="mono ok">' + esc(hashTxt) + '</td>' +
          '<td class="' + tempCls + '">' + esc(d.temp_c != null ? Math.round(t) + '°C' : '—') + '</td>' +
          '<td>' + esc(fanTxt) + '</td>' +
          '<td>' + esc(powerTxt) + (pct !== null ? '<div class="gpu-mini-bar"><i style="width:' + pct + '%"></i></div>' : '') + '</td>' +
          '<td>' + esc(utilTxt) + '</td>' +
          '<td class="mono">' + esc(coreTxt + ' / ' + memTxt) + '</td>' +
          '<td class="mono">' + esc(d.driver_version || '—') + ' ' + gpuGpuStatusBadge(d) + '</td>' +
          '</tr>';
      }).join('');
      parts.push('<div class="gpu-micro-wrap" data-gpu-gpu-micro="1"><div class="gpu-micro-head"><b>逐卡遥测 · ' + esc(hostDisplayName(h)) + '</b><span>' + esc(h.gpus.length + ' 张 GPU · 驱动 ' + ((gpus[0] && gpus[0].driver_version) || '—')) + '</span></div>' +
        '<table class="gpu-micro-table gpu-gpu-micro-table"><thead><tr><th>GPU</th><th>型号 / 显存</th><th>单卡算力</th><th>温度</th><th>风扇</th><th>功耗 / 上限</th><th>利用率</th><th>核心 / 显存频率</th><th>驱动 / 状态</th></tr></thead><tbody>' + microRows + '</tbody></table></div>');
    } else {
      parts.push('<span class="gpu-muted-note">未识别到 GPU 显卡。</span>');
    }
    if (miners.length) {
      var minerRows = miners.map(function (m) {
        var shares = '—';
        if (m.accepted_shares != null || m.rejected_shares != null) shares = 'A ' + (m.accepted_shares != null ? Number(m.accepted_shares) : 0) + ' / R ' + (m.rejected_shares != null ? Number(m.rejected_shares) : 0);
        var tpl = m.active_template_name || m.active_template_id || '—';
        var ps = m.pool_summary;
        var pool = ps && ps.pool_host_masked ? ps.pool_host_masked + (Number(ps.pool_count) > 0 ? ' · ' + Number(ps.pool_count) + ' 池' : '') : '—';
        var statusBits = [m.running ? '运行中' : '已停止'];
        if (m.uptime_sec) statusBits.push(fmtDur(m.uptime_sec));
        if (m.algorithm) statusBits.push(m.algorithm);
        var noteBits = [];
        if (m.pid) noteBits.push('PID ' + m.pid);
        if (m.api_ok != null) noteBits.push('API ' + (m.api_ok ? '正常' : '异常'));
        if (m.effective_api_url) noteBits.push(m.effective_api_url);
        if (m.last_error_code) noteBits.push(apiErrorLabel(m.last_error_code));
        return '<tr>' +
          '<td><b>' + esc(m.name || m.miner_id || '矿工') + '</b><div class="gpu-micro-sub mono">' + esc(m.miner_id || '') + '</div></td>' +
          '<td>' + esc(KIND_LABEL[m.kind] || m.kind || '—') + '</td>' +
          '<td>' + esc(statusBits.join(' · ')) + '</td>' +
          '<td>' + esc(fmtHashHs(m.hashrate_hs)) + '<div class="gpu-micro-sub">' + esc(shares) + '</div></td>' +
          '<td>' + esc(tpl) + '<div class="gpu-micro-sub">' + esc(pool) + '</div></td>' +
          '<td>' + esc(noteBits.join(' · ') || '—') + '</td>' +
          '</tr>';
      }).join('');
      parts.push('<div class="gpu-micro-wrap" data-gpu-miner-micro="1"><div class="gpu-micro-head"><b>矿工明细 · ' + esc(miners.length + ' 个实例') + '</b><span>钱包与密码仅保留在站点本地模板</span></div>' +
        '<table class="gpu-micro-table gpu-miner-micro-table"><thead><tr><th>矿工实例</th><th>类型</th><th>状态 / 算法</th><th>算力 / 份额</th><th>模板 / 矿池</th><th>备注</th></tr></thead><tbody>' + minerRows + '</tbody></table></div>');
    } else {
      parts.push('<span class="gpu-muted-note">该主机暂无矿工实例。</span>');
    }
    parts.push('</div>');
    return parts.join('');
  }

  function hostQuickDisabled(h, action) {
    var writable = hostWritable(h);
    var caps = capsOf(h);
    if (!writable) return { disabled: true, title: hostBlockedReason(h) };
    if (action === 'miner_start' || action === 'miner_restart') {
      if (!caps.miner_control) return { disabled: true, title: '主机未开启矿工进程控制能力' };
      if (!(h.miners || []).length) return { disabled: true, title: '该主机没有矿工实例' };
      return { disabled: false, title: '' };
    }
    if (action === 'host_reboot') {
      if (!caps.host_reboot) return { disabled: true, title: '主机未开启主机重启能力（需网关与 GPU Agent 本地同时开启）' };
      return { disabled: false, title: '' };
    }
    return { disabled: true, title: '不支持的动作' };
  }

  function hostQuickBtnHtml(h, action, label, cls, extraAttr) {
    var d = hostQuickDisabled(h, action);
    return '<button type="button" class="btn-sm' + (cls ? ' ' + cls : '') + '" data-gpu-host-quick-op="' + esc(action) + '" data-gpu-quick-host="' + esc(hostKey(h)) + '"' + (extraAttr || '') + (d.disabled ? ' disabled title="' + esc(d.title) + '"' : '') + '>' + esc(label) + '</button>';
  }

  function hostCardHtml(h) {
    var key = hostKey(h);
    var st = hostStatusMeta(h);
    var selected = !!state.selectedHosts[key];
    var gpus = h.gpus || [];
    var mc = hostMinerCounts(h);
    var mt = hostMaxTemp(h);
    var models = hostGpuModels(h);
    var modelText = models.length ? models.slice(0, 2).map(function (m) { return m.count + '× ' + m.model; }).join(' + ') + (models.length > 2 ? ' +' + (models.length - 2) + ' 型号' : '') : '未识别到 GPU';
    var totalHash = hostTotalHash(h);
    var tpls = hostTemplateNames(h);
    var tplText = tpls.length ? tpls[0] + (tpls.length > 1 ? ' +' + (tpls.length - 1) : '') : '未应用模板';
    var pool = hostPoolSummary(h);
    var poolText = pool.hosts.length ? pool.hosts[0] + (pool.poolCount > 0 ? ' · ' + pool.poolCount + ' 池' : '') : '矿池未知';
    var statusSub = hostStatusSubHtml(h);
    var metaBits = [];
    if (h.local) metaBits.push('<span class="gpu-chip-tag">网关本机</span>');
    metaBits.push('<span class="mono">' + esc(h.lan_ip || h.hostname || '—') + '</span>');
    metaBits.push('<span class="gpu-card-meta-sep">·</span>');
    if (st.key === 'online') {
      metaBits.push('<span>' + (h.os_version ? esc(h.os_version.indexOf('windows') === 0 ? 'Win64' : h.os_version) : '—') + '</span>');
    } else {
      metaBits.push('<span>最近上报 ' + esc(fmtStamp(h.reported_at_ts)) + '</span>');
    }
    var cardCls = 'gpu-host-card' + (st.key === 'online' ? '' : ' offline') + (hostIsAnomaly(h) ? ' gpu-card-anomaly' : (hostIsHot(h) ? ' gpu-card-hot' : ''));
    return '<div class="' + cardCls + '">' +
      '<div class="gpu-card-head"><div class="gpu-card-title"><input type="checkbox" data-gpu-host-check="' + esc(key) + '"' + (selected ? ' checked' : '') + ' aria-label="选择主机 ' + esc(hostDisplayName(h)) + '" /><span>' + esc(hostDisplayName(h)) + '</span></div><span class="badge ' + st.cls + '">' + esc(st.label) + '</span></div>' +
      '<div class="gpu-card-meta">' + metaBits.join('') + '</div>' +
      '<div class="gpu-card-metrics">' +
        '<div><span>GPU 显卡</span><b' + (mt !== null && mt >= 80 ? ' class="warn"' : '') + ' title="' + esc(modelText) + '">' + esc(modelText) + '</b></div>' +
        '<div><span>总算力</span><b class="' + (totalHash > 0 ? 'ok' : '') + '">' + esc(totalHash > 0 ? fmtHashHs(totalHash) : '—') + '</b></div>' +
        '<div><span>矿工实例</span><b class="' + (mc.running > 0 ? 'ok' : '') + '">' + (mc.running > 0 ? '运行 ' : '停止 ') + mc.running + ' / ' + mc.total + '</b></div>' +
      '</div>' +
      '<div class="gpu-card-extra">' +
        '<span>最高温 <b>' + esc(mt !== null ? Math.round(mt) + '°C' : '—') + '</b></span>' +
        '<span>总功耗 <b>' + (gpus.length ? esc(fmtInt(hostGpuPower(h))) + ' W' : '-- W') + '</b></span>' +
        '<span>风扇 <b>' + (hostAvgFan(h) !== null ? esc(hostAvgFan(h)) + '%' : '—') + '</b></span>' +
      '</div>' +
      '<div class="gpu-card-tplpool"><span class="gpu-tpl-name" title="' + esc(tpls.join(' / ') || '未应用模板') + '">' + esc(tplText) + '</span><span class="gpu-pool-sub" title="' + esc(poolText) + '">' + esc(poolText) + '</span></div>' +
      (statusSub ? '<div class="gpu-card-status">' + statusSub + '</div>' : '') +
      '<div class="gpu-card-actions">' +
        '<button type="button" class="btn-sm gpu-btn-info" data-gpu-host-open="' + esc(key) + '" data-gpu-host-focus="miner">切换模板</button>' +
        hostQuickBtnHtml(h, 'miner_start', '启动矿工', '') +
        hostQuickBtnHtml(h, 'miner_restart', '重启矿工', 'gpu-btn-warn', ' data-gpu-host-quick-miner="' + esc(key) + '"') +
        hostQuickBtnHtml(h, 'host_reboot', '重启主机', 'btn-danger') +
        '<button type="button" class="btn-sm" data-gpu-host-open="' + esc(key) + '" data-gpu-host-focus="tune">调参</button>' +
        '<button type="button" class="btn-sm" data-gpu-host-open="' + esc(key) + '">详情</button>' +
      '</div>' +
      '</div>';
  }

  function hostTableRowHtml(h) {
    var key = hostKey(h);
    var st = hostStatusMeta(h);
    var selected = !!state.selectedHosts[key];
    var expanded = !!state.expandedHosts[key];
    var writable = hostWritable(h);
    var disabledTitle = writable ? '' : ' title="' + esc(hostBlockedReason(h)) + '"';
    var hostName = hostDisplayName(h);
    var subParts = [];
    if (h.hostname && h.hostname !== hostName) subParts.push(h.hostname);
    if (h.lan_ip) subParts.push(h.lan_ip);
    var up = fmtDur(h.uptime_sec);
    if (up && up !== '—' && h.uptime_sec) subParts.push('运行 ' + up);
    var hostSub = subParts.join(' · ') || h.host_id || '—';
    var gwName = shortAgentLabel(h.agent_name) || h.agent_name || '—';
    var rowCls = 'gpu-row' + (st.key === 'online' ? '' : ' gpu-row-offline') + (hostIsAnomaly(h) ? ' gpu-row-anomaly' : (hostIsHot(h) ? ' gpu-row-hot' : ''));
    var row = '<tr class="' + rowCls + '">' +
      '<td class="gpu-host-cb"><input type="checkbox" data-gpu-host-check="' + esc(key) + '"' + (selected ? ' checked' : '') + ' aria-label="选择主机 ' + esc(hostName) + '" /></td>' +
      '<td data-label="主机"><div class="gpu-host-main"><button type="button" class="gpu-expand-btn" data-gpu-host-expand="' + esc(key) + '" aria-expanded="' + (expanded ? 'true' : 'false') + '" title="展开/收起 GPU 遥测">' + (expanded ? '▾' : '▸') + '</button><div class="gpu-host-info"><div class="gpu-host-name" title="' + esc(hostName) + '">' + (h.local ? '<span class="gpu-chip-tag">网关本机</span> ' : '') + esc(hostName) + '</div><div class="gpu-host-sub" title="' + esc([h.hostname || '', h.lan_ip || '', h.os_version || ''].filter(Boolean).join(' · ')) + '">' + esc(hostSub) + '</div></div></div></td>' +
      '<td data-label="状态"><div class="gpu-v"><span class="badge ' + st.cls + '">' + esc(st.label) + '</span>' + hostStatusSubHtml(h) + '</div></td>' +
      '<td data-label="GPU 显卡"><div class="gpu-v">' + gpuSummaryCellHtml(h) + '</div></td>' +
      '<td data-label="算力 / 矿工"><div class="gpu-v">' + minerSummaryCellHtml(h) + '</div></td>' +
      '<td data-label="模板 / 矿池"><div class="gpu-v">' + templatePoolCellHtml(h) + '</div></td>' +
      '<td data-label="最近上报"><div class="gpu-v">' + hostReportedCellHtml(h) + '</div></td>' +
      '<td class="r" data-label="操作"><div class="gpu-v gpu-row-actions"><button type="button" class="btn-sm" data-gpu-host-refresh="' + esc(key) + '"' + (writable ? '' : ' disabled' + disabledTitle) + '>刷新</button>' +
        hostQuickBtnHtml(h, 'miner_start', '启动矿工', '') +
        hostQuickBtnHtml(h, 'miner_restart', '重启矿工', 'gpu-btn-warn', ' data-gpu-host-quick-miner="' + esc(key) + '"') +
        hostQuickBtnHtml(h, 'host_reboot', '重启主机', 'btn-danger') +
        '<button type="button" class="btn-primary btn-sm" data-gpu-host-open="' + esc(key) + '">管理 / 调参</button></div></td>' +
      '</tr>';
    if (expanded) row += '<tr class="gpu-expand-row"><td colspan="8">' + expandHostHtml(h) + '</td></tr>';
    return row;
  }

  function hostsToolbarHtml() {
    var gwOpts = ['<option value="">全部 GPU 网关（' + agentsList().length + '）</option>'].concat(agentsList().map(function (a) {
      var st = a.revoked_at_ts ? '已撤销' : (a.online ? '在线' : '离线');
      return '<option value="' + esc(a.agent_id) + '"' + (state.hostGateway === a.agent_id ? ' selected' : '') + '>' + esc((a.site_name || '未命名站点') + ' · ' + (shortAgentLabel(a.name) || a.name || a.agent_id) + '（' + st + '）') + '</option>';
    })).join('');
    var statusOpts = hostStatusOptions().map(function (o) {
      return '<option value="' + esc(o[0]) + '"' + (state.hostStatus === o[0] ? ' selected' : '') + '>' + esc(o[1]) + '</option>';
    }).join('');
    var capOpts = [['', '全部能力'], ['miner_control', '支持矿工控制'], ['template_apply', '支持模板切换'], ['tuning', '支持 GPU 调参'], ['host_reboot', '支持主机重启']].map(function (o) {
      return '<option value="' + o[0] + '"' + (state.hostCap === o[0] ? ' selected' : '') + '>' + o[1] + '</option>';
    }).join('');
    return '<input id="gpuHostSearch" class="gpu-search" type="search" placeholder="搜索主机 / IP / 网关 / GPU 型号 / 矿工…" value="' + esc(state.hostSearch) + '" />' +
      '<select id="gpuHostGateway" aria-label="筛选 GPU 网关">' + gwOpts + '</select>' +
      '<select id="gpuHostStatus" aria-label="筛选主机状态">' + statusOpts + '</select>' +
      '<select id="gpuHostCap" aria-label="筛选主机能力">' + capOpts + '</select>';
  }

  function hostsToolbarActionsHtml() {
    return '<div class="gpu-seg" role="group" aria-label="主机视图切换">' +
      '<button type="button" data-gpu-host-view="table" class="' + (state.hostView === 'table' ? 'active' : '') + '">紧凑表格</button>' +
      '<button type="button" data-gpu-host-view="cards" class="' + (state.hostView === 'cards' ? 'active' : '') + '">卡片视图</button>' +
      '</div>';
  }

  function bulkOptionsHtml() {
    var sel = selectedHostsList();
    var action = state.bulkAction || '';
    var isMiner = action === 'miner_start' || action === 'miner_stop' || action === 'miner_restart';
    var isTpl = action === 'apply_template';
    var minerMap = {};
    var tplList = [];
    sel.forEach(function (h) {
      (h.miners || []).forEach(function (m) {
        if (!minerMap[m.miner_id]) minerMap[m.miner_id] = { id: m.miner_id, label: (m.name || m.miner_id) + '（' + (KIND_LABEL[m.kind] || m.kind || '—') + '）' };
      });
      templatesForHost(h).forEach(function (t) {
        if (!tplList.some(function (x) { return x.template_id === t.template_id; })) tplList.push(t);
      });
    });
    var minerOpts = ['<option value="">全部匹配矿工实例</option>'].concat(Object.keys(minerMap).map(function (k) {
      return '<option value="' + esc(k) + '"' + (state.bulkMiner === k ? ' selected' : '') + '>' + esc(minerMap[k].label) + '</option>';
    })).join('');
    var tplOpts = tplList.length ? tplList.map(function (t) {
      return '<option value="' + esc(t.template_id) + '"' + (state.bulkTemplate === t.template_id ? ' selected' : '') + '>' + esc(templateLabel(t)) + '</option>';
    }).join('') : '<option value="">所选主机所属网关无可用模板</option>';
    if (tplList.length && !tplList.some(function (t) { return t.template_id === state.bulkTemplate; })) state.bulkTemplate = tplList[0].template_id;
    return {
      isMiner: isMiner,
      isTpl: isTpl,
      minerOpts: minerOpts,
      tplOpts: tplOpts
    };
  }

  function hostsBulkInnerHtml() {
    var sel = selectedHostsList();
    var agentSet = {};
    sel.forEach(function (h) { agentSet[h.agent_id] = true; });
    var agentCount = Object.keys(agentSet).length;
    var b = bulkOptionsHtml();
    var actionOpts = [
      ['', '批量动作…'],
      ['refresh', '只读刷新所选主机'],
      ['miner_start', '启动矿工（所选主机）'],
      ['miner_stop', '停止矿工（所选主机）'],
      ['miner_restart', '重启矿工（所选主机）'],
      ['apply_template', '切换模板（所选主机）'],
      ['host_reboot', '重启主机（所选主机）'],
      ['tune_reset', '恢复显卡基线（所选主机全部显卡）']
    ].map(function (o) {
      return '<option value="' + o[0] + '"' + (state.bulkAction === o[0] ? ' selected' : '') + '>' + o[1] + '</option>';
    }).join('');
    return '<label class="gpu-check-label"><input type="checkbox" id="gpuHostCheckAllBar" data-gpu-check-all="1" /> 全选当前列表</label>' +
      '<span class="gpu-bulk-count">已选 <b>' + sel.length + '</b> 台' + (agentCount > 1 ? '（跨 ' + agentCount + ' 个网关）' : '') + '</span>' +
      '<select id="gpuBulkAction" aria-label="批量动作">' + actionOpts + '</select>' +
      '<select id="gpuBulkMiner" class="' + (b.isMiner ? '' : 'hidden') + '" aria-label="选择矿工实例">' + b.minerOpts + '</select>' +
      '<select id="gpuBulkTemplate" class="' + (b.isTpl ? '' : 'hidden') + '" aria-label="选择模板">' + b.tplOpts + '</select>' +
      '<button type="button" class="btn-primary btn-sm gpu-bulk-run" data-gpu-bulk-run="1"' + (sel.length === 0 ? ' disabled' : '') + '>' + (state.bulkAction === 'refresh' ? '刷新所选' : '执行所选动作') + '</button>' +
      '<span class="gpu-bulk-quick">' +
        '<button type="button" class="btn-sm" data-gpu-bulk-quick="miner_start"' + (sel.length === 0 ? ' disabled' : '') + '>启动矿工</button>' +
        '<button type="button" class="btn-sm gpu-btn-warn" data-gpu-bulk-quick="miner_restart"' + (sel.length === 0 ? ' disabled' : '') + '>重启矿工</button>' +
        '<button type="button" class="btn-sm btn-danger" data-gpu-bulk-quick="host_reboot"' + (sel.length === 0 ? ' disabled' : '') + '>重启主机</button>' +
      '</span>' +
      '<span class="gpu-muted-note">同一任务仅限同一 GPU 网关；写操作先经服务端预检并弹出确认。</span>';
  }

  function gatewayGroups(rows) {
    var map = {};
    var order = [];
    function ensure(agentId) {
      if (!agentId) agentId = '';
      if (!map[agentId]) {
        var ag = agentsList().filter(function (a) { return a.agent_id === agentId; })[0] || null;
        map[agentId] = { agentId: agentId, agent: ag, rows: [] };
        order.push(agentId);
      }
      return map[agentId];
    }
    agentsList().forEach(function (a) { if (a && a.agent_id) ensure(a.agent_id); });
    rows.forEach(function (h) {
      var g = ensure(h.agent_id || '');
      if (!g.agent) g.agent = { agent_id: h.agent_id || '', site_name: h.site_name || '', name: h.agent_name || h.agent_id || '', online: !!h.agent_online, revoked_at_ts: h.agent_revoked ? 1 : 0 };
      g.rows.push(h);
    });
    var hasHostFilter = !!(String(state.hostSearch || '').trim() || state.hostStatus || state.hostCap);
    var groups = [];
    order.forEach(function (id) {
      if (state.hostGateway && id !== state.hostGateway) return;
      var g = map[id];
      if (hasHostFilter && !g.rows.length) return;
      var ag = g.agent || {};
      if (ag.revoked_at_ts && !g.rows.length && !ag.pure_gateway) return;
      g.name = shortAgentLabel(ag.name) || ag.name || ag.agent_id || id || '未命名网关';
      g.site = ag.site_name || (g.rows[0] && g.rows[0].site_name) || '未命名站点';
      groups.push(g);
    });
    groups.sort(function (a, b) {
      var ao = a.agent && a.agent.online && !a.agent.revoked_at_ts ? 0 : 1;
      var bo = b.agent && b.agent.online && !b.agent.revoked_at_ts ? 0 : 1;
      if (ao !== bo) return ao - bo;
      return String(a.name || '').localeCompare(String(b.name || ''));
    });
    return groups;
  }

  function gatewayGroupStats(g) {
    var ag = g.agent || {};
    var rows = g.rows || [];
    var hash = 0, power = 0;
    rows.forEach(function (h) { hash += hostTotalHash(h); power += hostGpuPower(h); });
    return {
      online: !!ag.online && !ag.revoked_at_ts,
      revoked: !!ag.revoked_at_ts,
      pure: !!ag.pure_gateway,
      hostCount: Number(ag.host_count != null ? ag.host_count : rows.length) || 0,
      onlineHosts: Number(ag.online_host_count != null ? ag.online_host_count : 0) || 0,
      gpus: Number(ag.gpu_count != null ? ag.gpu_count : 0) || 0,
      miners: Number(ag.miner_count != null ? ag.miner_count : 0) || 0,
      hash: hash,
      power: power
    };
  }

  function gatewayGroupHeadInner(g) {
    var st = gatewayGroupStats(g);
    var cls = st.revoked ? 'off' : (st.online ? 'on' : 'warn');
    var stateLabel = st.revoked ? '已撤销' : (st.online ? '在线' : '离线');
    var meta = st.pure
      ? '纯网关 · 无独立 GPU'
      : ('主机 ' + st.hostCount + ' 台 · 在线 ' + st.onlineHosts + ' · GPU ' + st.gpus + ' 张' + (st.miners ? ' · 矿工 ' + st.miners : ''));
    var extra = (st.hash > 0 ? ' · 算力 ' + fmtHashHs(st.hash) : '') + (st.power > 0 ? ' · 功耗 ' + fmtInt(st.power) + ' W' : '');
    return '<span class="gpu-gw-dot ' + cls + '"></span>' +
      '<b>' + esc(g.name || '未命名网关') + '</b>' +
      '<span class="gpu-gw-site">' + esc(g.site || '未命名站点') + '</span>' +
      '<span class="gpu-gw-state ' + cls + '">' + esc(stateLabel) + '</span>' +
      '<span class="gpu-gw-meta">' + esc(meta + extra) + '</span>';
  }

  function hostsListHtml() {
    var rows = filteredHosts();
    var groups = gatewayGroups(rows);
    if (!groups.length) {
      var emptyMsg = state.hosts.length
        ? '没有符合筛选条件的 GPU 主机。'
        : '尚无 GPU 主机库存。请点击右上角「＋ 网关接入码」生成一次性接入码，在站点客户端本地控制台的「GPU 网关」面板完成纳管并启动 GPU Agent 上报。';
      return '<div class="gpu-empty">' + esc(emptyMsg) + (agentsList().length || state.hosts.length ? '' : '<div style="margin-top:10px"><button type="button" class="btn-primary btn-sm" data-gpu-open-enroll="1">＋ 生成网关接入码</button></div>') + '</div>';
    }
    var tableRows = '';
    var cardParts = [];
    var hostRows = 0;
    groups.forEach(function (g) {
      tableRows += '<tr class="gpu-gw-group-row"><td colspan="8"><div class="gpu-gw-group">' + gatewayGroupHeadInner(g) + '</div></td></tr>';
      g.rows.forEach(function (h) { tableRows += hostTableRowHtml(h); hostRows++; });
      cardParts.push('<div class="gpu-gw-group-card">' + gatewayGroupHeadInner(g) + '</div>');
      g.rows.forEach(function (h) { cardParts.push(hostCardHtml(h)); });
    });
    if (!hostRows) {
      tableRows += '<tr><td colspan="8" style="text-align:center;color:var(--muted);padding:16px;font-size:12px">当前仅纳管纯网关，未托管独立 GPU 或矿工主机；纯网关只作分组头展示。</td></tr>';
    }
    var powerSorted = state.hostSort && state.hostSort.key === 'power';
    var powerSortBtn = '<button type="button" class="gpu-sort-btn gpu-sort-mini' + (powerSorted ? ' sorted ' + (state.hostSort.dir === 'desc' ? 'sort-desc' : 'sort-asc') : '') + '" data-gpu-sort="power" title="按总功耗排序">功耗 ' + (powerSorted ? (state.hostSort.dir === 'desc' ? '↓' : '↑') : '⇅') + '</button>';
    var table = '<div class="gpu-table-wrap gpu-hosts-table-wrap"><table class="gpu-table gpu-hosts-table" id="gpuHostsTable"><thead><tr>' +
      '<th class="gpu-cb-th" style="width:32px"><input type="checkbox" data-gpu-check-all="1" aria-label="全选当前列表主机" /></th>' +
      '<th>' + sortHeaderHtml('host', '主机 / IP') + '</th>' +
      '<th>' + sortHeaderHtml('status', '状态') + '</th>' +
      '<th class="gpu-th-gpu"><div class="gpu-th-flex">' + sortHeaderHtml('temp', 'GPU 显卡') + powerSortBtn + '</div></th>' +
      '<th>' + sortHeaderHtml('hashrate', '算力 / 矿工') + '</th>' +
      '<th>模板 / 矿池</th>' +
      '<th>' + sortHeaderHtml('reported', '最近上报') + '</th>' +
      '<th class="r">操作</th>' +
      '</tr></thead><tbody>' + tableRows + '</tbody></table></div>';
    var cards = '<div class="gpu-hosts-cards">' + cardParts.join('') + '</div>';
    return '<div class="gpu-hosts-view view-' + esc(state.hostView) + '">' + table + cards + '</div>';
  }

  function hostsPanelHtml() {
    return '<div class="card gpu-panel gpu-panel-hosts">' +
      '<div class="gpu-panel-top"><div class="gpu-toolbar">' + hostsToolbarHtml() + '</div><div class="gpu-toolbar-actions">' + hostsToolbarActionsHtml() + '</div></div>' +
      '<div id="gpuHostsBulk" class="gpu-bulk-bar">' + hostsBulkInnerHtml() + '</div>' +
      '<div id="gpuHostsListWrap">' + hostsListHtml() + '</div>' +
      '<div class="gpu-foot-note">同一任务仅限同一 GPU 网关；钱包与矿池密码仅保留在站点本地模板，服务端不留明文。</div>' +
      '</div>';
  }

  function syncHostCheckAllState() {
    var rows = filteredHosts();
    var selectedRows = rows.filter(function (h) { return !!state.selectedHosts[hostKey(h)]; });
    var all = rows.length > 0 && selectedRows.length === rows.length;
    var some = selectedRows.length > 0 && !all;
    document.querySelectorAll('#tab-gpu-management [data-gpu-check-all]').forEach(function (cb) {
      cb.checked = all;
      cb.indeterminate = some;
      cb.disabled = rows.length === 0;
    });
  }

  function updateHostsListDom() {
    var wrap = $('gpuHostsListWrap');
    if (wrap) wrap.innerHTML = hostsListHtml();
    var bulk = $('gpuHostsBulk');
    if (bulk) bulk.innerHTML = hostsBulkInnerHtml();
    syncHostCheckAllState();
  }

  function opsUrl() {
    var params = new URLSearchParams();
    params.set('page', String(state.opsPage));
    if (state.opsState) params.set('state', state.opsState);
    if (state.opsAgent) params.set('agent', state.opsAgent);
    return GPU_OPS_BASE + '&' + params.toString();
  }

  function opsPanelHtml() {
    var stateOpts = [['', '全部状态']].concat(Object.keys(STATE_META).map(function (k) { return [k, STATE_META[k][0]]; })).map(function (o) {
      return '<option value="' + esc(o[0]) + '"' + (state.opsState === o[0] ? ' selected' : '') + '>' + esc(o[1]) + '</option>';
    }).join('');
    var agentOpts = ['<option value="">全部网关</option>'].concat(agentsList().map(function (a) {
      return '<option value="' + esc(a.agent_id) + '"' + (state.opsAgent === a.agent_id ? ' selected' : '') + '>' + esc((a.site_name || '未命名站点') + ' · ' + (shortAgentLabel(a.name) || a.name || a.agent_id)) + '</option>';
    })).join('');
    var rows = (state.operations || []).map(function (op) {
      var meta = stateMeta(op.state);
      var sum = op.summary || {};
      var total = Number(sum.total || (op.targets ? op.targets.length : 0) || 0);
      var done = Number(sum.ok || 0) + Number(sum.failed || 0) + Number(sum.skipped || 0);
      var pct = total > 0 ? Math.min(100, Math.round(done * 100 / total)) : (op.terminal ? 100 : 0);
      var barColor = op.state === 'succeeded' ? 'var(--green)' : (op.state === 'failed' ? 'var(--red)' : (op.state === 'partial' ? 'var(--amber)' : 'var(--blue)'));
      var targets = (op.targets || []).length || total;
      return '<tr class="gpu-row">' +
        '<td data-label="任务"><div class="gpu-v"><span class="mono" title="' + esc(op.id || '') + '">' + esc(String(op.id || '').slice(-10)) + '</span><div class="gpu-muted-note">' + esc(op.created_by || 'admin') + '</div></div></td>' +
        '<td data-label="站点 / 网关"><div class="gpu-v">' + esc(gatewayLabel(op.agent_id)) + '</div></td>' +
        '<td data-label="动作"><div class="gpu-v">' + esc(actionLabel(op.action)) + ' <span class="gpu-risk-pill risk-' + esc(op.risk || 'low') + '">' + esc(riskLabel(op.risk)) + '</span></div></td>' +
        '<td data-label="目标数"><div class="gpu-v nums">' + esc(targets) + '</div></td>' +
        '<td data-label="进度"><div class="gpu-v"><div class="gpu-progress"><i style="width:' + pct + '%;background:' + barColor + '"></i></div><div class="gpu-muted-note nums">成功 ' + esc(sum.ok || 0) + ' · 失败 ' + esc(sum.failed || 0) + ' · 共 ' + esc(total) + '</div></div></td>' +
        '<td data-label="状态"><div class="gpu-v"><span class="badge ' + meta[1] + '">' + esc(meta[0]) + '</span>' + (op.error_code ? '<div class="gpu-muted-note">' + esc(op.error_code) + '</div>' : '') + '</div></td>' +
        '<td data-label="创建 / 结束"><div class="gpu-v">' + esc(fmtStamp(op.created_at_ts)) + (op.ended_at_ts ? '<div class="gpu-muted-note">结束 ' + esc(fmtStamp(op.ended_at_ts)) + '</div>' : '') + '</div></td>' +
        '<td class="r" data-label="操作"><div class="gpu-v gpu-row-actions"><button type="button" class="btn-sm" data-gpu-op-detail="' + esc(op.id || '') + '">详情</button>' + (op.state === 'queued' ? '<button type="button" class="btn-sm" data-gpu-op-cancel="' + esc(op.id || '') + '">取消</button>' : '') + '</div></td>' +
        '</tr>';
    }).join('');
    if (!rows) {
      rows = '<tr class="gpu-row"><td colspan="8"><div class="gpu-empty">暂无 GPU 任务。可在「主机与显卡」工作台发起刷新、矿工启停、模板切换或显卡调参。</div></td></tr>';
    }
    var pages = Math.max(1, Math.ceil(state.opsTotal / state.opsPageSize));
    return '<div class="card gpu-panel">' +
      '<div class="gpu-panel-top"><div class="gpu-toolbar">' +
      '<select id="gpuOpsState" aria-label="筛选任务状态">' + stateOpts + '</select>' +
      '<select id="gpuOpsAgent" aria-label="筛选 GPU 网关">' + agentOpts + '</select>' +
      '</div><div class="gpu-toolbar-actions"><span class="gpu-muted-note">CPU/GPU 任务队列 · 单任务最多 32 个目标</span></div></div>' +
      '<div class="gpu-table-wrap gpu-cardify"><table class="gpu-table" style="min-width:980px"><thead><tr>' +
      '<th>任务</th><th>站点 / 网关</th><th>动作</th><th>目标数</th><th>进度</th><th>状态</th><th>创建 / 结束</th><th class="r">操作</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>' +
      '<div class="gpu-pager"><span class="nums">第 ' + esc(state.opsPage) + ' / ' + esc(pages) + ' 页 · 共 ' + esc(state.opsTotal) + ' 条</span>' +
      '<div class="row"><button type="button" class="btn-sm" data-gpu-op-page="prev"' + (state.opsPage <= 1 ? ' disabled' : '') + '>上一页</button><button type="button" class="btn-sm" data-gpu-op-page="next"' + (state.opsPage >= pages ? ' disabled' : '') + '>下一页</button></div></div>' +
      '</div>';
  }

  function gatewaysPanelHtml() {
    var agents = agentsList();
    var gwRows = agents.map(function (g) {
      var revoked = !!g.revoked_at_ts;
      var stBadge = revoked ? '<span class="badge b-gray">已撤销</span>' : (g.online ? '<span class="badge b-green">在线</span>' : '<span class="badge b-gray">离线</span>');
      return '<tr class="gpu-row">' +
        '<td data-label="站点"><div class="gpu-v">' + esc(g.site_name || '未命名站点') + '</div></td>' +
        '<td data-label="网关 / 代理"><div class="gpu-v"><b title="' + esc(g.name || g.agent_id || '') + '">' + esc(shortAgentLabel(g.name) || g.name || g.agent_id) + '</b><div class="gpu-muted-note mono">' + esc(g.agent_id) + (g.client_version ? ' · v' + esc(g.client_version) : '') + '</div></div></td>' +
        '<td data-label="状态"><div class="gpu-v">' + stBadge + (g.capabilities && g.capabilities.length ? '<div class="gpu-muted-note">' + esc(g.capabilities.slice(0, 2).join(' · ')) + '</div>' : '') + '</div></td>' +
        '<td data-label="在线主机 / 总主机"><div class="gpu-v nums"><b>' + esc(Number(g.online_host_count || 0)) + '</b> / ' + esc(Number(g.host_count || 0)) + '</div></td>' +
        '<td data-label="GPU 卡"><div class="gpu-v nums">' + esc(Number(g.gpu_count || 0)) + '</div></td>' +
        '<td data-label="矿工实例"><div class="gpu-v nums">' + esc(Number(g.miner_count || 0)) + '</div></td>' +
        '<td data-label="活动任务"><div class="gpu-v nums">' + esc(Number(g.active_operations || 0)) + '</div></td>' +
        '<td data-label="最近同步"><div class="gpu-v">' + esc(fmtStamp(g.last_seen_at_ts)) + '</div></td>' +
        '<td class="r" data-label="操作"><div class="gpu-v gpu-row-actions">' + (revoked ? '<span class="gpu-muted-note">已撤销</span>' : '<button type="button" class="btn-sm btn-danger" data-gpu-gw-revoke="' + esc(g.agent_id) + '">撤销网关</button>') + '</div></td>' +
        '</tr>';
    }).join('');
    if (!gwRows) {
      gwRows = '<tr class="gpu-row"><td colspan="9"><div class="gpu-empty">尚无已纳管 GPU 网关。点击右上角「＋ 生成接入码」，在站点客户端本地控制台的「GPU 网关」面板粘贴完成纳管。 <div style="margin-top:8px"><button type="button" class="btn-primary btn-sm" data-gpu-open-enroll="1">＋ 生成网关接入码</button></div></div></td></tr>';
    }
    var tplCards = (state.templates || []).map(function (t) {
      return '<div class="gpu-tpl-card"><div class="gpu-tpl-name">' + esc(t.name || '未命名模板') + '</div>' +
        '<div class="gpu-muted-note mono" style="margin-top:3px">' + esc(t.template_id || '—') + '</div>' +
        '<div class="gpu-tpl-meta"><span class="gpu-kind-pill">' + esc(KIND_LABEL[t.miner_kind] || t.miner_kind || '—') + '</span><span class="gpu-cap">' + esc(t.coin || '—') + '</span><span class="gpu-cap">' + esc(Number(t.pool_count || 0)) + ' 个矿池</span></div></div>';
    }).join('');
    if (!tplCards) tplCards = '<div class="gpu-empty">尚无同步的矿池模板摘要。模板内容只保存在站点与 GPU Agent 本地；服务端只展示模板 ID、名称、软件类型、币种与矿池数量。</div>';
    return '<div class="card gpu-panel">' +
      '<div class="gpu-panel-top"><div><b style="font-size:13px">GPU 网关</b><div class="gpu-muted-note">网关由站点客户端经加密 Mux 控制流纳管；撤销后其控制请求立即被拒绝，可重新生成接入码纳管。</div></div>' +
      '<div class="gpu-toolbar-actions"><button type="button" class="btn-primary btn-sm" data-gpu-open-enroll="1">＋ 生成接入码</button></div></div>' +
      '<div class="gpu-table-wrap gpu-cardify gpu-gw-table-wrap"><table class="gpu-table" style="min-width:920px"><thead><tr>' +
      '<th>站点</th><th>网关 / 代理</th><th>状态</th><th>在线主机 / 总主机</th><th>GPU 卡</th><th>矿工实例</th><th>活动任务</th><th>最近同步</th><th class="r">操作</th>' +
      '</tr></thead><tbody>' + gwRows + '</tbody></table></div>' +
      '<div class="gpu-sec-title">站点本地矿池模板（只读脱敏摘要）</div>' +
      '<div class="gpu-muted-note" style="margin-bottom:8px">服务端只同步模板 ID、名称、矿工软件类型、币种与矿池数量；钱包、矿工名、矿池地址与密码永远只保留在站点与 GPU Agent 本地。</div>' +
      '<div class="gpu-tpl-list">' + tplCards + '</div>' +
      '</div>';
  }

  function auditPanelHtml() {
    var rows = (state.audit || []).map(function (ev) {
      var kind = AUDIT_KIND[ev.kind] || ev.kind || '—';
      var outcome = ev.outcome || '—';
      var cls = outcome === 'ok' || outcome === 'succeeded' ? 'b-green' : (outcome === 'failed' ? 'b-red' : (outcome === 'partial' ? 'b-orange' : 'b-gray'));
      var opID = ev.operation_id || '';
      var opCell = opID ? '<button type="button" class="gpu-audit-op mono" data-gpu-op-detail="' + esc(opID) + '" title="' + esc(opID) + '">' + esc(opID.slice(-10)) + '</button>' : '—';
      return '<tr class="gpu-row">' +
        '<td data-label="时间"><div class="gpu-v">' + esc(fmtStamp(ev.ts)) + '</div></td>' +
        '<td data-label="操作者"><div class="gpu-v">' + esc(ev.actor || '—') + '</div></td>' +
        '<td data-label="事件"><div class="gpu-v">' + esc(kind) + '</div></td>' +
        '<td data-label="站点 / 网关"><div class="gpu-v">' + esc(ev.site_id || '—') + (ev.agent_id ? '<div class="gpu-muted-note mono">' + esc(ev.agent_id) + '</div>' : '') + '</div></td>' +
        '<td data-label="任务"><div class="gpu-v">' + opCell + '</div></td>' +
        '<td data-label="结果 / 摘要"><div class="gpu-v"><span class="badge ' + cls + '">' + esc(outcome) + '</span> ' + esc(ev.message || '') + '</div></td>' +
        '</tr>';
    }).join('');
    if (!rows) {
      rows = '<tr class="gpu-row"><td colspan="6"><div class="gpu-empty">暂无 GPU 操作审计记录。审计仅保存纳管、任务、设置与结果事件；不保存接入码明文、私钥、令牌、矿池密码或钱包。</div></td></tr>';
    }
    return '<div class="card gpu-panel">' +
      '<div class="gpu-panel-top"><div><b style="font-size:13px">GPU 操作审计（脱敏）</b><div class="gpu-muted-note">最近 100 条；点击任务编号可查看任务详情与逐目标结果。</div></div></div>' +
      '<div class="gpu-table-wrap gpu-cardify"><table class="gpu-table" style="min-width:900px"><thead><tr>' +
      '<th>时间</th><th>操作者</th><th>事件</th><th>站点 / 网关</th><th>任务</th><th>结果 / 摘要</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>' +
      '</div>';
  }

  function render() {
    var el = root();
    if (!el) return;
    updateHeader();
    if (!state.overview) {
      if (state.loadError) {
        el.innerHTML = '<div class="card gpu-panel"><div class="gpu-empty">加载 GPU 数据失败：' + esc(state.loadError) + '<div style="margin-top:10px"><button type="button" class="btn-sm" data-gpu-retry="1">重试</button></div></div></div>';
      } else {
        el.innerHTML = '<p class="stat-label" style="padding:18px 4px">正在加载 GPU 主机数据…</p>';
      }
      return;
    }
    if (state.sub === 'ops') el.innerHTML = opsPanelHtml();
    else if (state.sub === 'gateways') el.innerHTML = gatewaysPanelHtml();
    else if (state.sub === 'audit') el.innerHTML = auditPanelHtml();
    else el.innerHTML = hostsPanelHtml();
    if (state.sub === 'hosts') syncHostCheckAllState();
  }

  // ========== Modals / dialogs ==========

  function modalEls() {
    return ['gpuEnrollModal', 'gpuSettingsModal', 'gpuOpDetail'].map($).filter(Boolean);
  }

  function isModalOpen() {
    var hostDlg = $('gpuHostDialog');
    var conf = $('gpuConfirmDialog');
    if ((hostDlg && hostDlg.open) || (conf && conf.open)) return true;
    return modalEls().some(function (m) { return !m.classList.contains('hidden'); });
  }

  function isEditingRoot() {
    var ae = document.activeElement;
    var el = root();
    if (!ae || !el || !el.contains(ae)) return false;
    return /^(INPUT|SELECT|TEXTAREA)$/.test(ae.tagName);
  }

  // ========== Host workbench ==========

  function currentWorkbenchHost() {
    for (var i = 0; i < state.hosts.length; i++) if (hostKey(state.hosts[i]) === state.workbenchHostKey) return state.hosts[i];
    return null;
  }

  function selectedWorkbenchDevices(h) {
    var out = [];
    (h.gpus || []).forEach(function (d) {
      if (state.selectedDevices[d.device_id]) out.push(d);
    });
    return out;
  }

  function tuneControlsDisabled(h, d) {
    var hostTune = !!capsOf(h).tuning;
    var caps = (d && d.tuning_caps) || {};
    var writable = hostWritable(h);
    return {
      hostTune: hostTune,
      writable: writable,
      power: !!(writable && hostTune && caps.power_limit && caps.power_limit.supported),
      fan: !!(writable && hostTune && caps.fan && caps.fan.supported),
      core: !!(writable && hostTune && caps.core_clock_offset && caps.core_clock_offset.supported),
      mem: !!(writable && hostTune && caps.mem_clock_offset && caps.mem_clock_offset.supported),
      profile: !!(writable && hostTune),
      reset: !!(writable && hostTune && caps.reset)
    };
  }

  function gpuDeviceCardHtml(h, d) {
    var allow = tuneControlsDisabled(h, d);
    var caps = d.tuning_caps || {};
    var tc = tempClass(d.temp_c);
    var did = d.device_id || '';
    var selected = !!state.selectedDevices[did];
    var pctVal = null;
    if (d.power_w != null && d.power_limit_w != null && Number(d.power_limit_w) > 0) {
      pctVal = Math.max(0, Math.min(100, Math.round(Number(d.power_w) * 100 / Number(d.power_limit_w))));
    }
    var statBits = [];
    if (d.power_w != null) statBits.push('<span>功耗 <b>' + esc(Math.round(Number(d.power_w))) + ' W</b>' + (d.power_limit_w != null ? ' / 上限 ' + esc(Math.round(Number(d.power_limit_w))) + ' W' : '') + '</span>');
    if (d.fan_pct != null) statBits.push('<span>风扇 <b>' + esc(Math.round(Number(d.fan_pct))) + '%</b></span>');
    if (d.util_pct != null) statBits.push('<span>利用率 <b>' + esc(Math.round(Number(d.util_pct))) + '%</b></span>');
    if (d.core_clock_mhz != null) statBits.push('<span>核心 <b>' + esc(Math.round(Number(d.core_clock_mhz))) + ' MHz</b></span>');
    if (d.mem_clock_mhz != null) statBits.push('<span>显存 <b>' + esc(Math.round(Number(d.mem_clock_mhz))) + ' MHz</b></span>');
    var rows = [];
    if (caps.power_limit && caps.power_limit.supported) {
      var pl = caps.power_limit;
      var step = Number(pl.step) > 0 ? Number(pl.step) : 5;
      var cur = d.power_limit_w != null ? Number(d.power_limit_w) : Number(pl.max);
      if (!isFinite(cur)) cur = Number(pl.max);
      cur = Math.max(Number(pl.min), Math.min(Number(pl.max), cur));
      var pDisabled = allow.power ? '' : ' disabled title="' + esc(!allow.writable ? hostBlockedReason(h) : (!allow.hostTune ? '主机未开启 GPU 调参能力' : '该显卡不支持功耗墙调节')) + '"';
      rows.push('<div class="gpu-tune-row"><span class="gpu-tune-label">功耗墙</span>' +
        '<input type="range" min="' + esc(pl.min) + '" max="' + esc(pl.max) + '" step="' + esc(step) + '" value="' + esc(cur) + '" data-gpu-power-range="' + esc(did) + '"' + pDisabled + ' aria-label="功耗墙滑块" />' +
        '<input type="number" min="' + esc(pl.min) + '" max="' + esc(pl.max) + '" step="' + esc(step) + '" value="' + esc(cur) + '" data-gpu-power-num="' + esc(did) + '"' + pDisabled + ' aria-label="功耗墙数值" /> <span>W</span>' +
        '<button type="button" class="btn-sm" data-gpu-wb-op="tune_power_limit" data-device="' + esc(did) + '"' + pDisabled + '>应用功耗墙</button>' +
        '<span class="gpu-tune-note">允许 ' + esc(pl.min) + '–' + esc(pl.max) + ' W</span></div>');
    } else {
      rows.push('<div class="gpu-tune-row"><span class="gpu-unsupported">当前驱动/工具不支持功耗墙调节</span></div>');
    }
    if (caps.fan && caps.fan.supported) {
      var fr = caps.fan;
      var fmin = Math.max(20, Number(fr.min || 20));
      var fmax = Math.min(100, Number(fr.max || 100));
      var fDisabled = allow.fan ? '' : ' disabled title="' + esc(!allow.writable ? hostBlockedReason(h) : (!allow.hostTune ? '主机未开启 GPU 调参能力' : '该显卡不支持风扇调节')) + '"';
      rows.push('<div class="gpu-tune-row"><span class="gpu-tune-label">风扇</span>' +
        '<select data-gpu-fan-mode="' + esc(did) + '"' + fDisabled + ' aria-label="风扇模式"><option value="auto">自动</option><option value="manual">手动</option></select>' +
        '<input type="number" min="' + esc(fmin) + '" max="' + esc(fmax) + '" placeholder="%" data-gpu-fan="' + esc(did) + '"' + fDisabled + ' aria-label="风扇百分比" />' +
        '<button type="button" class="btn-sm" data-gpu-wb-op="tune_fan" data-device="' + esc(did) + '"' + fDisabled + '>应用风扇</button>' +
        '<span class="gpu-tune-note">允许 ' + esc(fmin) + '–' + esc(fmax) + ' %</span></div>');
    } else {
      rows.push('<div class="gpu-tune-row"><span class="gpu-unsupported">当前驱动/工具不支持风扇调节</span></div>');
    }
    if ((caps.core_clock_offset && caps.core_clock_offset.supported) || (caps.mem_clock_offset && caps.mem_clock_offset.supported)) {
      var cDisabled = allow.core ? '' : ' disabled title="' + esc(!allow.writable ? hostBlockedReason(h) : (!allow.hostTune ? '主机未开启 GPU 调参能力' : '该显卡不支持核心频率偏移')) + '"';
      var mDisabled = allow.mem ? '' : ' disabled title="' + esc(!allow.writable ? hostBlockedReason(h) : (!allow.hostTune ? '主机未开启 GPU 调参能力' : '该显卡不支持显存频率偏移')) + '"';
      var clockDisabled = (allow.core || allow.mem) ? '' : ' disabled';
      var row = '<div class="gpu-tune-row"><span class="gpu-tune-label">频率偏移</span>';
      if (caps.core_clock_offset && caps.core_clock_offset.supported) {
        row += '<input type="number" min="' + esc(caps.core_clock_offset.min) + '" max="' + esc(caps.core_clock_offset.max) + '" placeholder="核心 MHz" data-gpu-core-offset="' + esc(did) + '"' + cDisabled + ' aria-label="核心频率偏移" />';
      }
      if (caps.mem_clock_offset && caps.mem_clock_offset.supported) {
        row += '<input type="number" min="' + esc(caps.mem_clock_offset.min) + '" max="' + esc(caps.mem_clock_offset.max) + '" placeholder="显存 MHz" data-gpu-mem-offset="' + esc(did) + '"' + mDisabled + ' aria-label="显存频率偏移" />';
      }
      row += '<button type="button" class="btn-sm" data-gpu-wb-op="tune_clocks" data-device="' + esc(did) + '"' + clockDisabled + '>应用偏移</button>' +
        '<span class="gpu-tune-note">核心 ' + esc(caps.core_clock_offset && caps.core_clock_offset.supported ? caps.core_clock_offset.min + '–' + caps.core_clock_offset.max : '不支持') + ' · 显存 ' + esc(caps.mem_clock_offset && caps.mem_clock_offset.supported ? caps.mem_clock_offset.min + '–' + caps.mem_clock_offset.max : '不支持') + '</span></div>';
      rows.push(row);
    } else {
      rows.push('<div class="gpu-tune-row"><span class="gpu-unsupported">当前驱动/工具不支持频率偏移调节</span></div>');
    }
    var profileDisabled = allow.profile ? '' : ' disabled title="' + esc(!allow.writable ? hostBlockedReason(h) : (!allow.hostTune ? '主机未开启 GPU 调参能力' : '当前不可调参')) + '"';
    var presetOpts = devicePresetOptionsHtml(d);
    var presetSel = presetOpts ? '<select data-gpu-preset-fill="' + esc(did) + '"' + profileDisabled + ' aria-label="套用型号预设">' + presetOpts + '</select>' : '';
    rows.push('<div class="gpu-profile-box gpu-dev-profile" data-gpu-profile-wrap="1">' +
      '<div class="gpu-profile-head"><span class="gpu-tune-label">一行调参</span>' + presetSel + '</div>' +
      '<div class="gpu-profile-input-row">' +
        '<input type="text" data-gpu-profile-input="' + esc(did) + '" placeholder="--pl 150 --cclk 1470 --mclk 5001" aria-label="一行调参参数"' + profileDisabled + ' />' +
        '<button type="button" class="btn-sm" data-gpu-profile-extract="' + esc(did) + '"' + profileDisabled + '>仅提取当前驱动支持项</button>' +
        '<button type="button" class="btn-sm btn-primary" data-gpu-wb-op="tune_profile" data-device="' + esc(did) + '"' + profileDisabled + '>应用一行参数</button>' +
      '</div>' +
      '<div class="gpu-profile-preview" data-gpu-profile-preview="' + esc(did) + '">' + profilePreviewHtml('', [d]) + '</div>' +
      '</div>');
    if (caps.reset) {
      var rDisabled = allow.reset ? '' : ' disabled title="' + esc(!allow.writable ? hostBlockedReason(h) : (!allow.hostTune ? '主机未开启 GPU 调参能力' : '不可用')) + '"';
      rows.push('<div class="gpu-tune-row"><span class="gpu-tune-label">基线</span><button type="button" class="btn-sm" data-gpu-wb-op="tune_reset" data-device="' + esc(did) + '"' + rDisabled + '>恢复默认基线</button><span class="gpu-tune-note">恢复该显卡原始功耗/风扇/频率设置</span></div>');
    }
    return '<div class="gpu-dev-card" data-gpu-device="' + esc(did) + '">' +
      '<div class="gpu-dev-head"><div><div class="gpu-dev-name"><input type="checkbox" data-gpu-dev-check="' + esc(did) + '"' + (selected ? ' checked' : '') + ' aria-label="选择显卡 ' + esc(d.model || did) + '" /><span>' + esc(d.model || did) + '</span><span class="gpu-temp-pill ' + tc + '">' + esc(tempText(d.temp_c)) + '</span></div>' +
      '<div class="gpu-dev-sub">' + esc(did) + (d.vendor ? ' · ' + esc(d.vendor) : '') + (d.vram_mb ? ' · ' + esc(fmtMem(d.vram_mb)) : '') + (d.driver_version ? ' · 驱动 ' + esc(d.driver_version) : '') + '</div></div></div>' +
      '<div class="gpu-dev-stats">' + (statBits.length ? statBits.join('') : '<span class="gpu-muted-note">暂无遥测数据</span>') + '</div>' +
      (pctVal !== null ? '<div class="gpu-dev-bar" title="当前功耗 / 功耗上限"><i style="width:' + pctVal + '%;background:' + (pctVal >= 95 ? 'var(--amber)' : 'var(--blue)') + '"></i></div>' : '') +
      '<div class="gpu-tune-grid">' + rows.join('') + '</div>' +
      '</div>';
  }

  function minerCardHtml(h, m) {
    var writable = hostWritable(h);
    var caps = capsOf(h);
    var block = writable ? '' : hostBlockedReason(h);
    var minerOpsDisabled = (!writable || !caps.miner_control) ? ' disabled title="' + esc(block || '主机未开启矿工进程控制能力') + '"' : '';
    var tplDisabled = (!writable || !caps.template_apply) ? ' disabled title="' + esc(block || '主机未开启模板切换能力') + '"' : '';
    var templates = templatesForHost(h).filter(function (t) { return t.miner_kind === m.kind; });
    var tplOpts = templates.length ? templates.map(function (t) {
      return '<option value="' + esc(t.template_id) + '"' + (m.active_template_id === t.template_id ? ' selected' : '') + '>' + esc(templateLabel(t)) + '</option>';
    }).join('') : '<option value="">该网关暂无匹配模板</option>';
    var shareTxt = '';
    if (m.accepted_shares != null || m.rejected_shares != null) {
      var acc = Number(m.accepted_shares || 0), rej = Number(m.rejected_shares || 0);
      var rejRate = (acc + rej) > 0 ? Math.round(rej * 100 / (acc + rej)) : 0;
      shareTxt = '份额 <b>' + esc(acc) + ' / ' + esc(rej) + '</b>' + ((acc + rej) > 0 ? '（拒绝 ' + rejRate + '%）' : '');
    }
    var poolTxt = '—';
    if (m.pool_summary) {
      var ps = m.pool_summary;
      poolTxt = (ps.pool_host_masked || '已脱敏') + ' · ' + (Number(ps.pool_count) || 0) + ' 个矿池' + (ps.active_pool_index ? ' · 当前 #' + (Number(ps.active_pool_index) + 1) : '');
    }
    var metaBits = [];
    if (m.pid) metaBits.push('PID ' + esc(m.pid));
    if (m.algorithm) metaBits.push('算法 ' + esc(m.algorithm));
    metaBits.push('矿池 ' + esc(poolTxt));
    if (m.active_template_name || m.active_template_id) metaBits.push('当前模板 ' + esc(m.active_template_name || m.active_template_id));
    metaBits.push('<span class="' + (m.api_ok ? '' : 'gpu-err-text') + '">API ' + (m.api_ok ? '正常' : '异常') + '</span>');
    if (m.last_error_code) metaBits.push('<span class="gpu-err-text">错误 ' + esc(m.last_error_code) + '</span>');
    var tplDisabledAttr = (tplDisabled || !templates.length) ? ' disabled title="' + esc(block || (!templates.length ? '该网关暂无匹配模板' : '主机未开启模板切换能力')) + '"' : '';
    return '<div class="gpu-miner-card" data-gpu-miner="' + esc(m.miner_id || '') + '">' +
      '<div class="gpu-miner-head"><div class="gpu-miner-name"><span>' + esc(m.name || m.miner_id || '矿工实例') + '</span><span class="gpu-kind-pill">' + esc(KIND_LABEL[m.kind] || m.kind || '—') + '</span><span class="badge ' + (m.running ? 'b-green' : 'b-gray') + '">' + esc(minerRunningText(m)) + '</span>' + (m.uptime_sec ? '<span class="gpu-muted-note">运行 ' + esc(fmtDur(m.uptime_sec)) + '</span>' : '') + '</div>' +
      '<div class="gpu-row-actions"><button type="button" class="btn-sm" data-gpu-wb-op="miner_start" data-miner="' + esc(m.miner_id || '') + '"' + minerOpsDisabled + '>启动</button><button type="button" class="btn-sm" data-gpu-wb-op="miner_stop" data-miner="' + esc(m.miner_id || '') + '"' + minerOpsDisabled + '>停止</button><button type="button" class="btn-sm" data-gpu-wb-op="miner_restart" data-miner="' + esc(m.miner_id || '') + '"' + minerOpsDisabled + '>重启</button></div></div>' +
      '<div class="gpu-miner-stats"><span>算力 <b>' + esc(fmtHashHs(m.hashrate_hs)) + '</b></span>' + (shareTxt ? '<span>' + shareTxt + '</span>' : '') + '<span>矿工 ID <b>' + esc(m.miner_id || '—') + '</b></span></div>' +
      '<div class="gpu-miner-meta">' + metaBits.join('<span>·</span>') + '</div>' +
      '<div class="gpu-miner-tpl"><select data-gpu-wb-tpl="' + esc(m.miner_id || '') + '"' + tplDisabledAttr + ' aria-label="选择模板">' + tplOpts + '</select><button type="button" class="btn-sm" data-gpu-wb-op="apply_template" data-miner="' + esc(m.miner_id || '') + '"' + tplDisabledAttr + '>切换模板</button></div>' +
      '</div>';
  }

  function workbenchHtml(h) {
    var st = hostStatusMeta(h);
    var writable = hostWritable(h);
    var caps = capsOf(h);
    var templates = templatesForHost(h);
    var gpus = h.gpus || [];
    var miners = h.miners || [];
    var banner = '<div class="gpu-wb-banner"><span class="badge ' + st.cls + '">' + esc(st.label) + '</span>' +
      '<span title="' + esc((h.site_name || '未命名站点') + ' · ' + (h.agent_name || h.agent_id || '—')) + '">' + esc(h.site_name || '未命名站点') + ' · ' + esc(shortAgentLabel(h.agent_name) || h.agent_name || h.agent_id || '—') + '</span>' +
      '<span class="mono">' + esc(h.lan_ip || '—') + '</span>' +
      '<span>' + esc(h.os_version || '未知系统') + '</span>' +
      '<span>Agent ' + esc(h.agent_version || '—') + '</span>' +
      '<span>上报 ' + esc(fmtStamp(h.reported_at_ts)) + '</span>' +
      '<span class="gpu-caps">' + capsPillsHtml(h) + '</span>' +
      (writable ? '' : '<span class="gpu-err-text">当前不可写：' + esc(st.label) + '</span>') + '</div>';
    var gates = '<div class="gpu-wb-banner">' + gatesHtml((state.overview && state.overview.settings) || {}) + '<span class="gpu-muted-note">写操作需通过服务端预检并由管理员在确认框中勾选风险。</span></div>';
    var minerList = miners.length ? miners.map(function (m) { return minerCardHtml(h, m); }).join('') : '<div class="gpu-empty">该主机未上报矿工实例。请在 GPU Agent 配置中启用 XMRig/SRBMiner 并等待同步。</div>';
    var tuningOn = !!caps.tuning;
    var batchDisabled = (!writable || !tuningOn) ? ' disabled title="' + esc(!writable ? hostBlockedReason(h) : '主机未开启 GPU 调参能力') + '"' : '';
    var presetInfo = presetStore();
    var batchProfileBox = '<div class="gpu-profile-box" data-gpu-profile-wrap="1">' +
      '<div class="gpu-batch-line"><b style="font-size:11px">一行参数调参</b><span class="gpu-muted-note">支持 lolMiner / Rigel / key=value 写法（如 --pl 150 --cclk 1470 --mclk 5001 或 pl=150 cclk=1470 mclk=5001 fan=auto）；应用前实时解析并标出当前驱动支持项。</span></div>' +
      '<div class="gpu-profile-preset-row"><label>hashrate.no 预设</label>' + batchPresetFiltersHtml(h) + '</div>' +
      (presetInfo && presetInfo.source_note ? '<div class="gpu-profile-support">' + esc(presetInfo.source_note) + '</div>' : '') +
      '<div class="gpu-profile-input-row">' +
        '<input id="gpuBatchProfile" type="text" placeholder="--pl 150 --cclk 1470 --mclk 5001 --coff 150 --moff 1500 --fan 70" aria-label="批量一行参数调参"' + batchDisabled + ' />' +
        '<button type="button" class="btn-sm" data-gpu-profile-extract="batch"' + batchDisabled + '>仅提取当前驱动支持项</button>' +
        '<button type="button" class="btn-sm btn-primary" data-gpu-batch-run="tune_profile"' + batchDisabled + '>应用一行参数</button>' +
      '</div>' +
      '<div class="gpu-profile-preview" id="gpuBatchProfilePreview" data-gpu-profile-preview="batch">' + profilePreviewHtml('', []) + '</div>' +
      '</div>';
    var batchBox = '<div class="gpu-batch-box">' +
      '<div class="gpu-batch-line"><b style="font-size:11px">批量调参</b><span class="gpu-muted-note">已选 <b id="gpuBatchSelectedCount">0</b> 张显卡；将按每张显卡能力预检，超出范围会被服务端阻止。</span></div>' +
      batchProfileBox +
      '<div class="gpu-batch-line"><label>功耗墙 W</label><input id="gpuBatchPower" type="number" min="50" max="1200" placeholder="如 200"' + batchDisabled + '/><button type="button" class="btn-sm" data-gpu-batch-run="tune_power_limit"' + batchDisabled + '>应用功耗墙</button>' +
      '<label style="margin-left:4px">风扇</label><select id="gpuBatchFanMode"' + batchDisabled + '><option value="auto">自动</option><option value="manual">手动</option></select><input id="gpuBatchFan" type="number" min="20" max="100" placeholder="%"' + batchDisabled + '/><button type="button" class="btn-sm" data-gpu-batch-run="tune_fan"' + batchDisabled + '>应用风扇</button></div>' +
      '<div class="gpu-batch-line"><label>核心偏移 MHz</label><input id="gpuBatchCore" type="number" placeholder="如 +50"' + batchDisabled + '/><label>显存偏移 MHz</label><input id="gpuBatchMem" type="number" placeholder="如 +200"' + batchDisabled + '/><button type="button" class="btn-sm" data-gpu-batch-run="tune_clocks"' + batchDisabled + '>应用频率</button><button type="button" class="btn-sm" data-gpu-batch-run="tune_reset"' + batchDisabled + '>恢复基线</button></div>' +
      (tuningOn ? '' : '<div class="gpu-unsupported">主机未开启 GPU 调参能力（需站点网关与 GPU Agent 本地同时开启）。</div>') +
      '</div>';
    var gpuList = gpus.length ? gpus.map(function (d) { return gpuDeviceCardHtml(h, d); }).join('') : '<div class="gpu-empty">该主机未识别到 NVIDIA/AMD GPU 设备。</div>';
    var rebootDisabled = (!writable || !caps.host_reboot) ? ' disabled title="' + esc(!writable ? hostBlockedReason(h) : '主机未开启主机重启能力') + '"' : '';
    var foot = '<div class="gpu-wb-foot">' +
      '<div class="gpu-reboot-box"><span>重启 Windows 主机</span><label class="gpu-muted-note">延迟</label><input id="gpuRebootDelay" type="number" min="0" max="60" value="0" aria-label="重启延迟秒数" /><span class="gpu-muted-note">秒（0–60）</span><button type="button" class="btn-sm btn-danger" data-gpu-wb-op="host_reboot"' + rebootDisabled + '>重启 GPU 主机</button></div>' +
      '<span class="gpu-muted-note">主机重启、调参、切换模板属高风险操作，需要服务端总开关/调参/主机重启门禁与风险确认，并受维护窗口约束。</span>' +
      '</div>';
    return banner + gates +
      '<div class="gpu-wb-grid">' +
        '<section class="gpu-wb-col"><div class="gpu-wb-col-head"><h4>矿工实例（' + miners.length + '）</h4><span class="gpu-muted-note">模板摘要来自网关同步；密码/钱包仅在本机</span></div>' + minerList + '</section>' +
        '<section class="gpu-wb-col"><div class="gpu-wb-col-head"><h4>显卡遥测与调参（' + gpus.length + '）</h4><label class="gpu-check-label" style="display:inline-flex;align-items:center;gap:5px;font-size:11px;cursor:pointer"><input type="checkbox" id="gpuDevSelectAll" style="width:15px;height:15px;margin:0;accent-color:var(--blue)" /> 全选显卡</label></div>' +
        batchBox + '<div class="gpu-wb-gpu-list" style="display:flex;flex-direction:column;gap:8px">' + gpuList + '</div></section>' +
      '</div>' + foot;
  }

  function syncWorkbenchSelectionUi() {
    var h = currentWorkbenchHost();
    if (!h) return;
    var gpus = h.gpus || [];
    var selectedCount = 0;
    gpus.forEach(function (d) { if (state.selectedDevices[d.device_id]) selectedCount++; });
    setText('gpuBatchSelectedCount', selectedCount);
    var all = gpus.length > 0 && selectedCount === gpus.length;
    var some = selectedCount > 0 && !all;
    var selAll = $('gpuDevSelectAll');
    if (selAll) { selAll.checked = all; selAll.indeterminate = some; selAll.disabled = gpus.length === 0; }
    var dlg = $('gpuHostDialog');
    if (dlg) {
      dlg.querySelectorAll('[data-gpu-dev-check]').forEach(function (cb) {
        cb.checked = !!state.selectedDevices[cb.getAttribute('data-gpu-dev-check')];
      });
    }
    var batchProfile = $('gpuBatchProfile');
    if (batchProfile) updateProfilePreviewFor(batchProfile);
  }

  function openWorkbench(key, focus) {
    var h = state.hosts.filter(function (x) { return hostKey(x) === key; })[0];
    if (!h) return toastMsg('GPU 主机不存在或已被移除', true);
    state.workbenchHostKey = key;
    state.selectedDevices = {};
    var dlg = $('gpuHostDialog');
    if (!dlg) return;
    setText('gpuHostDialogTitle', hostDisplayName(h) + ' · 工作台');
    setText('gpuHostDialogMeta', [h.site_name || '未命名站点', shortAgentLabel(h.agent_name) || h.agent_name || h.agent_id || '', h.lan_ip || h.hostname || '', '最近上报 ' + fmtStamp(h.reported_at_ts)].join(' · '));
    $('gpuHostDialogBody').innerHTML = workbenchHtml(h);
    if (!dlg.open) dlg.showModal();
    syncWorkbenchSelectionUi();
    if (focus) {
      setTimeout(function () {
        var target = focus === 'tune' ? dlg.querySelector('.gpu-batch-box') : dlg.querySelector('.gpu-wb-miners,.gpu-wb-col');
        if (target && target.scrollIntoView) { try { target.scrollIntoView({ block: 'nearest' }); } catch (e) {} }
      }, 60);
    }
  }

  function closeWorkbench() {
    var dlg = $('gpuHostDialog');
    if (dlg && dlg.open) dlg.close();
    state.workbenchHostKey = '';
    state.selectedDevices = {};
  }

  function onHostDialogClosed() {
    var dlg = $('gpuHostDialog');
    // 忽略上一次关闭排队触发的 close 事件（此时对话框已重新打开）。
    if (dlg && dlg.open) return;
    state.workbenchHostKey = '';
    state.selectedDevices = {};
    if (!isModalOpen()) render();
  }

  function parseInputInt(el) {
    if (!el) return null;
    var raw = String(el.value == null ? '' : el.value).trim();
    if (raw === '') return null;
    var n = parseInt(raw, 10);
    return isFinite(n) ? n : NaN;
  }

  function handleWbAction(btn) {
    var h = currentWorkbenchHost();
    if (!h) return;
    if (!hostWritable(h)) return toastMsg(hostBlockedReason(h), true);
    var op = btn.getAttribute('data-gpu-wb-op');
    var req = null;
    if (op === 'miner_start' || op === 'miner_stop' || op === 'miner_restart') {
      var minerID = btn.getAttribute('data-miner') || '';
      if (!minerID) return toastMsg('缺少矿工实例 ID', true);
      req = { agent_id: h.agent_id, action: op, targets: [{ host_id: h.host_id, miner_id: minerID }], params: {} };
    } else if (op === 'apply_template') {
      var card = btn.closest('.gpu-miner-card');
      var mid = btn.getAttribute('data-miner') || '';
      var sel = card ? card.querySelector('[data-gpu-wb-tpl]') : null;
      if (!sel || !sel.value) return toastMsg('该矿工实例没有可用模板', true);
      req = { agent_id: h.agent_id, action: op, targets: [{ host_id: h.host_id, miner_id: mid }], params: { template_id: sel.value } };
    } else if (op === 'tune_power_limit' || op === 'tune_fan' || op === 'tune_clocks' || op === 'tune_profile' || op === 'tune_reset') {
      var dcard = btn.closest('.gpu-dev-card');
      var did = btn.getAttribute('data-device') || '';
      if (!did) return toastMsg('缺少显卡设备 ID', true);
      var params = {};
      if (op === 'tune_power_limit') {
        var watts = parseInputInt(dcard ? dcard.querySelector('[data-gpu-power-num]') : null);
        if (watts === null || isNaN(watts)) return toastMsg('请输入有效功耗墙（W）', true);
        params = { watts: watts };
      } else if (op === 'tune_fan') {
        var mode = dcard && dcard.querySelector('[data-gpu-fan-mode]') ? dcard.querySelector('[data-gpu-fan-mode]').value : 'auto';
        if (mode === 'manual') {
          var pct = parseInputInt(dcard ? dcard.querySelector('[data-gpu-fan]') : null);
          if (pct === null || isNaN(pct)) return toastMsg('手动风扇模式需要填写风扇百分比', true);
          params = { fan_mode: 'manual', fan_percent: pct };
        } else {
          params = { fan_mode: 'auto' };
        }
      } else if (op === 'tune_clocks') {
        var core = parseInputInt(dcard ? dcard.querySelector('[data-gpu-core-offset]') : null);
        var mem = parseInputInt(dcard ? dcard.querySelector('[data-gpu-mem-offset]') : null);
        if (core !== null && isNaN(core)) return toastMsg('核心频率偏移必须是整数', true);
        if (mem !== null && isNaN(mem)) return toastMsg('显存频率偏移必须是整数', true);
        if (core === null && mem === null) return toastMsg('请至少填写核心或显存频率偏移之一', true);
        if (core !== null) params.core_offset_mhz = core;
        if (mem !== null) params.mem_offset_mhz = mem;
      } else if (op === 'tune_profile') {
        var pInput = dcard ? dcard.querySelector('[data-gpu-profile-input]') : null;
        var chk = validateTuneProfileForDevices(pInput ? pInput.value : '', (h.gpus || []).filter(function (x) { return x.device_id === did; }), false);
        if (chk.error) return toastMsg(chk.error, true);
        params = chk.params;
      }
      req = { agent_id: h.agent_id, action: op, targets: [{ host_id: h.host_id, device_id: did }], params: params };
    } else if (op === 'host_reboot') {
      var delayEl = $('gpuRebootDelay');
      var delay = parseInputInt(delayEl);
      if (delay === null) delay = 0;
      if (isNaN(delay) || delay < 0 || delay > 60) return toastMsg('重启延迟必须是 0–60 秒的整数', true);
      req = { agent_id: h.agent_id, action: op, targets: [{ host_id: h.host_id }], params: { delay_sec: delay } };
    }
    if (req) openConfirmDialog(req, { fromHostDialog: true });
  }

  function quickMinerAction(key) {
    var h = state.hosts.filter(function (x) { return hostKey(x) === key; })[0];
    if (!h) return;
    if (!hostWritable(h)) return toastMsg(hostBlockedReason(h), true);
    var miners = h.miners || [];
    if (!miners.length) return toastMsg('该主机没有矿工实例', true);
    var running = miners.filter(function (m) { return m.running; });
    var action = running.length ? 'miner_restart' : 'miner_start';
    var chosen = running.length ? running : miners;
    openConfirmDialog({
      agent_id: h.agent_id,
      action: action,
      targets: chosen.map(function (m) { return { host_id: h.host_id, miner_id: m.miner_id }; }),
      params: {}
    }, { fromHostDialog: false });
  }

  function quickHostAction(key, action) {
    var h = state.hosts.filter(function (x) { return hostKey(x) === key; })[0];
    if (!h) return;
    if (!hostWritable(h)) return toastMsg(hostBlockedReason(h), true);
    var caps = capsOf(h);
    if (action === 'miner_start' || action === 'miner_restart') {
      if (!caps.miner_control) return toastMsg('主机未开启矿工进程控制能力', true);
      var miners = h.miners || [];
      if (!miners.length) return toastMsg('该主机没有矿工实例', true);
      openConfirmDialog({
        agent_id: h.agent_id,
        action: action,
        targets: miners.map(function (m) { return { host_id: h.host_id, miner_id: m.miner_id }; }),
        params: {}
      }, { fromHostDialog: false });
      return;
    }
    if (action === 'host_reboot') {
      if (!caps.host_reboot) return toastMsg('主机未开启主机重启能力（需网关与 GPU Agent 本地同时开启）', true);
      openConfirmDialog({
        agent_id: h.agent_id,
        action: 'host_reboot',
        targets: [{ host_id: h.host_id }],
        params: { delay_sec: 0 }
      }, { fromHostDialog: false });
      return;
    }
    toastMsg('不支持的快捷动作', true);
  }

  function handleBatchTune(btn) {
    var h = currentWorkbenchHost();
    if (!h) return;
    if (!hostWritable(h)) return toastMsg(hostBlockedReason(h), true);
    var selected = selectedWorkbenchDevices(h);
    if (!selected.length) return toastMsg('请先勾选要调参的显卡', true);
    var op = btn.getAttribute('data-gpu-batch-run');
    var targets = selected.map(function (d) { return { host_id: h.host_id, device_id: d.device_id }; });
    var params = {};
    if (op === 'tune_power_limit') {
      var watts = parseInputInt($('gpuBatchPower'));
      if (watts === null || isNaN(watts)) return toastMsg('请输入有效功耗墙（W）', true);
      params = { watts: watts };
    } else if (op === 'tune_fan') {
      var mode = $('gpuBatchFanMode') ? $('gpuBatchFanMode').value : 'auto';
      if (mode === 'manual') {
        var pct = parseInputInt($('gpuBatchFan'));
        if (pct === null || isNaN(pct)) return toastMsg('手动风扇模式需要填写风扇百分比', true);
        params = { fan_mode: 'manual', fan_percent: pct };
      } else {
        params = { fan_mode: 'auto' };
      }
    } else if (op === 'tune_clocks') {
      var core = parseInputInt($('gpuBatchCore'));
      var mem = parseInputInt($('gpuBatchMem'));
      if (core !== null && isNaN(core)) return toastMsg('核心频率偏移必须是整数', true);
      if (mem !== null && isNaN(mem)) return toastMsg('显存频率偏移必须是整数', true);
      if (core === null && mem === null) return toastMsg('请至少填写核心或显存频率偏移之一', true);
      if (core !== null) params.core_offset_mhz = core;
      if (mem !== null) params.mem_offset_mhz = mem;
    } else if (op === 'tune_profile') {
      var batchInput = $('gpuBatchProfile');
      var chk = validateTuneProfileForDevices(batchInput ? batchInput.value : '', selected, true);
      if (chk.error) return toastMsg(chk.error, true);
      params = chk.params;
    } else if (op !== 'tune_reset') {
      return;
    }
    openConfirmDialog({ agent_id: h.agent_id, action: op, targets: targets, params: params }, { fromHostDialog: true });
  }

  // ========== Confirm dialog (preflight) ==========

  function pfCell(label, valueHtml) {
    return '<div class="gpu-pf-cell"><span>' + esc(label) + '</span><b>' + valueHtml + '</b></div>';
  }

  function renderConfirmSummary() {
    var c = state.confirm;
    if (!c) return;
    var req = c.req;
    var targets = req.targets || [];
    var targetPreview = targets.slice(0, 4).map(function (t) { return labelForTarget(req.agent_id, t); }).join('；');
    if (targets.length > 4) targetPreview += ' 等 ' + targets.length + ' 个目标';
    var risk = '';
    if (c.preflight && c.preflight.risk) risk = c.preflight.risk;
    else if (req.action === 'refresh') risk = 'low';
    else if (req.action === 'miner_start' || req.action === 'miner_stop' || req.action === 'miner_restart') risk = 'medium';
    else risk = 'high';
    setText('gpuConfirmTitle', '确认 GPU 操作 · ' + actionLabel(req.action));
    setText('gpuConfirmSub', '网关：' + gatewayLabel(req.agent_id) + ' · 提交前先执行服务端预检；确认后任务进入队列，由站点 GPU 网关领取并回传结果。');
    var summary = $('gpuConfirmSummary');
    if (summary) {
      summary.innerHTML = '<div class="gpu-confirm-action">' + esc(actionLabel(req.action)) + ' <span class="gpu-risk-pill risk-' + esc(risk) + '">' + esc(riskLabel(risk)) + '</span></div>' +
        '<div class="gpu-confirm-line">网关：' + esc(gatewayLabel(req.agent_id)) + '</div>' +
        '<div class="gpu-confirm-line">参数：' + esc(describeParams(req.action, req.params)) + '</div>' +
        '<div class="gpu-confirm-line">目标（' + targets.length + '）：' + esc(targetPreview || '—') + '</div>';
    }
  }

  function renderConfirmPreflight() {
    var c = state.confirm;
    if (!c) return;
    var box = $('gpuConfirmPreflight');
    var submit = $('gpuConfirmSubmit');
    var ackWrap = $('gpuConfirmAckWrap');
    var ackEl = $('gpuConfirmAck');
    var errBox = $('gpuConfirmErr');
    if (!box || !submit) return;
    var pf = c.preflight;
    if (ackEl) { ackEl.checked = !!c.ack; ackEl.disabled = !!c.busy || !!c.loading; }
    if (ackWrap) ackWrap.classList.toggle('hidden', !(pf && pf.requires_risk_ack));
    if (errBox) {
      if (c.error) { errBox.textContent = c.error; errBox.classList.remove('hidden'); }
      else { errBox.textContent = ''; errBox.classList.add('hidden'); }
    }
    var ready = !c.loading && !c.busy && !!pf && !!pf.eligible && (!pf.requires_risk_ack || !!c.ack);
    submit.disabled = !ready;
    submit.textContent = c.busy ? '提交中…' : '确认提交';
    if (c.loading && !pf) {
      box.innerHTML = '<div class="gpu-pf-grid">' + pfCell('预检状态', '正在执行服务端预检…') + '</div>';
      return;
    }
    if (!pf) {
      box.innerHTML = '<div class="gpu-pf-grid">' + pfCell('预检状态', c.error ? '<span class="bad">预检失败</span>' : '等待预检结果…') + '</div>';
      return;
    }
    var targets = pf.targets && pf.targets.length ? pf.targets : (c.req.targets || []);
    var resultHtml = pf.eligible ? '<span class="ok">通过，可提交</span>' : '<span class="bad">已阻止</span>';
    var html = '<div class="gpu-pf-grid">' +
      pfCell('风险等级', '<span class="gpu-risk-pill risk-' + esc(pf.risk || 'low') + '">' + esc(riskLabel(pf.risk)) + '</span>') +
      pfCell('预检结果', resultHtml) +
      pfCell('目标数量 / 上限', esc(targets.length) + ' / ' + esc(pf.max_targets || 32)) +
      pfCell('维护窗口', pf.requires_maintenance ? (pf.maintenance_ok ? '需要 · 当前允许' : '需要 · 当前不允许') : '无需') +
      '</div>';
    if (!pf.eligible) {
      html += '<div class="gpu-pf-blocked">' + esc(pf.blocked_reason || '当前不满足执行条件') + (pf.blocked_error_code ? ' <span class="mono">[' + esc(pf.blocked_error_code) + ']</span>' : '') + '</div>';
    }
    if (targets.length) {
      html += '<div class="gpu-pf-targets">' + targets.map(function (t) {
        return '<span>· ' + esc(labelForTarget(c.req.agent_id, t)) + '</span>';
      }).join('') + '</div>';
    }
    box.innerHTML = html;
    if (c.loading) submit.disabled = true;
  }

  function runConfirmPreflight() {
    var c = state.confirm;
    if (!c) return;
    var seq = (c.seq || 0) + 1;
    c.seq = seq;
    c.loading = true;
    c.error = '';
    renderConfirmPreflight();
    apiCall('/api/gpu-control/operations/preflight', 'POST', {
      agent_id: c.req.agent_id,
      action: c.req.action,
      targets: c.req.targets || [],
      params: c.req.params || {},
      acknowledge_risk: !!c.ack
    }).then(function (d) {
      if (state.confirm !== c || c.seq !== seq) return;
      if (!d.ok) throw new Error(errText(d, '预检失败'));
      c.preflight = d.preflight || null;
      c.loading = false;
      c.error = '';
      renderConfirmSummary();
      renderConfirmPreflight();
    }).catch(function (e) {
      if (state.confirm !== c || c.seq !== seq) return;
      c.loading = false;
      c.preflight = null;
      c.error = (e && e.message) ? e.message : '预检失败';
      renderConfirmSummary();
      renderConfirmPreflight();
    });
  }

  function openConfirmDialog(req, opts) {
    opts = opts || {};
    req = req || {};
    if (!req.agent_id || !req.action) return toastMsg('缺少 GPU 任务参数', true);
    var fromHostDialog = !!opts.fromHostDialog && !!($('gpuHostDialog') && $('gpuHostDialog').open);
    state.confirm = {
      req: {
        agent_id: req.agent_id,
        action: req.action,
        targets: Array.isArray(req.targets) ? req.targets.slice() : [],
        params: req.params || {}
      },
      ack: false,
      preflight: null,
      loading: true,
      busy: false,
      error: '',
      seq: 0,
      fromHostDialog: fromHostDialog
    };
    var dlg = $('gpuConfirmDialog');
    if (!dlg) return;
    var ack = $('gpuConfirmAck');
    if (ack) ack.checked = false;
    var ackWrap = $('gpuConfirmAckWrap');
    if (ackWrap) ackWrap.classList.add('hidden');
    renderConfirmSummary();
    renderConfirmPreflight();
    if (!dlg.open) dlg.showModal();
    setTimeout(function () { var b = $('gpuConfirmCancel'); if (b && dlg.open) b.focus(); }, 30);
    runConfirmPreflight();
  }

  function closeConfirmDialog() {
    state.confirm = null;
    var dlg = $('gpuConfirmDialog');
    if (dlg && dlg.open) dlg.close();
  }

  function submitConfirm() {
    var c = state.confirm;
    if (!c || c.busy || !c.preflight || !c.preflight.eligible) return;
    if (c.preflight.requires_risk_ack && !c.ack) return;
    c.busy = true;
    c.error = '';
    renderConfirmPreflight();
    var body = {
      agent_id: c.req.agent_id,
      action: c.req.action,
      targets: c.req.targets || [],
      params: c.req.params || {},
      acknowledge_risk: !!c.ack,
      idempotency_key: newIdemKey()
    };
    var fromHost = !!c.fromHostDialog;
    var act = c.req.action;
    apiCall('/api/gpu-control/operations', 'POST', body).then(function (d) {
      if (!d.ok) throw new Error(errText(d, '创建 GPU 任务失败'));
      var op = d.operation || null;
      closeConfirmDialog();
      if (fromHost) closeWorkbench();
      toastMsg('已创建 GPU 任务：' + actionLabel(act));
      if (op) trackOperation(op);
      refresh({ silent: true });
    }).catch(function (e) {
      if (state.confirm === c) {
        c.busy = false;
        c.error = (e && e.message) ? e.message : '创建 GPU 任务失败';
        renderConfirmPreflight();
      }
      toastMsg((e && e.message) ? e.message : '创建 GPU 任务失败', true);
    });
  }

  // ========== Direct low-risk submit ==========

  function directSubmit(req) {
    var body = {
      agent_id: req.agent_id,
      action: req.action,
      targets: req.targets || [],
      params: req.params || {},
      acknowledge_risk: false,
      idempotency_key: newIdemKey()
    };
    return apiCall('/api/gpu-control/operations', 'POST', body).then(function (d) {
      if (!d.ok) throw new Error(errText(d, '创建 GPU 任务失败'));
      toastMsg('已创建 GPU 任务：' + actionLabel(req.action));
      if (d.operation) trackOperation(d.operation);
      refresh({ silent: true });
    }).catch(function (e) {
      toastMsg((e && e.message) ? e.message : '创建 GPU 任务失败', true);
    });
  }

  function refreshHost(hostKeyValue) {
    var h = state.hosts.filter(function (x) { return hostKey(x) === hostKeyValue; })[0];
    if (!h) return toastMsg('GPU 主机不存在', true);
    if (!hostWritable(h)) return toastMsg(hostBlockedReason(h), true);
    directSubmit({ agent_id: h.agent_id, action: 'refresh', targets: [{ host_id: h.host_id }], params: {} });
  }

  // ========== Bulk operations ==========

  function handleBulkRun() {
    var hosts = selectedHostsList();
    if (!hosts.length) return toastMsg('请先勾选主机', true);
    var action = state.bulkAction || '';
    if (!action) return toastMsg('请先选择批量动作', true);
    var bad = hosts.filter(function (h) { return !hostWritable(h); });
    if (bad.length) return toastMsg('所选主机中有 ' + bad.length + ' 台不可写：' + hostBlockedReason(bad[0]), true);
    var agentSet = {};
    hosts.forEach(function (h) { agentSet[h.agent_id] = true; });
    var agentIDs = Object.keys(agentSet);
    if (agentIDs.length !== 1) return toastMsg('同一任务仅限同一 GPU 网关，请先按网关筛选或只勾选同一网关的主机', true);
    var agentID = agentIDs[0];
    var targets = [];
    var params = {};
    if (action === 'refresh') {
      targets = hosts.map(function (h) { return { host_id: h.host_id }; });
    } else if (action === 'tune_reset') {
      hosts.forEach(function (h) { (h.gpus || []).forEach(function (d) { targets.push({ host_id: h.host_id, device_id: d.device_id }); }); });
      if (!targets.length) return toastMsg('所选主机没有可恢复基线的显卡', true);
    } else if (action === 'miner_start' || action === 'miner_stop' || action === 'miner_restart') {
      var mid = state.bulkMiner || '';
      hosts.forEach(function (h) {
        (h.miners || []).forEach(function (m) {
          if (!mid || m.miner_id === mid) targets.push({ host_id: h.host_id, miner_id: m.miner_id });
        });
      });
      if (!targets.length) return toastMsg('所选主机没有匹配的矿工实例', true);
    } else if (action === 'apply_template') {
      var tplID = state.bulkTemplate || '';
      var tpl = findTemplate(agentID, tplID);
      if (!tpl) return toastMsg('请选择要切换的矿工模板', true);
      hosts.forEach(function (h) {
        (h.miners || []).forEach(function (m) {
          if (m.kind === tpl.miner_kind) targets.push({ host_id: h.host_id, miner_id: m.miner_id });
        });
      });
      if (!targets.length) return toastMsg('所选主机没有与模板类型匹配的矿工实例', true);
      params = { template_id: tpl.template_id };
    } else if (action === 'host_reboot') {
      targets = hosts.map(function (h) { return { host_id: h.host_id }; });
      params = { delay_sec: 0 };
    } else {
      return toastMsg('不支持的批量动作', true);
    }
    var req = { agent_id: agentID, action: action, targets: targets, params: params };
    if (action === 'refresh') directSubmit(req);
    else openConfirmDialog(req, { fromHostDialog: false });
  }

  function handleBulkQuick(action) {
    var hosts = selectedHostsList();
    if (!hosts.length) return toastMsg('请先勾选主机', true);
    if (action !== 'miner_start' && action !== 'miner_restart' && action !== 'host_reboot') return toastMsg('不支持的批量快捷动作', true);
    var bad = hosts.filter(function (h) { return !hostWritable(h); });
    if (bad.length) return toastMsg('所选主机中有 ' + bad.length + ' 台不可写：' + hostBlockedReason(bad[0]), true);
    var agentSet = {};
    hosts.forEach(function (h) { agentSet[h.agent_id] = true; });
    var agentIDs = Object.keys(agentSet);
    if (agentIDs.length !== 1) return toastMsg('同一任务仅限同一 GPU 网关，请先按网关筛选或只勾选同一网关的主机', true);
    var agentID = agentIDs[0];
    var targets = [];
    var params = {};
    if (action === 'miner_start' || action === 'miner_restart') {
      hosts.forEach(function (h) {
        (h.miners || []).forEach(function (m) { targets.push({ host_id: h.host_id, miner_id: m.miner_id }); });
      });
      if (!targets.length) return toastMsg('所选主机没有矿工实例', true);
    } else {
      targets = hosts.map(function (h) { return { host_id: h.host_id }; });
      params = { delay_sec: 0 };
    }
    openConfirmDialog({ agent_id: agentID, action: action, targets: targets, params: params }, { fromHostDialog: false });
  }

  // ========== Task status bar / tracking ==========

  function stopTrackTimer() {
    if (state.trackTimer) { clearInterval(state.trackTimer); state.trackTimer = null; }
  }

  function clearTrackedOp() {
    stopTrackTimer();
    if (state.hideTimer) { clearTimeout(state.hideTimer); state.hideTimer = null; }
    state.trackedOp = null;
    state.trackedOpId = '';
    updateTaskStatusBar();
  }

  function updateTaskStatusBar() {
    var bar = $('gpuTaskStatus');
    if (!bar) return;
    var op = state.trackedOp;
    if (!op) { bar.classList.add('hidden'); return; }
    bar.classList.remove('hidden');
    var meta = stateMeta(op.state);
    var sum = op.summary || {};
    setText('gpuTaskStatusTitle', actionLabel(op.action) + ' · ' + String(op.id || '').slice(-10));
    var stEl = $('gpuTaskStatusState');
    if (stEl) { stEl.textContent = meta[0]; stEl.className = 'badge ' + meta[1]; }
    setText('gpuTaskStatusMeta', '成功 ' + (sum.ok || 0) + ' / 失败 ' + (sum.failed || 0) + ' / 共 ' + (sum.total || 0) + (op.error ? ' ｜ ' + op.error : ''));
    var dot = $('gpuTaskDot');
    if (dot) {
      dot.className = 'gpu-task-dot' + (op.terminal ? (op.state === 'succeeded' ? ' ok' : (op.state === 'cancelled' ? '' : ' bad')) : ' active');
    }
    var viewBtn = $('gpuTaskStatusView');
    if (viewBtn) viewBtn.classList.remove('hidden');
    var cancelBtn = $('gpuTaskStatusCancel');
    if (cancelBtn) cancelBtn.classList.toggle('hidden', op.state !== 'queued');
  }

  function scheduleStatusHide(ms) {
    if (state.hideTimer) clearTimeout(state.hideTimer);
    state.hideTimer = setTimeout(function () {
      if (state.trackedOp && state.trackedOp.terminal) clearTrackedOp();
    }, ms);
  }

  function pollTrackedOp() {
    var app = $('appView');
    if (!app || app.classList.contains('hidden')) return;
    if (!state.trackedOpId) { stopTrackTimer(); return; }
    var id = state.trackedOpId;
    apiCall('/api/gpu-control/operations/' + encodeURIComponent(id)).then(function (d) {
      if (state.trackedOpId !== id || !d.ok || !d.operation) return;
      var op = d.operation;
      state.trackedOp = op;
      updateTaskStatusBar();
      if (op.terminal) {
        stopTrackTimer();
        refresh({ silent: true });
        if (op.state === 'succeeded' || op.state === 'cancelled') scheduleStatusHide(4500);
      }
    }).catch(function () { /* 短暂网络错误保留轮询 */ });
  }

  function ensureTrackTimer() {
    if (!state.trackedOpId) return;
    if (state.trackedOp && state.trackedOp.terminal) return;
    if (state.trackTimer) return;
    state.trackTimer = setInterval(pollTrackedOp, 2000);
  }

  function trackOperation(op) {
    if (!op || !op.id) return;
    if (state.hideTimer) { clearTimeout(state.hideTimer); state.hideTimer = null; }
    state.trackedOp = op;
    state.trackedOpId = op.id;
    stopTrackTimer();
    updateTaskStatusBar();
    if (op.terminal) {
      if (op.state === 'succeeded' || op.state === 'cancelled') scheduleStatusHide(4500);
    } else {
      ensureTrackTimer();
    }
  }

  function cancelOperation(id) {
    if (!id) return;
    if (!window.confirm('确认取消该尚未派发的 GPU 任务？')) return;
    apiCall('/api/gpu-control/operations/' + encodeURIComponent(id) + '/cancel', 'POST', {}).then(function (d) {
      if (!d.ok) throw new Error(errText(d, '取消 GPU 任务失败'));
      toastMsg('GPU 任务已取消');
      if (state.trackedOpId === id && d.operation) {
        state.trackedOp = d.operation;
        stopTrackTimer();
        updateTaskStatusBar();
      }
      refresh({ silent: true });
    }).catch(function (e) { toastMsg((e && e.message) ? e.message : '取消 GPU 任务失败', true); });
  }

  // ========== Op detail / modals ==========

  function openOpDetail(id) {
    if (!id) return;
    apiCall('/api/gpu-control/operations/' + encodeURIComponent(id)).then(function (d) {
      if (!d.ok) throw new Error(errText(d, '加载 GPU 任务详情失败'));
      var op = d.operation || {};
      var meta = stateMeta(op.state);
      setText('gpuOpDetailTitle', 'GPU 任务详情 · ' + actionLabel(op.action));
      setText('gpuOpDetailMeta', op.id || '');
      var sum = op.summary || {};
      var params = op.params || {};
      var targets = op.targets || [];
      var out = '<div class="gpu-detail-grid">' +
        '<div class="gpu-detail-cell"><span>状态</span><b><span class="badge ' + meta[1] + '">' + esc(meta[0]) + '</span>' + (op.error_code ? ' ' + esc(op.error_code) : '') + '</b></div>' +
        '<div class="gpu-detail-cell"><span>动作 / 风险</span><b>' + esc(actionLabel(op.action)) + ' · ' + esc(riskLabel(op.risk)) + '</b></div>' +
        '<div class="gpu-detail-cell"><span>站点 / 网关</span><b>' + esc(gatewayLabel(op.agent_id)) + '</b></div>' +
        '<div class="gpu-detail-cell"><span>创建 / 结束</span><b>' + esc(fmtStamp(op.created_at_ts)) + ' / ' + esc(fmtStamp(op.ended_at_ts)) + '</b></div>' +
        '<div class="gpu-detail-cell"><span>结果汇总</span><b>成功 ' + esc(sum.ok || 0) + ' · 失败 ' + esc(sum.failed || 0) + ' · 跳过 ' + esc(sum.skipped || 0) + ' · 共 ' + esc(sum.total || 0) + '</b></div>' +
        '<div class="gpu-detail-cell"><span>参数</span><b>' + esc(describeParams(op.action, params)) + '</b></div>' +
        '</div>';
      if (op.error) out += '<div class="gpu-err" style="margin-bottom:8px">' + esc(op.error) + '</div>';
      if (targets.length) {
        out += '<div class="gpu-muted-note" style="margin-bottom:5px">目标（' + targets.length + '）</div><div class="gpu-pf-targets" style="margin-bottom:9px">' +
          targets.map(function (t) { return '<span>· ' + esc(labelForTarget(op.agent_id, t)) + '</span>'; }).join('') + '</div>';
      }
      var results = op.results || [];
      if (results.length) {
        out += '<div class="gpu-muted-note" style="margin-bottom:5px">逐目标结果</div>' + results.map(function (r) {
          var ok = r.status === 'ok';
          var skipped = r.status === 'skipped';
          var cls = ok ? 'b-green' : (skipped ? 'b-orange' : 'b-red');
          var label = ok ? '成功' : (skipped ? '跳过' : '失败');
          return '<div class="gpu-op-detail-row' + (ok || skipped ? '' : ' bad') + '"><b>' + esc(label) + '</b>' +
            (r.code ? ' <span class="mono">' + esc(r.code) + '</span>' : '') + ' ' + esc(r.message || '') +
            '<br><span class="gpu-muted-note">' + esc(labelForTarget(op.agent_id, { host_id: r.host_id, miner_id: r.miner_id, device_id: r.device_id }) || r.target_key || '—') + '</span></div>';
        }).join('');
      } else {
        out += '<div class="gpu-muted-note">暂无逐目标结果。任务可能尚未被站点网关领取，或站点尚未回执。</div>';
      }
      var body = $('gpuOpDetailBody');
      if (body) body.innerHTML = out;
      var modal = $('gpuOpDetail');
      if (modal) modal.classList.remove('hidden');
    }).catch(function (e) { toastMsg((e && e.message) ? e.message : '加载 GPU 任务详情失败', true); });
  }

  function openEnrollModal() {
    var modal = $('gpuEnrollModal');
    if (!modal) return;
    var token = $('gpuEnrollToken');
    if (token) token.value = '';
    var meta = $('gpuEnrollMeta');
    if (meta) meta.textContent = '尚未生成。请勿把接入码写入文档、日志或公开仓库。';
    var copy = $('gpuEnrollCopy');
    if (copy) copy.disabled = true;
    var ttl = $('gpuEnrollTTL');
    if (ttl) ttl.value = '600';
    modal.classList.remove('hidden');
  }

  function openSettingsModal() {
    var modal = $('gpuSettingsModal');
    if (!modal) return;
    var s = (state.overview && state.overview.settings) || {};
    if ($('gpuSetEnabled')) $('gpuSetEnabled').checked = !!s.enabled;
    if ($('gpuSetTuning')) $('gpuSetTuning').checked = !!s.tuning_enabled;
    if ($('gpuSetReboot')) $('gpuSetReboot').checked = !!s.host_reboot_enabled;
    modal.classList.remove('hidden');
    apiCall('/api/gpu-control/settings').then(function (d) {
      if (!d.ok) return;
      var fs = d.settings || {};
      if ($('gpuSetEnabled')) $('gpuSetEnabled').checked = !!fs.enabled;
      if ($('gpuSetTuning')) $('gpuSetTuning').checked = !!fs.tuning_enabled;
      if ($('gpuSetReboot')) $('gpuSetReboot').checked = !!fs.host_reboot_enabled;
      var maint = $('gpuSettingsMaint');
      if (maint) {
        if (fs.maintenance_window_enabled) {
          maint.textContent = '维护窗口：已启用 ' + (fs.maintenance_window_start || '—') + '–' + (fs.maintenance_window_end || '—') + '（服务器本地时间），当前' + (fs.maintenance_window_active ? '允许' : '不允许') + '执行中高风险动作。维护窗口在「矿场管理 → 安全门禁」中维护。';
        } else {
          maint.textContent = '维护窗口：未启用（在「矿场管理 → 安全门禁」中配置）；启用后中高风险 GPU 动作仅在窗口内允许创建。';
        }
      }
    }).catch(function () {});
  }

  // ========== Data loading ==========

  function loadOpsTabData() {
    return apiCall(opsUrl()).then(function (d) {
      if (!d.ok) throw new Error(errText(d, '加载 GPU 任务失败'));
      state.operations = d.operations || [];
      state.opsTotal = Number(d.total || 0);
      state.opsPage = Number(d.page || state.opsPage);
      if (state.sub === 'ops' && !isModalOpen() && !isEditingRoot()) render();
    }).catch(function (e) {
      toastMsg((e && e.message) ? e.message : '加载 GPU 任务失败', true);
    });
  }

  function refresh(opts) {
    opts = opts || {};
    if (!root()) return Promise.resolve();
    if (state.refreshing && state.refreshPromise) return state.refreshPromise;
    state.refreshing = true;
    state.refreshPromise = Promise.all([
      apiCall('/api/gpu-control/overview'),
      apiCall('/api/gpu-control/hosts'),
      apiCall(opsUrl()),
      apiCall('/api/gpu-control/templates'),
      apiCall('/api/gpu-control/audit?limit=100')
    ]).then(function (out) {
      if (!out[0] || !out[0].ok) throw new Error(errText(out[0], '加载 GPU 概览失败'));
      if (!out[1] || !out[1].ok) throw new Error(errText(out[1], '加载 GPU 主机失败'));
      state.overview = out[0].overview || {};
      state.hosts = out[1].hosts || [];
      if (out[2] && out[2].ok) {
        state.operations = out[2].operations || [];
        state.opsTotal = Number(out[2].total || 0);
        state.opsPage = Number(out[2].page || state.opsPage);
      }
      if (out[3] && out[3].ok) state.templates = out[3].templates || [];
      if (out[4] && out[4].ok) state.audit = out[4].events || [];
      pruneHostState();
      state.loadError = '';
      state.lastSync = Date.now();
      updateHeader();
      if (!isModalOpen() && !isEditingRoot()) render();
      if (opts.manual) toastMsg('GPU 数据已刷新');
    }).catch(function (e) {
      state.loadError = (e && e.message) ? e.message : String(e);
      if (!state.overview) render();
      if (opts.manual || !opts.silent) toastMsg(state.loadError, true);
    }).then(function () {
      state.refreshing = false;
      state.refreshPromise = null;
    });
    return state.refreshPromise;
  }

  // ========== Event wiring ==========

  function switchSub(sub) {
    if (['hosts', 'ops', 'gateways', 'audit'].indexOf(sub) < 0) sub = 'hosts';
    state.sub = sub;
    render();
    if (sub === 'ops') loadOpsTabData();
  }

  function bindRootEvents() {
    var el = root();
    if (!el) return;
    el.addEventListener('click', function (e) {
      var t = e.target;
      var retry = t.closest('[data-gpu-retry]');
      if (retry) { refresh({ manual: true }); return; }
      var sortBtn = t.closest('[data-gpu-sort]');
      if (sortBtn) { toggleHostSort(sortBtn.getAttribute('data-gpu-sort')); return; }
      var viewBtn = t.closest('[data-gpu-host-view]');
      if (viewBtn) {
        state.hostView = viewBtn.getAttribute('data-gpu-host-view') === 'cards' ? 'cards' : 'table';
        render();
        return;
      }
      var expand = t.closest('[data-gpu-host-expand]');
      if (expand) {
        var ek = expand.getAttribute('data-gpu-host-expand');
        if (state.expandedHosts[ek]) delete state.expandedHosts[ek]; else state.expandedHosts[ek] = true;
        updateHostsListDom();
        return;
      }
      var quickOp = t.closest('[data-gpu-host-quick-op]');
      if (quickOp) { quickHostAction(quickOp.getAttribute('data-gpu-quick-host'), quickOp.getAttribute('data-gpu-host-quick-op')); return; }
      var quickMiner = t.closest('[data-gpu-host-quick-miner]');
      if (quickMiner) { quickMinerAction(quickMiner.getAttribute('data-gpu-host-quick-miner')); return; }
      var open = t.closest('[data-gpu-host-open]');
      if (open) { openWorkbench(open.getAttribute('data-gpu-host-open'), open.getAttribute('data-gpu-host-focus') || ''); return; }
      var rh = t.closest('[data-gpu-host-refresh]');
      if (rh) { refreshHost(rh.getAttribute('data-gpu-host-refresh')); return; }
      var bulkQuick = t.closest('[data-gpu-bulk-quick]');
      if (bulkQuick) { handleBulkQuick(bulkQuick.getAttribute('data-gpu-bulk-quick')); return; }
      var bulk = t.closest('[data-gpu-bulk-run]');
      if (bulk) { handleBulkRun(); return; }
      var enroll = t.closest('[data-gpu-open-enroll]');
      if (enroll) { openEnrollModal(); return; }
      var revoke = t.closest('[data-gpu-gw-revoke]');
      if (revoke) {
        var aid = revoke.getAttribute('data-gpu-gw-revoke');
        var ag = agentsList().filter(function (a) { return a.agent_id === aid; })[0];
        var nm = ag ? ((ag.site_name || '') + ' / ' + (ag.name || aid)) : aid;
        if (!window.confirm('确认撤销 GPU 网关「' + nm + '」？撤销后其控制请求将被拒绝，需要重新生成接入码才能纳管。')) return;
        apiCall('/api/gpu-control/gateways/' + encodeURIComponent(aid) + '/revoke', 'POST', {}).then(function (d) {
          if (!d.ok) throw new Error(errText(d, '撤销 GPU 网关失败'));
          toastMsg('GPU 网关已撤销');
          refresh({ silent: true });
        }).catch(function (err) { toastMsg((err && err.message) ? err.message : '撤销 GPU 网关失败', true); });
        return;
      }
      var detail = t.closest('[data-gpu-op-detail]');
      if (detail) { openOpDetail(detail.getAttribute('data-gpu-op-detail')); return; }
      var cancel = t.closest('[data-gpu-op-cancel]');
      if (cancel) { cancelOperation(cancel.getAttribute('data-gpu-op-cancel')); return; }
      var pageBtn = t.closest('[data-gpu-op-page]');
      if (pageBtn) {
        var dir = pageBtn.getAttribute('data-gpu-op-page');
        if (dir === 'prev' && state.opsPage > 1) state.opsPage--;
        else if (dir === 'next') state.opsPage++;
        render();
        loadOpsTabData();
        return;
      }
    });
    el.addEventListener('change', function (e) {
      var t = e.target;
      if (t.matches('[data-gpu-check-all]')) {
        var rows = filteredHosts();
        if (t.checked) rows.forEach(function (h) { state.selectedHosts[hostKey(h)] = true; });
        else rows.forEach(function (h) { delete state.selectedHosts[hostKey(h)]; });
        updateHostsListDom();
        return;
      }
      if (t.matches('[data-gpu-host-check]')) {
        var key = t.getAttribute('data-gpu-host-check');
        if (t.checked) state.selectedHosts[key] = true; else delete state.selectedHosts[key];
        updateHostsListDom();
        return;
      }
      if (t.id === 'gpuHostGateway' || t.id === 'gpuHostStatus' || t.id === 'gpuHostCap') {
        if (t.id === 'gpuHostGateway') state.hostGateway = t.value;
        else if (t.id === 'gpuHostStatus') state.hostStatus = t.value;
        else state.hostCap = t.value;
        state.selectedHosts = {};
        state.expandedHosts = {};
        render();
        return;
      }
      if (t.id === 'gpuBulkAction') { state.bulkAction = t.value; updateHostsListDom(); return; }
      if (t.id === 'gpuBulkMiner') { state.bulkMiner = t.value; return; }
      if (t.id === 'gpuBulkTemplate') { state.bulkTemplate = t.value; return; }
      if (t.id === 'gpuOpsState') { state.opsState = t.value; state.opsPage = 1; render(); loadOpsTabData(); return; }
      if (t.id === 'gpuOpsAgent') { state.opsAgent = t.value; state.opsPage = 1; render(); loadOpsTabData(); return; }
    });
    el.addEventListener('input', function (e) {
      var t = e.target;
      if (t.id === 'gpuHostSearch') {
        state.hostSearch = t.value;
        state.selectedHosts = {};
        updateHostsListDom();
      }
    });
  }

  function bindStaticEvents() {
    var refreshBtn = $('gpuRefreshBtn');
    if (refreshBtn) refreshBtn.addEventListener('click', function () { refresh({ manual: true }); });
    var openEnroll = $('gpuOpenEnroll');
    if (openEnroll) openEnroll.addEventListener('click', openEnrollModal);
    var openSet = $('gpuOpenSettings');
    if (openSet) openSet.addEventListener('click', openSettingsModal);
    document.querySelectorAll('#tab-gpu-management [data-gpu-sub]').forEach(function (b) {
      b.addEventListener('click', function () { switchSub(b.getAttribute('data-gpu-sub')); });
    });

    // host dialog
    var hostDlg = $('gpuHostDialog');
    if (hostDlg) {
      var hostClose = $('gpuHostDialogClose');
      if (hostClose) hostClose.addEventListener('click', closeWorkbench);
      hostDlg.addEventListener('click', function (e) {
        if (e.target === hostDlg) { closeWorkbench(); return; }
        var extractBtn = e.target.closest('[data-gpu-profile-extract]');
        if (extractBtn && hostDlg.contains(extractBtn)) { handleProfileExtract(extractBtn.getAttribute('data-gpu-profile-extract')); return; }
        var opBtn = e.target.closest('[data-gpu-wb-op]');
        if (opBtn && hostDlg.contains(opBtn)) { handleWbAction(opBtn); return; }
        var batchBtn = e.target.closest('[data-gpu-batch-run]');
        if (batchBtn && hostDlg.contains(batchBtn)) { handleBatchTune(batchBtn); return; }
      });
      hostDlg.addEventListener('change', function (e) {
        var t = e.target;
        if (t.id === 'gpuPresetModel' || t.id === 'gpuPresetCoin') { refreshBatchPresetPick(); return; }
        if (t.id === 'gpuPresetPick') { applyPresetValue(t.value, $('gpuBatchProfile')); t.value = ''; return; }
        if (t.matches('[data-gpu-preset-fill]')) {
          var targetDid = t.getAttribute('data-gpu-preset-fill');
          var targetInput = hostDlg.querySelector('[data-gpu-profile-input="' + String(targetDid).replace(/["\\]/g, '\\$&') + '"]');
          applyPresetValue(t.value, targetInput);
          t.value = '';
          return;
        }
        if (t.id === 'gpuDevSelectAll') {
          var h = currentWorkbenchHost();
          if (!h) return;
          state.selectedDevices = {};
          if (t.checked) (h.gpus || []).forEach(function (d) { state.selectedDevices[d.device_id] = true; });
          syncWorkbenchSelectionUi();
          return;
        }
        if (t.matches('[data-gpu-dev-check]')) {
          var did = t.getAttribute('data-gpu-dev-check');
          if (t.checked) state.selectedDevices[did] = true; else delete state.selectedDevices[did];
          syncWorkbenchSelectionUi();
        }
      });
      hostDlg.addEventListener('input', function (e) {
        var t = e.target;
        if (t.id === 'gpuBatchProfile' || t.matches('[data-gpu-profile-input]')) {
          updateProfilePreviewFor(t);
          return;
        }
        if (t.matches('[data-gpu-power-range]') || t.matches('[data-gpu-power-num]')) {
          var card = t.closest('.gpu-dev-card');
          if (!card) return;
          var did = t.getAttribute('data-gpu-power-range') || t.getAttribute('data-gpu-power-num');
          var range = card.querySelector('[data-gpu-power-range]');
          var num = card.querySelector('[data-gpu-power-num]');
          if (range && num) {
            if (t === range) num.value = range.value;
            else range.value = num.value;
          }
          return;
        }
        if (t.id === 'gpuBatchFanMode') {
          var fanInput = $('gpuBatchFan');
          if (fanInput) fanInput.disabled = t.value === 'auto' || (fanInput.getAttribute('data-base-disabled') === '1');
        }
      });
      hostDlg.addEventListener('cancel', function (e) {
        // 默认允许 Esc 关闭；close 事件统一重置状态。
      });
      hostDlg.addEventListener('close', onHostDialogClosed);
    }

    // confirm dialog
    var confDlg = $('gpuConfirmDialog');
    if (confDlg) {
      var cfClose = $('gpuConfirmClose');
      if (cfClose) cfClose.addEventListener('click', closeConfirmDialog);
      var cfCancel = $('gpuConfirmCancel');
      if (cfCancel) cfCancel.addEventListener('click', closeConfirmDialog);
      var cfSubmit = $('gpuConfirmSubmit');
      if (cfSubmit) cfSubmit.addEventListener('click', submitConfirm);
      var cfAck = $('gpuConfirmAck');
      if (cfAck) cfAck.addEventListener('change', function () {
        var c = state.confirm;
        if (!c || c.busy) return;
        c.ack = !!cfAck.checked;
        runConfirmPreflight();
      });
      confDlg.addEventListener('click', function (e) {
        if (e.target === confDlg) closeConfirmDialog();
      });
      confDlg.addEventListener('cancel', function (e) {
        if (state.confirm && state.confirm.busy) e.preventDefault();
      });
      confDlg.addEventListener('close', function () {
        state.confirm = null;
        if (!isModalOpen()) render();
      });
    }

    // enroll modal
    var enrollClose = $('gpuEnrollClose');
    if (enrollClose) enrollClose.addEventListener('click', function () { $('gpuEnrollModal').classList.add('hidden'); });
    var enrollGen = $('gpuEnrollGenerate');
    if (enrollGen) enrollGen.addEventListener('click', function () {
      var ttl = Number($('gpuEnrollTTL') && $('gpuEnrollTTL').value || 600);
      enrollGen.disabled = true;
      apiCall('/api/gpu-control/gateways/enroll-token', 'POST', { ttl_sec: ttl }).then(function (d) {
        if (!d.ok) throw new Error(errText(d, '生成接入码失败'));
        var token = $('gpuEnrollToken');
        if (token) { token.value = d.token || ''; token.focus(); if (token.select) token.select(); }
        var meta = $('gpuEnrollMeta');
        if (meta) meta.textContent = '站点 ' + (d.site_id || '—') + ' · 有效至 ' + fmtStamp(d.expires_at_ts) + ' · 只显示这一次，服务端仅存哈希。';
        var copy = $('gpuEnrollCopy');
        if (copy) copy.disabled = !d.token;
        toastMsg('GPU 网关接入码已生成');
      }).catch(function (e) {
        var meta = $('gpuEnrollMeta');
        if (meta) meta.textContent = '生成失败：' + ((e && e.message) ? e.message : '未知错误');
        toastMsg((e && e.message) ? e.message : '生成接入码失败', true);
      }).then(function () { enrollGen.disabled = false; });
    });
    var enrollCopy = $('gpuEnrollCopy');
    if (enrollCopy) enrollCopy.addEventListener('click', function () {
      var token = $('gpuEnrollToken');
      if (!token || !token.value) return;
      var done = function () { toastMsg('接入码已复制'); };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(token.value).then(done).catch(function () { token.select(); try { document.execCommand('copy'); done(); } catch (e) {} });
      } else {
        token.select();
        try { document.execCommand('copy'); done(); } catch (e) {}
      }
    });

    // settings modal
    var setClose = $('gpuSettingsClose');
    if (setClose) setClose.addEventListener('click', function () { $('gpuSettingsModal').classList.add('hidden'); });
    var setSave = $('gpuSettingsSave');
    if (setSave) setSave.addEventListener('click', function () {
      setSave.disabled = true;
      apiCall('/api/gpu-control/settings', 'POST', {
        enabled: !!($('gpuSetEnabled') && $('gpuSetEnabled').checked),
        tuning_enabled: !!($('gpuSetTuning') && $('gpuSetTuning').checked),
        host_reboot_enabled: !!($('gpuSetReboot') && $('gpuSetReboot').checked)
      }).then(function (d) {
        if (!d.ok) throw new Error(errText(d, '保存 GPU 安全设置失败'));
        $('gpuSettingsModal').classList.add('hidden');
        toastMsg('GPU 安全门禁已保存');
        refresh({ silent: true });
      }).catch(function (e) { toastMsg((e && e.message) ? e.message : '保存 GPU 安全设置失败', true); })
        .then(function () { setSave.disabled = false; });
    });

    // op detail modal
    var detailClose = $('gpuOpDetailClose');
    if (detailClose) detailClose.addEventListener('click', function () { $('gpuOpDetail').classList.add('hidden'); });

    ['gpuEnrollModal', 'gpuSettingsModal', 'gpuOpDetail'].forEach(function (id) {
      var m = $(id);
      if (m) m.addEventListener('click', function (e) { if (e.target === m) m.classList.add('hidden'); });
    });
    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape') return;
      ['gpuEnrollModal', 'gpuSettingsModal', 'gpuOpDetail'].forEach(function (id) {
        var m = $(id);
        if (m && !m.classList.contains('hidden')) m.classList.add('hidden');
      });
    });

    // status bar
    var stClose = $('gpuTaskStatusClose');
    if (stClose) stClose.addEventListener('click', clearTrackedOp);
    var stView = $('gpuTaskStatusView');
    if (stView) stView.addEventListener('click', function () { if (state.trackedOpId) openOpDetail(state.trackedOpId); });
    var stCancel = $('gpuTaskStatusCancel');
    if (stCancel) stCancel.addEventListener('click', function () { if (state.trackedOpId) cancelOperation(state.trackedOpId); });
  }

  function initOnce() {
    if (state.inited) return;
    state.inited = true;
    bindStaticEvents();
    bindRootEvents();
  }

  initOnce();
  window.AeroGPUControl = { refresh: refresh, render: render, esc: esc, fmtStamp: fmtStamp };

  setInterval(function () {
    var app = $('appView');
    var tab = $('tab-gpu-management');
    if (app && !app.classList.contains('hidden') && tab && !tab.classList.contains('hidden') && !document.hidden && !isModalOpen() && !isEditingRoot()) refresh({ silent: true });
  }, 10000);

  // 页面加载时若当前已停留在 GPU 页签（保存的 activeTab 回填），立即加载一次。
  var initialApp = $('appView');
  var initialTab = $('tab-gpu-management');
  if (initialApp && !initialApp.classList.contains('hidden') && initialTab && !initialTab.classList.contains('hidden')) refresh({ silent: true });
})();
