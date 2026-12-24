package miner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GoldshellDriver provides read-only telemetry for Goldshell BFGMiner-style
// firmware over TCP 4028: version/summary/stats/devs/pools. Model/firmware are
// enriched best-effort from the public /mcb/status endpoint when available.
// Writes stay disabled until each model/firmware is verified on real hardware.
type GoldshellDriver struct {
	cg       *CGMinerClient
	hc       *http.Client
	httpPort int
}

func NewGoldshellDriver(timeout time.Duration) *GoldshellDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &GoldshellDriver{
		cg:       NewCGMinerClient(timeout),
		hc:       &http.Client{Timeout: timeout},
		httpPort: 80,
	}
}

func (d *GoldshellDriver) Brand() string { return BrandGoldshell }

func (d *GoldshellDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	ver, matched, err := d.readVersion(ctx, ip)
	if err != nil || !matched {
		return false, nil, nil
	}
	snap, err := d.fetchFromVersion(ctx, ip, ver)
	if err != nil {
		return true, nil, err
	}
	return true, snap, nil
}

func (d *GoldshellDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	ver, matched, err := d.readVersion(ctx, ip)
	if err != nil {
		return nil, err
	}
	if !matched {
		return nil, errBrandNotMatched
	}
	return d.fetchFromVersion(ctx, ip, ver)
}

func (d *GoldshellDriver) readVersion(ctx context.Context, ip string) (map[string]any, bool, error) {
	resp, _, err := d.cg.Command(ctx, ip, "version", "")
	if err != nil {
		return nil, false, err
	}
	// Goldshell firmware identifies itself via Goldshell/INTCHAINS_QOMO/
	// KDAMINER or BFGMiner in the VERSION response (same signals as pyasic).
	matched := jsonValueMentions(resp, "GOLDSHELL", "INTCHAINS_QOMO", "KDAMINER", "BFGMINER")
	return resp, matched, nil
}

func (d *GoldshellDriver) fetchFromVersion(ctx context.Context, ip string, verResp map[string]any) (*MinerSnapshot, error) {
	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandGoldshell,
		Status:      StatusOnline,
		CanWrite:    false,
		UpdatedAtTs: time.Now().UnixMilli(),
	}
	if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
		v := vers[0]
		snap.Model = firstNonEmptyString(jsonStr(v, "Type", "Miner", "Model", "Description"))
		snap.Firmware = firstNonEmptyString(jsonStr(v, "CompileTime", "CGMiner", "API"))
	}
	if st := d.fetchWebStatus(ctx, ip); st != nil {
		if model := jsonStr(st, "model", "Model"); model != "" {
			snap.Model = strings.ReplaceAll(model, "-", " ")
		}
		if fw := firstNonEmptyString(jsonStr(st, "firmware", "firmwareVersion", "version")); fw != "" {
			snap.Firmware = fw
		}
	}
	snap.Model = strings.TrimSpace(snap.Model)
	if snap.Model == "" || strings.EqualFold(snap.Model, "BFGMiner") {
		snap.Model = "Goldshell"
	} else if !strings.Contains(strings.ToLower(snap.Model), "goldshell") {
		snap.Model = "Goldshell " + snap.Model
	}

	sumResp, _, err := d.cg.Command(ctx, ip, "summary", "")
	if err != nil {
		return nil, fmt.Errorf("读取 Goldshell 矿机状态失败: %w", err)
	}
	sums := jsonMapSlice(sumResp, "SUMMARY")
	if len(sums) == 0 {
		return nil, errors.New("Goldshell version matched but SUMMARY is missing")
	}
	s := sums[0]
	rt, _ := goldshellRateGHS(s, []string{"MHS 20s", "MHS 5s", "MHS 1m", "GHS 5s", "GHS rt"})
	avg, avgPresent := goldshellRateGHS(s, []string{"MHS av", "GHS av", "MHS 15m", "GHS 15m"})
	if !avgPresent {
		avg = rt
	}
	applyNormalizedHashrateExact(snap, rt, avg)
	snap.UptimeSec = jsonInt64(s, "Elapsed", "Uptime")
	snap.Accepted = jsonInt64(s, "Accepted")
	snap.Rejected = jsonInt64(s, "Rejected")
	if snap.TempChipMax == 0 {
		if t := jsonFloat(s, "Temperature", "Chip Temp Max"); t > 0 && t <= 200 {
			snap.TempChipMax = t
		}
	}
	if w := int(jsonInt64(s, "Power", "power", "watts", "Watts", "psu_power")); w > 0 {
		snap.PowerWatts = w
	}

	statsResp, _, _ := d.cg.Command(ctx, ip, "stats", "")
	devsResp, _, _ := d.cg.Command(ctx, ip, "devs", "")
	applyGoldshellHardware(snap, statsResp, devsResp)

	if poolResp, _, err := d.cg.Command(ctx, ip, "pools", ""); err == nil {
		pools, acc, rej := parseCGPools(poolResp)
		markPoolsKnown(snap)
		snap.Pools = pools
		if snap.Accepted == 0 && snap.Rejected == 0 && acc+rej > 0 {
			snap.Accepted = acc
			snap.Rejected = rej
		}
	}
	if snap.Accepted+snap.Rejected > 0 {
		snap.RejectRate = float64(snap.Rejected) * 100.0 / float64(snap.Accepted+snap.Rejected)
	}
	return snap, nil
}

