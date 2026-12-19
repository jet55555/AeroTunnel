package miner

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DigestClient is a zero-dependency HTTP client supporting RFC 2617 Digest Auth (MD5 / SHA-256)
// and Basic Auth fallback, built on Go's standard net/http.
type DigestClient struct {
	HTTP *http.Client
}

func NewDigestClient(timeout time.Duration) *DigestClient {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	tr := &http.Transport{
		MaxIdleConns:        128,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, // LAN miners commonly use self-signed HTTPS
	}
	return &DigestClient{
		HTTP: &http.Client{
			Timeout:   timeout,
			Transport: tr,
		},
	}
}

// Do performs an HTTP request with automatic Digest/Basic authentication retry on HTTP 401.
func (dc *DigestClient) Do(ctx context.Context, method, urlStr, contentType string, body []byte, username, password string) (int, []byte, http.Header, error) {
	buildReq := func(authHeader string) (*http.Request, error) {
		var rdr io.Reader
		if len(body) > 0 {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, urlStr, rdr)
		if err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		req.Header.Set("User-Agent", "AeroTunnel-Fleet/1.1")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		return req, nil
	}

	req1, err := buildReq("")
	if err != nil {
		return 0, nil, nil, err
	}
	resp1, err := dc.HTTP.Do(req1)
	if err != nil {
		return 0, nil, nil, err
	}
	data1, _ := io.ReadAll(io.LimitReader(resp1.Body, 512*1024))
	resp1.Body.Close()

	if resp1.StatusCode != http.StatusUnauthorized || (username == "" && password == "") {
		return resp1.StatusCode, data1, resp1.Header, nil
	}

	wwwAuth := resp1.Header.Get("WWW-Authenticate")
	if wwwAuth == "" {
		return resp1.StatusCode, data1, resp1.Header, nil
	}

	uri := req1.URL.RequestURI()
	authHeader := BuildAuthHeader(method, uri, username, password, wwwAuth)
	if authHeader == "" {
		return resp1.StatusCode, data1, resp1.Header, nil
	}

	req2, err := buildReq(authHeader)
	if err != nil {
		return 0, nil, nil, err
	}
	resp2, err := dc.HTTP.Do(req2)
	if err != nil {
		return 0, nil, nil, err
	}
	data2, _ := io.ReadAll(io.LimitReader(resp2.Body, 512*1024))
	resp2.Body.Close()
	return resp2.StatusCode, data2, resp2.Header, nil
}

// BuildAuthHeader generates an HTTP Authorization header (Digest or Basic) for a WWW-Authenticate challenge.
func BuildAuthHeader(method, uri, username, password, wwwAuth string) string {
	lowerAuth := strings.ToLower(strings.TrimSpace(wwwAuth))
	if strings.HasPrefix(lowerAuth, "digest ") {
		chal := parseDigestChallenge(wwwAuth[7:])
		if uri == "" {
			uri = "/"
		}
		return buildDigestHeader(method, uri, username, password, chal)
	}
	if strings.HasPrefix(lowerAuth, "basic") {
		cred := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
		return "Basic " + cred
	}
	return ""
}

func parseDigestChallenge(s string) map[string]string {
	out := make(map[string]string)
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == ',' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		startKey := i
		for i < n && s[i] != '=' && s[i] != ',' {
			i++
		}
		key := strings.ToLower(strings.TrimSpace(s[startKey:i]))
		if i >= n || s[i] != '=' {
			continue
		}
		i++ // skip '='
		for i < n && s[i] == ' ' {
			i++
		}
		var val string
		if i < n && s[i] == '"' {
			i++
			var sb strings.Builder
			for i < n && s[i] != '"' {
				if s[i] == '\\' && i+1 < n {
					i++
				}
				sb.WriteByte(s[i])
				i++
			}
			if i < n && s[i] == '"' {
				i++
			}
			val = sb.String()
		} else {
			startVal := i
			for i < n && s[i] != ',' {
				i++
			}
			val = strings.TrimSpace(s[startVal:i])
		}
		if key != "" {
			out[key] = val
		}
	}
	return out
}

func buildDigestHeader(method, uri, username, password string, chal map[string]string) string {
	realm := chal["realm"]
	nonce := chal["nonce"]
	opaque := chal["opaque"]
	alg := strings.ToUpper(strings.TrimSpace(chal["algorithm"]))
	if alg == "" {
		alg = "MD5"
	}

	hashFn := func(v string) string {
		if strings.HasPrefix(alg, "SHA-256") || strings.HasPrefix(alg, "SHA256") {
			sum := sha256.Sum256([]byte(v))
			return hex.EncodeToString(sum[:])
		}
		sum := md5.Sum([]byte(v))
		return hex.EncodeToString(sum[:])
	}

	cnonceBytes := make([]byte, 8)
	_, _ = rand.Read(cnonceBytes)
	cnonce := hex.EncodeToString(cnonceBytes)
	nc := "00000001"

	ha1 := hashFn(fmt.Sprintf("%s:%s:%s", username, realm, password))
	if strings.HasSuffix(alg, "-SESS") {
		ha1 = hashFn(fmt.Sprintf("%s:%s:%s", ha1, nonce, cnonce))
	}
	ha2 := hashFn(fmt.Sprintf("%s:%s", method, uri))

	qopRaw := chal["qop"]
	selectedQop := ""
	if qopRaw != "" {
		for _, q := range strings.Split(qopRaw, ",") {
			if strings.TrimSpace(q) == "auth" {
				selectedQop = "auth"
				break
			}
		}
	}

	var response string
	if selectedQop != "" {
		response = hashFn(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, nc, cnonce, selectedQop, ha2))
	} else {
		response = hashFn(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
	}

	parts := []string{
		fmt.Sprintf(`username="%s"`, escapeQuoted(username)),
		fmt.Sprintf(`realm="%s"`, escapeQuoted(realm)),
		fmt.Sprintf(`nonce="%s"`, escapeQuoted(nonce)),
		fmt.Sprintf(`uri="%s"`, escapeQuoted(uri)),
		fmt.Sprintf(`response="%s"`, response),
	}
	if chal["algorithm"] != "" {
		parts = append(parts, fmt.Sprintf(`algorithm=%s`, chal["algorithm"]))
	}
	if opaque != "" {
		parts = append(parts, fmt.Sprintf(`opaque="%s"`, escapeQuoted(opaque)))
	}
	if selectedQop != "" {
		parts = append(parts, fmt.Sprintf(`qop=%s`, selectedQop))
		parts = append(parts, fmt.Sprintf(`nc=%s`, nc))
		parts = append(parts, fmt.Sprintf(`cnonce="%s"`, cnonce))
	}
	return "Digest " + strings.Join(parts, ", ")
}

func escapeQuoted(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}
