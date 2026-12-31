package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"aerotunnel/internal/gpucontrol"
)

func gpuTargetResult(t gpucontrol.Target, status, code, message string) gpucontrol.OperationResult {
	return gpucontrol.OperationResult{
		TargetKey: t.Key(),
		HostID:    t.HostID,
		MinerID:   t.MinerID,
		DeviceID:  t.DeviceID,
		Status:    status,
		Code:      gpucontrol.CleanText(code, 48),
		Message:   gpucontrol.CleanText(message, 160),
	}
}

func gpuFailureResults(targets []gpucontrol.Target, code, message string) []gpucontrol.OperationResult {
	out := make([]gpucontrol.OperationResult, 0, len(targets))
	for _, t := range targets {
		out = append(out, gpuTargetResult(t, gpucontrol.ResultFailed, code, message))
	}
	return out
}

func (g *GPUGateway) finishReceipt(opID, state string, results []gpucontrol.OperationResult) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.receipts[opID]
	if r == nil {
		return errors.New("GPU 任务回执不存在")
	}
	r.Phase = "done"
	r.ResultState = state
	r.Results = append([]gpucontrol.OperationResult(nil), results...)
	r.FinishedAtTs = g.now().Unix()
	r.PendingReport = true
	if err := saveGPUGatewayReceipts(g.stateFile, g.receipts); err != nil {
		return errors.New("保存 GPU 任务回执失败")
	}
	return nil
}

// syncUpdates exchanges a sync carrying only operation updates. On success it
// clears PendingReport on the matching terminal receipts.
func (g *GPUGateway) syncUpdates(ctx context.Context, updates []gpucontrol.OperationUpdate) error {
	g.mu.Lock()
	cred := g.cred
	g.mu.Unlock()
	if cred == nil {
		return errors.New("GPU 网关尚未纳管")
	}
	reply, err := g.exchangeControl(ctx, gpucontrol.TypeSync, gpucontrol.SyncRequest{AgentVersion: g.version, Updates: updates}, cred)
	if err != nil {
		return err
	}
	var sr gpucontrol.SyncReply
	if err := json.Unmarshal(reply.Payload, &sr); err != nil {
		return errors.New("解析 GPU 同步响应失败")
	}
	if !sr.Accepted {
		return errors.New("GPU 控制服务端未接受任务回执")
	}
	g.mu.Lock()
	changed := false
	for _, u := range updates {
		if r := g.receipts[u.ID]; r != nil && r.Phase == "done" && r.PendingReport && r.ResultState == u.State {
			r.PendingReport = false
			changed = true
		}
	}
	if changed {
		if err := saveGPUGatewayReceipts(g.stateFile, g.receipts); err != nil {
			g.lastErr = "保存 GPU 网关回执失败"
		}
	}
	g.mu.Unlock()
	return nil
}

func (g *GPUGateway) handleDispatch(ctx context.Context, op gpucontrol.OperationDispatch) error {
	if !gpucontrol.ValidOperationID(op.ID) {
		return errors.New("GPU 任务 ID 无效")
	}
	if !gpucontrol.IsAllowedAction(op.Action) {
		return errors.New("GPU 任务动作不受支持")
	}
	targets, err := gpucontrol.NormalizeTargets(op.Action, op.Targets)
	if err != nil {
		return fmt.Errorf("GPU 任务目标无效: %w", err)
	}
	resolvedParams, err := gpucontrol.ResolveOperationParams(op.Action, op.Params)
	if err != nil {
		return fmt.Errorf("GPU 任务参数无效: %w", err)
	}
	op.Params = resolvedParams
	if err := gpucontrol.ValidateParams(op.Action, op.Params); err != nil {
		return fmt.Errorf("GPU 任务参数无效: %w", err)
	}

	g.mu.Lock()
	if existing := g.receipts[op.ID]; existing != nil {
		if existing.Phase == "done" {
			existing.PendingReport = true
			_ = saveGPUGatewayReceipts(g.stateFile, g.receipts)
			g.mu.Unlock()
			return nil
		}
		g.mu.Unlock()
		return errors.New("GPU 任务正在执行中")
	}
	g.receipts[op.ID] = &gpuGatewayReceipt{OperationID: op.ID, Phase: "running", StartedAtTs: g.now().Unix()}
	if err := saveGPUGatewayReceipts(g.stateFile, g.receipts); err != nil {
		delete(g.receipts, op.ID)
		g.mu.Unlock()
		return errors.New("保存 GPU 任务回执失败")
	}
	g.mu.Unlock()

	// ACK running before any side effect. If this fails, the operation is not
	// executed and is recorded as interrupted.
	if err := g.syncUpdates(ctx, []gpucontrol.OperationUpdate{{ID: op.ID, State: gpucontrol.StateRunning}}); err != nil {
		_ = g.finishReceipt(op.ID, gpucontrol.StateInterrupted, nil)
		return err
	}
	results := g.executeOperation(ctx, op, targets)
	_, state, sumErr := gpucontrol.SummarizeResults(targets, results)
	if sumErr != nil {
		state = gpucontrol.StateFailed
		if len(targets) > 0 {
			results = gpuFailureResults(targets, "invalid_result", "执行端返回的结果无效")
		} else {
			results = []gpucontrol.OperationResult{gpuTargetResult(gpucontrol.Target{}, gpucontrol.ResultFailed, "invalid_result", "执行端返回的结果无效")}
		}
	}
	if err := g.finishReceipt(op.ID, state, results); err != nil {
		return err
	}
	if err := g.syncUpdates(ctx, []gpucontrol.OperationUpdate{{ID: op.ID, State: state, Results: results}}); err != nil {
		// Receipt remains PendingReport and will be retried on the next sync.
		return err
	}
	return nil
}

