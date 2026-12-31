package gpucontrol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

const (
	testHost   = "gh_0123456789abcdef"
	testHost2  = "gh_fedcba9876543210"
	testMiner  = "xmrig-main"
	testDevice = "nvidia:0"
	testTpl    = "gmt_01234567"
)

func intPtr(v int) *int         { return &v }
func f64Ptr(v float64) *float64 { return &v }
func i64Ptr(v int64) *int64     { return &v }

func TestActionPolicy(t *testing.T) {
	cases := []struct {
		action      string
		allowed     bool
		risk        string
		maintenance bool
		riskAck     bool
	}{
		{ActionRefresh, true, RiskLow, false, false},
		{ActionMinerStart, true, RiskMedium, true, false},
		{ActionMinerStop, true, RiskMedium, true, false},
		{ActionMinerRestart, true, RiskMedium, true, false},
		{ActionApplyTemplate, true, RiskHigh, true, false},
		{ActionHostReboot, true, RiskHigh, true, true},
		{ActionTunePower, true, RiskHigh, true, true},
		{ActionTuneFan, true, RiskHigh, true, true},
		{ActionTuneClocks, true, RiskHigh, true, true},
		{ActionTuneReset, true, RiskHigh, true, true},
		{"reboot", false, "", false, false},
		{"", false, "", false, false},
	}
	for _, c := range cases {
		if got := IsAllowedAction(c.action); got != c.allowed {
			t.Errorf("IsAllowedAction(%q)=%v want %v", c.action, got, c.allowed)
		}
		if got := RiskForAction(c.action); got != c.risk {
			t.Errorf("RiskForAction(%q)=%q want %q", c.action, got, c.risk)
		}
		if got := RequiresMaintenanceWindow(c.action); got != c.maintenance {
			t.Errorf("RequiresMaintenanceWindow(%q)=%v want %v", c.action, got, c.maintenance)
		}
		if got := RequiresRiskAck(c.action); got != c.riskAck {
			t.Errorf("RequiresRiskAck(%q)=%v want %v", c.action, got, c.riskAck)
		}
	}
	if !IsTerminalState(StateSucceeded) || !IsTerminalState(StateUnknown) || IsTerminalState(StateQueued) {
		t.Fatal("terminal state classification wrong")
	}
	if !IsActiveState(StateQueued) || !IsActiveState(StateRunning) || IsActiveState(StateFailed) {
		t.Fatal("active state classification wrong")
	}
}

