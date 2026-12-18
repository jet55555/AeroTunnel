package proxy

import (
	"math"
	"testing"
	"time"
)

func TestHashrateTrackerWindowsAndDownsample(t *testing.T) {
	tr := newHashrateTracker()
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	// Before any samples, Averages should fall back cleanly
	a15, a24 := tr.Averages(base, 1234.5)
	if a15 != 1234.5 || a24 != 1234.5 {
		t.Fatalf("expected fallback 1234.5, got a15=%v a24=%v", a15, a24)
	}

	// Simulate 2 hours of 1-minute samples:
	// First 105 minutes at 100 H/s, last 15 minutes at 200 H/s.
	for m := 0; m < 120; m++ {
		val := 100.0
		if m >= 105 {
			val = 200.0
		}
		tr.Record(base.Add(time.Duration(m)*time.Minute), val)
	}
	now := base.Add(119 * time.Minute)
	a15, a24 = tr.Averages(now, 0)
	if math.Abs(a15-200.0) > 0.01 {
		t.Fatalf("expected 15m avg ~200, got %.4f", a15)
	}
	// Expected 24h avg = (105*100 + 15*200) / 120 = 13500 / 120 = 112.5
	if math.Abs(a24-112.5) > 0.01 {
		t.Fatalf("expected 24h avg ~112.5, got %.4f", a24)
	}

	rt, s15, s24 := tr.Series(now)
	if len(rt) != 60 {
		t.Fatalf("expected 60 rt samples, got %d", len(rt))
	}
	if len(s15) != 15 {
		t.Fatalf("expected 15 points in 15m series (1/min), got %d", len(s15))
	}
	if len(s24) == 0 || len(s24) > 96 {
		t.Fatalf("expected downsampled 24h series in (0, 96], got %d", len(s24))
	}
}
