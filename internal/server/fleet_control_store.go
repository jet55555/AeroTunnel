package server

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"aerotunnel/internal/fleetcontrol"
)

type fleetStateFile struct {
	SchemaVersion    string                  `json:"schema_version"`
	UpdatedAtTs      int64                   `json:"updated_at_ts"`
	ServerID         string                  `json:"server_id"`
	ServerPrivateKey string                  `json:"server_private_key"`
	Sites            []*fleetSite            `json:"sites"`
	Agents           []*fleetAgent           `json:"agents"`
	Tokens           []*fleetEnrollmentToken `json:"tokens"`
}

type fleetInventoryFile struct {
	SchemaVersion string            `json:"schema_version"`
	UpdatedAtTs   int64             `json:"updated_at_ts"`
	Agents        []*fleetInventory `json:"agents"`
}

func fleetControlStorePath(dir, name string) string {
	return filepath.Join(dir, name)
}

func writeFleetFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		_ = os.Chmod(dir, 0o700)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// SetStoreDir loads the control-plane state from dir (creating a new server
// signing identity on first use) and enables atomic persistence. Call it once
// before serving control streams or HTTP requests.
func (h *FleetControlHub) SetStoreDir(dir string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("群控持久化目录不能为空")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建群控数据目录失败: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	h.storeDir = dir
	h.sites = make(map[string]*fleetSite)
	h.agents = make(map[string]*fleetAgent)
	h.tokens = make(map[string]*fleetEnrollmentToken)
	h.inventories = make(map[string]*fleetInventory)
	h.operations = make(map[string]*fleetOperation)
	h.opOrder = nil
	h.events = nil
	h.journalLines = 0
	if err := h.loadStateLocked(true); err != nil {
		return err
	}
	if err := h.loadInventoryLocked(); err != nil {
		return err
	}
	return h.loadJournalLocked()
}

func (h *FleetControlHub) statePathLocked() string {
	return fleetControlStorePath(h.storeDir, "sites-agents.json")
}

func (h *FleetControlHub) inventoryPathLocked() string {
	return fleetControlStorePath(h.storeDir, "inventory.json")
}

func (h *FleetControlHub) journalPathLocked() string {
	return fleetControlStorePath(h.storeDir, "operations.ndjson")
}

func (h *FleetControlHub) loadStateLocked(create bool) error {
	data, err := os.ReadFile(h.statePathLocked())
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("读取群控状态失败: %w", err)
		}
		if !create {
			return nil
		}
		serverID, idErr := fleetcontrol.NewRandomID("fcs_", 8)
		if idErr != nil {
			return idErr
		}
		pub, prv, keyErr := newFleetServerKey()
		if keyErr != nil {
			return fmt.Errorf("生成群控服务端签名密钥失败: %w", keyErr)
		}
		seed, seedErr := fleetcontrol.EncodePrivateSeed(prv)
		if seedErr != nil {
			return seedErr
		}
		h.serverID = serverID
		h.serverPub = pub
		h.serverPrv = prv
		// Persist the identity immediately so a restart keeps the same server
		// public key that enrolled clients pinned.
		tmp := &fleetStateFile{
			SchemaVersion:    fleetStateSchema,
			ServerID:         serverID,
			ServerPrivateKey: seed,
			Sites:            []*fleetSite{},
			Agents:           []*fleetAgent{},
			Tokens:           []*fleetEnrollmentToken{},
		}
		raw, _ := json.MarshalIndent(tmp, "", "  ")
		if err := writeFleetFile(h.statePathLocked(), raw, 0o600); err != nil {
			return fmt.Errorf("保存新的群控服务端身份失败: %w", err)
		}
		return nil
	}
	var st fleetStateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("解析群控状态失败: %w", err)
	}
	if st.SchemaVersion != fleetStateSchema {
		return fmt.Errorf("不支持的群控状态版本: %q", st.SchemaVersion)
	}
	if !fleetcontrol.ValidAgentID(st.ServerID) {
		return errors.New("群控状态缺少有效服务端标识")
	}
	prv, err := fleetcontrol.DecodePrivateSeed(st.ServerPrivateKey)
	if err != nil {
		return fmt.Errorf("群控服务端签名密钥无效: %w", err)
	}
	h.serverID = st.ServerID
	h.serverPrv = prv
	h.serverPub = prv.Public().(ed25519.PublicKey)
	for _, s := range st.Sites {
		if s != nil && fleetcontrol.ValidSiteID(s.ID) {
			cp := *s
			h.sites[cp.ID] = &cp
		}
	}
	for _, a := range st.Agents {
		if a == nil || !fleetcontrol.ValidAgentID(a.AgentID) {
			continue
		}
		cp := *a
		cp.Capabilities = cleanCapabilities(cp.Capabilities)
		h.agents[cp.AgentID] = &cp
	}
	for _, t := range st.Tokens {
		if t != nil && t.Hash != "" {
			cp := *t
			h.tokens[cp.Hash] = &cp
		}
	}
	return nil
}

