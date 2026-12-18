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

// ClientSessionQuery filters and paginates active local miner connections.
type ClientSessionQuery struct {
	MappingID string
	Query     string // case-insensitive substring on miner_ip / worker / mapping_name
	Page      int
	PageSize  int
}

// ClientSessionPage is the paginated response for client sessions.
type ClientSessionPage struct {
	Sessions []ClientSessionInfo `json:"sessions"`
	Total    int                 `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
	HasMore  bool                `json:"has_more"`
}

func (e *Engine) snapshotSessions() []*clientSession {
	e.sessMu.RLock()
	snaps := make([]*clientSession, 0, len(e.sessions))
	for _, cs := range e.sessions {
		snaps = append(snaps, cs)
	}
	e.sessMu.RUnlock()
	return snaps
}

// QuerySessions filters, sorts (MinerIP then ConnectedAtTS), and optionally paginates active local miner connections.
func (e *Engine) QuerySessions(q ClientSessionQuery) ClientSessionPage {
	snaps := e.snapshotSessions()
	now := time.Now()
	needle := strings.ToLower(strings.TrimSpace(q.Query))
	mapFilter := strings.TrimSpace(q.MappingID)

	out := make([]ClientSessionInfo, 0, len(snaps))
	for _, cs := range snaps {
		if mapFilter != "" && cs.mappingID != mapFilter {
			continue
		}
		var worker string
		var sub, acc, rej uint64
		var hr, lat float64
		if cs.obs != nil {
			worker, sub, acc, rej = cs.obs.Snapshot()
		}
		if needle != "" {
			if !strings.Contains(strings.ToLower(cs.minerIP), needle) &&
				!strings.Contains(strings.ToLower(worker), needle) &&
				!strings.Contains(strings.ToLower(cs.mappingName), needle) {
				continue
			}
		}
		if cs.obs != nil {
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

	sort.Slice(out, func(i, j int) bool {
		if out[i].MinerIP != out[j].MinerIP {
			return out[i].MinerIP < out[j].MinerIP
		}
		return out[i].ConnectedAtTS < out[j].ConnectedAtTS
	})

	total := len(out)
	if q.Page <= 0 && q.PageSize <= 0 {
		return ClientSessionPage{
			Sessions: out,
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
		return ClientSessionPage{
			Sessions: []ClientSessionInfo{},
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
	return ClientSessionPage{
		Sessions: out[start:end],
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		HasMore:  end < total,
	}
}

// ListSessions returns active local miner connections sorted by MinerIP then ConnectedAtTS.
func (e *Engine) ListSessions() []ClientSessionInfo {
	return e.QuerySessions(ClientSessionQuery{}).Sessions
}
