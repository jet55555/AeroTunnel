package server

import (
	"bytes"
	"encoding/json"
	"net"
	"sort"
	"strings"

	"aerotunnel/internal/fleetcontrol"
)

type fleetOverviewSummary struct {
	Sites            int     `json:"sites"`
	Agents           int     `json:"agents"`
	OnlineAgents     int     `json:"online_agents"`
	RevokedAgents    int     `json:"revoked_agents"`
	Miners           int     `json:"miners"`
	OnlineMiners     int     `json:"online_miners"`
	ActiveOperations int     `json:"active_operations"`
	Finished24h      int     `json:"finished_24h"`
	Succeeded24h     int     `json:"succeeded_24h"`
	SuccessRate      float64 `json:"success_rate"`
}

type fleetControlOverview struct {
	SchemaVersion string               `json:"schema_version"`
	NowTs         int64                `json:"now_ts"`
	Summary       fleetOverviewSummary `json:"summary"`
	Agents        []fleetAgentView     `json:"agents"`
}

type fleetAgentView struct {
	AgentID           string                             `json:"agent_id"`
	SiteID            string                             `json:"site_id"`
	SiteName          string                             `json:"site_name"`
	Name              string                             `json:"name"`
	Version           string                             `json:"version,omitempty"`
	Online            bool                               `json:"online"`
	Revoked           bool                               `json:"revoked"`
	Capabilities      []string                           `json:"capabilities"`
	PoolTemplates     []fleetcontrol.PoolTemplateSummary `json:"pool_templates,omitempty"`
	EnrolledAtTs      int64                              `json:"enrolled_at_ts"`
	LastSeenAtTs      int64                              `json:"last_seen_at_ts,omitempty"`
	LastInventoryAtTs int64                              `json:"last_inventory_at_ts,omitempty"`
	MinerCount        int                                `json:"miner_count"`
	WritableCount     int                                `json:"writable_count"`
	ActiveOperationID string                             `json:"active_operation_id,omitempty"`
}

type fleetMinerView struct {
	fleetcontrol.InventoryMiner
	AgentID      string `json:"agent_id"`
	SiteID       string `json:"site_id"`
	SiteName     string `json:"site_name"`
	AgentName    string `json:"agent_name"`
	AgentOnline  bool   `json:"agent_online"`
	AgentRevoked bool   `json:"agent_revoked"`
	ReportedAtTs int64  `json:"reported_at_ts"`
	Stale        bool   `json:"stale"`
}

type fleetOperationView struct {
	ID                   string                         `json:"id"`
	Action               string                         `json:"action"`
	AgentID              string                         `json:"agent_id"`
	SiteID               string                         `json:"site_id"`
	AgentName            string                         `json:"agent_name"`
	SiteName             string                         `json:"site_name"`
	Targets              []string                       `json:"targets"`
	Params               json.RawMessage                `json:"params,omitempty"`
	ParamsPreview        json.RawMessage                `json:"params_preview,omitempty"`
	State                string                         `json:"state"`
	Risk                 string                         `json:"risk"`
	ConfirmationRequired bool                           `json:"confirmation_required"`
	ConfirmationPhrase   string                         `json:"confirmation_phrase,omitempty"`
	AcknowledgeRisk      bool                           `json:"acknowledge_risk,omitempty"`
	ConfirmedAtTs        int64                          `json:"confirmed_at_ts,omitempty"`
	Summary              fleetcontrol.OperationSummary  `json:"summary"`
	Results              []fleetcontrol.OperationResult `json:"results,omitempty"`
	CreatedBy            string                         `json:"created_by"`
	CreatedAtTs          int64                          `json:"created_at_ts"`
	ExpiresAtTs          int64                          `json:"expires_at_ts"`
	DispatchedAtTs       int64                          `json:"dispatched_at_ts,omitempty"`
	StartedAtTs          int64                          `json:"started_at_ts,omitempty"`
	EndedAtTs            int64                          `json:"ended_at_ts,omitempty"`
	UpdatedAtTs          int64                          `json:"updated_at_ts,omitempty"`
	DeliveryAttempts     int                            `json:"delivery_attempts,omitempty"`
	ErrorCode            string                         `json:"error_code,omitempty"`
	Error                string                         `json:"error,omitempty"`
}

