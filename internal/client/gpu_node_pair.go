package client

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"aerotunnel/internal/gpucontrol"
)

type gpuNodeDiscoverResponse struct {
	OK                        bool   `json:"ok"`
	Product                   string `json:"product"`
	HostID                    string `json:"host_id"`
	DisplayName               string `json:"display_name,omitempty"`
	Version                   string `json:"version,omitempty"`
	Listen                    string `json:"listen,omitempty"`
	PairingOpen               bool   `json:"pairing_open"`
	PairingWindowRemainingSec int64  `json:"pairing_window_remaining_sec,omitempty"`
	PairingSupported          bool   `json:"pairing_supported"`
}

type gpuNodePairRequest struct {
	RequestID   string `json:"request_id"`
	GatewayName string `json:"gateway_name,omitempty"`
	GatewayPub  string `json:"gateway_pub"`
}

type gpuNodePairResponse struct {
	OK              bool   `json:"ok"`
	Status          string `json:"status,omitempty"`
	NodePub         string `json:"node_pub,omitempty"`
	TokenCiphertext string `json:"token_ct,omitempty"`
	Error           string `json:"error,omitempty"`
}

func validGPUNodeRequestID(s string) bool {
	if len(s) < 8 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func gpuPairDerive(shared []byte, requestID, label string) []byte {
	h := sha256.New()
	_, _ = h.Write([]byte("aerotunnel-gpu-pair-v1"))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(label))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(requestID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(shared)
	return h.Sum(nil)
}

func gpuPairSASCode(shared []byte, requestID string) string {
	d := gpuPairDerive(shared, requestID, "sas")
	n := binary.BigEndian.Uint32(d[:4]) % 1000000
	return fmt.Sprintf("%06d", n)
}

func gpuPairAESKey(shared []byte, requestID string) []byte {
	return gpuPairDerive(shared, requestID, "token-key")
}

func sealGPUNodeToken(key []byte, token string) (string, error) {
	if len(key) != 32 {
		return "", errors.New("无效的配对密钥")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(token), []byte("aerotunnel-gpu-pair-token-v1"))
	out := append(nonce, ct...)
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func openGPUNodeToken(key []byte, enc string) (string, error) {
	if len(key) != 32 {
		return "", errors.New("无效的配对密钥")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", errors.New("配对令牌密文无效")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("配对令牌密文长度无效")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	pt, err := gcm.Open(nil, nonce, ct, []byte("aerotunnel-gpu-pair-token-v1"))
	if err != nil {
		return "", errors.New("配对令牌解密失败")
	}
	return string(pt), nil
}

func (n *GPUNode) handleGPUNodeDiscover(w http.ResponseWriter, r *http.Request) {
	if !n.sourceAllowed(r) {
		writeJSONForPair(w, http.StatusForbidden, map[string]any{"ok": false, "error": "来源地址不在允许的局域网网段内"})
		return
	}
	n.mu.RLock()
	if n.agent == nil {
		n.mu.RUnlock()
		writeJSONForPair(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "GPU 主机节点未运行"})
		return
	}
	hostID := n.agent.HostID()
	displayName := n.agentCfg.DisplayName
	listen := n.agentCfg.Listen
	now := n.now().Unix()
	var remaining int64
	if n.pairingWindowEnd > now {
		remaining = n.pairingWindowEnd - now
	}
	n.mu.RUnlock()
	hostname, _ := os.Hostname()
	if strings.TrimSpace(displayName) == "" {
		displayName = gpucontrol.CleanText(hostname, 64)
	}
	writeJSONForPair(w, http.StatusOK, &gpuNodeDiscoverResponse{
		OK:                        true,
		Product:                   "aerotunnel-gpu-node",
		HostID:                    hostID,
		DisplayName:               displayName,
		Version:                   n.version,
		Listen:                    listen,
		PairingOpen:               remaining > 0,
		PairingWindowRemainingSec: remaining,
		PairingSupported:          true,
	})
}

func (n *GPUNode) handleGPUNodePairRequest(w http.ResponseWriter, r *http.Request) {
	if !n.sourceAllowed(r) {
		writeJSONForPair(w, http.StatusForbidden, &gpuNodePairResponse{OK: false, Error: "来源地址不在允许的局域网网段内"})
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(raw) > 4096 {
		writeJSONForPair(w, http.StatusBadRequest, &gpuNodePairResponse{OK: false, Error: "请求格式错误"})
		return
	}
	var req gpuNodePairRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeJSONForPair(w, http.StatusBadRequest, &gpuNodePairResponse{OK: false, Error: "请求格式错误"})
		return
	}
	req.RequestID = strings.TrimSpace(req.RequestID)
	req.GatewayName = gpucontrol.CleanText(req.GatewayName, 64)
	req.GatewayPub = strings.TrimSpace(req.GatewayPub)
	if !validGPUNodeRequestID(req.RequestID) || req.GatewayPub == "" {
		writeJSONForPair(w, http.StatusBadRequest, &gpuNodePairResponse{OK: false, Error: "配对请求参数无效"})
		return
	}
	gwPubRaw, err := base64.RawURLEncoding.DecodeString(req.GatewayPub)
	if err != nil || len(gwPubRaw) != 32 {
		writeJSONForPair(w, http.StatusBadRequest, &gpuNodePairResponse{OK: false, Error: "配对公钥无效"})
		return
	}
	gwPub, err := ecdh.X25519().NewPublicKey(gwPubRaw)
	if err != nil {
		writeJSONForPair(w, http.StatusBadRequest, &gpuNodePairResponse{OK: false, Error: "配对公钥无效"})
		return
	}
	sourceIP := r.RemoteAddr
	if host, _, serr := net.SplitHostPort(r.RemoteAddr); serr == nil {
		sourceIP = host
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	n.prunePairStateLocked()
	now := n.now()
	if _, rejected := n.rejected[req.RequestID]; rejected {
		writeJSONForPair(w, http.StatusOK, &gpuNodePairResponse{OK: false, Status: "rejected", Error: "主机已拒绝配对"})
		return
	}
	if p := n.pending[req.RequestID]; p != nil {
		if p.GatewayPub != req.GatewayPub {
			writeJSONForPair(w, http.StatusConflict, &gpuNodePairResponse{OK: false, Error: "配对请求编号冲突"})
			return
		}
		if p.Rejected {
			writeJSONForPair(w, http.StatusOK, &gpuNodePairResponse{OK: false, Status: "rejected", Error: "主机已拒绝配对"})
			return
		}
		if p.Approved {
			ct, serr := sealGPUNodeToken(p.Key, n.agentCfg.Token)
			if serr != nil {
				writeJSONForPair(w, http.StatusInternalServerError, &gpuNodePairResponse{OK: false, Error: "加密主机令牌失败"})
				return
			}
			writeJSONForPair(w, http.StatusOK, &gpuNodePairResponse{OK: true, Status: "approved", NodePub: p.NodePub, TokenCiphertext: ct})
			return
		}
		writeJSONForPair(w, http.StatusOK, &gpuNodePairResponse{OK: true, Status: "pending", NodePub: p.NodePub})
		return
	}
	if strings.TrimSpace(n.agentCfg.Token) == "" {
		writeJSONForPair(w, http.StatusServiceUnavailable, &gpuNodePairResponse{OK: false, Error: "GPU 主机节点尚未就绪"})
		return
	}
	nodePriv, gerr := ecdh.X25519().GenerateKey(rand.Reader)
	if gerr != nil {
		writeJSONForPair(w, http.StatusInternalServerError, &gpuNodePairResponse{OK: false, Error: "生成配对密钥失败"})
		return
	}
	shared, eerr := nodePriv.ECDH(gwPub)
	if eerr != nil {
		writeJSONForPair(w, http.StatusBadRequest, &gpuNodePairResponse{OK: false, Error: "计算配对密钥失败"})
		return
	}
	nodePub := base64.RawURLEncoding.EncodeToString(nodePriv.PublicKey().Bytes())
	pairKey := gpuPairAESKey(shared, req.RequestID)
	code := gpuPairSASCode(shared, req.RequestID)
	if n.pairingWindowEnd > now.Unix() {
		ct, serr := sealGPUNodeToken(pairKey, n.agentCfg.Token)
		if serr != nil {
			writeJSONForPair(w, http.StatusInternalServerError, &gpuNodePairResponse{OK: false, Error: "加密主机令牌失败"})
			return
		}
		writeJSONForPair(w, http.StatusOK, &gpuNodePairResponse{OK: true, Status: "approved", NodePub: nodePub, TokenCiphertext: ct})
		return
	}
	active := 0
	for _, pp := range n.pending {
		if pp != nil && !pp.Approved && !pp.Rejected {
			active++
		}
	}
	if active >= 8 {
		writeJSONForPair(w, http.StatusTooManyRequests, &gpuNodePairResponse{OK: false, Error: "等待确认的配对请求过多，请稍后重试"})
		return
	}
	n.pending[req.RequestID] = &gpuNodePairPending{
		RequestID:   req.RequestID,
		GatewayName: req.GatewayName,
		SourceAddr:  sourceIP,
		GatewayPub:  req.GatewayPub,
		NodePriv:    nodePriv,
		NodePub:     nodePub,
		Key:         pairKey,
		Code:        code,
		CreatedAt:   now,
		ExpiresAt:   now.Add(gpuNodePairingTTLSec * time.Second),
	}
	writeJSONForPair(w, http.StatusOK, &gpuNodePairResponse{OK: true, Status: "pending", NodePub: nodePub})
}

func (n *GPUNode) ApprovePairing(requestID string, allow bool) error {
	if n == nil {
		return errors.New("本机 GPU 节点未初始化")
	}
	requestID = strings.TrimSpace(requestID)
	if !validGPUNodeRequestID(requestID) {
		return errors.New("配对请求无效")
	}
	n.mu.Lock()
	n.prunePairStateLocked()
	p := n.pending[requestID]
	if p == nil || p.Rejected {
		n.mu.Unlock()
		return errors.New("配对请求不存在或已过期")
	}
	if allow {
		p.Approved = true
	} else {
		p.Rejected = true
		delete(n.pending, requestID)
		n.rejected[requestID] = n.now().Add(gpuNodePairingTTLSec * time.Second)
	}
	n.mu.Unlock()
	n.notify()
	return nil
}
