package miner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	avalonTestWebStatic = `NetworkCallback({ "ip":"192.168.8.214", "mask":"255.255.255.0", "gateway":"192.168.8.1", "dns":"192.168.8.1", "dnsbak":"0.0.0.0", "protocal":1, "apssid":"" });`
	avalonTestWebDHCP   = `NetworkCallback({ "ip":"192.168.8.214", "mask":"255.255.255.0", "gateway":"192.168.8.1", "dns":"1.1.1.1", "dnsbak":"8.8.8.8", "protocal":0, "apssid":"" });`
)

func avalonFirmwareAuthToken(challenge, password string) string {
	sum := sha256.Sum256([]byte(password))
	return challenge + hex.EncodeToString(sum[:])[:24]
}

type avalonWebMock struct {
	server  *httptest.Server
	mu      sync.Mutex
	logins  int
	network string
}

func startAvalonWebMock(t *testing.T, username, password, challenge, networkJS string) *avalonWebMock {
	t.Helper()
	mock := &avalonWebMock{network: networkJS}
	validToken := avalonFirmwareAuthToken(challenge, password)
	authenticated := func(r *http.Request) bool {
		c, err := r.Cookie("auth")
		return err == nil && c.Value == validToken
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/get_auth.cgi", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		_, _ = fmt.Fprintf(w, `getAuthCallback ({ "auth":"%s", "code":"ignored", });`, challenge)
	})
	mux.HandleFunc("/login.cgi", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		_ = r.ParseForm()
		mock.mu.Lock()
		mock.logins++
		mock.mu.Unlock()
		if r.Form.Get("username") != username || r.Form.Get("passwd") != validToken || !authenticated(r) {
			http.Error(w, "login rejected", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "auth", Value: validToken, Path: "/"})
		http.Redirect(w, r, "/dashboard.cgi", http.StatusFound)
	})
	mux.HandleFunc("/dashboard.cgi", func(w http.ResponseWriter, r *http.Request) {
		if !authenticated(r) {
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`<html><body>dashboard</body></html>`))
	})
	mux.HandleFunc("/updatenetwork.cgi", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !authenticated(r) {
			http.Error(w, "auth required", http.StatusUnauthorized)
			return
		}
		mock.mu.Lock()
		body := mock.network
		mock.mu.Unlock()
		_, _ = w.Write([]byte(body))
	})
	mock.server = httptest.NewServer(mux)
	t.Cleanup(mock.server.Close)
	return mock
}

func (m *avalonWebMock) loginCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.logins
}

func TestAvalonWebReadback_K230HashLoginAndStaticConfig(t *testing.T) {
	mock := startAvalonWebMock(t, "root", "root", "A1b2C3d4E5", avalonTestWebStatic)
	drv := NewAvalonDriver(time.Second)
	drv.webPort = 0
	drv.webBaseURL = mock.server.URL

	// This is the root/empty rule the config UI persists when left at factory
	// defaults. K230 rejects empty passwords, so readback must skip it and use
	// the next matched factory default root/root.
	creds := []Credential{{Brand: BrandAvalon, Username: "root", Password: ""}}
	cfg := drv.fetchNetworkViaWeb(context.Background(), "192.168.8.214", "AvalonMiner 15xHY", creds)
	if cfg == nil {
		t.Fatal("Avalon K230 hash-login readback returned nil")
	}
	if cfg.Mode != IPModeStatic || cfg.IP != "192.168.8.214" || cfg.Netmask != "255.255.255.0" ||
		cfg.Gateway != "192.168.8.1" || len(cfg.DNS) != 1 || cfg.DNS[0] != "192.168.8.1" {
		t.Fatalf("unexpected K230 Avalon network config: %+v", cfg)
	}
	if got := mock.loginCount(); got != 1 {
		t.Fatalf("login attempts=%d, want exactly 1", got)
	}
}

