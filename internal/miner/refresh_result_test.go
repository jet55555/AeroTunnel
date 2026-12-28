package miner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type refreshResultDriver struct {
	mu      sync.Mutex
	okIPs   map[string]bool
	calls   []string
	failMsg string
}

func (d *refreshResultDriver) Brand() string { return BrandAntminer }
func (d *refreshResultDriver) Detect(context.Context, string, []Credential) (bool, *MinerSnapshot, error) {
	return false, nil, nil
}
func (d *refreshResultDriver) FetchStats(_ context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, ip)
	if !d.okIPs[ip] {
		return nil, errors.New(d.failMsg)
	}
	return &MinerSnapshot{IP: ip, Brand: BrandAntminer, Model: "S21", Status: StatusOnline, HashrateGHS: 200000, UpdatedAtTs: time.Now().UnixMilli()}, nil
}
func (d *refreshResultDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return nil
}
func (d *refreshResultDriver) Reboot(context.Context, string, []Credential) error      { return nil }
func (d *refreshResultDriver) Blink(context.Context, string, bool, []Credential) error { return nil }
func (d *refreshResultDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return nil
}

func TestRefreshIPsDetailedPerTargetAndLegacyCounts(t *testing.T) {
	mgr := NewManager(filepath.Join(t.TempDir(), "state.json"), FleetConfig{Enabled: true, MaxTempC: 85, TimeoutMS: 50, Concurrency: 2}, nil)
	defer mgr.Close()
	drv := &refreshResultDriver{okIPs: map[string]bool{"192.0.2.10": true}, failMsg: "synthetic-secret-error"}
	mgr.SetDrivers([]Driver{drv})
	for _, ip := range []string{"192.0.2.10", "192.0.2.11"} {
		mgr.mergeMinerLocked(MinerSnapshot{IP: ip, Brand: BrandAntminer, Status: StatusOnline, CanWrite: true, UpdatedAtTs: time.Now().UnixMilli()})
	}
	res := mgr.RefreshIPsDetailed([]string{"192.0.2.10", "192.0.2.11", "192.0.2.99"})
	if len(res) != 3 {
		t.Fatalf("detailed results len=%d want 3: %+v", len(res), res)
	}
	if !res[0].OK || res[0].Skipped || res[0].IP != "192.0.2.10" {
		t.Fatalf("first target=%+v", res[0])
	}
	if res[1].OK || res[1].Skipped || res[1].IP != "192.0.2.11" || res[1].Message != "synthetic-secret-error" {
		t.Fatalf("second target=%+v", res[1])
	}
	if res[2].OK || !res[2].Skipped || res[2].IP != "192.0.2.99" {
		t.Fatalf("missing target=%+v", res[2])
	}
	if len(drv.calls) != 2 {
		t.Fatalf("driver called %d times, want 2 known targets: %v", len(drv.calls), drv.calls)
	}
	// Existing aggregate contract counts known successes/failures but not absent IPs.
	ok, fail := mgr.RefreshIPs([]string{"192.0.2.10", "192.0.2.11", "192.0.2.99"})
	if ok != 1 || fail != 1 {
		t.Fatalf("legacy counts ok=%d fail=%d want 1/1", ok, fail)
	}
	// Empty target list means all known targets; missing directory entries are not fabricated.
	all := mgr.RefreshIPsDetailed(nil)
	if len(all) != 2 || all[0].IP != "192.0.2.10" || all[1].IP != "192.0.2.11" {
		t.Fatalf("all-target ordering/results unexpected: %+v", all)
	}
	if ok, fail = mgr.RefreshIPs(nil); ok != 1 || fail != 1 {
		t.Fatalf("all-target legacy counts ok=%d fail=%d: %v", ok, fail, fmt.Sprint(all))
	}
}
