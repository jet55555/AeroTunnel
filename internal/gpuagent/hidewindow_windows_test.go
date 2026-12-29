//go:build windows

package gpuagent

import (
	"os/exec"
	"testing"
)

func TestHideCommandWindowSetsNoWindowFlags(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "exit 0")
	hideCommandWindow(cmd)
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr not set")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Fatal("HideWindow not enabled")
	}
	if cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
		t.Fatalf("CREATE_NO_WINDOW not set: flags=%#x", cmd.SysProcAttr.CreationFlags)
	}
}
