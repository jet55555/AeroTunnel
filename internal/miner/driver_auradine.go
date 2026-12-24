package miner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// AuradineDriver provides read-only Auradine Teraflux support across the two
// stock interfaces: TCP 4028 GCMiner JSON (version/summary/devs/devdetails/
// pools) and HTTP 8080 with a Token header (ipreport/fan/psu/mode/temperature/
// led). Web telemetry is best-effort enrichment; core 4028 telemetry remains
// available if a firmware version restricts the web API. Writes stay disabled.
type AuradineDriver struct {
	cg      *CGMinerClient
	hc      *http.Client
	webPort int
}

func NewAuradineDriver(timeout time.Duration) *AuradineDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &AuradineDriver{
		cg:      NewCGMinerClient(timeout),
		hc:      &http.Client{Timeout: timeout},
		webPort: 8080,
	}
}

func (d *AuradineDriver) Brand() string { return BrandAuradine }

func (d *AuradineDriver) webURL(ip, path string) string {
	port := d.webPort
	if port <= 0 {
		port = 8080
	}
	return "http://" + net.JoinHostPort(ip, strconv.Itoa(port)) + "/" + strings.TrimPrefix(path, "/")
}

func auradineVersionMatched(resp map[string]any) bool {
	if jsonValueMentions(resp, "GCMINER", "FLUXOS") {
		return true
	}
	for _, v := range jsonMapSlice(resp, "VERSION") {
		for k := range v {
			if strings.Contains(strings.ToUpper(k), "GCMINER") {
				return true
			}
		}
	}
	return false
}

func (d *AuradineDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	ver, _, err := d.cg.Command(ctx, ip, "version", "")
	if err != nil || !auradineVersionMatched(ver) {
		return false, nil, nil
	}
	snap, err := d.fetchFromVersion(ctx, ip, ver, creds)
	if err != nil {
		return true, nil, err
	}
	return true, snap, nil
}

func (d *AuradineDriver) FetchStats(ctx context.Context, ip string, creds []Credential) (*MinerSnapshot, error) {
	ver, _, err := d.cg.Command(ctx, ip, "version", "")
	if err != nil {
		return nil, err
	}
	if !auradineVersionMatched(ver) {
		return nil, errBrandNotMatched
	}
	return d.fetchFromVersion(ctx, ip, ver, creds)
}

func auradineModel(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "Auradine Teraflux"
	}
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "auradine") || strings.Contains(lower, "teraflux") {
		return raw
	}
	return "Auradine Teraflux " + raw
}

func (d *AuradineDriver) fetchFromVersion(ctx context.Context, ip string, verResp map[string]any, creds []Credential) (*MinerSnapshot, error) {
	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandAuradine,
		Status:      StatusOnline,
		CanWrite:    false,
		UpdatedAtTs: time.Now().UnixMilli(),
	}
	if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
		snap.Firmware = jsonStr(vers[0], "GCMiner", "GC Miner")
	}

	sumResp, _, err := d.cg.Command(ctx, ip, "summary", "")
	if err != nil {
		return nil, fmt.Errorf("读取 Auradine Teraflux summary 失败: %w", err)
	}
	sums := jsonMapSlice(sumResp, "SUMMARY")
	if len(sums) == 0 {
		return nil, fmt.Errorf("Auradine Teraflux 响应缺少 SUMMARY")
	}
	applyAuradineSummary(snap, sums[0])

	modelRaw := ""
	if ddResp, _, err := d.cg.Command(ctx, ip, "devdetails", ""); err == nil {
		details := jsonMapSlice(ddResp, "DEVDETAILS")
		if len(details) == 0 {
			details = jsonMapSlice(ddResp, "DEVDEATILS")
		}
		if len(details) > 0 {
			modelRaw = jsonStr(details[0], "Model", "model")
		}
	}

	if devsResp, _, err := d.cg.Command(ctx, ip, "devs", ""); err == nil {
		applyAuradineDevs(snap, devsResp)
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

	webResults, webErr := d.fetchWeb(ctx, ip, creds)
	if len(webResults) > 0 {
		applyAuradineWeb(snap, webResults)
	}
	if modelRaw == "" {
		if info := webResults["ipreport"]; len(info) > 0 {
			if rows := jsonMapSlice(info, "IPReport"); len(rows) > 0 {
				modelRaw = jsonStr(rows[0], "model")
			}
		}
	}
	snap.Model = auradineModel(modelRaw)
	if webErr != nil && len(webResults) == 0 {
		snap.LastError = "Auradine Web 8080 遥测未读取：" + webErr.Error()
	}
	return snap, nil
}

