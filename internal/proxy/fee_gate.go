package proxy

import (
	"context"
	"math"
	"sync"
	"time"
)

// feeWindowGate serializes fee-window starts per target across all sessions of
// one forwarding rule. The per-session scheduler alone cannot keep windows of
// concurrent miners apart reliably: sessions that connect one after another all
// observe themselves as the newest rank and receive the same phase, so their
// windows fire together and leave a long gap with no share at the pool. The
// gate enforces a minimum spacing between consecutive window starts, which both
// spreads existing sessions permanently and resolves collisions after reconnects.
type feeWindowGate struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// wait blocks until the target's previous window start is at least spacing ago,
// then records the new start time. It returns false if ctx ends while waiting.
func (g *feeWindowGate) wait(ctx context.Context, targetID string, spacing time.Duration) bool {
	if spacing <= 0 {
		return true
	}
	for {
		select {
		case <-ctx.Done():
			return false
		default:
		}
		g.mu.Lock()
		if g.last == nil {
			g.last = make(map[string]time.Time, 4)
		}
		now := time.Now()
		last, ok := g.last[targetID]
		if !ok || now.Sub(last) >= spacing {
			g.last[targetID] = now
			g.mu.Unlock()
			return true
		}
		waitFor := spacing - now.Sub(last)
		g.mu.Unlock()
		timer := time.NewTimer(waitFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

// feeTargetMinWindow derives the effective minimum window for one target so
// that tiny percentages (for example the 0.2% built-in DevFee at a 300s cycle,
// which only earns 0.6s per cycle) are still served often enough to stay below
// the pool's online threshold. It never rounds the percentage up: the window
// still only consumes credit that was actually accrued. When several sessions
// share the rule, the number of cycles a target waits is capped so that the
// combined window spacing (burst period / active sessions) stays within
// feeMaxWindowGap. minSlice is the hard lower bound for switch usefulness.
func feeTargetMinWindow(effPeriod time.Duration, percent float64, active int, minWindow, minSlice time.Duration) time.Duration {
	if effPeriod <= 0 || percent <= 0 || minWindow <= 0 {
		return minWindow
	}
	nominal := time.Duration(float64(effPeriod) * (percent / 100.0))
	if nominal <= 0 {
		return minWindow
	}
	cycles := int64(math.Ceil(float64(minWindow) / float64(nominal)))
	if cycles < 1 {
		cycles = 1
	}
	if active < 1 {
		active = 1
	}
	maxCycles := int64(active) * int64(feeMaxWindowGap) / int64(effPeriod)
	if maxCycles < 1 {
		maxCycles = 1
	}
	if cycles > maxCycles {
		cycles = maxCycles
	}
	win := time.Duration(cycles) * nominal
	if minSlice > 0 && win < minSlice {
		// Sub-second windows are too short to be useful; accept a longer gap
		// instead of emitting a window that mostly vanishes into job-switch
		// latency, but never round the ratio up: the next window simply waits
		// for the remaining credit.
		need := int64(math.Ceil(float64(minSlice) / float64(nominal)))
		if need < 1 {
			need = 1
		}
		win = time.Duration(need) * nominal
	}
	return win
}

// feeWindowSpacing returns the minimum spacing between two fee-window starts of
// the same target across active sessions of one rule. The target's burst
// period is its effective minimum window divided by the configured percentage
// (equivalent to the number of base cycles needed to accrue that window).
func feeWindowSpacing(effPeriod time.Duration, target FeeTarget, minWindow time.Duration, active int) time.Duration {
	if effPeriod <= 0 || target.Percent <= 0 {
		return 0
	}
	if active < 1 {
		active = 1
	}
	nominal := time.Duration(float64(effPeriod) * (target.Percent / 100.0))
	if nominal <= 0 {
		return 0
	}
	cycles := int64(1)
	if minWindow > nominal {
		cycles = int64(math.Ceil(float64(minWindow) / float64(nominal)))
	}
	if cycles < 1 {
		cycles = 1
	}
	spacing := time.Duration(cycles) * effPeriod / time.Duration(active)
	if spacing < time.Second {
		spacing = time.Second
	}
	return spacing
}
