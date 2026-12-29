package server

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/fault"
)

// FaultHistoryFilter narrows history queries. Zero-value strings mean "all".
type FaultHistoryFilter struct {
	Q        string
	Status   string // open | recovered | all
	Severity string
	Category string
	SiteID   string
	AgentID  string
	IP       string
	Manual   string // any | confirmed | unconfirmed | false_positive
	View     string // events | miners
	FromTs   int64
	ToTs     int64
	Days     int
	Page     int
	PageSize int
}

type FaultEventView struct {
	fault.Event
	Manuals         []fault.ManualRecord `json:"manuals"`
	Outcomes        []fault.Outcome      `json:"outcomes,omitempty"`
	ManualCount     int                  `json:"manual_count"`
	LastManual      *fault.ManualRecord  `json:"last_manual,omitempty"`
	LastOutcome     *fault.Outcome       `json:"last_outcome,omitempty"`
	RecurrenceCount int                  `json:"recurrence_count"`
	FalsePositive   bool                 `json:"false_positive,omitempty"`
}

type FaultHistorySummary struct {
	Events         int `json:"events"`
	Open           int `json:"open"`
	Recovered      int `json:"recovered"`
	ManualRecords  int `json:"manual_records"`
	OutcomeRecords int `json:"outcome_records"`
	FalsePositive  int `json:"false_positive"`
	Unconfirmed    int `json:"unconfirmed"`
}

type FaultMinerAgg struct {
	AgentID               string `json:"agent_id"`
	SiteID                string `json:"site_id,omitempty"`
	MinerIP               string `json:"miner_ip"`
	MinerMAC              string `json:"miner_mac,omitempty"`
	Brand                 string `json:"brand,omitempty"`
	Model                 string `json:"model,omitempty"`
	EventCount            int    `json:"event_count"`
	OpenCount             int    `json:"open_count"`
	RecoveredCount        int    `json:"recovered_count"`
	ManualCount           int    `json:"manual_count"`
	OutcomeCount          int    `json:"outcome_count"`
	FalsePositiveCount    int    `json:"false_positive_count"`
	PrimaryManualCategory string `json:"primary_manual_category,omitempty"`
	LatestDisposition     string `json:"latest_disposition,omitempty"`
	LatestManualSummary   string `json:"latest_manual_summary,omitempty"`
	LatestTitle           string `json:"latest_title,omitempty"`
	LatestCode            string `json:"latest_code,omitempty"`
	LatestCategory        string `json:"latest_category,omitempty"`
	LatestSeverity        string `json:"latest_severity,omitempty"`
	FirstOpenedAtTs       int64  `json:"first_opened_at_ts"`
	LastOpenedAtTs        int64  `json:"last_opened_at_ts"`
	CurrentFault          bool   `json:"current_fault"`
}

type FaultHistoryResult struct {
	SchemaVersion     string               `json:"schema_version"`
	GeneratedAtTs     int64                `json:"generated_at_ts"`
	RangeFromTs       int64                `json:"range_from_ts,omitempty"`
	RangeToTs         int64                `json:"range_to_ts"`
	View              string               `json:"view"`
	Total             int                  `json:"total"`
	Page              int                  `json:"page"`
	PageSize          int                  `json:"page_size"`
	TotalPages        int                  `json:"total_pages"`
	Summary           FaultHistorySummary  `json:"summary"`
	Events            []FaultEventView     `json:"events,omitempty"`
	Miners            []FaultMinerAgg      `json:"miners,omitempty"`
	StandaloneManuals []fault.ManualRecord `json:"standalone_manuals,omitempty"`
}

type FaultCategoryStat struct {
	Category string  `json:"category"`
	Count    int     `json:"count"`
	Percent  float64 `json:"percent"`
}

type FaultRepeatMiner struct {
	AgentID               string `json:"agent_id"`
	SiteID                string `json:"site_id,omitempty"`
	MinerIP               string `json:"miner_ip"`
	MinerMAC              string `json:"miner_mac,omitempty"`
	Brand                 string `json:"brand,omitempty"`
	Model                 string `json:"model,omitempty"`
	EventCount            int    `json:"event_count"`
	OpenCount             int    `json:"open_count"`
	ManualCount           int    `json:"manual_count"`
	OutcomeCount          int    `json:"outcome_count"`
	PrimaryManualCategory string `json:"primary_manual_category,omitempty"`
	PrimaryManualSummary  string `json:"primary_manual_summary,omitempty"`
	LatestDisposition     string `json:"latest_disposition,omitempty"`
	LastOpenedAtTs        int64  `json:"last_opened_at_ts"`
	CurrentFault          bool   `json:"current_fault"`
	HighFrequency         bool   `json:"high_frequency"`
}

