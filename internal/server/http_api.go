package server

import (
	"context"
	"crypto/tls"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/license"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/token"
	"aerotunnel/internal/updater"
	"aerotunnel/internal/web"
)

// PanelServer serves the embedded Web UI and REST control API for tunnel-server.
type PanelServer struct {
	cfg               *config.ServerConfig
	manager           *proxy.Manager
	tunnel            *TunnelServer
	faultHub          *FaultHub
	fleetControl      *FleetControlHub
	gpuControl        *GPUControlHub
	faultAlertMu      sync.Mutex
	faultAlerts       faultAlertState
	licenseMu         sync.RWMutex
	licenseMgr        *license.Manager
	logger            *proxy.LogBuffer
	certHolder        *atcrypto.CertHolder
	loginLimiter      *atcrypto.LoginLimiter
	dataDir           string
	acmeMu            sync.Mutex
	totpMu            sync.Mutex
	pendingTOTPSecret string
	pendingTOTPExp    time.Time
	nowFn             func() time.Time
	updater           *updateChecker
	updateApply       updateApplyManager
	updateRun         func(context.Context, updater.Options) (*updater.Result, error)
	version           string
}

func NewPanelServer(cfg *config.ServerConfig, manager *proxy.Manager, tunnel *TunnelServer, logger *proxy.LogBuffer, tlsCert tls.Certificate, version string) *PanelServer {
	hub := tunnel.FaultHub()
	if hub == nil {
		hub = NewFaultHub()
	}
	fleetHub := tunnel.FleetControlHub()
	if fleetHub == nil {
		fleetHub = NewFleetControlHub()
	}
	gpuHub := tunnel.GPUControlHub()
	if gpuHub == nil {
		gpuHub = NewGPUControlHub()
	}
	return &PanelServer{
		cfg:          cfg,
		manager:      manager,
		tunnel:       tunnel,
		faultHub:     hub,
		fleetControl: fleetHub,
		gpuControl:   gpuHub,
		logger:       logger,
		certHolder:   atcrypto.NewCertHolder(tlsCert),
		loginLimiter: atcrypto.NewLoginLimiter(5, 10*time.Minute, 15*time.Minute),
		dataDir:      "data",
		updater:      newUpdateChecker(),
		version:      version,
	}
}

// SetCertHolder binds the shared hot-reloadable CertHolder and certificate storage directory.
func (p *PanelServer) SetCertHolder(h *atcrypto.CertHolder, dataDir string) {
	if h != nil {
		p.certHolder = h
	}
	if strings.TrimSpace(dataDir) != "" {
		p.dataDir = dataDir
	}
}

// StartACMERenewLoop periodically checks certificate expiration and renews automatically when ACMEAutoRenew is enabled.
func (p *PanelServer) StartACMERenewLoop(stopCh <-chan struct{}) {
	go func() {
		// Initial check 15s after startup to immediately recover expired certs after server downtime.
		initTimer := time.NewTimer(15 * time.Second)
		select {
		case <-stopCh:
			initTimer.Stop()
			return
		case <-initTimer.C:
			p.maybeAutoRenewCert()
		}

		tk := time.NewTicker(6 * time.Hour)
		defer tk.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-tk.C:
				p.maybeAutoRenewCert()
			}
		}
	}()
}

func (p *PanelServer) maybeAutoRenewCert() {
	p.cfg.RLock()
	enabled := p.cfg.Web.ACMEAutoRenew
	domains := strings.TrimSpace(p.cfg.Web.ACMEDomains)
	email := strings.TrimSpace(p.cfg.Web.ACMEEmail)
	httpPort := p.cfg.Web.ACMEHTTPPort
	p.cfg.RUnlock()
	if !enabled || domains == "" {
		return
	}
	info := p.certHolder.Inspect()
	// Renew when remaining < 3 days (72h) for shortlived IP/mixed certs (~6-day validity),
	// or < 30 days for standard 90-day domain-only certs.
	hasIP := len(info.IPAddresses) > 0
	thresholdDays := 30.0
	if hasIP {
		thresholdDays = 3.0
	}
	if !info.IsSelfSigned && !info.IsExpired && info.DaysRemaining > thresholdDays {
		return
	}
	p.acmeMu.Lock()
	defer p.acmeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	certPath := filepath.Join(p.dataDir, "server.crt")
	keyPath := filepath.Join(p.dataDir, "server.key")
	acctPath := filepath.Join(p.dataDir, "acme-account.key")
	newCert, err := atcrypto.IssueACMECert(ctx, atcrypto.ACMEIssueOptions{
		DomainsOrIPs:   []string{domains},
		Email:          email,
		HTTPPort:       httpPort,
		AccountKeyPath: acctPath,
		CertOutPath:    certPath,
		KeyOutPath:     keyPath,
	})
	if err != nil {
		p.logger.Warn("ssl", "ACME 证书自动续期失败 (%s): %v", domains, err)
		return
	}
	p.certHolder.Set(newCert)
	p.logger.Info("ssl", "ACME 证书自动续期并热加载成功 (%s)", domains)
}

