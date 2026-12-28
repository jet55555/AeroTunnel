package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/fault"
	"aerotunnel/internal/proxy"
)

// TunnelServer accepts encrypted ATTP v1 connections from tunnel-client nodes.
type TunnelServer struct {
	cfg          *config.ServerConfig
	manager      *proxy.Manager
	logger       *proxy.LogBuffer
	certHolder   *atcrypto.CertHolder
	replay       *atcrypto.ReplayCache
	faultHub     *FaultHub
	fleetControl *FleetControlHub
	gpuControl   *GPUControlHub

	mu        sync.Mutex
	ln        net.Listener
	cancel    context.CancelFunc
	running   atomic.Bool
	lastErr   atomic.Value
	listenStr atomic.Value

	handshakesOK   atomic.Int64
	handshakesFail atomic.Int64
	lastFailLog    atomic.Int64
}

func NewTunnelServer(cfg *config.ServerConfig, manager *proxy.Manager, logger *proxy.LogBuffer, tlsCert tls.Certificate) *TunnelServer {
	ts := &TunnelServer{
		cfg:          cfg,
		manager:      manager,
		logger:       logger,
		certHolder:   atcrypto.NewCertHolder(tlsCert),
		replay:       atcrypto.NewReplayCache(5 * time.Minute),
		faultHub:     NewFaultHub(),
		fleetControl: NewFleetControlHub(),
		gpuControl:   NewGPUControlHub(),
	}
	ts.lastErr.Store("")
	ts.listenStr.Store("")
	return ts
}

func (ts *TunnelServer) SetCertHolder(h *atcrypto.CertHolder) {
	if h != nil {
		ts.certHolder = h
	}
}

// FaultHub returns the server-side aggregation store fed by authenticated
// Mux clients. It is never exposed to unauthenticated HTTP routes.
func (ts *TunnelServer) FaultHub() *FaultHub {
	if ts == nil {
		return nil
	}
	return ts.faultHub
}

// FleetControlHub returns the server-side fleet-control authority fed only by
// signature-verified control exchanges on the private Mux stream.
func (ts *TunnelServer) FleetControlHub() *FleetControlHub {
	if ts == nil {
		return nil
	}
	return ts.fleetControl
}

// GPUControlHub returns the independent server-side Windows GPU control
// authority fed only by signed GPU control exchanges on Mux target 0.
func (ts *TunnelServer) GPUControlHub() *GPUControlHub {
	if ts == nil {
		return nil
	}
	return ts.gpuControl
}

