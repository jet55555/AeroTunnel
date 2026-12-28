package gpuagent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/gpucontrol"
)

var testNow = time.Unix(1800000000, 0)

type fakeRunner struct {
	mu    sync.Mutex
	calls [][]string
	fn    func(ctx context.Context, name string, args []string) (string, string, error)
}

func (f *fakeRunner) Run(ctx context.Context, name string, args ...string) (string, string, error) {
	f.mu.Lock()
	record := append([]string{name}, append([]string(nil), args...)...)
	f.calls = append(f.calls, record)
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return "", "", errors.New("unexpected command execution in test")
	}
	return fn(ctx, name, args)
}

func (f *fakeRunner) Calls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = append([]string(nil), c...)
	}
	return out
}

type fakeProcManager struct {
	mu         sync.Mutex
	running    map[string]bool
	external   map[string]bool
	startErr   error
	stopErr    error
	failStarts int
	calls      []string
	nextPID    int
}

func newFakeProcManager() *fakeProcManager {
	return &fakeProcManager{running: map[string]bool{}, external: map[string]bool{}, nextPID: 100}
}

func (f *fakeProcManager) Status(cfg MinerConfig) ProcessStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.running[cfg.MinerID] {
		return ProcessStatus{Running: true, PID: 100, StartedAtTs: testNow.Unix() - 120}
	}
	if f.external[cfg.MinerID] {
		return ProcessStatus{Running: true, External: true}
	}
	return ProcessStatus{}
}

func (f *fakeProcManager) Start(cfg MinerConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start:"+cfg.MinerID)
	if f.failStarts > 0 {
		f.failStarts--
		return errors.New("simulated start failure")
	}
	if f.startErr != nil {
		return f.startErr
	}
	if f.running[cfg.MinerID] {
		return ErrProcessRunning
	}
	f.running[cfg.MinerID] = true
	f.nextPID++
	return nil
}

func (f *fakeProcManager) Stop(cfg MinerConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop:"+cfg.MinerID)
	if f.stopErr != nil {
		return f.stopErr
	}
	if f.running[cfg.MinerID] {
		delete(f.running, cfg.MinerID)
		return nil
	}
	if f.external[cfg.MinerID] {
		return ErrExternalProcess
	}
	return ErrProcessNotRunning
}

func (f *fakeProcManager) setRunning(id string, v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v {
		f.running[id] = true
	} else {
		delete(f.running, id)
	}
}

func (f *fakeProcManager) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

type fakeSystem struct{ info HostInfo }

func (f fakeSystem) HostInfo(ctx context.Context) HostInfo { return f.info }

type fakeAPI struct {
	fn func() MinerTelemetry
}

func (f fakeAPI) Probe(ctx context.Context) MinerTelemetry {
	if f.fn == nil {
		return MinerTelemetry{APIOK: false, ErrorCode: "api_not_configured"}
	}
	return f.fn()
}

type fakeBackend struct {
	name     string
	devices  []gpucontrol.GPUDevice
	probeErr error
}

func (f *fakeBackend) Name() string { return f.name }
func (f *fakeBackend) Probe(ctx context.Context) ([]gpucontrol.GPUDevice, error) {
	if f.probeErr != nil {
		return nil, f.probeErr
	}
	return append([]gpucontrol.GPUDevice(nil), f.devices...), nil
}
func (f *fakeBackend) Apply(ctx context.Context, deviceID string, req TuningRequest) error {
	return ErrTuningUnsupported
}
func (f *fakeBackend) Restore(ctx context.Context, deviceID string, baseline TuningBaseline) error {
	return ErrTuningUnsupported
}

type testAgentEnv struct {
	agent   *Agent
	cfg     AgentConfig
	token   string
	dir     string
	workDir string
	procs   *fakeProcManager
	runner  *fakeRunner
	server  *httptest.Server
	now     time.Time
}

func newTestAgent(t *testing.T, mutate func(*AgentConfig), opts Options) *testAgentEnv {
	t.Helper()
	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	cfg := AgentConfig{
		DisplayName:  "Rig A",
		Listen:       "127.0.0.1:43600",
		Token:        "test-token-0123456789abcdef0123456789abcdef",
		AllowedCIDRs: []string{"127.0.0.0/8"},
		Miners: []MinerConfig{{
			MinerID:    "xmrig-main",
			Kind:       gpucontrol.MinerKindXMRig,
			Name:       "XMRig Main",
			ExePath:    filepath.Join(dir, "xmrig.exe"),
			WorkDir:    work,
			ConfigPath: filepath.Join(work, "config.json"),
		}},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	fm := newFakeProcManager()
	fr := &fakeRunner{}
	if opts.Processes == nil {
		opts.Processes = fm
	}
	if opts.Runner == nil {
		opts.Runner = fr
	}
	if opts.System == nil {
		opts.System = fakeSystem{info: HostInfo{
			Hostname: "RIG-A", OSVersion: "windows/amd64", UptimeSec: 3600, MemTotalMB: 32768, MemUsedMB: 8192,
		}}
	}
	if opts.Backends == nil {
		opts.Backends = []TuningBackend{}
	}
	if opts.APIFor == nil {
		opts.APIFor = func(mc MinerConfig, d time.Duration) MinerAPI { return fakeAPI{} }
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return testNow }
	}
	if opts.VerifyDelay == 0 {
		opts.VerifyDelay = time.Millisecond
	}
	a, err := NewAgent(cfg, dir, "2.0.0-test", opts)
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	srv := httptest.NewServer(a.Handler())
	t.Cleanup(srv.Close)
	return &testAgentEnv{
		agent: a, cfg: cfg, token: cfg.Token, dir: dir, workDir: work,
		procs: fm, runner: fr, server: srv, now: testNow,
	}
}

func randomNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

type signedResult struct {
	status int
	resp   gpucontrol.LANResponse
	header http.Header
	body   []byte
	nonce  string
}

// doSignedRequest sends an authenticated LAN request and verifies the signed
// response when a response signature header is present.
func doSignedRequest(t *testing.T, baseURL, token, method, path string, body []byte, now time.Time) signedResult {
	t.Helper()
	return doSignedRequestRaw(t, baseURL, token, method, path, body, now, randomNonce())
}

func doSignedRequestRaw(t *testing.T, baseURL, token, method, path string, body []byte, now time.Time, nonce string) signedResult {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, baseURL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	ts := now.Unix()
	req.Header.Set(gpucontrol.LANHeaderTimestamp, jsonInt(ts))
	req.Header.Set(gpucontrol.LANHeaderNonce, nonce)
	req.Header.Set(gpucontrol.LANHeaderSignature, gpucontrol.SignLANRequest([]byte(token), method, path, ts, nonce, body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if sig := resp.Header.Get(gpucontrol.LANHeaderResponseSignature); sig != "" {
		if err := gpucontrol.VerifyLANResponse([]byte(token), nonce, resp.StatusCode, raw, sig); err != nil {
			t.Fatalf("invalid response signature: %v", err)
		}
	}
	var out gpucontrol.LANResponse
	if err := json.Unmarshal(bytes.TrimSpace(raw), &out); err != nil {
		t.Fatalf("decode response %q: %v", string(raw), err)
	}
	return signedResult{status: resp.StatusCode, resp: out, header: resp.Header, body: raw, nonce: nonce}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
