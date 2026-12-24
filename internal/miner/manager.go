package miner

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/fault"
)

// LogSink is a minimal logger interface decoupling internal/miner from internal/proxy.
type LogSink interface {
	Info(source, format string, args ...any)
	Warn(source, format string, args ...any)
	Error(source, format string, args ...any)
}

type noopLogger struct{}

func (noopLogger) Info(string, string, ...any)  {}
func (noopLogger) Warn(string, string, ...any)  {}
func (noopLogger) Error(string, string, ...any) {}

// DefaultConcurrencyForPlatform returns a safe worker count for the host platform
// (higher for Windows desktop/server, conservative for Linux ARM/OpenWrt routers).
func DefaultConcurrencyForPlatform() int {
	if runtime.GOOS == "windows" {
		return 64
	}
	if runtime.GOARCH == "arm" || runtime.GOARCH == "arm64" || runtime.GOARCH == "mips" || runtime.GOARCH == "mipsle" {
		return 24
	}
	return 32
}

// NormalizeFleetConfig fills safe defaults without mutating credentials.
func NormalizeFleetConfig(cfg FleetConfig) FleetConfig {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = DefaultConcurrencyForPlatform()
	}
	if cfg.Concurrency < 4 {
		cfg.Concurrency = 4
	}
	if cfg.Concurrency > 256 {
		cfg.Concurrency = 256
	}
	if cfg.PollIntervalSec <= 0 {
		cfg.PollIntervalSec = 30
	}
	if cfg.PollIntervalSec < 10 {
		cfg.PollIntervalSec = 10
	}
	if cfg.PollIntervalSec > 3600 {
		cfg.PollIntervalSec = 3600
	}
	if cfg.MaxTempC <= 0 {
		cfg.MaxTempC = 85
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = 2500
	}
	if cfg.TimeoutMS < 500 {
		cfg.TimeoutMS = 500
	}
	if cfg.TimeoutMS > 15000 {
		cfg.TimeoutMS = 15000
	}
	return cfg
}

type persistedState struct {
	UpdatedAtTs   int64           `json:"updated_at_ts"`
	Miners        []MinerSnapshot `json:"miners"`
	FaultOutcomes []fault.Outcome `json:"fault_outcomes,omitempty"`
}

// Manager coordinates multi-brand miner discovery, telemetry polling, batch operations, and state persistence.
type Manager struct {
	statePath string
	logger    LogSink

	mu           sync.RWMutex
	cfg          FleetConfig
	miners       map[string]MinerSnapshot
	scan         ScanStatus
	scanCancel   context.CancelFunc
	activeJob    *BatchJob
	jobCancel    context.CancelFunc
	recentJobs   []BatchJob
	drivers      []Driver
	driverMap    map[string]Driver
	faultTracker faultTracker
	stateWriteMu sync.Mutex

	stopOnce sync.Once
	stopCh   chan struct{}
	jobSeq   atomic.Uint64
}

func NewManager(statePath string, cfg FleetConfig, logger LogSink) *Manager {
	if logger == nil {
		logger = noopLogger{}
	}
	cfg = NormalizeFleetConfig(cfg)
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond

	m := &Manager{
		statePath: statePath,
		logger:    logger,
		cfg:       cfg,
		miners:    make(map[string]MinerSnapshot),
		stopCh:    make(chan struct{}),
	}
	m.initDrivers(timeout)
	m.loadState()
	go m.pollLoop()
	go m.initialRefreshAsync()
	return m
}

// initialRefreshAsync refreshes persisted inventory once shortly after startup so upgraded
// clients immediately pick up new driver fields without waiting for manual clicks.
func (m *Manager) initialRefreshAsync() {
	defer func() { _ = recover() }()
	select {
	case <-m.stopCh:
		return
	case <-time.After(2 * time.Second):
	}
	m.mu.RLock()
	hasMiners := len(m.miners) > 0
	scanning := m.scan.Running
	m.mu.RUnlock()
	if hasMiners && !scanning {
		m.refreshKnownMiners(nil)
	}
}

func (m *Manager) initDrivers(timeout time.Duration) {
	list := []Driver{
		NewAntminerDriver(timeout),
		NewWhatsMinerDriver(timeout),
		NewAvalonDriver(timeout),
		NewJasminerDriver(timeout),
		NewGoldshellDriver(timeout),
		NewIPolloDriver(timeout),
		NewIceRiverDriver(timeout),
		NewBitdeerDriver(timeout),
		NewAuradineDriver(timeout),
		NewGenericCGMinerDriver(timeout),
	}
	dm := make(map[string]Driver, len(list))
	for _, d := range list {
		dm[d.Brand()] = d
	}
	m.drivers = list
	m.driverMap = dm
}

// SetDrivers overrides the driver chain (used by unit tests with mock ports/servers).
func (m *Manager) SetDrivers(list []Driver) {
	m.mu.Lock()
	defer m.mu.Unlock()
	dm := make(map[string]Driver, len(list))
	for _, d := range list {
		dm[d.Brand()] = d
	}
	m.drivers = list
	m.driverMap = dm
}

// UpdateConfig hot-reloads fleet configuration without losing discovered miners.
func (m *Manager) UpdateConfig(cfg FleetConfig) {
	cfg = NormalizeFleetConfig(cfg)
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond

	m.mu.Lock()
	oldTimeout := m.cfg.TimeoutMS
	m.cfg = cfg
	if oldTimeout != cfg.TimeoutMS {
		m.initDrivers(timeout)
	}
	for ip, snap := range m.miners {
		EvaluateHealth(&snap, cfg.MaxTempC)
		m.reassessFaultsLocked(&snap)
		m.miners[ip] = snap
	}
	m.mu.Unlock()
}