// Restart reloads the tunnel listener from the latest ServerConfig.
func (ts *TunnelServer) Restart() error {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	ts.stopLocked()

	ts.cfg.RLock()
	tcfg := ts.cfg.Tunnel
	ts.cfg.RUnlock()

	if !tcfg.Enabled {
		ts.logger.Info("tunnel", "加密隧道服务已关闭")
		return nil
	}

	addr := fmt.Sprintf("%s:%d", tcfg.Bind, tcfg.Port)
	var ln net.Listener
	var err error
	if tcfg.Transport == "tls" {
		tlsCfg := &tls.Config{
			GetCertificate: ts.certHolder.GetCertificate,
			MinVersion:     tls.VersionTLS13,
		}
		ln, err = tls.Listen("tcp", addr, tlsCfg)
	} else {
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		ts.lastErr.Store(err.Error())
		ts.running.Store(false)
		ts.logger.Error("tunnel", "加密隧道监听 %s (%s) 失败: %v", addr, tcfg.Transport, err)
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	ts.ln = ln
	ts.cancel = cancel
	ts.running.Store(true)
	ts.lastErr.Store("")
	ts.listenStr.Store(addr)
	ts.logger.Info("tunnel", "加密隧道服务已启动: %s (传输=%s, 套件=%s, 长度混淆=%v)",
		addr, tcfg.Transport, tcfg.Cipher, tcfg.ObfsPadding)

	go ts.acceptLoop(ctx, ln)
	return nil
}

func (ts *TunnelServer) acceptLoop(ctx context.Context, ln net.Listener) {
	for {
		raw, err := ln.Accept()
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
		go ts.handleIncoming(raw)
	}
}

func (ts *TunnelServer) handleIncoming(raw net.Conn) {
	if tc, ok := raw.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}

	ts.cfg.RLock()
	psk := atcrypto.DecodePSK(ts.cfg.Tunnel.PSK)
	ts.cfg.RUnlock()

	allowPort := func(port uint16) bool {
		if port == 0 {
			return true // 0 is reserved for encrypted PING/PONG latency probe
		}
		return ts.manager.AllowTunnelPort(port)
	}

	tconn, meta, err := atcrypto.ServerHandshake(raw, psk, ts.replay, allowPort, 15*time.Second)
	if err != nil {
		ts.handshakesFail.Add(1)
		now := time.Now().Unix()
		prev := ts.lastFailLog.Load()
		if now-prev >= 10 && ts.lastFailLog.CompareAndSwap(prev, now) {
			hint := diagnoseHandshakeErr(err)
			ts.logger.Warn("tunnel", "隧道握手失败 (%s): %s [%v]", raw.RemoteAddr().String(), hint, err)
		}
		_ = raw.Close()
		return
	}
	ts.handshakesOK.Add(1)

	// Multiplexed ATTP session (FlagMux): one physical connection carries many logical streams.
	if meta.Mux {
		peer := raw.RemoteAddr().String()
		opened := time.Now()
		ms := atcrypto.NewMuxSession(tconn, false, func(stream *atcrypto.MuxStream, targetPort uint16) {
			if targetPort == fault.ControlStreamPort {
				ts.handleControlStream(stream)
				return
			}
			if ts.manager == nil || !ts.manager.AllowTunnelPort(targetPort) {
				_ = stream.Close()
				return
			}
			ts.manager.HandleTunnelStream(stream, targetPort, peer)
		})
		ts.logger.Info("tunnel", "Mux 物理连接已建立: %s", peer)
		// Log the lifetime of every physical mux connection. When all miners drop
		// at the same second this line pinpoints whether the peer closed the socket
		// (client-side pool reset / network reset) instead of a server-side timeout.
		go func() {
			<-ms.Closed()
			ts.logger.Info("tunnel", "Mux 物理连接已关闭: %s 存活=%s 残留流=%d",
				peer, time.Since(opened).Round(time.Second), ms.ActiveStreams())
		}()
		return
	}

	// TargetPort == 0: encrypted probe connection (client sends PING, TunnelConn auto-replies PONG).
	if meta.TargetPort == 0 {
		defer tconn.Close()
		_ = tconn.SetDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 64)
		_, _ = tconn.Read(buf)
		return
	}

	ts.manager.HandleTunnelStream(tconn, meta.TargetPort, raw.RemoteAddr().String())
}

func (ts *TunnelServer) stopLocked() {
	if ts.cancel != nil {
		ts.cancel()
		ts.cancel = nil
	}
	if ts.ln != nil {
		_ = ts.ln.Close()
		ts.ln = nil
	}
	ts.running.Store(false)
}

func (ts *TunnelServer) Shutdown() {
	ts.mu.Lock()
	ts.stopLocked()
	ts.mu.Unlock()
}

type TunnelStatus struct {
	Running        bool   `json:"running"`
	ListenAddr     string `json:"listen_addr"`
	Error          string `json:"error,omitempty"`
	HandshakesOK   int64  `json:"handshakes_ok"`
	HandshakesFail int64  `json:"handshakes_fail"`
}

func (ts *TunnelServer) Status() TunnelStatus {
	errStr, _ := ts.lastErr.Load().(string)
	listen, _ := ts.listenStr.Load().(string)
	return TunnelStatus{
		Running:        ts.running.Load(),
		ListenAddr:     listen,
		Error:          errStr,
		HandshakesOK:   ts.handshakesOK.Load(),
		HandshakesFail: ts.handshakesFail.Load(),
	}
}

func diagnoseHandshakeErr(err error) string {
	s := strings.ToLower(err.Error())
	switch {
	case strings.Contains(s, "does not look like a tls handshake"), strings.Contains(s, "oversized record"), strings.Contains(s, "record type"):
		return "客户端可能误选了 ATTP-TCP，请改为 ATTP-TLS 并与服务端保持一致"
	case strings.Contains(s, "magic"), strings.Contains(s, "header"), strings.Contains(s, "version"):
		return "协议头不匹配（请检查客户端与服务端传输模式 TCP/TLS 是否一致）"
	case strings.Contains(s, "auth"), strings.Contains(s, "decrypt"), strings.Contains(s, "mac"), strings.Contains(s, "tag"):
		return "PSK 共享密钥不匹配，请重新复制并导入服务端接入码"
	case strings.Contains(s, "timestamp"), strings.Contains(s, "skew"), strings.Contains(s, "replay"):
		return "客户端与服务端系统时间偏差超过 2 分钟或检测到重放包，请校准系统时间"
	case strings.Contains(s, "port"), strings.Contains(s, "denied"), strings.Contains(s, "forbidden"):
		return "目标转发端口未在服务端启用，请核对远端端口号"
	default:
		return "握手校验未通过（请检查客户端传输模式、PSK 密钥与网络连通性）"
	}
}
