package fault

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxTrackedMiners = 2048
	historyTTLMs     = int64(2 * time.Hour / time.Millisecond)
)

type sampleHistory struct {
	signature string
	counts    map[string]int
	lastSeen  int64
}

// Analyzer keeps bounded, in-memory temporal counters for inferred rules.
// It is safe for concurrent use and its zero value is ready to use. Nothing is
// persisted: a client restart simply re-earns "likely" confidence over the next
// observations. Direct device codes and measured alerts are emitted immediately.
type Analyzer struct {
	mu      sync.Mutex
	history map[string]*sampleHistory
}

func (a *Analyzer) resetLocked(key string) {
	if a.history != nil {
		delete(a.history, key)
	}
}

func (a *Analyzer) filterCandidates(key, sig string, now int64, cands []Candidate, record bool) []Finding {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !record {
		findings := make([]Finding, 0, len(cands))
		h := a.history[key]
		for _, c := range cands {
			if c.Debounce && (h == nil || h.signature != sig || h.counts[c.Finding.RuleID] < 2) {
				continue
			}
			findings = append(findings, cloneFinding(c.Finding))
		}
		return findings
	}
	if a.history == nil {
		a.history = make(map[string]*sampleHistory)
	}
	if key == "" {
		key = "anonymous"
	}
	h := a.history[key]
	if h == nil || h.signature != sig {
		h = &sampleHistory{signature: sig, counts: make(map[string]int)}
		a.history[key] = h
	}
	h.lastSeen = now
	present := make(map[string]bool, len(cands))
	for _, c := range cands {
		present[c.Finding.RuleID] = true
	}
	for id := range h.counts {
		if !present[id] {
			delete(h.counts, id)
		}
	}
	findings := make([]Finding, 0, len(cands))
	for _, c := range cands {
		id := c.Finding.RuleID
		h.counts[id]++
		if c.Debounce && h.counts[id] < 2 {
			continue
		}
		findings = append(findings, cloneFinding(c.Finding))
	}
	if len(a.history) > maxTrackedMiners {
		for k, item := range a.history {
			if now-item.lastSeen > historyTTLMs {
				delete(a.history, k)
			}
		}
	}
	return findings
}

func severityRank(s string) int {
	switch s {
	case SeverityError:
		return 3
	case SeverityWarn:
		return 2
	case SeverityInfo:
		return 1
	default:
		return 0
	}
}

func confidenceRank(s string) int {
	switch s {
	case ConfidenceReported:
		return 3
	case ConfidenceLikely:
		return 2
	case ConfidencePossible:
		return 1
	default:
		return 0
	}
}

// Evaluate analyzes one new observation and returns a versioned report. It is
// pure with respect to the device: only Analyzer's in-memory counters update.
func (a *Analyzer) Evaluate(in Input) Report {
	return a.evaluate(in, true)
}

// Reassess recomputes a report for the same observation after non-device state
// changed (for example threshold configuration). It never increments or clears
// temporal confidence counters.
func (a *Analyzer) Reassess(in Input) Report {
	return a.evaluate(in, false)
}

func (a *Analyzer) evaluate(in Input, record bool) Report {
	now := in.AnalyzedAtTs
	if now <= 0 {
		now = time.Now().UnixMilli()
	}
	observed := in.ObservedAtTs
	if observed <= 0 {
		observed = now
	}
	if in.MaxTempC <= 0 {
		in.MaxTempC = 85
	}
	rep := Report{
		SchemaVersion:  SchemaVersion,
		CatalogVersion: CatalogVersion,
		IP:             strings.TrimSpace(in.IP),
		Brand:          strings.TrimSpace(in.Brand),
		Model:          strings.TrimSpace(in.Model),
		Firmware:       strings.TrimSpace(in.Firmware),
		ObservedAtTs:   observed,
		AnalyzedAtTs:   now,
		Stale:          in.Stale || in.Offline,
		Facts:          BuildFacts(in),
		Findings:       make([]Finding, 0),
	}
	key := strings.TrimSpace(in.IP)
	if key == "" {
		key = strings.TrimSpace(in.MAC)
	}
	if key == "" {
		key = strings.TrimSpace(in.Brand) + "|" + strings.TrimSpace(in.Model)
	}
	sig := strings.Join([]string{
		strings.ToLower(strings.TrimSpace(in.Brand)),
		strings.ToLower(strings.TrimSpace(in.Model)),
		strings.ToUpper(strings.TrimSpace(in.MAC)),
		strings.TrimSpace(in.Firmware),
	}, "|")
	if in.Offline {
		a.mu.Lock()
		a.resetLocked(key)
		a.mu.Unlock()
		f := offlineFinding(observed, rep.Stale)
		rep.Findings = []Finding{f}
		rep.Note = "矿机离线，当前无法读取厂商错误码；请先确认供电和网络链路。"
		b := f.Brief()
		rep.Primary = &b
		return rep
	}
	if in.PowerMode == "sleep" {
		a.mu.Lock()
		a.resetLocked(key)
		a.mu.Unlock()
		rep.Note = "矿机处于休眠/停挖模式，不判定硬件故障。"
		return rep
	}

	cands := evaluateCandidates(in, observed)
	findings := a.filterCandidates(key, sig, now, cands, record)
	for i := range findings {
		if findings[i].ObservedAtTs == 0 {
			findings[i].ObservedAtTs = observed
		}
		findings[i].Stale = rep.Stale
	}
	sort.SliceStable(findings, func(i, j int) bool {
		si, sj := severityRank(findings[i].Severity), severityRank(findings[j].Severity)
		if si != sj {
			return si > sj
		}
		if findings[i].priority != findings[j].priority {
			return findings[i].priority > findings[j].priority
		}
		ci, cj := confidenceRank(findings[i].Confidence), confidenceRank(findings[j].Confidence)
		if ci != cj {
			return ci > cj
		}
		return findings[i].RuleID < findings[j].RuleID
	})
	rep.Findings = findings
	if len(findings) > 0 {
		b := findings[0].Brief()
		rep.Primary = &b
	}
	return rep
}

