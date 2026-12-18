package client

import (
	"compress/flate"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"aerotunnel/internal/proxy"
	atcrypto "aerotunnel/internal/crypto"
)

// newMuxPair performs a real ATTP mux handshake over net.Pipe and returns the
// client-side MuxSession.
func newMuxPair(t *testing.T) (*atcrypto.MuxSession, func()) {
	t.Helper()
	psk := atcrypto.DecodePSK(atcrypto.GeneratePSK())
	replay := atcrypto.NewReplayCache(time.Minute)

	cRaw, sRaw := net.Pipe()
	done := make(chan *atcrypto.MuxSession, 1)
	errCh := make(chan error, 1)
	go func() {
		sc, _, err := atcrypto.ServerHandshake(sRaw, psk, replay, func(uint16) bool { return true }, 5*time.Second)
		if err != nil {
			errCh <- err
			return
		}
		done <- atcrypto.NewMuxSession(sc, false, nil)
		errCh <- nil
	}()

	cc, err := atcrypto.ClientHandshake(cRaw, atcrypto.ClientHandshakeConfig{
		PSK:           psk,
		TargetPort:    0,
		CipherSuite:   atcrypto.CipherAES256GCM,
		ObfsPadding:   true,
		Compress:      true,
		CompressLevel: flate.DefaultCompression,
		Mux:           true,
		Timeout:       5 * time.Second,
	})
	if err != nil {
		t.Fatalf("client handshake failed: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("server handshake failed: %v", err)
	}
	server := <-done
	client := atcrypto.NewMuxSession(cc, true, nil)

	cleanup := func() {
		_ = client.Close()
		_ = server.Close()
		_ = cRaw.Close()
		_ = sRaw.Close()
	}
	return client, cleanup
}

// probeMuxPool must verify the live physical connection in place (PING/PONG over
// the existing socket) and keep it.
func TestProbeMuxPoolKeepsHealthySession(t *testing.T) {
	client, cleanup := newMuxPair(t)
	defer cleanup()

	e := &Engine{logger: proxy.NewLogBuffer(50)}
	e.muxSessions = []*atcrypto.MuxSession{client}
	fails := map[*atcrypto.MuxSession]int{}

	rtt, alive, checked := e.probeMuxPool(3*time.Second, fails)
	if checked != 1 || alive != 1 {
		t.Fatalf("checked=%d alive=%d, want 1/1", checked, alive)
	}
	if rtt <= 0 {
		t.Fatalf("rtt = %d, want > 0", rtt)
	}
	if client.IsClosed() {
		t.Fatal("healthy session must not be closed")
	}
	if fails[client] != 0 {
		t.Fatalf("fail count = %d, want 0", fails[client])
	}
}

// newRelayedMuxPair builds a handshaked mux session through a TCP relay that can
// be frozen, simulating a half-open link (socket not closed, no data flows).
func newRelayedMuxPair(t *testing.T) (client *atcrypto.MuxSession, freeze func(), cleanup func()) {
	t.Helper()
	psk := atcrypto.DecodePSK(atcrypto.GeneratePSK())
	replay := atcrypto.NewReplayCache(time.Minute)

	serverLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("server listen: %v", err)
	}
	serverDone := make(chan error, 1)
	srvCh := make(chan *atcrypto.MuxSession, 1)
	go func() {
		raw, err := serverLn.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		sc, _, err := atcrypto.ServerHandshake(raw, psk, replay, func(uint16) bool { return true }, 5*time.Second)
		if err != nil {
			serverDone <- err
			return
		}
		srvCh <- atcrypto.NewMuxSession(sc, false, nil)
		serverDone <- nil
	}()

	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("relay listen: %v", err)
	}
	var paused atomic.Bool
	var upstream, downstream net.Conn
	relayReady := make(chan error, 1)
	go func() {
		upstream, err = relayLn.Accept()
		if err != nil {
			relayReady <- err
			return
		}
		downstream, err = net.Dial("tcp", serverLn.Addr().String())
		if err != nil {
			relayReady <- err
			return
		}
		copyLoop := func(dst, src net.Conn) {
			buf := make([]byte, 32*1024)
			for {
				n, rerr := src.Read(buf)
				if n > 0 && !paused.Load() {
					if _, werr := dst.Write(buf[:n]); werr != nil {
						return
					}
				}
				if rerr != nil {
					return
				}
			}
		}
		go copyLoop(downstream, upstream)
		go copyLoop(upstream, downstream)
		relayReady <- nil
	}()

	cRaw, err := net.Dial("tcp", relayLn.Addr().String())
	if err != nil {
		t.Fatalf("client dial relay: %v", err)
	}
	cc, err := atcrypto.ClientHandshake(cRaw, atcrypto.ClientHandshakeConfig{
		PSK:           psk,
		TargetPort:    0,
		CipherSuite:   atcrypto.CipherAES256GCM,
		ObfsPadding:   true,
		Compress:      true,
		CompressLevel: flate.DefaultCompression,
		Mux:           true,
		Timeout:       5 * time.Second,
	})
	if err != nil {
		t.Fatalf("client handshake failed: %v", err)
	}
	if err := <-relayReady; err != nil {
		t.Fatalf("relay: %v", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("server handshake failed: %v", err)
	}
	server := <-srvCh
	client = atcrypto.NewMuxSession(cc, true, nil)

	freeze = func() { paused.Store(true) }
	cleanup = func() {
		_ = client.Close()
		_ = server.Close()
		_ = cRaw.Close()
		_ = serverLn.Close()
		_ = relayLn.Close()
		if upstream != nil {
			_ = upstream.Close()
		}
		if downstream != nil {
			_ = downstream.Close()
		}
	}
	return client, freeze, cleanup
}

// A half-open physical connection accepts writes but never answers. The probe
// must time out, count the miss, and only close THAT connection after two
// consecutive misses — never the whole pool.
func TestProbeMuxPoolReapsHalfOpenSessionIndividually(t *testing.T) {
	good, cleanupGood := newMuxPair(t)
	defer cleanupGood()
	dead, freeze, cleanupDead := newRelayedMuxPair(t)
	defer cleanupDead()

	freeze()

	e := &Engine{logger: proxy.NewLogBuffer(50)}
	e.muxSessions = []*atcrypto.MuxSession{good, dead}
	fails := map[*atcrypto.MuxSession]int{}

	// Round 1: half-open session misses once but is tolerated, healthy one answers.
	if _, alive, checked := e.probeMuxPool(400*time.Millisecond, fails); alive != 1 || checked != 2 {
		t.Fatalf("round1 alive=%d checked=%d, want 1/2", alive, checked)
	}
	if dead.IsClosed() {
		t.Fatal("first miss must not close the session")
	}
	if good.IsClosed() {
		t.Fatal("healthy session must survive a stalled sibling")
	}

	// Round 2: two consecutive misses -> only the dead session is closed.
	if _, alive, _ := e.probeMuxPool(400*time.Millisecond, fails); alive != 1 {
		t.Fatalf("round2 alive=%d, want 1", alive)
	}
	if !dead.IsClosed() {
		t.Fatal("half-open session should be closed after two misses")
	}
	if good.IsClosed() {
		t.Fatal("healthy session must survive reconciliation")
	}
}
