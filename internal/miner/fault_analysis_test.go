package miner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/fault"
)

func TestFaultSignalsWaterAliasesPreserveMissingVsValue(t *testing.T) {
	snap := &MinerSnapshot{IP: "192.0.2.10"}
	applyWaterSignalFromMap(snap, map[string]any{
		"water_in_temp":   float64(30),
		"Water Out Temp":  "47",
		"irrelevant_temp": 99,
	})
	if snap.faultSignals == nil || snap.faultSignals.WaterInletC == nil || snap.faultSignals.WaterOutletC == nil {
		t.Fatalf("water aliases not extracted: %+v", snap.faultSignals)
	}
	if *snap.faultSignals.WaterInletC != 30 || *snap.faultSignals.WaterOutletC != 47 {
		t.Fatalf("water values wrong: in=%v out=%v", *snap.faultSignals.WaterInletC, *snap.faultSignals.WaterOutletC)
	}
	other := &MinerSnapshot{IP: "192.0.2.11"}
	applyWaterSignalFromMap(other, map[string]any{"water_in_temp": float64(0), "water_outlet_temp": "not-a-number", "intemp": 70})
	if other.faultSignals != nil {
		t.Fatalf("missing/zero/unrelated fields must not fabricate water readings: %+v", other.faultSignals)
	}
}

func TestBitdeerAndIceRiverSignalsBridge(t *testing.T) {
	assertAlerts := func(t *testing.T, snap *MinerSnapshot, want map[string]string) {
		t.Helper()
		if snap.faultSignals == nil {
			t.Fatal("fault signals missing")
		}
		got := map[string]string{}
		for _, a := range snap.faultSignals.VendorAlerts {
			got[a.Field] = a.Code
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("alert %q=%q, want %q; all=%+v", k, got[k], v, got)
			}
		}
	}

	bd := &MinerSnapshot{IP: "192.0.2.21"}
	applyBitdeerStatusSignals(bd, map[string]any{
		"Error Code": "E_TEMP", "PSU Error": "0x00000002", "PM State": "Error", "Mining Mode": "Low Power",
	})
	assertAlerts(t, bd, map[string]string{"Error Code": "E_TEMP", "PSU Error": "0x00000002", "PM State": "Error"})
	if bd.faultSignals.RawPowerMode != "Low Power" {
		t.Fatalf("raw power mode lost: %+v", bd.faultSignals)
	}
	clean := &MinerSnapshot{IP: "192.0.2.22"}
	applyBitdeerStatusSignals(clean, map[string]any{
		"Error Code": "", "PSU Error": "0x00000000", "PM State": "Running", "Mining Mode": "Normal",
	})
	if clean.faultSignals != nil && len(clean.faultSignals.VendorAlerts) != 0 {
		t.Fatalf("healthy device has vendor alerts: %+v", clean.faultSignals)
	}

	ice := &MinerSnapshot{IP: "192.0.2.23"}
	applyIceRiverStatusSignals(ice, map[string]any{
		"online": false, "powstate": 0, "netstate": true, "fanstate": "false", "boards": []any{},
	})
	assertAlerts(t, ice, map[string]string{"online": "false", "powstate": "false", "fanstate": "false"})
	for _, a := range ice.faultSignals.VendorAlerts {
		if a.Field == "netstate" {
			t.Fatalf("healthy boolean should not be recorded as fault: %+v", ice.faultSignals.VendorAlerts)
		}
	}
}

func TestIceRiverSnapshotIncludesStructuredSignals(t *testing.T) {
	snap := buildIceRiverSnapshot("192.0.2.24", map[string]any{
		"model": "KS0", "online": false, "powstate": false, "netstate": false, "fanstate": false,
		"pools": []any{map[string]any{"addr": "stratum+tcp://pool.example:3333", "user": "wallet.rig", "state": true}},
	})
	if snap.faultSignals == nil || len(snap.faultSignals.VendorAlerts) != 4 || !snap.faultSignals.PoolsKnown {
		t.Fatalf("IceRiver signals not populated: %+v", snap.faultSignals)
	}
}

