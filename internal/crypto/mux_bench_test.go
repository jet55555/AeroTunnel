package crypto

import (
	"bytes"
	"compress/flate"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func setupTestMuxPair(t testing.TB, compress bool) (*MuxSession, *MuxSession, func()) {
	t.Helper()
	cConn, sConn := net.Pipe()
	psk := DecodePSK(GeneratePSK())
	replay := NewReplayCache(time.Minute)

	var srvTC *TunnelConn
	var srvErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		srvTC, _, srvErr = ServerHandshake(sConn, psk, replay, func(uint16) bool { return true }, 5*time.Second)
	}()

	cliTC, err := ClientHandshake(cConn, ClientHandshakeConfig{
		PSK:           psk,
		TargetPort:    0,
		CipherSuite:   CipherAES256GCM,
		ObfsPadding:   false,
		Compress:      compress,
		CompressLevel: flate.DefaultCompression,
		Mux:           true,
		Timeout:       5 * time.Second,
	})
	<-done
	if err != nil {
		t.Fatalf("ClientHandshake: %v", err)
	}
	if srvErr != nil {
		t.Fatalf("ServerHandshake: %v", srvErr)
	}

	srvMux := NewMuxSession(srvTC, false, func(st *MuxStream, _ uint16) {
		defer st.Close()
		_, _ = io.Copy(st, st) // echo back every stream payload
	})
	cliMux := NewMuxSession(cliTC, true, nil)

	cleanup := func() {
		_ = cliMux.Close()
		_ = srvMux.Close()
		_ = cConn.Close()
		_ = sConn.Close()
	}
	return cliMux, srvMux, cleanup
}

// TestMuxHighConcurrencyDataIntegrity verifies pooled write buffers and in-place
// receive scratch buffers never alias or corrupt data across 200 concurrent streams.
func TestMuxHighConcurrencyDataIntegrity(t *testing.T) {
	for _, compress := range []bool{false, true} {
		t.Run(fmt.Sprintf("compress=%v", compress), func(t *testing.T) {
			cliMux, _, cleanup := setupTestMuxPair(t, compress)
			defer cleanup()

			const streams = 200
			const rounds = 8
			var wg sync.WaitGroup
			errCh := make(chan error, streams)

			for i := 0; i < streams; i++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					st, err := cliMux.OpenStream(15888)
					if err != nil {
						errCh <- fmt.Errorf("stream %d open: %w", id, err)
						return
					}
					defer st.Close()

					for r := 0; r < rounds; r++ {
						msg := []byte(fmt.Sprintf(`{"id":%d,"method":"mining.submit","params":["worker.%04d","job%04d","00000001","65000000","deadbeef"]}`+"\n", r+1, id, r))
						if _, err := st.Write(msg); err != nil {
							errCh <- fmt.Errorf("stream %d write %d: %w", id, r, err)
							return
						}
						got := make([]byte, len(msg))
						if _, err := io.ReadFull(st, got); err != nil {
							errCh <- fmt.Errorf("stream %d read %d: %w", id, r, err)
							return
						}
						if !bytes.Equal(got, msg) {
							errCh <- fmt.Errorf("stream %d round %d mismatch: got %q want %q", id, r, got, msg)
							return
						}
					}
				}(i)
			}
			wg.Wait()
			close(errCh)
			for err := range errCh {
				t.Fatal(err)
			}
		})
	}
}

func BenchmarkMuxStreamRoundTrip(b *testing.B) {
	cliMux, _, cleanup := setupTestMuxPair(b, false)
	defer cleanup()

	st, err := cliMux.OpenStream(15888)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()

	payload := []byte(`{"id":1,"method":"mining.submit","params":["sub.worker001","z1a2b3c4","00000001","65a1b2c3","deadbeef"]}` + "\n")
	recv := make([]byte, len(payload))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.Write(payload); err != nil {
			b.Fatal(err)
		}
		if _, err := io.ReadFull(st, recv); err != nil {
			b.Fatal(err)
		}
	}
}
