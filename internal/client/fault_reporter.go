package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/fault"
	"aerotunnel/internal/miner"
	"aerotunnel/internal/proxy"
)

const (
	defaultFaultReportInterval = 60 * time.Second
	maxFaultReportBytes        = 8 << 20
	faultReportTimeout         = 15 * time.Second
)

// FaultReporter periodically sends a metadata-only normalized fault snapshot
// to the already configured AeroTunnel server through a private encrypted
// Mux stream. It never sends credentials, wallet/worker names, pool URLs or
// logs and never performs device control.
type FaultReporter struct {
	engine    *Engine
	fleet     *miner.Manager
	logger    *proxy.LogBuffer
	version   string
	disabled  bool
	agentID   string
	siteID    string
	interval  time.Duration
	seq       atomic.Uint64
	history   *FaultHistoryBuffer
	observeMu sync.Mutex

	mu     sync.Mutex
	status FaultReporterStatus
}

type FaultReporterStatus struct {
	Enabled             bool   `json:"enabled"`
	TransportReady      bool   `json:"transport_ready"`
	IntervalSec         int    `json:"interval_sec"`
	AgentID             string `json:"agent_id"`
	SiteID              string `json:"site_id,omitempty"`
	LastAttemptAtTs     int64  `json:"last_attempt_at_ts,omitempty"`
	LastSuccessAtTs     int64  `json:"last_success_at_ts,omitempty"`
	LastError           string `json:"last_error,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures,omitempty"`
	LastSequence        uint64 `json:"last_sequence,omitempty"`
	LastMiners          int    `json:"last_miners,omitempty"`
	LastOutcomes        int    `json:"last_outcomes,omitempty"`
	LastEventsSent      int    `json:"last_events_sent,omitempty"`
	LastEventsAccepted  int    `json:"last_events_accepted,omitempty"`
	PendingEvents       int    `json:"pending_events,omitempty"`
	BufferedEvents      int    `json:"buffered_events,omitempty"`
}

var (
	errFaultReportDisabled = errors.New("故障摘要上报已关闭")
	errFaultReportNoMux    = errors.New("故障摘要上报需要启用加密隧道的 Mux 模式")
)

// NewFaultReporter creates the background reporter. Configuration is read
// once when the service starts; Mux disabled/disabled config is reported
// clearly instead of silently opening an alternative network path.
func NewFaultReporter(engine *Engine, fleet *miner.Manager, logger *proxy.LogBuffer, version string) *FaultReporter {
	r := &FaultReporter{engine: engine, fleet: fleet, logger: logger, version: version, interval: defaultFaultReportInterval, history: NewFaultHistoryBuffer()}
	if engine != nil && engine.cfg != nil {
		engine.cfg.RLock()
		r.disabled = engine.cfg.DisableFaultReport
		r.siteID = strings.TrimSpace(engine.cfg.SiteID)
		if sec := engine.cfg.FaultReportIntervalSec; sec > 0 {
			r.interval = time.Duration(sec) * time.Second
		}
		retentionDays := engine.cfg.FaultHistoryRetentionDays
		mux := engine.cfg.MuxEnabled
		engine.cfg.RUnlock()
		if retentionDays > 0 {
			r.history.SetPolicy(retentionDays, 0)
		}
		if !r.disabled {
			r.agentID = engine.cfg.EnsureAgentID()
		}
		r.status.TransportReady = mux
	}
	r.status.Enabled = !r.disabled
	r.status.IntervalSec = int(r.interval / time.Second)
	r.status.AgentID = r.agentID
	r.status.SiteID = r.siteID
	return r
}

// SetHistoryStore enables the client-local NDJSON recent buffer and offline
// queue (usually data/fault-history.ndjson). Call before Run/SyncOnce.
func (r *FaultReporter) SetHistoryStore(path string) error {
	if r == nil {
		return errors.New("故障摘要上报未初始化")
	}
	if r.history == nil {
		r.history = NewFaultHistoryBuffer()
	}
	if r.engine != nil && r.engine.cfg != nil {
		r.engine.cfg.RLock()
		days := r.engine.cfg.FaultHistoryRetentionDays
		r.engine.cfg.RUnlock()
		if days > 0 {
			r.history.SetPolicy(days, 0)
		}
	}
	return r.history.Open(path)
}

// HistoryBuffer exposes the local buffer for diagnostics/tests.
func (r *FaultReporter) HistoryBuffer() *FaultHistoryBuffer {
	if r == nil {
		return nil
	}
	return r.history
}

// Status returns a copy of the reporter state for local diagnostics/tests.
func (r *FaultReporter) Status() FaultReporterStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

