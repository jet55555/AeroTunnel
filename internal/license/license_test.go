package license

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func mustKeyPair(t *testing.T) ([]byte, []byte) {
	t.Helper()
	pub, priv, err := GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestSignVerifyAndTamperRejection(t *testing.T) {
	pub, priv := mustKeyPair(t)
	now := time.Unix(1800000000, 0)
	claims := Claims{
		V: 2, LicenseID: "lic_test_1", Customer: "测试矿场", InstallID: "inst_0123456789abcdef01234567",
		Edition: "pro", Features: []string{"fleet_asic", "fleet_gpu"}, IssuedAt: now.Unix(),
		ExpiresAt: now.Add(365 * 24 * time.Hour).Unix(), Managed: true,
	}
	code, err := Sign(claims, priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if !strings.HasPrefix(code, "AT2.") || strings.Count(code, ".") != 2 {
		t.Fatalf("unexpected code format: %s", code)
	}
	got, err := VerifyCode(code, pub)
	if err != nil {
		t.Fatalf("VerifyCode: %v", err)
	}
	if got.LicenseID != claims.LicenseID || got.Customer != claims.Customer || len(got.Features) != 2 || got.Features[1] != "fleet_gpu" {
		t.Fatalf("claims mismatch: %+v", got)
	}
	// Tamper payload.
	parts := strings.Split(code, ".")
	tampered := parts[0] + "." + parts[1][:len(parts[1])-1] + "A." + parts[2]
	if _, err := VerifyCode(tampered, pub); err == nil {
		t.Fatal("tampered payload accepted")
	}
	// Wrong key.
	otherPub, _ := mustKeyPair(t)
	if _, err := VerifyCode(code, otherPub); err == nil {
		t.Fatal("wrong public key accepted")
	}
	// Malformed.
	for _, bad := range []string{"", "AT1.x.y", "AT2.bad.sig", "AT2." + parts[1] + "." + parts[2] + ".x"} {
		if _, err := VerifyCode(bad, pub); err == nil {
			t.Fatalf("malformed code accepted: %q", bad)
		}
	}
}

func TestGenerateWithDifferentEd25519Seeds(t *testing.T) {
	pub1, priv1 := mustKeyPair(t)
	pub2, priv2 := mustKeyPair(t)
	claims := Claims{
		V: 2, LicenseID: "lic_seed", InstallID: "inst_0123456789abcdef01234567",
		Features: []string{"fleet_asic"}, IssuedAt: 100, Perpetual: true,
	}
	code, err := Sign(claims, priv1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyCode(code, pub2); err == nil {
		t.Fatal("license verified with unrelated key")
	}
	if _, err := Sign(claims, priv2[:len(priv2)-1]); err == nil {
		t.Fatal("truncated private key accepted")
	}
	if _, err := VerifyCode(code, pub1); err != nil {
		t.Fatalf("valid perpetual license rejected: %v", err)
	}
}

func TestClaimsValidation(t *testing.T) {
	now := int64(1000)
	base := Claims{V: 2, LicenseID: "lic_1", InstallID: "inst_0123456789abcdef01234567", Features: []string{"fleet_asic"}, IssuedAt: now, ExpiresAt: now + 100}
	bad := []Claims{
		{V: 1, LicenseID: "x", InstallID: base.InstallID, Features: base.Features, IssuedAt: now, ExpiresAt: now + 1},
		{V: 2, LicenseID: "", InstallID: base.InstallID, Features: base.Features, IssuedAt: now, ExpiresAt: now + 1},
		{V: 2, LicenseID: "x", InstallID: "bad", Features: base.Features, IssuedAt: now, ExpiresAt: now + 1},
		{V: 2, LicenseID: "x", InstallID: base.InstallID, Features: nil, IssuedAt: now, ExpiresAt: now + 1},
		{V: 2, LicenseID: "x", InstallID: base.InstallID, Features: []string{"bad feature"}, IssuedAt: now, ExpiresAt: now + 1},
		{V: 2, LicenseID: "x", InstallID: base.InstallID, Features: base.Features, IssuedAt: now, ExpiresAt: now},
		{V: 2, LicenseID: "x", InstallID: base.InstallID, Features: base.Features, IssuedAt: 0, ExpiresAt: now + 1},
	}
	for i := range bad {
		if err := NormalizeClaims(&bad[i]); err == nil {
			t.Fatalf("invalid claims accepted: %+v", bad[i])
		}
	}
	if err := NormalizeClaims(&base); err != nil {
		t.Fatalf("valid claims rejected: %v", err)
	}
}

func TestEvaluateInstallExpiryGraceAndPerpetual(t *testing.T) {
	install := "inst_0123456789abcdef01234567"
	now := time.Unix(1800000000, 0)
	claims := &Claims{
		V: 2, LicenseID: "lic_eval", InstallID: install, Features: []string{"fleet_asic", "fleet_gpu"},
		IssuedAt: now.Add(-time.Hour).Unix(), ExpiresAt: now.Add(24 * time.Hour).Unix(),
	}
	st := Evaluate(claims, install, now, 7)
	if st.State != StateValid || !st.Active || !st.HasFeature("fleet_asic") || st.HasFeature("fleet_unknown") {
		t.Fatalf("valid evaluation wrong: %+v", st)
	}
	if st.DaysRemaining != 1 {
		t.Fatalf("days remaining=%d want 1", st.DaysRemaining)
	}
	mismatch := Evaluate(claims, "inst_ffffffffffffffffffffffff", now, 7)
	if mismatch.State != StateInstallMismatch || mismatch.Active || mismatch.HasFeature("fleet_asic") {
		t.Fatalf("install mismatch wrong: %+v", mismatch)
	}
	// Exactly expired -> grace.
	atExpiry := time.Unix(claims.ExpiresAt+1, 0)
	grace := Evaluate(claims, install, atExpiry, 7)
	if grace.State != StateGrace || !grace.Active || !grace.HasFeature("fleet_gpu") || grace.DaysRemaining != 7 {
		t.Fatalf("grace evaluation wrong: %+v", grace)
	}
	// Past grace -> expired and no feature.
	expired := Evaluate(claims, install, time.Unix(claims.ExpiresAt+7*86400+1, 0), 7)
	if expired.State != StateExpired || expired.Active || expired.HasFeature("fleet_asic") {
		t.Fatalf("expired evaluation wrong: %+v", expired)
	}
	// Grace days 0 disables grace.
	noGrace := Evaluate(claims, install, atExpiry, 0)
	if noGrace.State != StateExpired || noGrace.Active {
		t.Fatalf("grace disabled evaluation wrong: %+v", noGrace)
	}
	perpetual := &Claims{V: 2, LicenseID: "lic_perm", InstallID: install, Features: []string{"fleet_asic"}, IssuedAt: 10, Perpetual: true}
	pst := Evaluate(perpetual, install, time.Unix(9999999999, 0), 7)
	if pst.State != StateValid || !pst.Active || !pst.Perpetual || !pst.HasFeature("fleet_asic") {
		t.Fatalf("perpetual evaluation wrong: %+v", pst)
	}
	unlicensed := Evaluate(nil, install, now, 7)
	if unlicensed.State != StateUnlicensed || unlicensed.Active || unlicensed.HasFeature("fleet_asic") {
		t.Fatalf("unlicensed evaluation wrong: %+v", unlicensed)
	}
}

func TestManagerInstallIDPersistActivateAndReload(t *testing.T) {
	pub, priv := mustKeyPair(t)
	dir := t.TempDir()
	fakeNow := time.Unix(1800000000, 0)
	m, err := NewManagerWithOptions(dir, pub, Options{Now: func() time.Time { return fakeNow }})
	if err != nil {
		t.Fatal(err)
	}
	install := m.InstallID()
	if !ValidInstallID(install) {
		t.Fatalf("install id invalid: %q", install)
	}
	if st := m.Status(); st.State != StateUnlicensed || st.Active || st.InstallID != install || st.GraceDays != 7 {
		t.Fatalf("initial status wrong: %+v", st)
	}
	if m.FeatureEnabled("fleet_asic") {
		t.Fatal("unlicensed manager enabled feature")
	}
	// Invalid signature rejected and does not change state.
	otherPub, otherPriv := mustKeyPair(t)
	_ = otherPub
	codeOther, err := Sign(Claims{V: 2, LicenseID: "lic_other", InstallID: install, Features: []string{"fleet_asic"}, IssuedAt: fakeNow.Unix(), ExpiresAt: fakeNow.Add(24 * time.Hour).Unix()}, otherPriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Activate(codeOther); err == nil {
		t.Fatal("other-key license accepted")
	}
	if st := m.Status(); st.State != StateUnlicensed {
		t.Fatalf("failed activation changed status: %+v", st)
	}
	// Install mismatch rejected.
	codeMismatch, err := Sign(Claims{V: 2, LicenseID: "lic_mismatch", InstallID: "inst_ffffffffffffffffffffffff", Features: []string{"fleet_asic"}, IssuedAt: fakeNow.Unix(), ExpiresAt: fakeNow.Add(24 * time.Hour).Unix()}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Activate(codeMismatch); err == nil || !strings.Contains(err.Error(), "安装码") {
		t.Fatalf("install mismatch activation err=%v", err)
	}
	// Expired code rejected.
	codeExpired, err := Sign(Claims{V: 2, LicenseID: "lic_expired", InstallID: install, Features: []string{"fleet_asic"}, IssuedAt: fakeNow.Add(-60 * 24 * time.Hour).Unix(), ExpiresAt: fakeNow.Add(-8 * 24 * time.Hour).Unix()}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Activate(codeExpired); err == nil {
		t.Fatal("expired license accepted")
	}
	// Valid license persists; restart reloads.
	code, err := Sign(Claims{V: 2, LicenseID: "lic_ok", Customer: "测试", InstallID: install, Features: []string{"fleet_asic"}, IssuedAt: fakeNow.Unix(), ExpiresAt: fakeNow.Add(30 * 24 * time.Hour).Unix()}, priv)
	if err != nil {
		t.Fatal(err)
	}
	st, err := m.Activate(code)
	if err != nil {
		t.Fatalf("Activate: %v", err)
	}
	if st.State != StateValid || !st.Active || !st.HasFeature("fleet_asic") || st.HasFeature("fleet_gpu") {
		t.Fatalf("activated status wrong: %+v", st)
	}
	info, err := os.Stat(filepath.Join(dir, "license.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("license file mode=%o want 0600", info.Mode().Perm())
	}
	m2, err := NewManagerWithOptions(dir, pub, Options{Now: func() time.Time { return fakeNow }})
	if err != nil {
		t.Fatal(err)
	}
	if m2.InstallID() != install || !m2.FeatureEnabled("fleet_asic") || m2.FeatureEnabled("fleet_gpu") {
		t.Fatalf("reloaded manager wrong: id=%s status=%+v", m2.InstallID(), m2.Status())
	}
	// Expiry transitions manager status and denies features.
	fakeNow = fakeNow.Add(30*24*time.Hour + 24*time.Hour)
	if st := m2.Status(); st.State != StateGrace || !st.Active || !st.HasFeature("fleet_asic") {
		t.Fatalf("grace state wrong: %+v", st)
	}
	fakeNow = fakeNow.Add(8 * 24 * time.Hour)
	if st := m2.Status(); st.State != StateExpired || st.Active || m2.FeatureEnabled("fleet_asic") {
		t.Fatalf("expired state wrong: %+v", st)
	}
	// Tampered persisted code surfaces invalid state, not a crash.
	path := filepath.Join(dir, "license.json")
	raw, _ := os.ReadFile(path)
	var sf map[string]any
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatal(err)
	}
	codeStr, _ := sf["license_code"].(string)
	parts := strings.Split(codeStr, ".")
	if len(parts) != 3 || len(parts[2]) < 8 {
		t.Fatalf("unexpected persisted code: %q", codeStr)
	}
	// Flip a character in the middle of the signature payload. Do not touch the
	// final base64url character: its unused padding bits can decode to the same
	// signature bytes depending on the original signature's random trailing bits.
	sig := parts[2]
	idx := len(sig) / 2
	repl := byte('A')
	if sig[idx] == 'A' {
		repl = 'B'
	}
	parts[2] = sig[:idx] + string(repl) + sig[idx+1:]
	sf["license_code"] = strings.Join(parts, ".")
	bad, _ := json.Marshal(sf)
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	m3, err := NewManagerWithOptions(dir, pub, Options{Now: func() time.Time { return fakeNow }})
	if err != nil {
		t.Fatal(err)
	}
	if st := m3.Status(); st.State != StateInvalid || st.Active || m3.FeatureEnabled("fleet_asic") {
		t.Fatalf("tampered persisted license not invalid: %+v", st)
	}
}

func TestManagerCorruptFileRecoversWithNewInstallID(t *testing.T) {
	pub, _ := mustKeyPair(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "license.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := NewManagerWithOptions(dir, pub, Options{})
	if err != nil {
		t.Fatalf("corrupt license file must not prevent startup: %v", err)
	}
	if !ValidInstallID(m.InstallID()) {
		t.Fatalf("recovered install id invalid: %q", m.InstallID())
	}
	if st := m.Status(); st.State != StateUnlicensed {
		t.Fatalf("recovered status=%+v", st)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "license.json.corrupt-*"))
	if len(matches) != 1 {
		t.Fatalf("corrupt backup not preserved: %v", matches)
	}
}

func TestDefaultPublicKeyIsConfigured(t *testing.T) {
	pub := DefaultPublicKey()
	if len(pub) != 32 {
		t.Fatalf("embedded default public key invalid (len=%d)", len(pub))
	}
}