func TestAvalonWebReadback_DHCPAndCustomCredential(t *testing.T) {
	mock := startAvalonWebMock(t, "root", "custom-pass", "challenge-XYZ", avalonTestWebDHCP)
	drv := NewAvalonDriver(time.Second)
	drv.webPort = 0
	drv.webBaseURL = mock.server.URL
	creds := []Credential{
		{Brand: BrandAvalon, Username: "root", Password: "custom-pass"},
		{Brand: BrandAvalon, Username: "root", Password: "root"},
	}
	cfg := drv.fetchNetworkViaWeb(context.Background(), "192.168.8.214", "AvalonMiner 1566HA-512", creds)
	if cfg == nil {
		t.Fatal("Avalon custom-password DHCP readback returned nil")
	}
	if cfg.Mode != IPModeDHCP || cfg.IP != "192.168.8.214" || cfg.Gateway != "192.168.8.1" ||
		len(cfg.DNS) != 2 || cfg.DNS[0] != "1.1.1.1" || cfg.DNS[1] != "8.8.8.8" {
		t.Fatalf("unexpected Avalon DHCP config: %+v", cfg)
	}
}

func TestAvalonWebReadCredential_SkipsSavedEmptyAndSelectsWildcard(t *testing.T) {
	matched := MatchCredentialsForMiner([]Credential{
		{Brand: BrandAvalon, Username: "root", Password: ""},
		{Brand: "*", Username: "root", Password: "wildcard-secret"},
	}, BrandAvalon, "AvalonMiner 15xHY", "192.168.8.214")
	got, ok := avalonWebReadCredential(matched)
	if !ok || got.Username != "root" || got.Password != "wildcard-secret" {
		t.Fatalf("readback credential=%+v ok=%v, want matching wildcard root credential", got, ok)
	}
}

