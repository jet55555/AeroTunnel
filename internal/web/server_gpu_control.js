/* AeroTunnel 服务端「矿场管理 → Windows GPU 主机」前端逻辑（原生 JS，无依赖）。
 * 安全约定：所有插入 DOM 的文本必须经 esc()；时间统一走浏览器时区 fmtStamp；
 * 服务端只接收/展示模板 ID、名称与脱敏摘要，绝不包含钱包/矿池密码/令牌。 */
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
  function apiCall(path, method, body) {
    return api(path, method || 'GET', body === undefined ? null : body);
  }
  function toastMsg(msg, isErr) {
    if (typeof window.toast === 'function') { try { window.toast(msg, !!isErr); } catch (e) {} }
  }
  var state = { overview: null, hosts: [], operations: [], templates: [] };

  function root() { return document.getElementById('gpuControlRoot'); }

  function showError(err) {
    var el = root();
    if (!el) return;
    var box = el.querySelector('.gpu-error');
    if (!box) { box = document.createElement('div'); box.className = 'gpu-error'; el.insertBefore(box, el.firstChild); }
    box.textContent = (err && err.message) ? err.message : String(err);
  }

  function hostActionsHtml(h, settings, templates) {
    var agent = esc(h.agent_id || '');
    var host = esc(h.host_id || '');
    var parts = [];
    (h.miners || []).forEach(function (m) {
      var mid = esc(m.miner_id || '');
      var opts = (templates || []).filter(function (t) { return t.miner_kind === m.kind; }).map(function (t) {
        return '<option value="' + esc(t.template_id) + '">' + esc(t.name) + ' (' + esc(t.miner_kind) + ' · ' + esc(t.coin || '-') + ' · ' + esc(t.pool_count) + '池)</option>';
      }).join('');
      parts.push('<div class="gpu-op-actions" style="margin:4px 0">' +
        '<b>' + esc(m.miner_id) + '</b> <span>' + (m.running ? '运行中' : '已停止') + '</span>' +
        (m.hashrate_hs != null ? ' <span class="stat-label">' + esc(Math.round(m.hashrate_hs)) + ' H/s</span>' : '') +
        '<button class="btn-sm" data-gpu-op="miner_start" data-agent="' + agent + '" data-host="' + host + '" data-miner="' + mid + '">启动</button>' +
        '<button class="btn-sm" data-gpu-op="miner_stop" data-agent="' + agent + '" data-host="' + host + '" data-miner="' + mid + '">停止</button>' +
        '<button class="btn-sm" data-gpu-op="miner_restart" data-agent="' + agent + '" data-host="' + host + '" data-miner="' + mid + '">重启矿工</button>' +
        (opts ? '<select data-gpu-tpl="' + host + '|' + mid + '">' + opts + '</select>' +
          '<button class="btn-sm" data-gpu-op="apply_template" data-agent="' + agent + '" data-host="' + host + '" data-miner="' + mid + '">切换模板</button>' : '') +
        '</div>');
    });
    (h.gpus || []).forEach(function (d) {
      var did = esc(d.device_id || '');
      var caps = d.tuning_caps || {};
      var pl = caps.power_limit;
      var fan = caps.fan;
      var core = caps.core_clock_offset;
      var tune = '<div class="gpu-op-actions" style="margin:4px 0"><b>' + esc(d.model || d.device_id) + '</b>' +
        (d.temp_c != null ? ' <span>' + esc(Math.round(d.temp_c)) + '°C</span>' : '') +
        (d.power_w != null ? ' <span>' + esc(Math.round(d.power_w)) + 'W</span>' : '') +
        (d.power_limit_w != null ? ' <span>上限 ' + esc(Math.round(d.power_limit_w)) + 'W</span>' : '');
      if (pl && pl.supported) {
        tune += '<input type="number" min="' + esc(pl.min) + '" max="' + esc(pl.max) + '" value="' + esc(Math.round(d.power_limit_w || pl.max)) + '" data-gpu-watts="' + did + '" title="功耗墙 ' + esc(pl.min) + '-' + esc(pl.max) + 'W">' +
          '<button class="btn-sm" data-gpu-op="tune_power_limit" data-agent="' + agent + '" data-host="' + host + '" data-device="' + did + '">应用功耗墙</button>';
      } else {
        tune += '<span class="stat-label">功耗墙：当前工具不支持</span>';
      }
      if (fan && fan.supported) {
        tune += '<input type="number" min="' + esc(Math.max(20, fan.min)) + '" max="' + esc(Math.min(100, fan.max)) + '" placeholder="风扇%" data-gpu-fan="' + did + '">' +
          '<button class="btn-sm" data-gpu-op="tune_fan" data-agent="' + agent + '" data-host="' + host + '" data-device="' + did + '">应用风扇</button>';
      } else {
        tune += '<span class="stat-label">风扇：当前工具不支持</span>';
      }
      if (core && core.supported) {
        tune += '<input type="number" min="' + esc(core.min) + '" max="' + esc(core.max) + '" placeholder="核心偏移MHz" data-gpu-core="' + did + '">' +
          '<button class="btn-sm" data-gpu-op="tune_clocks" data-agent="' + agent + '" data-host="' + host + '" data-device="' + did + '">应用超频</button>';
      }
      if (caps.reset) {
        tune += '<button class="btn-sm" data-gpu-op="tune_reset" data-agent="' + agent + '" data-host="' + host + '" data-device="' + did + '">恢复基线</button>';
      }
      tune += '</div>';
      parts.push(tune);
    });
    parts.push('<div class="gpu-op-actions" style="margin:4px 0">' +
      '<button class="btn-sm" data-gpu-op="host_reboot" data-agent="' + agent + '" data-host="' + host + '"' +
      (settings.host_reboot_enabled ? '' : ' disabled title="服务端主机重启开关未开启"') + '>重启 Windows 主机</button>' +
      '<button class="btn-sm" data-gpu-op="refresh" data-agent="' + agent + '" data-host="' + host + '">刷新主机</button></div>');
    return parts.join('');
  }

  function render() {
    var el = root();
    if (!el) return;
    var ov = state.overview;
    if (!ov) { el.innerHTML = '<p class="stat-label">正在加载 GPU 主机数据…</p>'; return; }
    var s = ov.summary || {};
    var set = ov.settings || {};
    var gatewayRows = (ov.gateways || []).map(function (g) {
      return '<tr><td data-label="站点"><span class="gpu-v">' + esc(g.site_name || '') + '</span></td><td data-label="网关"><span class="gpu-v">' + esc(g.name || g.agent_id) + '</span></td><td data-label="状态"><span class="gpu-v">' +
        (g.revoked_at_ts ? '已撤销' : (g.online ? '在线' : '离线')) + '</span></td><td data-label="主机(在线/总)"><span class="gpu-v">' + esc(g.host_count || 0) + ' / ' + esc(g.online_host_count || 0) +
        '</span></td><td data-label="GPU"><span class="gpu-v">' + esc(g.gpu_count || 0) + '</span></td><td data-label="活动任务"><span class="gpu-v">' + esc(g.active_operations || 0) + '</span></td><td data-label="最近同步"><span class="gpu-v">' + esc(fmtStamp(g.last_seen_at_ts)) +
        '</span></td><td data-label="操作"><span class="gpu-v">' + (g.revoked_at_ts ? '' : '<button class="btn-sm" data-gpu-revoke="' + esc(g.agent_id) + '">撤销</button>') + '</span></td></tr>';
    }).join('');
    var hostRows = state.hosts.map(function (h) {
      var gpus = (h.gpus || []).map(function (d) {
        return esc(d.model || d.device_id) + (d.temp_c != null ? ' ' + esc(Math.round(d.temp_c)) + '°C' : '') +
          (d.power_w != null ? ' ' + esc(Math.round(d.power_w)) + 'W' : '') +
          (d.fan_pct != null ? ' 风扇' + esc(Math.round(d.fan_pct)) + '%' : '');
      }).join('<br>') || '<span class="stat-label">未识别到 GPU</span>';
      return '<tr><td data-label="主机"><span class="gpu-v">' + esc(h.display_name || h.hostname || h.host_id) + '<br><small>' + esc(h.lan_ip || '') + '<br>' + esc(h.os_version || '') + '</small></span></td><td data-label="网关"><span class="gpu-v">' +
        esc(h.agent_name || h.agent_id) + '</span></td><td data-label="状态"><span class="gpu-v">' + (h.online && !h.stale ? '在线' : (h.stale ? '已过期' : '离线')) +
        '</span></td><td data-label="GPU"><span class="gpu-v">' + gpus + '</span></td><td data-label="矿工与调参"><div class="gpu-v">' + hostActionsHtml(h, set, state.templates || ov.templates || []) + '</div></td><td data-label="上报时间"><span class="gpu-v">' + esc(fmtStamp(h.reported_at_ts)) + '</span></td></tr>';
    }).join('');
    var opRows = (state.operations || []).map(function (op) {
      var sum = op.summary || {};
      return '<tr><td data-label="任务"><span class="gpu-v nums">' + esc((op.id || '').slice(-10)) + '</span></td><td data-label="动作"><span class="gpu-v">' + esc(op.action) + '</span></td><td data-label="状态"><span class="gpu-v">' + esc(op.state) +
        (op.error_code ? ' <span class="stat-label">' + esc(op.error_code) + '</span>' : '') + '</span></td><td data-label="总/成功/失败"><span class="gpu-v">' +
        esc(sum.total || 0) + ' / ' + esc(sum.ok || 0) + ' / ' + esc(sum.failed || 0) + '</span></td><td data-label="创建时间"><span class="gpu-v">' + esc(fmtStamp(op.created_at_ts)) +
        '</span></td><td data-label="操作"><span class="gpu-v"><button class="btn-sm" data-gpu-op-detail="' + esc(op.id) + '">详情</button>' +
        (op.state === 'queued' ? ' <button class="btn-sm" data-gpu-op-cancel="' + esc(op.id) + '">取消</button>' : '') + '</span></td></tr>';
    }).join('');
    el.innerHTML =
      '<div class="gpu-summary-grid">' +
      '<div class="gpu-stat"><b>' + esc(s.online_gateways || 0) + ' / ' + esc(s.gateways || 0) + '</b><span>在线网关 / 已纳管</span></div>' +
      '<div class="gpu-stat"><b>' + esc(s.online_hosts || 0) + ' / ' + esc(s.hosts || 0) + '</b><span>在线主机 / 主机</span></div>' +
      '<div class="gpu-stat"><b>' + esc(s.gpus || 0) + '</b><span>GPU 卡数</span></div>' +
      '<div class="gpu-stat"><b>' + esc(s.miners_running || 0) + '</b><span>运行中矿工</span></div>' +
      '<div class="gpu-stat"><b>' + esc(s.active_operations || 0) + '</b><span>活动任务</span></div>' +
      '</div>' +
      '<div class="gpu-gates">' +
      '<div class="gpu-gate-pills">' +
      '<span class="gpu-pill ' + (set.enabled ? 'on' : 'off') + '">GPU 群控：' + (set.enabled ? '开' : '关') + '</span>' +
      '<span class="gpu-pill ' + (set.tuning_enabled ? 'on' : 'off') + '">调参：' + (set.tuning_enabled ? '开' : '关') + '</span>' +
      '<span class="gpu-pill ' + (set.host_reboot_enabled ? 'on' : 'off') + '">主机重启：' + (set.host_reboot_enabled ? '开' : '关') + '</span>' +
      '<span class="gpu-pill ' + (set.maintenance_window_active ? 'on' : 'off') + '">维护窗口：' + (set.maintenance_window_active ? '允许中' : '未生效') + '</span>' +
      '</div>' +
      '<label class="gpu-risk-check"><input type="checkbox" id="gpuAckRisk"> 我已确认高风险操作（重启主机/调参/切换模板）</label>' +
      '</div>' +
      '<h4>GPU 网关</h4><div class="gpu-gw-table-wrap"><table><thead><tr><th>站点</th><th>网关</th><th>状态</th><th>主机(在线/总)</th><th>GPU</th><th>活动任务</th><th>最近同步</th><th>操作</th></tr></thead><tbody>' +
      (gatewayRows || '<tr><td colspan="8">尚无已纳管 GPU 网关</td></tr>') + '</tbody></table></div>' +
      '<h4>Windows GPU 主机</h4><div class="gpu-gw-table-wrap"><table><thead><tr><th>主机</th><th>网关</th><th>状态</th><th>GPU</th><th>矿工与调参</th><th>上报时间</th></tr></thead><tbody>' +
      (hostRows || '<tr><td colspan="6">尚无 GPU 主机库存</td></tr>') + '</tbody></table></div>' +
      '<h4>GPU 任务中心</h4><div class="gpu-gw-table-wrap"><table><thead><tr><th>任务</th><th>动作</th><th>状态</th><th>总/成功/失败</th><th>创建时间</th><th>操作</th></tr></thead><tbody>' +
      (opRows || '<tr><td colspan="6">暂无 GPU 任务</td></tr>') + '</tbody></table></div>';
    bindActions(el);
  }

  function newIdemKey() {
    return 'gpu-' + Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 12);
  }

  function submitOp(agentID, action, target, params) {
    var ack = document.getElementById('gpuAckRisk');
    var body = {
      agent_id: agentID, action: action, targets: target ? [target] : [], params: params || {},
      acknowledge_risk: !!(ack && ack.checked), idempotency_key: newIdemKey()
    };
    return apiCall('/api/gpu-control/operations', 'POST', body).then(function (res) {
      toastMsg('已创建 GPU 任务：' + action);
      return refresh();
    }).catch(function (e) { showError(e); toastMsg((e && e.message) ? e.message : '创建 GPU 任务失败', true); });
  }

  function bindActions(el) {
    el.querySelectorAll('[data-gpu-op]').forEach(function (b) {
      b.onclick = function () {
        var op = b.getAttribute('data-gpu-op');
        var agent = b.getAttribute('data-agent');
        var host = b.getAttribute('data-host');
        var miner = b.getAttribute('data-miner') || '';
        var device = b.getAttribute('data-device') || '';
        if (op === 'miner_start' || op === 'miner_stop' || op === 'miner_restart' || op === 'apply_template') {
          var params = {};
          if (op === 'apply_template') {
            var sel = el.querySelector('[data-gpu-tpl="' + host + '|' + miner + '"]');
            if (!sel || !sel.value) { showError('没有可用模板'); return; }
            params = { template_id: sel.value };
          }
          submitOp(agent, op, { host_id: host, miner_id: miner }, params);
        } else if (op === 'tune_power_limit') {
          var w = el.querySelector('[data-gpu-watts="' + device + '"]');
          var watts = w ? parseInt(w.value, 10) : NaN;
          if (isNaN(watts)) { showError('请输入有效功耗墙'); return; }
          submitOp(agent, op, { host_id: host, device_id: device }, { watts: watts });
        } else if (op === 'tune_fan') {
          var f = el.querySelector('[data-gpu-fan="' + device + '"]');
          var pct = f ? parseInt(f.value, 10) : NaN;
          if (isNaN(pct)) { showError('请输入有效风扇转速'); return; }
          submitOp(agent, op, { host_id: host, device_id: device }, { fan_mode: 'manual', fan_percent: pct });
        } else if (op === 'tune_clocks') {
          var c = el.querySelector('[data-gpu-core="' + device + '"]');
          var off = c ? parseInt(c.value, 10) : NaN;
          if (isNaN(off)) { showError('请输入有效核心偏移'); return; }
          submitOp(agent, op, { host_id: host, device_id: device }, { core_offset_mhz: off });
        } else if (op === 'tune_reset') {
          submitOp(agent, op, { host_id: host, device_id: device }, {});
        } else if (op === 'host_reboot') {
          if (!window.confirm('确认重启该 Windows GPU 主机？主机将短暂离线。')) return;
          submitOp(agent, op, { host_id: host }, {});
        } else if (op === 'refresh') {
          submitOp(agent, op, { host_id: host }, {});
        }
      };
    });
    el.querySelectorAll('[data-gpu-revoke]').forEach(function (b) {
      b.onclick = function () {
        if (!window.confirm('确认撤销该 GPU 网关？撤销后其控制请求将被拒绝。')) return;
        apiCall('/api/gpu-control/gateways/' + encodeURIComponent(b.getAttribute('data-gpu-revoke')) + '/revoke', 'POST', {}).then(refresh).catch(showError);
      };
    });
    el.querySelectorAll('[data-gpu-op-detail]').forEach(function (b) {
      b.onclick = function () { openDetail(b.getAttribute('data-gpu-op-detail')); };
    });
    el.querySelectorAll('[data-gpu-op-cancel]').forEach(function (b) {
      b.onclick = function () {
        apiCall('/api/gpu-control/operations/' + encodeURIComponent(b.getAttribute('data-gpu-op-cancel')) + '/cancel', 'POST', {}).then(refresh).catch(showError);
      };
    });
  }

  function openDetail(id) {
    apiCall('/api/gpu-control/operations/' + encodeURIComponent(id)).then(function (res) {
      var op = res.operation || {};
      document.getElementById('gpuOpDetailTitle').textContent = 'GPU 任务详情 · ' + (op.action || '');
      document.getElementById('gpuOpDetailMeta').textContent = '状态 ' + (op.state || '-') +
        (op.error_code ? ' ｜ ' + op.error_code : '') + ' ｜ 创建 ' + fmtStamp(op.created_at_ts) + ' ｜ 结束 ' + fmtStamp(op.ended_at_ts);
      var rows = (op.results || []).map(function (r) {
        return '<div class="gpu-op-detail-row"><b>' + esc(r.status) + '</b> ' + esc(r.code || '') + ' ' + esc(r.message || '') +
          '<br><span class="stat-label">' + esc(r.target_key || '') + '</span></div>';
      }).join('') || '<p class="stat-label">暂无逐目标结果</p>';
      document.getElementById('gpuOpDetailBody').innerHTML = rows;
      document.getElementById('gpuOpDetail').classList.remove('hidden');
    }).catch(showError);
  }

  function openSettings() {
    var s = (state.overview && state.overview.settings) || {};
    document.getElementById('gpuSetEnabled').checked = !!s.enabled;
    document.getElementById('gpuSetTuning').checked = !!s.tuning_enabled;
    document.getElementById('gpuSetReboot').checked = !!s.host_reboot_enabled;
    document.getElementById('gpuSettingsModal').classList.remove('hidden');
  }

  function initOnce() {
    var btn = document.getElementById('gpuRefreshBtn');
    if (btn) btn.onclick = function () { refresh(); };
    var en = document.getElementById('gpuOpenEnroll');
    if (en) en.onclick = function () {
      document.getElementById('gpuEnrollToken').value = '';
      document.getElementById('gpuEnrollModal').classList.remove('hidden');
    };
    var enClose = document.getElementById('gpuEnrollClose');
    if (enClose) enClose.onclick = function () { document.getElementById('gpuEnrollModal').classList.add('hidden'); };
    var gen = document.getElementById('gpuEnrollGenerate');
    if (gen) gen.onclick = function () {
      apiCall('/api/gpu-control/gateways/enroll-token', 'POST', { ttl_sec: 600 }).then(function (res) {
        var input = document.getElementById('gpuEnrollToken');
        input.value = res.token || '';
        if (input.select) input.select();
      }).catch(showError);
    };
    var st = document.getElementById('gpuOpenSettings');
    if (st) st.onclick = openSettings;
    var stClose = document.getElementById('gpuSettingsClose');
    if (stClose) stClose.onclick = function () { document.getElementById('gpuSettingsModal').classList.add('hidden'); };
    var save = document.getElementById('gpuSettingsSave');
    if (save) save.onclick = function () {
      apiCall('/api/gpu-control/settings', 'POST', {
        enabled: document.getElementById('gpuSetEnabled').checked,
        tuning_enabled: document.getElementById('gpuSetTuning').checked,
        host_reboot_enabled: document.getElementById('gpuSetReboot').checked
      }).then(function () {
        document.getElementById('gpuSettingsModal').classList.add('hidden');
        return refresh();
      }).catch(showError);
    };
    var dc = document.getElementById('gpuOpDetailClose');
    if (dc) dc.onclick = function () { document.getElementById('gpuOpDetail').classList.add('hidden'); };
  }

  function refresh() {
    if (!root()) return Promise.resolve();
    return Promise.all([
      apiCall('/api/gpu-control/overview'),
      apiCall('/api/gpu-control/hosts'),
      apiCall('/api/gpu-control/operations?page_size=30'),
      apiCall('/api/gpu-control/templates')
    ]).then(function (out) {
      state.overview = out[0].overview;
      state.hosts = out[1].hosts || [];
      state.operations = out[2].operations || [];
      state.templates = out[3].templates || [];
      render();
    }).catch(showError);
  }

  initOnce();
  setInterval(function () {
    var tab = document.getElementById('tab-gpu-management');
    if (tab && !tab.classList.contains('hidden')) refresh();
  }, 10000);
  window.AeroGPUControl = { refresh: refresh, render: render, esc: esc, fmtStamp: fmtStamp };
})();
