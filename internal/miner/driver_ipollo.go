package miner

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// IPolloDriver provides read-only telemetry for iPollo miners running their
// modified CGMiner stack. Identification uses VERSION markers when present and
// falls back to a plain HTTP brand probe; telemetry uses standard CGMiner JSON
// (version/summary/stats/pools). Writes remain disabled pending hardware tests.
type IPolloDriver struct {
	cg       *CGMinerClient
	hc       *http.Client
	httpPort int
}

func NewIPolloDriver(timeout time.Duration) *IPolloDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &IPolloDriver{
		cg:       NewCGMinerClient(timeout),
		hc:       &http.Client{Timeout: timeout},
		httpPort: 80,
	}
}

func (d *IPolloDriver) Brand() string { return BrandIPollo }

func (d *IPolloDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	verResp, _, verErr := d.cg.Command(ctx, ip, "version", "")
	matched := verErr == nil && jsonValueMentions(verResp, "IPOLLO", "NANO LABS")
	if !matched {
		matched = d.httpPageMentions(ctx, ip, "ipollo")
	}
	if !matched {
		return false, nil, nil
	}
	snap, err := d.fetchWithVersion(ctx, ip, verResp)
	if err != nil {
		return true, nil, err
	}
	return true, snap, nil
}

func (d *IPolloDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	verResp, _, _ := d.cg.Command(ctx, ip, "version", "")
	return d.fetchWithVersion(ctx, ip, verResp)
}

func (d *IPolloDriver) fetchWithVersion(ctx context.Context, ip string, verResp map[string]any) (*MinerSnapshot, error) {
	// Reuse the conservative standard-CGMiner parser for SUMMARY/POOLS first.
	generic := &GenericCGMinerDriver{cg: d.cg}
	snap, err := generic.FetchStats(ctx, ip, nil)
	if err != nil {
		return nil, fmt.Errorf("读取 iPollo CGMiner 状态失败: %w", err)
	}
	snap.Brand = BrandIPollo
	snap.CanWrite = false
	snap.PowerMode = "" // standard SUMMARY does not reliably expose a power-mode mapping
	if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
		v := vers[0]
		if model := firstNonEmptyString(jsonStr(v, "Type", "Miner", "Model", "Description", "PROD")); model != "" {
			snap.Model = model
		}
		if fw := firstNonEmptyString(jsonStr(v, "CompileTime", "CGMiner", "BMMiner", "API")); fw != "" {
			snap.Firmware = fw
		}
	}
	if snap.Model == "" || snap.Model == "CGMiner 兼容矿机" {
		snap.Model = "iPollo"
	} else if !strings.Contains(strings.ToLower(snap.Model), "ipollo") {
		snap.Model = "iPollo " + snap.Model
	}
	if statsResp, _, err := d.cg.Command(ctx, ip, "stats", ""); err == nil {
		applyIPolloStats(snap, statsResp)
	}
	return snap, nil
}

func (d *IPolloDriver) httpPageMentions(ctx context.Context, ip string, needle string) bool {
	if d.hc == nil || d.httpPort <= 0 {
		return false
	}
	host := ip
	if d.httpPort != 80 {
		host = net.JoinHostPort(ip, strconv.Itoa(d.httpPort))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/", nil)
	if err != nil {
		return false
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(string(body)), strings.ToLower(needle))
}

func applyIPolloStats(snap *MinerSnapshot, statsResp map[string]any) {
	stats := jsonMapSlice(statsResp, "STATS")
	fanByIdx := make(map[int]float64)
	total, alive := 0, 0
	for _, st := range stats {
		if snap.Model == "" || snap.Model == "iPollo" {
			if typ := firstNonEmptyString(jsonStr(st, "Type", "Miner", "Model")); typ != "" {
				if strings.Contains(strings.ToLower(typ), "ipollo") {
					snap.Model = typ
				} else {
					snap.Model = "iPollo " + typ
				}
			}
		}
		for k, v := range st {
			if !strings.HasPrefix(k, "fan") {
				continue
			}
			idx, err := strconv.Atoi(strings.TrimPrefix(k, "fan"))
			if err != nil || idx < 0 {
				continue
			}
			if f, ok := finiteJSONFloat(v); ok && f > 0 {
				if prev, exists := fanByIdx[idx]; !exists || f < prev {
					fanByIdx[idx] = f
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
			if t := parseDashMaxFloat(jsonStr(st, fmt.Sprintf("temp_chip%d", i))); t > snap.TempChipMax && t <= 200 {
				snap.TempChipMax = t
			}
			if t := jsonFloat(st, fmt.Sprintf("temp2_%d", i)); t > snap.TempChipMax && t > 0 && t <= 200 {
				snap.TempChipMax = t
			}
			if t := jsonFloat(st, fmt.Sprintf("temp%d", i)); t > snap.TempBoardMax && t > 0 && t <= 200 {
				snap.TempBoardMax = t
			}
			acsKey := fmt.Sprintf("chain_acn%d", i)
			rateKey := fmt.Sprintf("chain_rate%d", i)
			_, hasAcn := st[acsKey]
			_, hasRate := st[rateKey]
			if hasAcn || hasRate {
				if jsonInt64(st, acsKey) > 0 || jsonFloat(st, rateKey) > 0 {
					total++
					if jsonFloat(st, rateKey) > 0 {
						alive++
					}
				}
			}
		}
		if w := int(jsonInt64(st, "power", "Power", "power_rt", "psu_power", "power_consumption", "total_power")); w > 0 && snap.PowerWatts == 0 {
			snap.PowerWatts = w
		}
	}
	if len(fanByIdx) > 0 {
		idxList := make([]int, 0, len(fanByIdx))
		for idx := range fanByIdx {
			idxList = append(idxList, idx)
		}
		sort.Ints(idxList)
		for _, idx := range idxList {
			snap.FanRPMs = append(snap.FanRPMs, int(fanByIdx[idx]))
		}
		snap.CoolingType = "air"
	}
	if total > 0 {
		snap.ChainsTotal = total
		snap.ChainsAlive = alive
	}
}

func (d *IPolloDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return readOnlyP0Error(BrandIPollo, "修改矿池")
}

func (d *IPolloDriver) Reboot(context.Context, string, []Credential) error {
	return readOnlyP0Error(BrandIPollo, "远程重启")
}

func (d *IPolloDriver) Blink(context.Context, string, bool, []Credential) error {
	return readOnlyP0Error(BrandIPollo, "定位点灯")
}

func (d *IPolloDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return readOnlyP0Error(BrandIPollo, "切换功耗模式")
}
