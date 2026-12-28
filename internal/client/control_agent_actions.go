package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
)

// controlBatchActionExecutor is implemented by *miner.Manager. It is kept as
// a narrow optional interface so Stage A synthetic ledger tests stay small and
// the remote control path can only call existing whitelisted batch actions.
type controlBatchActionExecutor interface {
	StartBatchAction(ips []string, action string) (*miner.BatchJob, error)
}

type controlActiveJobCanceller interface {
	CancelActiveJob()
}

type controlTagExecutor interface {
	SetMinerTag(ips []string, tag string) int
}

func controlActionSupported(action string) bool {
	switch action {
	case fleetcontrol.ActionRefresh, fleetcontrol.ActionBlinkOn, fleetcontrol.ActionBlinkOff,
		fleetcontrol.ActionPowerNormal, fleetcontrol.ActionPowerLow, fleetcontrol.ActionPowerSleep,
		fleetcontrol.ActionReboot, fleetcontrol.ActionTag, fleetcontrol.ActionSetPools,
		fleetcontrol.ActionSetNetwork, fleetcontrol.ActionScan, fleetcontrol.ActionDiag:
		return true
	default:
		return false
	}
}

func (a *ControlAgent) executeTagAction(ctx context.Context, op fleetcontrol.OperationDispatch, targets []string) error {
	var params struct {
		Tag string `json:"tag"`
	}
	if err := json.Unmarshal(op.Params, &params); err != nil || fleetcontrol.CleanText(params.Tag, 32) == "" {
		results := actionFailureResults(targets, "invalid_params", "标签参数无效，未修改本地台账")
		_ = a.finishReceipt(op.ID, fleetcontrol.StateFailed, results, time.Now().UnixMilli())
		return a.reportReceipt(ctx, op.ID)
	}
	tag := fleetcontrol.CleanText(params.Tag, 32)
	executor, ok := a.fleet.(controlTagExecutor)
	if !ok {
		results := actionFailureResults(targets, "executor_unavailable", "站点本地执行器不支持台账标签")
		_ = a.finishReceipt(op.ID, fleetcontrol.StateFailed, results, time.Now().UnixMilli())
		return a.reportReceipt(ctx, op.ID)
	}
	state := a.fleet.Snapshot()
	known := make(map[string]miner.MinerSnapshot, len(state.Miners))
	for _, m := range state.Miners {
		known[m.IP] = m
	}
	resultByIP := make(map[string]fleetcontrol.OperationResult, len(targets))
	eligible := make([]string, 0, len(targets))
	for _, ip := range targets {
		_, exists := known[ip]
		if !exists {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "target_missing", Message: "目标已不在本地台账"}
		} else {
			eligible = append(eligible, ip)
		}
	}
	if len(eligible) > 0 {
		_ = executor.SetMinerTag(eligible, tag)
		// SetMinerTag has no per-item error. Re-read to identify any entry that
		// disappeared between Snapshot and the update.
		after := a.fleet.Snapshot()
		present := make(map[string]bool, len(after.Miners))
		for _, m := range after.Miners {
			present[m.IP] = true
		}
		for _, ip := range eligible {
			if !present[ip] {
				resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "tag_failed", Message: "标签写入失败"}
			} else {
				resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultOK}
			}
		}
	}
	final := orderedResults(targets, resultByIP)
	_, terminal, finalized, err := fleetcontrol.SummarizeResults(targets, final)
	if err != nil {
		return err
	}
	if err := a.finishReceipt(op.ID, terminal, finalized, time.Now().UnixMilli()); err != nil {
		return err
	}
	return a.reportReceipt(ctx, op.ID)
}

func actionFailureResults(targets []string, code, message string) []fleetcontrol.OperationResult {
	out := make([]fleetcontrol.OperationResult, 0, len(targets))
	for _, ip := range targets {
		out = append(out, fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: code, Message: message})
	}
	return out
}

func (a *ControlAgent) waitBatchAction(ctx context.Context, jobID string) (*miner.BatchJob, error) {
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(5 * time.Minute)
	defer timeout.Stop()
	for {
		state := a.fleet.Snapshot()
		if state.ActiveJob != nil && state.ActiveJob.ID == jobID && !state.ActiveJob.Running {
			cp := *state.ActiveJob
			cp.Items = append([]miner.BatchJobItem(nil), state.ActiveJob.Items...)
			return &cp, nil
		}
		for i := range state.RecentJobs {
			if state.RecentJobs[i].ID == jobID {
				cp := state.RecentJobs[i]
				cp.Items = append([]miner.BatchJobItem(nil), state.RecentJobs[i].Items...)
				return &cp, nil
			}
		}
		select {
		case <-ctx.Done():
			if c, ok := a.fleet.(controlActiveJobCanceller); ok {
				c.CancelActiveJob()
			}
			return nil, ctx.Err()
		case <-timeout.C:
			if c, ok := a.fleet.(controlActiveJobCanceller); ok {
				c.CancelActiveJob()
			}
			return nil, errors.New("批量矿机动作等待超时")
		case <-ticker.C:
		}
	}
}

