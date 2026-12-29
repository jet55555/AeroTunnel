package client

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"aerotunnel/internal/gpucontrol"
)

const (
	gpuGatewayCredentialSchema = "aerotunnel-client-gpu-gateway-v1"
	gpuGatewayStateSchema      = "aerotunnel-client-gpu-gateway-state-v1"
	gpuGatewayHostsSchema      = "aerotunnel-client-gpu-gateway-hosts-v1"
	gpuTemplateStoreSchema     = "aerotunnel-client-gpu-templates-v1"

	gpuGatewayCredentialFileName = "gpu-gateway.json"
	gpuGatewayStateFileName      = "gpu-gateway-state.json"
	gpuGatewayHostsFileName      = "gpu-gateway-hosts.json"
	gpuTemplateStoreFileName     = "gpu-templates.json"
)

type gpuGatewayCredential struct {
	SchemaVersion   string `json:"schema_version"`
	AgentID         string `json:"agent_id"`
	SiteID          string `json:"site_id"`
	SiteName        string `json:"site_name"`
	ServerID        string `json:"server_id"`
	ServerPublicKey string `json:"server_public_key"`
	PublicKey       string `json:"public_key"`
	PrivateKeySeed  string `json:"private_key_seed"`
	EnrolledAtTs    int64  `json:"enrolled_at_ts"`
}

type gpuHostEntry struct {
	HostID      string `json:"host_id"`
	Addr        string `json:"addr"`
	Token       string `json:"token"`
	DisplayName string `json:"display_name,omitempty"`
	AddedAtTs   int64  `json:"added_at_ts,omitempty"`
	Local       bool   `json:"local,omitempty"`
}

type gpuGatewayHostsFile struct {
	SchemaVersion string         `json:"schema_version"`
	Hosts         []gpuHostEntry `json:"hosts"`
}

type gpuTemplateStoreFile struct {
	SchemaVersion string                     `json:"schema_version"`
	Templates     []gpucontrol.MinerTemplate `json:"templates"`
}

type gpuGatewayReceipt struct {
	OperationID   string                       `json:"operation_id"`
	Phase         string                       `json:"phase"` // running | done
	ResultState   string                       `json:"result_state,omitempty"`
	Results       []gpucontrol.OperationResult `json:"results,omitempty"`
	StartedAtTs   int64                        `json:"started_at_ts,omitempty"`
	FinishedAtTs  int64                        `json:"finished_at_ts,omitempty"`
	PendingReport bool                         `json:"pending_report,omitempty"`
}

type gpuGatewayStateFile struct {
	SchemaVersion string                        `json:"schema_version"`
	Receipts      map[string]*gpuGatewayReceipt `json:"receipts"`
}

func loadGPUGatewayCredential(path string) (*gpuGatewayCredential, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 GPU 网关凭据失败: %w", err)
	}
	var cred gpuGatewayCredential
	if err := json.Unmarshal(data, &cred); err != nil {
		return nil, fmt.Errorf("解析 GPU 网关凭据失败: %w", err)
	}
	if cred.SchemaVersion != gpuGatewayCredentialSchema {
		return nil, fmt.Errorf("不支持的 GPU 网关凭据版本: %q", cred.SchemaVersion)
	}
	if !gpucontrol.ValidGatewayID(cred.AgentID) || !gpucontrol.ValidSiteID(cred.SiteID) || cred.ServerID == "" {
		return nil, fmt.Errorf("GPU 网关凭据标识无效")
	}
	priv, err := gpucontrol.DecodePrivateSeed(cred.PrivateKeySeed)
	if err != nil {
		return nil, fmt.Errorf("GPU 网关私钥无效: %w", err)
	}
	pub, err := gpucontrol.DecodePublicKey(cred.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("GPU 网关公钥无效: %w", err)
	}
	if !pub.Equal(priv.Public()) {
		return nil, fmt.Errorf("GPU 网关私钥与公钥不匹配")
	}
	if _, err := gpucontrol.DecodePublicKey(cred.ServerPublicKey); err != nil {
		return nil, fmt.Errorf("GPU 控制服务端公钥无效: %w", err)
	}
	return &cred, nil
}

