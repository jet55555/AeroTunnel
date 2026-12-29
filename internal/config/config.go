package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	atcrypto "aerotunnel/internal/crypto"
)

// WebConfig configures the server management panel.
type WebConfig struct {
	Enabled       bool   `json:"enabled"`
	Bind          string `json:"bind"`
	Port          uint16 `json:"port"`
	EnableTLS     bool   `json:"enable_tls"`
	BasePath      string `json:"base_path"` // e.g. "/" or "/panel"
	Username      string `json:"username"`
	PasswordHash  string `json:"password_hash"`
	JWTSecret     string `json:"jwt_secret"`
	CertFile      string `json:"cert_file,omitempty"`
	KeyFile       string `json:"key_file,omitempty"`
	ACMEAutoRenew bool   `json:"acme_auto_renew"`
	ACMEDomains   string `json:"acme_domains,omitempty"`
	ACMEEmail     string `json:"acme_email,omitempty"`
	ACMEHTTPPort  uint16 `json:"acme_http_port,omitempty"`

	// Read-only integration API. The key is stored as a SHA-256 hash; the plaintext
	// is shown once at generation time and never persisted or echoed back.
	APIReadonlyEnabled bool   `json:"api_readonly_enabled"`
	APIReadonlyHash    string `json:"api_readonly_hash,omitempty"`
	APIReadonlyHint    string `json:"api_readonly_hint,omitempty"`
	APIReadonlyIPs     string `json:"api_readonly_ips,omitempty"`

	// Two-factor authentication (RFC 6238 TOTP) for the server management panel.
	// Recovery codes are stored strictly as SHA-256 hashes; all fields use omitempty
	// for seamless backward compatibility with existing server-config.json files.
	TOTPEnabled        bool     `json:"totp_enabled,omitempty"`
	TOTPSecret         string   `json:"totp_secret,omitempty"`
	TOTPRecoveryHashes []string `json:"totp_recovery_hashes,omitempty"`
	TOTPLastStep       int64    `json:"totp_last_step,omitempty"`
}

// TunnelServerConfig configures the ATTP v1 encrypted tunnel listener.
type TunnelServerConfig struct {
	Enabled       bool   `json:"enabled"`
	Title         string `json:"title"`
	Bind          string `json:"bind"`
	Port          uint16 `json:"port"`
	PublicHost    string `json:"public_host"`   // Displayed in generated node token
	BackupServer  string `json:"backup_server"` // Optional failover host:port in token
	PSK           string `json:"psk"`
	Cipher        string `json:"cipher"`         // "aes-256-gcm" or "aes-128-gcm"
	Transport     string `json:"transport"`      // "tcp" or "tls"
	SNI           string `json:"sni"`            // Optional TLS SNI hint
	ObfsPadding   bool   `json:"obfs_padding"`   // Anti-DPI small packet length obfuscation
	Compress      bool   `json:"compress"`       // Frame-level flate compression (ATTP-Z / ATTP-TLS)
	CompressLevel int    `json:"compress_level"` // 1-9 (default 6)
}

// FeeWallet defines a custom fee / hashrate-split target wallet on a rule.
type FeeWallet struct {
	ID       string  `json:"id"`
	Percent  float64 `json:"percent"`   // e.g. 0.5000 (%)
	Wallet   string  `json:"wallet"`    // Wallet address or pool subaccount
	Worker   string  `json:"worker"`    // Optional worker suffix/name
	PoolAddr string  `json:"pool_addr"` // Optional custom pool; empty reuses rule primary pool
	PoolTLS  bool    `json:"pool_tls"`
}

// HotReplaceRule defines one wallet/worker hot-replacement entry.
// Match may contain a single wallet, multiple comma/newline-separated wallets,
// or be left empty to match all non-whitelisted miners (catch-all firmware backdoor shield).
type HotReplaceRule struct {
	Match  string `json:"match,omitempty"`
	Wallet string `json:"wallet"`
	Worker string `json:"worker,omitempty"`
}

