package crypto

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ProtocolVersion byte = 0x01

	CipherAES256GCM byte = 0x01
	CipherAES128GCM byte = 0x02

	FlagObfsPadding byte = 0x01
	FlagCompress    byte = 0x02
	FlagMux         byte = 0x04

	FrameData           byte = 0x01
	FramePing           byte = 0x02
	FramePong           byte = 0x03
	FrameClose          byte = 0x04
	FrameDataCompressed byte = 0x05
	FrameMuxOpen        byte = 0x10
	FrameMuxData        byte = 0x11
	FrameMuxClose       byte = 0x12
	FrameMuxWindow      byte = 0x13

	MaxPayloadSize = 16384 // 16 KB per encrypted frame
	ClientSaltSize = 32
	ServerSaltSize = 16
	AEADTagSize    = 16
	AEADNonceSize  = 12

	MaxHandshakeSkew = 120 * time.Second
)

var (
	ErrInvalidPSK       = errors.New("invalid pre-shared key")
	ErrHandshakeFailed  = errors.New("tunnel handshake failed")
	ErrReplayDetected   = errors.New("replay detected")
	ErrUnsupportedSuite = errors.New("unsupported cipher suite")
	ErrFrameTooLarge    = errors.New("encrypted frame too large")
	ErrConnClosed       = errors.New("tunnel connection closed")
)

// CipherSuiteFromName maps a human-readable cipher name to its wire ID.
func CipherSuiteFromName(name string) byte {
	switch name {
	case "aes-128-gcm":
		return CipherAES128GCM
	default:
		return CipherAES256GCM
	}
}

// CipherNameFromSuite returns the canonical cipher suite name.
func CipherNameFromSuite(id byte) string {
	switch id {
	case CipherAES128GCM:
		return "aes-128-gcm"
	default:
		return "aes-256-gcm"
	}
}

// hkdfSHA256 implements RFC 5869 HKDF-SHA256 (zero external dependencies).
func hkdfSHA256(secret, salt, info []byte, length int) []byte {
	if len(salt) == 0 {
		salt = make([]byte, sha256.Size)
	}
	prkMac := hmac.New(sha256.New, salt)
	prkMac.Write(secret)
	prk := prkMac.Sum(nil)

	out := make([]byte, 0, length)
	var prev []byte
	for counter := byte(1); len(out) < length; counter++ {
		mac := hmac.New(sha256.New, prk)
		mac.Write(prev)
		mac.Write(info)
		mac.Write([]byte{counter})
		prev = mac.Sum(nil)
		out = append(out, prev...)
	}
	return out[:length]
}

func newAEAD(suite byte, key []byte) (cipher.AEAD, error) {
	keyLen := 32
	if suite == CipherAES128GCM {
		keyLen = 16
	}
	if len(key) < keyLen {
		return nil, ErrInvalidPSK
	}
	block, err := aes.NewCipher(key[:keyLen])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func makeNonce(dirPrefix uint32, seq uint64) [AEADNonceSize]byte {
	var nonce [AEADNonceSize]byte
	binary.BigEndian.PutUint32(nonce[0:4], dirPrefix)
	binary.BigEndian.PutUint64(nonce[4:12], seq)
	return nonce
}

func randomByte(max int) byte {
	if max <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max)))
	if err != nil {
		return 16
	}
	return byte(n.Int64())
}

// ReplayCache prevents handshake replay attacks within a sliding time window.
type ReplayCache struct {
	mu          sync.Mutex
	entries     map[[ClientSaltSize]byte]time.Time
	ttl         time.Duration
	maxEntries  int
	lastCleanup time.Time
}

// NewReplayCache constructs a ReplayCache with the given retention window.
func NewReplayCache(ttl time.Duration) *ReplayCache {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &ReplayCache{
		entries:    make(map[[ClientSaltSize]byte]time.Time, 1024),
		ttl:        ttl,
		maxEntries: 65536,
	}
}

// Contains performs a read-only replay check without mutating state (safe before AEAD auth).
func (rc *ReplayCache) Contains(salt [ClientSaltSize]byte) bool {
	now := time.Now()
	rc.mu.Lock()
	defer rc.mu.Unlock()
	exp, ok := rc.entries[salt]
	return ok && now.Before(exp)
}

