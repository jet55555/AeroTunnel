package gpucontrol

import (
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"unicode"
	"unicode/utf8"
)

func CleanText(s string, maxRunes int) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '\u2028' || r == '\u2029' {
			r = ' '
		}
		if n >= maxRunes {
			break
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func validIDText(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func validPrefixHexID(s, prefix string, minHex, maxHex int) bool {
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	h := strings.TrimPrefix(s, prefix)
	if len(h) < minHex || len(h) > maxHex {
		return false
	}
	for _, r := range h {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}
	return true
}

func ValidGatewayID(s string) bool   { return validPrefixHexID(s, "gga_", 16, 40) }
func ValidSiteID(s string) bool      { return validPrefixHexID(s, "gsite_", 16, 40) }
func ValidOperationID(s string) bool { return validPrefixHexID(s, "gop_", 16, 40) }
func ValidHostID(s string) bool      { return validPrefixHexID(s, "gh_", 8, 40) }
func ValidTemplateID(s string) bool  { return validPrefixHexID(s, "gmt_", 8, 32) }
func ValidRequestID(s string) bool   { return validIDText(s, 8, 100) }

func ValidMinerID(s string) bool {
	if len(s) < 1 || len(s) > 64 || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func ValidDeviceID(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func ValidEnrollmentToken(token string) bool {
	return strings.HasPrefix(token, "gct_") && len(token) >= 40 && len(token) <= 80 && utf8.ValidString(token)
}

// NormalizeTargets validates the per-action target shape, removes duplicates
// and preserves request order. Empty targets are only allowed for refresh and
// tune_reset.
func NormalizeTargets(action string, targets []Target) ([]Target, error) {
	if !IsAllowedAction(action) {
		return nil, fmt.Errorf("不支持的动作: %q", action)
	}
	if len(targets) == 0 {
		if action == ActionRefresh || action == ActionTuneReset {
			return nil, nil
		}
		return nil, errors.New("至少选择一个目标")
	}
	if len(targets) > MaxTargetsPerOp {
		return nil, fmt.Errorf("单个任务最多 %d 个目标", MaxTargetsPerOp)
	}
	out := make([]Target, 0, len(targets))
	seen := make(map[string]bool, len(targets))
	for i, raw := range targets {
		t := Target{
			HostID:   strings.TrimSpace(raw.HostID),
			MinerID:  strings.TrimSpace(raw.MinerID),
			DeviceID: strings.TrimSpace(raw.DeviceID),
		}
		if !ValidHostID(t.HostID) {
			return nil, fmt.Errorf("第 %d 个目标主机 ID 无效", i+1)
		}
		switch action {
		case ActionRefresh, ActionHostReboot:
			if t.MinerID != "" || t.DeviceID != "" {
				return nil, fmt.Errorf("动作 %s 的目标只能包含 host_id", action)
			}
		case ActionMinerStart, ActionMinerStop, ActionMinerRestart, ActionApplyTemplate:
			if !ValidMinerID(t.MinerID) {
				return nil, fmt.Errorf("动作 %s 需要有效 miner_id", action)
			}
			if t.DeviceID != "" {
				return nil, fmt.Errorf("动作 %s 的目标不能包含 device_id", action)
			}
		case ActionTunePower, ActionTuneFan, ActionTuneClocks, ActionTuneProfile:
			if !ValidDeviceID(t.DeviceID) {
				return nil, fmt.Errorf("动作 %s 需要有效 device_id", action)
			}
			if t.MinerID != "" {
				return nil, fmt.Errorf("动作 %s 的目标不能包含 miner_id", action)
			}
		case ActionTuneReset:
			if !ValidDeviceID(t.DeviceID) {
				return nil, fmt.Errorf("动作 tune_reset 的目标需要 host_id 与 device_id，或留空表示全部设备")
			}
			if t.MinerID != "" {
				return nil, fmt.Errorf("动作 tune_reset 的目标不能包含 miner_id")
			}
		}
		key := t.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	return out, nil
}

// ValidateParams performs the server-side coarse validation of operation
// parameters. The GPU Agent remains the final authority based on its probed
// hardware capabilities and configured guard rails.
func hasTuneFields(p OperationParams) bool {
	return p.Watts != nil || p.FanMode != "" || p.FanPercent != nil ||
		p.CoreOffsetMHz != nil || p.MemOffsetMHz != nil ||
		p.CoreClockLockMHz != nil || p.MemClockLockMHz != nil
}

func validateTuneFieldValues(p OperationParams) error {
	if p.Watts != nil && (*p.Watts < 50 || *p.Watts > 1200) {
		return errors.New("watts 必须在 50-1200 之间")
	}
	if p.FanMode != "" || p.FanPercent != nil {
		switch p.FanMode {
		case "":
			if p.FanPercent != nil {
				return errors.New("fan_percent 必须与 fan_mode 一起提供")
			}
		case "auto":
			if p.FanPercent != nil {
				return errors.New("auto 风扇模式不能同时指定 fan_percent")
			}
		case "manual":
			if p.FanPercent == nil || *p.FanPercent < 20 || *p.FanPercent > 100 {
				return errors.New("manual 风扇转速必须在 20-100 之间")
			}
		default:
			return errors.New("fan_mode 必须是 auto 或 manual")
		}
	}
	if p.CoreOffsetMHz != nil && (*p.CoreOffsetMHz < -500 || *p.CoreOffsetMHz > 300) {
		return errors.New("core_offset_mhz 必须在 -500 到 300 之间")
	}
	if p.MemOffsetMHz != nil && (*p.MemOffsetMHz < -1000 || *p.MemOffsetMHz > 1500) {
		return errors.New("mem_offset_mhz 必须在 -1000 到 1500 之间")
	}
	if p.CoreClockLockMHz != nil && (*p.CoreClockLockMHz < 300 || *p.CoreClockLockMHz > 3500) {
		return errors.New("core_clock_lock_mhz 必须在 300 到 3500 之间")
	}
	if p.MemClockLockMHz != nil && (*p.MemClockLockMHz < 400 || *p.MemClockLockMHz > 16000) {
		return errors.New("mem_clock_lock_mhz 必须在 400 到 16000 之间")
	}
	if !hasTuneFields(p) {
		return errors.New("至少需要一项调参参数")
	}
	return nil
}

func ValidateParams(action string, p OperationParams) error {
	if !IsAllowedAction(action) {
		return fmt.Errorf("不支持的动作: %q", action)
	}
	tuneFields := hasTuneFields(p)
	baseOK := p.TemplateID == "" && p.DelaySec == 0 && !tuneFields && p.ProfileText == ""
	switch action {
	case ActionRefresh, ActionMinerStart, ActionMinerStop, ActionMinerRestart:
		if !baseOK {
			return fmt.Errorf("动作 %s 不接受参数", action)
		}
	case ActionApplyTemplate:
		if !ValidTemplateID(p.TemplateID) {
			return errors.New("apply_template 需要有效 template_id")
		}
		if p.DelaySec != 0 || tuneFields || p.ProfileText != "" {
			return errors.New("apply_template 包含多余参数")
		}
	case ActionHostReboot:
		if p.DelaySec < 0 || p.DelaySec > 60 {
			return errors.New("host_reboot 的 delay_sec 必须在 0-60 秒之间")
		}
		if p.TemplateID != "" || tuneFields || p.ProfileText != "" {
			return errors.New("host_reboot 包含多余参数")
		}
	case ActionTunePower:
		if p.Watts == nil {
			return errors.New("tune_power_limit 需要 watts")
		}
		if p.TemplateID != "" || p.DelaySec != 0 || p.ProfileText != "" || p.FanMode != "" || p.FanPercent != nil ||
			p.CoreOffsetMHz != nil || p.MemOffsetMHz != nil || p.CoreClockLockMHz != nil || p.MemClockLockMHz != nil {
			return errors.New("tune_power_limit 包含多余参数")
		}
		return validateTuneFieldValues(p)
	case ActionTuneFan:
		if p.FanMode != "auto" && p.FanMode != "manual" {
			return errors.New("fan_mode 必须是 auto 或 manual")
		}
		if p.FanMode == "manual" {
			if p.FanPercent == nil || *p.FanPercent < 20 || *p.FanPercent > 100 {
				return errors.New("manual 风扇转速必须在 20-100 之间")
			}
		} else if p.FanPercent != nil {
			return errors.New("auto 风扇模式不能同时指定 fan_percent")
		}
		if p.TemplateID != "" || p.DelaySec != 0 || p.ProfileText != "" || p.Watts != nil ||
			p.CoreOffsetMHz != nil || p.MemOffsetMHz != nil || p.CoreClockLockMHz != nil || p.MemClockLockMHz != nil {
			return errors.New("tune_fan 包含多余参数")
		}
		return validateTuneFieldValues(p)
	case ActionTuneClocks:
		if p.CoreOffsetMHz == nil && p.MemOffsetMHz == nil {
			return errors.New("tune_clocks 至少需要一个频率偏移")
		}
		if p.TemplateID != "" || p.DelaySec != 0 || p.ProfileText != "" || p.Watts != nil || p.FanMode != "" || p.FanPercent != nil ||
			p.CoreClockLockMHz != nil || p.MemClockLockMHz != nil {
			return errors.New("tune_clocks 包含多余参数")
		}
		return validateTuneFieldValues(p)
	case ActionTuneProfile:
		if p.TemplateID != "" || p.DelaySec != 0 {
			return errors.New("tune_profile 不接受 template_id 或 delay_sec")
		}
		resolved, err := ResolveOperationParams(ActionTuneProfile, p)
		if err != nil {
			return err
		}
		return validateTuneFieldValues(resolved)
	case ActionTuneReset:
		if !baseOK {
			return errors.New("tune_reset 不接受参数")
		}
	}
	return nil
}

// NormalizeInventory returns a sanitized copy of the reported inventory:
// allowlisted fields only, bounded sizes, cleaned text, finite/plausible
// telemetry values, and deduplicated IDs. Invalid entries are dropped.
func NormalizeInventory(in *InventorySnapshot) *InventorySnapshot {
	if in == nil {
		return nil
	}
	out := &InventorySnapshot{CapturedAtTs: in.CapturedAtTs}
	seenHosts := make(map[string]bool)
	for _, h := range in.Hosts {
		if len(out.Hosts) >= MaxInventoryHosts {
			break
		}
		h.HostID = strings.TrimSpace(h.HostID)
		if !ValidHostID(h.HostID) || seenHosts[h.HostID] {
			continue
		}
		seenHosts[h.HostID] = true
		nh := GPUHost{
			HostID:       h.HostID,
			Hostname:     CleanText(h.Hostname, 64),
			DisplayName:  CleanText(h.DisplayName, 64),
			OSVersion:    CleanText(h.OSVersion, 80),
			AgentVersion: CleanText(h.AgentVersion, 40),
			UptimeSec:    maxInt64(h.UptimeSec, 0),
			MemTotalMB:   maxInt64(h.MemTotalMB, 0),
			MemUsedMB:    maxInt64(h.MemUsedMB, 0),
			LastSeenTs:   h.LastSeenTs,
			Online:       h.Online,
			Local:        h.Local,
			Capabilities: normalizeHostCapabilities(h.Capabilities),
		}
		if ip := net.ParseIP(CleanText(h.LANIP, 64)); ip != nil {
			nh.LANIP = ip.String()
		}
		seenGPUs := make(map[string]bool)
		for _, d := range h.GPUs {
			if len(nh.GPUs) >= MaxGPUsPerHost {
				break
			}
			d.DeviceID = strings.TrimSpace(d.DeviceID)
			if !ValidDeviceID(d.DeviceID) || seenGPUs[d.DeviceID] {
				continue
			}
			seenGPUs[d.DeviceID] = true
			nd := GPUDevice{
				DeviceID:      d.DeviceID,
				Vendor:        CleanText(d.Vendor, 32),
				Model:         CleanText(d.Model, 80),
				VRAMMB:        maxInt64(d.VRAMMB, 0),
				DriverVersion: CleanText(d.DriverVersion, 40),
				TempC:         sanitizeMetric(d.TempC, -40, 200),
				FanPct:        sanitizeMetric(d.FanPct, 0, 100),
				PowerW:        sanitizeMetric(d.PowerW, 0, 5000),
				PowerLimitW:   sanitizeMetric(d.PowerLimitW, 0, 5000),
				PowerMinW:     sanitizeMetric(d.PowerMinW, 0, 5000),
				PowerMaxW:     sanitizeMetric(d.PowerMaxW, 0, 5000),
				UtilPct:       sanitizeMetric(d.UtilPct, 0, 100),
				CoreClockMHz:  sanitizeMetric(d.CoreClockMHz, 0, 10000),
				MemClockMHz:   sanitizeMetric(d.MemClockMHz, 0, 10000),
				HashrateHS:    sanitizeMetric(d.HashrateHS, 0, 1e15),
				CoreOffsetMHz: sanitizeMetric(d.CoreOffsetMHz, -500, 300),
				MemOffsetMHz:  sanitizeMetric(d.MemOffsetMHz, -1000, 1500),
				FanMode:       normalizeFanMode(d.FanMode),
				OCState:       normalizeOCState(d.OCState),
				OCError:       CleanText(d.OCError, 200),
				OCUpdatedAt:   maxInt64(d.OCUpdatedAt, 0),
				TuningCaps:    normalizeTuningCaps(d.TuningCaps),
			}
			nh.GPUs = append(nh.GPUs, nd)
		}
		seenMiners := make(map[string]bool)
		for _, m := range h.Miners {
			if len(nh.Miners) >= MaxMinersPerHost {
				break
			}
			m.MinerID = strings.TrimSpace(m.MinerID)
			if !ValidMinerID(m.MinerID) || seenMiners[m.MinerID] {
				continue
			}
			kind := strings.ToLower(CleanText(m.Kind, 24))
			if !IsSupportedMinerKind(kind) {
				continue
			}
			seenMiners[m.MinerID] = true
			nm := GPUMinerInstance{
				MinerID:            m.MinerID,
				Kind:               kind,
				Name:               CleanText(m.Name, 64),
				Running:            m.Running,
				PID:                int(maxInt64(int64(m.PID), 0)),
				UptimeSec:          maxInt64(m.UptimeSec, 0),
				Algorithm:          CleanText(m.Algorithm, 48),
				HashrateHS:         sanitizeMetric(m.HashrateHS, 0, 1e15),
				PerGPUHashrateHS:   sanitizePerGPUHashrates(m.PerGPUHashrateHS),
				AcceptedShares:     sanitizeIntMetric(m.AcceptedShares),
				RejectedShares:     sanitizeIntMetric(m.RejectedShares),
				ActiveTemplateName: CleanText(m.ActiveTemplateName, 64),
				APIOK:              m.APIOK,
				EffectiveAPIURL:    sanitizeAPIEndpointDisplay(m.EffectiveAPIURL),
				LastErrorCode:      CleanText(m.LastErrorCode, 48),
			}
			if tid := strings.TrimSpace(m.ActiveTemplateID); ValidTemplateID(tid) {
				nm.ActiveTemplateID = tid
			}
			if m.PoolSummary != nil {
				nm.PoolSummary = &PoolSummary{
					PoolCount:       clampInt(m.PoolSummary.PoolCount, 0, 64),
					PoolHostMasked:  RedactPoolHost(m.PoolSummary.PoolHostMasked),
					ActivePoolIndex: clampInt(m.PoolSummary.ActivePoolIndex, 0, 63),
				}
			}
			nh.Miners = append(nh.Miners, nm)
		}
		out.Hosts = append(out.Hosts, nh)
	}
	// Normalize in place as well as returning the sanitized copy so callers may
	// use either convention.
	*in = *out
	return in
}

func normalizeHostCapabilities(c HostCapabilities) HostCapabilities {
	out := HostCapabilities{
		MinerControl:  c.MinerControl,
		TemplateApply: c.TemplateApply,
		HostReboot:    c.HostReboot,
		Tuning:        c.Tuning,
	}
	seen := map[string]bool{}
	for _, b := range c.TuningBackends {
		if len(out.TuningBackends) >= 8 {
			break
		}
		b = strings.ToLower(CleanText(b, 24))
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		out.TuningBackends = append(out.TuningBackends, b)
	}
	return out
}

func normalizeTuningCaps(c TuningCapabilities) TuningCapabilities {
	out := TuningCapabilities{
		PowerLimit:      normalizeTuningRange(c.PowerLimit, 0, 5000),
		Fan:             normalizeTuningRange(c.Fan, 0, 100),
		CoreClockOffset: normalizeTuningRange(c.CoreClockOffset, -500, 300),
		MemClockOffset:  normalizeTuningRange(c.MemClockOffset, -1000, 1500),
		CoreClockLock:   normalizeTuningRange(c.CoreClockLock, 300, 3500),
		MemClockLock:    normalizeTuningRange(c.MemClockLock, 400, 16000),
		Reset:           c.Reset,
	}
	return out
}

func normalizeTuningRange(r *TuningRange, absMin, absMax int64) *TuningRange {
	if r == nil {
		return nil
	}
	out := &TuningRange{
		Supported: r.Supported,
		Min:       clampInt64(r.Min, absMin, absMax),
		Max:       clampInt64(r.Max, absMin, absMax),
		Step:      clampInt64(r.Step, 0, 10000),
		Backend:   strings.ToLower(CleanText(r.Backend, 24)),
	}
	if out.Min > out.Max {
		out.Min, out.Max = out.Max, out.Min
	}
	if !out.Supported {
		out.Min, out.Max, out.Step = 0, 0, 0
	} else if out.Step == 0 {
		out.Step = 1
	}
	return out
}

func normalizeFanMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto", "manual":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func normalizeOCState(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "baseline", "applied", "failed":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

func sanitizeMetric(v *float64, min, max float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < min || *v > max {
		return nil
	}
	x := *v
	return &x
}

func sanitizePerGPUHashrates(in map[string]float64) map[string]float64 {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]float64, len(in))
	for k, v := range in {
		if len(out) >= MaxGPUsPerHost {
			break
		}
		key := CleanText(k, 32)
		if key == "" || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e15 {
			continue
		}
		out[key] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeAPIEndpointDisplay(raw string) string {
	s := CleanText(raw, 96)
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return CleanText(s, 64)
}

func sanitizeIntMetric(v *int64) *int64 {
	if v == nil || *v < 0 || *v > 1e15 {
		return nil
	}
	x := *v
	return &x
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func clampInt64(v, min, max int64) int64 {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func maxInt64(v, min int64) int64 {
	if v < min {
		return min
	}
	return v
}

func NormalizeTemplateSummaries(in []TemplateSummary) []TemplateSummary {
	out := make([]TemplateSummary, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, t := range in {
		if len(out) >= MaxTemplates {
			break
		}
		t.TemplateID = strings.TrimSpace(t.TemplateID)
		if !ValidTemplateID(t.TemplateID) || seen[t.TemplateID] {
			continue
		}
		kind := strings.ToLower(CleanText(t.MinerKind, 24))
		if !SupportsManagedTemplate(kind) {
			continue
		}
		seen[t.TemplateID] = true
		coin := strings.ToUpper(CleanText(t.Coin, 16))
		for _, r := range coin {
			if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
				coin = ""
				break
			}
		}
		out = append(out, TemplateSummary{
			TemplateID: t.TemplateID,
			Name:       CleanText(t.Name, 64),
			MinerKind:  kind,
			Coin:       coin,
			PoolCount:  clampInt(t.PoolCount, 0, 64),
		})
	}
	return out
}

// SafeError removes line breaks and clips arbitrary error text before it is
// persisted or logged.
func SafeError(s string) string { return CleanText(s, 160) }

// RedactPoolHost extracts only the host portion from a pool URL/worker string
// and partially masks it. Credentials, path, port and worker are discarded.
// Already masked values (containing "***") are returned cleaned as-is so the
// function can be applied defensively more than once.
func RedactPoolHost(raw string) string {
	s := strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	if s == "" {
		return ""
	}
	if strings.Contains(s, "***") {
		return CleanText(s, 128)
	}
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if s == "" {
		return ""
	}
	host := s
	if h, _, err := net.SplitHostPort(s); err == nil {
		host = h
	} else if strings.Count(s, ":") == 1 {
		host = strings.SplitN(s, ":", 2)[0]
	}
	host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if host == "" {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return fmt.Sprintf("%d.%d.*.*", v4[0], v4[1])
		}
		return "***"
	}
	for _, r := range host {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			continue
		}
		return ""
	}
	host = strings.Trim(host, ".")
	labels := strings.Split(host, ".")
	if len(labels) >= 2 {
		return maskFirstLabel(labels[0]) + "." + strings.Join(labels[1:], ".")
	}
	return maskFirstLabel(host)
}

func maskFirstLabel(label string) string {
	if label == "" {
		return "***"
	}
	return label[:1] + "***"
}
