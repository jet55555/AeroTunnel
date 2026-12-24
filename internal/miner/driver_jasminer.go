package miner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// JasminerDriver provides read-only support for Jasminer (Sunlune) miners.
// Stock Jasminer X16-Q firmware serves a bare-JSON command API on TCP 4028:
// `groupctrl` returns summary + pools + boards, `summary`/`pools` also answer
// directly. A CGMiner-style JSON fallback handles firmware variants exposing
// standard VERSION/SUMMARY responses.
type JasminerDriver struct {
	cg *CGMinerClient
}

func NewJasminerDriver(timeout time.Duration) *JasminerDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &JasminerDriver{cg: NewCGMinerClient(timeout)}
}

func (d *JasminerDriver) Brand() string { return BrandJasminer }

func (d *JasminerDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	snap, matched, err := d.fetchStats(ctx, ip)
	if matched {
		return true, snap, err
	}
	return false, nil, nil
}

func (d *JasminerDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	snap, matched, err := d.fetchStats(ctx, ip)
	if matched {
		return snap, err
	}
	if err != nil {
		return nil, err
	}
	return nil, errBrandNotMatched
}

func (d *JasminerDriver) fetchStats(ctx context.Context, ip string) (*MinerSnapshot, bool, error) {
	snap, nativeErr := d.fetchNative(ctx, ip)
	if snap != nil {
		return snap, true, nil
	}
	snap, stdMatched, stdErr := d.fetchStandard(ctx, ip)
	if stdMatched {
		return snap, true, stdErr
	}
	if nativeErr != nil && !errors.Is(nativeErr, errBrandNotMatched) {
		return nil, false, nativeErr
	}
	if stdErr != nil && !errors.Is(stdErr, errBrandNotMatched) {
		return nil, false, stdErr
	}
	return nil, false, nil
}

func (d *JasminerDriver) rawCommand(ctx context.Context, ip, command string) (map[string]any, error) {
	raw, err := d.cg.SendRaw(ctx, ip, []byte(command))
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, errBrandNotMatched
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("解析 Jasminer %s 响应失败: %w", command, err)
	}
	return obj, nil
}

func isJasminerSummary(s map[string]any) bool {
	if len(s) == 0 {
		return false
	}
	miner := strings.ToUpper(jsonStr(s, "miner"))
	if strings.Contains(miner, "JASMINER") || strings.Contains(miner, "SUNLUNE") {
		return true
	}
	// Be tolerant of firmware builds using a shorter miner label while still
	// requiring the distinctive bare-object fields of this API.
	return jsonStr(s, "rt") != "" && jsonStr(s, "avg") != "" && jsonStr(s, "rejectRate") != "" && jsonStr(s, "work_mode") != ""
}

func (d *JasminerDriver) fetchNative(ctx context.Context, ip string) (*MinerSnapshot, error) {
	group, groupErr := d.rawCommand(ctx, ip, "groupctrl")
	var summary, pools, boards map[string]any
	if groupErr == nil {
		if sm, ok := group["summary"].(map[string]any); ok && isJasminerSummary(sm) {
			summary = sm
			pools, _ = group["pools"].(map[string]any)
			boards, _ = group["boards"].(map[string]any)
		}
	}
	if summary == nil {
		sm, err := d.rawCommand(ctx, ip, "summary")
		if err != nil {
			if errors.Is(err, errBrandNotMatched) || errors.Is(groupErr, errBrandNotMatched) {
				return nil, errBrandNotMatched
			}
			if groupErr != nil && !errors.Is(groupErr, errBrandNotMatched) {
				return nil, groupErr
			}
			return nil, err
		}
		if !isJasminerSummary(sm) {
			return nil, errBrandNotMatched
		}
		summary = sm
		if pm, err := d.rawCommand(ctx, ip, "pools"); err == nil {
			pools = pm
		}
	}

	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandJasminer,
		Status:      StatusOnline,
		CanWrite:    false,
		UpdatedAtTs: time.Now().UnixMilli(),
	}
	applyJasminerSummary(snap, summary)
	applyJasminerBoards(snap, boards)
	applyJasminerPools(snap, pools)
	if snap.Model == "" {
		snap.Model = "JASMINER"
	}
	return snap, nil
}

func applyJasminerSummary(snap *MinerSnapshot, s map[string]any) {
	applyWaterSignalFromMap(snap, s)
	if model := jsonStr(s, "miner"); model != "" {
		snap.Model = model
	}
	snap.Firmware = jsonStr(s, "version")
	snap.UptimeSec = jsonInt64(s, "uptime")
	rtGHS, rtOK := parseHashrateStringGHS(jsonStr(s, "rt"))
	avgGHS, avgOK := parseHashrateStringGHS(jsonStr(s, "avg"))
	if !avgOK {
		avgGHS = rtGHS
	}
	if rtOK || avgOK {
		applyNormalizedHashrateExact(snap, rtGHS, avgGHS)
	}
	if t, ok := validTemperature(s["temp_max"]); ok {
		snap.TempChipMax = t
	}
	if rate := strings.TrimSuffix(strings.TrimSpace(jsonStr(s, "rejectRate")), "%"); rate != "" {
		if f, ok := finiteJSONFloat(rate); ok && f >= 0 {
			snap.RejectRate = f
		}
	}
	switch jsonInt64(s, "work_mode") {
	case 1:
		snap.PowerMode = PowerLow
	case 2, 3, 4:
		snap.PowerMode = PowerNormal
	}
	rawNetwork := strings.TrimSpace(jsonStr(s, "network"))
	network := strings.ToLower(rawNetwork)
	if network != "" && network != "connected" && network != "online" {
		snap.LastError = "矿机报告网络未连接 (" + network + ")"
		addVendorAlert(snap, "network", rawNetwork, "Jasminer summary")
	}
}

