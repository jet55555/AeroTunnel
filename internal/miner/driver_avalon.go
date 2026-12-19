package miner

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// AvalonDriver supports Canaan Avalon miners (A10/A11/A12/A13/A14/A15 series)
// via TCP 4028 CGMiner API (`version`, `summary`, `estats`, `pools`, `ascset`).
type AvalonDriver struct {
	cg *CGMinerClient
}

func NewAvalonDriver(timeout time.Duration) *AvalonDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &AvalonDriver{cg: NewCGMinerClient(timeout)}
}

func (d *AvalonDriver) Brand() string { return BrandAvalon }

var avalonKVRe = regexp.MustCompile(`([A-Za-z0-9_ ]+)\[([^\]]*)\]`)

func (d *AvalonDriver) Detect(ctx context.Context, ip string, _ []Credential) (bool, *MinerSnapshot, error) {
	isAvalon := false
	var verInfo map[string]any

	if verResp, _, err := d.cg.Command(ctx, ip, "version", ""); err == nil {
		if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
			v := vers[0]
			joined := strings.ToLower(jsonStr(v, "PROD", "MODEL", "Type", "Description", "MAC"))
			if strings.Contains(joined, "avalon") || strings.Contains(joined, "canaan") ||
				hasAnyPrefix(strings.ToLower(jsonStr(v, "PROD", "MODEL")), "a10", "a11", "a12", "a13", "a14", "a15") {
				isAvalon = true
				verInfo = v
			}
		}
	}

	var estatsResp map[string]any
	if !isAvalon {
		if resp, _, err := d.cg.Command(ctx, ip, "estats", ""); err == nil {
			for _, st := range jsonMapSlice(resp, "STATS") {
				for k := range st {
					if strings.HasPrefix(k, "MM ID") {
						isAvalon = true
						estatsResp = resp
						break
					}
				}
				if isAvalon {
					break
				}
			}
		}
	}

	if !isAvalon {
		return false, nil, nil
	}

	snap, err := d.fetchWithCache(ctx, ip, verInfo, estatsResp)
	if err != nil {
		return true, nil, err
	}
	return true, snap, nil
}

func (d *AvalonDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	var verInfo map[string]any
	if verResp, _, err := d.cg.Command(ctx, ip, "version", ""); err == nil {
		if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
			verInfo = vers[0]
		}
	}
	return d.fetchWithCache(ctx, ip, verInfo, nil)
}

func (d *AvalonDriver) fetchWithCache(ctx context.Context, ip string, verInfo map[string]any, estatsResp map[string]any) (*MinerSnapshot, error) {
	sumResp, _, err := d.cg.Command(ctx, ip, "summary", "")
	if err != nil {
		return nil, fmt.Errorf("读取阿瓦隆矿机状态失败: %w", err)
	}

	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandAvalon,
		Algorithm:   "SHA256",
		Status:      StatusOnline,
		PowerMode:   PowerNormal,
		CanWrite:    true,
		UpdatedAtTs: time.Now().UnixMilli(),
	}

	if len(verInfo) > 0 {
		snap.Model = jsonStr(verInfo, "PROD", "MODEL", "Type")
		snap.Firmware = jsonStr(verInfo, "LVERSION", "BVERSION", "CGMiner")
		snap.MAC = jsonStr(verInfo, "MAC")
		hwType := strings.ToUpper(jsonStr(verInfo, "HWTYPE", "MODEL", "PROD"))
		if strings.Contains(hwType, "HY") || strings.Contains(hwType, "HA-") || strings.Contains(hwType, "HA_") {
			snap.CoolingType = "hydro"
		}
	}

	if sums := jsonMapSlice(sumResp, "SUMMARY"); len(sums) > 0 {
		s := sums[0]
		rtGHS := jsonFloat(s, "GHS 5s", "GHS rt")
		avgGHS := jsonFloat(s, "GHS av")
		if rtGHS == 0 && avgGHS == 0 {
			rtGHS = jsonFloat(s, "MHS 5s", "MHS 1m") / 1000.0
			avgGHS = jsonFloat(s, "MHS av", "MHS 15m") / 1000.0
		}
		if rtGHS == 0 {
			rtGHS = avgGHS
		}
		snap.HashrateGHS = rtGHS
		snap.HashrateAvgGHS = avgGHS
		snap.HashrateRT, snap.HashUnit = FormatHashrateFromGHS(rtGHS)
		switch snap.HashUnit {
		case "TH/s":
			snap.HashrateAvg = avgGHS / 1000.0
		case "MH/s":
			snap.HashrateAvg = avgGHS * 1000.0
		default:
			snap.HashrateAvg = avgGHS
		}
		snap.UptimeSec = jsonInt64(s, "Elapsed")
		snap.Accepted = jsonInt64(s, "Accepted")
		snap.Rejected = jsonInt64(s, "Rejected")
	}

	if estatsResp == nil {
		estatsResp, _, _ = d.cg.Command(ctx, ip, "estats", "")
	}
	if estatsResp != nil {
		d.applyEstats(snap, estatsResp)
	}

	if poolResp, _, err := d.cg.Command(ctx, ip, "pools", ""); err == nil {
		pools, acc, rej := parseCGPools(poolResp)
		snap.Pools = pools
		if snap.Accepted == 0 && acc > 0 {
			snap.Accepted = acc
			snap.Rejected = rej
		}
	}

	if snap.Accepted+snap.Rejected > 0 {
		snap.RejectRate = float64(snap.Rejected) * 100.0 / float64(snap.Accepted+snap.Rejected)
	}
	if snap.Model == "" {
		snap.Model = "Avalon"
	}
	return snap, nil
}

