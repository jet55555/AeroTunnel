package client

import (
	"bytes"
	"crypto/tls"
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
	reRootAttr = regexp.MustCompile(`(?i)\b(href|src|action)=(["'])/([^/"'])`)
	reHeadOpen = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	reBodyEnd  = regexp.MustCompile(`(?i)</body>`)
)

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
		for _, h := range []string{"Accept", "Accept-Language", "Content-Type", "X-Requested-With", "Cookie"} {
			if v := r.Header.Get(h); v != "" {
				// Do not leak AeroTunnel's own admin session cookie to LAN miners.
				if h == "Cookie" {
					v = stripAeroCookies(v)
					if v == "" {
						continue
					}
				}
				upReq.Header.Set(h, v)
			}
		}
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
			"content-security-policy", "x-frame-options", "strict-transport-security":
			continue
		case "location":
			for _, v := range vals {
				w.Header().Add("Location", rewriteProxyLocation(v, ipStr, proxyBase))
			}
		case "set-cookie":
			for _, v := range vals {
				w.Header().Add("Set-Cookie", rewriteProxyCookie(v, proxyBase))
			}
		default:
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
	}

	// Allow embedded page scripts and rewrite root-relative paths + inject one-shot form autofill.
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") && len(body) > 0 {
		var autoCred *miner.Credential
		if len(creds) > 0 {
			c := creds[0]
			autoCred = &c
		}
		body = rewriteMinerHTML(body, ipStr, proxyBase, autoCred)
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

func rewriteMinerHTML(raw []byte, ipStr, proxyBase string, cred *miner.Credential) []byte {
	html := string(raw)
	// Rewrite root-relative static links: href="/foo" -> href="<proxyBase>/foo"
	html = reRootAttr.ReplaceAllString(html, `$1=$2`+proxyBase+`/$3`)

	// Inject lightweight fetch/XHR root-path rewriter so miner SPA/AJAX (/cgi-bin/...) stays inside proxy.
	baseJSON, _ := json.Marshal(proxyBase)
	patchScript := fmt.Sprintf(`<script>(function(){var B=%s;function rw(u){if(typeof u==='string'&&u.charAt(0)==='/'&&u.charAt(1)!=='/'&&u.indexOf(B+'/')!==0)return B+u;return u;}if(window.fetch){var f=window.fetch;window.fetch=function(i,o){if(typeof i==='string')i=rw(i);return f.call(this,i,o);};}if(window.XMLHttpRequest){var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){arguments[1]=rw(u);return xo.apply(this,arguments);};}})();</script>`, string(baseJSON))

	if loc := reHeadOpen.FindStringIndex(html); loc != nil {
		html = html[:loc[1]] + patchScript + html[loc[1]:]
	} else {
		html = patchScript + html
	}

	// Inject one-shot form autofill helper for form-based miner login pages (WhatsMiner / Avalon).
	// Runs at most once per tab+IP via sessionStorage to avoid infinite submit loops if password changed.
	if cred != nil {
		uJSON, _ := json.Marshal(cred.Username)
		pJSON, _ := json.Marshal(cred.Password)
		kJSON, _ := json.Marshal("aero_autologin_" + ipStr)
		autoScript := fmt.Sprintf(`<script>(function(){var K=%s,U=%s,P=%s;function tryFill(){var pw=document.querySelector('input[type="password"]');if(!pw)return;if(sessionStorage.getItem(K)==='1')return;var form=pw.form||pw.closest('form')||document;var usr=form.querySelector('input[type="text"],input[name*="user" i],input[name*="name" i],input[id*="user" i]');if(usr&&!usr.value){usr.value=U;usr.dispatchEvent(new Event('input',{bubbles:true}));}if(!pw.value){pw.value=P;pw.dispatchEvent(new Event('input',{bubbles:true}));}sessionStorage.setItem(K,'1');var btn=form.querySelector('button[type="submit"],input[type="submit"],button');if(btn&&P!==''){setTimeout(function(){btn.click();},150);}}if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',function(){setTimeout(tryFill,250);});}else{setTimeout(tryFill,250);}})();</script>`,
			string(kJSON), string(uJSON), string(pJSON))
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
