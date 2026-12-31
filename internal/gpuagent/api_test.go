package gpuagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/gpucontrol"
)

func TestLANAuthSourcePolicyAndReplay(t *testing.T) {
	env := newTestAgent(t, nil, Options{})

	// Unsigned request rejected.
	resp, err := http.Get(env.server.URL + "/v1/hello")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !bytes.Contains(raw, []byte(`"unauthorized"`)) {
		t.Fatalf("unsigned request status=%d body=%s", resp.StatusCode, raw)
	}
	if sig := resp.Header.Get(gpucontrol.LANHeaderResponseSignature); sig != "" {
		t.Fatal("unsigned request should not get a signed response without nonce")
	}

	// Bad signature rejected, signed response verifies.
	nonce := randomNonce()
	ts := testNow.Unix()
	req, _ := http.NewRequest(http.MethodGet, env.server.URL+"/v1/hello", nil)
	req.Header.Set(gpucontrol.LANHeaderTimestamp, jsonInt(ts))
	req.Header.Set(gpucontrol.LANHeaderNonce, nonce)
	req.Header.Set(gpucontrol.LANHeaderSignature, strings.Repeat("0", 64))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad signature status=%d", resp.StatusCode)
	}
	if err := gpucontrol.VerifyLANResponse([]byte(env.token), nonce, resp.StatusCode, raw, resp.Header.Get(gpucontrol.LANHeaderResponseSignature)); err != nil {
		t.Fatalf("bad-signature response not signed properly: %v", err)
	}

	// Valid signed request.
	okRes := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/hello", nil, testNow)
	if okRes.status != http.StatusOK || !okRes.resp.OK || okRes.resp.Hello == nil {
		t.Fatalf("valid hello failed: %+v", okRes)
	}

	// Replay same nonce rejected.
	replayNonce := randomNonce()
	first := doSignedRequestRaw(t, env.server.URL, env.token, http.MethodGet, "/v1/hello", nil, testNow, replayNonce)
	if first.status != http.StatusOK {
		t.Fatalf("first request status=%d", first.status)
	}
	second := doSignedRequestRaw(t, env.server.URL, env.token, http.MethodGet, "/v1/hello", nil, testNow, replayNonce)
	if second.status != http.StatusUnauthorized || second.resp.ErrorCode != "nonce_replayed" {
		t.Fatalf("replay accepted: %+v", second)
	}

	// Expired timestamp rejected.
	expired := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/hello", nil, testNow.Add(-61*time.Second))
	if expired.status != http.StatusUnauthorized || expired.resp.ErrorCode != "request_expired" {
		t.Fatalf("expired request: %+v", expired)
	}

	// Tampered body with signature for another body rejected.
	tamperNonce := randomNonce()
	goodBody := []byte(`{"delay_sec":10}`)
	tamperedBody := []byte(`{"delay_sec":20}`)
	req, _ = http.NewRequest(http.MethodPost, env.server.URL+"/v1/host/reboot", bytes.NewReader(tamperedBody))
	req.Header.Set(gpucontrol.LANHeaderTimestamp, jsonInt(ts))
	req.Header.Set(gpucontrol.LANHeaderNonce, tamperNonce)
	req.Header.Set(gpucontrol.LANHeaderSignature, gpucontrol.SignLANRequest([]byte(env.token), http.MethodPost, "/v1/host/reboot", ts, tamperNonce, goodBody))
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tampered body status=%d body=%s", resp.StatusCode, raw)
	}

	// Oversized body rejected.
	huge := bytes.Repeat([]byte("a"), MaxLANBody+1)
	tooBig := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/host/reboot", huge, testNow)
	if tooBig.status != http.StatusRequestEntityTooLarge || tooBig.resp.ErrorCode != "body_too_large" {
		t.Fatalf("oversized body: %+v", tooBig)
	}

	// Source address outside allowed CIDRs rejected before authentication.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "http://x/v1/hello", nil)
	r.RemoteAddr = "8.8.8.8:12345"
	env.agent.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "source_not_allowed") {
		t.Fatalf("source policy failed: %d %s", w.Code, w.Body.String())
	}

	// Unknown route signed -> 404 not_found.
	nf := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/nope", nil, testNow)
	if nf.status != http.StatusNotFound || nf.resp.ErrorCode != "not_found" {
		t.Fatalf("unknown route: %+v", nf)
	}
}

