package crypto

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	LetsEncryptDirectoryURL = "https://acme-v02.api.letsencrypt.org/directory"
)

// ACMEIssueOptions configures an automated ACME v2 certificate issuance/renewal request.
type ACMEIssueOptions struct {
	DirectoryURL   string   // Defaults to LetsEncryptDirectoryURL
	DomainsOrIPs   []string // One or more domain names and/or public IPv4/IPv6 addresses
	Email          string   // Optional contact email
	HTTPPort       uint16   // Defaults to 80 for HTTP-01 challenge
	AccountKeyPath string   // Path to persist ECDSA P-256 ACME account key
	CertOutPath    string   // Destination PEM certificate chain path
	KeyOutPath     string   // Destination PEM private key path
}

type acmeDirectory struct {
	NewNonce   string `json:"newNonce"`
	NewAccount string `json:"newAccount"`
	NewOrder   string `json:"newOrder"`
	Meta       struct {
		Profiles map[string]string `json:"profiles"`
	} `json:"meta"`
}

type acmeIdentifier struct {
	Type  string `json:"type"` // "dns" or "ip"
	Value string `json:"value"`
}

type acmeOrder struct {
	Status         string           `json:"status"`
	Identifiers    []acmeIdentifier `json:"identifiers"`
	Authorizations []string         `json:"authorizations"`
	Finalize       string           `json:"finalize"`
	Certificate    string           `json:"certificate"`
	Error          any              `json:"error,omitempty"`
}

type acmeAuthz struct {
	Status     string         `json:"status"`
	Identifier acmeIdentifier `json:"identifier"`
	Challenges []struct {
		Type   string `json:"type"`
		Status string `json:"status"`
		URL    string `json:"url"`
		Token  string `json:"token"`
		Error  any    `json:"error,omitempty"`
	} `json:"challenges"`
}