func TestWhatsMinerErrorCodesParserAndSignals(t *testing.T) {
	cases := []struct {
		name string
		resp map[string]any
		want []string
	}{
		{"api2 msg zero", map[string]any{"STATUS": "S", "Msg": map[string]any{"error_code": float64(0)}}, nil},
		{"api2 msg code", map[string]any{"STATUS": "S", "Msg": map[string]any{"error_code": float64(541)}}, []string{"541"}},
		{"array", map[string]any{"Msg": map[string]any{"error_code": []any{float64(540), float64(541), float64(0)}}}, []string{"540", "541"}},
		{"comma string", map[string]any{"error_code": "543,2050"}, []string{"543", "2050"}},
		{"invalid cmd is not code", map[string]any{"STATUS": "E", "Code": float64(14), "Msg": "invalid cmd"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := whatsMinerErrorCodes(tc.resp)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("codes=%v, want %v", got, tc.want)
			}
		})
	}

	snap := &MinerSnapshot{IP: "192.0.2.25"}
	applyWhatsMinerStatusSignals(snap, map[string]any{
		"Upfreq Completed":  float64(0),
		"Effective Chips":   float64(0),
		"Power Limit":       float64(9800),
		"Power Mode":        "User",
		"Water Inlet Temp":  float64(30),
		"Water Outlet Temp": float64(47),
	}, nil)
	if snap.faultSignals == nil || snap.faultSignals.UpfreqComplete == nil || *snap.faultSignals.UpfreqComplete ||
		snap.faultSignals.EffectiveChips == nil || *snap.faultSignals.EffectiveChips != 0 ||
		snap.faultSignals.PowerLimitW == nil || *snap.faultSignals.PowerLimitW != 9800 ||
		snap.faultSignals.RawPowerMode != "User" || snap.faultSignals.WaterInletC == nil || snap.faultSignals.WaterOutletC == nil {
		t.Fatalf("WhatsMiner optional signals not extracted: %+v", snap.faultSignals)
	}
	missing := &MinerSnapshot{IP: "192.0.2.26"}
	applyWhatsMinerStatusSignals(missing, map[string]any{"Power Mode": "Normal"}, nil)
	if missing.faultSignals == nil || missing.faultSignals.UpfreqComplete != nil || missing.faultSignals.EffectiveChips != nil || missing.faultSignals.WaterInletC != nil {
		t.Fatalf("absent optional fields must stay nil: %+v", missing.faultSignals)
	}
}

func TestWhatsMinerDriverAttachesErrorCodeFixture(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]any
		_ = json.Unmarshal(req, &m)
		switch jsonStr(m, "cmd", "command") {
		case "get_version":
			return []byte(`{"STATUS":"S","Msg":{"api_ver":"2.2.3","fw_ver":"fixture-fw","miner_type":"M63"}}`)
		case "summary":
			return []byte(`{"STATUS":"S","Msg":{"HS RT":170000000,"MHS av":175000000,"Factory GHS":480000,"Power":4400,"Power Mode":"Normal","Chip Temp Max":55,"Chip Temp Avg":48,"Elapsed":3600,"Upfreq Complete":0,"Effective Chips":0,"Power Limit":6000}}`)
		case "status":
			return []byte(`{"STATUS":"S","Msg":{"power_mode":"Normal"}}`)
		case "get_miner_info":
			return []byte(`{"STATUS":"S","Msg":{"miner_type":"M63","mac":"aa:bb:cc:dd:ee:ff"}}`)
		case "edevs":
			return []byte(`{"DEVS":[{"Slot":0,"HS RT":42.5,"MHS av":43,"Factory GHS":120000}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://pool.example:3333","User":"wallet.rig","Status":"Alive","Accepted":20,"Rejected":0}]}`)
		case "get_error_code":
			return []byte(`{"STATUS":"S","Msg":{"error_code":541}}`)
		default:
			return []byte(`{"STATUS":"E","Code":14,"Msg":"invalid cmd"}`)
		}
	})
	defer stop()
	drv := NewWhatsMinerDriver(2 * time.Second)
	drv.cg.Port = port
	ctx := context.Background()
	matched, snap, err := drv.Detect(ctx, ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("WhatsMiner fixture detect: matched=%v err=%v snap=%+v", matched, err, snap)
	}
	if snap.faultSignals == nil {
		t.Fatal("expected optional signals to be populated")
	}
	foundCode := false
	for _, a := range snap.faultSignals.VendorAlerts {
		if a.Field == "get_error_code" && a.Code == "541" {
			foundCode = true
		}
	}
	if !foundCode {
		t.Fatalf("get_error_code=541 not attached: %+v", snap.faultSignals.VendorAlerts)
	}
	if snap.faultSignals.UpfreqComplete == nil || *snap.faultSignals.UpfreqComplete {
		t.Fatalf("Upfreq Complete=0 not recorded as false: %+v", snap.faultSignals.UpfreqComplete)
	}
	if snap.faultSignals.EffectiveChips == nil || *snap.faultSignals.EffectiveChips != 0 {
		t.Fatalf("Effective Chips=0 not recorded: %+v", snap.faultSignals.EffectiveChips)
	}
	if snap.faultSignals.PowerLimitW == nil || *snap.faultSignals.PowerLimitW != 6000 {
		t.Fatalf("Power Limit not recorded: %+v", snap.faultSignals.PowerLimitW)
	}
	if len(snap.Pools) != 1 || !snap.faultSignals.PoolsKnown {
		t.Fatalf("pools not parsed/known: pools=%+v signals=%+v", snap.Pools, snap.faultSignals)
	}
}

