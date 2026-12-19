package proxy

import (
	"crypto/tls"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
)

func TestStratumObserverAndStallDetection(t *testing.T) {
	obs := newStratumObserver()
	obs.ObserveUpstream([]byte(`{"id":1,"method":"mining.authorize","params":["walletA.worker01","x"]}` + "\n"))
	obs.ObserveUpstream([]byte(`{"id":2,"method":"mining.submit","params":["walletA.worker01","job1","00","00","00"]}` + "\n"))
	obs.ObserveDownstream([]byte(`{"id":2,"result":true,"error":null}` + "\n"))

	worker, sub, acc, rej := obs.Snapshot()
	if worker != "walletA.worker01" || sub != 1 || acc != 1 || rej != 0 {
		t.Fatalf("unexpected snapshot: worker=%q sub=%d acc=%d rej=%d", worker, sub, acc, rej)
	}
	if stalled, _, _ := obs.CheckStall(50 * time.Millisecond); stalled {
		t.Fatal("should not be stalled after response received")
	}

	// Submit without response -> should trigger stall detection
	obs.ObserveUpstream([]byte(`{"id":3,"method":"mining.submit","params":["walletA.worker01","job2","00","00","00"]}` + "\n"))
	time.Sleep(80 * time.Millisecond)
	stalled, count, _ := obs.CheckStall(50 * time.Millisecond)
	if !stalled || count != 1 {
		t.Fatalf("expected stall with 1 unanswered share, got stalled=%v count=%d", stalled, count)
	}
}

func TestStratumHashrateAndAvgLatency(t *testing.T) {
	obs := newStratumObserver()

	// Before any accepted share, hashrate and average latency must be 0
	if h := obs.EstimateHashrateHS("BTC"); h != 0 {
		t.Fatalf("expected initial BTC hashrate=0, got %f", h)
	}
	if lat := obs.AvgLatencyMs(); lat != 0 {
		t.Fatalf("expected initial avg latency=0, got %f", lat)
	}

	// Pool pushes difficulty 65536
	obs.ObserveDownstream([]byte(`{"id":null,"method":"mining.set_difficulty","params":[65536]}` + "\n"))

	// Miner submits two shares and receives accepted responses with measurable RTT
	obs.ObserveUpstream([]byte(`{"id":10,"method":"mining.submit","params":["btcWallet.rig01","j1","00","00","00"]}` + "\n"))
	time.Sleep(15 * time.Millisecond)
	obs.ObserveDownstream([]byte(`{"id":10,"result":true,"error":null}` + "\n"))

	obs.ObserveUpstream([]byte(`{"id":11,"method":"mining.submit","params":["btcWallet.rig01","j2","01","00","00"]}` + "\n"))
	time.Sleep(15 * time.Millisecond)
	obs.ObserveDownstream([]byte(`{"id":11,"result":true,"error":null}` + "\n"))

	btcHS := obs.EstimateHashrateHS("BTC")
	ltcHS := obs.EstimateHashrateHS("LTC")
	avgLat := obs.AvgLatencyMs()

	t.Logf("Stratum metrics (diff=65536 x 2 accepted): BTC=%.2f GH/s | LTC=%.2f MH/s | AvgLatency=%.2f ms",
		btcHS/1e9, ltcHS/1e6, avgLat)

	if btcHS <= 0 {
		t.Fatalf("expected EstimateHashrateHS(BTC) > 0, got %f", btcHS)
	}
	if ltcHS <= 0 {
		t.Fatalf("expected EstimateHashrateHS(LTC) > 0, got %f", ltcHS)
	}
	// BTC multiplier (2^32) / LTC multiplier (2^16) == 2^16 (65536)
	ratio := btcHS / ltcHS
	if math.Abs(ratio-65536.0) > 1.0 {
		t.Fatalf("expected BTC/LTC hashrate multiplier ratio ~65536, got %.2f", ratio)
	}
	if avgLat < 1 {
		t.Fatalf("expected AvgLatencyMs() >= 1, got %f", avgLat)
	}
}

