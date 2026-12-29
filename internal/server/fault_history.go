package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"aerotunnel/internal/fault"
)

const (
	faultHistorySchema           = "aerotunnel-server-fault-history-v1"
	defaultFaultHistoryDays      = 90
	defaultFaultHistoryMax       = 50000
	faultHistoryEventMaxClues    = 16
	faultHistoryEventMaxFacts    = 12
	faultHistoryLastSeenPersist  = 10 * 60 * 1000
	faultManualMaxComponentRunes = 120
	faultManualMaxNoteRunes      = 600
	faultManualMaxOperatorRunes  = 60
)

type faultHistoryRecord struct {
	SchemaVersion string              `json:"schema_version"`
	Kind          string              `json:"kind"` // event | manual | manual_edit
	UpdatedAtTs   int64               `json:"updated_at_ts"`
	Event         *fault.Event        `json:"event,omitempty"`
	Manual        *fault.ManualRecord `json:"manual,omitempty"`
	ManualEdit    *fault.ManualEdit   `json:"manual_edit,omitempty"`
}

func (h *FaultHub) historyPathLocked() string {
	if h.historyPath != "" {
		return h.historyPath
	}
	if h.storePath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(h.storePath), "fault-history.ndjson")
}

// SetHistoryPath overrides the NDJSON history file location (mainly tests).
// When unset, fault-history.ndjson lives next to fault-hub.json.
func (h *FaultHub) SetHistoryPath(path string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.historyPath = strings.TrimSpace(path)
	h.resetHistoryLocked()
	return h.loadHistoryLocked()
}

// SetHistoryPolicy configures retention days and max records for rotation.
// Non-positive values keep the current/default policy.
func (h *FaultHub) SetHistoryPolicy(retentionDays, maxRecords int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if retentionDays > 0 {
		h.historyRetentionDays = retentionDays
	}
	if maxRecords > 0 {
		h.maxHistoryRecords = maxRecords
	}
}

func (h *FaultHub) resetHistoryLocked() {
	h.history = nil
	h.historyIdx = make(map[string]int)
	h.keyIdx = make(map[string][]int)
	h.manual = nil
	h.manualIdx = make(map[string]int)
	h.manualEdits = nil
	h.historyLines = 0
}

func (h *FaultHub) rebuildHistoryIndexesLocked() {
	h.historyIdx = make(map[string]int, len(h.history))
	h.keyIdx = make(map[string][]int)
	for i, ev := range h.history {
		if ev.ID == "" {
			continue
		}
		h.historyIdx[ev.ID] = i
		k := faultEventKeyIndex(ev)
		h.keyIdx[k] = append(h.keyIdx[k], i)
	}
	h.manualIdx = make(map[string]int, len(h.manual))
	for i, m := range h.manual {
		if m.ID == "" {
			continue
		}
		h.manualIdx[m.ID] = i
	}
}

func faultEventKeyIndex(ev fault.Event) string {
	return strings.Join([]string{ev.AgentID, ev.MinerIP, ev.FaultKey}, "|")
}

func (h *FaultHub) loadHistoryLocked() error {
	path := h.historyPathLocked()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取故障历史失败: %w", err)
	}
	_ = os.Chmod(path, 0o600)
	// Split lines manually so a crash-truncated tail (no trailing newline or
	// partial JSON) is dropped without discarding earlier history.
	rawLines := bytes.Split(data, []byte("\n"))
	hasTrailingNewline := len(data) > 0 && data[len(data)-1] == '\n'
	for i, raw := range rawLines {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		isLast := i == len(rawLines)-1
		if isLast && !hasTrailingNewline {
			// Truncated tail line: stop recovery here.
			break
		}
		var rec faultHistoryRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			if isLast {
				break
			}
			continue
		}
		if rec.SchemaVersion != faultHistorySchema {
			continue
		}
		h.historyLines++
		switch rec.Kind {
		case "event":
			if rec.Event == nil {
				continue
			}
			ev := sanitizeStoredEvent(*rec.Event)
			if ev.ID == "" || ev.OpenedAtTs <= 0 {
				continue
			}
			h.replayEventLocked(ev)
		case "manual":
			if rec.Manual == nil {
				continue
			}
			m := sanitizeStoredManual(*rec.Manual)
			if m.ID == "" || m.MinerIP == "" {
				continue
			}
			if idx, ok := h.manualIdx[m.ID]; ok {
				h.manual[idx] = m
			} else {
				h.manualIdx[m.ID] = len(h.manual)
				h.manual = append(h.manual, m)
			}
		case "manual_edit":
			if rec.ManualEdit != nil && strings.TrimSpace(rec.ManualEdit.ManualID) != "" {
				h.manualEdits = append(h.manualEdits, sanitizeStoredManualEdit(*rec.ManualEdit))
			}
		}
	}
	h.rebuildHistoryIndexesLocked()
	if h.historyRetentionDays <= 0 {
		h.historyRetentionDays = defaultFaultHistoryDays
	}
	if h.maxHistoryRecords <= 0 {
		h.maxHistoryRecords = defaultFaultHistoryMax
	}
	// Trim in memory; rewrite only when a record is actually dropped.
	beforeEvents, beforeManual := len(h.history), len(h.manual)
	h.trimHistoryLocked(time.Now().UnixMilli())
	if len(h.history) != beforeEvents || len(h.manual) != beforeManual {
		_ = h.compactHistoryLocked()
	}
	return nil
}

func (h *FaultHub) replayEventLocked(ev fault.Event) {
	if idx, ok := h.historyIdx[ev.ID]; ok {
		h.history[idx] = ev
		return
	}
	h.historyIdx[ev.ID] = len(h.history)
	h.history = append(h.history, ev)
}

