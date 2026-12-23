package proxy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/config"
)

func TestCanonicalStratumLoginSupportsPearlWalletObjects(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"classic array", `["acct.rig01","x"]`, "acct.rig01"},
		{"pearl wallet and worker", `{"wallet":"acct","worker":"rig01","pass":"x","agent":"SRBMiner-MULTI/3.9.2"}`, "acct.rig01"},
		{"pearl combined wallet", `{"wallet":"acct.rig01","pass":"x","agent":"SRBMiner-MULTI/3.9.2"}`, "acct.rig01"},
		{"legacy worker key", `{"worker":"acct.rig01"}`, "acct.rig01"},
		{"agent is not an identity", `{"agent":"SRBMiner-MULTI/3.9.2","pass":"x"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canonicalStratumLoginFromParams(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("canonical login = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPearlObjectAuthorizeObserverUsesWalletNotAgent(t *testing.T) {
	obs := newStratumObserver()
	obs.ObserveUpstream([]byte(`{"id":1,"method":"mining.authorize","params":{"wallet":"acct","worker":"rig01","pass":"x","agent":"SRBMiner-MULTI/3.9.2"}}` + "\n"))
	worker, _, _, _ := obs.Snapshot()
	if worker != "acct.rig01" {
		t.Fatalf("observer worker = %q, want acct.rig01 (agent must not become worker)", worker)
	}
}

func TestPearlFeeAuthorizeLineMirrorsTemplateAndReplacesIdentity(t *testing.T) {
	template := json.RawMessage(`{"wallet":"acct","worker":"01","pass":"x","agent":"SRBMiner-MULTI/3.9.2","encoding":["plain"],"type":"v2"}`)
	line, err := pearlAuthorizeLine("at_auth", "jet55555.dev_acct", template)
	if err != nil {
		t.Fatalf("build authorize line: %v", err)
	}
	var msg struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(line, &msg); err != nil {
		t.Fatalf("unmarshal authorize line: %v", err)
	}
	if msg.ID != "at_auth" || msg.Method != "mining.authorize" {
		t.Fatalf("unexpected envelope: id=%q method=%q", msg.ID, msg.Method)
	}
	if msg.Params["wallet"] != "jet55555" || msg.Params["worker"] != "dev_acct" {
		t.Fatalf("unexpected fee identity: wallet=%v worker=%v", msg.Params["wallet"], msg.Params["worker"])
	}
	if msg.Params["agent"] != "SRBMiner-MULTI/3.9.2" || msg.Params["type"] != "v2" || msg.Params["pass"] != "x" {
		t.Fatalf("dialect fields were not mirrored: %+v", msg.Params)
	}
	if _, ok := msg.Params["encoding"]; !ok {
		t.Fatalf("encoding capability was not mirrored: %+v", msg.Params)
	}
	for _, key := range []string{"login", "user"} {
		if _, ok := msg.Params[key]; ok {
			t.Fatalf("unexpected identity key %q in Pearl object: %+v", key, msg.Params)
		}
	}

	customLine, err := pearlAuthorizeLine("at_auth", "customFeeWallet.feeRig01", template)
	if err != nil {
		t.Fatalf("build custom fee authorize line: %v", err)
	}
	msg.Params = nil
	if err := json.Unmarshal(customLine, &msg); err != nil {
		t.Fatalf("unmarshal custom fee authorize line: %v", err)
	}
	if msg.Params["wallet"] != "customFeeWallet" || msg.Params["worker"] != "feeRig01" {
		t.Fatalf("unexpected custom fee identity: wallet=%v worker=%v", msg.Params["wallet"], msg.Params["worker"])
	}
}

func TestPearlObjectFeeRewritesWalletWorkerAndJob(t *testing.T) {
	target := FeeTarget{Wallet: "jet55555", Worker: "{client_wallet}"}

	authLine := []byte(`{"id":2,"method":"mining.authorize","params":{"wallet":"acct","worker":"01","pass":"x","agent":"SRBMiner-MULTI/3.9.2"}}`)
	rewrittenAuth, changed := rewriteStratumSubmitOrAuth(authLine, target, "")
	if !changed {
		t.Fatal("Prl object authorize was not rewritten")
	}
	var envelope struct {
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(rewrittenAuth, &envelope); err != nil {
		t.Fatalf("unmarshal rewritten authorize: %v", err)
	}
	if envelope.Params["wallet"] != "jet55555" || envelope.Params["worker"] != "acct" {
		t.Fatalf("rewritten object identity = wallet:%v worker:%v", envelope.Params["wallet"], envelope.Params["worker"])
	}
	if envelope.Params["agent"] != "SRBMiner-MULTI/3.9.2" {
		t.Fatalf("authorize template field changed: %+v", envelope.Params)
	}

	submitLine := []byte(`{"id":9,"method":"mining.submit","params":{"wallet":"acct","worker":"01","job_id":"z0000001","plain_proof":"abc"}}`)
	rewrittenSubmit, changed := rewriteFeeSubmit(submitLine, target, "jet55555.dev_acct", "fee_job_1")
	if !changed {
		t.Fatal("PRL object fee submit was not rewritten")
	}
	if err := json.Unmarshal(rewrittenSubmit, &envelope); err != nil {
		t.Fatalf("unmarshal rewritten submit: %v", err)
	}
	if envelope.Params["wallet"] != "jet55555" || envelope.Params["worker"] != "dev_acct" ||
		envelope.Params["job_id"] != "fee_job_1" || envelope.Params["plain_proof"] != "abc" {
		t.Fatalf("unexpected rewritten submit object: %+v", envelope.Params)
	}

	proofOnly := []byte(`{"id":10,"method":"mining.submit","params":{"job_id":"z0000002","plain_proof":"def"}}`)
	rewrittenProofOnly, changed := rewriteFeeSubmit(proofOnly, target, "jet55555.dev_acct", "fee_job_2")
	if !changed {
		t.Fatal("job-only PRL submit was not rewritten")
	}
	var proofOnlyEnvelope struct {
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(rewrittenProofOnly, &proofOnlyEnvelope); err != nil {
		t.Fatalf("unmarshal rewritten proof-only submit: %v", err)
	}
	if proofOnlyEnvelope.Params["job_id"] != "fee_job_2" || proofOnlyEnvelope.Params["plain_proof"] != "def" {
		t.Fatalf("unexpected proof-only submit: %+v", proofOnlyEnvelope.Params)
	}
	if _, hasWallet := proofOnlyEnvelope.Params["wallet"]; hasWallet {
		t.Fatalf("proof-only submit must not gain identity fields: %+v", proofOnlyEnvelope.Params)
	}
}

type pearlAuthRecord struct {
	Wallet, Worker, Agent, Type string
}

type pearlSubmitRecord struct {
	Wallet, Worker, JobID, Proof string
}

type mockPearlPool struct {
	ln         net.Listener
	jobID      string
	mu         sync.Mutex
	auths      []pearlAuthRecord
	submits    []pearlSubmitRecord
	badAuths   []string
	badJobs    []string
	unexpected []string
}

func startMockPearlPool(t *testing.T, jobID string) *mockPearlPool {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("mock Pearl pool listen: %v", err)
	}
	p := &mockPearlPool{ln: ln, jobID: jobID}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go p.handle(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

func (p *mockPearlPool) addr() string { return p.ln.Addr().String() }

func (p *mockPearlPool) handle(c net.Conn) {
	defer c.Close()
	var writeMu sync.Mutex
	send := func(v any) {
		data, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = c.Write(append(data, '\n'))
		writeMu.Unlock()
	}
	scanner := bufio.NewScanner(c)
	scanner.Buffer(make([]byte, 64*1024), 512*1024)
	for scanner.Scan() {
		var msg stratumMsg
		if json.Unmarshal(scanner.Bytes(), &msg) != nil {
			continue
		}
		switch strings.ToLower(msg.Method) {
		case "mining.authorize":
			var params map[string]any
			if json.Unmarshal(msg.Params, &params) != nil {
				p.mu.Lock()
				p.badAuths = append(p.badAuths, "non-object: "+string(msg.Params))
				p.mu.Unlock()
				send(map[string]any{"id": msg.ID, "result": false, "error": []any{20, "params must be an object", nil, nil}})
				continue
			}
			wallet := stratumStringField(params, "wallet")
			worker := stratumStringField(params, "worker")
			if wallet == "" || worker == "" {
				p.mu.Lock()
				p.badAuths = append(p.badAuths, fmt.Sprintf("wallet=%q worker=%q", wallet, worker))
				p.mu.Unlock()
				send(map[string]any{"id": msg.ID, "result": false, "error": []any{24, "Wallet is missing", nil, nil}})
				continue
			}
			p.mu.Lock()
			p.auths = append(p.auths, pearlAuthRecord{
				Wallet: wallet,
				Worker: worker,
				Agent:  stratumStringField(params, "agent"),
				Type:   stratumStringField(params, "type"),
			})
			p.mu.Unlock()
			send(map[string]any{"id": msg.ID, "result": true, "error": nil})
			send(map[string]any{
				"id":     nil,
				"method": "mining.notify",
				"params": map[string]any{
					"job_id":       p.jobID,
					"header":       strings.Repeat("00", 76),
					"target":       "0000000000000fffffffffffffffffffffffffffffffffffffffffffffffffff",
					"height":       155403,
					"cert_version": 3,
				},
			})
		case "mining.submit":
			var params map[string]any
			if json.Unmarshal(msg.Params, &params) != nil {
				send(map[string]any{"id": msg.ID, "result": false, "error": []any{20, "params must be an object", nil, nil}})
				continue
			}
			record := pearlSubmitRecord{
				Wallet: stratumStringField(params, "wallet"),
				Worker: stratumStringField(params, "worker"),
				JobID:  stratumStringField(params, "job_id"),
				Proof:  stratumStringField(params, "plain_proof"),
			}
			p.mu.Lock()
			if record.JobID == p.jobID {
				p.submits = append(p.submits, record)
				p.mu.Unlock()
				send(map[string]any{"id": msg.ID, "result": true, "error": nil})
			} else {
				p.badJobs = append(p.badJobs, record.JobID)
				p.mu.Unlock()
				send(map[string]any{"id": msg.ID, "result": false, "error": []any{21, "Job not found", nil, nil}})
			}
		default:
			p.mu.Lock()
			p.unexpected = append(p.unexpected, msg.Method)
			p.mu.Unlock()
		}
	}
}

func TestPearlObjectDialectBuiltinDevFeeConnectsAndSubmits(t *testing.T) {
	origPeriod, origMinWindow := FeeSchedulePeriod, FeeMinWindow
	origDevPct, origDevPool := config.BuiltinDevFeePercent, config.BuiltinDevFeePoolOverride
	FeeSchedulePeriod = 5 * time.Second
	FeeMinWindow = time.Second
	config.BuiltinDevFeePercent = 40
	t.Cleanup(func() {
		FeeSchedulePeriod, FeeMinWindow = origPeriod, origMinWindow
		config.BuiltinDevFeePercent, config.BuiltinDevFeePoolOverride = origDevPct, origDevPool
	})

	primaryPool := startMockPearlPool(t, "primary_job_1")
	devPool := startMockPearlPool(t, "dev_job_1")
	config.BuiltinDevFeePoolOverride = devPool.addr()

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-prl-devfee",
		Name:             "PRL对象协议测试",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Currency:         "PRL",
		Protocol:         "stratum",
		PrimaryUpstream:  primaryPool.addr(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "lossless",
		IdleTimeoutSec:   30,
	}})
	mgr := NewManager(cfg, NewLogBuffer(200), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	minerConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatalf("miner dial: %v", err)
	}
	defer minerConn.Close()
	_ = minerConn.SetDeadline(time.Now().Add(20 * time.Second))

	writeMiner := func(v any) {
		t.Helper()
		data, _ := json.Marshal(v)
		if _, err := minerConn.Write(append(data, '\n')); err != nil {
			t.Fatalf("miner write: %v", err)
		}
	}
	msgCh := make(chan stratumMsg, 64)
	go func() {
		sc := bufio.NewScanner(minerConn)
		sc.Buffer(make([]byte, 64*1024), 512*1024)
		for sc.Scan() {
			var msg stratumMsg
			if json.Unmarshal(sc.Bytes(), &msg) == nil {
				msgCh <- msg
			}
		}
		close(msgCh)
	}()
	awaitNotify := func(timeout time.Duration, match func(string) bool) string {
		t.Helper()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case msg, ok := <-msgCh:
				if !ok {
					t.Fatal("miner connection closed while waiting for notify")
				}
				if strings.EqualFold(msg.Method, "mining.notify") {
					if jid := extractNotifyJobID(msg.Params); jid != "" && match(jid) {
						return jid
					}
				}
			case <-timer.C:
				t.Fatal("timed out waiting for expected Pearl notify")
			}
		}
	}
	awaitAccepted := func(wantID int, timeout time.Duration) {
		t.Helper()
		want := fmt.Sprintf("%d", wantID)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case msg, ok := <-msgCh:
				if !ok {
					t.Fatalf("miner connection closed while waiting for response id=%d", wantID)
				}
				if msg.Method == "" && idToString(msg.ID) == want {
					if !isAcceptedResult(msg.Result, msg.Error) {
						t.Fatalf("submit id=%d rejected: result=%s error=%s", wantID, msg.Result, msg.Error)
					}
					return
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for response id=%d", wantID)
			}
		}
	}

	writeMiner(map[string]any{
		"id": 1, "method": "mining.authorize",
		"params": map[string]any{
			"wallet": "cust", "worker": "01", "pass": "x",
			"agent": "SRBMiner-MULTI/3.9.2", "encoding": []string{"plain"}, "type": "v2",
		},
	})
	primaryJob := awaitNotify(4*time.Second, func(job string) bool { return job == "primary_job_1" })

	writeMiner(map[string]any{
		"id": 101, "method": "mining.submit",
		"params": map[string]any{
			"wallet": "cust", "worker": "01", "job_id": primaryJob, "plain_proof": "primary-proof",
		},
	})
	awaitAccepted(101, 3*time.Second)

	feeJob := awaitNotify(10*time.Second, func(job string) bool { return isShortFeeJobID(job) })
	writeMiner(map[string]any{
		"id": 201, "method": "mining.submit",
		"params": map[string]any{
			"wallet": "cust", "worker": "01", "job_id": feeJob, "plain_proof": "prl-fee-proof",
		},
	})
	awaitAccepted(201, 5*time.Second)

	awaitNotify(6*time.Second, func(job string) bool { return job == primaryJob })

	primaryPool.mu.Lock()
	pAuths := append([]pearlAuthRecord(nil), primaryPool.auths...)
	pSubmits := append([]pearlSubmitRecord(nil), primaryPool.submits...)
	pBadAuths := append([]string(nil), primaryPool.badAuths...)
	pBadJobs := append([]string(nil), primaryPool.badJobs...)
	pUnexpected := append([]string(nil), primaryPool.unexpected...)
	primaryPool.mu.Unlock()
	devPool.mu.Lock()
	dAuths := append([]pearlAuthRecord(nil), devPool.auths...)
	dSubmits := append([]pearlSubmitRecord(nil), devPool.submits...)
	dBadAuths := append([]string(nil), devPool.badAuths...)
	dBadJobs := append([]string(nil), devPool.badJobs...)
	dUnexpected := append([]string(nil), devPool.unexpected...)
	devPool.mu.Unlock()

	if len(pBadAuths) != 0 || len(pBadJobs) != 0 || len(dBadAuths) != 0 || len(dBadJobs) != 0 {
		t.Fatalf("bad auth/jobs: primaryAuth=%v primaryJobs=%v devAuth=%v devJobs=%v", pBadAuths, pBadJobs, dBadAuths, dBadJobs)
	}
	if len(pUnexpected) != 0 || len(dUnexpected) != 0 {
		t.Fatalf("unexpected messages sent to Pearl pools: primary=%v dev=%v", pUnexpected, dUnexpected)
	}
	if len(pAuths) != 1 || pAuths[0].Wallet != "cust" || pAuths[0].Worker != "01" {
		t.Fatalf("unexpected primary auths: %+v", pAuths)
	}
	if len(dAuths) != 1 || dAuths[0].Wallet != "jet55555" || dAuths[0].Worker != "dev_cust" {
		t.Fatalf("unexpected builtin devfee auths: %+v", dAuths)
	}
	if dAuths[0].Agent != "SRBMiner-MULTI/3.9.2" || dAuths[0].Type != "v2" {
		t.Fatalf("devfee authorize did not mirror miner dialect fields: %+v", dAuths[0])
	}
	if len(pSubmits) != 1 || pSubmits[0].Wallet != "cust" || pSubmits[0].Worker != "01" ||
		pSubmits[0].JobID != "primary_job_1" || pSubmits[0].Proof != "primary-proof" {
		t.Fatalf("unexpected primary submits: %+v", pSubmits)
	}
	if len(dSubmits) != 1 || dSubmits[0].Wallet != "jet55555" || dSubmits[0].Worker != "dev_cust" ||
		dSubmits[0].JobID != "dev_job_1" || dSubmits[0].Proof != "prl-fee-proof" {
		t.Fatalf("unexpected builtin devfee submits: %+v", dSubmits)
	}
}
