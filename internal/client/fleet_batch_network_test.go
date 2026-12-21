package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aerotunnel/internal/miner"
)

type apiNetTracker struct {
	active atomic.Int32
	max    atomic.Int32
}

func (t *apiNetTracker) enter() {
	n := t.active.Add(1)
	for {
		old := t.max.Load()
		if n <= old || t.max.CompareAndSwap(old, n) {
			return
		}
	}
}

func (t *apiNetTracker) leave() { t.active.Add(-1) }

type apiNetworkCall struct {
	IP  string
	Cfg miner.NetworkConfig
}

type apiFakeNetworkDriver struct {
	brand   string
	caps    miner.NetworkCapabilities
	tracker *apiNetTracker
	delay   time.Duration
	mu      sync.Mutex
	calls   []apiNetworkCall
	reboots []string
}

func (d *apiFakeNetworkDriver) Brand() string { return d.brand }
func (d *apiFakeNetworkDriver) Detect(context.Context, string, []miner.Credential) (bool, *miner.MinerSnapshot, error) {
	return false, nil, nil
}
func (d *apiFakeNetworkDriver) FetchStats(context.Context, string, []miner.Credential) (*miner.MinerSnapshot, error) {
	return nil, errors.New("not used")
}
func (d *apiFakeNetworkDriver) SetPools(context.Context, string, []miner.PoolEntry, []miner.Credential) error {
	return nil
}
func (d *apiFakeNetworkDriver) Reboot(_ context.Context, ip string, _ []miner.Credential) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reboots = append(d.reboots, ip)
	return nil
}
func (d *apiFakeNetworkDriver) Blink(context.Context, string, bool, []miner.Credential) error {
	return nil
}
func (d *apiFakeNetworkDriver) SetPowerMode(context.Context, string, string, []miner.Credential) error {
	return nil
}
func (d *apiFakeNetworkDriver) NetworkCapabilities() miner.NetworkCapabilities { return d.caps }
func (d *apiFakeNetworkDriver) SetNetworkConfig(_ context.Context, ip string, cfg miner.NetworkConfig, _ []miner.Credential) error {
	if d.tracker != nil {
		d.tracker.enter()
		defer d.tracker.leave()
	}
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, apiNetworkCall{IP: ip, Cfg: cfg})
	return nil
}
func (d *apiFakeNetworkDriver) snapshotCalls() []apiNetworkCall {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]apiNetworkCall(nil), d.calls...)
}
func (d *apiFakeNetworkDriver) rebootIPs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.reboots...)
}

