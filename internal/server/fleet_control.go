package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/license"
)

const (
	fleetStateSchema     = "aerotunnel-fleet-control-state-v1"
	fleetInventorySchema = "aerotunnel-fleet-control-inventory-v1"
	fleetJournalSchema   = "aerotunnel-fleet-control-journal-v1"
	fleetMaxAuditEvents  = 5000
	fleetEventRetention  = 90 * 24 * time.Hour
)

type fleetSite struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	CreatedAtTs int64  `json:"created_at_ts"`
}

type fleetAgent struct {
	AgentID           string                             `json:"agent_id"`
	SiteID            string                             `json:"site_id"`
	Name              string                             `json:"name"`
	ClientVersion     string                             `json:"client_version,omitempty"`
	PublicKey         string                             `json:"public_key"`
	Capabilities      []string                           `json:"capabilities,omitempty"`
	PoolTemplates     []fleetcontrol.PoolTemplateSummary `json:"pool_templates,omitempty"`
	EnrolledAtTs      int64                              `json:"enrolled_at_ts"`
	LastSeenAtTs      int64                              `json:"last_seen_at_ts,omitempty"`
	LastInventoryAtTs int64                              `json:"last_inventory_at_ts,omitempty"`
	InventoryDigest   string                             `json:"inventory_digest,omitempty"`
	RevokedAtTs       int64                              `json:"revoked_at_ts,omitempty"`
	RevokedReason     string                             `json:"revoked_reason,omitempty"`
}

type fleetEnrollmentToken struct {
	Hash        string `json:"hash"`
	SiteID      string `json:"site_id"`
	CreatedAtTs int64  `json:"created_at_ts"`
	ExpiresAtTs int64  `json:"expires_at_ts"`
	UsedAtTs    int64  `json:"used_at_ts,omitempty"`
}

type fleetInventory struct {
	AgentID      string                         `json:"agent_id"`
	ReportedAtTs int64                          `json:"reported_at_ts"`
	Digest       string                         `json:"digest"`
	Snapshot     fleetcontrol.InventorySnapshot `json:"snapshot"`
}

type fleetOperation struct {
	ID               string                         `json:"id"`
	IdempotencyKey   string                         `json:"idempotency_key,omitempty"`
	Action           string                         `json:"action"`
	AgentID          string                         `json:"agent_id"`
	SiteID           string                         `json:"site_id"`
	Targets          []string                       `json:"targets"`
	Params           json.RawMessage                `json:"params,omitempty"`
	SealedParams     string                         `json:"sealed_params,omitempty"`
	ParamsPreview    json.RawMessage                `json:"params_preview,omitempty"`
	RequestDigest    string                         `json:"request_digest,omitempty"`
	State            string                         `json:"state"`
	Summary          fleetcontrol.OperationSummary  `json:"summary"`
	Results          []fleetcontrol.OperationResult `json:"results,omitempty"`
	CreatedBy        string                         `json:"created_by"`
	CreatedAtTs      int64                          `json:"created_at_ts"`
	ExpiresAtTs      int64                          `json:"expires_at_ts"`
	ConfirmedAtTs    int64                          `json:"confirmed_at_ts,omitempty"`
	DispatchedAtTs   int64                          `json:"dispatched_at_ts,omitempty"`
	LastDeliveryAtTs int64                          `json:"last_delivery_at_ts,omitempty"`
	StartedAtTs      int64                          `json:"started_at_ts,omitempty"`
	EndedAtTs        int64                          `json:"ended_at_ts,omitempty"`
	UpdatedAtTs      int64                          `json:"updated_at_ts,omitempty"`
	DeliveryAttempts int                            `json:"delivery_attempts,omitempty"`
	ErrorCode        string                         `json:"error_code,omitempty"`
	Error            string                         `json:"error,omitempty"`
}

