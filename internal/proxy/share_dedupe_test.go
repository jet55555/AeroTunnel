package proxy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
)

func TestShareReplyCacheReplaysVerdict(t *testing.T) {
	c := newShareReplyCache()
	key := shareKey("primary", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeef"]`))

	resp, hasResp, first := c.begin(key)
	if !first || hasResp || resp != nil {
		t.Fatalf("first begin: first=%v hasResp=%v resp=%q", first, hasResp, resp)
	}
	if !c.addWaiter(key, json.RawMessage(`7`)) {
		t.Fatal("addWaiter should accept the first retry")
	}
	verdict := []byte(`{"id":5,"result":true,"error":null}`)
	waitIDs, ok := c.store(key, verdict)
	if !ok || len(waitIDs) != 1 || string(waitIDs[0]) != "7" {
		t.Fatalf("store: ok=%v waitIDs=%v", ok, waitIDs)
	}

	cached, hasVerdict, first := c.begin(key)
	if first || !hasVerdict || string(cached) != string(verdict) {
		t.Fatalf("second begin: first=%v hasVerdict=%v resp=%q", first, hasVerdict, cached)
	}
	replay := rewriteReplyID(cached, json.RawMessage(`7`))
	var got map[string]any
	if err := json.Unmarshal(replay, &got); err != nil {
		t.Fatalf("replay is not JSON: %v (%s)", err, replay)
	}
	if got["id"] != float64(7) || got["result"] != true {
		t.Fatalf("replay mismatch: %s", replay)
	}

	// An accepted retry must not queue again.
	if c.addWaiter(key, json.RawMessage(`8`)) {
		t.Fatal("addWaiter should not queue after the verdict arrived")
	}
}

func TestShareReplyCacheForgetAllowsForward(t *testing.T) {
	c := newShareReplyCache()
	key := shareKey("primary", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeef"]`))

	if _, _, first := c.begin(key); !first {
		t.Fatal("first begin should forward")
	}
	c.forget(key)
	if _, _, first := c.begin(key); !first {
		t.Fatal("after forget the share must be forwarded again")
	}
}

func TestShareReplyCacheExpires(t *testing.T) {
	c := newShareReplyCache()
	key := shareKey("primary", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeef"]`))
	c.begin(key)

	base := time.Now()
	c.now = func() time.Time { return base.Add(shareReplyTTL + time.Minute) }
	if _, _, first := c.begin(key); !first {
		t.Fatal("expired share must be forwarded again instead of replayed")
	}
}

func TestShareReplyCacheStaysBounded(t *testing.T) {
	c := newShareReplyCache()
	for i := 0; i < shareReplyLimit+200; i++ {
		key := shareKey("primary", json.RawMessage(fmt.Sprintf(`["w.rig","j1","00","%d","%d"]`, i, i)))
		c.begin(key)
	}
	if n := c.size(); n > shareReplyLimit {
		t.Fatalf("cache grew past the limit: %d > %d", n, shareReplyLimit)
	}
}

func TestShareReplyWaitsBounded(t *testing.T) {
	c := newShareReplyCache()
	key := shareKey("primary", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeef"]`))
	c.begin(key)
	for i := 0; i < shareReplyWaits; i++ {
		if !c.addWaiter(key, json.RawMessage(fmt.Sprintf(`%d`, i))) {
			t.Fatalf("waiter %d rejected too early", i)
		}
	}
	if c.addWaiter(key, json.RawMessage(`99`)) {
		t.Fatal("waiter list must stay bounded")
	}
}

func TestShareKeyDistinguishesShares(t *testing.T) {
	a := shareKey("primary", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeef"]`))
	b := shareKey("primary", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeee"]`))
	if a == b {
		t.Fatal("different nonces must produce different keys")
	}

	// Same share with different whitespace must still dedupe.
	spaced := shareKey("primary", json.RawMessage(`[ "w.rig" , "j1" , "00" , "65a1b2c3" , "deadbeef" ]`))
	if a != spaced {
		t.Fatalf("whitespace should not change the share key:\n%q\n%q", a, spaced)
	}

	fee := shareKey("fee:fw1", json.RawMessage(`["w.rig","j1","00","65a1b2c3","deadbeef"]`))
	if a == fee {
		t.Fatal("fee and primary scopes must not collide")
	}
}

func TestRewriteReplyIDKeepsVerdict(t *testing.T) {
	in := []byte(`{"id":5,"result":false,"error":[22,"duplicate",null]}`)
	out := rewriteReplyID(in, json.RawMessage(`"abc"`))
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("rewrite produced invalid JSON: %v (%s)", err, out)
	}
	if got["id"] != "abc" || got["result"] != false {
		t.Fatalf("rewrite mismatch: %s", out)
	}
	if rewriteReplyID(nil, json.RawMessage(`1`)) != nil {
		t.Fatal("empty verdict must not be rewritten")
	}
}

// TestDuplicateSubmitAnsweredFromCache proves that a firmware retry of the same
// share reaches the pool only once and is answered with the original verdict,
// so neither the pool nor the miner counts it as a rejected share.
func TestDuplicateSubmitAnsweredFromCache(t *testing.T) {
	origPeriod := FeeSchedulePeriod
	FeeSchedulePeriod = time.Hour // keep the first fee window out of this test
	defer func() { FeeSchedulePeriod = origPeriod }()

	primaryPool := startMockStratumPool(t, "job_dedup", 64, "aa000001")
	feePool := startMockStratumPool(t, "job_fee", 64, "bb000002")

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-dedup",
		Name:             "重复份额去重",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Currency:         "BTC",
		Protocol:         "stratum",
		PrimaryUpstream:  primaryPool.addr(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "lossless",
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-dedup",
			Percent:  1.0,
			Wallet:   "jet55555",
			Worker:   "{client_wallet}",
			PoolAddr: feePool.addr(),
		}},
		IdleTimeoutSec: 30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(200), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatalf("miner dial failed: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))

	send := func(v any) {
		b, _ := json.Marshal(v)
		if _, werr := c.Write(append(b, '\n')); werr != nil {
			t.Fatalf("write failed: %v", werr)
		}
	}
	msgCh := make(chan stratumMsg, 128)
	go func() {
		sc := bufio.NewScanner(c)
		sc.Buffer(make([]byte, 64*1024), 512*1024)
		for sc.Scan() {
			var m stratumMsg
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				msgCh <- m
			}
		}
		close(msgCh)
	}()

	send(map[string]any{"id": 1, "method": "mining.subscribe", "params": []any{"AeroMiner/1.0"}})
	send(map[string]any{"id": 2, "method": "mining.authorize", "params": []any{"userWallet.rig01", "x"}})

	waitResult := func(id float64) bool {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case m := <-msgCh:
				if m.Method != "" {
					continue
				}
				if got, ok := m.ID.(float64); ok && got == id {
					return isAcceptedResult(m.Result, m.Error)
				}
			case <-deadline:
				t.Fatalf("timed out waiting for response id=%v", id)
			}
		}
	}

	jobID := ""
	deadline := time.After(5 * time.Second)
	for jobID == "" {
		select {
		case m := <-msgCh:
			if strings.EqualFold(m.Method, "mining.notify") {
				var arr []any
				if json.Unmarshal(m.Params, &arr) == nil && len(arr) > 0 {
					jobID, _ = arr[0].(string)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for primary mining.notify")
		}
	}

	// First copy must be forwarded and accepted.
	send(map[string]any{"id": 100, "method": "mining.submit", "params": []any{"userWallet.rig01", jobID, "00000001", "65a1b2c3", "deadbeef"}})
	if !waitResult(100) {
		t.Fatal("first submit should be accepted")
	}
	// Same share again (firmware retry) with a new request id.
	send(map[string]any{"id": 101, "method": "mining.submit", "params": []any{"userWallet.rig01", jobID, "00000001", "65a1b2c3", "deadbeef"}})
	if !waitResult(101) {
		t.Fatal("retried submit should replay the accepted verdict instead of being rejected")
	}
	// A different share must still be forwarded.
	send(map[string]any{"id": 102, "method": "mining.submit", "params": []any{"userWallet.rig01", jobID, "00000001", "65a1b2c3", "deadbeee"}})
	if !waitResult(102) {
		t.Fatal("a different nonce must be forwarded and accepted")
	}

	_, submits, badJobs := primaryPool.snapshot()
	if len(submits) != 2 {
		t.Fatalf("expected the pool to receive 2 shares, got %d (%+v)", len(submits), submits)
	}
	if len(badJobs) != 0 {
		t.Fatalf("no share should reach the pool with an unknown job id, got %v", badJobs)
	}
}
