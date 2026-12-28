package client

import (
	"bytes"
	"crypto/tls"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/miner"
)

// webProxyUpstreamHook allows unit tests to redirect proxy traffic for a private IP to an httptest.Server.
var webProxyUpstreamHook func(ip string) string

var (
	reRootAttr     = regexp.MustCompile(`(?i)\b(href|src|action)\s*=\s*(["'])(/[^"']*)`)
	reHeadOpen     = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	reBodyEnd      = regexp.MustCompile(`(?i)</body>`)
	reMetaReferrer = regexp.MustCompile(`(?is)<meta\b[^>]*\bname\s*=\s*["']?referrer\b[^>]*>`)
)

//go:embed fleet_autologin.js
var fleetAutoLoginScript string

//go:embed fleet_zh.js
var fleetZhScript string

const fleetAutoLoginConfigMarker = "/*__AERO_AUTOLOGIN_CONFIG__*/null"

type fleetAutoLoginCredential struct {
	Username string `json:"u"`
	Password string `json:"p"`
}

type fleetAutoLoginConfig struct {
	Key         string                     `json:"key"`
	AuthURL     string                     `json:"auth_url,omitempty"`
	LoginURL    string                     `json:"login_url,omitempty"`
	Credentials []fleetAutoLoginCredential `json:"creds"`
	RetryMS     int                        `json:"retry_ms"`
	MaxWaitMS   int                        `json:"max_wait_ms"`
	CooldownMS  int                        `json:"cooldown_ms"`
}

