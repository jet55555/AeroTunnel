package web

import (
	"strings"
	"testing"
)

func TestFleetSortHeadersAndUnifiedRowGradientStaticContract(t *testing.T) {
	server := string(ServerHTML)
	for _, want := range []string{
		`data-fc-sort="ip"`, `data-fc-sort="model"`, `data-fc-sort="status"`,
		`data-fc-sort="hashrate"`, `data-fc-sort="avg_hash"`, `data-fc-sort="chains"`,
		`data-fc-sort="temp"`, `data-fc-sort="power"`, `data-fc-sort="pool_user"`,
		`data-fc-sort="pool_url"`, `data-fc-sort="uptime"`,
		`id="fcSortV202"`,
		`tr.fc-miner-row.zero{background:linear-gradient(90deg,rgba(224,49,49,.12),rgba(224,49,49,.025) 60%,transparent)}`,
		`tr.fc-miner-row.warn{background:linear-gradient(90deg,rgba(217,119,6,.11),rgba(217,119,6,.02) 60%,transparent)}`,
		`<option value="avg_hash">按平均算力</option><option value="chains">按算力板</option>`,
	} {
		if !strings.Contains(server, want) {
			t.Fatalf("server.html missing sort contract %q", want)
		}
	}
	for _, forbidden := range []string{
		`tr.fc-miner-row.zero td{background:linear-gradient`,
		`tr.fc-miner-row.warn td{background:linear-gradient`,
	} {
		if strings.Contains(server, forbidden) {
			t.Fatalf("server.html still applies per-cell abnormal gradient %q", forbidden)
		}
	}
	js := string(ServerFleetControlJS)
	for _, want := range []string{
		`function syncMinerSortHeaders()`,
		`function applyMinerSort(field)`,
		`data-fc-sort`,
		`aria-sort`,
		`MINER_SORT_DESC_DEFAULT`,
	} {
		if !strings.Contains(js, want) {
			t.Fatalf("server_fleet_control.js missing sort contract %q", want)
		}
	}
	clientFleet := string(ClientFleetJS)
	for _, want := range []string{
		`tr.fl-row-zero { background:linear-gradient(90deg, rgba(255,128,128,.11), rgba(255,128,128,.025) 60%, transparent); }`,
		`tr.fl-row-zero td, #fleetView .fl-table tbody tr.fl-row-hot td { background:transparent; }`,
	} {
		if !strings.Contains(clientFleet, want) {
			t.Fatalf("client_fleet.js missing unified row gradient %q", want)
		}
	}
	for _, forbidden := range []string{
		`tr.fl-row-zero td { background:linear-gradient`,
		`tr.fl-row-hot td { background:linear-gradient`,
	} {
		if strings.Contains(clientFleet, forbidden) {
			t.Fatalf("client_fleet.js still applies per-cell abnormal gradient %q", forbidden)
		}
	}
}
