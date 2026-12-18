package proxy

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// LogEntry represents a single structured runtime log event.
type LogEntry struct {
	Time    string `json:"time"`
	TS      int64  `json:"ts"` // Unix milliseconds; the Web UI renders it in the viewer's timezone
	Level   string `json:"level"`
	Source  string `json:"source"`
	Message string `json:"message"`
}

// LogBuffer keeps a bounded in-memory ring buffer of recent logs for the Web UI.
type LogBuffer struct {
	mu      sync.RWMutex
	entries []LogEntry
	max     int
}

func NewLogBuffer(max int) *LogBuffer {
	if max <= 0 {
		max = 500
	}
	return &LogBuffer{
		entries: make([]LogEntry, 0, max),
		max:     max,
	}
}

func (lb *LogBuffer) Add(level, source, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	now := time.Now()
	entry := LogEntry{
		Time:    now.Format("2006-01-02 15:04:05"),
		TS:      now.UnixMilli(),
		Level:   level,
		Source:  source,
		Message: msg,
	}
	log.Printf("[%s][%s] %s", level, source, msg)

	lb.mu.Lock()
	if len(lb.entries) >= lb.max {
		copy(lb.entries, lb.entries[1:])
		lb.entries[len(lb.entries)-1] = entry
	} else {
		lb.entries = append(lb.entries, entry)
	}
	lb.mu.Unlock()
}

func (lb *LogBuffer) Info(source, format string, args ...any)  { lb.Add("INFO", source, format, args...) }
func (lb *LogBuffer) Warn(source, format string, args ...any)  { lb.Add("WARN", source, format, args...) }
func (lb *LogBuffer) Error(source, format string, args ...any) { lb.Add("ERROR", source, format, args...) }

func (lb *LogBuffer) List(limit int) []LogEntry {
	lb.mu.RLock()
	defer lb.mu.RUnlock()
	n := len(lb.entries)
	if limit > 0 && limit < n {
		start := n - limit
		out := make([]LogEntry, limit)
		copy(out, lb.entries[start:])
		return out
	}
	out := make([]LogEntry, n)
	copy(out, lb.entries)
	return out
}

func (lb *LogBuffer) Clear() {
	lb.mu.Lock()
	lb.entries = lb.entries[:0]
	lb.mu.Unlock()
}

// RotatingFileWriter implements size-bounded automatic log file rotation (zero external dependencies)
// so long-running commercial deployments never exhaust server or client disk space.
type RotatingFileWriter struct {
	mu         sync.Mutex
	path       string
	maxBytes   int64
	maxBackups int
	file       *os.File
	curSize    int64
}

func NewRotatingFileWriter(path string, maxMB, maxBackups int) (*RotatingFileWriter, error) {
	if maxMB <= 0 {
		maxMB = 20
	}
	if maxBackups <= 0 {
		maxBackups = 3
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	w := &RotatingFileWriter{
		path:       path,
		maxBytes:   int64(maxMB) * 1024 * 1024,
		maxBackups: maxBackups,
	}
	if err := w.openExistingOrNew(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *RotatingFileWriter) openExistingOrNew() error {
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil {
		w.curSize = st.Size()
	}
	w.file = f
	return nil
}

func (w *RotatingFileWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		if err := w.openExistingOrNew(); err != nil {
			return 0, err
		}
	}
	if w.curSize+int64(len(p)) > w.maxBytes {
		_ = w.rotateLocked()
	}
	n, err := w.file.Write(p)
	w.curSize += int64(n)
	return n, err
}

func (w *RotatingFileWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	oldest := fmt.Sprintf("%s.%d", w.path, w.maxBackups)
	_ = os.Remove(oldest)
	for i := w.maxBackups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", w.path, i)
		dst := fmt.Sprintf("%s.%d", w.path, i+1)
		_ = os.Rename(src, dst)
	}
	_ = os.Rename(w.path, w.path+".1")
	w.curSize = 0
	return w.openExistingOrNew()
}

func (w *RotatingFileWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		err := w.file.Close()
		w.file = nil
		return err
	}
	return nil
}