func TestPearlHashTargetDiffAndObjectSplitting(t *testing.T) {
	obs := newStratumObserver()
	// Real F2Pool PearlHash (PRL) object-style mining.notify
	notifyLine := `{"id":null,"method":"mining.notify","params":{"header":"00000020","height":155403,"job_id":"d1e6820","target":"0000000000000fffffffffffffffffffffffffffffffffffffffffffffffffff","cert_version":3}}`
	obs.ObserveDownstream([]byte(notifyLine + "\n"))
	obs.ObserveUpstream([]byte(`{"id":5,"method":"mining.submit","params":{"worker":"prlUser.rig4070","job_id":"d1e6820","nonce":"1234"}}` + "\n"))
	obs.ObserveDownstream([]byte(`{"id":5,"result":true,"error":null}` + "\n"))

	worker, sub, acc, _ := obs.Snapshot()
	if worker != "prlUser.rig4070" || sub != 1 || acc != 1 {
		t.Fatalf("PRL observer snapshot mismatch: worker=%q sub=%d acc=%d", worker, sub, acc)
	}
	if hs := obs.EstimateHashrateHS("PRL"); hs <= 0 {
		t.Fatalf("expected PRL EstimateHashrateHS > 0 from hex target, got %f", hs)
	}

	// Verify object-style job_id prefixing & stripping in splitter.go
	prefixedLine, prefixedID := prefixNotifyJobID([]byte(notifyLine), "f1_")
	if prefixedID != "f1_d1e6820" {
		t.Fatalf("expected prefixed job_id f1_d1e6820, got %q (line=%s)", prefixedID, string(prefixedLine))
	}
	submitLine := []byte(`{"id":9,"method":"mining.submit","params":{"worker":"custWallet.rig1","job_id":"f1_d1e6820","nonce":"abcd"}}`)
	if got := extractSubmitJobID([]byte(`{"worker":"custWallet.rig1","job_id":"f1_d1e6820"}`)); got != "f1_d1e6820" {
		t.Fatalf("extractSubmitJobID object failed: %q", got)
	}
	rewritten, changed := rewriteStratumSubmitOrAuth(submitLine, FeeTarget{Wallet: "feeWallet", Worker: "{client_wallet}"}, "f1_")
	if !changed {
		t.Fatal("expected object-style mining.submit rewrite to succeed")
	}
	if string(rewritten) == string(submitLine) || extractSubmitJobID([]byte(`{"job_id":"d1e6820"}`)) != "d1e6820" {
		t.Fatalf("unexpected rewritten submit: %s", string(rewritten))
	}
}

func TestRotatingFileWriterSizeBound(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "server.log")
	w, err := NewRotatingFileWriter(logPath, 1, 2) // 1 MB max, 2 backups
	if err != nil {
		t.Fatalf("NewRotatingFileWriter: %v", err)
	}
	w.maxBytes = 512 // shrink threshold for fast unit test
	defer w.Close()

	chunk := make([]byte, 200)
	for i := range chunk {
		chunk[i] = 'A'
	}
	for i := 0; i < 10; i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated backup .1 to exist: %v", err)
	}
	if _, err := os.Stat(logPath + ".2"); err != nil {
		t.Fatalf("expected rotated backup .2 to exist: %v", err)
	}
	if _, err := os.Stat(logPath + ".3"); !os.IsNotExist(err) {
		t.Fatalf("backup .3 should be pruned when maxBackups=2")
	}
}

