package miner

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// WhatsMinerDriver supports MicroBT WhatsMiner (M20/M30/M50/M60 series) via TCP 4028 API v2,
// including zero-dependency MD5-crypt token derivation and AES-256-ECB encrypted write commands.
type WhatsMinerDriver struct {
	cg *CGMinerClient

	faultMu          sync.Mutex
	lastErrProbeByIP map[string]int64
	lastErrCodesByIP map[string][]string
}

func NewWhatsMinerDriver(timeout time.Duration) *WhatsMinerDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &WhatsMinerDriver{cg: NewCGMinerClient(timeout)}
}

func (d *WhatsMinerDriver) Brand() string { return BrandWhatsMiner }

func (d *WhatsMinerDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	// WhatsMiner responds to {"cmd":"get_version"} with api_ver/fw_ver, or summary with Power/BTMiner fields.
	isWM := false
	var verMsg map[string]any

	if resp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_version"}); err == nil {
		if msg, ok := resp["Msg"].(map[string]any); ok {
			if jsonStr(msg, "api_ver", "fw_ver") != "" {
				isWM = true
				verMsg = msg
			}
		}
	}

	if !isWM {
		if sumResp, _, err := d.cg.Command(ctx, ip, "summary", ""); err == nil {
			sumMap := extractWhatsMinerSummary(sumResp)
			if len(sumMap) == 0 {
				if altResp, altErr := d.sendCmd(ctx, ip, map[string]any{"cmd": "summary"}); altErr == nil {
					sumMap = extractWhatsMinerSummary(altResp)
				}
			}
			if s := sumMap; len(s) > 0 {
				if jsonFloat(s, "Power", "Factory GHS", "Chip Temp Max") > 0 ||
					jsonStr(s, "Power Mode", "MAC") != "" {
					isWM = true
				}
			}
		}
	}

	if !isWM {
		return false, nil, nil
	}

	snap, err := d.fetchWithVersion(ctx, ip, verMsg)
	if err != nil {
		return true, nil, err
	}
	return true, snap, nil
}

func (d *WhatsMinerDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	var verMsg map[string]any
	if resp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_version"}); err == nil {
		if msg, ok := resp["Msg"].(map[string]any); ok {
			verMsg = msg
		}
	}
	return d.fetchWithVersion(ctx, ip, verMsg)
}

