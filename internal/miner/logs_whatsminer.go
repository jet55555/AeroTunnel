package miner

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	maxWhatsMinerLogBytes      = 32 << 20
	maxWhatsMinerLogHeaderSize = 128 << 10
	whatsMinerLogReadWindow    = 90 * time.Second
)

type whatsMinerLogProtocolError struct {
	code int64
	msg  string
}

func (e *whatsMinerLogProtocolError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	if e.code != 0 {
		return fmt.Sprintf("神马日志接口返回错误 (code=%d)", e.code)
	}
	return "神马日志接口返回错误"
}

// ExportDiagnosticLogs downloads the complete official WhatsMinerTool log
// bundle through the encrypted v2 `download_logs` command. The returned blob
// is the raw archive/stream; Manager unpacks and sanitizes it before zipping.
func (d *WhatsMinerDriver) ExportDiagnosticLogs(ctx context.Context, ip string, creds []Credential) ([]DiagnosticLogBlob, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tokResp, err := d.sendCmd(ctx, ip, map[string]any{"cmd": "get_token"})
	if err != nil {
		return nil, fmt.Errorf("神马日志下载获取 Token 失败: %w", err)
	}
	if code := jsonInt64(tokResp, "Code", "code"); code == 45 {
		return nil, errors.New("神马矿机未开启 API 写权限，无法下载日志；请先在 WhatsMinerTool 或矿机后台开启写权限")
	}
	tokenObj := tokResp
	if msg, ok := tokResp["Msg"].(map[string]any); ok {
		tokenObj = msg
	}
	timeStr := jsonStr(tokenObj, "time")
	salt := jsonStr(tokenObj, "salt")
	newsalt := jsonStr(tokenObj, "newsalt")
	if timeStr == "" || salt == "" || newsalt == "" {
		return nil, fmt.Errorf("神马 get_token 返回缺少加密盐值: %s", jsonStr(tokResp, "Msg", "Description"))
	}

	cands := MatchCredentials(creds, BrandWhatsMiner, ip)
	var lastErr error
	for _, cred := range cands {
		aesKey, sign := deriveWhatsMinerToken(cred.Password, salt, newsalt, timeStr)
		inner, _ := json.Marshal(map[string]any{"token": sign, "cmd": "download_logs"})
		enc, encErr := aesECBEncryptBase64(aesKey, inner)
		if encErr != nil {
			lastErr = encErr
			continue
		}
		req, _ := json.Marshal(map[string]any{"enc": 1, "data": enc})
		data, err := d.receiveWhatsMinerLogStream(ctx, ip, aesKey, req)
		if err == nil {
			if len(data) == 0 {
				return nil, errors.New("神马矿机返回了空日志")
			}
			return []DiagnosticLogBlob{{Name: "whatsminer-download", Data: data}}, nil
		}
		lastErr = err
		var pe *whatsMinerLogProtocolError
		if errors.As(err, &pe) {
			if pe.code == 45 {
				return nil, errors.New("神马矿机未开启 API 写权限，无法下载日志；请先在 WhatsMinerTool 或矿机后台开启写权限")
			}
			if pe.code != 23 && pe.code != 135 && pe.code != 136 {
				// A miner verdict (permission/unsupported/bad command) will not
				// improve with another password; surface it immediately.
				return nil, err
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("神马日志下载认证失败，请检查管理密码与 API 写权限")
	}
	return nil, fmt.Errorf("神马日志下载失败: %w", lastErr)
}

func (d *WhatsMinerDriver) receiveWhatsMinerLogStream(ctx context.Context, ip string, key, req []byte) ([]byte, error) {
	port := d.cg.Port
	if port <= 0 {
		port = defaultCGMinerPort
	}
	timeout := d.cg.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("连接神马日志接口失败: %w", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(whatsMinerLogReadWindow)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("发送神马日志请求失败: %w", err)
	}

	headerRaw, initial, err := readWhatsMinerLogHeaderBytes(conn)
	if err != nil {
		return nil, err
	}
	resp, err := decodeWhatsMinerLogHeader(headerRaw, key)
	if err != nil {
		return nil, fmt.Errorf("解析神马日志响应头失败: %w", err)
	}
	expected, err := validateWhatsMinerLogHeader(resp)
	if err != nil {
		return nil, err
	}
	if expected > maxWhatsMinerLogBytes {
		return nil, fmt.Errorf("神马日志大小 %d 字节超过安全上限 %d 字节", expected, maxWhatsMinerLogBytes)
	}

	data := make([]byte, 0, int(expected))
	if len(initial) > int(expected) {
		initial = initial[:expected]
	}
	data = append(data, initial...)
	tmp := make([]byte, 32*1024)
	for len(data) < int(expected) {
		remaining := int(expected) - len(data)
		want := len(tmp)
		if remaining < want {
			want = remaining
		}
		n, rerr := conn.Read(tmp[:want])
		if n > 0 {
			data = append(data, tmp[:n]...)
		}
		if rerr != nil {
			if rerr == io.EOF && len(data) == int(expected) {
				break
			}
			return nil, fmt.Errorf("神马日志传输中断: 已接收 %d/%d 字节: %w", len(data), expected, rerr)
		}
	}
	return data, nil
}

// readWhatsMinerLogHeaderBytes buffers only until the first complete JSON
// object is available. Any bytes already read after that brace are returned as
// initial binary payload (the miner may coalesce the header and archive in one
// TCP segment).
func readWhatsMinerLogHeaderBytes(conn net.Conn) (header, remainder []byte, err error) {
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 8192)
	for {
		n, rerr := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if len(buf) > maxWhatsMinerLogHeaderSize {
				return nil, nil, fmt.Errorf("神马日志响应头超过 %d 字节", maxWhatsMinerLogHeaderSize)
			}
			if h, rest, ok, perr := extractFirstJSONObject(buf); perr != nil {
				return nil, nil, perr
			} else if ok {
				return h, rest, nil
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil, nil, errors.New("神马日志响应头未完整接收连接即关闭")
			}
			return nil, nil, fmt.Errorf("读取神马日志响应头失败: %w", rerr)
		}
	}
}

