package proxy

import (
	"math"
	"sync"
	"time"
)

// HashratePoint is a single timestamped hashrate sample for charting.
type HashratePoint struct {
	Time       string  `json:"time"`
	TS         int64   `json:"ts"` // Unix milliseconds; the Web UI renders it in the viewer's timezone
	HashrateHS float64 `json:"hashrate_hs"`
}

type hashBucket struct {
	key   int64
	label string
	ts    int64
	sum   float64
	count int
}

// hashrateTracker maintains bounded rolling windows for realtime (60s),
// 15-minute (10s buckets), and 24-hour (1m buckets) hashrate averages and chart series.
type hashrateTracker struct {
	mu     sync.RWMutex
	latest float64
	rt     []HashratePoint // 1s samples, up to 60s
	m15    []hashBucket    // 10s buckets, up to 90 (15m)
	h24    []hashBucket    // 60s buckets, up to 1440 (24h)
}

func newHashrateTracker() *hashrateTracker {
	return &hashrateTracker{
		rt:  make([]HashratePoint, 0, 60),
		m15: make([]hashBucket, 0, 90),
		h24: make([]hashBucket, 0, 128),
	}
}

// Record ingests one hashrate observation (H/s) at timestamp at.
func (t *hashrateTracker) Record(at time.Time, hs float64) {
	if math.IsNaN(hs) || math.IsInf(hs, 0) || hs < 0 {
		hs = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	t.latest = hs

	pt := HashratePoint{Time: at.Format("15:04:05"), TS: at.UnixMilli(), HashrateHS: hs}
	if len(t.rt) >= 60 {
		copy(t.rt, t.rt[1:])
		t.rt[len(t.rt)-1] = pt
	} else {
		t.rt = append(t.rt, pt)
	}

	k10 := at.Unix() / 10
	t.m15 = appendOrUpdateBucket(t.m15, k10, at.Format("15:04:05"), at.UnixMilli(), hs, k10-90)

	k60 := at.Unix() / 60
	t.h24 = appendOrUpdateBucket(t.h24, k60, at.Format("15:04"), at.UnixMilli(), hs, k60-1440)
}

func appendOrUpdateBucket(buckets []hashBucket, key int64, label string, ts int64, hs float64, minExclusiveKey int64) []hashBucket {
	n := len(buckets)
	if n > 0 && buckets[n-1].key == key {
		buckets[n-1].sum += hs
		buckets[n-1].count++
		buckets[n-1].label = label
		buckets[n-1].ts = ts
	} else {
		buckets = append(buckets, hashBucket{
			key:   key,
			label: label,
			ts:    ts,
			sum:   hs,
			count: 1,
		})
	}
	cut := 0
	for cut < len(buckets) && buckets[cut].key <= minExclusiveKey {
		cut++
	}
	if cut > 0 {
		buckets = append(buckets[:0], buckets[cut:]...)
	}
	return buckets
}

// Averages returns (avg15m, avg24h) in H/s over the active windows ending at now.
// If no samples have been recorded yet, fallback is returned for both.
func (t *hashrateTracker) Averages(now time.Time, fallback float64) (avg15m float64, avg24h float64) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	avg15m, ok15 := averageBuckets(t.m15, now.Unix()/10-90)
	if !ok15 {
		if len(t.rt) > 0 {
			avg15m = t.latest
		} else {
			avg15m = fallback
		}
	}
	avg24h, ok24 := averageBuckets(t.h24, now.Unix()/60-1440)
	if !ok24 {
		if len(t.rt) > 0 {
			avg24h = t.latest
		} else {
			avg24h = fallback
		}
	}
	return avg15m, avg24h
}

func averageBuckets(buckets []hashBucket, minExclusiveKey int64) (float64, bool) {
	var sum float64
	var cnt int
	for _, b := range buckets {
		if b.key <= minExclusiveKey {
			continue
		}
		sum += b.sum
		cnt += b.count
	}
	if cnt == 0 {
		return 0, false
	}
	return sum / float64(cnt), true
}

// Series returns chart-ready hashrate histories for realtime (60s), 15m, and 24h (downsampled <= 96 pts).
func (t *hashrateTracker) Series(now time.Time) (rt []HashratePoint, m15 []HashratePoint, h24 []HashratePoint) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	rt = make([]HashratePoint, len(t.rt))
	copy(rt, t.rt)

	min15 := now.Unix()/10 - 90
	m15 = make([]HashratePoint, 0, len(t.m15))
	for _, b := range t.m15 {
		if b.key <= min15 || b.count <= 0 {
			continue
		}
		m15 = append(m15, HashratePoint{
			Time:       b.label,
			TS:         b.ts,
			HashrateHS: b.sum / float64(b.count),
		})
	}

	min24 := now.Unix()/60 - 1440
	valid24 := make([]hashBucket, 0, len(t.h24))
	for _, b := range t.h24 {
		if b.key <= min24 || b.count <= 0 {
			continue
		}
		valid24 = append(valid24, b)
	}
	h24 = downsampleBuckets(valid24, 96)
	return rt, m15, h24
}

func downsampleBuckets(buckets []hashBucket, maxPoints int) []HashratePoint {
	n := len(buckets)
	if n == 0 {
		return []HashratePoint{}
	}
	if maxPoints <= 0 || n <= maxPoints {
		out := make([]HashratePoint, n)
		for i, b := range buckets {
			out[i] = HashratePoint{
				Time:       b.label,
				TS:         b.ts,
				HashrateHS: b.sum / float64(b.count),
			}
		}
		return out
	}
	step := (n + maxPoints - 1) / maxPoints
	out := make([]HashratePoint, 0, maxPoints)
	for i := 0; i < n; i += step {
		end := i + step
		if end > n {
			end = n
		}
		var sum float64
		var cnt int
		for j := i; j < end; j++ {
			sum += buckets[j].sum
			cnt += buckets[j].count
		}
		if cnt > 0 {
			out = append(out, HashratePoint{
				Time:       buckets[end-1].label,
				TS:         buckets[end-1].ts,
				HashrateHS: sum / float64(cnt),
			})
		}
	}
	return out
}