func TestManagerFaultSummaryReportAndPersistence(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "fleet-state.json")
	m := &Manager{
		statePath: statePath, cfg: FleetConfig{MaxTempC: 85}, logger: noopLogger{},
		miners: make(map[string]MinerSnapshot),
	}
	snap := MinerSnapshot{
		IP: "192.0.2.30", Brand: BrandWhatsMiner, Model: "WhatsMiner M63", Firmware: "test",
		Status: StatusOnline, PowerMode: PowerNormal, CoolingType: "hydro",
		HashrateGHS: 170000, RatedHashGHS: 480000, TempChipMax: 55, TempChipAvg: 48,
		PowerWatts: 4400, UptimeSec: 3600, ChainsTotal: 4, ChainsAlive: 4,
		Accepted: 20, Rejected: 0, UpdatedAtTs: 1000,
		Pools: []PoolEntry{{URL: "stratum+tcp://pool.example:3333", User: "wallet-secret.rig", Status: "Alive"}},
		faultSignals: &fault.Signals{
			PoolsKnown:     true,
			UpfreqComplete: boolPtrForMiner(false),
			VendorAlerts:   []fault.VendorAlert{{Field: "get_error_code", Code: "541", Source: "WhatsMiner 4028"}},
		},
	}
	m.mergeMinerLocked(snap)
	stored := m.miners[snap.IP]
	if stored.LastSuccessTs != 1000 || stored.PrimaryFault == nil || stored.FaultCount == 0 {
		t.Fatalf("merge did not build compact summary: %+v", stored)
	}
	if stored.PrimaryFault.ObservedAtTs != 1000 || stored.PrimaryFault.Stale {
		t.Fatalf("fresh summary timestamp/stale wrong: %+v", stored.PrimaryFault)
	}
	rep, ok := m.FaultReport(snap.IP)
	if !ok || rep.SchemaVersion != fault.SchemaVersion || rep.CatalogVersion != fault.CatalogVersion || rep.Stale || len(rep.Findings) < 2 {
		t.Fatalf("report missing/incomplete: ok=%v %+v", ok, rep)
	}
	// Exported report must never leak pool URL or wallet/worker names.
	raw, _ := json.Marshal(rep)
	for _, secret := range []string{"wallet-secret", "pool.example"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("fault report leaked %q: %s", secret, raw)
		}
	}
	if rep.Primary == nil || rep.Primary.Code != "whatsminer_board_chip_id_541" {
		t.Fatalf("unexpected primary fault: %+v", rep.Primary)
	}

	// Derived fields and raw evidence must not be persisted; last success must survive.
	m.saveState()
	persisted, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read persisted: %v", err)
	}
	for _, unwanted := range []string{"get_error_code", `"primary_fault"`, "fault_count", `"fault_signals"`, `"findings"`} {
		if strings.Contains(string(persisted), unwanted) {
			t.Fatalf("persisted ledger should not contain derived/raw fault fields %q: %s", unwanted, persisted)
		}
	}
	if !strings.Contains(string(persisted), `"last_success_ts": 1000`) {
		t.Fatalf("last_success_ts not persisted: %s", persisted)
	}

	loaded := &Manager{statePath: statePath, cfg: FleetConfig{MaxTempC: 85}, logger: noopLogger{}, miners: make(map[string]MinerSnapshot)}
	loaded.loadState()
	item, ok := loaded.miners[snap.IP]
	if !ok || item.LastSuccessTs != 1000 {
		t.Fatalf("reloaded snapshot should retain last success: ok=%v %+v", ok, item)
	}
	rep, ok = loaded.FaultReport(snap.IP)
	if !ok || rep.CatalogVersion != fault.CatalogVersion {
		t.Fatalf("reloaded manager cannot serve fault report: %+v", rep)
	}
	for _, f := range rep.Findings {
		if f.Code == "whatsminer_board_chip_id_541" {
			t.Fatal("raw vendor evidence should not be fabricated after restart; it returns on next poll")
		}
	}
	if item.faultSignals != nil {
		t.Fatalf("raw evidence should not be fabricated after reload: %+v", item.faultSignals)
	}
	// The first reload sample only records the inferred low-hash counter; a
	// config-only reassessment must not count as another observation.
	loaded.UpdateConfig(loaded.cfg)
	item = loaded.miners[snap.IP]
	if item.PrimaryFault != nil {
		t.Fatalf("config-only reassessment must not promote an inferred rule: %+v", item.PrimaryFault)
	}
	next := item
	next.PrimaryFault = nil
	next.FaultCount = 0
	next.faultSignals = nil
	next.UpdatedAtTs += 1000
	loaded.mergeMinerLocked(next)
	item = loaded.miners[snap.IP]
	if item.PrimaryFault == nil || item.PrimaryFault.Code != "low_hashrate" {
		t.Fatalf("second post-restart observation should promote low_hashrate: %+v", item.PrimaryFault)
	}
}

