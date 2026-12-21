package miner

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	IPModeDHCP   = "dhcp"
	IPModeStatic = "static"

	NetworkApplySourceSingle = "single"
	NetworkApplySourceBatch  = "batch"

	NetworkRebootRequested   = "requested"
	NetworkRebootAutomatic   = "automatic"
	NetworkRebootFailed      = "failed"
	NetworkRebootNotRequired = "not_required"
)

// NetworkConfig is both the observed network state and the desired static/DHCP
// configuration sent to a miner. Mode is "static" or "dhcp"; an empty Mode in a
// MinerSnapshot means the brand/firmware could not report it (not "DHCP").
type NetworkConfig struct {
	Mode     string   `json:"mode,omitempty"`
	IP       string   `json:"ip,omitempty"`
	Netmask  string   `json:"netmask,omitempty"`
	Gateway  string   `json:"gateway,omitempty"`
	DNS      []string `json:"dns,omitempty"`
	Hostname string   `json:"hostname,omitempty"`
}

// NetworkCapabilities describes what one brand's real management API supports.
// The client UI uses this matrix to show or hide fields instead of assuming all
// miners accept the same settings.
type NetworkCapabilities struct {
	Read           bool `json:"read"`
	StaticIP       bool `json:"static_ip"`
	DHCP           bool `json:"dhcp"`
	Hostname       bool `json:"hostname"`
	DNSMax         int  `json:"dns_max"`
	DNSOnDHCP      bool `json:"dns_on_dhcp"`
	AutoReboot     bool `json:"auto_reboot"`
	RebootRequired bool `json:"reboot_required"`
}

// NetworkDriver is implemented by brands whose firmware supports changing the
// management network configuration. Generic/unknown CGMiner devices stay read-only.
type NetworkDriver interface {
	NetworkCapabilities() NetworkCapabilities
	SetNetworkConfig(ctx context.Context, ip string, cfg NetworkConfig, creds []Credential) error
}

// NetworkCapabilitiesForBrand returns the verified capability matrix:
//   - Antminer: official Digest CGI get_network_info/set_network_conf (one DNS).
//   - WhatsMiner: get_miner_info + encrypted net_config (up to two DNS, auto reboot).
//   - Avalon: ascset ip/dns write; newer K230 Web UI exposes updatenetwork.cgi
//     readback while older firmware may not support it (best-effort per miner).
//   - Generic/unknown: unknown state, read-only.
func NetworkCapabilitiesForBrand(brand string) NetworkCapabilities {
	switch strings.ToLower(strings.TrimSpace(brand)) {
	case BrandAntminer:
		return NetworkCapabilities{Read: true, StaticIP: true, DHCP: true, Hostname: true, DNSMax: 1}
	case BrandWhatsMiner:
		return NetworkCapabilities{Read: true, StaticIP: true, DHCP: true, Hostname: true, DNSMax: 2, AutoReboot: true}
	case BrandAvalon:
		return NetworkCapabilities{Read: true, StaticIP: true, DHCP: true, DNSMax: 2, DNSOnDHCP: true, RebootRequired: true}
	case BrandIceRiver:
		// IceRiver userpanel reports DHCP/static, address, gateway, DNS and host.
		// Network writes are not enabled in the P0 read-only driver.
		return NetworkCapabilities{Read: true}
	default:
		return NetworkCapabilities{}
	}
}

// NormalizeNetworkConfig trims user input, normalizes mode aliases and splits
// DNS values supplied as one string by API/UI callers.
func NormalizeNetworkConfig(cfg NetworkConfig) NetworkConfig {
	cfg.Mode = normalizeIPMode(cfg.Mode)
	cfg.IP = strings.TrimSpace(cfg.IP)
	cfg.Netmask = strings.TrimSpace(cfg.Netmask)
	cfg.Gateway = strings.TrimSpace(cfg.Gateway)
	cfg.Hostname = strings.TrimSpace(cfg.Hostname)
	cfg.DNS = NormalizeDNSList(cfg.DNS)
	return cfg
}

func normalizeIPMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case IPModeDHCP, "auto", "dynamic", "dynamic ip", "dhcpv4", "自动", "自动获取":
		return IPModeDHCP
	case IPModeStatic, "static ip", "staticip", "fixed", "fixed ip", "manual", "静态", "静态 ip", "静态ip":
		return IPModeStatic
	default:
		return ""
	}
}

