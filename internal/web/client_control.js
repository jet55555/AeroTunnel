/* AeroTunnel 2.0 客户端「服务端群控接入」面板；不展示私钥、签名或接入码历史。 */
(function () {
  "use strict";
  const mount = document.getElementById("controlAgentMount");
  if (!mount || !window.AeroClient) return;
  const C = window.AeroClient;
  let mounted = false;
  let busy = false;
  let status = null;
  let templateCount = 0;
  let editingID = "";
  let editingExtraPools = [];

  function $(id) {
    return document.getElementById(id);
  }

  function renderVersionTitle() {
    const el = $("caPanelTitle");
    if (!el) return;
    const verEl = $("verTag");
    const v = verEl ? String(verEl.textContent || "").trim().replace(/^v/i, "") : "";
    el.textContent = v ? "服务端群控接入 · v" + v : "服务端群控接入";
  }

  function setTplFormError(msg) {
    const el = $("caTplFormErr");
    if (!el) return;
    el.textContent = msg || "";
    el.classList.toggle("hidden", !msg);
  }

  function resetTemplateForm() {
    editingID = "";
    editingExtraPools = [];
    ["caTplName", "caTplUrl", "caTplUser", "caTplPass"].forEach(function (id) {
      const el = $(id);
      if (el) el.value = "";
    });
    setTplFormError("");
    const save = $("caTplSave");
    if (save) save.textContent = "保存模板";
    const cancel = $("caTplCancel");
    if (cancel) cancel.classList.add("hidden");
    const hint = $("caTplModeHint");
    if (hint) hint.textContent = "新建本地模板";
    const pass = $("caTplPass");
    if (pass) pass.placeholder = "留空表示无密码";
    const passHelp = $("caTplPassHelp");
    if (passHelp) passHelp.textContent = "只保存在站点本机，保存后不回显；留空表示无密码。";
  }

  function startEditTemplate(tpl) {
    if (!tpl) return;
    const pools = Array.isArray(tpl.pools) ? tpl.pools : [];
    const first = pools[0] || {};
    editingID = tpl.id || "";
    editingExtraPools = pools.slice(1).map(function (p) {
      return {
        url: p.url || "",
        user_template: p.user_template || "",
        pass: "",
        keep_if_empty: !!p.keep_if_empty,
      };
    });
    $("caTplName").value = tpl.name || "";
    $("caTplUrl").value = first.url || "";
    $("caTplUser").value = first.user_template || "";
    $("caTplPass").value = "";
    setTplFormError("");
    const save = $("caTplSave");
    if (save) save.textContent = "更新模板";
    const cancel = $("caTplCancel");
    if (cancel) cancel.classList.remove("hidden");
    const hint = $("caTplModeHint");
    if (hint) {
      hint.textContent = "正在编辑模板（ID 不变）" +
        (editingExtraPools.length ? " · 仅编辑第 1 个矿池槽位，其余槽位保持不变" : "");
    }
    const pass = $("caTplPass");
    if (pass) pass.placeholder = first.pass_set ? "留空保持原密码" : "留空表示无密码";
    const passHelp = $("caTplPassHelp");
    if (passHelp) {
      passHelp.textContent = first.pass_set
        ? "当前已设置密码（不回显）：留空保持原密码，填写则覆盖。"
        : "当前未设置密码：留空保持未设置，填写则设置密码。";
    }
    const panel = mount.querySelector(".ca-tpl-panel");
    if (panel && panel.scrollIntoView) panel.scrollIntoView({ behavior: "smooth", block: "nearest" });
    const nameInput = $("caTplName");
    if (nameInput && nameInput.focus) nameInput.focus();
  }

  function skeleton() {
    if (mounted) return;
    mounted = true;
    mount.innerHTML = `
      <div class="card">
        <div class="card-head">
          <div>
            <div class="card-title" id="caPanelTitle">服务端群控接入</div>
            <div class="stat-label" style="margin-top:4px">通过既有加密 Mux 私有控制流与矿场服务端通信；默认关闭，仅可在本地完成纳管后显式开启。已开放刷新、点灯、功耗、重启、标签、站点本地矿池模板、网段扫描、诊断包与网络/IP 配置（双端独立开关）。</div>
          </div>
          <div class="row" style="gap:6px;flex-wrap:wrap"><span id="caEnrollBadge" class="badge">未纳管</span><span id="caEnabledBadge" class="badge">已暂停</span><span id="caNetBadge" class="badge b-warn hidden">⚠ 允许远程改网络/IP</span></div>
        </div>
        <div id="caError" class="stat-label hidden" style="color:var(--red);margin-bottom:8px"></div>
        <div id="caEnrollRow">
          <div class="field"><label for="caTokenInput">一次性接入码（由服务端「矿场管理 → 矿场接入」生成）</label>
            <input id="caTokenInput" class="mono" autocomplete="off" spellcheck="false" placeholder="fct_..." maxlength="80" />
          </div>
          <div class="row" style="gap:8px;flex-wrap:wrap;margin-bottom:12px">
            <button type="button" class="btn-primary" id="caEnrollBtn">使用接入码纳管</button>
            <span class="stat-label">接入码仅本次提交到已配置的加密隧道，不写入本地配置；纳管成功不会自动开启远程群控。</span>
          </div>
        </div>
        <div id="caStatusGrid" class="ca-info-strip">
          <div class="ca-info-item"><div class="stat-label">代理 ID</div><div id="caAgentId" class="ca-info-val mono">—</div></div>
          <div class="ca-info-item"><div class="stat-label">站点</div><div id="caSite" class="ca-info-val">—</div></div>
          <div class="ca-info-item"><div class="stat-label">服务端实例</div><div id="caServerId" class="ca-info-val mono">—</div></div>
          <div class="ca-info-item"><div class="stat-label">最后成功同步</div><div id="caLastSuccess" class="ca-info-val">—</div></div>
          <div class="ca-info-item"><div class="stat-label">待确认本地回执</div><div id="caPending" class="ca-info-val">0</div></div>
        </div>
        <label class="ca-toggle-card">
          <input type="checkbox" id="caEnabledInput" class="ca-toggle-input" />
          <span class="ca-toggle-body">
            <span class="ca-toggle-top">
              <b class="ca-toggle-title">接收服务端群控任务</b>
              <span class="ca-switch" aria-hidden="true"><i></i></span>
            </span>
            <span class="ca-toggle-tags"><span class="ca-chip">刷新</span><span class="ca-chip">定位</span><span class="ca-chip">功耗</span><span class="ca-chip">重启</span></span>
            <span class="stat-label ca-toggle-desc">开启后 ControlAgent 经加密 Mux 轮询并领取任务；关闭后立即停止领取新任务，已开始的刷新或本地批量动作会收尾并如实上报。不会回退明文或非 Mux 通道。</span>
          </span>
        </label>
        <label class="ca-toggle-card ca-toggle-risk">
          <input type="checkbox" id="caNetworkInput" class="ca-toggle-input" />
          <span class="ca-toggle-body">
            <span class="ca-toggle-top">
              <b class="ca-toggle-title">远程修改网络 / IP <span class="ca-chip ca-chip-warn">高风险</span></b>
              <span class="ca-switch" aria-hidden="true"><i></i></span>
            </span>
            <span class="stat-label ca-toggle-desc">独立开关，默认关闭。需服务端与本机同时开启，且每次下发仍须管理员二次确认；操作仍需管理员在服务端页面提交并确认高风险提示，请确保现场可恢复。</span>
          </span>
        </label>
        <div class="ca-tpl-panel">
          <div class="card-title ca-tpl-panel-head" style="font-size:14.5px"><span>站点本地矿池模板</span><span class="ca-tpl-panel-count" id="caTplPanelCount"></span></div>
          <div class="stat-label" style="margin:4px 0 10px">服务端只同步模板 ID 与名称，管理员选择模板后，站点执行时才会在本机读取实际矿池参数。模板内容仅保存在本机，密码保存后不回显。</div>
          <div class="ca-tpl-grid">
            <div class="ca-tpl-field">
              <label for="caTplName">模板名称 <span class="ca-tpl-req">*</span></label>
              <input id="caTplName" placeholder="例：BTC 主池（蚂蚁）" maxlength="64" autocomplete="off" />
              <div class="ca-tpl-help">服务端管理员选择模板时看到的名字；只同步名称与模板 ID，建议包含币种和用途，最多 64 字。</div>
            </div>
            <div class="ca-tpl-field">
              <label for="caTplUrl">矿池地址 <span class="ca-tpl-req">*</span></label>
              <input id="caTplUrl" class="mono" placeholder="stratum+tcp://btc.f2pool.com:1314" maxlength="300" autocomplete="off" spellcheck="false" />
              <div class="ca-tpl-help">完整填写协议、主机和端口，需与矿机实际支持的矿池地址一致。</div>
            </div>
            <div class="ca-tpl-field">
              <label for="caTplUser">矿工名 / 钱包模板 <span class="ca-tpl-opt">可选</span></label>
              <input id="caTplUser" class="mono" placeholder="wallet.{ip4}" maxlength="256" autocomplete="off" spellcheck="false" />
              <div class="ca-tpl-help">支持 {ip4}、{ip3}、{tag}、{mac4} 等占位符，例如 wallet.{ip3}x{ip4}。</div>
            </div>
            <div class="ca-tpl-field">
              <label for="caTplPass">矿池密码 <span class="ca-tpl-opt">可选</span></label>
              <input id="caTplPass" type="password" autocomplete="new-password" placeholder="留空表示无密码" maxlength="256" />
              <div class="ca-tpl-help" id="caTplPassHelp">只保存在站点本机，保存后不回显；留空表示无密码。</div>
            </div>
          </div>
          <div id="caTplFormErr" class="stat-label hidden" style="color:var(--red);margin-top:8px" role="alert"></div>
          <div class="row" style="gap:8px;flex-wrap:wrap;margin-top:10px;align-items:center">
            <button type="button" class="btn-sm btn-primary" id="caTplSave">保存模板</button>
            <button type="button" class="btn-sm hidden" id="caTplCancel">取消编辑</button>
            <span class="stat-label" id="caTplModeHint">新建本地模板</span>
          </div>
          <div id="caTplList" style="margin-top:12px"></div>
        </div>
        <div class="row ca-actions-row" style="gap:8px;flex-wrap:wrap">
          <button type="button" class="btn-sm" id="caRefreshBtn">刷新状态</button>
          <button type="button" class="btn-sm" id="caUnenrollBtn" style="color:var(--red)">解除纳管并清除凭据</button>
        </div>
        <div class="stat-label ca-security-note" style="margin-top:10px;line-height:1.7">安全说明：本地只保存 Ed25519 私钥与执行回执（仅当前系统用户可读）；服务端只保存公钥。接入码、私钥和签名不会显示在本页面或写入日志。暂停或解除纳管首先在本地生效；解除时若通知服务端失败，请管理员在后台撤销该代理。</div>
      </div>`;
    const enrollBtn = $("caEnrollBtn");
    const enableInput = $("caEnabledInput");
    const networkInput = $("caNetworkInput");
    enrollBtn.addEventListener("click", async () => {
      if (busy) return;
      const input = $("caTokenInput");
      const token = input.value.trim();
      if (!token) return C.toast("请输入一次性接入码", true);
      busy = true;
      enrollBtn.disabled = true;
      try {
        const d = await C.api("/api/control-agent/enroll", "POST", { token });
        if (!d.ok) throw new Error(d.error || "纳管失败");
        input.value = "";
        C.toast("站点代理纳管成功；请按需手动开启远程群控");
        status = d.status || null;
        renderStatus();
      } catch (e) {
        C.toast(e.message || "纳管失败", true);
        input.value = "";
        refresh();
      } finally {
        busy = false;
        enrollBtn.disabled = false;
      }
    });
    enableInput.addEventListener("change", async () => {
      if (busy) return;
      const wanted = !!enableInput.checked;
      busy = true;
      enableInput.disabled = true;
      try {
        const d = await C.api("/api/control-agent/enabled", "POST", { enabled: wanted });
        if (!d.ok) throw new Error(d.error || "切换失败");
        status = d.status || null;
        renderStatus();
        C.toast(wanted ? "已开启服务端群控（刷新 / 点灯 / 功耗 / 重启）" : "已暂停接收服务端群控任务");
      } catch (e) {
        enableInput.checked = !wanted;
        C.toast(e.message || "切换失败", true);
      } finally {
        busy = false;
        enableInput.disabled = false;
      }
    });
    networkInput.addEventListener("change", async () => {
      if (busy) return;
      const wanted = !!networkInput.checked;
      if (wanted && !window.confirm("远程修改网络/IP 可能导致矿机暂时失联。请确认您已了解风险且站点具备现场恢复条件。是否开启本地网络高风险开关？")) {
        networkInput.checked = false;
        return;
      }
      busy = true;
      networkInput.disabled = true;
      try {
        const d = await C.api("/api/control-agent/network-enabled", "POST", { enabled: wanted });
        if (!d.ok) throw new Error(d.error || "切换网络高风险开关失败");
        status = d.status || null;
        renderStatus();
        C.toast(wanted ? "站点本地网络/IP 高风险开关已开启（服务端开关仍须单独开启）" : "站点本地网络/IP 高风险开关已关闭");
      } catch (e) {
        networkInput.checked = !wanted;
        C.toast(e.message || "切换网络高风险开关失败", true);
      } finally {
        busy = false;
        networkInput.disabled = false;
      }
    });
    $("caTplSave").addEventListener("click", saveTemplate);
    $("caTplCancel").addEventListener("click", resetTemplateForm);
    $("caRefreshBtn").addEventListener("click", () => refresh(true));
    $("caUnenrollBtn").addEventListener("click", async () => {
      if (busy || !window.confirm("确认解除纳管？本地私钥与执行回执会被删除；若无法通知服务端，请管理员手动撤销。")) return;
      busy = true;
      try {
        const d = await C.api("/api/control-agent/unenroll", "POST", {});
        if (!d.ok) throw new Error(d.error || "解除纳管失败");
        status = d.status || null;
        renderStatus();
        if (d.warning) C.toast(d.warning, true);
        else C.toast("已解除纳管并删除本地凭据");
      } catch (e) {
        C.toast(e.message || "解除纳管失败", true);
      } finally {
        busy = false;
      }
    });
    renderVersionTitle();
  }

  async function saveTemplate() {
    if (busy) return;
    const name = ($("caTplName").value || "").trim();
    const url = ($("caTplUrl").value || "").trim();
    const user = ($("caTplUser").value || "").trim();
    const pass = $("caTplPass").value || "";
    setTplFormError("");
    if (!name) {
      setTplFormError("请填写模板名称");
      C.toast("请填写模板名称", true);
      $("caTplName").focus();
      return;
    }
    if (!url) {
      setTplFormError("请填写矿池地址");
      C.toast("请填写矿池地址", true);
      $("caTplUrl").focus();
      return;
    }
    if (/\s/.test(url)) {
      setTplFormError("矿池地址不能包含空白字符");
      C.toast("矿池地址不能包含空白字符", true);
      $("caTplUrl").focus();
      return;
    }
    const isEdit = !!editingID;
    const payload = {
      name: name,
      pools: [{ url: url, user_template: user, pass: pass }].concat(editingExtraPools),
    };
    if (isEdit) payload.id = editingID;
    busy = true;
    const saveBtn = $("caTplSave");
    if (saveBtn) saveBtn.disabled = true;
    try {
      const d = await C.api("/api/control-agent/pool-templates", "POST", payload);
      if (!d.ok) throw new Error(d.error || "保存矿池模板失败");
      resetTemplateForm();
      if (Array.isArray(d.templates)) renderTemplates(d.templates);
      else await loadTemplates();
      C.toast(isEdit ? "矿池模板已更新（仅保存在本机）" : "矿池模板已保存（仅保存在本机）");
    } catch (e) {
      const msg = (e && e.message) || "保存矿池模板失败";
      setTplFormError(msg);
      C.toast(msg, true);
    } finally {
      busy = false;
      if (saveBtn) saveBtn.disabled = false;
    }
  }

  function setBadge(id, text, cls) {
    const el = $(id);
    if (!el) return;
    el.textContent = text;
    el.className = "badge" + (cls ? " " + cls : "");
  }

  function updateNavEntryBadges(s) {
    const enrolled = !!(s && s.enrolled);
    const enabled = !!(s && s.remote_control_enabled);
    const label = !enrolled ? "未纳管" : (enabled ? "已开启" : "已暂停");
    const navBadge = $("controlNavBadge");
    if (navBadge) {
      navBadge.textContent = label;
      navBadge.classList.toggle("is-on", enrolled && enabled);
      navBadge.classList.toggle("is-warn", enrolled && !enabled);
    }
    const navDot = $("asicNavRemoteDot");
    if (navDot) navDot.classList.toggle("hidden", !(enrolled && enabled));
    const entryBtn = $("flControlEntryBtn");
    if (entryBtn) {
      entryBtn.classList.toggle("is-on", enrolled && enabled);
      entryBtn.classList.toggle("is-warn", enrolled && !enabled);
      entryBtn.classList.toggle("is-off", !enrolled);
    }
    const entryState = $("flControlEntryState");
    if (entryState) entryState.textContent = label;
    const siteName = (s && s.site_name) ? String(s.site_name).trim() : "";
    const siteSep = $("flControlSiteSep");
    const siteEl = $("flControlSiteName");
    if (siteSep) siteSep.classList.toggle("hidden", !(enrolled && siteName));
    if (siteEl) {
      siteEl.textContent = siteName;
      siteEl.classList.toggle("hidden", !(enrolled && siteName));
    }
    const subChip = $("asicSubRemoteChip");
    if (subChip) {
      const deskTxt = label + (templateCount > 0 ? " · " + templateCount + " 模板" : "");
      subChip.innerHTML = '<span class="sub-desk">' + C.esc(deskTxt) + '</span><span class="sub-mob">' + C.esc(label) + '</span>';
      subChip.classList.toggle("ok", enrolled && enabled);
      subChip.classList.toggle("warn", enrolled && !enabled);
    }
  }

  function renderStatus() {
    const s = status || {};
    updateNavEntryBadges(s);
    if (!mounted) return;
    const enrolled = !!s.enrolled;
    const enabled = !!s.remote_control_enabled;
    setBadge("caEnrollBadge", enrolled ? "已纳管" : "未纳管", enrolled ? "b-green" : "b-gray");
    setBadge("caEnabledBadge", enabled ? "已开启" : "已暂停", enabled ? "b-blue" : "b-gray");
    const netBadge = $("caNetBadge");
    if (netBadge) netBadge.classList.toggle("hidden", !(enrolled && s.allow_remote_network));
    const headStatus = $("caHeadStatus");
    if (headStatus) {
      headStatus.textContent = !enrolled ? "● 未纳管" : (enabled ? "● 已在线" : "● 已暂停");
      headStatus.classList.remove("hidden");
      headStatus.className = "ca-head-status" + (!enrolled ? " is-off" : (enabled ? " is-on" : " is-paused"));
    }
    $("caAgentId").textContent = s.agent_id || "—";
    $("caSite").textContent = s.site_name ? `${s.site_name}${s.site_id ? " · " + s.site_id : ""}` : "—";
    $("caServerId").textContent = s.server_id || "—";
    $("caLastSuccess").textContent = s.last_success_at_ts ? C.fmtStamp(s.last_success_at_ts, "—") : "尚未同步";
    $("caPending").textContent = String(s.pending_local_receipts || 0);
    const enrollRow = $("caEnrollRow");
    enrollRow.classList.toggle("hidden", enrolled);
    const input = $("caEnabledInput");
    input.checked = enabled;
    input.disabled = busy || !enrolled || !s.ready;
    const netInput = $("caNetworkInput");
    netInput.checked = !!s.allow_remote_network;
    netInput.disabled = busy || !enrolled || !s.ready;
    const unenroll = $("caUnenrollBtn");
    unenroll.classList.toggle("hidden", !enrolled);
    unenroll.disabled = busy;
    const errBox = $("caError");
    const errs = [];
    if (s.init_error) errs.push("本地凭据/回执异常：" + s.init_error);
    if (!s.transport_ready) errs.push("当前 Mux 隧道未启用；ControlAgent 不会降级到非 Mux 通道。");
    if (s.server_unsupported) errs.push("当前服务端不支持群控协议，请升级服务端。");
    if (s.last_error) errs.push("最近错误：" + s.last_error + (s.consecutive_failures ? `（连续失败 ${s.consecutive_failures} 次）` : ""));
    errBox.textContent = errs.join("；");
    errBox.classList.toggle("hidden", errs.length === 0);
  }

  function slotMetaItemsHTML(slot, slotCountText) {
    const s = slot || {};
    const user = String(s.user_template || "").trim();
    const pass = s.pass_set
      ? '<span class="ca-tpl-state-set">已设置（不回显）</span>'
      : '<span class="ca-tpl-state-unset">未设置</span>';
    const userHTML = user
      ? C.esc(user)
      : '<span class="ca-tpl-state-unset">未设置</span>';
    const countHTML = slotCountText
      ? '<span class="ca-tpl-meta-item ca-tpl-meta-count"><span class="ca-tpl-meta-label">矿池槽位</span><span class="ca-tpl-meta-val">' + C.esc(slotCountText) + '</span></span>'
      : '';
    return '<div class="ca-tpl-meta-row">' +
      '<span class="ca-tpl-meta-item"><span class="ca-tpl-meta-label">矿池地址</span><span class="ca-tpl-meta-val ca-tpl-mono">' + C.esc(s.url || "未填写") + '</span></span>' +
      '<span class="ca-tpl-meta-item"><span class="ca-tpl-meta-label">矿工模板</span><span class="ca-tpl-meta-val ca-tpl-mono">' + userHTML + '</span></span>' +
      '<span class="ca-tpl-meta-item"><span class="ca-tpl-meta-label">密码状态</span><span class="ca-tpl-meta-val">' + pass + '</span></span>' +
      countHTML +
      '</div>';
  }

  function renderTemplates(items) {
    const root = $("caTplList");
    const list = Array.isArray(items) ? items : [];
    templateCount = list.length;
    updateNavEntryBadges(status || {});
    if (!root) return;
    const panelCount = $("caTplPanelCount");
    if (panelCount) panelCount.textContent = "（" + list.length + "）";
    if (editingID && !list.some(function (t) { return t && t.id === editingID; })) {
      resetTemplateForm();
    }
    root.textContent = "";
    if (!list.length) {
      const empty = document.createElement("div");
      empty.className = "ca-tpl-empty";
      empty.textContent = "尚无本地矿池模板。请在上方填写模板名称与矿池地址并保存；模板内容只保存在本机，服务端仅收到 ID 与名称。";
      root.appendChild(empty);
      return;
    }
    const head = document.createElement("div");
    head.className = "ca-tpl-list-head";
    head.innerHTML = '<span>已保存模板（' + list.length + '）</span><span class="ca-tpl-list-hint">各项默认横向排列 · 窄屏自动换行</span>';
    root.appendChild(head);
    for (const t of list) {
      const tpl = t || {};
      const pools = Array.isArray(tpl.pools) ? tpl.pools : [];
      const first = pools[0] || {};
      const card = document.createElement("div");
      card.className = "ca-tpl-card";
      const slotCountText = pools.length > 1
        ? pools.length + " 个（含备用 " + (pools.length - 1) + " 个）"
        : "1 个";
      const slotPillText = pools.length > 1
        ? pools.length + " 个槽位 · 含备用"
        : "1 个槽位";
      let extraSlotsHTML = "";
      if (pools.length > 1) {
        extraSlotsHTML = '<ul class="ca-tpl-slots">' +
          pools.slice(1).map(function (slot, idx) {
            return '<li class="ca-tpl-slot"><span class="ca-tpl-slot-title">备用矿池 ' + (idx + 1) + '</span>' + slotMetaItemsHTML(slot, "") + '</li>';
          }).join("") +
          '</ul>';
      }
      card.innerHTML =
        '<div class="ca-tpl-card-main">' +
          '<div class="ca-tpl-name-row">' +
            '<div class="ca-tpl-card-name">' + C.esc(tpl.name || "未命名模板") + '</div>' +
            '<span class="ca-tpl-count-pill">' + C.esc(slotPillText) + '</span>' +
          '</div>' +
          '<div class="ca-tpl-card-id">模板 ID：' + C.esc(tpl.id || "—") + '</div>' +
          slotMetaItemsHTML(first, slotCountText) +
          extraSlotsHTML +
        '</div>' +
        '<div class="ca-tpl-card-actions">' +
          '<button type="button" class="btn-sm" data-ca-tpl-edit>编辑模板</button>' +
          '<button type="button" class="btn-sm" data-ca-tpl-del style="color:var(--red)">删除模板</button>' +
        '</div>';
      const editBtn = card.querySelector("[data-ca-tpl-edit]");
      const delBtn = card.querySelector("[data-ca-tpl-del]");
      if (editBtn) {
        editBtn.addEventListener("click", function () {
          if (busy) return;
          startEditTemplate(tpl);
        });
      }
      if (delBtn) {
        delBtn.addEventListener("click", async function () {
          if (busy) return;
          if (!window.confirm("确认删除模板「" + (tpl.name || "未命名") + "」？已排队任务如果引用该模板将跳过并报告缺失，不会回退到明文通道。")) return;
          busy = true;
          try {
            const d = await C.api("/api/control-agent/pool-templates/delete", "POST", { id: tpl.id });
            if (!d.ok) throw new Error(d.error || "删除矿池模板失败");
            if (editingID === tpl.id) resetTemplateForm();
            if (Array.isArray(d.templates)) renderTemplates(d.templates);
            else await loadTemplates();
            C.toast("本地矿池模板已删除");
          } catch (e) {
            C.toast(e.message || "删除矿池模板失败", true);
          } finally {
            busy = false;
          }
        });
      }
      root.appendChild(card);
    }
  }

  async function loadTemplates() {
    try {
      const d = await C.api("/api/control-agent/pool-templates");
      if (!d.ok) throw new Error(d.error || "读取本地矿池模板失败");
      renderTemplates(d.templates || []);
    } catch (e) {
      C.toast(e.message || "读取本地矿池模板失败", true);
    }
  }

  async function refresh(manual) {
    if (busy) return;
    renderVersionTitle();
    try {
      const d = await C.api("/api/control-agent/status");
      if (!d.ok) throw new Error(d.error || "读取群控接入状态失败");
      status = d.status || {};
      renderStatus();
      renderVersionTitle();
      loadTemplates();
      if (manual) C.toast("群控接入状态已刷新");
    } catch (e) {
      if (manual) C.toast(e.message || "读取状态失败", true);
    }
  }

  async function syncBadge() {
    try {
      const d = await C.api("/api/control-agent/status");
      if (d && d.ok) {
        status = d.status || {};
        updateNavEntryBadges(status);
      }
    } catch {}
  }

  function isRemoteViewActive() {
    return C.getActiveView() === "control" || (C.getActiveView() === "fleet" && C.getAsicSub && C.getAsicSub() === "remote");
  }
  function onShow() {
    skeleton();
    renderVersionTitle();
    refresh(false);
  }
  window.AeroControlPanel = { onShow, refresh, syncBadge };
  if (isRemoteViewActive()) onShow();
  else {
    setTimeout(() => {
      const login = $("cliLoginView");
      if (!login || login.classList.contains("hidden")) {
        syncBadge();
        C.api("/api/control-agent/pool-templates").then(d => {
          if (d && d.ok && Array.isArray(d.templates)) {
            templateCount = d.templates.length;
            updateNavEntryBadges(status || {});
          }
        }).catch(() => {});
      }
    }, 600);
  }
  setInterval(() => {
    const login = $("cliLoginView");
    if (isRemoteViewActive() && login && login.classList.contains("hidden")) refresh(false);
  }, 5000);
})();