func (g *GPUGateway) hostByID(hostID string) (gpuHostEntry, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, h := range g.hosts {
		if h.HostID == hostID {
			return h, true
		}
	}
	return gpuHostEntry{}, false
}

func (g *GPUGateway) allHosts() []gpuHostEntry {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]gpuHostEntry(nil), g.hosts...)
}

func mapLANResult(t gpucontrol.Target, resp gpucontrol.LANResponse, err error) gpucontrol.OperationResult {
	if err != nil {
		return gpuTargetResult(t, gpucontrol.ResultFailed, "lan_error", err.Error())
	}
	if !resp.OK {
		code := gpucontrol.CleanText(resp.ErrorCode, 48)
		if code == "" {
			code = "rejected"
		}
		return gpuTargetResult(t, gpucontrol.ResultFailed, code, resp.Error)
	}
	if resp.Result == nil {
		return gpuTargetResult(t, gpucontrol.ResultOK, "ok", "")
	}
	status := resp.Result.Status
	if status != gpucontrol.ResultOK && status != gpucontrol.ResultFailed && status != gpucontrol.ResultSkipped {
		return gpuTargetResult(t, gpucontrol.ResultFailed, "invalid_result", "GPU Agent 返回的结果状态无效")
	}
	return gpuTargetResult(t, status, resp.Result.Code, resp.Result.Message)
}

func (g *GPUGateway) executeOperation(ctx context.Context, op gpucontrol.OperationDispatch, targets []gpucontrol.Target) []gpucontrol.OperationResult {
	switch op.Action {
	case gpucontrol.ActionRefresh:
		return g.executeRefresh(ctx, targets)
	case gpucontrol.ActionTuneReset:
		if len(targets) == 0 {
			return g.executeResetAllHosts(ctx)
		}
	}
	results := make([]gpucontrol.OperationResult, 0, len(targets))
	for _, t := range targets {
		results = append(results, g.executeTarget(ctx, op, t))
	}
	return results
}

type GPULocalActionRequest struct {
	Action          string                     `json:"action"`
	Targets         []gpucontrol.Target        `json:"targets,omitempty"`
	Params          gpucontrol.OperationParams `json:"params"`
	AcknowledgeRisk bool                       `json:"acknowledge_risk,omitempty"`
}

type GPULocalActionReport struct {
	Action  string                       `json:"action"`
	State   string                       `json:"state"`
	Summary gpucontrol.OperationSummary  `json:"summary"`
	Results []gpucontrol.OperationResult `json:"results"`
}

