package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/miner"
)

type controlBatchPoolsExecutor interface {
	StartBatchPools(ips []string, pools []miner.BatchPoolTarget) (*miner.BatchJob, error)
}

type controlBatchNetworkExecutor interface {
	StartBatchNetwork(ips []string, cfg miner.NetworkConfig, targets map[string]string) (*miner.BatchJob, error)
}

type controlScanExecutor interface {
	StartScan(subnets []string) (miner.ScanStatus, error)
}

type controlDiagnosticExecutor interface {
	BuildDiagnosticBundle(ctx context.Context, ip, symptom, clientVersion string) ([]byte, error)
}

func (a *ControlAgent) finishOperationResults(ctx context.Context, opID string, targets []string, results []fleetcontrol.OperationResult) error {
	sum, terminal, final, err := fleetcontrol.SummarizeResults(targets, results)
	if err != nil {
		return err
	}
	_ = sum
	if err := a.finishReceipt(opID, terminal, final, time.Now().UnixMilli()); err != nil {
		return err
	}
	return a.reportReceipt(ctx, opID)
}

func (a *ControlAgent) finishUniformFailure(ctx context.Context, opID string, targets []string, status, code, message string) error {
	results := make([]fleetcontrol.OperationResult, 0, len(targets))
	for _, ip := range targets {
		results = append(results, fleetcontrol.OperationResult{IP: ip, Status: status, Code: code, Message: message})
	}
	return a.finishOperationResults(ctx, opID, targets, results)
}

// waitAndReportBatch centralises the batch job result mapping for Stage C
// actions. Preskipped targets in resultByIP are retained unchanged.
func (a *ControlAgent) waitAndReportBatch(ctx context.Context, opID string, targets []string, resultByIP map[string]fleetcontrol.OperationResult, job *miner.BatchJob, startErr error) error {
	if startErr != nil || job == nil {
		for _, ip := range targets {
			if _, exists := resultByIP[ip]; !exists {
				resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "action_failed", Message: "站点本地执行器拒绝或未能启动批量动作"}
			}
		}
	} else {
		finished, waitErr := a.waitBatchAction(ctx, job.ID)
		if waitErr != nil {
			_ = a.finishInterrupted(opID)
			return waitErr
		}
		for _, item := range finished.Items {
			if _, exists := resultByIP[item.IP]; exists {
				continue
			}
			for _, ip := range targets {
				if ip == item.IP {
					resultByIP[ip] = batchItemToResult(item.IP, item.Status)
					break
				}
			}
		}
		for _, ip := range targets {
			if _, exists := resultByIP[ip]; !exists {
				resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultFailed, Code: "missing_result", Message: "批量任务未返回该目标结果"}
			}
		}
	}
	return a.finishOperationResults(ctx, opID, targets, orderedResults(targets, resultByIP))
}

func (a *ControlAgent) poolTemplateForExecution(id string) *fleetcontrol.PoolTemplate {
	id = strings.TrimSpace(id)
	for _, tpl := range a.poolTemplateSnapshot() {
		if tpl.ID == id {
			return tpl
		}
	}
	return nil
}

