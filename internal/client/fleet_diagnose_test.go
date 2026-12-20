package client

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFleetDiagnoseEndpoint_ZipWithSymptomAndLegacyJSON(t *testing.T) {
	wc := newFleetNetworkTestConsole(t, "")
	symptom := "算力掉零，请分析电源与调频日志"

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/fleet/diagnose?ip=127.0.0.1&symptom="+url.QueryEscape(symptom), nil)
	wc.route(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnose status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("Content-Type=%q, want application/zip", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, ".zip") {
		t.Fatalf("Content-Disposition=%q, want .zip attachment", cd)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("download is not valid ZIP: %v", err)
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open ZIP member %q: %v", f.Name, err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[f.Name] = b
	}
	readme, ok := files["README-AI.md"]
	if !ok || !strings.Contains(string(readme), symptom) || !strings.Contains(string(readme), "miner.log") {
		t.Fatalf("README-AI.md missing symptom/log guide: %s", readme)
	}
	reportBytes, ok := files["report.json"]
	if !ok {
		t.Fatal("report.json missing")
	}
	var report map[string]any
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatalf("report.json invalid: %v", err)
	}
	if report["schema_version"] != "aerotunnel-diagnose-v2" || report["symptom"] != symptom {
		t.Fatalf("report metadata wrong: %+v", report)
	}
	if _, ok := report["tcp_4028"]; !ok {
		t.Fatalf("report missing live tcp_4028 section: %+v", report)
	}

	// Existing JSON mode remains available for scripts and backwards compatibility.
	recJSON := httptest.NewRecorder()
	wc.route(recJSON, httptest.NewRequest(http.MethodGet, "/api/fleet/diagnose?format=json&ip=127.0.0.1", nil))
	if recJSON.Code != http.StatusOK || !strings.HasPrefix(recJSON.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("json mode status=%d ct=%q", recJSON.Code, recJSON.Header().Get("Content-Type"))
	}
	var plain map[string]any
	if err := json.Unmarshal(recJSON.Body.Bytes(), &plain); err != nil || plain["ip"] != "127.0.0.1" {
		t.Fatalf("json mode invalid: err=%v body=%s", err, recJSON.Body.String())
	}

	recMissing := httptest.NewRecorder()
	wc.route(recMissing, httptest.NewRequest(http.MethodGet, "/api/fleet/diagnose", nil))
	if recMissing.Code != http.StatusBadRequest {
		t.Fatalf("missing ip status=%d body=%s", recMissing.Code, recMissing.Body.String())
	}
}
