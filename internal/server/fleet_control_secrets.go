package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// sealSensitiveLocked encrypts stage C payloads at rest with a key derived
// from the persistent server Ed25519 seed. Plaintext is only ever passed in
// memory and over the already encrypted Mux stream.
func (h *FleetControlHub) sealSensitiveLocked(plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", nil
	}
	seed := h.serverPrv.Seed()
	sum := sha256.Sum256(append([]byte("aerotunnel-fleet-control-secret-v1|"), seed...))
	block, err := aes.NewCipher(sum[:])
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
	out := gcm.Seal(nil, nonce, plain, nil)
	return "v1." + base64.RawURLEncoding.EncodeToString(append(nonce, out...)), nil
}

func (h *FleetControlHub) openSensitiveLocked(sealed string) ([]byte, error) {
	if strings.TrimSpace(sealed) == "" {
		return nil, nil
	}
	if !strings.HasPrefix(sealed, "v1.") {
		return nil, errors.New("不支持的敏感载荷版本")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(sealed, "v1."))
	if err != nil {
		return nil, errors.New("敏感载荷编码无效")
	}
	seed := h.serverPrv.Seed()
	sum := sha256.Sum256(append([]byte("aerotunnel-fleet-control-secret-v1|"), seed...))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return nil, errors.New("敏感载荷长度无效")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return nil, errors.New("敏感载荷校验失败")
	}
	return plain, nil
}