// GetMiner returns a single miner snapshot from inventory if known.
func (m *Manager) GetMiner(ip string) (MinerSnapshot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	snap, ok := m.miners[strings.TrimSpace(ip)]
	return snap, ok
}

// Config returns a deep copy of current FleetConfig.
func (m *Manager) Config() FleetConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.cfg
	c.Subnets = append([]string(nil), m.cfg.Subnets...)
	c.Credentials = append([]Credential(nil), m.cfg.Credentials...)
	return c
}

// Close stops background polling, active scans, and batch jobs, then flushes state to disk.
func (m *Manager) Close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
		m.StopScan()
		m.CancelActiveJob()
		m.saveState()
	})
}

func (m *Manager) loadState() {
	if strings.TrimSpace(m.statePath) == "" {
		return
	}
	data, err := os.ReadFile(m.statePath)
	if err != nil {
		return
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		m.logger.Warn("fleet", "读取矿机台账失败，已忽略: %v", err)
		return
	}
	m.mu.Lock()
	m.faultTracker.outcomes = append([]fault.Outcome(nil), st.FaultOutcomes...)
	if len(m.faultTracker.outcomes) > maxFaultOutcomes {
		m.faultTracker.outcomes = append([]fault.Outcome(nil), m.faultTracker.outcomes[len(m.faultTracker.outcomes)-maxFaultOutcomes:]...)
	}
	for _, item := range st.Miners {
		if item.IP != "" {
			if item.CoolingType == "" {
				item.CoolingType = InferCoolingType(item.Model, item.FanRPMs)
			}
			if item.LastSuccessTs == 0 {
				item.LastSuccessTs = item.UpdatedAtTs
			}
			// Migrate legacy Avalon records where TAvg had been stored in TempBoardMax.
			if item.Brand == BrandAvalon && item.CoolingType == "hydro" && item.TempChipAvg == 0 && item.TempBoardMax >= 50 && item.TempBoardMax <= 85 {
				item.TempChipAvg = item.TempBoardMax
			}
			// Estimate wattage for legacy Antminer records without power telemetry.
			if item.Brand == BrandAntminer && item.PowerWatts == 0 && item.HashrateGHS > 0 {
				if estW, estJT := EstimateAntminerPower(item.Model, item.HashrateGHS, item.PowerMode); estW > 0 {
					item.PowerWatts = estW
					item.PowerEstimated = true
					if estJT > 0 {
						item.PowerRateJT = estJT
					}
				}
			}
			EvaluateHealth(&item, m.cfg.MaxTempC)
			m.analyzeFaultsLocked(&item)
			m.miners[item.IP] = item
		}
	}
	m.mu.Unlock()
}

func (m *Manager) saveState() {
	if strings.TrimSpace(m.statePath) == "" {
		return
	}
	m.mu.RLock()
	list := m.sortedMinersLocked()
	outcomes := append([]fault.Outcome(nil), m.faultTracker.outcomes...)
	m.mu.RUnlock()
	for i := range list {
		// Derived fault fields are rebuilt from fresh/persisted source telemetry;
		// never persist raw evidence or stale interpretation into the miner ledger.
		list[i].PrimaryFault = nil
		list[i].FaultCount = 0
		list[i].faultSignals = nil
	}

	st := persistedState{
		UpdatedAtTs:   time.Now().UnixMilli(),
		Miners:        list,
		FaultOutcomes: outcomes,
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(m.statePath)
	_ = os.MkdirAll(dir, 0o700)
	m.stateWriteMu.Lock()
	defer m.stateWriteMu.Unlock()
	tmp := m.statePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	if err := os.Rename(tmp, m.statePath); err != nil {
		_ = os.WriteFile(m.statePath, data, 0o600)
		_ = os.Remove(tmp)
	}
}

func (m *Manager) pollLoop() {
	defer func() {
		if r := recover(); r != nil {
			m.logger.Error("fleet", "轮询协程异常恢复: %v", r)
		}
	}()

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	var lastPoll time.Time
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			m.mu.RLock()
			enabled := m.cfg.Enabled
			autoPoll := m.cfg.AutoPoll
			interval := time.Duration(m.cfg.PollIntervalSec) * time.Second
			scanning := m.scan.Running
			minerCount := len(m.miners)
			m.mu.RUnlock()

			if !enabled || !autoPoll || scanning || minerCount == 0 {
				continue
			}
			if !lastPoll.IsZero() && now.Sub(lastPoll) < interval {
				continue
			}
			lastPoll = now
			m.refreshKnownMiners(nil)
		}
	}
}

