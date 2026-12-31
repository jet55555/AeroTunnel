package gpuagent

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	ErrProcessRunning    = errors.New("矿工进程已在运行")
	ErrProcessNotRunning = errors.New("矿工进程未运行")
	ErrExternalProcess   = errors.New("外部启动的矿工进程不受 Agent 管理")
)

type ProcessStatus struct {
	Running     bool
	PID         int
	External    bool
	StartedAtTs int64
}

// ProcessManager manages only miner instances explicitly declared in the
// Agent configuration. Tests inject a fake implementation.
type ProcessManager interface {
	Status(cfg MinerConfig) ProcessStatus
	Start(cfg MinerConfig) error
	Stop(cfg MinerConfig) error
}

type managedProc struct {
	cmd       *exec.Cmd
	pid       int
	startedAt time.Time
	done      chan struct{}
	exited    bool
	adopted   bool
}

// pidProbeState is the tri-state result of checking a persisted miner PID.
// A transient query failure must return pidProbeUnknown instead of pidProbeGone
// so the Agent never drops ownership of a still-running miner process.
type pidProbeState int

const (
	pidProbeGone pidProbeState = iota
	pidProbeRunning
	pidProbeUnknown
)

// processStatePID is overridable in tests.
var processStatePID = detectProcessStatePID

// adoptedPollInterval is overridable in tests.
var adoptedPollInterval = time.Second

type extCacheEntry struct {
	running bool
	checked time.Time
}

type execProcessManager struct {
	opMu     sync.Mutex
	mu       sync.Mutex
	procs    map[string]*managedProc
	extCache map[string]extCacheEntry
	now      func() time.Time
	state    *stateStore
}

func NewProcessManager() ProcessManager {
	return newProcessManagerWithState(nil)
}

func newProcessManagerWithState(state *stateStore) ProcessManager {
	return &execProcessManager{
		procs:    make(map[string]*managedProc),
		extCache: make(map[string]extCacheEntry),
		now:      time.Now,
		state:    state,
	}
}

// persistedLocked re-adopts a miner process that was started by a previous
// Agent instance (for example before an online client update restarted the
// client). Caller must hold m.mu.
func (m *execProcessManager) persistedLocked(cfg MinerConfig) *managedProc {
	if m.state == nil {
		return nil
	}
	rec, ok := m.state.ManagedProcess(cfg.MinerID)
	if !ok || rec.PID <= 0 {
		return nil
	}
	exePath := strings.TrimSpace(cfg.ExePath)
	if exePath == "" {
		_ = m.state.DeleteManagedProcess(cfg.MinerID)
		return nil
	}
	switch processStatePID(rec.PID, exePath) {
	case pidProbeRunning:
		// Continue below to adopt the still-running process.
	case pidProbeUnknown:
		// Transient probe failure: keep the persisted record for a later retry
		// instead of permanently turning the miner into an external process.
		return nil
	default:
		_ = m.state.DeleteManagedProcess(cfg.MinerID)
		return nil
	}
	started := m.now()
	if rec.StartedAtTs > 0 {
		started = time.Unix(rec.StartedAtTs, 0)
	}
	p := &managedProc{pid: rec.PID, startedAt: started, adopted: true, done: make(chan struct{})}
	m.procs[cfg.MinerID] = p
	go m.watchAdopted(cfg.MinerID, p, exePath)
	return p
}

func (m *execProcessManager) watchAdopted(minerID string, p *managedProc, exePath string) {
	interval := adoptedPollInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		switch processStatePID(p.pid, exePath) {
		case pidProbeRunning, pidProbeUnknown:
			// Running, or a transient probe failure: keep ownership and retry.
			// Only a confirmed exit/mismatch clears the persisted record.
			continue
		}
		m.mu.Lock()
		if cur, ok := m.procs[minerID]; ok && cur == p {
			p.exited = true
			delete(m.procs, minerID)
			if m.state != nil {
				_ = m.state.DeleteManagedProcess(minerID)
			}
		}
		m.mu.Unlock()
		close(p.done)
		return
	}
}