type FaultHistoryStats struct {
	SchemaVersion        string              `json:"schema_version"`
	GeneratedAtTs        int64               `json:"generated_at_ts"`
	FromTs               int64               `json:"from_ts"`
	ToTs                 int64               `json:"to_ts"`
	RangeDays            int                 `json:"range_days"`
	TotalEvents          int                 `json:"total_events"`
	OpenEvents           int                 `json:"open_events"`
	RecoveredEvents      int                 `json:"recovered_events"`
	TotalManual          int                 `json:"total_manual"`
	ManualRecords        int                 `json:"manual_records"`
	OutcomeRecords       int                 `json:"outcome_records"`
	ManualConfirmed      int                 `json:"manual_confirmed"`
	FalsePositive        int                 `json:"false_positive"`
	UnconfirmedEvents    int                 `json:"unconfirmed_events"`
	HighFrequencyMiners  int                 `json:"high_frequency_miners"`
	RepeatMiners         []FaultRepeatMiner  `json:"repeat_miners"`
	CategoryDistribution []FaultCategoryStat `json:"category_distribution"`
}

// ResolveFaultHistoryRange fills FromTs/ToTs from optional days. days==0 with
// all=true returns no lower bound.
func ResolveFaultHistoryRange(fromTs, toTs int64, days int, all bool, now int64) (int64, int64) {
	if toTs <= 0 {
		toTs = now
	}
	if fromTs <= 0 && !all {
		if days <= 0 {
			days = 30
		}
		fromTs = toTs - int64(days)*24*60*60*1000
	}
	if fromTs < 0 {
		fromTs = 0
	}
	return fromTs, toTs
}

func faultOutcomeMatchesEvent(o fault.Outcome, ev fault.Event) bool {
	if o.MinerIP != ev.MinerIP {
		return false
	}
	if o.AgentID != "" && ev.AgentID != "" && o.AgentID != ev.AgentID {
		return false
	}
	if o.RecordedAtTs < ev.OpenedAtTs-60*1000 {
		return false
	}
	if ev.RecoveredAtTs > 0 && o.RecordedAtTs > ev.RecoveredAtTs+60*60*1000 {
		return false
	}
	return true
}

func faultEventFalsePositive(ev FaultEventView) bool {
	if ev.FalsePositive {
		return true
	}
	for _, m := range ev.Manuals {
		if m.Disposition == fault.DispositionFalsePositive {
			return true
		}
	}
	return false
}

func faultEventConfirmed(ev FaultEventView) bool {
	for _, m := range ev.Manuals {
		if m.Disposition != fault.DispositionFalsePositive {
			return true
		}
	}
	return len(ev.Outcomes) > 0
}

func (h *FaultHub) buildEventViewLocked(ev fault.Event, now int64, manualsByEvent map[string][]fault.ManualRecord, outcomesByMiner map[string][]fault.Outcome) FaultEventView {
	v := FaultEventView{Event: ev}
	if ev.SchemaVersion == "" {
		v.Event.SchemaVersion = fault.EventSchemaVersion
	}
	mlist := append([]fault.ManualRecord(nil), manualsByEvent[ev.ID]...)
	sort.SliceStable(mlist, func(i, j int) bool { return mlist[i].CreatedAtTs < mlist[j].CreatedAtTs })
	v.Manuals = mlist
	v.ManualCount = len(mlist)
	if v.Manuals == nil {
		v.Manuals = []fault.ManualRecord{}
	}
	if len(mlist) > 0 {
		last := mlist[len(mlist)-1]
		v.LastManual = &last
	}
	mk := ev.AgentID + "|" + ev.MinerIP
	for _, o := range outcomesByMiner[mk] {
		if faultOutcomeMatchesEvent(o, ev) {
			cp := o
			v.Outcomes = append(v.Outcomes, cp)
			if v.LastOutcome == nil || cp.RecordedAtTs > v.LastOutcome.RecordedAtTs {
				v.LastOutcome = &cp
			}
		}
	}
	sort.SliceStable(v.Outcomes, func(i, j int) bool { return v.Outcomes[i].RecordedAtTs < v.Outcomes[j].RecordedAtTs })
	for _, m := range v.Manuals {
		if m.Disposition == fault.DispositionFalsePositive {
			v.FalsePositive = true
		}
	}
	// Recurrence within 30 days of "now" for the same miner.
	cutoff := now - 30*24*60*60*1000
	cnt := 0
	for _, other := range h.history {
		if other.AgentID == ev.AgentID && other.MinerIP == ev.MinerIP && other.OpenedAtTs >= cutoff {
			cnt++
		}
	}
	v.RecurrenceCount = cnt
	return v
}

