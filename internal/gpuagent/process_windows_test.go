//go:build windows

package gpuagent

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDetectProcessStatePIDWindows(t *testing.T) {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	ping := filepath.Join(root, "System32", "ping.exe")
	if _, err := os.Stat(ping); err != nil {
		t.Skipf("ping.exe not found: %v", err)
	}
	cmd := exec.Command(ping, "-n", "30", "127.0.0.1")
	hideCommandWindow(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	pid := cmd.Process.Pid
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	if got := detectProcessStatePID(pid, ping); got != pidProbeRunning {
		t.Fatalf("live process probe = %v, want pidProbeRunning", got)
	}
	other := filepath.Join(filepath.Dir(ping), "not-ping.exe")
	if got := detectProcessStatePID(pid, other); got != pidProbeGone {
		t.Fatalf("mismatched executable probe = %v, want pidProbeGone", got)
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper process: %v", err)
	}
	_, _ = cmd.Process.Wait()
	cmd.Process = nil
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got := detectProcessStatePID(pid, ping); got == pidProbeGone {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("exited process was not detected as pidProbeGone")
}
