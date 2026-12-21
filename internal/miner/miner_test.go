package miner

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExpandScanRanges(t *testing.T) {
	tests := []struct {
		name    string
		inputs  []string
		wantLen int
		first   string
		last    string
		wantErr bool
	}{
		{
			name:    "cidr24",
			inputs:  []string{"192.168.10.0/24"},
			wantLen: 254,
			first:   "192.168.10.1",
			last:    "192.168.10.254",
		},
		{
			name:    "short_range_and_single_dedup",
			inputs:  []string{"10.0.1.10-12, 10.0.1.11, 10.0.1.15"},
			wantLen: 4,
			first:   "10.0.1.10",
			last:    "10.0.1.15",
		},
		{
			name:    "full_range",
			inputs:  []string{"172.16.0.254-172.16.1.2"},
			wantLen: 5,
			first:   "172.16.0.254",
			last:    "172.16.1.2",
		},
		{
			name:    "too_large_cidr",
			inputs:  []string{"10.0.0.0/8"},
			wantErr: true,
		},
		{
			name:    "invalid_ip",
			inputs:  []string{"not-an-ip"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ExpandScanRanges(tc.inputs, 1024)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %d ips", len(got))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != tc.wantLen {
				t.Fatalf("len=%d, want %d", len(got), tc.wantLen)
			}
			if got[0] != tc.first || got[len(got)-1] != tc.last {
				t.Fatalf("range=[%s..%s], want [%s..%s]", got[0], got[len(got)-1], tc.first, tc.last)
			}
		})
	}
}

func TestRenderWorkerName(t *testing.T) {
	m := MinerSnapshot{
		IP:  "192.168.12.45",
		MAC: "aa:bb:cc:dd:ee:ff",
		Tag: "A区 03架",
		Pools: []PoolEntry{
			{URL: "stratum+tcp://pool:3333", User: "oldwallet.rack01_m45"},
		},
	}
	cases := []struct {
		tpl  string
		want string
	}{
		{"btcwallet.{ip3}x{ip4}", "btcwallet.12x45"},
		{"btcwallet.{ip_x}", "btcwallet.192x168x12x45"},
		{"btcwallet.{orig_suffix}", "btcwallet.rack01_m45"},
		{"btcwallet.{mac4}", "btcwallet.EEFF"},
		{"btcwallet.{tag}_{ip4}", "btcwallet.A区_03架_45"},
	}
	for _, tc := range cases {
		if got := RenderWorkerName(tc.tpl, m, 0); got != tc.want {
			t.Errorf("tpl %q => %q, want %q", tc.tpl, got, tc.want)
		}
	}
}

func startMockTCPServer(t *testing.T, handler func(req []byte) []byte) (string, int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock tcp: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				buf := make([]byte, 8192)
				n, err := c.Read(buf)
				if err != nil && n == 0 {
					return
				}
				resp := handler(buf[:n])
				if len(resp) > 0 {
					_, _ = c.Write(resp)
				}
			}(conn)
		}
	}()
	tcpAddr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", tcpAddr.Port, func() { _ = ln.Close() }
}

func verifyDigestAuth(r *http.Request, realm, nonce, user, pass string) bool {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Digest ") {
		return false
	}
	kv := parseDigestChallenge(auth[7:])
	if kv["username"] != user || kv["nonce"] != nonce {
		return false
	}
	md5hex := func(s string) string {
		h := md5.Sum([]byte(s))
		return hex.EncodeToString(h[:])
	}
	ha1 := md5hex(fmt.Sprintf("%s:%s:%s", user, realm, pass))
	ha2 := md5hex(fmt.Sprintf("%s:%s", r.Method, kv["uri"]))
	expected := md5hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, kv["nc"], kv["cnonce"], kv["qop"], ha2))
	return kv["response"] == expected
}

