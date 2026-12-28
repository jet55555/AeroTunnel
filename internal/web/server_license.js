(function () {
  'use strict';
  var current = null;

  function $(id) { return document.getElementById(id); }
  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function featureLabels(list) {
    var map = { fleet_asic: '矿场群控（ASIC）', fleet_gpu: 'Windows GPU 主机群控' };
    return (Array.isArray(list) ? list : []).map(function (f) { return map[f] || f; });
  }
  function stateLabel(st) {
    if (!st) return '未知';
    if (st.state === 'valid') return st.trial ? '试用中' : (st.perpetual ? '永久授权' : '有效');
    if (st.state === 'grace') return '宽限期（请续费）';
    if (st.state === 'expired') return '已过期';
    if (st.state === 'invalid') return '授权无效';
    if (st.state === 'install_mismatch') return '安装码不匹配';
    return '未激活';
  }
  function fmtTime(ts) {
    if (!ts) return '-';
    try { return new Date(ts * 1000).toLocaleString('zh-CN', { hour12: false }); } catch (e) { return String(ts); }
  }
  function renderStatusBox(st) {
    var box = $('licenseStatusBox');
    if (!box) return;
    if (!st) { box.textContent = '正在读取授权状态…'; return; }
    var active = !!st.active;
    var color = active ? 'var(--green, #1b8a3e)' : 'var(--red, #c0392b)';
    if (st.state === 'grace') color = 'var(--yellow, #b86e00)';
    var rows = [];
    rows.push('<div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap"><b style="font-size:14px;color:' + color + '">' + esc(stateLabel(st)) + '</b><span class="badge" style="border:1px solid var(--border)">' + esc(st.state || '') + '</span></div>');
    if (st.message) rows.push('<div style="margin-top:4px;color:var(--text-2)">' + esc(st.message) + '</div>');
    if (st.customer) rows.push('<div style="margin-top:5px">客户：' + esc(st.customer) + (st.edition ? ' · 版本：' + esc(st.edition) : '') + (st.trial ? ' · 试用' : '') + (st.managed ? ' · 托管' : '') + '</div>');
    if (Array.isArray(st.features) && st.features.length) rows.push('<div style="margin-top:4px">已授权功能：' + esc(featureLabels(st.features).join('、')) + '</div>');
    if (st.perpetual) rows.push('<div style="margin-top:4px">有效期：永久（2.x）</div>');
    else if (st.expires_at) rows.push('<div style="margin-top:4px">到期时间：' + esc(fmtTime(st.expires_at)) + (st.days_remaining ? '（剩余 ' + esc(st.days_remaining) + ' 天）' : '') + '</div>');
    if (st.state === 'grace' && st.grace_until) rows.push('<div style="margin-top:4px;color:var(--yellow, #b86e00)">宽限期至：' + esc(fmtTime(st.grace_until)) + '（' + esc(st.grace_days) + ' 天）</div>');
    box.innerHTML = rows.join('');
  }
  function updateBanner(st) {
    var banner = $('licenseBanner');
    var text = $('licenseBannerText');
    var btn = $('licenseBtn');
    if (!banner || !text) return;
    var show = false, msg = '', bg = 'var(--surface-solid)';
    if (!st) { banner.classList.add('hidden'); return; }
    if (!st.active) {
      show = true;
      msg = '矿场管理未授权：' + (st.message || '请激活授权码') + '（安装码：' + (st.install_id || '-') + '）';
      bg = 'var(--red-soft, rgba(201,100,100,.13))';
    } else if (st.state === 'grace') {
      show = true;
      msg = st.message || '授权处于宽限期，请及时续费。';
      bg = 'var(--yellow-soft, rgba(196,143,58,.14))';
    } else if (st.trial || (st.days_remaining && st.days_remaining <= 7)) {
      show = true;
      msg = st.trial ? (st.message || '试用授权中') : ('授权即将到期：' + st.message + '（' + fmtTime(st.expires_at) + '）');
      bg = 'var(--blue-soft, rgba(76,127,179,.13))';
    }
    if (show) {
      text.textContent = msg;
      banner.style.background = bg;
      banner.classList.remove('hidden');
    } else {
      banner.classList.add('hidden');
    }
    if (btn) {
      if (!st.active) btn.textContent = st.state === 'expired' ? '授权已过期' : '授权(未激活)';
      else if (st.state === 'grace') btn.textContent = '授权(宽限期)';
      else if (st.trial) btn.textContent = '授权(试用)';
      else btn.textContent = '授权';
      btn.title = st.message || '矿场管理授权状态';
    }
  }
  function render(st) {
    current = st || null;
    var install = $('licenseInstallId');
    if (install) install.value = st && st.install_id ? st.install_id : '';
    renderStatusBox(st);
    updateBanner(st);
  }
  function refresh() {
    if (typeof api !== 'function') return Promise.resolve();
    return api('/api/license/status').then(function (d) {
      if (d && d.ok) render(d.status);
    }).catch(function () {});
  }
  function openModal() {
    var modal = $('licenseModal');
    if (!modal) return;
    modal.classList.remove('hidden');
    var msg = $('licenseActivateMsg');
    if (msg) { msg.textContent = ''; msg.style.color = ''; }
    refresh();
  }
  function closeModal() {
    var modal = $('licenseModal');
    if (modal) modal.classList.add('hidden');
  }
  async function activate() {
    var ta = $('licenseCodeInput');
    var msg = $('licenseActivateMsg');
    var btn = $('licenseActivateBtn');
    if (!ta || !btn) return;
    var code = String(ta.value || '').trim();
    if (!code) {
      if (msg) { msg.textContent = '请先粘贴授权码'; msg.style.color = 'var(--red, #c0392b)'; }
      return;
    }
    btn.disabled = true;
    if (msg) { msg.textContent = '正在校验授权码…'; msg.style.color = ''; }
    try {
      var d = await api('/api/license/activate', 'POST', { code: code });
      if (!d || !d.ok) {
        if (msg) { msg.textContent = (d && d.error) || '激活失败'; msg.style.color = 'var(--red, #c0392b)'; }
        if (d && d.status) render(d.status);
        return;
      }
      render(d.status);
      ta.value = '';
      if (msg) { msg.textContent = '授权已激活'; msg.style.color = 'var(--green, #1b8a3e)'; }
      if (typeof toast === 'function') toast('授权已激活');
      if (typeof refreshCurrent === 'function') refreshCurrent();
      if (window.AeroFleetControl && typeof window.AeroFleetControl.onShow === 'function') window.AeroFleetControl.onShow();
      if (window.AeroGPUControl && typeof window.AeroGPUControl.refresh === 'function') window.AeroGPUControl.refresh();
    } catch (e) {
      if (msg) { msg.textContent = '激活失败：' + ((e && e.message) || e || '请求错误'); msg.style.color = 'var(--red, #c0392b)'; }
    } finally {
      btn.disabled = false;
    }
  }
  function copyText(text, okMsg, btn) {
    if (!text) return;
    var original = btn ? btn.textContent : '';
    function onOk() {
      if (typeof toast === 'function') toast(okMsg);
      if (btn && original) {
        btn.textContent = '已复制';
        window.clearTimeout(btn._copyTimer);
        btn._copyTimer = window.setTimeout(function () { btn.textContent = original; }, 1400);
      }
    }
    function fallback() {
      var ta = document.createElement('textarea');
      ta.value = text;
      ta.setAttribute('readonly', '');
      ta.style.position = 'fixed';
      ta.style.left = '-9999px';
      ta.style.top = '0';
      document.body.appendChild(ta);
      ta.select();
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
      document.body.removeChild(ta);
      if (ok) onOk();
      else if (typeof toast === 'function') toast('复制失败，请手动选择复制');
    }
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(onOk, fallback);
        return;
      }
    } catch (e) {}
    fallback();
  }
  function bindCopy(btnId, sourceId, okMsg) {
    var btn = $(btnId);
    if (!btn) return;
    btn.onclick = function () {
      var src = $(sourceId);
      if (!src) return;
      var isInput = /^(input|textarea)$/i.test(src.tagName || '');
      var text = String((isInput ? src.value : src.textContent) || '').trim();
      copyText(text, okMsg, btn);
    };
  }
  function wire() {
    var lb = $('licenseBtn');
    if (lb) lb.onclick = openModal;
    var bb = $('licenseBannerBtn');
    if (bb) bb.onclick = openModal;
    var close = $('licenseModalClose');
    if (close) close.onclick = closeModal;
    var modal = $('licenseModal');
    if (modal) modal.onclick = function (e) { if (e.target === modal) closeModal(); };
    var act = $('licenseActivateBtn');
    if (act) act.onclick = activate;
    bindCopy('licenseCopyInstallBtn', 'licenseInstallId', '安装码已复制');
    bindCopy('licenseCopyUsdtAddrBtn', 'licenseUsdtAddress', 'USDT-TRC20 地址已复制，请核对地址与网络');
    bindCopy('licenseCopyQQBtn', 'licenseQQText', 'QQ 已复制：3440413');
    document.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') closeModal();
    });
  }
  window.AeroLicense = { refresh: refresh, open: openModal, close: closeModal, status: function () { return current; } };
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', function () {
      wire();
      var app = $('appView');
      if (app && !app.classList.contains('hidden')) refresh();
    }, { once: true });
  } else {
    wire();
    var app = $('appView');
    if (app && !app.classList.contains('hidden')) refresh();
  }
  setInterval(function () {
    var app = $('appView');
    if (app && !app.classList.contains('hidden')) refresh();
  }, 60000);
})();
