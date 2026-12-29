package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdaterDNSDefaultsToAliDNS(t *testing.T) {
	t.Setenv("AEROTUNNEL_DNS", "")
	got := updaterDNSServers()
	if len(got) != 2 || got[0] != "223.5.5.5:53" || got[1] != "223.6.6.6:53" {
		t.Fatalf("default updater DNS = %v, want AliDNS 223.5.5.5/223.6.6.6", got)
	}
	t.Setenv("AEROTUNNEL_DNS", "system")
	if got := updaterDNSServers(); got != nil {
		t.Fatalf("AEROTUNNEL_DNS=system should disable custom DNS, got %v", got)
	}
	t.Setenv("AEROTUNNEL_DNS", "223.5.5.5, 119.29.29.29:53")
	if got := updaterDNSServers(); len(got) != 2 || got[0] != "223.5.5.5:53" || got[1] != "119.29.29.29:53" {
		t.Fatalf("custom DNS parse = %v", got)
	}
}

func TestUpdateSourcesDefaultChain(t *testing.T) {
	t.Setenv("AEROTUNNEL_MIRRORS", "")
	t.Setenv("AEROTUNNEL_VPS_MANIFEST", "")
	sources := UpdateSources(DefaultManifestURL, "")
	if len(sources) < 3 {
		t.Fatalf("expected direct + mirrors + fallback sources, got %+v", sources)
	}
	if sources[0].Name != "direct" || sources[0].ManifestURL != DefaultManifestURL {
		t.Fatalf("first source should be direct GitHub manifest, got %+v", sources[0])
	}
	hasMirror, hasFallback := false, false
	for _, s := range sources {
		if strings.HasPrefix(s.Name, "mirror:") && s.ProxyPrefix != "" && !s.Fallback {
			hasMirror = true
		}
		if s.Fallback && strings.Contains(s.ManifestURL, "45.197.150.11/aerotunnel/") {
			hasFallback = true
		}
	}
	if !hasMirror || !hasFallback {
		t.Fatalf("default chain missing mirrors or VPS fallback: %+v", sources)
	}
	last := sources[len(sources)-1]
	if !last.Fallback {
		t.Fatalf("VPS fallback must be the last source, got %+v", last)
	}

	custom := UpdateSources("https://example.com/custom/latest.json", "")
	if len(custom) != 1 || custom[0].ManifestURL != "https://example.com/custom/latest.json" {
		t.Fatalf("custom manifest should stay deterministic, got %+v", custom)
	}

	explicit := UpdateSources(DefaultManifestURL, "https://mirror.example.com")
	if len(explicit) < 2 || explicit[0].ProxyPrefix != "https://mirror.example.com" || !strings.HasPrefix(explicit[0].Name, "proxy:") {
		t.Fatalf("explicit proxy source missing: %+v", explicit)
	}
}

