package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/gpuagent"
	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/server"
)

type e2eGPUAgentRunner struct {
	mu        sync.Mutex
	watts     int
	coreLock  string
	memLock   string
	lockCalls []string
	calls     [][]string
}

func (r *e2eGPUAgentRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, append([]string{name}, args...))
	switch name {
	case "amd-smi":
		return "", "", errors.New("amd-smi not installed")
	case "nvidia-smi":
		if len(args) > 0 && strings.HasPrefix(args[0], "--query-gpu=") {
			return fmt.Sprintf("0, NVIDIA GeForce RTX 4070, 551.00, 12288, 60, 45, 120.5, %d, 100, 250, 80, 2500, 10500\n", r.watts), "", nil
		}
		if len(args) == 4 && args[0] == "-i" && args[1] == "0" && args[2] == "-pl" {
			w, err := strconv.Atoi(args[3])
			if err != nil {
				return "", "", err
			}
			r.watts = w
			return "Power limit changed", "", nil
		}
		if len(args) == 4 && args[0] == "-i" && args[1] == "0" && (args[2] == "-lgc" || args[2] == "-lmc") {
			r.lockCalls = append(r.lockCalls, args[2]+" "+args[3])
			if args[2] == "-lgc" {
				r.coreLock = args[3]
			} else {
				r.memLock = args[3]
			}
			return "Clock lock changed", "", nil
		}
		if len(args) == 3 && args[0] == "-i" && args[1] == "0" && (args[2] == "-rgc" || args[2] == "-rmc") {
			r.lockCalls = append(r.lockCalls, args[2])
			if args[2] == "-rgc" {
				r.coreLock = ""
			} else {
				r.memLock = ""
			}
			return "Clock lock reset", "", nil
		}
	case "shutdown.exe":
		return "", "", nil
	}
	return "", "", errors.New("unexpected command in e2e test")
}

func (r *e2eGPUAgentRunner) hasReboot() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.calls {
		if len(c) > 0 && c[0] == "shutdown.exe" {
			return true
		}
	}
	return false
}

type e2eGPUAgentProcs struct {
	mu      sync.Mutex
	running map[string]bool
}

func (p *e2eGPUAgentProcs) Status(cfg gpuagent.MinerConfig) gpuagent.ProcessStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running[cfg.MinerID] {
		return gpuagent.ProcessStatus{Running: true, PID: 321, StartedAtTs: time.Now().Unix() - 5}
	}
	return gpuagent.ProcessStatus{}
}

func (p *e2eGPUAgentProcs) Start(cfg gpuagent.MinerConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running[cfg.MinerID] {
		return gpuagent.ErrProcessRunning
	}
	if p.running == nil {
		p.running = map[string]bool{}
	}
	p.running[cfg.MinerID] = true
	return nil
}

func (p *e2eGPUAgentProcs) Stop(cfg gpuagent.MinerConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.running[cfg.MinerID] {
		return gpuagent.ErrProcessNotRunning
	}
	delete(p.running, cfg.MinerID)
	return nil
}

type e2eGPUAgentSystem struct{}

func (e2eGPUAgentSystem) HostInfo(ctx context.Context) gpuagent.HostInfo {
	return gpuagent.HostInfo{Hostname: "E2E-RIG", OSVersion: "windows/amd64", UptimeSec: 120, MemTotalMB: 32768, MemUsedMB: 4096}
}

type e2eGPUAgentAPI struct{}

func (e2eGPUAgentAPI) Probe(ctx context.Context) gpuagent.MinerTelemetry {
	hs := 1234.5
	good := int64(9)
	return gpuagent.MinerTelemetry{
		APIOK: true, Active: false, Algorithm: "rx/0", HashrateHS: &hs, AcceptedShares: &good,
		PoolSummary: &gpucontrol.PoolSummary{PoolCount: 1, PoolHostMasked: "p***.example.com"},
	}
}

