package gpucontrol

import (
	"encoding/json"
	"fmt"
)

// Actions handled by the GPU control hub. All write actions are gated by the
// server hub, the site GPU gateway and the GPU Agent independently.
const (
	ActionRefresh       = "refresh"
	ActionMinerStart    = "miner_start"
	ActionMinerStop     = "miner_stop"
	ActionMinerRestart  = "miner_restart"
	ActionApplyTemplate = "apply_template"
	ActionHostReboot    = "host_reboot"
	ActionTunePower     = "tune_power_limit"
	ActionTuneFan       = "tune_fan"
	ActionTuneClocks    = "tune_clocks"
	ActionTuneProfile   = "tune_profile"
	ActionTuneReset     = "tune_reset"
)

const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

const (
	StateQueued      = "queued"
	StateDispatched  = "dispatched"
	StateRunning     = "running"
	StateSucceeded   = "succeeded"
	StatePartial     = "partial"
	StateFailed      = "failed"
	StateCancelled   = "cancelled"
	StateExpired     = "expired"
	StateInterrupted = "interrupted"
	StateUnknown     = "unknown"
)

const (
	ResultOK      = "ok"
	ResultFailed  = "failed"
	ResultSkipped = "skipped"
)

// Wire error codes shared by the GPU control hub, site gateway and agents.
const (
	ErrCodeUnsupportedProtocol = "unsupported_protocol"
	ErrCodeBadRequest          = "bad_request"
	ErrCodeUnauthorized        = "unauthorized"
	ErrCodeForbidden           = "forbidden"
	ErrCodeNotFound            = "not_found"
	ErrCodeConflict            = "conflict"
	ErrCodeRateLimited         = "rate_limited"
	ErrCodeInternal            = "internal_error"
	ErrCodeInvalidSignature    = "invalid_signature"
	ErrCodeChallengeExpired    = "challenge_expired"
	ErrCodeInvalidToken        = "invalid_token"
	ErrCodeRiskAckRequired     = "risk_ack_required"
	ErrCodeMaintenanceWindow   = "maintenance_window"
	ErrCodeUnsupportedAction   = "unsupported_action"
	ErrCodeInvalidTargets      = "invalid_targets"
	ErrCodeInvalidParams       = "invalid_params"
	ErrCodeOperationNotFound   = "operation_not_found"
	ErrCodeOperationExpired    = "operation_expired"
	ErrCodeFeatureDisabled     = "feature_disabled"
)

const (
	MinerKindXMRig        = "xmrig"
	MinerKindSRB          = "srb"
	MinerKindLolMiner     = "lolminer"
	MinerKindGMiner       = "gminer"
	MinerKindTRex         = "trex"
	MinerKindRigel        = "rigel"
	MinerKindBzMiner      = "bzminer"
	MinerKindTeamRedMiner = "teamredminer"
	MinerKindOneZeroMiner = "onezerominer"
	MinerKindWildRig      = "wildrig"
	MinerKindCustom       = "custom"
)

// IsSupportedMinerKind reports whether kind is a known GPU/CPU mining software
// identifier supported by the agent and control plane.
func IsSupportedMinerKind(kind string) bool {
	switch kind {
	case MinerKindXMRig, MinerKindSRB, MinerKindLolMiner, MinerKindGMiner,
		MinerKindTRex, MinerKindRigel, MinerKindBzMiner, MinerKindTeamRedMiner,
		MinerKindOneZeroMiner, MinerKindWildRig, MinerKindCustom:
		return true
	default:
		return false
	}
}

// SupportsManagedTemplate reports whether a miner kind has a verified config
// renderer for managed local pool templates. Other miners are supported for
// process control/telemetry through their own CLI args and custom config files.
func SupportsManagedTemplate(kind string) bool {
	return kind == MinerKindXMRig || kind == MinerKindSRB
}

func IsAllowedAction(action string) bool {
	switch action {
	case ActionRefresh, ActionMinerStart, ActionMinerStop, ActionMinerRestart,
		ActionApplyTemplate, ActionHostReboot, ActionTunePower, ActionTuneFan,
		ActionTuneClocks, ActionTuneProfile, ActionTuneReset:
		return true
	default:
		return false
	}
}

