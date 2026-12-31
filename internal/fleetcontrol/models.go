package fleetcontrol

import (
	"encoding/json"
	"fmt"
)

const (
	ActionRefresh     = "refresh"
	ActionBlinkOn     = "blink_on"
	ActionBlinkOff    = "blink_off"
	ActionPowerNormal = "power_normal"
	ActionPowerLow    = "power_low"
	ActionPowerSleep  = "power_sleep"
	ActionReboot      = "reboot"
	ActionSetPools    = "set_pools"
	ActionSetNetwork  = "set_network"
	ActionTag         = "tag"
	ActionScan        = "scan"
	ActionDiag        = "diag"
)

const (
	StateQueued              = "queued"
	StateWaitingConfirmation = "waiting_confirmation"
	StateDispatched          = "dispatched"
	StateRunning             = "running"
	StateSucceeded           = "succeeded"
	StatePartial             = "partial"
	StateFailed              = "failed"
	StateCancelled           = "cancelled"
	StateExpired             = "expired"
	StateInterrupted         = "interrupted"
	StateUnknown             = "unknown"
)

const (
	ResultOK      = "ok"
	ResultFailed  = "failed"
	ResultSkipped = "skipped"
)

type EnrollRequest struct {
	Token         string `json:"token"`
	AgentName     string `json:"agent_name,omitempty"`
	ClientVersion string `json:"client_version,omitempty"`
	PublicKey     string `json:"public_key"`
}

type EnrollReply struct {
	AgentID         string `json:"agent_id"`
	SiteID          string `json:"site_id"`
	SiteName        string `json:"site_name"`
	ServerID        string `json:"server_id"`
	ServerPublicKey string `json:"server_public_key"`
	HeartbeatSec    int    `json:"heartbeat_sec"`
}

type ChallengeReply struct {
	Challenge  string `json:"challenge"`
	ExpiresTs  int64  `json:"expires_at_ts"`
	ServerID   string `json:"server_id"`
	ServerName string `json:"server_name,omitempty"`
}

type InventorySnapshot struct {
	CapturedAtTs int64            `json:"captured_at_ts"`
	Miners       []InventoryMiner `json:"miners"`
}

type InventoryMiner struct {
	IP             string  `json:"ip"`
	MAC            string  `json:"mac,omitempty"`
	Brand          string  `json:"brand,omitempty"`
	Model          string  `json:"model,omitempty"`
	Firmware       string  `json:"firmware,omitempty"`
	Status         string  `json:"status,omitempty"`
	HashrateGHS    float64 `json:"hashrate_ghs,omitempty"`
	HashrateAvgGHS float64 `json:"hashrate_avg_ghs,omitempty"`
	ChainsTotal    int     `json:"chains_total,omitempty"`
	ChainsAlive    int     `json:"chains_alive,omitempty"`
	RatedHashGHS   float64 `json:"rated_hash_ghs,omitempty"`
	PowerWatts     int     `json:"power_watts,omitempty"`
	PowerMode      string  `json:"power_mode,omitempty"`
	TempChipMax    float64 `json:"temp_chip_max,omitempty"`
	TempChipAvg    float64 `json:"temp_chip_avg,omitempty"`
	TempBoardMax   float64 `json:"temp_board_max,omitempty"`
	UptimeSec      int64   `json:"uptime_sec,omitempty"`
	Tag            string  `json:"tag,omitempty"`
	Coin           string  `json:"coin,omitempty"`
	// WorkerIPMismatch is a privacy-preserving boolean derived on the site:
	// the raw worker suffix never leaves the station.
	WorkerIPMismatch bool              `json:"worker_ip_mismatch,omitempty"`
	Pool             *InventoryPool    `json:"pool,omitempty"`
	Network          *InventoryNetwork `json:"network,omitempty"`
	CanWrite         bool              `json:"can_write"`
	CanRefresh       bool              `json:"can_refresh"`
	CanBlink         bool              `json:"can_blink,omitempty"`
	CanPowerMode     bool              `json:"can_power_mode,omitempty"`
	CanReboot        bool              `json:"can_reboot,omitempty"`
	CanSetPools      bool              `json:"can_set_pools,omitempty"`
	CanSetNetwork    bool              `json:"can_set_network,omitempty"`
	CanTag           bool              `json:"can_tag,omitempty"`
	UpdatedAtTs      int64             `json:"updated_at_ts,omitempty"`
	LastSuccessTs    int64             `json:"last_success_ts,omitempty"`
}