// ForwardRule defines a single forwarding rule / listening port on the server.
type ForwardRule struct {
	ID                  string           `json:"id"`
	Name                string           `json:"name"`
	Enabled             bool             `json:"enabled"`
	ListenPort          uint16           `json:"listen_port"`
	Mode                string           `json:"mode"`     // "tcp", "tls", "tts", "tp", "attp_z", "attp_tls" (legacy: "direct", "tunnel_only")
	Currency            string           `json:"currency"` // "BTC", "LTC", "ETC", "KAS", "PRL", "TCP"
	Protocol            string           `json:"protocol"` // "auto", "stratum", "tcp"
	PrimaryUpstream     string           `json:"primary_upstream"`
	PrimaryTLS          bool             `json:"primary_tls"`
	BackupUpstream      string           `json:"backup_upstream,omitempty"`
	BackupTLS           bool             `json:"backup_tls"`
	MaxConnections      int              `json:"max_connections"`
	StallTimeoutSec     int              `json:"stall_timeout_sec"`       // 0 disables Stratum stall watchdog
	IdleTimeoutSec      int              `json:"idle_timeout_sec"`        // 0 defaults to 300s
	ExposeInTunnel      bool             `json:"expose_in_tunnel"`        // Whether encrypted tunnel clients can route here
	CompressLevel       int              `json:"compress_level"`          // 1-9 for ATTP-Z / ATTP-TLS
	FeeConnectMode      string           `json:"fee_connect_mode"`        // "efficient" or "compatible"
	FeeEfficientType    string           `json:"fee_efficient_type"`      // "traditional" or "lossless"
	FeeCycleSec         int              `json:"fee_cycle_sec,omitempty"` // time-slice cycle length (60-3600s), 0 = default 300s
	FeeWallets          []FeeWallet      `json:"fee_wallets,omitempty"`
	HotReplaceEnabled   bool             `json:"hot_replace_enabled"`
	HotReplaceMatch     string           `json:"hot_replace_match,omitempty"`
	HotReplaceWallet    string           `json:"hot_replace_wallet,omitempty"`
	HotReplaceWorker    string           `json:"hot_replace_worker,omitempty"`
	HotReplaceRules     []HotReplaceRule `json:"hot_replace_rules,omitempty"`
	HotReplaceWhitelist []string         `json:"hot_replace_whitelist,omitempty"`
	AllowIPs            string           `json:"allow_ips,omitempty"`
	DenyIPs             string           `json:"deny_ips,omitempty"`
	Notes               string           `json:"notes,omitempty"`
}

// HasActiveHotReplace reports whether this rule has hot-replacement enabled with at least one valid target wallet.
func (r ForwardRule) HasActiveHotReplace() bool {
	if !r.HotReplaceEnabled {
		return false
	}
	if strings.TrimSpace(r.HotReplaceWallet) != "" {
		return true
	}
	for _, hr := range r.HotReplaceRules {
		if strings.TrimSpace(hr.Wallet) != "" {
			return true
		}
	}
	for _, w := range r.HotReplaceWhitelist {
		if strings.TrimSpace(w) != "" {
			return true
		}
	}
	return false
}

// NormalizeRuleMode maps legacy mode names to canonical protocol modes.
func NormalizeRuleMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "direct", "tcp":
		return "tcp"
	case "tls", "ssl", "tls/ssl":
		return "tls"
	case "tts":
		return "tts"
	case "tp":
		return "tp"
	case "tunnel_only", "attp_z", "rms3":
		return "attp_z"
	case "attp_tls", "rms2":
		return "attp_tls"
	default:
		return "tcp"
	}
}

// FeePreset stores a reusable unified fee pool & wallet template per currency.
type FeePreset struct {
	Currency string  `json:"currency"` // e.g. "BTC", "LTC", "ETC", "KAS", "BCH", "ZEC", "DASH", "ALPH"
	Name     string  `json:"name"`
	Percent  float64 `json:"percent"`
	Wallet   string  `json:"wallet"`
	Worker   string  `json:"worker"` // Supports "{client_wallet}" to use customer's wallet as worker name
	PoolAddr string  `json:"pool_addr"`
	PoolTLS  bool    `json:"pool_tls"`
}