func (h *FleetControlHub) stateSnapshotLocked() *fleetStateFile {
	st := &fleetStateFile{
		SchemaVersion:    fleetStateSchema,
		UpdatedAtTs:      h.nowMs(),
		ServerID:         h.serverID,
		ServerPrivateKey: fleetcontrol.EncodeKey(h.serverPrv.Seed()),
		Sites:            make([]*fleetSite, 0, len(h.sites)),
		Agents:           make([]*fleetAgent, 0, len(h.agents)),
		Tokens:           make([]*fleetEnrollmentToken, 0, len(h.tokens)),
	}
	for _, id := range h.sortedSiteIDsLocked() {
		cp := *h.sites[id]
		st.Sites = append(st.Sites, &cp)
	}
	for _, id := range h.sortedAgentIDsLocked() {
		cp := *h.agents[id]
		cp.Capabilities = append([]string(nil), cp.Capabilities...)
		st.Agents = append(st.Agents, &cp)
	}
	hashes := make([]string, 0, len(h.tokens))
	for hash := range h.tokens {
		hashes = append(hashes, hash)
	}
	sort.Strings(hashes)
	for _, hash := range hashes {
		cp := *h.tokens[hash]
		st.Tokens = append(st.Tokens, &cp)
	}
	return st
}

func (h *FleetControlHub) persistStateLocked() error {
	raw, err := json.MarshalIndent(h.stateSnapshotLocked(), "", "  ")
	if err != nil {
		return err
	}
	if err := writeFleetFile(h.statePathLocked(), raw, 0o600); err != nil {
		return fmt.Errorf("保存群控状态失败: %w", err)
	}
	return nil
}

func (h *FleetControlHub) persistInventoryLocked() error {
	st := &fleetInventoryFile{
		SchemaVersion: fleetInventorySchema,
		UpdatedAtTs:   h.nowMs(),
		Agents:        make([]*fleetInventory, 0, len(h.inventories)),
	}
	ids := make([]string, 0, len(h.inventories))
	for id := range h.inventories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		inv := h.inventories[id]
		cp := &fleetInventory{
			AgentID:      inv.AgentID,
			ReportedAtTs: inv.ReportedAtTs,
			Digest:       inv.Digest,
			Snapshot: fleetcontrol.InventorySnapshot{
				CapturedAtTs: inv.Snapshot.CapturedAtTs,
				Miners:       append([]fleetcontrol.InventoryMiner(nil), inv.Snapshot.Miners...),
			},
		}
		st.Agents = append(st.Agents, cp)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFleetFile(h.inventoryPathLocked(), raw, 0o600); err != nil {
		return fmt.Errorf("保存群控库存失败: %w", err)
	}
	return nil
}

func (h *FleetControlHub) loadInventoryLocked() error {
	data, err := os.ReadFile(h.inventoryPathLocked())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取群控库存失败: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var st fleetInventoryFile
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("解析群控库存失败: %w", err)
	}
	if st.SchemaVersion != fleetInventorySchema {
		return fmt.Errorf("不支持的群控库存版本: %q", st.SchemaVersion)
	}
	for _, inv := range st.Agents {
		if inv == nil || !fleetcontrol.ValidAgentID(inv.AgentID) {
			continue
		}
		if _, ok := h.agents[inv.AgentID]; !ok {
			continue
		}
		cp := *inv
		cp.Snapshot.Miners = append([]fleetcontrol.InventoryMiner(nil), inv.Snapshot.Miners...)
		h.inventories[cp.AgentID] = &cp
		if a := h.agents[cp.AgentID]; a != nil && a.LastInventoryAtTs == 0 {
			a.LastInventoryAtTs = cp.ReportedAtTs
			a.InventoryDigest = cp.Digest
		}
	}
	return nil
}

