//go:build windows

package gpuagent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"syscall"
	"unsafe"

	"aerotunnel/internal/gpucontrol"
)

const (
	nvmlFanPolicyAuto   = 0
	nvmlFanPolicyManual = 1

	nvmlCoreOffsetMin = int64(-500)
	nvmlCoreOffsetMax = int64(300)
	nvmlMemOffsetMin  = int64(-1000)
	nvmlMemOffsetMax  = int64(1500)
	nvmlFanMin        = int64(25)
	nvmlFanMax        = int64(100)
)

// nvmlSession is the narrow NVML surface used by the agent. It is an
// interface so unit tests can inject a fake without loading nvml.dll or
// touching real GPUs.
type nvmlSession interface {
	Close()
	Count() (int, error)
	HandleByIndex(index int) (uintptr, error)

	HasPowerLimit() bool
	SetPowerLimitW(handle uintptr, watts int64) error

	HasGpcOffset() bool
	GetGpcClkOffset(handle uintptr) (int32, error)
	SetGpcClkOffset(handle uintptr, offset int32) error

	HasMemOffset() bool
	GetMemClkOffset(handle uintptr) (int32, error)
	SetMemClkOffset(handle uintptr, offset int32) error

	HasFanControl() bool
	FanCount(handle uintptr) (int, error)
	GetFanSpeed(handle uintptr, fan int) (int, error)
	GetFanPolicy(handle uintptr, fan int) (int, error)
	SetFanPolicy(handle uintptr, fan int, policy int) error
	SetFanSpeed(handle uintptr, fan int, pct int) error
	SetDefaultFanSpeed(handle uintptr, fan int) error

	HasGpuLock() bool
	SetGpuLockedClocks(handle uintptr, minMHz, maxMHz int64) error
	ResetGpuLockedClocks(handle uintptr) error

	HasMemLock() bool
	SetMemLockedClocks(handle uintptr, minMHz, maxMHz int64) error
	ResetMemLockedClocks(handle uintptr) error
}

// NVMLBackend keeps nvidia-smi as the base telemetry probe (so existing
// parsing stays consistent) and overlays NVML capabilities for per-card
// power limits, clock offsets, fan control and clock locks. It only exposes
// fields NVML can actually read and restore; when nvml.dll is missing or
// initialization fails Probe returns no devices so the nvidia-smi backend
// remains the fallback.
type NVMLBackend struct {
	Runner CommandRunner
	// open is overridable in tests.
	open func() (nvmlSession, error)

	mu          sync.Mutex
	unsupported map[string]map[string]bool
}

func (b *NVMLBackend) markUnsupported(deviceID, field string) {
	if b == nil || deviceID == "" || field == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unsupported == nil {
		b.unsupported = make(map[string]map[string]bool)
	}
	if b.unsupported[deviceID] == nil {
		b.unsupported[deviceID] = make(map[string]bool)
	}
	b.unsupported[deviceID][field] = true
}

func (b *NVMLBackend) isUnsupported(deviceID, field string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.unsupported[deviceID][field]
}

func (b *NVMLBackend) Name() string { return bNameNVML }

func (b *NVMLBackend) runner() CommandRunner {
	if b != nil && b.Runner != nil {
		return b.Runner
	}
	return ExecRunner{}
}

func (b *NVMLBackend) openSession() (nvmlSession, error) {
	if b != nil && b.open != nil {
		return b.open()
	}
	return openRealNVML()
}

