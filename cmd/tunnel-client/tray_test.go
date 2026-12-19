package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"aerotunnel/internal/web"
)

func buildSyntheticICO(sizes []int) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))

	offset := uint32(6 + len(sizes)*16)
	payloads := make([][]byte, len(sizes))
	for i, sz := range sizes {
		p := []byte{byte(sz), byte(i + 1), 0xAA, 0xBB}
		payloads[i] = p
		dim := byte(sz)
		if sz == 256 {
			dim = 0
		}
		buf.Write([]byte{dim, dim, 0, 0})
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(p)))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(p))
	}
	for _, p := range payloads {
		buf.Write(p)
	}
	return buf.Bytes()
}

func TestSelectBestICOFrame_EmbeddedFavicon(t *testing.T) {
	if len(web.ClientFaviconICO) == 0 {
		t.Fatal("web.ClientFaviconICO is empty")
	}
	for _, target := range []int{16, 24, 32, 48, 64} {
		frame, err := selectBestICOFrame(web.ClientFaviconICO, target)
		if err != nil {
			t.Fatalf("selectBestICOFrame(target=%d) failed: %v", target, err)
		}
		if len(frame) < 16 {
			t.Fatalf("selectBestICOFrame(target=%d) returned suspiciously short frame (%d bytes)", target, len(frame))
		}
	}
}

func TestSelectBestICOFrame_Preference(t *testing.T) {
	ico := buildSyntheticICO([]int{16, 32, 48, 256})

	cases := []struct {
		target   int
		wantSize byte
	}{
		{target: 16, wantSize: 16},
		{target: 20, wantSize: 32},
		{target: 32, wantSize: 32},
		{target: 40, wantSize: 48},
		{target: 512, wantSize: 0}, // 256 encoded as 0 in payload? Actually byte(256)==0
	}
	for _, tc := range cases {
		frame, err := selectBestICOFrame(ico, tc.target)
		if err != nil {
			t.Fatalf("target=%d error: %v", tc.target, err)
		}
		if frame[0] != tc.wantSize {
			t.Fatalf("target=%d got frame[0]=%d want %d", tc.target, frame[0], tc.wantSize)
		}
	}
}

func TestSelectBestICOFrame_Invalid(t *testing.T) {
	for _, bad := range [][]byte{
		nil,
		{0, 0, 1},
		{0, 0, 2, 0, 1, 0}, // cursor type, not icon
		{0, 0, 1, 0, 0, 0}, // zero images
		{0, 0, 1, 0, 2, 0, 16, 16},
	} {
		if _, err := selectBestICOFrame(bad, 16); err == nil {
			t.Fatalf("expected error for invalid ico %x", bad)
		}
	}
}

func TestFormatConsoleURLAndTooltip(t *testing.T) {
	if got := formatConsoleURL(43000, ""); got != "http://127.0.0.1:43000/" {
		t.Fatalf("unexpected url: %s", got)
	}
	if got := formatConsoleURL(43000, "/custom"); got != "http://127.0.0.1:43000/custom/" {
		t.Fatalf("unexpected custom url: %s", got)
	}
	tip := formatTrayTooltip("1.1.0", 43000)
	if !strings.Contains(tip, "v1.1.0") || !strings.Contains(tip, "127.0.0.1:43000") {
		t.Fatalf("unexpected tooltip: %q", tip)
	}
	longTip := formatTrayTooltip(strings.Repeat("x", 200), 43000)
	if len([]rune(longTip)) > 127 {
		t.Fatalf("tooltip exceeded 127 runes: %d", len([]rune(longTip)))
	}
}

func TestIsCLIOnlyArgs(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"-config", "data/client-config.json"}, false},
		{[]string{"-version"}, true},
		{[]string{"--version"}, true},
		{[]string{"-config", "a.json", "-update"}, true},
		{[]string{"-rollback"}, true},
		{[]string{"-h"}, true},
		{[]string{"--", "-version"}, false},
	}
	for _, tc := range cases {
		if got := isCLIOnlyArgs(tc.args); got != tc.want {
			t.Fatalf("isCLIOnlyArgs(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	return 0, errors.New("detached console")
}

func TestNewSafeLogWriter(t *testing.T) {
	var fileBuf bytes.Buffer
	w := newSafeLogWriter(&fileBuf, failingWriter{})
	if _, err := w.Write([]byte("hello log\n")); err != nil {
		t.Fatalf("safeLogWriter failed when secondary errored: %v", err)
	}
	if fileBuf.String() != "hello log\n" {
		t.Fatalf("primary file writer missed log: %q", fileBuf.String())
	}
}
