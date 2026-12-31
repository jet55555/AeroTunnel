package gpuagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"aerotunnel/internal/gpucontrol"
)

type fakeNvidiaRunner struct {
	mu             sync.Mutex
	watts          int
	minW           int
	maxW           int
	currentLimitNA bool
	failProbe      bool
	failNextApply  bool
	failAllPower   bool
	ignoreApply    bool
	calls          [][]string
	plCalls        []int
	lockCalls      []string
	failNextLock   bool
}

func (f *fakeNvidiaRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "amd-smi" {
		return "", "", errors.New("amd-smi not installed")
	}
	if name != "nvidia-smi" {
		return "", "", errors.New("unexpected command")
	}
	f.calls = append(f.calls, append([]string{name}, args...))
	if len(args) == 0 {
		return "", "", errors.New("no args")
	}
	if strings.HasPrefix(args[0], "--query-gpu=") {
		if f.failProbe {
			return "", "", errors.New("probe failed")
		}
		limit := fmt.Sprintf("%d", f.watts)
		if f.currentLimitNA {
			limit = "[N/A]"
		}
		out := fmt.Sprintf("0, NVIDIA GeForce RTX 4070, 551.00, 12288, 60, 45, 120.5, %s, %d, %d, 80, 2500, 10500\n", limit, f.minW, f.maxW)
		return out, "", nil
	}
	if len(args) == 4 && args[0] == "-i" && args[1] == "0" && args[2] == "-pl" {
		w, err := strconv.Atoi(args[3])
		if err != nil {
			return "", "", errors.New("bad watts")
		}
		f.plCalls = append(f.plCalls, w)
		if f.failAllPower {
			return "", "", errors.New("power limit command failed")
		}
		if f.failNextApply {
			f.failNextApply = false
			return "", "", errors.New("power limit command failed once")
		}
		if !f.ignoreApply {
			f.watts = w
		}
		return "Power limit changed", "", nil
	}
	if len(args) == 4 && args[0] == "-i" && args[1] == "0" && (args[2] == "-lgc" || args[2] == "-lmc") {
		f.lockCalls = append(f.lockCalls, args[2]+" "+args[3])
		if f.failNextLock {
			f.failNextLock = false
			return "", "", errors.New("clock lock command failed once")
		}
		return "Clock lock changed", "", nil
	}
	if len(args) == 3 && (args[0] == "-i" && args[1] == "0") && (args[2] == "-rgc" || args[2] == "-rmc") {
		f.lockCalls = append(f.lockCalls, args[2])
		return "Clock lock reset", "", nil
	}
	return "", "", errors.New("unexpected nvidia-smi args")
}

func (f *fakeNvidiaRunner) PLCalls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.plCalls...)
}

func (f *fakeNvidiaRunner) LockCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lockCalls...)
}

func newTuningEnv(t *testing.T, fake *fakeNvidiaRunner, mutate func(*AgentConfig)) *testAgentEnv {
	t.Helper()
	return newTestAgent(t, func(c *AgentConfig) {
		c.AllowTuning = true
		c.TuningGuards = TuningGuards{
			MinPowerLimitWatts: 50,
			MaxPowerLimitWatts: 1000,
			AllowedDevices:     []string{"nvidia:0", "nvidia:9"},
		}
		if mutate != nil {
			mutate(c)
		}
	}, Options{
		Runner: fake,
		Backends: []TuningBackend{
			&NVIDIASMIBackend{Runner: fake},
			&AMDSMIBackend{Runner: fake},
		},
	})
}

func tuningBody(t *testing.T, req any) []byte {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func i64(v int64) *int64 { return &v }

func TestTuningDisabledGates(t *testing.T) {
	env := newTestAgent(t, nil, Options{})
	body := tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)})
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", body, testNow)
	if res.status != 403 || res.resp.OK || res.resp.ErrorCode != "tuning_disabled" {
		t.Fatalf("apply gate off: %+v", res)
	}
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", []byte(`{}`), testNow)
	if res.status != 403 || res.resp.OK || res.resp.ErrorCode != "tuning_disabled" {
		t.Fatalf("reset gate off: %+v", res)
	}
}