func (b *NVMLBackend) Probe(ctx context.Context) ([]gpucontrol.GPUDevice, error) {
	out, _, err := b.runner().Run(ctx, "nvidia-smi", "--query-gpu="+nvidiaSMIQuery, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	devices, err := parseNvidiaSMICSV(out)
	if err != nil || len(devices) == 0 {
		return nil, err
	}
	sess, err := b.openSession()
	if err != nil {
		return nil, nil
	}
	defer sess.Close()
	count, err := sess.Count()
	if err != nil || count <= 0 {
		return nil, nil
	}

	result := make([]gpucontrol.GPUDevice, 0, len(devices))
	for i := range devices {
		dev := devices[i]
		idx, err := parseNvidiaDeviceIndex(dev.DeviceID)
		if err != nil || idx < 0 || idx >= count {
			continue
		}
		handle, err := sess.HandleByIndex(idx)
		if err != nil {
			continue
		}
		caps := gpucontrol.TuningCapabilities{}
		if !b.isUnsupported(dev.DeviceID, "power") && sess.HasPowerLimit() && dev.PowerMinW != nil && dev.PowerMaxW != nil && *dev.PowerMaxW > *dev.PowerMinW {
			minW := int64(math.Round(*dev.PowerMinW))
			maxW := int64(math.Round(*dev.PowerMaxW))
			if minW >= 50 && maxW <= 1200 && minW < maxW {
				caps.PowerLimit = &gpucontrol.TuningRange{
					Supported: true, Min: minW, Max: maxW, Step: 1, Backend: bNameNVML,
				}
				caps.Reset = true
			}
		}
		if !b.isUnsupported(dev.DeviceID, "gpc_offset") && sess.HasGpcOffset() {
			if off, err := sess.GetGpcClkOffset(handle); err == nil {
				v := float64(off)
				dev.CoreOffsetMHz = &v
				caps.CoreClockOffset = &gpucontrol.TuningRange{
					Supported: true, Min: nvmlCoreOffsetMin, Max: nvmlCoreOffsetMax, Step: 5, Backend: bNameNVML,
				}
				caps.Reset = true
			}
		}
		if !b.isUnsupported(dev.DeviceID, "mem_offset") && sess.HasMemOffset() {
			if off, err := sess.GetMemClkOffset(handle); err == nil {
				v := float64(off)
				dev.MemOffsetMHz = &v
				caps.MemClockOffset = &gpucontrol.TuningRange{
					Supported: true, Min: nvmlMemOffsetMin, Max: nvmlMemOffsetMax, Step: 5, Backend: bNameNVML,
				}
				caps.Reset = true
			}
		}
		if !b.isUnsupported(dev.DeviceID, "fan") && sess.HasFanControl() {
			if fans, ferr := sess.FanCount(handle); ferr == nil && fans > 0 {
				if pct, serr := sess.GetFanSpeed(handle, 0); serr == nil {
					fv := float64(pct)
					if dev.FanPct == nil {
						dev.FanPct = &fv
					}
					caps.Fan = &gpucontrol.TuningRange{
						Supported: true, Min: nvmlFanMin, Max: nvmlFanMax, Step: 1, Backend: bNameNVML,
					}
					caps.Reset = true
					if pol, perr := sess.GetFanPolicy(handle, 0); perr == nil {
						if pol == nvmlFanPolicyManual {
							dev.FanMode = "manual"
						} else {
							dev.FanMode = "auto"
						}
					}
				}
			}
		}
		if !b.isUnsupported(dev.DeviceID, "core_lock") && sess.HasGpuLock() && dev.CoreClockMHz != nil && *dev.CoreClockMHz > 0 {
			caps.CoreClockLock = &gpucontrol.TuningRange{
				Supported: true, Min: nvidiaCoreLockMin, Max: nvidiaCoreLockMax, Step: 1, Backend: bNameNVML,
			}
			caps.Reset = true
		}
		if !b.isUnsupported(dev.DeviceID, "mem_lock") && sess.HasMemLock() && dev.MemClockMHz != nil && *dev.MemClockMHz > 0 {
			caps.MemClockLock = &gpucontrol.TuningRange{
				Supported: true, Min: nvidiaMemLockMin, Max: nvidiaMemLockMax, Step: 1, Backend: bNameNVML,
			}
			caps.Reset = true
		}
		if !hasAnyTuningCapWithCaps(caps) {
			// Let the nvidia-smi backend handle devices NVML cannot manage.
			continue
		}
		dev.TuningCaps = caps
		result = append(result, dev)
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

func hasAnyTuningCapWithCaps(c gpucontrol.TuningCapabilities) bool {
	for _, r := range []*gpucontrol.TuningRange{c.PowerLimit, c.Fan, c.CoreClockOffset, c.MemClockOffset, c.CoreClockLock, c.MemClockLock} {
		if r != nil && r.Supported {
			return true
		}
	}
	return false
}

func (b *NVMLBackend) Apply(ctx context.Context, deviceID string, req TuningRequest) error {
	if req.PowerLimitWatts == nil && req.FanMode == "" && req.FanPercent == nil &&
		req.CoreOffsetMHz == nil && req.MemOffsetMHz == nil &&
		req.CoreClockLockMHz == nil && req.MemClockLockMHz == nil {
		return ErrTuningUnsupported
	}
	idx, err := parseNvidiaDeviceIndex(deviceID)
	if err != nil {
		return err
	}
	sess, err := b.openSession()
	if err != nil {
		return fmt.Errorf("%w: NVML 不可用: %v", ErrTuningUnsupported, err)
	}
	defer sess.Close()
	handle, err := sess.HandleByIndex(idx)
	if err != nil {
		return err
	}
	if req.PowerLimitWatts != nil {
		watts := *req.PowerLimitWatts
		if watts < 50 || watts > 1200 {
			return ErrTuningInvalid
		}
		if !sess.HasPowerLimit() {
			b.markUnsupported(deviceID, "power")
			return ErrTuningUnsupported
		}
		if err := sess.SetPowerLimitW(handle, watts); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "power")
			}
			return fmt.Errorf("设置功耗墙失败: %w", err)
		}
	}
	if req.FanMode != "" || req.FanPercent != nil {
		if !sess.HasFanControl() {
			b.markUnsupported(deviceID, "fan")
			return ErrTuningUnsupported
		}
		fans, err := sess.FanCount(handle)
		if err != nil {
			return fmt.Errorf("读取风扇数量失败: %w", err)
		}
		if fans <= 0 {
			fans = 1
		}
		switch req.FanMode {
		case "manual":
			if req.FanPercent == nil {
				return ErrTuningInvalid
			}
			pct := int(*req.FanPercent)
			if pct < int(nvmlFanMin) || pct > int(nvmlFanMax) {
				return ErrTuningInvalid
			}
			for fan := 0; fan < fans; fan++ {
				if err := sess.SetFanPolicy(handle, fan, nvmlFanPolicyManual); err != nil {
					if errors.Is(err, ErrTuningUnsupported) {
						b.markUnsupported(deviceID, "fan")
					}
					return fmt.Errorf("设置风扇策略失败: %w", err)
				}
				if err := sess.SetFanSpeed(handle, fan, pct); err != nil {
					if errors.Is(err, ErrTuningUnsupported) {
						b.markUnsupported(deviceID, "fan")
					}
					return fmt.Errorf("设置风扇转速失败: %w", err)
				}
			}
		case "auto":
			for fan := 0; fan < fans; fan++ {
				// Some drivers reject explicit policy writes for auto fans while
				// still accepting the dedicated default-fan reset. Treat policy
				// write as best effort and rely on SetDefaultFanSpeed.
				if err := sess.SetFanPolicy(handle, fan, nvmlFanPolicyAuto); err != nil && !errors.Is(err, ErrTuningUnsupported) {
					return fmt.Errorf("恢复自动风扇策略失败: %w", err)
				}
				if err := sess.SetDefaultFanSpeed(handle, fan); err != nil {
					if errors.Is(err, ErrTuningUnsupported) {
						b.markUnsupported(deviceID, "fan")
					}
					return fmt.Errorf("恢复自动风扇转速失败: %w", err)
				}
			}
		default:
			return ErrTuningInvalid
		}
	}
	if req.CoreOffsetMHz != nil {
		off := *req.CoreOffsetMHz
		if off < nvmlCoreOffsetMin || off > nvmlCoreOffsetMax {
			return ErrTuningInvalid
		}
		if !sess.HasGpcOffset() {
			b.markUnsupported(deviceID, "gpc_offset")
			return ErrTuningUnsupported
		}
		if err := sess.SetGpcClkOffset(handle, int32(off)); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "gpc_offset")
			}
			return fmt.Errorf("设置核心频率偏移失败: %w", err)
		}
	}
	if req.MemOffsetMHz != nil {
		off := *req.MemOffsetMHz
		if off < nvmlMemOffsetMin || off > nvmlMemOffsetMax {
			return ErrTuningInvalid
		}
		if !sess.HasMemOffset() {
			b.markUnsupported(deviceID, "mem_offset")
			return ErrTuningUnsupported
		}
		if err := sess.SetMemClkOffset(handle, int32(off)); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "mem_offset")
			}
			return fmt.Errorf("设置显存频率偏移失败: %w", err)
		}
	}
	if req.CoreClockLockMHz != nil {
		mhz := *req.CoreClockLockMHz
		if mhz < nvidiaCoreLockMin || mhz > nvidiaCoreLockMax {
			return ErrTuningInvalid
		}
		if !sess.HasGpuLock() {
			b.markUnsupported(deviceID, "core_lock")
			return ErrTuningUnsupported
		}
		if err := sess.SetGpuLockedClocks(handle, mhz, mhz); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "core_lock")
			}
			return fmt.Errorf("锁定核心频率失败: %w", err)
		}
	}
	if req.MemClockLockMHz != nil {
		mhz := *req.MemClockLockMHz
		if mhz < nvidiaMemLockMin || mhz > nvidiaMemLockMax {
			return ErrTuningInvalid
		}
		if !sess.HasMemLock() {
			b.markUnsupported(deviceID, "mem_lock")
			return ErrTuningUnsupported
		}
		if err := sess.SetMemLockedClocks(handle, mhz, mhz); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "mem_lock")
			}
			return fmt.Errorf("锁定显存频率失败: %w", err)
		}
	}
	return nil
}

