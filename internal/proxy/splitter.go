package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/config"
)

// FeeTarget represents one active custom fee-splitting destination.
type FeeTarget struct {
	ID       string
	Percent  float64 // e.g. 1.5 means 1.5%
	Wallet   string
	Worker   string
	PoolAddr string
	PoolTLS  bool
	IsDevFee bool
}

// FeeSchedulePeriod controls the time-slice cycle length for efficient/lossless Stratum splitting.
// Default 300s (e.g. 1% = 3s window per 300s cycle) so fee workers submit every ~5 minutes and stay
// visible as online on pool dashboards. Per-rule override via ForwardRule.FeeCycleSec. Can be overridden in tests.
var FeeSchedulePeriod = 300 * time.Second

// switchRejectWindow attributes upstream share rejects that occur shortly after a pool switch.
const switchRejectWindow = 5 * time.Second

// isExplicitReject reports whether a Stratum response is a definite rejection (result=false or non-null error).
func isExplicitReject(result, errField json.RawMessage) bool {
	if e := strings.TrimSpace(string(errField)); e != "" && e != "null" {
		return true
	}
	return strings.TrimSpace(string(result)) == "false"
}

func sinceSwitch(sess *activeSession) time.Duration {
	ts := sess.lastSwitchNano.Load()
	if ts == 0 {
		return -1
	}
	return time.Since(time.Unix(0, ts))
}

// noteFeeWindowStart records the wall-clock second a fee window opens on and counts
// collisions: several sessions of one rule opening windows in the same second is what
// makes the pool-side fee worker spike instead of staying smooth. Diagnostic only.
func noteFeeWindowStart(runner *ruleRunner) {
	noteFeeWindowAt(runner, time.Now().Unix())
}

// noteFeeWindowAt is the testable core of noteFeeWindowStart.
func noteFeeWindowAt(runner *ruleRunner, sec int64) bool {
	prev := runner.lastFeeWindowSec.Swap(sec)
	if prev == sec {
		runner.feeWindowCollisions.Add(1)
		return true
	}
	return false
}

// FeeMinWindow prevents sub-second thrashing on tiny percentages. Percentages whose
// per-cycle slice is smaller than this accrue credit across cycles instead of being
// rounded up, so the long-run duty cycle still matches the configured percentage.
var FeeMinWindow = 2 * time.Second

// feeWindow is one scheduled time slice in which the miner works for a fee target.
type feeWindow struct {
	target FeeTarget
	dur    time.Duration
}

// planFeeWindows converts percentage targets into time slices for one cycle.
//
// Every target accrues credit of period*percent/100 each cycle. A target is only
// switched in once its credit reaches minWindow, and the served slice is deducted
// from that credit. This keeps the long-run duty cycle exactly equal to the
// configured percentage even when period*percent/100 is shorter than minWindow
// (clamping such slices up would inflate e.g. 0.2% to 0.67%). Failed windows are
// refunded by the caller, so short pool outages do not permanently skew the ratio.
func planFeeWindows(period time.Duration, targets []FeeTarget, credit map[string]time.Duration, minWindow time.Duration) ([]feeWindow, time.Duration) {
	return planFeeWindowsWithMin(period, targets, credit, nil, minWindow)
}

// planFeeWindowsWithMin is planFeeWindows with an optional per-target minimum
// window override (used for tiny percentages whose windows would otherwise be
// spaced further apart than feeMaxWindowGap). Targets without an entry fall
// back to defaultMinWindow.
func planFeeWindowsWithMin(period time.Duration, targets []FeeTarget, credit map[string]time.Duration, minWindows map[string]time.Duration, defaultMinWindow time.Duration) ([]feeWindow, time.Duration) {
	maxFeeTotal := time.Duration(float64(period) * 0.90)
	feeDur := time.Duration(0)
	windows := make([]feeWindow, 0, len(targets))
	for _, t := range targets {
		nominal := time.Duration(float64(period) * (t.Percent / 100.0))
		if nominal <= 0 {
			continue
		}
		minWindow := defaultMinWindow
		if perTarget, ok := minWindows[t.ID]; ok && perTarget > 0 {
			minWindow = perTarget
		}
		credit[t.ID] += nominal
		d := credit[t.ID]
		if d < minWindow {
			continue
		}
		// Spread catch-up over several cycles instead of one oversized window;
		// the remainder stays in credit for the following cycles.
		if maxSingle := 4 * nominal; maxSingle > minWindow && d > maxSingle {
			d = maxSingle
		}
		if feeDur+d > maxFeeTotal {
			if maxFeeTotal-feeDur < time.Second {
				break
			}
			d = maxFeeTotal - feeDur
		}
		if d < time.Second {
			break
		}
		credit[t.ID] -= d
		feeDur += d
		windows = append(windows, feeWindow{target: t, dur: d})
	}
	return windows, feeDur
}

// feeMaxWindowGap bounds the time between two fee windows across all sessions
// of one rule. Pools such as F2Pool decide whether a worker is online from the
// timestamp of its last accepted share (a few minutes), not from the mere
// existence of a TCP connection, so fee windows must stay denser than that.
const feeMaxWindowGap = 5 * time.Minute

// feeUpkeepInterval is how often the background maintainer checks that every
// fee upstream is still connected/authorized and re-dials it if it dropped.
var feeUpkeepInterval = 30 * time.Second

// feeSchedulerRegistry hands out phase slots to the concurrent fee schedulers
// of one rule. Without it every miner session starts its scheduler at roughly
// the same moment and all fee windows fire in the same few seconds, leaving a
// full cycle with no share at the pool (the worker looks offline).
type feeSchedulerRegistry struct {
	mu     sync.Mutex
	active map[int]struct{}
}

// acquire returns the smallest unused slot. Slots are opaque; the phase is
// derived from the slot's rank among active slots, not from its numeric value,
// so freed holes never make two sessions share a phase.
func (r *feeSchedulerRegistry) acquire() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		r.active = make(map[int]struct{}, 4)
	}
	for slot := 0; ; slot++ {
		if _, ok := r.active[slot]; !ok {
			r.active[slot] = struct{}{}
			return slot
		}
	}
}

func (r *feeSchedulerRegistry) release(slot int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, slot)
}

// stats reports how many schedulers are active and how many of them own a
// lower slot than slot (its rank in [0,n)).
func (r *feeSchedulerRegistry) stats(slot int) (n, rank int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for s := range r.active {
		n++
		if s < slot {
			rank++
		}
	}
	if n < 1 {
		n = 1
	}
	return n, rank
}

// feeScheduleParams derives, for one session, the effective cycle, the spacing
// between consecutive sessions' windows and the delay before its first window.
//
// The effective cycle is capped at activeSessions*feeMaxWindowGap so that the
// windows of n staggered sessions are at most feeMaxWindowGap apart. This keeps
// one session's switch rate unchanged when enough sessions exist (e.g. 3
// sessions at a 900s cycle keep 900s and 9s windows), while a lone session is
// shortened to 300s so its worker does not disappear from the pool dashboard.
func feeScheduleParams(cfg time.Duration, n, rank int) (effPeriod, spacing, phase time.Duration) {
	if cfg < 5*time.Second {
		cfg = 5 * time.Second
	}
	if n < 1 {
		n = 1
	}
	if rank < 0 {
		rank = 0
	}
	if rank >= n {
		rank = n - 1
	}
	effPeriod = cfg
	if maxPeriod := time.Duration(n) * feeMaxWindowGap; effPeriod > maxPeriod {
		effPeriod = maxPeriod
	}
	if effPeriod < 5*time.Second {
		effPeriod = 5 * time.Second
	}
	spacing = effPeriod / time.Duration(n)
	if spacing < time.Second {
		spacing = time.Second
	}
	phase = spacing * time.Duration(rank+1)
	if phase > effPeriod {
		phase = effPeriod
	}
	return effPeriod, spacing, phase
}

// isSHA256HighDiffCoin reports whether currency uses high-hashrate SHA-256d ASICs
// that benefit from dynamic mining.suggest_difficulty alignment on persistent fee sockets.
func isSHA256HighDiffCoin(currency string) bool {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "BTC", "BCH", "FB":
		return true
	default:
		return false
	}
}

