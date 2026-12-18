package proxy

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
)

func getFreePort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return uint16(port)
}

// isShortFeeJobID reports whether jid is an opaque fee-window job id produced by
// shortFeeJobID ("z" + 7 hex chars) instead of the pool's original long job id.
func isShortFeeJobID(jid string) bool {
	if len(jid) != 8 || jid[0] != 'z' {
		return false
	}
	for _, c := range jid[1:] {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func newTestServerConfig(t *testing.T, rules []config.ForwardRule) (*config.ServerConfig, tls.Certificate) {
	t.Helper()
	tmpDir := t.TempDir()
	cfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatalf("load server config: %v", err)
	}
	cfg.Lock()
	cfg.Rules = rules
	cfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "cert.pem"), filepath.Join(tmpDir, "key.pem"), "127.0.0.1")
	if err != nil {
		t.Fatalf("ensure cert: %v", err)
	}
	return cfg, cert
}

func TestTTSMixedProtocolSamePort(t *testing.T) {
	// Start mock upstream echo server that prefixes responses to prove full-duplex forwarding
	// and verify the very first byte (e.g. '{' = 0x7b) is preserved via peekConn.
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("upstream listen: %v", err)
	}
	defer upLn.Close()

	go func() {
		for {
			c, err := upLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					line := sc.Text()
					_, _ = conn.Write([]byte("ECHO:" + line + "\n"))
				}
			}(c)
		}
	}()

	ttsPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:              "rule-tts",
		Name:            "TTS混合端口测试",
		Enabled:         true,
		ListenPort:      ttsPort,
		Mode:            "tts",
		Protocol:        "auto",
		PrimaryUpstream: upLn.Addr().String(),
		IdleTimeoutSec:  30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(100), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	addr := fmt.Sprintf("127.0.0.1:%d", ttsPort)

	// 1. Plain TCP client on the TTS port
	plainConn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("plain TCP dial failed: %v", err)
	}
	defer plainConn.Close()
	_ = plainConn.SetDeadline(time.Now().Add(5 * time.Second))

	// 2. TLS client on the EXACT SAME TTS port simultaneously
	tlsConn, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", addr, &tls.Config{
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
	})
	if err != nil {
		t.Fatalf("TLS dial on TTS port failed: %v", err)
	}
	defer tlsConn.Close()
	_ = tlsConn.SetDeadline(time.Now().Add(5 * time.Second))

	// Send Stratum-like JSON payloads from both clients concurrently
	plainMsgs := []string{
		`{"id":1,"method":"mining.authorize","params":["plainUser.rig1","x"]}`,
		`{"id":2,"method":"mining.submit","params":["plainUser.rig1","j1","00","00","00"]}`,
	}
	tlsMsgs := []string{
		`{"id":1,"method":"mining.authorize","params":["tlsUser.rig2","x"]}`,
		`{"id":2,"method":"mining.submit","params":["tlsUser.rig2","j2","11","22","33"]}`,
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		rd := bufio.NewReader(plainConn)
		for _, msg := range plainMsgs {
			if _, err := plainConn.Write([]byte(msg + "\n")); err != nil {
				errCh <- fmt.Errorf("plain write: %w", err)
				return
			}
			resp, err := rd.ReadString('\n')
			if err != nil {
				errCh <- fmt.Errorf("plain read: %w", err)
				return
			}
			want := "ECHO:" + msg + "\n"
			if resp != want {
				errCh <- fmt.Errorf("plain mismatch: got %q, want %q", resp, want)
				return
			}
		}
	}()

	go func() {
		defer wg.Done()
		rd := bufio.NewReader(tlsConn)
		for _, msg := range tlsMsgs {
			if _, err := tlsConn.Write([]byte(msg + "\n")); err != nil {
				errCh <- fmt.Errorf("tls write: %w", err)
				return
			}
			resp, err := rd.ReadString('\n')
			if err != nil {
				errCh <- fmt.Errorf("tls read: %w", err)
				return
			}
			want := "ECHO:" + msg + "\n"
			if resp != want {
				errCh <- fmt.Errorf("tls mismatch: got %q, want %q", resp, want)
				return
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	// Verify both sessions are tracked with distinct detected source types ("tts/tcp" & "tts/tls")
	var hasTCP, hasTLS bool
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sessions := mgr.ListSessions()
		hasTCP, hasTLS = false, false
		for _, s := range sessions {
			if s.SourceType == "tts/tcp" {
				hasTCP = true
			}
			if s.SourceType == "tts/tls" {
				hasTLS = true
			}
		}
		if hasTCP && hasTLS {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !hasTCP || !hasTLS {
		t.Fatalf("expected both tts/tcp and tts/tls active sessions, got hasTCP=%v hasTLS=%v sessions=%+v",
			hasTCP, hasTLS, mgr.ListSessions())
	}
}

func TestCheckIPAccess(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		allowCSV   string
		denyCSV    string
		want       bool
	}{
		{
			name:       "empty_lists_allow_all",
			remoteAddr: "203.0.113.5:54321",
			allowCSV:   "",
			denyCSV:    "",
			want:       true,
		},
		{
			name:       "allow_exact_ipv4_hit",
			remoteAddr: "192.168.1.10:3333",
			allowCSV:   "192.168.1.10, 10.0.0.5",
			denyCSV:    "",
			want:       true,
		},
		{
			name:       "allow_exact_ipv4_miss",
			remoteAddr: "192.168.1.11:3333",
			allowCSV:   "192.168.1.10, 10.0.0.5",
			denyCSV:    "",
			want:       false,
		},
		{
			name:       "allow_cidr_hit",
			remoteAddr: "10.20.30.40:9999",
			allowCSV:   "10.20.0.0/16",
			denyCSV:    "",
			want:       true,
		},
		{
			name:       "allow_cidr_miss",
			remoteAddr: "10.21.30.40:9999",
			allowCSV:   "10.20.0.0/16",
			denyCSV:    "",
			want:       false,
		},
		{
			name:       "deny_exact_ip",
			remoteAddr: "198.51.100.7:1234",
			allowCSV:   "",
			denyCSV:    "198.51.100.7",
			want:       false,
		},
		{
			name:       "deny_cidr_block",
			remoteAddr: "172.16.5.99:4444",
			allowCSV:   "",
			denyCSV:    "172.16.0.0/12",
			want:       false,
		},
		{
			name:       "deny_cidr_not_matched",
			remoteAddr: "172.32.0.1:4444",
			allowCSV:   "",
			denyCSV:    "172.16.0.0/12",
			want:       true,
		},
		{
			name:       "deny_takes_precedence_over_allow",
			remoteAddr: "192.168.1.50:5555",
			allowCSV:   "192.168.1.0/24",
			denyCSV:    "192.168.1.50",
			want:       false,
		},
		{
			name:       "allowed_in_cidr_and_not_denied",
			remoteAddr: "192.168.1.51:5555",
			allowCSV:   "192.168.1.0/24",
			denyCSV:    "192.168.1.50",
			want:       true,
		},
		{
			name:       "ipv6_exact_and_cidr",
			remoteAddr: "[2001:db8:abcd::1]:40000",
			allowCSV:   "2001:db8::/32",
			denyCSV:    "",
			want:       true,
		},
		{
			name:       "ipv6_deny_takes_precedence",
			remoteAddr: "[2001:db8:abcd::1]:40000",
			allowCSV:   "2001:db8::/32",
			denyCSV:    "2001:db8:abcd::1",
			want:       false,
		},
		{
			name:       "bare_ip_without_port",
			remoteAddr: "127.0.0.1",
			allowCSV:   "127.0.0.0/8",
			denyCSV:    "",
			want:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := checkIPAccess(tc.remoteAddr, tc.allowCSV, tc.denyCSV)
			if got != tc.want {
				t.Fatalf("checkIPAccess(%q, allow=%q, deny=%q) = %v, want %v",
					tc.remoteAddr, tc.allowCSV, tc.denyCSV, got, tc.want)
			}
		})
	}

	// Integration verification: a rule with DenyIPs="127.0.0.1" immediately closes local connections
	t.Run("manager_enforces_deny_ip", func(t *testing.T) {
		upLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer upLn.Close()

		listenPort := getFreePort(t)
		cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
			ID:              "rule-acl",
			Name:            "ACL拦截测试",
			Enabled:         true,
			ListenPort:      listenPort,
			Mode:            "tcp",
			Protocol:        "tcp",
			PrimaryUpstream: upLn.Addr().String(),
			DenyIPs:         "127.0.0.1",
		}})
		mgr := NewManager(cfg, NewLogBuffer(50), cert)
		defer mgr.Shutdown()
		mgr.SyncRules()

		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 2*time.Second)
		if err != nil {
			t.Fatalf("dial failed: %v", err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 16)
		if _, err := conn.Read(buf); err == nil {
			t.Fatal("expected connection from denied IP to be closed immediately")
		}
		stats := mgr.AllRuleStats()["rule-acl"]
		if stats.TotalConns != 0 {
			t.Fatalf("denied connection should not count as accepted session, got TotalConns=%d", stats.TotalConns)
		}
	})
}

