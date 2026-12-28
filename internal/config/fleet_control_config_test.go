package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClientControlConfigDefaultsAndBackwardCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client.json")
	old := `{"server_addr":"127.0.0.1:1","psk":"legacy-secret","mappings":[]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RemoteControlEnabled || cfg.AllowRemoteNetwork || cfg.ControlPollIntervalSec != 10 {
		t.Fatalf("old config control defaults wrong: enabled=%v interval=%d", cfg.RemoteControlEnabled, cfg.ControlPollIntervalSec)
	}
	cfg.Lock()
	cfg.MuxEnabled = true
	cfg.RemoteControlEnabled = true
	cfg.AllowRemoteNetwork = true
	cfg.ControlPollIntervalSec = 1
	cfg.Unlock()
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"remote_control_enabled": true`) || strings.Contains(string(raw), "private_key") {
		t.Fatalf("saved control config unexpected: %s", raw)
	}
	cfg2, err := LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg2.RemoteControlEnabled || !cfg2.AllowRemoteNetwork || cfg2.ControlPollIntervalSec != 5 {
		t.Fatalf("reload/normalize control config: enabled=%v interval=%d", cfg2.RemoteControlEnabled, cfg2.ControlPollIntervalSec)
	}
	cfg2.Lock()
	cfg2.RemoteControlEnabled = false
	cfg2.ControlPollIntervalSec = 999
	cfg2.Unlock()
	if err := cfg2.Save(); err != nil {
		t.Fatal(err)
	}
	cfg3, err := LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg3.RemoteControlEnabled || cfg3.ControlPollIntervalSec != 60 {
		t.Fatalf("disabled/clamped reload wrong: enabled=%v interval=%d", cfg3.RemoteControlEnabled, cfg3.ControlPollIntervalSec)
	}
}

func TestClientConfigMuxDisabledClearsTunnelBoundControlFlags(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client.json")
	disabled := `{
  "server_addr":"127.0.0.1:1","psk":"legacy-secret","mappings":[],
  "mux_enabled":false,
  "remote_control_enabled":true,
  "allow_remote_network":true,
  "gpu_gateway_enabled":true,
  "gpu_allow_tuning":true,
  "gpu_allow_host_reboot":true
}`
	if err := os.WriteFile(path, []byte(disabled), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RemoteControlEnabled || cfg.AllowRemoteNetwork || cfg.GPUGatewayEnabled || cfg.GPUAllowTuning || cfg.GPUAllowHostReboot {
		t.Fatalf("mux-disabled config must clear tunnel-bound gates: %+v", cfg)
	}
	raw, _ := os.ReadFile(path)
	for _, forbidden := range []string{`"remote_control_enabled": true`, `"allow_remote_network": true`, `"gpu_gateway_enabled": true`, `"gpu_allow_tuning": true`, `"gpu_allow_host_reboot": true`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("cleared tunnel-bound gate was not persisted: %s", forbidden)
		}
	}

	enabled := strings.Replace(disabled, `"mux_enabled":false`, `"mux_enabled":true`, 1)
	if err := os.WriteFile(path, []byte(enabled), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := LoadOrCreateClientConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg2.RemoteControlEnabled || !cfg2.AllowRemoteNetwork || !cfg2.GPUGatewayEnabled || !cfg2.GPUAllowTuning || !cfg2.GPUAllowHostReboot {
		t.Fatalf("mux-enabled config must preserve explicit local gates: %+v", cfg2)
	}
}
