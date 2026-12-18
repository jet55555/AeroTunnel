package crypto

import (
	"compress/flate"
	"net"
	"testing"
	"time"
)

// Ping must round-trip over the live mux socket, proving the connection that
// carries miner traffic is healthy without opening a brand-new TCP connection.
func TestMuxSessionPingRoundTrip(t *testing.T) {
	psk := DecodePSK(GeneratePSK())
	replay := NewReplayCache(time.Minute)

	cRaw, sRaw := net.Pipe()
	defer cRaw.Close()
	defer sRaw.Close()

	srvErr := make(chan error, 1)
	go func() {
		sc, _, err := ServerHandshake(sRaw, psk, replay, func(uint16) bool { return true }, 5*time.Second)
		if err != nil {
			srvErr <- err
			return
		}
		sm := NewMuxSession(sc, false, nil)
		defer sm.Close()
		srvErr <- nil
		<-sm.Closed()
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
	if err := <-srvErr; err != nil {
		t.Fatalf("server mux handshake failed: %v", err)
	}

	clientMux := NewMuxSession(cc, true, nil)

	rtt, err := clientMux.Ping(3 * time.Second)
	if err != nil {
		t.Fatalf("ping over live mux failed: %v", err)
	}
	if rtt <= 0 || rtt >= 60000 {
		t.Fatalf("unexpected RTT: %d", rtt)
	}
	if clientMux.RemoteAddr() == "" {
		t.Fatal("RemoteAddr should report the physical peer address")
	}

	// After the physical session is closed, probe must fail immediately instead
	// of hanging for the full timeout.
	_ = clientMux.Close()
	start := time.Now()
	if _, err := clientMux.Ping(2 * time.Second); err == nil {
		t.Fatal("ping on closed mux should fail")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("ping on closed mux should fail fast, took %s", elapsed)
	}
}
