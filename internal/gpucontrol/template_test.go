package gpucontrol

import (
	"strings"
	"testing"
)

func sampleTemplate() MinerTemplate {
	return MinerTemplate{
		TemplateID: testTpl,
		Name:       "XMRig Main",
		MinerKind:  MinerKindXMRig,
		Coin:       "xmr",
		Algo:       "rx/0",
		GPUBackend: "cuda",
		Pools: []TemplatePool{
			{URL: "stratum+tcp://pool.example.com:3333", User: "4walletaddress", Pass: "x"},
			{URL: "pool2.example.com:3333", User: "4walletaddress", Pass: "secret"},
		},
	}
}

func TestValidateMinerTemplateAndSummary(t *testing.T) {
	tpl := sampleTemplate()
	if err := ValidateMinerTemplate(tpl); err != nil {
		t.Fatalf("valid template rejected: %v", err)
	}
	sum := tpl.Summary()
	if sum.TemplateID != testTpl || sum.Name != "XMRig Main" || sum.MinerKind != MinerKindXMRig || sum.Coin != "XMR" || sum.PoolCount != 2 {
		t.Fatalf("summary=%+v", sum)
	}
	if strings.Contains(sum.Name, "wallet") || strings.Contains(sum.Coin, "pool") {
		t.Fatalf("summary leaks: %+v", sum)
	}
	red := tpl.Redacted()
	if red.PoolCount != 2 || !red.HasPass || len(red.PoolHosts) != 2 || red.PoolHosts[0] != "p***.example.com" {
		t.Fatalf("redacted=%+v", red)
	}
	if red.PoolUsers[0] == "4walletaddress" || red.PoolUsers[0] == "" {
		t.Fatalf("pool user not masked: %+v", red.PoolUsers)
	}
	bad := []struct {
		name string
		edit func(*MinerTemplate)
	}{
		{"bad id", func(x *MinerTemplate) { x.TemplateID = "bad" }},
		{"empty name", func(x *MinerTemplate) { x.Name = "  " }},
		{"bad kind", func(x *MinerTemplate) { x.MinerKind = "other" }},
		{"bad coin", func(x *MinerTemplate) { x.Coin = "xmr!" }},
		{"bad backend", func(x *MinerTemplate) { x.GPUBackend = "metal" }},
		{"bad threads", func(x *MinerTemplate) { x.Threads = 999 }},
		{"no pools", func(x *MinerTemplate) { x.Pools = nil }},
		{"too many pools", func(x *MinerTemplate) {
			x.Pools = append(x.Pools, x.Pools[0], x.Pools[0])
		}},
		{"bad pool url", func(x *MinerTemplate) { x.Pools[0].URL = "has space" }},
		{"pool url no host", func(x *MinerTemplate) { x.Pools[0].URL = "pool" }},
		{"empty user", func(x *MinerTemplate) { x.Pools[0].User = " " }},
		{"long pass", func(x *MinerTemplate) { x.Pools[0].Pass = strings.Repeat("x", 257) }},
	}
	for _, c := range bad {
		x := sampleTemplate()
		c.edit(&x)
		if err := ValidateMinerTemplate(x); err == nil {
			t.Errorf("case %s: invalid template accepted", c.name)
		}
	}
}

func TestSealedTemplateRoundTrip(t *testing.T) {
	token := testToken()
	tpl := sampleTemplate()
	sealed, err := MarshalTemplateSealed(token, tpl)
	if err != nil {
		t.Fatalf("seal template: %v", err)
	}
	if strings.Contains(sealed, "4walletaddress") || strings.Contains(sealed, "secret") || strings.Contains(sealed, "pool.example.com") {
		t.Fatalf("sealed payload leaks plaintext: %q", sealed)
	}
	got, err := UnmarshalTemplateSealed(token, sealed)
	if err != nil || got.TemplateID != tpl.TemplateID || len(got.Pools) != 2 || got.Pools[0].User != "4walletaddress" {
		t.Fatalf("open template: %+v err=%v", got, err)
	}
	other := append(append([]byte{}, token...), 1)
	if _, err := UnmarshalTemplateSealed(other, sealed); err == nil {
		t.Fatal("wrong token opened template")
	}
	if _, err := MarshalTemplateSealed(token, MinerTemplate{}); err == nil {
		t.Fatal("invalid template sealed")
	}
}

func TestValidateTuningApplyRequest(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	cases := []struct {
		name string
		req  TuningApplyRequest
		ok   bool
	}{
		{"empty", TuningApplyRequest{DeviceID: testDevice}, false},
		{"bad device", TuningApplyRequest{DeviceID: "bad device", PowerLimitWatts: i64(200)}, false},
		{"power ok", TuningApplyRequest{DeviceID: testDevice, PowerLimitWatts: i64(200)}, true},
		{"power low", TuningApplyRequest{DeviceID: testDevice, PowerLimitWatts: i64(49)}, false},
		{"power high", TuningApplyRequest{DeviceID: testDevice, PowerLimitWatts: i64(1201)}, false},
		{"fan auto", TuningApplyRequest{DeviceID: testDevice, FanMode: "auto"}, true},
		{"fan manual", TuningApplyRequest{DeviceID: testDevice, FanMode: "manual", FanPercent: i64(50)}, true},
		{"fan manual low", TuningApplyRequest{DeviceID: testDevice, FanMode: "manual", FanPercent: i64(19)}, false},
		{"fan percent alone", TuningApplyRequest{DeviceID: testDevice, FanPercent: i64(50)}, false},
		{"fan auto percent", TuningApplyRequest{DeviceID: testDevice, FanMode: "auto", FanPercent: i64(50)}, false},
		{"fan bad mode", TuningApplyRequest{DeviceID: testDevice, FanMode: "turbo"}, false},
		{"core ok", TuningApplyRequest{DeviceID: testDevice, CoreOffsetMHz: i64(100)}, true},
		{"core high", TuningApplyRequest{DeviceID: testDevice, CoreOffsetMHz: i64(301)}, false},
		{"mem low", TuningApplyRequest{DeviceID: testDevice, MemOffsetMHz: i64(-1001)}, false},
		{"mem ok", TuningApplyRequest{DeviceID: testDevice, MemOffsetMHz: i64(1500)}, true},
	}
	for _, c := range cases {
		if err := ValidateTuningApplyRequest(c.req); (err == nil) != c.ok {
			t.Errorf("case %s: err=%v want ok=%v", c.name, err, c.ok)
		}
	}
}
