package gpuagent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExecProcessManagerStartValidation(t *testing.T) {
	m := NewProcessManager()

	// Missing executable should fail with a clear, detailed message.
	missingExe := filepath.Join(t.TempDir(), "missing-miner.exe")
	err := m.Start(MinerConfig{MinerID: "srb", ExePath: missingExe, WorkDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "程序文件不存在或无法访问") {
		t.Fatalf("missing exe error = %v", err)
	}

	// Existing executable with a missing working directory must be rejected
	// before spawning anything.
	dir := t.TempDir()
	exe := filepath.Join(dir, "fake-miner.exe")
	if err := os.WriteFile(exe, []byte("not a real executable"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(dir, "missing-workdir")
	err = m.Start(MinerConfig{MinerID: "srb", ExePath: exe, WorkDir: missingDir})
	if err == nil || !strings.Contains(err.Error(), "工作目录不存在或无法访问") {
		t.Fatalf("missing workdir error = %v", err)
	}
}

func TestProcessManagerReAdoptsPersistedManagedProcess(t *testing.T) {
	dir := t.TempDir()
	store, err := loadStateStore(dir, "gh_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "SRBMiner-MULTI.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	const pid = 4242
	if err := store.SetManagedProcess("SRB", PersistedMinerProcess{PID: pid, StartedAtTs: testNow.Unix()}); err != nil {
		t.Fatal(err)
	}
	oldMatcher := processStatePID
	alive := true
	processStatePID = func(gotPID int, exePath string) pidProbeState {
		if !alive || gotPID != pid || !strings.EqualFold(filepath.Base(exePath), "SRBMiner-MULTI.exe") {
			return pidProbeGone
		}
		return pidProbeRunning
	}
	defer func() {
		alive = false
		processStatePID = oldMatcher
	}()

	m := newProcessManagerWithState(store)
	cfg := MinerConfig{MinerID: "SRB", Kind: "srb", ExePath: exe, WorkDir: dir}
	st := m.Status(cfg)
	if !st.Running || st.External || st.PID != pid {
		t.Fatalf("persisted process not adopted: %+v", st)
	}
	if err := m.Start(cfg); !errors.Is(err, ErrProcessRunning) {
		t.Fatalf("start while adopted must report already running, got %v", err)
	}
	alive = false
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := store.ManagedProcess("SRB"); !ok {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("persisted record was not cleared after process exited")
}

func TestProcessManagerKeepsPersistedRecordOnUnknownProbe(t *testing.T) {
	dir := t.TempDir()
	store, err := loadStateStore(dir, "gh_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "SRBMiner-MULTI.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	const pid = 4343
	if err := store.SetManagedProcess("SRB", PersistedMinerProcess{PID: pid, StartedAtTs: testNow.Unix()}); err != nil {
		t.Fatal(err)
	}
	oldProbe := processStatePID
	state := pidProbeUnknown
	processStatePID = func(gotPID int, exePath string) pidProbeState {
		if gotPID != pid {
			return pidProbeGone
		}
		return state
	}
	defer func() { processStatePID = oldProbe }()

	m := newProcessManagerWithState(store)
	cfg := MinerConfig{MinerID: "SRB", Kind: "srb", ExePath: exe, WorkDir: dir}
	if st := m.Status(cfg); st.Running && !st.External {
		t.Fatalf("must not adopt without a confirmed probe: %+v", st)
	}
	if _, ok := store.ManagedProcess("SRB"); !ok {
		t.Fatal("transient unknown probe deleted the persisted managed process record")
	}

	state = pidProbeRunning
	st := m.Status(cfg)
	if !st.Running || st.External || st.PID != pid {
		t.Fatalf("persisted process not adopted after probe recovered: %+v", st)
	}
}

func TestWatchAdoptedKeepsOwnershipOnUnknownProbe(t *testing.T) {
	dir := t.TempDir()
	store, err := loadStateStore(dir, "gh_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "SRBMiner-MULTI.exe")
	if err := os.WriteFile(exe, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	const pid = 4444
	if err := store.SetManagedProcess("SRB", PersistedMinerProcess{PID: pid, StartedAtTs: testNow.Unix()}); err != nil {
		t.Fatal(err)
	}

	oldProbe := processStatePID
	oldInterval := adoptedPollInterval
	adoptedPollInterval = 5 * time.Millisecond
	defer func() {
		processStatePID = oldProbe
		adoptedPollInterval = oldInterval
	}()
	var mu sync.Mutex
	state := pidProbeRunning
	processStatePID = func(gotPID int, exePath string) pidProbeState {
		mu.Lock()
		defer mu.Unlock()
		if gotPID != pid {
			return pidProbeGone
		}
		return state
	}

	m := newProcessManagerWithState(store)
	execM := m.(*execProcessManager)
	cfg := MinerConfig{MinerID: "SRB", Kind: "srb", ExePath: exe, WorkDir: dir}
	if st := m.Status(cfg); !st.Running || st.External || st.PID != pid {
		t.Fatalf("persisted process not adopted: %+v", st)
	}

	mu.Lock()
	state = pidProbeUnknown
	mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	if _, ok := store.ManagedProcess("SRB"); !ok {
		t.Fatal("transient unknown probe caused watchAdopted to drop the persisted record")
	}
	execM.mu.Lock()
	_, stillTracked := execM.procs["SRB"]
	execM.mu.Unlock()
	if !stillTracked {
		t.Fatal("transient unknown probe removed adopted process from tracking")
	}

	mu.Lock()
	state = pidProbeGone
	mu.Unlock()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, ok := store.ManagedProcess("SRB")
		execM.mu.Lock()
		_, tracked := execM.procs["SRB"]
		execM.mu.Unlock()
		if !ok && !tracked {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("confirmed exit did not clear adopted process")
}
