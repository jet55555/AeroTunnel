package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"aerotunnel/internal/fleetcontrol"
	"aerotunnel/internal/proxy"
)

func fleetAPIRequest(p *PanelServer, method, path string, body any, idem string) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	if idem != "" {
		r.Header.Set("Idempotency-Key", idem)
	}
	rec := httptest.NewRecorder()
	u, _ := url.Parse(path)
	p.handleFleetControlRoute(rec, r, u.Path)
	return rec
}

func TestFleetAdminAPIEnrollmentTokenAndStableErrors(t *testing.T) {
	h, clk := newFleetTestHub(t)
	p := &PanelServer{fleetControl: h, logger: proxy.NewLogBuffer(20)}
	rec := fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/overview", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("overview status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/agents/enroll-token", map[string]any{"site_name": "接口站点", "ttl_sec": 120}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("enroll token status=%d body=%s", rec.Code, rec.Body.String())
	}
	var tr struct {
		OK     bool   `json:"ok"`
		Token  string `json:"token"`
		SiteID string `json:"site_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil || !tr.OK || tr.Token == "" || tr.SiteID == "" {
		t.Fatalf("enroll token response unexpected: %+v err=%v", tr, err)
	}
	cred := fleetTestEnroll(t, h, tr.Token, "接口站点代理")
	if _, err := fleetSyncTest(t, h, cred, fleetcontrol.SyncRequest{Inventory: &fleetcontrol.InventorySnapshot{Miners: []fleetcontrol.InventoryMiner{
		{IP: "192.0.2.10", Brand: "antminer", Status: "online", CanWrite: true, CanRefresh: true},
	}}}); err != nil {
		t.Fatal(err)
	}
	rec = fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/agents", nil, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), tr.Token) || strings.Contains(rec.Body.String(), "public_key") {
		t.Fatalf("agents response unsafe status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Wrong method and unknown route return deterministic JSON error shapes.
	rec = fleetAPIRequest(p, http.MethodDelete, "/api/fleet-control/overview", nil, "")
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), "method_not_allowed") {
		t.Fatalf("wrong method status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/nope", nil, "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error_code":"not_found"`) {
		t.Fatalf("unknown route status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/operations", json.RawMessage(`{`), "idem-bad-json-0001")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_json") {
		t.Fatalf("bad json status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/operations/preflight",
		map[string]any{"agent_id": cred.AgentID, "action": "refresh", "targets": []string{"192.0.2.10"}}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"eligible":true`) {
		t.Fatalf("preflight status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/operations",
		map[string]any{"agent_id": cred.AgentID, "action": "firmware_update", "targets": []string{"192.0.2.10"}}, "idem-unallowed-0001")
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "unsupported_action") {
		t.Fatalf("unallowed action status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := map[string]any{"agent_id": cred.AgentID, "action": "refresh", "targets": []string{"192.0.2.10"}}
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/operations", body, "idem-api-create-0001")
	if rec.Code != http.StatusCreated {
		t.Fatalf("create operation status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cr struct {
		OK        bool `json:"ok"`
		Replayed  bool `json:"replayed"`
		Operation struct {
			ID string `json:"id"`
		} `json:"operation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil || !cr.OK || cr.Replayed || cr.Operation.ID == "" {
		t.Fatalf("create response unexpected: %+v err=%v", cr, err)
	}
	body["idempotency_key"] = "idem-api-create-0001"
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/operations", body, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"replayed":true`) || !strings.Contains(rec.Body.String(), cr.Operation.ID) {
		t.Fatalf("idempotent body replay status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/operations/"+cr.Operation.ID, nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"queued"`) {
		t.Fatalf("operation detail status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodPost, "/api/fleet-control/operations/"+cr.Operation.ID+"/cancel", map[string]any{}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"cancelled"`) {
		t.Fatalf("cancel op status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/operations?state=cancelled", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("list operations status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = fleetAPIRequest(p, http.MethodGet, "/api/fleet-control/audit?limit=2", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("audit status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ar struct {
		Events []json.RawMessage `json:"events"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ar)
	if len(ar.Events) != 2 {
		t.Fatalf("audit limit=2 returned %d events: %s", len(ar.Events), rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), tr.Token) || strings.Contains(rec.Body.String(), "private_key") {
		t.Fatalf("audit response leaked sensitive value: %s", rec.Body.String())
	}
	// Server-side time is fixed so expired state is deterministic via the public
	// scheduler path, but no claim is made here beyond the API contract above.
	_ = clk
}