func batchItemToResult(ip, status string) fleetcontrol.OperationResult {
	res := fleetcontrol.OperationResult{IP: ip}
	switch status {
	case "ok":
		res.Status = fleetcontrol.ResultOK
	case "skipped":
		res.Status = fleetcontrol.ResultSkipped
		res.Code = "local_skipped"
		res.Message = "站点本地执行器跳过该目标"
	case "failed":
		res.Status = fleetcontrol.ResultFailed
		res.Code = "action_failed"
		res.Message = "矿机执行失败，请查看站点本地日志"
	default:
		res.Status = fleetcontrol.ResultFailed
		res.Code = "incomplete"
		res.Message = "批量动作结束时该目标未完成"
	}
	return res
}

// executeBatchAction maps an approved remote action onto the existing
// miner.Manager.StartBatchAction driver abstraction. It revalidates local
// capability, never forwards raw driver errors, waits for the local batch job,
// and turns its per-miner items into durable idempotent results.
func (a *ControlAgent) executeBatchAction(ctx context.Context, op fleetcontrol.OperationDispatch, targets []string) error {
	executor, ok := a.fleet.(controlBatchActionExecutor)
	if !ok {
		results := actionFailureResults(targets, "executor_unavailable", "站点本地执行器不支持批量动作")
		if err := a.finishReceipt(op.ID, fleetcontrol.StateFailed, results, time.Now().UnixMilli()); err != nil {
			return err
		}
		return a.reportReceipt(ctx, op.ID)
	}
	state := a.fleet.Snapshot()
	known := make(map[string]miner.MinerSnapshot, len(state.Miners))
	for _, m := range state.Miners {
		known[m.IP] = m
	}
	resultByIP := make(map[string]fleetcontrol.OperationResult, len(targets))
	eligible := make([]string, 0, len(targets))
	for _, ip := range targets {
		m, exists := known[ip]
		switch {
		case !exists:
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "target_missing", Message: "执行前目标已不在本地台账"}
		case !m.CanWrite:
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "not_writable", Message: "该矿机不具备写控制能力"}
		default:
			eligible = append(eligible, ip)
		}
	}
	if len(eligible) == 0 {
		final := orderedResults(targets, resultByIP)
		_, terminal, finalized, err := fleetcontrol.SummarizeResults(targets, final)
		if err != nil {
			return err
		}
		if err := a.finishReceipt(op.ID, terminal, finalized, time.Now().UnixMilli()); err != nil {
			return err
		}
		return a.reportReceipt(ctx, op.ID)
	}
	job, err := executor.StartBatchAction(eligible, op.Action)
	if err != nil || job == nil {
		for _, ip := range eligible {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "action_failed", Message: "站点本地执行器拒绝或未能启动批量动作"}
		}
		final := orderedResults(targets, resultByIP)
		_, terminal, finalized, sumErr := fleetcontrol.SummarizeResults(targets, final)
		if sumErr != nil {
			return sumErr
		}
		if err := a.finishReceipt(op.ID, terminal, finalized, time.Now().UnixMilli()); err != nil {
			return err
		}
		return a.reportReceipt(ctx, op.ID)
	}
	finished, waitErr := a.waitBatchAction(ctx, job.ID)
	if waitErr != nil {
		_ = a.finishInterrupted(op.ID)
		return waitErr
	}
	for _, item := range finished.Items {
		if _, isTarget := resultByIP[item.IP]; isTarget {
			continue
		}
		if _, isEligible := resultByIP[item.IP]; isEligible {
			continue
		}
		for _, ip := range eligible {
			if ip == item.IP {
				resultByIP[ip] = batchItemToResult(item.IP, item.Status)
				break
			}
		}
	}
	for _, ip := range eligible {
		if _, exists := resultByIP[ip]; !exists {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "missing_result", Message: "批量任务未返回该目标结果"}
		}
	}
	final := orderedResults(targets, resultByIP)
	_, terminal, finalized, err := fleetcontrol.SummarizeResults(targets, final)
	if err != nil {
		return err
	}
	if err := a.finishReceipt(op.ID, terminal, finalized, time.Now().UnixMilli()); err != nil {
		return err
	}
	return a.reportReceipt(ctx, op.ID)
}

func orderedResults(targets []string, byIP map[string]fleetcontrol.OperationResult) []fleetcontrol.OperationResult {
	out := make([]fleetcontrol.OperationResult, 0, len(targets))
	for _, ip := range targets {
		if r, ok := byIP[ip]; ok {
			out = append(out, r)
		} else {
			out = append(out, fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "missing_result", Message: fmt.Sprintf("缺少目标 %s 的结果", ip)})
		}
	}
	return out
}
