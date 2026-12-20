package miner

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const auradineVersionFixture = `{"STATUS":[{"Code":22,"Description":"GCMiner-0.5-devsbXXX","Msg":"GCMiner versions","STATUS":"S"}],"VERSION":[{"API":"1.0","GCMiner":"0.5"}]}`

const auradineSummaryFixture = `{"SUMMARY":[{"Accepted":3310,"Rejected":1,"Elapsed":56696,"MHS 15m":8245002.419711528,"MHS 1m":10256844.54901739,"MHS 5m":8778584.71373768,"MHS 5s":20599767.1774699,"MHS av":7970630.042671183,"Total MH":451890758070,"Utility":3.5035376205973425}]}`

const auradineDevsFixture = `{"DEVS":[{"DEV":1,"Enabled":true,"ID":1,"MHS 5s":6800000.0,"Name":"ASICBoard","Status":"Alive","Temperature":28.25},{"DEV":2,"Enabled":true,"ID":2,"MHS 5s":6900000.0,"Name":"ASICBoard","Status":"Alive","Temperature":29.06},{"DEV":3,"Enabled":true,"ID":3,"MHS 5s":7000000.0,"Name":"ASICBoard","Status":"Alive","Temperature":30.12}]}`

const auradinePoolsFixture = `{"POOLS":[{"Accepted":10,"POOL":0,"Priority":0,"Quota":1,"Rejected":1,"Status":"Alive","Stratum Active":true,"URL":"stratum+tcp://btc.viabtc.io:3333","User":"username.suffix"},{"Accepted":0,"POOL":1,"Priority":1,"Quota":1,"Rejected":0,"Status":"Dead","Stratum Active":false,"URL":"stratum+tcp://stratum.slushpool.com:3333","User":"username.suffix"}]}`

const auradineDevDetailsFixture = `{"DEVDETAILS":[{"ID":1,"Driver":"ASICBoard","Kernel":"go","Model":"AI2500","Name":"ASICBoard"}]}`
const auradineIPReportFixture = `{"IPReport":[{"CBSerialNo":"AU23200006","ChassisSerialNo":"000020","HBSerialNo":["QAHB01230908001X","QAHB01230908001Y","QAHB01230908001Z"],"InternalType":"T0","SerialNo":"AU23200006","command":"ipreport","hostname":"teraflux-01","ip":"192.168.1.50","mac":"1c:00:00:0e:3b:2b","model":"AT1500","version":"2023-12-27"}]}`
const auradineFanFixture = `{"Fan":[{"ID":1,"Max":7700,"Speed":7080,"Target":7000},{"ID":2,"Max":7700,"Speed":7020,"Target":7000},{"ID":3,"Max":7700,"Speed":7100,"Target":7000},{"ID":4,"Max":7700,"Speed":7020,"Target":7000}]}`
const auradinePSUFixture = `{"PSU":[{"FanSpeed1":"4052.00 RPM","FanSpeed2":"4144.00 RPM","Iin":"0.28A","Iout":"0.00A","PoutMax":"3452.00W","PowerIn":"58.94W","PowerOut":"0.00W","Vin":"245.00V","Vout":"11.53V","VoutSet":"11.50V"}]}`
const auradineModeFixture = `{"Mode":[{"Mode":"custom","Power":2000,"Sleep":"off","Ths":160}]}`
const auradineLEDFixture = `{"LED":[{"Code":2,"LED1":1,"LED2":1,"Msg":"Normal"}]}`

