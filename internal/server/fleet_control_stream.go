package server

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"aerotunnel/internal/fleetcontrol"
)

type fleetEnrollTokenInfo struct {
	Token       string
	SiteID      string
	ExpiresAtTs int64
}

func decodeStrictJSONBytes(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("JSON 含多余内容")
		}
		return err
	}
	return nil
}

func (h *FleetControlHub) makeReplyLocked(requestID, typ string, ok bool, code, message string, payload any) fleetcontrol.Reply {
	r := fleetcontrol.Reply{
		Protocol: fleetcontrol.Protocol, Type: typ, OK: ok,
		ErrorCode: code, Error: message, RequestID: requestID, ServerID: h.serverID,
	}
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			r.OK = false
			r.ErrorCode = "encode_failed"
			r.Error = "服务端编码响应失败"
		} else {
			r.Payload = raw
		}
	}
	if err := fleetcontrol.SignReply(h.serverPrv, &r); err != nil {
		r.OK = false
		r.ErrorCode = "sign_failed"
		r.Error = "服务端签名失败"
		r.Signature = ""
		_ = fleetcontrol.SignReply(h.serverPrv, &r)
	}
	return r
}

func (h *FleetControlHub) errorReply(requestID, code, message string) fleetcontrol.Reply {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.makeReplyLocked(requestID, "error", false, code, message, nil)
}

func writeFleetReply(conn net.Conn, reply fleetcontrol.Reply) {
	raw, err := json.Marshal(reply)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(raw, '\n'))
}

// HandleStream reads the first envelope from a fresh private Mux stream and
// serves one fleet-control exchange.
func (h *FleetControlHub) HandleStream(conn net.Conn) {
	if conn == nil {
		return
	}
	br := bufio.NewReaderSize(conn, 32*1024)
	line, err := fleetcontrol.ReadLine(br, fleetcontrol.MaxControlLine)
	if err != nil {
		_ = conn.Close()
		return
	}
	h.HandleStreamWithReader(conn, br, line)
}

// HandleStreamWithReader serves a stream whose first line was already consumed
// by the targetPort 0 compatibility router. The buffered reader remains the
// source for subsequent lines.
func (h *FleetControlHub) HandleStreamWithReader(conn net.Conn, br *bufio.Reader, firstLine []byte) {
	if conn == nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	var env fleetcontrol.Envelope
	if err := decodeStrictJSONBytes(bytes.TrimSpace(firstLine), &env); err != nil {
		writeFleetReply(conn, h.errorReply("", "invalid_envelope", "控制信封 JSON 无效"))
		return
	}
	if env.Protocol != fleetcontrol.Protocol {
		writeFleetReply(conn, h.errorReply(env.RequestID, "unsupported_protocol", "不支持的群控协议版本"))
		return
	}
	if ok, code, msg := checkLicenseFeature(h.licenseManager(), featureFleetASIC); !ok {
		writeFleetReply(conn, h.errorReply(env.RequestID, code, msg))
		return
	}
	switch env.Type {
	case fleetcontrol.TypeChallenge:
		h.handleChallengeFlow(conn, br, env)
	case fleetcontrol.TypeEnroll:
		h.handleEnroll(conn, env)
	case fleetcontrol.TypeSync, fleetcontrol.TypeUnenroll:
		writeFleetReply(conn, h.errorReply(env.RequestID, "challenge_required", "签名请求必须先获取一次性 challenge"))
	default:
		writeFleetReply(conn, h.errorReply(env.RequestID, "unsupported_type", "不支持的控制信封类型"))
	}
}