func (b *NVMLBackend) Restore(ctx context.Context, deviceID string, baseline TuningBaseline) error {
	hasFan := baseline.FanMode != "" || baseline.FanPct != nil
	if baseline.PowerLimitWatts == nil && !hasFan &&
		baseline.CoreOffsetMHz == nil && baseline.MemOffsetMHz == nil &&
		!baseline.CoreClockReset && !baseline.MemClockReset {
		return ErrTuningUnsupported
	}
	idx, err := parseNvidiaDeviceIndex(deviceID)
	if err != nil {
		return err
	}
	sess, err := b.openSession()
	if err != nil {
		return fmt.Errorf("%w: NVML 不可用: %v", ErrTuningUnsupported, err)
	}
	defer sess.Close()
	handle, err := sess.HandleByIndex(idx)
	if err != nil {
		return err
	}
	if baseline.PowerLimitWatts != nil {
		watts := *baseline.PowerLimitWatts
		if watts < 50 || watts > 1200 {
			return ErrTuningInvalid
		}
		if !sess.HasPowerLimit() {
			b.markUnsupported(deviceID, "power")
		} else if err := sess.SetPowerLimitW(handle, watts); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "power")
			} else {
				return fmt.Errorf("恢复功耗墙失败: %w", err)
			}
		}
	}
	if hasFan {
		if !sess.HasFanControl() {
			b.markUnsupported(deviceID, "fan")
		} else {
			fans, ferr := sess.FanCount(handle)
			if ferr != nil && !errors.Is(ferr, ErrTuningUnsupported) {
				return fmt.Errorf("读取风扇数量失败: %w", ferr)
			}
			if errors.Is(ferr, ErrTuningUnsupported) || fans <= 0 {
				fans = 1
			}
			manual := baseline.FanMode == "manual"
			if manual && baseline.FanPct == nil {
				return ErrTuningInvalid
			}
			fanUnsupported := false
			for fan := 0; fan < fans; fan++ {
				if manual {
					pct := int(*baseline.FanPct)
					if err := sess.SetFanPolicy(handle, fan, nvmlFanPolicyManual); err != nil {
						if errors.Is(err, ErrTuningUnsupported) {
							fanUnsupported = true
							break
						}
						return fmt.Errorf("恢复手动风扇策略失败: %w", err)
					}
					if err := sess.SetFanSpeed(handle, fan, pct); err != nil {
						if errors.Is(err, ErrTuningUnsupported) {
							fanUnsupported = true
							break
						}
						return fmt.Errorf("恢复手动风扇转速失败: %w", err)
					}
				} else {
					if err := sess.SetFanPolicy(handle, fan, nvmlFanPolicyAuto); err != nil && !errors.Is(err, ErrTuningUnsupported) {
						return fmt.Errorf("恢复自动风扇策略失败: %w", err)
					}
					if err := sess.SetDefaultFanSpeed(handle, fan); err != nil && !errors.Is(err, ErrTuningUnsupported) {
						return fmt.Errorf("恢复自动风扇转速失败: %w", err)
					}
				}
			}
			if fanUnsupported {
				b.markUnsupported(deviceID, "fan")
			}
		}
	}
	if baseline.CoreOffsetMHz != nil {
		if !sess.HasGpcOffset() {
			b.markUnsupported(deviceID, "gpc_offset")
		} else if err := sess.SetGpcClkOffset(handle, int32(*baseline.CoreOffsetMHz)); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "gpc_offset")
			} else {
				return fmt.Errorf("恢复核心频率偏移失败: %w", err)
			}
		}
	}
	if baseline.MemOffsetMHz != nil {
		if !sess.HasMemOffset() {
			b.markUnsupported(deviceID, "mem_offset")
		} else if err := sess.SetMemClkOffset(handle, int32(*baseline.MemOffsetMHz)); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "mem_offset")
			} else {
				return fmt.Errorf("恢复显存频率偏移失败: %w", err)
			}
		}
	}
	if baseline.CoreClockReset {
		if !sess.HasGpuLock() {
			b.markUnsupported(deviceID, "core_lock")
		} else if err := sess.ResetGpuLockedClocks(handle); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "core_lock")
			} else {
				return fmt.Errorf("恢复核心频率失败: %w", err)
			}
		}
	}
	if baseline.MemClockReset {
		if !sess.HasMemLock() {
			b.markUnsupported(deviceID, "mem_lock")
		} else if err := sess.ResetMemLockedClocks(handle); err != nil {
			if errors.Is(err, ErrTuningUnsupported) {
				b.markUnsupported(deviceID, "mem_lock")
			} else {
				return fmt.Errorf("恢复显存频率失败: %w", err)
			}
		}
	}
	return nil
}

