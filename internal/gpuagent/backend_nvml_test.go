//go:build windows

package gpuagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"aerotunnel/internal/gpucontrol"
)

type fakeNVMLSession struct {
	mu sync.Mutex

	count     int
	handles   map[int]uintptr
	gpcOff    int32
	memOff    int32
	fanCount  int
	fanSpeed  int
	fanPolicy int

	hasPower   bool
	hasGpc     bool
	hasMem     bool
	hasFan     bool
	hasGpuLock bool
	hasMemLock bool

	failSetFan   bool
	failMemLock  bool
	failMemReset bool
	runner       *fakeNvidiaRunner
	calls        []string
}

func newFakeNVMLSession() *fakeNVMLSession {
	return &fakeNVMLSession{
		count:      1,
		handles:    map[int]uintptr{0: 0x1001},
		gpcOff:     120,
		memOff:     -250,
		fanCount:   1,
		fanSpeed:   45,
		fanPolicy:  nvmlFanPolicyAuto,
		hasPower:   true,
		hasGpc:     true,
		hasMem:     true,
		hasFan:     true,
		hasGpuLock: true,
		hasMemLock: true,
	}
}

func (f *fakeNVMLSession) record(format string, args ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

func (f *fakeNVMLSession) Close() {}

func (f *fakeNVMLSession) Count() (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count, nil
}

func (f *fakeNVMLSession) HandleByIndex(index int) (uintptr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.handles[index]
	if !ok {
		return 0, errors.New("no handle")
	}
	return h, nil
}

func (f *fakeNVMLSession) HasPowerLimit() bool { return f.hasPower }

func (f *fakeNVMLSession) SetPowerLimitW(handle uintptr, watts int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runner != nil {
		f.runner.mu.Lock()
		f.runner.watts = int(watts)
		f.runner.mu.Unlock()
	}
	f.record("power:%d", watts)
	return nil
}

func (f *fakeNVMLSession) HasGpcOffset() bool { return f.hasGpc }

func (f *fakeNVMLSession) GetGpcClkOffset(handle uintptr) (int32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasGpc {
		return 0, ErrTuningUnsupported
	}
	return f.gpcOff, nil
}

func (f *fakeNVMLSession) SetGpcClkOffset(handle uintptr, offset int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasGpc {
		return ErrTuningUnsupported
	}
	f.gpcOff = offset
	f.record("gpc:%d", offset)
	return nil
}

func (f *fakeNVMLSession) HasMemOffset() bool { return f.hasMem }

func (f *fakeNVMLSession) GetMemClkOffset(handle uintptr) (int32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasMem {
		return 0, ErrTuningUnsupported
	}
	return f.memOff, nil
}

func (f *fakeNVMLSession) SetMemClkOffset(handle uintptr, offset int32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasMem {
		return ErrTuningUnsupported
	}
	f.memOff = offset
	f.record("mem:%d", offset)
	return nil
}

func (f *fakeNVMLSession) HasFanControl() bool { return f.hasFan }

func (f *fakeNVMLSession) FanCount(handle uintptr) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fanCount, nil
}

func (f *fakeNVMLSession) GetFanSpeed(handle uintptr, fan int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasFan {
		return 0, ErrTuningUnsupported
	}
	return f.fanSpeed, nil
}

func (f *fakeNVMLSession) GetFanPolicy(handle uintptr, fan int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasFan {
		return 0, ErrTuningUnsupported
	}
	return f.fanPolicy, nil
}

func (f *fakeNVMLSession) SetFanPolicy(handle uintptr, fan int, policy int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.hasFan {
		return ErrTuningUnsupported
	}
	f.fanPolicy = policy
	f.record("fanpolicy:%d:%d", fan, policy)
	return nil
}

func (f *fakeNVMLSession) SetFanSpeed(handle uintptr, fan int, pct int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSetFan {
		return errors.New("fan control denied")
	}
	f.fanSpeed = pct
	f.record("fanspeed:%d:%d", fan, pct)
	return nil
}

func (f *fakeNVMLSession) SetDefaultFanSpeed(handle uintptr, fan int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("fandefault:%d", fan)
	return nil
}