func (h *FleetControlHub) handleChallengeFlow(conn net.Conn, br *bufio.Reader, first fleetcontrol.Envelope) {
	if !fleetcontrol.ValidAgentID(first.AgentID) || !fleetcontrol.ValidRequestID(first.RequestID) {
		writeFleetReply(conn, h.errorReply(first.RequestID, "invalid_envelope", "challenge 请求字段无效"))
		return
	}
	h.mu.Lock()
	agent := h.agents[first.AgentID]
	if agent == nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(first.RequestID, "unknown_agent", "代理未纳管或凭据不存在"))
		return
	}
	if agent.RevokedAtTs != 0 {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(first.RequestID, "agent_revoked", "代理凭据已被撤销，请重新纳管"))
		return
	}
	h.mu.Unlock()

	challenge, err := fleetcontrol.NewChallenge()
	if err != nil {
		writeFleetReply(conn, h.errorReply(first.RequestID, "challenge_failed", "服务端生成 challenge 失败"))
		return
	}
	expires := h.nowMs() + fleetcontrol.ChallengeTTLSec*1000
	h.mu.Lock()
	reply := h.makeReplyLocked(first.RequestID, "challenge", true, "", "", fleetcontrol.ChallengeReply{
		Challenge: challenge, ExpiresTs: expires, ServerID: h.serverID,
	})
	h.mu.Unlock()
	writeFleetReply(conn, reply)

	line, err := fleetcontrol.ReadLine(br, fleetcontrol.MaxControlLine)
	if err != nil {
		return
	}
	if h.nowMs() > expires {
		writeFleetReply(conn, h.errorReply(first.RequestID, "challenge_expired", "challenge 已过期"))
		return
	}
	var second fleetcontrol.Envelope
	if err := decodeStrictJSONBytes(bytes.TrimSpace(line), &second); err != nil {
		writeFleetReply(conn, h.errorReply(first.RequestID, "invalid_envelope", "控制信封 JSON 无效"))
		return
	}
	if second.Protocol != fleetcontrol.Protocol || second.AgentID != first.AgentID || second.Challenge != challenge ||
		!fleetcontrol.ValidRequestID(second.RequestID) {
		writeFleetReply(conn, h.errorReply(second.RequestID, "challenge_mismatch", "challenge 或代理标识不匹配"))
		return
	}
	if second.Type != fleetcontrol.TypeSync && second.Type != fleetcontrol.TypeUnenroll {
		writeFleetReply(conn, h.errorReply(second.RequestID, "unsupported_type", "challenge 仅可用于 sync 或 unenroll"))
		return
	}
	pub, err := fleetcontrol.DecodePublicKey(agent.PublicKey)
	if err != nil || !fleetcontrol.VerifyEnvelope(pub, second) {
		writeFleetReply(conn, h.errorReply(second.RequestID, "invalid_signature", "请求签名校验失败"))
		return
	}
	if second.Type == fleetcontrol.TypeSync {
		h.handleSync(conn, agent, second)
		return
	}
	h.handleUnenroll(conn, agent, second)
}

