package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"aerotunnel/internal/fleetcontrol"
)

func TestFleetStorePermissionsReloadTruncatedTailAndNoClientSecrets(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "持久化验证")
	op, _, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "idem-persist-0001", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"sites-agents.json", "inventory.json", "operations.ndjson"} {
			fi, err := os.Stat(filepath.Join(h.storeDir, name))
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got&0o077 != 0 {
				t.Fatalf("%s mode=%o allows group/other access", name, got)
			}
		}
	}
	stateRaw, _ := os.ReadFile(filepath.Join(h.storeDir, "sites-agents.json"))
	seed, _ := fleetcontrol.EncodePrivateSeed(cred.Priv)
	if strings.Contains(string(stateRaw), seed) {
		t.Fatal("server state contains client private seed")
	}
	invRaw, _ := os.ReadFile(filepath.Join(h.storeDir, "inventory.json"))
	if strings.Contains(string(invRaw), "private-pool") || strings.Contains(string(invRaw), "wallet") {
		t.Fatal("inventory persisted unexpected sensitive fields")
	}
	// Simulate a crash in the middle of appending one NDJSON journal line.
	f, err := os.OpenFile(filepath.Join(h.storeDir, "operations.ndjson"), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"schema_version":"aerotunnel-fleet-control-journal-v1","kind":"operation","operation":`)
	_ = f.Close()

	h2 := NewFleetControlHub()
	h2.nowFn = clk.now
	if err := h2.SetStoreDir(h.storeDir); err != nil {
		t.Fatalf("reload with truncated tail failed: %v", err)
	}
	got, err := h2.GetOperation(op.ID, clk.now().UnixMilli())
	if err != nil || got.ID != op.ID || got.State != "dispatched" || got.Summary.Total != 1 {
		t.Fatalf("operation reconstruction failed: got=%+v err=%v", got, err)
	}
	agents, err := h2.ListAgents(clk.now().UnixMilli())
	if err != nil || len(agents) != 1 || agents[0].AgentID != cred.AgentID || agents[0].MinerCount != 2 || !agents[0].Online {
		t.Fatalf("agent reconstruction failed: %+v err=%v", agents, err)
	}
	items, total, _, _ := h2.ListMiners(fleetMinerQuery{Agent: cred.AgentID, Page: 1, PageSize: 10}, clk.now().UnixMilli())
	if total != 2 || len(items) != 2 {
		t.Fatalf("inventory reconstruction failed: total=%d items=%+v", total, items)
	}
	// Corrupt complete lines are not silently accepted.
	f, _ = os.OpenFile(filepath.Join(h.storeDir, "operations.ndjson"), os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.WriteString("not-json\n")
	_ = f.Close()
	h3 := NewFleetControlHub()
	h3.nowFn = clk.now
	if err := h3.SetStoreDir(h.storeDir); err == nil {
		t.Fatal("corrupt complete journal line was silently ignored")
	}
}

func TestFleetStorePersistenceFailureDoesNotCreateOperationSuccess(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "写盘失败")
	// Turn the journal path into a directory after initialization so append fails.
	journal := filepath.Join(h.storeDir, "operations.ndjson")
	if err := os.Remove(journal); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	op, replayed, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "idem-disk-fail-0001", "admin")
	mustFleetAPIErrorCode(t, err, http.StatusServiceUnavailable, "persist_failed")
	if op != nil || replayed {
		t.Fatalf("failed persistence returned operation=%+v replayed=%v", op, replayed)
	}
	h.mu.Lock()
	n := len(h.operations)
	h.mu.Unlock()
	if n != 0 {
		t.Fatalf("failed persistence mutated in-memory operations: %d", n)
	}
}

func TestFleetStoreRetentionBounds(t *testing.T) {
	h, clk := newFleetTestHub(t)
	now := clk.now().UnixMilli()
	for i := 0; i < fleetMaxAuditEvents+17; i++ {
		h.events = append(h.events, fleetAuditEvent{ID: "ev", Ts: now, Kind: "test"})
	}
	h.trimHistoryLocked(now)
	if len(h.events) != fleetMaxAuditEvents {
		t.Fatalf("audit count cap=%d want %d", len(h.events), fleetMaxAuditEvents)
	}
	old := fleetAuditEvent{ID: "ev_old", Ts: now - fleetEventRetention.Milliseconds() - 1, Kind: "old"}
	h.events = append([]fleetAuditEvent{old}, h.events...)
	h.trimHistoryLocked(now)
	if len(h.events) != fleetMaxAuditEvents || h.events[0].ID == "ev_old" {
		t.Fatalf("90-day retention did not remove old event")
	}
}

func TestFleetAuditAndOperationJSONShape(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "形状检查")
	if _, _, err := h.CreateRefresh(cred.AgentID, "refresh", []string{"192.0.2.10"}, "idem-shape-0001", "admin"); err != nil {
		t.Fatal(err)
	}
	evs, err := h.ListAudit(1, clk.now().UnixMilli())
	if err != nil || len(evs) != 1 {
		t.Fatalf("limit=1 returned %d events err=%v", len(evs), err)
	}
	raw, _ := json.Marshal(evs)
	if strings.Contains(string(raw), "fct_") || strings.Contains(string(raw), "private_key") {
		t.Fatalf("audit JSON leaked sensitive material: %s", raw)
	}
}
