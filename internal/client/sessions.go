package client

import (
	"net"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
)

// ClientSessionInfo describes one active local miner TCP connection accepted by a client mapping.
type ClientSessionInfo struct {
	ID              string  `json:"id"`
	MappingID       string  `json:"mapping_id"`
	MappingName     string  `json:"mapping_name"`
	LocalPort       uint16  `json:"local_port"`
	RemotePort      uint16  `json:"remote_port"`
	AccessMode      string  `json:"access_mode"`
	MinerIP         string  `json:"miner_ip"`
	MinerAddr       string  `json:"miner_addr"`
	Worker          string  `json:"worker"`
	HashrateHS      float64 `json:"hashrate_hs"`
	AvgLatencyMs    float64 `json:"avg_latency_ms"`
	SharesSubmitted uint64  `json:"shares_submitted"`
	SharesAccepted  uint64  `json:"shares_accepted"`
	SharesRejected  uint64  `json:"shares_rejected"`
	BytesUp         int64   `json:"bytes_up"`
	BytesDown       int64   `json:"bytes_down"`
	ConnectedAt     string  `json:"connected_at"`
	ConnectedAtTS   int64   `json:"connected_at_ts"`
	DurationSec     int64   `json:"duration_sec"`
}

type clientSession struct {
	id          string
	mappingID   string
	mappingName string
	currency    string
	localPort   uint16
	remotePort  uint16
	accessMode  string
	minerIP     string
	minerAddr   string
	connectedAt time.Time
	bytesUp     atomic.Int64
	bytesDown   atomic.Int64
	obs         *proxy.StratumObserver
}

func splitMinerIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if remoteAddr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(remoteAddr, "[]")
}

func inferMappingCurrency(name string) string {
	up := strings.ToUpper(name)
	if strings.Contains(up, "LTC") || strings.Contains(up, "SCRYPT") {
		return "LTC"
	}
	return "BTC"
}

func (e *Engine) currentAccessMode() string {
	e.cfg.RLock()
	tr := strings.ToLower(strings.TrimSpace(e.cfg.Transport))
	muxOn := e.cfg.MuxEnabled
	e.cfg.RUnlock()
	if tr != "tls" {
		tr = "tcp"
	}
	if muxOn {
		return tr + "_mux"
	}
	return tr
}

func (e *Engine) registerSession(runner *mappingRunner, remoteAddr string) *clientSession {
	cs := &clientSession{
		id:          atcrypto.GenerateRandomHex(6),
		mappingID:   runner.mapping.ID,
		mappingName: runner.mapping.Name,
		currency:    inferMappingCurrency(runner.mapping.Name),
		localPort:   runner.mapping.LocalPort,
		remotePort:  runner.mapping.RemotePort,
		accessMode:  e.currentAccessMode(),
		minerIP:     splitMinerIP(remoteAddr),
		minerAddr:   remoteAddr,
		connectedAt: time.Now(),
		obs:         proxy.NewStratumObserver(),
	}
	e.sessMu.Lock()
	e.sessions[cs.id] = cs
	e.sessMu.Unlock()
	return cs
}

func (e *Engine) unregisterSession(id string) {
	e.sessMu.Lock()
	delete(e.sessions, id)
	e.sessMu.Unlock()
}

// ListSessions returns active local miner connections sorted by MinerIP then ConnectedAtTS.
func (e *Engine) ListSessions() []ClientSessionInfo {
	e.sessMu.RLock()
	out := make([]ClientSessionInfo, 0, len(e.sessions))
	now := time.Now()
	for _, cs := range e.sessions {
		var worker string
		var sub, acc, rej uint64
		var hr, lat float64
		if cs.obs != nil {
			worker, sub, acc, rej = cs.obs.Snapshot()
			hr = cs.obs.EstimateHashrateHS(cs.currency)
			lat = cs.obs.AvgLatencyMs()
		}
		out = append(out, ClientSessionInfo{
			ID:              cs.id,
			MappingID:       cs.mappingID,
			MappingName:     cs.mappingName,
			LocalPort:       cs.localPort,
			RemotePort:      cs.remotePort,
			AccessMode:      cs.accessMode,
			MinerIP:         cs.minerIP,
			MinerAddr:       cs.minerAddr,
			Worker:          worker,
			HashrateHS:      hr,
			AvgLatencyMs:    lat,
			SharesSubmitted: sub,
			SharesAccepted:  acc,
			SharesRejected:  rej,
			BytesUp:         cs.bytesUp.Load(),
			BytesDown:       cs.bytesDown.Load(),
			ConnectedAt:     cs.connectedAt.Format("15:04:05"),
			ConnectedAtTS:   cs.connectedAt.UnixMilli(),
			DurationSec:     int64(now.Sub(cs.connectedAt).Seconds()),
		})
	}
	e.sessMu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].MinerIP != out[j].MinerIP {
			return out[i].MinerIP < out[j].MinerIP
		}
		return out[i].ConnectedAtTS < out[j].ConnectedAtTS
	})
	return out
}
