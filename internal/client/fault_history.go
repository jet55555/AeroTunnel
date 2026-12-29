package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/fault"
)

const (
	clientFaultHistorySchema       = "aerotunnel-client-fault-history-v1"
	defaultClientFaultHistoryDays  = 14
	minClientFaultHistoryDays      = 7
	maxClientFaultHistoryDays      = 30
	defaultClientFaultHistoryMax   = 5000
	clientFaultHistoryCompactAfter = 2 // compact when lines > maxEvents * 2
	clientFaultEventMaxClues       = 16
	clientFaultEventMaxFacts       = 12
)

type clientFaultHistoryRecord struct {
	SchemaVersion string      `json:"schema_version"`
	UpdatedAtTs   int64       `json:"updated_at_ts"`
	Event         fault.Event `json:"event"`
	Synced        bool        `json:"synced,omitempty"`
}

// FaultHistoryBuffer is the client-local recent fault buffer and bounded
// offline queue persisted as NDJSON (data/fault-history.ndjson). It keeps
// deterministic event IDs idempotent across restarts and only stores
// sanitized structured summaries.
type FaultHistoryBuffer struct {
	mu            sync.Mutex
	path          string
	retentionDays int
	maxEvents     int
	events        []fault.Event
	idx           map[string]int
	synced        map[string]bool
	lines         int
}

func NewFaultHistoryBuffer() *FaultHistoryBuffer {
	return &FaultHistoryBuffer{
		retentionDays: defaultClientFaultHistoryDays,
		maxEvents:     defaultClientFaultHistoryMax,
		idx:           make(map[string]int),
		synced:        make(map[string]bool),
	}
}

func (b *FaultHistoryBuffer) SetPolicy(retentionDays, maxEvents int) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if retentionDays > 0 {
		if retentionDays < minClientFaultHistoryDays {
			retentionDays = minClientFaultHistoryDays
		}
		if retentionDays > maxClientFaultHistoryDays {
			retentionDays = maxClientFaultHistoryDays
		}
		b.retentionDays = retentionDays
	}
	if maxEvents > 0 {
		if maxEvents < 50 {
			maxEvents = 50
		}
		b.maxEvents = maxEvents
	}
}

// Open loads an existing NDJSON buffer (if present) and enables append-only
// persistence. Truncated trailing lines are ignored.
func (b *FaultHistoryBuffer) Open(path string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.path = strings.TrimSpace(path)
	b.events = nil
	b.idx = make(map[string]int)
	b.synced = make(map[string]bool)
	b.lines = 0
	if b.retentionDays <= 0 {
		b.retentionDays = defaultClientFaultHistoryDays
	}
	if b.maxEvents <= 0 {
		b.maxEvents = defaultClientFaultHistoryMax
	}
	if b.path == "" {
		return nil
	}
	data, err := os.ReadFile(b.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取本地故障历史缓冲失败: %w", err)
	}
	_ = os.Chmod(b.path, 0o600)
	lines := bytes.Split(data, []byte("\n"))
	hasTrailing := len(data) > 0 && data[len(data)-1] == '\n'
	for i, raw := range lines {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		isLast := i == len(lines)-1
		if isLast && !hasTrailing {
			break // crash-truncated tail line
		}
		var rec clientFaultHistoryRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			if isLast {
				break
			}
			continue
		}
		if rec.SchemaVersion != clientFaultHistorySchema {
			continue
		}
		ev := fault.NormalizeEvent(rec.Event)
		if ev.ID == "" || ev.OpenedAtTs <= 0 {
			continue
		}
		b.lines++
		if idx, ok := b.idx[ev.ID]; ok {
			b.events[idx] = ev
			b.synced[ev.ID] = rec.Synced
		} else {
			b.idx[ev.ID] = len(b.events)
			b.events = append(b.events, ev)
			b.synced[ev.ID] = rec.Synced
		}
	}
	trimmed := b.trimLocked(time.Now().UnixMilli())
	if trimmed {
		_ = b.compactLocked()
	}
	return nil
}

// Path returns the configured persistence path (empty for memory-only).
func (b *FaultHistoryBuffer) Path() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.path
}

func (b *FaultHistoryBuffer) trimLocked(now int64) bool {
	cutoff := now - int64(b.retentionDays)*24*60*60*1000
	kept := make([]fault.Event, 0, len(b.events))
	keptSynced := make(map[string]bool, len(b.events))
	dropped := false
	for _, ev := range b.events {
		ts := ev.OpenedAtTs
		if ev.RecoveredAtTs > ts {
			ts = ev.RecoveredAtTs
		}
		if ts < cutoff {
			dropped = true
			continue
		}
		kept = append(kept, ev)
		keptSynced[ev.ID] = b.synced[ev.ID]
	}
	if len(kept) > b.maxEvents {
		// Drop oldest events beyond the limit (synced entries first if tied).
		sort.SliceStable(kept, func(i, j int) bool { return kept[i].OpenedAtTs < kept[j].OpenedAtTs })
		kept = kept[len(kept)-b.maxEvents:]
		dropped = true
	}
	if !dropped {
		return false
	}
	b.events = kept
	b.idx = make(map[string]int, len(kept))
	b.synced = make(map[string]bool, len(kept))
	for i, ev := range kept {
		b.idx[ev.ID] = i
		b.synced[ev.ID] = keptSynced[ev.ID]
	}
	return true
}