func TestAntminerDriver_Mock(t *testing.T) {
	const realm = "antMiner Configuration"
	const nonce = "abcdef123456"

	var mu sync.Mutex
	conf := map[string]any{
		"bitmain-fan-ctrl": true,
		"bitmain-fan-pwm":  "75",
		"miner-mode":       "0",
		"pools": []any{
			map[string]any{"url": "stratum+tcp://old:3333", "user": "old.1", "pass": "x"},
		},
	}
	rebooted := false
	blinkState := false

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifyDigestAuth(r, realm, nonce, "root", "root") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/cgi-bin/get_system_info.cgi":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"minertype":                 "Antminer S21",
				"macaddr":                   "11:22:33:44:55:66",
				"system_filesystem_version": "Tue May 14 2025",
				"algorithm":                 "SHA256",
			})
		case "/cgi-bin/get_miner_conf.cgi":
			_ = json.NewEncoder(w).Encode(conf)
		case "/cgi-bin/set_miner_conf.cgi":
			body, _ := io.ReadAll(r.Body)
			var next map[string]any
			if err := json.Unmarshal(body, &next); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			conf = next
			_, _ = w.Write([]byte(`{"stats":"success","code":"M000"}`))
		case "/cgi-bin/reboot.cgi":
			rebooted = true
			_, _ = w.Write([]byte(`{"stats":"success"}`))
		case "/cgi-bin/blink.cgi":
			body, _ := io.ReadAll(r.Body)
			var req map[string]any
			_ = json.Unmarshal(body, &req)
			if b, ok := req["blink"].(bool); ok {
				blinkState = b
			}
			_, _ = w.Write([]byte(`{"stats":"success"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	u, _ := url.Parse(ts.URL)
	httpPort, _ := strconv.Atoi(u.Port())

	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"BMMiner":"2.0.0","Type":"Antminer S21"}]}` + "\x00")
		case "summary":
			return []byte(`{"SUMMARY":[{"GHS 5s":201500.0,"GHS av":200000.0,"Elapsed":7200,"Accepted":1000,"Rejected":5}]}` + "\x00")
		case "stats":
			// Simulate one chain fault (chain 3 rate 0) and high chip temp 78.
			return []byte(`{"STATS":[{"BMMiner":"2.0.0"},{"fan1":5400,"fan2":5500,"temp_chip1":"68-78-70","temp1":58,"chain_acn1":108,"chain_rate1":"67100","chain_acn2":108,"chain_rate2":"67200","chain_acn3":108,"chain_rate3":"0"}]}` + "\x00")
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://old:3333","User":"old.1","Status":"Alive","Accepted":1000,"Rejected":5}]}` + "\x00")
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stopCG()

	drv := NewAntminerDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.httpPort = httpPort

	ctx := context.Background()
	matched, snap, err := drv.Detect(ctx, ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Detect failed: matched=%v err=%v", matched, err)
	}
	EvaluateHealth(snap, 85)
	if snap.Model != "Antminer S21" || snap.HashUnit != "TH/s" || snap.HashrateRT < 201 {
		t.Fatalf("unexpected antminer snap: %+v", snap)
	}
	if snap.TempChipMax != 78 || snap.ChainsTotal != 3 || snap.ChainsAlive != 2 {
		t.Fatalf("expected temp 78 and 2/3 chains, got temp=%.1f chains=%d/%d", snap.TempChipMax, snap.ChainsAlive, snap.ChainsTotal)
	}
	if snap.Status != StatusWarn {
		t.Fatalf("expected warn due to chain fault, got %s alerts=%v", snap.Status, snap.Alerts)
	}

	// Update pools and verify existing bitmain-fan-pwm is preserved.
	err = drv.SetPools(ctx, ip, []PoolEntry{{URL: "stratum+tcp://192.168.1.2:15888", User: "wallet.10x2", Pass: "123"}}, nil)
	if err != nil {
		t.Fatalf("SetPools failed: %v", err)
	}
	mu.Lock()
	if conf["bitmain-fan-pwm"] != "75" {
		t.Fatalf("expected fan pwm preserved, got %v", conf["bitmain-fan-pwm"])
	}
	poolsAny := conf["pools"].([]any)
	p0 := poolsAny[0].(map[string]any)
	if p0["url"] != "stratum+tcp://192.168.1.2:15888" || p0["user"] != "wallet.10x2" {
		t.Fatalf("unexpected updated pool: %+v", p0)
	}
	mu.Unlock()

	if err := drv.SetPowerMode(ctx, ip, PowerLow, nil); err != nil {
		t.Fatalf("SetPowerMode failed: %v", err)
	}
	mu.Lock()
	if conf["miner-mode"] != "3" {
		t.Fatalf("expected miner-mode=3, got %v", conf["miner-mode"])
	}
	mu.Unlock()

	if err := drv.Blink(ctx, ip, true, nil); err != nil || !blinkState {
		t.Fatalf("Blink failed: err=%v state=%v", err, blinkState)
	}
	if err := drv.Reboot(ctx, ip, nil); err != nil || !rebooted {
		t.Fatalf("Reboot failed: err=%v rebooted=%v", err, rebooted)
	}
}

