package crypto

import (
	"errors"
	"fmt"
	"strings"
)

// Pure Go zero-dependency ISO/IEC 18004 QR Code encoder (Byte mode, ECC level M, Versions 1–10)
// producing a compact self-contained SVG with a 4-module white quiet zone.

type qrVersionSpec struct {
	version      int
	size         int
	ecPerBlock   int
	g1Blocks     int
	g1Data       int
	g2Blocks     int
	g2Data       int
	alignCenters []int
}

func (s qrVersionSpec) totalDataCodewords() int {
	return s.g1Blocks*s.g1Data + s.g2Blocks*s.g2Data
}

func (s qrVersionSpec) maxBytes() int {
	headerBits := 4 + 8
	if s.version >= 10 {
		headerBits = 4 + 16
	}
	return (s.totalDataCodewords()*8 - headerBits) / 8
}

// ISO/IEC 18004 Table 9 (Error Correction Level M) & Annex E alignment coordinates.
var qrSpecsM = []qrVersionSpec{
	{1, 21, 10, 1, 16, 0, 0, nil},
	{2, 25, 16, 1, 28, 0, 0, []int{6, 18}},
	{3, 29, 26, 1, 44, 0, 0, []int{6, 22}},
	{4, 33, 18, 2, 32, 0, 0, []int{6, 26}},
	{5, 37, 24, 2, 43, 0, 0, []int{6, 30}},
	{6, 41, 16, 4, 27, 0, 0, []int{6, 34}},
	{7, 45, 18, 4, 31, 0, 0, []int{6, 22, 38}},
	{8, 49, 22, 2, 38, 2, 39, []int{6, 24, 42}},
	{9, 53, 22, 3, 36, 2, 37, []int{6, 26, 46}},
	{10, 57, 26, 4, 43, 1, 44, []int{6, 28, 50}},
}

// QRCodeMatrix holds an encoded QR Code boolean matrix (true = dark module).
type QRCodeMatrix struct {
	Version int
	Size    int
	Mask    int
	Modules [][]bool
}

