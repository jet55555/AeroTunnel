package gpucontrol

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testToken() []byte {
	t := make([]byte, 32)
	for i := range t {
		t[i] = byte(i*7 + 3)
	}
	return t
}

func TestLANRequestSignVerify(t *testing.T) {
	token := testToken()
	now := time.Unix(1800000000, 0)
	ts := now.Unix()
	nonce := "0123456789abcdef0123456789abcdef"
	body := []byte(`{"hello":"world"}`)
	sig := SignLANRequest(token, "POST", "/v1/miners/x/start", ts, nonce, body)
	cache := NewNonceCache(120*time.Second, 128)

	// Method is covered verbatim (no implicit case folding).
	lower := SignLANRequest(token, "post", "/v1/miners/x/start", ts, nonce, body)
	if lower == sig {
		t.Fatal("method case must affect request signature")
	}
	if err := VerifyLANRequest(token, "post", "/v1/miners/x/start", ts, nonce, body, lower, now, nil); err != nil {
		t.Fatalf("lowercase method signature rejected: %v", err)
	}

	if err := VerifyLANRequest(token, "POST", "/v1/miners/x/start", ts, nonce, body, sig, now, cache); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	if err := VerifyLANRequest(token, "POST", "/v1/miners/x/start", ts, nonce, body, sig, now, cache); !errors.Is(err, ErrLANReplay) {
		t.Fatalf("replay err=%v", err)
	}
	nonce2 := "fedcba9876543210fedcba9876543210"
	bad := strings.Repeat("0", len(sig))
	if err := VerifyLANRequest(token, "POST", "/v1/x", ts, nonce2, body, bad, now, cache); !errors.Is(err, ErrLANBadSignature) {
		t.Fatalf("bad signature err=%v", err)
	}
	good := SignLANRequest(token, "POST", "/v1/x", ts, nonce2, body)
	if err := VerifyLANRequest(token, "POST", "/v1/x", ts, nonce2, body, good, now, cache); err != nil {
		t.Fatalf("nonce consumed by bad signature: %v", err)
	}
	for name, check := range map[string]error{
		"body":   VerifyLANRequest(token, "POST", "/v1/x", ts, nonce2, []byte(`{"x":1}`), good, now, nil),
		"token":  VerifyLANRequest(append(append([]byte{}, token...), 1), "POST", "/v1/x", ts, nonce2, body, good, now, nil),
		"method": VerifyLANRequest(token, "GET", "/v1/x", ts, nonce2, body, good, now, nil),
		"path":   VerifyLANRequest(token, "POST", "/v1/y", ts, nonce2, body, good, now, nil),
		"ts":     VerifyLANRequest(token, "POST", "/v1/x", ts+1, nonce2, body, good, now, nil),
	} {
		if !errors.Is(check, ErrLANBadSignature) {
			t.Errorf("tampered %s: err=%v", name, check)
		}
	}
	if err := VerifyLANRequest(token, "POST", "/v1/x", ts-61, nonce2, body, good, now, nil); !errors.Is(err, ErrLANExpired) {
		t.Fatalf("expired err=%v", err)
	}
	if err := VerifyLANRequest(token, "POST", "/v1/x", ts+61, nonce2, body, good, now, nil); !errors.Is(err, ErrLANExpired) {
		t.Fatalf("future err=%v", err)
	}
	for _, edge := range []int64{ts - 60, ts + 60} {
		edgeSig := SignLANRequest(token, "POST", "/v1/x", edge, nonce2, body)
		if err := VerifyLANRequest(token, "POST", "/v1/x", edge, nonce2, body, edgeSig, now, nil); err != nil {
			t.Errorf("timestamp edge %d rejected: %v", edge, err)
		}
	}
	if err := VerifyLANRequest(token, "POST", "/v1/x", ts, "short", body, good, now, nil); !errors.Is(err, ErrLANBadRequest) {
		t.Fatalf("short nonce err=%v", err)
	}
	exactNonce := "0123456789abcdef"
	exactSig := SignLANRequest(token, "POST", "/v1/x", ts, exactNonce, body)
	if err := VerifyLANRequest(token, "POST", "/v1/x", ts, exactNonce, body, exactSig, now, nil); err != nil {
		t.Fatalf("16-char nonce rejected: %v", err)
	}
}

