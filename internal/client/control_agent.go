package client

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
)

var (
	errControlDisabled          = errors.New("远程群控未开启")
	errControlNotEnrolled       = errors.New("尚未完成服务端群控纳管")
	errControlNoMux             = errors.New("群控 ControlAgent 需要已启用的 Mux 加密隧道")
	errControlServerUnsupported = errors.New("服务端不支持或未启用群控协议")
)

type controlServerError struct {
	Code    string
	Message string
}

func (e *controlServerError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("服务端拒绝控制请求（%s）: %s", e.Code, e.Message)
	}
	return fmt.Sprintf("服务端拒绝控制请求（%s）", e.Code)
}

func (e *controlServerError) Unwrap() error {
	if e.Code == "agent_revoked" {
		return errControlNotEnrolled
	}
	return nil
}

// ControlAgentStatus is safe to return from the local console API: it never
// contains the private key, enrollment token or raw signature material.
type ControlAgentStatus struct {
	Protocol             string `json:"protocol"`
	RemoteEnabled        bool   `json:"remote_control_enabled"`
	AllowRemoteNetwork   bool   `json:"allow_remote_network"`
	Enrolled             bool   `json:"enrolled"`
	Ready                bool   `json:"ready"`
	TransportReady       bool   `json:"transport_ready"`
	AgentID              string `json:"agent_id,omitempty"`
	SiteID               string `json:"site_id,omitempty"`
	SiteName             string `json:"site_name,omitempty"`
	ServerID             string `json:"server_id,omitempty"`
	EnrolledAtTs         int64  `json:"enrolled_at_ts,omitempty"`
	PollIntervalSec      int    `json:"poll_interval_sec"`
	LastPollAtTs         int64  `json:"last_poll_at_ts,omitempty"`
	LastSuccessAtTs      int64  `json:"last_success_at_ts,omitempty"`
	LastError            string `json:"last_error,omitempty"`
	ConsecutiveFailures  int    `json:"consecutive_failures,omitempty"`
	PendingLocalReceipts int    `json:"pending_local_receipts,omitempty"`
	ServerUnsupported    bool   `json:"server_unsupported,omitempty"`
	InitError            string `json:"init_error,omitempty"`
}

// controlFleet is the narrow local execution surface used by ControlAgent.
// *miner.Manager is the production implementation; tests inject a deterministic
// synthetic ledger without touching real miner interfaces.
type controlFleet interface {
	Snapshot() miner.FleetStateSnapshot
	RefreshIPsDetailed(ips []string) []miner.RefreshTargetResult
}

// ControlAgent is the site-side executor. It uses only the already configured
// encrypted Mux control stream (targetPort 0), verifies a server challenge
// before signing, and hands only read-only refresh work to miner.Manager.
type ControlAgent struct {
	engine  *Engine
	fleet   controlFleet
	logger  *proxy.LogBuffer
	version string

	credentialPath   string
	statePath        string
	poolTemplatePath string

	opMu sync.Mutex
	mu   sync.Mutex

	cred                *controlCredential
	receipts            map[string]*controlReceipt
	poolTemplates       map[string]*fleetcontrol.PoolTemplate
	initErr             error
	lastPollAtTs        int64
	lastSuccessAtTs     int64
	lastError           string
	consecutiveFailure  int
	serverUnsupported   bool
	lastInventoryDigest string
	lastInventorySentAt int64

	wakeCh chan struct{}
}

func NewControlAgent(engine *Engine, fleet *miner.Manager, logger *proxy.LogBuffer, version, dataDir string) *ControlAgent {
	a := &ControlAgent{
		engine: engine, logger: logger, version: version,
		credentialPath:   filepath.Join(dataDir, "control-agent.json"),
		statePath:        filepath.Join(dataDir, "control-agent-state.json"),
		poolTemplatePath: filepath.Join(dataDir, "control-pool-templates.json"),
		receipts:         make(map[string]*controlReceipt),
		poolTemplates:    make(map[string]*fleetcontrol.PoolTemplate),
		wakeCh:           make(chan struct{}, 1),
	}
	if fleet != nil {
		a.fleet = fleet
	}
	cred, err := loadControlCredential(a.credentialPath)
	if err != nil {
		a.initErr = err
		return a
	}
	a.cred = cred
	receipts, err := loadControlAgentState(a.statePath)
	if err != nil {
		a.initErr = err
		return a
	}
	a.receipts = receipts
	templates, err := loadControlPoolTemplates(a.poolTemplatePath)
	if err != nil {
		a.initErr = err
		return a
	}
	a.poolTemplates = templates
	return a
}

