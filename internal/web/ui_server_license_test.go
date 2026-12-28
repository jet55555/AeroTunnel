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
		`id="licensePaymentQR"`,
		`src="assets/license_payment_qr.png"`,
		`id="licenseUsdtAddress"`,
		`id="licenseCopyUsdtAddrBtn"`,
		`id="licenseQQText"`,
		`id="licenseCopyQQBtn"`,
		`id="licenseQQLink"`,
		`TG8ejnv4Uifz5NXfMnap33r2hJ8FjXEjYy`,
		`3440413`,
		`USDT-TRC20`,
		`购买 / 续费 / 升级`,
		`人工收款 · 人工发码`,
		`仅支持 TRC20 网络 USDT`,
		`assets/server_license.js?v=2.0.0-license2`,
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
		`licenseCopyUsdtAddrBtn`,
		`licenseCopyQQBtn`,
		`USDT-TRC20 地址已复制`,
		`复制失败，请手动选择复制`,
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
