package gpucontrol

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

var ErrLineTooLong = errors.New("控制流单行超过大小上限")

// ReadLine reads one newline-terminated line from r with an explicit byte
// limit (the limit includes the line terminator). The returned line has the
// trailing newline (and optional carriage return) removed.
func ReadLine(r *bufio.Reader, max int) ([]byte, error) {
	if r == nil || max <= 0 {
		return nil, errors.New("读取控制流参数无效")
	}
	var out []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(out)+len(part) > max {
			return nil, ErrLineTooLong
		}
		out = append(out, part...)
		if err == nil {
			if n := len(out); n > 0 && out[n-1] == '\n' {
				out = out[:n-1]
				if n = len(out); n > 0 && out[n-1] == '\r' {
					out = out[:n-1]
				}
			}
			return out, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) && len(out) > 0 {
			return nil, fmt.Errorf("控制流行未以换行结束: %w", err)
		}
		return nil, err
	}
}

// WriteJSONLine writes v as a compact single-line JSON document followed by a
// newline.
func WriteJSONLine(w io.Writer, v any) error {
	if w == nil {
		return errors.New("写入控制流参数无效")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("编码控制流响应失败: %w", err)
	}
	b = append(b, '\n')
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("写入控制流响应失败: %w", err)
	}
	return nil
}