func TestHelloAndInventory(t *testing.T) {
	f2 := 62.0
	temp := &f2
	devices := []gpucontrol.GPUDevice{{
		DeviceID: "nvidia:0", Vendor: "NVIDIA", Model: "RTX 4070", VRAMMB: 12288, TempC: temp,
		TuningCaps: gpucontrol.TuningCapabilities{
			PowerLimit: &gpucontrol.TuningRange{Supported: true, Min: 100, Max: 250, Step: 1, Backend: "fake-be"},
			Reset:      true,
		},
	}}
	hashrate := 1234.5
	accepted := int64(10)
	rejected := int64(2)
	api := fakeAPI{fn: func() MinerTelemetry {
		return MinerTelemetry{
			APIOK: true, Active: false, Algorithm: "rx/0", HashrateHS: &hashrate,
			AcceptedShares: &accepted, RejectedShares: &rejected, UptimeSec: 9999,
			PoolSummary: &gpucontrol.PoolSummary{PoolCount: 2, PoolHostMasked: "p***.example.com", ActivePoolIndex: 1},
		}
	}}
	env := newTestAgent(t, func(c *AgentConfig) {
		c.AllowTuning = true
		c.TuningGuards.AllowedDevices = []string{"nvidia:0"}
	}, Options{
		Backends: []TuningBackend{&fakeBackend{name: "fake-be", devices: devices}},
		APIFor:   func(mc MinerConfig, d time.Duration) MinerAPI { return api },
	})
	env.procs.setRunning("xmrig-main", true)

	hello := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/hello", nil, testNow)
	if hello.status != http.StatusOK || !hello.resp.OK || hello.resp.Hello == nil {
		t.Fatalf("hello: %+v", hello)
	}
	h := hello.resp.Hello
	if h.HostID != env.agent.HostID() || !gpucontrol.ValidHostID(h.HostID) || h.Hostname != "RIG-A" || h.DisplayName != "Rig A" ||
		h.AgentVersion != "2.0.0-test" || !h.Capabilities.MinerControl || !h.Capabilities.TemplateApply ||
		h.Capabilities.HostReboot || !h.Capabilities.Tuning || len(h.Miners) != 1 || h.Miners[0] != "xmrig-main" {
		t.Fatalf("hello fields: %+v", h)
	}

	inv := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/inventory", nil, testNow)
	if inv.status != http.StatusOK || !inv.resp.OK || inv.resp.Inventory == nil {
		t.Fatalf("inventory: %+v", inv)
	}
	snap := inv.resp.Inventory
	if snap.CapturedAtTs != testNow.Unix() || len(snap.Hosts) != 1 {
		t.Fatalf("snapshot metadata: %+v", snap)
	}
	host := snap.Hosts[0]
	if host.HostID != env.agent.HostID() || host.Hostname != "RIG-A" || host.OSVersion != "windows/amd64" ||
		host.UptimeSec != 3600 || host.MemTotalMB != 32768 || host.MemUsedMB != 8192 || !host.Online ||
		host.LastSeenTs != testNow.Unix() || host.AgentVersion != "2.0.0-test" {
		t.Fatalf("host fields: %+v", host)
	}
	if !host.Capabilities.MinerControl || !host.Capabilities.TemplateApply || host.Capabilities.HostReboot ||
		!host.Capabilities.Tuning || len(host.Capabilities.TuningBackends) != 1 || host.Capabilities.TuningBackends[0] != "fake-be" {
		t.Fatalf("host caps: %+v", host.Capabilities)
	}
	if len(host.GPUs) != 1 || host.GPUs[0].DeviceID != "nvidia:0" || host.GPUs[0].Model != "RTX 4070" || host.GPUs[0].TempC == nil || *host.GPUs[0].TempC != 62 {
		t.Fatalf("gpus: %+v", host.GPUs)
	}
	if len(host.Miners) != 1 {
		t.Fatalf("miners: %+v", host.Miners)
	}
	m := host.Miners[0]
	if m.MinerID != "xmrig-main" || m.Kind != gpucontrol.MinerKindXMRig || !m.Running || m.PID != 100 || m.UptimeSec != 120 ||
		m.Algorithm != "rx/0" || m.HashrateHS == nil || *m.HashrateHS != 1234.5 || m.AcceptedShares == nil || *m.AcceptedShares != 10 ||
		m.RejectedShares == nil || *m.RejectedShares != 2 || m.PoolSummary == nil || m.PoolSummary.PoolHostMasked != "p***.example.com" ||
		!m.APIOK || m.LastErrorCode != "" || m.ActiveTemplateID != "" {
		t.Fatalf("miner instance: %+v", m)
	}
	if strings.Contains(string(inv.body), "secret") {
		t.Fatalf("inventory leaks secret: %s", inv.body)
	}
}

