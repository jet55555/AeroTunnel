//go:build !windows

package client

import "os/exec"

func hideCommandWindow(cmd *exec.Cmd) {}