func (p *PanelServer) BuildHTTPServer() *http.Server {
	p.cfg.RLock()
	addr := fmt.Sprintf("%s:%d", p.cfg.Web.Bind, p.cfg.Web.Port)
	enableTLS := p.cfg.Web.EnableTLS
	p.cfg.RUnlock()

	srv := &http.Server{
		Addr:              addr,
		Handler:           http.HandlerFunc(p.route),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if enableTLS {
		srv.TLSConfig = &tls.Config{
			GetCertificate: p.certHolder.GetCertificate,
			MinVersion:     tls.VersionTLS12,
		}
	}
	return srv
}

func (p *PanelServer) route(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")

	p.cfg.RLock()
	basePath := config.NormalizeBasePath(p.cfg.Web.BasePath)
	p.cfg.RUnlock()

	path := r.URL.Path
	if basePath != "/" {
		if path == basePath {
			http.Redirect(w, r, basePath+"/", http.StatusFound)
			return
		}
		if !strings.HasPrefix(path, basePath+"/") {
			// Return plain 404 to hide panel location from scanners
			w.WriteHeader(http.StatusNotFound)
			return
		}
		path = strings.TrimPrefix(path, basePath)
	}

	if path == "" || path == "/" || path == "/index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ServerHTML)
		return
	}

	// Browser tab icon, served under the panel base path only so the panel location
	// stays hidden from scans of "/favicon.ico".
	if path == "/favicon.ico" {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(web.FaviconICO)
		return
	}
	if path == "/assets/server_fleet_control.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ServerFleetControlJS)
		return
	}
	if path == "/assets/server_fault_control.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ServerFaultControlJS)
		return
	}
	if path == "/assets/server_gpu_control.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ServerGPUControlJS)
		return
	}
	if path == "/assets/server_gpu_presets.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ServerGPUPresetsJS)
		return
	}
	if path == "/assets/server_license.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ServerLicenseJS)
		return
	}
	if path == "/assets/license_payment_qr.png" {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.LicensePaymentQRPNG)
		return
	}

	if !strings.HasPrefix(path, "/api/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	// Read-only integration API: bearer key, GET only, independent of panel sessions.
	if p.serveAPIV1(w, r, path) {
		return
	}

	// Public login/logout endpoints
	if path == "/api/login" && r.Method == http.MethodPost {
		p.handleLogin(w, r)
		return
	}
	if path == "/api/logout" && r.Method == http.MethodPost {
		p.handleLogout(w, r)
		return
	}
	if path == "/api/auth/check" && r.Method == http.MethodGet {
		if _, ok := p.verifyAuth(r); !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "未登录或会话已过期"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	// All remaining API routes require valid session token
	if _, ok := p.verifyAuth(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "请先登录管理后台"})
		return
	}
	if p.handleFleetControlRoute(w, r, path) {
		return
	}
	if p.handleGPUControlRoute(w, r, path) {
		return
	}

	switch {
	case path == "/api/license/status":
		p.handleLicenseStatus(w, r)
	case path == "/api/license/activate":
		p.handleLicenseActivate(w, r)
	case path == "/api/overview" && r.Method == http.MethodGet:
		p.handleOverview(w, r)
	case path == "/api/faults" && r.Method == http.MethodGet:
		p.handleFaultOverview(w, r)
	case path == "/api/faults/detail" && r.Method == http.MethodGet:
		p.handleFaultDetail(w, r)
	case path == "/api/faults/history" && r.Method == http.MethodGet:
		p.handleFaultHistory(w, r)
	case path == "/api/faults/history/stats" && r.Method == http.MethodGet:
		p.handleFaultHistoryStats(w, r)
	case path == "/api/faults/history.csv" && r.Method == http.MethodGet:
		p.handleFaultHistoryCSV(w, r)
	case path == "/api/faults/manual" && r.Method == http.MethodPost:
		p.handleFaultManual(w, r)
	case path == "/api/faults/manual/update" && r.Method == http.MethodPost:
		p.handleFaultManualUpdate(w, r)
	case path == "/api/faults/manual/audit" && r.Method == http.MethodGet:
		p.handleFaultManualAudit(w, r)
	case path == "/api/rules" && r.Method == http.MethodGet:
		p.handleListRules(w, r)
	case path == "/api/rules" && r.Method == http.MethodPost:
		p.handleSaveRule(w, r)
	case path == "/api/rules/delete" && r.Method == http.MethodPost:
		p.handleDeleteRule(w, r)
	case path == "/api/rules/toggle" && r.Method == http.MethodPost:
		p.handleToggleRule(w, r)
	case path == "/api/rules/probe" && r.Method == http.MethodPost:
		p.handleProbeUpstream(w, r)
	case path == "/api/rules/export" && r.Method == http.MethodGet:
		p.handleExportRules(w, r)
	case path == "/api/rules/import" && r.Method == http.MethodPost:
		p.handleImportRules(w, r)
	case path == "/api/tunnel" && r.Method == http.MethodGet:
		p.handleGetTunnel(w, r)
	case path == "/api/tunnel" && r.Method == http.MethodPost:
		p.handleSaveTunnel(w, r)
	case path == "/api/tunnel/regen-psk" && r.Method == http.MethodPost:
		p.handleRegenPSK(w, r)
	case path == "/api/fee-presets" && r.Method == http.MethodGet:
		p.handleGetFeePresets(w, r)
	case path == "/api/fee-presets" && r.Method == http.MethodPost:
		p.handleSaveFeePresets(w, r)
	case path == "/api/sessions" && r.Method == http.MethodGet:
		p.handleListSessions(w, r)
	case path == "/api/sessions/kick" && r.Method == http.MethodPost:
		p.handleKickSession(w, r)
	case path == "/api/logs" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "logs": p.logger.List(200)})
	case path == "/api/logs/clear" && r.Method == http.MethodPost:
		p.logger.Clear()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case path == "/api/settings" && r.Method == http.MethodGet:
		p.handleGetSettings(w, r)
	case path == "/api/settings" && r.Method == http.MethodPost:
		p.handleSaveSettings(w, r)
	case path == "/api/api-key" && r.Method == http.MethodPost:
		p.handleReadonlyAPIKey(w, r)
	case path == "/api/2fa/setup" && r.Method == http.MethodPost:
		p.handle2FASetup(w, r)
	case path == "/api/2fa/enable" && r.Method == http.MethodPost:
		p.handle2FAEnable(w, r)
	case path == "/api/2fa/disable" && r.Method == http.MethodPost:
		p.handle2FADisable(w, r)
	case path == "/api/cert" && r.Method == http.MethodGet:
		p.handleGetCert(w, r)
	case path == "/api/cert/acme" && r.Method == http.MethodPost:
		p.handleIssueACMECert(w, r)
	case path == "/api/cert/upload" && r.Method == http.MethodPost:
		p.handleUploadCert(w, r)
	case path == "/api/cert/path" && r.Method == http.MethodPost:
		p.handleLoadCertPath(w, r)
	case path == "/api/cert/selfsigned" && r.Method == http.MethodPost:
		p.handleResetSelfSignedCert(w, r)
	case path == "/api/backup/export" && r.Method == http.MethodGet:
		p.handleExportBackup(w, r)
	case path == "/api/backup/import" && r.Method == http.MethodPost:
		p.handleImportBackup(w, r)
	case path == "/api/alert" && r.Method == http.MethodGet:
		p.handleGetAlert(w, r)
	case path == "/api/alert" && r.Method == http.MethodPost:
		p.handleSaveAlert(w, r)
	case path == "/api/alert/test" && r.Method == http.MethodPost:
		p.handleTestAlert(w, r)
	case path == "/api/update/check" && r.Method == http.MethodGet:
		p.handleUpdateCheck(w, r)
	case path == "/api/update/apply" && r.Method == http.MethodPost:
		p.handleUpdateApply(w, r)
	case path == "/api/update/apply/status" && r.Method == http.MethodGet:
		p.handleUpdateApplyStatus(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未知接口"})
	}
}

