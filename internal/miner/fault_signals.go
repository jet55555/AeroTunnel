package miner

import (
	"context"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/fault"
)

// ensureFaultSignals lazily allocates optional evidence extracted from vendor
// telemetry. It never participates in device writes or credential handling.
func ensureFaultSignals(snap *MinerSnapshot) *fault.Signals {
	if snap.faultSignals == nil {
		snap.faultSignals = &fault.Signals{}
	}
	return snap.faultSignals
}

func addVendorAlert(snap *MinerSnapshot, field, code, source string) {
	field = strings.TrimSpace(field)
	code = strings.TrimSpace(code)
	if snap == nil || field == "" || code == "" {
		return
	}
	s := ensureFaultSignals(snap)
	for _, existing := range s.VendorAlerts {
		if existing.Field == field && existing.Code == code && existing.Source == source {
			return
		}
	}
	if len(s.VendorAlerts) >= 32 {
		return
	}
	s.VendorAlerts = append(s.VendorAlerts, fault.VendorAlert{Field: field, Code: code, Source: source})
}

func markPoolsKnown(snap *MinerSnapshot) {
	if snap != nil {
		ensureFaultSignals(snap).PoolsKnown = true
	}
}

func signalBoolValue(raw any) (bool, bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case float64:
		if v == 1 {
			return true, true
		}
		if v == 0 {
			return false, true
		}
	case int:
		if v == 1 {
			return true, true
		}
		if v == 0 {
			return false, true
		}
	case int64:
		if v == 1 {
			return true, true
		}
		if v == 0 {
			return false, true
		}
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on", "complete", "completed", "done", "ok", "pass", "passed":
			return true, true
		case "0", "false", "no", "off", "incomplete", "pending", "running", "fail", "failed", "error":
			return false, true
		}
	}
	return false, false
}

func optionalBoolFromMap(m map[string]any, keys ...string) *bool {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok {
			continue
		}
		if v, valid := signalBoolValue(raw); valid {
			return &v
		}
	}
	return nil
}

func optionalIntFromMap(m map[string]any, keys ...string) *int {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok {
			continue
		}
		f, valid := finiteJSONFloat(raw)
		if !valid || f < 0 || f > 1e12 {
			continue
		}
		v := int(f)
		return &v
	}
	return nil
}

func normalizedFieldKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var waterInletAliases = map[string]bool{
	"inlettemp": true, "inlettemperature": true, "waterinlettemp": true, "waterinlettemperature": true,
	"waterintemp": true, "waterintemperature": true, "watertempin": true, "coolantinlettemp": true,
	"coolantintemp": true, "coolanttemperaturein": true, "waterintempc": true,
}

var waterOutletAliases = map[string]bool{
	"outlettemp": true, "outlettemperature": true, "wateroutlettemp": true, "wateroutlettemperature": true,
	"waterouttemp": true, "waterouttemperature": true, "watertempout": true, "coolantoutlettemp": true,
	"coolantouttemp": true, "coolanttemperatureout": true, "waterouttempc": true,
}

// applyWaterSignalFromMap extracts optional water inlet/outlet temperatures
// when a firmware actually exposes them. Field aliases are explicit; absent
// fields remain unknown rather than being guessed from ambient/board temps.
func applyWaterSignalFromMap(snap *MinerSnapshot, m map[string]any) {
	if snap == nil || len(m) == 0 {
		return
	}
	var inlet, outlet *float64
	for key, raw := range m {
		k := normalizedFieldKey(key)
		isIn := waterInletAliases[k]
		isOut := waterOutletAliases[k]
		if !isIn && !isOut {
			continue
		}
		t, ok := validTemperature(raw)
		if !ok || t > 150 {
			continue
		}
		v := t
		if isIn && inlet == nil {
			inlet = &v
		}
		if isOut && outlet == nil {
			v2 := t
			outlet = &v2
		}
	}
	if inlet != nil || outlet != nil {
		s := ensureFaultSignals(snap)
		if inlet != nil {
			s.WaterInletC = inlet
		}
		if outlet != nil {
			s.WaterOutletC = outlet
		}
	}
}

// applyIceRiverStatusSignals preserves raw false booleans for the shared
// fault engine. Missing or non-boolean fields are ignored.
func applyIceRiverStatusSignals(snap *MinerSnapshot, data map[string]any) {
	if snap == nil || len(data) == 0 {
		return
	}
	applyWaterSignalFromMap(snap, data)
	for _, key := range []string{"online", "powstate", "netstate", "fanstate"} {
		raw, exists := data[key]
		if !exists {
			continue
		}
		value, valid := iceRiverBoolValue(raw)
		if !valid || value {
			continue
		}
		addVendorAlert(snap, key, strconv.FormatBool(value), "IceRiver userpanel")
	}
}

