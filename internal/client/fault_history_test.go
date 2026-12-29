package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/fault"
	"aerotunnel/internal/miner"
)

func testClientEvent(idIP, key, code string, opened int64, status string) fault.Event {
	ev := fault.Event{
		SchemaVersion: fault.EventSchemaVersion, AgentID: "ag_client_buffer1", SiteID: "line-c",
		MinerIP: idIP, Brand: "whatsminer", Model: "M63", FaultKey: key, Code: code, RuleID: "rule." + key,
		Category: fault.CategoryCooling, Severity: fault.SeverityWarn, Confidence: fault.ConfidenceReported,
		Title: "故障线索 " + code, Summary: "summary", OpenedAtTs: opened, LastSeenAtTs: opened,
		Status: status, Origin: "client",
	}
	if status == fault.EventStatusRecovered {
		ev.RecoveredAtTs = opened + 1500
		ev.DurationMs = 1500
	}
	return fault.NormalizeEvent(ev)
}

func TestFaultHistoryBufferRotationOfflineQueueAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fault-history.ndjson")
	buf := NewFaultHistoryBuffer()
	if err := buf.Open(path); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	// Deterministic IDs + idempotent upsert.
	e1 := testClientEvent("192.0.2.10", "cooling.high_temp|high_temp", "high_temp", now-3000, fault.EventStatusOpen)
	if e1.ID == "" {
		t.Fatal("deterministic event ID not filled")
	}
	if err := buf.Upsert(e1, false, now); err != nil {
		t.Fatal(err)
	}
	e1Dup := e1
	e1Dup.ID = ""
	if err := buf.Upsert(e1Dup, false, now); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 1 || buf.PendingCount() != 1 {
		t.Fatalf("idempotent upsert failed: len=%d pending=%d", buf.Len(), buf.PendingCount())
	}
	if err := buf.Upsert(testClientEvent("192.0.2.11", "power.psu|psu", "psu", now-2000, fault.EventStatusOpen), false, now); err != nil {
		t.Fatal(err)
	}
	// Recovery event keeps deterministic ID for the same opened timestamp.
	e1Rec := testClientEvent("192.0.2.10", "cooling.high_temp|high_temp", "high_temp", now-3000, fault.EventStatusRecovered)
	if e1Rec.ID != e1.ID {
		t.Fatalf("recovered event ID changed: %q vs %q", e1Rec.ID, e1.ID)
	}
	if err := buf.Upsert(e1Rec, false, now); err != nil {
		t.Fatal(err)
	}
	batch := buf.PendingBatch(1)
	if len(batch) != 1 || batch[0].ID != e1.ID || batch[0].Status != fault.EventStatusRecovered {
		t.Fatalf("pending batch ordering/limit wrong: %+v", batch)
	}
	if all := buf.PendingBatch(fault.MaxSnapshotEvents); len(all) != 2 {
		t.Fatalf("pending all len=%d", len(all))
	}
	// Ack clears the acknowledged ID from the offline queue; reload preserves it.
	if err := buf.MarkSynced([]string{e1.ID}, now+10); err != nil {
		t.Fatal(err)
	}
	if buf.PendingCount() != 1 {
		t.Fatalf("pending after ack=%d", buf.PendingCount())
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), clientFaultHistorySchema) {
		t.Fatalf("buffer file missing/invalid: err=%v raw=%s", err, raw)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	// Append crash-truncated tail then reload: earlier synced state survives.
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.WriteString(`{"schema_version":"aerotunnel-client-fault-history-v1","event":{"id":"fe_trunc`)
	_ = f.Close()
	reloaded := NewFaultHistoryBuffer()
	if err := reloaded.Open(path); err != nil {
		t.Fatal(err)
	}
	if reloaded.Len() != 2 || reloaded.PendingCount() != 1 || reloaded.PendingBatch(10)[0].MinerIP != "192.0.2.11" {
		t.Fatalf("reload after truncated tail wrong: len=%d pending=%d", reloaded.Len(), reloaded.PendingCount())
	}
	// Old policy: retention days clamp to 7..30 and old events drop.
	oldBuf := NewFaultHistoryBuffer()
	oldBuf.SetPolicy(1, 10) // clamped to 7 days, max clamped to 50
	if oldBuf.retentionDays != 7 || oldBuf.maxEvents != 50 {
		t.Fatalf("policy clamp wrong: %d/%d", oldBuf.retentionDays, oldBuf.maxEvents)
	}
	if err := oldBuf.Open(filepath.Join(dir, "old.ndjson")); err != nil {
		t.Fatal(err)
	}
	_ = oldBuf.Upsert(testClientEvent("192.0.2.12", "rule.old|old", "old", now-8*24*60*60*1000, fault.EventStatusRecovered), false, now)
	if oldBuf.Len() != 0 {
		t.Fatalf("expired event kept: len=%d", oldBuf.Len())
	}
	// Max-length rotation: 60 unsynced events -> bounded 50, newest kept.
	rot := NewFaultHistoryBuffer()
	rot.SetPolicy(30, 50)
	if err := rot.Open(filepath.Join(dir, "rot.ndjson")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		ev := testClientEvent("192.0.2.20", "r|k", "k", now-int64(60-i)*1000, fault.EventStatusOpen)
		ev.ID = fault.EventID("ag_client_buffer1", ev.MinerIP, ev.FaultKey, ev.OpenedAtTs)
		if err := rot.Upsert(ev, false, now); err != nil {
			t.Fatal(err)
		}
	}
	if rot.Len() != 50 {
		t.Fatalf("rotation kept %d events, want 50", rot.Len())
	}
	if batch := rot.PendingBatch(200); len(batch) != fault.MaxSnapshotEvents {
		t.Fatalf("batch limit=%d, want %d", len(batch), fault.MaxSnapshotEvents)
	}
	// Compacted file must not grow unbounded with stale lines.
	rotRaw, _ := os.ReadFile(filepath.Join(dir, "rot.ndjson"))
	lineCount := len(strings.Split(strings.TrimSpace(string(rotRaw)), "\n"))
	if lineCount > 50 {
		t.Fatalf("rotated buffer file lines=%d, want <=50", lineCount)
	}
}

