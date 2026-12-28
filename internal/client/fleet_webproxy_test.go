package client

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"aerotunnel/internal/config"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
)

func TestFleetWebProxy_DigestAutoAuthAndSSRFGuard(t *testing.T) {
	const realm = "antMiner Configuration"
	const nonce = "nonce987654"
	const wantUser = "root"
	const wantPass = "custom-s21-pass"

	md5hex := func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])
	}

	// Mock Antminer HTTP Digest Web UI
	mockMiner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		ok := false
		if strings.HasPrefix(auth, "Digest ") {
			ha1 := md5hex(fmt.Sprintf("%s:%s:%s", wantUser, realm, wantPass))
			ha2 := md5hex(fmt.Sprintf("%s:%s", r.Method, r.URL.RequestURI()))
			// Verify response hash contains our expected credentials
			parts := strings.Split(auth[7:], ",")
			kv := map[string]string{}
			for _, p := range parts {
				if idx := strings.IndexByte(p, '='); idx > 0 {
					k := strings.TrimSpace(p[:idx])
					v := strings.Trim(strings.TrimSpace(p[idx+1:]), `"`)
					kv[k] = v
				}
			}
			exp := md5hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, kv["nc"], kv["cnonce"], kv["qop"], ha2))
			ok = kv["username"] == wantUser && kv["response"] == exp
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><link href="/css/app.css"></head><body><h1>Antminer S21 Dashboard</h1></body></html>`))
	}))
	defer mockMiner.Close()

	cfgPath := filepath.Join(t.TempDir(), "client-config.json")
	cfg, err := config.LoadOrCreateClientConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadOrCreateClientConfig: %v", err)
	}
	logger := proxy.NewLogBuffer(100)
	engine := NewEngine(cfg, logger)
	defer engine.Shutdown()

	fleetCfg := miner.FleetConfig{
		Enabled: true,
		Credentials: []miner.Credential{
			{Brand: miner.BrandAntminer, CIDR: "192.168.8.0/24", Username: wantUser, Password: wantPass},
		},
	}
	fm := miner.NewManager(filepath.Join(t.TempDir(), "fleet.json"), fleetCfg, logger)
	defer fm.Close()

	wc := NewWebConsole(cfg, engine, logger, "1.1.0")
	wc.SetFleetManager(fm)

	prevHook := webProxyUpstreamHook
	webProxyUpstreamHook = func(ip string) string {
		if ip == "192.168.8.51" {
			return mockMiner.URL
		}
		return ""
	}
	defer func() { webProxyUpstreamHook = prevHook }()

	// 1. Public IP must be blocked with 403 (SSRF protection).
	recBlock := httptest.NewRecorder()
	reqBlock := httptest.NewRequest(http.MethodGet, "/api/fleet/webproxy/8.8.8.8/", nil)
	wc.route(recBlock, reqBlock)
	if recBlock.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for public IP, got %d", recBlock.Code)
	}

	// 2. Private LAN miner IP should auto-authenticate Digest and rewrite root links.
	recOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodGet, "/api/fleet/webproxy/192.168.8.51/", nil)
	wc.route(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 via Digest auto-auth proxy, got %d body=%s", recOK.Code, recOK.Body.String())
	}
	body := recOK.Body.String()
	if !strings.Contains(body, "Antminer S21 Dashboard") {
		t.Fatalf("missing proxied miner content: %s", body)
	}
	if !strings.Contains(body, `href="/api/fleet/webproxy/192.168.8.51/css/app.css"`) {
		t.Fatalf("expected root-relative href rewritten, got: %s", body)
	}
}

func TestFleetWebProxy_ForcesChineseLanguageInjectsTranslationAndSniffsHTML(t *testing.T) {
	const ipStr = "192.168.8.53"
	var gotLang string
	var gotPath string
	mockMiner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLang = r.Header.Get("Accept-Language")
		gotPath = r.URL.Path
		// Some miner firmwares omit or mislabel Content-Type on HTML pages.
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte(`<html><head><title>Avalon Device</title></head><body><form action="/login.cgi"><input type="password" name="password"><button>Login</button></form><div>Overview</div></body></html>`))
	}))
	defer mockMiner.Close()

	prevHook := webProxyUpstreamHook
	webProxyUpstreamHook = func(ip string) string {
		if ip == ipStr {
			return mockMiner.URL
		}
		return ""
	}
	defer func() { webProxyUpstreamHook = prevHook }()

	wc := newFleetNetworkTestConsole(t, `{"miners":[{"ip":"192.168.8.53","brand":"avalon","model":"AvalonMiner 15xHY","status":"online","updated_at_ts":1700000000000}]}`)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/fleet/webproxy/"+ipStr+"/", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	wc.route(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/" {
		t.Fatalf("upstream path=%q, want /", gotPath)
	}
	if gotLang != "zh-CN,zh;q=0.9" {
		t.Fatalf("upstream Accept-Language=%q, want forced zh-CN", gotLang)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(strings.ToLower(ct), "text/html") {
		t.Fatalf("sniffed HTML response Content-Type=%q, want text/html", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-aero-zh="1"`,
		`__AERO_ZH_I18N__`,
		`'Overview': '概览'`,
		`'Avalon Device': '阿瓦隆矿机'`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("proxied HTML missing %q", want)
		}
	}
	if strings.Count(body, `data-aero-zh="1"`) != 1 {
		t.Fatalf("translation script injected %d times, want 1", strings.Count(body, `data-aero-zh="1"`))
	}
}