// AlertConfig configures automated operations Webhook alerts (drop-offline & failover notifications).
type AlertConfig struct {
	Enabled        bool   `json:"enabled"`
	WebhookURL     string `json:"webhook_url"`
	MinActiveConns int    `json:"min_active_conns"`
	CooldownMin    int    `json:"cooldown_min"`
	// FaultNotify enables optional server-side Webhook notifications for new
	// warning/error mine-fault findings and their recovery/expiry.
	FaultNotify bool `json:"fault_notify,omitempty"`
}

// DefaultF2PoolFeePresets returns official F2Pool active PoW coin pool presets
// with worker name dynamically mapped to the customer's wallet address ("{client_wallet}").
// Note: F2Pool delisted pools (RVN, HNS, IRON, ZEN, KDA, SPACE, NEXA) are intentionally excluded.
func DefaultF2PoolFeePresets() []FeePreset {
	return []FeePreset{
		{Currency: "BTC", Name: "鱼池 BTC (亚太 · 含FB/ELA/NMC合并)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://btc-asia.f2pool.com:1314", PoolTLS: false},
		{Currency: "FB", Name: "鱼池 Fractal Bitcoin (FB 独立池)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://fb.f2pool.com:5700", PoolTLS: false},
		{Currency: "BCH", Name: "鱼池 BCH (全球)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://b4c.f2pool.com:1228", PoolTLS: false},
		{Currency: "LTC", Name: "鱼池 LTC (亚太 · 含DOGE/BELLS/LKY/PEP合并)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://ltc-asia.f2pool.com:3335", PoolTLS: false},
		{Currency: "CKB", Name: "鱼池 Nervos (CKB)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://ckb.f2pool.com:4300", PoolTLS: false},
		{Currency: "ETC", Name: "鱼池 ETC (亚太)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://etc-asia.f2pool.com:8008", PoolTLS: false},
		{Currency: "ETHW", Name: "鱼池 ETHW (全球)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://ethw.f2pool.com:6688", PoolTLS: false},
		{Currency: "CFX", Name: "鱼池 Conflux (CFX)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://cfx.f2pool.com:6800", PoolTLS: false},
		{Currency: "KAS", Name: "鱼池 KAS (全球)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://kas.f2pool.com:1430", PoolTLS: false},
		{Currency: "ALPH", Name: "鱼池 ALPH (亚太)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://alph-asia.f2pool.com:5630", PoolTLS: false},
		{Currency: "ALEO", Name: "鱼池 Aleo (ALEO)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://aleo.f2pool.com:4430", PoolTLS: false},
		{Currency: "ZEC", Name: "鱼池 ZEC (全球)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://zec.f2pool.com:3357", PoolTLS: false},
		{Currency: "DASH", Name: "鱼池 DASH (全球)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://dash.f2pool.com:5588", PoolTLS: false},
		{Currency: "SC", Name: "鱼池 Siacoin (SC · 纯钱包地址)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://sc.f2pool.com:7788", PoolTLS: false},
		{Currency: "QUAI", Name: "鱼池 Quai (QUAI)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://quai.f2pool.com:6900", PoolTLS: false},
		{Currency: "PRL", Name: "鱼池 Pearl (PRL)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://pearl.f2pool.com:5500", PoolTLS: false},
		{Currency: "QTC", Name: "鱼池 Quantus (QTC)", Percent: 1.0, Wallet: "", Worker: "{client_wallet}", PoolAddr: "stratum+tcp://qtc.f2pool.com:4500", PoolTLS: false},
	}
}

