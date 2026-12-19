package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"

	"aerotunnel/internal/config"
)

// selectBestICOFrame parses a Windows .ico container and returns the raw image
// payload (PNG or DIB) whose dimension best matches targetSize (e.g. 16 or 32).
func selectBestICOFrame(ico []byte, targetSize int) ([]byte, error) {
	if len(ico) < 6 {
		return nil, errors.New("ico header too short")
	}
	if binary.LittleEndian.Uint16(ico[0:2]) != 0 || binary.LittleEndian.Uint16(ico[2:4]) != 1 {
		return nil, errors.New("invalid ico header")
	}
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if count == 0 {
		return nil, errors.New("ico contains no images")
	}
	if len(ico) < 6+count*16 {
		return nil, errors.New("ico directory truncated")
	}
	if targetSize <= 0 {
		targetSize = 16
	}

	var (
		bestData  []byte
		bestScore int
		bestBPP   int
		found     bool
	)

	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(ico[off])
		if w == 0 {
			w = 256
		}
		bpp := int(binary.LittleEndian.Uint16(ico[off+6 : off+8]))
		size := int(binary.LittleEndian.Uint32(ico[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(ico[off+12 : off+16]))
		if size <= 0 || imgOff < 0 || imgOff+size > len(ico) {
			continue
		}

		// Prefer sizes >= targetSize with smallest overshoot; otherwise pick the largest smaller size.
		var score int
		if w >= targetSize {
			score = (w - targetSize) * 2
		} else {
			score = (targetSize-w)*2 + 1000
		}

		if !found || score < bestScore || (score == bestScore && bpp > bestBPP) {
			bestData = ico[imgOff : imgOff+size]
			bestScore = score
			bestBPP = bpp
			found = true
		}
	}

	if !found {
		return nil, errors.New("no valid ico frame found")
	}
	return bestData, nil
}

// formatConsoleURL builds the local browser URL for the client Web console.
func formatConsoleURL(port uint16, basePath string) string {
	bp := config.NormalizeBasePath(basePath)
	if bp != "/" {
		return fmt.Sprintf("http://127.0.0.1:%d%s/", port, bp)
	}
	return fmt.Sprintf("http://127.0.0.1:%d/", port)
}

// formatTrayTooltip builds a concise Windows NOTIFYICONDATA.szTip string (<= 127 UTF-16 code units).
func formatTrayTooltip(version string, port uint16) string {
	tip := fmt.Sprintf("AeroTunnel 加密隧道客户端 v%s (127.0.0.1:%d)", strings.TrimSpace(version), port)
	runes := []rune(tip)
	if len(runes) > 127 {
		return string(runes[:127])
	}
	return tip
}

// isCLIOnlyArgs reports whether command-line arguments request a short-lived CLI
// operation that prints to stdout/stderr and exits (e.g. -version, -update, -rollback, -h).
func isCLIOnlyArgs(args []string) bool {
	for _, a := range args {
		s := strings.TrimSpace(a)
		if s == "--" {
			break
		}
		if strings.HasPrefix(s, "--") {
			s = s[1:]
		}
		switch s {
		case "-version", "-update", "-rollback", "-h", "-help":
			return true
		}
		if strings.HasPrefix(s, "-version=") || strings.HasPrefix(s, "-update=") || strings.HasPrefix(s, "-rollback=") {
			return true
		}
	}
	return false
}

// bestEffortMultiWriter writes to the primary writer first, then attempts optional
// secondary writers without failing the call if a secondary (such as a detached
// Windows GUI stdout) returns an error.
type bestEffortMultiWriter struct {
	primary   io.Writer
	secondary []io.Writer
}

func (w *bestEffortMultiWriter) Write(p []byte) (int, error) {
	n, err := w.primary.Write(p)
	for _, s := range w.secondary {
		if s != nil {
			_, _ = s.Write(p)
		}
	}
	return n, err
}

func newSafeLogWriter(fileWriter io.Writer, stdout io.Writer) io.Writer {
	if fileWriter == nil {
		return stdout
	}
	if stdout == nil {
		return fileWriter
	}
	return &bestEffortMultiWriter{
		primary:   fileWriter,
		secondary: []io.Writer{stdout},
	}
}
