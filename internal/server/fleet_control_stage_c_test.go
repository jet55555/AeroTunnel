package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/proxy"
)

func TestStageCMaintenanceWindowGuardsMediumAndHighRisk(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "C 窗口")
	now := clk.now()
	start := now.Add(-time.Hour).Format("15:04")
	end := now.Add(time.Hour).Format("15:04")
	if err := h.SetMaintenanceWindow(true, start, end); err != nil {
		t.Fatalf("set allowed window: %v", err)
	}
	// Inside the window: medium power and high reboot queue directly without typed phrases.
	power, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionPowerLow, []string{"192.0.2.10"}, nil, "", false, "stagec-window-power-0001", "admin")
	if err != nil || power.State != fleetcontrol.StateQueued || power.ConfirmedAtTs != 0 {
		t.Fatalf("window power create=%+v err=%v", power, err)
	}
	if _, err := h.CancelOperation(power.ID, "admin"); err != nil {
		t.Fatalf("cancel window power: %v", err)
	}
	reboot, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"}, nil, "", false, "stagec-window-0001", "admin")
	if err != nil || reboot.State != fleetcontrol.StateQueued {
		t.Fatalf("window reboot create=%+v err=%v", reboot, err)
	}
	if _, err := h.CancelOperation(reboot.ID, "admin"); err != nil {
		t.Fatalf("cancel window reboot: %v", err)
	}
	// Move the window away from now; medium/high creates are blocked.
	outStart := now.Add(2 * time.Hour).Format("15:04")
	outEnd := now.Add(3 * time.Hour).Format("15:04")
	if err := h.SetMaintenanceWindow(true, outStart, outEnd); err != nil {
		t.Fatal(err)
	}
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"}, nil, "", false, "stagec-window-0002", "admin")
	mustFleetAPIErrorCode(t, err, 423, "outside_maintenance_window")
	pf, err := h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionPowerLow, []string{"192.0.2.10"}, nil)
	if err != nil || pf.Eligible || pf.BlockedErrorCode != "outside_maintenance_window" {
		t.Fatalf("window power preflight=%+v err=%v", pf, err)
	}
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionPowerLow, []string{"192.0.2.10"}, nil, "", false, "stagec-window-power-0002", "admin")
	mustFleetAPIErrorCode(t, err, 423, "outside_maintenance_window")
	if err := h.SetMaintenanceWindow(true, "08:00", "08:00"); err == nil {
		t.Fatal("equal maintenance boundaries should be rejected")
	}
	if err := h.SetMaintenanceWindow(false, "", ""); err != nil {
		t.Fatalf("disable maintenance: %v", err)
	}
	// After disabling the window, the queued/expired gate no longer blocks creation.
	rebootOK, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"}, nil, "", false, "stagec-window-0003", "admin")
	if err != nil || rebootOK.State != fleetcontrol.StateQueued {
		t.Fatalf("reboot after disable=%+v err=%v", rebootOK, err)
	}
	if _, err := h.CancelOperation(rebootOK.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	// Low-risk refresh is not blocked by an outside-window configuration.
	if err := h.SetMaintenanceWindow(true, outStart, outEnd); err != nil {
		t.Fatal(err)
	}
	refresh, _, err := h.CreateRefresh(cred.AgentID, fleetcontrol.ActionRefresh, []string{"192.0.2.10"}, "stagec-window-refresh-0001", "admin")
	if err != nil || refresh.State != fleetcontrol.StateQueued {
		t.Fatalf("refresh outside window=%+v err=%v", refresh, err)
	}
}