// BuildFeeTargets collects the built-in software service fee (when applicable) plus all valid rule-specific custom fee wallets.
func BuildFeeTargets(rule config.ForwardRule) []FeeTarget {
	targets := make([]FeeTarget, 0, len(rule.FeeWallets)+1)
	totalPct := 0.0

	if pct, wal, wrk, pool, tlsOn, ok := config.ResolveBuiltinDevFee(rule); ok {
		targets = append(targets, FeeTarget{
			ID:       "__dev_fee__",
			Percent:  pct,
			Wallet:   wal,
			Worker:   wrk,
			PoolAddr: pool,
			PoolTLS:  tlsOn,
			IsDevFee: true,
		})
		totalPct += pct
	}

	for i, fw := range rule.FeeWallets {
		if fw.Percent <= 0 || strings.TrimSpace(fw.Wallet) == "" {
			continue
		}
		if totalPct+fw.Percent > 95.0 {
			break
		}
		poolAddr := strings.TrimSpace(fw.PoolAddr)
		poolTLS := fw.PoolTLS
		if poolAddr == "" {
			poolAddr = rule.PrimaryUpstream
			poolTLS = rule.PrimaryTLS
		}
		id := fw.ID
		if id == "" {
			id = fmt.Sprintf("fw-%d", i+1)
		}
		targets = append(targets, FeeTarget{
			ID:       id,
			Percent:  fw.Percent,
			Wallet:   strings.TrimSpace(fw.Wallet),
			Worker:   strings.TrimSpace(fw.Worker),
			PoolAddr: poolAddr,
			PoolTLS:  poolTLS,
		})
		totalPct += fw.Percent
	}
	return targets
}

// CompatibleFeeSelector deterministically assigns whole sessions to fee targets according to exact
// cumulative deficit weighting (used in "compatible" mode for miners that cannot switch jobs mid-session).
type CompatibleFeeSelector struct {
	mu      sync.Mutex
	weights map[string]float64
}

func NewCompatibleFeeSelector() *CompatibleFeeSelector {
	return &CompatibleFeeSelector{weights: make(map[string]float64)}
}

// Pick accumulates all target weights fairly and selects the highest target >= 100.0.
func (s *CompatibleFeeSelector) Pick(targets []FeeTarget) *FeeTarget {
	if len(targets) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	bestIdx := -1
	bestWeight := 0.0
	for i := range targets {
		t := &targets[i]
		acc := s.weights[t.ID] + t.Percent
		s.weights[t.ID] = acc
		if acc >= 100.0 && (bestIdx < 0 || acc > bestWeight) {
			bestIdx = i
			bestWeight = acc
		}
	}
	if bestIdx >= 0 {
		chosen := targets[bestIdx]
		s.weights[chosen.ID] -= 100.0
		return &chosen
	}
	return nil
}

// sanitizeWorkerName normalizes arbitrary wallet/account strings into pool-safe worker names (max 32 chars).
func sanitizeWorkerName(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.Trim(b.String(), "_")
}

// extractClientWallet extracts the customer's wallet/subaccount prefix from a Stratum login (before the first '.').
func extractClientWallet(origLogin string) string {
	origLogin = strings.TrimSpace(origLogin)
	if origLogin == "" {
		return ""
	}
	if dot := strings.IndexByte(origLogin, '.'); dot > 0 {
		return origLogin[:dot]
	}
	return origLogin
}

// resolveWorkerTemplate resolves a configured worker template against origLogin.
// Supports both exact placeholders and prefixed/suffixed templates such as "dev_{client_wallet}":
//   - "{client_wallet}": customer's wallet/subaccount address (or clientWalletOverride when provided)
//   - "{client_worker}": customer's worker suffix after the last '.'
//   - "{client_full}": sanitized full customer login
//   - "": preserves original customer worker suffix after '.'
func resolveWorkerTemplate(tpl, clientWalletOverride, origLogin string) string {
	worker := strings.TrimSpace(tpl)
	extractSuffix := func() string {
		if dot := strings.LastIndex(origLogin, "."); dot >= 0 && dot+1 < len(origLogin) {
			return sanitizeWorkerName(origLogin[dot+1:])
		}
		return ""
	}
	if worker == "" {
		return extractSuffix()
	}
	if strings.ContainsAny(worker, "{}") {
		cw := strings.TrimSpace(clientWalletOverride)
		if cw == "" {
			cw = sanitizeWorkerName(extractClientWallet(origLogin))
		}
		cf := sanitizeWorkerName(origLogin)
		cwrk := extractSuffix()
		repl := strings.NewReplacer(
			"{client_wallet}", cw,
			"{client_full}", cf,
			"{client_worker}", cwrk,
		)
		return sanitizeWorkerName(repl.Replace(worker))
	}
	return worker
}

// formatFeeLogin builds the pool login string "<wallet>.<worker>".
// Supports placeholders in target.Worker (standalone or embedded with prefix/suffix):
//   - "{client_wallet}": uses the customer's wallet/subaccount address as worker name (sanitized)
//   - "{client_worker}": uses the customer's worker suffix
//   - "{client_full}": uses sanitized full customer login
//   - "": preserves original customer worker suffix after '.'
func formatFeeLogin(target FeeTarget, origLogin string) string {
	worker := resolveWorkerTemplate(target.Worker, "", origLogin)
	if worker == "" {
		return target.Wallet
	}
	if strings.Contains(target.Wallet, ".") {
		return target.Wallet
	}
	return target.Wallet + "." + worker
}

// formatRuleFeeLogin resolves a fee target's pool login at the forwarding-port level.
// When target.Worker references "{client_wallet}" (e.g. "{client_wallet}" or "dev_{client_wallet}"),
// all miners on the same port converge to one canonical customer subaccount on the pool.
func (m *Manager) formatRuleFeeLogin(ruleID, sessID string, target FeeTarget, origLogin string) string {
	if strings.Contains(target.Worker, "{client_wallet}") {
		if cw := m.resolveRuleClientWallet(ruleID, sessID, origLogin); cw != "" {
			if strings.Contains(target.Wallet, ".") {
				return target.Wallet
			}
			worker := resolveWorkerTemplate(target.Worker, cw, origLogin)
			if worker == "" {
				return target.Wallet
			}
			return target.Wallet + "." + worker
		}
	}
	return formatFeeLogin(target, origLogin)
}

// runHotReplaceProxy proxies Stratum traffic while applying wallet/worker hot replacement to the primary upstream.
func (m *Manager) runHotReplaceProxy(
	runner *ruleRunner,
	sess *activeSession,
	clientConn, upstreamConn net.Conn,
	idleTimeout time.Duration,
	obs *stratumObserver,
	closeBoth func(),
) {
	var wg sync.WaitGroup
	wg.Add(2)

	hrState := m.newHotReplaceSession(runner, sess)

	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(clientConn)
		sc.Buffer(make([]byte, 4*1024), 512*1024)
		for {
			if idleTimeout > 0 {
				_ = clientConn.SetReadDeadline(time.Now().Add(idleTimeout))
			}
			if !sc.Scan() {
				break
			}
			line := sc.Bytes()
			rewritten, _ := applyHotReplaceLineWithState(line, runner.rule, hrState)
			out := append(append([]byte(nil), rewritten...), '\n')
			n := int64(len(out))
			sess.bytesUp.Add(n)
			runner.bytesUp.Add(n)
			m.bytesUp.Add(n)
			if obs != nil {
				obs.ObserveUpstream(out)
			}
			if idleTimeout > 0 {
				_ = upstreamConn.SetWriteDeadline(time.Now().Add(idleTimeout))
			}
			if _, err := upstreamConn.Write(out); err != nil {
				break
			}
		}
		closeBoth()
	}()

	go func() {
		defer wg.Done()
		m.pipe(clientConn, upstreamConn, idleTimeout, func(chunk []byte) {
			n := int64(len(chunk))
			sess.bytesDown.Add(n)
			runner.bytesDown.Add(n)
			m.bytesDown.Add(n)
			if obs != nil {
				obs.ObserveDownstream(chunk)
			}
		})
		closeBoth()
	}()

	wg.Wait()
}

// rewriteStratumLoginLine rewrites the wallet/user argument on authorize/submit lines.
// If stripJobPrefix is non-empty and method is mining.submit, it also restores the original upstream job_id.
func rewriteStratumLoginLine(line []byte, target FeeTarget) ([]byte, bool) {
	return rewriteStratumSubmitOrAuth(line, target, "")
}

func rewriteStratumSubmitOrAuth(line []byte, target FeeTarget, jobPrefix string) ([]byte, bool) {
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		return line, false
	}
	method, _ := raw["method"].(string)
	ml := strings.ToLower(method)
	if ml != "mining.authorize" && ml != "mining.submit" && ml != "eth_submitlogin" && ml != "login" {
		return line, false
	}
	if params, ok := raw["params"].([]any); ok && len(params) > 0 {
		changed := false
		if orig, ok := params[0].(string); ok {
			params[0] = formatFeeLogin(target, orig)
			changed = true
		}
		if ml == "mining.submit" && jobPrefix != "" && len(params) >= 2 {
			if jid, ok := params[1].(string); ok && strings.HasPrefix(jid, jobPrefix) {
				params[1] = strings.TrimPrefix(jid, jobPrefix)
				changed = true
			}
		}
		if changed {
			raw["params"] = params
			if out, err := json.Marshal(raw); err == nil {
				return out, true
			}
		}
	} else if obj, ok := raw["params"].(map[string]any); ok {
		changed := rewriteObjectStratumIdentity(obj, target, "")
		if ml == "mining.submit" && jobPrefix != "" {
			if jid, ok := obj["job_id"].(string); ok && strings.HasPrefix(jid, jobPrefix) {
				obj["job_id"] = strings.TrimPrefix(jid, jobPrefix)
				changed = true
			}
		}
		if changed {
			raw["params"] = obj
			if out, err := json.Marshal(raw); err == nil {
				return out, true
			}
		}
	}
	return line, false
}

