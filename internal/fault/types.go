// Package fault contains the zero-dependency fault model shared by the local
// client and (in a future release) the server-side fleet control service.
// It only interprets structured evidence; it never performs network or device
// operations and never handles credentials or raw log bodies.
package fault

import "strings"

const (
	SchemaVersion  = "aerotunnel-fault-v1"
	CatalogVersion = "2026-12-24.1"
)

// Categories are stable semantic identifiers. Display labels belong in the UI.
const (
	CategoryConnectivity = "connectivity"
	CategoryCooling      = "cooling"
	CategoryHashboard    = "hashboard"
	CategoryPower        = "power"
	CategoryConfig       = "config"
	CategoryNetwork      = "network"
	CategoryPerformance  = "performance"
	CategoryFirmware     = "firmware"
	CategoryUnknown      = "unknown"
)

const (
	SeverityInfo  = "info"
	SeverityWarn  = "warn"
	SeverityError = "error"
)

// Confidence expresses evidence quality, not a calibrated probability.
const (
	ConfidenceReported = "reported" // device-reported code/state or direct measured phenomenon
	ConfidenceLikely   = "likely"   // several consistent observations, root cause still inferred
	ConfidencePossible = "possible" // a lead that needs more evidence
)

// VendorAlert is one raw vendor field observed during a read-only poll.
type VendorAlert struct {
	Field  string `json:"field"`
	Code   string `json:"code"`
	Source string `json:"source,omitempty"`
}

// Signals carries optional vendor-specific evidence. Pointer fields preserve
// the difference between "not provided" and a legitimate zero/false value.
type Signals struct {
	VendorAlerts   []VendorAlert `json:"vendor_alerts,omitempty"`
	UpfreqComplete *bool         `json:"upfreq_complete,omitempty"`
	EffectiveChips *int          `json:"effective_chips,omitempty"`
	PowerLimitW    *int          `json:"power_limit_w,omitempty"`
	WaterInletC    *float64      `json:"water_inlet_c,omitempty"`
	WaterOutletC   *float64      `json:"water_outlet_c,omitempty"`
	RawPowerMode   string        `json:"raw_power_mode,omitempty"`
	PoolsKnown     bool          `json:"pools_known,omitempty"`
}

// PoolInfo is the non-sensitive subset of a configured pool slot.
type PoolInfo struct {
	URL    string `json:"url,omitempty"`
	User   string `json:"user,omitempty"`
	Status string `json:"status,omitempty"`
}

// Input is an immutable, point-in-time observation prepared by the edge driver.
type Input struct {
	IP           string  `json:"ip,omitempty"`
	MAC          string  `json:"mac,omitempty"`
	Brand        string  `json:"brand,omitempty"`
	Model        string  `json:"model,omitempty"`
	Firmware     string  `json:"firmware,omitempty"`
	ObservedAtTs int64   `json:"observed_at_ts,omitempty"`
	AnalyzedAtTs int64   `json:"analyzed_at_ts,omitempty"`
	MaxTempC     float64 `json:"max_temp_c,omitempty"`

	Offline        bool       `json:"offline,omitempty"`
	Stale          bool       `json:"stale,omitempty"`
	PowerMode      string     `json:"power_mode,omitempty"`
	CoolingType    string     `json:"cooling_type,omitempty"`
	HashrateGHS    float64    `json:"hashrate_ghs,omitempty"`
	HashrateAvgGHS float64    `json:"hashrate_avg_ghs,omitempty"`
	RatedHashGHS   float64    `json:"rated_hash_ghs,omitempty"`
	TempChipMax    float64    `json:"temp_chip_max,omitempty"`
	TempChipAvg    float64    `json:"temp_chip_avg,omitempty"`
	TempBoardMax   float64    `json:"temp_board_max,omitempty"`
	FanRPMs        []int      `json:"fan_rpms,omitempty"`
	PowerWatts     int        `json:"power_watts,omitempty"`
	PowerEstimated bool       `json:"power_estimated,omitempty"`
	UptimeSec      int64      `json:"uptime_sec,omitempty"`
	ChainsTotal    int        `json:"chains_total,omitempty"`
	ChainsAlive    int        `json:"chains_alive,omitempty"`
	Accepted       int64      `json:"accepted,omitempty"`
	Rejected       int64      `json:"rejected,omitempty"`
	RejectRate     float64    `json:"reject_rate,omitempty"`
	Pools          []PoolInfo `json:"pools,omitempty"`
	Alerts         []string   `json:"alerts,omitempty"`
	Signals        Signals    `json:"signals,omitempty"`
}

// EvidenceItem is a compact raw observation supporting one hypothesis.
type EvidenceItem struct {
	Field  string `json:"field,omitempty"`
	Value  string `json:"value"`
	Source string `json:"source,omitempty"`
}