func TestTuningProfileClockLockBaselineRollbackAndReset(t *testing.T) {
	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	env := newTuningEnv(t, fake, nil)

	// Failure during lock apply rolls back the power baseline and resets locks.
	fake.mu.Lock()
	fake.failNextLock = true
	fake.mu.Unlock()
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{
		DeviceID: "nvidia:0", PowerLimitWatts: i64(180), CoreClockLockMHz: i64(1470), MemClockLockMHz: i64(5001),
	}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultFailed ||
		res.resp.Result.Code != "apply_failed_rolled_back" || !res.resp.Result.RolledBack {
		t.Fatalf("lock apply failure rollback: %+v", res)
	}
	if fake.watts != 200 {
		t.Fatalf("watts changed on failed lock apply: %d", fake.watts)
	}
	if got := strings.Join(fake.LockCalls(), "|"); got != "-lgc 1470,1470|-rgc|-rmc" {
		t.Fatalf("rollback lock calls: %s", got)
	}
	base, ok := env.agent.state.Baseline("nvidia:0")
	if !ok || !base.CoreClockReset || !base.MemClockReset || base.PowerLimitWatts == nil || *base.PowerLimitWatts != 200 {
		t.Fatalf("baseline after failed lock apply: %+v", base)
	}

	// Successful combined profile apply then reset uses -rgc/-rmc and restores power.
	fake.mu.Lock()
	fake.lockCalls = nil
	fake.mu.Unlock()
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{
		DeviceID: "nvidia:0", PowerLimitWatts: i64(180), CoreClockLockMHz: i64(1470), MemClockLockMHz: i64(5001),
	}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || res.resp.Result.Code != "applied" {
		t.Fatalf("lock apply: %+v", res)
	}
	fake.mu.Lock()
	fake.lockCalls = nil
	fake.mu.Unlock()
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", tuningBody(t, gpucontrol.TuningResetRequest{DeviceID: "nvidia:0"}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || fake.watts != 200 {
		t.Fatalf("lock reset: %+v watts=%d", res, fake.watts)
	}
	if got := strings.Join(fake.LockCalls(), "|"); got != "-rgc|-rmc" {
		t.Fatalf("reset lock calls: %s", got)
	}
	if _, ok := env.agent.state.Baseline("nvidia:0"); ok {
		t.Fatal("baseline not cleared after lock reset")
	}
}

func TestTuningValidationAndGuards(t *testing.T) {
	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	env := newTuningEnv(t, fake, nil)

	// Malformed JSON.
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", []byte(`{bad`), testNow)
	if res.status != 400 || res.resp.ErrorCode != "invalid_request" {
		t.Fatalf("malformed json: %+v", res)
	}
	// Coarse validation failure.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(49)}), testNow)
	if res.status != 400 || res.resp.ErrorCode != "invalid_params" {
		t.Fatalf("coarse invalid: %+v", res)
	}
	// Device not in allowlist.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:1", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultFailed || res.resp.Result.Code != "device_not_allowed" {
		t.Fatalf("device not allowed: %+v", res)
	}
	if len(fake.PLCalls()) != 0 {
		t.Fatalf("command sent for disallowed device: %+v", fake.PLCalls())
	}
	// Device allowed but not present.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:9", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "device_not_found" {
		t.Fatalf("device not found: %+v", res)
	}
	// Probed range violations.
	for _, watts := range []int64{90, 260} {
		res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(watts)}), testNow)
		if res.resp.Result == nil || res.resp.Result.Code != "out_of_range" {
			t.Fatalf("watts %d expected out_of_range: %+v", watts, res)
		}
	}
	// Guard max tighter than probed max.
	env.agent.cfg.TuningGuards.MaxPowerLimitWatts = 150
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "out_of_range" {
		t.Fatalf("guard max not enforced: %+v", res)
	}
	env.agent.cfg.TuningGuards.MaxPowerLimitWatts = 1000
	// Unsupported capabilities.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", FanMode: "manual", FanPercent: i64(60)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "capability_unsupported" {
		t.Fatalf("fan unsupported: %+v", res)
	}
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", CoreOffsetMHz: i64(50)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "capability_unsupported" {
		t.Fatalf("clock offset unsupported: %+v", res)
	}
	// Baseline unavailable (current power limit reported as N/A).
	fake.mu.Lock()
	fake.currentLimitNA = true
	fake.mu.Unlock()
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "baseline_unavailable" {
		t.Fatalf("baseline unavailable: %+v", res)
	}
	if len(fake.PLCalls()) != 0 {
		t.Fatalf("power limit command sent despite invalid baseline: %+v", fake.PLCalls())
	}
}