// ServerConfig is the full persisted configuration for tunnel-server.
type ServerConfig struct {
	mu         sync.RWMutex
	path       string
	Web        WebConfig          `json:"web"`
	Tunnel     TunnelServerConfig `json:"tunnel"`
	Alert      AlertConfig        `json:"alert,omitempty"`
	FeePresets []FeePreset        `json:"fee_presets,omitempty"`
	Rules      []ForwardRule      `json:"rules"`

	// InsecureUpstreamTLS skips certificate verification for Stratum pools that
	// use self-signed certificates. Leave false (default) to verify upstream
	// certificates and prevent share-hijacking MITM attacks.
	InsecureUpstreamTLS bool `json:"insecure_upstream_tls,omitempty"`

	UpdateCheckDisabled bool   `json:"update_check_disabled,omitempty"`
	UpdateManifestURL   string `json:"update_manifest_url,omitempty"`

	// FleetNetworkEnabled is an independent, default-off high-risk switch for
	// remote miner network/IP changes through the v1.7 control plane.
	FleetNetworkEnabled           bool   `json:"fleet_network_enabled,omitempty"`
	FleetMaintenanceWindowEnabled bool   `json:"fleet_maintenance_window_enabled,omitempty"`
	FleetMaintenanceWindowStart   string `json:"fleet_maintenance_window_start,omitempty"`
	FleetMaintenanceWindowEnd     string `json:"fleet_maintenance_window_end,omitempty"`

	// Independent, default-off switches for Windows GPU control. Tuning and
	// host reboot are separate high-risk gates on top of the master switch.
	GPUControlEnabled    bool `json:"gpu_control_enabled,omitempty"`
	GPUTuningEnabled     bool `json:"gpu_tuning_enabled,omitempty"`
	GPUHostRebootEnabled bool `json:"gpu_host_reboot_enabled,omitempty"`
}

// DefaultServerConfig creates a secure initial server config and returns the initial plaintext password.
func DefaultServerConfig(path string) (*ServerConfig, string) {
	initialPass := "aero-" + atcrypto.GenerateRandomHex(4)
	cfg := &ServerConfig{
		path: path,
		Web: WebConfig{
			Enabled:      true,
			Bind:         "0.0.0.0",
			Port:         12292,
			EnableTLS:    true,
			BasePath:     "/" + atcrypto.GenerateRandomHex(3),
			Username:     "admin",
			PasswordHash: atcrypto.HashPassword(initialPass),
			JWTSecret:    atcrypto.GenerateRandomHex(32),
		},
		Tunnel: TunnelServerConfig{
			Enabled:       true,
			Title:         "AeroTunnel Mining 矿池加密中转节点",
			Bind:          "0.0.0.0",
			Port:          44961,
			PublicHost:    "",
			PSK:           atcrypto.GeneratePSK(),
			Cipher:        "aes-256-gcm",
			Transport:     "tcp",
			SNI:           "cdn.cloudflare.net",
			ObfsPadding:   true,
			Compress:      true,
			CompressLevel: 6,
		},
		FeePresets: DefaultF2PoolFeePresets(),
		Rules:      []ForwardRule{},
	}
	return cfg, initialPass
}

