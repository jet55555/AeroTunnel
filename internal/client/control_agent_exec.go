package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"sort"
	"time"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
)

func (a *ControlAgent) buildInventorySnapshot() *fleetcontrol.InventorySnapshot {
	snap := &fleetcontrol.InventorySnapshot{CapturedAtTs: time.Now().UnixMilli()}
	if a == nil || a.fleet == nil {
		snap.Miners = []fleetcontrol.InventoryMiner{}
		return snap
	}
	allowNetwork := false
	if a.engine != nil && a.engine.cfg != nil {
		a.engine.cfg.RLock()
		allowNetwork = a.engine.cfg.AllowRemoteNetwork
		a.engine.cfg.RUnlock()
	}
	state := a.fleet.Snapshot()
	limit := len(state.Miners)
	if limit > fleetcontrol.MaxInventoryItems {
		limit = fleetcontrol.MaxInventoryItems
	}
	snap.Miners = make([]fleetcontrol.InventoryMiner, 0, limit)
	for i := 0; i < limit; i++ {
		m := state.Miners[i]
		if net.ParseIP(m.IP) == nil {
			continue
		}
		// Explicit allowlist: never include pool passwords, raw vendor bytes,
		// local credentials, network credentials or local logs. The sanitized
		// primary pool URL/worker template and last observed network summary
		// are only used for admin-side default suggestions and are never put
		// into audit logs or operation params previews.
		coin := inventoryCoinForMiner(m)
		snap.Miners = append(snap.Miners, fleetcontrol.InventoryMiner{
			IP: m.IP, MAC: m.MAC, Brand: m.Brand, Model: m.Model, Firmware: m.Firmware,
			Status: m.Status, HashrateGHS: m.HashrateGHS, HashrateAvgGHS: m.HashrateAvgGHS, RatedHashGHS: m.RatedHashGHS,
			ChainsTotal: m.ChainsTotal, ChainsAlive: m.ChainsAlive,
			PowerWatts: m.PowerWatts, PowerMode: m.PowerMode, TempChipMax: m.TempChipMax,
			TempChipAvg: m.TempChipAvg, TempBoardMax: m.TempBoardMax,
			UptimeSec: m.UptimeSec, Tag: m.Tag, Coin: coin,
			WorkerIPMismatch: m.WorkerIPMismatch,
			Pool:             inventoryPoolForMiner(m, coin), Network: inventoryNetworkForMiner(m),
			CanWrite: m.CanWrite, CanRefresh: true,
			CanBlink: m.CanWrite, CanPowerMode: m.CanWrite, CanReboot: m.CanWrite,
			CanSetPools: m.CanWrite, CanTag: true,
			CanSetNetwork: func() bool {
				caps := miner.NetworkCapabilitiesForBrand(m.Brand)
				return allowNetwork && (caps.StaticIP || caps.DHCP)
			}(),
			UpdatedAtTs: m.UpdatedAtTs, LastSuccessTs: m.LastSuccessTs,
		})
	}
	sort.SliceStable(snap.Miners, func(i, j int) bool { return snap.Miners[i].IP < snap.Miners[j].IP })
	return snap
}

func controlInventoryDigest(snap *fleetcontrol.InventorySnapshot) string {
	if snap == nil {
		return ""
	}
	raw, _ := json.Marshal(snap.Miners)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (a *ControlAgent) localBlockReason(targets []string) (string, string) {
	if a == nil || a.fleet == nil {
		return "executor_unavailable", "站点本地矿机执行器不可用"
	}
	if !a.isEnabled() {
		return "local_paused", "站点已暂停远程群控，未开始执行"
	}
	st := a.fleet.Snapshot()
	if st.ActiveJob != nil && st.ActiveJob.Running {
		return "local_job_active", "站点本地已有批量任务在执行"
	}
	if st.Scan.Running {
		return "local_scan_active", "站点正在扫描局域网网段"
	}
	return "", ""
}

func (a *ControlAgent) putReceipt(receipt *controlReceipt) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := cloneControlReceipt(receipt)
	a.receipts[cp.OperationID] = cp
	if err := saveControlAgentState(a.statePath, a.receipts); err != nil {
		return err
	}
	return nil
}

