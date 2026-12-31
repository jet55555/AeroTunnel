package gpuagent

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"aerotunnel/internal/gpucontrol"
)

func (a *Agent) probeGPUs(ctx context.Context) ([]gpucontrol.GPUDevice, []string) {
	var devices []gpucontrol.GPUDevice
	var backendNames []string
	seenDevice := make(map[string]bool)
	seenBackend := make(map[string]bool)
	for _, b := range a.backends {
		pctx, cancel := context.WithTimeout(ctx, a.cfg.probeTimeout)
		devs, err := b.Probe(pctx)
		cancel()
		if err != nil || len(devs) == 0 {
			continue
		}
		if !seenBackend[b.Name()] {
			seenBackend[b.Name()] = true
			backendNames = append(backendNames, b.Name())
		}
		for _, d := range devs {
			if d.DeviceID == "" || seenDevice[d.DeviceID] {
				continue
			}
			seenDevice[d.DeviceID] = true
			devices = append(devices, d)
		}
	}
	return devices, backendNames
}

func hasAnyTuningCap(d gpucontrol.GPUDevice) bool {
	c := d.TuningCaps
	for _, r := range []*gpucontrol.TuningRange{c.PowerLimit, c.Fan, c.CoreClockOffset, c.MemClockOffset, c.CoreClockLock, c.MemClockLock} {
		if r != nil && r.Supported {
			return true
		}
	}
	return false
}

func anyDeviceTunable(devices []gpucontrol.GPUDevice) bool {
	for _, d := range devices {
		if hasAnyTuningCap(d) {
			return true
		}
	}
	return false
}

func deviceAllowed(list []string, deviceID string) bool {
	for _, d := range list {
		if d == deviceID {
			return true
		}
	}
	return false
}

func roundMetric(v *float64) *int64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return nil
	}
	x := int64(math.Round(*v))
	return &x
}

func tuneResult(hostID, deviceID, status, code, message string, rolledBack bool) gpucontrol.LANActionResult {
	return gpucontrol.LANActionResult{
		HostID: hostID, DeviceID: deviceID, Status: status, Code: code, Message: message, RolledBack: rolledBack,
	}
}

type tuningPlan struct {
	backendName string
	baseline    TuningBaseline
	rangeNote   string
}

// validateTuningCaps checks every requested change against the probed device
// capability ranges and the configured guard rails. It returns a failure code
// and user-facing message on violation.
func validateTuningCaps(device gpucontrol.GPUDevice, req gpucontrol.TuningApplyRequest, guards TuningGuards) (backendName string, code string, message string) {
	caps := device.TuningCaps
	var backends []string
	addBackend := func(r *gpucontrol.TuningRange, field string) bool {
		if r == nil || !r.Supported {
			code = "capability_unsupported"
			message = fmt.Sprintf("当前工具不支持调整%s", field)
			return false
		}
		if r.Backend == "" {
			code = "capability_unsupported"
			message = fmt.Sprintf("%s缺少可用后端信息", field)
			return false
		}
		if len(backends) > 0 && backends[0] != r.Backend {
			code = "backend_conflict"
			message = "所选调参项需要不同后端，暂不支持组合执行"
			return false
		}
		backends = append(backends, r.Backend)
		return true
	}
	if req.PowerLimitWatts != nil {
		r := caps.PowerLimit
		if !addBackend(r, "功耗墙") {
			return "", code, message
		}
		lo := r.Min
		if int64(guards.MinPowerLimitWatts) > lo {
			lo = int64(guards.MinPowerLimitWatts)
		}
		hi := r.Max
		if guards.MaxPowerLimitWatts > 0 && int64(guards.MaxPowerLimitWatts) < hi {
			hi = int64(guards.MaxPowerLimitWatts)
		}
		if *req.PowerLimitWatts < lo || *req.PowerLimitWatts > hi {
			return "", "out_of_range", fmt.Sprintf("功耗墙超出允许范围（%d-%d W）", lo, hi)
		}
	}
	if req.FanMode != "" {
		r := caps.Fan
		if !addBackend(r, "风扇") {
			return "", code, message
		}
		if req.FanMode == "manual" {
			lo := r.Min
			if lo < 20 {
				lo = 20
			}
			hi := r.Max
			if hi > 100 {
				hi = 100
			}
			if req.FanPercent == nil || *req.FanPercent < lo || *req.FanPercent > hi {
				return "", "out_of_range", fmt.Sprintf("风扇转速超出允许范围（%d-%d%%）", lo, hi)
			}
		}
	}
	if req.CoreOffsetMHz != nil {
		r := caps.CoreClockOffset
		if !addBackend(r, "核心频率偏移") {
			return "", code, message
		}
		if *req.CoreOffsetMHz < r.Min || *req.CoreOffsetMHz > r.Max {
			return "", "out_of_range", fmt.Sprintf("核心频率偏移超出允许范围（%d 到 %d MHz）", r.Min, r.Max)
		}
	}
	if req.MemOffsetMHz != nil {
		r := caps.MemClockOffset
		if !addBackend(r, "显存频率偏移") {
			return "", code, message
		}
		if *req.MemOffsetMHz < r.Min || *req.MemOffsetMHz > r.Max {
			return "", "out_of_range", fmt.Sprintf("显存频率偏移超出允许范围（%d 到 %d MHz）", r.Min, r.Max)
		}
	}
	if req.CoreClockLockMHz != nil {
		r := caps.CoreClockLock
		if !addBackend(r, "核心锁频") {
			return "", code, message
		}
		if *req.CoreClockLockMHz < r.Min || *req.CoreClockLockMHz > r.Max {
			return "", "out_of_range", fmt.Sprintf("核心锁频超出允许范围（%d 到 %d MHz）", r.Min, r.Max)
		}
	}
	if req.MemClockLockMHz != nil {
		r := caps.MemClockLock
		if !addBackend(r, "显存锁频") {
			return "", code, message
		}
		if *req.MemClockLockMHz < r.Min || *req.MemClockLockMHz > r.Max {
			return "", "out_of_range", fmt.Sprintf("显存锁频超出允许范围（%d 到 %d MHz）", r.Min, r.Max)
		}
	}
	if len(backends) == 0 {
		return "", "invalid_params", "至少需要一项调参参数"
	}
	return backends[0], "", ""
}

