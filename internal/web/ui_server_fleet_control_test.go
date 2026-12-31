package web

import (
	"strings"
	"testing"
)

func TestServerFleetControlUIStaticContract(t *testing.T) {
	html := string(ServerHTML)
	js := string(ServerFleetControlJS)
	for _, want := range []string{
		`data-tab="fleet-management"`, `id="tab-fleet-management"`, `id="fcEnrollForm"`,
		`data-fc-sub="faults"`, `id="fcPoolDialog"`, `id="fcNetDialog"`, `id="fcNetCurrent"`, `id="fcPoolSmart"`,
		`id="fcRefreshSelBtn"`, `id="fcMinersBody"`, `id="fcOpsBody"`, `id="fcAuditBody"`,
		`id="fcActionSelect"`, `value="blink_on"`, `value="power_low"`, `value="reboot"`, `value="tag"`, `id="fcExportBtn"`,
		`value="set_pools"`, `value="set_network"`, `value="scan"`, `value="diag"`, `id="fcNetworkSwitch"`,
		`id="fcMaintEnabled"`, `id="fcMaintStart"`, `id="fcMaintEnd"`, `id="fcMaintSave"`,
		`class="fc-safety-grid"`, `群控安全设置`, `不会自动执行任何任务`, `服务端高风险开关`,
		`维护窗口（服务器本地时间）`, `不会自动排程、自动确认或自动重试`, `fc-maint-field`,
		`id="fcSafetyBtn"`, `id="fcSafetyModal"`, `id="fcSafetyCloseBtn"`,
		`class="fc-action-bar"`, `class="btn-primary fc-action-run"`,
		`class="card fc-kpi-strip"`, `id="fcSitePickerBtn"`, `id="fcSelectZeroBtn"`,
		`id="fcLastSync"`, `id="fcMinerMoreModal"`, `aero_server_active_tab`,
		`id="fcBrandChips"`, `id="fcColumnsBtn"`, `id="fcColumnsModal"`, `id="fcColsGrid"`,
		`id="fcMinersTable"`, `id="fcMinersCards"`, `id="fcCheckAll"`, `id="fcDensityBtn"`,
		`id="fcScanBtn"`, `id="fcPwdQuickBtn"`, `id="fcCfgBtn"`,
		`id="fcToolbarRefreshSelBtn"`, `id="fcCsvBtn"`,
		`data-fc-col="hash"`, `data-fc-col="avg_hash"`, `data-fc-col="chains"`,
		`data-fc-col="temp"`, `data-fc-col="pool_user"`, `data-fc-col="pool_url"`, `data-fc-col="uptime"`,
		`class="fc-model-group"`, `class="fc-panel-top"`, `class="fc-selection-row"`,
		`min-width:1060px`, `assets/server_fleet_control.js?v=2.1.11`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("server.html missing fleet-control contract %q", want)
		}
	}
	for _, want := range []string{
		`/api/fleet-control/overview`, `/api/fleet-control/agents/enroll-token`,
		`/api/fleet-control/operations/preflight`, `/api/fleet-control/operations`,
		`esc(`, `fmtStamp(`, `fmtClock(`, `idempotency_key: randomKey()`,
		`confirmation_phrase`, `window.prompt`, `[data-fc-op-confirm]`,
		`fcSafetyBtn`, `fcSafetyModal`, `Escape`, `closeOpDetail`,
		`data-fc-miner`, `[data-fc-revoke]`, `blink_on:`, `reboot:`, `/api/fleet-control/export.csv`,
		`const minerKey`, `data-fc-miner-key`, `dataset.fcMinerKey`, `agent_revoked`,
		`/api/fleet-control/settings`, `network_control_enabled`, `confirmation_phrase`,
		`maintenance_window_enabled`, `maintenance_window_start`, `maintenance_window_end`,
		`set_pools:`, `set_network:`, `诊断包`, `pool_templates`,
		`/api/fleet-control/pool-presets`, `submitPoolDialog`, `submitNetDialog`, `fcNetUseCurrent`,
		`aero_server_fleet_sub`, `selectAllZeroMiners`, `openMinerMoreModal`, `runSingleMinerAction`,
		`renderBrandChips`, `applyServerColumnVisibility`, `FC_COLUMN_DEFS`, `aero_server_fleet_columns`,
		`aero_server_fleet_density`, `syncRunBtn`, `serverHashText`, `serverChainHtml`, `serverTempText`,
		`serverPowerText`, `title="更多信息" aria-label="更多信息"`, `data-fc-miner-row`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("server_fleet_control.js missing contract %q", want)
		}
	}
	for _, forbidden := range []string{
		`action: "scan"`, `action: "diag"`, `eval(`, `document.cookie`,
		`http://`, `https://`, `<script src="http`,
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("Stage A server UI contains forbidden contract %q", forbidden)
		}
	}
	// Removing the preview-only dangerous controls is part of the Stage A gate.
	for _, old := range []string{`id="fcReloadOpsBtn"`} {
		if strings.Contains(html, old) {
			t.Fatalf("Stage A page still exposes unapproved action contract %q", old)
		}
	}
	// Task details must be a centered modal, not a long card after the table.
	if !strings.Contains(html, `id="fcOpDetail" class="modal-mask hidden"`) {
		t.Fatal("task detail is not rendered as a modal")
	}
}

func TestClientControlPanelStaticContract(t *testing.T) {
	html := string(ClientHTML)
	js := string(ClientControlJS)
	for _, want := range []string{
		`id="controlAgentMount"`, `assets/client_control.js?v=2.1.11`,
		`window.AeroControlPanel`, `window.AeroControlPanel.onShow()`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("client.html missing control panel hook %q", want)
		}
	}
	for _, want := range []string{
		`/api/control-agent/status`, `/api/control-agent/enroll`,
		`/api/control-agent/enabled`, `/api/control-agent/unenroll`,
		`/api/control-agent/network-enabled`, `/api/control-agent/pool-templates`,
		`caNetworkInput`, `caTplSave`, `caTplCancel`, `caTplFormErr`, `allow_remote_network`,
		`input.value = ""`, `不会自动开启远程群控`, `fmtStamp(`, `textContent`,
		`默认关闭`, `不会回退明文或非 Mux 通道`,
		`caPanelTitle`, `verTag`, `服务端群控接入`,
		`ca-tpl-panel`, `模板名称`, `矿池地址`, `矿工名 / 钱包模板`, `矿池密码`, `矿工模板`, `密码状态`,
		`已保存模板（`, `编辑模板`, `删除模板`, `更新模板`, `取消编辑`,
		`已设置（不回显）`, `未设置`, `startEditTemplate`, `renderVersionTitle`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_control.js missing contract %q", want)
		}
	}
	for _, forbidden := range []string{`private_key_seed`, `document.cookie`, `eval(`, `http://`, `https://`, `localStorage.setItem("caToken`, `服务端群控接入 · v1.7`} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("client_control.js contains forbidden contract %q", forbidden)
		}
	}
}
