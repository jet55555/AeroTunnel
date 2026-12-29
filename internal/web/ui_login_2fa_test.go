package web

import (
	"strings"
	"testing"
)

func TestLogin2FAStableDuringBackground401StaticContract(t *testing.T) {
	html := string(ServerHTML)
	for _, want := range []string{
		`id="login2FAWrap"`,
		`id="loginTOTP"`,
		`const alreadyOnLogin = !loginEl.classList.contains('hidden') && appEl.classList.contains('hidden');`,
		`if (alreadyOnLogin) return;`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("server.html missing 2FA stability marker %q", want)
		}
	}

	gpu := string(ServerGPUControlJS)
	for _, want := range []string{
		`function pollTrackedOp() {`,
		`var app = $('appView');`,
		`if (!app || app.classList.contains('hidden')) return;`,
		`if (app && !app.classList.contains('hidden') && tab && !tab.classList.contains('hidden') && !document.hidden && !isModalOpen() && !isEditingRoot()) refresh({ silent: true });`,
		`var initialApp = $('appView');`,
		`if (initialApp && !initialApp.classList.contains('hidden') && initialTab && !initialTab.classList.contains('hidden')) refresh({ silent: true });`,
	} {
		if !strings.Contains(gpu, want) {
			t.Fatalf("server_gpu_control.js missing login guard marker %q", want)
		}
	}

	fleet := string(ServerFleetControlJS)
	if !strings.Contains(fleet, `const initialApp = document.getElementById("appView");`) ||
		!strings.Contains(fleet, `if (initialApp && !initialApp.classList.contains("hidden") && initialFleetTab && !initialFleetTab.classList.contains("hidden") && !S.initialized)`) {
		t.Fatal("server_fleet_control.js initial tab load is not gated by appView visibility")
	}
}
