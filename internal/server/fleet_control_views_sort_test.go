package server

import (
	"testing"

	"aerotunnel/internal/fleetcontrol"
)

func sortTestInventory() []fleetcontrol.InventoryMiner {
	return []fleetcontrol.InventoryMiner{
		{
			IP: "192.0.2.30", MAC: "02:00:5E:00:01:30", Brand: "AvalonMiner", Model: "A1566", Status: "online",
			HashrateGHS: 0, HashrateAvgGHS: 0, ChainsTotal: 3, ChainsAlive: 2,
			PowerWatts: 2810, PowerMode: "normal", TempChipAvg: 74, TempChipMax: 78, UptimeSec: 300,
			Pool:       &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-a.f2pool.com:1314", WorkerTemplate: "zz"},
			CanRefresh: true, CanReboot: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.12", MAC: "02:00:5E:00:01:12", Brand: "Antminer", Model: "S21 Pro", Status: "warn",
			HashrateGHS: 58, HashrateAvgGHS: 61, ChainsTotal: 3, ChainsAlive: 3,
			PowerWatts: 3510, PowerMode: "normal", TempChipAvg: 82, TempChipMax: 85, UptimeSec: 100,
			Pool:       &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-c.f2pool.com:1314", WorkerTemplate: "bb"},
			CanRefresh: true, CanReboot: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.10", MAC: "02:00:5E:00:01:10", Brand: "Antminer", Model: "S21 200T", Status: "online",
			HashrateGHS: 234, HashrateAvgGHS: 230, ChainsTotal: 3, ChainsAlive: 3,
			PowerWatts: 3500, PowerMode: "low", TempChipAvg: 68, TempChipMax: 70, UptimeSec: 500,
			Pool:       &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-e.f2pool.com:1314", WorkerTemplate: "aa"},
			CanRefresh: true, CanReboot: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
	}
}

func sortTestInventoryB() []fleetcontrol.InventoryMiner {
	return []fleetcontrol.InventoryMiner{
		{
			IP: "203.0.113.5", MAC: "02:00:5E:00:02:05", Brand: "Whatsminer", Model: "M50S", Status: "online",
			HashrateGHS: 0, HashrateAvgGHS: 0, ChainsTotal: 3, ChainsAlive: 1,
			PowerWatts: 3000, PowerMode: "normal", TempChipAvg: 55, TempChipMax: 60, UptimeSec: 400,
			Pool:       &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-b.f2pool.com:1314", WorkerTemplate: "cc"},
			CanRefresh: true, CanReboot: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.40", MAC: "02:00:5E:00:02:40", Brand: "AvalonMiner", Model: "A1566", Status: "online",
			HashrateGHS: 126, HashrateAvgGHS: 125, ChainsTotal: 3, ChainsAlive: 3,
			PowerWatts: 3276, PowerMode: "low", TempChipAvg: 65, TempChipMax: 68, UptimeSec: 200,
			Pool:       &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-f.f2pool.com:1314", WorkerTemplate: "dd"},
			CanRefresh: true, CanReboot: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.41", MAC: "02:00:5E:00:02:41", Brand: "Antminer", Model: "S19 Pro", Status: "offline",
			HashrateGHS: 110, HashrateAvgGHS: 105, ChainsTotal: 3, ChainsAlive: 3,
			PowerWatts: 3200, PowerMode: "normal", TempChipAvg: 0, TempChipMax: 0, UptimeSec: 50,
			Pool:       &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-d.f2pool.com:1314", WorkerTemplate: "ee"},
			CanRefresh: true, CanReboot: false,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
	}
}

func seedSortTestAgent(t *testing.T, h *FleetControlHub, clk *fleetTestClock, siteName string, miners []fleetcontrol.InventoryMiner) {
	t.Helper()
	info, err := h.IssueEnrollmentToken(siteName, 120, "admin")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	cred := fleetTestEnroll(t, h, info.Token, siteName+"-agent")
	if _, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{
		AgentVersion: "2.0.2-test", Capabilities: []string{"refresh"},
		Inventory: &fleetcontrol.InventorySnapshot{CapturedAtTs: clk.now().UnixMilli(), Miners: miners},
	}); err != nil {
		t.Fatalf("sync inventory: %v", err)
	}
}

func listMinerIPs(h *FleetControlHub, clk *fleetTestClock, q fleetMinerQuery) []string {
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.PageSize <= 0 {
		q.PageSize = 50
	}
	items, _, _, _ := h.ListMiners(q, clk.now().UnixMilli())
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.IP)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestFleetListMinersPinsAbnormalAcrossSitesAndAllSorts(t *testing.T) {
	h, clk := newFleetTestHub(t)
	seedSortTestAgent(t, h, clk, "青海-A区", sortTestInventory())
	seedSortTestAgent(t, h, clk, "四川-C区", sortTestInventoryB())

	// Default IP sort: abnormal tiers (0 算力 → 异常/告警) are pinned globally,
	// so page 1 contains abnormal miners from BOTH sites before normal miners.
	got := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 50})
	want := []string{"192.0.2.30", "203.0.113.5", "192.0.2.12", "192.0.2.41", "192.0.2.10", "192.0.2.40"}
	if !equalStrings(got, want) {
		t.Fatalf("default sort order=%v want %v", got, want)
	}
	page1 := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 2})
	page2 := listMinerIPs(h, clk, fleetMinerQuery{Page: 2, PageSize: 2})
	if !equalStrings(page1, []string{"192.0.2.30", "203.0.113.5"}) || !equalStrings(page2, []string{"192.0.2.12", "192.0.2.41"}) {
		t.Fatalf("abnormal miners not pinned to first page across sites: page1=%v page2=%v", page1, page2)
	}

	cases := []struct {
		name  string
		sort  string
		order string
		want  []string
	}{
		{"ip desc still pins tiers", "ip", "desc", []string{"203.0.113.5", "192.0.2.30", "192.0.2.41", "192.0.2.12", "192.0.2.40", "192.0.2.10"}},
		{"hashrate desc plus hash alias", "hash", "desc", []string{"203.0.113.5", "192.0.2.30", "192.0.2.41", "192.0.2.12", "192.0.2.10", "192.0.2.40"}},
		{"avg_hash desc", "avg_hash", "desc", []string{"203.0.113.5", "192.0.2.30", "192.0.2.41", "192.0.2.12", "192.0.2.10", "192.0.2.40"}},
		{"model asc", "model", "asc", []string{"192.0.2.30", "203.0.113.5", "192.0.2.41", "192.0.2.12", "192.0.2.10", "192.0.2.40"}},
		{"chains desc", "chains", "desc", []string{"192.0.2.30", "203.0.113.5", "192.0.2.41", "192.0.2.12", "192.0.2.40", "192.0.2.10"}},
		{"temp desc", "temp", "desc", []string{"192.0.2.30", "203.0.113.5", "192.0.2.12", "192.0.2.41", "192.0.2.10", "192.0.2.40"}},
		{"power desc", "power", "desc", []string{"203.0.113.5", "192.0.2.30", "192.0.2.12", "192.0.2.41", "192.0.2.10", "192.0.2.40"}},
		{"pool_user asc", "pool_user", "asc", []string{"203.0.113.5", "192.0.2.30", "192.0.2.12", "192.0.2.41", "192.0.2.10", "192.0.2.40"}},
		{"pool_url asc", "pool_url", "asc", []string{"192.0.2.30", "203.0.113.5", "192.0.2.12", "192.0.2.41", "192.0.2.10", "192.0.2.40"}},
		{"uptime desc", "uptime", "desc", []string{"203.0.113.5", "192.0.2.30", "192.0.2.12", "192.0.2.41", "192.0.2.10", "192.0.2.40"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 50, Sort: tc.sort, Order: tc.order})
			if !equalStrings(got, tc.want) {
				t.Fatalf("sort=%s order=%s got=%v want=%v", tc.sort, tc.order, got, tc.want)
			}
			// Abnormal rows must stay on the first page for every sort column.
			p1 := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 2, Sort: tc.sort, Order: tc.order})
			if len(p1) != 2 || (p1[0] != "192.0.2.30" && p1[0] != "203.0.113.5") || (p1[1] != "192.0.2.30" && p1[1] != "203.0.113.5") {
				t.Fatalf("sort=%s order=%s first page lost pinned abnormal rows: %v", tc.sort, tc.order, p1)
			}
		})
	}
}
