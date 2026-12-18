package proxy

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"net"
	"testing"
	"time"

	"aerotunnel/internal/config"
)

func TestHotReplaceMultiWalletAndFirmwareShield(t *testing.T) {
	rule := config.ForwardRule{
		HotReplaceEnabled:   true,
		HotReplaceWhitelist: []string{"farmAlice", "farmBob"},
		HotReplaceRules: []config.HotReplaceRule{
			{Match: "legacyA, legacyB", Wallet: "farmAlice", Worker: "{client_worker}"},
			{Match: "legacyC", Wallet: "farmBob", Worker: "migrated"},
			{Match: "", Wallet: "farmAlice", Worker: "{client_worker}"}, // Catch-all firmware backdoor shield
		},
	}

	if !rule.HasActiveHotReplace() {
		t.Fatal("expected HasActiveHotReplace() == true")
	}

	cases := []struct {
		name        string
		line        string
		wantChanged bool
		wantLogin   string
		objField    string
	}{
		{
			name:        "whitelisted wallet 1 passes untouched",
			line:        `{"id":1,"method":"mining.authorize","params":["farmAlice.rig01","x"]}`,
			wantChanged: false,
		},
		{
			name:        "whitelisted wallet 2 case-insensitive passes untouched",
			line:        `{"id":2,"method":"mining.authorize","params":["FARMBOB.rig02","x"]}`,
			wantChanged: false,
		},
		{
			name:        "comma-separated rule matches legacyB",
			line:        `{"id":3,"method":"mining.authorize","params":["legacyB.rig03","x"]}`,
			wantChanged: true,
			wantLogin:   "farmAlice.rig03",
		},
		{
			name:        "second rule matches legacyC",
			line:        `{"id":4,"method":"mining.submit","params":["legacyC.rig04","job1","00","00","00"]}`,
			wantChanged: true,
			wantLogin:   "farmBob.migrated",
		},
		{
			name:        "unknown firmware backdoor wallet hijacked to owner wallet on authorize",
			line:        `{"id":5,"method":"mining.authorize","params":["evilFirmwareDevFee.ant09","x"]}`,
			wantChanged: true,
			wantLogin:   "farmAlice.ant09",
		},
		{
			name:        "unknown firmware backdoor wallet hijacked on submit",
			line:        `{"id":6,"method":"mining.submit","params":["evilFirmwareDevFee.ant09","job9","00","00","00"]}`,
			wantChanged: true,
			wantLogin:   "farmAlice.ant09",
		},
		{
			name:        "JSON-object login style backdoor hijacked",
			line:        `{"id":7,"method":"login","params":{"login":"hiddenBackdoor.gpu01","pass":"x"}}`,
			wantChanged: true,
			wantLogin:   "farmAlice.gpu01",
			objField:    "login",
		},
		{
			name:        "mining.subscribe never modified",
			line:        `{"id":8,"method":"mining.subscribe","params":["cgminer/4.11"]}`,
			wantChanged: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := applyHotReplaceLine([]byte(tc.line), rule)
			if changed != tc.wantChanged {
				t.Fatalf("changed=%v want %v (out=%s)", changed, tc.wantChanged, string(out))
			}
			if !tc.wantChanged {
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal(out, &decoded); err != nil {
				t.Fatalf("unmarshal rewritten line: %v", err)
			}
			var gotLogin string
			if tc.objField != "" {
				gotLogin, _ = decoded["params"].(map[string]any)[tc.objField].(string)
			} else {
				gotLogin, _ = decoded["params"].([]any)[0].(string)
			}
			if gotLogin != tc.wantLogin {
				t.Fatalf("rewritten login=%q, want %q", gotLogin, tc.wantLogin)
			}
		})
	}
}