func TestTuningEmptyAllowedDevicesAllowsProbedDevice(t *testing.T) {
	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	env := newTuningEnv(t, fake, func(c *AgentConfig) {
		c.TuningGuards.AllowedDevices = nil
	})
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || res.resp.Result.Code != "applied" {
		t.Fatalf("empty allowed_devices should allow probed device: %+v", res)
	}
	if fake.watts != 180 {
		t.Fatalf("power limit not applied: %d", fake.watts)
	}

	// A non-empty whitelist remains strict.
	env2 := newTuningEnv(t, fake, func(c *AgentConfig) {
		c.TuningGuards.AllowedDevices = []string{"nvidia:1"}
	})
	res2 := doSignedRequest(t, env2.server.URL, env2.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(170)}), testNow)
	if res2.resp.Result == nil || res2.resp.Result.Code != "device_not_allowed" {
		t.Fatalf("explicit whitelist should still reject: %+v", res2)
	}
}

func TestTuningApplySuccessAndReset(t *testing.T) {
	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	env := newTuningEnv(t, fake, nil)

	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.status != 200 || !res.resp.OK || res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK ||
		res.resp.Result.Code != "applied" || res.resp.Result.RolledBack {
		t.Fatalf("apply success: %+v", res)
	}
	if fake.watts != 180 || len(fake.PLCalls()) != 1 || fake.PLCalls()[0] != 180 {
		t.Fatalf("apply command/state: watts=%d calls=%v", fake.watts, fake.PLCalls())
	}
	base, ok := env.agent.state.Baseline("nvidia:0")
	if !ok || base.PowerLimitWatts == nil || *base.PowerLimitWatts != 200 || base.Backend != "nvidia-smi" {
		t.Fatalf("baseline after apply: %+v ok=%v", base, ok)
	}
	// Second apply keeps the original baseline.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(170)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "applied" || fake.watts != 170 {
		t.Fatalf("second apply: %+v watts=%d", res, fake.watts)
	}
	base2, _ := env.agent.state.Baseline("nvidia:0")
	if base2.PowerLimitWatts == nil || *base2.PowerLimitWatts != 200 {
		t.Fatalf("baseline overwritten: %+v", base2)
	}

	// Inventory shows probed capabilities.
	inv := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/inventory", nil, testNow)
	host := inv.resp.Inventory.Hosts[0]
	if !host.Capabilities.Tuning {
		t.Fatalf("tuning capability missing: %+v", host.Capabilities)
	}
	foundNvidia := false
	for _, b := range host.Capabilities.TuningBackends {
		if b == "nvidia-smi" {
			foundNvidia = true
		}
	}
	if !foundNvidia || len(host.GPUs) != 1 || host.GPUs[0].TuningCaps.PowerLimit == nil ||
		host.GPUs[0].TuningCaps.PowerLimit.Min != 100 || host.GPUs[0].TuningCaps.PowerLimit.Max != 250 {
		t.Fatalf("inventory tuning caps: %+v", host.GPUs)
	}

	// Reset target device restores original baseline.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", tuningBody(t, gpucontrol.TuningResetRequest{DeviceID: "nvidia:0"}), testNow)
	if res.status != 200 || !res.resp.OK || res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || res.resp.Result.Code != "reset_ok" {
		t.Fatalf("reset: %+v", res)
	}
	if fake.watts != 200 {
		t.Fatalf("reset did not restore watts: %d", fake.watts)
	}
	if _, ok := env.agent.state.Baseline("nvidia:0"); ok {
		t.Fatal("baseline not cleared after reset")
	}
	calls := fake.PLCalls()
	if calls[len(calls)-1] != 200 {
		t.Fatalf("reset power command: %v", calls)
	}
	// Reset again without baseline fails explicitly.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", tuningBody(t, gpucontrol.TuningResetRequest{DeviceID: "nvidia:0"}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "baseline_not_found" {
		t.Fatalf("reset without baseline: %+v", res)
	}

	// Reset all baselines.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(160)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "applied" {
		t.Fatalf("apply before reset all: %+v", res)
	}
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", []byte(`{}`), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || fake.watts != 200 {
		t.Fatalf("reset all: %+v watts=%d", res, fake.watts)
	}
	// No baselines -> explicit ok no-op.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", []byte(`{}`), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || res.resp.Result.Code != "reset_ok" {
		t.Fatalf("reset all noop: %+v", res)
	}
	// State file never contains the LAN token.
	stateRaw, _ := os.ReadFile(filepath.Join(env.dir, stateFileName))
	if strings.Contains(string(stateRaw), env.token) {
		t.Fatal("state file leaked LAN token")
	}
}

