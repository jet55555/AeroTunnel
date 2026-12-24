package fault

import (
	"encoding/json"
	"strings"
	"testing"
)

func boolPtr(v bool) *bool        { return &v }
func intPtr(v int) *int           { return &v }
func floatPtr(v float64) *float64 { return &v }

func normalInput() Input {
	return Input{
		IP: "192.0.2.10", Brand: "antminer", Model: "Antminer S21 Hyd", Firmware: "test-fw",
		ObservedAtTs: 1000, AnalyzedAtTs: 1000, MaxTempC: 85,
		PowerMode: "normal", CoolingType: "hydro",
		HashrateGHS: 230000, HashrateAvgGHS: 229000, RatedHashGHS: 235000,
		TempChipMax: 71, TempChipAvg: 65, TempBoardMax: 58, FanRPMs: []int{4200, 4150},
		PowerWatts: 5360, UptimeSec: 7200, ChainsTotal: 3, ChainsAlive: 3,
		Accepted: 1200, Rejected: 3, RejectRate: 0.25,
		Pools: []PoolInfo{{URL: "stratum+tcp://pool.example:3333", User: "wallet.rig10", Status: "Alive"}},
	}
}

func findingByCode(rep Report, code string) (Finding, bool) {
	for _, f := range rep.Findings {
		if f.Code == code {
			return f, true
		}
	}
	return Finding{}, false
}

func countCode(rep Report, code string) int {
	n := 0
	for _, f := range rep.Findings {
		if f.Code == code {
			n++
		}
	}
	return n
}

func TestEvaluateNormalAndSleep(t *testing.T) {
	var a Analyzer
	in := normalInput()
	rep := a.Evaluate(in)
	if rep.SchemaVersion != SchemaVersion || rep.CatalogVersion != CatalogVersion {
		t.Fatalf("missing version metadata: %+v", rep)
	}
	if len(rep.Findings) != 0 || rep.Primary != nil {
		t.Fatalf("healthy miner got findings: %+v", rep.Findings)
	}
	if len(rep.Facts) == 0 {
		t.Fatal("expected confirmed facts for healthy miner")
	}

	sleep := normalInput()
	sleep.PowerMode = "sleep"
	sleep.HashrateGHS = 0
	sleep.TempChipMax = 100
	sleep.Alerts = []string{"high_temp", "zero_hash"}
	rep = a.Evaluate(sleep)
	if len(rep.Findings) != 0 || rep.Primary != nil || !strings.Contains(rep.Note, "休眠") {
		t.Fatalf("sleep should suppress hardware fault hypotheses: %+v note=%q", rep.Findings, rep.Note)
	}
}

func TestEvaluatePendingPoolIsNotHardwareFault(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.Signals.PoolsKnown = true
	in.Pools = nil
	in.HashrateGHS = 0
	in.UptimeSec = 3600
	rep := a.Evaluate(in)
	if len(rep.Findings) != 1 {
		t.Fatalf("unconfigured miner findings=%+v, want only pending-config info", rep.Findings)
	}
	f := rep.Findings[0]
	if f.Code != "pool_unconfigured" || f.Category != CategoryConfig || f.Severity != SeverityInfo || rep.Primary == nil || rep.Primary.Code != f.Code {
		t.Fatalf("unexpected pending-config finding: %+v primary=%+v", f, rep.Primary)
	}
	if !strings.Contains(f.Title, "待配置") {
		t.Fatalf("pending-config title should clearly say not a hardware fault: %q", f.Title)
	}
	if _, ok := findingByCode(rep, "zero_hashrate"); ok {
		t.Fatal("unconfigured pool must not be reported as zero-hash hardware fault")
	}

	in = normalInput()
	in.Pools = []PoolInfo{{URL: "stratum+tcp://pool.example:3333", User: "", Status: ""}}
	rep = a.Evaluate(in)
	if len(rep.Findings) != 1 || rep.Findings[0].Code != "pool_incomplete" {
		t.Fatalf("incomplete pool findings=%+v", rep.Findings)
	}

	in = normalInput()
	in.Pools = []PoolInfo{{URL: "stratum+tcp://pool.example:3333", User: "wallet.rig", Status: "Disabled"}}
	rep = a.Evaluate(in)
	if len(rep.Findings) != 1 || rep.Findings[0].Code != "pool_disabled" {
		t.Fatalf("disabled pool findings=%+v", rep.Findings)
	}
}

