// Package license implements offline signed feature licenses for the server-side
// fleet-management (2.0) modules. It uses only the Go standard library.
package license

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// CodePrefix is the human-visible prefix of a v2 license code.
	CodePrefix = "AT2"
	// SignatureDomain separates license signatures from other Ed25519 usages.
	SignatureDomain = "aerotunnel-license-v2\n"
	// DefaultGraceDays keeps a server usable for a short renewal window after expiry.
	DefaultGraceDays = 7

	FeatureFleetASIC = "fleet_asic"
	FeatureFleetGPU  = "fleet_gpu"

	StateValid           = "valid"
	StateGrace           = "grace"
	StateExpired         = "expired"
	StateInvalid         = "invalid"
	StateUnlicensed      = "unlicensed"
	StateInstallMismatch = "install_mismatch"
)

// AllFeatures lists the feature flags understood by the 2.0 server.
var AllFeatures = []string{FeatureFleetASIC, FeatureFleetGPU}

var (
	// ErrInvalidFormat means the code is not a structurally valid AT2 license.
	ErrInvalidFormat = errors.New("授权码格式无效")
	// ErrInvalidSignature means the Ed25519 signature did not verify.
	ErrInvalidSignature = errors.New("授权码签名无效")
	// ErrUnsupportedVersion means the payload version is not v2.
	ErrUnsupportedVersion = errors.New("授权码版本不受支持")
	// ErrInvalidClaims means required payload fields are missing or malformed.
	ErrInvalidClaims = errors.New("授权码内容无效")
)

// Claims is the signed payload inside an AT2 license code. There are no site,
// miner or host count limits; only feature flags and expiry are enforced.
type Claims struct {
	V         int      `json:"v"`
	LicenseID string   `json:"license_id"`
	Customer  string   `json:"customer,omitempty"`
	InstallID string   `json:"install_id"`
	Edition   string   `json:"edition,omitempty"`
	Features  []string `json:"features"`
	IssuedAt  int64    `json:"issued_at"`
	ExpiresAt int64    `json:"expires_at,omitempty"`
	Perpetual bool     `json:"perpetual,omitempty"`
	Trial     bool     `json:"trial,omitempty"`
	Managed   bool     `json:"managed,omitempty"`
}

// Status is the evaluated license state returned to the admin API and UI.
type Status struct {
	State         string   `json:"state"`
	Active        bool     `json:"active"`
	Message       string   `json:"message"`
	InstallID     string   `json:"install_id"`
	LicenseID     string   `json:"license_id,omitempty"`
	Customer      string   `json:"customer,omitempty"`
	Edition       string   `json:"edition,omitempty"`
	Features      []string `json:"features,omitempty"`
	IssuedAt      int64    `json:"issued_at,omitempty"`
	ExpiresAt     int64    `json:"expires_at,omitempty"`
	GraceUntil    int64    `json:"grace_until,omitempty"`
	Perpetual     bool     `json:"perpetual,omitempty"`
	Trial         bool     `json:"trial,omitempty"`
	Managed       bool     `json:"managed,omitempty"`
	DaysRemaining int      `json:"days_remaining,omitempty"`
	GraceDays     int      `json:"grace_days"`
}

// HasFeature reports whether the license is active and contains feature.
func (s Status) HasFeature(feature string) bool {
	if !s.Active {
		return false
	}
	want := normalizeFeature(feature)
	if want == "" {
		return false
	}
	for _, f := range s.Features {
		if f == want {
			return true
		}
	}
	return false
}

// NormalizeFeatures trims, lowercases, de-duplicates and validates feature names.
func NormalizeFeatures(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		f := normalizeFeature(raw)
		if f == "" || len(f) > 32 || !validFeatureName(f) {
			return nil, fmt.Errorf("%w: 功能标识 %q 无效", ErrInvalidClaims, raw)
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out, nil
}

func normalizeFeature(f string) string {
	return strings.ToLower(strings.TrimSpace(f))
}

func validFeatureName(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return s != ""
}

// ValidInstallID reports whether s looks like a server installation ID.
func ValidInstallID(s string) bool {
	if len(s) < 8 || len(s) > 80 || !strings.HasPrefix(s, "inst_") {
		return false
	}
	for _, r := range s[len("inst_"):] {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}
	return true
}

func newInstallID() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成安装码失败: %w", err)
	}
	return "inst_" + hex.EncodeToString(buf), nil
}

