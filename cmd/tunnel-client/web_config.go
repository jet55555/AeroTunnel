package main

import (
	"errors"
	"fmt"
	"net"
	"strings"

	"aerotunnel/internal/config"
	atcrypto "aerotunnel/internal/crypto"
)

func isClientWebLoopback(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateClientWebBind(value string) (string, error) {
	bind := strings.TrimSpace(value)
	if bind == "" {
		return "", errors.New("控制台监听地址不能为空")
	}
	if strings.EqualFold(bind, "localhost") {
		return bind, nil
	}
	ip := net.ParseIP(bind)
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("监听地址 %q 不是有效的 IPv4 地址", value)
	}
	if ip.IsLoopback() || ip.IsUnspecified() {
		return ip.String(), nil
	}
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.Equal(ip) {
				return ip.String(), nil
			}
		}
		return "", fmt.Errorf("监听地址 %s 不是本机网卡地址", ip.String())
	}
	return ip.String(), nil
}

// applyClientWebConfig updates only the console bind and optional management
// password. Existing mappings, tunnel credentials and a previous password are
// preserved unless changePassword is explicitly requested.
func applyClientWebConfig(cfg *config.ClientConfig, bind, newPassword string, changePassword bool) error {
	cfg.Lock()
	nextBind := cfg.WebBind
	nextHash := cfg.WebPasswordHash
	nextSecret := cfg.JWTSecret
	cfg.Unlock()

	if strings.TrimSpace(bind) != "" {
		validated, err := validateClientWebBind(bind)
		if err != nil {
			return err
		}
		nextBind = validated
	}
	if changePassword {
		if len(strings.TrimSpace(newPassword)) < 4 {
			return errors.New("客户端管理密码至少 4 位")
		}
		nextHash = atcrypto.HashPassword(newPassword)
		nextSecret = atcrypto.GenerateRandomHex(32)
	}
	if !isClientWebLoopback(nextBind) && nextHash == "" {
		return errors.New("非本机监听必须先设置至少 4 位客户端管理密码")
	}

	cfg.Lock()
	cfg.WebBind = nextBind
	cfg.WebPasswordHash = nextHash
	cfg.JWTSecret = nextSecret
	cfg.Unlock()
	return nil
}