func (a *Agent) backendByName(name string) TuningBackend {
	for _, b := range a.backends {
		if b.Name() == name {
			return b
		}
	}
	return nil
}

func (a *Agent) findDevice(ctx context.Context, deviceID string) (gpucontrol.GPUDevice, bool) {
	devices, _ := a.probeGPUs(ctx)
	for _, d := range devices {
		if d.DeviceID == deviceID {
			return d, true
		}
	}
	return gpucontrol.GPUDevice{}, false
}

func (a *Agent) applyTuning(ctx context.Context, req gpucontrol.TuningApplyRequest) gpucontrol.LANActionResult {
	if err := gpucontrol.ValidateTuningApplyRequest(req); err != nil {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "invalid_params", err.Error(), false)
	}
	// An empty allowed_devices list means "no explicit per-device restriction"
	// (the global allow_tuning gate still applies). Non-empty lists stay strict.
	if len(a.cfg.TuningGuards.AllowedDevices) > 0 && !deviceAllowed(a.cfg.TuningGuards.AllowedDevices, req.DeviceID) {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "device_not_allowed", "该设备未加入 Agent 调参白名单", false)
	}
	device, ok := a.findDevice(ctx, req.DeviceID)
	if !ok {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "device_not_found", "未找到目标 GPU 设备", false)
	}
	backendName, code, msg := validateTuningCaps(device, req, a.cfg.TuningGuards)
	if code != "" {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, code, msg, false)
	}
	backend := a.backendByName(backendName)
	if backend == nil {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "backend_unavailable", "调参后端不可用", false)
	}

	baseline, exists := a.state.Baseline(req.DeviceID)
	if exists {
		if baseline.Backend != "" && baseline.Backend != backendName {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "baseline_backend_mismatch", "已保存的基线来自其他后端，请先恢复基线", false)
		}
		if baseline.Backend == "" {
			baseline.Backend = backendName
		}
	} else {
		now := a.now()
		baseline = TuningBaseline{
			Backend:         backendName,
			PowerLimitWatts: roundMetric(device.PowerLimitW),
			FanMode:         device.FanMode,
			FanPct:          roundMetric(device.FanPct),
			CoreOffsetMHz:   roundMetric(device.CoreOffsetMHz),
			MemOffsetMHz:    roundMetric(device.MemOffsetMHz),
			CapturedAtTs:    now.Unix(),
		}
	}
	// Ensure every requested field can be restored from the baseline.
	if req.PowerLimitWatts != nil && baseline.PowerLimitWatts == nil {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "baseline_unavailable", "无法读取当前功耗墙，已拒绝调参", false)
	}
	if req.FanMode != "" && baseline.FanPct == nil && baseline.FanMode == "" {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "baseline_unavailable", "无法读取当前风扇状态，已拒绝调参", false)
	}
	// Offsets require a readable baseline through the probe; NVML exposes
	// current offsets and nvidia-smi-only devices leave this field empty.
	if req.CoreOffsetMHz != nil && baseline.CoreOffsetMHz == nil {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "baseline_unavailable", "无法读取当前核心频率偏移，已拒绝调参", false)
	}
	if req.MemOffsetMHz != nil && baseline.MemOffsetMHz == nil {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "baseline_unavailable", "无法读取当前显存频率偏移，已拒绝调参", false)
	}
	// Clock locks cannot be read back through the probe CSV. Restoring a lock
	// baseline issues the backend reset flags (-rgc/-rmc) so the GPU returns
	// to driver-default clock control instead of keeping the AeroTunnel lock.
	if req.CoreClockLockMHz != nil {
		baseline.CoreClockReset = true
	}
	if req.MemClockLockMHz != nil {
		baseline.MemClockReset = true
	}
	if err := a.state.SetBaseline(req.DeviceID, baseline); err != nil {
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "state_save_failed", "保存调参基线失败", false)
	}

	tuneReq := TuningRequest{
		PowerLimitWatts:  req.PowerLimitWatts,
		FanMode:          req.FanMode,
		FanPercent:       req.FanPercent,
		CoreOffsetMHz:    req.CoreOffsetMHz,
		MemOffsetMHz:     req.MemOffsetMHz,
		CoreClockLockMHz: req.CoreClockLockMHz,
		MemClockLockMHz:  req.MemClockLockMHz,
	}
	applyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := backend.Apply(applyCtx, req.DeviceID, tuneReq)
	cancel()
	if err != nil {
		detail := gpucontrol.CleanText(err.Error(), 220)
		restored := a.restoreBaseline(ctx, backend, req.DeviceID, baseline)
		_ = a.state.SetLast(req.DeviceID, TuningLast{Code: "apply_failed", AppliedAt: a.now().Unix()})
		if restored {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "apply_failed_rolled_back", "应用调参失败，已恢复调参前基线："+detail, true)
		}
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "rollback_failed", "应用调参失败且恢复基线失败，请立即人工检查 GPU 状态："+detail, false)
	}

	if mismatch := a.verifyTuningReadback(ctx, backend, req); mismatch != "" {
		restored := a.restoreBaseline(ctx, backend, req.DeviceID, baseline)
		_ = a.state.SetLast(req.DeviceID, TuningLast{Code: "readback_mismatch", AppliedAt: a.now().Unix()})
		if restored {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "readback_mismatch_rolled_back", mismatch+"，已恢复调参前基线", true)
		}
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "rollback_failed", mismatch+"且恢复基线失败，请立即人工检查 GPU 状态", false)
	}
	_ = a.state.SetLast(req.DeviceID, TuningLast{Code: "applied", AppliedAt: a.now().Unix()})
	return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultOK, "applied", "调参已应用并完成回读校验", false)
}