func TestWhatsMinerDriver_Mock(t *testing.T) {
	const salt = "abcd1234"
	const newsalt = "efgh5678"
	const timeStr = "1700000000"
	const adminPass = "admin"

	expectedKey, expectedToken := deriveWhatsMinerToken(adminPass, salt, newsalt, timeStr)

	var mu sync.Mutex
	var lastCmd map[string]any
	writeEnabled := true

	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]any
		_ = json.Unmarshal(req, &m)

		if enc, _ := m["enc"].(float64); enc == 1 {
			dataStr, _ := m["data"].(string)
			plain, err := aesECBDecryptBase64(expectedKey, dataStr)
			if err != nil {
				return []byte(`{"STATUS":"E","Code":23,"Msg":"decrypt error"}`)
			}
			var inner map[string]any
			if err := json.Unmarshal(plain, &inner); err != nil {
				return []byte(`{"STATUS":"E","Code":23,"Msg":"bad json"}`)
			}
			if inner["token"] != expectedToken {
				return []byte(`{"STATUS":"E","Code":23,"Msg":"invalid token"}`)
			}
			mu.Lock()
			lastCmd = inner
			mu.Unlock()
			respPlain := []byte(`{"STATUS":"S","Code":131,"Msg":"OK"}`)
			encResp, _ := aesECBEncryptBase64(expectedKey, respPlain)
			out, _ := json.Marshal(map[string]any{"enc": 1, "data": encResp})
			return out
		}

		cmd := jsonStr(m, "cmd", "command")
		switch cmd {
		case "get_version":
			return []byte(`{"STATUS":"S","Code":131,"Msg":{"api_ver":"2.0.5","fw_ver":"20250401.14.Rel"}}`)
		case "get_miner_info":
			return []byte(`{"STATUS":"S","Code":131,"Msg":{"minertype":"WhatsMiner M60S","mac":"AA:BB:CC:11:22:33","ledstat":"auto","ip":"127.0.0.1","proto":"dhcp","netmask":"255.255.255.0","gateway":"192.168.2.1","dns":"1.1.1.1 8.8.8.8","hostname":"wm-mock"}}`)
		case "get_token":
			mu.Lock()
			we := writeEnabled
			mu.Unlock()
			if !we {
				return []byte(`{"STATUS":"E","Code":45,"Msg":"API write permission disabled"}`)
			}
			return []byte(fmt.Sprintf(`{"STATUS":"S","Code":131,"Msg":{"time":"%s","salt":"%s","newsalt":"%s"}}`, timeStr, salt, newsalt))
		case "summary":
			return []byte(`{"SUMMARY":[{"MHS 5s":186000000.0,"MHS av":185000000.0,"Chip Temp Max":72.5,"Temperature":62.0,"Fan Speed In":6100,"Fan Speed Out":6200,"Power":3420,"Power Mode":"Normal","Elapsed":3600,"Accepted":500,"Rejected":2}]}`)
		case "edevs":
			return []byte(`{"DEVS":[{"MHS 5s":62000000.0,"Chip Temp Max":72.5},{"MHS 5s":62000000.0,"Chip Temp Max":70.0},{"MHS 5s":62000000.0,"Chip Temp Max":71.0}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://btc:3333","User":"wm.01","Status":"Alive","Accepted":500,"Rejected":2}]}`)
		default:
			return []byte(`{"STATUS":"E","Code":14,"Msg":"unknown"}`)
		}
	})
	defer stopCG()

	drv := NewWhatsMinerDriver(2 * time.Second)
	drv.cg.Port = cgPort

	ctx := context.Background()
	matched, snap, err := drv.Detect(ctx, ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("WhatsMiner detect failed: matched=%v err=%v", matched, err)
	}
	if snap.Model != "WhatsMiner M60S" || snap.HashUnit != "TH/s" || snap.HashrateRT < 185 || snap.PowerWatts != 3420 || snap.ChainsAlive != 3 {
		t.Fatalf("unexpected whatsminer snap: %+v", snap)
	}
	if snap.Network == nil || snap.Network.Mode != IPModeDHCP || snap.Network.IP != ip ||
		snap.Network.Netmask != "255.255.255.0" || snap.Network.Gateway != "192.168.2.1" ||
		len(snap.Network.DNS) != 2 || snap.Network.Hostname != "wm-mock" {
		t.Fatalf("unexpected whatsminer network: %+v", snap.Network)
	}

	if err := drv.SetPools(ctx, ip, []PoolEntry{{URL: "stratum+tcp://10.0.0.1:15888", User: "new.1x2", Pass: "x"}}, nil); err != nil {
		t.Fatalf("WhatsMiner SetPools failed: %v", err)
	}
	mu.Lock()
	if lastCmd["cmd"] != "update_pools" || lastCmd["pool1"] != "stratum+tcp://10.0.0.1:15888" || lastCmd["worker1"] != "new.1x2" {
		t.Fatalf("unexpected whatsminer update_pools cmd: %+v", lastCmd)
	}
	mu.Unlock()

	if err := drv.SetPowerMode(ctx, ip, PowerLow, nil); err != nil {
		t.Fatalf("WhatsMiner SetPowerMode failed: %v", err)
	}
	mu.Lock()
	if lastCmd["cmd"] != "set_low_power" {
		t.Fatalf("expected set_low_power, got %+v", lastCmd)
	}
	writeEnabled = true
	mu.Unlock()

	netCfg := NetworkConfig{
		Mode: IPModeStatic, IP: "192.168.2.88", Netmask: "255.255.255.0",
		Gateway: "192.168.2.1", DNS: []string{"1.1.1.1", "8.8.8.8"}, Hostname: "wm-static",
	}
	if err := drv.SetNetworkConfig(ctx, ip, netCfg, nil); err != nil {
		t.Fatalf("WhatsMiner SetNetworkConfig failed: %v", err)
	}
	mu.Lock()
	if lastCmd["cmd"] != "net_config" || lastCmd["ip"] != "192.168.2.88" || lastCmd["mask"] != "255.255.255.0" ||
		lastCmd["gate"] != "192.168.2.1" || lastCmd["dns"] != "1.1.1.1 8.8.8.8" || lastCmd["host"] != "wm-static" {
		t.Fatalf("unexpected whatsminer net_config cmd: %+v", lastCmd)
	}
	writeEnabled = false
	mu.Unlock()

	if err := drv.Reboot(ctx, ip, nil); err == nil || !strings.Contains(err.Error(), "写权限") {
		t.Fatalf("expected write permission error, got %v", err)
	}
}