func encodeClientFaultHistoryRecord(ev fault.Event, synced bool, now int64) ([]byte, error) {
	raw, err := json.Marshal(clientFaultHistoryRecord{
		SchemaVersion: clientFaultHistorySchema, UpdatedAtTs: now, Event: ev, Synced: synced,
	})
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func (b *FaultHistoryBuffer) appendRecordLocked(ev fault.Event, synced bool, now int64) error {
	if b.path == "" {
		return nil
	}
	line, err := encodeClientFaultHistoryRecord(ev, synced, now)
	if err != nil {
		return err
	}
	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建本地故障缓冲目录失败: %w", err)
	}
	f, err := os.OpenFile(b.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("写入本地故障历史缓冲失败: %w", err)
	}
	_ = f.Chmod(0o600)
	_, werr := f.Write(line)
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("写入本地故障历史缓冲失败: %w", werr)
	}
	if cerr != nil {
		return fmt.Errorf("关闭本地故障历史缓冲失败: %w", cerr)
	}
	b.lines++
	return nil
}

func (b *FaultHistoryBuffer) compactLocked() error {
	if b.path == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	events := append([]fault.Event(nil), b.events...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].OpenedAtTs < events[j].OpenedAtTs })
	var buf bytes.Buffer
	for _, ev := range events {
		line, err := encodeClientFaultHistoryRecord(ev, b.synced[ev.ID], now)
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建本地故障缓冲目录失败: %w", err)
	}
	tmp := b.path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("压缩本地故障历史缓冲失败: %w", err)
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, b.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换本地故障历史缓冲失败: %w", err)
	}
	b.lines = len(events)
	return nil
}

func (b *FaultHistoryBuffer) maybeCompactLocked() error {
	if len(b.events) > b.maxEvents || b.lines > b.maxEvents*clientFaultHistoryCompactAfter {
		return b.compactLocked()
	}
	return nil
}

func clientEventChanged(a, b fault.Event) bool {
	// Ignore high-frequency observational fields so steady-state polling does
	// not mark already-synced events as changed.
	strip := func(e fault.Event) fault.Event {
		e.LastSeenAtTs = 0
		e.ObservedAtTs = 0
		return e
	}
	return !reflect.DeepEqual(strip(a), strip(b))
}

func mergeClientEvents(cur, inc fault.Event, now int64) fault.Event {
	merged := cur
	if inc.OpenedAtTs > 0 && (merged.OpenedAtTs <= 0 || inc.OpenedAtTs < merged.OpenedAtTs) {
		merged.OpenedAtTs = inc.OpenedAtTs
	}
	if inc.LastSeenAtTs > merged.LastSeenAtTs {
		merged.LastSeenAtTs = inc.LastSeenAtTs
	}
	if inc.ObservedAtTs > merged.ObservedAtTs {
		merged.ObservedAtTs = inc.ObservedAtTs
	}
	setStr := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	setStr(&merged.MinerMAC, inc.MinerMAC)
	setStr(&merged.Brand, inc.Brand)
	setStr(&merged.Model, inc.Model)
	setStr(&merged.Firmware, inc.Firmware)
	setStr(&merged.FaultKey, inc.FaultKey)
	setStr(&merged.Code, inc.Code)
	setStr(&merged.RuleID, inc.RuleID)
	setStr(&merged.Category, inc.Category)
	setStr(&merged.Severity, inc.Severity)
	setStr(&merged.Confidence, inc.Confidence)
	setStr(&merged.Title, inc.Title)
	setStr(&merged.Summary, inc.Summary)
	setStr(&merged.RawCode, inc.RawCode)
	if inc.FindingCount > merged.FindingCount {
		merged.FindingCount = inc.FindingCount
	}
	if len(inc.Clues) > 0 {
		merged.Clues = append([]fault.EvidenceItem(nil), inc.Clues...)
	}
	if len(inc.Facts) > 0 {
		merged.Facts = append([]fault.Fact(nil), inc.Facts...)
	}
	if inc.Status == fault.EventStatusRecovered || inc.RecoveredAtTs > 0 {
		rec := inc.RecoveredAtTs
		if rec <= 0 {
			rec = now
		}
		if rec > merged.RecoveredAtTs {
			merged.RecoveredAtTs = rec
		}
		merged.Status = fault.EventStatusRecovered
	}
	if merged.Status == fault.EventStatusRecovered {
		if merged.RecoveredAtTs < merged.OpenedAtTs {
			merged.RecoveredAtTs = merged.OpenedAtTs
		}
		merged.DurationMs = merged.RecoveredAtTs - merged.OpenedAtTs
	}
	if merged.LastSeenAtTs < merged.OpenedAtTs {
		merged.LastSeenAtTs = merged.OpenedAtTs
	}
	merged.SchemaVersion = fault.EventSchemaVersion
	return merged
}

