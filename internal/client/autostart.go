package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type autoStartStatus struct {
	OK             bool   `json:"ok"`
	Supported      bool   `json:"supported"`
	Enabled        bool   `json:"enabled"`
	TaskExists     bool   `json:"task_exists"`
	MatchesCurrent bool   `json:"matches_current"`
	TaskName       string `json:"task_name,omitempty"`
	TaskExe        string `json:"task_exe,omitempty"`
	CurrentExe     string `json:"current_exe,omitempty"`
	Message        string `json:"message,omitempty"`
	Error          string `json:"error,omitempty"`
}

type autoStartManager struct {
	mu sync.Mutex
}

func autoStartUnsupported() autoStartStatus {
	return autoStartStatus{
		OK:        true,
		Supported: false,
		Error:     "当前系统不支持 Windows 开机自启设置；Linux 请使用 systemd 等方式。",
	}
}

func (wc *WebConsole) handleAutoStartStatus(w http.ResponseWriter, _ *http.Request) {
	wc.autoStart.mu.Lock()
	defer wc.autoStart.mu.Unlock()
	writeJSON(w, http.StatusOK, wc.runAutoStartScript("status"))
}

func (wc *WebConsole) handleAutoStartSet(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "windows" {
		writeJSON(w, http.StatusOK, autoStartUnsupported())
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Enabled == nil {
		writeJSON(w, http.StatusOK, autoStartStatus{OK: false, Supported: true, Error: "请求参数无效：缺少 enabled。"})
		return
	}
	action := "disable"
	if *req.Enabled {
		action = "enable"
	}
	wc.autoStart.mu.Lock()
	defer wc.autoStart.mu.Unlock()
	res := wc.runAutoStartScript(action)
	if res.OK {
		if res.Message == "" {
			if *req.Enabled {
				res.Message = "已开启开机自启"
			} else {
				res.Message = "已关闭开机自启"
			}
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (wc *WebConsole) runAutoStartScript(action string) autoStartStatus {
	if runtime.GOOS != "windows" {
		return autoStartUnsupported()
	}
	dir := wc.clientInstallDir()
	currentExe := ""
	if dir != "" {
		currentExe = filepath.Join(dir, "aerotunnel-client.exe")
	}
	fail := func(message string) autoStartStatus {
		return autoStartStatus{OK: false, Supported: true, CurrentExe: currentExe, Error: message}
	}
	if dir == "" {
		return fail("无法定位客户端安装目录")
	}
	script := filepath.Join(dir, "autostart-client.ps1")
	if fi, err := os.Stat(script); err != nil || fi.IsDir() {
		// Older installs upgraded in place only replace the exe. Fall back to the
		// embedded copy so the new settings panel works without a fresh zip.
		tmpScript, tmpErr := os.CreateTemp("", "aerotunnel-autostart-*.ps1")
		if tmpErr != nil {
			return fail("准备开机自启脚本失败: " + tmpErr.Error())
		}
		script = tmpScript.Name()
		if _, writeErr := tmpScript.Write(embeddedAutoStartScript); writeErr != nil {
			_ = tmpScript.Close()
			_ = os.Remove(script)
			return fail("写入开机自启脚本失败: " + writeErr.Error())
		}
		_ = tmpScript.Close()
		defer os.Remove(script)
	}
	outFile, err := os.CreateTemp("", "aerotunnel-autostart-*.json")
	if err != nil {
		return fail("创建临时文件失败: " + err.Error())
	}
	outPath := outFile.Name()
	_ = outFile.Close()
	_ = os.Remove(outPath)
	defer os.Remove(outPath)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	args := []string{
		"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script,
		"-Action", action, "-InstallDir", dir, "-OutputFile", outPath,
	}
	cmd := exec.CommandContext(ctx, "powershell.exe", args...)
	cmd.Dir = dir
	hideCommandWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	raw, readErr := os.ReadFile(outPath)
	var res autoStartStatus
	if readErr == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &res)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return fail("等待管理员授权或操作超时（120 秒），请重试。")
	}
	if runErr != nil {
		if res.Error != "" {
			res.OK = false
			res.Supported = true
			if res.CurrentExe == "" {
				res.CurrentExe = currentExe
			}
			return res
		}
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = runErr.Error()
		}
		return fail("开机自启操作失败: " + clipText(detail, 600))
	}
	if readErr != nil || len(raw) == 0 {
		return fail("开机自启脚本未返回结果，请重试。")
	}
	res.Supported = true
	if !res.OK {
		if res.Error == "" {
			res.Error = "开机自启脚本执行失败"
		}
		return res
	}
	if res.CurrentExe == "" {
		res.CurrentExe = currentExe
	}
	return res
}

func clipText(s string, limit int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}