func TestWhatsMinerStatusPowerMode(t *testing.T) {
	tests := []struct {
		name      string
		resp      map[string]any
		wantMode  string
		wantKnown bool
	}{
		{
			name: "suspended_overrides_stale_mode",
			resp: map[string]any{"STATUS": "S", "Msg": map[string]any{
				"mineroff": "true", "power_mode": "normal",
			}},
			wantMode: PowerSleep, wantKnown: true,
		},
		{
			name: "live_low_mode",
			resp: map[string]any{"STATUS": "S", "Msg": map[string]any{
				"mineroff": "false", "power_mode": "low",
			}},
			wantMode: PowerLow, wantKnown: true,
		},
		{
			name:     "top_level_legacy_shape",
			resp:     map[string]any{"btmineroff": "false", "power_mode": "Normal"},
			wantMode: PowerNormal, wantKnown: true,
		},
		{
			name: "legacy_summary_shape_off",
			resp: map[string]any{"SUMMARY": []any{map[string]any{
				"btmineroff": "true", "Power Mode": "Normal",
			}}},
			wantMode: PowerSleep, wantKnown: true,
		},
		{
			name: "off_reason_maps_to_sleep",
			resp: map[string]any{"Msg": map[string]any{
				"mineroff": "false", "power_mode": "power_off",
			}},
			wantMode: PowerSleep, wantKnown: true,
		},
		{
			name: "known_mining_without_mode",
			resp: map[string]any{"Msg": map[string]any{
				"mineroff": "false",
			}},
			wantMode: "", wantKnown: true,
		},
		{
			name:     "unsupported_error_response",
			resp:     map[string]any{"STATUS": "E", "Code": 14, "Msg": "invalid command"},
			wantMode: "", wantKnown: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mode, known := whatsMinerStatusPowerMode(tc.resp)
			if mode != tc.wantMode || known != tc.wantKnown {
				t.Fatalf("mode=%q known=%v, want mode=%q known=%v", mode, known, tc.wantMode, tc.wantKnown)
			}
		})
	}
}

