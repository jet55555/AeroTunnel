package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/license"
	"aerotunnel/internal/proxy"
)

func licenseTestManager(t *testing.T, now time.Time) (*license.Manager, ed25519.PrivateKey, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	lm, err := license.NewManagerWithOptions(t.TempDir(), pub, license.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return lm, priv, pub
}

func licenseTestCode(t *testing.T, priv ed25519.PrivateKey, installID string, now time.Time, features []string, expiresAt int64) string {
	t.Helper()
	claims := license.Claims{
		V: 2, LicenseID: "lic_test_" + strings.Join(features, "_"), Customer: "测试矿场",
		InstallID: installID, Features: features, IssuedAt: now.Add(-time.Hour).Unix(),
		ExpiresAt: expiresAt,
	}
	code, err := license.Sign(claims, priv)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func newLicenseTestPanel(t *testing.T, lm *license.Manager) (*PanelServer, *FleetControlHub, *GPUControlHub, string) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "server.json")
	cfg, _, err := config.LoadOrCreateServerConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Web.TOTPEnabled = false
	secret := cfg.Web.JWTSecret
	user := cfg.Web.Username
	cfg.Unlock()
	fleetHub, _ := newFleetTestHub(t)
	gpuHub, _ := newGPUHubForTest(t)
	if lm != nil {
		fleetHub.SetLicenseManager(lm)
		gpuHub.SetLicenseManager(lm)
	}
	p := &PanelServer{
		cfg: cfg, fleetControl: fleetHub, gpuControl: gpuHub,
		logger: proxy.NewLogBuffer(20), loginLimiter: atcrypto.NewLoginLimiter(5, 10*time.Minute, 15*time.Minute),
	}
	if lm != nil {
		p.SetLicenseManager(lm)
	}
	return p, fleetHub, gpuHub, atcrypto.SignSession(secret, user, time.Hour)
}

func licensePanelRequest(p *PanelServer, token, method, target string, body any) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, target, bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	p.route(rec, req)
	return rec
}

func TestLicenseAPIGatingForFleetAndGPUFeatures(t *testing.T) {
	now := time.Unix(1800000000, 0)
	lm, priv, _ := licenseTestManager(t, now)
	p, fleetHub, gpuHub, token := newLicenseTestPanel(t, lm)
	installID := lm.InstallID()

	// Status is admin-session protected and reports unlicensed state.
	req := httptest.NewRequest(http.MethodGet, "/api/license/status", nil)
	rec := httptest.NewRecorder()
	p.route(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated license status=%d", rec.Code)
	}
	rec = licensePanelRequest(p, token, http.MethodGet, "/api/license/status", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"unlicensed"`) || !strings.Contains(rec.Body.String(), installID) {
		t.Fatalf("license status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodGet, "/assets/server_license.js", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("server_license.js asset status=%d", rec.Code)
	}
	rec = licensePanelRequest(p, token, http.MethodGet, "/assets/server_gpu_presets.js", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/javascript; charset=utf-8" || !strings.Contains(rec.Body.String(), "AeroGPUPresets") {
		t.Fatalf("server_gpu_presets.js asset status=%d content-type=%q bytes=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
	rec = licensePanelRequest(p, token, http.MethodGet, "/assets/license_payment_qr.png", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || !bytes.HasPrefix(rec.Body.Bytes(), []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("license_payment_qr.png asset status=%d content-type=%q bytes=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// Unlicensed: read-only fleet/GPU APIs stay available; write APIs return license_required.
	for _, target := range []string{
		"/api/fleet-control/overview", "/api/fleet-control/agents", "/api/fleet-control/operations", "/api/fleet-control/settings",
		"/api/gpu-control/overview", "/api/gpu-control/gateways", "/api/gpu-control/settings",
	} {
		rec = licensePanelRequest(p, token, http.MethodGet, target, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("unlicensed read %s status=%d body=%s", target, rec.Code, rec.Body.String())
		}
	}
	for _, tc := range []struct {
		target string
		body   any
		code   string
	}{
		{"/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "站点A"}, "license_required"},
		{"/api/fleet-control/operations/preflight", map[string]any{"agent_id": "fca_0123456789abcdef01234567", "action": "refresh", "targets": []string{"192.0.2.1"}}, "license_required"},
		{"/api/fleet-control/operations", map[string]any{"agent_id": "fca_0123456789abcdef01234567", "action": "refresh", "targets": []string{"192.0.2.1"}}, "license_required"},
		{"/api/fleet-control/settings", map[string]any{"maintenance_window_enabled": true}, "license_required"},
		{"/api/gpu-control/gateways/enroll-token", map[string]any{}, "license_required"},
		{"/api/gpu-control/operations/preflight", map[string]any{"agent_id": "ggw_0123456789abcdef01234567", "action": "refresh"}, "license_required"},
		{"/api/gpu-control/operations", map[string]any{"agent_id": "ggw_0123456789abcdef01234567", "action": "refresh"}, "license_required"},
		{"/api/gpu-control/settings", map[string]any{"enabled": true}, "license_required"},
	} {
		rec = licensePanelRequest(p, token, http.MethodPost, tc.target, tc.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"error_code":"`+tc.code+`"`) {
			t.Fatalf("unlicensed POST %s status=%d body=%s", tc.target, rec.Code, rec.Body.String())
		}
	}

	// Control streams also reject with signed license_required before any enrollment.
	reqID, _ := fleetcontrol.NewRequestID()
	frep := fleetHubOne(t, fleetHub, fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeEnroll, RequestID: reqID,
	})
	if frep.OK || frep.ErrorCode != "license_required" {
		t.Fatalf("unlicensed fleet stream reply=%+v", frep)
	}
	gc := openGPUStream(t, gpuHub)
	gc.writeEnv(gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll})
	grep, err := gc.readReply()
	if err != nil || grep.OK || grep.ErrorCode != "license_required" {
		t.Fatalf("unlicensed GPU stream reply=%+v err=%v", grep, err)
	}

	// Activate ASIC-only license via API: fleet unlocked, GPU still feature-denied.
	asicCode := licenseTestCode(t, priv, installID, now, []string{license.FeatureFleetASIC}, now.Add(30*24*time.Hour).Unix())
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/license/activate", map[string]any{"code": "AT2.bad.sig"})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("bad license activate status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/license/activate", map[string]any{"code": asicCode})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"valid"`) || !strings.Contains(rec.Body.String(), `"fleet_asic"`) {
		t.Fatalf("asic license activate status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "站点A", "ttl_sec": 120})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("licensed fleet enroll-token status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/gpu-control/gateways/enroll-token", map[string]any{"ttl_sec": 120})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"error_code":"license_feature_required"`) {
		t.Fatalf("asic-only GPU enroll status=%d body=%s", rec.Code, rec.Body.String())
	}
	reqID2, _ := fleetcontrol.NewRequestID()
	frep = fleetHubOne(t, fleetHub, fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeEnroll, RequestID: reqID2,
	})
	if frep.ErrorCode == "license_required" || frep.ErrorCode == "license_feature_required" {
		t.Fatalf("fleet stream still license-blocked after activation: %+v", frep)
	}

	// Activate both features: GPU unlocked too.
	proCode := licenseTestCode(t, priv, installID, now, []string{license.FeatureFleetASIC, license.FeatureFleetGPU}, now.Add(30*24*time.Hour).Unix())
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/license/activate", map[string]any{"code": proCode})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"fleet_gpu"`) {
		t.Fatalf("pro license activate status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/gpu-control/gateways/enroll-token", map[string]any{"ttl_sec": 120})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("licensed GPU enroll-token status=%d body=%s", rec.Code, rec.Body.String())
	}
	gc2 := openGPUStream(t, gpuHub)
	gc2.writeEnv(gpucontrol.Envelope{Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll})
	grep2, err := gc2.readReply()
	if err != nil || grep2.ErrorCode == "license_required" || grep2.ErrorCode == "license_feature_required" {
		t.Fatalf("GPU stream still license-blocked after activation: %+v err=%v", grep2, err)
	}
}

