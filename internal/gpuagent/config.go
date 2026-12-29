// Package gpuagent implements the standalone Windows GPU Agent runtime: LAN
// HTTP API with HMAC authentication, SRBMiner-MULTI/XMRig process and API
// telemetry, local template deployment, host reboot gating and abstracted GPU
// tuning with capability probing and rollback. It never talks to the public
// server directly; only the site GPU gateway reaches it over the LAN.
package gpuagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"aerotunnel/internal/gpucontrol"
)

const (
	DefaultListenAddr   = "0.0.0.0:43600"
	DefaultAPITimeout   = 3 * time.Second
	DefaultProbeTimeout = 4 * time.Second
)

var defaultAllowedCIDRs = []string{
	"127.0.0.0/8",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"169.254.0.0/16",
	"::1/128",
	"fc00::/7",
	"fe80::/10",
}

type TuningGuards struct {
	MinPowerLimitWatts int      `json:"min_power_limit_watts,omitempty"`
	MaxPowerLimitWatts int      `json:"max_power_limit_watts,omitempty"`
	AllowedDevices     []string `json:"allowed_devices,omitempty"`
}

type MinerConfig struct {
	MinerID    string   `json:"miner_id"`
	Kind       string   `json:"kind"`
	Name       string   `json:"name,omitempty"`
	ExePath    string   `json:"exe_path"`
	WorkDir    string   `json:"work_dir"`
	ConfigPath string   `json:"config_path,omitempty"`
	APIURL     string   `json:"api_url,omitempty"`
	Args       []string `json:"args,omitempty"`
}

type AgentConfig struct {
	HostID                string        `json:"host_id,omitempty"`
	DisplayName           string        `json:"display_name,omitempty"`
	Listen                string        `json:"listen,omitempty"`
	Token                 string        `json:"token"`
	AllowedCIDRs          []string      `json:"allowed_cidrs,omitempty"`
	AllowHostReboot       bool          `json:"allow_host_reboot"`
	AllowTuning           bool          `json:"allow_tuning"`
	TuningGuards          TuningGuards  `json:"tuning_guards,omitempty"`
	Miners                []MinerConfig `json:"miners,omitempty"`
	APITimeoutMS          int           `json:"api_timeout_ms,omitempty"`
	ProbeTimeoutMS        int           `json:"probe_timeout_ms,omitempty"`
	RebootDelayDefaultSec int           `json:"reboot_delay_sec,omitempty"`

	apiTimeout   time.Duration
	probeTimeout time.Duration
	allowedNets  []*net.IPNet
}

// LoadConfig reads and normalizes gpu-agent.json. It never logs or returns the
// raw token in error messages.
func LoadConfig(path string) (AgentConfig, error) {
	var cfg AgentConfig
	raw, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("读取 GPU Agent 配置失败: %w", err)
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, errors.New("GPU Agent 配置 JSON 格式无效")
	}
	if err := NormalizeConfig(&cfg); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// NormalizeConfig validates and fills defaults for an AgentConfig.
