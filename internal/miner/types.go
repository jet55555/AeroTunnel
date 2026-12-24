package miner

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sort"
	"strings"

	"aerotunnel/internal/fault"
)

const (
	BrandAntminer   = "antminer"
	BrandWhatsMiner = "whatsminer"
	BrandAvalon     = "avalon"
	BrandJasminer   = "jasminer"
	BrandGoldshell  = "goldshell"
	BrandIPollo     = "ipollo"
	BrandIceRiver   = "iceriver"
	BrandBitdeer    = "bitdeer"
	BrandAuradine   = "auradine"
	BrandGeneric    = "generic"

	StatusOnline  = "online"
	StatusWarn    = "warn"
	StatusError   = "error"
	StatusOffline = "offline"

	PowerNormal = "normal"
	PowerLow    = "low"
	PowerSleep  = "sleep"

	AlertOffline    = "offline"
	AlertHighTemp   = "high_temp"
	AlertZeroHash   = "zero_hash"
	AlertChainFault = "chain_fault"
	AlertFanFault   = "fan_fault"

	MaxExpandIPs = 65536
)

// BrandLabel returns a human-readable Chinese/English label for a brand ID.
func BrandLabel(brand string) string {
	switch strings.ToLower(strings.TrimSpace(brand)) {
	case BrandAntminer:
		return "蚂蚁 Antminer"
	case BrandWhatsMiner:
		return "神马 WhatsMiner"
	case BrandAvalon:
		return "阿瓦隆 Avalon"
	case BrandJasminer:
		return "茉莉 Jasminer"
	case BrandGoldshell:
		return "金贝 Goldshell"
	case BrandIPollo:
		return "iPollo"
	case BrandIceRiver:
		return "冰河 IceRiver"
	case BrandBitdeer:
		return "Bitdeer SEALMINER"
	case BrandAuradine:
		return "Auradine Teraflux"
	default:
		return "通用 CGMiner"
	}
}

// PoolEntry describes one stratum pool slot on a miner (typically 3 slots).
type PoolEntry struct {
	URL      string `json:"url"`
	User     string `json:"user"`
	Pass     string `json:"pass,omitempty"`
	Status   string `json:"status,omitempty"` // Alive / Dead / Disabled
	Accepted int64  `json:"accepted,omitempty"`
	Rejected int64  `json:"rejected,omitempty"`
}

// Credential stores per-brand, per-model, or per-CIDR authentication credentials for miner write/HTTP APIs.
type Credential struct {
	Brand    string `json:"brand"`           // antminer / whatsminer / avalon / *
	Model    string `json:"model,omitempty"` // optional model keyword/prefix
	CIDR     string `json:"cidr,omitempty"`  // optional subnet restriction
	Username string `json:"username"`
	Password string `json:"password"`
}

// NetworkApplyRecord is the last network configuration this AeroTunnel
// instance successfully submitted to a miner. It is intentionally kept apart
// from MinerSnapshot.Network: it is a history record, not a live readback, and
// must never be presented as the miner's currently active configuration.
type NetworkApplyRecord struct {
	Config       NetworkConfig `json:"config"`
	AppliedAtTs  int64         `json:"applied_at_ts"`
	Source       string        `json:"source,omitempty"`        // single / batch
	RebootStatus string        `json:"reboot_status,omitempty"` // requested / automatic / failed / not_required
}