// TestGPUGatewayHubAgentLoopbackEndToEnd covers the full GPU control chain in
// loopback: GPUControlHub <-> site GPUGateway (signed target-0 protocol over
// net.Pipe) <-> real gpuagent HTTP server on 127.0.0.1 with injected fakes for
// miner processes, SRB/XMRig API telemetry and GPU tools. No real hardware or
// command execution is involved.
func TestGPUGatewayHubAgentLoopbackEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Server GPU hub.
	hubDir := filepath.Join(t.TempDir(), "gpu-control")
	hub := server.NewGPUControlHub()
	if err := hub.SetStoreDir(hubDir); err != nil {
		t.Fatalf("hub store: %v", err)
	}
	hub.SetSwitches(true, true, true)

	// Real GPU Agent handler on loopback with fake dependencies.
	agentDir := t.TempDir()
	agentWork := filepath.Join(agentDir, "work")
	agentToken := "e2e-agent-token-0123456789abcdef0123456789abcdef"
	runner := &e2eGPUAgentRunner{watts: 200}
	procs := &e2eGPUAgentProcs{running: map[string]bool{}}
	agentCfg := gpuagent.AgentConfig{
		DisplayName: "E2E Rig", Listen: "127.0.0.1:43600", Token: agentToken,
		AllowHostReboot: true, AllowTuning: true,
		TuningGuards: gpuagent.TuningGuards{AllowedDevices: []string{"nvidia:0"}},
		Miners: []gpuagent.MinerConfig{{
			MinerID: "xmrig-main", Kind: gpucontrol.MinerKindXMRig, Name: "XMRig Main",
			ExePath: filepath.Join(agentDir, "xmrig.exe"), WorkDir: agentWork,
			ConfigPath: filepath.Join(agentWork, "config.json"),
		}},
	}
	agent, err := gpuagent.NewAgent(agentCfg, agentDir, "2.0.0-test", gpuagent.Options{
		Runner: runner, Processes: procs, System: e2eGPUAgentSystem{},
		Backends:    []gpuagent.TuningBackend{&gpuagent.NVIDIASMIBackend{Runner: runner}, &gpuagent.AMDSMIBackend{Runner: runner}},
		APIFor:      func(gpuagent.MinerConfig, time.Duration) gpuagent.MinerAPI { return e2eGPUAgentAPI{} },
		VerifyDelay: time.Millisecond,
	})
	if err != nil {
		t.Fatalf("new agent: %v", err)
	}
	agentSrv := httptest.NewServer(agent.Handler())
	defer agentSrv.Close()
	agentAddr := strings.TrimPrefix(agentSrv.URL, "http://")

	// Site gateway configured with a fake Mux stream backed by the real hub.
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client-config.json"))
	if err != nil {
		t.Fatalf("client config: %v", err)
	}
	cfg.MuxEnabled = true
	cfg.GPUGatewayEnabled = true
	cfg.GPUAllowTuning = true
	cfg.GPUAllowHostReboot = true
	gw := NewGPUGateway(&Engine{cfg: cfg}, proxy.NewLogBuffer(50), cfg, "2.0.0-test", filepath.Join(dir, "data"))
	gw.openStream = func() (net.Conn, string, error) {
		c1, c2 := net.Pipe()
		go hub.HandleStream(c2)
		return c1, "mux", nil
	}

	// Enroll gateway with one-time token, then pair the LAN agent.
	enrollTok, _, _, err := hub.IssueEnrollmentToken("admin", 600)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if err := gw.Enroll(ctx, enrollTok); err != nil {
		t.Fatalf("gateway enroll: %v", err)
	}
	st := gw.Status()
	if !st.Enrolled || st.AgentID == "" || st.ServerID == "" {
		t.Fatalf("gateway status after enroll: %+v", st)
	}
	agentID := st.AgentID
	if host, err := gw.AddHost(ctx, agentAddr, agentToken, "E2E Rig"); err != nil || !host.Online {
		t.Fatalf("add host: %+v %v", host, err)
	}
	savedTpl, err := gw.SaveTemplate(sampleGatewayTemplate())
	if err != nil {
		t.Fatalf("save template: %v", err)
	}

	// First sync publishes inventory and template summaries.
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("first RunOnce: %v", err)
	}
	hosts := hub.ListHosts(time.Now().Unix(), agentID)
	if len(hosts) != 1 || !hosts[0].Online || hosts[0].HostID != "gh_" && !gpucontrol.ValidHostID(hosts[0].HostID) {
		t.Fatalf("hub hosts after sync: %+v", hosts)
	}
	hostID := hosts[0].HostID
	if len(hosts[0].GPUs) != 1 || hosts[0].GPUs[0].DeviceID != "nvidia:0" || len(hosts[0].Miners) != 1 || hosts[0].Miners[0].MinerID != "xmrig-main" {
		t.Fatalf("hub host telemetry: %+v", hosts[0])
	}
	if gws := hub.ListGateways(time.Now().Unix()); len(gws) != 1 || len(gws[0].Templates) != 1 || gws[0].Templates[0].TemplateID != savedTpl.TemplateID {
		t.Fatalf("hub gateways after sync: %+v", gws)
	}

	hostTarget := []gpucontrol.Target{{HostID: hostID}}
	minerTarget := []gpucontrol.Target{{HostID: hostID, MinerID: "xmrig-main"}}
	devTarget := []gpucontrol.Target{{HostID: hostID, DeviceID: "nvidia:0"}}

	// Miner start -> running, succeeded.
	op, _, err := hub.CreateOperation("admin", agentID, gpucontrol.ActionMinerStart, minerTarget, gpucontrol.OperationParams{}, false, "e2e-start-0001")
	if err != nil {
		t.Fatalf("create miner_start: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce miner_start: %v", err)
	}
	view, _ := hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || view.Summary.OK != 1 || len(view.Results) != 1 || view.Results[0].Code != "started" {
		t.Fatalf("miner_start result: %+v", view)
	}
	if !procs.Status(agentCfg.Miners[0]).Running {
		t.Fatal("agent fake miner process not started")
	}

	// Apply site-local template: agent decrypts sealed payload and writes local config.
	op, _, err = hub.CreateOperation("admin", agentID, gpucontrol.ActionApplyTemplate, minerTarget, gpucontrol.OperationParams{TemplateID: savedTpl.TemplateID}, false, "e2e-template-01")
	if err != nil {
		t.Fatalf("create apply_template: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce apply_template: %v", err)
	}
	view, _ = hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || len(view.Results) != 1 || view.Results[0].Code != "applied" {
		t.Fatalf("apply_template result: %+v", view)
	}
	configRaw, err := os.ReadFile(filepath.Join(agentWork, "config.json"))
	if err != nil || !strings.Contains(string(configRaw), "WALLET_SECRET_XYZ") || !strings.Contains(string(configRaw), "PASS_SECRET_ABC") {
		t.Fatalf("agent local config: %v %s", err, configRaw)
	}
	// Next sync publishes only template ID/name; hub inventory carries them.
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("sync after template: %v", err)
	}
	hosts = hub.ListHosts(time.Now().Unix(), agentID)
	if len(hosts) != 1 || hosts[0].Miners[0].ActiveTemplateID != savedTpl.TemplateID || hosts[0].Miners[0].ActiveTemplateName != "XMRig Main" {
		t.Fatalf("hub inventory active template: %+v", hosts)
	}

	// Tuning power limit then reset baseline.
	watts := 180
	op, _, err = hub.CreateOperation("admin", agentID, gpucontrol.ActionTunePower, devTarget, gpucontrol.OperationParams{Watts: &watts}, true, "e2e-tune-0001")
	if err != nil {
		t.Fatalf("create tune_power: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce tune_power: %v", err)
	}
	view, _ = hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || len(view.Results) != 1 || view.Results[0].Code != "applied" {
		t.Fatalf("tune_power result: %+v", view)
	}
	runner.mu.Lock()
	gotWatts := runner.watts
	runner.mu.Unlock()
	if gotWatts != 180 {
		t.Fatalf("fake nvidia-smi watts=%d want 180", gotWatts)
	}
	// One-line tune_profile parses at the hub, forwards structured lock fields
	// through gateway/agent LAN protocol and applies -pl/-lgc/-lmc.
	// Offset is unsupported on nvidia-smi -> preflight must block before gateway.
	if _, _, err := hub.CreateOperation("admin", agentID, gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--pl 160 --coff 150"}, true, "e2e-tune-prof-02"); err == nil {
		t.Fatal("unsupported offset accepted on nvidia-smi")
	} else if !strings.Contains(err.Error(), "capability_unsupported") && !strings.Contains(err.Error(), "不支持") && !strings.Contains(err.Error(), "unsupported") {
		t.Fatalf("unsupported offset err=%v", err)
	}
	op, _, err = hub.CreateOperation("admin", agentID, gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--pl 160 --cclk 1470 --mclk 5001"}, true, "e2e-tune-prof-03")
	if err != nil {
		t.Fatalf("create tune_profile: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce tune_profile: %v", err)
	}
	view, _ = hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || len(view.Results) != 1 || view.Results[0].Code != "applied" {
		t.Fatalf("tune_profile result: %+v", view)
	}
	runner.mu.Lock()
	gotWatts = runner.watts
	coreLock, memLock := runner.coreLock, runner.memLock
	lockCalls := append([]string(nil), runner.lockCalls...)
	runner.mu.Unlock()
	if gotWatts != 160 || coreLock != "1470,1470" || memLock != "5001,5001" {
		t.Fatalf("tune_profile apply watts=%d core=%q mem=%q calls=%v", gotWatts, coreLock, memLock, lockCalls)
	}
	op, _, err = hub.CreateOperation("admin", agentID, gpucontrol.ActionTuneReset, devTarget, gpucontrol.OperationParams{}, true, "e2e-tune-reset-01")
	if err != nil {
		t.Fatalf("create tune_reset: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce tune_reset: %v", err)
	}
	view, _ = hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || len(view.Results) != 1 || view.Results[0].Code != "reset_ok" {
		t.Fatalf("tune_reset result: %+v", view)
	}
	runner.mu.Lock()
	gotWatts = runner.watts
	coreReset, memReset := runner.coreLock, runner.memLock
	resetCalls := append([]string(nil), runner.lockCalls...)
	runner.mu.Unlock()
	if gotWatts != 200 || coreReset != "" || memReset != "" {
		t.Fatalf("baseline not restored: watts=%d want 200 core=%q mem=%q calls=%v", gotWatts, coreReset, memReset, resetCalls)
	}
	sawRGC, sawRMC := false, false
	for _, c := range resetCalls {
		if c == "-rgc" {
			sawRGC = true
		}
		if c == "-rmc" {
			sawRMC = true
		}
	}
	if !sawRGC || !sawRMC {
		t.Fatalf("clock lock reset commands missing: %v", resetCalls)
	}

	// Host reboot uses the fake runner only and reports scheduled.
	op, _, err = hub.CreateOperation("admin", agentID, gpucontrol.ActionHostReboot, hostTarget, gpucontrol.OperationParams{DelaySec: 15}, true, "e2e-reboot-0001")
	if err != nil {
		t.Fatalf("create host_reboot: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce host_reboot: %v", err)
	}
	view, _ = hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || len(view.Results) != 1 || view.Results[0].Code != "reboot_scheduled" || !runner.hasReboot() {
		t.Fatalf("host_reboot result: %+v", view)
	}

	// Miner stop.
	op, _, err = hub.CreateOperation("admin", agentID, gpucontrol.ActionMinerStop, minerTarget, gpucontrol.OperationParams{}, false, "e2e-stop-000001")
	if err != nil {
		t.Fatalf("create miner_stop: %v", err)
	}
	if err := gw.RunOnce(ctx); err != nil {
		t.Fatalf("RunOnce miner_stop: %v", err)
	}
	view, _ = hub.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || len(view.Results) != 1 || view.Results[0].Code != "stopped" {
		t.Fatalf("miner_stop result: %+v", view)
	}

	// Redaction: no wallet/password/LAN token anywhere in server-visible data.
	viewJson, _ := json.Marshal(hub.ListOperations("", agentID))
	hostJson, _ := json.Marshal(hub.ListHosts(time.Now().Unix(), ""))
	auditJson, _ := json.Marshal(hub.ListAudit(200))
	for name, raw := range map[string][]byte{"operations": viewJson, "hosts": hostJson, "audit": auditJson} {
		s := string(raw)
		for _, secret := range []string{"WALLET_SECRET_XYZ", "PASS_SECRET_ABC", agentToken} {
			if strings.Contains(s, secret) {
				t.Fatalf("server %s view leaks %q", name, secret)
			}
		}
	}
	for name, path := range map[string]string{
		"hub state":     filepath.Join(hubDir, "sites-agents.json"),
		"hub inventory": filepath.Join(hubDir, "inventory.json"),
		"hub journal":   filepath.Join(hubDir, "operations.ndjson"),
		"gateway hosts": filepath.Join(dir, "data", gpuGatewayHostsFileName),
		"gateway state": filepath.Join(dir, "data", gpuGatewayStateFileName),
		"gateway creds": filepath.Join(dir, "data", gpuGatewayCredentialFileName),
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
		if name == "gateway hosts" || name == "gateway creds" {
			continue // local-only files legitimately contain host token / gateway private key
		}
		for _, secret := range []string{"WALLET_SECRET_XYZ", "PASS_SECRET_ABC", agentToken} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("%s leaks %q", name, secret)
			}
		}
	}

	// Unenroll revokes the gateway server-side; local templates/hosts stay.
	if err := gw.Unenroll(ctx); err != nil {
		t.Fatalf("unenroll: %v", err)
	}
	gws := hub.ListGateways(time.Now().Unix())
	if len(gws) != 1 || gws[0].RevokedAtTs == 0 {
		t.Fatalf("gateway not revoked after unenroll: %+v", gws)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", gpuGatewayCredentialFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential file should be removed after unenroll: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", gpuTemplateStoreFileName)); err != nil {
		t.Fatalf("templates should be preserved after unenroll: %v", err)
	}
}
