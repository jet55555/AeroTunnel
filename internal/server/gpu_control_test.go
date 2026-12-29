package server

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/gpucontrol"
)

type gpuTestClock struct{ now time.Time }

func (c *gpuTestClock) Now() time.Time          { return c.now }
func (c *gpuTestClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func newGPUHubForTest(t *testing.T) (*GPUControlHub, *gpuTestClock) {
	t.Helper()
	clk := &gpuTestClock{now: time.Unix(1800000000, 0)}
	h := NewGPUControlHub()
	h.nowFn = clk.Now
	if err := h.SetStoreDir(filepath.Join(t.TempDir(), "gpu-control")); err != nil {
		t.Fatalf("SetStoreDir: %v", err)
	}
	return h, clk
}

type gpuStreamClient struct {
	t    *testing.T
	conn net.Conn
	br   *bufio.Reader
}

func openGPUStream(t *testing.T, h *GPUControlHub) *gpuStreamClient {
	t.Helper()
	c1, c2 := net.Pipe()
	_ = c1.SetDeadline(time.Now().Add(5 * time.Second))
	go h.HandleStream(c2)
	t.Cleanup(func() { _ = c1.Close() })
	return &gpuStreamClient{t: t, conn: c1, br: bufio.NewReaderSize(c1, 64*1024)}
}

func (c *gpuStreamClient) writeEnv(env gpucontrol.Envelope) {
	c.t.Helper()
	raw, err := json.Marshal(env)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.conn.Write(append(raw, '\n')); err != nil {
		c.t.Fatalf("write envelope: %v", err)
	}
}

func (c *gpuStreamClient) writeRaw(line string) {
	c.t.Helper()
	if _, err := c.conn.Write([]byte(line)); err != nil {
		c.t.Fatalf("write raw: %v", err)
	}
}

func (c *gpuStreamClient) readReply() (gpucontrol.Reply, error) {
	line, err := gpucontrol.ReadLine(c.br, gpucontrol.MaxControlReply)
	if err != nil {
		return gpucontrol.Reply{}, err
	}
	var rep gpucontrol.Reply
	if err := json.Unmarshal(line, &rep); err != nil {
		return rep, err
	}
	return rep, nil
}

type gpuTestAgent struct {
	AgentID string
	SiteID  string
	Priv    ed25519.PrivateKey
	Pub     ed25519.PublicKey
}

func enrollGPUAgent(t *testing.T, h *GPUControlHub, name string) *gpuTestAgent {
	t.Helper()
	token, siteID, _, err := h.IssueEnrollmentToken("admin", 600)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(gpucontrol.EnrollRequest{Token: token, AgentName: name, AgentVersion: "2.0.0-test", PublicKey: pub})
	reqID, _ := gpucontrol.NewRequestID()
	env := gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll, RequestID: reqID, Payload: payload}
	if err := gpucontrol.SignEnvelope(priv, &env); err != nil {
		t.Fatal(err)
	}
	c := openGPUStream(t, h)
	c.writeEnv(env)
	rep, err := c.readReply()
	if err != nil || !rep.OK {
		t.Fatalf("enroll reply: %+v err=%v", rep, err)
	}
	if rep.Protocol != gpucontrol.Protocol || rep.Type != gpucontrol.TypeEnroll || rep.RequestID != reqID || !gpucontrol.VerifyReply(h.serverPub, rep) {
		t.Fatalf("enroll reply not properly signed/bound: %+v", rep)
	}
	var er gpucontrol.EnrollReply
	if err := json.Unmarshal(rep.Payload, &er); err != nil {
		t.Fatalf("decode enroll reply: %v", err)
	}
	if !gpucontrol.ValidGatewayID(er.AgentID) || !gpucontrol.ValidSiteID(er.SiteID) || er.SiteID != siteID || er.ServerID != h.serverID || !bytes.Equal(er.ServerPublicKey, h.serverPub) {
		t.Fatalf("enroll reply fields: %+v", er)
	}
	return &gpuTestAgent{AgentID: er.AgentID, SiteID: er.SiteID, Priv: priv, Pub: pub}
}

func gpuAuthedExchange(t *testing.T, h *GPUControlHub, a *gpuTestAgent, typ string, payload any) gpucontrol.Reply {
	t.Helper()
	c := openGPUStream(t, h)
	req1, _ := gpucontrol.NewRequestID()
	c.writeEnv(gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeChallenge, AgentID: a.AgentID, RequestID: req1})
	r1, err := c.readReply()
	if err != nil || !r1.OK {
		t.Fatalf("challenge reply: %+v err=%v", r1, err)
	}
	if !gpucontrol.VerifyReply(h.serverPub, r1) || r1.RequestID != req1 || r1.ServerID != h.serverID {
		t.Fatalf("challenge reply signing/binding: %+v", r1)
	}
	var chal gpucontrol.ChallengeReply
	if err := json.Unmarshal(r1.Payload, &chal); err != nil || chal.Challenge == "" || chal.ServerID != h.serverID {
		t.Fatalf("challenge payload: %+v err=%v", chal, err)
	}
	rawPayload, _ := json.Marshal(payload)
	req2, _ := gpucontrol.NewRequestID()
	env2 := gpucontrol.Envelope{
		Protocol: gpucontrol.Protocol, Type: typ, AgentID: a.AgentID, RequestID: req2,
		Challenge: chal.Challenge, Payload: rawPayload,
	}
	if err := gpucontrol.SignEnvelope(a.Priv, &env2); err != nil {
		t.Fatal(err)
	}
	c.writeEnv(env2)
	r2, err := c.readReply()
	if err != nil {
		t.Fatalf("read second reply: %v", err)
	}
	if r2.Protocol != gpucontrol.Protocol || r2.RequestID != req2 || r2.ServerID != h.serverID || !gpucontrol.VerifyReply(h.serverPub, r2) {
		t.Fatalf("second reply signing/binding: %+v", r2)
	}
	return r2
}