// MinerSnapshot holds the latest observed state and inventory metadata of one miner.
type MinerSnapshot struct {
	IP               string              `json:"ip"`
	MAC              string              `json:"mac,omitempty"`
	Brand            string              `json:"brand"`
	Model            string              `json:"model,omitempty"`
	Network          *NetworkConfig      `json:"network,omitempty"`
	NetworkApplied   *NetworkApplyRecord `json:"network_applied,omitempty"`
	WorkerSuffix     string              `json:"worker_suffix,omitempty"`
	WorkerIPMismatch bool                `json:"worker_ip_mismatch,omitempty"`
	Firmware         string              `json:"firmware,omitempty"`
	Algorithm        string              `json:"algorithm,omitempty"`
	HashUnit         string              `json:"hash_unit,omitempty"` // TH/s, GH/s, MH/s
	HashrateRT       float64             `json:"hashrate_rt"`         // real-time hashrate in HashUnit
	HashrateAvg      float64             `json:"hashrate_avg"`        // average hashrate in HashUnit
	HashrateGHS      float64             `json:"hashrate_ghs"`        // normalized GH/s for aggregation
	HashrateAvgGHS   float64             `json:"hashrate_avg_ghs,omitempty"`
	RatedHashGHS     float64             `json:"rated_hash_ghs,omitempty"` // factory / nominal GH/s
	TempChipMax      float64             `json:"temp_chip_max"`
	TempChipAvg      float64             `json:"temp_chip_avg,omitempty"`
	TempBoardMax     float64             `json:"temp_board_max"`
	CoolingType      string              `json:"cooling_type,omitempty"` // hydro / air
	FanRPMs          []int               `json:"fan_rpms,omitempty"`
	PowerWatts       int                 `json:"power_watts,omitempty"`
	PowerEstimated   bool                `json:"power_estimated,omitempty"` // true when power is estimated by model efficiency
	PowerRateJT      float64             `json:"power_rate_jt,omitempty"`   // J/TH efficiency
	PowerMode        string              `json:"power_mode,omitempty"`      // normal / low / sleep
	UptimeSec        int64               `json:"uptime_sec,omitempty"`
	ChainsTotal      int                 `json:"chains_total,omitempty"`
	ChainsAlive      int                 `json:"chains_alive,omitempty"`
	Accepted         int64               `json:"accepted,omitempty"`
	Rejected         int64               `json:"rejected,omitempty"`
	RejectRate       float64             `json:"reject_rate,omitempty"`
	Pools            []PoolEntry         `json:"pools,omitempty"`
	Status           string              `json:"status"` // online / warn / error / offline
	Alerts           []string            `json:"alerts,omitempty"`
	LastError        string              `json:"last_error,omitempty"`
	Tag              string              `json:"tag,omitempty"` // rack / shelf / owner note
	BlinkOn          bool                `json:"blink_on,omitempty"`
	CanWrite         bool                `json:"can_write"`
	UpdatedAtTs      int64               `json:"updated_at_ts"`
	LastSuccessTs    int64               `json:"last_success_ts,omitempty"` // last successful telemetry poll
	FirstSeenTs      int64               `json:"first_seen_ts,omitempty"`
	ConsecFailures   int                 `json:"consec_failures,omitempty"`
	PrimaryFault     *fault.Brief        `json:"primary_fault,omitempty"` // compact derived summary for list APIs
	FaultCount       int                 `json:"fault_count,omitempty"`
	faultSignals     *fault.Signals      // optional raw vendor evidence; never persisted or exposed in state JSON
}

// FleetConfig controls scanning, polling, alert thresholds and credentials.
type FleetConfig struct {
	Enabled               bool         `json:"enabled"`
	Subnets               []string     `json:"subnets,omitempty"`
	Concurrency           int          `json:"concurrency,omitempty"`
	PollIntervalSec       int          `json:"poll_interval_sec,omitempty"`
	AutoPoll              bool         `json:"auto_poll"`
	MaxTempC              float64      `json:"max_temp_c,omitempty"`
	TimeoutMS             int          `json:"timeout_ms,omitempty"`
	DisableAutoLoginProxy bool         `json:"disable_auto_login_proxy,omitempty"`
	Credentials           []Credential `json:"credentials,omitempty"`
}

// DefaultCredentials returns common factory defaults tried in order when no custom rule matches.
func DefaultCredentials() []Credential {
	return []Credential{
		{Brand: BrandAntminer, Username: "root", Password: "root"},
		{Brand: BrandWhatsMiner, Username: "admin", Password: "admin"},
		{Brand: BrandAvalon, Username: "root", Password: ""},
		{Brand: BrandAvalon, Username: "root", Password: "root"},
		{Brand: BrandAvalon, Username: "admin", Password: "admin"},
		{Brand: BrandIceRiver, Username: "admin", Password: "12345678"},
		{Brand: BrandAuradine, Username: "admin", Password: "admin"},
	}
}

// ScanStatus reports real-time subnet discovery progress.
type ScanStatus struct {
	Running     bool     `json:"running"`
	Subnets     []string `json:"subnets,omitempty"`
	TotalIPs    int      `json:"total_ips"`
	ScannedIPs  int      `json:"scanned_ips"`
	FoundCount  int      `json:"found_count"`
	StartedAtTs int64    `json:"started_at_ts,omitempty"`
	EndedAtTs   int64    `json:"ended_at_ts,omitempty"`
	LastError   string   `json:"last_error,omitempty"`
}

