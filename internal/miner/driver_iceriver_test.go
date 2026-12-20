package miner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const iceRiverPanelFixture = `{
  "error": 0,
  "message": "",
  "data": {
    "model": "none",
    "algo": "none",
    "online": true,
    "firmver1": "BOOT_3_1",
    "firmver2": "image_1.0",
    "softver1": "ICM168_3_2_10_ks5L_miner",
    "softver2": "ICM168_3_2_10_ks5L_bg",
    "firmtype": "Factory",
    "mac": "aa-bb-cc-dd-ee-ff",
    "ip": "192.168.1.50",
    "netmask": "255.255.255.0",
    "host": "XJGXG_SSYYGB",
    "dhcp": false,
    "gateway": "192.168.1.1",
    "dns": "8.8.8.8 1.1.1.1",
    "locate": true,
    "rtpow": "15011G",
    "avgpow": "10789G",
    "unit": "G",
    "reject": 0.0,
    "runtime": "01:04:29:02",
    "powstate": true,
    "netstate": true,
    "fanstate": true,
    "tempstate": false,
    "fans": [5900, 5900, 5900, 5855],
    "boards": [
      {"no": 1, "chipnum": 18, "rtpow": "5160.37G", "avgpow": "3831.19G", "intmp": 61, "outtmp": 63, "state": true},
      {"no": 2, "chipnum": 18, "rtpow": "5629.50G", "avgpow": "3440.25G", "intmp": 57, "outtmp": 61, "state": true},
      {"no": 3, "chipnum": 18, "rtpow": "4222.12G", "avgpow": "3518.44G", "intmp": 62, "outtmp": 67, "state": true}
    ],
    "pools": [
      {"no": 1, "addr": "stratum+tcp://asia1.kaspa-pool.org:4441", "user": "kaspa:wallet.worker_1", "pass": "x", "connect": 1, "accepted": 7225, "rejected": 1, "state": 1},
      {"no": 2, "addr": "", "user": "", "pass": "", "connect": -1, "accepted": 0, "rejected": 0, "state": 0},
      {"no": 3, "addr": "stratum+tcp://backup.kaspa-pool.org:4441", "user": "kaspa:wallet.worker_1", "pass": "x", "connect": -1, "accepted": 0, "rejected": 0, "state": 0}
    ]
  }
}`

