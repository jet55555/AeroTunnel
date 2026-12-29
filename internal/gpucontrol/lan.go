package gpucontrol

import "errors"

// LAN request/response DTOs exchanged between the site GPU gateway and a LAN
// GPU Agent. All endpoints are authenticated by SignLANRequest/VerifyLANRequest
// and responses are signed with SignLANResponse/VerifyLANResponse.

type LANHello struct {
	HostID       string           `json:"host_id"`
	Hostname     string           `json:"hostname"`
	DisplayName  string           `json:"display_name,omitempty"`
	AgentVersion string           `json:"agent_version"`
	Capabilities HostCapabilities `json:"capabilities"`
	Miners       []string         `json:"miners,omitempty"`
}

type LANRebootRequest struct {
	DelaySec int `json:"delay_sec"`
}

type LANTemplateApplyRequest struct {
	Sealed string `json:"sealed"`
}

type TuningApplyRequest struct {
	DeviceID         string `json:"device_id"`
	PowerLimitWatts  *int64 `json:"power_limit_watts,omitempty"`
	FanMode          string `json:"fan_mode,omitempty"`
	FanPercent       *int64 `json:"fan_percent,omitempty"`
	CoreOffsetMHz    *int64 `json:"core_offset_mhz,omitempty"`
	MemOffsetMHz     *int64 `json:"mem_offset_mhz,omitempty"`
	CoreClockLockMHz *int64 `json:"core_clock_lock_mhz,omitempty"`
	MemClockLockMHz  *int64 `json:"mem_clock_lock_mhz,omitempty"`
}

type TuningResetRequest struct {
	DeviceID string `json:"device_id,omitempty"`
}

type LANActionResult struct {
	HostID     string `json:"host_id,omitempty"`
	MinerID    string `json:"miner_id,omitempty"`
	DeviceID   string `json:"device_id,omitempty"`
	Status     string `json:"status"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
	RolledBack bool   `json:"rolled_back,omitempty"`
}

type LANResponse struct {
	OK        bool               `json:"ok"`
	ErrorCode string             `json:"error_code,omitempty"`
	Error     string             `json:"error,omitempty"`
	Hello     *LANHello          `json:"hello,omitempty"`
	Inventory *InventorySnapshot `json:"inventory,omitempty"`
	Result    *LANActionResult   `json:"result,omitempty"`
}

// ValidateTuningApplyRequest performs the immediate syntactic/range validation
// for a GPU tuning request. The GPU Agent's probed capability ranges and
// configured guard rails remain the final authority.
func ValidateTuningApplyRequest(req TuningApplyRequest) error {
	if !ValidDeviceID(req.DeviceID) {
		return errors.New("device_id 无效")
	}
	if req.PowerLimitWatts == nil && req.FanMode == "" && req.FanPercent == nil &&
		req.CoreOffsetMHz == nil && req.MemOffsetMHz == nil &&
		req.CoreClockLockMHz == nil && req.MemClockLockMHz == nil {
		return errors.New("至少需要一项调参参数")
	}
	if req.PowerLimitWatts != nil && (*req.PowerLimitWatts < 50 || *req.PowerLimitWatts > 1200) {
		return errors.New("功耗墙必须在 50-1200 之间")
	}
	switch req.FanMode {
	case "":
		if req.FanPercent != nil {
			return errors.New("fan_percent 必须与 fan_mode 一起提供")
		}
	case "auto":
		if req.FanPercent != nil {
			return errors.New("auto 风扇模式不能指定 fan_percent")
		}
	case "manual":
		if req.FanPercent == nil || *req.FanPercent < 20 || *req.FanPercent > 100 {
			return errors.New("手动风扇转速必须在 20-100 之间")
		}
	default:
		return errors.New("fan_mode 必须是 auto 或 manual")
	}
	if req.CoreOffsetMHz != nil && (*req.CoreOffsetMHz < -500 || *req.CoreOffsetMHz > 300) {
		return errors.New("核心频率偏移必须在 -500 到 300 之间")
	}
	if req.MemOffsetMHz != nil && (*req.MemOffsetMHz < -1000 || *req.MemOffsetMHz > 1500) {
		return errors.New("显存频率偏移必须在 -1000 到 1500 之间")
	}
	if req.CoreClockLockMHz != nil && (*req.CoreClockLockMHz < 300 || *req.CoreClockLockMHz > 3500) {
		return errors.New("核心锁频必须在 300 到 3500 MHz 之间")
	}
	if req.MemClockLockMHz != nil && (*req.MemClockLockMHz < 400 || *req.MemClockLockMHz > 16000) {
		return errors.New("显存锁频必须在 400 到 16000 MHz 之间")
	}
	return nil
}
