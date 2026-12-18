package proxy

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"strings"
	"sync"
	"time"
)

type shareSample struct {
	at   time.Time
	diff float64
}

// StratumObserver passively inspects newline-delimited Stratum JSON-RPC traffic
// without altering any bytes on the wire. It extracts worker identity, tracks share
// submissions, estimates real-time hashrate from difficulty, measures upstream RTT,
// and detects stalled upstream share responses.
type StratumObserver struct {
	mu              sync.Mutex
	upBuf           []byte
	downBuf         []byte
	startedAt       time.Time
	workerName      string
	currentDiff     float64
	acceptedDiffSum float64
	sharesSubmitted uint64
	sharesAccepted  uint64
	sharesRejected  uint64
	rejectReasons   map[string]uint64 // fixed buckets, see classifyReject
	pendingSubmits  map[string]time.Time
	oldestPending   time.Time
	shareWindow     []shareSample
	avgLatencyMs    float64
}

type stratumObserver = StratumObserver

// NewStratumObserver creates a new passive Stratum stream observer.
func NewStratumObserver() *StratumObserver {
	return newStratumObserver()
}

func newStratumObserver() *stratumObserver {
	return &stratumObserver{
		startedAt:      time.Now(),
		rejectReasons:  make(map[string]uint64, len(rejectReasonBuckets)),
		pendingSubmits: make(map[string]time.Time, 16),
		shareWindow:    make([]shareSample, 0, 64),
	}
}

// rejectReasonBuckets is the closed set of reject reasons surfaced on the dashboard.
// Keeping the set closed bounds memory even if a pool invents new error strings.
var rejectReasonBuckets = []string{
	"duplicate",
	"stale-work",
	"h-not-zero",
	"unauthorized",
	"low-diff",
	"job-not-found",
	"other",
	"unknown",
}

// classifyReject maps a pool error payload to one of rejectReasonBuckets.
// Pools use several shapes: [code,"msg",null,null], "duplicate", {"message":"..."}.
func classifyReject(errField json.RawMessage) string {
	msg := rejectMessage(errField)
	low := strings.ToLower(msg)
	switch {
	case low == "":
		return "unknown"
	case strings.Contains(low, "duplicate"):
		return "duplicate"
	case strings.Contains(low, "stale"):
		return "stale-work"
	case strings.Contains(low, "h-not-zero") || strings.Contains(low, "h not zero") || strings.Contains(low, "hnotzero"):
		return "h-not-zero"
	case strings.Contains(low, "unauthorized") || strings.Contains(low, "not authorized"):
		return "unauthorized"
	case strings.Contains(low, "low diff") || strings.Contains(low, "low-diff") || strings.Contains(low, "difficulty too low"):
		return "low-diff"
	case strings.Contains(low, "job not found") || strings.Contains(low, "job-not-found") || strings.Contains(low, "job notfound"):
		return "job-not-found"
	default:
		return "other"
	}
}

