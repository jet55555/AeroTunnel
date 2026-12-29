package client

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"aerotunnel/internal/gpucontrol"
)

const (
	gpuDiscoveryPort        = 43600
	gpuPairSessionTTLSec    = 180
	gpuDiscoveryProbeLimit  = 600 * time.Millisecond
	gpuDiscoveryConcurrency = 64
)

type GPUDiscoveryHost struct {
	Addr                      string `json:"addr"`
	HostID                    string `json:"host_id"`
	DisplayName               string `json:"display_name,omitempty"`
	Version                   string `json:"version,omitempty"`
	PairingOpen               bool   `json:"pairing_open"`
	PairingWindowRemainingSec int64  `json:"pairing_window_remaining_sec,omitempty"`
	Paired                    bool   `json:"paired"`
}

type GPUPairView struct {
	RequestID   string              `json:"request_id"`
	Addr        string              `json:"addr"`
	DisplayName string              `json:"display_name,omitempty"`
	State       string              `json:"state"` // waiting | paired | failed
	Code        string              `json:"code,omitempty"`
	Error       string              `json:"error,omitempty"`
	ExpiresAtTs int64               `json:"expires_at_ts"`
	Host        *GPUGatewayHostView `json:"host,omitempty"`
}

type gpuPairSession struct {
	RequestID   string
	Addr        string
	DisplayName string
	GatewayName string
	PrivateKey  *ecdh.PrivateKey
	PublicKey   string
	State       string
	Code        string
	Key         []byte
	Error       string
	ExpiresAtTs int64
	Host        *GPUGatewayHostView
	CreatedAt   time.Time
}

func (s *gpuPairSession) viewLocked() GPUPairView {
	v := GPUPairView{
		RequestID: s.RequestID, Addr: s.Addr, DisplayName: s.DisplayName,
		State: s.State, Code: s.Code, Error: s.Error, ExpiresAtTs: s.ExpiresAtTs,
	}
	if s.Host != nil {
		h := *s.Host
		v.Host = &h
	}
	return v
}

// SetLocalNode attaches the in-process embedded GPU Node so the gateway can
// auto-register it without manual IP/token pairing and can discover LAN nodes.
func (g *GPUGateway) SetLocalNode(n *GPUNode) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.localNode = n
	g.mu.Unlock()
	if n != nil {
		n.setOnChange(func() {
			g.wake()
			go g.SyncLocalNodeNow()
		})
		go g.SyncLocalNodeNow()
	}
}

// SyncLocalNodeNow performs a best-effort immediate sync of the embedded host.
func (g *GPUGateway) SyncLocalNodeNow() {
	if g == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	g.syncLocalHost(ctx)
}

func (g *GPUGateway) removeStaleLocalHosts(keepHostID string) {
	g.mu.Lock()
	next := make([]gpuHostEntry, 0, len(g.hosts))
	changed := false
	for _, h := range g.hosts {
		if h.Local && (keepHostID == "" || h.HostID != keepHostID) {
			changed = true
			delete(g.health, h.HostID)
			continue
		}
		next = append(next, h)
	}
	if !changed {
		g.mu.Unlock()
		return
	}
	if err := saveGPUGatewayHosts(g.hostsFile, next); err != nil {
		g.mu.Unlock()
		g.logWarn("保存本机 GPU 主机配对取消失败: %v", err)
		return
	}
	g.hosts = next
	g.mu.Unlock()
}

