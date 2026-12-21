//go:build windows

package client

import (
	"os/exec"
	"syscall"
)

// hideCommandWindow prevents helper PowerShell processes launched by the
// windowless Windows client from flashing a console window.
func hideCommandWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}