func boolPtrForMiner(v bool) *bool { return &v }

func TestManagerFailureMarksReportStaleThenOffline(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "fleet-state.json")
	stub := &stubDriver{brand: BrandAntminer}
	m := &Manager{
		statePath: statePath, cfg: FleetConfig{MaxTempC: 85}, logger: noopLogger{},
		miners: make(map[string]MinerSnapshot), drivers: []Driver{stub},
		driverMap: map[string]Driver{BrandAntminer: stub},
	}
	now := time.Now().UnixMilli()
	m.mergeMinerLocked(MinerSnapshot{
		IP: "192.0.2.31", Brand: BrandAntminer, Model: "Antminer S19", Status: StatusOnline, PowerMode: PowerNormal,
		HashrateGHS: 100000, HashrateAvgGHS: 100000, TempChipMax: 70, UptimeSec: 3600, ChainsTotal: 3, ChainsAlive: 3,
		Pools: []PoolEntry{{URL: "stratum+tcp://pool.example:3333", User: "wallet.rig", Status: "Alive"}}, UpdatedAtTs: now,
	})
	if rep, _ := m.FaultReport("192.0.2.31"); rep.Stale || len(rep.Findings) != 0 {
		t.Fatalf("expected fresh healthy report, got %+v", rep)
	}
	m.cfg.Concurrency = 1
	m.cfg.TimeoutMS = 500
	if _, fail := m.refreshKnownMiners([]string{"192.0.2.31"}); fail != 1 {
		t.Fatalf("first simulated failure not counted: fail=%d", fail)
	}
	stored := m.miners["192.0.2.31"]
	if stored.Status == StatusOffline || stored.ConsecFailures != 1 {
		t.Fatalf("first failure should not immediately classify offline: %+v", stored)
	}
	if rep, _ := m.FaultReport("192.0.2.31"); !rep.Stale {
		t.Fatalf("first failure should flag cached report stale: %+v", rep)
	}
	if stored.PrimaryFault != nil && !stored.PrimaryFault.Stale {
		t.Fatalf("compact brief should be marked stale after failed poll: %+v", stored.PrimaryFault)
	}

	if _, fail := m.refreshKnownMiners([]string{"192.0.2.31"}); fail != 1 {
		t.Fatalf("second simulated failure not counted: fail=%d", fail)
	}
	stored = m.miners["192.0.2.31"]
	if stored.Status != StatusOffline || stored.LastSuccessTs != now {
		t.Fatalf("second failure should be offline with last success preserved: %+v", stored)
	}
	rep, _ := m.FaultReport("192.0.2.31")
	if !rep.Stale || rep.Primary == nil || rep.Primary.Code != "offline_unreachable" || rep.Primary.ObservedAtTs != now {
		t.Fatalf("offline fault report wrong: %+v primary=%+v", rep, rep.Primary)
	}
	if len(rep.Findings) != 1 || rep.Findings[0].Code != "offline_unreachable" {
		t.Fatalf("offline should suppress stale telemetry findings: %+v", rep.Findings)
	}
}

func TestJasminerSummaryNetworkSignal(t *testing.T) {
	snap := &MinerSnapshot{IP: "192.0.2.40"}
	applyJasminerSummary(snap, map[string]any{"network": "Disconnected", "rt": "170.00 MH/s"})
	if snap.faultSignals == nil || len(snap.faultSignals.VendorAlerts) != 1 ||
		snap.faultSignals.VendorAlerts[0].Field != "network" || snap.faultSignals.VendorAlerts[0].Code != "Disconnected" {
		t.Fatalf("Jasminer disconnected network signal missing: %+v", snap.faultSignals)
	}
	healthy := &MinerSnapshot{IP: "192.0.2.41"}
	applyJasminerSummary(healthy, map[string]any{"network": "Connected", "rt": "170.00 MH/s"})
	if healthy.faultSignals != nil && len(healthy.faultSignals.VendorAlerts) != 0 {
		t.Fatalf("connected network must not be stored as an alert: %+v", healthy.faultSignals.VendorAlerts)
	}
}

