/* AeroTunnel 客户端本地 GPU 网关 + 内嵌本机 GPU 主机面板（原生 JS，无外部依赖）。
 * 安全约定：所有插入 DOM 的文本必须经 esc()；模板密码、本机 Agent 令牌只写不回显，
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
  var root = null;
  var gatewayStatus = null;
  var nodeStatus = null;
  var nodeDraft = null;
  var nodeDraftDirty = false;
  var discoveredHosts = null;
  var scanBusy = false;
  var pairState = null;
  var pairPollSeq = 0;
  var minerForm = null;
  var templateEdit = null;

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
    var el = ensureRoot();
    if (!el) return;
    var box = el.querySelector('.gpu-gw-error');
    if (!box) { box = document.createElement('div'); box.className = 'gpu-gw-error'; el.insertBefore(box, el.firstChild); }
    box.textContent = (e && e.message) ? e.message : String(e);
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
      // Node name/listen live in nodeDraft and survive polling; all other
      // free-text fields (miner form, template form, enrollment/manual host)
      // pause auto-refresh so a 3s poll cannot wipe what the user is typing.
      if (f.id === 'gpuNodeDisp' || f.id === 'gpuNodeListen') continue;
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
  function shortMinersSummary(list) {
    if (!list || !list.length) return '尚未配置矿工实例';
    return list.length + ' 个矿工实例';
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
        if (ch === quote) {
          quote = '';
        } else {
          cur += ch;
        }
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
    if (!list || !list.length) return '<tr><td colspan="5">尚未配置矿工实例（点击下方添加 SRBMiner-MULTI 或 XMRig）</td></tr>';
    return list.map(function (m, idx) {
      var editing = minerForm && minerForm.editIndex === idx;
      return '<tr' + (editing ? ' class="gpu-row-editing"' : '') + '><td data-label="ID"><span class="gpu-gw-val mono">' + esc(m.miner_id) + '</span></td>' +
        '<td data-label="类型"><span class="gpu-gw-val">' + esc(m.kind === 'srb' ? 'SRBMiner-MULTI' : 'XMRig') + '</span></td>' +
        '<td data-label="名称"><span class="gpu-gw-val">' + esc(m.name || '-') + '</span></td>' +
        '<td data-label="程序"><span class="gpu-gw-val mono">' + esc(m.exe_path || '-') + '</span></td>' +
        '<td data-label="操作"><span class="gpu-gw-val"><button type="button" class="btn-sm" data-node-miner-edit="' + idx + '">' + (editing ? '编辑中' : '编辑') + '</button> ' +
        '<button type="button" class="btn-sm" data-node-miner-del="' + idx + '">删除</button></span></td></tr>';
    }).join('');
  }
  var activeRole = null;
  function effectiveRole() {
    if (activeRole === 'gateway' || activeRole === 'node') return activeRole;
    if (nodeStatus && nodeStatus.enabled && !(gatewayStatus && gatewayStatus.enabled)) return 'node';
    return 'gateway';
  }
  function roleTabState() {
    var gwText = '读取中';
    if (gatewayStatus) {
      gwText = !gatewayStatus.enrolled ? '未纳管' : (gatewayStatus.enabled ? '已启用' : '已纳管未启用');
      if (gatewayStatus.enrolled) gwText += ' · ' + ((gatewayStatus.hosts || []).length) + ' 台主机';
    }
    var nodeText = '读取中';
    if (nodeStatus) {
      nodeText = nodeStatus.enabled ? (nodeStatus.running ? '运行中' : '已启用未运行') : '未启用';
      if (nodeStatus.enabled) nodeText += ' · ' + ((nodeStatus.miners || []).length) + ' 个矿工实例';
    }
    return { gw: gwText, node: nodeText };
  }
  function renderRoleTabs() {
    var role = effectiveRole();
    var st = roleTabState();
    return '<div class="gpu-role-tabs" role="tablist" aria-label="GPU 角色">' +
      '<button type="button" role="tab" aria-selected="' + (role === 'gateway' ? 'true' : 'false') + '" class="gpu-role-tab' + (role === 'gateway' ? ' active' : '') + '" data-gpu-role-tab="gateway">' +
        '<span class="gpu-role-tab-title">站点网关 <span class="gpu-role-tag">管理端</span></span>' +
        '<span class="gpu-role-tab-sub">纳管服务端 · 保存矿池模板 · 扫描并配对 GPU 主机</span>' +
        '<span class="gpu-role-tab-state">' + esc(st.gw) + '</span>' +
      '</button>' +
      '<button type="button" role="tab" aria-selected="' + (role === 'node' ? 'true' : 'false') + '" class="gpu-role-tab' + (role === 'node' ? ' active' : '') + '" data-gpu-role-tab="node">' +
        '<span class="gpu-role-tab-title">GPU 主机 <span class="gpu-role-tag">本机显卡</span></span>' +
        '<span class="gpu-role-tab-sub">本机有独立显卡时启用 · 配置矿工实例 · 被网关管理</span>' +
        '<span class="gpu-role-tab-state">' + esc(st.node) + '</span>' +
      '</button></div>';
  }
  function renderRoleHint(role) {
    if (role === 'gateway') {
      return '<div class="gpu-role-hint"><b>站点网关（管理端）</b>：负责接入服务端、集中保存模板、扫描/配对主机和下发任务。只做网关的电脑不需要开启「GPU 主机」。' +
        '实际查看 GPU 遥测、启停矿工、切换模板、调参和重启主机，请登录服务端后台「矿场管理 → Windows GPU 主机」操作。</div>';
    }
    return '<div class="gpu-role-hint"><b>GPU 主机（本机显卡）</b>：只有带独立显卡、要跑矿工并被网关管理的电脑才需要开启；本机同时是网关时会自动登记，独立主机由网关扫描配对。' +
      '在这里添加矿工实例并保存，服务端下一轮同步后即可看到主机能力和管理操作。</div>';
  }
  function renderLocalNode(st) {
    var s = st || {};
    var d = nodeDraft || draftFromNode(s);
    var remaining = 0;
    if (s.pairing_window_until_ts) remaining = Math.max(0, Math.round(Number(s.pairing_window_until_ts) - Date.now() / 1000));
    var statusText = s.enabled
      ? (s.running ? '运行中 · ' + (s.listen || '') + (s.host_id ? ' · 主机 ID ' + s.host_id : '') : '已启用但未运行')
      : '未启用';
    var pairWindowLabel = remaining > 0 ? '配对窗口开启中 · 点击关闭' : '开启 2 分钟配对窗口（新网关免确认）';
    var mf = ensureMinerForm();
    var editingMiner = mf.editIndex >= 0;
    return '<div class="gpu-node-card">' +
      '<div class="gpu-node-head"><div><div class="gpu-node-title">本机 GPU 主机（内嵌 Agent）</div>' +
      '<div class="stat-label">本机有独立显卡时启用；启用后本机作为 GPU 主机上报显卡/矿工，由网关统一纳管，无需另装 gpu-agent。</div></div>' +
      '<label class="gpu-node-enable"><input type="checkbox" id="gpuNodeEnabled"' + (s.enabled ? ' checked' : '') + '><span>启用本机 GPU 主机</span></label></div>' +
      '<p class="stat-label gpu-node-state">状态：' + esc(statusText) + (s.last_error ? ' ｜ 错误：' + esc(s.last_error) : '') + '</p>' +
      (s.pending_pairings && s.pending_pairings.length ? renderPendingPairings(s) : '') +
      '<div class="gpu-gw-switches">' +
        '<label><span>显示名称</span> <input id="gpuNodeDisp" value="' + esc(d.display_name || '') + '" placeholder="本机 GPU 主机" maxlength="64"></label>' +
        '<label><span>监听</span> <input id="gpuNodeListen" value="' + esc(d.listen || '') + '" placeholder="0.0.0.0:43600" class="mono"></label>' +
        '<label><input type="checkbox" id="gpuNodeAllowTuning"' + (d.allow_tuning ? ' checked' : '') + '><span>允许本机调参</span></label>' +
        '<label><input type="checkbox" id="gpuNodeAllowReboot"' + (d.allow_host_reboot ? ' checked' : '') + '><span>允许本机重启</span></label>' +
        '<button type="button" class="btn-sm" id="gpuNodeSaveCfg">保存本机配置</button>' +
        '<button type="button" class="btn-sm" id="gpuNodePairWindow">' + esc(pairWindowLabel) + '</button>' +
      '</div>' +
      '<details class="gpu-node-miners" open><summary>本机矿工实例（' + esc(shortMinersSummary(d.miners)) + '）</summary>' +
      '<div class="gpu-gw-table-wrap"><table><thead><tr><th>ID</th><th>类型</th><th>名称</th><th>程序</th><th>操作</th></tr></thead><tbody>' + renderMinerRows(d.miners) + '</tbody></table></div>' +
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
        '<button type="button" class="btn-sm" id="gpuNodeMinerAdd">' + (editingMiner ? '更新矿工实例' : '添加矿工实例') + '</button>' +
        (editingMiner ? '<button type="button" class="btn-sm" id="gpuNodeMinerCancel">取消编辑</button>' : '') +
      '</div></details></div>';
  }
  function renderGateway(st) {
    var hosts = (st.hosts || []).map(function (h) {
      var localTag = h.local ? '<span class="badge b-blue">本机</span> ' : '';
      return '<tr><td data-label="主机"><span class="gpu-gw-val">' + localTag + esc(h.display_name || h.hostname || h.host_id) + '</span></td><td data-label="地址"><span class="gpu-gw-val">' + esc(h.addr) + '</span></td><td data-label="状态"><span class="gpu-gw-val">' +
        (h.online ? '在线' : '离线') + '</span></td><td data-label="错误"><span class="gpu-gw-val">' + esc(h.last_error || '') + '</span></td><td data-label="最近在线"><span class="gpu-gw-val">' + esc(fmtStamp(h.last_seen_ts)) +
        '</span></td><td data-label="操作"><span class="gpu-gw-val"><button class="btn-sm" data-gpu-host-test="' + esc(h.host_id) + '">测试</button> ' +
        (h.local ? '<span class="gpu-node-muted">自动登记</span>' : '<button class="btn-sm" data-gpu-host-del="' + esc(h.host_id) + '">删除</button>') + '</span></td></tr>';
    }).join('');
    var tpls = (st.templates || []).map(function (t) {
      var editingTpl = templateEdit && templateEdit.template_id === t.template_id;
      return '<tr' + (editingTpl ? ' class="gpu-row-editing"' : '') + '><td data-label="ID"><span class="gpu-gw-val nums">' + esc(t.template_id) + '</span></td><td data-label="名称"><span class="gpu-gw-val">' + esc(t.name) + '</span></td><td data-label="软件"><span class="gpu-gw-val">' + esc(t.miner_kind) + '</span></td><td data-label="币种"><span class="gpu-gw-val">' +
        esc(t.coin || '') + '</span></td><td data-label="算法"><span class="gpu-gw-val">' + esc(t.algo || '') + '</span></td><td data-label="脱敏矿池"><span class="gpu-gw-val">' + esc((t.pool_hosts || []).join(', ')) + '</span></td><td data-label="密码"><span class="gpu-gw-val">' + (t.has_pass ? '已设置' : '未设置') +
        '</span></td><td data-label="操作"><span class="gpu-gw-val"><button type="button" class="btn-sm" data-gpu-tpl-edit="' + esc(t.template_id) + '">' + (editingTpl ? '编辑中' : '编辑') + '</button> ' +
        '<button class="btn-sm" data-gpu-tpl-del="' + esc(t.template_id) + '">删除</button></span></td></tr>';
    }).join('');
    var scanHtml = '';
    if (scanBusy) {
      scanHtml = '<div class="gpu-gw-scanhint">正在扫描局域网 43600 端口上的客户端 GPU 主机…</div>';
    } else if (discoveredHosts !== null) {
      if (!discoveredHosts.length) {
        scanHtml = '<div class="gpu-gw-scanhint">未发现可自动配对的 GPU 主机（确认对方已安装并运行 AeroTunnel 客户端、启用「本机 GPU 主机」，并放行 TCP 43600）。</div>';
      } else {
        var rows = discoveredHosts.map(function (h) {
          var action = h.paired
            ? '<span class="gpu-node-muted">已配对</span>'
            : '<button type="button" class="btn-primary btn-sm" data-gpu-pair="' + esc(h.addr) + '" data-gpu-pair-name="' + esc(h.display_name || '') + '">配对</button>';
          var openTag = h.pairing_open ? '<span class="badge b-green">配对窗口开启</span>' : '<span class="badge b-gray">需主机确认</span>';
          return '<tr><td data-label="主机"><span class="gpu-gw-val">' + esc(h.display_name || h.host_id) + '</span></td><td data-label="地址"><span class="gpu-gw-val mono">' + esc(h.addr) + '</span></td><td data-label="状态"><span class="gpu-gw-val">' + openTag + '</span></td><td data-label="操作"><span class="gpu-gw-val">' + action + '</span></td></tr>';
        }).join('');
        scanHtml = '<div class="gpu-gw-table-wrap"><table><thead><tr><th>主机</th><th>地址</th><th>状态</th><th>操作</th></tr></thead><tbody>' + rows + '</tbody></table></div>';
      }
    }
    var pairHtml = '';
    if (pairState) {
      if (pairState.state === 'waiting') {
        var codeText = pairState.code ? '请在主机客户端「本机 GPU 主机」页面核对配对码 <b class="mono gpu-node-paircode">' + esc(pairState.code) + '</b> 并点击允许；若主机已开启配对窗口会自动通过。' : '正在向主机发起配对请求…';
        pairHtml = '<div class="gpu-gw-pairbox">配对 ' + esc(pairState.addr || '') + '：' + codeText + '</div>';
      } else if (pairState.state === 'failed') {
        pairHtml = '<div class="gpu-gw-pairbox gpu-gw-pairbox-err">配对失败：' + esc(pairState.error || '未知错误') + '</div>';
      } else if (pairState.state === 'paired') {
        pairHtml = '<div class="gpu-gw-pairbox gpu-gw-pairbox-ok">配对成功：' + esc(pairState.addr || '') + '</div>';
      }
    }
    return '<div class="gpu-gw-status">' +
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
      '<h4>配对主机</h4>' +
      '<div class="gpu-gw-scanrow"><button type="button" class="btn-primary btn-sm" id="gpuScanBtn"' + (scanBusy ? ' disabled' : '') + '>' + (scanBusy ? '扫描中…' : '扫描局域网 GPU 主机') + '</button>' +
      '<span class="stat-label">自动发现启用了「本机 GPU 主机」的客户端（TCP 43600）</span></div>' +
      pairHtml + scanHtml +
      '<div class="gpu-gw-table-wrap"><table><thead><tr><th>主机</th><th>地址</th><th>状态</th><th>错误</th><th>最近在线</th><th>操作</th></tr></thead><tbody>' +
      (hosts || '<tr><td colspan="6">尚未配对 GPU 主机</td></tr>') +
      '</tbody></table></div>' +
      '<details class="gpu-gw-manual"><summary>手动添加主机（兼容独立 gpu-agent.exe / 固定令牌）</summary>' +
      '<div class="gpu-gw-form">' +
      '<input id="gpuHostAddr" placeholder="主机地址 IP:端口（默认 43600）">' +
      '<input id="gpuHostToken" type="password" autocomplete="off" placeholder="主机共享令牌（只写不回显）">' +
      '<input id="gpuHostName" placeholder="显示名称（可选）">' +
      '<button class="btn-sm" id="gpuHostAdd">添加并测试主机</button></div></details>' +
      '<h4>本地模板（自身不会上传服务端）</h4><div class="gpu-gw-table-wrap"><table><thead><tr><th>ID</th><th>名称</th><th>软件</th><th>币种</th><th>算法</th><th>脱敏矿池</th><th>密码</th><th>操作</th></tr></thead><tbody>' +
      (tpls || '<tr><td colspan="8">暂无模板</td></tr>') +
      '</tbody></table></div>' +
      (templateEdit ? '<div class="gpu-edit-hint">正在编辑本地模板 <b class="mono">' + esc(templateEdit.template_id) + '</b>：矿池地址、钱包/用户名、密码不会回显，留空保持原值，填写则覆盖；未编辑的其余备用矿池会保留。</div>' : '') +
      '<div class="gpu-gw-form">' +
      '<input id="gpuTplName" value="' + esc(templateEdit ? templateEdit.name : '') + '" placeholder="模板名称">' +
      '<select id="gpuTplKind"><option value="xmrig"' + (templateEdit && templateEdit.miner_kind === 'xmrig' ? ' selected' : '') + '>XMRig</option><option value="srb"' + (templateEdit && templateEdit.miner_kind === 'srb' ? ' selected' : '') + '>SRBMiner-MULTI</option></select>' +
      '<input id="gpuTplCoin" value="' + esc(templateEdit ? templateEdit.coin : '') + '" placeholder="币种，如 XMR" style="width:100px">' +
      '<input id="gpuTplAlgo" value="' + esc(templateEdit ? templateEdit.algo : '') + '" placeholder="算法，如 rx/0" style="width:110px">' +
      '<select id="gpuTplBackend"><option value="">GPU 后端自动</option><option value="cuda"' + (templateEdit && templateEdit.gpu_backend === 'cuda' ? ' selected' : '') + '>CUDA</option><option value="opencl"' + (templateEdit && templateEdit.gpu_backend === 'opencl' ? ' selected' : '') + '>OpenCL</option><option value="cpu"' + (templateEdit && templateEdit.gpu_backend === 'cpu' ? ' selected' : '') + '>CPU</option><option value="hip"' + (templateEdit && templateEdit.gpu_backend === 'hip' ? ' selected' : '') + '>HIP</option></select>' +
      '</div><div class="gpu-gw-form">' +
      '<input id="gpuTplUrl" placeholder="' + esc(templateEdit ? ('矿池地址（留空保持原值' + (templateEdit.pool_host ? '：' + templateEdit.pool_host : '') + '）') : '矿池地址 stratum+tcp://host:port') + '" style="min-width:240px">' +
      '<input id="gpuTplUser" placeholder="' + esc(templateEdit ? ('钱包 / 用户名（留空保持原值' + (templateEdit.user_masked ? '：' + templateEdit.user_masked : '') + '）') : '钱包 / 用户名') + '">' +
      '<input id="gpuTplPass" type="password" autocomplete="off" placeholder="' + esc(templateEdit ? (templateEdit.has_pass ? '矿池密码（已设置，留空保持原值；填写则覆盖）' : '矿池密码（留空保持原值；填写则覆盖）') : '矿池密码（只写不回显）') + '">' +
      '<button class="btn-sm" id="gpuTplSave">' + (templateEdit ? '更新本地模板' : '保存本地模板') + '</button>' +
      (templateEdit ? '<button type="button" class="btn-sm" id="gpuTplCancel">取消编辑</button>' : '') + '</div>';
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
      ? '配对窗口开启中（剩余 ' + remaining + ' 秒）· 点击关闭'
      : '开启 2 分钟配对窗口（新网关免确认）';
  }
  function render() {
    var el = ensureRoot();
    if (!el) return;
    if (!nodeDraft) nodeDraft = draftFromNode(nodeStatus || {});
    if (!nodeDraftDirty && nodeStatus) nodeDraft = draftFromNode(nodeStatus);
    var role = effectiveRole();
    var body = '';
    if (role === 'gateway') {
      body = gatewayStatus ? renderGateway(gatewayStatus) : '<p class="stat-label">正在读取站点网关状态…</p>';
    } else {
      body = nodeStatus ? renderLocalNode(nodeStatus) : '<p class="stat-label">正在读取本机 GPU 主机状态…</p>';
    }
    var html = renderRoleTabs() + renderRoleHint(role) + body;
    // Polling must not rebuild the whole panel every 3s: only replace the DOM
    // when data/role actually changed, and update the pairing countdown in
    // place so unsaved form input, dropdowns and scroll position stay stable.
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
            refresh(true);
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
  function bindActions(el) {
    el.querySelectorAll('[data-gpu-role-tab]').forEach(function (b) {
      b.onclick = function () {
        var next = b.getAttribute('data-gpu-role-tab');
        if (next !== 'gateway' && next !== 'node') return;
        if (effectiveRole() === 'node') syncDraftFromDom(el);
        syncMinerFormFromDom(el);
        syncTemplateFormFromDom(el);
        activeRole = next;
        render();
      };
    });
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
    if (minerCancel) minerCancel.onclick = function () {
      minerForm = emptyMinerForm();
      render();
    };
    el.querySelectorAll('[data-node-miner-del]').forEach(function (b) {
      b.onclick = function () {
        syncDraftFromDom(el);
        syncMinerFormFromDom(el);
        var idx = Number(b.getAttribute('data-node-miner-del'));
        if (!nodeDraft || isNaN(idx) || idx < 0 || idx >= nodeDraft.miners.length) return;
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
    var en = el.querySelector('#gpuGwEnabled');
    if (en) en.onchange = function () { apiCall('/api/gpu-gateway/enabled', 'POST', { enabled: en.checked }).then(function () { return refresh(true); }).catch(showError); };
    var tu = el.querySelector('#gpuGwTuning');
    if (tu) tu.onchange = function () { apiCall('/api/gpu-gateway/tuning-enabled', 'POST', { enabled: tu.checked }).then(function () { return refresh(true); }).catch(showError); };
    var rb = el.querySelector('#gpuGwReboot');
    if (rb) rb.onchange = function () { apiCall('/api/gpu-gateway/host-reboot-enabled', 'POST', { enabled: rb.checked }).then(function () { return refresh(true); }).catch(showError); };
    var po = el.querySelector('#gpuGwPoll');
    if (po) po.onchange = function () { apiCall('/api/gpu-gateway/poll-interval', 'POST', { seconds: Number(po.value) }).then(function () { return refresh(true); }).catch(showError); };
    var un = el.querySelector('#gpuGwUnenroll');
    if (un) un.onclick = function () {
      if (!window.confirm('确认解除 GPU 网关纳管？本地模板和主机配对会保留。')) return;
      apiCall('/api/gpu-gateway/unenroll', 'POST', {}).then(function () { return refresh(true); }).catch(showError);
    };
    var eb = el.querySelector('#gpuGwEnrollBtn');
    if (eb) eb.onclick = function () {
      apiCall('/api/gpu-gateway/enroll', 'POST', { token: el.querySelector('#gpuGwEnrollToken').value.trim() }).then(function () {
        toastMsg('GPU 网关纳管成功');
        return refresh(true);
      }).catch(showError);
    };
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
      }).then(function () { toastMsg('GPU 主机已配对'); return refresh(true); }).catch(showError);
    };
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
    if (tc) tc.onclick = function () {
      templateEdit = null;
      render();
    };
    el.querySelectorAll('[data-gpu-host-test]').forEach(function (b) {
      b.onclick = function () { apiCall('/api/gpu-gateway/hosts/test', 'POST', { host_id: b.getAttribute('data-gpu-host-test') }).then(function () { return refresh(true); }).catch(showError); };
    });
    el.querySelectorAll('[data-gpu-host-del]').forEach(function (b) {
      b.onclick = function () { apiCall('/api/gpu-gateway/hosts/delete', 'POST', { host_id: b.getAttribute('data-gpu-host-del') }).then(function () { return refresh(true); }).catch(showError); };
    });
    el.querySelectorAll('[data-gpu-tpl-del]').forEach(function (b) {
      b.onclick = function () {
        var delId = b.getAttribute('data-gpu-tpl-del');
        if (templateEdit && templateEdit.template_id === delId) templateEdit = null;
        apiCall('/api/gpu-gateway/templates/delete', 'POST', { template_id: delId }).then(function () { return refresh(true); }).catch(showError);
      };
    });
  }
  function refresh(force) {
    var el = ensureRoot();
    if (!el) return Promise.resolve();
    if (!window.AeroClient) return Promise.resolve();
    if (!force && (isTypingInPanel(el) || hasUnsavedFormDraft(el) || (minerForm && minerForm.editIndex >= 0) || templateEdit)) return Promise.resolve();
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
    });
  }
  window.AeroGPUGateway = { refresh: refresh, renderStatus: function (st) { if (st) gatewayStatus = st; render(); }, renderStatuses: function (gw, node) { if (gw) gatewayStatus = gw; if (node) nodeStatus = node; render(); }, parseMinerArgs: parseMinerArgs, formatMinerArgs: formatMinerArgs, esc: esc, fmtStamp: fmtStamp };
  setInterval(function () {
    var m = document.getElementById('gpuGatewayMount');
    if (m && !m.classList.contains('hidden')) refresh(false);
  }, 3000);
})();
