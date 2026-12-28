package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/server"
)

func controlFreePort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return uint16(port)
}

type fakeControlFleet struct {
	mu           sync.Mutex
	state        miner.FleetStateSnapshot
	failIPs      map[string]bool
	calls        [][]string
	batchCalls   []string
	poolCalls    [][]string
	networkCalls int
	scanCalls    [][]string
	diagCalls    []string
}

func (f *fakeControlFleet) StartBatchAction(ips []string, action string) (*miner.BatchJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batchCalls = append(f.batchCalls, action)
	job := miner.BatchJob{
		ID: fmt.Sprintf("fake-batch-%d", len(f.batchCalls)), Action: action, Total: len(ips),
		Running: false, StartedAtTs: time.Now().UnixMilli(), EndedAtTs: time.Now().UnixMilli(),
	}
	for _, ip := range ips {
		status := "ok"
		msg := "done"
		if f.failIPs[ip] {
			status, msg = "failed", "raw-batch-driver-secret-xyz"
		}
		job.Items = append(job.Items, miner.BatchJobItem{IP: ip, Status: status, Message: msg, FinishedTs: time.Now().UnixMilli()})
		if status == "ok" {
			job.Succeeded++
		} else {
			job.Failed++
		}
		job.Done++
	}
	f.state.RecentJobs = append([]miner.BatchJob{job}, f.state.RecentJobs...)
	cp := job
	cp.Items = append([]miner.BatchJobItem(nil), job.Items...)
	return &cp, nil
}

func (f *fakeControlFleet) batchCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.batchCalls)
}

func (f *fakeControlFleet) StartBatchPools(ips []string, pools []miner.BatchPoolTarget) (*miner.BatchJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	urls := make([]string, 0, len(pools))
	for _, p := range pools {
		urls = append(urls, p.URL+"|"+p.UserTemplate+"|"+p.Pass)
	}
	f.poolCalls = append(f.poolCalls, urls)
	job := miner.BatchJob{ID: fmt.Sprintf("fake-pools-%d", len(f.poolCalls)), Action: "set_pools", Total: len(ips), Running: false, StartedAtTs: time.Now().UnixMilli(), EndedAtTs: time.Now().UnixMilli()}
	for _, ip := range ips {
		job.Items = append(job.Items, miner.BatchJobItem{IP: ip, Status: "ok", Message: "raw pool driver result"})
		job.Succeeded++
		job.Done++
	}
	f.state.RecentJobs = append([]miner.BatchJob{job}, f.state.RecentJobs...)
	cp := job
	cp.Items = append([]miner.BatchJobItem(nil), job.Items...)
	return &cp, nil
}

func (f *fakeControlFleet) StartBatchNetwork(ips []string, cfg miner.NetworkConfig, targets map[string]string) (*miner.BatchJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networkCalls++
	job := miner.BatchJob{ID: fmt.Sprintf("fake-network-%d", f.networkCalls), Action: "set_network", Total: len(ips), Running: false, StartedAtTs: time.Now().UnixMilli(), EndedAtTs: time.Now().UnixMilli()}
	for _, ip := range ips {
		job.Items = append(job.Items, miner.BatchJobItem{IP: ip, Status: "ok", Message: "raw network driver result"})
		job.Succeeded++
		job.Done++
	}
	f.state.RecentJobs = append([]miner.BatchJob{job}, f.state.RecentJobs...)
	cp := job
	cp.Items = append([]miner.BatchJobItem(nil), job.Items...)
	return &cp, nil
}

func (f *fakeControlFleet) StartScan(subnets []string) (miner.ScanStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scanCalls = append(f.scanCalls, append([]string(nil), subnets...))
	now := time.Now().UnixMilli()
	st := miner.ScanStatus{Running: false, Subnets: append([]string(nil), subnets...), TotalIPs: 4, ScannedIPs: 4, FoundCount: 2, StartedAtTs: now, EndedAtTs: now}
	f.state.Scan = st
	return st, nil
}