func extractFirstJSONObject(buf []byte) (obj, remainder []byte, ok bool, err error) {
	start := 0
	for start < len(buf) && (buf[start] == ' ' || buf[start] == '\t' || buf[start] == '\r' || buf[start] == '\n') {
		start++
	}
	if start >= len(buf) {
		return nil, nil, false, nil
	}
	if buf[start] != '{' {
		return nil, nil, false, errors.New("神马日志响应头不是 JSON 对象")
	}
	depth := 0
	inString, escaped := false, false
	for i := start; i < len(buf); i++ {
		c := buf[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return buf[start : i+1], buf[i+1:], true, nil
			}
		}
	}
	return nil, nil, false, nil
}

func decodeWhatsMinerLogHeader(raw, key []byte) (map[string]any, error) {
	var outer map[string]any
	if err := json.Unmarshal(raw, &outer); err != nil {
		return nil, err
	}
	encVal, hasEnc := outer["enc"]
	if !hasEnc {
		return outer, nil
	}
	var cipherB64 string
	switch v := encVal.(type) {
	case string:
		cipherB64 = v
	case float64:
		// Some firmware/tests mirror the request envelope: {"enc":1,"data":"..."}.
		cipherB64 = firstNonEmptyString(jsonStr(outer, "data"), jsonStr(outer, "Msg"))
	default:
		return nil, errors.New("未知的加密响应头格式")
	}
	if strings.TrimSpace(cipherB64) == "" {
		return nil, errors.New("加密响应头缺少密文")
	}
	plain, err := aesECBDecryptBase64(key, cipherB64)
	if err != nil {
		return nil, err
	}
	plain = bytes.TrimRight(bytes.TrimSpace(plain), "\x00")
	// Real v2 encrypted responses contain hex-encoded JSON text; accept plain
	// JSON too for firmware variants.
	if len(plain) > 0 && plain[0] != '{' {
		if decoded, derr := hex.DecodeString(string(plain)); derr == nil {
			plain = bytes.TrimSpace(decoded)
		}
	}
	var inner map[string]any
	if err := json.Unmarshal(plain, &inner); err != nil {
		return nil, err
	}
	return inner, nil
}

func validateWhatsMinerLogHeader(resp map[string]any) (int64, error) {
	code := jsonInt64(resp, "Code", "code")
	status := strings.ToUpper(strings.TrimSpace(jsonStr(resp, "STATUS", "status")))
	if !(status == "S" || (status == "" && code == 131)) {
		msg := firstNonEmptyString(jsonStr(resp, "Description", "description"), jsonStr(resp, "Msg", "msg"))
		if code == 0 && msg == "" {
			msg = "响应缺少成功状态"
		}
		return 0, &whatsMinerLogProtocolError{code: code, msg: msg}
	}
	msgObj := resp
	if m, ok := resp["Msg"].(map[string]any); ok {
		msgObj = m
	} else if m, ok := resp["msg"].(map[string]any); ok {
		msgObj = m
	}
	lenRaw := firstNonEmptyString(jsonStr(msgObj, "logfilelen", "logsize"), jsonStr(resp, "logfilelen", "logsize"))
	n, err := strconv.ParseInt(strings.TrimSpace(lenRaw), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("神马日志响应缺少有效 logfilelen: %q", lenRaw)
	}
	if n == 0 {
		return 0, errors.New("神马矿机返回了空日志")
	}
	return n, nil
}