type fleetAuditEvent struct {
	ID          string `json:"id"`
	Ts          int64  `json:"ts"`
	Actor       string `json:"actor"`
	Kind        string `json:"kind"`
	SiteID      string `json:"site_id,omitempty"`
	AgentID     string `json:"agent_id,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	Outcome     string `json:"outcome,omitempty"`
	Message     string `json:"message,omitempty"`
}

type fleetJournalEntry struct {
	SchemaVersion string           `json:"schema_version"`
	Kind          string           `json:"kind"`
	Operation     *fleetOperation  `json:"operation,omitempty"`
	Event         *fleetAuditEvent `json:"event,omitempty"`
}

// FleetControlHub is the server-side authority for agent enrollment,
// signature-challenged control exchanges, inventory, refresh operations and
// audit records. It never talks to miners directly and never stores agent
// private keys or enrollment token plaintext.
type FleetControlHub struct {
	mu         sync.Mutex
	licenseMu  sync.RWMutex
	licenseMgr *license.Manager
	nowFn      func() time.Time
	storeDir   string
	serverID   string
	serverPub  ed25519.PublicKey
	serverPrv  ed25519.PrivateKey

	sites                    map[string]*fleetSite
	agents                   map[string]*fleetAgent
	tokens                   map[string]*fleetEnrollmentToken
	inventories              map[string]*fleetInventory
	operations               map[string]*fleetOperation
	opOrder                  []string
	events                   []fleetAuditEvent
	journalLines             int
	networkEnabled           bool
	maintenanceWindowEnabled bool
	maintenanceStartMin      int
	maintenanceEndMin        int
}

func (h *FleetControlHub) SetNetworkControlEnabled(enabled bool) {
	h.mu.Lock()
	h.networkEnabled = enabled
	h.mu.Unlock()
}

func (h *FleetControlHub) NetworkControlEnabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.networkEnabled
}

// SetMaintenanceWindow configures an optional server-local recurring window in
// which medium/high-risk manual actions may be created or confirmed. It never
// schedules or retries operations by itself.
func (h *FleetControlHub) SetMaintenanceWindow(enabled bool, start, end string) error {
	startMin, endMin := 0, 0
	if enabled {
		start = strings.TrimSpace(start)
		end = strings.TrimSpace(end)
		if start == "" || end == "" {
			return fmt.Errorf("维护窗口启用的开始与结束时间不能为空")
		}
		st, err := time.Parse("15:04", start)
		if err != nil {
			return fmt.Errorf("维护窗口开始时间格式应为 HH:MM")
		}
		et, err := time.Parse("15:04", end)
		if err != nil {
			return fmt.Errorf("维护窗口结束时间格式应为 HH:MM")
		}
		startMin = st.Hour()*60 + st.Minute()
		endMin = et.Hour()*60 + et.Minute()
		if startMin == endMin {
			return fmt.Errorf("维护窗口开始与结束时间不能相同")
		}
	}
	h.mu.Lock()
	h.maintenanceWindowEnabled = enabled
	h.maintenanceStartMin = startMin
	h.maintenanceEndMin = endMin
	h.mu.Unlock()
	return nil
}

func (h *FleetControlHub) maintenanceWindowAllowsLocked(now int64) bool {
	if !h.maintenanceWindowEnabled {
		return true
	}
	t := time.UnixMilli(now).Local()
	minutes := t.Hour()*60 + t.Minute()
	if h.maintenanceStartMin < h.maintenanceEndMin {
		return minutes >= h.maintenanceStartMin && minutes < h.maintenanceEndMin
	}
	// Overnight maintenance windows wrap across local midnight.
	return minutes >= h.maintenanceStartMin || minutes < h.maintenanceEndMin
}

// MaintenanceWindowActive reports whether the shared server maintenance window
// allows operations at the given Unix millisecond timestamp. It is a read-only
// helper for other control planes (Windows GPU control) and does not alter any
// ASIC fleet-control behavior.
func (h *FleetControlHub) MaintenanceWindowActive(nowMs int64) bool {
	if h == nil {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.maintenanceWindowAllowsLocked(nowMs)
}

func (h *FleetControlHub) maintenanceWindowSnapshotLocked() (bool, string, string) {
	format := func(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }
	return h.maintenanceWindowEnabled, format(h.maintenanceStartMin), format(h.maintenanceEndMin)
}

// AuditSettingsChange records security-setting changes without including
// credentials or operation payloads. It intentionally does not change any
// setting; callers update configuration first and then append this event.
func (h *FleetControlHub) AuditSettingsChange(actor, message string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.nowMs()
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{ID: evID, Ts: now, Actor: actor, Kind: "settings_changed", Message: fleetcontrol.CleanText(message, fleetcontrol.MaxTextRunes)}
	if err := h.appendJournalEntriesLocked(eventEntry(ev)); err != nil {
		return err
	}
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return nil
}

func NewFleetControlHub() *FleetControlHub {
	return &FleetControlHub{
		nowFn:       time.Now,
		sites:       make(map[string]*fleetSite),
		agents:      make(map[string]*fleetAgent),
		tokens:      make(map[string]*fleetEnrollmentToken),
		inventories: make(map[string]*fleetInventory),
		operations:  make(map[string]*fleetOperation),
	}
}

func (h *FleetControlHub) nowMs() int64 {
	if h != nil && h.nowFn != nil {
		return h.nowFn().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (h *FleetControlHub) agentOnlineLocked(a *fleetAgent, now int64) bool {
	return a != nil && a.RevokedAtTs == 0 && a.LastSeenAtTs > 0 && now-a.LastSeenAtTs <= fleetcontrol.OfflineAfterMs
}

func (h *FleetControlHub) sortedSiteIDsLocked() []string {
	ids := make([]string, 0, len(h.sites))
	for id := range h.sites {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (h *FleetControlHub) sortedAgentIDsLocked() []string {
	ids := make([]string, 0, len(h.agents))
	for id := range h.agents {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := h.agents[ids[i]], h.agents[ids[j]]
		if a.EnrolledAtTs != b.EnrolledAtTs {
			return a.EnrolledAtTs < b.EnrolledAtTs
		}
		return ids[i] < ids[j]
	})
	return ids
}

func (h *FleetControlHub) appendEventLocked(e fleetAuditEvent) ([]fleetJournalEntry, error) {
	if e.ID == "" {
		id, err := fleetcontrol.NewRandomID("ev_", 8)
		if err != nil {
			return nil, err
		}
		e.ID = id
	}
	if e.Ts == 0 {
		e.Ts = h.nowMs()
	}
	e.Message = fleetcontrol.CleanText(e.Message, 240)
	h.events = append(h.events, e)
	h.trimHistoryLocked(e.Ts)
	return []fleetJournalEntry{{SchemaVersion: fleetJournalSchema, Kind: "event", Event: &e}}, nil
}

func (h *FleetControlHub) trimHistoryLocked(now int64) {
	if len(h.events) > fleetMaxAuditEvents {
		h.events = append([]fleetAuditEvent(nil), h.events[len(h.events)-fleetMaxAuditEvents:]...)
	}
	cutoff := now - fleetEventRetention.Milliseconds()
	if cutoff > 0 && len(h.events) > 0 {
		first := 0
		for first < len(h.events) && h.events[first].Ts < cutoff {
			first++
		}
		if first > 0 {
			h.events = append([]fleetAuditEvent(nil), h.events[first:]...)
		}
	}
	// Bound terminal operation history as well as audit events; active
	// operations are never dropped by retention.
	terminal := 0
	for _, id := range h.opOrder {
		if op := h.operations[id]; op != nil && fleetcontrol.IsTerminalState(op.State) {
			terminal++
		}
	}
	drop := terminal - fleetMaxAuditEvents
	if drop <= 0 && cutoff <= 0 {
		return
	}
	kept := make([]string, 0, len(h.opOrder))
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op == nil {
			continue
		}
		if fleetcontrol.IsTerminalState(op.State) {
			expiredByTime := cutoff > 0 && op.EndedAtTs > 0 && op.EndedAtTs < cutoff
			if drop > 0 || expiredByTime {
				delete(h.operations, id)
				if drop > 0 {
					drop--
				}
				continue
			}
		}
		kept = append(kept, id)
	}
	h.opOrder = kept
}

func newFleetServerKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return pub, priv, nil
}

func cleanAgentName(name string) string {
	name = fleetcontrol.CleanText(name, 64)
	if name == "" {
		name = "未命名代理"
	}
	return name
}

func cleanSiteName(name string) string {
	name = fleetcontrol.CleanText(name, 64)
	if name == "" {
		name = "未命名站点"
	}
	return name
}

func cleanCapabilities(in []string) []string {
	seen := map[string]bool{}
	for _, c := range in {
		c = strings.ToLower(strings.TrimSpace(c))
		if fleetcontrol.IsAllowedAction(c) && !seen[c] {
			seen[c] = true
		}
	}
	// Stage A only supports refresh regardless of what a client advertises.
	return []string{fleetcontrol.ActionRefresh}
}

func cleanPoolTemplateSummaries(in []fleetcontrol.PoolTemplateSummary) []fleetcontrol.PoolTemplateSummary {
	out := make([]fleetcontrol.PoolTemplateSummary, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		v.ID = strings.TrimSpace(v.ID)
		v.Name = fleetcontrol.CleanText(v.Name, 64)
		if !strings.HasPrefix(v.ID, "pt_") || len(v.ID) < 8 || len(v.ID) > 64 || v.Name == "" || seen[v.ID] || len(out) >= 100 {
			continue
		}
		seen[v.ID] = true
		out = append(out, v)
	}
	return out
}