func faultEventMatchesQuery(ev FaultEventView, f FaultHistoryFilter, q string) bool {
	if ev.OpenedAtTs < f.FromTs || (f.ToTs > 0 && ev.OpenedAtTs > f.ToTs) {
		return false
	}
	if f.Status == "open" && ev.Status != fault.EventStatusOpen {
		return false
	}
	if f.Status == "recovered" && ev.Status != fault.EventStatusRecovered {
		return false
	}
	if f.Severity != "" && ev.Severity != f.Severity {
		return false
	}
	if f.Category != "" && ev.Category != f.Category {
		return false
	}
	if f.SiteID != "" && ev.SiteID != f.SiteID {
		return false
	}
	if f.AgentID != "" && ev.AgentID != f.AgentID {
		return false
	}
	if f.IP != "" && ev.MinerIP != f.IP {
		return false
	}
	switch f.Manual {
	case "confirmed":
		if !faultEventConfirmed(ev) {
			return false
		}
	case "unconfirmed":
		if len(ev.Manuals) > 0 || len(ev.Outcomes) > 0 {
			return false
		}
	case "false_positive":
		if !faultEventFalsePositive(ev) {
			return false
		}
	}
	if q != "" {
		var sb strings.Builder
		sb.WriteString(ev.AgentID)
		sb.WriteByte(' ')
		sb.WriteString(ev.SiteID)
		sb.WriteByte(' ')
		sb.WriteString(ev.MinerIP)
		sb.WriteByte(' ')
		sb.WriteString(ev.MinerMAC)
		sb.WriteByte(' ')
		sb.WriteString(ev.Brand)
		sb.WriteByte(' ')
		sb.WriteString(ev.Model)
		sb.WriteByte(' ')
		sb.WriteString(ev.FaultKey)
		sb.WriteByte(' ')
		sb.WriteString(ev.Code)
		sb.WriteByte(' ')
		sb.WriteString(ev.RuleID)
		sb.WriteByte(' ')
		sb.WriteString(ev.Title)
		sb.WriteByte(' ')
		sb.WriteString(ev.Summary)
		sb.WriteByte(' ')
		sb.WriteString(ev.RawCode)
		sb.WriteByte(' ')
		sb.WriteString(ev.Category)
		for _, m := range ev.Manuals {
			sb.WriteByte(' ')
			sb.WriteString(m.ActualCategory)
			sb.WriteByte(' ')
			sb.WriteString(m.Component)
			sb.WriteByte(' ')
			sb.WriteString(m.SymptomNote)
			sb.WriteByte(' ')
			sb.WriteString(m.Operator)
		}
		if !strings.Contains(strings.ToLower(sb.String()), q) {
			return false
		}
	}
	return true
}

