package crypto

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	muxInitWindow   = 256 * 1024 // 256 KB per logical stream
	muxMaxDataChunk = 12 * 1024  // 12 KB per mux data frame (leaves room for 4B streamID + compression)
	muxMaxIdleBuf   = 64 * 1024  // shrink idle per-stream readBuf if backing cap exceeds 64 KB

	// Clients send a PING every 25s. A healthy idle Mux connection therefore
	// always has inbound frame activity; silence for this long means the TCP
	// path is half-open and the old streams must be released.
	muxServerIdleTimeout = 90 * time.Second
)

var muxWriteBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 4+muxMaxDataChunk)
		return &b
	},
}

// readRawFrame reads and decrypts a single ATTP frame (used exclusively by MuxSession.recvLoop).
// onFrame, when non-nil, runs after every successfully decrypted frame, including PING/PONG.
// Returned payload may alias scratch or decBuf and is only valid until the next call in recvLoop.
func (c *TunnelConn) readRawFrame(scratch *[]byte, decBuf *bytes.Buffer, onFrame func()) (byte, []byte, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	var hdrBuf [4]byte
	for {
		var encHdr [4 + AEADTagSize]byte
		if _, err := io.ReadFull(c.raw, encHdr[:]); err != nil {
			return 0, nil, err
		}
		hdrNonce := makeNonce(c.recvDir, c.recvSeq)
		c.recvSeq++
		bodyNonce := makeNonce(c.recvDir, c.recvSeq)
		c.recvSeq++

		hdr, err := c.recvAEAD.Open(hdrBuf[:0], hdrNonce[:], encHdr[:], nil)
		if err != nil {
			return 0, nil, fmt.Errorf("mux decrypt header failed: %w", err)
		}
		payloadLen := int(binary.BigEndian.Uint16(hdr[0:2]))
		padLen := int(hdr[2])
		frameType := hdr[3]
		if payloadLen > MaxPayloadSize {
			return 0, nil, ErrFrameTooLarge
		}

		need := payloadLen + padLen + AEADTagSize
		if cap(*scratch) < need {
			*scratch = make([]byte, need)
		}
		encBody := (*scratch)[:need]
		if _, err := io.ReadFull(c.raw, encBody); err != nil {
			return 0, nil, err
		}
		plainBody, err := c.recvAEAD.Open(encBody[:0], bodyNonce[:], encBody, encHdr[:])
		if err != nil {
			return 0, nil, fmt.Errorf("mux decrypt body failed: %w", err)
		}
		payload := plainBody[:payloadLen]
		if onFrame != nil {
			onFrame()
		}

		switch frameType {
		case FramePing:
			if len(payload) == 8 {
				pingCopy := append([]byte(nil), payload...)
				go func() { _ = c.writeFrame(FramePong, pingCopy) }()
			}
			continue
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
			continue
		case FrameMuxData | 0x80:
			fr := flate.NewReader(bytes.NewReader(payload))
			decBuf.Reset()
			_, derr := io.Copy(decBuf, io.LimitReader(fr, MaxPayloadSize+1))
			cerr := fr.Close()
			if derr != nil || cerr != nil {
				return 0, nil, fmt.Errorf("mux decompress failed: %w", derr)
			}
			if decBuf.Len() > MaxPayloadSize {
				return 0, nil, ErrFrameTooLarge
			}
			return FrameMuxData, decBuf.Bytes(), nil
		default:
			return frameType, payload, nil
		}
	}
}

// MuxSession multiplexes many independent logical streams over a single encrypted TunnelConn.
type MuxSession struct {
	tc        *TunnelConn
	isClient  bool
	onStream  func(stream *MuxStream, targetPort uint16)
	startedAt time.Time

	mu           sync.RWMutex
	streams      map[uint32]*MuxStream
	nextID       atomic.Uint32
	closed       atomic.Bool
	closedCh     chan struct{}
	closeOnce    sync.Once
	lastRecvNano atomic.Int64
}

