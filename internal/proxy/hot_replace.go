package proxy

import (
	"encoding/json"
	"net"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/config"
)

const (
	ownerWalletTTL        = 24 * time.Hour
	ownerWalletMaxEntries = 16384
)

type ownerWalletEntry struct {
	wallet    string
	fullLogin string
	ambiguous bool // true if >1 distinct whitelisted wallets share the same IP (shared NAT)
	updatedAt time.Time
}

// ownerWalletCache remembers which legitimate whitelisted customer wallet owns each miner IP
// on a forwarding rule. When a miner's firmware opens a separate connection with a hidden
// devfee wallet, the proxy can return the hijacked hashrate directly to that customer's own wallet.
type ownerWalletCache struct {
	mu      sync.RWMutex
	entries map[string]ownerWalletEntry
}

func normalizeMinerIP(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(addr); err == nil && host != "" {
		return host
	}
	return addr
}

func (c *ownerWalletCache) Record(clientAddr, origLogin string, now time.Time) {
	if c == nil {
		return
	}
	ip := normalizeMinerIP(clientAddr)
	login := strings.TrimSpace(origLogin)
	wallet := extractClientWallet(login)
	if ip == "" || wallet == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]ownerWalletEntry, 64)
	}
	if len(c.entries) >= ownerWalletMaxEntries {
		cutoff := now.Add(-ownerWalletTTL)
		for k, v := range c.entries {
			if v.updatedAt.Before(cutoff) {
				delete(c.entries, k)
			}
		}
		if len(c.entries) >= ownerWalletMaxEntries {
			// Still full: drop an arbitrary entry to stay strictly bounded.
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	if prev, ok := c.entries[ip]; ok && now.Sub(prev.updatedAt) <= ownerWalletTTL {
		if prev.ambiguous || !strings.EqualFold(prev.wallet, wallet) {
			// Multiple distinct legitimate customer wallets share this IP (e.g. shared NAT):
			// mark ambiguous so cross-connection returns never credit the wrong customer.
			c.entries[ip] = ownerWalletEntry{ambiguous: true, updatedAt: now}
			return
		}
	}
	c.entries[ip] = ownerWalletEntry{
		wallet:    wallet,
		fullLogin: login,
		ambiguous: false,
		updatedAt: now,
	}
}

func (c *ownerWalletCache) Lookup(clientAddr string, now time.Time) (string, bool) {
	if c == nil {
		return "", false
	}
	ip := normalizeMinerIP(clientAddr)
	if ip == "" {
		return "", false
	}
	c.mu.RLock()
	e, ok := c.entries[ip]
	c.mu.RUnlock()
	if !ok || e.ambiguous || e.fullLogin == "" || now.Sub(e.updatedAt) > ownerWalletTTL {
		return "", false
	}
	return e.fullLogin, true
}

// hotReplaceSession tracks per-connection owner state and links to the rule's miner-IP cache.
type hotReplaceSession struct {
	clientAddr     string
	cache          *ownerWalletCache
	connOwnerLogin string // last legitimate whitelisted login seen on this exact TCP connection
	nowFn          func() time.Time
	onShielded     func(origLogin, returnedLogin string, viaOwnerMemory bool)
}

func (m *Manager) newHotReplaceSession(runner *ruleRunner, sess *activeSession) *hotReplaceSession {
	if runner == nil {
		return nil
	}
	clientAddr := ""
	if sess != nil {
		clientAddr = sess.clientAddr
	}
	ruleName := runner.rule.Name
	listenPort := runner.rule.ListenPort
	return &hotReplaceSession{
		clientAddr: clientAddr,
		cache:      &runner.ownerWallets,
		onShielded: func(origLogin, returnedLogin string, viaOwnerMemory bool) {
			if m == nil || m.logger == nil {
				return
			}
			if viaOwnerMemory {
				m.logger.Warn("shield", "规则 [%s:%d] 拦截疑似固件抽水钱包 %s (来源 %s)，已自动返还至原客户钱包 %s",
					ruleName, listenPort, origLogin, normalizeMinerIP(clientAddr), returnedLogin)
			}
		},
	}
}

func (s *hotReplaceSession) now() time.Time {
	if s != nil && s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

func (s *hotReplaceSession) recordLegitimate(origLogin string) {
	if s == nil {
		return
	}
	login := strings.TrimSpace(origLogin)
	if login == "" {
		return
	}
	s.connOwnerLogin = login
	if s.cache != nil {
		s.cache.Record(s.clientAddr, login, s.now())
	}
}

func (s *hotReplaceSession) lookupOwnerLogin() (string, bool) {
	if s == nil {
		return "", false
	}
	// 1. Exact same TCP connection always has highest precision (even behind shared NAT).
	if s.connOwnerLogin != "" {
		return s.connOwnerLogin, true
	}
	// 2. Unambiguous miner IP (exact per-miner LAN IP over ATTP tunnel or direct IP).
	if s.cache != nil {
		return s.cache.Lookup(s.clientAddr, s.now())
	}
	return "", false
}

func splitWalletTokens(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func effectiveHotReplaceRules(rule config.ForwardRule) []config.HotReplaceRule {
	if !rule.HotReplaceEnabled {
		return nil
	}
	if len(rule.HotReplaceRules) > 0 {
		out := make([]config.HotReplaceRule, 0, len(rule.HotReplaceRules))
		for _, hr := range rule.HotReplaceRules {
			w := strings.TrimSpace(hr.Wallet)
			if w == "" {
				continue
			}
			out = append(out, config.HotReplaceRule{
				Match:  strings.TrimSpace(hr.Match),
				Wallet: w,
				Worker: strings.TrimSpace(hr.Worker),
			})
		}
		return out
	}
	if w := strings.TrimSpace(rule.HotReplaceWallet); w != "" {
		return []config.HotReplaceRule{{
			Match:  strings.TrimSpace(rule.HotReplaceMatch),
			Wallet: w,
			Worker: strings.TrimSpace(rule.HotReplaceWorker),
		}}
	}
	return nil
}

func hasNonEmptyWhitelist(whitelist []string) bool {
	for _, item := range whitelist {
		if len(splitWalletTokens(item)) > 0 {
			return true
		}
	}
	return false
}

// isWhitelistedWallet returns true when orig matches any configured legitimate wallet name.
// Matching checks both the wallet prefix (before '.') and exact full login, case-insensitively.
func isWhitelistedWallet(orig string, whitelist []string) bool {
	if len(whitelist) == 0 {
		return false
	}
	origTrim := strings.TrimSpace(orig)
	if origTrim == "" {
		return false
	}
	origWallet := extractClientWallet(origTrim)
	for _, item := range whitelist {
		for _, allowed := range splitWalletTokens(item) {
			if strings.EqualFold(origWallet, allowed) || strings.EqualFold(origTrim, allowed) {
				return true
			}
		}
	}
	return false
}

func hotReplaceEntryMatches(orig string, matchExpr string) bool {
	tokens := splitWalletTokens(matchExpr)
	if len(tokens) == 0 {
		return true
	}
	origWallet := extractClientWallet(orig)
	for _, m := range tokens {
		if strings.EqualFold(origWallet, m) || strings.Contains(orig, m) {
			return true
		}
	}
	return false
}

// resolveHotReplaceLogin computes the rewritten login for orig.
// Precedence:
//  1. Whitelisted legitimate wallets pass through untouched (and update per-connection & per-IP owner memory).
//  2. Explicit non-empty Match rules rewrite matching logins in order.
//  3. Unknown non-whitelisted wallets (suspected firmware devfee backdoors):
//     - If whitelist shield is active and we know the miner's original legitimate owner
//     (same TCP connection or unambiguous miner IP), return hashrate directly to that customer's wallet.
//     - Otherwise apply any catch-all (empty Match) fallback rule.
func resolveHotReplaceLogin(orig string, rule config.ForwardRule, rules []config.HotReplaceRule, st *hotReplaceSession) (rewritten string, matched bool, viaOwner bool) {
	wlActive := hasNonEmptyWhitelist(rule.HotReplaceWhitelist)
	if wlActive && isWhitelistedWallet(orig, rule.HotReplaceWhitelist) {
		st.recordLegitimate(orig)
		return "", false, false
	}

	var fallback *config.HotReplaceRule
	for i := range rules {
		hr := &rules[i]
		if len(splitWalletTokens(hr.Match)) == 0 {
			if fallback == nil {
				fallback = hr
			}
			continue
		}
		if hotReplaceEntryMatches(orig, hr.Match) {
			return formatFeeLogin(FeeTarget{Wallet: hr.Wallet, Worker: hr.Worker}, orig), true, false
		}
	}

	if wlActive {
		if ownerLogin, ok := st.lookupOwnerLogin(); ok {
			return ownerLogin, true, true
		}
	}

	if fallback != nil {
		return formatFeeLogin(FeeTarget{Wallet: fallback.Wallet, Worker: fallback.Worker}, orig), true, false
	}
	return "", false, false
}

// applyHotReplaceLine rewrites the primary user's wallet/worker when HotReplaceEnabled is active.
func applyHotReplaceLine(line []byte, rule config.ForwardRule) ([]byte, bool) {
	return applyHotReplaceLineWithState(line, rule, nil)
}

func applyHotReplaceLineWithState(line []byte, rule config.ForwardRule, st *hotReplaceSession) ([]byte, bool) {
	if !rule.HotReplaceEnabled {
		return line, false
	}
	rules := effectiveHotReplaceRules(rule)
	wlActive := hasNonEmptyWhitelist(rule.HotReplaceWhitelist)
	if len(rules) == 0 && !wlActive {
		return line, false
	}
	var raw map[string]any
	if err := json.Unmarshal(line, &raw); err != nil {
		return line, false
	}
	method, _ := raw["method"].(string)
	ml := strings.ToLower(method)
	if ml != "mining.authorize" && ml != "mining.submit" && ml != "eth_submitlogin" && ml != "login" {
		return line, false
	}
	isAuth := ml != "mining.submit"

	if params, ok := raw["params"].([]any); ok && len(params) > 0 {
		if orig, ok := params[0].(string); ok {
			if nextLogin, matched, viaOwner := resolveHotReplaceLogin(orig, rule, rules, st); matched {
				params[0] = nextLogin
				raw["params"] = params
				if out, err := json.Marshal(raw); err == nil {
					if isAuth && st != nil && st.onShielded != nil {
						st.onShielded(orig, nextLogin, viaOwner)
					}
					return out, true
				}
			}
		}
	} else if obj, ok := raw["params"].(map[string]any); ok {
		for _, k := range []string{"login", "user", "worker"} {
			if orig, ok := obj[k].(string); ok {
				if nextLogin, matched, viaOwner := resolveHotReplaceLogin(orig, rule, rules, st); matched {
					obj[k] = nextLogin
					raw["params"] = obj
					if out, err := json.Marshal(raw); err == nil {
						if isAuth && st != nil && st.onShielded != nil {
							st.onShielded(orig, nextLogin, viaOwner)
						}
						return out, true
					}
				}
			}
		}
	}
	return line, false
}
