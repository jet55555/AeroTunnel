package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/gpuagent"
	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/proxy"
)

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func newTestGPUNode(t *testing.T, cfg *config.ClientConfig, dataDir string) *GPUNode {
	t.Helper()
	node := NewGPUNode(cfg, proxy.NewLogBuffer(50), "2.0.0-test", dataDir)
	runner := &e2eGPUAgentRunner{watts: 200}
	node.agentOpts = gpuagent.Options{
		Runner:    runner,
		Processes: &e2eGPUAgentProcs{running: map[string]bool{}},
		System:    e2eGPUAgentSystem{},
		Backends: []gpuagent.TuningBackend{
			&gpuagent.NVIDIASMIBackend{Runner: runner},
			&gpuagent.AMDSMIBackend{Runner: runner},
		},
		APIFor:      func(gpuagent.MinerConfig, time.Duration) gpuagent.MinerAPI { return e2eGPUAgentAPI{} },
		Now:         time.Now,
		VerifyDelay: time.Millisecond,
	}
	return node
}

func readGPUNodeToken(t *testing.T, dataDir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, gpuNodeConfigFileName))
	if err != nil {
		t.Fatalf("read embedded node config: %v", err)
	}
	var cfg gpuagent.AgentConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode embedded node config: %v", err)
	}
	if len(cfg.Token) < 32 {
		t.Fatalf("embedded node token too short: %d", len(cfg.Token))
	}
	return cfg.Token
}

func newTestClientConfig(t *testing.T) (*config.ClientConfig, string) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client-config.json"))
	if err != nil {
		t.Fatalf("client config: %v", err)
	}
	return cfg, filepath.Join(dir, "data")
}

func newTestGateway(t *testing.T) *GPUGateway {
	t.Helper()
	cfg, dataDir := newTestClientConfig(t)
	return NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(50), cfg, "2.0.0-test", dataDir)
}

func fetchGPUNodeDiscover(t *testing.T, addr string) gpuNodeDiscoverResponse {
	t.Helper()
	resp, err := http.Get("http://" + addr + "/v1/discover")
	if err != nil {
		t.Fatalf("discover request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discover status=%d body=%s", resp.StatusCode, string(raw))
	}
	var out gpuNodeDiscoverResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode discover: %v body=%s", err, string(raw))
	}
	return out
}

