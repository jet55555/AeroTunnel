package client

import (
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
