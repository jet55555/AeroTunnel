package crypto

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

func TestMuxConcurrentStreamsBackpressureAndIsolation(t *testing.T) {
	psk := DecodePSK(GeneratePSK())
	replay := NewReplayCache(time.Minute)

	cRaw, sRaw := net.Pipe()
	defer cRaw.Close()
	defer sRaw.Close()

	srvMetaCh := make(chan *HandshakeMeta, 1)
	srvErrCh := make(chan error, 1)
	srvMuxCh := make(chan *MuxSession, 1)

	var srvStreamWG sync.WaitGroup
	var srvPortMu sync.Mutex
	seenPorts := make(map[uint16]bool)

	go func() {
		sc, meta, err := ServerHandshake(sRaw, psk, replay, func(p uint16) bool { return true }, 5*time.Second)
		if err != nil {
			srvErrCh <- err
			return
		}
		srvMetaCh <- meta
		sm := NewMuxSession(sc, false, func(st *MuxStream, targetPort uint16) {
			srvStreamWG.Add(1)
			defer srvStreamWG.Done()
			defer st.Close()

			srvPortMu.Lock()
			seenPorts[targetPort] = true
			srvPortMu.Unlock()

			// Full-duplex echo back to client stream
			buf := make([]byte, 16*1024)
			for {
				n, rerr := st.Read(buf)
				if n > 0 {
					if _, werr := st.Write(buf[:n]); werr != nil {
						return
					}
				}
				if rerr != nil {
					return
				}
			}
		})
		srvMuxCh <- sm
		srvErrCh <- nil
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
	if err := <-srvErrCh; err != nil {
		t.Fatalf("server mux handshake failed: %v", err)
	}
	meta := <-srvMetaCh
	if !meta.Mux || !meta.Compress {
		t.Fatalf("expected meta.Mux=true and meta.Compress=true, got mux=%v compress=%v", meta.Mux, meta.Compress)
	}

	serverMux := <-srvMuxCh
	defer serverMux.Close()

	clientMux := NewMuxSession(cc, true, nil)
	defer clientMux.Close()

	const totalStreams = 20
	// >256KB per stream so every single stream exceeds muxInitWindow (256KB)
	// and must trigger FrameMuxWindow backpressure window updates in both directions.
	const payloadSize = 320 * 1024

	streams := make([]*MuxStream, totalStreams)
	for i := 0; i < totalStreams; i++ {
		st, err := clientMux.OpenStream(uint16(3000 + i))
		if err != nil {
			t.Fatalf("OpenStream #%d failed: %v", i, err)
		}
		streams[i] = st
	}

	// Verify stream isolation: exchange a small message on stream #0 then close it early;
	// closing stream #0 must NOT affect streams #1..#19.
	probe := []byte(`{"id":0,"method":"mining.authorize","params":["stream0.isolated","x"]}` + "\n")
	if _, err := streams[0].Write(probe); err != nil {
		t.Fatalf("stream 0 probe write failed: %v", err)
	}
	probeGot := make([]byte, len(probe))
	if _, err := io.ReadFull(streams[0], probeGot); err != nil {
		t.Fatalf("stream 0 probe read failed: %v", err)
	}
	if !bytes.Equal(probeGot, probe) {
		t.Fatalf("stream 0 probe mismatch: got %q want %q", probeGot, probe)
	}
	_ = streams[0].Close()

	// Helper builds deterministic, compressible yet unique-per-stream payload
	// so any cross-stream corruption/packet mixup is guaranteed to fail verification.
	makeStreamPayload := func(streamIdx int, size int) []byte {
		buf := make([]byte, size)
		block := []byte(fmt.Sprintf(`{"stream":%02d,"method":"mining.notify","params":["job_s%02d","0000000000000000"]}`+"\n", streamIdx, streamIdx))
		off := 0
		seq := uint32(0)
		for off < size {
			var tag [8]byte
			binary.BigEndian.PutUint32(tag[0:4], uint32(streamIdx))
			binary.BigEndian.PutUint32(tag[4:8], seq)
			seq++
			n := copy(buf[off:], tag[:])
			off += n
			if off < size {
				n = copy(buf[off:], block)
				off += n
			}
		}
		return buf
	}

	var wg sync.WaitGroup
	errCh := make(chan error, totalStreams*2)

	for i := 1; i < totalStreams; i++ {
		idx := i
		st := streams[idx]
		expected := makeStreamPayload(idx, payloadSize)
		_ = st.SetDeadline(time.Now().Add(20 * time.Second))

		wg.Add(2)
		// Concurrent Writer
		go func() {
			defer wg.Done()
			if _, err := st.Write(expected); err != nil {
				errCh <- fmt.Errorf("stream %d write failed: %w", idx, err)
			}
		}()
		// Concurrent Reader
		go func() {
			defer wg.Done()
			got := make([]byte, len(expected))
			if _, err := io.ReadFull(st, got); err != nil {
				errCh <- fmt.Errorf("stream %d read failed: %w", idx, err)
				return
			}
			if !bytes.Equal(got, expected) {
				errCh <- fmt.Errorf("stream %d data corruption/cross-talk detected", idx)
				return
			}
			_ = st.Close()
		}()
	}

	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	// Wait briefly for server-side stream handlers to finish after receiving FrameMuxClose
	doneWait := make(chan struct{})
	go func() {
		srvStreamWG.Wait()
		close(doneWait)
	}()
	select {
	case <-doneWait:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server mux streams to close")
	}

	if active := clientMux.ActiveStreams(); active != 0 {
		t.Fatalf("expected 0 active client streams after close, got %d", active)
	}
	if active := serverMux.ActiveStreams(); active != 0 {
		t.Fatalf("expected 0 active server streams after close, got %d", active)
	}
	srvPortMu.Lock()
	portCount := len(seenPorts)
	srvPortMu.Unlock()
	if portCount != totalStreams {
		t.Fatalf("expected server to observe %d distinct target ports, got %d", totalStreams, portCount)
	}
	t.Logf("Mux verified: 20 concurrent streams (1 closed early + 19 x %d KB full-duplex with Compress=true & FrameMuxWindow backpressure), 100%% intact",
		payloadSize/1024)
}
