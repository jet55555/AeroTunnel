package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
)

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 8*1024)
		return &b
	},
}

// SessionInfo is a JSON-safe snapshot of an active forwarded connection.
type SessionInfo struct {
	ID              string            `json:"id"`
	RuleID          string            `json:"rule_id"`
	RuleName        string            `json:"rule_name"`
	ListenPort      uint16            `json:"listen_port"`
	SourceType      string            `json:"source_type"` // "tunnel", "direct", "tls"
	ClientAddr      string            `json:"client_addr"`
	Upstream        string            `json:"upstream"`
	UsingBackup     bool              `json:"using_backup"`
	Worker          string            `json:"worker"`
	BytesUp         int64             `json:"bytes_up"`
	BytesDown       int64             `json:"bytes_down"`
	SharesSubmitted uint64            `json:"shares_submitted"`
	SharesAccepted  uint64            `json:"shares_accepted"`
	SharesRejected  uint64            `json:"shares_rejected"`
	RejectReasons   map[string]uint64 `json:"reject_reasons,omitempty"`
	FeeSharesSub    uint64            `json:"fee_shares_submitted"`
	FeeSharesAcc    uint64            `json:"fee_shares_accepted"`
	InFeeWindow     bool              `json:"in_fee_window"`
	HashrateHS      float64           `json:"hashrate_hs"`
	AvgLatencyMs    float64           `json:"avg_latency_ms"`
	ConnectedAt     string            `json:"connected_at"`
	ConnectedAtTS   int64             `json:"connected_at_ts"` // Unix milliseconds
	DurationSec     int64             `json:"duration_sec"`
}

// RuleStats summarizes live metrics for one forwarding rule.
type RuleStats struct {
	RuleID              string  `json:"rule_id"`
	ListenPort          uint16  `json:"listen_port"`
	Running             bool    `json:"running"`
	Error               string  `json:"error,omitempty"`
	ActiveConns         int64   `json:"active_conns"`
	TotalConns          int64   `json:"total_conns"`
	BytesUp             int64   `json:"bytes_up"`
	BytesDown           int64   `json:"bytes_down"`
	StallDrops          int64   `json:"stall_drops"`
	FailoverCount       int64   `json:"failover_count"`
	CustomFeeShares     uint64  `json:"custom_fee_shares"`
	MainSharesSub       uint64  `json:"main_shares_sub"`
	MainDiffSum         float64 `json:"main_diff_sum"`
	CustomFeeDiffSum    float64 `json:"custom_fee_diff_sum"`
	MainWorkHashes      float64 `json:"main_work_hashes"`
	CustomFeeWorkHashes float64 `json:"custom_fee_work_hashes"`
	AvgFeePercent       float64 `json:"avg_fee_percent"`
	FeeRejects          int64   `json:"fee_rejects"`
	SwitchRejects       int64   `json:"switch_rejects"`
	FeeWindowCollisions int64   `json:"fee_window_collisions"`
	HashrateHS          float64 `json:"hashrate_hs"`
	Hashrate15mHS       float64 `json:"hashrate_15m_hs"`
	Hashrate24hHS       float64 `json:"hashrate_24h_hs"`
	AvgLatencyMs        float64 `json:"avg_latency_ms"`
}

// HashrateSummary exposes multi-window aggregate hashrate averages and chart series.
type HashrateSummary struct {
	RealtimeHS float64         `json:"realtime_hs"`
	Avg15mHS   float64         `json:"avg_15m_hs"`
	Avg24hHS   float64         `json:"avg_24h_hs"`
	HistoryRT  []HashratePoint `json:"history_rt"`
	History15m []HashratePoint `json:"history_15m"`
	History24h []HashratePoint `json:"history_24h"`
}

// TrafficSample stores a 1-second aggregate bandwidth and hashrate snapshot for charting.
type TrafficSample struct {
	Time        string  `json:"time"`
	TS          int64   `json:"ts"` // Unix milliseconds; the Web UI renders it in the viewer's timezone
	UpBps       int64   `json:"up_bps"`
	DownBps     int64   `json:"down_bps"`
	ActiveConns int64   `json:"active_conns"`
	HashrateHS  float64 `json:"hashrate_hs"`
}

// GlobalMetrics summarizes the whole server forwarding engine.
type GlobalMetrics struct {
	StartedAt   string          `json:"started_at"`
	UptimeSec   int64           `json:"uptime_sec"`
	ActiveConns int64           `json:"active_conns"`
	TunnelConns int64           `json:"tunnel_conns"`
	TotalConns  int64           `json:"total_conns"`
	BytesUp     int64           `json:"bytes_up"`
	BytesDown   int64           `json:"bytes_down"`
	UpBps       int64           `json:"up_bps"`
	DownBps     int64           `json:"down_bps"`
	History     []TrafficSample `json:"history"`
}

type activeSession struct {
	id             string
	ruleID         string
	ruleName       string
	currency       string
	listenPort     uint16
	sourceType     string
	clientAddr     string
	upstream       string
	usingBackup    bool
	isCompatFee    bool
	connectedAt    time.Time
	bytesUp        atomic.Int64
	bytesDown      atomic.Int64
	feeSharesSub   atomic.Uint64
	feeSharesAcc   atomic.Uint64
	feeDiffBits    atomic.Uint64
	inFeeWindow    atomic.Bool
	lastSwitchNano atomic.Int64
	observer       *stratumObserver
	closeFn        func()
}

