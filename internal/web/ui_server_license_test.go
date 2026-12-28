package web

import (
	"strings"
	"testing"
)

func TestServerLicenseActivationPanelContract(t *testing.T) {
	html := string(ServerHTML)
	for _, want := range []string{
		`id="licenseBtn"`,
		`id="licenseBanner"`,
		`id="licenseBannerText"`,
		`id="licenseModal"`,
		`id="licenseInstallId"`,
		`id="licenseCodeInput"`,
		`id="licenseActivateBtn"`,
		`id="licenseCopyInstallBtn"`,
		`assets/server_license.js?v=2.0.0-license1`,
		`if (window.AeroLicense) window.AeroLicense.refresh();`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("server.html missing license contract %q", want)
		}
	}
	js := string(ServerLicenseJS)
	for _, want := range []string{
		`/api/license/status`,
		`/api/license/activate`,
		`window.AeroLicense`,
		`矿场管理授权`,
		`安装码`,
		`授权码`,
		`未激活`,
		`宽限期`,
		`已过期`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("server_license.js missing license contract %q", want)
		}
	}
	for _, forbidden := range []string{"eval(", "document.write("} {
		if strings.Contains(js, forbidden) {
			t.Errorf("server_license.js contains unsafe construct %q", forbidden)
		}
	}
}
