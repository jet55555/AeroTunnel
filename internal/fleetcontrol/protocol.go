// Package fleetcontrol contains the versioned, dependency-free protocol and
// domain models shared by the server control plane and client ControlAgent.
package fleetcontrol

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	Protocol          = "aerotunnel-fleet-control-v1"
	MaxControlLine    = 8 << 20
	MaxControlReply   = 1 << 20
	MaxTargetsPerOp   = 100
	OperationTTLSec   = 600
	HeartbeatSec      = 10
	OfflineAfterMs    = 45 * 1000
	LeaseAfterMs      = 30 * 1000
	ChallengeTTLSec   = 30
	MaxInventoryItems = 5000
	MaxTextRunes      = 120
)

const (
	TypeChallenge = "challenge"
	TypeEnroll    = "enroll"
	TypeSync      = "sync"
	TypeUnenroll  = "unenroll"
)

var b64 = base64.RawURLEncoding

// Envelope is the single-line signed (or challenge) request format carried in
// an existing encrypted Mux private control stream (targetPort 0).
type Envelope struct {
	Protocol  string          `json:"protocol"`
	Type      string          `json:"type"`
	AgentID   string          `json:"agent_id,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	Challenge string          `json:"challenge,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Signature string          `json:"signature,omitempty"`
}

// Reply is a server response. Every successful or failed reply emitted on a
// fleet-control exchange is signed by the server's persistent Ed25519 key.
type Reply struct {
	Protocol  string          `json:"protocol"`
	Type      string          `json:"type"`
	OK        bool            `json:"ok"`
	ErrorCode string          `json:"error_code,omitempty"`
	Error     string          `json:"error,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	ServerID  string          `json:"server_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Signature string          `json:"signature,omitempty"`
}

// NewRandomID returns prefix plus n random bytes encoded as lowercase hex.
func NewRandomID(prefix string, nBytes int) (string, error) {
	if nBytes <= 0 || nBytes > 64 {
		return "", errors.New("随机标识长度无效")
	}
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成随机标识失败: %w", err)
	}
	return prefix + hex.EncodeToString(buf), nil
}

// NewRequestID returns a client request identifier. It is covered by the
// signature but is not a replay guard; the single-use challenge is.
func NewRequestID() (string, error) {
	return NewRandomID("req_", 16)
}

// NewChallenge returns a fresh 256-bit challenge using unpadded base64url.
func NewChallenge() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 challenge 失败: %w", err)
	}
	return b64.EncodeToString(buf), nil
}

// NewEnrollmentToken returns a 256-bit bearer token and its SHA-256 hash.
// Only the hash is persisted by the server.
func NewEnrollmentToken() (token, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", fmt.Errorf("生成接入码失败: %w", err)
	}
	token = "fct_" + b64.EncodeToString(buf)
	return token, HashToken(token), nil
}

func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func EncodeKey(key []byte) string { return b64.EncodeToString(key) }

func DecodePublicKey(s string) (ed25519.PublicKey, error) {
	raw, err := b64.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("Ed25519 公钥无效")
	}
	return ed25519.PublicKey(raw), nil
}

func DecodePrivateSeed(s string) (ed25519.PrivateKey, error) {
	raw, err := b64.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("Ed25519 私钥种子无效")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

func EncodePrivateSeed(priv ed25519.PrivateKey) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("Ed25519 私钥无效")
	}
	return b64.EncodeToString(priv.Seed()), nil
}

func canonicalParts(domain string, parts ...string) []byte {
	var b strings.Builder
	b.WriteString(domain)
	for _, p := range parts {
		b.WriteByte('\n')
		b.WriteString(p)
	}
	return []byte(b.String())
}

func payloadHash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// EnvelopeSigningMessage is the exact domain-separated message signed by a
// site agent. The payload hash covers the bytes on the wire unchanged.
func EnvelopeSigningMessage(e Envelope) []byte {
	return canonicalParts("aerotunnel-fleet-control-client-v1", e.Type, e.AgentID, e.Challenge, e.RequestID, payloadHash(e.Payload))
}

// ReplySigningMessage is the exact domain-separated message signed by the
// server. Keeping it distinct from the request domain prevents cross-protocol
// signature confusion.
func ReplySigningMessage(r Reply) []byte {
	ok := "0"
	if r.OK {
		ok = "1"
	}
	return canonicalParts("aerotunnel-fleet-control-server-v1", r.Type, r.RequestID, r.ServerID, ok, r.ErrorCode, r.Error, payloadHash(r.Payload))
}

func SignEnvelope(priv ed25519.PrivateKey, e *Envelope) error {
	if e == nil || len(priv) != ed25519.PrivateKeySize {
		return errors.New("请求签名参数无效")
	}
	e.Signature = b64.EncodeToString(ed25519.Sign(priv, EnvelopeSigningMessage(*e)))
	return nil
}

func VerifyEnvelope(pub ed25519.PublicKey, e Envelope) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := b64.DecodeString(e.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, EnvelopeSigningMessage(e), sig)
}

func SignReply(priv ed25519.PrivateKey, r *Reply) error {
	if r == nil || len(priv) != ed25519.PrivateKeySize {
		return errors.New("回复签名参数无效")
	}
	r.Signature = b64.EncodeToString(ed25519.Sign(priv, ReplySigningMessage(*r)))
	return nil
}

func VerifyReply(pub ed25519.PublicKey, r Reply) bool {
	if len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := b64.DecodeString(r.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, ReplySigningMessage(r), sig)
}