// BatchPoolTarget defines one pool slot template in a batch pool update request.
type BatchPoolTarget struct {
	URL          string `json:"url"`
	UserTemplate string `json:"user_template"` // e.g. "mywallet.{ip3}x{ip4}" or "mywallet.{orig_suffix}"
	Pass         string `json:"pass"`
	KeepIfEmpty  bool   `json:"keep_if_empty,omitempty"`
}

// BatchJobItem records per-miner execution outcome for a batch task.
type BatchJobItem struct {
	IP         string `json:"ip"`
	Brand      string `json:"brand,omitempty"`
	Model      string `json:"model,omitempty"`
	Status     string `json:"status"` // pending / running / ok / failed / skipped
	Message    string `json:"message,omitempty"`
	FinishedTs int64  `json:"finished_ts,omitempty"`
}

// BatchJob tracks an asynchronous bulk operation over selected miners.
type BatchJob struct {
	ID          string         `json:"id"`
	Action      string         `json:"action"` // set_pools / set_network / reboot / blink_on / blink_off / power_normal / power_low / power_sleep / refresh
	Summary     string         `json:"summary"`
	Running     bool           `json:"running"`
	Cancelled   bool           `json:"cancelled,omitempty"`
	Total       int            `json:"total"`
	Done        int            `json:"done"`
	Succeeded   int            `json:"succeeded"`
	Failed      int            `json:"failed"`
	StartedAtTs int64          `json:"started_at_ts"`
	EndedAtTs   int64          `json:"ended_at_ts,omitempty"`
	Items       []BatchJobItem `json:"items"`
}

// FleetSummary aggregates fleet-wide metrics for the dashboard header cards.
type FleetSummary struct {
	Total                 int            `json:"total"`
	Online                int            `json:"online"`
	Warn                  int            `json:"warn"`
	Error                 int            `json:"error"`
	Offline               int            `json:"offline"`
	HighTempCount         int            `json:"high_temp_count"`
	ZeroHashCount         int            `json:"zero_hash_count"`
	ChainFaultCnt         int            `json:"chain_fault_count"`
	TotalHashTHS          float64        `json:"total_hash_ths"`
	TotalAvgHashTHS       float64        `json:"total_avg_hash_ths,omitempty"`
	TotalPowerW           int64          `json:"total_power_w"`
	HydroCount            int            `json:"hydro_count,omitempty"`
	AirCount              int            `json:"air_count,omitempty"`
	WorkerIPMismatchCount int            `json:"worker_ip_mismatch_count,omitempty"`
	ByBrand               map[string]int `json:"by_brand"`
	UpdatedAtTs           int64          `json:"updated_at_ts"`
}

// FleetStateSnapshot is returned by GET /api/fleet/state.
type FleetStateSnapshot struct {
	Summary             FleetSummary                   `json:"summary"`
	Scan                ScanStatus                     `json:"scan"`
	ActiveJob           *BatchJob                      `json:"active_job,omitempty"`
	RecentJobs          []BatchJob                     `json:"recent_jobs,omitempty"`
	Miners              []MinerSnapshot                `json:"miners"`
	LocalRanges         []string                       `json:"local_ranges,omitempty"`
	NetworkCapabilities map[string]NetworkCapabilities `json:"network_capabilities,omitempty"`
}

// Driver abstracts brand-specific miner detection, telemetry collection, and control commands.
type Driver interface {
	Brand() string
	Detect(ctx context.Context, ip string, creds []Credential) (bool, *MinerSnapshot, error)
	FetchStats(ctx context.Context, ip string, creds []Credential) (*MinerSnapshot, error)
	SetPools(ctx context.Context, ip string, pools []PoolEntry, creds []Credential) error
	Reboot(ctx context.Context, ip string, creds []Credential) error
	Blink(ctx context.Context, ip string, enable bool, creds []Credential) error
	SetPowerMode(ctx context.Context, ip string, mode string, creds []Credential) error
}

// MatchCredentials filters and orders candidate credentials for a given brand and IP.
func MatchCredentials(all []Credential, brand, ipStr string) []Credential {
	return MatchCredentialsForMiner(all, brand, "", ipStr)
}

