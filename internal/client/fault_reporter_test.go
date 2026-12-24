package client

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aerotunnel/internal/config"
	"aerotunnel/internal/proxy"
)

func TestFaultReporterDisabledAndNonMuxBoundaries(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Lock()
	cfg.DisableFaultReport = true
	cfg.Unlock()
	eng := NewEngine(cfg, proxy.NewLogBuffer(10))
	defer eng.Shutdown()
	disabled := NewFaultReporter(eng, nil, nil, "test")
	if st := disabled.Status(); st.Enabled || st.AgentID != "" {
		t.Fatalf("disabled reporter status leaked enabled/agent: %+v", st)
	}
	if err := disabled.SyncOnce(context.Background()); !errors.Is(err, errFaultReportDisabled) {
		t.Fatalf("disabled SyncOnce err=%v, want disabled", err)
	}
	// Run must return immediately when disabled (nil stop channel is safe here).
	disabled.Run(nil)

	cfg.Lock()
	cfg.DisableFaultReport = false
	cfg.MuxEnabled = false
	cfg.SiteID = "  line-unit  "
	cfg.FaultReportIntervalSec = 15
	cfg.Unlock()
	noMux := NewFaultReporter(eng, nil, nil, "test")
	st := noMux.Status()
	if !st.Enabled || st.TransportReady || st.IntervalSec != 15 || st.SiteID != "line-unit" || !strings.HasPrefix(st.AgentID, "ag_") || len(st.AgentID) < 20 {
		t.Fatalf("unexpected non-mux reporter status: %+v", st)
	}
	if err := noMux.SyncOnce(context.Background()); !errors.Is(err, errFaultReportNoMux) {
		t.Fatalf("non-mux SyncOnce err=%v, want requires mux", err)
	}
	snap := noMux.BuildSnapshot()
	if snap.AgentID != st.AgentID || snap.SiteID != "line-unit" || snap.Sequence != 1 || snap.SchemaVersion != "aerotunnel-agent-fault-v1" || len(snap.Miners) != 0 {
		t.Fatalf("unexpected empty snapshot: %+v", snap)
	}
	if again := cfg.EnsureAgentID(); again != st.AgentID {
		t.Fatalf("agent id not stable: %q vs %q", again, st.AgentID)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), st.AgentID) {
		t.Fatalf("agent id not saved: %s", raw)
	}
}

func TestClientConfigFaultReportingDefaultsAndBounds(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client.json")
	raw := []byte(`{"server_addr":"127.0.0.1:1","psk":"x","mappings":[],"fault_report_interval_sec":1,"site_id":"  s1  "}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FaultReportIntervalSec != 15 || cfg.SiteID != "s1" || cfg.DisableFaultReport || cfg.AgentID != "" {
		t.Fatalf("client config normalization wrong: interval=%d site=%q disable=%v agent=%q", cfg.FaultReportIntervalSec, cfg.SiteID, cfg.DisableFaultReport, cfg.AgentID)
	}
}