func (h *FleetControlHub) handleEnroll(conn net.Conn, env fleetcontrol.Envelope) {
	if env.AgentID != "" || !fleetcontrol.ValidRequestID(env.RequestID) {
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_envelope", "纳管信封字段无效"))
		return
	}
	var req fleetcontrol.EnrollRequest
	if err := decodeStrictJSONBytes(env.Payload, &req); err != nil {
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_payload", "纳管请求格式无效"))
		return
	}
	req.Token = strings.TrimSpace(req.Token)
	if !fleetcontrol.ValidEnrollmentToken(req.Token) {
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_enrollment_token", "接入码无效、已使用或已过期"))
		return
	}
	pub, err := fleetcontrol.DecodePublicKey(req.PublicKey)
	if err != nil || !fleetcontrol.VerifyEnvelope(pub, env) {
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_signature", "纳管请求签名校验失败"))
		return
	}
	req.AgentName = cleanAgentName(req.AgentName)
	req.ClientVersion = fleetcontrol.CleanText(req.ClientVersion, 64)
	tokenHash := fleetcontrol.HashToken(req.Token)

	h.mu.Lock()
	now := h.nowMs()
	tok := h.tokens[tokenHash]
	if tok == nil || tok.UsedAtTs != 0 {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_enrollment_token", "接入码无效、已使用或已过期"))
		return
	}
	if tok.ExpiresAtTs <= now {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "enrollment_token_expired", "接入码已过期，请由管理员重新生成"))
		return
	}
	site := h.sites[tok.SiteID]
	if site == nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_enrollment_token", "接入码无效、已使用或已过期"))
		return
	}
	var agentID string
	for {
		agentID, err = fleetcontrol.NewRandomID("fca_", 12)
		if err != nil {
			h.mu.Unlock()
			writeFleetReply(conn, h.errorReply(env.RequestID, "enroll_failed", "服务端生成代理标识失败"))
			return
		}
		if h.agents[agentID] == nil {
			break
		}
	}
	agent := &fleetAgent{
		AgentID: agentID, SiteID: site.ID, Name: req.AgentName, ClientVersion: req.ClientVersion,
		PublicKey: req.PublicKey, Capabilities: []string{fleetcontrol.ActionRefresh}, EnrolledAtTs: now,
	}
	tok.UsedAtTs = now
	h.agents[agent.AgentID] = agent
	if err := h.persistStateLocked(); err != nil {
		delete(h.agents, agent.AgentID)
		tok.UsedAtTs = 0
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "persist_failed", "服务端保存纳管状态失败"))
		return
	}
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: "client", Kind: "agent_enrolled", SiteID: site.ID,
		AgentID: agent.AgentID, Outcome: "enrolled", Message: "站点代理使用一次性接入码完成纳管",
	}
	_ = h.appendJournalEntriesLocked(eventEntry(ev))
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	reply := h.makeReplyLocked(env.RequestID, "enrolled", true, "", "", fleetcontrol.EnrollReply{
		AgentID: agent.AgentID, SiteID: site.ID, SiteName: site.Name,
		ServerID: h.serverID, ServerPublicKey: fleetcontrol.EncodeKey(h.serverPub),
		HeartbeatSec: fleetcontrol.HeartbeatSec,
	})
	h.mu.Unlock()
	writeFleetReply(conn, reply)
}

func inventoryDigest(snap *fleetcontrol.InventorySnapshot) string {
	if snap == nil {
		return ""
	}
	raw, _ := json.Marshal(snap.Miners)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (h *FleetControlHub) handleSync(conn net.Conn, agent *fleetAgent, env fleetcontrol.Envelope) {
	var req fleetcontrol.SyncRequest
	if err := decodeStrictJSONBytes(env.Payload, &req); err != nil {
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_payload", "同步请求格式无效"))
		return
	}
	req.AgentVersion = fleetcontrol.CleanText(req.AgentVersion, 64)
	var normInv *fleetcontrol.InventorySnapshot
	if req.Inventory != nil {
		var err error
		normInv, err = fleetcontrol.NormalizeInventory(req.Inventory)
		if err != nil {
			writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_inventory", err.Error()))
			return
		}
	}
	h.mu.Lock()
	now := h.nowMs()
	cur := h.agents[agent.AgentID]
	if cur == nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "unknown_agent", "代理未纳管或凭据不存在"))
		return
	}
	if cur.RevokedAtTs != 0 {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "agent_revoked", "代理凭据已被撤销，请重新纳管"))
		return
	}
	if err := h.flushSweepLocked(now); err != nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "persist_failed", "服务端保存任务超时状态失败"))
		return
	}
	accepted, updateEntries, err := h.applyOperationUpdatesLocked(cur, req.Updates, now)
	if err != nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "invalid_update", err.Error()))
		return
	}
	cur.LastSeenAtTs = now
	if req.AgentVersion != "" {
		cur.ClientVersion = req.AgentVersion
	}
	cur.Capabilities = cleanCapabilities(req.Capabilities)
	cur.PoolTemplates = cleanPoolTemplateSummaries(req.PoolTemplates)
	inventoryChanged := false
	if normInv != nil {
		if normInv.CapturedAtTs <= 0 {
			normInv.CapturedAtTs = now
		}
		h.inventories[cur.AgentID] = &fleetInventory{
			AgentID: cur.AgentID, ReportedAtTs: now, Digest: inventoryDigest(normInv), Snapshot: *normInv,
		}
		cur.LastInventoryAtTs = now
		cur.InventoryDigest = inventoryDigest(normInv)
		inventoryChanged = true
	}
	pendingOp, dispatchChanged := h.selectDispatchLocked(cur, now)
	entries := append([]fleetJournalEntry{}, updateEntries...)
	if dispatchChanged {
		entries = append(entries, operationEntry(pendingOp))
	}
	if len(entries) > 0 {
		if err := h.appendJournalEntriesLocked(entries...); err != nil {
			h.mu.Unlock()
			writeFleetReply(conn, h.errorReply(env.RequestID, "persist_failed", "服务端保存任务状态失败"))
			return
		}
	}
	if err := h.persistStateLocked(); err != nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "persist_failed", "服务端保存代理状态失败"))
		return
	}
	if inventoryChanged {
		if err := h.persistInventoryLocked(); err != nil {
			h.mu.Unlock()
			writeFleetReply(conn, h.errorReply(env.RequestID, "persist_failed", "服务端保存库存失败"))
			return
		}
	}
	sr := fleetcontrol.SyncReply{
		NowTs: now, HeartbeatSec: fleetcontrol.HeartbeatSec, Accepted: accepted,
	}
	if pendingOp != nil && (pendingOp.State == fleetcontrol.StateDispatched) {
		dispatchParams := fleetcontrol.ClonePayload(pendingOp.Params)
		if pendingOp.SealedParams != "" {
			plain, openErr := h.openSensitiveLocked(pendingOp.SealedParams)
			if openErr != nil {
				h.mu.Unlock()
				writeFleetReply(conn, h.errorReply(env.RequestID, "secret_open_failed", "服务端解密任务参数失败"))
				return
			}
			dispatchParams = json.RawMessage(plain)
		}
		sr.Pending = []fleetcontrol.OperationDispatch{{
			ID: pendingOp.ID, Action: pendingOp.Action, Targets: append([]string(nil), pendingOp.Targets...),
			Params:      dispatchParams,
			CreatedAtTs: pendingOp.CreatedAtTs, ExpiresAtTs: pendingOp.ExpiresAtTs,
		}}
	}
	reply := h.makeReplyLocked(env.RequestID, "synced", true, "", "", sr)
	h.mu.Unlock()
	writeFleetReply(conn, reply)
}