// MatchCredentialsForMiner orders credentials by specificity:
// model+CIDR > model > brand+CIDR > brand default > wildcard > factory defaults.
func MatchCredentialsForMiner(all []Credential, brand, model, ipStr string) []Credential {
	ip := net.ParseIP(strings.TrimSpace(ipStr))
	brand = strings.ToLower(strings.TrimSpace(brand))
	modelUpper := strings.ToUpper(strings.TrimSpace(model))

	var modelCIDR, modelOnly, brandCIDR, brandOnly, wildcard []Credential
	for _, c := range all {
		cb := strings.ToLower(strings.TrimSpace(c.Brand))
		if cb != "" && cb != "*" && brand != "" && cb != brand {
			continue
		}
		cidr := strings.TrimSpace(c.CIDR)
		cidrMatched := false
		if cidr != "" {
			_, ipNet, err := net.ParseCIDR(cidr)
			if err != nil || ip == nil || !ipNet.Contains(ip) {
				continue
			}
			cidrMatched = true
		}
		mPat := strings.ToUpper(strings.TrimSpace(strings.TrimSuffix(c.Model, "*")))
		if mPat != "" {
			if modelUpper == "" || !strings.Contains(modelUpper, mPat) {
				continue
			}
			if cidrMatched {
				modelCIDR = append(modelCIDR, c)
			} else {
				modelOnly = append(modelOnly, c)
			}
			continue
		}
		if cidrMatched {
			brandCIDR = append(brandCIDR, c)
		} else if cb == brand && brand != "" {
			brandOnly = append(brandOnly, c)
		} else {
			wildcard = append(wildcard, c)
		}
	}

	out := make([]Credential, 0, len(modelCIDR)+len(modelOnly)+len(brandCIDR)+len(brandOnly)+len(wildcard)+4)
	seen := make(map[string]bool)
	appendUnique := func(list []Credential) {
		for _, c := range list {
			key := c.Username + "\x00" + c.Password
			if !seen[key] {
				seen[key] = true
				out = append(out, c)
			}
		}
	}
	appendUnique(modelCIDR)
	appendUnique(modelOnly)
	appendUnique(brandCIDR)
	appendUnique(brandOnly)
	appendUnique(wildcard)
	for _, d := range DefaultCredentials() {
		if d.Brand == brand || brand == "" {
			appendUnique([]Credential{d})
		}
	}
	return out
}

// ExpandScanRanges parses CIDR, start-end IP ranges, shorthand ranges (a.b.c.1-254), and single IPs.
func ExpandScanRanges(inputs []string, maxIPs int) ([]string, error) {
	if maxIPs <= 0 {
		maxIPs = MaxExpandIPs
	}
	seen := make(map[uint32]struct{})
	var nums []uint32

	addRange := func(start, end uint32) error {
		if end < start {
			return fmt.Errorf("无效 IP 范围: 起始地址大于结束地址")
		}
		if uint64(len(nums))+uint64(end-start+1) > uint64(maxIPs) {
			return fmt.Errorf("扫描 IP 总数超过上限 (%d)，请缩小网段范围", maxIPs)
		}
		for cur := start; ; cur++ {
			if _, ok := seen[cur]; !ok {
				seen[cur] = struct{}{}
				nums = append(nums, cur)
			}
			if cur == end {
				break
			}
		}
		return nil
	}

	for _, raw := range inputs {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
			return r == ',' || r == ';' || r == '\n' || r == '\r'
		}) {
			s := strings.TrimSpace(part)
			if s == "" {
				continue
			}
			if strings.Contains(s, "/") {
				ip, ipNet, err := net.ParseCIDR(s)
				if err != nil {
					return nil, fmt.Errorf("无效 CIDR %q: %w", s, err)
				}
				ip4 := ip.To4()
				if ip4 == nil {
					return nil, fmt.Errorf("仅支持 IPv4 网段: %q", s)
				}
				ones, bits := ipNet.Mask.Size()
				if bits != 32 || ones < 16 {
					return nil, fmt.Errorf("网段 %q 过大（最小支持 /16）", s)
				}
				base := ipv4ToUint32(ipNet.IP.To4())
				hostMask := ^binary.BigEndian.Uint32(ipNet.Mask)
				start := base
				end := base | hostMask
				if ones <= 30 {
					start++
					end--
				}
				if err := addRange(start, end); err != nil {
					return nil, err
				}
				continue
			}
			if strings.Contains(s, "-") {
				lr := strings.SplitN(s, "-", 2)
				leftStr := strings.TrimSpace(lr[0])
				rightStr := strings.TrimSpace(lr[1])
				leftIP := net.ParseIP(leftStr).To4()
				if leftIP == nil {
					return nil, fmt.Errorf("无效起始 IP %q", s)
				}
				var rightIP net.IP
				if strings.Contains(rightStr, ".") {
					rightIP = net.ParseIP(rightStr).To4()
				} else {
					var lastOctet int
					if _, err := fmt.Sscanf(rightStr, "%d", &lastOctet); err == nil && lastOctet >= 0 && lastOctet <= 255 {
						rightIP = net.IPv4(leftIP[0], leftIP[1], leftIP[2], byte(lastOctet)).To4()
					}
				}
				if rightIP == nil {
					return nil, fmt.Errorf("无效结束 IP %q", s)
				}
				if err := addRange(ipv4ToUint32(leftIP), ipv4ToUint32(rightIP)); err != nil {
					return nil, err
				}
				continue
			}
			ip4 := net.ParseIP(s).To4()
			if ip4 == nil {
				return nil, fmt.Errorf("无效 IP 地址 %q", s)
			}
			v := ipv4ToUint32(ip4)
			if err := addRange(v, v); err != nil {
				return nil, err
			}
		}
	}

	sort.Slice(nums, func(i, j int) bool { return nums[i] < nums[j] })
	out := make([]string, len(nums))
	for i, n := range nums {
		out[i] = uint32ToIPv4(n)
	}
	return out, nil
}

