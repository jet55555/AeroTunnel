package client_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/client"
	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fault"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/server"
)

// TestFaultReporterEncryptedMuxEndToEnd runs a real loopback ATTP encrypted
// Mux connection from a client fault reporter to a server FaultHub. It uses
// synthetic ledger data only; no real miner, VPS or credentials are touched.
func TestFaultReporterEncryptedMuxEndToEnd(t *testing.T) {
	dir := t.TempDir()
	srvCfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	port := getFreePort(t)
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
	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	if err := ts.Restart(); err != nil {
		t.Fatalf("start encrypted server: %v", err)
	}

	cliPath := filepath.Join(dir, "client.json")
	cliCfg, err := config.LoadOrCreateClientConfig(cliPath)
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = "127.0.0.1:" + itoa(port)
	cliCfg.PSK = psk
	cliCfg.Cipher = "aes-256-gcm"
	cliCfg.Transport = "tcp"
	cliCfg.SNI = ""
	cliCfg.ObfsPadding = true
	cliCfg.Compress = false
	cliCfg.MuxEnabled = true
	cliCfg.MuxConns = 1
	cliCfg.SiteID = "line-e2e"
	cliCfg.FaultReportIntervalSec = 15
	cliCfg.DisableFaultReport = false
	cliCfg.Unlock()

	now := time.Now().UnixMilli()
	const ip = "192.0.2.77"
	const secretUser = "wallet.sensitiveWorker"
	const secretPass = "do-not-leak-pool-password"
	state := map[string]any{"miners": []any{map[string]any{
		"ip": ip, "mac": "02:00:00:00:00:77", "brand": "whatsminer", "model": "WhatsMiner M63", "firmware": "fixture-fw",
		"status": "online", "power_mode": "normal", "hashrate_ghs": 0, "temp_chip_max": 55, "temp_board_max": 45,
		"power_watts": 6000, "uptime_sec": 3600, "updated_at_ts": now, "last_success_ts": now, "can_write": false,
		"pools": []any{map[string]any{"url": "stratum+tcp://private-pool.example:3333", "user": secretUser, "pass": secretPass, "status": "Alive"}},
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

	rep := client.NewFaultReporter(eng, fleet, cliLog, "1.6.16-test")
	if st := rep.Status(); !st.Enabled || !st.TransportReady || st.AgentID == "" || st.AgentID == "ag_" || st.SiteID != "line-e2e" {
		t.Fatalf("unexpected reporter initial status: %+v", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := rep.SyncOnce(ctx); err != nil {
		t.Fatalf("first encrypted sync failed: %v", err)
	}
	hub := ts.FaultHub()
	if hub == nil {
		t.Fatal("server fault hub missing")
	}
	ov := hub.Overview(time.Now().UnixMilli())
	if ov.Summary.Agents != 1 || ov.Summary.Miners != 1 || len(ov.Miners) != 1 || len(ov.Agents) != 1 {
		t.Fatalf("unexpected aggregated overview: %+v", ov)
	}
	got := ov.Miners[0]
	if got.AgentID != rep.Status().AgentID || got.SiteID != "line-e2e" || got.IP != ip || got.Brand != "whatsminer" || got.Model != "WhatsMiner M63" || got.Firmware != "fixture-fw" {
		t.Fatalf("aggregated miner metadata wrong: %+v", got)
	}
	if got.Primary == nil || got.FindingCount == 0 || got.Stale {
		t.Fatalf("expected active synthetic zero-hashrate finding: %+v", got)
	}
	if got.Primary.Code != "zero_hashrate" && got.Primary.Code != "zero_hashrate_suspected" {
		t.Fatalf("unexpected primary synthetic fault: %+v", got.Primary)
	}
	detail, ok := hub.Detail(rep.Status().AgentID, ip, time.Now().UnixMilli())
	if !ok || len(detail.Report.Findings) == 0 || detail.Miner.FindingCount != got.FindingCount {
		t.Fatalf("hub detail missing: ok=%v detail=%+v", ok, detail)
	}
	// Client and server wire payloads must not include pool URL/user/password
	// or raw local logs/config.
	wire, _ := json.Marshal(ov)
	detailWire, _ := json.Marshal(detail)
	expanded := string(wire) + string(detailWire)
	for _, secret := range []string{secretUser, secretPass, "private-pool.example", psk, cliCfg.JWTSecret} {
		if secret != "" && strings.Contains(expanded, secret) {
			t.Fatalf("fault aggregation leaked secret %q", secret)
		}
	}
	if strings.Contains(expanded, `"pass"`) || strings.Contains(expanded, `"user"`) || strings.Contains(expanded, `"pools"`) {
		t.Fatalf("fault aggregation exposed credential-bearing pool fields: %s", expanded)
	}

	// Manual actual-cause feedback syncs to the hub exactly once.
	outcome, err := fleet.RecordFaultOutcome(ip, fault.CategoryCooling)
	if err != nil {
		t.Fatalf("record local outcome: %v", err)
	}
	if outcome.PrimaryCode != got.Primary.Code {
		t.Fatalf("outcome primary %q differs from synced %q", outcome.PrimaryCode, got.Primary.Code)
	}
	if err := rep.SyncOnce(ctx); err != nil {
		t.Fatalf("second encrypted sync: %v", err)
	}
	ov = hub.Overview(time.Now().UnixMilli())
	if ov.Summary.Outcomes != 1 || len(ov.Outcomes) != 1 || ov.Outcomes[0].ActualCategory != fault.CategoryCooling || ov.Outcomes[0].PrimaryCode != got.Primary.Code {
		t.Fatalf("outcome not synced correctly: %+v", ov.Outcomes)
	}
	if ov.Outcomes[0].AgentID != rep.Status().AgentID || ov.Outcomes[0].SiteID != "line-e2e" {
		t.Fatalf("server did not attach authoritative outcome ownership: %+v", ov.Outcomes[0])
	}
	if err := rep.SyncOnce(ctx); err != nil {
		t.Fatalf("third encrypted sync: %v", err)
	}
	if ov = hub.Overview(time.Now().UnixMilli()); ov.Summary.Outcomes != 1 || ov.Summary.Agents != 1 || ov.Summary.Miners != 1 {
		t.Fatalf("repeated sync duplicated/changed hub state: %+v", ov.Summary)
	}
	st := rep.Status()
	if st.LastSuccessAtTs <= 0 || st.LastSequence < 3 || st.LastMiners != 1 || st.ConsecutiveFailures != 0 || st.LastError != "" {
		t.Fatalf("unexpected reporter status after syncs: %+v", st)
	}
	rawCli, _ := os.ReadFile(cliPath)
	if !strings.Contains(string(rawCli), st.AgentID) {
		t.Fatalf("agent id was not persisted in client config")
	}
}

func itoa(n uint16) string {
	if n == 0 {
		return "0"
	}
	var b [5]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