func (d *WhatsMinerDriver) fetchWithVersion(ctx context.Context, ip string, verMsg map[string]any) (*MinerSnapshot, error) {
	sumResp, _, err := d.cg.Command(ctx, ip, "summary", "")
	if err != nil {
		return nil, fmt.Errorf("读取神马矿机状态失败: %w", err)
	}

	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandWhatsMiner,
		Status:      StatusOnline,
		CanWrite:    true,
		UpdatedAtTs: time.Now().UnixMilli(),
	}
	statusMode, statusKnown := "", false
	if statusResp, statusErr := d.sendCmd(ctx, ip, map[string]any{"cmd": "status"}); statusErr == nil {
		statusMode, statusKnown = whatsMinerStatusPowerMode(statusResp)
	}
	summaryPowerMode := ""

	if len(verMsg) > 0 {
		fw := jsonStr(verMsg, "fw_ver")
		api := jsonStr(verMsg, "api_ver")
		if fw != "" && api != "" {
			snap.Firmware = fmt.Sprintf("%s (API %s)", fw, api)
		} else if fw != "" {
			snap.Firmware = fw
		} else {
			snap.Firmware = api
		}
		if mt := jsonStr(verMsg, "miner_type", "minertype", "model"); mt != "" {
			if !strings.Contains(strings.ToLower(mt), "whatsminer") {
				snap.Model = "WhatsMiner " + mt
			} else {
				snap.Model = mt
			}
		}
	}

	sumMap := extractWhatsMinerSummary(sumResp)
	if len(sumMap) == 0 {
		if altResp, altErr := d.sendCmd(ctx, ip, map[string]any{"cmd": "summary"}); altErr == nil {
			sumMap = extractWhatsMinerSummary(altResp)
		}
	}
	if s := sumMap; len(s) > 0 {
		rtMHS := jsonFloat(s, "HS RT", "MHS 5s", "MHS 1m")
		avgMHS := jsonFloat(s, "MHS av", "MHS 15m")
		// WhatsMiner summary reports HS RT / MHS av in MH/s (e.g. 495848160 = 495.85 TH/s).
		rtGHS := rtMHS / 1000.0
		avgGHS := avgMHS / 1000.0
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
		if fg := jsonFloat(s, "Factory GHS"); fg > 0 {
			snap.RatedHashGHS = fg
		}

		snap.TempChipMax = jsonFloat(s, "Chip Temp Max", "Temperature")
		snap.TempChipAvg = jsonFloat(s, "Chip Temp Avg")
		snap.TempBoardMax = jsonFloat(s, "Temperature", "Env Temp")
		fanIn := int(jsonInt64(s, "Fan Speed In"))
		fanOut := int(jsonInt64(s, "Fan Speed Out"))
		if fanIn > 0 || fanOut > 0 {
			snap.FanRPMs = []int{fanIn, fanOut}
			snap.CoolingType = "air"
		} else if _, hasFanIn := s["Fan Speed In"]; hasFanIn {
			snap.CoolingType = "hydro"
		}
		snap.PowerWatts = int(jsonInt64(s, "Power", "Power_RT"))
		if pr := jsonFloat(s, "Power Rate"); pr > 0 {
			snap.PowerRateJT = pr
		}
		snap.UptimeSec = jsonInt64(s, "Elapsed", "Uptime")
		snap.Accepted = jsonInt64(s, "Accepted")
		snap.Rejected = jsonInt64(s, "Rejected")
		if snap.MAC == "" {
			snap.MAC = jsonStr(s, "MAC")
		}

		summaryPowerMode = normalizeWhatsMinerPowerMode(jsonStr(s, "Power Mode"))
		snap.Algorithm = "SHA256"
	}
	// `status` is the live BTMiner state. summary's "Power Mode" can remain stale
	// (for example "Normal"/"Low") after power_off, so it is only a legacy fallback.
	switch {
	case statusMode != "":
		snap.PowerMode = statusMode
	case summaryPowerMode != "":
		snap.PowerMode = summaryPowerMode
	case statusKnown:
		snap.PowerMode = PowerNormal
	}

	if infoResp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_miner_info"}); err == nil {
		if msg, ok := infoResp["Msg"].(map[string]any); ok {
			if snap.Model == "" {
				if m := jsonStr(msg, "miner_type", "minertype", "model"); m != "" {
					snap.Model = m
				}
			}
			if mac := jsonStr(msg, "mac"); mac != "" {
				snap.MAC = mac
			}
			if led := strings.ToLower(jsonStr(msg, "ledstat")); led != "" && led != "auto" {
				snap.BlinkOn = true
			}
			snap.Network = parseWhatsMinerNetwork(msg, ip)
		}
	}

	if devResp, _, err := d.cg.Command(ctx, ip, "edevs", ""); err == nil {
		devs := jsonMapSlice(devResp, "DEVS")
		if len(devs) > 0 {
			snap.ChainsTotal = len(devs)
			alive := 0
			var sumDevRT, sumDevAvg, sumFactoryGHS float64
			for _, dev := range devs {
				if snap.Model == "" {
					if m := jsonStr(dev, "Name", "Model"); m != "" && strings.Contains(strings.ToUpper(m), "M") {
						snap.Model = m
					}
				}
				rt := jsonFloat(dev, "HS RT", "MHS 5s", "MHS 1m")
				av := jsonFloat(dev, "MHS av", "MHS 15m")
				if rt > 0 || av > 0 {
					alive++
					sumDevRT += rt
					sumDevAvg += av
				}
				sumFactoryGHS += jsonFloat(dev, "Factory GHS")
				if t := jsonFloat(dev, "Chip Temp Max", "Temperature"); t > snap.TempChipMax {
					snap.TempChipMax = t
				}
			}
			snap.ChainsAlive = alive
			if snap.RatedHashGHS == 0 && sumFactoryGHS > 0 {
				snap.RatedHashGHS = sumFactoryGHS
			}
			// Fallback hashrate from edevs sum when summary lacked hashrate.
			if snap.HashrateGHS == 0 && (sumDevRT > 0 || sumDevAvg > 0) {
				// Newer BTMiner API 2.2.x reports per-board edevs HS RT in TH/s (e.g. 123.4),
				// whereas older builds report MH/s (e.g. 62000000).
				scale := 1.0 / 1000.0 // MH/s -> GH/s
				if sumDevRT > 0 && sumDevRT < 5000 {
					scale = 1000.0 // TH/s -> GH/s
				}
				rtGHS := sumDevRT * scale
				avgGHS := sumDevAvg * scale
				if rtGHS == 0 {
					rtGHS = avgGHS
				}
				snap.HashrateGHS = rtGHS
				snap.HashrateAvgGHS = avgGHS
				snap.HashrateRT, snap.HashUnit = FormatHashrateFromGHS(rtGHS)
				if snap.HashUnit == "TH/s" {
					snap.HashrateAvg = avgGHS / 1000.0
				} else {
					snap.HashrateAvg = avgGHS
				}
			}
		}
	}

	if snap.CoolingType == "" {
		upperModel := strings.ToUpper(snap.Model)
		if strings.Contains(upperModel, "M33") || strings.Contains(upperModel, "M53") ||
			strings.Contains(upperModel, "M63") || strings.Contains(upperModel, "M66") ||
			strings.Contains(upperModel, "HYD") {
			snap.CoolingType = "hydro"
		} else {
			snap.CoolingType = "air"
		}
	}

	if poolResp, _, err := d.cg.Command(ctx, ip, "pools", ""); err == nil {
		pools, acc, rej := parseCGPools(poolResp)
		markPoolsKnown(snap)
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
		snap.Model = "WhatsMiner"
	}
	applyWhatsMinerStatusSignals(snap, sumMap, nil)
	d.attachWhatsMinerErrorCodes(ctx, ip, snap)
	return snap, nil
}

