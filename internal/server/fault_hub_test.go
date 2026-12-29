package server

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fault"
	"aerotunnel/internal/proxy"
)

func sampleAgentSnapshot(agentID, site string, now int64) fault.AgentSnapshot {
	title := "设备报告芯片读取异常<br><script>alert(1)</script>" + strings.Repeat("超长", 300) + "\n\x00"
	rep := fault.Report{
		SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog",
		ObservedAtTs: now, AnalyzedAtTs: now,
		Note:  "只读线索，不代表确诊",
		Facts: []fault.Fact{{Label: "模式", Value: "normal"}, {Label: "算力", Value: "0 GH/s"}},
		Findings: []fault.Finding{{
			RuleID: "vendor.whatsminer.541", Code: "whatsminer_board_chip_id_541", Category: fault.CategoryHashboard,
			Severity: fault.SeverityError, Confidence: fault.ConfidenceReported, ObservedAtTs: now, RawCode: "541",
			Title: title, Summary: "Slot0 读 chip ID 失败，可能是芯片/板卡或供电/散热问题。",
			PossibleCauses: []string{"芯片或算力板通信异常", "散热/供电异常导致芯片工作不稳定"},
			Checks:         []string{"查看同排/同板日志与温度，核对供电", "不要直接带电插拔"},
			Evidence:       []fault.EvidenceItem{{Field: "get_error_code", Value: "541", Source: "WhatsMiner 4028"}},
			Source:         "WhatsMiner 4028", Stale: false,
		}, {
			RuleID: "cooling.blockage_suspected", Code: "cooling_blockage_suspected", Category: fault.CategoryCooling,
			Severity: fault.SeverityWarn, Confidence: fault.ConfidenceLikely, ObservedAtTs: now, Title: "疑似散热/水冷通道受阻",
			Summary: "进出水温差偏高，需结合流量和现场检查。", Source: "遥测",
		}},
	}
	rep.Primary = &fault.Brief{Code: rep.Findings[0].Code, RuleID: rep.Findings[0].RuleID, Category: rep.Findings[0].Category, Severity: rep.Findings[0].Severity, Confidence: rep.Findings[0].Confidence, Title: rep.Findings[0].Title}
	healthy := fault.Report{SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: now, AnalyzedAtTs: now, Note: "未发现已知异常"}
	stale := fault.Report{
		SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: now - 100000, AnalyzedAtTs: now, Stale: true, Note: "设备离线，旧证据已过期",
		Findings: []fault.Finding{{RuleID: "connectivity.offline_unreachable", Code: "offline_unreachable", Category: fault.CategoryConnectivity, Severity: fault.SeverityError, Confidence: fault.ConfidenceReported, ObservedAtTs: now, Title: "矿机离线", Summary: "采集不可达", Stale: true}},
	}
	stale.Primary = &fault.Brief{Code: "offline_unreachable", RuleID: "connectivity.offline_unreachable", Category: fault.CategoryConnectivity, Severity: fault.SeverityError, Confidence: fault.ConfidenceReported, Title: "矿机离线", Stale: true}
	return fault.AgentSnapshot{
		SchemaVersion: fault.AgentSnapshotSchemaVersion, AgentID: agentID, SiteID: site, AgentVersion: "1.6.16-test",
		GeneratedAtTs: now, Sequence: 1,
		Miners: []fault.AgentMiner{
			{IP: "192.0.2.10", MAC: "02:00:00:00:00:10", Brand: "whatsminer", Model: "M63", Firmware: "fixture", Status: "online", LastSuccessTs: now, UpdatedAtTs: now, Report: rep},
			{IP: "192.0.2.11", Brand: "whatsminer", Model: "M63", Status: "online", LastSuccessTs: now, UpdatedAtTs: now, Report: healthy},
		},
		Outcomes: []fault.Outcome{{
			SchemaVersion: fault.OutcomeSchemaVersion, CatalogVersion: "test-catalog", MinerIP: "192.0.2.10", MinerBrand: "whatsminer", MinerModel: "M63",
			PrimaryCode: "whatsminer_board_chip_id_541", PrimaryRuleID: "vendor.whatsminer.541", PrimaryCategory: fault.CategoryHashboard,
			ActualCategory: fault.CategoryCooling, RecordedAtTs: now - 500,
		}},
	}
}

