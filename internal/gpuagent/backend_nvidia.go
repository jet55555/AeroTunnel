package gpuagent

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"aerotunnel/internal/gpucontrol"
)

const nvidiaSMIQuery = "index,name,driver_version,memory.total,temperature.gpu,fan.speed,power.draw,power.limit,power.min_limit,power.max_limit,utilization.gpu,clocks.current.graphics,clocks.current.memory"

const (
	nvidiaCoreLockMin = int64(300)
	nvidiaCoreLockMax = int64(3500)
	nvidiaMemLockMin  = int64(400)
	nvidiaMemLockMax  = int64(16000)
)

// NVIDIASMIBackend probes NVIDIA GPUs via the standard nvidia-smi CSV query
// and implements native power-limit plus core/memory clock locking (-lgc /
// -lmc with -rgc / -rmc reset). Fan control and clock offsets are reported as
// unsupported by this backend (no fabricated capabilities).
type NVIDIASMIBackend struct {
	Runner CommandRunner
}

func (b *NVIDIASMIBackend) Name() string { return "nvidia-smi" }

func (b *NVIDIASMIBackend) runner() CommandRunner {
	if b != nil && b.Runner != nil {
		return b.Runner
	}
	return ExecRunner{}
}

func (b *NVIDIASMIBackend) Probe(ctx context.Context) ([]gpucontrol.GPUDevice, error) {
	out, _, err := b.runner().Run(ctx, "nvidia-smi", "--query-gpu="+nvidiaSMIQuery, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	return parseNvidiaSMICSV(out)
}

func parseNvidiaSMICSV(out string) ([]gpucontrol.GPUDevice, error) {
	out = strings.TrimSpace(out)
	if out == "" {
		return nil, nil
	}
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	rows, err := r.ReadAll()
	if err != nil {
		return nil, errors.New("nvidia-smi 输出格式无效")
	}
	devices := make([]gpucontrol.GPUDevice, 0, len(rows))
	seen := map[string]bool{}
	for _, rec := range rows {
		if len(rec) < 13 {
			continue
		}
		idx, err := strconv.Atoi(strings.TrimSpace(rec[0]))
		if err != nil || idx < 0 {
			continue
		}
		deviceID := "nvidia:" + strconv.Itoa(idx)
		if seen[deviceID] {
			continue
		}
		seen[deviceID] = true
		dev := gpucontrol.GPUDevice{
			DeviceID:      deviceID,
			Vendor:        "NVIDIA",
			Model:         gpucontrol.CleanText(rec[1], 80),
			DriverVersion: gpucontrol.CleanText(rec[2], 40),
			TempC:         parseNvidiaMetric(rec[4]),
			FanPct:        parseNvidiaMetric(rec[5]),
			PowerW:        parseNvidiaMetric(rec[6]),
			PowerLimitW:   parseNvidiaMetric(rec[7]),
			PowerMinW:     parseNvidiaMetric(rec[8]),
			PowerMaxW:     parseNvidiaMetric(rec[9]),
			UtilPct:       parseNvidiaMetric(rec[10]),
			CoreClockMHz:  parseNvidiaMetric(rec[11]),
			MemClockMHz:   parseNvidiaMetric(rec[12]),
		}
		if v := parseNvidiaMetric(rec[3]); v != nil {
			dev.VRAMMB = int64(math.Round(*v))
		}
		if dev.PowerMinW != nil && dev.PowerMaxW != nil && *dev.PowerMaxW > *dev.PowerMinW {
			minW := int64(math.Round(*dev.PowerMinW))
			maxW := int64(math.Round(*dev.PowerMaxW))
			if minW >= 50 && maxW <= 1200 && minW < maxW {
				dev.TuningCaps.PowerLimit = &gpucontrol.TuningRange{
					Supported: true, Min: minW, Max: maxW, Step: 1, Backend: bNameNvidiaSMI,
				}
				dev.TuningCaps.Reset = true
			}
		}
		// nvidia-smi native clock locking is advertised only when the probe
		// reports readable clocks (N/A rows mean the driver/GPU cannot be
		// managed by nvidia-smi). Final support still depends on driver/GPU
		// acceptance; failures roll back to the captured baseline.
		if dev.CoreClockMHz != nil && *dev.CoreClockMHz > 0 {
			dev.TuningCaps.CoreClockLock = &gpucontrol.TuningRange{
				Supported: true, Min: nvidiaCoreLockMin, Max: nvidiaCoreLockMax, Step: 1, Backend: bNameNvidiaSMI,
			}
		}
		if dev.MemClockMHz != nil && *dev.MemClockMHz > 0 {
			dev.TuningCaps.MemClockLock = &gpucontrol.TuningRange{
				Supported: true, Min: nvidiaMemLockMin, Max: nvidiaMemLockMax, Step: 1, Backend: bNameNvidiaSMI,
			}
		}
		if dev.TuningCaps.CoreClockLock != nil || dev.TuningCaps.MemClockLock != nil {
			dev.TuningCaps.Reset = true
		}
		devices = append(devices, dev)
	}
	return devices, nil
}

const bNameNvidiaSMI = "nvidia-smi"

func parseNvidiaMetric(raw string) *float64 {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(strings.ToLower(s), "n/a") || strings.Contains(strings.ToLower(s), "not supported") || strings.HasPrefix(s, "[") {
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return nil
	}
	return &v
}

func parseNvidiaDeviceIndex(deviceID string) (int, error) {
	if !strings.HasPrefix(deviceID, "nvidia:") {
		return 0, ErrTuningInvalid
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(deviceID, "nvidia:"))
	if err != nil || idx < 0 {
		return 0, ErrTuningInvalid
	}
	return idx, nil
}

func (b *NVIDIASMIBackend) Apply(ctx context.Context, deviceID string, req TuningRequest) error {
	if req.FanMode != "" || req.FanPercent != nil || req.CoreOffsetMHz != nil || req.MemOffsetMHz != nil {
		return ErrTuningUnsupported
	}
	if req.PowerLimitWatts == nil && req.CoreClockLockMHz == nil && req.MemClockLockMHz == nil {
		return ErrTuningUnsupported
	}
	idx, err := parseNvidiaDeviceIndex(deviceID)
	if err != nil {
		return err
	}
	devArg := strconv.Itoa(idx)
	if req.PowerLimitWatts != nil {
		watts := *req.PowerLimitWatts
		if watts < 50 || watts > 1200 {
			return ErrTuningInvalid
		}
		if _, _, err := b.runner().Run(ctx, "nvidia-smi", "-i", devArg, "-pl", strconv.FormatInt(watts, 10)); err != nil {
			return fmt.Errorf("设置功耗墙失败: %w", err)
		}
	}
	if req.CoreClockLockMHz != nil {
		core := *req.CoreClockLockMHz
		if core < nvidiaCoreLockMin || core > nvidiaCoreLockMax {
			return ErrTuningInvalid
		}
		value := fmt.Sprintf("%d,%d", core, core)
		if _, _, err := b.runner().Run(ctx, "nvidia-smi", "-i", devArg, "-lgc", value); err != nil {
			return fmt.Errorf("锁定核心频率失败: %w", err)
		}
	}
	if req.MemClockLockMHz != nil {
		mem := *req.MemClockLockMHz
		if mem < nvidiaMemLockMin || mem > nvidiaMemLockMax {
			return ErrTuningInvalid
		}
		value := fmt.Sprintf("%d,%d", mem, mem)
		if _, _, err := b.runner().Run(ctx, "nvidia-smi", "-i", devArg, "-lmc", value); err != nil {
			return fmt.Errorf("锁定显存频率失败: %w", err)
		}
	}
	return nil
}

func (b *NVIDIASMIBackend) Restore(ctx context.Context, deviceID string, baseline TuningBaseline) error {
	if baseline.PowerLimitWatts == nil && !baseline.CoreClockReset && !baseline.MemClockReset {
		return ErrTuningUnsupported
	}
	idx, err := parseNvidiaDeviceIndex(deviceID)
	if err != nil {
		return err
	}
	devArg := strconv.Itoa(idx)
	if baseline.PowerLimitWatts != nil {
		watts := *baseline.PowerLimitWatts
		if watts < 50 || watts > 1200 {
			return ErrTuningInvalid
		}
		if _, _, err := b.runner().Run(ctx, "nvidia-smi", "-i", devArg, "-pl", strconv.FormatInt(watts, 10)); err != nil {
			return fmt.Errorf("恢复功耗墙失败: %w", err)
		}
	}
	if baseline.CoreClockReset {
		if _, _, err := b.runner().Run(ctx, "nvidia-smi", "-i", devArg, "-rgc"); err != nil {
			return fmt.Errorf("恢复核心频率失败: %w", err)
		}
	}
	if baseline.MemClockReset {
		if _, _, err := b.runner().Run(ctx, "nvidia-smi", "-i", devArg, "-rmc"); err != nil {
			return fmt.Errorf("恢复显存频率失败: %w", err)
		}
	}
	return nil
}