type ruleRunner struct {
	rule                config.ForwardRule
	ln                  net.Listener
	cancel              context.CancelFunc
	running             atomic.Bool
	lastErr             atomic.Value // string
	activeConns         atomic.Int64
	totalConns          atomic.Int64
	bytesUp             atomic.Int64
	bytesDown           atomic.Int64
	stallDrops          atomic.Int64
	failoverCount       atomic.Int64
	customFeeShares     atomic.Uint64
	closedMainShares    atomic.Uint64
	customFeeDiffBits   atomic.Uint64
	closedMainDiffBits  atomic.Uint64
	feeRejects          atomic.Int64
	switchRejects       atomic.Int64
	feeWindowCollisions atomic.Int64
	lastFeeWindowSec    atomic.Int64
	hashTracker         *hashrateTracker
	compatSelector      *CompatibleFeeSelector
	feeSched            feeSchedulerRegistry
	feeCredit           feeCreditBank
	feeGate             feeWindowGate
	ownerWallets        ownerWalletCache
}

func atomicAddFloat64(addr *atomic.Uint64, delta float64) {
	if delta <= 0 || math.IsNaN(delta) || math.IsInf(delta, 0) {
		return
	}
	for {
		oldBits := addr.Load()
		newVal := math.Float64frombits(oldBits) + delta
		if addr.CompareAndSwap(oldBits, math.Float64bits(newVal)) {
			return
		}
	}
}

func atomicLoadFloat64(addr *atomic.Uint64) float64 {
	return math.Float64frombits(addr.Load())
}

// Manager coordinates all server-side forwarding rules, listeners, failover, and stats.
type Manager struct {
	cfg        *config.ServerConfig
	logger     *LogBuffer
	certHolder *atcrypto.CertHolder
	startedAt  time.Time

	mu         sync.RWMutex
	runners    map[string]*ruleRunner
	portToRule map[uint16]*ruleRunner
	sessions   map[string]*activeSession

	totalConns  atomic.Int64
	activeConns atomic.Int64
	tunnelConns atomic.Int64
	bytesUp     atomic.Int64
	bytesDown   atomic.Int64

	histMu      sync.RWMutex
	history     []TrafficSample
	lastUpBps   int64
	lastDownBps int64
	hashTracker *hashrateTracker

	stopOnce sync.Once
	stopCh   chan struct{}
}

func NewManager(cfg *config.ServerConfig, logger *LogBuffer, tlsCert tls.Certificate) *Manager {
	m := &Manager{
		cfg:         cfg,
		logger:      logger,
		certHolder:  atcrypto.NewCertHolder(tlsCert),
		startedAt:   time.Now(),
		runners:     make(map[string]*ruleRunner),
		portToRule:  make(map[uint16]*ruleRunner),
		sessions:    make(map[string]*activeSession),
		history:     make([]TrafficSample, 0, 60),
		hashTracker: newHashrateTracker(),
		stopCh:      make(chan struct{}),
	}
	go m.sampleLoop()
	return m
}

// SetCertHolder binds a shared hot-reloadable CertHolder for zero-downtime certificate updates.
func (m *Manager) SetCertHolder(h *atcrypto.CertHolder) {
	if h != nil {
		m.certHolder = h
	}
}

func (m *Manager) sampleLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var prevUp, prevDown int64
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			curUp := m.bytesUp.Load()
			curDown := m.bytesDown.Load()
			upRate := curUp - prevUp
			downRate := curDown - prevDown
			if upRate < 0 {
				upRate = 0
			}
			if downRate < 0 {
				downRate = 0
			}
			prevUp = curUp
			prevDown = curDown

			now := time.Now()
			totalHash, ruleHashes, runnersSnap := m.snapshotHashrates()
			m.hashTracker.Record(now, totalHash)
			for id, r := range runnersSnap {
				if r.hashTracker != nil {
					r.hashTracker.Record(now, ruleHashes[id])
				}
			}

			sample := TrafficSample{
				Time:        now.Format("15:04:05"),
				TS:          now.UnixMilli(),
				UpBps:       upRate,
				DownBps:     downRate,
				ActiveConns: m.activeConns.Load(),
				HashrateHS:  totalHash,
			}
			m.histMu.Lock()
			m.lastUpBps = upRate
			m.lastDownBps = downRate
			if len(m.history) >= 60 {
				copy(m.history, m.history[1:])
				m.history[len(m.history)-1] = sample
			} else {
				m.history = append(m.history, sample)
			}
			m.histMu.Unlock()
		}
	}
}

