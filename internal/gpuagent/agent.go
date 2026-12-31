package gpuagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/gpucontrol"
)

const (
	MaxLANBody         = 1 << 20
	defaultVerifyDelay = 150 * time.Millisecond
)

// Options allows tests to inject fake command runners, process managers,
// system info, miner API clients and tuning backends. Nothing in tests touches
// real GPU tools, miner binaries or the shutdown command.
type Options struct {
	Runner      CommandRunner
	Processes   ProcessManager
	System      SystemInfoProvider
	Backends    []TuningBackend
	APIFor      func(MinerConfig, time.Duration) MinerAPI
	Now         func() time.Time
	VerifyDelay time.Duration
	Logf        func(format string, args ...any)
}

type Agent struct {
	cfg         AgentConfig
	version     string
	state       *stateStore
	hostID      string
	runner      CommandRunner
	procs       ProcessManager
	system      SystemInfoProvider
	backends    []TuningBackend
	apiFor      func(MinerConfig, time.Duration) MinerAPI
	now         func() time.Time
	verifyDelay time.Duration
	logf        func(string, ...any)
	nonces      *gpucontrol.NonceCache
	rebootMu    sync.Mutex
}

func NewAgent(cfg AgentConfig, stateDir, version string, opts Options) (*Agent, error) {
	if err := NormalizeConfig(&cfg); err != nil {
		return nil, err
	}
	state, err := loadStateStore(stateDir, cfg.HostID)
	if err != nil {
		return nil, err
	}
	a := &Agent{
		cfg:         cfg,
		version:     gpucontrol.CleanText(version, 40),
		state:       state,
		hostID:      state.HostID(),
		runner:      opts.Runner,
		procs:       opts.Processes,
		system:      opts.System,
		backends:    opts.Backends,
		apiFor:      opts.APIFor,
		now:         opts.Now,
		verifyDelay: opts.VerifyDelay,
		logf:        opts.Logf,
		nonces:      gpucontrol.NewNonceCache(120*time.Second, 4096),
	}
	if a.runner == nil {
		a.runner = ExecRunner{}
	}
	if a.procs == nil {
		a.procs = newProcessManagerWithState(a.state)
	}
	if a.system == nil {
		a.system = NewSystemInfoProvider()
	}
	if a.backends == nil {
		a.backends = []TuningBackend{
			&NVMLBackend{Runner: a.runner},
			&NVIDIASMIBackend{Runner: a.runner},
			&AMDSMIBackend{Runner: a.runner},
		}
	}
	if a.apiFor == nil {
		a.apiFor = NewMinerAPI
	}
	if a.now == nil {
		a.now = time.Now
	}
	if a.verifyDelay == 0 {
		a.verifyDelay = defaultVerifyDelay
	}
	if a.logf == nil {
		a.logf = func(string, ...any) {}
	}
	return a, nil
}

func (a *Agent) HostID() string { return a.hostID }

func (a *Agent) Handler() http.Handler { return a }

