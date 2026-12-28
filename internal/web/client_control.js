/* AeroTunnel v1.7 Stage A 客户端「服务端群控接入」面板；不展示私钥、签名或接入码历史。 */
(function () {
  "use strict";
  const mount = document.getElementById("controlAgentMount");
  if (!mount || !window.AeroClient) return;
  const C = window.AeroClient;
  let mounted = false;
  let busy = false;
  let status = null;

  function skeleton() {
    if (mounted) return;
    mounted = true;
    mount.innerHTML = `
      <div class="card" style="margin-top:18px">
        <div class="card-head">
          <div>
            <div class="card-title">服务端群控接入 · v1.7</div>
            <div class="stat-label" style="margin-top:4px">通过既有加密 Mux 私有控制流与矿场服务端通信；默认关闭，仅可在本地完成纳管后显式开启。已开放刷新、点灯、功耗、重启、标签、站点本地矿池模板、网段扫描、诊断包与网络/IP 配置（双端独立开关）。</div>
          </div>
          <div class="row" style="gap:8px"><span id="caEnrollBadge" class="badge">未纳管</span><span id="caEnabledBadge" class="badge">已暂停</span></div>
        </div>
        <div id="caError" class="stat-label hidden" style="color:var(--red);margin-bottom:8px"></div>
        <div id="caEnrollRow">
          <div class="field"><label for="caTokenInput">一次性接入码（由服务端「矿场群控 → 站点接入」生成）</label>
            <input id="caTokenInput" class="mono" autocomplete="off" spellcheck="false" placeholder="fct_..." maxlength="80" />
          </div>
          <div class="row" style="gap:8px;flex-wrap:wrap;margin-bottom:12px">
            <button type="button" class="btn-primary" id="caEnrollBtn">使用接入码纳管</button>
            <span class="stat-label">接入码仅本次提交到已配置的加密隧道，不写入本地配置；纳管成功不会自动开启远程群控。</span>
          </div>
        </div>
        <div id="caStatusGrid" class="row" style="gap:18px;flex-wrap:wrap;margin:6px 0 12px;line-height:1.8">
          <div><div class="stat-label">代理 ID</div><div id="caAgentId" class="mono">—</div></div>
          <div><div class="stat-label">站点</div><div id="caSite">—</div></div>
          <div><div class="stat-label">服务端实例</div><div id="caServerId" class="mono">—</div></div>
          <div><div class="stat-label">最后成功同步</div><div id="caLastSuccess">—</div></div>
          <div><div class="stat-label">待确认本地回执</div><div id="caPending">0</div></div>
        </div>
        <label class="row" style="gap:10px;align-items:flex-start;margin-bottom:12px;cursor:pointer">
          <input type="checkbox" id="caEnabledInput" style="width:16px;height:16px;margin-top:3px" />
          <span><b>允许本站点接收服务端群控任务（刷新 / 点灯 / 功耗 / 重启）</b><span class="stat-label" style="display:block;margin-top:2px">开启后 ControlAgent 才轮询并领取任务；暂停立即停止领取新任务，已开始的刷新或本地批量动作会收尾并如实上报。不会回退明文或非 Mux 通道。</span></span>
        </label>
        <label class="row" style="gap:10px;align-items:flex-start;margin-bottom:14px;cursor:pointer">
          <input type="checkbox" id="caNetworkInput" style="width:16px;height:16px;margin-top:3px" />
          <span><b>允许远程修改网络/IP（独立高风险开关，默认关闭）</b><span class="stat-label" style="display:block;margin-top:2px">即使远程群控已开启，此开关未开启时库存中的网络能力仍为 false，服务端预检和站点最终执行都会拒绝。开启前请确认现场可恢复；操作仍需管理员在服务端页面提交并确认高风险提示。</span></span>
        </label>
        <div class="card" style="margin:0 0 12px;padding:12px;background:var(--bg2,transparent)">
          <div class="card-title" style="font-size:15px">站点本地矿池模板（钱包/矿工名模板/密码只留本机）</div>
          <div class="stat-label" style="margin:4px 0 8px">服务端只接收模板 ID 与名称，管理员选择模板后，站点执行时才会在本机读取实际矿池参数。请确认本机文件权限仅当前系统用户可读。</div>
          <div class="row" style="gap:8px;flex-wrap:wrap">
            <input id="caTplName" placeholder="模板名称（最多 64 字）" maxlength="64" style="width:170px" />
            <input id="caTplUrl" placeholder="stratum+tcp://pool.example:3333" maxlength="300" style="width:245px" />
            <input id="caTplUser" placeholder="矿工名模板 wallet.{ip3}" maxlength="256" style="width:210px" />
            <input id="caTplPass" type="password" autocomplete="new-password" placeholder="矿池密码（保存后不回显）" maxlength="256" style="width:190px" />
            <button type="button" class="btn-sm btn-primary" id="caTplSave">保存模板</button>
          </div>
          <div id="caTplList" style="margin-top:8px"></div>
        </div>
        <div class="row" style="gap:8px;flex-wrap:wrap">
          <button type="button" class="btn-sm" id="caRefreshBtn">刷新状态</button>
          <button type="button" class="btn-sm" id="caUnenrollBtn" style="color:var(--red)">解除纳管并删除本地凭据</button>
        </div>
        <div class="stat-label" style="margin-top:10px;line-height:1.7">安全说明：本地只保存 Ed25519 私钥与执行回执（仅当前系统用户可读）；服务端只保存公钥。接入码、私钥和签名不会显示在本页面或写入日志。暂停或解除纳管首先在本地生效；解除时若通知服务端失败，请管理员在后台撤销该代理。</div>
      </div>`;
    const enrollBtn = document.getElementById("caEnrollBtn");
    const enableInput = document.getElementById("caEnabledInput");
    const networkInput = document.getElementById("caNetworkInput");
    enrollBtn.addEventListener("click", async () => {
      if (busy) return;
      const input = document.getElementById("caTokenInput");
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
        enableInput.disabled = false;
        C.toast(e.message || "切换失败", true);
      } finally {
        busy = false;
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
        networkInput.disabled = false;
        C.toast(e.message || "切换网络高风险开关失败", true);
      } finally {
        busy = false;
      }
    });
    document.getElementById("caTplSave").addEventListener("click", async () => {
      if (busy) return;
      busy = true;
      try {
        const name = document.getElementById("caTplName").value.trim();
        const url = document.getElementById("caTplUrl").value.trim();
        const user = document.getElementById("caTplUser").value.trim();
        const pass = document.getElementById("caTplPass").value;
        if (!name || !url) throw new Error("请填写模板名称与矿池 URL");
        const d = await C.api("/api/control-agent/pool-templates", "POST", { name, pools: [{ url, user_template: user, pass }] });
        if (!d.ok) throw new Error(d.error || "保存矿池模板失败");
        document.getElementById("caTplName").value = "";
        document.getElementById("caTplUrl").value = "";
        document.getElementById("caTplUser").value = "";
        document.getElementById("caTplPass").value = "";
        C.toast("矿池模板已仅保存在本机");
        loadTemplates();
      } catch (e) {
        C.toast(e.message || "保存矿池模板失败", true);
      } finally {
        busy = false;
      }
    });
    document.getElementById("caRefreshBtn").addEventListener("click", () => refresh(true));
    document.getElementById("caUnenrollBtn").addEventListener("click", async () => {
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
  }

  function setBadge(id, text, cls) {
    const el = document.getElementById(id);
    if (!el) return;
    el.textContent = text;
    el.className = "badge" + (cls ? " " + cls : "");
  }

  function renderStatus() {
    if (!mounted) return;
    const s = status || {};
    const enrolled = !!s.enrolled;
    const enabled = !!s.remote_control_enabled;
    setBadge("caEnrollBadge", enrolled ? "已纳管" : "未纳管", enrolled ? "b-green" : "b-gray");
    setBadge("caEnabledBadge", enabled ? "已开启" : "已暂停", enabled ? "b-blue" : "b-gray");
    document.getElementById("caAgentId").textContent = s.agent_id || "—";
    document.getElementById("caSite").textContent = s.site_name ? `${s.site_name}${s.site_id ? " · " + s.site_id : ""}` : "—";
    document.getElementById("caServerId").textContent = s.server_id || "—";
    document.getElementById("caLastSuccess").textContent = s.last_success_at_ts ? C.fmtStamp(s.last_success_at_ts, "—") : "尚未同步";
    document.getElementById("caPending").textContent = String(s.pending_local_receipts || 0);
    const enrollRow = document.getElementById("caEnrollRow");
    enrollRow.classList.toggle("hidden", enrolled);
    const input = document.getElementById("caEnabledInput");
    input.checked = enabled;
    input.disabled = busy || !enrolled || !s.ready;
    const netInput = document.getElementById("caNetworkInput");
    netInput.checked = !!s.allow_remote_network;
    netInput.disabled = busy || !enrolled || !s.ready;
    const unenroll = document.getElementById("caUnenrollBtn");
    unenroll.classList.toggle("hidden", !enrolled);
    unenroll.disabled = busy;
    const errBox = document.getElementById("caError");
    const errs = [];
    if (s.init_error) errs.push("本地凭据/回执异常：" + s.init_error);
    if (!s.transport_ready) errs.push("当前 Mux 隧道未启用；ControlAgent 不会降级到非 Mux 通道。");
    if (s.server_unsupported) errs.push("当前服务端不支持群控协议，请升级服务端。");
    if (s.last_error) errs.push("最近错误：" + s.last_error + (s.consecutive_failures ? `（连续失败 ${s.consecutive_failures} 次）` : ""));
    errBox.textContent = errs.join("；");
    errBox.classList.toggle("hidden", errs.length === 0);
  }

  function renderTemplates(items) {
    const root = document.getElementById("caTplList");
    if (!root) return;
    root.textContent = "";
    if (!Array.isArray(items) || !items.length) {
      const empty = document.createElement("span");
      empty.className = "stat-label";
      empty.textContent = "尚无本地矿池模板。模板只保存在站点本机，服务端仅收到 ID 与名称摘要。";
      root.appendChild(empty);
      return;
    }
    for (const t of items) {
      const row = document.createElement("div");
      row.className = "row";
      row.style.cssText = "gap:8px;margin-top:6px;flex-wrap:wrap";
      const label = document.createElement("span");
      const first = t.pools && t.pools[0] ? t.pools[0] : {};
      label.textContent = `${t.name || "未命名"} · ${first.url || "—"} · 密码${first.pass_set ? "已设置" : "未设置"} · ${t.id || ""}`;
      row.appendChild(label);
      const del = document.createElement("button");
      del.type = "button";
      del.className = "btn-sm";
      del.textContent = "删除模板";
      del.addEventListener("click", async () => {
        if (busy || !window.confirm("确认删除该站点本地矿池模板？已排队任务如果引用该模板将跳过并报告缺失，不会回退到明文通道。")) return;
        busy = true;
        try {
          const d = await C.api("/api/control-agent/pool-templates/delete", "POST", { id: t.id });
          if (!d.ok) throw new Error(d.error || "删除矿池模板失败");
          renderTemplates(d.templates || []);
          C.toast("本地矿池模板已删除");
        } catch (e) {
          C.toast(e.message || "删除矿池模板失败", true);
        } finally {
          busy = false;
        }
      });
      row.appendChild(del);
      root.appendChild(row);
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
    try {
      const d = await C.api("/api/control-agent/status");
      if (!d.ok) throw new Error(d.error || "读取群控接入状态失败");
      status = d.status || {};
      renderStatus();
      loadTemplates();
      if (manual) C.toast("群控接入状态已刷新");
    } catch (e) {
      if (manual) C.toast(e.message || "读取状态失败", true);
    }
  }

  function onShow() {
    skeleton();
    refresh(false);
  }
  window.AeroControlPanel = { onShow, refresh };
  if (C.getActiveView() === "fleet") onShow();
  setInterval(() => {
    const login = document.getElementById("cliLoginView");
    if (C.getActiveView() === "fleet" && login && login.classList.contains("hidden")) refresh(false);
  }, 5000);
})();