func (f *fakeNVMLSession) HasGpuLock() bool { return f.hasGpuLock }

func (f *fakeNVMLSession) SetGpuLockedClocks(handle uintptr, minMHz, maxMHz int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("gpulock:%d-%d", minMHz, maxMHz)
	return nil
}

func (f *fakeNVMLSession) ResetGpuLockedClocks(handle uintptr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("gpureset")
	return nil
}

func (f *fakeNVMLSession) HasMemLock() bool { return f.hasMemLock }

func (f *fakeNVMLSession) SetMemLockedClocks(handle uintptr, minMHz, maxMHz int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failMemLock {
		return ErrTuningUnsupported
	}
	f.record("memlock:%d-%d", minMHz, maxMHz)
	return nil
}

func (f *fakeNVMLSession) ResetMemLockedClocks(handle uintptr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failMemReset {
		return ErrTuningUnsupported
	}
	f.record("memreset")
	return nil
}

func (f *fakeNVMLSession) callLog() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "|")
}

func newFakeNVMLBackend(fake *fakeNvidiaRunner, sess *fakeNVMLSession) *NVMLBackend {
	return &NVMLBackend{
		Runner: fake,
		open: func() (nvmlSession, error) {
			if sess == nil {
				return nil, errors.New("nvml.dll missing")
			}
			return sess, nil
		},
	}
}

func TestNVMLBackendProbeCapabilities(t *testing.T) {
	runner := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	sess := newFakeNVMLSession()
	sess.gpcOff = 120
	sess.memOff = -250
	sess.fanPolicy = nvmlFanPolicyManual
	be := newFakeNVMLBackend(runner, sess)

	devs, err := be.Probe(context.Background())
	if err != nil || len(devs) != 1 {
		t.Fatalf("probe: devs=%+v err=%v", devs, err)
	}
	d := devs[0]
	if d.DeviceID != "nvidia:0" || d.CoreOffsetMHz == nil || *d.CoreOffsetMHz != 120 ||
		d.MemOffsetMHz == nil || *d.MemOffsetMHz != -250 || d.FanMode != "manual" {
		t.Fatalf("nvml enriched fields: %+v", d)
	}
	caps := d.TuningCaps
	if caps.PowerLimit == nil || caps.PowerLimit.Backend != "nvml" || caps.PowerLimit.Min != 100 || caps.PowerLimit.Max != 250 ||
		caps.Fan == nil || caps.Fan.Min != 25 || caps.Fan.Max != 100 || caps.Fan.Backend != "nvml" ||
		caps.CoreClockOffset == nil || caps.CoreClockOffset.Min != -500 || caps.CoreClockOffset.Max != 300 ||
		caps.MemClockOffset == nil || caps.MemClockOffset.Min != -1000 || caps.MemClockOffset.Max != 1500 ||
		caps.CoreClockLock == nil || caps.MemClockLock == nil || !caps.Reset {
		t.Fatalf("nvml caps: %+v", caps)
	}
}

func TestNVMLBackendFallbackWhenUnavailable(t *testing.T) {
	runner := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	be := newFakeNVMLBackend(runner, nil)
	devs, err := be.Probe(context.Background())
	if err != nil || len(devs) != 0 {
		t.Fatalf("missing nvml should fall back, got devs=%+v err=%v", devs, err)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{PowerLimitWatts: i64(180)}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("apply without nvml err=%v", err)
	}
}

func TestNVMLBackendUnsupportedOffsetsNotAdvertised(t *testing.T) {
	runner := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	sess := newFakeNVMLSession()
	sess.hasGpc = false
	sess.hasMem = false
	be := newFakeNVMLBackend(runner, sess)
	devs, err := be.Probe(context.Background())
	if err != nil || len(devs) != 1 {
		t.Fatalf("probe: %+v %v", devs, err)
	}
	if devs[0].TuningCaps.CoreClockOffset != nil || devs[0].TuningCaps.MemClockOffset != nil ||
		devs[0].CoreOffsetMHz != nil || devs[0].MemOffsetMHz != nil {
		t.Fatalf("unsupported offsets advertised: %+v", devs[0])
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{CoreOffsetMHz: i64(50)}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("offset apply err=%v", err)
	}
}

