package gpuagent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func unitScaleHS(unit string) float64 {
	u := strings.ToLower(strings.TrimSpace(unit))
	switch {
	case strings.HasPrefix(u, "ph"):
		return 1e15
	case strings.HasPrefix(u, "th"):
		return 1e12
	case strings.HasPrefix(u, "gh"):
		return 1e9
	case strings.HasPrefix(u, "mh"):
		return 1e6
	case strings.HasPrefix(u, "kh"):
		return 1e3
	default:
		return 1
	}
}

// lolMiner HTTP API (/summary)
type lolMinerAPI struct {
	url    string
	client *http.Client
}

type lolMinerDoc struct {
	Session struct {
		Uptime             int64    `json:"Uptime"`
		Accepted           *int64   `json:"Accepted"`
		Submitted          *int64   `json:"Submitted"`
		PerformanceSummary *float64 `json:"Performance_Summary"`
		PerformanceUnit    string   `json:"Performance_Unit"`
	} `json:"Session"`
	Algorithms []struct {
		Algorithm         string    `json:"Algorithm"`
		TotalPerformance  *float64  `json:"Total_Performance"`
		PerformanceFactor float64   `json:"Performance_Factor"`
		TotalAccepted     *int64    `json:"Total_Accepted"`
		TotalRejected     *int64    `json:"Total_Rejected"`
		Pool              string    `json:"Pool"`
		WorkerPerformance []float64 `json:"Worker_Performance"`
	} `json:"Algorithms"`
	GPUs []struct {
		Index       int      `json:"Index"`
		Performance *float64 `json:"Performance"`
	} `json:"GPUs"`
}