type poolState int

const (
	poolUnknown poolState = iota
	poolOK
	poolConfiguredUnknown
	poolUnconfigured
	poolIncomplete
	poolDisabled
	poolUnreachable
)

func assessPools(in Input) (poolState, int, int, int, int) {
	known := in.Signals.PoolsKnown || len(in.Pools) > 0
	if !known {
		return poolUnknown, 0, 0, 0, 0
	}
	valid, alive, dead, disabled, incomplete := 0, 0, 0, 0, 0
	for _, p := range in.Pools {
		urlOK := strings.TrimSpace(p.URL) != ""
		userOK := strings.TrimSpace(p.User) != ""
		if !urlOK && !userOK {
			continue
		}
		if !urlOK || !userOK {
			incomplete++
			continue
		}
		valid++
		switch strings.ToLower(strings.TrimSpace(p.Status)) {
		case "alive":
			alive++
		case "dead":
			dead++
		case "disabled":
			disabled++
		}
	}
	switch {
	case valid == 0 && incomplete > 0:
		return poolIncomplete, valid, alive, dead, disabled
	case valid == 0:
		return poolUnconfigured, valid, alive, dead, disabled
	case alive > 0:
		return poolOK, valid, alive, dead, disabled
	case disabled == valid:
		return poolDisabled, valid, alive, dead, disabled
	case dead > 0:
		return poolUnreachable, valid, alive, dead, disabled
	default:
		return poolConfiguredUnknown, valid, alive, dead, disabled
	}
}

func cloneStrings(in []string) []string {
	return append([]string(nil), in...)
}

func poolCandidates(state poolState) []Candidate {
	switch state {
	case poolUnconfigured:
		f := Finding{
			RuleID: "config.pool_unconfigured", Code: "pool_unconfigured", Category: CategoryConfig,
			Severity: SeverityInfo, Confidence: ConfidenceReported,
			Title: "未配置矿池（待配置，不是硬件故障）", Summary: "设备已能采集遥测，但未读取到有效矿池配置；新上架设备请先完成矿池/矿工名配置。",
			PossibleCauses: cloneStrings(configCauses[:2]), Checks: cloneStrings(configChecks),
			Evidence: []EvidenceItem{{Field: "pools", Value: "已确认矿池列表为空", Source: "设备采集"}},
			Source:   sourceTelemetry, priority: 10,
		}
		return []Candidate{{Finding: f}}
	case poolIncomplete:
		f := Finding{
			RuleID: "config.pool_incomplete", Code: "pool_incomplete", Category: CategoryConfig,
			Severity: SeverityInfo, Confidence: ConfidenceReported,
			Title: "矿池配置不完整（待配置）", Summary: "读取到矿池槽位，但地址或矿工名缺失；补全并下发后再判断是否能挖矿。",
			PossibleCauses: cloneStrings(configCauses[:2]), Checks: cloneStrings(configChecks),
			Evidence: []EvidenceItem{{Field: "pools", Value: "存在地址或矿工名为空的矿池槽位", Source: "设备采集"}},
			Source:   sourceTelemetry, priority: 10,
		}
		return []Candidate{{Finding: f}}
	case poolDisabled:
		f := Finding{
			RuleID: "config.pool_disabled", Code: "pool_disabled", Category: CategoryConfig,
			Severity: SeverityInfo, Confidence: ConfidenceReported,
			Title: "矿池当前为禁用状态", Summary: "所有已配置矿池均为 Disabled，设备不会正常提交份额。",
			PossibleCauses: cloneStrings(configCauses[:2]), Checks: cloneStrings(configChecks),
			Evidence: []EvidenceItem{{Field: "pool status", Value: "Disabled", Source: "设备采集"}},
			Source:   sourceTelemetry, priority: 15,
		}
		return []Candidate{{Finding: f}}
	case poolUnreachable:
		f := Finding{
			RuleID: "network.pool_unreachable", Code: "pool_unreachable", Category: CategoryNetwork,
			Severity: SeverityWarn, Confidence: ConfidenceReported,
			Title: "矿池连接异常（当前无可用矿池）", Summary: "设备报告已配置矿池均为 Dead/不可用，先排查配置、DNS/网络与矿池状态。",
			PossibleCauses: []string{"矿池地址、端口、算法/账号配置错误", "局域网/广域网/DNS/代理不可达或矿池临时故障", "矿机网络配置或网线链路异常"},
			Checks:         []string{"核对矿池 URL、端口、矿工名与算法/币种是否匹配", "在同网络其他矿机确认该矿池可达，并检查 DNS/网关/交换机", "改动配置前先确认目标矿池当前状态，避免反复切换"},
			Evidence:       []EvidenceItem{{Field: "pool status", Value: "无 Alive 矿池，已报告 Dead", Source: "设备采集"}},
			Source:         sourceTelemetry, priority: 70,
		}
		return []Candidate{{Finding: f}}
	default:
		return nil
	}
}

func hasAlert(in Input, name string) bool {
	for _, a := range in.Alerts {
		if strings.EqualFold(strings.TrimSpace(a), name) {
			return true
		}
	}
	return false
}