func (h *FleetControlHub) applyOperationUpdatesLocked(agent *fleetAgent, updates []fleetcontrol.OperationUpdate, now int64) ([]string, []fleetJournalEntry, error) {
	accepted := make([]string, 0, len(updates))
	staged := make(map[string]*fleetOperation)
	var events []fleetAuditEvent
	for _, u := range updates {
		id := strings.TrimSpace(u.ID)
		if !fleetcontrol.ValidOperationID(id) {
			return nil, nil, errors.New("任务 ID 无效")
		}
		op := staged[id]
		if op == nil {
			op = h.operationCopyLocked(id)
		}
		if op == nil || op.AgentID != agent.AgentID {
			return nil, nil, errors.New("任务不存在或不属于当前代理")
		}
		if fleetcontrol.IsTerminalState(op.State) {
			accepted = append(accepted, id)
			continue
		}
		switch u.State {
		case fleetcontrol.StateRunning:
			if op.State != fleetcontrol.StateDispatched && op.State != fleetcontrol.StateRunning {
				return nil, nil, errors.New("任务当前状态不能转为 running")
			}
			if op.State != fleetcontrol.StateRunning {
				op.State = fleetcontrol.StateRunning
				op.StartedAtTs = now
				op.UpdatedAtTs = now
				evID, _ := fleetcontrol.NewRandomID("ev_", 8)
				events = append(events, fleetAuditEvent{
					ID: evID, Ts: now, Actor: "client", Kind: "operation_started", SiteID: op.SiteID,
					AgentID: op.AgentID, OperationID: op.ID, Outcome: op.State, Message: "站点代理开始执行只读刷新",
				})
			}
		case fleetcontrol.StateInterrupted:
			if op.State != fleetcontrol.StateDispatched && op.State != fleetcontrol.StateRunning {
				return nil, nil, errors.New("任务当前状态不能转为 interrupted")
			}
			op.State = fleetcontrol.StateInterrupted
			op.ErrorCode = "interrupted"
			op.Error = "代理进程重启或本地执行中断；不会自动重跑"
			op.EndedAtTs = now
			op.UpdatedAtTs = now
			op.SealedParams = ""
			evID, _ := fleetcontrol.NewRandomID("ev_", 8)
			events = append(events, fleetAuditEvent{
				ID: evID, Ts: now, Actor: "client", Kind: "operation_finished", SiteID: op.SiteID,
				AgentID: op.AgentID, OperationID: op.ID, Outcome: op.State, Message: "代理上报执行中断，未自动重跑",
			})
		case fleetcontrol.StateSucceeded, fleetcontrol.StatePartial, fleetcontrol.StateFailed:
			if op.State != fleetcontrol.StateDispatched && op.State != fleetcontrol.StateRunning {
				return nil, nil, errors.New("任务当前状态不能接收执行结果")
			}
			var sum fleetcontrol.OperationSummary
			var state string
			var final []fleetcontrol.OperationResult
			if op.Action == fleetcontrol.ActionScan {
				state = u.State
				if state != fleetcontrol.StateSucceeded && state != fleetcontrol.StatePartial && state != fleetcontrol.StateFailed {
					state = fleetcontrol.StateFailed
				}
				final = sanitizeUntargetedResults(u.Results)
				if len(final) == 0 {
					status := fleetcontrol.ResultOK
					code := "scan_complete"
					if state == fleetcontrol.StateFailed {
						status, code = fleetcontrol.ResultFailed, "scan_failed"
					}
					final = []fleetcontrol.OperationResult{{IP: "scan", Status: status, Code: code, Message: "网段扫描结束"}}
				}
				sum.Total = len(final)
				for _, r := range final {
					switch r.Status {
					case fleetcontrol.ResultOK:
						sum.OK++
					case fleetcontrol.ResultSkipped:
						sum.Skipped++
					default:
						sum.Failed++
					}
				}
			} else {
				var err error
				sum, state, final, err = fleetcontrol.SummarizeResults(op.Targets, u.Results)
				if err != nil {
					return nil, nil, err
				}
			}
			op.Summary = sum
			op.State = state
			op.Results = final
			op.EndedAtTs = now
			op.UpdatedAtTs = now
			op.SealedParams = ""
			if state != fleetcontrol.StateSucceeded {
				op.ErrorCode = "partial_failure"
				if state == fleetcontrol.StateFailed {
					op.ErrorCode = "action_failed"
					if op.Action == fleetcontrol.ActionRefresh {
						op.ErrorCode = "refresh_failed"
					}
				}
				op.Error = "部分或全部目标执行失败，详见逐台结果"
			} else {
				op.ErrorCode = ""
				op.Error = ""
			}
			evID, _ := fleetcontrol.NewRandomID("ev_", 8)
			events = append(events, fleetAuditEvent{
				ID: evID, Ts: now, Actor: "client", Kind: "operation_finished", SiteID: op.SiteID,
				AgentID: op.AgentID, OperationID: op.ID, Outcome: state,
				Message: fmt.Sprintf("任务完成：成功 %d / 失败 %d / 跳过 %d（共 %d）", sum.OK, sum.Failed, sum.Skipped, sum.Total),
			})
		default:
			return nil, nil, errors.New("不支持的任务更新状态")
		}
		staged[id] = op
		accepted = append(accepted, id)
	}
	if len(staged) > 0 {
		for id, op := range staged {
			h.operations[id] = op
		}
		for _, ev := range events {
			h.events = append(h.events, ev)
		}
		h.trimHistoryLocked(now)
	}
	entries := make([]fleetJournalEntry, 0, len(staged)+len(events))
	for _, id := range h.opOrder {
		if op := staged[id]; op != nil {
			entries = append(entries, operationEntry(op))
		}
	}
	for _, ev := range events {
		entries = append(entries, eventEntry(ev))
	}
	return accepted, entries, nil
}

