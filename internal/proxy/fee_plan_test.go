package proxy

import (
	"testing"
	"time"
)

// TestPlanFeeWindowsExactLongRun verifies that sub-FeeMinWindow percentages are
// not rounded up: 0.2% + 0.5% at a 900s cycle must average exactly 0.2% + 0.5%
// over many simulated cycles (the old clamp-up logic produced 0.222% + 0.5%).
func TestPlanFeeWindowsExactLongRun(t *testing.T) {
	const period = 900 * time.Second
	const cycles = 1000

	targets := []FeeTarget{
		{ID: "__dev_fee__", Percent: 0.2, Wallet: "jet55555"},
		{ID: "fw-custom", Percent: 0.5, Wallet: "custom"},
	}
	credit := make(map[string]time.Duration, len(targets))
	served := make(map[string]time.Duration, len(targets))

	for i := 0; i < cycles; i++ {
		windows, total := planFeeWindows(period, targets, credit, 2*time.Second)
		var sum time.Duration
		for _, w := range windows {
			if w.dur < time.Second {
				t.Fatalf("cycle %d: fee window %s is shorter than 1s: %v", i, w.target.ID, w.dur)
			}
			sum += w.dur
			served[w.target.ID] += w.dur
		}
		if sum != total {
			t.Fatalf("cycle %d: window sum %v != reported total %v", i, sum, total)
		}
		if total > time.Duration(float64(period)*0.90) {
			t.Fatalf("cycle %d: fee duration %v exceeds 90%% of period", i, total)
		}
	}

	for _, tg := range targets {
		want := time.Duration(float64(period) * float64(cycles) * tg.Percent / 100.0)
		got := served[tg.ID]
		diff := got - want
		if diff < 0 {
			diff = -diff
		}
		// Leftover credit is bounded by FeeMinWindow, so allow one 2s window.
		if diff > 2*time.Second {
			t.Fatalf("target %s (%.3f%%): served %v over %d cycles, want %v (diff %v)",
				tg.ID, tg.Percent, got, cycles, want, diff)
		}
	}
}

// TestFeeScheduleParamsSpreadsSessions verifies that concurrent fee schedulers
// are spread so the gap between two windows across sessions never exceeds the
// pool's online threshold, while a session keeps its configured cycle when
// enough sessions exist to cover the gap.
func TestFeeScheduleParamsSpreadsSessions(t *testing.T) {
	cases := []struct {
		name      string
		cfg       time.Duration
		n, rank   int
		wantEff   time.Duration
		wantSpace time.Duration
		wantPhase time.Duration
	}{
		{"single-900", 900 * time.Second, 1, 0, 300 * time.Second, 300 * time.Second, 300 * time.Second},
		{"two-900-rank0", 900 * time.Second, 2, 0, 600 * time.Second, 300 * time.Second, 300 * time.Second},
		{"two-900-rank1", 900 * time.Second, 2, 1, 600 * time.Second, 300 * time.Second, 600 * time.Second},
		{"three-900-rank0", 900 * time.Second, 3, 0, 900 * time.Second, 300 * time.Second, 300 * time.Second},
		{"three-900-rank1", 900 * time.Second, 3, 1, 900 * time.Second, 300 * time.Second, 600 * time.Second},
		{"three-900-rank2", 900 * time.Second, 3, 2, 900 * time.Second, 300 * time.Second, 900 * time.Second},
		{"four-900-rank3", 900 * time.Second, 4, 3, 900 * time.Second, 225 * time.Second, 900 * time.Second},
		{"three-300-rank1", 300 * time.Second, 3, 1, 300 * time.Second, 100 * time.Second, 200 * time.Second},
		{"three-7200-rank2", 7200 * time.Second, 3, 2, 900 * time.Second, 300 * time.Second, 900 * time.Second},
	}
	for _, tc := range cases {
		eff, spacing, phase := feeScheduleParams(tc.cfg, tc.n, tc.rank)
		if eff != tc.wantEff || spacing != tc.wantSpace || phase != tc.wantPhase {
			t.Fatalf("%s: got eff=%v spacing=%v phase=%v, want eff=%v spacing=%v phase=%v",
				tc.name, eff, spacing, phase, tc.wantEff, tc.wantSpace, tc.wantPhase)
		}
		if spacing > feeMaxWindowGap {
			t.Fatalf("%s: window spacing %v exceeds pool online gap %v", tc.name, spacing, feeMaxWindowGap)
		}
		if phase <= 0 || phase > eff {
			t.Fatalf("%s: phase %v outside (0, %v]", tc.name, phase, eff)
		}
	}
}

