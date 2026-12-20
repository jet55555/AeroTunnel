package miner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

type wmLogMockOptions struct {
	headerMode string // encrypted_hex, encrypted_envelope, plaintext
	fault      string // "", truncated, empty, oversize, denied, token_denied
	payload    []byte
	splitEvery int
}

func startWMLogMock(t *testing.T, opts wmLogMockOptions) (string, int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock WhatsMiner log server: %v", err)
	}
	const salt, newsalt, timeStr = "logsalt1", "lognews1", "1700000000"
	expectedKey, expectedToken := deriveWhatsMinerToken("admin", salt, newsalt, timeStr)
	tokenResp := []byte(fmt.Sprintf(`{"STATUS":"S","Code":131,"Msg":{"time":"%s","salt":"%s","newsalt":"%s"}}`, timeStr, salt, newsalt))
	if opts.fault == "token_denied" {
		tokenResp = []byte(`{"STATUS":"E","Code":45,"Msg":"API write permission disabled"}`)
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				br := bufio.NewReader(c)
				raw, err := readOneJSONMessage(br)
				if err != nil {
					return
				}
				var req map[string]any
				if json.Unmarshal(raw, &req) != nil {
					return
				}
				if cmd := jsonStr(req, "cmd"); cmd == "get_token" {
					_, _ = c.Write(tokenResp)
					return
				}
				dataB64, _ := req["data"].(string)
				plain, err := aesECBDecryptBase64(expectedKey, dataB64)
				if err != nil {
					return
				}
				var inner map[string]any
				if json.Unmarshal(plain, &inner) != nil || inner["cmd"] != "download_logs" || inner["token"] != expectedToken {
					_, _ = c.Write(encodeWMLogResponseHeader(expectedKey, opts.headerMode, map[string]any{
						"STATUS": "E", "Code": 135, "Msg": "check token error",
					}))
					return
				}

				payload := opts.payload
				if payload == nil {
					payload = []byte("=== WhatsMiner logs ===\n")
				}
				headerResp := map[string]any{
					"STATUS": "S", "Code": 131, "Msg": map[string]any{"logfilelen": fmt.Sprintf("%d", len(payload))},
				}
				switch opts.fault {
				case "empty":
					headerResp = map[string]any{"STATUS": "S", "Code": 131, "Msg": map[string]any{"logfilelen": "0"}}
				case "oversize":
					headerResp = map[string]any{"STATUS": "S", "Code": 131, "Msg": map[string]any{"logfilelen": fmt.Sprintf("%d", maxWhatsMinerLogBytes+1)}}
				case "denied":
					headerResp = map[string]any{"STATUS": "E", "Code": 45, "Msg": "permission denied"}
				}
				header := encodeWMLogResponseHeader(expectedKey, opts.headerMode, headerResp)
				if opts.fault == "empty" || opts.fault == "oversize" || opts.fault == "denied" {
					_, _ = c.Write(header)
					return
				}
				if opts.fault == "truncated" {
					half := len(payload) / 2
					_, _ = c.Write(append(header, payload[:half]...))
					return
				}
				if opts.fault != "split" && opts.splitEvery <= 0 {
					_, _ = c.Write(append(header, payload...))
					return
				}
				split := opts.splitEvery
				if split <= 0 {
					split = len(payload) // coalesced
				}
				// Header may be split too when a small chunk size is requested.
				if opts.fault == "split" {
					mid := len(header) / 2
					_, _ = c.Write(header[:mid])
					time.Sleep(5 * time.Millisecond)
					_, _ = c.Write(header[mid:])
				} else {
					_, _ = c.Write(header)
				}
				for len(payload) > 0 {
					n := split
					if n > len(payload) {
						n = len(payload)
					}
					_, _ = c.Write(payload[:n])
					payload = payload[n:]
					if opts.fault == "split" {
						time.Sleep(3 * time.Millisecond)
					}
				}
			}(conn)
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", addr.Port, func() { _ = ln.Close() }
}

