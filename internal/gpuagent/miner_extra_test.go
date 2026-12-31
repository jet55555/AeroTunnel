package gpuagent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/gpucontrol"
)

func TestXMRigSummaryEndpointNormalization(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:18088":                "http://127.0.0.1:18088/2/summary",
		"http://127.0.0.1:18088/":               "http://127.0.0.1:18088/2/summary",
		"http://127.0.0.1:18088/2":              "http://127.0.0.1:18088/2/summary",
		"http://127.0.0.1:18088/2/summary":      "http://127.0.0.1:18088/2/summary",
		"http://127.0.0.1:18088/2/summary/":     "http://127.0.0.1:18088/2/summary",
		"http://127.0.0.1:18088/custom/summary": "http://127.0.0.1:18088/custom/summary/2/summary",
	}
	for in, want := range cases {
		if got := xmrigSummaryEndpoint(in); got != want {
			t.Errorf("xmrigSummaryEndpoint(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDeriveMinerAPIURLFromArgs(t *testing.T) {
	cases := []struct {
		name string
		cfg  MinerConfig
		want string
	}{
		{"explicit wins", MinerConfig{Kind: gpucontrol.MinerKindSRB, APIURL: "http://127.0.0.1:29999", Args: []string{"--api-port", "21550"}}, "http://127.0.0.1:29999"},
		{"srb api-port space", MinerConfig{Kind: gpucontrol.MinerKindSRB, Args: []string{"--api-enable", "--api-port", "21555"}}, "http://127.0.0.1:21555"},
		{"srb api-port eq", MinerConfig{Kind: gpucontrol.MinerKindSRB, Args: []string{"--api-port=21556"}}, "http://127.0.0.1:21556"},
		{"srb api-enable default", MinerConfig{Kind: gpucontrol.MinerKindSRB, Args: []string{"--api-enable"}}, "http://127.0.0.1:21550"},
		{"xmrig http-port", MinerConfig{Kind: gpucontrol.MinerKindXMRig, Args: []string{"--http-host", "0.0.0.0", "--http-port", "18081"}}, "http://127.0.0.1:18081"},
		{"lolminer apiport", MinerConfig{Kind: gpucontrol.MinerKindLolMiner, Args: []string{"--apiport", "4444"}}, "http://127.0.0.1:4444"},
		{"gminer api port", MinerConfig{Kind: gpucontrol.MinerKindGMiner, Args: []string{"--api", "10050"}}, "http://127.0.0.1:10050"},
		{"gminer api host:port", MinerConfig{Kind: gpucontrol.MinerKindGMiner, Args: []string{"--api=0.0.0.0:10051"}}, "http://127.0.0.1:10051"},
		{"trex bind http", MinerConfig{Kind: gpucontrol.MinerKindTRex, Args: []string{"--api-bind-http", "127.0.0.1:4067"}}, "http://127.0.0.1:4067"},
		{"rigel bind", MinerConfig{Kind: gpucontrol.MinerKindRigel, Args: []string{"--api-bind=0.0.0.0:5000"}}, "http://127.0.0.1:5000"},
		{"bzminer http_port", MinerConfig{Kind: gpucontrol.MinerKindBzMiner, Args: []string{"--http_port", "4014"}}, "http://127.0.0.1:4014"},
		{"trm api_listen", MinerConfig{Kind: gpucontrol.MinerKindTeamRedMiner, Args: []string{"--api_listen=127.0.0.1:4028"}}, "http://127.0.0.1:4028"},
		{"onezero api-port", MinerConfig{Kind: gpucontrol.MinerKindOneZeroMiner, Args: []string{"--api-port", "8088"}}, "http://127.0.0.1:8088"},
		{"wildrig api-port", MinerConfig{Kind: gpucontrol.MinerKindWildRig, Args: []string{"--api-port", "6060"}}, "http://127.0.0.1:6060"},
		{"custom api-port", MinerConfig{Kind: gpucontrol.MinerKindCustom, Args: []string{"--api-port", "9090"}}, "http://127.0.0.1:9090"},
		{"none configured", MinerConfig{Kind: gpucontrol.MinerKindSRB, Args: []string{"--algorithm", "autolykos2"}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DeriveMinerAPIURL(tc.cfg)
			if got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestSRBNativeHTTPAPIAndPerGPUFusion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{
			"mining_time": 14400,
			"algorithms": [{
				"name": "autolykos2",
				"hashrate": {
					"gpu": {"gpu0": 262600000, "gpu1": 262200000, "total": 524800000},
					"cpu": {"total": 0},
					"1min": 524000000
				},
				"shares": {"accepted": 412, "rejected": 1},
				"pool": {"pool": "erg.f2pool.com:7200", "uptime": 14300}
			}],
			"wallet": "secret-erg-wallet"
		}`)
	}))
	defer srv.Close()

	// Derive via --api-port
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	api := NewMinerAPI(MinerConfig{
		MinerID: "srb-main",
		Kind:    gpucontrol.MinerKindSRB,
		Args:    []string{"--api-enable", "--api-port", port},
	}, time.Second)
	tel := api.Probe(context.Background())
	if !tel.APIOK || !tel.Active || tel.Algorithm != "autolykos2" {
		t.Fatalf("srb native telemetry header mismatch: %+v", tel)
	}
	if tel.HashrateHS == nil || *tel.HashrateHS != 524800000 {
		t.Fatalf("srb native hashrate=%v", tel.HashrateHS)
	}
	if tel.AcceptedShares == nil || *tel.AcceptedShares != 412 || tel.RejectedShares == nil || *tel.RejectedShares != 1 {
		t.Fatalf("srb native shares: acc=%v rej=%v", tel.AcceptedShares, tel.RejectedShares)
	}
	if tel.UptimeSec != 14400 || tel.PerGPUHashrate[0] != 262600000 || tel.PerGPUHashrate[1] != 262200000 {
		t.Fatalf("srb native per-gpu/uptime mismatch: %+v", tel)
	}
	if tel.PoolSummary == nil || tel.PoolSummary.PoolHostMasked != "e***.f2pool.com" {
		t.Fatalf("srb pool summary: %+v", tel.PoolSummary)
	}
	if tel.EffectiveAPIURL != "127.0.0.1:"+port {
		t.Fatalf("effective api url=%q", tel.EffectiveAPIURL)
	}
	raw, _ := json.Marshal(tel)
	if bytes.Contains(raw, []byte("secret-erg-wallet")) {
		t.Fatalf("secret leaked: %s", raw)
	}

	// Verify collectInventory fuses per-GPU hashrates onto GPUDevice.HashrateHS
	devices := []gpucontrol.GPUDevice{
		{DeviceID: "nvidia:0", Vendor: "NVIDIA", Model: "RTX 4090"},
		{DeviceID: "nvidia:1", Vendor: "NVIDIA", Model: "RTX 4090"},
	}
	env := newTestAgent(t, func(c *AgentConfig) {
		c.Miners[0].Kind = gpucontrol.MinerKindSRB
		c.Miners[0].MinerID = "srb-main"
		c.Miners[0].APIURL = srv.URL
	}, Options{
		Backends: []TuningBackend{&fakeBackend{name: "nv", devices: devices}},
		APIFor:   NewMinerAPI,
	})
	inv := doSignedRequest(t, env.server.URL, env.token, http.MethodGet, "/v1/inventory", nil, testNow)
	if inv.status != http.StatusOK || inv.resp.Inventory == nil || len(inv.resp.Inventory.Hosts) != 1 {
		t.Fatalf("inventory failed: %+v", inv)
	}
	h := inv.resp.Inventory.Hosts[0]
	if h.GPUs[0].HashrateHS == nil || *h.GPUs[0].HashrateHS != 262600000 || h.GPUs[1].HashrateHS == nil || *h.GPUs[1].HashrateHS != 262200000 {
		t.Fatalf("per-gpu fusion failed: %+v", h.GPUs)
	}
	if h.Miners[0].PerGPUHashrateHS["0"] != 262600000 || h.Miners[0].EffectiveAPIURL == "" {
		t.Fatalf("miner per-gpu/effective url missing: %+v", h.Miners[0])
	}
}

func TestAdditionalMinerHTTPAdapters(t *testing.T) {
	tests := []struct {
		name     string
		kind     string
		wantPath string
		body     string
		wantAlgo string
		wantHS   float64
		wantAcc  int64
		wantRej  int64
		wantGPU0 float64
		wantPool string
	}{
		{
			name:     "lolminer",
			kind:     gpucontrol.MinerKindLolMiner,
			wantPath: "/summary",
			body:     `{"Session":{"Uptime":900,"Performance_Unit":"Mh/s"},"Algorithms":[{"Algorithm":"NEXA","Total_Performance":180.5,"Performance_Factor":1000000,"Total_Accepted":33,"Total_Rejected":1,"Pool":"nexa.pool.example:2000","Worker_Performance":[90.2,90.3]}]}`,
			wantAlgo: "nexa", wantHS: 180500000, wantAcc: 33, wantRej: 1, wantGPU0: 90200000, wantPool: "n***.pool.example",
		},
		{
			name:     "gminer",
			kind:     gpucontrol.MinerKindGMiner,
			wantPath: "/stat",
			body:     `{"uptime":1200,"algorithm":"KawPow","pool":"rvn.pool.example:4444","total_accepted_shares":50,"total_rejected_shares":2,"devices":[{"gpu_id":0,"speed":45000000},{"gpu_id":1,"speed":46000000}]}`,
			wantAlgo: "kawpow", wantHS: 91000000, wantAcc: 50, wantRej: 2, wantGPU0: 45000000, wantPool: "r***.pool.example",
		},
		{
			name:     "trex",
			kind:     gpucontrol.MinerKindTRex,
			wantPath: "/summary",
			body:     `{"algorithm":"octopus","hashrate":124000000,"accepted_count":88,"rejected_count":0,"uptime":300,"active_pool":{"url":"stratum+tcp://cfx.pool.example:6800"},"gpus":[{"gpu_id":0,"hashrate":62000000},{"gpu_id":1,"hashrate":62000000}]}`,
			wantAlgo: "octopus", wantHS: 124000000, wantAcc: 88, wantRej: 0, wantGPU0: 62000000, wantPool: "c***.pool.example",
		},
		{
			name:     "rigel",
			kind:     gpucontrol.MinerKindRigel,
			wantPath: "/",
			body:     `{"uptime":600,"algorithm":"karlsenhash","hashrate":{"karlsenhash":2400000000},"solution_stat":{"karlsenhash":{"accepted":40,"rejected":1}},"pools":{"karlsenhash":{"connection_details":{"hostname":"kls.pool.example","port":7777}}},"devices":[{"id":0,"hashrate":{"karlsenhash":1200000000}}]}`,
			wantAlgo: "karlsenhash", wantHS: 2400000000, wantAcc: 40, wantRej: 1, wantGPU0: 1200000000, wantPool: "k***.pool.example",
		},
		{
			name:     "bzminer",
			kind:     gpucontrol.MinerKindBzMiner,
			wantPath: "/status",
			body:     `{"uptime_s":450,"pools":[{"algorithm":"ironfish","url":"iron.pool.example:3333","valid_solutions":19,"rejected_solutions":1,"total_hashrate":3200000000}],"devices":[{"id":0,"hashrate":[1600000000]}]}`,
			wantAlgo: "ironfish", wantHS: 3200000000, wantAcc: 19, wantRej: 1, wantGPU0: 1600000000, wantPool: "i***.pool.example",
		},
		{
			name:     "onezerominer",
			kind:     gpucontrol.MinerKindOneZeroMiner,
			wantPath: "/",
			body:     `{"uptime_seconds":700,"algos":[{"name":"dynex","pool":"dnx.pool.example:1111","total_hashrate":12500,"total_accepted_shares":21,"total_rejected_shares":0,"hashrates":[6200,6300]}]}`,
			wantAlgo: "dynex", wantHS: 12500, wantAcc: 21, wantRej: 0, wantGPU0: 6200, wantPool: "d***.pool.example",
		},
		{
			name:     "wildrig",
			kind:     gpucontrol.MinerKindWildRig,
			wantPath: "/",
			body:     `{"algo":"nexapow","uptime":820,"hashrate":{"total":[150000000],"threads":[[75000000],[75000000]]},"results":{"shares_good":15,"shares_total":16},"connection":{"pool":"w.pool.example:9999"}}`,
			wantAlgo: "nexapow", wantHS: 150000000, wantAcc: 15, wantRej: 1, wantGPU0: 75000000, wantPool: "w***.pool.example",
		},
		{
			name:     "custom",
			kind:     gpucontrol.MinerKindCustom,
			wantPath: "/",
			body:     `{"algorithm":"customalgo","hashrate_hs":550000,"accepted":12,"rejected":1,"uptime":180,"pool":"custom.pool.example:5000"}`,
			wantAlgo: "customalgo", wantHS: 550000, wantAcc: 12, wantRej: 1, wantGPU0: 0, wantPool: "c***.pool.example",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			tel := NewMinerAPI(MinerConfig{Kind: tc.kind, APIURL: srv.URL}, time.Second).Probe(context.Background())
			if gotPath != tc.wantPath {
				t.Fatalf("path=%q want %q", gotPath, tc.wantPath)
			}
			if !tel.APIOK || tel.Algorithm != tc.wantAlgo {
				t.Fatalf("telemetry=%+v", tel)
			}
			if tel.HashrateHS == nil || *tel.HashrateHS != tc.wantHS {
				t.Fatalf("hashrate=%v want %v", tel.HashrateHS, tc.wantHS)
			}
			if tel.AcceptedShares == nil || *tel.AcceptedShares != tc.wantAcc || tel.RejectedShares == nil || *tel.RejectedShares != tc.wantRej {
				t.Fatalf("shares acc=%v rej=%v", tel.AcceptedShares, tel.RejectedShares)
			}
			if tc.wantGPU0 > 0 && tel.PerGPUHashrate[0] != tc.wantGPU0 {
				t.Fatalf("gpu0=%v want %v", tel.PerGPUHashrate[0], tc.wantGPU0)
			}
			if tel.PoolSummary == nil || tel.PoolSummary.PoolHostMasked != tc.wantPool {
				t.Fatalf("pool=%+v want %q", tel.PoolSummary, tc.wantPool)
			}
		})
	}
}

func TestTeamRedMinerTCPCGMinerFallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 256)
				n, _ := c.Read(buf)
				req := string(buf[:n])
				if strings.Contains(req, "devs") {
					_, _ = c.Write([]byte(`{"DEVS":[{"GPU":0,"MHS 30s":61.5},{"GPU":1,"MHS 30s":62.0}]}`))
				} else {
					_, _ = c.Write([]byte(`{"SUMMARY":[{"MHS 30s":123.5,"Accepted":44,"Rejected":1,"Elapsed":500,"Algorithm":"autolykos2"}]}`))
				}
			}(conn)
		}
	}()

	tel := NewMinerAPI(MinerConfig{
		Kind:   gpucontrol.MinerKindTeamRedMiner,
		APIURL: "http://" + ln.Addr().String(),
	}, time.Second).Probe(context.Background())
	if !tel.APIOK || tel.HashrateHS == nil || *tel.HashrateHS != 123500000 {
		t.Fatalf("trm tcp telemetry=%+v", tel)
	}
	if tel.AcceptedShares == nil || *tel.AcceptedShares != 44 || tel.RejectedShares == nil || *tel.RejectedShares != 1 {
		t.Fatalf("trm shares=%+v", tel)
	}
	if tel.PerGPUHashrate[0] != 61500000 || tel.PerGPUHashrate[1] != 62000000 {
		t.Fatalf("trm per-gpu=%+v", tel.PerGPUHashrate)
	}
}
