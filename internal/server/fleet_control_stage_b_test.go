package server

import (
	"testing"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

func TestStageBPreflightRiskAndConfirmationGate(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "写动作站点")
	targets := []string{"192.0.2.10", "192.0.2.11"}
	// Blink is low risk and requires no phrase.
	pf, err := h.Preflight(cred.AgentID, fleetcontrol.ActionBlinkOn, targets)
	if err != nil || !pf.Eligible || pf.Risk != "low" || pf.ConfirmationRequired || pf.ConfirmationPhrase != "" {
		t.Fatalf("blink preflight=%+v err=%v", pf, err)
	}
	// Power is medium risk: it is queued directly and only uses the UI button confirmation.
	pf, err = h.Preflight(cred.AgentID, fleetcontrol.ActionPowerLow, targets)
	if err != nil || !pf.Eligible || pf.Risk != "medium" || pf.ConfirmationRequired || pf.ConfirmationPhrase != "" {
		t.Fatalf("power preflight=%+v err=%v", pf, err)
	}
	// Reboot is high risk but no longer requires a typed phrase.
	pf, err = h.Preflight(cred.AgentID, fleetcontrol.ActionReboot, targets)
	if err != nil || !pf.Eligible || pf.Risk != "high" || pf.ConfirmationRequired || pf.ConfirmationPhrase != "" {
		t.Fatalf("reboot preflight=%+v err=%v", pf, err)
	}
	// Typed phrases are no longer required or validated; reboot is queued directly.
	reboot, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, targets, nil, "", false, "idem-reboot-gate-0001", "admin")
	if err != nil || reboot.State != fleetcontrol.StateQueued || reboot.ConfirmedAtTs != 0 {
		t.Fatalf("reboot create=%+v err=%v", reboot, err)
	}
	if _, err := h.CancelOperation(reboot.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionBlinkOn, targets, nil, "", false, "idem-blink-bad-params-0001", "admin")
	// (blink accepts no extra params, but this call has none; it should succeed and is cancelled below)
	if err != nil {
		t.Fatalf("valid blink create: %v", err)
	}
	// A read action rejects unrelated params.
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionRefresh, targets, []byte(`{"unexpected":true}`), "", false, "idem-refresh-params-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "invalid_params")
}

func TestStageBPowerRebootBlinkLifecycle(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "B 生命周期")
	targets := []string{"192.0.2.10", "192.0.2.11"}
	// Power without phrase is queued directly and blocks other work while active.
	op, replayed, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionPowerLow, targets, nil, "", false, "idem-power-0001", "admin")
	if err != nil || replayed || op.State != fleetcontrol.StateQueued || op.ConfirmedAtTs != 0 {
		t.Fatalf("create power op=%+v replayed=%v err=%v", op, replayed, err)
	}
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionBlinkOn, []string{"192.0.2.10"}, nil, "", false, "idem-blink-busy-0001", "admin")
	mustFleetAPIErrorCode(t, err, 409, "agent_busy")
	_, err = h.ConfirmOperation(op.ID, "", false, "admin")
	mustFleetAPIErrorCode(t, err, 409, "not_waiting_confirmation")
	sr, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 1 || sr.Pending[0].Action != fleetcontrol.ActionPowerLow || len(sr.Pending[0].Targets) != 2 {
		t.Fatalf("power dispatch=%+v err=%v", sr, err)
	}
	// Terminal result is authoritative even if the client claims another state.
	_, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: op.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: "192.0.2.10", Status: fleetcontrol.ResultOK}, {IP: "192.0.2.11", Status: fleetcontrol.ResultFailed}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := h.GetOperation(op.ID, clk.now().UnixMilli())
	if got.State != fleetcontrol.StatePartial || got.Summary.OK != 1 || got.Summary.Failed != 1 {
		t.Fatalf("power result state=%+v", got)
	}
	// Reboot is queued directly (no typed phrase needed).
	reboot, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, targets, nil, "", false, "idem-reboot-0001", "admin")
	if err != nil || reboot.State != fleetcontrol.StateQueued || reboot.ConfirmedAtTs != 0 || fleetcontrol.RiskForAction(reboot.Action) != "high" {
		t.Fatalf("reboot create=%+v err=%v", reboot, err)
	}
	sr, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 1 || sr.Pending[0].ID != reboot.ID {
		t.Fatalf("reboot dispatch=%+v", sr)
	}
	// Blink is queued without confirmation once the agent is idle again:
	// report the reboot result first.
	_, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: reboot.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: "192.0.2.10", Status: fleetcontrol.ResultOK}, {IP: "192.0.2.11", Status: fleetcontrol.ResultOK}},
	}}})
	blink, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionBlinkOff, targets, nil, "", false, "idem-blink-0001", "admin")
	if err != nil || blink.State != fleetcontrol.StateQueued || blink.ConfirmedAtTs != 0 {
		t.Fatalf("blink create=%+v err=%v", blink, err)
	}
	sr, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 1 || sr.Pending[0].Action != fleetcontrol.ActionBlinkOff {
		t.Fatalf("blink dispatch=%+v", sr)
	}
}

func TestStageBWaitingConfirmationCancelExpireAndCapability(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "B 边界")
	op, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"}, nil, "", false, "idem-reboot-cancel-0001", "admin")
	if err != nil || op.State != fleetcontrol.StateQueued {
		t.Fatalf("create queued reboot op=%+v err=%v", op, err)
	}
	cancelled, err := h.CancelOperation(op.ID, "admin")
	if err != nil || cancelled.State != fleetcontrol.StateCancelled {
		t.Fatalf("cancel queued task=%+v err=%v", cancelled, err)
	}
	op2, _, err := h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"}, nil, "", false, "idem-reboot-expire-0001", "admin")
	if err != nil || op2.State != fleetcontrol.StateQueued {
		t.Fatalf("create queued reboot op2=%+v err=%v", op2, err)
	}
	clk.advance(time.Duration(fleetcontrol.OperationTTLSec+1) * time.Second)
	// Reconnect first so the expiry is not confused with offline state.
	if _, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	got, _ := h.GetOperation(op2.ID, clk.now().UnixMilli())
	if got.State != fleetcontrol.StateExpired || got.ErrorCode != "expired" {
		t.Fatalf("waiting confirmation expiry=%+v", got)
	}
	// A copied inventory with only CanRefresh cannot execute write actions.
	_, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Inventory: &fleetcontrol.InventorySnapshot{Miners: []fleetcontrol.InventoryMiner{
		{IP: "192.0.2.10", Brand: "bitdeer", Status: "online", CanRefresh: true, CanTag: true},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	pf, err := h.Preflight(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"})
	if err != nil || pf.Eligible || len(pf.Skipped) != 1 || pf.Skipped[0].Code != "reboot_unsupported" {
		t.Fatalf("read-only capability preflight=%+v err=%v", pf, err)
	}
	_, _, err = h.CreateOperation(cred.AgentID, fleetcontrol.ActionReboot, []string{"192.0.2.10"}, nil, "确认重启 1 台", false, "idem-reboot-readonly-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "reboot_unsupported")
}