// NormalizeClaims trims fields and validates a claims payload.
func NormalizeClaims(c *Claims) error {
	if c == nil {
		return ErrInvalidClaims
	}
	if c.V != 2 {
		return ErrUnsupportedVersion
	}
	c.LicenseID = strings.TrimSpace(c.LicenseID)
	c.Customer = strings.TrimSpace(c.Customer)
	c.InstallID = strings.TrimSpace(c.InstallID)
	c.Edition = strings.TrimSpace(c.Edition)
	if c.LicenseID == "" || len(c.LicenseID) > 80 {
		return fmt.Errorf("%w: license_id 缺失或过长", ErrInvalidClaims)
	}
	if c.Customer != "" && len([]rune(c.Customer)) > 120 {
		return fmt.Errorf("%w: customer 过长", ErrInvalidClaims)
	}
	if !ValidInstallID(c.InstallID) {
		return fmt.Errorf("%w: install_id 格式无效", ErrInvalidClaims)
	}
	if len(c.Edition) > 32 {
		return fmt.Errorf("%w: edition 过长", ErrInvalidClaims)
	}
	features, err := NormalizeFeatures(c.Features)
	if err != nil {
		return err
	}
	if len(features) == 0 {
		return fmt.Errorf("%w: 至少需要一个功能标识", ErrInvalidClaims)
	}
	c.Features = features
	if c.IssuedAt <= 0 {
		return fmt.Errorf("%w: issued_at 无效", ErrInvalidClaims)
	}
	if !c.Perpetual {
		if c.ExpiresAt <= 0 || c.ExpiresAt <= c.IssuedAt {
			return fmt.Errorf("%w: expires_at 无效", ErrInvalidClaims)
		}
	} else {
		c.ExpiresAt = 0
	}
	return nil
}

// Sign validates claims and returns an AT2.<payload>.<signature> license code.
func Sign(claims Claims, priv ed25519.PrivateKey) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("签发私钥无效")
	}
	claims.V = 2
	if err := NormalizeClaims(&claims); err != nil {
		return "", err
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("编码授权内容失败: %w", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := ed25519.Sign(priv, []byte(SignatureDomain+payload))
	return CodePrefix + "." + payload + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// VerifyCode parses an AT2 code, verifies its Ed25519 signature with pub and
// returns normalized claims. It does not check install binding or expiry.
func VerifyCode(code string, pub ed25519.PublicKey) (*Claims, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("授权公钥无效")
	}
	code = strings.TrimSpace(code)
	parts := strings.Split(code, ".")
	if len(parts) != 3 || parts[0] != CodePrefix || parts[1] == "" || parts[2] == "" {
		return nil, ErrInvalidFormat
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidFormat
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, ErrInvalidSignature
	}
	if !ed25519.Verify(pub, []byte(SignatureDomain+parts[1]), sig) {
		return nil, ErrInvalidSignature
	}
	var claims Claims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, ErrInvalidFormat
	}
	if err := NormalizeClaims(&claims); err != nil {
		return nil, err
	}
	return &claims, nil
}