// QueryHistory returns filtered, paginated history in event or per-miner
// aggregate view. now is Unix milliseconds.
func (h *FaultHub) QueryHistory(f FaultHistoryFilter, now int64) FaultHistoryResult {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	f = normalizeFaultHistoryFilterWithDefault(f, now)
	h.mu.RLock()
	defer h.mu.RUnlock()
	manualsByEvent := make(map[string][]fault.ManualRecord)
	for _, m := range h.manual {
		if m.EventID != "" {
			manualsByEvent[m.EventID] = append(manualsByEvent[m.EventID], m)
		}
	}
	outcomesByMiner := make(map[string][]fault.Outcome)
	for _, o := range h.outcomes {
		k := o.AgentID + "|" + o.MinerIP
		outcomesByMiner[k] = append(outcomesByMiner[k], o)
	}
	allViews := make([]FaultEventView, 0, len(h.history))
	summary := FaultHistorySummary{}
	for _, ev := range h.history {
		if ev.OpenedAtTs < f.FromTs || (f.ToTs > 0 && ev.OpenedAtTs > f.ToTs) {
			continue
		}
		summary.Events++
		if ev.Status == fault.EventStatusOpen {
			summary.Open++
		} else {
			summary.Recovered++
		}
		v := h.buildEventViewLocked(ev, now, manualsByEvent, outcomesByMiner)
		allViews = append(allViews, v)
		if faultEventFalsePositive(v) {
			summary.FalsePositive++
		}
		if len(v.Manuals) > 0 {
			summary.ManualRecords += len(v.Manuals)
		}
		if len(v.Outcomes) > 0 {
			summary.OutcomeRecords += len(v.Outcomes)
		}
	}
	// Filtered views for total/table.
	q := strings.ToLower(strings.TrimSpace(f.Q))
	filtered := make([]FaultEventView, 0, len(allViews))
	for _, v := range allViews {
		if faultEventMatchesQuery(v, f, q) {
			filtered = append(filtered, v)
		}
	}
	for _, v := range filtered {
		if len(v.Manuals) == 0 && len(v.Outcomes) == 0 {
			summary.Unconfirmed++
		}
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].OpenedAtTs != filtered[j].OpenedAtTs {
			return filtered[i].OpenedAtTs > filtered[j].OpenedAtTs
		}
		return filtered[i].ID < filtered[j].ID
	})
	res := FaultHistoryResult{
		SchemaVersion: "aerotunnel-server-fault-history-v1", GeneratedAtTs: now,
		RangeFromTs: f.FromTs, RangeToTs: f.ToTs, View: f.View,
		Page: f.Page, PageSize: f.PageSize, Summary: summary,
	}
	if f.View == "miners" {
		aggs := aggregateFaultMiners(filtered)
		res.Total = len(aggs)
		res.TotalPages = pageCount(res.Total, f.PageSize)
		start, end := pageBounds(res.Total, f.Page, f.PageSize)
		if start < end {
			res.Miners = aggs[start:end]
		}
		return res
	}
	res.Total = len(filtered)
	res.TotalPages = pageCount(res.Total, f.PageSize)
	start, end := pageBounds(res.Total, f.Page, f.PageSize)
	if start < end {
		res.Events = filtered[start:end]
	}
	// Standalone inspection records (no linked event) are returned alongside
	// the event page so the history view can display them without losing
	// pagination on automatic events.
	for _, m := range h.manual {
		if m.Mode != fault.ManualModeStandalone || m.EventID != "" {
			continue
		}
		if m.CreatedAtTs < f.FromTs || (f.ToTs > 0 && m.CreatedAtTs > f.ToTs) {
			continue
		}
		if f.Status == "open" || f.Status == "recovered" {
			continue
		}
		if f.Severity != "" {
			continue
		}
		if f.Category != "" && m.ActualCategory != f.Category {
			continue
		}
		if f.SiteID != "" && m.SiteID != f.SiteID {
			continue
		}
		if f.AgentID != "" && m.AgentID != f.AgentID {
			continue
		}
		if f.IP != "" && m.MinerIP != f.IP {
			continue
		}
		if f.Manual == "confirmed" && m.Disposition == fault.DispositionFalsePositive {
			continue
		}
		if f.Manual == "unconfirmed" {
			continue
		}
		if f.Manual == "false_positive" && m.Disposition != fault.DispositionFalsePositive {
			continue
		}
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{m.AgentID, m.SiteID, m.MinerIP, m.MinerMAC, m.Brand, m.Model, m.ActualCategory, m.Component, m.SymptomNote, m.Operator}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		res.StandaloneManuals = append(res.StandaloneManuals, m)
		if len(res.StandaloneManuals) >= 100 {
			break
		}
	}
	sort.SliceStable(res.StandaloneManuals, func(i, j int) bool {
		return res.StandaloneManuals[i].CreatedAtTs > res.StandaloneManuals[j].CreatedAtTs
	})
	return res
}