func TestUpdateSourcesTestChannelIsolation(t *testing.T) {
	oldManifest, oldFallback, oldMirrors := DefaultManifestURL, DefaultFallbackManifestURL, DefaultPublicMirrors
	t.Cleanup(func() {
		DefaultManifestURL = oldManifest
		DefaultFallbackManifestURL = oldFallback
		DefaultPublicMirrors = oldMirrors
	})
	DefaultManifestURL = "https://45.197.150.11/aerotunnel/test/latest.json"
	DefaultFallbackManifestURL = "http://45.197.150.11/aerotunnel/test/latest-http.json"
	DefaultPublicMirrors = "off"
	t.Setenv("AEROTUNNEL_MIRRORS", "")
	t.Setenv("AEROTUNNEL_VPS_MANIFEST", "")

	if got := mirrorPrefixes(); len(got) != 0 {
		t.Fatalf("test channel must disable public mirrors, got %v", got)
	}
	fb := fallbackManifestURLs()
	if len(fb) != 1 || fb[0] != "http://45.197.150.11/aerotunnel/test/latest-http.json" {
		t.Fatalf("test channel fallback = %v", fb)
	}

	sources := UpdateSources(DefaultManifestURL, "")
	if len(sources) != 2 {
		t.Fatalf("test channel should expose only HTTPS test + HTTP test fallback, got %+v", sources)
	}
	if sources[0].Name != "direct" || sources[0].ManifestURL != "https://45.197.150.11/aerotunnel/test/latest.json" {
		t.Fatalf("unexpected test channel primary: %+v", sources[0])
	}
	if sources[1].Name != "vps-fallback" || !sources[1].Fallback || sources[1].ManifestURL != "http://45.197.150.11/aerotunnel/test/latest-http.json" {
		t.Fatalf("unexpected test channel fallback: %+v", sources[1])
	}
	for _, s := range sources {
		lower := strings.ToLower(s.ManifestURL)
		if strings.Contains(lower, "github") || strings.Contains(lower, "gh-proxy") || strings.Contains(lower, "ghfast") || strings.Contains(lower, "ghproxy") ||
			lower == "https://45.197.150.11/aerotunnel/latest.json" || lower == "http://45.197.150.11/aerotunnel/latest-http.json" {
			t.Fatalf("test channel leaked production source: %+v", s)
		}
	}
}

func TestFetchManifestAutoTestChannelUsesTestFallback(t *testing.T) {
	oldManifest, oldFallback, oldMirrors := DefaultManifestURL, DefaultFallbackManifestURL, DefaultPublicMirrors
	t.Cleanup(func() {
		DefaultManifestURL = oldManifest
		DefaultFallbackManifestURL = oldFallback
		DefaultPublicMirrors = oldMirrors
	})
	vps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Manifest{Version: "2.0.4"})
	}))
	defer vps.Close()
	DefaultManifestURL = "http://127.0.0.1:1/test/latest.json"
	DefaultFallbackManifestURL = vps.URL + "/test/latest-http.json"
	DefaultPublicMirrors = "off"
	t.Setenv("AEROTUNNEL_MIRRORS", "")
	t.Setenv("AEROTUNNEL_VPS_MANIFEST", "")

	res := FetchManifestAuto(context.Background(), DefaultManifestURL, "2.0.3", "AeroTunnel-Test")
	if !res.OK || !res.UpdateAvailable || res.LatestVersion != "2.0.4" {
		t.Fatalf("test channel fallback failed: %+v", res)
	}
	if res.Source != "vps-fallback" {
		t.Fatalf("source = %q, want vps-fallback", res.Source)
	}
}

func TestFetchManifestAutoFallsBackToMirror(t *testing.T) {
	oldDefault := DefaultManifestURL
	DefaultManifestURL = "http://127.0.0.1:1/latest.json"
	t.Cleanup(func() { DefaultManifestURL = oldDefault })
	t.Setenv("AEROTUNNEL_VPS_MANIFEST", "off")

	sha := strings.Repeat("a", 64)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/m/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Manifest{
			Version: "1.0.10",
			Assets: map[string]Asset{
				"linux-client": {URL: "http://mirror.example/linux-client.zip", SHA256: sha},
			},
		})
	}))
	defer mirror.Close()
	t.Setenv("AEROTUNNEL_MIRRORS", mirror.URL+"/m/")

	res := FetchManifestAuto(context.Background(), DefaultManifestURL, "1.0.9", "AeroTunnel-Test")
	if !res.OK || !res.UpdateAvailable || res.LatestVersion != "1.0.10" {
		t.Fatalf("mirror fallback failed: %+v", res)
	}
	if !strings.HasPrefix(res.Source, "mirror:") {
		t.Fatalf("expected mirror source, got %q", res.Source)
	}
}