// CheckAndAdd atomically records an authenticated salt; returns false if already seen.
func (rc *ReplayCache) CheckAndAdd(salt [ClientSaltSize]byte) bool {
	now := time.Now()
	rc.mu.Lock()
	defer rc.mu.Unlock()

	if len(rc.entries) > 4096 && now.Sub(rc.lastCleanup) > 15*time.Second {
		rc.lastCleanup = now
		for k, exp := range rc.entries {
			if now.After(exp) {
				delete(rc.entries, k)
			}
		}
	}
	if exp, ok := rc.entries[salt]; ok && now.Before(exp) {
		return false
	}
	if len(rc.entries) >= rc.maxEntries {
		// Evict expired first; if still full, drop arbitrary entries to cap memory.
		for k, exp := range rc.entries {
			if now.After(exp) {
				delete(rc.entries, k)
			}
		}
		for k := range rc.entries {
			if len(rc.entries) < rc.maxEntries {
				break
			}
			delete(rc.entries, k)
		}
	}
	rc.entries[salt] = now.Add(rc.ttl)
	return true
}

// HandshakeMeta carries authenticated metadata extracted from a client handshake.
type HandshakeMeta struct {
	TargetPort  uint16
	CipherSuite byte
	ObfsPadding bool
	Compress    bool
	Mux         bool
	ClientTime  time.Time
}

// ClientHandshakeConfig controls how the client initiates an ATTP v1 session.
type ClientHandshakeConfig struct {
	PSK           []byte
	TargetPort    uint16
	CipherSuite   byte
	ObfsPadding   bool
	Compress      bool
	CompressLevel int
	Mux           bool
	Timeout       time.Duration
}

// ClientHandshake performs the ATTP v1 encrypted handshake and returns a TunnelConn.
func ClientHandshake(raw net.Conn, cfg ClientHandshakeConfig) (*TunnelConn, error) {
	if len(cfg.PSK) < 16 {
		return nil, ErrInvalidPSK
	}
	suite := cfg.CipherSuite
	if suite != CipherAES256GCM && suite != CipherAES128GCM {
		suite = CipherAES256GCM
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	_ = raw.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = raw.SetDeadline(time.Time{}) }()

	var clientSalt [ClientSaltSize]byte
	if _, err := io.ReadFull(rand.Reader, clientSalt[:]); err != nil {
		return nil, err
	}

	hsKey := hkdfSHA256(cfg.PSK, clientSalt[:], []byte("attp-v1-handshake"), 32)
	hsAEAD, err := newAEAD(CipherAES256GCM, hsKey)
	if err != nil {
		return nil, err
	}

	padLen := int(randomByte(96)) + 16
	payload := make([]byte, 1+1+1+2+8+1+padLen)
	payload[0] = ProtocolVersion
	payload[1] = suite
	var flags byte
	if cfg.ObfsPadding {
		flags |= FlagObfsPadding
	}
	if cfg.Compress {
		flags |= FlagCompress
	}
	if cfg.Mux {
		flags |= FlagMux
	}
	payload[2] = flags
	binary.BigEndian.PutUint16(payload[3:5], cfg.TargetPort)
	binary.BigEndian.PutUint64(payload[5:13], uint64(time.Now().Unix()))
	payload[13] = byte(padLen)
	if _, err := io.ReadFull(rand.Reader, payload[14:]); err != nil {
		return nil, err
	}

	var hdr [4]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(len(payload)))
	binary.BigEndian.PutUint16(hdr[2:4], 0)

	n0 := makeNonce(0x48534330, 0)
	n1 := makeNonce(0x48534330, 1)
	encHdr := hsAEAD.Seal(nil, n0[:], hdr[:], clientSalt[:])
	encBody := hsAEAD.Seal(nil, n1[:], payload, encHdr)

	out := make([]byte, 0, ClientSaltSize+len(encHdr)+len(encBody))
	out = append(out, clientSalt[:]...)
	out = append(out, encHdr...)
	out = append(out, encBody...)
	if _, err := raw.Write(out); err != nil {
		return nil, fmt.Errorf("%w: write failed: %v", ErrHandshakeFailed, err)
	}

	// Read server handshake acknowledgement: ServerSalt(16B) + EncRespHdr(20B) + EncRespBody
	var serverSalt [ServerSaltSize]byte
	if _, err := io.ReadFull(raw, serverSalt[:]); err != nil {
		return nil, fmt.Errorf("%w: read server salt: %v", ErrHandshakeFailed, err)
	}
	combinedSalt := append(append([]byte(nil), clientSalt[:]...), serverSalt[:]...)
	respKey := hkdfSHA256(cfg.PSK, combinedSalt, []byte("attp-v1-hs-resp"), 32)
	respAEAD, err := newAEAD(CipherAES256GCM, respKey)
	if err != nil {
		return nil, err
	}

	encRespHdr := make([]byte, 4+AEADTagSize)
	if _, err := io.ReadFull(raw, encRespHdr); err != nil {
		return nil, fmt.Errorf("%w: read resp header: %v", ErrHandshakeFailed, err)
	}
	rn0 := makeNonce(0x48535330, 0)
	respHdr, err := respAEAD.Open(nil, rn0[:], encRespHdr, combinedSalt)
	if err != nil {
		return nil, fmt.Errorf("%w: bad server ack header", ErrHandshakeFailed)
	}
	respLen := int(binary.BigEndian.Uint16(respHdr[0:2]))
	if respLen < 2 || respLen > 512 {
		return nil, fmt.Errorf("%w: invalid ack size", ErrHandshakeFailed)
	}
	encRespBody := make([]byte, respLen+AEADTagSize)
	if _, err := io.ReadFull(raw, encRespBody); err != nil {
		return nil, fmt.Errorf("%w: read resp body: %v", ErrHandshakeFailed, err)
	}
	rn1 := makeNonce(0x48535330, 1)
	respBody, err := respAEAD.Open(nil, rn1[:], encRespBody, encRespHdr)
	if err != nil || len(respBody) < 2 {
		return nil, fmt.Errorf("%w: bad server ack body", ErrHandshakeFailed)
	}
	if respBody[0] != 0x00 {
		return nil, fmt.Errorf("%w: server rejected target port (code=%d)", ErrHandshakeFailed, respBody[0])
	}

	return newTunnelConn(raw, cfg.PSK, combinedSalt, suite, cfg.ObfsPadding, cfg.Compress, cfg.CompressLevel, true)
}

