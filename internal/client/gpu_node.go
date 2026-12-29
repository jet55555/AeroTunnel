package client

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/gpuagent"
	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/proxy"
)

const (
	gpuNodeConfigFileName = "gpu-agent.json"
	gpuNodePairingTTLSec  = 180
)

// GPUNodeStatus is the sanitized view returned by the local console API. The
// shared host token is intentionally never included.
type GPUNodeStatus struct {
	Enabled              bool                        `json:"enabled"`
	Running              bool                        `json:"running"`
	Listen               string                      `json:"listen"`
	HostID               string                      `json:"host_id,omitempty"`
	DisplayName          string                      `json:"display_name,omitempty"`
	AllowTuning          bool                        `json:"allow_tuning"`
	AllowHostReboot      bool                        `json:"allow_host_reboot"`
	Miners               []gpuagent.MinerConfig      `json:"miners"`
	PairingWindowUntilTs int64                       `json:"pairing_window_until_ts,omitempty"`
	PendingPairings      []GPUNodePendingPairingView `json:"pending_pairings,omitempty"`
	LastError            string                      `json:"last_error,omitempty"`
	StartedAtTs          int64                       `json:"started_at_ts,omitempty"`
}

type GPUNodePendingPairingView struct {
	RequestID   string `json:"request_id"`
	GatewayName string `json:"gateway_name,omitempty"`
	SourceAddr  string `json:"source_addr,omitempty"`
	Code        string `json:"code"`
	CreatedAtTs int64  `json:"created_at_ts"`
	ExpiresAtTs int64  `json:"expires_at_ts"`
}

type GPUNodeConfigInput struct {
	DisplayName     string                 `json:"display_name"`
	Listen          string                 `json:"listen"`
	AllowTuning     bool                   `json:"allow_tuning"`
	AllowHostReboot bool                   `json:"allow_host_reboot"`
	Miners          []gpuagent.MinerConfig `json:"miners"`
}

type gpuNodeRuntimeInfo struct {
	Running     bool
	Addr        string
	HostID      string
	DisplayName string
	Token       string
}

// GPUNode runs the Windows GPU Agent runtime embedded in the AeroTunnel
// client. It uses the same LAN HMAC protocol and gpu-agent.json format as the
// standalone agent, but adds client-side discovery and pairing endpoints.
type GPUNode struct {
	cfg       *config.ClientConfig
	logger    *proxy.LogBuffer
	version   string
	dataDir   string
	configURL string

	mu               sync.RWMutex
	agentCfg         gpuagent.AgentConfig
	allowedNets      []*net.IPNet
	cfgInvalid       bool
	configPersisted  bool
	agent            *gpuagent.Agent
	server           *http.Server
	listener         net.Listener
	running          bool
	lastErr          string
	startedAt        int64
	agentOpts        gpuagent.Options
	now              func() time.Time
	onChange         func()
	pending          map[string]*gpuNodePairPending
	rejected         map[string]time.Time
	pairingWindowEnd int64
}

type gpuNodePairPending struct {
	RequestID   string
	GatewayName string
	SourceAddr  string
	GatewayPub  string
	NodePriv    *ecdh.PrivateKey
	NodePub     string
	Key         []byte
	Code        string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	Approved    bool
	Rejected    bool
}

func defaultGPUNodeDisplayName() string {
	if host, err := os.Hostname(); err == nil {
		if name := gpucontrol.CleanText(host, 64); name != "" {
			return name
		}
	}
	return "本机 GPU 主机"
}

func randomGPUNodeToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func NewGPUNode(cfg *config.ClientConfig, logger *proxy.LogBuffer, version, dataDir string) *GPUNode {
	n := &GPUNode{
		cfg:       cfg,
		logger:    logger,
		version:   version,
		dataDir:   dataDir,
		configURL: filepath.Join(dataDir, gpuNodeConfigFileName),
		now:       time.Now,
		pending:   make(map[string]*gpuNodePairPending),
		rejected:  make(map[string]time.Time),
	}
	n.loadConfigLocked()
	if cfgEnabled(cfg) {
		if err := n.startLocked(); err != nil {
			n.logWarn("内嵌 GPU 主机启动失败: %v", err)
		}
	}
	return n
}

func cfgEnabled(cfg *config.ClientConfig) bool {
	if cfg == nil {
		return false
	}
	cfg.RLock()
	defer cfg.RUnlock()
	return cfg.GPUNodeEnabled
}