func TestTuningFailureRollsBack(t *testing.T) {
	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	env := newTuningEnv(t, fake, nil)

	fake.mu.Lock()
	fake.failNextApply = true
	fake.mu.Unlock()
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultFailed ||
		res.resp.Result.Code != "apply_failed_rolled_back" || !res.resp.Result.RolledBack {
		t.Fatalf("apply failure rollback: %+v", res)
	}
	if fake.watts != 200 {
		t.Fatalf("watts changed on failed apply: %d", fake.watts)
	}
	calls := fake.PLCalls()
	if len(calls) != 2 || calls[0] != 180 || calls[1] != 200 {
		t.Fatalf("expected apply then restore commands: %v", calls)
	}
	if base, ok := env.agent.state.Baseline("nvidia:0"); !ok || base.PowerLimitWatts == nil || *base.PowerLimitWatts != 200 {
		t.Fatalf("baseline missing after failed apply: %+v", base)
	}

	// Rollback failure surfaces rollback_failed without hiding the state.
	fake.mu.Lock()
	fake.failAllPower = true
	fake.mu.Unlock()
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Code != "rollback_failed" || res.resp.Result.RolledBack {
		t.Fatalf("rollback failure: %+v", res)
	}
	fake.mu.Lock()
	fake.failAllPower = false
	fake.mu.Unlock()

	// Reset still works using the saved baseline once the backend recovers.
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/reset", tuningBody(t, gpucontrol.TuningResetRequest{DeviceID: "nvidia:0"}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK {
		t.Fatalf("reset after failure: %+v", res)
	}
}

func TestTuningReadbackMismatchRollsBack(t *testing.T) {
	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	env := newTuningEnv(t, fake, nil)
	fake.mu.Lock()
	fake.ignoreApply = true
	fake.mu.Unlock()
	res := doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(180)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultFailed ||
		res.resp.Result.Code != "readback_mismatch_rolled_back" || !res.resp.Result.RolledBack {
		t.Fatalf("readback mismatch: %+v", res)
	}
	if fake.watts != 200 {
		t.Fatalf("watts changed despite ignored apply: %d", fake.watts)
	}
	calls := fake.PLCalls()
	if len(calls) != 2 || calls[0] != 180 || calls[1] != 200 {
		t.Fatalf("expected mismatch rollback calls: %v", calls)
	}
	if base, ok := env.agent.state.Baseline("nvidia:0"); !ok || base.PowerLimitWatts == nil || *base.PowerLimitWatts != 200 {
		t.Fatalf("baseline lost after mismatch: %+v", base)
	}
	fake.mu.Lock()
	fake.ignoreApply = false
	fake.mu.Unlock()
	res = doSignedRequest(t, env.server.URL, env.token, http.MethodPost, "/v1/tuning/apply", tuningBody(t, gpucontrol.TuningApplyRequest{DeviceID: "nvidia:0", PowerLimitWatts: i64(190)}), testNow)
	if res.resp.Result == nil || res.resp.Result.Status != gpucontrol.ResultOK || fake.watts != 190 {
		t.Fatalf("apply after mismatch: %+v watts=%d", res, fake.watts)
	}
}