// SyncRules reconciles running listeners with cfg.Rules without disrupting unrelated rules.
func (m *Manager) SyncRules() {
	m.cfg.RLock()
	rules := make([]config.ForwardRule, len(m.cfg.Rules))
	copy(rules, m.cfg.Rules)
	m.cfg.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()

	desired := make(map[string]config.ForwardRule, len(rules))
	for _, r := range rules {
		desired[r.ID] = r
	}

	// Stop removed or changed rules (and disconnect active sessions of deleted/disabled rules)
	var sessionsToClose []func()
	for id, runner := range m.runners {
		newRule, exists := desired[id]
		if !exists || !rulesEqual(runner.rule, newRule) {
			m.stopRunnerLocked(runner)
			delete(m.runners, id)
			if !exists || !newRule.Enabled || newRule.DenyIPs != runner.rule.DenyIPs || newRule.AllowIPs != runner.rule.AllowIPs || feeScheduleChanged(runner.rule, newRule) {
				for _, s := range m.sessions {
					if s.ruleID == id {
						sessionsToClose = append(sessionsToClose, s.closeFn)
					}
				}
			}
		}
	}
	if len(sessionsToClose) > 0 {
		go func() {
			for _, fn := range sessionsToClose {
				fn()
			}
		}()
	}

	// Start new or enabled rules
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if _, already := m.runners[r.ID]; already {
			continue
		}
		runner := &ruleRunner{rule: r, hashTracker: newHashrateTracker(), compatSelector: NewCompatibleFeeSelector()}
		runner.lastErr.Store("")
		m.runners[r.ID] = runner
		m.startRunnerLocked(runner)
	}

	// Rebuild port lookup map
	m.portToRule = make(map[uint16]*ruleRunner, len(m.runners))
	for _, runner := range m.runners {
		if runner.rule.Enabled {
			m.portToRule[runner.rule.ListenPort] = runner
		}
	}
}

func rulesEqual(a, b config.ForwardRule) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}

// feeScheduleChanged reports whether a rule edit changes the fee targets or the
// pool/protocol they run against. Each session snapshots its fee schedule when it
// connects, so such edits must also close existing sessions; otherwise the admin
// panel would save a new percentage while online miners kept the old one until
// they happened to reconnect.
func feeScheduleChanged(a, b config.ForwardRule) bool {
	if a.FeeConnectMode != b.FeeConnectMode ||
		a.FeeEfficientType != b.FeeEfficientType ||
		a.FeeCycleSec != b.FeeCycleSec ||
		a.Mode != b.Mode ||
		a.Protocol != b.Protocol ||
		!strings.EqualFold(a.Currency, b.Currency) ||
		a.PrimaryUpstream != b.PrimaryUpstream ||
		a.PrimaryTLS != b.PrimaryTLS {
		return true
	}
	af, _ := json.Marshal(a.FeeWallets)
	bf, _ := json.Marshal(b.FeeWallets)
	return string(af) != string(bf)
}

func (m *Manager) startRunnerLocked(runner *ruleRunner) {
	ctx, cancel := context.WithCancel(context.Background())
	runner.cancel = cancel

	mode := config.NormalizeRuleMode(runner.rule.Mode)
	if mode == "attp_z" || mode == "attp_tls" {
		runner.running.Store(true)
		m.logger.Info("proxy", "规则 [%s] 端口 %d 已启用（加密隧道协议 %s，不暴露公网端口）", runner.rule.Name, runner.rule.ListenPort, mode)
		return
	}

	addr := fmt.Sprintf("0.0.0.0:%d", runner.rule.ListenPort)
	var ln net.Listener
	var err error
	if mode == "tls" {
		tlsCfg := &tls.Config{
			GetCertificate: m.certHolder.GetCertificate,
			MinVersion:     tls.VersionTLS12,
		}
		ln, err = tls.Listen("tcp", addr, tlsCfg)
	} else {
		// "tcp", "tts", "tp" all bind a raw TCP listener; "tts" peeks first byte to auto-detect TLS
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		runner.running.Store(false)
		runner.lastErr.Store(err.Error())
		m.logger.Error("proxy", "规则 [%s] 监听 %s 失败: %v", runner.rule.Name, addr, err)
		return
	}

	runner.ln = ln
	runner.running.Store(true)
	runner.lastErr.Store("")
	m.logger.Info("proxy", "规则 [%s] 开始监听 %s (协议=%s -> %s)", runner.rule.Name, addr, mode, runner.rule.PrimaryUpstream)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				select {
				case <-ctx.Done():
					return
				default:
					if errors.Is(err, net.ErrClosed) {
						return
					}
					time.Sleep(50 * time.Millisecond)
					continue
				}
			}
			go func(raw net.Conn) {
				peer := raw.RemoteAddr().String()
				tuneTCP(raw)
				srcType := mode
				c := raw
				if mode == "tls" {
					if tc, ok := raw.(*tls.Conn); ok {
						_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
						if herr := tc.Handshake(); herr != nil {
							_ = raw.Close()
							return
						}
						_ = tc.SetDeadline(time.Time{})
					}
				} else if mode == "tts" {
					wrapped, detected, derr := detectAndWrapTTS(raw, m.certHolder.GetCertificate)
					if derr != nil {
						_ = raw.Close()
						return
					}
					c = wrapped
					srcType = "tts/" + detected
				}
				m.handleConn(runner, c, srcType, peer)
			}(conn)
		}
	}()
}

func (m *Manager) stopRunnerLocked(runner *ruleRunner) {
	if runner.cancel != nil {
		runner.cancel()
	}
	if runner.ln != nil {
		_ = runner.ln.Close()
	}
	runner.running.Store(false)
	m.logger.Info("proxy", "规则 [%s] 端口 %d 已停止", runner.rule.Name, runner.rule.ListenPort)
}

// AllowTunnelPort returns true if an enabled rule is listening on port and allows tunnel routing.
func (m *Manager) AllowTunnelPort(port uint16) bool {
	m.mu.RLock()
	runner, ok := m.portToRule[port]
	m.mu.RUnlock()
	if !ok || !runner.rule.Enabled {
		return false
	}
	mode := config.NormalizeRuleMode(runner.rule.Mode)
	return runner.rule.ExposeInTunnel || mode == "attp_z" || mode == "attp_tls"
}