// Fact is a human-readable confirmed observation (never credentials/wallet names).
type Fact struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Finding is one possible fault or confirmed abnormal phenomenon.
type Finding struct {
	RuleID         string         `json:"rule_id"`
	Code           string         `json:"code"`
	Category       string         `json:"category"`
	Severity       string         `json:"severity"`
	Confidence     string         `json:"confidence"`
	Title          string         `json:"title"`
	Summary        string         `json:"summary,omitempty"`
	PossibleCauses []string       `json:"possible_causes,omitempty"`
	Checks         []string       `json:"checks,omitempty"`
	Evidence       []EvidenceItem `json:"evidence,omitempty"`
	Source         string         `json:"source,omitempty"`
	RawCode        string         `json:"raw_code,omitempty"`
	ObservedAtTs   int64          `json:"observed_at_ts,omitempty"`
	Stale          bool           `json:"stale,omitempty"`

	priority int
	debounce bool
}

// Brief is the compact summary embedded in list responses.
type Brief struct {
	RuleID       string `json:"rule_id"`
	Code         string `json:"code"`
	Category     string `json:"category"`
	Severity     string `json:"severity"`
	Confidence   string `json:"confidence"`
	Title        string `json:"title"`
	Stale        bool   `json:"stale,omitempty"`
	ObservedAtTs int64  `json:"observed_at_ts,omitempty"`
}

// Report is one evaluation snapshot for a miner. It is ready for later
// site/agent aggregation; identity and timestamps are supplied by the adapter.
type Report struct {
	SchemaVersion  string    `json:"schema_version"`
	CatalogVersion string    `json:"catalog_version"`
	IP             string    `json:"ip,omitempty"`
	Brand          string    `json:"brand,omitempty"`
	Model          string    `json:"model,omitempty"`
	Firmware       string    `json:"firmware,omitempty"`
	ObservedAtTs   int64     `json:"observed_at_ts,omitempty"`
	AnalyzedAtTs   int64     `json:"analyzed_at_ts,omitempty"`
	Stale          bool      `json:"stale,omitempty"`
	Note           string    `json:"note,omitempty"`
	Facts          []Fact    `json:"facts,omitempty"`
	Findings       []Finding `json:"findings"`
	Primary        *Brief    `json:"primary_fault,omitempty"`
}

// Outcome is an operator-reported actual cause for one miner's current fault
// clue. It is intentionally limited to a stable category enum (no free text)
// so local records and future server aggregation cannot accidentally carry
// credentials, wallet names or raw logs. Outcome data never mutates rules
// automatically; it is evidence for later, explicitly reviewed calibration.
const OutcomeSchemaVersion = "aerotunnel-fault-outcome-v1"

type Outcome struct {
	SchemaVersion   string `json:"schema_version"`
	CatalogVersion  string `json:"catalog_version,omitempty"`
	AgentID         string `json:"agent_id,omitempty"`
	SiteID          string `json:"site_id,omitempty"`
	MinerIP         string `json:"miner_ip"`
	MinerBrand      string `json:"miner_brand,omitempty"`
	MinerModel      string `json:"miner_model,omitempty"`
	MinerFirmware   string `json:"miner_firmware,omitempty"`
	PrimaryCode     string `json:"primary_code,omitempty"`
	PrimaryRuleID   string `json:"primary_rule_id,omitempty"`
	PrimaryCategory string `json:"primary_category,omitempty"`
	ActualCategory  string `json:"actual_category"`
	RecordedAtTs    int64  `json:"recorded_at_ts"`
}

// IsValidOutcomeCategory reports whether a user-selected actual cause uses a
// stable category accepted by the client feedback endpoint.
func IsValidOutcomeCategory(category string) bool {
	switch category {
	case CategoryConnectivity, CategoryCooling, CategoryHashboard, CategoryPower,
		CategoryConfig, CategoryNetwork, CategoryPerformance, CategoryFirmware, CategoryUnknown:
		return true
	default:
		return false
	}
}

// Candidate wraps an evaluated finding with temporal policy flags used only by
// the analyzer. It is never serialized.
type Candidate struct {
	Finding  Finding
	Debounce bool
}

func (r Report) Clone() Report {
	out := r
	out.Facts = append([]Fact(nil), r.Facts...)
	out.Findings = make([]Finding, len(r.Findings))
	for i, f := range r.Findings {
		out.Findings[i] = cloneFinding(f)
	}
	if r.Primary != nil {
		b := *r.Primary
		out.Primary = &b
	}
	return out
}

func cloneFinding(f Finding) Finding {
	out := f
	out.PossibleCauses = append([]string(nil), f.PossibleCauses...)
	out.Checks = append([]string(nil), f.Checks...)
	out.Evidence = append([]EvidenceItem(nil), f.Evidence...)
	return out
}

func (f Finding) Brief() Brief {
	return Brief{
		RuleID: f.RuleID, Code: f.Code, Category: f.Category,
		Severity: f.Severity, Confidence: f.Confidence, Title: f.Title,
		Stale: f.Stale, ObservedAtTs: f.ObservedAtTs,
	}
}

// IsZeroVendorValue reports raw code spellings used by device APIs for "no error".
func IsZeroVendorValue(raw string) bool {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "0x") || strings.HasPrefix(lower, "0b") {
		s = s[2:]
	}
	if s == "" {
		return true
	}
	return strings.Trim(s, "0") == ""
}
