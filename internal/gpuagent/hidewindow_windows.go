//go:build windows

package gpuagent

import (
	"os/exec"
	"syscall"
)

// hideCommandWindow prevents helper console processes (nvidia-smi, tasklist,
// taskkill, shutdown, managed miners) from flashing console windows when the
// GPU Agent runs embedded inside the GUI-subsystem tunnel-client.
func hideCommandWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}