func saveGPUGatewayCredential(path string, cred *gpuGatewayCredential) error {
	raw, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func gpuCredentialServerKey(cred *gpuGatewayCredential) (ed25519.PublicKey, error) {
	return gpucontrol.DecodePublicKey(cred.ServerPublicKey)
}

func gpuCredentialAgentKey(cred *gpuGatewayCredential) (ed25519.PrivateKey, error) {
	return gpucontrol.DecodePrivateSeed(cred.PrivateKeySeed)
}

func loadGPUGatewayHosts(path string) ([]gpuHostEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 GPU 主机配对文件失败: %w", err)
	}
	var f gpuGatewayHostsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("解析 GPU 主机配对文件失败: %w", err)
	}
	if f.SchemaVersion != gpuGatewayHostsSchema {
		return nil, fmt.Errorf("不支持的 GPU 主机配对文件版本: %q", f.SchemaVersion)
	}
	seen := map[string]bool{}
	out := make([]gpuHostEntry, 0, len(f.Hosts))
	for _, h := range f.Hosts {
		if !gpucontrol.ValidHostID(h.HostID) || h.Addr == "" || len(h.Token) < 32 || len(h.Token) > 256 || seen[h.HostID] {
			return nil, fmt.Errorf("GPU 主机配对记录无效")
		}
		seen[h.HostID] = true
		out = append(out, h)
	}
	return out, nil
}

func saveGPUGatewayHosts(path string, hosts []gpuHostEntry) error {
	f := gpuGatewayHostsFile{SchemaVersion: gpuGatewayHostsSchema, Hosts: append([]gpuHostEntry(nil), hosts...)}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func loadGPUTemplates(path string) ([]gpucontrol.MinerTemplate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 GPU 模板库失败: %w", err)
	}
	var f gpuTemplateStoreFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("解析 GPU 模板库失败: %w", err)
	}
	if f.SchemaVersion != gpuTemplateStoreSchema {
		return nil, fmt.Errorf("不支持的 GPU 模板库版本: %q", f.SchemaVersion)
	}
	for i, t := range f.Templates {
		if err := gpucontrol.ValidateMinerTemplate(t); err != nil {
			return nil, fmt.Errorf("GPU 模板库第 %d 项无效", i+1)
		}
	}
	return f.Templates, nil
}

func saveGPUTemplates(path string, templates []gpucontrol.MinerTemplate) error {
	f := gpuTemplateStoreFile{SchemaVersion: gpuTemplateStoreSchema, Templates: append([]gpucontrol.MinerTemplate(nil), templates...)}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func loadGPUGatewayReceipts(path string) (map[string]*gpuGatewayReceipt, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]*gpuGatewayReceipt), nil
		}
		return nil, fmt.Errorf("读取 GPU 网关回执失败: %w", err)
	}
	var st gpuGatewayStateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("解析 GPU 网关回执失败: %w", err)
	}
	if st.SchemaVersion != gpuGatewayStateSchema {
		return nil, fmt.Errorf("不支持的 GPU 网关回执版本: %q", st.SchemaVersion)
	}
	if st.Receipts == nil {
		st.Receipts = make(map[string]*gpuGatewayReceipt)
	}
	for id, r := range st.Receipts {
		if r == nil || r.OperationID != id || !gpucontrol.ValidOperationID(id) {
			return nil, fmt.Errorf("GPU 网关回执标识无效")
		}
		if r.Phase != "running" && r.Phase != "done" {
			return nil, fmt.Errorf("GPU 网关回执状态无效")
		}
		if r.Phase == "done" && !gpucontrol.IsTerminalState(r.ResultState) {
			return nil, fmt.Errorf("GPU 网关回执缺少终态")
		}
	}
	return st.Receipts, nil
}

func saveGPUGatewayReceipts(path string, receipts map[string]*gpuGatewayReceipt) error {
	st := gpuGatewayStateFile{SchemaVersion: gpuGatewayStateSchema, Receipts: receipts}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func cloneGPUGatewayReceipt(r *gpuGatewayReceipt) *gpuGatewayReceipt {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Results = append([]gpucontrol.OperationResult(nil), r.Results...)
	return &cp
}

func gpuGatewayDataPath(dataDir, name string) string { return filepath.Join(dataDir, name) }