func (p *PanelServer) verifyAuth(r *http.Request) (string, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := ""
	if strings.HasPrefix(hdr, "Bearer ") {
		tok = strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
	}
	if tok == "" {
		if c, err := r.Cookie("aero_session"); err == nil {
			tok = c.Value
		}
	}
	if tok == "" {
		return "", false
	}
	p.cfg.RLock()
	secret := p.cfg.Web.JWTSecret
	p.cfg.RUnlock()
	user, err := atcrypto.VerifySession(secret, tok)
	if err != nil {
		return "", false
	}
	return user, true
}

func (p *PanelServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	if allowed, retrySec := p.loginLimiter.Check(r.RemoteAddr); !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("登录失败次数过多，当前 IP 已临时锁定，请 %d 秒后再试", retrySec),
		})
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	p.cfg.RLock()
	validUser := p.cfg.Web.Username
	validHash := p.cfg.Web.PasswordHash
	secret := p.cfg.Web.JWTSecret
	enableTLS := p.cfg.Web.EnableTLS
	totpEnabled := p.cfg.Web.TOTPEnabled
	p.cfg.RUnlock()

	if req.Username != validUser || !atcrypto.VerifyPassword(req.Password, validHash) {
		locked, lockSec := p.loginLimiter.RecordFailure(r.RemoteAddr)
		if locked {
			p.logger.Warn("auth", "触发防爆破保护，已临时封禁登录 IP (%s) %d 秒", r.RemoteAddr, lockSec)
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"ok":    false,
				"error": fmt.Sprintf("连续输错密码次数过多，已锁定 %d 分钟", lockSec/60),
			})
			return
		}
		p.logger.Warn("auth", "管理后台登录失败: user=%s ip=%s", req.Username, r.RemoteAddr)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "用户名或密码错误"})
		return
	}

	var totpRes totpVerifyResult
	if totpEnabled {
		code := strings.TrimSpace(req.TOTPCode)
		if code == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":          false,
				"require_2fa": true,
				"error":       "请输入 6 位动态验证码或恢复码",
			})
			return
		}
		var err error
		totpRes, err = p.verifyAndConsumeSecondFactor(code, p.now())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "二次验证状态持久化失败"})
			return
		}
		if !totpRes.OK {
			locked, lockSec := p.loginLimiter.RecordFailure(r.RemoteAddr)
			if locked {
				p.logger.Warn("auth", "二次验证连续失败触发防爆破保护，已临时封禁 IP (%s) %d 秒", r.RemoteAddr, lockSec)
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"ok":          false,
					"require_2fa": true,
					"error":       fmt.Sprintf("连续验证失败次数过多，已锁定 %d 分钟", lockSec/60),
				})
				return
			}
			p.logger.Warn("auth", "管理后台二次验证失败: user=%s ip=%s", req.Username, r.RemoteAddr)
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"ok":          false,
				"require_2fa": true,
				"error":       "动态验证码或恢复码无效（或已使用），请重试",
			})
			return
		}
	}
	p.loginLimiter.RecordSuccess(r.RemoteAddr)

	tok := atcrypto.SignSession(secret, validUser, 24*time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name:     "aero_session",
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   enableTLS,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	resp := map[string]any{"ok": true, "token": tok, "username": validUser}
	if totpRes.UsedRecovery {
		p.logger.Warn("auth", "管理员 %s 使用一次性恢复码登录成功 (%s)，剩余 %d 组恢复码", validUser, r.RemoteAddr, totpRes.RecoveryRemaining)
		resp["used_recovery"] = true
		resp["recovery_remaining"] = totpRes.RecoveryRemaining
	} else {
		p.logger.Info("auth", "管理员 %s 登录成功 (%s)", validUser, r.RemoteAddr)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (p *PanelServer) handleLogout(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	enableTLS := p.cfg.Web.EnableTLS
	p.cfg.RUnlock()
	http.SetCookie(w, &http.Cookie{
		Name:     "aero_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   enableTLS,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// pickFeeBaseHash chooses the denominator for the dashboard "fee hashrate" figure.
// The fee worker only mines short 3–10s slices each cycle, so a 24h average
// understates what the pool sees right now. Prefer the 15m average, then realtime,
// then the 24h average.
func pickFeeBaseHash(sum proxy.HashrateSummary, realtime float64) (float64, string) {
	switch {
	case sum.Avg15mHS > 0:
		return sum.Avg15mHS, "15m"
	case sum.RealtimeHS > 0:
		return sum.RealtimeHS, "realtime"
	case realtime > 0:
		return realtime, "realtime"
	case sum.Avg24hHS > 0:
		return sum.Avg24hHS, "24h"
	default:
		return 0, "none"
	}
}

func (p *PanelServer) handleOverview(w http.ResponseWriter, r *http.Request) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	cpuPct, hostMemPct, hostMemUsedMB, hostMemTotalMB := readHostResources()

	p.cfg.RLock()
	rules := make([]config.ForwardRule, len(p.cfg.Rules))
	copy(rules, p.cfg.Rules)
	enabledRules := 0
	for _, rl := range rules {
		if rl.Enabled {
			enabledRules++
		}
	}
	tcfg := p.cfg.Tunnel
	p.cfg.RUnlock()

	ov := p.manager.OverviewStats()
	totalSub := ov.SharesSubmitted
	totalAcc := ov.SharesAccepted
	totalRej := ov.SharesRejected
	totalFeeSub := ov.FeeSharesSub
	totalFeeAcc := ov.FeeSharesAcc
	totalHashrate := ov.TotalHashrateHS
	avgLat := ov.AvgLatencyMs
	rejectReasons := ov.RejectReasons
	ruleStats := p.manager.AllRuleStats()
	var ruleFeeTotal, globalMainShares uint64
	var globalMainWork, globalFeeWork float64
	var feeWindowCollisions int64
	for _, rs := range ruleStats {
		ruleFeeTotal += rs.CustomFeeShares
		globalMainShares += rs.MainSharesSub
		globalMainWork += rs.MainWorkHashes
		globalFeeWork += rs.CustomFeeWorkHashes
		feeWindowCollisions += rs.FeeWindowCollisions
	}
	if ruleFeeTotal > totalFeeSub {
		totalFeeSub = ruleFeeTotal
	}

	hashSummary := p.manager.HashrateSummary(totalHashrate)

	// Configured average fee percent: weighted by active rule hashrate if available,
	// otherwise average across enabled non-transparent rules with configured fees (or all enabled rules).
	var weightedFeeNum, weightedFeeDen float64
	var simpleFeeSum float64
	var simpleFeeCnt, feeEnabledCnt int
	var feeEnabledSum float64
	for _, rl := range rules {
		if !rl.Enabled {
			continue
		}
		rulePct := 0.0
		if config.NormalizeRuleMode(rl.Mode) != "tp" {
			for _, fw := range rl.FeeWallets {
				if fw.Percent > 0 {
					rulePct += fw.Percent
				}
			}
		}
		simpleFeeSum += rulePct
		simpleFeeCnt++
		if rulePct > 0 {
			feeEnabledSum += rulePct
			feeEnabledCnt++
		}
		if rs, ok := ruleStats[rl.ID]; ok && rs.HashrateHS > 0 {
			weightedFeeNum += rs.HashrateHS * rulePct
			weightedFeeDen += rs.HashrateHS
		}
	}
	configuredAvgFeePct := 0.0
	if weightedFeeDen > 0 {
		configuredAvgFeePct = weightedFeeNum / weightedFeeDen
	} else if feeEnabledCnt > 0 {
		configuredAvgFeePct = feeEnabledSum / float64(feeEnabledCnt)
	} else if simpleFeeCnt > 0 {
		configuredAvgFeePct = simpleFeeSum / float64(simpleFeeCnt)
	}

	totalAllShares := globalMainShares + totalFeeSub
	totalAllWork := globalMainWork + globalFeeWork
	actualFeePct := 0.0
	if totalAllWork > 0 {
		// Weight by actual Stratum difficulty work (expected hashes), NOT raw share counts!
		// Pool VarDiff differs by 32x-256x between long-lived primary sessions and short fee windows.
		actualFeePct = globalFeeWork * 100.0 / totalAllWork
	} else if totalAllShares > 0 {
		actualFeePct = float64(totalFeeSub) * 100.0 / float64(totalAllShares)
	}
	avgFeePct := configuredAvgFeePct
	feeSource := "configured"
	// Switch to measured ("actual") once at least one custom fee window has accumulated share work
	// (or when no custom fee is configured and primary shares are flowing).
	if globalFeeWork > 0 || (configuredAvgFeePct == 0 && (totalAllWork > 0 || totalAllShares > 0)) {
		avgFeePct = actualFeePct
		feeSource = "actual"
	} else if totalFeeSub > 0 && totalAllWork == 0 && totalAllShares > 0 {
		avgFeePct = actualFeePct
		feeSource = "actual"
	}
	feeBaseHash, feeBaseSource := pickFeeBaseHash(hashSummary, totalHashrate)
	avgFeeHashrateHS := feeBaseHash * avgFeePct / 100.0
	avgFeeHashrate24hHS := hashSummary.Avg24hHS * avgFeePct / 100.0

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"version":    p.version,
		"metrics":    p.manager.Metrics(),
		"hashrate":   hashSummary,
		"tunnel":     p.tunnel.Status(),
		"node_token": p.buildNodeToken(r),
		"rules":      rules,
		"rule_stats": ruleStats,
		"shares": map[string]any{
			"submitted":                  totalSub,
			"accepted":                   totalAcc,
			"rejected":                   totalRej,
			"fee_total":                  totalFeeSub,
			"fee_accepted":               totalFeeAcc,
			"main_shares_total":          globalMainShares,
			"total_hashrate_hs":          totalHashrate,
			"hashrate_15m_hs":            hashSummary.Avg15mHS,
			"hashrate_24h_hs":            hashSummary.Avg24hHS,
			"avg_fee_percent":            avgFeePct,
			"actual_fee_percent":         actualFeePct,
			"configured_avg_fee_percent": configuredAvgFeePct,
			"fee_source":                 feeSource,
			"avg_fee_hashrate_hs":        avgFeeHashrateHS,
			"avg_fee_hashrate_24h_hs":    avgFeeHashrate24hHS,
			"fee_hashrate_base":          feeBaseSource,
			"fee_window_collisions":      feeWindowCollisions,
			"reject_reasons":             rejectReasons,
			"avg_latency_ms":             avgLat,
		},
		"system": map[string]any{
			"os":                runtime.GOOS,
			"arch":              runtime.GOARCH,
			"goroutines":        runtime.NumGoroutine(),
			"mem_alloc_mb":      float64(mem.Alloc) / 1024 / 1024,
			"host_cpu_percent":  cpuPct,
			"host_mem_percent":  hostMemPct,
			"host_mem_used_mb":  hostMemUsedMB,
			"host_mem_total_mb": hostMemTotalMB,
			"rules_total":       len(rules),
			"rules_enabled":     enabledRules,
			"tunnel_port":       tcfg.Port,
			"tunnel_cipher":     tcfg.Cipher,
			"tunnel_mode":       tcfg.Transport,
			"tunnel_compress":   tcfg.Compress,
		},
	})
}

func (p *PanelServer) handleListRules(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	rules := make([]config.ForwardRule, len(p.cfg.Rules))
	copy(rules, p.cfg.Rules)
	p.cfg.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"rules": rules,
		"stats": p.manager.AllRuleStats(),
	})
}