func (a *ControlAgent) executePoolsAction(ctx context.Context, op fleetcontrol.OperationDispatch, targets []string) error {
	var req fleetcontrol.SetPoolsParams
	if err := json.Unmarshal(op.Params, &req); err != nil {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "invalid_params", "矿池任务参数无效，未执行")
	}
	var slots []fleetcontrol.PoolSlot
	if strings.TrimSpace(req.TemplateID) != "" {
		tpl := a.poolTemplateForExecution(req.TemplateID)
		if tpl == nil {
			return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultSkipped, "template_missing", "站点本地不存在该矿池模板")
		}
		slots = tpl.Pools
	} else {
		slots = req.Pools
	}
	if len(slots) == 0 || len(slots) > 3 {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "invalid_params", "矿池槽位数量无效，未执行")
	}
	batchPools := make([]miner.BatchPoolTarget, 0, len(slots))
	for _, p := range slots {
		batchPools = append(batchPools, miner.BatchPoolTarget{URL: p.URL, UserTemplate: p.UserTemplate, Pass: p.Pass, KeepIfEmpty: p.KeepIfEmpty})
	}
	executor, ok := a.fleet.(controlBatchPoolsExecutor)
	if !ok {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "executor_unavailable", "站点本地执行器不支持批量修改矿池")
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
		if !exists {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "target_missing", Message: "执行前目标已不在本地台账"}
		} else if !m.CanWrite {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "not_writable", Message: "该矿机不具备写控制能力"}
		} else {
			eligible = append(eligible, ip)
		}
	}
	if len(eligible) == 0 {
		return a.finishOperationResults(ctx, op.ID, targets, orderedResults(targets, resultByIP))
	}
	job, startErr := executor.StartBatchPools(eligible, batchPools)
	return a.waitAndReportBatch(ctx, op.ID, targets, resultByIP, job, startErr)
}

func (a *ControlAgent) executeNetworkAction(ctx context.Context, op fleetcontrol.OperationDispatch, targets []string) error {
	allowed := false
	if a.engine != nil && a.engine.cfg != nil {
		a.engine.cfg.RLock()
		allowed = a.engine.cfg.AllowRemoteNetwork
		a.engine.cfg.RUnlock()
	}
	if !allowed {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultSkipped, "network_control_disabled", "站点本地未启用远程网络配置开关")
	}
	var req fleetcontrol.NetworkParams
	if err := json.Unmarshal(op.Params, &req); err != nil {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "invalid_params", "网络任务参数无效，未执行")
	}
	executor, ok := a.fleet.(controlBatchNetworkExecutor)
	if !ok {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "executor_unavailable", "站点本地执行器不支持批量网络配置")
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
		caps := miner.NetworkCapabilitiesForBrand(m.Brand)
		supported := caps.StaticIP || caps.DHCP
		if req.Mode == miner.IPModeStatic {
			supported = caps.StaticIP
		} else if req.Mode == miner.IPModeDHCP {
			supported = caps.DHCP
		}
		if !exists {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "target_missing", Message: "执行前目标已不在本地台账"}
		} else if !m.CanWrite || !supported {
			resultByIP[ip] = fleetcontrol.OperationResult{IP: ip, Status: fleetcontrol.ResultSkipped, Code: "network_unsupported", Message: "该品牌/固件未验证支持所选网络配置"}
		} else {
			eligible = append(eligible, ip)
		}
	}
	if len(eligible) == 0 {
		return a.finishOperationResults(ctx, op.ID, targets, orderedResults(targets, resultByIP))
	}
	cfg := miner.NetworkConfig{Mode: req.Mode, Netmask: req.Netmask, Gateway: req.Gateway, Hostname: req.Hostname, DNS: req.DNS}
	job, startErr := executor.StartBatchNetwork(eligible, cfg, req.TargetIPs)
	return a.waitAndReportBatch(ctx, op.ID, targets, resultByIP, job, startErr)
}

func (a *ControlAgent) finishScanReceipt(ctx context.Context, opID, status, code, message string) error {
	results := []fleetcontrol.OperationResult{{IP: "scan", Status: status, Code: code, Message: fleetcontrol.CleanText(message, fleetcontrol.MaxTextRunes)}}
	sum := fleetcontrol.OperationSummary{Total: 1}
	state := fleetcontrol.StateFailed
	switch status {
	case fleetcontrol.ResultOK:
		sum.OK = 1
		state = fleetcontrol.StateSucceeded
	case fleetcontrol.ResultSkipped:
		sum.Skipped = 1
	default:
		sum.Failed = 1
	}
	if err := a.finishReceipt(opID, state, results, time.Now().UnixMilli()); err != nil {
		return err
	}
	_ = sum
	return a.reportReceipt(ctx, opID)
}

