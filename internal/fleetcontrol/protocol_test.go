package fleetcontrol

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func testKey(seed byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	return priv.Public().(ed25519.PublicKey), priv
}

func TestProtocolGoldenVectorAndTamperRejection(t *testing.T) {
	pub, priv := testKey(0x42)
	env := Envelope{
		Protocol: Protocol, Type: TypeSync, AgentID: "fca_0123456789abcdef01234567",
		RequestID: "req_0123456789abcdef0123456789abcdef",
		Challenge: "challenge-value-for-vector",
		Payload:   json.RawMessage(`{"x":1}`),
	}
	msg := EnvelopeSigningMessage(env)
	sum := sha256.Sum256(msg)
	// Fixed protocol vector: changing domain tags, field order or payload hashing
	// must show up here as a deliberate protocol version bump.
	if got, want := hex.EncodeToString(sum[:]), "5af64867eab84db952ea2f90896bb27e0c801d8615f01132667f573c67daf9ea"; got != want {
		t.Fatalf("golden signing message hash=%s want %s message=%q", got, want, msg)
	}
	if err := SignEnvelope(priv, &env); err != nil {
		t.Fatal(err)
	}
	if !VerifyEnvelope(pub, env) {
		t.Fatal("valid signed envelope was rejected")
	}
	otherPub, _ := testKey(0x43)
	if VerifyEnvelope(otherPub, env) {
		t.Fatal("envelope verified under the wrong public key")
	}
	cases := []func(*Envelope){
		func(e *Envelope) { e.Type = TypeUnenroll },
		func(e *Envelope) { e.AgentID = "fca_ffffffffffffffffffffffff" },
		func(e *Envelope) { e.RequestID = "req_ffffffffffffffffffffffffffffffff" },
		func(e *Envelope) { e.Challenge = "other-challenge" },
		func(e *Envelope) { e.Payload = json.RawMessage(`{"x":2}`) },
		func(e *Envelope) { e.Signature = "" },
	}
	for i, mutate := range cases {
		cp := env
		mutate(&cp)
		if VerifyEnvelope(pub, cp) {
			t.Fatalf("tampered envelope case %d still verified", i)
		}
	}
}

func TestReplySignatureAndDomainSeparation(t *testing.T) {
	pub, priv := testKey(0x55)
	payload, _ := json.Marshal(ChallengeReply{Challenge: "abc", ExpiresTs: 123456, ServerID: "fcs_0123456789abcdef"})
	r := Reply{
		Protocol: Protocol, Type: "challenge", OK: true, RequestID: "req_0123456789abcdef0123456789abcdef",
		ServerID: "fcs_0123456789abcdef", Payload: payload,
	}
	if err := SignReply(priv, &r); err != nil {
		t.Fatal(err)
	}
	if !VerifyReply(pub, r) {
		t.Fatal("valid signed reply was rejected")
	}
	cp := r
	cp.Payload = json.RawMessage(`{"challenge":"evil","expires_at_ts":999999,"server_id":"fcs_0123456789abcdef"}`)
	if VerifyReply(pub, cp) {
		t.Fatal("tampered reply payload verified")
	}
	cp = r
	cp.OK = false
	if VerifyReply(pub, cp) {
		t.Fatal("tampered reply status verified")
	}
	// A valid client-request signature must not be reusable as a server reply.
	env := Envelope{Protocol: Protocol, Type: "challenge", RequestID: "req_0123456789abcdef0123456789abcdef", Signature: r.Signature}
	_ = env
	if string(EnvelopeSigningMessage(env)) == string(ReplySigningMessage(r)) {
		t.Fatal("client and server signing domains collided")
	}
}

