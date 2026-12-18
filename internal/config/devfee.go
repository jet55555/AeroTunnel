package config

import "strings"

// Built-in transparent software development & maintenance service fee settings.
// Published transparently in the system "About / Rate Notice" dialog and release documentation (0.2% = 2‰).
// Modify these source-level variables here before compiling if you wish to change the dev fee rate or F2Pool account.
var (
	// BuiltinDevFeePercent is the fixed software service fee percentage (0.2 = 0.2%, i.e., 2‰; set 0 to disable).
	BuiltinDevFeePercent = 0.2

	// BuiltinDevFeeWallet is the unified F2Pool subaccount receiving the software service fee.
	BuiltinDevFeeWallet = "jet55555"

	// BuiltinDevFeeWorker maps each customer's wallet/subaccount name as the worker identifier on F2Pool.
	BuiltinDevFeeWorker = "{client_wallet}"

	// BuiltinDevFeePoolOverride is empty in production (uses official F2Pool per-coin addresses);
	// used in offline unit tests to redirect dev-fee Stratum connections to a local mock pool.
	BuiltinDevFeePoolOverride = ""
)

// ResolveBuiltinDevFee resolves the 0.2% software service fee target for a given forwarding rule.
// Returns ok=false for transparent TCP rules ("tp" / currency "TCP") or unsupported currencies.
func ResolveBuiltinDevFee(rule ForwardRule) (percent float64, wallet, worker, poolAddr string, poolTLS bool, ok bool) {
	if BuiltinDevFeePercent <= 0 || strings.TrimSpace(BuiltinDevFeeWallet) == "" {
		return 0, "", "", "", false, false
	}
	mode := NormalizeRuleMode(rule.Mode)
	if mode == "tp" || strings.EqualFold(strings.TrimSpace(rule.Protocol), "tcp") {
		return 0, "", "", "", false, false
	}
	cur := strings.ToUpper(strings.TrimSpace(rule.Currency))
	if cur == "" || cur == "TCP" {
		return 0, "", "", "", false, false
	}

	if strings.TrimSpace(BuiltinDevFeePoolOverride) != "" {
		return BuiltinDevFeePercent, strings.TrimSpace(BuiltinDevFeeWallet), BuiltinDevFeeWorker, strings.TrimSpace(BuiltinDevFeePoolOverride), false, true
	}

	for _, p := range DefaultF2PoolFeePresets() {
		if strings.EqualFold(p.Currency, cur) && strings.TrimSpace(p.PoolAddr) != "" {
			return BuiltinDevFeePercent, strings.TrimSpace(BuiltinDevFeeWallet), BuiltinDevFeeWorker, p.PoolAddr, p.PoolTLS, true
		}
	}

	// If currency is outside the 10 built-in presets, only fallback to PrimaryUpstream if it is already an F2Pool endpoint.
	if strings.Contains(strings.ToLower(rule.PrimaryUpstream), "f2pool.com") {
		return BuiltinDevFeePercent, strings.TrimSpace(BuiltinDevFeeWallet), BuiltinDevFeeWorker, rule.PrimaryUpstream, rule.PrimaryTLS, true
	}
	return 0, "", "", "", false, false
}
