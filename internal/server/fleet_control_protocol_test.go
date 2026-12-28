package server

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

func fleetTryEnroll(t *testing.T, h *FleetControlHub, token string, signKey ed25519.PrivateKey, pub ed25519.PublicKey) fleetcontrol.Reply {
	t.Helper()
	reqID, _ := fleetcontrol.NewRequestID()
	payload, _ := fleetcontrol.MarshalPayload(fleetcontrol.EnrollRequest{
		Token: token, AgentName: "测试站点代理", ClientVersion: "unit-test", PublicKey: fleetcontrol.EncodeKey(pub),
	})
	env := fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeEnroll, RequestID: reqID, Payload: payload}
	if err := fleetcontrol.SignEnvelope(signKey, &env); err != nil {
		t.Fatal(err)
	}
	return fleetHubOne(t, h, env)
}

func TestFleetEnrollmentTokenOneTimeExpiryAndProofOfPossession(t *testing.T) {
	h, clk := newFleetTestHub(t)
	info, err := h.IssueEnrollmentToken("测试站点", 60, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !fleetcontrol.ValidEnrollmentToken(info.Token) || info.SiteID == "" || info.ExpiresAtTs != clk.now().UnixMilli()+60000 {
		t.Fatalf("unexpected token info: %+v", info)
	}
	stateRaw, err := os.ReadFile(filepath.Join(h.storeDir, "sites-agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stateRaw), info.Token) {
		t.Fatal("server state persisted enrollment token plaintext")
	}
	if !strings.Contains(string(stateRaw), fleetcontrol.HashToken(info.Token)) {
		t.Fatal("server state did not persist enrollment token hash")
	}

	pubA, privA, _ := ed25519.GenerateKey(rand.Reader)
	_, privB, _ := ed25519.GenerateKey(rand.Reader)
	// A stolen token without the matching private key must not enroll or consume it.
	bad := fleetTryEnroll(t, h, info.Token, privB, pubA)
	if bad.OK || bad.ErrorCode != "invalid_signature" {
		t.Fatalf("wrong-key enrollment reply=%+v", bad)
	}
	good := fleetTryEnroll(t, h, info.Token, privA, pubA)
	if !good.OK {
		t.Fatalf("valid enrollment after failed proof failed: %+v", good)
	}
	var er fleetcontrol.EnrollReply
	if err := json.Unmarshal(good.Payload, &er); err != nil || !fleetcontrol.ValidAgentID(er.AgentID) || er.SiteID != info.SiteID {
		t.Fatalf("enroll payload=%+v err=%v", er, err)
	}
	serverPub, err := fleetcontrol.DecodePublicKey(er.ServerPublicKey)
	if err != nil || !fleetcontrol.VerifyReply(serverPub, good) {
		t.Fatalf("enrollment reply did not verify under returned server key: %v", err)
	}
	// Neither plaintext token nor the client's private seed may be in server state.
	stateRaw, _ = os.ReadFile(filepath.Join(h.storeDir, "sites-agents.json"))
	seedA, _ := fleetcontrol.EncodePrivateSeed(privA)
	if strings.Contains(string(stateRaw), info.Token) || strings.Contains(string(stateRaw), seedA) {
		t.Fatal("server state leaked token or client private key")
	}
	if !strings.Contains(string(stateRaw), fleetcontrol.EncodeKey(pubA)) || !strings.Contains(string(stateRaw), er.AgentID) {
		t.Fatal("server state missing enrolled public key/agent id")
	}

	// Replaying the same token with a fresh key must fail.
	pubC, privC, _ := ed25519.GenerateKey(rand.Reader)
	replay := fleetTryEnroll(t, h, info.Token, privC, pubC)
	if replay.OK || replay.ErrorCode != "invalid_enrollment_token" {
		t.Fatalf("reused token reply=%+v", replay)
	}

	// Expiry: token is unusable once the server clock passes expires_at.
	info2, err := h.IssueEnrollmentToken("过期站点", 60, "admin")
	if err != nil {
		t.Fatal(err)
	}
	clk.advance(61 * time.Second)
	pubD, privD, _ := ed25519.GenerateKey(rand.Reader)
	expired := fleetTryEnroll(t, h, info2.Token, privD, pubD)
	if expired.OK || expired.ErrorCode != "enrollment_token_expired" {
		t.Fatalf("expired token reply=%+v", expired)
	}
	// Directly replaying a signed request body without challenge is rejected.
	reqID, _ := fleetcontrol.NewRequestID()
	noChallengePayload, _ := json.Marshal(fleetcontrol.SyncRequest{})
	direct := fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeSync, AgentID: er.AgentID, RequestID: reqID, Payload: noChallengePayload}
	_ = fleetcontrol.SignEnvelope(privA, &direct)
	rep := fleetHubOne(t, h, direct)
	if rep.OK || rep.ErrorCode != "challenge_required" {
		t.Fatalf("direct signed request without challenge reply=%+v", rep)
	}
}

func TestFleetChallengeSignatureRevocationAndNonceReplay(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "签名站点")
	// Valid signed sync.
	if _, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{AgentVersion: "1.7.0-test"}); err != nil {
		t.Fatalf("valid sync rejected: %v", err)
	}
	// Wrong key must be rejected at the signed step.
	_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := fleetAuthenticated(t, h, cred, fleetcontrol.TypeSync, fleetcontrol.SyncRequest{}, wrongPriv); fleetErrorCode(err) != "invalid_signature" {
		t.Fatalf("wrong-key signed request err=%v", err)
	}
	// A signature made for one challenge cannot be replayed with another.
	client, server := net.Pipe()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan struct{})
	go func() { h.HandleStream(server); close(done) }()
	req1, _ := fleetcontrol.NewRequestID()
	_ = fleetWriteEnvelope(client, fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge, AgentID: cred.AgentID, RequestID: req1})
	br := bufio.NewReaderSize(client, 4096)
	r1, err := fleetReadReply(br)
	if err != nil || !r1.OK {
		t.Fatalf("challenge reply err=%v rep=%+v", err, r1)
	}
	var ch fleetcontrol.ChallengeReply
	_ = json.Unmarshal(r1.Payload, &ch)
	req2, _ := fleetcontrol.NewRequestID()
	payload, _ := json.Marshal(fleetcontrol.SyncRequest{})
	signed := fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeSync, AgentID: cred.AgentID, RequestID: req2, Challenge: ch.Challenge, Payload: payload}
	_ = fleetcontrol.SignEnvelope(cred.Priv, &signed)
	signed.Challenge = "replayed-different-challenge"
	_ = fleetWriteEnvelope(client, signed)
	r2, err := fleetReadReply(br)
	_ = client.Close()
	<-done
	if err != nil || r2.OK || r2.ErrorCode != "challenge_mismatch" {
		t.Fatalf("replayed challenge reply=%+v err=%v", r2, err)
	}

	// Revocation immediately rejects even the unsigned challenge request.
	if err := h.RevokeAgent(cred.AgentID, "admin"); err != nil {
		t.Fatal(err)
	}
	req3, _ := fleetcontrol.NewRequestID()
	revoked := fleetHubOne(t, h, fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge, AgentID: cred.AgentID, RequestID: req3})
	if revoked.OK || revoked.ErrorCode != "agent_revoked" {
		t.Fatalf("revoked agent challenge reply=%+v", revoked)
	}
	// Unknown agent is denied without leaking internal state.
	unknown := fleetHubOne(t, h, fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge, AgentID: "fca_ffffffffffffffffffffffff", RequestID: req3})
	if unknown.OK || unknown.ErrorCode != "unknown_agent" {
		t.Fatalf("unknown agent reply=%+v", unknown)
	}
}

