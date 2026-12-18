package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.9", "1.0.9", 0},
		{"1.0.13", "1.0.12", 1},
		{"v1.0.10", "1.0.9", 1},
		{"1.0.9", "1.1.0", -1},
		{"1.0.9-beta", "1.0.9", 0},
		{"2.0", "1.9.9", 1},
		{"", "1.0.0", -1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestApplyProxyAndDeriveScriptURL(t *testing.T) {
	got, err := ApplyProxy("https://github.com/a/b/releases/latest/download/latest.json", "https://mirror.example.com")
	if err != nil {
		t.Fatalf("ApplyProxy failed: %v", err)
	}
	want := "https://mirror.example.com/https://github.com/a/b/releases/latest/download/latest.json"
	if got != want {
		t.Fatalf("ApplyProxy = %q, want %q", got, want)
	}
	if _, err := ApplyProxy("https://example.com/a", "ftp://bad"); err == nil {
		t.Fatal("expected error for non-http proxy")
	}

	scriptURL := DeriveScriptURL("https://github.com/a/b/releases/latest/download/latest.json", "update.sh")
	wantScript := "https://github.com/a/b/releases/latest/download/update.sh"
	if scriptURL != wantScript {
		t.Fatalf("DeriveScriptURL = %q, want %q", scriptURL, wantScript)
	}
}

func TestBuildCommands(t *testing.T) {
	cli, remote := BuildCommands(RoleServer, "https://github.com/acme/aerotunnel/releases/latest/download/latest.json", "linux")
	if !strings.Contains(cli, "./aerotunnel-server -update") {
		t.Fatalf("unexpected server cli cmd: %q", cli)
	}
	if !strings.Contains(remote, "update.sh") || !strings.Contains(remote, "server") {
		t.Fatalf("unexpected server remote cmd: %q", remote)
	}

	wcli, wremote := BuildCommands(RoleClient, "https://github.com/acme/aerotunnel/releases/latest/download/latest.json", "windows")
	if !strings.Contains(wcli, `.\aerotunnel-client.exe -update`) {
		t.Fatalf("unexpected windows cli cmd: %q", wcli)
	}
	if !strings.Contains(wremote, "update.ps1") || !strings.Contains(wremote, "irm") {
		t.Fatalf("unexpected windows remote cmd: %q", wremote)
	}
}

func makeTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestRunUpdateAndRollbackZip(t *testing.T) {
	oldBin := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("old-server-v1.0.12")...)
	newBin := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("new-server-v1.0.13")...)
	zipBytes := makeTestZip(t, map[string][]byte{
		"AeroTunnel-Server-Linux/aerotunnel-server-linux-amd64": newBin,
		"AeroTunnel-Server-Linux/install-server.sh":             []byte("#!/bin/bash\n"),
	})
	zipHash := sha256Hex(zipBytes)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			m := Manifest{
				Version:     "1.0.13",
				PublishedAt: "2026-12-18T10:00:00Z",
				NotesURL:    srv.URL + "/notes",
				Assets: map[string]Asset{
					"server-linux": {URL: srv.URL + "/server.zip", SHA256: zipHash},
				},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/server.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgSentinel := filepath.Join(dataDir, "server-config.json")
	if err := os.WriteFile(cfgSentinel, []byte(`{"keep":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "aerotunnel-server")
	if err := os.WriteFile(target, oldBin, 0o755); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	res, err := Run(context.Background(), Options{
		Role:           RoleServer,
		CurrentVersion: "1.0.12",
		ManifestURL:    srv.URL + "/latest.json",
		TargetPath:     target,
		GOOS:           "linux",
		GOARCH:         "amd64",
		NoRestart:      true,
		Out:            &logBuf,
	})
	if err != nil {
		t.Fatalf("Run update failed: %v\nlog: %s", err, logBuf.String())
	}
	if !res.Updated || res.TargetVersion != "1.0.13" || res.BackupPath == "" {
		t.Fatalf("unexpected update result: %+v", res)
	}

	gotNew, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(gotNew, newBin) {
		t.Fatalf("target binary not replaced properly: err=%v got=%q", err, gotNew)
	}
	gotBak, err := os.ReadFile(res.BackupPath)
	if err != nil || !bytes.Equal(gotBak, oldBin) {
		t.Fatalf("backup binary mismatch: err=%v got=%q", err, gotBak)
	}
	// Ensure data/ was never modified.
	gotCfg, err := os.ReadFile(cfgSentinel)
	if err != nil || string(gotCfg) != `{"keep":true}` {
		t.Fatalf("data/ was touched: err=%v got=%q", err, gotCfg)
	}

	// Verify idempotency when already at latest version.
	resSame, err := Run(context.Background(), Options{
		Role:           RoleServer,
		CurrentVersion: "1.0.13",
		ManifestURL:    srv.URL + "/latest.json",
		TargetPath:     target,
		GOOS:           "linux",
		GOARCH:         "amd64",
		NoRestart:      true,
		Out:            &logBuf,
	})
	if err != nil || resSame.Updated {
		t.Fatalf("expected no-op on same version, got res=%+v err=%v", resSame, err)
	}

	// Verify rollback restores oldBin cleanly.
	rbRes, err := Rollback(RollbackOptions{
		Role:       RoleServer,
		TargetPath: target,
		NoRestart:  true,
		Out:        &logBuf,
	})
	if err != nil || !rbRes.Updated {
		t.Fatalf("Rollback failed: res=%+v err=%v", rbRes, err)
	}
	gotRestored, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(gotRestored, oldBin) {
		t.Fatalf("restored binary mismatch: err=%v got=%q", err, gotRestored)
	}
}

func TestRunRejectsSHA256Mismatch(t *testing.T) {
	zipBytes := makeTestZip(t, map[string][]byte{
		"aerotunnel-client.exe": append([]byte{'M', 'Z'}, []byte("fake-pe")...),
	})
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			m := Manifest{
				Version: "1.0.13",
				Assets: map[string]Asset{
					"windows-client-amd64": {
						URL:    srv.URL + "/client.zip",
						SHA256: strings.Repeat("a", 64), // intentionally wrong
					},
				},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/client.zip":
			_, _ = w.Write(zipBytes)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	orig := append([]byte{'M', 'Z'}, []byte("original-exe")...)
	target := filepath.Join(dir, "aerotunnel-client.exe")
	if err := os.WriteFile(target, orig, 0o755); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	_, err := Run(context.Background(), Options{
		Role:           RoleClient,
		CurrentVersion: "1.0.12",
		ManifestURL:    srv.URL + "/latest.json",
		TargetPath:     target,
		GOOS:           "windows",
		GOARCH:         "amd64",
		NoRestart:      true,
		Out:            &buf,
	})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 error, got: %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, orig) {
		t.Fatal("target binary should remain untouched on checksum mismatch")
	}
}

func TestRunRejectsInvalidBinaryMagic(t *testing.T) {
	badBin := []byte("this-is-not-an-elf-binary")
	badHash := sha256Hex(badBin)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			m := Manifest{
				Version: "1.0.13",
				Assets: map[string]Asset{
					"server-linux": {URL: srv.URL + "/raw", SHA256: badHash},
				},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/raw":
			_, _ = w.Write(badBin)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	target := filepath.Join(dir, "aerotunnel-server")
	_ = os.WriteFile(target, []byte{0x7f, 'E', 'L', 'F', 1, 2}, 0o755)

	var buf bytes.Buffer
	_, err := Run(context.Background(), Options{
		Role:           RoleServer,
		CurrentVersion: "1.0.12",
		ManifestURL:    srv.URL + "/latest.json",
		TargetPath:     target,
		GOOS:           "linux",
		GOARCH:         "amd64",
		NoRestart:      true,
		Out:            &buf,
	})
	if err == nil || !strings.Contains(err.Error(), "ELF") {
		t.Fatalf("expected ELF magic error, got: %v", err)
	}
}