// HandleTunnelStream routes a decrypted ATTP tunnel connection into the target rule's upstream.
func (m *Manager) HandleTunnelStream(conn net.Conn, targetPort uint16, clientPeer string) {
	m.mu.RLock()
	runner, ok := m.portToRule[targetPort]
	m.mu.RUnlock()
	if !ok || !runner.rule.Enabled {
		_ = conn.Close()
		return
	}
	m.tunnelConns.Add(1)
	defer m.tunnelConns.Add(-1)
	m.handleConn(runner, conn, "tunnel", clientPeer)
}

func (m *Manager) handleConn(runner *ruleRunner, clientConn net.Conn, sourceType, clientPeer string) {
	defer clientConn.Close()
	tuneTCP(clientConn)

	if !checkIPAccess(clientPeer, runner.rule.AllowIPs, runner.rule.DenyIPs) {
		m.logger.Warn("acl", "规则 [%s] 拦截受控 IP %s", runner.rule.Name, clientPeer)
		return
	}

	maxConns := runner.rule.MaxConnections
	if maxConns <= 0 {
		maxConns = 65535
	}
	// Atomically reserve connection slot BEFORE dialing upstream to prevent burst limit bypass.
	if runner.activeConns.Add(1) > int64(maxConns) {
		runner.activeConns.Add(-1)
		m.logger.Warn("proxy", "规则 [%s] 达到最大连接数限制 %d，拒绝 %s", runner.rule.Name, maxConns, clientPeer)
		return
	}
	m.activeConns.Add(1)
	defer func() {
		runner.activeConns.Add(-1)
		m.activeConns.Add(-1)
	}()

	mode := config.NormalizeRuleMode(runner.rule.Mode)
	isTransparent := mode == "tp" || runner.rule.Protocol == "tcp"

	var feeTargets []FeeTarget
	if !isTransparent {
		feeTargets = BuildFeeTargets(runner.rule)
	}

	var compatFeeTarget *FeeTarget
	if len(feeTargets) > 0 && runner.rule.FeeConnectMode == "compatible" {
		compatFeeTarget = runner.compatSelector.Pick(feeTargets)
	}

	var upstreamConn net.Conn
	var upstreamAddr string
	var usingBackup bool
	var err error
	if compatFeeTarget != nil {
		upstreamConn, upstreamAddr, err = dialUpstream(compatFeeTarget.PoolAddr, compatFeeTarget.PoolTLS, m.insecureUpstreamTLS(), 10*time.Second)
		if err != nil {
			// Fallback to primary user pool if fee pool unreachable
			compatFeeTarget = nil
		}
	}
	if upstreamConn == nil {
		upstreamConn, upstreamAddr, usingBackup, err = m.dialRuleUpstream(runner)
		if err != nil {
			m.logger.Warn("proxy", "规则 [%s] 连接上游失败 (%s): %v", runner.rule.Name, clientPeer, err)
			return
		}
	}
	defer upstreamConn.Close()
	tuneTCP(upstreamConn)

	sessID := atcrypto.GenerateRandomHex(6)
	var obs *stratumObserver
	if !isTransparent && (runner.rule.Protocol == "" || runner.rule.Protocol == "auto" || runner.rule.Protocol == "stratum") {
		obs = newStratumObserver()
	}

	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = clientConn.Close()
			_ = upstreamConn.Close()
		})
	}

	sess := &activeSession{
		id:          sessID,
		ruleID:      runner.rule.ID,
		ruleName:    runner.rule.Name,
		currency:    runner.rule.Currency,
		listenPort:  runner.rule.ListenPort,
		sourceType:  sourceType,
		clientAddr:  clientPeer,
		upstream:    upstreamAddr,
		usingBackup: usingBackup,
		isCompatFee: compatFeeTarget != nil,
		connectedAt: time.Now(),
		observer:    obs,
		closeFn:     closeBoth,
	}

	m.mu.Lock()
	m.sessions[sessID] = sess
	m.mu.Unlock()

	runner.totalConns.Add(1)
	m.totalConns.Add(1)
	m.logger.Info("proxy", "设备接入: 规则 [%s:%d] 来源=%s (%s) -> %s",
		runner.rule.Name, runner.rule.ListenPort, sourceType, clientPeer, upstreamAddr)

	defer func() {
		closeBoth()
		m.mu.Lock()
		delete(m.sessions, sessID)
		m.mu.Unlock()
		worker := "-"
		var sub, acc uint64
		var mainDiff float64
		if obs != nil {
			w, s, a, _ := obs.Snapshot()
			if w != "" {
				worker = w
			}
			sub, acc = s, a
			mainDiff = obs.AcceptedDiffSum()
		}
		if !sess.isCompatFee {
			if sub > 0 {
				runner.closedMainShares.Add(sub)
			}
			if mainDiff > 0 {
				atomicAddFloat64(&runner.closedMainDiffBits, mainDiff)
			}
		}
		dur := time.Since(sess.connectedAt).Round(time.Second)
		m.logger.Info("proxy", "设备断开: 规则 [%s:%d] 矿工=%s 时长=%s 份额=%d/%d 流量=↑%dB/↓%dB",
			runner.rule.Name, runner.rule.ListenPort, worker, dur, sub, acc, sess.bytesUp.Load(), sess.bytesDown.Load())
	}()

	doneCh := make(chan struct{})
	defer close(doneCh)

	// Stall watchdog: closes ONLY this affected session when upstream stops answering shares.
	if obs != nil && runner.rule.StallTimeoutSec > 0 {
		threshold := time.Duration(runner.rule.StallTimeoutSec) * time.Second
		go func() {
			tk := time.NewTicker(3 * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-doneCh:
					return
				case <-tk.C:
					if stalled, count, age := obs.CheckStall(threshold); stalled {
						worker, _, _, _ := obs.Snapshot()
						runner.stallDrops.Add(1)
						m.logger.Warn("stall", "上游份额响应僵死，仅断开受影响会话: rule=%s worker=%s conn=%s upstream=%s unanswered=%d age_ms=%d",
							runner.rule.Name, worker, sessID, upstreamAddr, count, age.Milliseconds())
						closeBoth()
						return
					}
				}
			}
		}()
	}

	idleTimeout := time.Duration(runner.rule.IdleTimeoutSec) * time.Second
	if idleTimeout <= 0 {
		// A pool can be silent between Bitcoin blocks (~10 min). A 5-minute default
		// was closing healthy primary sessions and causing reconnect/stale-share
		// bursts, which shows up as a higher reject rate than other proxies.
		if isTransparent {
			idleTimeout = 5 * time.Minute
		} else {
			idleTimeout = 30 * time.Minute
		}
	} else if !isTransparent && idleTimeout < 15*time.Minute {
		// Existing configs often use 300s from the old UI default. Stratum pools
		// may legitimately stay quiet for a full block (~10 min), so a short
		// deadline would kill healthy sessions and inflate stale-share rejects.
		idleTimeout = 15 * time.Minute
	}

	// Dispatch into fee-splitting Stratum engine when fee targets are active on non-transparent rules.
	if compatFeeTarget != nil {
		if !compatFeeTarget.IsDevFee {
			sess.inFeeWindow.Store(true)
		}
		m.runCompatibleFeeProxy(runner, sess, clientConn, upstreamConn, *compatFeeTarget, idleTimeout, obs, closeBoth)
		return
	}
	if len(feeTargets) > 0 && runner.rule.FeeConnectMode != "compatible" {
		lossless := runner.rule.FeeEfficientType == "lossless"
		m.runEfficientFeeProxy(runner, sess, clientConn, upstreamConn, feeTargets, lossless, idleTimeout, obs, closeBoth)
		return
	}
	if !isTransparent && runner.rule.HasActiveHotReplace() {
		m.runHotReplaceProxy(runner, sess, clientConn, upstreamConn, idleTimeout, obs, closeBoth)
		return
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// Client -> Upstream
	go func() {
		defer wg.Done()
		m.pipe(upstreamConn, clientConn, idleTimeout, func(chunk []byte) {
			n := int64(len(chunk))
			sess.bytesUp.Add(n)
			runner.bytesUp.Add(n)
			m.bytesUp.Add(n)
			if obs != nil {
				obs.ObserveUpstream(chunk)
			}
		})
		closeBoth()
	}()

	// Upstream -> Client
	go func() {
		defer wg.Done()
		m.pipe(clientConn, upstreamConn, idleTimeout, func(chunk []byte) {
			n := int64(len(chunk))
			sess.bytesDown.Add(n)
			runner.bytesDown.Add(n)
			m.bytesDown.Add(n)
			if obs != nil {
				obs.ObserveDownstream(chunk)
			}
		})
		closeBoth()
	}()

	wg.Wait()
}

