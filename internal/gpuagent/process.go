package gpuagent

import (
	"errors"
	"fmt"
	"io"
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
}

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
}

func NewProcessManager() ProcessManager {
	return &execProcessManager{
		procs:    make(map[string]*managedProc),
		extCache: make(map[string]extCacheEntry),
		now:      time.Now,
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
	m.mu.Unlock()

	cmd := exec.Command(cfg.ExePath, cfg.Args...)
	hideCommandWindow(cmd)
	cmd.Dir = cfg.WorkDir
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
	m.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		m.mu.Lock()
		p.exited = true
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
		_ = p.cmd.Process.Kill()
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
			return errors.New("停止矿工进程超时")
		}
	}
	m.mu.Lock()
	delete(m.procs, cfg.MinerID)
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