func sanitizeStoredEvent(ev fault.Event) fault.Event {
	ev.SchemaVersion = fault.EventSchemaVersion
	ev.ID = clipFaultText(ev.ID, 64)
	ev.SiteID = clipFaultText(ev.SiteID, 64)
	ev.AgentID = clipFaultText(ev.AgentID, 64)
	ev.MinerIP = clipFaultText(ev.MinerIP, 64)
	ev.MinerMAC = clipFaultText(ev.MinerMAC, 32)
	ev.Brand = clipFaultText(ev.Brand, 32)
	ev.Model = clipFaultText(ev.Model, 96)
	ev.Firmware = clipFaultText(ev.Firmware, 120)
	ev.FaultKey = clipFaultText(ev.FaultKey, 200)
	ev.Code = clipFaultText(ev.Code, 96)
	ev.RuleID = clipFaultText(ev.RuleID, 120)
	ev.Category = clipFaultText(ev.Category, 32)
	ev.Severity = clipFaultText(ev.Severity, 16)
	ev.Confidence = clipFaultText(ev.Confidence, 16)
	ev.Title = clipFaultText(ev.Title, maxStoredFaultTextRunes)
	ev.Summary = clipFaultText(ev.Summary, 1200)
	ev.RawCode = clipFaultText(ev.RawCode, 160)
	ev.Status = clipFaultText(ev.Status, 16)
	ev.Origin = clipFaultText(ev.Origin, 16)
	ev.Clues = sanitizeEvidence(ev.Clues, faultHistoryEventMaxClues)
	ev.Facts = sanitizeFaultFacts(ev.Facts, faultHistoryEventMaxFacts)
	if ev.FaultKey == "" {
		ev.FaultKey = fault.FaultKey(ev.RuleID, ev.Code)
	}
	return fault.NormalizeEvent(ev)
}

func sanitizeEvidence(in []fault.EvidenceItem, max int) []fault.EvidenceItem {
	var out []fault.EvidenceItem
	for i, ev := range in {
		if i >= max {
			break
		}
		field := clipFaultText(ev.Field, 96)
		value := clipFaultText(ev.Value, 240)
		source := clipFaultText(ev.Source, 160)
		if field == "" && value == "" {
			continue
		}
		out = append(out, fault.EvidenceItem{Field: field, Value: value, Source: source})
	}
	return out
}

func sanitizeFaultFacts(in []fault.Fact, max int) []fault.Fact {
	var out []fault.Fact
	for i, fact := range in {
		if i >= max {
			break
		}
		label := clipFaultText(fact.Label, 80)
		value := clipFaultText(fact.Value, maxStoredFaultTextRunes)
		if label == "" && value == "" {
			continue
		}
		out = append(out, fault.Fact{Label: label, Value: value})
	}
	return out
}

// clipFaultNote sanitizes operator notes while preserving intentional line
// breaks (other control characters become spaces) and clipping rune length.
func clipFaultNote(s string, maxRunes int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if maxRunes > 0 && len([]rune(s)) > maxRunes {
		s = string([]rune(s)[:maxRunes])
	}
	return s
}

func sanitizeStoredManual(m fault.ManualRecord) fault.ManualRecord {
	m.SchemaVersion = fault.ManualSchemaVersion
	m.ID = clipFaultText(m.ID, 64)
	m.SiteID = clipFaultText(m.SiteID, 64)
	m.AgentID = clipFaultText(m.AgentID, 64)
	m.MinerIP = strings.TrimSpace(m.MinerIP)
	m.MinerMAC = clipFaultText(m.MinerMAC, 32)
	m.Brand = clipFaultText(m.Brand, 32)
	m.Model = clipFaultText(m.Model, 96)
	m.EventID = clipFaultText(m.EventID, 64)
	m.Mode = strings.ToLower(clipFaultText(m.Mode, 16))
	m.ActualCategory = strings.ToLower(clipFaultText(m.ActualCategory, 32))
	m.Component = clipFaultText(m.Component, faultManualMaxComponentRunes)
	m.SymptomNote = clipFaultNote(m.SymptomNote, faultManualMaxNoteRunes)
	m.Disposition = strings.ToLower(clipFaultText(m.Disposition, 24))
	m.Operator = clipFaultText(m.Operator, faultManualMaxOperatorRunes)
	m.Source = clipFaultText(m.Source, 16)
	m.UpdatedBy = clipFaultText(m.UpdatedBy, faultManualMaxOperatorRunes)
	if m.Revision < 0 {
		m.Revision = 0
	}
	return m
}

func sanitizeStoredManualEdit(e fault.ManualEdit) fault.ManualEdit {
	e.SchemaVersion = fault.ManualEditSchemaVersion
	e.ManualID = clipFaultText(e.ManualID, 64)
	e.Editor = clipFaultText(e.Editor, faultManualMaxOperatorRunes)
	e.Before = sanitizeStoredManual(e.Before)
	e.After = sanitizeStoredManual(e.After)
	return e
}