// NormalizeDNSList accepts either a slice of addresses or strings containing
// space/comma/semicolon separated addresses, and returns a de-duplicated list.
func NormalizeDNSList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, raw := range in {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			switch r {
			case ' ', ',', ';', '\n', '\r', '\t', '，', '；':
				return true
			}
			return false
		}) {
			v := strings.TrimSpace(part)
			if v == "" || seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// ValidateNetworkConfig validates a desired configuration against the target
// brand's actual capabilities. Addresses are intentionally restricted to IPv4
// because the supported brand APIs only configure IPv4 LAN networking.
func ValidateNetworkConfig(cfg NetworkConfig, brand string) error {
	return validateNetworkConfig(cfg, BrandLabel(brand), NetworkCapabilitiesForBrand(brand))
}

func validateNetworkConfig(cfg NetworkConfig, label string, caps NetworkCapabilities) error {
	cfg = NormalizeNetworkConfig(cfg)
	switch cfg.Mode {
	case "":
		return errors.New("请选择 IP 分配方式（静态 IP 或 DHCP）")
	case IPModeDHCP:
		if !caps.DHCP {
			return fmt.Errorf("%s不支持切换 DHCP", label)
		}
		if err := validateOptionalHostname(cfg.Hostname, caps); err != nil {
			return err
		}
		if len(cfg.DNS) > 0 {
			if !caps.DNSOnDHCP {
				return fmt.Errorf("%s切换 DHCP 时不支持同时设置 DNS", label)
			}
			if err := validateDNSList(cfg.DNS, caps); err != nil {
				return err
			}
		}
		return nil
	case IPModeStatic:
		if !caps.StaticIP {
			return fmt.Errorf("%s不支持设置静态 IP", label)
		}
		if cfg.IP == "" || cfg.Netmask == "" || cfg.Gateway == "" {
			return errors.New("静态 IP 模式必须填写 IP 地址、子网掩码和网关")
		}
		ip := net.ParseIP(cfg.IP).To4()
		if ip == nil || !usableUnicastIPv4(ip) {
			return fmt.Errorf("IP 地址无效或不可用: %s", cfg.IP)
		}
		maskIP := net.ParseIP(cfg.Netmask).To4()
		if maskIP == nil {
			return fmt.Errorf("子网掩码无效: %s（示例 255.255.255.0）", cfg.Netmask)
		}
		mask := net.IPMask(maskIP)
		ones, bits := mask.Size()
		if bits != 32 || ones < 1 || ones > 30 {
			return fmt.Errorf("子网掩码无效: %s（示例 255.255.255.0）", cfg.Netmask)
		}
		network := ip.Mask(mask)
		broadcast := make(net.IP, net.IPv4len)
		for i := range broadcast {
			broadcast[i] = network[i] | ^mask[i]
		}
		if ip.Equal(network) || ip.Equal(broadcast) {
			return fmt.Errorf("IP 地址 %s 是网段或广播地址，不能分配给矿机", cfg.IP)
		}
		gw := net.ParseIP(cfg.Gateway).To4()
		if gw == nil || !usableUnicastIPv4(gw) {
			return fmt.Errorf("网关地址无效: %s", cfg.Gateway)
		}
		if gw.Equal(ip) {
			return errors.New("网关不能与矿机 IP 地址相同")
		}
		if !network.Equal(gw.Mask(mask)) || gw.Equal(network) || gw.Equal(broadcast) {
			return fmt.Errorf("网关 %s 与 IP %s/%s 不在同一可用网段", cfg.Gateway, cfg.IP, cfg.Netmask)
		}
		if len(cfg.DNS) == 0 {
			return errors.New("静态 IP 模式至少填写一个 DNS 服务器地址")
		}
		if err := validateDNSList(cfg.DNS, caps); err != nil {
			return err
		}
		return validateOptionalHostname(cfg.Hostname, caps)
	default:
		return errors.New("仅支持设置为静态 IP 或 DHCP")
	}
}

func cloneNetworkConfig(cfg NetworkConfig) NetworkConfig {
	cfg.DNS = append([]string(nil), cfg.DNS...)
	return cfg
}

func cloneNetworkApplyRecord(rec *NetworkApplyRecord) *NetworkApplyRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	cp.Config = cloneNetworkConfig(rec.Config)
	return &cp
}

func usableUnicastIPv4(ip net.IP) bool {
	if ip == nil || ip.To4() == nil {
		return false
	}
	return !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast() && !ip.Equal(net.IPv4bcast)
}

func validateDNSList(list []string, caps NetworkCapabilities) error {
	if caps.DNSMax > 0 && len(list) > caps.DNSMax {
		return fmt.Errorf("该品牌最多支持 %d 个 DNS 服务器地址", caps.DNSMax)
	}
	for _, raw := range list {
		ip := net.ParseIP(strings.TrimSpace(raw)).To4()
		if ip == nil || !usableUnicastIPv4(ip) {
			return fmt.Errorf("DNS 服务器地址无效: %s", raw)
		}
	}
	return nil
}

