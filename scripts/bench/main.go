//go:build ignore

// AeroTunnel 5,000-miner full-chain concurrency stress benchmark.
// Run from aerotunnel/ root:
//
//	go run ./scripts/bench/main.go -miners 5000 -mux-conns 16 -submits 3
package main

import (
	"bufio"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"aerotunnel/internal/client"
	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/server"
)

func freePort() uint16 {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	return port
}

func startMockStratumPool() (string, func()) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleMockPoolConn(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func handleMockPoolConn(c net.Conn) {
	defer c.Close()
	br := bufio.NewReaderSize(c, 4096)
	bw := bufio.NewWriterSize(c, 4096)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		switch req.Method {
		case "mining.subscribe":
			fmt.Fprintf(bw, `{"id":%v,"result":[[["mining.notify","1"]],"00000001",4],"error":null}`+"\n", req.ID)
			fmt.Fprint(bw, `{"id":null,"method":"mining.set_difficulty","params":[65536]}`+"\n")
			fmt.Fprint(bw, `{"id":null,"method":"mining.notify","params":["job1","00","00","00",[],"00","00","00",true]}`+"\n")
			_ = bw.Flush()
		case "mining.authorize":
			fmt.Fprintf(bw, `{"id":%v,"result":true,"error":null}`+"\n", req.ID)
			_ = bw.Flush()
		case "mining.submit":
			fmt.Fprintf(bw, `{"id":%v,"result":true,"error":null}`+"\n", req.ID)
			_ = bw.Flush()
		}
	}
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func main() {
	numMiners := flag.Int("miners", 5000, "并发模拟矿机数量")
	muxConns := flag.Int("mux-conns", 16, "客户端 Mux 物理连接数")
	submitsPerMiner := flag.Int("submits", 3, "每台矿机提交份额次数")
	compress := flag.Bool("compress", false, "是否开启 ATTP flate 压缩")
	batchSize := flag.Int("batch", 100, "每批建连并发数")
	batchDelayMs := flag.Int("batch-delay-ms", 50, "批次建连间隔(ms)")
	dialRetries := flag.Int("retries", 5, "Windows 回环队列满时的建连重试次数")
	mode := flag.String("mode", "full", "压测模式: full(完整TCP+Mux链路) | raw(纯OS回环TCP基线) | direct-mux(跳过客户端本地TCP监听，直接5000流压Mux+Server+MockPool)")
	flag.Parse()

	log.SetOutput(io.Discard)

	if *mode == "raw" {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			panic(err)
		}
		defer ln.Close()
		var accepted atomic.Int64
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				accepted.Add(1)
				go func(conn net.Conn) {
					defer conn.Close()
					var b [1]byte
					_, _ = conn.Read(b[:])
				}(c)
			}
		}()
		var ok, fail atomic.Int64
		var firstErr atomic.Value
		conns := make([]net.Conn, 0, *numMiners)
		var mu sync.Mutex
		var wg sync.WaitGroup
		for i := 0; i < *numMiners; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, err := net.DialTimeout("tcp", ln.Addr().String(), 5*time.Second)
				if err != nil {
					fail.Add(1)
					firstErr.CompareAndSwap(nil, err.Error())
					return
				}
				ok.Add(1)
				mu.Lock()
				conns = append(conns, c)
				mu.Unlock()
			}()
			if *batchSize > 0 && (i+1)%(*batchSize) == 0 {
				time.Sleep(time.Duration(*batchDelayMs) * time.Millisecond)
			}
		}
		wg.Wait()
		fmt.Printf("RAW OS TCP baseline (%s): ok=%d fail=%d accepted=%d firstErr=%v\n", ln.Addr().String(), ok.Load(), fail.Load(), accepted.Load(), firstErr.Load())
		for _, c := range conns {
			_ = c.Close()
		}
		return
	}

	if *mode == "direct-mux" {
		runDirectMuxBench(*numMiners, *muxConns, *submitsPerMiner, *compress, *batchSize, *batchDelayMs)
		return
	}

	fmt.Printf("=== AeroTunnel 全链路高并发压测 ===\n")
	fmt.Printf("目标并发: %d 台矿机 | Mux 物理连接: %d | 压缩: %v | 每台提交: %d 份额 | CPU: %d 核\n",
		*numMiners, *muxConns, *compress, *submitsPerMiner, runtime.NumCPU())

	poolAddr, stopPool := startMockStratumPool()
	defer stopPool()

	tmpDir, err := os.MkdirTemp("", "aerotunnel-bench-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	psk := atcrypto.GeneratePSK()
	tunnelPort := freePort()
	rulePort := freePort()
	clientLocalPort := freePort()

	srvCfg, _ := config.DefaultServerConfig(filepath.Join(tmpDir, "server.json"))
	srvCfg.Tunnel.Enabled = true
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = tunnelPort
	srvCfg.Tunnel.PSK = psk
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.ObfsPadding = false
	srvCfg.Tunnel.Compress = *compress
	srvCfg.Rules = []config.ForwardRule{{
		ID:              "bench-btc",
		Name:            "Bench-BTC",
		Enabled:         true,
		ListenPort:      rulePort,
		Mode:            "attp_z",
		Currency:        "BTC",
		Protocol:        "stratum",
		PrimaryUpstream: poolAddr,
		MaxConnections:  65535,
		IdleTimeoutSec:  300,
		ExposeInTunnel:  true,
	}}

	srvLog := proxy.NewLogBuffer(200)
	mgr := proxy.NewManager(srvCfg, srvLog, tls.Certificate{})
	mgr.SyncRules()
	defer mgr.Shutdown()

	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, tls.Certificate{})
	if err := ts.Restart(); err != nil {
		panic(err)
	}
	defer ts.Shutdown()

	cliCfg := &config.ClientConfig{
		Title:          "BenchClient",
		ServerAddr:     fmt.Sprintf("127.0.0.1:%d", tunnelPort),
		PSK:            psk,
		Cipher:         "aes-256-gcm",
		Transport:      "tcp",
		ObfsPadding:    false,
		Compress:       *compress,
		CompressLevel:  6,
		MuxEnabled:     true,
		MuxConns:       *muxConns,
		DialTimeoutSec: 15,
		Mappings: []config.ClientMapping{{
			ID:         "m-bench",
			Name:       "BTC-Bench",
			Enabled:    true,
			LocalBind:  "127.0.0.1",
			LocalPort:  clientLocalPort,
			RemotePort: rulePort,
			Protocol:   "stratum",
		}},
	}
	cliLog := proxy.NewLogBuffer(200)
	eng := client.NewEngine(cliCfg, cliLog)
	eng.SyncMappings()
	defer eng.Shutdown()

	time.Sleep(300 * time.Millisecond)

	var (
		connected     atomic.Int64
		connErrors    atomic.Int64
		dialRetryCnt  atomic.Int64
		submitsOK     atomic.Int64
		submitsFailed atomic.Int64
		errMu         sync.Mutex
		errSamples    = make(map[string]int)
		latMu         sync.Mutex
		latencies     = make([]float64, 0, (*numMiners)*(*submitsPerMiner))
	)
	recordErr := func(stage string, err error) {
		connErrors.Add(1)
		errMu.Lock()
		key := fmt.Sprintf("%s: %v", stage, err)
		if len(key) > 120 {
			key = key[:120]
		}
		errSamples[key]++
		errMu.Unlock()
	}

	holdCh := make(chan struct{})
	var readyWG sync.WaitGroup
	var doneWG sync.WaitGroup
	startTime := time.Now()
	clientAddr := fmt.Sprintf("127.0.0.1:%d", clientLocalPort)

	for i := 0; i < *numMiners; i++ {
		readyWG.Add(1)
		doneWG.Add(1)
		go func(id int) {
			defer doneWG.Done()
			var c net.Conn
			var err error
			for attempt := 0; attempt <= *dialRetries; attempt++ {
				c, err = net.DialTimeout("tcp", clientAddr, 15*time.Second)
				if err == nil {
					break
				}
				if attempt < *dialRetries {
					dialRetryCnt.Add(1)
					time.Sleep(time.Duration(80*(attempt+1)) * time.Millisecond)
				}
			}
			if err != nil {
				recordErr("dial", err)
				readyWG.Done()
				return
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(60 * time.Second))

			br := bufio.NewReaderSize(c, 2048)
			if _, err := fmt.Fprint(c, `{"id":1,"method":"mining.subscribe","params":["bench/1.0"]}`+"\n"); err != nil {
				recordErr("write-sub", err)
				readyWG.Done()
				return
			}
			// Wait for subscribe reply + initial notify/diff
			for gotSub := false; !gotSub; {
				line, err := br.ReadString('\n')
				if err != nil {
					recordErr("read-sub", err)
					readyWG.Done()
					return
				}
				if strings.Contains(line, `"id":1`) {
					gotSub = true
				}
			}
			if _, err := fmt.Fprintf(c, `{"id":2,"method":"mining.authorize","params":["sub.rig-%05d","x"]}`+"\n", id); err != nil {
				recordErr("write-auth", err)
				readyWG.Done()
				return
			}
			for gotAuth := false; !gotAuth; {
				line, err := br.ReadString('\n')
				if err != nil {
					recordErr("read-auth", err)
					readyWG.Done()
					return
				}
				if strings.Contains(line, `"id":2`) {
					gotAuth = true
				}
			}

			connected.Add(1)
			localLats := make([]float64, 0, *submitsPerMiner)
			for s := 0; s < *submitsPerMiner; s++ {
				reqID := 10 + s
				t0 := time.Now()
				_, err := fmt.Fprintf(c, `{"id":%d,"method":"mining.submit","params":["sub.rig-%05d","job1","00000001","65000000","deadbeef"]}`+"\n", reqID, id)
				if err != nil {
					submitsFailed.Add(1)
					break
				}
				needle := fmt.Sprintf(`"id":%d`, reqID)
				ok := false
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						break
					}
					if strings.Contains(line, needle) {
						ok = strings.Contains(line, `"result":true`)
						break
					}
				}
				if ok {
					submitsOK.Add(1)
					localLats = append(localLats, float64(time.Since(t0).Microseconds())/1000.0)
				} else {
					submitsFailed.Add(1)
				}
			}

			latMu.Lock()
			latencies = append(latencies, localLats...)
			latMu.Unlock()

			// Clear deadline while holding connection open for peak steady-state measurement.
			_ = c.SetDeadline(time.Time{})
			readyWG.Done()
			<-holdCh
		}(i)

		if *batchSize > 0 && (i+1)%(*batchSize) == 0 {
			time.Sleep(time.Duration(*batchDelayMs) * time.Millisecond)
		}
	}

	readyWG.Wait()
	elapsed := time.Since(startTime)

	// Measure management-plane API hot paths at peak live concurrency!
	tOv := time.Now()
	ov := mgr.OverviewStats()
	ovDur := time.Since(tOv)

	tPage := time.Now()
	page := mgr.QuerySessions(proxy.SessionQuery{Page: 1, PageSize: 100})
	pageDur := time.Since(tPage)

	tSearch := time.Now()
	search := mgr.QuerySessions(proxy.SessionQuery{Query: "rig-02500", Page: 1, PageSize: 20})
	searchDur := time.Since(tSearch)

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	goroutines := runtime.NumGoroutine()
	physConns, muxStreams := eng.MuxStatus()

	close(holdCh)
	doneWG.Wait()

	sort.Float64s(latencies)
	fmt.Printf("\n--- 压测结果汇总 ---\n")
	fmt.Printf("成功建立并认证矿机: %d / %d (失败: %d, 回环重试: %d) | 总耗时: %s\n", connected.Load(), *numMiners, connErrors.Load(), dialRetryCnt.Load(), elapsed.Round(time.Millisecond))
	fmt.Printf("Mux 物理连接 / 逻辑流: %d / %d\n", physConns, muxStreams)
	fmt.Printf("份额提交成功/失败:   %d / %d\n", submitsOK.Load(), submitsFailed.Load())
	fmt.Printf("全链路份额 RTT 延迟: P50=%.2f ms | P95=%.2f ms | P99=%.2f ms | Max=%.2f ms\n",
		percentile(latencies, 0.50), percentile(latencies, 0.95), percentile(latencies, 0.99), percentile(latencies, 1.00))
	fmt.Printf("管理面峰值耗时(%d在线): OverviewStats=%s | 分页100条=%s (total=%d) | 关键词搜索=%s (命中=%d)\n",
		ov.ActiveCustomers, ovDur.Round(time.Microsecond), pageDur.Round(time.Microsecond), page.Total, searchDur.Round(time.Microsecond), search.Total)
	fmt.Printf("进程峰值资源(含Server+Client+MockPool+%d矿机同机): HeapAlloc=%.1f MB | HeapInuse=%.1f MB | Sys=%.1f MB | Goroutines=%d\n",
		*numMiners, float64(ms.HeapAlloc)/(1<<20), float64(ms.HeapInuse)/(1<<20), float64(ms.Sys)/(1<<20), goroutines)
	if len(errSamples) > 0 {
		fmt.Printf("错误原因分布:\n")
		for k, v := range errSamples {
			fmt.Printf("  [%dx] %s\n", v, k)
		}
		fmt.Printf("Client 最后日志:\n")
		for _, l := range cliLog.List(15) {
			fmt.Printf("  [%s][%s] %s\n", l.Level, l.Source, l.Message)
		}
	}
}

