package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"aerotunnel/internal/config"
	"aerotunnel/internal/proxy"
)

func TestServerCheckUpdateCachesAndBuildsCommands(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"version":"1.0.14","notes_url":"https://example.com/releases/v1.0.14","highlights":["显示本次更新内容"]}`)
	}))
	defer srv.Close()

	cfg := &config.ServerConfig{UpdateManifestURL: srv.URL + "/latest.json"}
	panel := &PanelServer{
		cfg:     cfg,
		logger:  proxy.NewLogBuffer(50),
		updater: newUpdateChecker(),
		version: "1.0.13",
	}

	first := panel.checkUpdate(context.Background(), false)
	if !first.OK || !first.UpdateAvailable || first.LatestVersion != "1.0.14" {
		t.Fatalf("unexpected first result: %+v", first)
	}
	if !strings.Contains(first.UpdateCommand, "./aerotunnel-server -update") {
		t.Fatalf("missing CLI update command: %q", first.UpdateCommand)
	}
	if !strings.Contains(first.RemoteCommand, "update.sh") {
		t.Fatalf("missing remote script command: %q", first.RemoteCommand)
	}
	if len(first.Highlights) != 1 || first.Highlights[0] != "显示本次更新内容" {
		t.Fatalf("missing update highlights: %+v", first.Highlights)
	}

	second := panel.checkUpdate(context.Background(), false)
	if !second.Cached {
		t.Fatalf("expected cached result, got %+v", second)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("expected 1 upstream hit, got %d", got)
	}

	_ = panel.checkUpdate(context.Background(), true)
	if got := atomic.LoadInt32(&hits); got != 2 {
		t.Fatalf("expected forced check to refresh, got %d", got)
	}
}

func TestServerCheckUpdateDisabled(t *testing.T) {
	cfg := &config.ServerConfig{UpdateCheckDisabled: true}
	panel := &PanelServer{cfg: cfg, version: "1.0.13", updater: newUpdateChecker()}
	res := panel.checkUpdate(context.Background(), true)
	if res.OK || !res.Disabled {
		t.Fatalf("expected disabled result, got %+v", res)
	}
}
