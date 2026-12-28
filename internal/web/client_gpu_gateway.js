/* AeroTunnel 客户端本地 GPU 网关面板（原生 JS，无外部依赖）。
 * 安全约定：所有插入 DOM 的文本必须经 esc()；模板密码与主机令牌只写不回显，
 * 仅保存在本机 data 目录（0600），不上传服务端。 */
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
    return window.AeroClient.api(path, method || 'GET', body === undefined ? null : body);
  }
  function toastMsg(msg, isErr) {
    if (window.AeroClient && typeof window.AeroClient.toast === 'function') {
      try { window.AeroClient.toast(msg, !!isErr); } catch (e) {}
    }
  }
  var root = null;
  function ensureRoot() {
    if (root) return root;
    root = document.getElementById('gpuGatewayPanel');
    return root;
  }
  function showError(e) {
    var el = ensureRoot();
    if (!el) return;
    var box = el.querySelector('.gpu-gw-error');
    if (!box) { box = document.createElement('div'); box.className = 'gpu-gw-error'; el.insertBefore(box, el.firstChild); }
    box.textContent = (e && e.message) ? e.message : String(e);
  }
  function renderStatus(st) {
    var el = ensureRoot();
    if (!el || !st) return;
    var hosts = (st.hosts || []).map(function (h) {
      return '<tr><td data-label="主机"><span class="gpu-gw-val">' + esc(h.display_name || h.hostname || h.host_id) + '</span></td><td data-label="地址"><span class="gpu-gw-val">' + esc(h.addr) + '</span></td><td data-label="状态"><span class="gpu-gw-val">' +
        (h.online ? '在线' : '离线') + '</span></td><td data-label="错误"><span class="gpu-gw-val">' + esc(h.last_error || '') + '</span></td><td data-label="最近在线"><span class="gpu-gw-val">' + esc(fmtStamp(h.last_seen_ts)) +
        '</span></td><td data-label="操作"><span class="gpu-gw-val"><button class="btn-sm" data-gpu-host-test="' + esc(h.host_id) + '">测试</button> ' +
        '<button class="btn-sm" data-gpu-host-del="' + esc(h.host_id) + '">删除</button></span></td></tr>';
    }).join('');
    var tpls = (st.templates || []).map(function (t) {
      return '<tr><td data-label="ID"><span class="gpu-gw-val nums">' + esc(t.template_id) + '</span></td><td data-label="名称"><span class="gpu-gw-val">' + esc(t.name) + '</span></td><td data-label="软件"><span class="gpu-gw-val">' + esc(t.miner_kind) + '</span></td><td data-label="币种"><span class="gpu-gw-val">' +
        esc(t.coin || '') + '</span></td><td data-label="算法"><span class="gpu-gw-val">' + esc(t.algo || '') + '</span></td><td data-label="脱敏矿池"><span class="gpu-gw-val">' + esc((t.pool_hosts || []).join(', ')) + '</span></td><td data-label="密码"><span class="gpu-gw-val">' + (t.has_pass ? '已设置' : '未设置') +
        '</span></td><td data-label="操作"><span class="gpu-gw-val"><button class="btn-sm" data-gpu-tpl-del="' + esc(t.template_id) + '">删除</button></span></td></tr>';
    }).join('');
    el.innerHTML =
      '<div class="gpu-gw-status">' +
      '<p class="stat-label">纳管：' + (st.enrolled ? esc((st.site_name || '') + ' / ' + (st.agent_id || '')) : '未纳管') +
      ' ｜ 网关：' + (st.enabled ? '已启用' : '已关闭') + ' ｜ 最近同步：' + esc(fmtStamp(st.last_sync_ts)) +
      (st.last_error ? ' ｜ 最近错误：' + esc(st.last_error) : '') + '</p>' +
      (st.enrolled
        ? '<div class="gpu-gw-switches">' +
          '<label><input type="checkbox" id="gpuGwEnabled"' + (st.enabled ? ' checked' : '') + '><span>启用 GPU 网关</span></label>' +
          '<label><input type="checkbox" id="gpuGwTuning"' + (st.allow_tuning ? ' checked' : '') + '><span>允许 GPU 调参（本地开关）</span></label>' +
          '<label><input type="checkbox" id="gpuGwReboot"' + (st.allow_host_reboot ? ' checked' : '') + '><span>允许重启 GPU 主机（本地开关）</span></label>' +
          '<label><span>轮询间隔</span> <input type="number" id="gpuGwPoll" min="5" max="60" value="' + esc(st.poll_interval_sec || 10) + '"> <span>秒</span></label>' +
          '<button class="btn-sm" id="gpuGwUnenroll">解除纳管</button>' +
          '</div>'
        : '<div class="gpu-gw-form"><input id="gpuGwEnrollToken" placeholder="粘贴服务端生成的一次性 GPU 网关接入码" style="min-width:260px;flex:1">' +
          '<button class="btn-primary btn-sm" id="gpuGwEnrollBtn">纳管 GPU 网关</button></div>') +
      '</div>' +
      '<h4>配对主机</h4><div class="gpu-gw-table-wrap"><table><thead><tr><th>主机</th><th>地址</th><th>状态</th><th>错误</th><th>最近在线</th><th>操作</th></tr></thead><tbody>' +
      (hosts || '<tr><td colspan="6">尚未配对 GPU 主机</td></tr>') +
      '</tbody></table></div>' +
      '<div class="gpu-gw-form">' +
      '<input id="gpuHostAddr" placeholder="主机地址 IP:端口（默认 43600）">' +
      '<input id="gpuHostToken" type="password" autocomplete="off" placeholder="主机共享令牌（只写不回显）">' +
      '<input id="gpuHostName" placeholder="显示名称（可选）">' +
      '<button class="btn-sm" id="gpuHostAdd">添加并测试主机</button></div>' +
      '<h4>本地模板（自身不会上传服务端）</h4><div class="gpu-gw-table-wrap"><table><thead><tr><th>ID</th><th>名称</th><th>软件</th><th>币种</th><th>算法</th><th>脱敏矿池</th><th>密码</th><th>操作</th></tr></thead><tbody>' +
      (tpls || '<tr><td colspan="8">暂无模板</td></tr>') +
      '</tbody></table></div>' +
      '<div class="gpu-gw-form">' +
      '<input id="gpuTplName" placeholder="模板名称">' +
      '<select id="gpuTplKind"><option value="xmrig">XMRig</option><option value="srb">SRBMiner-MULTI</option></select>' +
      '<input id="gpuTplCoin" placeholder="币种，如 XMR" style="width:100px">' +
      '<input id="gpuTplAlgo" placeholder="算法，如 rx/0" style="width:110px">' +
      '<select id="gpuTplBackend"><option value="">GPU 后端自动</option><option value="cuda">CUDA</option><option value="opencl">OpenCL</option><option value="cpu">CPU</option></select>' +
      '</div><div class="gpu-gw-form">' +
      '<input id="gpuTplUrl" placeholder="矿池地址 stratum+tcp://host:port" style="min-width:240px">' +
      '<input id="gpuTplUser" placeholder="钱包 / 用户名">' +
      '<input id="gpuTplPass" type="password" autocomplete="off" placeholder="矿池密码（只写不回显）">' +
      '<button class="btn-sm" id="gpuTplSave">保存本地模板</button></div>';
    bindActions(el);
  }
  function bindActions(el) {
    var en = el.querySelector('#gpuGwEnabled');
    if (en) en.onchange = function () { apiCall('/api/gpu-gateway/enabled', 'POST', { enabled: en.checked }).then(refresh).catch(showError); };
    var tu = el.querySelector('#gpuGwTuning');
    if (tu) tu.onchange = function () { apiCall('/api/gpu-gateway/tuning-enabled', 'POST', { enabled: tu.checked }).then(refresh).catch(showError); };
    var rb = el.querySelector('#gpuGwReboot');
    if (rb) rb.onchange = function () { apiCall('/api/gpu-gateway/host-reboot-enabled', 'POST', { enabled: rb.checked }).then(refresh).catch(showError); };
    var po = el.querySelector('#gpuGwPoll');
    if (po) po.onchange = function () { apiCall('/api/gpu-gateway/poll-interval', 'POST', { seconds: Number(po.value) }).then(refresh).catch(showError); };
    var un = el.querySelector('#gpuGwUnenroll');
    if (un) un.onclick = function () {
      if (!window.confirm('确认解除 GPU 网关纳管？本地模板和主机配对会保留。')) return;
      apiCall('/api/gpu-gateway/unenroll', 'POST', {}).then(refresh).catch(showError);
    };
    var eb = el.querySelector('#gpuGwEnrollBtn');
    if (eb) eb.onclick = function () {
      apiCall('/api/gpu-gateway/enroll', 'POST', { token: el.querySelector('#gpuGwEnrollToken').value.trim() }).then(function () {
        toastMsg('GPU 网关纳管成功');
        return refresh();
      }).catch(showError);
    };
    var ha = el.querySelector('#gpuHostAdd');
    if (ha) ha.onclick = function () {
      apiCall('/api/gpu-gateway/hosts', 'POST', {
        addr: el.querySelector('#gpuHostAddr').value.trim(),
        token: el.querySelector('#gpuHostToken').value.trim(),
        display_name: el.querySelector('#gpuHostName').value.trim()
      }).then(function () { toastMsg('GPU 主机已配对'); return refresh(); }).catch(showError);
    };
    var ts = el.querySelector('#gpuTplSave');
    if (ts) ts.onclick = function () {
      apiCall('/api/gpu-gateway/templates', 'POST', {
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
      }).then(function () { toastMsg('本地模板已保存'); return refresh(); }).catch(showError);
    };
    el.querySelectorAll('[data-gpu-host-test]').forEach(function (b) {
      b.onclick = function () { apiCall('/api/gpu-gateway/hosts/test', 'POST', { host_id: b.getAttribute('data-gpu-host-test') }).then(refresh).catch(showError); };
    });
    el.querySelectorAll('[data-gpu-host-del]').forEach(function (b) {
      b.onclick = function () { apiCall('/api/gpu-gateway/hosts/delete', 'POST', { host_id: b.getAttribute('data-gpu-host-del') }).then(refresh).catch(showError); };
    });
    el.querySelectorAll('[data-gpu-tpl-del]').forEach(function (b) {
      b.onclick = function () { apiCall('/api/gpu-gateway/templates/delete', 'POST', { template_id: b.getAttribute('data-gpu-tpl-del') }).then(refresh).catch(showError); };
    });
  }
  function refresh() {
    if (!ensureRoot()) return Promise.resolve();
    if (!window.AeroClient) return Promise.resolve();
    return apiCall('/api/gpu-gateway/status').then(function (res) { renderStatus(res && res.status); }).catch(showError);
  }
  window.AeroGPUGateway = { refresh: refresh, renderStatus: renderStatus, esc: esc, fmtStamp: fmtStamp };
  setInterval(function () {
    var m = document.getElementById('gpuGatewayMount');
    if (m && !m.classList.contains('hidden')) refresh();
  }, 10000);
})();
