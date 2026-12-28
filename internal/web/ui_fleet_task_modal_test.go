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
