//go:build !windows

package gpuagent

import (
	"context"

	"aerotunnel/internal/gpucontrol"
)

// NVMLBackend is Windows-only for now. On other platforms it reports no
// devices so the nvidia-smi backend (and existing Linux behavior) stays in
// effect.
type NVMLBackend struct {
	Runner CommandRunner
}

func (b *NVMLBackend) Name() string { return bNameNVML }

func (b *NVMLBackend) Probe(ctx context.Context) ([]gpucontrol.GPUDevice, error) {
	return nil, nil
}

func (b *NVMLBackend) Apply(ctx context.Context, deviceID string, req TuningRequest) error {
	return ErrTuningUnsupported
}

func (b *NVMLBackend) Restore(ctx context.Context, deviceID string, baseline TuningBaseline) error {
	return ErrTuningUnsupported
}