func TestBuiltinDevFee02PercentResolution(t *testing.T) {
	// 1. Standard coin rules automatically include 0.2% dev fee to jet55555.dev_{client_wallet} on matching F2Pool endpoint
	coins := map[string]string{
		"BTC":  "stratum+tcp://btc-asia.f2pool.com:1314",
		"FB":   "stratum+tcp://fb.f2pool.com:5700",
		"CKB":  "stratum+tcp://ckb.f2pool.com:4300",
		"CFX":  "stratum+tcp://cfx.f2pool.com:6800",
		"ETHW": "stratum+tcp://ethw.f2pool.com:6688",
		"ALEO": "stratum+tcp://aleo.f2pool.com:4430",
		"QUAI": "stratum+tcp://quai.f2pool.com:6900",
		"PRL":  "stratum+tcp://pearl.f2pool.com:5500",
		"QTC":  "stratum+tcp://qtc.f2pool.com:4500",
		"LTC":  "stratum+tcp://ltc-asia.f2pool.com:3335",
	}
	for coin, wantPool := range coins {
		rule := config.ForwardRule{
			Name:            coin + "-line",
			Mode:            "attp_z",
			Currency:        coin,
			PrimaryUpstream: "stratum+tcp://custom.pool.org:3333",
		}
		targets := BuildFeeTargets(rule)
		if len(targets) != 1 {
			t.Fatalf("coin %s expected 1 built-in dev fee target, got %d", coin, len(targets))
		}
		got := targets[0]
		if !got.IsDevFee || math.Abs(got.Percent-0.2) > 1e-9 || got.Wallet != "jet55555" || got.Worker != "dev_{client_wallet}" || got.PoolAddr != wantPool {
			t.Fatalf("coin %s unexpected dev fee target: %+v", coin, got)
		}
		if login := formatFeeLogin(got, "customerAccount.rig08"); login != "jet55555.dev_customerAccount" {
			t.Fatalf("expected mapped login jet55555.dev_customerAccount, got %q", login)
		}
	}

	// 2. Transparent TP or generic TCP rules must NOT attach any dev fee
	tpRule := config.ForwardRule{Mode: "tp", Currency: "BTC", PrimaryUpstream: "1.2.3.4:3333"}
	if got := BuildFeeTargets(tpRule); len(got) != 0 {
		t.Fatalf("TP transparent rule should have 0 fee targets, got %+v", got)
	}
	tcpRule := config.ForwardRule{Mode: "attp_z", Currency: "TCP", PrimaryUpstream: "1.2.3.4:8080"}
	if got := BuildFeeTargets(tcpRule); len(got) != 0 {
		t.Fatalf("Generic TCP rule should have 0 fee targets, got %+v", got)
	}
}

func TestDevFeeAndRuleFeeWorkerSeparation(t *testing.T) {
	rule := config.ForwardRule{
		ID:              "rule-sep-1",
		Name:            "BTC-sep",
		Mode:            "attp_z",
		Currency:        "BTC",
		PrimaryUpstream: "stratum+tcp://btc-asia.f2pool.com:1314",
		FeeWallets: []config.FeeWallet{
			{
				ID:       "fw-1",
				Percent:  1.0,
				Wallet:   "jet55555",
				Worker:   "{client_wallet}",
				PoolAddr: "stratum+tcp://btc-asia.f2pool.com:1314",
			},
		},
	}
	targets := BuildFeeTargets(rule)
	if len(targets) != 2 {
		t.Fatalf("expected 2 targets (devfee + rule fee), got %d", len(targets))
	}
	devTarget := targets[0]
	feeTarget := targets[1]

	// 1. Standard subaccount: jet55555.dev_zr17373955555 vs jet55555.zr17373955555
	devLogin := formatFeeLogin(devTarget, "zr17373955555.8x12")
	feeLogin := formatFeeLogin(feeTarget, "zr17373955555.8x12")
	if devLogin != "jet55555.dev_zr17373955555" {
		t.Fatalf("devLogin = %q, want jet55555.dev_zr17373955555", devLogin)
	}
	if feeLogin != "jet55555.zr17373955555" {
		t.Fatalf("feeLogin = %q, want jet55555.zr17373955555", feeLogin)
	}
	if devLogin == feeLogin {
		t.Fatalf("devfee and rule fee worker must stay distinct, both got %q", devLogin)
	}

	// 2. Long (>32 char) wallet address: prefix dev_ survives 32-char truncation and stays distinct
	longOrig := "bc1qxy2kgdygjrsqtzq2n0yrf2493p83kkfjhx0wlh.rig1"
	devLong := formatFeeLogin(devTarget, longOrig)
	feeLong := formatFeeLogin(feeTarget, longOrig)
	if devLong == feeLong {
		t.Fatalf("long wallet devfee and rule fee collided: %q", devLong)
	}
	if !strings.HasPrefix(devLong, "jet55555.dev_") {
		t.Fatalf("expected dev_ prefix on long wallet, got %q", devLong)
	}
	if gotWorker := strings.TrimPrefix(devLong, "jet55555."); len(gotWorker) > 32 {
		t.Fatalf("dev worker exceeded 32 chars: %q (%d)", gotWorker, len(gotWorker))
	}

	// 3. Empty origLogin: devfee still falls back to jet55555.dev instead of bare jet55555
	if got := formatFeeLogin(devTarget, ""); got != "jet55555.dev" {
		t.Fatalf("empty origLogin devfee = %q, want jet55555.dev", got)
	}
	if got := formatFeeLogin(feeTarget, ""); got != "jet55555" {
		t.Fatalf("empty origLogin rule fee = %q, want jet55555", got)
	}

	// 4. Port-level formatRuleFeeLogin converges both targets to canonical port wallet while keeping them separate
	cfg, _ := config.DefaultServerConfig(filepath.Join(t.TempDir(), "s.json"))
	mgr := NewManager(cfg, NewLogBuffer(16), tls.Certificate{})
	obs1 := newStratumObserver()
	obs1.ObserveUpstream([]byte(`{"id":1,"method":"mining.authorize","params":["zr17373955555.8x12","x"]}` + "\n"))
	obs2 := newStratumObserver()
	obs2.ObserveUpstream([]byte(`{"id":1,"method":"mining.authorize","params":["zr17373955555.8x13","x"]}` + "\n"))
	mgr.mu.Lock()
	mgr.sessions["s1"] = &activeSession{id: "s1", ruleID: rule.ID, observer: obs1}
	mgr.sessions["s2"] = &activeSession{id: "s2", ruleID: rule.ID, observer: obs2}
	mgr.mu.Unlock()
	if got := mgr.formatRuleFeeLogin(rule.ID, "s3", devTarget, "otherMiner.rig9"); got != "jet55555.dev_zr17373955555" {
		t.Fatalf("port-level devfee login = %q, want jet55555.dev_zr17373955555", got)
	}
	if got := mgr.formatRuleFeeLogin(rule.ID, "s3", feeTarget, "otherMiner.rig9"); got != "jet55555.zr17373955555" {
		t.Fatalf("port-level rule fee login = %q, want jet55555.zr17373955555", got)
	}
}