func TestStageCTagScanDiagAndExport(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "C 低风险")
	targets := []string{"192.0.2.10", "192.0.2.11"}
	// Tag is metadata-only, requires params, and is queued without a phrase.
	if _, err := h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionTag, targets, nil); err == nil {
		t.Fatal("tag without params should fail preflight")
	}
	pf, err := h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionTag, targets, []byte(`{"tag":"A区-01"}`))
	if err != nil || !pf.Eligible || pf.Total != 2 {
		t.Fatalf("tag preflight=%+v err=%v", pf, err)
	}
	tag, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionTag, targets, []byte(`{"tag":"A区-01"}`), "", false, "stagec-tag-0001", "admin")
	if err != nil || tag.State != fleetcontrol.StateQueued || !strings.Contains(string(tag.Params), "A区-01") {
		t.Fatalf("tag create=%+v err=%v", tag, err)
	}
	sr, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 1 || !strings.Contains(string(sr.Pending[0].Params), "A区-01") {
		t.Fatalf("tag dispatch=%+v err=%v", sr, err)
	}
	_, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: tag.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: targets[0], Status: fleetcontrol.ResultOK}, {IP: targets[1], Status: fleetcontrol.ResultOK}},
	}}})
	// Scan has no miner targets; its untargeted result is accepted specially.
	scanParams := []byte(`{"subnets":["192.168.50.0/24"]}`)
	pf, err = h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionScan, nil, scanParams)
	if err != nil || !pf.Eligible || pf.Risk != "low" || pf.Total != 0 {
		t.Fatalf("scan preflight=%+v err=%v", pf, err)
	}
	scan, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionScan, nil, scanParams, "", false, "stagec-scan-0001", "admin")
	if err != nil || scan.State != fleetcontrol.StateQueued || len(scan.Targets) != 0 {
		t.Fatalf("scan create=%+v err=%v", scan, err)
	}
	sr, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 1 || sr.Pending[0].Action != fleetcontrol.ActionScan || len(sr.Pending[0].Targets) != 0 {
		t.Fatalf("scan dispatch=%+v err=%v", sr, err)
	}
	_, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: scan.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: "scan", Status: fleetcontrol.ResultOK, Code: "scan_complete", Message: "发现 2 台"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	scanGot, _ := h.GetOperation(scan.ID, clk.now().UnixMilli())
	if scanGot.State != fleetcontrol.StateSucceeded || scanGot.Summary.OK != 1 {
		t.Fatalf("scan result=%+v", scanGot)
	}
	// Diag accepts exactly one target and carries only a bounded symptom string.
	if _, err := h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionDiag, targets, []byte(`{}`)); err == nil {
		t.Fatal("diag with two targets should fail preflight")
	}
	diag, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionDiag, []string{targets[0]}, []byte(`{"symptom":"算力下降"}`), "", false, "stagec-diag-0001", "admin")
	if err != nil || diag.State != fleetcontrol.StateQueued {
		t.Fatalf("diag create=%+v err=%v", diag, err)
	}
	sr, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 1 || !strings.Contains(string(sr.Pending[0].Params), "算力下降") {
		t.Fatalf("diag dispatch=%+v", sr)
	}
	_, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: diag.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: targets[0], Status: fleetcontrol.ResultOK, Code: "diag_ready", Message: "已在站点生成"}},
	}}})
	// Export is an authenticated, read-only server-side CSV and never needs a miner call.
	p := &PanelServer{fleetControl: h, logger: proxy.NewLogBuffer(20)}
	rec := fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/export.csv", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "aerotunnel-fleet-control-") ||
		!strings.Contains(rec.Body.String(), "192.0.2.10") || !strings.Contains(rec.Body.String(), "矿机IP") {
		t.Fatalf("export status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	if strings.Contains(strings.ToLower(rec.Body.String()), "password") || strings.Contains(rec.Body.String(), "SECRET") {
		t.Fatal("CSV export leaked sensitive-looking content")
	}
}