// rejectMessage extracts a human-readable message from a Stratum error payload.
func rejectMessage(errField json.RawMessage) string {
	raw := strings.TrimSpace(string(errField))
	if raw == "" || raw == "null" || raw == "true" || raw == "false" {
		return ""
	}
	var arr []any
	if err := json.Unmarshal(errField, &arr); err == nil {
		for _, v := range arr {
			if str, ok := v.(string); ok && strings.TrimSpace(str) != "" {
				return strings.TrimSpace(str)
			}
		}
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(errField, &obj); err == nil {
		for _, k := range []string{"message", "msg", "error", "reason"} {
			if str, ok := obj[k].(string); ok && strings.TrimSpace(str) != "" {
				return strings.TrimSpace(str)
			}
		}
		return ""
	}
	var str string
	if err := json.Unmarshal(errField, &str); err == nil {
		return strings.TrimSpace(str)
	}
	return raw
}

func (s *stratumObserver) recordRejectLocked(errField json.RawMessage) {
	if s.rejectReasons == nil {
		s.rejectReasons = make(map[string]uint64, len(rejectReasonBuckets))
	}
	s.rejectReasons[classifyReject(errField)]++
}

type stratumMsg struct {
	ID     any             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func (s *stratumObserver) ObserveUpstream(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.upBuf)+len(chunk) > 65536 {
		s.upBuf = s.upBuf[:0]
		return
	}
	s.upBuf = append(s.upBuf, chunk...)
	for {
		idx := bytes.IndexByte(s.upBuf, '\n')
		if idx < 0 {
			break
		}
		line := bytes.TrimSpace(s.upBuf[:idx])
		s.upBuf = s.upBuf[idx+1:]
		if len(line) < 2 || line[0] != '{' {
			continue
		}
		var msg stratumMsg
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		method := strings.ToLower(msg.Method)
		switch method {
		case "mining.authorize", "eth_submitlogin", "login":
			s.extractWorker(msg.Params)
		case "mining.submit", "eth_submitwork", "submit":
			s.sharesSubmitted++
			if s.workerName == "" {
				s.extractWorker(msg.Params)
			}
			idKey := idToString(msg.ID)
			if idKey != "" && len(s.pendingSubmits) < 256 {
				now := time.Now()
				s.pendingSubmits[idKey] = now
				if s.oldestPending.IsZero() {
					s.oldestPending = now
				}
			}
		}
	}
}

func (s *stratumObserver) ObserveDownstream(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.downBuf)+len(chunk) > 65536 {
		s.downBuf = s.downBuf[:0]
		return
	}
	s.downBuf = append(s.downBuf, chunk...)
	for {
		idx := bytes.IndexByte(s.downBuf, '\n')
		if idx < 0 {
			break
		}
		line := bytes.TrimSpace(s.downBuf[:idx])
		s.downBuf = s.downBuf[idx+1:]
		if len(line) < 2 || line[0] != '{' {
			continue
		}
		var msg stratumMsg
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		method := strings.ToLower(msg.Method)
		if method == "mining.set_difficulty" || method == "mining.set_target" {
			if d := parseDifficultyFromMsg(method, msg.Params); d > 0 {
				s.currentDiff = d
			}
			continue
		}
		if method == "mining.notify" {
			// Support PearlHash (PRL) and object-style Stratum notify with embedded hex "target".
			if d := parseDifficultyFromMsg(method, msg.Params); d > 0 {
				s.currentDiff = d
			}
			continue
		}
		if msg.Method != "" {
			continue
		}
		idKey := idToString(msg.ID)
		if idKey == "" {
			continue
		}
		if sentAt, ok := s.pendingSubmits[idKey]; ok {
			delete(s.pendingSubmits, idKey)
			rttMs := float64(time.Since(sentAt).Milliseconds())
			if rttMs < 1 {
				rttMs = 1
			}
			if s.avgLatencyMs == 0 {
				s.avgLatencyMs = rttMs
			} else {
				s.avgLatencyMs = s.avgLatencyMs*0.75 + rttMs*0.25
			}
			if isAcceptedResult(msg.Result, msg.Error) {
				s.sharesAccepted++
				diff := s.currentDiff
				if diff <= 0 {
					diff = 1
				}
				s.acceptedDiffSum += diff
				now := time.Now()
				s.shareWindow = append(s.shareWindow, shareSample{at: now, diff: diff})
				s.pruneWindowLocked(now)
			} else {
				s.sharesRejected++
				s.recordRejectLocked(msg.Error)
			}
			s.recomputeOldest()
		}
	}
}

func (s *stratumObserver) pruneWindowLocked(now time.Time) {
	cutoff := now.Add(-10 * time.Minute)
	cutIdx := 0
	for cutIdx < len(s.shareWindow) && s.shareWindow[cutIdx].at.Before(cutoff) {
		cutIdx++
	}
	if cutIdx > 0 {
		s.shareWindow = append(s.shareWindow[:0], s.shareWindow[cutIdx:]...)
	}
}