func TestInventoryAPIFailureAndTuningDisabled(t *testing.T) {
	env := newTestAgent(t, nil, Options{
		APIFor: func(mc MinerConfig, d time.Duration) MinerAPI {
			return fakeAPI{fn: func() MinerTelemetry { return MinerTelemetry{APIOK: false, ErrorCode: "api_timeout"} }}
		},
	})
	inv := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/inventory", nil, testNow)
	host := inv.resp.Inventory.Hosts[0]
	if len(host.GPUs) != 0 || host.Capabilities.Tuning || len(host.Capabilities.TuningBackends) != 0 {
		t.Fatalf("no tuning backend expected: %+v", host)
	}
	m := host.Miners[0]
	if m.Running || m.APIOK || m.LastErrorCode != "api_timeout" {
		t.Fatalf("miner failure telemetry: %+v", m)
	}
}

func TestMinerActions(t *testing.T) {
	env := newTestAgent(t, nil, Options{})
	call := func(minerID, action string) gpucontrol.LANResponse {
		path := "/v1/miners/" + minerID + "/" + action
		res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, path, nil, testNow)
		if res.status != http.StatusOK || !res.resp.OK || res.resp.Result == nil {
			t.Fatalf("%s %s unexpected response: %+v", minerID, action, res)
		}
		return res.resp
	}
	if r := call("xmrig-main", "start"); r.Result.Status != gpucontrol.ResultOK || r.Result.Code != "started" {
		t.Fatalf("start: %+v", r.Result)
	}
	if r := call("xmrig-main", "start"); r.Result.Status != gpucontrol.ResultFailed || r.Result.Code != "already_running" {
		t.Fatalf("start again: %+v", r.Result)
	}
	if r := call("xmrig-main", "stop"); r.Result.Status != gpucontrol.ResultOK || r.Result.Code != "stopped" {
		t.Fatalf("stop: %+v", r.Result)
	}
	if r := call("xmrig-main", "stop"); r.Result.Status != gpucontrol.ResultFailed || r.Result.Code != "not_running" {
		t.Fatalf("stop again: %+v", r.Result)
	}
	if r := call("xmrig-main", "restart"); r.Result.Status != gpucontrol.ResultOK || r.Result.Code != "restarted" {
		t.Fatalf("restart from stopped: %+v", r.Result)
	}
	if r := call("xmrig-main", "restart"); r.Result.Status != gpucontrol.ResultOK || r.Result.Code != "restarted" {
		t.Fatalf("restart from running: %+v", r.Result)
	}
	calls := env.procs.Calls()
	if len(calls) < 5 || calls[len(calls)-2] != "stop:xmrig-main" || calls[len(calls)-1] != "start:xmrig-main" {
		t.Fatalf("restart call order: %+v", calls)
	}
	if r := call("unknown-miner", "start"); r.Result.Status != gpucontrol.ResultFailed || r.Result.Code != "miner_not_found" {
		t.Fatalf("unknown miner: %+v", r.Result)
	}

	// External process cannot be stopped/restarted by the Agent.
	env.procs.setRunning("xmrig-main", false)
	env.procs.mu.Lock()
	env.procs.external["xmrig-main"] = true
	env.procs.mu.Unlock()
	if r := call("xmrig-main", "stop"); r.Result.Code != "external_process" {
		t.Fatalf("external stop: %+v", r.Result)
	}
	if r := call("xmrig-main", "start"); r.Result.Code != "already_running" {
		t.Fatalf("external start: %+v", r.Result)
	}
	if r := call("xmrig-main", "restart"); r.Result.Code != "external_process" {
		t.Fatalf("external restart: %+v", r.Result)
	}
	env.procs.mu.Lock()
	delete(env.procs.external, "xmrig-main")
	env.procs.mu.Unlock()

	// Simulated start/stop failures surface explicit codes and underlying detail.
	env.procs.startErr = errors.New("boom")
	if r := call("xmrig-main", "start"); r.Result.Code != "start_failed" || !strings.Contains(r.Result.Message, "boom") {
		t.Fatalf("start failure: %+v", r.Result)
	}
	env.procs.startErr = nil
	env.procs.setRunning("xmrig-main", true)
	env.procs.stopErr = errors.New("boom")
	if r := call("xmrig-main", "stop"); r.Result.Code != "stop_failed" {
		t.Fatalf("stop failure: %+v", r.Result)
	}
	env.procs.stopErr = nil
}

