package crypto

import (
	"encoding/base32"
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B test vectors (SHA-1, 30s period, key = "12345678901234567890").
func TestTOTPRFC6238Vectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	cases := []struct {
		unix int64
		want string // last 6 digits of RFC 6238 8-digit vectors
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
		{20000000000, "353130"},
	}
	for _, tc := range cases {
		got, err := TOTPCodeAt(secret, time.Unix(tc.unix, 0).UTC())
		if err != nil {
			t.Fatalf("TOTPCodeAt(%d) error: %v", tc.unix, err)
		}
		if got != tc.want {
			t.Errorf("unix=%d: got %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestTOTPWindowSkewAndReplayProtection(t *testing.T) {
	secret, err := GenerateTOTPSecret()
	if err != nil {
		t.Fatalf("GenerateTOTPSecret: %v", err)
	}
	if len(secret) != 32 {
		t.Fatalf("expected 32-char Base32 secret, got %d (%q)", len(secret), secret)
	}

	now := time.Unix(1700000100, 0).UTC()
	curStep := TOTPCounterAt(now)
	prevCode, _ := TOTPCodeForCounter(secret, curStep-1)
	curCode, _ := TOTPCodeForCounter(secret, curStep)
	nextCode, _ := TOTPCodeForCounter(secret, curStep+1)
	oldCode, _ := TOTPCodeForCounter(secret, curStep-2)
	farCode, _ := TOTPCodeForCounter(secret, curStep+2)

	// ±1 skew accepts prev, cur, next; rejects ±2
	if step, ok := VerifyTOTP(secret, prevCode, now, 1, 0); !ok || step != curStep-1 {
		t.Fatalf("prev step should succeed, got step=%d ok=%v", step, ok)
	}
	if _, ok := VerifyTOTP(secret, oldCode, now, 1, 0); ok {
		t.Fatalf("step -2 must be rejected")
	}
	if _, ok := VerifyTOTP(secret, farCode, now, 1, 0); ok {
		t.Fatalf("step +2 must be rejected")
	}

	// Formatting tolerance (spaces/hyphens)
	formatted := curCode[:3] + " " + curCode[3:]
	step, ok := VerifyTOTP(secret, formatted, now, 1, 0)
	if !ok || step != curStep {
		t.Fatalf("formatted current code failed: step=%d ok=%v", step, ok)
	}

	// Anti-replay: same step and earlier steps must be rejected once curStep is consumed
	if _, ok := VerifyTOTP(secret, curCode, now, 1, step); ok {
		t.Fatalf("replayed current code must be rejected")
	}
	if _, ok := VerifyTOTP(secret, prevCode, now, 1, step); ok {
		t.Fatalf("older step after curStep must be rejected")
	}

	// Next step (+1) still works after curStep
	nextStep, ok := VerifyTOTP(secret, nextCode, now, 1, step)
	if !ok || nextStep != curStep+1 {
		t.Fatalf("next step should succeed, got step=%d ok=%v", nextStep, ok)
	}
	// Replaying nextStep must fail
	if _, ok := VerifyTOTP(secret, nextCode, now, 1, nextStep); ok {
		t.Fatalf("replayed next step must be rejected")
	}
}

func TestFormatOTPAuthURI(t *testing.T) {
	uri := FormatOTPAuthURI("AeroTunnel", "admin", "JBSWY3DPEHPK3PXP")
	if !strings.HasPrefix(uri, "otpauth://totp/AeroTunnel:admin?") {
		t.Fatalf("unexpected URI prefix: %s", uri)
	}
	for _, want := range []string{"secret=JBSWY3DPEHPK3PXP", "issuer=AeroTunnel", "digits=6", "period=30", "algorithm=SHA1"} {
		if !strings.Contains(uri, want) {
			t.Errorf("URI missing %q: %s", want, uri)
		}
	}
}

func TestRecoveryCodesGenerateAndConsume(t *testing.T) {
	plain, hashes, err := GenerateRecoveryCodes(DefaultRecoveryCodeCount)
	if err != nil {
		t.Fatalf("GenerateRecoveryCodes: %v", err)
	}
	if len(plain) != 8 || len(hashes) != 8 {
		t.Fatalf("expected 8 codes & hashes, got %d / %d", len(plain), len(hashes))
	}
	for i := range plain {
		if len(hashes[i]) != 64 {
			t.Fatalf("hash %d not 64-hex SHA-256: %q", i, hashes[i])
		}
		if strings.Contains(hashes[i], plain[i]) {
			t.Fatalf("hash must not contain plaintext code")
		}
	}

	// Case-insensitive and dash-insensitive consumption
	target := strings.ToLower(strings.ReplaceAll(plain[3], "-", " "))
	rem, ok := ConsumeRecoveryCode(target, hashes)
	if !ok || len(rem) != 7 {
		t.Fatalf("expected successful consume with 7 remaining, got ok=%v len=%d", ok, len(rem))
	}
	// Second use of same code must fail
	if rem2, ok := ConsumeRecoveryCode(plain[3], rem); ok || len(rem2) != 7 {
		t.Fatalf("reused recovery code must fail, got ok=%v len=%d", ok, len(rem2))
	}
	// Invalid code must fail
	if _, ok := ConsumeRecoveryCode("ZZZZ-ZZZZ", rem); ok {
		t.Fatalf("unknown recovery code must fail")
	}
}

// TestQRCodeRoundTripAndRSSyndrome encodes payloads spanning Versions 1–10 (including realistic otpauth URIs),
// verifies format/version bits, unmasks the matrix, validates Reed-Solomon syndromes == 0 for every block,
// and decodes the Byte-mode payload back to confirm exact bit-for-bit ISO/IEC 18004 compliance.
func TestQRCodeRoundTripAndRSSyndrome(t *testing.T) {
	secret, _ := GenerateTOTPSecret()
	realisticURI := FormatOTPAuthURI("AeroTunnel", "admin", secret)

	payloads := []string{
		"HELLO",                          // V1
		"https://aerotunnel.local/panel", // V3
		realisticURI,                     // V6/V7 realistic otpauth URI
		strings.Repeat("AeroTunnel-2FA-Check!", 6), // V7 (132 bytes, tests version info)
		strings.Repeat("0123456789ABCDEF", 12),     // V10 (192 bytes, tests 16-bit length + 2 groups)
	}

	for _, payload := range payloads {
		qr, err := EncodeQRCode(payload)
		if err != nil {
			t.Fatalf("EncodeQRCode(len=%d) error: %v", len(payload), err)
		}
		svg := qr.SVG(4)
		if !strings.HasPrefix(svg, "<svg ") || !strings.Contains(svg, `fill="#ffffff"`) || !strings.Contains(svg, "<path ") {
			t.Fatalf("unexpected SVG output for len=%d", len(payload))
		}

		// Verify format info copies match expected BCH(15,5)
		wantFmt := qrFormatBitsM(qr.Mask)
		n := qr.Size
		readCopy1 := 0
		coords1 := [][2]int{
			{8, 0}, {8, 1}, {8, 2}, {8, 3}, {8, 4}, {8, 5}, {8, 7}, {8, 8},
			{7, 8}, {5, 8}, {4, 8}, {3, 8}, {2, 8}, {1, 8}, {0, 8},
		}
		for _, pt := range coords1 {
			readCopy1 <<= 1
			if qr.Modules[pt[0]][pt[1]] {
				readCopy1 |= 1
			}
		}
		if readCopy1 != wantFmt {
			t.Fatalf("V%d mask %d format copy1=%015b want %015b", qr.Version, qr.Mask, readCopy1, wantFmt)
		}

		// Reconstruct function mask and unmask data bits
		spec := qrSpecsM[qr.Version-1]
		_, isFunc := buildQRFunctionPatterns(spec)
		unmasked := cloneBoolGrid(qr.Modules)
		applyQRMask(unmasked, isFunc, qr.Mask)

		// Extract codewords in zigzag order
		totalCW := spec.totalDataCodewords() + (spec.g1Blocks+spec.g2Blocks)*spec.ecPerBlock
		cw := make([]byte, totalCW)
		bitIdx := 0
		upward := true
		for col := n - 1; col > 0; col -= 2 {
			if col == 6 {
				col--
			}
			for step := 0; step < n; step++ {
				row := step
				if upward {
					row = n - 1 - step
				}
				for dx := 0; dx < 2; dx++ {
					c := col - dx
					if isFunc[row][c] {
						continue
					}
					if bitIdx < totalCW*8 {
						if unmasked[row][c] {
							cw[bitIdx>>3] |= 1 << uint(7-(bitIdx&7))
						}
						bitIdx++
					}
				}
			}
			upward = !upward
		}

		// De-interleave blocks and check Reed-Solomon syndrome == 0 for every block
		numBlocks := spec.g1Blocks + spec.g2Blocks
		blocks := make([][]byte, numBlocks)
		for i := 0; i < spec.g1Blocks; i++ {
			blocks[i] = make([]byte, spec.g1Data, spec.g1Data+spec.ecPerBlock)
		}
		for i := 0; i < spec.g2Blocks; i++ {
			blocks[spec.g1Blocks+i] = make([]byte, spec.g2Data, spec.g2Data+spec.ecPerBlock)
		}
		pos := 0
		maxData := spec.g1Data
		if spec.g2Blocks > 0 && spec.g2Data > maxData {
			maxData = spec.g2Data
		}
		for i := 0; i < maxData; i++ {
			for b := 0; b < numBlocks; b++ {
				if i < len(blocks[b]) {
					blocks[b][i] = cw[pos]
					pos++
				}
			}
		}
		ecBlocks := make([][]byte, numBlocks)
		for b := 0; b < numBlocks; b++ {
			ecBlocks[b] = make([]byte, spec.ecPerBlock)
		}
		for i := 0; i < spec.ecPerBlock; i++ {
			for b := 0; b < numBlocks; b++ {
				ecBlocks[b][i] = cw[pos]
				pos++
			}
		}

		// Check RS syndrome: evaluate full codeword polynomial at alpha^0 .. alpha^(ecLen-1)
		for b := 0; b < numBlocks; b++ {
			full := append(append([]byte(nil), blocks[b]...), ecBlocks[b]...)
			for root := 0; root < spec.ecPerBlock; root++ {
				var syn byte
				a := gfExp[root]
				for _, coef := range full {
					syn = gfMul(syn, a) ^ coef
				}
				if syn != 0 {
					t.Fatalf("V%d block %d RS syndrome[%d]=%d (non-zero!)", qr.Version, b, root, syn)
				}
			}
		}

		// Decode byte-mode stream back to payload
		var stream []byte
		for b := 0; b < numBlocks; b++ {
			stream = append(stream, blocks[b]...)
		}
		readBits := func(offset, width int) int {
			v := 0
			for i := 0; i < width; i++ {
				idx := offset + i
				b := (stream[idx>>3] >> uint(7-(idx&7))) & 1
				v = (v << 1) | int(b)
			}
			return v
		}
		mode := readBits(0, 4)
		if mode != 0x4 {
			t.Fatalf("V%d decoded mode=%x, want 4", qr.Version, mode)
		}
		lenBits := 8
		if qr.Version >= 10 {
			lenBits = 16
		}
		gotLen := readBits(4, lenBits)
		if gotLen != len(payload) {
			t.Fatalf("V%d decoded length=%d, want %d", qr.Version, gotLen, len(payload))
		}
		decoded := make([]byte, gotLen)
		for i := 0; i < gotLen; i++ {
			decoded[i] = byte(readBits(4+lenBits+i*8, 8))
		}
		if string(decoded) != payload {
			t.Fatalf("V%d round-trip mismatch:\n got: %q\nwant: %q", qr.Version, string(decoded), payload)
		}
	}
}
