package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/proxy"
)

type fakeLANAgent struct {
	token             string
	hostID            string
	hostname          string
	mu                sync.Mutex
	calls             []string
	templates         []gpucontrol.MinerTemplate
	inv               gpucontrol.InventorySnapshot
	failInventory     bool
	resultOverride    map[string]gpucontrol.LANResponse
	tamperRespSig     bool
	lastTuning        gpucontrol.TuningApplyRequest
	lastReboot        gpucontrol.LANRebootRequest
	lastTemplateApply gpucontrol.LANTemplateApplyRequest
	server            *httptest.Server
}

func newFakeLANAgent(t *testing.T, token, hostID, hostname string) *fakeLANAgent {
	t.Helper()
	f := &fakeLANAgent{
		token: token, hostID: hostID, hostname: hostname,
		resultOverride: map[string]gpucontrol.LANResponse{},
		inv: gpucontrol.InventorySnapshot{
			CapturedAtTs: time.Now().Unix(),
			Hosts: []gpucontrol.GPUHost{{
				HostID: hostID, Hostname: hostname, DisplayName: "Rig A", Online: true,
				Capabilities: gpucontrol.HostCapabilities{MinerControl: true, TemplateApply: true},
				GPUs:         []gpucontrol.GPUDevice{{DeviceID: "nvidia:0", Model: "RTX 4070"}},
				Miners: []gpucontrol.GPUMinerInstance{{
					MinerID: "xmrig-main", Kind: gpucontrol.MinerKindXMRig, Running: true, APIOK: true,
				}},
			}},
		},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeLANAgent) addr() string { return strings.TrimPrefix(f.server.URL, "http://") }

func (f *fakeLANAgent) writeResp(w http.ResponseWriter, nonce string, status int, resp gpucontrol.LANResponse) {
	raw, _ := json.Marshal(resp)
	raw = append(raw, '\n')
	w.Header().Set("Content-Type", "application/json")
	sig := gpucontrol.SignLANResponse([]byte(f.token), nonce, status, raw)
	if f.tamperRespSig {
		sig = strings.Repeat("0", len(sig))
	}
	w.Header().Set(gpucontrol.LANHeaderResponseSignature, sig)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (f *fakeLANAgent) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	nonce := r.Header.Get(gpucontrol.LANHeaderNonce)
	var ts int64
	_, _ = fmtSscanInt(r.Header.Get(gpucontrol.LANHeaderTimestamp), &ts)
	if err := gpucontrol.VerifyLANRequest([]byte(f.token), r.Method, r.URL.Path, ts, nonce, body, r.Header.Get(gpucontrol.LANHeaderSignature), time.Now(), gpucontrol.NewNonceCache(time.Minute, 128)); err != nil {
		f.writeResp(w, nonce, http.StatusUnauthorized, gpucontrol.LANResponse{OK: false, ErrorCode: "unauthorized", Error: "签名无效"})
		return
	}
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	override, hasOverride := f.resultOverride[r.URL.Path]
	f.mu.Unlock()
	if hasOverride {
		f.writeResp(w, nonce, http.StatusOK, override)
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/v1/hello":
		f.writeResp(w, nonce, 200, gpucontrol.LANResponse{OK: true, Hello: &gpucontrol.LANHello{
			HostID: f.hostID, Hostname: f.hostname, DisplayName: "Rig A", AgentVersion: "2.0.0-test",
			Capabilities: gpucontrol.HostCapabilities{MinerControl: true, TemplateApply: true, HostReboot: true, Tuning: true},
			Miners:       []string{"xmrig-main"},
		}})
	case r.Method == http.MethodGet && path == "/v1/inventory":
		if f.failInventory {
			f.writeResp(w, nonce, 503, gpucontrol.LANResponse{OK: false, ErrorCode: "inventory_unavailable", Error: "不可用"})
			return
		}
		f.mu.Lock()
		inv := f.inv
		f.mu.Unlock()
		f.writeResp(w, nonce, 200, gpucontrol.LANResponse{OK: true, Inventory: &inv})
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v1/miners/"):
		parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
		if len(parts) == 4 && parts[3] == "apply-template" {
			var req gpucontrol.LANTemplateApplyRequest
			_ = json.Unmarshal(body, &req)
			f.mu.Lock()
			f.lastTemplateApply = req
			f.mu.Unlock()
			tpl, err := gpucontrol.UnmarshalTemplateSealed([]byte(f.token), req.Sealed)
			if err != nil {
				f.writeResp(w, nonce, 200, actionRespLAN(gpucontrol.ResultFailed, "template_invalid"))
				return
			}
			f.mu.Lock()
			f.templates = append(f.templates, tpl)
			f.mu.Unlock()
			f.writeResp(w, nonce, 200, actionRespLAN(gpucontrol.ResultOK, "applied"))
			return
		}
		f.writeResp(w, nonce, 200, actionRespLAN(gpucontrol.ResultOK, "ok"))
	case r.Method == http.MethodPost && path == "/v1/host/reboot":
		var req gpucontrol.LANRebootRequest
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.lastReboot = req
		f.mu.Unlock()
		f.writeResp(w, nonce, 200, actionRespLAN(gpucontrol.ResultOK, "reboot_scheduled"))
	case r.Method == http.MethodPost && path == "/v1/tuning/apply":
		var req gpucontrol.TuningApplyRequest
		_ = json.Unmarshal(body, &req)
		f.mu.Lock()
		f.lastTuning = req
		f.mu.Unlock()
		f.writeResp(w, nonce, 200, actionRespLAN(gpucontrol.ResultOK, "applied"))
	case r.Method == http.MethodPost && path == "/v1/tuning/reset":
		f.writeResp(w, nonce, 200, actionRespLAN(gpucontrol.ResultOK, "reset_ok"))
	default:
		f.writeResp(w, nonce, 404, gpucontrol.LANResponse{OK: false, ErrorCode: "not_found"})
	}
}

func fmtSscanInt(s string, out *int64) (int, error) {
	var v int64
	n, err := fmtSscan(s, &v)
	if err == nil {
		*out = v
	}
	return n, err
}

func fmtSscan(s string, out *int64) (int, error) {
	var v int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, io.ErrUnexpectedEOF
		}
		v = v*10 + int64(r-'0')
	}
	*out = v
	return 1, nil
}

