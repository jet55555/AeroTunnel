package miner

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"
)

type fakeDiagnosticDriver struct {
	*fakeNetworkDriver
	blobs []DiagnosticLogBlob
	err   error
}

func (f *fakeDiagnosticDriver) ExportDiagnosticLogs(context.Context, string, []Credential) ([]DiagnosticLogBlob, error) {
	return f.blobs, f.err
}

func makeTarGzLogs(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		data := []byte(files[name])
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data))}); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func makeZipLogs(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, text := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := io.WriteString(w, text); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestSanitizeDiagnosticLogText(t *testing.T) {
	raw := []byte("worker=wallet.rig45 connected\npassword=hunter2\nadmin_token: \"abc123\"\n" +
		`{"secret":"s3cr3t","passwd":"p@ss"}` + "\n" +
		"Authorization: Bearer eyJ.ticket.value\nCookie: sysauth=deadbeef; other=z\n" +
		"pool=stratum+tcp://account:urlsecret@pool.example:3333\n")
	got := string(sanitizeDiagnosticLogText(raw))
	for _, leaked := range []string{"hunter2", "abc123", "s3cr3t", "p@ss", "eyJ.ticket.value", "deadbeef", "urlsecret"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("secret %q leaked in sanitized log: %s", leaked, got)
		}
	}
	for _, want := range []string{"wallet.rig45", "***REDACTED***", "account:***@pool.example:3333"} {
		if !strings.Contains(got, want) {
			t.Fatalf("sanitized log missing %q: %s", want, got)
		}
	}
}

func TestBuildDiagnosticBundle_WhatsMinerLogsAIAndRedaction(t *testing.T) {
	const ip = "127.0.0.1"
	logs := makeTarGzLogs(t, map[string]string{
		"system.log":      "[INFO] boot ok\nadmin_password=topsecret\n",
		"miner.log":       "[INFO] pool connected; user wallet.rig45\n[ERROR] hashboard 2 lost: token=leakme\n",
		"power.log":       "[INFO] power stable 3250W\n[WARN] psu_temp high\n",
		"upfreq_test.log": "[INFO] upfreq complete\n",
		"api.log":         "[INFO] get_version\nAuthorization: Bearer super-secret-ticket\n",
	})
	drv := &fakeDiagnosticDriver{
		fakeNetworkDriver: &fakeNetworkDriver{brand: BrandWhatsMiner, caps: NetworkCapabilitiesForBrand(BrandWhatsMiner)},
		blobs:             []DiagnosticLogBlob{{Name: "whatsminer-download", Data: logs}},
	}
	m := &Manager{
		cfg:    NormalizeFleetConfig(FleetConfig{Enabled: false}),
		logger: noopLogger{},
		miners: map[string]MinerSnapshot{ip: {
			IP: ip, Brand: BrandWhatsMiner, Status: StatusError,
			Pools: []PoolEntry{{URL: "stratum+tcp://pool:3333", User: "wallet.rig45", Pass: "poolsecret"}},
		}},
		driverMap: map[string]Driver{BrandWhatsMiner: drv},
	}
	symptom := "算力掉零，今天重启过 2 次"
	data, err := m.BuildDiagnosticBundle(context.Background(), ip, symptom, "1.3.0")
	if err != nil {
		t.Fatalf("BuildDiagnosticBundle: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("bundle is not valid zip: %v", err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open bundle member %s: %v", f.Name, err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = b
	}
	readme, ok := files["README-AI.md"]
	if !ok || !strings.Contains(string(readme), symptom) || !strings.Contains(string(readme), "1.3.0") {
		t.Fatalf("README-AI missing header context: %s", readme)
	}
	for _, role := range []string{"system.log", "miner.log", "power.log", "upfreq_test.log", "api.log"} {
		if !strings.Contains(string(readme), role) {
			t.Fatalf("README-AI missing log role %s", role)
		}
	}
	reportBytes, ok := files["report.json"]
	if !ok {
		t.Fatal("bundle missing report.json")
	}
	var report map[string]any
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatalf("report.json invalid: %v", err)
	}
	if report["schema_version"] != "aerotunnel-diagnose-v2" || report["client_version"] != "1.3.0" || report["symptom"] != symptom {
		t.Fatalf("report metadata wrong: schema=%v client=%v symptom=%v", report["schema_version"], report["client_version"], report["symptom"])
	}
	faultAnalysis, ok := report["fault_analysis"].(map[string]any)
	if !ok || faultAnalysis["schema_version"] != "aerotunnel-fault-v1" || faultAnalysis["catalog_version"] == "" {
		t.Fatalf("bundle missing versioned structured fault analysis: %+v", report["fault_analysis"])
	}
	if _, ok := faultAnalysis["findings"].([]any); !ok {
		t.Fatalf("fault_analysis.findings should be an array: %+v", faultAnalysis)
	}
	if !strings.Contains(string(readme), "fault_analysis") || !strings.Contains(string(readme), "不能当作确诊") {
		t.Fatalf("README-AI missing structured fault guidance: %s", readme)
	}
	logExport, _ := report["log_export"].(map[string]any)
	if logExport == nil || logExport["exported"] != true {
		t.Fatalf("log_export status wrong: %+v", logExport)
	}
	exportedFiles, _ := logExport["files"].([]any)
	if len(exportedFiles) != 5 {
		t.Fatalf("log_export files=%d, want 5: %+v", len(exportedFiles), logExport)
	}
	allBundle := string(readme) + string(reportBytes)
	for name, b := range files {
		allBundle += string(b)
		if strings.HasPrefix(name, "logs/whatsminer/") {
			if strings.Count(name, "/") != 2 {
				t.Fatalf("unexpected nested path %q", name)
			}
			if len(b) == 0 {
				t.Fatalf("empty exported log %q", name)
			}
		}
	}
	for _, leaked := range []string{"topsecret", "leakme", "super-secret-ticket", "poolsecret"} {
		if strings.Contains(allBundle, leaked) {
			t.Fatalf("secret %q leaked in diagnostic ZIP", leaked)
		}
	}
	minerLog := string(files["logs/whatsminer/miner.log"])
	if !strings.Contains(minerLog, "wallet.rig45") || !strings.Contains(minerLog, "***REDACTED***") {
		t.Fatalf("miner.log not preserved/redacted as expected: %s", minerLog)
	}
	known, _ := report["known_record"].(map[string]any)
	pools, _ := known["pools"].([]any)
	if len(pools) != 1 || pools[0].(map[string]any)["pass"] != "***" {
		t.Fatalf("known_record pool password not redacted: %+v", pools)
	}
}

