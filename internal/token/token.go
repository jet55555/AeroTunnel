package token

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

const TokenPrefix = "AT1."

// PortHint describes an exported tunnel port suggested to clients.
type PortHint struct {
	Name       string `json:"name"`
	RemotePort uint16 `json:"remote_port"`
	LocalPort  uint16 `json:"local_port"`
	Protocol   string `json:"protocol,omitempty"`
}

// NodeToken holds all connection parameters needed by a client to auto-configure a tunnel.
type NodeToken struct {
	Version       int        `json:"v"`
	Title         string     `json:"title"`
	ServerAddr    string     `json:"server"`
	BackupServer  string     `json:"backup,omitempty"`
	PSK           string     `json:"psk"`
	Cipher        string     `json:"cipher"`
	Transport     string     `json:"transport"` // "tcp" or "tls"
	SNI           string     `json:"sni,omitempty"`
	ObfsPadding   bool       `json:"obfs"`
	Compress      bool       `json:"compress,omitempty"`
	CompressLevel int        `json:"compress_level,omitempty"`
	Mux           bool       `json:"mux,omitempty"`
	Ports         []PortHint `json:"ports"`
}

// Encode serializes NodeToken with a trailing 4-byte SHA-256 integrity checksum.
func Encode(t NodeToken) (string, error) {
	if t.Version == 0 {
		t.Version = 1
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	payload := append(raw, sum[:4]...)
	return TokenPrefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

// Decode parses and verifies an AT1.<...> node connection token.
func Decode(encoded string) (*NodeToken, error) {
	encoded = strings.TrimSpace(encoded)
	if !strings.HasPrefix(encoded, TokenPrefix) {
		return nil, errors.New("无效的接入码前缀，应以 AT1. 开头")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(encoded, TokenPrefix))
	if err != nil {
		return nil, errors.New("接入码 Base64 解码失败")
	}
	if len(raw) < 6 {
		return nil, errors.New("接入码长度无效")
	}
	body := raw[:len(raw)-4]
	checksum := raw[len(raw)-4:]
	sum := sha256.Sum256(body)
	for i := 0; i < 4; i++ {
		if checksum[i] != sum[i] {
			return nil, errors.New("接入码校验和不匹配，请检查是否复制完整")
		}
	}
	var out NodeToken
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, errors.New("接入码 JSON 格式损坏")
	}
	if out.ServerAddr == "" || out.PSK == "" {
		return nil, errors.New("接入码缺少服务端地址或密钥")
	}
	if out.Cipher == "" {
		out.Cipher = "aes-256-gcm"
	}
	if out.Transport == "" {
		out.Transport = "tcp"
	}
	return &out, nil
}