func TestAvalonNetworkCallbackMapping(t *testing.T) {
	tests := []struct {
		name     string
		payload  avalonNetworkCallback
		wantNil  bool
		wantMode string
		wantDNS  []string
		wantMask string
		wantGW   string
	}{
		{
			name: "static_dedup_dns_and_zero_bak",
			payload: avalonNetworkCallback{
				IP: "192.168.8.214", Mask: "255.255.240.0", Gateway: "192.168.8.1",
				DNS: "8.8.8.8", DNSBak: "8.8.8.8", Protocal: 1,
			},
			wantMode: IPModeStatic, wantDNS: []string{"8.8.8.8"}, wantMask: "255.255.240.0", wantGW: "192.168.8.1",
		},
		{
			name: "dhcp_with_two_dns",
			payload: avalonNetworkCallback{
				IP: "192.168.8.50", Mask: "255.255.255.0", Gateway: "192.168.8.1",
				DNS: "192.168.8.1", DNSBak: "9.9.9.9", Protocal: 0,
			},
			wantMode: IPModeDHCP, wantDNS: []string{"192.168.8.1", "9.9.9.9"}, wantMask: "255.255.255.0", wantGW: "192.168.8.1",
		},
		{
			name:     "unknown_mode_keeps_values",
			payload:  avalonNetworkCallback{IP: "192.168.8.77", Mask: "255.255.255.0", Gateway: "192.168.8.1", Protocal: 9},
			wantMode: "", wantMask: "255.255.255.0", wantGW: "192.168.8.1",
		},
		{name: "missing_ip_is_not_a_config", payload: avalonNetworkCallback{Protocal: 1}, wantNil: true},
		{name: "zero_ip_is_not_a_config", payload: avalonNetworkCallback{IP: "0.0.0.0", Protocal: 0}, wantNil: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.payload.networkConfig()
			if tc.wantNil {
				if got != nil {
					t.Fatalf("networkConfig=%+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatal("networkConfig returned nil")
			}
			if got.Mode != tc.wantMode || got.Netmask != tc.wantMask || got.Gateway != tc.wantGW || strings.Join(got.DNS, ",") != strings.Join(tc.wantDNS, ",") {
				t.Fatalf("networkConfig=%+v, want mode=%q dns=%v mask=%q gw=%q", got, tc.wantMode, tc.wantDNS, tc.wantMask, tc.wantGW)
			}
		})
	}
	if got := string(normalizeAvalonCallbackJSON([]byte(`{"a":"1", "b":[1,2,],}`))); got != `{"a":"1", "b":[1,2]}` {
		t.Fatalf("normalizeAvalonCallbackJSON=%q", got)
	}
}

func TestAvalonFetchStats_AttachesWebNetworkReadback(t *testing.T) {
	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"PROD":"AvalonMiner 15xHY","MODEL":"15xHY","HWTYPE":"KM1v1_X4_HY","LVERSION":"25070402_a664a0f","MAC":"00e04c2d68c0"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"GHS 5s":100000.0,"GHS av":99000.0,"Elapsed":3600,"Accepted":10,"Rejected":0}]}`)
		case "estats":
			return []byte(`{"STATS":[{"MM ID0":"VER[15xHY-25070402_a664a0f] TMax[70] TAvg[65]"}]}`)
		case "pools":
			return []byte(`{"POOLS":[{"URL":"stratum+tcp://pool:3333","User":"wallet.214","Status":"Alive"}]}`)
		default:
			return []byte(`{"STATUS":[{"STATUS":"E"}]}`)
		}
	})
	defer stopCG()

	mock := startAvalonWebMock(t, "root", "root", "C0FFEE", avalonTestWebStatic)
	drv := NewAvalonDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.webPort = 0
	drv.webBaseURL = mock.server.URL

	snap, err := drv.FetchStats(context.Background(), ip, nil)
	if err != nil || snap == nil {
		t.Fatalf("FetchStats: snap=%+v err=%v", snap, err)
	}
	if snap.Firmware != "25070402_a664a0f" || snap.HashrateGHS != 100000 {
		t.Fatalf("4028 telemetry not preserved: %+v", snap)
	}
	if snap.Network == nil || snap.Network.Mode != IPModeStatic || snap.Network.IP != "192.168.8.214" || snap.Network.Gateway != "192.168.8.1" {
		t.Fatalf("K230 web network readback was not attached: %+v", snap.Network)
	}
	if mock.loginCount() != 1 {
		t.Fatalf("login attempts=%d, want 1", mock.loginCount())
	}
}

func TestAvalonFetchStats_WebReadbackFailureKeepsTelemetry(t *testing.T) {
	ip, cgPort, stopCG := startMockTCPServer(t, func(req []byte) []byte {
		var m map[string]string
		_ = json.Unmarshal(req, &m)
		switch m["command"] {
		case "version":
			return []byte(`{"VERSION":[{"PROD":"AvalonMiner 15xHY","LVERSION":"25070402_a664a0f"}]}`)
		case "summary":
			return []byte(`{"SUMMARY":[{"GHS 5s":100000.0}]}`)
		default:
			return []byte(`{"POOLS":[],"STATS":[{}]}`)
		}
	})
	defer stopCG()

	mock := startAvalonWebMock(t, "root", "root", "C0FFEE", avalonTestWebStatic)
	drv := NewAvalonDriver(2 * time.Second)
	drv.cg.Port = cgPort
	drv.webPort = 0
	drv.webBaseURL = mock.server.URL
	wrong := []Credential{{Brand: BrandAvalon, Username: "root", Password: "definitely-wrong"}}
	snap, err := drv.FetchStats(context.Background(), ip, wrong)
	if err != nil || snap == nil {
		t.Fatalf("telemetry must survive web auth failure: snap=%+v err=%v", snap, err)
	}
	if snap.Network != nil {
		t.Fatalf("wrong password must not yield network readback: %+v", snap.Network)
	}
	if mock.loginCount() != 1 {
		t.Fatalf("wrong custom password caused %d login attempts, want exactly 1", mock.loginCount())
	}
}
