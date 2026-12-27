package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/proxy"
	"aerotunnel/internal/updater"
)

func TestUpdateApplyManagerTransitions(t *testing.T) {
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
	m.finish("run-1", errors.New("boom"), strings.Repeat("日志行\n", 1000))
	st = m.snapshot()
	if st.Running || st.Success || !strings.Contains(st.Message, "boom") || !strings.Contains(st.Log, "日志行") {
		t.Fatalf("unexpected failed state: %+v", st)
	}
	if len([]rune(st.Log)) > updateApplyLogLimit+1 {
		t.Fatalf("log was not truncated: %d", len([]rune(st.Log)))
	}
	if !m.begin("run-2") {
		t.Fatal("begin after finish should succeed")
	}
	m.finish("run-2", nil, "done")
	st = m.snapshot()
	if st.Running || !st.Success || st.Message == "" || st.Log != "done" {
		t.Fatalf("unexpected success state: %+v", st)
	}
}

func TestHandleUpdateApplyRunsPackagedScriptOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("one-click update launches the Windows PowerShell update script")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"1.0.10","assets":{"windows-client-amd64":{"url":"https://example.com/a.zip","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	script := "Write-Output 'fake-update-started'\nStart-Sleep -Milliseconds 120\nexit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "update-client.ps1"), []byte(script), 0o600); err != nil {
		t.Fatalf("write fake update script: %v", err)
	}
	wc := &WebConsole{
		cfg:        &config.ClientConfig{UpdateManifestURL: srv.URL},
		logger:     proxy.NewLogBuffer(50),
		version:    "1.0.9",
		updater:    newUpdateChecker(),
		installDir: dir,
	}

	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status=%d body=%s", rec.Code, rec.Body.String())
	}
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

	deadline := time.Now().Add(30 * time.Second)
	var st updateApplyState
	for time.Now().Before(deadline) {
		rec = httptest.NewRecorder()
		wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/update/apply/status", nil))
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
		if view.RunID != started.RunID {
			t.Fatalf("run_id changed: %q -> %q", started.RunID, view.RunID)
		}
		st = updateApplyState{RunID: view.RunID, Running: view.Running, Success: view.Success, Message: view.Message, Log: view.Log}
		if !view.Running {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st.Running {
		t.Fatalf("update script did not finish in time: %+v", st)
	}
	if !st.Success || !strings.Contains(st.Log, "fake-update-started") {
		t.Fatalf("unexpected final apply state: %+v", st)
	}
}

func TestHandleUpdateApplyRejectsMissingScriptOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-only helper check")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.0.10"}`))
	}))
	defer srv.Close()
	wc := &WebConsole{
		cfg:        &config.ClientConfig{UpdateManifestURL: srv.URL},
		logger:     proxy.NewLogBuffer(50),
		version:    "1.0.9",
		updater:    newUpdateChecker(),
		installDir: t.TempDir(),
	}
	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil))
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if res.OK || !strings.Contains(res.Error, "未找到更新脚本") {
		t.Fatalf("expected missing script error, got %s", rec.Body.String())
	}
}

func waitClientUpdateApply(t *testing.T, wc *WebConsole) struct {
	OK      bool   `json:"ok"`
	RunID   string `json:"run_id"`
	Running bool   `json:"running"`
	Success bool   `json:"success"`
	Message string `json:"message"`
	Log     string `json:"log"`
} {
	t.Helper()
	type statusView = struct {
		OK      bool   `json:"ok"`
		RunID   string `json:"run_id"`
		Running bool   `json:"running"`
		Success bool   `json:"success"`
		Message string `json:"message"`
		Log     string `json:"log"`
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rec := httptest.NewRecorder()
		wc.handleUpdateApplyStatus(rec, httptest.NewRequest(http.MethodGet, "/api/update/apply/status", nil))
		var view statusView
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatalf("decode status response: %v", err)
		}
		if !view.Running {
			return view
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("update apply did not finish in time")
	return statusView{}
}

// TestHandleUpdateApplyNonWindowsRunsUpdater verifies the Linux/OpenWrt UI
// one-click path does not require update-client.ps1 and instead calls the
// in-process updater with the client role and the configured manifest URL.
func TestHandleUpdateApplyNonWindowsRunsUpdater(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"1.0.10","assets":{"linux-client":{"url":"https://example.com/a.zip","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}`))
	}))
	defer srv.Close()
	wc := &WebConsole{
		cfg:        &config.ClientConfig{UpdateManifestURL: srv.URL},
		logger:     proxy.NewLogBuffer(50),
		version:    "1.0.9",
		updater:    newUpdateChecker(),
		installDir: t.TempDir(), // no PowerShell script present on Linux packages
	}
	var got updater.Options
	wc.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
		got = opts
		_, _ = opts.Out.Write([]byte("fake-updater-download-ok\n"))
		return &updater.Result{
			Updated: true, CurrentVersion: "1.0.9", TargetVersion: "1.0.10",
			Restarted: true, RestartDetail: "已自动重启 systemd 服务: aerotunnel-client.service",
		}, nil
	}

	rec := httptest.NewRecorder()
	wc.handleUpdateApplyForOS(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil), "linux")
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
	st := waitClientUpdateApply(t, wc)
	if !st.OK || st.Running || !st.Success || st.RunID != started.RunID {
		t.Fatalf("unexpected final state: %+v", st)
	}
	if !strings.Contains(st.Message, "自动更新完成") || !strings.Contains(st.Log, "fake-updater-download-ok") {
		t.Fatalf("unexpected message/log: %+v", st)
	}
	if got.Role != updater.RoleClient || got.CurrentVersion != "1.0.9" || got.ManifestURL != srv.URL {
		t.Fatalf("unexpected updater options: %+v", got)
	}
}

