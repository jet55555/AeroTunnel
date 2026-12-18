package server

import (
	"net/http"
	"strings"
	"time"

	atcrypto "aerotunnel/internal/crypto"
)

const totpSetupTTL = 10 * time.Minute

func (p *PanelServer) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

type totpVerifyResult struct {
	OK                bool
	UsedRecovery      bool
	RecoveryRemaining int
}

// verifyAndConsumeSecondFactor checks a TOTP 6-digit code (with ±1 window and anti-replay)
// or a one-time SHA-256 recovery code, updating and persisting server config on match.
func (p *PanelServer) verifyAndConsumeSecondFactor(code string, now time.Time) (totpVerifyResult, error) {
	p.totpMu.Lock()
	defer p.totpMu.Unlock()

	p.cfg.RLock()
	enabled := p.cfg.Web.TOTPEnabled
	secret := p.cfg.Web.TOTPSecret
	lastStep := p.cfg.Web.TOTPLastStep
	hashes := append([]string(nil), p.cfg.Web.TOTPRecoveryHashes...)
	p.cfg.RUnlock()

	if !enabled || secret == "" {
		return totpVerifyResult{OK: true}, nil
	}

	if matchedStep, ok := atcrypto.VerifyTOTP(secret, code, now, atcrypto.DefaultTOTPSkew, lastStep); ok {
		p.cfg.Lock()
		p.cfg.Web.TOTPLastStep = matchedStep
		rem := len(p.cfg.Web.TOTPRecoveryHashes)
		p.cfg.Unlock()
		if err := p.cfg.Save(); err != nil {
			return totpVerifyResult{}, err
		}
		return totpVerifyResult{OK: true, RecoveryRemaining: rem}, nil
	}

	if remaining, ok := atcrypto.ConsumeRecoveryCode(code, hashes); ok {
		p.cfg.Lock()
		p.cfg.Web.TOTPRecoveryHashes = remaining
		p.cfg.Unlock()
		if err := p.cfg.Save(); err != nil {
			return totpVerifyResult{}, err
		}
		return totpVerifyResult{OK: true, UsedRecovery: true, RecoveryRemaining: len(remaining)}, nil
	}

	return totpVerifyResult{OK: false}, nil
}

func (p *PanelServer) handle2FASetup(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	enabled := p.cfg.Web.TOTPEnabled
	username := p.cfg.Web.Username
	p.cfg.RUnlock()

	if enabled {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": "二次验证已启用，如需重新绑定请先关闭当前 2FA",
		})
		return
	}

	secret, err := atcrypto.GenerateTOTPSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	uri := atcrypto.FormatOTPAuthURI("AeroTunnel", username, secret)
	svg, err := atcrypto.RenderQRSVG(uri)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "生成离线二维码失败: " + err.Error()})
		return
	}

	p.totpMu.Lock()
	p.pendingTOTPSecret = secret
	p.pendingTOTPExp = p.now().Add(totpSetupTTL)
	p.totpMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"secret":         secret,
		"otpauth_uri":    uri,
		"qr_svg":         svg,
		"expires_in_sec": int(totpSetupTTL.Seconds()),
	})
}

func (p *PanelServer) handle2FAEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}

	p.cfg.RLock()
	enabled := p.cfg.Web.TOTPEnabled
	passHash := p.cfg.Web.PasswordHash
	p.cfg.RUnlock()

	if enabled {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "二次验证已处于启用状态"})
		return
	}
	if !atcrypto.VerifyPassword(req.Password, passHash) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "当前管理员密码错误"})
		return
	}

	p.totpMu.Lock()
	defer p.totpMu.Unlock()

	now := p.now()
	if p.pendingTOTPSecret == "" || now.After(p.pendingTOTPExp) {
		p.pendingTOTPSecret = ""
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "绑定二维码已过期，请重新点击开启并扫码"})
		return
	}
	matchedStep, ok := atcrypto.VerifyTOTP(p.pendingTOTPSecret, req.Code, now, atcrypto.DefaultTOTPSkew, 0)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "动态验证码无效，请核对 6 位数字或检查设备时间"})
		return
	}

	plainCodes, hashes, err := atcrypto.GenerateRecoveryCodes(atcrypto.DefaultRecoveryCodeCount)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	p.cfg.Lock()
	p.cfg.Web.TOTPEnabled = true
	p.cfg.Web.TOTPSecret = p.pendingTOTPSecret
	p.cfg.Web.TOTPRecoveryHashes = hashes
	p.cfg.Web.TOTPLastStep = matchedStep
	p.cfg.Unlock()
	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存 2FA 配置失败: " + err.Error()})
		return
	}
	p.pendingTOTPSecret = ""
	p.pendingTOTPExp = time.Time{}

	p.logger.Info("auth", "管理员已启用二次验证 (2FA / TOTP)，已签发 %d 组一次性恢复码", len(plainCodes))
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"recovery_codes":     plainCodes,
		"recovery_remaining": len(hashes),
	})
}

func (p *PanelServer) handle2FADisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}

	p.cfg.RLock()
	enabled := p.cfg.Web.TOTPEnabled
	passHash := p.cfg.Web.PasswordHash
	secret := p.cfg.Web.TOTPSecret
	lastStep := p.cfg.Web.TOTPLastStep
	hashes := append([]string(nil), p.cfg.Web.TOTPRecoveryHashes...)
	p.cfg.RUnlock()

	if !enabled {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "当前未启用二次验证"})
		return
	}
	if !atcrypto.VerifyPassword(req.Password, passHash) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "当前管理员密码错误"})
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请输入当前 6 位动态码或一次性恢复码"})
		return
	}

	p.totpMu.Lock()
	defer p.totpMu.Unlock()

	_, totpOK := atcrypto.VerifyTOTP(secret, code, p.now(), atcrypto.DefaultTOTPSkew, lastStep)
	_, recOK := atcrypto.ConsumeRecoveryCode(code, hashes)
	if !totpOK && !recOK {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "动态验证码或恢复码无效（或已使用）"})
		return
	}

	p.cfg.Lock()
	p.cfg.Web.TOTPEnabled = false
	p.cfg.Web.TOTPSecret = ""
	p.cfg.Web.TOTPRecoveryHashes = nil
	p.cfg.Web.TOTPLastStep = 0
	p.cfg.Unlock()
	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "保存配置失败: " + err.Error()})
		return
	}
	p.pendingTOTPSecret = ""
	p.pendingTOTPExp = time.Time{}

	p.logger.Warn("auth", "管理员已关闭二次验证 (2FA / TOTP)")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