func (g *GPUGateway) syncLocalHost(ctx context.Context) {
	if g == nil {
		return
	}
	g.localSyncMu.Lock()
	defer g.localSyncMu.Unlock()
	g.mu.Lock()
	node := g.localNode
	g.mu.Unlock()
	if node == nil {
		return
	}
	rt := node.runtimeInfo()
	if !rt.Running || rt.Addr == "" || len(rt.Token) < 32 || rt.HostID == "" {
		g.removeStaleLocalHosts("")
		return
	}
	g.removeStaleLocalHosts(rt.HostID)
	g.mu.Lock()
	needUpdate := true
	for _, h := range g.hosts {
		if h.HostID == rt.HostID && h.Local && h.Addr == rt.Addr && h.Token == rt.Token && h.DisplayName == rt.DisplayName {
			needUpdate = false
			break
		}
	}
	g.mu.Unlock()
	if !needUpdate {
		return
	}
	if _, err := g.addHostWithLocal(ctx, rt.Addr, rt.Token, rt.DisplayName, true); err != nil {
		g.logWarn("本机 GPU 主机自动登记失败: %v", err)
	}
}

func gpuLocalScanAddrs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	self := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() {
				continue
			}
			self[ip4.String()] = true
		}
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() {
				continue
			}
			base := net.IPv4(ip4[0], ip4[1], ip4[2], 0).To4()
			for host := 1; host <= 254; host++ {
				cand := net.IPv4(base[0], base[1], base[2], byte(host)).String()
				if self[cand] {
					continue
				}
				addr := net.JoinHostPort(cand, "43600")
				if seen[addr] {
					continue
				}
				seen[addr] = true
				out = append(out, addr)
				if len(out) >= 1024 {
					return out
				}
			}
		}
	}
	return out
}

func newGPUPairHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func probeGPUNode(ctx context.Context, client *http.Client, addr string) (GPUDiscoveryHost, error) {
	var host GPUDiscoveryHost
	if err := validateHostAddr(addr); err != nil {
		return host, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+strings.TrimSpace(addr)+"/v1/discover", nil)
	if err != nil {
		return host, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return host, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return host, errors.New("主机不支持自动发现")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(raw) > 4096 {
		return host, errors.New("主机发现响应无效")
	}
	var d gpuNodeDiscoverResponse
	if err := json.Unmarshal(raw, &d); err != nil || !d.OK || !gpucontrol.ValidHostID(d.HostID) {
		return host, errors.New("主机发现响应无效")
	}
	host.Addr = strings.TrimSpace(addr)
	host.HostID = d.HostID
	host.DisplayName = gpucontrol.CleanText(d.DisplayName, 64)
	host.Version = gpucontrol.CleanText(d.Version, 40)
	host.PairingOpen = d.PairingOpen
	host.PairingWindowRemainingSec = d.PairingWindowRemainingSec
	return host, nil
}

func (g *GPUGateway) discoverHostsAt(ctx context.Context, addrs []string) []GPUDiscoveryHost {
	client := newGPUPairHTTPClient(gpuDiscoveryProbeLimit)
	jobs := make(chan string)
	var mu sync.Mutex
	var out []GPUDiscoveryHost
	var wg sync.WaitGroup
	workers := gpuDiscoveryConcurrency
	if len(addrs) < workers {
		workers = len(addrs)
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for addr := range jobs {
				if ctx.Err() != nil {
					continue
				}
				host, err := probeGPUNode(ctx, client, addr)
				if err != nil {
					continue
				}
				mu.Lock()
				out = append(out, host)
				mu.Unlock()
			}
		}()
	}
feed:
	for _, addr := range addrs {
		select {
		case <-ctx.Done():
			break feed
		case jobs <- addr:
		}
	}
	close(jobs)
	wg.Wait()
	g.mu.Lock()
	paired := map[string]bool{}
	for _, h := range g.hosts {
		paired[h.HostID] = true
	}
	g.mu.Unlock()
	for i := range out {
		out[i].Paired = paired[out[i].HostID]
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DisplayName != out[j].DisplayName {
			return out[i].DisplayName < out[j].DisplayName
		}
		return out[i].Addr < out[j].Addr
	})
	return out
}