func (h *FleetControlHub) selectDispatchLocked(agent *fleetAgent, now int64) (*fleetOperation, bool) {
	for _, id := range h.opOrder {
		op := h.operations[id]
		if op == nil || op.AgentID != agent.AgentID || !fleetcontrol.IsActiveState(op.State) {
			continue
		}
		if op.State == fleetcontrol.StateRunning {
			return nil, false
		}
		if op.State == fleetcontrol.StateQueued {
			op.State = fleetcontrol.StateDispatched
			op.DispatchedAtTs = now
			op.LastDeliveryAtTs = now
			op.UpdatedAtTs = now
			op.DeliveryAttempts++
			return h.operationCopyLocked(op.ID), true
		}
		if op.State == fleetcontrol.StateDispatched && now-op.LastDeliveryAtTs >= fleetcontrol.LeaseAfterMs && now < op.ExpiresAtTs {
			op.LastDeliveryAtTs = now
			op.UpdatedAtTs = now
			op.DeliveryAttempts++
			return h.operationCopyLocked(op.ID), true
		}
		return nil, false
	}
	return nil, false
}

func sanitizeUntargetedResults(in []fleetcontrol.OperationResult) []fleetcontrol.OperationResult {
	out := make([]fleetcontrol.OperationResult, 0, len(in))
	for _, r := range in {
		if len(out) >= 64 {
			break
		}
		ip := fleetcontrol.CleanText(r.IP, 64)
		if ip == "" {
			ip = "scan"
		}
		switch r.Status {
		case fleetcontrol.ResultOK, fleetcontrol.ResultFailed, fleetcontrol.ResultSkipped:
		default:
			continue
		}
		r.IP = ip
		r.Code = fleetcontrol.CleanText(r.Code, 48)
		r.Message = fleetcontrol.CleanText(r.Message, fleetcontrol.MaxTextRunes)
		out = append(out, r)
	}
	return out
}