func (f *fakeControlFleet) BuildDiagnosticBundle(ctx context.Context, ip, symptom, clientVersion string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diagCalls = append(f.diagCalls, ip+"|"+symptom+"|"+clientVersion)
	return []byte("PK\x03\x04synthetic-diagnostic-bundle"), nil
}

func (f *fakeControlFleet) SetMinerTag(ips []string, tag string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for i := range f.state.Miners {
		for _, ip := range ips {
			if f.state.Miners[i].IP == ip {
				f.state.Miners[i].Tag = tag
				n++
				break
			}
		}
	}
	return n
}

func (f *fakeControlFleet) Snapshot() miner.FleetStateSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := f.state
	cp.Miners = append([]miner.MinerSnapshot(nil), f.state.Miners...)
	return cp
}

func (f *fakeControlFleet) RefreshIPsDetailed(ips []string) []miner.RefreshTargetResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string(nil), ips...))
	out := make([]miner.RefreshTargetResult, 0, len(ips))
	for _, ip := range ips {
		if f.failIPs[ip] {
			// Raw driver text is deliberately sensitive-looking: it must never
			// be forwarded to the server control plane.
			out = append(out, miner.RefreshTargetResult{IP: ip, OK: false, Message: "raw-driver-secret-xyz"})
			continue
		}
		for i := range f.state.Miners {
			if f.state.Miners[i].IP == ip {
				f.state.Miners[i].LastSuccessTs = time.Now().UnixMilli()
				out = append(out, miner.RefreshTargetResult{IP: ip, OK: true})
				break
			}
		}
	}
	return out
}

func (f *fakeControlFleet) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type controlE2EAPI struct {
	t       *testing.T
	handler http.Handler
	token   string
}

func (a *controlE2EAPI) call(method, path string, body any, idem string) *httptest.ResponseRecorder {
	a.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, path, reader)
	r.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		r.Header.Set("Idempotency-Key", idem)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, r)
	return rec
}

func (a *controlE2EAPI) decode(rec *httptest.ResponseRecorder, dst any) {
	a.t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		a.t.Fatalf("decode API response: %v body=%s", err, rec.Body.String())
	}
}