type historyTestDriver struct {
	snapshot *miner.MinerSnapshot
	fail     bool
}

func (d *historyTestDriver) Brand() string { return "antminer" }
func (d *historyTestDriver) Detect(context.Context, string, []miner.Credential) (bool, *miner.MinerSnapshot, error) {
	return false, nil, nil
}
func (d *historyTestDriver) FetchStats(context.Context, string, []miner.Credential) (*miner.MinerSnapshot, error) {
	if d.fail {
		return nil, errors.New("offline")
	}
	cp := *d.snapshot
	return &cp, nil
}
func (d *historyTestDriver) SetPools(context.Context, string, []miner.PoolEntry, []miner.Credential) error {
	return nil
}
func (d *historyTestDriver) Reboot(context.Context, string, []miner.Credential) error { return nil }
func (d *historyTestDriver) Blink(context.Context, string, bool, []miner.Credential) error {
	return nil
}
func (d *historyTestDriver) SetPowerMode(context.Context, string, string, []miner.Credential) error {
	return nil
}

func TestFaultReporterEventLifecycleBatchLimitAndLegacyAck(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UnixMilli()
	const ip = "192.0.2.90"
	state := `{"miners":[{"ip":"` + ip + `","mac":"02:00:00:00:00:90","brand":"antminer","model":"S21","firmware":"fw","status":"online","hashrate_ghs":0,"rated_hash_ghs":100000,"temp_chip_max":95,"chains_total":3,"chains_alive":3,"updated_at_ts":` + itoa64(now) + `,"last_success_ts":` + itoa64(now) + `}]}`
	statePath := filepath.Join(dir, "fleet-state.json")
	if err := os.WriteFile(statePath, []byte(state), 0o600); err != nil {
		t.Fatal(err)
	}
	fleet := miner.NewManager(statePath, miner.FleetConfig{Enabled: true, MaxTempC: 85, TimeoutMS: 100}, nil)
	defer fleet.Close()
	drv := &historyTestDriver{snapshot: &miner.MinerSnapshot{
		IP: ip, MAC: "02:00:00:00:00:90", Brand: "antminer", Model: "S21", Firmware: "fw", Status: miner.StatusOnline,
		HashrateGHS: 0, RatedHashGHS: 100000, TempChipMax: 95, ChainsTotal: 3, ChainsAlive: 3,
		UpdatedAtTs: now, LastSuccessTs: now,
	}}
	fleet.SetDrivers([]miner.Driver{drv})
	fleet.RefreshIPs([]string{ip})
	fleet.RefreshIPs([]string{ip})

	buf := NewFaultHistoryBuffer()
	if err := buf.Open(filepath.Join(dir, "fault-history.ndjson")); err != nil {
		t.Fatal(err)
	}
	rep := &FaultReporter{agentID: "ag_client_hist_01", siteID: "line-c", version: "v2.0.8-test", fleet: fleet, history: buf}
	rep.observeFaults(now)
	openEvents := buf.OpenEvents()
	if len(openEvents) == 0 {
		t.Fatalf("observeFaults did not open any event; buffer=%+v", buf.Events())
	}
	for _, ev := range openEvents {
		if ev.ID == "" || ev.Status != fault.EventStatusOpen || ev.AgentID != rep.agentID || ev.SiteID != rep.siteID || ev.Origin != "client" {
			t.Fatalf("unexpected open event: %+v", ev)
		}
		wantID := fault.EventID(rep.agentID, ev.MinerIP, ev.FaultKey, ev.OpenedAtTs)
		if ev.ID != wantID {
			t.Fatalf("event ID not deterministic: %q vs %q", ev.ID, wantID)
		}
	}
	pendingBefore := buf.PendingCount()
	if pendingBefore == 0 {
		t.Fatal("expected pending events in offline queue")
	}
	snap := rep.BuildSnapshot()
	if len(snap.Events) != pendingBefore || len(snap.Events) > fault.MaxSnapshotEvents {
		t.Fatalf("snapshot events=%d pending=%d", len(snap.Events), pendingBefore)
	}
	// Steady-state observe must not duplicate or flip synced state.
	rep.observeFaults(now + 500)
	if buf.PendingCount() != pendingBefore || len(buf.Events()) != len(openEvents) {
		t.Fatalf("steady observe changed queue: pending=%d len=%d", buf.PendingCount(), len(buf.Events()))
	}
	// Old server ack has no accepted IDs -> queue retained for bounded retry.
	if err := rep.applyEventAck(snap.Events, fault.AgentAck{OK: true, Miners: 1, OutcomesAdded: 0}, now+600); err != nil {
		t.Fatal(err)
	}
	if buf.PendingCount() != pendingBefore {
		t.Fatalf("old-server ack cleared queue unexpectedly: pending=%d", buf.PendingCount())
	}
	// New server ack clears queue by accepted IDs.
	ids := make([]string, 0, len(snap.Events))
	for _, ev := range snap.Events {
		ids = append(ids, ev.ID)
	}
	if err := rep.applyEventAck(snap.Events, fault.AgentAck{OK: true, EventsAccepted: len(ids), AcceptedEventIDs: ids}, now+700); err != nil {
		t.Fatal(err)
	}
	if buf.PendingCount() != 0 {
		t.Fatalf("acked events still pending: %d", buf.PendingCount())
	}
	// BuildSnapshot omits empty events for legacy-compatible JSON.
	snapCleared := rep.BuildSnapshot()
	rawSnap, _ := json.Marshal(snapCleared)
	if strings.Contains(string(rawSnap), `"events"`) {
		t.Fatalf("empty events must be omitempty: %s", rawSnap)
	}

	// Miner recovers -> open events close with the same IDs and are requeued.
	drv.snapshot = &miner.MinerSnapshot{
		IP: ip, MAC: "02:00:00:00:00:90", Brand: "antminer", Model: "S21", Firmware: "fw", Status: miner.StatusOnline,
		HashrateGHS: 98000, RatedHashGHS: 100000, TempChipMax: 62, ChainsTotal: 3, ChainsAlive: 3,
		UpdatedAtTs: now + 4000, LastSuccessTs: now + 4000,
	}
	fleet.RefreshIPs([]string{ip})
	rep.observeFaults(now + 5000)
	closedEvents := buf.Events()
	recoveredCount := 0
	for _, ev := range closedEvents {
		if ev.Status == fault.EventStatusRecovered {
			recoveredCount++
			if ev.RecoveredAtTs < ev.OpenedAtTs || ev.DurationMs != ev.RecoveredAtTs-ev.OpenedAtTs {
				t.Fatalf("recovered duration wrong: %+v", ev)
			}
		}
	}
	if recoveredCount == 0 || buf.PendingCount() == 0 {
		t.Fatalf("recovery did not enqueue recovered events: recovered=%d pending=%d", recoveredCount, buf.PendingCount())
	}
	for _, ev := range buf.PendingBatch(fault.MaxSnapshotEvents) {
		if ev.Status != fault.EventStatusRecovered {
			t.Fatalf("expected only recovered events pending after recovery, got %+v", ev)
		}
	}
	// No still-open events remain.
	if opens := buf.OpenEvents(); len(opens) != 0 {
		t.Fatalf("open events remain after recovery: %+v", opens)
	}
}