const auradineTemperatureFixture = `{"Temperature":[
{"ID":0,"Name":"Control Board","BoardTemp":[{"ID":0,"Temperature":24.9375}],"ChipTemp":null},
{"ID":1,"Name":"Hash Board 1","BoardTemp":[{"ID":0,"Temperature":21.5},{"ID":1,"Temperature":20.5},{"ID":2,"Temperature":22.5},{"ID":3,"Temperature":41.5},{"ID":4,"Temperature":41.0}],"ChipTemp":[{"ID":0,"Temperature":45.827271728515655},{"ID":1,"Temperature":45.827271728515655},{"ID":2,"Temperature":45.029410400390645}]},
{"ID":2,"Name":"Hash Board 2","BoardTemp":[{"ID":0,"Temperature":22.0},{"ID":1,"Temperature":21.5},{"ID":2,"Temperature":23.0},{"ID":3,"Temperature":43.0},{"ID":4,"Temperature":42.5}],"ChipTemp":[{"ID":0,"Temperature":44.43101440429689},{"ID":1,"Temperature":46.22620239257816},{"ID":2,"Temperature":48.220855712890625}]},
{"ID":3,"Name":"Hash Board 3","BoardTemp":[{"ID":0,"Temperature":23.0},{"ID":1,"Temperature":22.5},{"ID":2,"Temperature":22.0},{"ID":3,"Temperature":47.5},{"ID":4,"Temperature":45.0}],"ChipTemp":[{"ID":0,"Temperature":51.41230102539066},{"ID":1,"Temperature":50.21550903320315},{"ID":2,"Temperature":50.21550903320315}]}
]}`

func tcpJSONCommand(t *testing.T, req []byte) string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal(req, &m); err != nil {
		t.Fatalf("bad TCP request JSON: %v (%s)", err, req)
	}
	return m["command"]
}