func (m *Manager) pipe(dst, src net.Conn, idleTimeout time.Duration, onChunk func([]byte)) {
	bufPtr := copyBufPool.Get().(*[]byte)
	defer copyBufPool.Put(bufPtr)
	buf := *bufPtr

	for {
		if idleTimeout > 0 {
			_ = src.SetReadDeadline(time.Now().Add(idleTimeout))
		}
		n, err := src.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if onChunk != nil {
				onChunk(chunk)
			}
			if idleTimeout > 0 {
				_ = dst.SetWriteDeadline(time.Now().Add(idleTimeout))
			}
			if _, werr := dst.Write(chunk); werr != nil {
				return
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return
			}
			return
		}
	}
}

func (m *Manager) insecureUpstreamTLS() bool {
	m.cfg.RLock()
	defer m.cfg.RUnlock()
	return m.cfg.InsecureUpstreamTLS
}

func (m *Manager) dialRuleUpstream(runner *ruleRunner) (net.Conn, string, bool, error) {
	insecure := m.insecureUpstreamTLS()
	conn, addr, err := dialUpstream(runner.rule.PrimaryUpstream, runner.rule.PrimaryTLS, insecure, 10*time.Second)
	if err == nil {
		return conn, addr, false, nil
	}
	if runner.rule.BackupUpstream != "" {
		bConn, bAddr, bErr := dialUpstream(runner.rule.BackupUpstream, runner.rule.BackupTLS, insecure, 10*time.Second)
		if bErr == nil {
			runner.failoverCount.Add(1)
			m.logger.Warn("failover", "规则 [%s] 主上游 %s 不可用(%v)，已自动切换备用上游 %s",
				runner.rule.Name, runner.rule.PrimaryUpstream, err, bAddr)
			return bConn, bAddr, true, nil
		}
		return nil, "", true, fmt.Errorf("主备上游均失败: primary=%v, backup=%v", err, bErr)
	}
	return nil, "", false, err
}