func (a *Agent) remoteAllowed(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range a.cfg.allowedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func writeUnsignedJSON(w http.ResponseWriter, status int, resp gpucontrol.LANResponse) {
	raw, _ := json.Marshal(resp)
	raw = append(raw, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func (a *Agent) respond(w http.ResponseWriter, status int, nonce string, resp gpucontrol.LANResponse) {
	raw, err := json.Marshal(resp)
	if err != nil {
		status = http.StatusInternalServerError
		raw = []byte(`{"ok":false,"error_code":"internal_error","error":"响应编码失败"}`)
	}
	raw = append(raw, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if nonce != "" {
		w.Header().Set(gpucontrol.LANHeaderResponseSignature, gpucontrol.SignLANResponse([]byte(a.cfg.Token), nonce, status, raw))
	}
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// ServeHTTP enforces LAN source policy, HMAC request authentication, nonce
// replay protection, body size limits and signed responses.
func (a *Agent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if err != nil || !a.remoteAllowed(ip) {
		writeUnsignedJSON(w, http.StatusForbidden, gpucontrol.LANResponse{OK: false, ErrorCode: "source_not_allowed", Error: "来源地址不在允许的局域网网段内"})
		return
	}
	nonce := r.Header.Get(gpucontrol.LANHeaderNonce)
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxLANBody+1))
	if err != nil {
		a.respond(w, http.StatusBadRequest, nonce, gpucontrol.LANResponse{OK: false, ErrorCode: "bad_request", Error: "读取请求体失败"})
		return
	}
	if len(body) > MaxLANBody {
		a.respond(w, http.StatusRequestEntityTooLarge, nonce, gpucontrol.LANResponse{OK: false, ErrorCode: "body_too_large", Error: "请求体超过大小上限"})
		return
	}
	tsText := r.Header.Get(gpucontrol.LANHeaderTimestamp)
	ts, tsErr := strconv.ParseInt(tsText, 10, 64)
	sig := r.Header.Get(gpucontrol.LANHeaderSignature)
	if tsErr != nil {
		a.respond(w, http.StatusUnauthorized, nonce, gpucontrol.LANResponse{OK: false, ErrorCode: "unauthorized", Error: "请求认证失败"})
		return
	}
	if err := gpucontrol.VerifyLANRequest([]byte(a.cfg.Token), r.Method, r.URL.Path, ts, nonce, body, sig, a.now(), a.nonces); err != nil {
		code, msg := "unauthorized", "请求签名无效"
		switch {
		case errors.Is(err, gpucontrol.ErrLANExpired):
			code, msg = "request_expired", "请求时间戳已过期"
		case errors.Is(err, gpucontrol.ErrLANReplay):
			code, msg = "nonce_replayed", "请求已被重放"
		case errors.Is(err, gpucontrol.ErrLANBadRequest):
			code, msg = "bad_request", "请求认证参数缺失或无效"
		}
		a.respond(w, http.StatusUnauthorized, nonce, gpucontrol.LANResponse{OK: false, ErrorCode: code, Error: msg})
		return
	}
	resp, status := a.dispatch(r, body)
	a.respond(w, status, nonce, resp)
}

func decodeStrictJSON(body []byte, dst any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("请求体为空")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("请求 JSON 格式无效")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("请求包含多余内容")
	}
	return nil
}

func (a *Agent) dispatch(r *http.Request, body []byte) (gpucontrol.LANResponse, int) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == "/v1/hello":
		return a.handleHello(r.Context()), http.StatusOK
	case r.Method == http.MethodGet && path == "/v1/inventory":
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		snap := a.collectInventory(ctx)
		return gpucontrol.LANResponse{OK: true, Inventory: &snap}, http.StatusOK
	case r.Method == http.MethodPost && strings.HasPrefix(path, "/v1/miners/"):
		rest := strings.TrimPrefix(path, "/v1/miners/")
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && gpucontrol.ValidMinerID(parts[0]) {
			minerID, action := parts[0], parts[1]
			switch action {
			case "start", "stop", "restart":
				return a.handleMinerAction(r.Context(), minerID, action), http.StatusOK
			case "apply-template":
				var req gpucontrol.LANTemplateApplyRequest
				if err := decodeStrictJSON(body, &req); err != nil || strings.TrimSpace(req.Sealed) == "" {
					return actionResponse(a.hostID, minerID, "", gpucontrol.ResultFailed, "invalid_request", "请求格式无效"), http.StatusOK
				}
				res := a.applyTemplate(r.Context(), minerID, req.Sealed)
				return gpucontrol.LANResponse{OK: true, Result: &res}, http.StatusOK
			}
		}
	case r.Method == http.MethodPost && path == "/v1/host/reboot":
		return a.handleHostReboot(r.Context(), body)
	case r.Method == http.MethodPost && path == "/v1/tuning/apply":
		return a.handleTuningApply(r.Context(), body)
	case r.Method == http.MethodPost && path == "/v1/tuning/reset":
		return a.handleTuningReset(r.Context(), body)
	}
	return gpucontrol.LANResponse{OK: false, ErrorCode: "not_found", Error: "接口不存在"}, http.StatusNotFound
}

func actionResponse(hostID, minerID, deviceID, status, code, message string) gpucontrol.LANResponse {
	return gpucontrol.LANResponse{OK: true, Result: &gpucontrol.LANActionResult{
		HostID: hostID, MinerID: minerID, DeviceID: deviceID, Status: status, Code: code, Message: message,
	}}
}

