package main

import (
	"net"
	"path/filepath"
	"testing"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
)

func firstLocalNonLoopbackIPv4(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("list interface addresses: %v", err)
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP.To4() == nil || ipNet.IP.IsLoopback() || ipNet.IP.IsUnspecified() {
			continue
		}
		return ipNet.IP.String()
	}
	t.Skip("no non-loopback local IPv4 address available")
	return ""
}

func TestApplyClientWebConfigLANRequiresPasswordAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-config.json")
	cfg, err := config.LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatalf("load default client config: %v", err)
	}
	if cfg.WebBind != "127.0.0.1" || cfg.WebPasswordHash != "" {
		t.Fatalf("unexpected defaults: bind=%q hasPassword=%v", cfg.WebBind, cfg.WebPasswordHash != "")
	}
	origSecret := cfg.JWTSecret
	lanIP := firstLocalNonLoopbackIPv4(t)

	if err := applyClientWebConfig(cfg, lanIP, "", false); err == nil {
		t.Fatal("LAN bind without a password should be rejected")
	}
	if cfg.WebBind != "127.0.0.1" || cfg.WebPasswordHash != "" {
		t.Fatalf("rejected config mutated state: bind=%q hasPassword=%v", cfg.WebBind, cfg.WebPasswordHash != "")
	}

	if err := applyClientWebConfig(cfg, lanIP, "test-pass-1234", true); err != nil {
		t.Fatalf("apply LAN bind with password: %v", err)
	}
	if cfg.WebBind != lanIP {
		t.Fatalf("WebBind = %q, want %q", cfg.WebBind, lanIP)
	}
	if cfg.JWTSecret == origSecret {
		t.Fatal("setting a new password should rotate JWTSecret")
	}
	if !atcrypto.VerifyPassword("test-pass-1234", cfg.WebPasswordHash) {
		t.Fatal("stored password hash does not verify")
	}
	hashAfterPassword := cfg.WebPasswordHash
	secretAfterPassword := cfg.JWTSecret
	if err := cfg.Save(); err != nil {
		t.Fatalf("save config: %v", err)
	}
	reloaded, err := config.LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if reloaded.WebBind != lanIP || reloaded.WebPasswordHash != hashAfterPassword || reloaded.JWTSecret != secretAfterPassword {
		t.Fatal("console bind/password/JWT secret did not persist")
	}

	if err := applyClientWebConfig(reloaded, "127.0.0.1", "", false); err != nil {
		t.Fatalf("switch back to loopback while retaining password: %v", err)
	}
	if reloaded.WebBind != "127.0.0.1" || reloaded.WebPasswordHash != hashAfterPassword || reloaded.JWTSecret != secretAfterPassword {
		t.Fatal("bind-only update should preserve existing password hash and JWT secret")
	}
}

func TestApplyClientWebConfigRejectsInvalidBind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-config.json")
	cfg, err := config.LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatalf("load default client config: %v", err)
	}
	for _, bind := range []string{"not-an-ip", "192.0.2.99", "2001:db8::1"} {
		if err := applyClientWebConfig(cfg, bind, "", false); err == nil {
			t.Fatalf("bind %q should be rejected", bind)
		}
		if cfg.WebBind != "127.0.0.1" {
			t.Fatalf("rejected bind %q changed WebBind to %q", bind, cfg.WebBind)
		}
	}
}

func TestApplyClientWebConfigRequiresPasswordLength(t *testing.T) {
	path := filepath.Join(t.TempDir(), "client-config.json")
	cfg, err := config.LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatalf("load default client config: %v", err)
	}
	if err := applyClientWebConfig(cfg, "127.0.0.1", "abc", true); err == nil {
		t.Fatal("password shorter than 4 characters should be rejected")
	}
	if cfg.WebPasswordHash != "" {
		t.Fatal("short password should not update the stored hash")
	}
	if err := applyClientWebConfig(cfg, "127.0.0.1", "abcd", true); err != nil {
		t.Fatalf("4-character password should be accepted: %v", err)
	}
	if !atcrypto.VerifyPassword("abcd", cfg.WebPasswordHash) {
		t.Fatal("stored password hash does not verify")
	}
}