// ServerHandshake authenticates an incoming client connection and returns a TunnelConn and metadata.
// On failure, callers may observe silent delay to deter active probing.
func ServerHandshake(raw net.Conn, psk []byte, replay *ReplayCache, allowPort func(uint16) bool, timeout time.Duration) (*TunnelConn, *HandshakeMeta, error) {
	if len(psk) < 16 {
		return nil, nil, ErrInvalidPSK
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	_ = raw.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = raw.SetDeadline(time.Time{}) }()

	silentFail := func(err error) (*TunnelConn, *HandshakeMeta, error) {
		// Random jittered delay (40-180ms) so active probes cannot fingerprint timing.
		jitter := time.Duration(40+int(randomByte(140))) * time.Millisecond
		time.Sleep(jitter)
		return nil, nil, err
	}

	var clientSalt [ClientSaltSize]byte
	if _, err := io.ReadFull(raw, clientSalt[:]); err != nil {
		return silentFail(fmt.Errorf("%w: read salt: %v", ErrHandshakeFailed, err))
	}
	// Read-only replay check before AEAD auth so unauthenticated probes cannot pollute memory.
	if replay != nil && replay.Contains(clientSalt) {
		return silentFail(ErrReplayDetected)
	}

	hsKey := hkdfSHA256(psk, clientSalt[:], []byte("attp-v1-handshake"), 32)
	hsAEAD, err := newAEAD(CipherAES256GCM, hsKey)
	if err != nil {
		return silentFail(err)
	}

	encHdr := make([]byte, 4+AEADTagSize)
	if _, err := io.ReadFull(raw, encHdr); err != nil {
		return silentFail(fmt.Errorf("%w: read hdr: %v", ErrHandshakeFailed, err))
	}
	n0 := makeNonce(0x48534330, 0)
	hdr, err := hsAEAD.Open(nil, n0[:], encHdr, clientSalt[:])
	if err != nil {
		return silentFail(fmt.Errorf("%w: auth failed", ErrHandshakeFailed))
	}
	payloadLen := int(binary.BigEndian.Uint16(hdr[0:2]))
	if payloadLen < 14 || payloadLen > 512 {
		return silentFail(fmt.Errorf("%w: invalid payload length", ErrHandshakeFailed))
	}

	encBody := make([]byte, payloadLen+AEADTagSize)
	if _, err := io.ReadFull(raw, encBody); err != nil {
		return silentFail(fmt.Errorf("%w: read body: %v", ErrHandshakeFailed, err))
	}
	n1 := makeNonce(0x48534330, 1)
	payload, err := hsAEAD.Open(nil, n1[:], encBody, encHdr)
	if err != nil || len(payload) < 14 {
		return silentFail(fmt.Errorf("%w: body decrypt failed", ErrHandshakeFailed))
	}

	if payload[0] != ProtocolVersion {
		return silentFail(fmt.Errorf("%w: bad version %d", ErrHandshakeFailed, payload[0]))
	}
	suite := payload[1]
	if suite != CipherAES256GCM && suite != CipherAES128GCM {
		return silentFail(ErrUnsupportedSuite)
	}
	obfs := (payload[2] & FlagObfsPadding) != 0
	compress := (payload[2] & FlagCompress) != 0
	isMux := (payload[2] & FlagMux) != 0
	targetPort := binary.BigEndian.Uint16(payload[3:5])
	ts := int64(binary.BigEndian.Uint64(payload[5:13]))
	clientTime := time.Unix(ts, 0)
	skew := time.Since(clientTime)
	if skew < 0 {
		skew = -skew
	}
	if skew > MaxHandshakeSkew {
		return silentFail(fmt.Errorf("%w: timestamp skew %v", ErrHandshakeFailed, skew))
	}
	// Record authenticated salt only after AEAD + timestamp verification succeeds.
	if replay != nil && !replay.CheckAndAdd(clientSalt) {
		return silentFail(ErrReplayDetected)
	}

	var serverSalt [ServerSaltSize]byte
	if _, err := io.ReadFull(rand.Reader, serverSalt[:]); err != nil {
		return nil, nil, err
	}
	combinedSalt := append(append([]byte(nil), clientSalt[:]...), serverSalt[:]...)
	respKey := hkdfSHA256(psk, combinedSalt, []byte("attp-v1-hs-resp"), 32)
	respAEAD, err := newAEAD(CipherAES256GCM, respKey)
	if err != nil {
		return nil, nil, err
	}

	status := byte(0x00)
	if !isMux && allowPort != nil && !allowPort(targetPort) {
		status = 0x01
	}
	padLen := int(randomByte(64)) + 8
	respBody := make([]byte, 2+padLen)
	respBody[0] = status
	respBody[1] = byte(padLen)
	_, _ = io.ReadFull(rand.Reader, respBody[2:])

	var respHdr [4]byte
	binary.BigEndian.PutUint16(respHdr[0:2], uint16(len(respBody)))
	rn0 := makeNonce(0x48535330, 0)
	rn1 := makeNonce(0x48535330, 1)
	encRespHdr := respAEAD.Seal(nil, rn0[:], respHdr[:], combinedSalt)
	encRespBody := respAEAD.Seal(nil, rn1[:], respBody, encRespHdr)

	out := make([]byte, 0, ServerSaltSize+len(encRespHdr)+len(encRespBody))
	out = append(out, serverSalt[:]...)
	out = append(out, encRespHdr...)
	out = append(out, encRespBody...)
	if _, err := raw.Write(out); err != nil {
		return nil, nil, err
	}
	if status != 0x00 {
		return nil, nil, fmt.Errorf("%w: port %d not allowed", ErrHandshakeFailed, targetPort)
	}

	tc, err := newTunnelConn(raw, psk, combinedSalt, suite, obfs, compress, flate.DefaultCompression, false)
	if err != nil {
		return nil, nil, err
	}
	meta := &HandshakeMeta{
		TargetPort:  targetPort,
		CipherSuite: suite,
		ObfsPadding: obfs,
		Compress:    compress,
		Mux:         isMux,
		ClientTime:  clientTime,
	}
	return tc, meta, nil
}