func TestNormalizeTargets(t *testing.T) {
	tooMany := make([]Target, 0, MaxTargetsPerOp+1)
	for i := 0; i <= MaxTargetsPerOp; i++ {
		id, _ := NewRandomID("gh_", 8)
		tooMany = append(tooMany, Target{HostID: id})
	}
	cases := []struct {
		name    string
		action  string
		targets []Target
		wantLen int
		wantErr bool
	}{
		{"refresh empty", ActionRefresh, nil, 0, false},
		{"refresh host", ActionRefresh, []Target{{HostID: testHost}}, 1, false},
		{"refresh with miner", ActionRefresh, []Target{{HostID: testHost, MinerID: testMiner}}, 0, true},
		{"miner start valid", ActionMinerStart, []Target{{HostID: testHost, MinerID: testMiner}}, 1, false},
		{"miner stop dedupe", ActionMinerStop, []Target{{HostID: testHost, MinerID: testMiner}, {HostID: testHost, MinerID: testMiner}}, 1, false},
		{"miner missing miner", ActionMinerStart, []Target{{HostID: testHost}}, 0, true},
		{"miner bad device", ActionMinerRestart, []Target{{HostID: testHost, MinerID: testMiner, DeviceID: testDevice}}, 0, true},
		{"apply template valid", ActionApplyTemplate, []Target{{HostID: testHost, MinerID: testMiner}}, 1, false},
		{"apply template empty", ActionApplyTemplate, nil, 0, true},
		{"host reboot host only", ActionHostReboot, []Target{{HostID: testHost}}, 1, false},
		{"host reboot with miner", ActionHostReboot, []Target{{HostID: testHost, MinerID: testMiner}}, 0, true},
		{"tune power valid", ActionTunePower, []Target{{HostID: testHost, DeviceID: testDevice}}, 1, false},
		{"tune power missing device", ActionTunePower, []Target{{HostID: testHost}}, 0, true},
		{"tune power with miner", ActionTunePower, []Target{{HostID: testHost, MinerID: testMiner, DeviceID: testDevice}}, 0, true},
		{"tune reset empty", ActionTuneReset, nil, 0, false},
		{"tune reset host+device", ActionTuneReset, []Target{{HostID: testHost, DeviceID: testDevice}}, 1, false},
		{"tune reset host only", ActionTuneReset, []Target{{HostID: testHost}}, 0, true},
		{"invalid host", ActionMinerStart, []Target{{HostID: "bad", MinerID: testMiner}}, 0, true},
		{"invalid miner path", ActionMinerStart, []Target{{HostID: testHost, MinerID: "../x"}}, 0, true},
		{"invalid device", ActionTunePower, []Target{{HostID: testHost, DeviceID: "bad device"}}, 0, true},
		{"unknown action", "nope", []Target{{HostID: testHost}}, 0, true},
		{"too many", ActionRefresh, tooMany, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := NormalizeTargets(c.action, c.targets)
			if (err != nil) != c.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, c.wantErr)
			}
			if !c.wantErr && len(got) != c.wantLen {
				t.Fatalf("len=%d want %d", len(got), c.wantLen)
			}
		})
	}
}

func TestValidateParams(t *testing.T) {
	cases := []struct {
		name   string
		action string
		params OperationParams
		ok     bool
	}{
		{"refresh empty", ActionRefresh, OperationParams{}, true},
		{"refresh delay", ActionRefresh, OperationParams{DelaySec: 1}, false},
		{"miner start empty", ActionMinerStart, OperationParams{}, true},
		{"miner stop template", ActionMinerStop, OperationParams{TemplateID: testTpl}, false},
		{"apply template valid", ActionApplyTemplate, OperationParams{TemplateID: testTpl}, true},
		{"apply template bad id", ActionApplyTemplate, OperationParams{TemplateID: "tpl_bad"}, false},
		{"apply template extra", ActionApplyTemplate, OperationParams{TemplateID: testTpl, DelaySec: 5}, false},
		{"reboot delay 0", ActionHostReboot, OperationParams{}, true},
		{"reboot delay 60", ActionHostReboot, OperationParams{DelaySec: 60}, true},
		{"reboot delay -1", ActionHostReboot, OperationParams{DelaySec: -1}, false},
		{"reboot delay 61", ActionHostReboot, OperationParams{DelaySec: 61}, false},
		{"power 50", ActionTunePower, OperationParams{Watts: intPtr(50)}, true},
		{"power 1200", ActionTunePower, OperationParams{Watts: intPtr(1200)}, true},
		{"power 49", ActionTunePower, OperationParams{Watts: intPtr(49)}, false},
		{"power 1201", ActionTunePower, OperationParams{Watts: intPtr(1201)}, false},
		{"power nil", ActionTunePower, OperationParams{}, false},
		{"power extra fan", ActionTunePower, OperationParams{Watts: intPtr(200), FanMode: "auto"}, false},
		{"fan auto", ActionTuneFan, OperationParams{FanMode: "auto"}, true},
		{"fan manual 20", ActionTuneFan, OperationParams{FanMode: "manual", FanPercent: intPtr(20)}, true},
		{"fan manual 100", ActionTuneFan, OperationParams{FanMode: "manual", FanPercent: intPtr(100)}, true},
		{"fan manual 19", ActionTuneFan, OperationParams{FanMode: "manual", FanPercent: intPtr(19)}, false},
		{"fan manual 101", ActionTuneFan, OperationParams{FanMode: "manual", FanPercent: intPtr(101)}, false},
		{"fan manual nil", ActionTuneFan, OperationParams{FanMode: "manual"}, false},
		{"fan auto percent", ActionTuneFan, OperationParams{FanMode: "auto", FanPercent: intPtr(50)}, false},
		{"fan empty mode", ActionTuneFan, OperationParams{}, false},
		{"fan bad mode", ActionTuneFan, OperationParams{FanMode: "turbo"}, false},
		{"clocks core min", ActionTuneClocks, OperationParams{CoreOffsetMHz: intPtr(-500)}, true},
		{"clocks core max", ActionTuneClocks, OperationParams{CoreOffsetMHz: intPtr(300)}, true},
		{"clocks core low", ActionTuneClocks, OperationParams{CoreOffsetMHz: intPtr(-501)}, false},
		{"clocks core high", ActionTuneClocks, OperationParams{CoreOffsetMHz: intPtr(301)}, false},
		{"clocks mem min", ActionTuneClocks, OperationParams{MemOffsetMHz: intPtr(-1000)}, true},
		{"clocks mem max", ActionTuneClocks, OperationParams{MemOffsetMHz: intPtr(1500)}, true},
		{"clocks mem low", ActionTuneClocks, OperationParams{MemOffsetMHz: intPtr(-1001)}, false},
		{"clocks mem high", ActionTuneClocks, OperationParams{MemOffsetMHz: intPtr(1501)}, false},
		{"clocks both", ActionTuneClocks, OperationParams{CoreOffsetMHz: intPtr(100), MemOffsetMHz: intPtr(500)}, true},
		{"clocks none", ActionTuneClocks, OperationParams{}, false},
		{"reset empty", ActionTuneReset, OperationParams{}, true},
		{"reset watts", ActionTuneReset, OperationParams{Watts: intPtr(200)}, false},
		{"unknown", "nope", OperationParams{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateParams(c.action, c.params)
			if (err == nil) != c.ok {
				t.Fatalf("err=%v want ok=%v", err, c.ok)
			}
		})
	}
}