func gpuSyncCall(t *testing.T, h *GPUControlHub, a *gpuTestAgent, req gpucontrol.SyncRequest) (gpucontrol.Reply, gpucontrol.SyncReply) {
	t.Helper()
	rep := gpuAuthedExchange(t, h, a, gpucontrol.TypeSync, req)
	var sr gpucontrol.SyncReply
	if rep.OK {
		if err := json.Unmarshal(rep.Payload, &sr); err != nil {
			t.Fatalf("decode sync reply: %v", err)
		}
	}
	return rep, sr
}

const (
	gpuTestHostID   = "gh_0123456789abcdef"
	gpuTestMinerID  = "xmrig-main"
	gpuTestDeviceID = "nvidia:0"
	gpuTestTplID    = "gmt_01234567"
	gpuTestTplSRB   = "gmt_00112233"
)

func testGPUInventory() *gpucontrol.InventorySnapshot {
	return &gpucontrol.InventorySnapshot{
		CapturedAtTs: 1800000000,
		Hosts: []gpucontrol.GPUHost{{
			HostID: gpuTestHostID, Hostname: "RIG-A", DisplayName: "Rig A", LANIP: "192.168.1.50", Online: true,
			Capabilities: gpucontrol.HostCapabilities{MinerControl: true, TemplateApply: true, HostReboot: true, Tuning: true, TuningBackends: []string{"nvidia-smi"}},
			GPUs: []gpucontrol.GPUDevice{{
				DeviceID: gpuTestDeviceID, Vendor: "NVIDIA", Model: "RTX 4070", TuningCaps: gpucontrol.TuningCapabilities{
					PowerLimit:    &gpucontrol.TuningRange{Supported: true, Min: 100, Max: 250, Step: 1, Backend: "nvidia-smi"},
					CoreClockLock: &gpucontrol.TuningRange{Supported: true, Min: 300, Max: 3500, Step: 1, Backend: "nvidia-smi"},
					MemClockLock:  &gpucontrol.TuningRange{Supported: true, Min: 400, Max: 16000, Step: 1, Backend: "nvidia-smi"},
					Reset:         true,
				},
			}},
			Miners: []gpucontrol.GPUMinerInstance{{
				MinerID: gpuTestMinerID, Kind: gpucontrol.MinerKindXMRig, Running: true, APIOK: true,
				PoolSummary: &gpucontrol.PoolSummary{PoolCount: 1, PoolHostMasked: "p***.example.com"},
			}},
		}},
	}
}

func testGPUTemplateSummaries() []gpucontrol.TemplateSummary {
	return []gpucontrol.TemplateSummary{
		{TemplateID: gpuTestTplID, Name: "XMRig Main", MinerKind: gpucontrol.MinerKindXMRig, Coin: "XMR", PoolCount: 1},
		{TemplateID: gpuTestTplSRB, Name: "SRB Main", MinerKind: gpucontrol.MinerKindSRB, Coin: "XMR", PoolCount: 1},
	}
}

func seedGPUGateway(t *testing.T, h *GPUControlHub, clk *gpuTestClock, name string) *gpuTestAgent {
	t.Helper()
	a := enrollGPUAgent(t, h, name)
	rep, sr := gpuSyncCall(t, h, a, gpucontrol.SyncRequest{
		AgentVersion: "2.0.0-test", Capabilities: []string{"inventory", "miner_control", "template_apply", "tuning", "host_reboot"},
		TemplateSummaries: testGPUTemplateSummaries(), Inventory: testGPUInventory(),
	})
	if !rep.OK || !sr.Accepted {
		t.Fatalf("seed sync failed: %+v %+v", rep, sr)
	}
	return a
}

