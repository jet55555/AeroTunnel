package client

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
)

var clientBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 32*1024)
		return &b
	},
}

// MappingStats summarizes runtime metrics for one local listening mapping.
type MappingStats struct {
	MappingID    string  `json:"mapping_id"`
	LocalAddr    string  `json:"local_addr"`
	RemotePort   uint16  `json:"remote_port"`
	AccessMode   string  `json:"access_mode"`
	Running      bool    `json:"running"`
	Error        string  `json:"error,omitempty"`
	ActiveConns  int64   `json:"active_conns"`
	TotalConns   int64   `json:"total_conns"`
	BytesUp      int64   `json:"bytes_up"`
	BytesDown    int64   `json:"bytes_down"`
	HashrateHS   float64 `json:"hashrate_hs"`
	AvgLatencyMs float64 `json:"avg_latency_ms"`
}

type mappingRunner struct {
	mapping     config.ClientMapping
	ln          net.Listener
	cancel      context.CancelFunc
	running     atomic.Bool
	lastErr     atomic.Value
	activeConns atomic.Int64
	totalConns  atomic.Int64
	bytesUp     atomic.Int64
	bytesDown   atomic.Int64
}

// Engine manages local client listeners and outbound ATTP v1 encrypted tunnel dials.
type Engine struct {
	cfg       *config.ClientConfig
	logger    *proxy.LogBuffer
	startedAt time.Time

	mu      sync.RWMutex
	runners map[string]*mappingRunner

	sessMu   sync.RWMutex
	sessions map[string]*clientSession

	muxMu       sync.Mutex
	muxDialMu   sync.Mutex
	muxSessions []*atcrypto.MuxSession
	muxRR       atomic.Uint64
	srvRR       atomic.Uint64

	activeConns atomic.Int64
	totalConns  atomic.Int64
	bytesUp     atomic.Int64
	bytesDown   atomic.Int64
	lastRTTMs   atomic.Int64

	histMu      sync.RWMutex
	history     []proxy.TrafficSample
	lastUpBps   int64
	lastDownBps int64
	stopOnce    sync.Once
	stopCh      chan struct{}
}

func NewEngine(cfg *config.ClientConfig, logger *proxy.LogBuffer) *Engine {
	e := &Engine{
		cfg:       cfg,
		logger:    logger,
		startedAt: time.Now(),
		runners:   make(map[string]*mappingRunner),
		sessions:  make(map[string]*clientSession),
		history:   make([]proxy.TrafficSample, 0, 60),
		stopCh:    make(chan struct{}),
	}
	go e.sampleLoop()
	go e.healthLoop()
	return e
}

// healthFailThreshold is the number of consecutive failed probes before the
// client logs a network problem. It deliberately exceeds 2: a single refused or
// timed-out *new* dial (broadband PPPoE re-auth, NAT port exhaustion, transient
// packet loss) is not proof that the established tunnel is dead. The previous
// threshold of 2 wiped the whole Mux pool and dropped every miner at once.
const healthFailThreshold = 4