// StartScan asynchronously scans the specified IP ranges/CIDRs (or configured subnets if empty).
func (m *Manager) StartScan(subnets []string) (ScanStatus, error) {
	m.mu.Lock()
	if m.scan.Running {
		st := m.scan
		m.mu.Unlock()
		return st, errors.New("当前已有网段扫描任务正在运行")
	}
	if len(subnets) == 0 {
		subnets = append([]string(nil), m.cfg.Subnets...)
	}
	if len(subnets) == 0 {
		m.mu.Unlock()
		return ScanStatus{}, errors.New("请先填写至少一个扫描网段（例如 192.168.1.0/24）")
	}
	ips, err := ExpandScanRanges(subnets, MaxExpandIPs)
	if err != nil {
		m.mu.Unlock()
		return ScanStatus{}, err
	}
	if len(ips) == 0 {
		m.mu.Unlock()
		return ScanStatus{}, errors.New("解析后的待扫描 IP 列表为空")
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.scanCancel = cancel
	m.scan = ScanStatus{
		Running:     true,
		Subnets:     append([]string(nil), subnets...),
		TotalIPs:    len(ips),
		ScannedIPs:  0,
		FoundCount:  0,
		StartedAtTs: time.Now().UnixMilli(),
	}
	st := m.scan
	concurrency := m.cfg.Concurrency
	timeout := time.Duration(m.cfg.TimeoutMS) * time.Millisecond
	creds := append([]Credential(nil), m.cfg.Credentials...)
	drivers := append([]Driver(nil), m.drivers...)
	maxTemp := m.cfg.MaxTempC
	m.mu.Unlock()

	m.logger.Info("fleet", "开始扫描网段 %s（共 %d 个 IP，并发 %d）", strings.Join(subnets, ", "), len(ips), concurrency)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				m.logger.Error("fleet", "扫描任务异常恢复: %v", r)
			}
			cancel()
			m.mu.Lock()
			m.scan.Running = false
			m.scan.EndedAtTs = time.Now().UnixMilli()
			m.scanCancel = nil
			found := m.scan.FoundCount
			total := m.scan.TotalIPs
			m.mu.Unlock()
			m.saveState()
			m.logger.Info("fleet", "网段扫描结束：共扫描 %d 个 IP，发现 %d 台矿机", total, found)
		}()

		ipCh := make(chan string, concurrency*2)
		var wg sync.WaitGroup
		var scanned atomic.Int64
		var found atomic.Int64

		for w := 0; w < concurrency; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = recover() }()
				for ip := range ipCh {
					if ctx.Err() != nil {
						return
					}
					snap := m.probeSingleIP(ctx, ip, timeout, drivers, creds, maxTemp)
					curScanned := int(scanned.Add(1))
					if snap != nil {
						curFound := int(found.Add(1))
						m.mergeMinerLocked(*snap)
						m.mu.Lock()
						m.scan.FoundCount = curFound
						m.scan.ScannedIPs = curScanned
						m.mu.Unlock()
					} else if curScanned%8 == 0 || curScanned == len(ips) {
						m.mu.Lock()
						m.scan.ScannedIPs = curScanned
						m.mu.Unlock()
					}
				}
			}()
		}

		for _, ip := range ips {
			select {
			case <-ctx.Done():
				break
			case <-m.stopCh:
				cancel()
				break
			case ipCh <- ip:
			}
			if ctx.Err() != nil {
				break
			}
		}
		close(ipCh)
		wg.Wait()

		m.mu.Lock()
		m.scan.ScannedIPs = int(scanned.Load())
		m.scan.FoundCount = int(found.Load())
		m.mu.Unlock()
	}()

	return st, nil
}

// StopScan cancels an in-progress subnet discovery scan.
func (m *Manager) StopScan() {
	m.mu.Lock()
	cancel := m.scanCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) probeSingleIP(ctx context.Context, ip string, timeout time.Duration, drivers []Driver, creds []Credential, maxTemp float64) *MinerSnapshot {
	// Fast TCP pre-check on port 4028 or 80 avoids waiting on non-miner hosts.
	quickTimeout := timeout / 2
	if quickTimeout < 500*time.Millisecond {
		quickTimeout = 500 * time.Millisecond
	}
	if quickTimeout > 1200*time.Millisecond {
		quickTimeout = 1200 * time.Millisecond
	}

	open4028 := tcpPortOpen(ctx, ip, 4028, quickTimeout)
	open80 := false
	if !open4028 {
		open80 = tcpPortOpen(ctx, ip, 80, quickTimeout)
	}
	if !open4028 && !open80 {
		return nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, timeout*2)
	defer cancel()

	for _, drv := range drivers {
		if !open4028 && drv.Brand() != BrandAntminer && drv.Brand() != BrandIceRiver {
			continue
		}
		matched, snap, err := drv.Detect(probeCtx, ip, creds)
		if matched && err == nil && snap != nil {
			EvaluateHealth(snap, maxTemp)
			return snap
		}
	}
	return nil
}

