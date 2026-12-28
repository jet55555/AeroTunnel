//go:build !windows

package gpuagent

import (
	"context"
	"os"
	"runtime"
)

type platformSystemInfo struct{}

func (platformSystemInfo) HostInfo(ctx context.Context) HostInfo {
	info := HostInfo{OSVersion: runtime.GOOS + "/" + runtime.GOARCH}
	if host, err := os.Hostname(); err == nil {
		info.Hostname = host
	}
	return info
}