func (a *ControlAgent) executeScanAction(ctx context.Context, op fleetcontrol.OperationDispatch) error {
	var req fleetcontrol.ScanParams
	if err := json.Unmarshal(op.Params, &req); err != nil || len(req.Subnets) == 0 {
		return a.finishScanReceipt(ctx, op.ID, fleetcontrol.ResultFailed, "invalid_params", "扫描网段参数无效，未执行")
	}
	executor, ok := a.fleet.(controlScanExecutor)
	if !ok {
		return a.finishScanReceipt(ctx, op.ID, fleetcontrol.ResultFailed, "executor_unavailable", "站点本地执行器不支持网段扫描")
	}
	started, err := executor.StartScan(req.Subnets)
	if err != nil {
		return a.finishScanReceipt(ctx, op.ID, fleetcontrol.ResultFailed, "scan_failed", "站点本地扫描器拒绝启动，请查看本地日志")
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(10 * time.Minute)
	defer timeout.Stop()
	for {
		st := a.fleet.Snapshot().Scan
		if !st.Running && st.EndedAtTs != 0 && st.EndedAtTs >= started.StartedAtTs {
			if st.LastError != "" {
				return a.finishScanReceipt(ctx, op.ID, fleetcontrol.ResultFailed, "scan_failed", fmt.Sprintf("扫描结束但存在错误：已扫描 %d/%d，发现 %d 台，请查看站点本地日志", st.ScannedIPs, st.TotalIPs, st.FoundCount))
			}
			return a.finishScanReceipt(ctx, op.ID, fleetcontrol.ResultOK, "scan_complete", fmt.Sprintf("扫描完成：%d/%d 个 IP，发现 %d 台矿机", st.ScannedIPs, st.TotalIPs, st.FoundCount))
		}
		select {
		case <-ctx.Done():
			_ = a.finishInterrupted(op.ID)
			return ctx.Err()
		case <-timeout.C:
			_ = a.finishInterrupted(op.ID)
			return errors.New("网段扫描等待超时")
		case <-ticker.C:
		}
	}
}

func (a *ControlAgent) executeDiagAction(ctx context.Context, op fleetcontrol.OperationDispatch, targets []string) error {
	if len(targets) != 1 {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "invalid_targets", "诊断包任务一次只能选择一个目标")
	}
	var req fleetcontrol.DiagParams
	if err := json.Unmarshal(op.Params, &req); err != nil {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "invalid_params", "诊断参数无效，未执行")
	}
	executor, ok := a.fleet.(controlDiagnosticExecutor)
	if !ok {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "executor_unavailable", "站点本地执行器不支持诊断包")
	}
	state := a.fleet.Snapshot()
	known := false
	for _, m := range state.Miners {
		if m.IP == targets[0] {
			known = true
			break
		}
	}
	if !known {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultSkipped, "target_missing", "诊断目标已不在本地台账")
	}
	bctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	bundle, err := executor.BuildDiagnosticBundle(bctx, targets[0], req.Symptom, a.version)
	cancel()
	if err != nil {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "diag_failed", "诊断包生成失败，请查看站点本地日志")
	}
	if len(bundle) == 0 || len(bundle) > 16<<20 {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "diag_failed", "诊断包为空或超过站点限制")
	}
	dir := filepath.Join(filepath.Dir(a.statePath), "control-artifacts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "diag_failed", "站点本机无法保存诊断包")
	}
	name := fmt.Sprintf("diag-%s-%s.zip", op.ID, strings.ReplaceAll(targets[0], ":", "_"))
	if err := os.WriteFile(filepath.Join(dir, name), bundle, 0o600); err != nil {
		return a.finishUniformFailure(ctx, op.ID, targets, fleetcontrol.ResultFailed, "diag_failed", "站点本机无法保存诊断包")
	}
	res := []fleetcontrol.OperationResult{{IP: targets[0], Status: fleetcontrol.ResultOK, Code: "diag_ready", Message: fmt.Sprintf("诊断包已在站点本机生成（%d 字节）", len(bundle))}}
	return a.finishOperationResults(ctx, op.ID, targets, res)
}