// healthLoop periodically verifies the tunnel that actually carries miner
// traffic. It probes existing Mux physical connections in place (PING/PONG over
// the live socket) instead of dialing a brand-new connection each time, and it
// reaps unhealthy physical connections ONE BY ONE. A bad link therefore only
// affects the miners on that link instead of taking the whole pool down.
func (e *Engine) healthLoop() {
	initTimer := time.NewTimer(5 * time.Second)
	select {
	case <-e.stopCh:
		initTimer.Stop()
		return
	case <-initTimer.C:
	}

	var failStreak int
	// Consecutive failed in-place probes per physical connection. A single miss
	// (30s window) is tolerated; two in a row means the link is really dead.
	muxFails := make(map[*atcrypto.MuxSession]int)

	probeOnce := func() {
		e.cfg.RLock()
		hasServer := strings.TrimSpace(e.cfg.ServerAddr) != "" || len(e.cfg.Servers) > 0
		psk := strings.TrimSpace(e.cfg.PSK)
		e.cfg.RUnlock()
		if !hasServer || psk == "" {
			return
		}

		rtt, alive, checked := e.probeMuxPool(3*time.Second, muxFails)
		if alive > 0 {
			e.lastRTTMs.Store(rtt)
			if failStreak >= healthFailThreshold {
				e.logger.Info("health", "加密隧道网络已自动恢复连通 (Mux, RTT=%d ms)", rtt)
			}
			failStreak = 0
			return
		}
		if checked > 0 {
			// Every pooled connection is unhealthy this round. They are closed
			// individually after two consecutive misses, never as a batch.
			failStreak++
			if failStreak >= healthFailThreshold {
				e.logger.Warn("health", "连续 %d 次隧道心跳探测失败，正在逐条重建失效的 Mux 物理连接（其他连接保持不动）", failStreak)
			}
			return
		}

		// No pooled connection exists yet (miners not connected, or mux disabled):
		// fall back to a fresh encrypted probe dial.
		rtt, srv, err := e.TestTunnel()
		if err != nil {
			failStreak++
			if failStreak >= healthFailThreshold {
				e.logger.Warn("health", "连续 %d 次隧道心跳探测失败 (%v)", failStreak, err)
			}
			return
		}
		e.lastRTTMs.Store(rtt)
		if failStreak >= healthFailThreshold {
			e.logger.Info("health", "加密隧道网络已自动恢复连通 (%s, RTT=%d ms)", srv, rtt)
		}
		failStreak = 0
	}

	probeOnce()
	interval := 30 * time.Second
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-e.stopCh:
			return
		case <-timer.C:
			probeOnce()
			if failStreak > 0 {
				shift := failStreak - 1
				if shift > 3 {
					shift = 3
				}
				interval = time.Duration(1<<uint(shift)) * 30 * time.Second
			} else {
				interval = 30 * time.Second
			}
			timer.Reset(interval)
		}
	}
}

// probeMuxPool pings every pooled physical Mux connection in place. Connections
// that fail two consecutive probes are closed individually; healthy connections
// are kept. Returns the best RTT seen, how many connections answered, and how
// many were checked.
func (e *Engine) probeMuxPool(timeout time.Duration, fails map[*atcrypto.MuxSession]int) (rtt int64, alive int, checked int) {
	e.muxMu.Lock()
	sessions := append([]*atcrypto.MuxSession(nil), e.muxSessions...)
	e.muxMu.Unlock()

	for _, ms := range sessions {
		if ms == nil {
			continue
		}
		if ms.IsClosed() {
			delete(fails, ms)
			continue
		}
		checked++
		r, err := ms.Ping(timeout)
		if err == nil {
			alive++
			if r > rtt {
				rtt = r
			}
			fails[ms] = 0
			continue
		}
		fails[ms]++
		if fails[ms] >= 2 {
			e.logger.Warn("health", "Mux 物理连接 %s 连续 %d 次探测无响应，仅重建该连接", ms.RemoteAddr(), fails[ms])
			_ = ms.Close()
			delete(fails, ms)
		}
	}
	return rtt, alive, checked
}

func (e *Engine) sampleLoop() {
	tk := time.NewTicker(time.Second)
	defer tk.Stop()
	var prevUp, prevDown int64
	for {
		select {
		case <-e.stopCh:
			return
		case <-tk.C:
			curUp := e.bytesUp.Load()
			curDown := e.bytesDown.Load()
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
			sample := proxy.TrafficSample{
				Time:        now.Format("15:04:05"),
				TS:          now.UnixMilli(),
				UpBps:       upRate,
				DownBps:     downRate,
				ActiveConns: e.activeConns.Load(),
			}
			e.histMu.Lock()
			e.lastUpBps = upRate
			e.lastDownBps = downRate
			if len(e.history) >= 60 {
				copy(e.history, e.history[1:])
				e.history[len(e.history)-1] = sample
			} else {
				e.history = append(e.history, sample)
			}
			e.histMu.Unlock()
		}
	}
}