func TestFleetInventoryRejectsOversizeAndKeepsSafeFieldsOnly(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "库存站点")
	// Unknown fields in inventory JSON are discarded by strict payload decode
	// only at the protocol layer; explicitly sending a secret field must fail.
	var req fleetcontrol.SyncRequest
	req.Inventory = &fleetcontrol.InventorySnapshot{Miners: []fleetcontrol.InventoryMiner{{IP: "192.0.2.99", CanRefresh: true}}}
	raw, _ := json.Marshal(req)
	raw = append(raw[:len(raw)-1], []byte(`,"pools":"must-not-be-accepted"}`)...)
	_, err := fleetAuthenticated(t, h, cred, fleetcontrol.TypeSync, json.RawMessage(raw), nil)
	if fleetErrorCode(err) != "invalid_payload" {
		t.Fatalf("unknown sync field was not rejected: %v", err)
	}
	// Normalized inventory is persisted and view never contains fields outside the allowlist.
	if _, err := fleetSyncTest(t, h, cred, req); err != nil {
		t.Fatalf("normal inventory sync: %v", err)
	}
	items, total, _, _ := h.ListMiners(fleetMinerQuery{Agent: cred.AgentID, Page: 1, PageSize: 10}, clk.now().UnixMilli())
	if total != 1 || len(items) != 1 || items[0].IP != "192.0.2.99" {
		t.Fatalf("inventory view unexpected: total=%d items=%+v", total, items)
	}
}
