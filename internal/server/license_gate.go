package server

import (
	"errors"
	"net/http"

	"aerotunnel/internal/license"
)

const (
	featureFleetASIC = license.FeatureFleetASIC
	featureFleetGPU  = license.FeatureFleetGPU
)

func licenseFeatureLabel(feature string) string {
	switch feature {
	case featureFleetASIC:
		return "矿场群控（ASIC）"
	case featureFleetGPU:
		return "Windows GPU 主机群控"
	default:
		return feature
	}
}

// checkLicenseFeature returns whether the feature is allowed. A nil manager is
// treated as unrestricted for unit tests/legacy wiring; production main always
// attaches a real manager.
func checkLicenseFeature(m *license.Manager, feature string) (bool, string, string) {
	if m == nil {
		return true, "", ""
	}
	st := m.Status()
	if !st.Active {
		code := "license_required"
		switch st.State {
		case license.StateExpired:
			code = "license_expired"
		case license.StateInstallMismatch:
			code = "license_install_mismatch"
		case license.StateInvalid:
			code = "license_invalid"
		}
		msg := st.Message
		if msg == "" {
			msg = "服务端矿场管理尚未授权，请在管理后台激活授权码"
		}
		return false, code, msg
	}
	if !st.HasFeature(feature) {
		return false, "license_feature_required", "当前授权不包含" + licenseFeatureLabel(feature) + "功能"
	}
	return true, "", ""
}

func (h *FleetControlHub) SetLicenseManager(m *license.Manager) {
	if h == nil {
		return
	}
	h.licenseMu.Lock()
	h.licenseMgr = m
	h.licenseMu.Unlock()
}

func (h *FleetControlHub) licenseManager() *license.Manager {
	if h == nil {
		return nil
	}
	h.licenseMu.RLock()
	defer h.licenseMu.RUnlock()
	return h.licenseMgr
}

func (h *GPUControlHub) SetLicenseManager(m *license.Manager) {
	if h == nil {
		return
	}
	h.licenseMu.Lock()
	h.licenseMgr = m
	h.licenseMu.Unlock()
}

func (h *GPUControlHub) licenseManager() *license.Manager {
	if h == nil {
		return nil
	}
	h.licenseMu.RLock()
	defer h.licenseMu.RUnlock()
	return h.licenseMgr
}

func (p *PanelServer) SetLicenseManager(m *license.Manager) {
	if p == nil {
		return
	}
	p.licenseMu.Lock()
	p.licenseMgr = m
	p.licenseMu.Unlock()
}

func (p *PanelServer) licenseManager() *license.Manager {
	if p == nil {
		return nil
	}
	p.licenseMu.RLock()
	defer p.licenseMu.RUnlock()
	return p.licenseMgr
}

func (p *PanelServer) requireFeatureLicense(w http.ResponseWriter, feature string) bool {
	ok, code, msg := checkLicenseFeature(p.licenseManager(), feature)
	if ok {
		return true
	}
	writeJSON(w, http.StatusForbidden, map[string]any{
		"ok": false, "code": code, "error_code": code, "error": msg,
	})
	return false
}

func (p *PanelServer) handleLicenseStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
		return
	}
	m := p.licenseManager()
	if m == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "授权模块未初始化"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": m.Status()})
}

func (p *PanelServer) handleLicenseActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "请求方法不允许"})
		return
	}
	m := p.licenseManager()
	if m == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "授权模块未初始化"})
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	st, err := m.Activate(req.Code)
	if err != nil {
		if errors.Is(err, license.ErrInvalidFormat) || errors.Is(err, license.ErrInvalidSignature) || errors.Is(err, license.ErrInvalidClaims) {
			// keep detailed message from Activate
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "status": st})
		return
	}
	if p.logger != nil {
		p.logger.Info("license", "授权已激活: 客户=%s 版本=%s 功能=%v 试用=%v 托管=%v", st.Customer, st.Edition, st.Features, st.Trial, st.Managed)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": st})
}