// whatsMinerStatusPowerMode reads the live mining/power state from the plaintext
// `status` command. Firmware variants either wrap fields in Msg or return them at
// the top level (an older build nests them in SUMMARY). A stopped BTMiner is
// reported as sleep regardless of the last active power mode.
func whatsMinerStatusPowerMode(resp map[string]any) (mode string, known bool) {
	if len(resp) == 0 {
		return "", false
	}
	status := resp
	if msg, ok := resp["Msg"].(map[string]any); ok {
		status = msg
	} else if sums := jsonMapSlice(resp, "SUMMARY"); len(sums) > 0 {
		status = sums[0]
	}

	for _, key := range []string{"mineroff", "btmineroff"} {
		raw, ok := status[key]
		if !ok {
			continue
		}
		off, valid := whatsMinerBool(raw)
		if !valid {
			continue
		}
		known = true
		if off {
			return PowerSleep, true
		}
	}

	if m := normalizeWhatsMinerPowerMode(jsonStr(status, "power_mode", "Power Mode", "PowerMode")); m != "" {
		return m, true
	}
	return "", known
}

// normalizeWhatsMinerPowerMode maps firmware-specific power mode names onto the
// snapshot's stable normal/low/sleep values. Empty input stays unknown so callers
// can distinguish a missing field from a genuine "Normal" report.
func normalizeWhatsMinerPowerMode(raw string) string {
	pm := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case pm == "":
		return ""
	case strings.Contains(pm, "sleep") || strings.Contains(pm, "off") || strings.Contains(pm, "stop"):
		return PowerSleep
	case strings.Contains(pm, "low"):
		return PowerLow
	default:
		return PowerNormal
	}
}

func whatsMinerBool(raw any) (bool, bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case float64:
		return v != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "1", "yes", "on":
			return true, true
		case "false", "0", "no", "off":
			return false, true
		}
	}
	return false, false
}

func (d *WhatsMinerDriver) SetPools(ctx context.Context, ip string, pools []PoolEntry, creds []Credential) error {
	if len(pools) == 0 {
		return errors.New("矿池列表不能为空")
	}
	params := map[string]any{"cmd": "update_pools"}
	for i := 0; i < 3; i++ {
		idx := i + 1
		u, usr, pw := "", "", ""
		if i < len(pools) {
			u = strings.TrimSpace(pools[i].URL)
			usr = strings.TrimSpace(pools[i].User)
			pw = pools[i].Pass
		}
		params[fmt.Sprintf("pool%d", idx)] = u
		params[fmt.Sprintf("worker%d", idx)] = usr
		params[fmt.Sprintf("passwd%d", idx)] = pw
	}
	_, err := d.sendEncryptedWrite(ctx, ip, params, creds)
	return err
}

func (d *WhatsMinerDriver) Reboot(ctx context.Context, ip string, creds []Credential) error {
	_, err := d.sendEncryptedWrite(ctx, ip, map[string]any{"cmd": "reboot"}, creds)
	return err
}

func (d *WhatsMinerDriver) Blink(ctx context.Context, ip string, enable bool, creds []Credential) error {
	if !enable {
		_, err := d.sendEncryptedWrite(ctx, ip, map[string]any{
			"cmd":   "set_led",
			"param": "auto",
		}, creds)
		return err
	}
	_, err := d.sendEncryptedWrite(ctx, ip, map[string]any{
		"cmd":      "set_led",
		"color":    "red",
		"period":   200,
		"duration": 100,
		"start":    0,
	}, creds)
	return err
}