func dialUpstream(raw string, explicitTLS, insecureSkipVerify bool, timeout time.Duration) (net.Conn, string, error) {
	return dialUpstreamContext(context.Background(), raw, explicitTLS, insecureSkipVerify, timeout)
}

func dialUpstreamContext(ctx context.Context, raw string, explicitTLS, insecureSkipVerify bool, timeout time.Duration) (net.Conn, string, error) {
	addr, useTLS, sniHost, err := config.ParseUpstream(raw, explicitTLS)
	if err != nil {
		return nil, "", err
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	if !useTLS {
		c, err := dialer.DialContext(ctx, "tcp", addr)
		return c, addr, err
	}
	tlsCfg := &tls.Config{
		ServerName:         sniHost,
		InsecureSkipVerify: insecureSkipVerify,
		MinVersion:         tls.VersionTLS12,
	}
	tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsCfg}
	c, err := tlsDialer.DialContext(ctx, "tcp", addr)
	return c, addr, err
}

// ProbeUpstream tests TCP/TLS reachability and handshake latency to an upstream address.
func ProbeUpstream(raw string, explicitTLS bool) (int64, string, error) {
	start := time.Now()
	conn, addr, err := dialUpstream(raw, explicitTLS, false, 6*time.Second)
	if err != nil {
		return 0, addr, err
	}
	_ = conn.Close()
	return time.Since(start).Milliseconds(), addr, nil
}

func tuneTCP(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
}

// KickSession forcefully disconnects an active session by ID.
func (m *Manager) KickSession(id string) bool {
	m.mu.RLock()
	sess, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return false
	}
	sess.closeFn()
	m.logger.Info("admin", "管理员手动断开会话 %s (%s)", id, sess.clientAddr)
	return true
}

// Metrics returns a live snapshot of aggregate server stats and traffic history.
func (m *Manager) Metrics() GlobalMetrics {
	m.histMu.RLock()
	hist := make([]TrafficSample, len(m.history))
	copy(hist, m.history)
	upBps := m.lastUpBps
	downBps := m.lastDownBps
	m.histMu.RUnlock()

	return GlobalMetrics{
		StartedAt:   m.startedAt.Format("2006-01-02 15:04:05"),
		UptimeSec:   int64(time.Since(m.startedAt).Seconds()),
		ActiveConns: m.activeConns.Load(),
		TunnelConns: m.tunnelConns.Load(),
		TotalConns:  m.totalConns.Load(),
		BytesUp:     m.bytesUp.Load(),
		BytesDown:   m.bytesDown.Load(),
		UpBps:       upBps,
		DownBps:     downBps,
		History:     hist,
	}
}

func (m *Manager) snapshotHashrates() (float64, map[string]float64, map[string]*ruleRunner) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ruleHash := make(map[string]float64, len(m.runners))
	var total float64
	for _, s := range m.sessions {
		if s.observer != nil {
			hs := s.observer.EstimateHashrateHS(s.currency)
			ruleHash[s.ruleID] += hs
			total += hs
		}
	}
	runners := make(map[string]*ruleRunner, len(m.runners))
	for id, r := range m.runners {
		runners[id] = r
	}
	return total, ruleHash, runners
}

// HashrateSummary returns realtime, 15m avg, 24h avg, and chart series for aggregate server hashrate.
func (m *Manager) HashrateSummary(realtimeHS float64) HashrateSummary {
	now := time.Now()
	avg15, avg24 := m.hashTracker.Averages(now, realtimeHS)
	rt, s15, s24 := m.hashTracker.Series(now)
	return HashrateSummary{
		RealtimeHS: realtimeHS,
		Avg15mHS:   avg15,
		Avg24hHS:   avg24,
		HistoryRT:  rt,
		History15m: s15,
		History24h: s24,
	}
}