func actionRespLAN(status, code string) gpucontrol.LANResponse {
	return gpucontrol.LANResponse{OK: true, Result: &gpucontrol.LANActionResult{Status: status, Code: code}}
}

func newGatewayTestEnv(t *testing.T) (*GPUGateway, *config.ClientConfig, string) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client-config.json"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	dataDir := filepath.Join(dir, "data")
	gw := NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(20), cfg, "2.0.0-test", dataDir)
	if gw.initErr != nil {
		t.Fatalf("init gateway: %v", gw.initErr)
	}
	return gw, cfg, dataDir
}

func sampleGatewayTemplate() gpucontrol.MinerTemplate {
	return gpucontrol.MinerTemplate{
		TemplateID: "gmt_01234567", Name: "XMRig Main", MinerKind: gpucontrol.MinerKindXMRig, Coin: "xmr",
		Algo: "rx/0", GPUBackend: "cuda",
		Pools: []gpucontrol.TemplatePool{{URL: "stratum+tcp://pool.example.com:3333", User: "WALLET_SECRET_XYZ", Pass: "PASS_SECRET_ABC"}},
	}
}

func TestGPUGatewayTemplateEditPreservesSensitiveFieldsAndBackupPools(t *testing.T) {
	gw, _, _ := newGatewayTestEnv(t)
	orig := gpucontrol.MinerTemplate{
		Name: "Two Pools", MinerKind: gpucontrol.MinerKindXMRig, Coin: "XMR", Algo: "rx/0", GPUBackend: "cuda", Threads: 4,
		Pools: []gpucontrol.TemplatePool{
			{URL: "stratum+tcp://pool1.example.com:3333", User: "WALLET_ONE_SECRET", Pass: "PASS_ONE_SECRET"},
			{URL: "stratum+tcp://pool2.example.com:4444", User: "WALLET_TWO_SECRET", Pass: "PASS_TWO_SECRET"},
		},
	}
	saved, err := gw.SaveTemplate(orig)
	if err != nil {
		t.Fatalf("save original: %v", err)
	}

	// UI-style edit submits a single empty KeepIfEmpty slot: URL/user/pass and
	// the untouched backup pool slot must all be preserved.
	upd := gpucontrol.MinerTemplate{
		TemplateID: saved.TemplateID, Name: "Two Pools Edited", MinerKind: gpucontrol.MinerKindXMRig,
		Coin: "XMR", Algo: "rx/0", GPUBackend: "cuda",
		Pools: []gpucontrol.TemplatePool{{KeepIfEmpty: true}},
	}
	preview, err := gw.SaveTemplate(upd)
	if err != nil {
		t.Fatalf("edit with KeepIfEmpty: %v", err)
	}
	got, ok := gw.templateByID(saved.TemplateID)
	if !ok {
		t.Fatal("edited template missing")
	}
	if got.Name != "Two Pools Edited" || got.Threads != 4 || len(got.Pools) != 2 {
		t.Fatalf("edited template metadata/pools: %+v", got)
	}
	if got.Pools[0].URL != orig.Pools[0].URL || got.Pools[0].User != orig.Pools[0].User || got.Pools[0].Pass != orig.Pools[0].Pass || got.Pools[1] != orig.Pools[1] {
		t.Fatalf("KeepIfEmpty did not preserve pools: %+v", got.Pools)
	}
	if preview.PoolCount != 2 || !preview.HasPass || len(preview.PoolHosts) != 2 {
		t.Fatalf("redacted preview: %+v", preview)
	}
	raw, _ := json.Marshal(gw.ListTemplates())
	if strings.Contains(string(raw), "WALLET_ONE_SECRET") || strings.Contains(string(raw), "PASS_ONE_SECRET") || strings.Contains(string(raw), "pool1.example.com") {
		t.Fatalf("edited template preview leaked secret: %s", raw)
	}

	// Filling URL/user with a blank KeepIfEmpty password replaces the pool
	// while inheriting only the stored password; backup pool stays intact.
	upd2 := gpucontrol.MinerTemplate{
		TemplateID: saved.TemplateID, Name: "Two Pools Edited", MinerKind: gpucontrol.MinerKindXMRig,
		Coin: "XMR", Algo: "rx/0", GPUBackend: "cuda",
		Pools: []gpucontrol.TemplatePool{{URL: "stratum+tcp://pool3.example.com:5555", User: "WALLET_THREE", KeepIfEmpty: true}},
	}
	if _, err := gw.SaveTemplate(upd2); err != nil {
		t.Fatalf("edit with override fields: %v", err)
	}
	got, _ = gw.templateByID(saved.TemplateID)
	if len(got.Pools) != 2 {
		t.Fatalf("backup pool dropped after override: %+v", got.Pools)
	}
	if got.Pools[0].URL != "stratum+tcp://pool3.example.com:5555" || got.Pools[0].User != "WALLET_THREE" || got.Pools[0].Pass != "PASS_ONE_SECRET" {
		t.Fatalf("override/keep password mismatch: %+v", got.Pools[0])
	}
	if got.Pools[1] != orig.Pools[1] {
		t.Fatalf("backup pool changed after override: %+v", got.Pools[1])
	}

	// New templates cannot bypass validation via KeepIfEmpty.
	bad := gpucontrol.MinerTemplate{
		TemplateID: "gmt_22222222", Name: "Bad New", MinerKind: gpucontrol.MinerKindXMRig,
		Pools: []gpucontrol.TemplatePool{{KeepIfEmpty: true}},
	}
	if _, err := gw.SaveTemplate(bad); err == nil {
		t.Fatal("new template with empty KeepIfEmpty pool accepted")
	}
}

