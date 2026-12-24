package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"aerotunnel/internal/config"
	"aerotunnel/internal/fault"
	"aerotunnel/internal/proxy"
)

type capturedAlert struct {
	Title string
	Text  string
}

func newAlertCapture(t *testing.T) (*httptest.Server, <-chan capturedAlert) {
	t.Helper()
	ch := make(chan capturedAlert, 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		select {
		case ch <- capturedAlert{Title: body.Title, Text: body.Text}:
		default:
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func drainAlert(t *testing.T, ch <-chan capturedAlert) capturedAlert {
	t.Helper()
	select {
	case a := <-ch:
		return a
	default:
		t.Fatal("expected webhook notification was not sent")
		return capturedAlert{}
	}
}

func TestFaultAlertsLifecycleDedupeCooldownAndRecovery(t *testing.T) {
	hub := NewFaultHub()
	p := &PanelServer{faultHub: hub, logger: proxy.NewLogBuffer(20)}
	hook, got := newAlertCapture(t)
	ac := config.AlertConfig{Enabled: true, FaultNotify: true, WebhookURL: hook.URL, CooldownMin: 1}
	t0 := int64(1798100000000)
	a := sampleAgentSnapshot("ag_0123456789ab", "line-a", t0)
	if _, err := hub.Ingest(a, t0); err != nil {
		t.Fatal(err)
	}
	if caseAlerts := hub.ActiveFaultAlerts(t0 + 1000); len(caseAlerts) != 1 || caseAlerts[0].IP != "192.0.2.10" || caseAlerts[0].Code != "whatsminer_board_chip_id_541" || caseAlerts[0].Severity != fault.SeverityError || caseAlerts[0].RawCode != "541" {
		t.Fatalf("unexpected active alert candidates (only primary error/warn expected): %+v", caseAlerts)
	}
	ctx := context.Background()
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", t0); sent != 1 {
		t.Fatalf("first sync sent=%d, want 1", sent)
	}
	alert := drainAlert(t, got)
	if !strings.Contains(alert.Title, "发现严重线索") || !strings.Contains(alert.Text, "192.0.2.10") || !strings.Contains(alert.Text, "541") ||
		!strings.Contains(alert.Text, "测试矿场") || !strings.Contains(alert.Text, "line-a") || !strings.Contains(alert.Text, "不会自动重启") || !strings.Contains(alert.Text, "仅只读") {
		t.Fatalf("unexpected fault notification: %+v", alert)
	}
	for _, secret := range []string{"wallet", "password", "stratum://", "pool.example", "get_error_code"} {
		if strings.Contains(strings.ToLower(alert.Text), strings.ToLower(secret)) {
			t.Fatalf("fault notification leaked %q: %+v", secret, alert)
		}
	}
	// Same active fault must not re-alert on subsequent ticks.
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", t0+15000); sent != 0 {
		t.Fatalf("second sync sent=%d, want 0", sent)
	}

	// Miner recovers: one recovery notification is sent, then silence.
	b := sampleAgentSnapshot("ag_0123456789ab", "line-a", t0+30000)
	b.Outcomes = nil
	b.Miners[0].Report = b.Miners[1].Report
	b.Miners[0].LastSuccessTs = t0 + 30000
	b.Miners[0].UpdatedAtTs = t0 + 30000
	if _, err := hub.Ingest(b, t0+30000); err != nil {
		t.Fatal(err)
	}
	if len(hub.ActiveFaultAlerts(t0+30000)) != 0 {
		t.Fatal("recovered miner still active")
	}
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", t0+30000); sent != 1 {
		t.Fatalf("recovery sync sent=%d, want 1", sent)
	}
	rec := drainAlert(t, got)
	if !strings.Contains(rec.Title, "恢复通知") || !strings.Contains(rec.Text, "192.0.2.10") || !strings.Contains(rec.Text, "不再处于活动告警") || !strings.Contains(rec.Text, "不一定表示已自动修复") && !strings.Contains(rec.Text, "不表示已自动修复") {
		t.Fatalf("unexpected recovery notification: %+v", rec)
	}
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", t0+45000); sent != 0 {
		t.Fatalf("repeated recovery sync sent=%d, want 0", sent)
	}

	// The same fault returns inside the 1-minute cooldown: suppress. After the
	// cooldown (while the snapshot is still below the 5-minute stale limit), it
	// notifies again.
	a2 := sampleAgentSnapshot("ag_0123456789ab", "line-a", t0+40000)
	if _, err := hub.Ingest(a2, t0+40000); err != nil {
		t.Fatal(err)
	}
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", t0+50000); sent != 0 {
		t.Fatalf("fault re-alert inside cooldown sent=%d, want 0", sent)
	}
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", t0+101000); sent != 1 {
		t.Fatalf("fault re-alert after cooldown sent=%d, want 1", sent)
	}
	second := drainAlert(t, got)
	if !strings.Contains(second.Title, "发现严重线索") || !strings.Contains(second.Text, "192.0.2.10") {
		t.Fatalf("unexpected second notification: %+v", second)
	}

	// No fresh report for more than 5 minutes: stale data is not active and a
	// recovery/expiry notification is emitted.
	expiredAt := t0 + 40000 + FaultAgentStaleAfterMs + 1
	if len(hub.ActiveFaultAlerts(expiredAt)) != 0 {
		t.Fatal("stale snapshot should not be active alert")
	}
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", expiredAt); sent != 1 {
		t.Fatalf("expiry sync sent=%d, want 1", sent)
	}
	expired := drainAlert(t, got)
	if !strings.Contains(expired.Title, "线索解除/过期") || !strings.Contains(expired.Text, "不再处于活动告警") {
		t.Fatalf("unexpected expiry notification: %+v", expired)
	}
	if sent := p.syncFaultAlerts(ctx, ac, "测试矿场", expiredAt+15000); sent != 0 {
		t.Fatalf("sync after recovery sent=%d, want 0", sent)
	}
}

