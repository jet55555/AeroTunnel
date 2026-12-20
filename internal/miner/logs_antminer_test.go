package miner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAntminerDriver_ExportDiagnosticLogs(t *testing.T) {
	const realm = "antMiner Configuration"
	const nonce = "logdownloadnonce"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifyDigestAuth(r, realm, nonce, "root", "root") {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s"`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/cgi-bin/log.cgi":
			_, _ = w.Write([]byte("[INFO] antminer current log\n"))
		case "/cgi-bin/hlog.cgi":
			_, _ = w.Write([]byte("[INFO] antminer historical log\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	port, _ := strconv.Atoi(u.Port())
	drv := NewAntminerDriver(2 * time.Second)
	drv.httpPort = port
	blobs, err := drv.ExportDiagnosticLogs(context.Background(), "127.0.0.1", nil)
	if err != nil {
		t.Fatalf("ExportDiagnosticLogs: %v", err)
	}
	if len(blobs) != 2 || blobs[0].Name != "antminer-current.log" || !strings.Contains(string(blobs[0].Data), "current log") ||
		blobs[1].Name != "antminer-history.log" || !strings.Contains(string(blobs[1].Data), "historical log") {
		t.Fatalf("unexpected antminer log blobs: %+v", blobs)
	}
}