// NewMuxSession wraps an already-handshaked TunnelConn into a multiplexed session.
func NewMuxSession(tc *TunnelConn, isClient bool, onStream func(stream *MuxStream, targetPort uint16)) *MuxSession {
	return newMuxSession(tc, isClient, onStream, muxServerIdleTimeout)
}

func newMuxSession(tc *TunnelConn, isClient bool, onStream func(stream *MuxStream, targetPort uint16), serverIdleTimeout time.Duration) *MuxSession {
	ms := &MuxSession{
		tc:        tc,
		isClient:  isClient,
		onStream:  onStream,
		startedAt: time.Now(),
		streams:   make(map[uint32]*MuxStream, 64),
		closedCh:  make(chan struct{}),
	}
	if isClient {
		ms.nextID.Store(1)
	} else {
		ms.nextID.Store(2)
	}
	go ms.recvLoop()
	if isClient {
		go ms.keepaliveLoop()
	} else if serverIdleTimeout > 0 {
		go ms.serverIdleLoop(serverIdleTimeout)
	}
	return ms
}

func (m *MuxSession) markActivity() {
	m.lastRecvNano.Store(time.Since(m.startedAt).Nanoseconds())
}

// serverIdleLoop closes only this physical Mux connection when the peer stops
// sending every kind of inbound frame for the whole idle timeout. Existing
// Close semantics then wake every stream so manager sessions are removed.
func (m *MuxSession) serverIdleLoop(timeout time.Duration) {
	check := timeout / 6
	if check < 10*time.Millisecond {
		check = 10 * time.Millisecond
	}
	if check > 5*time.Second {
		check = 5 * time.Second
	}
	ticker := time.NewTicker(check)
	defer ticker.Stop()
	for {
		select {
		case <-m.closedCh:
			return
		case <-ticker.C:
			idle := time.Since(m.startedAt) - time.Duration(m.lastRecvNano.Load())
			if idle >= timeout {
				_ = m.Close()
				return
			}
		}
	}
}

func (m *MuxSession) IsClosed() bool {
	return m.closed.Load()
}

// Closed returns a channel that is closed when the physical mux session ends.
func (m *MuxSession) Closed() <-chan struct{} {
	return m.closedCh
}

func (m *MuxSession) ActiveStreams() int {
	m.mu.RLock()
	n := len(m.streams)
	m.mu.RUnlock()
	return n
}

func (m *MuxSession) LastRTTMs() int64 {
	return m.tc.LastRTTMs()
}

// RemoteAddr returns the peer address of the underlying physical connection.
func (m *MuxSession) RemoteAddr() string {
	if m.tc == nil {
		return ""
	}
	if a := m.tc.RemoteAddr(); a != nil {
		return a.String()
	}
	return ""
}