func TestGPUHubEnrollmentAndSyncInventory(t *testing.T) {
	h, clk := newGPUHubForTest(t)
	token, siteID, _, err := h.IssueEnrollmentToken("admin", 600)
	if err != nil || !gpucontrol.ValidEnrollmentToken(token) || !gpucontrol.ValidSiteID(siteID) {
		t.Fatalf("issue token: %q %q %v", token, siteID, err)
	}
	// Token plaintext is never persisted.
	stateRaw, _ := os.ReadFile(h.stateFile)
	if strings.Contains(string(stateRaw), token) || !strings.Contains(string(stateRaw), gpucontrol.HashToken(token)) {
		t.Fatalf("token persisted incorrectly: %s", stateRaw)
	}
	// Reusing the same token fails after first enrollment.
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	payload, _ := json.Marshal(gpucontrol.EnrollRequest{Token: token, AgentName: "gw-1", AgentVersion: "test", PublicKey: pub})
	reqID, _ := gpucontrol.NewRequestID()
	env := gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll, RequestID: reqID, Payload: payload}
	_ = gpucontrol.SignEnvelope(priv, &env)
	c := openGPUStream(t, h)
	c.writeEnv(env)
	rep, err := c.readReply()
	if err != nil || !rep.OK || !gpucontrol.VerifyReply(h.serverPub, rep) {
		t.Fatalf("first enroll: %+v %v", rep, err)
	}
	var er gpucontrol.EnrollReply
	_ = json.Unmarshal(rep.Payload, &er)
	agent := &gpuTestAgent{AgentID: er.AgentID, SiteID: er.SiteID, Priv: priv, Pub: pub}

	req2, _ := gpucontrol.NewRequestID()
	env2 := gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll, RequestID: req2, Payload: payload}
	_ = gpucontrol.SignEnvelope(priv, &env2)
	c2 := openGPUStream(t, h)
	c2.writeEnv(env2)
	rep2, _ := c2.readReply()
	if rep2.OK || rep2.ErrorCode != "invalid_token" || !gpucontrol.VerifyReply(h.serverPub, rep2) {
		t.Fatalf("token reuse reply: %+v", rep2)
	}
	// Invalid signature on enroll (different key) fails.
	pub3, priv3, _ := ed25519.GenerateKey(rand.Reader)
	tok3, _, _, _ := h.IssueEnrollmentToken("admin", 600)
	p3, _ := json.Marshal(gpucontrol.EnrollRequest{Token: tok3, AgentName: "x", PublicKey: pub3})
	env3 := gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll, RequestID: "req_1234567890", Payload: p3}
	_ = gpucontrol.SignEnvelope(priv, &env3) // wrong key
	c3 := openGPUStream(t, h)
	c3.writeEnv(env3)
	rep3, _ := c3.readReply()
	if rep3.OK || rep3.ErrorCode != "invalid_signature" {
		t.Fatalf("bad enroll signature: %+v", rep3)
	}
	_ = priv3

	// Unknown agent challenge rejected.
	unknown := &gpuTestAgent{AgentID: "gga_ffffffffffffffffffff", Priv: priv, Pub: pub}
	cu := openGPUStream(t, h)
	cu.writeEnv(gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeChallenge, AgentID: unknown.AgentID, RequestID: "req_abcdefgh12345678"})
	ru, _ := cu.readReply()
	if ru.OK || ru.ErrorCode != "unknown_agent" {
		t.Fatalf("unknown agent challenge: %+v", ru)
	}

	// Sync with strict JSON rejects unknown fields.
	cStrict := openGPUStream(t, h)
	rq1, _ := gpucontrol.NewRequestID()
	cStrict.writeEnv(gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeChallenge, AgentID: agent.AgentID, RequestID: rq1})
	chRep, _ := cStrict.readReply()
	var chal gpucontrol.ChallengeReply
	_ = json.Unmarshal(chRep.Payload, &chal)
	badPayload := []byte(`{"agent_version":"1","unknown_field":true}`)
	rq2, _ := gpucontrol.NewRequestID()
	envBad := gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeSync, AgentID: agent.AgentID, RequestID: rq2, Challenge: chal.Challenge, Payload: badPayload}
	_ = gpucontrol.SignEnvelope(agent.Priv, &envBad)
	cStrict.writeEnv(envBad)
	badRep, _ := cStrict.readReply()
	if badRep.OK || badRep.ErrorCode != "invalid_request" {
		t.Fatalf("strict JSON not enforced: %+v", badRep)
	}

	// Valid sync stores normalized inventory and template summaries.
	repSync, sr := gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{
		AgentVersion: "2.0.0-test", Capabilities: []string{"inventory", "miner_control", "tuning", "bogus"},
		TemplateSummaries: testGPUTemplateSummaries(), Inventory: testGPUInventory(),
	})
	if !repSync.OK || !sr.Accepted || sr.HeartbeatSec != gpucontrol.HeartbeatSec || len(sr.Pending) != 0 {
		t.Fatalf("sync reply: %+v %+v", repSync, sr)
	}
	hosts := h.ListHosts(clk.Now().Unix(), agent.AgentID)
	if len(hosts) != 1 || !hosts[0].Online || hosts[0].HostID != gpuTestHostID || hosts[0].AgentOnline != true ||
		len(hosts[0].GPUs) != 1 || len(hosts[0].Miners) != 1 || hosts[0].Stale {
		t.Fatalf("hosts view: %+v", hosts)
	}
	gws := h.ListGateways(clk.Now().Unix())
	if len(gws) != 1 || !gws[0].Online || gws[0].HostCount != 1 || gws[0].OnlineHostCount != 1 || gws[0].GPUCount != 1 || gws[0].MinerCount != 1 {
		t.Fatalf("gateway view: %+v", gws)
	}
	caps := h.agents[agent.AgentID].Capabilities
	for _, c := range caps {
		if c == "bogus" {
			t.Fatalf("bogus capability stored: %+v", caps)
		}
	}
	ov := h.Overview(clk.Now().Unix())
	if ov.Summary.Gateways != 1 || ov.Summary.OnlineGateways != 1 || ov.Summary.Hosts != 1 || ov.Summary.OnlineHosts != 1 ||
		ov.Summary.GPUs != 1 || ov.Summary.MinersRunning != 1 || len(ov.Templates) != 2 {
		t.Fatalf("overview: %+v", ov)
	}
	invRaw, _ := os.ReadFile(h.invFile)
	if len(invRaw) == 0 || strings.Contains(string(invRaw), token) {
		t.Fatalf("inventory file invalid: %s", invRaw)
	}
	// Stale inventory becomes offline after 45s.
	clk.Advance(46 * time.Second)
	hosts = h.ListHosts(clk.Now().Unix(), "")
	if len(hosts) != 1 || hosts[0].Online || !hosts[0].Stale {
		t.Fatalf("stale host view: %+v", hosts)
	}
}