// realNVMLSession wraps nvml.dll through Go's syscall package (no CGO).
type realNVMLSession struct {
	dll      *syscall.LazyDLL
	shutdown *syscall.LazyProc

	countProc  *syscall.LazyProc
	handleProc *syscall.LazyProc

	setPowerProc *syscall.LazyProc

	getGpcOffsetProc *syscall.LazyProc
	setGpcOffsetProc *syscall.LazyProc
	getMemOffsetProc *syscall.LazyProc
	setMemOffsetProc *syscall.LazyProc

	getFanCountProc     *syscall.LazyProc
	getFanSpeedProc     *syscall.LazyProc
	getFanSpeedLegacy   *syscall.LazyProc
	getFanPolicyProc    *syscall.LazyProc
	setFanPolicyProc    *syscall.LazyProc
	setFanSpeedProc     *syscall.LazyProc
	setDefaultFanSpProc *syscall.LazyProc

	setGpuLockProc   *syscall.LazyProc
	resetGpuLockProc *syscall.LazyProc
	setMemLockProc   *syscall.LazyProc
	resetMemLockProc *syscall.LazyProc
}

func findProc(dll *syscall.LazyDLL, names ...string) (*syscall.LazyProc, error) {
	var lastErr error
	for _, name := range names {
		p := dll.NewProc(name)
		if err := p.Find(); err == nil {
			return p, nil
		} else {
			lastErr = err
		}
	}
	return nil, lastErr
}

