package miner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkerIPMismatch(t *testing.T) {
	tests := []struct {
		user, ip string
		wantSfx  string
		wantMism bool
	}{
		{"wallet.45", "192.168.2.45", "45", false},
		{"wallet.2x45", "192.168.2.45", "2x45", false},
		{"wallet.192.168.2.45", "192.168.2.45", "192.168.2.45", false},
		{"wallet.192x168x2x45", "192.168.2.45", "192x168x2x45", false},
		{"wallet.02X045", "192.168.2.45", "02X045", false},
		{"wallet.46", "192.168.2.45", "46", true},
		{"wallet.3x45", "192.168.2.45", "3x45", true},
		{"wallet.rack01_m45", "192.168.2.45", "rack01_m45", true},
		{"wallet.45", "not-an-ip", "45", false},
		{"", "192.168.2.45", "", false},
		{"onlyworker", "192.168.2.45", "onlyworker", true},
	}
	for _, tc := range tests {
		t.Run(tc.user+"@"+tc.ip, func(t *testing.T) {
			sfx, mismatch := WorkerIPMismatch(tc.user, tc.ip)
			if sfx != tc.wantSfx || mismatch != tc.wantMism {
				t.Fatalf("suffix=%q mismatch=%v, want suffix=%q mismatch=%v", sfx, mismatch, tc.wantSfx, tc.wantMism)
			}
		})
	}
}