func (d *WhatsMinerDriver) SetPowerMode(ctx context.Context, ip string, mode string, creds []Credential) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PowerLow:
		_, err := d.sendEncryptedWrite(ctx, ip, map[string]any{"cmd": "set_low_power"}, creds)
		return err
	case PowerSleep:
		_, err := d.sendEncryptedWrite(ctx, ip, map[string]any{
			"cmd":        "power_off",
			"respbefore": "true",
		}, creds)
		return err
	case PowerNormal:
		// First try normal power; if sleeping, wake up with pre_power_on.
		if _, err := d.sendEncryptedWrite(ctx, ip, map[string]any{"cmd": "set_normal_power"}, creds); err != nil {
			_, err2 := d.sendEncryptedWrite(ctx, ip, map[string]any{"cmd": "pre_power_on"}, creds)
			if err2 != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("不支持的功耗模式: %s", mode)
	}
}

// parseWhatsMinerNetwork reads the network fields returned by get_miner_info.
// Firmware variants use proto/nettype/conf_nettype and ip/ipaddress aliases.
func parseWhatsMinerNetwork(msg map[string]any, fallbackIP string) *NetworkConfig {
	modeRaw := firstNonEmptyString(jsonStr(msg, "proto"), jsonStr(msg, "nettype"), jsonStr(msg, "conf_nettype"))
	ipRaw := firstNonEmptyString(jsonStr(msg, "ip"), jsonStr(msg, "ipaddress"), jsonStr(msg, "conf_ipaddress"))
	mask := firstNonEmptyString(jsonStr(msg, "netmask"), jsonStr(msg, "conf_netmask"))
	gateway := firstNonEmptyString(jsonStr(msg, "gateway"), jsonStr(msg, "conf_gateway"))
	dnsRaw := firstNonEmptyString(jsonStr(msg, "dns"), jsonStr(msg, "dnsservers"), jsonStr(msg, "conf_dnsservers"))
	hostname := firstNonEmptyString(jsonStr(msg, "hostname"), jsonStr(msg, "conf_hostname"))
	if modeRaw == "" && ipRaw == "" && mask == "" && gateway == "" && dnsRaw == "" && hostname == "" {
		return nil
	}
	if ipRaw == "" {
		ipRaw = fallbackIP
	}
	return &NetworkConfig{
		Mode:     normalizeIPMode(modeRaw),
		IP:       ipRaw,
		Netmask:  mask,
		Gateway:  gateway,
		DNS:      NormalizeDNSList([]string{dnsRaw}),
		Hostname: hostname,
	}
}

func (d *WhatsMinerDriver) NetworkCapabilities() NetworkCapabilities {
	return NetworkCapabilitiesForBrand(BrandWhatsMiner)
}

// SetNetworkConfig uses the encrypted WhatsMiner net_config write command.
// Static configuration takes ip/mask/gate/dns/host; DHCP uses param="dhcp".
func (d *WhatsMinerDriver) SetNetworkConfig(ctx context.Context, ip string, cfg NetworkConfig, creds []Credential) error {
	cfg = NormalizeNetworkConfig(cfg)
	if err := ValidateNetworkConfig(cfg, BrandWhatsMiner); err != nil {
		return err
	}
	if cfg.Mode == IPModeDHCP {
		// net_config dhcp reboots the miner, so persist an optional hostname first.
		if cfg.Hostname != "" {
			if _, err := d.sendEncryptedWrite(ctx, ip, map[string]any{"cmd": "set_hostname", "hostname": cfg.Hostname}, creds); err != nil {
				return fmt.Errorf("神马设置主机名失败，尚未切换 DHCP: %w", err)
			}
		}
		if _, err := d.sendEncryptedWrite(ctx, ip, map[string]any{"cmd": "net_config", "param": "dhcp"}, creds); err != nil {
			return fmt.Errorf("神马切换 DHCP 失败: %w", err)
		}
		return nil
	}

	hostname := cfg.Hostname
	if hostname == "" {
		if infoResp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_miner_info"}); err == nil {
			if msg, ok := infoResp["Msg"].(map[string]any); ok {
				hostname = firstNonEmptyString(jsonStr(msg, "hostname"), jsonStr(msg, "conf_hostname"))
			}
		}
	}
	if hostname == "" {
		hostname = ip
	}
	payload := map[string]any{
		"cmd":  "net_config",
		"ip":   cfg.IP,
		"mask": cfg.Netmask,
		"gate": cfg.Gateway,
		"dns":  joinDNSServers(cfg.DNS),
		"host": hostname,
	}
	if _, err := d.sendEncryptedWrite(ctx, ip, payload, creds); err != nil {
		return fmt.Errorf("神马设置静态 IP 失败: %w", err)
	}
	return nil
}

