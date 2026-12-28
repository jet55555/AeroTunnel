package client

import (
	"testing"

	"aerotunnel/internal/miner"
)

func TestInventoryCoinAndWorkerTemplateDerivation(t *testing.T) {
	cases := []struct {
		name     string
		pool     string
		user     string
		coin     string
		template string
	}{
		{"btc", "stratum+tcp://btc-asia.f2pool.com:1314", "wallet.rig01", "BTC", "wallet.{ip4}"},
		{"bch", "stratum+tcp://b4c.f2pool.com:1228", "wallet", "BCH", "wallet.{ip4}"},
		{"kas", "stratum+tcp://kas.f2pool.com:1430", "wallet.{ip3}x{ip4}", "KAS", "wallet.{ip3}x{ip4}"},
		{"sc_keeps_pure_wallet", "stratum+tcp://sc.f2pool.com:7788", "sc-wallet-address", "SC", "sc-wallet-address"},
		{"delisted_fb", "stratum+tcp://fb.f2pool.com:5700", "wallet.rig01", "", "wallet.{ip4}"},
		{"unknown_host", "stratum+tcp://private.pool.example:3333", "wallet.rig01", "", "wallet.{ip4}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := miner.MinerSnapshot{IP: "192.0.2.20", Pools: []miner.PoolEntry{{URL: tc.pool, User: tc.user}}}
			coin := inventoryCoinForMiner(m)
			if coin != tc.coin {
				t.Fatalf("coin=%q want %q", coin, tc.coin)
			}
			pool := inventoryPoolForMiner(m, coin)
			if pool == nil || pool.WorkerTemplate != tc.template {
				t.Fatalf("pool summary=%+v want template %q", pool, tc.template)
			}
		})
	}
	// No pool summary means no pool URL or worker template is reported.
	if p := inventoryPoolForMiner(miner.MinerSnapshot{IP: "192.0.2.21"}, ""); p != nil {
		t.Fatalf("empty pool should be omitted: %+v", p)
	}
	// Observed network summary is copied without credentials.
	net := inventoryNetworkForMiner(miner.MinerSnapshot{IP: "192.0.2.22", Network: &miner.NetworkConfig{Mode: "dhcp", Netmask: "255.255.255.0", Gateway: "192.0.2.1", DNS: []string{"1.1.1.1"}}})
	if net == nil || net.Mode != "dhcp" || net.IP != "192.0.2.22" || net.Gateway != "192.0.2.1" || len(net.DNS) != 1 {
		t.Fatalf("network summary unexpected: %+v", net)
	}
}
