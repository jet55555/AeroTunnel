package miner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// AntminerDriver supports Bitmain Antminer stock firmware (S9/S17/S19/S21/T19/T21/L7/L9/KS3/KS5 etc.)
// using TCP 4028 (BMMiner/CGMiner) + HTTP Digest CGI endpoints.
type AntminerDriver struct {
	cg       *CGMinerClient
	httpCli  *DigestClient
	httpPort int // defaults to 80; overridable for tests
}

func NewAntminerDriver(timeout time.Duration) *AntminerDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &AntminerDriver{
		cg:       NewCGMinerClient(timeout),
		httpCli:  NewDigestClient(timeout),
		httpPort: 80,
	}
}

func (d *AntminerDriver) Brand() string { return BrandAntminer }

func (d *AntminerDriver) baseURL(ip string) string {
	port := d.httpPort
	if port <= 0 || port == 80 {
		return "http://" + ip
	}
	return fmt.Sprintf("http://%s:%d", ip, port)
}

func (d *AntminerDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	isAnt := false
	var sysInfo map[string]any

	// Probe HTTP system info first (works even on newer firmware with restricted 4028).
	if info, _, err := d.getJSON(ctx, ip, "/cgi-bin/get_system_info.cgi", creds); err == nil && len(info) > 0 {
		mt := strings.ToLower(jsonStr(info, "minertype", "miner_type", "hostname"))
		if strings.Contains(mt, "antminer") || strings.Contains(mt, "bitmain") ||
			hasAnyPrefix(mt, "s9", "s17", "s19", "s21", "t17", "t19", "t21", "l7", "l9", "ks3", "ks5", "d7", "z15", "e9") {
			isAnt = true
			sysInfo = info
		}
	}

	// Probe 4028 version/stats if HTTP didn't conclusively identify.
	if !isAnt {
		if verResp, _, err := d.cg.Command(ctx, ip, "version", ""); err == nil {
			if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
				v := vers[0]
				joined := strings.ToLower(jsonStr(v, "Type", "Miner", "BMMiner", "Description"))
				if strings.Contains(joined, "antminer") || strings.Contains(joined, "bmminer") ||
					jsonStr(v, "BMMiner") != "" {
					isAnt = true
				}
			}
		}
	}

	if !isAnt {
		return false, nil, nil
	}

	snap, err := d.fetchWithSysInfo(ctx, ip, creds, sysInfo)
	if err != nil {
		return true, nil, err
	}
	return true, snap, nil
}

func (d *AntminerDriver) FetchStats(ctx context.Context, ip string, creds []Credential) (*MinerSnapshot, error) {
	sysInfo, _, _ := d.getJSON(ctx, ip, "/cgi-bin/get_system_info.cgi", creds)
	return d.fetchWithSysInfo(ctx, ip, creds, sysInfo)
}