func (p *PanelServer) handleSaveRule(w http.ResponseWriter, r *http.Request) {
	var req config.ForwardRule
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	if req.ListenPort == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "监听端口无效"})
		return
	}
	if _, _, _, err := config.ParseUpstream(req.PrimaryUpstream, req.PrimaryTLS); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if strings.TrimSpace(req.BackupUpstream) != "" {
		if _, _, _, err := config.ParseUpstream(req.BackupUpstream, req.BackupTLS); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "备用上游: " + err.Error()})
			return
		}
	}
	if req.Name == "" {
		req.Name = fmt.Sprintf("规则-%d", req.ListenPort)
	}
	req.Mode = config.NormalizeRuleMode(req.Mode)
	if req.Currency == "" {
		req.Currency = "BTC"
	}
	if req.Protocol == "" {
		req.Protocol = "auto"
	}
	if req.Mode == "tp" {
		req.Protocol = "tcp"
	}
	if req.Mode == "attp_z" || req.Mode == "attp_tls" {
		req.ExposeInTunnel = true
	}
	if req.CompressLevel <= 0 || req.CompressLevel > 9 {
		req.CompressLevel = 6
	}
	if req.FeeConnectMode != "compatible" {
		req.FeeConnectMode = "efficient"
	}
	if req.FeeEfficientType != "lossless" {
		req.FeeEfficientType = "traditional"
	}
	if req.FeeCycleSec != 0 && (req.FeeCycleSec < 60 || req.FeeCycleSec > 3600) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "分账周期需在 60 ~ 3600 秒之间"})
		return
	}
	totalCustomFee := 0.0
	for i := range req.FeeWallets {
		if req.FeeWallets[i].ID == "" {
			req.FeeWallets[i].ID = "fw-" + atcrypto.GenerateRandomHex(3)
		}
		if req.FeeWallets[i].Percent < 0 || req.FeeWallets[i].Percent > 90 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "单个抽水钱包比例需在 0% ~ 90% 之间"})
			return
		}
		if req.FeeWallets[i].Percent > 0 && strings.TrimSpace(req.FeeWallets[i].Wallet) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "抽水比例大于 0 时，钱包地址不能为空"})
			return
		}
		if strings.TrimSpace(req.FeeWallets[i].PoolAddr) != "" {
			if _, _, _, err := config.ParseUpstream(req.FeeWallets[i].PoolAddr, req.FeeWallets[i].PoolTLS); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "抽水矿池地址无效: " + err.Error()})
				return
			}
		}
		totalCustomFee += req.FeeWallets[i].Percent
	}
	if totalCustomFee > 90 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "自定义抽水总比例不能超过 90%"})
		return
	}
	if req.MaxConnections <= 0 {
		req.MaxConnections = 65535
	}
	if req.IdleTimeoutSec <= 0 {
		req.IdleTimeoutSec = 300
	}

	// Normalize multi-wallet hot-replace rules and legitimate wallet whitelist.
	if len(req.HotReplaceRules) > 0 {
		cleanHR := make([]config.HotReplaceRule, 0, len(req.HotReplaceRules))
		for _, hr := range req.HotReplaceRules {
			w := strings.TrimSpace(hr.Wallet)
			if w == "" {
				continue
			}
			cleanHR = append(cleanHR, config.HotReplaceRule{
				Match:  strings.TrimSpace(hr.Match),
				Wallet: w,
				Worker: strings.TrimSpace(hr.Worker),
			})
		}
		req.HotReplaceRules = cleanHR
		// Avoid stale legacy single-rule values overriding edited multi-rule lists.
		req.HotReplaceMatch = ""
		req.HotReplaceWallet = ""
		req.HotReplaceWorker = ""
	}
	if len(req.HotReplaceWhitelist) > 0 {
		seenWL := make(map[string]struct{}, len(req.HotReplaceWhitelist))
		cleanWL := make([]string, 0, len(req.HotReplaceWhitelist))
		for _, w := range req.HotReplaceWhitelist {
			w = strings.TrimSpace(w)
			if w == "" {
				continue
			}
			key := strings.ToLower(w)
			if _, dup := seenWL[key]; dup {
				continue
			}
			seenWL[key] = struct{}{}
			cleanWL = append(cleanWL, w)
		}
		req.HotReplaceWhitelist = cleanWL
	}

	p.cfg.Lock()
	// Check port conflict with another rule
	for _, existing := range p.cfg.Rules {
		if existing.ListenPort == req.ListenPort && existing.ID != req.ID {
			p.cfg.Unlock()
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": fmt.Sprintf("端口 %d 已被规则 [%s] 占用", req.ListenPort, existing.Name)})
			return
		}
	}
	updated := false
	if req.ID != "" {
		for i := range p.cfg.Rules {
			if p.cfg.Rules[i].ID == req.ID {
				// fee_cycle_sec is intentionally not exposed in the web editor;
				// preserve the server-side value instead of resetting it to 0.
				if req.FeeCycleSec == 0 {
					req.FeeCycleSec = p.cfg.Rules[i].FeeCycleSec
				}
				p.cfg.Rules[i] = req
				updated = true
				break
			}
		}
	}
	if !updated {
		// Always generate a server-side safe ID on creation to prevent ID injection/XSS.
		req.ID = "r-" + atcrypto.GenerateRandomHex(4)
		p.cfg.Rules = append(p.cfg.Rules, req)
	}
	p.cfg.Unlock()

	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	p.manager.SyncRules()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rule": req})
}