// DiscoverHosts scans private IPv4 /24 subnets attached to this client for
// embedded GPU nodes listening on TCP 43600.
func (g *GPUGateway) DiscoverHosts(ctx context.Context) ([]GPUDiscoveryHost, error) {
	if g == nil {
		return nil, errors.New("GPU 网关未初始化")
	}
	return g.discoverHostsAt(ctx, gpuLocalScanAddrs()), nil
}

func (g *GPUGateway) scanGPUHostsAt(ctx context.Context, addrs []string) []GPUDiscoveryHost {
	return g.discoverHostsAt(ctx, addrs)
}

func (g *GPUGateway) gatewayPairName() string {
	g.mu.Lock()
	name := ""
	if g.cred != nil {
		name = g.cred.SiteName
	}
	g.mu.Unlock()
	if strings.TrimSpace(name) == "" {
		name = "AeroTunnel 网关"
	}
	return gpucontrol.CleanText(name, 64)
}

func (g *GPUGateway) StartPairing(addr, displayName string) (GPUPairView, error) {
	var view GPUPairView
	if g == nil {
		return view, errors.New("GPU 网关未初始化")
	}
	addr = strings.TrimSpace(addr)
	if err := validateHostAddr(addr); err != nil {
		return view, err
	}
	displayName = gpucontrol.CleanText(displayName, 64)
	pctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	disc, err := probeGPUNode(pctx, newGPUPairHTTPClient(3*time.Second), addr)
	cancel()
	if err != nil {
		return view, errors.New("未发现可配对的客户端 GPU 主机（请确认主机已启用本机 GPU 主机，且防火墙放行 TCP 43600）")
	}
	if displayName == "" {
		displayName = disc.DisplayName
	}
	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return view, errors.New("生成配对密钥失败")
	}
	reqID, err := randomHex16()
	if err != nil {
		return view, errors.New("生成配对编号失败")
	}
	if g.now == nil {
		g.now = time.Now
	}
	now := g.now()
	sess := &gpuPairSession{
		RequestID: reqID, Addr: addr, DisplayName: displayName, GatewayName: g.gatewayPairName(),
		PrivateKey: priv, PublicKey: base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
		State: "waiting", ExpiresAtTs: now.Unix() + gpuPairSessionTTLSec, CreatedAt: now,
	}
	g.pairMu.Lock()
	for id, s := range g.pairSessions {
		if s == nil || now.Unix() > s.ExpiresAtTs+300 {
			delete(g.pairSessions, id)
		}
	}
	g.pairSessions[reqID] = sess
	g.pairMu.Unlock()
	go g.runPairSession(sess)
	return sess.viewLocked(), nil
}

func (g *GPUGateway) setPairResult(sess *gpuPairSession, state, errMsg string, host *GPUGatewayHostView) {
	g.pairMu.Lock()
	sess.State = state
	sess.Error = gpucontrol.CleanText(errMsg, 160)
	if host != nil {
		h := *host
		sess.Host = &h
	}
	g.pairMu.Unlock()
}