// ExecuteLocalAction runs a GPU control action directly from the authenticated
// local client console over the existing HMAC+AES-GCM LAN channel.
func (g *GPUGateway) ExecuteLocalAction(ctx context.Context, req GPULocalActionRequest) (GPULocalActionReport, error) {
	var rep GPULocalActionReport
	if !gpucontrol.IsAllowedAction(req.Action) {
		return rep, errors.New("不支持的 GPU 动作")
	}
	if gpucontrol.RequiresRiskAck(req.Action) && !req.AcknowledgeRisk {
		return rep, errors.New("该高风险动作需要确认风险（acknowledge_risk）")
	}
	targets, err := gpucontrol.NormalizeTargets(req.Action, req.Targets)
	if err != nil {
		return rep, fmt.Errorf("GPU 动作目标无效: %w", err)
	}
	resolvedParams, err := gpucontrol.ResolveOperationParams(req.Action, req.Params)
	if err != nil {
		return rep, fmt.Errorf("GPU 动作参数无效: %w", err)
	}
	if err := gpucontrol.ValidateParams(req.Action, resolvedParams); err != nil {
		return rep, fmt.Errorf("GPU 动作参数无效: %w", err)
	}
	g.opMu.Lock()
	op := gpucontrol.OperationDispatch{
		Action:  req.Action,
		Targets: targets,
		Params:  resolvedParams,
	}
	results := g.executeOperation(ctx, op, targets)
	g.opMu.Unlock()

	sum, state, sumErr := gpucontrol.SummarizeResults(targets, results)
	if sumErr != nil {
		state = gpucontrol.StateFailed
	}
	// Best-effort telemetry refresh so the UI sees the updated host/miner state.
	g.RefreshHosts(ctx)
	return GPULocalActionReport{
		Action:  req.Action,
		State:   state,
		Summary: sum,
		Results: results,
	}, nil
}

func (g *GPUGateway) executeRefresh(ctx context.Context, targets []gpucontrol.Target) []gpucontrol.OperationResult {
	if len(targets) == 0 {
		hosts := g.allHosts()
		if len(hosts) == 0 {
			return []gpucontrol.OperationResult{gpuTargetResult(gpucontrol.Target{}, gpucontrol.ResultFailed, "no_hosts", "站点未配对任何 GPU 主机")}
		}
		for _, h := range hosts {
			targets = append(targets, gpucontrol.Target{HostID: h.HostID})
		}
	}
	results := make([]gpucontrol.OperationResult, 0, len(targets))
	for _, t := range targets {
		host, ok := g.hostByID(t.HostID)
		if !ok {
			results = append(results, gpuTargetResult(t, gpucontrol.ResultFailed, "host_not_found", "未配对该 GPU 主机"))
			continue
		}
		resp, err := g.lanCall(ctx, host, http.MethodGet, "/v1/hello", nil)
		if err != nil {
			g.setHostHealth(host.HostID, false, "", "unreachable")
			results = append(results, gpuTargetResult(t, gpucontrol.ResultFailed, "lan_error", err.Error()))
			continue
		}
		if !resp.OK || resp.Hello == nil || resp.Hello.HostID != host.HostID {
			g.setHostHealth(host.HostID, false, "", "identity_mismatch")
			results = append(results, gpuTargetResult(t, gpucontrol.ResultFailed, "identity_mismatch", "GPU Agent 身份校验失败"))
			continue
		}
		hostname := gpucontrol.CleanText(resp.Hello.Hostname, 64)
		g.setHostHealth(host.HostID, true, hostname, "")
		results = append(results, gpuTargetResult(t, gpucontrol.ResultOK, "refreshed", "已刷新主机信息"))
	}
	return results
}

func (g *GPUGateway) executeResetAllHosts(ctx context.Context) []gpucontrol.OperationResult {
	_, allowTuning, _, _, _ := g.cfgFlags()
	hosts := g.allHosts()
	if len(hosts) == 0 {
		return []gpucontrol.OperationResult{gpuTargetResult(gpucontrol.Target{}, gpucontrol.ResultFailed, "no_hosts", "站点未配对任何 GPU 主机")}
	}
	results := make([]gpucontrol.OperationResult, 0, len(hosts))
	for _, h := range hosts {
		t := gpucontrol.Target{HostID: h.HostID}
		if !allowTuning {
			results = append(results, gpuTargetResult(t, gpucontrol.ResultFailed, "tuning_disabled", "站点 GPU 网关未开启调参开关"))
			continue
		}
		resp, err := g.lanCall(ctx, h, http.MethodPost, "/v1/tuning/reset", []byte(`{}`))
		results = append(results, mapLANResult(t, resp, err))
	}
	return results
}