// InventoryPool is a sanitized primary-pool summary reported by the site for
// default suggestions. It never contains a pool password or raw worker list.
type InventoryPool struct {
	URL            string `json:"url,omitempty"`
	WorkerTemplate string `json:"worker_template,omitempty"`
}

// InventoryNetwork is the last observed network configuration reported by the
// site (not a live readback). It is only returned to authenticated admins.
type InventoryNetwork struct {
	Mode     string   `json:"mode,omitempty"`
	IP       string   `json:"ip,omitempty"`
	Netmask  string   `json:"netmask,omitempty"`
	Gateway  string   `json:"gateway,omitempty"`
	DNS      []string `json:"dns,omitempty"`
	Hostname string   `json:"hostname,omitempty"`
}

type SyncRequest struct {
	AgentVersion  string                `json:"agent_version,omitempty"`
	Capabilities  []string              `json:"capabilities,omitempty"`
	PoolTemplates []PoolTemplateSummary `json:"pool_templates,omitempty"`
	Inventory     *InventorySnapshot    `json:"inventory,omitempty"`
	Updates       []OperationUpdate     `json:"updates,omitempty"`
}

type PoolTemplateSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// PoolSlot is a site-local pool template entry or a custom operation payload.
// Pass is only ever transported inside the existing encrypted Mux stream and
// is never persisted by the server in plaintext or included in audit/views.
type PoolSlot struct {
	URL          string `json:"url"`
	UserTemplate string `json:"user_template,omitempty"`
	Pass         string `json:"pass,omitempty"`
	KeepIfEmpty  bool   `json:"keep_if_empty,omitempty"`
}

type PoolTemplate struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Pools []PoolSlot `json:"pools"`
}

type SetPoolsParams struct {
	TemplateID string     `json:"template_id,omitempty"`
	Pools      []PoolSlot `json:"pools,omitempty"`
}

type TagParams struct {
	Tag string `json:"tag"`
}

type ScanParams struct {
	Subnets []string `json:"subnets"`
}

type DiagParams struct {
	Symptom string `json:"symptom,omitempty"`
}

type NetworkParams struct {
	Mode      string            `json:"mode"`
	Netmask   string            `json:"netmask,omitempty"`
	Gateway   string            `json:"gateway,omitempty"`
	Hostname  string            `json:"hostname,omitempty"`
	DNS       []string          `json:"dns,omitempty"`
	TargetIPs map[string]string `json:"target_ips,omitempty"`
}

type SyncReply struct {
	NowTs          int64               `json:"now_ts"`
	HeartbeatSec   int                 `json:"heartbeat_sec"`
	Accepted       []string            `json:"accepted,omitempty"`
	Pending        []OperationDispatch `json:"pending,omitempty"`
	PendingSkipped int                 `json:"pending_skipped,omitempty"`
}

type OperationDispatch struct {
	ID          string          `json:"id"`
	Action      string          `json:"action"`
	Targets     []string        `json:"targets"`
	Params      json.RawMessage `json:"params,omitempty"`
	CreatedAtTs int64           `json:"created_at_ts"`
	ExpiresAtTs int64           `json:"expires_at_ts"`
}

type OperationUpdate struct {
	ID      string            `json:"id"`
	State   string            `json:"state"`
	Results []OperationResult `json:"results,omitempty"`
}