func TestHostRebootGateAndCommand(t *testing.T) {
	body, _ := json.Marshal(gpucontrol.LANRebootRequest{DelaySec: 15})
	envOff := newTestAgent(t, nil, Options{})
	res := doSignedRequest(t, envOff.server.URL, envOff.token, http.MethodPost, "/v1/host/reboot", body, testNow)
	if res.status != http.StatusForbidden || res.resp.OK || res.resp.ErrorCode != "host_reboot_disabled" {
		t.Fatalf("reboot gate off: %+v", res)
	}
	if len(envOff.runner.Calls()) != 0 {
		t.Fatalf("command executed while gate disabled: %+v", envOff.runner.Calls())
	}

	envOn := newTestAgent(t, func(c *AgentConfig) { c.AllowHostReboot = true }, Options{})
	envOn.runner.fn = func(ctx context.Context, name string, args []string) (string, string, error) {
		return "ok", "", nil
	}
	res = doSignedRequest(t, envOn.server.URL, envOn.token, http.MethodPost, "/v1/host/reboot", body, testNow)
	if res.status != http.StatusOK || !res.resp.OK || res.resp.Result == nil ||
		res.resp.Result.Status != gpucontrol.ResultOK || res.resp.Result.Code != "reboot_scheduled" ||
		!strings.Contains(res.resp.Result.Message, "15") {
		t.Fatalf("reboot allowed: %+v", res)
	}
	calls := envOn.runner.Calls()
	if len(calls) != 1 || strings.Join(calls[0], " ") != "shutdown.exe /r /t 15 /f" {
		t.Fatalf("reboot command args: %+v", calls)
	}

	// Default delay when omitted (0) is the configured 10 seconds.
	zero := doSignedRequest(t, envOn.server.URL, envOn.token, http.MethodPost, "/v1/host/reboot", []byte(`{}`), testNow)
	if zero.resp.Result == nil || zero.resp.Result.Status != gpucontrol.ResultOK {
		t.Fatalf("default delay: %+v", zero)
	}
	calls = envOn.runner.Calls()
	if strings.Join(calls[len(calls)-1], " ") != "shutdown.exe /r /t 10 /f" {
		t.Fatalf("default delay args: %+v", calls[len(calls)-1])
	}

	// Out of range delay rejected.
	bad := doSignedRequest(t, envOn.server.URL, envOn.token, http.MethodPost, "/v1/host/reboot", []byte(`{"delay_sec":61}`), testNow)
	if bad.status != http.StatusBadRequest || bad.resp.OK || bad.resp.ErrorCode != "invalid_params" {
		t.Fatalf("bad delay: %+v", bad)
	}

	// Command failure surfaces as failed result.
	envOn.runner.fn = func(ctx context.Context, name string, args []string) (string, string, error) {
		return "", "", errors.New("simulated failure")
	}
	failRes := doSignedRequest(t, envOn.server.URL, envOn.token, http.MethodPost, "/v1/host/reboot", body, testNow)
	if failRes.status != http.StatusOK || !failRes.resp.OK || failRes.resp.Result == nil || failRes.resp.Result.Code != "reboot_failed" {
		t.Fatalf("reboot failure: %+v", failRes)
	}
}