func TestNVIDIAParsingAndBackendCapabilities(t *testing.T) {
	csvOut := "0, NVIDIA GeForce RTX 4070, 551.00, 12288, 62, 45, 120.5, 200, 100, 250, 80, 2500, 10500\n" +
		"1, NVIDIA GeForce RTX 3060, 551.00, 12288, [N/A], [Not Supported], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A], [N/A]\n"
	devs, err := parseNvidiaSMICSV(csvOut)
	if err != nil || len(devs) != 2 {
		t.Fatalf("parse csv: %+v err=%v", devs, err)
	}
	d := devs[0]
	if d.DeviceID != "nvidia:0" || d.Vendor != "NVIDIA" || d.Model != "NVIDIA GeForce RTX 4070" || d.DriverVersion != "551.00" ||
		d.VRAMMB != 12288 || d.TempC == nil || *d.TempC != 62 || d.FanPct == nil || *d.FanPct != 45 ||
		d.PowerW == nil || *d.PowerW != 120.5 || d.PowerLimitW == nil || *d.PowerLimitW != 200 ||
		d.PowerMinW == nil || *d.PowerMinW != 100 || d.PowerMaxW == nil || *d.PowerMaxW != 250 ||
		d.UtilPct == nil || *d.UtilPct != 80 || d.CoreClockMHz == nil || *d.CoreClockMHz != 2500 || d.MemClockMHz == nil || *d.MemClockMHz != 10500 {
		t.Fatalf("dev0 parsed: %+v", d)
	}
	caps := d.TuningCaps
	if caps.PowerLimit == nil || !caps.PowerLimit.Supported || caps.PowerLimit.Min != 100 || caps.PowerLimit.Max != 250 ||
		caps.PowerLimit.Step != 1 || caps.PowerLimit.Backend != "nvidia-smi" || caps.Fan != nil || caps.CoreClockOffset != nil ||
		caps.MemClockOffset != nil || !caps.Reset ||
		caps.CoreClockLock == nil || !caps.CoreClockLock.Supported || caps.CoreClockLock.Backend != "nvidia-smi" ||
		caps.MemClockLock == nil || !caps.MemClockLock.Supported || caps.MemClockLock.Backend != "nvidia-smi" {
		t.Fatalf("dev0 tuning caps: %+v", caps)
	}
	d1 := devs[1]
	if d1.DeviceID != "nvidia:1" || d1.TempC != nil || d1.FanPct != nil || d1.PowerW != nil || d1.PowerLimitW != nil || d1.UtilPct != nil ||
		d1.CoreClockMHz != nil || d1.VRAMMB != 12288 || d1.TuningCaps.PowerLimit != nil || d1.TuningCaps.Reset ||
		d1.TuningCaps.CoreClockLock != nil || d1.TuningCaps.MemClockLock != nil {
		t.Fatalf("dev1 na handling: %+v", d1)
	}
	if _, err := parseNvidiaSMICSV("0, \"unterminated\n"); err == nil {
		t.Fatal("bad csv accepted")
	}
	if devs, err := parseNvidiaSMICSV("   \n"); err != nil || len(devs) != 0 {
		t.Fatalf("empty csv: %+v %v", devs, err)
	}

	fake := &fakeNvidiaRunner{watts: 200, minW: 100, maxW: 250}
	be := &NVIDIASMIBackend{Runner: fake}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{PowerLimitWatts: i64(180)}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	pl := fake.PLCalls()
	if len(pl) != 1 || pl[0] != 180 {
		t.Fatalf("backend apply args: %v", pl)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{PowerLimitWatts: i64(49)}); !errors.Is(err, ErrTuningInvalid) {
		t.Fatalf("invalid watts err=%v", err)
	}
	if err := be.Apply(context.Background(), "amd:0", TuningRequest{PowerLimitWatts: i64(180)}); !errors.Is(err, ErrTuningInvalid) {
		t.Fatalf("bad device err=%v", err)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{FanMode: "auto"}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("fan unsupported err=%v", err)
	}
	if err := be.Restore(context.Background(), "nvidia:0", TuningBaseline{}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("empty baseline restore err=%v", err)
	}
	if err := be.Restore(context.Background(), "nvidia:0", TuningBaseline{PowerLimitWatts: i64(200)}); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if fake.watts != 200 {
		t.Fatalf("restore did not update: %d", fake.watts)
	}
	// Native clock locks: -lgc/-lmc format is <min>,<max> and restore uses -rgc/-rmc.
	fake.mu.Lock()
	fake.lockCalls = nil
	fake.mu.Unlock()
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{CoreClockLockMHz: i64(1470), MemClockLockMHz: i64(5001)}); err != nil {
		t.Fatalf("apply locks: %v", err)
	}
	if got := strings.Join(fake.LockCalls(), "|"); got != "-lgc 1470,1470|-lmc 5001,5001" {
		t.Fatalf("lock calls: %s", got)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{CoreClockLockMHz: i64(200)}); !errors.Is(err, ErrTuningInvalid) {
		t.Fatalf("invalid core lock err=%v", err)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{MemClockLockMHz: i64(20000)}); !errors.Is(err, ErrTuningInvalid) {
		t.Fatalf("invalid mem lock err=%v", err)
	}
	if err := be.Apply(context.Background(), "nvidia:0", TuningRequest{CoreOffsetMHz: i64(100)}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("offset unsupported err=%v", err)
	}
	fake.mu.Lock()
	fake.lockCalls = nil
	fake.mu.Unlock()
	if err := be.Restore(context.Background(), "nvidia:0", TuningBaseline{CoreClockReset: true, MemClockReset: true}); err != nil {
		t.Fatalf("restore locks: %v", err)
	}
	if got := strings.Join(fake.LockCalls(), "|"); got != "-rgc|-rmc" {
		t.Fatalf("restore lock calls: %s", got)
	}

	amd := &AMDSMIBackend{Runner: fake}
	if _, err := amd.Probe(context.Background()); err == nil {
		t.Fatal("amd probe should fail with fake runner")
	}
	if err := amd.Apply(context.Background(), "amd:0", TuningRequest{}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("amd apply err=%v", err)
	}
	if err := amd.Restore(context.Background(), "amd:0", TuningBaseline{}); !errors.Is(err, ErrTuningUnsupported) {
		t.Fatalf("amd restore err=%v", err)
	}
	amdOK := &AMDSMIBackend{Runner: &fakeRunner{fn: func(ctx context.Context, name string, args []string) (string, string, error) {
		return "amd-smi version ok", "", nil
	}}}
	devs, err = amdOK.Probe(context.Background())
	if err != nil || len(devs) != 0 {
		t.Fatalf("amd presence probe: %+v %v", devs, err)
	}
}

func TestParseTasklistOutput(t *testing.T) {
	csvOut := "\"xmrig.exe\",\"1234\",\"Console\",\"1\",\"10,000 K\"\r\n"
	if !parseTasklistOutput(csvOut, "xmrig.exe") || parseTasklistOutput(csvOut, "srb.exe") {
		t.Fatal("tasklist matching wrong")
	}
	if parseTasklistOutput("INFO: No tasks are running which match the specified criteria.\r\n", "xmrig.exe") {
		t.Fatal("INFO line matched")
	}
	if parseTasklistOutput("", "xmrig.exe") {
		t.Fatal("empty output matched")
	}
}