type OperationResult struct {
	IP      string `json:"ip"`
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type OperationSummary struct {
	Total   int `json:"total"`
	OK      int `json:"ok"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

func IsAllowedAction(action string) bool {
	switch action {
	case ActionRefresh, ActionBlinkOn, ActionBlinkOff, ActionPowerNormal, ActionPowerLow, ActionPowerSleep,
		ActionReboot, ActionSetPools, ActionSetNetwork, ActionTag, ActionScan, ActionDiag:
		return true
	default:
		return false
	}
}

func RiskForAction(action string) string {
	switch action {
	case ActionPowerNormal, ActionPowerLow, ActionPowerSleep:
		return "medium"
	case ActionReboot, ActionSetPools, ActionSetNetwork:
		return "high"
	default:
		return "low"
	}
}

// RequiresConfirmation reports whether an action needs a typed target-count
// confirmation phrase. The mining-site owner explicitly removed typed phrase
// gates for all actions (button confirmation and risk acknowledgement remain).
func RequiresConfirmation(action string) bool {
	return false
}

// RequiresMaintenanceWindow covers all medium/high-risk writes (power modes,
// reboot, pools and network), independent of typed phrase confirmation.
func RequiresMaintenanceWindow(action string) bool {
	return RiskForAction(action) != "low"
}

func RequiresRiskAck(action string) bool {
	return action == ActionSetNetwork
}

func ConfirmationPhrase(action string, targetCount int) string {
	switch action {
	case ActionReboot:
		return fmt.Sprintf("确认重启 %d 台", targetCount)
	case ActionSetPools:
		return fmt.Sprintf("确认修改矿池 %d 台", targetCount)
	case ActionSetNetwork:
		return fmt.Sprintf("确认修改网络 %d 台", targetCount)
	default:
		return ""
	}
}

func IsTerminalState(state string) bool {
	switch state {
	case StateSucceeded, StatePartial, StateFailed, StateCancelled, StateExpired, StateInterrupted, StateUnknown:
		return true
	default:
		return false
	}
}

func IsActiveState(state string) bool {
	return state == StateWaitingConfirmation || state == StateQueued || state == StateDispatched || state == StateRunning
}

// ClonePayload returns an independent RawMessage copy.
func ClonePayload(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

func MarshalPayload(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("编码控制载荷失败: %w", err)
	}
	return json.RawMessage(b), nil
}

// SummarizeResults validates that exactly one known result is present for each
// target, assigns missing-target failures, and derives the terminal batch state.
func SummarizeResults(targets []string, results []OperationResult) (OperationSummary, string, []OperationResult, error) {
	allowed := make(map[string]bool, len(targets))
	for _, ip := range targets {
		allowed[ip] = true
	}
	byIP := make(map[string]OperationResult, len(results))
	for _, r := range results {
		if !allowed[r.IP] {
			return OperationSummary{}, "", nil, fmt.Errorf("结果包含不属于任务的目标 %q", r.IP)
		}
		if _, dup := byIP[r.IP]; dup {
			return OperationSummary{}, "", nil, fmt.Errorf("结果包含重复目标 %q", r.IP)
		}
		switch r.Status {
		case ResultOK, ResultFailed, ResultSkipped:
		default:
			return OperationSummary{}, "", nil, fmt.Errorf("结果状态无效: %q", r.Status)
		}
		r.Code = CleanText(r.Code, 48)
		r.Message = CleanText(r.Message, MaxTextRunes)
		byIP[r.IP] = r
	}
	final := make([]OperationResult, 0, len(targets))
	sum := OperationSummary{Total: len(targets)}
	for _, ip := range targets {
		r, ok := byIP[ip]
		if !ok {
			r = OperationResult{IP: ip, Status: ResultFailed, Code: "missing_result", Message: "客户端未返回该目标结果"}
		}
		final = append(final, r)
		switch r.Status {
		case ResultOK:
			sum.OK++
		case ResultSkipped:
			sum.Skipped++
		default:
			sum.Failed++
		}
	}
	state := StateFailed
	if sum.OK == sum.Total && sum.Total > 0 {
		state = StateSucceeded
	} else if sum.OK > 0 {
		state = StatePartial
	}
	return sum, state, final, nil
}