func (a *Agent) hostCapabilities(devices []gpucontrol.GPUDevice, backendNames []string, tuningActive bool) gpucontrol.HostCapabilities {
	caps := gpucontrol.HostCapabilities{
		MinerControl:   len(a.cfg.Miners) > 0,
		TemplateApply:  len(a.cfg.Miners) > 0,
		HostReboot:     a.cfg.AllowHostReboot,
		Tuning:         a.cfg.AllowTuning && tuningActive && anyDeviceTunable(devices),
		TuningBackends: backendNames,
	}
	return caps
}

func (a *Agent) handleHello(ctx context.Context) gpucontrol.LANResponse {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	info := a.system.HostInfo(ctx)
	ids := make([]string, 0, len(a.cfg.Miners))
	for _, m := range a.cfg.Miners {
		ids = append(ids, m.MinerID)
	}
	return gpucontrol.LANResponse{OK: true, Hello: &gpucontrol.LANHello{
		HostID:       a.hostID,
		Hostname:     gpucontrol.CleanText(info.Hostname, 64),
		DisplayName:  a.cfg.DisplayName,
		AgentVersion: a.version,
		Capabilities: gpucontrol.HostCapabilities{
			MinerControl:  len(a.cfg.Miners) > 0,
			TemplateApply: len(a.cfg.Miners) > 0,
			HostReboot:    a.cfg.AllowHostReboot,
			Tuning:        a.cfg.AllowTuning,
		},
		Miners: ids,
	}}
}

func (a *Agent) collectInventory(ctx context.Context) gpucontrol.InventorySnapshot {
	now := a.now()
	devices, backendNames := a.probeGPUs(ctx)
	for i := range devices {
		last, hasLast := a.state.Last(devices[i].DeviceID)
		hasBaseline := a.state.BaselineExists(devices[i].DeviceID)
		switch {
		case hasLast && last.Code == "applied":
			devices[i].OCState = "applied"
			devices[i].OCError = ""
			devices[i].OCUpdatedAt = last.AppliedAt
		case hasLast && last.Code != "":
			devices[i].OCState = "failed"
			devices[i].OCError = gpucontrol.CleanText(last.Code, 200)
			devices[i].OCUpdatedAt = last.AppliedAt
		case hasBaseline:
			devices[i].OCState = "applied"
		default:
			devices[i].OCState = "baseline"
		}
	}
	info := a.system.HostInfo(ctx)
	host := gpucontrol.GPUHost{
		HostID:       a.hostID,
		Hostname:     gpucontrol.CleanText(info.Hostname, 64),
		DisplayName:  a.cfg.DisplayName,
		OSVersion:    gpucontrol.CleanText(info.OSVersion, 80),
		AgentVersion: a.version,
		UptimeSec:    info.UptimeSec,
		MemTotalMB:   info.MemTotalMB,
		MemUsedMB:    info.MemUsedMB,
		LastSeenTs:   now.Unix(),
		Online:       true,
		Capabilities: a.hostCapabilities(devices, backendNames, true),
		GPUs:         devices,
	}
	perGPUSum := make(map[int]float64)
	perGPUHas := make(map[int]bool)
	for _, mc := range a.cfg.Miners {
		ps := a.procs.Status(mc)
		api := a.apiFor(mc, a.cfg.apiTimeout)
		actx, cancel := context.WithTimeout(ctx, a.cfg.apiTimeout)
		tel := api.Probe(actx)
		cancel()
		ref := a.state.ActiveTemplate(mc.MinerID)
		var perGPUMap map[string]float64
		if len(tel.PerGPUHashrate) > 0 {
			perGPUMap = make(map[string]float64, len(tel.PerGPUHashrate))
			for idx, hs := range tel.PerGPUHashrate {
				if hs >= 0 {
					perGPUMap[strconv.Itoa(idx)] = hs
					perGPUSum[idx] += hs
					perGPUHas[idx] = true
				}
			}
		}
		inst := gpucontrol.GPUMinerInstance{
			MinerID:            mc.MinerID,
			Kind:               mc.Kind,
			Name:               mc.Name,
			Running:            ps.Running || tel.Active,
			PID:                ps.PID,
			Algorithm:          tel.Algorithm,
			HashrateHS:         tel.HashrateHS,
			PerGPUHashrateHS:   perGPUMap,
			AcceptedShares:     tel.AcceptedShares,
			RejectedShares:     tel.RejectedShares,
			PoolSummary:        tel.PoolSummary,
			ActiveTemplateID:   ref.TemplateID,
			ActiveTemplateName: ref.Name,
			APIOK:              tel.APIOK,
			EffectiveAPIURL:    tel.EffectiveAPIURL,
			LastErrorCode:      tel.ErrorCode,
		}
		if ps.Running && ps.StartedAtTs > 0 && now.Unix() > ps.StartedAtTs {
			inst.UptimeSec = now.Unix() - ps.StartedAtTs
		} else if tel.UptimeSec > 0 {
			inst.UptimeSec = tel.UptimeSec
		}
		host.Miners = append(host.Miners, inst)
	}
	if len(perGPUHas) > 0 && len(host.GPUs) > 0 {
		for i := range host.GPUs {
			idx := gpuIndexFromDeviceID(host.GPUs[i].DeviceID, i)
			if perGPUHas[idx] {
				hs := perGPUSum[idx]
				host.GPUs[i].HashrateHS = &hs
			} else if perGPUHas[i] {
				hs := perGPUSum[i]
				host.GPUs[i].HashrateHS = &hs
			}
		}
	}
	return gpucontrol.InventorySnapshot{CapturedAtTs: now.Unix(), Hosts: []gpucontrol.GPUHost{host}}
}

