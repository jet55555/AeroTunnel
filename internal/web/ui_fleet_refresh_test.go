package web

import (
	"strings"
	"testing"
)

// TestFleetRefreshButtonRefreshesSelectedOnly locks the header refresh button to
// the currently checked miners; refreshing the whole ledger must not be the
// default behavior of the visible refresh button.
func TestFleetRefreshButtonRefreshesSelectedOnly(t *testing.T) {
	js := string(ClientFleetJS)
	for _, want := range []string{
		`id="flRefreshBtn" title="只刷新当前勾选的矿机"`,
		`请先勾选需要刷新的矿机`,
		`const ips = Array.from(selectedIPs);`,
		`C.api('/api/fleet/refresh', 'POST', { ips })`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("client_fleet.js missing selected-only refresh contract: %s", want)
		}
	}
	for _, forbidden := range []string{
		`正在刷新全部已知矿机状态`,
		`C.api('/api/fleet/refresh', 'POST', { ips: [] })`,
	} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("client_fleet.js still refreshes all miners from header button: %s", forbidden)
		}
	}
}
