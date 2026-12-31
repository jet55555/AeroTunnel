package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
)

func controlUnitAgent(t *testing.T) (*config.ClientConfig, *Engine, *ControlAgent) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Lock()
	cfg.ServerAddr = "127.0.0.1:1"
	cfg.MuxEnabled = true
	cfg.MuxConns = 1
	cfg.Compress = false
	cfg.Unlock()
	logger := proxy.NewLogBuffer(20)
	eng := NewEngine(cfg, logger)
	t.Cleanup(eng.Shutdown)
	return cfg, eng, NewControlAgent(eng, nil, logger, "1.7.0-test", dir)
}

type controlLocalBlockFake struct {
	state miner.FleetStateSnapshot
}

func (f *controlLocalBlockFake) Snapshot() miner.FleetStateSnapshot { return f.state }
func (f *controlLocalBlockFake) RefreshIPsDetailed([]string) []miner.RefreshTargetResult {
	return nil
}

func TestControlLocalBlockAllowsFinishedActiveJobPointer(t *testing.T) {
	cfg, _, agent := controlUnitAgent(t)
	cfg.Lock()
	cfg.RemoteControlEnabled = true
	cfg.Unlock()
	job := &miner.BatchJob{ID: "finished-job", Running: false}
	fake := &controlLocalBlockFake{state: miner.FleetStateSnapshot{ActiveJob: job}}
	agent.fleet = fake
	if code, msg := agent.localBlockReason([]string{"127.0.0.1"}); code != "" {
		t.Fatalf("finished active-job pointer blocked next control action: %s %s", code, msg)
	}
	job.Running = true
	if code, _ := agent.localBlockReason([]string{"127.0.0.1"}); code != "local_job_active" {
		t.Fatalf("running active job not blocked: %q", code)
	}
	job.Running = false
	fake.state.Scan.Running = true
	if code, _ := agent.localBlockReason([]string{"127.0.0.1"}); code != "local_scan_active" {
		t.Fatalf("running scan not blocked: %q", code)
	}
}

func TestControlAgentDefaultsReceiptRecoveryAndNoReexecution(t *testing.T) {
	cfg, _, agent := controlUnitAgent(t)
	if cfg.RemoteControlEnabled {
		t.Fatal("remote_control_enabled must default false")
	}
	if cfg.ControlPollIntervalSec != 10 {
		t.Fatalf("default control poll interval=%d want 10", cfg.ControlPollIntervalSec)
	}
	if err := agent.RunOnce(context.Background()); err != errControlDisabled {
		t.Fatalf("disabled RunOnce err=%v", err)
	}
	if err := agent.SetEnabled(true); err == nil {
		t.Fatal("enable before enrollment must fail")
	}
	cfg.Lock()
	cfg.RemoteControlEnabled = true
	cfg.Unlock()
	if err := agent.RunOnce(context.Background()); err != errControlNotEnrolled {
		t.Fatalf("enabled but unenrolled RunOnce err=%v", err)
	}
	cfg.Lock()
	cfg.RemoteControlEnabled = false
	cfg.Unlock()
	cfg.Lock()
	cfg.MuxEnabled = false
	cfg.Unlock()
	// Explicit credential is still refused if Mux is off; there is no non-Mux path.
	agent.cred = &controlCredential{AgentID: "fca_0123456789abcdef01234567"}
	cfg.Lock()
	cfg.RemoteControlEnabled = true
	cfg.Unlock()
	if err := agent.RunOnce(context.Background()); err != errControlNoMux {
		t.Fatalf("non-mux RunOnce err=%v, want errControlNoMux", err)
	}
	// A persisted running receipt from a previous process must become
	// interrupted and must never cause a second execution.
	agent.mu.Lock()
	agent.receipts = map[string]*controlReceipt{}
	agent.mu.Unlock()
	opID := "op_0123456789abcdef01234567"
	if err := agent.putReceipt(&controlReceipt{OperationID: opID, Phase: "running", StartedAtTs: 1}); err != nil {
		t.Fatal(err)
	}
	if err := agent.markStaleRunningAsInterrupted(); err != nil {
		t.Fatal(err)
	}
	agent.mu.Lock()
	got := cloneControlReceipt(agent.receipts[opID])
	agent.mu.Unlock()
	if got == nil || got.Phase != "done" || got.ResultState != fleetcontrol.StateInterrupted || len(got.Results) != 0 {
		t.Fatalf("running receipt was not converted to interrupted: %+v", got)
	}
	// Reload the persisted state to prove recovery does not depend on memory.
	reloaded, err := loadControlAgentState(agent.statePath)
	if err != nil || reloaded[opID] == nil || reloaded[opID].ResultState != fleetcontrol.StateInterrupted {
		t.Fatalf("interrupted receipt not persisted: %+v err=%v", reloaded, err)
	}
	fake := &fakeControlFleet{}
	agent.fleet = fake
	// A duplicated terminal delivery must only try to report the saved result;
	// without credentials/network it must not call the miner executor at all.
	_ = agent.handleDispatch(context.Background(), fleetcontrol.OperationDispatch{ID: opID, Action: "refresh", Targets: []string{"192.0.2.10"}})
	if fake.callCount() != 0 {
		t.Fatalf("done receipt was re-executed: calls=%d", fake.callCount())
	}
	// A concurrent duplicate while still running is rejected outright.
	runID := "op_abcdef0123456789abcdef01"
	_ = agent.putReceipt(&controlReceipt{OperationID: runID, Phase: "running", StartedAtTs: 1})
	if err := agent.handleDispatch(context.Background(), fleetcontrol.OperationDispatch{ID: runID, Action: "refresh", Targets: []string{"192.0.2.10"}}); err == nil {
		t.Fatal("duplicate running dispatch was accepted")
	}
	if fake.callCount() != 0 {
		t.Fatalf("running duplicate executed refresh: calls=%d", fake.callCount())
	}
}

