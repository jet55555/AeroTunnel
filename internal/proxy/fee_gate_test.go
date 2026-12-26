package proxy

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"
)

// TestFeeTargetMinWindowKeepsTinyDevFeeInsideOnlineGap covers the PRL 0.2%
// DevFee case: at a 300s cycle the target only accrues 0.6s per cycle, so the
// old 2s floor made one session wait 4 cycles (20 minutes) between windows and
// all concurrently connected sessions fired in the same few seconds. The
// adaptive threshold keeps the combined window spacing within feeMaxWindowGap
// while still consuming only accrued credit (ratio stays exact).
func TestFeeTargetMinWindowKeepsTinyDevFeeInsideOnlineGap(t *testing.T) {
	const period = 300 * time.Second
	const percent = 0.2
	target := FeeTarget{ID: "__dev_fee__", Percent: percent}

	cases := []struct {
		active      int
		wantWindow  time.Duration
		wantSpacing time.Duration
	}{
		{1, 1200 * time.Millisecond, 600 * time.Second},
		{2, 1200 * time.Millisecond, 300 * time.Second},
		{3, 1800 * time.Millisecond, 300 * time.Second},
		{4, 2400 * time.Millisecond, 300 * time.Second},
		{5, 2400 * time.Millisecond, 240 * time.Second},
		{8, 2400 * time.Millisecond, 150 * time.Second},
	}
	for _, tc := range cases {
		win := feeTargetMinWindow(period, percent, tc.active, FeeMinWindow, time.Second)
		if win != tc.wantWindow {
			t.Fatalf("active=%d: min window=%v, want %v", tc.active, win, tc.wantWindow)
		}
		spacing := feeWindowSpacing(period, target, win, tc.active)
		if spacing != tc.wantSpacing {
			t.Fatalf("active=%d: spacing=%v, want %v", tc.active, spacing, tc.wantSpacing)
		}
		if tc.active >= 2 && spacing > feeMaxWindowGap {
			t.Fatalf("active=%d: spacing %v exceeds pool online gap %v", tc.active, spacing, feeMaxWindowGap)
		}
	}
}

// TestTinyDevFeeServesOnlyAccruedCredit verifies the adaptive threshold does
// not round the fee percentage up: over many cycles the served duration equals
// the configured ratio exactly and no window is shorter than 1s.
func TestTinyDevFeeServesOnlyAccruedCredit(t *testing.T) {
	const period = 300 * time.Second
	const cycles = 40
	targets := []FeeTarget{{ID: "__dev_fee__", Percent: 0.2}}
	minWindows := map[string]time.Duration{
		"__dev_fee__": feeTargetMinWindow(period, 0.2, 5, FeeMinWindow, time.Second),
	}
	credit := make(map[string]time.Duration)
	var served time.Duration
	windows := 0
	for i := 0; i < cycles; i++ {
		ws, _ := planFeeWindowsWithMin(period, targets, credit, minWindows, FeeMinWindow)
		for _, w := range ws {
			if w.dur < time.Second {
				t.Fatalf("cycle %d: window %v shorter than 1s", i, w.dur)
			}
			served += w.dur
			windows++
		}
	}
	want := time.Duration(float64(period) * cycles * 0.002)
	if served != want {
		t.Fatalf("served=%v want=%v", served, want)
	}
	// 40 cycles * 0.6s credit = 24s; 2.4s windows -> 10 windows.
	if windows != int(want/(2400*time.Millisecond)) {
		t.Fatalf("windows=%d want=%d", windows, int(want/(2400*time.Millisecond)))
	}
	if credit["__dev_fee__"] >= minWindows["__dev_fee__"] {
		t.Fatalf("leftover credit %v should stay below threshold %v", credit["__dev_fee__"], minWindows["__dev_fee__"])
	}
}

func TestFeeWindowGateSpreadsConcurrentStarts(t *testing.T) {
	var gate feeWindowGate
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const spacing = 40 * time.Millisecond

	var mu sync.Mutex
	var starts []time.Time
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !gate.wait(ctx, "__dev_fee__", spacing) {
				return
			}
			mu.Lock()
			starts = append(starts, time.Now())
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(starts) != 3 {
		t.Fatalf("gate granted %d starts, want 3", len(starts))
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i].Before(starts[j]) })
	for i := 1; i < len(starts); i++ {
		if gap := starts[i].Sub(starts[i-1]); gap < spacing-5*time.Millisecond {
			t.Fatalf("window start gap %v < spacing %v", gap, spacing)
		}
	}
}

func TestFeeWindowGateRespectsContextCancel(t *testing.T) {
	var gate feeWindowGate
	ctx, cancel := context.WithCancel(context.Background())
	if !gate.wait(ctx, "t", time.Minute) {
		t.Fatal("first gate wait must pass immediately")
	}
	done := make(chan bool, 1)
	go func() {
		done <- gate.wait(ctx, "t", time.Minute)
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("wait must fail after context cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("gate wait did not return after context cancellation")
	}
}