func temperatureHigh(in Input) bool {
	if hasAlert(in, "high_temp") {
		return true
	}
	maxTemp := in.MaxTempC
	if maxTemp <= 0 {
		maxTemp = 85
	}
	peakThreshold := maxTemp
	if strings.EqualFold(in.CoolingType, "hydro") {
		peakThreshold = maxTemp + 10
		if peakThreshold < 95 {
			peakThreshold = 95
		}
	}
	peak := math.Max(in.TempChipMax, in.TempBoardMax)
	return peak >= peakThreshold || (in.TempChipAvg > 0 && in.TempChipAvg >= maxTemp)
}

func waterTemps(in Input) (inlet, outlet, delta float64, ok bool) {
	if in.Signals.WaterInletC == nil || in.Signals.WaterOutletC == nil {
		return 0, 0, 0, false
	}
	a, b := *in.Signals.WaterInletC, *in.Signals.WaterOutletC
	if a <= 0 || b <= 0 || a > 150 || b > 150 {
		return 0, 0, 0, false
	}
	return a, b, math.Abs(b - a), true
}

func evaluateCandidates(in Input, observed int64) []Candidate {
	var out []Candidate
	pstate, _, _, _, _ := assessPools(in)
	out = append(out, poolCandidates(pstate)...)
	configBlocking := pstate == poolUnconfigured || pstate == poolIncomplete || pstate == poolDisabled
	poolSuppressed := configBlocking || pstate == poolUnreachable
	if in.PowerMode == "sleep" {
		return out
	}

	// Direct vendor signals and error codes.
	out = append(out, vendorCandidates(in, observed, configBlocking)...)

	// Measured thermal / board / fan phenomena.
	tempHigh := temperatureHigh(in)
	inlet, outlet, delta, hasWater := waterTemps(in)
	deltaHigh := hasWater && delta >= WaterDeltaWarnC
	if tempHigh || deltaHigh {
		f := Finding{
			RuleID: "cooling.telemetry", Code: "cooling_blockage_suspected", Category: CategoryCooling,
			Severity: SeverityWarn, Confidence: ConfidenceLikely,
			Title: "疑似散热/水冷通道受阻", Source: "设备温度遥测 + 现场故障复盘（待实测校准）", priority: 90,
		}
		if tempHigh {
			f.Severity = SeverityError
			f.Title = "疑似散热/水冷通道受阻（温度超过阈值）"
			f.Summary = "已检测到温度达到/超过告警阈值；现场同类故障多数与散热板/水冷通道堵塞有关，但也需排除风扇、水泵、流量、环境温度及单板温感/芯片异常。"
			f.Evidence = append(f.Evidence, EvidenceItem{Field: "temperature", Value: fmt.Sprintf("芯片最高 %.1f°C / 平均 %.1f°C / 板温 %.1f°C", in.TempChipMax, in.TempChipAvg, in.TempBoardMax), Source: "设备遥测"})
		} else {
			f.Summary = "进出水温差偏高（未达到高温阈值）；水冷板/散热通道堵塞、阀门/滤网/软管受阻或循环流量下降是常见原因，建议对同排设备比较后再处置。"
		}
		if hasWater {
			f.Evidence = append(f.Evidence, EvidenceItem{Field: "water_temperature", Value: fmt.Sprintf("进水 %.1f°C / 出水 %.1f°C / 温差 %.1f°C", inlet, outlet, delta), Source: "设备遥测"})
		}
		f.PossibleCauses = cloneStrings(coolingCauses)
		f.Checks = cloneStrings(coolingChecks)
		out = append(out, Candidate{Finding: f, Debounce: !tempHigh})
	}
	if hasAlert(in, "fan_fault") {
		f := Finding{
			RuleID: "cooling.fan_fault", Code: "fan_fault", Category: CategoryCooling, Severity: SeverityWarn, Confidence: ConfidenceReported,
			Title: "风扇异常（检测到停转）", Summary: "采集到至少一个风扇转速为 0（且非全部正常/缺失），风冷机型需先排除风扇、供电和风道问题。",
			PossibleCauses: []string{"风扇本身损坏或卡滞", "风扇排线/供电或控制板通道异常", "风道/滤网堵塞导致负载与转速异常"},
			Checks:         []string{"断电检查风扇叶片、供电排线/接口和风道滤网积灰；不要用手直接拨动运行中的风扇", "对照同型号正常矿机确认该机型是否个别风扇允许停转（部分水冷/混合机型例外）", "若全部风扇异常或伴随高温，先停机排查供电与散热，避免继续满载"},
			Evidence:       []EvidenceItem{{Field: "fan_fault", Value: "检测到零转速风扇", Source: "设备遥测"}},
			Source:         sourceTelemetry, priority: 72,
		}
		out = append(out, Candidate{Finding: f})
	}
	if hasAlert(in, "chain_fault") {
		f := Finding{
			RuleID: "hashboard.chain_fault", Code: "hashboard_offline", Category: CategoryHashboard, Severity: SeverityWarn, Confidence: ConfidenceLikely,
			Title: "疑似芯片/算力板或连接异常（在线算力板不足）", Summary: "存在离线/无算力算力板；多数现场故障与散热堵塞、芯片/板卡、连接或供电有关，需结合温度和交叉对调定位。",
			PossibleCauses: cloneStrings(hashboardCauses), Checks: cloneStrings(hashboardChecks),
			Evidence: []EvidenceItem{{Field: "chains", Value: fmt.Sprintf("%d/%d 在线", in.ChainsAlive, in.ChainsTotal), Source: "设备遥测"}},
			Source:   sourceTelemetry, priority: 78,
		}
		out = append(out, Candidate{Finding: f})
	}

	// WhatsApp-style optional signals are interpreted only on an awake, configured miner.
	if !configBlocking {
		out = append(out, optionalSignalCandidates(in, observed)...)
	}

	// Zero / low hashrate are symptoms. Causes are contextualised by the evidence above.
	zero := in.HashrateGHS <= 0.001
	startup := in.UptimeSec > 0 && in.UptimeSec < StartupGraceSec
	if !poolSuppressed && zero && !startup {
		f := Finding{
			RuleID: "performance.zero_hashrate", Code: "zero_hashrate", Category: CategoryPerformance,
			Severity: SeverityError, Confidence: ConfidenceReported,
			Title: "实时算力为零", Source: sourceTelemetry, priority: 60,
		}
		causes := cloneStrings(zeroHashCauses)
		if zeroHashCoolingEvidence(in) {
			f.Summary = "矿机已配置且不在休眠，但实时算力为零；当前存在温度/水路/风扇异常证据，优先排查散热受阻，再查芯片/板卡与电源。"
			causes = prioritizedCauses([]string{
				"散热受阻或过温保护导致停机（优先检查水冷板/水路/滤网/风扇）",
				"芯片/算力板异常或初始化/升频失败",
				"电源未正常拉起或保护断电",
				"固件模式或矿池/网络异常",
			})
		} else if zeroHashBoardEvidence(in) {
			f.Summary = "矿机已配置且不在休眠，但实时算力为零；存在板卡/芯片/升频异常线索，同时仍需核对供电与散热。"
			causes = prioritizedCauses([]string{
				"芯片/算力板或槽位通信/初始化异常",
				"水冷板/散热通道堵塞、风扇或水路过热保护（同类故障中常见，需核对温度与流量）",
				"电源未正常拉起或供电保护",
				"固件模式或矿池/网络异常",
			})
		} else {
			f.Summary = "矿机已配置且不在休眠，但实时算力为零；请结合温度、水路、功耗、板卡与厂商错误码判断，先做非破坏性检查。"
		}
		f.PossibleCauses = causes
		f.Checks = cloneStrings(zeroHashChecks)
		if in.RatedHashGHS > 0 {
			f.Evidence = append(f.Evidence, EvidenceItem{Field: "rated_hashrate_ghs", Value: fmt.Sprintf("%.2f", in.RatedHashGHS), Source: "设备遥测"})
		}
		out = append(out, Candidate{Finding: f, Debounce: in.UptimeSec < StartupGraceSec})
	}

	if !poolSuppressed && !zero && !startup && in.PowerMode != "low" && in.UptimeSec >= LowHashMinUptimeSec {
		ratio, basis, target := 0.0, "", 0.0
		if in.RatedHashGHS > 0 {
			target = in.RatedHashGHS
			ratio = in.HashrateGHS / in.RatedHashGHS
			basis = "额定值"
		} else if in.HashrateAvgGHS > 0 && in.UptimeSec >= 2*LowHashMinUptimeSec {
			target = in.HashrateAvgGHS
			ratio = in.HashrateGHS / in.HashrateAvgGHS
			basis = "平均值"
		}
		if target > 0 && ratio > 0 && ratio < LowHashRatioLimit {
			f := Finding{
				RuleID: "performance.low_hashrate", Code: "low_hashrate", Category: CategoryPerformance,
				Severity: SeverityWarn, Confidence: ConfidenceLikely,
				Title:          fmt.Sprintf("算力明显低于%s（约 %.0f%%）", basis, ratio*100),
				Summary:        "连续观察约 " + formatUptime(in.UptimeSec) + " 后，当前算力仍明显偏低；可能与散热受阻降频、芯片/算力板异常、电源/模式限制或仍处于启动爬坡有关。",
				PossibleCauses: cloneStrings(lowHashCauses), Checks: cloneStrings(lowHashChecks),
				Evidence: []EvidenceItem{
					{Field: "hashrate_ghs", Value: fmt.Sprintf("%.2f", in.HashrateGHS), Source: "设备遥测"},
					{Field: "reference_hashrate_ghs", Value: fmt.Sprintf("%.2f（%s）", target, basis), Source: "设备遥测"},
				},
				Source: sourceTelemetry, priority: 50,
			}
			out = append(out, Candidate{Finding: f, Debounce: true})
		}
	}
	return out
}