func TestNonceCacheConcurrentTTLAndBound(t *testing.T) {
	cache := NewNonceCache(100*time.Second, 8)
	now := time.Unix(1800000000, 0)
	var okCount int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if cache.CheckAndStore("same-nonce-0123456789", now) {
				atomic.AddInt32(&okCount, 1)
			}
		}()
	}
	wg.Wait()
	if okCount != 1 {
		t.Fatalf("concurrent same nonce accepted %d times", okCount)
	}
	// Cache bounded: adding many nonces keeps working (evicts oldest).
	for i := 0; i < 50; i++ {
		n := "nonce-" + strings.Repeat("a", 16) + string(rune('A'+i%26)) + string(rune('0'+i/26))
		if !cache.CheckAndStore(n, now.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("nonce %d unexpectedly replayed", i)
		}
	}
	if len(cache.items) > cache.max {
		t.Fatalf("cache size %d exceeds bound %d", len(cache.items), cache.max)
	}
	// After TTL expiry, an old nonce may be accepted again.
	c := NewNonceCache(10*time.Second, 16)
	if !c.CheckAndStore("expire-nonce-0123456789", now) {
		t.Fatal("first store failed")
	}
	if c.CheckAndStore("expire-nonce-0123456789", now.Add(5*time.Second)) {
		t.Fatal("nonce within ttl accepted")
	}
	if !c.CheckAndStore("expire-nonce-0123456789", now.Add(20*time.Second)) {
		t.Fatal("nonce after ttl should be accepted")
	}
	// Sub-second TTLs are honored at nanosecond resolution.
	fast := NewNonceCache(20*time.Millisecond, 8)
	if !fast.CheckAndStore("fast-nonce-0123456789", now) {
		t.Fatal("fast first store failed")
	}
	if fast.CheckAndStore("fast-nonce-0123456789", now.Add(10*time.Millisecond)) {
		t.Fatal("fast nonce within ttl accepted")
	}
	if !fast.CheckAndStore("fast-nonce-0123456789", now.Add(25*time.Millisecond)) {
		t.Fatal("fast nonce after ttl should be accepted")
	}
}

func TestLANResponseSignature(t *testing.T) {
	token := testToken()
	body := []byte(`{"ok":true}`)
	nonce := "0123456789abcdef"
	sig := SignLANResponse(token, nonce, 200, body)
	if err := VerifyLANResponse(token, nonce, 200, body, sig); err != nil {
		t.Fatalf("valid response rejected: %v", err)
	}
	if err := VerifyLANResponse(token, nonce, 200, []byte(`{"ok":false}`), sig); !errors.Is(err, ErrLANBadSignature) {
		t.Fatalf("tampered body err=%v", err)
	}
	if err := VerifyLANResponse(token, nonce, 500, body, sig); !errors.Is(err, ErrLANBadSignature) {
		t.Fatalf("tampered status err=%v", err)
	}
	if err := VerifyLANResponse(token, "other-nonce", 200, body, sig); !errors.Is(err, ErrLANBadSignature) {
		t.Fatalf("wrong nonce err=%v", err)
	}
	if err := VerifyLANResponse(token, "", 200, body, sig); !errors.Is(err, ErrLANBadSignature) {
		t.Fatalf("empty nonce err=%v", err)
	}
}

func TestSealOpenLANPayload(t *testing.T) {
	token := testToken()
	plain := []byte(`{"url":"stratum+tcp://pool.example.com:3333","user":"wallet","pass":"secret"}`)
	sealed, err := SealLANPayload(token, plain)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !strings.HasPrefix(sealed, "v1.") || strings.Contains(sealed, "secret") || strings.Contains(sealed, "wallet") {
		t.Fatalf("sealed format/leak: %q", sealed)
	}
	sealed2, _ := SealLANPayload(token, plain)
	if sealed == sealed2 {
		t.Fatal("seal must use a fresh random nonce")
	}
	got, err := OpenLANPayload(token, sealed)
	if err != nil || string(got) != string(plain) {
		t.Fatalf("open mismatch: %q err=%v", got, err)
	}
	other := append(append([]byte{}, token...), 9)
	if _, err := OpenLANPayload(other, sealed); !errors.Is(err, ErrLANSealed) {
		t.Fatalf("wrong token err=%v", err)
	}
	tampered := sealed[:len(sealed)-2] + "AA"
	if _, err := OpenLANPayload(token, tampered); !errors.Is(err, ErrLANSealed) {
		t.Fatalf("tampered err=%v", err)
	}
	for _, bad := range []string{"", "v2.abc", "v1.@@@", "v1."} {
		if _, err := OpenLANPayload(token, bad); !errors.Is(err, ErrLANSealed) {
			t.Errorf("bad sealed %q err=%v", bad, err)
		}
	}
	if _, err := SealLANPayload(nil, plain); !errors.Is(err, ErrLANSealed) {
		t.Fatal("empty token accepted")
	}
	if _, err := OpenLANPayload(nil, sealed); !errors.Is(err, ErrLANSealed) {
		t.Fatal("empty token open accepted")
	}
	shortToken := []byte("short")
	sealedShort, err := SealLANPayload(shortToken, plain)
	if err != nil {
		t.Fatalf("non-empty short token rejected: %v", err)
	}
	if got, err := OpenLANPayload(shortToken, sealedShort); err != nil || string(got) != string(plain) {
		t.Fatalf("short token roundtrip mismatch: %q err=%v", got, err)
	}
	// Concurrent sealing/opening must be safe and use independent nonces.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				s, err := SealLANPayload(token, plain)
				if err != nil {
					t.Errorf("concurrent seal: %v", err)
					return
				}
				got, err := OpenLANPayload(token, s)
				if err != nil || string(got) != string(plain) {
					t.Errorf("concurrent open mismatch: %q err=%v", got, err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
