package fleetcontrol

import (
	"errors"
	"fmt"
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

func ValidAgentID(s string) bool   { return validIDText(s, 8, 80) }
func ValidSiteID(s string) bool    { return validIDText(s, 8, 80) }
func ValidRequestID(s string) bool { return validIDText(s, 8, 100) }
func ValidOperationID(s string) bool {
	return validIDText(s, 8, 80)
}

func ValidPublicKeyText(s string) bool {
	_, err := DecodePublicKey(s)
	return err == nil
}

// NormalizeTargets validates IPv4 targets, removes duplicates, and preserves
// request order. The Stage A per-task cap is MaxTargetsPerOp.
func NormalizeTargets(input []string) ([]string, error) {
	if len(input) == 0 {
		return nil, errors.New("至少选择一台目标矿机")
	}
	if len(input) > MaxTargetsPerOp {
		return nil, fmt.Errorf("单个任务最多 %d 台矿机", MaxTargetsPerOp)
	}
	out := make([]string, 0, len(input))
	seen := make(map[string]bool, len(input))
	for _, raw := range input {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("目标 IPv4 地址无效: %q", raw)
		}
		norm := ip.To4().String()
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	if len(out) == 0 {
		return nil, errors.New("至少选择一台目标矿机")
	}
	return out, nil
}

// NormalizeInventory validates and normalizes the allowlisted inventory
// fields. Unknown/extra JSON fields have already been discarded by unmarshal.
func NormalizeInventory(in *InventorySnapshot) (*InventorySnapshot, error) {
	if in == nil {
		return nil, nil
	}
	if len(in.Miners) > MaxInventoryItems {
		return nil, fmt.Errorf("库存矿机数量超过上限 %d", MaxInventoryItems)
	}
	out := &InventorySnapshot{CapturedAtTs: in.CapturedAtTs}
	seen := make(map[string]bool, len(in.Miners))
	for i, m := range in.Miners {
		ip := net.ParseIP(strings.TrimSpace(m.IP))
		if ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("库存第 %d 台矿机 IP 无效", i+1)
		}
		m.IP = ip.To4().String()
		if seen[m.IP] {
			return nil, fmt.Errorf("库存包含重复 IP: %s", m.IP)
		}
		seen[m.IP] = true
		m.MAC = CleanText(m.MAC, 32)
		m.Brand = CleanText(m.Brand, 48)
		m.Model = CleanText(m.Model, 80)
		m.Firmware = CleanText(m.Firmware, 80)
		m.Status = CleanText(m.Status, 24)
		m.PowerMode = CleanText(m.PowerMode, 24)
		m.Tag = CleanText(m.Tag, 64)
		m.Coin = normalizeInventoryCoin(m.Coin)
		m.Pool = normalizeInventoryPool(m.Pool)
		m.Network = normalizeInventoryNetwork(m.Network, m.IP)
		if m.HashrateGHS < 0 || m.RatedHashGHS < 0 || m.TempChipMax < -100 || m.TempChipMax > 1000 || m.PowerWatts < 0 || m.UptimeSec < 0 {
			return nil, fmt.Errorf("库存第 %d 台矿机遥测数值无效", i+1)
		}
		out.Miners = append(out.Miners, m)
	}
	return out, nil
}

func normalizeInventoryCoin(raw string) string {
	s := strings.ToUpper(CleanText(raw, 16))
	if s == "" {
		return ""
	}
	for _, r := range s {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return ""
		}
	}
	return s
}

func normalizeInventoryPool(p *InventoryPool) *InventoryPool {
	if p == nil {
		return nil
	}
	url := CleanText(p.URL, 300)
	if url == "" || strings.ContainsAny(url, " \t\r\n") {
		return nil
	}
	return &InventoryPool{URL: url, WorkerTemplate: CleanText(p.WorkerTemplate, 256)}
}

func normalizeInventoryNetwork(n *InventoryNetwork, fallbackIP string) *InventoryNetwork {
	if n == nil {
		return nil
	}
	out := &InventoryNetwork{}
	mode := strings.ToLower(CleanText(n.Mode, 16))
	if mode == "dhcp" || mode == "static" {
		out.Mode = mode
	}
	ipv4 := func(raw string) string {
		s := CleanText(raw, 64)
		ip := net.ParseIP(s)
		if ip == nil || ip.To4() == nil {
			return ""
		}
		return ip.To4().String()
	}
	out.IP = ipv4(n.IP)
	if out.IP == "" {
		out.IP = fallbackIP
	}
	if raw := CleanText(n.Netmask, 64); raw != "" {
		if ip := net.ParseIP(raw).To4(); ip != nil {
			if ones, bits := net.IPMask(ip).Size(); bits == 32 && ones > 0 {
				out.Netmask = net.IP(ip).String()
			}
		}
	}
	out.Gateway = ipv4(n.Gateway)
	for _, raw := range n.DNS {
		if len(out.DNS) >= 2 {
			break
		}
		v := ipv4(raw)
		if v == "" {
			continue
		}
		dup := false
		for _, existing := range out.DNS {
			if existing == v {
				dup = true
				break
			}
		}
		if !dup {
			out.DNS = append(out.DNS, v)
		}
	}
	out.Hostname = CleanText(n.Hostname, 63)
	if out.Mode == "" && out.IP == "" && out.Netmask == "" && out.Gateway == "" && len(out.DNS) == 0 && out.Hostname == "" {
		return nil
	}
	return out
}

func ValidEnrollmentToken(token string) bool {
	return strings.HasPrefix(token, "fct_") && len(token) >= 40 && len(token) <= 80 && utf8.ValidString(token)
}

// SafeAuditError removes line breaks and clips arbitrary error text before it
// is persisted or logged.
func SafeAuditError(err error) string {
	if err == nil {
		return ""
	}
	return CleanText(err.Error(), 160)
}
