package client

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const updateApplyLogLimit = 3200

// updateApplyState is the in-memory progress of a UI-triggered update script.
// It is intentionally transient: a successful update restarts this process,
// and the fresh process starts with an empty state.
type updateApplyState struct {
	RunID      string `json:"run_id,omitempty"`
	Running    bool   `json:"running"`
	Success    bool   `json:"success"`
	Message    string `json:"message,omitempty"`
	Log        string `json:"log,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	FinishedAt int64  `json:"finished_at,omitempty"`
}

type updateApplyManager struct {
	mu    sync.Mutex
	state updateApplyState
}

func (m *updateApplyManager) snapshot() updateApplyState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state
}

func (m *updateApplyManager) begin(runID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Running {
		return false
	}
	m.state = updateApplyState{
		RunID:     runID,
		Running:   true,
		Message:   "正在启动更新脚本…",
		StartedAt: time.Now().UnixMilli(),
	}
	return true
}

func (m *updateApplyManager) progress(runID, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.RunID == runID && m.state.Running {
		m.state.Message = message
	}
}

func (m *updateApplyManager) finish(runID string, err error, rawLog string) {
	logText := trimUpdateApplyLog(rawLog)
	message := "自动更新脚本已完成，正在等待客户端重启…"
	success := err == nil
	if err != nil {
		message = "自动更新失败（" + describeUpdateApplyError(err) + "）。请查看下方日志摘要，或改用下方命令行方式。"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.RunID != runID || !m.state.Running {
		return
	}
	m.state.Running = false
	m.state.Success = success
	m.state.Message = message
	m.state.Log = logText
	m.state.FinishedAt = time.Now().UnixMilli()
}

func describeUpdateApplyError(err error) string {
	if err == nil {
		return ""
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return fmt.Sprintf("更新脚本退出码 %d", exitErr.ExitCode())
	}
	return err.Error()
}

func trimUpdateApplyLog(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > updateApplyLogLimit {
		text = "…" + string(runes[len(runes)-updateApplyLogLimit:])
	}
	return text
}

func (wc *WebConsole) clientInstallDir() string {
	if dir := strings.TrimSpace(wc.installDir); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Dir(exe)
}

func (wc *WebConsole) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "windows" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "界面一键自动更新当前仅支持 Windows 客户端；请使用下方命令行更新。"})
		return
	}
	dir := wc.clientInstallDir()
	script := filepath.Join(dir, "update-client.ps1")
	if dir == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "无法定位客户端安装目录"})
		return
	}
	if fi, err := os.Stat(script); err != nil || fi.IsDir() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "未找到更新脚本 update-client.ps1，请使用新版完整客户端包或下方命令行方式更新。"})
		return
	}

	// Confirm the update before spawning the script so a blocked GitHub connection
	// returns a clear error in the UI instead of opening a doomed helper process.
	res := wc.checkUpdate(r.Context(), true)
	if !res.OK {
		message := "检查更新失败"
		if res.Disabled {
			message = "已禁用更新检查"
		} else if res.Error != "" {
			message += ": " + res.Error
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": message})
		return
	}
	if !res.UpdateAvailable {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "当前已是最新版本 v" + res.CurrentVersion + "，无需更新。"})
		return
	}

	runID := fmt.Sprintf("upd-%d", time.Now().UnixNano())
	if !wc.updateApply.begin(runID) {
		current := wc.updateApply.snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "已有更新任务正在运行，请稍候。", "running": true, "run_id": current.RunID})
		return
	}

	args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script, "-InstallDir", dir}
	wc.cfg.RLock()
	manifestURL := strings.TrimSpace(wc.cfg.UpdateManifestURL)
	wc.cfg.RUnlock()
	if manifestURL != "" {
		args = append(args, "-UpdateUrl", manifestURL)
	}

	cmd := exec.Command("powershell.exe", args...)
	cmd.Dir = dir
	hideCommandWindow(cmd)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		message := "启动更新脚本失败: " + err.Error()
		wc.updateApply.finish(runID, err, output.String())
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": message, "run_id": runID})
		return
	}
	wc.updateApply.progress(runID, "更新脚本已启动，正在检查最新版本并下载…")
	if wc.logger != nil {
		wc.logger.Info("update", "用户从界面触发自动更新: v%s → v%s", res.CurrentVersion, res.LatestVersion)
	}

	go func() {
		err := cmd.Wait()
		wc.updateApply.finish(runID, err, output.String())
		if err != nil && wc.logger != nil {
			wc.logger.Warn("update", "界面自动更新脚本失败: %v", err)
		}
	}()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "running": true, "run_id": runID, "message": "更新脚本已启动"})
}

func (wc *WebConsole) handleUpdateApplyStatus(w http.ResponseWriter, _ *http.Request) {
	st := wc.updateApply.snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"run_id":      st.RunID,
		"running":     st.Running,
		"success":     st.Success,
		"message":     st.Message,
		"log":         st.Log,
		"started_at":  st.StartedAt,
		"finished_at": st.FinishedAt,
	})
}