func (h *FleetControlHub) agentViewLocked(a *fleetAgent, now int64) fleetAgentView {
	v := fleetAgentView{
		AgentID: a.AgentID, SiteID: a.SiteID, Name: a.Name, Version: a.ClientVersion,
		Online: h.agentOnlineLocked(a, now), Revoked: a.RevokedAtTs != 0,
		Capabilities:  append([]string(nil), a.Capabilities...),
		PoolTemplates: append([]fleetcontrol.PoolTemplateSummary(nil), a.PoolTemplates...),
		EnrolledAtTs:  a.EnrolledAtTs, LastSeenAtTs: a.LastSeenAtTs, LastInventoryAtTs: a.LastInventoryAtTs,
	}
	if site := h.sites[a.SiteID]; site != nil {
		v.SiteName = site.Name
	}
	if inv := h.inventories[a.AgentID]; inv != nil {
		v.MinerCount = len(inv.Snapshot.Miners)
		for _, m := range inv.Snapshot.Miners {
			if m.CanWrite {
				v.WritableCount++
			}
		}
	}
	if op := h.activeOperationLocked(a.AgentID); op != nil {
		v.ActiveOperationID = op.ID
	}
	return v
}

func (h *FleetControlHub) Overview(now int64) (fleetControlOverview, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.flushSweepLocked(now); err != nil {
		return fleetControlOverview{}, fleetErr(503, "persist_failed", err.Error())
	}
	ov := fleetControlOverview{SchemaVersion: "aerotunnel-fleet-control-overview-v1", NowTs: now}
	sum := &ov.Summary
	sum.Sites = len(h.sites)
	sum.Agents = len(h.agents)
	cutoff24 := now - 24*3600*1000
	for _, id := range h.sortedAgentIDsLocked() {
		a := h.agents[id]
		v := h.agentViewLocked(a, now)
		ov.Agents = append(ov.Agents, v)
		if v.Online {
			sum.OnlineAgents++
		}
		if v.Revoked {
			sum.RevokedAgents++
		}
		if inv := h.inventories[a.AgentID]; inv != nil {
			sum.Miners += len(inv.Snapshot.Miners)
			if v.Online {
				for _, m := range inv.Snapshot.Miners {
					if m.Status == "online" {
						sum.OnlineMiners++
					}
				}
			}
		}
	}
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op == nil {
			continue
		}
		if fleetcontrol.IsActiveState(op.State) {
			sum.ActiveOperations++
		}
		if op.EndedAtTs >= cutoff24 {
			switch op.State {
			case fleetcontrol.StateSucceeded, fleetcontrol.StatePartial, fleetcontrol.StateFailed:
				sum.Finished24h++
				if op.State == fleetcontrol.StateSucceeded {
					sum.Succeeded24h++
				}
			}
		}
	}
	if sum.Finished24h > 0 {
		sum.SuccessRate = float64(sum.Succeeded24h) / float64(sum.Finished24h)
	}
	return ov, nil
}

func (h *FleetControlHub) ListAgents(now int64) ([]fleetAgentView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, fleetErr(503, "persist_failed", err.Error())
	}
	out := make([]fleetAgentView, 0, len(h.agents))
	for _, id := range h.sortedAgentIDsLocked() {
		out = append(out, h.agentViewLocked(h.agents[id], now))
	}
	return out, nil
}

type fleetMinerQuery struct {
	Site        string
	Agent       string
	Search      string
	Status      string
	Writable    string
	Sort        string
	Order       string
	PinMismatch bool
	Page        int
	PageSize    int
}

func statusRank(m fleetcontrol.InventoryMiner) int {
	switch m.Status {
	case "error":
		return 0
	case "warn":
		return 1
	default:
		if m.PowerMode == "sleep" || m.PowerMode == "sleeping" {
			return 2
		}
		if m.Status == "online" {
			return 3
		}
		return 4
	}
}

// minerTierRank mirrors the UI grouping so abnormal miners across all sites
// stay pinned at the top of the first page, regardless of the selected sort.
// When pinMismatch is enabled, a fourth tier groups miners whose primary
// worker suffix does not match their IP between warnings and healthy miners.
func minerTierRank(v fleetMinerView, pinMismatch bool) int {
	if v.HashrateGHS <= 0 {
		return 0 // 0 算力
	}
	st := strings.ToLower(strings.TrimSpace(v.Status))
	if st == "error" || st == "warn" || st == "offline" || v.Stale {
		return 1 // 异常 / 告警
	}
	if pinMismatch && v.WorkerIPMismatch {
		return 2 // IP 与矿工后缀不一致
	}
	if pinMismatch {
		return 3 // 运行正常
	}
	return 2 // 运行正常
}