// TunnelConn wraps a net.Conn with dual-stage AEAD encrypted framing and optional compression.
type TunnelConn struct {
	raw           net.Conn
	sendAEAD      cipher.AEAD
	recvAEAD      cipher.AEAD
	sendDir       uint32
	recvDir       uint32
	obfsPadding   bool
	compress      bool
	compressLevel int

	writeMu sync.Mutex
	sendSeq uint64

	readMu  sync.Mutex
	recvSeq uint64
	readBuf []byte

	lastRTTMs atomic.Int64
	pongSeq   atomic.Uint64 // incremented for every PONG received; lets callers wait for a fresh reply
	closed    atomic.Bool
}

func newTunnelConn(raw net.Conn, psk, combinedSalt []byte, suite byte, obfs, compress bool, compressLevel int, isClient bool) (*TunnelConn, error) {
	c2sKey := hkdfSHA256(psk, combinedSalt, []byte("attp-v1-c2s"), 32)
	s2cKey := hkdfSHA256(psk, combinedSalt, []byte("attp-v1-s2c"), 32)

	c2sAEAD, err := newAEAD(suite, c2sKey)
	if err != nil {
		return nil, err
	}
	s2cAEAD, err := newAEAD(suite, s2cKey)
	if err != nil {
		return nil, err
	}

	if compressLevel < flate.BestSpeed || compressLevel > flate.BestCompression {
		compressLevel = flate.DefaultCompression
	}
	tc := &TunnelConn{
		raw:           raw,
		obfsPadding:   obfs,
		compress:      compress,
		compressLevel: compressLevel,
	}
	tc.lastRTTMs.Store(-1)
	if isClient {
		tc.sendAEAD = c2sAEAD
		tc.recvAEAD = s2cAEAD
		tc.sendDir = 0x43325331 // "C2S1"
		tc.recvDir = 0x53324331 // "S2C1"
	} else {
		tc.sendAEAD = s2cAEAD
		tc.recvAEAD = c2sAEAD
		tc.sendDir = 0x53324331
		tc.recvDir = 0x43325331
	}
	return tc, nil
}