func (wc *WebConsole) handleFleetWebProxy(w http.ResponseWriter, r *http.Request, relPath string) {
	// relPath starts with "/api/fleet/webproxy/"
	rest := strings.TrimPrefix(relPath, "/api/fleet/webproxy/")
	if rest == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少矿机 IP"})
		return
	}

	var ipStr, subPath string
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		ipStr = strings.TrimSpace(rest[:idx])
		subPath = rest[idx:]
	} else {
		ipStr = strings.TrimSpace(rest)
		// Redirect bare /api/fleet/webproxy/<ip> to trailing slash so relative assets resolve cleanly.
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}

	// SSRF protection: only allow private LAN IPv4 addresses or known fleet inventory miners.
	parsedIP := net.ParseIP(ipStr).To4()
	if parsedIP == nil {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "仅允许代理合法 IPv4 局域网矿机"})
		return
	}
	snap, known := wc.fleet.GetMiner(ipStr)
	if !parsedIP.IsPrivate() && !known {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "出于安全限制，禁止代理非局域网公网地址"})
		return
	}

	// Compute external proxy base path (respecting custom WebBasePath).
	wc.cfg.RLock()
	basePath := config.NormalizeBasePath(wc.cfg.WebBasePath)
	wc.cfg.RUnlock()
	proxyBase := "/api/fleet/webproxy/" + ipStr
	if basePath != "/" {
		proxyBase = basePath + proxyBase
	}

	reqURI := subPath
	if r.URL.RawQuery != "" {
		reqURI += "?" + r.URL.RawQuery
	}

	var reqBody []byte
	if r.Body != nil {
		reqBody, _ = io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
	}

	fcfg := wc.fleet.Config()
	creds := miner.MatchCredentialsForMiner(fcfg.Credentials, snap.Brand, snap.Model, ipStr)

	httpCli := &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // LAN miners use self-signed HTTPS
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	targetOrigin := "http://" + ipStr
	if webProxyUpstreamHook != nil {
		if ov := webProxyUpstreamHook(ipStr); ov != "" {
			targetOrigin = strings.TrimRight(ov, "/")
		}
	}

	doUpstream := func(origin, authHeader string) (*http.Response, []byte, error) {
		var rdr io.Reader
		if len(reqBody) > 0 {
			rdr = bytes.NewReader(reqBody)
		}
		upReq, err := http.NewRequestWithContext(r.Context(), r.Method, origin+reqURI, rdr)
		if err != nil {
			return nil, nil, err
		}
		for _, h := range []string{"Accept", "Content-Type", "X-Requested-With", "Cookie"} {
			if v := r.Header.Get(h); v != "" {
				// Do not leak AeroTunnel's own admin session cookie to LAN miners.
				if h == "Cookie" {
					v = proxyUpstreamCookieHeader(v, ipStr)
					if v == "" {
						continue
					}
				}
				upReq.Header.Set(h, v)
			}
		}
		// The proxied miner admin must default to Chinese for every brand: ask
		// upstream for Chinese first (LuCI / brand UIs with language negotiation)
		// and keep the DOM translation layer as the fallback for English-only firmware.
		upReq.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		upReq.Header.Set("User-Agent", "AeroTunnel-FleetProxy/1.1")
		if authHeader != "" {
			upReq.Header.Set("Authorization", authHeader)
		}
		resp, err := httpCli.Do(upReq)
		if err != nil {
			return nil, nil, err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		return resp, body, nil
	}

	resp, body, err := doUpstream(targetOrigin, "")
	if err != nil && strings.HasPrefix(targetOrigin, "http://") && webProxyUpstreamHook == nil {
		// Auto-fallback to HTTPS (common on newer WhatsMiner Web UI).
		targetOrigin = "https://" + ipStr
		resp, body, err = doUpstream(targetOrigin, "")
	}
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body style="font-family:sans-serif;padding:32px;background:#1b1f26;color:#f2f4f8"><h3>无法连接矿机 Web 后台 (%s)</h3><p style="color:#b8c1ce">%s</p><p><a href="http://%s/" style="color:#7cb0df">尝试原始直连 http://%s/</a></p></body></html>`,
			htmlEscape(ipStr), htmlEscape(err.Error()), htmlEscape(ipStr), htmlEscape(ipStr))
		return
	}

	// Follow HTTP->HTTPS upgrade transparently on the same miner IP.
	if webProxyUpstreamHook == nil && (resp.StatusCode == http.StatusMovedPermanently || resp.StatusCode == http.StatusFound || resp.StatusCode == http.StatusTemporaryRedirect) {
		if loc := resp.Header.Get("Location"); strings.HasPrefix(strings.ToLower(loc), "https://"+ipStr) {
			if u, perr := url.Parse(loc); perr == nil {
				targetOrigin = "https://" + u.Host
				reqURI = u.RequestURI()
				if r2, b2, e2 := doUpstream(targetOrigin, ""); e2 == nil {
					resp, body = r2, b2
				}
			}
		}
	}

	// Auto-authenticate HTTP Digest / Basic challenges using matched model/brand credentials.
	if resp.StatusCode == http.StatusUnauthorized {
		if wwwAuth := resp.Header.Get("WWW-Authenticate"); wwwAuth != "" {
			for _, cred := range creds {
				authHdr := miner.BuildAuthHeader(r.Method, reqURI, cred.Username, cred.Password, wwwAuth)
				if authHdr == "" {
					continue
				}
				r2, b2, e2 := doUpstream(targetOrigin, authHdr)
				if e2 == nil && r2.StatusCode != http.StatusUnauthorized {
					resp, body = r2, b2
					break
				}
			}
		}
	}

	// Copy safe response headers & rewrite Location / Set-Cookie for seamless proxy navigation.
	for k, vals := range resp.Header {
		lk := strings.ToLower(k)
		switch lk {
		case "content-length", "transfer-encoding", "connection", "content-encoding",
			"content-security-policy", "x-frame-options", "strict-transport-security", "referrer-policy", "cache-control":
			continue
		case "location":
			for _, v := range vals {
				w.Header().Add("Location", rewriteProxyLocation(v, ipStr, proxyBase))
			}
		case "set-cookie":
			for _, v := range vals {
				w.Header().Add("Set-Cookie", rewriteProxyCookieForMiner(v, ipStr))
			}
		default:
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
	}
	// The proxied miner is an SPA/LuCI page whose root-relative requests may escape
	// the proxy prefix. Keep same-origin Referer on those requests so route() can
	// send them back through this miner's proxy instead of hitting the client API.
	w.Header().Set("Referrer-Policy", "same-origin")
	// Proxied pages carry an injected auto-login script/auth hooks whose behavior
	// changes with each client update. Never let Edge/Chrome reuse an older
	// proxied login page or CGI response from disk cache after an upgrade.
	w.Header().Set("Cache-Control", "no-store")

	// Allow embedded page scripts and rewrite root-relative paths + inject Chinese UI
	// translation and form auto-login. Some miner firmwares omit or mislabel
	// Content-Type on HTML responses, so sniff the body as a fallback before
	// deciding whether to inject.
	if len(body) > 0 && isHTMLResponse(resp.Header.Get("Content-Type"), body) {
		if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		autoCreds := fleetAutoLoginCandidates(snap.Brand, creds)
		body = rewriteMinerHTML(body, ipStr, proxyBase, autoCreds)
	}

	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func stripAeroCookies(cookieHeader string) string {
	parts := strings.Split(cookieHeader, ";")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" || strings.HasPrefix(t, "aero_cli_session=") || strings.HasPrefix(t, "aero_session=") {
			continue
		}
		kept = append(kept, t)
	}
	return strings.Join(kept, "; ")
}