func (a *ControlAgent) isEnabled() bool {
	if a == nil || a.engine == nil || a.engine.cfg == nil {
		return false
	}
	a.engine.cfg.RLock()
	defer a.engine.cfg.RUnlock()
	return a.engine.cfg.RemoteControlEnabled
}

func (a *ControlAgent) pollInterval() time.Duration {
	a.engine.cfg.RLock()
	sec := a.engine.cfg.ControlPollIntervalSec
	a.engine.cfg.RUnlock()
	if sec < 5 {
		sec = 10
	}
	if sec > 60 {
		sec = 60
	}
	return time.Duration(sec) * time.Second
}

func (a *ControlAgent) wake() {
	if a == nil {
		return
	}
	select {
	case a.wakeCh <- struct{}{}:
	default:
	}
}

func (a *ControlAgent) Status() ControlAgentStatus {
	if a == nil {
		return ControlAgentStatus{Protocol: fleetcontrol.Protocol}
	}
	enabled := a.isEnabled()
	interval := 10
	transport := false
	allowNetwork := false
	if a.engine != nil && a.engine.cfg != nil {
		a.engine.cfg.RLock()
		interval = a.engine.cfg.ControlPollIntervalSec
		transport = a.engine.cfg.MuxEnabled
		allowNetwork = a.engine.cfg.AllowRemoteNetwork
		a.engine.cfg.RUnlock()
	}
	if interval < 5 {
		interval = 10
	}
	if interval > 60 {
		interval = 60
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st := ControlAgentStatus{
		Protocol: fleetcontrol.Protocol, RemoteEnabled: enabled, AllowRemoteNetwork: allowNetwork,
		Ready: a.cred != nil && a.initErr == nil, Enrolled: a.cred != nil,
		TransportReady: transport, PollIntervalSec: interval,
		LastPollAtTs: a.lastPollAtTs, LastSuccessAtTs: a.lastSuccessAtTs,
		LastError: a.lastError, ConsecutiveFailures: a.consecutiveFailure,
		PendingLocalReceipts: len(a.receipts), ServerUnsupported: a.serverUnsupported,
	}
	if a.initErr != nil {
		st.InitError = fleetcontrol.CleanText(a.initErr.Error(), 200)
	}
	if a.cred != nil {
		st.AgentID = a.cred.AgentID
		st.SiteID = a.cred.SiteID
		st.SiteName = a.cred.SiteName
		st.ServerID = a.cred.ServerID
		st.EnrolledAtTs = a.cred.EnrolledAtTs
	}
	return st
}

func (a *ControlAgent) recordSuccess() {
	a.mu.Lock()
	a.lastPollAtTs = time.Now().UnixMilli()
	a.lastSuccessAtTs = a.lastPollAtTs
	a.lastError = ""
	a.consecutiveFailure = 0
	a.serverUnsupported = false
	a.mu.Unlock()
}

func (a *ControlAgent) recordFailure(err error) {
	if err == nil {
		return
	}
	a.mu.Lock()
	a.lastPollAtTs = time.Now().UnixMilli()
	a.consecutiveFailure++
	a.lastError = fleetcontrol.CleanText(err.Error(), 240)
	if errors.Is(err, errControlServerUnsupported) {
		a.serverUnsupported = true
	}
	a.mu.Unlock()
}

func (a *ControlAgent) credentialSnapshot() *controlCredential {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cred == nil {
		return nil
	}
	cp := *a.cred
	return &cp
}

// Run polls while locally enabled and enrolled. Disabled, unenrolled, non-Mux
// and unsupported-server states never fall back to another transport.
func (a *ControlAgent) Run(stopCh <-chan struct{}) {
	if a == nil {
		return
	}
	if a.logger != nil {
		a.logger.Info("fleet", "服务端群控代理已初始化（默认关闭，需本地显式开启）")
	}
	backoff := time.Duration(0)
	failing := false
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-a.wakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(50 * time.Millisecond)
			continue
		case <-timer.C:
		}
		if !a.isEnabled() || a.credentialSnapshot() == nil {
			timer.Reset(2 * time.Second)
			continue
		}
		// A write action may wait for a bounded local miner batch to finish; the
		// individual Mux exchanges still carry their own short network deadline.
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
		err := a.RunOnce(ctx)
		cancel()
		next := a.pollInterval()
		if err != nil {
			if backoff <= 0 {
				backoff = next
			} else {
				backoff *= 2
			}
			if backoff > 60*time.Second {
				backoff = 60 * time.Second
			}
			next = backoff
			if !failing && a.logger != nil {
				a.logger.Warn("fleet", "服务端群控同步失败（将退避重试）: %v", err)
			}
			failing = true
		} else {
			if failing && a.logger != nil {
				a.logger.Info("fleet", "服务端群控同步已恢复")
			}
			failing = false
			backoff = 0
		}
		timer.Reset(next)
	}
}