// BuildSnapshot reads the current local ledger/reports and constructs the
// normalized uplink payload. It performs no network I/O and no device access.
func (r *FaultReporter) BuildSnapshot() fault.AgentSnapshot {
	snap := fault.AgentSnapshot{
		SchemaVersion: fault.AgentSnapshotSchemaVersion,
		AgentID:       r.agentID,
		SiteID:        r.siteID,
		AgentVersion:  r.version,
		GeneratedAtTs: time.Now().UnixMilli(),
		Sequence:      r.seq.Add(1),
	}
	if r.fleet == nil {
		return snap
	}
	list := r.fleet.Snapshot()
	snap.Miners = make([]fault.AgentMiner, 0, len(list.Miners))
	for _, m := range list.Miners {
		rep, ok := r.fleet.FaultReport(m.IP)
		if !ok {
			continue
		}
		snap.Miners = append(snap.Miners, fault.AgentMiner{
			IP: m.IP, MAC: m.MAC, Brand: m.Brand, Model: m.Model, Firmware: m.Firmware,
			Status: m.Status, LastSuccessTs: m.LastSuccessTs, UpdatedAtTs: m.UpdatedAtTs, Report: rep,
		})
	}
	for _, out := range r.fleet.FaultOutcomes("") {
		out.AgentID = r.agentID
		out.SiteID = r.siteID
		snap.Outcomes = append(snap.Outcomes, out)
	}
	if len(snap.Miners) > fault.MaxAgentMiners {
		snap.Miners = snap.Miners[:fault.MaxAgentMiners]
	}
	if r.history != nil {
		snap.Events = r.history.PendingBatch(fault.MaxSnapshotEvents)
	}
	return snap
}

// observeFaults diffs the current local fault reports against the local
// buffer's open episodes, opening new episodes and closing recovered ones.
// Events stay queued until the server acknowledges their deterministic IDs.
func (r *FaultReporter) observeFaults(now int64) {
	if r == nil || r.history == nil || r.fleet == nil || r.agentID == "" {
		return
	}
	r.observeMu.Lock()
	defer r.observeMu.Unlock()
	active := make(map[string]fault.Event)
	list := r.fleet.Snapshot()
	for _, m := range list.Miners {
		rep, ok := r.fleet.FaultReport(m.IP)
		if !ok || rep.Stale {
			continue
		}
		for _, f := range rep.Findings {
			if f.Stale || strings.TrimSpace(f.Code) == "" {
				continue
			}
			key := fault.FaultKey(f.RuleID, f.Code)
			if key == "" {
				continue
			}
			idxKey := strings.Join([]string{r.agentID, m.IP, key}, "|")
			openedAt := f.ObservedAtTs
			if openedAt <= 0 {
				openedAt = rep.ObservedAtTs
			}
			if openedAt <= 0 {
				openedAt = now
			}
			am := fault.AgentMiner{IP: m.IP, MAC: m.MAC, Brand: m.Brand, Model: m.Model, Firmware: m.Firmware}
			if existing, ok := r.history.ActiveOpenEvent(r.agentID, m.IP, key); ok {
				ev := clientEventFromFinding(r.agentID, r.siteID, am, f, rep, existing.OpenedAtTs)
				ev.LastSeenAtTs = now
				active[idxKey] = ev
				continue
			}
			ev := clientEventFromFinding(r.agentID, r.siteID, am, f, rep, openedAt)
			ev.LastSeenAtTs = now
			if ev.LastSeenAtTs < ev.OpenedAtTs {
				ev.LastSeenAtTs = ev.OpenedAtTs
			}
			active[idxKey] = ev
		}
	}
	keys := make([]string, 0, len(active))
	for k := range active {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_ = r.history.Upsert(active[k], false, now)
	}
	for _, ev := range r.history.OpenEvents() {
		if ev.AgentID != r.agentID {
			continue
		}
		k := strings.Join([]string{ev.AgentID, ev.MinerIP, ev.FaultKey}, "|")
		if _, ok := active[k]; ok {
			continue
		}
		closed := cloneFaultEvent(ev)
		closed.Status = fault.EventStatusRecovered
		rec := now
		if rec < closed.OpenedAtTs {
			rec = closed.OpenedAtTs
		}
		closed.RecoveredAtTs = rec
		closed.DurationMs = rec - closed.OpenedAtTs
		if closed.LastSeenAtTs > rec || closed.LastSeenAtTs < closed.OpenedAtTs {
			closed.LastSeenAtTs = rec
		}
		_ = r.history.Upsert(closed, false, now)
	}
}