func (d *AntminerDriver) fetchWithSysInfo(ctx context.Context, ip string, creds []Credential, sysInfo map[string]any) (*MinerSnapshot, error) {
	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandAntminer,
		Status:      StatusOnline,
		PowerMode:   PowerNormal,
		CanWrite:    true,
		UpdatedAtTs: time.Now().UnixMilli(),
	}

	if len(sysInfo) > 0 {
		snap.Model = jsonStr(sysInfo, "minertype", "miner_type")
		snap.MAC = jsonStr(sysInfo, "macaddr", "mac")
		snap.Firmware = jsonStr(sysInfo, "system_filesystem_version", "firmware_type", "system_kernel_version")
		snap.Algorithm = jsonStr(sysInfo, "algorithm")
	}
	netInfo, _, _ := d.getJSON(ctx, ip, "/cgi-bin/get_network_info.cgi", creds)
	applyAntminerNetwork(snap, sysInfo, netInfo)

	gotData := false

	// 1) Try TCP 4028 summary + stats + pools.
	if sumResp, _, err := d.cg.Command(ctx, ip, "summary", ""); err == nil {
		if sums := jsonMapSlice(sumResp, "SUMMARY"); len(sums) > 0 {
			gotData = true
			d.applySummary(snap, sums[0])
		}
	}
	if statResp, _, err := d.cg.Command(ctx, ip, "stats", ""); err == nil {
		if stats := jsonMapSlice(statResp, "STATS"); len(stats) > 0 {
			gotData = true
			d.applyStats(snap, stats)
		}
	}
	if poolResp, _, err := d.cg.Command(ctx, ip, "pools", ""); err == nil {
		pools, acc, rej := parseCGPools(poolResp)
		markPoolsKnown(snap)
		if len(pools) > 0 {
			gotData = true
			snap.Pools = pools
			if snap.Accepted == 0 && acc > 0 {
				snap.Accepted = acc
				snap.Rejected = rej
			}
		}
	}

	// 2) Fallback to HTTP CGI endpoints when 4028 is disabled or incomplete (common on newer S19/S21).
	if !gotData {
		if sumHTTP, _, err := d.getJSON(ctx, ip, "/cgi-bin/summary.cgi", creds); err == nil {
			if sums := jsonMapSlice(sumHTTP, "SUMMARY"); len(sums) > 0 {
				gotData = true
				d.applySummary(snap, sums[0])
			}
		}
		if statHTTP, _, err := d.getJSON(ctx, ip, "/cgi-bin/stats.cgi", creds); err == nil {
			if stats := jsonMapSlice(statHTTP, "STATS"); len(stats) > 0 {
				gotData = true
				d.applyStats(snap, stats)
			}
		}
		if poolHTTP, _, err := d.getJSON(ctx, ip, "/cgi-bin/pools.cgi", creds); err == nil {
			pools, acc, rej := parseCGPools(poolHTTP)
			markPoolsKnown(snap)
			if len(pools) > 0 {
				gotData = true
				snap.Pools = pools
				if snap.Accepted == 0 && acc > 0 {
					snap.Accepted = acc
					snap.Rejected = rej
				}
			}
		}
	}

	// 3) Read miner conf for power mode & fallback pools.
	if conf, _, err := d.getJSON(ctx, ip, "/cgi-bin/get_miner_conf.cgi", creds); err == nil && len(conf) > 0 {
		gotData = true
		modeStr := strings.TrimSpace(jsonStr(conf, "miner-mode", "bitmain-work-mode"))
		if modeStr != "" && strings.IndexFunc(modeStr, func(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') }) >= 0 {
			ensureFaultSignals(snap).RawPowerMode = modeStr
		}
		switch modeStr {
		case "1":
			snap.PowerMode = PowerSleep
		case "3":
			snap.PowerMode = PowerLow
		default:
			snap.PowerMode = PowerNormal
		}
		if len(snap.Pools) == 0 {
			if rawPools, ok := conf["pools"].([]any); ok {
				for _, item := range rawPools {
					if pm, ok := item.(map[string]any); ok {
						snap.Pools = append(snap.Pools, PoolEntry{
							URL:  jsonStr(pm, "url"),
							User: jsonStr(pm, "user"),
							Pass: jsonStr(pm, "pass"),
						})
					}
				}
			}
		}
	}

	if !gotData {
		return nil, errors.New("无法从蚂蚁矿机读取状态（4028 与 HTTP CGI 均失败）")
	}

	// 4) Try PSU telemetry endpoint if power is still unreported.
	if snap.PowerWatts == 0 {
		if psu, _, err := d.getJSON(ctx, ip, "/cgi-bin/get_psu_info.cgi", creds); err == nil && len(psu) > 0 {
			if w := int(jsonInt64(psu, "power", "Power", "power_rt", "psu_power", "pin", "pout")); w > 0 {
				snap.PowerWatts = w
				snap.PowerEstimated = false
			}
		}
	}
	// 5) Fallback to model efficiency estimation when stock Antminer firmware omits wattage.
	if snap.PowerWatts == 0 {
		if estW, estJT := EstimateAntminerPower(snap.Model, snap.HashrateGHS, snap.PowerMode); estW > 0 {
			snap.PowerWatts = estW
			snap.PowerEstimated = true
			if estJT > 0 {
				snap.PowerRateJT = estJT
			}
		}
	}

	if snap.Accepted+snap.Rejected > 0 {
		snap.RejectRate = float64(snap.Rejected) * 100.0 / float64(snap.Accepted+snap.Rejected)
	}
	if snap.Model == "" {
		snap.Model = "Antminer"
	}
	return snap, nil
}