func TestFetchManifestAutoFallsBackToVPS(t *testing.T) {
	oldDefault := DefaultManifestURL
	DefaultManifestURL = "http://127.0.0.1:1/latest.json"
	t.Cleanup(func() { DefaultManifestURL = oldDefault })
	t.Setenv("AEROTUNNEL_MIRRORS", "off")

	vps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Manifest{Version: "1.0.20"})
	}))
	defer vps.Close()
	t.Setenv("AEROTUNNEL_VPS_MANIFEST", vps.URL+"/latest.json")

	res := FetchManifestAuto(context.Background(), DefaultManifestURL, "1.0.0", "AeroTunnel-Test")
	if !res.OK || !res.UpdateAvailable || res.LatestVersion != "1.0.20" {
		t.Fatalf("VPS fallback failed: %+v", res)
	}
	if res.Source != "vps-fallback" {
		t.Fatalf("source = %q, want vps-fallback", res.Source)
	}
}

func TestFetchManifestResolvesRelativeAssetURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/latest.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"1.0.10","assets":{"linux-client":{"url":"/files/linux-client.zip","sha256":"` + strings.Repeat("b", 64) + `"}}}`))
	}))
	defer srv.Close()
	res := FetchManifestWithClient(context.Background(), nil, srv.URL+"/releases/latest.json", "1.0.9", "AeroTunnel-Test")
	if !res.OK {
		t.Fatalf("manifest fetch failed: %+v", res)
	}
	want := srv.URL + "/files/linux-client.zip"
	if got := res.Assets["linux-client"].URL; got != want {
		t.Fatalf("relative asset URL resolved to %q, want %q", got, want)
	}
}

func TestRunFallsBackToNextSourceOnAssetFailure(t *testing.T) {
	oldDefault := DefaultManifestURL
	t.Cleanup(func() { DefaultManifestURL = oldDefault })
	t.Setenv("AEROTUNNEL_MIRRORS", "off")

	oldBin := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("old-server-v1.0.12")...)
	newBin := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("new-server-v1.0.13")...)
	zipBytes := makeTestZip(t, map[string][]byte{
		"AeroTunnel-Server-Linux/aerotunnel-server-linux-amd64": newBin,
	})
	zipHash := sha256Hex(zipBytes)

	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "1.0.13",
				Assets: map[string]Asset{
					"server-linux": {URL: "http://127.0.0.1:1/broken.zip", SHA256: zipHash},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer live.Close()
	DefaultManifestURL = live.URL + "/latest.json"

	vps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "1.0.13",
				Assets: map[string]Asset{
					"server-linux": {URL: "", SHA256: zipHash},
				},
			})
		case "/good.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer vps.Close()
	// Point the VPS asset at its own good package URL by rewriting via a second
	// manifest handler so the test exercises the fallback download end-to-end.
	vpsManifest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest.json" {
			_ = json.NewEncoder(w).Encode(Manifest{
				Version: "1.0.13",
				Assets: map[string]Asset{
					"server-linux": {URL: vps.URL + "/good.zip", SHA256: zipHash},
				},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer vpsManifest.Close()
	t.Setenv("AEROTUNNEL_VPS_MANIFEST", vpsManifest.URL+"/latest.json")

	dir := t.TempDir()
	target := filepath.Join(dir, "aerotunnel-server")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	res, err := Run(context.Background(), Options{
		Role:           RoleServer,
		CurrentVersion: "1.0.12",
		ManifestURL:    DefaultManifestURL,
		TargetPath:     target,
		GOOS:           "linux",
		GOARCH:         "amd64",
		NoRestart:      true,
		Out:            &logBuf,
	})
	if err != nil {
		t.Fatalf("Run fallback failed: %v\nlog: %s", err, logBuf.String())
	}
	if !res.Updated || res.TargetVersion != "1.0.13" {
		t.Fatalf("unexpected result: %+v", res)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, newBin) {
		t.Fatalf("target not replaced from fallback source: err=%v got=%q", err, got)
	}
	if !strings.Contains(logBuf.String(), "vps-fallback") {
		t.Fatalf("log should mention vps-fallback source: %s", logBuf.String())
	}
}