// goldshellRateGHS returns the first present rate key and converts MHS/GHS to
// GH/s. A present invalid sample (e.g. "NaN", -1 or null) is an invalid current
// reading: it must not fall back to a stale average.
func goldshellRateGHS(m map[string]any, keys []string) (float64, bool) {
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			continue
		}
		f, valid := finiteJSONFloat(v)
		if !valid || f < 0 {
			return 0, true
		}
		if strings.HasPrefix(strings.ToUpper(k), "GHS") {
			return f, true
		}
		return f / 1000.0, true
	}
	return 0, false
}

func (d *GoldshellDriver) fetchWebStatus(ctx context.Context, ip string) map[string]any {
	if d.hc == nil || d.httpPort <= 0 {
		return nil
	}
	host := ip
	if d.httpPort != 80 {
		host = net.JoinHostPort(ip, strconv.Itoa(d.httpPort))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/mcb/status", nil)
	if err != nil {
		return nil
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil
	}
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return nil
	}
	return obj
}

func applyGoldshellHardware(snap *MinerSnapshot, statsResp, devsResp map[string]any) {
	devs := jsonMapSlice(devsResp, "DEVS")
	stats := jsonMapSlice(statsResp, "STATS")

	// /mcb (DEVS) repeats global fan RPM values; retain the smallest positive
	// reading per fan position when both DEVS and STATS expose the same fan.
	fanByIndex := make(map[int]float64)
	collectFans := func(rows []map[string]any) {
		for _, row := range rows {
			for k, v := range row {
				if !strings.HasPrefix(k, "fan") {
					continue
				}
				suffix := strings.TrimPrefix(k, "fan")
				if suffix == "" {
					continue
				}
				idx, err := strconv.Atoi(suffix)
				if err != nil || idx < 0 {
					continue
				}
				f, ok := finiteJSONFloat(v)
				if !ok || f <= 0 {
					continue
				}
				if prev, exists := fanByIndex[idx]; !exists || f < prev {
					fanByIndex[idx] = f
				}
			}
		}
	}
	collectFans(devs)
	collectFans(stats)
	if len(fanByIndex) > 0 {
		positions := make([]int, 0, len(fanByIndex))
		for idx := range fanByIndex {
			positions = append(positions, idx)
		}
		sort.Ints(positions)
		for _, idx := range positions {
			snap.FanRPMs = append(snap.FanRPMs, int(fanByIndex[idx]))
		}
		snap.CoolingType = "air"
	}

	validDevs := 0
	alive := 0
	for _, dev := range devs {
		rate, _ := goldshellRateGHS(dev, []string{"MHS 20s", "MHS 5s", "MHS 1m", "MHS av", "GHS 5s", "GHS av"})
		hasData := false
		for _, k := range []string{"MHS 20s", "MHS 5s", "MHS 1m", "MHS av", "GHS 5s", "GHS av", "tstemp-0", "tstemp-1", "tstemp-2"} {
			if _, ok := dev[k]; ok {
				hasData = true
				break
			}
		}
		if !hasData {
			continue
		}
		validDevs++
		if rate > 0 {
			alive++
		}
		if t, ok := validTemperature(dev["tstemp-2"]); ok && t > snap.TempBoardMax {
			snap.TempBoardMax = t
		}
		for _, k := range []string{"tstemp-0", "tstemp-1"} {
			if t, ok := validTemperature(dev[k]); ok && t > snap.TempChipMax {
				snap.TempChipMax = t
			}
		}
	}
	if validDevs > 0 {
		snap.ChainsTotal = validDevs
		snap.ChainsAlive = alive
	}

	statsChainsTotal, statsChainsAlive := 0, 0
	for _, st := range stats {
		if snap.Model == "Goldshell" || snap.Model == "" {
			if typ := jsonStr(st, "Type", "Miner", "Model"); typ != "" {
				snap.Model = typ
				if !strings.Contains(strings.ToLower(typ), "goldshell") {
					snap.Model = "Goldshell " + typ
				}
			}
		}
		if snap.TempChipMax == 0 {
			for _, k := range []string{"Chip Temp Max", "temp_max"} {
				if t, ok := validTemperature(st[k]); ok && t > snap.TempChipMax {
					snap.TempChipMax = t
				}
			}
		}
		for i := 1; i <= 16; i++ {
			acsKey := fmt.Sprintf("chain_acn%d", i)
			rateKey := fmt.Sprintf("chain_rate%d", i)
			_, hasAcn := st[acsKey]
			_, hasRate := st[rateKey]
			if hasAcn || hasRate {
				if jsonInt64(st, acsKey) > 0 || jsonFloat(st, rateKey) > 0 {
					statsChainsTotal++
					if jsonFloat(st, rateKey) > 0 {
						statsChainsAlive++
					}
				}
			}
		}
		if w := int(jsonInt64(st, "power", "Power", "power_rt", "psu_power", "watts")); w > 0 && snap.PowerWatts == 0 {
			snap.PowerWatts = w
		}
	}
	if snap.ChainsTotal == 0 && statsChainsTotal > 0 {
		snap.ChainsTotal = statsChainsTotal
		snap.ChainsAlive = statsChainsAlive
	}
}

func (d *GoldshellDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return readOnlyP0Error(BrandGoldshell, "修改矿池")
}

func (d *GoldshellDriver) Reboot(context.Context, string, []Credential) error {
	return readOnlyP0Error(BrandGoldshell, "远程重启")
}

func (d *GoldshellDriver) Blink(context.Context, string, bool, []Credential) error {
	return readOnlyP0Error(BrandGoldshell, "定位点灯")
}

func (d *GoldshellDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return readOnlyP0Error(BrandGoldshell, "切换功耗模式")
}
