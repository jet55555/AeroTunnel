package miner

import (
	"strings"
	"time"

	"aerotunnel/internal/fault"
)

// faultTracker owns in-memory temporal state and the latest serializable
// report per miner. Reports are deliberately excluded from persistedState.
type faultTracker struct {
	analyzer fault.Analyzer
	reports  map[string]fault.Report
	outcomes []fault.Outcome
}

func buildFaultInput(snap MinerSnapshot, maxTempC float64, now int64) fault.Input {
	observed := snap.LastSuccessTs
	if observed <= 0 {
		observed = snap.UpdatedAtTs
	}
	if observed <= 0 {
		observed = now
	}
	in := fault.Input{
		IP:             snap.IP,
		MAC:            snap.MAC,
		Brand:          snap.Brand,
		Model:          snap.Model,
		Firmware:       snap.Firmware,
		ObservedAtTs:   observed,
		AnalyzedAtTs:   now,
		MaxTempC:       maxTempC,
		PowerMode:      snap.PowerMode,
		CoolingType:    snap.CoolingType,
		HashrateGHS:    snap.HashrateGHS,
		HashrateAvgGHS: snap.HashrateAvgGHS,
		RatedHashGHS:   snap.RatedHashGHS,
		TempChipMax:    snap.TempChipMax,
		TempChipAvg:    snap.TempChipAvg,
		TempBoardMax:   snap.TempBoardMax,
		FanRPMs:        append([]int(nil), snap.FanRPMs...),
		PowerWatts:     snap.PowerWatts,
		PowerEstimated: snap.PowerEstimated,
		UptimeSec:      snap.UptimeSec,
		ChainsTotal:    snap.ChainsTotal,
		ChainsAlive:    snap.ChainsAlive,
		Accepted:       snap.Accepted,
		Rejected:       snap.Rejected,
		RejectRate:     snap.RejectRate,
		Alerts:         append([]string(nil), snap.Alerts...),
		Offline:        snap.Status == StatusOffline,
		Stale:          snap.Status == StatusOffline,
	}
	if snap.faultSignals != nil {
		sig := *snap.faultSignals
		sig.VendorAlerts = append([]fault.VendorAlert(nil), snap.faultSignals.VendorAlerts...)
		if snap.faultSignals.WaterInletC != nil {
			v := *snap.faultSignals.WaterInletC
			sig.WaterInletC = &v
		}
		if snap.faultSignals.WaterOutletC != nil {
			v := *snap.faultSignals.WaterOutletC
			sig.WaterOutletC = &v
		}
		if snap.faultSignals.UpfreqComplete != nil {
			v := *snap.faultSignals.UpfreqComplete
			sig.UpfreqComplete = &v
		}
		if snap.faultSignals.EffectiveChips != nil {
			v := *snap.faultSignals.EffectiveChips
			sig.EffectiveChips = &v
		}
		if snap.faultSignals.PowerLimitW != nil {
			v := *snap.faultSignals.PowerLimitW
			sig.PowerLimitW = &v
		}
		in.Signals = sig
	}
	for _, p := range snap.Pools {
		in.Pools = append(in.Pools, fault.PoolInfo{URL: p.URL, User: p.User, Status: p.Status})
	}
	if len(in.Pools) > 0 {
		in.Signals.PoolsKnown = true
	}
	return in
}

// analyzeFaultsLocked must be called with m.mu held. It refreshes the compact
// snapshot summary and caches the detailed report for GET /api/fleet/faults.
func (m *Manager) analyzeFaultsLocked(snap *MinerSnapshot) {
	if snap == nil || strings.TrimSpace(snap.IP) == "" {
		return
	}
	now := time.Now().UnixMilli()
	in := buildFaultInput(*snap, m.cfg.MaxTempC, now)
	report := m.faultTracker.analyzer.Evaluate(in)
	m.storeFaultReportLocked(snap, report)
}

// reassessFaultsLocked recomputes findings for the already recorded sample
// without counting it as another poll (used after config-only changes).
func (m *Manager) reassessFaultsLocked(snap *MinerSnapshot) {
	if snap == nil || strings.TrimSpace(snap.IP) == "" {
		return
	}
	now := time.Now().UnixMilli()
	in := buildFaultInput(*snap, m.cfg.MaxTempC, now)
	report := m.faultTracker.analyzer.Reassess(in)
	m.storeFaultReportLocked(snap, report)
}

func (m *Manager) storeFaultReportLocked(snap *MinerSnapshot, report fault.Report) {
	if report.Primary != nil {
		brief := *report.Primary
		snap.PrimaryFault = &brief
		snap.FaultCount = len(report.Findings)
	} else {
		snap.PrimaryFault = nil
		snap.FaultCount = 0
	}
	if m.faultTracker.reports == nil {
		m.faultTracker.reports = make(map[string]fault.Report)
	}
	m.faultTracker.reports[snap.IP] = report
}

// markFaultsStaleLocked flags the previous report after a failed poll, before
// offline classification is reached (two consecutive failures). m.mu held.
func (m *Manager) markFaultsStaleLocked(ip string) {
	if ip == "" || m.faultTracker.reports == nil {
		return
	}
	rep, ok := m.faultTracker.reports[ip]
	if !ok {
		return
	}
	rep = rep.Clone()
	rep.Stale = true
	for i := range rep.Findings {
		rep.Findings[i].Stale = true
	}
	if rep.Primary != nil {
		b := *rep.Primary
		b.Stale = true
		rep.Primary = &b
	}
	m.faultTracker.reports[ip] = rep
}

// FaultReport returns the cached structured fault view for one miner. It is
// read-only and never triggers network traffic, log downloads or device actions.
func (m *Manager) FaultReport(ip string) (fault.Report, bool) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return fault.Report{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rep, ok := m.faultTracker.reports[ip]; ok {
		return rep.Clone(), true
	}
	snap, ok := m.miners[ip]
	if !ok {
		return fault.Report{}, false
	}
	m.analyzeFaultsLocked(&snap)
	rep, ok := m.faultTracker.reports[ip]
	if !ok {
		return fault.Report{}, false
	}
	return rep.Clone(), true
}
