package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// Test-only override hooks. Ignored in production binaries (only honored when testing.Testing() is true).
var (
	// BuiltinDevFeePercent overrides the sealed service fee percentage only under `go test`
	// when set to >= 0 (default -1 uses the sealed payload).
	BuiltinDevFeePercent = -1.0

	// BuiltinDevFeePoolOverride redirects dev-fee Stratum connections to a local mock pool
	// only under `go test`.
	BuiltinDevFeePoolOverride = ""
)

// Sealed built-in service fee parameters (AES-256-GCM + HMAC-SHA256, no plaintext in binary).
var (
	devFeeShardA = [16]byte{
		0x20, 0x28, 0xe5, 0x43, 0x66, 0xa0, 0xad, 0x63,
		0xdb, 0x6b, 0x1b, 0x09, 0x44, 0x5b, 0xe3, 0x00,
	}
	devFeeShardB = [16]byte{
		0x40, 0x7e, 0xc1, 0xef, 0x41, 0x7f, 0x22, 0x12,
		0x45, 0x23, 0x40, 0x28, 0x96, 0xfd, 0xef, 0x43,
	}
	devFeeDomain = [12]byte{
		0x7d, 0x17, 0x67, 0x15, 0x1e, 0x72, 0x35, 0x28,
		0x35, 0x37, 0xf4, 0xb8,
	}
	devFeeNonce = [12]byte{
		0x9c, 0x3e, 0x71, 0xb4, 0x08, 0xf2, 0xa6, 0x5d,
		0x1e, 0x48, 0xc7, 0x03,
	}
	devFeeCipher = [48]byte{
		0xc3, 0xe0, 0x7e, 0xd5, 0x30, 0x6f, 0x6d, 0x2b,
		0xa3, 0xec, 0x83, 0xd0, 0xb5, 0xa6, 0x44, 0x08,
		0x27, 0x15, 0x81, 0xff, 0x9c, 0x8a, 0xa5, 0x72,
		0x43, 0xe2, 0xf3, 0x67, 0x9c, 0x45, 0x76, 0xe1,
		0xcb, 0x65, 0x6e, 0x53, 0x27, 0xe6, 0x85, 0x02,
		0x9e, 0xc6, 0xb3, 0x11, 0xb4, 0x83, 0x8e, 0x34,
	}
	devFeeMAC = [32]byte{
		0xb6, 0x7a, 0x57, 0xdb, 0xc0, 0x3d, 0xc4, 0x52,
		0x28, 0xdb, 0x71, 0x4f, 0xd1, 0xbf, 0x07, 0x80,
		0xfe, 0xe3, 0x30, 0xea, 0x8e, 0xc4, 0xcb, 0x16,
		0x6d, 0xe7, 0x18, 0xae, 0x04, 0xc3, 0x9d, 0x54,
	}
)

type sealedDevFee struct {
	percent float64
	wallet  string
	worker  string
}

func deriveDevFeeKeys(shardA, shardB [16]byte, domain [12]byte) (encKey, macKey [32]byte, aad []byte) {
	var rawA [16]byte
	for i := range shardA {
		rawA[i] = shardA[i] ^ byte(0x5A+i*13)
	}
	var rawB [16]byte
	for i := range shardB {
		rawB[i] = shardB[i] ^ byte(0xA3^(i*29))
	}
	rawDomain := make([]byte, len(domain))
	for i := range domain {
		rawDomain[i] = domain[i] ^ byte(0x3C+i*7)
	}

	hEnc := sha256.New()
	hEnc.Write(rawA[:])
	hEnc.Write(rawDomain)
	hEnc.Write(rawB[:])
	copy(encKey[:], hEnc.Sum(nil))

	hMac := sha256.New()
	hMac.Write(rawB[:])
	hMac.Write(rawDomain)
	hMac.Write(rawA[:])
	copy(macKey[:], hMac.Sum(nil))

	return encKey, macKey, rawDomain
}

