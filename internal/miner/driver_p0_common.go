package miner

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var errBrandNotMatched = errors.New("response does not match brand")

func readOnlyP0Error(brand, action string) error {
	return fmt.Errorf("%s只读驱动（P0）暂不支持%s；写入能力待真机协议验证后再开放，请先使用品牌官方工具", BrandLabel(brand), action)
}

func readOnlyP1Error(brand, action string) error {
	return fmt.Errorf("%s只读驱动（P1）暂不支持%s；写入能力待真机协议验证后再开放，请先使用品牌官方工具", BrandLabel(brand), action)
}

func jsonValueMentions(v any, needles ...string) bool {
	switch t := v.(type) {
	case string:
		upper := strings.ToUpper(t)
		for _, n := range needles {
			if strings.Contains(upper, strings.ToUpper(n)) {
				return true
			}
		}
	case map[string]any:
		for _, item := range t {
			if jsonValueMentions(item, needles...) {
				return true
			}
		}
	case []any:
		for _, item := range t {
			if jsonValueMentions(item, needles...) {
				return true
			}
		}
	}
	return false
}

func applyNormalizedHashrate(snap *MinerSnapshot, rtGHS, avgGHS float64) {
	if rtGHS == 0 {
		rtGHS = avgGHS
	}
	applyNormalizedHashrateExact(snap, rtGHS, avgGHS)
}

func applyNormalizedHashrateExact(snap *MinerSnapshot, rtGHS, avgGHS float64) {
	snap.HashrateGHS = rtGHS
	snap.HashrateAvgGHS = avgGHS
	snap.HashrateRT, snap.HashUnit = FormatHashrateFromGHS(rtGHS)
	switch snap.HashUnit {
	case "TH/s":
		snap.HashrateAvg = avgGHS / 1000.0
	case "MH/s":
		snap.HashrateAvg = avgGHS * 1000.0
	default:
		snap.HashrateAvg = avgGHS
	}
}

func finiteJSONFloat(v any) (float64, bool) {
	var f float64
	switch t := v.(type) {
	case float64:
		f = t
	case int:
		f = float64(t)
	case int64:
		f = float64(t)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func validTemperature(v any) (float64, bool) {
	f, ok := finiteJSONFloat(v)
	if !ok || f <= 0 || f > 200 {
		return 0, false
	}
	return f, true
}

func firstPresentJSONFloat(m map[string]any, keys ...string) (float64, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return finiteJSONFloat(v)
		}
	}
	return 0, false
}