func TestFaultAlertsRetryFailureInfoExcludedAndDisabled(t *testing.T) {
	var calls atomic.Int32
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "temporary upstream error", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()
	hub := NewFaultHub()
	p := &PanelServer{faultHub: hub, logger: proxy.NewLogBuffer(20)}
	ac := config.AlertConfig{Enabled: true, FaultNotify: true, WebhookURL: hook.URL, CooldownMin: 15}
	now := int64(1798100000000)
	a := sampleAgentSnapshot("ag_0123456789ab", "line-a", now)
	if _, err := hub.Ingest(a, now); err != nil {
		t.Fatal(err)
	}
	if sent := p.syncFaultAlerts(context.Background(), ac, "test", now); sent != 0 {
		t.Fatalf("failed webhook must not count as sent, sent=%d", sent)
	}
	if sent := p.syncFaultAlerts(context.Background(), ac, "test", now+1000); sent != 1 {
		t.Fatalf("retry should succeed, sent=%d", sent)
	}
	if sent := p.syncFaultAlerts(context.Background(), ac, "test", now+2000); sent != 0 || calls.Load() != 2 {
		t.Fatalf("successful notify should dedupe: sent=%d calls=%d", sent, calls.Load())
	}

	// Notify opt-in only; disabling fault_notify or the master switch sends nothing.
	other := NewFaultHub()
	info := &fault.AgentSnapshot{
		SchemaVersion: fault.AgentSnapshotSchemaVersion, AgentID: "ag_infoonly1234", GeneratedAtTs: now,
		Miners: []fault.AgentMiner{{IP: "192.0.2.90", Report: fault.Report{
			SchemaVersion: fault.SchemaVersion, CatalogVersion: "test", ObservedAtTs: now,
			Findings: []fault.Finding{{RuleID: "config.pool_unconfigured", Code: "pool_unconfigured", Category: fault.CategoryConfig, Severity: fault.SeverityInfo, Confidence: fault.ConfidenceReported, Title: "待配置矿池", Summary: "不是硬件故障"}},
			Primary:  &fault.Brief{Code: "pool_unconfigured", RuleID: "config.pool_unconfigured", Category: fault.CategoryConfig, Severity: fault.SeverityInfo, Confidence: fault.ConfidenceReported, Title: "待配置矿池"},
		}}},
	}
	if _, err := other.Ingest(*info, now); err != nil {
		t.Fatal(err)
	}
	if len(other.ActiveFaultAlerts(now)) != 0 {
		t.Fatalf("info pending-config must not be an alert: %+v", other.ActiveFaultAlerts(now))
	}
	p2 := &PanelServer{faultHub: other, logger: proxy.NewLogBuffer(20)}
	before := calls.Load()
	if sent := p2.syncFaultAlerts(context.Background(), ac, "test", now); sent != 0 {
		t.Fatalf("info-only hub sent=%d, want 0", sent)
	}
	if sent := p.syncFaultAlerts(context.Background(), config.AlertConfig{Enabled: true, FaultNotify: false, WebhookURL: hook.URL}, "test", now+3000); sent != 0 {
		t.Fatalf("opt-out fault_notify sent=%d", sent)
	}
	if sent := p.syncFaultAlerts(context.Background(), config.AlertConfig{Enabled: false, FaultNotify: true, WebhookURL: hook.URL}, "test", now+3000); sent != 0 {
		t.Fatalf("disabled master alert sent=%d", sent)
	}
	if calls.Load() != before {
		t.Fatalf("disabled/info-only calls changed: before=%d after=%d", before, calls.Load())
	}
}