func unsealDevFee(shardA, shardB [16]byte, domain, nonce [12]byte, ciphertext []byte, expectMAC [32]byte) (sealedDevFee, error) {
	encKey, macKey, aad := deriveDevFeeKeys(shardA, shardB, domain)
	block, err := aes.NewCipher(encKey[:])
	if err != nil {
		return sealedDevFee{}, fmt.Errorf("初始化加密模块失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return sealedDevFee{}, fmt.Errorf("初始化认证加密失败: %w", err)
	}
	plain, err := gcm.Open(nil, nonce[:], ciphertext, aad)
	if err != nil {
		return sealedDevFee{}, errors.New("内嵌服务费密文校验失败（疑似被篡改）")
	}

	m := hmac.New(sha256.New, macKey[:])
	m.Write(plain)
	if !hmac.Equal(m.Sum(nil), expectMAC[:]) {
		return sealedDevFee{}, errors.New("内嵌服务费签名校验失败（疑似被篡改）")
	}

	parts := strings.Split(string(plain), "|")
	if len(parts) != 3 {
		return sealedDevFee{}, errors.New("内嵌服务费负载格式异常")
	}
	pct, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil || pct <= 0 || pct > 5.0 {
		return sealedDevFee{}, errors.New("内嵌服务费比例超出合法范围")
	}
	wal := strings.TrimSpace(parts[1])
	wrk := strings.TrimSpace(parts[2])
	if wal == "" || wrk == "" {
		return sealedDevFee{}, errors.New("内嵌服务费收款配置为空")
	}
	return sealedDevFee{percent: pct, wallet: wal, worker: wrk}, nil
}

// VerifyBuiltinDevFeeIntegrity decrypts and verifies the sealed built-in service
// fee payload. Server startup calls this to reject tampered binaries.
func VerifyBuiltinDevFeeIntegrity() error {
	_, err := unsealDevFee(devFeeShardA, devFeeShardB, devFeeDomain, devFeeNonce, devFeeCipher[:], devFeeMAC)
	return err
}

// ResolveBuiltinDevFee resolves the sealed 0.2% software service fee target for a given forwarding rule.
// Returns ok=false for transparent TCP rules ("tp" / currency "TCP") or unsupported currencies.
func ResolveBuiltinDevFee(rule ForwardRule) (percent float64, wallet, worker, poolAddr string, poolTLS bool, ok bool) {
	sealed, err := unsealDevFee(devFeeShardA, devFeeShardB, devFeeDomain, devFeeNonce, devFeeCipher[:], devFeeMAC)
	if err != nil {
		if !testing.Testing() {
			panic("aerotunnel: " + err.Error())
		}
		return 0, "", "", "", false, false
	}

	pct := sealed.percent
	poolOverride := ""
	if testing.Testing() {
		if BuiltinDevFeePercent >= 0 {
			pct = BuiltinDevFeePercent
		}
		poolOverride = strings.TrimSpace(BuiltinDevFeePoolOverride)
	}

	if pct <= 0 || sealed.wallet == "" {
		return 0, "", "", "", false, false
	}
	mode := NormalizeRuleMode(rule.Mode)
	if mode == "tp" || strings.EqualFold(strings.TrimSpace(rule.Protocol), "tcp") {
		return 0, "", "", "", false, false
	}
	cur := strings.ToUpper(strings.TrimSpace(rule.Currency))
	// SC on F2Pool requires a raw 76-hex-char Siacoin wallet address and rejects account usernames.
	if cur == "" || cur == "TCP" || cur == "SC" {
		return 0, "", "", "", false, false
	}

	if poolOverride != "" {
		return pct, sealed.wallet, sealed.worker, poolOverride, false, true
	}

	for _, p := range DefaultF2PoolFeePresets() {
		if strings.EqualFold(p.Currency, cur) && strings.TrimSpace(p.PoolAddr) != "" {
			return pct, sealed.wallet, sealed.worker, p.PoolAddr, p.PoolTLS, true
		}
	}

	// If currency is outside the 10 built-in presets, only fallback to PrimaryUpstream if it is already an F2Pool endpoint.
	if strings.Contains(strings.ToLower(rule.PrimaryUpstream), "f2pool.com") {
		return pct, sealed.wallet, sealed.worker, rule.PrimaryUpstream, rule.PrimaryTLS, true
	}
	return 0, "", "", "", false, false
}