func TestCompatibleFeeSelectorAndRewrite(t *testing.T) {
	t.Run("exact_multi_wallet_weight_distribution", func(t *testing.T) {
		cases := []struct {
			name    string
			targets []FeeTarget
			total   int
		}{
			{
				name: "10pct_and_5pct",
				targets: []FeeTarget{
					{ID: "fw1", Percent: 10.0, Wallet: "feeWalletA", Worker: "wA"},
					{ID: "fw2", Percent: 5.0, Wallet: "feeWalletB", Worker: "wB"},
				},
				total: 10000,
			},
			{
				name: "30pct_and_20pct",
				targets: []FeeTarget{
					{ID: "fw1", Percent: 30.0, Wallet: "feeWalletA", Worker: "wA"},
					{ID: "fw2", Percent: 20.0, Wallet: "feeWalletB", Worker: "wB"},
				},
				total: 10000,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				sel := NewCompatibleFeeSelector()
				counts := map[string]int{"primary": 0}
				for _, tgt := range tc.targets {
					counts[tgt.ID] = 0
				}
				for i := 0; i < tc.total; i++ {
					picked := sel.Pick(tc.targets)
					if picked == nil {
						counts["primary"]++
					} else {
						counts[picked.ID]++
					}
				}

				sumPct := 0.0
				for _, tgt := range tc.targets {
					sumPct += tgt.Percent
					expected := int(float64(tc.total) * tgt.Percent / 100.0)
					diff := counts[tgt.ID] - expected
					if diff < 0 {
						diff = -diff
					}
					t.Logf("[%s] %s: got=%d expected=%d (%.2f%%)",
						tc.name, tgt.ID, counts[tgt.ID], expected, float64(counts[tgt.ID])*100.0/float64(tc.total))
					if diff > 1 {
						t.Errorf("[%s] %s weight drift too large: got %d, expected %d (±1)",
							tc.name, tgt.ID, counts[tgt.ID], expected)
					}
				}
				expectedPrimary := int(float64(tc.total) * (100.0 - sumPct) / 100.0)
				diffPrimary := counts["primary"] - expectedPrimary
				if diffPrimary < 0 {
					diffPrimary = -diffPrimary
				}
				t.Logf("[%s] primary: got=%d expected=%d (%.2f%%)",
					tc.name, counts["primary"], expectedPrimary, float64(counts["primary"])*100.0/float64(tc.total))
				if diffPrimary > len(tc.targets) {
					t.Errorf("[%s] primary count drift too large: got %d, expected %d",
						tc.name, counts["primary"], expectedPrimary)
				}
			})
		}
	})

	t.Run("stratum_authorize_and_submit_wallet_rewrite", func(t *testing.T) {
		// Case 1: Custom worker specified
		targetExplicit := FeeTarget{Wallet: "feeWallet1", Worker: "customRig"}
		authLine := []byte(`{"id":1,"method":"mining.authorize","params":["userWallet.origRig01","x"]}`)
		outAuth, changed := rewriteStratumLoginLine(authLine, targetExplicit)
		if !changed {
			t.Fatal("expected mining.authorize to be rewritten")
		}
		var authObj map[string]any
		if err := json.Unmarshal(outAuth, &authObj); err != nil {
			t.Fatalf("unmarshal rewritten auth: %v", err)
		}
		params := authObj["params"].([]any)
		if params[0] != "feeWallet1.customRig" || params[1] != "x" {
			t.Fatalf("unexpected rewritten authorize params: %v", params)
		}

		// Case 2: Blank custom worker preserves original worker suffix
		targetPreserve := FeeTarget{Wallet: "feeWallet2", Worker: ""}
		submitLine := []byte(`{"id":42,"method":"mining.submit","params":["userWallet.miner09","job_abc","00000001","65a1b2c3","deadbeef"]}`)
		outSub, changed := rewriteStratumLoginLine(submitLine, targetPreserve)
		if !changed {
			t.Fatal("expected mining.submit to be rewritten")
		}
		var subObj map[string]any
		if err := json.Unmarshal(outSub, &subObj); err != nil {
			t.Fatalf("unmarshal rewritten submit: %v", err)
		}
		subParams := subObj["params"].([]any)
		if subParams[0] != "feeWallet2.miner09" {
			t.Fatalf("expected preserved worker suffix 'feeWallet2.miner09', got %v", subParams[0])
		}
		if subParams[1] != "job_abc" || subParams[4] != "deadbeef" {
			t.Fatalf("other submit params must remain intact, got %v", subParams)
		}

		// Case 3: Wallet already contains '.' should not append extra worker
		targetDotted := FeeTarget{Wallet: "feeWallet3.fixed", Worker: "ignored"}
		if got := formatFeeLogin(targetDotted, "user.rig"); got != "feeWallet3.fixed" {
			t.Fatalf("dotted wallet should not be modified, got %q", got)
		}

		// Case 4: Object-style login (e.g. RandomX/XMRig)
		loginObjLine := []byte(`{"id":1,"method":"login","params":{"login":"userXMR.cpu01","pass":"x"}}`)
		outLogin, changed := rewriteStratumLoginLine(loginObjLine, targetPreserve)
		if !changed {
			t.Fatal("expected object-style login to be rewritten")
		}
		var loginMap map[string]any
		if err := json.Unmarshal(outLogin, &loginMap); err != nil {
			t.Fatal(err)
		}
		if loginMap["params"].(map[string]any)["login"] != "feeWallet2.cpu01" {
			t.Fatalf("unexpected object-style login rewrite: %v", loginMap)
		}

		// Case 5: Unrelated method (mining.subscribe) must not be modified
		subMethodLine := []byte(`{"id":0,"method":"mining.subscribe","params":["cgminer/4.11"]}`)
		outUnchanged, changed := rewriteStratumLoginLine(subMethodLine, targetExplicit)
		if changed || string(outUnchanged) != string(subMethodLine) {
			t.Fatalf("mining.subscribe should not be rewritten, changed=%v out=%s", changed, outUnchanged)
		}
	})

	t.Run("compatible_proxy_end_to_end_rewrite", func(t *testing.T) {
		primaryPool := startMockStratumPool(t, "compat_primary_job", 64, "11110001")
		feePool := startMockStratumPool(t, "compat_fee_job", 64, "22220002")

		listenPort := getFreePort(t)
		cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
			ID:              "rule-compat",
			Name:            "兼容模式分账测试",
			Enabled:         true,
			ListenPort:      listenPort,
			Mode:            "tcp",
			Protocol:        "stratum",
			PrimaryUpstream: primaryPool.addr(),
			FeeConnectMode:  "compatible",
			FeeWallets: []config.FeeWallet{{
				ID:       "fw-compat",
				Percent:  50.0, // Conn #1 -> primary, Conn #2 -> feePool
				Wallet:   "compatFeeWallet",
				Worker:   "", // Preserve original worker suffix
				PoolAddr: feePool.addr(),
			}},
			IdleTimeoutSec: 30,
		}})

		mgr := NewManager(cfg, NewLogBuffer(100), cert)
		defer mgr.Shutdown()
		mgr.SyncRules()

		runMinerSession := func(worker string, wantJob string) {
			t.Helper()
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
			if err != nil {
				t.Fatalf("dial failed: %v", err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))

			rd := bufio.NewReader(c)
			_, _ = c.Write([]byte(fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":["userOrig.%s","x"]}`+"\n", worker)))
			// Read auth response, set_difficulty, notify
			var gotJob string
			for i := 0; i < 4; i++ {
				line, err := rd.ReadString('\n')
				if err != nil {
					t.Fatalf("read failed: %v", err)
				}
				if strings.Contains(line, `"mining.notify"`) {
					var m stratumMsg
					_ = json.Unmarshal([]byte(line), &m)
					gotJob = extractNotifyJobID(m.Params)
					break
				}
			}
			if gotJob != wantJob {
				t.Fatalf("worker %s got job %q, want %q", worker, gotJob, wantJob)
			}
			_, _ = c.Write([]byte(fmt.Sprintf(`{"id":2,"method":"mining.submit","params":["userOrig.%s","%s","00000001","65a1b2c3","deadbeef"]}`+"\n", worker, gotJob)))
			resp, err := rd.ReadString('\n')
			if err != nil || !strings.Contains(resp, `"result":true`) {
				t.Fatalf("submit failed for %s: resp=%q err=%v", worker, resp, err)
			}
		}

		// Session 1 -> primary (weight 50 < 100)
		runMinerSession("rigA", "compat_primary_job")
		// Session 2 -> feePool (weight 100 >= 100)
		runMinerSession("rigB", "compat_fee_job")

		pAuths, pSubmits, _ := primaryPool.snapshot()
		fAuths, fSubmits, _ := feePool.snapshot()
		if len(pAuths) != 1 || pAuths[0] != "userOrig.rigA" || len(pSubmits) != 1 {
			t.Fatalf("unexpected primary pool records: auths=%v submits=%+v", pAuths, pSubmits)
		}
		if len(fAuths) != 1 || fAuths[0] != "compatFeeWallet.rigB" || len(fSubmits) != 1 || fSubmits[0].User != "compatFeeWallet.rigB" {
			t.Fatalf("unexpected fee pool records (rewrite failed?): auths=%v submits=%+v", fAuths, fSubmits)
		}
		if stats := mgr.AllRuleStats()["rule-compat"]; stats.CustomFeeShares != 1 {
			t.Fatalf("expected CustomFeeShares=1, got %d", stats.CustomFeeShares)
		}
	})
}

