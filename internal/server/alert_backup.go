package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
)

// ServerBackupSnapshot represents a portable full-node commercial backup (tunnel PSK, rules, fee presets, alert config).
type ServerBackupSnapshot struct {
	ExportedAt string                    `json:"exported_at"`
	Version    string                    `json:"version"`
	Tunnel     config.TunnelServerConfig `json:"tunnel"`
	Alert      config.AlertConfig        `json:"alert"`
	FeePresets []config.FeePreset        `json:"fee_presets"`
	Rules      []config.ForwardRule      `json:"rules"`
}

func (p *PanelServer) handleExportBackup(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	snap := ServerBackupSnapshot{
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Version:    p.version,
		Tunnel:     p.cfg.Tunnel,
		Alert:      p.cfg.Alert,
		FeePresets: append([]config.FeePreset(nil), p.cfg.FeePresets...),
		Rules:      append([]config.ForwardRule(nil), p.cfg.Rules...),
	}
	p.cfg.RUnlock()

	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	fname := fmt.Sprintf("aerotunnel-backup-%s.json", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (p *PanelServer) handleImportBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Content) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "备份内容不能为空"})
		return
	}
	var snap ServerBackupSnapshot
	if err := json.Unmarshal([]byte(req.Content), &snap); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "备份 JSON 格式无效: " + err.Error()})
		return
	}
	if snap.Tunnel.Port == 0 && len(snap.Rules) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "未识别到有效的整机备份字段"})
		return
	}

	// Validate rules & prevent duplicate ports or collision with Web/Tunnel ports
	p.cfg.RLock()
	webPort := p.cfg.Web.Port
	curTunnel := p.cfg.Tunnel
	p.cfg.RUnlock()

	tunCfg := snap.Tunnel
	if tunCfg.Port == 0 {
		tunCfg = curTunnel
	}
	if tunCfg.Port == webPort {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("备份中的隧道端口 %d 与当前管理后台端口冲突", tunCfg.Port)})
		return
	}
	if tunCfg.Bind == "" {
		tunCfg.Bind = "0.0.0.0"
	}
	if strings.TrimSpace(tunCfg.PSK) == "" {
		tunCfg.PSK = curTunnel.PSK
	}
	if tunCfg.Cipher != "aes-128-gcm" {
		tunCfg.Cipher = "aes-256-gcm"
	}
	if tunCfg.Transport != "tls" {
		tunCfg.Transport = "tcp"
	}
	if tunCfg.CompressLevel <= 0 || tunCfg.CompressLevel > 9 {
		tunCfg.CompressLevel = 6
	}

	seenPorts := make(map[uint16]bool, len(snap.Rules))
	cleanRules := make([]config.ForwardRule, 0, len(snap.Rules))
	for _, rl := range snap.Rules {
		rl.Mode = config.NormalizeRuleMode(rl.Mode)
		if rl.ListenPort == 0 || rl.ListenPort == webPort || rl.ListenPort == tunCfg.Port {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("规则 [%s] 端口 %d 无效或与后台/隧道端口冲突", rl.Name, rl.ListenPort)})
			return
		}
		if seenPorts[rl.ListenPort] {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("备份中存在重复监听端口 %d", rl.ListenPort)})
			return
		}
		if _, _, _, err := config.ParseUpstream(rl.PrimaryUpstream, rl.PrimaryTLS); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("规则 [%s] 主矿池地址无效: %v", rl.Name, err)})
			return
		}
		seenPorts[rl.ListenPort] = true
		if strings.TrimSpace(rl.ID) == "" {
			rl.ID = "r-" + atcrypto.GenerateRandomHex(4)
		}
		cleanRules = append(cleanRules, rl)
	}

	p.cfg.Lock()
	p.cfg.Tunnel = tunCfg
	p.cfg.Rules = cleanRules
	if len(snap.FeePresets) > 0 {
		p.cfg.FeePresets = snap.FeePresets
	}
	if snap.Alert.WebhookURL != "" || snap.Alert.Enabled {
		p.cfg.Alert = snap.Alert
	}
	p.cfg.Unlock()

	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}

	p.manager.SyncRules()
	tunErr := p.tunnel.Restart()
	p.logger.Info("admin", "已从整机备份恢复配置并热重载: 规则=%d 条, 隧道端口=%d", len(cleanRules), tunCfg.Port)

	resp := map[string]any{
		"ok":         tunErr == nil,
		"rules":      len(cleanRules),
		"node_token": p.buildNodeToken(r),
	}
	if tunErr != nil {
		resp["error"] = "配置已恢复，但重启隧道端口失败: " + tunErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (p *PanelServer) handleGetAlert(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	ac := p.cfg.Alert
	p.cfg.RUnlock()
	if ac.MinActiveConns <= 0 {
		ac.MinActiveConns = 1
	}
	if ac.CooldownMin <= 0 {
		ac.CooldownMin = 15
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alert": ac})
}

func (p *PanelServer) handleSaveAlert(w http.ResponseWriter, r *http.Request) {
	var req config.AlertConfig
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "参数解析失败"})
		return
	}
	req.WebhookURL = strings.TrimSpace(req.WebhookURL)
	if req.Enabled && req.WebhookURL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "启用告警时请填写 Webhook 地址"})
		return
	}
	if req.FaultNotify && !req.Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "启用矿场故障通知时需同时开启告警总开关并填写 Webhook 地址"})
		return
	}
	if req.WebhookURL != "" && !strings.HasPrefix(req.WebhookURL, "https://") && !strings.HasPrefix(req.WebhookURL, "http://") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Webhook 地址需以 https:// 或 http:// 开头"})
		return
	}
	if req.MinActiveConns <= 0 {
		req.MinActiveConns = 1
	}
	if req.CooldownMin <= 0 {
		req.CooldownMin = 15
	}

	p.cfg.Lock()
	p.cfg.Alert = req
	p.cfg.Unlock()
	if err := p.cfg.Save(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	p.logger.Info("alert", "运维告警配置已更新 (enabled=%v, fault_notify=%v, min_conns=%d)", req.Enabled, req.FaultNotify, req.MinActiveConns)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "alert": req})
}