func foldLower(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func minerTempValue(m fleetcontrol.InventoryMiner) float64 {
	if m.TempChipMax > 0 {
		return m.TempChipMax
	}
	if m.TempChipAvg > 0 {
		return m.TempChipAvg
	}
	if m.TempBoardMax > 0 {
		return m.TempBoardMax
	}
	return 0
}

func minerChainsRatio(m fleetcontrol.InventoryMiner) float64 {
	if m.ChainsTotal <= 0 {
		return -1
	}
	return float64(m.ChainsAlive) / float64(m.ChainsTotal)
}

func minerPoolUser(m fleetcontrol.InventoryMiner) string {
	if m.Pool == nil {
		return ""
	}
	return foldLower(m.Pool.WorkerTemplate)
}

func minerPoolURL(m fleetcontrol.InventoryMiner) string {
	if m.Pool == nil {
		return ""
	}
	return foldLower(m.Pool.URL)
}

func ipSortKey(s string) []byte {
	if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
		return ip.To4()
	}
	return []byte{255, 255, 255, 255}
}

func (h *FleetControlHub) ListMiners(q fleetMinerQuery, now int64) ([]fleetMinerView, int, int, int) {
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.PageSize <= 0 {
		q.PageSize = 50
	}
	if q.PageSize > 500 {
		q.PageSize = 500
	}
	q.Search = strings.ToLower(strings.TrimSpace(q.Search))
	q.Status = strings.ToLower(strings.TrimSpace(q.Status))
	q.Writable = strings.ToLower(strings.TrimSpace(q.Writable))
	q.Sort = strings.ToLower(strings.TrimSpace(q.Sort))
	q.Order = strings.ToLower(strings.TrimSpace(q.Order))
	if q.Sort == "" {
		q.Sort = "ip"
	}
	if q.Sort == "hash" {
		q.Sort = "hashrate"
	}
	if q.Sort == "brand" {
		q.Sort = "model"
	}
	if q.Order != "desc" {
		q.Order = "asc"
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var list []fleetMinerView
	for _, id := range h.sortedAgentIDsLocked() {
		a := h.agents[id]
		inv := h.inventories[id]
		if inv == nil {
			continue
		}
		av := h.agentViewLocked(a, now)
		for _, m := range inv.Snapshot.Miners {
			if q.Site != "" && a.SiteID != q.Site {
				continue
			}
			if q.Agent != "" && a.AgentID != q.Agent {
				continue
			}
			if q.Status != "" {
				if q.Status == "ip_mismatch" || q.Status == "ipmismatch" || q.Status == "mismatch" {
					if !m.WorkerIPMismatch {
						continue
					}
				} else if strings.ToLower(m.Status) != q.Status {
					continue
				}
			}
			if q.Writable == "true" || q.Writable == "1" {
				if !m.CanWrite {
					continue
				}
			} else if q.Writable == "false" || q.Writable == "0" {
				if m.CanWrite {
					continue
				}
			}
			if q.Search != "" {
				hay := strings.ToLower(strings.Join([]string{m.IP, m.MAC, m.Brand, m.Model, m.Firmware, m.Tag, av.Name, av.SiteName}, " "))
				if !strings.Contains(hay, q.Search) {
					continue
				}
			}
			list = append(list, fleetMinerView{
				InventoryMiner: m, AgentID: a.AgentID, SiteID: a.SiteID,
				SiteName: av.SiteName, AgentName: av.Name, AgentOnline: av.Online, AgentRevoked: av.Revoked,
				ReportedAtTs: inv.ReportedAtTs, Stale: !av.Online || now-inv.ReportedAtTs > 2*60*1000,
			})
		}
	}
	less := func(i, j int) bool {
		a, b := list[i], list[j]
		switch q.Sort {
		case "agent":
			if a.AgentName != b.AgentName {
				return a.AgentName < b.AgentName
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "status":
			ra, rb := statusRank(a.InventoryMiner), statusRank(b.InventoryMiner)
			if ra != rb {
				return ra < rb
			}
			if a.HashrateGHS != b.HashrateGHS {
				return a.HashrateGHS > b.HashrateGHS
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "hashrate":
			if a.HashrateGHS != b.HashrateGHS {
				return a.HashrateGHS < b.HashrateGHS
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "model":
			am := foldLower(a.Brand + " " + a.Model)
			bm := foldLower(b.Brand + " " + b.Model)
			if am != bm {
				return am < bm
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "avg_hash":
			if a.HashrateAvgGHS != b.HashrateAvgGHS {
				return a.HashrateAvgGHS < b.HashrateAvgGHS
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "chains":
			ar, br := minerChainsRatio(a.InventoryMiner), minerChainsRatio(b.InventoryMiner)
			if ar != br {
				return ar < br
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "temp":
			at, bt := minerTempValue(a.InventoryMiner), minerTempValue(b.InventoryMiner)
			if at != bt {
				return at < bt
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "power":
			if a.PowerWatts != b.PowerWatts {
				return a.PowerWatts < b.PowerWatts
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "pool_user":
			au, bu := minerPoolUser(a.InventoryMiner), minerPoolUser(b.InventoryMiner)
			if au != bu {
				return au < bu
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "pool_url":
			au, bu := minerPoolURL(a.InventoryMiner), minerPoolURL(b.InventoryMiner)
			if au != bu {
				return au < bu
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "uptime":
			if a.UptimeSec != b.UptimeSec {
				return a.UptimeSec < b.UptimeSec
			}
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		case "updated":
			ta, tb := a.LastSuccessTs, b.LastSuccessTs
			if ta == 0 {
				ta = a.UpdatedAtTs
			}
			if tb == 0 {
				tb = b.UpdatedAtTs
			}
			return ta < tb
		default:
			return bytes.Compare(ipSortKey(a.IP), ipSortKey(b.IP)) < 0
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		ti, tj := minerTierRank(list[i], q.PinMismatch), minerTierRank(list[j], q.PinMismatch)
		if ti != tj {
			return ti < tj
		}
		if q.Order == "desc" {
			return less(j, i)
		}
		return less(i, j)
	})
	total := len(list)
	start := (q.Page - 1) * q.PageSize
	if start > total {
		start = total
	}
	end := start + q.PageSize
	if end > total {
		end = total
	}
	return list[start:end], total, q.Page, q.PageSize
}

func (h *FleetControlHub) operationViewLocked(op *fleetOperation) fleetOperationView {
	v := fleetOperationView{
		ID: op.ID, Action: op.Action, AgentID: op.AgentID, SiteID: op.SiteID,
		Targets: append([]string(nil), op.Targets...), State: op.State, Summary: op.Summary,
		Params: fleetcontrol.ClonePayload(op.Params), Risk: fleetcontrol.RiskForAction(op.Action),
		ParamsPreview:        fleetcontrol.ClonePayload(op.ParamsPreview),
		ConfirmationRequired: fleetcontrol.RequiresConfirmation(op.Action),
		ConfirmationPhrase:   fleetcontrol.ConfirmationPhrase(op.Action, len(op.Targets)),
		AcknowledgeRisk:      fleetcontrol.RequiresRiskAck(op.Action), ConfirmedAtTs: op.ConfirmedAtTs,
		Results:   append([]fleetcontrol.OperationResult(nil), op.Results...),
		CreatedBy: op.CreatedBy, CreatedAtTs: op.CreatedAtTs, ExpiresAtTs: op.ExpiresAtTs,
		DispatchedAtTs: op.DispatchedAtTs, StartedAtTs: op.StartedAtTs, EndedAtTs: op.EndedAtTs,
		UpdatedAtTs: op.UpdatedAtTs, DeliveryAttempts: op.DeliveryAttempts,
		ErrorCode: op.ErrorCode, Error: op.Error,
	}
	if a := h.agents[op.AgentID]; a != nil {
		v.AgentName = a.Name
	}
	if s := h.sites[op.SiteID]; s != nil {
		v.SiteName = s.Name
	}
	return v
}

func (h *FleetControlHub) ListOperations(state, agentID string, now int64) ([]fleetOperationView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, fleetErr(503, "persist_failed", err.Error())
	}
	state = strings.TrimSpace(state)
	agentID = strings.TrimSpace(agentID)
	out := make([]fleetOperationView, 0)
	for i := len(h.opOrder) - 1; i >= 0; i-- {
		op := h.operations[h.opOrder[i]]
		if op == nil {
			continue
		}
		if state != "" && op.State != state {
			continue
		}
		if agentID != "" && op.AgentID != agentID {
			continue
		}
		out = append(out, h.operationViewLocked(op))
	}
	return out, nil
}

func (h *FleetControlHub) GetOperation(id string, now int64) (*fleetOperationView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, fleetErr(503, "persist_failed", err.Error())
	}
	op := h.operations[strings.TrimSpace(id)]
	if op == nil {
		return nil, fleetErr(404, "operation_not_found", "未找到该任务")
	}
	v := h.operationViewLocked(op)
	return &v, nil
}

func (h *FleetControlHub) ListAudit(limit int, now int64) ([]fleetAuditEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.flushSweepLocked(now); err != nil {
		return nil, fleetErr(503, "persist_failed", err.Error())
	}
	// Return newest first without exposing any mutable backing array.
	n := len(h.events)
	count := limit
	if count > n {
		count = n
	}
	out := make([]fleetAuditEvent, 0, count)
	for i := n - 1; i >= 0 && len(out) < count; i-- {
		out = append(out, h.events[i])
	}
	return out, nil
}