func readOneJSONMessage(br *bufio.Reader) ([]byte, error) {
	buf := make([]byte, 0, 1024)
	tmp := make([]byte, 2048)
	for {
		n, err := br.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if obj, _, ok, perr := extractFirstJSONObject(buf); perr != nil {
				return nil, perr
			} else if ok {
				return obj, nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
}

func encodeWMLogResponseHeader(key []byte, mode string, inner map[string]any) []byte {
	raw, _ := json.Marshal(inner)
	switch mode {
	case "plaintext":
		return raw
	case "encrypted_envelope":
		enc, _ := aesECBEncryptBase64(key, raw)
		out, _ := json.Marshal(map[string]any{"enc": 1, "data": enc})
		return out
	default:
		hexed := []byte(hex.EncodeToString(raw))
		enc, _ := aesECBEncryptBase64(key, hexed)
		out, _ := json.Marshal(map[string]any{"enc": enc})
		return out
	}
}

func TestWhatsMinerDriver_ExportDiagnosticLogs(t *testing.T) {
	payload := make([]byte, 150<<10)
	for i := range payload {
		payload[i] = byte((i*31 + 7) % 251)
	}
	payload = append(payload, []byte("---END-OF-LOGS---")...)

	tests := []struct {
		name    string
		opts    wmLogMockOptions
		wantErr string
	}{
		{
			name: "encrypted_hex_header_coalesced_with_binary",
			opts: wmLogMockOptions{headerMode: "encrypted_hex", payload: payload},
		},
		{
			name: "split_header_and_chunked_binary",
			opts: wmLogMockOptions{headerMode: "encrypted_hex", fault: "split", splitEvery: 7000, payload: payload},
		},
		{
			name: "legacy_envelope_header",
			opts: wmLogMockOptions{headerMode: "encrypted_envelope", payload: payload},
		},
		{
			name: "plaintext_header",
			opts: wmLogMockOptions{headerMode: "plaintext", payload: payload},
		},
		{
			name:    "truncated_stream_is_error",
			opts:    wmLogMockOptions{headerMode: "encrypted_hex", fault: "truncated", payload: payload},
			wantErr: "传输中断",
		},
		{
			name:    "empty_log_error",
			opts:    wmLogMockOptions{headerMode: "encrypted_hex", fault: "empty"},
			wantErr: "空日志",
		},
		{
			name:    "oversize_rejected_before_stream",
			opts:    wmLogMockOptions{headerMode: "encrypted_hex", fault: "oversize"},
			wantErr: "超过安全上限",
		},
		{
			name:    "permission_denied_header",
			opts:    wmLogMockOptions{headerMode: "encrypted_hex", fault: "denied"},
			wantErr: "写权限",
		},
		{
			name:    "permission_denied_token",
			opts:    wmLogMockOptions{headerMode: "encrypted_hex", fault: "token_denied"},
			wantErr: "写权限",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ip, port, stop := startWMLogMock(t, tc.opts)
			defer stop()
			drv := NewWhatsMinerDriver(2 * time.Second)
			drv.cg.Port = port
			blobs, err := drv.ExportDiagnosticLogs(context.Background(), ip, nil)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err=%v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ExportDiagnosticLogs: %v", err)
			}
			if len(blobs) != 1 || blobs[0].Name != "whatsminer-download" || !bytes.Equal(blobs[0].Data, payload) {
				t.Fatalf("unexpected blobs: len=%d name=%q payloadLen=%d want=%d", len(blobs), blobs[0].Name, len(blobs[0].Data), len(payload))
			}
		})
	}
}

func TestExtractFirstJSONObject_AndWhatsMinerHeaderDecode(t *testing.T) {
	body := []byte(" \n{\"STATUS\":\"S\",\"Msg\":{\"note\":\"brace } in string\"}}\x1f\x8bBINARY")
	h, rest, ok, err := extractFirstJSONObject(body)
	if err != nil || !ok || !strings.HasPrefix(string(h), "{\"STATUS\"") || !bytes.Equal(rest, []byte("\x1f\x8bBINARY")) {
		t.Fatalf("extract header=%q rest=%x ok=%v err=%v", h, rest, ok, err)
	}
	if _, _, _, err := extractFirstJSONObject([]byte("NOT JSON")); err == nil {
		t.Fatal("expected non-object header error")
	}
}