func TestAlertSettingsFaultNotifySaveAndValidation(t *testing.T) {
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(t.TempDir(), "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := &PanelServer{cfg: cfg, logger: proxy.NewLogBuffer(20)}
	call := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		p.handleSaveAlert(rec, httptest.NewRequest(http.MethodPost, "/api/alert", bytes.NewBufferString(body)))
		return rec
	}
	rec := call(`{"enabled":true,"webhook_url":"http://127.0.0.1:1/hook","min_active_conns":2,"cooldown_min":5,"fault_notify":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("save alert with fault_notify failed: %d %s", rec.Code, rec.Body.String())
	}
	cfg.RLock()
	got := cfg.Alert
	cfg.RUnlock()
	if !got.Enabled || !got.FaultNotify || got.CooldownMin != 5 || got.MinActiveConns != 2 {
		t.Fatalf("fault_notify not persisted: %+v", got)
	}
	getRec := httptest.NewRecorder()
	p.handleGetAlert(getRec, httptest.NewRequest(http.MethodGet, "/api/alert", nil))
	if !strings.Contains(getRec.Body.String(), `"fault_notify":true`) {
		t.Fatalf("GET /api/alert missing fault_notify: %s", getRec.Body.String())
	}
	bad := call(`{"enabled":false,"webhook_url":"http://127.0.0.1:1/hook","fault_notify":true}`)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "总开关") {
		t.Fatalf("fault_notify without master switch should be rejected: %d %s", bad.Code, bad.Body.String())
	}
	// Existing payload without the new boolean remains compatible and saves as disabled.
	old := call(`{"enabled":true,"webhook_url":"http://127.0.0.1:1/hook","min_active_conns":1,"cooldown_min":15}`)
	if old.Code != http.StatusOK || cfg.Alert.FaultNotify {
		t.Fatalf("legacy alert payload not compatible: %d %s fault=%v", old.Code, old.Body.String(), cfg.Alert.FaultNotify)
	}
}

// Ensure concurrent sync calls are serialized by faultAlertMu (run with -race).
func TestFaultAlertsConcurrentSyncSerialized(t *testing.T) {
	hub := NewFaultHub()
	now := int64(1798100000000)
	if _, err := hub.Ingest(sampleAgentSnapshot("ag_0123456789ab", "line-a", now), now); err != nil {
		t.Fatal(err)
	}
	hook, got := newAlertCapture(t)
	p := &PanelServer{faultHub: hub, logger: proxy.NewLogBuffer(20)}
	ac := config.AlertConfig{Enabled: true, FaultNotify: true, WebhookURL: hook.URL, CooldownMin: 15}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.syncFaultAlerts(context.Background(), ac, "test", now)
		}()
	}
	wg.Wait()
	drainAlert(t, got)
	select {
	case extra := <-got:
		t.Fatalf("concurrent sync duplicated notification: %+v", extra)
	default:
	}
}
