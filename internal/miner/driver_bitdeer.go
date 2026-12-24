package miner

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BitdeerDriver provides read-only telemetry for Bitdeer SEALMINER firmware
// exposing the bdminer CGMiner-style API on TCP 4028. The 2025 stock firmware
// identifies itself with BDMiner in VERSION and carries rich telemetry/power
// data in STATS (including MHS(2m), per-board temperatures and PSU input power).
// Writes remain disabled in this P1 batch pending real-hardware verification.
type BitdeerDriver struct {
	cg *CGMinerClient
}

func NewBitdeerDriver(timeout time.Duration) *BitdeerDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &BitdeerDriver{cg: NewCGMinerClient(timeout)}
}

func (d *BitdeerDriver) Brand() string { return BrandBitdeer }

func bitdeerVersionMatched(resp map[string]any) bool {
	if jsonValueMentions(resp, "BDMINER") {
		return true
	}
	for _, v := range jsonMapSlice(resp, "VERSION") {
		for k := range v {
			if strings.EqualFold(k, "BDMiner") {
				return true
			}
		}
	}
	return false
}

func (d *BitdeerDriver) readVersion(ctx context.Context, ip string) (map[string]any, bool, error) {
	resp, _, err := d.cg.Command(ctx, ip, "version", "")
	if err != nil {
		return nil, false, err
	}
	return resp, bitdeerVersionMatched(resp), nil
}

func (d *BitdeerDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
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

func (d *BitdeerDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	ver, matched, err := d.readVersion(ctx, ip)
	if err != nil {
		return nil, err
	}
	if !matched {
		return nil, errBrandNotMatched
	}
	return d.fetchFromVersion(ctx, ip, ver)
}

func (d *BitdeerDriver) fetchFromVersion(ctx context.Context, ip string, verResp map[string]any) (*MinerSnapshot, error) {
	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandBitdeer,
		Status:      StatusOnline,
		CanWrite:    false,
		UpdatedAtTs: time.Now().UnixMilli(),
	}
	if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
		snap.Firmware = jsonStr(vers[0], "BDMiner")
	}

	sumResp, _, err := d.cg.Command(ctx, ip, "summary", "")
	if err != nil {
		return nil, fmt.Errorf("读取 Bitdeer SEALMINER summary 失败: %w", err)
	}
	sums := jsonMapSlice(sumResp, "SUMMARY")
	if len(sums) == 0 {
		return nil, fmt.Errorf("Bitdeer SEALMINER 响应缺少 SUMMARY")
	}
	summary := sums[0]

	statsResp, _, err := d.cg.Command(ctx, ip, "stats", "")
	if err != nil {
		return nil, fmt.Errorf("读取 Bitdeer SEALMINER stats 失败: %w", err)
	}
	statsList := jsonMapSlice(statsResp, "STATS")
	if len(statsList) == 0 {
		return nil, fmt.Errorf("Bitdeer SEALMINER 响应缺少 STATS")
	}
	stats := statsList[0]

	snap.Model = bitdeerModel(stats)
	if snap.Model == "" {
		snap.Model = "Bitdeer SEALMINER"
	}
	if fw := firstNonEmptyString(jsonStr(stats, "Firmware", "Software Version"), snap.Firmware); fw != "" {
		snap.Firmware = fw
	}
	if mac := jsonStr(stats, "MAC"); mac != "" {
		snap.MAC = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(mac), "-", ":"))
	}

	applyBitdeerHashrate(snap, stats, summary)
	if v, ok := firstPresentJSONFloat(stats, "MHS(Rated)"); ok && v > 0 {
		snap.RatedHashGHS = v / 1000.0
	}
	snap.UptimeSec = jsonInt64(stats, "System Uptime", "Elapsed")
	if snap.UptimeSec == 0 {
		snap.UptimeSec = jsonInt64(summary, "Elapsed")
	}
	snap.Accepted = jsonInt64(summary, "Accepted")
	snap.Rejected = jsonInt64(summary, "Rejected")

	if w, ok := firstPresentJSONFloat(stats, "PSU Input Power", "PSU Output Power"); ok && w > 0 {
		snap.PowerWatts = int(w)
	}
	applyBitdeerBoards(snap, stats)
	applyBitdeerFans(snap, stats)

	if mode := strings.ToLower(strings.TrimSpace(jsonStr(stats, "Mining Mode"))); mode != "" {
		switch {
		case strings.Contains(mode, "low"), strings.Contains(mode, "eco"):
			snap.PowerMode = PowerLow
		case strings.Contains(mode, "sleep"), strings.Contains(mode, "idle"):
			snap.PowerMode = PowerSleep
		default:
			snap.PowerMode = PowerNormal
		}
	}
	if liquid, ok := iceRiverBoolValue(stats["Liquid Cooling"]); ok {
		if liquid {
			snap.CoolingType = "hydro"
		} else if len(snap.FanRPMs) > 0 {
			snap.CoolingType = "air"
		}
	}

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

	var issues []string
	if ec := strings.TrimSpace(jsonStr(stats, "Error Code")); ec != "" {
		issues = append(issues, "错误码 "+ec)
	}
	if pe := strings.TrimSpace(jsonStr(stats, "PSU Error")); pe != "" {
		digits := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(pe), "0x"), "0x")
		if n, err := strconv.ParseUint(digits, 16, 64); err != nil || n != 0 {
			issues = append(issues, "PSU 故障 "+pe)
		}
	}
	if pm := strings.TrimSpace(jsonStr(stats, "PM State")); pm != "" && !strings.EqualFold(pm, "Running") {
		issues = append(issues, "运行状态 "+pm)
	}
	if len(issues) > 0 {
		snap.LastError = "SealMiner 报告：" + strings.Join(issues, "、")
	}
	applyBitdeerStatusSignals(snap, stats)
	return snap, nil
}

