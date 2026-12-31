package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/gpucontrol"
	"aerotunnel/internal/license"
)

const (
	gpuStateSchemaV1     = "aerotunnel-gpu-control-state-v1"
	gpuInventorySchemaV1 = "aerotunnel-gpu-control-inventory-v1"
	gpuJournalSchemaV1   = "aerotunnel-gpu-control-journal-v1"
)

type gpuSite struct {
	SiteID      string `json:"site_id"`
	Name        string `json:"name"`
	CreatedAtTs int64  `json:"created_at_ts"`
}

type gpuAgent struct {
	AgentID           string                       `json:"agent_id"`
	SiteID            string                       `json:"site_id"`
	Name              string                       `json:"name"`
	ClientVersion     string                       `json:"client_version,omitempty"`
	PublicKey         string                       `json:"public_key"`
	Capabilities      []string                     `json:"capabilities,omitempty"`
	TemplateSummaries []gpucontrol.TemplateSummary `json:"template_summaries,omitempty"`
	EnrolledAtTs      int64                        `json:"enrolled_at_ts"`
	LastSeenAtTs      int64                        `json:"last_seen_at_ts,omitempty"`
	LastInventoryAtTs int64                        `json:"last_inventory_at_ts,omitempty"`
	RevokedAtTs       int64                        `json:"revoked_at_ts,omitempty"`
	RevokedReason     string                       `json:"revoked_reason,omitempty"`
}

type gpuEnrollToken struct {
	Hash        string `json:"hash"`
	SiteID      string `json:"site_id"`
	CreatedAtTs int64  `json:"created_at_ts"`
	ExpiresAtTs int64  `json:"expires_at_ts"`
	UsedAtTs    int64  `json:"used_at_ts,omitempty"`
}

type gpuInventory struct {
	AgentID      string                       `json:"agent_id"`
	SiteID       string                       `json:"site_id"`
	ReportedAtTs int64                        `json:"reported_at_ts"`
	Digest       string                       `json:"digest"`
	Snapshot     gpucontrol.InventorySnapshot `json:"snapshot"`
}

type gpuOperation struct {
	ID               string                       `json:"id"`
	IdempotencyKey   string                       `json:"idempotency_key"`
	Action           string                       `json:"action"`
	AgentID          string                       `json:"agent_id"`
	SiteID           string                       `json:"site_id"`
	Targets          []gpucontrol.Target          `json:"targets,omitempty"`
	Params           gpucontrol.OperationParams   `json:"params"`
	RequestDigest    string                       `json:"request_digest"`
	AcknowledgedRisk bool                         `json:"acknowledged_risk,omitempty"`
	State            string                       `json:"state"`
	Summary          gpucontrol.OperationSummary  `json:"summary"`
	Results          []gpucontrol.OperationResult `json:"results,omitempty"`
	CreatedBy        string                       `json:"created_by"`
	CreatedAtTs      int64                        `json:"created_at_ts"`
	ExpiresAtTs      int64                        `json:"expires_at_ts"`
	DispatchedAtTs   int64                        `json:"dispatched_at_ts,omitempty"`
	LastDeliveryAtTs int64                        `json:"last_delivery_at_ts,omitempty"`
	StartedAtTs      int64                        `json:"started_at_ts,omitempty"`
	EndedAtTs        int64                        `json:"ended_at_ts,omitempty"`
	UpdatedAtTs      int64                        `json:"updated_at_ts"`
	DeliveryAttempts int                          `json:"delivery_attempts,omitempty"`
	ErrorCode        string                       `json:"error_code,omitempty"`
	Error            string                       `json:"error,omitempty"`
}