type recordedSubmit struct {
	User  string
	JobID string
}

type mockStratumPool struct {
	ln          net.Listener
	jobID       string
	diff        int
	en1         string
	preAuthDiff bool // push set_difficulty right after mining.subscribe
	mu          sync.Mutex
	auths       []string
	submits     []recordedSubmit
	badJobs     []string
	stopOnce    sync.Once
}

func startMockStratumPool(t *testing.T, jobID string, diff int, en1 string) *mockStratumPool {
	return startMockStratumPoolOpts(t, jobID, diff, en1, false)
}

// startMockStratumPoolPreAuthDiff delivers difficulty before mining.authorize, which
// mirrors pools that push difficulty on subscribe and lets the fee pre-connect read a
// real working difficulty instead of the observer's 1.0 default.
func startMockStratumPoolPreAuthDiff(t *testing.T, jobID string, diff int, en1 string) *mockStratumPool {
	return startMockStratumPoolOpts(t, jobID, diff, en1, true)
}

func startMockStratumPoolOpts(t *testing.T, jobID string, diff int, en1 string, preAuthDiff bool) *mockStratumPool {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("mock pool listen: %v", err)
	}
	p := &mockStratumPool{
		ln:          ln,
		jobID:       jobID,
		diff:        diff,
		en1:         en1,
		preAuthDiff: preAuthDiff,
	}
	go p.serve()
	t.Cleanup(func() { p.close() })
	return p
}

func (p *mockStratumPool) addr() string {
	return p.ln.Addr().String()
}

func (p *mockStratumPool) close() {
	p.stopOnce.Do(func() {
		_ = p.ln.Close()
	})
}

func (p *mockStratumPool) serve() {
	for {
		c, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.handleConn(c)
	}
}

func (p *mockStratumPool) handleConn(c net.Conn) {
	defer c.Close()
	var wmu sync.Mutex
	send := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		_, _ = c.Write(append(b, '\n'))
		wmu.Unlock()
	}

	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 64*1024), 512*1024)
	for sc.Scan() {
		var msg stratumMsg
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch strings.ToLower(msg.Method) {
		case "mining.subscribe":
			send(map[string]any{
				"id":     msg.ID,
				"result": []any{[]any{[]any{"mining.notify", "sub1"}}, p.en1, 4},
				"error":  nil,
			})
			if p.preAuthDiff {
				send(map[string]any{"id": nil, "method": "mining.set_difficulty", "params": []any{p.diff}})
			}
		case "mining.authorize":
			var params []any
			_ = json.Unmarshal(msg.Params, &params)
			if len(params) > 0 {
				if u, ok := params[0].(string); ok {
					p.mu.Lock()
					p.auths = append(p.auths, u)
					p.mu.Unlock()
				}
			}
			send(map[string]any{"id": msg.ID, "result": true, "error": nil})
			// Immediately push difficulty + initial job notify
			send(map[string]any{"id": nil, "method": "mining.set_difficulty", "params": []any{p.diff}})
			send(map[string]any{
				"id":     nil,
				"method": "mining.notify",
				"params": []any{
					p.jobID,
					"000000000000000000024bead8df69990852c202db0e0097c1a12ea637d7e96d",
					"0100000001000000",
					"ffffffff",
					[]any{},
					"20000000",
					"1703a30c",
					"65a1b2c3",
					false,
				},
			})
		case "mining.submit":
			var params []any
			_ = json.Unmarshal(msg.Params, &params)
			var user, jid string
			if len(params) >= 1 {
				user, _ = params[0].(string)
			}
			if len(params) >= 2 {
				jid, _ = params[1].(string)
			}
			p.mu.Lock()
			if jid == p.jobID {
				p.submits = append(p.submits, recordedSubmit{User: user, JobID: jid})
				p.mu.Unlock()
				send(map[string]any{"id": msg.ID, "result": true, "error": nil})
			} else {
				p.badJobs = append(p.badJobs, jid)
				p.mu.Unlock()
				send(map[string]any{"id": msg.ID, "result": false, "error": []any{21, "job not found", nil}})
			}
		}
	}
}

func (p *mockStratumPool) snapshot() (auths []string, submits []recordedSubmit, badJobs []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	auths = append([]string(nil), p.auths...)
	submits = append([]recordedSubmit(nil), p.submits...)
	badJobs = append([]string(nil), p.badJobs...)
	return
}