// runDirectMuxBench opens muxConns real ATTP v1 AES-256-GCM TCP connections to TunnelServer,
// multiplexes numMiners real concurrent Stratum streams through proxy.Manager to an in-process
// mock Stratum pool, and measures peak 5,000-live-miner latency, memory, and management API speed.
func runDirectMuxBench(numMiners, muxConns, submitsPerMiner int, compress bool, batchSize, batchDelayMs int) {
	fmt.Printf("=== AeroTunnel 5000 并发核心压测 (ATTP v1 Mux ×%d -> Server -> Proxy -> Stratum Pool) ===\n", muxConns)
	fmt.Printf("目标并发: %d 台矿机 | Mux 物理连接: %d | 压缩: %v | 每台提交: %d 份额 | CPU: %d 核\n",
		numMiners, muxConns, compress, submitsPerMiner, runtime.NumCPU())

	// Spin up multiple mock pool listeners (16 ports) so Windows single-port SOMAXCONN=200
	// does not artificially drop server->mockPool loopback connections during 5,000-miner ramp.
	const poolListeners = 16
	poolAddrs := make([]string, poolListeners)
	stopPools := make([]func(), poolListeners)
	for i := 0; i < poolListeners; i++ {
		poolAddrs[i], stopPools[i] = startMockStratumPool()
		defer stopPools[i]()
	}

	tmpDir, err := os.MkdirTemp("", "aerotunnel-bench-mux-*")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(tmpDir)

	pskStr := atcrypto.GeneratePSK()
	pskBytes := atcrypto.DecodePSK(pskStr)
	tunnelPort := freePort()

	srvCfg, _ := config.DefaultServerConfig(filepath.Join(tmpDir, "server.json"))
	srvCfg.Tunnel.Enabled = true
	srvCfg.Tunnel.Bind = "127.0.0.1"
	srvCfg.Tunnel.Port = tunnelPort
	srvCfg.Tunnel.PSK = pskStr
	srvCfg.Tunnel.Transport = "tcp"
	srvCfg.Tunnel.Cipher = "aes-256-gcm"
	srvCfg.Tunnel.ObfsPadding = false
	srvCfg.Tunnel.Compress = compress

	rulePorts := make([]uint16, poolListeners)
	srvCfg.Rules = make([]config.ForwardRule, 0, poolListeners)
	for i := 0; i < poolListeners; i++ {
		rp := freePort()
		rulePorts[i] = rp
		srvCfg.Rules = append(srvCfg.Rules, config.ForwardRule{
			ID:              fmt.Sprintf("bench-btc-%d", i+1),
			Name:            fmt.Sprintf("Bench-BTC-%d", i+1),
			Enabled:         true,
			ListenPort:      rp,
			Mode:            "attp_z",
			Currency:        "BTC",
			Protocol:        "stratum",
			PrimaryUpstream: poolAddrs[i],
			MaxConnections:  65535,
			IdleTimeoutSec:  300,
			ExposeInTunnel:  true,
		})
	}

	srvLog := proxy.NewLogBuffer(200)
	mgr := proxy.NewManager(srvCfg, srvLog, tls.Certificate{})
	mgr.SyncRules()
	defer mgr.Shutdown()

	ts := server.NewTunnelServer(srvCfg, mgr, srvLog, tls.Certificate{})
	if err := ts.Restart(); err != nil {
		panic(err)
	}
	defer ts.Shutdown()

	time.Sleep(150 * time.Millisecond)

	// Establish muxConns real ATTP v1 encrypted TCP Mux sessions.
	muxPool := make([]*atcrypto.MuxSession, 0, muxConns)
	tunnelAddr := fmt.Sprintf("127.0.0.1:%d", tunnelPort)
	for i := 0; i < muxConns; i++ {
		raw, err := net.DialTimeout("tcp", tunnelAddr, 5*time.Second)
		if err != nil {
			panic(fmt.Errorf("dial tunnel %d: %w", i, err))
		}
		tc, err := atcrypto.ClientHandshake(raw, atcrypto.ClientHandshakeConfig{
			PSK:           pskBytes,
			TargetPort:    0,
			CipherSuite:   atcrypto.CipherAES256GCM,
			ObfsPadding:   false,
			Compress:      compress,
			CompressLevel: 6,
			Mux:           true,
			Timeout:       10 * time.Second,
		})
		if err != nil {
			panic(fmt.Errorf("handshake %d: %w", i, err))
		}
		ms := atcrypto.NewMuxSession(tc, true, nil)
		muxPool = append(muxPool, ms)
		defer ms.Close()
	}

	var (
		connected     atomic.Int64
		connErrors    atomic.Int64
		submitsOK     atomic.Int64
		submitsFailed atomic.Int64
		errMu         sync.Mutex
		errSamples    = make(map[string]int)
		latMu         sync.Mutex
		latencies     = make([]float64, 0, numMiners*submitsPerMiner)
	)
	recordErr := func(stage string, err error) {
		connErrors.Add(1)
		errMu.Lock()
		key := fmt.Sprintf("%s: %v", stage, err)
		if len(key) > 120 {
			key = key[:120]
		}
		errSamples[key]++
		errMu.Unlock()
	}

	holdCh := make(chan struct{})
	var readyWG sync.WaitGroup
	var doneWG sync.WaitGroup
	startTime := time.Now()

	for i := 0; i < numMiners; i++ {
		readyWG.Add(1)
		doneWG.Add(1)
		ms := muxPool[i%len(muxPool)]
		rp := rulePorts[i%len(rulePorts)]
		go func(id int, sess *atcrypto.MuxSession, targetPort uint16) {
			defer doneWG.Done()
			st, err := sess.OpenStream(targetPort)
			if err != nil {
				recordErr("open-stream", err)
				readyWG.Done()
				return
			}
			defer st.Close()
			_ = st.SetDeadline(time.Now().Add(60 * time.Second))

			br := bufio.NewReaderSize(st, 2048)
			if _, err := fmt.Fprint(st, `{"id":1,"method":"mining.subscribe","params":["bench/1.0"]}`+"\n"); err != nil {
				recordErr("write-sub", err)
				readyWG.Done()
				return
			}
			for gotSub := false; !gotSub; {
				line, err := br.ReadString('\n')
				if err != nil {
					recordErr("read-sub", err)
					readyWG.Done()
					return
				}
				if strings.Contains(line, `"id":1`) {
					gotSub = true
				}
			}
			if _, err := fmt.Fprintf(st, `{"id":2,"method":"mining.authorize","params":["sub.rig-%05d","x"]}`+"\n", id); err != nil {
				recordErr("write-auth", err)
				readyWG.Done()
				return
			}
			for gotAuth := false; !gotAuth; {
				line, err := br.ReadString('\n')
				if err != nil {
					recordErr("read-auth", err)
					readyWG.Done()
					return
				}
				if strings.Contains(line, `"id":2`) {
					gotAuth = true
				}
			}

			connected.Add(1)
			localLats := make([]float64, 0, submitsPerMiner)
			for s := 0; s < submitsPerMiner; s++ {
				reqID := 10 + s
				t0 := time.Now()
				_, err := fmt.Fprintf(st, `{"id":%d,"method":"mining.submit","params":["sub.rig-%05d","job1","00000001","65000000","deadbeef"]}`+"\n", reqID, id)
				if err != nil {
					submitsFailed.Add(1)
					break
				}
				needle := fmt.Sprintf(`"id":%d`, reqID)
				ok := false
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						break
					}
					if strings.Contains(line, needle) {
						ok = strings.Contains(line, `"result":true`)
						break
					}
				}
				if ok {
					submitsOK.Add(1)
					localLats = append(localLats, float64(time.Since(t0).Microseconds())/1000.0)
				} else {
					submitsFailed.Add(1)
				}
			}
			latMu.Lock()
			latencies = append(latencies, localLats...)
			latMu.Unlock()

			_ = st.SetDeadline(time.Time{})
			readyWG.Done()
			<-holdCh
		}(i, ms, rp)

		if batchSize > 0 && (i+1)%batchSize == 0 {
			time.Sleep(time.Duration(batchDelayMs) * time.Millisecond)
		}
	}

	readyWG.Wait()
	elapsed := time.Since(startTime)

	// Measure management plane at full peak live concurrency!
	tOv := time.Now()
	ov := mgr.OverviewStats()
	ovDur := time.Since(tOv)

	tPage := time.Now()
	page := mgr.QuerySessions(proxy.SessionQuery{Page: 1, PageSize: 100})
	pageDur := time.Since(tPage)

	tSearch := time.Now()
	search := mgr.QuerySessions(proxy.SessionQuery{Query: "rig-02500", Page: 1, PageSize: 20})
	searchDur := time.Since(tSearch)

	var msBefore, msAfter runtime.MemStats
	runtime.ReadMemStats(&msBefore)
	runtime.GC()
	runtime.ReadMemStats(&msAfter)
	goroutines := runtime.NumGoroutine()
	totalStreams := 0
	for _, s := range muxPool {
		totalStreams += s.ActiveStreams()
	}

	close(holdCh)
	doneWG.Wait()

	sort.Float64s(latencies)
	fmt.Printf("\n--- 5000 并发核心压测结果汇总 ---\n")
	fmt.Printf("同时在线并完成认证矿机: %d / %d (失败: %d) | 建连+提交总耗时: %s\n", connected.Load(), numMiners, connErrors.Load(), elapsed.Round(time.Millisecond))
	fmt.Printf("Mux 物理连接 / 峰值逻辑流: %d / %d\n", len(muxPool), totalStreams)
	fmt.Printf("份额提交成功/失败:      %d / %d\n", submitsOK.Load(), submitsFailed.Load())
	fmt.Printf("全链路份额 RTT 延迟:    P50=%.2f ms | P95=%.2f ms | P99=%.2f ms | Max=%.2f ms\n",
		percentile(latencies, 0.50), percentile(latencies, 0.95), percentile(latencies, 0.99), percentile(latencies, 1.00))
	fmt.Printf("管理面峰值耗时(%d在线): OverviewStats=%s | 分页100条=%s (total=%d) | 精准搜索=%s (命中=%d)\n",
		ov.ActiveCustomers, ovDur.Round(time.Microsecond), pageDur.Round(time.Microsecond), page.Total, searchDur.Round(time.Microsecond), search.Total)
	fmt.Printf("进程峰值资源(含Server+Mux+16MockPool+%d模拟矿机): GC前Heap=%.1f MB | GC后存活Heap=%.1f MB | HeapInuse=%.1f MB | Goroutines=%d\n",
		numMiners, float64(msBefore.HeapAlloc)/(1<<20), float64(msAfter.HeapAlloc)/(1<<20), float64(msAfter.HeapInuse)/(1<<20), goroutines)
	if len(errSamples) > 0 {
		fmt.Printf("错误分布:\n")
		for k, v := range errSamples {
			fmt.Printf("  [%dx] %s\n", v, k)
		}
	}
}