func TestNetworkCapabilitiesAndValidation(t *testing.T) {
	validStatic := NetworkConfig{
		Mode: IPModeStatic, IP: "192.168.2.50", Netmask: "255.255.255.0",
		Gateway: "192.168.2.1", DNS: []string{"192.168.2.1"}, Hostname: "miner-50",
	}
	wantCaps := map[string]NetworkCapabilities{
		BrandAntminer:   {Read: true, StaticIP: true, DHCP: true, Hostname: true, DNSMax: 1},
		BrandWhatsMiner: {Read: true, StaticIP: true, DHCP: true, Hostname: true, DNSMax: 2, AutoReboot: true},
		BrandAvalon:     {Read: false, StaticIP: true, DHCP: true, DNSMax: 2, DNSOnDHCP: true, RebootRequired: true},
		BrandIceRiver:   {Read: true},
		BrandGeneric:    {},
	}
	for brand, want := range wantCaps {
		if got := NetworkCapabilitiesForBrand(brand); got != want {
			t.Fatalf("%s capabilities=%+v, want %+v", brand, got, want)
		}
	}

	tests := []struct {
		name    string
		brand   string
		mutate  func(*NetworkConfig)
		wantErr bool
	}{
		{"antminer_static_valid", BrandAntminer, func(c *NetworkConfig) {}, false},
		{"whatsminer_static_two_dns", BrandWhatsMiner, func(c *NetworkConfig) { c.DNS = []string{"1.1.1.1", "8.8.8.8"} }, false},
		{"avalon_static_no_hostname", BrandAvalon, func(c *NetworkConfig) { c.Hostname = ""; c.DNS = []string{"1.1.1.1", "8.8.8.8"} }, false},
		{"antminer_second_dns_rejected", BrandAntminer, func(c *NetworkConfig) { c.DNS = []string{"1.1.1.1", "8.8.8.8"} }, true},
		{"generic_unsupported", BrandGeneric, func(c *NetworkConfig) {}, true},
		{"mode_missing", BrandAntminer, func(c *NetworkConfig) { c.Mode = "" }, true},
		{"invalid_ip", BrandAntminer, func(c *NetworkConfig) { c.IP = "192.168.2.999" }, true},
		{"network_address", BrandAntminer, func(c *NetworkConfig) { c.IP = "192.168.2.0"; c.Gateway = "192.168.2.1" }, true},
		{"broadcast_address", BrandAntminer, func(c *NetworkConfig) { c.IP = "192.168.2.255" }, true},
		{"invalid_mask", BrandAntminer, func(c *NetworkConfig) { c.Netmask = "255.0.255.0" }, true},
		{"gateway_outside_subnet", BrandAntminer, func(c *NetworkConfig) { c.Gateway = "192.168.3.1" }, true},
		{"gateway_equals_ip", BrandAntminer, func(c *NetworkConfig) { c.Gateway = c.IP }, true},
		{"dns_missing", BrandAntminer, func(c *NetworkConfig) { c.DNS = nil }, true},
		{"dns_invalid", BrandAntminer, func(c *NetworkConfig) { c.DNS = []string{"not-dns"} }, true},
		{"avalon_hostname_rejected", BrandAvalon, func(c *NetworkConfig) { c.Hostname = "avalon" }, true},
		{"antminer_dhcp_with_host", BrandAntminer, func(c *NetworkConfig) { *c = NetworkConfig{Mode: IPModeDHCP, Hostname: "ant-2"} }, false},
		{"antminer_dhcp_with_dns_rejected", BrandAntminer, func(c *NetworkConfig) { *c = NetworkConfig{Mode: IPModeDHCP, DNS: []string{"1.1.1.1"}} }, true},
		{"avalon_dhcp_with_dns", BrandAvalon, func(c *NetworkConfig) { *c = NetworkConfig{Mode: IPModeDHCP, DNS: []string{"1.1.1.1", "8.8.8.8"}} }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validStatic
			cfg.DNS = append([]string(nil), validStatic.DNS...)
			tc.mutate(&cfg)
			err := ValidateNetworkConfig(cfg, tc.brand)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}

	if got := NormalizeDNSList([]string{"1.1.1.1, 8.8.8.8; 1.1.1.1"}); len(got) != 2 || got[0] != "1.1.1.1" || got[1] != "8.8.8.8" {
		t.Fatalf("NormalizeDNSList=%v", got)
	}
}

type fakeNetworkDriver struct {
	brand     string
	caps      NetworkCapabilities
	mu        sync.Mutex
	setCalls  int
	gotCfg    NetworkConfig
	gotIP     string
	setErr    error
	reboots   []string
	rebootErr error
}

func (f *fakeNetworkDriver) Brand() string { return f.brand }
func (f *fakeNetworkDriver) Detect(context.Context, string, []Credential) (bool, *MinerSnapshot, error) {
	return false, nil, nil
}
func (f *fakeNetworkDriver) FetchStats(context.Context, string, []Credential) (*MinerSnapshot, error) {
	return nil, errors.New("not used")
}
func (f *fakeNetworkDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return nil
}
func (f *fakeNetworkDriver) Reboot(_ context.Context, ip string, _ []Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reboots = append(f.reboots, ip)
	return f.rebootErr
}
func (f *fakeNetworkDriver) Blink(context.Context, string, bool, []Credential) error { return nil }
func (f *fakeNetworkDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return nil
}
func (f *fakeNetworkDriver) NetworkCapabilities() NetworkCapabilities { return f.caps }
func (f *fakeNetworkDriver) SetNetworkConfig(_ context.Context, ip string, cfg NetworkConfig, _ []Credential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setCalls++
	f.gotIP = ip
	f.gotCfg = cfg
	return f.setErr
}

func TestManagerSetMinerNetwork(t *testing.T) {
	validStatic := NetworkConfig{
		Mode: IPModeStatic, IP: "192.168.2.60", Netmask: "255.255.255.0",
		Gateway: "192.168.2.1", DNS: []string{"1.1.1.1", "8.8.8.8"}, Hostname: "rack-60",
	}
	newManager := func(brand string, drv *fakeNetworkDriver) *Manager {
		return &Manager{
			cfg:       NormalizeFleetConfig(FleetConfig{Enabled: false}),
			logger:    noopLogger{},
			miners:    map[string]MinerSnapshot{"192.168.2.50": {IP: "192.168.2.50", Brand: brand}},
			driverMap: map[string]Driver{brand: drv},
		}
	}

	t.Run("antminer_static_success", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandAntminer, caps: NetworkCapabilitiesForBrand(BrandAntminer)}
		m := newManager(BrandAntminer, drv)
		cfg := validStatic
		cfg.DNS = []string{"1.1.1.1"}
		msg, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", cfg)
		if err != nil || !strings.Contains(msg, "网络配置已下发") {
			t.Fatalf("msg=%q err=%v", msg, err)
		}
		if drv.setCalls != 1 || drv.gotIP != "192.168.2.50" || drv.gotCfg.Mode != IPModeStatic || drv.gotCfg.IP != cfg.IP {
			t.Fatalf("driver call=%d got=%+v", drv.setCalls, drv.gotCfg)
		}
		if len(drv.reboots) != 0 {
			t.Fatalf("antminer should not require manager reboot: %v", drv.reboots)
		}
	})

	t.Run("avalon_requires_auto_reboot", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandAvalon, caps: NetworkCapabilitiesForBrand(BrandAvalon)}
		m := newManager(BrandAvalon, drv)
		cfg := validStatic
		cfg.Hostname = ""
		msg, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", cfg)
		if err != nil || !strings.Contains(msg, "已请求矿机重启") {
			t.Fatalf("msg=%q err=%v", msg, err)
		}
		if len(drv.reboots) != 1 || !strings.Contains(drv.reboots[0], "192.168.2.50") {
			t.Fatalf("reboots=%v", drv.reboots)
		}
	})

	t.Run("reboot_response_failure_keeps_apply_success", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandAvalon, caps: NetworkCapabilitiesForBrand(BrandAvalon), rebootErr: errors.New("connection reset")}
		m := newManager(BrandAvalon, drv)
		cfg := validStatic
		cfg.Hostname = ""
		msg, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", cfg)
		if err != nil || !strings.Contains(msg, "手动重启") {
			t.Fatalf("msg=%q err=%v", msg, err)
		}
	})

	t.Run("generic_rejected_before_driver", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandGeneric, caps: NetworkCapabilitiesForBrand(BrandGeneric)}
		m := newManager(BrandGeneric, drv)
		if _, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", validStatic); err == nil {
			t.Fatal("expected unsupported error")
		}
		if drv.setCalls != 0 {
			t.Fatalf("driver should not be called, calls=%d", drv.setCalls)
		}
	})

	t.Run("validation_error_not_sent", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandAntminer, caps: NetworkCapabilitiesForBrand(BrandAntminer)}
		m := newManager(BrandAntminer, drv)
		cfg := validStatic
		cfg.DNS = []string{"1.1.1.1", "8.8.8.8"}
		if _, err := m.SetMinerNetwork(context.Background(), "192.168.2.50", cfg); err == nil {
			t.Fatal("expected DNS-max validation error")
		}
		if drv.setCalls != 0 {
			t.Fatalf("invalid config reached driver: %d", drv.setCalls)
		}
	})

	t.Run("unknown_miner", func(t *testing.T) {
		drv := &fakeNetworkDriver{brand: BrandAntminer, caps: NetworkCapabilitiesForBrand(BrandAntminer)}
		m := newManager(BrandAntminer, drv)
		if _, err := m.SetMinerNetwork(context.Background(), "192.168.2.99", validStatic); err == nil || !strings.Contains(err.Error(), "未找到") {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestManagerAnnotatesWorkerSuffixAndSummary(t *testing.T) {
	m := &Manager{
		miners: map[string]MinerSnapshot{
			"192.168.2.45": {IP: "192.168.2.45", Brand: BrandWhatsMiner, Status: StatusOnline, Pools: []PoolEntry{{User: "wallet.2x45"}}},
			"192.168.2.46": {IP: "192.168.2.46", Brand: BrandAntminer, Status: StatusOnline, Pools: []PoolEntry{{User: "wallet.2x45"}}},
			"192.168.2.47": {IP: "192.168.2.47", Brand: BrandAvalon, Status: StatusOnline},
		},
	}
	snap := m.Snapshot()
	if snap.Summary.WorkerIPMismatchCount != 1 {
		t.Fatalf("mismatch count=%d, want 1", snap.Summary.WorkerIPMismatchCount)
	}
	byIP := map[string]MinerSnapshot{}
	for _, mn := range snap.Miners {
		byIP[mn.IP] = mn
	}
	if byIP["192.168.2.45"].WorkerSuffix != "2x45" || byIP["192.168.2.45"].WorkerIPMismatch {
		t.Fatalf("matched record annotated incorrectly: %+v", byIP["192.168.2.45"])
	}
	if byIP["192.168.2.46"].WorkerSuffix != "2x45" || !byIP["192.168.2.46"].WorkerIPMismatch {
		t.Fatalf("mismatched record not flagged: %+v", byIP["192.168.2.46"])
	}
	if byIP["192.168.2.47"].WorkerIPMismatch {
		t.Fatalf("unknown suffix flagged: %+v", byIP["192.168.2.47"])
	}
	caps := snap.NetworkCapabilities
	if !caps[BrandAntminer].Read || caps[BrandAvalon].Read || !caps[BrandAvalon].StaticIP || caps[BrandGeneric].StaticIP {
		t.Fatalf("unexpected network capability snapshot: %+v", caps)
	}
}

func TestAntminerDriver_NetworkInfoAndConfig(t *testing.T) {
	const realm = "antMiner Configuration"
	const nonce = "networknonce123"
	var mu sync.Mutex
	var posts []map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifyDigestAuth(r, realm, nonce, "root", "root") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/cgi-bin/get_system_info.cgi":
			_, _ = w.Write([]byte(`{"minertype":"Antminer S21","macaddr":"11:22:33:44:55:66"}`))
		case "/cgi-bin/get_network_info.cgi":
			_, _ = w.Write([]byte(`{"nettype":"Static","netdevice":"eth0","macaddr":"11:22:33:44:55:66","ipaddress":"192.168.2.77","netmask":"255.255.255.0","conf_nettype":"Static","conf_hostname":"ant-s21","conf_ipaddress":"192.168.2.77","conf_netmask":"255.255.255.0","conf_gateway":"192.168.2.1","conf_dnsservers":"1.1.1.1"}`))
		case "/cgi-bin/set_network_conf.cgi":
			body, _ := io.ReadAll(r.Body)
			var obj map[string]any
			if err := json.Unmarshal(body, &obj); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			posts = append(posts, obj)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"stats":"success","code":"N000","msg":"OK!"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())

	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "summary":
			return []byte(`{"SUMMARY":[{"GHS 5s":201500.0,"GHS av":200000.0,"Elapsed":7200}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://old:3333","User":"wallet.2x77","Status":"Alive"}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stopCG()

	drv := NewAntminerDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.httpPort = port
	ctx := context.Background()
	snap, err := drv.FetchStats(ctx, ip, nil)
	if err != nil {
		t.Fatalf("FetchStats: %v", err)
	}
	if snap.Network == nil || snap.Network.Mode != IPModeStatic || snap.Network.IP != "192.168.2.77" ||
		snap.Network.Netmask != "255.255.255.0" || snap.Network.Gateway != "192.168.2.1" ||
		len(snap.Network.DNS) != 1 || snap.Network.DNS[0] != "1.1.1.1" || snap.Network.Hostname != "ant-s21" {
		t.Fatalf("antminer network parsed wrong: %+v", snap.Network)
	}

	staticCfg := NetworkConfig{Mode: IPModeStatic, IP: "192.168.2.88", Netmask: "255.255.255.0", Gateway: "192.168.2.1", DNS: []string{"8.8.8.8"}}
	if err := drv.SetNetworkConfig(ctx, ip, staticCfg, nil); err != nil {
		t.Fatalf("SetNetworkConfig static: %v", err)
	}
	if err := drv.SetNetworkConfig(ctx, ip, NetworkConfig{Mode: IPModeDHCP, Hostname: "ant-dhcp"}, nil); err != nil {
		t.Fatalf("SetNetworkConfig dhcp: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(posts) != 2 {
		t.Fatalf("posts=%d, want 2", len(posts))
	}
	p0 := posts[0]
	if p0["ipPro"] != float64(2) || p0["ipAddress"] != "192.168.2.88" || p0["ipSub"] != "255.255.255.0" ||
		p0["ipGateway"] != "192.168.2.1" || p0["ipDns"] != "8.8.8.8" || p0["ipHost"] != "ant-s21" {
		t.Fatalf("static payload=%+v", p0)
	}
	p1 := posts[1]
	if p1["ipPro"] != float64(1) || p1["ipHost"] != "ant-dhcp" {
		t.Fatalf("dhcp payload=%+v", p1)
	}
	if _, has := p1["ipAddress"]; has {
		t.Fatalf("DHCP payload should not include static fields: %+v", p1)
	}
}

func TestAvalonDriver_NetworkConfigStaticAndLegacyFallback(t *testing.T) {
	var mu sync.Mutex
	var params []string
	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		if m["command"] != "ascset" {
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
		mu.Lock()
		params = append(params, m["parameter"])
		mu.Unlock()
		if strings.HasPrefix(m["parameter"], "0,ip,static,") {
			return []byte(`{"STATUS":[{"STATUS":"E","Msg":"unsupported ip syntax"}]}`)
		}
		return []byte(`{"STATUS":[{"STATUS":"S","Msg":"ASC 0 set OK"}]}`)
	})
	defer stopCG()
	drv := NewAvalonDriver(2 * time.Second)
	drv.cg.Port = cgPort
	cfg := NetworkConfig{Mode: IPModeStatic, IP: "192.168.2.90", Netmask: "255.255.255.0", Gateway: "192.168.2.1", DNS: []string{"1.1.1.1", "8.8.8.8"}}
	if err := drv.SetNetworkConfig(context.Background(), ip, cfg, nil); err != nil {
		t.Fatalf("SetNetworkConfig: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(params) != 3 ||
		params[0] != "0,ip,static,192.168.2.90,255.255.255.0,192.168.2.1" ||
		params[1] != "0,ip,s,192.168.2.90,255.255.255.0,192.168.2.1" ||
		params[2] != "0,dns,1.1.1.1,8.8.8.8" {
		t.Fatalf("unexpected ascset sequence: %+v", params)
	}
}