func (h *FleetControlHub) handleUnenroll(conn net.Conn, agent *fleetAgent, env fleetcontrol.Envelope) {
	h.mu.Lock()
	now := h.nowMs()
	cur := h.agents[agent.AgentID]
	if cur == nil {
		h.mu.Unlock()
		writeFleetReply(conn, h.errorReply(env.RequestID, "unknown_agent", "代理未纳管或凭据不存在"))
		return
	}
	if cur.RevokedAtTs == 0 {
		cur.RevokedAtTs = now
		cur.RevokedReason = "client_unenrolled"
		evID, _ := fleetcontrol.NewRandomID("ev_", 8)
		ev := fleetAuditEvent{
			ID: evID, Ts: now, Actor: "client", Kind: "agent_unenrolled", SiteID: cur.SiteID,
			AgentID: cur.AgentID, Outcome: "revoked", Message: "客户端解除纳管并通知服务端撤销凭据",
		}
		if err := h.persistStateLocked(); err != nil {
			cur.RevokedAtTs = 0
			cur.RevokedReason = ""
			h.mu.Unlock()
			writeFleetReply(conn, h.errorReply(env.RequestID, "persist_failed", "服务端保存撤销状态失败"))
			return
		}
		_ = h.appendJournalEntriesLocked(eventEntry(ev))
		h.events = append(h.events, ev)
		h.trimHistoryLocked(now)
	}
	reply := h.makeReplyLocked(env.RequestID, "unenrolled", true, "", "", nil)
	h.mu.Unlock()
	writeFleetReply(conn, reply)
}