func (d *AntminerDriver) applySummary(snap *MinerSnapshot, s map[string]any) {
	rtGHS := jsonFloat(s, "GHS 5s", "rate_5s", "GHS rt")
	avgGHS := jsonFloat(s, "GHS av", "rate_avg")
	unit := strings.ToUpper(jsonStr(s, "rate_unit"))
	if unit == "MH/S" || unit == "MHS" {
		rtGHS /= 1000.0
		avgGHS /= 1000.0
	} else if unit == "TH/S" || unit == "THS" {
		rtGHS *= 1000.0
		avgGHS *= 1000.0
	}
	if rtGHS == 0 && avgGHS == 0 {
		rtMHS := jsonFloat(s, "MHS 5s")
		avgMHS := jsonFloat(s, "MHS av")
		rtGHS = rtMHS / 1000.0
		avgGHS = avgMHS / 1000.0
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
	snap.UptimeSec = jsonInt64(s, "Elapsed", "elapsed")
	snap.Accepted = jsonInt64(s, "Accepted", "accepted")
	snap.Rejected = jsonInt64(s, "Rejected", "rejected")
	if w := int(jsonInt64(s, "power", "Power", "power_rt", "psu_power", "power_consumption", "total_power")); w > 0 {
		snap.PowerWatts = w
		snap.PowerEstimated = false
	}
}

func (d *AntminerDriver) applyStats(snap *MinerSnapshot, stats []map[string]any) {
	var fans []int
	chainsTotal := 0
	chainsAlive := 0

	for _, st := range stats {
		applyWaterSignalFromMap(snap, st)
		if snap.Model == "" {
			if m := jsonStr(st, "Type", "Miner"); m != "" {
				snap.Model = m
			}
		}
		if snap.Firmware == "" {
			if fw := jsonStr(st, "CompileTime", "BMMiner"); fw != "" {
				snap.Firmware = fw
			}
		}
		// Newer Antminer HTTP /stats.cgi nested "chain" array.
		if chains, ok := st["chain"].([]any); ok && len(chains) > 0 {
			for _, chItem := range chains {
				cm, ok := chItem.(map[string]any)
				if !ok {
					continue
				}
				chainsTotal++
				if jsonFloat(cm, "rate_real", "rate_ideal") > 0 {
					chainsAlive++
				}
				if t := maxFloatFromSlice(cm["temp_chip"]); t > snap.TempChipMax {
					snap.TempChipMax = t
				}
				if t := maxFloatFromSlice(cm["temp_pcb"]); t > snap.TempBoardMax {
					snap.TempBoardMax = t
				}
			}
		}
		if rawFans, ok := st["fan"].([]any); ok {
			for _, f := range rawFans {
				if v, ok := toInt(f); ok && v >= 0 {
					fans = append(fans, v)
				}
			}
		}

		// Classic CGMiner 4028 flat keys (temp2_1..4, temp_chip1..4, fan1..4, chain_rate1..4).
		for i := 1; i <= 4; i++ {
			if f := int(jsonInt64(st, fmt.Sprintf("fan%d", i))); f > 0 {
				fans = append(fans, f)
			}
			if t := jsonFloat(st, fmt.Sprintf("temp2_%d", i), fmt.Sprintf("temp3_%d", i)); t > snap.TempChipMax {
				snap.TempChipMax = t
			}
			if t := parseDashMaxFloat(jsonStr(st, fmt.Sprintf("temp_chip%d", i))); t > snap.TempChipMax {
				snap.TempChipMax = t
			}
			if t := jsonFloat(st, fmt.Sprintf("temp%d", i)); t > snap.TempBoardMax {
				snap.TempBoardMax = t
			}
			if t := parseDashMaxFloat(jsonStr(st, fmt.Sprintf("temp_pcb%d", i))); t > snap.TempBoardMax {
				snap.TempBoardMax = t
			}
			rateKey := fmt.Sprintf("chain_rate%d", i)
			acsKey := fmt.Sprintf("chain_acn%d", i)
			if _, hasAcs := st[acsKey]; hasAcs || jsonStr(st, rateKey) != "" {
				acn := jsonInt64(st, acsKey)
				rate := jsonFloat(st, rateKey)
				if acn > 0 || rate > 0 {
					chainsTotal++
					if rate > 0 {
						chainsAlive++
					}
				}
			}
		}
		if snap.TempChipMax == 0 {
			if t := jsonFloat(st, "temp_max"); t > 0 {
				snap.TempChipMax = t
			}
		}
		if w := int(jsonInt64(st, "power", "Power", "power_rt", "psu_power", "power_consumption", "total_power", "chain_power")); w > 0 {
			snap.PowerWatts = w
			snap.PowerEstimated = false
		}
	}

	if len(fans) > 0 {
		snap.FanRPMs = fans
		snap.CoolingType = "air"
	} else if strings.Contains(strings.ToLower(snap.Model), "hyd") {
		snap.CoolingType = "hydro"
	}
	if chainsTotal > 0 {
		snap.ChainsTotal = chainsTotal
		snap.ChainsAlive = chainsAlive
	}
}

// applyAntminerNetwork prefers get_network_info.cgi (current nettype/ipaddress
// plus conf_* desired settings) and falls back to get_system_info.cgi fields
// returned by older firmware.
func applyAntminerNetwork(snap *MinerSnapshot, sysInfo, netInfo map[string]any) {
	modeRaw := firstNonEmptyString(jsonStr(netInfo, "nettype"), jsonStr(sysInfo, "nettype"), jsonStr(netInfo, "conf_nettype"), jsonStr(sysInfo, "conf_nettype"))
	ipAddr := firstNonEmptyString(jsonStr(netInfo, "ipaddress"), jsonStr(netInfo, "conf_ipaddress"), jsonStr(sysInfo, "ipaddress"))
	mask := firstNonEmptyString(jsonStr(netInfo, "netmask"), jsonStr(netInfo, "conf_netmask"), jsonStr(sysInfo, "netmask"))
	gateway := firstNonEmptyString(jsonStr(sysInfo, "gateway"), jsonStr(netInfo, "gateway"), jsonStr(netInfo, "conf_gateway"))
	dnsRaw := firstNonEmptyString(jsonStr(sysInfo, "dnsservers"), jsonStr(netInfo, "dnsservers"), jsonStr(netInfo, "conf_dnsservers"))
	hostname := firstNonEmptyString(jsonStr(netInfo, "conf_hostname"), jsonStr(netInfo, "hostname"), jsonStr(sysInfo, "hostname"))
	if modeRaw == "" && ipAddr == "" && mask == "" && gateway == "" && dnsRaw == "" && hostname == "" {
		return
	}
	if ipAddr == "" {
		ipAddr = snap.IP
	}
	snap.Network = &NetworkConfig{
		Mode:     normalizeIPMode(modeRaw),
		IP:       ipAddr,
		Netmask:  mask,
		Gateway:  gateway,
		DNS:      NormalizeDNSList([]string{dnsRaw}),
		Hostname: hostname,
	}
}

func (d *AntminerDriver) NetworkCapabilities() NetworkCapabilities {
	return NetworkCapabilitiesForBrand(BrandAntminer)
}

// SetNetworkConfig uses the official Antminer Digest CGI endpoint. ipPro=2 is
// static (ipAddress/ipSub/ipGateway/ipDns) and ipPro=1 is DHCP.
func (d *AntminerDriver) SetNetworkConfig(ctx context.Context, ip string, cfg NetworkConfig, creds []Credential) error {
	cfg = NormalizeNetworkConfig(cfg)
	if err := ValidateNetworkConfig(cfg, BrandAntminer); err != nil {
		return err
	}
	hostname := cfg.Hostname
	if hostname == "" {
		if netInfo, _, err := d.getJSON(ctx, ip, "/cgi-bin/get_network_info.cgi", creds); err == nil {
			hostname = firstNonEmptyString(jsonStr(netInfo, "conf_hostname"), jsonStr(netInfo, "hostname"))
		}
	}
	if hostname == "" {
		if sysInfo, _, err := d.getJSON(ctx, ip, "/cgi-bin/get_system_info.cgi", creds); err == nil {
			hostname = jsonStr(sysInfo, "hostname")
		}
	}
	if hostname == "" {
		hostname = "Antminer"
	}
	payload := map[string]any{
		"ipHost": hostname,
		"ipPro":  1,
	}
	if cfg.Mode == IPModeStatic {
		payload["ipPro"] = 2
		payload["ipAddress"] = cfg.IP
		payload["ipSub"] = cfg.Netmask
		payload["ipGateway"] = cfg.Gateway
		payload["ipDns"] = cfg.DNS[0]
	}
	raw, _ := json.Marshal(payload)
	if _, _, err := d.postWithCreds(ctx, ip, "/cgi-bin/set_network_conf.cgi", "application/json", raw, creds); err != nil {
		return fmt.Errorf("蚂蚁设置网络配置失败: %w", err)
	}
	return nil
}

// SetPools updates Antminer pool configuration while preserving existing fan/mode/frequency fields.
func (d *AntminerDriver) SetPools(ctx context.Context, ip string, pools []PoolEntry, creds []Credential) error {
	if len(pools) == 0 {
		return errors.New("矿池列表不能为空")
	}
	// Normalize to 3 slots (Antminer standard).
	slots := make([]map[string]any, 3)
	for i := 0; i < 3; i++ {
		if i < len(pools) {
			slots[i] = map[string]any{
				"url":  strings.TrimSpace(pools[i].URL),
				"user": strings.TrimSpace(pools[i].User),
				"pass": pools[i].Pass,
			}
		} else {
			slots[i] = map[string]any{"url": "", "user": "", "pass": ""}
		}
	}

	conf, usedCred, err := d.getJSON(ctx, ip, "/cgi-bin/get_miner_conf.cgi", creds)
	if err == nil && len(conf) > 0 {
		conf["pools"] = slots
		payload, _ := json.Marshal(conf)
		status, body, _, postErr := d.httpCli.Do(ctx, http.MethodPost, d.baseURL(ip)+"/cgi-bin/set_miner_conf.cgi", "application/json", payload, usedCred.Username, usedCred.Password)
		if postErr != nil {
			return fmt.Errorf("蚂蚁写入矿池配置失败: %w", postErr)
		}
		if status == http.StatusOK && !looksLikeAntminerError(body) {
			return nil
		}
		if status == http.StatusUnauthorized {
			return errors.New("蚂蚁矿机后台认证失败（请检查账号密码）")
		}
	}

	// Fallback for legacy S9/S17 form-encoded set_miner_conf.cgi.
	form := url.Values{}
	for i := 0; i < 3; i++ {
		idx := i + 1
		u, usr, pw := "", "", ""
		if i < len(pools) {
			u = strings.TrimSpace(pools[i].URL)
			usr = strings.TrimSpace(pools[i].User)
			pw = pools[i].Pass
		}
		form.Set(fmt.Sprintf("_ant_pool%durl", idx), u)
		form.Set(fmt.Sprintf("_ant_pool%duser", idx), usr)
		form.Set(fmt.Sprintf("_ant_pool%dpw", idx), pw)
	}
	_, _, formErr := d.postWithCreds(ctx, ip, "/cgi-bin/set_miner_conf.cgi", "application/x-www-form-urlencoded", []byte(form.Encode()), creds)
	if formErr != nil {
		return fmt.Errorf("蚂蚁修改矿池失败: %w", formErr)
	}
	return nil
}

func (d *AntminerDriver) Reboot(ctx context.Context, ip string, creds []Credential) error {
	_, _, err := d.getWithCreds(ctx, ip, "/cgi-bin/reboot.cgi", creds)
	if err != nil {
		return fmt.Errorf("蚂蚁重启失败: %w", err)
	}
	return nil
}

func (d *AntminerDriver) Blink(ctx context.Context, ip string, enable bool, creds []Credential) error {
	payload, _ := json.Marshal(map[string]any{"blink": enable})
	_, _, err := d.postWithCreds(ctx, ip, "/cgi-bin/blink.cgi", "application/json", payload, creds)
	if err != nil {
		// Fallback for older CGI query/form variant.
		action := "stop"
		if enable {
			action = "start"
		}
		form := url.Values{"action": {action}}
		if _, _, err2 := d.postWithCreds(ctx, ip, "/cgi-bin/blink.cgi", "application/x-www-form-urlencoded", []byte(form.Encode()), creds); err2 != nil {
			return fmt.Errorf("蚂蚁点灯操作失败: %w", err)
		}
	}
	return nil
}

func (d *AntminerDriver) SetPowerMode(ctx context.Context, ip string, mode string, creds []Credential) error {
	modeVal := "0"
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PowerSleep:
		modeVal = "1"
	case PowerLow:
		modeVal = "3"
	case PowerNormal:
		modeVal = "0"
	default:
		return fmt.Errorf("不支持的功耗模式: %s", mode)
	}
	conf, usedCred, err := d.getJSON(ctx, ip, "/cgi-bin/get_miner_conf.cgi", creds)
	if err != nil || len(conf) == 0 {
		return fmt.Errorf("读取蚂蚁原配置失败，无法切换功耗模式: %w", err)
	}
	conf["miner-mode"] = modeVal
	if _, hasWork := conf["bitmain-work-mode"]; hasWork {
		conf["bitmain-work-mode"] = modeVal
	}
	payload, _ := json.Marshal(conf)
	status, body, _, postErr := d.httpCli.Do(ctx, http.MethodPost, d.baseURL(ip)+"/cgi-bin/set_miner_conf.cgi", "application/json", payload, usedCred.Username, usedCred.Password)
	if postErr != nil {
		return fmt.Errorf("蚂蚁切换功耗模式失败: %w", postErr)
	}
	if status == http.StatusUnauthorized {
		return errors.New("蚂蚁矿机后台认证失败（请检查账号密码）")
	}
	if status != http.StatusOK || looksLikeAntminerError(body) {
		return fmt.Errorf("蚂蚁切换功耗模式返回异常状态 (%d)", status)
	}
	return nil
}

