package fleetcontrol

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

var ErrLineTooLong = errors.New("控制流单行超过大小上限")

// ReadLine reads one newline-terminated JSON line from a buffered reader with
// an explicit upper bound. The returned line includes the trailing newline.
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
