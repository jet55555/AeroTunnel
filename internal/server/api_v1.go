package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
)

const (
	readonlyAPIKeyPrefix = "atk_"
	readonlyAPIKeyBytes  = 24 // 48 hex chars after the prefix
	readonlyAPIMaxLogs   = 1000
)

// newReadonlyAPIKey mints a key and returns it once. Only the SHA-256 hash and a
// short hint are persisted, so the plaintext can never be recovered from config.
func newReadonlyAPIKey() (key, hash, hint string) {
	key = readonlyAPIKeyPrefix + atcrypto.GenerateRandomHex(readonlyAPIKeyBytes)
	sum := sha256.Sum256([]byte(key))
	return key, hex.EncodeToString(sum[:]), key[:len(readonlyAPIKeyPrefix)+4]
}

// readonlyAPIKeyMatches compares the presented key against the stored hash in
// constant time so timing cannot be used to guess the key.
func readonlyAPIKeyMatches(key, wantHex string) bool {
	if key == "" || wantHex == "" {
		return false
	}
	sum := sha256.Sum256([]byte(key))
	got := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(strings.ToLower(wantHex))) == 1
}

// readonlyAPIIPAllowed enforces the optional source allowlist. Empty means any IP.
// Entries may be plain addresses, CIDR blocks, or "localhost".
func readonlyAPIIPAllowed(remoteAddr, list string) bool {
	list = strings.TrimSpace(list)
	if list == "" {
		return true
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	fields := strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	for _, raw := range fields {
		if strings.Contains(raw, "/") {
			if _, cidr, err := net.ParseCIDR(raw); err == nil && cidr.Contains(ip) {
				return true
			}
			continue
		}
		if strings.EqualFold(raw, "localhost") {
			if ip.IsLoopback() {
				return true
			}
			continue
		}
		if other := net.ParseIP(raw); other != nil && other.Equal(ip) {
			return true
		}
	}
	return false
}

func readonlyAPIBearerKey(r *http.Request) string {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(hdr, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer "))
}

// maskWallet keeps the first and last 4 characters so a monitoring dashboard can
// still tell wallets apart without exposing the full address.
func maskWallet(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 10 {
		return "****"
	}
	return s[:4] + "****" + s[len(s)-4:]
}

// serveAPIV1 handles the read-only integration API. It is deliberately separate
// from the cookie-session panel routes: GET/HEAD only, bearer key only, and a
// plain 404 while disabled so scanners cannot confirm the route exists.
// Returns true when the request was handled (or rejected) here.
func (p *PanelServer) serveAPIV1(w http.ResponseWriter, r *http.Request, path string) bool {
	if path != "/api/v1" && !strings.HasPrefix(path, "/api/v1/") {
		return false
	}

	p.cfg.RLock()
	enabled := p.cfg.Web.APIReadonlyEnabled
	hash := p.cfg.Web.APIReadonlyHash
	ips := p.cfg.Web.APIReadonlyIPs
	p.cfg.RUnlock()

	if !enabled || hash == "" {
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "只读接口仅支持 GET"})
		return true
	}
	if !readonlyAPIIPAllowed(r.RemoteAddr, ips) {
		p.logger.Warn("api", "只读 API 来源被拒绝: ip=%s", r.RemoteAddr)
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "来源 IP 不在白名单"})
		return true
	}
	if !readonlyAPIKeyMatches(readonlyAPIBearerKey(r), hash) {
		p.logger.Warn("api", "只读 API 鉴权失败: ip=%s", r.RemoteAddr)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "API Key 无效"})
		return true
	}

	switch path {
	case "/api/v1", "/api/v1/status":
		p.apiV1Status(w, r)
	case "/api/v1/sessions":
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"sessions": p.manager.ListSessions(),
		})
	case "/api/v1/rules":
		p.apiV1Rules(w, r)
	case "/api/v1/logs":
		limit := 200
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				limit = n
			}
		}
		if limit > readonlyAPIMaxLogs {
			limit = readonlyAPIMaxLogs
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"logs": p.logger.List(limit),
		})
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "未知接口"})
	}
	return true
}

