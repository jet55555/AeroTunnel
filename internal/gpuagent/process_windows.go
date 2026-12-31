//go:build windows

package gpuagent

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActiveExitCode            = 259
	errorInvalidParameter          = 87
)

var (
	procOpenProcess               = kernel32DLL.NewProc("OpenProcess")
	procGetExitCodeProcess        = kernel32DLL.NewProc("GetExitCodeProcess")
	procQueryFullProcessImageName = kernel32DLL.NewProc("QueryFullProcessImageNameW")
	procCloseHandle               = kernel32DLL.NewProc("CloseHandle")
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

// detectProcessStatePID reports whether the given PID is still alive and has
// the expected executable base name (used to safely re-adopt a miner process
// persisted before a client/Agent restart). It uses Win32 process APIs instead
// of spawning tasklist so high CPU load cannot cause a timeout that would drop
// ownership of a running miner. Access/query failures return pidProbeUnknown.
func detectProcessStatePID(pid int, exePath string) pidProbeState {
	base := filepath.Base(strings.TrimSpace(exePath))
	if pid <= 0 || base == "" {
		return pidProbeGone
	}
	handle, _, callErr := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(uint32(pid)))
	if handle == 0 {
		if callErr == syscall.Errno(errorInvalidParameter) {
			return pidProbeGone
		}
		return pidProbeUnknown
	}
	defer procCloseHandle.Call(handle)

	var exitCode uint32
	ok, _, _ := procGetExitCodeProcess.Call(handle, uintptr(unsafe.Pointer(&exitCode)))
	if ok == 0 {
		return pidProbeUnknown
	}
	if exitCode != stillActiveExitCode {
		return pidProbeGone
	}

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	ok, _, _ = procQueryFullProcessImageName.Call(handle, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return pidProbeUnknown
	}
	actualBase := filepath.Base(syscall.UTF16ToString(buf[:size]))
	if strings.EqualFold(actualBase, base) {
		return pidProbeRunning
	}
	return pidProbeGone
}
