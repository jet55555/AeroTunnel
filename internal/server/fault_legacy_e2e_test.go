package server

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/client"
	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
)

// TestFaultReporterLegacyServerUpgradeEndToEnd exercises a real encrypted Mux
// client reporter against a server that first behaves like an older v1.x/v2.0.7
// server (ignores incremental events, returns no accepted_event_ids) and then
// upgrades to the v2.0.8 handler. The client must keep events queued while the
// old server is active and clear them idempotently after the upgrade.
func TestFaultReporterLegacyServerUpgradeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	tmpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(tmpLn.Addr().(*net.TCPAddr).Port)
	_ = tmpLn.Close()
	srvCfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	srvCfg.Lock()
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = port
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.ObfsPadding = true
	srvCfg.Tunnel.Compress = false
	srvCfg.Rules = nil
	psk := srvCfg.Tunnel.PSK
	srvCfg.Unlock()
	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(dir, "s.crt"), filepath.Join(dir, "s.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	srvLog := proxy.NewLogBuffer(50)
	mgr := proxy.NewManager(srvCfg, srvLog, cert)
	defer mgr.Shutdown()
	ts := NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	hub := ts.FaultHub()
	storePath := filepath.Join(dir, "fault-hub.json")
	if err := hub.SetStorePath(storePath); err != nil {
		t.Fatalf("set fault store: %v", err)
	}
	if err := ts.Restart(); err != nil {
		t.Fatalf("start server tunnel: %v", err)
	}

	cliCfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = "127.0.0.1:" + strconv.Itoa(int(port))
	cliCfg.PSK = psk
	cliCfg.Cipher = "aes-256-gcm"
	cliCfg.Transport = "tcp"
	cliCfg.SNI = ""
	cliCfg.ObfsPadding = true
	cliCfg.Compress = false
	cliCfg.MuxEnabled = true
	cliCfg.MuxConns = 1
	cliCfg.SiteID = "line-legacy-e2e"
	cliCfg.FaultReportIntervalSec = 15
	cliCfg.DisableFaultReport = false
	cliCfg.Unlock()

	now := time.Now().UnixMilli()
	const ip = "192.0.2.88"
	state := map[string]any{"miners": []any{map[string]any{
		"ip": ip, "mac": "02:00:00:00:00:88", "brand": "whatsminer", "model": "WhatsMiner M63", "firmware": "fixture-fw",
		"status": "online", "power_mode": "normal", "hashrate_ghs": 0, "temp_chip_max": 55, "temp_board_max": 45,
		"power_watts": 6000, "uptime_sec": 3600, "updated_at_ts": now, "last_success_ts": now, "can_write": false,
		"pools": []any{map[string]any{"url": "stratum+tcp://private-pool.example:3333", "user": "wallet.secret", "pass": "secret", "status": "Alive"}},
	}}}
	stateRaw, _ := json.Marshal(state)
	fleetState := filepath.Join(dir, "fleet-state.json")
	if err := os.WriteFile(fleetState, stateRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	cliLog := proxy.NewLogBuffer(50)
	eng := client.NewEngine(cliCfg, cliLog)
	defer eng.Shutdown()
	fleet := miner.NewManager(fleetState, miner.FleetConfig{Enabled: false, MaxTempC: 85, TimeoutMS: 100}, proxy.NewLogBuffer(20))
	defer fleet.Close()
	rep := client.NewFaultReporter(eng, fleet, cliLog, "2.0.8-test")
	clientHistory := filepath.Join(dir, "client-fault-history.ndjson")
	if err := rep.SetHistoryStore(clientHistory); err != nil {
		t.Fatalf("enable client fault history: %v", err)
	}

	// Phase 1: old server ignores events/history and returns legacy ack only.
	hub.legacySnapshotAck = true
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := rep.SyncOnce(ctx); err != nil {
		t.Fatalf("legacy server sync failed: %v", err)
	}
	st := rep.Status()
	if st.PendingEvents == 0 || st.BufferedEvents == 0 || st.LastEventsAccepted != 0 {
		t.Fatalf("old server must keep client events queued: %+v", st)
	}
	if ov := hub.Overview(time.Now().UnixMilli()); ov.Summary.Miners != 1 || ov.Miners[0].IP != ip {
		t.Fatalf("old server snapshot ingest broken: %+v", ov.Summary)
	}
	if hist := hub.QueryHistory(FaultHistoryFilter{Days: 30}, time.Now().UnixMilli()); hist.Total != 0 {
		t.Fatalf("legacy server mode unexpectedly wrote history: %+v", hist)
	}
	if raw, err := os.ReadFile(storePath); err != nil || !strings.Contains(string(raw), faultHubStoreSchema) {
		t.Fatalf("legacy hub persistence missing: err=%v", err)
	}
	queuedID := rep.HistoryBuffer().PendingBatch(50)[0].ID

	// Phase 2: server upgrades to v2.0.8 behavior; the next sync transmits the
	// still-queued deterministic events and clears them on explicit ack.
	hub.legacySnapshotAck = false
	if err := rep.SyncOnce(ctx); err != nil {
		t.Fatalf("upgraded server sync failed: %v", err)
	}
	st = rep.Status()
	if st.PendingEvents != 0 || st.LastEventsAccepted == 0 || st.LastEventsSent == 0 {
		t.Fatalf("upgraded server did not ack/clear client queue: %+v", st)
	}
	histNow := time.Now().UnixMilli()
	hist := hub.QueryHistory(FaultHistoryFilter{Days: 30, Status: "open"}, histNow)
	if hist.Total == 0 {
		t.Fatalf("upgraded server history empty after queued event batch: %+v", hist)
	}
	sawQueued := false
	for _, ev := range hist.Events {
		if ev.ID == queuedID || (ev.MinerIP == ip && ev.Status == "open") {
			sawQueued = true
		}
	}
	if !sawQueued {
		t.Fatalf("queued client event %s not present after upgrade: %+v", queuedID, hist.Events)
	}
	histRaw, err := os.ReadFile(filepath.Join(dir, "fault-history.ndjson"))
	if err != nil || !strings.Contains(string(histRaw), faultHistorySchema) {
		t.Fatalf("server history file missing after upgrade: err=%v", err)
	}
	// A third sync must be idempotent (no duplicate events, no extra queue).
	before := len(hub.QueryHistory(FaultHistoryFilter{Days: 30}, histNow).Events)
	if err := rep.SyncOnce(ctx); err != nil {
		t.Fatalf("repeat upgraded sync failed: %v", err)
	}
	after := len(hub.QueryHistory(FaultHistoryFilter{Days: 30}, time.Now().UnixMilli()).Events)
	if after != before {
		t.Fatalf("repeat sync duplicated history events: %d -> %d", before, after)
	}
	// Sensitive pool fields never reached either history file.
	for _, secret := range []string{"wallet.secret", "private-pool.example", psk, `"pass"`} {
		if secret != "" && (strings.Contains(string(histRaw), secret) || strings.Contains(func() string { b, _ := os.ReadFile(clientHistory); return string(b) }(), secret)) {
			t.Fatalf("history leaked sensitive value %q", secret)
		}
	}
	// Reload server hub from disk: history and hub stay compatible.
	reloaded := NewFaultHub()
	if err := reloaded.SetStorePath(storePath); err != nil {
		t.Fatalf("reload upgraded hub: %v", err)
	}
	if got := reloaded.QueryHistory(FaultHistoryFilter{Days: 30}, time.Now().UnixMilli()); got.Total != before {
		t.Fatalf("reloaded history total=%d want %d", got.Total, before)
	}
}