func normalizeFaultHistoryFilterWithDefault(f FaultHistoryFilter, now int64) FaultHistoryFilter {
	// Re-use normalizer while preserving an explicit "all range" (FromTs==0 &&
	// ToTs==now && Days<0 marker) set by ResolveFaultHistoryRange. Because
	// callers resolve ranges before calling here, only fill missing page/view.
	if f.Status == "" {
		f.Status = "all"
	}
	if f.Manual == "" {
		f.Manual = "any"
	}
	if f.View != "miners" {
		f.View = "events"
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.PageSize <= 0 {
		f.PageSize = 20
	}
	if f.PageSize > 100 {
		f.PageSize = 100
	}
	if f.ToTs <= 0 {
		f.ToTs = now
	}
	return f
}

func pageCount(total, pageSize int) int {
	if total <= 0 || pageSize <= 0 {
		return 0
	}
	return (total + pageSize - 1) / pageSize
}

func pageBounds(total, page, pageSize int) (int, int) {
	if total <= 0 || page <= 0 || pageSize <= 0 {
		return 0, 0
	}
	start := (page - 1) * pageSize
	if start >= total {
		return total, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return start, end
}

func aggregateFaultMiners(views []FaultEventView) []FaultMinerAgg {
	type acc struct {
		agg          FaultMinerAgg
		eventIDs     map[string]bool
		manualCounts map[string]int
		latestManual *fault.ManualRecord
		latestOut    *fault.Outcome
	}
	byKey := make(map[string]*acc)
	order := make([]string, 0)
	for _, v := range views {
		k := v.AgentID + "|" + v.MinerIP
		a := byKey[k]
		if a == nil {
			a = &acc{
				agg: FaultMinerAgg{
					AgentID: v.AgentID, SiteID: v.SiteID, MinerIP: v.MinerIP, MinerMAC: v.MinerMAC,
					Brand: v.Brand, Model: v.Model, FirstOpenedAtTs: v.OpenedAtTs,
				},
				eventIDs:     make(map[string]bool),
				manualCounts: make(map[string]int),
			}
			byKey[k] = a
			order = append(order, k)
		}
		if a.agg.SiteID == "" {
			a.agg.SiteID = v.SiteID
		}
		if a.agg.MinerMAC == "" {
			a.agg.MinerMAC = v.MinerMAC
		}
		if a.agg.Brand == "" {
			a.agg.Brand = v.Brand
		}
		if a.agg.Model == "" {
			a.agg.Model = v.Model
		}
		a.agg.EventCount++
		if v.Status == fault.EventStatusOpen {
			a.agg.OpenCount++
			a.agg.CurrentFault = true
		} else {
			a.agg.RecoveredCount++
		}
		if v.ManualCount > 0 {
			a.agg.ManualCount += v.ManualCount
		}
		if len(v.Outcomes) > 0 {
			a.agg.OutcomeCount += len(v.Outcomes)
		}
		for _, m := range v.Manuals {
			if m.Disposition == fault.DispositionFalsePositive {
				a.agg.FalsePositiveCount++
			} else {
				a.manualCounts[m.ActualCategory]++
			}
			if a.latestManual == nil || m.CreatedAtTs >= a.latestManual.CreatedAtTs {
				cp := m
				a.latestManual = &cp
			}
		}
		for _, o := range v.Outcomes {
			a.manualCounts[o.ActualCategory]++
			if a.latestOut == nil || o.RecordedAtTs >= a.latestOut.RecordedAtTs {
				cp := o
				a.latestOut = &cp
			}
		}
		if v.OpenedAtTs < a.agg.FirstOpenedAtTs || a.agg.FirstOpenedAtTs == 0 {
			a.agg.FirstOpenedAtTs = v.OpenedAtTs
		}
		if v.OpenedAtTs >= a.agg.LastOpenedAtTs {
			a.agg.LastOpenedAtTs = v.OpenedAtTs
			a.agg.LatestTitle = v.Title
			a.agg.LatestCode = v.Code
			a.agg.LatestCategory = v.Category
			a.agg.LatestSeverity = v.Severity
		}
	}
	out := make([]FaultMinerAgg, 0, len(order))
	for _, k := range order {
		a := byKey[k]
		if a.latestManual != nil {
			a.agg.LatestDisposition = a.latestManual.Disposition
			a.agg.LatestManualSummary = a.latestManual.SymptomNote
		}
		if a.latestOut != nil && a.latestManual == nil {
			a.agg.LatestDisposition = "confirmed"
		}
		bestCat, bestCount := "", 0
		for cat, c := range a.manualCounts {
			if c > bestCount || (c == bestCount && cat < bestCat) {
				bestCat, bestCount = cat, c
			}
		}
		a.agg.PrimaryManualCategory = bestCat
		out = append(out, a.agg)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].EventCount != out[j].EventCount {
			return out[i].EventCount > out[j].EventCount
		}
		if out[i].LastOpenedAtTs != out[j].LastOpenedAtTs {
			return out[i].LastOpenedAtTs > out[j].LastOpenedAtTs
		}
		if out[i].MinerIP != out[j].MinerIP {
			return out[i].MinerIP < out[j].MinerIP
		}
		return out[i].AgentID < out[j].AgentID
	})
	return out
}

