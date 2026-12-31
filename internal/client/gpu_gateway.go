package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/proxy"
)

const (
	gpuGatewayLANTimeout   = 12 * time.Second
	gpuGatewayMaxLANResp   = 2 << 20
	gpuGatewayControlLimit = 15 * time.Second
)

type gpuGatewayServerError struct {
	Code    string
	Message string
}

func (e *gpuGatewayServerError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "GPU 控制服务端拒绝请求: " + e.Code
}

type gpuHostHealth struct {
	Online     bool
	LastSeenTs int64
	Hostname   string
	LastError  string
}

type GPUGatewayHostView struct {
	HostID      string              `json:"host_id"`
	Addr        string              `json:"addr"`
	DisplayName string              `json:"display_name,omitempty"`
	Hostname    string              `json:"hostname,omitempty"`
	Online      bool                `json:"online"`
	LastSeenTs  int64               `json:"last_seen_ts,omitempty"`
	LastError   string              `json:"last_error,omitempty"`
	Local       bool                `json:"local,omitempty"`
	Telemetry   *gpucontrol.GPUHost `json:"telemetry,omitempty"`
}

type GPUGatewayStatus struct {
	Enabled          bool                                 `json:"enabled"`
	AllowTuning      bool                                 `json:"allow_tuning"`
	AllowHostReboot  bool                                 `json:"allow_host_reboot"`
	PollIntervalSec  int                                  `json:"poll_interval_sec"`
	Enrolled         bool                                 `json:"enrolled"`
	Ready            bool                                 `json:"ready"`
	TransportReady   bool                                 `json:"transport_ready"`
	AgentID          string                               `json:"agent_id,omitempty"`
	SiteID           string                               `json:"site_id,omitempty"`
	SiteName         string                               `json:"site_name,omitempty"`
	ServerID         string                               `json:"server_id,omitempty"`
	Hosts            []GPUGatewayHostView                 `json:"hosts"`
	Templates        []gpucontrol.TemplateRedactedPreview `json:"templates"`
	ActiveOperations int                                  `json:"active_operations"`
	LastSyncTs       int64                                `json:"last_sync_ts,omitempty"`
	LastInventoryTs  int64                                `json:"last_inventory_ts,omitempty"`
	LastError        string                               `json:"last_error,omitempty"`
}

// GPUGateway is the site-side LAN gateway for Windows GPU Agents. It polls the
// server GPUControlHub over the existing encrypted Mux target 0, aggregates
// LAN GPU host inventory and executes dispatched operations against paired
// agents. It keeps template secrets and per-host LAN tokens local only.
type GPUGateway struct {
	engine       *Engine
	logger       *proxy.LogBuffer
	cfg          *config.ClientConfig
	version      string
	dataDir      string
	credFile     string
	stateFile    string
	hostsFile    string
	templateFile string

	mu              sync.Mutex
	cred            *gpuGatewayCredential
	receipts        map[string]*gpuGatewayReceipt
	hosts           []gpuHostEntry
	templates       []gpucontrol.MinerTemplate
	health          map[string]gpuHostHealth
	telemetry       map[string]gpucontrol.GPUHost
	initErr         error
	lastSyncTs      int64
	lastInventoryTs int64
	lastErr         string

	localNode    *GPUNode
	localSyncMu  sync.Mutex
	pairMu       sync.Mutex
	pairSessions map[string]*gpuPairSession
	pairClient   *http.Client

	opMu       sync.Mutex
	wakeCh     chan struct{}
	now        func() time.Time
	httpClient *http.Client
	// openStream is an optional test seam; production uses engine.openTunnelConn(0).
	openStream func() (net.Conn, string, error)
}

