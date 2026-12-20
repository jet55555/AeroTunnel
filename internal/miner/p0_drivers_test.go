package miner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGoldshellDriver_MockReadOnly(t *testing.T) {
	statusSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcb/status" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"model":"KD5","firmware":"2.1.0"}`))
	}))
	defer statusSrv.Close()
	u, _ := url.Parse(statusSrv.URL)
	httpPort, _ := strconv.Atoi(u.Port())

	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"STATUS":[{"STATUS":"S"}],"VERSION":[{"CGMiner":"bfgminer-5.5.0","API":"3.7","Type":"Goldshell KD5","CompileTime":"stock-2024"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"MHS 20s":1850000.0,"MHS 5s":1800000.0,"MHS av":1800000.0,"Elapsed":3600,"Accepted":100,"Rejected":2,"Power":1200}]}`)
		case "stats":
			return []byte(`{"STATS":[{},{"fan1":2040,"fan2":2100,"fan3":2050,"fan4":2080}]}`)
		case "devs":
			return []byte(`{"DEVS":[{"ID":0,"MHS 20s":925000,"fan1":2040,"fan2":2100,"tstemp-2":61,"tstemp-0":70,"tstemp-1":72},{"ID":1,"MHS 20s":925000,"fan1":2040,"fan2":2100,"tstemp-2":62,"tstemp-0":71,"tstemp-1":73}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"POOL":0,"URL":"stratum+tcp://kda:3333","User":"wallet.2x55","Status":"Alive","Accepted":100,"Rejected":2}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stopCG()

	drv := NewGoldshellDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.httpPort = httpPort
	ctx := context.Background()
	matched, snap, err := drv.Detect(ctx, ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Goldshell detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandGoldshell || snap.Model != "Goldshell KD5" || snap.Firmware != "2.1.0" ||
		snap.HashUnit != "TH/s" || snap.HashrateRT != 1.85 || snap.HashrateAvg != 1.8 ||
		snap.TempChipMax != 73 || snap.TempBoardMax != 62 || snap.ChainsTotal != 2 || snap.ChainsAlive != 2 ||
		snap.PowerWatts != 1200 || snap.UptimeSec != 3600 || snap.Accepted != 100 || snap.Rejected != 2 {
		t.Fatalf("unexpected Goldshell snapshot: %+v", snap)
	}
	if len(snap.FanRPMs) != 4 || snap.FanRPMs[0] != 2040 || snap.FanRPMs[1] != 2100 || snap.FanRPMs[2] != 2050 || snap.FanRPMs[3] != 2080 {
		t.Fatalf("Goldshell fans=%v", snap.FanRPMs)
	}
	if len(snap.Pools) != 1 || snap.Pools[0].User != "wallet.2x55" || snap.Pools[0].Status != "Alive" {
		t.Fatalf("Goldshell pools=%+v", snap.Pools)
	}
	if snap.CanWrite || snap.PowerMode != "" {
		t.Fatalf("Goldshell read-only/unknown power mode violated: canWrite=%v powerMode=%q", snap.CanWrite, snap.PowerMode)
	}

	if rate, present := goldshellRateGHS(map[string]any{"MHS 20s": "NaN", "MHS av": 999}, []string{"MHS 20s", "MHS av"}); !present || rate != 0 {
		t.Fatalf("invalid current rate should not fall back to stale average: rate=%v present=%v", rate, present)
	}
	assertP0ReadOnly(t, drv)
}

func TestGoldshellDriver_DetectRejectsUnrelatedVersion(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func([]byte) []byte {
		return []byte(`{"VERSION":[{"CGMiner":"4.11.1","Type":"SomeOtherMiner"}]}`)
	})
	defer stop()
	drv := NewGoldshellDriver(time.Second)
	drv.cg.Port = port
	drv.httpPort = 0
	if matched, _, err := drv.Detect(context.Background(), ip, nil); err != nil || matched {
		t.Fatalf("unrelated version matched Goldshell: matched=%v err=%v", matched, err)
	}
}