func (d *AvalonDriver) applyEstats(snap *MinerSnapshot, resp map[string]any) {
	stats := jsonMapSlice(resp, "STATS")
	var fans []int
	for _, st := range stats {
		for k, v := range st {
			if !strings.HasPrefix(k, "MM ID") {
				continue
			}
			rawStr, ok := v.(string)
			if !ok {
				continue
			}
			kv := parseAvalonKV(rawStr)
			if snap.Firmware == "" && kv["VER"] != "" {
				snap.Firmware = kv["VER"]
			}
			if snap.Model == "" && kv["VER"] != "" {
				// VER often starts with e.g. "1246-21061701_4ec6bb0_..."
				if idx := strings.IndexByte(kv["VER"], '-'); idx > 0 {
					snap.Model = "Avalon " + kv["VER"][:idx]
				}
			}
			if snap.HashrateGHS == 0 {
				for _, hKey := range []string{"GHSspd", "GHSmm", "GHSavg"} {
					if ghs, err := strconv.ParseFloat(kv[hKey], 64); err == nil && ghs > 0 {
						snap.HashrateGHS = ghs
						snap.HashrateRT, snap.HashUnit = FormatHashrateFromGHS(ghs)
						break
					}
				}
			}
			if snap.HashrateAvgGHS == 0 {
				if ghs, err := strconv.ParseFloat(kv["GHSavg"], 64); err == nil && ghs > 0 {
					snap.HashrateAvgGHS = ghs
					if snap.HashUnit == "TH/s" {
						snap.HashrateAvg = ghs / 1000.0
					} else {
						snap.HashrateAvg = ghs
					}
				}
			}
			if tMax, err := strconv.ParseFloat(kv["TMax"], 64); err == nil && tMax > snap.TempChipMax {
				snap.TempChipMax = tMax
			}
			if tAvg, err := strconv.ParseFloat(kv["TAvg"], 64); err == nil && tAvg > 0 {
				snap.TempChipAvg = tAvg
				if snap.TempBoardMax == 0 {
					snap.TempBoardMax = tAvg
				}
			}
			if iTemp, err := strconv.ParseFloat(kv["ITemp"], 64); err == nil && iTemp > 0 {
				snap.TempBoardMax = iTemp
			}
			for i := 1; i <= 4; i++ {
				if f, err := strconv.Atoi(kv[fmt.Sprintf("Fan%d", i)]); err == nil && f > 0 {
					fans = append(fans, f)
				}
			}
			if strings.TrimSpace(kv["FanR"]) == "0%" && len(fans) == 0 {
				snap.CoolingType = "hydro"
			}
			if ps := kv["PS"]; ps != "" {
				// PS format: "0 1200 1295 256 3300 1295 3300" -> index 4 or 6 is power watts
				fields := strings.Fields(ps)
				if len(fields) >= 5 {
					if w, err := strconv.Atoi(fields[4]); err == nil && w > 0 {
						snap.PowerWatts = w
					}
				}
			}
			if wm := kv["WORKMODE"]; wm != "" {
				switch strings.TrimSpace(wm) {
				case "0":
					snap.PowerMode = PowerNormal
				case "1":
					snap.PowerMode = PowerNormal
				case "2":
					snap.PowerMode = PowerLow
				}
			}
			if softOff := kv["SoftOFF"]; softOff == "1" {
				snap.PowerMode = PowerSleep
			}
			if mtAvg := kv["MTavg"]; mtAvg != "" {
				fields := strings.Fields(mtAvg)
				total := 0
				alive := 0
				for _, f := range fields {
					if val, err := strconv.Atoi(f); err == nil {
						total++
						if val > 0 {
							alive++
						}
					}
				}
				if total > 0 {
					snap.ChainsTotal = total
					snap.ChainsAlive = alive
				}
			}
		}
	}
	if len(fans) > 0 {
		snap.FanRPMs = fans
		if snap.CoolingType == "" {
			snap.CoolingType = "air"
		}
	} else if snap.CoolingType == "" {
		upperModel := strings.ToUpper(snap.Model)
		if strings.Contains(upperModel, "HY") || strings.Contains(upperModel, "HA") {
			snap.CoolingType = "hydro"
		} else {
			snap.CoolingType = "air"
		}
	}
	if snap.RatedHashGHS == 0 {
		// Extract nominal TH/s suffix from models like "AvalonMiner 1566HA-512" -> 512000 GH/s.
		if idx := strings.LastIndexByte(snap.Model, '-'); idx > 0 && idx+1 < len(snap.Model) {
			if ths, err := strconv.ParseFloat(strings.TrimSpace(snap.Model[idx+1:]), 64); err == nil && ths >= 20 && ths <= 2000 {
				snap.RatedHashGHS = ths * 1000.0
			}
		}
	}
}

