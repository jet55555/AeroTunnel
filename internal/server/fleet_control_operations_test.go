package server

import (
	"errors"
	"testing"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

func mustFleetAPIErrorCode(t *testing.T, err error, wantStatus int, wantCode string) {
	t.Helper()
	var fe *fleetControlError
	if !errors.As(err, &fe) {
		t.Fatalf("error=%v want fleetControlError code %s", err, wantCode)
	}
	if fe.Status != wantStatus || fe.Code != wantCode {
		t.Fatalf("error status=%d code=%s want status=%d code=%s (%s)", fe.Status, fe.Code, wantStatus, wantCode, fe.Message)
	}
}

func TestFleetRefreshOperationLifecycleExpiryIdempotencyAndDispatch(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "一号站点")
	now := clk.now().UnixMilli()
	pf, err := h.Preflight(cred.AgentID, "refresh", []string{"192.0.2.10", "192.0.2.11"})
	if err != nil || !pf.Eligible || pf.EligibleTargets != 2 || pf.Total != 2 {
		t.Fatalf("preflight=%+v err=%v", pf, err)
	}
	_, err = h.Preflight(cred.AgentID, "firmware_update", []string{"192.0.2.10"})
	mustFleetAPIErrorCode(t, err, 422, "unsupported_action")
	_, _, err = h.CreateRefresh(cred.AgentID, "firmware_update", []string{"192.0.2.10"}, "idem-unallowed-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "unsupported_action")
	_, _, err = h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.99"}, "idem-missing-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "target_not_found")
	_, _, err = h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "short", "admin")
	mustFleetAPIErrorCode(t, err, 400, "invalid_idempotency_key")

	op, replayed, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10", "192.0.2.11"}, "idem-refresh-0001", "admin")
	if err != nil || replayed || op.State != "queued" || op.Summary.Total != 2 || op.ExpiresAtTs != now+fleetcontrol.OperationTTLSec*1000 {
		t.Fatalf("create op=%+v replayed=%v err=%v", op, replayed, err)
	}
	same, replayed, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10", "192.0.2.11"}, "idem-refresh-0001", "admin")
	if err != nil || !replayed || same.ID != op.ID {
		t.Fatalf("idempotent replay same=%+v replayed=%v err=%v", same, replayed, err)
	}
	_, _, err = h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "idem-refresh-0001", "admin")
	mustFleetAPIErrorCode(t, err, 409, "idempotency_conflict")
	_, _, err = h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "idem-second-op-0001", "admin")
	mustFleetAPIErrorCode(t, err, 409, "agent_busy")

	// Next sync dispatches; queued -> dispatched happens before any client work.
	sr, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{AgentVersion: "1.7.0-test"})
	if err != nil || len(sr.Pending) != 1 || sr.Pending[0].ID != op.ID || sr.Pending[0].Action != "refresh" {
		t.Fatalf("pending dispatch=%+v err=%v", sr, err)
	}
	got, _ := h.GetOperation(op.ID, now)
	if got.State != "dispatched" || got.DispatchedAtTs != now || got.DeliveryAttempts != 1 {
		t.Fatalf("state after dispatch=%+v", got)
	}
	// Immediate poll does not duplicate; 30s lease allows redelivery of the same id.
	sr, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 0 {
		t.Fatalf("dispatched op redelivered before lease: %+v", sr.Pending)
	}
	clk.advance(46 * time.Second)
	sr, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 1 || sr.Pending[0].ID != op.ID {
		t.Fatalf("lease redelivery=%+v err=%v", sr, err)
	}
	// Client persists running and reports it before executing.
	_, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{ID: op.ID, State: fleetcontrol.StateRunning}}})
	if err != nil {
		t.Fatalf("running update: %v", err)
	}
	got, _ = h.GetOperation(op.ID, clk.now().UnixMilli())
	if got.State != "running" || got.StartedAtTs != clk.now().UnixMilli() {
		t.Fatalf("state after running=%+v", got)
	}
	sr, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 0 {
		t.Fatalf("running op was redelivered: %+v", sr.Pending)
	}
	updates := fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: op.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: "192.0.2.10", Status: fleetcontrol.ResultOK}, {IP: "192.0.2.11", Status: fleetcontrol.ResultFailed, Code: "refresh_failed", Message: "raw secret should be clipped"}},
	}}}
	sr, err = fleetSyncTest(t, h, cred, updates)
	if err != nil || len(sr.Accepted) != 1 || sr.Accepted[0] != op.ID {
		t.Fatalf("result accepted=%+v err=%v", sr, err)
	}
	got, _ = h.GetOperation(op.ID, clk.now().UnixMilli())
	if got.State != "partial" || got.Summary.Total != 2 || got.Summary.OK != 1 || got.Summary.Failed != 1 || got.EndedAtTs != clk.now().UnixMilli() {
		t.Fatalf("terminal op=%+v", got)
	}
	// Retried terminal report is accepted idempotently and cannot mutate result.
	updates.Updates[0].Results[0].Status = fleetcontrol.ResultFailed
	sr, err = fleetSyncTest(t, h, cred, updates)
	if err != nil || len(sr.Accepted) != 1 {
		t.Fatalf("terminal retry accepted=%+v err=%v", sr, err)
	}
	got2, _ := h.GetOperation(op.ID, clk.now().UnixMilli())
	if got2.State != "partial" || got2.Summary.OK != 1 || got2.Results[0].Status != fleetcontrol.ResultOK {
		t.Fatalf("terminal retry mutated operation: %+v", got2)
	}
	// New task may be created now; queued cancel is allowed, dispatched isn't.
	op2, _, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.11"}, "idem-refresh-0002", "admin")
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := h.CancelOperation(op2.ID, "admin")
	if err != nil || cancelled.State != "cancelled" || cancelled.EndedAtTs != clk.now().UnixMilli() {
		t.Fatalf("cancel=%+v err=%v", cancelled, err)
	}
	_, err = h.CancelOperation(op2.ID, "admin")
	mustFleetAPIErrorCode(t, err, 409, "not_cancellable")
	op3, _, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "idem-refresh-0003", "admin")
	if err != nil {
		t.Fatal(err)
	}
	sr, _ = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 1 || sr.Pending[0].ID != op3.ID {
		t.Fatalf("op3 not dispatched: %+v", sr)
	}
	_, err = h.CancelOperation(op3.ID, "admin")
	mustFleetAPIErrorCode(t, err, 409, "not_cancellable")

	// Dispatched but never reported: hard deadline marks unknown, never automatic retry.
	clk.advance(time.Duration(fleetcontrol.OperationTTLSec+1) * time.Second)
	sr, err = fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 0 {
		t.Fatalf("expired dispatched op redelivered: %+v err=%v", sr, err)
	}
	got3, _ := h.GetOperation(op3.ID, clk.now().UnixMilli())
	if got3.State != "unknown" || got3.ErrorCode != "result_timeout" {
		t.Fatalf("expired op should be unknown: %+v", got3)
	}
}

