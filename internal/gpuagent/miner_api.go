package gpuagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/gpucontrol"
)

const maxMinerAPIResponse = 512 << 10

type MinerTelemetry struct {
	APIOK           bool
	Active          bool
	Algorithm       string
	HashrateHS      *float64
	PerGPUHashrate  map[int]float64
	AcceptedShares  *int64
	RejectedShares  *int64
	UptimeSec       int64
	PoolSummary     *gpucontrol.PoolSummary
	EffectiveAPIURL string
	ErrorCode       string
}

// MinerAPI reads read-only telemetry from a local mining software HTTP API.
// Implementations only extract allowlisted fields; wallet, worker and pool
// credentials are never returned or logged.
type MinerAPI interface {
	Probe(ctx context.Context) MinerTelemetry
}

// DeriveMinerAPIURL resolves the effective local HTTP API base URL from an
// explicit cfg.APIURL or from known CLI flags in cfg.Args. Returns "" when
// neither is configured so callers can surface api_not_configured.
func DeriveMinerAPIURL(cfg MinerConfig) string {
	if u := strings.TrimSpace(cfg.APIURL); u != "" {
		return u
	}
	args := cfg.Args
	if len(args) == 0 {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Kind)) {
	case gpucontrol.MinerKindSRB:
		if port, ok := findPortArg(args, "--api-port"); ok {
			return fmt.Sprintf("http://127.0.0.1:%d", port)
		}
		if hasFlag(args, "--api-enable") {
			return "http://127.0.0.1:21550"
		}
	case gpucontrol.MinerKindXMRig:
		host := "127.0.0.1"
		if h, ok := findStringArg(args, "--http-host"); ok {
			host = normalizeLoopbackHost(h)
		}
		if port, ok := findPortArg(args, "--http-port"); ok {
			return fmt.Sprintf("http://%s:%d", host, port)
		}
		if hasFlag(args, "--http-enabled") {
			return fmt.Sprintf("http://%s:18080", host)
		}
	case gpucontrol.MinerKindLolMiner:
		host := "127.0.0.1"
		if h, ok := findStringArg(args, "--apihost"); ok {
			host = normalizeLoopbackHost(h)
		}
		if port, ok := findPortArg(args, "--apiport"); ok {
			return fmt.Sprintf("http://%s:%d", host, port)
		}
	case gpucontrol.MinerKindGMiner:
		if v, ok := findStringArg(args, "--api"); ok {
			if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
				return ep
			}
		}
	case gpucontrol.MinerKindTRex:
		if v, ok := findStringArg(args, "--api-bind-http"); ok {
			if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
				return ep
			}
		}
	case gpucontrol.MinerKindRigel:
		if v, ok := findStringArg(args, "--api-bind"); ok {
			if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
				return ep
			}
		}
	case gpucontrol.MinerKindBzMiner:
		host := "127.0.0.1"
		if h, ok := findStringArg(args, "--http_address"); ok {
			host = normalizeLoopbackHost(h)
		}
		if port, ok := findPortArg(args, "--http_port"); ok {
			return fmt.Sprintf("http://%s:%d", host, port)
		}
		if hasFlag(args, "--http_enabled") {
			return fmt.Sprintf("http://%s:4014", host)
		}
	case gpucontrol.MinerKindTeamRedMiner:
		if v, ok := findStringArg(args, "--api_listen2"); ok {
			if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
				return ep
			}
		}
		if v, ok := findStringArg(args, "--api_listen"); ok {
			if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
				return ep
			}
		}
		if hasFlag(args, "--api_listen") {
			return "http://127.0.0.1:4028"
		}
	case gpucontrol.MinerKindOneZeroMiner:
		if port, ok := findPortArg(args, "--api-port"); ok {
			return fmt.Sprintf("http://127.0.0.1:%d", port)
		}
		if hasFlag(args, "--api-enable") {
			return "http://127.0.0.1:8080"
		}
	case gpucontrol.MinerKindWildRig:
		if v, ok := findStringArg(args, "--api-port"); ok {
			if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
				return ep
			}
		}
	case gpucontrol.MinerKindCustom:
		for _, flag := range []string{"--api-port", "--http-port", "--api-bind", "--api-bind-http", "--api"} {
			if v, ok := findStringArg(args, flag); ok {
				if ep := normalizeHostPortURL(v, "127.0.0.1"); ep != "" {
					return ep
				}
			}
		}
	}
	return ""
}