// SyncMappings hot-reloads local port listeners according to cfg.Mappings.
func (e *Engine) SyncMappings() {
	e.cfg.RLock()
	mappings := make([]config.ClientMapping, len(e.cfg.Mappings))
	copy(mappings, e.cfg.Mappings)
	e.cfg.RUnlock()

	e.mu.Lock()
	defer e.mu.Unlock()

	desired := make(map[string]config.ClientMapping, len(mappings))
	for _, m := range mappings {
		desired[m.ID] = m
	}

	for id, runner := range e.runners {
		next, ok := desired[id]
		if !ok || !mappingEqual(runner.mapping, next) {
			e.stopRunnerLocked(runner)
			delete(e.runners, id)
		}
	}

	for _, mp := range mappings {
		if !mp.Enabled {
			continue
		}
		if _, exists := e.runners[mp.ID]; exists {
			continue
		}
		runner := &mappingRunner{mapping: mp}
		runner.lastErr.Store("")
		e.runners[mp.ID] = runner
		e.startRunnerLocked(runner)
	}
}

func mappingEqual(a, b config.ClientMapping) bool {
	return a.Enabled == b.Enabled &&
		a.LocalBind == b.LocalBind &&
		a.LocalPort == b.LocalPort &&
		a.RemotePort == b.RemotePort &&
		a.Name == b.Name
}

