package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/token"
	"aerotunnel/internal/updater"
	"aerotunnel/internal/web"
)

// WebConsole serves the local client management interface (default 127.0.0.1:43000)
// with optional password authentication and custom hidden path prefix.
type WebConsole struct {
	cfg           *config.ClientConfig
	engine        *Engine
	fleet         *miner.Manager
	logger        *proxy.LogBuffer
	loginLimiter  *atcrypto.LoginLimiter
	version       string
	updater       *updateChecker
	updateApply   updateApplyManager
	updateRun     func(context.Context, updater.Options) (*updater.Result, error)
	autoStart     autoStartManager
	installDir    string
	controlAgent  *ControlAgent
	gpuGateway    *GPUGateway
	gpuNode       *GPUNode
	faultReporter *FaultReporter
}

func NewWebConsole(cfg *config.ClientConfig, engine *Engine, logger *proxy.LogBuffer, version string) *WebConsole {
	return &WebConsole{
		cfg:          cfg,
		engine:       engine,
		logger:       logger,
		loginLimiter: atcrypto.NewLoginLimiter(5, 10*time.Minute, 15*time.Minute),
		version:      version,
		updater:      newUpdateChecker(),
	}
}

func (wc *WebConsole) BuildHTTPServer() *http.Server {
	wc.cfg.RLock()
	bind := wc.cfg.WebBind
	port := wc.cfg.WebPort
	authEnabled := wc.cfg.WebPasswordHash != ""
	wc.cfg.RUnlock()

	// Never expose an unauthenticated admin console beyond the local machine.
	// If no password is configured, force loopback even when the config still
	// says 0.0.0.0 (a common legacy default). The user can enable LAN access by
	// setting a management password first.
	if !authEnabled && !isLoopbackBind(bind) {
		wc.logger.Warn("client", "客户端控制台未设置管理密码，已强制仅监听 127.0.0.1（原绑定 %q）；如需局域网访问请先设置管理密码", bind)
		bind = "127.0.0.1"
	}

	return &http.Server{
		Addr:              net.JoinHostPort(bind, strconv.Itoa(int(port))),
		Handler:           http.HandlerFunc(wc.route),
		ReadHeaderTimeout: 10 * time.Second,
	}
}