func prioritizedCauses(in []string) []string { return in }

func zeroHashCoolingEvidence(in Input) bool {
	if hasAlert(in, "high_temp") || hasAlert(in, "fan_fault") {
		return true
	}
	_, _, delta, ok := waterTemps(in)
	return ok && delta >= WaterDeltaWarnC
}

func zeroHashBoardEvidence(in Input) bool {
	if hasAlert(in, "chain_fault") || in.Signals.UpfreqComplete != nil && !*in.Signals.UpfreqComplete {
		return true
	}
	return in.Signals.EffectiveChips != nil && *in.Signals.EffectiveChips <= 0
}

func optionalSignalCandidates(in Input, observed int64) []Candidate {
	var out []Candidate
	if in.Signals.UpfreqComplete != nil && !*in.Signals.UpfreqComplete {
		f := Finding{
			RuleID: "whatsminer.upfreq_incomplete", Code: "upfreq_incomplete", Category: CategoryPerformance,
			Severity: SeverityWarn, Confidence: ConfidenceReported, ObservedAtTs: observed,
			Title: "设备报告升频未完成（算力可能受限）", Summary: "设备字段显示升频流程尚未完成；不等同于高温或单一硬件损坏，应结合槽位错误码、有效芯片数与温控/功耗排查。",
			PossibleCauses: []string{"Slot/算力板芯片读取或初始化失败（例如 540/541 类错误）", "散热受阻、供电不足或功耗/温度限制导致无法升频", "固件启动/调频流程异常或启动后仍处于爬坡阶段"},
			Checks:         []string{"记录升频完成标志、有效芯片数、槽位/板卡错误码、温度与功耗", "按安全流程检查槽位排线/铜排；若持续失败，可交叉对调定位单板或槽位", "排除温度/水路/供电因素后再考虑固件操作，勿盲目升级或反复重启"},
			Evidence:       []EvidenceItem{{Field: "UpfreqCompleted", Value: "false/0", Source: "WhatsMiner 遥测字段"}},
			Source:         "WhatsMiner 遥测字段（现场复盘，待官方文档/样本校准）", priority: 82,
		}
		out = append(out, Candidate{Finding: f})
	}
	if in.Signals.EffectiveChips != nil && *in.Signals.EffectiveChips <= 0 {
		f := Finding{
			RuleID: "whatsminer.effective_chips_zero", Code: "effective_chips_zero", Category: CategoryHashboard,
			Severity: SeverityError, Confidence: ConfidenceReported, ObservedAtTs: observed,
			Title: "设备报告有效芯片数为 0", Summary: "设备已在线但遥测显示没有有效参与计算的芯片；需核对实际挖矿模式、功耗、散热与槽位初始化。",
			PossibleCauses: cloneStrings(hashboardCauses), Checks: cloneStrings(hashboardChecks),
			Evidence: []EvidenceItem{{Field: "Effective Chips", Value: strconv.Itoa(*in.Signals.EffectiveChips), Source: "WhatsMiner 遥测字段"}},
			Source:   "WhatsMiner 遥测字段", priority: 86,
		}
		out = append(out, Candidate{Finding: f})
	}
	return out
}