func sampleXMRigTemplate(id, name, wallet, pass string) gpucontrol.MinerTemplate {
	return gpucontrol.MinerTemplate{
		TemplateID: id, Name: name, MinerKind: gpucontrol.MinerKindXMRig, Coin: "XMR", Algo: "rx/0", GPUBackend: "cuda",
		Pools: []gpucontrol.TemplatePool{{URL: "stratum+tcp://pool.example.com:3333", User: wallet, Pass: pass}},
	}
}

func applyTemplateReq(t *testing.T, token string, tpl gpucontrol.MinerTemplate) []byte {
	t.Helper()
	sealed, err := gpucontrol.MarshalTemplateSealed([]byte(token), tpl)
	if err != nil {
		t.Fatalf("seal template: %v", err)
	}
	raw, _ := json.Marshal(gpucontrol.LANTemplateApplyRequest{Sealed: sealed})
	return raw
}

func TestApplyTemplateStoppedAndRunning(t *testing.T) {
	env := newTestAgent(t, nil, Options{})
	wallet := "WALLET_SECRET_123"
	pass := "PASS_SECRET_456"
	tpl := sampleXMRigTemplate("gmt_01234567", "Main", wallet, pass)
	body := applyTemplateReq(t, env.token, tpl)
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/miners/xmrig-main/apply-template", body, testNow)
	if res.status != http.StatusOK || !res.resp.OK || res.resp.Result == nil ||
		res.resp.Result.Status != gpucontrol.ResultOK || res.resp.Result.Code != "applied" {
		t.Fatalf("apply stopped: %+v", res)
	}
	if bytes.Contains(res.body, []byte(wallet)) || bytes.Contains(res.body, []byte(pass)) || strings.Contains(res.resp.Result.Message, wallet) {
		t.Fatalf("template response leaks secrets: %s", res.body)
	}
	configPath := env.cfg.Miners[0].ConfigPath
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("config not valid json: %v", err)
	}
	pools := doc["pools"].([]any)
	pool := pools[0].(map[string]any)
	if doc["cuda"] != true || doc["title"] != "Main" || pool["url"] != "stratum+tcp://pool.example.com:3333" ||
		pool["user"] != wallet || pool["pass"] != pass {
		t.Fatalf("rendered xmrig config unexpected: %s", raw)
	}
	if ref := env.agent.state.ActiveTemplate("xmrig-main"); ref.TemplateID != "gmt_01234567" || ref.Name != "Main" {
		t.Fatalf("active template not recorded: %+v", ref)
	}
	if env.procs.Status(env.cfg.Miners[0]).Running {
		t.Fatal("stopped miner must not be auto-started by a template write")
	}
	stateRaw, _ := os.ReadFile(filepath.Join(env.dir, stateFileName))
	if bytes.Contains(stateRaw, []byte(wallet)) || bytes.Contains(stateRaw, []byte(pass)) {
		t.Fatalf("state file leaked template secrets: %s", stateRaw)
	}

	// Running miner: old config is backed up, stop/start happens, new template applied.
	oldContent := []byte(`{"old":true}`)
	if err := os.WriteFile(configPath, oldContent, 0o600); err != nil {
		t.Fatal(err)
	}
	env.procs.setRunning("xmrig-main", true)
	wallet2, pass2 := "WALLET2_SECRET", "PASS2_SECRET"
	tpl2 := sampleXMRigTemplate("gmt_fedcba98", "Second", wallet2, pass2)
	res2 := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/miners/xmrig-main/apply-template", applyTemplateReq(t, env.token, tpl2), testNow)
	if res2.status != http.StatusOK || !res2.resp.OK || res2.resp.Result == nil ||
		res2.resp.Result.Status != gpucontrol.ResultOK || res2.resp.Result.Code != "applied" {
		t.Fatalf("apply running: %+v", res2)
	}
	if bytes.Contains(res2.body, []byte(wallet2)) || bytes.Contains(res2.body, []byte(pass2)) {
		t.Fatalf("running template response leaks secrets: %s", res2.body)
	}
	calls := env.procs.Calls()
	if len(calls) < 2 || calls[len(calls)-2] != "stop:xmrig-main" || calls[len(calls)-1] != "start:xmrig-main" {
		t.Fatalf("expected stop then start: %+v", calls)
	}
	backups, _ := filepath.Glob(configPath + ".bak-*")
	if len(backups) == 0 {
		t.Fatal("backup file missing")
	}
	backupData, _ := os.ReadFile(backups[0])
	if string(backupData) != string(oldContent) {
		t.Fatalf("backup content mismatch: %q", backupData)
	}
	newRaw, _ := os.ReadFile(configPath)
	if !bytes.Contains(newRaw, []byte(wallet2)) || len(newRaw) == 0 {
		t.Fatalf("new config missing: %s", newRaw)
	}
	if ref := env.agent.state.ActiveTemplate("xmrig-main"); ref.TemplateID != "gmt_fedcba98" {
		t.Fatalf("active template not updated: %+v", ref)
	}
	if !env.procs.Status(env.cfg.Miners[0]).Running {
		t.Fatal("running miner should be running after successful template switch")
	}

	// Inventory reflects active template ID/name only (no secrets).
	inv := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/inventory", nil, testNow)
	mi := inv.resp.Inventory.Hosts[0].Miners[0]
	if mi.ActiveTemplateID != "gmt_fedcba98" || mi.ActiveTemplateName != "Second" {
		t.Fatalf("inventory active template: %+v", mi)
	}
	if bytes.Contains(inv.body, []byte(wallet2)) || bytes.Contains(inv.body, []byte(pass2)) {
		t.Fatalf("inventory leaks secrets: %s", inv.body)
	}
}

