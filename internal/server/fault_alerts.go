package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"aerotunnel/internal/config"
	"aerotunnel/internal/fault"
)

const maxFaultAlertsPerSync = 8

// faultAlertState is an in-memory de-duplication state for optional Webhook
// notifications. It contains only sanitized candidate summaries, never raw
// snapshots or credentials. After restart a still-active fault is notified once.
type faultAlertState struct {
	notified map[string]FaultAlertCandidate
	lastSent map[string]int64
}

func (p *PanelServer) syncFaultAlerts(ctx context.Context, ac config.AlertConfig, nodeTitle string, now int64) int {
	if p == nil || p.faultHub == nil || !ac.Enabled || !ac.FaultNotify {
		return 0
	}
	webhook := strings.TrimSpace(ac.WebhookURL)
	if webhook == "" {
		return 0
	}
	if nodeTitle == "" {
		nodeTitle = "AeroTunnel"
	}
	cooldownMin := ac.CooldownMin
	if cooldownMin <= 0 {
		cooldownMin = 15
	}
	cooldownMs := int64(cooldownMin) * 60 * 1000
	activeList := p.faultHub.ActiveFaultAlerts(now)
	active := make(map[string]FaultAlertCandidate, len(activeList))
	for _, c := range activeList {
		active[c.Key] = c
	}

	p.faultAlertMu.Lock()
	defer p.faultAlertMu.Unlock()
	if p.faultAlerts.notified == nil {
		p.faultAlerts.notified = make(map[string]FaultAlertCandidate)
	}
	if p.faultAlerts.lastSent == nil {
		p.faultAlerts.lastSent = make(map[string]int64)
	}
	sent := 0

	// Recoveries are processed first so previously alerted keys can free their
	// cooldown eligibility even when many new faults arrive together.
	var recovered []string
	for key := range p.faultAlerts.notified {
		if _, stillActive := active[key]; !stillActive {
			recovered = append(recovered, key)
		}
	}
	sort.Strings(recovered)
	for _, key := range recovered {
		if sent >= maxFaultAlertsPerSync {
			break
		}
		old := p.faultAlerts.notified[key]
		title := "【AeroTunnel 矿场故障恢复通知】线索解除/过期"
		body := faultAlertHeader(nodeTitle, old) + "状态: 当前不再处于活动告警（矿机恢复、任务结束、代理离线或摘要过期）\n说明: 请以管理后台「矿场故障」最新只读详情为准；恢复通知不表示已自动修复。"
		if err := SendWebhookAlert(ctx, webhook, title, body); err != nil {
			p.logger.Warn("alert", "发送矿场故障恢复通知失败，将在下个周期重试")
			continue
		}
		delete(p.faultAlerts.notified, key)
		p.faultAlerts.lastSent[key] = now
		sent++
	}

	for _, c := range activeList {
		if sent >= maxFaultAlertsPerSync {
			break
		}
		if _, already := p.faultAlerts.notified[c.Key]; already {
			continue
		}
		if last := p.faultAlerts.lastSent[c.Key]; last > 0 && now-last < cooldownMs {
			continue
		}
		sevLabel := "警告"
		if c.Severity == fault.SeverityError {
			sevLabel = "严重"
		}
		title := "【AeroTunnel 矿场故障告警】发现" + sevLabel + "线索"
		body := faultAlertHeader(nodeTitle, c) + fmt.Sprintf("级别: %s · 置信度: %s · 类别: %s\n说明: 仅只读可能故障线索，不代表已确诊；不会自动重启、改池、调频或修改网络。请到管理后台「矿场故障」查看证据与安全排查建议。",
			sevLabel, alertConfidenceLabel(c.Confidence), alertCategoryLabel(c.Category))
		if err := SendWebhookAlert(ctx, webhook, title, body); err != nil {
			p.logger.Warn("alert", "发送矿场故障告警失败，将在下个周期重试")
			continue
		}
		p.faultAlerts.notified[c.Key] = c
		p.faultAlerts.lastSent[c.Key] = now
		sent++
	}
	if sent > 0 {
		p.logger.Info("alert", "已处理 %d 条矿场故障 Webhook 通知", sent)
	}
	return sent
}

func faultAlertHeader(nodeTitle string, c FaultAlertCandidate) string {
	site := c.SiteID
	if site == "" {
		site = "未设置"
	}
	who := c.Brand
	if c.Model != "" {
		if who != "" {
			who += " "
		}
		who += c.Model
	}
	if who == "" {
		who = "未知型号"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "节点: %s\n站点: %s\n代理: %s\n矿机: %s (%s)\n", nodeTitle, site, c.AgentID, c.IP, who)
	raw := ""
	if c.RawCode != "" {
		raw = "（原始码 " + c.RawCode + "）"
	}
	title := c.Title
	if len([]rune(title)) > 160 {
		title = string([]rune(title)[:160]) + "…"
	}
	fmt.Fprintf(&b, "主要故障: %s%s\n代码: %s", title, raw, c.Code)
	if c.RuleID != "" {
		fmt.Fprintf(&b, " · 规则 %s", c.RuleID)
	}
	if c.ObservedAtTs > 0 {
		fmt.Fprintf(&b, "\n观测时间: %s", time.UnixMilli(c.ObservedAtTs).Format("2006-01-02 15:04:05"))
	}
	b.WriteString("\n")
	return b.String()
}

func alertConfidenceLabel(c string) string {
	switch c {
	case fault.ConfidenceReported:
		return "明确证据"
	case fault.ConfidenceLikely:
		return "高度疑似"
	case fault.ConfidencePossible:
		return "可能线索"
	default:
		return "未知"
	}
}

func alertCategoryLabel(c string) string {
	switch c {
	case fault.CategoryConnectivity:
		return "离线/连接"
	case fault.CategoryCooling:
		return "散热/水冷"
	case fault.CategoryHashboard:
		return "芯片/算力板"
	case fault.CategoryPower:
		return "电源/供电"
	case fault.CategoryConfig:
		return "配置"
	case fault.CategoryNetwork:
		return "网络/矿池"
	case fault.CategoryPerformance:
		return "性能/算力"
	case fault.CategoryFirmware:
		return "固件/模式"
	default:
		return "未知/其他"
	}
}