func TestHandleUpdateApplyNonWindowsFailureAndNoRestart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.0.10"}`))
	}))
	defer srv.Close()

	newConsole := func(t *testing.T) *WebConsole {
		return &WebConsole{
			cfg:        &config.ClientConfig{UpdateManifestURL: srv.URL},
			logger:     proxy.NewLogBuffer(50),
			version:    "1.0.9",
			updater:    newUpdateChecker(),
			installDir: t.TempDir(),
		}
	}

	t.Run("download failure", func(t *testing.T) {
		wc := newConsole(t)
		wc.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
			_, _ = opts.Out.Write([]byte("network down\n"))
			return nil, errors.New("下载新版本失败: HTTP 500")
		}
		rec := httptest.NewRecorder()
		wc.handleUpdateApplyForOS(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil), "linux")
		if !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("apply did not start: %s", rec.Body.String())
		}
		st := waitClientUpdateApply(t, wc)
		if st.Success || !strings.Contains(st.Message, "下载新版本失败") || !strings.Contains(st.Log, "network down") {
			t.Fatalf("unexpected failure state: %+v", st)
		}
	})

	t.Run("restart not completed", func(t *testing.T) {
		wc := newConsole(t)
		wc.updateRun = func(ctx context.Context, opts updater.Options) (*updater.Result, error) {
			_, _ = opts.Out.Write([]byte("replaced binary\n"))
			return &updater.Result{Updated: true, RestartDetail: "未检测到 systemd / OpenWrt 托管服务"}, nil
		}
		rec := httptest.NewRecorder()
		wc.handleUpdateApplyForOS(rec, httptest.NewRequest(http.MethodPost, "/api/update/apply", nil), "linux")
		if !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("apply did not start: %s", rec.Body.String())
		}
		st := waitClientUpdateApply(t, wc)
		if st.Success || !strings.Contains(st.Message, "新版本程序文件已替换") || !strings.Contains(st.Message, "手动重启客户端") || !strings.Contains(st.Message, "未检测到 systemd / OpenWrt 托管服务") {
			t.Fatalf("unexpected no-restart state: %+v", st)
		}
	})
}