func TestGPUHubOperationsLifecycleDispatchAndIdempotency(t *testing.T) {
	h, clk := newGPUHubForTest(t)
	h.SetSwitches(true, true, true)
	allowMaintenance := true
	h.SetMaintenanceCheck(func(nowSec int64) bool { return allowMaintenance })
	agent := seedGPUGateway(t, h, clk, "gw-1")
	targets := []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: gpuTestMinerID}}

	allowMaintenance = false
	if _, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionMinerStart, targets, gpucontrol.OperationParams{}, false, "idem-maint-001"); err == nil {
		t.Fatal("maintenance window not enforced")
	} else {
		var ae *gpuAPIError
		if !errors.As(err, &ae) || ae.Code != "outside_maintenance_window" {
			t.Fatalf("maintenance error: %v", err)
		}
	}
	pf, err := h.Preflight(agent.AgentID, gpucontrol.ActionMinerStart, targets, gpucontrol.OperationParams{}, false)
	if err != nil || pf.Eligible || pf.BlockedCode != "outside_maintenance_window" {
		t.Fatalf("preflight maintenance: %+v %v", pf, err)
	}
	allowMaintenance = true

	op, replayed, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionMinerStart, targets, gpucontrol.OperationParams{}, false, "idem-start-001")
	if err != nil || replayed || op.State != gpucontrol.StateQueued || op.Summary.Total != 1 || !gpucontrol.ValidOperationID(op.ID) {
		t.Fatalf("create op: %+v replayed=%v err=%v", op, replayed, err)
	}
	opAgain, replayed, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionMinerStart, targets, gpucontrol.OperationParams{}, false, "idem-start-001")
	if err != nil || !replayed || opAgain.ID != op.ID {
		t.Fatalf("idempotent replay: %+v replayed=%v err=%v", opAgain, replayed, err)
	}
	if _, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionMinerRestart, targets, gpucontrol.OperationParams{}, false, "idem-start-001"); err == nil {
		t.Fatal("idempotency conflict not detected")
	} else {
		var ae *gpuAPIError
		if !errors.As(err, &ae) || ae.Code != "idempotency_conflict" {
			t.Fatalf("conflict err: %v", err)
		}
	}
	// Busy gateway blocks a second active operation.
	if _, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionRefresh, nil, gpucontrol.OperationParams{}, false, "idem-refresh-01"); err == nil {
		t.Fatal("agent_busy not enforced")
	} else {
		var ae *gpuAPIError
		if !errors.As(err, &ae) || ae.Code != "agent_busy" {
			t.Fatalf("busy err: %v", err)
		}
	}

	// First sync dispatches; immediate second sync does not redeliver before lease.
	rep, sr := gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Inventory: testGPUInventory()})
	if !rep.OK || len(sr.Pending) != 1 || sr.Pending[0].ID != op.ID || sr.Pending[0].Action != gpucontrol.ActionMinerStart ||
		len(sr.Pending[0].Targets) != 1 || sr.Pending[0].Targets[0].MinerID != gpuTestMinerID {
		t.Fatalf("first dispatch: %+v %+v", rep, sr)
	}
	rep, sr = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test"})
	if !rep.OK || len(sr.Pending) != 0 || sr.PendingSkipped != 1 {
		t.Fatalf("lease should suppress redelivery: %+v %+v", rep, sr)
	}
	view, _ := h.GetOperation(op.ID)
	if view.State != gpucontrol.StateDispatched || view.DeliveryAttempts != 1 {
		t.Fatalf("dispatched view: %+v", view)
	}
	clk.Advance(31 * time.Second)
	rep, sr = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test"})
	if !rep.OK || len(sr.Pending) != 1 || sr.Pending[0].ID != op.ID {
		t.Fatalf("lease redelivery: %+v %+v", rep, sr)
	}

	// Running ACK then terminal result.
	rep, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateRunning}}})
	if !rep.OK {
		t.Fatalf("running ack: %+v", rep)
	}
	view, _ = h.GetOperation(op.ID)
	if view.State != gpucontrol.StateRunning {
		t.Fatalf("running state: %+v", view)
	}
	// Invalid result: all targets ok but state says failed -> state mismatch rejected.
	badResult := []gpucontrol.OperationResult{{TargetKey: targets[0].Key(), HostID: gpuTestHostID, MinerID: gpuTestMinerID, Status: gpucontrol.ResultOK}}
	rep, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateFailed, Results: badResult}}})
	if rep.OK || rep.ErrorCode != "state_mismatch" {
		t.Fatalf("state mismatch not rejected: %+v", rep)
	}
	rep, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateSucceeded, Results: badResult}}})
	if !rep.OK {
		t.Fatalf("terminal update rejected: %+v", rep)
	}
	view, _ = h.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded || !view.Terminal || view.Summary.Total != 1 || view.Summary.OK != 1 || len(view.Results) != 1 || view.EndedAtTs == 0 {
		t.Fatalf("terminal view: %+v", view)
	}
	// Re-report same terminal state idempotent; conflicting late state ignored.
	rep, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateSucceeded, Results: badResult}}})
	if !rep.OK {
		t.Fatalf("idempotent terminal report: %+v", rep)
	}
	rep, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateFailed, Results: badResult}}})
	if !rep.OK {
		t.Fatalf("late conflicting report should be ignored: %+v", rep)
	}
	view, _ = h.GetOperation(op.ID)
	if view.State != gpucontrol.StateSucceeded {
		t.Fatalf("terminal state rewritten: %+v", view)
	}
	// Terminal idempotent replay returns same operation.
	opReplay, replayed, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionMinerStart, targets, gpucontrol.OperationParams{}, false, "idem-start-001")
	if err != nil || !replayed || opReplay.ID != op.ID || opReplay.State != gpucontrol.StateSucceeded {
		t.Fatalf("terminal replay: %+v %v %v", opReplay, replayed, err)
	}

	// Cancel queued operation.
	op2, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionRefresh, nil, gpucontrol.OperationParams{}, false, "idem-refresh-02")
	if err != nil {
		t.Fatalf("create refresh: %v", err)
	}
	if err := h.CancelOperation(op2.ID, "admin"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := h.CancelOperation(op2.ID, "admin"); err == nil {
		t.Fatal("cancel terminal op succeeded")
	}
	view2, _ := h.GetOperation(op2.ID)
	if view2.State != gpucontrol.StateCancelled || !view2.Terminal {
		t.Fatalf("cancelled view: %+v", view2)
	}

	// Expiry: queued op expires before dispatch; dispatched/running becomes unknown.
	op3, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionRefresh, nil, gpucontrol.OperationParams{}, false, "idem-expire-01")
	if err != nil {
		t.Fatalf("create for expiry: %v", err)
	}
	clk.Advance(time.Duration(gpucontrol.OperationTTLSec+1) * time.Second)
	view3, _ := h.GetOperation(op3.ID)
	if view3.State != gpucontrol.StateExpired || view3.ErrorCode != "operation_expired" {
		t.Fatalf("expired op: %+v", view3)
	}
	// Dispatch then expire -> unknown/result_timeout (refresh allowed even disabled, but enabled here).
	rep, sr = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Inventory: testGPUInventory()})
	if !rep.OK {
		t.Fatalf("resync after ttl: %+v", rep)
	}
	op4, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionRefresh, nil, gpucontrol.OperationParams{}, false, "idem-expire-02")
	if err != nil {
		t.Fatalf("create op4: %v", err)
	}
	rep, sr = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test"})
	if !rep.OK || len(sr.Pending) != 1 || sr.Pending[0].ID != op4.ID {
		t.Fatalf("dispatch op4: %+v %+v", rep, sr)
	}
	clk.Advance(time.Duration(gpucontrol.OperationTTLSec+1) * time.Second)
	view4, _ := h.GetOperation(op4.ID)
	if view4.State != gpucontrol.StateUnknown || view4.ErrorCode != "result_timeout" {
		t.Fatalf("timeout op: %+v", view4)
	}
}

