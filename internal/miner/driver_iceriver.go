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
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// IceRiverDriver provides read-only IceRiver (冰河) support through the stock
// HTTP userpanel API. It logs in with a per-miner cookie jar, then POSTs
// /user/userpanel?post=4 and parses the returned telemetry. The public default
// admin credential is tried only after configured credentials. No reboot,
// locate, pool or power command is issued; those Driver methods reject writes.
type IceRiverDriver struct {
	timeout time.Duration
	port    int
}

func NewIceRiverDriver(timeout time.Duration) *IceRiverDriver {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	return &IceRiverDriver{timeout: timeout, port: 80}
}

func (d *IceRiverDriver) Brand() string { return BrandIceRiver }

func (d *IceRiverDriver) baseURL(ip string) string {
	port := d.port
	if port <= 0 {
		port = 80
	}
	return "http://" + net.JoinHostPort(ip, strconv.Itoa(port))
}

func iceRiverHTTPClient(timeout time.Duration) (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: timeout, Jar: jar}, nil
}

func iceRiverJSONHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/json, text/javascript, */*; q=0.01")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
}

func (d *IceRiverDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	// Do not try default passwords against arbitrary port-80 web servers: the
	// IceRiver landing page must identify itself first.
	if !d.pageLooksLikeIceRiver(ctx, ip) {
		return false, nil, nil
	}
	_, data, err := d.fetchPanel(ctx, ip, creds)
	if err != nil || !looksLikeIceRiverData(data) {
		return false, nil, nil
	}
	return true, buildIceRiverSnapshot(ip, data), nil
}

func (d *IceRiverDriver) FetchStats(ctx context.Context, ip string, creds []Credential) (*MinerSnapshot, error) {
	_, data, err := d.fetchPanel(ctx, ip, creds)
	if err != nil {
		return nil, fmt.Errorf("读取 IceRiver 状态失败: %w", err)
	}
	if !looksLikeIceRiverData(data) {
		return nil, errors.New("IceRiver 用户面板响应缺少矿机状态字段")
	}
	return buildIceRiverSnapshot(ip, data), nil
}

func (d *IceRiverDriver) pageLooksLikeIceRiver(ctx context.Context, ip string) bool {
	client, err := iceRiverHTTPClient(d.timeout)
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL(ip)+"/", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "iceriver") ||
		strings.Contains(lower, "ice river") ||
		strings.Contains(lower, "/user/loginpost") ||
		strings.Contains(lower, "<title>用户界面</title>")
}

func (d *IceRiverDriver) login(ctx context.Context, client *http.Client, ip string, c Credential) error {
	q := url.Values{}
	q.Set("post", "6")
	q.Set("user", c.Username)
	q.Set("pwd", c.Password)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL(ip)+"/user/loginpost?"+q.Encode(), nil)
	if err != nil {
		// Do not wrap err: it can contain the credential-bearing URL.
		return errors.New("IceRiver 登录请求构造失败（凭据已省略）")
	}
	iceRiverJSONHeaders(req)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("IceRiver 登录请求失败（连接或超时，凭据已省略）")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return fmt.Errorf("IceRiver 登录失败 (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// fetchPanel tries configured credentials, then IceRiver factory defaults, in
// MatchCredentials order. Each credential gets a fresh cookie jar so a failed
// session from one password cannot leak into the next attempt.
func (d *IceRiverDriver) fetchPanel(ctx context.Context, ip string, creds []Credential) (map[string]any, map[string]any, error) {
	// Some stock firmware versions serve userpanel without a session (as
	// captured by public KS5L samples). Try that first so a login endpoint
	// that does not exist on such a model doesn't block telemetry.
	if anon, err := iceRiverHTTPClient(d.timeout); err == nil {
		if env, data, readErr := d.readPanel(ctx, anon, ip); readErr == nil {
			return env, data, nil
		}
	}
	candidates := MatchCredentials(creds, BrandIceRiver, ip)
	var lastErr error
	for _, c := range candidates {
		client, err := iceRiverHTTPClient(d.timeout)
		if err != nil {
			lastErr = err
			continue
		}
		if err := d.login(ctx, client, ip, c); err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		env, data, err := d.readPanel(ctx, client, ip)
		if err == nil {
			return env, data, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = errors.New("IceRiver 用户面板登录没有可用凭据")
	}
	return nil, nil, lastErr
}

func (d *IceRiverDriver) readPanel(ctx context.Context, client *http.Client, ip string) (map[string]any, map[string]any, error) {
	var lastErr error
	// Upstream pyasic sends post=4 in the query. Real firmware captures also
	// show the classic form-encoded body, so try query first and fall back to
	// form post if the first shape is rejected.
	for _, style := range []string{"query", "form"} {
		endpoint := d.baseURL(ip) + "/user/userpanel?post=4"
		var body io.Reader
		if style == "form" {
			endpoint = d.baseURL(ip) + "/user/userpanel"
			body = strings.NewReader(url.Values{"post": {"4"}}.Encode())
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
		if err != nil {
			lastErr = errors.New("IceRiver 用户面板请求构造失败")
			continue
		}
		iceRiverJSONHeaders(req)
		if style == "form" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
		}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, errors.New("IceRiver 用户面板读取失败（连接或超时）")
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("读取 IceRiver 响应失败: %w", readErr)
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, nil, fmt.Errorf("IceRiver 登录认证失败 (HTTP %d)", resp.StatusCode)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("IceRiver 用户面板读取失败 (HTTP %d)", resp.StatusCode)
			continue
		}
		var env map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(raw), &env); err != nil {
			lastErr = errors.New("IceRiver 用户面板响应不是有效 JSON")
			continue
		}
		if err := iceRiverEnvelopeError(env); err != nil {
			lastErr = err
			continue
		}
		data, ok := extractIceRiverData(env)
		if !ok {
			lastErr = errors.New("IceRiver 用户面板响应缺少 data")
			continue
		}
		return env, data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("IceRiver 用户面板读取失败")
	}
	return nil, nil, lastErr
}

func iceRiverEnvelopeError(env map[string]any) error {
	v, ok := env["error"]
	if !ok {
		return nil
	}
	if f, valid := finiteJSONFloat(v); valid {
		if f == 0 {
			return nil
		}
		msg := firstNonEmptyString(jsonStr(env, "message", "msg"))
		if msg != "" {
			return fmt.Errorf("IceRiver 用户面板返回错误码 %.0f: %s", f, msg)
		}
		return fmt.Errorf("IceRiver 用户面板返回错误码 %.0f", f)
	}
	if b, ok := v.(bool); ok {
		if b {
			return errors.New("IceRiver 用户面板返回错误")
		}
		return nil
	}
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s != "" && s != "0" && !strings.EqualFold(s, "ok") {
			return fmt.Errorf("IceRiver 用户面板返回错误: %s", s)
		}
	}
	return nil
}

func extractIceRiverData(env map[string]any) (map[string]any, bool) {
	if outer, ok := env["userpanel"].(map[string]any); ok {
		if data, ok := outer["data"].(map[string]any); ok {
			return data, true
		}
		if _, ok := outer["rtpow"]; ok {
			return outer, true
		}
	}
	if data, ok := env["data"].(map[string]any); ok {
		if outer, ok := data["userpanel"].(map[string]any); ok {
			if inner, ok := outer["data"].(map[string]any); ok {
				return inner, true
			}
		}
		if looksLikeIceRiverData(data) {
			return data, true
		}
	}
	if looksLikeIceRiverData(env) {
		return env, true
	}
	return nil, false
}

func looksLikeIceRiverData(data map[string]any) bool {
	if len(data) == 0 {
		return false
	}
	_, hasRT := data["rtpow"]
	soft := jsonStr(data, "softver1")
	if !hasRT && soft == "" {
		return false
	}
	for _, k := range []string{"boards", "pools", "runtime", "fans", "powstate", "softver1"} {
		if _, ok := data[k]; ok {
			return true
		}
	}
	return false
}

func parseIceRiverHashrate(raw, fallbackUnit string) (float64, bool) {
	s := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(raw)), " ", "")
	if s == "" {
		return 0, false
	}
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.' || s[i] == '+' || s[i] == '-') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	f, valid := finiteJSONFloat(s[:i])
	if !valid || f < 0 {
		return 0, false
	}
	unit := s[i:]
	if unit == "" {
		unit = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(fallbackUnit), " ", ""))
	}
	if unit == "" {
		return 0, false
	}
	unit = strings.TrimSuffix(unit, "/S")
	if unit == "H" {
		return f / 1e9, true
	}
	if strings.HasSuffix(unit, "H") {
		unit = strings.TrimSuffix(unit, "H")
	}
	switch unit {
	case "K":
		return f / 1e6, true
	case "M":
		return f / 1000.0, true
	case "G":
		return f, true
	case "T":
		return f * 1000.0, true
	case "P":
		return f * 1e6, true
	default:
		return 0, false
	}
}

func parseIceRiverRuntime(raw string) int64 {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) == 0 || len(parts) > 4 {
		return 0
	}
	nums := make([]int64, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || n < 0 {
			return 0
		}
		nums[i] = n
	}
	switch len(nums) {
	case 4:
		return nums[0]*86400 + nums[1]*3600 + nums[2]*60 + nums[3]
	case 3:
		return nums[0]*3600 + nums[1]*60 + nums[2]
	case 2:
		return nums[0]*60 + nums[1]
	default:
		return nums[0]
	}
}

func iceRiverBoolValue(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case float64:
		return t != 0, true
	case int:
		return t != 0, true
	case int64:
		return t != 0, true
	case string:
		s := strings.TrimSpace(t)
		if b, err := strconv.ParseBool(s); err == nil {
			return b, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f != 0, true
		}
	}
	return false, false
}

func iceRiverDNSList(v any) []string {
	var raw []string
	switch t := v.(type) {
	case string:
		raw = strings.FieldsFunc(t, func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '|'
		})
	case []any:
		for _, item := range t {
			if s := strings.TrimSpace(fmt.Sprint(item)); s != "" {
				raw = append(raw, s)
			}
		}
	}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func iceRiverModel(data map[string]any) string {
	model := ""
	soft := jsonStr(data, "softver1")
	if parts := strings.Split(soft, "_"); len(parts) >= 2 {
		last := parts[len(parts)-1]
		if strings.EqualFold(last, "miner") {
			model = parts[len(parts)-2]
		} else {
			model = strings.ReplaceAll(last, "miner", "")
		}
	}
	model = strings.TrimSpace(model)
	if model == "" {
		m := jsonStr(data, "model")
		if m != "" && !strings.EqualFold(m, "none") && !strings.EqualFold(m, "unknown") {
			model = m
		}
	}
	if model == "" {
		return "IceRiver"
	}
	model = strings.ToUpper(model)
	if strings.Contains(strings.ToLower(model), "iceriver") {
		return model
	}
	return "IceRiver " + model
}

func iceRiverNetwork(data map[string]any) *NetworkConfig {
	ip := jsonStr(data, "ip")
	netmask := jsonStr(data, "netmask")
	gateway := jsonStr(data, "gateway")
	hostname := jsonStr(data, "host")
	dns := iceRiverDNSList(data["dns"])
	mode := ""
	if b, ok := iceRiverBoolValue(data["dhcp"]); ok {
		if b {
			mode = IPModeDHCP
		} else {
			mode = IPModeStatic
		}
	}
	if mode == "" && ip == "" && netmask == "" && gateway == "" && hostname == "" && len(dns) == 0 {
		return nil
	}
	cfg := NormalizeNetworkConfig(NetworkConfig{
		Mode: mode, IP: ip, Netmask: netmask, Gateway: gateway, Hostname: hostname, DNS: dns,
	})
	return &cfg
}

func buildIceRiverSnapshot(ip string, data map[string]any) *MinerSnapshot {
	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandIceRiver,
		Status:      StatusOnline,
		CanWrite:    false,
		UpdatedAtTs: time.Now().UnixMilli(),
		PowerMode:   "", // userpanel does not expose a verified power-mode mapping
	}
	snap.Model = iceRiverModel(data)
	snap.Firmware = firstNonEmptyString(jsonStr(data, "softver1", "firmware", "version"))
	if snap.Firmware == "" {
		snap.Firmware = firstNonEmptyString(jsonStr(data, "firmver1"), jsonStr(data, "firmver2"))
	}
	if mac := jsonStr(data, "mac"); mac != "" && !strings.Contains(mac, "*") {
		snap.MAC = strings.ToUpper(strings.ReplaceAll(mac, "-", ":"))
	}
	if b, ok := iceRiverBoolValue(data["locate"]); ok {
		snap.BlinkOn = b
	}
	snap.UptimeSec = parseIceRiverRuntime(jsonStr(data, "runtime"))
	rt, rtOK := parseIceRiverHashrate(jsonStr(data, "rtpow"), jsonStr(data, "unit"))
	avg, avgOK := parseIceRiverHashrate(jsonStr(data, "avgpow"), jsonStr(data, "unit"))
	if !avgOK {
		avg = rt
	}
	if rtOK || avgOK {
		applyNormalizedHashrateExact(snap, rt, avg)
	}

	if rawFans, ok := data["fans"].([]any); ok {
		for _, item := range rawFans {
			if f, valid := finiteJSONFloat(item); valid && f >= 0 {
				snap.FanRPMs = append(snap.FanRPMs, int(f))
			}
		}
	}
	if len(snap.FanRPMs) > 0 {
		snap.CoolingType = "air"
	}

	if boards, ok := data["boards"].([]any); ok && len(boards) > 0 {
		snap.ChainsTotal = len(boards)
		alive := 0
		for _, item := range boards {
			board, ok := item.(map[string]any)
			if !ok {
				continue
			}
			stateOK := false
			if state, exists := board["state"]; exists {
				stateOK, _ = iceRiverBoolValue(state)
			} else if rate, valid := parseIceRiverHashrate(jsonStr(board, "rtpow"), jsonStr(data, "unit")); valid {
				stateOK = rate > 0
			}
			if stateOK {
				alive++
			}
			if t, valid := validTemperature(board["outtmp"]); valid && t > snap.TempChipMax {
				snap.TempChipMax = t
			}
			if t, valid := validTemperature(board["intmp"]); valid && t > snap.TempBoardMax {
				snap.TempBoardMax = t
			}
		}
		snap.ChainsAlive = alive
	}

	var accepted, rejected int64
	if _, poolsReported := data["pools"]; poolsReported {
		markPoolsKnown(snap)
	}
	if pools, ok := data["pools"].([]any); ok {
		for _, item := range pools {
			pool, ok := item.(map[string]any)
			if !ok {
				continue
			}
			addr := jsonStr(pool, "addr", "url")
			if addr == "" {
				continue
			}
			acc := jsonInt64(pool, "accepted")
			rej := jsonInt64(pool, "rejected")
			accepted += acc
			rejected += rej
			status := "Dead"
			if state, valid := iceRiverBoolValue(pool["state"]); valid {
				if n, numeric := finiteJSONFloat(pool["state"]); !numeric || n == 1 {
					if state {
						status = "Alive"
					}
				}
			}
			snap.Pools = append(snap.Pools, PoolEntry{
				URL:      addr,
				User:     jsonStr(pool, "user"),
				Status:   status,
				Accepted: acc,
				Rejected: rej,
			})
		}
	}
	if accepted+rejected > 0 {
		snap.Accepted = accepted
		snap.Rejected = rejected
		snap.RejectRate = float64(rejected) * 100.0 / float64(accepted+rejected)
	} else if f, valid := finiteJSONFloat(data["reject"]); valid && f >= 0 {
		snap.RejectRate = f
	}

	if w := int(jsonInt64(data, "power", "watts", "power_watts", "power_consumption")); w > 0 {
		snap.PowerWatts = w
	}
	snap.Network = iceRiverNetwork(data)

	var issues []string
	for _, item := range []struct {
		key   string
		label string
	}{
		{"online", "离线"}, {"powstate", "未在挖矿"}, {"netstate", "网络异常"}, {"fanstate", "风扇异常"},
	} {
		if state, exists := data[item.key]; exists {
			if value, valid := iceRiverBoolValue(state); valid && !value {
				issues = append(issues, item.label)
			}
		}
	}
	if len(issues) > 0 {
		snap.LastError = "IceRiver 报告：" + strings.Join(issues, "、")
	}
	applyIceRiverStatusSignals(snap, data)
	return snap
}

func (d *IceRiverDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return readOnlyP0Error(BrandIceRiver, "修改矿池")
}

func (d *IceRiverDriver) Reboot(context.Context, string, []Credential) error {
	return readOnlyP0Error(BrandIceRiver, "远程重启")
}

func (d *IceRiverDriver) Blink(context.Context, string, bool, []Credential) error {
	return readOnlyP0Error(BrandIceRiver, "定位点灯")
}

func (d *IceRiverDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return readOnlyP0Error(BrandIceRiver, "切换功耗模式")
}