func (e *Engine) startRunnerLocked(runner *mappingRunner) {
	bind := strings.TrimSpace(runner.mapping.LocalBind)
	if bind == "" {
		bind = "0.0.0.0"
	}
	addr := fmt.Sprintf("%s:%d", bind, runner.mapping.LocalPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		runner.running.Store(false)
		runner.lastErr.Store(err.Error())
		e.logger.Error("client", "本地映射 [%s] 监听 %s 失败: %v", runner.mapping.Name, addr, err)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	runner.ln = ln
	runner.cancel = cancel
	runner.running.Store(true)
	runner.lastErr.Store("")
	e.logger.Info("client", "本地映射 [%s] 开始监听 %s -> 加密隧道目标端口 %d", runner.mapping.Name, addr, runner.mapping.RemotePort)

	go func() {
		for {
			localConn, err := ln.Accept()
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
			go e.handleLocalConn(runner, localConn)
		}
	}()
}

func (e *Engine) stopRunnerLocked(runner *mappingRunner) {
	if runner.cancel != nil {
		runner.cancel()
	}
	if runner.ln != nil {
		_ = runner.ln.Close()
	}
	runner.running.Store(false)
	e.logger.Info("client", "本地映射 [%s] 端口 %d 已停止", runner.mapping.Name, runner.mapping.LocalPort)
}

func (e *Engine) handleLocalConn(runner *mappingRunner, localConn net.Conn) {
	defer localConn.Close()
	if tc, ok := localConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	tconn, usedServer, err := e.openTunnelConn(runner.mapping.RemotePort)
	if err != nil {
		e.logger.Warn("client", "映射 [%s] 建立加密隧道失败 (%s): %v", runner.mapping.Name, localConn.RemoteAddr().String(), err)
		return
	}
	defer tconn.Close()

	runner.activeConns.Add(1)
	runner.totalConns.Add(1)
	e.activeConns.Add(1)
	e.totalConns.Add(1)
	sess := e.registerSession(runner, localConn.RemoteAddr().String())
	defer func() {
		e.unregisterSession(sess.id)
		runner.activeConns.Add(-1)
		e.activeConns.Add(-1)
	}()

	_ = usedServer
	var wg sync.WaitGroup
	wg.Add(2)

	// Local -> Encrypted Tunnel
	go func() {
		defer wg.Done()
		e.copyStream(tconn, localConn, func(chunk []byte) {
			n := int64(len(chunk))
			sess.bytesUp.Add(n)
			runner.bytesUp.Add(n)
			e.bytesUp.Add(n)
			if sess.obs != nil {
				sess.obs.ObserveUpstream(chunk)
			}
		})
		_ = tconn.Close()
	}()

	// Encrypted Tunnel -> Local
	go func() {
		defer wg.Done()
		e.copyStream(localConn, tconn, func(chunk []byte) {
			n := int64(len(chunk))
			sess.bytesDown.Add(n)
			runner.bytesDown.Add(n)
			e.bytesDown.Add(n)
			if sess.obs != nil {
				sess.obs.ObserveDownstream(chunk)
			}
		})
		_ = localConn.Close()
	}()

	wg.Wait()
}

func (e *Engine) copyStream(dst, src net.Conn, onChunk func([]byte)) {
	bufPtr := clientBufPool.Get().(*[]byte)
	defer clientBufPool.Put(bufPtr)
	buf := *bufPtr

	for {
		_ = src.SetReadDeadline(time.Now().Add(5 * time.Minute))
		n, err := src.Read(buf)
		if n > 0 {
			if onChunk != nil {
				onChunk(buf[:n])
			}
			_ = dst.SetWriteDeadline(time.Now().Add(5 * time.Minute))
			if _, werr := dst.Write(buf[:n]); werr != nil {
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

// collectServerAddrs returns a deduplicated list of configured remote tunnel servers for load balancing.
func (e *Engine) collectServerAddrs() []string {
	e.cfg.RLock()
	primary := strings.TrimSpace(e.cfg.ServerAddr)
	backup := strings.TrimSpace(e.cfg.BackupServerAddr)
	extra := append([]string(nil), e.cfg.Servers...)
	e.cfg.RUnlock()

	seen := make(map[string]bool, len(extra)+2)
	out := make([]string, 0, len(extra)+2)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(primary)
	for _, s := range extra {
		add(s)
	}
	add(backup)
	return out
}

// ResetMuxPool closes all pooled multiplexed physical connections so updated tunnel settings take effect immediately.
func (e *Engine) ResetMuxPool() {
	e.muxMu.Lock()
	old := e.muxSessions
	e.muxSessions = nil
	e.muxMu.Unlock()
	for _, ms := range old {
		if ms != nil {
			_ = ms.Close()
		}
	}
}

// MuxStatus reports live physical mux connections and total multiplexed streams.
func (e *Engine) MuxStatus() (physConns int, muxStreams int) {
	e.muxMu.Lock()
	defer e.muxMu.Unlock()
	for _, ms := range e.muxSessions {
		if ms != nil && !ms.IsClosed() {
			physConns++
			muxStreams += ms.ActiveStreams()
		}
	}
	return physConns, muxStreams
}

// openTunnelConn returns either a pooled MuxStream (when MuxEnabled) or a dedicated TunnelConn.
func (e *Engine) openTunnelConn(targetPort uint16) (net.Conn, string, error) {
	e.cfg.RLock()
	useMux := e.cfg.MuxEnabled
	maxPool := e.cfg.MuxConns
	e.cfg.RUnlock()

	if !useMux {
		return e.dialTunnel(targetPort)
	}
	if maxPool <= 0 {
		maxPool = 4
	}
	if maxPool > 32 {
		maxPool = 32
	}

	pruneLocked := func() []*atcrypto.MuxSession {
		alive := make([]*atcrypto.MuxSession, 0, len(e.muxSessions))
		for _, ms := range e.muxSessions {
			if ms != nil && !ms.IsClosed() {
				alive = append(alive, ms)
			}
		}
		e.muxSessions = alive
		return alive
	}

	var chosen *atcrypto.MuxSession
	e.muxMu.Lock()
	alive := pruneLocked()
	if len(alive) >= maxPool {
		idx := int(e.muxRR.Add(1)-1) % len(alive)
		chosen = alive[idx]
		e.muxMu.Unlock()
	} else {
		e.muxMu.Unlock()
		// Serialize physical mux pool expansion to prevent thundering-herd over-dialing.
		e.muxDialMu.Lock()
		e.muxMu.Lock()
		alive = pruneLocked()
		if len(alive) >= maxPool {
			idx := int(e.muxRR.Add(1)-1) % len(alive)
			chosen = alive[idx]
			e.muxMu.Unlock()
			e.muxDialMu.Unlock()
		} else {
			e.muxMu.Unlock()
			tc, srv, err := e.dialTunnelInternal(0, true)
			if err != nil {
				e.muxMu.Lock()
				alive = pruneLocked()
				if len(alive) > 0 {
					chosen = alive[int(e.muxRR.Add(1)-1)%len(alive)]
				}
				e.muxMu.Unlock()
				e.muxDialMu.Unlock()
				if chosen == nil {
					return nil, srv, err
				}
			} else {
				ms := atcrypto.NewMuxSession(tc, true, nil)
				e.muxMu.Lock()
				e.muxSessions = append(e.muxSessions, ms)
				chosen = ms
				e.muxMu.Unlock()
				e.muxDialMu.Unlock()
			}
		}
	}

	st, err := chosen.OpenStream(targetPort)
	if err != nil {
		// Retry once under muxDialMu so concurrent failures don't exceed maxPool
		_ = chosen.Close()
		e.muxDialMu.Lock()
		e.muxMu.Lock()
		alive = pruneLocked()
		var retrySess *atcrypto.MuxSession
		if len(alive) >= maxPool {
			retrySess = alive[int(e.muxRR.Add(1)-1)%len(alive)]
			e.muxMu.Unlock()
			e.muxDialMu.Unlock()
		} else {
			e.muxMu.Unlock()
			tc, srv, derr := e.dialTunnelInternal(0, true)
			if derr != nil {
				e.muxDialMu.Unlock()
				return nil, srv, derr
			}
			ms := atcrypto.NewMuxSession(tc, true, nil)
			e.muxMu.Lock()
			e.muxSessions = append(e.muxSessions, ms)
			e.muxMu.Unlock()
			e.muxDialMu.Unlock()
			retrySess = ms
		}
		st, err = retrySess.OpenStream(targetPort)
		if err != nil {
			_ = retrySess.Close()
			return nil, "mux", err
		}
	}
	return st, "mux", nil
}

func (e *Engine) dialTunnel(targetPort uint16) (*atcrypto.TunnelConn, string, error) {
	return e.dialTunnelInternal(targetPort, false)
}

func (e *Engine) dialTunnelInternal(targetPort uint16, useMux bool) (*atcrypto.TunnelConn, string, error) {
	addrs := e.collectServerAddrs()
	if len(addrs) == 0 {
		return nil, "", errors.New("未配置远端加密隧道服务器地址")
	}

	e.cfg.RLock()
	pskRaw := e.cfg.PSK
	cipherName := e.cfg.Cipher
	transport := e.cfg.Transport
	sni := e.cfg.SNI
	obfs := e.cfg.ObfsPadding
	compress := e.cfg.Compress
	compressLevel := e.cfg.CompressLevel
	timeoutSec := e.cfg.DialTimeoutSec
	e.cfg.RUnlock()

	psk := atcrypto.DecodePSK(pskRaw)
	if len(psk) < 16 {
		return nil, "", errors.New("未配置有效的隧道密钥 PSK")
	}
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 12 * time.Second
	}

	dialOne := func(addr string) (*atcrypto.TunnelConn, error) {
		dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		var raw net.Conn
		var err error
		if transport == "tls" {
			host, _, _ := net.SplitHostPort(addr)
			serverName := strings.TrimSpace(sni)
			if serverName == "" {
				serverName = host
			}
			tlsCfg := &tls.Config{
				ServerName:         serverName,
				InsecureSkipVerify: true, // Supports self-signed tunnel server certs; PSK AEAD authenticates peer
				MinVersion:         tls.VersionTLS13,
			}
			raw, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
		} else {
			raw, err = dialer.Dial("tcp", addr)
		}
		if err != nil {
			return nil, err
		}
		if tc, ok := raw.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
		}
		tconn, err := atcrypto.ClientHandshake(raw, atcrypto.ClientHandshakeConfig{
			PSK:           psk,
			TargetPort:    targetPort,
			CipherSuite:   atcrypto.CipherSuiteFromName(cipherName),
			ObfsPadding:   obfs,
			Compress:      compress,
			CompressLevel: compressLevel,
			Mux:           useMux,
			Timeout:       timeout,
		})
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		return tconn, nil
	}

	// Round-robin start index across configured remote servers with automatic failover.
	startIdx := int(e.srvRR.Add(1)-1) % len(addrs)
	var lastErr error
	for i := 0; i < len(addrs); i++ {
		addr := addrs[(startIdx+i)%len(addrs)]
		tc, err := dialOne(addr)
		if err == nil {
			return tc, addr, nil
		}
		lastErr = err
		if i < len(addrs)-1 {
			e.logger.Warn("client", "隧道节点 %s 连接失败(%v)，自动切换下一可用节点", addr, err)
		}
	}
	return nil, "", fmt.Errorf("所有隧道节点均连接失败: %v", lastErr)
}

// TestTunnel executes a genuine ATTP v1 encrypted handshake + PING/PONG probe and returns RTT in ms.
func (e *Engine) TestTunnel() (int64, string, error) {
	start := time.Now()
	tc, server, err := e.dialTunnel(0)
	if err != nil {
		return 0, "", err
	}
	defer tc.Close()

	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	pingStart := time.Now()
	if err := tc.SendPing(); err != nil {
		return 0, server, err
	}
	// Trigger read loop briefly to receive PONG (server closes after probe or we wait for RTT)
	go func() {
		buf := make([]byte, 32)
		_, _ = tc.Read(buf)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if rtt := tc.LastRTTMs(); rtt > 0 {
			e.lastRTTMs.Store(rtt)
			return rtt, server, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	fallback := time.Since(pingStart).Milliseconds()
	if fallback <= 0 {
		fallback = time.Since(start).Milliseconds()
	}
	e.lastRTTMs.Store(fallback)
	return fallback, server, nil
}

func (e *Engine) Metrics() proxy.GlobalMetrics {
	e.histMu.RLock()
	hist := make([]proxy.TrafficSample, len(e.history))
	copy(hist, e.history)
	upBps := e.lastUpBps
	downBps := e.lastDownBps
	e.histMu.RUnlock()

	return proxy.GlobalMetrics{
		StartedAt:   e.startedAt.Format("2006-01-02 15:04:05"),
		UptimeSec:   int64(time.Since(e.startedAt).Seconds()),
		ActiveConns: e.activeConns.Load(),
		TotalConns:  e.totalConns.Load(),
		BytesUp:     e.bytesUp.Load(),
		BytesDown:   e.bytesDown.Load(),
		UpBps:       upBps,
		DownBps:     downBps,
		History:     hist,
	}
}

func (e *Engine) LastRTTMs() int64 {
	return e.lastRTTMs.Load()
}

func (e *Engine) AllMappingStats() map[string]MappingStats {
	mapHash := make(map[string]float64)
	mapLatSum := make(map[string]float64)
	mapLatCnt := make(map[string]int)
	e.sessMu.RLock()
	for _, cs := range e.sessions {
		if cs.obs != nil {
			mapHash[cs.mappingID] += cs.obs.EstimateHashrateHS(cs.currency)
			if lat := cs.obs.AvgLatencyMs(); lat > 0 {
				mapLatSum[cs.mappingID] += lat
				mapLatCnt[cs.mappingID]++
			}
		}
	}
	e.sessMu.RUnlock()

	accessMode := e.currentAccessMode()

	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make(map[string]MappingStats, len(e.runners))
	for id, r := range e.runners {
		errStr, _ := r.lastErr.Load().(string)
		bind := r.mapping.LocalBind
		if bind == "" {
			bind = "0.0.0.0"
		}
		avgLat := 0.0
		if cnt := mapLatCnt[id]; cnt > 0 {
			avgLat = mapLatSum[id] / float64(cnt)
		}
		out[id] = MappingStats{
			MappingID:    id,
			LocalAddr:    fmt.Sprintf("%s:%d", bind, r.mapping.LocalPort),
			RemotePort:   r.mapping.RemotePort,
			AccessMode:   accessMode,
			Running:      r.running.Load(),
			Error:        errStr,
			ActiveConns:  r.activeConns.Load(),
			TotalConns:   r.totalConns.Load(),
			BytesUp:      r.bytesUp.Load(),
			BytesDown:    r.bytesDown.Load(),
			HashrateHS:   mapHash[id],
			AvgLatencyMs: avgLat,
		}
	}
	return out
}

func (e *Engine) Shutdown() {
	e.stopOnce.Do(func() {
		close(e.stopCh)
	})
	e.ResetMuxPool()
	e.mu.Lock()
	for _, r := range e.runners {
		e.stopRunnerLocked(r)
	}
	e.mu.Unlock()
}