func (p *PanelServer) apiV1Status(w http.ResponseWriter, r *http.Request) {
	sessions := p.manager.ListSessions()
	var sub, acc, rej, feeSub, feeAcc uint64
	var realtime float64
	rejectReasons := make(map[string]uint64, 8)
	for _, s := range sessions {
		sub += s.SharesSubmitted
		acc += s.SharesAccepted
		rej += s.SharesRejected
		feeSub += s.FeeSharesSub
		feeAcc += s.FeeSharesAcc
		realtime += s.HashrateHS
		for k, v := range s.RejectReasons {
			rejectReasons[k] += v
		}
	}
	summary := p.manager.HashrateSummary(realtime)

	ruleStats := p.manager.AllRuleStats()
	var mainWork, feeWork float64
	var collisions int64
	for _, rs := range ruleStats {
		mainWork += rs.MainWorkHashes
		feeWork += rs.CustomFeeWorkHashes
		collisions += rs.FeeWindowCollisions
	}
	measured := 0.0
	if total := mainWork + feeWork; total > 0 {
		measured = feeWork * 100.0 / total
	}

	p.cfg.RLock()
	rules := make([]config.ForwardRule, len(p.cfg.Rules))
	copy(rules, p.cfg.Rules)
	p.cfg.RUnlock()

	enabledRules := 0
	var weightedNum, weightedDen float64
	for _, rl := range rules {
		if !rl.Enabled {
			continue
		}
		enabledRules++
		rulePct := 0.0
		if config.NormalizeRuleMode(rl.Mode) != "tp" {
			for _, fw := range rl.FeeWallets {
				if fw.Percent > 0 {
					rulePct += fw.Percent
				}
			}
		}
		if rs, ok := ruleStats[rl.ID]; ok && rs.Hashrate15mHS > 0 {
			weightedNum += rs.Hashrate15mHS * rulePct
			weightedDen += rs.Hashrate15mHS
		}
	}
	configured := 0.0
	if weightedDen > 0 {
		configured = weightedNum / weightedDen
	}
	feePct := configured
	if feePct <= 0 {
		feePct = measured
	}
	base, baseSrc := pickFeeBaseHash(summary, realtime)
	metrics := p.manager.Metrics()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":              true,
		"version":         p.version,
		"generated_at_ts": time.Now().UnixMilli(),
		"metrics": map[string]any{
			"uptime_sec":    metrics.UptimeSec,
			"active_conns":  metrics.ActiveConns,
			"tunnel_conns":  metrics.TunnelConns,
			"bytes_up":      metrics.BytesUp,
			"bytes_down":    metrics.BytesDown,
			"devices":       len(sessions),
			"rules_enabled": enabledRules,
			"rules_total":   len(rules),
		},
		"hashrate": map[string]any{
			"realtime_hs": summary.RealtimeHS,
			"avg_15m_hs":  summary.Avg15mHS,
			"avg_24h_hs":  summary.Avg24hHS,
		},
		"shares": map[string]any{
			"submitted":      sub,
			"accepted":       acc,
			"rejected":       rej,
			"fee_submitted":  feeSub,
			"fee_accepted":   feeAcc,
			"reject_reasons": rejectReasons,
		},
		"fee": map[string]any{
			"configured_percent": configured,
			"measured_percent":   measured,
			"hashrate_hs":        base * feePct / 100.0,
			"hashrate_base":      baseSrc,
			"window_collisions":  collisions,
		},
		"tunnel": p.tunnel.Status(),
	})
}

func (p *PanelServer) apiV1Rules(w http.ResponseWriter, r *http.Request) {
	p.cfg.RLock()
	rules := make([]config.ForwardRule, len(p.cfg.Rules))
	copy(rules, p.cfg.Rules)
	p.cfg.RUnlock()

	out := make([]map[string]any, 0, len(rules))
	for _, rl := range rules {
		wallets := make([]map[string]any, 0, len(rl.FeeWallets))
		for _, fw := range rl.FeeWallets {
			wallets = append(wallets, map[string]any{
				"percent": fw.Percent,
				"wallet":  maskWallet(fw.Wallet),
				"worker":  fw.Worker,
				"pool":    fw.PoolAddr,
			})
		}
		out = append(out, map[string]any{
			"id":               rl.ID,
			"name":             rl.Name,
			"enabled":          rl.Enabled,
			"listen_port":      rl.ListenPort,
			"mode":             config.NormalizeRuleMode(rl.Mode),
			"currency":         rl.Currency,
			"protocol":         rl.Protocol,
			"primary_upstream": rl.PrimaryUpstream,
			"backup_upstream":  rl.BackupUpstream,
			"max_connections":  rl.MaxConnections,
			"fee_wallets":      wallets,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": out})
}
