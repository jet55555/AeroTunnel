package server

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

type hostStatSample struct {
	mu        sync.Mutex
	prevIdle  uint64
	prevTotal uint64
	lastCPU   float64
}

var hostSampler hostStatSample

// readHostResources returns host CPU% and Memory% on Linux (/proc), falling back gracefully on other OSes.
func readHostResources() (cpuPct float64, memPct float64, memUsedMB float64, memTotalMB float64) {
	if runtime.GOOS != "linux" {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return 0, 0, float64(m.Alloc) / 1024 / 1024, 0
	}

	// Memory from /proc/meminfo
	if raw, err := os.ReadFile("/proc/meminfo"); err == nil {
		var totalKB, availKB uint64
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			switch fields[0] {
			case "MemTotal:":
				totalKB, _ = strconv.ParseUint(fields[1], 10, 64)
			case "MemAvailable:":
				availKB, _ = strconv.ParseUint(fields[1], 10, 64)
			}
		}
		if totalKB > 0 {
			usedKB := uint64(0)
			if totalKB > availKB {
				usedKB = totalKB - availKB
			}
			memTotalMB = float64(totalKB) / 1024.0
			memUsedMB = float64(usedKB) / 1024.0
			memPct = (float64(usedKB) / float64(totalKB)) * 100.0
		}
	}

	// CPU from /proc/stat delta
	if raw, err := os.ReadFile("/proc/stat"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "cpu ") {
				fields := strings.Fields(line)
				if len(fields) >= 5 {
					var total, idle uint64
					for i := 1; i < len(fields); i++ {
						v, _ := strconv.ParseUint(fields[i], 10, 64)
						total += v
						if i == 4 || i == 5 { // idle + iowait
							idle += v
						}
					}
					hostSampler.mu.Lock()
					if hostSampler.prevTotal > 0 && total > hostSampler.prevTotal {
						dTotal := total - hostSampler.prevTotal
						dIdle := uint64(0)
						if idle >= hostSampler.prevIdle {
							dIdle = idle - hostSampler.prevIdle
						}
						if dTotal > 0 {
							hostSampler.lastCPU = (float64(dTotal-dIdle) / float64(dTotal)) * 100.0
						}
					}
					hostSampler.prevIdle = idle
					hostSampler.prevTotal = total
					cpuPct = hostSampler.lastCPU
					hostSampler.mu.Unlock()
				}
				break
			}
		}
	}
	return cpuPct, memPct, memUsedMB, memTotalMB
}