func (n *GPUNode) logInfo(format string, args ...any) {
	if n != nil && n.logger != nil {
		n.logger.Info("gpu-node", format, args...)
	}
}

func (n *GPUNode) logWarn(format string, args ...any) {
	if n != nil && n.logger != nil {
		n.logger.Warn("gpu-node", format, args...)
	}
}

func (n *GPUNode) loadConfigLocked() {
	raw, err := os.ReadFile(n.configURL)
	if err == nil {
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		var cfg gpuagent.AgentConfig
		if jerr := json.Unmarshal(raw, &cfg); jerr != nil {
			n.agentCfg = gpuagent.AgentConfig{DisplayName: defaultGPUNodeDisplayName(), Listen: gpuagent.DefaultListenAddr}
			if tok, terr := randomGPUNodeToken(); terr == nil {
				n.agentCfg.Token = tok
			}
			n.lastErr = "解析本机 GPU Agent 配置失败"
			n.cfgInvalid = true
			return
		}
		generatedToken := false
		if strings.TrimSpace(cfg.Token) == "" {
			if tok, terr := randomGPUNodeToken(); terr == nil {
				cfg.Token = tok
				generatedToken = true
			}
		}
		n.agentCfg = cfg
		if nerr := gpuagent.NormalizeConfig(&n.agentCfg); nerr != nil {
			n.lastErr = gpucontrol.CleanText(nerr.Error(), 160)
			n.cfgInvalid = true
			return
		}
		n.cfgInvalid = false
		// A generated token (or a manually created file missing fields) must
		// be written back before the listener starts, otherwise the token
		// would change on every restart and break remote gateway pairings.
		n.configPersisted = !generatedToken
		n.rebuildAllowedNetsLocked()
		return
	}
	if !os.IsNotExist(err) {
		n.lastErr = "读取本机 GPU Agent 配置失败"
	}
	cfg := gpuagent.AgentConfig{
		DisplayName: defaultGPUNodeDisplayName(),
		Listen:      gpuagent.DefaultListenAddr,
	}
	if tok, terr := randomGPUNodeToken(); terr == nil {
		cfg.Token = tok
	}
	n.agentCfg = cfg
	if nerr := gpuagent.NormalizeConfig(&n.agentCfg); nerr != nil {
		n.lastErr = gpucontrol.CleanText(nerr.Error(), 160)
		n.cfgInvalid = true
		return
	}
	n.cfgInvalid = false
	n.rebuildAllowedNetsLocked()
}

func (n *GPUNode) rebuildAllowedNetsLocked() {
	n.allowedNets = nil
	for _, raw := range n.agentCfg.AllowedCIDRs {
		_, ipNet, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err == nil {
			n.allowedNets = append(n.allowedNets, ipNet)
		}
	}
}

func (n *GPUNode) persistConfigLocked() error {
	raw, err := json.MarshalIndent(n.agentCfg, "", "  ")
	if err != nil {
		return err
	}
	if err := writeControlAgentFile(n.configURL, raw); err != nil {
		return err
	}
	n.configPersisted = true
	return nil
}

func (n *GPUNode) newAgentLocked() (*gpuagent.Agent, error) {
	opts := n.agentOpts
	if opts.Now == nil {
		opts.Now = n.now
	}
	if opts.Logf == nil && n.logger != nil {
		logger := n.logger
		opts.Logf = func(format string, args ...any) {
			logger.Info("gpu-node", format, args...)
		}
	}
	return gpuagent.NewAgent(n.agentCfg, n.dataDir, n.version, opts)
}

