package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
)

func newReadonlyAPITestPanel(t *testing.T) (*PanelServer, http.Handler, string) {
	t.Helper()
	tmpDir := t.TempDir()
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Tunnel.Enabled = false
	secret := cfg.Web.JWTSecret
	user := cfg.Web.Username
	cfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "c.pem"), filepath.Join(tmpDir, "k.pem"), "127.0.0.1")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert)
	t.Cleanup(mgr.Shutdown)
	ts := NewTunnelServer(cfg, mgr, logger, cert)
	t.Cleanup(ts.Shutdown)
	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "test")
	return panel, panel.BuildHTTPServer().Handler, atcrypto.SignSession(secret, user, time.Hour)
}

func doAPIRequest(handler http.Handler, method, target, bearer string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestReadonlyAPIDisabledReturns404(t *testing.T) {
	_, handler, _ := newReadonlyAPITestPanel(t)
	rec := doAPIRequest(handler, http.MethodGet, "/api/v1/status", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled API should return 404, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestReadonlyAPIGenerateAuthAndRevoke(t *testing.T) {
	panel, handler, session := newReadonlyAPITestPanel(t)

	// Generate through the panel endpoint so storage, hashing and hint are covered.
	gen := doAPIRequest(handler, http.MethodPost, "/api/api-key", session, []byte(`{"action":"generate"}`))
	if gen.Code != http.StatusOK {
		t.Fatalf("generate failed: %d %s", gen.Code, gen.Body.String())
	}
	var genResp struct {
		OK   bool   `json:"ok"`
		Key  string `json:"key"`
		Hint string `json:"hint"`
	}
	if err := json.Unmarshal(gen.Body.Bytes(), &genResp); err != nil || !genResp.OK || genResp.Key == "" {
		t.Fatalf("bad generate response: %s", gen.Body.String())
	}
	if !strings.HasPrefix(genResp.Key, readonlyAPIKeyPrefix) {
		t.Fatalf("key prefix missing: %q", genResp.Key)
	}

	panel.cfg.RLock()
	storedHash := panel.cfg.Web.APIReadonlyHash
	storedHint := panel.cfg.Web.APIReadonlyHint
	enabled := panel.cfg.Web.APIReadonlyEnabled
	panel.cfg.RUnlock()
	if !enabled || storedHash == "" || storedHash == genResp.Key {
		t.Fatalf("key must be stored as a hash and enable the API: enabled=%v hash=%q", enabled, storedHash)
	}
	if storedHint != genResp.Hint || strings.Contains(storedHash, genResp.Key) {
		t.Fatalf("hint/hash mismatch: hint=%q storedHint=%q", genResp.Hint, storedHint)
	}

	// Valid key works.
	ok := doAPIRequest(handler, http.MethodGet, "/api/v1/status", genResp.Key, nil)
	if ok.Code != http.StatusOK {
		t.Fatalf("valid key rejected: %d %s", ok.Code, ok.Body.String())
	}
	var status map[string]any
	if err := json.Unmarshal(ok.Body.Bytes(), &status); err != nil {
		t.Fatalf("status not JSON: %v", err)
	}
	for _, key := range []string{"version", "hashrate", "shares", "fee", "tunnel"} {
		if _, exists := status[key]; !exists {
			t.Fatalf("status payload missing %q: %s", key, ok.Body.String())
		}
	}

	// Wrong key and write verbs are rejected.
	if rec := doAPIRequest(handler, http.MethodGet, "/api/v1/status", "atk_deadbeef", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong key should be 401, got %d", rec.Code)
	}
	if rec := doAPIRequest(handler, http.MethodPost, "/api/v1/status", genResp.Key, []byte(`{}`)); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST should be 405, got %d", rec.Code)
	}

	// Settings must never echo the stored hash.
	set := doAPIRequest(handler, http.MethodGet, "/api/settings", session, nil)
	if strings.Contains(set.Body.String(), storedHash) {
		t.Fatalf("settings leaked the API key hash: %s", set.Body.String())
	}

	// Revoke disables the API immediately.
	rev := doAPIRequest(handler, http.MethodPost, "/api/api-key", session, []byte(`{"action":"revoke"}`))
	if rev.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", rev.Code, rev.Body.String())
	}
	if rec := doAPIRequest(handler, http.MethodGet, "/api/v1/status", genResp.Key, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("revoked key should get 404, got %d", rec.Code)
	}
}

func TestReadonlyAPIIPAllowlist(t *testing.T) {
	panel, handler, session := newReadonlyAPITestPanel(t)
	gen := doAPIRequest(handler, http.MethodPost, "/api/api-key", session, []byte(`{"action":"generate"}`))
	var genResp struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(gen.Body.Bytes(), &genResp); err != nil || genResp.Key == "" {
		t.Fatalf("generate failed: %s", gen.Body.String())
	}

	// httptest uses RemoteAddr 192.0.2.1:1234.
	saveOther := doAPIRequest(handler, http.MethodPost, "/api/api-key", session,
		[]byte(`{"action":"save","enabled":true,"ips":"10.9.9.9"}`))
	if saveOther.Code != http.StatusOK {
		t.Fatalf("save allowlist failed: %d %s", saveOther.Code, saveOther.Body.String())
	}
	if rec := doAPIRequest(handler, http.MethodGet, "/api/v1/status", genResp.Key, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("non-allowlisted IP should be 403, got %d", rec.Code)
	}

	saveCIDR := doAPIRequest(handler, http.MethodPost, "/api/api-key", session,
		[]byte(`{"action":"save","enabled":true,"ips":"192.0.2.0/24"}`))
	if saveCIDR.Code != http.StatusOK {
		t.Fatalf("save CIDR failed: %d %s", saveCIDR.Code, saveCIDR.Body.String())
	}
	if rec := doAPIRequest(handler, http.MethodGet, "/api/v1/status", genResp.Key, nil); rec.Code != http.StatusOK {
		t.Fatalf("allowlisted CIDR should pass, got %d %s", rec.Code, rec.Body.String())
	}

	panel.cfg.RLock()
	ips := panel.cfg.Web.APIReadonlyIPs
	panel.cfg.RUnlock()
	if ips != "192.0.2.0/24" {
		t.Fatalf("allowlist not persisted: %q", ips)
	}
}

func TestPanelServesFaviconUnderBasePath(t *testing.T) {
	_, handler, _ := newReadonlyAPITestPanel(t)

	rec := doAPIRequest(handler, http.MethodGet, "/favicon.ico", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("favicon should be served, got %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/x-icon" {
		t.Fatalf("unexpected favicon content-type: %q", ct)
	}
	body := rec.Body.Bytes()
	if len(body) < 6 || body[0] != 0 || body[1] != 0 || body[2] != 1 || body[3] != 0 {
		t.Fatalf("favicon is not a valid .ico header: %v", body[:min(6, len(body))])
	}
	if n := int(body[4]) | int(body[5])<<8; n < 4 {
		t.Fatalf("favicon should carry multiple sizes, got %d images", n)
	}
}

func TestReadonlyAPIRulesMaskWallet(t *testing.T) {
	panel, handler, session := newReadonlyAPITestPanel(t)
	fullWallet := "bc1qexamplewalletaddress0000000000000"

	panel.cfg.Lock()
	panel.cfg.Rules = append(panel.cfg.Rules, config.ForwardRule{
		ID:              "rule-mask",
		Name:            "mask-test",
		Enabled:         true,
		ListenPort:      15999,
		Mode:            "attp_z",
		Currency:        "BTC",
		PrimaryUpstream: "stratum+tcp://btc-asia.f2pool.com:1314",
		FeeWallets:      []config.FeeWallet{{Percent: 1.0, Wallet: fullWallet}},
	})
	panel.cfg.Unlock()

	gen := doAPIRequest(handler, http.MethodPost, "/api/api-key", session, []byte(`{"action":"generate"}`))
	var genResp struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(gen.Body.Bytes(), &genResp)
	if genResp.Key == "" {
		t.Fatalf("generate failed: %s", gen.Body.String())
	}

	rec := doAPIRequest(handler, http.MethodGet, "/api/v1/rules", genResp.Key, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("rules failed: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, fullWallet) {
		t.Fatalf("rules leaked the full wallet: %s", body)
	}
	if !strings.Contains(body, "bc1q****0000") {
		t.Fatalf("masked wallet missing: %s", body)
	}
}