func hasFlag(args []string, flag string) bool {
	want := strings.ToLower(flag)
	for _, a := range args {
		low := strings.ToLower(strings.TrimSpace(a))
		if low == want || strings.HasPrefix(low, want+"=") {
			return true
		}
	}
	return false
}

func findStringArg(args []string, flag string) (string, bool) {
	want := strings.ToLower(flag)
	for i := 0; i < len(args); i++ {
		raw := strings.TrimSpace(args[i])
		low := strings.ToLower(raw)
		if low == want {
			if i+1 < len(args) {
				v := strings.TrimSpace(args[i+1])
				if v != "" && !strings.HasPrefix(v, "-") {
					return v, true
				}
			}
			continue
		}
		if strings.HasPrefix(low, want+"=") {
			v := strings.TrimSpace(raw[len(want)+1:])
			if v != "" {
				return v, true
			}
		}
	}
	return "", false
}

func findPortArg(args []string, flag string) (int, bool) {
	v, ok := findStringArg(args, flag)
	if !ok {
		return 0, false
	}
	if _, p, err := net.SplitHostPort(v); err == nil {
		v = p
	}
	port, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || port < 1 || port > 65535 {
		return 0, false
	}
	return port, true
}

func normalizeLoopbackHost(h string) string {
	h = strings.Trim(strings.TrimSpace(h), "[]")
	switch strings.ToLower(h) {
	case "", "0.0.0.0", "::", "*":
		return "127.0.0.1"
	default:
		return h
	}
}

func normalizeHostPortURL(raw, defaultHost string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "http://") || strings.HasPrefix(strings.ToLower(s), "https://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" && u.User == nil {
			return s
		}
		return ""
	}
	if port, err := strconv.Atoi(s); err == nil {
		if port >= 1 && port <= 65535 {
			return fmt.Sprintf("http://%s:%d", defaultHost, port)
		}
		return ""
	}
	host, portStr, err := net.SplitHostPort(s)
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return fmt.Sprintf("http://%s:%d", normalizeLoopbackHost(host), port)
}

func formatAPIEndpointDisplay(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		return gpucontrol.CleanText(u.Host, 64)
	}
	return ""
}

func NewMinerAPI(cfg MinerConfig, timeout time.Duration) MinerAPI {
	if timeout <= 0 {
		timeout = DefaultAPITimeout
	}
	client := &http.Client{Timeout: timeout}
	effectiveURL := DeriveMinerAPIURL(cfg)
	switch strings.ToLower(strings.TrimSpace(cfg.Kind)) {
	case gpucontrol.MinerKindXMRig:
		return &xmrigAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindSRB:
		return &srbAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindLolMiner:
		return &lolMinerAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindGMiner:
		return &gminerAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindTRex:
		return &trexAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindRigel:
		return &rigelAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindBzMiner:
		return &bzminerAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindTeamRedMiner:
		return &teamRedMinerAPI{url: effectiveURL, client: client, timeout: timeout}
	case gpucontrol.MinerKindOneZeroMiner:
		return &oneZeroMinerAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindWildRig:
		return &wildRigAPI{url: effectiveURL, client: client}
	case gpucontrol.MinerKindCustom:
		return &customMinerAPI{url: effectiveURL, client: client}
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

func appendDefaultPath(baseURL, defaultPath string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return strings.TrimRight(baseURL, "/") + defaultPath
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = defaultPath
	}
	return u.String()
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