func bitdeerModel(stats map[string]any) string {
	model := strings.TrimSpace(jsonStr(stats, "Model"))
	if model == "" {
		return ""
	}
	if strings.Contains(strings.ToLower(model), "sealminer") || strings.Contains(strings.ToLower(model), "bitdeer") {
		return model
	}
	return "Bitdeer SEALMINER " + model
}

func applyBitdeerHashrate(snap *MinerSnapshot, stats, summary map[string]any) {
	rtGHS := 0.0
	if rt, ok := firstPresentJSONFloat(stats, "MHS(2m)", "MHS(1m)", "MHS(Sample)"); ok && rt >= 0 {
		rtGHS = rt / 1000.0
	} else if rt, ok := firstPresentJSONFloat(summary, "MHS 1m", "MHS 5s", "MHS av"); ok && rt >= 0 {
		rtGHS = rt / 1000.0
	}
	avgGHS := rtGHS
	if avg, ok := firstPresentJSONFloat(stats, "MHS(Avg)"); ok && avg >= 0 {
		avgGHS = avg / 1000.0
	} else if avg, ok := firstPresentJSONFloat(summary, "MHS av"); ok && avg >= 0 {
		avgGHS = avg / 1000.0
	}
	applyNormalizedHashrateExact(snap, rtGHS, avgGHS)
}

func applyBitdeerBoards(snap *MinerSnapshot, stats map[string]any) {
	boardCount := int(jsonInt64(stats, "Board Count"))
	if boardCount <= 0 {
		for k := range stats {
			if strings.HasSuffix(k, " Online") {
				if n, err := strconv.Atoi(strings.TrimSuffix(k, " Online")); err == nil && n+1 > boardCount {
					boardCount = n + 1
				}
			}
		}
	}
	if boardCount <= 0 {
		return
	}
	snap.ChainsTotal = boardCount
	alive := 0
	for i := 0; i < boardCount; i++ {
		if online, ok := iceRiverBoolValue(stats[fmt.Sprintf("%d Online", i)]); ok && online {
			alive++
		}
		for t := 0; t < 4; t++ {
			if temp, ok := validTemperature(stats[fmt.Sprintf("%d Temp %d", i, t)]); ok && temp > snap.TempChipMax {
				snap.TempChipMax = temp
			}
		}
	}
	snap.ChainsAlive = alive
	if t, ok := validTemperature(stats["Temp"]); ok && t > snap.TempBoardMax {
		snap.TempBoardMax = t
	}
}

func applyBitdeerFans(snap *MinerSnapshot, stats map[string]any) {
	fanCount := int(jsonInt64(stats, "Fan Count"))
	if fanCount <= 0 {
		for k := range stats {
			if !strings.HasSuffix(k, " Speed") || strings.HasPrefix(k, "PSU ") {
				continue
			}
			if n, err := strconv.Atoi(strings.TrimSuffix(k, " Speed")); err == nil && n+1 > fanCount {
				fanCount = n + 1
			}
		}
	}
	for i := 0; i < fanCount; i++ {
		if rpm, ok := finiteJSONFloat(stats[fmt.Sprintf("%d Speed", i)]); ok && rpm >= 0 {
			snap.FanRPMs = append(snap.FanRPMs, int(rpm))
		}
	}
	if len(snap.FanRPMs) > 0 && snap.CoolingType == "" {
		snap.CoolingType = "air"
	}
}

func (d *BitdeerDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return readOnlyP1Error(BrandBitdeer, "修改矿池")
}

func (d *BitdeerDriver) Reboot(context.Context, string, []Credential) error {
	return readOnlyP1Error(BrandBitdeer, "远程重启")
}

func (d *BitdeerDriver) Blink(context.Context, string, bool, []Credential) error {
	return readOnlyP1Error(BrandBitdeer, "定位点灯")
}

func (d *BitdeerDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return readOnlyP1Error(BrandBitdeer, "切换功耗模式")
}