func findOptionalProc(dll *syscall.LazyDLL, names ...string) *syscall.LazyProc {
	p, err := findProc(dll, names...)
	if err != nil {
		return nil
	}
	return p
}

var realNVMLMu sync.Mutex

func openRealNVML() (nvmlSession, error) {
	realNVMLMu.Lock()
	defer realNVMLMu.Unlock()

	dll := syscall.NewLazyDLL("nvml.dll")
	initProc, err := findProc(dll, "nvmlInit_v2", "nvmlInit")
	if err != nil {
		return nil, fmt.Errorf("加载 nvml.dll 失败: %w", err)
	}
	r1, _, _ := initProc.Call()
	if r1 != 0 {
		return nil, nvmlErr("nvmlInit", r1)
	}
	s := &realNVMLSession{dll: dll}
	s.shutdown, _ = findProc(dll, "nvmlShutdown")
	if s.countProc, err = findProc(dll, "nvmlDeviceGetCount_v2", "nvmlDeviceGetCount"); err != nil {
		s.Close()
		return nil, fmt.Errorf("NVML 缺少设备计数接口: %w", err)
	}
	if s.handleProc, err = findProc(dll, "nvmlDeviceGetHandleByIndex_v2", "nvmlDeviceGetHandleByIndex"); err != nil {
		s.Close()
		return nil, fmt.Errorf("NVML 缺少设备句柄接口: %w", err)
	}
	s.setPowerProc = findOptionalProc(dll, "nvmlDeviceSetPowerManagementLimit")

	s.getGpcOffsetProc = findOptionalProc(dll, "nvmlDeviceGetGpcClkVfOffset")
	s.setGpcOffsetProc = findOptionalProc(dll, "nvmlDeviceSetGpcClkVfOffset")
	s.getMemOffsetProc = findOptionalProc(dll, "nvmlDeviceGetMemClkVfOffset")
	s.setMemOffsetProc = findOptionalProc(dll, "nvmlDeviceSetMemClkVfOffset")

	s.getFanCountProc = findOptionalProc(dll, "nvmlDeviceGetNumFans")
	s.getFanSpeedProc = findOptionalProc(dll, "nvmlDeviceGetFanSpeed_v2")
	s.getFanSpeedLegacy = findOptionalProc(dll, "nvmlDeviceGetFanSpeed")
	s.getFanPolicyProc = findOptionalProc(dll, "nvmlDeviceGetFanControlPolicy_v2", "nvmlDeviceGetFanControlPolicy")
	s.setFanPolicyProc = findOptionalProc(dll, "nvmlDeviceSetFanControlPolicy")
	s.setFanSpeedProc = findOptionalProc(dll, "nvmlDeviceSetFanSpeed_v2")
	s.setDefaultFanSpProc = findOptionalProc(dll, "nvmlDeviceSetDefaultFanSpeed_v2")

	s.setGpuLockProc = findOptionalProc(dll, "nvmlDeviceSetGpuLockedClocks")
	s.resetGpuLockProc = findOptionalProc(dll, "nvmlDeviceResetGpuLockedClocks")
	s.setMemLockProc = findOptionalProc(dll, "nvmlDeviceSetMemoryLockedClocks")
	s.resetMemLockProc = findOptionalProc(dll, "nvmlDeviceResetMemoryLockedClocks")
	return s, nil
}