func (n *GPUNode) startLocked() error {
	if n.running {
		return nil
	}
	if n.cfgInvalid {
		err := errors.New("本机 GPU Agent 配置无效，请先修正")
		n.lastErr = err.Error()
		return err
	}
	if n.agentCfg.Token == "" || len(n.agentCfg.Token) < 32 {
		tok, err := randomGPUNodeToken()
		if err != nil {
			n.lastErr = "生成 GPU 主机令牌失败"
			return errors.New(n.lastErr)
		}
		n.agentCfg.Token = tok
		if err := gpuagent.NormalizeConfig(&n.agentCfg); err != nil {
			n.lastErr = gpucontrol.CleanText(err.Error(), 160)
			n.cfgInvalid = true
			return errors.New(n.lastErr)
		}
	}
	if !n.configPersisted {
		if err := n.persistConfigLocked(); err != nil {
			n.lastErr = "保存本机 GPU Agent 配置失败"
			return errors.New(n.lastErr)
		}
	}
	ln, err := net.Listen("tcp", n.agentCfg.Listen)
	if err != nil {
		n.lastErr = gpucontrol.CleanText("监听失败: "+err.Error(), 160)
		n.running = false
		return errors.New(n.lastErr)
	}
	agent, err := n.newAgentLocked()
	if err != nil {
		_ = ln.Close()
		n.lastErr = gpucontrol.CleanText("初始化本机 GPU Agent 失败: "+err.Error(), 160)
		n.running = false
		return errors.New(n.lastErr)
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(n.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	n.listener = ln
	n.agent = agent
	n.server = srv
	n.running = true
	n.lastErr = ""
	n.startedAt = n.now().Unix()
	go func() {
		if serr := srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			n.mu.Lock()
			if n.server == srv {
				n.running = false
				n.lastErr = gpucontrol.CleanText(serr.Error(), 160)
			}
			n.mu.Unlock()
		}
	}()
	n.logInfo("内嵌 GPU 主机已启动: listen=%s host_id=%s", n.agentCfg.Listen, agent.HostID())
	return nil
}

func (n *GPUNode) stopLocked() {
	if n.server != nil {
		_ = n.server.Close()
	}
	if n.listener != nil {
		_ = n.listener.Close()
	}
	n.server = nil
	n.listener = nil
	n.agent = nil
	n.running = false
	n.startedAt = 0
}

func (n *GPUNode) Close() {
	if n == nil {
		return
	}
	n.mu.Lock()
	was := n.running
	n.stopLocked()
	n.mu.Unlock()
	if was {
		n.logInfo("内嵌 GPU 主机已停止")
	}
}

func (n *GPUNode) notify() {
	if n == nil {
		return
	}
	n.mu.RLock()
	fn := n.onChange
	n.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (n *GPUNode) setOnChange(fn func()) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.onChange = fn
	n.mu.Unlock()
}

func (n *GPUNode) SetEnabled(enabled bool) error {
	if n == nil || n.cfg == nil {
		return errors.New("本机 GPU 节点未初始化")
	}
	n.cfg.Lock()
	old := n.cfg.GPUNodeEnabled
	n.cfg.GPUNodeEnabled = enabled
	n.cfg.Unlock()
	if err := n.cfg.Save(); err != nil {
		n.cfg.Lock()
		n.cfg.GPUNodeEnabled = old
		n.cfg.Unlock()
		return errors.New("保存本机 GPU 主机开关失败")
	}
	n.mu.Lock()
	var startErr error
	if enabled {
		startErr = n.startLocked()
	} else {
		was := n.running
		n.stopLocked()
		if was {
			n.logInfo("内嵌 GPU 主机已停止")
		}
	}
	n.mu.Unlock()
	n.notify()
	if enabled && startErr != nil {
		return startErr
	}
	return nil
}

func (n *GPUNode) UpdateConfig(in GPUNodeConfigInput) error {
	if n == nil {
		return errors.New("本机 GPU 节点未初始化")
	}
	n.mu.Lock()
	next := n.agentCfg
	next.DisplayName = in.DisplayName
	next.Listen = strings.TrimSpace(in.Listen)
	next.AllowTuning = in.AllowTuning
	next.AllowHostReboot = in.AllowHostReboot
	next.Miners = append([]gpuagent.MinerConfig(nil), in.Miners...)
	if strings.TrimSpace(next.Token) == "" {
		tok, err := randomGPUNodeToken()
		if err != nil {
			n.mu.Unlock()
			return errors.New("生成 GPU 主机令牌失败")
		}
		next.Token = tok
	}
	if err := gpuagent.NormalizeConfig(&next); err != nil {
		n.mu.Unlock()
		return errors.New(gpucontrol.CleanText(err.Error(), 160))
	}
	prevCfg := n.agentCfg
	prevNets := n.allowedNets
	prevInvalid := n.cfgInvalid
	prevPersisted := n.configPersisted
	n.agentCfg = next
	n.cfgInvalid = false
	n.rebuildAllowedNetsLocked()
	if err := n.persistConfigLocked(); err != nil {
		n.agentCfg = prevCfg
		n.allowedNets = prevNets
		n.cfgInvalid = prevInvalid
		n.configPersisted = prevPersisted
		n.mu.Unlock()
		return errors.New("保存本机 GPU Agent 配置失败")
	}
	wasRunning := n.running
	if wasRunning {
		n.stopLocked()
	}
	var startErr error
	if wasRunning || cfgEnabled(n.cfg) {
		startErr = n.startLocked()
	}
	n.mu.Unlock()
	n.notify()
	return startErr
}

func (n *GPUNode) SetPairingWindow(seconds int) GPUNodeStatus {
	if seconds < 0 {
		seconds = 0
	}
	if seconds > 600 {
		seconds = 600
	}
	n.mu.Lock()
	if seconds == 0 {
		n.pairingWindowEnd = 0
	} else {
		n.pairingWindowEnd = n.now().Unix() + int64(seconds)
	}
	n.mu.Unlock()
	n.notify()
	return n.Status()
}

func (n *GPUNode) prunePairStateLocked() {
	now := n.now()
	for id, p := range n.pending {
		if p == nil || !now.Before(p.ExpiresAt) {
			delete(n.pending, id)
		}
	}
	for id, exp := range n.rejected {
		if !now.Before(exp) {
			delete(n.rejected, id)
		}
	}
}

func (n *GPUNode) Status() GPUNodeStatus {
	enabled := cfgEnabled(n.cfg)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.prunePairStateLocked()
	st := GPUNodeStatus{
		Enabled:         enabled,
		Running:         n.running,
		Listen:          n.agentCfg.Listen,
		DisplayName:     n.agentCfg.DisplayName,
		AllowTuning:     n.agentCfg.AllowTuning,
		AllowHostReboot: n.agentCfg.AllowHostReboot,
		Miners:          append([]gpuagent.MinerConfig(nil), n.agentCfg.Miners...),
		LastError:       n.lastErr,
		StartedAtTs:     n.startedAt,
	}
	if st.Miners == nil {
		st.Miners = []gpuagent.MinerConfig{}
	}
	if n.pairingWindowEnd > n.now().Unix() {
		st.PairingWindowUntilTs = n.pairingWindowEnd
	}
	if n.agent != nil {
		st.HostID = n.agent.HostID()
	}
	for _, p := range n.pending {
		if p == nil || p.Approved || p.Rejected {
			continue
		}
		st.PendingPairings = append(st.PendingPairings, GPUNodePendingPairingView{
			RequestID:   p.RequestID,
			GatewayName: p.GatewayName,
			SourceAddr:  p.SourceAddr,
			Code:        p.Code,
			CreatedAtTs: p.CreatedAt.Unix(),
			ExpiresAtTs: p.ExpiresAt.Unix(),
		})
	}
	return st
}

// runtimeInfo is used by the in-process GPU gateway for zero-configuration
// local pairing. The token never leaves the process or logs.
func (n *GPUNode) runtimeInfo() gpuNodeRuntimeInfo {
	if n == nil {
		return gpuNodeRuntimeInfo{}
	}
	n.mu.RLock()
	defer n.mu.RUnlock()
	if !n.running || n.agent == nil || n.agentCfg.Token == "" {
		return gpuNodeRuntimeInfo{}
	}
	return gpuNodeRuntimeInfo{
		Running:     true,
		Addr:        localCallAddr(n.agentCfg.Listen),
		HostID:      n.agent.HostID(),
		DisplayName: n.agentCfg.DisplayName,
		Token:       n.agentCfg.Token,
	}
}

func localCallAddr(listen string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return ""
	}
	h := strings.Trim(host, "[]")
	if h == "" || h == "0.0.0.0" || h == "::" || strings.EqualFold(h, "localhost") {
		return net.JoinHostPort("127.0.0.1", port)
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsUnspecified() {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return net.JoinHostPort(h, port)
}

func (n *GPUNode) sourceAllowed(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	n.mu.RLock()
	nets := append([]*net.IPNet(nil), n.allowedNets...)
	n.mu.RUnlock()
	for _, ipNet := range nets {
		if ipNet != nil && ipNet.Contains(ip) {
			return true
		}
	}
	return false
}

func (n *GPUNode) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/discover":
		n.handleGPUNodeDiscover(w, r)
		return
	case r.Method == http.MethodPost && r.URL.Path == "/v1/pair/request":
		n.handleGPUNodePairRequest(w, r)
		return
	}
	n.mu.RLock()
	agent := n.agent
	n.mu.RUnlock()
	if agent == nil {
		writeJSONForPair(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "GPU 主机节点未运行"})
		return
	}
	agent.Handler().ServeHTTP(w, r)
}

func writeJSONForPair(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