// applyBitdeerStatusSignals records raw telemetry strings; semantic decoding
// stays in internal/fault so the client and a future server use the same rules.
func applyBitdeerStatusSignals(snap *MinerSnapshot, stats map[string]any) {
	if snap == nil || len(stats) == 0 {
		return
	}
	applyWaterSignalFromMap(snap, stats)
	if ec := strings.TrimSpace(jsonStr(stats, "Error Code")); ec != "" {
		addVendorAlert(snap, "Error Code", ec, "SealMiner stats")
	}
	if raw, ok := stats["PSU Error"]; ok {
		pe := strings.TrimSpace(jsonStr(stats, "PSU Error"))
		if pe == "" {
			switch v := raw.(type) {
			case float64:
				pe = strconv.FormatInt(int64(v), 10)
			case int:
				pe = strconv.Itoa(v)
			case int64:
				pe = strconv.FormatInt(v, 10)
			}
		}
		if pe != "" && !fault.IsZeroVendorValue(pe) {
			addVendorAlert(snap, "PSU Error", pe, "SealMiner stats")
		}
	}
	if pm := strings.TrimSpace(jsonStr(stats, "PM State")); pm != "" && !strings.EqualFold(pm, "Running") {
		addVendorAlert(snap, "PM State", pm, "SealMiner stats")
	}
	if m := strings.TrimSpace(jsonStr(stats, "Mining Mode")); m != "" {
		ensureFaultSignals(snap).RawPowerMode = m
	}
}

// applyWhatsMinerStatusSignals extracts optional summary fields without extra
// network requests. Any absent field remains absent (pointer nil).
func applyWhatsMinerStatusSignals(snap *MinerSnapshot, summary, msg map[string]any) {
	if snap == nil {
		return
	}
	maps := []map[string]any{}
	if len(summary) > 0 {
		maps = append(maps, summary)
	}
	if len(msg) > 0 && msg != nil {
		maps = append(maps, msg)
	}
	s := ensureFaultSignals(snap)
	for _, m := range maps {
		if s.UpfreqComplete == nil {
			s.UpfreqComplete = optionalBoolFromMap(m, "UpfreqCompleted", "Upfreq Completed", "Upfreq Complete", "UpfreqComplete", "upfreq_complete")
		}
		if s.EffectiveChips == nil {
			s.EffectiveChips = optionalIntFromMap(m, "Effective Chips", "EffectiveChips", "effective_chips")
		}
		if s.PowerLimitW == nil {
			s.PowerLimitW = optionalIntFromMap(m, "Power Limit", "PowerLimit", "Power Limit W")
		}
		if s.RawPowerMode == "" {
			if raw := strings.TrimSpace(jsonStr(m, "Power Mode", "power_mode", "PowerMode")); raw != "" {
				s.RawPowerMode = raw
			}
		}
		applyWaterSignalFromMap(snap, m)
	}
}

const whatsMinerErrorProbeIntervalMs = int64(60 * time.Second / time.Millisecond)

// attachWhatsMinerErrorCodes adds best-effort error_code telemetry to the
// snapshot. The extra read-only command is throttled to at most once per
// minute per driver instance; failures are ignored and never fail the poll.
func (d *WhatsMinerDriver) attachWhatsMinerErrorCodes(ctx context.Context, ip string, snap *MinerSnapshot) {
	if d == nil || snap == nil {
		return
	}
	now := time.Now().UnixMilli()
	d.faultMu.Lock()
	if d.lastErrProbeByIP == nil {
		d.lastErrProbeByIP = make(map[string]int64)
	}
	if d.lastErrCodesByIP == nil {
		d.lastErrCodesByIP = make(map[string][]string)
	}
	lastProbe := d.lastErrProbeByIP[ip]
	due := lastProbe == 0 || now-lastProbe >= whatsMinerErrorProbeIntervalMs
	if due {
		d.lastErrProbeByIP[ip] = now
	}
	codes := append([]string(nil), d.lastErrCodesByIP[ip]...)
	d.faultMu.Unlock()
	if due {
		resp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_error_code"})
		if err == nil && len(resp) > 0 {
			newCodes := whatsMinerErrorCodes(resp)
			d.faultMu.Lock()
			d.lastErrCodesByIP[ip] = newCodes
			d.faultMu.Unlock()
			codes = append([]string(nil), newCodes...)
		}
	}
	for _, code := range codes {
		addVendorAlert(snap, "get_error_code", code, "WhatsMiner 4028")
	}
}

// whatsMinerErrorCodes recursively extracts raw error_code values from the
// get_error_code response, whose envelope differs across API versions.
func whatsMinerErrorCodes(resp map[string]any) []string {
	var codes []string
	seen := map[string]bool{}
	addCode := func(raw string) {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ';' || r == '|' || r == ' '
		}) {
			part = strings.Trim(part, "`'\"()[]{}")
			if part == "" || fault.IsZeroVendorValue(part) || seen[part] {
				continue
			}
			seen[part] = true
			codes = append(codes, part)
		}
	}
	var collect func(v any)
	collect = func(v any) {
		switch x := v.(type) {
		case string:
			addCode(x)
		case float64:
			addCode(strconv.FormatInt(int64(x), 10))
		case int:
			addCode(strconv.Itoa(x))
		case int64:
			addCode(strconv.FormatInt(x, 10))
		case []any:
			for _, item := range x {
				collect(item)
			}
		case map[string]any:
			for _, item := range x {
				collect(item)
			}
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, val := range t {
				lk := strings.ToLower(strings.TrimSpace(k))
				if lk == "error_code" || lk == "errorcode" || strings.HasPrefix(lk, "error_code") || strings.HasPrefix(lk, "errorcode") {
					collect(val)
					continue
				}
				if lk == "msg" || lk == "error" {
					walk(val)
				}
			}
		case []any:
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(resp)
	return codes
}