func (s *stratumObserver) extractWorker(rawParams json.RawMessage) {
	if len(rawParams) == 0 {
		return
	}
	var arr []any
	if err := json.Unmarshal(rawParams, &arr); err == nil && len(arr) > 0 {
		if str, ok := arr[0].(string); ok && strings.TrimSpace(str) != "" {
			s.workerName = strings.TrimSpace(str)
			return
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(rawParams, &obj); err == nil {
		for _, k := range []string{"login", "worker", "user", "agent"} {
			if str, ok := obj[k].(string); ok && strings.TrimSpace(str) != "" {
				s.workerName = strings.TrimSpace(str)
				return
			}
		}
	}
}

func (s *stratumObserver) recomputeOldest() {
	var oldest time.Time
	for _, t := range s.pendingSubmits {
		if oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
	}
	s.oldestPending = oldest
}

// CheckStall returns (isStalled, unansweredCount, oldestDuration).
func (s *stratumObserver) CheckStall(threshold time.Duration) (bool, int, time.Duration) {
	if threshold <= 0 {
		return false, 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.oldestPending.IsZero() || len(s.pendingSubmits) == 0 {
		return false, 0, 0
	}
	age := time.Since(s.oldestPending)
	return age >= threshold, len(s.pendingSubmits), age
}

// EstimateHashrateHS returns estimated real-time hashrate in H/s over the sliding 10-minute window.
func (s *stratumObserver) EstimateHashrateHS(currency string) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.pruneWindowLocked(now)
	if len(s.shareWindow) == 0 {
		return 0
	}
	sumDiff := 0.0
	for _, sm := range s.shareWindow {
		sumDiff += sm.diff
	}
	span := now.Sub(s.startedAt).Seconds()
	if span > 600 {
		span = 600
	}
	if span < 30 {
		span = 30
	}
	// Stratum difficulty-to-hash multiplier: Scrypt uses 2^16, SHA256/generic Stratum uses 2^32.
	mult := hashMultiplier(currency)
	return (sumDiff * mult) / span
}

func hashMultiplier(currency string) float64 {
	if strings.EqualFold(currency, "LTC") {
		return math.Exp2(16)
	}
	return math.Exp2(32)
}

func parseDifficultyFromMsg(method string, rawParams json.RawMessage) float64 {
	if len(rawParams) == 0 {
		return 0
	}
	switch method {
	case "mining.set_difficulty":
		var arr []any
		if json.Unmarshal(rawParams, &arr) == nil && len(arr) > 0 {
			if d, ok := arr[0].(float64); ok && d > 0 {
				return d
			}
		}
	case "mining.set_target":
		var arr []any
		if json.Unmarshal(rawParams, &arr) == nil && len(arr) > 0 {
			if hexTarget, ok := arr[0].(string); ok {
				if d := targetHexToDiff(hexTarget); d > 0 {
					return d
				}
			}
		}
	case "mining.notify":
		var obj map[string]any
		if json.Unmarshal(rawParams, &obj) == nil {
			if hexTarget, ok := obj["target"].(string); ok {
				if d := targetHexToDiff(hexTarget); d > 0 {
					return d
				}
			}
		}
	}
	return 0
}

func (s *stratumObserver) CurrentDiff() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.currentDiff > 0 {
		return s.currentDiff
	}
	return 1
}

func (s *stratumObserver) AcceptedDiffSum() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acceptedDiffSum
}

// RecordFeeShareWork adds accepted fee-window share difficulty to the sliding hashrate window
// without incrementing primary-pool share counters, keeping real-time miner hashrate smooth.
func (s *stratumObserver) RecordFeeShareWork(diff float64) {
	if diff <= 0 {
		diff = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.shareWindow = append(s.shareWindow, shareSample{at: now, diff: diff})
	s.pruneWindowLocked(now)
}

func (s *stratumObserver) AvgLatencyMs() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.avgLatencyMs
}

func (s *stratumObserver) Snapshot() (worker string, submitted, accepted, rejected uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workerName, s.sharesSubmitted, s.sharesAccepted, s.sharesRejected
}

// RejectReasons returns a copy of the per-bucket reject counters.
func (s *stratumObserver) RejectReasons() map[string]uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rejectReasons) == 0 {
		return nil
	}
	out := make(map[string]uint64, len(s.rejectReasons))
	for k, v := range s.rejectReasons {
		out[k] = v
	}
	return out
}

func idToString(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	str := string(b)
	if str == "null" {
		return ""
	}
	return str
}

func isAcceptedResult(res, errRaw json.RawMessage) bool {
	if len(errRaw) > 0 && string(errRaw) != "null" && string(errRaw) != "false" {
		return false
	}
	if len(res) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(string(res))
	if trimmed == "true" {
		return true
	}
	if strings.Contains(strings.ToLower(trimmed), `"ok"`) || strings.Contains(strings.ToLower(trimmed), `"accepted"`) {
		return true
	}
	return false
}

// targetHexToDiff converts a 256-bit big-endian hex target (used by PearlHash / Equihash / mining.set_target)
// into a standard Stratum difficulty unit where expected hashes per share = diff * 2^32 (= 2^256 / target).
func targetHexToDiff(hexStr string) float64 {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(hexStr, "0x"), "0X"))
	if len(s) == 0 || len(s) > 64 {
		return 0
	}
	t := new(big.Int)
	if _, ok := t.SetString(s, 16); !ok || t.Sign() <= 0 {
		return 0
	}
	// diff = 2^224 / target  =>  diff * 2^32 = 2^256 / target
	num := new(big.Float).SetPrec(256).SetInt(new(big.Int).Lsh(big.NewInt(1), 224))
	den := new(big.Float).SetPrec(256).SetInt(t)
	q := new(big.Float).Quo(num, den)
	f, _ := q.Float64()
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0
	}
	return f
}