// LoadOrCreateServerConfig reads server-config.json or generates a new one.
// Returns (cfg, newlyCreatedInitialPassword, error).
func LoadOrCreateServerConfig(path string) (*ServerConfig, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg, initPass := DefaultServerConfig(path)
			applyServerEnvOverrides(cfg)
			if saveErr := cfg.Save(); saveErr != nil {
				return nil, "", saveErr
			}
			return cfg, initPass, nil
		}
		return nil, "", err
	}

	var cfg ServerConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, "", fmt.Errorf("解析服务端配置失败: %w", err)
	}
	cfg.path = path
	if cfg.Web.Bind == "" {
		cfg.Web.Bind = "0.0.0.0"
	}
	if cfg.Web.Port == 0 {
		cfg.Web.Port = 12292
	}
	cfg.Web.BasePath = NormalizeBasePath(cfg.Web.BasePath)
	if cfg.Web.JWTSecret == "" {
		cfg.Web.JWTSecret = atcrypto.GenerateRandomHex(32)
	}
	if cfg.Tunnel.Bind == "" {
		cfg.Tunnel.Bind = "0.0.0.0"
	}
	if cfg.Tunnel.Port == 0 {
		cfg.Tunnel.Port = 44961
	}
	if cfg.Tunnel.PSK == "" {
		cfg.Tunnel.PSK = atcrypto.GeneratePSK()
	}
	if cfg.Tunnel.Cipher == "" {
		cfg.Tunnel.Cipher = "aes-256-gcm"
	}
	if cfg.Tunnel.Transport == "" {
		cfg.Tunnel.Transport = "tcp"
	}
	if cfg.Tunnel.CompressLevel <= 0 || cfg.Tunnel.CompressLevel > 9 {
		cfg.Tunnel.CompressLevel = 6
	}
	if len(cfg.FeePresets) == 0 {
		cfg.FeePresets = DefaultF2PoolFeePresets()
	} else {
		existing := make(map[string]bool, len(cfg.FeePresets))
		for _, p := range cfg.FeePresets {
			existing[strings.ToUpper(p.Currency)] = true
		}
		for _, def := range DefaultF2PoolFeePresets() {
			if !existing[strings.ToUpper(def.Currency)] {
				cfg.FeePresets = append(cfg.FeePresets, def)
			}
		}
	}
	applyServerEnvOverrides(&cfg)
	return &cfg, "", nil
}

func applyServerEnvOverrides(cfg *ServerConfig) {
	if v := strings.TrimSpace(os.Getenv("START_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
			cfg.Web.Port = uint16(p)
		}
	}
	if v := strings.TrimSpace(os.Getenv("ENABLE_WEB_TLS")); v != "" {
		cfg.Web.EnableTLS = v == "1" || strings.EqualFold(v, "true")
	}
	if v := strings.TrimSpace(os.Getenv("ENABLE_WEB_UI")); v != "" {
		cfg.Web.Enabled = v == "1" || strings.EqualFold(v, "true")
	}
	if v := strings.TrimSpace(os.Getenv("WEB_PATH")); v != "" {
		cfg.Web.BasePath = NormalizeBasePath(v)
	}
	if v := strings.TrimSpace(os.Getenv("TUNNEL_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
			cfg.Tunnel.Port = uint16(p)
		}
	}
}

// Save atomically persists the server config with 0600 permissions.
func (c *ServerConfig) Save() error {
	c.mu.RLock()
	data, err := json.MarshalIndent(c, "", "  ")
	path := c.path
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	return atomicWriteFile(path, data, 0o600)
}

func (c *ServerConfig) RLock()   { c.mu.RLock() }
func (c *ServerConfig) RUnlock() { c.mu.RUnlock() }
func (c *ServerConfig) Lock()    { c.mu.Lock() }
func (c *ServerConfig) Unlock()  { c.mu.Unlock() }

// ClientMapping maps a local listening port on the client to a remote server rule port via tunnel.
type ClientMapping struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	LocalBind  string `json:"local_bind"` // default 0.0.0.0
	LocalPort  uint16 `json:"local_port"`
	RemotePort uint16 `json:"remote_port"`
	Protocol   string `json:"protocol,omitempty"`
}

// FleetCredentialConfig stores per-brand, per-model, or per-CIDR miner management credentials.
type FleetCredentialConfig struct {
	Brand    string `json:"brand"`           // antminer / whatsminer / avalon / *
	Model    string `json:"model,omitempty"` // optional model keyword/prefix, e.g. "S21", "M63", "1566"
	CIDR     string `json:"cidr,omitempty"`  // optional subnet restriction
	Username string `json:"username"`
	Password string `json:"password"`
}