func TestFleetFaultHistoryLocalEndpointReadOnly(t *testing.T) {
	wc := newFleetNetworkTestConsole(t, `{"miners":[]}`)
	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/fleet/faults/history", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) {
		t.Fatalf("no reporter response unexpected: code=%d body=%s", rec.Code, rec.Body.String())
	}
	buf := NewFaultHistoryBuffer()
	buf.SetPolicy(21, 100)
	now := time.Now().UnixMilli()
	path := filepath.Join(t.TempDir(), "fault-history.ndjson")
	if err := buf.Open(path); err != nil {
		t.Fatal(err)
	}
	e1 := testClientEvent("192.0.2.10", "cooling.high|high", "high", now-5000, fault.EventStatusOpen)
	e2 := testClientEvent("192.0.2.11", "power.psu|psu", "psu", now-9000, fault.EventStatusOpen)
	e3 := testClientEvent("192.0.2.11", "power.psu|psu", "psu", now-1000, fault.EventStatusRecovered)
	if err := buf.Upsert(e1, false, now); err != nil {
		t.Fatal(err)
	}
	if err := buf.Upsert(e2, true, now); err != nil {
		t.Fatal(err)
	}
	if err := buf.Upsert(e3, true, now); err != nil {
		t.Fatal(err)
	}
	rep := &FaultReporter{history: buf}
	rep.status = FaultReporterStatus{Enabled: true, AgentID: "ag_local_hist_01", SiteID: "line-c", IntervalSec: 60, PendingEvents: buf.PendingCount(), BufferedEvents: buf.Len()}
	wc.SetFaultReporter(rep)

	get := func(target string) map[string]any {
		rec := httptest.NewRecorder()
		wc.route(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s code=%d body=%s", target, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v body=%s", target, err, rec.Body.String())
		}
		return out
	}
	all := get("/api/fleet/faults/history?limit=10")
	if all["ok"] != true || all["available"] != true || int(all["total"].(float64)) != 3 || int(all["pending"].(float64)) != 1 || int(all["open"].(float64)) != 2 {
		t.Fatalf("local history summary wrong: %+v", all)
	}
	policy := all["policy"].(map[string]any)
	if int(policy["retention_days"].(float64)) != 21 || int(policy["max_events"].(float64)) != 100 {
		t.Fatalf("local history policy wrong: %+v", policy)
	}
	events := all["events"].([]any)
	if len(events) != 3 {
		t.Fatalf("events len=%d", len(events))
	}
	first := events[0].(map[string]any)
	if first["miner_ip"] != "192.0.2.11" || first["status"] != "recovered" || first["synced"] != true {
		t.Fatalf("newest event order/synced flag wrong: %+v", first)
	}
	// pending=1 filter returns only the unacknowledged unsynced event.
	pending := get("/api/fleet/faults/history?pending=1")
	if pe := pending["events"].([]any); len(pe) != 1 || pe[0].(map[string]any)["id"] != e1.ID || pe[0].(map[string]any)["synced"] != false {
		t.Fatalf("pending filter wrong: %+v", pending["events"])
	}
	// ip + status filters.
	filtered := get("/api/fleet/faults/history?ip=192.0.2.11&status=open")
	if fe := filtered["events"].([]any); len(fe) != 1 || fe[0].(map[string]any)["id"] != e2.ID {
		t.Fatalf("ip/status filter wrong: %+v", filtered["events"])
	}
	// Read-only endpoint rejects POST and leaks no sensitive field names.
	recPost := httptest.NewRecorder()
	wc.route(recPost, httptest.NewRequest(http.MethodPost, "/api/fleet/faults/history", nil))
	if recPost.Code != http.StatusNotFound {
		t.Fatalf("POST local history should be 404, got %d", recPost.Code)
	}
	if strings.Contains(rec.Body.String(), `"pass"`) || strings.Contains(rec.Body.String(), "wallet") {
		t.Fatalf("local history exposed credential fields: %s", rec.Body.String())
	}
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