// Ping sends an ATTP PING over the existing physical connection and waits for a
// fresh PONG. Unlike a brand-new probe dial, this proves that the very link
// carrying miner traffic is still alive, so a transient failure to open a new
// TCP connection can no longer be mistaken for a dead tunnel.
func (m *MuxSession) Ping(timeout time.Duration) (int64, error) {
	if m.IsClosed() {
		return 0, ErrConnClosed
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	before := m.tc.PongSeq()

	type result struct {
		rtt int64
		err error
	}
	ch := make(chan result, 1)
	go func() {
		// A half-open socket can block a write once the kernel send buffer is
		// full, so the wait below is bounded by the caller's timeout as well.
		if err := m.tc.SendPing(); err != nil {
			ch <- result{err: err}
			return
		}
		deadline := time.Now().Add(timeout)
		for {
			if m.IsClosed() {
				ch <- result{err: ErrConnClosed}
				return
			}
			if m.tc.PongSeq() > before {
				rtt := m.tc.LastRTTMs()
				if rtt <= 0 {
					rtt = 1
				}
				ch <- result{rtt: rtt}
				return
			}
			if time.Now().After(deadline) {
				ch <- result{err: fmt.Errorf("mux PING 超时（%s 内未收到 PONG）", timeout)}
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.rtt, res.err
	case <-timer.C:
		return 0, fmt.Errorf("mux PING 超时（%s 内未收到 PONG）", timeout)
	}
}

func (m *MuxSession) keepaliveLoop() {
	const interval = 25 * time.Second
	// A half-open TCP connection (NAT/PPPoE flap) accepts writes for a while, so a
	// successful SendPing is no proof of liveness. Require a PONG at least every
	// maxMissed ticks and close ONLY this physical connection when it is stale.
	const maxMissed = 3
	tk := time.NewTicker(interval)
	defer tk.Stop()
	lastPong := m.tc.PongSeq()
	missed := 0
	for {
		select {
		case <-m.closedCh:
			return
		case <-tk.C:
			if cur := m.tc.PongSeq(); cur > lastPong {
				lastPong = cur
				missed = 0
			} else {
				missed++
			}
			if missed >= maxMissed {
				_ = m.Close()
				return
			}
			if err := m.tc.SendPing(); err != nil {
				_ = m.Close()
				return
			}
		}
	}
}

// OpenStream opens a new logical stream routed to targetPort on the remote tunnel server.
func (m *MuxSession) OpenStream(targetPort uint16) (*MuxStream, error) {
	if m.closed.Load() {
		return nil, ErrConnClosed
	}
	id := m.nextID.Add(2)
	st := newMuxStream(m, id)

	m.mu.Lock()
	if m.closed.Load() {
		m.mu.Unlock()
		return nil, ErrConnClosed
	}
	m.streams[id] = st
	m.mu.Unlock()

	var payload [6]byte
	binary.BigEndian.PutUint32(payload[0:4], id)
	binary.BigEndian.PutUint16(payload[4:6], targetPort)
	if err := m.tc.writeFrame(FrameMuxOpen, payload[:]); err != nil {
		m.removeStream(id)
		return nil, err
	}
	return st, nil
}

func (m *MuxSession) recvLoop() {
	defer m.Close()
	scratch := make([]byte, 0, 16*1024)
	var decBuf bytes.Buffer
	for {
		ftype, payload, err := m.tc.readRawFrame(&scratch, &decBuf, m.markActivity)
		if err != nil {
			return
		}
		switch ftype {
		case FrameClose:
			return
		case FrameMuxOpen:
			if len(payload) < 6 {
				continue
			}
			id := binary.BigEndian.Uint32(payload[0:4])
			targetPort := binary.BigEndian.Uint16(payload[4:6])
			st := newMuxStream(m, id)
			m.mu.Lock()
			if m.closed.Load() {
				m.mu.Unlock()
				return
			}
			m.streams[id] = st
			m.mu.Unlock()
			if m.onStream != nil {
				go m.onStream(st, targetPort)
			} else {
				_ = st.Close()
			}
		case FrameMuxData:
			if len(payload) < 4 {
				continue
			}
			id := binary.BigEndian.Uint32(payload[0:4])
			data := payload[4:]
			m.mu.RLock()
			st := m.streams[id]
			m.mu.RUnlock()
			if st != nil && len(data) > 0 {
				st.deliverData(data)
			}
		case FrameMuxClose:
			if len(payload) < 4 {
				continue
			}
			id := binary.BigEndian.Uint32(payload[0:4])
			if st := m.removeStream(id); st != nil {
				st.markRemoteClosed()
			}
		case FrameMuxWindow:
			if len(payload) < 8 {
				continue
			}
			id := binary.BigEndian.Uint32(payload[0:4])
			delta := int64(binary.BigEndian.Uint32(payload[4:8]))
			m.mu.RLock()
			st := m.streams[id]
			m.mu.RUnlock()
			if st != nil && delta > 0 {
				st.addSendWindow(delta)
			}
		}
	}
}

func (m *MuxSession) removeStream(id uint32) *MuxStream {
	m.mu.Lock()
	st := m.streams[id]
	delete(m.streams, id)
	m.mu.Unlock()
	return st
}

func (m *MuxSession) Close() error {
	m.closeOnce.Do(func() {
		m.closed.Store(true)
		close(m.closedCh)
		m.mu.Lock()
		all := make([]*MuxStream, 0, len(m.streams))
		for id, st := range m.streams {
			all = append(all, st)
			delete(m.streams, id)
		}
		m.mu.Unlock()
		for _, st := range all {
			st.markRemoteClosed()
		}
		_ = m.tc.Close()
	})
	return nil
}

// MuxStream is a full-duplex logical stream implementing net.Conn over a MuxSession.
type MuxStream struct {
	sess *MuxSession
	id   uint32

	readMu     sync.Mutex
	readBuf    []byte
	readNotify chan struct{}
	consumed   int

	sendWinMu     sync.Mutex
	sendWin       int64
	sendWinNotify chan struct{}

	readDeadline  atomic.Int64 // UnixNano, 0 = none
	writeDeadline atomic.Int64 // UnixNano, 0 = none

	remoteClosed atomic.Bool
	localClosed  atomic.Bool
	closeOnce    sync.Once
}

func newMuxStream(sess *MuxSession, id uint32) *MuxStream {
	return &MuxStream{
		sess:          sess,
		id:            id,
		readNotify:    make(chan struct{}, 1),
		sendWin:       muxInitWindow,
		sendWinNotify: make(chan struct{}, 1),
	}
}

func (s *MuxStream) deliverData(p []byte) {
	s.readMu.Lock()
	if s.localClosed.Load() {
		s.readMu.Unlock()
		return
	}
	s.readBuf = append(s.readBuf, p...)
	s.readMu.Unlock()
	select {
	case s.readNotify <- struct{}{}:
	default:
	}
}

func (s *MuxStream) markRemoteClosed() {
	s.remoteClosed.Store(true)
	select {
	case s.readNotify <- struct{}{}:
	default:
	}
	select {
	case s.sendWinNotify <- struct{}{}:
	default:
	}
}

func (s *MuxStream) addSendWindow(delta int64) {
	s.sendWinMu.Lock()
	s.sendWin += delta
	s.sendWinMu.Unlock()
	select {
	case s.sendWinNotify <- struct{}{}:
	default:
	}
}

func (s *MuxStream) sendWindowUpdate(delta uint32) {
	var payload [8]byte
	binary.BigEndian.PutUint32(payload[0:4], s.id)
	binary.BigEndian.PutUint32(payload[4:8], delta)
	_ = s.sess.tc.writeFrame(FrameMuxWindow, payload[:])
}

func (s *MuxStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.readMu.Lock()
		if len(s.readBuf) > 0 {
			n := copy(p, s.readBuf)
			s.readBuf = s.readBuf[n:]
			if len(s.readBuf) == 0 {
				if cap(s.readBuf) > muxMaxIdleBuf {
					s.readBuf = nil
				} else {
					s.readBuf = s.readBuf[:0]
				}
			}
			s.consumed += n
			var toAck uint32
			if s.consumed >= muxInitWindow/2 {
				toAck = uint32(s.consumed)
				s.consumed = 0
			}
			s.readMu.Unlock()
			if toAck > 0 && !s.localClosed.Load() && !s.remoteClosed.Load() {
				go s.sendWindowUpdate(toAck)
			}
			return n, nil
		}
		s.readMu.Unlock()

		if s.localClosed.Load() {
			return 0, net.ErrClosed
		}
		if s.remoteClosed.Load() || s.sess.IsClosed() {
			return 0, io.EOF
		}

		var timerCh <-chan time.Time
		var tm *time.Timer
		if dl := s.readDeadline.Load(); dl > 0 {
			rem := time.Until(time.Unix(0, dl))
			if rem <= 0 {
				return 0, errTimeout{}
			}
			tm = time.NewTimer(rem)
			timerCh = tm.C
		}

		select {
		case <-s.readNotify:
			if tm != nil {
				tm.Stop()
			}
		case <-s.sess.closedCh:
			if tm != nil {
				tm.Stop()
			}
			return 0, io.EOF
		case <-timerCh:
			return 0, errTimeout{}
		}
	}
}

func (s *MuxStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for written < len(p) {
		if s.localClosed.Load() || s.remoteClosed.Load() || s.sess.IsClosed() {
			return written, ErrConnClosed
		}
		// Wait for send window credit
		for {
			s.sendWinMu.Lock()
			avail := s.sendWin
			if avail > 0 {
				chunk := len(p) - written
				if chunk > muxMaxDataChunk {
					chunk = muxMaxDataChunk
				}
				if int64(chunk) > avail {
					chunk = int(avail)
				}
				s.sendWin -= int64(chunk)
				s.sendWinMu.Unlock()

				bp := muxWriteBufPool.Get().(*[]byte)
				frame := (*bp)[:4+chunk]
				binary.BigEndian.PutUint32(frame[0:4], s.id)
				copy(frame[4:], p[written:written+chunk])
				err := s.sess.tc.writeFrame(FrameMuxData, frame)
				muxWriteBufPool.Put(bp)
				if err != nil {
					return written, err
				}
				written += chunk
				break
			}
			s.sendWinMu.Unlock()

			if s.localClosed.Load() || s.remoteClosed.Load() || s.sess.IsClosed() {
				return written, ErrConnClosed
			}
			var timerCh <-chan time.Time
			var tm *time.Timer
			if dl := s.writeDeadline.Load(); dl > 0 {
				rem := time.Until(time.Unix(0, dl))
				if rem <= 0 {
					return written, errTimeout{}
				}
				tm = time.NewTimer(rem)
				timerCh = tm.C
			}
			select {
			case <-s.sendWinNotify:
				if tm != nil {
					tm.Stop()
				}
			case <-s.sess.closedCh:
				if tm != nil {
					tm.Stop()
				}
				return written, ErrConnClosed
			case <-timerCh:
				return written, errTimeout{}
			}
		}
	}
	return written, nil
}

func (s *MuxStream) Close() error {
	s.closeOnce.Do(func() {
		s.localClosed.Store(true)
		s.sess.removeStream(s.id)
		if !s.sess.IsClosed() {
			var payload [4]byte
			binary.BigEndian.PutUint32(payload[0:4], s.id)
			_ = s.sess.tc.writeFrame(FrameMuxClose, payload[:])
		}
		select {
		case s.readNotify <- struct{}{}:
		default:
		}
		select {
		case s.sendWinNotify <- struct{}{}:
		default:
		}
	})
	return nil
}

func (s *MuxStream) LocalAddr() net.Addr  { return s.sess.tc.LocalAddr() }
func (s *MuxStream) RemoteAddr() net.Addr { return s.sess.tc.RemoteAddr() }
func (s *MuxStream) SetDeadline(t time.Time) error {
	_ = s.SetReadDeadline(t)
	return s.SetWriteDeadline(t)
}
func (s *MuxStream) SetReadDeadline(t time.Time) error {
	if t.IsZero() {
		s.readDeadline.Store(0)
	} else {
		s.readDeadline.Store(t.UnixNano())
	}
	return nil
}
func (s *MuxStream) SetWriteDeadline(t time.Time) error {
	if t.IsZero() {
		s.writeDeadline.Store(0)
	} else {
		s.writeDeadline.Store(t.UnixNano())
	}
	return nil
}

type errTimeout struct{}

func (errTimeout) Error() string   { return "i/o timeout" }
func (errTimeout) Timeout() bool   { return true }
func (errTimeout) Temporary() bool { return true }

var _ net.Error = errTimeout{}
var _ net.Conn = (*MuxStream)(nil)
var _ = errors.New