// LastRTTMs returns the last measured RTT in milliseconds (0 if none yet).
func (c *TunnelConn) LastRTTMs() int64 {
	return c.lastRTTMs.Load()
}

// PongSeq returns how many PONG frames have been received on this connection.
// Callers record it before sending a PING and wait for the counter to grow,
// which proves a *fresh* reply instead of a stale cached RTT.
func (c *TunnelConn) PongSeq() uint64 {
	return c.pongSeq.Load()
}

// SendPing transmits an encrypted heartbeat frame with the current monotonic timestamp.
func (c *TunnelConn) SendPing() error {
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(time.Now().UnixNano()))
	return c.writeFrame(FramePing, ts[:])
}

func (c *TunnelConn) writeFrame(frameType byte, payload []byte) error {
	if c.closed.Load() {
		return ErrConnClosed
	}
	if len(payload) > MaxPayloadSize {
		return ErrFrameTooLarge
	}

	// Opportunistic flate compression for DATA and MUX_DATA frames when compression is negotiated.
	if c.compress && (frameType == FrameData || frameType == FrameMuxData) && len(payload) >= 48 {
		var cb bytes.Buffer
		if fw, err := flate.NewWriter(&cb, c.compressLevel); err == nil {
			_, werr := fw.Write(payload)
			cerr := fw.Close()
			if werr == nil && cerr == nil && cb.Len() > 0 && cb.Len() < len(payload) {
				payload = cb.Bytes()
				if frameType == FrameData {
					frameType = FrameDataCompressed
				} else {
					// Mark high bit (0x80) on FrameMuxData when body is flate-compressed
					frameType = FrameMuxData | 0x80
				}
			}
		}
	}

	padLen := 0
	if c.obfsPadding && (frameType == FrameData || frameType == FrameDataCompressed || frameType == FrameMuxData || frameType == (FrameMuxData|0x80)) && len(payload) < 512 {
		// Randomize small packet sizes (e.g. Stratum submits) to flatten traffic length distribution.
		padLen = int(randomByte(64)) + 8
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	var hdr [4]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(len(payload)))
	hdr[2] = byte(padLen)
	hdr[3] = frameType

	hdrNonce := makeNonce(c.sendDir, c.sendSeq)
	c.sendSeq++
	bodyNonce := makeNonce(c.sendDir, c.sendSeq)
	c.sendSeq++

	plainBody := make([]byte, len(payload)+padLen)
	copy(plainBody, payload)
	if padLen > 0 {
		_, _ = io.ReadFull(rand.Reader, plainBody[len(payload):])
	}

	encHdr := c.sendAEAD.Seal(nil, hdrNonce[:], hdr[:], nil)
	encBody := c.sendAEAD.Seal(nil, bodyNonce[:], plainBody, encHdr)

	wire := make([]byte, len(encHdr)+len(encBody))
	copy(wire, encHdr)
	copy(wire[len(encHdr):], encBody)

	_, err := c.raw.Write(wire)
	return err
}