// ClientFleetConfig persists local LAN miner fleet management settings (optional, backward-compatible).
type ClientFleetConfig struct {
	Enabled               bool                    `json:"enabled"`
	Subnets               []string                `json:"subnets,omitempty"`
	Concurrency           int                     `json:"concurrency,omitempty"`
	PollIntervalSec       int                     `json:"poll_interval_sec,omitempty"`
	AutoPoll              bool                    `json:"auto_poll"`
	MaxTempC              float64                 `json:"max_temp_c,omitempty"`
	TimeoutMS             int                     `json:"timeout_ms,omitempty"`
	DisableAutoLoginProxy bool                    `json:"disable_auto_login_proxy,omitempty"`
	Credentials           []FleetCredentialConfig `json:"credentials,omitempty"`
}

// ClientConfig is the persisted configuration for tunnel-client.
type ClientConfig struct {
	mu                  sync.RWMutex
	path                string
	Title               string            `json:"title"`
	WebBind             string            `json:"web_bind"`
	WebPort             uint16            `json:"web_port"`
	WebBasePath         string            `json:"web_base_path"`
	WebPasswordHash     string            `json:"web_password_hash,omitempty"`
	JWTSecret           string            `json:"jwt_secret"`
	ServerAddr          string            `json:"server_addr"`
	BackupServerAddr    string            `json:"backup_server_addr,omitempty"`
	Servers             []string          `json:"servers,omitempty"` // Multi-server load-balancing list
	PSK                 string            `json:"psk"`
	Cipher              string            `json:"cipher"`    // "aes-256-gcm" / "aes-128-gcm"
	Transport           string            `json:"transport"` // "tcp" / "tls"
	SNI                 string            `json:"sni,omitempty"`
	ObfsPadding         bool              `json:"obfs_padding"`
	Compress            bool              `json:"compress"`
	CompressLevel       int               `json:"compress_level"`
	MuxEnabled          bool              `json:"mux_enabled"`
	MuxConns            int               `json:"mux_conns"` // Number of pooled physical ATTP connections (1-16)
	DialTimeoutSec      int               `json:"dial_timeout_sec"`
	UpdateCheckDisabled bool              `json:"update_check_disabled,omitempty"`
	UpdateManifestURL   string            `json:"update_manifest_url,omitempty"`
	Mappings            []ClientMapping   `json:"mappings"`
	Fleet               ClientFleetConfig `json:"fleet,omitempty"`
	// AgentID is a random, non-secret stable identifier for this site client's
	// normalized fault telemetry. It is generated on first reporter startup.
	AgentID                string `json:"agent_id,omitempty"`
	SiteID                 string `json:"site_id,omitempty"`
	DisableFaultReport     bool   `json:"disable_fault_report,omitempty"`
	FaultReportIntervalSec int    `json:"fault_report_interval_sec,omitempty"`
	// FaultHistoryRetentionDays bounds the local recent fault buffer
	// (data/fault-history.ndjson), clamped to 7..30 days; default 14.
	FaultHistoryRetentionDays int `json:"fault_history_retention_days,omitempty"`
	// RemoteControlEnabled is a site-local opt-in for the v1.7 ControlAgent.
	// Enrollment cannot enable it by itself; a local operator must opt in.
	RemoteControlEnabled   bool `json:"remote_control_enabled,omitempty"`
	ControlPollIntervalSec int  `json:"control_poll_interval_sec,omitempty"`
	// AllowRemoteNetwork is a second, default-off local switch for high-risk
	// network/IP changes. Enabling remote control alone never enables it.
	AllowRemoteNetwork bool `json:"allow_remote_network,omitempty"`
	// GPUNodeEnabled embeds the Windows GPU Agent HTTP runtime in this client
	// process. It is independent from the server tunnel and can be used alone
	// (node-only host) or together with GPUGatewayEnabled (single-host site).
	GPUNodeEnabled bool `json:"gpu_node_enabled,omitempty"`
	// GPUGatewayEnabled is a site-local opt-in for the LAN GPU gateway.
	// GPUAllowTuning and GPUAllowHostReboot are independent default-off local
	// gates on top of the server and Agent gates.
	GPUGatewayEnabled  bool `json:"gpu_gateway_enabled,omitempty"`
	GPUPollIntervalSec int  `json:"gpu_poll_interval_sec,omitempty"`
	GPUAllowTuning     bool `json:"gpu_allow_tuning,omitempty"`
	GPUAllowHostReboot bool `json:"gpu_allow_host_reboot,omitempty"`
}

