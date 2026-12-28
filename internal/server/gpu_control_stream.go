package server

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"aerotunnel/internal/gpucontrol"
)

func decodeGPUStrictJSON(raw []byte, dst any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return errors.New("请求体为空")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("JSON 格式无效")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("JSON 包含多余内容")
	}
	return nil
}

func (h *GPUControlHub) makeReplyLocked(typ, requestID string, ok bool, code, msg string, payload any) gpucontrol.Reply {
	rep := gpucontrol.Reply{
		Protocol: gpucontrol.Protocol, Type: typ, OK: ok, ErrorCode: code,
		Error: gpucontrol.CleanText(msg, 160), RequestID: requestID, ServerID: h.serverID,
	}
	if payload != nil {
		if raw, err := json.Marshal(payload); err == nil {
			rep.Payload = raw
		}
	}
	_ = gpucontrol.SignReply(h.serverPrv, &rep)
	return rep
}

func writeGPUControlReply(conn net.Conn, rep gpucontrol.Reply) error {
	return gpucontrol.WriteJSONLine(conn, rep)
}

// HandleStream serves one Mux target 0 short stream carrying GPU control
// exchanges (protocol aerotunnel-gpu-control-v1).
func (h *GPUControlHub) HandleStream(conn net.Conn) {
	if conn == nil {
		return
	}
	br := bufio.NewReaderSize(conn, 32*1024)
	line, err := gpucontrol.ReadLine(br, gpucontrol.MaxControlLine)
	if err != nil {
		_ = conn.Close()
		return
	}
	h.HandleStreamWithReader(conn, br, line)
}

func (h *GPUControlHub) HandleStreamWithReader(conn net.Conn, br *bufio.Reader, firstLine []byte) {
	if conn == nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	var env gpucontrol.Envelope
	if err := decodeGPUStrictJSON(firstLine, &env); err != nil {
		_ = writeGPUControlReply(conn, h.makeReplyLocked("", "", false, "invalid_envelope", "控制信封格式无效", nil))
		return
	}
	if env.Protocol != gpucontrol.Protocol {
		_ = writeGPUControlReply(conn, h.makeReplyLocked(env.Type, env.RequestID, false, gpucontrol.ErrCodeUnsupportedProtocol, "不支持的 GPU 控制协议版本", nil))
		return
	}
	if ok, code, msg := checkLicenseFeature(h.licenseManager(), featureFleetGPU); !ok {
		_ = writeGPUControlReply(conn, h.makeReplyLocked(env.Type, env.RequestID, false, code, msg, nil))
		return
	}
	switch env.Type {
	case gpucontrol.TypeEnroll:
		_ = writeGPUControlReply(conn, h.handleEnroll(env))
		return
	case gpucontrol.TypeChallenge:
		rep, challenge := h.issueChallenge(env)
		if err := writeGPUControlReply(conn, rep); err != nil || !rep.OK {
			return
		}
		secondLine, err := gpucontrol.ReadLine(br, gpucontrol.MaxControlLine)
		if err != nil {
			_ = writeGPUControlReply(conn, h.makeReplyLocked("", "", false, "invalid_envelope", "读取控制请求失败", nil))
			return
		}
		var second gpucontrol.Envelope
		if err := decodeGPUStrictJSON(secondLine, &second); err != nil {
			_ = writeGPUControlReply(conn, h.makeReplyLocked("", "", false, "invalid_envelope", "控制信封格式无效", nil))
			return
		}
		_ = writeGPUControlReply(conn, h.handleAuthenticated(second, challenge))
		return
	default:
		_ = writeGPUControlReply(conn, h.makeReplyLocked(env.Type, env.RequestID, false, "unsupported_type", "不支持的控制请求类型", nil))
	}
}