func TestWhatsMinerDriver_SuspendedUsesStatusInsteadOfStaleSummary(t *testing.T) {
	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]any
		_ = json.Unmarshal(req, &m)
		switch jsonStr(m, "cmd", "command") {
		case "summary":
			// Real BTMiner keeps reporting the last active mode after power_off.
			return []byte(`{"SUMMARY":[{"MHS 5s":0,"MHS av":0,"Power":0,"Power Mode":"Normal","Elapsed":3600}]}`)
		case "status":
			return []byte(`{"STATUS":"S","Code":131,"Msg":{"mineroff":"true","power_mode":"sleep"}}`)
		case "edevs":
			return []byte(`{"DEVS":[{"MHS 5s":0,"MHS av":0},{"MHS 5s":0,"MHS av":0},{"MHS 5s":0,"MHS av":0}]}`)
		default:
			return []byte(`{"STATUS":"E","Code":14,"Msg":"unknown"}`)
		}
	})
	defer stopCG()

	drv := NewWhatsMinerDriver(2 * time.Second)
	drv.cg.Port = cgPort
	snap, err := drv.fetchWithVersion(context.Background(), ip, nil)
	if err != nil {
		t.Fatalf("fetchWithVersion: %v", err)
	}
	if snap.PowerMode != PowerSleep {
		t.Fatalf("PowerMode=%q, want %q (status must override stale summary)", snap.PowerMode, PowerSleep)
	}
	EvaluateHealth(snap, 85)
	if snap.Status != StatusOnline || len(snap.Alerts) != 0 {
		t.Fatalf("sleeping miner health=%q alerts=%v, want online without zero-hash alert", snap.Status, snap.Alerts)
	}
}