// sanitizeAgentEventsForHub validates the incremental client event batch. The
// returned events carry server-computed deterministic IDs and agent/site
// attribution. Synthetic-loopback events are dropped.
func sanitizeAgentEventsForHub(in []fault.Event, agentID, siteID string) ([]fault.Event, error) {
	if len(in) > fault.MaxSnapshotEvents {
		return nil, fmt.Errorf("增量故障事件超过单批上限 %d", fault.MaxSnapshotEvents)
	}
	out := make([]fault.Event, 0, len(in))
	for _, item := range in {
		if item.SchemaVersion != "" && item.SchemaVersion != fault.EventSchemaVersion {
			continue
		}
		ip := strings.TrimSpace(item.MinerIP)
		if net.ParseIP(ip) == nil || isSyntheticFaultMiner(ip, item.Model, item.Brand) {
			continue
		}
		if item.OpenedAtTs <= 0 {
			continue
		}
		ev := sanitizeStoredEvent(item)
		ev.AgentID = agentID
		ev.SiteID = siteID
		if ev.FaultKey == "" || ev.MinerIP == "" {
			continue
		}
		if ev.Status != fault.EventStatusOpen && ev.Status != fault.EventStatusRecovered {
			ev.Status = fault.EventStatusOpen
			ev.RecoveredAtTs = 0
			ev.DurationMs = 0
		}
		if ev.Origin == "" {
			ev.Origin = "client"
		}
		if ev.Title == "" {
			ev.Title = ev.Code
		}
		if ev.Category == "" {
			ev.Category = fault.CategoryUnknown
		}
		if ev.Severity == "" {
			ev.Severity = fault.SeverityWarn
		}
		ev.ID = fault.EventID(ev.AgentID, ev.MinerIP, ev.FaultKey, ev.OpenedAtTs)
		out = append(out, ev)
	}
	return out, nil
}

// eventsSameEpisode reports whether two same-key events describe one fault
// episode (tolerating small clock skew between client and server).
func eventsSameEpisode(a, b fault.Event, now int64) bool {
	const gap = int64(5 * 60 * 1000)
	const openDelta = int64(15 * 60 * 1000)
	if a.AgentID != b.AgentID || a.MinerIP != b.MinerIP || a.FaultKey != b.FaultKey {
		return false
	}
	if a.ID == b.ID {
		return true
	}
	da := a.OpenedAtTs - b.OpenedAtTs
	if da < 0 {
		da = -da
	}
	if da > openDelta {
		return false
	}
	// A new open episode that starts after an already recovered episode is a
	// recurrence, not a duplicate; only a late-arriving observation that
	// overlaps the recovered window can still belong to the same episode.
	if a.Status == fault.EventStatusRecovered && b.Status == fault.EventStatusOpen {
		return b.OpenedAtTs <= a.RecoveredAtTs
	}
	if b.Status == fault.EventStatusRecovered && a.Status == fault.EventStatusOpen {
		return a.OpenedAtTs <= b.RecoveredAtTs
	}
	aEnd := a.RecoveredAtTs
	if a.Status == fault.EventStatusOpen || aEnd <= 0 {
		aEnd = now
	}
	bEnd := b.RecoveredAtTs
	if b.Status == fault.EventStatusOpen || bEnd <= 0 {
		bEnd = now
	}
	return a.OpenedAtTs <= bEnd+gap && b.OpenedAtTs <= aEnd+gap
}

func mergeEventRecords(cur, inc fault.Event, now int64) (fault.Event, bool) {
	merged := cur
	changed := false
	if inc.OpenedAtTs > 0 && (merged.OpenedAtTs <= 0 || inc.OpenedAtTs < merged.OpenedAtTs) {
		merged.OpenedAtTs = inc.OpenedAtTs
		changed = true
	}
	if inc.LastSeenAtTs > merged.LastSeenAtTs {
		// Last-seen alone is persisted at most once per 10 minutes to keep the
		// append-only NDJSON compact during steady-state monitoring.
		if inc.LastSeenAtTs-merged.LastSeenAtTs >= faultHistoryLastSeenPersist {
			changed = true
		}
		merged.LastSeenAtTs = inc.LastSeenAtTs
	}
	if inc.ObservedAtTs > merged.ObservedAtTs {
		merged.ObservedAtTs = inc.ObservedAtTs
		changed = true
	}
	setStr := func(dst *string, v string) {
		if v != "" && *dst != v {
			*dst = v
			changed = true
		}
	}
	setStr(&merged.SiteID, inc.SiteID)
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
		changed = true
	}
	if len(inc.Clues) > 0 && !reflect.DeepEqual(merged.Clues, inc.Clues) {
		merged.Clues = append([]fault.EvidenceItem(nil), inc.Clues...)
		changed = true
	}
	if len(inc.Facts) > 0 && !reflect.DeepEqual(merged.Facts, inc.Facts) {
		merged.Facts = append([]fault.Fact(nil), inc.Facts...)
		changed = true
	}
	if merged.Origin == "" || merged.Origin == "client" {
		if inc.Origin == "server" {
			merged.Origin = "server"
			changed = true
		} else if merged.Origin == "" && inc.Origin != "" {
			merged.Origin = inc.Origin
			changed = true
		}
	}
	if inc.Status == fault.EventStatusRecovered || inc.RecoveredAtTs > 0 {
		rec := inc.RecoveredAtTs
		if rec <= 0 {
			rec = now
		}
		if rec > merged.RecoveredAtTs {
			merged.RecoveredAtTs = rec
			changed = true
		}
		if merged.Status != fault.EventStatusRecovered {
			merged.Status = fault.EventStatusRecovered
			changed = true
		}
	}
	if merged.Status == fault.EventStatusRecovered {
		if merged.RecoveredAtTs < merged.OpenedAtTs {
			merged.RecoveredAtTs = merged.OpenedAtTs
		}
		if merged.RecoveredAtTs <= 0 {
			merged.RecoveredAtTs = now
		}
		d := merged.RecoveredAtTs - merged.OpenedAtTs
		if d < 0 {
			d = 0
		}
		if merged.DurationMs != d {
			merged.DurationMs = d
			changed = true
		}
	}
	if merged.LastSeenAtTs < merged.OpenedAtTs {
		merged.LastSeenAtTs = merged.OpenedAtTs
	}
	merged.SchemaVersion = fault.EventSchemaVersion
	return merged, changed
}