// verifyTuningReadback re-probes the GPU and checks values that the backend
// can report back. Fields without direct readback support are accepted after a
// successful Apply (backends only advertise capabilities they can report).
func (a *Agent) verifyTuningReadback(ctx context.Context, backend TuningBackend, req gpucontrol.TuningApplyRequest) string {
	attempts := 3
	for i := 0; i < attempts; i++ {
		if i > 0 && a.verifyDelay > 0 {
			select {
			case <-time.After(a.verifyDelay):
			case <-ctx.Done():
				return "回读校验超时"
			}
		}
		pctx, cancel := context.WithTimeout(ctx, a.cfg.probeTimeout)
		devs, err := backend.Probe(pctx)
		cancel()
		if err != nil {
			continue
		}
		var found *gpucontrol.GPUDevice
		for j := range devs {
			if devs[j].DeviceID == req.DeviceID {
				found = &devs[j]
				break
			}
		}
		if found == nil {
			continue
		}
		ok := true
		if req.PowerLimitWatts != nil {
			if found.PowerLimitW == nil || math.Abs(*found.PowerLimitW-float64(*req.PowerLimitWatts)) > 1.0 {
				ok = false
			}
		}
		if req.FanMode == "manual" && req.FanPercent != nil {
			if found.FanPct == nil || math.Abs(*found.FanPct-float64(*req.FanPercent)) > 1.0 {
				ok = false
			}
		}
		if req.FanMode == "auto" && found.FanMode != "" && found.FanMode != "auto" {
			ok = false
		}
		if req.CoreOffsetMHz != nil && found.CoreOffsetMHz != nil {
			if math.Abs(*found.CoreOffsetMHz-float64(*req.CoreOffsetMHz)) > 1.0 {
				ok = false
			}
		}
		if req.MemOffsetMHz != nil && found.MemOffsetMHz != nil {
			if math.Abs(*found.MemOffsetMHz-float64(*req.MemOffsetMHz)) > 1.0 {
				ok = false
			}
		}
		if ok {
			return ""
		}
	}
	return "回读值与目标参数不一致"
}