func NewGPUGateway(engine *Engine, logger *proxy.LogBuffer, cfg *config.ClientConfig, version, dataDir string) *GPUGateway {
	g := &GPUGateway{
		engine:       engine,
		logger:       logger,
		cfg:          cfg,
		version:      version,
		dataDir:      dataDir,
		credFile:     gpuGatewayDataPath(dataDir, gpuGatewayCredentialFileName),
		stateFile:    gpuGatewayDataPath(dataDir, gpuGatewayStateFileName),
		hostsFile:    gpuGatewayDataPath(dataDir, gpuGatewayHostsFileName),
		templateFile: gpuGatewayDataPath(dataDir, gpuTemplateStoreFileName),
		receipts:     make(map[string]*gpuGatewayReceipt),
		health:       make(map[string]gpuHostHealth),
		telemetry:    make(map[string]gpucontrol.GPUHost),
		pairSessions: make(map[string]*gpuPairSession),
		wakeCh:       make(chan struct{}, 1),
		now:          time.Now,
		httpClient: &http.Client{
			Timeout: gpuGatewayLANTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	load := func() error {
		cred, err := loadGPUGatewayCredential(g.credFile)
		if err != nil {
			return err
		}
		hosts, err := loadGPUGatewayHosts(g.hostsFile)
		if err != nil {
			return err
		}
		templates, err := loadGPUTemplates(g.templateFile)
		if err != nil {
			return err
		}
		receipts, err := loadGPUGatewayReceipts(g.stateFile)
		if err != nil {
			return err
		}
		g.cred, g.hosts, g.templates, g.receipts = cred, hosts, templates, receipts
		return nil
	}
	if err := load(); err != nil {
		g.initErr = err
		g.lastErr = "初始化失败: " + gpucontrol.CleanText(err.Error(), 120)
	} else {
		// Any receipt left in running state after a process restart is marked
		// interrupted and never executed again automatically.
		changed := false
		for id, r := range g.receipts {
			if r.Phase == "running" {
				r.Phase = "done"
				r.ResultState = gpucontrol.StateInterrupted
				r.FinishedAtTs = g.now().Unix()
				r.PendingReport = true
				g.receipts[id] = r
				changed = true
			}
		}
		if changed {
			if err := saveGPUGatewayReceipts(g.stateFile, g.receipts); err != nil {
				g.logWarn("GPU 网关回执恢复保存失败: %v", err)
			}
		}
	}
	for _, h := range g.hosts {
		g.health[h.HostID] = gpuHostHealth{}
	}
	return g
}

func (g *GPUGateway) logInfo(format string, args ...any) {
	if g.logger != nil {
		g.logger.Info("gpu", format, args...)
	}
}

func (g *GPUGateway) logWarn(format string, args ...any) {
	if g.logger != nil {
		g.logger.Warn("gpu", format, args...)
	}
}

func (g *GPUGateway) wake() {
	select {
	case g.wakeCh <- struct{}{}:
	default:
	}
}

func (g *GPUGateway) cfgFlags() (enabled, allowTuning, allowHostReboot bool, pollSec int, mux bool) {
	if g.cfg == nil {
		return false, false, false, 10, false
	}
	g.cfg.RLock()
	defer g.cfg.RUnlock()
	pollSec = g.cfg.GPUPollIntervalSec
	if pollSec < 5 || pollSec > 60 {
		pollSec = 10
	}
	return g.cfg.GPUGatewayEnabled, g.cfg.GPUAllowTuning, g.cfg.GPUAllowHostReboot, pollSec, g.cfg.MuxEnabled
}

func (g *GPUGateway) hasCred() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cred != nil
}

func (g *GPUGateway) hasInitErr() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.initErr != nil
}

func (g *GPUGateway) setLastError(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err == nil {
		g.lastErr = ""
		return
	}
	g.lastErr = gpucontrol.CleanText(err.Error(), 160)
}

func (g *GPUGateway) Status() GPUGatewayStatus {
	enabled, allowTuning, allowHostReboot, pollSec, mux := g.cfgFlags()
	g.mu.Lock()
	defer g.mu.Unlock()
	st := GPUGatewayStatus{
		Enabled:         enabled,
		AllowTuning:     allowTuning,
		AllowHostReboot: allowHostReboot,
		PollIntervalSec: pollSec,
		Enrolled:        g.cred != nil,
		Ready:           g.initErr == nil && g.cred != nil,
		TransportReady:  mux,
		Hosts:           make([]GPUGatewayHostView, 0, len(g.hosts)),
		Templates:       make([]gpucontrol.TemplateRedactedPreview, 0, len(g.templates)),
		LastSyncTs:      g.lastSyncTs,
		LastInventoryTs: g.lastInventoryTs,
		LastError:       g.lastErr,
	}
	if g.cred != nil {
		st.AgentID = g.cred.AgentID
		st.SiteID = g.cred.SiteID
		st.SiteName = g.cred.SiteName
		st.ServerID = g.cred.ServerID
	}
	for _, h := range g.hosts {
		health := g.health[h.HostID]
		hv := GPUGatewayHostView{
			HostID: h.HostID, Addr: h.Addr, DisplayName: h.DisplayName, Local: h.Local,
			Hostname: health.Hostname, Online: health.Online, LastSeenTs: health.LastSeenTs, LastError: health.LastError,
		}
		if tel, ok := g.telemetry[h.HostID]; ok {
			tc := cloneGPUHostTelemetry(tel)
			tc.Online = health.Online
			if health.LastSeenTs > 0 {
				tc.LastSeenTs = health.LastSeenTs
			}
			hv.Telemetry = &tc
		}
		st.Hosts = append(st.Hosts, hv)
	}
	for _, t := range g.templates {
		st.Templates = append(st.Templates, t.Redacted())
	}
	for _, r := range g.receipts {
		if r.PendingReport || r.Phase == "running" {
			st.ActiveOperations++
		}
	}
	return st
}

func (g *GPUGateway) requireConfig() error {
	if g == nil || g.engine == nil || g.engine.cfg == nil || g.cfg == nil {
		return errors.New("GPU 网关未初始化")
	}
	return nil
}

func (g *GPUGateway) saveConfigRollback(apply func(*config.ClientConfig), revert func(*config.ClientConfig)) error {
	g.cfg.Lock()
	apply(g.cfg)
	g.cfg.Unlock()
	if err := g.cfg.Save(); err != nil {
		g.cfg.Lock()
		revert(g.cfg)
		g.cfg.Unlock()
		return errors.New("保存 GPU 网关本地开关失败")
	}
	g.wake()
	return nil
}