func TestApplyTemplateRejectsAndRollsBack(t *testing.T) {
	env := newTestAgent(t, nil, Options{})
	configPath := env.cfg.Miners[0].ConfigPath
	oldContent := []byte(`{"v":1}`)
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, oldContent, 0o600); err != nil {
		t.Fatal(err)
	}
	// Wrong kind.
	srbTpl := gpucontrol.MinerTemplate{
		TemplateID: "gmt_00112233", Name: "SRB", MinerKind: gpucontrol.MinerKindSRB,
		Pools: []gpucontrol.TemplatePool{{URL: "pool.example.com:3333", User: "wallet"}},
	}
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/miners/xmrig-main/apply-template", applyTemplateReq(t, env.token, srbTpl), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "template_kind_mismatch" {
		t.Fatalf("kind mismatch: %+v", res)
	}
	if cur, _ := os.ReadFile(configPath); string(cur) != string(oldContent) {
		t.Fatalf("config modified on kind mismatch: %s", cur)
	}
	// Invalid sealed payload.
	badBody, _ := json.Marshal(gpucontrol.LANTemplateApplyRequest{Sealed: "v1.invalid"})
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/miners/xmrig-main/apply-template", badBody, testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "template_invalid" {
		t.Fatalf("invalid sealed: %+v", res)
	}
	if env.procs.Status(env.cfg.Miners[0]).Running {
		t.Fatal("running state changed on rejected template")
	}

	// Start failure after writing new config -> old config restored and restarted.
	env.procs.setRunning("xmrig-main", true)
	env.procs.failStarts = 1
	tpl := sampleXMRigTemplate("gmt_01234567", "Main", "wallet-new", "pass-new")
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/miners/xmrig-main/apply-template", applyTemplateReq(t, env.token, tpl), testNow)
	if res.status != http.StatusOK || !res.resp.OK || res.resp.Result == nil ||
		res.resp.Result.Status != gpucontrol.ResultFailed || res.resp.Result.Code != "start_failed_rolled_back" || !res.resp.Result.RolledBack {
		t.Fatalf("start failure rollback: %+v", res)
	}
	cur, _ := os.ReadFile(configPath)
	if string(cur) != string(oldContent) {
		t.Fatalf("old config not restored: %s", cur)
	}
	if ref := env.agent.state.ActiveTemplate("xmrig-main"); ref.TemplateID != "" {
		t.Fatalf("active template updated despite failure: %+v", ref)
	}
	if !env.procs.Status(env.cfg.Miners[0]).Running {
		t.Fatal("old miner should be restarted after rollback")
	}
}

