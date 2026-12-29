package fault

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Event and manual-record schemas shared by the client local buffer, the
// encrypted Mux event batch and the server authoritative NDJSON history.
const (
	EventSchemaVersion      = "aerotunnel-fault-event-v1"
	ManualSchemaVersion     = "aerotunnel-fault-manual-v1"
	ManualEditSchemaVersion = "aerotunnel-fault-manual-edit-v1"
	EventBatchSchemaVersion = "aerotunnel-agent-fault-events-v1"
	// MaxSnapshotEvents bounds one snapshot's incremental event batch.
	MaxSnapshotEvents = 50
)

// Event lifecycle states.
const (
	EventStatusOpen      = "open"
	EventStatusRecovered = "recovered"
)

// Manual record binding modes.
const (
	ManualModeCurrent    = "current"
	ManualModeHistory    = "history"
	ManualModeStandalone = "standalone"
)

// Manual record disposition results.
const (
	DispositionFixed         = "fixed"
	DispositionObserving     = "observing"
	DispositionPendingRepair = "pending_repair"
	DispositionFalsePositive = "false_positive"
)

// Event is a deduplicated fault episode for one miner/fault key. It stores
// only sanitized summaries and structured evidence; never credentials, wallet
// names, pool URLs or raw log bodies.
type Event struct {
	SchemaVersion string `json:"schema_version,omitempty"`
	ID            string `json:"id"`
	SiteID        string `json:"site_id,omitempty"`
	AgentID       string `json:"agent_id,omitempty"`
	MinerIP       string `json:"miner_ip"`
	MinerMAC      string `json:"miner_mac,omitempty"`
	Brand         string `json:"brand,omitempty"`
	Model         string `json:"model,omitempty"`
	Firmware      string `json:"firmware,omitempty"`

	FaultKey     string         `json:"fault_key"`
	Code         string         `json:"code"`
	RuleID       string         `json:"rule_id,omitempty"`
	Category     string         `json:"category"`
	Severity     string         `json:"severity"`
	Confidence   string         `json:"confidence,omitempty"`
	Title        string         `json:"title"`
	Summary      string         `json:"summary,omitempty"`
	RawCode      string         `json:"raw_code,omitempty"`
	Clues        []EvidenceItem `json:"clues,omitempty"`
	Facts        []Fact         `json:"facts,omitempty"`
	FindingCount int            `json:"finding_count,omitempty"`

	ObservedAtTs  int64  `json:"observed_at_ts,omitempty"`
	OpenedAtTs    int64  `json:"opened_at_ts"`
	LastSeenAtTs  int64  `json:"last_seen_at_ts,omitempty"`
	RecoveredAtTs int64  `json:"recovered_at_ts,omitempty"`
	DurationMs    int64  `json:"duration_ms,omitempty"`
	Status        string `json:"status"`
	Origin        string `json:"origin,omitempty"`
}

// ManualRecord is an operator-confirmed actual fault record bound to a current
// or historical event, or an independent inspection entry.
type ManualRecord struct {
	SchemaVersion  string `json:"schema_version,omitempty"`
	ID             string `json:"id"`
	SiteID         string `json:"site_id,omitempty"`
	AgentID        string `json:"agent_id,omitempty"`
	MinerIP        string `json:"miner_ip"`
	MinerMAC       string `json:"miner_mac,omitempty"`
	Brand          string `json:"brand,omitempty"`
	Model          string `json:"model,omitempty"`
	EventID        string `json:"event_id,omitempty"`
	Mode           string `json:"mode"`
	ActualCategory string `json:"actual_category"`
	Component      string `json:"component,omitempty"`
	SymptomNote    string `json:"symptom_note,omitempty"`
	Disposition    string `json:"disposition"`
	Operator       string `json:"operator,omitempty"`
	Source         string `json:"source,omitempty"`
	CreatedAtTs    int64  `json:"created_at_ts"`
	UpdatedAtTs    int64  `json:"updated_at_ts,omitempty"`
	// Revision starts at 1 and increments on each append-only edit; UpdatedBy
	// records the editor while Operator keeps the original recorder.
	Revision  int    `json:"revision,omitempty"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// ManualEdit is one immutable audit entry stored in the NDJSON history when a
// manual record is edited or supplemented. It keeps both before/after copies so
// original operator input is never lost.
type ManualEdit struct {
	SchemaVersion string       `json:"schema_version,omitempty"`
	ManualID      string       `json:"manual_id"`
	EditedAtTs    int64        `json:"edited_at_ts"`
	Editor        string       `json:"editor,omitempty"`
	Before        ManualRecord `json:"before"`
	After         ManualRecord `json:"after"`
}

// FaultKey builds the stable per-miner fault identity used to open/close
// episodes and to derive deterministic event IDs.
func FaultKey(ruleID, code string) string {
	ruleID = strings.TrimSpace(ruleID)
	code = strings.TrimSpace(code)
	if ruleID == "" {
		return code
	}
	if code == "" {
		return ruleID
	}
	return ruleID + "|" + code
}

// EventID returns the deterministic event ID for one episode. The same
// (agent, miner, fault key, opened timestamp) always maps to the same ID so
// batch resends and client/server observations dedupe idempotently.
func EventID(agentID, minerIP, faultKey string, openedAtTs int64) string {
	raw := strings.Join([]string{
		strings.TrimSpace(agentID),
		strings.TrimSpace(minerIP),
		strings.TrimSpace(faultKey),
		fmt.Sprintf("%d", openedAtTs),
	}, "|")
	sum := sha256.Sum256([]byte(raw))
	return "fe_" + hex.EncodeToString(sum[:12])
}

// NormalizeEvent fills schema/status/duration defaults and a deterministic ID.
func NormalizeEvent(ev Event) Event {
	if ev.SchemaVersion == "" {
		ev.SchemaVersion = EventSchemaVersion
	}
	ev.FaultKey = strings.TrimSpace(ev.FaultKey)
	if ev.FaultKey == "" {
		ev.FaultKey = FaultKey(ev.RuleID, ev.Code)
	}
	if ev.Status == "" {
		if ev.RecoveredAtTs > 0 {
			ev.Status = EventStatusRecovered
		} else {
			ev.Status = EventStatusOpen
		}
	}
	if ev.RecoveredAtTs > 0 && ev.Status != EventStatusRecovered {
		ev.Status = EventStatusRecovered
	}
	if ev.Status == EventStatusRecovered && ev.RecoveredAtTs > 0 && ev.OpenedAtTs > 0 && ev.DurationMs <= 0 {
		d := ev.RecoveredAtTs - ev.OpenedAtTs
		if d < 0 {
			d = 0
		}
		ev.DurationMs = d
	}
	if ev.ID == "" && ev.OpenedAtTs > 0 {
		ev.ID = EventID(ev.AgentID, ev.MinerIP, ev.FaultKey, ev.OpenedAtTs)
	}
	return ev
}

// IsValidEventStatus reports whether status is a known lifecycle value.
func IsValidEventStatus(s string) bool {
	return s == EventStatusOpen || s == EventStatusRecovered
}

// IsValidManualMode reports whether mode is a known binding mode.
func IsValidManualMode(m string) bool {
	switch m {
	case ManualModeCurrent, ManualModeHistory, ManualModeStandalone:
		return true
	default:
		return false
	}
}

// IsValidDisposition reports whether disposition is a known result enum.
func IsValidDisposition(d string) bool {
	switch d {
	case DispositionFixed, DispositionObserving, DispositionPendingRepair, DispositionFalsePositive:
		return true
	default:
		return false
	}
}
