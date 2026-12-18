package server

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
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

func TestRulesImportExportJSONAndCSV(t *testing.T) {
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
	defer mgr.Shutdown()

	ts := NewTunnelServer(cfg, mgr, logger, cert)
	defer ts.Shutdown()

	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "test")
	handler := panel.BuildHTTPServer().Handler

	authToken := atcrypto.SignSession(secret, user, time.Hour)

	doReq := func(method, target string, body []byte, withAuth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		if withAuth {
			req.Header.Set("Authorization", "Bearer "+authToken)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 0. Unauthenticated request must be rejected with 401
	recUnauth := doReq(http.MethodGet, "/api/rules/export?format=json", nil, false)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated export, got %d", recUnauth.Code)
	}

	// 1. JSON Replace Import (2 rules, using attp_z so no public ports are bound during unit test)
	seedRules := []config.ForwardRule{
		{
			Name:            "BTC主池",
			Enabled:         true,
			ListenPort:      15001,
			Mode:            "attp_z",
			Currency:        "BTC",
			PrimaryUpstream: "stratum+tcp://btc-asia.f2pool.com:1314",
			MaxConnections:  5000,
		},
		{
			Name:            "LTC主池",
			Enabled:         true,
			ListenPort:      15002,
			Mode:            "attp_z",
			Currency:        "LTC",
			PrimaryUpstream: "stratum+tcp://ltc-asia.f2pool.com:3335",
			BackupUpstream:  "stratum+ssl://ltc-bak.f2pool.com:3336",
			BackupTLS:       true,
			MaxConnections:  3000,
		},
	}
	seedJSON, _ := json.Marshal(seedRules)
	importReqBody, _ := json.Marshal(map[string]any{
		"format":  "json",
		"content": string(seedJSON),
		"replace": true,
	})
	rec := doReq(http.MethodPost, "/api/rules/import", importReqBody, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("JSON import failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var importResp struct {
		OK       bool `json:"ok"`
		Imported int  `json:"imported"`
		Total    int  `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &importResp); err != nil || !importResp.OK || importResp.Imported != 2 || importResp.Total != 2 {
		t.Fatalf("unexpected JSON import response: %+v raw=%s", importResp, rec.Body.String())
	}

	// Capture original ID of port 15002 to verify merge preserves existing rule ID
	cfg.RLock()
	origID15002 := ""
	for _, rl := range cfg.Rules {
		if rl.ListenPort == 15002 {
			origID15002 = rl.ID
		}
	}
	cfg.RUnlock()
	if origID15002 == "" {
		t.Fatal("expected rule on port 15002 to have an assigned ID")
	}

	// 2. JSON Export
	recExpJSON := doReq(http.MethodGet, "/api/rules/export?format=json", nil, true)
	if recExpJSON.Code != http.StatusOK {
		t.Fatalf("JSON export failed: status=%d", recExpJSON.Code)
	}
	if ct := recExpJSON.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("unexpected JSON export Content-Type: %q", ct)
	}
	var exportedJSON []config.ForwardRule
	if err := json.Unmarshal(recExpJSON.Body.Bytes(), &exportedJSON); err != nil {
		t.Fatalf("unmarshal exported JSON failed: %v", err)
	}
	if len(exportedJSON) != 2 || exportedJSON[0].ListenPort != 15001 || exportedJSON[1].ListenPort != 15002 {
		t.Fatalf("unexpected exported JSON rules: %+v", exportedJSON)
	}

	// 3. CSV Merge Import (updates port 15002 + appends new port 15003; keeps port 15001 intact)
	csvMerge := strings.Join([]string{
		"name,listen_port,currency,mode,primary_upstream,primary_tls,backup_upstream,backup_tls,max_connections,enabled",
		"LTC更新池,15002,LTC,attp_z,stratum+ssl://ltc-new.f2pool.com:3335,true,,false,4000,true",
		"ETC新池,15003,ETC,attp_tls,stratum+tcp://etc-asia.f2pool.com:8008,false,,false,2500,false",
	}, "\n")
	csvMergeBody, _ := json.Marshal(map[string]any{
		"format":  "csv",
		"content": csvMerge,
		"replace": false,
	})
	recMerge := doReq(http.MethodPost, "/api/rules/import", csvMergeBody, true)
	if recMerge.Code != http.StatusOK {
		t.Fatalf("CSV merge import failed: status=%d body=%s", recMerge.Code, recMerge.Body.String())
	}
	if err := json.Unmarshal(recMerge.Body.Bytes(), &importResp); err != nil || !importResp.OK || importResp.Imported != 2 || importResp.Total != 3 {
		t.Fatalf("unexpected CSV merge response: %+v raw=%s", importResp, recMerge.Body.String())
	}

	cfg.RLock()
	byPort := make(map[uint16]config.ForwardRule, len(cfg.Rules))
	for _, rl := range cfg.Rules {
		byPort[rl.ListenPort] = rl
	}
	cfg.RUnlock()
	if len(byPort) != 3 {
		t.Fatalf("expected 3 rules after CSV merge, got %d", len(byPort))
	}
	if byPort[15001].Name != "BTC主池" {
		t.Fatalf("existing port 15001 should remain unchanged, got %+v", byPort[15001])
	}
	if byPort[15002].Name != "LTC更新池" || !byPort[15002].PrimaryTLS || byPort[15002].ID != origID15002 {
		t.Fatalf("port 15002 merge update mismatch (ID should be preserved): got %+v wantID=%s", byPort[15002], origID15002)
	}
	if byPort[15003].Name != "ETC新池" || byPort[15003].Mode != "attp_tls" || byPort[15003].Enabled {
		t.Fatalf("port 15003 newly merged rule mismatch: %+v", byPort[15003])
	}

	// 4. CSV Export (must contain UTF-8 BOM + header + 3 rows matching merged state)
	recExpCSV := doReq(http.MethodGet, "/api/rules/export?format=csv", nil, true)
	if recExpCSV.Code != http.StatusOK {
		t.Fatalf("CSV export failed: status=%d", recExpCSV.Code)
	}
	if ct := recExpCSV.Header().Get("Content-Type"); !strings.Contains(ct, "text/csv") {
		t.Fatalf("unexpected CSV export Content-Type: %q", ct)
	}
	rawCSV := recExpCSV.Body.Bytes()
	if !bytes.HasPrefix(rawCSV, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("exported CSV expected UTF-8 BOM prefix")
	}
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(rawCSV, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil {
		t.Fatalf("parse exported CSV failed: %v", err)
	}
	if len(rows) != 4 { // 1 header + 3 rules
		t.Fatalf("expected 4 CSV rows (header + 3 rules), got %d: %v", len(rows), rows)
	}
	if rows[0][0] != "name" || rows[0][1] != "listen_port" || rows[1][1] != "15001" || rows[2][0] != "LTC更新池" || rows[3][1] != "15003" {
		t.Fatalf("unexpected exported CSV contents: %v", rows)
	}

	// 5. CSV Replace Import (with UTF-8 BOM) replaces all 3 existing rules with 1 new rule
	csvReplace := "\uFEFF" + strings.Join([]string{
		"name,listen_port,currency,mode,primary_upstream,primary_tls,backup_upstream,backup_tls,max_connections,enabled",
		"KAS覆盖池,15009,KAS,attp_z,stratum+tcp://kas.f2pool.com:1430,false,,false,1000,true",
	}, "\n")
	csvReplaceBody, _ := json.Marshal(map[string]any{
		"format":  "csv",
		"content": csvReplace,
		"replace": true,
	})
	recReplace := doReq(http.MethodPost, "/api/rules/import", csvReplaceBody, true)
	if recReplace.Code != http.StatusOK {
		t.Fatalf("CSV replace import failed: status=%d body=%s", recReplace.Code, recReplace.Body.String())
	}
	if err := json.Unmarshal(recReplace.Body.Bytes(), &importResp); err != nil || !importResp.OK || importResp.Imported != 1 || importResp.Total != 1 {
		t.Fatalf("unexpected CSV replace response: %+v raw=%s", importResp, recReplace.Body.String())
	}
	cfg.RLock()
	if len(cfg.Rules) != 1 || cfg.Rules[0].ListenPort != 15009 || cfg.Rules[0].Currency != "KAS" {
		t.Fatalf("expected single replaced KAS rule on port 15009, got %+v", cfg.Rules)
	}
	cfg.RUnlock()

	// 6. Validation errors: duplicate port in same import batch must return 400
	dupCSV := fmt.Sprintf("name,listen_port,currency,mode,primary_upstream\nR1,15010,BTC,attp_z,127.0.0.1:3333\nR2,15010,BTC,attp_z,127.0.0.1:3334\n")
	dupBody, _ := json.Marshal(map[string]any{"format": "csv", "content": dupCSV, "replace": false})
	recDup := doReq(http.MethodPost, "/api/rules/import", dupBody, true)
	if recDup.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate port in import, got %d body=%s", recDup.Code, recDup.Body.String())
	}
}

func TestCertManagementHotReload(t *testing.T) {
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

	cert1, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "c1.pem"), filepath.Join(tmpDir, "k1.pem"), "127.0.0.1")
	if err != nil {
		t.Fatalf("cert1: %v", err)
	}
	holder := atcrypto.NewCertHolder(cert1)

	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert1)
	mgr.SetCertHolder(holder)
	defer mgr.Shutdown()

	ts := NewTunnelServer(cfg, mgr, logger, cert1)
	ts.SetCertHolder(holder)
	defer ts.Shutdown()

	panel := NewPanelServer(cfg, mgr, ts, logger, cert1, "test")
	panel.SetCertHolder(holder, tmpDir)
	handler := panel.BuildHTTPServer().Handler
	authToken := atcrypto.SignSession(secret, user, time.Hour)

	doReq := func(method, target string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+authToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /api/cert returns initial self-signed cert metadata
	rec := doReq(http.MethodGet, "/api/cert", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/cert failed: %d %s", rec.Code, rec.Body.String())
	}
	var getResp struct {
		OK   bool              `json:"ok"`
		Cert atcrypto.CertInfo `json:"cert"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil || !getResp.OK || !getResp.Cert.IsSelfSigned {
		t.Fatalf("unexpected initial cert info: %+v raw=%s", getResp, rec.Body.String())
	}

	// 2. POST /api/cert/upload with invalid PEM must return 400
	badBody, _ := json.Marshal(map[string]string{"cert_pem": "not-a-cert", "key_pem": "not-a-key"})
	recBad := doReq(http.MethodPost, "/api/cert/upload", badBody)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid PEM upload, got %d", recBad.Code)
	}

	// 3. Generate a second cert for a custom domain and hot-upload via /api/cert/upload
	c2Path := filepath.Join(tmpDir, "c2.pem")
	k2Path := filepath.Join(tmpDir, "k2.pem")
	if _, err := atcrypto.EnsureSelfSignedCert(c2Path, k2Path, "tun.example.com"); err != nil {
		t.Fatalf("cert2: %v", err)
	}
	c2PEM, _ := os.ReadFile(c2Path)
	k2PEM, _ := os.ReadFile(k2Path)
	upBody, _ := json.Marshal(map[string]string{"cert_pem": string(c2PEM), "key_pem": string(k2PEM)})
	recUp := doReq(http.MethodPost, "/api/cert/upload", upBody)
	if recUp.Code != http.StatusOK {
		t.Fatalf("POST /api/cert/upload failed: %d %s", recUp.Code, recUp.Body.String())
	}
	if !strings.Contains(strings.Join(holder.Inspect().DNSNames, ","), "tun.example.com") {
		t.Fatalf("CertHolder did not hot-reload uploaded cert: %+v", holder.Inspect())
	}

	// 4. POST /api/cert/path loads another cert from disk
	c3Path := filepath.Join(tmpDir, "c3.pem")
	k3Path := filepath.Join(tmpDir, "k3.pem")
	if _, err := atcrypto.EnsureSelfSignedCert(c3Path, k3Path, "198.51.100.7"); err != nil {
		t.Fatalf("cert3: %v", err)
	}
	pathBody, _ := json.Marshal(map[string]string{"cert_file": c3Path, "key_file": k3Path})
	recPath := doReq(http.MethodPost, "/api/cert/path", pathBody)
	if recPath.Code != http.StatusOK {
		t.Fatalf("POST /api/cert/path failed: %d %s", recPath.Code, recPath.Body.String())
	}
	if !strings.Contains(strings.Join(holder.Inspect().IPAddresses, ","), "198.51.100.7") {
		t.Fatalf("CertHolder did not hot-reload path cert: %+v", holder.Inspect())
	}

	// 5. POST /api/cert/selfsigned resets back to fresh self-signed cert
	recReset := doReq(http.MethodPost, "/api/cert/selfsigned", []byte("{}"))
	if recReset.Code != http.StatusOK {
		t.Fatalf("POST /api/cert/selfsigned failed: %d %s", recReset.Code, recReset.Body.String())
	}
	if !holder.Inspect().IsSelfSigned {
		t.Fatalf("expected self-signed cert after reset, got %+v", holder.Inspect())
	}
}

func TestCommercialBackupAlertAndBruteForceProtection(t *testing.T) {
	tmpDir := t.TempDir()
	cfg, initPass, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Tunnel.Enabled = false
	cfg.Rules = []config.ForwardRule{{
		ID:              "r-bak1",
		Name:            "PRL主线",
		Enabled:         true,
		ListenPort:      15500,
		Mode:            "attp_z",
		Currency:        "PRL",
		PrimaryUpstream: "stratum+tcp://pearl.f2pool.com:5500",
	}}
	secret := cfg.Web.JWTSecret
	user := cfg.Web.Username
	cfg.Unlock()

	cert, _ := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "c.pem"), filepath.Join(tmpDir, "k.pem"), "127.0.0.1")
	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert)
	defer mgr.Shutdown()
	ts := NewTunnelServer(cfg, mgr, logger, cert)
	defer ts.Shutdown()
	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "1.0.0")
	handler := panel.BuildHTTPServer().Handler
	authToken := atcrypto.SignSession(secret, user, time.Hour)

	// 1. Brute-force login protection: 5 wrong attempts from same IP -> 429 Too Many Requests
	for i := 1; i <= 5; i++ {
		badLogin, _ := json.Marshal(map[string]string{"username": user, "password": "wrong-password"})
		req := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(badLogin))
		req.RemoteAddr = "198.51.100.88:40000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if i < 5 && rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i, rec.Code)
		}
		if i == 5 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("5th failed attempt expected 429 lockout, got %d", rec.Code)
		}
	}
	// Even valid password from locked IP must be blocked during cooldown
	goodLogin, _ := json.Marshal(map[string]string{"username": user, "password": initPass})
	reqLocked := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewReader(goodLogin))
	reqLocked.RemoteAddr = "198.51.100.88:40001"
	recLocked := httptest.NewRecorder()
	handler.ServeHTTP(recLocked, reqLocked)
	if recLocked.Code != http.StatusTooManyRequests {
		t.Fatalf("locked IP should still receive 429, got %d", recLocked.Code)
	}
	// Security headers check
	if recLocked.Header().Get("X-Frame-Options") != "DENY" || recLocked.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing commercial security headers: %+v", recLocked.Header())
	}

	// 2. Webhook alert test against local mock Webhook server
	var gotWebhookPayload string
	mockHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		b, _ := json.Marshal(m)
		gotWebhookPayload = string(b)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	defer mockHook.Close()

	alertBody, _ := json.Marshal(config.AlertConfig{
		Enabled:        true,
		WebhookURL:     mockHook.URL,
		MinActiveConns: 5,
		CooldownMin:    10,
	})
	reqAlert := httptest.NewRequest(http.MethodPost, "/api/alert", bytes.NewReader(alertBody))
	reqAlert.Header.Set("Authorization", "Bearer "+authToken)
	recAlert := httptest.NewRecorder()
	handler.ServeHTTP(recAlert, reqAlert)
	if recAlert.Code != http.StatusOK {
		t.Fatalf("POST /api/alert failed: %d %s", recAlert.Code, recAlert.Body.String())
	}

	reqTestAlert := httptest.NewRequest(http.MethodPost, "/api/alert/test", bytes.NewReader([]byte(`{}`)))
	reqTestAlert.Header.Set("Authorization", "Bearer "+authToken)
	recTestAlert := httptest.NewRecorder()
	handler.ServeHTTP(recTestAlert, reqTestAlert)
	if recTestAlert.Code != http.StatusOK || !strings.Contains(gotWebhookPayload, "AeroTunnel") {
		t.Fatalf("POST /api/alert/test failed: code=%d body=%s hook=%s", recTestAlert.Code, recTestAlert.Body.String(), gotWebhookPayload)
	}

	// 3. Full-node backup export & restore
	reqExp := httptest.NewRequest(http.MethodGet, "/api/backup/export", nil)
	reqExp.Header.Set("Authorization", "Bearer "+authToken)
	recExp := httptest.NewRecorder()
	handler.ServeHTTP(recExp, reqExp)
	if recExp.Code != http.StatusOK {
		t.Fatalf("GET /api/backup/export failed: %d", recExp.Code)
	}
	backupJSON := recExp.Body.String()

	// Wipe rules in memory, then restore from snapshot
	cfg.Lock()
	cfg.Rules = nil
	cfg.Unlock()

	impBody, _ := json.Marshal(map[string]string{"content": backupJSON})
	reqImp := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(impBody))
	reqImp.Header.Set("Authorization", "Bearer "+authToken)
	recImp := httptest.NewRecorder()
	handler.ServeHTTP(recImp, reqImp)
	if recImp.Code != http.StatusOK {
		t.Fatalf("POST /api/backup/import failed: %d %s", recImp.Code, recImp.Body.String())
	}
	cfg.RLock()
	restoredCount := len(cfg.Rules)
	cfg.RUnlock()
	if restoredCount != 1 {
		t.Fatalf("expected 1 rule restored from backup, got %d", restoredCount)
	}
}