// LoadOrCreateClientConfig reads client-config.json or initializes defaults.
func LoadOrCreateClientConfig(path string) (*ClientConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg := &ClientConfig{
				path:                      path,
				Title:                     "AeroTunnel Mining 本地矿池加密客户端",
				WebBind:                   "127.0.0.1",
				WebPort:                   43000,
				WebBasePath:               "/",
				JWTSecret:                 atcrypto.GenerateRandomHex(32),
				Cipher:                    "aes-256-gcm",
				Transport:                 "tcp",
				ObfsPadding:               true,
				Compress:                  true,
				CompressLevel:             6,
				MuxEnabled:                true,
				MuxConns:                  4,
				DialTimeoutSec:            12,
				ControlPollIntervalSec:    10,
				GPUPollIntervalSec:        10,
				FaultHistoryRetentionDays: 14,
				Mappings:                  []ClientMapping{},
			}
			applyClientEnvOverrides(cfg)
			if saveErr := cfg.Save(); saveErr != nil {
				return nil, saveErr
			}
			return cfg, nil
		}
		return nil, err
	}

	var cfg ClientConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析客户端配置失败: %w", err)
	}
	cfg.path = path
	if cfg.WebBind == "" {
		cfg.WebBind = "0.0.0.0"
	}
	if cfg.WebPort == 0 {
		cfg.WebPort = 43000
	}
	cfg.WebBasePath = NormalizeBasePath(cfg.WebBasePath)
	if cfg.JWTSecret == "" {
		cfg.JWTSecret = atcrypto.GenerateRandomHex(32)
	}
	if cfg.Cipher == "" {
		cfg.Cipher = "aes-256-gcm"
	}
	if cfg.Transport == "" {
		cfg.Transport = "tcp"
	}
	if cfg.DialTimeoutSec <= 0 {
		cfg.DialTimeoutSec = 12
	}
	if cfg.CompressLevel <= 0 || cfg.CompressLevel > 9 {
		cfg.CompressLevel = 6
	}
	if cfg.MuxConns <= 0 || cfg.MuxConns > 32 {
		cfg.MuxConns = 4
	}
	if cfg.FaultReportIntervalSec <= 0 {
		cfg.FaultReportIntervalSec = 60
	} else if cfg.FaultReportIntervalSec < 15 {
		cfg.FaultReportIntervalSec = 15
	} else if cfg.FaultReportIntervalSec > 3600 {
		cfg.FaultReportIntervalSec = 3600
	}
	if cfg.FaultHistoryRetentionDays <= 0 {
		cfg.FaultHistoryRetentionDays = 14
	} else if cfg.FaultHistoryRetentionDays < 7 {
		cfg.FaultHistoryRetentionDays = 7
	} else if cfg.FaultHistoryRetentionDays > 30 {
		cfg.FaultHistoryRetentionDays = 30
	}
	if cfg.ControlPollIntervalSec <= 0 {
		cfg.ControlPollIntervalSec = 10
	} else if cfg.ControlPollIntervalSec < 5 {
		cfg.ControlPollIntervalSec = 5
	} else if cfg.ControlPollIntervalSec > 60 {
		cfg.ControlPollIntervalSec = 60
	}
	if cfg.GPUPollIntervalSec <= 0 {
		cfg.GPUPollIntervalSec = 10
	} else if cfg.GPUPollIntervalSec < 5 {
		cfg.GPUPollIntervalSec = 5
	} else if cfg.GPUPollIntervalSec > 60 {
		cfg.GPUPollIntervalSec = 60
	}
	cfg.SiteID = strings.TrimSpace(cfg.SiteID)
	if r := []rune(cfg.SiteID); len(r) > 64 {
		cfg.SiteID = string(r[:64])
	}
	applyClientEnvOverrides(&cfg)
	if cfg.EnforceMuxBoundControls() {
		if err := cfg.Save(); err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

// EnforceMuxBoundControls revokes every site-local remote-control opt-in when
// the encrypted Mux tunnel is disabled. Fleet/GPU control is only available
// through Mux targetPort 0, so stale persisted flags must never silently
// re-activate after Mux is re-enabled. The caller is responsible for holding
// the config lock when calling it on a shared config.
func (c *ClientConfig) EnforceMuxBoundControls() bool {
	if c == nil || c.MuxEnabled {
		return false
	}
	changed := false
	if c.RemoteControlEnabled {
		c.RemoteControlEnabled = false
		changed = true
	}
	if c.AllowRemoteNetwork {
		c.AllowRemoteNetwork = false
		changed = true
	}
	if c.GPUGatewayEnabled {
		c.GPUGatewayEnabled = false
		changed = true
	}
	if c.GPUAllowTuning {
		c.GPUAllowTuning = false
		changed = true
	}
	if c.GPUAllowHostReboot {
		c.GPUAllowHostReboot = false
		changed = true
	}
	return changed
}

func applyClientEnvOverrides(cfg *ClientConfig) {
	if v := strings.TrimSpace(os.Getenv("CLIENT_WEB_PORT")); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p >= 1 && p <= 65535 {
			cfg.WebPort = uint16(p)
		}
	}
}

