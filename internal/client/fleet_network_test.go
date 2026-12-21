package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aerotunnel/internal/config"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
)

func newFleetNetworkTestConsole(t *testing.T, persisted string) *WebConsole {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.LoadOrCreateClientConfig(filepath.Join(dir, "client-config.json"))
	if err != nil {
		t.Fatalf("LoadOrCreateClientConfig: %v", err)
	}
	logger := proxy.NewLogBuffer(100)
	engine := NewEngine(cfg, logger)
	t.Cleanup(engine.Shutdown)
	statePath := filepath.Join(dir, "fleet-state.json")
	if persisted != "" {
		if err := os.WriteFile(statePath, []byte(persisted), 0o600); err != nil {
			t.Fatalf("write fleet state: %v", err)
		}
	}
	fm := miner.NewManager(statePath, miner.FleetConfig{Enabled: false}, logger)
	t.Cleanup(fm.Close)
	wc := NewWebConsole(cfg, engine, logger, "1.6.7")
	wc.SetFleetManager(fm)
	return wc
}

func TestFleetNetworkEndpoint_ValidationAndCapabilities(t *testing.T) {
	persisted := `{"miners":[
		{"ip":"192.168.2.50","brand":"generic","status":"online","updated_at_ts":1700000000000},
		{"ip":"192.168.2.51","brand":"antminer","model":"Antminer S21","status":"online","updated_at_ts":1700000000000,
		 "pools":[{"url":"stratum+tcp://pool:3333","user":"wallet.2x50"}]}
	]}`
	wc := newFleetNetworkTestConsole(t, persisted)

	t.Run("state_exposes_capabilities_and_mismatch", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/fleet/state", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("state status=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp struct {
			OK    bool                     `json:"ok"`
			State miner.FleetStateSnapshot `json:"state"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode state: %v", err)
		}
		if !resp.OK || resp.State.Summary.WorkerIPMismatchCount != 1 {
			t.Fatalf("unexpected state summary: ok=%v summary=%+v", resp.OK, resp.State.Summary)
		}
		caps := resp.State.NetworkCapabilities
		if !caps[miner.BrandAntminer].StaticIP || !caps[miner.BrandAntminer].Read ||
			!caps[miner.BrandWhatsMiner].AutoReboot || caps[miner.BrandWhatsMiner].RebootRequired ||
			!caps[miner.BrandAvalon].Read || !caps[miner.BrandAvalon].StaticIP ||
			caps[miner.BrandGeneric].StaticIP {
			t.Fatalf("unexpected capabilities payload: %+v", caps)
		}
	})

	t.Run("malformed_json", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/fleet/miners/network", strings.NewReader(`{`))
		wc.route(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "网络配置请求格式错误") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	postConfig := func(t *testing.T, ip, cfg string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		body := `{"ip":"` + ip + `","config":` + cfg + `}`
		wc.route(rec, httptest.NewRequest(http.MethodPost, "/api/fleet/miners/network", strings.NewReader(body)))
		return rec
	}

	t.Run("unknown_miner_404", func(t *testing.T) {
		rec := postConfig(t, "192.168.2.99", `{"mode":"static","ip":"192.168.2.99","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]}`)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "未找到已纳管矿机") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("generic_unsupported_not_sent", func(t *testing.T) {
		rec := postConfig(t, "192.168.2.50", `{"mode":"static","ip":"192.168.2.60","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "不支持设置静态 IP") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("antminer_dns_cap_validation", func(t *testing.T) {
		rec := postConfig(t, "192.168.2.51", `{"mode":"static","ip":"192.168.2.60","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1","8.8.8.8"]}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "最多支持 1 个 DNS") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
}
