package client

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aerotunnel/internal/fault"
)

func TestFleetFaultsEndpoint_ReadOnlyDetailAndCompatSummary(t *testing.T) {
	persisted := `{"miners":[{
		"ip":"192.0.2.60","brand":"whatsminer","model":"WhatsMiner M63","firmware":"fixture",
		"status":"online","power_mode":"normal","hashrate_ghs":0,"rated_hash_ghs":480000,
		"power_watts":4400,"uptime_sec":3600,"chains_total":4,"chains_alive":4,
		"accepted":20,"rejected":0,"updated_at_ts":1798070000000,
		"pools":[{"url":"stratum+tcp://private-pool.example:3333","user":"secretWallet.rig","status":"Alive"}]
	}]}`
	wc := newFleetNetworkTestConsole(t, persisted)

	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/fleet/faults?ip=192.0.2.60", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("faults status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("unexpected content type: %q", rec.Header().Get("Content-Type"))
	}
	var resp struct {
		OK          bool         `json:"ok"`
		IP          string       `json:"ip"`
		GeneratedTs int64        `json:"generated_at_ts"`
		Fault       fault.Report `json:"fault"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode faults response: %v body=%s", err, rec.Body.String())
	}
	if !resp.OK || resp.IP != "192.0.2.60" || resp.GeneratedTs <= 0 {
		t.Fatalf("unexpected response envelope: %+v", resp)
	}
	if resp.Fault.SchemaVersion != fault.SchemaVersion || resp.Fault.CatalogVersion != fault.CatalogVersion || resp.Fault.Stale {
		t.Fatalf("unexpected report metadata: %+v", resp.Fault)
	}
	if resp.Fault.Primary == nil || resp.Fault.Primary.Code != "zero_hashrate" || len(resp.Fault.Findings) == 0 {
		t.Fatalf("expected zero-hashrate fault detail: %+v", resp.Fault)
	}
	if resp.Fault.Primary.ObservedAtTs != 1798070000000 || resp.Fault.Facts == nil {
		t.Fatalf("expected observation timestamp and facts: %+v", resp.Fault)
	}
	for _, secret := range []string{"private-pool.example", "secretWallet"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("faults response leaked sensitive data %q: %s", secret, rec.Body.String())
		}
	}

	// The list state carries only a compact additive summary; older fields stay intact.
	recState := httptest.NewRecorder()
	wc.route(recState, httptest.NewRequest(http.MethodGet, "/api/fleet/state", nil))
	if recState.Code != http.StatusOK {
		t.Fatalf("state status=%d body=%s", recState.Code, recState.Body.String())
	}
	var stateResp struct {
		OK    bool `json:"ok"`
		State struct {
			Miners []struct {
				IP           string       `json:"ip"`
				PrimaryFault *fault.Brief `json:"primary_fault"`
				FaultCount   int          `json:"fault_count"`
				LastSuccess  int64        `json:"last_success_ts"`
				Pools        []struct {
					User string `json:"user"`
				} `json:"pools"`
			} `json:"miners"`
		} `json:"state"`
	}
	if err := json.Unmarshal(recState.Body.Bytes(), &stateResp); err != nil {
		t.Fatalf("decode state: %v", err)
	}
	if len(stateResp.State.Miners) != 1 {
		t.Fatalf("miners=%+v", stateResp.State.Miners)
	}
	mn := stateResp.State.Miners[0]
	if mn.PrimaryFault == nil || mn.PrimaryFault.Code != "zero_hashrate" || mn.FaultCount < 1 || mn.LastSuccess != 1798070000000 {
		t.Fatalf("missing compact additive summary: %+v", mn)
	}
	if mn.Pools == nil || len(mn.Pools) != 1 || mn.Pools[0].User != "secretWallet.rig" {
		t.Fatalf("existing state fields changed unexpectedly: %+v", mn.Pools)
	}
}

func TestFleetFaultsEndpoint_Validation(t *testing.T) {
	wc := newFleetNetworkTestConsole(t, `{"miners":[]}`)
	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/fleet/faults", nil))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "缺少矿机 ip") {
		t.Fatalf("missing ip status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/fleet/faults?ip=192.0.2.99", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "未找到") {
		t.Fatalf("unknown ip status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestFleetFaultOutcomeEndpoint_ValidationAndRecord(t *testing.T) {
	persisted := `{"miners":[{
		"ip":"192.0.2.61","brand":"whatsminer","model":"WhatsMiner M63","firmware":"fixture",
		"status":"online","power_mode":"normal","hashrate_ghs":0,"uptime_sec":3600,
		"updated_at_ts":1798070000000,
		"pools":[{"url":"stratum+tcp://pool.example:3333","user":"wallet.rig","status":"Alive"}]
	}]}`
	wc := newFleetNetworkTestConsole(t, persisted)
	post := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/fleet/faults/outcome", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		wc.route(rec, req)
		return rec
	}

	rec := post(`{"ip":"192.0.2.61","actual_category":"cooling"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("record outcome status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK      bool          `json:"ok"`
		Outcome fault.Outcome `json:"outcome"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode outcome: %v", err)
	}
	out := resp.Outcome
	if !resp.OK || out.SchemaVersion != fault.OutcomeSchemaVersion || out.MinerIP != "192.0.2.61" ||
		out.PrimaryCode != "zero_hashrate" || out.PrimaryCategory != fault.CategoryPerformance ||
		out.ActualCategory != fault.CategoryCooling || out.CatalogVersion != fault.CatalogVersion || out.RecordedAtTs <= 0 {
		t.Fatalf("unexpected recorded outcome: %+v", out)
	}
	for _, secret := range []string{"wallet.rig", "pool.example"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("outcome response leaked %q: %s", secret, rec.Body.String())
		}
	}

	badJSON := post(`{"ip":"192.0.2.61","actual_category":"cooling","note":"secret-note"}`)
	if badJSON.Code != http.StatusBadRequest {
		t.Fatalf("unknown note field should be rejected, status=%d body=%s", badJSON.Code, badJSON.Body.String())
	}
	badCat := post(`{"ip":"192.0.2.61","actual_category":"psu"}`)
	if badCat.Code != http.StatusBadRequest || !strings.Contains(badCat.Body.String(), "分类无效") {
		t.Fatalf("invalid category status=%d body=%s", badCat.Code, badCat.Body.String())
	}
	unknownIP := post(`{"ip":"192.0.2.99","actual_category":"power"}`)
	if unknownIP.Code != http.StatusNotFound {
		t.Fatalf("unknown IP status=%d body=%s", unknownIP.Code, unknownIP.Body.String())
	}
	missing := post(`{}`)
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("missing fields status=%d body=%s", missing.Code, missing.Body.String())
	}
	huge := post(`{"ip":"192.0.2.61","actual_category":"cooling","pad":"` + strings.Repeat("x", 5000) + `"}`)
	if huge.Code != http.StatusBadRequest {
		t.Fatalf("oversized body status=%d", huge.Code)
	}
	if strings.Contains(rec.Body.String(), "secret-note") {
		t.Fatal("free-text notes must not be echoed/stored")
	}
}