// isLoopbackBind reports whether host only accepts local connections.
func isLoopbackBind(host string) bool {
	host = strings.TrimSpace(strings.Trim(host, "[]"))
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (wc *WebConsole) route(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")

	wc.cfg.RLock()
	basePath := config.NormalizeBasePath(wc.cfg.WebBasePath)
	authEnabled := wc.cfg.WebPasswordHash != ""
	wc.cfg.RUnlock()

	path := r.URL.Path
	if wc.redirectEscapedWebProxy(w, r, path, basePath) {
		return
	}
	if basePath != "/" {
		if path == basePath {
			http.Redirect(w, r, basePath+"/", http.StatusFound)
			return
		}
		if !strings.HasPrefix(path, basePath+"/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		path = strings.TrimPrefix(path, basePath)
	}

	if path == "" || path == "/" || path == "/index.html" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ClientHTML)
		return
	}
	if path == "/favicon.ico" {
		w.Header().Set("Content-Type", "image/x-icon")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(web.ClientFaviconICO)
		return
	}
	if path == "/assets/client_fleet.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ClientFleetJS)
		return
	}
	if path == "/assets/client_control.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ClientControlJS)
		return
	}
	if path == "/assets/client_gpu_gateway.js" {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(web.ClientGPUGatewayJS)
		return
	}

	if path == "/api/auth/check" && r.Method == http.MethodGet {
		if !authEnabled || wc.verifyAuth(r) {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "auth_enabled": authEnabled})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "auth_enabled": true, "error": "请输入客户端管理密码"})
		return
	}
	if path == "/api/login" && r.Method == http.MethodPost {
		wc.handleLogin(w, r)
		return
	}
	if path == "/api/logout" && r.Method == http.MethodPost {
		http.SetCookie(w, &http.Cookie{
			Name: "aero_cli_session", Value: "", Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1,
		})
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	if authEnabled && !wc.verifyAuth(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "请先登录客户端控制台"})
		return
	}

	if wc.routeControlAgent(w, r, path) {
		return
	}
	if wc.routeGPUNode(w, r, path) {
		return
	}
	if wc.routeGPUGateway(w, r, path) {
		return
	}
	if wc.routeFleet(w, r, path) {
		return
	}

	switch {
	case path == "/api/status" && r.Method == http.MethodGet:
		wc.handleStatus(w, r)
	case path == "/api/sessions" && r.Method == http.MethodGet:
		wc.handleListSessions(w, r)
	case path == "/api/update/check" && r.Method == http.MethodGet:
		wc.handleUpdateCheck(w, r)
	case path == "/api/update/apply" && r.Method == http.MethodPost:
		wc.handleUpdateApply(w, r)
	case path == "/api/update/apply/status" && r.Method == http.MethodGet:
		wc.handleUpdateApplyStatus(w, r)
	case path == "/api/autostart" && r.Method == http.MethodGet:
		wc.handleAutoStartStatus(w, r)
	case path == "/api/autostart" && r.Method == http.MethodPost:
		wc.handleAutoStartSet(w, r)
	case path == "/api/config" && r.Method == http.MethodPost:
		wc.handleSaveConfig(w, r)
	case path == "/api/security" && r.Method == http.MethodPost:
		wc.handleSaveSecurity(w, r)
	case path == "/api/token/import" && r.Method == http.MethodPost:
		wc.handleImportToken(w, r)
	case path == "/api/test" && r.Method == http.MethodPost:
		wc.handleTest(w, r)
	case path == "/api/mappings" && r.Method == http.MethodPost:
		wc.handleSaveMapping(w, r)
	case path == "/api/mappings/delete" && r.Method == http.MethodPost:
		wc.handleDeleteMapping(w, r)
	case path == "/api/mappings/toggle" && r.Method == http.MethodPost:
		wc.handleToggleMapping(w, r)
	case path == "/api/logs" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "logs": wc.logger.List(200)})
	case path == "/api/logs/clear" && r.Method == http.MethodPost:
		wc.logger.Clear()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未知接口"})
	}
}

func (wc *WebConsole) verifyAuth(r *http.Request) bool {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	tok := ""
	if strings.HasPrefix(hdr, "Bearer ") {
		tok = strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
	}
	if tok == "" {
		if c, err := r.Cookie("aero_cli_session"); err == nil {
			tok = c.Value
		}
	}
	if tok == "" {
		return false
	}
	wc.cfg.RLock()
	secret := wc.cfg.JWTSecret
	wc.cfg.RUnlock()
	_, err := atcrypto.VerifySession(secret, tok)
	return err == nil
}