func (h *GPUControlHub) issueChallenge(env gpucontrol.Envelope) (gpucontrol.Reply, string) {
	if env.RequestID == "" || !gpucontrol.ValidRequestID(env.RequestID) || !gpucontrol.ValidGatewayID(env.AgentID) {
		return h.makeReplyLocked(gpucontrol.TypeChallenge, env.RequestID, false, "invalid_request", "challenge 请求参数无效", nil), ""
	}
	now := h.nowSec()
	challenge, err := gpucontrol.NewChallenge()
	if err != nil {
		return h.makeReplyLocked(gpucontrol.TypeChallenge, env.RequestID, false, "internal_error", "生成 challenge 失败", nil), ""
	}
	h.mu.Lock()
	agent := h.agents[env.AgentID]
	if agent == nil {
		h.mu.Unlock()
		return h.makeReplyLocked(gpucontrol.TypeChallenge, env.RequestID, false, "unknown_agent", "GPU 网关不存在", nil), ""
	}
	if agent.RevokedAtTs != 0 {
		h.mu.Unlock()
		return h.makeReplyLocked(gpucontrol.TypeChallenge, env.RequestID, false, "agent_revoked", "GPU 网关已撤销", nil), ""
	}
	for k, c := range h.challenges {
		if now > c.ExpiresTs {
			delete(h.challenges, k)
		}
	}
	expires := now + gpucontrol.ChallengeTTLSec
	h.challenges[challenge] = gpuChallenge{AgentID: env.AgentID, ExpiresTs: expires}
	h.mu.Unlock()
	rep := h.makeReplyLocked(gpucontrol.TypeChallenge, env.RequestID, true, "", "", gpucontrol.ChallengeReply{
		Challenge: challenge, ExpiresTs: expires, ServerID: h.serverID,
	})
	return rep, challenge
}

func (h *GPUControlHub) handleAuthenticated(env gpucontrol.Envelope, challenge string) gpucontrol.Reply {
	fail := func(code, msg string) gpucontrol.Reply {
		return h.makeReplyLocked(env.Type, env.RequestID, false, code, msg, nil)
	}
	if env.Protocol != gpucontrol.Protocol {
		return fail(gpucontrol.ErrCodeUnsupportedProtocol, "不支持的 GPU 控制协议版本")
	}
	if !gpucontrol.ValidRequestID(env.RequestID) || !gpucontrol.ValidGatewayID(env.AgentID) {
		return fail("invalid_request", "请求参数无效")
	}
	now := h.nowSec()
	h.mu.Lock()
	ch, ok := h.challenges[env.Challenge]
	if !ok || ch.AgentID != env.AgentID {
		h.mu.Unlock()
		return fail("challenge_invalid", "challenge 无效")
	}
	delete(h.challenges, env.Challenge)
	expired := now > ch.ExpiresTs
	agent := h.agents[env.AgentID]
	h.mu.Unlock()
	if expired {
		return fail("challenge_expired", "challenge 已过期")
	}
	if agent == nil {
		return fail("unknown_agent", "GPU 网关不存在")
	}
	if agent.RevokedAtTs != 0 {
		return fail("agent_revoked", "GPU 网关已撤销")
	}
	pub, err := gpucontrol.DecodePublicKey(agent.PublicKey)
	if err != nil || !gpucontrol.VerifyEnvelope(pub, env) {
		return fail("invalid_signature", "请求签名无效")
	}
	switch env.Type {
	case gpucontrol.TypeSync:
		return h.handleGPUSync(env)
	case gpucontrol.TypeUnenroll:
		return h.handleGPUUnenroll(env)
	default:
		return fail("unsupported_type", "不支持的控制请求类型")
	}
}

