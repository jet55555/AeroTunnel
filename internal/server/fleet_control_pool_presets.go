package server

import (
	"sort"
	"strings"

	"aerotunnel/internal/config"
)

type fleetPoolPreset struct {
	Coin string `json:"coin"`
	Name string `json:"name"`
	URL  string `json:"url"`
	TLS  bool   `json:"tls,omitempty"`
}

type fleetPoolDefault struct {
	Coin           string `json:"coin"`
	Count          int    `json:"count"`
	Name           string `json:"name,omitempty"`
	URL            string `json:"url,omitempty"`
	WorkerTemplate string `json:"worker_template,omitempty"`
}

type fleetPoolPresetContext struct {
	NowTs     int64              `json:"now_ts"`
	Presets   []fleetPoolPreset  `json:"presets"`
	FarmCoins map[string]int     `json:"farm_coins"`
	Defaults  []fleetPoolDefault `json:"defaults"`
}

// fleetPoolPresets returns the verified active F2Pool presets. Delisted
// independent FB and QUAI pools are intentionally excluded; other pools stay
// available through site-local templates or custom parameters.
func fleetPoolPresets() []fleetPoolPreset {
	const skip = "FB,QUAI"
	skipSet := map[string]bool{}
	for _, c := range strings.Split(skip, ",") {
		skipSet[c] = true
	}
	out := make([]fleetPoolPreset, 0, len(config.DefaultF2PoolFeePresets()))
	for _, p := range config.DefaultF2PoolFeePresets() {
		coin := strings.ToUpper(strings.TrimSpace(p.Currency))
		url := strings.TrimSpace(p.PoolAddr)
		if coin == "" || url == "" || skipSet[coin] {
			continue
		}
		out = append(out, fleetPoolPreset{Coin: coin, Name: strings.TrimSpace(p.Name), URL: url, TLS: p.PoolTLS})
	}
	return out
}

func fleetPoolPresetNameForURL(presets []fleetPoolPreset, coin, url string) string {
	for _, p := range presets {
		if p.Coin == coin && p.URL == url {
			return p.Name
		}
	}
	return ""
}

// PoolPresetContext aggregates active common pool presets and the same-coin
// defaults observed in the enrolled site inventories. Passwords, raw worker
// lists and audit secrets are never included.
func (h *FleetControlHub) PoolPresetContext(now int64) (fleetPoolPresetContext, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.flushSweepLocked(now); err != nil {
		return fleetPoolPresetContext{}, fleetErr(503, "persist_failed", err.Error())
	}
	presets := fleetPoolPresets()
	ctx := fleetPoolPresetContext{
		NowTs: now, Presets: presets,
		FarmCoins: map[string]int{},
		Defaults:  []fleetPoolDefault{},
	}
	firstPool := map[string]fleetPoolDefault{}
	for _, id := range h.sortedAgentIDsLocked() {
		inv := h.inventories[id]
		if inv == nil {
			continue
		}
		for _, m := range inv.Snapshot.Miners {
			coin := strings.ToUpper(strings.TrimSpace(m.Coin))
			if coin == "" {
				continue
			}
			ctx.FarmCoins[coin]++
			if _, ok := firstPool[coin]; ok {
				continue
			}
			if m.Pool == nil || strings.TrimSpace(m.Pool.URL) == "" {
				continue
			}
			firstPool[coin] = fleetPoolDefault{
				Coin: coin, URL: m.Pool.URL, WorkerTemplate: m.Pool.WorkerTemplate,
				Name: fleetPoolPresetNameForURL(presets, coin, m.Pool.URL),
			}
		}
	}
	coins := make([]string, 0, len(ctx.FarmCoins))
	for coin := range ctx.FarmCoins {
		coins = append(coins, coin)
	}
	sort.Strings(coins)
	for _, coin := range coins {
		if d, ok := firstPool[coin]; ok {
			d.Count = ctx.FarmCoins[coin]
			ctx.Defaults = append(ctx.Defaults, d)
		}
	}
	return ctx, nil
}