func validateOptionalHostname(hostname string, caps NetworkCapabilities) error {
	h := strings.TrimSpace(hostname)
	if h == "" {
		return nil
	}
	if !caps.Hostname {
		return errors.New("该品牌不支持设置主机名")
	}
	if len(h) > 63 {
		return errors.New("主机名不能超过 63 个字符")
	}
	for _, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return errors.New("主机名只能包含字母、数字、点、短横线和下划线")
	}
	if strings.HasPrefix(h, "-") || strings.HasSuffix(h, "-") || strings.Contains(h, "..") {
		return errors.New("主机名格式无效")
	}
	return nil
}

func joinDNSServers(dns []string) string {
	return strings.Join(dns, " ")
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// parseNumericSegment parses a decimal octet with optional leading zeroes.
func parseNumericSegment(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 || v > 255 {
		return 0, false
	}
	return v, true
}

func annotateWorkerIP(m *MinerSnapshot) {
	m.WorkerSuffix = ""
	m.WorkerIPMismatch = false
	for _, p := range m.Pools {
		if strings.TrimSpace(p.User) == "" {
			continue
		}
		m.WorkerSuffix, m.WorkerIPMismatch = WorkerIPMismatch(p.User, m.IP)
		return
	}
}

// applyMinerNetwork validates a network change against the brand capability
// matrix, sends it through the brand's real Driver, and records the successful
// submission as a non-live history entry. It never rewrites the ledger IP
// before the miner confirms the change; callers should re-scan the new subnet
// after an IP change/reboot.
func (m *Manager) applyMinerNetwork(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential, cfg NetworkConfig, source string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg = NormalizeNetworkConfig(cfg)
	if err := ValidateNetworkConfig(cfg, snap.Brand); err != nil {
		return "", err
	}
	nd, ok := drv.(NetworkDriver)
	if !ok {
		return "", fmt.Errorf("%s暂不支持下发网络配置", BrandLabel(snap.Brand))
	}
	if err := nd.SetNetworkConfig(ctx, snap.IP, cfg, creds); err != nil {
		return "", err
	}

	caps := NetworkCapabilitiesForBrand(snap.Brand)
	rebootStatus := NetworkRebootNotRequired
	rebootNote := ""
	if caps.RebootRequired {
		if err := drv.Reboot(ctx, snap.IP, creds); err != nil {
			// The configuration write already succeeded; a reboot command over
			// the changing network may legitimately disconnect before replying.
			m.logger.Warn("fleet", "矿机 %s [%s] 网络配置已写入，但自动重启下发失败: %v", snap.IP, BrandLabel(snap.Brand), err)
			rebootStatus = NetworkRebootFailed
			rebootNote = "；自动重启响应异常，若网络未生效请手动重启矿机"
		} else {
			rebootStatus = NetworkRebootRequested
			rebootNote = "；已请求矿机重启"
		}
	} else if caps.AutoReboot {
		rebootStatus = NetworkRebootAutomatic
	}

	m.mu.Lock()
	if cur, exists := m.miners[snap.IP]; exists {
		cur.NetworkApplied = &NetworkApplyRecord{
			Config:       cloneNetworkConfig(cfg),
			AppliedAtTs:  time.Now().UnixMilli(),
			Source:       source,
			RebootStatus: rebootStatus,
		}
		m.miners[snap.IP] = cur
	}
	m.mu.Unlock()
	m.saveState()

	m.logger.Info("fleet", "已下发矿机网络配置: %s [%s] mode=%s ip=%s", snap.IP, BrandLabel(snap.Brand), cfg.Mode, cfg.IP)
	if cfg.Mode == IPModeDHCP {
		return "已下发 DHCP 切换配置，矿机重新获取地址后请重新扫描网段" + rebootNote, nil
	}
	return "网络配置已下发；如更改了 IP，请等待重启/生效后重新扫描新网段" + rebootNote, nil
}

// SetMinerNetwork validates a single-miner network change against the brand
// capability matrix and sends it through that brand's real Driver. It never
// rewrites the ledger IP before the miner confirms the change; callers should
// re-scan the new subnet after an IP change/reboot.
func (m *Manager) SetMinerNetwork(ctx context.Context, ip string, cfg NetworkConfig) (string, error) {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "", errors.New("缺少矿机 IP")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.RLock()
	snap, ok := m.miners[ip]
	drv := m.driverMap[snap.Brand]
	creds := append([]Credential(nil), m.cfg.Credentials...)
	m.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("未找到已纳管矿机: %s", ip)
	}
	if drv == nil {
		return "", fmt.Errorf("未找到 %s 的矿机驱动", BrandLabel(snap.Brand))
	}
	return m.applyMinerNetwork(ctx, drv, snap, creds, cfg, NetworkApplySourceSingle)
}