func (p *PanelServer) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少规则 ID"})
		return
	}
	p.cfg.Lock()
	next := make([]config.ForwardRule, 0, len(p.cfg.Rules))
	for _, rl := range p.cfg.Rules {
		if rl.ID != req.ID {
			next = append(next, rl)
		}
	}
	p.cfg.Rules = next
	p.cfg.Unlock()

	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	p.manager.SyncRules()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *PanelServer) handleToggleRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil || req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	p.cfg.Lock()
	for i := range p.cfg.Rules {
		if p.cfg.Rules[i].ID == req.ID {
			p.cfg.Rules[i].Enabled = req.Enabled
			break
		}
	}
	p.cfg.Unlock()
	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	p.manager.SyncRules()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (p *PanelServer) handleProbeUpstream(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Upstream string `json:"upstream"`
		TLS      bool   `json:"tls"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	rttMs, addr, err := proxy.ProbeUpstream(req.Upstream, req.TLS)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "addr": addr, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "addr": addr, "rtt_ms": rttMs})
}

func (p *PanelServer) handleExportRules(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	rules := make([]config.ForwardRule, len(p.cfg.Rules))
	copy(rules, p.cfg.Rules)
	p.cfg.RUnlock()

	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="aerotunnel-rules.csv"`)
		// UTF-8 BOM for clean Excel display on Windows
		_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"name", "listen_port", "currency", "mode", "primary_upstream", "primary_tls", "backup_upstream", "backup_tls", "max_connections", "enabled"})
		for _, rl := range rules {
			_ = cw.Write([]string{
				rl.Name,
				strconv.Itoa(int(rl.ListenPort)),
				rl.Currency,
				config.NormalizeRuleMode(rl.Mode),
				rl.PrimaryUpstream,
				strconv.FormatBool(rl.PrimaryTLS),
				rl.BackupUpstream,
				strconv.FormatBool(rl.BackupTLS),
				strconv.Itoa(rl.MaxConnections),
				strconv.FormatBool(rl.Enabled),
			})
		}
		cw.Flush()
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="aerotunnel-rules.json"`)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rules)
}

func (p *PanelServer) handleImportRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Format  string `json:"format"` // "json" or "csv"
		Content string `json:"content"`
		Replace bool   `json:"replace"` // true replaces all rules; false merges by port
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	content := strings.TrimSpace(strings.TrimPrefix(req.Content, "\uFEFF"))
	if content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "导入内容不能为空"})
		return
	}

	var incoming []config.ForwardRule
	if strings.EqualFold(req.Format, "csv") || (!strings.HasPrefix(content, "[") && !strings.HasPrefix(content, "{")) {
		cr := csv.NewReader(strings.NewReader(content))
		cr.FieldsPerRecord = -1
		rows, err := cr.ReadAll()
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "CSV 解析失败: " + err.Error()})
			return
		}
		for i, row := range rows {
			if len(row) < 5 {
				continue
			}
			// Skip header row
			if i == 0 && strings.EqualFold(strings.TrimSpace(row[0]), "name") {
				continue
			}
			portNum, err := strconv.Atoi(strings.TrimSpace(row[1]))
			if err != nil || portNum < 1 || portNum > 65535 {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("第 %d 行端口无效: %s", i+1, row[1])})
				return
			}
			rl := config.ForwardRule{
				Name:            strings.TrimSpace(row[0]),
				ListenPort:      uint16(portNum),
				Currency:        strings.ToUpper(strings.TrimSpace(row[2])),
				Mode:            config.NormalizeRuleMode(row[3]),
				PrimaryUpstream: strings.TrimSpace(row[4]),
				Enabled:         true,
				ExposeInTunnel:  true,
				MaxConnections:  65535,
				IdleTimeoutSec:  300,
				StallTimeoutSec: 30,
			}
			if len(row) > 5 {
				rl.PrimaryTLS = strings.EqualFold(strings.TrimSpace(row[5]), "true") || strings.TrimSpace(row[5]) == "1"
			}
			if len(row) > 6 {
				rl.BackupUpstream = strings.TrimSpace(row[6])
			}
			if len(row) > 7 {
				rl.BackupTLS = strings.EqualFold(strings.TrimSpace(row[7]), "true") || strings.TrimSpace(row[7]) == "1"
			}
			if len(row) > 8 {
				if mc, err := strconv.Atoi(strings.TrimSpace(row[8])); err == nil && mc > 0 {
					rl.MaxConnections = mc
				}
			}
			if len(row) > 9 {
				v := strings.TrimSpace(row[9])
				if v != "" {
					rl.Enabled = strings.EqualFold(v, "true") || v == "1"
				}
			}
			incoming = append(incoming, rl)
		}
	} else {
		if err := json.Unmarshal([]byte(content), &incoming); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "JSON 解析失败: " + err.Error()})
			return
		}
	}

	if len(incoming) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "未解析到有效规则"})
		return
	}

	// Normalize and validate all incoming rules
	seenPort := make(map[uint16]bool, len(incoming))
	for i := range incoming {
		rl := &incoming[i]
		if rl.ListenPort == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("第 %d 条规则端口无效", i+1)})
			return
		}
		if seenPort[rl.ListenPort] {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("导入文件中存在重复端口 %d", rl.ListenPort)})
			return
		}
		seenPort[rl.ListenPort] = true
		if _, _, _, err := config.ParseUpstream(rl.PrimaryUpstream, rl.PrimaryTLS); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("端口 %d 主矿池无效: %v", rl.ListenPort, err)})
			return
		}
		if rl.BackupUpstream != "" {
			if _, _, _, err := config.ParseUpstream(rl.BackupUpstream, rl.BackupTLS); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("端口 %d 备用矿池无效: %v", rl.ListenPort, err)})
				return
			}
		}
		rl.ID = "r-" + atcrypto.GenerateRandomHex(4)
		rl.Mode = config.NormalizeRuleMode(rl.Mode)
		if rl.Name == "" {
			rl.Name = fmt.Sprintf("规则-%d", rl.ListenPort)
		}
		if rl.Currency == "" {
			rl.Currency = "BTC"
		}
		if rl.Protocol == "" {
			rl.Protocol = "auto"
		}
		if rl.MaxConnections <= 0 {
			rl.MaxConnections = 65535
		}
		if rl.IdleTimeoutSec <= 0 {
			rl.IdleTimeoutSec = 300
		}
		if rl.CompressLevel <= 0 || rl.CompressLevel > 9 {
			rl.CompressLevel = 6
		}
		if rl.FeeConnectMode != "compatible" {
			rl.FeeConnectMode = "efficient"
		}
		if rl.FeeEfficientType != "lossless" {
			rl.FeeEfficientType = "traditional"
		}
	}

	p.cfg.Lock()
	if req.Replace {
		p.cfg.Rules = incoming
	} else {
		// Merge: update existing rule on same ListenPort, append new ports
		portIdx := make(map[uint16]int, len(p.cfg.Rules))
		for i, existing := range p.cfg.Rules {
			portIdx[existing.ListenPort] = i
		}
		for _, rl := range incoming {
			if idx, ok := portIdx[rl.ListenPort]; ok {
				rl.ID = p.cfg.Rules[idx].ID
				p.cfg.Rules[idx] = rl
			} else {
				portIdx[rl.ListenPort] = len(p.cfg.Rules)
				p.cfg.Rules = append(p.cfg.Rules, rl)
			}
		}
	}
	total := len(p.cfg.Rules)
	p.cfg.Unlock()

	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	p.manager.SyncRules()
	p.logger.Info("admin", "批量导入 %d 条转发规则成功（当前共 %d 条，replace=%v）", len(incoming), total, req.Replace)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "imported": len(incoming), "total": total})
}

func (p *PanelServer) buildNodeToken(r *http.Request) string {
	p.cfg.RLock()
	tcfg := p.cfg.Tunnel
	rules := make([]config.ForwardRule, len(p.cfg.Rules))
	copy(rules, p.cfg.Rules)
	p.cfg.RUnlock()

	host := strings.TrimSpace(tcfg.PublicHost)
	if host == "" {
		h, _, err := net.SplitHostPort(r.Host)
		if err == nil && h != "" {
			host = h
		} else {
			host = r.Host
		}
	}

	ports := make([]token.PortHint, 0)
	for _, rl := range rules {
		mode := config.NormalizeRuleMode(rl.Mode)
		if rl.Enabled && (rl.ExposeInTunnel || mode == "attp_z" || mode == "attp_tls") {
			ports = append(ports, token.PortHint{
				Name:       rl.Name,
				RemotePort: rl.ListenPort,
				LocalPort:  rl.ListenPort,
				Protocol:   mode,
			})
		}
	}

	nt := token.NodeToken{
		Version:       1,
		Title:         tcfg.Title,
		ServerAddr:    net.JoinHostPort(host, fmt.Sprintf("%d", tcfg.Port)),
		BackupServer:  strings.TrimSpace(tcfg.BackupServer),
		PSK:           tcfg.PSK,
		Cipher:        tcfg.Cipher,
		Transport:     tcfg.Transport,
		SNI:           tcfg.SNI,
		ObfsPadding:   tcfg.ObfsPadding,
		Compress:      tcfg.Compress,
		CompressLevel: tcfg.CompressLevel,
		Mux:           true,
		Ports:         ports,
	}
	encoded, _ := token.Encode(nt)
	return encoded
}

func (p *PanelServer) handleGetTunnel(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	tcfg := p.cfg.Tunnel
	p.cfg.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"config":     tcfg,
		"status":     p.tunnel.Status(),
		"node_token": p.buildNodeToken(r),
	})
}

func (p *PanelServer) handleSaveTunnel(w http.ResponseWriter, r *http.Request) {
	var req config.TunnelServerConfig
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	if req.Port == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "隧道端口无效"})
		return
	}
	if req.Bind == "" {
		req.Bind = "0.0.0.0"
	}
	if req.Cipher != "aes-128-gcm" {
		req.Cipher = "aes-256-gcm"
	}
	if req.Transport != "tls" {
		req.Transport = "tcp"
	}
	if req.CompressLevel <= 0 || req.CompressLevel > 9 {
		req.CompressLevel = 6
	}
	p.cfg.Lock()
	if strings.TrimSpace(req.PSK) == "" {
		req.PSK = p.cfg.Tunnel.PSK
	}
	p.cfg.Tunnel = req
	p.cfg.Unlock()

	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	err := p.tunnel.Restart()
	resp := map[string]any{
		"ok":         err == nil,
		"config":     req,
		"status":     p.tunnel.Status(),
		"node_token": p.buildNodeToken(r),
	}
	if err != nil {
		resp["error"] = "配置已保存，但重启隧道监听失败: " + err.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (p *PanelServer) handleRegenPSK(w http.ResponseWriter, r *http.Request) {
	newPSK := atcrypto.GeneratePSK()
	p.cfg.Lock()
	p.cfg.Tunnel.PSK = newPSK
	p.cfg.Unlock()
	_ = p.cfg.Save()
	p.logger.Info("tunnel", "管理员已重新生成隧道 PSK 密钥")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"psk":        newPSK,
		"node_token": p.buildNodeToken(r),
	})
}

func (p *PanelServer) handleGetFeePresets(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	presets := make([]config.FeePreset, len(p.cfg.FeePresets))
	copy(presets, p.cfg.FeePresets)
	p.cfg.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "presets": presets})
}

func (p *PanelServer) handleSaveFeePresets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Presets []config.FeePreset `json:"presets"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	for i := range req.Presets {
		req.Presets[i].Currency = strings.ToUpper(strings.TrimSpace(req.Presets[i].Currency))
		req.Presets[i].Wallet = strings.TrimSpace(req.Presets[i].Wallet)
		req.Presets[i].Worker = strings.TrimSpace(req.Presets[i].Worker)
		req.Presets[i].PoolAddr = strings.TrimSpace(req.Presets[i].PoolAddr)
		if req.Presets[i].PoolAddr != "" {
			if _, _, _, err := config.ParseUpstream(req.Presets[i].PoolAddr, req.Presets[i].PoolTLS); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "预设矿池地址无效: " + err.Error()})
				return
			}
		}
	}
	p.cfg.Lock()
	p.cfg.FeePresets = req.Presets
	p.cfg.Unlock()
	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "presets": req.Presets})
}