func (c *ClientConfig) Save() error {
	c.mu.RLock()
	data, err := json.MarshalIndent(c, "", "  ")
	path := c.path
	c.mu.RUnlock()
	if err != nil {
		return err
	}
	return atomicWriteFile(path, data, 0o600)
}

// EnsureAgentID returns the persistent random agent identifier, generating
// and saving it on first use. It is not an authentication secret.
func (c *ClientConfig) EnsureAgentID() string {
	c.Lock()
	if !validClientAgentID(c.AgentID) {
		c.AgentID = "ag_" + atcrypto.GenerateRandomHex(12)
	}
	id := c.AgentID
	c.Unlock()
	_ = c.Save()
	return id
}

func validClientAgentID(id string) bool {
	if len(id) < 6 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func (c *ClientConfig) RLock()   { c.mu.RLock() }
func (c *ClientConfig) RUnlock() { c.mu.RUnlock() }
func (c *ClientConfig) Lock()    { c.mu.Lock() }
func (c *ClientConfig) Unlock()  { c.mu.Unlock() }

// NormalizeBasePath guarantees a leading slash and no trailing slash (except "/").
func NormalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	return p
}

// ParseUpstream normalizes stratum+ssl://, stratum+tcp://, tls://, tcp:// or host:port.
// Returns (hostPort, useTLS, sniHost, error).
func ParseUpstream(raw string, explicitTLS bool) (string, bool, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, "", fmt.Errorf("上游地址不能为空")
	}
	useTLS := explicitTLS
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "stratum+ssl://"):
		useTLS = true
		s = s[len("stratum+ssl://"):]
	case strings.HasPrefix(lower, "stratum+tls://"):
		useTLS = true
		s = s[len("stratum+tls://"):]
	case strings.HasPrefix(lower, "tls://"):
		useTLS = true
		s = s[len("tls://"):]
	case strings.HasPrefix(lower, "ssl://"):
		useTLS = true
		s = s[len("ssl://"):]
	case strings.HasPrefix(lower, "stratum+tcp://"):
		s = s[len("stratum+tcp://"):]
	case strings.HasPrefix(lower, "tcp://"):
		s = s[len("tcp://"):]
	}
	s = strings.TrimSuffix(s, "/")
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return "", false, "", fmt.Errorf("上游地址格式无效 (%s): %w", raw, err)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", false, "", fmt.Errorf("上游端口无效 (%s)", port)
	}
	return net.JoinHostPort(host, port), useTLS, host, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