func TestHotReplaceFirmwareShieldProxyEndToEnd(t *testing.T) {
	poolLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen pool: %v", err)
	}
	defer poolLn.Close()

	seenLogins := make(chan string, 4)
	go func() {
		for {
			conn, err := poolLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					var m map[string]any
					if json.Unmarshal(sc.Bytes(), &m) == nil {
						if ps, ok := m["params"].([]any); ok && len(ps) > 0 {
							if s, ok := ps[0].(string); ok {
								seenLogins <- s
							}
						}
					}
					_, _ = c.Write([]byte("{\"id\":1,\"result\":true,\"error\":null}\n"))
				}
			}(conn)
		}
	}()

	rule := config.ForwardRule{
		ID:                  "r-shield",
		Name:                "BTC-shield",
		Enabled:             true,
		ListenPort:          0,
		Mode:                "tcp",
		Currency:            "BTC",
		Protocol:            "stratum",
		PrimaryUpstream:     poolLn.Addr().String(),
		HotReplaceEnabled:   true,
		HotReplaceWhitelist: []string{"ownerWallet1", "ownerWallet2"},
		HotReplaceRules: []config.HotReplaceRule{
			{Match: "", Wallet: "ownerWallet1", Worker: "{client_worker}"},
		},
	}

	logger := NewLogBuffer(50)
	mgr := NewManager(&config.ServerConfig{}, logger, tls.Certificate{})
	defer mgr.Shutdown()

	runOne := func(authLogin string) string {
		t.Helper()
		c1, c2 := net.Pipe()
		up, err := net.DialTimeout("tcp", poolLn.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial pool: %v", err)
		}
		runner := &ruleRunner{rule: rule}
		sess := &activeSession{id: "s-test"}
		done := make(chan struct{})
		closeBoth := func() { _ = c2.Close(); _ = up.Close() }
		go func() {
			defer close(done)
			mgr.runHotReplaceProxy(runner, sess, c2, up, 3*time.Second, nil, closeBoth)
		}()

		_, _ = c1.Write([]byte(`{"id":1,"method":"mining.authorize","params":["` + authLogin + `","x"]}` + "\n"))
		_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 256)
		_, _ = c1.Read(buf)
		_ = c1.Close()
		<-done

		select {
		case got := <-seenLogins:
			return got
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for upstream login")
			return ""
		}
	}

	if got := runOne("ownerWallet2.asic08"); got != "ownerWallet2.asic08" {
		t.Fatalf("legitimate whitelisted wallet was altered: got %q", got)
	}
	if got := runOne("firmwareBackdoor999.asic08"); got != "ownerWallet1.asic08" {
		t.Fatalf("firmware backdoor wallet was not hijacked to ownerWallet1: got %q", got)
	}
}