func (p *PanelServer) handleListSessions(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(qv.Get("page")))
	pageSize, _ := strconv.Atoi(strings.TrimSpace(qv.Get("page_size")))
	res := p.manager.QuerySessions(proxy.SessionQuery{
		RuleID:   qv.Get("rule_id"),
		Query:    qv.Get("q"),
		Page:     page,
		PageSize: pageSize,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"sessions":  res.Sessions,
		"total":     res.Total,
		"page":      res.Page,
		"page_size": res.PageSize,
		"has_more":  res.HasMore,
	})
}

func (p *PanelServer) handleKickSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少会话 ID"})
		return
	}
	ok := p.manager.KickSession(req.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok})
}

func (p *PanelServer) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	wcfg := p.cfg.Web
	p.cfg.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true,
		"settings": map[string]any{
			"port":       wcfg.Port,
			"enable_tls": wcfg.EnableTLS,
			"base_path":  wcfg.BasePath,
			"username":   wcfg.Username,

			"api_readonly_enabled": wcfg.APIReadonlyEnabled,
			"api_readonly_hint":    wcfg.APIReadonlyHint,
			"api_readonly_ips":     wcfg.APIReadonlyIPs,

			"totp_enabled":            wcfg.TOTPEnabled,
			"totp_recovery_remaining": len(wcfg.TOTPRecoveryHashes),
		},
	})
}