// upsertEventLocked merges one event into memory and its key index. Returns
// the canonical stored event, whether the durable record changed, and whether
// a brand new_event was added.
func (h *FaultHub) upsertEventLocked(ev fault.Event, now int64) (fault.Event, bool, bool) {
	ev = sanitizeStoredEvent(ev)
	if ev.SchemaVersion != fault.EventSchemaVersion {
		ev.SchemaVersion = fault.EventSchemaVersion
	}
	if ev.OpenedAtTs <= 0 {
		ev.OpenedAtTs = now
	}
	if ev.LastSeenAtTs < ev.OpenedAtTs {
		ev.LastSeenAtTs = ev.OpenedAtTs
	}
	if ev.RecoveredAtTs > 0 && ev.RecoveredAtTs < ev.OpenedAtTs {
		ev.RecoveredAtTs = ev.OpenedAtTs
	}
	if ev.ID == "" {
		ev.ID = fault.EventID(ev.AgentID, ev.MinerIP, ev.FaultKey, ev.OpenedAtTs)
	}
	if idx, ok := h.historyIdx[ev.ID]; ok {
		cur := h.history[idx]
		merged, changed := mergeEventRecords(cur, ev, now)
		if changed {
			h.history[idx] = merged
		}
		return merged, changed, false
	}
	key := faultEventKeyIndex(ev)
	candidates := append([]int(nil), h.keyIdx[key]...)
	for _, idx := range candidates {
		if idx < 0 || idx >= len(h.history) {
			continue
		}
		cur := h.history[idx]
		if cur.ID == "" || !eventsSameEpisode(cur, ev, now) {
			continue
		}
		merged, changed := mergeEventRecords(cur, ev, now)
		if changed {
			h.history[idx] = merged
		}
		return merged, changed, false
	}
	h.historyIdx[ev.ID] = len(h.history)
	h.history = append(h.history, ev)
	h.keyIdx[key] = append(h.keyIdx[key], len(h.history)-1)
	return ev, true, true
}

func eventFromFinding(agentID, siteID string, m fault.AgentMiner, f fault.Finding, rep fault.Report, openedAt int64) fault.Event {
	key := fault.FaultKey(f.RuleID, f.Code)
	title := f.Title
	if title == "" {
		title = f.Code
	}
	rawCode := f.RawCode
	if rawCode == "" && rep.Primary != nil && rep.Primary.Code == f.Code {
		rawCode = ""
	}
	cat := f.Category
	if cat == "" {
		cat = fault.CategoryUnknown
	}
	sev := f.Severity
	if sev == "" {
		sev = fault.SeverityWarn
	}
	ev := fault.Event{
		SchemaVersion: fault.EventSchemaVersion, ID: fault.EventID(agentID, m.IP, key, openedAt),
		SiteID: siteID, AgentID: agentID, MinerIP: m.IP, MinerMAC: m.MAC, Brand: m.Brand, Model: m.Model, Firmware: m.Firmware,
		FaultKey: key, Code: f.Code, RuleID: f.RuleID, Category: cat, Severity: sev, Confidence: f.Confidence,
		Title: title, Summary: f.Summary, RawCode: rawCode,
		Clues:        sanitizeEvidence(f.Evidence, faultHistoryEventMaxClues),
		Facts:        sanitizeFaultFacts(rep.Facts, faultHistoryEventMaxFacts),
		FindingCount: len(rep.Findings), ObservedAtTs: f.ObservedAtTs,
		OpenedAtTs: openedAt, LastSeenAtTs: openedAt, Status: fault.EventStatusOpen, Origin: "server",
	}
	if ev.ObservedAtTs <= 0 {
		ev.ObservedAtTs = rep.ObservedAtTs
	}
	if ev.ObservedAtTs <= 0 {
		ev.ObservedAtTs = openedAt
	}
	return ev
}