func (wc *WebConsole) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if allowed, retrySec := wc.loginLimiter.Check(r.RemoteAddr); !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"ok":    false,
			"error": fmt.Sprintf("密码尝试次数过多，请 %d 秒后再试", retrySec),
		})
		return
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式错误"})
		return
	}
	wc.cfg.RLock()
	hash := wc.cfg.WebPasswordHash
	secret := wc.cfg.JWTSecret
	wc.cfg.RUnlock()
	if hash != "" && !atcrypto.VerifyPassword(req.Password, hash) {
		wc.loginLimiter.RecordFailure(r.RemoteAddr)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "管理密码错误"})
		return
	}
	wc.loginLimiter.RecordSuccess(r.RemoteAddr)
	tok := atcrypto.SignSession(secret, "client", 24*time.Hour)
	http.SetCookie(w, &http.Cookie{
		Name: "aero_cli_session", Value: tok, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": tok})
}

func (wc *WebConsole) handleStatus(w http.ResponseWriter, r *http.Request) {
	physConns, muxStreams := wc.engine.MuxStatus()
	wc.cfg.RLock()
	cfgSnap := map[string]any{
		"title":              wc.cfg.Title,
		"web_bind":           wc.cfg.WebBind,
		"web_port":           wc.cfg.WebPort,
		"web_base_path":      wc.cfg.WebBasePath,
		"auth_enabled":       wc.cfg.WebPasswordHash != "",
		"server_addr":        wc.cfg.ServerAddr,
		"backup_server_addr": wc.cfg.BackupServerAddr,
		"servers":            wc.cfg.Servers,
		"psk":                wc.cfg.PSK,
		"cipher":             wc.cfg.Cipher,
		"transport":          wc.cfg.Transport,
		"sni":                wc.cfg.SNI,
		"obfs_padding":       wc.cfg.ObfsPadding,
		"compress":           wc.cfg.Compress,
		"compress_level":     wc.cfg.CompressLevel,
		"mux_enabled":        wc.cfg.MuxEnabled,
		"mux_conns":          wc.cfg.MuxConns,
		"mappings":           wc.cfg.Mappings,
	}
	wc.cfg.RUnlock()

	includeSessions := r.URL.Query().Get("include_sessions") != "0"
	var sessions []ClientSessionInfo
	sessionsTotal := 0
	sessionsTruncated := false
	if includeSessions {
		page := wc.engine.QuerySessions(ClientSessionQuery{Page: 1, PageSize: 500})
		sessions = page.Sessions
		sessionsTotal = page.Total
		sessionsTruncated = page.HasMore
	} else {
		sessions = []ClientSessionInfo{}
		sessionsTotal = int(wc.engine.Metrics().ActiveConns)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"version":            wc.version,
		"os":                 runtime.GOOS,
		"arch":               runtime.GOARCH,
		"local_lan_ip":       miner.DetectLocalLANIP(),
		"local_lan_ips":      miner.DetectLocalLANIPs(),
		"config":             cfgSnap,
		"metrics":            wc.engine.Metrics(),
		"last_rtt_ms":        wc.engine.LastRTTMs(),
		"mux_phys":           physConns,
		"mux_streams":        muxStreams,
		"mapping_stats":      wc.engine.AllMappingStats(),
		"sessions":           sessions,
		"sessions_total":     sessionsTotal,
		"sessions_truncated": sessionsTruncated,
	})
}

