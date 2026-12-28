package gpuagent

import "context"

type HostInfo struct {
	Hostname   string
	OSVersion  string
	UptimeSec  int64
	MemTotalMB int64
	MemUsedMB  int64
}

// SystemInfoProvider supplies basic host inventory. Tests inject a fake.
type SystemInfoProvider interface {
	HostInfo(ctx context.Context) HostInfo
}

func NewSystemInfoProvider() SystemInfoProvider { return platformSystemInfo{} }
