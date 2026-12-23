package crypto

import (
	"compress/flate"
	"net"
	"testing"
	"time"
)

func newMuxIdleTestPair(t *testing.T, serverIdle time.Duration, onStream func(*MuxStream, uint16)) (*MuxSession, *MuxSession) {
	t.Helper()
	psk := DecodePSK(GeneratePSK())
	replay := NewReplayCache(time.Minute)

	cRaw, sRaw := net.Pipe()
	t.Cleanup(func() {
		_ = cRaw.Close()
		_ = sRaw.Close()
	})

	serverErr := make(chan error, 1)
	serverMuxCh := make(chan *MuxSession, 1)
	go func() {
		sc, _, err := ServerHandshake(sRaw, psk, replay, func(uint16) bool { return true }, 5*time.Second)
		if err != nil {
			serverErr <- err
			return
		}
		serverMuxCh <- newMuxSession(sc, false, onStream, serverIdle)
		serverErr <- nil
	}()

	cc, err := ClientHandshake(cRaw, ClientHandshakeConfig{
		PSK:           psk,
		TargetPort:    0,
		CipherSuite:   CipherAES256GCM,
		ObfsPadding:   true,
		Compress:      true,
		CompressLevel: flate.DefaultCompression,
		Mux:           true,
		Timeout:       5 * time.Second,
	})
	if err != nil {
		t.Fatalf("client mux handshake failed: %v", err)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("server mux handshake failed: %v", err)
	}

	clientMux := NewMuxSession(cc, true, nil)
	serverMux := <-serverMuxCh
	t.Cleanup(func() {
		_ = clientMux.Close()
		_ = serverMux.Close()
	})
	return clientMux, serverMux
}

func TestMuxServerIdleWatchdogClosesSilentPhysicalConnection(t *testing.T) {
	streamCh := make(chan *MuxStream, 1)
	clientMux, serverMux := newMuxIdleTestPair(t, 500*time.Millisecond, func(stream *MuxStream, _ uint16) {
		streamCh <- stream
	})

	clientStream, err := clientMux.OpenStream(5888)
	if err != nil {
		t.Fatalf("open stream failed: %v", err)
	}
	if _, err := clientStream.Write([]byte("probe")); err != nil {
		t.Fatalf("write probe failed: %v", err)
	}

	var serverStream *MuxStream
	select {
	case serverStream = <-streamCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server stream")
	}

	readErrCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		for {
			_, readErr := serverStream.Read(buf)
			if readErr != nil {
				readErrCh <- readErr
				return
			}
		}
	}()

	select {
	case <-serverMux.Closed():
	case <-time.After(3 * time.Second):
		t.Fatal("silent server Mux connection was not closed by the idle watchdog")
	}
	select {
	case readErr := <-readErrCh:
		if readErr == nil {
			t.Fatal("stream read should fail after the idle physical connection closes")
		}
	case <-time.After(time.Second):
		t.Fatal("server stream was not released after the idle physical connection closed")
	}
	if active := serverMux.ActiveStreams(); active != 0 {
		t.Fatalf("expected 0 active streams after idle close, got %d", active)
	}
}

func TestMuxServerIdleWatchdogKeepsHeartbeatingPhysicalConnection(t *testing.T) {
	const idleTimeout = 300 * time.Millisecond
	clientMux, serverMux := newMuxIdleTestPair(t, idleTimeout, nil)

	deadline := time.Now().Add(4 * idleTimeout)
	for time.Now().Before(deadline) {
		if serverMux.IsClosed() {
			t.Fatal("server Mux closed even though the client kept sending heartbeats")
		}
		if _, err := clientMux.Ping(idleTimeout / 2); err != nil {
			t.Fatalf("heartbeat over healthy Mux failed: %v", err)
		}
		time.Sleep(idleTimeout / 6)
	}
	if serverMux.IsClosed() {
		t.Fatal("server Mux should stay open while PING frames keep arriving")
	}
}