func TestGPUGatewayTemplatesStoreAndRedaction(t *testing.T) {
	gw, _, dataDir := newGatewayTestEnv(t)
	tpl := sampleGatewayTemplate()
	tpl.TemplateID = ""
	saved, err := gw.SaveTemplate(tpl)
	if err != nil {
		t.Fatalf("save template: %v", err)
	}
	if !gpucontrol.ValidTemplateID(saved.TemplateID) || saved.PoolHosts[0] != "p***.example.com" {
		t.Fatalf("saved preview: %+v", saved)
	}
	previews := gw.ListTemplates()
	raw, _ := json.Marshal(previews)
	if strings.Contains(string(raw), "WALLET_SECRET_XYZ") || strings.Contains(string(raw), "PASS_SECRET_ABC") || strings.Contains(string(raw), "pool.example.com") {
		t.Fatalf("template preview leaks secret: %s", raw)
	}
	if len(previews) != 1 || !previews[0].HasPass || previews[0].PoolCount != 1 {
		t.Fatalf("previews: %+v", previews)
	}
	summaries := gw.TemplateSummaries()
	sumRaw, _ := json.Marshal(summaries)
	if len(summaries) != 1 || summaries[0].PoolCount != 1 || strings.Contains(string(sumRaw), "WALLET") || strings.Contains(string(sumRaw), "pool.example.com") {
		t.Fatalf("summaries leak or wrong: %s", sumRaw)
	}
	// Local file holds the secret (expected at site) with valid schema.
	fileRaw, err := os.ReadFile(filepath.Join(dataDir, gpuTemplateStoreFileName))
	if err != nil || !strings.Contains(string(fileRaw), "WALLET_SECRET_XYZ") || !strings.Contains(string(fileRaw), gpuTemplateStoreSchema) {
		t.Fatalf("template file: %v %s", err, fileRaw)
	}
	// Update with KeepIfEmpty and empty pass keeps old pass.
	upd := sampleGatewayTemplate()
	upd.TemplateID = saved.TemplateID
	upd.Name = "Renamed"
	upd.Pools[0].Pass = ""
	upd.Pools[0].KeepIfEmpty = true
	if _, err := gw.SaveTemplate(upd); err != nil {
		t.Fatalf("update template: %v", err)
	}
	got, ok := gw.templateByID(saved.TemplateID)
	if !ok || got.Pools[0].Pass != "PASS_SECRET_ABC" || got.Name != "Renamed" {
		t.Fatalf("keep-if-empty failed: %+v", got)
	}
	// Reload gateway from disk.
	gw2 := NewGPUGateway(&Engine{cfg: &config.ClientConfig{}}, proxy.NewLogBuffer(10), &config.ClientConfig{}, "2.0.0-test", dataDir)
	if gw2.initErr != nil || len(gw2.ListTemplates()) != 1 {
		t.Fatalf("reload templates: %v %+v", gw2.initErr, gw2.ListTemplates())
	}
	if err := gw.DeleteTemplate(saved.TemplateID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := gw.DeleteTemplate(saved.TemplateID); err == nil {
		t.Fatal("deleting missing template succeeded")
	}
	if _, err := gw.SaveTemplate(gpucontrol.MinerTemplate{Name: "bad"}); err == nil {
		t.Fatal("invalid template accepted")
	}
	// Corrupt store is surfaced as init error without crashing.
	if err := os.WriteFile(filepath.Join(dataDir, gpuTemplateStoreFileName), []byte(`{"schema_version":"bad"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	gwBad := NewGPUGateway(&Engine{cfg: &config.ClientConfig{}}, nil, &config.ClientConfig{}, "2.0.0-test", dataDir)
	if gwBad.initErr == nil || !strings.Contains(gwBad.Status().LastError, "初始化失败") {
		t.Fatalf("corrupt store not reported: %+v", gwBad.Status())
	}
}

func TestGPUGatewayConfigDefaultsAndSwitches(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client-config.json")
	cfg, err := config.LoadOrCreateClientConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if cfg.GPUPollIntervalSec != 10 || cfg.GPUGatewayEnabled || cfg.GPUAllowTuning || cfg.GPUAllowHostReboot {
		t.Fatalf("GPU config defaults wrong: %+v", cfg)
	}
	// Legacy config without GPU fields loads with safe defaults.
	legacy := `{"title":"t","web_bind":"127.0.0.1","web_port":43000,"jwt_secret":"x","psk":"y","cipher":"aes-256-gcm","transport":"tls","mux_enabled":true,"mux_conns":4,"mappings":[]}`
	if err := os.WriteFile(cfgPath, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.LoadOrCreateClientConfig(cfgPath)
	if err != nil || cfg.GPUPollIntervalSec != 10 || cfg.GPUGatewayEnabled || cfg.GPUAllowTuning || cfg.GPUAllowHostReboot {
		t.Fatalf("legacy config load: %v %+v", err, cfg)
	}
	gw := NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(10), cfg, "2.0.0-test", filepath.Join(dir, "data"))
	if err := gw.SetEnabled(true); err == nil {
		t.Fatal("enabled without enrollment accepted")
	}
	if err := gw.SetPollInterval(4); err == nil {
		t.Fatal("poll interval below 5 accepted")
	}
	if err := gw.SetPollInterval(20); err != nil {
		t.Fatalf("set poll: %v", err)
	}
	if err := gw.SetAllowTuning(true); err != nil {
		t.Fatalf("set tuning: %v", err)
	}
	if err := gw.SetAllowHostReboot(true); err != nil {
		t.Fatalf("set reboot: %v", err)
	}
	reloaded, err := config.LoadOrCreateClientConfig(cfgPath)
	if err != nil || reloaded.GPUPollIntervalSec != 20 || !reloaded.GPUAllowTuning || !reloaded.GPUAllowHostReboot || reloaded.GPUGatewayEnabled {
		t.Fatalf("switch persistence: %v %+v", err, reloaded)
	}
	st := gw.Status()
	if !st.AllowTuning || !st.AllowHostReboot || st.Enrolled || st.Enabled || st.PollIntervalSec != 20 {
		t.Fatalf("status unexpected: %+v", st)
	}
}

func TestGPUGatewayHostPairingInventoryAndLANAuth(t *testing.T) {
	gw, cfg, dataDir := newGatewayTestEnv(t)
	token := "gateway-test-token-0123456789abcdef0123456789"
	hostID := "gh_0123456789abcdef"
	fake := newFakeLANAgent(t, token, hostID, "RIG-LAN")

	if _, err := gw.AddHost(t.Context(), "bad-addr", token, ""); err == nil {
		t.Fatal("invalid addr accepted")
	}
	if _, err := gw.AddHost(t.Context(), fake.addr(), "short", ""); err == nil {
		t.Fatal("short token accepted")
	}
	view, err := gw.AddHost(t.Context(), fake.addr(), token, "Rig 1")
	if err != nil {
		t.Fatalf("add host: %v", err)
	}
	if view.HostID != hostID || !view.Online || view.DisplayName != "Rig 1" {
		t.Fatalf("host view: %+v", view)
	}
	st := gw.Status()
	if len(st.Hosts) != 1 || st.Hosts[0].HostID != hostID {
		t.Fatalf("status hosts: %+v", st.Hosts)
	}
	stRaw, _ := json.Marshal(st)
	if strings.Contains(string(stRaw), token) {
		t.Fatalf("status leaks token: %s", stRaw)
	}
	hostsRaw, _ := os.ReadFile(filepath.Join(dataDir, gpuGatewayHostsFileName))
	if !strings.Contains(string(hostsRaw), token) || !strings.Contains(string(hostsRaw), gpuGatewayHostsSchema) {
		t.Fatalf("hosts file unexpected: %s", hostsRaw)
	}
	// Wrong token fails with an explicit error (signed response mismatch).
	if _, err := gw.AddHost(t.Context(), fake.addr(), token[:32]+"wrong", ""); err == nil {
		t.Fatal("wrong token paired host")
	}
	// Different host ID on same address rejected by local conflict check.
	fake2 := newFakeLANAgent(t, token, "gh_fedcba9876543210", "RIG-B")
	gw.mu.Lock()
	_ = fake2
	gw.mu.Unlock()
	// Inventory aggregation.
	snap := gw.collectInventory(t.Context())
	if len(snap.Hosts) != 1 || !snap.Hosts[0].Online || snap.Hosts[0].HostID != hostID ||
		len(snap.Hosts[0].GPUs) != 1 || snap.Hosts[0].LANIP != "127.0.0.1" {
		t.Fatalf("inventory snapshot: %+v", snap.Hosts)
	}
	fake.mu.Lock()
	fake.failInventory = true
	fake.mu.Unlock()
	snap = gw.collectInventory(t.Context())
	if len(snap.Hosts) != 1 || snap.Hosts[0].Online || snap.Hosts[0].HostID != hostID {
		t.Fatalf("offline placeholder: %+v", snap.Hosts)
	}
	if h := gw.Status().Hosts[0]; h.Online {
		t.Fatalf("health not marked offline: %+v", h)
	}
	fake.mu.Lock()
	fake.failInventory = false
	fake.mu.Unlock()
	// TestHost online/offline and identity mismatch.
	if v, err := gw.TestHost(t.Context(), hostID); err != nil || !v.Online {
		t.Fatalf("test host: %+v %v", v, err)
	}
	fake.hostID = "gh_ffffffffffffffff"
	if _, err := gw.TestHost(t.Context(), hostID); err == nil {
		t.Fatal("identity mismatch accepted")
	}
	fake.hostID = hostID
	// Response signature tampering rejected.
	fake.tamperRespSig = true
	if _, err := gw.TestHost(t.Context(), hostID); err == nil || !strings.Contains(err.Error(), "签名") {
		t.Fatalf("tampered response accepted: %v", err)
	}
	fake.tamperRespSig = false
	// Duplicate addr with different host ID rejected.
	fake.hostID = "gh_ffffffffffffffff"
	if _, err := gw.AddHost(t.Context(), fake.addr(), token, ""); err == nil {
		t.Fatal("address conflict accepted")
	}
	fake.hostID = hostID
	if err := gw.DeleteHost(hostID); err != nil {
		t.Fatalf("delete host: %v", err)
	}
	if len(gw.Status().Hosts) != 0 {
		t.Fatal("host not deleted")
	}
	_ = cfg
}

func TestGPUGatewayTelemetryCacheRefreshAPIAndRedaction(t *testing.T) {
	gw, cfg, _ := newGatewayTestEnv(t)
	token := "gateway-test-token-0123456789abcdef0123456789"
	hostID := "gh_0123456789abcdef"
	fake := newFakeLANAgent(t, token, hostID, "RIG-LAN")
	f64 := func(v float64) *float64 { return &v }
	fake.mu.Lock()
	fake.inv.Hosts[0].GPUs = []gpucontrol.GPUDevice{{
		DeviceID: "nvidia:0", Vendor: "NVIDIA", Model: "RTX 4070", TempC: f64(82), FanPct: f64(45), PowerW: f64(121), PowerLimitW: f64(160), UtilPct: f64(98),
	}}
	fake.inv.Hosts[0].Miners = []gpucontrol.GPUMinerInstance{{
		MinerID: "xmrig-main", Kind: gpucontrol.MinerKindXMRig, Running: true, APIOK: true, Algorithm: "rx/0", HashrateHS: f64(1420.5),
	}}
	fake.mu.Unlock()

	view, err := gw.AddHost(t.Context(), fake.addr(), token, "Rig 1")
	if err != nil {
		t.Fatalf("add host: %v", err)
	}
	if view.Telemetry == nil || len(view.Telemetry.GPUs) != 1 || view.Telemetry.GPUs[0].Model != "RTX 4070" || len(view.Telemetry.Miners) != 1 {
		t.Fatalf("pairing did not cache telemetry: %+v", view.Telemetry)
	}
	// Status must expose sanitized telemetry summaries and never the host token.
	st := gw.Status()
	if len(st.Hosts) != 1 || st.Hosts[0].Telemetry == nil || st.Hosts[0].Telemetry.GPUs[0].TempC == nil || *st.Hosts[0].Telemetry.GPUs[0].TempC != 82 {
		t.Fatalf("status missing cached telemetry: %+v", st.Hosts)
	}
	if st.LastInventoryTs <= 0 {
		t.Fatalf("last inventory timestamp not recorded: %+v", st)
	}
	rawStatus, _ := json.Marshal(st)
	if strings.Contains(string(rawStatus), token) {
		t.Fatalf("status telemetry leaked host token: %s", rawStatus)
	}
	// Update agent telemetry and force refresh through the local read-only
	// refresh endpoint (works even before server enrollment).
	fake.mu.Lock()
	fake.inv.Hosts[0].GPUs[0].TempC = f64(66)
	fake.inv.Hosts[0].Miners[0].Running = false
	fake.mu.Unlock()

	wc := &WebConsole{cfg: cfg, engine: &Engine{cfg: cfg}, logger: proxy.NewLogBuffer(10)}
	wc.SetGPUGateway(gw)
	call := func(method, path string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString("{}"))
		rec := httptest.NewRecorder()
		if !wc.routeGPUGateway(rec, req, path) {
			t.Fatalf("route not handled: %s", path)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	if code, out := call(http.MethodGet, "/api/gpu-gateway/hosts/refresh"); code != http.StatusMethodNotAllowed || out["ok"] != false {
		t.Fatalf("GET refresh must be rejected: %d %v", code, out)
	}
	code, out := call(http.MethodPost, "/api/gpu-gateway/hosts/refresh")
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("POST refresh failed: %d %v", code, out)
	}
	rawOut, _ := json.Marshal(out)
	if strings.Contains(string(rawOut), token) {
		t.Fatalf("refresh response leaked host token: %s", rawOut)
	}
	st = gw.Status()
	if len(st.Hosts) != 1 || st.Hosts[0].Telemetry == nil || st.Hosts[0].Telemetry.GPUs[0].TempC == nil || *st.Hosts[0].Telemetry.GPUs[0].TempC != 66 {
		t.Fatalf("refresh did not update cached telemetry: %+v", st.Hosts)
	}
	if st.Hosts[0].Telemetry.Miners[0].Running {
		t.Fatalf("refresh did not update miner telemetry: %+v", st.Hosts[0].Telemetry.Miners)
	}
	// Offline hosts keep cached telemetry but are projected offline.
	fake.mu.Lock()
	fake.failInventory = true
	fake.mu.Unlock()
	snap := gw.RefreshHosts(t.Context())
	if len(snap.Hosts) != 1 || snap.Hosts[0].Online {
		t.Fatalf("offline refresh snapshot unexpected: %+v", snap.Hosts)
	}
	if hView := gw.Status().Hosts[0]; hView.Online || hView.Telemetry == nil || hView.Telemetry.Online {
		t.Fatalf("offline projection wrong: %+v", hView)
	}
	// Deleting the host clears cached telemetry.
	if err := gw.DeleteHost(hostID); err != nil {
		t.Fatalf("delete host: %v", err)
	}
	if len(gw.Status().Hosts) != 0 {
		t.Fatal("deleted host status remains")
	}
	_ = cfg
}

func TestGPUGatewayExecuteOperationMapping(t *testing.T) {
	gw, cfg, _ := newGatewayTestEnv(t)
	token := "gateway-test-token-0123456789abcdef0123456789"
	hostID := "gh_0123456789abcdef"
	fake := newFakeLANAgent(t, token, hostID, "RIG-LAN")
	if _, err := gw.AddHost(t.Context(), fake.addr(), token, "Rig 1"); err != nil {
		t.Fatalf("add host: %v", err)
	}
	saved, err := gw.SaveTemplate(sampleGatewayTemplate())
	if err != nil {
		t.Fatalf("save template: %v", err)
	}
	targetMiner := gpucontrol.Target{HostID: hostID, MinerID: "xmrig-main"}
	targetDev := gpucontrol.Target{HostID: hostID, DeviceID: "nvidia:0"}
	run := func(action string, targets []gpucontrol.Target, params gpucontrol.OperationParams) []gpucontrol.OperationResult {
		op := gpucontrol.OperationDispatch{ID: "gop_0123456789abcdef", Action: action, Targets: targets, Params: params}
		return gw.executeOperation(t.Context(), op, targets)
	}
	// Miner start/stop/restart.
	for _, act := range []string{gpucontrol.ActionMinerStart, gpucontrol.ActionMinerStop, gpucontrol.ActionMinerRestart} {
		res := run(act, []gpucontrol.Target{targetMiner}, gpucontrol.OperationParams{})
		if len(res) != 1 || res[0].Status != gpucontrol.ResultOK || res[0].TargetKey != targetMiner.Key() {
			t.Fatalf("%s result: %+v", act, res)
		}
	}
	// Missing template.
	res := run(gpucontrol.ActionApplyTemplate, []gpucontrol.Target{targetMiner}, gpucontrol.OperationParams{TemplateID: "gmt_ffffffff"})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultFailed || res[0].Code != "template_missing" {
		t.Fatalf("missing template: %+v", res)
	}
	// Apply template decrypts at fake agent and never leaks into result.
	res = run(gpucontrol.ActionApplyTemplate, []gpucontrol.Target{targetMiner}, gpucontrol.OperationParams{TemplateID: saved.TemplateID})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultOK || res[0].Code != "applied" {
		t.Fatalf("apply template result: %+v", res)
	}
	resRaw, _ := json.Marshal(res)
	if strings.Contains(string(resRaw), "WALLET_SECRET_XYZ") || strings.Contains(string(resRaw), "PASS_SECRET_ABC") {
		t.Fatalf("operation result leaks template secrets: %s", resRaw)
	}
	fake.mu.Lock()
	if len(fake.templates) != 1 || fake.templates[0].Pools[0].User != "WALLET_SECRET_XYZ" {
		t.Fatalf("agent did not receive decrypted template: %+v", fake.templates)
	}
	fake.mu.Unlock()

	// Host reboot local gate.
	res = run(gpucontrol.ActionHostReboot, []gpucontrol.Target{{HostID: hostID}}, gpucontrol.OperationParams{DelaySec: 15})
	if len(res) != 1 || res[0].Code != "host_reboot_disabled" {
		t.Fatalf("reboot gate off: %+v", res)
	}
	cfg.GPUAllowHostReboot = true
	res = run(gpucontrol.ActionHostReboot, []gpucontrol.Target{{HostID: hostID}}, gpucontrol.OperationParams{DelaySec: 15})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultOK || res[0].Code != "reboot_scheduled" {
		t.Fatalf("reboot: %+v", res)
	}
	fake.mu.Lock()
	if fake.lastReboot.DelaySec != 15 {
		t.Fatalf("reboot delay: %+v", fake.lastReboot)
	}
	fake.mu.Unlock()

	// Tuning local gate + mapping.
	watts := 180
	res = run(gpucontrol.ActionTunePower, []gpucontrol.Target{targetDev}, gpucontrol.OperationParams{Watts: &watts})
	if len(res) != 1 || res[0].Code != "tuning_disabled" {
		t.Fatalf("tuning gate off: %+v", res)
	}
	cfg.GPUAllowTuning = true
	res = run(gpucontrol.ActionTunePower, []gpucontrol.Target{targetDev}, gpucontrol.OperationParams{Watts: &watts})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultOK {
		t.Fatalf("tune power: %+v", res)
	}
	fake.mu.Lock()
	if fake.lastTuning.DeviceID != "nvidia:0" || fake.lastTuning.PowerLimitWatts == nil || *fake.lastTuning.PowerLimitWatts != 180 {
		t.Fatalf("tuning request: %+v", fake.lastTuning)
	}
	fake.mu.Unlock()
	// Reset all hosts (empty targets).
	res = run(gpucontrol.ActionTuneReset, nil, gpucontrol.OperationParams{})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultOK || res[0].HostID != hostID || res[0].Code != "reset_ok" {
		t.Fatalf("tune reset all: %+v", res)
	}
	// Refresh empty targets expands to paired hosts.
	res = run(gpucontrol.ActionRefresh, nil, gpucontrol.OperationParams{})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultOK || res[0].HostID != hostID {
		t.Fatalf("refresh all: %+v", res)
	}
	// Agent explicit failure and !OK mapping.
	fake.mu.Lock()
	fake.resultOverride["/v1/miners/xmrig-main/start"] = actionRespLAN(gpucontrol.ResultFailed, "start_failed")
	fake.resultOverride["/v1/tuning/apply"] = gpucontrol.LANResponse{OK: false, ErrorCode: "tuning_disabled", Error: "未开启"}
	fake.mu.Unlock()
	res = run(gpucontrol.ActionMinerStart, []gpucontrol.Target{targetMiner}, gpucontrol.OperationParams{})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultFailed || res[0].Code != "start_failed" {
		t.Fatalf("agent failure mapping: %+v", res)
	}
	res = run(gpucontrol.ActionTunePower, []gpucontrol.Target{targetDev}, gpucontrol.OperationParams{Watts: &watts})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultFailed || res[0].Code != "tuning_disabled" {
		t.Fatalf("not-ok mapping: %+v", res)
	}
	// Unknown host.
	res = run(gpucontrol.ActionMinerStart, []gpucontrol.Target{{HostID: "gh_ffffffffffffffff", MinerID: "xmrig-main"}}, gpucontrol.OperationParams{})
	if len(res) != 1 || res[0].Code != "host_not_found" {
		t.Fatalf("unknown host: %+v", res)
	}
	// Unreachable host -> lan_error.
	fake.server.Close()
	res = run(gpucontrol.ActionMinerStart, []gpucontrol.Target{targetMiner}, gpucontrol.OperationParams{})
	if len(res) != 1 || res[0].Status != gpucontrol.ResultFailed || res[0].Code != "lan_error" {
		t.Fatalf("unreachable: %+v", res)
	}
}

func TestGPUGatewayReceiptRecoveryAndLocalAPI(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Simulated crash left a running receipt; startup marks it interrupted.
	running := map[string]*gpuGatewayReceipt{
		"gop_0123456789abcdef": {OperationID: "gop_0123456789abcdef", Phase: "running", StartedAtTs: 100},
	}
	if err := saveGPUGatewayReceipts(filepath.Join(dataDir, gpuGatewayStateFileName), running); err != nil {
		t.Fatal(err)
	}
	gw := NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(10), cfg, "2.0.0-test", dataDir)
	if gw.initErr != nil {
		t.Fatalf("init: %v", gw.initErr)
	}
	gw.mu.Lock()
	r := gw.receipts["gop_0123456789abcdef"]
	gw.mu.Unlock()
	if r == nil || r.Phase != "done" || r.ResultState != gpucontrol.StateInterrupted || !r.PendingReport {
		t.Fatalf("running receipt not recovered as interrupted: %+v", r)
	}
	updates, ids := gw.pendingUpdates()
	if len(updates) != 1 || len(ids) != 1 || updates[0].State != gpucontrol.StateInterrupted {
		t.Fatalf("pending updates: %+v %v", updates, ids)
	}
	gw.clearPendingReports(ids)
	if updates, _ := gw.pendingUpdates(); len(updates) != 0 {
		t.Fatalf("pending reports not cleared: %+v", updates)
	}

	// Local API contract.
	wc := &WebConsole{cfg: cfg, engine: &Engine{cfg: cfg}, logger: proxy.NewLogBuffer(10)}
	wc.SetGPUGateway(gw)
	call := func(method, path, body string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		if strings.HasPrefix(path, "/api/gpu-gateway/") && !wc.routeGPUGateway(rec, req, path) {
			t.Fatalf("route not handled: %s", path)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	if code, out := call(http.MethodGet, "/api/gpu-gateway/status", ""); code != 200 || out["ok"] != true {
		t.Fatalf("status api: %d %v", code, out)
	}
	if code, out := call(http.MethodPost, "/api/gpu-gateway/enabled", `{"enabled":true}`); code != 400 || out["ok"] != false {
		t.Fatalf("enable without enrollment: %d %v", code, out)
	}
	// Save template through API then list must not echo secrets.
	tplBody, _ := json.Marshal(sampleGatewayTemplate())
	if code, out := call(http.MethodPost, "/api/gpu-gateway/templates", string(tplBody)); code != 200 || out["ok"] != true {
		t.Fatalf("save template api: %d %v", code, out)
	}
	code, out := call(http.MethodGet, "/api/gpu-gateway/templates", "")
	raw, _ := json.Marshal(out)
	if code != 200 || strings.Contains(string(raw), "WALLET_SECRET_XYZ") || strings.Contains(string(raw), "PASS_SECRET_ABC") || strings.Contains(string(raw), "pool.example.com") {
		t.Fatalf("templates api leaks: %d %s", code, raw)
	}
	if code, _ := call(http.MethodPost, "/api/gpu-gateway/hosts/delete", `{"host_id":"gh_ffffffffffffffff"}`); code != 400 {
		t.Fatalf("delete missing host code=%d", code)
	}
	if code, out := call(http.MethodGet, "/api/gpu-gateway/nope", ""); code != 404 || out["ok"] != false {
		t.Fatalf("unknown route: %d %v", code, out)
	}
}

func TestGPUGatewayLocalActionAPI(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MuxEnabled = true
	gw := NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(10), cfg, "2.1.0-test", filepath.Join(dir, "data"))

	hostID := "gh_2222333344445555"
	token := strings.Repeat("b", 40)
	fake := newFakeLANAgent(t, token, hostID, "RIG-LOCAL")

	// Use a local embedded-style host to verify local console actions still
	// respect the gateway tuning/reboot safety switches.
	if _, err := gw.addHostWithLocal(context.Background(), fake.addr(), token, "RIG-LOCAL", true); err != nil {
		t.Fatalf("add local host: %v", err)
	}

	wc := &WebConsole{cfg: cfg, engine: &Engine{cfg: cfg}, logger: proxy.NewLogBuffer(10)}
	wc.SetGPUGateway(gw)
	call := func(body string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/gpu-gateway/action", bytes.NewBufferString(body))
		rec := httptest.NewRecorder()
		wc.routeGPUGateway(rec, req, "/api/gpu-gateway/action")
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Miner start succeeds over LAN HMAC channel.
	code, out := call(`{"action":"miner_start","targets":[{"host_id":"gh_2222333344445555","miner_id":"xmrig-main"}]}`)
	if code != 200 || out["ok"] != true {
		t.Fatalf("miner_start local action failed: %d %v", code, out)
	}
	rep := out["report"].(map[string]any)
	if rep["state"] != gpucontrol.StateSucceeded {
		t.Fatalf("miner_start state=%v", rep)
	}

	// High-risk tuning requires acknowledge_risk.
	code, out = call(`{"action":"tune_power_limit","targets":[{"host_id":"gh_2222333344445555","device_id":"nvidia:0"}],"params":{"watts":200}}`)
	if code != 400 || out["ok"] != false {
		t.Fatalf("tune without risk ack should fail: %d %v", code, out)
	}

	// Remote host tuning blocked when gateway allow_tuning=false.
	code, out = call(`{"action":"tune_power_limit","targets":[{"host_id":"gh_2222333344445555","device_id":"nvidia:0"}],"params":{"watts":200},"acknowledge_risk":true}`)
	if code != 200 || out["ok"] != true {
		t.Fatalf("tune blocked call code=%d out=%v", code, out)
	}
	if out["report"].(map[string]any)["state"] != gpucontrol.StateFailed {
		t.Fatalf("remote tune should fail when gateway tuning gate off: %v", out["report"])
	}

	// Enable gateway allow_tuning and verify tune_profile succeeds.
	if err := gw.SetAllowTuning(true); err != nil {
		t.Fatal(err)
	}
	code, out = call(`{"action":"tune_profile","targets":[{"host_id":"gh_2222333344445555","device_id":"nvidia:0"}],"params":{"profile_text":"--pl 210 --cclk 1500"},"acknowledge_risk":true}`)
	if code != 200 || out["ok"] != true || out["report"].(map[string]any)["state"] != gpucontrol.StateSucceeded {
		t.Fatalf("tune_profile local action failed: %d %v", code, out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), token) {
		t.Fatalf("local action response leaked host token")
	}
}