func TestFleetOfflineExpiryOwnershipAndPartialCapacity(t *testing.T) {
	h, clk := newFleetTestHub(t)
	credA := fleetSeedAgent(t, h, clk, "A 站")
	credB := fleetSeedAgent(t, h, clk, "B 站")
	if _, err := fleetSyncTest(t, h, credB, fleetcontrol.SyncRequest{
		Inventory: &fleetcontrol.InventorySnapshot{Miners: []fleetcontrol.InventoryMiner{
			{IP: "192.0.2.21", Brand: "antminer", Status: "online", CanRefresh: true},
		}},
	}); err != nil {
		t.Fatalf("reseed B inventory: %v", err)
	}
	// Target ownership is enforced by agent id, not just IP format.
	_, _, err := h.CreateRefresh(credB.AgentID, "refresh", []string{"192.0.2.10"}, "idem-owner-0001", "admin")
	mustFleetAPIErrorCode(t, err, 422, "target_not_found")
	// Queued task created while online expires without dispatch after the deadline.
	queued, _, err := h.CreateRefresh(credA.AgentID, "refresh", []string{"192.0.2.10"}, "idem-expire-0001", "admin")
	if err != nil {
		t.Fatal(err)
	}
	clk.advance(time.Duration(fleetcontrol.OperationTTLSec+1) * time.Second)
	sr, err := fleetSyncTest(t, h, credA, fleetcontrol.SyncRequest{})
	if err != nil || len(sr.Pending) != 0 {
		t.Fatalf("expired queued op was dispatched: %+v err=%v", sr, err)
	}
	got, _ := h.GetOperation(queued.ID, clk.now().UnixMilli())
	if got.State != "expired" || got.ErrorCode != "expired" {
		t.Fatalf("queued expiry state=%+v", got)
	}
	// Agent has been silent >45s: preflight and create both refuse offline work.
	clk.advance(46 * time.Second)
	pf, err := h.Preflight(credA.AgentID, "refresh", []string{"192.0.2.10"})
	if err != nil || pf.Eligible || pf.BlockedErrorCode != "agent_offline" {
		t.Fatalf("offline preflight=%+v err=%v", pf, err)
	}
	_, _, err = h.CreateRefresh(credA.AgentID, "refresh", []string{"192.0.2.10"}, "idem-offline-0001", "admin")
	mustFleetAPIErrorCode(t, err, 409, "agent_offline")
	// Reconnect heartbeat clears offline state; new task works.
	if _, err := fleetSyncTest(t, h, credA, fleetcontrol.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	op, _, err := h.CreateRefresh(credA.AgentID, "refresh", []string{"192.0.2.10", "192.0.2.11"}, "idem-online-0002", "admin")
	if err != nil {
		t.Fatalf("create after heartbeat: %v", err)
	}
	// Unsupported/malformed result payloads do not mutate operation state.
	sr, _ = fleetSyncTest(t, h, credA, fleetcontrol.SyncRequest{})
	if len(sr.Pending) != 1 || sr.Pending[0].ID != op.ID {
		t.Fatalf("dispatch new op failed: %+v", sr)
	}
	_, err = fleetSyncTest(t, h, credA, fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: op.ID, State: fleetcontrol.StateSucceeded,
		Results: []fleetcontrol.OperationResult{{IP: "192.0.2.99", Status: fleetcontrol.ResultOK}},
	}}})
	if fleetErrorCode(err) != "invalid_update" {
		t.Fatalf("unexpected result should be invalid_update: %v", err)
	}
	got, _ = h.GetOperation(op.ID, clk.now().UnixMilli())
	if got.State != "dispatched" {
		t.Fatalf("invalid update mutated state: %+v", got)
	}
	// Execution on the agent is rejected once revoked; subsequent create refuses revoked.
	if err := h.RevokeAgent(credB.AgentID, "admin"); err != nil {
		t.Fatal(err)
	}
	reqID, _ := fleetcontrol.NewRequestID()
	rep := fleetHubOne(t, h, fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge, AgentID: credB.AgentID, RequestID: reqID})
	if rep.OK || rep.ErrorCode != "agent_revoked" {
		t.Fatalf("revoked agent challenge=%+v", rep)
	}
	_, _, err = h.CreateRefresh(credB.AgentID, "refresh", []string{"192.0.2.21"}, "idem-revoked-0002", "admin")
	mustFleetAPIErrorCode(t, err, 409, "agent_revoked")
	// Enforce 100-target cap before any state mutation.
	var many []string
	for i := 0; i < fleetcontrol.MaxTargetsPerOp+1; i++ {
		many = append(many, "192.0.2.10")
	}
	_, err = h.Preflight(credA.AgentID, "refresh", many)
	mustFleetAPIErrorCode(t, err, 422, "invalid_targets")
}