func TestSummarizeResults(t *testing.T) {
	t1 := Target{HostID: testHost, MinerID: testMiner}
	t2 := Target{HostID: testHost2, MinerID: testMiner}
	okRes := func(t Target) OperationResult {
		return OperationResult{TargetKey: t.Key(), HostID: t.HostID, MinerID: t.MinerID, Status: ResultOK}
	}
	failedRes := func(t Target) OperationResult {
		return OperationResult{TargetKey: t.Key(), HostID: t.HostID, MinerID: t.MinerID, Status: ResultFailed, Code: "x"}
	}
	skippedRes := func(t Target) OperationResult {
		return OperationResult{TargetKey: t.Key(), HostID: t.HostID, MinerID: t.MinerID, Status: ResultSkipped}
	}

	sum, state, err := SummarizeResults([]Target{t1, t2}, []OperationResult{okRes(t1), okRes(t2)})
	if err != nil || state != StateSucceeded || sum.Total != 2 || sum.OK != 2 || sum.Failed != 0 || sum.Skipped != 0 {
		t.Fatalf("all ok: %+v %s %v", sum, state, err)
	}
	sum, state, err = SummarizeResults([]Target{t1, t2}, []OperationResult{okRes(t1), failedRes(t2)})
	if err != nil || state != StatePartial || sum.Total != 2 || sum.OK != 1 || sum.Failed != 1 {
		t.Fatalf("partial: %+v %s %v", sum, state, err)
	}
	sum, state, err = SummarizeResults([]Target{t1, t2}, []OperationResult{failedRes(t1), failedRes(t2)})
	if err != nil || state != StateFailed || sum.Failed != 2 || sum.OK != 0 {
		t.Fatalf("all failed: %+v %s %v", sum, state, err)
	}
	sum, state, err = SummarizeResults([]Target{t1, t2}, []OperationResult{okRes(t1), skippedRes(t2)})
	if err != nil || state != StatePartial || sum.OK != 1 || sum.Skipped != 1 || sum.Failed != 0 {
		t.Fatalf("ok+skipped: %+v %s %v", sum, state, err)
	}
	sum, state, err = SummarizeResults([]Target{t1, t2}, []OperationResult{skippedRes(t1), skippedRes(t2)})
	if err != nil || state != StateFailed || sum.Skipped != 2 || sum.OK != 0 {
		t.Fatalf("all skipped: %+v %s %v", sum, state, err)
	}
	// Missing result rows are synthesized as failures, never as success.
	sum, state, err = SummarizeResults([]Target{t1, t2}, []OperationResult{okRes(t1)})
	if err != nil || state != StatePartial || sum.Total != 2 || sum.OK != 1 || sum.Failed != 1 {
		t.Fatalf("missing result: %+v %s %v", sum, state, err)
	}
	sum, state, err = SummarizeResults([]Target{t1}, nil)
	if err != nil || state != StateFailed || sum.Failed != 1 || sum.OK != 0 {
		t.Fatalf("only missing result: %+v %s %v", sum, state, err)
	}
	// Target key derived from fields when TargetKey omitted.
	derived := okRes(t1)
	derived.TargetKey = ""
	sum, state, err = SummarizeResults([]Target{t1}, []OperationResult{derived})
	if err != nil || state != StateSucceeded || sum.OK != 1 {
		t.Fatalf("derived key: %+v %s %v", sum, state, err)
	}
	// Empty targets: the result rows define the set; at least one is required.
	sum, state, err = SummarizeResults(nil, []OperationResult{okRes(t1), okRes(t2)})
	if err != nil || state != StateSucceeded || sum.Total != 2 || sum.OK != 2 {
		t.Fatalf("empty targets all ok: %+v %s %v", sum, state, err)
	}
	sum, state, err = SummarizeResults(nil, []OperationResult{okRes(t1), failedRes(t2)})
	if err != nil || state != StatePartial || sum.Total != 2 || sum.OK != 1 || sum.Failed != 1 {
		t.Fatalf("empty targets partial: %+v %s %v", sum, state, err)
	}
	if sum, state, err = SummarizeResults(nil, nil); err == nil || state != StateFailed || sum != (OperationSummary{}) {
		t.Fatalf("empty targets/no results: %+v %s %v", sum, state, err)
	}
	// Extra / duplicate / invalid status must fail with StateFailed.
	badStatus := okRes(t1)
	badStatus.Status = "weird"
	badKey := okRes(t1)
	badKey.TargetKey = "someone-else||"
	for name, tc := range map[string]struct {
		targets []Target
		results []OperationResult
	}{
		"extra":     {[]Target{t1}, []OperationResult{okRes(t1), okRes(t2)}},
		"duplicate": {[]Target{t1}, []OperationResult{okRes(t1), okRes(t1)}},
		"badState":  {[]Target{t1}, []OperationResult{badStatus}},
		"badKey":    {[]Target{t1}, []OperationResult{badKey}},
		"emptyBad":  {nil, []OperationResult{badStatus}},
	} {
		sum, state, err := SummarizeResults(tc.targets, tc.results)
		if err == nil || state != StateFailed || sum != (OperationSummary{}) {
			t.Fatalf("%s: expected StateFailed/error, got %+v %s %v", name, sum, state, err)
		}
	}
}