func tcpPortOpen(ctx context.Context, ip string, port int, timeout time.Duration) bool {
	d := &net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func (m *Manager) mergeMinerLocked(snap MinerSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.miners[snap.IP]; ok {
		if snap.Tag == "" {
			snap.Tag = prev.Tag
		}
		if snap.FirstSeenTs == 0 {
			snap.FirstSeenTs = prev.FirstSeenTs
		}
		if snap.MAC == "" {
			snap.MAC = prev.MAC
		}
		// NetworkApplied is local issuance history, not telemetry: drivers never
		// report it, so a fresh poll must not erase it. Preserve it only for the
		// same observed device (brand and, when both are known, MAC), never for a
		// replacement miner that happened to take over the same IP.
		sameBrand := snap.Brand == "" || prev.Brand == "" || strings.EqualFold(snap.Brand, prev.Brand)
		sameMAC := snap.MAC == "" || prev.MAC == "" || strings.EqualFold(snap.MAC, prev.MAC)
		if sameBrand && sameMAC {
			snap.NetworkApplied = cloneNetworkApplyRecord(prev.NetworkApplied)
		}
	}
	if snap.FirstSeenTs == 0 {
		snap.FirstSeenTs = snap.UpdatedAtTs
	}
	if snap.UpdatedAtTs == 0 {
		snap.UpdatedAtTs = time.Now().UnixMilli()
	}
	snap.LastSuccessTs = snap.UpdatedAtTs
	snap.ConsecFailures = 0
	m.analyzeFaultsLocked(&snap)
	m.miners[snap.IP] = snap
}

// RefreshIPs synchronously or concurrently refreshes all known miners (if ips is empty) or selected IPs.
func (m *Manager) RefreshIPs(ips []string) (int, int) {
	return m.refreshKnownMiners(ips)
}

func (m *Manager) refreshKnownMiners(ips []string) (okCount int, failCount int) {
	m.mu.RLock()
	targets := make([]MinerSnapshot, 0, len(m.miners))
	if len(ips) == 0 {
		for _, snap := range m.miners {
			targets = append(targets, snap)
		}
	} else {
		for _, ip := range ips {
			if snap, ok := m.miners[strings.TrimSpace(ip)]; ok {
				targets = append(targets, snap)
			}
		}
	}
	concurrency := m.cfg.Concurrency
	timeout := time.Duration(m.cfg.TimeoutMS) * time.Millisecond
	creds := append([]Credential(nil), m.cfg.Credentials...)
	driverMap := make(map[string]Driver, len(m.driverMap))
	for k, v := range m.driverMap {
		driverMap[k] = v
	}
	drivers := append([]Driver(nil), m.drivers...)
	maxTemp := m.cfg.MaxTempC
	m.mu.RUnlock()

	if len(targets) == 0 {
		return 0, 0
	}
	if concurrency > len(targets) {
		concurrency = len(targets)
	}

	ch := make(chan MinerSnapshot, len(targets))
	for _, t := range targets {
		ch <- t
	}
	close(ch)

	var okCnt, failCnt atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { _ = recover() }()
			for prev := range ch {
				ctx, cancel := context.WithTimeout(context.Background(), timeout*2)
				var fresh *MinerSnapshot
				var err error
				if drv, ok := driverMap[prev.Brand]; ok {
					fresh, err = drv.FetchStats(ctx, prev.IP, creds)
				} else {
					err = errors.New("未找到对应驱动")
				}
				// Re-detect if known driver fails (e.g. miner replaced at same IP).
				if err != nil {
					for _, drv := range drivers {
						if matched, s, e := drv.Detect(ctx, prev.IP, creds); matched && e == nil && s != nil {
							fresh = s
							err = nil
							break
						}
					}
				}
				cancel()

				if err == nil && fresh != nil {
					EvaluateHealth(fresh, maxTemp)
					m.mergeMinerLocked(*fresh)
					okCnt.Add(1)
				} else {
					m.mu.Lock()
					if cur, exists := m.miners[prev.IP]; exists {
						cur.ConsecFailures++
						cur.UpdatedAtTs = time.Now().UnixMilli()
						if err != nil {
							cur.LastError = err.Error()
						}
						if cur.ConsecFailures >= 2 {
							cur.Status = StatusOffline
							cur.HashrateRT = 0
							cur.HashrateGHS = 0
							EvaluateHealth(&cur, maxTemp)
							m.analyzeFaultsLocked(&cur)
						} else {
							m.markFaultsStaleLocked(cur.IP)
							if cur.PrimaryFault != nil {
								b := *cur.PrimaryFault
								b.Stale = true
								cur.PrimaryFault = &b
							}
						}
						m.miners[prev.IP] = cur
					}
					m.mu.Unlock()
					failCnt.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	m.saveState()
	return int(okCnt.Load()), int(failCnt.Load())
}

// StartBatchPools launches an asynchronous batch pool update across target IPs using worker templates.
func (m *Manager) StartBatchPools(ips []string, targets []BatchPoolTarget) (*BatchJob, error) {
	if len(targets) == 0 {
		return nil, errors.New("请至少填写一个矿池配置")
	}
	hasValidURL := false
	for _, t := range targets {
		if strings.TrimSpace(t.URL) != "" {
			hasValidURL = true
			break
		}
	}
	if !hasValidURL {
		return nil, errors.New("请填写有效的矿池地址")
	}

	return m.startBatchJob("set_pools", fmt.Sprintf("批量修改矿池（%d 台）", len(ips)), ips, func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
		pools := make([]PoolEntry, 0, len(targets))
		for idx, t := range targets {
			u := strings.TrimSpace(t.URL)
			usr := RenderWorkerName(t.UserTemplate, snap, idx)
			pw := t.Pass
			if u == "" && t.KeepIfEmpty && idx < len(snap.Pools) {
				u = snap.Pools[idx].URL
				if usr == "" {
					usr = snap.Pools[idx].User
				}
				if pw == "" {
					pw = snap.Pools[idx].Pass
				}
			}
			if u == "" {
				continue
			}
			pools = append(pools, PoolEntry{URL: u, User: usr, Pass: pw})
		}
		if len(pools) == 0 {
			return "", errors.New("渲染后的矿池配置为空")
		}
		if err := drv.SetPools(ctx, snap.IP, pools, creds); err != nil {
			return "", err
		}
		// Optimistically reflect new pools in snapshot so UI shows immediate feedback.
		m.mu.Lock()
		if cur, ok := m.miners[snap.IP]; ok {
			cur.Pools = pools
			cur.UpdatedAtTs = time.Now().UnixMilli()
			m.miners[snap.IP] = cur
		}
		m.mu.Unlock()
		return fmt.Sprintf("已下发 %d 组矿池（矿工: %s）", len(pools), pools[0].User), nil
	})
}

// StartBatchAction runs reboot / blink_on / blink_off / power_normal / power_low / power_sleep across target IPs.
func (m *Manager) StartBatchAction(ips []string, action string) (*BatchJob, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	var summary string
	var fn func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error)

	switch action {
	case "reboot":
		summary = fmt.Sprintf("批量重启（%d 台）", len(ips))
		fn = func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
			if err := drv.Reboot(ctx, snap.IP, creds); err != nil {
				return "", err
			}
			return "重启指令已发送", nil
		}
	case "blink_on":
		summary = fmt.Sprintf("批量开启定位点灯（%d 台）", len(ips))
		fn = func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
			if err := drv.Blink(ctx, snap.IP, true, creds); err != nil {
				return "", err
			}
			m.setBlinkFlag(snap.IP, true)
			return "已开启闪烁点灯", nil
		}
	case "blink_off":
		summary = fmt.Sprintf("批量关闭定位点灯（%d 台）", len(ips))
		fn = func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
			if err := drv.Blink(ctx, snap.IP, false, creds); err != nil {
				return "", err
			}
			m.setBlinkFlag(snap.IP, false)
			return "已关闭闪烁点灯", nil
		}
	case "power_normal":
		summary = fmt.Sprintf("批量切正常功耗（%d 台）", len(ips))
		fn = func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
			if err := drv.SetPowerMode(ctx, snap.IP, PowerNormal, creds); err != nil {
				return "", err
			}
			m.setPowerModeFlag(snap.IP, PowerNormal)
			return "已切换至正常模式", nil
		}
	case "power_low":
		summary = fmt.Sprintf("批量切低功耗（%d 台）", len(ips))
		fn = func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
			if err := drv.SetPowerMode(ctx, snap.IP, PowerLow, creds); err != nil {
				return "", err
			}
			m.setPowerModeFlag(snap.IP, PowerLow)
			return "已切换至低功耗模式", nil
		}
	case "power_sleep":
		summary = fmt.Sprintf("批量切休眠模式（%d 台）", len(ips))
		fn = func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
			if err := drv.SetPowerMode(ctx, snap.IP, PowerSleep, creds); err != nil {
				return "", err
			}
			m.setPowerModeFlag(snap.IP, PowerSleep)
			return "已切换至休眠模式", nil
		}
	default:
		return nil, fmt.Errorf("不支持的批量操作: %s", action)
	}

	return m.startBatchJob(action, summary, ips, fn)
}

