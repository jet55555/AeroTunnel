package miner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type netConcurrencyTracker struct {
	active atomic.Int32
	max    atomic.Int32
}

func (t *netConcurrencyTracker) enter() {
	n := t.active.Add(1)
	for {
		old := t.max.Load()
		if n <= old || t.max.CompareAndSwap(old, n) {
			return
		}
	}
}

func (t *netConcurrencyTracker) leave() { t.active.Add(-1) }

type networkCall struct {
	ip  string
	cfg NetworkConfig
}

type batchNetworkDriver struct {
	brand       string
	caps        NetworkCapabilities
	tracker     *netConcurrencyTracker
	delay       time.Duration
	setErr      error
	mu          sync.Mutex
	setCalls    []networkCall
	rebootCalls []string
}

func (d *batchNetworkDriver) Brand() string { return d.brand }
func (d *batchNetworkDriver) Detect(context.Context, string, []Credential) (bool, *MinerSnapshot, error) {
	return false, nil, nil
}
func (d *batchNetworkDriver) FetchStats(context.Context, string, []Credential) (*MinerSnapshot, error) {
	return nil, errors.New("not used")
}
func (d *batchNetworkDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return nil
}
func (d *batchNetworkDriver) Reboot(_ context.Context, ip string, _ []Credential) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rebootCalls = append(d.rebootCalls, ip)
	return nil
}
func (d *batchNetworkDriver) Blink(context.Context, string, bool, []Credential) error { return nil }
func (d *batchNetworkDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return nil
}
func (d *batchNetworkDriver) NetworkCapabilities() NetworkCapabilities { return d.caps }
func (d *batchNetworkDriver) SetNetworkConfig(_ context.Context, ip string, cfg NetworkConfig, _ []Credential) error {
	if d.tracker != nil {
		d.tracker.enter()
		defer d.tracker.leave()
	}
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setCalls = append(d.setCalls, networkCall{ip: ip, cfg: cloneNetworkConfig(cfg)})
	return d.setErr
}

func (d *batchNetworkDriver) calls() []networkCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]networkCall, len(d.setCalls))
	copy(out, d.setCalls)
	return out
}

func (d *batchNetworkDriver) reboots() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.rebootCalls...)
}

func newTestBatchNetworkManager(statePath string, miners map[string]MinerSnapshot, drivers []Driver) *Manager {
	dm := make(map[string]Driver, len(drivers))
	for _, d := range drivers {
		dm[d.Brand()] = d
	}
	return &Manager{
		statePath: statePath,
		cfg:       NormalizeFleetConfig(FleetConfig{Enabled: false, Concurrency: 8}),
		logger:    noopLogger{},
		miners:    miners,
		drivers:   drivers,
		driverMap: dm,
	}
}

