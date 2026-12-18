package proxy

import (
	"fmt"
	"testing"
	"time"
)

func TestManagerOverviewStatsAndQuerySessions(t *testing.T) {
	m := &Manager{
		sessions: make(map[string]*activeSession, 120),
	}
	base := time.Now().Add(-10 * time.Minute)
	for i := 0; i < 100; i++ {
		obs := NewStratumObserver()
		obs.ObserveUpstream([]byte(fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":["sub.rig-%03d","x"]}`+"\n", i)))
		ruleID := "rule-a"
		ruleName := "BTC主池"
		if i%2 == 1 {
			ruleID = "rule-b"
			ruleName = "LTC副池"
		}
		s := &activeSession{
			id:          fmt.Sprintf("s-%03d", i),
			ruleID:      ruleID,
			ruleName:    ruleName,
			listenPort:  15888,
			clientAddr:  fmt.Sprintf("192.168.1.%d:50000", (i%200)+1),
			upstream:    "btc.f2pool.com:1314",
			connectedAt: base.Add(time.Duration(i) * time.Second),
			observer:    obs,
		}
		s.feeSharesSub.Store(2)
		s.feeSharesAcc.Store(2)
		m.sessions[s.id] = s
	}
	// Compatible fee session must be excluded from both OverviewStats and QuerySessions.
	m.sessions["compat-fee"] = &activeSession{
		id:          "compat-fee",
		ruleID:      "rule-a",
		isCompatFee: true,
		connectedAt: base,
	}

	ov := m.OverviewStats()
	if ov.ActiveCustomers != 100 {
		t.Fatalf("ActiveCustomers = %d, want 100", ov.ActiveCustomers)
	}
	if ov.FeeSharesSub != 200 || ov.FeeSharesAcc != 200 {
		t.Fatalf("FeeShares = (%d, %d), want (200, 200)", ov.FeeSharesSub, ov.FeeSharesAcc)
	}

	// Filter by RuleID + pagination
	p1 := m.QuerySessions(SessionQuery{RuleID: "rule-a", Page: 1, PageSize: 20})
	if p1.Total != 50 || len(p1.Sessions) != 20 || !p1.HasMore {
		t.Fatalf("unexpected page 1: total=%d len=%d hasMore=%v", p1.Total, len(p1.Sessions), p1.HasMore)
	}
	// Newest first: i=98 should appear before i=96
	if p1.Sessions[0].ID != "s-098" || p1.Sessions[1].ID != "s-096" {
		t.Fatalf("expected newest first, got %s, %s", p1.Sessions[0].ID, p1.Sessions[1].ID)
	}

	p3 := m.QuerySessions(SessionQuery{RuleID: "rule-a", Page: 3, PageSize: 20})
	if p3.Total != 50 || len(p3.Sessions) != 10 || p3.HasMore {
		t.Fatalf("unexpected page 3: total=%d len=%d hasMore=%v", p3.Total, len(p3.Sessions), p3.HasMore)
	}

	// Search query by worker name
	qRes := m.QuerySessions(SessionQuery{Query: "rig-042", Page: 1, PageSize: 10})
	if qRes.Total != 1 || len(qRes.Sessions) != 1 || qRes.Sessions[0].Worker != "sub.rig-042" {
		t.Fatalf("unexpected search result: %+v", qRes)
	}

	// Out-of-range page returns empty slice (not nil)
	empty := m.QuerySessions(SessionQuery{Page: 99, PageSize: 50})
	if empty.Sessions == nil || len(empty.Sessions) != 0 || empty.HasMore {
		t.Fatalf("expected empty non-nil slice, got %+v", empty)
	}
}

func BenchmarkOverviewStats5000(b *testing.B) {
	m := &Manager{sessions: make(map[string]*activeSession, 5000)}
	base := time.Now().Add(-1 * time.Hour)
	for i := 0; i < 5000; i++ {
		obs := NewStratumObserver()
		obs.ObserveUpstream([]byte(fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":["sub.rig-%04d","x"]}`+"\n", i)))
		s := &activeSession{
			id:          fmt.Sprintf("s-%04d", i),
			ruleID:      "rule-1",
			ruleName:    "BTC",
			listenPort:  15888,
			clientAddr:  fmt.Sprintf("10.0.%d.%d:40000", i/250, (i%250)+1),
			upstream:    "btc.f2pool.com:1314",
			connectedAt: base.Add(time.Duration(i) * time.Millisecond),
			observer:    obs,
		}
		m.sessions[s.id] = s
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ov := m.OverviewStats()
		if ov.ActiveCustomers != 5000 {
			b.Fatal(ov.ActiveCustomers)
		}
	}
}