func TestControlInventoryAllowlistAndLegacyReplyRejection(t *testing.T) {
	_, _, agent := controlUnitAgent(t)
	now := time.Now().UnixMilli()
	dirty := "wallet-secret-should-not-leave"
	fake := &fakeControlFleet{state: miner.FleetStateSnapshot{Miners: []miner.MinerSnapshot{{
		IP: "192.0.2.10", MAC: "02:00:00:00:00:10", Brand: "antminer", Model: "S21", Firmware: "fw",
		Status: "online", HashrateGHS: 200000, HashrateAvgGHS: 198500, ChainsTotal: 3, ChainsAlive: 2,
		TempChipAvg: 71.5, TempChipMax: 78, TempBoardMax: 74, PowerWatts: 3500, CanWrite: true, UpdatedAtTs: now, LastSuccessTs: now,
		WorkerSuffix: dirty, WorkerIPMismatch: true, Pools: []miner.PoolEntry{{URL: "stratum+tcp://private.example:3333", User: dirty, Pass: "pool-password-secret"}},
		LastError: "local-private-error", Network: &miner.NetworkConfig{IP: "192.0.2.10"},
	}}}}
	agent.fleet = fake
	inv := agent.buildInventorySnapshot()
	raw, _ := json.Marshal(inv)
	// Approved inventory contract: sanitized primary pool URL and a derived
	// per-IP worker template may be reported for same-coin defaults, while pool
	// passwords, raw worker suffix, local errors and raw vendor data stay local.
	for _, secret := range []string{"pool-password-secret", "local-private-error", `"pools"`, `"worker_suffix"`} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("inventory leaked %q: %s", secret, raw)
		}
	}
	if len(inv.Miners) != 1 || inv.Miners[0].IP != "192.0.2.10" || !inv.Miners[0].CanRefresh {
		t.Fatalf("allowlisted inventory fields missing: %+v", inv)
	}
	if inv.Miners[0].Pool == nil || inv.Miners[0].Pool.URL != "stratum+tcp://private.example:3333" || inv.Miners[0].Pool.WorkerTemplate != "wallet-secret-should-not-leave.{ip4}" {
		t.Fatalf("sanitized pool summary missing: %+v", inv.Miners[0].Pool)
	}
	if inv.Miners[0].Network == nil || inv.Miners[0].Network.IP != "192.0.2.10" {
		t.Fatalf("observed network summary missing: %+v", inv.Miners[0].Network)
	}
	m0 := inv.Miners[0]
	if m0.HashrateAvgGHS != 198500 || m0.ChainsTotal != 3 || m0.ChainsAlive != 2 ||
		m0.TempChipAvg != 71.5 || m0.TempChipMax != 78 || m0.TempBoardMax != 74 {
		t.Fatalf("extended telemetry fields missing: %+v", m0)
	}
	for _, want := range []string{`"hashrate_avg_ghs":198500`, `"chains_total":3`, `"chains_alive":2`, `"temp_chip_avg":71.5`, `"temp_board_max":74`, `"worker_ip_mismatch":true`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("inventory JSON missing %s: %s", want, raw)
		}
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	cred := &controlCredential{
		AgentID: "fca_0123456789abcdef01234567", ServerID: "fcs_0123456789abcdef",
		ServerPublicKey: fleetcontrol.EncodeKey(pub),
	}
	// Shape of the old v1.6.17 FaultHub acknowledgement: no fleet protocol field.
	var oldAck fleetcontrol.Reply
	if err := json.Unmarshal([]byte(`{"ok":false,"error":"不支持的故障摘要版本","received_at_ts":1798000000000}`), &oldAck); err != nil {
		t.Fatal(err)
	}
	err := agent.verifyServerReply(oldAck, cred, "req_0123456789abcdef0123456789abcdef")
	if err != errControlServerUnsupported {
		t.Fatalf("legacy server ack err=%v, want unsupported", err)
	}
	// A structurally valid reply signed by a non-pinned key must be rejected.
	otherPub, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	_ = otherPub
	good := fleetcontrol.Reply{
		Protocol: fleetcontrol.Protocol, Type: "synced", OK: true,
		RequestID: "req_0123456789abcdef0123456789abcdef", ServerID: cred.ServerID,
		Payload: json.RawMessage(`{"now_ts":1}`),
	}
	_ = fleetcontrol.SignReply(otherPriv, &good)
	if err := agent.verifyServerReply(good, cred, good.RequestID); err == nil || errors.Is(err, errControlServerUnsupported) {
		t.Fatalf("un-pinned server reply was not rejected as bad signature: %v", err)
	}
}