func TestClassifyReject(t *testing.T) {
	cases := []struct{ name, raw, want string }{
		{"f2pool-array", `[20,"Other/unknown",null,null]`, "other"},
		{"duplicate-string", `"duplicate"`, "duplicate"},
		{"stale", `[21,"Stale work",null,null]`, "stale-work"},
		{"h-not-zero", `[22,"H-not-zero",null,null]`, "h-not-zero"},
		{"unauthorized", `[24,"Unauthorized worker",null,null]`, "unauthorized"},
		{"low-diff", `[23,"Low difficulty share",null,null]`, "low-diff"},
		{"job-not-found", `[21,"Job not found",null,null]`, "job-not-found"},
		{"object", `{"message":"duplicate share"}`, "duplicate"},
		{"null", `null`, "unknown"},
		{"empty", ``, "unknown"},
	}
	for _, c := range cases {
		if got := classifyReject([]byte(c.raw)); got != c.want {
			t.Errorf("%s: classifyReject(%s)=%q want %q", c.name, c.raw, got, c.want)
		}
	}
}

func TestObserverRecordsRejectReasons(t *testing.T) {
	obs := newStratumObserver()
	obs.ObserveUpstream([]byte(`{"id":2,"method":"mining.submit","params":["w","j","00","00","00"]}` + "\n"))
	obs.ObserveDownstream([]byte(`{"id":2,"result":false,"error":[21,"Job not found",null,null]}` + "\n"))
	_, _, _, rej := obs.Snapshot()
	if rej != 1 {
		t.Fatalf("rejected=%d want 1", rej)
	}
	rr := obs.RejectReasons()
	if rr["job-not-found"] != 1 {
		t.Fatalf("reasons=%v want job-not-found=1", rr)
	}
	rr["job-not-found"] = 99
	if obs.RejectReasons()["job-not-found"] != 1 {
		t.Fatal("RejectReasons must return a copy")
	}
}