// webProxyCookiePrefix namespaces upstream cookies per miner. All proxied miner
// cookies must use Path=/ so they also travel with root-relative requests that
// temporarily escape the proxy prefix.
func webProxyCookiePrefix(ipStr string) string {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return "aero_wp_unknown_"
	}
	return "aero_wp_" + hex.EncodeToString(ip) + "_"
}

func rewriteProxyCookieForMiner(raw, ipStr string) string {
	parts := strings.Split(raw, ";")
	if len(parts) == 0 {
		return raw
	}
	first := strings.TrimSpace(parts[0])
	eq := strings.IndexByte(first, '=')
	if eq <= 0 {
		return raw
	}
	out := make([]string, 0, len(parts)+2)
	out = append(out, webProxyCookiePrefix(ipStr)+first)
	for _, p := range parts[1:] {
		t := strings.TrimSpace(p)
		lt := strings.ToLower(t)
		if lt == "" || lt == "secure" || lt == "httponly" || strings.HasPrefix(lt, "domain=") ||
			strings.HasPrefix(lt, "path=") || strings.HasPrefix(lt, "samesite=") {
			continue
		}
		out = append(out, t)
	}
	out = append(out, "Path=/", "HttpOnly")
	return strings.Join(out, "; ")
}

// proxyUpstreamCookieHeader restores only the target miner's namespaced cookies
// and never forwards the AeroTunnel console session or another miner's cookies.
func proxyUpstreamCookieHeader(cookieHeader, ipStr string) string {
	prefix := webProxyCookiePrefix(ipStr)
	parts := strings.Split(cookieHeader, ";")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		eq := strings.IndexByte(t, '=')
		if eq <= 0 {
			continue
		}
		name := t[:eq]
		if strings.HasPrefix(name, prefix) {
			kept = append(kept, strings.TrimPrefix(name, prefix)+t[eq:])
		}
	}
	return strings.Join(kept, "; ")
}

// webProxyTargetFromReferer returns the miner IP when the request originates
// from a page served by the per-miner web proxy under the current client origin.
func webProxyTargetFromReferer(r *http.Request, basePath string) string {
	ref := strings.TrimSpace(r.Header.Get("Referer"))
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		return ""
	}
	p := u.Path
	if basePath != "/" {
		if !strings.HasPrefix(p, basePath+"/") {
			return ""
		}
		p = strings.TrimPrefix(p, basePath)
	}
	const prefix = "/api/fleet/webproxy/"
	if !strings.HasPrefix(p, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(p, prefix)
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		rest = rest[:idx]
	}
	ip := net.ParseIP(strings.TrimSpace(rest)).To4()
	if ip == nil {
		return ""
	}
	return ip.String()
}

// redirectEscapedWebProxy catches root-relative navigation/resources emitted by
// miner pages (notably WhatsMiner LuCI) that leave the /api/fleet/webproxy/<ip>/
// prefix. A temporary redirect puts the browser back under the proxy without
// changing the method/body, preventing accidental hits on the client console API
// (which previously answered {"error":"未知接口","ok":false}).
func (wc *WebConsole) redirectEscapedWebProxy(w http.ResponseWriter, r *http.Request, rawPath, basePath string) bool {
	if wc.fleet == nil {
		return false
	}
	// Root-relative URLs emitted by a miner page usually bypass a custom console
	// base path too. Normalize only for the prefix check; the escaped path itself
	// must be preserved verbatim when re-attaching it to the miner proxy.
	path := rawPath
	if basePath != "/" {
		if path == basePath {
			path = "/"
		} else if strings.HasPrefix(path, basePath+"/") {
			path = strings.TrimPrefix(path, basePath)
		}
	}
	if strings.HasPrefix(path, "/api/fleet/webproxy/") {
		return false
	}
	ip := webProxyTargetFromReferer(r, basePath)
	if ip == "" {
		return false
	}
	targetPath := "/api/fleet/webproxy/" + ip + path
	if basePath != "/" {
		targetPath = basePath + targetPath
	}
	target := (&url.URL{Path: targetPath, RawQuery: r.URL.RawQuery}).RequestURI()
	w.Header().Set("Referrer-Policy", "same-origin")
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	return true
}