func (d *AntminerDriver) getJSON(ctx context.Context, ip, path string, creds []Credential) (map[string]any, Credential, error) {
	body, used, err := d.getWithCreds(ctx, ip, path, creds)
	if err != nil {
		return nil, used, err
	}
	var obj map[string]any
	if err := json.Unmarshal(bytesTrimSpace(body), &obj); err != nil {
		return nil, used, err
	}
	return obj, used, nil
}

func (d *AntminerDriver) getWithCreds(ctx context.Context, ip, path string, creds []Credential) ([]byte, Credential, error) {
	cands := MatchCredentials(creds, BrandAntminer, ip)
	var lastErr error
	for _, c := range cands {
		status, body, _, err := d.httpCli.Do(ctx, http.MethodGet, d.baseURL(ip)+path, "", nil, c.Username, c.Password)
		if err != nil {
			lastErr = err
			continue
		}
		if status == http.StatusUnauthorized {
			lastErr = errors.New("认证失败 (401)")
			continue
		}
		if status >= 200 && status < 300 {
			return body, c, nil
		}
		lastErr = fmt.Errorf("HTTP 状态 %d", status)
	}
	if lastErr == nil {
		lastErr = errors.New("无可用认证凭据")
	}
	return nil, Credential{}, lastErr
}