// HistoryStats aggregates the diagnostic overview cards for the given range.
func (h *FaultHub) HistoryStats(fromTs, toTs, now int64) FaultHistoryStats {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	if toTs <= 0 {
		toTs = now
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	stats := FaultHistoryStats{
		SchemaVersion: "aerotunnel-server-fault-history-stats-v1", GeneratedAtTs: now,
		FromTs: fromTs, ToTs: toTs,
		RepeatMiners: []FaultRepeatMiner{}, CategoryDistribution: []FaultCategoryStat{},
	}
	if fromTs > 0 && toTs > fromTs {
		days := int((toTs - fromTs + 24*60*60*1000 - 1) / (24 * 60 * 60 * 1000))
		if days < 1 {
			days = 1
		}
		stats.RangeDays = days
	}
	manualsByEvent := make(map[string][]fault.ManualRecord)
	for _, m := range h.manual {
		if m.EventID != "" {
			manualsByEvent[m.EventID] = append(manualsByEvent[m.EventID], m)
		}
	}
	outcomesByMiner := make(map[string][]fault.Outcome)
	for _, o := range h.outcomes {
		k := o.AgentID + "|" + o.MinerIP
		outcomesByMiner[k] = append(outcomesByMiner[k], o)
	}
	inRange := func(ts int64) bool {
		if fromTs > 0 && ts < fromTs {
			return false
		}
		return ts <= toTs
	}
	// Events in range.
	eventsInRange := make([]FaultEventView, 0)
	for _, ev := range h.history {
		if !inRange(ev.OpenedAtTs) {
			continue
		}
		v := h.buildEventViewLocked(ev, now, manualsByEvent, outcomesByMiner)
		eventsInRange = append(eventsInRange, v)
		stats.TotalEvents++
		if ev.Status == fault.EventStatusOpen {
			stats.OpenEvents++
		} else {
			stats.RecoveredEvents++
		}
		if len(v.Manuals) == 0 && len(v.Outcomes) == 0 {
			stats.UnconfirmedEvents++
		}
	}
	// Manual records + outcomes in range: distribution.
	catCounts := make(map[string]int)
	confirmed := 0
	for _, m := range h.manual {
		if !inRange(m.CreatedAtTs) {
			continue
		}
		stats.ManualRecords++
		if m.Disposition == fault.DispositionFalsePositive {
			stats.FalsePositive++
			continue
		}
		confirmed++
		catCounts[m.ActualCategory]++
	}
	for _, o := range h.outcomes {
		if !inRange(o.RecordedAtTs) {
			continue
		}
		stats.OutcomeRecords++
		confirmed++
		catCounts[o.ActualCategory]++
	}
	stats.ManualConfirmed = confirmed
	stats.TotalManual = stats.ManualRecords + stats.OutcomeRecords
	if confirmed > 0 {
		cats := make([]string, 0, len(catCounts))
		for c := range catCounts {
			cats = append(cats, c)
		}
		sort.Strings(cats)
		for _, c := range cats {
			pct := float64(catCounts[c]) * 100 / float64(confirmed)
			stats.CategoryDistribution = append(stats.CategoryDistribution, FaultCategoryStat{Category: c, Count: catCounts[c], Percent: float64(int(pct*10+0.5)) / 10})
		}
		sort.SliceStable(stats.CategoryDistribution, func(i, j int) bool {
			if stats.CategoryDistribution[i].Count != stats.CategoryDistribution[j].Count {
				return stats.CategoryDistribution[i].Count > stats.CategoryDistribution[j].Count
			}
			return stats.CategoryDistribution[i].Category < stats.CategoryDistribution[j].Category
		})
	}
	// Repeat miners in range.
	repeatAggs := aggregateFaultMiners(eventsInRange)
	openCurrent := make(map[string]bool)
	for _, ev := range h.history {
		if ev.Status == fault.EventStatusOpen {
			openCurrent[ev.AgentID+"|"+ev.MinerIP] = true
		}
	}
	latestManualByMiner := make(map[string]fault.ManualRecord)
	manualCountByMiner := make(map[string]int)
	manualCatByMiner := make(map[string]map[string]int)
	for _, m := range h.manual {
		if !inRange(m.CreatedAtTs) || m.Disposition == fault.DispositionFalsePositive {
			continue
		}
		k := m.AgentID + "|" + m.MinerIP
		if cur, ok := latestManualByMiner[k]; !ok || m.CreatedAtTs >= cur.CreatedAtTs {
			latestManualByMiner[k] = m
		}
		manualCountByMiner[k]++
		if manualCatByMiner[k] == nil {
			manualCatByMiner[k] = make(map[string]int)
		}
		manualCatByMiner[k][m.ActualCategory]++
	}
	outcomeCountByMiner := make(map[string]int)
	outcomeCatByMiner := make(map[string]map[string]int)
	outcomeLatestMiner := make(map[string]fault.Outcome)
	for _, o := range h.outcomes {
		if !inRange(o.RecordedAtTs) {
			continue
		}
		k := o.AgentID + "|" + o.MinerIP
		outcomeCountByMiner[k]++
		if outcomeCatByMiner[k] == nil {
			outcomeCatByMiner[k] = make(map[string]int)
		}
		outcomeCatByMiner[k][o.ActualCategory]++
		if cur, ok := outcomeLatestMiner[k]; !ok || o.RecordedAtTs >= cur.RecordedAtTs {
			outcomeLatestMiner[k] = o
		}
	}
	for _, a := range repeatAggs {
		if a.EventCount < 2 {
			continue
		}
		k := a.AgentID + "|" + a.MinerIP
		rm := FaultRepeatMiner{
			AgentID: a.AgentID, SiteID: a.SiteID, MinerIP: a.MinerIP, MinerMAC: a.MinerMAC,
			Brand: a.Brand, Model: a.Model, EventCount: a.EventCount, OpenCount: a.OpenCount,
			ManualCount: manualCountByMiner[k], OutcomeCount: outcomeCountByMiner[k],
			LastOpenedAtTs: a.LastOpenedAtTs, CurrentFault: openCurrent[k], HighFrequency: a.EventCount >= 3,
		}
		if rm.CurrentFault {
			rm.OpenCount = a.OpenCount
		}
		bestCat, bestCount := "", 0
		consider := func(counts map[string]int) {
			for c, n := range counts {
				if n > bestCount || (n == bestCount && c < bestCat) {
					bestCat, bestCount = c, n
				}
			}
		}
		consider(manualCatByMiner[k])
		consider(outcomeCatByMiner[k])
		rm.PrimaryManualCategory = bestCat
		if lm, ok := latestManualByMiner[k]; ok {
			rm.PrimaryManualSummary = lm.Component
			if rm.PrimaryManualSummary == "" {
				rm.PrimaryManualSummary = lm.SymptomNote
			}
			rm.LatestDisposition = lm.Disposition
		}
		if lo, ok := outcomeLatestMiner[k]; ok {
			if rm.LatestDisposition == "" {
				rm.LatestDisposition = "confirmed"
			}
			if rm.PrimaryManualCategory == "" {
				rm.PrimaryManualCategory = lo.ActualCategory
			}
		}
		if rm.HighFrequency {
			stats.HighFrequencyMiners++
		}
		stats.RepeatMiners = append(stats.RepeatMiners, rm)
	}
	sort.SliceStable(stats.RepeatMiners, func(i, j int) bool {
		if stats.RepeatMiners[i].EventCount != stats.RepeatMiners[j].EventCount {
			return stats.RepeatMiners[i].EventCount > stats.RepeatMiners[j].EventCount
		}
		if stats.RepeatMiners[i].LastOpenedAtTs != stats.RepeatMiners[j].LastOpenedAtTs {
			return stats.RepeatMiners[i].LastOpenedAtTs > stats.RepeatMiners[j].LastOpenedAtTs
		}
		return stats.RepeatMiners[i].MinerIP < stats.RepeatMiners[j].MinerIP
	})
	if len(stats.RepeatMiners) > 10 {
		stats.RepeatMiners = stats.RepeatMiners[:10]
	}
	return stats
}

func csvSafeCell(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if s != "" {
		switch s[0] {
		case '=', '+', '-', '@', '\t':
			return "'" + s
		}
	}
	return s
}

func formatFaultTime(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.UnixMilli(ts).Format("2006-01-02 15:04:05")
}

func faultCsvJoinEvidence(items []fault.EvidenceItem) string {
	parts := make([]string, 0, len(items))
	for _, e := range items {
		p := e.Field
		if e.Value != "" {
			if p != "" {
				p += "="
			}
			p += e.Value
		}
		if e.Source != "" {
			p += "(" + e.Source + ")"
		}
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "; ")
}

// HistoryCSV exports filtered history events with linked manual records and
// client outcomes as an Excel-friendly UTF-8 CSV.
func (h *FaultHub) HistoryCSV(f FaultHistoryFilter, now int64) ([]byte, error) {
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	f = normalizeFaultHistoryFilterWithDefault(f, now)
	f.Page = 1
	f.PageSize = 1 // pagination ignored below; build full list manually
	h.mu.RLock()
	defer h.mu.RUnlock()
	manualsByEvent := make(map[string][]fault.ManualRecord)
	for _, m := range h.manual {
		if m.EventID != "" {
			manualsByEvent[m.EventID] = append(manualsByEvent[m.EventID], m)
		}
	}
	outcomesByMiner := make(map[string][]fault.Outcome)
	for _, o := range h.outcomes {
		k := o.AgentID + "|" + o.MinerIP
		outcomesByMiner[k] = append(outcomesByMiner[k], o)
	}
	q := strings.ToLower(strings.TrimSpace(f.Q))
	// Include standalone manual records that have no linked event as rows of
	// their own so independent inspection entries are never lost in exports.
	type row struct {
		opened int64
		event  *FaultEventView
		manual *fault.ManualRecord
	}
	rows := make([]row, 0)
	for _, ev := range h.history {
		v := h.buildEventViewLocked(ev, now, manualsByEvent, outcomesByMiner)
		if !faultEventMatchesQuery(v, f, q) {
			continue
		}
		if len(v.Manuals) == 0 {
			cp := v
			rows = append(rows, row{opened: ev.OpenedAtTs, event: &cp})
			continue
		}
		for i := range v.Manuals {
			cp := v
			m := v.Manuals[i]
			cp.Manuals = []fault.ManualRecord{m}
			rows = append(rows, row{opened: ev.OpenedAtTs, event: &cp, manual: &m})
		}
	}
	// Standalone manual records within range.
	for i := range h.manual {
		m := h.manual[i]
		if m.Mode != fault.ManualModeStandalone || m.EventID != "" {
			continue
		}
		if m.CreatedAtTs < f.FromTs || (f.ToTs > 0 && m.CreatedAtTs > f.ToTs) {
			continue
		}
		match := true
		if f.SiteID != "" && m.SiteID != f.SiteID {
			match = false
		}
		if f.IP != "" && m.MinerIP != f.IP {
			match = false
		}
		if f.Category != "" && m.ActualCategory != f.Category {
			match = false
		}
		if f.Manual == "confirmed" && m.Disposition == fault.DispositionFalsePositive {
			match = false
		}
		if f.Manual == "unconfirmed" {
			match = false
		}
		if f.Manual == "false_positive" && m.Disposition != fault.DispositionFalsePositive {
			match = false
		}
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{m.AgentID, m.MinerIP, m.MinerMAC, m.Brand, m.Model, m.ActualCategory, m.Component, m.SymptomNote, m.Operator}, " "))
			if !strings.Contains(hay, q) {
				match = false
			}
		}
		if match {
			cp := m
			rows = append(rows, row{opened: m.CreatedAtTs, manual: &cp})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].opened > rows[j].opened })
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"事件ID", "状态", "出现时间", "恢复时间", "持续毫秒", "站点", "代理ID", "矿机IP", "MAC", "品牌", "型号",
		"故障键", "代码", "规则ID", "自动分类", "严重度", "置信度", "标题", "摘要", "原始码", "线索", "遥测摘要",
		"人工模式", "实际分类", "部件", "现象备注", "处置结果", "操作人", "记录来源", "人工记录时间", "客户端回填分类", "客户端回填时间",
	})
	for _, r := range rows {
		var ev fault.Event
		if r.event != nil {
			ev = r.event.Event
		}
		clues := ""
		if r.event != nil {
			clues = faultCsvJoinEvidence(r.event.Clues)
		}
		factsParts := make([]string, 0, len(ev.Facts))
		for _, fct := range ev.Facts {
			factsParts = append(factsParts, strings.TrimSpace(fct.Label+"="+fct.Value))
		}
		mode, cat, component, note, disp, operator, source, createdAt := "", "", "", "", "", "", "", ""
		if r.manual != nil {
			mode, cat, component, note, disp, operator, source = r.manual.Mode, r.manual.ActualCategory, r.manual.Component, r.manual.SymptomNote, r.manual.Disposition, r.manual.Operator, r.manual.Source
			createdAt = formatFaultTime(r.manual.CreatedAtTs)
		}
		outCat, outTime := "", ""
		if r.event != nil {
			latest := r.event.LastOutcome
			if latest == nil && len(r.event.Outcomes) > 0 {
				cp := r.event.Outcomes[len(r.event.Outcomes)-1]
				latest = &cp
			}
			if latest != nil {
				outCat = latest.ActualCategory
				outTime = formatFaultTime(latest.RecordedAtTs)
			}
		}
		rec := []string{
			ev.ID, ev.Status, formatFaultTime(ev.OpenedAtTs), formatFaultTime(ev.RecoveredAtTs), strconv.FormatInt(ev.DurationMs, 10),
			ev.SiteID, ev.AgentID, ev.MinerIP, ev.MinerMAC, ev.Brand, ev.Model, ev.FaultKey, ev.Code, ev.RuleID, ev.Category,
			ev.Severity, ev.Confidence, ev.Title, ev.Summary, ev.RawCode, clues, strings.Join(factsParts, "; "),
			mode, cat, component, note, disp, operator, source, createdAt, outCat, outTime,
		}
		for i := range rec {
			rec[i] = csvSafeCell(rec[i])
		}
		_ = cw.Write(rec)
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, fmt.Errorf("生成故障历史 CSV 失败: %w", err)
	}
	return buf.Bytes(), nil
}
