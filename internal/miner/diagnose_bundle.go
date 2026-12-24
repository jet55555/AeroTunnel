package miner

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"time"
)

const (
	maxDiagnosticExtractTotal = 64 << 20
	maxDiagnosticExtractFile  = 32 << 20
	maxDiagnosticExtractItems = 64
)

// DiagnosticLogBlob is one raw log artifact returned by a brand driver before
// Manager unpacks and redacts it.
type DiagnosticLogBlob struct {
	Name string
	Data []byte
}

// DiagnosticLogExporter is implemented by drivers able to retrieve firmware
// logs. Brands without a documented log API simply omit it.
type DiagnosticLogExporter interface {
	ExportDiagnosticLogs(ctx context.Context, ip string, creds []Credential) ([]DiagnosticLogBlob, error)
}

type diagnosticLogEntry struct {
	Path          string `json:"path"`
	Bytes         int    `json:"bytes"`
	OriginalBytes int64  `json:"original_bytes,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
}

type diagnosticLogManifest struct {
	Brand    string               `json:"brand,omitempty"`
	Exported bool                 `json:"exported"`
	Files    []diagnosticLogEntry `json:"files"`
	Errors   []string             `json:"errors,omitempty"`
	Notes    []string             `json:"notes,omitempty"`
}

type diagnosticLogFile struct {
	Path  string
	Data  []byte
	Entry diagnosticLogEntry
}

type rawLogEntry struct {
	Name          string
	Data          []byte
	OriginalBytes int64
	Truncated     bool
}

// BuildDiagnosticBundle creates a ZIP intended for AI/human fault analysis:
// README-AI.md + report.json with live state and a sanitized log folder.
// Log collection is best-effort; failures are returned inside the manifest so
// an offline/log-less miner still yields a useful status report.
func (m *Manager) BuildDiagnosticBundle(ctx context.Context, ip, symptom, clientVersion string) ([]byte, error) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return nil, errors.New("缺少矿机 IP")
	}
	symptom = limitText(strings.TrimSpace(symptom), 500)
	report := m.DiagnoseMiner(ctx, ip)
	report["schema_version"] = "aerotunnel-diagnose-v2"
	report["symptom"] = symptom
	report["client_version"] = clientVersion
	if fr, ok := m.FaultReport(ip); ok {
		// Structured local rules are advisory clues. Keep the versioned schema
		// in the bundle so human/AI analysis can compare its reasoning with raw
		// telemetry and logs instead of treating it as a confirmed diagnosis.
		report["fault_analysis"] = fr
	}

	files, manifest := m.collectDiagnosticLogs(ctx, ip)
	report["log_export"] = manifest
	reportJSON, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("生成诊断报告失败: %w", err)
	}
	readme := buildDiagnosticReadme(ip, symptom, clientVersion, manifest)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeZip := func(name string, data []byte) error {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.Modified = time.Now()
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	if err := writeZip("README-AI.md", []byte(readme)); err != nil {
		return nil, err
	}
	if err := writeZip("report.json", reportJSON); err != nil {
		return nil, err
	}
	for _, f := range files {
		if err := writeZip(f.Path, f.Data); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func limitText(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func (m *Manager) collectDiagnosticLogs(ctx context.Context, ip string) ([]diagnosticLogFile, diagnosticLogManifest) {
	manifest := diagnosticLogManifest{Files: make([]diagnosticLogEntry, 0)}
	m.mu.RLock()
	snap, known := m.miners[ip]
	drv := m.driverMap[snap.Brand]
	creds := append([]Credential(nil), m.cfg.Credentials...)
	m.mu.RUnlock()
	manifest.Brand = snap.Brand
	if !known {
		manifest.Notes = append(manifest.Notes, "该 IP 尚未在台账中，无法确定品牌/驱动，仅导出探测状态。")
		return nil, manifest
	}
	exporter, ok := drv.(DiagnosticLogExporter)
	if !ok {
		label := BrandLabel(snap.Brand)
		if snap.Brand == "" {
			label = "该品牌"
		}
		manifest.Notes = append(manifest.Notes, label+" 当前没有可靠的远程日志读取接口，仅导出状态与探测响应。")
		return nil, manifest
	}
	blobs, err := exporter.ExportDiagnosticLogs(ctx, ip, creds)
	if err != nil {
		manifest.Errors = append(manifest.Errors, err.Error())
		return nil, manifest
	}
	var all []diagnosticLogFile
	total := 0
	for _, blob := range blobs {
		entries, notes := unpackDiagnosticLogBlob(blob)
		manifest.Notes = append(manifest.Notes, notes...)
		for _, e := range entries {
			if total+len(e.Data) > maxDiagnosticExtractTotal {
				manifest.Notes = append(manifest.Notes, fmt.Sprintf("解包总大小超过 %d MiB，后续日志已跳过。", maxDiagnosticExtractTotal>>20))
				break
			}
			if !isProbablyTextLog(e.Data) {
				sum := sha256.Sum256(e.Data)
				manifest.Notes = append(manifest.Notes, fmt.Sprintf("跳过非文本日志 %q（%d 字节，sha256=%s），不将无法脱敏的二进制内容带入诊断包。", e.Name, len(e.Data), hex.EncodeToString(sum[:])))
				continue
			}
			sanitized := sanitizeDiagnosticLogText(e.Data)
			rel := "logs/" + safeLogBrand(snap.Brand) + "/" + uniqueLogFilename(e.Name, all)
			entry := diagnosticLogEntry{
				Path:          rel,
				Bytes:         len(sanitized),
				OriginalBytes: e.OriginalBytes,
				Truncated:     e.Truncated,
			}
			all = append(all, diagnosticLogFile{Path: rel, Data: sanitized, Entry: entry})
			manifest.Files = append(manifest.Files, entry)
			total += len(sanitized)
		}
	}
	manifest.Exported = len(all) > 0
	if !manifest.Exported && len(manifest.Errors) == 0 {
		manifest.Errors = append(manifest.Errors, "设备返回了日志流，但未能识别出可脱敏的文本日志文件")
	}
	return all, manifest
}

func safeLogBrand(brand string) string {
	switch brand {
	case BrandAntminer, BrandWhatsMiner, BrandAvalon:
		return brand
	default:
		return "unknown"
	}
}

func safeLogBaseName(name string) string {
	n := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	n = path.Base(n)
	n = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == ':' || r == '"' || r == '*' || r == '?' || r == '<' || r == '>' || r == '|' {
			return '_'
		}
		return r
	}, n)
	n = strings.TrimSpace(n)
	if n == "" || n == "." || n == ".." || n == "/" {
		return "unnamed.log"
	}
	return n
}

func uniqueLogFilename(name string, existing []diagnosticLogFile) string {
	base := safeLogBaseName(name)
	if base == "" || base == "." || base == ".." || base == "/" {
		base = "unnamed.log"
	}
	candidate := base
	for i := 2; ; i++ {
		used := false
		for _, f := range existing {
			if path.Base(f.Path) == candidate {
				used = true
				break
			}
		}
		if !used {
			return candidate
		}
		ext := path.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		candidate = fmt.Sprintf("%s-%d%s", stem, i, ext)
	}
}

func unpackDiagnosticLogBlob(blob DiagnosticLogBlob) ([]rawLogEntry, []string) {
	data := blob.Data
	if len(data) == 0 {
		return nil, []string{blob.Name + " 内容为空"}
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, []string{fmt.Sprintf("%s gzip 解压失败: %v", blob.Name, err)}
		}
		defer gz.Close()
		entries, notes, ok := readTarLogEntries(gz)
		if ok && len(entries) > 0 {
			return entries, notes
		}
		// Some firmware may gzip a single text file instead of a tar archive.
		if err := gz.Reset(bytes.NewReader(data)); err == nil {
			if raw, rerr := io.ReadAll(io.LimitReader(gz, maxDiagnosticExtractFile+1)); rerr == nil && len(raw) > 0 {
				trunc := false
				orig := int64(len(raw))
				if len(raw) > maxDiagnosticExtractFile {
					raw = raw[:maxDiagnosticExtractFile]
					trunc = true
				}
				return []rawLogEntry{{Name: "whatsminer-download.log", Data: raw, OriginalBytes: orig, Truncated: trunc}}, notes
			}
		}
		return nil, append(notes, fmt.Sprintf("%s 不是可识别的 gzip/tar 日志包", blob.Name))
	}
	if len(data) >= 4 && data[0] == 'P' && data[1] == 'K' && data[2] == 3 && data[3] == 4 {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, []string{fmt.Sprintf("%s zip 解包失败: %v", blob.Name, err)}
		}
		return readZipLogEntries(zr, blob.Name)
	}
	if len(data) > 262 && bytes.Equal(data[257:262], []byte("ustar")) {
		entries, notes, ok := readTarLogEntries(bytes.NewReader(data))
		if ok {
			return entries, notes
		}
		return nil, append(notes, fmt.Sprintf("%s tar 解包失败", blob.Name))
	}
	if isProbablyTextLog(data) {
		name := safeLogBaseName(blob.Name)
		if !strings.Contains(path.Base(name), ".") {
			name += ".log"
		}
		return []rawLogEntry{{Name: name, Data: data, OriginalBytes: int64(len(data))}}, nil
	}
	sum := sha256.Sum256(data)
	return nil, []string{fmt.Sprintf("%s 是未识别的二进制格式（%d 字节，sha256=%s），已跳过以避免输出未脱敏内容。", blob.Name, len(data), hex.EncodeToString(sum[:]))}
}

func readTarLogEntries(r io.Reader) ([]rawLogEntry, []string, bool) {
	tr := tar.NewReader(r)
	entries := make([]rawLogEntry, 0)
	notes := make([]string, 0)
	total := 0
	count := 0
	sawTarHeader := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return entries, notes, sawTarHeader || len(entries) > 0
		}
		if err != nil {
			return entries, notes, sawTarHeader
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		sawTarHeader = true
		count++
		if count > maxDiagnosticExtractItems {
			notes = append(notes, fmt.Sprintf("日志归档文件数超过 %d，仅保留前 %d 个。", maxDiagnosticExtractItems, maxDiagnosticExtractItems))
			break
		}
		limit := maxDiagnosticExtractFile
		if total >= maxDiagnosticExtractTotal {
			notes = append(notes, "日志解包总大小达到上限，后续归档成员已跳过。")
			break
		}
		if rem := maxDiagnosticExtractTotal - total; rem < limit {
			limit = rem
		}
		data, rerr := io.ReadAll(io.LimitReader(tr, int64(limit)+1))
		if rerr != nil {
			notes = append(notes, fmt.Sprintf("读取归档成员 %q 失败: %v", hdr.Name, rerr))
			continue
		}
		truncated := false
		orig := hdr.Size
		if orig <= 0 {
			orig = int64(len(data))
		}
		if len(data) > limit {
			data = data[:limit]
			truncated = true
			notes = append(notes, fmt.Sprintf("日志 %q 超过单文件安全上限，已截断。", hdr.Name))
		}
		if len(data) == 0 {
			continue
		}
		total += len(data)
		entries = append(entries, rawLogEntry{Name: safeLogBaseName(hdr.Name), Data: data, OriginalBytes: orig, Truncated: truncated})
	}
	return entries, notes, sawTarHeader
}

func readZipLogEntries(zr *zip.Reader, blobName string) ([]rawLogEntry, []string) {
	entries := make([]rawLogEntry, 0)
	var notes []string
	total := 0
	count := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		count++
		if count > maxDiagnosticExtractItems {
			notes = append(notes, fmt.Sprintf("%s 成员数超过 %d，仅保留前 %d 个。", blobName, maxDiagnosticExtractItems, maxDiagnosticExtractItems))
			break
		}
		if total >= maxDiagnosticExtractTotal {
			notes = append(notes, "日志解包总大小达到上限，后续归档成员已跳过。")
			break
		}
		limit := maxDiagnosticExtractFile
		if rem := maxDiagnosticExtractTotal - total; rem < limit {
			limit = rem
		}
		rc, err := f.Open()
		if err != nil {
			notes = append(notes, fmt.Sprintf("打开归档成员 %q 失败: %v", f.Name, err))
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, int64(limit)+1))
		_ = rc.Close()
		if rerr != nil {
			notes = append(notes, fmt.Sprintf("读取归档成员 %q 失败: %v", f.Name, rerr))
			continue
		}
		truncated := false
		orig := int64(f.UncompressedSize64)
		if orig <= 0 {
			orig = int64(len(data))
		}
		if len(data) > limit {
			data = data[:limit]
			truncated = true
			notes = append(notes, fmt.Sprintf("日志 %q 超过单文件安全上限，已截断。", f.Name))
		}
		if len(data) == 0 {
			continue
		}
		total += len(data)
		entries = append(entries, rawLogEntry{Name: safeLogBaseName(f.Name), Data: data, OriginalBytes: orig, Truncated: truncated})
	}
	return entries, notes
}

func isProbablyTextLog(data []byte) bool {
	if len(data) == 0 {
		return true
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	printable := 0
	for _, b := range sample {
		if b == '\n' || b == '\r' || b == '\t' || b >= 0x20 {
			printable++
		}
	}
	return printable*100 >= len(sample)*85
}

var (
	reLogAuthorization = regexp.MustCompile(`(?i)(\bauthorization\s*[:=]\s*)(?:(?:bearer|basic)\s+)?[^\s,;]+`)
	reLogCookie        = regexp.MustCompile(`(?i)(\bcookie\s*[:=]\s*)[^\r\n]+`)
	reLogSecretKV      = regexp.MustCompile(`(?i)\b([a-z0-9_-]*(?:password|passwd|pass|pwd|secret|token|api[_-]?key|access[_-]?key|psk))\b(["']?)(\s*[:=]\s*)(\"[^\"]*\"|'[^']*'|[^\s,;]+)`)
	reLogURLPassword   = regexp.MustCompile(`(://[^/\s:@]+:)[^@\s/]+@`)
)

// sanitizeDiagnosticLogText applies best-effort redaction to plain-text logs
// before they leave the client. Common secret assignments, HTTP auth/cookie
// headers and embedded URL passwords are replaced. Worker/wallet names remain
// visible because they are needed for pool/fault correlation.
func sanitizeDiagnosticLogText(data []byte) []byte {
	out := reLogAuthorization.ReplaceAll(data, []byte(`${1}***REDACTED***`))
	out = reLogCookie.ReplaceAll(out, []byte(`${1}***REDACTED***`))
	out = reLogSecretKV.ReplaceAll(out, []byte(`${1}${2}${3}***REDACTED***`))
	out = reLogURLPassword.ReplaceAll(out, []byte(`${1}***@`))
	return out
}

func buildDiagnosticReadme(ip, symptom, clientVersion string, manifest diagnosticLogManifest) string {
	var b strings.Builder
	b.WriteString("# AeroTunnel 矿机故障诊断包（供 AI / 技术支持分析）\n\n")
	b.WriteString("## 基本信息\n")
	fmt.Fprintf(&b, "- 矿机 IP：`%s`\n", ip)
	fmt.Fprintf(&b, "- 客户端版本：`%s`\n", clientVersion)
	fmt.Fprintf(&b, "- 导出时间：`%s`\n", time.Now().Format(time.RFC3339))
	if symptom == "" {
		b.WriteString("- 故障描述：未填写（请根据状态与日志自行归纳最可能故障）\n")
	} else {
		fmt.Fprintf(&b, "- 故障描述（用户填写）：%s\n", symptom)
	}
	b.WriteString("\n## 包内文件\n")
	b.WriteString("- `report.json`：结构化诊断主报告。先看 `fault_analysis`（客户端本地可能故障线索：确认现象/可能原因/建议排查，仅作参考）与 `known_record`（最近一次快照/网络/功耗/矿池），再看 `tcp_4028`、`http_samples`、`log_export`。\n")
	if manifest.Exported {
		b.WriteString("- `logs/`：已脱敏的矿机日志：\n")
		for _, f := range manifest.Files {
			extra := ""
			if f.Truncated {
				extra = "（已截断）"
			}
			fmt.Fprintf(&b, "  - `%s`：%d 字节%s\n", f.Path, f.Bytes, extra)
		}
	} else {
		b.WriteString("- 本包未包含矿机日志，原因见下方“日志采集结果”。\n")
	}
	if len(manifest.Notes) > 0 {
		b.WriteString("\n## 日志采集结果\n")
		for _, n := range manifest.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}
	if len(manifest.Errors) > 0 {
		b.WriteString("\n## 日志采集错误\n")
		for _, e := range manifest.Errors {
			fmt.Fprintf(&b, "- %s\n", e)
		}
	}
	b.WriteString("\n## 神马官方日志包用途（WhatsMinerTool 导出）\n")
	b.WriteString("- `system.log`：系统启动、服务管理、网络与系统级事件。\n")
	b.WriteString("- `miner.log`：btminer 主日志，含算力/频率、矿池连接、重启和运行异常，是首要排查文件。\n")
	b.WriteString("- `power.log`：电源/功耗、电压电流、PSU 温控与功率保护相关记录。\n")
	b.WriteString("- `upfreq_test.log`：升频/调频测试记录，用于排查掉算力、频率回退或调频失败。\n")
	b.WriteString("- `api.log`：API 请求、权限与 Token 错误，用于排查远程读写/升级/日志下载失败。\n")
	b.WriteString("\n## 给 AI 的分析步骤\n")
	b.WriteString("1. 先读 `report.json` 的 `fault_analysis`（注意 `stale`、规则版本、未知码和仅凭遥测推断的候选，不能当作确诊）、`known_record`、`tcp_4028`（特别是 `status`/`get_error_code`/`get_psu`）和 `log_export`，列出异常证据与缺失项。\n")
	b.WriteString("2. 将矿机日志按时间对齐：优先查看 `miner.log` 最后一段及其之前的首个错误，再与 `system.log`、`power.log`、`upfreq_test.log` 同时段交叉验证。\n")
	b.WriteString("3. 区分算力/矿池问题、供电/温控/散热通道受阻、芯片/算力板、调频失败、未配置矿池、网络或 API 权限问题；如现场已知多数故障为散热板/水路堵塞，也要用温度/流量/同排对比等证据确认，不能只凭单一错误码归因。\n")
	b.WriteString("4. 若日志缺失或被截断，明确说明证据不足，不得臆测已发生过的重启/硬件故障。\n")
	b.WriteString("5. 将原始码、时间线、功耗/温度/频率/有效芯片与 `fault_analysis.findings[].possible_causes/checks` 对照；不要把 `confidence=likely/possible` 或未收录码当作已确认根因。\n")
	b.WriteString("\n> 脱敏说明：诊断包已尽力替换 password/token/secret/PSK/Authorization/Cookie 等敏感值，但矿工名/钱包名会保留以关联矿池；公开分享前仍建议人工复核。\n")
	return b.String()
}