func (d *WhatsMinerDriver) sendCmd(ctx context.Context, ip string, body map[string]any) (map[string]any, error) {
	reqBytes, _ := json.Marshal(body)
	raw, err := d.cg.SendRaw(ctx, ip, reqBytes)
	if err != nil {
		return nil, err
	}
	var resp map[string]any
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("解析神马 API 响应失败: %w", err)
	}
	return resp, nil
}

// extractWhatsMinerSummary supports both legacy {"SUMMARY":[{...}]} and API 2.2+ {"STATUS":"S","Msg":{...}}.
func extractWhatsMinerSummary(resp map[string]any) map[string]any {
	if sums := jsonMapSlice(resp, "SUMMARY"); len(sums) > 0 {
		return sums[0]
	}
	if msg, ok := resp["Msg"].(map[string]any); ok {
		return msg
	}
	return nil
}

// sendEncryptedWrite performs WhatsMiner API v2 get_token -> MD5-crypt -> AES-256-ECB write execution.
func (d *WhatsMinerDriver) sendEncryptedWrite(ctx context.Context, ip string, payload map[string]any, creds []Credential) (map[string]any, error) {
	tokResp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_token"})
	if err != nil {
		return nil, fmt.Errorf("神马获取写入 Token 失败: %w", err)
	}
	if code := int(jsonInt64(tokResp, "Code")); code == 45 {
		return nil, errors.New("神马矿机未开启 API 写权限，请先在 WhatsMinerTool 或矿机后台开启写权限")
	}
	msg, ok := tokResp["Msg"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("神马 get_token 返回异常: %s", jsonStr(tokResp, "Msg", "Description"))
	}
	tStr := jsonStr(msg, "time")
	salt := jsonStr(msg, "salt")
	newsalt := jsonStr(msg, "newsalt")
	if tStr == "" || salt == "" || newsalt == "" {
		return nil, errors.New("神马 get_token 缺少加密盐值")
	}

	cands := MatchCredentials(creds, BrandWhatsMiner, ip)
	var lastErr error
	for _, cred := range cands {
		aesKey, sign := deriveWhatsMinerToken(cred.Password, salt, newsalt, tStr)

		reqMap := make(map[string]any, len(payload)+1)
		for k, v := range payload {
			reqMap[k] = v
		}
		reqMap["token"] = sign
		plainJSON, _ := json.Marshal(reqMap)

		encB64, err := aesECBEncryptBase64(aesKey, plainJSON)
		if err != nil {
			lastErr = err
			continue
		}
		encReq := map[string]any{
			"enc":  1,
			"data": encB64,
		}
		resp, err := d.sendCmd(ctx, ip, encReq)
		if err != nil {
			lastErr = err
			continue
		}

		// Decrypt encrypted response if present.
		if encData := jsonStr(resp, "Msg"); encData != "" && jsonStr(resp, "STATUS") == "" {
			if decBytes, decErr := aesECBDecryptBase64(aesKey, encData); decErr == nil {
				var decMap map[string]any
				if json.Unmarshal(decBytes, &decMap) == nil {
					resp = decMap
				}
			}
		} else if dataField := jsonStr(resp, "data"); dataField != "" {
			if decBytes, decErr := aesECBDecryptBase64(aesKey, dataField); decErr == nil {
				var decMap map[string]any
				if json.Unmarshal(decBytes, &decMap) == nil {
					resp = decMap
				}
			}
		}

		status := strings.ToUpper(jsonStr(resp, "STATUS"))
		code := int(jsonInt64(resp, "Code"))
		if status == "S" || (status == "" && code == 131) {
			return resp, nil
		}
		desc := jsonStr(resp, "Msg", "Description")
		if code == 45 {
			return nil, errors.New("神马矿机未开启 API 写权限，请在矿机后台或 WhatsMinerTool 中开启")
		}
		if code == 23 || strings.Contains(strings.ToLower(desc), "token") || strings.Contains(strings.ToLower(desc), "password") {
			lastErr = fmt.Errorf("神马密码或 Token 校验失败 (%s)", desc)
			continue
		}
		return nil, fmt.Errorf("神马执行指令失败 (code=%d): %s", code, desc)
	}
	if lastErr == nil {
		lastErr = errors.New("神马加密写入认证失败，请检查管理密码")
	}
	return nil, lastErr
}