func (m *Manager) setBlinkFlag(ip string, on bool) {
	m.mu.Lock()
	if cur, ok := m.miners[ip]; ok {
		cur.BlinkOn = on
		m.miners[ip] = cur
	}
	m.mu.Unlock()
}

func (m *Manager) setPowerModeFlag(ip string, mode string) {
	m.mu.Lock()
	if cur, ok := m.miners[ip]; ok {
		cur.PowerMode = mode
		EvaluateHealth(&cur, m.cfg.MaxTempC)
		m.analyzeFaultsLocked(&cur)
		m.miners[ip] = cur
	}
	m.mu.Unlock()
}

func (m *Manager) startBatchJob(action, summary string, ips []string, execFn func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error)) (*BatchJob, error) {
	return m.startBatchJobWithLimit(action, summary, ips, 0, 0, execFn)
}

func (m *Manager) startBatchJobWithLimit(action, summary string, ips []string, workerLimit int, operationTimeout time.Duration, execFn func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error)) (*BatchJob, error) {
	cleanIPs := uniqueTrimmedStrings(ips)
	if len(cleanIPs) == 0 {
		return nil, errors.New("请至少选择一台矿机")
	}

	m.mu.Lock()
	if m.activeJob != nil && m.activeJob.Running {
		m.mu.Unlock()
		return nil, errors.New("已有批量任务正在执行，请等待完成或先取消")
	}

	items := make([]BatchJobItem, 0, len(cleanIPs))
	snaps := make([]MinerSnapshot, 0, len(cleanIPs))
	for _, ip := range cleanIPs {
		snap, ok := m.miners[ip]
		if !ok {
			snap = MinerSnapshot{IP: ip, Brand: BrandGeneric}
		}
		snaps = append(snaps, snap)
		items = append(items, BatchJobItem{
			IP:     ip,
			Brand:  snap.Brand,
			Model:  snap.Model,
			Status: "pending",
		})
	}

	jobID := fmt.Sprintf("job-%d-%d", time.Now().Unix(), m.jobSeq.Add(1))
	job := &BatchJob{
		ID:          jobID,
		Action:      action,
		Summary:     summary,
		Running:     true,
		Total:       len(items),
		StartedAtTs: time.Now().UnixMilli(),
		Items:       items,
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.activeJob = job
	m.jobCancel = cancel
	concurrency := m.cfg.Concurrency
	if workerLimit > 0 && workerLimit < concurrency {
		concurrency = workerLimit
	}
	if concurrency > 32 {
		concurrency = 32 // keep write burst gentler than read scan
	}
	if concurrency > len(items) {
		concurrency = len(items)
	}
	timeout := time.Duration(m.cfg.TimeoutMS) * time.Millisecond
	if timeout < 4*time.Second {
		timeout = 4 * time.Second
	}
	itemTimeout := timeout * 2
	if operationTimeout > 0 {
		// Network writes may involve an old-syntax retry plus DNS and reboot;
		// keep the same 30s per-miner budget as the single-miner endpoint.
		itemTimeout = operationTimeout
	}
	creds := append([]Credential(nil), m.cfg.Credentials...)
	driverMap := make(map[string]Driver, len(m.driverMap))
	for k, v := range m.driverMap {
		driverMap[k] = v
	}
	jobCopy := cloneBatchJob(*job)
	m.mu.Unlock()

	m.logger.Info("fleet", "启动批量任务 [%s] %s", jobID, summary)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				m.logger.Error("fleet", "批量任务异常恢复: %v", r)
			}
			cancel()
			m.mu.Lock()
			if m.activeJob != nil && m.activeJob.ID == jobID {
				m.activeJob.Running = false
				m.activeJob.EndedAtTs = time.Now().UnixMilli()
				finished := cloneBatchJob(*m.activeJob)
				m.recentJobs = append([]BatchJob{finished}, m.recentJobs...)
				if len(m.recentJobs) > 10 {
					m.recentJobs = m.recentJobs[:10]
				}
				m.jobCancel = nil
			}
			m.mu.Unlock()
			m.saveState()
			m.logger.Info("fleet", "批量任务完成 [%s] 成功=%d 失败=%d", jobID, job.Succeeded, job.Failed)
		}()

		type taskIdx struct {
			idx  int
			snap MinerSnapshot
		}
		ch := make(chan taskIdx, len(snaps))
		for i, s := range snaps {
			ch <- taskIdx{idx: i, snap: s}
		}
		close(ch)

		var wg sync.WaitGroup
		for w := 0; w < concurrency; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = recover() }()
				for t := range ch {
					if ctx.Err() != nil {
						m.markJobItem(jobID, t.idx, "skipped", "任务已取消")
						continue
					}
					m.markJobItemRunning(jobID, t.idx)
					drv, ok := driverMap[t.snap.Brand]
					if !ok {
						m.markJobItem(jobID, t.idx, "failed", "未知品牌驱动")
						continue
					}
					opCtx, opCancel := context.WithTimeout(ctx, itemTimeout)
					orderedCreds := MatchCredentialsForMiner(creds, t.snap.Brand, t.snap.Model, t.snap.IP)
					msg, err := execFn(opCtx, drv, t.snap, orderedCreds)
					opCancel()
					if err != nil {
						m.markJobItem(jobID, t.idx, "failed", err.Error())
					} else {
						m.markJobItem(jobID, t.idx, "ok", msg)
					}
				}
			}()
		}
		wg.Wait()
	}()

	return &jobCopy, nil
}

