package client

import (
	"net"
	"strings"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
)

// inventoryCoinByPoolPrefix maps known F2Pool pool host prefixes to active
// coin symbols. Delisted FB/QUAI pools are intentionally excluded. Unknown
// hosts stay empty instead of guessing a coin.
var inventoryCoinByPoolPrefix = map[string]string{
	"btc":   "BTC",
	"b4c":   "BCH",
	"ltc":   "LTC",
	"ckb":   "CKB",
	"etc":   "ETC",
	"ethw":  "ETHW",
	"cfx":   "CFX",
	"kas":   "KAS",
	"alph":  "ALPH",
	"aleo":  "ALEO",
	"zec":   "ZEC",
	"dash":  "DASH",
	"sc":    "SC",
	"pearl": "PRL",
	"qtc":   "QTC",
}

func inventoryPoolHost(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	} else if i := strings.IndexByte(s, ':'); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
}

func inventoryCoinForMiner(m miner.MinerSnapshot) string {
	if len(m.Pools) == 0 {
		return ""
	}
	host := inventoryPoolHost(m.Pools[0].URL)
	if host == "" {
		return ""
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return ""
	}
	if !strings.HasSuffix(host, ".f2pool.com") && host != "f2pool.com" {
		return ""
	}
	prefix := labels[0]
	if i := strings.IndexByte(prefix, '-'); i > 0 {
		prefix = prefix[:i]
	}
	return inventoryCoinByPoolPrefix[prefix]
}

// inventoryWorkerTemplate converts an existing primary-pool worker into a
// reusable per-IP template. Existing placeholders are preserved; SC uses a
// pure wallet address without a worker suffix.
func inventoryWorkerTemplate(user, coin string) string {
	u := strings.TrimSpace(user)
	if u == "" {
		return ""
	}
	if strings.ContainsAny(u, "{}") {
		return u
	}
	if coin == "SC" {
		return u
	}
	if idx := strings.IndexByte(u, '.'); idx > 0 {
		return u[:idx] + ".{ip4}"
	}
	return u + ".{ip4}"
}

func inventoryPoolForMiner(m miner.MinerSnapshot, coin string) *fleetcontrol.InventoryPool {
	if len(m.Pools) == 0 {
		return nil
	}
	p := m.Pools[0]
	url := fleetcontrol.CleanText(p.URL, 300)
	if url == "" || strings.ContainsAny(url, " \t\r\n") {
		return nil
	}
	return &fleetcontrol.InventoryPool{
		URL:            url,
		WorkerTemplate: fleetcontrol.CleanText(inventoryWorkerTemplate(p.User, coin), 256),
	}
}

func inventoryNetworkForMiner(m miner.MinerSnapshot) *fleetcontrol.InventoryNetwork {
	if m.Network == nil {
		return nil
	}
	n := miner.NormalizeNetworkConfig(*m.Network)
	if n.Mode == "" && n.IP == "" && n.Netmask == "" && n.Gateway == "" && len(n.DNS) == 0 && n.Hostname == "" {
		return nil
	}
	out := &fleetcontrol.InventoryNetwork{
		Mode: n.Mode, IP: n.IP, Netmask: n.Netmask, Gateway: n.Gateway,
		DNS: append([]string(nil), n.DNS...), Hostname: n.Hostname,
	}
	if out.IP == "" {
		out.IP = m.IP
	}
	return out
}