func TestBuildDiagnosticBundle_LogFailureStillDeliversStatusReport(t *testing.T) {
	drv := &fakeDiagnosticDriver{
		fakeNetworkDriver: &fakeNetworkDriver{brand: BrandAntminer, caps: NetworkCapabilitiesForBrand(BrandAntminer)},
		err:               errors.New("蚂蚁日志读取失败: HTTP 404"),
	}
	m := &Manager{
		cfg:       NormalizeFleetConfig(FleetConfig{Enabled: false}),
		logger:    noopLogger{},
		miners:    map[string]MinerSnapshot{"127.0.0.1": {IP: "127.0.0.1", Brand: BrandAntminer}},
		driverMap: map[string]Driver{BrandAntminer: drv},
	}
	data, err := m.BuildDiagnosticBundle(context.Background(), "127.0.0.1", "", "1.3.0")
	if err != nil {
		t.Fatalf("log failure must not fail bundle: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("invalid zip: %v", err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["README-AI.md"] || !names["report.json"] {
		t.Fatalf("bundle missing core files: %v", names)
	}
	for n := range names {
		if strings.HasPrefix(n, "logs/") {
			t.Fatalf("unexpected log file despite export failure: %s", n)
		}
	}
}

func TestUnpackDiagnosticLogBlob_FormatsAndBinaryGuard(t *testing.T) {
	zipData := makeZipLogs(t, map[string]string{"nested/system.log": "ok zip log\n", "bin.dat": "\x00\x01\x02binary"})
	entries, notes := unpackDiagnosticLogBlob(DiagnosticLogBlob{Name: "archive.zip", Data: zipData})
	if len(entries) != 2 || notes != nil {
		t.Fatalf("zip entries=%d notes=%v", len(entries), notes)
	}
	foundSystem := false
	for _, e := range entries {
		if strings.Contains(e.Name, "/") {
			t.Fatalf("zip member name not flattened: %q", e.Name)
		}
		if e.Name == "system.log" && strings.Contains(string(e.Data), "ok zip log") {
			foundSystem = true
		}
	}
	if !foundSystem {
		t.Fatalf("zip system.log missing/unexpected: %+v", entries)
	}
	plain, notes := unpackDiagnosticLogBlob(DiagnosticLogBlob{Name: "antminer-current.log", Data: []byte("plain antminer log\n")})
	if len(plain) != 1 || notes != nil || plain[0].Name != "antminer-current.log" {
		t.Fatalf("plain log unpack wrong: %+v notes=%v", plain, notes)
	}
	if entries, notes := unpackDiagnosticLogBlob(DiagnosticLogBlob{Name: "unknown.bin", Data: []byte{0, 1, 2, 3, 4}}); len(entries) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "已跳过") {
		t.Fatalf("binary guard failed: entries=%+v notes=%v", entries, notes)
	}
}
