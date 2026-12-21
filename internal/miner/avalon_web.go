package miner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Newer Avalon K230 Web UIs protect their CGI API with a JavaScript-computed
// auth cookie. The page flow (verified against the public 15xHY/A1566HA
// 2025111202_773bb92 firmware) is:
//
//	GET  /get_auth.cgi?num=<random> -> getAuthCallback({ "auth":"<challenge>", ... });
//	 cookie auth = <challenge> + sha256(password).hex[:24]
//	POST /login.cgi              (username, passwd=auth)
//	GET  /updatenetwork.cgi      -> NetworkCallback({ip,mask,gateway,dns,dnsbak,protocal,...});
//
// protocal=0 means DHCP and protocal=1 means Static. The endpoint is absent or
// behaves differently on older firmware, so this readback is strictly
// best-effort: failure leaves snap.Network nil and never fails the 4028 poll.
var (
	reAvalonAuthCallback    = regexp.MustCompile(`(?s)getAuthCallback\s*\(\s*(\{.*?\})\s*\)`)
	reAvalonNetworkCallback = regexp.MustCompile(`(?s)NetworkCallback\s*\(\s*(\{.*?\})\s*\)`)
	reAvalonJSComma         = regexp.MustCompile(`,\s*([}\]])`)
)

type avalonAuthCallback struct {
	Auth string `json:"auth"`
	Code string `json:"code"`
}

type avalonNetworkCallback struct {
	IP       string `json:"ip"`
	Mask     string `json:"mask"`
	Gateway  string `json:"gateway"`
	DNS      string `json:"dns"`
	DNSBak   string `json:"dnsbak"`
	Protocal int    `json:"protocal"`
	APSSID   string `json:"apssid"`
}

func (d *AvalonDriver) avalonWebBase(ip string) string {
	if base := strings.TrimSpace(d.webBaseURL); base != "" {
		return strings.TrimRight(base, "/")
	}
	if d.webPort <= 0 {
		return ""
	}
	return "http://" + net.JoinHostPort(strings.TrimSpace(ip), strconv.Itoa(d.webPort))
}

// avalonWebReadCredential uses only the highest-priority non-empty credential.
// The K230 login page explicitly rejects an empty password; newer Avalon
// firmware also documents root/root as its factory default. Limiting readback
// to one login attempt per poll avoids turning status collection into password
// brute force. The empty root/empty default saved by the UI is skipped so the
// next matched factory default root/root is used.
func avalonWebReadCredential(matched []Credential) (Credential, bool) {
	for _, c := range matched {
		if strings.TrimSpace(c.Username) != "" && c.Password != "" {
			return c, true
		}
	}
	return Credential{}, false
}

// fetchNetworkViaWeb performs the same hash-challenge login as the K230 Web UI
// and reads the current network values from updatenetwork.cgi. Any failure is
// deliberately non-fatal for telemetry (returns nil).
func (d *AvalonDriver) fetchNetworkViaWeb(ctx context.Context, ip, model string, creds []Credential) *NetworkConfig {
	base := d.avalonWebBase(ip)
	if base == "" {
		return nil
	}
	cred, ok := avalonWebReadCredential(MatchCredentialsForMiner(creds, BrandAvalon, model, ip))
	if !ok {
		return nil
	}

	baseClient := d.webClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: 5 * time.Second}
	}
	client := *baseClient
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil
	}
	client.Jar = jar

	challenge, err := avalonWebAuthChallenge(ctx, &client, base)
	if err != nil {
		return nil
	}
	sum := sha256.Sum256([]byte(cred.Password))
	token := challenge + hex.EncodeToString(sum[:])[:24]
	baseURL, err := url.Parse(base + "/")
	if err != nil {
		return nil
	}
	jar.SetCookies(baseURL, []*http.Cookie{{Name: "auth", Value: token, Path: "/"}})
	if err := avalonWebLogin(ctx, &client, base, cred.Username, token); err != nil {
		return nil
	}
	payload, err := avalonWebReadNetwork(ctx, &client, base)
	if err != nil {
		return nil
	}
	return payload.networkConfig()
}