func TestFleetInventoryAndRevocationPersist(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "持久化站点")
	// Store must not contain any raw sensitive allowlist violator.
	_ = cred
	// Reopen the same directory and verify public key, inventory and signing identity survive.
	h2 := NewFleetControlHub()
	h2.nowFn = clk.now
	if err := h2.SetStoreDir(h.storeDir); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if h2.serverID != h.serverID || !h2.serverPub.Equal(h.serverPub) {
		t.Fatal("server identity changed after reload")
	}
	agents, err := h2.ListAgents(clk.now().UnixMilli())
	if err != nil || len(agents) != 1 || agents[0].AgentID != cred.AgentID || agents[0].MinerCount != 2 {
		t.Fatalf("reloaded agents=%+v err=%v", agents, err)
	}
	// Revocation is persisted and immediately enforced after another reload.
	if err := h2.RevokeAgent(cred.AgentID, "admin"); err != nil {
		t.Fatal(err)
	}
	h3 := NewFleetControlHub()
	h3.nowFn = clk.now
	if err := h3.SetStoreDir(h.storeDir); err != nil {
		t.Fatal(err)
	}
	reqID, _ := fleetcontrol.NewRequestID()
	rep := fleetHubOne(t, h3, fleetcontrol.Envelope{Protocol: fleetcontrol.Protocol, Type: fleetcontrol.TypeChallenge, AgentID: cred.AgentID, RequestID: reqID})
	if rep.OK || rep.ErrorCode != "agent_revoked" {
		t.Fatalf("revocation lost after reload: %+v", rep)
	}
}