func iceStatusRule(field, code string) (Finding, bool) {
	falseValue := strings.ToLower(strings.TrimSpace(code))
	if falseValue != "false" && falseValue != "0" && falseValue != "no" && falseValue != "off" {
		return Finding{}, false
	}
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "online":
		return Finding{
			RuleID: "vendor.iceriver.online_false", Code: "device_reports_offline", Category: CategoryConnectivity,
			Severity: SeverityError, Confidence: ConfidenceReported,
			Title: "设备报告离线（online=false）", Summary: "IceRiver userpanel 自身上报 offline 状态；需检查设备运行/矿池状态或控制接口状态。",
			PossibleCauses: []string{"设备处于离线/停机保护状态或控制接口返回的 online 语义需确认", "网络或管理接口状态异常", "供电/控制板异常"},
			Checks:         []string{"核对设备当前功耗、温度、风扇与运行时间，确认是否仍在运行", "检查该介面 online 字段语义与固件版本，勿仅凭单一布尔立即断电", "若同时存在 netstate/fanstate/powstate 异常，按对应方向排查"},
			Source:         "IceRiver userpanel 状态字段", priority: 84,
		}, true
	case "powstate":
		return Finding{
			RuleID: "vendor.iceriver.powstate_false", Code: "not_mining", Category: CategoryPerformance,
			Severity: SeverityWarn, Confidence: ConfidenceReported,
			Title: "设备报告未在挖矿（powstate=false）", Summary: "设备在线但 powstate 为 false；先区分正常休眠/低功耗或刚上架，再查配置和硬件。",
			PossibleCauses: []string{"休眠/低功耗或尚未开始挖矿", "矿池/模式/固件配置未就绪", "板卡初始化或供电保护"},
			Checks:         []string{"确认功耗、运行模式、矿池配置与接收份额状态", "等待/复查一两个采集周期排除启动过程；仍有异常再看错误码/日志"},
			Evidence:       []EvidenceItem{{Field: "powstate", Value: code, Source: "IceRiver userpanel"}},
			Source:         "IceRiver userpanel 状态字段", priority: 58,
		}, true
	case "netstate":
		return Finding{
			RuleID: "vendor.iceriver.netstate_false", Code: "device_network_issue", Category: CategoryNetwork,
			Severity: SeverityWarn, Confidence: ConfidenceReported,
			Title: "设备报告网络异常（netstate=false）", Summary: "设备可读但自身上报网络状态异常，先检查网线、交换机、网关/DNS 与矿池连通性。",
			PossibleCauses: []string{"网线/交换机/路由器链路异常或丢包", "IP/网关/DNS 配置异常", "矿池 DNS/端口不可达或防火墙限制"},
			Checks:         []string{"从同网段检查设备 ping/管理页面是否稳定，查看交换机端口错误/掉线计数", "核对 IP、网关、DNS 与矿池域名解析；恢复后确认矿池 Alive 与份额递增"},
			Source:         "IceRiver userpanel 状态字段", priority: 69,
		}, true
	case "fanstate":
		return Finding{
			RuleID: "vendor.iceriver.fanstate_false", Code: "fan_fault", Category: CategoryCooling,
			Severity: SeverityWarn, Confidence: ConfidenceReported,
			Title: "设备报告风扇异常（fanstate=false）", Summary: "设备自身上报风扇状态异常，先检查叶片、排线供电与风道；若伴随高温请及时停机检查。",
			PossibleCauses: []string{"风扇损坏/卡滞或转速不足", "风扇排线/供电异常", "风道/滤网堵塞导致温度升高"},
			Checks:         []string{"确认当前温度/风扇转速是否恶化，必要时先降低负载或安全停机", "断电检查风扇线缆/接口与叶片、滤网积灰，并对照同型号正常设备"},
			Source:         "IceRiver userpanel 状态字段", priority: 73,
		}, true
	default:
		return Finding{}, false
	}
}