func TestAvalonDriver_Mock(t *testing.T) {
	var mu sync.Mutex
	var lastAscset []string

	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"PROD":"Avalon1466","LVERSION":"24050101_abc","MAC":"00:11:22:33:44:55"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"GHS 5s":150000.0,"GHS av":149000.0,"Elapsed":10800,"Accepted":800,"Rejected":4}]}`)
		case "estats":
			return []byte(`{"STATS":[{"MM ID0":"VER[1466-24050101] GHSmm[150200.5] TMax[74] TAvg[66] Fan1[5100] Fan2[5200] PS[0 1200 1300 250 3250 1300 3250] WORKMODE[0] MTavg[65 66 64]"}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://av:3333","User":"av.1","Status":"Alive","Accepted":800,"Rejected":4}]}`)
		case "ascset":
			mu.Lock()
			lastAscset = append(lastAscset, m["parameter"])
			mu.Unlock()
			return []byte(`{"STATUS":[{"STATUS":"S","Msg":"ASC 0 set OK"}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stopCG()

	drv := NewAvalonDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.webPort = 0 // this mock covers the 4028 telemetry path only

	ctx := context.Background()
	matched, snap, err := drv.Detect(ctx, ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Avalon detect failed: matched=%v err=%v", matched, err)
	}
	if snap.Model != "Avalon1466" || snap.TempChipMax != 74 || snap.PowerWatts != 3250 || snap.ChainsAlive != 3 || len(snap.FanRPMs) != 2 {
		t.Fatalf("unexpected avalon snap: %+v", snap)
	}

	if err := drv.SetPools(ctx, ip, []PoolEntry{{URL: "stratum+tcp://192.168.1.9:15888", User: "av.1x9", Pass: "x"}}, nil); err != nil {
		t.Fatalf("Avalon SetPools failed: %v", err)
	}
	if err := drv.Blink(ctx, ip, true, nil); err != nil {
		t.Fatalf("Avalon Blink failed: %v", err)
	}
	if err := drv.SetPowerMode(ctx, ip, PowerLow, nil); err != nil {
		t.Fatalf("Avalon SetPowerMode failed: %v", err)
	}
	if err := drv.Reboot(ctx, ip, nil); err != nil {
		t.Fatalf("Avalon Reboot failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lastAscset) != 6 || !strings.Contains(lastAscset[0], "setpool") || !strings.Contains(lastAscset[0], "192.168.1.9") ||
		lastAscset[1] != "0,setpool,root,,1,,," || lastAscset[2] != "0,setpool,root,,2,,," ||
		lastAscset[3] != "0,led,1-1" || lastAscset[4] != "0,workmode,set,2" || lastAscset[5] != "0,reboot,0" {
		t.Fatalf("unexpected ascset sequence: %+v", lastAscset)
	}
}

type stubDriver struct {
	brand    string
	mu       sync.Mutex
	setCalls map[string][]PoolEntry
	reboots  []string
	failIP   string
}

func (s *stubDriver) Brand() string { return s.brand }
func (s *stubDriver) Detect(context.Context, string, []Credential) (bool, *MinerSnapshot, error) {
	return false, nil, nil
}
func (s *stubDriver) FetchStats(context.Context, string, []Credential) (*MinerSnapshot, error) {
	return nil, nil
}
func (s *stubDriver) SetPools(_ context.Context, ip string, pools []PoolEntry, _ []Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip == s.failIP {
		return fmt.Errorf("模拟失败")
	}
	if s.setCalls == nil {
		s.setCalls = make(map[string][]PoolEntry)
	}
	s.setCalls[ip] = pools
	return nil
}
func (s *stubDriver) Reboot(_ context.Context, ip string, _ []Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reboots = append(s.reboots, ip)
	return nil
}
func (s *stubDriver) Blink(context.Context, string, bool, []Credential) error { return nil }
func (s *stubDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return nil
}

func TestManager_BatchJobPersistenceAndExport(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "fleet-state.json")

	mgr := NewManager(statePath, FleetConfig{Enabled: true, MaxTempC: 85}, nil)
	defer mgr.Close()

	stub := &stubDriver{brand: BrandAntminer, failIP: "192.168.2.20"}
	mgr.SetDrivers([]Driver{stub})

	mgr.mergeMinerLocked(MinerSnapshot{
		IP: "192.168.2.10", Brand: BrandAntminer, Model: "Antminer S19",
		HashrateGHS: 110000, HashrateRT: 110, HashUnit: "TH/s", TempChipMax: 70,
		Status: StatusOnline, CanWrite: true, UpdatedAtTs: time.Now().UnixMilli(),
		Pools: []PoolEntry{{URL: "stratum+tcp://old:3333", User: "old.worker10"}},
	})
	mgr.mergeMinerLocked(MinerSnapshot{
		IP: "192.168.2.20", Brand: BrandAntminer, Model: "Antminer S21",
		HashrateGHS: 200000, HashrateRT: 200, HashUnit: "TH/s", TempChipMax: 90,
		Status: StatusError, Alerts: []string{AlertHighTemp}, CanWrite: true, UpdatedAtTs: time.Now().UnixMilli(),
	})

	if n := mgr.SetMinerTag([]string{"192.168.2.10"}, "1号架-A1"); n != 1 {
		t.Fatalf("SetMinerTag updated=%d, want 1", n)
	}

	job, err := mgr.StartBatchPools([]string{"192.168.2.10", "192.168.2.20"}, []BatchPoolTarget{
		{URL: "stratum+tcp://192.168.2.13:15888", UserTemplate: "newwallet.{ip3}x{ip4}", Pass: "x"},
	})
	if err != nil || job == nil {
		t.Fatalf("StartBatchPools failed: %v", err)
	}

	// Wait for batch job completion.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := mgr.Snapshot()
		if snap.ActiveJob != nil && !snap.ActiveJob.Running {
			if snap.ActiveJob.Succeeded != 1 || snap.ActiveJob.Failed != 1 {
				t.Fatalf("unexpected job result: ok=%d fail=%d", snap.ActiveJob.Succeeded, snap.ActiveJob.Failed)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	stub.mu.Lock()
	if got := stub.setCalls["192.168.2.10"]; len(got) != 1 || got[0].User != "newwallet.2x10" {
		t.Fatalf("unexpected rendered pool: %+v", got)
	}
	stub.mu.Unlock()

	// Verify CSV export has UTF-8 BOM and miner records.
	csvData := mgr.ExportCSV()
	if !bytes.HasPrefix(csvData, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("CSV missing UTF-8 BOM")
	}
	if !strings.Contains(string(csvData), "192.168.2.10") || !strings.Contains(string(csvData), "1号架-A1") {
		t.Fatalf("CSV missing miner content: %s", string(csvData))
	}

	// Verify diagnostic redaction removes password/token fields.
	redacted := redactDiagnosticObject(map[string]any{
		"user":     "wallet.1",
		"password": "secret-password",
		"token":    "tok-123",
	}).(map[string]any)
	if redacted["password"] != "***REDACTED***" || redacted["token"] != "***REDACTED***" || redacted["user"] != "wallet.1" {
		t.Fatalf("redaction failed: %+v", redacted)
	}

	// Verify state persistence across restart.
	mgr.Close()
	mgr2 := NewManager(statePath, FleetConfig{Enabled: true, MaxTempC: 85}, nil)
	defer mgr2.Close()
	snap2 := mgr2.Snapshot()
	if snap2.Summary.Total != 2 || snap2.Miners[0].Tag != "1号架-A1" {
		t.Fatalf("persistence reload mismatch: total=%d tag=%q", snap2.Summary.Total, snap2.Miners[0].Tag)
	}
}

func TestWhatsMinerDriver_API223_M63S_RealPayload(t *testing.T) {
	// Exact payload structure from field diagnostic of WhatsMiner M63S++_VL95 (API 2.2.3).
	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]any
		_ = json.Unmarshal(req, &m)
		cmd := jsonStr(m, "cmd", "command")
		switch cmd {
		case "get_version":
			return []byte(`{"STATUS":"S","Code":131,"Msg":{"api_ver":"2.2.3","fw_ver":"20260918.14.REL3","miner_type":"M63S++_VL95","platform":"H616"}}`)
		case "summary":
			return []byte(`{"STATUS":"S","Code":131,"Msg":{"Chip Temp Avg":57.75,"Chip Temp Max":71.93,"Elapsed":131266.34,"Env Temp":37.06,"Factory GHS":479170,"Fan Speed In":0,"Fan Speed Out":0,"HS RT":495848160,"MHS 15m":494882400,"MHS 1m":494571744,"MHS av":494952160,"Power":7919.38,"Power Mode":"Normal","Power Rate":15.97,"Uptime":1694384}}`)
		case "edevs":
			return []byte(`{"DEVS":[{"Slot":0,"HS RT":123.4,"MHS av":123.65,"Factory GHS":118968,"Temperature":48.06},{"Slot":1,"HS RT":123.78,"MHS av":124.06,"Factory GHS":118968,"Temperature":48.06},{"Slot":2,"HS RT":123.9,"MHS av":123.77,"Factory GHS":120617,"Temperature":36.69},{"Slot":3,"HS RT":123.49,"MHS av":123.47,"Factory GHS":120617,"Temperature":36.69}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://192.168.8.8:15800","User":"zr17373955555.8x9","Status":"Alive","Accepted":15147,"Rejected":46}]}`)
		default:
			return []byte(`{"STATUS":"E","Code":14,"Msg":"invalid cmd"}`)
		}
	})
	defer stopCG()

	drv := NewWhatsMinerDriver(2 * time.Second)
	drv.cg.Port = cgPort

	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("M63S++ detect failed: matched=%v err=%v", matched, err)
	}
	EvaluateHealth(snap, 85)
	if snap.Model != "WhatsMiner M63S++_VL95" {
		t.Fatalf("model=%q, want WhatsMiner M63S++_VL95", snap.Model)
	}
	if snap.HashUnit != "TH/s" || snap.HashrateRT < 495 || snap.HashrateRT > 497 {
		t.Fatalf("hashrate_rt=%.2f %s, want ~495.85 TH/s", snap.HashrateRT, snap.HashUnit)
	}
	if snap.PowerWatts != 7919 || snap.CoolingType != "hydro" || snap.TempChipAvg < 57 || snap.TempChipMax < 71 {
		t.Fatalf("unexpected hydro/power/temp: %+v", snap)
	}
	if snap.Status != StatusOnline || len(snap.Alerts) != 0 {
		t.Fatalf("expected online with no alerts, got status=%s alerts=%v", snap.Status, snap.Alerts)
	}
}