func ipv4ToUint32(ip net.IP) uint32 {
	ip4 := ip.To4()
	if ip4 == nil {
		return 0
	}
	return binary.BigEndian.Uint32(ip4)
}

func uint32ToIPv4(v uint32) string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return net.IPv4(b[0], b[1], b[2], b[3]).String()
}

// DetectLocalSubnets inspects active non-loopback IPv4 interfaces and suggests /24 LAN ranges.
func DetectLocalSubnets() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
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
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if !ip4.IsPrivate() {
				continue
			}
			subnet := fmt.Sprintf("%d.%d.%d.0/24", ip4[0], ip4[1], ip4[2])
			if !seen[subnet] {
				seen[subnet] = true
				out = append(out, subnet)
			}
		}
	}
	sort.Strings(out)
	return out
}

// isVirtualAdapterName identifies Hyper-V / WSL / Docker / VMware / VPN virtual NIC names
// so physical LAN interfaces are preferred when pre-filling local listening IPs.
func isVirtualAdapterName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range []string{"vethernet", "wsl", "docker", "vmware", "virtualbox", "vbox", "loopback", "tailscale", "zerotier", "wireguard", "tun", "tap"} {
		if strings.Contains(n, kw) {
			return true
		}
	}
	return false
}

// DetectLocalLANIPs returns all active non-loopback private IPv4 addresses on this host,
// ordered with the kernel's primary outbound LAN interface first and virtual adapters last.
func DetectLocalLANIPs() []string {
	primaryOutbound := ""
	if conn, err := net.Dial("udp4", "223.5.5.5:53"); err == nil {
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok && ua.IP != nil {
			if ip4 := ua.IP.To4(); ip4 != nil && ip4.IsPrivate() && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() {
				primaryOutbound = ip4.String()
			}
		}
		_ = conn.Close()
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		if primaryOutbound != "" {
			return []string{primaryOutbound}
		}
		return nil
	}

	seen := make(map[string]bool)
	var physical, virtual []string
	if primaryOutbound != "" {
		seen[primaryOutbound] = true
		physical = append(physical, primaryOutbound)
	}

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		isVirt := isVirtualAdapterName(iface.Name)
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || !ip4.IsPrivate() || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			s := ip4.String()
			if seen[s] {
				continue
			}
			seen[s] = true
			if isVirt {
				virtual = append(virtual, s)
			} else {
				physical = append(physical, s)
			}
		}
	}
	return append(physical, virtual...)
}

