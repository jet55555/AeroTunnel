package web

import (
	"strings"
	"testing"
)

func TestClientFleetJobProgressAndResultModalContract(t *testing.T) {
	js := string(ClientFleetJS)
	for _, want := range []string{
		`id="flJobModal"`,
		`id="flJobModalBadge"`,
		`id="flJobModalBar"`,
		`id="flJobModalResult"`,
		`id="flJobModalItems"`,
		`id="flJobModalCancelBtn"`,
		`id="flJobModalBgBtn"`,
		`id="flJobModalOkBtn"`,
		`id="flJobViewBtn"`,
		`function syncJobModal`,
		`function renderJobModal`,
		`function trackStartedJob`,
		`trackStartedJob(d)`,
		`syncJobModal(job, false)`,
		`任务已结束，逐台结果以站点实际上报为准`,
		`结束后会再次弹窗提示结果`,
		`部分成功`,
		`执行失败`,
		`/api/fleet/job/cancel`,
		`C.esc(it.ip)`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("client_fleet.js missing job progress/result modal contract %q", want)
		}
	}
	if !strings.Contains(string(ClientHTML), `client_fleet.js?v=1.6.11`) {
		t.Error("client.html must bump client_fleet.js asset version for the modal update")
	}
}

func TestServerFleetTaskProgressAndResultModalContract(t *testing.T) {
	html := string(ServerHTML)
	for _, want := range []string{
		`id="fcTaskModal"`,
		`id="fcTaskModalBadge"`,
		`id="fcTaskModalBanner"`,
		`id="fcTaskModalBar"`,
		`id="fcTaskModalResults"`,
		`id="fcTaskModalCancel"`,
		`id="fcTaskModalBg"`,
		`id="fcTaskModalClose"`,
		`class="fc-task-progress"`,
		`class="fc-task-banner"`,
		`assets/server_fleet_control.js?v=2.0.0-fleet5`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("server.html missing task progress/result modal contract %q", want)
		}
	}
	js := string(ServerFleetControlJS)
	for _, want := range []string{
		`function renderTaskModal`,
		`function openTaskModal`,
		`function hideTaskModal`,
		`function dismissTaskModal`,
		`function cancelTrackedTask`,
		`function trackOperation`,
		`function applyTrackedOp`,
		`taskResultSummaryText`,
		`taskResultBadge`,
		`结束后会再次弹窗提示结果`,
		`台 · 失败 ${failed} 台`,
		`esc(ip)`,
		`esc(msg)`,
		`/cancel`,
		`trackOperation(d.operation || { id: op.id, action: op.action, state: "queued" })`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("server_fleet_control.js missing task modal contract %q", want)
		}
	}
	for _, forbidden := range []string{"<tr><td>${ip}</td>", "eval("} {
		if strings.Contains(js, forbidden) {
			t.Errorf("server_fleet_control.js contains unsafe contract %q", forbidden)
		}
	}
}
