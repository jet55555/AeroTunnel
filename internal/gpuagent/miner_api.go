package gpuagent

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"aerotunnel/internal/gpucontrol"
)

const maxMinerAPIResponse = 512 << 10

type MinerTelemetry struct {
	APIOK          bool
	Active         bool
	Algorithm      string
	HashrateHS     *float64
	AcceptedShares *int64
	RejectedShares *int64
	UptimeSec      int64
	PoolSummary    *gpucontrol.PoolSummary
	ErrorCode      string
}

// MinerAPI reads read-only telemetry from a local mining software HTTP API.
// Implementations only extract allowlisted fields; wallet, worker and pool
// credentials are never returned or logged.
type MinerAPI interface {
	Probe(ctx context.Context) MinerTelemetry
}

func NewMinerAPI(cfg MinerConfig, timeout time.Duration) MinerAPI {
	if timeout <= 0 {
		timeout = DefaultAPITimeout
	}
	client := &http.Client{Timeout: timeout}
	switch cfg.Kind {
	case gpucontrol.MinerKindXMRig:
		return &xmrigAPI{url: cfg.APIURL, client: client}
	case gpucontrol.MinerKindSRB:
		return &srbAPI{url: cfg.APIURL, client: client}
	default:
		return &unsupportedAPI{}
	}
}

type unsupportedAPI struct{}

func (unsupportedAPI) Probe(ctx context.Context) MinerTelemetry {
	return MinerTelemetry{ErrorCode: "miner_kind_unsupported"}
}

func httpGetLimited(ctx context.Context, client *http.Client, endpoint string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxMinerAPIResponse+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(raw) > maxMinerAPIResponse {
		return nil, resp.StatusCode, errors.New("response too large")
	}
	return raw, resp.StatusCode, nil
}

func classifyAPIError(ctx context.Context, err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "api_timeout"
	}
	return "api_request_failed"
}

type poolEntry struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

func buildPoolSummary(pools []poolEntry) *gpucontrol.PoolSummary {
	if len(pools) == 0 {
		return nil
	}
	idx := 0
	for i, p := range pools {
		if p.Active {
			idx = i
			break
		}
	}
	return &gpucontrol.PoolSummary{
		PoolCount:       len(pools),
		PoolHostMasked:  gpucontrol.RedactPoolHost(pools[idx].URL),
		ActivePoolIndex: idx,
	}
}

func finiteNonNegative(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return nil
	}
	x := v
	return &x
}

func sharesRejected(good, total *int64) *int64 {
	if good == nil || total == nil {
		return nil
	}
	r := *total - *good
	if r < 0 {
		r = 0
	}
	if r > 1e15 {
		return nil
	}
	return &r
}

func sanitizeShareCount(v *int64) *int64 {
	if v == nil || *v < 0 || *v > 1e15 {
		return nil
	}
	x := *v
	return &x
}

func cleanAPIAlgorithm(s string) string { return gpucontrol.CleanText(strings.ToLower(s), 48) }
