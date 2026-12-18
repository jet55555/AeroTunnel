package crypto

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// CertInfo describes the currently active TLS certificate for display in the Web UI.
type CertInfo struct {
	Subject       string   `json:"subject"`
	Issuer        string   `json:"issuer"`
	DNSNames      []string `json:"dns_names"`
	IPAddresses   []string `json:"ip_addresses"`
	NotBefore     string   `json:"not_before"`
	NotAfter      string   `json:"not_after"`
	DaysRemaining float64  `json:"days_remaining"`
	IsSelfSigned  bool     `json:"is_self_signed"`
	IsExpired     bool     `json:"is_expired"`
}

// CertHolder provides lock-free hot-swappable TLS certificate access across all HTTPS/TLS listeners.
type CertHolder struct {
	cur atomic.Pointer[tls.Certificate]
}

func NewCertHolder(initial tls.Certificate) *CertHolder {
	h := &CertHolder{}
	h.Set(initial)
	return h
}

func (h *CertHolder) Set(cert tls.Certificate) {
	if cert.Leaf == nil && len(cert.Certificate) > 0 {
		if leaf, err := x509.ParseCertificate(cert.Certificate[0]); err == nil {
			cert.Leaf = leaf
		}
	}
	cp := cert
	h.cur.Store(&cp)
}

func (h *CertHolder) Get() tls.Certificate {
	p := h.cur.Load()
	if p == nil {
		return tls.Certificate{}
	}
	return *p
}

// GetCertificate satisfies tls.Config.GetCertificate for zero-downtime hot reloading.
func (h *CertHolder) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	p := h.cur.Load()
	if p == nil {
		return nil, errors.New("no TLS certificate loaded")
	}
	return p, nil
}

// Inspect extracts human-readable metadata from the active leaf certificate.
func (h *CertHolder) Inspect() CertInfo {
	c := h.Get()
	leaf := c.Leaf
	if leaf == nil && len(c.Certificate) > 0 {
		leaf, _ = x509.ParseCertificate(c.Certificate[0])
	}
	if leaf == nil {
		return CertInfo{Subject: "未加载证书"}
	}
	ips := make([]string, 0, len(leaf.IPAddresses))
	for _, ip := range leaf.IPAddresses {
		ips = append(ips, ip.String())
	}
	subj := leaf.Subject.CommonName
	if subj == "" {
		if len(leaf.DNSNames) > 0 {
			subj = leaf.DNSNames[0]
		} else if len(ips) > 0 {
			subj = ips[0]
		}
	}
	issuer := leaf.Issuer.CommonName
	if issuer == "" && len(leaf.Issuer.Organization) > 0 {
		issuer = leaf.Issuer.Organization[0]
	}
	selfSigned := leaf.Issuer.String() == leaf.Subject.String() || strings.Contains(strings.ToLower(strings.Join(leaf.Issuer.Organization, ",")), "aerotunnel")
	remDays := time.Until(leaf.NotAfter).Hours() / 24.0
	return CertInfo{
		Subject:       subj,
		Issuer:        issuer,
		DNSNames:      leaf.DNSNames,
		IPAddresses:   ips,
		NotBefore:     leaf.NotBefore.UTC().Format("2006-01-02 15:04 UTC"),
		NotAfter:      leaf.NotAfter.UTC().Format("2006-01-02 15:04 UTC"),
		DaysRemaining: remDays,
		IsSelfSigned:  selfSigned,
		IsExpired:     time.Now().After(leaf.NotAfter),
	}
}

// GenerateRandomHex returns n cryptographically secure random bytes as hex.
func GenerateRandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// GeneratePSK creates a fresh 32-byte URL-safe base64 pre-shared key.
func GeneratePSK() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodePSK accepts raw base64url, standard base64, hex, or passphrase strings and returns 32 bytes.
func DecodePSK(raw string) []byte {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if b, err := base64.RawURLEncoding.DecodeString(raw); err == nil && len(b) >= 16 {
		sum := sha256.Sum256(b)
		if len(b) == 32 {
			return b
		}
		return sum[:]
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) >= 16 {
		if len(b) == 32 {
			return b
		}
		sum := sha256.Sum256(b)
		return sum[:]
	}
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// pbkdf2SHA256 implements RFC 2898 PBKDF2-HMAC-SHA256 with zero external dependencies.
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := func(key, data []byte) []byte {
		m := hmac.New(sha256.New, key)
		m.Write(data)
		return m.Sum(nil)
	}
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var buf [4]byte
	dk := make([]byte, 0, numBlocks*hashLen)
	for block := 1; block <= numBlocks; block++ {
		buf[0] = byte(block >> 24)
		buf[1] = byte(block >> 16)
		buf[2] = byte(block >> 8)
		buf[3] = byte(block)

		u := prf(password, append(append([]byte(nil), salt...), buf[:]...))
		t := append([]byte(nil), u...)
		for i := 1; i < iter; i++ {
			u = prf(password, u)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

// PasswordHashIterations is the PBKDF2-HMAC-SHA256 work factor for new password
// hashes. Older hashes keep working because the iteration count is stored in the
// hash string and honoured by VerifyPassword.
const PasswordHashIterations = 600000

// HashPassword generates a salted PBKDF2-HMAC-SHA256 hash string.
func HashPassword(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	dk := pbkdf2SHA256([]byte(password), salt, PasswordHashIterations, 32)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", PasswordHashIterations, hex.EncodeToString(salt), hex.EncodeToString(dk))
}

// VerifyPassword checks a plaintext password against a stored PBKDF2 hash.
func VerifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil {
		return false
	}
	var iter int
	if _, err := fmt.Sscanf(parts[1], "%d", &iter); err != nil || iter < 1000 || iter > 2000000 {
		return false
	}
	actual := pbkdf2SHA256([]byte(password), salt, iter, len(expected))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

type sessionClaims struct {
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
}

// SignSession creates a signed HMAC-SHA256 session token valid for ttl.
func SignSession(secret, username string, ttl time.Duration) string {
	claims := sessionClaims{
		Sub: username,
		Exp: time.Now().Add(ttl).Unix(),
	}
	raw, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig
}

// VerifySession validates a signed session token and returns the username.
func VerifySession(secret, token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "", errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(parts[1])) != 1 {
		return "", errors.New("invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", err
	}
	var claims sessionClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", err
	}
	if time.Now().Unix() > claims.Exp {
		return "", errors.New("session expired")
	}
	return claims.Sub, nil
}

// EnsureSelfSignedCert loads or creates a P-256 ECDSA TLS certificate pair.
func EnsureSelfSignedCert(certPath, keyPath, commonName string) (tls.Certificate, error) {
	if certPath != "" && keyPath != "" {
		if _, err := os.Stat(certPath); err == nil {
			if _, err := os.Stat(keyPath); err == nil {
				return tls.LoadX509KeyPair(certPath, keyPath)
			}
		}
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, err
	}
	if commonName == "" {
		commonName = "aerotunnel.local"
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"AeroTunnel"},
		},
		NotBefore:             time.Now().Add(-1 * time.Hour),
		NotAfter:              time.Now().Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{commonName, "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if ip := net.ParseIP(commonName); ip != nil {
		tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if certPath != "" && keyPath != "" {
		_ = os.MkdirAll(filepath.Dir(certPath), 0o755)
		_ = os.WriteFile(certPath, certPEM, 0o644)
		_ = os.WriteFile(keyPath, keyPEM, 0o600)
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}