func gpuIndexFromDeviceID(deviceID string, fallback int) int {
	if i := strings.LastIndex(deviceID, ":"); i >= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(deviceID[i+1:])); err == nil && n >= 0 {
			return n
		}
	}
	if i := strings.LastIndex(deviceID, "-"); i >= 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(deviceID[i+1:])); err == nil && n >= 0 {
			return n
		}
	}
	return fallback
}

func minerStartFailureMessage(err error) string {
	msg := "启动矿工进程失败"
	if err == nil {
		return msg
	}
	detail := strings.TrimSpace(err.Error())
	detail = strings.TrimPrefix(detail, "启动矿工进程失败: ")
	detail = strings.TrimPrefix(detail, "启动矿工进程失败：")
	detail = gpucontrol.CleanText(detail, 240)
	if detail != "" {
		msg += "：" + detail
	}
	return msg
}

func (a *Agent) handleMinerAction(ctx context.Context, minerID, action string) gpucontrol.LANResponse {
	mc, ok := findMiner(&a.cfg, minerID)
	if !ok {
		return actionResponse(a.hostID, minerID, "", gpucontrol.ResultFailed, "miner_not_found", "矿工实例不存在")
	}
	failed := func(code, msg string) gpucontrol.LANResponse {
		return actionResponse(a.hostID, minerID, "", gpucontrol.ResultFailed, code, msg)
	}
	okRes := func(code, msg string) gpucontrol.LANResponse {
		return actionResponse(a.hostID, minerID, "", gpucontrol.ResultOK, code, msg)
	}
	switch action {
	case "start":
		if a.procs.Status(mc).Running {
			return failed("already_running", "矿工进程已在运行")
		}
		if err := a.procs.Start(mc); err != nil {
			if errors.Is(err, ErrProcessRunning) {
				return failed("already_running", "矿工进程已在运行")
			}
			if a.logf != nil {
				a.logf("启动矿工失败 miner=%s: %v", minerID, err)
			}
			return failed("start_failed", minerStartFailureMessage(err))
		}
		return okRes("started", "矿工进程已启动")
	case "stop":
		if !a.procs.Status(mc).Running {
			return failed("not_running", "矿工进程未运行")
		}
		if err := a.procs.Stop(mc); err != nil {
			if errors.Is(err, ErrExternalProcess) {
				return failed("external_process", "矿工由外部启动，Agent 无法安全停止；请先在主机手动结束该进程后再从本页启动")
			}
			if errors.Is(err, ErrProcessNotRunning) {
				return failed("not_running", "矿工进程未运行")
			}
			return failed("stop_failed", "停止矿工进程失败")
		}
		return okRes("stopped", "矿工进程已停止")
	case "restart":
		if a.procs.Status(mc).Running {
			if err := a.procs.Stop(mc); err != nil {
				if errors.Is(err, ErrExternalProcess) {
					return failed("external_process", "矿工由外部启动，Agent 无法安全重启；请先在主机手动结束该进程后再从本页启动")
				}
				if !errors.Is(err, ErrProcessNotRunning) {
					return failed("stop_failed", "停止矿工进程失败")
				}
			}
		}
		if err := a.procs.Start(mc); err != nil {
			if a.logf != nil {
				a.logf("重启矿工失败 miner=%s: %v", minerID, err)
			}
			return failed("start_failed", minerStartFailureMessage(err))
		}
		return okRes("restarted", "矿工进程已重启")
	}
	return failed("unsupported_action", "不支持的矿工动作")
}