func TestEvaluatePoolUnreachable(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.Pools = []PoolInfo{{URL: "stratum+tcp://pool.example:3333", User: "wallet.rig", Status: "Dead"}}
	in.HashrateGHS = 0
	rep := a.Evaluate(in)
	if _, ok := findingByCode(rep, "pool_unreachable"); !ok {
		t.Fatalf("missing pool unreachable finding: %+v", rep.Findings)
	}
	if _, ok := findingByCode(rep, "zero_hashrate"); ok {
		t.Fatal("zero hash explained by dead pool should not add duplicate zero-hash finding")
	}
	if _, ok := findingByCode(rep, "pool_unconfigured"); ok {
		t.Fatal("configured-but-dead pool must not be classified as unconfigured")
	}
}

func TestAnalyzerOfflineStaleSuppressesOldCodes(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.Offline = true
	in.Stale = true
	in.ObservedAtTs = 555
	in.AnalyzedAtTs = 999
	in.TempChipMax = 101
	in.Alerts = []string{"high_temp", "zero_hash"}
	in.Signals.VendorAlerts = []VendorAlert{{Field: "PSU Error", Code: "0x00000002"}, {Field: "Error Code", Code: "E_TEMP"}}
	rep := a.Evaluate(in)
	if len(rep.Findings) != 1 {
		t.Fatalf("offline findings=%+v, want only offline", rep.Findings)
	}
	f := rep.Findings[0]
	if f.Code != "offline_unreachable" || f.Category != CategoryConnectivity || !f.Stale || !rep.Stale || rep.ObservedAtTs != 555 {
		t.Fatalf("offline finding not marked stale/old timestamp: %+v report stale=%v observed=%d", f, rep.Stale, rep.ObservedAtTs)
	}
	if rep.Primary == nil || !rep.Primary.Stale || rep.Primary.ObservedAtTs != 555 {
		t.Fatalf("primary offline brief must be stale with observe time: %+v", rep.Primary)
	}
	if _, ok := findingByCode(rep, "power_psu_error"); ok {
		t.Fatal("old vendor code must not be presented as current after going offline")
	}
	if rep.Facts == nil {
		t.Fatal("expected last known facts")
	}
}

func TestAnalyzerDebouncesLowHashrate(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.RatedHashGHS = 480000
	in.HashrateGHS = 176000 // 36.7%, normal mode, long uptime
	rep := a.Evaluate(in)
	if _, ok := findingByCode(rep, "low_hashrate"); ok {
		t.Fatalf("first inferred low-hash sample must be debounced: %+v", rep.Findings)
	}
	rep = a.Reassess(in)
	if _, ok := findingByCode(rep, "low_hashrate"); ok {
		t.Fatalf("config-only reassessment must not count as a second sample: %+v", rep.Findings)
	}
	in.AnalyzedAtTs = 2000
	rep = a.Evaluate(in)
	f, ok := findingByCode(rep, "low_hashrate")
	if !ok {
		t.Fatalf("second consecutive low-hash sample missing: %+v", rep.Findings)
	}
	if f.Category != CategoryPerformance || f.Severity != SeverityWarn || f.Confidence != ConfidenceLikely || !strings.Contains(f.Title, "37%") {
		t.Fatalf("unexpected low-hash finding: %+v", f)
	}
	if len(f.PossibleCauses) == 0 || !strings.Contains(strings.Join(f.PossibleCauses, " "), "散热") || len(f.Checks) == 0 {
		t.Fatalf("low hashrate should guide cooling/chip checks: %+v", f)
	}

	// Recovery clears the counter; a new isolated dip must re-earn confidence.
	recovered := in
	recovered.AnalyzedAtTs = 3000
	recovered.HashrateGHS = 470000
	if rep = a.Evaluate(recovered); len(rep.Findings) != 0 {
		t.Fatalf("recovered miner still has findings: %+v", rep.Findings)
	}
	in.AnalyzedAtTs = 4000
	if rep = a.Evaluate(in); len(rep.Findings) != 0 {
		t.Fatalf("low-hash counter was not reset after recovery: %+v", rep.Findings)
	}
	in.AnalyzedAtTs = 5000
	if rep = a.Evaluate(in); countCode(rep, "low_hashrate") != 1 {
		t.Fatalf("low-hash did not return after second sample: %+v", rep.Findings)
	}

	// Low-power mode is expected to reduce hashrate and must not trigger this rule.
	var b Analyzer
	low := normalInput()
	low.PowerMode = "low"
	low.RatedHashGHS = 480000
	low.HashrateGHS = 160000
	for i := int64(1); i <= 3; i++ {
		low.AnalyzedAtTs = 1000 + i
		if rep = b.Evaluate(low); countCode(rep, "low_hashrate") != 0 {
			t.Fatalf("low-power mode must not raise low-hashrate finding: %+v", rep.Findings)
		}
	}
}