// DetectLocalLANIP returns the preferred non-loopback private IPv4 of this client host.
func DetectLocalLANIP() string {
	ips := DetectLocalLANIPs()
	if len(ips) > 0 {
		return ips[0]
	}
	return ""
}

// ExtractWorkerSuffix returns the worker suffix after the first '.' (or whole user if no dot).
func ExtractWorkerSuffix(user string) string {
	u := strings.TrimSpace(user)
	if u == "" {
		return ""
	}
	if idx := strings.IndexByte(u, '.'); idx >= 0 && idx+1 < len(u) {
		return u[idx+1:]
	}
	return u
}

// WorkerIPMismatch extracts the primary pool worker suffix and reports whether
// it disagrees with the miner's IPv4 address. The canonical values produced by
// RenderWorkerName are accepted: {ip4}, {ip3}x{ip4}, {ip_x} and {ip}. Numeric
// segments tolerate leading zeroes and either x/X. Empty users or invalid IPs
// are unknown rather than a mismatch.
func WorkerIPMismatch(user, ipStr string) (suffix string, mismatch bool) {
	suffix = ExtractWorkerSuffix(user)
	ip := net.ParseIP(strings.TrimSpace(ipStr)).To4()
	if suffix == "" || ip == nil {
		return suffix, false
	}
	return suffix, !workerSuffixMatchesIP(suffix, ip)
}

func workerSuffixMatchesIP(suffix string, ip net.IP) bool {
	s := strings.ToLower(strings.TrimSpace(suffix))
	if s == "" {
		return false
	}
	if candidate := net.ParseIP(s).To4(); candidate != nil {
		return candidate.Equal(ip)
	}
	parts := strings.Split(s, "x")
	if len(parts) != 1 && len(parts) != 2 && len(parts) != 4 {
		return false
	}
	nums := make([]int, len(parts))
	for i, part := range parts {
		v, ok := parseNumericSegment(part)
		if !ok {
			return false
		}
		nums[i] = v
	}
	switch len(nums) {
	case 1:
		return nums[0] == int(ip[3])
	case 2:
		return nums[0] == int(ip[2]) && nums[1] == int(ip[3])
	case 4:
		return nums[0] == int(ip[0]) && nums[1] == int(ip[1]) && nums[2] == int(ip[2]) && nums[3] == int(ip[3])
	}
	return false
}

// RenderWorkerName expands miner-specific placeholders in a pool worker template.
// Supported placeholders:
//
//	{ip}, {ip_x}, {ip1}, {ip2}, {ip3}, {ip4}, {mac}, {mac4}, {orig_user}, {orig_suffix}, {tag}
func RenderWorkerName(tpl string, m MinerSnapshot, poolIdx int) string {
	s := strings.TrimSpace(tpl)
	if s == "" {
		return ""
	}
	ip1, ip2, ip3, ip4 := "0", "0", "0", "0"
	if parsed := net.ParseIP(strings.TrimSpace(m.IP)).To4(); parsed != nil {
		ip1 = fmt.Sprintf("%d", parsed[0])
		ip2 = fmt.Sprintf("%d", parsed[1])
		ip3 = fmt.Sprintf("%d", parsed[2])
		ip4 = fmt.Sprintf("%d", parsed[3])
	}
	macClean := strings.ToUpper(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(m.MAC)))
	mac4 := macClean
	if len(mac4) > 4 {
		mac4 = mac4[len(mac4)-4:]
	}
	origUser := ""
	if poolIdx >= 0 && poolIdx < len(m.Pools) {
		origUser = strings.TrimSpace(m.Pools[poolIdx].User)
	}
	if origUser == "" && len(m.Pools) > 0 {
		origUser = strings.TrimSpace(m.Pools[0].User)
	}
	origSuffix := ExtractWorkerSuffix(origUser)
	if origSuffix == "" {
		origSuffix = ip3 + "x" + ip4
	}
	tagSafe := strings.NewReplacer(" ", "_", "/", "_", "\\", "_").Replace(strings.TrimSpace(m.Tag))

	replacer := strings.NewReplacer(
		"{ip}", strings.TrimSpace(m.IP),
		"{ip_x}", ip1+"x"+ip2+"x"+ip3+"x"+ip4,
		"{ip1}", ip1,
		"{ip2}", ip2,
		"{ip3}", ip3,
		"{ip4}", ip4,
		"{mac}", macClean,
		"{mac4}", mac4,
		"{orig_user}", origUser,
		"{orig_suffix}", origSuffix,
		"{tag}", tagSafe,
	)
	return replacer.Replace(s)
}

