package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fault"
	"aerotunnel/internal/proxy"
)

func healthySnapshot(agentID, siteID string, now int64) fault.AgentSnapshot {
	s := sampleAgentSnapshot(agentID, siteID, now)
	healthy := fault.Report{SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: now, AnalyzedAtTs: now, Note: "未发现已知异常"}
	for i := range s.Miners {
		s.Miners[i].LastSuccessTs = now
		s.Miners[i].UpdatedAtTs = now
		s.Miners[i].Report = healthy
	}
	s.Outcomes = nil
	s.Events = nil
	return s
}

func TestFaultHubHistorySnapshotLifecycleTruncatedRecoveryAndDefaults(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "fault-hub.json")
	hub := NewFaultHub()
	if err := hub.SetStorePath(store); err != nil {
		t.Fatal(err)
	}
	if hub.historyRetentionDays != defaultFaultHistoryDays || hub.maxHistoryRecords != defaultFaultHistoryMax {
		t.Fatalf("default history policy = %d days / %d records", hub.historyRetentionDays, hub.maxHistoryRecords)
	}
	now := time.Now().UnixMilli()
	snap := sampleAgentSnapshot("ag_history_lifecycle", "line-a", now)
	ack, err := hub.Ingest(snap, now)
	if err != nil || !ack.OK || ack.EventsAccepted != 0 || len(ack.AcceptedEventIDs) != 0 {
		t.Fatalf("legacy snapshot ingest ack=%+v err=%v", ack, err)
	}
	historyPath := filepath.Join(dir, "fault-history.ndjson")
	raw, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatalf("history file not created: %v", err)
	}
	if !strings.Contains(string(raw), fault.EventSchemaVersion) || strings.Contains(string(raw), "secretWallet") || strings.Contains(string(raw), "FixturePass") {
		t.Fatalf("history file content unexpected: %s", raw)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(historyPath); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("history file mode=%v err=%v, want 0600", info.Mode().Perm(), err)
		}
	}
	// Two findings on 192.0.2.10 -> two open events; the healthy miner has none.
	res := hub.QueryHistory(FaultHistoryFilter{Days: 30, View: "events"}, now)
	if res.Total != 2 || len(res.Events) != 2 || res.Summary.Open != 2 || res.Summary.Recovered != 0 {
		t.Fatalf("open events after first snapshot = %+v", res)
	}
	for _, ev := range res.Events {
		if ev.Status != fault.EventStatusOpen || ev.MinerIP != "192.0.2.10" || ev.OpenedAtTs <= 0 || ev.ID == "" || ev.Origin != "server" {
			t.Fatalf("unexpected open event: %+v", ev.Event)
		}
	}
	// Re-sending the same snapshot must be idempotent (no duplicate events).
	if _, err := hub.Ingest(snap, now+1000); err != nil {
		t.Fatal(err)
	}
	if again := hub.QueryHistory(FaultHistoryFilter{Days: 30}, now+1000); again.Total != 2 {
		t.Fatalf("repeat snapshot duplicated events: total=%d", again.Total)
	}
	// Healthy snapshot closes both episodes.
	recSnap := healthySnapshot("ag_history_lifecycle", "line-a", now+5000)
	if ack, err := hub.Ingest(recSnap, now+5000); err != nil || !ack.OK {
		t.Fatalf("recovery ingest ack=%+v err=%v", ack, err)
	}
	closed := hub.QueryHistory(FaultHistoryFilter{Days: 30, Status: "recovered"}, now+5000)
	if closed.Total != 2 || closed.Summary.Open != 0 || closed.Summary.Recovered != 2 {
		t.Fatalf("recovered list = %+v", closed)
	}
	for _, ev := range closed.Events {
		if ev.Status != fault.EventStatusRecovered || ev.RecoveredAtTs != now+5000 || ev.DurationMs != ev.RecoveredAtTs-ev.OpenedAtTs || ev.DurationMs < 0 {
			t.Fatalf("unexpected recovered event: %+v", ev.Event)
		}
	}
	// Append a crash-truncated trailing line; reload must keep earlier events.
	f, err := os.OpenFile(historyPath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"schema_version":"aerotunnel-server-fault-history-v1","kind":"event","event":{"id":"fe_trunc`)
	_ = f.Close()
	reloaded := NewFaultHub()
	if err := reloaded.SetStorePath(store); err != nil {
		t.Fatalf("reload with truncated tail: %v", err)
	}
	if got := reloaded.QueryHistory(FaultHistoryFilter{Days: 30}, now+10000); got.Total != 2 || got.Summary.Recovered != 2 {
		t.Fatalf("reload after truncated tail lost history: %+v", got)
	}
}

func TestFaultHubHistoryPolicyRotationAndMaxRecords(t *testing.T) {
	dir := t.TempDir()
	hub := NewFaultHub()
	if err := hub.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	hub.SetHistoryPolicy(90, 2)
	now := time.Now().UnixMilli()
	// Three different agents each open 1 event; only the newest 2 records survive.
	for i, agent := range []string{"ag_rotate_0001", "ag_rotate_0002", "ag_rotate_0003"} {
		s := healthySnapshot(agent, "line-r", now+int64(i))
		s.Miners = s.Miners[:1]
		s.Miners[0].IP = "192.0.2." + string(rune('1'+i))
		s.Miners[0].Report = fault.Report{
			SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: now + int64(i), AnalyzedAtTs: now + int64(i),
			Findings: []fault.Finding{{
				RuleID: "rule.rotate", Code: "rotate_code", Category: fault.CategoryCooling, Severity: fault.SeverityWarn,
				Confidence: fault.ConfidenceReported, Title: "rotate", ObservedAtTs: now + int64(i),
			}},
		}
		if _, err := hub.Ingest(s, now+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	res := hub.QueryHistory(FaultHistoryFilter{ToTs: now + 10}, now+10)
	if res.Total != 2 {
		t.Fatalf("max history records rotation kept %d events, want 2", res.Total)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "fault-history.ndjson"))
	lines := 0
	for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(ln) != "" {
			lines++
		}
	}
	if lines > 2 {
		t.Fatalf("compacted history file has %d lines, want <= 2", lines)
	}

	// Retention days: history older than the retention window is dropped on append.
	dir2 := t.TempDir()
	hub2 := NewFaultHub()
	if err := hub2.SetStorePath(filepath.Join(dir2, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	hub2.SetHistoryPolicy(7, 100)
	old := now - 10*24*60*60*1000
	sOld := healthySnapshot("ag_rotate_old1", "line-r", old)
	sOld.Miners = sOld.Miners[:1]
	sOld.Miners[0].Report = fault.Report{
		SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: old, AnalyzedAtTs: old,
		Findings: []fault.Finding{{RuleID: "rule.old", Code: "old_code", Category: fault.CategoryPower, Severity: fault.SeverityError, Confidence: fault.ConfidenceReported, Title: "old", ObservedAtTs: old}},
	}
	if _, err := hub2.Ingest(sOld, old); err != nil {
		t.Fatal(err)
	}
	if got := hub2.QueryHistory(FaultHistoryFilter{ToTs: old}, old); got.Total != 1 {
		t.Fatalf("old event should exist before rotation, total=%d", got.Total)
	}
	// A later fresh snapshot triggers rotation against the current clock and
	// drops history older than the 7-day retention window.
	fresh := healthySnapshot("ag_rotate_new1", "line-r", now)
	if _, err := hub2.Ingest(fresh, now); err != nil {
		t.Fatal(err)
	}
	if got := hub2.QueryHistory(FaultHistoryFilter{ToTs: now + 10}, now+10); got.Total != 0 {
		t.Fatalf("expired history should be rotated out, total=%d", got.Total)
	}
}

func TestFaultHubClientEventBatchIdempotencyAndLegacyCompatibility(t *testing.T) {
	hub := NewFaultHub()
	now := time.Now().UnixMilli()
	opened := now - 30_000
	key := fault.FaultKey("vendor.test.541", "code_541")
	clientEv := fault.Event{
		SchemaVersion: fault.EventSchemaVersion, SiteID: "ignored", AgentID: "spoofed",
		MinerIP: "192.0.2.10", Brand: "whatsminer", Model: "M63", FaultKey: key, Code: "code_541", RuleID: "vendor.test.541",
		Category: fault.CategoryHashboard, Severity: fault.SeverityError, Confidence: fault.ConfidenceReported,
		Title: "client event title", Summary: "client summary", RawCode: "541",
		Clues:      []fault.EvidenceItem{{Field: "get_error_code", Value: "541", Source: "4028"}},
		OpenedAtTs: opened, Status: fault.EventStatusOpen, Origin: "client",
	}
	clientEv.ID = fault.EventID("ag_history_batch", clientEv.MinerIP, key, opened)
	snap := sampleAgentSnapshot("ag_history_batch", "line-a", now)
	snap.Events = []fault.Event{clientEv}
	ack, err := hub.Ingest(snap, now)
	if err != nil || !ack.OK || ack.EventsAccepted != 1 || ack.EventsAdded != 1 || len(ack.AcceptedEventIDs) != 1 || ack.AcceptedEventIDs[0] != clientEv.ID {
		t.Fatalf("client batch ack=%+v err=%v", ack, err)
	}
	// Spoofed agent/site must be overridden; deterministic ID preserved.
	res := hub.QueryHistory(FaultHistoryFilter{Days: 30, Q: "192.0.2.10"}, now)
	found := false
	for _, ev := range res.Events {
		if ev.FaultKey == key {
			found = true
			if ev.AgentID != "ag_history_batch" || ev.SiteID != "line-a" || ev.Origin != "client" || ev.Title != "client event title" {
				t.Fatalf("client event attribution/fields wrong: %+v", ev.Event)
			}
		}
	}
	if !found {
		t.Fatalf("client event not stored in history: %+v", res.Events)
	}
	countBefore := len(hub.QueryHistory(FaultHistoryFilter{Days: 30}, now).Events)
	// Resending same event is accepted idempotently (same accepted ID, zero added).
	ack2, err := hub.Ingest(snap, now+500)
	if err != nil || !ack2.OK || ack2.EventsAccepted != 1 || ack2.EventsAdded != 0 || len(ack2.AcceptedEventIDs) != 1 || ack2.AcceptedEventIDs[0] != clientEv.ID {
		t.Fatalf("repeat batch ack=%+v err=%v", ack2, err)
	}
	countAfter := len(hub.QueryHistory(FaultHistoryFilter{Days: 30}, now+500).Events)
	if countAfter > countBefore+2 { // snapshot diff may open at most the same/other finding episodes
		t.Fatalf("idempotent event batch duplicated history: before=%d after=%d", countBefore, countAfter)
	}
	// Over-limit event batch is rejected.
	tooMany := snap
	tooMany.Events = make([]fault.Event, fault.MaxSnapshotEvents+1)
	if _, err := hub.Ingest(tooMany, now+900); err == nil {
		t.Fatal("expected error for >50 events in one snapshot")
	}
	// Legacy snapshot JSON without events field still ingests and auto-archives.
	var raw bytes.Buffer
	legacy := sampleAgentSnapshot("ag_legacy_0001", "line-old", now)
	legacyRaw, _ := json.Marshal(legacy)
	if strings.Contains(string(legacyRaw), `"events"`) {
		t.Fatalf("omitempty events should be absent for legacy payload: %s", legacyRaw)
	}
	raw.Write(legacyRaw)
	raw.WriteByte('\n')
	hLegacy := NewFaultHub()
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() { hLegacy.HandleStream(serverConn); close(done) }()
	_ = clientConn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = clientConn.Write(raw.Bytes())
	var streamAck fault.AgentAck
	if err := json.NewDecoder(clientConn).Decode(&streamAck); err != nil || !streamAck.OK || streamAck.EventsAccepted != 0 || len(streamAck.AcceptedEventIDs) != 0 {
		t.Fatalf("legacy stream ack=%+v err=%v", streamAck, err)
	}
	_ = clientConn.Close()
	<-done
	if ov := hLegacy.Overview(now); ov.Summary.FaultMiners != 1 || ov.Summary.Miners != 2 {
		t.Fatalf("legacy overview changed: %+v", ov.Summary)
	}
	if hist := hLegacy.QueryHistory(FaultHistoryFilter{Days: 30}, now); hist.Total != 2 || hist.Summary.Open != 2 {
		t.Fatalf("legacy snapshot did not auto-create history: %+v", hist)
	}
}

func TestFaultHubManualHistoryStatsQueriesAndCSV(t *testing.T) {
	dir := t.TempDir()
	hub := NewFaultHub()
	if err := hub.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	start := now - 3600_000
	snap := sampleAgentSnapshot("ag_history_manual", "line-a", start)
	ack, err := hub.Ingest(snap, start)
	if err != nil || !ack.OK || ack.OutcomesAdded != 1 {
		t.Fatalf("ingest ack=%+v err=%v", ack, err)
	}
	openRes := hub.QueryHistory(FaultHistoryFilter{Days: 30, Status: "open"}, now)
	if openRes.Total != 2 || len(openRes.Events) != 2 {
		t.Fatalf("open events = %+v", openRes)
	}
	var target fault.Event
	for _, v := range openRes.Events {
		if v.FaultKey == fault.FaultKey("vendor.whatsminer.541", "whatsminer_board_chip_id_541") {
			target = v.Event
		}
	}
	if target.ID == "" {
		t.Fatalf("target event missing: %+v", openRes.Events)
	}
	// Add manual record linked to the current open event.
	rec, err := hub.AddManual(fault.ManualRecord{
		Mode: fault.ManualModeCurrent, EventID: target.ID, MinerIP: "192.0.2.10",
		ActualCategory: fault.CategoryCooling, Component: "=进水Y型滤网", SymptomNote: "拆洗滤网后温差下降", Disposition: fault.DispositionFixed,
	}, now, "admin")
	if err != nil {
		t.Fatalf("add current manual: %v", err)
	}
	if rec.ID == "" || rec.SchemaVersion != fault.ManualSchemaVersion || rec.Source != "server" || rec.Operator != "admin" ||
		rec.AgentID != "ag_history_manual" || rec.SiteID != "line-a" || rec.CreatedAtTs != now || rec.EventID != target.ID {
		t.Fatalf("manual record enrichment wrong: %+v", rec)
	}
	// Dedicated operator text overrides session fallback.
	rec2, err := hub.AddManual(fault.ManualRecord{
		Mode: fault.ManualModeStandalone, MinerIP: "192.0.2.50", Brand: "avalon", Model: "A1566",
		ActualCategory: fault.CategoryPower, Component: "P222B 电源", SymptomNote: "独立巡检发现电容鼓包",
		Disposition: fault.DispositionPendingRepair, Operator: "运维-张工",
	}, now+10, "admin")
	if err != nil || rec2.Operator != "运维-张工" || rec2.EventID != "" || rec2.AgentID != "" {
		t.Fatalf("standalone manual record wrong: %+v err=%v", rec2, err)
	}
	// Validation failures.
	badCases := []fault.ManualRecord{
		{Mode: fault.ManualModeStandalone, MinerIP: "127.0.0.1", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed},
		{Mode: fault.ManualModeStandalone, MinerIP: "not-ip", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed},
		{Mode: fault.ManualModeStandalone, MinerIP: "192.0.2.51", ActualCategory: "cooling_blocked", Disposition: fault.DispositionFixed},
		{Mode: fault.ManualModeStandalone, MinerIP: "192.0.2.51", ActualCategory: fault.CategoryPower, Disposition: "done"},
		{Mode: "bogus", MinerIP: "192.0.2.51", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed},
		{Mode: fault.ManualModeCurrent, MinerIP: "192.0.2.10", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed},
		{Mode: fault.ManualModeHistory, EventID: target.ID, MinerIP: "192.0.2.99", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed},
	}
	for i, tc := range badCases {
		if _, err := hub.AddManual(tc, now+20, "admin"); err == nil {
			t.Errorf("bad manual case %d unexpectedly succeeded", i)
		}
	}
	if _, err := hub.AddManual(fault.ManualRecord{Mode: fault.ManualModeHistory, EventID: "fe_missing", MinerIP: "192.0.2.10", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed}, now+20, "admin"); err != ErrFaultEventNotFound {
		t.Fatalf("missing event err=%v, want ErrFaultEventNotFound", err)
	}
	// Recovery closes the episodes; a current-mode manual must then be rejected,
	// while history-mode false-positive marking is accepted.
	recSnap := healthySnapshot("ag_history_manual", "line-a", start+5000)
	if _, err := hub.Ingest(recSnap, start+5000); err != nil {
		t.Fatal(err)
	}
	if _, err := hub.AddManual(fault.ManualRecord{Mode: fault.ManualModeCurrent, EventID: target.ID, MinerIP: "192.0.2.10", ActualCategory: fault.CategoryPower, Disposition: fault.DispositionFixed}, now+30, "admin"); err == nil {
		t.Fatal("current-mode manual on recovered event should be rejected")
	}
	fp, err := hub.AddManual(fault.ManualRecord{
		Mode: fault.ManualModeHistory, EventID: target.ID, MinerIP: "192.0.2.10",
		ActualCategory: fault.CategoryUnknown, Component: "控制板排线", SymptomNote: "计划性维护断网误报", Disposition: fault.DispositionFalsePositive,
	}, now+40, "admin")
	if err != nil || fp.Disposition != fault.DispositionFalsePositive {
		t.Fatalf("history-mode false positive manual: %+v err=%v", fp, err)
	}
	// Recurrence: the same miner faults again an hour later -> new episodes.
	relapseAt := start + 3600_000
	relapse := sampleAgentSnapshot("ag_history_manual", "line-a", relapseAt)
	relapse.Outcomes = nil
	if _, err := hub.Ingest(relapse, relapseAt); err != nil {
		t.Fatal(err)
	}
	// Filters / query features.
	all := hub.QueryHistory(FaultHistoryFilter{Days: 30, Status: "recovered"}, now+50)
	if all.Total < 2 || all.Summary.Recovered < 2 {
		t.Fatalf("recovered filter wrong: %+v", all.Summary)
	}
	confirmed := hub.QueryHistory(FaultHistoryFilter{Days: 30, Manual: "confirmed"}, now+50)
	if confirmed.Total == 0 {
		t.Fatal("confirmed manual filter returned nothing")
	}
	for _, v := range confirmed.Events {
		if len(v.Manuals) == 0 && len(v.Outcomes) == 0 {
			t.Fatalf("confirmed filter returned unconfirmed event: %+v", v.Event)
		}
	}
	fpOnly := hub.QueryHistory(FaultHistoryFilter{Days: 30, Manual: "false_positive"}, now+50)
	if fpOnly.Total != 1 || !fpOnly.Events[0].FalsePositive {
		t.Fatalf("false_positive filter wrong: total=%d", fpOnly.Total)
	}
	unconfirmed := hub.QueryHistory(FaultHistoryFilter{Days: 30, Manual: "unconfirmed"}, now+50)
	if unconfirmed.Total == 0 {
		t.Fatal("unconfirmed filter expected remaining events")
	}
	searched := hub.QueryHistory(FaultHistoryFilter{Days: 30, Q: "滤网"}, now+50)
	if searched.Total != 1 || searched.Events[0].ID != target.ID || searched.Events[0].ManualCount != 2 {
		t.Fatalf("text search manual note wrong: total=%d", searched.Total)
	}
	paged := hub.QueryHistory(FaultHistoryFilter{Days: 30, Page: 2, PageSize: 1}, now+50)
	if paged.Total < 2 || paged.Page != 2 || len(paged.Events) != 1 || paged.TotalPages < 2 {
		t.Fatalf("pagination wrong: %+v", paged)
	}
	byMiner := hub.QueryHistory(FaultHistoryFilter{Days: 30, View: "miners"}, now+50)
	if len(byMiner.Miners) == 0 {
		t.Fatal("miner aggregation empty")
	}
	var agg192 FaultMinerAgg
	for _, a := range byMiner.Miners {
		if a.MinerIP == "192.0.2.10" {
			agg192 = a
		}
	}
	if agg192.EventCount < 2 || agg192.ManualCount < 2 || agg192.OutcomeCount < 1 || agg192.PrimaryManualCategory != fault.CategoryCooling || !agg192.CurrentFault {
		t.Fatalf("miner aggregation wrong: %+v", agg192)
	}
	// Standalone records are returned alongside event view.
	eventsView := hub.QueryHistory(FaultHistoryFilter{Days: 30, IP: "192.0.2.50"}, now+50)
	if len(eventsView.StandaloneManuals) != 1 || eventsView.StandaloneManuals[0].ID != rec2.ID {
		t.Fatalf("standalone manual not returned: %+v", eventsView.StandaloneManuals)
	}
	// Stats.
	stats := hub.HistoryStats(now-30*24*60*60*1000, now+100, now+100)
	if stats.TotalEvents < 2 || stats.RecoveredEvents < 2 || stats.ManualRecords != 3 || stats.OutcomeRecords != 1 ||
		stats.FalsePositive != 1 || stats.ManualConfirmed != 3 || stats.TotalManual != 4 || stats.UnconfirmedEvents == 0 {
		t.Fatalf("history stats wrong: %+v", stats)
	}
	sumDist := 0
	for _, d := range stats.CategoryDistribution {
		sumDist += d.Count
	}
	if sumDist != stats.ManualConfirmed {
		t.Fatalf("distribution sum=%d confirmed=%d", sumDist, stats.ManualConfirmed)
	}
	if len(stats.RepeatMiners) == 0 || stats.RepeatMiners[0].MinerIP != "192.0.2.10" || stats.RepeatMiners[0].EventCount < 2 || !stats.RepeatMiners[0].CurrentFault {
		t.Fatalf("repeat miners wrong: %+v", stats.RepeatMiners)
	}
	// CSV contains rows and neutralizes formula injection in component.
	csvBytes, err := hub.HistoryCSV(FaultHistoryFilter{Days: 30, Q: "192.0.2.10"}, now+50)
	if err != nil {
		t.Fatal(err)
	}
	csvText := string(csvBytes)
	if !strings.HasPrefix(csvText, "\xEF\xBB\xBF") || !strings.Contains(csvText, "事件ID") || !strings.Contains(csvText, "'=进水Y型滤网") {
		t.Fatalf("csv output unexpected: %s", csvText)
	}
	// Persistence reload preserves events, manuals and indexes.
	reloaded := NewFaultHub()
	if err := reloaded.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatalf("reload: %v", err)
	}
	reStats := reloaded.HistoryStats(now-30*24*60*60*1000, now+100, now+100)
	if reStats.TotalEvents != stats.TotalEvents || reStats.ManualRecords != 3 || reStats.FalsePositive != 1 {
		t.Fatalf("reloaded stats differ: %+v vs %+v", reStats, stats)
	}
	if got := reloaded.QueryHistory(FaultHistoryFilter{Days: 30, Q: "滤网"}, now+50); got.Total != 1 || got.Events[0].ManualCount != 2 {
		t.Fatalf("reloaded manual links wrong: %+v", got)
	}
}

func TestFaultHistoryPanelAPIsAuthManualCSV(t *testing.T) {
	dir := t.TempDir()
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Tunnel.Enabled = false
	secret := cfg.Web.JWTSecret
	user := cfg.Web.Username
	cfg.Unlock()
	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(dir, "c.crt"), filepath.Join(dir, "c.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert)
	defer mgr.Shutdown()
	ts := NewTunnelServer(cfg, mgr, logger, cert)
	defer ts.Shutdown()
	if err := ts.FaultHub().SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := ts.FaultHub().Ingest(sampleAgentSnapshot("ag_history_api1", "line-a", now-60_000), now-60_000); err != nil {
		t.Fatal(err)
	}
	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "v2.0.8-test")
	handler := panel.BuildHTTPServer().Handler
	do := func(method, target, token, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, target, bytes.NewBufferString(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	// All new endpoints require an admin session.
	for _, tc := range []struct{ method, target, body string }{
		{http.MethodGet, "/api/faults/history", ""},
		{http.MethodGet, "/api/faults/history/stats", ""},
		{http.MethodGet, "/api/faults/history.csv", ""},
		{http.MethodPost, "/api/faults/manual", `{}`},
	} {
		if rec := do(tc.method, tc.target, "", tc.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauth status=%d", tc.method, tc.target, rec.Code)
		}
	}
	token := atcrypto.SignSession(secret, user, time.Hour)
	// History list via HTTP with filters.
	rec := do(http.MethodGet, "/api/faults/history?days=30&status=open&view=events&page=1&page_size=10", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("history status=%d body=%s", rec.Code, rec.Body.String())
	}
	var histResp struct {
		OK      bool               `json:"ok"`
		History FaultHistoryResult `json:"history"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &histResp); err != nil || !histResp.OK || histResp.History.Total < 2 || len(histResp.History.Events) == 0 {
		t.Fatalf("history response unexpected: err=%v resp=%+v", err, histResp)
	}
	eventID := histResp.History.Events[0].ID
	if rec := do(http.MethodGet, "/api/faults/history?status=bogus", token, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status filter code=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/faults/history?view=miners&days=30", token, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"miners"`) {
		t.Fatalf("miners view failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	// Stats.
	rec = do(http.MethodGet, "/api/faults/history/stats?days=7", token, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("stats status=%d body=%s", rec.Code, rec.Body.String())
	}
	var statsResp struct {
		OK    bool              `json:"ok"`
		Stats FaultHistoryStats `json:"stats"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &statsResp); err != nil || !statsResp.OK || statsResp.Stats.SchemaVersion == "" || statsResp.Stats.TotalEvents < 2 {
		t.Fatalf("stats response unexpected: %v %+v", err, statsResp)
	}
	// Manual POST validation and success.
	for _, tc := range []struct {
		name, body string
		code       int
	}{
		{"unknown field", `{"mode":"standalone","miner_ip":"192.0.2.50","actual_category":"power","disposition":"fixed","extra":"x"}`, http.StatusBadRequest},
		{"invalid json", `{broken`, http.StatusBadRequest},
		{"missing event", `{"mode":"history","event_id":"fe_missing","miner_ip":"192.0.2.10","actual_category":"power","disposition":"fixed"}`, http.StatusNotFound},
		{"invalid category", `{"mode":"standalone","miner_ip":"192.0.2.50","actual_category":"wallet","disposition":"fixed"}`, http.StatusBadRequest},
	} {
		if rec := do(http.MethodPost, "/api/faults/manual", token, tc.body); rec.Code != tc.code {
			t.Errorf("manual %s code=%d want %d body=%s", tc.name, rec.Code, tc.code, rec.Body.String())
		}
	}
	validManual := `{"mode":"current","event_id":"` + eventID + `","miner_ip":"192.0.2.10","actual_category":"cooling","component":"冷排","symptom_note":"清洗后恢复","disposition":"fixed"}`
	rec = do(http.MethodPost, "/api/faults/manual", token, validManual)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var manualResp struct {
		OK     bool               `json:"ok"`
		Record fault.ManualRecord `json:"record"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &manualResp); err != nil || !manualResp.OK || manualResp.Record.ID == "" || manualResp.Record.Operator != user {
		t.Fatalf("manual response unexpected: %v %+v", err, manualResp)
	}
	if rec := do(http.MethodGet, "/api/faults/manual", token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET manual should be 404, got %d", rec.Code)
	}
	// CSV export.
	rec = do(http.MethodGet, "/api/faults/history.csv?days=30", token, "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "aerotunnel-fault-history-") ||
		!strings.HasPrefix(rec.Body.String(), "\xEF\xBB\xBF") || !strings.Contains(rec.Body.String(), "冷排") {
		t.Fatalf("csv export unexpected: code=%d headers=%v bodyPrefix=%q", rec.Code, rec.Header(), rec.Body.String()[:minInt(len(rec.Body.String()), 120)])
	}
	// Existing read-only APIs stay compatible.
	if rec := do(http.MethodGet, "/api/faults", token, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"overview"`) {
		t.Fatalf("legacy overview broken: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodGet, "/api/faults/detail?agent_id=ag_history_api1&ip=192.0.2.10", token, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"detail"`) {
		t.Fatalf("legacy detail broken: %d %s", rec.Code, rec.Body.String())
	}
	// Server page embeds the new fault control asset and route serves it.
	if rec := do(http.MethodGet, "/assets/server_fault_control.js", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "AeroFaultControl") {
		t.Fatalf("fault control asset not served: code=%d", rec.Code)
	}
}

func TestFaultHistoryMaintenanceClosesStaleAndRotates(t *testing.T) {
	dir := t.TempDir()
	hub := NewFaultHub()
	if err := hub.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	hub.SetHistoryPolicy(7, 100)
	now := time.Now().UnixMilli()
	if _, err := hub.Ingest(sampleAgentSnapshot("ag_maint_000001", "line-m", now), now); err != nil {
		t.Fatal(err)
	}
	if got := hub.QueryHistory(FaultHistoryFilter{ToTs: now + 1}, now+1); got.Total != 2 || got.Summary.Open != 2 {
		t.Fatalf("initial open events=%+v", got.Summary)
	}
	// Fresh agent: maintenance must not close active episodes.
	if err := hub.Maintain(now + 1000); err != nil {
		t.Fatalf("maintain fresh: %v", err)
	}
	if got := hub.QueryHistory(FaultHistoryFilter{ToTs: now + 1000}, now+1000); got.Summary.Open != 2 || got.Summary.Recovered != 0 {
		t.Fatalf("fresh agent open events changed by maintain: %+v", got.Summary)
	}
	// After the agent becomes stale, maintenance closes open events and appends
	// the recovery records so history does not stay open forever.
	staleAt := now + FaultAgentStaleAfterMs + 2000
	if err := hub.Maintain(staleAt); err != nil {
		t.Fatalf("maintain stale: %v", err)
	}
	closed := hub.QueryHistory(FaultHistoryFilter{ToTs: staleAt}, staleAt)
	if closed.Summary.Open != 0 || closed.Summary.Recovered != 2 || closed.Total != 2 {
		t.Fatalf("stale open events not closed: %+v", closed.Summary)
	}
	for _, ev := range closed.Events {
		if ev.Status != fault.EventStatusRecovered || ev.RecoveredAtTs != staleAt || ev.DurationMs != ev.RecoveredAtTs-ev.OpenedAtTs {
			t.Fatalf("maintenance closed event fields wrong: %+v", ev.Event)
		}
	}
	reloaded := NewFaultHub()
	if err := reloaded.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	if got := reloaded.QueryHistory(FaultHistoryFilter{ToTs: staleAt}, staleAt); got.Summary.Recovered != 2 || got.Summary.Open != 0 {
		t.Fatalf("reloaded maintenance state wrong: %+v", got.Summary)
	}

	// Retention rotation happens during maintenance even without new ingests:
	// an old episode (opened 10 days ago) on a still-fresh agent is trimmed.
	dir2 := t.TempDir()
	hub2 := NewFaultHub()
	if err := hub2.SetStorePath(filepath.Join(dir2, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	hub2.SetHistoryPolicy(7, 100)
	oldObserved := now - 10*24*60*60*1000
	oldSnap := healthySnapshot("ag_maint_000002", "line-m", now)
	oldSnap.Miners = oldSnap.Miners[:1]
	oldSnap.Miners[0].Report = fault.Report{
		SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: oldObserved, AnalyzedAtTs: oldObserved,
		Findings: []fault.Finding{{
			RuleID: "rule.old", Code: "old_code", Category: fault.CategoryCooling, Severity: fault.SeverityWarn,
			Confidence: fault.ConfidenceReported, Title: "old", ObservedAtTs: oldObserved,
		}},
	}
	if _, err := hub2.Ingest(oldSnap, now); err != nil {
		t.Fatal(err)
	}
	maintainAt := now + 1000
	if err := hub2.Maintain(maintainAt); err != nil {
		t.Fatalf("maintain rotate: %v", err)
	}
	if got := hub2.QueryHistory(FaultHistoryFilter{ToTs: maintainAt}, maintainAt); got.Total != 0 {
		t.Fatalf("expired history not rotated by maintenance: total=%d", got.Total)
	}
	raw, err := os.ReadFile(filepath.Join(dir2, "fault-history.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(bytes.TrimSpace(raw)) != 0 {
		t.Fatalf("rotated history file should be empty, got %d bytes", len(bytes.TrimSpace(raw)))
	}
}

func TestFaultManualUpdateAuditAndPersistence(t *testing.T) {
	dir := t.TempDir()
	hub := NewFaultHub()
	if err := hub.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := hub.Ingest(sampleAgentSnapshot("ag_manual_edit1", "line-a", now-60000), now-60000); err != nil {
		t.Fatal(err)
	}
	openRes := hub.QueryHistory(FaultHistoryFilter{Days: 30, Status: "open"}, now)
	if len(openRes.Events) == 0 {
		t.Fatal("no open events to bind manual")
	}
	ev := openRes.Events[0]
	rec, err := hub.AddManual(fault.ManualRecord{
		Mode: fault.ManualModeCurrent, EventID: ev.ID, MinerIP: "192.0.2.10",
		ActualCategory: fault.CategoryCooling, Component: "冷排", SymptomNote: "首次清洗", Disposition: fault.DispositionObserving,
	}, now, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Revision != 1 || rec.Operator != "admin" || rec.UpdatedBy != "" {
		t.Fatalf("new manual record metadata wrong: %+v", rec)
	}
	// Partial edit + append note by another operator.
	disp := fault.DispositionFixed
	comp := "冷排 + 滤网"
	editAt := now + 1000
	updated, err := hub.UpdateManual(FaultManualUpdate{
		ID: rec.ID, Disposition: &disp, Component: &comp, AppendNote: "次日回访温差稳定", Operator: "运维-张工",
	}, editAt, "admin")
	if err != nil {
		t.Fatalf("update manual: %v", err)
	}
	if updated.Revision != 2 || updated.UpdatedBy != "运维-张工" || updated.Operator != "admin" || updated.Disposition != fault.DispositionFixed ||
		updated.Component != "冷排 + 滤网" || updated.SymptomNote != "首次清洗\n次日回访温差稳定" || updated.UpdatedAtTs != editAt {
		t.Fatalf("updated manual record wrong: %+v", updated)
	}
	// No-op update must not create a new revision or audit entry.
	sameComp := "冷排 + 滤网"
	noop, err := hub.UpdateManual(FaultManualUpdate{ID: rec.ID, Component: &sameComp, Operator: "other"}, editAt+1, "admin")
	if err != nil || noop.Revision != 2 || noop.UpdatedBy != "运维-张工" {
		t.Fatalf("noop update changed record: %+v err=%v", noop, err)
	}
	// Replace note wholly; editor falls back to session operator.
	replacedNote := "复访：已更换滤网并排气"
	updated2, err := hub.UpdateManual(FaultManualUpdate{ID: rec.ID, SymptomNote: &replacedNote}, editAt+2000, "admin")
	if err != nil || updated2.Revision != 3 || updated2.SymptomNote != replacedNote || updated2.UpdatedBy != "admin" {
		t.Fatalf("second update wrong: %+v err=%v", updated2, err)
	}
	audit, err := hub.ManualAudit(rec.ID)
	if err != nil || len(audit) != 2 {
		t.Fatalf("audit len=%d err=%v", len(audit), err)
	}
	if audit[0].ManualID != rec.ID || audit[0].Editor != "运维-张工" || audit[0].Before.Revision != 1 || audit[0].After.Revision != 2 ||
		audit[0].Before.SymptomNote != "首次清洗" || audit[0].After.SymptomNote != "首次清洗\n次日回访温差稳定" {
		t.Fatalf("first audit entry wrong: %+v", audit[0])
	}
	if audit[1].Before.Revision != 2 || audit[1].After.Revision != 3 || audit[1].Editor != "admin" {
		t.Fatalf("second audit entry wrong: %+v", audit[1])
	}
	// Validation errors.
	badCat := "bogus"
	badDisp := "bogus"
	tooLong := strings.Repeat("长", faultManualMaxNoteRunes+10)
	cases := []struct {
		name string
		in   FaultManualUpdate
		err  error
	}{
		{"missing id", FaultManualUpdate{}, ErrFaultManualInvalid},
		{"unknown id", FaultManualUpdate{ID: "fm_missing"}, ErrFaultManualNotFound},
		{"bad category", FaultManualUpdate{ID: rec.ID, ActualCategory: &badCat}, ErrFaultManualInvalid},
		{"bad disposition", FaultManualUpdate{ID: rec.ID, Disposition: &badDisp}, ErrFaultManualInvalid},
		{"append too long", FaultManualUpdate{ID: rec.ID, AppendNote: tooLong}, ErrFaultManualInvalid},
	}
	for _, tc := range cases {
		if _, err := hub.UpdateManual(tc.in, editAt+3000, "admin"); !errors.Is(err, tc.err) {
			t.Errorf("%s err=%v want %v", tc.name, err, tc.err)
		}
	}
	if _, err := hub.ManualAudit("fm_missing"); !errors.Is(err, ErrFaultManualNotFound) {
		t.Fatalf("audit missing err=%v", err)
	}
	// Reload from NDJSON preserves latest manual, revision, audit entries and
	// event linkage; raw file must contain the immutable manual_edit records.
	reloaded := NewFaultHub()
	if err := reloaded.SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatalf("reload: %v", err)
	}
	q := reloaded.QueryHistory(FaultHistoryFilter{Days: 30, Q: "复访"}, now+5000)
	var found *FaultEventView
	for i := range q.Events {
		for _, m := range q.Events[i].Manuals {
			if m.ID == rec.ID {
				found = &q.Events[i]
			}
		}
	}
	if found == nil || found.ManualCount != 1 {
		t.Fatalf("reloaded manual link missing: %+v", q.Events)
	}
	if m := found.Manuals[0]; m.Revision != 3 || m.SymptomNote != replacedNote || m.UpdatedBy != "admin" || m.Operator != "admin" {
		t.Fatalf("reloaded manual fields wrong: %+v", m)
	}
	reAudit, err := reloaded.ManualAudit(rec.ID)
	if err != nil || len(reAudit) != 2 {
		t.Fatalf("reloaded audit len=%d err=%v", len(reAudit), err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "fault-history.ndjson"))
	if !strings.Contains(string(raw), `"kind":"manual_edit"`) || !strings.Contains(string(raw), fault.ManualEditSchemaVersion) {
		t.Fatalf("history NDJSON missing audit records: %s", raw)
	}
}

func TestFaultManualUpdateAndAuditPanelAPI(t *testing.T) {
	dir := t.TempDir()
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Tunnel.Enabled = false
	secret := cfg.Web.JWTSecret
	user := cfg.Web.Username
	cfg.Unlock()
	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(dir, "c.crt"), filepath.Join(dir, "c.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert)
	defer mgr.Shutdown()
	ts := NewTunnelServer(cfg, mgr, logger, cert)
	defer ts.Shutdown()
	if err := ts.FaultHub().SetStorePath(filepath.Join(dir, "fault-hub.json")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := ts.FaultHub().Ingest(sampleAgentSnapshot("ag_manual_api001", "line-a", now-60000), now-60000); err != nil {
		t.Fatal(err)
	}
	h := ts.FaultHub()
	ev := h.QueryHistory(FaultHistoryFilter{Days: 30, Status: "open"}, now).Events[0]
	rec, err := h.AddManual(fault.ManualRecord{
		Mode: fault.ManualModeCurrent, EventID: ev.ID, MinerIP: ev.MinerIP,
		ActualCategory: fault.CategoryCooling, Component: "冷排", SymptomNote: "initial note", Disposition: fault.DispositionObserving,
	}, now, user)
	if err != nil {
		t.Fatal(err)
	}
	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "v2.0.8-test")
	handler := panel.BuildHTTPServer().Handler
	do := func(method, target, token, body string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != "" {
			r = httptest.NewRequest(method, target, bytes.NewBufferString(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, target, nil)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	// Auth required for both new endpoints.
	if rec := do(http.MethodPost, "/api/faults/manual/update", "", `{"id":"x"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth update status=%d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/faults/manual/audit?id="+rec.ID, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth audit status=%d", rec.Code)
	}
	token := atcrypto.SignSession(secret, user, time.Hour)
	// Unknown field / invalid JSON rejected.
	if rec := do(http.MethodPost, "/api/faults/manual/update", token, `{"id":"`+rec.ID+`","unknown":1}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Not found -> 404; missing id -> 400.
	if rec := do(http.MethodPost, "/api/faults/manual/update", token, `{"id":"fm_missing","disposition":"fixed"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing update status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := do(http.MethodPost, "/api/faults/manual/update", token, `{"disposition":"fixed"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing id status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Valid update.
	body := `{"id":"` + rec.ID + `","disposition":"fixed","component":"冷排 + 滤网","append_note":"补录：回访正常"}`
	recResp := do(http.MethodPost, "/api/faults/manual/update", token, body)
	if recResp.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", recResp.Code, recResp.Body.String())
	}
	var upd struct {
		OK     bool               `json:"ok"`
		Record fault.ManualRecord `json:"record"`
	}
	if err := json.Unmarshal(recResp.Body.Bytes(), &upd); err != nil || !upd.OK || upd.Record.ID != rec.ID || upd.Record.Revision != 2 ||
		upd.Record.Disposition != fault.DispositionFixed || upd.Record.UpdatedBy != user || !strings.Contains(upd.Record.SymptomNote, "补录：回访正常") {
		t.Fatalf("update response wrong: err=%v resp=%+v body=%s", err, upd, recResp.Body.String())
	}
	// Audit endpoint.
	auditResp := do(http.MethodGet, "/api/faults/manual/audit?id="+rec.ID, token, "")
	if auditResp.Code != http.StatusOK || !strings.Contains(auditResp.Body.String(), `"manual_id"`) || !strings.Contains(auditResp.Body.String(), `"before"`) {
		t.Fatalf("audit response wrong: code=%d body=%s", auditResp.Code, auditResp.Body.String())
	}
	var audit struct {
		OK    bool               `json:"ok"`
		Edits []fault.ManualEdit `json:"edits"`
	}
	if err := json.Unmarshal(auditResp.Body.Bytes(), &audit); err != nil || !audit.OK || len(audit.Edits) != 1 || audit.Edits[0].After.Revision != 2 {
		t.Fatalf("audit payload wrong: %+v err=%v", audit, err)
	}
	if rec := do(http.MethodGet, "/api/faults/manual/audit", token, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("audit missing id status=%d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/faults/manual/audit?id=fm_missing", token, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("audit unknown id status=%d", rec.Code)
	}
	if rec := do(http.MethodGet, "/api/faults/manual/audit?id="+rec.ID, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("audit unauth status=%d", rec.Code)
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
