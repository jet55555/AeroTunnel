package gpuagent

import (
	"context"

	"aerotunnel/internal/gpucontrol"
)

// AMDSMIBackend performs only tool-presence detection. Device parsing and
// tuning commands differ across amd-smi/rocm-smi releases and will be added
// after verification against a real Windows AMD rig; until then it reports no
// devices and no tuning capabilities rather than guessing command syntax.
type AMDSMIBackend struct {
	Runner CommandRunner
}

func (b *AMDSMIBackend) Name() string { return "amd-smi" }

func (b *AMDSMIBackend) runner() CommandRunner {
	if b != nil && b.Runner != nil {
		return b.Runner
	}
	return ExecRunner{}
}

func (b *AMDSMIBackend) Probe(ctx context.Context) ([]gpucontrol.GPUDevice, error) {
	if _, _, err := b.runner().Run(ctx, "amd-smi", "version"); err != nil {
		return nil, err
	}
	return nil, nil
}

func (b *AMDSMIBackend) Apply(ctx context.Context, deviceID string, req TuningRequest) error {
	return ErrTuningUnsupported
}

func (b *AMDSMIBackend) Restore(ctx context.Context, deviceID string, baseline TuningBaseline) error {
	return ErrTuningUnsupported
}
