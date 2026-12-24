package miner

import (
	"errors"
	"strings"
	"time"

	"aerotunnel/internal/fault"
)

const maxFaultOutcomes = 500

var (
	// ErrFaultMinerNotFound is returned when operator feedback names a miner
	// that is not in the local inventory.
	ErrFaultMinerNotFound = errors.New("未找到该矿机的台账记录")
	// ErrFaultActualCategoryInvalid is returned for a missing/non-enum actual cause.
	ErrFaultActualCategoryInvalid = errors.New("实际原因分类无效")
)

// RecordFaultOutcome stores a bounded, credential-free manual label of what
// actually caused the current fault clue on a miner. It never changes rules,
// device configuration or the cached report; later phases can analyse these
// labels alongside confirmed field outcomes.
func (m *Manager) RecordFaultOutcome(ip, actualCategory string) (fault.Outcome, error) {
	ip = strings.TrimSpace(ip)
	actualCategory = strings.ToLower(strings.TrimSpace(actualCategory))
	if !fault.IsValidOutcomeCategory(actualCategory) {
		return fault.Outcome{}, ErrFaultActualCategoryInvalid
	}
	m.mu.Lock()
	snap, ok := m.miners[ip]
	if !ok {
		m.mu.Unlock()
		return fault.Outcome{}, ErrFaultMinerNotFound
	}
	rep, hasReport := m.faultTracker.reports[ip]
	if !hasReport {
		m.analyzeFaultsLocked(&snap)
		rep = m.faultTracker.reports[ip]
	}
	out := fault.Outcome{
		SchemaVersion:  fault.OutcomeSchemaVersion,
		CatalogVersion: rep.CatalogVersion,
		MinerIP:        ip,
		MinerBrand:     snap.Brand,
		MinerModel:     snap.Model,
		MinerFirmware:  snap.Firmware,
		ActualCategory: actualCategory,
		RecordedAtTs:   time.Now().UnixMilli(),
	}
	if rep.Primary != nil {
		out.PrimaryCode = rep.Primary.Code
		out.PrimaryRuleID = rep.Primary.RuleID
		out.PrimaryCategory = rep.Primary.Category
	}
	if out.CatalogVersion == "" {
		out.CatalogVersion = fault.CatalogVersion
	}
	m.faultTracker.outcomes = append(m.faultTracker.outcomes, out)
	if len(m.faultTracker.outcomes) > maxFaultOutcomes {
		m.faultTracker.outcomes = append([]fault.Outcome(nil), m.faultTracker.outcomes[len(m.faultTracker.outcomes)-maxFaultOutcomes:]...)
	}
	m.mu.Unlock()
	m.saveState()
	return out, nil
}

// FaultOutcomes returns a bounded copy of recorded manual causes, optionally
// filtered by IP (empty returns all). It performs no device or network access.
func (m *Manager) FaultOutcomes(ip string) []fault.Outcome {
	ip = strings.TrimSpace(ip)
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]fault.Outcome, 0, len(m.faultTracker.outcomes))
	for _, item := range m.faultTracker.outcomes {
		if ip == "" || item.MinerIP == ip {
			out = append(out, item)
		}
	}
	return out
}