// diffSnapshotEventsLocked compares the previous snapshot of the same agent
// (if any) with the new one, opening/updating active findings and closing
// episodes that disappeared. It returns NDJSON records to append.
func (h *FaultHub) diffSnapshotEventsLocked(prev *fault.AgentSnapshot, next fault.AgentSnapshot, now int64) {
	active := make(map[string]fault.Event)
	for _, m := range next.Miners {
		rep := m.Report
		if rep.Stale {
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
			idxKey := strings.Join([]string{next.AgentID, m.IP, key}, "|")
			openedAt := f.ObservedAtTs
			if openedAt <= 0 {
				openedAt = rep.ObservedAtTs
			}
			if openedAt <= 0 {
				openedAt = now
			}
			// Existing open event keeps its original opened timestamp.
			var existing *fault.Event
			for _, idx := range h.keyIdx[idxKey] {
				if idx >= 0 && idx < len(h.history) {
					if h.history[idx].Status == fault.EventStatusOpen {
						cp := h.history[idx]
						existing = &cp
						break
					}
				}
			}
			if existing != nil {
				ev := eventFromFinding(next.AgentID, next.SiteID, m, f, rep, existing.OpenedAtTs)
				ev.LastSeenAtTs = now
				ev.Clues = mergeEvidence(existing.Clues, ev.Clues)
				ev.Facts = mergeFacts(existing.Facts, ev.Facts)
				active[idxKey] = ev
				continue
			}
			lastSeen := now
			if openedAt > lastSeen && openedAt <= now+5*60*1000 {
				lastSeen = openedAt
			}
			ev := eventFromFinding(next.AgentID, next.SiteID, m, f, rep, openedAt)
			ev.LastSeenAtTs = lastSeen
			active[idxKey] = ev
		}
	}
	// Update or open active events.
	activeKeys := make([]string, 0, len(active))
	for k := range active {
		activeKeys = append(activeKeys, k)
	}
	sort.Strings(activeKeys)
	for _, k := range activeKeys {
		ev := active[k]
		stored, changed, _ := h.upsertEventLocked(ev, now)
		if changed {
			cp := stored
			h.appendEventRecordLocked(cp, now)
		}
	}
	// Close any open event for this agent that is no longer active.
	closeIdx := make([]int, 0)
	for idx, ev := range h.history {
		if ev.AgentID != next.AgentID || ev.Status != fault.EventStatusOpen {
			continue
		}
		k := strings.Join([]string{ev.AgentID, ev.MinerIP, ev.FaultKey}, "|")
		if _, ok := active[k]; ok {
			continue
		}
		closeIdx = append(closeIdx, idx)
	}
	// Prefer deterministic order.
	sort.Ints(closeIdx)
	for _, idx := range closeIdx {
		cur := h.history[idx]
		closed := cur
		closed.Status = fault.EventStatusRecovered
		rec := now
		if rec < closed.OpenedAtTs {
			rec = closed.OpenedAtTs
		}
		closed.RecoveredAtTs = rec
		closed.DurationMs = closed.RecoveredAtTs - closed.OpenedAtTs
		if closed.LastSeenAtTs > rec {
			closed.LastSeenAtTs = rec
		}
		stored, changed, _ := h.upsertEventLocked(closed, now)
		if changed {
			cp := stored
			h.appendEventRecordLocked(cp, now)
		}
	}
	// The previous-snapshot pointer is retained only for future heuristics;
	// closing logic above is based on the full open-event set per agent.
	_ = prev
}

func mergeEvidence(base, extra []fault.EvidenceItem) []fault.EvidenceItem {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]fault.EvidenceItem, 0, faultHistoryEventMaxClues)
	for _, list := range [][]fault.EvidenceItem{extra, base} {
		for _, e := range list {
			k := e.Field + "|" + e.Value + "|" + e.Source
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, e)
			if len(out) >= faultHistoryEventMaxClues {
				return out
			}
		}
	}
	return out
}

func mergeFacts(base, extra []fault.Fact) []fault.Fact {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]fault.Fact, 0, faultHistoryEventMaxFacts)
	for _, list := range [][]fault.Fact{extra, base} {
		for _, f := range list {
			k := f.Label + "|" + f.Value
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, f)
			if len(out) >= faultHistoryEventMaxFacts {
				return out
			}
		}
	}
	return out
}

// appendEventRecordLocked queues an in-memory NDJSON record; callers pass
// records to appendHistoryRecordsLocked so ingest writes one atomic append.
func (h *FaultHub) appendEventRecordLocked(ev fault.Event, now int64) {
	cp := ev
	h.pendingRecords = append(h.pendingRecords, faultHistoryRecord{
		SchemaVersion: faultHistorySchema, Kind: "event", UpdatedAtTs: now, Event: &cp,
	})
	// Cap queue defensively; flush normally happens right after.
	if len(h.pendingRecords) > 512 {
		h.pendingRecords = h.pendingRecords[len(h.pendingRecords)-512:]
	}
}

func encodeHistoryRecord(rec faultHistoryRecord) ([]byte, error) {
	raw, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func (h *FaultHub) flushPendingRecordsLocked(now int64) error {
	records := h.pendingRecords
	h.pendingRecords = nil
	if len(records) == 0 {
		return h.maybeRotateHistoryLocked(now)
	}
	return h.appendHistoryRecordsLocked(records, now)
}

func (h *FaultHub) appendHistoryRecordsLocked(records []faultHistoryRecord, now int64) error {
	path := h.historyPathLocked()
	if path == "" || len(records) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for i := range records {
		rec := records[i]
		if rec.SchemaVersion == "" {
			rec.SchemaVersion = faultHistorySchema
		}
		if rec.UpdatedAtTs <= 0 {
			rec.UpdatedAtTs = now
		}
		line, err := encodeHistoryRecord(rec)
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建故障历史目录失败: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("写入故障历史失败: %w", err)
	}
	_ = f.Chmod(0o600)
	_, werr := f.Write(buf.Bytes())
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("写入故障历史失败: %w", werr)
	}
	if cerr != nil {
		return fmt.Errorf("关闭故障历史失败: %w", cerr)
	}
	h.historyLines += len(records)
	return h.maybeRotateHistoryLocked(now)
}