// IssueACMECert obtains a trusted TLS certificate (for domains or raw public IPs) via RFC 8555 ACME v2 HTTP-01.
func IssueACMECert(ctx context.Context, opts ACMEIssueOptions) (tls.Certificate, error) {
	dirURL := strings.TrimSpace(opts.DirectoryURL)
	if dirURL == "" {
		dirURL = LetsEncryptDirectoryURL
	}
	httpPort := opts.HTTPPort
	if httpPort == 0 {
		httpPort = 80
	}

	// 1. Parse and classify identifiers (DNS vs IP)
	var ids []acmeIdentifier
	var dnsNames []string
	var ipAddrs []net.IP
	hasIP := false
	seen := make(map[string]bool)
	for _, raw := range opts.DomainsOrIPs {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\n' || r == '\r' }) {
			v := strings.TrimSpace(part)
			if v == "" {
				continue
			}
			if ip := net.ParseIP(v); ip != nil {
				canon := ip.String()
				if seen["ip:"+canon] {
					continue
				}
				seen["ip:"+canon] = true
				hasIP = true
				ipAddrs = append(ipAddrs, ip)
				ids = append(ids, acmeIdentifier{Type: "ip", Value: canon})
			} else {
				d := strings.ToLower(v)
				if seen["dns:"+d] {
					continue
				}
				seen["dns:"+d] = true
				dnsNames = append(dnsNames, d)
				ids = append(ids, acmeIdentifier{Type: "dns", Value: d})
			}
		}
	}
	if len(ids) == 0 {
		return tls.Certificate{}, errors.New("请至少填写一个域名或公网 IP 地址")
	}

	// 2. Start ephemeral HTTP-01 challenge server on :80 (or HTTPPort)
	var tokenMu sync.RWMutex
	tokens := make(map[string]string)

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/acme-challenge/", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.URL.Path, "/.well-known/acme-challenge/")
		tokenMu.RLock()
		keyAuth, ok := tokens[tok]
		tokenMu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(keyAuth))
	})

	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", httpPort))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("无法绑定 %d 端口进行 HTTP-01 证书验证（请确认服务器 %d 端口未被 Nginx/其他程序占用且防火墙已放行）: %w", httpPort, httpPort, err)
	}
	chalSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = chalSrv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = chalSrv.Shutdown(shutCtx)
		cancel()
		_ = ln.Close()
	}()

	// 3. Load or generate ACME account key (ECDSA P-256)
	acctKey, err := loadOrCreateECKey(opts.AccountKeyPath)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("加载 ACME 账户密钥失败: %w", err)
	}

	client := &acmeClient{
		httpClient: &http.Client{Timeout: 25 * time.Second},
		acctKey:    acctKey,
	}

	// 4. Fetch ACME directory
	if err := client.discover(ctx, dirURL); err != nil {
		return tls.Certificate{}, fmt.Errorf("连接 ACME 证书机构失败: %w", err)
	}

	// 5. Register or lookup ACME account
	if err := client.registerAccount(ctx, strings.TrimSpace(opts.Email)); err != nil {
		return tls.Certificate{}, fmt.Errorf("注册 ACME 账户失败: %w", err)
	}

	// 6. Create Order (automatically use "shortlived" profile when issuing for IP addresses)
	orderReq := map[string]any{
		"identifiers": ids,
	}
	if hasIP {
		orderReq["profile"] = "shortlived"
	}
	orderBody, orderURL, err := client.signedPost(ctx, client.dir.NewOrder, orderReq)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("创建证书订单失败: %w", err)
	}
	var order acmeOrder
	if err := json.Unmarshal(orderBody, &order); err != nil {
		return tls.Certificate{}, err
	}

	thumbprint := jwkThumbprint(&acctKey.PublicKey)

	// 7. Complete HTTP-01 challenges for all authorizations
	for _, authzURL := range order.Authorizations {
		authzRaw, _, err := client.signedPost(ctx, authzURL, nil) // POST-as-GET
		if err != nil {
			return tls.Certificate{}, fmt.Errorf("获取授权信息失败: %w", err)
		}
		var az acmeAuthz
		if err := json.Unmarshal(authzRaw, &az); err != nil {
			return tls.Certificate{}, err
		}
		if az.Status == "valid" {
			continue
		}
		var chalURL, chalToken string
		for _, ch := range az.Challenges {
			if ch.Type == "http-01" {
				chalURL = ch.URL
				chalToken = ch.Token
				break
			}
		}
		if chalURL == "" {
			return tls.Certificate{}, fmt.Errorf("CA 未提供 %s 的 http-01 验证方式", az.Identifier.Value)
		}

		tokenMu.Lock()
		tokens[chalToken] = chalToken + "." + thumbprint
		tokenMu.Unlock()

		// Trigger validation
		if _, _, err := client.signedPost(ctx, chalURL, map[string]any{}); err != nil {
			return tls.Certificate{}, fmt.Errorf("触发 HTTP-01 验证失败: %w", err)
		}

		// Poll authorization until valid or invalid
		deadline := time.Now().Add(60 * time.Second)
		for {
			select {
			case <-ctx.Done():
				return tls.Certificate{}, ctx.Err()
			case <-time.After(1500 * time.Millisecond):
			}
			pollRaw, _, err := client.signedPost(ctx, authzURL, nil)
			if err != nil {
				return tls.Certificate{}, err
			}
			var curAz acmeAuthz
			if err := json.Unmarshal(pollRaw, &curAz); err != nil {
				return tls.Certificate{}, err
			}
			if curAz.Status == "valid" {
				break
			}
			if curAz.Status == "invalid" {
				errDetail := ""
				for _, c := range curAz.Challenges {
					if c.Type == "http-01" && c.Error != nil {
						b, _ := json.Marshal(c.Error)
						errDetail = string(b)
					}
				}
				return tls.Certificate{}, fmt.Errorf("HTTP-01 验证未通过 (%s): 请确认域名已解析到本机公网 IP 且公网 80 端口可访问 %s", az.Identifier.Value, errDetail)
			}
			if time.Now().After(deadline) {
				return tls.Certificate{}, fmt.Errorf("等待 CA 验证 %s 超时", az.Identifier.Value)
			}
		}
	}

	// 8. Generate leaf private key & CSR
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	csrTmpl := &x509.CertificateRequest{
		DNSNames:    dnsNames,
		IPAddresses: ipAddrs,
	}
	if len(dnsNames) > 0 && !hasIP {
		csrTmpl.Subject = pkix.Name{CommonName: dnsNames[0]}
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, csrTmpl, leafKey)
	if err != nil {
		return tls.Certificate{}, err
	}

	// 9. Finalize Order
	finRaw, _, err := client.signedPost(ctx, order.Finalize, map[string]any{
		"csr": base64.RawURLEncoding.EncodeToString(csrDER),
	})
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("提交 CSR 签发请求失败: %w", err)
	}
	_ = json.Unmarshal(finRaw, &order)

	// Poll order until status == "valid" and certificate URL is ready
	deadline := time.Now().Add(45 * time.Second)
	for order.Status != "valid" || order.Certificate == "" {
		if order.Status == "invalid" {
			b, _ := json.Marshal(order.Error)
			return tls.Certificate{}, fmt.Errorf("证书订单签发失败: %s", string(b))
		}
		if time.Now().After(deadline) {
			return tls.Certificate{}, errors.New("等待 CA 生成证书超时")
		}
		select {
		case <-ctx.Done():
			return tls.Certificate{}, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
		pollUrl := orderURL
		if pollUrl == "" {
			break
		}
		ordRaw, _, err := client.signedPost(ctx, pollUrl, nil)
		if err != nil {
			return tls.Certificate{}, err
		}
		if err := json.Unmarshal(ordRaw, &order); err != nil {
			return tls.Certificate{}, err
		}
	}
	if order.Certificate == "" {
		return tls.Certificate{}, errors.New("CA 未返回证书下载地址")
	}

	// 10. Download PEM certificate chain (retry briefly on 404 for Boulder async replication)
	var certPEM []byte
	var dlErr error
	for attempt := 0; attempt < 10; attempt++ {
		certPEM, _, dlErr = client.signedPostInner(ctx, order.Certificate, nil, false, "application/pem-certificate-chain")
		if dlErr == nil {
			break
		}
		if !strings.Contains(dlErr.Error(), "404") && !strings.Contains(dlErr.Error(), "Certificate not found") {
			break
		}
		select {
		case <-ctx.Done():
			return tls.Certificate{}, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
	if dlErr != nil {
		return tls.Certificate{}, fmt.Errorf("下载签发证书失败: %w", dlErr)
	}
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("校验证书密钥对失败: %w", err)
	}

	if opts.CertOutPath != "" && opts.KeyOutPath != "" {
		_ = os.MkdirAll(filepath.Dir(opts.CertOutPath), 0o755)
		if err := os.WriteFile(opts.CertOutPath, certPEM, 0o644); err != nil {
			return tls.Certificate{}, err
		}
		if err := os.WriteFile(opts.KeyOutPath, keyPEM, 0o600); err != nil {
			return tls.Certificate{}, err
		}
	}
	return tlsCert, nil
}

type acmeClient struct {
	httpClient *http.Client
	acctKey    *ecdsa.PrivateKey
	dir        acmeDirectory
	kid        string
	nonceMu    sync.Mutex
	nonce      string
}

func (c *acmeClient) discover(ctx context.Context, dirURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dirURL, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("directory HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(&c.dir)
}

func (c *acmeClient) registerAccount(ctx context.Context, email string) error {
	payload := map[string]any{
		"termsOfServiceAgreed": true,
	}
	if email != "" {
		payload["contact"] = []string{"mailto:" + email}
	}
	_, loc, err := c.signedPostInner(ctx, c.dir.NewAccount, payload, true, "")
	if err != nil {
		return err
	}
	if loc == "" {
		return errors.New("ACME 服务端未返回账户 KID Location")
	}
	c.kid = loc
	return nil
}

func (c *acmeClient) getNonce(ctx context.Context) (string, error) {
	c.nonceMu.Lock()
	if c.nonce != "" {
		n := c.nonce
		c.nonce = ""
		c.nonceMu.Unlock()
		return n, nil
	}
	c.nonceMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.dir.NewNonce, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	n := strings.TrimSpace(resp.Header.Get("Replay-Nonce"))
	if n == "" {
		return "", errors.New("未获取到 ACME Replay-Nonce")
	}
	return n, nil
}

func (c *acmeClient) saveNonce(n string) {
	n = strings.TrimSpace(n)
	if n == "" {
		return
	}
	c.nonceMu.Lock()
	c.nonce = n
	c.nonceMu.Unlock()
}

func (c *acmeClient) signedPost(ctx context.Context, targetURL string, payload any) ([]byte, string, error) {
	return c.signedPostInner(ctx, targetURL, payload, false, "")
}

func (c *acmeClient) signedPostInner(ctx context.Context, targetURL string, payload any, useJWK bool, accept string) ([]byte, string, error) {
	var payloadB64 string
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, "", err
		}
		payloadB64 = base64.RawURLEncoding.EncodeToString(raw)
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		nonce, err := c.getNonce(ctx)
		if err != nil {
			return nil, "", err
		}
		protected := map[string]any{
			"alg":   "ES256",
			"nonce": nonce,
			"url":   targetURL,
		}
		if useJWK {
			protected["jwk"] = ecPublicJWK(&c.acctKey.PublicKey)
		} else {
			protected["kid"] = c.kid
		}
		protRaw, _ := json.Marshal(protected)
		protB64 := base64.RawURLEncoding.EncodeToString(protRaw)

		signingInput := protB64 + "." + payloadB64
		digest := sha256.Sum256([]byte(signingInput))
		r, s, err := ecdsa.Sign(rand.Reader, c.acctKey, digest[:])
		if err != nil {
			return nil, "", err
		}
		var sig [64]byte
		rBytes := r.Bytes()
		sBytes := s.Bytes()
		copy(sig[32-len(rBytes):32], rBytes)
		copy(sig[64-len(sBytes):64], sBytes)
		sigB64 := base64.RawURLEncoding.EncodeToString(sig[:])

		jwsBody, _ := json.Marshal(map[string]string{
			"protected": protB64,
			"payload":   payloadB64,
			"signature": sigB64,
		})

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(jwsBody))
		if err != nil {
			return nil, "", err
		}
		req.Header.Set("Content-Type", "application/jose+json")
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, "", err
		}
		c.saveNonce(resp.Header.Get("Replay-Nonce"))
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return body, strings.TrimSpace(resp.Header.Get("Location")), nil
		}
		if strings.Contains(string(body), "badNonce") {
			lastErr = fmt.Errorf("ACME badNonce: %s", string(body))
			continue
		}
		return nil, "", fmt.Errorf("ACME HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil, "", lastErr
}