func TestGPUHubRiskCapabilityAndSwitchGates(t *testing.T) {
	h, clk := newGPUHubForTest(t)
	h.SetSwitches(true, true, true)
	agent := seedGPUGateway(t, h, clk, "gw-1")
	hostTarget := []gpucontrol.Target{{HostID: gpuTestHostID}}
	devTarget := []gpucontrol.Target{{HostID: gpuTestHostID, DeviceID: gpuTestDeviceID}}
	watts := 180
	badW := 300
	fan := 60
	core := 50
	cases := []struct {
		name     string
		action   string
		targets  []gpucontrol.Target
		params   gpucontrol.OperationParams
		ack      bool
		key      string
		wantCode string
		wantHTTP int
	}{
		{"host reboot needs risk ack", gpucontrol.ActionHostReboot, hostTarget, gpucontrol.OperationParams{}, false, "idem-gate-0001", "risk_ack_required", 422},
		{"host reboot success", gpucontrol.ActionHostReboot, hostTarget, gpucontrol.OperationParams{DelaySec: 15}, true, "idem-gate-0002", "", 0},
		{"tuning out of probed range", gpucontrol.ActionTunePower, devTarget, gpucontrol.OperationParams{Watts: &badW}, true, "idem-gate-0003", "out_of_range", 422},
		{"tuning coarse invalid", gpucontrol.ActionTunePower, devTarget, gpucontrol.OperationParams{Watts: func() *int { v := 49; return &v }()}, true, "idem-gate-0004", "invalid_params", 400},
		{"fan unsupported", gpucontrol.ActionTuneFan, devTarget, gpucontrol.OperationParams{FanMode: "manual", FanPercent: &fan}, true, "idem-gate-0005", "capability_unsupported", 422},
		{"clock unsupported", gpucontrol.ActionTuneClocks, devTarget, gpucontrol.OperationParams{CoreOffsetMHz: &core}, true, "idem-gate-0006", "capability_unsupported", 422},
		{"device not found", gpucontrol.ActionTunePower, []gpucontrol.Target{{HostID: gpuTestHostID, DeviceID: "nvidia:9"}}, gpucontrol.OperationParams{Watts: &watts}, true, "idem-gate-0007", "device_not_found", 422},
		{"template not found", gpucontrol.ActionApplyTemplate, []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: gpuTestMinerID}}, gpucontrol.OperationParams{TemplateID: "gmt_ffffffff"}, false, "idem-gate-0008", "template_not_found", 422},
		{"template kind mismatch", gpucontrol.ActionApplyTemplate, []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: gpuTestMinerID}}, gpucontrol.OperationParams{TemplateID: gpuTestTplSRB}, false, "idem-gate-0009", "template_kind_mismatch", 422},
		{"miner not found", gpucontrol.ActionMinerStart, []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: "missing"}}, gpucontrol.OperationParams{}, false, "idem-gate-0010", "miner_not_found", 422},
		{"host not found", gpucontrol.ActionRefresh, []gpucontrol.Target{{HostID: "gh_ffffffffffffffff"}}, gpucontrol.OperationParams{}, false, "idem-gate-0011", "host_not_found", 422},
		{"unknown agent", gpucontrol.ActionRefresh, nil, gpucontrol.OperationParams{}, false, "idem-gate-0012", "unknown_agent", 404},
		{"tune profile parsed and lock validated", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--cclk 1470 --mclk 5001 --pl 180"}, true, "idem-gate-0013", "", 0},
		{"tune profile structured lock", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{Watts: &watts, CoreClockLockMHz: func() *int { v := 1470; return &v }(), MemClockLockMHz: func() *int { v := 5001; return &v }()}, true, "idem-gate-0014", "", 0},
		{"tune profile fan unsupported on nvidia-smi", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--fan 70 --pl 180"}, true, "idem-gate-0015", "capability_unsupported", 422},
		{"tune profile offset unsupported on nvidia-smi", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--coff 100 --pl 180"}, true, "idem-gate-0016", "capability_unsupported", 422},
		{"tune profile malformed", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--pl nope"}, true, "idem-gate-0017", "invalid_params", 400},
		{"tune profile needs risk ack", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--pl 180"}, false, "idem-gate-0018", "risk_ack_required", 422},
		{"tune profile mixed raw and structured rejected", gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--pl 180", Watts: &watts}, true, "idem-gate-0019", "invalid_params", 400},
	}
	agentID := agent.AgentID
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			aid := agentID
			if c.name == "unknown agent" {
				aid = "gga_ffffffffffffffffffff"
			}
			_, _, err := h.CreateOperation("admin", aid, c.action, c.targets, c.params, c.ack, c.key)
			if c.wantCode == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				for _, op := range h.ListOperations("", aid) {
					if op.State == gpucontrol.StateQueued {
						_ = h.CancelOperation(op.ID, "admin")
					}
				}
				return
			}
			var ae *gpuAPIError
			if !errors.As(err, &ae) || ae.Code != c.wantCode || ae.Status != c.wantHTTP {
				t.Fatalf("err=%v want code=%s status=%d", err, c.wantCode, c.wantHTTP)
			}
		})
	}
	// Switch gates.
	h.SetSwitches(false, true, true)
	if _, _, err := h.CreateOperation("admin", agentID, gpucontrol.ActionMinerStart, []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: gpuTestMinerID}}, gpucontrol.OperationParams{}, false, "idem-gate-0100"); err == nil {
		t.Fatal("master switch off accepted")
	} else if ae := new(gpuAPIError); !errors.As(err, &ae) || ae.Code != "gpu_control_disabled" {
		t.Fatalf("master switch err: %v", err)
	}
	h.SetSwitches(true, false, false)
	if _, _, err := h.CreateOperation("admin", agentID, gpucontrol.ActionTunePower, devTarget, gpucontrol.OperationParams{Watts: &watts}, true, "idem-gate-0101"); err == nil {
		t.Fatal("tuning switch off accepted")
	} else if ae := new(gpuAPIError); !errors.As(err, &ae) || ae.Code != "tuning_disabled" {
		t.Fatalf("tuning switch err: %v", err)
	}
	if _, _, err := h.CreateOperation("admin", agentID, gpucontrol.ActionHostReboot, hostTarget, gpucontrol.OperationParams{}, true, "idem-gate-0102"); err == nil {
		t.Fatal("host reboot switch off accepted")
	} else if ae := new(gpuAPIError); !errors.As(err, &ae) || ae.Code != "host_reboot_disabled" {
		t.Fatalf("reboot switch err: %v", err)
	}
	h.SetSwitches(true, true, true)
	// Valid tuning & template creations succeed.
	opTune, _, err := h.CreateOperation("admin", agentID, gpucontrol.ActionTunePower, devTarget, gpucontrol.OperationParams{Watts: &watts}, true, "idem-gate-0200")
	if err != nil || opTune.State != gpucontrol.StateQueued {
		t.Fatalf("valid tuning create: %v", err)
	}
	_ = h.CancelOperation(opTune.ID, "admin")
	opTpl, _, err := h.CreateOperation("admin", agentID, gpucontrol.ActionApplyTemplate, []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: gpuTestMinerID}}, gpucontrol.OperationParams{TemplateID: gpuTestTplID}, false, "idem-gate-0201")
	if err != nil || opTpl.State != gpucontrol.StateQueued {
		t.Fatalf("valid template create: %v", err)
	}
	_ = h.CancelOperation(opTpl.ID, "admin")
	opProf, _, err := h.CreateOperation("admin", agentID, gpucontrol.ActionTuneProfile, devTarget, gpucontrol.OperationParams{ProfileText: "--cclk 1470 --mclk 5001 --pl 180"}, true, "idem-gate-0202")
	if err != nil || opProf.State != gpucontrol.StateQueued || gpucontrol.RiskForAction(gpucontrol.ActionTuneProfile) != gpucontrol.RiskHigh || !opProf.AcknowledgedRisk {
		t.Fatalf("valid tune_profile create: %+v err=%v", opProf, err)
	}
	if opProf.Params.ProfileText != "" || opProf.Params.Watts == nil || *opProf.Params.Watts != 180 ||
		opProf.Params.CoreClockLockMHz == nil || *opProf.Params.CoreClockLockMHz != 1470 ||
		opProf.Params.MemClockLockMHz == nil || *opProf.Params.MemClockLockMHz != 5001 {
		t.Fatalf("resolved tune_profile params: %+v", opProf.Params)
	}
	_ = h.CancelOperation(opProf.ID, "admin")

	// Revoked agent cannot challenge (and therefore cannot sync).
	if err := h.RevokeAgent(agentID, "admin"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	c := openGPUStream(t, h)
	c.writeEnv(gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeChallenge, AgentID: agentID, RequestID: "req_revoked12345678"})
	repRev, _ := c.readReply()
	if repRev.OK || repRev.ErrorCode != "agent_revoked" {
		t.Fatalf("revoked challenge: %+v", repRev)
	}
}