func newIceRiverTestServer(t *testing.T, requireAuth bool) (*httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var loginCalls atomic.Int32
	var panelSuccess atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><title>IceRiver KS5L</title><body>IceRiver login</body></html>`))
		case "/user/loginpost":
			loginCalls.Add(1)
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			q := r.URL.Query()
			if requireAuth && (q.Get("post") != "6" || q.Get("user") != "admin" || q.Get("pwd") != "12345678") {
				_, _ = w.Write([]byte(`{"error":1,"message":"bad login"}`))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "ir_session", Value: "ok", Path: "/"})
			_, _ = w.Write([]byte(`{"error":0,"message":""}`))
		case "/user/userpanel":
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			if requireAuth {
				c, err := r.Cookie("ir_session")
				if err != nil || c.Value != "ok" {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
			}
			_ = r.ParseForm()
			if r.FormValue("post") != "4" {
				http.Error(w, "missing post=4", http.StatusBadRequest)
				return
			}
			panelSuccess.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(iceRiverPanelFixture))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &loginCalls, &panelSuccess
}

func TestIceRiverDriver_MockReadOnly(t *testing.T) {
	srv, loginCalls, panelSuccess := newIceRiverTestServer(t, true)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	drv := NewIceRiverDriver(2 * time.Second)
	drv.port = port
	ctx := context.Background()
	matched, snap, err := drv.Detect(ctx, "127.0.0.1", nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("IceRiver detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandIceRiver || snap.Model != "IceRiver KS5L" || snap.Firmware != "ICM168_3_2_10_ks5L_miner" ||
		snap.MAC != "AA:BB:CC:DD:EE:FF" || snap.UptimeSec != 102542 ||
		snap.HashUnit != "TH/s" || snap.HashrateGHS != 15011 || snap.HashrateRT != 15.011 ||
		snap.HashrateAvgGHS != 10789 || snap.HashrateAvg != 10.789 ||
		snap.TempChipMax != 67 || snap.TempBoardMax != 62 || snap.ChainsTotal != 3 || snap.ChainsAlive != 3 ||
		snap.Accepted != 7225 || snap.Rejected != 1 || !snap.BlinkOn || snap.CanWrite || snap.PowerMode != "" {
		t.Fatalf("unexpected IceRiver snapshot: %+v", snap)
	}
	if len(snap.FanRPMs) != 4 || snap.FanRPMs[0] != 5900 || snap.FanRPMs[3] != 5855 {
		t.Fatalf("IceRiver fans=%v", snap.FanRPMs)
	}
	if len(snap.Pools) != 2 || snap.Pools[0].URL != "stratum+tcp://asia1.kaspa-pool.org:4441" ||
		snap.Pools[0].User != "kaspa:wallet.worker_1" || snap.Pools[0].Status != "Alive" ||
		snap.Pools[0].Accepted != 7225 || snap.Pools[0].Rejected != 1 ||
		snap.Pools[1].Status != "Dead" || snap.Pools[0].Pass != "" || snap.Pools[1].Pass != "" {
		t.Fatalf("IceRiver pools=%+v", snap.Pools)
	}
	if snap.RejectRate <= 0 || snap.RejectRate > 0.02 {
		t.Fatalf("IceRiver reject rate=%v", snap.RejectRate)
	}
	net := snap.Network
	if net == nil || net.Mode != IPModeStatic || net.IP != "192.168.1.50" || net.Netmask != "255.255.255.0" ||
		net.Gateway != "192.168.1.1" || net.Hostname != "XJGXG_SSYYGB" || len(net.DNS) != 2 || net.DNS[0] != "8.8.8.8" || net.DNS[1] != "1.1.1.1" {
		t.Fatalf("IceRiver network=%+v", net)
	}
	if loginCalls.Load() < 1 || panelSuccess.Load() < 1 {
		t.Fatalf("expected authenticated session: loginCalls=%d panelSuccess=%d", loginCalls.Load(), panelSuccess.Load())
	}
	if !NetworkCapabilitiesForBrand(BrandIceRiver).Read || NetworkCapabilitiesForBrand(BrandIceRiver).StaticIP {
		t.Fatalf("unexpected IceRiver network capabilities: %+v", NetworkCapabilitiesForBrand(BrandIceRiver))
	}
	assertP0ReadOnly(t, drv)
}

func TestIceRiverDriver_AnonymousFirmwareReadOnly(t *testing.T) {
	srv, _, _ := newIceRiverTestServer(t, false)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	drv := NewIceRiverDriver(2 * time.Second)
	drv.port = port
	matched, snap, err := drv.Detect(context.Background(), "127.0.0.1", nil)
	if err != nil || !matched || snap == nil || snap.Brand != BrandIceRiver || snap.HashrateGHS != 15011 {
		t.Fatalf("anonymous IceRiver read failed: matched=%v err=%v snap=%+v", matched, err, snap)
	}
}

func TestIceRiverDriver_DetectRejectsUnrelatedWithoutLogin(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`<html><title>Some Other Web UI</title></html>`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	drv := NewIceRiverDriver(2 * time.Second)
	drv.port = port
	matched, snap, err := drv.Detect(context.Background(), "127.0.0.1", nil)
	if err != nil || matched || snap != nil {
		t.Fatalf("unrelated web UI matched IceRiver: matched=%v snap=%+v err=%v", matched, snap, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("unrelated UI got extra probes (login attempts): %d requests", requests.Load())
	}
}

func TestIceRiverDriver_AuthErrorDoesNotLeakPassword(t *testing.T) {
	const testSecret = "SuperSecret-IceRiver-Test-42"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/loginpost":
			_, _ = w.Write([]byte(`{"error":0}`))
		case "/user/userpanel":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			_, _ = w.Write([]byte(`<html><title>IceRiver</title></html>`))
		}
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	drv := NewIceRiverDriver(time.Second)
	drv.port = port
	creds := []Credential{{Brand: BrandIceRiver, Username: "admin", Password: testSecret}}
	_, err := drv.FetchStats(context.Background(), "127.0.0.1", creds)
	if err == nil {
		t.Fatal("expected authentication failure")
	}
	if !strings.Contains(err.Error(), "认证失败") {
		t.Fatalf("expected authentication failure, got: %v", err)
	}
	if strings.Contains(err.Error(), testSecret) || strings.Contains(err.Error(), "pwd=") {
		t.Fatalf("authentication error leaked credential material: %v", err)
	}
}

func TestIceRiverParsingHelpers(t *testing.T) {
	for _, tc := range []struct {
		raw, unit string
		want      float64
		ok        bool
	}{
		{"15011G", "G", 15011, true},
		{"1.5 TH/s", "G", 1500, true},
		{"2500M", "G", 2.5, true},
		{"1000000K", "G", 1, true},
		{"1G", "G", 1, true},
		{"15011", "G", 15011, true},
		{"0.00 G", "G", 0, true},
		{"-1G", "G", 0, false},
		{"NaN", "G", 0, false},
		{"15011X", "G", 0, false},
	} {
		got, ok := parseIceRiverHashrate(tc.raw, tc.unit)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("parseIceRiverHashrate(%q,%q)=%v,%v want %v,%v", tc.raw, tc.unit, got, ok, tc.want, tc.ok)
		}
	}
	if got := parseIceRiverRuntime("01:04:29:02"); got != 102542 {
		t.Fatalf("runtime=%d", got)
	}
	if got := parseIceRiverRuntime("1:2:3"); got != 3723 {
		t.Fatalf("runtime h:m:s=%d", got)
	}
	if got := parseIceRiverRuntime("bad"); got != 0 {
		t.Fatalf("invalid runtime=%d", got)
	}
	topLevel := map[string]any{"data": map[string]any{"rtpow": "1G", "softver1": "ICM168_3_2_10_ks5L_miner"}}
	if data, ok := extractIceRiverData(topLevel); !ok || data["rtpow"] != "1G" {
		t.Fatalf("top-level data shape rejected")
	}
	nested := map[string]any{"userpanel": map[string]any{"data": map[string]any{"rtpow": "2G", "softver1": "x"}}}
	if data, ok := extractIceRiverData(nested); !ok || data["rtpow"] != "2G" {
		t.Fatalf("nested userpanel shape rejected")
	}
	if _, ok := extractIceRiverData(map[string]any{"data": map[string]any{"unrelated": true}}); ok {
		t.Fatal("unrelated JSON accepted as IceRiver")
	}
}