// RiskForAction returns the risk level for an allowed action or "" if unknown.
func RiskForAction(action string) string {
	switch action {
	case ActionRefresh:
		return RiskLow
	case ActionMinerStart, ActionMinerStop, ActionMinerRestart:
		return RiskMedium
	case ActionApplyTemplate, ActionHostReboot, ActionTunePower, ActionTuneFan, ActionTuneClocks, ActionTuneProfile, ActionTuneReset:
		return RiskHigh
	default:
		return ""
	}
}

// RequiresMaintenanceWindow reports whether the action must respect the
// server maintenance window. Every non-low known action does.
func RequiresMaintenanceWindow(action string) bool {
	r := RiskForAction(action)
	return r == RiskMedium || r == RiskHigh
}

// RequiresRiskAck reports whether the action requires acknowledge_risk=true.
func RequiresRiskAck(action string) bool {
	switch action {
	case ActionHostReboot, ActionTunePower, ActionTuneFan, ActionTuneClocks, ActionTuneProfile, ActionTuneReset:
		return true
	default:
		return false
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
	return state == StateQueued || state == StateDispatched || state == StateRunning
}

type EnrollRequest struct {
	Token        string `json:"token"`
	AgentName    string `json:"agent_name"`
	AgentVersion string `json:"agent_version,omitempty"`
	PublicKey    []byte `json:"public_key"`
}

type EnrollReply struct {
	AgentID         string `json:"agent_id"`
	SiteID          string `json:"site_id"`
	SiteName        string `json:"site_name"`
	ServerID        string `json:"server_id"`
	ServerPublicKey []byte `json:"server_public_key"`
	HeartbeatSec    int    `json:"heartbeat_sec"`
}

type ChallengeReply struct {
	Challenge string `json:"challenge"`
	ExpiresTs int64  `json:"expires_ts"`
	ServerID  string `json:"server_id"`
}

// TemplateSummary is the only template data ever sent to the server: no pool
// URL, wallet, worker or password may appear here.
type TemplateSummary struct {
	TemplateID string `json:"template_id"`
	Name       string `json:"name"`
	MinerKind  string `json:"miner_kind"`
	Coin       string `json:"coin"`
	PoolCount  int    `json:"pool_count"`
}

type InventorySnapshot struct {
	CapturedAtTs int64     `json:"captured_at_ts"`
	Hosts        []GPUHost `json:"hosts"`
}

type GPUHost struct {
	HostID       string             `json:"host_id"`
	Hostname     string             `json:"hostname"`
	DisplayName  string             `json:"display_name,omitempty"`
	LANIP        string             `json:"lan_ip,omitempty"`
	OSVersion    string             `json:"os_version,omitempty"`
	AgentVersion string             `json:"agent_version,omitempty"`
	UptimeSec    int64              `json:"uptime_sec,omitempty"`
	MemTotalMB   int64              `json:"mem_total_mb,omitempty"`
	MemUsedMB    int64              `json:"mem_used_mb,omitempty"`
	LastSeenTs   int64              `json:"last_seen_ts,omitempty"`
	Online       bool               `json:"online"`
	Local        bool               `json:"local,omitempty"`
	Capabilities HostCapabilities   `json:"capabilities"`
	GPUs         []GPUDevice        `json:"gpus"`
	Miners       []GPUMinerInstance `json:"miners"`
}

// IsPureGatewayHost reports whether h is the gateway machine itself with no
// independent GPU and no configured miner. Such hosts should not occupy a GPU
// host row or inflate host KPI counts on the gateway UI or server.
func IsPureGatewayHost(h GPUHost) bool {
	return h.Local && len(h.GPUs) == 0 && len(h.Miners) == 0
}

type HostCapabilities struct {
	MinerControl   bool     `json:"miner_control"`
	TemplateApply  bool     `json:"template_apply"`
	HostReboot     bool     `json:"host_reboot"`
	Tuning         bool     `json:"tuning"`
	TuningBackends []string `json:"tuning_backends,omitempty"`
}

type GPUDevice struct {
	DeviceID      string             `json:"device_id"`
	Vendor        string             `json:"vendor,omitempty"`
	Model         string             `json:"model,omitempty"`
	VRAMMB        int64              `json:"vram_mb,omitempty"`
	DriverVersion string             `json:"driver_version,omitempty"`
	TempC         *float64           `json:"temp_c,omitempty"`
	FanPct        *float64           `json:"fan_pct,omitempty"`
	PowerW        *float64           `json:"power_w,omitempty"`
	PowerLimitW   *float64           `json:"power_limit_w,omitempty"`
	PowerMinW     *float64           `json:"power_min_w,omitempty"`
	PowerMaxW     *float64           `json:"power_max_w,omitempty"`
	UtilPct       *float64           `json:"util_pct,omitempty"`
	CoreClockMHz  *float64           `json:"core_clock_mhz,omitempty"`
	MemClockMHz   *float64           `json:"mem_clock_mhz,omitempty"`
	HashrateHS    *float64           `json:"hashrate_hs,omitempty"`
	CoreOffsetMHz *float64           `json:"core_offset_mhz,omitempty"`
	MemOffsetMHz  *float64           `json:"mem_offset_mhz,omitempty"`
	FanMode       string             `json:"fan_mode,omitempty"`
	OCState       string             `json:"oc_state,omitempty"`
	OCError       string             `json:"oc_error,omitempty"`
	OCUpdatedAt   int64              `json:"oc_updated_ts,omitempty"`
	TuningCaps    TuningCapabilities `json:"tuning_caps"`
}

type TuningCapabilities struct {
	PowerLimit      *TuningRange `json:"power_limit,omitempty"`
	Fan             *TuningRange `json:"fan,omitempty"`
	CoreClockOffset *TuningRange `json:"core_clock_offset,omitempty"`
	MemClockOffset  *TuningRange `json:"mem_clock_offset,omitempty"`
	CoreClockLock   *TuningRange `json:"core_clock_lock,omitempty"`
	MemClockLock    *TuningRange `json:"mem_clock_lock,omitempty"`
	Reset           bool         `json:"reset"`
}

type TuningRange struct {
	Supported bool   `json:"supported"`
	Min       int64  `json:"min,omitempty"`
	Max       int64  `json:"max,omitempty"`
	Step      int64  `json:"step,omitempty"`
	Backend   string `json:"backend,omitempty"`
}

type GPUMinerInstance struct {
	MinerID            string             `json:"miner_id"`
	Kind               string             `json:"kind"`
	Name               string             `json:"name,omitempty"`
	Running            bool               `json:"running"`
	PID                int                `json:"pid,omitempty"`
	UptimeSec          int64              `json:"uptime_sec,omitempty"`
	Algorithm          string             `json:"algorithm,omitempty"`
	HashrateHS         *float64           `json:"hashrate_hs,omitempty"`
	PerGPUHashrateHS   map[string]float64 `json:"per_gpu_hashrate_hs,omitempty"`
	AcceptedShares     *int64             `json:"accepted_shares,omitempty"`
	RejectedShares     *int64             `json:"rejected_shares,omitempty"`
	PoolSummary        *PoolSummary       `json:"pool_summary,omitempty"`
	ActiveTemplateID   string             `json:"active_template_id,omitempty"`
	ActiveTemplateName string             `json:"active_template_name,omitempty"`
	APIOK              bool               `json:"api_ok"`
	EffectiveAPIURL    string             `json:"effective_api_url,omitempty"`
	LastErrorCode      string             `json:"last_error_code,omitempty"`
}

type PoolSummary struct {
	PoolCount       int    `json:"pool_count"`
	PoolHostMasked  string `json:"pool_host_masked,omitempty"`
	ActivePoolIndex int    `json:"active_pool_index,omitempty"`
}

type SyncRequest struct {
	AgentVersion      string             `json:"agent_version,omitempty"`
	Capabilities      []string           `json:"capabilities,omitempty"`
	TemplateSummaries []TemplateSummary  `json:"template_summaries,omitempty"`
	Inventory         *InventorySnapshot `json:"inventory,omitempty"`
	Updates           []OperationUpdate  `json:"updates,omitempty"`
}

type SyncReply struct {
	NowTs          int64               `json:"now_ts"`
	HeartbeatSec   int                 `json:"heartbeat_sec"`
	Accepted       bool                `json:"accepted"`
	Pending        []OperationDispatch `json:"pending,omitempty"`
	PendingSkipped int                 `json:"pending_skipped,omitempty"`
}

// Target identifies one host, optionally narrowed to a miner instance or a GPU
// device. Key is a stable canonical identifier used to match result rows.
type Target struct {
	HostID   string `json:"host_id"`
	MinerID  string `json:"miner_id,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
}

func (t Target) Key() string { return t.HostID + "|" + t.MinerID + "|" + t.DeviceID }

type OperationParams struct {
	TemplateID       string `json:"template_id,omitempty"`
	DelaySec         int    `json:"delay_sec,omitempty"`
	Watts            *int   `json:"watts,omitempty"`
	FanMode          string `json:"fan_mode,omitempty"`
	FanPercent       *int   `json:"fan_percent,omitempty"`
	CoreOffsetMHz    *int   `json:"core_offset_mhz,omitempty"`
	MemOffsetMHz     *int   `json:"mem_offset_mhz,omitempty"`
	CoreClockLockMHz *int   `json:"core_clock_lock_mhz,omitempty"`
	MemClockLockMHz  *int   `json:"mem_clock_lock_mhz,omitempty"`
	ProfileText      string `json:"profile_text,omitempty"`
}

type OperationDispatch struct {
	ID          string          `json:"id"`
	Action      string          `json:"action"`
	Targets     []Target        `json:"targets,omitempty"`
	Params      OperationParams `json:"params"`
	CreatedAtTs int64           `json:"created_at_ts,omitempty"`
	ExpiresAtTs int64           `json:"expires_at_ts,omitempty"`
}

type OperationUpdate struct {
	ID      string            `json:"id"`
	State   string            `json:"state"`
	Results []OperationResult `json:"results,omitempty"`
}

type OperationResult struct {
	TargetKey string `json:"target_key"`
	HostID    string `json:"host_id"`
	MinerID   string `json:"miner_id,omitempty"`
	DeviceID  string `json:"device_id,omitempty"`
	Status    string `json:"status"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
}

type OperationSummary struct {
	Total   int `json:"total"`
	OK      int `json:"ok"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
}

// SummarizeResults validates result rows against the operation targets, fills
// synthesized missing_result failures for targets without a row, and derives
// the terminal batch state. On any validation error it returns StateFailed with
// a descriptive error. When targets is empty (refresh/tune_reset across all
// resources) the result rows themselves define the target set and at least one
// result is required.
func SummarizeResults(targets []Target, results []OperationResult) (OperationSummary, string, error) {
	allowed := make(map[string]Target, len(targets))
	for _, t := range targets {
		allowed[t.Key()] = t
	}
	byKey := make(map[string]OperationResult, len(results))
	for _, r := range results {
		key := r.TargetKey
		if key == "" {
			key = Target{HostID: r.HostID, MinerID: r.MinerID, DeviceID: r.DeviceID}.Key()
			r.TargetKey = key
		}
		if len(targets) > 0 {
			if _, ok := allowed[key]; !ok {
				return OperationSummary{}, StateFailed, fmt.Errorf("结果包含不属于任务的目标 %q", key)
			}
		}
		if _, dup := byKey[key]; dup {
			return OperationSummary{}, StateFailed, fmt.Errorf("结果包含重复目标 %q", key)
		}
		switch r.Status {
		case ResultOK, ResultFailed, ResultSkipped:
		default:
			return OperationSummary{}, StateFailed, fmt.Errorf("结果状态无效: %q", r.Status)
		}
		r.Code = CleanText(r.Code, 48)
		r.Message = CleanText(r.Message, 160)
		byKey[key] = r
	}
	if len(targets) == 0 {
		if len(results) == 0 {
			return OperationSummary{}, StateFailed, fmt.Errorf("缺少执行结果")
		}
		sum := OperationSummary{Total: len(results)}
		for _, r := range results {
			key := r.TargetKey
			if key == "" {
				key = Target{HostID: r.HostID, MinerID: r.MinerID, DeviceID: r.DeviceID}.Key()
			}
			countResult(&sum, byKey[key].Status)
		}
		return sum, deriveState(sum), nil
	}
	sum := OperationSummary{Total: len(targets)}
	for _, t := range targets {
		r, ok := byKey[t.Key()]
		if !ok {
			r = OperationResult{
				TargetKey: t.Key(),
				HostID:    t.HostID,
				MinerID:   t.MinerID,
				DeviceID:  t.DeviceID,
				Status:    ResultFailed,
				Code:      "missing_result",
				Message:   "执行端未返回该目标结果",
			}
		}
		countResult(&sum, r.Status)
	}
	return sum, deriveState(sum), nil
}

func countResult(sum *OperationSummary, status string) {
	switch status {
	case ResultOK:
		sum.OK++
	case ResultSkipped:
		sum.Skipped++
	default:
		sum.Failed++
	}
}

func deriveState(sum OperationSummary) string {
	if sum.Total > 0 && sum.OK == sum.Total {
		return StateSucceeded
	}
	if sum.OK > 0 {
		return StatePartial
	}
	return StateFailed
}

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
