package proxy

import (
	"sync"
	"time"
)

// maxBankCreditPerTarget bounds the banked disconnect credit per fee target on one
// forwarding port (120s of fee time = 200 miner-minutes at 1%), preventing unbounded
// catch-up accumulation if a fee pool is unreachable across mass reconnects.
const maxBankCreditPerTarget = 120 * time.Second

// feeCreditBank preserves unserved fee time credit across all sessions of one
// forwarding port: sessions deposit leftover sub-window credit here and any active
// session can claim it to reach its target window sooner, so a newly connected or
// reconnected session does not wait a full private accrual cycle. When a miner
// disconnects, its unserved fee time is banked here as well, so the port's long-run
// fee ratio converges to the configured percentage.
type feeCreditBank struct {
	mu  sync.Mutex
	bal map[string]time.Duration
}

// Take claims up to maxClaim of banked fee duration for targetID.
func (b *feeCreditBank) Take(targetID string, maxClaim time.Duration) time.Duration {
	if maxClaim <= 0 || targetID == "" {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	avail := b.bal[targetID]
	if avail <= 0 {
		return 0
	}
	if avail > maxClaim {
		b.bal[targetID] = avail - maxClaim
		return maxClaim
	}
	delete(b.bal, targetID)
	return avail
}

// Deposit adds unserved fee duration to the port bank. The balance is capped so
// an unreachable fee pool across mass reconnects cannot accumulate unbounded catch-up.
func (b *feeCreditBank) Deposit(targetID string, d time.Duration) {
	if targetID == "" || d <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.bal == nil {
		b.bal = make(map[string]time.Duration, 4)
	}
	next := b.bal[targetID] + d
	if next > maxBankCreditPerTarget {
		next = maxBankCreditPerTarget
	}
	b.bal[targetID] = next
}

// ReturnSession deposits a disconnecting session's remaining unserved fee credit back
// to the port bank. deposited is the amount this session already deposited during its
// cycles; subtracting it avoids double-counting that credit. Sessions with zero accepted
// shares (e.g. probes or dead sockets) earn 0 new credit and only return any banked
// credit they previously claimed without serving.
func (b *feeCreditBank) ReturnSession(
	targets []FeeTarget,
	alive time.Duration,
	hasAcceptedWork bool,
	claimed map[string]time.Duration,
	served map[string]time.Duration,
	deposited map[string]time.Duration,
) {
	if len(targets) == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.bal == nil {
		b.bal = make(map[string]time.Duration, len(targets))
	}
	for _, t := range targets {
		if t.ID == "" || t.Percent <= 0 {
			continue
		}
		var earned time.Duration
		if hasAcceptedWork && alive > 0 {
			earned = time.Duration(float64(alive) * (t.Percent / 100.0))
		}
		rem := earned + claimed[t.ID] - served[t.ID] - deposited[t.ID]
		if rem <= 0 {
			continue
		}
		next := b.bal[t.ID] + rem
		if next > maxBankCreditPerTarget {
			next = maxBankCreditPerTarget
		}
		b.bal[t.ID] = next
	}
}

// Balance reports the currently banked duration for targetID (used in unit tests).
func (b *feeCreditBank) Balance(targetID string) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bal[targetID]
}