func TestRecordFaultOutcomeValidationPersistenceAndBound(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "fleet-state.json")
	m := &Manager{
		statePath: statePath, cfg: FleetConfig{MaxTempC: 85}, logger: noopLogger{},
		miners: make(map[string]MinerSnapshot),
	}
	const ip = "192.0.2.42"
	m.mergeMinerLocked(MinerSnapshot{
		IP: ip, Brand: BrandWhatsMiner, Model: "WhatsMiner M63", Firmware: "fixture",
		Status: StatusOnline, PowerMode: PowerNormal, HashrateGHS: 170000, TempChipMax: 50,
		UptimeSec: 3600, UpdatedAtTs: 1000,
		Pools:        []PoolEntry{{URL: "stratum+tcp://pool.example:3333", User: "secretWallet.rig", Status: "Alive"}},
		faultSignals: &fault.Signals{VendorAlerts: []fault.VendorAlert{{Field: "get_error_code", Code: "541", Source: "WhatsMiner 4028"}}},
	})
	out, err := m.RecordFaultOutcome(" "+ip+" ", " HASHBOARD ")
	if err != nil {
		t.Fatalf("RecordFaultOutcome: %v", err)
	}
	if out.SchemaVersion != fault.OutcomeSchemaVersion || out.CatalogVersion != fault.CatalogVersion ||
		out.MinerIP != ip || out.MinerBrand != BrandWhatsMiner || out.MinerModel != "WhatsMiner M63" ||
		out.PrimaryCode != "whatsminer_board_chip_id_541" || out.PrimaryCategory != fault.CategoryHashboard ||
		out.ActualCategory != fault.CategoryHashboard || out.RecordedAtTs <= 0 {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	for _, bad := range []string{"", "other", "HASH BOARD", "psu", "unknown;drop"} {
		if _, err := m.RecordFaultOutcome(ip, bad); !errors.Is(err, ErrFaultActualCategoryInvalid) {
			t.Fatalf("category %q error=%v, want invalid", bad, err)
		}
	}
	if _, err := m.RecordFaultOutcome("192.0.2.250", fault.CategoryCooling); !errors.Is(err, ErrFaultMinerNotFound) {
		t.Fatalf("unknown miner error=%v, want not found", err)
	}
	persisted, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read persisted state: %v", err)
	}
	var st persistedState
	if err := json.Unmarshal(persisted, &st); err != nil {
		t.Fatalf("decode persisted state: %v", err)
	}
	if len(st.FaultOutcomes) != 1 || st.FaultOutcomes[0] != out {
		t.Fatalf("outcome not persisted: %+v", st.FaultOutcomes)
	}
	outcomeRaw, _ := json.Marshal(st.FaultOutcomes)
	for _, forbidden := range []string{"secretWallet", "pool.example", `"note"`, `"password"`, `"wallet"`, `"raw_code"`, `"get_error_code"`} {
		if strings.Contains(string(outcomeRaw), forbidden) {
			t.Fatalf("persisted outcome leaked free text/secret/raw evidence %q: %s", forbidden, outcomeRaw)
		}
	}

	loaded := &Manager{statePath: statePath, cfg: FleetConfig{MaxTempC: 85}, logger: noopLogger{}, miners: make(map[string]MinerSnapshot)}
	loaded.loadState()
	got := loaded.FaultOutcomes(ip)
	if len(got) != 1 || got[0] != out {
		t.Fatalf("outcome not reloaded: %+v", got)
	}
	if other := loaded.FaultOutcomes("192.0.2.99"); len(other) != 0 {
		t.Fatalf("IP filter returned mismatched outcome: %+v", other)
	}

	// Bound history; no state path to avoid thousands of test disk writes.
	noDisk := &Manager{cfg: FleetConfig{MaxTempC: 85}, logger: noopLogger{}, miners: loaded.miners}
	for i := 0; i < maxFaultOutcomes+12; i++ {
		if _, err := noDisk.RecordFaultOutcome(ip, fault.CategoryCooling); err != nil {
			t.Fatalf("bounded outcome %d: %v", i, err)
		}
	}
	if n := len(noDisk.FaultOutcomes("")); n != maxFaultOutcomes {
		t.Fatalf("outcome history length=%d, want bound %d", n, maxFaultOutcomes)
	}
}
