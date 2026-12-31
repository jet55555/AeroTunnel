package gpucontrol

import "testing"

func TestNormalizeInventoryOCFields(t *testing.T) {
	core := 75.0
	mem := -120.0
	badCore := 999.0
	badMem := -9999.0
	snap := &InventorySnapshot{Hosts: []GPUHost{{
		HostID: "gh_0123456789abcdef",
		GPUs: []GPUDevice{{
			DeviceID:      "nvidia:0",
			CoreOffsetMHz: &core,
			MemOffsetMHz:  &mem,
			FanMode:       "manual",
			OCState:       "applied",
			OCError:       "some error",
			OCUpdatedAt:   1700000000,
		}, {
			DeviceID:      "nvidia:1",
			CoreOffsetMHz: &badCore,
			MemOffsetMHz:  &badMem,
			FanMode:       "invalid",
			OCState:       "bogus",
			OCUpdatedAt:   -5,
		}},
	}}}
	out := NormalizeInventory(snap)
	if out == nil || len(out.Hosts) != 1 || len(out.Hosts[0].GPUs) != 2 {
		t.Fatalf("normalize result: %+v", out)
	}
	g0 := out.Hosts[0].GPUs[0]
	if g0.CoreOffsetMHz == nil || *g0.CoreOffsetMHz != 75 || g0.MemOffsetMHz == nil || *g0.MemOffsetMHz != -120 ||
		g0.FanMode != "manual" || g0.OCState != "applied" || g0.OCError != "some error" || g0.OCUpdatedAt != 1700000000 {
		t.Fatalf("valid OC fields lost: %+v", g0)
	}
	g1 := out.Hosts[0].GPUs[1]
	if g1.CoreOffsetMHz != nil || g1.MemOffsetMHz != nil || g1.FanMode != "" || g1.OCState != "" || g1.OCUpdatedAt != 0 {
		t.Fatalf("invalid OC fields not sanitized: %+v", g1)
	}
}