type gpuAuditEvent struct {
	ID          string `json:"id"`
	Ts          int64  `json:"ts"`
	Actor       string `json:"actor"`
	Kind        string `json:"kind"`
	SiteID      string `json:"site_id,omitempty"`
	AgentID     string `json:"agent_id,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	Outcome     string `json:"outcome,omitempty"`
	Message     string `json:"message,omitempty"`
}

type gpuChallenge struct {
	AgentID   string
	ExpiresTs int64
}

type gpuStateFile struct {
	SchemaVersion    string            `json:"schema_version"`
	UpdatedAtTs      int64             `json:"updated_at_ts"`
	ServerID         string            `json:"server_id"`
	ServerPrivateKey string            `json:"server_private_key"`
	Sites            []*gpuSite        `json:"sites"`
	Agents           []*gpuAgent       `json:"agents"`
	Tokens           []*gpuEnrollToken `json:"tokens"`
}

type gpuInventoryFile struct {
	SchemaVersion string                   `json:"schema_version"`
	UpdatedAtTs   int64                    `json:"updated_at_ts"`
	Inventories   map[string]*gpuInventory `json:"inventories"`
}

type gpuJournalEntry struct {
	SchemaVersion string         `json:"schema_version"`
	Kind          string         `json:"kind"`
	Operation     *gpuOperation  `json:"operation,omitempty"`
	Event         *gpuAuditEvent `json:"event,omitempty"`
}

// GPUControlHub is the independent server-side authority for Windows GPU
// Agents/gateways. It reuses the encrypted Mux target 0 pull model and
// challenge/Ed25519 envelope pattern, but keeps its own protocol, state
// directory and ASIC-independent data model.
type GPUControlHub struct {
	mu          sync.Mutex
	licenseMu   sync.RWMutex
	licenseMgr  *license.Manager
	storeDir    string
	stateFile   string
	invFile     string
	journalFile string

	serverID  string
	serverPub ed25519.PublicKey
	serverPrv ed25519.PrivateKey

	sites       map[string]*gpuSite
	agents      map[string]*gpuAgent
	tokens      map[string]*gpuEnrollToken
	inventories map[string]*gpuInventory
	operations  map[string]*gpuOperation
	opOrder     []string
	events      []gpuAuditEvent
	challenges  map[string]gpuChallenge

	nowFn             func() time.Time
	enabled           bool
	tuningEnabled     bool
	hostRebootEnabled bool
	maintenanceCheck  func(nowSec int64) bool
}

func NewGPUControlHub() *GPUControlHub {
	return &GPUControlHub{
		sites:       make(map[string]*gpuSite),
		agents:      make(map[string]*gpuAgent),
		tokens:      make(map[string]*gpuEnrollToken),
		inventories: make(map[string]*gpuInventory),
		operations:  make(map[string]*gpuOperation),
		challenges:  make(map[string]gpuChallenge),
		nowFn:       time.Now,
	}
}

func (h *GPUControlHub) nowSec() int64 { return h.nowFn().Unix() }

func (h *GPUControlHub) maintenanceAllows(now int64) bool {
	if h.maintenanceCheck == nil {
		return true
	}
	return h.maintenanceCheck(now)
}

// SetMaintenanceCheck wires the shared server maintenance window (fleet
// control) into GPU operations without modifying ASIC window semantics.
func (h *GPUControlHub) SetMaintenanceCheck(fn func(nowSec int64) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.maintenanceCheck = fn
}

func (h *GPUControlHub) SetSwitches(enabled, tuningEnabled, hostRebootEnabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.enabled = enabled
	h.tuningEnabled = tuningEnabled
	h.hostRebootEnabled = hostRebootEnabled
}

func (h *GPUControlHub) Switches() (enabled, tuningEnabled, hostRebootEnabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.enabled, h.tuningEnabled, h.hostRebootEnabled
}

func (h *GPUControlHub) SetEnabled(enabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.enabled = enabled
}

func (h *GPUControlHub) SetTuningEnabled(enabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tuningEnabled = enabled
}

func (h *GPUControlHub) SetHostRebootEnabled(enabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hostRebootEnabled = enabled
}

func writeGPUFile0600(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SetStoreDir loads or initializes the persistent GPU control state.
func (h *GPUControlHub) SetStoreDir(dir string) error {
	if h == nil || dir == "" {
		return errors.New("GPU 控制状态目录无效")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建 GPU 控制状态目录失败: %w", err)
	}
	h.storeDir = dir
	h.stateFile = filepath.Join(dir, "sites-agents.json")
	h.invFile = filepath.Join(dir, "inventory.json")
	h.journalFile = filepath.Join(dir, "operations.ndjson")

	if raw, err := os.ReadFile(h.stateFile); err == nil {
		var st gpuStateFile
		if err := json.Unmarshal(raw, &st); err != nil {
			return errors.New("GPU 控制状态文件格式无效")
		}
		if st.SchemaVersion != gpuStateSchemaV1 {
			return errors.New("GPU 控制状态文件版本不兼容")
		}
		prv, err := gpucontrol.DecodePrivateSeed(st.ServerPrivateKey)
		if err != nil {
			return errors.New("GPU 控制服务端私钥无效")
		}
		h.serverID = st.ServerID
		h.serverPrv = prv
		h.serverPub = prv.Public().(ed25519.PublicKey)
		h.sites = make(map[string]*gpuSite)
		h.agents = make(map[string]*gpuAgent)
		h.tokens = make(map[string]*gpuEnrollToken)
		for _, s := range st.Sites {
			if s != nil && s.SiteID != "" {
				h.sites[s.SiteID] = s
			}
		}
		for _, a := range st.Agents {
			if a != nil && gpucontrol.ValidGatewayID(a.AgentID) {
				h.agents[a.AgentID] = a
			}
		}
		for _, t := range st.Tokens {
			if t != nil && t.Hash != "" {
				h.tokens[t.Hash] = t
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		pub, prv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return fmt.Errorf("生成 GPU 控制服务端密钥失败: %w", err)
		}
		serverID, err := gpucontrol.NewRandomID("gsrv_", 12)
		if err != nil {
			return err
		}
		h.serverID, h.serverPub, h.serverPrv = serverID, pub, prv
		if err := h.persistStateLocked(); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("读取 GPU 控制状态文件失败: %w", err)
	}

	if raw, err := os.ReadFile(h.invFile); err == nil {
		var inv gpuInventoryFile
		if err := json.Unmarshal(raw, &inv); err != nil {
			return errors.New("GPU 库存文件格式无效")
		}
		if inv.SchemaVersion != gpuInventorySchemaV1 {
			return errors.New("GPU 库存文件版本不兼容")
		}
		if inv.Inventories != nil {
			h.inventories = inv.Inventories
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取 GPU 库存文件失败: %w", err)
	}

	h.operations = make(map[string]*gpuOperation)
	h.opOrder = nil
	h.events = nil
	if raw, err := os.ReadFile(h.journalFile); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var entry gpuJournalEntry
			if err := json.Unmarshal([]byte(line), &entry); err != nil || entry.SchemaVersion != gpuJournalSchemaV1 {
				// Truncated/corrupt tail line is ignored on recovery.
				continue
			}
			switch entry.Kind {
			case "operation":
				if entry.Operation != nil && gpucontrol.ValidOperationID(entry.Operation.ID) {
					if _, exists := h.operations[entry.Operation.ID]; !exists {
						h.opOrder = append(h.opOrder, entry.Operation.ID)
					}
					h.operations[entry.Operation.ID] = entry.Operation
				}
			case "event":
				if entry.Event != nil {
					h.events = append(h.events, *entry.Event)
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取 GPU 控制日志失败: %w", err)
	}
	return nil
}

func (h *GPUControlHub) persistStateLocked() error {
	if h.stateFile == "" {
		return nil
	}
	st := gpuStateFile{
		SchemaVersion: gpuStateSchemaV1, UpdatedAtTs: h.nowSec(), ServerID: h.serverID,
		ServerPrivateKey: func() string {
			s, _ := gpucontrol.EncodePrivateSeed(h.serverPrv)
			return s
		}(),
	}
	for _, s := range h.sites {
		st.Sites = append(st.Sites, s)
	}
	for _, a := range h.agents {
		st.Agents = append(st.Agents, a)
	}
	for _, t := range h.tokens {
		st.Tokens = append(st.Tokens, t)
	}
	sort.Slice(st.Sites, func(i, j int) bool { return st.Sites[i].SiteID < st.Sites[j].SiteID })
	sort.Slice(st.Agents, func(i, j int) bool { return st.Agents[i].AgentID < st.Agents[j].AgentID })
	sort.Slice(st.Tokens, func(i, j int) bool { return st.Tokens[i].Hash < st.Tokens[j].Hash })
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return errors.New("编码 GPU 控制状态失败")
	}
	if err := writeGPUFile0600(h.stateFile, append(raw, '\n')); err != nil {
		return fmt.Errorf("保存 GPU 控制状态失败: %w", err)
	}
	return nil
}

func (h *GPUControlHub) persistInventoryLocked() error {
	if h.invFile == "" {
		return nil
	}
	f := gpuInventoryFile{SchemaVersion: gpuInventorySchemaV1, UpdatedAtTs: h.nowSec(), Inventories: h.inventories}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return errors.New("编码 GPU 库存失败")
	}
	if err := writeGPUFile0600(h.invFile, append(raw, '\n')); err != nil {
		return fmt.Errorf("保存 GPU 库存失败: %w", err)
	}
	return nil
}

func (h *GPUControlHub) appendJournalLocked(entries ...gpuJournalEntry) error {
	for i := range entries {
		entries[i].SchemaVersion = gpuJournalSchemaV1
	}
	if h.journalFile == "" {
		return nil
	}
	f, err := os.OpenFile(h.journalFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_ = f.Chmod(0o600)
	for _, e := range entries {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, err := f.Write(append(raw, '\n')); err != nil {
			return err
		}
	}
	return nil
}

func (h *GPUControlHub) appendAuditLocked(actor, kind, siteID, agentID, opID, outcome, message string) {
	id, err := gpucontrol.NewRandomID("gev_", 8)
	if err != nil {
		id = "gev_unknown"
	}
	ev := gpuAuditEvent{
		ID: id, Ts: h.nowSec(), Actor: gpucontrol.CleanText(actor, 64), Kind: kind,
		SiteID: siteID, AgentID: agentID, OperationID: opID,
		Outcome: gpucontrol.CleanText(outcome, 32), Message: gpucontrol.CleanText(message, 200),
	}
	h.events = append(h.events, ev)
	if len(h.events) > 5000 {
		h.events = h.events[len(h.events)-5000:]
	}
	_ = h.appendJournalLocked(gpuJournalEntry{Kind: "event", Event: &ev})
}

func (h *GPUControlHub) AuditSettingsChange(actor, message string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.appendAuditLocked(actor, "settings_changed", "", "", "", "ok", message)
	return nil
}

func (h *GPUControlHub) agentOnlineLocked(a *gpuAgent, now int64) bool {
	return a != nil && a.RevokedAtTs == 0 && a.LastSeenAtTs > 0 && now-a.LastSeenAtTs <= gpucontrol.OfflineAfterMs/1000
}

func (h *GPUControlHub) activeOperationsLocked(agentID string) int {
	n := 0
	for _, op := range h.operations {
		if op.AgentID == agentID && gpucontrol.IsActiveState(op.State) {
			n++
		}
	}
	return n
}

type gpuOverviewSummary struct {
	Gateways         int     `json:"gateways"`
	OnlineGateways   int     `json:"online_gateways"`
	RevokedGateways  int     `json:"revoked_gateways"`
	Hosts            int     `json:"hosts"`
	OnlineHosts      int     `json:"online_hosts"`
	GPUs             int     `json:"gpus"`
	MinersRunning    int     `json:"miners_running"`
	ActiveOperations int     `json:"active_operations"`
	Finished24h      int     `json:"finished_24h"`
	Succeeded24h     int     `json:"succeeded_24h"`
	SuccessRate      float64 `json:"success_rate"`
}

type gpuOverview struct {
	NowTs                int64                        `json:"now_ts"`
	Summary              gpuOverviewSummary           `json:"summary"`
	Settings             gpuSettingsView              `json:"settings"`
	Gateways             []gpuGatewayView             `json:"gateways"`
	Templates            []gpucontrol.TemplateSummary `json:"templates"`
	ActiveOperationCount int                          `json:"active_operation_count"`
}

type gpuSettingsView struct {
	Enabled                 bool `json:"enabled"`
	TuningEnabled           bool `json:"tuning_enabled"`
	HostRebootEnabled       bool `json:"host_reboot_enabled"`
	MaintenanceWindowActive bool `json:"maintenance_window_active"`
}

type gpuGatewayView struct {
	AgentID          string                       `json:"agent_id"`
	SiteID           string                       `json:"site_id"`
	SiteName         string                       `json:"site_name"`
	Name             string                       `json:"name"`
	ClientVersion    string                       `json:"client_version,omitempty"`
	Capabilities     []string                     `json:"capabilities,omitempty"`
	Templates        []gpucontrol.TemplateSummary `json:"templates,omitempty"`
	EnrolledAtTs     int64                        `json:"enrolled_at_ts"`
	LastSeenAtTs     int64                        `json:"last_seen_at_ts,omitempty"`
	RevokedAtTs      int64                        `json:"revoked_at_ts,omitempty"`
	RevokedReason    string                       `json:"revoked_reason,omitempty"`
	Online           bool                         `json:"online"`
	HostCount        int                          `json:"host_count"`
	OnlineHostCount  int                          `json:"online_host_count"`
	GPUCount         int                          `json:"gpu_count"`
	MinerCount       int                          `json:"miner_count"`
	PureGateway      bool                         `json:"pure_gateway,omitempty"`
	ActiveOperations int                          `json:"active_operations"`
}

type gpuHostView struct {
	gpucontrol.GPUHost
	AgentID      string `json:"agent_id"`
	SiteID       string `json:"site_id"`
	SiteName     string `json:"site_name"`
	AgentName    string `json:"agent_name"`
	AgentOnline  bool   `json:"agent_online"`
	AgentRevoked bool   `json:"agent_revoked"`
	ReportedAtTs int64  `json:"reported_at_ts,omitempty"`
	Stale        bool   `json:"stale"`
}

type gpuOperationView struct {
	ID               string                       `json:"id"`
	Action           string                       `json:"action"`
	Risk             string                       `json:"risk"`
	AgentID          string                       `json:"agent_id"`
	SiteID           string                       `json:"site_id"`
	Targets          []gpucontrol.Target          `json:"targets,omitempty"`
	Params           gpucontrol.OperationParams   `json:"params"`
	AcknowledgedRisk bool                         `json:"acknowledged_risk,omitempty"`
	State            string                       `json:"state"`
	Terminal         bool                         `json:"terminal"`
	Summary          gpucontrol.OperationSummary  `json:"summary"`
	Results          []gpucontrol.OperationResult `json:"results,omitempty"`
	CreatedBy        string                       `json:"created_by"`
	CreatedAtTs      int64                        `json:"created_at_ts"`
	ExpiresAtTs      int64                        `json:"expires_at_ts"`
	DispatchedAtTs   int64                        `json:"dispatched_at_ts,omitempty"`
	StartedAtTs      int64                        `json:"started_at_ts,omitempty"`
	EndedAtTs        int64                        `json:"ended_at_ts,omitempty"`
	UpdatedAtTs      int64                        `json:"updated_at_ts"`
	DeliveryAttempts int                          `json:"delivery_attempts,omitempty"`
	ErrorCode        string                       `json:"error_code,omitempty"`
	Error            string                       `json:"error,omitempty"`
}

func (h *GPUControlHub) gatewayViewLocked(a *gpuAgent, now int64) gpuGatewayView {
	v := gpuGatewayView{
		AgentID: a.AgentID, SiteID: a.SiteID, Name: a.Name, ClientVersion: a.ClientVersion,
		Capabilities: append([]string(nil), a.Capabilities...),
		Templates:    append([]gpucontrol.TemplateSummary(nil), a.TemplateSummaries...),
		EnrolledAtTs: a.EnrolledAtTs, LastSeenAtTs: a.LastSeenAtTs, RevokedAtTs: a.RevokedAtTs,
		RevokedReason: a.RevokedReason, Online: h.agentOnlineLocked(a, now),
		ActiveOperations: h.activeOperationsLocked(a.AgentID),
	}
	if s := h.sites[a.SiteID]; s != nil {
		v.SiteName = s.Name
	}
	if inv := h.inventories[a.AgentID]; inv != nil {
		stale := now-inv.ReportedAtTs > gpucontrol.OfflineAfterMs/1000
		pureOnly := len(inv.Snapshot.Hosts) > 0
		for _, host := range inv.Snapshot.Hosts {
			if gpucontrol.IsPureGatewayHost(host) {
				continue
			}
			pureOnly = false
			v.HostCount++
			v.GPUCount += len(host.GPUs)
			v.MinerCount += len(host.Miners)
			if host.Online && !stale {
				v.OnlineHostCount++
			}
		}
		v.PureGateway = pureOnly
	}
	return v
}

func (h *GPUControlHub) ListGateways(now int64) []gpuGatewayView {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]gpuGatewayView, 0, len(h.agents))
	for _, a := range h.agents {
		out = append(out, h.gatewayViewLocked(a, now))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AgentID < out[j].AgentID })
	return out
}

func (h *GPUControlHub) ListTemplateSummaries() []gpucontrol.TemplateSummary {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	var out []gpucontrol.TemplateSummary
	for _, a := range h.agents {
		if a.RevokedAtTs != 0 {
			continue
		}
		for _, t := range a.TemplateSummaries {
			if seen[t.TemplateID] {
				continue
			}
			seen[t.TemplateID] = true
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TemplateID < out[j].TemplateID })
	return out
}

func (h *GPUControlHub) ListHosts(now int64, agentID string) []gpuHostView {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]gpuHostView, 0)
	for _, a := range h.agents {
		if agentID != "" && a.AgentID != agentID {
			continue
		}
		inv := h.inventories[a.AgentID]
		if inv == nil {
			continue
		}
		siteName := ""
		if s := h.sites[a.SiteID]; s != nil {
			siteName = s.Name
		}
		stale := now-inv.ReportedAtTs > gpucontrol.OfflineAfterMs/1000
		for _, host := range inv.Snapshot.Hosts {
			if gpucontrol.IsPureGatewayHost(host) {
				continue
			}
			v := gpuHostView{
				GPUHost: host, AgentID: a.AgentID, SiteID: a.SiteID, SiteName: siteName, AgentName: a.Name,
				AgentOnline: h.agentOnlineLocked(a, now), AgentRevoked: a.RevokedAtTs != 0,
				ReportedAtTs: inv.ReportedAtTs, Stale: stale,
			}
			if stale {
				v.Online = false
			}
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AgentID != out[j].AgentID {
			return out[i].AgentID < out[j].AgentID
		}
		return out[i].HostID < out[j].HostID
	})
	return out
}

func (h *GPUControlHub) GetHost(now int64, hostID string) (gpuHostView, bool) {
	for _, hst := range h.ListHosts(now, "") {
		if hst.HostID == hostID {
			return hst, true
		}
	}
	return gpuHostView{}, false
}

func (h *GPUControlHub) Overview(now int64) gpuOverview {
	h.mu.Lock()
	h.sweepLocked(now)
	ov := gpuOverview{NowTs: now}
	ov.Gateways = make([]gpuGatewayView, 0, len(h.agents))
	for _, a := range h.agents {
		ov.Gateways = append(ov.Gateways, h.gatewayViewLocked(a, now))
	}
	sort.Slice(ov.Gateways, func(i, j int) bool { return ov.Gateways[i].AgentID < ov.Gateways[j].AgentID })
	for _, g := range ov.Gateways {
		ov.Summary.Gateways++
		if g.RevokedAtTs != 0 {
			ov.Summary.RevokedGateways++
		} else if g.Online {
			ov.Summary.OnlineGateways++
		}
		ov.Summary.Hosts += g.HostCount
		ov.Summary.OnlineHosts += g.OnlineHostCount
		ov.Summary.GPUs += g.GPUCount
		ov.Summary.ActiveOperations += g.ActiveOperations
	}
	for _, inv := range h.inventories {
		stale := now-inv.ReportedAtTs > gpucontrol.OfflineAfterMs/1000
		if stale {
			continue
		}
		for _, host := range inv.Snapshot.Hosts {
			if !host.Online || gpucontrol.IsPureGatewayHost(host) {
				continue
			}
			for _, m := range host.Miners {
				if m.Running {
					ov.Summary.MinersRunning++
				}
			}
		}
	}
	for _, op := range h.operations {
		if gpucontrol.IsTerminalState(op.State) && op.EndedAtTs > 0 && now-op.EndedAtTs <= 86400 {
			ov.Summary.Finished24h++
			if op.State == gpucontrol.StateSucceeded {
				ov.Summary.Succeeded24h++
			}
		}
	}
	if ov.Summary.Finished24h > 0 {
		ov.Summary.SuccessRate = float64(ov.Summary.Succeeded24h) / float64(ov.Summary.Finished24h)
	}
	ov.Settings = gpuSettingsView{
		Enabled: h.enabled, TuningEnabled: h.tuningEnabled, HostRebootEnabled: h.hostRebootEnabled,
		MaintenanceWindowActive: h.maintenanceAllows(now),
	}
	seen := map[string]bool{}
	for _, a := range h.agents {
		if a.RevokedAtTs != 0 {
			continue
		}
		for _, t := range a.TemplateSummaries {
			if !seen[t.TemplateID] {
				seen[t.TemplateID] = true
				ov.Templates = append(ov.Templates, t)
			}
		}
	}
	sort.Slice(ov.Templates, func(i, j int) bool { return ov.Templates[i].TemplateID < ov.Templates[j].TemplateID })
	ov.ActiveOperationCount = ov.Summary.ActiveOperations
	h.mu.Unlock()
	return ov
}

func (h *GPUControlHub) ListAudit(limit int) []gpuAuditEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	out := make([]gpuAuditEvent, 0, limit)
	for i := len(h.events) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, h.events[i])
	}
	return out
}

// IssueEnrollmentToken creates a one-time gct_ enrollment token; only its
// SHA-256 hash is persisted and the plaintext is returned once.
func (h *GPUControlHub) IssueEnrollmentToken(actor string, ttlSec int) (token, siteID string, expiresAtTs int64, err error) {
	if ttlSec == 0 {
		ttlSec = 600
	}
	if ttlSec < 60 || ttlSec > 600 {
		return "", "", 0, errors.New("接入码有效期必须在 60-600 秒之间")
	}
	token, err = gpucontrol.NewEnrollmentToken()
	if err != nil {
		return "", "", 0, err
	}
	now := h.nowSec()
	siteID, err = gpucontrol.NewSiteID()
	if err != nil {
		return "", "", 0, err
	}
	expiresAtTs = now + int64(ttlSec)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sites[siteID] = &gpuSite{SiteID: siteID, Name: "GPU 网关站点", CreatedAtTs: now}
	h.tokens[gpucontrol.HashToken(token)] = &gpuEnrollToken{Hash: gpucontrol.HashToken(token), SiteID: siteID, CreatedAtTs: now, ExpiresAtTs: expiresAtTs}
	if err := h.persistStateLocked(); err != nil {
		delete(h.sites, siteID)
		delete(h.tokens, gpucontrol.HashToken(token))
		return "", "", 0, err
	}
	h.appendAuditLocked(actor, "gpu_enroll_token_issued", siteID, "", "", "ok", "签发 GPU 网关一次性接入码（600 秒内有效）")
	return token, siteID, expiresAtTs, nil
}

func (h *GPUControlHub) RevokeAgent(agentID, actor string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	a := h.agents[agentID]
	if a == nil {
		return &gpuAPIError{Status: 404, Code: "unknown_agent", Message: "GPU 网关不存在"}
	}
	if a.RevokedAtTs != 0 {
		return &gpuAPIError{Status: 409, Code: "agent_already_revoked", Message: "GPU 网关已撤销"}
	}
	a.RevokedAtTs = h.nowSec()
	a.RevokedReason = "revoked_by_admin"
	if err := h.persistStateLocked(); err != nil {
		return err
	}
	h.appendAuditLocked(actor, "gpu_gateway_revoked", a.SiteID, a.AgentID, "", "ok", "撤销 GPU 网关")
	return nil
}
