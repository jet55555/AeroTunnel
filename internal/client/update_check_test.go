package client

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/proxy"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.9", "1.0.9", 0},
		{"1.0.10", "1.0.9", 1},
		{"v1.0.9", "1.0.8", 1},
		{"1.0.9", "1.1.0", -1},
		{"1.0.9-beta", "1.0.9", 0},
		{"2.0", "1.9.9", 1},
		{"", "1.0.0", -1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Fatalf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestFetchUpdateManifest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"version":"1.0.10",
			"published_at":"2026-12-18T00:00:00Z",
			"notes_url":"https://example.com/releases/v1.0.10",
			"highlights":[" 更新提示更及时 ","显示本次更新内容",""],
			"assets":{
				"windows-client-amd64":{"url":"https://example.com/a.zip","sha256":"ABC"},
				"evil":{"url":"javascript:alert(1)","sha256":"x"}
			}
		}`)
	}))
	defer srv.Close()

	res := fetchUpdateManifest(context.Background(), srv.URL+"/latest.json", "1.0.9")
	if !res.OK || !res.UpdateAvailable {
		t.Fatalf("expected update available, got %+v", res)
	}
	if res.LatestVersion != "1.0.10" || res.NotesURL != "https://example.com/releases/v1.0.10" {
		t.Fatalf("unexpected fields: %+v", res)
	}
	if len(res.Highlights) != 2 || res.Highlights[0] != "更新提示更及时" || res.Highlights[1] != "显示本次更新内容" {
		t.Fatalf("unexpected highlights: %+v", res.Highlights)
	}
	if len(res.Assets) != 1 || res.Assets["windows-client-amd64"].SHA256 != "abc" {
		t.Fatalf("unsafe asset was not filtered: %+v", res.Assets)
	}
	if _, ok := res.Assets["evil"]; ok {
		t.Fatal("javascript asset URL should be filtered out")
	}
}

func TestFetchUpdateManifestErrors(t *testing.T) {
	badStatus := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer badStatus.Close()
	if res := fetchUpdateManifest(context.Background(), badStatus.URL, "1.0.9"); res.OK || res.Error == "" {
		t.Fatalf("expected error for HTTP 500, got %+v", res)
	}

	badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `not-json`)
	}))
	defer badJSON.Close()
	if res := fetchUpdateManifest(context.Background(), badJSON.URL, "1.0.9"); res.OK || res.Error == "" {
		t.Fatalf("expected error for invalid JSON, got %+v", res)
	}

	if res := fetchUpdateManifest(context.Background(), "file:///tmp/latest.json", "1.0.9"); res.OK {
		t.Fatalf("expected error for non-http URL, got %+v", res)
	}
}

func TestCheckUpdateCachesAndForces(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		fmt.Fprint(w, `{"version":"1.0.9","notes_url":"https://example.com/v1.0.9"}`)
	}))
	defer srv.Close()

	cfg := &config.ClientConfig{UpdateManifestURL: srv.URL}
	wc := &WebConsole{cfg: cfg, logger: proxy.NewLogBuffer(50), version: "1.0.9", updater: newUpdateChecker()}

	first := wc.checkUpdate(context.Background(), false)
	if !first.OK || first.UpdateAvailable {
		t.Fatalf("unexpected first result: %+v", first)
	}
	second := wc.checkUpdate(context.Background(), false)
	if !second.Cached {
		t.Fatalf("expected cached result, got %+v", second)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected 1 upstream request, got %d", got)
	}
	wc.updater.last = time.Now().Add(-updateCurrentTTL - time.Second)
	third := wc.checkUpdate(context.Background(), false)
	if third.Cached {
		t.Fatalf("expected stale up-to-date cache to refresh, got %+v", third)
	}
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("expected stale cache refresh to hit upstream, got %d", got)
	}
	_ = wc.checkUpdate(context.Background(), true)
	if got := atomic.LoadInt32(&hits); got != 3 {
		t.Fatalf("expected forced refresh to hit upstream, got %d", got)
	}
}

func TestCheckUpdateAvailableUsesLongCache(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		fmt.Fprint(w, `{"version":"1.0.10","highlights":["更新提示修复"]}`)
	}))
	defer srv.Close()

	cfg := &config.ClientConfig{UpdateManifestURL: srv.URL}
	wc := &WebConsole{cfg: cfg, logger: proxy.NewLogBuffer(50), version: "1.0.9", updater: newUpdateChecker()}
	first := wc.checkUpdate(context.Background(), false)
	if !first.OK || !first.UpdateAvailable || len(first.Highlights) != 1 {
		t.Fatalf("unexpected first result: %+v", first)
	}
	wc.updater.last = time.Now().Add(-2 * time.Hour)
	second := wc.checkUpdate(context.Background(), false)
	if !second.Cached || !second.UpdateAvailable {
		t.Fatalf("expected available update to stay cached, got %+v", second)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected 1 upstream request, got %d", got)
	}
}

func TestCheckUpdateDisabled(t *testing.T) {
	cfg := &config.ClientConfig{UpdateCheckDisabled: true}
	wc := &WebConsole{cfg: cfg, version: "1.0.9", updater: newUpdateChecker()}
	res := wc.checkUpdate(context.Background(), true)
	if res.OK || !res.Disabled {
		t.Fatalf("expected disabled result, got %+v", res)
	}
}