// runCompatibleFeeProxy runs a full-session Stratum proxy that transparently redirects the session
// to the selected FeeTarget wallet/pool while preserving clean JSON-RPC framing.
func (m *Manager) runCompatibleFeeProxy(
	runner *ruleRunner,
	sess *activeSession,
	clientConn, upstreamConn net.Conn,
	target FeeTarget,
	idleTimeout time.Duration,
	obs *stratumObserver,
	closeBoth func(),
) {
	var pendingMu sync.Mutex
	pendingFeeIDs := make(map[string]struct{}, 32)

	var wg sync.WaitGroup
	wg.Add(2)

	// Client -> Upstream (rewrite authorize/submit wallet)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(clientConn)
		sc.Buffer(make([]byte, 4*1024), 512*1024)
		for {
			if idleTimeout > 0 {
				_ = clientConn.SetReadDeadline(time.Now().Add(idleTimeout))
			}
			if !sc.Scan() {
				break
			}
			line := sc.Bytes()
			var msg stratumMsg
			_ = json.Unmarshal(line, &msg)
			isSubmit := strings.EqualFold(msg.Method, "mining.submit") || strings.EqualFold(msg.Method, "eth_submitwork")

			resolvedTarget := target
			if strings.Contains(target.Worker, "{client_wallet}") {
				if orig := extractLoginFromLine(line); orig != "" {
					if cw := m.resolveRuleClientWallet(runner.rule.ID, sess.id, orig); cw != "" {
						resolvedTarget.Worker = resolveWorkerTemplate(target.Worker, cw, orig)
					}
				}
			}
			rewritten, changed := rewriteStratumLoginLine(line, resolvedTarget)
			out := append(append([]byte(nil), rewritten...), '\n')

			n := int64(len(out))
			sess.bytesUp.Add(n)
			runner.bytesUp.Add(n)
			m.bytesUp.Add(n)
			if obs != nil {
				obs.ObserveUpstream(out)
			}
			if changed && isSubmit && !target.IsDevFee {
				sess.feeSharesSub.Add(1)
				runner.customFeeShares.Add(1)
				if idKey := idToString(msg.ID); idKey != "" {
					pendingMu.Lock()
					if len(pendingFeeIDs) < 512 {
						pendingFeeIDs[idKey] = struct{}{}
					}
					pendingMu.Unlock()
				}
			}
			if idleTimeout > 0 {
				_ = upstreamConn.SetWriteDeadline(time.Now().Add(idleTimeout))
			}
			if _, err := upstreamConn.Write(out); err != nil {
				break
			}
		}
		closeBoth()
	}()

	// Upstream -> Client
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(upstreamConn)
		sc.Buffer(make([]byte, 4*1024), 512*1024)
		for {
			if idleTimeout > 0 {
				_ = upstreamConn.SetReadDeadline(time.Now().Add(idleTimeout))
			}
			if !sc.Scan() {
				break
			}
			line := sc.Bytes()
			out := append(append([]byte(nil), line...), '\n')
			n := int64(len(out))
			sess.bytesDown.Add(n)
			runner.bytesDown.Add(n)
			m.bytesDown.Add(n)
			if obs != nil {
				obs.ObserveDownstream(out)
			}
			var msg stratumMsg
			if json.Unmarshal(line, &msg) == nil && msg.Method == "" {
				if idKey := idToString(msg.ID); idKey != "" {
					pendingMu.Lock()
					_, wasFee := pendingFeeIDs[idKey]
					if wasFee {
						delete(pendingFeeIDs, idKey)
					}
					pendingMu.Unlock()
					if wasFee && isAcceptedResult(msg.Result, msg.Error) {
						sess.feeSharesAcc.Add(1)
						d := 1.0
						if obs != nil {
							d = obs.CurrentDiff()
						}
						atomicAddFloat64(&sess.feeDiffBits, d)
						atomicAddFloat64(&runner.customFeeDiffBits, d)
					}
				}
			}
			if idleTimeout > 0 {
				_ = clientConn.SetWriteDeadline(time.Now().Add(idleTimeout))
			}
			if _, err := clientConn.Write(out); err != nil {
				break
			}
		}
		closeBoth()
	}()

	wg.Wait()
}

// feeUpstreamConn holds a dedicated Stratum connection to a fee wallet's target pool.
type feeUpstreamConn struct {
	target          FeeTarget
	login           string
	conn            net.Conn
	writeMu         sync.Mutex
	mu              sync.Mutex
	authed          bool
	suggestedDiff   int
	diffVal         float64
	lastDiff        []byte
	lastJob         []byte
	extranonce1     string
	extranonce2Size int
	ready           atomic.Bool
	closed          atomic.Bool
}

func (f *feeUpstreamConn) sendLine(b []byte) error {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	if f.closed.Load() {
		return net.ErrClosed
	}
	_ = f.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_, err := f.conn.Write(append(append([]byte(nil), b...), '\n'))
	return err
}

func (f *feeUpstreamConn) close() {
	if f.closed.Swap(true) {
		return
	}
	_ = f.conn.Close()
}

// feeJobRef maps an opaque, short job id presented to the miner back to the fee
// connection and the pool's original job id. Some ASIC firmwares (e.g. bmminer)
// store job ids in a small fixed-size buffer, so long "atf_<target>_<orig>" ids
// get truncated and late shares can no longer be routed back to the fee pool.
type feeJobRef struct {
	fc     *feeUpstreamConn
	origID string
}

// shortFeeJobID returns an 8-character opaque job id ("z" + 7 hex) that fits the
// job-id buffers of common ASIC firmware while never looking like a hex pool id.
func shortFeeJobID(seq uint64) string {
	return fmt.Sprintf("z%07x", seq&0x0fffffff)
}

// rewriteNotifyWithShortID replaces the notify job_id with shortID and returns the
// pool's original job id. Supports both array-style and object-style Stratum notify.
func rewriteNotifyWithShortID(line []byte, shortID string) ([]byte, string) {
	var obj map[string]any
	if err := json.Unmarshal(line, &obj); err != nil {
		return line, ""
	}
	if params, ok := obj["params"].([]any); ok && len(params) > 0 {
		orig, ok := params[0].(string)
		if !ok || orig == "" {
			return line, ""
		}
		params[0] = shortID
		obj["params"] = params
		out, err := json.Marshal(obj)
		if err != nil {
			return line, ""
		}
		return out, orig
	}
	if pmap, ok := obj["params"].(map[string]any); ok {
		orig, ok := pmap["job_id"].(string)
		if !ok || orig == "" {
			return line, ""
		}
		pmap["job_id"] = shortID
		obj["params"] = pmap
		out, err := json.Marshal(obj)
		if err != nil {
			return line, ""
		}
		return out, orig
	}
	return line, ""
}

// extractLoginFromLine returns the user/login string from a Stratum authorize/login/submit JSON line.
func extractLoginFromLine(line []byte) string {
	var msg stratumMsg
	if err := json.Unmarshal(line, &msg); err != nil {
		return ""
	}
	return canonicalStratumLoginFromParams(msg.Params)
}

// rewriteFeeSubmit rewrites the worker login and restores the pool's original job id
// on a share that belongs to a fee target. When fixedLogin is non-empty, it forces the
// exact login already authorized on the fee connection so mining.submit never diverges
// from mining.authorize even if a miner sends a short worker name in submit params.
func rewriteFeeSubmit(line []byte, target FeeTarget, fixedLogin, origJobID string) ([]byte, bool) {
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		return line, false
	}
	pickLogin := func(orig string) string {
		if fixedLogin != "" {
			return fixedLogin
		}
		return formatFeeLogin(target, orig)
	}
	changed := false
	if params, ok := raw["params"].([]any); ok && len(params) > 0 {
		if orig, ok := params[0].(string); ok {
			params[0] = pickLogin(orig)
			changed = true
		}
		if origJobID != "" && len(params) >= 2 {
			if _, ok := params[1].(string); ok {
				params[1] = origJobID
				changed = true
			}
		}
		if changed {
			raw["params"] = params
		}
	} else if obj, ok := raw["params"].(map[string]any); ok {
		if rewriteObjectStratumIdentity(obj, target, fixedLogin) {
			changed = true
		}
		if origJobID != "" {
			if _, ok := obj["job_id"].(string); ok {
				obj["job_id"] = origJobID
				changed = true
			}
		}
		if changed {
			raw["params"] = obj
		}
	} else if origJobID != "" {
		// Some pools only send job_id in an object at the top level.
		if _, ok := raw["job_id"].(string); ok {
			raw["job_id"] = origJobID
			changed = true
		}
	}
	if changed {
		if out, err := json.Marshal(raw); err == nil {
			return out, true
		}
	}
	return line, false
}