func encodeFleetJournalLine(entry fleetJournalEntry) ([]byte, error) {
	raw, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func (h *FleetControlHub) appendJournalEntriesLocked(entries ...fleetJournalEntry) error {
	if len(entries) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, entry := range entries {
		entry.SchemaVersion = fleetJournalSchema
		line, err := encodeFleetJournalLine(entry)
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	if h.storeDir == "" {
		return errors.New("群控存储目录未初始化")
	}
	f, err := os.OpenFile(h.journalPathLocked(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("打开群控任务日志失败: %w", err)
	}
	_ = f.Chmod(0o600)
	_, werr := f.Write(buf.Bytes())
	if werr == nil {
		werr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil {
		return fmt.Errorf("追加群控任务日志失败: %w", werr)
	}
	if cerr != nil {
		return fmt.Errorf("关闭群控任务日志失败: %w", cerr)
	}
	h.journalLines += len(entries)
	if h.journalLines > fleetMaxAuditEvents {
		if err := h.compactJournalLocked(); err != nil {
			return err
		}
	}
	return nil
}

func (h *FleetControlHub) appendOperationLocked(op *fleetOperation) error {
	cp := *op
	cp.Targets = append([]string(nil), op.Targets...)
	cp.Results = append([]fleetcontrol.OperationResult(nil), op.Results...)
	return h.appendJournalEntriesLocked(fleetJournalEntry{Kind: "operation", Operation: &cp})
}

func (h *FleetControlHub) sortedOperationIDsLocked() []string {
	return append([]string(nil), h.opOrder...)
}

func (h *FleetControlHub) compactionEntriesLocked() []fleetJournalEntry {
	entries := make([]fleetJournalEntry, 0, len(h.operations)+len(h.events))
	for _, id := range h.sortedOperationIDsLocked() {
		op := h.operations[id]
		cp := *op
		cp.Targets = append([]string(nil), op.Targets...)
		cp.Results = append([]fleetcontrol.OperationResult(nil), op.Results...)
		cp.Params = fleetcontrol.ClonePayload(op.Params)
		cp.ParamsPreview = fleetcontrol.ClonePayload(op.ParamsPreview)
		entries = append(entries, fleetJournalEntry{SchemaVersion: fleetJournalSchema, Kind: "operation", Operation: &cp})
	}
	for i := range h.events {
		cp := h.events[i]
		entries = append(entries, fleetJournalEntry{SchemaVersion: fleetJournalSchema, Kind: "event", Event: &cp})
	}
	return entries
}

func (h *FleetControlHub) compactJournalLocked() error {
	var buf bytes.Buffer
	entries := h.compactionEntriesLocked()
	for _, entry := range entries {
		line, err := encodeFleetJournalLine(entry)
		if err != nil {
			return err
		}
		buf.Write(line)
	}
	if err := writeFleetFile(h.journalPathLocked(), buf.Bytes(), 0o600); err != nil {
		return fmt.Errorf("压缩群控任务日志失败: %w", err)
	}
	h.journalLines = len(entries)
	return nil
}

func (h *FleetControlHub) loadJournalLocked() error {
	f, err := os.Open(h.journalPathLocked())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("读取群控任务日志失败: %w", err)
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		line, readErr := fleetcontrol.ReadLine(br, fleetcontrol.MaxControlLine)
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if errors.Is(readErr, fleetcontrol.ErrLineTooLong) {
				return errors.New("群控任务日志行超过大小上限")
			}
			// A trailing line without a newline is a crash-truncated append.
			// It is safe to drop because the previous durable state remains.
			if strings.Contains(readErr.Error(), "未以换行结束") {
				break
			}
			return fmt.Errorf("读取群控任务日志失败: %w", readErr)
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var entry fleetJournalEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			return fmt.Errorf("解析群控任务日志失败: %w", err)
		}
		if entry.SchemaVersion != fleetJournalSchema {
			return fmt.Errorf("不支持的群控任务日志版本: %q", entry.SchemaVersion)
		}
		h.journalLines++
		switch entry.Kind {
		case "operation":
			if entry.Operation == nil || !fleetcontrol.ValidOperationID(entry.Operation.ID) {
				continue
			}
			cp := *entry.Operation
			cp.Targets = append([]string(nil), entry.Operation.Targets...)
			cp.Results = append([]fleetcontrol.OperationResult(nil), entry.Operation.Results...)
			cp.Params = fleetcontrol.ClonePayload(entry.Operation.Params)
			cp.ParamsPreview = fleetcontrol.ClonePayload(entry.Operation.ParamsPreview)
			if _, exists := h.operations[cp.ID]; !exists {
				h.opOrder = append(h.opOrder, cp.ID)
			}
			h.operations[cp.ID] = &cp
		case "event":
			if entry.Event != nil {
				h.events = append(h.events, *entry.Event)
			}
		}
	}
	sort.SliceStable(h.opOrder, func(i, j int) bool {
		a, b := h.operations[h.opOrder[i]], h.operations[h.opOrder[j]]
		if a == nil || b == nil {
			return false
		}
		if a.CreatedAtTs != b.CreatedAtTs {
			return a.CreatedAtTs < b.CreatedAtTs
		}
		return a.ID < b.ID
	})
	h.trimHistoryLocked(h.nowMs())
	return nil
}