func (h *FaultHub) trimHistoryLocked(now int64) {
	if h.historyRetentionDays <= 0 {
		h.historyRetentionDays = defaultFaultHistoryDays
	}
	if h.maxHistoryRecords <= 0 {
		h.maxHistoryRecords = defaultFaultHistoryMax
	}
	cutoff := now - int64(h.historyRetentionDays)*24*60*60*1000
	keepEvent := make([]fault.Event, 0, len(h.history))
	for _, ev := range h.history {
		ts := ev.OpenedAtTs
		if ev.RecoveredAtTs > ts {
			ts = ev.RecoveredAtTs
		}
		if ts >= cutoff {
			keepEvent = append(keepEvent, ev)
		}
	}
	keepManual := make([]fault.ManualRecord, 0, len(h.manual))
	for _, m := range h.manual {
		if m.CreatedAtTs >= cutoff {
			keepManual = append(keepManual, m)
		}
	}
	// Enforce max-record bound across events + manual records, dropping oldest.
	total := len(keepEvent) + len(keepManual)
	if total > h.maxHistoryRecords {
		excess := total - h.maxHistoryRecords
		// Sort merge by timestamp ascending and strip oldest.
		type item struct {
			ts    int64
			event bool
			ei    int
			mi    int
		}
		items := make([]item, 0, total)
		for i, ev := range keepEvent {
			items = append(items, item{ts: ev.OpenedAtTs, event: true, ei: i})
		}
		for i, m := range keepManual {
			items = append(items, item{ts: m.CreatedAtTs, event: false, mi: i})
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].ts < items[j].ts })
		dropEvents := make(map[int]bool)
		dropManual := make(map[int]bool)
		for i := 0; i < excess && i < len(items); i++ {
			if items[i].event {
				dropEvents[items[i].ei] = true
			} else {
				dropManual[items[i].mi] = true
			}
		}
		var ne []fault.Event
		for i, ev := range keepEvent {
			if !dropEvents[i] {
				ne = append(ne, ev)
			}
		}
		var nm []fault.ManualRecord
		for i, m := range keepManual {
			if !dropManual[i] {
				nm = append(nm, m)
			}
		}
		keepEvent, keepManual = ne, nm
	}
	h.history = keepEvent
	h.manual = keepManual
	h.rebuildHistoryIndexesLocked()
	validManual := make(map[string]bool, len(keepManual))
	for _, m := range keepManual {
		validManual[m.ID] = true
	}
	keptEdits := make([]fault.ManualEdit, 0, len(h.manualEdits))
	for _, e := range h.manualEdits {
		if validManual[e.ManualID] {
			keptEdits = append(keptEdits, e)
		}
	}
	h.manualEdits = keptEdits
}

func (h *FaultHub) maybeRotateHistoryLocked(now int64) error {
	path := h.historyPathLocked()
	if path == "" {
		return nil
	}
	need := false
	if h.historyRetentionDays <= 0 {
		h.historyRetentionDays = defaultFaultHistoryDays
	}
	if h.maxHistoryRecords <= 0 {
		h.maxHistoryRecords = defaultFaultHistoryMax
	}
	cutoff := now - int64(h.historyRetentionDays)*24*60*60*1000
	oldest := now
	for _, ev := range h.history {
		ts := ev.OpenedAtTs
		if ts < oldest {
			oldest = ts
		}
	}
	for _, m := range h.manual {
		if m.CreatedAtTs < oldest {
			oldest = m.CreatedAtTs
		}
	}
	records := len(h.history) + len(h.manual)
	if oldest < cutoff || len(h.history)+len(h.manual) > h.maxHistoryRecords || h.historyLines > h.maxHistoryRecords*2 || h.historyLines > records*2+128 {
		need = true
	}
	if !need {
		return nil
	}
	h.trimHistoryLocked(now)
	return h.compactHistoryLocked()
}

// compactHistoryLocked atomically rewrites the NDJSON history with current
// retained events and manual records (0600, directory 0700).
func (h *FaultHub) compactHistoryLocked() error {
	path := h.historyPathLocked()
	if path == "" {
		return nil
	}
	var buf bytes.Buffer
	now := time.Now().UnixMilli()
	// Write events then manual records ordered by timestamp for readability.
	events := append([]fault.Event(nil), h.history...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].OpenedAtTs < events[j].OpenedAtTs })
	for i := range events {
		cp := events[i]
		line, err := encodeHistoryRecord(faultHistoryRecord{SchemaVersion: faultHistorySchema, Kind: "event", UpdatedAtTs: now, Event: &cp})
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	manuals := append([]fault.ManualRecord(nil), h.manual...)
	sort.SliceStable(manuals, func(i, j int) bool { return manuals[i].CreatedAtTs < manuals[j].CreatedAtTs })
	for i := range manuals {
		cp := manuals[i]
		line, err := encodeHistoryRecord(faultHistoryRecord{SchemaVersion: faultHistorySchema, Kind: "manual", UpdatedAtTs: now, Manual: &cp})
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	edits := append([]fault.ManualEdit(nil), h.manualEdits...)
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].EditedAtTs < edits[j].EditedAtTs })
	for i := range edits {
		cp := edits[i]
		line, err := encodeHistoryRecord(faultHistoryRecord{SchemaVersion: faultHistorySchema, Kind: "manual_edit", UpdatedAtTs: now, ManualEdit: &cp})
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建故障历史目录失败: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("压缩故障历史失败: %w", err)
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换故障历史失败: %w", err)
	}
	h.historyLines = len(events) + len(manuals)
	// Audit lines are included in the physical line count so growth triggers
	// compaction on the next rotation check.
	h.historyLines += len(edits)
	return nil
}

func newManualID() string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("fm_%x", time.Now().UnixNano())
	}
	return "fm_" + hex.EncodeToString(b[:])
}

var (
	ErrFaultManualInvalid  = errors.New("人工故障记录参数无效")
	ErrFaultEventNotFound  = errors.New("未找到关联的故障事件")
	ErrFaultManualNotFound = errors.New("未找到该人工故障记录")
)

// FaultManualUpdate describes a partial edit / supplementary note for an
// existing manual record. Nil pointers mean "leave unchanged".
type FaultManualUpdate struct {
	ID             string
	ActualCategory *string
	Component      *string
	SymptomNote    *string
	AppendNote     string
	Disposition    *string
	Operator       string
}