// Evaluate checks install binding and expiry for verified claims.
func Evaluate(claims *Claims, installID string, now time.Time, graceDays int) Status {
	if graceDays < 0 {
		graceDays = 0
	}
	st := Status{InstallID: installID, GraceDays: graceDays}
	if claims == nil {
		st.State = StateUnlicensed
		st.Message = "尚未激活矿场管理授权"
		return st
	}
	st.LicenseID = claims.LicenseID
	st.Customer = claims.Customer
	st.Edition = claims.Edition
	st.Features = append([]string(nil), claims.Features...)
	st.IssuedAt = claims.IssuedAt
	st.ExpiresAt = claims.ExpiresAt
	st.Perpetual = claims.Perpetual
	st.Trial = claims.Trial
	st.Managed = claims.Managed
	if strings.TrimSpace(claims.InstallID) != strings.TrimSpace(installID) {
		st.State = StateInstallMismatch
		st.Message = "授权码不属于当前服务器安装码"
		return st
	}
	if claims.Perpetual {
		st.State = StateValid
		st.Active = true
		if claims.Trial {
			st.Message = "试用授权有效"
		} else {
			st.Message = "永久授权有效"
		}
		return st
	}
	nowUnix := now.Unix()
	st.ExpiresAt = claims.ExpiresAt
	if nowUnix <= claims.ExpiresAt {
		st.State = StateValid
		st.Active = true
		st.DaysRemaining = daysUntil(claims.ExpiresAt, nowUnix)
		if claims.Trial {
			st.Message = fmt.Sprintf("试用授权有效，剩余 %d 天", st.DaysRemaining)
		} else {
			st.Message = fmt.Sprintf("授权有效，剩余 %d 天", st.DaysRemaining)
		}
		return st
	}
	st.GraceUntil = claims.ExpiresAt + int64(graceDays)*86400
	if graceDays > 0 && nowUnix <= st.GraceUntil {
		st.State = StateGrace
		st.Active = true
		st.DaysRemaining = daysUntil(st.GraceUntil, nowUnix)
		st.Message = fmt.Sprintf("授权已于 %s 到期，宽限期剩余 %d 天，请及时续费",
			time.Unix(claims.ExpiresAt, 0).UTC().Format("2006-01-02"), st.DaysRemaining)
		return st
	}
	st.State = StateExpired
	st.Message = fmt.Sprintf("授权已于 %s 过期，矿场管理写操作已停用，请续费激活", time.Unix(claims.ExpiresAt, 0).UTC().Format("2006-01-02"))
	return st
}

func daysUntil(deadline, nowUnix int64) int {
	if deadline <= nowUnix {
		return 0
	}
	secs := deadline - nowUnix
	days := secs / 86400
	if secs%86400 != 0 {
		days++
	}
	if days < 1 {
		days = 1
	}
	return int(days)
}

// Options configures a Manager (primarily for tests).
type Options struct {
	GraceDays int
	Now       func() time.Time
}

type storedFile struct {
	SchemaVersion int    `json:"schema_version"`
	InstallID     string `json:"install_id"`
	LicenseCode   string `json:"license_code,omitempty"`
	ActivatedAtTs int64  `json:"activated_at_ts,omitempty"`
	UpdatedAtTs   int64  `json:"updated_at_ts,omitempty"`
}

// Manager persists the server install ID and activated license in
// <dataDir>/license.json (0600).
type Manager struct {
	mu         sync.RWMutex
	path       string
	pub        ed25519.PublicKey
	graceDays  int
	now        func() time.Time
	installID  string
	code       string
	claims     *Claims
	invalidMsg string
}

// NewManager creates a license manager using the production grace period.
func NewManager(dataDir string, pub ed25519.PublicKey) (*Manager, error) {
	return NewManagerWithOptions(dataDir, pub, Options{})
}

// NewManagerWithOptions creates a license manager with test overrides.
func NewManagerWithOptions(dataDir string, pub ed25519.PublicKey, opts Options) (*Manager, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("授权公钥无效")
	}
	if opts.GraceDays < 0 {
		return nil, errors.New("宽限天数不能为负")
	}
	graceDays := opts.GraceDays
	if graceDays == 0 {
		graceDays = DefaultGraceDays
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("授权数据目录不能为空")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建授权数据目录失败: %w", err)
	}
	m := &Manager{
		path:      filepath.Join(dataDir, "license.json"),
		pub:       pub,
		graceDays: graceDays,
		now:       nowFn,
	}
	raw, err := os.ReadFile(m.path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("读取授权文件失败: %w", err)
	}
	if err == nil {
		var sf storedFile
		if uerr := json.Unmarshal(raw, &sf); uerr == nil && ValidInstallID(strings.TrimSpace(sf.InstallID)) {
			m.installID = strings.TrimSpace(sf.InstallID)
			m.code = strings.TrimSpace(sf.LicenseCode)
		} else {
			// Preserve the damaged file for support before starting clean.
			_ = os.Rename(m.path, fmt.Sprintf("%s.corrupt-%d", m.path, nowFn().Unix()))
		}
	}
	if m.installID == "" {
		installID, ierr := newInstallID()
		if ierr != nil {
			return nil, ierr
		}
		m.installID = installID
		if err := m.saveLocked(storedFile{SchemaVersion: 1, InstallID: installID, UpdatedAtTs: nowFn().Unix()}); err != nil {
			return nil, err
		}
		return m, nil
	}
	if m.code != "" {
		claims, verr := VerifyCode(m.code, m.pub)
		if verr != nil {
			m.invalidMsg = verr.Error()
		} else {
			m.claims = claims
		}
	}
	return m, nil
}