func TestIsPureGatewayHostAndLocalPreserved(t *testing.T) {
	pure := GPUHost{HostID: "gh_00112233445566", Local: true}
	if !IsPureGatewayHost(pure) {
		t.Fatal("local host with no GPU/miner should be pure gateway")
	}
	withGpu := pure
	withGpu.GPUs = []GPUDevice{{DeviceID: "nvidia:0"}}
	if IsPureGatewayHost(withGpu) {
		t.Fatal("local host with GPU must not be pure gateway")
	}
	withMiner := pure
	withMiner.Miners = []GPUMinerInstance{{MinerID: "xmrig-1", Kind: MinerKindXMRig}}
	if IsPureGatewayHost(withMiner) {
		t.Fatal("local host with CPU miner must not be pure gateway")
	}
	remoteEmpty := GPUHost{HostID: "gh_00112233445577"}
	if IsPureGatewayHost(remoteEmpty) {
		t.Fatal("remote empty host must not be classified as local pure gateway")
	}
	norm := NormalizeInventory(&InventorySnapshot{Hosts: []GPUHost{{HostID: "gh_00112233445566", Local: true, Online: true}}})
	if norm == nil || len(norm.Hosts) != 1 || !norm.Hosts[0].Local {
		t.Fatalf("local marker not preserved through normalization: %+v", norm)
	}
}