func (p *PanelServer) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		WebhookURL string `json:"webhook_url"`
	}
	_ = decodeJSON(r, &req)
	url := strings.TrimSpace(req.WebhookURL)
	if url == "" {
		p.cfg.RLock()
		url = strings.TrimSpace(p.cfg.Alert.WebhookURL)
		p.cfg.RUnlock()
	}
	if url == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请先填写 Webhook 地址"})
		return
	}
	p.cfg.RLock()
	title := p.cfg.Tunnel.Title
	p.cfg.RUnlock()
	if title == "" {
		title = "AeroTunnel"
	}

	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	msg := fmt.Sprintf("节点名称: %s\n当前在线连接: %d\n测试时间: %s\n状态: 告警通道连通正常",
		title, p.manager.Metrics().ActiveConns, time.Now().Format("2006-01-02 15:04:05"))
	if err := SendWebhookAlert(ctx, url, "【AeroTunnel 告警测试】", msg); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	p.logger.Info("alert", "已成功发送测试告警通知")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// SendWebhookAlert dispatches an alert message compatible with WeCom, DingTalk, Feishu/Lark, Telegram, Slack/Discord, and generic JSON webhooks.
func SendWebhookAlert(ctx context.Context, webhookURL, title, body string) error {
	fullText := title + "\n" + body
	lower := strings.ToLower(webhookURL)

	var payload map[string]any
	switch {
	case strings.Contains(lower, "qyapi.weixin.qq.com"), strings.Contains(lower, "oapi.dingtalk.com"):
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": fullText},
		}
	case strings.Contains(lower, "open.feishu.cn"), strings.Contains(lower, "open.larksuite.com"):
		payload = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": fullText},
		}
	case strings.Contains(lower, "api.telegram.org/bot"):
		payload = map[string]any{
			"text": fullText,
		}
	default:
		payload = map[string]any{
			"title":     title,
			"text":      fullText,
			"content":   fullText,
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("Webhook HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// StartAlertMonitorLoop runs background operational health checks (miner offline drop & upstream failover alerts).
func (p *PanelServer) StartAlertMonitorLoop(stopCh <-chan struct{}) {
	go func() {
		tk := time.NewTicker(15 * time.Second)
		defer tk.Stop()

		var hadHealthyOnline bool
		var lowConnsStreak int
		var inOfflineAlertState bool
		var lastAlertAt time.Time
		var prevFailovers int64

		for {
			select {
			case <-stopCh:
				return
			case <-tk.C:
				p.cfg.RLock()
				ac := p.cfg.Alert
				nodeTitle := p.cfg.Tunnel.Title
				p.cfg.RUnlock()

				if !ac.Enabled || strings.TrimSpace(ac.WebhookURL) == "" {
					continue
				}
				minConns := ac.MinActiveConns
				if minConns <= 0 {
					minConns = 1
				}
				cooldown := time.Duration(ac.CooldownMin) * time.Minute
				if cooldown <= 0 {
					cooldown = 15 * time.Minute
				}

				active := int(p.manager.Metrics().ActiveConns)
				if active >= minConns {
					hadHealthyOnline = true
					lowConnsStreak = 0
					if inOfflineAlertState {
						inOfflineAlertState = false
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						msg := fmt.Sprintf("节点: %s\n当前在线连接: %d 台（已恢复至阈值 %d 台以上）\n时间: %s",
							nodeTitle, active, minConns, time.Now().Format("2006-01-02 15:04:05"))
						_ = SendWebhookAlert(ctx, ac.WebhookURL, "【AeroTunnel 恢复通知】矿机连接已恢复", msg)
						cancel()
						p.logger.Info("alert", "在线连接已恢复 (%d >= %d)，已发送恢复通知", active, minConns)
					}
				} else if hadHealthyOnline {
					lowConnsStreak++
					if lowConnsStreak >= 3 && time.Since(lastAlertAt) >= cooldown {
						inOfflineAlertState = true
						lastAlertAt = time.Now()
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						msg := fmt.Sprintf("节点: %s\n当前在线连接: %d 台（持续低于告警阈值 %d 台）\n时间: %s\n请检查矿场网络、本地客户端或上游矿池连通状态。",
							nodeTitle, active, minConns, time.Now().Format("2006-01-02 15:04:05"))
						if err := SendWebhookAlert(ctx, ac.WebhookURL, "【AeroTunnel 掉线告警】在线设备低于阈值", msg); err != nil {
							p.logger.Warn("alert", "发送掉线告警失败: %v", err)
						} else {
							p.logger.Warn("alert", "检测到在线设备突降至 %d 台，已推送 Webhook 告警", active)
						}
						cancel()
					}
				}

				// Upstream failover detection
				var totalFailovers int64
				for _, st := range p.manager.AllRuleStats() {
					totalFailovers += st.FailoverCount
				}
				if totalFailovers > prevFailovers {
					if prevFailovers > 0 && time.Since(lastAlertAt) >= time.Minute {
						lastAlertAt = time.Now()
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						msg := fmt.Sprintf("节点: %s\n新增主备矿池故障切换次数: +%d (累计 %d)\n时间: %s",
							nodeTitle, totalFailovers-prevFailovers, totalFailovers, time.Now().Format("2006-01-02 15:04:05"))
						_ = SendWebhookAlert(ctx, ac.WebhookURL, "【AeroTunnel 线路切换通知】主矿池异常已切备用池", msg)
						cancel()
					}
					prevFailovers = totalFailovers
				}
				if ac.FaultNotify {
					ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
					p.syncFaultAlerts(ctx, ac, nodeTitle, time.Now().UnixMilli())
					cancel()
				}
			}
		}
	}()
}