func (m *Manager) markJobItemRunning(jobID string, idx int) {
	m.mu.Lock()
	if m.activeJob != nil && m.activeJob.ID == jobID && idx < len(m.activeJob.Items) {
		m.activeJob.Items[idx].Status = "running"
	}
	m.mu.Unlock()
}

func (m *Manager) markJobItem(jobID string, idx int, status, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activeJob == nil || m.activeJob.ID != jobID || idx >= len(m.activeJob.Items) {
		return
	}
	m.activeJob.Items[idx].Status = status
	m.activeJob.Items[idx].Message = msg
	m.activeJob.Items[idx].FinishedTs = time.Now().UnixMilli()
	m.activeJob.Done++
	if status == "ok" {
		m.activeJob.Succeeded++
	} else {
		m.activeJob.Failed++
	}
}

// CancelActiveJob requests cancellation of the running batch job.
func (m *Manager) CancelActiveJob() {
	m.mu.Lock()
	if m.activeJob != nil && m.activeJob.Running {
		m.activeJob.Cancelled = true
	}
	cancel := m.jobCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SetMinerTag updates the user rack/shelf note for one or more IPs.
func (m *Manager) SetMinerTag(ips []string, tag string) int {
	tag = strings.TrimSpace(tag)
	m.mu.Lock()
	updated := 0
	for _, raw := range ips {
		ip := strings.TrimSpace(raw)
		if snap, ok := m.miners[ip]; ok {
			snap.Tag = tag
			m.miners[ip] = snap
			updated++
		}
	}
	m.mu.Unlock()
	if updated > 0 {
		m.saveState()
	}
	return updated
}

// DeleteMiners removes selected IPs from the fleet inventory.
func (m *Manager) DeleteMiners(ips []string) int {
	m.mu.Lock()
	removed := 0
	for _, raw := range ips {
		ip := strings.TrimSpace(raw)
		if _, ok := m.miners[ip]; ok {
			delete(m.miners, ip)
			removed++
		}
	}
	m.mu.Unlock()
	if removed > 0 {
		m.saveState()
	}
	return removed
}

// Snapshot returns the full fleet summary, miners, scan status, and batch job history.
func (m *Manager) Snapshot() FleetStateSnapshot {
	m.mu.RLock()
	miners := m.sortedMinersLocked()
	scan := m.scan
	scan.Subnets = append([]string(nil), m.scan.Subnets...)
	var activeCopy *BatchJob
	if m.activeJob != nil {
		cp := cloneBatchJob(*m.activeJob)
		activeCopy = &cp
	}
	recent := make([]BatchJob, len(m.recentJobs))
	for i, j := range m.recentJobs {
		recent[i] = cloneBatchJob(j)
	}
	m.mu.RUnlock()

	summary := FleetSummary{
		Total:       len(miners),
		ByBrand:     make(map[string]int),
		UpdatedAtTs: time.Now().UnixMilli(),
	}
	var totalGHS, totalAvgGHS float64
	for _, mn := range miners {
		summary.ByBrand[mn.Brand]++
		if mn.CoolingType == "hydro" {
			summary.HydroCount++
		} else {
			summary.AirCount++
		}
		switch mn.Status {
		case StatusOnline:
			summary.Online++
		case StatusWarn:
			summary.Warn++
		case StatusError:
			summary.Error++
		default:
			summary.Offline++
		}
		for _, al := range mn.Alerts {
			switch al {
			case AlertHighTemp:
				summary.HighTempCount++
			case AlertZeroHash:
				summary.ZeroHashCount++
			case AlertChainFault:
				summary.ChainFaultCnt++
			}
		}
		if mn.WorkerIPMismatch {
			summary.WorkerIPMismatchCount++
		}
		if mn.Status != StatusOffline {
			totalGHS += mn.HashrateGHS
			if mn.HashrateAvgGHS > 0 {
				totalAvgGHS += mn.HashrateAvgGHS
			} else {
				totalAvgGHS += mn.HashrateGHS
			}
			summary.TotalPowerW += int64(mn.PowerWatts)
		}
	}
	summary.TotalHashTHS = totalGHS / 1000.0
	summary.TotalAvgHashTHS = totalAvgGHS / 1000.0

	capabilities := make(map[string]NetworkCapabilities, 4)
	for _, brand := range []string{BrandAntminer, BrandWhatsMiner, BrandAvalon, BrandGeneric} {
		capabilities[brand] = NetworkCapabilitiesForBrand(brand)
	}
	return FleetStateSnapshot{
		Summary:             summary,
		Scan:                scan,
		ActiveJob:           activeCopy,
		RecentJobs:          recent,
		Miners:              miners,
		LocalRanges:         DetectLocalSubnets(),
		NetworkCapabilities: capabilities,
	}
}

func (m *Manager) sortedMinersLocked() []MinerSnapshot {
	list := make([]MinerSnapshot, 0, len(m.miners))
	for _, v := range m.miners {
		annotateWorkerIP(&v)
		list = append(list, v)
	}
	sort.Slice(list, func(i, j int) bool {
		return ipv4ToUint32(net.ParseIP(list[i].IP)) < ipv4ToUint32(net.ParseIP(list[j].IP))
	})
	return list
}

// ExportCSV generates a UTF-8 BOM CSV ledger suitable for opening directly in Windows Excel.
func (m *Manager) ExportCSV() []byte {
	snap := m.Snapshot()
	var buf bytes.Buffer
	// UTF-8 BOM for Windows Excel compatibility.
	buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"IP", "机位/备注", "品牌", "型号", "散热", "状态", "告警",
		"实时算力", "平均算力", "算力单位", "芯片均温(℃)", "芯片最高温(℃)", "风扇(RPM)",
		"功耗(W)", "能效(J/T)", "功耗模式", "算力板", "运行时间(小时)",
		"主矿池", "主矿工名", "MAC", "固件版本",
		"IP获取方式", "子网掩码", "网关", "DNS", "主机名", "矿工名后缀", "后缀IP一致",
	})
	for _, mn := range snap.Miners {
		poolURL, poolUser := "", ""
		if len(mn.Pools) > 0 {
			poolURL = mn.Pools[0].URL
			poolUser = mn.Pools[0].User
		}
		fanStrs := make([]string, len(mn.FanRPMs))
		for i, f := range mn.FanRPMs {
			fanStrs[i] = strconv.Itoa(f)
		}
		chainsStr := "-"
		if mn.ChainsTotal > 0 {
			chainsStr = fmt.Sprintf("%d/%d", mn.ChainsAlive, mn.ChainsTotal)
		}
		coolStr := "风冷"
		if mn.CoolingType == "hydro" {
			coolStr = "水冷"
		}
		netMode, netMask, netGateway, netDNS, netHost := "未知", "", "", "", ""
		if mn.Network != nil {
			switch mn.Network.Mode {
			case IPModeStatic:
				netMode = "静态"
			case IPModeDHCP:
				netMode = "DHCP"
			}
			netMask = mn.Network.Netmask
			netGateway = mn.Network.Gateway
			netDNS = strings.Join(mn.Network.DNS, " ")
			netHost = mn.Network.Hostname
		}
		suffixMatch := "-"
		if mn.WorkerSuffix != "" {
			suffixMatch = "一致"
			if mn.WorkerIPMismatch {
				suffixMatch = "不一致"
			}
		}
		_ = w.Write([]string{
			mn.IP,
			mn.Tag,
			BrandLabel(mn.Brand),
			mn.Model,
			coolStr,
			mn.Status,
			strings.Join(mn.Alerts, "|"),
			fmt.Sprintf("%.2f", mn.HashrateRT),
			fmt.Sprintf("%.2f", mn.HashrateAvg),
			mn.HashUnit,
			fmt.Sprintf("%.1f", mn.TempChipAvg),
			fmt.Sprintf("%.1f", mn.TempChipMax),
			strings.Join(fanStrs, "/"),
			strconv.Itoa(mn.PowerWatts),
			fmt.Sprintf("%.1f", mn.PowerRateJT),
			mn.PowerMode,
			chainsStr,
			fmt.Sprintf("%.1f", float64(mn.UptimeSec)/3600.0),
			poolURL,
			poolUser,
			mn.MAC,
			mn.Firmware,
			netMode,
			netMask,
			netGateway,
			netDNS,
			netHost,
			mn.WorkerSuffix,
			suffixMatch,
		})
	}
	w.Flush()
	return buf.Bytes()
}