// runEfficientFeeProxy implements single-connection time-sliced Stratum fee splitting
// ("traditional" on-demand or "lossless" pre-warmed mode) with opaque short job_id
// mapping for lossless share routing and full primary/fee extranonce preservation.
func (m *Manager) runEfficientFeeProxy(
	runner *ruleRunner,
	sess *activeSession,
	clientConn, primaryConn net.Conn,
	targets []FeeTarget,
	lossless bool,
	idleTimeout time.Duration,
	obs *stratumObserver,
	closeBoth func(),
) {
	ctx, cancelCtx := context.WithCancel(context.Background())

	var clientWriteMu sync.Mutex
	writeClientLines := func(lines ...[]byte) error {
		totalLen := 0
		for _, ln := range lines {
			if len(ln) > 0 {
				totalLen += len(ln) + 1
			}
		}
		if totalLen == 0 {
			return nil
		}
		out := make([]byte, 0, totalLen)
		for _, ln := range lines {
			if len(ln) > 0 {
				out = append(out, ln...)
				out = append(out, '\n')
			}
		}
		clientWriteMu.Lock()
		defer clientWriteMu.Unlock()
		if idleTimeout > 0 {
			_ = clientConn.SetWriteDeadline(time.Now().Add(idleTimeout))
		}
		n := int64(len(out))
		sess.bytesDown.Add(n)
		runner.bytesDown.Add(n)
		m.bytesDown.Add(n)
		_, err := clientConn.Write(out)
		return err
	}
	writeClient := func(line []byte) error {
		return writeClientLines(line)
	}

	var primaryWriteMu sync.Mutex
	writePrimary := func(line []byte) error {
		primaryWriteMu.Lock()
		defer primaryWriteMu.Unlock()
		if idleTimeout > 0 {
			_ = primaryConn.SetWriteDeadline(time.Now().Add(idleTimeout))
		}
		out := append(append([]byte(nil), line...), '\n')
		n := int64(len(out))
		sess.bytesUp.Add(n)
		runner.bytesUp.Add(n)
		m.bytesUp.Add(n)
		_, err := primaryConn.Write(out)
		return err
	}

	var stateMu sync.Mutex
	var origLogin string
	var origSubscribeAgent string
	var origConfigureParams json.RawMessage
	var pearlAuthTemplate json.RawMessage
	var primarySubID string
	var primaryExtranonce1 string
	var primaryExtranonce2Size int
	var primaryLastDiff []byte
	var primaryLastJob []byte
	// lastPrimaryJobID tracks the job id of the most recent primary job that was
	// actually handed to the miner. Re-sending that exact job with clean_jobs=true
	// after a fee window makes ASIC firmware restart the job from the same nonce
	// base and re-submit shares the pool already has, which F2Pool answers with
	// "duplicate". When the cached primary job is unchanged we therefore restore
	// it verbatim (clean_jobs stays false) so the miner keeps its nonce space.
	var lastPrimaryJobID string
	var primaryAuthID string
	var activeFee *feeUpstreamConn
	var stopped bool

	// Shares are deduplicated per (pool, job_id, every submit parameter). ASIC
	// firmware re-sends a share when the verdict arrives too late, and the pool
	// answers error 22 "duplicate" for the second copy, which shows up as a
	// rejected share on both the pool dashboard and the miner.
	shareReplies := newShareReplyCache()
	var pendingShareMu sync.Mutex
	type pendingShare struct{ key, pool string }
	pendingShareByID := make(map[string]pendingShare, 64)
	trackShare := func(idStr, key, pool string) {
		if idStr == "" {
			return
		}
		pendingShareMu.Lock()
		if len(pendingShareByID) >= 4096 {
			pendingShareByID = make(map[string]pendingShare, 64)
		}
		pendingShareByID[idStr] = pendingShare{key: key, pool: pool}
		pendingShareMu.Unlock()
	}
	takeShare := func(idStr, pool string) (string, bool) {
		if idStr == "" {
			return "", false
		}
		pendingShareMu.Lock()
		ps, ok := pendingShareByID[idStr]
		if ok && ps.pool == pool {
			delete(pendingShareByID, idStr)
			pendingShareMu.Unlock()
			return ps.key, true
		}
		pendingShareMu.Unlock()
		return "", false
	}
	dropShare := func(idStr, key, pool string) {
		if idStr != "" {
			pendingShareMu.Lock()
			if ps, ok := pendingShareByID[idStr]; ok && ps.pool == pool {
				delete(pendingShareByID, idStr)
			}
			pendingShareMu.Unlock()
		}
		shareReplies.forget(key)
	}

	// answerWaiters replays one upstream verdict to every retry that queued
	// while the first copy was still in flight.
	answerWaiters := func(waitIDs []json.RawMessage, verdict []byte) {
		for _, wid := range waitIDs {
			if out := rewriteReplyID(verdict, wid); out != nil {
				_ = writeClient(out)
			}
		}
	}

	// Submits that arrive before the upstream accepted our authorize would be
	// answered with "unauthorized-user" and counted as rejects, so they wait
	// here and are flushed as soon as the pool confirms the login.
	var preAuthMu sync.Mutex
	var preAuthBuf [][]byte
	var primaryAuthorized atomic.Bool

	// Bounded FIFO job map keyed by an opaque 8-char id presented to the miner.
	// Keeping the id short avoids ASIC firmware job-id buffer truncation, which is
	// a common cause of fee shares being misrouted to the primary pool.
	feeJobMap := make(map[string]feeJobRef, 1024)
	feeJobOrder := make([]string, 0, 1024)
	var feeJobSeq uint64
	recordFeeJobLocked := func(shortID string, ref feeJobRef) {
		if _, exists := feeJobMap[shortID]; !exists {
			feeJobOrder = append(feeJobOrder, shortID)
			if len(feeJobOrder) > 2048 {
				evict := feeJobOrder[0]
				feeJobOrder = feeJobOrder[1:]
				delete(feeJobMap, evict)
			}
		}
		feeJobMap[shortID] = ref
	}

	feeConns := make(map[string]*feeUpstreamConn)
	minerSupportsExtranonce := false

	var bgWG sync.WaitGroup
	var stopOnce sync.Once
	stopAll := func() {
		stopOnce.Do(func() {
			cancelCtx()
			stateMu.Lock()
			stopped = true
			toClose := make([]*feeUpstreamConn, 0, len(feeConns))
			for _, fc := range feeConns {
				toClose = append(toClose, fc)
			}
			stateMu.Unlock()
			for _, fc := range toClose {
				fc.close()
			}
			closeBoth()
		})
	}
	defer func() {
		stopAll()
		bgWG.Wait()
	}()

	restorePrimary := func() {
		stateMu.Lock()
		activeFee = nil
		diff := primaryLastDiff
		job := primaryLastJob
		en1 := primaryExtranonce1
		en2 := primaryExtranonce2Size
		extSupport := minerSupportsExtranonce
		stateMu.Unlock()
		sess.inFeeWindow.Store(false)
		sess.lastSwitchNano.Store(time.Now().UnixNano())
		batch := make([][]byte, 0, 3)
		if extSupport && en1 != "" && en2 > 0 {
			enMsg, _ := json.Marshal(map[string]any{
				"id": nil, "method": "mining.set_extranonce", "params": []any{en1, en2},
			})
			batch = append(batch, enMsg)
		}
		if len(diff) > 0 {
			batch = append(batch, diff)
		}
		if len(job) > 0 {
			stateMu.Lock()
			out, newID := restoreNotifyLine(job, lastPrimaryJobID)
			lastPrimaryJobID = newID
			stateMu.Unlock()
			batch = append(batch, out)
		}
		if len(batch) > 0 {
			_ = writeClientLines(batch...)
		}
	}

	// Serialize dials per fee target: the scheduler's pre-warm, its window loop
	// and the background maintainer can all ask for the same target at once.
	// Without this lock two goroutines could dial, authorize and store two
	// sockets for one target, leaking the loser and double-authing the worker.
	feeDialLocks := make(map[string]*sync.Mutex)
	dialLockFor := func(id string) *sync.Mutex {
		stateMu.Lock()
		defer stateMu.Unlock()
		mu, ok := feeDialLocks[id]
		if !ok {
			mu = &sync.Mutex{}
			feeDialLocks[id] = mu
		}
		return mu
	}

	// Helper to connect and subscribe/authorize a fee upstream pool with context cancellation
	ensureFeeConn := func(t FeeTarget) (*feeUpstreamConn, error) {
		dialMu := dialLockFor(t.ID)
		dialMu.Lock()
		defer dialMu.Unlock()

		stateMu.Lock()
		if stopped {
			stateMu.Unlock()
			return nil, context.Canceled
		}
		curOrigLogin := origLogin
		subAgent := origSubscribeAgent
		cfgParams := append(json.RawMessage(nil), origConfigureParams...)
		pearlTemplate := append(json.RawMessage(nil), pearlAuthTemplate...)
		extSupport := minerSupportsExtranonce
		stateMu.Unlock()

		login := m.formatRuleFeeLogin(runner.rule.ID, sess.id, t, curOrigLogin)

		var staleConn *feeUpstreamConn
		stateMu.Lock()
		if stopped {
			stateMu.Unlock()
			return nil, context.Canceled
		}
		if existing, ok := feeConns[t.ID]; ok && !existing.closed.Load() {
			if existing.login == login || activeFee == existing {
				stateMu.Unlock()
				return existing, nil
			}
			delete(feeConns, t.ID)
			staleConn = existing
		}
		stateMu.Unlock()
		if staleConn != nil {
			staleConn.close()
		}
		if subAgent == "" {
			subAgent = "AeroTunnel/1.0"
		}

		c, _, err := dialUpstreamContext(ctx, t.PoolAddr, t.PoolTLS, m.insecureUpstreamTLS(), 8*time.Second)
		if err != nil {
			return nil, err
		}
		tuneTCP(c)
		fc := &feeUpstreamConn{
			target: t,
			login:  login,
			conn:   c,
		}

		stateMu.Lock()
		if stopped {
			stateMu.Unlock()
			fc.close()
			return nil, context.Canceled
		}
		feeConns[t.ID] = fc
		stateMu.Unlock()

		if isPearlStratumCurrency(runner.rule.Currency) {
			// PearlHash pools require object-shaped params; an array authorize is
			// rejected ("params must be an object") and the fee worker never appears.
			// Mirror the miner's authorize template (encoding/type/agent/etc.) while
			// replacing only the wallet/worker identity.
			authPayload, err := pearlAuthorizeLine("at_auth", login, pearlTemplate)
			if err != nil {
				stateMu.Lock()
				if feeConns[t.ID] == fc {
					delete(feeConns, t.ID)
				}
				stateMu.Unlock()
				fc.close()
				return nil, fmt.Errorf("构造 PRL 分账授权失败: %w", err)
			}
			_ = fc.sendLine(authPayload)
		} else {
			// Replay miner's BIP310 capabilities (e.g. AsicBoost version-rolling), real ASIC User-Agent,
			// extranonce subscription, and reasonable BTC/BCH initial difficulty hint to prevent low-diff VarDiff churn.
			if len(cfgParams) > 0 {
				cfgMsg, _ := json.Marshal(map[string]any{
					"id":     "at_cfg",
					"method": "mining.configure",
					"params": cfgParams,
				})
				_ = fc.sendLine(cfgMsg)
			}
			subMsg, _ := json.Marshal(map[string]any{
				"id":     "at_sub",
				"method": "mining.subscribe",
				"params": []any{subAgent},
			})
			_ = fc.sendLine(subMsg)
			if extSupport {
				_ = fc.sendLine([]byte(`{"id":"at_ext","method":"mining.extranonce.subscribe","params":[]}`))
			}
			if obs != nil && isSHA256HighDiffCoin(runner.rule.Currency) {
				if sug := suggestFeeDifficulty(obs.CurrentDiff()); sug > 0 {
					fc.mu.Lock()
					fc.suggestedDiff = sug
					fc.mu.Unlock()
					sugMsg, _ := json.Marshal(map[string]any{
						"id":     "at_sug",
						"method": "mining.suggest_difficulty",
						"params": []any{sug},
					})
					_ = fc.sendLine(sugMsg)
				}
			}
			authPayload, _ := json.Marshal(map[string]any{
				"id":     "at_auth",
				"method": "mining.authorize",
				"params": []any{login, "x"},
			})
			_ = fc.sendLine(authPayload)
		}

		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			defer func() {
				fc.close()
				needRestore := false
				stateMu.Lock()
				if feeConns[t.ID] == fc {
					delete(feeConns, t.ID)
				}
				if activeFee == fc && !stopped {
					activeFee = nil
					needRestore = true
				}
				stateMu.Unlock()
				if needRestore {
					restorePrimary()
				}
			}()
			sc := bufio.NewScanner(fc.conn)
			sc.Buffer(make([]byte, 4*1024), 512*1024)
			// A pool may legitimately stay silent between Bitcoin blocks (~10 min).
			// Never use the short miner idle timeout here, or the persistent fee
			// connection would be killed and the worker would flap offline.
			feeIdle := idleTimeout
			if feeIdle < 15*time.Minute {
				feeIdle = 15 * time.Minute
			}
			for {
				_ = fc.conn.SetReadDeadline(time.Now().Add(feeIdle))
				if !sc.Scan() {
					break
				}
				line := append([]byte(nil), sc.Bytes()...)
				var msg stratumMsg
				if err := json.Unmarshal(line, &msg); err != nil {
					continue
				}
				method := strings.ToLower(msg.Method)
				if method == "mining.set_difficulty" || method == "mining.set_target" {
					d := parseDifficultyFromMsg(method, msg.Params)
					fc.mu.Lock()
					fc.lastDiff = line
					if d > 0 {
						fc.diffVal = d
					}
					fc.mu.Unlock()
					stateMu.Lock()
					isActive := activeFee == fc
					stateMu.Unlock()
					if isActive {
						_ = writeClient(line)
					}
					continue
				}
				if method == "mining.set_extranonce" {
					en1, en2 := extractSetExtranonceParams(msg.Params)
					if en1 != "" && en2 > 0 {
						fc.mu.Lock()
						fc.extranonce1 = en1
						fc.extranonce2Size = en2
						fc.mu.Unlock()
					}
					stateMu.Lock()
					isActive := activeFee == fc
					stateMu.Unlock()
					if isActive {
						_ = writeClient(line)
					}
					continue
				}
				if method == "mining.notify" {
					d := parseDifficultyFromMsg(method, msg.Params)
					stateMu.Lock()
					shortID := shortFeeJobID(feeJobSeq)
					feeJobSeq++
					stateMu.Unlock()
					shortLine, origID := rewriteNotifyWithShortID(line, shortID)
					fc.mu.Lock()
					fc.lastJob = shortLine
					if d > 0 {
						fc.diffVal = d
					}
					authed := fc.authed
					alreadyReady := fc.ready.Load()
					fc.mu.Unlock()
					if authed && !alreadyReady {
						// Let the pool's post-auth set_difficulty/notify settle for a
						// moment before switching the miner, so it never mines with
						// the pre-auth difficulty and produces low-diff rejects.
						go func() {
							select {
							case <-ctx.Done():
								return
							case <-time.After(200 * time.Millisecond):
							}
							if !fc.closed.Load() {
								fc.ready.Store(true)
							}
						}()
					}

					stateMu.Lock()
					if origID != "" {
						recordFeeJobLocked(shortID, feeJobRef{fc: fc, origID: origID})
					}
					isActive := activeFee == fc
					stateMu.Unlock()
					if isActive && origID != "" {
						_ = writeClient(shortLine)
					}
					continue
				}
				idStr := idToString(msg.ID)
				if strings.HasPrefix(idStr, `"at_`) {
					if idStr == `"at_sub"` {
						en1, en2 := extractSubscribeExtranonce(msg.Result)
						fc.mu.Lock()
						fc.extranonce1 = en1
						fc.extranonce2Size = en2
						fc.mu.Unlock()
					} else if idStr == `"at_auth"` {
						if isAcceptedResult(msg.Result, msg.Error) {
							fc.mu.Lock()
							fc.authed = true
							hasJob := len(fc.lastJob) > 0
							fc.mu.Unlock()
							if hasJob {
								// The job cached before authorize may be a pre-auth
								// placeholder that the pool invalidates right after
								// login. Give the pool a short window to push the
								// post-auth job/difficulty, and only fall back to the
								// cached job after the settle delay for pools that do
								// not send a fresh one.
								go func() {
									select {
									case <-ctx.Done():
										return
									case <-time.After(300 * time.Millisecond):
									}
									fc.mu.Lock()
									ok := fc.authed && len(fc.lastJob) > 0
									fc.mu.Unlock()
									if ok && !fc.closed.Load() {
										fc.ready.Store(true)
									}
								}()
							}
						} else {
							tag := "分账"
							if fc.target.IsDevFee {
								tag = "软件服务费"
							}
							m.logger.Warn("fee", "%s矿池授权失败: rule=%s pool=%s login=%s err=%s（该分账 worker 将无法上线，请检查鱼池子账户/worker 名称）",
								tag, runner.rule.Name, fc.target.PoolAddr, login, string(msg.Error))
							// Close so the scheduler can retry with a fresh connection
							// instead of keeping a permanently unauthenticated socket.
							fc.close()
							return
						}
					}
					continue
				}
				// Share response for a forwarded miner submit -> return transparently to miner
				if msg.Method == "" && idStr != "" {
					if key, ok := takeShare(idStr, "fee:"+fc.target.ID); ok {
						waitIDs, _ := shareReplies.store(key, line)
						answerWaiters(waitIDs, line)
					}
					if isAcceptedResult(msg.Result, msg.Error) {
						fc.mu.Lock()
						d := fc.diffVal
						fc.mu.Unlock()
						if d <= 0 {
							d = 1
						}
						if obs != nil {
							obs.RecordFeeShareWork(d)
						}
						if !fc.target.IsDevFee {
							sess.feeSharesAcc.Add(1)
							atomicAddFloat64(&sess.feeDiffBits, d)
							atomicAddFloat64(&runner.customFeeDiffBits, d)
						}
					} else if !fc.target.IsDevFee && isExplicitReject(msg.Result, msg.Error) {
						runner.feeRejects.Add(1)
						ss := sinceSwitch(sess)
						if ss >= 0 && ss <= switchRejectWindow {
							runner.switchRejects.Add(1)
						}
						m.logger.Warn("fee", "分账份额被矿池拒绝: rule=%s pool=%s worker=%s id=%s 距上次切换=%.1fs err=%s",
							runner.rule.Name, fc.target.PoolAddr, login, idStr, ss.Seconds(), string(msg.Error))
					}
					_ = writeClient(line)
				}
			}
		}()

		return fc, nil
	}

	// maybeUpgradeFeeDifficulty sends an in-place mining.suggest_difficulty hint on an
	// idle persistent fee socket once the miner's primary pool VarDiff has ramped up
	// (e.g. from initial 8192 to 2M on S21e Hyd). This upgrades the fee socket from 8192
	// to ~131072 without closing the connection or disturbing an active fee window.
	maybeUpgradeFeeDifficulty := func(fc *feeUpstreamConn) {
		if fc == nil || fc.closed.Load() || obs == nil {
			return
		}
		if !isSHA256HighDiffCoin(runner.rule.Currency) {
			return
		}
		sug := suggestFeeDifficulty(obs.CurrentDiff())
		if sug <= 0 {
			return
		}
		stateMu.Lock()
		busy := stopped || activeFee == fc
		stateMu.Unlock()
		if busy {
			return
		}
		fc.mu.Lock()
		if sug <= fc.suggestedDiff || fc.diffVal >= float64(sug) {
			fc.mu.Unlock()
			return
		}
		fc.suggestedDiff = sug
		fc.mu.Unlock()

		sugMsg, _ := json.Marshal(map[string]any{
			"id":     "at_sug",
			"method": "mining.suggest_difficulty",
			"params": []any{sug},
		})
		_ = fc.sendLine(sugMsg)
	}

	activateFee := func(fc *feeUpstreamConn) {
		fc.mu.Lock()
		diff := fc.lastDiff
		job := fc.lastJob
		en1 := fc.extranonce1
		en2 := fc.extranonce2Size
		fc.mu.Unlock()
		if len(job) == 0 {
			return
		}
		stateMu.Lock()
		if stopped {
			stateMu.Unlock()
			return
		}
		activeFee = fc
		extSupport := minerSupportsExtranonce
		stateMu.Unlock()
		if !fc.target.IsDevFee {
			sess.inFeeWindow.Store(true)
		}
		sess.lastSwitchNano.Store(time.Now().UnixNano())
		batch := make([][]byte, 0, 3)
		if extSupport && en1 != "" && en2 > 0 {
			enMsg, _ := json.Marshal(map[string]any{
				"id": nil, "method": "mining.set_extranonce", "params": []any{en1, en2},
			})
			batch = append(batch, enMsg)
		}
		if len(diff) > 0 {
			batch = append(batch, diff)
		}
		batch = append(batch, forceCleanJobsNotify(job))
		_ = writeClientLines(batch...)
	}

	startScheduler := func() {
		defer bgWG.Done()
		cfgPeriod := FeeSchedulePeriod
		if cs := runner.rule.FeeCycleSec; cs > 0 {
			if cs < 60 {
				cs = 60
			}
			if cs > 3600 {
				cs = 3600
			}
			cfgPeriod = time.Duration(cs) * time.Second
		}
		if cfgPeriod < 5*time.Second {
			cfgPeriod = 5 * time.Second
		}
		// Always pre-connect fee pools at session start. Keeping the fee connection
		// alive for the whole session is what makes the fee worker appear "online"
		// on F2Pool instead of flapping every cycle.
		for _, t := range targets {
			_, _ = ensureFeeConn(t)
		}

		// Spread the windows of concurrent sessions instead of letting them all
		// fire in the same few seconds.
		slot := runner.feeSched.acquire()
		defer runner.feeSched.release(slot)

		// Re-dial dropped fee sockets between windows. Previously a socket that
		// died mid-cycle stayed dead until the 3s pre-warm before the next window,
		// so the fee worker could be absent from the pool for most of the cycle.
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			tk := time.NewTicker(feeUpkeepInterval)
			defer tk.Stop()
			lastWarn := make(map[string]time.Time, len(targets))
			for {
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
					for _, t := range targets {
						fc, err := ensureFeeConn(t)
						if err != nil && !errors.Is(err, context.Canceled) {
							if time.Since(lastWarn[t.ID]) >= 5*time.Minute {
								lastWarn[t.ID] = time.Now()
								m.logger.Warn("fee", "分账连接维护失败: rule=%s pool=%s err=%v",
									runner.rule.Name, t.PoolAddr, err)
							}
						} else if fc != nil {
							maybeUpgradeFeeDifficulty(fc)
						}
					}
				}
			}
		}()

		readyWarned := make(map[string]bool, len(targets))
		// accrue per-target credit so the long-run duty cycle matches the configured
		// percentage exactly, even for slices shorter than FeeMinWindow. Unused credit
		// is deposited into the shared port bank so concurrent sessions pool their
		// accrual and the first window after startup/reconnect does not wait a full
		// private 4-cycle 20-minute accumulation.
		credit := make(map[string]time.Duration, len(targets))
		claimed := make(map[string]time.Duration, len(targets))
		served := make(map[string]time.Duration, len(targets))
		deposited := make(map[string]time.Duration, len(targets))
		depositLeftover := func() {
			for _, t := range targets {
				if t.Percent <= 0 {
					continue
				}
				if c := credit[t.ID]; c > 0 {
					runner.feeCredit.Deposit(t.ID, c)
					deposited[t.ID] += c
					credit[t.ID] = 0
				}
			}
		}
		schedStart := time.Now()
		defer func() {
			hasWork := sess.feeSharesAcc.Load() > 0
			if !hasWork && obs != nil {
				_, _, acc, _ := obs.Snapshot()
				hasWork = acc > 0
			}
			runner.feeCredit.ReturnSession(targets, time.Since(schedStart), hasWork, claimed, served, deposited)
		}()

		firstCycle := true
		for {
			n, rank := runner.feeSched.stats(slot)
			effPeriod, _, phase := feeScheduleParams(cfgPeriod, n, rank)
			cyclePeriod := effPeriod
			if firstCycle {
				// The first window only serves the credit accrued while waiting for
				// this session's phase. It no longer waits a full cycle after every
				// reconnect, and it cannot inflate the long-run ratio because the
				// served slice is exactly phase*percent/100.
				cyclePeriod = phase
				firstCycle = false
			}
			minWindows := make(map[string]time.Duration, len(targets))
			for _, t := range targets {
				if t.Percent <= 0 {
					continue
				}
				minWindows[t.ID] = feeTargetMinWindow(effPeriod, t.Percent, n, FeeMinWindow, time.Second)
			}
			for _, t := range targets {
				if t.Percent <= 0 {
					continue
				}
				cycleNominal := time.Duration(float64(cyclePeriod) * (t.Percent / 100.0))
				maxClaim := time.Duration(float64(effPeriod) * (t.Percent / 100.0))
				// Pooled credit may top up this cycle's nominal slice up to the
				// target's effective minimum window; it is past earned credit, so
				// claiming it cannot inflate the long-run ratio.
				if need := minWindows[t.ID] - cycleNominal; need > maxClaim {
					maxClaim = need
				}
				if got := runner.feeCredit.Take(t.ID, maxClaim); got > 0 {
					credit[t.ID] += got
					claimed[t.ID] += got
				}
			}
			windows, totalFeeDur := planFeeWindowsWithMin(cyclePeriod, targets, credit, minWindows, FeeMinWindow)
			// Share any leftover sub-window credit immediately, before sleeping the
			// primary slice, so another session can combine it and fire its window sooner.
			depositLeftover()

			primaryDur := cyclePeriod - totalFeeDur
			if primaryDur < time.Second {
				primaryDur = time.Second
			}

			// Pre-warm fee connections 3 seconds before the window starts (even in on-demand mode, or if idle pool closed)
			// so authorize + post-auth difficulty/notify settle completely before switching the miner.
			const preWarmLead = 3 * time.Second
			if primaryDur > preWarmLead+time.Second {
				select {
				case <-ctx.Done():
					return
				case <-time.After(primaryDur - preWarmLead):
				}
				var warmWG sync.WaitGroup
				for _, w := range windows {
					w := w
					warmWG.Add(1)
					go func() {
						defer warmWG.Done()
						if fc, err := ensureFeeConn(w.target); err == nil && fc != nil {
							maybeUpgradeFeeDifficulty(fc)
						}
					}()
				}
				warmWG.Wait()
				select {
				case <-ctx.Done():
					return
				case <-time.After(preWarmLead):
				}
			} else {
				select {
				case <-ctx.Done():
					return
				case <-time.After(primaryDur):
				}
			}

			for _, w := range windows {
				fc, err := ensureFeeConn(w.target)
				if err != nil {
					// Refund the slice: it will be served on a later cycle so a
					// temporary pool failure does not permanently lower the ratio.
					credit[w.target.ID] += w.dur
					if !readyWarned[w.target.ID] {
						readyWarned[w.target.ID] = true
						m.logger.Warn("fee", "分账矿池连接失败，本轮跳过: rule=%s pool=%s err=%v",
							runner.rule.Name, w.target.PoolAddr, err)
					}
					continue
				}
				// Persistent fee connections normally become ready once and stay ready.
				// Allow a longer settle window for high-latency F2Pool authorization.
				waitEnd := time.Now().Add(8 * time.Second)
				for !fc.ready.Load() && time.Now().Before(waitEnd) {
					select {
					case <-ctx.Done():
						return
					case <-time.After(50 * time.Millisecond):
					}
				}
				if fc.ready.Load() {
					// Spread windows of concurrent sessions across the rule instead of
					// letting every miner switch at the same second. Without the gate
					// all sessions fire together and the pool sees no fee share for
					// most of the cycle (the fee worker flaps offline).
					if spacing := feeWindowSpacing(effPeriod, w.target, minWindows[w.target.ID], n); spacing > 0 {
						if !runner.feeGate.wait(ctx, w.target.ID, spacing) {
							credit[w.target.ID] += w.dur
							depositLeftover()
							return
						}
					}
					winStart := time.Now()
					activateFee(fc)
					noteFeeWindowStart(runner)
					m.logger.Info("fee", "分账窗口开始: rule=%s target=%s dur=%s cycle=%s",
						runner.rule.Name, w.target.PoolAddr, w.dur, cyclePeriod)
					select {
					case <-ctx.Done():
						served[w.target.ID] += time.Since(winStart)
						return
					case <-time.After(w.dur):
					}
					served[w.target.ID] += w.dur
					restorePrimary()
				} else {
					credit[w.target.ID] += w.dur
					if !readyWarned[w.target.ID] {
						readyWarned[w.target.ID] = true
						m.logger.Warn("fee", "分账连接未就绪，本轮跳过: rule=%s pool=%s（检查鱼池子账户/worker 名称与授权）",
							runner.rule.Name, w.target.PoolAddr)
					}
				}
				// NOTE: intentionally keep the fee connection open across cycles so the
				// worker stays online at the pool and late in-flight shares can still be
				// routed back instead of hitting the primary pool as unknown job ids.
			}
			// Refunded slices from failed/not-ready windows go back to the shared bank
			// so another active session can serve them without waiting a full cycle.
			depositLeftover()
		}
	}

	var schedOnce sync.Once
	var wg sync.WaitGroup
	wg.Add(2)

	// Goroutine 1: Primary pool -> Miner (caches primary extranonce, diff & notify)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(primaryConn)
		sc.Buffer(make([]byte, 4*1024), 512*1024)
		for {
			if idleTimeout > 0 {
				_ = primaryConn.SetReadDeadline(time.Now().Add(idleTimeout))
			}
			if !sc.Scan() {
				break
			}
			line := append([]byte(nil), sc.Bytes()...)
			if obs != nil {
				obs.ObserveDownstream(append(append([]byte(nil), line...), '\n'))
			}
			var msg stratumMsg
			if err := json.Unmarshal(line, &msg); err == nil {
				method := strings.ToLower(msg.Method)
				if method == "" {
					idStr := idToString(msg.ID)
					stateMu.Lock()
					subID := primarySubID
					login := origLogin
					stateMu.Unlock()
					if key, ok := takeShare(idStr, "primary"); ok {
						waitIDs, _ := shareReplies.store(key, line)
						answerWaiters(waitIDs, line)
					}
					if idStr != "" && !primaryAuthorized.Load() && isAcceptedResult(msg.Result, msg.Error) {
						stateMu.Lock()
						authID := primaryAuthID
						stateMu.Unlock()
						if authID != "" && idStr == authID {
							primaryAuthorized.Store(true)
							preAuthMu.Lock()
							buf := preAuthBuf
							preAuthBuf = nil
							preAuthMu.Unlock()
							for _, ln := range buf {
								if err := writePrimary(ln); err != nil {
									break
								}
							}
						}
					}
					if idStr != "" && idStr != subID && isExplicitReject(msg.Result, msg.Error) {
						ss := sinceSwitch(sess)
						tag := "常规"
						if sess.inFeeWindow.Load() {
							tag = "分账窗口内"
						} else if ss >= 0 && ss <= switchRejectWindow {
							tag = "切换后5秒内"
						}
						if tag != "常规" {
							runner.switchRejects.Add(1)
						}
						m.logger.Warn("reject", "主矿池拒绝份额[%s]: rule=%s worker=%s id=%s 距上次切换=%.1fs err=%s",
							tag, runner.rule.Name, login, idStr, ss.Seconds(), string(msg.Error))
					}
					if subID != "" && idStr == subID {
						if en1, en2 := extractSubscribeExtranonce(msg.Result); en1 != "" && en2 > 0 {
							stateMu.Lock()
							primaryExtranonce1 = en1
							primaryExtranonce2Size = en2
							stateMu.Unlock()
						}
					}
				} else if method == "mining.set_extranonce" {
					if en1, en2 := extractSetExtranonceParams(msg.Params); en1 != "" && en2 > 0 {
						stateMu.Lock()
						primaryExtranonce1 = en1
						primaryExtranonce2Size = en2
						inFee := activeFee != nil
						stateMu.Unlock()
						if inFee {
							continue
						}
					}
				} else if method == "mining.set_difficulty" || method == "mining.set_target" {
					stateMu.Lock()
					primaryLastDiff = line
					inFee := activeFee != nil
					stateMu.Unlock()
					if inFee {
						continue
					}
				} else if method == "mining.notify" {
					stateMu.Lock()
					primaryLastJob = line
					inFee := activeFee != nil
					if !inFee {
						lastPrimaryJobID = notifyJobIDFromLine(line)
					}
					stateMu.Unlock()
					if inFee {
						continue
					}
				}
			}
			if err := writeClient(line); err != nil {
				break
			}
		}
		stopAll()
	}()

	// Goroutine 2: Miner -> Route by prefixed job_id (Primary vs Fee pool)
	go func() {
		defer wg.Done()
		hrState := m.newHotReplaceSession(runner, sess)
		sc := bufio.NewScanner(clientConn)
		sc.Buffer(make([]byte, 4*1024), 512*1024)
		for {
			if idleTimeout > 0 {
				_ = clientConn.SetReadDeadline(time.Now().Add(idleTimeout))
			}
			if !sc.Scan() {
				break
			}
			line := append([]byte(nil), sc.Bytes()...)
			var msg stratumMsg
			if err := json.Unmarshal(line, &msg); err == nil {
				method := strings.ToLower(msg.Method)
				if method == "mining.configure" && len(msg.Params) > 0 {
					stateMu.Lock()
					origConfigureParams = append(json.RawMessage(nil), msg.Params...)
					stateMu.Unlock()
				}
				if method == "mining.subscribe" {
					var subArr []any
					var agent string
					if json.Unmarshal(msg.Params, &subArr) == nil && len(subArr) > 0 {
						agent, _ = subArr[0].(string)
					}
					idStr := idToString(msg.ID)
					stateMu.Lock()
					if idStr != "" {
						primarySubID = idStr
					}
					if agent != "" {
						origSubscribeAgent = agent
					}
					stateMu.Unlock()
				}
				if method == "mining.extranonce.subscribe" {
					stateMu.Lock()
					minerSupportsExtranonce = true
					stateMu.Unlock()
				}
				if method == "mining.authorize" || method == "eth_submitlogin" || method == "login" {
					login := canonicalStratumLoginFromParams(msg.Params)
					stateMu.Lock()
					if login != "" {
						origLogin = login
					}
					if isPearlStratumCurrency(runner.rule.Currency) {
						pearlAuthTemplate = append(pearlAuthTemplate[:0], msg.Params...)
					}
					stateMu.Unlock()
					schedOnce.Do(func() {
						bgWG.Add(1)
						go startScheduler()
					})
					stateMu.Lock()
					primaryAuthID = idToString(msg.ID)
					stateMu.Unlock()
				}
				if method == "mining.submit" {
					jobID := extractSubmitJobID(msg.Params)
					stateMu.Lock()
					ref, isFee := feeJobMap[jobID]
					stateMu.Unlock()

					scope := "primary"
					if isFee {
						scope = "fee:" + ref.fc.target.ID
					}
					key := shareKey(scope, msg.Params)
					cached, hasVerdict, first := shareReplies.begin(key)
					if !first {
						// Firmware retry of a share we already forwarded: answer it
						// with the real verdict instead of letting the pool reject a
						// duplicate and count it against the worker.
						if hasVerdict {
							if out := rewriteReplyID(cached, rawID(msg.ID)); out != nil {
								_ = writeClient(out)
							}
						} else if idStr := idToString(msg.ID); idStr != "" {
							if !shareReplies.addWaiter(key, rawID(msg.ID)) {
								if out := duplicateReply(rawID(msg.ID)); out != nil {
									_ = writeClient(out)
								}
							}
						}
						continue
					}
					idStr := idToString(msg.ID)
					if isFee {
						trackShare(idStr, key, scope)
						if ref.fc.closed.Load() {
							// Do NOT forward a fee-job share to the primary pool: the
							// job id is unknown there and would be counted as a reject.
							m.logger.Warn("fee", "丢弃已断开的过期分账份额: rule=%s pool=%s job=%s",
								runner.rule.Name, ref.fc.target.PoolAddr, jobID)
							dropShare(idStr, key, scope)
							continue
						}
						rewritten, ok := rewriteFeeSubmit(line, ref.fc.target, ref.fc.login, ref.origID)
						if !ok {
							m.logger.Warn("fee", "分账份额重写失败，已丢弃: rule=%s job=%s", runner.rule.Name, jobID)
							dropShare(idStr, key, scope)
							continue
						}
						if err := ref.fc.sendLine(rewritten); err != nil {
							// Same rule: never fall through to the primary pool for a
							// fee job, otherwise the primary would reject an unknown id.
							m.logger.Warn("fee", "分账份额转发失败，已丢弃: rule=%s pool=%s job=%s err=%v",
								runner.rule.Name, ref.fc.target.PoolAddr, jobID, err)
							dropShare(idStr, key, scope)
						} else if !ref.fc.target.IsDevFee {
							sess.feeSharesSub.Add(1)
							runner.customFeeShares.Add(1)
						}
						continue
					}
					trackShare(idStr, key, scope)
					if !primaryAuthorized.Load() {
						// Submitting before the pool confirmed the login is answered
						// with "unauthorized-user" and counted as a reject.
						preAuthMu.Lock()
						if len(preAuthBuf) < 64 {
							preAuthBuf = append(preAuthBuf, append([]byte(nil), line...))
						}
						preAuthMu.Unlock()
						continue
					}
				}
			}
			outLine, _ := applyHotReplaceLineWithState(line, runner.rule, hrState)
			if obs != nil {
				obs.ObserveUpstream(append(append([]byte(nil), outLine...), '\n'))
			}
			if err := writePrimary(outLine); err != nil {
				break
			}
		}
		stopAll()
	}()

	wg.Wait()
}