func applyAuradineSummary(snap *MinerSnapshot, summary map[string]any) {
	rtGHS := 0.0
	if rt, ok := firstPresentJSONFloat(summary, "MHS 5s", "MHS 1m", "MHS 5m"); ok && rt >= 0 {
		rtGHS = rt / 1000.0
	}
	avgGHS := rtGHS
	if avg, ok := firstPresentJSONFloat(summary, "MHS av"); ok && avg >= 0 {
		avgGHS = avg / 1000.0
	} else if avg, ok := firstPresentJSONFloat(summary, "MHS 15m"); ok && avg >= 0 {
		avgGHS = avg / 1000.0
	}
	applyNormalizedHashrateExact(snap, rtGHS, avgGHS)
	snap.UptimeSec = jsonInt64(summary, "Elapsed")
	snap.Accepted = jsonInt64(summary, "Accepted")
	snap.Rejected = jsonInt64(summary, "Rejected")
}

func applyAuradineDevs(snap *MinerSnapshot, devsResp map[string]any) {
	devs := jsonMapSlice(devsResp, "DEVS")
	if len(devs) == 0 {
		return
	}
	snap.ChainsTotal = len(devs)
	alive := 0
	for _, dev := range devs {
		rateMHS := jsonFloat(dev, "MHS 5s")
		if strings.EqualFold(jsonStr(dev, "Status"), "Alive") || rateMHS > 0 {
			alive++
		}
		if t, ok := validTemperature(dev["Temperature"]); ok && t > snap.TempBoardMax {
			snap.TempBoardMax = t
		}
	}
	snap.ChainsAlive = alive
}

func parseAuradineUnitFloat(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.' || s[i] == '-' || s[i] == '+') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	return finiteJSONFloat(s[:i])
}

func (d *AuradineDriver) auth(ctx context.Context, ip string, c Credential) (string, error) {
	payload, _ := json.Marshal(map[string]string{
		"command":  "token",
		"user":     c.Username,
		"password": c.Password,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.webURL(ip, "token"), bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("Auradine Web 登录请求构造失败（凭据已省略）")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("Auradine Web 登录请求失败（连接或超时，凭据已省略）")
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if readErr != nil {
		return "", errors.New("读取 Auradine Web 登录响应失败")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Auradine Web 登录失败 (HTTP %d)", resp.StatusCode)
	}
	var obj map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(body), &obj); err != nil {
		return "", errors.New("Auradine Web 登录响应不是有效 JSON")
	}
	if rows := jsonMapSlice(obj, "Token"); len(rows) > 0 {
		if token := jsonStr(rows[0], "Token", "token"); token != "" {
			return token, nil
		}
	}
	return "", errors.New("Auradine Web 登录响应缺少 Token")
}

func (d *AuradineDriver) getWebJSON(ctx context.Context, ip, endpoint, token string) (map[string]any, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.webURL(ip, endpoint), nil)
	if err != nil {
		return nil, 0, fmt.Errorf("Auradine Web /%s 请求构造失败", endpoint)
	}
	req.Header.Set("Token", token)
	resp, err := d.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("读取 Auradine Web /%s 失败（连接或超时）", endpoint)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if readErr != nil {
		return nil, resp.StatusCode, fmt.Errorf("读取 Auradine Web /%s 响应失败", endpoint)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("读取 Auradine Web /%s 失败 (HTTP %d)", endpoint, resp.StatusCode)
	}
	var obj map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(body), &obj); err != nil {
		return nil, resp.StatusCode, fmt.Errorf("Auradine Web /%s 响应不是有效 JSON", endpoint)
	}
	return obj, resp.StatusCode, nil
}

func (d *AuradineDriver) fetchWeb(ctx context.Context, ip string, creds []Credential) (map[string]map[string]any, error) {
	candidates := MatchCredentials(creds, BrandAuradine, ip)
	var lastErr error
	for _, c := range candidates {
		token, err := d.auth(ctx, ip, c)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		results := make(map[string]map[string]any)
		for _, endpoint := range []string{"ipreport", "fan", "psu", "mode", "temperature", "led"} {
			obj, status, reqErr := d.getWebJSON(ctx, ip, endpoint, token)
			if reqErr != nil && status == http.StatusUnauthorized {
				if newToken, authErr := d.auth(ctx, ip, c); authErr == nil {
					token = newToken
					obj, status, reqErr = d.getWebJSON(ctx, ip, endpoint, token)
				}
			}
			if reqErr != nil {
				lastErr = reqErr
				if ctx.Err() != nil {
					break
				}
				continue
			}
			results[endpoint] = obj
		}
		if len(results) > 0 {
			return results, nil
		}
		// A token was issued, so credentials are accepted; individual endpoint
		// failures (for example an older firmware without /temperature) are not
		// fixed by trying other passwords.
		if lastErr == nil {
			lastErr = errors.New("Auradine Web 未返回可用遥测")
		}
		return nil, lastErr
	}
	if lastErr == nil {
		lastErr = errors.New("Auradine Web 无可用登录凭据")
	}
	return nil, lastErr
}