func (p *PanelServer) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port        uint16 `json:"port"`
		EnableTLS   bool   `json:"enable_tls"`
		BasePath    string `json:"base_path"`
		Username    string `json:"username"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	p.cfg.Lock()
	restartNeeded := false
	if req.Port > 0 && req.Port != p.cfg.Web.Port {
		p.cfg.Web.Port = req.Port
		restartNeeded = true
	}
	if req.EnableTLS != p.cfg.Web.EnableTLS {
		p.cfg.Web.EnableTLS = req.EnableTLS
		restartNeeded = true
	}
	if strings.TrimSpace(req.BasePath) != "" {
		p.cfg.Web.BasePath = config.NormalizeBasePath(req.BasePath)
	}
	if strings.TrimSpace(req.Username) != "" {
		p.cfg.Web.Username = strings.TrimSpace(req.Username)
	}
	if strings.TrimSpace(req.NewPassword) != "" {
		if len(req.NewPassword) < 6 {
			p.cfg.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "新密码长度至少 6 位"})
			return
		}
		p.cfg.Web.PasswordHash = atcrypto.HashPassword(req.NewPassword)
		p.cfg.Web.JWTSecret = atcrypto.GenerateRandomHex(32)
	}
	basePath := p.cfg.Web.BasePath
	p.cfg.Unlock()

	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	p.logger.Info("settings", "系统后台设置已更新 (base_path=%s, restart_needed=%v)", basePath, restartNeeded)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"restart_needed": restartNeeded,
		"base_path":      basePath,
	})
}

func (p *PanelServer) handleReadonlyAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action  string `json:"action"` // "generate" | "revoke" | "save"
		Enabled bool   `json:"enabled"`
		IPs     string `json:"ips"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}

	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "generate":
		key, hash, hint := newReadonlyAPIKey()
		p.cfg.Lock()
		p.cfg.Web.APIReadonlyHash = hash
		p.cfg.Web.APIReadonlyHint = hint
		p.cfg.Web.APIReadonlyEnabled = true
		if strings.TrimSpace(req.IPs) != "" {
			p.cfg.Web.APIReadonlyIPs = strings.TrimSpace(req.IPs)
		}
		ips := p.cfg.Web.APIReadonlyIPs
		p.cfg.Unlock()
		if err := p.cfg.Save(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		p.logger.Info("api", "已生成只读 API 密钥: hint=%s ips=%q", hint, ips)
		// The plaintext key is returned exactly once and never stored.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "key": key, "hint": hint})
	case "revoke":
		p.cfg.Lock()
		p.cfg.Web.APIReadonlyHash = ""
		p.cfg.Web.APIReadonlyHint = ""
		p.cfg.Web.APIReadonlyEnabled = false
		p.cfg.Unlock()
		if err := p.cfg.Save(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		p.logger.Info("api", "已吊销只读 API 密钥")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case "save":
		p.cfg.Lock()
		if p.cfg.Web.APIReadonlyHash != "" {
			p.cfg.Web.APIReadonlyEnabled = req.Enabled
		} else {
			p.cfg.Web.APIReadonlyEnabled = false
		}
		p.cfg.Web.APIReadonlyIPs = strings.TrimSpace(req.IPs)
		enabled := p.cfg.Web.APIReadonlyEnabled
		p.cfg.Unlock()
		if err := p.cfg.Save(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		p.logger.Info("api", "只读 API 配置已更新 (enabled=%v)", enabled)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": enabled})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "未知操作"})
	}
}

func (p *PanelServer) handleGetCert(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	wcfg := p.cfg.Web
	p.cfg.RUnlock()
	httpPort := wcfg.ACMEHTTPPort
	if httpPort == 0 {
		httpPort = 80
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"cert": p.certHolder.Inspect(),
		"config": map[string]any{
			"cert_file":       wcfg.CertFile,
			"key_file":        wcfg.KeyFile,
			"acme_auto_renew": wcfg.ACMEAutoRenew,
			"acme_domains":    wcfg.ACMEDomains,
			"acme_email":      wcfg.ACMEEmail,
			"acme_http_port":  httpPort,
		},
	})
}