func (a *ControlAgent) finishReceipt(id, state string, results []fleetcontrol.OperationResult, now int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.receipts[id]
	if r == nil {
		return errors.New("本地执行回执缺失")
	}
	r.Phase = "done"
	r.ResultState = state
	r.Results = append([]fleetcontrol.OperationResult(nil), results...)
	r.FinishedAtTs = now
	if err := saveControlAgentState(a.statePath, a.receipts); err != nil {
		return err
	}
	return nil
}

func (a *ControlAgent) finishInterrupted(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.receipts[id]
	if r == nil {
		return nil
	}
	r.Phase = "done"
	r.ResultState = fleetcontrol.StateInterrupted
	r.Results = nil
	r.FinishedAtTs = time.Now().UnixMilli()
	return saveControlAgentState(a.statePath, a.receipts)
}

func (a *ControlAgent) reportReceipt(ctx context.Context, id string) error {
	a.mu.Lock()
	r := cloneControlReceipt(a.receipts[id])
	a.mu.Unlock()
	if r == nil || r.Phase != "done" {
		return errors.New("本地没有可上报的终态回执")
	}
	req := fleetcontrol.SyncRequest{Updates: []fleetcontrol.OperationUpdate{{
		ID: id, State: r.ResultState, Results: append([]fleetcontrol.OperationResult(nil), r.Results...),
	}}}
	reply, err := a.exchangeControl(ctx, fleetcontrol.TypeSync, req, nil)
	if err != nil {
		return err
	}
	var sr fleetcontrol.SyncReply
	if err := json.Unmarshal(reply.Payload, &sr); err != nil {
		return errors.New("解析服务端结果确认失败")
	}
	return a.clearAccepted(sr.Accepted)
}

func skippedResults(targets []string, code, message string) []fleetcontrol.OperationResult {
	out := make([]fleetcontrol.OperationResult, 0, len(targets))
	for _, ip := range targets {
		out = append(out, fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: code, Message: message})
	}
	return out
}