func (m *execProcessManager) Start(cfg MinerConfig) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	if p, ok := m.procs[cfg.MinerID]; ok {
		if !p.exited {
			m.mu.Unlock()
			return ErrProcessRunning
		}
		delete(m.procs, cfg.MinerID)
	}
	if p := m.persistedLocked(cfg); p != nil {
		m.mu.Unlock()
		return ErrProcessRunning
	}
	m.mu.Unlock()

	exePath := strings.TrimSpace(cfg.ExePath)
	if exePath == "" {
		return fmt.Errorf("启动矿工进程失败: 未配置可执行程序路径")
	}
	if info, err := os.Stat(exePath); err != nil {
		return fmt.Errorf("启动矿工进程失败: 程序文件不存在或无法访问（%s）: %w", exePath, err)
	} else if info.IsDir() {
		return fmt.Errorf("启动矿工进程失败: 可执行程序路径指向了目录（%s）", exePath)
	}
	workDir := strings.TrimSpace(cfg.WorkDir)
	if workDir != "" {
		if info, err := os.Stat(workDir); err != nil {
			return fmt.Errorf("启动矿工进程失败: 工作目录不存在或无法访问（%s）: %w", workDir, err)
		} else if !info.IsDir() {
			return fmt.Errorf("启动矿工进程失败: 工作目录路径不是目录（%s）", workDir)
		}
	}
	cmd := exec.Command(exePath, cfg.Args...)
	hideCommandWindow(cmd)
	cmd.Dir = workDir
	// Miner stdout/stderr may contain pool credentials or wallet addresses, so
	// it is intentionally discarded rather than logged.
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动矿工进程失败: %w", err)
	}
	p := &managedProc{
		cmd:       cmd,
		pid:       cmd.Process.Pid,
		startedAt: m.now(),
		done:      make(chan struct{}),
	}
	m.mu.Lock()
	m.procs[cfg.MinerID] = p
	if m.state != nil {
		_ = m.state.SetManagedProcess(cfg.MinerID, PersistedMinerProcess{PID: p.pid, StartedAtTs: p.startedAt.Unix()})
	}
	m.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		m.mu.Lock()
		p.exited = true
		if cur, ok := m.procs[cfg.MinerID]; ok && cur == p {
			delete(m.procs, cfg.MinerID)
			if m.state != nil {
				_ = m.state.DeleteManagedProcess(cfg.MinerID)
			}
		}
		m.mu.Unlock()
		close(p.done)
	}()
	return nil
}

func (m *execProcessManager) Stop(cfg MinerConfig) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.Lock()
	p, ok := m.procs[cfg.MinerID]
	if ok && p.exited {
		delete(m.procs, cfg.MinerID)
		p, ok = nil, false
	}
	if !ok {
		p = m.persistedLocked(cfg)
		ok = p != nil
	}
	m.mu.Unlock()
	if !ok {
		if m.externalRunning(cfg) {
			return ErrExternalProcess
		}
		return ErrProcessNotRunning
	}
	_ = killProcessTree(p.pid)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		if p.cmd != nil && p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
			return errors.New("停止矿工进程超时")
		}
	}
	m.mu.Lock()
	if cur, exists := m.procs[cfg.MinerID]; exists && cur == p {
		delete(m.procs, cfg.MinerID)
	}
	if m.state != nil {
		_ = m.state.DeleteManagedProcess(cfg.MinerID)
	}
	m.mu.Unlock()
	return nil
}

func (m *execProcessManager) Status(cfg MinerConfig) ProcessStatus {
	m.mu.Lock()
	if p, ok := m.procs[cfg.MinerID]; ok {
		if !p.exited {
			st := ProcessStatus{Running: true, PID: p.pid, StartedAtTs: p.startedAt.Unix()}
			m.mu.Unlock()
			return st
		}
		delete(m.procs, cfg.MinerID)
	}
	if p := m.persistedLocked(cfg); p != nil {
		st := ProcessStatus{Running: true, PID: p.pid, StartedAtTs: p.startedAt.Unix()}
		m.mu.Unlock()
		return st
	}
	m.mu.Unlock()
	if m.externalRunning(cfg) {
		return ProcessStatus{Running: true, External: true}
	}
	return ProcessStatus{}
}

func (m *execProcessManager) externalRunning(cfg MinerConfig) bool {
	key := strings.ToLower(filepath.Base(cfg.ExePath))
	if key == "" {
		return false
	}
	now := m.now()
	m.mu.Lock()
	if e, ok := m.extCache[cfg.MinerID]; ok && now.Sub(e.checked) < 3*time.Second {
		m.mu.Unlock()
		return e.running
	}
	m.mu.Unlock()
	running := detectExternalProcess(cfg)
	m.mu.Lock()
	m.extCache[cfg.MinerID] = extCacheEntry{running: running, checked: now}
	m.mu.Unlock()
	return running
}

// parseTasklistOutput matches the CSV output of `tasklist /FO CSV /NH` for the
// given executable base name.
func parseTasklistOutput(output, exeBase string) bool {
	exeBase = strings.ToLower(strings.TrimSpace(exeBase))
	if exeBase == "" {
		return false
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "INFO:") {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "\""+exeBase+"\"") || strings.HasPrefix(lower, exeBase+",") {
			return true
		}
	}
	return false
}