func (p *PanelServer) handleIssueACMECert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Domains   string `json:"domains"`
		Email     string `json:"email"`
		HTTPPort  uint16 `json:"http_port"`
		AutoRenew bool   `json:"auto_renew"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	domains := strings.TrimSpace(req.Domains)
	if domains == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请填写域名或公网 IP 地址"})
		return
	}
	if req.HTTPPort == 0 {
		req.HTTPPort = 80
	}

	p.acmeMu.Lock()
	defer p.acmeMu.Unlock()

	certPath := filepath.Join(p.dataDir, "server.crt")
	keyPath := filepath.Join(p.dataDir, "server.key")
	acctPath := filepath.Join(p.dataDir, "acme-account.key")

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()

	p.logger.Info("ssl", "开始申请 Let's Encrypt 免费权威证书: %s (HTTP-%d)", domains, req.HTTPPort)
	newCert, err := atcrypto.IssueACMECert(ctx, atcrypto.ACMEIssueOptions{
		DomainsOrIPs:   []string{domains},
		Email:          strings.TrimSpace(req.Email),
		HTTPPort:       req.HTTPPort,
		AccountKeyPath: acctPath,
		CertOutPath:    certPath,
		KeyOutPath:     keyPath,
	})
	if err != nil {
		p.logger.Error("ssl", "ACME 证书签发失败 (%s): %v", domains, err)
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	p.certHolder.Set(newCert)
	p.cfg.Lock()
	p.cfg.Web.CertFile = certPath
	p.cfg.Web.KeyFile = keyPath
	p.cfg.Web.ACMEDomains = domains
	p.cfg.Web.ACMEEmail = strings.TrimSpace(req.Email)
	p.cfg.Web.ACMEHTTPPort = req.HTTPPort
	p.cfg.Web.ACMEAutoRenew = req.AutoRenew
	p.cfg.Unlock()
	_ = p.cfg.Save()

	info := p.certHolder.Inspect()
	p.logger.Info("ssl", "Let's Encrypt 证书签发并热加载成功！签发机构=%s, 有效期至=%s", info.Issuer, info.NotAfter)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cert": info})
}

func (p *PanelServer) handleUploadCert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CertPEM string `json:"cert_pem"`
		KeyPEM  string `json:"key_pem"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	certPEM := strings.TrimSpace(req.CertPEM)
	keyPEM := strings.TrimSpace(req.KeyPEM)
	if certPEM == "" || keyPEM == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "证书 PEM 与私钥 PEM 均不能为空"})
		return
	}
	newCert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "证书与私钥校验失败: " + err.Error()})
		return
	}

	certPath := filepath.Join(p.dataDir, "server.crt")
	keyPath := filepath.Join(p.dataDir, "server.key")
	_ = os.MkdirAll(p.dataDir, 0o755)
	if err := os.WriteFile(certPath, []byte(certPEM+"\n"), 0o644); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := os.WriteFile(keyPath, []byte(keyPEM+"\n"), 0o600); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	p.certHolder.Set(newCert)
	p.cfg.Lock()
	p.cfg.Web.CertFile = certPath
	p.cfg.Web.KeyFile = keyPath
	p.cfg.Web.ACMEAutoRenew = false
	p.cfg.Unlock()
	_ = p.cfg.Save()

	info := p.certHolder.Inspect()
	p.logger.Info("ssl", "已热加载自定义 PEM 证书 (Subject=%s, Issuer=%s)", info.Subject, info.Issuer)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cert": info})
}

func (p *PanelServer) handleLoadCertPath(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CertFile string `json:"cert_file"`
		KeyFile  string `json:"key_file"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	cf := strings.TrimSpace(req.CertFile)
	kf := strings.TrimSpace(req.KeyFile)
	if cf == "" || kf == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "证书路径与私钥路径均不能为空"})
		return
	}
	newCert, err := tls.LoadX509KeyPair(cf, kf)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "加载服务器证书失败: " + err.Error()})
		return
	}

	p.certHolder.Set(newCert)
	p.cfg.Lock()
	p.cfg.Web.CertFile = cf
	p.cfg.Web.KeyFile = kf
	p.cfg.Unlock()
	_ = p.cfg.Save()

	info := p.certHolder.Inspect()
	p.logger.Info("ssl", "已热加载服务器本地证书 (%s, Subject=%s)", cf, info.Subject)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cert": info})
}

func (p *PanelServer) handleResetSelfSignedCert(w http.ResponseWriter, r *http.Request) {
	certPath := filepath.Join(p.dataDir, "server.crt")
	keyPath := filepath.Join(p.dataDir, "server.key")
	_ = os.Remove(certPath)
	_ = os.Remove(keyPath)
	p.cfg.RLock()
	host := p.cfg.Tunnel.PublicHost
	p.cfg.RUnlock()

	newCert, err := atcrypto.EnsureSelfSignedCert(certPath, keyPath, host)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	p.certHolder.Set(newCert)
	p.cfg.Lock()
	p.cfg.Web.CertFile = certPath
	p.cfg.Web.KeyFile = keyPath
	p.cfg.Web.ACMEAutoRenew = false
	p.cfg.Unlock()
	_ = p.cfg.Save()

	info := p.certHolder.Inspect()
	p.logger.Info("ssl", "已重置为内置自签名证书并热加载")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cert": info})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
