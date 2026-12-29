//go:build windows

package gpuagent

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

func killProcessTree(pid int) error {
	if pid <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// taskkill is a fixed built-in executable with an explicit argument array.
	cmd := exec.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	hideCommandWindow(cmd)
	return cmd.Run()
}

func detectExternalProcess(cfg MinerConfig) bool {
	base := filepath.Base(cfg.ExePath)
	if base == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tasklist", "/FI", "IMAGENAME eq "+base, "/FO", "CSV", "/NH")
	hideCommandWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	return parseTasklistOutput(string(out), base)
}