func TestAvalonDriver_Hydro_1566HA_TempCalibration(t *testing.T) {
	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"PROD":"AvalonMiner 1566HA-512","MODEL":"1566HA-512","HWTYPE":"KM1v1_X4_HY","LVERSION":"25102201_785effc","MAC":"00e04c2d68c0"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"Elapsed":132259,"MHS 5s":492446141.63,"MHS av":506871498.64,"Accepted":26011,"Rejected":214}]}`)
		case "estats":
			return []byte(`{"STATS":[{"MM ID0:Summary":"'STATS':{Ver[1566HA-512-25102201_785effc] ITemp[56] TMax[91] TAvg[69] TarT[70] FanR[0%] PS[0 1200 2441 335 8166 2437 8582] GHSspd[513239.00] GHSmm[524633.00] GHSavg[502600.63] MTavg[71 72 64 66] WORKMODE[0] SoftOFF[0]}"}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://192.168.8.8:15800","User":"zr17373955555.192x168x8x11","Status":"Alive","Accepted":25979,"Rejected":214}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stopCG()

	drv := NewAvalonDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.webPort = 0 // this mock covers the 4028 telemetry path only

	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Avalon 1566HA detect failed: matched=%v err=%v", matched, err)
	}
	EvaluateHealth(snap, 85)
	if snap.CoolingType != "hydro" || snap.TempChipAvg != 69 || snap.TempChipMax != 91 || snap.RatedHashGHS != 512000 {
		t.Fatalf("unexpected hydro avalon snap: %+v", snap)
	}
	if snap.Status != StatusOnline || len(snap.Alerts) != 0 {
		t.Fatalf("healthy hydro avalon at TAvg=69/TMax=91 should not alert, got status=%s alerts=%v", snap.Status, snap.Alerts)
	}
	// If single hot-spot rises to 97C while avg stays 71C, it should warn (not hard error).
	snap.TempChipMax = 97
	EvaluateHealth(snap, 85)
	if snap.Status != StatusWarn {
		t.Fatalf("hydro TMax=97/TAvg=69 should be warn, got status=%s alerts=%v", snap.Status, snap.Alerts)
	}
}

