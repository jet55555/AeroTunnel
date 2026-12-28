package gpucontrol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// TemplatePool is one stratum pool entry inside a site-local miner template.
// URL, User (wallet) and Pass are sensitive and must never leave the site or
// be logged/returned in redacted views.
type TemplatePool struct {
	URL         string `json:"url"`
	User        string `json:"user"`
	Pass        string `json:"pass,omitempty"`
	KeepIfEmpty bool   `json:"keep_if_empty,omitempty"`
}

// MinerTemplate is stored by the site GPU gateway and pushed (sealed over LAN)
// to a GPU Agent when the operator switches a miner instance to it.
type MinerTemplate struct {
	TemplateID string         `json:"template_id"`
	Name       string         `json:"name"`
	MinerKind  string         `json:"miner_kind"`
	Coin       string         `json:"coin,omitempty"`
	Algo       string         `json:"algo,omitempty"`
	GPUBackend string         `json:"gpu_backend,omitempty"`
	Threads    int            `json:"threads,omitempty"`
	Pools      []TemplatePool `json:"pools"`
}

// Summary returns the only representation that is ever synchronized to the
// server: ID, display name, miner kind, coin and pool count.
func (t MinerTemplate) Summary() TemplateSummary {
	return TemplateSummary{
		TemplateID: t.TemplateID,
		Name:       CleanText(t.Name, 64),
		MinerKind:  t.MinerKind,
		Coin:       strings.ToUpper(CleanText(t.Coin, 16)),
		PoolCount:  len(t.Pools),
	}
}

// RedactedPreview is safe to show in local gateway UI list responses.
type TemplateRedactedPreview struct {
	TemplateID string   `json:"template_id"`
	Name       string   `json:"name"`
	MinerKind  string   `json:"miner_kind"`
	Coin       string   `json:"coin,omitempty"`
	Algo       string   `json:"algo,omitempty"`
	GPUBackend string   `json:"gpu_backend,omitempty"`
	Threads    int      `json:"threads,omitempty"`
	PoolCount  int      `json:"pool_count"`
	PoolHosts  []string `json:"pool_hosts,omitempty"`
	HasPass    bool     `json:"has_pass"`
	PoolUsers  []string `json:"pool_users_masked,omitempty"`
}

// Redacted returns a preview with masked pool hosts, masked users and no
// passwords.
func (t MinerTemplate) Redacted() TemplateRedactedPreview {
	out := TemplateRedactedPreview{
		TemplateID: t.TemplateID,
		Name:       CleanText(t.Name, 64),
		MinerKind:  t.MinerKind,
		Coin:       CleanText(t.Coin, 16),
		Algo:       CleanText(t.Algo, 48),
		GPUBackend: CleanText(t.GPUBackend, 16),
		Threads:    t.Threads,
		PoolCount:  len(t.Pools),
	}
	for _, p := range t.Pools {
		out.PoolHosts = append(out.PoolHosts, RedactPoolHost(p.URL))
		if strings.TrimSpace(p.User) != "" {
			out.PoolUsers = append(out.PoolUsers, maskSecretText(p.User))
		} else {
			out.PoolUsers = append(out.PoolUsers, "")
		}
		if p.Pass != "" {
			out.HasPass = true
		}
	}
	return out
}

func maskSecretText(s string) string {
	s = CleanText(s, 256)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "***"
	}
	return s[:2] + "***" + s[len(s)-2:]
}

// ValidateMinerTemplate checks a template before it is stored or rendered.
func ValidateMinerTemplate(t MinerTemplate) error {
	if !ValidTemplateID(strings.TrimSpace(t.TemplateID)) {
		return errors.New("模板 ID 无效")
	}
	if CleanText(t.Name, 64) == "" {
		return errors.New("模板名称不能为空")
	}
	if t.MinerKind != MinerKindXMRig && t.MinerKind != MinerKindSRB {
		return errors.New("挖矿软件类型仅支持 xmrig 或 srb")
	}
	coin := strings.ToUpper(strings.TrimSpace(t.Coin))
	if len(coin) > 16 {
		return errors.New("币种名称过长")
	}
	for _, r := range coin {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return errors.New("币种名称只能包含字母或数字")
		}
	}
	if len(t.Algo) > 48 {
		return errors.New("算法名称过长")
	}
	switch t.GPUBackend {
	case "", "auto", "cuda", "opencl", "cpu", "hip":
	default:
		return errors.New("不支持的 GPU 后端选项")
	}
	if t.Threads < 0 || t.Threads > 256 {
		return errors.New("线程数必须在 0-256 之间")
	}
	if len(t.Pools) < 1 || len(t.Pools) > 3 {
		return errors.New("模板必须包含 1-3 个矿池")
	}
	for i, p := range t.Pools {
		u := strings.TrimSpace(p.URL)
		if len(u) < 4 || len(u) > 300 || strings.ContainsAny(u, " \t\r\n") {
			return fmt.Errorf("第 %d 个矿池地址无效", i+1)
		}
		if !strings.Contains(u, "://") && !strings.Contains(u, ":") {
			return fmt.Errorf("第 %d 个矿池地址缺少主机或端口", i+1)
		}
		if strings.TrimSpace(p.User) == "" || len(p.User) > 256 || strings.ContainsAny(p.User, "\r\n") {
			return fmt.Errorf("第 %d 个矿池钱包/用户无效", i+1)
		}
		if len(p.Pass) > 256 || strings.ContainsAny(p.Pass, "\r\n") {
			return fmt.Errorf("第 %d 个矿池密码过长或包含换行", i+1)
		}
	}
	return nil
}

// MarshalTemplateSealed is a convenience for the gateway: validate, marshal and
// AES-GCM seal a template with the host LAN token.
func MarshalTemplateSealed(token []byte, t MinerTemplate) (string, error) {
	if err := ValidateMinerTemplate(t); err != nil {
		return "", err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return "", errors.New("编码模板失败")
	}
	return SealLANPayload(token, raw)
}

// UnmarshalTemplateSealed opens and validates a sealed template payload.
func UnmarshalTemplateSealed(token []byte, sealed string) (MinerTemplate, error) {
	var t MinerTemplate
	raw, err := OpenLANPayload(token, sealed)
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal(raw, &t); err != nil {
		return t, errors.New("模板内容格式无效")
	}
	if err := ValidateMinerTemplate(t); err != nil {
		return t, err
	}
	return t, nil
}