func vendorCandidates(in Input, observed int64, configBlocking bool) []Candidate {
	var out []Candidate
	seen := make(map[string]bool)
	add := func(key string, f Finding) {
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, Candidate{Finding: f})
	}
	brand := strings.ToLower(strings.TrimSpace(in.Brand))
	for _, alert := range in.Signals.VendorAlerts {
		field := strings.TrimSpace(alert.Field)
		code := strings.TrimSpace(alert.Code)
		if field == "" || code == "" {
			continue
		}
		if IsZeroVendorValue(code) {
			continue
		}
		fsrc := alert.Source
		if fsrc == "" {
			fsrc = "设备只读 API"
		}
		switch brand {
		case "iceriver":
			if configBlocking && strings.EqualFold(field, "powstate") {
				continue
			}
			if f, ok := iceStatusRule(field, code); ok {
				f.ObservedAtTs = observed
				f.RawCode = code
				f.Evidence = append([]EvidenceItem{{Field: field, Value: code, Source: fsrc}}, f.Evidence...)
				add(f.RuleID, f)
			} else if !isKnownIceField(field) {
				add("iceriver."+strings.ToLower(field)+"."+code, unknownCodeFinding(in, field, code, observed, fsrc))
			}
		case "bitdeer":
			switch strings.ToLower(field) {
			case "error code", "error_code":
				key := strings.ToUpper(code)
				if rule, ok := bitdeerCodeRules[key]; ok {
					f := findingFromRule(rule, field, code, observed, fsrc)
					add(f.RuleID+":"+key, f)
				} else {
					add("bitdeer.error."+code, unknownCodeFinding(in, field, code, observed, fsrc))
				}
			case "psu error", "psu_error":
				if IsZeroVendorValue(code) {
					continue
				}
				f := Finding{
					RuleID: "vendor.bitdeer.psu_error", Code: "power_psu_error", Category: CategoryPower,
					Severity: SeverityError, Confidence: ConfidenceReported, ObservedAtTs: observed, RawCode: code,
					Title:          fmt.Sprintf("设备报告电源错误状态（PSU Error=%s）", code),
					Summary:        "SealMiner stats 的 PSU Error 字段非零；位定义随型号/固件可能不同，当前只确认存在电源相关异常报告，不直接解码未经验证的位含义。",
					PossibleCauses: cloneStrings(powerCauses), Checks: cloneStrings(powerChecks),
					Evidence: []EvidenceItem{{Field: field, Value: code, Source: fsrc}},
					Source:   "SealMiner stats 字段 PSU Error（设备回报原始值）", priority: 92,
				}
				add(f.RuleID+":"+code, f)
			case "pm state", "pm_state":
				low := strings.ToLower(code)
				if !(strings.Contains(low, "error") || strings.Contains(low, "fault") || strings.Contains(low, "fail") || strings.Contains(low, "protect")) {
					continue
				}
				f := Finding{
					RuleID: "vendor.bitdeer.pm_state_error", Code: "power_pm_state_error", Category: CategoryPower,
					Severity: SeverityError, Confidence: ConfidenceReported, ObservedAtTs: observed, RawCode: code,
					Title:          fmt.Sprintf("设备报告电源管理状态异常（PM State=%s）", code),
					Summary:        "设备明确上报电源管理异常状态；若只是初始化/模式切换等过渡值不应误判，同一状态持续或伴随 PSU Error 时优先查供电与保护策略。",
					PossibleCauses: cloneStrings(powerCauses), Checks: cloneStrings(powerChecks),
					Evidence: []EvidenceItem{{Field: field, Value: code, Source: fsrc}},
					Source:   "SealMiner stats 字段 PM State", priority: 91,
				}
				add(f.RuleID+":"+code, f)
			}
		case "whatsminer":
			if strings.EqualFold(field, "get_error_code") || strings.EqualFold(field, "error_code") || strings.EqualFold(field, "error code") {
				normalized := normalizeVendorCode(code)
				if normalized == "" || IsZeroVendorValue(normalized) {
					continue
				}
				if rule, ok := whatsMinerCodeRules[normalized]; ok {
					f := findingFromRule(rule, field, normalized, observed, fsrc)
					add(f.RuleID+":"+normalized, f)
				} else {
					add("whatsminer."+field+"."+normalized, unknownCodeFinding(in, field, normalized, observed, fsrc))
				}
			}
		case "jasminer":
			if strings.EqualFold(field, "network") {
				low := strings.ToLower(code)
				if low == "" || low == "connected" || low == "online" || low == "true" {
					continue
				}
				f := Finding{
					RuleID: "vendor.jasminer.network_abnormal", Code: "device_network_issue", Category: CategoryNetwork,
					Severity: SeverityWarn, Confidence: ConfidenceReported, ObservedAtTs: observed, RawCode: code,
					Title:          fmt.Sprintf("设备报告网络状态异常（network=%s）", code),
					Summary:        "矿机 summary 的 network 字段不是 connected/online；这是设备侧状态报告，具体是局域网、网关/DNS 还是矿池不可达需继续区分。",
					PossibleCauses: []string{"交换机/网线/路由器链路波动或 IP 冲突", "网关/DNS 或矿池域名/端口不可达", "矿机网络配置变更或刚启动尚未连上"},
					Checks:         []string{"在同网段检查设备管理页面与管理接口是否稳定，查看交换机端口/丢包", "核对 IP/网关/DNS 和矿池可达性；网络恢复后确认矿池 Alive 与份额递增"},
					Evidence:       []EvidenceItem{{Field: field, Value: code, Source: fsrc}},
					Source:         "Jasminer summary network 字段", priority: 69,
				}
				add(f.RuleID+":"+low, f)
			}
		}
	}
	return out
}