func applyAuradineWeb(snap *MinerSnapshot, results map[string]map[string]any) {
	if info, ok := results["ipreport"]; ok {
		if rows := jsonMapSlice(info, "IPReport"); len(rows) > 0 {
			row := rows[0]
			if mac := jsonStr(row, "mac"); mac != "" {
				snap.MAC = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(mac), "-", ":"))
			}
			if fw := jsonStr(row, "version"); fw != "" {
				snap.Firmware = fw
			}
		}
	}
	if fanResp, ok := results["fan"]; ok {
		for _, fan := range jsonMapSlice(fanResp, "Fan") {
			if rpm, valid := finiteJSONFloat(fan["Speed"]); valid && rpm >= 0 {
				snap.FanRPMs = append(snap.FanRPMs, int(rpm))
			}
		}
		if len(snap.FanRPMs) > 0 {
			snap.CoolingType = "air"
		}
	}
	if psuResp, ok := results["psu"]; ok {
		if rows := jsonMapSlice(psuResp, "PSU"); len(rows) > 0 {
			if watts, valid := parseAuradineUnitFloat(jsonStr(rows[0], "PowerIn")); valid && watts > 0 {
				snap.PowerWatts = int(watts)
			}
		}
	}
	if modeResp, ok := results["mode"]; ok {
		if rows := jsonMapSlice(modeResp, "Mode"); len(rows) > 0 {
			mode := rows[0]
			sleepOn := false
			if v, ok := iceRiverBoolValue(mode["Sleep"]); ok {
				sleepOn = v
			} else if s := strings.ToLower(strings.TrimSpace(jsonStr(mode, "Sleep"))); s == "on" || s == "true" || s == "1" {
				sleepOn = true
			}
			if sleepOn {
				snap.PowerMode = PowerSleep
			} else if name := strings.ToLower(strings.TrimSpace(jsonStr(mode, "Mode"))); name != "" {
				if strings.Contains(name, "eco") || strings.Contains(name, "low") || strings.Contains(name, "efficient") {
					snap.PowerMode = PowerLow
				} else {
					snap.PowerMode = PowerNormal
				}
			}
		}
	}
	if tempResp, ok := results["temperature"]; ok {
		chipSum, chipCount := 0.0, 0
		for _, item := range jsonMapSlice(tempResp, "Temperature") {
			chips, ok := item["ChipTemp"].([]any)
			if !ok || len(chips) == 0 {
				continue
			}
			for _, chip := range chips {
				cm, ok := chip.(map[string]any)
				if !ok {
					continue
				}
				if t, valid := validTemperature(cm["Temperature"]); valid {
					if t > snap.TempChipMax {
						snap.TempChipMax = t
					}
					chipSum += t
					chipCount++
				}
			}
			if boards, ok := item["BoardTemp"].([]any); ok {
				for _, board := range boards {
					bm, ok := board.(map[string]any)
					if !ok {
						continue
					}
					if t, valid := validTemperature(bm["Temperature"]); valid && t > snap.TempBoardMax {
						snap.TempBoardMax = t
					}
				}
			}
		}
		if chipCount > 0 {
			snap.TempChipAvg = chipSum / float64(chipCount)
		}
	}
	if ledResp, ok := results["led"]; ok {
		if rows := jsonMapSlice(ledResp, "LED"); len(rows) > 0 {
			snap.BlinkOn = int(jsonFloat(rows[0], "Code")) == 3
		}
	}
}

func (d *AuradineDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return readOnlyP1Error(BrandAuradine, "修改矿池")
}

func (d *AuradineDriver) Reboot(context.Context, string, []Credential) error {
	return readOnlyP1Error(BrandAuradine, "远程重启")
}

func (d *AuradineDriver) Blink(context.Context, string, bool, []Credential) error {
	return readOnlyP1Error(BrandAuradine, "定位点灯")
}

func (d *AuradineDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return readOnlyP1Error(BrandAuradine, "切换功耗模式")
}