// SetEnabled toggles the local gateway opt-in. Enrollment alone never enables it.
func (g *GPUGateway) SetEnabled(enabled bool) error {
	if err := g.requireConfig(); err != nil {
		return err
	}
	if enabled {
		g.mu.Lock()
		ok := g.cred != nil && g.initErr == nil
		g.mu.Unlock()
		if !ok {
			return errors.New("尚未完成 GPU 控制服务端纳管")
		}
		if _, _, _, _, mux := g.cfgFlags(); !mux {
			return errControlNoMux
		}
	}
	return g.saveConfigRollback(
		func(c *config.ClientConfig) { c.GPUGatewayEnabled = enabled },
		func(c *config.ClientConfig) { c.GPUGatewayEnabled = !enabled },
	)
}

func (g *GPUGateway) SetAllowTuning(enabled bool) error {
	if err := g.requireConfig(); err != nil {
		return err
	}
	if enabled {
		if _, _, _, _, mux := g.cfgFlags(); !mux {
			return errControlNoMux
		}
	}
	return g.saveConfigRollback(
		func(c *config.ClientConfig) { c.GPUAllowTuning = enabled },
		func(c *config.ClientConfig) { c.GPUAllowTuning = !enabled },
	)
}

func (g *GPUGateway) SetAllowHostReboot(enabled bool) error {
	if err := g.requireConfig(); err != nil {
		return err
	}
	if enabled {
		if _, _, _, _, mux := g.cfgFlags(); !mux {
			return errControlNoMux
		}
	}
	return g.saveConfigRollback(
		func(c *config.ClientConfig) { c.GPUAllowHostReboot = enabled },
		func(c *config.ClientConfig) { c.GPUAllowHostReboot = !enabled },
	)
}

func (g *GPUGateway) SetPollInterval(sec int) error {
	if err := g.requireConfig(); err != nil {
		return err
	}
	if sec < 5 || sec > 60 {
		return errors.New("轮询间隔必须在 5-60 秒之间")
	}
	g.cfg.Lock()
	old := g.cfg.GPUPollIntervalSec
	g.cfg.GPUPollIntervalSec = sec
	g.cfg.Unlock()
	if err := g.cfg.Save(); err != nil {
		g.cfg.Lock()
		g.cfg.GPUPollIntervalSec = old
		g.cfg.Unlock()
		return errors.New("保存 GPU 网关轮询间隔失败")
	}
	g.wake()
	return nil
}