// Write encrypts and sends p in framed chunks.
func (c *TunnelConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for total < len(p) {
		end := total + MaxPayloadSize
		if end > len(p) {
			end = len(p)
		}
		if err := c.writeFrame(FrameData, p[total:end]); err != nil {
			return total, err
		}
		total = end
	}
	return total, nil
}

// Read decrypts incoming DATA frames while transparently responding to PING/PONG control frames.
func (c *TunnelConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if len(c.readBuf) > 0 {
		n := copy(p, c.readBuf)
		c.readBuf = c.readBuf[n:]
		return n, nil
	}

	for {
		var encHdr [4 + AEADTagSize]byte
		if _, err := io.ReadFull(c.raw, encHdr[:]); err != nil {
			return 0, err
		}
		hdrNonce := makeNonce(c.recvDir, c.recvSeq)
		c.recvSeq++
		bodyNonce := makeNonce(c.recvDir, c.recvSeq)
		c.recvSeq++

		hdr, err := c.recvAEAD.Open(nil, hdrNonce[:], encHdr[:], nil)
		if err != nil {
			return 0, fmt.Errorf("tunnel decrypt header failed: %w", err)
		}

		payloadLen := int(binary.BigEndian.Uint16(hdr[0:2]))
		padLen := int(hdr[2])
		frameType := hdr[3]
		if payloadLen > MaxPayloadSize {
			return 0, ErrFrameTooLarge
		}

		encBody := make([]byte, payloadLen+padLen+AEADTagSize)
		if _, err := io.ReadFull(c.raw, encBody); err != nil {
			return 0, err
		}
		plainBody, err := c.recvAEAD.Open(nil, bodyNonce[:], encBody, encHdr[:])
		if err != nil {
			return 0, fmt.Errorf("tunnel decrypt body failed: %w", err)
		}
		payload := plainBody[:payloadLen]

		switch frameType {
		case FrameData, FrameDataCompressed:
			if payloadLen == 0 {
				continue
			}
			if frameType == FrameDataCompressed {
				fr := flate.NewReader(bytes.NewReader(payload))
				dec, derr := io.ReadAll(io.LimitReader(fr, MaxPayloadSize+1))
				cerr := fr.Close()
				if derr != nil || cerr != nil {
					return 0, fmt.Errorf("tunnel decompress frame failed: %w", derr)
				}
				if len(dec) > MaxPayloadSize {
					return 0, ErrFrameTooLarge
				}
				payload = dec
				if len(payload) == 0 {
					continue
				}
			}
			n := copy(p, payload)
			if n < len(payload) {
				c.readBuf = append(c.readBuf[:0], payload[n:]...)
			}
			return n, nil
		case FramePing:
			if len(payload) == 8 {
				// Reply asynchronously so Read() never holds readMu while blocking on writeMu/socket write.
				pingCopy := append([]byte(nil), payload...)
				go func() {
					_ = c.writeFrame(FramePong, pingCopy)
				}()
			}
		case FramePong:
			if len(payload) == 8 {
				sentNs := int64(binary.BigEndian.Uint64(payload))
				rtt := time.Since(time.Unix(0, sentNs)).Milliseconds()
				if rtt < 1 {
					rtt = 1
				}
				c.pongSeq.Add(1)
				if rtt < 60000 {
					c.lastRTTMs.Store(rtt)
				}
			}
		case FrameClose:
			return 0, io.EOF
		default:
			return 0, fmt.Errorf("unknown tunnel frame type: %d", frameType)
		}
	}
}

func (c *TunnelConn) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	return c.raw.Close()
}

func (c *TunnelConn) LocalAddr() net.Addr                { return c.raw.LocalAddr() }
func (c *TunnelConn) RemoteAddr() net.Addr               { return c.raw.RemoteAddr() }
func (c *TunnelConn) SetDeadline(t time.Time) error      { return c.raw.SetDeadline(t) }
func (c *TunnelConn) SetReadDeadline(t time.Time) error  { return c.raw.SetReadDeadline(t) }
func (c *TunnelConn) SetWriteDeadline(t time.Time) error { return c.raw.SetWriteDeadline(t) }
