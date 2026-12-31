package gpuagent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"aerotunnel/internal/gpucontrol"
)

const (
	stateSchemaV1 = "aerotunnel-gpu-agent-state-v1"
	stateFileName = "gpu-agent-state.json"
)

type TemplateRef struct {
	TemplateID string `json:"template_id"`
	Name       string `json:"name,omitempty"`
}

type TuningBaseline struct {
	Backend         string `json:"backend,omitempty"`
	PowerLimitWatts *int64 `json:"power_limit_watts,omitempty"`
	FanMode         string `json:"fan_mode,omitempty"`
	FanPct          *int64 `json:"fan_pct,omitempty"`
	CoreOffsetMHz   *int64 `json:"core_offset_mhz,omitempty"`
	MemOffsetMHz    *int64 `json:"mem_offset_mhz,omitempty"`
	CoreClockReset  bool   `json:"core_clock_reset,omitempty"`
	MemClockReset   bool   `json:"mem_clock_reset,omitempty"`
	CapturedAtTs    int64  `json:"captured_at_ts,omitempty"`
}

type TuningLast struct {
	Code      string `json:"code,omitempty"`
	AppliedAt int64  `json:"applied_at_ts,omitempty"`
}

// PersistedMinerProcess records the PID of a miner started by this Agent so a
// client/Agent restart (for example during an online update) can re-adopt the
// still-running child instead of treating it as an untracked external process.
type PersistedMinerProcess struct {
	PID         int   `json:"pid,omitempty"`
	StartedAtTs int64 `json:"started_at_ts,omitempty"`
}

type agentStateFile struct {
	SchemaVersion    string                           `json:"schema_version"`
	HostID           string                           `json:"host_id"`
	ActiveTemplates  map[string]TemplateRef           `json:"active_templates,omitempty"`
	TuningBaselines  map[string]TuningBaseline        `json:"tuning_baselines,omitempty"`
	TuningLast       map[string]TuningLast            `json:"tuning_last,omitempty"`
	ManagedProcesses map[string]PersistedMinerProcess `json:"managed_processes,omitempty"`
}

type stateStore struct {
	mu   sync.Mutex
	path string
	dir  string
	data agentStateFile
}

func loadStateStore(dir, configuredHostID string) (*stateStore, error) {
	if dir == "" {
		return nil, errors.New("GPU Agent 状态目录为空")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建 GPU Agent 状态目录失败: %w", err)
	}
	s := &stateStore{dir: dir, path: filepath.Join(dir, stateFileName)}
	raw, err := os.ReadFile(s.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取 GPU Agent 状态失败: %w", err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &s.data); err != nil {
			return nil, errors.New("GPU Agent 状态文件格式无效")
		}
		if s.data.SchemaVersion != stateSchemaV1 {
			return nil, errors.New("GPU Agent 状态文件版本不兼容")
		}
	} else {
		s.data.SchemaVersion = stateSchemaV1
	}
	if configuredHostID != "" {
		if s.data.HostID != "" && s.data.HostID != configuredHostID {
			// Explicit config override is authoritative and persisted.
			s.data.HostID = configuredHostID
		} else {
			s.data.HostID = configuredHostID
		}
	}
	if s.data.HostID == "" {
		id, err := newHostID()
		if err != nil {
			return nil, err
		}
		s.data.HostID = id
	}
	if !gpucontrol.ValidHostID(s.data.HostID) {
		return nil, errors.New("GPU Agent host_id 无效")
	}
	if s.data.ActiveTemplates == nil {
		s.data.ActiveTemplates = make(map[string]TemplateRef)
	}
	if s.data.TuningBaselines == nil {
		s.data.TuningBaselines = make(map[string]TuningBaseline)
	}
	if s.data.TuningLast == nil {
		s.data.TuningLast = make(map[string]TuningLast)
	}
	if s.data.ManagedProcesses == nil {
		s.data.ManagedProcesses = make(map[string]PersistedMinerProcess)
	}
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func newHostID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 host_id 失败: %w", err)
	}
	return "gh_" + hex.EncodeToString(buf), nil
}

func (s *stateStore) HostID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.HostID
}

func (s *stateStore) ActiveTemplate(minerID string) TemplateRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.ActiveTemplates[minerID]
}

func (s *stateStore) SetActiveTemplate(minerID string, ref TemplateRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.ActiveTemplates[minerID] = ref
	return s.saveLocked()
}

func (s *stateStore) Baseline(deviceID string) (TuningBaseline, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.data.TuningBaselines[deviceID]
	return b, ok
}

func (s *stateStore) SetBaseline(deviceID string, b TuningBaseline) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.TuningBaselines[deviceID] = b
	return s.saveLocked()
}

func (s *stateStore) DeleteBaseline(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data.TuningBaselines, deviceID)
	delete(s.data.TuningLast, deviceID)
	return s.saveLocked()
}

func (s *stateStore) AllBaselines() map[string]TuningBaseline {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]TuningBaseline, len(s.data.TuningBaselines))
	for k, v := range s.data.TuningBaselines {
		out[k] = v
	}
	return out
}

func (s *stateStore) ManagedProcess(minerID string) (PersistedMinerProcess, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.data.ManagedProcesses[minerID]
	return p, ok
}

func (s *stateStore) SetManagedProcess(minerID string, p PersistedMinerProcess) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ManagedProcesses == nil {
		s.data.ManagedProcesses = make(map[string]PersistedMinerProcess)
	}
	s.data.ManagedProcesses[minerID] = p
	return s.saveLocked()
}

func (s *stateStore) DeleteManagedProcess(minerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.ManagedProcesses[minerID]; !ok {
		return nil
	}
	delete(s.data.ManagedProcesses, minerID)
	return s.saveLocked()
}

func (s *stateStore) Last(deviceID string) (TuningLast, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.data.TuningLast[deviceID]
	return last, ok
}

func (s *stateStore) BaselineExists(deviceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data.TuningBaselines[deviceID]
	return ok
}

func (s *stateStore) SetLast(deviceID string, last TuningLast) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.TuningLast[deviceID] = last
	return s.saveLocked()
}

func (s *stateStore) saveLocked() error {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return errors.New("编码 GPU Agent 状态失败")
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(s.dir, ".gpu-agent-state-*.tmp")
	if err != nil {
		return fmt.Errorf("写入 GPU Agent 状态失败: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, os.ErrPermission) {
		tmp.Close()
		return fmt.Errorf("设置 GPU Agent 状态权限失败: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("写入 GPU Agent 状态失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入 GPU Agent 状态失败: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("保存 GPU Agent 状态失败: %w", err)
	}
	return nil
}
