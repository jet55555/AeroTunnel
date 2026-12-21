package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/updater"
	"aerotunnel/internal/web"
)

func TestServerUpdateApplyManagerTransitions(t *testing.T) {
	var m updateApplyManager
	if !m.begin("run-1") {
		t.Fatal("first begin should succeed")
	}
	if m.begin("run-2") {
		t.Fatal("second begin while running must be rejected")
	}
	m.progress("run-1", "下载中")
	st := m.snapshot()
	if !st.Running || st.RunID != "run-1" || st.Message != "下载中" {
		t.Fatalf("unexpected running state: %+v", st)
	}
	m.finish("run-1", false, "自动更新失败（boom）", strings.Repeat("日志行\n", 1000))
	st = m.snapshot()
	if st.Running || st.Success || !strings.Contains(st.Message, "boom") || !strings.Contains(st.Log, "日志行") {
		t.Fatalf("unexpected failed state: %+v", st)
	}
	if len([]rune(st.Log)) > serverUpdateApplyLogLimit+1 {
		t.Fatalf("log was not truncated: %d", len([]rune(st.Log)))
	}
	if !m.begin("run-2") {
		t.Fatal("begin after finish should succeed")
	}
	m.finish("run-2", true, "完成", "done")
	st = m.snapshot()
	if st.Running || !st.Success || st.Message != "完成" || st.Log != "done" {
		t.Fatalf("unexpected success state: %+v", st)
	}
}

func newUpdateApplyTestPanel(t *testing.T, srvURL string) *PanelServer {
	t.Helper()
	return &PanelServer{
		cfg:     &config.ServerConfig{UpdateManifestURL: srvURL},
		logger:  proxy.NewLogBuffer(50),
		updater: newUpdateChecker(),
		version: "1.6.8",
	}
}

func waitServerUpdateApplyStatus(t *testing.T, p *PanelServer) updateApplyState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		p.handleUpdateApplyStatus(rec, httptest.NewRequest(http.MethodGet, "/api/update/apply/status", nil))
		var view struct {
			OK      bool   `json:"ok"`
			RunID   string `json:"run_id"`
			Running bool   `json:"running"`
			Success bool   `json:"success"`
			Message string `json:"message"`
			Log     string `json:"log"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatalf("decode status response: %v", err)
		}
		if !view.OK {
			t.Fatalf("status not ok: %s", rec.Body.String())
		}
		st := updateApplyState{RunID: view.RunID, Running: view.Running, Success: view.Success, Message: view.Message, Log: view.Log}
		if !view.Running {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("update apply did not finish in time")
	return updateApplyState{}
}

func TestServerUpdateApplySuccessAndLogs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"version":"1.6.9","notes_url":"https://example.com/releases/v1.6.9","highlights":["服务端自动更新"]}`)
	}))
	defer srv.Close()
	panel := newUpdateApplyTestPanel(t, srv.URL+"/latest.json")

	var mu sync.Mutex
	var got updater.Options
	panel.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
		mu.Lock()
		got = opts
		mu.Unlock()
		fmt.Fprintln(opts.Out, "fake-download-ok")
		return &updater.Result{
			Updated: true, CurrentVersion: "1.6.8", TargetVersion: "1.6.9",
			Restarted: true, RestartDetail: "已自动重启 systemd 服务: aerotunnel-server.service",
		}, nil
	}

	rec := httptest.NewRecorder()
	panel.handleUpdateApply(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil))
	var started struct {
		OK    bool   `json:"ok"`
		RunID string `json:"run_id"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode apply response: %v", err)
	}
	if !started.OK || started.RunID == "" {
		t.Fatalf("unexpected apply response: %s", rec.Body.String())
	}
	st := waitServerUpdateApplyStatus(t, panel)
	if !st.Success || st.RunID != started.RunID || !strings.Contains(st.Message, "自动更新完成") {
		t.Fatalf("unexpected final state: %+v", st)
	}
	if !strings.Contains(st.Log, "fake-download-ok") {
		t.Fatalf("update log missing output: %q", st.Log)
	}
	mu.Lock()
	defer mu.Unlock()
	if got.Role != updater.RoleServer || got.CurrentVersion != "1.6.8" || got.ManifestURL != srv.URL+"/latest.json" {
		t.Fatalf("unexpected updater options: %+v", got)
	}
}

func TestServerUpdateApplyFailureAndNoRestart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.6.9"}`))
	}))
	defer srv.Close()

	t.Run("download failure", func(t *testing.T) {
		panel := newUpdateApplyTestPanel(t, srv.URL)
		panel.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
			fmt.Fprintln(opts.Out, "network down")
			return nil, errors.New("下载更新包失败: HTTP 500")
		}
		rec := httptest.NewRecorder()
		panel.handleUpdateApply(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil))
		if !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("apply did not start: %s", rec.Body.String())
		}
		st := waitServerUpdateApplyStatus(t, panel)
		if st.Success || !strings.Contains(st.Message, "下载更新包失败") || !strings.Contains(st.Log, "network down") {
			t.Fatalf("unexpected failure state: %+v", st)
		}
	})

	t.Run("restart not completed", func(t *testing.T) {
		panel := newUpdateApplyTestPanel(t, srv.URL)
		panel.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
			return &updater.Result{Updated: true, RestartDetail: "未检测到 systemd 托管服务"}, nil
		}
		rec := httptest.NewRecorder()
		panel.handleUpdateApply(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil))
		if !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("apply did not start: %s", rec.Body.String())
		}
		st := waitServerUpdateApplyStatus(t, panel)
		if st.Success || !strings.Contains(st.Message, "手动重启服务") || !strings.Contains(st.Message, "未检测到 systemd 托管服务") {
			t.Fatalf("unexpected no-restart state: %+v", st)
		}
	})
}