func waitForBatchJob(t *testing.T, m *Manager, id string) BatchJob {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		m.mu.RLock()
		if m.activeJob != nil && m.activeJob.ID == id && !m.activeJob.Running {
			job := cloneBatchJob(*m.activeJob)
			m.mu.RUnlock()
			return job
		}
		m.mu.RUnlock()
		if time.Now().After(deadline) {
			t.Fatalf("批量任务 %s 未在限定时间内结束", id)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func batchStaticConfig() NetworkConfig {
	return NetworkConfig{
		Mode:    IPModeStatic,
		Netmask: "255.255.255.0",
		Gateway: "192.168.2.1",
		DNS:     []string{"1.1.1.1", "8.8.8.8"},
	}
}

func readFileEventually(t *testing.T, path string) []byte {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			return data
		}
		if time.Now().After(deadline) {
			t.Fatalf("read %s: %v", path, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStartBatchNetwork_StaticSerialHistoryAndPersistence(t *testing.T) {
	tracker := &netConcurrencyTracker{}
	drv := &batchNetworkDriver{
		brand:   BrandAvalon,
		caps:    NetworkCapabilitiesForBrand(BrandAvalon),
		tracker: tracker,
		delay:   35 * time.Millisecond,
	}
	statePath := filepath.Join(t.TempDir(), "fleet-state.json")
	miners := map[string]MinerSnapshot{
		"192.168.2.50": {IP: "192.168.2.50", Brand: BrandAvalon, Model: "AvalonMiner 15xHY", Status: StatusOnline, Tag: "rack-a", Pools: []PoolEntry{{URL: "stratum+tcp://pool:3333", User: "wallet.50"}}},
		"192.168.2.51": {IP: "192.168.2.51", Brand: BrandAvalon, Model: "AvalonMiner 1566HA-512", Status: StatusOnline, Tag: "rack-b"},
	}
	m := newTestBatchNetworkManager(statePath, miners, []Driver{drv})

	cfg := batchStaticConfig()
	targets := map[string]string{"192.168.2.50": "192.168.2.60"}
	job, err := m.StartBatchNetwork([]string{"192.168.2.50", "192.168.2.51"}, cfg, targets)
	if err != nil {
		t.Fatalf("StartBatchNetwork: %v", err)
	}
	if job.Action != "set_network" || job.Total != 2 || !job.Running {
		t.Fatalf("unexpected job: %+v", job)
	}
	done := waitForBatchJob(t, m, job.ID)
	if done.Running || done.Succeeded != 2 || done.Failed != 0 || done.Done != 2 {
		t.Fatalf("unexpected finished job: %+v", done)
	}
	if got := tracker.max.Load(); got != 1 {
		t.Fatalf("batch network writes overlapped: max concurrency=%d, want 1", got)
	}
	if len(done.Items) != 2 || done.Items[0].Status != "ok" || done.Items[1].Status != "ok" {
		t.Fatalf("unexpected batch items: %+v", done.Items)
	}

	calls := drv.calls()
	if len(calls) != 2 {
		t.Fatalf("network driver calls=%d, want 2", len(calls))
	}
	gotCfg := map[string]NetworkConfig{}
	for _, c := range calls {
		gotCfg[c.ip] = c.cfg
	}
	if gotCfg["192.168.2.50"].IP != "192.168.2.60" || gotCfg["192.168.2.51"].IP != "192.168.2.51" {
		t.Fatalf("target mapping/default mismatch: %+v", gotCfg)
	}
	for ip, c := range gotCfg {
		if c.Mode != IPModeStatic || c.Netmask != "255.255.255.0" || c.Gateway != "192.168.2.1" || len(c.DNS) != 2 {
			t.Fatalf("%s shared config mismatch: %+v", ip, c)
		}
	}
	if reboots := drv.reboots(); len(reboots) != 2 {
		t.Fatalf("Avalon reboots=%v, want 2", reboots)
	}

	for ip, wantIP := range map[string]string{"192.168.2.50": "192.168.2.60", "192.168.2.51": "192.168.2.51"} {
		snap, ok := m.GetMiner(ip)
		if !ok {
			t.Fatalf("miner %s disappeared", ip)
		}
		rec := snap.NetworkApplied
		if rec == nil {
			t.Fatalf("miner %s missing network_applied record", ip)
		}
		if rec.Config.IP != wantIP || rec.Config.Mode != IPModeStatic || rec.Config.Netmask != "255.255.255.0" || rec.Config.Gateway != "192.168.2.1" || len(rec.Config.DNS) != 2 {
			t.Fatalf("miner %s record config mismatch: %+v", ip, rec.Config)
		}
		if rec.Source != NetworkApplySourceBatch || rec.RebootStatus != NetworkRebootRequested || rec.AppliedAtTs <= 0 {
			t.Fatalf("miner %s record metadata mismatch: %+v", ip, rec)
		}
		if snap.Network != nil {
			t.Fatalf("Avalon record must not populate live network: %+v", snap.Network)
		}
		if snap.Tag == "" || snap.Model == "" {
			t.Fatalf("ledger metadata lost after network apply: %+v", snap)
		}
	}
	if snap, _ := m.GetMiner("192.168.2.50"); len(snap.Pools) != 1 || snap.Pools[0].User != "wallet.50" {
		t.Fatalf("pool metadata lost after network apply: %+v", snap.Pools)
	}

	// A fresh Avalon poll has Network=nil; merging it must preserve the local
	// issuance history without turning it into a live readback.
	m.mergeMinerLocked(MinerSnapshot{IP: "192.168.2.50", Brand: BrandAvalon, Model: "AvalonMiner 15xHY", Status: StatusOnline, UpdatedAtTs: time.Now().UnixMilli()})
	fresh, _ := m.GetMiner("192.168.2.50")
	if fresh.NetworkApplied == nil || fresh.NetworkApplied.Config.IP != "192.168.2.60" || fresh.Network != nil {
		t.Fatalf("fresh poll erased or promoted issuance history: %+v", fresh)
	}
	if fresh.Tag != "rack-a" {
		t.Fatalf("merge lost existing tag: %q", fresh.Tag)
	}
	m.saveState()

	raw := readFileEventually(t, statePath)
	var st persistedState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	for _, mn := range st.Miners {
		if mn.IP == "192.168.2.50" && (mn.NetworkApplied == nil || mn.NetworkApplied.Config.IP != "192.168.2.60" || mn.NetworkApplied.Source != NetworkApplySourceBatch) {
			t.Fatalf("network_applied not persisted: %+v", mn)
		}
	}

	restored := &Manager{statePath: statePath, cfg: m.cfg, logger: noopLogger{}, miners: make(map[string]MinerSnapshot)}
	loadDeadline := time.Now().Add(2 * time.Second)
	for len(restored.miners) == 0 {
		restored.loadState()
		if len(restored.miners) > 0 {
			break
		}
		if time.Now().After(loadDeadline) {
			t.Fatal("network_applied ledger did not load after save")
		}
		time.Sleep(20 * time.Millisecond)
	}
	again, ok := restored.GetMiner("192.168.2.50")
	if !ok || again.NetworkApplied == nil || again.NetworkApplied.Config.IP != "192.168.2.60" || again.Network == nil && again.NetworkApplied.RebootStatus != NetworkRebootRequested {
		t.Fatalf("network_applied not restored from ledger: %+v", again)
	}
}

func TestStartBatchNetwork_RejectsInvalidTargetsUpfront(t *testing.T) {
	baseDrv := func() *batchNetworkDriver {
		return &batchNetworkDriver{brand: BrandAvalon, caps: NetworkCapabilitiesForBrand(BrandAvalon)}
	}
	newManager := func(drv *batchNetworkDriver, miners map[string]MinerSnapshot) *Manager {
		return newTestBatchNetworkManager("", miners, []Driver{drv})
	}
	avalonMiners := func() map[string]MinerSnapshot {
		return map[string]MinerSnapshot{
			"192.168.2.50": {IP: "192.168.2.50", Brand: BrandAvalon},
			"192.168.2.51": {IP: "192.168.2.51", Brand: BrandAvalon},
			"192.168.2.70": {IP: "192.168.2.70", Brand: BrandAvalon},
		}
	}
	tests := []struct {
		name    string
		miners  map[string]MinerSnapshot
		ips     []string
		cfg     NetworkConfig
		targets map[string]string
		want    string
	}{
		{
			name: "duplicate_targets", miners: avalonMiners(), ips: []string{"192.168.2.50", "192.168.2.51"},
			cfg: batchStaticConfig(), targets: map[string]string{"192.168.2.50": "192.168.2.60", "192.168.2.51": "192.168.2.60"}, want: "重复",
		},
		{
			name: "target_occupied_by_managed_miner", miners: avalonMiners(), ips: []string{"192.168.2.50"},
			cfg: batchStaticConfig(), targets: map[string]string{"192.168.2.50": "192.168.2.70"}, want: "已被已纳管矿机占用",
		},
		{
			name: "target_gateway_mismatch", miners: avalonMiners(), ips: []string{"192.168.2.50"},
			cfg: batchStaticConfig(), targets: map[string]string{"192.168.2.50": "192.168.3.60"}, want: "不在同一可用网段",
		},
		{
			name: "missing_dns", miners: avalonMiners(), ips: []string{"192.168.2.50"},
			cfg: func() NetworkConfig { c := batchStaticConfig(); c.DNS = nil; return c }(), targets: nil, want: "至少填写一个 DNS",
		},
		{
			name: "dhcp_rejects_targets", miners: avalonMiners(), ips: []string{"192.168.2.50"},
			cfg: NetworkConfig{Mode: IPModeDHCP}, targets: map[string]string{"192.168.2.50": "192.168.2.60"}, want: "不需要逐台目标 IP",
		},
		{
			name: "none_supported", miners: map[string]MinerSnapshot{"192.168.2.50": {IP: "192.168.2.50", Brand: BrandGeneric}},
			ips: []string{"192.168.2.50"}, cfg: batchStaticConfig(), want: "均不支持",
		},
		{
			name: "unknown_miner", miners: avalonMiners(), ips: []string{"192.168.2.99"},
			cfg: batchStaticConfig(), want: "未找到已纳管矿机",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			drv := baseDrv()
			m := newManager(drv, tc.miners)
			job, err := m.StartBatchNetwork(tc.ips, tc.cfg, tc.targets)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("job=%+v err=%v, want error containing %q", job, err, tc.want)
			}
			if calls := drv.calls(); len(calls) != 0 {
				t.Fatalf("invalid batch reached network driver: %+v", calls)
			}
			if snap := m.Snapshot(); snap.ActiveJob != nil {
				t.Fatalf("invalid batch started a job: %+v", snap.ActiveJob)
			}
		})
	}

	t.Run("empty_selection", func(t *testing.T) {
		m := newManager(baseDrv(), avalonMiners())
		if _, err := m.StartBatchNetwork(nil, batchStaticConfig(), nil); err == nil || !strings.Contains(err.Error(), "至少选择一台") {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestStartBatchNetwork_MixedBrandsReportPerItemFailure(t *testing.T) {
	tracker := &netConcurrencyTracker{}
	avalon := &batchNetworkDriver{brand: BrandAvalon, caps: NetworkCapabilitiesForBrand(BrandAvalon), tracker: tracker, delay: 20 * time.Millisecond}
	generic := &batchNetworkDriver{brand: BrandGeneric, caps: NetworkCapabilitiesForBrand(BrandGeneric), tracker: tracker}
	miners := map[string]MinerSnapshot{
		"192.168.2.50": {IP: "192.168.2.50", Brand: BrandAvalon, Model: "AvalonMiner 1566HA-512"},
		"192.168.2.51": {IP: "192.168.2.51", Brand: BrandGeneric, Model: "Generic CGMiner"},
	}
	m := newTestBatchNetworkManager("", miners, []Driver{avalon, generic})
	job, err := m.StartBatchNetwork([]string{"192.168.2.50", "192.168.2.51"}, batchStaticConfig(), map[string]string{"192.168.2.50": "192.168.2.60"})
	if err != nil {
		t.Fatalf("StartBatchNetwork: %v", err)
	}
	done := waitForBatchJob(t, m, job.ID)
	if done.Total != 2 || done.Succeeded != 1 || done.Failed != 1 || done.Done != 2 {
		t.Fatalf("unexpected mixed-brand job: %+v", done)
	}
	byIP := map[string]BatchJobItem{}
	for _, it := range done.Items {
		byIP[it.IP] = it
	}
	if byIP["192.168.2.50"].Status != "ok" {
		t.Fatalf("Avalon item should succeed: %+v", byIP["192.168.2.50"])
	}
	if it := byIP["192.168.2.51"]; it.Status != "failed" || !strings.Contains(it.Message, "不支持设置静态 IP") {
		t.Fatalf("generic item should fail with clear reason: %+v", it)
	}
	if len(avalon.calls()) != 1 || len(generic.calls()) != 0 {
		t.Fatalf("unexpected driver calls avalon=%d generic=%d", len(avalon.calls()), len(generic.calls()))
	}
	if snap, _ := m.GetMiner("192.168.2.51"); snap.NetworkApplied != nil {
		t.Fatalf("failed unsupported item gained a history record: %+v", snap.NetworkApplied)
	}
}

func TestSetMinerNetwork_HistoryRecordsOnlySuccessfulWrites(t *testing.T) {
	validStatic := NetworkConfig{
		Mode: IPModeStatic, IP: "192.168.2.60", Netmask: "255.255.255.0",
		Gateway: "192.168.2.1", DNS: []string{"1.1.1.1", "8.8.8.8"}, Hostname: "rack-60",
	}

	t.Run("avalon_reboot_failure_records_write_and_driver_error_keeps_previous", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandAvalon, caps: NetworkCapabilitiesForBrand(BrandAvalon), rebootErr: errors.New("connection reset")}
		statePath := filepath.Join(t.TempDir(), "fleet-state.json")
		m := newTestBatchNetworkManager(statePath, map[string]MinerSnapshot{
			"192.168.2.50": {IP: "192.168.2.50", Brand: BrandAvalon, Model: "AvalonMiner 15xHY"},
		}, []Driver{drv})
		cfg := validStatic
		cfg.Hostname = ""
		msg, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", cfg)
		if err != nil || !strings.Contains(msg, "手动重启") {
			t.Fatalf("msg=%q err=%v", msg, err)
		}
		snap, _ := m.GetMiner("192.168.2.50")
		if snap.NetworkApplied == nil || snap.NetworkApplied.Source != NetworkApplySourceSingle || snap.NetworkApplied.RebootStatus != NetworkRebootFailed {
			t.Fatalf("reboot-failed record mismatch: %+v", snap.NetworkApplied)
		}
		firstAt := snap.NetworkApplied.AppliedAtTs
		cfg.DNS[0] = "9.9.9.9"
		if snap.NetworkApplied.Config.DNS[0] != "1.1.1.1" {
			t.Fatalf("record shares caller DNS slice: %+v", snap.NetworkApplied.Config.DNS)
		}

		drv.setErr = errors.New("write rejected")
		cfg.IP = "192.168.2.61"
		if _, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", cfg); err == nil || !strings.Contains(err.Error(), "write rejected") {
			t.Fatalf("err=%v", err)
		}
		after, _ := m.GetMiner("192.168.2.50")
		if after.NetworkApplied == nil || after.NetworkApplied.Config.IP != "192.168.2.60" || after.NetworkApplied.AppliedAtTs != firstAt {
			t.Fatalf("failed write replaced previous successful record: %+v", after.NetworkApplied)
		}
	})

	t.Run("whatsminer_auto_reboot_status", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandWhatsMiner, caps: NetworkCapabilitiesForBrand(BrandWhatsMiner)}
		m := newTestBatchNetworkManager("", map[string]MinerSnapshot{
			"192.168.2.50": {IP: "192.168.2.50", Brand: BrandWhatsMiner},
		}, []Driver{drv})
		if _, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", validStatic); err != nil {
			t.Fatalf("SetMinerNetwork: %v", err)
		}
		snap, _ := m.GetMiner("192.168.2.50")
		if snap.NetworkApplied == nil || snap.NetworkApplied.RebootStatus != NetworkRebootAutomatic || len(drv.reboots) != 0 {
			t.Fatalf("WhatsMiner automatic reboot record mismatch: rec=%+v reboots=%v", snap.NetworkApplied, drv.reboots)
		}
	})
}