// EncodeQRCode encodes payload as an ISO/IEC 18004 Byte-mode QR Code at Error Correction Level M.
func EncodeQRCode(payload string) (*QRCodeMatrix, error) {
	raw := []byte(payload)
	if len(raw) == 0 {
		return nil, errors.New("二维码内容不能为空")
	}
	var spec qrVersionSpec
	found := false
	for _, s := range qrSpecsM {
		if len(raw) <= s.maxBytes() {
			spec = s
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("二维码内容过长 (%d 字节，最大支持 %d 字节)", len(raw), qrSpecsM[len(qrSpecsM)-1].maxBytes())
	}

	codewords := buildQRCodewords(raw, spec)
	baseMod, isFunc := buildQRFunctionPatterns(spec)
	placeQRCodewords(baseMod, isFunc, codewords)

	bestMask := 0
	bestPenalty := int(^uint(0) >> 1)
	var bestModules [][]bool
	for mask := 0; mask < 8; mask++ {
		cand := cloneBoolGrid(baseMod)
		applyQRMask(cand, isFunc, mask)
		writeQRFormatInfo(cand, mask)
		if spec.version >= 7 {
			writeQRVersionInfo(cand, spec.version)
		}
		pen := qrPenaltyScore(cand)
		if pen < bestPenalty {
			bestPenalty = pen
			bestMask = mask
			bestModules = cand
		}
	}

	return &QRCodeMatrix{
		Version: spec.version,
		Size:    spec.size,
		Mask:    bestMask,
		Modules: bestModules,
	}, nil
}

// RenderQRSVG encodes payload and returns an offline self-contained SVG string with a white quiet zone.
func RenderQRSVG(payload string) (string, error) {
	qr, err := EncodeQRCode(payload)
	if err != nil {
		return "", err
	}
	return qr.SVG(4), nil
}

// SVG renders the QR matrix as a crisp self-contained SVG path with quiet-zone margin.
func (q *QRCodeMatrix) SVG(quiet int) string {
	if quiet < 0 {
		quiet = 0
	}
	total := q.Size + 2*quiet
	var path strings.Builder
	path.Grow(q.Size * q.Size * 4)
	for r := 0; r < q.Size; r++ {
		c := 0
		for c < q.Size {
			if !q.Modules[r][c] {
				c++
				continue
			}
			start := c
			for c < q.Size && q.Modules[r][c] {
				c++
			}
			run := c - start
			fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", start+quiet, r+quiet, run, run)
		}
	}
	return fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="2FA QR Code"><rect width="%d" height="%d" fill="#ffffff"/><path d="%s" fill="#111111"/></svg>`,
		total, total, total, total, path.String(),
	)
}

func buildQRCodewords(payload []byte, spec qrVersionSpec) []byte {
	totalData := spec.totalDataCodewords()
	bits := make([]byte, 0, totalData*8)
	appendBits := func(val uint32, width int) {
		for i := width - 1; i >= 0; i-- {
			bits = append(bits, byte((val>>i)&1))
		}
	}

	// Byte mode indicator: 0100
	appendBits(0x4, 4)
	if spec.version >= 10 {
		appendBits(uint32(len(payload)), 16)
	} else {
		appendBits(uint32(len(payload)), 8)
	}
	for _, b := range payload {
		appendBits(uint32(b), 8)
	}

	// Terminator (up to 4 zero bits)
	capBits := totalData * 8
	term := capBits - len(bits)
	if term > 4 {
		term = 4
	}
	for i := 0; i < term; i++ {
		bits = append(bits, 0)
	}
	// Pad to byte boundary
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}

	dataBytes := make([]byte, 0, totalData)
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			b = (b << 1) | bits[i+j]
		}
		dataBytes = append(dataBytes, b)
	}
	// Alternating pad bytes 0xEC, 0x11
	pad := [2]byte{0xEC, 0x11}
	for i := 0; len(dataBytes) < totalData; i++ {
		dataBytes = append(dataBytes, pad[i&1])
	}

	// Split into blocks and compute Reed-Solomon EC codewords
	numBlocks := spec.g1Blocks + spec.g2Blocks
	dataBlocks := make([][]byte, 0, numBlocks)
	ecBlocks := make([][]byte, 0, numBlocks)
	gen := rsGeneratorPoly(spec.ecPerBlock)

	off := 0
	for i := 0; i < spec.g1Blocks; i++ {
		blk := dataBytes[off : off+spec.g1Data]
		off += spec.g1Data
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, gen))
	}
	for i := 0; i < spec.g2Blocks; i++ {
		blk := dataBytes[off : off+spec.g2Data]
		off += spec.g2Data
		dataBlocks = append(dataBlocks, blk)
		ecBlocks = append(ecBlocks, rsRemainder(blk, gen))
	}

	// Interleave data codewords, then EC codewords
	maxDataLen := spec.g1Data
	if spec.g2Blocks > 0 && spec.g2Data > maxDataLen {
		maxDataLen = spec.g2Data
	}
	out := make([]byte, 0, totalData+numBlocks*spec.ecPerBlock)
	for i := 0; i < maxDataLen; i++ {
		for _, blk := range dataBlocks {
			if i < len(blk) {
				out = append(out, blk[i])
			}
		}
	}
	for i := 0; i < spec.ecPerBlock; i++ {
		for _, blk := range ecBlocks {
			out = append(out, blk[i])
		}
	}
	return out
}

// GF(256) arithmetic with primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11d).
var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

func rsGeneratorPoly(degree int) []byte {
	poly := []byte{1}
	for i := 0; i < degree; i++ {
		next := make([]byte, len(poly)+1)
		root := gfExp[i]
		for j, coef := range poly {
			next[j] ^= coef
			next[j+1] ^= gfMul(coef, root)
		}
		poly = next
	}
	return poly // length degree+1, poly[0] == 1
}

func rsRemainder(data, gen []byte) []byte {
	ecLen := len(gen) - 1
	rem := make([]byte, ecLen)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[ecLen-1] = 0
		if factor != 0 {
			for i := 0; i < ecLen; i++ {
				rem[i] ^= gfMul(gen[i+1], factor)
			}
		}
	}
	return rem
}

func newBoolGrid(size int) [][]bool {
	g := make([][]bool, size)
	for i := range g {
		g[i] = make([]bool, size)
	}
	return g
}

func cloneBoolGrid(src [][]bool) [][]bool {
	dst := make([][]bool, len(src))
	for i := range src {
		dst[i] = append([]bool(nil), src[i]...)
	}
	return dst
}

func buildQRFunctionPatterns(spec qrVersionSpec) (modules [][]bool, isFunc [][]bool) {
	n := spec.size
	modules = newBoolGrid(n)
	isFunc = newBoolGrid(n)

	setFunc := func(r, c int, dark bool) {
		if r >= 0 && r < n && c >= 0 && c < n {
			modules[r][c] = dark
			isFunc[r][c] = true
		}
	}

	// 3 Finder patterns + 1-module white separators
	drawFinder := func(topR, topC int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				r, c := topR+dr, topC+dc
				if r < 0 || r >= n || c < 0 || c >= n {
					continue
				}
				dark := false
				if dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 {
					if dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4) {
						dark = true
					}
				}
				setFunc(r, c, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, n-7)
	drawFinder(n-7, 0)

	// Alignment patterns
	for _, cr := range spec.alignCenters {
		for _, cc := range spec.alignCenters {
			if (cr < 9 && cc < 9) || (cr < 9 && cc >= n-8) || (cr >= n-8 && cc < 9) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					dark := dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
					setFunc(cr+dr, cc+dc, dark)
				}
			}
		}
	}

	// Timing patterns
	for i := 8; i < n-8; i++ {
		dark := i%2 == 0
		if !isFunc[6][i] {
			setFunc(6, i, dark)
		}
		if !isFunc[i][6] {
			setFunc(i, 6, dark)
		}
	}

	// Reserve format information strips + fixed dark module
	for i := 0; i <= 8; i++ {
		if i != 6 {
			setFunc(8, i, false)
			setFunc(i, 8, false)
		}
	}
	for i := n - 8; i < n; i++ {
		setFunc(8, i, false)
	}
	for i := n - 7; i < n; i++ {
		setFunc(i, 8, false)
	}
	setFunc(n-8, 8, true) // Dark module

	// Reserve version information blocks (Version >= 7)
	if spec.version >= 7 {
		for r := 0; r < 6; r++ {
			for c := n - 11; c < n-8; c++ {
				setFunc(r, c, false)
				setFunc(c, r, false)
			}
		}
	}

	return modules, isFunc
}

func placeQRCodewords(modules, isFunc [][]bool, codewords []byte) {
	n := len(modules)
	bitIdx := 0
	totalBits := len(codewords) * 8
	upward := true

	for col := n - 1; col > 0; col -= 2 {
		if col == 6 {
			col-- // Skip vertical timing strip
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
				dark := false
				if bitIdx < totalBits {
					dark = ((codewords[bitIdx>>3] >> uint(7-(bitIdx&7))) & 1) == 1
					bitIdx++
				}
				modules[row][c] = dark
			}
		}
		upward = !upward
	}
}

func qrMaskBit(mask, r, c int) bool {
	switch mask {
	case 0:
		return (r+c)%2 == 0
	case 1:
		return r%2 == 0
	case 2:
		return c%3 == 0
	case 3:
		return (r+c)%3 == 0
	case 4:
		return ((r/2)+(c/3))%2 == 0
	case 5:
		return ((r*c)%2)+((r*c)%3) == 0
	case 6:
		return (((r*c)%2)+((r*c)%3))%2 == 0
	case 7:
		return (((r+c)%2)+((r*c)%3))%2 == 0
	default:
		return false
	}
}

func applyQRMask(modules, isFunc [][]bool, mask int) {
	n := len(modules)
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			if !isFunc[r][c] && qrMaskBit(mask, r, c) {
				modules[r][c] = !modules[r][c]
			}
		}
	}
}

func qrFormatBitsM(mask int) int {
	// ECC Level M indicator = 00
	data := mask & 0x7
	rem := data << 10
	for i := 14; i >= 10; i-- {
		if (rem>>i)&1 != 0 {
			rem ^= 0x537 << (i - 10)
		}
	}
	return ((data << 10) | rem) ^ 0x5412
}

func writeQRFormatInfo(modules [][]bool, mask int) {
	n := len(modules)
	bits := qrFormatBitsM(mask)
	bit := func(i int) bool { return ((bits >> i) & 1) == 1 }

	// Copy 1: around top-left finder (bit 14 at (8,0) .. bit 0 at (0,8))
	modules[8][0] = bit(14)
	modules[8][1] = bit(13)
	modules[8][2] = bit(12)
	modules[8][3] = bit(11)
	modules[8][4] = bit(10)
	modules[8][5] = bit(9)
	modules[8][7] = bit(8)
	modules[8][8] = bit(7)
	modules[7][8] = bit(6)
	modules[5][8] = bit(5)
	modules[4][8] = bit(4)
	modules[3][8] = bit(3)
	modules[2][8] = bit(2)
	modules[1][8] = bit(1)
	modules[0][8] = bit(0)

	// Copy 2: bottom-left (bits 14..8) and top-right (bits 7..0)
	for i := 0; i < 7; i++ {
		modules[n-1-i][8] = bit(14 - i)
	}
	for i := 0; i < 8; i++ {
		modules[8][n-8+i] = bit(7 - i)
	}
	modules[n-8][8] = true
}

func qrVersionBits(version int) int {
	rem := version << 12
	for i := 17; i >= 12; i-- {
		if (rem>>i)&1 != 0 {
			rem ^= 0x1f25 << (i - 12)
		}
	}
	return (version << 12) | rem
}

func writeQRVersionInfo(modules [][]bool, version int) {
	n := len(modules)
	bits := qrVersionBits(version)
	for i := 0; i < 18; i++ {
		dark := ((bits >> i) & 1) == 1
		a := n - 11 + (i % 3)
		b := i / 3
		modules[a][b] = dark // bottom-left
		modules[b][a] = dark // top-right
	}
}

// qrPenaltyScore evaluates the 4 ISO/IEC 18004 mask penalty rules.
func qrPenaltyScore(m [][]bool) int {
	n := len(m)
	penalty := 0

	// Rule 1: 5+ consecutive same-color modules in rows and columns
	for r := 0; r < n; r++ {
		run := 1
		for c := 1; c < n; c++ {
			if m[r][c] == m[r][c-1] {
				run++
			} else {
				if run >= 5 {
					penalty += 3 + (run - 5)
				}
				run = 1
			}
		}
		if run >= 5 {
			penalty += 3 + (run - 5)
		}
	}
	for c := 0; c < n; c++ {
		run := 1
		for r := 1; r < n; r++ {
			if m[r][c] == m[r-1][c] {
				run++
			} else {
				if run >= 5 {
					penalty += 3 + (run - 5)
				}
				run = 1
			}
		}
		if run >= 5 {
			penalty += 3 + (run - 5)
		}
	}

	// Rule 2: 2x2 blocks of same color
	for r := 0; r < n-1; r++ {
		for c := 0; c < n-1; c++ {
			v := m[r][c]
			if m[r][c+1] == v && m[r+1][c] == v && m[r+1][c+1] == v {
				penalty += 3
			}
		}
	}

	// Rule 3: finder-like 1:1:3:1:1 patterns with 4 light modules on either side
	checkFinderLike := func(line []bool) int {
		p := 0
		for i := 0; i+10 < len(line); i++ {
			// 10111010000 or 00001011101
			if line[i] && !line[i+1] && line[i+2] && line[i+3] && line[i+4] && !line[i+5] && line[i+6] &&
				!line[i+7] && !line[i+8] && !line[i+9] && !line[i+10] {
				p += 40
			}
			if !line[i] && !line[i+1] && !line[i+2] && !line[i+3] &&
				line[i+4] && !line[i+5] && line[i+6] && line[i+7] && line[i+8] && !line[i+9] && line[i+10] {
				p += 40
			}
		}
		return p
	}
	colBuf := make([]bool, n)
	for r := 0; r < n; r++ {
		penalty += checkFinderLike(m[r])
	}
	for c := 0; c < n; c++ {
		for r := 0; r < n; r++ {
			colBuf[r] = m[r][c]
		}
		penalty += checkFinderLike(colBuf)
	}

	// Rule 4: balance of dark vs light modules
	dark := 0
	for r := 0; r < n; r++ {
		for c := 0; c < n; c++ {
			if m[r][c] {
				dark++
			}
		}
	}
	total := n * n
	k := (dark*100)/total - 50
	if k < 0 {
		k = -k
	}
	penalty += (k / 5) * 10
	return penalty
}
