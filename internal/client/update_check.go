package client

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/updater"
)

// DefaultUpdateManifestURL points to latest.json on GitHub Releases. It can be
// overridden at build time with:
//
//	-ldflags "-X aerotunnel/internal/client.DefaultUpdateManifestURL=https://..."
//
// Leave empty to inherit updater.DefaultManifestURL.
var DefaultUpdateManifestURL = ""

const (
	updateAvailableTTL = 24 * time.Hour
	updateCurrentTTL   = 10 * time.Minute
	updateFailureTTL   = 10 * time.Minute
)

type updateAsset = updater.Asset
type updateCheckResult = updater.CheckResult

type updateChecker struct {
	mu     sync.Mutex
	last   time.Time
	cached *updateCheckResult
}

func newUpdateChecker() *updateChecker { return &updateChecker{} }

func (wc *WebConsole) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "1"
	res := wc.checkUpdate(r.Context(), force)
	writeJSON(w, http.StatusOK, res)
}

func (wc *WebConsole) checkUpdate(ctx context.Context, force bool) updateCheckResult {
	wc.cfg.RLock()
	disabled := wc.cfg.UpdateCheckDisabled
	manifestURL := strings.TrimSpace(wc.cfg.UpdateManifestURL)
	wc.cfg.RUnlock()

	base := updateCheckResult{CurrentVersion: wc.version, CheckedAt: time.Now().UnixMilli()}
	if disabled {
		base.Disabled = true
		return base
	}
	if manifestURL == "" {
		manifestURL = strings.TrimSpace(DefaultUpdateManifestURL)
	}
	if manifestURL == "" {
		manifestURL = strings.TrimSpace(updater.DefaultManifestURL)
	}
	if manifestURL == "" {
		base.Disabled = true
		return base
	}

	wc.updater.mu.Lock()
	defer wc.updater.mu.Unlock()
	if !force && wc.updater.cached != nil {
		ttl := updateFailureTTL
		if wc.updater.cached.OK {
			if wc.updater.cached.UpdateAvailable {
				ttl = updateAvailableTTL
			} else {
				ttl = updateCurrentTTL
			}
		}
		if time.Since(wc.updater.last) < ttl {
			out := *wc.updater.cached
			out.Cached = true
			return out
		}
	}

	res := fetchUpdateManifest(ctx, manifestURL, wc.version)
	res.UpdateCommand, res.RemoteCommand = updater.BuildCommands(updater.RoleClient, manifestURL, runtime.GOOS)
	res.CheckedAt = time.Now().UnixMilli()
	wc.updater.last = time.Now()
	wc.updater.cached = &res
	if res.OK && res.UpdateAvailable && wc.logger != nil {
		wc.logger.Info("update", "发现新版本 v%s（当前 v%s），可执行一行更新命令升级", res.LatestVersion, res.CurrentVersion)
	} else if !res.OK && res.Error != "" && wc.logger != nil {
		wc.logger.Warn("update", "检查更新失败: %s", res.Error)
	}
	return res
}

func fetchUpdateManifest(ctx context.Context, manifestURL, currentVersion string) updateCheckResult {
	return updater.FetchManifestAuto(ctx, manifestURL, currentVersion, "AeroTunnel-Client/"+currentVersion)
}

func compareVersions(a, b string) int {
	return updater.CompareVersions(a, b)
}