func newAuradineMockTCP(t *testing.T) (string, int, func()) {
	t.Helper()
	return startMockTCPServer(t, func(req []byte) []byte {
		switch tcpJSONCommand(t, req) {
		case "version":
			return []byte(auradineVersionFixture)
		case "summary":
			return []byte(auradineSummaryFixture)
		case "devs":
			return []byte(auradineDevsFixture)
		case "devdetails":
			return []byte(auradineDevDetailsFixture)
		case "pools":
			return []byte(auradinePoolsFixture)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
}

func newAuradineMockWeb(t *testing.T, acceptedPassword string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var tokenCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			tokenCalls.Add(1)
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			var m map[string]string
			if json.NewDecoder(r.Body).Decode(&m) != nil || m["command"] != "token" || m["user"] != "admin" || m["password"] != acceptedPassword {
				_, _ = w.Write([]byte(`{"STATUS":[{"STATUS":"E","Msg":"authentication failed"}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"STATUS":[{"STATUS":"S","Code":0,"Msg":"Token"}],"Token":[{"Token":"test-auradine-token"}]}`))
			return
		}
		if r.Header.Get("Token") != "test-auradine-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body string
		switch r.URL.Path {
		case "/ipreport":
			body = auradineIPReportFixture
		case "/fan":
			body = auradineFanFixture
		case "/psu":
			body = auradinePSUFixture
		case "/mode":
			body = auradineModeFixture
		case "/temperature":
			body = auradineTemperatureFixture
		case "/led":
			body = auradineLEDFixture
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &tokenCalls
}

func TestAuradineDriver_MockReadOnly(t *testing.T) {
	ip, port, stop := newAuradineMockTCP(t)
	defer stop()
	web, tokenCalls := newAuradineMockWeb(t, "admin")
	u, _ := url.Parse(web.URL)
	webPort, _ := strconv.Atoi(u.Port())
	drv := NewAuradineDriver(2 * time.Second)
	drv.cg.Port = port
	drv.webPort = webPort
	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Auradine detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandAuradine || snap.Model != "Auradine Teraflux AI2500" || snap.Firmware != "2023-12-27" ||
		snap.MAC != "1C:00:00:0E:3B:2B" || snap.UptimeSec != 56696 || snap.ChainsTotal != 3 || snap.ChainsAlive != 3 ||
		snap.Accepted != 3310 || snap.Rejected != 1 || snap.PowerWatts != 58 || snap.PowerMode != PowerNormal ||
		snap.CoolingType != "air" || snap.CanWrite || snap.LastError != "" || snap.BlinkOn {
		t.Fatalf("unexpected Auradine snapshot: %+v", snap)
	}
	if math.Abs(snap.HashrateGHS-20599.7671774699) > 0.0001 ||
		math.Abs(snap.HashrateAvgGHS-7970.630042671183) > 0.0001 ||
		math.Abs(snap.HashrateRT-20.5997671774699) > 0.0001 ||
		math.Abs(snap.HashrateAvg-7.970630042671183) > 0.0001 {
		t.Fatalf("Auradine hashrate mismatch: %+v", snap)
	}
	if math.Abs(snap.TempChipMax-51.41230102539066) > 0.0001 || snap.TempBoardMax != 47.5 ||
		snap.TempChipAvg < 45 || snap.TempChipAvg > 50 {
		t.Fatalf("Auradine temperature mismatch: chipMax=%v chipAvg=%v boardMax=%v", snap.TempChipMax, snap.TempChipAvg, snap.TempBoardMax)
	}
	if snap.RejectRate <= 0 || snap.RejectRate > 0.04 {
		t.Fatalf("Auradine reject rate=%v", snap.RejectRate)
	}
	if len(snap.FanRPMs) != 4 || snap.FanRPMs[0] != 7080 || snap.FanRPMs[1] != 7020 || snap.FanRPMs[2] != 7100 || snap.FanRPMs[3] != 7020 {
		t.Fatalf("Auradine fans=%v", snap.FanRPMs)
	}
	if len(snap.Pools) != 2 || snap.Pools[0].URL != "stratum+tcp://btc.viabtc.io:3333" ||
		snap.Pools[0].Status != "Alive" || snap.Pools[0].Accepted != 10 || snap.Pools[0].Rejected != 1 || snap.Pools[1].Status != "Dead" {
		t.Fatalf("Auradine pools=%+v", snap.Pools)
	}
	if tokenCalls.Load() < 1 {
		t.Fatalf("expected Auradine token authentication, calls=%d", tokenCalls.Load())
	}
	assertP1ReadOnly(t, drv)
}

func TestAuradineDriver_WebAuthFailureKeepsCoreAndNoLeak(t *testing.T) {
	const testSecret = "SuperSecret-Auradine-Test-91"
	ip, port, stop := newAuradineMockTCP(t)
	defer stop()
	web, _ := newAuradineMockWeb(t, "different-password")
	u, _ := url.Parse(web.URL)
	webPort, _ := strconv.Atoi(u.Port())
	drv := NewAuradineDriver(time.Second)
	drv.cg.Port = port
	drv.webPort = webPort
	creds := []Credential{{Brand: BrandAuradine, Username: "admin", Password: testSecret}}
	snap, err := drv.FetchStats(context.Background(), ip, creds)
	if err != nil {
		t.Fatalf("core telemetry should survive web auth failure: %v", err)
	}
	if snap.HashrateGHS <= 0 || snap.TempBoardMax <= 0 || !strings.Contains(snap.LastError, "Auradine Web") {
		t.Fatalf("core or web error annotation missing: %+v", snap)
	}
	if strings.Contains(snap.LastError, testSecret) || strings.Contains(snap.LastError, "test-auradine-token") || strings.Contains(snap.LastError, "password") {
		t.Fatalf("Auradine web error leaked credentials: %v", snap.LastError)
	}
}

func TestAuradineDriver_DetectRejectsUnrelated(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func([]byte) []byte {
		return []byte(`{"VERSION":[{"CGMiner":"4.11.1","API":"3.7"}],"STATUS":[{"Description":"Generic CGMiner","STATUS":"S"}]}`)
	})
	defer stop()
	drv := NewAuradineDriver(time.Second)
	drv.cg.Port = port
	if matched, _, err := drv.Detect(context.Background(), ip, nil); err != nil || matched {
		t.Fatalf("unrelated device matched Auradine: matched=%v err=%v", matched, err)
	}
}