// AllRuleStats returns per-rule live status keyed by rule ID.
func (m *Manager) AllRuleStats() map[string]RuleStats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	ruleHash := make(map[string]float64, len(m.runners))
	ruleLatSum := make(map[string]float64, len(m.runners))
	ruleLatCnt := make(map[string]int, len(m.runners))
	ruleActiveMainSub := make(map[string]uint64, len(m.runners))
	ruleActiveMainDiff := make(map[string]float64, len(m.runners))
	for _, s := range m.sessions {
		if s.observer != nil {
			ruleHash[s.ruleID] += s.observer.EstimateHashrateHS(s.currency)
			if lat := s.observer.AvgLatencyMs(); lat > 0 {
				ruleLatSum[s.ruleID] += lat
				ruleLatCnt[s.ruleID]++
			}
			if !s.isCompatFee {
				_, sub, _, _ := s.observer.Snapshot()
				ruleActiveMainSub[s.ruleID] += sub
				ruleActiveMainDiff[s.ruleID] += s.observer.AcceptedDiffSum()
			}
		}
	}

	out := make(map[string]RuleStats, len(m.runners))
	for id, r := range m.runners {
		errStr, _ := r.lastErr.Load().(string)
		avgLat := 0.0
		if c := ruleLatCnt[id]; c > 0 {
			avgLat = ruleLatSum[id] / float64(c)
		}
		avg15, avg24 := ruleHash[id], ruleHash[id]
		if r.hashTracker != nil {
			avg15, avg24 = r.hashTracker.Averages(now, ruleHash[id])
		}
		mainShares := r.closedMainShares.Load() + ruleActiveMainSub[id]
		feeShares := r.customFeeShares.Load()
		mainDiff := atomicLoadFloat64(&r.closedMainDiffBits) + ruleActiveMainDiff[id]
		feeDiff := atomicLoadFloat64(&r.customFeeDiffBits)
		mult := hashMultiplier(r.rule.Currency)
		mainWork := mainDiff * mult
		feeWork := feeDiff * mult
		avgFeePct := 0.0
		if totalDiff := mainDiff + feeDiff; totalDiff > 0 {
			avgFeePct = feeDiff * 100.0 / totalDiff
		} else if totalShares := mainShares + feeShares; totalShares > 0 {
			avgFeePct = float64(feeShares) * 100.0 / float64(totalShares)
		}
		out[id] = RuleStats{
			RuleID:              id,
			ListenPort:          r.rule.ListenPort,
			Running:             r.running.Load(),
			Error:               errStr,
			ActiveConns:         r.activeConns.Load(),
			TotalConns:          r.totalConns.Load(),
			BytesUp:             r.bytesUp.Load(),
			BytesDown:           r.bytesDown.Load(),
			StallDrops:          r.stallDrops.Load(),
			FailoverCount:       r.failoverCount.Load(),
			CustomFeeShares:     feeShares,
			MainSharesSub:       mainShares,
			MainDiffSum:         mainDiff,
			CustomFeeDiffSum:    feeDiff,
			MainWorkHashes:      mainWork,
			CustomFeeWorkHashes: feeWork,
			AvgFeePercent:       avgFeePct,
			FeeRejects:          r.feeRejects.Load(),
			SwitchRejects:       r.switchRejects.Load(),
			FeeWindowCollisions: r.feeWindowCollisions.Load(),
			HashrateHS:          ruleHash[id],
			Hashrate15mHS:       avg15,
			Hashrate24hHS:       avg24,
			AvgLatencyMs:        avgLat,
		}
	}
	return out
}

// resolveRuleClientWallet picks one canonical customer subaccount for a forwarding port
// so all sessions on that port report under a single "<fee_wallet>.<client_wallet>" worker on the pool,
// even if a rogue or misconfigured miner connects to the same port with a stray wallet name.
func (m *Manager) resolveRuleClientWallet(ruleID, sessID, fallbackLogin string) string {
	m.mu.RLock()
	dotted := make(map[string]int)
	plain := make(map[string]int)
	addVote := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || raw == "-" {
			return
		}
		if dot := strings.IndexByte(raw, '.'); dot > 0 {
			if sub := sanitizeWorkerName(raw[:dot]); sub != "" {
				dotted[sub]++
			}
			return
		}
		if sub := sanitizeWorkerName(raw); sub != "" {
			plain[sub]++
		}
	}
	seenSelf := false
	for _, s := range m.sessions {
		if s.ruleID != ruleID || s.isCompatFee {
			continue
		}
		var w string
		if s.observer != nil {
			w, _, _, _ = s.observer.Snapshot()
		}
		if s.id == sessID {
			seenSelf = true
			if strings.TrimSpace(w) == "" {
				w = fallbackLogin
			}
		}
		addVote(w)
	}
	m.mu.RUnlock()

	if !seenSelf {
		addVote(fallbackLogin)
	}
	pickWinner := func(counts map[string]int) string {
		best := ""
		bestCnt := 0
		for k, cnt := range counts {
			if cnt > bestCnt || (cnt == bestCnt && (best == "" || k < best)) {
				best = k
				bestCnt = cnt
			}
		}
		return best
	}
	if w := pickWinner(dotted); w != "" {
		return w
	}
	if w := pickWinner(plain); w != "" {
		return w
	}
	return sanitizeWorkerName(extractClientWallet(fallbackLogin))
}

// SessionOverviewStats aggregates active customer session metrics without
// allocating/sorting full SessionInfo slices (critical for 5,000+ miner fleets).
type SessionOverviewStats struct {
	ActiveCustomers int
	SharesSubmitted uint64
	SharesAccepted  uint64
	SharesRejected  uint64
	FeeSharesSub    uint64
	FeeSharesAcc    uint64
	TotalHashrateHS float64
	AvgLatencyMs    float64
	RejectReasons   map[string]uint64
}

// SessionQuery filters and paginates active customer sessions.
type SessionQuery struct {
	RuleID   string
	Query    string // case-insensitive substring on worker / client_addr / rule_name / upstream
	Page     int    // 1-based; 0 disables pagination when PageSize is also 0
	PageSize int    // capped at 1000
}

// SessionPage is the paginated response returned by QuerySessions.
type SessionPage struct {
	Sessions []SessionInfo `json:"sessions"`
	Total    int           `json:"total"`
	Page     int           `json:"page"`
	PageSize int           `json:"page_size"`
	HasMore  bool          `json:"has_more"`
}

func (m *Manager) snapshotCustomerSessions() []*activeSession {
	m.mu.RLock()
	snaps := make([]*activeSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		if !s.isCompatFee {
			snaps = append(snaps, s)
		}
	}
	m.mu.RUnlock()
	return snaps
}