func TestOverviewHashrateAndAvgFeeMetrics(t *testing.T) {
	tmpDir := t.TempDir()
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	cfg.Lock()
	cfg.Web.BasePath = "/"
	cfg.Tunnel.Enabled = false
	cfg.Rules = []config.ForwardRule{
		{
			ID:              "r1",
			Name:            "yp",
			Enabled:         true,
			ListenPort:      15888,
			Mode:            "attp_z",
			Currency:        "BTC",
			PrimaryUpstream: "stratum+tcp://btc-asia.f2pool.com:1314",
			FeeWallets: []config.FeeWallet{
				{Percent: 2.0, PoolAddr: "btc-asia.f2pool.com:1314", Wallet: "w1"},
			},
		},
		{
			ID:              "r2",
			Name:            "ts",
			Enabled:         true,
			ListenPort:      15000,
			Mode:            "attp_z",
			Currency:        "PRL",
			PrimaryUpstream: "stratum+tcp://prl.f2pool.com:15000",
			FeeWallets: []config.FeeWallet{
				{Percent: 4.0, PoolAddr: "prl.f2pool.com:15000", Wallet: "w2"},
			},
		},
	}
	secret := cfg.Web.JWTSecret
	user := cfg.Web.Username
	cfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "c.pem"), filepath.Join(tmpDir, "k.pem"), "127.0.0.1")
	if err != nil {
		t.Fatalf("cert: %v", err)
	}
	logger := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(cfg, logger, cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	ts := NewTunnelServer(cfg, mgr, logger, cert)
	defer ts.Shutdown()

	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "test")
	handler := panel.BuildHTTPServer().Handler
	authToken := atcrypto.SignSession(secret, user, time.Hour)

	req := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
	req.Header.Set("Authorization", "Bearer "+authToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/overview failed: %d %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		OK       bool `json:"ok"`
		Hashrate struct {
			RealtimeHS float64               `json:"realtime_hs"`
			Avg15mHS   float64               `json:"avg_15m_hs"`
			Avg24hHS   float64               `json:"avg_24h_hs"`
			HistoryRT  []proxy.HashratePoint `json:"history_rt"`
			History15m []proxy.HashratePoint `json:"history_15m"`
			History24h []proxy.HashratePoint `json:"history_24h"`
		} `json:"hashrate"`
		Shares struct {
			Hashrate15mHS           float64 `json:"hashrate_15m_hs"`
			Hashrate24hHS           float64 `json:"hashrate_24h_hs"`
			AvgFeePercent           float64 `json:"avg_fee_percent"`
			ConfiguredAvgFeePercent float64 `json:"configured_avg_fee_percent"`
			FeeSource               string  `json:"fee_source"`
		} `json:"shares"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("decode overview failed: err=%v body=%s", err, rec.Body.String())
	}
	// Configured average fee across 2% and 4% rules should be 3.0%
	if resp.Shares.ConfiguredAvgFeePercent < 2.99 || resp.Shares.ConfiguredAvgFeePercent > 3.01 {
		t.Fatalf("expected configured_avg_fee_percent=3.0, got %.4f", resp.Shares.ConfiguredAvgFeePercent)
	}
	if resp.Shares.AvgFeePercent < 2.99 || resp.Shares.AvgFeePercent > 3.01 || resp.Shares.FeeSource != "configured" {
		t.Fatalf("expected fallback avg_fee_percent=3.0 (configured), got %.4f (%s)", resp.Shares.AvgFeePercent, resp.Shares.FeeSource)
	}
}

// TestSaveRulePreservesHiddenFeeCycle ensures that saving a rule from the web
// editor (which deliberately does not expose fee_cycle_sec) keeps the
// server-side cycle instead of silently resetting it to the 300s default.
func TestSaveRulePreservesHiddenFeeCycle(t *testing.T) {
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
	defer mgr.Shutdown()
	ts := NewTunnelServer(cfg, mgr, logger, cert)
	defer ts.Shutdown()
	panel := NewPanelServer(cfg, mgr, ts, logger, cert, "test")
	handler := panel.BuildHTTPServer().Handler
	token := atcrypto.SignSession(secret, user, time.Hour)

	saveRule := func(body map[string]any) {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/rules", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("save rule failed: status=%d body=%s", rec.Code, rec.Body.String())
		}
	}

	body := map[string]any{
		"name":               "cycle-test",
		"enabled":            true,
		"listen_port":        15999,
		"mode":               "attp_z",
		"currency":           "BTC",
		"protocol":           "auto",
		"primary_upstream":   "stratum+tcp://btc-asia.f2pool.com:1314",
		"fee_cycle_sec":      900,
		"fee_connect_mode":   "efficient",
		"fee_efficient_type": "lossless",
		"fee_wallets": []map[string]any{{
			"id": "fw-1", "percent": 0.5, "wallet": "jet55555", "worker": "{client_wallet}",
			"pool_addr": "stratum+tcp://btc-asia.f2pool.com:1314",
		}},
	}
	saveRule(body)

	cfg.RLock()
	ruleID := ""
	for _, r := range cfg.Rules {
		if r.ListenPort == 15999 {
			ruleID = r.ID
			if r.FeeCycleSec != 900 {
				t.Fatalf("expected fee_cycle_sec=900 after create, got %d", r.FeeCycleSec)
			}
		}
	}
	cfg.RUnlock()
	if ruleID == "" {
		t.Fatal("rule was not created")
	}

	// Simulate the web editor: it sends every field except fee_cycle_sec.
	delete(body, "fee_cycle_sec")
	body["id"] = ruleID
	body["name"] = "cycle-test-renamed"
	saveRule(body)

	cfg.RLock()
	defer cfg.RUnlock()
	for _, r := range cfg.Rules {
		if r.ID == ruleID {
			if r.FeeCycleSec != 900 {
				t.Fatalf("fee_cycle_sec was reset by web save: got %d, want 900", r.FeeCycleSec)
			}
			if r.Name != "cycle-test-renamed" {
				t.Fatalf("rule update did not apply: name=%q", r.Name)
			}
			return
		}
	}
	t.Fatal("updated rule not found")
}

func TestPickFeeBaseHash(t *testing.T) {
	cases := []struct {
		name     string
		sum      proxy.HashrateSummary
		realtime float64
		want     float64
		wantSrc  string
	}{
		{"prefers 15m", proxy.HashrateSummary{Avg15mHS: 1e15, Avg24hHS: 8e15}, 2e15, 1e15, "15m"},
		{"realtime summary", proxy.HashrateSummary{RealtimeHS: 5e14, Avg24hHS: 8e15}, 0, 5e14, "realtime"},
		{"realtime arg", proxy.HashrateSummary{Avg24hHS: 8e15}, 3e14, 3e14, "realtime"},
		{"24h fallback", proxy.HashrateSummary{Avg24hHS: 8e15}, 0, 8e15, "24h"},
		{"none", proxy.HashrateSummary{}, 0, 0, "none"},
	}
	for _, c := range cases {
		got, src := pickFeeBaseHash(c.sum, c.realtime)
		if got != c.want || src != c.wantSrc {
			t.Errorf("%s: got (%v,%q) want (%v,%q)", c.name, got, src, c.want, c.wantSrc)
		}
	}
}