func TestRandomIdentifiersAndTokenHashing(t *testing.T) {
	token, hash, err := NewEnrollmentToken()
	if err != nil || !ValidEnrollmentToken(token) || hash == "" || hash == token {
		t.Fatalf("token=%q hash=%q err=%v", token, hash, err)
	}
	if HashToken(token) != hash {
		t.Fatal("token hash is not deterministic")
	}
	token2, _, _ := NewEnrollmentToken()
	if token2 == token {
		t.Fatal("two generated tokens collided")
	}
	for i := 0; i < 20; i++ {
		id, err := NewRequestID()
		if err != nil || !ValidRequestID(id) {
			t.Fatalf("request id=%q err=%v", id, err)
		}
		ch, err := NewChallenge()
		if err != nil || len(ch) != 43 {
			t.Fatalf("challenge=%q err=%v", ch, err)
		}
	}
}

func TestNormalizeTargetsInventoryAndSummary(t *testing.T) {
	got, err := NormalizeTargets([]string{" 192.0.2.10 ", "192.0.2.10", "192.0.2.11"})
	if err != nil || len(got) != 2 || got[0] != "192.0.2.10" || got[1] != "192.0.2.11" {
		t.Fatalf("normalize targets=%v err=%v", got, err)
	}
	if _, err := NormalizeTargets(nil); err == nil {
		t.Fatal("empty targets accepted")
	}
	if _, err := NormalizeTargets([]string{"192.0.2.10", "not-an-ip"}); err == nil {
		t.Fatal("invalid target accepted")
	}
	many := make([]string, MaxTargetsPerOp+1)
	for i := range many {
		many[i] = "192.0.2.1"
	}
	if _, err := NormalizeTargets(many); err == nil {
		t.Fatal("over-limit target list accepted before dedupe")
	}

	inv, err := NormalizeInventory(&InventorySnapshot{Miners: []InventoryMiner{
		{IP: "192.0.2.10", Brand: "antminer\n<script>", Tag: "\x00bad"},
		{IP: "192.0.2.11", Brand: "whatsminer"},
	}})
	if err != nil || len(inv.Miners) != 2 || inv.Miners[0].Brand != "antminer <script>" || inv.Miners[0].Tag != "bad" {
		t.Fatalf("inventory sanitize=%+v err=%v", inv, err)
	}
	if _, err := NormalizeInventory(&InventorySnapshot{Miners: []InventoryMiner{{IP: "192.0.2.10"}, {IP: "192.0.2.10"}}}); err == nil {
		t.Fatal("duplicate inventory IP accepted")
	}

	sum, state, final, err := SummarizeResults([]string{"192.0.2.10", "192.0.2.11"}, []OperationResult{
		{IP: "192.0.2.10", Status: ResultOK},
	})
	if err != nil || state != StatePartial || sum.Total != 2 || sum.OK != 1 || sum.Failed != 1 || len(final) != 2 || final[1].Code != "missing_result" {
		t.Fatalf("partial/missing summary sum=%+v state=%s final=%+v err=%v", sum, state, final, err)
	}
	sum, state, _, err = SummarizeResults([]string{"192.0.2.10", "192.0.2.11"}, []OperationResult{
		{IP: "192.0.2.10", Status: ResultOK}, {IP: "192.0.2.11", Status: ResultOK},
	})
	if err != nil || state != StateSucceeded || sum.OK != 2 {
		t.Fatalf("succeeded summary=%+v state=%s err=%v", sum, state, err)
	}
	sum, state, _, err = SummarizeResults([]string{"192.0.2.10", "192.0.2.11"}, []OperationResult{
		{IP: "192.0.2.10", Status: ResultOK}, {IP: "192.0.2.11", Status: ResultFailed},
	})
	if err != nil || state != StatePartial || sum.OK != 1 || sum.Failed != 1 {
		t.Fatalf("partial summary=%+v state=%s err=%v", sum, state, err)
	}
	if _, _, _, err := SummarizeResults([]string{"192.0.2.10"}, []OperationResult{{IP: "192.0.2.99", Status: ResultOK}}); err == nil {
		t.Fatal("result for unrelated target accepted")
	}
}