func isKnownIceField(field string) bool {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "online", "powstate", "netstate", "fanstate":
		return true
	}
	return false
}

func normalizeVendorCode(code string) string {
	s := strings.Trim(strings.TrimSpace(code), "`'\"")
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n >= 0 {
		return strconv.FormatInt(n, 10)
	}
	return s
}

func findingFromRule(rule vendorCodeInfo, field, raw string, observed int64, source string) Finding {
	if source == "" || source == "设备只读 API" {
		source = rule.Source
	}
	return Finding{
		RuleID: "vendor." + ruleRawBrand(rule) + "." + strings.ToLower(rule.Code) + "." + raw,
		Code:   rule.Code, Category: rule.Category, Severity: rule.Severity, Confidence: rule.Confidence,
		Title: rule.Title, Summary: rule.Summary, PossibleCauses: cloneStrings(rule.Causes), Checks: cloneStrings(rule.Checks),
		Evidence: []EvidenceItem{{Field: field, Value: raw, Source: source}},
		Source:   rule.Source, RawCode: raw, ObservedAtTs: observed, priority: 85,
	}
}

func ruleRawBrand(rule vendorCodeInfo) string {
	switch {
	case strings.HasPrefix(rule.Code, "whatsminer_"):
		return "whatsminer"
	case strings.HasPrefix(rule.Code, "bitdeer_"):
		return "bitdeer"
	default:
		return "vendor"
	}
}

func unknownCodeFinding(in Input, field, code string, observed int64, source string) Finding {
	brand := strings.ToLower(strings.TrimSpace(in.Brand))
	if brand == "" {
		brand = "unknown"
	}
	return Finding{
		RuleID: "vendor." + brand + ".unknown." + strings.ToLower(field) + "." + code,
		Code:   "vendor_code_unknown", Category: CategoryUnknown, Severity: SeverityWarn, Confidence: ConfidenceReported,
		Title: fmt.Sprintf("设备报告未收录错误码 %s", code), RawCode: code, ObservedAtTs: observed,
		Summary:        "已保留设备返回的原始字段和值；当前知识库未收录该码的可靠释义，不猜测具体部件，请结合原始日志/售后文档核验。",
		PossibleCauses: []string{"可能是硬件、配置或固件相关错误，需按该品牌型号/固件官方错误码文档确认", "也可能与其他已确认现象（温度/供电/板卡/矿池）同时存在，需交叉验证"},
		Checks:         []string{"记录完整原始码、字段名、型号、固件、模式和出现时间，保留前后日志", "导出脱敏诊断包反馈厂商售后，或补充字段样本以校准规则库", "若同时存在高温、掉板、PSU 异常或离线，先按有证据的确定性告警处置"},
		Evidence:       []EvidenceItem{{Field: field, Value: code, Source: source}},
		Source:         sourceUnknown, priority: 62,
	}
}

func offlineFinding(observed int64, stale bool) Finding {
	return Finding{
		RuleID: "connectivity.offline", Code: "offline_unreachable", Category: CategoryConnectivity,
		Severity: SeverityError, Confidence: ConfidenceReported, ObservedAtTs: observed, Stale: stale,
		Title: "矿机离线（无法读取当前状态）", Summary: "连续采集失败，暂时无法读取厂商错误码或实时温度；请先排查供电与网络链路，以下为最后一次已知状态的时间。",
		PossibleCauses: cloneStrings(offlineCauses), Checks: cloneStrings(offlineChecks),
		Source: sourceTelemetry, priority: 100,
	}
}

func formatHashrateGHS(v float64) string {
	if v >= 1000 {
		return strconv.FormatFloat(v/1000, 'f', 2, 64) + " TH/s"
	}
	return strconv.FormatFloat(v, 'f', 2, 64) + " GH/s"
}

func formatUptime(sec int64) string {
	switch {
	case sec <= 0:
		return "-"
	case sec < 120:
		return fmt.Sprintf("%d 秒", sec)
	case sec < 7200:
		return fmt.Sprintf("%.1f 分钟", float64(sec)/60)
	case sec < 172800:
		return fmt.Sprintf("%.1f 小时", float64(sec)/3600)
	default:
		return fmt.Sprintf("%.1f 天", float64(sec)/86400)
	}
}

func powerModeText(mode, raw string) string {
	base := mode
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "normal":
		base = "正常"
	case "low":
		base = "低功耗"
	case "sleep":
		base = "休眠/停挖"
	case "":
		base = "未知"
	}
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.EqualFold(raw, mode) && !(base == "正常" && strings.EqualFold(raw, "normal")) && !(base == "低功耗" && strings.EqualFold(raw, "low")) && !(base == "休眠/停挖" && (strings.EqualFold(raw, "sleep") || strings.EqualFold(raw, "off"))) {
		return base + "（设备原值 " + raw + "）"
	}
	return base
}