func TestIsHTMLResponse(t *testing.T) {
	cases := []struct {
		name string
		ct   string
		body string
		want bool
	}{
		{"html content type", "text/html; charset=utf-8", "<html></html>", true},
		{"xhtml content type", "application/xhtml+xml", "<html></html>", true},
		{"octet stream html body", "application/octet-stream", "<!DOCTYPE html><html><body>x</body></html>", true},
		{"missing content type html body", "", "\n<html><head></head></html>", true},
		{"json", "application/json", `{"html":"<html>"}`, false},
		{"javascript", "application/javascript", "var x='<html>';", false},
		{"plain text", "text/plain", "not html", false},
		{"octet stream binary", "application/octet-stream", "\x00\x01\x02<not html>", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isHTMLResponse(tc.ct, []byte(tc.body)); got != tc.want {
				t.Fatalf("isHTMLResponse(%q, %q)=%v, want %v", tc.ct, tc.body, got, tc.want)
			}
		})
	}
}

func TestFleetWebProxy_WhatsMinerRootPathsCookiesAndEscapedRequests(t *testing.T) {
	const ipStr = "192.168.8.52"
	const statusPath = "/cgi-bin/luci/admin/status/overview"
	const marker = "WhatsMiner LuCI status: mining"

	var mu sync.Mutex
	lastCookie := ""
	mockMiner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/luci/":
			http.SetCookie(w, &http.Cookie{Name: "sysauth_http", Value: "wm-session", Path: "/cgi-bin/luci/"})
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Referrer-Policy", "no-referrer")
			_, _ = w.Write([]byte(`<html><head><base href="/"><meta name="referrer" content="no-referrer"><script src="/luci-static/app.js"></script></head><body><a href="/cgi-bin/luci/admin/status/overview">Status</a></body></html>`))
		case statusPath:
			mu.Lock()
			lastCookie = r.Header.Get("Cookie")
			mu.Unlock()
			if r.Header.Get("Cookie") != "sysauth_http=wm-session" {
				http.Error(w, "missing upstream session", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"marker":"` + marker + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockMiner.Close()

	prevHook := webProxyUpstreamHook
	webProxyUpstreamHook = func(ip string) string {
		if ip == ipStr {
			return mockMiner.URL
		}
		return ""
	}
	defer func() { webProxyUpstreamHook = prevHook }()

	for _, basePath := range []string{"/", "/console"} {
		t.Run("base="+basePath, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "client-config.json")
			cfg, err := config.LoadOrCreateClientConfig(cfgPath)
			if err != nil {
				t.Fatalf("LoadOrCreateClientConfig: %v", err)
			}
			cfg.WebBasePath = basePath
			logger := proxy.NewLogBuffer(100)
			engine := NewEngine(cfg, logger)
			defer engine.Shutdown()
			fm := miner.NewManager(filepath.Join(t.TempDir(), "fleet.json"), miner.FleetConfig{Enabled: true}, logger)
			defer fm.Close()
			wc := NewWebConsole(cfg, engine, logger, "1.1.2")
			wc.SetFleetManager(fm)

			proxyRoot := "/api/fleet/webproxy/" + ipStr
			if basePath != "/" {
				proxyRoot = basePath + proxyRoot
			}
			pagePath := proxyRoot + "/cgi-bin/luci/"

			// 1. The LuCI entry page must keep all root/base URLs inside this miner's proxy.
			recPage := httptest.NewRecorder()
			reqPage := httptest.NewRequest(http.MethodGet, pagePath, nil)
			wc.route(recPage, reqPage)
			if recPage.Code != http.StatusOK {
				t.Fatalf("proxy page status=%d body=%s", recPage.Code, recPage.Body.String())
			}
			page := recPage.Body.String()
			for _, want := range []string{
				`<base href="` + proxyRoot + `/">`,
				`<script src="` + proxyRoot + `/luci-static/app.js">`,
				`<a href="` + proxyRoot + `/cgi-bin/luci/admin/status/overview">`,
			} {
				if !strings.Contains(page, want) {
					t.Fatalf("rewritten LuCI page missing %q: %s", want, page)
				}
			}
			if strings.Contains(page, "no-referrer") {
				t.Fatalf("upstream no-referrer policy must be removed: %s", page)
			}
			if got := recPage.Header().Get("Referrer-Policy"); got != "same-origin" {
				t.Fatalf("Referrer-Policy=%q, want same-origin", got)
			}

			// 2. Upstream session cookies are namespaced and scoped to the console origin
			// so escaped root requests can carry them without cross-miner collisions.
			cookieName := webProxyCookiePrefix(ipStr) + "sysauth_http"
			var gotCookie *http.Cookie
			for _, c := range recPage.Result().Cookies() {
				if c.Name == cookieName {
					gotCookie = c
					break
				}
			}
			if gotCookie == nil || gotCookie.Value != "wm-session" || gotCookie.Path != "/" || !gotCookie.HttpOnly {
				t.Fatalf("namespaced Set-Cookie missing/malformed: %v (headers=%v)", gotCookie, recPage.Header().Values("Set-Cookie"))
			}

			// 3. A root-relative LuCI request escaping the proxy prefix must be sent
			// back under the proxy (not answered by the client API as 未知接口).
			escapedReq := httptest.NewRequest(http.MethodGet, statusPath+"?tab=1", nil)
			escapedReq.Header.Set("Referer", "http://example.com"+pagePath)
			escapedReq.Header.Set("Cookie", cookieName+"=wm-session; aero_cli_session=console-secret; aero_wp_other=other-secret; legacy_session=old")
			recEscape := httptest.NewRecorder()
			wc.route(recEscape, escapedReq)
			if recEscape.Code != http.StatusTemporaryRedirect {
				t.Fatalf("escaped request status=%d body=%s, want 307", recEscape.Code, recEscape.Body.String())
			}
			wantLocation := proxyRoot + statusPath + "?tab=1"
			if got := recEscape.Header().Get("Location"); got != wantLocation {
				t.Fatalf("escaped redirect Location=%q, want %q", got, wantLocation)
			}
			if strings.Contains(recEscape.Body.String(), "未知接口") {
				t.Fatalf("escaped request incorrectly hit client API: %s", recEscape.Body.String())
			}

			// 4. Following the redirect must reach the miner with only its restored
			// session cookie; console/other-miner cookies must never leak upstream.
			followReq := httptest.NewRequest(http.MethodGet, wantLocation, nil)
			followReq.Header.Set("Cookie", escapedReq.Header.Get("Cookie"))
			recFollow := httptest.NewRecorder()
			wc.route(recFollow, followReq)
			if recFollow.Code != http.StatusOK || !strings.Contains(recFollow.Body.String(), marker) {
				t.Fatalf("follow-up status=%d cookie=%q body=%s", recFollow.Code, lastCookie, recFollow.Body.String())
			}
			mu.Lock()
			gotUpstreamCookie := lastCookie
			mu.Unlock()
			if gotUpstreamCookie != "sysauth_http=wm-session" {
				t.Fatalf("upstream Cookie=%q, want only restored miner session", gotUpstreamCookie)
			}

			// 5. Requests with no proxied-page context keep the console's normal 404.
			unknownPath := "/api/unknown-interface"
			if basePath != "/" {
				unknownPath = basePath + unknownPath
			}
			recPlain := httptest.NewRecorder()
			wc.route(recPlain, httptest.NewRequest(http.MethodGet, unknownPath, nil))
			if recPlain.Code != http.StatusNotFound || !strings.Contains(recPlain.Body.String(), "未知接口") {
				t.Fatalf("non-proxy request changed behavior: status=%d body=%s", recPlain.Code, recPlain.Body.String())
			}
		})
	}
}