// InferCoolingType deduces "hydro" vs "air" from model name and fan telemetry.
func InferCoolingType(model string, fanRPMs []int) string {
	if len(fanRPMs) > 0 {
		for _, rpm := range fanRPMs {
			if rpm > 0 {
				return "air"
			}
		}
	}
	u := strings.ToUpper(strings.TrimSpace(model))
	if strings.Contains(u, "HYD") || strings.Contains(u, "15XHY") || strings.Contains(u, "HY") ||
		strings.Contains(u, "HA-") || strings.HasSuffix(u, "HA") ||
		strings.Contains(u, "M33") || strings.Contains(u, "M53") ||
		strings.Contains(u, "M63") || strings.Contains(u, "M66") {
		return "hydro"
	}
	return "air"
}

// EvaluateHealth recomputes Status and Alerts on a MinerSnapshot using configured thresholds.
func EvaluateHealth(m *MinerSnapshot, maxTempC float64) {
	if maxTempC <= 0 {
		maxTempC = 85
	}
	if m.CoolingType == "" {
		m.CoolingType = InferCoolingType(m.Model, m.FanRPMs)
	}
	if m.PowerRateJT <= 0 && m.PowerWatts > 0 && m.HashrateGHS > 100 {
		m.PowerRateJT = float64(m.PowerWatts) / (m.HashrateGHS / 1000.0)
	}
	m.Alerts = nil
	if m.Status == StatusOffline {
		m.Alerts = []string{AlertOffline}
		return
	}
	if m.PowerMode == PowerSleep {
		m.Status = StatusOnline
		return
	}

	severity := 0 // 0=online, 1=warn, 2=error
	if m.HashrateGHS <= 0.001 && m.HashrateRT <= 0.001 {
		m.Alerts = append(m.Alerts, AlertZeroHash)
		severity = 2
	}

	// Hydro-cooled high-density ASICs naturally have higher single-chip hot-spot TMax
	// while keeping healthy average chip temperature (~65-72C). Apply a +10C (min 95C)
	// single-spot ceiling for hydro miners unless average chip temperature is also high.
	peakThreshold := maxTempC
	if m.CoolingType == "hydro" {
		peakThreshold = maxTempC + 10
		if peakThreshold < 95 {
			peakThreshold = 95
		}
	}
	peakTemp := m.TempChipMax
	if m.TempBoardMax > peakTemp {
		peakTemp = m.TempBoardMax
	}
	if peakTemp >= peakThreshold || (m.TempChipAvg > 0 && m.TempChipAvg >= maxTempC) {
		m.Alerts = append(m.Alerts, AlertHighTemp)
		if m.CoolingType == "hydro" && m.TempChipAvg > 0 && m.TempChipAvg < maxTempC-5 && peakTemp < peakThreshold+5 {
			if severity < 1 {
				severity = 1
			}
		} else if severity < 2 {
			severity = 2
		}
	}
	if m.ChainsTotal > 0 && m.ChainsAlive > 0 && m.ChainsAlive < m.ChainsTotal {
		m.Alerts = append(m.Alerts, AlertChainFault)
		if severity < 1 {
			severity = 1
		}
	}
	if len(m.FanRPMs) > 0 && m.CoolingType != "hydro" {
		zeroFans := 0
		for _, rpm := range m.FanRPMs {
			if rpm <= 0 {
				zeroFans++
			}
		}
		if zeroFans > 0 && zeroFans < len(m.FanRPMs) {
			m.Alerts = append(m.Alerts, AlertFanFault)
			if severity < 1 {
				severity = 1
			}
		}
	}

	switch severity {
	case 2:
		m.Status = StatusError
	case 1:
		m.Status = StatusWarn
	default:
		m.Status = StatusOnline
	}
}

// FormatHashrateFromGHS converts GH/s into human-friendly unit (TH/s, GH/s, MH/s).
func FormatHashrateFromGHS(ghs float64) (val float64, unit string) {
	if ghs >= 1000 {
		return ghs / 1000.0, "TH/s"
	}
	if ghs >= 1 || ghs == 0 {
		return ghs, "GH/s"
	}
	return ghs * 1000.0, "MH/s"
}