func (d *AntminerDriver) postWithCreds(ctx context.Context, ip, path, contentType string, payload []byte, creds []Credential) ([]byte, Credential, error) {
	cands := MatchCredentials(creds, BrandAntminer, ip)
	var lastErr error
	for _, c := range cands {
		status, body, _, err := d.httpCli.Do(ctx, http.MethodPost, d.baseURL(ip)+path, contentType, payload, c.Username, c.Password)
		if err != nil {
			lastErr = err
			continue
		}
		if status == http.StatusUnauthorized {
			lastErr = errors.New("认证失败 (401)")
			continue
		}
		if status >= 200 && status < 300 && !looksLikeAntminerError(body) {
			return body, c, nil
		}
		lastErr = fmt.Errorf("HTTP 状态 %d", status)
	}
	if lastErr == nil {
		lastErr = errors.New("无可用认证凭据")
	}
	return nil, Credential{}, lastErr
}

func looksLikeAntminerError(body []byte) bool {
	s := strings.ToLower(strings.TrimSpace(string(body)))
	if s == "" {
		return false
	}
	// Antminer S19/S21 returns {"stats":"success","code":"M000"} on success and {"stats":"error",...} on failure.
	if strings.Contains(s, `"stats":"error"`) || strings.Contains(s, `"code":"e`) {
		return true
	}
	return false
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func parseDashMaxFloat(s string) float64 {
	var best float64
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == ',' || r == ' ' || r == '/'
	}) {
		if v, err := strconv.ParseFloat(strings.TrimSpace(part), 64); err == nil && v > best && v < 200 {
			best = v
		}
	}
	return best
}