func TestFaultHubIgnoresSyntheticMockMiners(t *testing.T) {
	hub := NewFaultHub()
	now := int64(1798520000000)
	syn := sampleAgentSnapshot("ag_synthetic_mock", "", now)
	syn.Miners = []fault.AgentMiner{{
		IP: "127.0.0.1", Brand: "avalon", Model: "AvalonMiner Synthetic Mock", Status: "online",
		LastSuccessTs: now, UpdatedAtTs: now, Report: syn.Miners[0].Report,
	}}
	ack, err := hub.Ingest(syn, now)
	if err != nil || !ack.OK || ack.Miners != 0 {
		t.Fatalf("synthetic snapshot must be acknowledged but not stored: ack=%+v err=%v", ack, err)
	}
	ov := hub.Overview(now)
	if ov.Summary.Agents != 0 || ov.Summary.Miners != 0 || len(ov.Miners) != 0 {
		t.Fatalf("synthetic mock leaked into fault hub: %+v", ov.Summary)
	}

	// Mixed real + synthetic snapshot keeps only real miners and drops
	// outcomes/entries for the synthetic loopback fixture.
	mixed := sampleAgentSnapshot("ag_mixed_real", "site_real", now)
	mixed.Miners = append(mixed.Miners, syn.Miners[0])
	if _, err := hub.Ingest(mixed, now); err != nil {
		t.Fatalf("mixed ingest: %v", err)
	}
	ov = hub.Overview(now)
	if ov.Summary.Agents != 1 || ov.Summary.Miners != 2 {
		t.Fatalf("unexpected mixed summary: %+v", ov.Summary)
	}
	for _, m := range ov.Miners {
		if m.IP == "127.0.0.1" || m.Model == "AvalonMiner Synthetic Mock" {
			t.Fatalf("synthetic miner stored in mixed snapshot: %+v", m)
		}
	}
}