func TestEstimateAntminerPower(t *testing.T) {
	cases := []struct {
		model string
		ghs   float64
		mode  string
		minW  int
		maxW  int
	}{
		{"Antminer S21 XP", 270000, PowerNormal, 3550, 3750},
		{"Antminer S21 Pro", 234000, PowerNormal, 3400, 3600},
		{"Antminer S19k Pro", 120000, PowerNormal, 2650, 2850},
		{"Antminer L9", 16.0, PowerNormal, 3200, 3500},
		{"Antminer S21", 200000, PowerSleep, 100, 150},
	}
	for _, tc := range cases {
		w, _ := EstimateAntminerPower(tc.model, tc.ghs, tc.mode)
		if w < tc.minW || w > tc.maxW {
			t.Errorf("EstimateAntminerPower(%q, %.1f, %q) = %d W, want [%d..%d]", tc.model, tc.ghs, tc.mode, w, tc.minW, tc.maxW)
		}
	}
}

func TestMatchCredentialsForMiner_Priority(t *testing.T) {
	all := []Credential{
		{Brand: BrandAntminer, Username: "root", Password: "brand-default"},
		{Brand: BrandAntminer, Model: "S21*", Username: "root", Password: "s21-model"},
		{Brand: BrandAntminer, Model: "S21", CIDR: "192.168.8.0/24", Username: "root", Password: "s21-subnet8"},
	}
	got := MatchCredentialsForMiner(all, BrandAntminer, "Antminer S21 XP", "192.168.8.51")
	if len(got) < 3 || got[0].Password != "s21-subnet8" || got[1].Password != "s21-model" || got[2].Password != "brand-default" {
		t.Fatalf("unexpected credential priority order: %+v", got)
	}
}

func TestDetectLocalLANIPs_AndVirtualFilter(t *testing.T) {
	if !isVirtualAdapterName("vEthernet (WSL)") || !isVirtualAdapterName("VMware Network Adapter VMnet8") {
		t.Fatal("expected virtual adapter names to be flagged")
	}
	if isVirtualAdapterName("Ethernet") || isVirtualAdapterName("WLAN") {
		t.Fatal("expected physical adapter names not to be flagged")
	}
	ips := DetectLocalLANIPs()
	primary := DetectLocalLANIP()
	if len(ips) > 0 && primary != ips[0] {
		t.Fatalf("DetectLocalLANIP()=%q != ips[0]=%q", primary, ips[0])
	}
}