func TestEvaluateCoolingTemperatureAndWaterDelta(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.TempChipMax = 99
	in.TempChipAvg = 80
	in.Signals.WaterInletC = floatPtr(30)
	in.Signals.WaterOutletC = floatPtr(47)
	rep := a.Evaluate(in)
	f, ok := findingByCode(rep, "cooling_blockage_suspected")
	if !ok {
		t.Fatalf("high-temp hydro miner missing cooling finding: %+v", rep.Findings)
	}
	if f.Category != CategoryCooling || f.Severity != SeverityError || f.Confidence != ConfidenceLikely || f.ObservedAtTs != in.ObservedAtTs {
		t.Fatalf("unexpected cooling finding: %+v", f)
	}
	ev := ""
	for _, e := range f.Evidence {
		ev += e.Field + "=" + e.Value + ";"
	}
	if !strings.Contains(ev, "温差 17.0°C") {
		t.Fatalf("cooling evidence should include water delta: %s", ev)
	}
	if rep.Primary == nil || rep.Primary.Code != "cooling_blockage_suspected" {
		t.Fatalf("cooling with high temp should be primary, got %+v", rep.Primary)
	}

	// Elevated delta alone is an inferred lead and needs two consecutive samples.
	var b Analyzer
	delta := normalInput()
	delta.TempChipMax = 55
	delta.TempChipAvg = 48
	delta.Signals.WaterInletC = floatPtr(29)
	delta.Signals.WaterOutletC = floatPtr(40)
	rep = b.Evaluate(delta)
	if _, ok := findingByCode(rep, "cooling_blockage_suspected"); ok {
		t.Fatalf("isolated water delta should be debounced first: %+v", rep.Findings)
	}
	delta.AnalyzedAtTs = 2000
	rep = b.Evaluate(delta)
	f, ok = findingByCode(rep, "cooling_blockage_suspected")
	if !ok || f.Severity != SeverityWarn {
		t.Fatalf("second elevated-delta sample missing cooling warning: %+v", rep.Findings)
	}
	delta.HashrateGHS = 230000
	delta.TempChipMax = 50
	delta.Signals.WaterOutletC = floatPtr(34)
	delta.AnalyzedAtTs = 3000
	if rep = b.Evaluate(delta); len(rep.Findings) != 0 {
		t.Fatalf("normal water delta should clear findings: %+v", rep.Findings)
	}
}

