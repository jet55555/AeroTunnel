package gpucontrol

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
)

func TestEnvelopeSignVerify(t *testing.T) {
	pub, prv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	env := Envelope{
		Protocol:  Protocol,
		Type:      TypeSync,
		AgentID:   "gga_0123456789abcdef",
		RequestID: "req_0123456789abcdef0123456789abcdef",
		Challenge: "chal",
		Payload:   json.RawMessage(`{"ok":true}`),
	}
	if err := SignEnvelope(prv, &env); err != nil {
		t.Fatalf("sign: %v", err)
	}
	if !VerifyEnvelope(pub, env) {
		t.Fatal("expected valid envelope signature")
	}
	if VerifyEnvelope(otherPub, env) {
		t.Fatal("wrong public key must not verify")
	}

	tampered := env
	tampered.Payload = json.RawMessage(`{"ok":false}`)
	if VerifyEnvelope(pub, tampered) {
		t.Fatal("tampered payload must not verify")
	}
	tampered = env
	tampered.Type = TypeUnenroll
	if VerifyEnvelope(pub, tampered) {
		t.Fatal("tampered type must not verify")
	}
	tampered = env
	tampered.Signature = "not-base64!"
	if VerifyEnvelope(pub, tampered) {
		t.Fatal("malformed signature must not verify")
	}
	if err := SignEnvelope(nil, &env); err == nil {
		t.Fatal("nil key must fail")
	}
}

func TestReplySignVerify(t *testing.T) {
	pub, prv, _ := ed25519.GenerateKey(rand.Reader)
	rep := Reply{
		Protocol:  Protocol,
		Type:      TypeSync,
		OK:        true,
		RequestID: "req_1",
		ServerID:  "gsrv_1",
		Payload:   json.RawMessage(`{"accepted":true}`),
	}
	if err := SignReply(prv, &rep); err != nil {
		t.Fatalf("sign reply: %v", err)
	}
	if !VerifyReply(pub, rep) {
		t.Fatal("expected valid reply signature")
	}
	for name, mutate := range map[string]func(*Reply){
		"ok":      func(r *Reply) { r.OK = false },
		"error":   func(r *Reply) { r.Error = "x" },
		"payload": func(r *Reply) { r.Payload = json.RawMessage(`{}`) },
	} {
		bad := rep
		mutate(&bad)
		if VerifyReply(pub, bad) {
			t.Fatalf("mutated %s must not verify", name)
		}
	}
}

func TestRandomIDsAndTokens(t *testing.T) {
	req, err := NewRequestID()
	if err != nil || !strings.HasPrefix(req, "req_") || len(req) < 16 {
		t.Fatalf("NewRequestID = %q, %v", req, err)
	}
	gw, _ := NewGatewayID()
	if !ValidGatewayID(gw) {
		t.Fatalf("gateway id invalid: %q", gw)
	}
	site, _ := NewSiteID()
	if !ValidSiteID(site) {
		t.Fatalf("site id invalid: %q", site)
	}
	op, _ := NewOperationID()
	if !ValidOperationID(op) {
		t.Fatalf("operation id invalid: %q", op)
	}
	host, _ := NewRandomID("gh_", 8)
	if !ValidHostID(host) {
		t.Fatalf("host id invalid: %q", host)
	}
	tpl, _ := NewRandomID("gmt_", 8)
	if !ValidTemplateID(tpl) {
		t.Fatalf("template id invalid: %q", tpl)
	}
	ch1, _ := NewChallenge()
	ch2, _ := NewChallenge()
	if ch1 == ch2 || len(ch1) < 40 {
		t.Fatalf("challenges not random: %q %q", ch1, ch2)
	}
	tok, err := NewEnrollmentToken()
	if err != nil || !ValidEnrollmentToken(tok) || !strings.HasPrefix(tok, "gct_") {
		t.Fatalf("enrollment token invalid: %q %v", tok, err)
	}
	if hash := HashToken(tok); len(hash) != 64 || hash != HashToken(tok) || strings.ContainsAny(hash, "ABCDEF") {
		t.Fatalf("token hash invalid: %q", hash)
	}
	if tok2, err := NewEnrollmentToken(); err != nil || tok2 == tok {
		t.Fatalf("enrollment tokens not unique: %q %q %v", tok, tok2, err)
	}
	if ValidEnrollmentToken("gct_short") || ValidEnrollmentToken("fct_0123456789abcdef0123456789abcdef") || ValidEnrollmentToken("") {
		t.Fatal("invalid tokens accepted")
	}
}

func TestKeyEncodeDecode(t *testing.T) {
	pub, prv, _ := ed25519.GenerateKey(rand.Reader)
	seed, err := EncodePrivateSeed(prv)
	if err != nil {
		t.Fatalf("encode seed: %v", err)
	}
	got, err := DecodePrivateSeed(seed)
	if err != nil || !got.Equal(prv) {
		t.Fatalf("decode seed mismatch: %v", err)
	}
	pubText := EncodeKey(pub)
	gotPub, err := DecodePublicKey(pubText)
	if err != nil || !gotPub.Equal(pub) {
		t.Fatalf("decode public key mismatch: %v", err)
	}
	if _, err := DecodePublicKey("bad"); err == nil {
		t.Fatal("bad public key accepted")
	}
	if _, err := DecodePrivateSeed("bad"); err == nil {
		t.Fatal("bad private seed accepted")
	}
}