func TestFeeSchedulerRegistryRank(t *testing.T) {
	var r feeSchedulerRegistry
	a, b, c := r.acquire(), r.acquire(), r.acquire()
	if a != 0 || b != 1 || c != 2 {
		t.Fatalf("expected dense slots 0,1,2, got %d,%d,%d", a, b, c)
	}
	if n, rank := r.stats(c); n != 3 || rank != 2 {
		t.Fatalf("stats(c): got n=%d rank=%d, want 3,2", n, rank)
	}
	r.release(b)
	if n, rank := r.stats(c); n != 2 || rank != 1 {
		t.Fatalf("after release(b), stats(c): got n=%d rank=%d, want 2,1", n, rank)
	}
	d := r.acquire()
	if d != 1 {
		t.Fatalf("expected freed hole slot 1 to be reused, got %d", d)
	}
	if n, rank := r.stats(d); n != 3 || rank != 1 {
		t.Fatalf("stats(d): got n=%d rank=%d, want 3,1", n, rank)
	}
	r.release(a)
	r.release(c)
	r.release(d)
	if n, rank := r.stats(0); n != 1 || rank != 0 {
		t.Fatalf("empty registry: got n=%d rank=%d, want 1,0", n, rank)
	}
}

// TestFeeScheduleFirstPhaseKeepsRatio proves that using a shorter first cycle
// (the session's phase) only serves the credit accrued during that phase and
// therefore cannot inflate the long-run fee ratio.
func TestFeeScheduleFirstPhaseKeepsRatio(t *testing.T) {
	const cfg = 900 * time.Second
	const cycles = 2000
	targets := []FeeTarget{
		{ID: "__dev_fee__", Percent: 0.2},
		{ID: "fw-custom", Percent: 1.0},
	}
	for rank := 0; rank < 3; rank++ {
		eff, _, phase := feeScheduleParams(cfg, 3, rank)
		credit := make(map[string]time.Duration, len(targets))
		served := make(map[string]time.Duration, len(targets))
		period := phase
		elapsed := time.Duration(0)
		for i := 0; i <= cycles; i++ {
			elapsed += period
			windows, _ := planFeeWindows(period, targets, credit, 2*time.Second)
			for _, w := range windows {
				served[w.target.ID] += w.dur
			}
			period = eff
		}
		for _, tg := range targets {
			want := time.Duration(float64(elapsed) * tg.Percent / 100.0)
			diff := served[tg.ID] - want
			if diff < 0 {
				diff = -diff
			}
			if diff > 2*time.Second {
				t.Fatalf("rank %d target %s: served %v over %v, want %v (diff %v)",
					rank, tg.ID, served[tg.ID], elapsed, want, diff)
			}
		}
	}
}

// TestPlanFeeWindowsRefundKeepsRatio makes sure a dropped slice can be recovered
// later: serving nothing for some cycles and then continuing must still converge
// to the configured ratio instead of silently lowering it.
func TestPlanFeeWindowsRefundKeepsRatio(t *testing.T) {
	const period = 900 * time.Second
	const cycles = 500
	targets := []FeeTarget{{ID: "fw", Percent: 1.0}}
	credit := make(map[string]time.Duration)
	var served time.Duration

	for i := 0; i < cycles; i++ {
		windows, _ := planFeeWindows(period, targets, credit, 2*time.Second)
		if len(windows) == 0 {
			continue
		}
		// Simulate a pool outage in the first 10 cycles: refund the slice.
		if i < 10 {
			for _, w := range windows {
				credit[w.target.ID] += w.dur
			}
			continue
		}
		served += windows[0].dur
	}

	want := time.Duration(float64(period) * float64(cycles) * 0.01)
	diff := served - want
	if diff < 0 {
		diff = -diff
	}
	if diff > 2*time.Second {
		t.Fatalf("served %v, want %v (diff %v)", served, want, diff)
	}
}