func ecPublicJWK(pub *ecdsa.PublicKey) map[string]string {
	var xBuf, yBuf [32]byte
	xb := pub.X.Bytes()
	yb := pub.Y.Bytes()
	copy(xBuf[32-len(xb):], xb)
	copy(yBuf[32-len(yb):], yb)
	return map[string]string{
		"crv": "P-256",
		"kty": "EC",
		"x":   base64.RawURLEncoding.EncodeToString(xBuf[:]),
		"y":   base64.RawURLEncoding.EncodeToString(yBuf[:]),
	}
}

// jwkThumbprint implements RFC 7638 canonical JWK SHA-256 thumbprint for P-256 keys.
func jwkThumbprint(pub *ecdsa.PublicKey) string {
	jwk := ecPublicJWK(pub)
	// Keys MUST be in lexicographical order: crv, kty, x, y
	canonical := fmt.Sprintf(`{"crv":"%s","kty":"%s","x":"%s","y":"%s"}`, jwk["crv"], jwk["kty"], jwk["x"], jwk["y"])
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func loadOrCreateECKey(path string) (*ecdsa.PrivateKey, error) {
	if path != "" {
		if raw, err := os.ReadFile(path); err == nil {
			if blk, _ := pem.Decode(raw); blk != nil {
				if k, err := x509.ParseECPrivateKey(blk.Bytes); err == nil {
					return k, nil
				}
			}
		}
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if der, err := x509.MarshalECPrivateKey(priv); err == nil {
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			_ = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600)
		}
	}
	return priv, nil
}
