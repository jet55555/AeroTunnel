package miner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

const defaultCGMinerPort = 4028

// CGMinerClient talks to TCP 4028 JSON-RPC APIs used by Antminer, WhatsMiner, Avalon and generic CGMiner forks.
type CGMinerClient struct {
	Port    int
	Timeout time.Duration
}

func NewCGMinerClient(timeout time.Duration) *CGMinerClient {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &CGMinerClient{Port: defaultCGMinerPort, Timeout: timeout}
}

// SendRaw sends an arbitrary payload over TCP 4028 and returns the sanitized raw response bytes.
func (c *CGMinerClient) SendRaw(ctx context.Context, ip string, payload []byte) ([]byte, error) {
	port := c.Port
	if port <= 0 {
		port = defaultCGMinerPort
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}

	dialer := &net.Dialer{Timeout: timeout}
	addr := net.JoinHostPort(ip, strconv.Itoa(port))
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	if _, err := conn.Write(payload); err != nil {
		return nil, err
	}

	// Cap read size at 512 KB to protect low-memory routers from rogue devices.
	raw, err := io.ReadAll(io.LimitReader(conn, 512*1024))
	if err != nil && len(raw) == 0 {
		return nil, err
	}
	return sanitizeCGMinerJSON(raw), nil
}

// Command sends a CGMiner JSON command {"command": cmd, "parameter": param} and decodes the map response.
func (c *CGMinerClient) Command(ctx context.Context, ip, cmd, param string) (map[string]any, []byte, error) {
	reqObj := map[string]string{"command": cmd}
	if param != "" {
		reqObj["parameter"] = param
	}
	reqBytes, _ := json.Marshal(reqObj)
	raw, err := c.SendRaw(ctx, ip, reqBytes)
	if err != nil {
		return nil, nil, err
	}
	if len(raw) == 0 {
		return nil, raw, errors.New("4028 端口返回空响应")
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, raw, fmt.Errorf("解析 4028 JSON 失败: %w", err)
	}
	return parsed, raw, nil
}

// sanitizeCGMinerJSON cleans trailing NUL bytes, control chars, and common malformed "}{" joins from ASIC firmware.
func sanitizeCGMinerJSON(raw []byte) []byte {
	trimmed := bytes.TrimRight(raw, "\x00\r\n\t ")
	trimmed = bytes.TrimLeft(trimmed, "\x00\r\n\t ")
	if len(trimmed) == 0 {
		return nil
	}
	// Some older Antminer/BMMiner builds concatenate two JSON objects like `}{"STATS":...`
	trimmed = bytes.ReplaceAll(trimmed, []byte("}{"), []byte("},{"))
	// Strip stray interior NUL bytes.
	trimmed = bytes.ReplaceAll(trimmed, []byte{0}, nil)
	return trimmed
}

// JSON helpers for loosely typed CGMiner responses.
func jsonMapSlice(m map[string]any, key string) []map[string]any {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, item := range arr {
		if mm, ok := item.(map[string]any); ok {
			out = append(out, mm)
		}
	}
	return out
}

func jsonFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case float64:
			return t
		case int:
			return float64(t)
		case int64:
			return float64(t)
		case string:
			s := strings.TrimSpace(t)
			if s == "" {
				continue
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return f
			}
		}
	}
	return 0
}

func jsonInt64(m map[string]any, keys ...string) int64 {
	return int64(jsonFloat(m, keys...))
}

func jsonStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch t := v.(type) {
		case string:
			if s := strings.TrimSpace(t); s != "" {
				return s
			}
		case float64:
			return strconv.FormatFloat(t, 'f', -1, 64)
		}
	}
	return ""
}

func parseCGPools(resp map[string]any) ([]PoolEntry, int64, int64) {
	items := jsonMapSlice(resp, "POOLS")
	pools := make([]PoolEntry, 0, len(items))
	var acc, rej int64
	for _, p := range items {
		a := jsonInt64(p, "Accepted")
		r := jsonInt64(p, "Rejected")
		acc += a
		rej += r
		pools = append(pools, PoolEntry{
			URL:      jsonStr(p, "URL"),
			User:     jsonStr(p, "User"),
			Status:   jsonStr(p, "Status"),
			Accepted: a,
			Rejected: r,
		})
	}
	return pools, acc, rej
}

