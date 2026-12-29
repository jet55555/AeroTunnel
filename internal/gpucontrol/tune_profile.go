package gpucontrol

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ParseTuneProfile parses a one-line GPU tuning profile from common mining
// tools (hashrate.no / lolMiner / Rigel / SRBMiner / key=value forms) into the
// same structured OperationParams used by the whitelist validation path.
// Unknown options and malformed values are rejected; no shell is ever invoked.
func ParseTuneProfile(raw string) (OperationParams, error) {
	tokens, err := tokenizeTuneProfile(raw)
	if err != nil {
		return OperationParams{}, err
	}
	if len(tokens) == 0 {
		return OperationParams{}, errors.New("调参参数为空")
	}
	var out OperationParams
	seen := false
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.TrimSpace(tok) == "" {
			continue
		}
		var key, val string
		if strings.HasPrefix(tok, "-") {
			body := strings.TrimLeft(tok, "-")
			if eq := strings.IndexByte(body, '='); eq >= 0 {
				key, val = body[:eq], body[eq+1:]
			} else {
				key = body
				if i+1 >= len(tokens) {
					return OperationParams{}, fmt.Errorf("调参参数 %s 缺少值", tok)
				}
				i++
				val = tokens[i]
			}
		} else if eq := strings.IndexByte(tok, '='); eq >= 0 {
			key, val = tok[:eq], tok[eq+1:]
		} else {
			return OperationParams{}, fmt.Errorf("无法识别的调参项: %s", tok)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		key = strings.ReplaceAll(key, "_", "-")
		val = strings.TrimSpace(val)
		if key == "" || val == "" {
			return OperationParams{}, errors.New("调参项名称或数值为空")
		}
		switch {
		case strings.HasPrefix(key, "gpu-moffset"):
			key = "moff"
		case strings.HasPrefix(key, "gpu-mclock"):
			key = "mclk"
		case strings.HasPrefix(key, "gpu-plimit"):
			key = "pl"
		case strings.HasPrefix(key, "gpu-coffset"):
			key = "coff"
		case strings.HasPrefix(key, "gpu-cclock"):
			key = "cclk"
		}
		parseInt := func(label string) (int, error) {
			v, perr := strconv.Atoi(val)
			if perr != nil {
				return 0, fmt.Errorf("%s 必须是整数: %q", label, val)
			}
			return v, nil
		}
		switch key {
		case "pl", "power", "power-limit", "plimit":
			v, perr := parseInt("功耗墙")
			if perr != nil {
				return OperationParams{}, perr
			}
			out.Watts = &v
		case "coff", "cclock", "core-offset", "coffset":
			v, perr := parseInt("核心偏移")
			if perr != nil {
				return OperationParams{}, perr
			}
			out.CoreOffsetMHz = &v
		case "moff", "mclock", "mem-offset", "moffset":
			v, perr := parseInt("显存偏移")
			if perr != nil {
				return OperationParams{}, perr
			}
			out.MemOffsetMHz = &v
		case "cclk", "lock-cclock", "core-clock-lock", "lock-core-clock":
			v, perr := parseInt("核心锁频")
			if perr != nil {
				return OperationParams{}, perr
			}
			out.CoreClockLockMHz = &v
		case "mclk", "lock-mclock", "mem-clock-lock", "lock-mem-clock":
			v, perr := parseInt("显存锁频")
			if perr != nil {
				return OperationParams{}, perr
			}
			out.MemClockLockMHz = &v
		case "fan", "fan-speed":
			if strings.EqualFold(val, "auto") {
				out.FanMode = "auto"
				out.FanPercent = nil
			} else {
				v, perr := parseInt("风扇")
				if perr != nil {
					return OperationParams{}, perr
				}
				out.FanMode = "manual"
				out.FanPercent = &v
			}
		default:
			return OperationParams{}, fmt.Errorf("不支持的调参参数: %s", key)
		}
		seen = true
	}
	if !seen {
		return OperationParams{}, errors.New("未识别到支持的调参参数")
	}
	return out, nil
}

func tokenizeTuneProfile(raw string) ([]string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	var out []string
	var cur strings.Builder
	var quote rune
	hasToken := false
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			hasToken = true
			continue
		}
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			if hasToken {
				out = append(out, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteRune(r)
		hasToken = true
	}
	if quote != 0 {
		return nil, errors.New("调参参数引号未闭合")
	}
	if hasToken {
		out = append(out, cur.String())
	}
	return out, nil
}

// ResolveOperationParams expands a tune_profile raw profile_text into the
// structured whitelist fields before validation. Non-profile actions reject
// profile_text so raw text never bypasses field checks.
func ResolveOperationParams(action string, p OperationParams) (OperationParams, error) {
	if action != ActionTuneProfile {
		if strings.TrimSpace(p.ProfileText) != "" {
			return p, errors.New("profile_text 仅支持 tune_profile")
		}
		return p, nil
	}
	if strings.TrimSpace(p.ProfileText) == "" {
		return p, nil
	}
	if p.Watts != nil || p.FanMode != "" || p.FanPercent != nil || p.CoreOffsetMHz != nil ||
		p.MemOffsetMHz != nil || p.CoreClockLockMHz != nil || p.MemClockLockMHz != nil {
		return p, errors.New("profile_text 不能与结构化调参字段同时使用")
	}
	parsed, err := ParseTuneProfile(p.ProfileText)
	if err != nil {
		return p, err
	}
	p.Watts = parsed.Watts
	p.FanMode = parsed.FanMode
	p.FanPercent = parsed.FanPercent
	p.CoreOffsetMHz = parsed.CoreOffsetMHz
	p.MemOffsetMHz = parsed.MemOffsetMHz
	p.CoreClockLockMHz = parsed.CoreClockLockMHz
	p.MemClockLockMHz = parsed.MemClockLockMHz
	p.ProfileText = ""
	return p, nil
}