// Upsert inserts or merges one event. synced marks whether the server has
// already acknowledged a brand-new event. Existing events keep their synced
// state unless meaningful content changed, in which case they are queued for
// resend (synced=false).
func (b *FaultHistoryBuffer) Upsert(ev fault.Event, synced bool, now int64) error {
	if b == nil {
		return nil
	}
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	ev = fault.NormalizeEvent(ev)
	if ev.SchemaVersion != fault.EventSchemaVersion {
		ev.SchemaVersion = fault.EventSchemaVersion
	}
	if ev.ID == "" {
		ev.ID = fault.EventID(ev.AgentID, ev.MinerIP, ev.FaultKey, ev.OpenedAtTs)
	}
	if ev.OpenedAtTs <= 0 {
		ev.OpenedAtTs = now
	}
	if ev.LastSeenAtTs < ev.OpenedAtTs {
		ev.LastSeenAtTs = ev.OpenedAtTs
	}
	if idx, ok := b.idx[ev.ID]; ok {
		cur := b.events[idx]
		merged := mergeClientEvents(cur, ev, now)
		merged.ID = cur.ID
		if !clientEventChanged(cur, merged) {
			// Keep newer observation timestamps in memory without rewriting
			// the file or flipping the synced flag.
			b.events[idx] = merged
			return nil
		}
		b.events[idx] = merged
		b.synced[merged.ID] = b.synced[merged.ID] && synced
		if err := b.appendRecordLocked(merged, b.synced[merged.ID], now); err != nil {
			return err
		}
		if b.trimLocked(now) {
			return b.compactLocked()
		}
		return b.maybeCompactLocked()
	}
	b.idx[ev.ID] = len(b.events)
	b.events = append(b.events, ev)
	b.synced[ev.ID] = synced
	if err := b.appendRecordLocked(ev, synced, now); err != nil {
		return err
	}
	if b.trimLocked(now) {
		return b.compactLocked()
	}
	return b.maybeCompactLocked()
}

// PendingBatch returns up to limit unsynced events in deterministic order
// (oldest opened first, then ID). limit is clamped to 1..fault.MaxSnapshotEvents.
func (b *FaultHistoryBuffer) PendingBatch(limit int) []fault.Event {
	if b == nil {
		return nil
	}
	if limit <= 0 {
		limit = fault.MaxSnapshotEvents
	}
	if limit > fault.MaxSnapshotEvents {
		limit = fault.MaxSnapshotEvents
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]fault.Event, 0, limit)
	for _, ev := range b.events {
		if b.synced[ev.ID] {
			continue
		}
		out = append(out, cloneFaultEvent(ev))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].OpenedAtTs != out[j].OpenedAtTs {
			return out[i].OpenedAtTs < out[j].OpenedAtTs
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func cloneFaultEvent(ev fault.Event) fault.Event {
	ev.Clues = append([]fault.EvidenceItem(nil), ev.Clues...)
	ev.Facts = append([]fault.Fact(nil), ev.Facts...)
	return ev
}

// MarkSynced acknowledges server-accepted event IDs, clears them from the
// offline queue (keeps them in the local recent buffer) and prunes by policy.
func (b *FaultHistoryBuffer) MarkSynced(ids []string, now int64) error {
	if b == nil || len(ids) == 0 {
		return nil
	}
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := false
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		idx, ok := b.idx[id]
		if !ok || b.synced[id] {
			continue
		}
		b.synced[id] = true
		changed = true
		if err := b.appendRecordLocked(b.events[idx], true, now); err != nil {
			return err
		}
	}
	if !changed {
		return nil
	}
	if b.trimLocked(now) {
		return b.compactLocked()
	}
	return b.maybeCompactLocked()
}

func (b *FaultHistoryBuffer) PendingCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, ev := range b.events {
		if !b.synced[ev.ID] {
			n++
		}
	}
	return n
}

func (b *FaultHistoryBuffer) Len() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.events)
}

// Events returns a copy of all buffered events ordered by opened time.
func (b *FaultHistoryBuffer) Events() []fault.Event {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]fault.Event, 0, len(b.events))
	for _, ev := range b.events {
		out = append(out, cloneFaultEvent(ev))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OpenedAtTs < out[j].OpenedAtTs })
	return out
}