func TestAvalonDefaultCredentialsIncludeRootAndEmpty(t *testing.T) {
	var got []string
	for _, c := range DefaultCredentials() {
		if c.Brand == BrandAvalon {
			got = append(got, c.Username+":"+c.Password)
		}
	}
	want := []string{"root:", "root:root", "admin:admin"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Avalon factory defaults=%v, want %v", got, want)
	}
}

func TestMergeNetworkHistoryDoesNotCrossReplacedDevice(t *testing.T) {
	rec := &NetworkApplyRecord{
		Config:      NetworkConfig{Mode: IPModeStatic, IP: "192.168.2.60", Netmask: "255.255.255.0", Gateway: "192.168.2.1", DNS: []string{"1.1.1.1"}},
		AppliedAtTs: time.Now().UnixMilli(), Source: NetworkApplySourceSingle, RebootStatus: NetworkRebootRequested,
	}
	m := newTestBatchNetworkManager("", map[string]MinerSnapshot{
		"192.168.2.50": {IP: "192.168.2.50", Brand: BrandAvalon, MAC: "aa:bb:cc:dd:ee:50", NetworkApplied: rec},
	}, nil)

	m.mergeMinerLocked(MinerSnapshot{IP: "192.168.2.50", Brand: BrandAvalon, MAC: "AA:BB:CC:DD:EE:50", Network: nil})
	if snap, _ := m.GetMiner("192.168.2.50"); snap.NetworkApplied == nil || snap.NetworkApplied.Config.IP != "192.168.2.60" {
		t.Fatalf("same device (case-insensitive MAC) lost history: %+v", snap.NetworkApplied)
	}

	m.mergeMinerLocked(MinerSnapshot{IP: "192.168.2.50", Brand: BrandAvalon, MAC: "aa:bb:cc:dd:ee:99"})
	if snap, _ := m.GetMiner("192.168.2.50"); snap.NetworkApplied != nil {
		t.Fatalf("replacement device at same IP inherited another miner's history: %+v", snap.NetworkApplied)
	}
}