func TestStageCPoolsSensitiveParamsSealedAndTemplateSafe(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "C 矿池")
	targets := []string{"192.0.2.10", "192.0.2.11"}
	secret := "SECRET-POOL-PASS-XYZ"
	raw, _ := json.Marshal(map[string]any{"pools": []map[string]any{{
		"url": "stratum+tcp://pool.example:3333", "user_template": "wallet.{ip3}", "pass": secret,
	}}})
	op, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionSetPools, targets, raw, "", false, "stagec-pools-0001", "admin")
	if err != nil || op.State != fleetcontrol.StateQueued {
		t.Fatalf("pools create=%+v err=%v", op, err)
	}
	if len(op.Params) != 0 || op.SealedParams == "" || strings.Contains(op.SealedParams, secret) || len(op.ParamsPreview) == 0 {
		t.Fatalf("custom pools plaintext handling wrong: params=%s sealed=%q preview=%s", op.Params, op.SealedParams, op.ParamsPreview)
	}
	viewJSON, _ := json.Marshal(mustFleetOpView(t, h, op.ID, clk.now().UnixMilli()))
	audit, _ := h.ListAudit(100, clk.now().UnixMilli())
	auditJSON, _ := json.Marshal(audit)
	journal, _ := os.ReadFile(h.journalPathLocked())
	for name, blob := range map[string]string{"view": string(viewJSON), "audit": string(auditJSON), "journal": string(journal)} {
		if strings.Contains(blob, secret) {
			t.Fatalf("pool password leaked in %s", name)
		}
	}
	if strings.Contains(string(viewJSON), "sealed_params") {
		t.Fatal("view exposed sealed params")
	}
	sr, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 1 || !strings.Contains(string(sr.Pending[0].Params), secret) {
		t.Fatalf("pools dispatch decrypted params missing: %+v err=%v", sr, err)
	}
	results := []fleetcontrol.OperationResult{{IP: targets[0], Status: fleetcontrol.ResultOK}, {IP: targets[1], Status: fleetcontrol.ResultOK}}
	_, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{ID: op.ID, State: fleetcontrol.StateSucceeded, Results: results}}})
	done, _ := h.GetOperation(op.ID, clk.now().UnixMilli())
	doneJSON, _ := json.Marshal(done)
	if done.State != fleetcontrol.StateSucceeded || strings.Contains(string(doneJSON), secret) || strings.Contains(string(doneJSON), "sealed_params") {
		t.Fatalf("pools done view unsafe: %s", doneJSON)
	}
	h.mu.Lock()
	stored := h.operations[op.ID]
	cleared := stored == nil || stored.SealedParams == ""
	h.mu.Unlock()
	if !cleared {
		t.Fatal("terminal operation retained sealed parse")
	}
	// Template mode stores only a template reference; the station keeps creds.
	tpl, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionSetPools, targets, []byte(`{"template_id":"pt_0123456789abcdef"}`), "确认修改矿池 2 台", false, "stagec-pools-template-0001", "admin")
	if err != nil || tpl.State != fleetcontrol.StateQueued || tpl.SealedParams != "" || !strings.Contains(string(tpl.Params), "pt_0123456789abcdef") {
		t.Fatalf("template pools create=%+v err=%v", tpl, err)
	}
}

func mustFleetOpView(t *testing.T, h *FleetControlHub, id string, now int64) *fleetOperationView {
	t.Helper()
	v, err := h.GetOperation(id, now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestStageCNetworkDefaultOffAndExplicitRiskAck(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "C 网络")
	targets := []string{"192.0.2.10"}
	params := []byte(`{"mode":"static","netmask":"255.255.255.0","gateway":"192.0.2.1","dns":["192.0.2.53"],"target_ips":{"192.0.2.10":"192.0.2.60"}}`)
	_, err := h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionSetNetwork, targets, params)
	mustFleetAPIErrorCode(t, err, 422, "network_control_disabled")
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionSetNetwork, targets, params, "", false, "stagec-net-off-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "network_control_disabled")

	h.SetNetworkControlEnabled(true)
	pf, err := h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionSetNetwork, targets, params)
	if err != nil || !pf.Eligible || pf.Risk != "high" || !pf.AcknowledgeRisk || pf.ConfirmationRequired || pf.ConfirmationPhrase != "" {
		t.Fatalf("network preflight=%+v err=%v", pf, err)
	}
	// Target IP collision against another ledger member is rejected before create.
	bad := []byte(`{"mode":"static","netmask":"255.255.255.0","gateway":"192.0.2.1","target_ips":{"192.0.2.10":"192.0.2.11"}}`)
	pf, err = h.PreflightWithParams(cred.AgentID, fleetcontrol.ActionSetNetwork, targets, bad)
	if err != nil || pf.Eligible || pf.BlockedErrorCode != "target_ip_conflict" {
		t.Fatalf("network conflict preflight=%+v err=%v", pf, err)
	}
	// Risk acknowledgement remains mandatory for network changes (no typed phrase).
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionSetNetwork, targets, params, "", false, "stagec-net-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "risk_ack_required")
	op, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionSetNetwork, targets, params, "", true, "stagec-net-0001", "admin")
	if err != nil || op.State != fleetcontrol.StateQueued {
		t.Fatalf("network create=%+v err=%v", op, err)
	}
	if len(op.Params) != 0 || op.SealedParams == "" || strings.Contains(string(op.ParamsPreview), "192.0.2.60") {
		t.Fatalf("network params should be sealed/redacted: params=%s preview=%s", op.Params, op.ParamsPreview)
	}
	sr, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 1 || !strings.Contains(string(sr.Pending[0].Params), "192.0.2.60") {
		t.Fatalf("network dispatch=%+v err=%v", sr, err)
	}
	_, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: op.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: "192.0.2.10", Status: fleetcontrol.ResultOK}},
	}}})
}