func (g *GPUGateway) runPairSession(sess *gpuPairSession) {
	client := newGPUPairHTTPClient(2 * time.Second)
	transportFails := 0
	for {
		g.pairMu.Lock()
		if sess.State != "waiting" {
			g.pairMu.Unlock()
			return
		}
		if time.Now().Unix() > sess.ExpiresAtTs {
			g.pairMu.Unlock()
			g.setPairResult(sess, "failed", "配对超时", nil)
			return
		}
		gatewayName := sess.GatewayName
		pubKey := sess.PublicKey
		g.pairMu.Unlock()
		body, _ := json.Marshal(map[string]any{
			"request_id": sess.RequestID, "gateway_name": gatewayName, "gateway_pub": pubKey,
		})
		req, err := http.NewRequest(http.MethodPost, "http://"+sess.Addr+"/v1/pair/request", bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
		var resp *http.Response
		if err == nil {
			resp, err = client.Do(req)
		}
		if err != nil {
			transportFails++
			if transportFails >= 12 {
				g.setPairResult(sess, "failed", "主机不可达或已关闭配对确认", nil)
				return
			}
			time.Sleep(700 * time.Millisecond)
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8193))
		resp.Body.Close()
		transportFails = 0
		var pr gpuNodePairResponse
		_ = json.Unmarshal(raw, &pr)
		if resp.StatusCode != http.StatusOK || (!pr.OK && pr.Status != "rejected") {
			msg := pr.Error
			if msg == "" {
				msg = "主机拒绝了配对请求"
			}
			g.setPairResult(sess, "failed", msg, nil)
			return
		}
		switch pr.Status {
		case "pending":
			nodePubRaw, derr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(pr.NodePub))
			if derr != nil || len(nodePubRaw) != 32 {
				g.setPairResult(sess, "failed", "主机配对响应无效", nil)
				return
			}
			nodePub, derr := ecdh.X25519().NewPublicKey(nodePubRaw)
			if derr != nil {
				g.setPairResult(sess, "failed", "主机配对公钥无效", nil)
				return
			}
			shared, derr := sess.PrivateKey.ECDH(nodePub)
			if derr != nil {
				g.setPairResult(sess, "failed", "计算配对密钥失败", nil)
				return
			}
			key := gpuPairAESKey(shared, sess.RequestID)
			code := gpuPairSASCode(shared, sess.RequestID)
			g.pairMu.Lock()
			sess.Key = key
			sess.Code = code
			g.pairMu.Unlock()
		case "approved":
			nodePubRaw, derr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(pr.NodePub))
			if derr != nil || len(nodePubRaw) != 32 {
				g.setPairResult(sess, "failed", "主机配对响应无效", nil)
				return
			}
			nodePub, derr := ecdh.X25519().NewPublicKey(nodePubRaw)
			if derr != nil {
				g.setPairResult(sess, "failed", "主机配对公钥无效", nil)
				return
			}
			shared, derr := sess.PrivateKey.ECDH(nodePub)
			if derr != nil {
				g.setPairResult(sess, "failed", "计算配对密钥失败", nil)
				return
			}
			key := gpuPairAESKey(shared, sess.RequestID)
			code := gpuPairSASCode(shared, sess.RequestID)
			g.pairMu.Lock()
			sess.Key = key
			sess.Code = code
			g.pairMu.Unlock()
			token, derr := openGPUNodeToken(key, pr.TokenCiphertext)
			if derr != nil || len(token) < 32 || len(token) > 256 || strings.ContainsAny(token, " \t\r\n") {
				g.setPairResult(sess, "failed", "主机令牌解密失败", nil)
				return
			}
			actx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			host, aerr := g.addHostWithLocal(actx, sess.Addr, token, sess.DisplayName, false)
			cancel()
			if aerr != nil {
				g.setPairResult(sess, "failed", aerr.Error(), nil)
				return
			}
			g.setPairResult(sess, "paired", "", &host)
			return
		case "rejected":
			msg := pr.Error
			if msg == "" {
				msg = "主机拒绝了配对请求"
			}
			g.setPairResult(sess, "failed", msg, nil)
			return
		default:
			g.setPairResult(sess, "failed", "主机配对状态异常", nil)
			return
		}
		time.Sleep(700 * time.Millisecond)
	}
}

func (g *GPUGateway) PairStatus(requestID string) (GPUPairView, error) {
	var view GPUPairView
	if g == nil {
		return view, errors.New("GPU 网关未初始化")
	}
	requestID = strings.TrimSpace(requestID)
	if !validGPUNodeRequestID(requestID) {
		return view, errors.New("配对编号无效")
	}
	g.pairMu.Lock()
	defer g.pairMu.Unlock()
	s := g.pairSessions[requestID]
	if s == nil {
		return view, errors.New("配对会话不存在或已过期")
	}
	return s.viewLocked(), nil
}