func TestControlLocalAPIGateAndStatusRedaction(t *testing.T) {
	cfg, eng, agent := controlUnitAgent(t)
	priv, err := fleetcontrol.DecodePrivateSeed(fleetcontrol.EncodeKey(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	agent.cred = &controlCredential{
		SchemaVersion: controlCredentialSchema, AgentID: "fca_0123456789abcdef01234567",
		SiteID: "site_0123456789abcdef", SiteName: "合成站点", ServerID: "fcs_0123456789abcdef",
		ServerPublicKey: fleetcontrol.EncodeKey(priv.Public().(ed25519.PublicKey)),
		PublicKey:       fleetcontrol.EncodeKey(priv.Public().(ed25519.PublicKey)),
		PrivateKeySeed:  fleetcontrol.EncodeKey(priv.Seed()), EnrolledAtTs: 123,
	}
	logger := proxy.NewLogBuffer(20)
	wc := NewWebConsole(cfg, eng, logger, "1.7.0-test")
	wc.SetControlAgent(agent)
	// With a local password configured the route is rejected before reaching the agent.
	cfg.Lock()
	cfg.WebPasswordHash = "non-empty-hash"
	cfg.WebBasePath = "/"
	cfg.Unlock()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/control-agent/status", nil)
	wc.route(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("local control status without auth=%d body=%s", rec.Code, rec.Body.String())
	}
	// Direct handler output (after auth gate) must not expose private key material.
	cfg.Lock()
	cfg.WebPasswordHash = ""
	cfg.Unlock()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/control-agent/status", nil)
	wc.route(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("local control status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"private_key_seed", "server_public_key", "public_key", "fct_"} {
		if forbidden != "" && strings.Contains(body, forbidden) {
			t.Fatalf("local status leaked %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "fca_0123456789abcdef01234567") || !strings.Contains(body, `"enrolled":true`) {
		t.Fatalf("local status missing expected safe fields: %s", body)
	}
	// Invalid enable calls are local 400s, never network failures.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/control-agent/enabled", strings.NewReader(`{"enabled":true}`))
	cfg.Lock()
	cfg.MuxEnabled = false
	cfg.Unlock()
	wc.route(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Mux") {
		t.Fatalf("enable without Mux status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestMuxDisableRevokesBoundGatesAndRejectsEnabling(t *testing.T) {
	cfg, eng, agent := controlUnitAgent(t)
	logger := proxy.NewLogBuffer(20)
	cfg.Lock()
	cfg.WebPasswordHash = ""
	cfg.WebBasePath = "/"
	cfg.RemoteControlEnabled = true
	cfg.AllowRemoteNetwork = true
	cfg.GPUGatewayEnabled = true
	cfg.GPUAllowTuning = true
	cfg.GPUAllowHostReboot = true
	cfg.Unlock()
	wc := NewWebConsole(cfg, eng, logger, "2.0.0-test")
	wc.SetControlAgent(agent)
	gw := NewGPUGateway(eng, logger, cfg, "2.0.0-test", t.TempDir())
	wc.SetGPUGateway(gw)

	rec := httptest.NewRecorder()
	body := `{"title":"t","server_addr":"127.0.0.1:1","backup_server_addr":"","servers":[],"psk":"legacy-secret","cipher":"aes-256-gcm","transport":"tcp","sni":"","obfs_padding":false,"compress":false,"compress_level":6,"mux_enabled":false,"mux_conns":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(body))
	wc.route(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("config save status=%d body=%s", rec.Code, rec.Body.String())
	}
	cfg.RLock()
	mux := cfg.MuxEnabled
	remote, network := cfg.RemoteControlEnabled, cfg.AllowRemoteNetwork
	gpu, tuning, reboot := cfg.GPUGatewayEnabled, cfg.GPUAllowTuning, cfg.GPUAllowHostReboot
	cfg.RUnlock()
	if mux || remote || network || gpu || tuning || reboot {
		t.Fatalf("disabling Mux left tunnel-bound gates armed: mux=%v remote=%v network=%v gpu=%v tuning=%v reboot=%v", mux, remote, network, gpu, tuning, reboot)
	}
	if st := agent.Status(); st.RemoteEnabled || st.AllowRemoteNetwork || st.TransportReady {
		t.Fatalf("control status still reports armed transport: %+v", st)
	}
	if st := gw.Status(); st.Enabled || st.AllowTuning || st.AllowHostReboot || st.TransportReady {
		t.Fatalf("GPU gateway status still reports armed transport: %+v", st)
	}
	if err := agent.SetAllowRemoteNetwork(true); err != errControlNoMux {
		t.Fatalf("enabling remote network without Mux err=%v, want errControlNoMux", err)
	}
	if err := gw.SetAllowTuning(true); err != errControlNoMux {
		t.Fatalf("enabling GPU tuning without Mux err=%v, want errControlNoMux", err)
	}
	if err := gw.SetAllowHostReboot(true); err != errControlNoMux {
		t.Fatalf("enabling GPU host reboot without Mux err=%v, want errControlNoMux", err)
	}
}

func TestControlStageCLocalTemplateAndNetworkSwitchAPI(t *testing.T) {
	cfg, eng, agent := controlUnitAgent(t)
	logger := proxy.NewLogBuffer(20)
	wc := NewWebConsole(cfg, eng, logger, "1.7.0-test")
	wc.SetControlAgent(agent)
	cfg.Lock()
	cfg.WebPasswordHash = ""
	cfg.WebBasePath = "/"
	cfg.Unlock()
	const secret = "LOCAL-API-POOL-SECRET"
	rec := httptest.NewRecorder()
	body := `{"name":"本地 API 模板","pools":[{"url":"stratum+tcp://api-pool.example:3333","user_template":"wallet.{ip3}","pass":"` + secret + `"}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/control-agent/pool-templates", strings.NewReader(body))
	wc.route(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) || !strings.Contains(rec.Body.String(), "pt_") {
		t.Fatalf("pool template API status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/control-agent/pool-templates", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) || !strings.Contains(rec.Body.String(), `"pass_set":true`) {
		t.Fatalf("pool template list status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/control-agent/network-enabled", strings.NewReader(`{"enabled":true}`))
	wc.route(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"allow_remote_network":true`) {
		t.Fatalf("local network switch status=%d body=%s", rec.Code, rec.Body.String())
	}
}