// GenericCGMinerDriver provides read-only fallback telemetry for any miner exposing TCP 4028.
type GenericCGMinerDriver struct {
	cg *CGMinerClient
}

func NewGenericCGMinerDriver(timeout time.Duration) *GenericCGMinerDriver {
	return &GenericCGMinerDriver{cg: NewCGMinerClient(timeout)}
}

func (d *GenericCGMinerDriver) Brand() string { return BrandGeneric }

func (d *GenericCGMinerDriver) Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error) {
	snap, err := d.FetchStats(ctx, ip, creds)
	if err != nil {
		return false, nil, err
	}
	return true, snap, nil
}

func (d *GenericCGMinerDriver) FetchStats(ctx context.Context, ip string, _ []Credential) (*MinerSnapshot, error) {
	sumResp, _, err := d.cg.Command(ctx, ip, "summary", "")
	if err != nil {
		return nil, err
	}
	snap := &MinerSnapshot{
		IP:          ip,
		Brand:       BrandGeneric,
		Status:      StatusOnline,
		PowerMode:   PowerNormal,
		CanWrite:    false,
		UpdatedAtTs: time.Now().UnixMilli(),
	}

	if verResp, _, err := d.cg.Command(ctx, ip, "version", ""); err == nil {
		if vers := jsonMapSlice(verResp, "VERSION"); len(vers) > 0 {
			v := vers[0]
			snap.Model = jsonStr(v, "Type", "Miner", "Description")
			snap.Firmware = jsonStr(v, "CGMiner", "BMMiner", "API", "CompileTime")
		}
	}

	if sums := jsonMapSlice(sumResp, "SUMMARY"); len(sums) > 0 {
		s := sums[0]
		rtGHS := jsonFloat(s, "GHS 5s", "GHS rt", "RT")
		avgGHS := jsonFloat(s, "GHS av", "AV")
		if rtGHS == 0 && avgGHS == 0 {
			rtMHS := jsonFloat(s, "MHS 5s", "MHS rt")
			avgMHS := jsonFloat(s, "MHS av")
			rtGHS = rtMHS / 1000.0
			avgGHS = avgMHS / 1000.0
		}
		if rtGHS == 0 {
			rtGHS = avgGHS
		}
		snap.HashrateGHS = rtGHS
		snap.HashrateRT, snap.HashUnit = FormatHashrateFromGHS(rtGHS)
		if snap.HashUnit == "TH/s" {
			snap.HashrateAvg = avgGHS / 1000.0
		} else if snap.HashUnit == "MH/s" {
			snap.HashrateAvg = avgGHS * 1000.0
		} else {
			snap.HashrateAvg = avgGHS
		}
		snap.UptimeSec = jsonInt64(s, "Elapsed")
		snap.Accepted = jsonInt64(s, "Accepted")
		snap.Rejected = jsonInt64(s, "Rejected")
		if snap.Accepted+snap.Rejected > 0 {
			snap.RejectRate = float64(snap.Rejected) * 100.0 / float64(snap.Accepted+snap.Rejected)
		}
	}

	if poolResp, _, err := d.cg.Command(ctx, ip, "pools", ""); err == nil {
		pools, acc, rej := parseCGPools(poolResp)
		markPoolsKnown(snap)
		snap.Pools = pools
		if snap.Accepted == 0 && acc > 0 {
			snap.Accepted = acc
			snap.Rejected = rej
			if acc+rej > 0 {
				snap.RejectRate = float64(rej) * 100.0 / float64(acc+rej)
			}
		}
	}

	if snap.Model == "" {
		snap.Model = "CGMiner 兼容矿机"
	}
	return snap, nil
}

func (d *GenericCGMinerDriver) SetPools(context.Context, string, []PoolEntry, []Credential) error {
	return errors.New("通用只读驱动暂不支持修改矿池，请导出诊断包反馈适配该机型")
}

func (d *GenericCGMinerDriver) Reboot(context.Context, string, []Credential) error {
	return errors.New("通用只读驱动暂不支持远程重启，请导出诊断包反馈适配该机型")
}

func (d *GenericCGMinerDriver) Blink(context.Context, string, bool, []Credential) error {
	return errors.New("通用只读驱动暂不支持定位点灯")
}

func (d *GenericCGMinerDriver) SetPowerMode(context.Context, string, string, []Credential) error {
	return errors.New("通用只读驱动暂不支持切换功耗模式")
}