func avalonWebAuthChallenge(ctx context.Context, client *http.Client, base string) (string, error) {
	rawURL := base + "/get_auth.cgi?num=" + strconv.FormatInt(time.Now().UnixNano(), 10)
	body, err := avalonWebGet(ctx, client, rawURL)
	if err != nil {
		return "", err
	}
	match := reAvalonAuthCallback.FindSubmatch(body)
	if len(match) != 2 {
		return "", errors.New("阿瓦隆登录挑战响应格式无法识别")
	}
	var payload avalonAuthCallback
	if err := json.Unmarshal(normalizeAvalonCallbackJSON(match[1]), &payload); err != nil {
		return "", fmt.Errorf("解析阿瓦隆登录挑战失败: %w", err)
	}
	if strings.TrimSpace(payload.Auth) == "" {
		return "", errors.New("阿瓦隆登录挑战为空")
	}
	return payload.Auth, nil
}

func avalonWebLogin(ctx context.Context, client *http.Client, base, username, token string) error {
	form := url.Values{}
	form.Set("username", username)
	form.Set("passwd", token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/login.cgi", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "AeroTunnel-AvalonWebReadback/1.0")
	req.Header.Set("Origin", base)
	req.Header.Set("Referer", base+"/login.cgi")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("阿瓦隆网页登录请求失败: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("阿瓦隆网页登录返回 HTTP %d", resp.StatusCode)
	}
	return nil
}

func avalonWebReadNetwork(ctx context.Context, client *http.Client, base string) (avalonNetworkCallback, error) {
	var payload avalonNetworkCallback
	body, err := avalonWebGet(ctx, client, base+"/updatenetwork.cgi")
	if err != nil {
		return payload, err
	}
	match := reAvalonNetworkCallback.FindSubmatch(body)
	if len(match) != 2 {
		return payload, errors.New("阿瓦隆网络状态响应格式无法识别")
	}
	if err := json.Unmarshal(normalizeAvalonCallbackJSON(match[1]), &payload); err != nil {
		return payload, fmt.Errorf("解析阿瓦隆网络状态失败: %w", err)
	}
	return payload, nil
}

func avalonWebGet(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "AeroTunnel-AvalonWebReadback/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("阿瓦隆 Web 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("阿瓦隆 Web 返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("读取阿瓦隆 Web 响应失败: %w", err)
	}
	return body, nil
}

func normalizeAvalonCallbackJSON(raw []byte) []byte {
	return reAvalonJSComma.ReplaceAll(raw, []byte("$1"))
}

func avalonWebCanonicalIPv4(raw string, requireUsable bool) string {
	ip := net.ParseIP(strings.TrimSpace(raw)).To4()
	if ip == nil {
		return ""
	}
	if requireUsable && !usableUnicastIPv4(ip) {
		return ""
	}
	return ip.String()
}

func (p avalonNetworkCallback) networkConfig() *NetworkConfig {
	ip := avalonWebCanonicalIPv4(p.IP, true)
	if ip == "" {
		return nil
	}
	cfg := &NetworkConfig{
		IP:       ip,
		Netmask:  avalonWebCanonicalIPv4(p.Mask, false),
		Gateway:  avalonWebCanonicalIPv4(p.Gateway, true),
		Hostname: "",
	}
	switch p.Protocal {
	case 0:
		cfg.Mode = IPModeDHCP
	case 1:
		cfg.Mode = IPModeStatic
	}
	seen := make(map[string]bool, 2)
	for _, raw := range []string{p.DNS, p.DNSBak} {
		if dns := avalonWebCanonicalIPv4(raw, true); dns != "" && !seen[dns] {
			seen[dns] = true
			cfg.DNS = append(cfg.DNS, dns)
		}
	}
	return cfg
}