func nvmlErr(op string, code uintptr) error {
	switch code {
	case 0:
		return nil
	case 3, 13: // NVML_ERROR_NOT_SUPPORTED / NVML_ERROR_FUNCTION_NOT_FOUND
		return fmt.Errorf("%w: %s", ErrTuningUnsupported, op)
	case 4: // NVML_ERROR_NO_PERMISSION
		return fmt.Errorf("%s: 权限不足（请以管理员身份运行 GPU Agent 或客户端）", op)
	case 12: // NVML_ERROR_LIBRARY_NOT_FOUND
		return fmt.Errorf("%w: %s（驱动库未加载）", ErrTuningUnsupported, op)
	default:
		return fmt.Errorf("%s 失败（NVML code %d）", op, code)
	}
}

func (s *realNVMLSession) Close() {
	if s != nil && s.shutdown != nil {
		_, _, _ = s.shutdown.Call()
		s.shutdown = nil
	}
}

func (s *realNVMLSession) Count() (int, error) {
	var n uint32
	r1, _, _ := s.countProc.Call(uintptr(unsafe.Pointer(&n)))
	if err := nvmlErr("读取 NVIDIA 设备数量", r1); err != nil {
		return 0, err
	}
	return int(n), nil
}

func (s *realNVMLSession) HandleByIndex(index int) (uintptr, error) {
	var handle uintptr
	r1, _, _ := s.handleProc.Call(uintptr(index), uintptr(unsafe.Pointer(&handle)))
	if err := nvmlErr("获取 NVIDIA 设备句柄", r1); err != nil {
		return 0, err
	}
	return handle, nil
}

