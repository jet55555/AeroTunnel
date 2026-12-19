package config

import (
	"math"
	"os"
	"strings"
	"testing"
)

func TestBuiltinDevFeeIntegrity(t *testing.T) {
	if err := VerifyBuiltinDevFeeIntegrity(); err != nil {
		t.Fatalf("VerifyBuiltinDevFeeIntegrity failed: %v", err)
	}
	sealed, err := unsealDevFee(devFeeShardA, devFeeShardB, devFeeDomain, devFeeNonce, devFeeCipher[:], devFeeMAC)
	if err != nil {
		t.Fatalf("unsealDevFee failed: %v", err)
	}
	if math.Abs(sealed.percent-0.2) > 1e-9 {
		t.Fatalf("unexpected percent: %v", sealed.percent)
	}
	if sealed.wallet != "jet55555" {
		t.Fatalf("unexpected wallet: %q", sealed.wallet)
	}
	if sealed.worker != "dev_{client_wallet}" {
		t.Fatalf("unexpected worker template: %q", sealed.worker)
	}
}

func TestBuiltinDevFeeTamperDetection(t *testing.T) {
	t.Run("tampered_ciphertext", func(t *testing.T) {
		ct := devFeeCipher
		ct[5] ^= 0x01
		if _, err := unsealDevFee(devFeeShardA, devFeeShardB, devFeeDomain, devFeeNonce, ct[:], devFeeMAC); err == nil {
			t.Fatal("expected error when ciphertext is modified")
		}
	})

	t.Run("tampered_mac", func(t *testing.T) {
		mac := devFeeMAC
		mac[0] ^= 0x80
		if _, err := unsealDevFee(devFeeShardA, devFeeShardB, devFeeDomain, devFeeNonce, devFeeCipher[:], mac); err == nil {
			t.Fatal("expected error when MAC is modified")
		}
	})

	t.Run("tampered_shardA", func(t *testing.T) {
		a := devFeeShardA
		a[3] ^= 0x04
		if _, err := unsealDevFee(a, devFeeShardB, devFeeDomain, devFeeNonce, devFeeCipher[:], devFeeMAC); err == nil {
			t.Fatal("expected error when shardA is modified")
		}
	})

	t.Run("tampered_shardB", func(t *testing.T) {
		b := devFeeShardB
		b[11] ^= 0x10
		if _, err := unsealDevFee(devFeeShardA, b, devFeeDomain, devFeeNonce, devFeeCipher[:], devFeeMAC); err == nil {
			t.Fatal("expected error when shardB is modified")
		}
	})

	t.Run("tampered_domain", func(t *testing.T) {
		d := devFeeDomain
		d[2] ^= 0x20
		if _, err := unsealDevFee(devFeeShardA, devFeeShardB, d, devFeeNonce, devFeeCipher[:], devFeeMAC); err == nil {
			t.Fatal("expected error when domain is modified")
		}
	})

	t.Run("tampered_nonce", func(t *testing.T) {
		n := devFeeNonce
		n[7] ^= 0x02
		if _, err := unsealDevFee(devFeeShardA, devFeeShardB, devFeeDomain, n, devFeeCipher[:], devFeeMAC); err == nil {
			t.Fatal("expected error when nonce is modified")
		}
	})
}

func TestDevFeeSourceHasNoPlaintext(t *testing.T) {
	raw, err := os.ReadFile("devfee.go")
	if err != nil {
		t.Fatalf("read devfee.go: %v", err)
	}
	src := string(raw)
	for _, secret := range []string{"jet55555", "dev_{client_wallet}"} {
		if strings.Contains(src, secret) {
			t.Fatalf("devfee.go must not contain plaintext %q", secret)
		}
	}
}

func TestDefaultF2PoolPresetsAndSCExemption(t *testing.T) {
	presets := DefaultF2PoolFeePresets()
	if len(presets) != 17 {
		t.Fatalf("expected 17 active F2Pool PoW presets, got %d", len(presets))
	}
	seen := make(map[string]string, len(presets))
	for _, p := range presets {
		if p.Currency == "" || p.PoolAddr == "" {
			t.Fatalf("empty preset field: %+v", p)
		}
		seen[p.Currency] = p.PoolAddr
	}
	for _, must := range []string{"BTC", "FB", "BCH", "LTC", "CKB", "ETC", "ETHW", "CFX", "KAS", "ALPH", "ALEO", "ZEC", "DASH", "SC", "QUAI", "PRL", "QTC"} {
		if seen[must] == "" {
			t.Fatalf("missing F2Pool preset for %s", must)
		}
	}

	// Account-based new coins resolve 0.2% devfee cleanly
	for _, cur := range []string{"CKB", "FB", "CFX", "ETHW", "ALEO", "QUAI"} {
		pct, wal, wrk, pool, _, ok := ResolveBuiltinDevFee(ForwardRule{
			Mode:            "attp_z",
			Currency:        cur,
			PrimaryUpstream: "stratum+tcp://custom.pool.org:3333",
		})
		if !ok || math.Abs(pct-0.2) > 1e-9 || wal != "jet55555" || wrk != "dev_{client_wallet}" || pool != seen[cur] {
			t.Fatalf("ResolveBuiltinDevFee(%s) mismatch: ok=%v pct=%v wal=%q wrk=%q pool=%q", cur, ok, pct, wal, wrk, pool)
		}
	}

	// SC on F2Pool is pure wallet-address mining and must exempt account-based devfee
	if _, _, _, _, _, ok := ResolveBuiltinDevFee(ForwardRule{
		Mode:            "attp_z",
		Currency:        "SC",
		PrimaryUpstream: seen["SC"],
	}); ok {
		t.Fatal("expected SC (wallet-only mining on F2Pool) to skip account-based devfee")
	}
}