func parseAvalonKV(s string) map[string]string {
	out := make(map[string]string)
	matches := avalonKVRe.FindAllStringSubmatch(s, -1)
	for _, m := range matches {
		if len(m) == 3 {
			k := strings.TrimSpace(m[1])
			if idx := strings.LastIndexByte(k, ' '); idx >= 0 {
				k = k[idx+1:]
			}
			out[k] = strings.TrimSpace(m[2])
		}
	}
	return out
}

func (d *AvalonDriver) SetPools(ctx context.Context, ip string, pools []PoolEntry, creds []Credential) error {
	if len(pools) == 0 {
		return errors.New("矿池列表不能为空")
	}
	cands := MatchCredentials(creds, BrandAvalon, ip)
	var lastErr error
	for _, cred := range cands {
		allOK := true
		for i := 0; i < len(pools) && i < 3; i++ {
			p := pools[i]
			param := fmt.Sprintf("0,setpool,%s,%s,%d,%s,%s,%s",
				cred.Username, cred.Password, i,
				strings.TrimSpace(p.URL), strings.TrimSpace(p.User), p.Pass)
			resp, _, err := d.cg.Command(ctx, ip, "ascset", param)
			if err != nil {
				lastErr = err
				allOK = false
				break
			}
			if !avalonStatusOK(resp) {
				lastErr = fmt.Errorf("阿瓦隆设置矿池 %d 失败: %s", i+1, avalonStatusMsg(resp))
				allOK = false
				break
			}
		}
		if allOK {
			return nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("阿瓦隆修改矿池失败")
	}
	return lastErr
}

func (d *AvalonDriver) Reboot(ctx context.Context, ip string, _ []Credential) error {
	resp, _, err := d.cg.Command(ctx, ip, "ascset", "0,reboot,0")
	if err != nil {
		return fmt.Errorf("阿瓦隆重启失败: %w", err)
	}
	if !avalonStatusOK(resp) {
		return fmt.Errorf("阿瓦隆重启被拒绝: %s", avalonStatusMsg(resp))
	}
	return nil
}

func (d *AvalonDriver) Blink(ctx context.Context, ip string, enable bool, _ []Credential) error {
	flag := "1-0"
	if enable {
		flag = "1-1"
	}
	resp, _, err := d.cg.Command(ctx, ip, "ascset", "0,led,"+flag)
	if err != nil {
		return fmt.Errorf("阿瓦隆点灯失败: %w", err)
	}
	if !avalonStatusOK(resp) {
		return fmt.Errorf("阿瓦隆点灯返回异常: %s", avalonStatusMsg(resp))
	}
	return nil
}

func (d *AvalonDriver) SetPowerMode(ctx context.Context, ip string, mode string, _ []Credential) error {
	var param string
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PowerNormal:
		param = "0,workmode,set,0"
	case PowerLow:
		param = "0,workmode,set,2"
	case PowerSleep:
		param = "0,softoff,1:0"
	default:
		return fmt.Errorf("不支持的功耗模式: %s", mode)
	}
	resp, _, err := d.cg.Command(ctx, ip, "ascset", param)
	if err != nil {
		return fmt.Errorf("阿瓦隆切换功耗模式失败: %w", err)
	}
	if !avalonStatusOK(resp) {
		return fmt.Errorf("阿瓦隆切换功耗模式失败: %s", avalonStatusMsg(resp))
	}
	return nil
}

func avalonStatusOK(resp map[string]any) bool {
	statuses := jsonMapSlice(resp, "STATUS")
	if len(statuses) == 0 {
		return true
	}
	st := strings.ToUpper(jsonStr(statuses[0], "STATUS"))
	return st == "S" || st == "I" || st == ""
}

func avalonStatusMsg(resp map[string]any) string {
	statuses := jsonMapSlice(resp, "STATUS")
	if len(statuses) == 0 {
		return ""
	}
	return jsonStr(statuses[0], "Msg", "Description")
}
