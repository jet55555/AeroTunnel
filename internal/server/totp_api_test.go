package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
)

func newTestPanelFor2FA(t *testing.T) (*PanelServer, http.Handler, *config.ServerConfig, string, string) {
	t.Helper()
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "server.json")
	cfg, initPass, err := config.LoadOrCreateServerConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Tunnel.Enabled = false
	cfg.Unlock()
	if err := cfg.Save(); err != nil {
		t.Fatalf("save config: %v", err)
	}

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "c.pem"), filepath.Join(tmpDir, "k.pem"), "127.0.0.1")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert)
	t.Cleanup(mgr.Shutdown)
	ts := NewTunnelServer(cfg, mgr, logger, cert)
	t.Cleanup(ts.Shutdown)

	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "1.0.15-test")
	return panel, panel.BuildHTTPServer().Handler, cfg, initPass, cfgPath
}

func TestServer2FAFullLifecycle(t *testing.T) {
	panel, handler, cfg, pass, cfgPath := newTestPanelFor2FA(t)
	fakeNow := time.Unix(1700000105, 0).UTC() // Fixed midpoint inside a 30s TOTP window
	panel.nowFn = func() time.Time { return fakeNow }

	doJSON := func(method, target, bearer, remoteIP string, payload any) (*httptest.ResponseRecorder, map[string]any) {
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if remoteIP != "" {
			req.RemoteAddr = remoteIP
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var resp map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec, resp
	}

	// 1. Legacy login works without 2FA
	rec, resp := doJSON(http.MethodPost, "/api/login", "", "10.0.0.1:1234", map[string]any{
		"username": "admin",
		"password": pass,
	})
	if rec.Code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("legacy login failed: code=%d resp=%v", rec.Code, resp)
	}
	tok, _ := resp["token"].(string)

	// Settings initially report totp_enabled=false and never expose secret
	rec, resp = doJSON(http.MethodGet, "/api/settings", tok, "10.0.0.1:1234", nil)
	settings := resp["settings"].(map[string]any)
	if settings["totp_enabled"] != false {
		t.Fatalf("expected totp_enabled=false, got %v", settings["totp_enabled"])
	}
	if _, leaked := settings["totp_secret"]; leaked {
		t.Fatalf("settings must never expose totp_secret")
	}

	// 2. Setup 2FA: returns Base32 secret + otpauth URI + offline SVG QR
	rec, resp = doJSON(http.MethodPost, "/api/2fa/setup", tok, "10.0.0.1:1234", map[string]any{})
	if rec.Code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("setup failed: code=%d resp=%v", rec.Code, resp)
	}
	secret, _ := resp["secret"].(string)
	qrSVG, _ := resp["qr_svg"].(string)
	uri, _ := resp["otpauth_uri"].(string)
	if len(secret) != 32 || !strings.HasPrefix(qrSVG, "<svg ") || !strings.HasPrefix(uri, "otpauth://totp/") {
		t.Fatalf("invalid setup payload: secretLen=%d uri=%q svgPrefix=%q", len(secret), uri, qrSVG[:min(12, len(qrSVG))])
	}

	// 3. Enable with wrong password or wrong code must fail
	rec, _ = doJSON(http.MethodPost, "/api/2fa/enable", tok, "10.0.0.1:1234", map[string]any{
		"password": "wrong-password",
		"code":     "000000",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("enable with wrong password should return 400, got %d", rec.Code)
	}

	// Enable with valid password + valid TOTP from previous step (-1) so current step (0) can be used for login immediately.
	prevStep := atcrypto.TOTPCounterAt(fakeNow) - 1
	enableCode, err := atcrypto.TOTPCodeForCounter(secret, prevStep)
	if err != nil {
		t.Fatalf("TOTPCodeForCounter: %v", err)
	}
	rec, resp = doJSON(http.MethodPost, "/api/2fa/enable", tok, "10.0.0.1:1234", map[string]any{
		"password": pass,
		"code":     enableCode,
	})
	if rec.Code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("enable failed: code=%d resp=%v", rec.Code, resp)
	}
	rawCodes, ok := resp["recovery_codes"].([]any)
	if !ok || len(rawCodes) != 8 {
		t.Fatalf("expected 8 recovery codes, got %v", resp["recovery_codes"])
	}
	recCode0 := rawCodes[0].(string)
	recCode1 := rawCodes[1].(string)

	// Confirm persisted JSON stores hashes, NEVER plaintext recovery codes
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if strings.Contains(string(rawCfg), recCode0) {
		t.Fatalf("saved config must NOT contain plaintext recovery code")
	}
	if !strings.Contains(string(rawCfg), `"totp_enabled": true`) {
		t.Fatalf("saved config missing totp_enabled: true")
	}

	// Setup again while already enabled must be rejected
	rec, _ = doJSON(http.MethodPost, "/api/2fa/setup", tok, "10.0.0.1:1234", map[string]any{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("re-setup while enabled should return 400, got %d", rec.Code)
	}

	// 4. Login with wrong password must NOT leak require_2fa
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.2:1234", map[string]any{
		"username": "admin",
		"password": "bad-password",
	})
	if rec.Code != http.StatusUnauthorized || resp["require_2fa"] == true {
		t.Fatalf("wrong password must not leak require_2fa: code=%d resp=%v", rec.Code, resp)
	}

	// 5. Login with right password and no totp_code returns require_2fa=true (and does not lock IP)
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.3:1234", map[string]any{
		"username": "admin",
		"password": pass,
	})
	if rec.Code != http.StatusUnauthorized || resp["require_2fa"] != true {
		t.Fatalf("expected require_2fa=true, got code=%d resp=%v", rec.Code, resp)
	}

	// 6. Replaying the exact step used during enable must be rejected!
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.3:1234", map[string]any{
		"username":  "admin",
		"password":  pass,
		"totp_code": enableCode,
	})
	if rec.Code != http.StatusUnauthorized || resp["require_2fa"] != true {
		t.Fatalf("replaying enableCode must fail: code=%d resp=%v", rec.Code, resp)
	}

	// 7. Login with current step (curStep) succeeds
	curStep := atcrypto.TOTPCounterAt(fakeNow)
	loginCode, _ := atcrypto.TOTPCodeForCounter(secret, curStep)
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.3:1234", map[string]any{
		"username":  "admin",
		"password":  pass,
		"totp_code": loginCode,
	})
	if rec.Code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("login with valid TOTP failed: code=%d resp=%v", rec.Code, resp)
	}

	// 8. Replaying loginCode immediately must fail (anti-replay)
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.3:1234", map[string]any{
		"username":  "admin",
		"password":  pass,
		"totp_code": loginCode,
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed TOTP login must fail with 401, got %d", rec.Code)
	}

	// 9. Login with one-time recovery code succeeds once and decrements remaining to 7
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.3:1234", map[string]any{
		"username":  "admin",
		"password":  pass,
		"totp_code": strings.ToLower(recCode0),
	})
	if rec.Code != http.StatusOK || resp["ok"] != true || resp["used_recovery"] != true || resp["recovery_remaining"] != float64(7) {
		t.Fatalf("recovery code login failed: code=%d resp=%v", rec.Code, resp)
	}
	// Reusing consumed recovery code must fail
	rec, _ = doJSON(http.MethodPost, "/api/login", "", "10.0.0.3:1234", map[string]any{
		"username":  "admin",
		"password":  pass,
		"totp_code": recCode0,
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("reused recovery code must fail with 401, got %d", rec.Code)
	}

	// 10. Brute-force protection locks IP after 5 bad 2FA attempts
	for i := 0; i < 4; i++ {
		rec, _ = doJSON(http.MethodPost, "/api/login", "", "10.0.0.9:1234", map[string]any{
			"username":  "admin",
			"password":  pass,
			"totp_code": "111111",
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, rec.Code)
		}
	}
	rec, _ = doJSON(http.MethodPost, "/api/login", "", "10.0.0.9:1234", map[string]any{
		"username":  "admin",
		"password":  pass,
		"totp_code": "111111",
	})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("5th bad 2FA attempt expected 429 lockout, got %d", rec.Code)
	}

	// 11. Disable 2FA using remaining recovery code (recCode1)
	rec, resp = doJSON(http.MethodPost, "/api/2fa/disable", tok, "10.0.0.1:1234", map[string]any{
		"password": pass,
		"code":     recCode1,
	})
	if rec.Code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("disable 2FA failed: code=%d resp=%v", rec.Code, resp)
	}
	cfg.RLock()
	stillEnabled := cfg.Web.TOTPEnabled
	stillSecret := cfg.Web.TOTPSecret
	cfg.RUnlock()
	if stillEnabled || stillSecret != "" {
		t.Fatalf("2FA state not cleared after disable: enabled=%v secret=%q", stillEnabled, stillSecret)
	}

	// 12. Login without totp_code works again after disable
	rec, resp = doJSON(http.MethodPost, "/api/login", "", "10.0.0.4:1234", map[string]any{
		"username": "admin",
		"password": pass,
	})
	if rec.Code != http.StatusOK || resp["ok"] != true {
		t.Fatalf("login after disable failed: code=%d resp=%v", rec.Code, resp)
	}
}