// DiagnoseMiner collects sanitized 4028 & HTTP structure samples from one miner IP for driver troubleshooting.
// Passwords and credentials are strictly redacted.
func (m *Manager) DiagnoseMiner(ctx context.Context, ip string) map[string]any {
	ip = strings.TrimSpace(ip)
	m.mu.RLock()
	timeout := time.Duration(m.cfg.TimeoutMS) * time.Millisecond
	creds := append([]Credential(nil), m.cfg.Credentials...)
	known, hasKnown := m.miners[ip]
	m.mu.RUnlock()

	if timeout < 3*time.Second {
		timeout = 3 * time.Second
	}
	cg := NewCGMinerClient(timeout)
	dc := NewDigestClient(timeout)

	report := map[string]any{
		"ip":           ip,
		"generated_ts": time.Now().UnixMilli(),
		"known_record": nil,
		"tcp_4028":     map[string]any{},
		"http_samples": map[string]any{},
	}
	if hasKnown {
		knownCopy := known
		knownCopy.Pools = redactPools(knownCopy.Pools)
		report["known_record"] = knownCopy
	}

	cgOut := report["tcp_4028"].(map[string]any)
	for _, cmd := range []string{"version", "summary", "stats", "estats", "devs", "devdetails", "edevs", "pools", "get_version"} {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		var parsed map[string]any
		var err error
		if cmd == "get_version" {
			raw, e := cg.SendRaw(cctx, ip, []byte(`{"cmd":"get_version"}`))
			err = e
			if e == nil {
				_ = json.Unmarshal(raw, &parsed)
			}
		} else {
			parsed, _, err = cg.Command(cctx, ip, cmd, "")
		}
		cancel()
		if err != nil {
			cgOut[cmd] = map[string]any{"error": err.Error()}
		} else {
			cgOut[cmd] = redactDiagnosticObject(parsed)
		}
	}
	if hasKnown && known.Brand == BrandWhatsMiner {
		// Additional native v2 queries are especially valuable for fault triage:
		// live status, error codes, PSU telemetry and network identity.
		for _, item := range []struct {
			key string
			cmd string
		}{
			{"whatsminer_status", "status"},
			{"whatsminer_get_miner_info", "get_miner_info"},
			{"whatsminer_get_psu", "get_psu"},
			{"whatsminer_get_error_code", "get_error_code"},
		} {
			cctx, cancel := context.WithTimeout(ctx, timeout)
			raw, e := cg.SendRaw(cctx, ip, []byte(`{"cmd":"`+item.cmd+`"}`))
			cancel()
			if e != nil {
				cgOut[item.key] = map[string]any{"error": e.Error()}
				continue
			}
			var parsed map[string]any
			if uerr := json.Unmarshal(bytesTrimSpace(raw), &parsed); uerr != nil {
				cgOut[item.key] = map[string]any{"error": "解析响应失败: " + uerr.Error()}
				continue
			}
			cgOut[item.key] = redactDiagnosticObject(parsed)
		}
	}
	if hasKnown && known.Brand == BrandJasminer {
		// Jasminer's stock API answers bare raw commands rather than CGMiner
		// JSON envelopes; capture groupctrl (summary+pools+boards) and the
		// individual summary/pools replies for AI fault analysis.
		for _, item := range []struct {
			key string
			raw string
		}{
			{"jasminer_groupctrl", "groupctrl"},
			{"jasminer_summary", "summary"},
			{"jasminer_pools", "pools"},
		} {
			cctx, cancel := context.WithTimeout(ctx, timeout)
			rawResp, e := cg.SendRaw(cctx, ip, []byte(item.raw))
			cancel()
			if e != nil {
				cgOut[item.key] = map[string]any{"error": e.Error()}
				continue
			}
			var parsed map[string]any
			if uerr := json.Unmarshal(bytesTrimSpace(rawResp), &parsed); uerr != nil {
				cgOut[item.key] = map[string]any{"error": "解析响应失败: " + uerr.Error()}
				continue
			}
			cgOut[item.key] = redactDiagnosticObject(parsed)
		}
	}

	httpOut := report["http_samples"].(map[string]any)
	cands := MatchCredentials(creds, "", ip)
	var u, p string
	if len(cands) > 0 {
		u, p = cands[0].Username, cands[0].Password
	}
	httpPaths := []string{"/cgi-bin/get_system_info.cgi", "/cgi-bin/get_network_info.cgi", "/cgi-bin/summary.cgi", "/cgi-bin/get_miner_conf.cgi"}
	if !hasKnown || known.Brand == BrandAntminer {
		httpPaths = append(httpPaths, "/cgi-bin/stats.cgi", "/cgi-bin/pools.cgi", "/cgi-bin/get_psu_info.cgi")
	}
	for _, path := range httpPaths {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		status, body, _, err := dc.Do(cctx, "GET", "http://"+ip+path, "", nil, u, p)
		cancel()
		if err != nil {
			httpOut[path] = map[string]any{"error": err.Error()}
			continue
		}
		var parsed map[string]any
		if json.Unmarshal(bytesTrimSpace(body), &parsed) == nil {
			httpOut[path] = map[string]any{
				"status": status,
				"json":   redactDiagnosticObject(parsed),
			}
		} else {
			sample := string(body)
			if len(sample) > 512 {
				sample = sample[:512] + "...(truncated)"
			}
			httpOut[path] = map[string]any{
				"status": status,
				"text":   sample,
			}
		}
	}
	if hasKnown && known.Brand == BrandIceRiver {
		// Capture the authenticated userpanel envelope for fault analysis.
		// The shared recursive redactor masks pool "pass", pwd/password,
		// cookies and tokens before this sample enters the diagnostic ZIP.
		drv := NewIceRiverDriver(timeout)
		cctx, cancel := context.WithTimeout(ctx, timeout*2)
		env, _, err := drv.fetchPanel(cctx, ip, creds)
		cancel()
		if err != nil {
			httpOut["/user/userpanel"] = map[string]any{"error": err.Error()}
		} else {
			httpOut["/user/userpanel"] = map[string]any{
				"status": 200,
				"json":   redactDiagnosticObject(env),
				"auth":   "ice_river_cookie_session",
			}
		}
	}
	if hasKnown && known.Brand == BrandAuradine {
		// Teraflux core telemetry is on TCP 4028 (captured above); token-gated
		// HTTP 8080 adds fan/PSU/mode/temperature/ipreport structure. Tokens
		// and pool passwords remain masked by the shared diagnostic redactor.
		drv := NewAuradineDriver(timeout)
		cctx, cancel := context.WithTimeout(ctx, timeout*2)
		results, err := drv.fetchWeb(cctx, ip, creds)
		cancel()
		if len(results) > 0 {
			for endpoint, data := range results {
				httpOut["auradine_web_/"+endpoint] = map[string]any{
					"status": 200,
					"json":   redactDiagnosticObject(data),
				}
			}
		} else if err != nil {
			httpOut["auradine_web"] = map[string]any{"error": err.Error()}
		}
	}

	return report
}

func redactPools(pools []PoolEntry) []PoolEntry {
	out := make([]PoolEntry, len(pools))
	for i, p := range pools {
		p.Pass = "***"
		out[i] = p
	}
	return out
}

func redactDiagnosticObject(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "pass") || strings.Contains(lk, "pwd") || strings.Contains(lk, "secret") ||
				strings.Contains(lk, "token") || strings.Contains(lk, "authorization") || strings.Contains(lk, "cookie") ||
				strings.Contains(lk, "psk") || strings.Contains(lk, "jwt") {
				out[k] = "***REDACTED***"
			} else {
				out[k] = redactDiagnosticObject(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactDiagnosticObject(item)
		}
		return out
	default:
		return v
	}
}

func cloneBatchJob(j BatchJob) BatchJob {
	cp := j
	cp.Items = append([]BatchJobItem(nil), j.Items...)
	return cp
}

func uniqueTrimmedStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		v := strings.TrimSpace(s)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