func TestRenderMinerConfig(t *testing.T) {
	tpl := sampleXMRigTemplate("gmt_01234567", "Main", "wallet", "pass")
	raw, err := renderMinerConfig(tpl)
	if err != nil {
		t.Fatalf("render xmrig: %v", err)
	}
	var xm map[string]any
	if err := json.Unmarshal(raw, &xm); err != nil {
		t.Fatal(err)
	}
	if xm["cuda"] != true || xm["opencl"] != nil || xm["cpu"] != nil || xm["algo"] != "rx/0" {
		t.Fatalf("xmrig doc: %s", raw)
	}
	srb := gpucontrol.MinerTemplate{
		TemplateID: "gmt_00112233", Name: "SRB Main", MinerKind: gpucontrol.MinerKindSRB,
		Coin: "XMR", Algo: "randomx", GPUBackend: "opencl", Threads: 4,
		Pools: []gpucontrol.TemplatePool{{URL: "pool.example.com:3333", User: "wallet-srb", Pass: "pass-srb"}},
	}
	raw, err = renderMinerConfig(srb)
	if err != nil {
		t.Fatalf("render srb: %v", err)
	}
	var sr map[string]any
	if err := json.Unmarshal(raw, &sr); err != nil {
		t.Fatal(err)
	}
	if sr["algorithm"] != "randomx" || sr["gpu_backend"] != "opencl" || sr["threads"].(float64) != 4 {
		t.Fatalf("srb doc: %s", raw)
	}
	pool := sr["pools"].([]any)[0].(map[string]any)
	if pool["wallet"] != "wallet-srb" || pool["password"] != "pass-srb" || pool["url"] != "pool.example.com:3333" {
		t.Fatalf("srb pool: %s", raw)
	}
	if _, err := renderMinerConfig(gpucontrol.MinerTemplate{MinerKind: "unknown"}); err == nil {
		t.Fatal("unknown kind rendered")
	}
	if _, err := renderMinerConfig(gpucontrol.MinerTemplate{MinerKind: gpucontrol.MinerKindLolMiner, Name: "Lol", Pools: []gpucontrol.TemplatePool{{URL: "pool.example.com:4444", User: "u"}}}); err == nil {
		t.Fatal("unverified miner kind should not render managed template")
	}
}