func TestJasminerDriver_MockReadOnly(t *testing.T) {
	groupctrl := `{"summary":{"miner":"JASMINER X16-Q","version":"20241014-141748","uptime":12345,"work_mode":1,"rt":"1657.96 MH/s","avg":"1969.70 MH/s","network":"connected","rejectRate":"0.25","temp_max":55,"temp_min":51},"pools":{"pool":[{"pool":0,"url":"stratum+tcp://etc:8111","user":"0xabc.2x77","status":"In use","works":12,"accept":100,"reject":2},{"pool":1,"url":"stratum+tcp://etc-backup:8111","user":"0xabc.2x77","status":"Alive","accept":5,"reject":0}]},"boards":{"board_num":1,"fan_num":4,"fan1":5100,"fan2":5000,"fan3":0,"fan4":0,"board":[{"plug":0,"asics":3,"rate":"1657.96 MH/s","hw":1,"board_temp_min":51,"board_temp_max":55,"asic0_temp":55,"asic1_temp":54,"asic2_temp":53,"asic_stat":"OOO"}]}}` + "\x00\n"
	ip, port, stop := startMockTCPServer(t, func(req []byte) []byte {
		if strings.TrimSpace(string(req)) == "groupctrl" {
			return []byte(groupctrl)
		}
		return []byte{}
	})
	defer stop()
	drv := NewJasminerDriver(2 * time.Second)
	drv.cg.Port = port
	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Jasminer detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandJasminer || snap.Model != "JASMINER X16-Q" || snap.Firmware != "20241014-141748" ||
		snap.UptimeSec != 12345 || snap.PowerMode != PowerLow || snap.TempChipMax != 55 ||
		snap.HashUnit != "GH/s" || snap.HashrateGHS < 1.6579 || snap.HashrateGHS > 1.6581 ||
		snap.HashrateAvgGHS < 1.9696 || snap.HashrateAvgGHS > 1.9698 ||
		snap.ChainsTotal != 1 || snap.ChainsAlive != 1 || snap.RejectRate != 0.25 {
		t.Fatalf("unexpected Jasminer snapshot: %+v", snap)
	}
	if len(snap.FanRPMs) != 2 || snap.FanRPMs[0] != 5100 || snap.FanRPMs[1] != 5000 {
		t.Fatalf("Jasminer fans=%v", snap.FanRPMs)
	}
	if len(snap.Pools) != 2 || snap.Pools[0].User != "0xabc.2x77" || snap.Pools[0].Status != "In use" ||
		snap.Accepted != 105 || snap.Rejected != 2 {
		t.Fatalf("Jasminer pools=%+v accepted=%d rejected=%d", snap.Pools, snap.Accepted, snap.Rejected)
	}
	if snap.CanWrite {
		t.Fatal("Jasminer P0 must be read-only")
	}
	for _, tc := range []struct{ raw, want string }{
		{"1657.96 MH/s", "1.65796"}, {"1.2 GH/s", "1.2"}, {"2500000 KH/s", "2.5"},
		{"100000000 H/s", "0.1"}, {"1.5 TH/s", "1500"}, {"not-a-rate", ""},
	} {
		got, ok := parseHashrateStringGHS(tc.raw)
		if tc.want == "" {
			if ok {
				t.Fatalf("parseHashrateStringGHS(%q) unexpectedly ok: %v", tc.raw, got)
			}
			continue
		}
		if !ok || fmt.Sprintf("%.6g", got) != tc.want {
			t.Fatalf("parseHashrateStringGHS(%q)=%v ok=%v, want %s", tc.raw, got, ok, tc.want)
		}
	}
	assertP0ReadOnly(t, drv)
}

func TestIPolloDriver_MockReadOnly(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"CGMiner":"4.11.1","API":"3.7","Type":"iPollo V1 Mini"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"MHS 5s":310.0,"MHS av":300.0,"Elapsed":7200,"Accepted":50,"Rejected":1}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://etc:8118","User":"wallet.2x77","Status":"Alive","Accepted":50,"Rejected":1}]}`)
		case "stats":
			return []byte(`{"STATS":[{"Type":"iPollo V1 Mini","temp_chip1":"58-68-63","temp1":50,"fan1":3000,"fan2":3100,"chain_acn1":32,"chain_rate1":"155.0","chain_acn2":32,"chain_rate2":"155.0","power":640}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stop()
	drv := NewIPolloDriver(2 * time.Second)
	drv.cg.Port = port
	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("iPollo detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandIPollo || snap.Model != "iPollo V1 Mini" || snap.HashUnit != "MH/s" || snap.HashrateRT != 310 ||
		snap.HashrateGHS < 0.3099 || snap.HashrateGHS > 0.3101 || snap.TempChipMax != 68 || snap.TempBoardMax != 50 ||
		snap.ChainsTotal != 2 || snap.ChainsAlive != 2 || snap.PowerWatts != 640 || snap.PowerMode != "" || snap.CanWrite {
		t.Fatalf("unexpected iPollo snapshot: %+v", snap)
	}
	if len(snap.FanRPMs) != 2 || snap.FanRPMs[0] != 3000 || snap.FanRPMs[1] != 3100 {
		t.Fatalf("iPollo fans=%v", snap.FanRPMs)
	}
	if len(snap.Pools) != 1 || snap.Pools[0].User != "wallet.2x77" || snap.UptimeSec != 7200 || snap.Accepted != 50 || snap.Rejected != 1 {
		t.Fatalf("iPollo pool/totals wrong: pools=%+v accepted=%d rejected=%d uptime=%d", snap.Pools, snap.Accepted, snap.Rejected, snap.UptimeSec)
	}
	assertP0ReadOnly(t, drv)
}

func TestIPolloDriver_HTTPBrandFallback(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><title>iPollo G1 Mini</title></head><body>login</body></html>`))
	}))
	defer web.Close()
	u, _ := url.Parse(web.URL)
	httpPort, _ := strconv.Atoi(u.Port())
	ip, port, stop := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"CGMiner":"4.11.1","Type":"G1 Mini"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"GHS 5s":0.31,"GHS av":0.30,"Elapsed":60}]}`)
		case "pools":
			return []byte(`{"POOLS":[]}`)
		case "stats":
			return []byte(`{"STATS":[{}]}`)
		default:
			return []byte(`{}`)
		}
	})
	defer stop()
	drv := NewIPolloDriver(2 * time.Second)
	drv.cg.Port = port
	drv.httpPort = httpPort
	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("iPollo HTTP fallback detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandIPollo || !strings.Contains(snap.Model, "iPollo") {
		t.Fatalf("unexpected HTTP-detected iPollo snapshot: %+v", snap)
	}
}

func TestIPolloDriver_DetectRejectsUnrelated(t *testing.T) {
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><title>Some Other Miner</title></html>`))
	}))
	defer web.Close()
	u, _ := url.Parse(web.URL)
	httpPort, _ := strconv.Atoi(u.Port())
	ip, port, stop := startMockTCPServer(t, func([]byte) []byte {
		return []byte(`{"VERSION":[{"CGMiner":"4.11.1","Type":"Other"}]}`)
	})
	defer stop()
	drv := NewIPolloDriver(2 * time.Second)
	drv.cg.Port = port
	drv.httpPort = httpPort
	if matched, _, err := drv.Detect(context.Background(), ip, nil); err != nil || matched {
		t.Fatalf("unrelated device matched iPollo: matched=%v err=%v", matched, err)
	}
}

