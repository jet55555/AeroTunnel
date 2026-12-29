//go:build !windows

package gpuagent

import "os/exec"

func hideCommandWindow(cmd *exec.Cmd) {}