func TestNVMLBackendApplyRestoreCalls(t *testing.T) {
	runner := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	sess := newFakeNVMLSession()
	sess.fanCount = 2
	be := newFakeNVMLBackend(runner, sess)

	req := TuningRequest{
		PowerLimitWatts:  i64(180),
		FanMode:          "manual",
		FanPercent:       i64(60),
		CoreOffsetMHz:    i64(80),
		MemOffsetMHz:     i64(500),
		CoreClockLockMHz: i64(1470),
		MemClockLockMHz:  i64(5001),
	}
	if err := be.Apply(context.Background(), "nvidia:0", req); err != nil {
		t.Fatalf("apply: %v", err)
	}
	want := "power:180|fanpolicy:0:1|fanspeed:0:60|fanpolicy:1:1|fanspeed:1:60|gpc:80|mem:500|gpulock:1470-1470|memlock:5001-5001"
	if got := sess.callLog(); got != want {
		t.Fatalf("apply calls:\n got %s\nwant %s", got, want)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{FanMode: "auto"}); err != nil {
		t.Fatalf("auto fan: %v", err)
	}
	if got := sess.callLog(); !strings.HasSuffix(got, "fanpolicy:0:0|fandefault:0|fanpolicy:1:0|fandefault:1") {
		t.Fatalf("auto fan calls: %s", got)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{CoreOffsetMHz: i64(400)}); !errors.Is(err, ErrTuningInvalid) {
		t.Fatalf("out of range offset err=%v", err)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{FanMode: "manual", FanPercent: i64(20)}); !errors.Is(err, ErrTuningInvalid) {
		t.Fatalf("fan below safety floor err=%v", err)
	}

	sess.calls = nil
	sess.fanPolicy = nvmlFanPolicyAuto
	baseline := TuningBaseline{
		PowerLimitWatts: i64(200),
		FanMode:         "auto",
		FanPct:          i64(45),
		CoreOffsetMHz:   i64(0),
		MemOffsetMHz:    i64(-100),
		CoreClockReset:  true,
		MemClockReset:   true,
	}
	if err := be.Restore(context.Background(), "nvidia:0", baseline); err != nil {
		t.Fatalf("restore: %v", err)
	}
	wantRestore := "power:200|fanpolicy:0:0|fandefault:0|fanpolicy:1:0|fandefault:1|gpc:0|mem:-100|gpureset|memreset"
	if got := sess.callLog(); got != wantRestore {
		t.Fatalf("restore calls:\n got %s\nwant %s", got, wantRestore)
	}
	if err := be.Restore(context.Background(), "nvidia:0", TuningBaseline{}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("empty restore err=%v", err)
	}
}

func TestNVMLBackendUnsupportedMemLockMarkedAndRollbackTolerant(t *testing.T) {
	runner := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	sess := newFakeNVMLSession()
	sess.failMemLock = true
	sess.failMemReset = true
	sess.runner = runner
	be := newFakeNVMLBackend(runner, sess)

	devs, err := be.Probe(context.Background())
	if err != nil || len(devs) != 1 || devs[0].TuningCaps.MemClockLock == nil {
		t.Fatalf("initial mem lock capability: %+v err=%v", devs, err)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{MemClockLockMHz: i64(5001)}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("unsupported mem lock apply err=%v", err)
	}
	devs, err = be.Probe(context.Background())
	if err != nil || len(devs) != 1 || devs[0].TuningCaps.MemClockLock != nil {
		t.Fatalf("unsupported mem lock should be hidden after probe: %+v err=%v", devs, err)
	}
	if err := be.Restore(context.Background(), "nvidia:0", TuningBaseline{PowerLimitWatts: i64(200), MemClockReset: true}); err != nil {
		t.Fatalf("restore should ignore unsupported reset: %v", err)
	}
	if runner.watts != 200 {
		t.Fatalf("power baseline not restored: %d", runner.watts)
	}

	// End-to-end agent rollback: unsupported mem lock must not turn a normal
	// power-limit apply failure into rollback_failed.
	runner2 := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	sess2 := newFakeNVMLSession()
	sess2.failMemLock = true
	sess2.failMemReset = true
	sess2.runner = runner2
	be2 := newFakeNVMLBackend(runner2, sess2)
	env := newTestAgent(t, func(c *AgentConfig) {
		c.AllowTuning = true
		c.TuningGuards = TuningGuards{MinPowerLimitWatts: 50, MaxPowerLimitWatts: 1000}
	}, Options{Runner: runner2, Backends: []TuningBackend{be2}})
	res := env.agent.applyTuning(context.Background(), gpucontrol.TuningApplyRequest{
		DeviceID: "nvidia:0", PowerLimitWatts: i64(125), MemClockLockMHz: i64(5001),
	})
	if res.Status != gpucontrol.ResultFailed || res.Code != "apply_failed_rolled_back" || !res.RolledBack {
		t.Fatalf("agent rollback result: %+v", res)
	}
	if runner2.watts != 200 {
		t.Fatalf("agent rollback did not restore power: %d", runner2.watts)
	}
	inv := env.agent.collectInventory(context.Background())
	if g := inv.Hosts[0].GPUs[0]; g.TuningCaps.MemClockLock != nil {
		t.Fatalf("inventory still advertises unsupported mem lock: %+v", g.TuningCaps)
	}
}