func TestEfficientLosslessFeeSplit(t *testing.T) {
	origPeriod := FeeSchedulePeriod
	origMinWindow := FeeMinWindow
	FeeSchedulePeriod = 5 * time.Second
	FeeMinWindow = 1 * time.Second
	defer func() {
		FeeSchedulePeriod = origPeriod
		FeeMinWindow = origMinWindow
	}()

	primaryPool := startMockStratumPool(t, "primary_job_1", 64, "aaaa0001")
	feePool := startMockStratumPool(t, "fee_job_1", 128, "bbbb0002")

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-lossless",
		Name:             "无损分账测试规则",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Protocol:         "stratum",
		PrimaryUpstream:  primaryPool.addr(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "lossless",
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-custom",
			Percent:  40.0, // 40% of 5s = 2s fee window, 3s primary window
			Wallet:   "customFeeWallet",
			Worker:   "feeRig01",
			PoolAddr: feePool.addr(),
		}},
		IdleTimeoutSec: 30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(200), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	// Single persistent miner TCP connection throughout the entire primary -> fee -> primary cycle
	minerConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatalf("miner dial failed: %v", err)
	}
	defer minerConn.Close()
	_ = minerConn.SetDeadline(time.Now().Add(15 * time.Second))

	var writeMu sync.Mutex
	sendMiner := func(v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		writeMu.Lock()
		_, err := minerConn.Write(append(b, '\n'))
		writeMu.Unlock()
		if err != nil {
			t.Fatalf("miner write failed: %v", err)
		}
	}

	// Reader goroutine feeds parsed messages into a channel so test can cleanly await notifications & responses
	msgCh := make(chan stratumMsg, 64)
	readErrCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(minerConn)
		sc.Buffer(make([]byte, 64*1024), 512*1024)
		for sc.Scan() {
			var m stratumMsg
			if err := json.Unmarshal(sc.Bytes(), &m); err == nil {
				msgCh <- m
			}
		}
		if err := sc.Err(); err != nil {
			readErrCh <- err
		}
		close(msgCh)
	}()

	awaitNotify := func(wantJobSuffix string, wantClean *bool, timeout time.Duration) string {
		t.Helper()
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case m, ok := <-msgCh:
				if !ok {
					t.Fatalf("miner connection closed prematurely while waiting for job %q", wantJobSuffix)
				}
				if strings.ToLower(m.Method) == "mining.notify" {
					var params []any
					_ = json.Unmarshal(m.Params, &params)
					if len(params) > 0 {
						if jid, _ := params[0].(string); jid == wantJobSuffix || strings.HasSuffix(jid, "_"+wantJobSuffix) || (strings.HasPrefix(wantJobSuffix, "fee_job") && isShortFeeJobID(jid)) {
							if wantClean != nil {
								clean, ok := params[len(params)-1].(bool)
								if !ok || clean != *wantClean {
									t.Fatalf("notify for %q expected clean_jobs=%v, got %v", jid, *wantClean, params[len(params)-1])
								}
							}
							return jid
						}
					}
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for mining.notify matching %q", wantJobSuffix)
			}
		}
	}

	awaitSubmitResult := func(wantID int, timeout time.Duration) {
		t.Helper()
		wantIDStr := fmt.Sprintf("%d", wantID)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case m, ok := <-msgCh:
				if !ok {
					t.Fatalf("miner connection closed prematurely while waiting for submit id=%d", wantID)
				}
				if m.Method == "" && idToString(m.ID) == wantIDStr {
					if !isAcceptedResult(m.Result, m.Error) {
						t.Fatalf("submit id=%d rejected: result=%s error=%s", wantID, string(m.Result), string(m.Error))
					}
					return
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for submit response id=%d", wantID)
			}
		}
	}

	// Step 1: Subscribe & Authorize as user's primary wallet
	sendMiner(map[string]any{"id": 1, "method": "mining.subscribe", "params": []any{"TestMiner/1.0"}})
	sendMiner(map[string]any{"id": 2, "method": "mining.authorize", "params": []any{"userPrimaryWallet.rig01", "x"}})

	// Wait for initial primary job
	awaitNotify("primary_job_1", nil, 3*time.Second)

	// Submit 2 shares to primary pool during primary window
	sendMiner(map[string]any{"id": 101, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", "primary_job_1", "00000001", "65a1b2c3", "11111111"}})
	awaitSubmitResult(101, 2*time.Second)
	sendMiner(map[string]any{"id": 102, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", "primary_job_1", "00000002", "65a1b2c3", "22222222"}})
	awaitSubmitResult(102, 2*time.Second)

	// Step 2: Wait for automatic switch to fee pool (should push clean_jobs=true with prefixed fee_job_1)
	trueVal := true
	feeJobID := awaitNotify("fee_job_1", &trueVal, 6*time.Second)

	// Verify session transparently reports InFeeWindow == true
	sessions := mgr.ListSessions()
	if len(sessions) != 1 || !sessions[0].InFeeWindow {
		t.Fatalf("expected active session with InFeeWindow=true during fee window, got %+v", sessions)
	}

	// Submit 2 shares on the SAME TCP connection using feeJobID -> proxy strips prefix and routes to feePool
	sendMiner(map[string]any{"id": 201, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", feeJobID, "00000003", "65a1b2c3", "33333333"}})
	awaitSubmitResult(201, 2*time.Second)
	sendMiner(map[string]any{"id": 202, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", feeJobID, "00000004", "65a1b2c3", "44444444"}})
	awaitSubmitResult(202, 2*time.Second)

	// Step 3: Wait for fee window to end and seamlessly restore primary_job_1.
	// The pool kept pushing the same job during the short fee window, so the proxy
	// must hand it back WITHOUT forcing clean_jobs: restarting the identical job
	// would make the ASIC re-find and re-submit shares F2Pool already accepted
	// (duplicate rejects).
	falseVal := false
	awaitNotify("primary_job_1", &falseVal, 5*time.Second)

	// Verify lossless in-flight routing: a late share for feeJobID submitted AFTER switching back
	// must still route by job_id to feePool (NOT rejected by primaryPool!).
	sendMiner(map[string]any{"id": 203, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", feeJobID, "00000005", "65a1b2c3", "55555555"}})
	awaitSubmitResult(203, 2*time.Second)

	// Continue submitting primary shares on the exact same uninterrupted connection
	sendMiner(map[string]any{"id": 103, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", "primary_job_1", "00000006", "65a1b2c3", "66666666"}})
	awaitSubmitResult(103, 2*time.Second)
	sendMiner(map[string]any{"id": 104, "method": "mining.submit", "params": []any{"userPrimaryWallet.rig01", "primary_job_1", "00000007", "65a1b2c3", "77777777"}})
	awaitSubmitResult(104, 2*time.Second)

	// Verify pool-side records and Manager stats
	pAuths, pSubmits, pBad := primaryPool.snapshot()
	fAuths, fSubmits, fBad := feePool.snapshot()

	if len(pBad) != 0 {
		t.Fatalf("primary pool received misrouted/bad jobs: %v", pBad)
	}
	if len(fBad) != 0 {
		t.Fatalf("fee pool received misrouted/bad jobs: %v", fBad)
	}
	if len(pAuths) != 1 || pAuths[0] != "userPrimaryWallet.rig01" {
		t.Fatalf("unexpected primary pool auths: %v", pAuths)
	}
	if len(fAuths) != 1 || fAuths[0] != "customFeeWallet.feeRig01" {
		t.Fatalf("unexpected fee pool auths: %v", fAuths)
	}
	if len(pSubmits) != 4 {
		t.Fatalf("expected 4 primary shares, got %d (%+v)", len(pSubmits), pSubmits)
	}
	for _, s := range pSubmits {
		if s.User != "userPrimaryWallet.rig01" || s.JobID != "primary_job_1" {
			t.Fatalf("unexpected primary share record: %+v", s)
		}
	}
	if len(fSubmits) != 3 {
		t.Fatalf("expected 3 fee shares (2 in-window + 1 lossless late share), got %d (%+v)", len(fSubmits), fSubmits)
	}
	for _, s := range fSubmits {
		if s.User != "customFeeWallet.feeRig01" || s.JobID != "fee_job_1" {
			t.Fatalf("unexpected fee share record (wallet rewrite failed?): %+v", s)
		}
	}

	ruleStats := mgr.AllRuleStats()["rule-lossless"]
	if ruleStats.CustomFeeShares != 3 {
		t.Fatalf("expected RuleStats.CustomFeeShares=3, got %d", ruleStats.CustomFeeShares)
	}
	sessions = mgr.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("expected single uninterrupted session, got %d", len(sessions))
	}
	s := sessions[0]
	if s.InFeeWindow {
		t.Fatal("expected InFeeWindow=false after restoring primary pool")
	}
	if s.FeeSharesSub != 3 || s.FeeSharesAcc != 3 {
		t.Fatalf("expected FeeSharesSub=3 FeeSharesAcc=3, got sub=%d acc=%d", s.FeeSharesSub, s.FeeSharesAcc)
	}
	if s.SharesSubmitted != 4 || s.SharesAccepted != 4 {
		t.Fatalf("expected primary SharesSubmitted=4 SharesAccepted=4, got sub=%d acc=%d", s.SharesSubmitted, s.SharesAccepted)
	}
}

func TestF2PoolPresetsAndClientWalletWorker(t *testing.T) {
	presets := config.DefaultF2PoolFeePresets()
	if len(presets) < 10 {
		t.Fatalf("expected at least 10 F2Pool mainstream coin presets, got %d", len(presets))
	}
	found := make(map[string]string, len(presets))
	for _, p := range presets {
		if p.Wallet != "" || p.Worker != "{client_wallet}" {
			t.Fatalf("unexpected preset defaults for %s: %+v", p.Currency, p)
		}
		if _, _, _, err := config.ParseUpstream(p.PoolAddr, p.PoolTLS); err != nil {
			t.Fatalf("preset %s has invalid pool addr %q: %v", p.Currency, p.PoolAddr, err)
		}
		found[p.Currency] = p.PoolAddr
	}
	if found["PRL"] != "stratum+tcp://pearl.f2pool.com:5500" {
		t.Fatalf("unexpected PRL preset: %q", found["PRL"])
	}
	if found["QTC"] != "stratum+tcp://qtc.f2pool.com:4500" {
		t.Fatalf("unexpected QTC preset: %q", found["QTC"])
	}

	target := FeeTarget{ID: "f2p", Wallet: "jet55555", Worker: "{client_wallet}"}
	cases := map[string]string{
		"customerA.rig01": "jet55555.customerA",
		"bc1qxy2kgdygjrsqtzq2n0yrf2493p83kkfjhx0wlh.rig9": "jet55555.bc1qxy2kgdygjrsqtzq2n0yrf2493p83",
		"0xAbCd1234Ef56.worker2":                          "jet55555.0xAbCd1234Ef56",
		"plainCustomerWallet":                             "jet55555.plainCustomerWallet",
	}
	for in, want := range cases {
		if got := formatFeeLogin(target, in); got != want {
			t.Fatalf("formatFeeLogin(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHotReplaceUnitAndEndToEnd(t *testing.T) {
	t.Run("applyHotReplaceLine_match_modes_and_placeholders", func(t *testing.T) {
		// 1. Disabled rule must never modify lines
		disabledRule := config.ForwardRule{
			HotReplaceEnabled: false,
			HotReplaceWallet:  "newWallet",
		}
		orig := []byte(`{"id":1,"method":"mining.authorize","params":["oldUser.rig01","x"]}`)
		if out, changed := applyHotReplaceLine(orig, disabledRule); changed || string(out) != string(orig) {
			t.Fatalf("disabled hot replace should not rewrite, changed=%v out=%s", changed, out)
		}

		// 2. Blank HotReplaceMatch matches ALL wallets + {client_worker} placeholder
		matchAllRule := config.ForwardRule{
			HotReplaceEnabled: true,
			HotReplaceMatch:   "",
			HotReplaceWallet:  "unifiedWallet",
			HotReplaceWorker:  "{client_worker}",
		}
		outAll, changed := applyHotReplaceLine(orig, matchAllRule)
		if !changed {
			t.Fatal("blank HotReplaceMatch should rewrite any authorize line")
		}
		var objAll map[string]any
		if err := json.Unmarshal(outAll, &objAll); err != nil {
			t.Fatal(err)
		}
		if got := objAll["params"].([]any)[0]; got != "unifiedWallet.rig01" {
			t.Fatalf("match-all with {client_worker} got %v, want unifiedWallet.rig01", got)
		}

		// 3. Exact match filter + {client_wallet} placeholder
		exactRule := config.ForwardRule{
			HotReplaceEnabled: true,
			HotReplaceMatch:   "targetWallet",
			HotReplaceWallet:  "newPoolAccount",
			HotReplaceWorker:  "{client_wallet}",
		}
		hitLine := []byte(`{"id":2,"method":"mining.submit","params":["targetWallet.rig02","job9","00","00","00"]}`)
		outHit, changed := applyHotReplaceLine(hitLine, exactRule)
		if !changed {
			t.Fatal("exact match submit should be rewritten")
		}
		var objHit map[string]any
		if err := json.Unmarshal(outHit, &objHit); err != nil {
			t.Fatal(err)
		}
		hitParams := objHit["params"].([]any)
		if hitParams[0] != "newPoolAccount.targetWallet" || hitParams[1] != "job9" {
			t.Fatalf("exact match with {client_wallet} got params=%v", hitParams)
		}

		// Unmatched wallet must stay untouched
		missLine := []byte(`{"id":3,"method":"mining.authorize","params":["otherWallet.rig03","x"]}`)
		if outMiss, changed := applyHotReplaceLine(missLine, exactRule); changed || string(outMiss) != string(missLine) {
			t.Fatalf("unmatched wallet should not be rewritten, changed=%v out=%s", changed, outMiss)
		}

		// Unrelated Stratum method must stay untouched
		subLine := []byte(`{"id":0,"method":"mining.subscribe","params":["miner/1.0"]}`)
		if outSub, changed := applyHotReplaceLine(subLine, matchAllRule); changed || string(outSub) != string(subLine) {
			t.Fatalf("mining.subscribe should not be rewritten, changed=%v out=%s", changed, outSub)
		}
	})

	t.Run("runHotReplaceProxy_end_to_end", func(t *testing.T) {
		primaryPool := startMockStratumPool(t, "hot_job_1", 64, "cc000001")
		listenPort := getFreePort(t)
		cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
			ID:                "rule-hotreplace",
			Name:              "钱包热替换测试",
			Enabled:           true,
			ListenPort:        listenPort,
			Mode:              "tcp",
			Protocol:          "stratum",
			PrimaryUpstream:   primaryPool.addr(),
			HotReplaceEnabled: true,
			HotReplaceMatch:   "oldWallet",
			HotReplaceWallet:  "replacedWallet",
			HotReplaceWorker:  "{client_wallet}",
			IdleTimeoutSec:    30,
		}})

		mgr := NewManager(cfg, NewLogBuffer(100), cert)
		defer mgr.Shutdown()
		mgr.SyncRules()

		runMiner := func(login string) {
			t.Helper()
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
			if err != nil {
				t.Fatalf("dial failed: %v", err)
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			rd := bufio.NewReader(c)

			_, _ = c.Write([]byte(fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":["%s","x"]}`+"\n", login)))
			// Consume auth ack + set_difficulty + mining.notify
			for i := 0; i < 4; i++ {
				line, err := rd.ReadString('\n')
				if err != nil {
					t.Fatalf("read notify failed for %s: %v", login, err)
				}
				if strings.Contains(line, `"mining.notify"`) {
					break
				}
			}

			_, _ = c.Write([]byte(fmt.Sprintf(`{"id":2,"method":"mining.submit","params":["%s","hot_job_1","00000001","65a1b2c3","deadbeef"]}`+"\n", login)))
			resp, err := rd.ReadString('\n')
			if err != nil || !strings.Contains(resp, `"result":true`) {
				t.Fatalf("submit failed for %s: resp=%q err=%v", login, resp, err)
			}
		}

		// Miner 1 matches HotReplaceMatch -> rewritten to replacedWallet.oldWallet
		runMiner("oldWallet.rig99")
		// Miner 2 does NOT match HotReplaceMatch -> kept verbatim as keepWallet.rig01
		runMiner("keepWallet.rig01")

		auths, submits, badJobs := primaryPool.snapshot()
		if len(badJobs) != 0 {
			t.Fatalf("unexpected bad jobs: %v", badJobs)
		}
		if len(auths) != 2 || auths[0] != "replacedWallet.oldWallet" || auths[1] != "keepWallet.rig01" {
			t.Fatalf("unexpected primary pool auths: %v", auths)
		}
		if len(submits) != 2 || submits[0].User != "replacedWallet.oldWallet" || submits[1].User != "keepWallet.rig01" {
			t.Fatalf("unexpected primary pool submits: %+v", submits)
		}
	})
}

func TestVarDiffWeightedFeePercent(t *testing.T) {
	origPeriod := FeeSchedulePeriod
	origMinWindow := FeeMinWindow
	origDevFee := config.BuiltinDevFeePercent
	FeeSchedulePeriod = 5 * time.Second
	FeeMinWindow = 1 * time.Second
	// Keep this test hermetic: otherwise the built-in BTC dev-fee target also
	// appears in the fee schedule and tries to dial the real F2Pool endpoint.
	config.BuiltinDevFeePercent = 0
	defer func() {
		FeeSchedulePeriod = origPeriod
		FeeMinWindow = origMinWindow
		config.BuiltinDevFeePercent = origDevFee
	}()

	// Reproduce production VarDiff asymmetry:
	// Primary pool has warmed-up high VarDiff (2,097,152) -> 39 shares
	// Fee pool starts at low initial VarDiff (8,192) -> 97 shares
	// Raw share count ratio would be 97 / (39 + 97) = 71.32%, whereas true work ratio is:
	// (97 * 8192) / (39 * 2097152 + 97 * 8192) = 794,624 / 82,583,552 = 0.9622%!
	primaryPool := startMockStratumPool(t, "main_job_hd", 2097152, "aa110001")
	feePool := startMockStratumPool(t, "fee_job_ld", 8192, "bb220002")

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-vardiff",
		Name:             "VarDiff分账精度验证",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Currency:         "BTC",
		Protocol:         "stratum",
		PrimaryUpstream:  primaryPool.addr(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "lossless",
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-vd",
			Percent:  40.0,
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
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))

	send := func(v any) {
		b, _ := json.Marshal(v)
		if _, werr := c.Write(append(b, '\n')); werr != nil {
			t.Fatalf("write failed: %v", werr)
		}
	}

	msgCh := make(chan stratumMsg, 256)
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
	send(map[string]any{"id": 2, "method": "mining.authorize", "params": []any{"wcyyp525301.2x19", "x"}})

	// Wait for initial primary notify
	primaryJobID := ""
	deadline := time.After(3 * time.Second)
	for primaryJobID == "" {
		select {
		case m := <-msgCh:
			if strings.EqualFold(m.Method, "mining.notify") {
				var arr []any
				if json.Unmarshal(m.Params, &arr) == nil && len(arr) > 0 {
					primaryJobID, _ = arr[0].(string)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for primary mining.notify")
		}
	}

	// Submit 39 high-difficulty shares on primary pool. Nonces must differ: the
	// proxy drops repeats of the same share (firmware retries) on purpose.
	for i := 0; i < 39; i++ {
		send(map[string]any{
			"id":     100 + i,
			"method": "mining.submit",
			"params": []any{"wcyyp525301.2x19", primaryJobID, "00000001", "65a1b2c3", fmt.Sprintf("%08x", 0xdead0000+i)},
		})
	}

	// Wait for custom fee window job ("atf_fw-vd_fee_job_ld") and primary share responses
	feeJobID := ""
	acceptedPrimary := 0
	waitFee := time.After(8 * time.Second)
	for feeJobID == "" || acceptedPrimary < 39 {
		select {
		case m := <-msgCh:
			if strings.EqualFold(m.Method, "mining.notify") {
				var arr []any
				if json.Unmarshal(m.Params, &arr) == nil && len(arr) > 0 {
					jid, _ := arr[0].(string)
					if isShortFeeJobID(jid) {
						feeJobID = jid
					}
				}
			} else if m.Method == "" {
				if idNum, ok := m.ID.(float64); ok && idNum >= 100 && idNum < 139 {
					acceptedPrimary++
				}
			}
		case <-waitFee:
			t.Fatalf("timed out waiting for fee job / primary acks: feeJobID=%q acceptedPrimary=%d", feeJobID, acceptedPrimary)
		}
	}

	// Submit 97 low-difficulty shares against the fee job (distinct nonces).
	for i := 0; i < 97; i++ {
		send(map[string]any{
			"id":     1000 + i,
			"method": "mining.submit",
			"params": []any{"wcyyp525301.2x19", feeJobID, "00000001", "65a1b2c3", fmt.Sprintf("%08x", 0xbeef0000+i)},
		})
	}

	acceptedFee := 0
	waitFeeAcks := time.After(5 * time.Second)
	for acceptedFee < 97 {
		select {
		case m := <-msgCh:
			if m.Method == "" {
				if idNum, ok := m.ID.(float64); ok && idNum >= 1000 && idNum < 1097 {
					acceptedFee++
				}
			}
		case <-waitFeeAcks:
			t.Fatalf("timed out waiting for 97 fee share acks: got %d", acceptedFee)
		}
	}

	// Give async stats goroutines a moment to settle
	time.Sleep(50 * time.Millisecond)

	st := mgr.AllRuleStats()["rule-vardiff"]
	if st.MainSharesSub != 39 || st.CustomFeeShares != 97 {
		t.Fatalf("unexpected share counts: main=%d fee=%d", st.MainSharesSub, st.CustomFeeShares)
	}
	wantPct := (97.0 * 8192.0) * 100.0 / (39.0*2097152.0 + 97.0*8192.0) // ~0.9622%
	if st.AvgFeePercent < wantPct-0.02 || st.AvgFeePercent > wantPct+0.02 {
		t.Fatalf("VarDiff-weighted AvgFeePercent mismatch: got %.4f%%, want %.4f%% (unweighted bug would be 71.32%%)", st.AvgFeePercent, wantPct)
	}
	t.Logf("Verified VarDiff-weighted fee ratio: main=39@2097152, fee=97@8192 -> AvgFeePercent=%.4f%% (unweighted=71.32%%)", st.AvgFeePercent)
}

func TestFeeHandshakeReplayAndPostAuthJobSettlement(t *testing.T) {
	origPeriod := FeeSchedulePeriod
	origMinWindow := FeeMinWindow
	origDevFee := config.BuiltinDevFeePercent
	FeeSchedulePeriod = 6 * time.Second // primaryDur = 4.5s > 4s -> exercises 3s pre-warm lead time!
	FeeMinWindow = 1500 * time.Millisecond
	config.BuiltinDevFeePercent = 0 // keep the test off the real F2Pool endpoint
	defer func() {
		FeeSchedulePeriod = origPeriod
		FeeMinWindow = origMinWindow
		config.BuiltinDevFeePercent = origDevFee
	}()

	primaryPool := startMockStratumPoolPreAuthDiff(t, "main_asic_job", 2097152, "11223344")

	// Strict F2Pool-like fee pool:
	// - Sends a pre-auth job immediately on mining.subscribe that becomes INVALID after mining.authorize!
	// - Requires mining.configure ("version-rolling"), records subscribe User-Agent, extranonce.subscribe & suggest_difficulty.
	feeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer feeLn.Close()

	var feeMu sync.Mutex
	var gotConfigure, gotExtranonceSub bool
	var gotAgent string
	var gotSuggestedDiff int
	var staleRejects, validAccepts int

	go func() {
		for {
			conn, err := feeLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				send := func(v any) {
					b, _ := json.Marshal(v)
					_, _ = c.Write(append(b, '\n'))
				}
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var msg stratumMsg
					if json.Unmarshal(sc.Bytes(), &msg) != nil {
						continue
					}
					switch strings.ToLower(msg.Method) {
					case "mining.configure":
						feeMu.Lock()
						gotConfigure = true
						feeMu.Unlock()
						send(map[string]any{"id": msg.ID, "result": map[string]any{"version-rolling": true, "version-rolling.mask": "1fffe000"}, "error": nil})
					case "mining.subscribe":
						var arr []any
						_ = json.Unmarshal(msg.Params, &arr)
						if len(arr) > 0 {
							feeMu.Lock()
							gotAgent, _ = arr[0].(string)
							feeMu.Unlock()
						}
						send(map[string]any{"id": msg.ID, "result": []any{[]any{[]any{"mining.notify", "s1"}}, "55667788", 4}, "error": nil})
						send(map[string]any{"id": nil, "method": "mining.set_difficulty", "params": []any{8192}})
						// Pre-auth job that will be wiped once authorize completes
						send(map[string]any{"id": nil, "method": "mining.notify", "params": []any{"stale_preauth_job", "00", "01", "ff", []any{}, "20000000", "1703a30c", "65a1b2c3", false}})
					case "mining.extranonce.subscribe":
						feeMu.Lock()
						gotExtranonceSub = true
						feeMu.Unlock()
						send(map[string]any{"id": msg.ID, "result": true, "error": nil})
					case "mining.suggest_difficulty":
						var arr []any
						_ = json.Unmarshal(msg.Params, &arr)
						if len(arr) > 0 {
							if d, ok := arr[0].(float64); ok {
								feeMu.Lock()
								gotSuggestedDiff = int(d)
								feeMu.Unlock()
							}
						}
						send(map[string]any{"id": msg.ID, "result": true, "error": nil})
					case "mining.authorize":
						time.Sleep(60 * time.Millisecond) // simulate auth DB round-trip
						send(map[string]any{"id": msg.ID, "result": true, "error": nil})
						// Post-auth difficulty & clean_jobs notify invalidating stale_preauth_job
						send(map[string]any{"id": nil, "method": "mining.set_difficulty", "params": []any{131072}})
						send(map[string]any{"id": nil, "method": "mining.notify", "params": []any{"postauth_valid_job", "00", "01", "ff", []any{}, "20000000", "1703a30c", "65a1b2c3", true}})
					case "mining.submit":
						var arr []any
						_ = json.Unmarshal(msg.Params, &arr)
						jid := ""
						if len(arr) >= 2 {
							jid, _ = arr[1].(string)
						}
						feeMu.Lock()
						if jid == "postauth_valid_job" && gotConfigure {
							validAccepts++
							feeMu.Unlock()
							send(map[string]any{"id": msg.ID, "result": true, "error": nil})
						} else {
							staleRejects++
							feeMu.Unlock()
							send(map[string]any{"id": msg.ID, "result": false, "error": []any{21, "Job not found / stale pre-auth job", nil}})
						}
					}
				}
			}(conn)
		}
	}()

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-zero-reject",
		Name:             "零废片握手测试",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Currency:         "BTC",
		Protocol:         "stratum",
		PrimaryUpstream:  primaryPool.addr(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "traditional", // test on-demand mode with 3s pre-warm too!
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-zr",
			Percent:  25.0,
			Wallet:   "jet55555",
			Worker:   "{client_wallet}",
			PoolAddr: feeLn.Addr().String(),
		}},
		IdleTimeoutSec: 30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(200), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))

	send := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = c.Write(append(b, '\n'))
	}

	msgCh := make(chan stratumMsg, 128)
	go func() {
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			var m stratumMsg
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				msgCh <- m
			}
		}
		close(msgCh)
	}()

	// Real Antminer ASIC handshake sequence. Difficulty is awaited before authorize so
	// the pre-connect below deterministically sees the warmed-up 2097152 diff.
	send(map[string]any{"id": 0, "method": "mining.configure", "params": []any{[]any{"version-rolling"}, map[string]any{"version-rolling.mask": "1fffe000"}}})
	send(map[string]any{"id": 1, "method": "mining.subscribe", "params": []any{"bmminer/2.0.0"}})
	send(map[string]any{"id": 2, "method": "mining.extranonce.subscribe", "params": []any{}})
	sawDiff := false
	diffWait := time.After(5 * time.Second)
	for !sawDiff {
		select {
		case m := <-msgCh:
			if strings.EqualFold(m.Method, "mining.set_difficulty") {
				sawDiff = true
			}
		case <-diffWait:
			t.Fatal("timed out waiting for the primary pool's set_difficulty")
		}
	}
	send(map[string]any{"id": 3, "method": "mining.authorize", "params": []any{"wcyyp525301.2x19", "x"}})

	// Wait for fee window job and assert miner NEVER saw internal "at_*" IDs or "stale_preauth_job"
	feeJob := ""
	timeout := time.After(10 * time.Second)
	for feeJob == "" {
		select {
		case m := <-msgCh:
			if idS := idToString(m.ID); strings.HasPrefix(idS, `"at_`) {
				t.Fatalf("internal fee handshake response leaked to miner: id=%s", idS)
			}
			if strings.EqualFold(m.Method, "mining.notify") {
				var arr []any
				if json.Unmarshal(m.Params, &arr) == nil && len(arr) > 0 {
					jid, _ := arr[0].(string)
					if strings.Contains(jid, "stale_preauth_job") {
						t.Fatalf("miner was prematurely switched onto stale pre-auth job: %s", jid)
					}
					if isShortFeeJobID(jid) {
						feeJob = jid
					}
				}
			}
		case <-timeout:
			t.Fatal("timed out waiting for settled post-auth fee job")
		}
	}

	// Submit share with AsicBoost version-rolling 6th parameter
	send(map[string]any{
		"id":     501,
		"method": "mining.submit",
		"params": []any{"wcyyp525301.2x19", feeJob, "00000001", "65a1b2c3", "deadbeef", "04a2c000"},
	})

	ackWait := time.After(3 * time.Second)
	for {
		select {
		case m := <-msgCh:
			if idS := idToString(m.ID); strings.HasPrefix(idS, `"at_`) {
				t.Fatalf("internal fee handshake response leaked to miner: id=%s", idS)
			}
			if m.Method == "" && idToString(m.ID) == "501" {
				if !isAcceptedResult(m.Result, m.Error) {
					t.Fatalf("fee share was rejected: err=%s", string(m.Error))
				}
				goto doneAck
			}
		case <-ackWait:
			t.Fatal("timed out waiting for fee share ack")
		}
	}
doneAck:
	feeMu.Lock()
	defer feeMu.Unlock()
	if !gotConfigure || gotAgent != "bmminer/2.0.0" || !gotExtranonceSub || gotSuggestedDiff != 131072 {
		t.Fatalf("fee handshake replay mismatch: configure=%v agent=%q extSub=%v sugDiff=%d",
			gotConfigure, gotAgent, gotExtranonceSub, gotSuggestedDiff)
	}
	if staleRejects != 0 || validAccepts != 1 {
		t.Fatalf("expected 0 stale rejects and 1 valid accept, got rejects=%d accepts=%d", staleRejects, validAccepts)
	}
}

func TestCompatibleFeeSessionsHiddenFromListSessions(t *testing.T) {
	primaryPool := startMockStratumPool(t, "compat_vis_primary", 64, "11110001")
	feePool := startMockStratumPool(t, "compat_vis_fee", 64, "22220002")

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:              "rule-compat-hide",
		Name:            "兼容分账隐藏测试",
		Enabled:         true,
		ListenPort:      listenPort,
		Mode:            "tcp",
		Protocol:        "stratum",
		PrimaryUpstream: primaryPool.addr(),
		FeeConnectMode:  "compatible",
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-hide",
			Percent:  50.0, // Conn #1 -> primary, Conn #2 -> feePool (isCompatFee=true)
			Wallet:   "feeSub",
			Worker:   "{client_wallet}",
			PoolAddr: feePool.addr(),
		}},
		IdleTimeoutSec: 30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(100), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	openMiner := func(login string) net.Conn {
		t.Helper()
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
		if err != nil {
			t.Fatalf("dial failed: %v", err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte(fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":[%q,"x"]}`+"\n", login)))
		rd := bufio.NewReader(c)
		for i := 0; i < 4; i++ {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("read failed: %v", err)
			}
			if strings.Contains(line, `"mining.notify"`) {
				break
			}
		}
		return c
	}

	c1 := openMiner("customerSub.rig01")
	defer c1.Close()
	c2 := openMiner("strayOther.rig99")
	defer c2.Close()

	sessions := mgr.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("expected ListSessions to hide dedicated compatible fee session (want 1, got %d): %+v", len(sessions), sessions)
	}
	if sessions[0].Worker != "customerSub.rig01" {
		t.Fatalf("expected visible session to be primary customer miner, got %+v", sessions[0])
	}

	// Compatible fee session on the same port must also converge to the port's canonical customer subaccount.
	fAuths, _, _ := feePool.snapshot()
	if len(fAuths) != 1 || fAuths[0] != "feeSub.customerSub" {
		t.Fatalf("expected compatible fee login to merge into port canonical 'feeSub.customerSub', got %v", fAuths)
	}
}

func TestPortLevelSingleClientWalletFeeWorker(t *testing.T) {
	origPeriod := FeeSchedulePeriod
	origMin := FeeMinWindow
	FeeSchedulePeriod = 4 * time.Second
	FeeMinWindow = 1200 * time.Millisecond
	t.Cleanup(func() {
		FeeSchedulePeriod = origPeriod
		FeeMinWindow = origMin
	})

	primaryPool := startMockStratumPoolPreAuthDiff(t, "main_job_1", 64, "11110001")
	feePool := startMockStratumPoolPreAuthDiff(t, "fee_job_1", 64, "22220002")

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-port-single-worker",
		Name:             "单端口唯一抽水矿工号",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Currency:         "TCP", // disable builtin devfee so only our custom fee target dials feePool
		Protocol:         "stratum",
		PrimaryUpstream:  primaryPool.addr(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "lossless",
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-port",
			Percent:  40.0,
			Wallet:   "mySub",
			Worker:   "{client_wallet}",
			PoolAddr: feePool.addr(),
		}},
		IdleTimeoutSec: 30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(100), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	connectAndAuth := func(login string) (net.Conn, *bufio.Reader) {
		t.Helper()
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
		if err != nil {
			t.Fatalf("dial failed: %v", err)
		}
		rd := bufio.NewReader(c)
		_, _ = c.Write([]byte(`{"id":1,"method":"mining.subscribe","params":["bmminer/2.0"]}` + "\n"))
		_, _ = c.Write([]byte(fmt.Sprintf(`{"id":2,"method":"mining.authorize","params":[%q,"x"]}`+"\n", login)))
		// Wait until observer records the miner login
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, s := range mgr.ListSessions() {
				if s.Worker == login {
					return c, rd
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("observer did not record login %q", login)
		return nil, nil
	}

	// Two normal customer miners on this port establish "custSub" as the port's customer subaccount.
	m1, rd1 := connectAndAuth("custSub.001")
	defer m1.Close()
	m2, _ := connectAndAuth("custSub.002")
	defer m2.Close()

	// A third stray/rogue miner connects to the SAME port with an unrelated wallet name.
	mRogue, rdRogue := connectAndAuth("rogueWallet.999")
	defer mRogue.Close()

	waitAndSubmitFeeShare := func(c net.Conn, rd *bufio.Reader, submitUser string) {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(12 * time.Second))
		var feeJob string
		for feeJob == "" {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for fee notify (%s): %v", submitUser, err)
			}
			var m stratumMsg
			if json.Unmarshal([]byte(line), &m) == nil && strings.EqualFold(m.Method, "mining.notify") {
				jid := extractNotifyJobID(m.Params)
				if isShortFeeJobID(jid) {
					feeJob = jid
				}
			}
		}
		// Submit share (note: m1 submits short worker name without wallet prefix!)
		_, _ = c.Write([]byte(fmt.Sprintf(`{"id":99,"method":"mining.submit","params":[%q,%q,"00000001","65a1b2c3","deadbeef"]}`+"\n", submitUser, feeJob)))
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("waiting for fee submit ack (%s): %v", submitUser, err)
			}
			var m stratumMsg
			if json.Unmarshal([]byte(line), &m) == nil && m.Method == "" && idToString(m.ID) == "99" {
				if !isAcceptedResult(m.Result, m.Error) {
					t.Fatalf("fee submit rejected (%s): %s", submitUser, line)
				}
				return
			}
		}
	}

	// Miner 1 submits using only a short worker suffix ("001" without "custSub."),
	// and the rogue miner submits using "rogueWallet.999". Both MUST arrive at feePool
	// under the single port worker "mySub.custSub".
	waitAndSubmitFeeShare(m1, rd1, "001")
	waitAndSubmitFeeShare(mRogue, rdRogue, "rogueWallet.999")

	fAuths, fSubmits, _ := feePool.snapshot()
	for _, a := range fAuths {
		if a != "mySub.custSub" {
			t.Fatalf("expected all fee pool authorizations on port to be 'mySub.custSub', got auths=%v", fAuths)
		}
	}
	if len(fSubmits) < 2 {
		t.Fatalf("expected at least 2 fee submits, got %+v", fSubmits)
	}
	for _, sub := range fSubmits {
		if sub.User != "mySub.custSub" {
			t.Fatalf("expected every fee submit on port to use 'mySub.custSub', got %+v", fSubmits)
		}
	}
}

func TestPersistentFeeConnUpgradesSuggestedDifficultyAfterPrimaryVarDiff(t *testing.T) {
	origPeriod := FeeSchedulePeriod
	origMin := FeeMinWindow
	FeeSchedulePeriod = 6 * time.Second
	FeeMinWindow = time.Second
	t.Cleanup(func() {
		FeeSchedulePeriod = origPeriod
		FeeMinWindow = origMin
	})

	// Custom primary pool: starts at diff=16 (< 65536), then ramps VarDiff to 2097152 after authorize.
	primaryLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = primaryLn.Close() })
	primaryRamped := make(chan struct{})
	go func() {
		c, err := primaryLn.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			var m stratumMsg
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			switch strings.ToLower(m.Method) {
			case "mining.subscribe":
				_, _ = c.Write([]byte(`{"id":` + string(rawID(m.ID)) + `,"result":[[["mining.notify","s1"]],"11110001",4],"error":null}` + "\n"))
				_, _ = c.Write([]byte(`{"id":null,"method":"mining.set_difficulty","params":[16]}` + "\n"))
			case "mining.authorize":
				_, _ = c.Write([]byte(`{"id":` + string(rawID(m.ID)) + `,"result":true,"error":null}` + "\n"))
				_, _ = c.Write([]byte(`{"id":null,"method":"mining.notify","params":["p_job_1","00","00","00",[],"20000000","1d00ffff","65a1b2c3",true]}` + "\n"))
				// 300ms after authorize (after initial fee pre-connect already happened at diff=16),
				// simulate F2Pool VarDiff ramping an S21e Hyd session up to 2,097,152.
				go func() {
					time.Sleep(300 * time.Millisecond)
					_, _ = c.Write([]byte(`{"id":null,"method":"mining.set_difficulty","params":[2097152]}` + "\n"))
					close(primaryRamped)
				}()
			case "mining.submit":
				_, _ = c.Write([]byte(`{"id":` + string(rawID(m.ID)) + `,"result":true,"error":null}` + "\n"))
			}
		}
	}()

	// Custom fee pool: records socket accept count and all mining.suggest_difficulty values received.
	feeLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = feeLn.Close() })
	var feeMu sync.Mutex
	feeConnsAccepted := 0
	var suggestedDiffs []int
	go func() {
		for {
			c, err := feeLn.Accept()
			if err != nil {
				return
			}
			feeMu.Lock()
			feeConnsAccepted++
			feeMu.Unlock()
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				curDiff := 8192
				jobSeq := 1
				for sc.Scan() {
					var m stratumMsg
					if json.Unmarshal(sc.Bytes(), &m) != nil {
						continue
					}
					switch strings.ToLower(m.Method) {
					case "mining.subscribe":
						_, _ = conn.Write([]byte(`{"id":` + string(rawID(m.ID)) + `,"result":[[["mining.notify","f1"]],"22220002",4],"error":null}` + "\n"))
					case "mining.suggest_difficulty":
						var arr []int
						if json.Unmarshal(m.Params, &arr) == nil && len(arr) > 0 {
							feeMu.Lock()
							suggestedDiffs = append(suggestedDiffs, arr[0])
							feeMu.Unlock()
							curDiff = arr[0]
							jobSeq++
							_, _ = conn.Write([]byte(fmt.Sprintf(`{"id":null,"method":"mining.set_difficulty","params":[%d]}`+"\n", curDiff)))
							_, _ = conn.Write([]byte(fmt.Sprintf(`{"id":null,"method":"mining.notify","params":["f_job_%d","00","00","00",[],"20000000","1d00ffff","65a1b2c3",true]}`+"\n", jobSeq)))
						}
					case "mining.authorize":
						_, _ = conn.Write([]byte(`{"id":` + string(rawID(m.ID)) + `,"result":true,"error":null}` + "\n"))
						_, _ = conn.Write([]byte(fmt.Sprintf(`{"id":null,"method":"mining.set_difficulty","params":[%d]}`+"\n", curDiff)))
						_, _ = conn.Write([]byte(fmt.Sprintf(`{"id":null,"method":"mining.notify","params":["f_job_%d","00","00","00",[],"20000000","1d00ffff","65a1b2c3",true]}`+"\n", jobSeq)))
					case "mining.submit":
						_, _ = conn.Write([]byte(`{"id":` + string(rawID(m.ID)) + `,"result":true,"error":null}` + "\n"))
					}
				}
			}(c)
		}
	}()

	origDevOverride := config.BuiltinDevFeePoolOverride
	origDevPct := config.BuiltinDevFeePercent
	config.BuiltinDevFeePercent = 0
	t.Cleanup(func() {
		config.BuiltinDevFeePoolOverride = origDevOverride
		config.BuiltinDevFeePercent = origDevPct
	})

	listenPort := getFreePort(t)
	cfg, cert := newTestServerConfig(t, []config.ForwardRule{{
		ID:               "rule-vardiff-upgrade",
		Name:             "分账长连接动态提难度",
		Enabled:          true,
		ListenPort:       listenPort,
		Mode:             "tcp",
		Currency:         "BTC",
		Protocol:         "stratum",
		PrimaryUpstream:  "stratum+tcp://" + primaryLn.Addr().String(),
		FeeConnectMode:   "efficient",
		FeeEfficientType: "lossless",
		FeeWallets: []config.FeeWallet{{
			ID:       "fw-vd",
			Percent:  25.0, // 6s * 25% = 1.5s >= 1s; primaryDur = 4.5s > preWarmLead(3s)+1s
			Wallet:   "feeSub",
			Worker:   "{client_wallet}",
			PoolAddr: "stratum+tcp://" + feeLn.Addr().String(),
		}},
		IdleTimeoutSec: 30,
	}})

	mgr := NewManager(cfg, NewLogBuffer(100), cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	minerConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", listenPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer minerConn.Close()
	_ = minerConn.SetDeadline(time.Now().Add(12 * time.Second))

	_, _ = minerConn.Write([]byte(`{"id":1,"method":"mining.subscribe","params":["bmminer/2.0"]}` + "\n"))
	_, _ = minerConn.Write([]byte(`{"id":2,"method":"mining.authorize","params":["s21ehCust.rig01","x"]}` + "\n"))

	<-primaryRamped

	// Read until the fee window opens and verify the miner receives set_difficulty=131072 right before the short fee job!
	rd := bufio.NewReader(minerConn)
	lastDiff := 0
	feeJob := ""
	for feeJob == "" {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("waiting for upgraded fee window: %v", err)
		}
		var m stratumMsg
		if json.Unmarshal([]byte(line), &m) != nil {
			continue
		}
		if strings.EqualFold(m.Method, "mining.set_difficulty") {
			var arr []int
			if json.Unmarshal(m.Params, &arr) == nil && len(arr) > 0 {
				lastDiff = arr[0]
			}
		} else if strings.EqualFold(m.Method, "mining.notify") {
			jid := extractNotifyJobID(m.Params)
			if isShortFeeJobID(jid) {
				feeJob = jid
			}
		}
	}

	if lastDiff != 131072 {
		t.Fatalf("expected fee window to switch miner at upgraded diff 131072, got %d", lastDiff)
	}
	feeMu.Lock()
	conns := feeConnsAccepted
	sugs := append([]int(nil), suggestedDiffs...)
	feeMu.Unlock()
	if conns != 1 {
		t.Fatalf("expected persistent fee connection to upgrade in-place without reconnecting (want 1 accept, got %d)", conns)
	}
	if len(sugs) != 1 || sugs[0] != 131072 {
		t.Fatalf("expected in-place mining.suggest_difficulty [131072], got %v", sugs)
	}
}
