package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"aerotunnel/internal/fault"
)

const (
	faultHubStoreSchema     = "aerotunnel-server-fault-hub-v1"
	MaxFaultSnapshotBytes   = 8 << 20
	MaxFaultHubOutcomes     = 20000
	MaxFaultHubAgents       = 1024
	FaultAgentStaleAfterMs  = 5 * 60 * 1000
	maxStoredFaultFindings  = 32
	maxStoredFaultFacts     = 32
	maxStoredFaultTextRunes = 280
)

type storedFaultAgent struct {
	Snapshot     fault.AgentSnapshot `json:"snapshot"`
	ReceivedAtTs int64               `json:"received_at_ts"`
}

type faultHubStore struct {
	SchemaVersion string             `json:"schema_version"`
	UpdatedAtTs   int64              `json:"updated_at_ts"`
	Agents        []storedFaultAgent `json:"agents"`
	Outcomes      []fault.Outcome    `json:"outcomes,omitempty"`
}

// FaultHub is the server-side aggregation store for normalized fault
// snapshots received from authenticated clients over the ATTP Mux control
// stream. It is read-only with respect to miners and never sends commands.
type FaultHub struct {
	mu          sync.RWMutex
	agents      map[string]storedFaultAgent
	outcomes    []fault.Outcome
	outcomeSeen map[string]bool
	storePath   string
	lastIngest  int64

	// Authoritative append-only fault history (data/fault-history.ndjson).
	historyPath          string
	history              []fault.Event
	historyIdx           map[string]int
	keyIdx               map[string][]int
	manual               []fault.ManualRecord
	manualIdx            map[string]int
	manualEdits          []fault.ManualEdit
	historyLines         int
	historyRetentionDays int
	maxHistoryRecords    int
	pendingRecords       []faultHistoryRecord
	// legacySnapshotAck is an internal test hook emulating an older server
	// that ignores incremental events/history so client offline-queue upgrade
	// compatibility can be exercised end-to-end. Never set in production.
	legacySnapshotAck bool
}

func NewFaultHub() *FaultHub {
	return &FaultHub{
		agents: make(map[string]storedFaultAgent), outcomeSeen: make(map[string]bool),
		historyIdx: make(map[string]int), keyIdx: make(map[string][]int), manualIdx: make(map[string]int),
		historyRetentionDays: defaultFaultHistoryDays, maxHistoryRecords: defaultFaultHistoryMax,
	}
}

// SetStorePath loads an existing hub file (if present) and enables atomic
// persistence on future ingest. Empty path disables disk persistence.
func (h *FaultHub) SetStorePath(path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.storePath = strings.TrimSpace(path)
	h.agents = make(map[string]storedFaultAgent)
	h.outcomes = nil
	h.outcomeSeen = make(map[string]bool)
	h.resetHistoryLocked()
	h.pendingRecords = nil
	if h.storePath == "" {
		h.historyPath = ""
		return nil
	}
	h.historyPath = filepath.Join(filepath.Dir(h.storePath), "fault-history.ndjson")
	if err := h.loadHistoryLocked(); err != nil {
		return err
	}
	data, err := os.ReadFile(h.storePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取故障汇聚数据失败: %w", err)
	}
	if len(data) == 0 {
		return nil
	}
	var st faultHubStore
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("解析故障汇聚数据失败: %w", err)
	}
	if st.SchemaVersion != faultHubStoreSchema {
		return fmt.Errorf("不支持的故障汇聚数据版本: %q", st.SchemaVersion)
	}
	for _, rec := range st.Agents {
		if rec.Snapshot.AgentID == "" {
			continue
		}
		h.agents[rec.Snapshot.AgentID] = rec
	}
	for _, out := range st.Outcomes {
		if !fault.IsValidOutcomeCategory(out.ActualCategory) || net.ParseIP(strings.TrimSpace(out.MinerIP)) == nil {
			continue
		}
		key := faultOutcomeKey(out)
		if !h.outcomeSeen[key] {
			h.outcomeSeen[key] = true
			h.outcomes = append(h.outcomes, out)
		}
	}
	if len(h.outcomes) > MaxFaultHubOutcomes {
		h.outcomes = append([]fault.Outcome(nil), h.outcomes[len(h.outcomes)-MaxFaultHubOutcomes:]...)
		h.rebuildOutcomeSeenLocked()
	}
	return nil
}

