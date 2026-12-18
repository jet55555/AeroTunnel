package proxy

import (
	"testing"
	"time"
)

// Every chart/log timestamp must carry Unix milliseconds so the Web UI can
// render it in the viewer's own timezone instead of the server's timezone.
func TestHashratePointsCarryEpochMillis(t *testing.T) {
	tr := newHashrateTracker()
	at := time.Date(2026, 12, 13, 13, 25, 3, 0, time.UTC)
	tr.Record(at, 1000)

	rt, m15, h24 := tr.Series(at)
	want := at.UnixMilli()
	for name, pts := range map[string][]HashratePoint{"rt": rt, "15m": m15, "24h": h24} {
		if len(pts) == 0 {
			t.Fatalf("%s series is empty", name)
		}
		for _, p := range pts {
			if p.TS != want {
				t.Fatalf("%s ts = %d, want %d", name, p.TS, want)
			}
			if p.Time == "" {
				t.Fatalf("%s time label is empty", name)
			}
		}
	}
}

func TestLogEntryCarriesEpochMillis(t *testing.T) {
	lb := NewLogBuffer(4)
	before := time.Now().UnixMilli()
	lb.Info("test", "hello %s", "world")
	after := time.Now().UnixMilli()

	entries := lb.List(1)
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	e := entries[0]
	if e.TS < before || e.TS > after {
		t.Fatalf("log ts %d outside [%d, %d]", e.TS, before, after)
	}
	if e.Time == "" {
		t.Fatal("legacy time string should still be populated")
	}
}
