package gpuagent

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// xmrigAPI reads the XMRig HTTP API summary endpoint (/2/summary). Only
// hashrate, share counts, uptime and redacted pool summary are extracted.
type xmrigAPI struct {
	url    string
	client *http.Client
}

type xmrigSummary struct {
	Hashrate *struct {
		Total []float64 `json:"total"`
	} `json:"hashrate"`
	Results *struct {
		SharesGood  *int64 `json:"shares_good"`
		SharesTotal *int64 `json:"shares_total"`
	} `json:"results"`
	Uptime *int64      `json:"uptime"`
	Algo   string      `json:"algo"`
	Pool   string      `json:"pool"`
	Pools  []poolEntry `json:"pools"`
}

func (x *xmrigAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(x.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	endpoint := strings.TrimRight(x.url, "/") + "/2/summary"
	raw, status, err := httpGetLimited(ctx, x.client, endpoint)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc xmrigSummary
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	t.Algorithm = cleanAPIAlgorithm(doc.Algo)
	if doc.Hashrate != nil && len(doc.Hashrate.Total) > 0 {
		t.HashrateHS = finiteNonNegative(doc.Hashrate.Total[0])
	}
	if doc.Results != nil {
		t.AcceptedShares = sanitizeShareCount(doc.Results.SharesGood)
		t.RejectedShares = sharesRejected(doc.Results.SharesGood, doc.Results.SharesTotal)
	}
	if doc.Uptime != nil && *doc.Uptime > 0 {
		t.UptimeSec = *doc.Uptime
	}
	if len(doc.Pools) > 0 {
		t.PoolSummary = buildPoolSummary(doc.Pools)
	} else if strings.TrimSpace(doc.Pool) != "" {
		t.PoolSummary = buildPoolSummary([]poolEntry{{URL: doc.Pool, Active: true}})
	}
	return t
}