func TestFaultHubIngestAggregationPersistenceAndPrivacy(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "fault-hub.json")
	h := NewFaultHub()
	if err := h.SetStorePath(storePath); err != nil {
		t.Fatalf("set store: %v", err)
	}
	now := int64(1798082000000)
	a := sampleAgentSnapshot("ag_0123456789ab", "line-a", now)
	ack, err := h.Ingest(a, now)
	if err != nil || !ack.OK || ack.Miners != 2 || ack.OutcomesAdded != 1 || ack.ReceivedAtTs != now {
		t.Fatalf("ingest A ack=%+v err=%v", ack, err)
	}
	// Resending unchanged outcome history must be idempotent.
	ack, err = h.Ingest(a, now+100)
	if err != nil || !ack.OK || ack.OutcomesAdded != 0 {
		t.Fatalf("repeat ingest should not duplicate outcomes: ack=%+v err=%v", ack, err)
	}
	b := sampleAgentSnapshot("ag_fedcba987654", "line-b", now-2000)
	b.Miners = []fault.AgentMiner{{IP: "192.0.2.20", Brand: "antminer", Status: "offline", LastSuccessTs: now - 300000, UpdatedAtTs: now - 300000, Report: b.Miners[0].Report}}
	// b currently carries a's report; replace with a stale/offline report built independently.
	b.Miners[0].Report = fault.Report{
		SchemaVersion: fault.SchemaVersion, CatalogVersion: "test-catalog", ObservedAtTs: now - 2000, AnalyzedAtTs: now - 2000, Stale: true,
		Findings: []fault.Finding{{RuleID: "connectivity.offline_unreachable", Code: "offline_unreachable", Category: fault.CategoryConnectivity, Severity: fault.SeverityError, Confidence: fault.ConfidenceReported, Title: "矿机离线", Stale: true}},
	}
	b.Miners[0].Report.Primary = &fault.Brief{Code: "offline_unreachable", RuleID: "connectivity.offline_unreachable", Category: fault.CategoryConnectivity, Severity: fault.SeverityError, Confidence: fault.ConfidenceReported, Title: "矿机离线", Stale: true}
	b.Outcomes = nil
	b.Outcomes = append(b.Outcomes, fault.Outcome{
		SchemaVersion: fault.OutcomeSchemaVersion, CatalogVersion: "test-catalog", MinerIP: "192.0.2.20", ActualCategory: fault.CategoryPower,
		RecordedAtTs: now - 1000, PrimaryCode: "offline_unreachable",
	}, fault.Outcome{SchemaVersion: fault.OutcomeSchemaVersion, MinerIP: "192.0.2.20", ActualCategory: "not-a-category", RecordedAtTs: now})
	ack, err = h.Ingest(b, now)
	if err != nil || !ack.OK || ack.Miners != 1 || ack.OutcomesAdded != 1 {
		t.Fatalf("ingest B ack=%+v err=%v", ack, err)
	}
	ov := h.Overview(now + 1000)
	if ov.SchemaVersion != "aerotunnel-server-fault-overview-v1" || ov.Summary.Agents != 2 || ov.Summary.Miners != 3 ||
		ov.Summary.FaultMiners != 1 || ov.Summary.HealthyMiners != 1 || ov.Summary.StaleMiners != 1 || ov.Summary.ErrorMiners != 1 ||
		ov.Summary.Findings != 2 || ov.Summary.Outcomes != 2 || ov.Summary.StaleAgents != 0 {
		t.Fatalf("unexpected overview summary: %+v", ov.Summary)
	}
	if len(ov.Miners) != 3 || ov.Miners[0].IP != "192.0.2.10" || ov.Miners[0].FindingCount != 2 || ov.Miners[0].Primary == nil ||
		ov.Miners[0].Primary.Code != "whatsminer_board_chip_id_541" || ov.Miners[0].CatalogVersion != "test-catalog" {
		t.Fatalf("unexpected ordered miners: %+v", ov.Miners)
	}
	if len([]rune(ov.Miners[0].Primary.Title)) > maxStoredFaultTextRunes || strings.ContainsAny(ov.Miners[0].Primary.Title, "\n\x00") {
		t.Fatalf("title not sanitized/clipped: %q", ov.Miners[0].Primary.Title)
	}
	// Healthy then stale; stale must not count as an active error.
	if ov.Miners[1].IP != "192.0.2.11" || ov.Miners[1].FindingCount != 0 || !ov.Miners[2].Stale || ov.Miners[2].IP != "192.0.2.20" {
		t.Fatalf("unexpected healthy/stale ordering: %+v", ov.Miners)
	}
	if ov.Agents[0].AgentID != "ag_0123456789ab" || ov.Agents[0].Stale || ov.Agents[1].Stale {
		// Recent delivery keeps both agents live even if one miner report is stale.
		t.Fatalf("recently received agents must not be marked stale: %+v", ov.Agents)
	}
	if len(ov.Outcomes) != 2 || ov.Outcomes[0].ActualCategory != fault.CategoryCooling || ov.Outcomes[0].MinerIP != "192.0.2.10" {
		t.Fatalf("unexpected outcomes: %+v", ov.Outcomes)
	}
	detail, ok := h.Detail("ag_0123456789ab", "192.0.2.10", now+1000)
	if !ok || len(detail.Report.Findings) != 2 || detail.Miner.FindingCount != 2 || len(detail.Report.Facts) != 2 || detail.Report.Note == "" {
		t.Fatalf("unexpected detail: ok=%v detail=%+v", ok, detail)
	}
	if _, ok := h.Detail("ag_0123456789ab", "192.0.2.99", now); ok {
		t.Fatal("unknown IP detail must not exist")
	}
	if _, ok := h.Detail("ag_unknown", "192.0.2.10", now); ok {
		t.Fatal("unknown agent detail must not exist")
	}
	// Two minutes without a fresh snapshot: the receiving agent becomes stale
	// along with its miners; active severity counts disappear from the summary.
	later := now + FaultAgentStaleAfterMs + 1000
	old := h.Overview(later)
	if old.Summary.StaleAgents != 2 || old.Summary.StaleMiners != 3 || old.Summary.FaultMiners != 0 || old.Summary.Findings != 0 {
		t.Fatalf("stale agent projection wrong: %+v", old.Summary)
	}
	if old.Miners[0].Primary == nil || !old.Miners[0].Primary.Stale || !old.Miners[0].Stale {
		t.Fatalf("stale view must carry stale marker: %+v", old.Miners[0])
	}

	raw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	for _, forbidden := range []string{"secretWallet", "pool.example", "fixturePass", `"password"`, `"wallet"`, `"logs"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("hub store leaked %q: %s", forbidden, raw)
		}
	}
	reloaded := NewFaultHub()
	if err := reloaded.SetStorePath(storePath); err != nil {
		t.Fatalf("reload store: %v", err)
	}
	again := reloaded.Overview(now + 1000)
	if again.Summary.Agents != 2 || again.Summary.Outcomes != 2 || again.Summary.Findings != 2 {
		t.Fatalf("reloaded overview differs: %+v", again.Summary)
	}
	ack, err = reloaded.Ingest(a, now+100)
	if err != nil || ack.OutcomesAdded != 0 {
		t.Fatalf("outcome dedupe after reload failed: ack=%+v err=%v", ack, err)
	}
}

func TestFaultHubRejectsInvalidAndUnknownJSONFieldsAreNotStored(t *testing.T) {
	h := NewFaultHub()
	now := int64(1798082000000)
	base := sampleAgentSnapshot("ag_0123456789ab", "line-a", now)
	check := func(name string, mutate func(*fault.AgentSnapshot)) {
		t.Helper()
		s := base
		s.Miners = append([]fault.AgentMiner(nil), base.Miners...)
		mutate(&s)
		if _, err := h.Ingest(s, now); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
	check("schema", func(s *fault.AgentSnapshot) { s.SchemaVersion = "v0" })
	check("agent empty", func(s *fault.AgentSnapshot) { s.AgentID = "" })
	check("agent injection", func(s *fault.AgentSnapshot) { s.AgentID = "ag_<script>" })
	check("bad ip", func(s *fault.AgentSnapshot) { s.Miners[0].IP = "not-an-ip" })
	check("duplicate ip", func(s *fault.AgentSnapshot) { s.Miners[1].IP = s.Miners[0].IP })
	check("too many", func(s *fault.AgentSnapshot) {
		s.Miners = make([]fault.AgentMiner, fault.MaxAgentMiners+1)
	})
	check("report schema", func(s *fault.AgentSnapshot) { s.Miners[0].Report.SchemaVersion = "old" })
	check("too many outcomes", func(s *fault.AgentSnapshot) {
		s.Outcomes = make([]fault.Outcome, 501)
	})

	// Raw stream with unknown top-level secret field must ignore it and never
	// persist the raw request.
	var raw bytes.Buffer
	_ = json.NewEncoder(&raw).Encode(map[string]any{
		"schema_version": fault.AgentSnapshotSchemaVersion, "agent_id": "ag_0123456789ab", "generated_at_ts": now,
		"password": "must-not-be-stored", "token": "must-not-be-stored",
		"miners": []any{map[string]any{"ip": "192.0.2.30", "status": "online", "report": map[string]any{"schema_version": fault.SchemaVersion, "catalog_version": "x", "facts": []any{}, "findings": []any{}}}},
	})
	path := filepath.Join(t.TempDir(), "hub.json")
	if err := h.SetStorePath(path); err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	done := make(chan struct{})
	go func() { h.HandleStream(serverConn); close(done) }()
	_ = clientConn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = clientConn.Write(raw.Bytes())
	var ack fault.AgentAck
	if err := json.NewDecoder(clientConn).Decode(&ack); err != nil || !ack.OK || ack.Miners != 1 {
		t.Fatalf("stream ack=%+v err=%v", ack, err)
	}
	_ = clientConn.Close()
	<-done
	persisted, _ := os.ReadFile(path)
	for _, secret := range []string{"must-not-be-stored", `"password"`, `"token"`} {
		if strings.Contains(string(persisted), secret) {
			t.Fatalf("raw unknown field leaked: %q in %s", secret, persisted)
		}
	}
	if ov := h.Overview(now); ov.Summary.Miners != 1 || ov.Miners[0].IP != "192.0.2.30" {
		t.Fatalf("stream ingest not visible: %+v", ov)
	}

	// Malformed stream returns ok=false instead of panicking/closing silently.
	serverConn, clientConn = net.Pipe()
	done = make(chan struct{})
	go func() { h.HandleStream(serverConn); close(done) }()
	_ = clientConn.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = clientConn.Write([]byte("{broken\n"))
	ack = fault.AgentAck{OK: true}
	if err := json.NewDecoder(clientConn).Decode(&ack); err != nil || ack.OK {
		t.Fatalf("malformed stream ack=%+v err=%v", ack, err)
	}
	_ = clientConn.Close()
	<-done
}

func TestFaultHubPanelAPIAuthValidationAndDetail(t *testing.T) {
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
	now := time.Now().UnixMilli()
	if _, err := ts.FaultHub().Ingest(sampleAgentSnapshot("ag_0123456789ab", "line-a", now), now); err != nil {
		t.Fatal(err)
	}
	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "test")
	handler := panel.BuildHTTPServer().Handler
	req := func(target, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	if rec := req("/api/faults", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated faults status=%d body=%s", rec.Code, rec.Body.String())
	}
	token := atcrypto.SignSession(secret, user, time.Hour)
	rec := req("/api/faults", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ovResp struct {
		OK       bool             `json:"ok"`
		Overview FaultHubOverview `json:"overview"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ovResp); err != nil || !ovResp.OK || ovResp.Overview.Summary.Miners != 2 || ovResp.Overview.Summary.Outcomes != 1 {
		t.Fatalf("overview response unexpected: err=%v resp=%+v raw=%s", err, ovResp, rec.Body.String())
	}
	if rec := req("/api/faults/detail?agent_id=ag_0123456789ab&ip=192.0.2.10", token); rec.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", rec.Code, rec.Body.String())
	} else {
		var dResp struct {
			OK     bool           `json:"ok"`
			Detail FaultHubDetail `json:"detail"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &dResp); err != nil || !dResp.OK || len(dResp.Detail.Report.Findings) != 2 || dResp.Detail.Miner.Primary == nil {
			t.Fatalf("detail unexpected: err=%v resp=%+v", err, dResp)
		}
	}
	for _, tc := range []struct {
		target string
		code   int
	}{
		{"/api/faults/detail", http.StatusBadRequest},
		{"/api/faults/detail?agent_id=ag_0123456789ab", http.StatusBadRequest},
		{"/api/faults/detail?agent_id=missing&ip=192.0.2.10", http.StatusNotFound},
		{"/api/faults/detail?agent_id=ag_0123456789ab&ip=192.0.2.99", http.StatusNotFound},
		{"/api/faults/detail?agent_id=ag_0123456789ab&ip=192.0.2.10", http.StatusNotFound},
	} {
		method := http.MethodGet
		if tc.code == http.StatusNotFound && strings.Contains(tc.target, "192.0.2.10") {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, tc.target, nil)
		if method == http.MethodGet {
			r.Header.Set("Authorization", "Bearer "+token)
		} else {
			// Invalid method is checked by the route switch after authentication in some builds;
			// keep a valid token only for this explicit method probe.
			r.Header.Set("Authorization", "Bearer "+token)
		}
		r2 := httptest.NewRecorder()
		handler.ServeHTTP(r2, r)
		if r2.Code != tc.code {
			t.Errorf("%s %s status=%d want %d body=%s", method, tc.target, r2.Code, tc.code, r2.Body.String())
		}
	}
}