func (l *lolMinerAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(l.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(l.url)
	endpoint := appendDefaultPath(l.url, "/summary")
	raw, status, err := httpGetLimited(ctx, l.client, endpoint)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc lolMinerDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	if doc.Session.Uptime > 0 {
		t.UptimeSec = doc.Session.Uptime
	}
	perGPU := make(map[int]float64)
	if len(doc.Algorithms) > 0 {
		var algos []string
		var totalHS float64
		var haveHS bool
		var acc, rej int64
		var haveAcc, haveRej bool
		var pools []poolEntry
		for _, a := range doc.Algorithms {
			if name := cleanAPIAlgorithm(a.Algorithm); name != "" {
				algos = append(algos, name)
			}
			factor := a.PerformanceFactor
			if factor <= 0 {
				factor = unitScaleHS(doc.Session.PerformanceUnit)
			}
			if a.TotalPerformance != nil && *a.TotalPerformance >= 0 {
				totalHS += (*a.TotalPerformance) * factor
				haveHS = true
			}
			for i, wp := range a.WorkerPerformance {
				if wp >= 0 {
					perGPU[i] += wp * factor
				}
			}
			if v := sanitizeShareCount(a.TotalAccepted); v != nil {
				acc += *v
				haveAcc = true
			}
			if v := sanitizeShareCount(a.TotalRejected); v != nil {
				rej += *v
				haveRej = true
			}
			if strings.TrimSpace(a.Pool) != "" {
				pools = append(pools, poolEntry{URL: a.Pool, Active: len(pools) == 0})
			}
		}
		if len(algos) > 0 {
			t.Algorithm = cleanAPIAlgorithm(strings.Join(algos, "+"))
		}
		if haveHS {
			t.HashrateHS = finiteNonNegative(totalHS)
		}
		if haveAcc {
			t.AcceptedShares = sanitizeShareCount(&acc)
		}
		if haveRej {
			t.RejectedShares = sanitizeShareCount(&rej)
		} else if haveAcc {
			z := int64(0)
			t.RejectedShares = &z
		}
		if len(pools) > 0 {
			t.PoolSummary = buildPoolSummary(pools)
		}
	}
	if t.HashrateHS == nil && doc.Session.PerformanceSummary != nil {
		scale := unitScaleHS(doc.Session.PerformanceUnit)
		t.HashrateHS = finiteNonNegative((*doc.Session.PerformanceSummary) * scale)
	}
	if len(perGPU) == 0 && len(doc.GPUs) > 0 {
		scale := unitScaleHS(doc.Session.PerformanceUnit)
		for i, g := range doc.GPUs {
			if g.Performance != nil && *g.Performance >= 0 {
				idx := g.Index
				if idx < 0 {
					idx = i
				}
				perGPU[idx] = (*g.Performance) * scale
			}
		}
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	if t.AcceptedShares == nil && doc.Session.Accepted != nil {
		t.AcceptedShares = sanitizeShareCount(doc.Session.Accepted)
		if doc.Session.Submitted != nil {
			t.RejectedShares = sharesRejected(doc.Session.Accepted, doc.Session.Submitted)
		}
	}
	return t
}

// GMiner HTTP API (/stat)
type gminerAPI struct {
	url    string
	client *http.Client
}

type gminerDoc struct {
	Uptime              int64  `json:"uptime"`
	Algorithm           string `json:"algorithm"`
	Pool                string `json:"pool"`
	TotalAcceptedShares *int64 `json:"total_accepted_shares"`
	TotalRejectedShares *int64 `json:"total_rejected_shares"`
	Devices             []struct {
		GPUID          int      `json:"gpu_id"`
		Speed          *float64 `json:"speed"`
		AcceptedShares *int64   `json:"accepted_shares"`
		RejectedShares *int64   `json:"rejected_shares"`
	} `json:"devices"`
}

func (g *gminerAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(g.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(g.url)
	endpoint := appendDefaultPath(g.url, "/stat")
	raw, status, err := httpGetLimited(ctx, g.client, endpoint)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc gminerDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	t.Algorithm = cleanAPIAlgorithm(doc.Algorithm)
	if doc.Uptime > 0 {
		t.UptimeSec = doc.Uptime
	}
	if strings.TrimSpace(doc.Pool) != "" {
		t.PoolSummary = buildPoolSummary([]poolEntry{{URL: doc.Pool, Active: true}})
	}
	var totalHS float64
	var haveHS bool
	var accSum, rejSum int64
	var haveAcc, haveRej bool
	perGPU := make(map[int]float64)
	for i, d := range doc.Devices {
		idx := d.GPUID
		if idx < 0 {
			idx = i
		}
		if d.Speed != nil && *d.Speed >= 0 {
			perGPU[idx] = *d.Speed
			totalHS += *d.Speed
			haveHS = true
		}
		if v := sanitizeShareCount(d.AcceptedShares); v != nil {
			accSum += *v
			haveAcc = true
		}
		if v := sanitizeShareCount(d.RejectedShares); v != nil {
			rejSum += *v
			haveRej = true
		}
	}
	if haveHS {
		t.HashrateHS = finiteNonNegative(totalHS)
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	if doc.TotalAcceptedShares != nil {
		t.AcceptedShares = sanitizeShareCount(doc.TotalAcceptedShares)
	} else if haveAcc {
		t.AcceptedShares = sanitizeShareCount(&accSum)
	}
	if doc.TotalRejectedShares != nil {
		t.RejectedShares = sanitizeShareCount(doc.TotalRejectedShares)
	} else if haveRej {
		t.RejectedShares = sanitizeShareCount(&rejSum)
	}
	return t
}

// T-Rex HTTP API (/summary)
type trexAPI struct {
	url    string
	client *http.Client
}

type trexDoc struct {
	Algorithm     string   `json:"algorithm"`
	Hashrate      *float64 `json:"hashrate"`
	AcceptedCount *int64   `json:"accepted_count"`
	RejectedCount *int64   `json:"rejected_count"`
	Uptime        int64    `json:"uptime"`
	ActivePool    *struct {
		URL string `json:"url"`
	} `json:"active_pool"`
	GPUs []struct {
		GPUID    int      `json:"gpu_id"`
		DeviceID int      `json:"device_id"`
		Hashrate *float64 `json:"hashrate"`
	} `json:"gpus"`
}

func (tr *trexAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(tr.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(tr.url)
	endpoint := appendDefaultPath(tr.url, "/summary")
	raw, status, err := httpGetLimited(ctx, tr.client, endpoint)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc trexDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	t.Algorithm = cleanAPIAlgorithm(doc.Algorithm)
	if doc.Hashrate != nil {
		t.HashrateHS = finiteNonNegative(*doc.Hashrate)
	}
	t.AcceptedShares = sanitizeShareCount(doc.AcceptedCount)
	t.RejectedShares = sanitizeShareCount(doc.RejectedCount)
	if doc.Uptime > 0 {
		t.UptimeSec = doc.Uptime
	}
	if doc.ActivePool != nil && strings.TrimSpace(doc.ActivePool.URL) != "" {
		t.PoolSummary = buildPoolSummary([]poolEntry{{URL: doc.ActivePool.URL, Active: true}})
	}
	perGPU := make(map[int]float64)
	for i, g := range doc.GPUs {
		if g.Hashrate != nil && *g.Hashrate >= 0 {
			idx := g.GPUID
			if idx == 0 && g.DeviceID > 0 {
				idx = g.DeviceID
			}
			if idx < 0 {
				idx = i
			}
			perGPU[idx] = *g.Hashrate
		}
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	return t
}

// Rigel HTTP API (/)
type rigelAPI struct {
	url    string
	client *http.Client
}

type rigelDoc struct {
	Uptime       int64              `json:"uptime"`
	Algorithm    string             `json:"algorithm"`
	Hashrate     map[string]float64 `json:"hashrate"`
	SolutionStat map[string]struct {
		Accepted *int64 `json:"accepted"`
		Rejected *int64 `json:"rejected"`
	} `json:"solution_stat"`
	Pools map[string]struct {
		ConnectionDetails struct {
			Hostname string `json:"hostname"`
			Port     int    `json:"port"`
		} `json:"connection_details"`
	} `json:"pools"`
	Devices []struct {
		ID       int                `json:"id"`
		Hashrate map[string]float64 `json:"hashrate"`
	} `json:"devices"`
}

func (rg *rigelAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(rg.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(rg.url)
	raw, status, err := httpGetLimited(ctx, rg.client, rg.url)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc rigelDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	t.Algorithm = cleanAPIAlgorithm(doc.Algorithm)
	if doc.Uptime > 0 {
		t.UptimeSec = doc.Uptime
	}
	var totalHS float64
	var haveHS bool
	for _, v := range doc.Hashrate {
		if v >= 0 {
			totalHS += v
			haveHS = true
		}
	}
	if haveHS {
		t.HashrateHS = finiteNonNegative(totalHS)
	}
	var acc, rej int64
	var haveAcc, haveRej bool
	for _, st := range doc.SolutionStat {
		if v := sanitizeShareCount(st.Accepted); v != nil {
			acc += *v
			haveAcc = true
		}
		if v := sanitizeShareCount(st.Rejected); v != nil {
			rej += *v
			haveRej = true
		}
	}
	if haveAcc {
		t.AcceptedShares = sanitizeShareCount(&acc)
	}
	if haveRej {
		t.RejectedShares = sanitizeShareCount(&rej)
	}
	var pools []poolEntry
	for _, p := range doc.Pools {
		if h := strings.TrimSpace(p.ConnectionDetails.Hostname); h != "" {
			u := h
			if p.ConnectionDetails.Port > 0 {
				u = net.JoinHostPort(h, strconv.Itoa(p.ConnectionDetails.Port))
			}
			pools = append(pools, poolEntry{URL: u, Active: len(pools) == 0})
		}
	}
	if len(pools) > 0 {
		t.PoolSummary = buildPoolSummary(pools)
	}
	perGPU := make(map[int]float64)
	for i, d := range doc.Devices {
		idx := d.ID
		if idx < 0 {
			idx = i
		}
		var sum float64
		var ok bool
		for _, v := range d.Hashrate {
			if v >= 0 {
				sum += v
				ok = true
			}
		}
		if ok {
			perGPU[idx] = sum
		}
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	return t
}

// BzMiner HTTP API (/status)
type bzminerAPI struct {
	url    string
	client *http.Client
}

type bzminerDoc struct {
	UptimeS int64 `json:"uptime_s"`
	Pools   []struct {
		Algorithm         string   `json:"algorithm"`
		URL               string   `json:"url"`
		ValidSolutions    *int64   `json:"valid_solutions"`
		RejectedSolutions *int64   `json:"rejected_solutions"`
		TotalHashrate     *float64 `json:"total_hashrate"`
	} `json:"pools"`
	Devices []struct {
		ID       int       `json:"id"`
		Hashrate []float64 `json:"hashrate"`
	} `json:"devices"`
}

func (bz *bzminerAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(bz.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(bz.url)
	endpoint := appendDefaultPath(bz.url, "/status")
	raw, status, err := httpGetLimited(ctx, bz.client, endpoint)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc bzminerDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	if doc.UptimeS > 0 {
		t.UptimeSec = doc.UptimeS
	}
	var algos []string
	var totalHS float64
	var haveHS bool
	var acc, rej int64
	var haveAcc, haveRej bool
	var pools []poolEntry
	for _, p := range doc.Pools {
		if name := cleanAPIAlgorithm(p.Algorithm); name != "" {
			algos = append(algos, name)
		}
		if p.TotalHashrate != nil && *p.TotalHashrate >= 0 {
			totalHS += *p.TotalHashrate
			haveHS = true
		}
		if v := sanitizeShareCount(p.ValidSolutions); v != nil {
			acc += *v
			haveAcc = true
		}
		if v := sanitizeShareCount(p.RejectedSolutions); v != nil {
			rej += *v
			haveRej = true
		}
		if strings.TrimSpace(p.URL) != "" {
			pools = append(pools, poolEntry{URL: p.URL, Active: len(pools) == 0})
		}
	}
	if len(algos) > 0 {
		t.Algorithm = cleanAPIAlgorithm(strings.Join(algos, "+"))
	}
	if haveHS {
		t.HashrateHS = finiteNonNegative(totalHS)
	}
	if haveAcc {
		t.AcceptedShares = sanitizeShareCount(&acc)
	}
	if haveRej {
		t.RejectedShares = sanitizeShareCount(&rej)
	}
	if len(pools) > 0 {
		t.PoolSummary = buildPoolSummary(pools)
	}
	perGPU := make(map[int]float64)
	for i, d := range doc.Devices {
		idx := d.ID
		if idx < 0 {
			idx = i
		}
		var sum float64
		var ok bool
		for _, v := range d.Hashrate {
			if v >= 0 {
				sum += v
				ok = true
			}
		}
		if ok {
			perGPU[idx] = sum
		}
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	return t
}

// TeamRedMiner API (supports HTTP JSON summary as well as CGMiner TCP JSON on --api_listen)
type teamRedMinerAPI struct {
	url     string
	client  *http.Client
	timeout time.Duration
}

type cgminerSummaryDoc struct {
	Summary []map[string]any `json:"SUMMARY"`
	Devs    []map[string]any `json:"DEVS"`
	Pools   []map[string]any `json:"POOLS"`
}

func (trm *teamRedMinerAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(trm.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(trm.url)
	raw, status, err := httpGetLimited(ctx, trm.client, trm.url)
	if err == nil && status == http.StatusOK {
		if parsed, ok := parseTeamRedMinerJSON(raw); ok {
			parsed.EffectiveAPIURL = t.EffectiveAPIURL
			return parsed
		}
		t.ErrorCode = "api_decode_failed"
		return t
	}
	// Fallback: TeamRedMiner --api_listen speaks CGMiner JSON over TCP.
	if u, uerr := url.Parse(trm.url); uerr == nil && u.Host != "" {
		if sumRaw, cerr := cgminerTCPQuery(ctx, u.Host, trm.timeout, `{"command":"summary"}`); cerr == nil {
			if parsed, ok := parseTeamRedMinerJSON(sumRaw); ok {
				if devsRaw, derr := cgminerTCPQuery(ctx, u.Host, trm.timeout, `{"command":"devs"}`); derr == nil {
					if dp, dok := parseTeamRedMinerJSON(devsRaw); dok && len(dp.PerGPUHashrate) > 0 {
						parsed.PerGPUHashrate = dp.PerGPUHashrate
					}
				}
				parsed.EffectiveAPIURL = t.EffectiveAPIURL
				return parsed
			}
		}
	}
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
	} else {
		t.ErrorCode = "api_http_status"
	}
	return t
}

func cgminerTCPQuery(ctx context.Context, addr string, timeout time.Duration, payload string) ([]byte, error) {
	if timeout <= 0 {
		timeout = DefaultAPITimeout
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := conn.Write([]byte(payload)); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(conn, maxMinerAPIResponse))
	if err != nil {
		return nil, err
	}
	return bytes.TrimRight(raw, "\x00\r\n "), nil
}

func parseTeamRedMinerJSON(raw []byte) (MinerTelemetry, bool) {
	var t MinerTelemetry
	var cg cgminerSummaryDoc
	if err := json.Unmarshal(raw, &cg); err == nil && (len(cg.Summary) > 0 || len(cg.Devs) > 0) {
		t.APIOK = true
		t.Active = true
		if len(cg.Summary) > 0 {
			s := cg.Summary[0]
			if hs, ok := cgminerHashrateHS(s); ok {
				t.HashrateHS = finiteNonNegative(hs)
			}
			if acc, ok := anyToInt64(s["Accepted"]); ok {
				t.AcceptedShares = sanitizeShareCount(&acc)
			}
			if rej, ok := anyToInt64(s["Rejected"]); ok {
				t.RejectedShares = sanitizeShareCount(&rej)
			}
			if el, ok := anyToInt64(s["Elapsed"]); ok && el > 0 {
				t.UptimeSec = el
			}
			if algo, ok := s["Algorithm"].(string); ok {
				t.Algorithm = cleanAPIAlgorithm(algo)
			}
		}
		if len(cg.Devs) > 0 {
			perGPU := make(map[int]float64)
			for i, d := range cg.Devs {
				if hs, ok := cgminerHashrateHS(d); ok {
					idx := i
					if g, ok2 := anyToInt64(d["GPU"]); ok2 && g >= 0 {
						idx = int(g)
					}
					perGPU[idx] = hs
				}
			}
			if len(perGPU) > 0 {
				t.PerGPUHashrate = perGPU
			}
		}
		if len(cg.Pools) > 0 {
			var pools []poolEntry
			for _, p := range cg.Pools {
				if u, ok := p["URL"].(string); ok && strings.TrimSpace(u) != "" {
					active := strings.EqualFold(stringVal(p["Status"]), "Alive")
					pools = append(pools, poolEntry{URL: u, Active: active})
				}
			}
			t.PoolSummary = buildPoolSummary(pools)
		}
		return t, true
	}
	return parseGenericMinerJSON(raw)
}

func cgminerHashrateHS(m map[string]any) (float64, bool) {
	if v, ok := anyToFloat(m["MHS 30s"]); ok && v >= 0 {
		return v * 1e6, true
	}
	if v, ok := anyToFloat(m["MHS av"]); ok && v >= 0 {
		return v * 1e6, true
	}
	if v, ok := anyToFloat(m["KHS 30s"]); ok && v >= 0 {
		return v * 1e3, true
	}
	if v, ok := anyToFloat(m["KHS av"]); ok && v >= 0 {
		return v * 1e3, true
	}
	if v, ok := anyToFloat(m["GHS 5s"]); ok && v >= 0 {
		return v * 1e9, true
	}
	return 0, false
}

// OneZeroMiner HTTP API (/)
type oneZeroMinerAPI struct {
	url    string
	client *http.Client
}

type oneZeroDoc struct {
	UptimeSeconds int64 `json:"uptime_seconds"`
	Algos         []struct {
		Name                string    `json:"name"`
		Pool                string    `json:"pool"`
		TotalHashrate       *float64  `json:"total_hashrate"`
		TotalAcceptedShares *int64    `json:"total_accepted_shares"`
		TotalRejectedShares *int64    `json:"total_rejected_shares"`
		Hashrates           []float64 `json:"hashrates"`
	} `json:"algos"`
}

func (oz *oneZeroMinerAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(oz.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(oz.url)
	raw, status, err := httpGetLimited(ctx, oz.client, oz.url)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc oneZeroDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	if doc.UptimeSeconds > 0 {
		t.UptimeSec = doc.UptimeSeconds
	}
	var algos []string
	var totalHS float64
	var haveHS bool
	var acc, rej int64
	var haveAcc, haveRej bool
	var pools []poolEntry
	perGPU := make(map[int]float64)
	for _, a := range doc.Algos {
		if name := cleanAPIAlgorithm(a.Name); name != "" {
			algos = append(algos, name)
		}
		if a.TotalHashrate != nil && *a.TotalHashrate >= 0 {
			totalHS += *a.TotalHashrate
			haveHS = true
		}
		for i, h := range a.Hashrates {
			if h >= 0 {
				perGPU[i] += h
			}
		}
		if v := sanitizeShareCount(a.TotalAcceptedShares); v != nil {
			acc += *v
			haveAcc = true
		}
		if v := sanitizeShareCount(a.TotalRejectedShares); v != nil {
			rej += *v
			haveRej = true
		}
		if strings.TrimSpace(a.Pool) != "" {
			pools = append(pools, poolEntry{URL: a.Pool, Active: len(pools) == 0})
		}
	}
	if len(algos) > 0 {
		t.Algorithm = cleanAPIAlgorithm(strings.Join(algos, "+"))
	}
	if haveHS {
		t.HashrateHS = finiteNonNegative(totalHS)
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	if haveAcc {
		t.AcceptedShares = sanitizeShareCount(&acc)
	}
	if haveRej {
		t.RejectedShares = sanitizeShareCount(&rej)
	}
	if len(pools) > 0 {
		t.PoolSummary = buildPoolSummary(pools)
	}
	return t
}

// WildRig Multi HTTP API (/)
type wildRigAPI struct {
	url    string
	client *http.Client
}

type wildRigDoc struct {
	Algo     string `json:"algo"`
	Uptime   int64  `json:"uptime"`
	Hashrate struct {
		Total   []*float64   `json:"total"`
		Threads [][]*float64 `json:"threads"`
	} `json:"hashrate"`
	Results struct {
		SharesGood  *int64 `json:"shares_good"`
		SharesTotal *int64 `json:"shares_total"`
	} `json:"results"`
	Connection struct {
		Pool string `json:"pool"`
	} `json:"connection"`
}

func (wr *wildRigAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(wr.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(wr.url)
	raw, status, err := httpGetLimited(ctx, wr.client, wr.url)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	var doc wildRigDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	t.APIOK = true
	t.Active = true
	t.Algorithm = cleanAPIAlgorithm(doc.Algo)
	if doc.Uptime > 0 {
		t.UptimeSec = doc.Uptime
	}
	for _, v := range doc.Hashrate.Total {
		if v != nil {
			if hs := finiteNonNegative(*v); hs != nil {
				t.HashrateHS = hs
				break
			}
		}
	}
	perGPU := make(map[int]float64)
	for i, th := range doc.Hashrate.Threads {
		if len(th) > 0 && th[0] != nil && *th[0] >= 0 {
			perGPU[i] = *th[0]
		}
	}
	if len(perGPU) > 0 {
		t.PerGPUHashrate = perGPU
	}
	t.AcceptedShares = sanitizeShareCount(doc.Results.SharesGood)
	t.RejectedShares = sharesRejected(doc.Results.SharesGood, doc.Results.SharesTotal)
	if strings.TrimSpace(doc.Connection.Pool) != "" {
		t.PoolSummary = buildPoolSummary([]poolEntry{{URL: doc.Connection.Pool, Active: true}})
	}
	return t
}

// Custom miner fallback adapter: supports arbitrary .exe process control and
// best-effort generic JSON API parsing when an API URL is configured.
type customMinerAPI struct {
	url    string
	client *http.Client
}

func (c *customMinerAPI) Probe(ctx context.Context) MinerTelemetry {
	var t MinerTelemetry
	if strings.TrimSpace(c.url) == "" {
		t.ErrorCode = "api_not_configured"
		return t
	}
	t.EffectiveAPIURL = formatAPIEndpointDisplay(c.url)
	raw, status, err := httpGetLimited(ctx, c.client, c.url)
	if err != nil {
		t.ErrorCode = classifyAPIError(ctx, err)
		return t
	}
	if status != http.StatusOK {
		t.ErrorCode = "api_http_status"
		return t
	}
	parsed, ok := parseGenericMinerJSON(raw)
	if !ok {
		t.ErrorCode = "api_decode_failed"
		return t
	}
	parsed.EffectiveAPIURL = t.EffectiveAPIURL
	return parsed
}

func parseGenericMinerJSON(raw []byte) (MinerTelemetry, bool) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return MinerTelemetry{}, false
	}
	t := MinerTelemetry{APIOK: true, Active: true}
	for _, k := range []string{"algorithm", "algo"} {
		if s := stringVal(m[k]); s != "" {
			t.Algorithm = cleanAPIAlgorithm(s)
			break
		}
	}
	for _, k := range []string{"hashrate_hs", "total_hashrate", "hashrate"} {
		if f, ok := anyToFloat(m[k]); ok && f >= 0 {
			t.HashrateHS = finiteNonNegative(f)
			break
		}
	}
	for _, k := range []string{"accepted_shares", "accepted", "shares_good", "accepted_count"} {
		if v, ok := anyToInt64(m[k]); ok {
			t.AcceptedShares = sanitizeShareCount(&v)
			break
		}
	}
	for _, k := range []string{"rejected_shares", "rejected", "rejected_count"} {
		if v, ok := anyToInt64(m[k]); ok {
			t.RejectedShares = sanitizeShareCount(&v)
			break
		}
	}
	if t.RejectedShares == nil && t.AcceptedShares != nil {
		if tot, ok := anyToInt64(m["shares_total"]); ok {
			t.RejectedShares = sharesRejected(t.AcceptedShares, &tot)
		}
	}
	for _, k := range []string{"uptime_sec", "uptime_seconds", "uptime", "mining_time"} {
		if v, ok := anyToInt64(m[k]); ok && v > 0 {
			t.UptimeSec = v
			break
		}
	}
	if p := stringVal(m["pool"]); p != "" {
		t.PoolSummary = buildPoolSummary([]poolEntry{{URL: p, Active: true}})
	}
	return t, true
}

func anyToInt64(v any) (int64, bool) {
	f, ok := anyToFloat(v)
	if !ok {
		return 0, false
	}
	return int64(f), true
}

func stringVal(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}