func (a *ControlAgent) handleDispatch(ctx context.Context, op fleetcontrol.OperationDispatch) error {
	if !fleetcontrol.ValidOperationID(op.ID) {
		return errors.New("服务端下发了无效任务 ID")
	}
	a.mu.Lock()
	existing := cloneControlReceipt(a.receipts[op.ID])
	a.mu.Unlock()
	if existing != nil {
		if existing.Phase == "done" {
			// The ACK may have been lost: never execute a second time.
			return a.reportReceipt(ctx, op.ID)
		}
		return errors.New("本地已有运行中的同任务回执，拒绝重复执行")
	}
	if !controlActionSupported(op.Action) {
		targets := append([]string(nil), op.Targets...)
		now := time.Now().UnixMilli()
		r := &controlReceipt{
			OperationID: op.ID, Phase: "done", ResultState: fleetcontrol.StateFailed,
			Results:     skippedResults(targets, "unsupported_action", "当前客户端不支持该群控动作"),
			StartedAtTs: now, FinishedAtTs: now,
		}
		if err := a.putReceipt(r); err != nil {
			return err
		}
		return a.reportReceipt(ctx, op.ID)
	}
	var targets []string
	if op.Action == fleetcontrol.ActionScan {
		targets = []string{}
	} else {
		var err error
		targets, err = fleetcontrol.NormalizeTargets(op.Targets)
		if err != nil {
			now := time.Now().UnixMilli()
			r := &controlReceipt{
				OperationID: op.ID, Phase: "done", ResultState: fleetcontrol.StateFailed,
				Results:     skippedResults(op.Targets, "invalid_targets", "任务目标无效，未执行"),
				StartedAtTs: now, FinishedAtTs: now,
			}
			if err := a.putReceipt(r); err != nil {
				return err
			}
			return a.reportReceipt(ctx, op.ID)
		}
	}
	started := time.Now().UnixMilli()
	if err := a.putReceipt(&controlReceipt{
		OperationID: op.ID, Phase: "running", StartedAtTs: started,
	}); err != nil {
		return err
	}
	// Persist running before execution, then tell the server before starting
	// any miner I/O. If this ack fails we do not execute: the receipt becomes
	// interrupted and is never blindly retried.
	if _, err := a.exchangeControl(ctx, fleetcontrol.TypeSync, fleetcontrol.SyncRequest{
		Updates: []fleetcontrol.OperationUpdate{{ID: op.ID, State: fleetcontrol.StateRunning}},
	}, nil); err != nil {
		_ = a.finishInterrupted(op.ID)
		return err
	}
	if ctx.Err() != nil {
		_ = a.finishInterrupted(op.ID)
		return ctx.Err()
	}
	if code, message := a.localBlockReason(targets); code != "" {
		results := skippedResults(targets, code, message)
		if err := a.finishReceipt(op.ID, fleetcontrol.StateFailed, results, time.Now().UnixMilli()); err != nil {
			return err
		}
		return a.reportReceipt(ctx, op.ID)
	}
	if op.Action != fleetcontrol.ActionRefresh {
		switch op.Action {
		case fleetcontrol.ActionTag:
			return a.executeTagAction(ctx, op, targets)
		case fleetcontrol.ActionSetPools:
			return a.executePoolsAction(ctx, op, targets)
		case fleetcontrol.ActionSetNetwork:
			return a.executeNetworkAction(ctx, op, targets)
		case fleetcontrol.ActionScan:
			return a.executeScanAction(ctx, op)
		case fleetcontrol.ActionDiag:
			return a.executeDiagAction(ctx, op, targets)
		default:
			return a.executeBatchAction(ctx, op, targets)
		}
	}

	// Recheck local inventory at execution time; the server preflight is only
	// advisory and the client remains the final authority on target existence.
	state := a.fleet.Snapshot()
	known := make(map[string]bool, len(state.Miners))
	for _, m := range state.Miners {
		known[m.IP] = true
	}
	eligible := make([]string, 0, len(targets))
	resultByIP := make(map[string]fleetcontrol.OperationResult, len(targets))
	for _, ip := range targets {
		if !known[ip] {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "target_missing", Message: "执行前目标已不在本地台账"}
			continue
		}
		eligible = append(eligible, ip)
	}
	if len(eligible) > 0 {
		rawResults := a.fleet.RefreshIPsDetailed(eligible)
		for _, rr := range rawResults {
			res := fleetcontrol.OperationResult{IP: rr.IP}
			switch {
			case rr.OK:
				res.Status = fleetcontrol.ResultOK
			case rr.Skipped:
				res.Status = fleetcontrol.ResultSkipped
				res.Code = "target_missing"
				res.Message = "目标已不在本地台账"
			default:
				res.Status = fleetcontrol.ResultFailed
				res.Code = "refresh_failed"
				// Do not forward raw driver/HTTP errors: they are not needed for
				// the control plane and could echo local addresses or payloads.
				res.Message = "刷新读取失败，请查看站点本地日志"
			}
			resultByIP[rr.IP] = res
		}
	}
	final := make([]fleetcontrol.OperationResult, 0, len(targets))
	for _, ip := range targets {
		if r, ok := resultByIP[ip]; ok {
			final = append(final, r)
		} else {
			final = append(final, fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "missing_result", Message: "客户端未返回该目标结果"})
		}
	}
	_, terminal, finalized, err := fleetcontrol.SummarizeResults(targets, final)
	if err != nil {
		return err
	}
	if err := a.finishReceipt(op.ID, terminal, finalized, time.Now().UnixMilli()); err != nil {
		return err
	}
	return a.reportReceipt(ctx, op.ID)
}