func (s *realNVMLSession) HasPowerLimit() bool { return s.setPowerProc != nil }

func (s *realNVMLSession) SetPowerLimitW(handle uintptr, watts int64) error {
	if s.setPowerProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setPowerProc.Call(handle, uintptr(uint32(watts*1000)))
	return nvmlErr("设置功耗墙", r1)
}

func (s *realNVMLSession) HasGpcOffset() bool {
	return s.getGpcOffsetProc != nil && s.setGpcOffsetProc != nil
}

func (s *realNVMLSession) GetGpcClkOffset(handle uintptr) (int32, error) {
	var off int32
	if s.getGpcOffsetProc == nil {
		return 0, ErrTuningUnsupported
	}
	r1, _, _ := s.getGpcOffsetProc.Call(handle, uintptr(unsafe.Pointer(&off)))
	if err := nvmlErr("读取核心频率偏移", r1); err != nil {
		return 0, err
	}
	return off, nil
}

func (s *realNVMLSession) SetGpcClkOffset(handle uintptr, offset int32) error {
	if s.setGpcOffsetProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setGpcOffsetProc.Call(handle, uintptr(offset))
	return nvmlErr("设置核心频率偏移", r1)
}

func (s *realNVMLSession) HasMemOffset() bool {
	return s.getMemOffsetProc != nil && s.setMemOffsetProc != nil
}

func (s *realNVMLSession) GetMemClkOffset(handle uintptr) (int32, error) {
	var off int32
	if s.getMemOffsetProc == nil {
		return 0, ErrTuningUnsupported
	}
	r1, _, _ := s.getMemOffsetProc.Call(handle, uintptr(unsafe.Pointer(&off)))
	if err := nvmlErr("读取显存频率偏移", r1); err != nil {
		return 0, err
	}
	return off, nil
}

func (s *realNVMLSession) SetMemClkOffset(handle uintptr, offset int32) error {
	if s.setMemOffsetProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setMemOffsetProc.Call(handle, uintptr(offset))
	return nvmlErr("设置显存频率偏移", r1)
}

func (s *realNVMLSession) HasFanControl() bool {
	canRead := s.getFanSpeedProc != nil || s.getFanSpeedLegacy != nil
	return canRead && s.setFanSpeedProc != nil && s.setFanPolicyProc != nil && s.setDefaultFanSpProc != nil && s.getFanPolicyProc != nil
}