func (wc *WebConsole) handleListSessions(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	page, _ := strconv.Atoi(strings.TrimSpace(qv.Get("page")))
	pageSize, _ := strconv.Atoi(strings.TrimSpace(qv.Get("page_size")))
	res := wc.engine.QuerySessions(ClientSessionQuery{
		MappingID: qv.Get("mapping_id"),
		Query:     qv.Get("q"),
		Page:      page,
		PageSize:  pageSize,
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

func (wc *WebConsole) handleSaveConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title            string   `json:"title"`
		ServerAddr       string   `json:"server_addr"`
		BackupServerAddr string   `json:"backup_server_addr"`
		Servers          []string `json:"servers"`
		PSK              string   `json:"psk"`
		Cipher           string   `json:"cipher"`
		Transport        string   `json:"transport"`
		SNI              string   `json:"sni"`
		ObfsPadding      bool     `json:"obfs_padding"`
		Compress         bool     `json:"compress"`
		CompressLevel    int      `json:"compress_level"`
		MuxEnabled       bool     `json:"mux_enabled"`
		MuxConns         int      `json:"mux_conns"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	cleanServers := make([]string, 0, len(req.Servers))
	for _, s := range req.Servers {
		if s = strings.TrimSpace(s); s != "" {
			cleanServers = append(cleanServers, s)
		}
	}

	wc.cfg.Lock()
	if strings.TrimSpace(req.Title) != "" {
		wc.cfg.Title = strings.TrimSpace(req.Title)
	}
	wc.cfg.ServerAddr = strings.TrimSpace(req.ServerAddr)
	wc.cfg.BackupServerAddr = strings.TrimSpace(req.BackupServerAddr)
	wc.cfg.Servers = cleanServers
	wc.cfg.PSK = strings.TrimSpace(req.PSK)
	if req.Cipher == "aes-128-gcm" {
		wc.cfg.Cipher = "aes-128-gcm"
	} else {
		wc.cfg.Cipher = "aes-256-gcm"
	}
	if req.Transport == "tls" {
		wc.cfg.Transport = "tls"
	} else {
		wc.cfg.Transport = "tcp"
	}
	wc.cfg.SNI = strings.TrimSpace(req.SNI)
	wc.cfg.ObfsPadding = req.ObfsPadding
	wc.cfg.Compress = req.Compress
	if req.CompressLevel >= 1 && req.CompressLevel <= 9 {
		wc.cfg.CompressLevel = req.CompressLevel
	}
	wc.cfg.MuxEnabled = req.MuxEnabled
	if req.MuxConns >= 1 && req.MuxConns <= 32 {
		wc.cfg.MuxConns = req.MuxConns
	}
	// Remote fleet/GPU control is bound to the encrypted Mux tunnel. Turning
	// Mux off must immediately revoke all persisted remote-control gates rather
	// than leaving them armed for a later Mux re-enable.
	boundCleared := wc.cfg.EnforceMuxBoundControls()
	logAddr, logTrans, logCipher, logMux := wc.cfg.ServerAddr, wc.cfg.Transport, wc.cfg.Cipher, wc.cfg.MuxEnabled
	wc.cfg.Unlock()

	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	wc.engine.ResetMuxPool()
	if boundCleared {
		wc.logger.Info("client", "Mux 已关闭：已自动停用远程群控、远程网络、GPU 网关及 GPU 高风险本地开关")
		if wc.controlAgent != nil {
			wc.controlAgent.wake()
		}
		if wc.gpuGateway != nil {
			wc.gpuGateway.wake()
		}
	}
	wc.logger.Info("client", "已更新远端加密隧道参数 (%s, %s/%s, mux=%v)", logAddr, logTrans, logCipher, logMux)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (wc *WebConsole) handleSaveSecurity(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WebBind       string `json:"web_bind"`
		WebBasePath   string `json:"web_base_path"`
		NewPassword   string `json:"new_password"`
		ClearPassword bool   `json:"clear_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	wc.cfg.Lock()
	restartNeeded := false
	if b := strings.TrimSpace(req.WebBind); b != "" && b != wc.cfg.WebBind {
		wc.cfg.WebBind = b
		restartNeeded = true
	}
	if strings.TrimSpace(req.WebBasePath) != "" {
		wc.cfg.WebBasePath = config.NormalizeBasePath(req.WebBasePath)
	}
	if req.ClearPassword {
		wc.cfg.WebPasswordHash = ""
	} else if strings.TrimSpace(req.NewPassword) != "" {
		if len(req.NewPassword) < 4 {
			wc.cfg.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "密码至少 4 位"})
			return
		}
		wc.cfg.WebPasswordHash = atcrypto.HashPassword(req.NewPassword)
		wc.cfg.JWTSecret = atcrypto.GenerateRandomHex(32)
	}
	bp := wc.cfg.WebBasePath
	wc.cfg.Unlock()

	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "base_path": bp, "restart_needed": restartNeeded})
}