func (h *FaultHub) rebuildOutcomeSeenLocked() {
	h.outcomeSeen = make(map[string]bool, len(h.outcomes))
	for _, out := range h.outcomes {
		h.outcomeSeen[faultOutcomeKey(out)] = true
	}
}

func (h *FaultHub) persistLocked() error {
	if h.storePath == "" {
		return nil
	}
	agentIDs := make([]string, 0, len(h.agents))
	for id := range h.agents {
		agentIDs = append(agentIDs, id)
	}
	sort.Strings(agentIDs)
	st := faultHubStore{SchemaVersion: faultHubStoreSchema, UpdatedAtTs: time.Now().UnixMilli(), Outcomes: append([]fault.Outcome(nil), h.outcomes...)}
	for _, id := range agentIDs {
		st.Agents = append(st.Agents, h.agents[id])
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(h.storePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := h.storePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, h.storePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func faultOutcomeKey(out fault.Outcome) string {
	return strings.Join([]string{out.AgentID, out.MinerIP, fmt.Sprintf("%d", out.RecordedAtTs), out.ActualCategory, out.PrimaryCode, out.PrimaryRuleID}, "|")
}

func clipFaultText(s string, maxRunes int) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		r := []rune(s)
		s = string(r[:maxRunes])
	}
	return s
}

func validFaultAgentID(id string) bool {
	if len(id) < 6 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func sanitizeFaultBrief(b *fault.Brief) *fault.Brief {
	if b == nil {
		return nil
	}
	out := fault.Brief{
		Code: clipFaultText(b.Code, 96), RuleID: clipFaultText(b.RuleID, 120), Category: clipFaultText(b.Category, 32),
		Severity: clipFaultText(b.Severity, 16), Confidence: clipFaultText(b.Confidence, 16), Title: clipFaultText(b.Title, maxStoredFaultTextRunes), Stale: b.Stale,
	}
	return &out
}

func sanitizeReportForHub(rep fault.Report) (fault.Report, error) {
	if rep.SchemaVersion != fault.SchemaVersion {
		return fault.Report{}, fmt.Errorf("不支持的故障报告版本 %q", rep.SchemaVersion)
	}
	out := fault.Report{
		SchemaVersion: rep.SchemaVersion, CatalogVersion: clipFaultText(rep.CatalogVersion, 64),
		ObservedAtTs: rep.ObservedAtTs, AnalyzedAtTs: rep.AnalyzedAtTs, Stale: rep.Stale,
		Note: clipFaultText(rep.Note, maxStoredFaultTextRunes), Primary: sanitizeFaultBrief(rep.Primary),
	}
	if out.CatalogVersion == "" {
		out.CatalogVersion = "unknown"
	}
	for i, fact := range rep.Facts {
		if i >= maxStoredFaultFacts {
			break
		}
		label := clipFaultText(fact.Label, 80)
		value := clipFaultText(fact.Value, maxStoredFaultTextRunes)
		if label != "" || value != "" {
			out.Facts = append(out.Facts, fault.Fact{Label: label, Value: value})
		}
	}
	for i, f := range rep.Findings {
		if i >= maxStoredFaultFindings {
			break
		}
		nf := fault.Finding{
			RuleID: clipFaultText(f.RuleID, 120), Code: clipFaultText(f.Code, 96), Category: clipFaultText(f.Category, 32),
			Severity: clipFaultText(f.Severity, 16), Confidence: clipFaultText(f.Confidence, 16), ObservedAtTs: f.ObservedAtTs,
			RawCode: clipFaultText(f.RawCode, 160), Title: clipFaultText(f.Title, maxStoredFaultTextRunes),
			Summary: clipFaultText(f.Summary, 1200), Source: clipFaultText(f.Source, 160), Stale: f.Stale,
		}
		for j, s := range f.PossibleCauses {
			if j < 12 {
				nf.PossibleCauses = append(nf.PossibleCauses, clipFaultText(s, maxStoredFaultTextRunes))
			}
		}
		for j, s := range f.Checks {
			if j < 12 {
				nf.Checks = append(nf.Checks, clipFaultText(s, maxStoredFaultTextRunes))
			}
		}
		for j, ev := range f.Evidence {
			if j < 24 {
				nf.Evidence = append(nf.Evidence, fault.EvidenceItem{Field: clipFaultText(ev.Field, 96), Value: clipFaultText(ev.Value, 240), Source: clipFaultText(ev.Source, 160)})
			}
		}
		if nf.Code == "" {
			continue
		}
		out.Findings = append(out.Findings, nf)
	}
	if out.Primary == nil && len(out.Findings) > 0 {
		f := out.Findings[0]
		out.Primary = &fault.Brief{Code: f.Code, RuleID: f.RuleID, Category: f.Category, Severity: f.Severity, Title: f.Title, Confidence: f.Confidence, Stale: f.Stale}
	}
	return out, nil
}

func sanitizeAgentSnapshotForHub(in fault.AgentSnapshot) (fault.AgentSnapshot, []fault.Outcome, error) {
	if in.SchemaVersion != fault.AgentSnapshotSchemaVersion {
		return fault.AgentSnapshot{}, nil, fmt.Errorf("不支持的矿机故障摘要版本 %q", in.SchemaVersion)
	}
	if !validFaultAgentID(in.AgentID) {
		return fault.AgentSnapshot{}, nil, errors.New("agent_id 无效")
	}
	if len(in.Miners) > fault.MaxAgentMiners {
		return fault.AgentSnapshot{}, nil, fmt.Errorf("矿机数量超过上限 %d", fault.MaxAgentMiners)
	}
	out := fault.AgentSnapshot{
		SchemaVersion: in.SchemaVersion, AgentID: in.AgentID, SiteID: clipFaultText(in.SiteID, 64),
		AgentVersion: clipFaultText(in.AgentVersion, 64), GeneratedAtTs: in.GeneratedAtTs, Sequence: in.Sequence,
	}
	seenIP := make(map[string]bool, len(in.Miners))
	syntheticIPs := make(map[string]bool)
	for _, m := range in.Miners {
		ip := strings.TrimSpace(m.IP)
		if net.ParseIP(ip) == nil {
			return fault.AgentSnapshot{}, nil, errors.New("矿机 IP 无效")
		}
		if isSyntheticFaultMiner(ip, m.Model, m.Brand) {
			// Local synthetic mock devices (127.0.0.1 / AvalonMiner Synthetic
			// Mock) are development fixtures and must not be persisted in the
			// production fault monitoring view.
			syntheticIPs[ip] = true
			continue
		}
		if seenIP[ip] {
			return fault.AgentSnapshot{}, nil, errors.New("同一次摘要包含重复矿机 IP")
		}
		seenIP[ip] = true
		rep, err := sanitizeReportForHub(m.Report)
		if err != nil {
			return fault.AgentSnapshot{}, nil, err
		}
		st := clipFaultText(m.Status, 16)
		switch st {
		case "", "online", "warn", "error", "offline":
		default:
			st = "unknown"
		}
		out.Miners = append(out.Miners, fault.AgentMiner{
			IP: ip, MAC: clipFaultText(m.MAC, 32), Brand: clipFaultText(m.Brand, 32), Model: clipFaultText(m.Model, 96),
			Firmware: clipFaultText(m.Firmware, 120), Status: st, LastSuccessTs: m.LastSuccessTs, UpdatedAtTs: m.UpdatedAtTs, Report: rep,
		})
	}
	if len(in.Outcomes) > 500 {
		return fault.AgentSnapshot{}, nil, errors.New("实际原因记录超过单次上限")
	}
	var outcomes []fault.Outcome
	for _, item := range in.Outcomes {
		if item.SchemaVersion != fault.OutcomeSchemaVersion || !fault.IsValidOutcomeCategory(item.ActualCategory) || item.RecordedAtTs <= 0 {
			continue
		}
		item.MinerIP = strings.TrimSpace(item.MinerIP)
		if net.ParseIP(item.MinerIP) == nil || syntheticIPs[item.MinerIP] {
			continue
		}
		item.CatalogVersion = clipFaultText(item.CatalogVersion, 64)
		item.AgentID = out.AgentID
		item.SiteID = out.SiteID
		item.MinerBrand = clipFaultText(item.MinerBrand, 32)
		item.MinerModel = clipFaultText(item.MinerModel, 96)
		item.MinerFirmware = clipFaultText(item.MinerFirmware, 120)
		item.PrimaryCode = clipFaultText(item.PrimaryCode, 96)
		item.PrimaryRuleID = clipFaultText(item.PrimaryRuleID, 120)
		item.PrimaryCategory = clipFaultText(item.PrimaryCategory, 32)
		outcomes = append(outcomes, item)
	}
	return out, outcomes, nil
}

func isSyntheticFaultMiner(ip, model, brand string) bool {
	if parsed := net.ParseIP(strings.TrimSpace(ip)); parsed != nil && parsed.IsLoopback() {
		return true
	}
	text := strings.ToLower(strings.TrimSpace(model) + " " + strings.TrimSpace(brand))
	return strings.Contains(text, "synthetic mock")
}

// Ingest validates and stores one full agent snapshot, merging manual outcome
// records idempotently. now is Unix milliseconds from a server clock.
func (h *FaultHub) Ingest(in fault.AgentSnapshot, now int64) (fault.AgentAck, error) {
	snap, outcomes, err := sanitizeAgentSnapshotForHub(in)
	if err != nil {
		return fault.AgentAck{}, err
	}
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	events, err := sanitizeAgentEventsForHub(in.Events, snap.AgentID, snap.SiteID)
	if err != nil {
		return fault.AgentAck{}, err
	}
	if len(in.Miners) > 0 && len(snap.Miners) == 0 && len(events) == 0 {
		return fault.AgentAck{OK: true, ReceivedAtTs: now, Miners: 0, OutcomesAdded: 0}, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.agents[snap.AgentID]; !exists && len(h.agents) >= MaxFaultHubAgents {
		return fault.AgentAck{}, fmt.Errorf("接入代理数量超过上限 %d", MaxFaultHubAgents)
	}
	prev, hadPrev := h.agents[snap.AgentID]
	h.agents[snap.AgentID] = storedFaultAgent{Snapshot: snap, ReceivedAtTs: now}
	h.lastIngest = now
	added := 0
	if len(h.outcomes) == 0 {
		h.outcomeSeen = make(map[string]bool)
	}
	for _, item := range outcomes {
		key := faultOutcomeKey(item)
		if h.outcomeSeen[key] {
			continue
		}
		h.outcomeSeen[key] = true
		h.outcomes = append(h.outcomes, item)
		added++
	}
	if len(h.outcomes) > MaxFaultHubOutcomes {
		h.outcomes = append([]fault.Outcome(nil), h.outcomes[len(h.outcomes)-MaxFaultHubOutcomes:]...)
		h.rebuildOutcomeSeenLocked()
	}
	if h.legacySnapshotAck {
		// Old server compatibility mode: ignore incremental events/history and
		// return a legacy acknowledgement without accepted event IDs.
		if err := h.persistLocked(); err != nil {
			return fault.AgentAck{OK: false, Error: "保存故障摘要失败"}, fmt.Errorf("保存故障汇聚数据失败: %w", err)
		}
		return fault.AgentAck{OK: true, ReceivedAtTs: now, Miners: len(snap.Miners), OutcomesAdded: added}, nil
	}
	// Incremental client events (bounded batch <= 50) are upserted by their
	// deterministic IDs; they are merged with snapshot-derived episodes.
	acceptedIDs := make([]string, 0, len(events))
	eventsAdded := 0
	for _, ev := range events {
		canonical, changed, isNew := h.upsertEventLocked(ev, now)
		acceptedIDs = append(acceptedIDs, ev.ID)
		if changed {
			cp := canonical
			h.appendEventRecordLocked(cp, now)
		}
		if isNew {
			eventsAdded++
		}
	}
	// Automatic snapshot diff opens/updates/closes server episodes even for
	// legacy clients that do not send the incremental event batch.
	var prevPtr *fault.AgentSnapshot
	if hadPrev {
		p := prev.Snapshot
		prevPtr = &p
	}
	h.diffSnapshotEventsLocked(prevPtr, snap, now)
	if err := h.flushPendingRecordsLocked(now); err != nil {
		h.pendingRecords = nil
		return fault.AgentAck{OK: false, Error: "保存故障历史失败"}, fmt.Errorf("保存故障历史失败: %w", err)
	}
	if err := h.persistLocked(); err != nil {
		return fault.AgentAck{OK: false, Error: "保存故障摘要失败"}, fmt.Errorf("保存故障汇聚数据失败: %w", err)
	}
	return fault.AgentAck{
		OK: true, ReceivedAtTs: now, Miners: len(snap.Miners), OutcomesAdded: added,
		EventsAccepted: len(acceptedIDs), EventsAdded: eventsAdded, AcceptedEventIDs: acceptedIDs,
	}, nil
}

// HandleStream serves one newline-delimited JSON snapshot over a private Mux
// stream, writes a newline-delimited acknowledgement, and closes the stream.
func (h *FaultHub) HandleStream(conn net.Conn) {
	if conn == nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	writeAck := func(ack fault.AgentAck) {
		_ = json.NewEncoder(conn).Encode(ack)
	}
	br := bufio.NewReaderSize(&io.LimitedReader{R: conn, N: MaxFaultSnapshotBytes + 1}, 32*1024)
	line, err := br.ReadBytes('\n')
	if err != nil {
		writeAck(fault.AgentAck{OK: false, Error: "请求未以换行结束或连接中断"})
		return
	}
	if len(line) > MaxFaultSnapshotBytes {
		writeAck(fault.AgentAck{OK: false, Error: "故障摘要超过大小上限"})
		return
	}
	var snap fault.AgentSnapshot
	if err := json.Unmarshal(line, &snap); err != nil {
		writeAck(fault.AgentAck{OK: false, Error: "故障摘要 JSON 无效"})
		return
	}
	ack, err := h.Ingest(snap, time.Now().UnixMilli())
	if err != nil {
		if ack.Error == "" {
			ack.Error = err.Error()
		}
		writeAck(ack)
		return
	}
	writeAck(ack)
}

// Server-side views returned by the authenticated management API.

type FaultHubSummary struct {
	Agents        int `json:"agents"`
	StaleAgents   int `json:"stale_agents"`
	Miners        int `json:"miners"`
	StaleMiners   int `json:"stale_miners"`
	FaultMiners   int `json:"fault_miners"`
	HealthyMiners int `json:"healthy_miners"`
	ErrorMiners   int `json:"error_miners"`
	WarnMiners    int `json:"warn_miners"`
	InfoMiners    int `json:"info_miners"`
	Findings      int `json:"findings"`
	Outcomes      int `json:"outcomes"`
}

type FaultHubAgentView struct {
	AgentID      string `json:"agent_id"`
	SiteID       string `json:"site_id,omitempty"`
	AgentVersion string `json:"agent_version,omitempty"`
	ReceivedAtTs int64  `json:"received_at_ts"`
	Stale        bool   `json:"stale"`
	Miners       int    `json:"miners"`
	FaultMiners  int    `json:"fault_miners"`
}

type FaultHubMinerView struct {
	AgentID        string       `json:"agent_id"`
	SiteID         string       `json:"site_id,omitempty"`
	IP             string       `json:"ip"`
	MAC            string       `json:"mac,omitempty"`
	Brand          string       `json:"brand,omitempty"`
	Model          string       `json:"model,omitempty"`
	Firmware       string       `json:"firmware,omitempty"`
	Status         string       `json:"status,omitempty"`
	LastSuccessTs  int64        `json:"last_success_ts,omitempty"`
	UpdatedAtTs    int64        `json:"updated_at_ts,omitempty"`
	ReceivedAtTs   int64        `json:"received_at_ts"`
	ObservedAtTs   int64        `json:"observed_at_ts,omitempty"`
	AnalyzedAtTs   int64        `json:"analyzed_at_ts,omitempty"`
	Stale          bool         `json:"stale"`
	FindingCount   int          `json:"finding_count"`
	Primary        *fault.Brief `json:"primary_fault,omitempty"`
	Note           string       `json:"note,omitempty"`
	CatalogVersion string       `json:"catalog_version"`
}

type FaultHubDetail struct {
	Miner  FaultHubMinerView `json:"miner"`
	Report fault.Report      `json:"report"`
}

type FaultHubOverview struct {
	SchemaVersion string              `json:"schema_version"`
	GeneratedAtTs int64               `json:"generated_at_ts"`
	LastIngestTs  int64               `json:"last_ingest_ts,omitempty"`
	StaleAfterSec int                 `json:"stale_after_sec"`
	Summary       FaultHubSummary     `json:"summary"`
	Agents        []FaultHubAgentView `json:"agents"`
	Miners        []FaultHubMinerView `json:"miners"`
	Outcomes      []fault.Outcome     `json:"outcomes"`
}

func faultMinerView(rec storedFaultAgent, m fault.AgentMiner, now int64) (FaultHubMinerView, bool) {
	rep := m.Report
	ageMs := now - rec.ReceivedAtTs
	ageStale := rec.ReceivedAtTs <= 0 || ageMs > FaultAgentStaleAfterMs
	stale := rep.Stale || ageStale
	v := FaultHubMinerView{
		AgentID: rec.Snapshot.AgentID, SiteID: rec.Snapshot.SiteID, IP: m.IP, MAC: m.MAC, Brand: m.Brand, Model: m.Model,
		Firmware: m.Firmware, Status: m.Status, LastSuccessTs: m.LastSuccessTs, UpdatedAtTs: m.UpdatedAtTs,
		ReceivedAtTs: rec.ReceivedAtTs, ObservedAtTs: rep.ObservedAtTs, AnalyzedAtTs: rep.AnalyzedAtTs, Stale: stale,
		FindingCount: len(rep.Findings), Primary: rep.Primary, Note: rep.Note, CatalogVersion: rep.CatalogVersion,
	}
	if v.Primary != nil && stale {
		b := *v.Primary
		b.Stale = true
		v.Primary = &b
	}
	return v, stale
}

// Overview returns the central miner table and summary. now is Unix ms.
func (h *FaultHub) Overview(now int64) FaultHubOverview {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := FaultHubOverview{
		SchemaVersion: "aerotunnel-server-fault-overview-v1", GeneratedAtTs: now, LastIngestTs: h.lastIngest,
		StaleAfterSec: FaultAgentStaleAfterMs / 1000, Agents: make([]FaultHubAgentView, 0, len(h.agents)),
		Miners: make([]FaultHubMinerView, 0), Outcomes: make([]fault.Outcome, 0),
	}
	ids := make([]string, 0, len(h.agents))
	for id := range h.agents {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec := h.agents[id]
		av := FaultHubAgentView{AgentID: id, SiteID: rec.Snapshot.SiteID, AgentVersion: rec.Snapshot.AgentVersion, ReceivedAtTs: rec.ReceivedAtTs, Stale: rec.ReceivedAtTs <= 0 || now-rec.ReceivedAtTs > FaultAgentStaleAfterMs}
		for _, m := range rec.Snapshot.Miners {
			mv, stale := faultMinerView(rec, m, now)
			out.Miners = append(out.Miners, mv)
			av.Miners++
			if len(m.Report.Findings) > 0 {
				av.FaultMiners++
			}
			out.Summary.Miners++
			if stale {
				out.Summary.StaleMiners++
				continue
			}
			if len(m.Report.Findings) == 0 {
				out.Summary.HealthyMiners++
				continue
			}
			out.Summary.FaultMiners++
			out.Summary.Findings += len(m.Report.Findings)
			sev := ""
			if m.Report.Primary != nil {
				sev = m.Report.Primary.Severity
			}
			switch sev {
			case fault.SeverityError:
				out.Summary.ErrorMiners++
			case fault.SeverityWarn:
				out.Summary.WarnMiners++
			default:
				out.Summary.InfoMiners++
			}
		}
		if av.Stale {
			out.Summary.StaleAgents++
		}
		out.Agents = append(out.Agents, av)
	}
	out.Summary.Agents = len(out.Agents)
	out.Summary.Outcomes = len(h.outcomes)
	if len(h.outcomes) > 100 {
		out.Outcomes = append(out.Outcomes, h.outcomes[len(h.outcomes)-100:]...)
	} else {
		out.Outcomes = append(out.Outcomes, h.outcomes...)
	}
	sort.SliceStable(out.Outcomes, func(i, j int) bool { return out.Outcomes[i].RecordedAtTs > out.Outcomes[j].RecordedAtTs })
	sort.SliceStable(out.Miners, func(i, j int) bool {
		a, b := out.Miners[i], out.Miners[j]
		// Non-stale problem miners first, then by severity/error/warn/info,
		// then site/agent/IP for deterministic management views.
		rank := func(v FaultHubMinerView) int {
			if v.Stale {
				return 4
			}
			if v.FindingCount == 0 {
				return 3
			}
			if v.Primary == nil {
				return 2
			}
			switch v.Primary.Severity {
			case fault.SeverityError:
				return 0
			case fault.SeverityWarn:
				return 1
			default:
				return 2
			}
		}
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		if a.SiteID != b.SiteID {
			return a.SiteID < b.SiteID
		}
		if a.AgentID != b.AgentID {
			return a.AgentID < b.AgentID
		}
		return a.IP < b.IP
	})
	return out
}

// Detail returns one miner's complete sanitized report.
func (h *FaultHub) Detail(agentID, ip string, now int64) (FaultHubDetail, bool) {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	rec, ok := h.agents[strings.TrimSpace(agentID)]
	if !ok {
		return FaultHubDetail{}, false
	}
	ip = strings.TrimSpace(ip)
	for _, m := range rec.Snapshot.Miners {
		if m.IP == ip {
			view, _ := faultMinerView(rec, m, now)
			return FaultHubDetail{Miner: view, Report: m.Report}, true
		}
	}
	return FaultHubDetail{}, false
}

// FaultAlertCandidate is one active, non-stale, warning/error primary finding
// eligible for optional operator Webhook notification. It is derived only from
// the sanitized snapshot and contains no credentials, wallet names or pool URLs.
type FaultAlertCandidate struct {
	Key          string `json:"key"`
	AgentID      string `json:"agent_id"`
	SiteID       string `json:"site_id,omitempty"`
	IP           string `json:"ip"`
	Brand        string `json:"brand,omitempty"`
	Model        string `json:"model,omitempty"`
	Code         string `json:"code"`
	RuleID       string `json:"rule_id,omitempty"`
	Category     string `json:"category"`
	Severity     string `json:"severity"`
	Confidence   string `json:"confidence,omitempty"`
	Title        string `json:"title"`
	RawCode      string `json:"raw_code,omitempty"`
	FindingCount int    `json:"finding_count"`
	ObservedAtTs int64  `json:"observed_at_ts,omitempty"`
}

// ActiveFaultAlerts returns warn/error primary fault candidates ordered by key.
// Info hints (such as pending pool configuration) and stale data are excluded.
func (h *FaultHub) ActiveFaultAlerts(now int64) []FaultAlertCandidate {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]FaultAlertCandidate, 0)
	for _, rec := range h.agents {
		if rec.ReceivedAtTs <= 0 || now-rec.ReceivedAtTs > FaultAgentStaleAfterMs {
			continue
		}
		for _, m := range rec.Snapshot.Miners {
			rep := m.Report
			if rep.Stale || len(rep.Findings) == 0 {
				continue
			}
			primary := rep.Primary
			if primary == nil {
				f := rep.Findings[0]
				primary = &fault.Brief{Code: f.Code, RuleID: f.RuleID, Category: f.Category, Severity: f.Severity, Title: f.Title, Confidence: f.Confidence}
			}
			if primary.Severity != fault.SeverityError && primary.Severity != fault.SeverityWarn {
				continue
			}
			rawCode := ""
			for _, f := range rep.Findings {
				if f.Code == primary.Code && f.RawCode != "" {
					rawCode = f.RawCode
					break
				}
			}
			key := rec.Snapshot.AgentID + "|" + m.IP + "|" + primary.RuleID + "|" + primary.Code
			out = append(out, FaultAlertCandidate{
				Key: key, AgentID: rec.Snapshot.AgentID, SiteID: rec.Snapshot.SiteID, IP: m.IP, Brand: m.Brand, Model: m.Model,
				Code: primary.Code, RuleID: primary.RuleID, Category: primary.Category, Severity: primary.Severity,
				Confidence: primary.Confidence, Title: primary.Title, RawCode: rawCode, FindingCount: len(rep.Findings), ObservedAtTs: rep.ObservedAtTs,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
