package gpuagent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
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
		Total []*float64 `json:"total"`
	} `json:"hashrate"`
	Results *struct {
		SharesGood  *int64 `json:"shares_good"`
		SharesTotal *int64 `json:"shares_total"`
	} `json:"results"`
	Connection *struct {
		Pool string `json:"pool"`
	} `json:"connection"`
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
	t.EffectiveAPIURL = formatAPIEndpointDisplay(x.url)
	endpoint := xmrigSummaryEndpoint(x.url)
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
	if doc.Hashrate != nil {
		for _, v := range doc.Hashrate.Total {
			if v != nil {
				if hs := finiteNonNegative(*v); hs != nil {
					t.HashrateHS = hs
					break
				}
			}
		}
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
	} else if doc.Connection != nil && strings.TrimSpace(doc.Connection.Pool) != "" {
		t.PoolSummary = buildPoolSummary([]poolEntry{{URL: doc.Connection.Pool, Active: true}})
	}
	return t
}

// xmrigSummaryEndpoint normalizes the configured API URL so both a base URL
// (http://127.0.0.1:18088) and an already-complete summary URL
// (http://127.0.0.1:18088/2/summary, or /2) resolve to exactly one endpoint.
func xmrigSummaryEndpoint(raw string) string {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		base := strings.TrimRight(s, "/")
		if strings.HasSuffix(strings.ToLower(base), "/2/summary") {
			return base
		}
		if strings.HasSuffix(strings.ToLower(base), "/2") {
			return base + "/summary"
		}
		return base + "/2/summary"
	}
	p := strings.TrimRight(u.Path, "/")
	low := strings.ToLower(p)
	switch {
	case strings.HasSuffix(low, "/2/summary"):
		u.Path = p
	case strings.HasSuffix(low, "/2"):
		u.Path = p + "/summary"
	default:
		u.Path = p + "/2/summary"
	}
	return u.String()
}