// OpenEvents returns all currently open episodes (used to detect recovery).
func (b *FaultHistoryBuffer) OpenEvents() []fault.Event {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []fault.Event
	for _, ev := range b.events {
		if ev.Status == fault.EventStatusOpen {
			out = append(out, cloneFaultEvent(ev))
		}
	}
	return out
}

// Policy returns the configured retention days and max-event bound.
func (b *FaultHistoryBuffer) Policy() (int, int) {
	if b == nil {
		return defaultClientFaultHistoryDays, defaultClientFaultHistoryMax
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.retentionDays, b.maxEvents
}

// FaultHistoryEntry is one read-only view of a local buffered event with its
// offline-queue acknowledgement flag.
type FaultHistoryEntry struct {
	fault.Event
	Synced bool `json:"synced"`
}

// Entries returns buffered events newest-first for the local read-only status
// panel, optionally filtered by pending state, miner IP and lifecycle status.
func (b *FaultHistoryBuffer) Entries(limit int, onlyPending bool, ip, status string) []FaultHistoryEntry {
	if b == nil {
		return nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	ip = strings.TrimSpace(ip)
	status = strings.ToLower(strings.TrimSpace(status))
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]FaultHistoryEntry, 0, limit)
	// Newest opened first deterministically.
	order := make([]int, 0, len(b.events))
	for i := range b.events {
		order = append(order, i)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, c := b.events[order[i]], b.events[order[j]]
		if a.OpenedAtTs != c.OpenedAtTs {
			return a.OpenedAtTs > c.OpenedAtTs
		}
		return a.ID < c.ID
	})
	for _, idx := range order {
		ev := b.events[idx]
		if onlyPending && b.synced[ev.ID] {
			continue
		}
		if ip != "" && ev.MinerIP != ip {
			continue
		}
		if status != "" && status != "all" && ev.Status != status {
			continue
		}
		out = append(out, FaultHistoryEntry{Event: cloneFaultEvent(ev), Synced: b.synced[ev.ID]})
		if len(out) >= limit {
			break
		}
	}
	return out
}

// OpenCount returns the number of open episodes in the local buffer.
func (b *FaultHistoryBuffer) OpenCount() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, ev := range b.events {
		if ev.Status == fault.EventStatusOpen {
			n++
		}
	}
	return n
}

// ActiveOpenEvent finds the open episode for an (agent, miner, fault key).
func (b *FaultHistoryBuffer) ActiveOpenEvent(agentID, minerIP, faultKey string) (fault.Event, bool) {
	if b == nil {
		return fault.Event{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.events) - 1; i >= 0; i-- {
		ev := b.events[i]
		if ev.Status == fault.EventStatusOpen && ev.AgentID == agentID && ev.MinerIP == minerIP && ev.FaultKey == faultKey {
			return cloneFaultEvent(ev), true
		}
	}
	return fault.Event{}, false
}

func clientEventFromFinding(agentID, siteID string, m fault.AgentMiner, f fault.Finding, rep fault.Report, openedAt int64) fault.Event {
	key := fault.FaultKey(f.RuleID, f.Code)
	title := f.Title
	if title == "" {
		title = f.Code
	}
	cat := f.Category
	if cat == "" {
		cat = fault.CategoryUnknown
	}
	sev := f.Severity
	if sev == "" {
		sev = fault.SeverityWarn
	}
	clues := make([]fault.EvidenceItem, 0, len(f.Evidence))
	for i, e := range f.Evidence {
		if i >= clientFaultEventMaxClues {
			break
		}
		clues = append(clues, e)
	}
	facts := make([]fault.Fact, 0, len(rep.Facts))
	for i, fact := range rep.Facts {
		if i >= clientFaultEventMaxFacts {
			break
		}
		facts = append(facts, fact)
	}
	obs := f.ObservedAtTs
	if obs <= 0 {
		obs = rep.ObservedAtTs
	}
	if obs <= 0 {
		obs = openedAt
	}
	return fault.Event{
		SchemaVersion: fault.EventSchemaVersion, ID: fault.EventID(agentID, m.IP, key, openedAt),
		SiteID: siteID, AgentID: agentID, MinerIP: m.IP, MinerMAC: m.MAC, Brand: m.Brand, Model: m.Model, Firmware: m.Firmware,
		FaultKey: key, Code: f.Code, RuleID: f.RuleID, Category: cat, Severity: sev, Confidence: f.Confidence,
		Title: title, Summary: f.Summary, RawCode: f.RawCode, Clues: clues, Facts: facts,
		FindingCount: len(rep.Findings), ObservedAtTs: obs,
		OpenedAtTs: openedAt, LastSeenAtTs: openedAt, Status: fault.EventStatusOpen, Origin: "client",
	}
}
