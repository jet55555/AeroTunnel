package gpuagent

import (
	"context"
	"errors"

	"aerotunnel/internal/gpucontrol"
)

const bNameNVML = "nvml"

var (
	ErrTuningUnsupported = errors.New("当前 GPU 后端不支持该调参项")
	ErrTuningInvalid     = errors.New("调参参数无效")
)

// TuningRequest is the validated change set passed to a TuningBackend.
type TuningRequest struct {
	PowerLimitWatts  *int64
	FanMode          string
	FanPercent       *int64
	CoreOffsetMHz    *int64
	MemOffsetMHz     *int64
	CoreClockLockMHz *int64
	MemClockLockMHz  *int64
}

// TuningBackend abstracts GPU vendor tools. Probe is read-only; Apply/Restore
// must only emit fixed whitelisted commands with explicit argument arrays and
// must return ErrTuningUnsupported for capabilities not implemented.
type TuningBackend interface {
	Name() string
	Probe(ctx context.Context) ([]gpucontrol.GPUDevice, error)
	Apply(ctx context.Context, deviceID string, req TuningRequest) error
	Restore(ctx context.Context, deviceID string, baseline TuningBaseline) error
}
