package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/proxy"
)

func TestFleetPoolPresetsAndExtendedInventoryAPI(t *testing.T) {
	h, _ := newFleetTestHub(t)
	p := &PanelServer{fleetControl: h, logger: proxy.NewLogBuffer(20)}
	info, err := h.IssueEnrollmentToken("默认值站点", 120, "admin")
	if err != nil {
		t.Fatal(err)
	}
	cred := fleetTestEnroll(t, h, info.Token, "默认值代理")
	_, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{
		AgentVersion: "1.7.0-test",
		Inventory: &fleetcontrol.InventorySnapshot{Miners: []fleetcontrol.InventoryMiner{
			{
				IP: "192.0.2.10", Brand: "antminer", Status: "online", CanRefresh: true, Coin: "BTC",
				Pool:    &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-asia.f2pool.com:1314", WorkerTemplate: "wallet.{ip4}"},
				Network: &fleetcontrol.InventoryNetwork{Mode: "dhcp", IP: "192.0.2.10", Netmask: "255.255.255.0", Gateway: "192.0.2.1", DNS: []string{"1.1.1.1"}, Hostname: "rig-a"},
			},
			{IP: "192.0.2.11", Brand: "antminer", Status: "online", CanRefresh: true, Coin: "BTC", Pool: &fleetcontrol.InventoryPool{URL: "stratum+tcp://btc-asia.f2pool.com:1314", WorkerTemplate: "wallet.{ip4}"}},
			{IP: "192.0.2.12", Brand: "iceriver", Status: "online", CanRefresh: true, Coin: "KAS", Pool: &fleetcontrol.InventoryPool{URL: "stratum+tcp://kas.f2pool.com:1430", WorkerTemplate: "kaswallet.{ip4}"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/pool-presets", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("pool-presets status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK        bool               `json:"ok"`
		Presets   []fleetPoolPreset  `json:"presets"`
		FarmCoins map[string]int     `json:"farm_coins"`
		Defaults  []fleetPoolDefault `json:"defaults"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("pool-presets decode failed: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Presets) == 0 {
		t.Fatal("expected active pool presets")
	}
	var hasBTC bool
	for _, preset := range resp.Presets {
		if preset.Coin == "FB" || preset.Coin == "QUAI" {
			t.Fatalf("delisted pool preset exposed: %+v", preset)
		}
		if preset.Coin == "BTC" && strings.Contains(preset.URL, "f2pool.com") {
			hasBTC = true
		}
	}
	if !hasBTC {
		t.Fatalf("missing BTC preset: %+v", resp.Presets)
	}
	if resp.FarmCoins["BTC"] != 2 || resp.FarmCoins["KAS"] != 1 {
		t.Fatalf("farm coin counts unexpected: %+v", resp.FarmCoins)
	}
	if len(resp.Defaults) != 2 || resp.Defaults[0].Coin != "BTC" || resp.Defaults[0].Count != 2 ||
		resp.Defaults[0].URL != "stratum+tcp://btc-asia.f2pool.com:1314" || resp.Defaults[0].WorkerTemplate != "wallet.{ip4}" {
		t.Fatalf("same-coin defaults unexpected: %+v", resp.Defaults)
	}
	if strings.Contains(rec.Body.String(), "pass") && strings.Contains(rec.Body.String(), "pool-password") {
		t.Fatalf("pool preset API leaked password: %s", rec.Body.String())
	}

	// Admin miner list must expose the new summarized fields for the UI.
	rec = fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/miners?agent="+url.QueryEscape(cred.AgentID), nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("miners status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{`"coin":"BTC"`, `"worker_template":"wallet.{ip4}"`, `"hostname":"rig-a"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("miners API missing %s: %s", want, body)
		}
	}
	// Wrong method remains a deterministic 405.
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/pool-presets", nil, "")
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), "method_not_allowed") {
		t.Fatalf("wrong method status=%d body=%s", rec.Code, rec.Body.String())
	}
}
