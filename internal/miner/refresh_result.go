package miner

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// RefreshTargetResult is the per-target outcome of a local synchronous
// telemetry refresh. Skipped means the requested IP was absent from the local
// ledger; it is not a device write failure.
type RefreshTargetResult struct {
	IP      string
	OK      bool
	Skipped bool
	Message string
}

// refreshKnownMiners preserves the historical internal count-only contract
// used by existing polling and tests.
func (m *Manager) refreshKnownMiners(ips []string) (int, int) {
	return m.RefreshIPs(ips)
}

// RefreshIPsDetailed keeps the behavior of RefreshIPs but returns one result
// for every requested target (or for every known target when ips is empty).
// Refreshing remains read-only telemetry collection through the existing
// brand drivers, credentials, concurrency and health evaluation path.
func (m *Manager) RefreshIPsDetailed(ips []string) []RefreshTargetResult {
	m.mu.RLock()
	targets := make([]MinerSnapshot, 0, len(m.miners))
	var results []RefreshTargetResult
	var targetIndexes []int
	if len(ips) == 0 {
		for _, snap := range m.miners {
			targets = append(targets, snap)
		}
		sort.Slice(targets, func(i, j int) bool { return targets[i].IP < targets[j].IP })
		results = make([]RefreshTargetResult, len(targets))
		targetIndexes = make([]int, len(targets))
		for i := range targets {
			results[i].IP = targets[i].IP
			targetIndexes[i] = i
		}
	} else {
		results = make([]RefreshTargetResult, 0, len(ips))
		for _, raw := range ips {
			ip := strings.TrimSpace(raw)
			results = append(results, RefreshTargetResult{IP: ip})
			idx := len(results) - 1
			snap, ok := m.miners[ip]
			if !ok {
				results[idx].Skipped = true
				results[idx].Message = "矿机不在本机台账或已被移除"
				continue
			}
			targets = append(targets, snap)
			targetIndexes = append(targetIndexes, idx)
		}
	}
	concurrency := m.cfg.Concurrency
	timeout := time.Duration(m.cfg.TimeoutMS) * time.Millisecond
	creds := append([]Credential(nil), m.cfg.Credentials...)
	driverMap := make(map[string]Driver, len(m.driverMap))
	for k, v := range m.driverMap {
		driverMap[k] = v
	}
	drivers := append([]Driver(nil), m.drivers...)
	maxTemp := m.cfg.MaxTempC
	m.mu.RUnlock()

	if len(targets) == 0 {
		return results
	}
	if concurrency <= 0 {
		concurrency = 1
	}
	if concurrency > len(targets) {
		concurrency = len(targets)
	}

	jobs := make(chan int, len(targets))
	for i := range targets {
		jobs <- i
	}
	close(jobs)

	type indexedResult struct {
		idx int
		res RefreshTargetResult
	}
	out := make(chan indexedResult, len(targets))
	var okCnt, failCnt atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ti := range jobs {
				prev := targets[ti]
				res := RefreshTargetResult{IP: prev.IP}
				func() {
					defer func() {
						if recover() != nil {
							res.OK = false
							res.Message = "矿机刷新异常"
							out <- indexedResult{idx: targetIndexes[ti], res: res}
						}
					}()
					ctx, cancel := context.WithTimeout(context.Background(), timeout*2)
					var fresh *MinerSnapshot
					var err error
					if drv, ok := driverMap[prev.Brand]; ok {
						fresh, err = drv.FetchStats(ctx, prev.IP, creds)
					} else {
						err = fmt.Errorf("未找到对应驱动")
					}
					// Re-detect if known driver fails (e.g. miner replaced at same IP).
					if err != nil {
						for _, drv := range drivers {
							if matched, s, e := drv.Detect(ctx, prev.IP, creds); matched && e == nil && s != nil {
								fresh = s
								err = nil
								break
							}
						}
					}
					cancel()
					if err == nil && fresh != nil {
						EvaluateHealth(fresh, maxTemp)
						m.mergeMinerLocked(*fresh)
						okCnt.Add(1)
						res.OK = true
					} else {
						m.mu.Lock()
						if cur, exists := m.miners[prev.IP]; exists {
							cur.ConsecFailures++
							cur.UpdatedAtTs = time.Now().UnixMilli()
							if err != nil {
								cur.LastError = err.Error()
							}
							if cur.ConsecFailures >= 2 {
								cur.Status = StatusOffline
								cur.HashrateRT = 0
								cur.HashrateGHS = 0
								EvaluateHealth(&cur, maxTemp)
								m.analyzeFaultsLocked(&cur)
							} else {
								m.markFaultsStaleLocked(cur.IP)
								if cur.PrimaryFault != nil {
									b := *cur.PrimaryFault
									b.Stale = true
									cur.PrimaryFault = &b
								}
							}
							m.miners[prev.IP] = cur
						}
						m.mu.Unlock()
						failCnt.Add(1)
						if err != nil {
							res.Message = err.Error()
						} else {
							res.Message = "矿机未返回有效状态"
						}
					}
					out <- indexedResult{idx: targetIndexes[ti], res: res}
				}()
			}
		}()
	}
	wg.Wait()
	close(out)
	for item := range out {
		results[item.idx] = item.res
	}
	m.saveState()
	return results
}