func TestLicenseGraceAndExpiryGateWithMutableClock(t *testing.T) {
	now := time.Unix(1800000000, 0)
	clock := now
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	lm, err := license.NewManagerWithOptions(t.TempDir(), pub, license.Options{Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	code := licenseTestCode(t, priv, lm.InstallID(), now, []string{license.FeatureFleetASIC}, now.Add(time.Hour).Unix())
	if _, err := lm.Activate(code); err != nil {
		t.Fatal(err)
	}
	p, fleetHub, _, token := newLicenseTestPanel(t, lm)

	// Just after expiry: grace period is active (7 days default) and write APIs work.
	clock = now.Add(2 * time.Hour)
	rec := licensePanelRequest(p, token, http.MethodGet, "/api/license/status", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"grace"`) || !strings.Contains(rec.Body.String(), `"active":true`) {
		t.Fatalf("grace status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "宽限期站点"})
	if rec.Code != http.StatusOK {
		t.Fatalf("grace write status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Past grace + 7 days: read APIs stay, writes and streams return license_expired.
	clock = now.Add(9 * 24 * time.Hour)
	rec = licensePanelRequest(p, token, http.MethodGet, "/api/fleet-control/overview", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expired read status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "过期站点"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"error_code":"license_expired"`) {
		t.Fatalf("expired write status=%d body=%s", rec.Code, rec.Body.String())
	}
	reqID, _ := fleetcontrol.NewRequestID()
	frep := fleetHubOne(t, fleetHub, fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeEnroll, RequestID: reqID,
	})
	if frep.OK || frep.ErrorCode != "license_expired" {
		t.Fatalf("expired stream reply=%+v", frep)
	}
	// New valid code can renew even after expiry.
	renew := licenseTestCode(t, priv, lm.InstallID(), clock, []string{license.FeatureFleetASIC}, clock.Add(30*24*time.Hour).Unix())
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/license/activate", map[string]any{"code": renew})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"valid"`) {
		t.Fatalf("renew activate status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = licensePanelRequest(p, token, http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "续费站点"})
	if rec.Code != http.StatusOK {
		t.Fatalf("renewed write status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestLicenseNilManagerCompatibility(t *testing.T) {
	if ok, _, _ := checkLicenseFeature(nil, featureFleetASIC); !ok {
		t.Fatal("nil license manager should not block existing/unit-test wiring")
	}
	p, _, _, token := newLicenseTestPanel(t, nil)
	rec := licensePanelRequest(p, token, http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "兼容站点"})
	if rec.Code != http.StatusOK {
		t.Fatalf("nil license manager blocked legacy behavior: %d %s", rec.Code, rec.Body.String())
	}
}