// IssueEnrollmentToken creates a one-time, short-lived enrollment token. The
// plaintext token is returned once and only its SHA-256 hash is stored.
func (h *FleetControlHub) IssueEnrollmentToken(siteName string, ttlSec int, actor string) (fleetEnrollTokenInfo, error) {
	if ttlSec <= 0 {
		ttlSec = 600
	}
	if ttlSec < 60 {
		ttlSec = 60
	}
	if ttlSec > 600 {
		ttlSec = 600
	}
	rawToken, hash, err := fleetcontrol.NewEnrollmentToken()
	if err != nil {
		return fleetEnrollTokenInfo{}, err
	}
	siteID, err := fleetcontrol.NewRandomID("site_", 8)
	if err != nil {
		return fleetEnrollTokenInfo{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.nowMs()
	for h.sites[siteID] != nil {
		siteID, err = fleetcontrol.NewRandomID("site_", 8)
		if err != nil {
			return fleetEnrollTokenInfo{}, err
		}
	}
	site := &fleetSite{ID: siteID, Name: cleanSiteName(siteName), CreatedAtTs: now}
	tok := &fleetEnrollmentToken{Hash: hash, SiteID: siteID, CreatedAtTs: now, ExpiresAtTs: now + int64(ttlSec)*1000}
	h.sites[siteID] = site
	h.tokens[hash] = tok
	if err := h.persistStateLocked(); err != nil {
		delete(h.sites, siteID)
		delete(h.tokens, hash)
		return fleetEnrollTokenInfo{}, fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: actor, Kind: "enrollment_token_issued", SiteID: siteID,
		Outcome: "issued", Message: fmt.Sprintf("生成一次性站点接入码（%d 秒有效）", ttlSec),
	}
	_ = h.appendJournalEntriesLocked(eventEntry(ev))
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return fleetEnrollTokenInfo{Token: rawToken, SiteID: siteID, ExpiresAtTs: tok.ExpiresAtTs}, nil
}

// PurgeRevokedAgent removes a revoked agent's record, cached inventory, tokens
// and (when no other agent uses it) its site. Active operations block purge.
func (h *FleetControlHub) PurgeRevokedAgent(agentID, actor string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := strings.TrimSpace(agentID)
	agent := h.agents[id]
	if agent == nil {
		return fleetErr(http.StatusNotFound, "agent_not_found", "未找到该站点代理")
	}
	if agent.RevokedAtTs == 0 {
		return fleetErr(http.StatusConflict, "agent_not_revoked", "仅可清理已撤销的代理记录")
	}
	if h.activeOperationLocked(id) != nil {
		return fleetErr(http.StatusConflict, "agent_busy", "该代理仍有进行中的任务，暂不能清理")
	}
	now := h.nowMs()
	siteID := agent.SiteID
	delete(h.agents, id)
	delete(h.inventories, id)
	siteStillUsed := false
	for _, a := range h.agents {
		if a != nil && a.SiteID == siteID {
			siteStillUsed = true
			break
		}
	}
	if !siteStillUsed {
		delete(h.sites, siteID)
		for hash, tok := range h.tokens {
			if tok != nil && tok.SiteID == siteID {
				delete(h.tokens, hash)
			}
		}
	}
	if err := h.persistInventoryLocked(); err != nil {
		return fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	if err := h.persistStateLocked(); err != nil {
		return fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: actor, Kind: "agent_purged", SiteID: siteID,
		AgentID: id, Outcome: "purged", Message: "清理已撤销站点代理记录及其缓存库存",
	}
	_ = h.appendJournalEntriesLocked(eventEntry(ev))
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return nil
}

// RevokeAgent immediately rejects future control exchanges from an agent.
func (h *FleetControlHub) RevokeAgent(agentID, actor string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	agent := h.agents[strings.TrimSpace(agentID)]
	if agent == nil {
		return fleetErr(http.StatusNotFound, "agent_not_found", "未找到该站点代理")
	}
	if agent.RevokedAtTs != 0 {
		return nil
	}
	now := h.nowMs()
	agent.RevokedAtTs = now
	agent.RevokedReason = "admin_revoked"
	if err := h.persistStateLocked(); err != nil {
		agent.RevokedAtTs = 0
		agent.RevokedReason = ""
		return fleetErr(http.StatusServiceUnavailable, "persist_failed", err.Error())
	}
	evID, _ := fleetcontrol.NewRandomID("ev_", 8)
	ev := fleetAuditEvent{
		ID: evID, Ts: now, Actor: actor, Kind: "agent_revoked", SiteID: agent.SiteID,
		AgentID: agent.AgentID, Outcome: "revoked", Message: "管理员撤销站点代理凭据",
	}
	_ = h.appendJournalEntriesLocked(eventEntry(ev))
	h.events = append(h.events, ev)
	h.trimHistoryLocked(now)
	return nil
}