func (a *Agent) restoreBaseline(ctx context.Context, backend TuningBackend, deviceID string, baseline TuningBaseline) bool {
	if backend == nil {
		return false
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := backend.Restore(rctx, deviceID, baseline); err != nil {
		return false
	}
	// Best-effort verification of the restore for fields with readable
	// telemetry. Fields the probe cannot report remain accepted.
	needsCheck := baseline.PowerLimitWatts != nil ||
		(baseline.FanPct != nil && baseline.FanMode == "manual") ||
		baseline.FanMode == "auto" ||
		baseline.CoreOffsetMHz != nil || baseline.MemOffsetMHz != nil
	if !needsCheck {
		return true
	}
	sawMismatch := false
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 && a.verifyDelay > 0 {
			select {
			case <-time.After(a.verifyDelay):
			case <-ctx.Done():
				return false
			}
		}
		pctx, cancel := context.WithTimeout(ctx, a.cfg.probeTimeout)
		devs, err := backend.Probe(pctx)
		cancel()
		if err != nil {
			if sawMismatch {
				continue
			}
			return true
		}
		var found *gpucontrol.GPUDevice
		for i := range devs {
			if devs[i].DeviceID == deviceID {
				found = &devs[i]
				break
			}
		}
		if found == nil {
			if sawMismatch {
				continue
			}
			return true
		}
		mismatch := false
		if baseline.PowerLimitWatts != nil && found.PowerLimitW != nil &&
			math.Abs(*found.PowerLimitW-float64(*baseline.PowerLimitWatts)) > 1.0 {
			mismatch = true
		}
		if baseline.FanMode == "manual" && baseline.FanPct != nil && found.FanPct != nil &&
			math.Abs(*found.FanPct-float64(*baseline.FanPct)) > 1.0 {
			mismatch = true
		}
		if baseline.FanMode == "auto" && found.FanMode != "" && found.FanMode != "auto" {
			mismatch = true
		}
		if baseline.CoreOffsetMHz != nil && found.CoreOffsetMHz != nil &&
			math.Abs(*found.CoreOffsetMHz-float64(*baseline.CoreOffsetMHz)) > 1.0 {
			mismatch = true
		}
		if baseline.MemOffsetMHz != nil && found.MemOffsetMHz != nil &&
			math.Abs(*found.MemOffsetMHz-float64(*baseline.MemOffsetMHz)) > 1.0 {
			mismatch = true
		}
		if !mismatch {
			return true
		}
		sawMismatch = true
	}
	return !sawMismatch
}

func (a *Agent) resetTuning(ctx context.Context, req gpucontrol.TuningResetRequest) gpucontrol.LANActionResult {
	if req.DeviceID != "" {
		if !gpucontrol.ValidDeviceID(req.DeviceID) {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "invalid_params", "device_id 无效", false)
		}
		baseline, ok := a.state.Baseline(req.DeviceID)
		if !ok {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "baseline_not_found", "没有可恢复的调参基线", false)
		}
		backend := a.backendByName(baseline.Backend)
		if backend == nil {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "backend_unavailable", "基线对应的调参后端不可用", false)
		}
		if !a.restoreBaseline(ctx, backend, req.DeviceID, baseline) {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "reset_failed", "恢复基线失败，请人工检查 GPU 状态", false)
		}
		if err := a.state.DeleteBaseline(req.DeviceID); err != nil {
			return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultFailed, "state_save_failed", "基线已恢复但清理状态记录失败", false)
		}
		return tuneResult(a.hostID, req.DeviceID, gpucontrol.ResultOK, "reset_ok", "已恢复调参前基线", false)
	}
	all := a.state.AllBaselines()
	if len(all) == 0 {
		return tuneResult(a.hostID, "", gpucontrol.ResultOK, "reset_ok", "没有需要恢复的调参基线", false)
	}
	ids := make([]string, 0, len(all))
	for id := range all {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	failed := 0
	for _, id := range ids {
		b := all[id]
		backend := a.backendByName(b.Backend)
		if backend == nil || !a.restoreBaseline(ctx, backend, id, b) {
			failed++
			continue
		}
		_ = a.state.DeleteBaseline(id)
	}
	if failed > 0 {
		return tuneResult(a.hostID, "", gpucontrol.ResultFailed, "reset_partial_failed", fmt.Sprintf("%d 个设备恢复基线失败，请人工检查", failed), false)
	}
	return tuneResult(a.hostID, "", gpucontrol.ResultOK, "reset_ok", "已恢复全部设备的调参基线", false)
}