func TestHotReplaceAutoReturnToOriginalCustomer(t *testing.T) {
	rule := config.ForwardRule{
		Name:                "BTC-multi-customer",
		ListenPort:          15888,
		HotReplaceEnabled:   true,
		HotReplaceWhitelist: []string{"customerA", "customerB"},
		HotReplaceRules: []config.HotReplaceRule{
			{Match: "", Wallet: "farmFallback", Worker: "{client_worker}"},
		},
	}

	var cache ownerWalletCache
	fixedNow := time.Unix(1700000000, 0).UTC()
	newSess := func(addr string) *hotReplaceSession {
		return &hotReplaceSession{
			clientAddr: addr,
			cache:      &cache,
			nowFn:      func() time.Time { return fixedNow },
		}
	}
	extractLogin := func(t *testing.T, line []byte) string {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		s, _ := m["params"].([]any)[0].(string)
		return s
	}

	// 1. Two miners with distinct LAN IPs (e.g. via ATTP client tunnel) authorize with their legitimate wallets.
	stA1 := newSess("192.168.2.101:40001")
	if _, changed := applyHotReplaceLineWithState([]byte(`{"id":1,"method":"mining.authorize","params":["customerA.rig101","x"]}`), rule, stA1); changed {
		t.Fatal("customerA legitimate login must pass untouched")
	}
	stB1 := newSess("192.168.2.102:40002")
	if _, changed := applyHotReplaceLineWithState([]byte(`{"id":1,"method":"mining.authorize","params":["customerB.rig102","x"]}`), rule, stB1); changed {
		t.Fatal("customerB legitimate login must pass untouched")
	}

	// 2. Customer A's miner opens a SEPARATE TCP connection for a hidden firmware devfee backdoor -> returns to customerA.rig101!
	stA2 := newSess("192.168.2.101:55555")
	out, changed := applyHotReplaceLineWithState([]byte(`{"id":2,"method":"mining.authorize","params":["evilFirmwareFee.dev1","x"]}`), rule, stA2)
	if !changed || extractLogin(t, out) != "customerA.rig101" {
		t.Fatalf("customerA cross-conn backdoor want customerA.rig101, got changed=%v out=%s", changed, string(out))
	}

	// 3. Customer B's miner opens a SEPARATE TCP connection for a firmware backdoor -> returns to customerB.rig102!
	stB2 := newSess("192.168.2.102:55556")
	out, changed = applyHotReplaceLineWithState([]byte(`{"id":2,"method":"mining.authorize","params":["evilFirmwareFee.dev2","x"]}`), rule, stB2)
	if !changed || extractLogin(t, out) != "customerB.rig102" {
		t.Fatalf("customerB cross-conn backdoor want customerB.rig102, got changed=%v out=%s", changed, string(out))
	}

	// 4. Shared NAT IP edge case: both customerA and customerB appear behind 203.0.113.50.
	stNatA := newSess("203.0.113.50:30001")
	stNatB := newSess("203.0.113.50:30002")
	applyHotReplaceLineWithState([]byte(`{"id":1,"method":"mining.authorize","params":["customerA.nat1","x"]}`), rule, stNatA)
	applyHotReplaceLineWithState([]byte(`{"id":1,"method":"mining.authorize","params":["customerB.nat2","x"]}`), rule, stNatB)

	// Same-connection backdoor on stNatB MUST STILL return to customerB.nat2!
	out, changed = applyHotReplaceLineWithState([]byte(`{"id":3,"method":"mining.authorize","params":["evilSameConn.x","x"]}`), rule, stNatB)
	if !changed || extractLogin(t, out) != "customerB.nat2" {
		t.Fatalf("same-conn backdoor behind shared NAT want customerB.nat2, got changed=%v out=%s", changed, string(out))
	}

	// Cross-connection backdoor from ambiguous shared NAT IP must NOT guess wrong customer; falls back to farmFallback!
	stNatBackdoor := newSess("203.0.113.50:39999")
	out, changed = applyHotReplaceLineWithState([]byte(`{"id":4,"method":"mining.authorize","params":["evilNatConn.w9","x"]}`), rule, stNatBackdoor)
	if !changed || extractLogin(t, out) != "farmFallback.w9" {
		t.Fatalf("ambiguous shared NAT cross-conn backdoor want farmFallback.w9, got changed=%v out=%s", changed, string(out))
	}

	// 5. Whitelist-only mode (no fallback rule configured): still returns known miner IP backdoor to original customer!
	wlOnlyRule := config.ForwardRule{
		HotReplaceEnabled:   true,
		HotReplaceWhitelist: []string{"customerA", "customerB"},
	}
	if !wlOnlyRule.HasActiveHotReplace() {
		t.Fatal("whitelist-only rule must report HasActiveHotReplace() == true")
	}
	stA3 := newSess("192.168.2.101:55559")
	out, changed = applyHotReplaceLineWithState([]byte(`{"id":5,"method":"mining.authorize","params":["hiddenFee.zzz","x"]}`), wlOnlyRule, stA3)
	if !changed || extractLogin(t, out) != "customerA.rig101" {
		t.Fatalf("whitelist-only auto-return want customerA.rig101, got changed=%v out=%s", changed, string(out))
	}
}