// UpdateManual edits an existing manual record append-only: the updated record
// keeps the same ID with an incremented Revision and an immutable ManualEdit
// audit entry (Before/After) is appended to the NDJSON history.
func (h *FaultHub) UpdateManual(in FaultManualUpdate, now int64, defaultOperator string) (fault.ManualRecord, error) {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return fault.ManualRecord{}, fmt.Errorf("%w: 缺少人工记录 ID", ErrFaultManualInvalid)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	idx, ok := h.manualIdx[id]
	if !ok || idx < 0 || idx >= len(h.manual) {
		return fault.ManualRecord{}, ErrFaultManualNotFound
	}
	old := h.manual[idx]
	updated := old
	changed := false
	if in.ActualCategory != nil {
		cat := strings.ToLower(strings.TrimSpace(*in.ActualCategory))
		if !fault.IsValidOutcomeCategory(cat) {
			return fault.ManualRecord{}, fmt.Errorf("%w: 实际故障分类无效", ErrFaultManualInvalid)
		}
		if updated.ActualCategory != cat {
			updated.ActualCategory = cat
			changed = true
		}
	}
	if in.Disposition != nil {
		disp := strings.ToLower(strings.TrimSpace(*in.Disposition))
		if !fault.IsValidDisposition(disp) {
			return fault.ManualRecord{}, fmt.Errorf("%w: 处置结果状态无效", ErrFaultManualInvalid)
		}
		if updated.Disposition != disp {
			updated.Disposition = disp
			changed = true
		}
	}
	if in.Component != nil {
		comp := clipFaultText(*in.Component, faultManualMaxComponentRunes)
		if updated.Component != comp {
			updated.Component = comp
			changed = true
		}
	}
	if in.SymptomNote != nil {
		note := clipFaultNote(*in.SymptomNote, faultManualMaxNoteRunes)
		if updated.SymptomNote != note {
			updated.SymptomNote = note
			changed = true
		}
	}
	if appendText := clipFaultNote(in.AppendNote, faultManualMaxNoteRunes); appendText != "" {
		merged := appendText
		if strings.TrimSpace(updated.SymptomNote) != "" {
			merged = updated.SymptomNote + "\n" + appendText
		}
		if len([]rune(merged)) > faultManualMaxNoteRunes {
			return fault.ManualRecord{}, fmt.Errorf("%w: 追加补录后备注超过 %d 字上限", ErrFaultManualInvalid, faultManualMaxNoteRunes)
		}
		if updated.SymptomNote != merged {
			updated.SymptomNote = merged
			changed = true
		}
	}
	if !changed {
		return old, nil
	}
	editor := clipFaultText(in.Operator, faultManualMaxOperatorRunes)
	if editor == "" {
		editor = clipFaultText(defaultOperator, faultManualMaxOperatorRunes)
	}
	if old.Revision <= 0 {
		old.Revision = 1
		updated.Revision = 1
	}
	updated.Revision = old.Revision + 1
	updated.UpdatedAtTs = now
	updated.UpdatedBy = editor
	updated = sanitizeStoredManual(updated)
	updated.SchemaVersion = fault.ManualSchemaVersion
	updated.ID = old.ID
	before := old
	if before.Revision <= 0 {
		before.Revision = 1
	}
	before = sanitizeStoredManual(before)
	before.SchemaVersion = fault.ManualSchemaVersion
	before.ID = old.ID
	edit := sanitizeStoredManualEdit(fault.ManualEdit{
		SchemaVersion: fault.ManualEditSchemaVersion, ManualID: old.ID, EditedAtTs: now, Editor: editor, Before: before, After: updated,
	})
	manualCopy := updated
	editCopy := edit
	records := []faultHistoryRecord{
		{SchemaVersion: faultHistorySchema, Kind: "manual", UpdatedAtTs: now, Manual: &manualCopy},
		{SchemaVersion: faultHistorySchema, Kind: "manual_edit", UpdatedAtTs: now, ManualEdit: &editCopy},
	}
	if err := h.appendHistoryRecordsLocked(records, now); err != nil {
		return fault.ManualRecord{}, err
	}
	h.manual[idx] = updated
	h.manualEdits = append(h.manualEdits, edit)
	return updated, nil
}

// ManualAudit returns append-only edit history for one manual record.
func (h *FaultHub) ManualAudit(id string) ([]fault.ManualEdit, error) {
	id = strings.TrimSpace(id)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if _, ok := h.manualIdx[id]; !ok {
		return nil, ErrFaultManualNotFound
	}
	out := make([]fault.ManualEdit, 0)
	for _, e := range h.manualEdits {
		if e.ManualID == id {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EditedAtTs < out[j].EditedAtTs })
	return out, nil
}

// FaultMaintenanceInterval is the default cadence for background history
// retention rotation and stale open-event closure.
const FaultMaintenanceInterval = 10 * time.Minute

