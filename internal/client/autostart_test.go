package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aerotunnel/internal/config"
	"aerotunnel/internal/proxy"
)

func TestAutoStartUnsupportedOnNonWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows supports the scheduled-task helper")
	}
	wc := &WebConsole{cfg: &config.ClientConfig{}}
	rec := httptest.NewRecorder()
	wc.route(rec, httptest.NewRequest(http.MethodGet, "/api/autostart", nil))
	var res autoStartStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode autostart response: %v", err)
	}
	if !res.OK || res.Supported || res.Enabled || res.Error == "" {
		t.Fatalf("unexpected non-Windows autostart result: %+v", res)
	}
}

func TestAutoStartStatusScriptOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows scheduled-task helper")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "aerotunnel-client.exe"), []byte("dummy"), 0o600); err != nil {
		t.Fatalf("write dummy exe: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data", "client-config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatalf("write dummy config: %v", err)
	}
	wc := &WebConsole{
		cfg:        &config.ClientConfig{},
		logger:     proxy.NewLogBuffer(20),
		installDir: dir,
	}
	res := wc.runAutoStartScript("status")
	if !res.OK || !res.Supported {
		t.Fatalf("autostart status failed: %+v", res)
	}
	if res.TaskName != "AeroTunnelClient" {
		t.Fatalf("unexpected task name: %+v", res)
	}
	wantInfo, wantErr := os.Stat(filepath.Join(dir, "aerotunnel-client.exe"))
	gotInfo, gotErr := os.Stat(res.CurrentExe)
	if wantErr != nil || gotErr != nil || !os.SameFile(wantInfo, gotInfo) {
		t.Fatalf("unexpected current exe: %+v (want %s, stat errs %v/%v)", res, filepath.Join(dir, "aerotunnel-client.exe"), wantErr, gotErr)
	}
}

func TestEmbeddedAutoStartScript(t *testing.T) {
	if len(embeddedAutoStartScript) < 200 {
		t.Fatalf("embedded autostart script looks empty (%d bytes)", len(embeddedAutoStartScript))
	}
	if !bytesHasPrefix(embeddedAutoStartScript, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("embedded autostart script must keep UTF-8 BOM for Windows PowerShell 5.1")
	}
	text := string(embeddedAutoStartScript)
	for _, want := range []string{"Register-ScheduledTask", "Unregister-ScheduledTask", "Get-ScheduledTask", "AeroTunnelClient"} {
		if !strings.Contains(text, want) {
			t.Fatalf("embedded autostart script missing %q", want)
		}
	}
}

func bytesHasPrefix(b, prefix []byte) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := range prefix {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

func TestClipText(t *testing.T) {
	if got := clipText("  abc  ", 10); got != "abc" {
		t.Fatalf("clipText trim = %q", got)
	}
	if got := []rune(clipText("一二三四五六", 3)); len(got) != 4 || !strings.HasSuffix(string(got), "…") {
		t.Fatalf("clipText limit = %q", string(got))
	}
}
