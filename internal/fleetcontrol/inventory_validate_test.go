package fleetcontrol

import "testing"

func TestNormalizeInventoryExtendedFields(t *testing.T) {
	in := &InventorySnapshot{Miners: []InventoryMiner{
		{
			IP: "192.0.2.10", Coin: "btc",
			Pool: &InventoryPool{URL: " stratum+tcp://btc.f2pool.com:1314 ", WorkerTemplate: " wallet.{ip4} "},
			Network: &InventoryNetwork{
				Mode: "DHCP", IP: "192.0.2.10", Netmask: "255.255.255.0", Gateway: "192.0.2.1",
				DNS: []string{"1.1.1.1", "1.1.1.1", "8.8.8.8", "9.9.9.9"}, Hostname: " rig-1 ",
			},
		},
		{
			IP: "192.0.2.11", Coin: "bad coin",
			Pool:    &InventoryPool{URL: "has space"},
			Network: &InventoryNetwork{Mode: "bogus", IP: "not-ip", Netmask: "255.0.255.0", Gateway: "999.1.1.1", DNS: []string{"bad"}},
		},
	}}
	out, err := NormalizeInventory(in)
	if err != nil {
		t.Fatalf("NormalizeInventory: %v", err)
	}
	a := out.Miners[0]
	if a.Coin != "BTC" || a.Pool == nil || a.Pool.URL != "stratum+tcp://btc.f2pool.com:1314" || a.Pool.WorkerTemplate != "wallet.{ip4}" {
		t.Fatalf("coin/pool normalization unexpected: %+v pool=%+v", a.Coin, a.Pool)
	}
	if a.Network == nil || a.Network.Mode != "dhcp" || a.Network.IP != "192.0.2.10" || a.Network.Netmask != "255.255.255.0" || a.Network.Gateway != "192.0.2.1" || a.Network.Hostname != "rig-1" {
		t.Fatalf("network normalization unexpected: %+v", a.Network)
	}
	if len(a.Network.DNS) != 2 || a.Network.DNS[0] != "1.1.1.1" || a.Network.DNS[1] != "8.8.8.8" {
		t.Fatalf("DNS normalization unexpected: %+v", a.Network.DNS)
	}
	b := out.Miners[1]
	if b.Coin != "" || b.Pool != nil {
		t.Fatalf("invalid coin/pool should be dropped: coin=%q pool=%+v", b.Coin, b.Pool)
	}
	if b.Network == nil || b.Network.IP != "192.0.2.11" || b.Network.Mode != "" || b.Network.Netmask != "" || b.Network.Gateway != "" || len(b.Network.DNS) != 0 {
		t.Fatalf("invalid network fields should be cleared while keeping fallback IP: %+v", b.Network)
	}
}
