package server

import (
	"testing"

	"aerotunnel/internal/fleetcontrol"
)

func mismatchTestInventory() []fleetcontrol.InventoryMiner {
	return []fleetcontrol.InventoryMiner{
		{
			IP: "192.0.2.11", MAC: "02:00:5E:00:05:11", Brand: "Antminer", Model: "S21", Status: "online",
			HashrateGHS: 200, WorkerIPMismatch: true, CanRefresh: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.12", MAC: "02:00:5E:00:05:12", Brand: "Antminer", Model: "S21", Status: "online",
			HashrateGHS: 200, WorkerIPMismatch: false, CanRefresh: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.13", MAC: "02:00:5E:00:05:13", Brand: "Antminer", Model: "S21", Status: "online",
			HashrateGHS: 0, WorkerIPMismatch: false, CanRefresh: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.14", MAC: "02:00:5E:00:05:14", Brand: "Antminer", Model: "S21", Status: "warn",
			HashrateGHS: 180, WorkerIPMismatch: true, CanRefresh: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
		{
			IP: "192.0.2.15", MAC: "02:00:5E:00:05:15", Brand: "Antminer", Model: "S21", Status: "online",
			HashrateGHS: 210, WorkerIPMismatch: true, CanRefresh: true,
			UpdatedAtTs: 1800000000000, LastSuccessTs: 1800000000000,
		},
	}
}

func TestFleetListMinersPinMismatchAndStatusFilter(t *testing.T) {
	h, clk := newFleetTestHub(t)
	seedSortTestAgent(t, h, clk, "测试站点", mismatchTestInventory())

	// Without pinning, only the original two abnormal tiers stay ahead.
	got := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 50})
	want := []string{"192.0.2.13", "192.0.2.14", "192.0.2.11", "192.0.2.12", "192.0.2.15"}
	if !equalStrings(got, want) {
		t.Fatalf("default order=%v want %v", got, want)
	}
	// With pinning, mismatched healthy miners are tier 2, before healthy matches
	// (tier 3) and across page boundaries.
	pinned := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 50, PinMismatch: true})
	wantPinned := []string{"192.0.2.13", "192.0.2.14", "192.0.2.11", "192.0.2.15", "192.0.2.12"}
	if !equalStrings(pinned, wantPinned) {
		t.Fatalf("pinned order=%v want %v", pinned, wantPinned)
	}
	page1 := listMinerIPs(h, clk, fleetMinerQuery{Page: 1, PageSize: 2, PinMismatch: true})
	page2 := listMinerIPs(h, clk, fleetMinerQuery{Page: 2, PageSize: 2, PinMismatch: true})
	page3 := listMinerIPs(h, clk, fleetMinerQuery{Page: 3, PageSize: 2, PinMismatch: true})
	if !equalStrings(page1, []string{"192.0.2.13", "192.0.2.14"}) ||
		!equalStrings(page2, []string{"192.0.2.11", "192.0.2.15"}) ||
		!equalStrings(page3, []string{"192.0.2.12"}) {
		t.Fatalf("mismatch tier not pinned across pages: p1=%v p2=%v p3=%v", page1, page2, page3)
	}

	for _, status := range []string{"ip_mismatch", "ipmismatch", "mismatch"} {
		items, total, _, _ := h.ListMiners(fleetMinerQuery{Status: status, Page: 1, PageSize: 50}, clk.now().UnixMilli())
		if total != 3 || len(items) != 3 {
			t.Fatalf("status=%s total=%d items=%d want 3", status, total, len(items))
		}
		for _, it := range items {
			if !it.WorkerIPMismatch {
				t.Fatalf("status=%s returned a matching miner: %+v", status, it)
			}
		}
	}
}
