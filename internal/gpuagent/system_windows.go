//go:build windows

package gpuagent

import (
	"context"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

type platformSystemInfo struct{}

var (
	kernel32DLL              = syscall.NewLazyDLL("kernel32.dll")
	procGlobalMemoryStatusEx = kernel32DLL.NewProc("GlobalMemoryStatusEx")
	procGetTickCount64       = kernel32DLL.NewProc("GetTickCount64")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

func (platformSystemInfo) HostInfo(ctx context.Context) HostInfo {
	info := HostInfo{OSVersion: runtime.GOOS + "/" + runtime.GOARCH}
	if host, err := os.Hostname(); err == nil {
		info.Hostname = host
	}
	if r1, _, _ := procGetTickCount64.Call(); r1 > 0 {
		info.UptimeSec = int64(r1 / 1000)
	}
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	if r1, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms))); r1 != 0 {
		info.MemTotalMB = int64(ms.TotalPhys / (1024 * 1024))
		used := uint64(0)
		if ms.TotalPhys > ms.AvailPhys {
			used = ms.TotalPhys - ms.AvailPhys
		}
		info.MemUsedMB = int64(used / (1024 * 1024))
	}
	return info
}