func parseHashrateStringGHS(raw string) (float64, bool) {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0, false
	}
	f, ok := finiteJSONFloat(fields[0])
	if !ok || f < 0 {
		return 0, false
	}
	unit := ""
	if len(fields) > 1 {
		unit = strings.ToUpper(strings.ReplaceAll(strings.Join(fields[1:], ""), " ", ""))
	}
	switch unit {
	case "H/S":
		return f / 1e9, true
	case "KH/S":
		return f / 1e6, true
	case "MH/S":
		return f / 1000.0, true
	case "GH/S", "G/S", "GPS":
		return f, true
	case "TH/S":
		return f * 1000.0, true
	case "PH/S":
		return f * 1e6, true
	default:
		if unit == "" {
			return f / 1000.0, true
		}
		return 0, false
	}
}

func applyJasminerBoards(snap *MinerSnapshot, boards map[string]any) {
	if len(boards) == 0 {
		return
	}
	// Board-level fans: fan1..fanN are RPM numbers (fan_percentN strings are
	// intentionally ignored).
	for i := 1; i <= 16; i++ {
		if v, ok := boards["fan"+strconv.Itoa(i)]; ok {
			if f, valid := finiteJSONFloat(v); valid && f > 0 {
				snap.FanRPMs = append(snap.FanRPMs, int(f))
			}
		}
	}
	if len(snap.FanRPMs) > 0 {
		snap.CoolingType = "air"
	}
	rows, _ := boards["board"].([]any)
	total, alive := 0, 0
	for _, item := range rows {
		b, ok := item.(map[string]any)
		if !ok {
			continue
		}
		total++
		rate, rateOK := parseHashrateStringGHS(jsonStr(b, "rate"))
		if (rateOK && rate > 0) || strings.Contains(strings.ToUpper(jsonStr(b, "asic_stat")), "O") {
			alive++
		}
		for k, v := range b {
			if !strings.HasPrefix(k, "asic") || !strings.HasSuffix(k, "_temp") {
				continue
			}
			if t, valid := validTemperature(v); valid && t > snap.TempChipMax {
				snap.TempChipMax = t
			}
		}
		if t, valid := validTemperature(b["board_temp_max"]); valid && t > snap.TempChipMax {
			snap.TempChipMax = t
		}
	}
	if total > 0 {
		snap.ChainsTotal = total
		snap.ChainsAlive = alive
	}
}

func applyJasminerPools(snap *MinerSnapshot, pools map[string]any) {
	if len(pools) == 0 {
		return
	}
	markPoolsKnown(snap)
	if inner, ok := pools["pools"].(map[string]any); ok {
		pools = inner
	}
	rows, _ := pools["pool"].([]any)
	var accTotal, rejTotal int64
	for _, item := range rows {
		p, ok := item.(map[string]any)
		if !ok {
			continue
		}
		url := firstNonEmptyString(jsonStr(p, "url", "URL"))
		user := firstNonEmptyString(jsonStr(p, "user", "User"))
		if url == "" && user == "" {
			continue
		}
		acc := jsonInt64(p, "accept", "Accept", "Accepted", "accepted")
		rej := jsonInt64(p, "reject", "Reject", "Rejected", "rejected")
		accTotal += acc
		rejTotal += rej
		snap.Pools = append(snap.Pools, PoolEntry{
			URL:      url,
			User:     user,
			Status:   firstNonEmptyString(jsonStr(p, "status", "Status")),
			Accepted: acc,
			Rejected: rej,
		})
	}
	if accTotal+rejTotal > 0 {
		if snap.Accepted == 0 && snap.Rejected == 0 {
			snap.Accepted = accTotal
			snap.Rejected = rejTotal
		}
		if snap.RejectRate == 0 {
			snap.RejectRate = float64(rejTotal) * 100.0 / float64(accTotal+rejTotal)
		}
	}
}

func (d *JasminerDriver) fetchStandard(ctx context.Context, ip string) (*MinerSnapshot, bool, error) {
	verResp, _, err := d.cg.Command(ctx, ip, "version", "")
	if err != nil {
		return nil, false, err
	}
	if !jsonValueMentions(verResp, "JASMINER", "SUNLUNE") {
		return nil, false, errBrandNotMatched
	}
	generic := &GenericCGMinerDriver{cg: d.cg}
	snap, err := generic.FetchStats(ctx, ip, nil)
	if err != nil {
		return nil, true, fmt.Errorf("读取 Jasminer 标准 CGMiner 响应失败: %w", err)
	}
	snap.Brand = BrandJasminer
	snap.CanWrite = false
	snap.PowerMode = ""
	if snap.Model == "" || snap.Model == "CGMiner 兼容矿机" {
		if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
			snap.Model = firstNonEmptyString(jsonStr(vers[0], "Type", "Miner", "Model", "Description"))
		}
		if snap.Model == "" {
			snap.Model = "JASMINER"
		}
	}
	return snap, true, nil
}

func (d *JasminerDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return readOnlyP0Error(BrandJasminer, "修改矿池")
}

func (d *JasminerDriver) Reboot(context.Context, string, []Credential) error {
	return readOnlyP0Error(BrandJasminer, "远程重启")
}

func (d *JasminerDriver) Blink(context.Context, string, bool, []Credential) error {
	return readOnlyP0Error(BrandJasminer, "定位点灯")
}

func (d *JasminerDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return readOnlyP0Error(BrandJasminer, "切换功耗模式")
}