func waitGPUPairState(t *testing.T, gw *GPUGateway, requestID string, want func(GPUPairView) bool) GPUPairView {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	var last GPUPairView
	var lastErr error
	for time.Now().Before(deadline) {
		last, lastErr = gw.PairStatus(requestID)
		if lastErr == nil && want(last) {
			return last
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("pair %s did not reach expected state; last=%+v err=%v", requestID, last, lastErr)
	return last
}

// TestGPUNodeEmbeddedSingleHostLifecycle covers Phase 1: a single Windows
// client embeds the GPU Agent, persists its own token, auto-registers into the
// in-process gateway without manual IP/token entry, is discoverable on LAN,
// hot-reloads its listen address, and removes the local host when disabled.
func TestGPUNodeEmbeddedSingleHostLifecycle(t *testing.T) {
	cfg, dataDir := newTestClientConfig(t)
	node := newTestGPUNode(t, cfg, dataDir)
	defer node.Close()

	addr1 := freeLoopbackAddr(t)
	if err := node.UpdateConfig(GPUNodeConfigInput{
		DisplayName: "Local Embedded Node",
		Listen:      addr1,
	}); err != nil {
		t.Fatalf("update node config: %v", err)
	}
	if st := node.Status(); st.Enabled || st.Running {
		t.Fatalf("node must stay disabled before opt-in: %+v", st)
	}
	if err := node.SetEnabled(true); err != nil {
		t.Fatalf("enable embedded node: %v", err)
	}
	st := node.Status()
	if !st.Enabled || !st.Running || !gpucontrol.ValidHostID(st.HostID) {
		t.Fatalf("embedded node not running: %+v", st)
	}
	if st.LastError != "" {
		t.Fatalf("unexpected embedded node error: %q", st.LastError)
	}
	token := readGPUNodeToken(t, dataDir)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dataDir, gpuNodeConfigFileName))
		if err != nil {
			t.Fatalf("stat node config: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("gpu-agent.json perm=%o want 600", perm)
		}
	}
	statusRaw, _ := json.Marshal(st)
	if bytes.Contains(statusRaw, []byte(token)) {
		t.Fatal("local node status leaked the shared token")
	}

	disc := fetchGPUNodeDiscover(t, addr1)
	if !disc.OK || disc.HostID != st.HostID || disc.DisplayName != "Local Embedded Node" {
		t.Fatalf("unexpected discover response: %+v", disc)
	}
	if disc.PairingOpen || disc.PairingWindowRemainingSec != 0 {
		t.Fatalf("pairing window should be closed by default: %+v", disc)
	}
	discRaw, _ := json.Marshal(disc)
	if bytes.Contains(discRaw, []byte(token)) {
		t.Fatal("discover response leaked the shared token")
	}

	gw := NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(50), cfg, "2.0.0-test", dataDir)
	gw.SetLocalNode(node)
	gw.SyncLocalNodeNow()
	gst := gw.Status()
	if len(gst.Hosts) != 1 || !gst.Hosts[0].Local || !gst.Hosts[0].Online || gst.Hosts[0].HostID != st.HostID {
		t.Fatalf("local host not auto-registered: %+v", gst.Hosts)
	}
	if gst.Hosts[0].Addr != addr1 || gst.Hosts[0].DisplayName != "Local Embedded Node" {
		t.Fatalf("unexpected local host view: %+v", gst.Hosts[0])
	}
	gwRaw, _ := json.Marshal(gst)
	if bytes.Contains(gwRaw, []byte(token)) {
		t.Fatal("gateway status leaked the shared token")
	}

	// LAN discovery must find the embedded node and mark it already paired.
	found := gw.discoverHostsAt(context.Background(), []string{addr1, "127.0.0.1:1"})
	if len(found) != 1 || found[0].HostID != st.HostID || !found[0].Paired || found[0].Addr != addr1 {
		t.Fatalf("unexpected discovery result: %+v", found)
	}

	// Hot reload on a new port must keep the host identity and update the
	// in-process gateway automatically.
	addr2 := freeLoopbackAddr(t)
	if err := node.UpdateConfig(GPUNodeConfigInput{
		DisplayName: "Local Embedded Node",
		Listen:      addr2,
	}); err != nil {
		t.Fatalf("hot reload node config: %v", err)
	}
	st2 := node.Status()
	if !st2.Running || st2.Listen != addr2 || st2.HostID != st.HostID {
		t.Fatalf("node did not hot reload correctly: %+v", st2)
	}
	gw.SyncLocalNodeNow()
	gst2 := gw.Status()
	if len(gst2.Hosts) != 1 || gst2.Hosts[0].Addr != addr2 || !gst2.Hosts[0].Local || !gst2.Hosts[0].Online {
		t.Fatalf("gateway did not follow local node reload: %+v", gst2.Hosts)
	}

	// Disabling removes the local host entry so stale local devices aren't
	// shown or included in inventory.
	if err := node.SetEnabled(false); err != nil {
		t.Fatalf("disable embedded node: %v", err)
	}
	if st3 := node.Status(); st3.Enabled || st3.Running {
		t.Fatalf("node still running after disable: %+v", st3)
	}
	gw.SyncLocalNodeNow()
	if gst3 := gw.Status(); len(gst3.Hosts) != 0 {
		t.Fatalf("local host not removed after disable: %+v", gst3.Hosts)
	}

	// The persisted gpu-agent.json keeps the token for the next start.
	reloaded := NewGPUNode(cfg, proxy.NewLogBuffer(10), "2.0.0-test", dataDir)
	defer reloaded.Close()
	if reloaded.agentCfg.Token != token {
		t.Fatal("embedded node token changed across reload")
	}
}

