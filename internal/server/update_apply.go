package server

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/updater"
)

const serverUpdateApplyLogLimit = 3200

// updateApplyState is the transient progress of a UI-triggered server update.
// A successful update restarts the service, so the new process starts with an
// empty state; clients then treat the empty/changed run_id as "restarted".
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
		Message:   "正在检查最新版本并下载更新包…",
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

func (m *updateApplyManager) finish(runID string, success bool, message, rawLog string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.RunID != runID || !m.state.Running {
		return
	}
	m.state.Running = false
	m.state.Success = success
	m.state.Message = message
	m.state.Log = trimServerUpdateApplyLog(rawLog)
	m.state.FinishedAt = time.Now().UnixMilli()
}

func trimServerUpdateApplyLog(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > serverUpdateApplyLogLimit {
		text = "…" + string(runes[len(runes)-serverUpdateApplyLogLimit:])
	}
	return text
}

func (p *PanelServer) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	res := p.checkUpdate(r.Context(), true)
	if !res.OK {
		message := "检查更新失败"
		if res.Disabled {
			message = "已禁用更新检查或未配置更新清单地址"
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
	if !p.updateApply.begin(runID) {
		current := p.updateApply.snapshot()
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "已有更新任务正在运行，请稍候。", "running": true, "run_id": current.RunID})
		return
	}

	p.cfg.RLock()
	manifestURL := strings.TrimSpace(p.cfg.UpdateManifestURL)
	p.cfg.RUnlock()
	opts := updater.Options{
		Role:           updater.RoleServer,
		CurrentVersion: p.version,
		ManifestURL:    manifestURL,
	}
	if p.logger != nil {
		p.logger.Info("update", "用户从界面触发服务端自动更新: v%s → v%s", res.CurrentVersion, res.LatestVersion)
	}
	go p.runServerUpdateApply(runID, opts)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"running": true,
		"run_id":  runID,
		"message": "服务端自动更新已启动",
	})
}

func (p *PanelServer) runServerUpdateApply(runID string, opts updater.Options) {
	var buf bytes.Buffer
	opts.Out = &buf
	p.updateApply.progress(runID, "正在检查最新版本并下载更新包…")

	run := p.updateRun
	if run == nil {
		run = updater.Run
	}
	result, err := run(context.Background(), opts)

	success := err == nil
	message := "服务端自动更新完成，正在重启服务并等待新版本就绪…"
	switch {
	case err != nil:
		message = "自动更新失败（" + err.Error() + "）。请查看下方日志摘要，或改用下方命令行方式。"
	case result != nil && !result.Updated:
		message = "当前已是最新版本，无需更新。"
	case result != nil && !result.Restarted:
		success = false
		detail := strings.TrimSpace(result.RestartDetail)
		if detail == "" {
			detail = "未检测到 systemd 托管服务"
		}
		message = "新版本程序文件已替换，但服务自动重启未完成：" + detail + "。请手动重启服务后生效。"
	}
	p.updateApply.finish(runID, success, message, buf.String())

	if p.logger != nil {
		if err != nil {
			p.logger.Warn("update", "界面自动更新失败: %v", err)
		} else if success {
			p.logger.Info("update", "界面自动更新完成")
		} else {
			p.logger.Warn("update", "界面自动更新未完成自动重启，请手动处理")
		}
	}
}

func (p *PanelServer) handleUpdateApplyStatus(w http.ResponseWriter, _ *http.Request) {
	st := p.updateApply.snapshot()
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