func TestNormalizeInventory(t *testing.T) {
	host := GPUHost{
		HostID:       testHost,
		Hostname:     "rig-a\n",
		LANIP:        "192.168.1.20",
		OSVersion:    "Windows 11",
		AgentVersion: "2.0.0",
		UptimeSec:    -5,
		LastSeenTs:   123,
		Online:       true,
		Capabilities: HostCapabilities{MinerControl: true, Tuning: true, TuningBackends: []string{"NVIDIA", "nvidia", "", "amd"}},
		GPUs: []GPUDevice{{
			DeviceID:      testDevice,
			Vendor:        "NVIDIA",
			Model:         "RTX 4070",
			VRAMMB:        12288,
			DriverVersion: "551.00",
			TempC:         f64Ptr(62),
			FanPct:        f64Ptr(101), // out of range -> nil
			PowerW:        f64Ptr(140),
			PowerLimitW:   f64Ptr(200),
			PowerMinW:     f64Ptr(100),
			PowerMaxW:     f64Ptr(250),
			UtilPct:       f64Ptr(99),
			CoreClockMHz:  f64Ptr(math.NaN()),
			TuningCaps: TuningCapabilities{
				PowerLimit: &TuningRange{Supported: true, Min: 250, Max: 100, Step: 0, Backend: "NVIDIA"},
				Fan:        &TuningRange{Supported: false, Min: 10, Max: 20, Step: 1},
				Reset:      true,
			},
		}},
		Miners: []GPUMinerInstance{{
			MinerID:          testMiner,
			Kind:             MinerKindXMRig,
			Running:          true,
			PID:              -1,
			HashrateHS:       f64Ptr(1234.5),
			AcceptedShares:   i64Ptr(5),
			RejectedShares:   i64Ptr(-2),
			ActiveTemplateID: testTpl,
			PoolSummary:      &PoolSummary{PoolCount: 99, PoolHostMasked: "stratum+tcp://wallet:pass@pool.example.com:3333/x", ActivePoolIndex: -1},
			APIOK:            true,
		}, {
			MinerID: testMiner, Kind: MinerKindSRB,
		}, {
			MinerID: "bad/id", Kind: MinerKindSRB,
		}, {
			MinerID: "other", Kind: "unknown",
		}},
	}
	// Fill beyond per-host caps to check truncation.
	for i := 0; i < MaxGPUsPerHost+4; i++ {
		id, _ := NewRandomID("gpu_", 4)
		host.GPUs = append(host.GPUs, GPUDevice{DeviceID: id})
	}
	for i := 0; i < MaxMinersPerHost+4; i++ {
		id, _ := NewRandomID("m_", 4)
		host.Miners = append(host.Miners, GPUMinerInstance{MinerID: id, Kind: MinerKindSRB})
	}
	snap := &InventorySnapshot{
		CapturedAtTs: 999,
		Hosts: []GPUHost{
			host,
			{HostID: testHost, Hostname: "dup"},
			{HostID: "bad", Hostname: "invalid"},
			{HostID: testHost2, Hostname: "rig-b"},
		},
	}
	got := NormalizeInventory(snap)
	if got == nil || got.CapturedAtTs != 999 || len(got.Hosts) != 2 {
		t.Fatalf("hosts normalization: %+v", got)
	}
	h := got.Hosts[0]
	if h.Hostname != "rig-a" || h.UptimeSec != 0 || h.LANIP != "192.168.1.20" {
		t.Fatalf("host fields: %+v", h)
	}
	if len(h.Capabilities.TuningBackends) != 2 || h.Capabilities.TuningBackends[0] != "nvidia" {
		t.Fatalf("backends: %+v", h.Capabilities.TuningBackends)
	}
	if len(h.GPUs) != MaxGPUsPerHost || len(h.Miners) != MaxMinersPerHost {
		t.Fatalf("caps not enforced: gpus=%d miners=%d", len(h.GPUs), len(h.Miners))
	}
	g := h.GPUs[0]
	if g.TempC == nil || *g.TempC != 62 || g.FanPct != nil || g.CoreClockMHz != nil || g.PowerW == nil {
		t.Fatalf("gpu metrics sanitize: %+v", g)
	}
	if g.TuningCaps.PowerLimit == nil || !g.TuningCaps.PowerLimit.Supported || g.TuningCaps.PowerLimit.Min != 100 ||
		g.TuningCaps.PowerLimit.Max != 250 || g.TuningCaps.PowerLimit.Step != 1 || g.TuningCaps.PowerLimit.Backend != "nvidia" {
		t.Fatalf("power caps normalize: %+v", g.TuningCaps.PowerLimit)
	}
	if g.TuningCaps.Fan == nil || g.TuningCaps.Fan.Supported || g.TuningCaps.Fan.Min != 0 || g.TuningCaps.Fan.Max != 0 || !g.TuningCaps.Reset {
		t.Fatalf("fan caps normalize: %+v", g.TuningCaps.Fan)
	}
	// First valid host: first miner kept, duplicate miner ID dropped, invalid IDs/kinds dropped.
	if len(h.Miners) == 0 {
		t.Fatal("expected miners")
	}
	m := h.Miners[0]
	if m.MinerID != testMiner || m.Kind != MinerKindXMRig || m.PID != 0 || m.RejectedShares != nil || m.ActiveTemplateID != testTpl {
		t.Fatalf("miner normalize: %+v", m)
	}
	if m.PoolSummary == nil || m.PoolSummary.PoolHostMasked != "p***.example.com" || m.PoolSummary.PoolCount != 64 || m.PoolSummary.ActivePoolIndex != 0 {
		t.Fatalf("pool summary normalize: %+v", m.PoolSummary)
	}
	for _, mm := range h.Miners {
		if mm.MinerID == testMiner && mm.Kind != MinerKindXMRig {
			t.Fatal("duplicate miner ID not deduped")
		}
		if mm.MinerID == "bad/id" || mm.Kind == "unknown" {
			t.Fatalf("invalid miner kept: %+v", mm)
		}
	}
	if NormalizeInventory(nil) != nil {
		t.Fatal("nil inventory")
	}
	// Normalization also updates the input snapshot in place.
	if len(snap.Hosts) != 2 || snap.Hosts[0].Hostname != "rig-a" || len(snap.Hosts[0].GPUs) != MaxGPUsPerHost {
		t.Fatalf("input snapshot not normalized in place: %+v", snap.Hosts)
	}
}