func rewriteProxyLocation(loc, ipStr, proxyBase string) string {
	loc = strings.TrimSpace(loc)
	if loc == "" {
		return loc
	}
	if strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
		if strings.HasPrefix(loc, proxyBase+"/") {
			return loc
		}
		return proxyBase + loc
	}
	if u, err := url.Parse(loc); err == nil && (u.Hostname() == ipStr) {
		return proxyBase + u.RequestURI()
	}
	return loc
}

func rewriteProxyCookie(raw, proxyBase string) string {
	parts := strings.Split(raw, ";")
	out := make([]string, 0, len(parts))
	for i, p := range parts {
		t := strings.TrimSpace(p)
		if i == 0 {
			out = append(out, t)
			continue
		}
		lt := strings.ToLower(t)
		if lt == "secure" || strings.HasPrefix(lt, "domain=") || strings.HasPrefix(lt, "path=") || strings.HasPrefix(lt, "samesite=") {
			continue
		}
		out = append(out, t)
	}
	out = append(out, "Path="+proxyBase)
	return strings.Join(out, "; ")
}

// fleetAutoLoginCandidates chooses credentials injected into a login page.
// Normal brands use only the highest-priority matched credential. For Avalon
// the primary must be the same credential the Go Web readback uses: the first
// matched rule with a non-empty password. This matters when the UI saved its
// default root/empty Avalon rule and a lower-priority wildcard/custom rule
// holds the actual password (the K230 login page rejects empty passwords).
// Only when that primary is the factory root/root pair do we add root/empty as
// the single documented legacy fallback; arbitrary custom passwords never
// become a guess list.
func fleetAutoLoginCandidates(brand string, matched []miner.Credential) []miner.Credential {
	if len(matched) == 0 {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(brand), miner.BrandAvalon) {
		return []miner.Credential{matched[0]}
	}
	primaryIndex := -1
	for i, c := range matched {
		if strings.TrimSpace(c.Username) != "" && c.Password != "" {
			primaryIndex = i
			break
		}
	}
	if primaryIndex < 0 {
		return []miner.Credential{matched[0]}
	}
	primary := matched[primaryIndex]
	if strings.TrimSpace(primary.Username) != "root" || primary.Password != "root" {
		return []miner.Credential{primary}
	}
	for i, c := range matched {
		if i != primaryIndex && strings.TrimSpace(c.Username) == "root" && c.Password == "" {
			alt := primary
			alt.Password = ""
			return []miner.Credential{primary, alt}
		}
	}
	return []miner.Credential{primary}
}

func isHTMLResponse(contentType string, body []byte) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml") {
		return true
	}
	if strings.Contains(ct, "javascript") || strings.Contains(ct, "json") || strings.Contains(ct, "css") ||
		strings.Contains(ct, "image/") || strings.Contains(ct, "font/") || strings.Contains(ct, "audio/") ||
		strings.Contains(ct, "video/") {
		return false
	}
	limit := len(body)
	if limit > 2048 {
		limit = 2048
	}
	sample := strings.ToLower(string(body[:limit]))
	return strings.Contains(sample, "<!doctype html") || strings.Contains(sample, "<html") ||
		strings.Contains(sample, "<head") || strings.Contains(sample, "<body") || strings.Contains(sample, "<form")
}

