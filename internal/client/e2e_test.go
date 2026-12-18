package client_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/client"
	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/server"
	"aerotunnel/internal/token"
)

func getFreePort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return uint16(port)
}

func TestEndToEndEncryptedStratumTunnel(t *testing.T) {
	for _, transport := range []string{"tcp", "tls"} {
		t.Run("transport_"+transport, func(t *testing.T) {
			runE2E(t, transport)
		})
	}
}

func runE2E(t *testing.T, transport string) {
	// 1. Start mock upstream Stratum pool server
	poolLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer poolLn.Close()
	go func() {
		for {
			c, err := poolLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					line := sc.Text()
					if strings.Contains(line, "mining.authorize") {
						_, _ = conn.Write([]byte(`{"id":1,"result":true,"error":null}` + "\n"))
					} else if strings.Contains(line, "mining.submit") {
						_, _ = conn.Write([]byte(`{"id":2,"result":true,"error":null}` + "\n"))
					}
				}
			}(c)
		}
	}()

	tmpDir := t.TempDir()
	srvCfgPath := filepath.Join(tmpDir, "server.json")
	cliCfgPath := filepath.Join(tmpDir, "client.json")

	tunnelPort := getFreePort(t)
	rulePort := getFreePort(t)
	localPort := getFreePort(t)

	srvCfg, _, err := config.LoadOrCreateServerConfig(srvCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg.Lock()
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = tunnelPort
	srvCfg.Tunnel.Transport = transport
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.ObfsPadding = true
	srvCfg.Rules = []config.ForwardRule{{
		ID:              "r-test",
		Name:            "BTC测试池",
		Enabled:         true,
		ListenPort:      rulePort,
		Mode:            "tunnel_only",
		Protocol:        "stratum",
		PrimaryUpstream: "stratum+tcp://" + poolLn.Addr().String(),
		ExposeInTunnel:  true,
		StallTimeoutSec: 30,
	}}
	psk := srvCfg.Tunnel.PSK
	srvCfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "s.crt"), filepath.Join(tmpDir, "s.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	srvLog := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(srvCfg, srvLog, cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	if err := ts.Restart(); err != nil {
		t.Fatalf("tunnel server start failed: %v", err)
	}

	// 2. Encode & Decode NodeToken to simulate one-click import
	encodedTok, err := token.Encode(token.NodeToken{
		Version:     1,
		Title:       "E2E Node",
		ServerAddr:  fmt.Sprintf("127.0.0.1:%d", tunnelPort),
		PSK:         psk,
		Cipher:      "aes-256-gcm",
		Transport:   transport,
		SNI:         "127.0.0.1",
		ObfsPadding: true,
		Ports: []token.PortHint{{
			Name:       "BTC测试池",
			RemotePort: rulePort,
			LocalPort:  localPort,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	parsedTok, err := token.Decode(encodedTok)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Start tunnel-client engine
	cliCfg, err := config.LoadOrCreateClientConfig(cliCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = parsedTok.ServerAddr
	cliCfg.PSK = parsedTok.PSK
	cliCfg.Cipher = parsedTok.Cipher
	cliCfg.Transport = parsedTok.Transport
	cliCfg.SNI = parsedTok.SNI
	cliCfg.ObfsPadding = parsedTok.ObfsPadding
	cliCfg.Mappings = []config.ClientMapping{{
		ID:         "m-test",
		Name:       "本地矿机入口",
		Enabled:    true,
		LocalBind:  "127.0.0.1",
		LocalPort:  localPort,
		RemotePort: rulePort,
	}}
	cliCfg.Unlock()

	cliLog := proxy.NewLogBuffer(100)
	eng := client.NewEngine(cliCfg, cliLog)
	defer eng.Shutdown()
	eng.SyncMappings()

	// 4. Test encrypted tunnel health probe (PING/PONG)
	rtt, _, err := eng.TestTunnel()
	if err != nil {
		t.Fatalf("TestTunnel failed: %v", err)
	}
	t.Logf("Transport %s encrypted tunnel RTT: %d ms", transport, rtt)

	// 5. Connect simulated miner to local client port -> encrypted tunnel -> server -> mock pool
	minerConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
	if err != nil {
		t.Fatalf("miner dial failed: %v", err)
	}
	defer minerConn.Close()
	_ = minerConn.SetDeadline(time.Now().Add(5 * time.Second))

	reader := bufio.NewReader(minerConn)
	_, _ = minerConn.Write([]byte(`{"id":0,"method":"mining.subscribe","params":["bmminer/2.0.0"]}` + "\n"))
	_, _ = minerConn.Write([]byte(`{"id":1,"method":"mining.authorize","params":["mywallet.rig99","x"]}` + "\n"))
	line1, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line1, `"result":true`) {
		t.Fatalf("authorize response unexpected: %q err=%v", line1, err)
	}

	_, _ = minerConn.Write([]byte(`{"id":2,"method":"mining.submit","params":["mywallet.rig99","job1","00000000","65a1b2c3","deadbeef"]}` + "\n"))
	line2, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line2, `"result":true`) {
		t.Fatalf("submit response unexpected: %q err=%v", line2, err)
	}

	// Verify server passively detected worker & accepted share
	time.Sleep(50 * time.Millisecond)
	sessions := mgr.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("expected 1 active session, got %d", len(sessions))
	}
	s := sessions[0]
	if s.SourceType != "tunnel" {
		t.Fatalf("expected source_type=tunnel, got %q", s.SourceType)
	}
	if s.Worker != "mywallet.rig99" {
		t.Fatalf("expected worker=mywallet.rig99, got %q", s.Worker)
	}
	if s.SharesSubmitted != 1 || s.SharesAccepted != 1 {
		t.Fatalf("expected 1 submitted / 1 accepted share, got %d/%d", s.SharesSubmitted, s.SharesAccepted)
	}

}

func startEchoStratumPool(t *testing.T) net.Listener {
	t.Helper()
	poolLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = poolLn.Close() })
	go func() {
		for {
			c, err := poolLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				for sc.Scan() {
					line := sc.Text()
					if strings.Contains(line, "mining.authorize") {
						_, _ = conn.Write([]byte(`{"id":1,"result":true,"error":null}` + "\n"))
					} else if strings.Contains(line, "mining.submit") {
						_, _ = conn.Write([]byte(`{"id":2,"result":true,"error":null}` + "\n"))
					}
				}
			}(c)
		}
	}()
	return poolLn
}