// BuildFacts returns human-readable confirmed readings without credentials,
// wallet names or raw log text.
func BuildFacts(in Input) []Fact {
	facts := make([]Fact, 0, 16)
	add := func(label, value string) {
		if value != "" {
			facts = append(facts, Fact{Label: label, Value: value})
		}
	}
	if in.PowerMode != "" || strings.TrimSpace(in.Signals.RawPowerMode) != "" {
		add("工作模式", powerModeText(in.PowerMode, in.Signals.RawPowerMode))
	}
	if in.HashrateGHS > 0 {
		v := formatHashrateGHS(in.HashrateGHS)
		if in.HashrateAvgGHS > 0 {
			v += "（平均 " + formatHashrateGHS(in.HashrateAvgGHS) + "）"
		}
		add("实时算力", v)
	}
	if in.RatedHashGHS > 0 {
		add("参考/额定算力", formatHashrateGHS(in.RatedHashGHS))
	}
	if in.TempChipMax > 0 || in.TempChipAvg > 0 || in.TempBoardMax > 0 {
		parts := make([]string, 0, 3)
		if in.TempChipMax > 0 {
			parts = append(parts, fmt.Sprintf("芯片最高 %.1f°C", in.TempChipMax))
		}
		if in.TempChipAvg > 0 {
			parts = append(parts, fmt.Sprintf("平均 %.1f°C", in.TempChipAvg))
		}
		if in.TempBoardMax > 0 {
			parts = append(parts, fmt.Sprintf("板温 %.1f°C", in.TempBoardMax))
		}
		add("温度", strings.Join(parts, " / "))
	}
	if inlet, outlet, delta, ok := waterTemps(in); ok {
		add("水温", fmt.Sprintf("进水 %.1f°C / 出水 %.1f°C / 温差 %.1f°C", inlet, outlet, delta))
	}
	if in.PowerWatts > 0 {
		v := fmt.Sprintf("%d W", in.PowerWatts)
		if in.PowerEstimated {
			v += "（估算）"
		}
		add("功耗", v)
	}
	if in.Signals.PowerLimitW != nil && *in.Signals.PowerLimitW > 0 {
		add("功耗上限", fmt.Sprintf("%d W", *in.Signals.PowerLimitW))
	}
	if len(in.FanRPMs) > 0 {
		parts := make([]string, 0, len(in.FanRPMs))
		for _, rpm := range in.FanRPMs {
			parts = append(parts, strconv.Itoa(rpm))
		}
		add("风扇转速", strings.Join(parts, " / ")+" RPM")
	}
	if in.ChainsTotal > 0 {
		add("算力板", fmt.Sprintf("%d/%d 在线", in.ChainsAlive, in.ChainsTotal))
	}
	if in.UptimeSec > 0 {
		add("运行时间", formatUptime(in.UptimeSec))
	}
	if in.Accepted+in.Rejected > 0 {
		v := fmt.Sprintf("接受 %d / 拒绝 %d", in.Accepted, in.Rejected)
		if in.RejectRate > 0 {
			v += fmt.Sprintf("（拒绝率 %.2f%%）", in.RejectRate)
		}
		add("份额", v)
	}
	if in.Signals.UpfreqComplete != nil {
		v := "否"
		if *in.Signals.UpfreqComplete {
			v = "是"
		}
		add("升频完成", v)
	}
	if in.Signals.EffectiveChips != nil {
		add("有效芯片数", strconv.Itoa(*in.Signals.EffectiveChips))
	}
	if in.Signals.PoolsKnown || len(in.Pools) > 0 {
		statusCount := map[string]int{}
		valid := 0
		for _, p := range in.Pools {
			if strings.TrimSpace(p.URL) != "" && strings.TrimSpace(p.User) != "" {
				valid++
			}
			if s := strings.TrimSpace(p.Status); s != "" {
				statusCount[s]++
			}
		}
		if valid == 0 {
			add("矿池", "未读取到完整矿池配置")
		} else {
			parts := []string{fmt.Sprintf("%d 个已配置", valid)}
			keys := make([]string, 0, len(statusCount))
			for k := range statusCount {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s %d", k, statusCount[k]))
			}
			add("矿池", strings.Join(parts, "，"))
		}
	}
	alertLabels := map[string]string{
		"high_temp": "高温", "zero_hash": "零算力", "chain_fault": "在线算力板不足", "fan_fault": "风扇异常", "offline": "离线",
	}
	alertSeen := map[string]bool{}
	labels := make([]string, 0, len(in.Alerts))
	for _, a := range in.Alerts {
		key := strings.ToLower(strings.TrimSpace(a))
		if key == "" || alertSeen[key] {
			continue
		}
		alertSeen[key] = true
		if lbl, ok := alertLabels[key]; ok {
			labels = append(labels, lbl)
		} else {
			labels = append(labels, key)
		}
	}
	if len(labels) > 0 {
		add("当前告警", strings.Join(labels, "、"))
	}
	for i, a := range in.Signals.VendorAlerts {
		if i >= 12 {
			break
		}
		if strings.EqualFold(a.Field, "pm state") && strings.EqualFold(strings.TrimSpace(a.Code), "Running") {
			continue
		}
		if IsZeroVendorValue(a.Code) {
			if strings.EqualFold(a.Field, "error code") || strings.EqualFold(a.Field, "error_code") || strings.EqualFold(a.Field, "psu error") || strings.EqualFold(a.Field, "psu_error") {
				continue
			}
		}
		if strings.TrimSpace(a.Field) == "" || strings.TrimSpace(a.Code) == "" {
			continue
		}
		add("设备字段 "+a.Field, a.Code)
	}
	return facts
}