// notifyJobIDFromLine returns the job id carried by a mining.notify line, or "".
func notifyJobIDFromLine(line []byte) string {
	var msg stratumMsg
	if err := json.Unmarshal(line, &msg); err != nil {
		return ""
	}
	return extractNotifyJobID(msg.Params)
}

// restoreNotifyLine builds the primary mining.notify handed back to the miner when
// a fee window ends.
//
// When the pool pushed a new job while the fee window ran, the job is new to the
// miner and is sent with clean_jobs=true (normal work restart). When the cached
// job is the very job the miner already mined, forcing clean_jobs would make ASIC
// firmware restart it from the same nonce base and re-submit shares the pool
// already has; F2Pool rejects those as "duplicate". In that case the job is
// returned verbatim so the miner keeps rolling its nonce space.
func restoreNotifyLine(job []byte, lastSentID string) (line []byte, newLastID string) {
	jid := notifyJobIDFromLine(job)
	if jid != "" && jid == lastSentID {
		return job, lastSentID
	}
	return forceCleanJobsNotify(job), jid
}

func extractNotifyJobID(rawParams json.RawMessage) string {
	var arr []any
	if err := json.Unmarshal(rawParams, &arr); err == nil && len(arr) > 0 {
		if s, ok := arr[0].(string); ok {
			return s
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(rawParams, &obj); err == nil {
		if s, ok := obj["job_id"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func prefixNotifyJobID(line []byte, prefix string) ([]byte, string) {
	var obj map[string]any
	if err := json.Unmarshal(line, &obj); err != nil {
		return line, ""
	}
	if params, ok := obj["params"].([]any); ok && len(params) > 0 {
		origID, ok := params[0].(string)
		if !ok || origID == "" {
			return line, ""
		}
		prefixedID := prefix + origID
		params[0] = prefixedID
		obj["params"] = params
		out, err := json.Marshal(obj)
		if err != nil {
			return line, origID
		}
		return out, prefixedID
	}
	if pmap, ok := obj["params"].(map[string]any); ok {
		origID, ok := pmap["job_id"].(string)
		if !ok || origID == "" {
			return line, ""
		}
		prefixedID := prefix + origID
		pmap["job_id"] = prefixedID
		obj["params"] = pmap
		out, err := json.Marshal(obj)
		if err != nil {
			return line, origID
		}
		return out, prefixedID
	}
	return line, ""
}

func extractSubmitJobID(rawParams json.RawMessage) string {
	var arr []any
	if err := json.Unmarshal(rawParams, &arr); err == nil && len(arr) >= 2 {
		if s, ok := arr[1].(string); ok {
			return s
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(rawParams, &obj); err == nil {
		if s, ok := obj["job_id"].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func extractSubscribeExtranonce(rawResult json.RawMessage) (string, int) {
	var arr []any
	if err := json.Unmarshal(rawResult, &arr); err == nil && len(arr) >= 3 {
		en1, _ := arr[1].(string)
		en2f, _ := arr[2].(float64)
		return en1, int(en2f)
	}
	return "", 0
}

func extractSetExtranonceParams(rawParams json.RawMessage) (string, int) {
	var arr []any
	if err := json.Unmarshal(rawParams, &arr); err == nil && len(arr) >= 2 {
		en1, _ := arr[0].(string)
		en2f, _ := arr[1].(float64)
		return en1, int(en2f)
	}
	return "", 0
}

func forceCleanJobsNotify(line []byte) []byte {
	var obj map[string]any
	if err := json.Unmarshal(line, &obj); err != nil {
		return line
	}
	params, ok := obj["params"].([]any)
	if !ok || len(params) < 2 {
		return line
	}
	if _, isBool := params[len(params)-1].(bool); isBool {
		params[len(params)-1] = true
		obj["params"] = params
		if out, err := json.Marshal(obj); err == nil {
			return out
		}
	}
	return line
}

// suggestFeeDifficulty computes a balanced power-of-2 Stratum difficulty hint for short BTC/BCH fee windows
// based on the miner's warmed-up primary difficulty, preventing 8192-diff share floods and mid-window VarDiff rejections.
func suggestFeeDifficulty(primaryDiff float64) int {
	if primaryDiff < 65536 {
		return 0
	}
	target := primaryDiff / 16.0
	if target < 16384 {
		target = 16384
	}
	if target > 262144 {
		target = 262144
	}
	pow2 := 16384
	for pow2*2 <= int(target) {
		pow2 *= 2
	}
	return pow2
}