func TestMuxTenMinersConvergedPhysicalConns(t *testing.T) {
	poolLn := startEchoStratumPool(t)
	tmpDir := t.TempDir()

	tunnelPort := getFreePort(t)
	rulePort := getFreePort(t)
	localPort := getFreePort(t)

	srvCfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	srvCfg.Lock()
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = tunnelPort
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.ObfsPadding = true
	srvCfg.Tunnel.Compress = true
	srvCfg.Rules = []config.ForwardRule{{
		ID:              "r-mux",
		Name:            "Mux多路复用测试池",
		Enabled:         true,
		ListenPort:      rulePort,
		Mode:            "attp_z",
		Protocol:        "stratum",
		PrimaryUpstream: "stratum+tcp://" + poolLn.Addr().String(),
		ExposeInTunnel:  true,
		StallTimeoutSec: 30,
	}}
	psk := srvCfg.Tunnel.PSK
	srvCfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "s.crt"), filepath.Join(tmpDir, "s.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	srvLog := proxy.NewLogBuffer(200)
	mgr := proxy.NewManager(srvCfg, srvLog, cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	if err := ts.Restart(); err != nil {
		t.Fatalf("tunnel server start failed: %v", err)
	}

	cliCfg, err := config.LoadOrCreateClientConfig(filepath.Join(tmpDir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = fmt.Sprintf("127.0.0.1:%d", tunnelPort)
	cliCfg.PSK = psk
	cliCfg.Cipher = "aes-256-gcm"
	cliCfg.Transport = "tcp"
	cliCfg.ObfsPadding = true
	cliCfg.Compress = true
	cliCfg.MuxEnabled = true
	cliCfg.MuxConns = 2
	cliCfg.Mappings = []config.ClientMapping{{
		ID:         "m-mux",
		Name:       "Mux本地入口",
		Enabled:    true,
		LocalBind:  "127.0.0.1",
		LocalPort:  localPort,
		RemotePort: rulePort,
	}}
	cliCfg.Unlock()

	eng := client.NewEngine(cliCfg, proxy.NewLogBuffer(200))
	defer eng.Shutdown()
	eng.SyncMappings()

	const minerCount = 10
	startBarrier := make(chan struct{})
	releaseMiners := make(chan struct{})
	readyWG := sync.WaitGroup{}
	doneWG := sync.WaitGroup{}
	readyWG.Add(minerCount)
	doneWG.Add(minerCount)
	errCh := make(chan error, minerCount)

	for i := 0; i < minerCount; i++ {
		idx := i
		go func() {
			defer doneWG.Done()
			<-startBarrier

			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 5*time.Second)
			if err != nil {
				readyWG.Done()
				errCh <- fmt.Errorf("miner %d dial failed: %w", idx, err)
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

			rd := bufio.NewReader(conn)
			authMsg := fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":["muxWallet.rig%02d","x"]}`+"\n", idx)
			if _, err := conn.Write([]byte(authMsg)); err != nil {
				readyWG.Done()
				errCh <- fmt.Errorf("miner %d write auth: %w", idx, err)
				return
			}
			l1, err := rd.ReadString('\n')
			if err != nil || !strings.Contains(l1, `"result":true`) {
				readyWG.Done()
				errCh <- fmt.Errorf("miner %d auth resp unexpected: %q err=%v", idx, l1, err)
				return
			}

			subMsg := fmt.Sprintf(`{"id":2,"method":"mining.submit","params":["muxWallet.rig%02d","job_%02d","00000000","65a1b2c3","deadbeef"]}`+"\n", idx, idx)
			if _, err := conn.Write([]byte(subMsg)); err != nil {
				readyWG.Done()
				errCh <- fmt.Errorf("miner %d write submit: %w", idx, err)
				return
			}
			l2, err := rd.ReadString('\n')
			if err != nil || !strings.Contains(l2, `"result":true`) {
				readyWG.Done()
				errCh <- fmt.Errorf("miner %d submit resp unexpected: %q err=%v", idx, l2, err)
				return
			}

			readyWG.Done()
			<-releaseMiners
		}()
	}

	// Unleash all 10 miners simultaneously to stress mux pool convergence
	close(startBarrier)
	readyWG.Wait()

	close(errCh)
	for e := range errCh {
		close(releaseMiners)
		t.Fatal(e)
	}

	physConns, muxStreams := eng.MuxStatus()
	srvStatus := ts.Status()
	sessions := mgr.ListSessions()
	t.Logf("Mux 10 concurrent miners: client physConns=%d muxStreams=%d | server handshakesOK=%d activeSessions=%d",
		physConns, muxStreams, srvStatus.HandshakesOK, len(sessions))

	if physConns < 1 || physConns > 2 {
		close(releaseMiners)
		t.Fatalf("client physical mux connections did not converge to <= 2: got %d", physConns)
	}
	if muxStreams != minerCount {
		close(releaseMiners)
		t.Fatalf("expected %d active mux streams on client, got %d", minerCount, muxStreams)
	}
	if srvStatus.HandshakesOK < 1 || srvStatus.HandshakesOK > 2 {
		close(releaseMiners)
		t.Fatalf("server physical handshakes did not converge to <= 2: got %d", srvStatus.HandshakesOK)
	}
	if len(sessions) != minerCount {
		close(releaseMiners)
		t.Fatalf("expected %d active server sessions, got %d", minerCount, len(sessions))
	}

	close(releaseMiners)
	doneWG.Wait()
}

func TestMultiServerFailoverAndLoadBalance(t *testing.T) {
	poolLn := startEchoStratumPool(t)
	tmpDir := t.TempDir()

	// Dead address (immediately refuses TCP connect) + real tunnel server address
	deadPort := getFreePort(t)
	deadAddr := fmt.Sprintf("127.0.0.1:%d", deadPort)

	realTunnelPort := getFreePort(t)
	realAddr := fmt.Sprintf("127.0.0.1:%d", realTunnelPort)
	rulePort := getFreePort(t)
	localPort := getFreePort(t)

	srvCfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	srvCfg.Lock()
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = realTunnelPort
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.Compress = true
	srvCfg.Rules = []config.ForwardRule{{
		ID:              "r-failover",
		Name:            "多节点容灾测试",
		Enabled:         true,
		ListenPort:      rulePort,
		Mode:            "attp_z",
		Protocol:        "stratum",
		PrimaryUpstream: "stratum+tcp://" + poolLn.Addr().String(),
		ExposeInTunnel:  true,
	}}
	psk := srvCfg.Tunnel.PSK
	srvCfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "s.crt"), filepath.Join(tmpDir, "s.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	srvLog := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(srvCfg, srvLog, cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	if err := ts.Restart(); err != nil {
		t.Fatalf("tunnel server start failed: %v", err)
	}

	cliCfg, err := config.LoadOrCreateClientConfig(filepath.Join(tmpDir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = deadAddr
	cliCfg.Servers = []string{deadAddr, realAddr}
	cliCfg.PSK = psk
	cliCfg.Cipher = "aes-256-gcm"
	cliCfg.Transport = "tcp"
	cliCfg.Compress = true
	cliCfg.MuxEnabled = false // Test per-connection round-robin across [deadAddr, realAddr]
	cliCfg.DialTimeoutSec = 2
	cliCfg.Mappings = []config.ClientMapping{{
		ID:         "m-failover",
		Name:       "故障转移本地入口",
		Enabled:    true,
		LocalBind:  "127.0.0.1",
		LocalPort:  localPort,
		RemotePort: rulePort,
	}}
	cliCfg.Unlock()

	eng := client.NewEngine(cliCfg, proxy.NewLogBuffer(100))
	defer eng.Shutdown()
	eng.SyncMappings()

	// 1. TestTunnel must fail over from deadAddr -> realAddr
	rtt, usedSrv, err := eng.TestTunnel()
	if err != nil {
		t.Fatalf("TestTunnel failover failed: %v", err)
	}
	if usedSrv != realAddr {
		t.Fatalf("expected failover to realAddr %q, got %q", realAddr, usedSrv)
	}
	t.Logf("Failover TestTunnel succeeded via %s (RTT=%d ms)", usedSrv, rtt)

	// 2. Connect 4 sequential miners so round-robin hits both deadAddr (failover) and realAddr directly
	for i := 0; i < 4; i++ {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
		if err != nil {
			t.Fatalf("miner #%d dial failed: %v", i, err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		rd := bufio.NewReader(c)
		_, _ = c.Write([]byte(fmt.Sprintf(`{"id":1,"method":"mining.authorize","params":["failoverUser.rig%d","x"]}`+"\n", i)))
		l1, err := rd.ReadString('\n')
		if err != nil || !strings.Contains(l1, `"result":true`) {
			_ = c.Close()
			t.Fatalf("miner #%d authorize failed after failover: resp=%q err=%v", i, l1, err)
		}
		_, _ = c.Write([]byte(fmt.Sprintf(`{"id":2,"method":"mining.submit","params":["failoverUser.rig%d","job%d","00","00","00"]}`+"\n", i, i)))
		l2, err := rd.ReadString('\n')
		_ = c.Close()
		if err != nil || !strings.Contains(l2, `"result":true`) {
			t.Fatalf("miner #%d submit failed after failover: resp=%q err=%v", i, l2, err)
		}
	}
}

func TestClientLocalMappingMinersIPAndWorker(t *testing.T) {
	poolLn := startEchoStratumPool(t)
	tmpDir := t.TempDir()

	tunnelPort := getFreePort(t)
	rulePort := getFreePort(t)
	localPort := getFreePort(t)

	srvCfg, _, err := config.LoadOrCreateServerConfig(filepath.Join(tmpDir, "server.json"))
	if err != nil {
		t.Fatal(err)
	}
	srvCfg.Lock()
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = tunnelPort
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Rules = []config.ForwardRule{{
		ID:              "r-lan",
		Name:            "LAN矿机观测测试",
		Enabled:         true,
		ListenPort:      rulePort,
		Mode:            "attp_z",
		Protocol:        "stratum",
		PrimaryUpstream: "stratum+tcp://" + poolLn.Addr().String(),
		ExposeInTunnel:  true,
	}}
	psk := srvCfg.Tunnel.PSK
	srvCfg.Unlock()

	cert, err := atcrypto.EnsureSelfSignedCert(filepath.Join(tmpDir, "s.crt"), filepath.Join(tmpDir, "s.key"), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	srvLog := proxy.NewLogBuffer(100)
	mgr := proxy.NewManager(srvCfg, srvLog, cert)
	defer mgr.Shutdown()
	mgr.SyncRules()

	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, cert)
	defer ts.Shutdown()
	if err := ts.Restart(); err != nil {
		t.Fatal(err)
	}

	cliCfg, err := config.LoadOrCreateClientConfig(filepath.Join(tmpDir, "client.json"))
	if err != nil {
		t.Fatal(err)
	}
	cliCfg.Lock()
	cliCfg.ServerAddr = fmt.Sprintf("127.0.0.1:%d", tunnelPort)
	cliCfg.PSK = psk
	cliCfg.Cipher = "aes-256-gcm"
	cliCfg.Transport = "tcp"
	cliCfg.MuxEnabled = true
	cliCfg.MuxConns = 2
	cliCfg.Mappings = []config.ClientMapping{{
		ID:         "m-lan",
		Name:       "本地矿机入口",
		Enabled:    true,
		LocalBind:  "127.0.0.1",
		LocalPort:  localPort,
		RemotePort: rulePort,
	}}
	cliCfg.Unlock()

	cliLog := proxy.NewLogBuffer(100)
	eng := client.NewEngine(cliCfg, cliLog)
	defer eng.Shutdown()
	eng.SyncMappings()

	wc := client.NewWebConsole(cliCfg, eng, cliLog, "1.0.11")
	httpSrv := wc.BuildHTTPServer()

	// Miner 1: fragmented TCP write to verify split-chunk Stratum worker extraction
	c1, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	_ = c1.SetDeadline(time.Now().Add(5 * time.Second))
	part1 := `{"id":1,"method":"mining.authorize","par`
	part2 := `ams":["lanFarm.rig10","x"]}` + "\n"
	_, _ = c1.Write([]byte(part1))
	time.Sleep(20 * time.Millisecond)
	_, _ = c1.Write([]byte(part2))
	if resp, err := bufio.NewReader(c1).ReadString('\n'); err != nil || !strings.Contains(resp, `"result":true`) {
		t.Fatalf("c1 auth failed: resp=%q err=%v", resp, err)
	}

	// Miner 2: object-style authorize params
	c2, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_ = c2.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = c2.Write([]byte(`{"id":1,"method":"mining.authorize","params":{"login":"lanFarm.rig02","pass":"x"}}` + "\n"))
	if resp, err := bufio.NewReader(c2).ReadString('\n'); err != nil || !strings.Contains(resp, `"result":true`) {
		t.Fatalf("c2 login failed: resp=%q err=%v", resp, err)
	}
	// Submit one share on c2 so passive observer computes real-time hashrate and share RTT latency
	_, _ = c2.Write([]byte(`{"id":2,"method":"mining.submit","params":["lanFarm.rig02","job1","00","00","00"]}` + "\n"))
	if resp, err := bufio.NewReader(c2).ReadString('\n'); err != nil || !strings.Contains(resp, `"result":true`) {
		t.Fatalf("c2 submit failed: resp=%q err=%v", resp, err)
	}

	var rig02 client.ClientSessionInfo
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range eng.ListSessions() {
			if s.Worker == "lanFarm.rig02" && s.HashrateHS > 0 && s.AvgLatencyMs > 0 {
				rig02 = s
				break
			}
		}
		if rig02.HashrateHS > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if rig02.AccessMode != "tcp_mux" || rig02.HashrateHS <= 0 || rig02.AvgLatencyMs <= 0 {
		t.Fatalf("expected rig02 access_mode=tcp_mux with positive hashrate/latency, got %+v", rig02)
	}
	if ms := eng.AllMappingStats()["m-lan"]; ms.AccessMode != "tcp_mux" || ms.HashrateHS <= 0 || ms.AvgLatencyMs <= 0 {
		t.Fatalf("expected mapping stats to aggregate access_mode/hashrate/latency, got %+v", ms)
	}

	sessions := eng.ListSessions()
	if len(sessions) != 2 {
		t.Fatalf("expected 2 client sessions, got %d: %+v", len(sessions), sessions)
	}
	workers := map[string]bool{}
	for _, s := range sessions {
		if s.MappingID != "m-lan" || s.LocalPort != localPort || s.MinerIP != "127.0.0.1" {
			t.Fatalf("unexpected session metadata: %+v", s)
		}
		if !strings.HasPrefix(s.MinerAddr, "127.0.0.1:") || s.ConnectedAtTS <= 0 || s.BytesUp <= 0 || s.BytesDown <= 0 {
			t.Fatalf("unexpected session stats: %+v", s)
		}
		workers[s.Worker] = true
	}
	if !workers["lanFarm.rig10"] || !workers["lanFarm.rig02"] {
		t.Fatalf("expected both workers passively identified, got %+v", sessions)
	}

	// Verify /api/status embeds sessions array
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec := httptest.NewRecorder()
	httpSrv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/status returned %d", rec.Code)
	}
	var body struct {
		OK       bool                       `json:"ok"`
		Sessions []client.ClientSessionInfo `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !body.OK || len(body.Sessions) != 2 {
		t.Fatalf("unexpected /api/status sessions payload: err=%v body=%s", err, rec.Body.String())
	}

	// Closing c1 must immediately unregister its session
	_ = c1.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(eng.ListSessions()) == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := eng.ListSessions(); len(got) != 1 || got[0].Worker != "lanFarm.rig02" {
		t.Fatalf("expected 1 remaining session (lanFarm.rig02), got %+v", got)
	}
}
