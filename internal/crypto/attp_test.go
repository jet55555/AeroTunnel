package crypto

import (
	"bytes"
	"compress/flate"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

type sniffConn struct {
	net.Conn
	mu       sync.Mutex
	captured bytes.Buffer
}

func (s *sniffConn) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.captured.Write(p)
	s.mu.Unlock()
	return s.Conn.Write(p)
}

func (s *sniffConn) ResetCaptured() {
	s.mu.Lock()
	s.captured.Reset()
	s.mu.Unlock()
}

func (s *sniffConn) CapturedBytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]byte, s.captured.Len())
	copy(out, s.captured.Bytes())
	return out
}

func TestATTPEncryptionNoPlaintextLeak(t *testing.T) {
	psk := DecodePSK(GeneratePSK())
	replay := NewReplayCache(time.Minute)

	cRaw, sRaw := net.Pipe()
	defer cRaw.Close()
	defer sRaw.Close()

	sniffer := &sniffConn{Conn: cRaw}
	secretPayload := []byte(`{"id":1,"method":"mining.authorize","params":["wallet_secret_12345.rig01","x"]}` + "\n")

	errCh := make(chan error, 1)
	gotCh := make(chan []byte, 1)

	go func() {
		sc, meta, err := ServerHandshake(sRaw, psk, replay, func(p uint16) bool { return p == 5888 }, 5*time.Second)
		if err != nil {
			errCh <- err
			return
		}
		defer sc.Close()
		if meta.TargetPort != 5888 {
			errCh <- ErrHandshakeFailed
			return
		}
		buf := make([]byte, len(secretPayload))
		if _, err := io.ReadFull(sc, buf); err != nil {
			errCh <- err
			return
		}
		gotCh <- buf
		_, err = sc.Write([]byte(`{"id":1,"result":true,"error":null}` + "\n"))
		errCh <- err
	}()

	cc, err := ClientHandshake(sniffer, ClientHandshakeConfig{
		PSK:         psk,
		TargetPort:  5888,
		CipherSuite: CipherAES256GCM,
		ObfsPadding: true,
		Timeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("client handshake failed: %v", err)
	}
	defer cc.Close()

	if _, err := cc.Write(secretPayload); err != nil {
		t.Fatalf("client write failed: %v", err)
	}
	resp := make([]byte, 36)
	if _, err := io.ReadFull(cc, resp); err != nil {
		t.Fatalf("client read failed: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("server error: %v", err)
	}
	got := <-gotCh
	if !bytes.Equal(got, secretPayload) {
		t.Fatalf("payload mismatch: got %q, want %q", got, secretPayload)
	}

	// Verify wire bytes contain ZERO plaintext substrings
	wire := sniffer.captured.Bytes()
	for _, forbidden := range []string{"mining.authorize", "wallet_secret_12345", "rig01", "method"} {
		if bytes.Contains(wire, []byte(forbidden)) {
			t.Fatalf("wire data leaked plaintext substring %q!", forbidden)
		}
	}
}

func TestATTPWrongPSKAndReplayRejected(t *testing.T) {
	pskRight := DecodePSK(GeneratePSK())
	pskWrong := DecodePSK(GeneratePSK())
	replay := NewReplayCache(time.Minute)

	// 1. Wrong PSK must fail
	cRaw, sRaw := net.Pipe()
	done := make(chan error, 1)
	go func() {
		_, _, err := ServerHandshake(sRaw, pskRight, replay, func(uint16) bool { return true }, 2*time.Second)
		_ = sRaw.Close()
		done <- err
	}()
	_, cErr := ClientHandshake(cRaw, ClientHandshakeConfig{
		PSK: pskWrong, TargetPort: 5888, CipherSuite: CipherAES256GCM, Timeout: 2 * time.Second,
	})
	_ = cRaw.Close()
	if cErr == nil {
		t.Fatal("expected client handshake to fail with wrong PSK")
	}
	if sErr := <-done; sErr == nil {
		t.Fatal("expected server handshake to fail with wrong PSK")
	}

	// 2. ReplayCache rejects duplicate salt
	var salt [ClientSaltSize]byte
	_, _ = rand.Read(salt[:])
	if !replay.CheckAndAdd(salt) {
		t.Fatal("first CheckAndAdd should succeed")
	}
	if replay.CheckAndAdd(salt) {
		t.Fatal("duplicate salt should be rejected by ReplayCache")
	}
}

func TestPasswordHashAndSession(t *testing.T) {
	h := HashPassword("MyStr0ngP@ss!")
	if !VerifyPassword("MyStr0ngP@ss!", h) {
		t.Fatal("password verification failed")
	}
	if VerifyPassword("wrong", h) {
		t.Fatal("wrong password should not verify")
	}
	tok := SignSession("secret-key", "admin", time.Minute)
	sub, err := VerifySession("secret-key", tok)
	if err != nil || sub != "admin" {
		t.Fatalf("session verify failed: sub=%q err=%v", sub, err)
	}
}

func TestATTPCompressionRatioAndIntegrity(t *testing.T) {
	// Construct 20 realistic Stratum mining.notify JSON-RPC messages with high redundancy
	// (same block template fields, incremental job_id and ntime).
	const msgCount = 20
	messages := make([][]byte, msgCount)
	var allPlain bytes.Buffer
	prevHash := "000000000000000000024bead8df69990852c202db0e0097c1a12ea637d7e96d"
	coinb1 := "01000000010000000000000000000000000000000000000000000000000000000000000000ffffffff20020862062f503253482f04b8864e5008"
	coinb2 := "072f736c7573682f000000000100f2052a010000001976a914d23fcdf86f7e756a64a7a9688ef9903327048ed988ac00000000"
	merkle := `["4a5e1e4baab89f3a32518a88c31bc87f618f76673e2cc77ab2127b7afdeda33b","0e3e2357e806b6cdb1f70b54c3a3a17b6714ee1f0e68bebb44a74b1efd512098","9b0fc92260312ce44e74ef369f5c66bbb85848f2eddd5a7a1cde251e54ccfdd5"]`

	for i := 0; i < msgCount; i++ {
		line := fmt.Sprintf(
			`{"id":null,"method":"mining.notify","params":["job_%04d","%s","%s","%s",%s,"20000000","1703a30c","%08x",false]}`+"\n",
			i+1, prevHash, coinb1, coinb2, merkle, 0x65a1b200+i,
		)
		messages[i] = []byte(line)
		allPlain.WriteString(line)
	}
	plainBytes := allPlain.Bytes()

	runTransfer := func(t *testing.T, compress bool, batch bool) (wireLen int, wire []byte) {
		t.Helper()
		psk := DecodePSK(GeneratePSK())
		replay := NewReplayCache(time.Minute)

		cRaw, sRaw := net.Pipe()
		defer cRaw.Close()
		defer sRaw.Close()

		sniffer := &sniffConn{Conn: cRaw}
		errCh := make(chan error, 1)
		gotCh := make(chan []byte, 1)
		metaCh := make(chan *HandshakeMeta, 1)

		go func() {
			sc, meta, err := ServerHandshake(sRaw, psk, replay, func(p uint16) bool { return p == 3333 }, 5*time.Second)
			if err != nil {
				errCh <- err
				return
			}
			defer sc.Close()
			metaCh <- meta

			buf := make([]byte, len(plainBytes))
			if _, err := io.ReadFull(sc, buf); err != nil {
				errCh <- err
				return
			}
			gotCh <- buf
			// Echo back a compressible Stratum response to verify bidirectional decompression
			ack := bytes.Repeat([]byte(`{"id":1,"result":true,"error":null}`+"\n"), 5)
			_, err = sc.Write(ack)
			errCh <- err
		}()

		cc, err := ClientHandshake(sniffer, ClientHandshakeConfig{
			PSK:           psk,
			TargetPort:    3333,
			CipherSuite:   CipherAES256GCM,
			ObfsPadding:   false, // Disable random padding for deterministic compression byte comparison
			Compress:      compress,
			CompressLevel: flate.DefaultCompression,
			Timeout:       5 * time.Second,
		})
		if err != nil {
			t.Fatalf("client handshake (compress=%v) failed: %v", compress, err)
		}
		defer cc.Close()

		meta := <-metaCh
		if meta.Compress != compress {
			t.Fatalf("negotiated meta.Compress=%v, want %v", meta.Compress, compress)
		}

		// Reset capture buffer after handshake so we measure data-phase ciphertext bytes accurately.
		sniffer.ResetCaptured()

		if batch {
			if _, err := cc.Write(plainBytes); err != nil {
				t.Fatalf("batch write failed: %v", err)
			}
		} else {
			for i, msg := range messages {
				if _, err := cc.Write(msg); err != nil {
					t.Fatalf("per-message write #%d failed: %v", i, err)
				}
			}
		}

		expectedAck := bytes.Repeat([]byte(`{"id":1,"result":true,"error":null}`+"\n"), 5)
		ackBuf := make([]byte, len(expectedAck))
		if _, err := io.ReadFull(cc, ackBuf); err != nil {
			t.Fatalf("read server ack failed: %v", err)
		}
		if !bytes.Equal(ackBuf, expectedAck) {
			t.Fatalf("server ack mismatch: got %q, want %q", ackBuf, expectedAck)
		}
		if err := <-errCh; err != nil {
			t.Fatalf("server error: %v", err)
		}

		got := <-gotCh
		if !bytes.Equal(got, plainBytes) {
			t.Fatalf("decompressed payload mismatch (compress=%v, batch=%v): got %d bytes, want %d bytes",
				compress, batch, len(got), len(plainBytes))
		}

		captured := sniffer.CapturedBytes()
		// Ensure zero plaintext leakage on the wire
		for _, forbidden := range []string{"mining.notify", "job_0001", "job_0020", prevHash[:16], coinb1[:16], "params", "method"} {
			if bytes.Contains(captured, []byte(forbidden)) {
				t.Fatalf("wire ciphertext leaked plaintext substring %q (compress=%v, batch=%v)", forbidden, compress, batch)
			}
		}
		return len(captured), captured
	}

	t.Run("batch_20_notify_single_frame", func(t *testing.T) {
		uncompBytes, _ := runTransfer(t, false, true)
		compBytes, _ := runTransfer(t, true, true)
		reduction := (1.0 - float64(compBytes)/float64(uncompBytes)) * 100.0
		t.Logf("[Batch 20x mining.notify] plaintext=%d B | compress=false wire=%d B | compress=true wire=%d B | reduction=%.2f%%",
			len(plainBytes), uncompBytes, compBytes, reduction)
		if reduction < 60.0 {
			t.Fatalf("expected significant batch compression (>=60%% reduction), got %.2f%% (%d -> %d bytes)",
				reduction, uncompBytes, compBytes)
		}
	})

	t.Run("per_message_20_notify_frames", func(t *testing.T) {
		uncompBytes, _ := runTransfer(t, false, false)
		compBytes, _ := runTransfer(t, true, false)
		reduction := (1.0 - float64(compBytes)/float64(uncompBytes)) * 100.0
		t.Logf("[Per-message 20x mining.notify] plaintext=%d B | compress=false wire=%d B | compress=true wire=%d B | reduction=%.2f%%",
			len(plainBytes), uncompBytes, compBytes, reduction)
		if reduction < 25.0 {
			t.Fatalf("expected significant per-frame compression (>=25%% reduction), got %.2f%% (%d -> %d bytes)",
				reduction, uncompBytes, compBytes)
		}
	})
}