// Run loops while the gateway is enabled and enrolled. Errors back off up to
// 60 seconds; wakeCh makes local config/host changes take effect immediately.
func (g *GPUGateway) Run(stopCh <-chan struct{}) {
	backoff := 2 * time.Second
	for {
		select {
		case <-stopCh:
			return
		default:
		}
		enabled, _, _, pollSec, _ := g.cfgFlags()
		if !enabled || !g.hasCred() || g.hasInitErr() {
			backoff = 2 * time.Second
			select {
			case <-stopCh:
				return
			case <-g.wakeCh:
			case <-time.After(2 * time.Second):
			}
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		err := g.RunOnce(ctx)
		cancel()
		if err != nil {
			g.setLastError(err)
			wait := backoff
			if wait < time.Second {
				wait = time.Second
			}
			backoff *= 2
			if backoff > 60*time.Second {
				backoff = 60 * time.Second
			}
			select {
			case <-stopCh:
				return
			case <-g.wakeCh:
			case <-time.After(wait):
			}
			continue
		}
		backoff = 2 * time.Second
		select {
		case <-stopCh:
			return
		case <-g.wakeCh:
		case <-time.After(time.Duration(pollSec) * time.Second):
		}
	}
}

func (g *GPUGateway) capabilities() []string {
	_, allowTuning, allowHostReboot, _, _ := g.cfgFlags()
	out := []string{"inventory", "miner_control", "template_apply"}
	if allowTuning {
		out = append(out, "tuning")
	}
	if allowHostReboot {
		out = append(out, "host_reboot")
	}
	return out
}

func (g *GPUGateway) pendingUpdates() ([]gpucontrol.OperationUpdate, []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make([]string, 0)
	for id, r := range g.receipts {
		if r.Phase == "done" && r.PendingReport {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	updates := make([]gpucontrol.OperationUpdate, 0, len(ids))
	for _, id := range ids {
		r := g.receipts[id]
		updates = append(updates, gpucontrol.OperationUpdate{
			ID: r.OperationID, State: r.ResultState, Results: append([]gpucontrol.OperationResult(nil), r.Results...),
		})
	}
	return updates, ids
}

func (g *GPUGateway) clearPendingReports(ids []string) {
	if len(ids) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range ids {
		if r := g.receipts[id]; r != nil {
			r.PendingReport = false
		}
	}
	if err := saveGPUGatewayReceipts(g.stateFile, g.receipts); err != nil {
		g.lastErr = "保存 GPU 网关回执失败"
	}
}

// RunOnce performs one pull cycle: collect LAN inventory, sync with the server,
// report pending receipts and execute at most one dispatched operation.
func (g *GPUGateway) RunOnce(ctx context.Context) error {
	g.opMu.Lock()
	defer g.opMu.Unlock()
	if err := g.requireConfig(); err != nil {
		return err
	}
	enabled, _, _, _, mux := g.cfgFlags()
	if !enabled {
		return errors.New("GPU 网关未启用")
	}
	if !mux {
		return errControlNoMux
	}
	g.mu.Lock()
	initErr := g.initErr
	cred := g.cred
	g.mu.Unlock()
	if initErr != nil {
		return initErr
	}
	if cred == nil {
		return errors.New("GPU 网关尚未纳管")
	}
	g.syncLocalHost(ctx)

	snap := g.collectInventory(ctx)
	updates, sentIDs := g.pendingUpdates()
	req := gpucontrol.SyncRequest{
		AgentVersion:      g.version,
		Capabilities:      g.capabilities(),
		TemplateSummaries: g.TemplateSummaries(),
		Inventory:         &snap,
		Updates:           updates,
	}
	reply, err := g.exchangeControl(ctx, gpucontrol.TypeSync, req, cred)
	if err != nil {
		return err
	}
	var sr gpucontrol.SyncReply
	if err := json.Unmarshal(reply.Payload, &sr); err != nil {
		return errors.New("解析 GPU 同步响应失败")
	}
	if !sr.Accepted {
		return errors.New("GPU 控制服务端未接受同步")
	}
	g.clearPendingReports(sentIDs)
	g.mu.Lock()
	g.lastSyncTs = g.now().Unix()
	g.lastErr = ""
	g.mu.Unlock()
	if len(sr.Pending) > 1 {
		return errors.New("GPU 控制服务端一次返回了多个待执行任务")
	}
	if len(sr.Pending) == 1 {
		return g.handleDispatch(ctx, sr.Pending[0])
	}
	return nil
}

func (g *GPUGateway) openControlStream(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var conn net.Conn
	var route string
	var err error
	if g.openStream != nil {
		conn, route, err = g.openStream()
	} else {
		conn, route, err = g.engine.openTunnelConn(0)
	}
	if err != nil {
		return nil, fmt.Errorf("打开 GPU 控制加密流失败: %w", err)
	}
	if route != "mux" {
		_ = conn.Close()
		return nil, errControlNoMux
	}
	deadline := time.Now().Add(gpuGatewayControlLimit)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func writeGPUEnvelope(conn net.Conn, env gpucontrol.Envelope) error {
	if err := gpucontrol.WriteJSONLine(conn, env); err != nil {
		return fmt.Errorf("发送 GPU 控制请求失败: %w", err)
	}
	return nil
}

func readGPUReply(br *bufio.Reader) (gpucontrol.Reply, error) {
	var reply gpucontrol.Reply
	line, err := gpucontrol.ReadLine(br, gpucontrol.MaxControlReply)
	if err != nil {
		return reply, fmt.Errorf("读取 GPU 控制响应失败: %w", err)
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return reply, fmt.Errorf("解析 GPU 控制响应失败: %w", err)
	}
	return reply, nil
}

func (g *GPUGateway) rawRoundTrip(ctx context.Context, env gpucontrol.Envelope) (gpucontrol.Reply, error) {
	conn, err := g.openControlStream(ctx)
	if err != nil {
		return gpucontrol.Reply{}, err
	}
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 16*1024)
	if err := writeGPUEnvelope(conn, env); err != nil {
		return gpucontrol.Reply{}, err
	}
	return readGPUReply(br)
}

func (g *GPUGateway) verifyServerReply(reply gpucontrol.Reply, cred *gpuGatewayCredential, requestID string) error {
	if reply.Protocol != gpucontrol.Protocol {
		return errors.New("GPU 控制服务端协议不匹配")
	}
	pub, err := gpuCredentialServerKey(cred)
	if err != nil {
		return err
	}
	if !gpucontrol.VerifyReply(pub, reply) {
		return errors.New("GPU 控制服务端响应签名无效")
	}
	if reply.RequestID != requestID || reply.ServerID != cred.ServerID {
		return errors.New("GPU 控制服务端响应绑定不匹配")
	}
	if !reply.OK {
		return &gpuGatewayServerError{Code: reply.ErrorCode, Message: gpucontrol.CleanText(reply.Error, 160)}
	}
	return nil
}

func (g *GPUGateway) exchangeControl(ctx context.Context, typ string, payload any, cred *gpuGatewayCredential) (gpucontrol.Reply, error) {
	var empty gpucontrol.Reply
	if cred == nil {
		g.mu.Lock()
		cred = g.cred
		g.mu.Unlock()
	}
	if cred == nil {
		return empty, errors.New("GPU 网关尚未纳管")
	}
	conn, err := g.openControlStream(ctx)
	if err != nil {
		return empty, err
	}
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 16*1024)
	req1, err := gpucontrol.NewRequestID()
	if err != nil {
		return empty, err
	}
	if err := writeGPUEnvelope(conn, gpucontrol.Envelope{
		Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeChallenge, AgentID: cred.AgentID, RequestID: req1,
	}); err != nil {
		return empty, err
	}
	r1, err := readGPUReply(br)
	if err != nil {
		return empty, err
	}
	if err := g.verifyServerReply(r1, cred, req1); err != nil {
		return empty, err
	}
	var challenge gpucontrol.ChallengeReply
	if err := json.Unmarshal(r1.Payload, &challenge); err != nil || challenge.Challenge == "" {
		return empty, errors.New("GPU 控制服务端 challenge 响应无效")
	}
	if challenge.ServerID != cred.ServerID {
		return empty, errors.New("GPU 控制服务端 challenge 绑定不匹配")
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return empty, fmt.Errorf("编码 GPU 控制请求失败: %w", err)
	}
	req2, err := gpucontrol.NewRequestID()
	if err != nil {
		return empty, err
	}
	env := gpucontrol.Envelope{
		Protocol: gpucontrol.Protocol, Type: typ, AgentID: cred.AgentID,
		RequestID: req2, Challenge: challenge.Challenge, Payload: rawPayload,
	}
	priv, err := gpuCredentialAgentKey(cred)
	if err != nil {
		return empty, err
	}
	if err := gpucontrol.SignEnvelope(priv, &env); err != nil {
		return empty, err
	}
	if err := writeGPUEnvelope(conn, env); err != nil {
		return empty, err
	}
	r2, err := readGPUReply(br)
	if err != nil {
		return empty, err
	}
	if err := g.verifyServerReply(r2, cred, req2); err != nil {
		return empty, err
	}
	return r2, nil
}

// Enroll redeems a one-time GPU control enrollment token and pins the server's
// signing key. Enrollment never enables the gateway or any write capability.
func (g *GPUGateway) Enroll(ctx context.Context, token string) error {
	if err := g.requireConfig(); err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if !gpucontrol.ValidEnrollmentToken(token) {
		return errors.New("接入码格式无效")
	}
	if _, _, _, _, mux := g.cfgFlags(); !mux {
		return errControlNoMux
	}
	g.opMu.Lock()
	defer g.opMu.Unlock()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return errors.New("生成 GPU 网关密钥失败")
	}
	req1, err := gpucontrol.NewRequestID()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(gpucontrol.EnrollRequest{
		Token: token, AgentName: "site-gpu-gateway", AgentVersion: g.version, PublicKey: pub,
	})
	if err != nil {
		return errors.New("编码 GPU 网关纳管请求失败")
	}
	env := gpucontrol.Envelope{
		Protocol: gpucontrol.Protocol, Type: gpucontrol.TypeEnroll, RequestID: req1, Payload: payload,
	}
	if err := gpucontrol.SignEnvelope(priv, &env); err != nil {
		return errors.New("签名 GPU 网关纳管请求失败")
	}
	reply, err := g.rawRoundTrip(ctx, env)
	if err != nil {
		return err
	}
	if reply.Protocol != gpucontrol.Protocol || reply.Type != gpucontrol.TypeEnroll || reply.RequestID != req1 {
		return errors.New("GPU 控制服务端纳管响应无效")
	}
	if !reply.OK {
		return &gpuGatewayServerError{Code: reply.ErrorCode, Message: gpucontrol.CleanText(reply.Error, 160)}
	}
	var er gpucontrol.EnrollReply
	if err := json.Unmarshal(reply.Payload, &er); err != nil {
		return errors.New("解析 GPU 控制服务端纳管响应失败")
	}
	if !gpucontrol.ValidGatewayID(er.AgentID) || !gpucontrol.ValidSiteID(er.SiteID) || er.ServerID == "" || len(er.ServerPublicKey) != ed25519.PublicKeySize {
		return errors.New("GPU 控制服务端纳管响应字段无效")
	}
	serverPub := ed25519.PublicKey(er.ServerPublicKey)
	verify := reply
	verify.Signature = reply.Signature
	if !gpucontrol.VerifyReply(serverPub, verify) {
		return errors.New("GPU 控制服务端纳管响应签名无效")
	}
	seed, err := gpucontrol.EncodePrivateSeed(priv)
	if err != nil {
		return errors.New("保存 GPU 网关密钥失败")
	}
	cred := &gpuGatewayCredential{
		SchemaVersion:   gpuGatewayCredentialSchema,
		AgentID:         er.AgentID,
		SiteID:          er.SiteID,
		SiteName:        gpucontrol.CleanText(er.SiteName, 64),
		ServerID:        er.ServerID,
		ServerPublicKey: gpucontrol.EncodeKey(serverPub),
		PublicKey:       gpucontrol.EncodeKey(pub),
		PrivateKeySeed:  seed,
		EnrolledAtTs:    g.now().Unix(),
	}
	if err := saveGPUGatewayCredential(g.credFile, cred); err != nil {
		return errors.New("保存 GPU 网关凭据失败")
	}
	g.mu.Lock()
	g.cred = cred
	g.mu.Unlock()
	g.wake()
	return nil
}

// Unenroll disables the local gateway and removes credential and receipts but
// keeps local templates and paired host tokens.
func (g *GPUGateway) Unenroll(ctx context.Context) error {
	if err := g.requireConfig(); err != nil {
		return err
	}
	g.opMu.Lock()
	defer g.opMu.Unlock()
	_ = g.SetEnabled(false)
	g.mu.Lock()
	cred := g.cred
	g.mu.Unlock()
	if cred != nil {
		uctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_, _ = g.exchangeControl(uctx, gpucontrol.TypeUnenroll, struct{}{}, cred)
		cancel()
	}
	g.mu.Lock()
	g.cred = nil
	g.receipts = make(map[string]*gpuGatewayReceipt)
	g.mu.Unlock()
	_ = removeIfExists(g.credFile)
	_ = removeIfExists(g.stateFile)
	g.wake()
	return nil
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// lanCall performs one signed LAN HTTP request to a paired GPU Agent and
// verifies the signed response. Secrets never appear in returned errors.
func (g *GPUGateway) lanCall(ctx context.Context, host gpuHostEntry, method, path string, body []byte) (gpucontrol.LANResponse, error) {
	var out gpucontrol.LANResponse
	if host.Addr == "" || len(host.Token) < 32 {
		return out, errors.New("主机配对信息无效")
	}
	endpoint := "http://" + host.Addr + path
	ts := g.now().Unix()
	nonce, err := randomHex16()
	if err != nil {
		return out, errors.New("生成请求随机数失败")
	}
	sig := gpucontrol.SignLANRequest([]byte(host.Token), method, path, ts, nonce, body)
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return out, errors.New("构造 GPU Agent 请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(gpucontrol.LANHeaderTimestamp, fmt.Sprintf("%d", ts))
	req.Header.Set(gpucontrol.LANHeaderNonce, nonce)
	req.Header.Set(gpucontrol.LANHeaderSignature, sig)
	resp, err := g.httpClient.Do(req)
	if err != nil {
		return out, errors.New("GPU Agent 不可达")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, gpuGatewayMaxLANResp+1))
	if err != nil {
		return out, errors.New("读取 GPU Agent 响应失败")
	}
	if len(raw) > gpuGatewayMaxLANResp {
		return out, errors.New("GPU Agent 响应超过大小上限")
	}
	rsig := resp.Header.Get(gpucontrol.LANHeaderResponseSignature)
	if err := gpucontrol.VerifyLANResponse([]byte(host.Token), nonce, resp.StatusCode, raw, rsig); err != nil {
		return out, errors.New("GPU Agent 响应签名无效")
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, errors.New("解析 GPU Agent 响应失败")
	}
	return out, nil
}

func randomHex16() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func validateHostAddr(addr string) error {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil || host == "" {
		return errors.New("主机地址必须是 IP:端口 格式")
	}
	if ip := net.ParseIP(host); ip == nil {
		// Allow LAN hostnames but never URLs, paths or credentials.
		for _, r := range host {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
				continue
			}
			return errors.New("主机地址无效")
		}
	}
	var port int
	if _, err := fmt.Sscanf(portText, "%d", &port); err != nil || port < 1 || port > 65535 || fmt.Sprintf("%d", port) != portText {
		return errors.New("主机端口无效")
	}
	return nil
}

func hostIPFromAddr(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return ""
}

// AddHost pairs a LAN GPU Agent after verifying the token with GET /v1/hello.
// The token is stored only in the local 0600 hosts file and never returned.
func (g *GPUGateway) AddHost(ctx context.Context, addr, token, displayName string) (GPUGatewayHostView, error) {
	return g.addHostWithLocal(ctx, addr, token, displayName, false)
}

func (g *GPUGateway) addHostWithLocal(ctx context.Context, addr, token, displayName string, local bool) (GPUGatewayHostView, error) {
	var view GPUGatewayHostView
	addr = strings.TrimSpace(addr)
	token = strings.TrimSpace(token)
	displayName = gpucontrol.CleanText(displayName, 64)
	if err := validateHostAddr(addr); err != nil {
		return view, err
	}
	if len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, " \t\r\n") {
		return view, errors.New("主机令牌长度必须为 32-256 位")
	}
	entry := gpuHostEntry{HostID: "", Addr: addr, Token: token, DisplayName: displayName, Local: local}
	resp, err := g.lanCall(ctx, entry, http.MethodGet, "/v1/hello", nil)
	if err != nil {
		return view, err
	}
	if !resp.OK || resp.Hello == nil || !gpucontrol.ValidHostID(resp.Hello.HostID) {
		if resp.ErrorCode != "" {
			return view, errors.New("GPU Agent 拒绝连接: " + gpucontrol.CleanText(resp.ErrorCode, 48))
		}
		return view, errors.New("GPU Agent 身份响应无效")
	}
	entry.HostID = resp.Hello.HostID
	if entry.DisplayName == "" {
		entry.DisplayName = gpucontrol.CleanText(resp.Hello.DisplayName, 64)
	}
	if entry.DisplayName == "" {
		entry.DisplayName = gpucontrol.CleanText(resp.Hello.Hostname, 64)
	}
	entry.AddedAtTs = g.now().Unix()
	if err := func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		next := append([]gpuHostEntry(nil), g.hosts...)
		found := -1
		for i, h := range g.hosts {
			if h.HostID == entry.HostID {
				found = i
				break
			}
			if h.Addr == entry.Addr && h.HostID != entry.HostID {
				return errors.New("该地址已配对到另一台 GPU 主机")
			}
		}
		if found >= 0 {
			next[found] = entry
		} else {
			if len(next) >= gpucontrol.MaxInventoryHosts {
				return errors.New("主机数量超过上限")
			}
			next = append(next, entry)
		}
		if err := saveGPUGatewayHosts(g.hostsFile, next); err != nil {
			return errors.New("保存 GPU 主机配对失败")
		}
		g.hosts = next
		g.health[entry.HostID] = gpuHostHealth{Online: true, LastSeenTs: g.now().Unix(), Hostname: gpucontrol.CleanText(resp.Hello.Hostname, 64)}
		view = GPUGatewayHostView{
			HostID: entry.HostID, Addr: entry.Addr, DisplayName: entry.DisplayName, Local: entry.Local,
			Hostname: gpucontrol.CleanText(resp.Hello.Hostname, 64), Online: true, LastSeenTs: g.now().Unix(),
		}
		return nil
	}(); err != nil {
		return view, err
	}
	if tel, ok := g.fetchSingleHostInventory(ctx, entry); ok {
		g.setHostTelemetry(tel)
		tc := cloneGPUHostTelemetry(tel)
		view.Telemetry = &tc
	}
	g.wake()
	return view, nil
}