func (s *realNVMLSession) FanCount(handle uintptr) (int, error) {
	if s.getFanCountProc == nil {
		return 1, nil
	}
	var n uint32
	r1, _, _ := s.getFanCountProc.Call(handle, uintptr(unsafe.Pointer(&n)))
	if err := nvmlErr("读取风扇数量", r1); err != nil {
		if errors.Is(err, ErrTuningUnsupported) {
			return 1, nil
		}
		return 0, err
	}
	return int(n), nil
}

func (s *realNVMLSession) GetFanSpeed(handle uintptr, fan int) (int, error) {
	var pct uint32
	if s.getFanSpeedProc != nil {
		r1, _, _ := s.getFanSpeedProc.Call(handle, uintptr(fan), uintptr(unsafe.Pointer(&pct)))
		if err := nvmlErr("读取风扇转速", r1); err != nil {
			return 0, err
		}
		return int(pct), nil
	}
	if s.getFanSpeedLegacy != nil {
		r1, _, _ := s.getFanSpeedLegacy.Call(handle, uintptr(unsafe.Pointer(&pct)))
		if err := nvmlErr("读取风扇转速", r1); err != nil {
			return 0, err
		}
		return int(pct), nil
	}
	return 0, ErrTuningUnsupported
}

func (s *realNVMLSession) GetFanPolicy(handle uintptr, fan int) (int, error) {
	if s.getFanPolicyProc == nil {
		return nvmlFanPolicyAuto, ErrTuningUnsupported
	}
	var pol uint32
	r1, _, _ := s.getFanPolicyProc.Call(handle, uintptr(fan), uintptr(unsafe.Pointer(&pol)))
	if err := nvmlErr("读取风扇策略", r1); err != nil {
		return 0, err
	}
	return int(pol), nil
}

func (s *realNVMLSession) SetFanPolicy(handle uintptr, fan int, policy int) error {
	if s.setFanPolicyProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setFanPolicyProc.Call(handle, uintptr(fan), uintptr(uint32(policy)))
	return nvmlErr("设置风扇策略", r1)
}

func (s *realNVMLSession) SetFanSpeed(handle uintptr, fan int, pct int) error {
	if s.setFanSpeedProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setFanSpeedProc.Call(handle, uintptr(fan), uintptr(uint32(pct)))
	return nvmlErr("设置风扇转速", r1)
}

func (s *realNVMLSession) SetDefaultFanSpeed(handle uintptr, fan int) error {
	if s.setDefaultFanSpProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setDefaultFanSpProc.Call(handle, uintptr(fan))
	return nvmlErr("恢复自动风扇", r1)
}

func (s *realNVMLSession) HasGpuLock() bool {
	return s.setGpuLockProc != nil && s.resetGpuLockProc != nil
}

func (s *realNVMLSession) SetGpuLockedClocks(handle uintptr, minMHz, maxMHz int64) error {
	if s.setGpuLockProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setGpuLockProc.Call(handle, uintptr(uint32(minMHz)), uintptr(uint32(maxMHz)))
	return nvmlErr("锁定核心频率", r1)
}

func (s *realNVMLSession) ResetGpuLockedClocks(handle uintptr) error {
	if s.resetGpuLockProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.resetGpuLockProc.Call(handle)
	return nvmlErr("恢复核心频率", r1)
}

func (s *realNVMLSession) HasMemLock() bool {
	return s.setMemLockProc != nil && s.resetMemLockProc != nil
}

func (s *realNVMLSession) SetMemLockedClocks(handle uintptr, minMHz, maxMHz int64) error {
	if s.setMemLockProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.setMemLockProc.Call(handle, uintptr(uint32(minMHz)), uintptr(uint32(maxMHz)))
	return nvmlErr("锁定显存频率", r1)
}

func (s *realNVMLSession) ResetMemLockedClocks(handle uintptr) error {
	if s.resetMemLockProc == nil {
		return ErrTuningUnsupported
	}
	r1, _, _ := s.resetMemLockProc.Call(handle)
	return nvmlErr("恢复显存频率", r1)
}