func TestNoteFeeWindowAtCountsCollisions(t *testing.T) {
	r := &ruleRunner{}
	if noteFeeWindowAt(r, 100) {
		t.Fatal("first window must not be a collision")
	}
	if !noteFeeWindowAt(r, 100) {
		t.Fatal("second window in the same second must collide")
	}
	if r.feeWindowCollisions.Load() != 1 {
		t.Fatalf("collisions=%d want 1", r.feeWindowCollisions.Load())
	}
	if noteFeeWindowAt(r, 101) {
		t.Fatal("next second must not collide")
	}
	if r.feeWindowCollisions.Load() != 1 {
		t.Fatalf("collisions=%d want 1 after non-collision", r.feeWindowCollisions.Load())
	}
}

func TestFeeCreditBankPreservesExactRatioAcrossShortDisconnects(t *testing.T) {
	const effPeriod = 900 * time.Second
	targets := []FeeTarget{
		{ID: "__dev_fee__", Percent: 0.2},
		{ID: "fw-custom", Percent: 1.0},
	}

	var bank feeCreditBank

	// 1. Zero-work probe connections must earn 0 new credit, while returning any borrowed credit.
	bank.ReturnSession(targets, 480*time.Second, false, nil, nil)
	if bank.Balance("fw-custom") != 0 || bank.Balance("__dev_fee__") != 0 {
		t.Fatalf("zero-work session must not deposit earned credit: custom=%v dev=%v",
			bank.Balance("fw-custom"), bank.Balance("__dev_fee__"))
	}

	// 2. Simulate 40 short-lived 5-minute (300s) active miner connections that disconnect
	// before their 900s cycle window fires, interleaved with a steady connection running 200 cycles.
	var totalMinerTime time.Duration
	var totalServed = make(map[string]time.Duration, len(targets))

	steadyCredit := make(map[string]time.Duration, len(targets))
	steadyClaimed := make(map[string]time.Duration, len(targets))
	steadyServed := make(map[string]time.Duration, len(targets))
	var steadyAlive time.Duration

	for c := 0; c < 200; c++ {
		if c < 40 {
			// Short-lived miner hashed for 300s (5 min) and disconnected with 0 served fee windows.
			shortAlive := 300 * time.Second
			totalMinerTime += shortAlive
			bank.ReturnSession(targets, shortAlive, true, nil, nil)
		}
		for _, tg := range targets {
			maxClaim := time.Duration(float64(effPeriod) * (tg.Percent / 100.0))
			if got := bank.Take(tg.ID, maxClaim); got > 0 {
				steadyCredit[tg.ID] += got
				steadyClaimed[tg.ID] += got
			}
		}
		steadyAlive += effPeriod
		totalMinerTime += effPeriod
		windows, _ := planFeeWindows(effPeriod, targets, steadyCredit, 2*time.Second)
		for _, w := range windows {
			// A single catch-up window must never exceed 2x nominal (9s + 9s = 18s for 1% @ 900s)
			// when claiming at most 1x nominal per cycle.
			nominal := time.Duration(float64(effPeriod) * (w.target.Percent / 100.0))
			if nominal >= 2*time.Second && w.dur > 2*nominal+time.Second {
				t.Fatalf("cycle %d: oversized catch-up window %v > 2*nominal (%v)", c, w.dur, nominal)
			}
			steadyServed[w.target.ID] += w.dur
			totalServed[w.target.ID] += w.dur
		}
	}
	bank.ReturnSession(targets, steadyAlive, true, steadyClaimed, steadyServed)

	for _, tg := range targets {
		want := time.Duration(float64(totalMinerTime) * (tg.Percent / 100.0))
		accounted := totalServed[tg.ID] + bank.Balance(tg.ID)
		diff := accounted - want
		if diff < 0 {
			diff = -diff
		}
		if diff > time.Second {
			t.Fatalf("target %s: served=%v + banked=%v = %v, want %v (diff %v)",
				tg.ID, totalServed[tg.ID], bank.Balance(tg.ID), accounted, want, diff)
		}
		if bank.Balance(tg.ID) > 2*time.Second {
			t.Fatalf("target %s: leftover bank balance %v should have been drained below FeeMinWindow",
				tg.ID, bank.Balance(tg.ID))
		}
	}
}
