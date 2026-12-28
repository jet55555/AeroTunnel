package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"aerotunnel/internal/miner"
)

func TestFleetAutoLoginCandidates(t *testing.T) {
	const ip = "192.168.2.50"
	avalonDefault := miner.MatchCredentialsForMiner(nil, miner.BrandAvalon, "AvalonMiner 15xHY", ip)
	savedEmpty := miner.MatchCredentialsForMiner([]miner.Credential{{Brand: miner.BrandAvalon, Username: "root", Password: ""}}, miner.BrandAvalon, "AvalonMiner 1566HA-512", ip)
	customStrong := miner.MatchCredentialsForMiner([]miner.Credential{{Brand: miner.BrandAvalon, Username: "root", Password: "one-off-secret"}}, miner.BrandAvalon, "AvalonMiner 15xHY", ip)
	customRoot := miner.MatchCredentialsForMiner([]miner.Credential{{Brand: miner.BrandAvalon, Username: "root", Password: "root"}}, miner.BrandAvalon, "AvalonMiner 15xHY", ip)
	customAdmin := miner.MatchCredentialsForMiner([]miner.Credential{{Brand: miner.BrandAvalon, Username: "admin", Password: "admin"}}, miner.BrandAvalon, "AvalonMiner 15xHY", ip)
	savedEmptyThenWildcard := miner.MatchCredentialsForMiner([]miner.Credential{
		{Brand: miner.BrandAvalon, Username: "root", Password: ""},
		{Brand: "*", Username: "root", Password: "wildcard-secret"},
	}, miner.BrandAvalon, "AvalonMiner 15xHY", ip)
	savedEmptyThenWildcardAdmin := miner.MatchCredentialsForMiner([]miner.Credential{
		{Brand: miner.BrandAvalon, Username: "root", Password: ""},
		{Brand: "*", Username: "admin", Password: "admin"},
	}, miner.BrandAvalon, "AvalonMiner 15xHY", ip)
	whatsDefault := miner.MatchCredentialsForMiner(nil, miner.BrandWhatsMiner, "M60S", ip)

	tests := []struct {
		name    string
		brand   string
		matched []miner.Credential
		want    []string
	}{
		{"avalon_no_configured_uses_root_root_then_empty", miner.BrandAvalon, avalonDefault, []string{"root:root", "root:"}},
		{"avalon_saved_empty_rule_tries_root_root_first", miner.BrandAvalon, savedEmpty, []string{"root:root", "root:"}},
		{"avalon_custom_strong_password_only", miner.BrandAvalon, customStrong, []string{"root:one-off-secret"}},
		{"avalon_configured_root_root_falls_back_once", miner.BrandAvalon, customRoot, []string{"root:root", "root:"}},
		{"avalon_custom_admin_only", miner.BrandAvalon, customAdmin, []string{"admin:admin"}},
		// The UI persists its root/empty brand default even when the real
		// password comes from a lower-priority wildcard rule. Go Web readback
		// skips the empty password and logs in with the wildcard credential;
		// browser autofill must send that same credential first.
		{"avalon_saved_empty_then_wildcard_custom_matches_readback", miner.BrandAvalon, savedEmptyThenWildcard, []string{"root:wildcard-secret"}},
		{"avalon_saved_empty_then_wildcard_admin_matches_readback", miner.BrandAvalon, savedEmptyThenWildcardAdmin, []string{"admin:admin"}},
		{"whatsminer_single_highest_priority", miner.BrandWhatsMiner, whatsDefault, []string{"admin:admin"}},
		{"avalon_root_without_alternate", miner.BrandAvalon, []miner.Credential{{Brand: miner.BrandAvalon, Username: "root", Password: ""}}, []string{"root:"}},
		{"no_matched_credentials", miner.BrandAvalon, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotCreds := fleetAutoLoginCandidates(tc.brand, tc.matched)
			got := make([]string, 0, len(gotCreds))
			for _, c := range gotCreds {
				got = append(got, c.Username+":"+c.Password)
			}
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("candidates=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestRewriteMinerHTML_AvalonAutoLoginConfig(t *testing.T) {
	raw := []byte(`<html><head><title>AvalonMiner 1566HA-512</title></head><body><form action="/login.cgi"><input name="username" type="text"><input name="password" type="password"><button type="submit">登 录</button></form></body></html>`)
	creds := []miner.Credential{
		{Brand: miner.BrandAvalon, Username: "root", Password: "root"},
		{Brand: miner.BrandAvalon, Username: "root", Password: ""},
	}
	out := string(rewriteMinerHTML(raw, "192.168.2.50", "/api/fleet/webproxy/192.168.2.50", creds))
	if err := validateInjectedAutoLoginConfig(out, "192.168.2.50", []string{"root:root", "root:"}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, fleetAutoLoginConfigMarker) {
		t.Fatalf("config marker was not replaced: %s", out)
	}
	if strings.Contains(out, "P!==''") {
		t.Fatal("legacy empty-password guard must be removed")
	}
	prefix := webProxyCookiePrefix("192.168.2.50")
	for _, want := range []string{
		`var B="/api/fleet/webproxy/192.168.2.50",P="` + prefix + `"`,
		`Object.defineProperty(document,'cookie'`,
		`out.push('path='+B+'/')`,
		`data-aero-zh="1"`,
		`__AERO_ZH_I18N__`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("proxied HTML missing JS cookie namespace contract %q", want)
		}
	}
	if !strings.Contains(out, `href="/api/fleet/webproxy/192.168.2.50/login.cgi"`) && !strings.Contains(out, `action="/api/fleet/webproxy/192.168.2.50/login.cgi"`) {
		t.Fatalf("login form action was not kept inside proxy: %s", out)
	}
	if strings.Count(out, "aero_autologin_") != 1 {
		t.Fatalf("auto-login script must be injected exactly once: %s", out)
	}
	if strings.Index(out, "aero_autologin_") > strings.Index(out, "</body>") {
		t.Fatalf("auto-login script must be injected before closing body: %s", out)
	}
}

var reAutoLoginConfig = regexp.MustCompile(`var CFG = (\{[^\n]+\});`)

func validateInjectedAutoLoginConfig(html, ip string, wantCreds []string) error {
	m := reAutoLoginConfig.FindStringSubmatch(html)
	if len(m) != 2 {
		return &autoLoginConfigTestError{"missing injected auto-login config"}
	}
	var cfg fleetAutoLoginConfig
	if err := json.Unmarshal([]byte(m[1]), &cfg); err != nil {
		return &autoLoginConfigTestError{"invalid injected auto-login config: " + err.Error()}
	}
	if cfg.Key != "aero_autologin_"+ip {
		return &autoLoginConfigTestError{"auto-login key mismatch: " + cfg.Key}
	}
	if cfg.AuthURL != "/api/fleet/webproxy/"+ip+"/get_auth.cgi" || cfg.LoginURL != "/api/fleet/webproxy/"+ip+"/login.cgi" {
		return &autoLoginConfigTestError{"auto-login Avalon endpoint URLs mismatch: " + cfg.AuthURL + " / " + cfg.LoginURL}
	}
	if cfg.RetryMS != 3000 || cfg.MaxWaitMS != 30000 || cfg.CooldownMS != 300000 {
		return &autoLoginConfigTestError{"auto-login limits mismatch"}
	}
	got := make([]string, 0, len(cfg.Credentials))
	for _, c := range cfg.Credentials {
		got = append(got, c.Username+":"+c.Password)
	}
	if strings.Join(got, "|") != strings.Join(wantCreds, "|") {
		return &autoLoginConfigTestError{"injected credentials mismatch: got " + strings.Join(got, ",") + " want " + strings.Join(wantCreds, ",")}
	}
	return nil
}

type autoLoginConfigTestError struct{ msg string }

func (e *autoLoginConfigTestError) Error() string { return e.msg }

func TestFleetWebProxy_AvalonMockLoginPageInjection(t *testing.T) {
	const ipStr = "192.168.2.57"
	mockMiner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>AvalonMiner 15xHY</title></head><body><div id="app"><form><input id="username" type="text"><input id="password" type="password"><button type="button">登录</button></form></div></body></html>`))
	}))
	defer mockMiner.Close()

	wc := newFleetNetworkTestConsole(t, `{"miners":[{"ip":"192.168.2.57","brand":"avalon","model":"AvalonMiner 15xHY","status":"online","updated_at_ts":1700000000000}]}`)
	prevHook := webProxyUpstreamHook
	webProxyUpstreamHook = func(ip string) string {
		if ip == ipStr {
			return mockMiner.URL
		}
		return ""
	}
	defer func() { webProxyUpstreamHook = prevHook }()

	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/fleet/webproxy/"+ipStr+"/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("proxied login page Cache-Control=%q, want no-store", got)
	}
	body := rec.Body.String()
	if err := validateInjectedAutoLoginConfig(body, ipStr, []string{"root:root", "root:"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "AvalonMiner 15xHY") || !strings.Contains(body, `id="password"`) {
		t.Fatalf("mock login page content missing: %s", body)
	}
	if !strings.Contains(body, webProxyCookiePrefix(ipStr)) || !strings.Contains(body, `Object.defineProperty(document,'cookie'`) {
		t.Fatalf("mock login page missing per-miner JS cookie namespace patch: %s", body)
	}
}