func TestNormalizeTemplateSummaries(t *testing.T) {
	in := []TemplateSummary{
		{TemplateID: testTpl, Name: " XMRig Main ", MinerKind: MinerKindXMRig, Coin: "xmr", PoolCount: 2},
		{TemplateID: testTpl, Name: "dup", MinerKind: MinerKindSRB, Coin: "xmr", PoolCount: 1},
		{TemplateID: "bad", Name: "bad", MinerKind: MinerKindSRB},
		{TemplateID: "gmt_fedcba98", Name: "SRB", MinerKind: "other"},
		{TemplateID: "gmt_00112233", Name: "SRB", MinerKind: MinerKindSRB, Coin: "btc!", PoolCount: 999},
	}
	got := NormalizeTemplateSummaries(in)
	if len(got) != 2 {
		t.Fatalf("len=%d got=%+v", len(got), got)
	}
	if got[0].Name != "XMRig Main" || got[0].Coin != "XMR" || got[0].PoolCount != 2 {
		t.Fatalf("summary[0]: %+v", got[0])
	}
	if got[1].TemplateID != "gmt_00112233" || got[1].Coin != "" || got[1].PoolCount != 64 {
		t.Fatalf("summary[1]: %+v", got[1])
	}
}

func TestRedactPoolHost(t *testing.T) {
	cases := map[string]string{
		"pool.example.com": "p***.example.com",
		"1.2.3.4":          "1.2.*.*",
		"1.2.3.4:3333":     "1.2.*.*",
		"stratum+tcp://wallet:pass@pool.example.com:3333/worker": "p***.example.com",
		"pool.example.com:3333":                                  "p***.example.com",
		"user@POOL.Example.com":                                  "p***.example.com",
		"192.168.1.50:8080":                                      "192.168.*.*",
		"[2001:db8::1]:3333":                                     "***",
		"p***.example.com":                                       "p***.example.com",
		"bad host/path":                                          "",
		"":                                                       "",
		"localhost":                                              "l***",
		"http://x:y@a.b.c/d?e#f":                                 "a***.b.c",
	}
	for raw, want := range cases {
		if got := RedactPoolHost(raw); got != want {
			t.Errorf("RedactPoolHost(%q)=%q want %q", raw, got, want)
		}
	}
}