func maxFloatFromSlice(v any) float64 {
	arr, ok := v.([]any)
	if !ok {
		return 0
	}
	var best float64
	for _, item := range arr {
		switch t := item.(type) {
		case float64:
			if t > best && t < 200 {
				best = t
			}
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil && f > best && f < 200 {
				best = f
			}
		}
	}
	return best
}

func toInt(v any) (int, bool) {
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(t))
		return i, err == nil
	default:
		return 0, false
	}
}

// EstimateAntminerPower estimates power consumption (Watts) and J/TH efficiency for stock
// Antminer models whose firmware omits live PSU wattage telemetry.
func EstimateAntminerPower(model string, hashrateGHS float64, powerMode string) (int, float64) {
	if strings.EqualFold(powerMode, PowerSleep) {
		return 120, 0
	}
	if hashrateGHS <= 0.01 {
		return 0, 0
	}
	u := strings.ToUpper(strings.TrimSpace(model))
	ths := hashrateGHS / 1000.0

	// Scrypt / Kaspa / Dash / Equihash models where hashrate is GH/s or low TH/s.
	switch {
	case strings.Contains(u, "L9"):
		// ~16 GH/s @ 3360W => ~210 W per GH/s
		return int(hashrateGHS * 210.0), 0
	case strings.Contains(u, "L7"):
		// ~9.5 GH/s @ 3425W => ~360 W per GH/s
		return int(hashrateGHS * 360.0), 0
	case strings.Contains(u, "KS5"):
		// ~21 TH/s @ 3150W => ~150 J/TH
		return int(ths * 150.0), 150.0
	case strings.Contains(u, "KS3"):
		// ~9.4 TH/s @ 3500W => ~372 J/TH
		return int(ths * 372.0), 372.0
	case strings.Contains(u, "D7"):
		return 3148, 0
	case strings.Contains(u, "Z15"):
		return 1510, 0
	case strings.Contains(u, "E9"):
		return 1920, 0
	}

	// SHA-256 Antminer efficiency table (J/TH), ordered most-specific first.
	jt := 0.0
	switch {
	case strings.Contains(u, "S21 XP") && strings.Contains(u, "HYD"):
		jt = 12.0
	case strings.Contains(u, "S21 XP"):
		jt = 13.5
	case strings.Contains(u, "S21 PRO"):
		jt = 15.0
	case strings.Contains(u, "S21+") && strings.Contains(u, "HYD"):
		jt = 15.0
	case strings.Contains(u, "S21+"):
		jt = 16.5
	case strings.Contains(u, "S21 HYD") || (strings.Contains(u, "S21") && strings.Contains(u, "HYD")):
		jt = 16.0
	case strings.Contains(u, "S21"):
		jt = 17.5
	case strings.Contains(u, "T21"):
		jt = 19.0
	case strings.Contains(u, "S19 XP") && strings.Contains(u, "HYD"):
		jt = 20.8
	case strings.Contains(u, "S19J XP") || strings.Contains(u, "S19 XP"):
		jt = 21.5
	case strings.Contains(u, "S19K PRO"):
		jt = 23.0
	case strings.Contains(u, "S19 PRO+ HYD") || strings.Contains(u, "S19J PRO+"):
		jt = 27.5
	case strings.Contains(u, "S19J PRO") || strings.Contains(u, "S19 PRO"):
		jt = 29.5
	case strings.Contains(u, "S19 HYD"):
		jt = 29.5
	case strings.Contains(u, "S19"):
		jt = 34.5
	case strings.Contains(u, "T19"):
		jt = 37.5
	case strings.Contains(u, "S17") || strings.Contains(u, "T17"):
		jt = 45.0
	case strings.Contains(u, "S9"):
		jt = 95.0
	default:
		if ths >= 10 {
			jt = 22.0
		}
	}
	if jt <= 0 {
		return 0, 0
	}
	if strings.EqualFold(powerMode, PowerLow) {
		jt *= 0.92
	}
	watts := int(ths * jt)
	if watts < 100 {
		return 0, 0
	}
	return watts, jt
}