func rewriteMinerHTML(raw []byte, ipStr, proxyBase string, creds []miner.Credential) []byte {
	html := string(raw)
	// Rewrite root-relative static links, including <base href="/"> so relative
	// LuCI/SPA URLs resolve inside the per-miner proxy.
	html = reRootAttr.ReplaceAllStringFunc(html, func(match string) string {
		m := reRootAttr.FindStringSubmatch(match)
		if len(m) != 4 || strings.HasPrefix(m[3], "//") || m[3] == proxyBase || strings.HasPrefix(m[3], proxyBase+"/") {
			return match
		}
		return m[1] + "=" + m[2] + proxyBase + m[3]
	})
	// Upstream pages must not suppress the same-origin Referer used to recover
	// escaped root-relative requests.
	html = reMetaReferrer.ReplaceAllString(html, "")

	// Inject lightweight fetch/XHR root-path rewriter so miner SPA/AJAX (/cgi-bin/...) stays inside proxy.
	// Also namespace document.cookie writes per miner: newer Avalon firmware
	// computes an auth cookie in page JavaScript and POSTs it immediately; the
	// upstream cookie filter must still isolate it from other miners/console.
	baseJSON, _ := json.Marshal(proxyBase)
	cookiePrefixJSON, _ := json.Marshal(webProxyCookiePrefix(ipStr))
	patchScript := fmt.Sprintf(`<meta name="referrer" content="same-origin"><script>(function(){var B=%s,P=%s;function rw(u){if(typeof u==='string'&&u.charAt(0)==='/'&&u.charAt(1)!=='/'&&u.indexOf(B+'/')!==0)return B+u;return u;}if(window.fetch){var f=window.fetch;window.fetch=function(i,o){if(typeof i==='string')i=rw(i);return f.call(this,i,o);};}if(window.XMLHttpRequest){var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){arguments[1]=rw(u);return xo.apply(this,arguments);};}var desc=null;try{for(var o=document;o&&!desc;o=Object.getPrototypeOf(o)){var d=Object.getOwnPropertyDescriptor(o,'cookie');if(d&&d.get&&d.set)desc=d;}}catch(e){}if(desc){var ng=desc.get,ns=desc.set;try{Object.defineProperty(document,'cookie',{configurable:true,get:function(){var raw=ng.call(this)||'';if(!raw)return raw;return raw.split('; ').map(function(p){return p.indexOf(P)===0?p.slice(P.length):p;}).join('; ');},set:function(v){v=String(v);var parts=v.split(';');var eq=parts[0].indexOf('=');if(eq<=0){ns.call(this,v);return;}var n=parts[0].slice(0,eq).trim();var out=[(n.indexOf(P)===0?n:P+n)+parts[0].slice(eq)];for(var i=1;i<parts.length;i++){var a=parts[i].trim();if(!a)continue;var l=a.toLowerCase();if(l.indexOf('path=')===0||l.indexOf('domain=')===0||l==='secure')continue;out.push(a);}out.push('path='+B+'/');ns.call(this,out.join('; '));}});}catch(e){}}})();</script>`, string(baseJSON), string(cookiePrefixJSON))

	zhScript := `<script data-aero-zh="1">` + fleetZhScript + `</script>`
	if loc := reHeadOpen.FindStringIndex(html); loc != nil {
		html = html[:loc[1]] + patchScript + zhScript + html[loc[1]:]
	} else {
		html = patchScript + zhScript + html
	}

	// Inject the finite auto-login helper for form-based miner login pages
	// (WhatsMiner / Avalon). It waits for dynamic forms and tries at most the
	// explicitly supplied candidates; per-IP attempt state prevents reload loops.
	if len(creds) > 0 {
		autoCfg := fleetAutoLoginConfig{
			Key:        "aero_autologin_" + ipStr,
			AuthURL:    proxyBase + "/get_auth.cgi",
			LoginURL:   proxyBase + "/login.cgi",
			RetryMS:    3000,
			MaxWaitMS:  30000,
			CooldownMS: 300000,
		}
		for _, c := range creds {
			autoCfg.Credentials = append(autoCfg.Credentials, fleetAutoLoginCredential{Username: c.Username, Password: c.Password})
		}
		cfgJSON, _ := json.Marshal(autoCfg)
		autoScript := "<script>" + strings.Replace(fleetAutoLoginScript, fleetAutoLoginConfigMarker, string(cfgJSON), 1) + "</script>"
		if loc := reBodyEnd.FindStringIndex(html); loc != nil {
			html = html[:loc[0]] + autoScript + html[loc[0]:]
		} else {
			html += autoScript
		}
	}

	return []byte(html)
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(s)
}