func NormalizeConfig(cfg *AgentConfig) error {
	if cfg == nil {
		return errors.New("配置为空")
	}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListenAddr
	}
	host, portText, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return errors.New("listen 必须是 host:port 格式")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("listen 端口无效")
	}
	if host != "" {
		if ip := net.ParseIP(host); ip == nil && strings.ToLower(host) != "localhost" {
			return errors.New("listen 地址必须是 IP 或留空")
		}
	}
	if len(cfg.Token) < 32 || len(cfg.Token) > 256 || strings.ContainsAny(cfg.Token, " \t\r\n") {
		return errors.New("token 必须为 32-256 位且不含空白字符的共享密钥")
	}
	if cfg.HostID != "" && !gpucontrol.ValidHostID(cfg.HostID) {
		return errors.New("host_id 无效")
	}
	cfg.DisplayName = gpucontrol.CleanText(cfg.DisplayName, 64)
	if len(cfg.AllowedCIDRs) == 0 {
		cfg.AllowedCIDRs = append([]string(nil), defaultAllowedCIDRs...)
	}
	nets := make([]*net.IPNet, 0, len(cfg.AllowedCIDRs))
	for _, raw := range cfg.AllowedCIDRs {
		_, ipNet, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("allowed_cidrs 包含无效网段: %q", raw)
		}
		nets = append(nets, ipNet)
	}
	cfg.allowedNets = nets

	if cfg.APITimeoutMS == 0 {
		cfg.APITimeoutMS = int(DefaultAPITimeout / time.Millisecond)
	}
	if cfg.APITimeoutMS < 200 || cfg.APITimeoutMS > 60000 {
		return errors.New("api_timeout_ms 必须在 200-60000 之间")
	}
	cfg.apiTimeout = time.Duration(cfg.APITimeoutMS) * time.Millisecond
	if cfg.ProbeTimeoutMS == 0 {
		cfg.ProbeTimeoutMS = int(DefaultProbeTimeout / time.Millisecond)
	}
	if cfg.ProbeTimeoutMS < 500 || cfg.ProbeTimeoutMS > 60000 {
		return errors.New("probe_timeout_ms 必须在 500-60000 之间")
	}
	cfg.probeTimeout = time.Duration(cfg.ProbeTimeoutMS) * time.Millisecond
	if cfg.RebootDelayDefaultSec == 0 {
		cfg.RebootDelayDefaultSec = 10
	}
	if cfg.RebootDelayDefaultSec < 0 || cfg.RebootDelayDefaultSec > 60 {
		return errors.New("reboot_delay_sec 必须在 0-60 之间")
	}

	g := &cfg.TuningGuards
	if g.MinPowerLimitWatts == 0 {
		g.MinPowerLimitWatts = 50
	}
	if g.MaxPowerLimitWatts == 0 {
		g.MaxPowerLimitWatts = 1000
	}
	if g.MinPowerLimitWatts < 50 || g.MaxPowerLimitWatts > 1200 || g.MinPowerLimitWatts > g.MaxPowerLimitWatts {
		return errors.New("tuning_guards 功耗墙范围无效（需在 50-1200 且 min<=max）")
	}
	allowed := make([]string, 0, len(g.AllowedDevices))
	seenDev := map[string]bool{}
	for _, d := range g.AllowedDevices {
		d = strings.TrimSpace(d)
		if !gpucontrol.ValidDeviceID(d) {
			return errors.New("tuning_guards.allowed_devices 包含无效设备 ID")
		}
		if seenDev[d] {
			continue
		}
		seenDev[d] = true
		allowed = append(allowed, d)
	}
	g.AllowedDevices = allowed

	seenMiners := map[string]bool{}
	outMiners := make([]MinerConfig, 0, len(cfg.Miners))
	for i := range cfg.Miners {
		m := cfg.Miners[i]
		m.MinerID = strings.TrimSpace(m.MinerID)
		m.Kind = strings.ToLower(strings.TrimSpace(m.Kind))
		m.Name = gpucontrol.CleanText(m.Name, 64)
		if !gpucontrol.ValidMinerID(m.MinerID) {
			return fmt.Errorf("miners[%d].miner_id 无效", i)
		}
		if seenMiners[m.MinerID] {
			return fmt.Errorf("miners 包含重复 miner_id: %s", m.MinerID)
		}
		seenMiners[m.MinerID] = true
		if m.Kind != gpucontrol.MinerKindXMRig && m.Kind != gpucontrol.MinerKindSRB {
			return fmt.Errorf("miner %s 的 kind 仅支持 xmrig 或 srb", m.MinerID)
		}
		m.ExePath = strings.TrimSpace(m.ExePath)
		m.WorkDir = strings.TrimSpace(m.WorkDir)
		if m.ExePath == "" || !filepath.IsAbs(m.ExePath) {
			return fmt.Errorf("miner %s 的 exe_path 必须是绝对路径", m.MinerID)
		}
		if m.WorkDir == "" {
			// Most single-instance setups keep configs/logs next to the exe.
			// Explicit work_dir remains supported for multi-instance/data-dir
			// isolation and still defines the config_path safety boundary.
			m.WorkDir = filepath.Dir(filepath.Clean(m.ExePath))
		} else if !filepath.IsAbs(m.WorkDir) {
			return fmt.Errorf("miner %s 的 work_dir 必须是绝对路径", m.MinerID)
		}
		m.WorkDir = filepath.Clean(m.WorkDir)
		if m.ConfigPath == "" {
			m.ConfigPath = filepath.Join(m.WorkDir, "config.json")
		}
		m.ConfigPath = filepath.Clean(m.ConfigPath)
		if !filepath.IsAbs(m.ConfigPath) {
			return fmt.Errorf("miner %s 的 config_path 必须是绝对路径", m.MinerID)
		}
		rel, err := filepath.Rel(m.WorkDir, m.ConfigPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("miner %s 的 config_path 必须位于 work_dir 内", m.MinerID)
		}
		m.APIURL = strings.TrimSpace(m.APIURL)
		if m.APIURL != "" {
			u, err := url.Parse(m.APIURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("miner %s 的 api_url 必须是 http(s) 地址", m.MinerID)
			}
			if u.User != nil {
				return fmt.Errorf("miner %s 的 api_url 不能包含凭据", m.MinerID)
			}
		}
		if len(m.Args) > 32 {
			return fmt.Errorf("miner %s 的参数数量过多", m.MinerID)
		}
		for _, arg := range m.Args {
			if len(arg) > 256 || strings.ContainsAny(arg, "\x00\r\n") {
				return fmt.Errorf("miner %s 的参数无效", m.MinerID)
			}
		}
		m.Args = append([]string(nil), m.Args...)
		outMiners = append(outMiners, m)
	}
	cfg.Miners = outMiners
	return nil
}

func findMiner(cfg *AgentConfig, minerID string) (MinerConfig, bool) {
	for _, m := range cfg.Miners {
		if m.MinerID == minerID {
			return m, true
		}
	}
	return MinerConfig{}, false
}
