package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"
)

func TestCertHolderHotSwapAndInspect(t *testing.T) {
	dir := t.TempDir()
	c1, err := EnsureSelfSignedCert(filepath.Join(dir, "a.crt"), filepath.Join(dir, "a.key"), "10.0.0.1")
	if err != nil {
		t.Fatalf("gen cert1: %v", err)
	}
	h := NewCertHolder(c1)
	info1 := h.Inspect()
	if !info1.IsSelfSigned || info1.IsExpired || info1.DaysRemaining < 3000 {
		t.Fatalf("unexpected info1: %+v", info1)
	}

	c2, err := EnsureSelfSignedCert(filepath.Join(dir, "b.crt"), filepath.Join(dir, "b.key"), "node.example.org")
	if err != nil {
		t.Fatalf("gen cert2: %v", err)
	}
	h.Set(c2)
	got, err := h.GetCertificate(nil)
	if err != nil || got == nil {
		t.Fatalf("GetCertificate failed: %v", err)
	}
	info2 := h.Inspect()
	found := false
	for _, d := range info2.DNSNames {
		if d == "node.example.org" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected node.example.org in DNSNames, got %+v", info2.DNSNames)
	}
}

func TestACMEJWKThumbprint(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	tp := jwkThumbprint(&key.PublicKey)
	raw, err := base64.RawURLEncoding.DecodeString(tp)
	if err != nil || len(raw) != 32 {
		t.Fatalf("expected 32-byte SHA256 base64url thumbprint, got %q (len=%d, err=%v)", tp, len(raw), err)
	}
}

func TestLoginLimiterBruteForceLockout(t *testing.T) {
	lim := NewLoginLimiter(3, 60_000_000_000, 60_000_000_000) // 3 fails -> 60s lockout
	ip := "203.0.113.9:51234"
	if ok, _ := lim.Check(ip); !ok {
		t.Fatal("fresh IP should be allowed")
	}
	lim.RecordFailure(ip)
	lim.RecordFailure(ip)
	if ok, _ := lim.Check(ip); !ok {
		t.Fatal("2 failures (<3) should still be allowed")
	}
	locked, sec := lim.RecordFailure(ip)
	if !locked || sec <= 0 {
		t.Fatalf("3rd failure should trigger lockout, got locked=%v sec=%d", locked, sec)
	}
	if ok, retry := lim.Check("203.0.113.9:60000"); ok || retry <= 0 {
		t.Fatalf("same IP from different source port must be blocked, got ok=%v retry=%d", ok, retry)
	}
	// Unrelated IP remains unaffected
	if ok, _ := lim.Check("198.51.100.2:12345"); !ok {
		t.Fatal("other IP should not be affected")
	}
	lim.RecordSuccess(ip)
	if ok, _ := lim.Check(ip); !ok {
		t.Fatal("RecordSuccess should clear lockout")
	}
}