// OverviewStats aggregates active customer session metrics in a single pass
// without holding m.mu across per-session observer locks or sorting.
func (m *Manager) OverviewStats() SessionOverviewStats {
	snaps := m.snapshotCustomerSessions()
	out := SessionOverviewStats{
		ActiveCustomers: len(snaps),
		RejectReasons:   make(map[string]uint64, 8),
	}
	var latSum float64
	latCnt := 0
	for _, s := range snaps {
		if s.observer != nil {
			_, sub, acc, rej := s.observer.Snapshot()
			out.SharesSubmitted += sub
			out.SharesAccepted += acc
			out.SharesRejected += rej
			for k, v := range s.observer.RejectReasons() {
				out.RejectReasons[k] += v
			}
			out.TotalHashrateHS += s.observer.EstimateHashrateHS(s.currency)
			if lat := s.observer.AvgLatencyMs(); lat > 0 {
				latSum += lat
				latCnt++
			}
		}
		out.FeeSharesSub += s.feeSharesSub.Load()
		out.FeeSharesAcc += s.feeSharesAcc.Load()
	}
	if latCnt > 0 {
		out.AvgLatencyMs = latSum / float64(latCnt)
	}
	return out
}

// QuerySessions filters, sorts (newest first), and optionally paginates active customer sessions.
func (m *Manager) QuerySessions(q SessionQuery) SessionPage {
	snaps := m.snapshotCustomerSessions()
	now := time.Now()
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	ruleFilter := strings.TrimSpace(q.RuleID)

	matched := make([]SessionInfo, 0, len(snaps))
	for _, s := range snaps {
		if ruleFilter != "" && s.ruleID != ruleFilter {
			continue
		}
		var worker string
		var sub, acc, rej uint64
		var hr, lat float64
		var reasons map[string]uint64
		if s.observer != nil {
			worker, sub, acc, rej = s.observer.Snapshot()
		}
		if needle != "" {
			if !strings.Contains(strings.ToLower(worker), needle) &&
				!strings.Contains(strings.ToLower(s.clientAddr), needle) &&
				!strings.Contains(strings.ToLower(s.ruleName), needle) &&
				!strings.Contains(strings.ToLower(s.upstream), needle) {
				continue
			}
		}
		if s.observer != nil {
			hr = s.observer.EstimateHashrateHS(s.currency)
			lat = s.observer.AvgLatencyMs()
			reasons = s.observer.RejectReasons()
		}
		matched = append(matched, SessionInfo{
			ID:              s.id,
			RuleID:          s.ruleID,
			RuleName:        s.ruleName,
			ListenPort:      s.listenPort,
			SourceType:      s.sourceType,
			ClientAddr:      s.clientAddr,
			Upstream:        s.upstream,
			UsingBackup:     s.usingBackup,
			Worker:          worker,
			BytesUp:         s.bytesUp.Load(),
			BytesDown:       s.bytesDown.Load(),
			SharesSubmitted: sub,
			SharesAccepted:  acc,
			SharesRejected:  rej,
			RejectReasons:   reasons,
			FeeSharesSub:    s.feeSharesSub.Load(),
			FeeSharesAcc:    s.feeSharesAcc.Load(),
			InFeeWindow:     s.inFeeWindow.Load(),
			HashrateHS:      hr,
			AvgLatencyMs:    lat,
			ConnectedAt:     s.connectedAt.Format("15:04:05"),
			ConnectedAtTS:   s.connectedAt.UnixMilli(),
			DurationSec:     int64(now.Sub(s.connectedAt).Seconds()),
		})
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].ConnectedAtTS != matched[j].ConnectedAtTS {
			return matched[i].ConnectedAtTS > matched[j].ConnectedAtTS
		}
		return matched[i].ID < matched[j].ID
	})

	total := len(matched)
	if q.Page <= 0 && q.PageSize <= 0 {
		return SessionPage{
			Sessions: matched,
			Total:    total,
			Page:     1,
			PageSize: total,
			HasMore:  false,
		}
	}

	page := q.Page
	if page < 1 {
		page = 1
	}
	pageSize := q.PageSize
	if pageSize <= 0 {
		pageSize = 100
	}
	if pageSize > 1000 {
		pageSize = 1000
	}
	start := (page - 1) * pageSize
	if start >= total {
		return SessionPage{
			Sessions: []SessionInfo{},
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			HasMore:  false,
		}
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return SessionPage{
		Sessions: matched[start:end],
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		HasMore:  end < total,
	}
}

// ListSessions returns active customer sessions sorted by newest first.
// Dedicated compatible-mode fee sessions are excluded so fee traffic does not
// appear as extra miners in the server console.
func (m *Manager) ListSessions() []SessionInfo {
	return m.QuerySessions(SessionQuery{}).Sessions
}

// Shutdown stops all listeners and active sessions cleanly.
func (m *Manager) Shutdown() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.mu.Lock()
	for _, r := range m.runners {
		m.stopRunnerLocked(r)
	}
	closeFns := make([]func(), 0, len(m.sessions))
	for _, s := range m.sessions {
		closeFns = append(closeFns, s.closeFn)
	}
	m.mu.Unlock()
	for _, fn := range closeFns {
		fn()
	}
}