func TestNVMLBackendAgentApplyReadbackAndOCState(t *testing.T) {
	runner := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	sess := newFakeNVMLSession()
	sess.fanCount = 1
	sess.runner = runner
	be := newFakeNVMLBackend(runner, sess)
	// Keep CSV fan speed synchronized with fake NVML so readback can verify.
	env := newTestAgent(t, func(c *AgentConfig) {
		c.AllowTuning = true
		c.TuningGuards = TuningGuards{MinPowerLimitWatts: 50, MaxPowerLimitWatts: 1000, AllowedDevices: []string{"nvidia:0"}}
	}, Options{
		Runner:   runner,
		Backends: []TuningBackend{be},
	})
	// Initial inventory reports baseline status and NVML fields.
	inv := env.agent.collectInventory(context.Background())
	if len(inv.Hosts) != 1 || len(inv.Hosts[0].GPUs) != 1 {
		t.Fatalf("inventory: %+v", inv)
	}
	g := inv.Hosts[0].GPUs[0]
	if g.OCState != "baseline" || g.CoreOffsetMHz == nil || g.MemOffsetMHz == nil || g.TuningCaps.CoreClockOffset == nil {
		t.Fatalf("initial oc state: %+v", g)
	}

	// Apply offsets + power through the agent; readback checks NVML offsets.
	res := env.agent.applyTuning(context.Background(), gpucontrol.TuningApplyRequest{
		DeviceID: "nvidia:0", PowerLimitWatts: i64(180), CoreOffsetMHz: i64(60), MemOffsetMHz: i64(300),
	})
	if res.Status != gpucontrol.ResultOK || res.Code != "applied" {
		t.Fatalf("apply nvml tuning: %+v", res)
	}
	base, ok := env.agent.state.Baseline("nvidia:0")
	if !ok || base.CoreOffsetMHz == nil || *base.CoreOffsetMHz != 120 || base.MemOffsetMHz == nil || *base.MemOffsetMHz != -250 {
		t.Fatalf("baseline offsets: %+v", base)
	}
	inv = env.agent.collectInventory(context.Background())
	if g := inv.Hosts[0].GPUs[0]; g.OCState != "applied" || g.CoreOffsetMHz == nil || *g.CoreOffsetMHz != 60 {
		t.Fatalf("applied oc state: %+v", g)
	}
	res = env.agent.resetTuning(context.Background(), gpucontrol.TuningResetRequest{DeviceID: "nvidia:0"})
	if res.Status != gpucontrol.ResultOK || res.Code != "reset_ok" {
		t.Fatalf("reset nvml tuning: %+v", res)
	}
	if sess.gpcOff != 120 || sess.memOff != -250 {
		t.Fatalf("offsets not restored: gpc=%d mem=%d", sess.gpcOff, sess.memOff)
	}
	inv = env.agent.collectInventory(context.Background())
	if g := inv.Hosts[0].GPUs[0]; g.OCState != "baseline" {
		t.Fatalf("reset oc state: %+v", g)
	}
}