func (wc *WebConsole) handleImportToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token           string `json:"token"`
		ReplaceMappings bool   `json:"replace_mappings"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	nt, err := token.Decode(req.Token)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	wc.cfg.Lock()
	if nt.Title != "" {
		wc.cfg.Title = nt.Title
	}
	wc.cfg.ServerAddr = nt.ServerAddr
	wc.cfg.BackupServerAddr = nt.BackupServer
	wc.cfg.PSK = nt.PSK
	wc.cfg.Cipher = nt.Cipher
	wc.cfg.Transport = nt.Transport
	wc.cfg.SNI = nt.SNI
	wc.cfg.ObfsPadding = nt.ObfsPadding
	wc.cfg.Compress = nt.Compress
	if nt.CompressLevel >= 1 && nt.CompressLevel <= 9 {
		wc.cfg.CompressLevel = nt.CompressLevel
	}
	if nt.Mux {
		wc.cfg.MuxEnabled = true
	}

	if req.ReplaceMappings || len(wc.cfg.Mappings) == 0 {
		next := make([]config.ClientMapping, 0, len(nt.Ports))
		for _, p := range nt.Ports {
			localPort := p.LocalPort
			if localPort == 0 {
				localPort = p.RemotePort
			}
			next = append(next, config.ClientMapping{
				ID:         "m-" + atcrypto.GenerateRandomHex(4),
				Name:       p.Name,
				Enabled:    true,
				LocalBind:  "0.0.0.0",
				LocalPort:  localPort,
				RemotePort: p.RemotePort,
				Protocol:   p.Protocol,
			})
		}
		wc.cfg.Mappings = next
	}
	wc.cfg.Unlock()

	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	wc.engine.ResetMuxPool()
	wc.engine.SyncMappings()
	wc.logger.Info("client", "已通过接入码导入隧道节点: %s (%d 条端口映射)", nt.ServerAddr, len(nt.Ports))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "parsed": nt})
}

func (wc *WebConsole) handleTest(w http.ResponseWriter, r *http.Request) {
	rttMs, server, err := wc.engine.TestTunnel()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server": server, "rtt_ms": rttMs})
}

func (wc *WebConsole) handleSaveMapping(w http.ResponseWriter, r *http.Request) {
	var req config.ClientMapping
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	if req.LocalPort == 0 || req.RemotePort == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "本地端口和远端端口均需有效"})
		return
	}
	if strings.TrimSpace(req.LocalBind) == "" {
		req.LocalBind = "0.0.0.0"
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = fmt.Sprintf("隧道-%d", req.LocalPort)
	}

	wc.cfg.Lock()
	for _, existing := range wc.cfg.Mappings {
		if existing.LocalPort == req.LocalPort && existing.ID != req.ID {
			wc.cfg.Unlock()
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": fmt.Sprintf("本地端口 %d 已被映射 [%s] 占用", req.LocalPort, existing.Name)})
			return
		}
	}
	updated := false
	if req.ID != "" {
		for i := range wc.cfg.Mappings {
			if wc.cfg.Mappings[i].ID == req.ID {
				if req.Protocol == "" {
					req.Protocol = wc.cfg.Mappings[i].Protocol
				}
				wc.cfg.Mappings[i] = req
				updated = true
				break
			}
		}
	}
	if !updated {
		req.ID = "m-" + atcrypto.GenerateRandomHex(4)
		wc.cfg.Mappings = append(wc.cfg.Mappings, req)
	}
	wc.cfg.Unlock()

	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	wc.engine.SyncMappings()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mapping": req})
}

func (wc *WebConsole) handleDeleteMapping(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "缺少映射 ID"})
		return
	}
	wc.cfg.Lock()
	next := make([]config.ClientMapping, 0, len(wc.cfg.Mappings))
	for _, mp := range wc.cfg.Mappings {
		if mp.ID != req.ID {
			next = append(next, mp)
		}
	}
	wc.cfg.Mappings = next
	wc.cfg.Unlock()

	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	wc.engine.SyncMappings()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (wc *WebConsole) handleToggleMapping(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil || req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数错误"})
		return
	}
	wc.cfg.Lock()
	for i := range wc.cfg.Mappings {
		if wc.cfg.Mappings[i].ID == req.ID {
			wc.cfg.Mappings[i].Enabled = req.Enabled
			break
		}
	}
	wc.cfg.Unlock()
	if err := wc.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	wc.engine.SyncMappings()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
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