func TestZeroHashCausesFollowEvidence(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.HashrateGHS = 0
	in.Signals.WaterInletC = floatPtr(30)
	in.Signals.WaterOutletC = floatPtr(47)
	rep := a.Evaluate(in)
	f, ok := findingByCode(rep, "zero_hashrate")
	if !ok {
		t.Fatalf("zero hash missing: %+v", rep.Findings)
	}
	if f.Severity != SeverityError || f.Category != CategoryPerformance || len(f.PossibleCauses) == 0 || !strings.Contains(f.PossibleCauses[0], "散热") {
		t.Fatalf("zero hash with cooling evidence should prioritize cooling checks: %+v", f)
	}

	var b Analyzer
	board := normalInput()
	board.HashrateGHS = 0
	board.Alerts = []string{"chain_fault", "zero_hash"}
	board.ChainsAlive = 2
	rep = b.Evaluate(board)
	f, ok = findingByCode(rep, "zero_hashrate")
	if !ok || !strings.Contains(f.PossibleCauses[0], "芯片") {
		t.Fatalf("zero hash with chain fault should prioritize board checks: %+v", rep.Findings)
	}
	if _, ok := findingByCode(rep, "hashboard_offline"); !ok {
		t.Fatalf("chain fault finding missing: %+v", rep.Findings)
	}

	// Short uptime: let the miner finish booting before calling zero-hash abnormal.
	var c Analyzer
	starting := normalInput()
	starting.UptimeSec = 30
	starting.HashrateGHS = 0
	rep = c.Evaluate(starting)
	if _, ok := findingByCode(rep, "zero_hashrate"); ok {
		t.Fatalf("startup grace should suppress zero-hash inference: %+v", rep.Findings)
	}
}

func TestWhatsMinerCodesAndOptionalSignals(t *testing.T) {
	in := normalInput()
	in.Brand = "whatsminer"
	in.Signals.VendorAlerts = []VendorAlert{
		{Field: "get_error_code", Code: "541"}, {Field: "get_error_code", Code: "541"},
		{Field: "get_error_code", Code: "2050"}, {Field: "get_error_code", Code: "9999"},
		{Field: "get_error_code", Code: "0"},
	}
	in.Signals.UpfreqComplete = boolPtr(false)
	in.Signals.EffectiveChips = intPtr(0)
	in.Signals.PowerLimitW = intPtr(9800)
	var a Analyzer
	rep := a.Evaluate(in)
	if countCode(rep, "whatsminer_board_chip_id_541") != 1 {
		t.Fatalf("duplicate 541 should be deduped: %+v", rep.Findings)
	}
	f, ok := findingByCode(rep, "whatsminer_board_chip_id_541")
	if !ok || f.Category != CategoryHashboard || f.Confidence != ConfidenceReported || f.RawCode != "541" || !strings.Contains(f.Title, "Slot1") {
		t.Fatalf("unexpected 541 finding: %+v", f)
	}
	if _, ok := findingByCode(rep, "whatsminer_pool_switch_failed"); !ok {
		t.Fatalf("2050 mapping missing: %+v", rep.Findings)
	}
	unknown, ok := findingByCode(rep, "vendor_code_unknown")
	if !ok || unknown.RawCode != "9999" || unknown.Category != CategoryUnknown || !strings.Contains(unknown.Title, "9999") || !strings.Contains(unknown.Source, "未收录") {
		t.Fatalf("unknown vendor code not preserved conservatively: %+v", unknown)
	}
	eff, ok := findingByCode(rep, "effective_chips_zero")
	if !ok || eff.Severity != SeverityError || !strings.Contains(strings.Join(eff.PossibleCauses, " "), "芯片") {
		t.Fatalf("effective chips zero finding wrong: %+v", eff)
	}
	if _, ok := findingByCode(rep, "upfreq_incomplete"); !ok {
		t.Fatalf("upfreq incomplete finding missing: %+v", rep.Findings)
	}
	factsJSON, _ := json.Marshal(rep.Facts)
	for _, want := range []string{"升频完成", "有效芯片数", "0", "9800 W"} {
		if !strings.Contains(string(factsJSON), want) {
			t.Fatalf("facts missing %q: %s", want, factsJSON)
		}
	}
	if rep.Primary == nil || rep.Primary.Code != "effective_chips_zero" {
		t.Fatalf("effective chips zero should outrank warnings, got %+v", rep.Primary)
	}

	// On an unconfigured idle miner these optional fields are not hardware faults.
	var b Analyzer
	pending := normalInput()
	pending.Brand = "whatsminer"
	pending.Signals.PoolsKnown = true
	pending.Pools = nil
	pending.HashrateGHS = 0
	pending.Signals.UpfreqComplete = boolPtr(false)
	pending.Signals.EffectiveChips = intPtr(0)
	rep = b.Evaluate(pending)
	if len(rep.Findings) != 1 || rep.Findings[0].Code != "pool_unconfigured" {
		t.Fatalf("unconfigured miner optional signals should be suppressed: %+v", rep.Findings)
	}
}

