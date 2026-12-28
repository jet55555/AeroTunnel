package server

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

type fleetTestClock struct{ t time.Time }

func (c *fleetTestClock) now() time.Time          { return c.t }
func (c *fleetTestClock) advance(d time.Duration) { c.t = c.t.Add(d) }

type fleetTestCred struct {
	AgentID string
	SiteID  string
	Pub     ed25519.PublicKey
	Priv    ed25519.PrivateKey
}

func newFleetTestHub(t *testing.T) (*FleetControlHub, *fleetTestClock) {
	t.Helper()
	clock := &fleetTestClock{t: time.UnixMilli(1800000000000)}
	h := NewFleetControlHub()
	h.nowFn = clock.now
	if err := h.SetStoreDir(filepath.Join(t.TempDir(), "fleet-control")); err != nil {
		t.Fatalf("SetStoreDir: %v", err)
	}
	return h, clock
}

func fleetWriteEnvelope(conn net.Conn, env fleetcontrol.Envelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	for len(raw) > 0 {
		n, err := conn.Write(raw)
		if err != nil {
			return err
		}
		raw = raw[n:]
	}
	return nil
}

func fleetReadReply(br *bufio.Reader) (fleetcontrol.Reply, error) {
	var rep fleetcontrol.Reply
	line, err := fleetcontrol.ReadLine(br, fleetcontrol.MaxControlReply)
	if err != nil {
		return rep, err
	}
	if err := json.Unmarshal(line, &rep); err != nil {
		return rep, err
	}
	return rep, nil
}

// fleetHubOne sends a single-line request (enroll or unsigned challenge) over
// a net.Pipe-backed private stream and returns the signed reply.
func fleetHubOne(t *testing.T, h *FleetControlHub, env fleetcontrol.Envelope) fleetcontrol.Reply {
	t.Helper()
	client, server := net.Pipe()
	_ = client.SetDeadline(time.Now().Add(4 * time.Second))
	done := make(chan struct{})
	go func() { h.HandleStream(server); close(done) }()
	if err := fleetWriteEnvelope(client, env); err != nil {
		t.Fatalf("write envelope: %v", err)
	}
	reply, err := fleetReadReply(bufio.NewReaderSize(client, 4096))
	_ = client.Close()
	<-done
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if !fleetcontrol.VerifyReply(h.serverPub, reply) {
		t.Fatalf("server reply signature did not verify: %+v", reply)
	}
	return reply
}

func fleetTestEnroll(t *testing.T, h *FleetControlHub, token, name string) fleetTestCred {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	reqID, _ := fleetcontrol.NewRequestID()
	payload, _ := fleetcontrol.MarshalPayload(fleetcontrol.EnrollRequest{
		Token: token, AgentName: name, ClientVersion: "unit-test", PublicKey: fleetcontrol.EncodeKey(pub),
	})
	env := fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeEnroll, RequestID: reqID, Payload: payload}
	if err := fleetcontrol.SignEnvelope(priv, &env); err != nil {
		t.Fatal(err)
	}
	rep := fleetHubOne(t, h, env)
	if !rep.OK {
		t.Fatalf("enroll failed: code=%s error=%s", rep.ErrorCode, rep.Error)
	}
	var er fleetcontrol.EnrollReply
	if err := json.Unmarshal(rep.Payload, &er); err != nil {
		t.Fatal(err)
	}
	return fleetTestCred{AgentID: er.AgentID, SiteID: er.SiteID, Pub: pub, Priv: priv}
}

type fleetHubReplyError struct {
	Code    string
	Message string
}

func (e *fleetHubReplyError) Error() string { return e.Code + ": " + e.Message }