func (g *GPUGateway) DeleteHost(hostID string) error {
	if !gpucontrol.ValidHostID(hostID) {
		return errors.New("主机 ID 无效")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	next := make([]gpuHostEntry, 0, len(g.hosts))
	found := false
	for _, h := range g.hosts {
		if h.HostID == hostID {
			found = true
			continue
		}
		next = append(next, h)
	}
	if !found {
		return errors.New("主机不存在")
	}
	if err := saveGPUGatewayHosts(g.hostsFile, next); err != nil {
		return errors.New("保存 GPU 主机配对失败")
	}
	g.hosts = next
	delete(g.health, hostID)
	delete(g.telemetry, hostID)
	g.wake()
	return nil
}

func (g *GPUGateway) TestHost(ctx context.Context, hostID string) (GPUGatewayHostView, error) {
	var view GPUGatewayHostView
	g.mu.Lock()
	var host gpuHostEntry
	found := false
	for _, h := range g.hosts {
		if h.HostID == hostID {
			host, found = h, true
			break
		}
	}
	disp := host.DisplayName
	g.mu.Unlock()
	if !found {
		return view, errors.New("主机不存在")
	}
	resp, err := g.lanCall(ctx, host, http.MethodGet, "/v1/hello", nil)
	if err != nil {
		g.setHostHealth(host.HostID, false, "", err.Error())
		return view, err
	}
	if !resp.OK || resp.Hello == nil || resp.Hello.HostID != host.HostID {
		g.setHostHealth(host.HostID, false, "", "identity_mismatch")
		return view, errors.New("GPU Agent 身份校验失败")
	}
	hostname := gpucontrol.CleanText(resp.Hello.Hostname, 64)
	g.setHostHealth(host.HostID, true, hostname, "")
	view = GPUGatewayHostView{
		HostID: host.HostID, Addr: host.Addr, DisplayName: disp, Local: host.Local, Hostname: hostname, Online: true, LastSeenTs: g.now().Unix(),
	}
	if tel, ok := g.fetchSingleHostInventory(ctx, host); ok {
		g.setHostTelemetry(tel)
		tc := cloneGPUHostTelemetry(tel)
		view.Telemetry = &tc
	}
	return view, nil
}

// RefreshHosts syncs the optional embedded local node and polls all paired LAN
// GPU agents so the local UI can inspect live telemetry even before server
// enrollment or between sync intervals.
func (g *GPUGateway) RefreshHosts(ctx context.Context) gpucontrol.InventorySnapshot {
	g.syncLocalHost(ctx)
	return g.collectInventory(ctx)
}

func cloneGPUHostTelemetry(h gpucontrol.GPUHost) gpucontrol.GPUHost {
	cp := h
	if len(h.Capabilities.TuningBackends) > 0 {
		cp.Capabilities.TuningBackends = append([]string(nil), h.Capabilities.TuningBackends...)
	}
	if len(h.GPUs) > 0 {
		cp.GPUs = append([]gpucontrol.GPUDevice(nil), h.GPUs...)
	}
	if len(h.Miners) > 0 {
		cp.Miners = make([]gpucontrol.GPUMinerInstance, len(h.Miners))
		for i, m := range h.Miners {
			mc := m
			if m.PoolSummary != nil {
				ps := *m.PoolSummary
				mc.PoolSummary = &ps
			}
			cp.Miners[i] = mc
		}
	}
	return cp
}

func (g *GPUGateway) setHostTelemetry(h gpucontrol.GPUHost) {
	if !gpucontrol.ValidHostID(h.HostID) {
		return
	}
	norm := gpucontrol.NormalizeInventory(&gpucontrol.InventorySnapshot{
		CapturedAtTs: g.now().Unix(),
		Hosts:        []gpucontrol.GPUHost{h},
	})
	if norm == nil || len(norm.Hosts) == 0 {
		return
	}
	g.mu.Lock()
	g.telemetry[h.HostID] = cloneGPUHostTelemetry(norm.Hosts[0])
	g.lastInventoryTs = g.now().Unix()
	g.mu.Unlock()
}

func (g *GPUGateway) fetchSingleHostInventory(ctx context.Context, host gpuHostEntry) (gpucontrol.GPUHost, bool) {
	var empty gpucontrol.GPUHost
	resp, err := g.lanCall(ctx, host, http.MethodGet, "/v1/inventory", nil)
	if err != nil || !resp.OK || resp.Inventory == nil || len(resp.Inventory.Hosts) == 0 {
		return empty, false
	}
	for i := range resp.Inventory.Hosts {
		if resp.Inventory.Hosts[i].HostID == host.HostID {
			h := resp.Inventory.Hosts[i]
			h.Online = true
			h.Local = host.Local
			if h.DisplayName == "" {
				h.DisplayName = host.DisplayName
			}
			if h.LANIP == "" {
				h.LANIP = hostIPFromAddr(host.Addr)
			}
			if h.LastSeenTs == 0 {
				h.LastSeenTs = g.now().Unix()
			}
			return h, true
		}
	}
	return empty, false
}

func (g *GPUGateway) setHostHealth(hostID string, online bool, hostname, errCode string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	h := g.health[hostID]
	h.Online = online
	if online {
		h.LastSeenTs = g.now().Unix()
		h.LastError = ""
		if hostname != "" {
			h.Hostname = hostname
		}
	} else {
		h.LastError = gpucontrol.CleanText(errCode, 64)
	}
	g.health[hostID] = h
}

func (g *GPUGateway) collectInventory(ctx context.Context) gpucontrol.InventorySnapshot {
	now := g.now()
	g.mu.Lock()
	hosts := append([]gpuHostEntry(nil), g.hosts...)
	prevHealth := make(map[string]gpuHostHealth, len(g.health))
	for k, v := range g.health {
		prevHealth[k] = v
	}
	g.mu.Unlock()

	outHosts := make([]gpucontrol.GPUHost, 0, len(hosts))
	for _, host := range hosts {
		resp, err := g.lanCall(ctx, host, http.MethodGet, "/v1/inventory", nil)
		if err != nil {
			g.setHostHealth(host.HostID, false, prevHealth[host.HostID].Hostname, "unreachable")
			outHosts = append(outHosts, gpucontrol.GPUHost{
				HostID: host.HostID, DisplayName: host.DisplayName, Hostname: prevHealth[host.HostID].Hostname,
				LANIP: hostIPFromAddr(host.Addr), Online: false, Local: host.Local,
			})
			continue
		}
		if !resp.OK || resp.Inventory == nil || len(resp.Inventory.Hosts) == 0 {
			code := gpucontrol.CleanText(resp.ErrorCode, 48)
			if code == "" {
				code = "inventory_unavailable"
			}
			g.setHostHealth(host.HostID, false, prevHealth[host.HostID].Hostname, code)
			outHosts = append(outHosts, gpucontrol.GPUHost{
				HostID: host.HostID, DisplayName: host.DisplayName, Hostname: prevHealth[host.HostID].Hostname,
				LANIP: hostIPFromAddr(host.Addr), Online: false, Local: host.Local,
			})
			continue
		}
		var found *gpucontrol.GPUHost
		for i := range resp.Inventory.Hosts {
			if resp.Inventory.Hosts[i].HostID == host.HostID {
				found = &resp.Inventory.Hosts[i]
				break
			}
		}
		if found == nil {
			g.setHostHealth(host.HostID, false, prevHealth[host.HostID].Hostname, "identity_mismatch")
			outHosts = append(outHosts, gpucontrol.GPUHost{
				HostID: host.HostID, DisplayName: host.DisplayName, Hostname: prevHealth[host.HostID].Hostname,
				LANIP: hostIPFromAddr(host.Addr), Online: false, Local: host.Local,
			})
			continue
		}
		h := *found
		h.Online = true
		h.Local = host.Local
		if h.DisplayName == "" {
			h.DisplayName = host.DisplayName
		}
		if h.LANIP == "" {
			h.LANIP = hostIPFromAddr(host.Addr)
		}
		if h.LastSeenTs == 0 {
			h.LastSeenTs = now.Unix()
		}
		g.setHostHealth(host.HostID, true, h.Hostname, "")
		g.setHostTelemetry(h)
		outHosts = append(outHosts, h)
	}
	snap := &gpucontrol.InventorySnapshot{CapturedAtTs: now.Unix(), Hosts: outHosts}
	norm := gpucontrol.NormalizeInventory(snap)
	if norm == nil {
		norm = &gpucontrol.InventorySnapshot{CapturedAtTs: now.Unix()}
	}
	g.mu.Lock()
	g.lastInventoryTs = now.Unix()
	g.mu.Unlock()
	return *norm
}
