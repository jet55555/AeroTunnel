package miner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBitdeerDriver_MockReadOnly(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"STATUS":[{"Code":22,"Description":"bdminer 4.11.1","Msg":"BDMiner versions","STATUS":"S"}],"VERSION":[{"API":"3.7","BDMiner":"4.11.1"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"Accepted":1421,"Device Rejected%":0.5485,"Elapsed":2481,"MHS 15m":194087385.26,"MHS 1m":197599714.1,"MHS 5m":199742402.75,"MHS 5s":368479432.78,"MHS av":206860473.51,"Rejected":3}]}`)
		case "stats":
			return []byte(`{"STATS":[{"0 Online":true,"1 Online":true,"2 Online":true,"0 Speed":3723,"1 Speed":3723,"2 Speed":3753,"3 Speed":3723,"0 Temp 0":55,"0 Temp 1":52,"0 Temp 2":70,"0 Temp 3":69,"1 Temp 0":58,"1 Temp 1":55,"1 Temp 2":70,"1 Temp 3":68,"2 Temp 0":56,"2 Temp 1":51,"2 Temp 2":70,"2 Temp 3":65,"Board Count":3,"Fan Count":4,"Temp":70,"MHS(2m)":220315525.22617,"MHS(Avg)":218701205.628067,"MHS(Rated)":230839407.28559,"PSU Input Power":3504,"Firmware":"2025091001","Software Version":"4.11.1-08690-gd309fbe0","MAC":"50:d4:48:4b:86:78","Model":"A2","Mining Mode":"Normal","Liquid Cooling":false,"System Uptime":2743,"Elapsed":2481,"Error Code":"","PSU Error":"0x00000000","PM State":"Running"}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"Accepted":322,"Rejected":1,"Status":"Alive","Stratum Active":true,"URL":"stratum+tcp://stratum.braiins.com:3333","User":"Dow_Mining.SealMinerA2"}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stop()
	drv := NewBitdeerDriver(2 * time.Second)
	drv.cg.Port = port
	matched, snap, err := drv.Detect(context.Background(), ip, nil)
	if err != nil || !matched || snap == nil {
		t.Fatalf("Bitdeer detect: matched=%v err=%v", matched, err)
	}
	if snap.Brand != BrandBitdeer || snap.Model != "Bitdeer SEALMINER A2" || snap.Firmware != "2025091001" ||
		snap.MAC != "50:D4:48:4B:86:78" || snap.UptimeSec != 2743 ||
		snap.HashUnit != "TH/s" || snap.HashrateAvg != 218.701205628067 || snap.RatedHashGHS != 230839.40728559 ||
		snap.TempChipMax != 70 || snap.TempBoardMax != 70 || snap.ChainsTotal != 3 || snap.ChainsAlive != 3 ||
		snap.PowerWatts != 3504 || snap.PowerMode != PowerNormal || snap.CoolingType != "air" ||
		snap.Accepted != 1421 || snap.Rejected != 3 || snap.CanWrite || snap.LastError != "" {
		t.Fatalf("unexpected Bitdeer snapshot: %+v", snap)
	}
	if snap.HashrateGHS < 220315.5252 || snap.HashrateGHS > 220315.5253 || snap.HashrateRT < 220.3155 || snap.HashrateRT > 220.3156 {
		t.Fatalf("Bitdeer hashrate not normalized correctly: rt=%v ghs=%v", snap.HashrateRT, snap.HashrateGHS)
	}
	if snap.RejectRate < 0.21 || snap.RejectRate > 0.211 {
		t.Fatalf("Bitdeer reject rate=%v", snap.RejectRate)
	}
	if len(snap.FanRPMs) != 4 || snap.FanRPMs[0] != 3723 || snap.FanRPMs[2] != 3753 || snap.FanRPMs[3] != 3723 {
		t.Fatalf("Bitdeer fans=%v", snap.FanRPMs)
	}
	if len(snap.Pools) != 1 || snap.Pools[0].URL != "stratum+tcp://stratum.braiins.com:3333" ||
		snap.Pools[0].User != "Dow_Mining.SealMinerA2" || snap.Pools[0].Status != "Alive" {
		t.Fatalf("Bitdeer pools=%+v", snap.Pools)
	}
	assertP1ReadOnly(t, drv)
}

func TestBitdeerDriver_DetectRejectsUnrelated(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func([]byte) []byte {
		return []byte(`{"STATUS":[{"Description":"SomeMiner 1.0","STATUS":"S"}],"VERSION":[{"CGMiner":"4.11.1","API":"3.7"}]}`)
	})
	defer stop()
	drv := NewBitdeerDriver(time.Second)
	drv.cg.Port = port
	if matched, _, err := drv.Detect(context.Background(), ip, nil); err != nil || matched {
		t.Fatalf("unrelated device matched Bitdeer: matched=%v err=%v", matched, err)
	}
}

func TestBitdeerDriver_ErrorReporting(t *testing.T) {
	ip, port, stop := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"BDMiner":"4.11.1"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"Accepted":0,"Rejected":0,"Elapsed":10,"MHS 5s":0}]}`)
		case "stats":
			return []byte(`{"STATS":[{"Board Count":1,"0 Online":false,"Fan Count":1,"0 Speed":0,"MHS(2m)":0,"Mining Mode":"Low Power","Error Code":"E_TEMP","PSU Error":"0x00000002","PM State":"Error"}]}`)
		case "pools":
			return []byte(`{"POOLS":[]}`)
		default:
			return []byte(`{}`)
		}
	})
	defer stop()
	drv := NewBitdeerDriver(time.Second)
	drv.cg.Port = port
	snap, err := drv.FetchStats(context.Background(), ip, nil)
	if err != nil {
		t.Fatal(err)
	}
	if snap.PowerMode != PowerLow || snap.ChainsAlive != 0 || snap.ChainsTotal != 1 || len(snap.FanRPMs) != 1 || snap.FanRPMs[0] != 0 {
		t.Fatalf("low-power/fault telemetry unexpected: %+v", snap)
	}
	for _, want := range []string{"E_TEMP", "PSU", "Error"} {
		if !strings.Contains(snap.LastError, want) {
			t.Fatalf("Bitdeer LastError=%q missing %q", snap.LastError, want)
		}
	}
}
