package client

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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