func TestXMRigAndSRBMockAdapters(t *testing.T) {
	var xmrigPath string
	xmrigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		xmrigPath = r.URL.Path
		_, _ = io.WriteString(w, `{"hashrate":{"total":[1234.5,1200,1100]},"results":{"shares_good":10,"shares_total":12},"uptime":3600,"algo":"rx/0","pools":[{"url":"stratum+tcp://user:pass@pool.example.com:3333/path","active":false},{"url":"stratum+ssl://second.example.com:4443","active":true}],"user":"wallet-secret","pass":"pass-secret"}`)
	}))
	defer xmrigSrv.Close()
	x := NewMinerAPI(MinerConfig{MinerID: "xmrig-main", Kind: gpucontrol.MinerKindXMRig, APIURL: xmrigSrv.URL}, time.Second)
	tel := x.Probe(context.Background())
	if xmrigPath != "/2/summary" || !tel.APIOK || !tel.Active || tel.Algorithm != "rx/0" || tel.HashrateHS == nil || *tel.HashrateHS != 1234.5 ||
		tel.AcceptedShares == nil || *tel.AcceptedShares != 10 || tel.RejectedShares == nil || *tel.RejectedShares != 2 ||
		tel.UptimeSec != 3600 || tel.PoolSummary == nil || tel.PoolSummary.PoolCount != 2 || tel.PoolSummary.ActivePoolIndex != 1 ||
		tel.PoolSummary.PoolHostMasked != "s***.example.com" || tel.ErrorCode != "" {
		t.Fatalf("xmrig telemetry: %+v path=%q", tel, xmrigPath)
	}
	rawTel, _ := json.Marshal(tel)
	if bytes.Contains(rawTel, []byte("wallet-secret")) || bytes.Contains(rawTel, []byte("pass-secret")) || bytes.Contains(rawTel, []byte("user:pass")) {
		t.Fatalf("xmrig telemetry leaks secrets: %s", rawTel)
	}

	// Error codes from XMRig mock.
	statusSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer statusSrv.Close()
	tel = NewMinerAPI(MinerConfig{Kind: gpucontrol.MinerKindXMRig, APIURL: statusSrv.URL}, time.Second).Probe(context.Background())
	if tel.APIOK || tel.ErrorCode != "api_http_status" {
		t.Fatalf("http status error: %+v", tel)
	}
	badJSONSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "not-json") }))
	defer badJSONSrv.Close()
	tel = NewMinerAPI(MinerConfig{Kind: gpucontrol.MinerKindXMRig, APIURL: badJSONSrv.URL}, time.Second).Probe(context.Background())
	if tel.APIOK || tel.ErrorCode != "api_decode_failed" {
		t.Fatalf("decode error: %+v", tel)
	}
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer slowSrv.Close()
	tel = NewMinerAPI(MinerConfig{Kind: gpucontrol.MinerKindXMRig, APIURL: slowSrv.URL}, 30*time.Millisecond).Probe(context.Background())
	if tel.APIOK || tel.ErrorCode != "api_timeout" {
		t.Fatalf("timeout error: %+v", tel)
	}
	tel = NewMinerAPI(MinerConfig{Kind: gpucontrol.MinerKindXMRig}, time.Second).Probe(context.Background())
	if tel.APIOK || tel.ErrorCode != "api_not_configured" {
		t.Fatalf("unconfigured error: %+v", tel)
	}

	// SRBMiner-MULTI normalized mock endpoint.
	var srbPath string
	srbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srbPath = r.URL.Path
		_, _ = io.WriteString(w, `{"algorithm":"randomx","hashrate_hs":777.5,"shares_good":7,"shares_total":9,"uptime_sec":500,"mining":true,"pools":[{"url":"stratum+tcp://u:p@srb-pool.example.com:3333","active":true}],"wallet":"srb-wallet-secret","password":"srb-pass-secret"}`)
	}))
	defer srbSrv.Close()
	s := NewMinerAPI(MinerConfig{Kind: gpucontrol.MinerKindSRB, APIURL: srbSrv.URL + "/srb-summary"}, time.Second)
	tel = s.Probe(context.Background())
	if srbPath != "/srb-summary" || !tel.APIOK || !tel.Active || tel.Algorithm != "randomx" || tel.HashrateHS == nil || *tel.HashrateHS != 777.5 ||
		tel.AcceptedShares == nil || *tel.AcceptedShares != 7 || tel.RejectedShares == nil || *tel.RejectedShares != 2 ||
		tel.UptimeSec != 500 || tel.PoolSummary == nil || tel.PoolSummary.PoolCount != 1 || tel.PoolSummary.PoolHostMasked != "s***.example.com" {
		t.Fatalf("srb telemetry: %+v path=%q", tel, srbPath)
	}
	srbBad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "{bad") }))
	defer srbBad.Close()
	tel = NewMinerAPI(MinerConfig{Kind: gpucontrol.MinerKindSRB, APIURL: srbBad.URL}, time.Second).Probe(context.Background())
	if tel.APIOK || tel.ErrorCode != "api_decode_failed" {
		t.Fatalf("srb decode error: %+v", tel)
	}
	tel = NewMinerAPI(MinerConfig{Kind: "other"}, time.Second).Probe(context.Background())
	if tel.APIOK || tel.ErrorCode != "miner_kind_unsupported" {
		t.Fatalf("unsupported kind: %+v", tel)
	}
}