// deriveWhatsMinerToken computes the 32-byte AES-256 key and request token per WhatsMiner API v2 spec.
func deriveWhatsMinerToken(password, salt, newsalt, timeStr string) ([]byte, string) {
	pwdHash := md5CryptHashPart(password, salt)
	keySum := sha256.Sum256([]byte(pwdHash))
	sign := md5CryptHashPart(pwdHash+timeStr, newsalt)
	return keySum[:], sign
}

// aesECBEncryptBase64 encrypts plaintext with PKCS7 padding using AES-256-ECB (required by WhatsMiner API v2).
func aesECBEncryptBase64(key, plaintext []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	bs := block.BlockSize()
	pad := bs - (len(plaintext) % bs)
	padded := make([]byte, len(plaintext)+pad)
	copy(padded, plaintext)
	for i := len(plaintext); i < len(padded); i++ {
		padded[i] = byte(pad)
	}
	out := make([]byte, len(padded))
	for off := 0; off < len(padded); off += bs {
		block.Encrypt(out[off:off+bs], padded[off:off+bs])
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

func aesECBDecryptBase64(key []byte, b64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	bs := block.BlockSize()
	if len(raw) == 0 || len(raw)%bs != 0 {
		return nil, errors.New("无效密文长度")
	}
	out := make([]byte, len(raw))
	for off := 0; off < len(raw); off += bs {
		block.Decrypt(out[off:off+bs], raw[off:off+bs])
	}
	pad := int(out[len(out)-1])
	if pad <= 0 || pad > bs || pad > len(out) {
		return bytes.TrimRight(out, "\x00"), nil
	}
	for i := len(out) - pad; i < len(out); i++ {
		if int(out[i]) != pad {
			return bytes.TrimRight(out, "\x00"), nil
		}
	}
	return out[:len(out)-pad], nil
}

// md5CryptHashPart implements POSIX/glibc crypt(3) MD5 ($1$salt$hash) with zero external dependencies
// and returns the 22-character hash segment used by WhatsMiner API v2.
func md5CryptHashPart(password, salt string) string {
	const magic = "$1$"
	if len(salt) > 8 {
		salt = salt[:8]
	}

	// Alternate sum = MD5(password + salt + password)
	alt := md5.New()
	alt.Write([]byte(password))
	alt.Write([]byte(salt))
	alt.Write([]byte(password))
	altSum := alt.Sum(nil)

	ctx := md5.New()
	ctx.Write([]byte(password))
	ctx.Write([]byte(magic))
	ctx.Write([]byte(salt))

	for pl := len(password); pl > 0; pl -= 16 {
		if pl > 16 {
			ctx.Write(altSum[:16])
		} else {
			ctx.Write(altSum[:pl])
		}
	}
	for i := len(password); i > 0; i >>= 1 {
		if (i & 1) != 0 {
			ctx.Write([]byte{0})
		} else if len(password) > 0 {
			ctx.Write([]byte{password[0]})
		} else {
			ctx.Write([]byte{0})
		}
	}
	final := ctx.Sum(nil)

	for i := 0; i < 1000; i++ {
		c := md5.New()
		if (i & 1) != 0 {
			c.Write([]byte(password))
		} else {
			c.Write(final)
		}
		if i%3 != 0 {
			c.Write([]byte(salt))
		}
		if i%7 != 0 {
			c.Write([]byte(password))
		}
		if (i & 1) != 0 {
			c.Write(final)
		} else {
			c.Write([]byte(password))
		}
		final = c.Sum(nil)
	}

	const itoa64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	var out strings.Builder
	encode24 := func(b2, b1, b0 byte, n int) {
		v := (uint32(b2) << 16) | (uint32(b1) << 8) | uint32(b0)
		for i := 0; i < n; i++ {
			out.WriteByte(itoa64[v&0x3f])
			v >>= 6
		}
	}
	encode24(final[0], final[6], final[12], 4)
	encode24(final[1], final[7], final[13], 4)
	encode24(final[2], final[8], final[14], 4)
	encode24(final[3], final[9], final[15], 4)
	encode24(final[4], final[10], final[5], 4)
	encode24(0, 0, final[11], 2)
	return out.String()
}
