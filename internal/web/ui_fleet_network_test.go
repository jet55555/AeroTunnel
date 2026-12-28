package web

import (
	"strings"
	"testing"
)

func TestFleetBatchNetworkAndNonLiveHistoryContract(t *testing.T) {
	js := string(ClientFleetJS)
	for _, want := range []string{
		`id="flBatchNetBtn"`,
		`id="flBatchNetModal"`,
		`id="flBatchNetRows"`,
		`id="flDoBatchNetBtn"`,
		`id="flBatchNetMode"`,
		`/?aero_proxy=1`,
		`#fleetView .fl-model-link`,
		`const directBackendHref = 'http://' + m.ip + '/';`,
		`<a href="${C.esc(directBackendHref)}" target="_blank" rel="noopener" onclick="event.stopPropagation()" class="fl-model-link"`,
		`function openBatchNetworkModal`,
		`function syncBatchNetworkFields`,
		`function submitBatchNetwork`,
		`'/api/fleet/batch/network', 'POST'`,
		`targets: isStatic ? targets : {}`,
		`逐台目标 IP（静态模式默认保留当前 IP，可逐台修改）`,
		`data-batch-net-ip`,
		`default to each`,
		`默认保留每台当前 IP，可逐台修改目标 IP`,
		`请在路由器 DHCP 池中排除这些地址，避免后续再次分配冲突`,
		`不支持此模式，将逐项报错`,
		`任务将按列表顺序串行执行`,
		`最近一次本系统下发（非实时回读）`,
		`最近一次本系统下发记录（非实时回读）`,
		`上方为矿机实时回读；本记录仅表示本系统最近一次成功下发，不替代实时状态。`,
		`仅表示本系统最近一次成功下发的配置，不代表矿机当前已生效；本次未取得实时回读。`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_fleet.js missing fleet network/history contract: %s", want)
		}
	}
}