func (h *GPUControlHub) handleEnroll(env gpucontrol.Envelope) gpucontrol.Reply {
	fail := func(code, msg string) gpucontrol.Reply {
		return h.makeReplyLocked(gpucontrol.TypeEnroll, env.RequestID, false, code, msg, nil)
	}
	if !gpucontrol.ValidRequestID(env.RequestID) {
		return fail("invalid_request", "纳管请求 ID 无效")
	}
	var req gpucontrol.EnrollRequest
	if err := decodeGPUStrictJSON(env.Payload, &req); err != nil {
		return fail("invalid_request", "纳管请求格式无效")
	}
	if !gpucontrol.ValidEnrollmentToken(req.Token) || len(req.PublicKey) != ed25519.PublicKeySize {
		return fail("invalid_request", "接入码或公钥无效")
	}
	pub := ed25519.PublicKey(req.PublicKey)
	if !gpucontrol.VerifyEnvelope(pub, env) {
		return fail("invalid_signature", "纳管请求签名无效")
	}
	now := h.nowSec()
	hash := gpucontrol.HashToken(req.Token)
	h.mu.Lock()
	defer h.mu.Unlock()
	tok := h.tokens[hash]
	if tok == nil || tok.UsedAtTs != 0 || now > tok.ExpiresAtTs {
		return fail("invalid_token", "接入码无效、已使用或已过期")
	}
	agentID, err := gpucontrol.NewGatewayID()
	if err != nil {
		return fail("internal_error", "生成 GPU 网关 ID 失败")
	}
	agent := &gpuAgent{
		AgentID: agentID, SiteID: tok.SiteID, Name: gpucontrol.CleanText(req.AgentName, 64),
		ClientVersion: gpucontrol.CleanText(req.AgentVersion, 40), PublicKey: gpucontrol.EncodeKey(pub),
		EnrolledAtTs: now, LastSeenAtTs: now,
	}
	if agent.Name == "" {
		agent.Name = "site-gpu-gateway"
	}
	prevUsed := tok.UsedAtTs
	tok.UsedAtTs = now
	h.agents[agentID] = agent
	if err := h.persistStateLocked(); err != nil {
		delete(h.agents, agentID)
		tok.UsedAtTs = prevUsed
		return fail("persist_failed", "保存 GPU 网关状态失败")
	}
	siteName := ""
	if s := h.sites[tok.SiteID]; s != nil {
		siteName = s.Name
	}
	h.appendAuditLocked("gateway", "gpu_gateway_enrolled", tok.SiteID, agentID, "", "ok", "GPU 网关已完成纳管")
	seed, _ := gpucontrol.EncodePrivateSeed(h.serverPrv)
	_ = seed
	return h.makeReplyLocked(gpucontrol.TypeEnroll, env.RequestID, true, "", "", gpucontrol.EnrollReply{
		AgentID: agentID, SiteID: tok.SiteID, SiteName: siteName, ServerID: h.serverID,
		ServerPublicKey: h.serverPub, HeartbeatSec: gpucontrol.HeartbeatSec,
	})
}

