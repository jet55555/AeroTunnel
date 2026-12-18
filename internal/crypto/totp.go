package crypto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// TOTPPeriodSeconds is the standard RFC 6238 time step (30s).
	TOTPPeriodSeconds int64 = 30
	// TOTPDigits is the standard 6-digit OTP length.
	TOTPDigits = 6
	// DefaultTOTPSkew allows ±1 time step (±30s) clock drift tolerance.
	DefaultTOTPSkew = 1
	// DefaultRecoveryCodeCount is the number of one-time recovery codes issued on 2FA activation.
	DefaultRecoveryCodeCount = 8
)

var totpBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// GenerateTOTPSecret generates a 160-bit (20-byte) random Base32 TOTP secret without padding.
func GenerateTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 TOTP 密钥失败: %w", err)
	}
	return totpBase32.EncodeToString(buf), nil
}

// FormatOTPAuthURI builds a standard otpauth://totp URI compatible with Google/Microsoft Authenticator,
// Apple Passwords, 1Password, Authy, and Bitwarden.
func FormatOTPAuthURI(issuer, account, secret string) string {
	issuer = strings.TrimSpace(issuer)
	if issuer == "" {
		issuer = "AeroTunnel"
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = "admin"
	}
	secret = normalizeTOTPSecret(secret)
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

func normalizeTOTPSecret(secret string) string {
	s := strings.ToUpper(strings.TrimSpace(secret))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.TrimRight(s, "=")
	return s
}

func decodeTOTPSecret(secret string) ([]byte, error) {
	norm := normalizeTOTPSecret(secret)
	if norm == "" {
		return nil, errors.New("TOTP 密钥为空")
	}
	raw, err := totpBase32.DecodeString(norm)
	if err != nil {
		return nil, fmt.Errorf("无效的 Base32 TOTP 密钥: %w", err)
	}
	if len(raw) < 10 {
		return nil, errors.New("TOTP 密钥长度不足")
	}
	return raw, nil
}

// TOTPCounterAt computes the RFC 6238 counter (time step) for t.
func TOTPCounterAt(t time.Time) int64 {
	return t.UTC().Unix() / TOTPPeriodSeconds
}

// TOTPCodeForCounter computes a 6-digit RFC 4226 / RFC 6238 HMAC-SHA1 OTP for a specific counter.
func TOTPCodeForCounter(secret string, counter int64) (string, error) {
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return "", err
	}
	return hotpSHA1(key, uint64(counter), TOTPDigits), nil
}

// TOTPCodeAt computes the 6-digit TOTP code for secret at time t.
func TOTPCodeAt(secret string, t time.Time) (string, error) {
	return TOTPCodeForCounter(secret, TOTPCounterAt(t))
}

func hotpSHA1(key []byte, counter uint64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)

	offset := sum[len(sum)-1] & 0x0f
	binCode := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, binCode%mod)
}

// NormalizeTOTPInput strips spaces and hyphens from a user-submitted 6-digit code.
func NormalizeTOTPInput(code string) string {
	s := strings.TrimSpace(code)
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}

func isSixDigits(s string) bool {
	if len(s) != TOTPDigits {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// VerifyTOTP validates a 6-digit TOTP code at time now with ±skew time steps tolerance.
// To prevent single-code replay (RFC 6238 §5.2), any candidate step <= lastUsedStep is rejected.
// Returns (matchedStep, true) on success; caller must persist matchedStep as the new lastUsedStep.
func VerifyTOTP(secret, code string, now time.Time, skew int, lastUsedStep int64) (int64, bool) {
	norm := NormalizeTOTPInput(code)
	if !isSixDigits(norm) {
		return 0, false
	}
	key, err := decodeTOTPSecret(secret)
	if err != nil {
		return 0, false
	}
	if skew < 0 {
		skew = 0
	}
	cur := TOTPCounterAt(now)
	normBytes := []byte(norm)
	for delta := -int64(skew); delta <= int64(skew); delta++ {
		step := cur + delta
		if step < 0 || step <= lastUsedStep {
			continue
		}
		expected := hotpSHA1(key, uint64(step), TOTPDigits)
		if subtle.ConstantTimeCompare(normBytes, []byte(expected)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// GenerateRecoveryCodes generates n one-time recovery codes (formatted as XXXX-XXXX)
// along with their SHA-256 hex hashes. Plaintext codes must be shown once and never persisted.
func GenerateRecoveryCodes(n int) (plain []string, hashes []string, err error) {
	if n <= 0 {
		n = DefaultRecoveryCodeCount
	}
	plain = make([]string, 0, n)
	hashes = make([]string, 0, n)
	seen := make(map[string]struct{}, n)
	const alphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ" // 31 unambiguous chars (~39.6 bits per 8-char code)

	for len(plain) < n {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, nil, fmt.Errorf("生成恢复码失败: %w", err)
		}
		var b strings.Builder
		b.Grow(9)
		for i := 0; i < 8; i++ {
			if i == 4 {
				b.WriteByte('-')
			}
			b.WriteByte(alphabet[int(raw[i])%len(alphabet)])
		}
		code := b.String()
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		plain = append(plain, code)
		hashes = append(hashes, HashRecoveryCode(code))
	}
	return plain, hashes, nil
}

// HashRecoveryCode returns the lowercase SHA-256 hex digest of a normalized recovery code.
// Normalization strips spaces/hyphens and uppercases ASCII so users may enter codes flexibly.
func HashRecoveryCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	sum := sha256.Sum256([]byte("aerotunnel-2fa-recovery:" + s))
	return hex.EncodeToString(sum[:])
}

// ConsumeRecoveryCode checks code against stored SHA-256 hashes in constant time.
// If matched, it returns a new slice with the consumed hash removed and ok=true.
func ConsumeRecoveryCode(code string, storedHashes []string) (remaining []string, ok bool) {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "-", "")
	if len(s) < 6 || len(storedHashes) == 0 {
		return storedHashes, false
	}
	candidate := []byte(HashRecoveryCode(s))
	matchIdx := -1
	for i, h := range storedHashes {
		hb := []byte(strings.ToLower(strings.TrimSpace(h)))
		if len(hb) == len(candidate) && subtle.ConstantTimeCompare(candidate, hb) == 1 && matchIdx == -1 {
			matchIdx = i
		}
	}
	if matchIdx == -1 {
		return storedHashes, false
	}
	remaining = make([]string, 0, len(storedHashes)-1)
	remaining = append(remaining, storedHashes[:matchIdx]...)
	remaining = append(remaining, storedHashes[matchIdx+1:]...)
	return remaining, true
}
