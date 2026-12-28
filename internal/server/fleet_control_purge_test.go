package server

import (
	"errors"
	"net/http"
	"testing"

	"aerotunnel/internal/proxy"
)

func purgeErrCode(err error) string {
	var fe *fleetControlError
	if errors.As(err, &fe) {
		return fe.Code
	}
	return ""
}

func TestFleetPurgeRevokedAgentRemovesInventoryAndSite(t *testing.T) {
	h, clk := newFleetTestHub(t)
	cred := fleetSeedAgent(t, h, clk, "待清理矿场")
	// Active agents cannot be purged.
	if err := h.PurgeRevokedAgent(cred.AgentID, "admin"); err == nil || purgeErrCode(err) != "agent_not_revoked" {
		t.Fatalf("purge active agent err=%v", err)
	}
	if err := h.RevokeAgent(cred.AgentID, "admin"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	p := &PanelServer{fleetControl: h, logger: proxy.NewLogBuffer(20)}
	rec := fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/agents/"+cred.AgentID+"/purge", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("purge api status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := h.PurgeRevokedAgent(cred.AgentID, "admin"); err == nil || purgeErrCode(err) != "agent_not_found" {
		t.Fatalf("second purge err=%v", err)
	}
	agents, err := h.ListAgents(clk.now().UnixMilli())
	if err != nil || len(agents) != 0 {
		t.Fatalf("agents after purge=%+v err=%v", agents, err)
	}
	_, total, _, _ := h.ListMiners(fleetMinerQuery{Page: 1, PageSize: 10}, clk.now().UnixMilli())
	if total != 0 {
		t.Fatalf("miners after purge total=%d", total)
	}
	if len(h.sites) != 0 || len(h.tokens) != 0 || len(h.inventories) != 0 {
		t.Fatalf("state retained after purge sites=%d tokens=%d inventories=%d", len(h.sites), len(h.tokens), len(h.inventories))
	}
	// Reload from disk to prove state/inventory were persisted.
	h2 := NewFleetControlHub()
	h2.nowFn = clk.now
	if err := h2.SetStoreDir(h.storeDir); err != nil {
		t.Fatalf("reload store: %v", err)
	}
	agents2, _ := h2.ListAgents(clk.now().UnixMilli())
	if len(agents2) != 0 {
		t.Fatalf("reloaded agents=%+v", agents2)
	}
}
