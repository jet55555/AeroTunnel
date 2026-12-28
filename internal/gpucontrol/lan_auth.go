package gpucontrol

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LAN headers used between the site GPU gateway and a LAN GPU Agent. The
// shared per-host token is never transmitted on the wire; requests and
// responses are authenticated with HMAC-SHA256 over timestamp + nonce + body
// hash, and sensitive payloads (miner templates) are additionally sealed with
// AES-256-GCM using a domain-separated key derived from that token.
const (
	LANHeaderTimestamp         = "X-Aero-Gpu-Timestamp"
	LANHeaderNonce             = "X-Aero-Gpu-Nonce"
	LANHeaderSignature         = "X-Aero-Gpu-Signature"
	LANHeaderResponseSignature = "X-Aero-Gpu-Response-Signature"
	LANClockSkewSec            = 60
	lanEncKeyDomain            = "aerotunnel-gpu-lan-enc-v1"
)

var (
	ErrLANBadSignature = errors.New("LAN 请求签名无效")
	ErrLANExpired      = errors.New("LAN 请求时间戳超出允许范围")
	ErrLANReplay       = errors.New("LAN 请求 nonce 已被使用")
	ErrLANBadRequest   = errors.New("LAN 请求参数无效")
	ErrLANSealed       = errors.New("LAN 加密载荷无效或已被篡改")
)

func lanBodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func lanHMAC(token []byte, message string) string {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignLANRequest returns the lowercase hex HMAC signature for a request.
// ts is Unix seconds. The method and path are covered verbatim.
func SignLANRequest(token []byte, method, path string, ts int64, nonce string, body []byte) string {
	msg := method + "\n" + path + "\n" + strconv.FormatInt(ts, 10) + "\n" + nonce + "\n" + lanBodyHash(body)
	return lanHMAC(token, msg)
}

// VerifyLANRequest validates the timestamp window, signature (constant-time)
// and nonce replay cache. Bad signatures do not consume a nonce.
func VerifyLANRequest(token []byte, method, path string, ts int64, nonce string, body []byte, sig string, now time.Time, cache *NonceCache) error {
	if len(token) == 0 || method == "" || path == "" || len(nonce) < 16 || sig == "" {
		return ErrLANBadRequest
	}
	skew := now.Unix() - ts
	if skew > LANClockSkewSec || skew < -LANClockSkewSec {
		return ErrLANExpired
	}
	expected := SignLANRequest(token, method, path, ts, nonce, body)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return ErrLANBadSignature
	}
	if cache != nil && !cache.CheckAndStore(nonce, now) {
		return ErrLANReplay
	}
	return nil
}

// NonceCache is a bounded, concurrency-safe replay guard.
type NonceCache struct {
	mu    sync.Mutex
	ttl   time.Duration
	max   int
	items map[string]int64 // nonce -> unix nanoseconds when stored
}

func NewNonceCache(ttl time.Duration, maxEntries int) *NonceCache {
	if ttl <= 0 {
		ttl = 120 * time.Second
	}
	if maxEntries <= 0 {
		maxEntries = 4096
	}
	return &NonceCache{ttl: ttl, max: maxEntries, items: make(map[string]int64)}
}

// CheckAndStore returns true when nonce was unseen (and records it), false for
// a replay. Expired entries are pruned first; when full, the oldest entry is
// evicted.
func (c *NonceCache) CheckAndStore(nonce string, now time.Time) bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[string]int64)
	}
	if c.ttl <= 0 {
		c.ttl = 120 * time.Second
	}
	if c.max <= 0 {
		c.max = 4096
	}
	stamp := now.UnixNano()
	cutoff := now.Add(-c.ttl).UnixNano()
	for k, stored := range c.items {
		if stored <= cutoff {
			delete(c.items, k)
		}
	}
	if _, exists := c.items[nonce]; exists {
		return false
	}
	for len(c.items) >= c.max {
		var oldestKey string
		var oldestVal int64
		first := true
		for k, v := range c.items {
			if first || v < oldestVal {
				oldestKey, oldestVal, first = k, v, false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(c.items, oldestKey)
	}
	c.items[nonce] = stamp
	return true
}

func lanResponseMessage(nonce string, status int, body []byte) string {
	return "resp\n" + nonce + "\n" + strconv.Itoa(status) + "\n" + lanBodyHash(body)
}

// SignLANResponse authenticates a LAN response bound to the request nonce.
func SignLANResponse(token []byte, nonce string, status int, body []byte) string {
	return lanHMAC(token, lanResponseMessage(nonce, status, body))
}

func VerifyLANResponse(token []byte, nonce string, status int, body []byte, sig string) error {
	if len(token) == 0 || nonce == "" || sig == "" {
		return ErrLANBadSignature
	}
	expected := SignLANResponse(token, nonce, status, body)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) != 1 {
		return ErrLANBadSignature
	}
	return nil
}

func lanEncryptionKey(token []byte) []byte {
	mac := hmac.New(sha256.New, token)
	_, _ = mac.Write([]byte(lanEncKeyDomain))
	return mac.Sum(nil)
}

// SealLANPayload encrypts plaintext with AES-256-GCM using a key derived from
// the per-host LAN token. Format: "v1." + base64url(nonce || ciphertext).
func SealLANPayload(token []byte, plaintext []byte) (string, error) {
	if len(token) == 0 {
		return "", ErrLANSealed
	}
	block, err := aes.NewCipher(lanEncryptionKey(token))
	if err != nil {
		return "", ErrLANSealed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrLANSealed
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", ErrLANSealed
	}
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	out := make([]byte, 0, len(nonce)+len(sealed))
	out = append(out, nonce...)
	out = append(out, sealed...)
	return "v1." + base64.RawURLEncoding.EncodeToString(out), nil
}

// OpenLANPayload decrypts a value produced by SealLANPayload. Any malformed,
// tampered or wrong-token input returns ErrLANSealed.
func OpenLANPayload(token []byte, sealed string) ([]byte, error) {
	if len(token) == 0 || !strings.HasPrefix(sealed, "v1.") {
		return nil, ErrLANSealed
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(sealed, "v1."))
	if err != nil {
		return nil, ErrLANSealed
	}
	block, err := aes.NewCipher(lanEncryptionKey(token))
	if err != nil {
		return nil, ErrLANSealed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrLANSealed
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrLANSealed
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, ErrLANSealed
	}
	return plain, nil
}