func (m *Manager) saveLocked(sf storedFile) error {
	sf.SchemaVersion = 1
	sf.InstallID = m.installID
	raw, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return fmt.Errorf("编码授权文件失败: %w", err)
	}
	dir := filepath.Dir(m.path)
	tmp, err := os.CreateTemp(dir, ".license-*.tmp")
	if err != nil {
		return fmt.Errorf("创建授权临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("设置授权文件权限失败: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		return fmt.Errorf("写入授权文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("同步授权文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("关闭授权文件失败: %w", err)
	}
	if err := os.Rename(tmpName, m.path); err != nil {
		return fmt.Errorf("保存授权文件失败: %w", err)
	}
	cleanup = false
	return nil
}

// InstallID returns the server installation ID shown to customers.
func (m *Manager) InstallID() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.installID
}

// Status evaluates the current license state against the current clock.
func (m *Manager) Status() Status {
	if m == nil {
		return Status{State: StateUnlicensed, Message: "授权管理器未初始化"}
	}
	m.mu.RLock()
	installID := m.installID
	code := m.code
	claims := m.claims
	invalidMsg := m.invalidMsg
	graceDays := m.graceDays
	nowFn := m.now
	m.mu.RUnlock()
	if code == "" {
		st := Evaluate(nil, installID, nowFn(), graceDays)
		return st
	}
	if invalidMsg != "" || claims == nil {
		return Status{
			State: StateInvalid, InstallID: installID, GraceDays: graceDays,
			Message: "授权码无效: " + invalidMsg,
		}
	}
	return Evaluate(claims, installID, nowFn(), graceDays)
}

// FeatureEnabled reports whether the current license is active and grants feature.
func (m *Manager) FeatureEnabled(feature string) bool {
	return m.Status().HasFeature(feature)
}

// Activate verifies code, checks install binding/expiry and persists it.
// Features, install ID and signature are never modified; a new code replaces the old one.
func (m *Manager) Activate(code string) (Status, error) {
	if m == nil {
		return Status{}, errors.New("授权管理器未初始化")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return m.Status(), errors.New("请输入授权码")
	}
	claims, err := VerifyCode(code, m.pub)
	if err != nil {
		return m.Status(), fmt.Errorf("授权码无效: %w", err)
	}
	m.mu.RLock()
	installID := m.installID
	graceDays := m.graceDays
	nowFn := m.now
	m.mu.RUnlock()
	st := Evaluate(claims, installID, nowFn(), graceDays)
	switch st.State {
	case StateInstallMismatch:
		return st, errors.New("授权码不属于当前服务器安装码")
	case StateExpired:
		return st, errors.New("授权码已过期")
	case StateInvalid, StateUnlicensed:
		return st, errors.New(st.Message)
	}
	now := nowFn()
	prevStatus := m.Status()
	m.mu.Lock()
	defer m.mu.Unlock()
	sf := storedFile{
		SchemaVersion: 1,
		InstallID:     m.installID,
		LicenseCode:   code,
		ActivatedAtTs: now.Unix(),
		UpdatedAtTs:   now.Unix(),
	}
	if err := m.saveLocked(sf); err != nil {
		return prevStatus, err
	}
	m.code = code
	m.claims = claims
	m.invalidMsg = ""
	// Return the status evaluated with the saved license.
	grace := m.graceDays
	return Evaluate(m.claims, m.installID, now, grace), nil
}

// GenerateKeyPair creates a fresh Ed25519 keypair for vendor signing.
func GenerateKeyPair() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return pub, priv, nil
}

// EncodePublicKey returns the raw URL-safe base64 public key string.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.RawURLEncoding.EncodeToString(pub)
}

// DecodePublicKey parses a raw URL-safe base64 Ed25519 public key.
func DecodePublicKey(text string) (ed25519.PublicKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("授权公钥格式无效")
	}
	return ed25519.PublicKey(raw), nil
}

// EncodePrivateKey returns the raw URL-safe base64 private key string.
func EncodePrivateKey(priv ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(priv)
}

// DecodePrivateKey parses a raw URL-safe base64 Ed25519 private key seed/key.
func DecodePrivateKey(text string) (ed25519.PrivateKey, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, errors.New("授权私钥格式无效")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, errors.New("授权私钥长度无效")
	}
}