func (g *GPUGateway) executeTarget(ctx context.Context, op gpucontrol.OperationDispatch, t gpucontrol.Target) gpucontrol.OperationResult {
	host, ok := g.hostByID(t.HostID)
	if !ok {
		return gpuTargetResult(t, gpucontrol.ResultFailed, "host_not_found", "未配对该 GPU 主机")
	}
	_, allowTuning, allowHostReboot, _, _ := g.cfgFlags()
	switch op.Action {
	case gpucontrol.ActionMinerStart, gpucontrol.ActionMinerStop, gpucontrol.ActionMinerRestart:
		action := map[string]string{
			gpucontrol.ActionMinerStart: "start", gpucontrol.ActionMinerStop: "stop", gpucontrol.ActionMinerRestart: "restart",
		}[op.Action]
		resp, err := g.lanCall(ctx, host, http.MethodPost, "/v1/miners/"+t.MinerID+"/"+action, nil)
		return mapLANResult(t, resp, err)
	case gpucontrol.ActionApplyTemplate:
		tpl, ok := g.templateByID(op.Params.TemplateID)
		if !ok {
			return gpuTargetResult(t, gpucontrol.ResultFailed, "template_missing", "站点本地模板库不存在该模板")
		}
		sealed, err := gpucontrol.MarshalTemplateSealed([]byte(host.Token), tpl)
		if err != nil {
			return gpuTargetResult(t, gpucontrol.ResultFailed, "template_invalid", "模板校验或封装失败")
		}
		body, _ := json.Marshal(gpucontrol.LANTemplateApplyRequest{Sealed: sealed})
		resp, err := g.lanCall(ctx, host, http.MethodPost, "/v1/miners/"+t.MinerID+"/apply-template", body)
		return mapLANResult(t, resp, err)
	case gpucontrol.ActionHostReboot:
		if !allowHostReboot {
			return gpuTargetResult(t, gpucontrol.ResultFailed, "host_reboot_disabled", "站点 GPU 网关未开启主机重启开关")
		}
		body, _ := json.Marshal(gpucontrol.LANRebootRequest{DelaySec: op.Params.DelaySec})
		resp, err := g.lanCall(ctx, host, http.MethodPost, "/v1/host/reboot", body)
		return mapLANResult(t, resp, err)
	case gpucontrol.ActionTunePower, gpucontrol.ActionTuneFan, gpucontrol.ActionTuneClocks, gpucontrol.ActionTuneProfile:
		if !allowTuning {
			return gpuTargetResult(t, gpucontrol.ResultFailed, "tuning_disabled", "站点 GPU 网关未开启调参开关")
		}
		req := gpucontrol.TuningApplyRequest{DeviceID: t.DeviceID}
		if op.Params.Watts != nil {
			v := int64(*op.Params.Watts)
			req.PowerLimitWatts = &v
		}
		if op.Params.FanMode != "" {
			req.FanMode = op.Params.FanMode
		}
		if op.Params.FanPercent != nil {
			v := int64(*op.Params.FanPercent)
			req.FanPercent = &v
		}
		if op.Params.CoreOffsetMHz != nil {
			v := int64(*op.Params.CoreOffsetMHz)
			req.CoreOffsetMHz = &v
		}
		if op.Params.MemOffsetMHz != nil {
			v := int64(*op.Params.MemOffsetMHz)
			req.MemOffsetMHz = &v
		}
		if op.Params.CoreClockLockMHz != nil {
			v := int64(*op.Params.CoreClockLockMHz)
			req.CoreClockLockMHz = &v
		}
		if op.Params.MemClockLockMHz != nil {
			v := int64(*op.Params.MemClockLockMHz)
			req.MemClockLockMHz = &v
		}
		if err := gpucontrol.ValidateTuningApplyRequest(req); err != nil {
			return gpuTargetResult(t, gpucontrol.ResultFailed, "invalid_params", err.Error())
		}
		body, _ := json.Marshal(req)
		resp, err := g.lanCall(ctx, host, http.MethodPost, "/v1/tuning/apply", body)
		return mapLANResult(t, resp, err)
	case gpucontrol.ActionTuneReset:
		if !allowTuning {
			return gpuTargetResult(t, gpucontrol.ResultFailed, "tuning_disabled", "站点 GPU 网关未开启调参开关")
		}
		body, _ := json.Marshal(gpucontrol.TuningResetRequest{DeviceID: t.DeviceID})
		resp, err := g.lanCall(ctx, host, http.MethodPost, "/v1/tuning/reset", body)
		return mapLANResult(t, resp, err)
	default:
		return gpuTargetResult(t, gpucontrol.ResultFailed, "unsupported_action", "不支持的 GPU 动作")
	}
}