func TestGPUHubStorePersistenceAndAudit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "gpu-control")
	clk := &gpuTestClock{now: time.Unix(1800000000, 0)}
	h := NewGPUControlHub()
	h.nowFn = clk.Now
	if err := h.SetStoreDir(dir); err != nil {
		t.Fatal(err)
	}
	h.SetSwitches(true, true, true)
	seed := func() *gpuTestAgent {
		// enroll + sync using shared helpers
		a := enrollGPUAgent(t, h, "gw-persist")
		rep, sr := gpuSyncCall(t, h, a, gpucontrol.SyncRequest{
			AgentVersion: "2.0.0-test", Capabilities: []string{"inventory", "miner_control"},
			TemplateSummaries: testGPUTemplateSummaries(), Inventory: testGPUInventory(),
		})
		if !rep.OK || !sr.Accepted {
			t.Fatalf("sync: %+v %+v", rep, sr)
		}
		return a
	}
	agent := seed()
	targets := []gpucontrol.Target{{HostID: gpuTestHostID, MinerID: gpuTestMinerID}}
	op, _, err := h.CreateOperation("admin", agent.AgentID, gpucontrol.ActionMinerStart, targets, gpucontrol.OperationParams{}, false, "idem-persist-01")
	if err != nil {
		t.Fatal(err)
	}
	_, sr := gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test"})
	if len(sr.Pending) != 1 {
		t.Fatalf("dispatch: %+v", sr)
	}
	_, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateRunning}}})
	_, _ = gpuSyncCall(t, h, agent, gpucontrol.SyncRequest{AgentVersion: "test", Updates: []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateSucceeded, Results: []gpucontrol.OperationResult{{
		TargetKey: targets[0].Key(), HostID: gpuTestHostID, MinerID: gpuTestMinerID, Status: gpucontrol.ResultOK, Code: "started",
	}}}}})
	origServerID, origPub := h.serverID, append(ed25519.PublicKey(nil), h.serverPub...)

	// Append a truncated/corrupt journal tail line; reload must recover.
	j, err := os.OpenFile(filepath.Join(dir, "operations.ndjson"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = j.WriteString(`{"schema_version":"aerotunnel-gpu-control-journal-v1","kind":"operation","operation":{`)
	_ = j.Close()

	h2 := NewGPUControlHub()
	h2.nowFn = clk.Now
	if err := h2.SetStoreDir(dir); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if h2.serverID != origServerID || !bytes.Equal(h2.serverPub, origPub) {
		t.Fatal("server identity not persisted")
	}
	if h2.agents[agent.AgentID] == nil || h2.inventories[agent.AgentID] == nil {
		t.Fatalf("agent/inventory not restored: %+v", h2.agents)
	}
	view, err := h2.GetOperation(op.ID)
	if err != nil || view.State != gpucontrol.StateSucceeded || view.Summary.OK != 1 || len(view.Results) != 1 || view.Results[0].Code != "started" {
		t.Fatalf("operation not restored: %+v %v", view, err)
	}
	events := h2.ListAudit(100)
	if len(events) < 3 {
		t.Fatalf("audit events not restored: %+v", events)
	}
	// No secrets in state/journal files (no wallet/password/token).
	stateRaw, _ := os.ReadFile(filepath.Join(dir, "sites-agents.json"))
	journalRaw, _ := os.ReadFile(filepath.Join(dir, "operations.ndjson"))
	for name, content := range map[string]string{"state": string(stateRaw), "journal": string(journalRaw)} {
		if strings.Contains(content, "WALLET") || strings.Contains(content, "PASS_SECRET") {
			t.Fatalf("%s leaked secret", name)
		}
	}
	// Audit settings change helper.
	if err := h2.AuditSettingsChange("admin", "更新 GPU 控制安全设置"); err != nil {
		t.Fatal(err)
	}
	if evs := h2.ListAudit(1); len(evs) != 1 || evs[0].Kind != "settings_changed" {
		t.Fatalf("settings audit: %+v", evs)
	}
	// Corrupt state file schema is rejected.
	badDir := filepath.Join(t.TempDir(), "bad")
	_ = os.MkdirAll(badDir, 0o700)
	_ = os.WriteFile(filepath.Join(badDir, "sites-agents.json"), []byte(`{"schema_version":"bad"}`), 0o600)
	if err := NewGPUControlHub().SetStoreDir(badDir); err == nil {
		t.Fatal("bad schema accepted")
	}
}

func TestGPUControlRouterIsolationAndHTTPAPI(t *testing.T) {
	h, clk := newGPUHubForTest(t)
	ts := &TunnelServer{gpuControl: h}
	// Router: GPU protocol goes to GPU hub; unknown GPU version gets signed unsupported_protocol.
	c1, c2 := net.Pipe()
	_ = c1.SetDeadline(time.Now().Add(5 * time.Second))
	go ts.handleControlStream(c2)
	_, _ = c1.Write([]byte(`{"protocol":"aerotunnel-gpu-control-v1","type":"challenge","agent_id":"gga_ffffffffffffffffffff","request_id":"req_router12345678"}` + "\n"))
	br := bufio.NewReader(c1)
	line, err := gpucontrol.ReadLine(br, gpucontrol.MaxControlReply)
	if err != nil {
		t.Fatalf("router reply read: %v", err)
	}
	var rep gpucontrol.Reply
	_ = json.Unmarshal(line, &rep)
	if rep.Protocol != gpucontrol.Protocol || rep.ErrorCode != "unknown_agent" || !gpucontrol.VerifyReply(h.serverPub, rep) {
		t.Fatalf("router gpu reply: %+v", rep)
	}
	_ = c1.Close()
	c3, c4 := net.Pipe()
	_ = c3.SetDeadline(time.Now().Add(5 * time.Second))
	go ts.handleControlStream(c4)
	_, _ = c3.Write([]byte(`{"protocol":"aerotunnel-gpu-control-v9","type":"challenge","request_id":"req_router12345678"}` + "\n"))
	line2, err := gpucontrol.ReadLine(bufio.NewReader(c3), gpucontrol.MaxControlReply)
	if err != nil {
		t.Fatalf("router unknown version read: %v", err)
	}
	var rep2 gpucontrol.Reply
	_ = json.Unmarshal(line2, &rep2)
	if rep2.OK || rep2.ErrorCode != gpucontrol.ErrCodeUnsupportedProtocol || !gpucontrol.VerifyReply(h.serverPub, rep2) {
		t.Fatalf("router unknown version reply: %+v", rep2)
	}
	_ = c3.Close()

	// HTTP API: build PanelServer with temp server config.
	dir := t.TempDir()
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server-config.json"))
	if err != nil {
		t.Fatalf("server config: %v", err)
	}
	p := &PanelServer{cfg: cfg, gpuControl: h}
	h.SetSwitches(false, false, false)
	agent := seedGPUGateway(t, h, clk, "gw-http")
	call := func(method, path, body string, headers map[string]string) (int, map[string]any) {
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		if !p.handleGPUControlRoute(rec, req, req.URL.Path) {
			t.Fatalf("route not handled: %s", path)
		}
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	if code, out := call(http.MethodGet, "/api/gpu-control/overview", "", nil); code != 200 || out["ok"] != true {
		t.Fatalf("overview api: %d %v", code, out)
	}
	if code, out := call(http.MethodGet, "/api/gpu-control/gateways", "", nil); code != 200 || len(out["gateways"].([]any)) != 1 {
		t.Fatalf("gateways api: %d %v", code, out)
	}
	code, out := call(http.MethodPost, "/api/gpu-control/gateways/enroll-token", `{"ttl_sec":600}`, nil)
	if code != 200 || out["ok"] != true || !gpucontrol.ValidEnrollmentToken(out["token"].(string)) {
		t.Fatalf("enroll token api: %d %v", code, out)
	}
	if code, out := call(http.MethodGet, "/api/gpu-control/hosts?agent_id="+agent.AgentID, "", nil); code != 200 || len(out["hosts"].([]any)) != 1 {
		t.Fatalf("hosts api: %d %v", code, out)
	}
	if code, out := call(http.MethodGet, "/api/gpu-control/templates", "", nil); code != 200 || len(out["templates"].([]any)) != 2 {
		t.Fatalf("templates api: %d %v", code, out)
	}
	// Settings POST persists to config and hub.
	if code, out := call(http.MethodPost, "/api/gpu-control/settings", `{"enabled":true,"tuning_enabled":true,"host_reboot_enabled":false}`, nil); code != 200 || out["ok"] != true {
		t.Fatalf("settings post: %d %v", code, out)
	}
	if en, tu, rb := h.Switches(); !en || !tu || rb {
		t.Fatalf("hub switches after settings: %v %v %v", en, tu, rb)
	}
	reloaded, _, err := config.LoadOrCreateServerConfig(filepath.Join(dir, "server-config.json"))
	if err != nil || !reloaded.GPUControlEnabled || !reloaded.GPUTuningEnabled || reloaded.GPUHostRebootEnabled {
		t.Fatalf("settings not persisted: %v %+v", err, reloaded)
	}
	// Operations API: preflight + create + get + cancel.
	targets := []map[string]string{{"host_id": gpuTestHostID, "miner_id": gpuTestMinerID}}
	opBody, _ := json.Marshal(map[string]any{
		"agent_id": agent.AgentID, "action": gpucontrol.ActionMinerStart, "targets": targets, "acknowledge_risk": false, "idempotency_key": "idem-http-0001",
	})
	code, out = call(http.MethodPost, "/api/gpu-control/operations", string(opBody), map[string]string{"Idempotency-Key": "idem-http-0001"})
	if code != 201 || out["ok"] != true {
		t.Fatalf("create op api: %d %v", code, out)
	}
	opID := out["operation"].(map[string]any)["id"].(string)
	if code, out := call(http.MethodGet, "/api/gpu-control/operations/"+opID, "", nil); code != 200 || out["operation"].(map[string]any)["state"] != gpucontrol.StateQueued {
		t.Fatalf("get op api: %d %v", code, out)
	}
	if code, out := call(http.MethodPost, "/api/gpu-control/operations/"+opID+"/cancel", "", nil); code != 200 || out["operation"].(map[string]any)["state"] != gpucontrol.StateCancelled {
		t.Fatalf("cancel op api: %d %v", code, out)
	}
	if code, out := call(http.MethodGet, "/api/gpu-control/nope", "", nil); code != 404 || out["ok"] != false {
		t.Fatalf("not found api: %d %v", code, out)
	}
	if code, out := call(http.MethodPost, "/api/gpu-control/overview", "", nil); code != 405 || out["ok"] != false {
		t.Fatalf("method not allowed api: %d %v", code, out)
	}
	// Revoke via API.
	if code, out := call(http.MethodPost, "/api/gpu-control/gateways/"+agent.AgentID+"/revoke", "", nil); code != 200 || out["ok"] != true {
		t.Fatalf("revoke api: %d %v", code, out)
	}
}
