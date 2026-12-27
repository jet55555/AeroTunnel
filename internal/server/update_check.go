package server

import (
	"context"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/updater"
)

const (
	updateAvailableTTL = 24 * time.Hour
	updateCurrentTTL   = 10 * time.Minute
	updateFailureTTL   = 10 * time.Minute
)

type updateChecker struct {
	mu     sync.Mutex
	last   time.Time
	cached *updater.CheckResult
}

func newUpdateChecker() *updateChecker { return &updateChecker{} }

func (p *PanelServer) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "1"
	res := p.checkUpdate(r.Context(), force)
	writeJSON(w, http.StatusOK, res)
}

func (p *PanelServer) checkUpdate(ctx context.Context, force bool) updater.CheckResult {
	p.cfg.RLock()
	disabled := p.cfg.UpdateCheckDisabled
	manifestURL := strings.TrimSpace(p.cfg.UpdateManifestURL)
	p.cfg.RUnlock()

	base := updater.CheckResult{CurrentVersion: p.version, CheckedAt: time.Now().UnixMilli()}
	if disabled {
		base.Disabled = true
		return base
	}
	if manifestURL == "" {
		manifestURL = strings.TrimSpace(updater.DefaultManifestURL)
	}
	if manifestURL == "" {
		base.Disabled = true
		return base
	}
	if p.updater == nil {
		p.updater = newUpdateChecker()
	}

	p.updater.mu.Lock()
	defer p.updater.mu.Unlock()
	if !force && p.updater.cached != nil {
		ttl := updateFailureTTL
		if p.updater.cached.OK {
			if p.updater.cached.UpdateAvailable {
				ttl = updateAvailableTTL
			} else {
				ttl = updateCurrentTTL
			}
		}
		if time.Since(p.updater.last) < ttl {
			out := *p.updater.cached
			out.Cached = true
			return out
		}
	}

	res := updater.FetchManifestAuto(ctx, manifestURL, p.version, "AeroTunnel-Server/"+p.version)
	res.UpdateCommand, res.RemoteCommand = updater.BuildCommands(updater.RoleServer, manifestURL, runtime.GOOS)
	res.CheckedAt = time.Now().UnixMilli()
	p.updater.last = time.Now()
	p.updater.cached = &res
	if res.OK && res.UpdateAvailable && p.logger != nil {
		p.logger.Info("update", "发现新版本 v%s（当前 v%s），可执行一行更新命令升级", res.LatestVersion, res.CurrentVersion)
	} else if !res.OK && res.Error != "" && p.logger != nil {
		p.logger.Warn("update", "检查更新失败: %s", res.Error)
	}
	return res
}