func batchNetworkValidationCapabilities() NetworkCapabilities {
	// Shared batch fields are checked independently from the per-brand limits:
	// unsupported brands or brand-specific DNS/hostname restrictions are
	// reported on their individual job items so they do not block other miners.
	return NetworkCapabilities{
		Read:      true,
		StaticIP:  true,
		DHCP:      true,
		Hostname:  true,
		DNSMax:    2,
		DNSOnDHCP: true,
	}
}

// StartBatchNetwork launches a serial asynchronous batch network update.
// Static mode keeps each miner's current ledger IP unless targets maps its
// original IP to another desired IPv4 address. In DHCP mode targets is unused.
// Shared mask/gateway/DNS come from cfg; cfg.IP is ignored in favor of targets.
func (m *Manager) StartBatchNetwork(ips []string, cfg NetworkConfig, targets map[string]string) (*BatchJob, error) {
	cleanIPs := uniqueTrimmedStrings(ips)
	if len(cleanIPs) == 0 {
		return nil, errors.New("请至少选择一台矿机")
	}
	cfg = NormalizeNetworkConfig(cfg)
	switch cfg.Mode {
	case IPModeStatic, IPModeDHCP:
	case "":
		return nil, errors.New("请选择 IP 分配方式（静态 IP 或 DHCP）")
	default:
		return nil, errors.New("仅支持设置为静态 IP 或 DHCP")
	}
	if cfg.Mode == IPModeDHCP && len(targets) > 0 {
		return nil, errors.New("DHCP 模式不需要逐台目标 IP 映射")
	}

	cleanTargets := make(map[string]string, len(targets))
	for rawIP, rawTarget := range targets {
		if sourceIP := strings.TrimSpace(rawIP); sourceIP != "" {
			cleanTargets[sourceIP] = strings.TrimSpace(rawTarget)
		}
	}

	m.mu.RLock()
	snaps := make([]MinerSnapshot, 0, len(cleanIPs))
	inventoryIPs := make(map[string]bool, len(m.miners))
	for ip := range m.miners {
		inventoryIPs[ip] = true
	}
	for _, ip := range cleanIPs {
		snap, ok := m.miners[ip]
		if !ok {
			m.mu.RUnlock()
			return nil, fmt.Errorf("未找到已纳管矿机: %s", ip)
		}
		snaps = append(snaps, snap)
	}
	m.mu.RUnlock()

	plans := make(map[string]NetworkConfig, len(snaps))
	targetOwners := make(map[string]string, len(snaps))
	eligible := 0
	for _, snap := range snaps {
		itemCfg := cloneNetworkConfig(cfg)
		if itemCfg.Mode == IPModeStatic {
			target := cleanTargets[snap.IP]
			if target == "" {
				target = snap.IP // default: keep the current DHCP/static address
			}
			itemCfg.IP = target
		}
		if err := validateNetworkConfig(itemCfg, "批量网络配置", batchNetworkValidationCapabilities()); err != nil {
			return nil, fmt.Errorf("矿机 %s: %w", snap.IP, err)
		}
		if itemCfg.Mode == IPModeStatic {
			// Store the canonical dotted IPv4 after validation.
			itemCfg.IP = net.ParseIP(itemCfg.IP).To4().String()
		}

		caps := NetworkCapabilitiesForBrand(snap.Brand)
		supported := (itemCfg.Mode == IPModeStatic && caps.StaticIP) || (itemCfg.Mode == IPModeDHCP && caps.DHCP)
		if supported {
			eligible++
			if itemCfg.Mode == IPModeStatic {
				if owner, exists := targetOwners[itemCfg.IP]; exists {
					return nil, fmt.Errorf("目标 IP %s 重复：矿机 %s 与 %s 不能使用同一地址", itemCfg.IP, owner, snap.IP)
				}
				if inventoryIPs[itemCfg.IP] && itemCfg.IP != snap.IP {
					return nil, fmt.Errorf("目标 IP %s 已被已纳管矿机占用，请先确认该地址空闲或从台账移除旧矿机", itemCfg.IP)
				}
				targetOwners[itemCfg.IP] = snap.IP
			}
		}
		plans[snap.IP] = itemCfg
	}
	if eligible == 0 {
		return nil, errors.New("所选矿机均不支持下发网络配置")
	}

	summary := fmt.Sprintf("批量修改网络（%d 台）", len(cleanIPs))
	return m.startBatchJobWithLimit("set_network", summary, cleanIPs, 1, 30*time.Second, func(ctx context.Context, drv Driver, snap MinerSnapshot, creds []Credential) (string, error) {
		itemCfg, ok := plans[snap.IP]
		if !ok {
			return "", errors.New("缺少该矿机的网络下发参数")
		}
		return m.applyMinerNetwork(ctx, drv, snap, creds, itemCfg, NetworkApplySourceBatch)
	})
}