// SyncOnce sends one snapshot and reads the server acknowledgement. It only
// uses the configured encrypted tunnel's Mux pool and never falls back to an
// unencrypted or unauthenticated endpoint.
func (r *FaultReporter) SyncOnce(ctx context.Context) error {
	if r == nil || r.disabled {
		return errFaultReportDisabled
	}
	if r.engine == nil {
		return errors.New("隧道引擎未初始化")
	}
	r.engine.cfg.RLock()
	mux := r.engine.cfg.MuxEnabled
	r.engine.cfg.RUnlock()
	if !mux {
		return errFaultReportNoMux
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	r.mu.Lock()
	r.status.LastAttemptAtTs = now
	r.mu.Unlock()
	r.observeFaults(now)
	snap := r.BuildSnapshot()
	payload, err := json.Marshal(snap)
	if err != nil {
		return fmt.Errorf("编码故障摘要失败: %w", err)
	}
	if len(payload) == 0 || len(payload) > maxFaultReportBytes {
		err = fmt.Errorf("故障摘要超过 %d 字节上限", maxFaultReportBytes)
		r.recordResult(err)
		return err
	}
	conn, route, err := r.engine.openTunnelConn(fault.ControlStreamPort)
	if err != nil {
		r.recordResult(err)
		return err
	}
	defer conn.Close()
	if route != "mux" {
		err = errFaultReportNoMux
		r.recordResult(err)
		return err
	}
	deadline := time.Now().Add(faultReportTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err = conn.Write(append(payload, '\n')); err != nil {
		err = fmt.Errorf("发送故障摘要失败: %w", err)
		r.recordResult(err)
		return err
	}
	line, err := bufio.NewReader(io.LimitReader(conn, 8192)).ReadBytes('\n')
	if err != nil {
		err = fmt.Errorf("读取服务端确认失败: %w", err)
		r.recordResult(err)
		return err
	}
	var ack fault.AgentAck
	if err := json.Unmarshal(line, &ack); err != nil || !ack.OK {
		if err == nil {
			err = errors.New("服务端拒绝了故障摘要")
		}
		if ack.Error != "" {
			err = fmt.Errorf("%v: %s", err, ack.Error)
		}
		r.recordResult(err)
		return err
	}
	// Only an explicit accepted ID list clears the bounded offline queue.
	// Old servers ignore the omitempty events field and omit accepted IDs, so
	// unacknowledged events remain queued for a bounded retry.
	if err := r.applyEventAck(snap.Events, ack, time.Now().UnixMilli()); err != nil {
		r.recordResult(err)
		return err
	}
	r.recordResult(nil)
	r.mu.Lock()
	r.status.LastSuccessAtTs = time.Now().UnixMilli()
	r.status.LastError = ""
	r.status.ConsecutiveFailures = 0
	r.status.LastSequence = snap.Sequence
	r.status.LastMiners = ack.Miners
	r.status.LastOutcomes = ack.OutcomesAdded
	r.status.LastEventsSent = len(snap.Events)
	r.status.LastEventsAccepted = ack.EventsAccepted
	if r.history != nil {
		r.status.PendingEvents = r.history.PendingCount()
		r.status.BufferedEvents = r.history.Len()
	}
	r.status.TransportReady = true
	r.mu.Unlock()
	return nil
}

// applyEventAck clears acknowledged event IDs from the offline queue. An ack
// from an older server has no accepted_event_ids, so queued events stay for a
// bounded retry until a newer server acknowledges them.
func (r *FaultReporter) applyEventAck(sent []fault.Event, ack fault.AgentAck, now int64) error {
	if r == nil || r.history == nil || len(sent) == 0 || len(ack.AcceptedEventIDs) == 0 {
		return nil
	}
	return r.history.MarkSynced(ack.AcceptedEventIDs, now)
}

func (r *FaultReporter) recordResult(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.status.LastError = ""
		r.status.ConsecutiveFailures = 0
		return
	}
	r.status.ConsecutiveFailures++
	msg := err.Error()
	if len(msg) > 240 {
		msg = msg[:240]
	}
	r.status.LastError = msg
}

// Run sends an initial snapshot shortly after startup and then follows the
// configured interval until stopCh closes. Errors are rate-limited to the
// first failure/recovery transition rather than spamming tunnel logs.
func (r *FaultReporter) Run(stopCh <-chan struct{}) {
	if r == nil {
		return
	}
	if r.disabled {
		if r.logger != nil {
			r.logger.Info("fault", "矿机故障摘要上报已关闭（disable_fault_report）")
		}
		return
	}
	if !r.status.TransportReady {
		if r.logger != nil {
			r.logger.Info("fault", "未启用 Mux 加密隧道，跳过服务端故障摘要上报")
		}
		return
	}
	if r.logger != nil {
		r.logger.Info("fault", "矿机故障摘要上报已启用：每 %d 秒经既有加密 Mux 隧道发送脱敏摘要", r.status.IntervalSec)
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	failing := false
	for {
		select {
		case <-stopCh:
			return
		case <-timer.C:
			ctx, cancel := context.WithTimeout(context.Background(), faultReportTimeout)
			err := r.SyncOnce(ctx)
			cancel()
			if err != nil {
				if !failing && r.logger != nil {
					r.logger.Warn("fault", "故障摘要上报失败（将按周期重试）: %v", err)
				}
				failing = true
			} else if failing && r.logger != nil {
				r.logger.Info("fault", "故障摘要上报已恢复")
				failing = false
			}
			timer.Reset(r.interval)
		}
	}
}