// Maintain runs periodic server maintenance: closes open episodes belonging to
// stale or removed agents, then rotates/compacts history according to policy.
// It is safe to call periodically from the server main loop.
func (h *FaultHub) Maintain(now int64) error {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	closeIdx := make([]int, 0)
	for idx, ev := range h.history {
		if ev.Status != fault.EventStatusOpen {
			continue
		}
		rec, ok := h.agents[ev.AgentID]
		if ok && rec.ReceivedAtTs > 0 && now-rec.ReceivedAtTs <= FaultAgentStaleAfterMs {
			continue // agent still fresh
		}
		if !ok {
			last := ev.LastSeenAtTs
			if last < ev.OpenedAtTs {
				last = ev.OpenedAtTs
			}
			if now-last <= FaultAgentStaleAfterMs {
				continue // recently opened client event without snapshot yet
			}
		}
		closeIdx = append(closeIdx, idx)
	}
	sort.Ints(closeIdx)
	for _, idx := range closeIdx {
		cur := h.history[idx]
		closed := cur
		closed.Status = fault.EventStatusRecovered
		rec := now
		if rec < closed.OpenedAtTs {
			rec = closed.OpenedAtTs
		}
		closed.RecoveredAtTs = rec
		closed.DurationMs = closed.RecoveredAtTs - closed.OpenedAtTs
		if closed.LastSeenAtTs > rec || closed.LastSeenAtTs < closed.OpenedAtTs {
			closed.LastSeenAtTs = rec
		}
		stored, changed, _ := h.upsertEventLocked(closed, now)
		if changed {
			cp := stored
			h.appendEventRecordLocked(cp, now)
		}
	}
	if err := h.flushPendingRecordsLocked(now); err != nil {
		h.pendingRecords = nil
		return fmt.Errorf("保存故障历史维护结果失败: %w", err)
	}
	return h.maybeRotateHistoryLocked(now)
}

// AddManual validates and stores one operator-confirmed actual fault record.
// now is Unix milliseconds; defaultOperator is the authenticated session user.
func (h *FaultHub) AddManual(in fault.ManualRecord, now int64, defaultOperator string) (fault.ManualRecord, error) {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	m := sanitizeStoredManual(in)
	m.Mode = strings.ToLower(strings.TrimSpace(m.Mode))
	m.ActualCategory = strings.ToLower(strings.TrimSpace(m.ActualCategory))
	m.Disposition = strings.ToLower(strings.TrimSpace(m.Disposition))
	ip := strings.TrimSpace(m.MinerIP)
	if net.ParseIP(ip) == nil || isSyntheticFaultMiner(ip, m.Model, m.Brand) {
		return fault.ManualRecord{}, fmt.Errorf("%w: 矿机 IP 无效", ErrFaultManualInvalid)
	}
	m.MinerIP = ip
	if !fault.IsValidManualMode(m.Mode) {
		return fault.ManualRecord{}, fmt.Errorf("%w: 绑定方式无效", ErrFaultManualInvalid)
	}
	if !fault.IsValidOutcomeCategory(m.ActualCategory) {
		return fault.ManualRecord{}, fmt.Errorf("%w: 实际故障分类无效", ErrFaultManualInvalid)
	}
	if !fault.IsValidDisposition(m.Disposition) {
		return fault.ManualRecord{}, fmt.Errorf("%w: 处置结果状态无效", ErrFaultManualInvalid)
	}
	if m.Operator == "" {
		m.Operator = clipFaultText(defaultOperator, faultManualMaxOperatorRunes)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.manualIdx == nil {
		h.manualIdx = make(map[string]int)
	}
	m.EventID = strings.TrimSpace(m.EventID)
	origBrand, origModel, origMAC := m.Brand, m.Model, m.MinerMAC
	m.SiteID, m.AgentID, m.MinerMAC, m.Brand, m.Model = "", "", "", "", ""
	if m.Mode == fault.ManualModeCurrent || m.Mode == fault.ManualModeHistory {
		if m.EventID == "" {
			return fault.ManualRecord{}, fmt.Errorf("%w: 缺少关联事件", ErrFaultManualInvalid)
		}
		idx, ok := h.historyIdx[m.EventID]
		if !ok {
			return fault.ManualRecord{}, ErrFaultEventNotFound
		}
		ev := h.history[idx]
		if ev.MinerIP != "" && ev.MinerIP != m.MinerIP {
			return fault.ManualRecord{}, fmt.Errorf("%w: 关联事件与矿机 IP 不一致", ErrFaultManualInvalid)
		}
		if m.Mode == fault.ManualModeCurrent && ev.Status != fault.EventStatusOpen {
			return fault.ManualRecord{}, fmt.Errorf("%w: 关联事件已恢复，请选择历史事件或独立巡检", ErrFaultManualInvalid)
		}
		m.SiteID, m.AgentID = ev.SiteID, ev.AgentID
		m.MinerMAC, m.Brand, m.Model = ev.MinerMAC, ev.Brand, ev.Model
	} else {
		// Standalone inspection record: optionally enrich identity from the
		// latest server snapshot for the same IP.
		m.EventID = ""
		for _, rec := range h.agents {
			for _, mm := range rec.Snapshot.Miners {
				if mm.IP == m.MinerIP {
					m.SiteID, m.AgentID = rec.Snapshot.SiteID, rec.Snapshot.AgentID
					m.MinerMAC, m.Brand, m.Model = mm.MAC, mm.Brand, mm.Model
					break
				}
			}
		}
		if m.Brand == "" && m.Model == "" {
			m.Brand, m.Model, m.MinerMAC = origBrand, origModel, origMAC
		}
	}
	m.SchemaVersion = fault.ManualSchemaVersion
	m.ID = newManualID()
	m.Source = "server"
	m.CreatedAtTs = now
	m.UpdatedAtTs = now
	m.Revision = 1
	m.UpdatedBy = ""
	m = sanitizeStoredManual(m)
	h.manualIdx[m.ID] = len(h.manual)
	h.manual = append(h.manual, m)
	cp := m
	rec := faultHistoryRecord{SchemaVersion: faultHistorySchema, Kind: "manual", UpdatedAtTs: now, Manual: &cp}
	if err := h.appendHistoryRecordsLocked([]faultHistoryRecord{rec}, now); err != nil {
		return fault.ManualRecord{}, err
	}
	return m, nil
}

// History query methods live in fault_history_query.go.