// fleetAuthenticated performs the two-line challenge + signed request exchange
// over one private stream. It returns a typed reply error when server OK=false.
func fleetAuthenticated(t *testing.T, h *FleetControlHub, cred fleetTestCred, typ string, payload any, signWith ed25519.PrivateKey) (fleetcontrol.Reply, error) {
	t.Helper()
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return fleetcontrol.Reply{}, err
	}
	req1, _ := fleetcontrol.NewRequestID()
	client, server := net.Pipe()
	_ = client.SetDeadline(time.Now().Add(4 * time.Second))
	done := make(chan struct{})
	go func() { h.HandleStream(server); close(done) }()
	br := bufio.NewReaderSize(client, 16*1024)
	if err := fleetWriteEnvelope(client, fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge,
		AgentID: cred.AgentID, RequestID: req1,
	}); err != nil {
		t.Fatalf("write challenge request: %v", err)
	}
	r1, err := fleetReadReply(br)
	if err != nil {
		t.Fatalf("read challenge reply: %v", err)
	}
	if !fleetcontrol.VerifyReply(h.serverPub, r1) || !r1.OK {
		_ = client.Close()
		<-done
		t.Fatalf("bad signed challenge reply: %+v", r1)
	}
	var ch fleetcontrol.ChallengeReply
	if err := json.Unmarshal(r1.Payload, &ch); err != nil || ch.Challenge == "" {
		t.Fatalf("challenge payload invalid: %+v err=%v", ch, err)
	}
	req2, _ := fleetcontrol.NewRequestID()
	env := fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: typ, AgentID: cred.AgentID, RequestID: req2,
		Challenge: ch.Challenge, Payload: rawPayload,
	}
	key := signWith
	if key == nil {
		key = cred.Priv
	}
	if err := fleetcontrol.SignEnvelope(key, &env); err != nil {
		t.Fatal(err)
	}
	if err := fleetWriteEnvelope(client, env); err != nil {
		t.Fatalf("write signed request: %v", err)
	}
	r2, err := fleetReadReply(br)
	_ = client.Close()
	<-done
	if err != nil {
		t.Fatalf("read signed reply: %v", err)
	}
	if !fleetcontrol.VerifyReply(h.serverPub, r2) {
		t.Fatalf("authenticated reply signature did not verify: %+v", r2)
	}
	if !r2.OK {
		return r2, &fleetHubReplyError{Code: r2.ErrorCode, Message: r2.Error}
	}
	return r2, nil
}

func fleetSyncTest(t *testing.T, h *FleetControlHub, cred fleetTestCred, req fleetcontrol.SyncRequest) (fleetcontrol.SyncReply, error) {
	t.Helper()
	rep, err := fleetAuthenticated(t, h, cred, fleetcontrol.TypeSync, req, nil)
	if err != nil {
		return fleetcontrol.SyncReply{}, err
	}
	var sr fleetcontrol.SyncReply
	if err := json.Unmarshal(rep.Payload, &sr); err != nil {
		t.Fatalf("decode sync reply: %v", err)
	}
	return sr, nil
}

func fleetErrorCode(err error) string {
	var re *fleetHubReplyError
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

func fleetSeedAgent(t *testing.T, h *FleetControlHub, clk *fleetTestClock, name string) fleetTestCred {
	t.Helper()
	info, err := h.IssueEnrollmentToken(name, 120, "admin")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	cred := fleetTestEnroll(t, h, info.Token, name+"-agent")
	// Give the agent one heartbeat and a two-miner allowlisted inventory.
	sr, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{
		AgentVersion: "1.7.0-test", Capabilities: []string{"refresh"},
		Inventory: &fleetcontrol.InventorySnapshot{CapturedAtTs: clk.now().UnixMilli(), Miners: []fleetcontrol.InventoryMiner{
			{IP: "192.0.2.10", Brand: "antminer", Model: "S21", Status: "online", CanWrite: true, CanRefresh: true, CanBlink: true, CanPowerMode: true, CanReboot: true, CanSetPools: true, CanSetNetwork: true, CanTag: true, HashrateGHS: 200000, PowerWatts: 3500},
			{IP: "192.0.2.11", Brand: "whatsminer", Model: "M63", Status: "online", CanWrite: true, CanRefresh: true, CanBlink: true, CanPowerMode: true, CanReboot: true, CanSetPools: true, CanSetNetwork: true, CanTag: true, HashrateGHS: 190000, PowerWatts: 3400},
		}},
	})
	if err != nil {
		t.Fatalf("seed sync: %v", err)
	}
	if len(sr.Pending) != 0 {
		t.Fatalf("unexpected pending on seed sync: %+v", sr)
	}
	return cred
}