func (a *Agent) handleHostReboot(ctx context.Context, body []byte) (gpucontrol.LANResponse, int) {
	if !a.cfg.AllowHostReboot {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "host_reboot_disabled", Error: "主机重启未在 Agent 本地开启"}, http.StatusForbidden
	}
	var req gpucontrol.LANRebootRequest
	if len(bytes.TrimSpace(body)) > 0 {
		if err := decodeStrictJSON(body, &req); err != nil {
			return gpucontrol.LANResponse{OK: false, ErrorCode: "invalid_request", Error: "请求格式无效"}, http.StatusBadRequest
		}
	}
	delay := req.DelaySec
	if delay == 0 {
		delay = a.cfg.RebootDelayDefaultSec
	}
	if delay < 0 || delay > 60 {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "invalid_params", Error: "重启延迟必须在 0-60 秒之间"}, http.StatusBadRequest
	}
	// Serialize reboot requests; a fixed built-in executable is used with an
	// explicit argument array. Tests inject a fake runner, so this never runs
	// on the test machine.
	a.rebootMu.Lock()
	defer a.rebootMu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _, err := a.runner.Run(rctx, "shutdown.exe", "/r", "/t", strconv.Itoa(delay), "/f")
	if err != nil {
		return actionResponse(a.hostID, "", "", gpucontrol.ResultFailed, "reboot_failed", "执行主机重启命令失败"), http.StatusOK
	}
	res := gpucontrol.LANActionResult{
		HostID: a.hostID, Status: gpucontrol.ResultOK, Code: "reboot_scheduled",
		Message: fmt.Sprintf("主机将在 %d 秒后重启", delay),
	}
	return gpucontrol.LANResponse{OK: true, Result: &res}, http.StatusOK
}

func (a *Agent) handleTuningApply(ctx context.Context, body []byte) (gpucontrol.LANResponse, int) {
	if !a.cfg.AllowTuning {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "tuning_disabled", Error: "GPU 调参未在 Agent 本地开启"}, http.StatusForbidden
	}
	var req gpucontrol.TuningApplyRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "invalid_request", Error: "请求格式无效"}, http.StatusBadRequest
	}
	if err := gpucontrol.ValidateTuningApplyRequest(req); err != nil {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "invalid_params", Error: err.Error()}, http.StatusBadRequest
	}
	res := a.applyTuning(ctx, req)
	return gpucontrol.LANResponse{OK: true, Result: &res}, http.StatusOK
}

func (a *Agent) handleTuningReset(ctx context.Context, body []byte) (gpucontrol.LANResponse, int) {
	if !a.cfg.AllowTuning {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "tuning_disabled", Error: "GPU 调参未在 Agent 本地开启"}, http.StatusForbidden
	}
	var req gpucontrol.TuningResetRequest
	if len(bytes.TrimSpace(body)) > 0 {
		if err := decodeStrictJSON(body, &req); err != nil {
			return gpucontrol.LANResponse{OK: false, ErrorCode: "invalid_request", Error: "请求格式无效"}, http.StatusBadRequest
		}
	}
	if req.DeviceID != "" && !gpucontrol.ValidDeviceID(req.DeviceID) {
		return gpucontrol.LANResponse{OK: false, ErrorCode: "invalid_params", Error: "device_id 无效"}, http.StatusBadRequest
	}
	res := a.resetTuning(ctx, req)
	return gpucontrol.LANResponse{OK: true, Result: &res}, http.StatusOK
}