// TestGPUNodeRemotePairingApprovalAndWindow covers Phase 2: discovery-backed
// pairing with encrypted token transfer, explicit local approval, temporary
// auto-approval window, and rejection.
func TestGPUNodeRemotePairingApprovalAndWindow(t *testing.T) {
	cfg, dataDir := newTestClientConfig(t)
	node := newTestGPUNode(t, cfg, dataDir)
	defer node.Close()
	addr := freeLoopbackAddr(t)
	if err := node.UpdateConfig(GPUNodeConfigInput{DisplayName: "Pair Target", Listen: addr}); err != nil {
		t.Fatalf("update node config: %v", err)
	}
	if err := node.SetEnabled(true); err != nil {
		t.Fatalf("enable node: %v", err)
	}
	st := node.Status()
	token := readGPUNodeToken(t, dataDir)

	// Without a pairing window the request must wait for local approval.
	gw1 := newTestGateway(t)
	started, err := gw1.StartPairing(addr, "Remote Rig")
	if err != nil {
		t.Fatalf("start pairing: %v", err)
	}
	if started.RequestID == "" || started.State != "waiting" {
		t.Fatalf("unexpected initial pair view: %+v", started)
	}
	withCode := waitGPUPairState(t, gw1, started.RequestID, func(v GPUPairView) bool {
		return v.Code != ""
	})
	if len(withCode.Code) != 6 {
		t.Fatalf("pairing code should be 6 digits: %+v", withCode)
	}
	nst := node.Status()
	if len(nst.PendingPairings) != 1 || nst.PendingPairings[0].RequestID != started.RequestID || nst.PendingPairings[0].Code != withCode.Code {
		t.Fatalf("node pending pairing mismatch: %+v vs %+v", nst.PendingPairings, withCode)
	}
	for _, raw := range [][]byte{mustJSON(t, withCode), mustJSON(t, nst)} {
		if bytes.Contains(raw, []byte(token)) {
			t.Fatal("pairing view leaked the shared token")
		}
	}

	if err := node.ApprovePairing(started.RequestID, true); err != nil {
		t.Fatalf("approve pairing: %v", err)
	}
	paired := waitGPUPairState(t, gw1, started.RequestID, func(v GPUPairView) bool {
		return v.State == "paired"
	})
	if paired.Host == nil || !paired.Host.Online || paired.Host.Local || paired.Host.HostID != st.HostID {
		t.Fatalf("unexpected paired host: %+v", paired.Host)
	}
	gst := gw1.Status()
	if len(gst.Hosts) != 1 || gst.Hosts[0].HostID != st.HostID || gst.Hosts[0].Local {
		t.Fatalf("gateway hosts after pairing: %+v", gst.Hosts)
	}
	if bytes.Contains(mustJSON(t, gst), []byte(token)) {
		t.Fatal("gateway status leaked token after pairing")
	}
	if bytes.Contains(mustJSON(t, node.Status()), []byte(token)) {
		t.Fatal("node status leaked token after pairing")
	}

	// An open pairing window auto-approves a new gateway while discover
	// advertises the window without exposing the token.
	node.SetPairingWindow(60)
	disc := fetchGPUNodeDiscover(t, addr)
	if !disc.PairingOpen || disc.PairingWindowRemainingSec <= 0 || disc.PairingWindowRemainingSec > 60 {
		t.Fatalf("discover did not advertise pairing window: %+v", disc)
	}
	gw2 := newTestGateway(t)
	autoStart, err := gw2.StartPairing(addr, "Auto Approved Rig")
	if err != nil {
		t.Fatalf("start auto pairing: %v", err)
	}
	autoPaired := waitGPUPairState(t, gw2, autoStart.RequestID, func(v GPUPairView) bool {
		return v.State == "paired"
	})
	if autoPaired.Host == nil || autoPaired.Host.HostID != st.HostID || autoPaired.Host.Local {
		t.Fatalf("auto-approved host unexpected: %+v", autoPaired.Host)
	}
	if nst := node.Status(); len(nst.PendingPairings) != 0 {
		t.Fatalf("auto-approved pairing must not queue pending requests: %+v", nst.PendingPairings)
	}

	// With the window closed again, explicit rejection must fail the pairing
	// and clear the pending prompt.
	node.SetPairingWindow(0)
	gw3 := newTestGateway(t)
	rejectStart, err := gw3.StartPairing(addr, "Rejected Rig")
	if err != nil {
		t.Fatalf("start rejected pairing: %v", err)
	}
	waitGPUPairState(t, gw3, rejectStart.RequestID, func(v GPUPairView) bool {
		return v.Code != ""
	})
	if err := node.ApprovePairing(rejectStart.RequestID, false); err != nil {
		t.Fatalf("reject pairing: %v", err)
	}
	failed := waitGPUPairState(t, gw3, rejectStart.RequestID, func(v GPUPairView) bool {
		return v.State == "failed"
	})
	if strings.TrimSpace(failed.Error) == "" {
		t.Fatalf("rejected pairing missing error: %+v", failed)
	}
	if nst := node.Status(); len(nst.PendingPairings) != 0 {
		t.Fatalf("pending pairing not cleared after rejection: %+v", nst.PendingPairings)
	}
	if len(gw3.Status().Hosts) != 0 {
		t.Fatalf("rejected host must not be saved: %+v", gw3.Status().Hosts)
	}
}