func waitForClientBatchJob(t *testing.T, wc *WebConsole, id string) miner.BatchJob {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		snap := wc.fleet.Snapshot()
		if snap.ActiveJob != nil && snap.ActiveJob.ID == id && !snap.ActiveJob.Running {
			return *snap.ActiveJob
		}
		if time.Now().After(deadline) {
			t.Fatalf("批量任务 %s 未在限定时间内结束", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type fleetBatchNetworkResponse struct {
	OK    bool           `json:"ok"`
	Error string         `json:"error"`
	Job   miner.BatchJob `json:"job"`
}

func postFleetBatchNetwork(t *testing.T, wc *WebConsole, body string) (*httptest.ResponseRecorder, fleetBatchNetworkResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodPost, "/api/fleet/batch/network", strings.NewReader(body)))
	var resp fleetBatchNetworkResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec, resp
}

func TestFleetBatchNetworkEndpoint_StaticDHCPAndHistoryState(t *testing.T) {
	persisted := `{"miners":[
		{"ip":"192.168.2.50","brand":"avalon","model":"AvalonMiner 15xHY","status":"online","tag":"rack-a","updated_at_ts":1700000000000},
		{"ip":"192.168.2.51","brand":"whatsminer","model":"M60S","status":"online","updated_at_ts":1700000000000}
	]}`
	wc := newFleetNetworkTestConsole(t, persisted)
	tracker := &apiNetTracker{}
	avalon := &apiFakeNetworkDriver{brand: miner.BrandAvalon, caps: miner.NetworkCapabilitiesForBrand(miner.BrandAvalon), tracker: tracker, delay: 30 * time.Millisecond}
	whatsminer := &apiFakeNetworkDriver{brand: miner.BrandWhatsMiner, caps: miner.NetworkCapabilitiesForBrand(miner.BrandWhatsMiner), tracker: tracker, delay: 30 * time.Millisecond}
	wc.fleet.SetDrivers([]miner.Driver{avalon, whatsminer})

	staticBody := `{
		"ips":["192.168.2.50","192.168.2.51"],
		"config":{"mode":"static","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1","8.8.8.8"]},
		"targets":{"192.168.2.50":"192.168.2.60"}
	}`
	rec, resp := postFleetBatchNetwork(t, wc, staticBody)
	if rec.Code != http.StatusOK || !resp.OK || resp.Job.ID == "" {
		t.Fatalf("static batch status=%d body=%s", rec.Code, rec.Body.String())
	}
	if resp.Job.Action != "set_network" || resp.Job.Total != 2 || !resp.Job.Running {
		t.Fatalf("unexpected returned job: %+v", resp.Job)
	}
	done := waitForClientBatchJob(t, wc, resp.Job.ID)
	if done.Succeeded != 2 || done.Failed != 0 || done.Done != 2 {
		t.Fatalf("unexpected finished static job: %+v", done)
	}
	if got := tracker.max.Load(); got != 1 {
		t.Fatalf("batch network task was not serial: max concurrency=%d", got)
	}
	avCalls := avalon.snapshotCalls()
	wmCalls := whatsminer.snapshotCalls()
	if len(avCalls) != 1 || avCalls[0].IP != "192.168.2.50" || avCalls[0].Cfg.IP != "192.168.2.60" {
		t.Fatalf("Avalon target mapping mismatch: %+v", avCalls)
	}
	if len(wmCalls) != 1 || wmCalls[0].IP != "192.168.2.51" || wmCalls[0].Cfg.IP != "192.168.2.51" {
		t.Fatalf("WhatsMiner should default to its current IP: %+v", wmCalls)
	}
	for _, call := range append(avCalls, wmCalls...) {
		if call.Cfg.Mode != miner.IPModeStatic || call.Cfg.Netmask != "255.255.255.0" || call.Cfg.Gateway != "192.168.2.1" || len(call.Cfg.DNS) != 2 {
			t.Fatalf("shared static config mismatch: %+v", call)
		}
	}
	if reboots := avalon.rebootIPs(); len(reboots) != 1 || reboots[0] != "192.168.2.50" {
		t.Fatalf("Avalon must be rebooted after writing: %v", reboots)
	}
	if reboots := whatsminer.rebootIPs(); len(reboots) != 0 {
		t.Fatalf("WhatsMiner driver handles its own auto reboot; manager reboots=%v", reboots)
	}

	recState := httptest.NewRecorder()
	wc.route(recState, httptest.NewRequest(http.MethodGet, "/api/fleet/state", nil))
	if recState.Code != http.StatusOK {
		t.Fatalf("state status=%d body=%s", recState.Code, recState.Body.String())
	}
	var stateResp struct {
		OK    bool                     `json:"ok"`
		State miner.FleetStateSnapshot `json:"state"`
	}
	if err := json.Unmarshal(recState.Body.Bytes(), &stateResp); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	byIP := map[string]miner.MinerSnapshot{}
	for _, mn := range stateResp.State.Miners {
		byIP[mn.IP] = mn
	}
	avSnap := byIP["192.168.2.50"]
	if avSnap.NetworkApplied == nil || avSnap.NetworkApplied.Config.IP != "192.168.2.60" || avSnap.NetworkApplied.Source != miner.NetworkApplySourceBatch || avSnap.NetworkApplied.RebootStatus != miner.NetworkRebootRequested {
		t.Fatalf("Avalon history missing from state API: %+v", avSnap.NetworkApplied)
	}
	if avSnap.Network != nil {
		t.Fatalf("Avalon history was exposed as live network: %+v", avSnap.Network)
	}
	if avSnap.Tag != "rack-a" {
		t.Fatalf("Avalon tag lost: %q", avSnap.Tag)
	}
	wmSnap := byIP["192.168.2.51"]
	if wmSnap.NetworkApplied == nil || wmSnap.NetworkApplied.Config.IP != "192.168.2.51" || wmSnap.NetworkApplied.RebootStatus != miner.NetworkRebootAutomatic {
		t.Fatalf("WhatsMiner history mismatch: %+v", wmSnap.NetworkApplied)
	}

	// DHCP is also supported by the same serial endpoint; no target map needed.
	recDHCP, respDHCP := postFleetBatchNetwork(t, wc, `{"ips":["192.168.2.50","192.168.2.51"],"config":{"mode":"dhcp"}}`)
	if recDHCP.Code != http.StatusOK || !respDHCP.OK {
		t.Fatalf("dhcp batch status=%d body=%s", recDHCP.Code, recDHCP.Body.String())
	}
	doneDHCP := waitForClientBatchJob(t, wc, respDHCP.Job.ID)
	if doneDHCP.Total != 2 || doneDHCP.Succeeded != 2 || doneDHCP.Failed != 0 {
		t.Fatalf("unexpected finished DHCP job: %+v", doneDHCP)
	}
	avSnap, _ = wc.fleet.GetMiner("192.168.2.50")
	if avSnap.NetworkApplied == nil || avSnap.NetworkApplied.Config.Mode != miner.IPModeDHCP || len(avSnap.NetworkApplied.Config.DNS) != 0 {
		t.Fatalf("Avalon DHCP history should replace previous successful record: %+v", avSnap.NetworkApplied)
	}
	if got := tracker.max.Load(); got != 1 {
		t.Fatalf("DHCP batch task was not serial: max concurrency=%d", got)
	}
}

func TestFleetBatchNetworkEndpoint_ValidationAndUnsupportedPerItem(t *testing.T) {
	t.Run("mixed_brand_unsupported_is_item_failure", func(t *testing.T) {
		persisted := `{"miners":[
			{"ip":"192.168.2.50","brand":"avalon","model":"AvalonMiner 1566HA-512","status":"online"},
			{"ip":"192.168.2.51","brand":"generic","status":"online"}
		]}`
		wc := newFleetNetworkTestConsole(t, persisted)
		avalon := &apiFakeNetworkDriver{brand: miner.BrandAvalon, caps: miner.NetworkCapabilitiesForBrand(miner.BrandAvalon)}
		generic := &apiFakeNetworkDriver{brand: miner.BrandGeneric, caps: miner.NetworkCapabilitiesForBrand(miner.BrandGeneric)}
		wc.fleet.SetDrivers([]miner.Driver{avalon, generic})
		body := `{"ips":["192.168.2.50","192.168.2.51"],"config":{"mode":"static","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]},"targets":{"192.168.2.50":"192.168.2.60"}}`
		rec, resp := postFleetBatchNetwork(t, wc, body)
		if rec.Code != http.StatusOK || !resp.OK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		done := waitForClientBatchJob(t, wc, resp.Job.ID)
		if done.Total != 2 || done.Succeeded != 1 || done.Failed != 1 {
			t.Fatalf("unexpected mixed-brand job: %+v", done)
		}
		byIP := map[string]miner.BatchJobItem{}
		for _, it := range done.Items {
			byIP[it.IP] = it
		}
		if byIP["192.168.2.50"].Status != "ok" {
			t.Fatalf("Avalon item should succeed: %+v", byIP["192.168.2.50"])
		}
		if it := byIP["192.168.2.51"]; it.Status != "failed" || !strings.Contains(it.Message, "不支持设置静态 IP") {
			t.Fatalf("generic item should fail clearly: %+v", it)
		}
		if len(avalon.snapshotCalls()) != 1 || len(generic.snapshotCalls()) != 0 {
			t.Fatalf("unexpected calls avalon=%d generic=%d", len(avalon.snapshotCalls()), len(generic.snapshotCalls()))
		}
		if snap, _ := wc.fleet.GetMiner("192.168.2.51"); snap.NetworkApplied != nil {
			t.Fatalf("failed item should not record history: %+v", snap.NetworkApplied)
		}
	})

	t.Run("malformed_json", func(t *testing.T) {
		wc := newFleetNetworkTestConsole(t, `{"miners":[]}`)
		rec, _ := postFleetBatchNetwork(t, wc, `{`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "批量网络配置请求格式错误") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	persisted := `{"miners":[
		{"ip":"192.168.2.50","brand":"avalon","status":"online"},
		{"ip":"192.168.2.51","brand":"avalon","status":"online"},
		{"ip":"192.168.2.70","brand":"avalon","status":"online"}
	]}`
	validationCases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "duplicate_targets",
			body: `{"ips":["192.168.2.50","192.168.2.51"],"config":{"mode":"static","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]},"targets":{"192.168.2.50":"192.168.2.60","192.168.2.51":"192.168.2.60"}}`,
			want: "重复",
		},
		{
			name: "occupied_target",
			body: `{"ips":["192.168.2.50"],"config":{"mode":"static","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]},"targets":{"192.168.2.50":"192.168.2.70"}}`,
			want: "已被已纳管矿机占用",
		},
		{
			name: "subnet_mismatch",
			body: `{"ips":["192.168.2.50"],"config":{"mode":"static","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]},"targets":{"192.168.2.50":"192.168.3.60"}}`,
			want: "不在同一可用网段",
		},
		{
			name: "unknown_miner",
			body: `{"ips":["192.168.2.99"],"config":{"mode":"static","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":["1.1.1.1"]}}`,
			want: "未找到已纳管矿机",
		},
		{
			name: "dhcp_with_targets",
			body: `{"ips":["192.168.2.50"],"config":{"mode":"dhcp"},"targets":{"192.168.2.50":"192.168.2.60"}}`,
			want: "不需要逐台目标 IP",
		},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			wc := newFleetNetworkTestConsole(t, persisted)
			rec, resp := postFleetBatchNetwork(t, wc, tc.body)
			if rec.Code != http.StatusBadRequest || resp.OK || !strings.Contains(resp.Error, tc.want) {
				t.Fatalf("status=%d body=%s, want 400 error containing %q", rec.Code, rec.Body.String(), tc.want)
			}
			if snap := wc.fleet.Snapshot(); snap.ActiveJob != nil {
				t.Fatalf("rejected request started active job: %+v", snap.ActiveJob)
			}
		})
	}
}