func TestServerAutoUpdateUIAndReadableUpdateModal(t *testing.T) {
	html := string(web.ServerHTML)
	for _, want := range []string{
		`id="srvApplyUpdBtn"`,
		`立即自动更新`,
		`id="srvUpdApplyStatus"`,
		`/api/update/apply`,
		`/api/update/apply/status`,
		`pollServerUpdateApply`,
		`服务端会自动重启`,
		`id="updNotesLink"`,
		`a.btn-sm{`,
		`a.btn-sm:hover,a.btn-sm:visited{`,
		`code{font-family:ui-monospace`,
		`.upd-apply-status.err{`,
		`data/</code> 配置与密钥`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("server update UI missing contract: %s", want)
		}
	}
}

func TestServerUpdateApplyRouteAuthAndDispatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.6.9"}`))
	}))
	defer srv.Close()

	cfg := &config.ServerConfig{UpdateManifestURL: srv.URL}
	cfg.Web.BasePath = "/"
	cfg.Web.JWTSecret = "test-secret"
	cfg.Web.Username = "admin"
	panel := &PanelServer{
		cfg:     cfg,
		logger:  proxy.NewLogBuffer(20),
		updater: newUpdateChecker(),
		version: "1.6.8",
	}
	panel.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
		return &updater.Result{Updated: true, Restarted: true}, nil
	}

	rec := httptest.NewRecorder()
	panel.route(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated apply should be 401, got %d", rec.Code)
	}

	token := atcrypto.SignSession("test-secret", "admin", time.Hour)
	do := func(method, target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		panel.route(rec, req)
		return rec
	}
	rec = do(http.MethodPost, "/api/update/apply")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("authenticated apply failed: %d %s", rec.Code, rec.Body.String())
	}
	st := waitServerUpdateApplyStatus(t, panel)
	if !st.Success {
		t.Fatalf("update did not finish successfully: %+v", st)
	}
	rec = do(http.MethodGet, "/api/update/apply/status")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("status route failed: %d %s", rec.Code, rec.Body.String())
	}
}
