package gpuagent

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// srbAPI reads both the real SRBMiner-MULTI HTTP API (GET / on --api-port,
// default 21550) and the legacy normalized summary schema used by earlier tests.
type srbAPI struct {
	url    string
	client *http.Client
}

type srbNativeAlgo struct {
	Name     string `json:"name"`
	Hashrate struct {
		GPU  map[string]any `json:"gpu"`
		CPU  map[string]any `json:"cpu"`
		Now  *float64       `json:"now"`
		Min1 *float64       `json:"1min"`
	} `json:"hashrate"`
	Shares struct {
		Accepted *int64 `json:"accepted"`
		Rejected *int64 `json:"rejected"`
		Invalid  *int64 `json:"invalid"`
		Total    *int64 `json:"total"`
	} `json:"shares"`
	Pool struct {
		Pool   string `json:"pool"`
		Uptime int64  `json:"uptime"`
	} `json:"pool"`
}

type srbSummary struct {
	// Legacy normalized fields
	Algorithm  string      `json:"algorithm"`
	HashrateHS *float64    `json:"hashrate_hs"`
	SharesGood *int64      `json:"shares_good"`
	SharesTot  *int64      `json:"shares_total"`
	UptimeSec  int64       `json:"uptime_sec"`
	Mining     *bool       `json:"mining"`
	Pools      []poolEntry `json:"pools"`

	// Native SRBMiner-MULTI 2.x fields
	MiningTime int64           `json:"mining_time"`
	Algorithms []srbNativeAlgo `json:"algorithms"`
}

func (s *srbAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(s.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(s.url)
	raw, status, err := httpGetLimited(ctx, s.client, s.url)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc srbSummary
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true

	// Native SRBMiner-MULTI response takes precedence when algorithms[] is present.
	if len(doc.Algorithms) > 0 {
		t.Active = true
		var algoNames []string
		var totalHS float64
		var haveHS bool
		var acceptedSum, rejectedSum int64
		var haveAcc, haveRej bool
		var pools []poolEntry
		perGPU := make(map[int]float64)

		for _, alg := range doc.Algorithms {
			if name := cleanAPIAlgorithm(alg.Name); name != "" {
				algoNames = append(algoNames, name)
			}
			algTotal, algPerGPU, ok := extractSRBAlgoHashrate(alg)
			if ok {
				totalHS += algTotal
				haveHS = true
			}
			for idx, hs := range algPerGPU {
				perGPU[idx] += hs
			}
			if alg.Shares.Accepted != nil {
				if v := sanitizeShareCount(alg.Shares.Accepted); v != nil {
					acceptedSum += *v
					haveAcc = true
				}
			}
			if alg.Shares.Rejected != nil {
				if v := sanitizeShareCount(alg.Shares.Rejected); v != nil {
					rejectedSum += *v
					haveRej = true
				}
			} else if alg.Shares.Invalid != nil {
				if v := sanitizeShareCount(alg.Shares.Invalid); v != nil {
					rejectedSum += *v
					haveRej = true
				}
			} else if alg.Shares.Accepted != nil && alg.Shares.Total != nil {
				if v := sharesRejected(alg.Shares.Accepted, alg.Shares.Total); v != nil {
					rejectedSum += *v
					haveRej = true
				}
			}
			if strings.TrimSpace(alg.Pool.Pool) != "" {
				pools = append(pools, poolEntry{URL: alg.Pool.Pool, Active: len(pools) == 0})
			}
			if t.UptimeSec == 0 && alg.Pool.Uptime > 0 {
				t.UptimeSec = alg.Pool.Uptime
			}
		}
		if len(algoNames) > 0 {
			t.Algorithm = cleanAPIAlgorithm(strings.Join(algoNames, "+"))
		}
		if haveHS {
			t.HashrateHS = finiteNonNegative(totalHS)
		}
		if len(perGPU) > 0 {
			t.PerGPUHashrate = perGPU
		}
		if haveAcc {
			t.AcceptedShares = sanitizeShareCount(&acceptedSum)
		}
		if haveRej {
			t.RejectedShares = sanitizeShareCount(&rejectedSum)
		} else if haveAcc {
			zero := int64(0)
			t.RejectedShares = &zero
		}
		if doc.MiningTime > 0 {
			t.UptimeSec = doc.MiningTime
		}
		if len(pools) > 0 {
			t.PoolSummary = buildPoolSummary(pools)
		} else if len(doc.Pools) > 0 {
			t.PoolSummary = buildPoolSummary(doc.Pools)
		}
		return t
	}

	// Fallback: normalized summary schema.
	t.Active = doc.Mining == nil || *doc.Mining
	t.Algorithm = cleanAPIAlgorithm(doc.Algorithm)
	if doc.HashrateHS != nil {
		t.HashrateHS = finiteNonNegative(*doc.HashrateHS)
	}
	t.AcceptedShares = sanitizeShareCount(doc.SharesGood)
	t.RejectedShares = sharesRejected(doc.SharesGood, doc.SharesTot)
	if doc.UptimeSec > 0 {
		t.UptimeSec = doc.UptimeSec
	}
	t.PoolSummary = buildPoolSummary(doc.Pools)
	return t
}

func extractSRBAlgoHashrate(alg srbNativeAlgo) (float64, map[int]float64, bool) {
	perGPU := make(map[int]float64)
	var gpuTotal float64
	var hasGPUTotal bool
	var gpuSum float64
	var hasGPUEntries bool

	for k, v := range alg.Hashrate.GPU {
		f, ok := anyToFloat(v)
		if !ok || f < 0 {
			continue
		}
		low := strings.ToLower(strings.TrimSpace(k))
		if low == "total" {
			gpuTotal = f
			hasGPUTotal = true
			continue
		}
		if strings.HasPrefix(low, "gpu") {
			if idx, err := strconv.Atoi(strings.TrimPrefix(low, "gpu")); err == nil && idx >= 0 {
				perGPU[idx] = f
				gpuSum += f
				hasGPUEntries = true
			}
		}
	}

	var cpuTotal float64
	var hasCPUTotal bool
	if v, ok := alg.Hashrate.CPU["total"]; ok {
		if f, ok2 := anyToFloat(v); ok2 && f >= 0 {
			cpuTotal = f
			hasCPUTotal = true
		}
	}

	if hasGPUTotal || hasGPUEntries || hasCPUTotal {
		tot := gpuTotal
		if !hasGPUTotal {
			tot = gpuSum
		}
		tot += cpuTotal
		return tot, perGPU, true
	}
	if alg.Hashrate.Now != nil && *alg.Hashrate.Now >= 0 {
		return *alg.Hashrate.Now, perGPU, true
	}
	if alg.Hashrate.Min1 != nil && *alg.Hashrate.Min1 >= 0 {
		return *alg.Hashrate.Min1, perGPU, true
	}
	return 0, perGPU, false
}

func anyToFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}