func TestP0DriversRegisteredBeforeGenericAndLabels(t *testing.T) {
	m := &Manager{}
	m.initDrivers(time.Second)
	pos := map[string]int{}
	for i, drv := range m.drivers {
		pos[drv.Brand()] = i
	}
	genericPos, ok := pos[BrandGeneric]
	if !ok {
		t.Fatal("generic fallback missing")
	}
	for _, brand := range []string{BrandAntminer, BrandWhatsMiner, BrandAvalon, BrandJasminer, BrandGoldshell, BrandIPollo, BrandIceRiver, BrandBitdeer, BrandAuradine} {
		p, exists := pos[brand]
		if !exists || p >= genericPos {
			t.Fatalf("brand %s must be registered before generic: pos=%d generic=%d exists=%v", brand, p, genericPos, exists)
		}
	}
	if BrandLabel(BrandJasminer) != "茉莉 Jasminer" || BrandLabel(BrandGoldshell) != "金贝 Goldshell" || BrandLabel(BrandIPollo) != "iPollo" {
		t.Fatalf("unexpected P0 labels: %q %q %q", BrandLabel(BrandJasminer), BrandLabel(BrandGoldshell), BrandLabel(BrandIPollo))
	}
	if BrandLabel(BrandIceRiver) != "冰河 IceRiver" {
		t.Fatalf("unexpected IceRiver label: %q", BrandLabel(BrandIceRiver))
	}
	if BrandLabel(BrandBitdeer) != "Bitdeer SEALMINER" || BrandLabel(BrandAuradine) != "Auradine Teraflux" {
		t.Fatalf("unexpected P1 labels: %q %q", BrandLabel(BrandBitdeer), BrandLabel(BrandAuradine))
	}
}

func assertP0ReadOnly(t *testing.T, drv Driver) {
	t.Helper()
	assertReadOnlyMarker(t, drv, "只读驱动（P0）")
}

func assertP1ReadOnly(t *testing.T, drv Driver) {
	t.Helper()
	assertReadOnlyMarker(t, drv, "只读驱动（P1）")
}

func assertReadOnlyMarker(t *testing.T, drv Driver, marker string) {
	t.Helper()
	ctx := context.Background()
	checks := []struct {
		name string
		call func() error
	}{
		{"set_pools", func() error {
			return drv.SetPools(ctx, "192.168.2.50", []PoolEntry{{URL: "stratum+tcp://pool:3333", User: "wallet.50"}}, nil)
		}},
		{"reboot", func() error { return drv.Reboot(ctx, "192.168.2.50", nil) }},
		{"blink", func() error { return drv.Blink(ctx, "192.168.2.50", true, nil) }},
		{"power_mode", func() error { return drv.SetPowerMode(ctx, "192.168.2.50", PowerLow, nil) }},
	}
	for _, c := range checks {
		if err := c.call(); err == nil || !strings.Contains(err.Error(), marker) {
			t.Fatalf("%s %s: err=%v, want clear read-only rejection containing %q", drv.Brand(), c.name, err, marker)
		}
	}
}