// RunOnce performs one poll, executes at most one dispatched refresh, and
// reports its durable result in the same call when the network permits.
func (a *ControlAgent) RunOnce(ctx context.Context) error {
	if a == nil || a.engine == nil {
		return errors.New("群控代理未初始化")
	}
	if !a.isEnabled() {
		return errControlDisabled
	}
	a.mu.Lock()
	initErr := a.initErr
	hasCred := a.cred != nil
	a.mu.Unlock()
	if initErr != nil {
		return initErr
	}
	if !hasCred {
		return errControlNotEnrolled
	}
	a.engine.cfg.RLock()
	mux := a.engine.cfg.MuxEnabled
	a.engine.cfg.RUnlock()
	if !mux {
		return errControlNoMux
	}
	if ctx == nil {
		ctx = context.Background()
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	if err := a.markStaleRunningAsInterrupted(); err != nil {
		a.recordFailure(err)
		return err
	}
	inv := a.buildInventorySnapshot()
	invDigest := controlInventoryDigest(inv)
	templateSummaries := a.poolTemplateSummaries()
	a.mu.Lock()
	now := time.Now().UnixMilli()
	needInventory := invDigest != a.lastInventoryDigest || now-a.lastInventorySentAt > 5*60*1000
	req := fleetcontrol.SyncRequest{AgentVersion: a.version, Capabilities: []string{fleetcontrol.ActionRefresh}, PoolTemplates: templateSummaries}
	for _, r := range a.receipts {
		if r == nil || r.Phase != "done" {
			continue
		}
		req.Updates = append(req.Updates, fleetcontrol.OperationUpdate{ID: r.OperationID, State: r.ResultState, Results: append([]fleetcontrol.OperationResult(nil), r.Results...)})
	}
	a.mu.Unlock()
	if needInventory {
		req.Inventory = inv
	}
	reply, err := a.exchangeControl(ctx, fleetcontrol.TypeSync, req, nil)
	if err != nil {
		a.recordFailure(err)
		return err
	}
	var sr fleetcontrol.SyncReply
	if err := json.Unmarshal(reply.Payload, &sr); err != nil {
		err = fmt.Errorf("解析服务端同步响应失败: %w", err)
		a.recordFailure(err)
		return err
	}
	a.recordSuccess()
	if req.Inventory != nil {
		a.mu.Lock()
		a.lastInventoryDigest = invDigest
		a.lastInventorySentAt = time.Now().UnixMilli()
		a.mu.Unlock()
	}
	if err := a.clearAccepted(sr.Accepted); err != nil {
		a.recordFailure(err)
		return err
	}
	if len(sr.Pending) == 0 {
		return nil
	}
	if len(sr.Pending) > 1 {
		err := errors.New("服务端一次返回了多个任务，客户端拒绝并发执行")
		a.recordFailure(err)
		return err
	}
	if err := a.handleDispatch(ctx, sr.Pending[0]); err != nil {
		a.recordFailure(err)
		return err
	}
	return nil
}

func (a *ControlAgent) clearAccepted(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	for _, id := range ids {
		if r := a.receipts[id]; r != nil && r.Phase == "done" {
			delete(a.receipts, id)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := saveControlAgentState(a.statePath, a.receipts); err != nil {
		return fmt.Errorf("保存群控执行回执失败: %w", err)
	}
	return nil
}

func (a *ControlAgent) markStaleRunningAsInterrupted() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	now := time.Now().UnixMilli()
	for _, r := range a.receipts {
		if r != nil && r.Phase == "running" {
			r.Phase = "done"
			r.ResultState = fleetcontrol.StateInterrupted
			r.Results = nil
			r.FinishedAtTs = now
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := saveControlAgentState(a.statePath, a.receipts); err != nil {
		return fmt.Errorf("保存中断回执失败: %w", err)
	}
	return nil
}

// SetEnabled changes only the site-local switch. Enabling requires an existing
// enrollment credential and enabled Mux; enrollment itself never flips it.
func (a *ControlAgent) SetEnabled(enabled bool) error {
	if a == nil || a.engine == nil || a.engine.cfg == nil {
		return errors.New("群控代理未初始化")
	}
	if enabled {
		a.mu.Lock()
		ok := a.cred != nil && a.initErr == nil
		a.mu.Unlock()
		if !ok {
			return fleetErrClient("尚未完成服务端群控纳管")
		}
		a.engine.cfg.RLock()
		mux := a.engine.cfg.MuxEnabled
		a.engine.cfg.RUnlock()
		if !mux {
			return errControlNoMux
		}
	}
	a.engine.cfg.Lock()
	old := a.engine.cfg.RemoteControlEnabled
	a.engine.cfg.RemoteControlEnabled = enabled
	a.engine.cfg.Unlock()
	if err := a.engine.cfg.Save(); err != nil {
		a.engine.cfg.Lock()
		a.engine.cfg.RemoteControlEnabled = old
		a.engine.cfg.Unlock()
		return fmt.Errorf("保存远程群控开关失败: %w", err)
	}
	a.wake()
	return nil
}

// SetAllowRemoteNetwork toggles the second, independent default-off local
// gate for network/IP writes. The server switch alone is never sufficient.
func (a *ControlAgent) SetAllowRemoteNetwork(enabled bool) error {
	if a == nil || a.engine == nil || a.engine.cfg == nil {
		return errors.New("群控代理未初始化")
	}
	if enabled {
		a.engine.cfg.RLock()
		mux := a.engine.cfg.MuxEnabled
		a.engine.cfg.RUnlock()
		if !mux {
			return errControlNoMux
		}
	}
	a.engine.cfg.Lock()
	old := a.engine.cfg.AllowRemoteNetwork
	a.engine.cfg.AllowRemoteNetwork = enabled
	a.engine.cfg.Unlock()
	if err := a.engine.cfg.Save(); err != nil {
		a.engine.cfg.Lock()
		a.engine.cfg.AllowRemoteNetwork = old
		a.engine.cfg.Unlock()
		return fmt.Errorf("保存远程网络配置开关失败: %w", err)
	}
	a.wake()
	return nil
}

type controlClientError string

func (e controlClientError) Error() string { return string(e) }

func fleetErrClient(message string) error { return controlClientError(message) }

func (a *ControlAgent) openControlStream(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, route, err := a.engine.openTunnelConn(0)
	if err != nil {
		return nil, fmt.Errorf("打开群控加密流失败: %w", err)
	}
	if route != "mux" {
		_ = conn.Close()
		return nil, errControlNoMux
	}
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func writeAllControl(conn net.Conn, raw []byte) error {
	for len(raw) > 0 {
		n, err := conn.Write(raw)
		if err != nil {
			return err
		}
		raw = raw[n:]
	}
	return nil
}

func (a *ControlAgent) rawRoundTrip(ctx context.Context, env fleetcontrol.Envelope) (fleetcontrol.Reply, error) {
	conn, err := a.openControlStream(ctx)
	if err != nil {
		return fleetcontrol.Reply{}, err
	}
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 16*1024)
	if err := writeControlEnvelope(conn, env); err != nil {
		return fleetcontrol.Reply{}, err
	}
	return readControlReply(br)
}

func writeControlEnvelope(conn net.Conn, env fleetcontrol.Envelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if err := writeAllControl(conn, append(raw, '\n')); err != nil {
		return fmt.Errorf("发送群控请求失败: %w", err)
	}
	return nil
}

func readControlReply(br *bufio.Reader) (fleetcontrol.Reply, error) {
	var reply fleetcontrol.Reply
	line, err := fleetcontrol.ReadLine(br, fleetcontrol.MaxControlReply)
	if err != nil {
		return reply, fmt.Errorf("读取群控响应失败: %w", err)
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return reply, fmt.Errorf("解析群控响应失败: %w", err)
	}
	return reply, nil
}

func (a *ControlAgent) verifyServerReply(reply fleetcontrol.Reply, cred *controlCredential, requestID string) error {
	if reply.Protocol != fleetcontrol.Protocol {
		return errControlServerUnsupported
	}
	pub, err := controlCredentialServerKey(cred)
	if err != nil {
		return err
	}
	if !fleetcontrol.VerifyReply(pub, reply) {
		return errors.New("服务端群控响应签名无效")
	}
	if reply.RequestID != requestID || reply.ServerID != cred.ServerID {
		return errors.New("服务端群控响应绑定不匹配")
	}
	if !reply.OK {
		return &controlServerError{Code: reply.ErrorCode, Message: fleetcontrol.CleanText(reply.Error, 160)}
	}
	return nil
}

// exchangeControl authenticates one signed request using a fresh server
// challenge on one short encrypted Mux stream. Every server reply is verified
// against the server key pinned during enrollment.
func (a *ControlAgent) exchangeControl(ctx context.Context, typ string, payload any, forcedCred *controlCredential) (fleetcontrol.Reply, error) {
	var empty fleetcontrol.Reply
	cred := forcedCred
	if cred == nil {
		cred = a.credentialSnapshot()
	}
	if cred == nil {
		return empty, errControlNotEnrolled
	}
	conn, err := a.openControlStream(ctx)
	if err != nil {
		return empty, err
	}
	defer conn.Close()
	br := bufio.NewReaderSize(conn, 16*1024)
	req1, err := fleetcontrol.NewRequestID()
	if err != nil {
		return empty, err
	}
	if err := writeControlEnvelope(conn, fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge,
		AgentID: cred.AgentID, RequestID: req1,
	}); err != nil {
		return empty, err
	}
	r1, err := readControlReply(br)
	if err != nil {
		return empty, err
	}
	if err := a.verifyServerReply(r1, cred, req1); err != nil {
		return empty, err
	}
	var challenge fleetcontrol.ChallengeReply
	if err := json.Unmarshal(r1.Payload, &challenge); err != nil || challenge.Challenge == "" {
		return empty, errors.New("服务端 challenge 响应无效")
	}
	if challenge.ServerID != cred.ServerID {
		return empty, errors.New("服务端 challenge 绑定不匹配")
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return empty, fmt.Errorf("编码群控请求失败: %w", err)
	}
	req2, err := fleetcontrol.NewRequestID()
	if err != nil {
		return empty, err
	}
	env := fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: typ, AgentID: cred.AgentID,
		RequestID: req2, Challenge: challenge.Challenge, Payload: rawPayload,
	}
	priv, err := controlCredentialAgentKey(cred)
	if err != nil {
		return empty, err
	}
	if err := fleetcontrol.SignEnvelope(priv, &env); err != nil {
		return empty, err
	}
	if err := writeControlEnvelope(conn, env); err != nil {
		return empty, err
	}
	r2, err := readControlReply(br)
	if err != nil {
		return empty, err
	}
	if err := a.verifyServerReply(r2, cred, req2); err != nil {
		return empty, err
	}
	a.recordSuccess()
	return r2, nil
}

// Enroll redeems a one-time enrollment token and pins the server's signing key.
func (a *ControlAgent) Enroll(ctx context.Context, token string) error {
	if a == nil || a.engine == nil {
		return errors.New("群控代理未初始化")
	}
	token = strings.TrimSpace(token)
	if !fleetcontrol.ValidEnrollmentToken(token) {
		return fleetErrClient("接入码格式无效")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	a.mu.Lock()
	initErr := a.initErr
	existing := a.cred != nil
	a.mu.Unlock()
	if initErr != nil {
		return initErr
	}
	if existing {
		return fleetErrClient("客户端已完成纳管，如需更换服务端请先解除纳管")
	}
	a.engine.cfg.RLock()
	mux := a.engine.cfg.MuxEnabled
	title := a.engine.cfg.Title
	a.engine.cfg.RUnlock()
	if !mux {
		return errControlNoMux
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("生成群控代理密钥失败: %w", err)
	}
	pubText := fleetcontrol.EncodeKey(pub)
	seedText, err := fleetcontrol.EncodePrivateSeed(priv)
	if err != nil {
		return err
	}
	reqPayload := fleetcontrol.EnrollRequest{
		Token: token, AgentName: cleanControlLabel(title), ClientVersion: a.version, PublicKey: pubText,
	}
	rawPayload, err := json.Marshal(reqPayload)
	if err != nil {
		return err
	}
	reqID, err := fleetcontrol.NewRequestID()
	if err != nil {
		return err
	}
	env := fleetcontrol.Envelope{
		Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeEnroll,
		RequestID: reqID, Payload: rawPayload,
	}
	if err := fleetcontrol.SignEnvelope(priv, &env); err != nil {
		return err
	}
	reply, err := a.rawRoundTrip(ctx, env)
	if err != nil {
		a.recordFailure(err)
		return err
	}
	if reply.Protocol != fleetcontrol.Protocol {
		err := errControlServerUnsupported
		a.recordFailure(err)
		return err
	}
	if !reply.OK {
		se := &controlServerError{Code: reply.ErrorCode, Message: fleetcontrol.CleanText(reply.Error, 160)}
		a.recordFailure(se)
		return se
	}
	var er fleetcontrol.EnrollReply
	if err := json.Unmarshal(reply.Payload, &er); err != nil {
		return errors.New("服务端纳管响应无效")
	}
	if !fleetcontrol.ValidAgentID(er.AgentID) || !fleetcontrol.ValidSiteID(er.SiteID) ||
		!fleetcontrol.ValidSiteID(er.ServerID) {
		return errors.New("服务端纳管响应标识无效")
	}
	serverPub, err := fleetcontrol.DecodePublicKey(er.ServerPublicKey)
	if err != nil {
		return errors.New("服务端纳管响应公钥无效")
	}
	if !fleetcontrol.VerifyReply(serverPub, reply) || reply.ServerID != er.ServerID || reply.RequestID != reqID {
		return errors.New("服务端纳管响应签名无效")
	}
	cred := &controlCredential{
		SchemaVersion: controlCredentialSchema, AgentID: er.AgentID, SiteID: er.SiteID,
		SiteName: fleetcontrol.CleanText(er.SiteName, 64), ServerID: er.ServerID,
		ServerPublicKey: er.ServerPublicKey, PublicKey: pubText, PrivateKeySeed: seedText,
		EnrolledAtTs: time.Now().UnixMilli(),
	}
	if err := saveControlCredential(a.credentialPath, cred); err != nil {
		return fmt.Errorf("保存群控代理凭据失败: %w", err)
	}
	a.mu.Lock()
	a.cred = cred
	a.receipts = make(map[string]*controlReceipt)
	a.lastInventoryDigest = ""
	a.lastInventorySentAt = 0
	a.lastError = ""
	a.consecutiveFailure = 0
	a.serverUnsupported = false
	a.mu.Unlock()
	_ = saveControlAgentState(a.statePath, map[string]*controlReceipt{})
	a.recordSuccess()
	if a.logger != nil {
		a.logger.Info("fleet", "站点代理纳管成功: agent_id=%s site=%s（远程群控仍默认关闭，需本地显式开启）", er.AgentID, fleetcontrol.CleanText(er.SiteName, 64))
	}
	a.wake()
	return nil
}

func removeControlFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Unenroll disables remote control locally and erases credentials regardless
// of whether the best-effort signed server notification succeeds.
func (a *ControlAgent) Unenroll(ctx context.Context) error {
	if a == nil || a.engine == nil {
		return errors.New("群控代理未初始化")
	}
	a.opMu.Lock()
	defer a.opMu.Unlock()
	var warnings []string
	if err := a.SetEnabled(false); err != nil {
		warnings = append(warnings, err.Error())
	}
	cred := a.credentialSnapshot()
	if cred != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if _, err := a.exchangeControl(ctx, fleetcontrol.TypeUnenroll, struct{}{}, cred); err != nil {
			warnings = append(warnings, "服务端撤销通知失败，请管理员在后台撤销该代理")
		}
	}
	a.mu.Lock()
	a.cred = nil
	a.receipts = make(map[string]*controlReceipt)
	a.lastInventoryDigest = ""
	a.lastInventorySentAt = 0
	a.mu.Unlock()
	if err := removeControlFile(a.credentialPath); err != nil {
		warnings = append(warnings, fmt.Sprintf("删除本地凭据失败: %v", err))
	}
	if err := removeControlFile(a.statePath); err != nil {
		warnings = append(warnings, fmt.Sprintf("删除本地回执失败: %v", err))
	}
	if len(warnings) > 0 {
		msg := strings.Join(warnings, "；")
		a.mu.Lock()
		a.lastError = fleetcontrol.CleanText(msg, 240)
		a.mu.Unlock()
		return errors.New(msg)
	}
	a.recordSuccess()
	a.wake()
	return nil
}