func TestBitdeerRawFieldsAndIceRiverBooleans(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.Brand = "bitdeer"
	in.Signals.VendorAlerts = []VendorAlert{
		{Field: "Error Code", Code: "E_TEMP"},
		{Field: "PSU Error", Code: "0x00000002"},
		{Field: "PM State", Code: "Error"},
		{Field: "Error Code", Code: "E_CUSTOM"},
		{Field: "PM State", Code: "Low Power"},
	}
	rep := a.Evaluate(in)
	if f, ok := findingByCode(rep, "bitdeer_temp_error"); !ok || f.Category != CategoryCooling || f.Confidence != ConfidencePossible || !strings.Contains(f.Title, "E_TEMP") {
		t.Fatalf("E_TEMP should remain a conservative cooling clue: %+v", f)
	}
	psu, ok := findingByCode(rep, "power_psu_error")
	if !ok || psu.RawCode != "0x00000002" || psu.Category != CategoryPower || psu.Confidence != ConfidenceReported || !strings.Contains(psu.Title, "0x00000002") {
		t.Fatalf("PSU Error mapping wrong: %+v", psu)
	}
	if _, ok := findingByCode(rep, "power_pm_state_error"); !ok {
		t.Fatalf("PM State error mapping missing: %+v", rep.Findings)
	}
	// E_CUSTOM and the benign PM State both appear in findings/facts? Only E_CUSTOM is an unknown finding.
	unknownCount := 0
	for _, f := range rep.Findings {
		if f.Code == "vendor_code_unknown" {
			unknownCount++
			if f.RawCode != "E_CUSTOM" {
				t.Fatalf("unexpected unknown raw code: %+v", f)
			}
		}
	}
	if unknownCount != 1 {
		t.Fatalf("unknown error code count=%d findings=%+v", unknownCount, rep.Findings)
	}
	var b Analyzer
	ice := normalInput()
	ice.Brand = "iceriver"
	ice.Signals.VendorAlerts = []VendorAlert{
		{Field: "online", Code: "false"}, {Field: "powstate", Code: "false"},
		{Field: "netstate", Code: "false"}, {Field: "fanstate", Code: "false"},
		{Field: "online", Code: "true"},
	}
	rep = b.Evaluate(ice)
	for _, code := range []string{"device_reports_offline", "not_mining", "device_network_issue", "fan_fault"} {
		if _, ok := findingByCode(rep, code); !ok {
			t.Fatalf("IceRiver false boolean %q mapping missing: %+v", code, rep.Findings)
		}
	}
	if rep.Primary == nil || rep.Primary.Code != "device_reports_offline" {
		t.Fatalf("offline device report should be primary: %+v", rep.Primary)
	}

	// powstate=false is normal while a new miner is still unconfigured.
	var c Analyzer
	idle := normalInput()
	idle.Brand = "iceriver"
	idle.Signals.PoolsKnown = true
	idle.Pools = nil
	idle.HashrateGHS = 0
	idle.Signals.VendorAlerts = []VendorAlert{{Field: "powstate", Code: "false"}}
	rep = c.Evaluate(idle)
	if len(rep.Findings) != 1 || rep.Findings[0].Code != "pool_unconfigured" {
		t.Fatalf("unconfigured IceRiver powstate=false should not be fault: %+v", rep.Findings)
	}
}

