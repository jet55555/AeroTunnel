package fault

import "testing"

func TestFaultEventIdentityAndNormalization(t *testing.T) {
	if got := FaultKey("rule.a", "code_a"); got != "rule.a|code_a" {
		t.Fatalf("FaultKey = %q", got)
	}
	if got := FaultKey("", "code_a"); got != "code_a" {
		t.Fatalf("FaultKey fallback = %q", got)
	}
	id1 := EventID("ag_1234567890", "192.0.2.10", "rule.a|code_a", 1700000000000)
	id2 := EventID("ag_1234567890", "192.0.2.10", "rule.a|code_a", 1700000000000)
	id3 := EventID("ag_1234567890", "192.0.2.10", "rule.a|code_a", 1700000000001)
	if id1 != id2 || len(id1) != 3+24 || id1[:3] != "fe_" || id1 == id3 {
		t.Fatalf("deterministic event IDs wrong: %q %q %q", id1, id2, id3)
	}

	open := NormalizeEvent(Event{AgentID: "ag_1234567890", MinerIP: "192.0.2.10", RuleID: "r", Code: "c", OpenedAtTs: 1000})
	if open.ID == "" || open.FaultKey != "r|c" || open.Status != EventStatusOpen || open.SchemaVersion != EventSchemaVersion || open.DurationMs != 0 {
		t.Fatalf("normalize open event: %+v", open)
	}
	rec := NormalizeEvent(Event{ID: open.ID, AgentID: "ag_1234567890", MinerIP: "192.0.2.10", FaultKey: "r|c", OpenedAtTs: 1000, RecoveredAtTs: 4600})
	if rec.Status != EventStatusRecovered || rec.DurationMs != 3600 || rec.ID != open.ID {
		t.Fatalf("normalize recovered event: %+v", rec)
	}
	if !IsValidEventStatus(EventStatusOpen) || !IsValidEventStatus(EventStatusRecovered) || IsValidEventStatus("other") {
		t.Fatal("event status validation wrong")
	}
	for _, mode := range []string{ManualModeCurrent, ManualModeHistory, ManualModeStandalone} {
		if !IsValidManualMode(mode) {
			t.Fatalf("manual mode %q should be valid", mode)
		}
	}
	if IsValidManualMode("bogus") {
		t.Fatal("bogus manual mode accepted")
	}
	for _, d := range []string{DispositionFixed, DispositionObserving, DispositionPendingRepair, DispositionFalsePositive} {
		if !IsValidDisposition(d) {
			t.Fatalf("disposition %q should be valid", d)
		}
	}
	if IsValidDisposition("bogus") {
		t.Fatal("bogus disposition accepted")
	}
	if !IsValidOutcomeCategory(CategoryCooling) || IsValidOutcomeCategory("cooling_blocked") {
		t.Fatal("outcome category validation wrong")
	}
}