func cleanGPUCapabilities(in []string) []string {
	allowed := map[string]bool{"inventory": true, "miner_control": true, "template_apply": true, "tuning": true, "host_reboot": true}
	seen := map[string]bool{}
	var out []string
	for _, c := range in {
		c = strings.ToLower(gpucontrol.CleanText(c, 32))
		if !allowed[c] || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func (h *GPUControlHub) handleGPUSync(env gpucontrol.Envelope) gpucontrol.Reply {
	fail := func(code, msg string) gpucontrol.Reply {
		return h.makeReplyLocked(gpucontrol.TypeSync, env.RequestID, false, code, msg, nil)
	}
	var req gpucontrol.SyncRequest
	if err := decodeGPUStrictJSON(env.Payload, &req); err != nil {
		return fail("invalid_request", "同步请求格式无效")
	}
	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	agent := h.agents[env.AgentID]
	if agent == nil {
		return fail("unknown_agent", "GPU 网关不存在")
	}
	if agent.RevokedAtTs != 0 {
		return fail("agent_revoked", "GPU 网关已撤销")
	}
	h.sweepLocked(now)
	if err := h.applyOperationUpdatesLocked(agent, req.Updates, now); err != nil {
		var apiErr *gpuAPIError
		if errors.As(err, &apiErr) {
			return fail(apiErr.Code, apiErr.Message)
		}
		return fail("invalid_update", gpucontrol.SafeError(err.Error()))
	}
	agent.LastSeenAtTs = now
	if v := gpucontrol.CleanText(req.AgentVersion, 40); v != "" {
		agent.ClientVersion = v
	}
	if len(req.Capabilities) > 0 {
		agent.Capabilities = cleanGPUCapabilities(req.Capabilities)
	}
	if len(req.TemplateSummaries) > 0 {
		agent.TemplateSummaries = gpucontrol.NormalizeTemplateSummaries(req.TemplateSummaries)
	}
	if req.Inventory != nil {
		norm := gpucontrol.NormalizeInventory(req.Inventory)
		raw, _ := json.Marshal(norm)
		sum := sha256.Sum256(raw)
		inv := &gpuInventory{
			AgentID: agent.AgentID, SiteID: agent.SiteID, ReportedAtTs: now,
			Digest: hex.EncodeToString(sum[:]), Snapshot: *norm,
		}
		h.inventories[agent.AgentID] = inv
		agent.LastInventoryAtTs = now
		if err := h.persistInventoryLocked(); err != nil {
			return fail("persist_failed", "保存 GPU 库存失败")
		}
	}
	if err := h.persistStateLocked(); err != nil {
		return fail("persist_failed", "保存 GPU 网关状态失败")
	}
	pending, skipped := h.selectDispatchLocked(agent, now)
	rep := gpucontrol.SyncReply{
		NowTs: now, HeartbeatSec: gpucontrol.HeartbeatSec, Accepted: true,
		Pending: pending, PendingSkipped: skipped,
	}
	return h.makeReplyLocked(gpucontrol.TypeSync, env.RequestID, true, "", "", rep)
}

func (h *GPUControlHub) handleGPUUnenroll(env gpucontrol.Envelope) gpucontrol.Reply {
	now := h.nowSec()
	h.mu.Lock()
	defer h.mu.Unlock()
	agent := h.agents[env.AgentID]
	if agent == nil {
		return h.makeReplyLocked(gpucontrol.TypeUnenroll, env.RequestID, false, "unknown_agent", "GPU 网关不存在", nil)
	}
	if agent.RevokedAtTs == 0 {
		agent.RevokedAtTs = now
		agent.RevokedReason = "client_unenroll"
		if err := h.persistStateLocked(); err != nil {
			return h.makeReplyLocked(gpucontrol.TypeUnenroll, env.RequestID, false, "persist_failed", "保存 GPU 网关状态失败", nil)
		}
		h.appendAuditLocked("gateway", "gpu_gateway_unenrolled", agent.SiteID, agent.AgentID, "", "ok", "GPU 网关主动解除纳管")
	}
	return h.makeReplyLocked(gpucontrol.TypeUnenroll, env.RequestID, true, "", "", map[string]bool{"unenrolled": true})
}

func (h *GPUControlHub) applyOperationUpdatesLocked(agent *gpuAgent, updates []gpucontrol.OperationUpdate, now int64) error {
	for _, u := range updates {
		if !gpucontrol.ValidOperationID(u.ID) {
			return &gpuAPIError{Status: 400, Code: "invalid_update", Message: "任务回执 ID 无效"}
		}
		op := h.operations[u.ID]
		if op == nil {
			return &gpuAPIError{Status: 404, Code: "unknown_operation", Message: "任务不存在"}
		}
		if op.AgentID != agent.AgentID {
			return &gpuAPIError{Status: 403, Code: "operation_forbidden", Message: "任务不属于该 GPU 网关"}
		}
		if gpucontrol.IsTerminalState(op.State) {
			// Idempotent re-report of the same terminal state is accepted; late
			// differing updates are ignored rather than rewriting history.
			continue
		}
		switch u.State {
		case gpucontrol.StateRunning:
			if op.State != gpucontrol.StateDispatched && op.State != gpucontrol.StateRunning {
				return &gpuAPIError{Status: 409, Code: "invalid_state", Message: "任务当前状态不能标记为执行中"}
			}
			op.State = gpucontrol.StateRunning
			if op.StartedAtTs == 0 {
				op.StartedAtTs = now
			}
			op.UpdatedAtTs = now
			_ = h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: op})
		case gpucontrol.StateInterrupted:
			op.State = gpucontrol.StateInterrupted
			op.EndedAtTs = now
			op.UpdatedAtTs = now
			op.Results = nil
			op.Summary = gpucontrol.OperationSummary{Total: len(op.Targets), Failed: len(op.Targets)}
			op.ErrorCode = "interrupted"
			op.Error = "执行端中断"
			_ = h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: op})
			h.appendAuditLocked("gateway", "operation_finished", op.SiteID, op.AgentID, op.ID, op.State, "GPU 任务被中断")
		case gpucontrol.StateSucceeded, gpucontrol.StatePartial, gpucontrol.StateFailed:
			final, summary, derived, err := normalizeGPUResults(op.Targets, u.Results)
			if err != nil {
				return &gpuAPIError{Status: 400, Code: "invalid_results", Message: err.Error()}
			}
			if derived != u.State {
				return &gpuAPIError{Status: 400, Code: "state_mismatch", Message: "任务状态与逐目标结果不一致"}
			}
			op.State = derived
			op.Summary = summary
			op.Results = final
			op.EndedAtTs = now
			op.UpdatedAtTs = now
			op.ErrorCode = ""
			op.Error = ""
			_ = h.appendJournalLocked(gpuJournalEntry{Kind: "operation", Operation: op})
			h.appendAuditLocked("gateway", "operation_finished", op.SiteID, op.AgentID, op.ID, derived,
				fmt.Sprintf("%s 完成：成功 %d / 失败 %d / 跳过 %d", op.Action, summary.OK, summary.Failed, summary.Skipped))
		default:
			return &gpuAPIError{Status: 400, Code: "invalid_state", Message: "不支持的任务回执状态"}
		}
	}
	return nil
}