func TestJasminerNetworkStatusMapping(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.Brand = "jasminer"
	in.Signals.VendorAlerts = []VendorAlert{
		{Field: "network", Code: "connected"}, {Field: "network", Code: "online"},
		{Field: "network", Code: "disconnected"}, {Field: "network", Code: "disconnected"},
	}
	rep := a.Evaluate(in)
	f, ok := findingByCode(rep, "device_network_issue")
	if !ok {
		t.Fatalf("Jasminer disconnected network missing: %+v", rep.Findings)
	}
	if f.Category != CategoryNetwork || f.Confidence != ConfidenceReported || f.RawCode != "disconnected" ||
		!strings.Contains(f.Title, "network=disconnected") || !strings.Contains(f.RuleID, "jasminer") {
		t.Fatalf("unexpected Jasminer network finding: %+v", f)
	}
	if countCode(rep, "device_network_issue") != 1 {
		t.Fatalf("duplicate network status should dedupe: %+v", rep.Findings)
	}

	var b Analyzer
	in.Signals.VendorAlerts = []VendorAlert{{Field: "network", Code: "connected"}}
	rep = b.Evaluate(in)
	if _, ok := findingByCode(rep, "device_network_issue"); ok {
		t.Fatalf("connected Jasminer network must not raise fault: %+v", rep.Findings)
	}
}

func TestReportPrivacyAndSchema(t *testing.T) {
	var a Analyzer
	in := normalInput()
	in.Pools = []PoolInfo{{URL: "stratum+tcp://private-pool.example:3333", User: "secretWallet.secretWorker", Status: "Alive"}}
	rep := a.Evaluate(in)
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(raw)
	for _, secret := range []string{"private-pool.example", "secretWallet", "secretWorker"} {
		if strings.Contains(s, secret) {
			t.Fatalf("report leaked pool/worker detail %q: %s", secret, s)
		}
	}
	for _, want := range []string{`"schema_version":"` + SchemaVersion + `"`, `"catalog_version":"` + CatalogVersion + `"`, `"findings":[]`} {
		if !strings.Contains(s, want) {
			t.Fatalf("report JSON missing %s: %s", want, s)
		}
	}
}

func TestIsZeroVendorValue(t *testing.T) {
	for _, s := range []string{"", " ", "0", "000", "0x0", "0x00000000", "0X0000"} {
		if !IsZeroVendorValue(s) {
			t.Errorf("IsZeroVendorValue(%q)=false, want true", s)
		}
	}
	for _, s := range []string{"1", "540", "0x00000002", "E_TEMP", "false", "0b10"} {
		if IsZeroVendorValue(s) {
			t.Errorf("IsZeroVendorValue(%q)=true, want false", s)
		}
	}
}

func TestOutcomeCategoryValidationAndStableSchema(t *testing.T) {
	for _, valid := range []string{
		CategoryConnectivity, CategoryCooling, CategoryHashboard, CategoryPower,
		CategoryConfig, CategoryNetwork, CategoryPerformance, CategoryFirmware, CategoryUnknown,
	} {
		if !IsValidOutcomeCategory(valid) {
			t.Errorf("IsValidOutcomeCategory(%q)=false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "other", "psu", "COOLING", " cooling", "blocked", "../x", "<script>"} {
		if IsValidOutcomeCategory(invalid) {
			t.Errorf("IsValidOutcomeCategory(%q)=true, want false", invalid)
		}
	}
	out := Outcome{
		SchemaVersion: OutcomeSchemaVersion, CatalogVersion: CatalogVersion,
		MinerIP: "192.0.2.10", MinerBrand: "whatsminer", MinerModel: "M63", MinerFirmware: "fw",
		PrimaryCode: "whatsminer_board_chip_id_541", PrimaryRuleID: "vendor.whatsminer.541",
		PrimaryCategory: CategoryHashboard, ActualCategory: CategoryCooling, RecordedAtTs: 1234,
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema_version", "catalog_version", "miner_ip", "miner_brand", "miner_model", "miner_firmware", "primary_code", "primary_rule_id", "primary_category", "actual_category", "recorded_at_ts"} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("outcome JSON missing %q: %s", key, raw)
		}
	}
	for _, forbidden := range []string{"note", "password", "wallet", "log", "token"} {
		if _, ok := decoded[forbidden]; ok {
			t.Errorf("outcome schema should not carry free-text/secret field %q: %s", forbidden, raw)
		}
	}
}