// TestStageAControlAgentEncryptedMuxEndToEnd runs the real server control
// plane and ControlAgent through a loopback ATTP/Mux tunnel. Only synthetic
// ledger entries and an in-memory refresh executor are used.
func TestStageAControlAgentEncryptedMuxEndToEnd(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "fleet-control")
	srvCfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	port := controlFreePort(t)
	srvCfg.Lock()
	srvCfg.Web.BasePath = "/"
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = port
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.ObfsPadding = true
	srvCfg.Tunnel.Compress = false
	srvCfg.Rules = nil
	psk := srvCfg.Tunnel.PSK
	jwtSecret := srvCfg.Web.JWTSecret
	adminUser := srvCfg.Web.Username
	srvCfg.Unlock()
	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(dir, "s.crt"), filepath.Join(dir, "s.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	srvLog := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(srvCfg, srvLog, cert)
	defer mgr.Shutdown()
	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	if err := ts.FleetControlHub().SetStoreDir(storeDir); err != nil {
		t.Fatalf("set fleet store: %v", err)
	}
	if err := ts.Restart(); err != nil {
		t.Fatalf("start encrypted server: %v", err)
	}
	panel := server.NewPanelServer(srvCfg, mgr, ts, srvLog, cert, "e2e-test")
	apiSrv := httptest.NewServer(panel.BuildHTTPServer().Handler)
	defer apiSrv.Close()
	api := &controlE2EAPI{
		t: t, handler: apiSrv.Config.Handler,
		token: atcrypto.SignSession(jwtSecret, adminUser, time.Hour),
	}

	// Unauthenticated access must remain rejected by the existing panel session gate.
	unauth := httptest.NewRecorder()
	apiSrv.Config.Handler.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, apiSrv.URL+"/api/fleet-control/overview", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated fleet API status=%d body=%s", unauth.Code, unauth.Body.String())
	}

	rec := api.call(http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "合成试验站点", "ttl_sec": 120}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("issue enrollment token status=%d body=%s", rec.Code, rec.Body.String())
	}
	var tokenResp struct {
		OK          bool   `json:"ok"`
		Token       string `json:"token"`
		SiteID      string `json:"site_id"`
		ExpiresAtTs int64  `json:"expires_at_ts"`
	}
	api.decode(rec, &tokenResp)
	if !tokenResp.OK || tokenResp.Token == "" || tokenResp.SiteID == "" || tokenResp.ExpiresAtTs <= time.Now().UnixMilli() {
		t.Fatalf("bad enrollment token response: %+v", tokenResp)
	}

	cliCfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = "127.0.0.1:" + controlItoa(port)
	cliCfg.PSK = psk
	cliCfg.Cipher = "aes-256-gcm"
	cliCfg.Transport = "tcp"
	cliCfg.SNI = ""
	cliCfg.ObfsPadding = true
	cliCfg.Compress = false
	cliCfg.MuxEnabled = true
	cliCfg.MuxConns = 1
	cliCfg.SiteID = "line-e2e"
	cliCfg.Unlock()
	cliLog := proxy.NewLogBuffer(100)
	eng := NewEngine(cliCfg, cliLog)
	defer eng.Shutdown()

	fake := &fakeControlFleet{failIPs: map[string]bool{"192.0.2.11": true}}
	now := time.Now().UnixMilli()
	fake.state.Miners = []miner.MinerSnapshot{
		{IP: "192.0.2.10", MAC: "02:00:00:00:00:10", Brand: "antminer", Model: "S21", Firmware: "fixture", Status: "online", HashrateGHS: 200000, PowerWatts: 3500, CanWrite: true, UpdatedAtTs: now, LastSuccessTs: now},
		{IP: "192.0.2.11", MAC: "02:00:00:00:00:11", Brand: "whatsminer", Model: "M63", Firmware: "fixture", Status: "online", HashrateGHS: 190000, PowerWatts: 3400, CanWrite: true, UpdatedAtTs: now, LastSuccessTs: now},
	}
	fake.state.Summary.Total = 2

	agent := NewControlAgent(eng, nil, cliLog, "1.7.0-test", dir)
	agent.fleet = fake
	if st := agent.Status(); st.RemoteEnabled || st.Enrolled || st.Ready {
		t.Fatalf("default control status must be disabled/unenrolled: %+v", st)
	}
	if err := agent.SetEnabled(true); err == nil {
		t.Fatal("enabling before enrollment must fail")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.Enroll(ctx, tokenResp.Token); err != nil {
		cancel()
		t.Fatalf("encrypted enroll failed: %v", err)
	}
	cancel()
	st := agent.Status()
	if !st.Enrolled || !st.Ready || st.RemoteEnabled || st.AgentID == "" || st.ServerID == "" {
		t.Fatalf("post-enroll status unexpected: %+v", st)
	}
	credRaw, err := os.ReadFile(filepath.Join(dir, "control-agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(credRaw), tokenResp.Token) {
		t.Fatal("client credential file persisted the plaintext enrollment token")
	}
	if strings.Contains(string(credRaw), psk) {
		t.Fatal("client credential file persisted the shared PSK")
	}
	if err := agent.SetEnabled(true); err != nil {
		t.Fatalf("local enable failed: %v", err)
	}
	if !agent.Status().RemoteEnabled {
		t.Fatal("local enable did not take effect")
	}

	// First poll is a heartbeat + allowlisted inventory sync without any task.
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("first sync failed: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/miners?sort=ip&order=asc", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list miners status=%d body=%s", rec.Code, rec.Body.String())
	}
	var minersResp struct {
		OK     bool             `json:"ok"`
		Total  int              `json:"total"`
		Miners []map[string]any `json:"miners"`
	}
	api.decode(rec, &minersResp)
	if !minersResp.OK || minersResp.Total != 2 || len(minersResp.Miners) != 2 {
		t.Fatalf("inventory not aggregated: %+v body=%s", minersResp, rec.Body.String())
	}
	for _, forbidden := range []string{"pools", "pass", "worker_suffix", "wallet"} {
		if strings.Contains(strings.ToLower(rec.Body.String()), `"`+forbidden+`"`) {
			t.Fatalf("inventory API leaked forbidden field %q: %s", forbidden, rec.Body.String())
		}
	}
	ov, err := ts.FleetControlHub().Overview(time.Now().UnixMilli())
	if err != nil || ov.Summary.Agents != 1 || ov.Summary.OnlineAgents != 1 || ov.Summary.Miners != 2 {
		t.Fatalf("server overview unexpected: err=%v ov=%+v", err, ov)
	}
	agentID := st.AgentID

	preflight := map[string]any{"agent_id": agentID, "action": "refresh", "targets": []string{"192.0.2.10", "192.0.2.11"}}
	rec = api.call(http.MethodPost, "/api/fleet-control/operations/preflight", preflight, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pfResp struct {
		OK        bool `json:"ok"`
		Preflight struct {
			Eligible        bool `json:"eligible"`
			EligibleTargets int  `json:"eligible_targets"`
			Total           int  `json:"total"`
		} `json:"preflight"`
	}
	api.decode(rec, &pfResp)
	if !pfResp.OK || !pfResp.Preflight.Eligible || pfResp.Preflight.EligibleTargets != 2 || pfResp.Preflight.Total != 2 {
		t.Fatalf("preflight unexpected: %+v body=%s", pfResp, rec.Body.String())
	}
	// Unsupported actions must be rejected at the server boundary.
	for _, action := range []string{"firmware_update", "set_farm_leds", "exec_shell"} {
		bad := map[string]any{"agent_id": agentID, "action": action, "targets": []string{"192.0.2.10"}}
		rec = api.call(http.MethodPost, "/api/fleet-control/operations", bad, "idem-unsupported-"+action)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "unsupported_action") {
			t.Fatalf("action %s should be rejected, got %d %s", action, rec.Code, rec.Body.String())
		}
	}

	idem := "stagea-e2e-refresh-0001"
	createBody := map[string]any{"agent_id": agentID, "action": "refresh", "targets": []string{"192.0.2.10", "192.0.2.11"}}
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", createBody, idem)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create refresh status=%d body=%s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		OK        bool `json:"ok"`
		Replayed  bool `json:"replayed"`
		Operation struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"operation"`
	}
	api.decode(rec, &createResp)
	if !createResp.OK || createResp.Replayed || createResp.Operation.ID == "" || createResp.Operation.State != "queued" {
		t.Fatalf("created operation unexpected: %+v", createResp)
	}
	opID := createResp.Operation.ID
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", createBody, idem)
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent retry status=%d body=%s", rec.Code, rec.Body.String())
	}
	var replayResp struct {
		Replayed  bool `json:"replayed"`
		Operation struct {
			ID string `json:"id"`
		} `json:"operation"`
	}
	api.decode(rec, &replayResp)
	if !replayResp.Replayed || replayResp.Operation.ID != opID {
		t.Fatalf("idempotent retry returned different operation: %+v", replayResp)
	}

	// RunOnce picks up the queued refresh, persists running, executes once,
	// derives partial, persists the result and clears the local receipt on ACK.
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("task RunOnce failed: %v", err)
	}
	cancel()
	if fake.callCount() != 1 {
		t.Fatalf("RefreshIPsDetailed call count=%d want 1", fake.callCount())
	}
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+opID, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get operation status=%d body=%s", rec.Code, rec.Body.String())
	}
	var opResp struct {
		OK        bool `json:"ok"`
		Operation struct {
			ID      string `json:"id"`
			State   string `json:"state"`
			Summary struct {
				Total  int `json:"total"`
				OK     int `json:"ok"`
				Failed int `json:"failed"`
			} `json:"summary"`
			Results []map[string]any `json:"results"`
		} `json:"operation"`
	}
	api.decode(rec, &opResp)
	if !opResp.OK || opResp.Operation.ID != opID || opResp.Operation.State != "partial" ||
		opResp.Operation.Summary.Total != 2 || opResp.Operation.Summary.OK != 1 || opResp.Operation.Summary.Failed != 1 {
		t.Fatalf("operation result unexpected: %+v body=%s", opResp, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "raw-driver-secret") {
		t.Fatal("raw driver failure text leaked into operation API")
	}
	recAudit := api.call(http.MethodGet, "/api/fleet-control/audit?limit=100", nil, "")
	if recAudit.Code != http.StatusOK || strings.Contains(recAudit.Body.String(), "raw-driver-secret") ||
		strings.Contains(recAudit.Body.String(), tokenResp.Token) {
		t.Fatalf("audit was unsafe or unavailable: status=%d body=%s", recAudit.Code, recAudit.Body.String())
	}
	if st := agent.Status(); st.PendingLocalReceipts != 0 {
		t.Fatalf("local ACKed receipt was not cleared: %+v", st)
	}

	// ---- Stage B: low-risk blink, medium power confirmation, high-risk reboot ----
	type opView struct {
		ID      string `json:"id"`
		Action  string `json:"action"`
		State   string `json:"state"`
		Summary struct {
			Total  int `json:"total"`
			OK     int `json:"ok"`
			Failed int `json:"failed"`
		} `json:"summary"`
	}
	decodeOperation := func(rec *httptest.ResponseRecorder) opView {
		var wrap struct {
			OK        bool   `json:"ok"`
			Replayed  bool   `json:"replayed"`
			Operation opView `json:"operation"`
		}
		api.decode(rec, &wrap)
		return wrap.Operation
	}
	fake.mu.Lock()
	fake.failIPs = map[string]bool{}
	fake.mu.Unlock()
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "blink_on", "targets": []string{"192.0.2.10", "192.0.2.11"},
	}, "stageb-blink-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create blink status=%d body=%s", rec.Code, rec.Body.String())
	}
	blinkOp := decodeOperation(rec)
	if blinkOp.State != "queued" || blinkOp.Action != "blink_on" {
		t.Fatalf("blink should be queued without phrase: %+v", blinkOp)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("blink RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+blinkOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 2 || got.Summary.Total != 2 {
		t.Fatalf("blink result unexpected: %+v body=%s", got, rec.Body.String())
	}
	if fake.batchCallCount() != 1 {
		t.Fatalf("blink batch call count=%d", fake.batchCallCount())
	}

	// Power is medium risk: queued directly without a typed phrase; UI keeps
	// the normal button confirmation and the server keeps the maintenance gate.
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "power_low", "targets": []string{"192.0.2.10", "192.0.2.11"},
	}, "stageb-power-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create power status=%d body=%s", rec.Code, rec.Body.String())
	}
	powerOp := decodeOperation(rec)
	if powerOp.State != "queued" {
		t.Fatalf("power should be queued directly without phrase: %+v", powerOp)
	}
	fake.mu.Lock()
	fake.failIPs = map[string]bool{"192.0.2.11": true}
	fake.mu.Unlock()
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("power RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+powerOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "partial" || got.Summary.OK != 1 || got.Summary.Failed != 1 {
		t.Fatalf("power partial result unexpected: %+v body=%s", got, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "raw-batch-driver-secret") {
		t.Fatal("raw batch driver failure text leaked")
	}

	// Reboot is queued directly without a typed phrase and runs once.
	fake.mu.Lock()
	fake.failIPs = map[string]bool{}
	fake.mu.Unlock()
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "reboot", "targets": []string{"192.0.2.10", "192.0.2.11"},
	}, "stageb-reboot-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create reboot status=%d body=%s", rec.Code, rec.Body.String())
	}
	rebootOp := decodeOperation(rec)
	if rebootOp.State != "queued" {
		t.Fatalf("reboot should be queued directly: %+v", rebootOp)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("reboot RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+rebootOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 2 {
		t.Fatalf("reboot result unexpected: %+v body=%s", got, rec.Body.String())
	}
	callsAfterReboot := fake.batchCallCount()
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("post-reboot idle sync: %v", err)
	}
	cancel()
	if fake.batchCallCount() != callsAfterReboot {
		t.Fatalf("completed reboot was executed again: calls %d -> %d", callsAfterReboot, fake.batchCallCount())
	}
	if callsAfterReboot != 3 {
		t.Fatalf("expected blink/power/reboot batch calls total 3, got %d", callsAfterReboot)
	}
	// Stage C: local ledger tag is metadata only and works for read-only brands.
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "tag", "targets": []string{"192.0.2.10"},
		"params": map[string]any{"tag": "A区-01"},
	}, "stagec-tag-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tag status=%d body=%s", rec.Code, rec.Body.String())
	}
	tagOp := decodeOperation(rec)
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("tag RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+tagOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 1 {
		t.Fatalf("tag result unexpected: %+v body=%s", got, rec.Body.String())
	}
	fake.mu.Lock()
	tag := fake.state.Miners[0].Tag
	fake.mu.Unlock()
	if tag != "A区-01" {
		t.Fatalf("tag not applied to local ledger: %q", tag)
	}
	// Stage C: custom pool payload is decrypted only for dispatch, executed
	// locally, and never echoed in the operation view.
	poolSecret := "E2E-POOL-SECRET-XYZ"
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "set_pools", "targets": []string{"192.0.2.10", "192.0.2.11"},
		"params": map[string]any{"pools": []map[string]any{{
			"url": "stratum+tcp://pool.example:3333", "user_template": "wallet.{ip3}", "pass": poolSecret,
		}}},
	}, "stagec-pools-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create custom pools status=%d body=%s", rec.Code, rec.Body.String())
	}
	poolOp := decodeOperation(rec)
	if poolOp.State != "queued" {
		t.Fatalf("custom pools should be queued directly: %+v", poolOp)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("pools RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+poolOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 2 {
		t.Fatalf("custom pools result unexpected: %+v body=%s", got, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), poolSecret) {
		t.Fatal("pool password leaked in operation API view")
	}
	fake.mu.Lock()
	poolCalls := len(fake.poolCalls)
	lastPool := strings.Join(fake.poolCalls[len(fake.poolCalls)-1], ",")
	fake.mu.Unlock()
	if poolCalls != 1 || !strings.Contains(lastPool, poolSecret) || !strings.Contains(lastPool, "wallet.{ip3}") {
		t.Fatalf("custom pools did not reach local executor: calls=%d data=%q", poolCalls, lastPool)
	}
	// Local pool template: server sees only ID/name; credentials stay local.
	savedTpl, err := agent.SavePoolTemplate(fleetcontrol.PoolTemplate{Name: "E2E 本地模板", Pools: []fleetcontrol.PoolSlot{{
		URL: "stratum+tcp://template.example:4444", UserTemplate: "template-wallet.{ip3}", Pass: "TEMPLATE-LOCAL-PASS",
	}}})
	if err != nil {
		t.Fatalf("save local pool template: %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("template sync RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/agents", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), savedTpl.ID) || strings.Contains(rec.Body.String(), "TEMPLATE-LOCAL-PASS") {
		t.Fatalf("template summary API unexpected: %s", rec.Body.String())
	}
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "set_pools", "targets": []string{"192.0.2.10"},
		"params": map[string]any{"template_id": savedTpl.ID},
	}, "stagec-pools-template-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create template pools status=%d body=%s", rec.Code, rec.Body.String())
	}
	tplOp := decodeOperation(rec)
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("template pools RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+tplOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 1 {
		t.Fatalf("template pools result unexpected: %+v body=%s", got, rec.Body.String())
	}
	fake.mu.Lock()
	lastPool = strings.Join(fake.poolCalls[len(fake.poolCalls)-1], ",")
	fake.mu.Unlock()
	if !strings.Contains(lastPool, "template.example:4444") || !strings.Contains(lastPool, "TEMPLATE-LOCAL-PASS") {
		t.Fatalf("template credentials did not reach local executor: %q", lastPool)
	}
	// Stage C: network writes require both server switch and local switch.
	hub := ts.FleetControlHub()
	hub.SetNetworkControlEnabled(true)
	if err := agent.SetAllowRemoteNetwork(true); err != nil {
		t.Fatalf("set local network switch: %v", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("network inventory sync: %v", err)
	}
	cancel()
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "set_network", "targets": []string{"192.0.2.10", "192.0.2.11"},
		"params":              map[string]any{"mode": "dhcp", "hostname": "e2e-miner"},
		"confirmation_phrase": "确认修改网络 2 台", "acknowledge_risk": true,
	}, "stagec-network-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create network status=%d body=%s", rec.Code, rec.Body.String())
	}
	networkOp := decodeOperation(rec)
	if networkOp.State != "queued" {
		t.Fatalf("network confirmed should be queued: %+v", networkOp)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("network RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+networkOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 2 {
		t.Fatalf("network result unexpected: %+v body=%s", got, rec.Body.String())
	}
	fake.mu.Lock()
	networkCalls := fake.networkCalls
	fake.mu.Unlock()
	if networkCalls != 1 {
		t.Fatalf("network local executor calls=%d", networkCalls)
	}
	// Stage C: targetless scan and single-target diagnostic package.
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "scan", "targets": []string{}, "params": map[string]any{"subnets": []string{"192.168.50.0/24"}},
	}, "stagec-scan-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create scan status=%d body=%s", rec.Code, rec.Body.String())
	}
	scanOp := decodeOperation(rec)
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("scan RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+scanOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 1 {
		t.Fatalf("scan result unexpected: %+v body=%s", got, rec.Body.String())
	}
	fake.mu.Lock()
	scanCalls := len(fake.scanCalls)
	fake.mu.Unlock()
	if scanCalls != 1 {
		t.Fatalf("scan local executor calls=%d", scanCalls)
	}
	rec = api.call(http.MethodPost, "/api/fleet-control/operations", map[string]any{
		"agent_id": agentID, "action": "diag", "targets": []string{"192.0.2.10"}, "params": map[string]any{"symptom": "算力下降"},
	}, "stagec-diag-e2e-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create diag status=%d body=%s", rec.Code, rec.Body.String())
	}
	diagOp := decodeOperation(rec)
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := agent.RunOnce(ctx); err != nil {
		cancel()
		t.Fatalf("diag RunOnce: %v", err)
	}
	cancel()
	rec = api.call(http.MethodGet, "/api/fleet-control/operations/"+diagOp.ID, nil, "")
	if got := decodeOperation(rec); got.State != "succeeded" || got.Summary.OK != 1 {
		t.Fatalf("diag result unexpected: %+v body=%s", got, rec.Body.String())
	}
	fake.mu.Lock()
	diagCalls := len(fake.diagCalls)
	fake.mu.Unlock()
	if diagCalls != 1 {
		t.Fatalf("diag local executor calls=%d", diagCalls)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "control-artifacts", "diag-"+diagOp.ID+"-*.zip")); len(matches) != 1 {
		t.Fatalf("diagnostic artifact not saved locally: %v", matches)
	}

	// The original v1.6.17 fault reporter must continue to work alongside the
	// new dispatcher and new ControlAgent.
	faultReporter := NewFaultReporter(eng, nil, cliLog, "1.7.0-test")
	ctx, cancel = context.WithTimeout(context.Background(), 8*time.Second)
	if err := faultReporter.SyncOnce(ctx); err != nil {
		cancel()
		t.Fatalf("legacy fault reporting broke alongside ControlAgent: %v", err)
	}
	cancel()
	if fo := ts.FaultHub().Overview(time.Now().UnixMilli()); fo.Summary.Agents != 1 {
		t.Fatalf("fault hub did not receive legacy snapshot: %+v", fo.Summary)
	}

	// A fresh hub loading the same store recovers agents, inventory and the
	// operation result after process restart.
	restarted := server.NewFleetControlHub()
	if err := restarted.SetStoreDir(storeDir); err != nil {
		t.Fatalf("reload fleet store: %v", err)
	}
	if got, err := restarted.GetOperation(opID, time.Now().UnixMilli()); err != nil || got.State != "partial" || got.Summary.OK != 1 || got.Summary.Failed != 1 {
		t.Fatalf("operation not recovered after restart: op=%+v err=%v", got, err)
	}
	if ov2, err := restarted.Overview(time.Now().UnixMilli()); err != nil || ov2.Summary.Agents != 1 || ov2.Summary.Miners != 2 {
		t.Fatalf("state not recovered after restart: ov=%+v err=%v", ov2, err)
	}
}

func controlItoa(n uint16) string {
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
