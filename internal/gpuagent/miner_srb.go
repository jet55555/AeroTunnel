package gpuagent

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// srbAPI reads a normalized SRBMiner-MULTI summary endpoint. The real
// SRBMiner-MULTI HTTP API schema differs across versions; the endpoint URL and
// parsing are intentionally isolated in this adapter so they can be adjusted
// against a real rig without touching the Agent core. Tests use a mock server
// implementing this normalized contract.
type srbAPI struct {
	url    string
	client *http.Client
}

type srbSummary struct {
	Algorithm  string      `json:"algorithm"`
	HashrateHS *float64    `json:"hashrate_hs"`
	SharesGood *int64      `json:"shares_good"`
	SharesTot  *int64      `json:"shares_total"`
	UptimeSec  int64       `json:"uptime_sec"`
	Mining     *bool       `json:"mining"`
	Pools      []poolEntry `json:"pools"`
}

func (s *srbAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(s.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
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