func TestCleanTextAndSafeError(t *testing.T) {
	got := CleanText(" a\x00b\nc\u2028d ", 4)
	if got != "a b" {
		t.Fatalf("CleanText=%q", got)
	}
	long := strings.Repeat("x", 300)
	if n := len([]rune(SafeError("bad\n" + long))); n > 160 {
		t.Fatalf("SafeError too long: %d", n)
	}
}

func TestReadLineAndWriteJSONLine(t *testing.T) {
	br := bufio.NewReader(strings.NewReader("{\"a\":1}\nsecond\n"))
	line, err := ReadLine(br, 64)
	if err != nil || string(line) != "{\"a\":1}" {
		t.Fatalf("ReadLine=%q err=%v", line, err)
	}
	if _, err := ReadLine(br, 4); err != ErrLineTooLong {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}
	crlf := bufio.NewReader(strings.NewReader("{\"b\":2}\r\n"))
	if line, err := ReadLine(crlf, 16); err != nil || string(line) != "{\"b\":2}" {
		t.Fatalf("ReadLine CRLF=%q err=%v", line, err)
	}
	exact := bufio.NewReader(strings.NewReader("12345678\n"))
	if line, err := ReadLine(exact, 9); err != nil || string(line) != "12345678" {
		t.Fatalf("ReadLine exact=%q err=%v", line, err)
	}
	tooLong := bufio.NewReader(strings.NewReader("12345678\n"))
	if _, err := ReadLine(tooLong, 8); err != ErrLineTooLong {
		t.Fatalf("expected ErrLineTooLong, got %v", err)
	}
	br2 := bufio.NewReader(strings.NewReader("no-newline"))
	if _, err := ReadLine(br2, 64); err == nil {
		t.Fatal("unterminated line must fail")
	}
	var buf bytes.Buffer
	if err := WriteJSONLine(&buf, map[string]int{"x": 1}); err != nil {
		t.Fatalf("WriteJSONLine: %v", err)
	}
	if strings.Count(buf.String(), "\n") != 1 || !strings.HasSuffix(buf.String(), "\n") {
		t.Fatalf("unexpected wire line: %q", buf.String())
	}
	var decoded map[string]int
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &decoded); err != nil || decoded["x"] != 1 {
		t.Fatalf("decode: %v %v", decoded, err)
	}
	if err := WriteJSONLine(nil, 1); err == nil {
		t.Fatal("nil writer must fail")
	}
}