// TestGPUNodePersistsGeneratedTokenForManualConfig covers a pre-created
// gpu-agent.json that omits token (for example edited in Notepad with UTF-8
// BOM). Enabling must write the auto-generated token back before listening so
// restarts and remote gateway pairings keep working.
func TestGPUNodePersistsGeneratedTokenForManualConfig(t *testing.T) {
	cfg, dataDir := newTestClientConfig(t)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	addr := freeLoopbackAddr(t)
	rawCfg := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"display_name":"Manual Node","listen":"`+addr+`"}`)...)
	if err := os.WriteFile(filepath.Join(dataDir, gpuNodeConfigFileName), rawCfg, 0o600); err != nil {
		t.Fatalf("write manual config: %v", err)
	}
	node := NewGPUNode(cfg, proxy.NewLogBuffer(20), "2.0.0-test", dataDir)
	runner := &e2eGPUAgentRunner{watts: 200}
	node.agentOpts = gpuagent.Options{
		Runner: runner, Processes: &e2eGPUAgentProcs{running: map[string]bool{}},
		System: e2eGPUAgentSystem{},
		Backends: []gpuagent.TuningBackend{
			&gpuagent.NVIDIASMIBackend{Runner: runner}, &gpuagent.AMDSMIBackend{Runner: runner},
		},
		APIFor: func(gpuagent.MinerConfig, time.Duration) gpuagent.MinerAPI { return e2eGPUAgentAPI{} },
	}
	defer node.Close()
	if err := node.SetEnabled(true); err != nil {
		t.Fatalf("enable node with manual config: %v", err)
	}
	st := node.Status()
	if !st.Running || st.HostID == "" {
		t.Fatalf("node not running: %+v", st)
	}
	token := readGPUNodeToken(t, dataDir)
	if len(token) < 32 {
		t.Fatalf("generated token was not persisted: len=%d", len(token))
	}
	raw, _ := os.ReadFile(filepath.Join(dataDir, gpuNodeConfigFileName))
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("persisted node config still has UTF-8 BOM")
	}
	if bytes.Contains(mustJSON(t, st), []byte(token)) {
		t.Fatal("status leaked generated token")
	}
	cfg.Lock()
	cfg.GPUNodeEnabled = false
	cfg.Unlock()
	reloaded := NewGPUNode(cfg, proxy.NewLogBuffer(10), "2.0.0-test", dataDir)
	defer reloaded.Close()
	if reloaded.agentCfg.Token != token {
		t.Fatal("generated token changed after reload")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}
