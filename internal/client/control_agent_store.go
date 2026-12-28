package client

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"aerotunnel/internal/fleetcontrol"
)

const (
	controlCredentialSchema = "aerotunnel-client-control-agent-v1"
	controlStateSchema      = "aerotunnel-client-control-state-v1"
)

type controlCredential struct {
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

type controlReceipt struct {
	OperationID  string                         `json:"operation_id"`
	Phase        string                         `json:"phase"` // running | done
	ResultState  string                         `json:"result_state,omitempty"`
	Results      []fleetcontrol.OperationResult `json:"results,omitempty"`
	StartedAtTs  int64                          `json:"started_at_ts"`
	FinishedAtTs int64                          `json:"finished_at_ts,omitempty"`
}

type controlAgentStateFile struct {
	SchemaVersion string                     `json:"schema_version"`
	Receipts      map[string]*controlReceipt `json:"receipts"`
}

func writeControlAgentFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func loadControlCredential(path string) (*controlCredential, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取群控代理凭据失败: %w", err)
	}
	var cred controlCredential
	if err := json.Unmarshal(data, &cred); err != nil {
		return nil, fmt.Errorf("解析群控代理凭据失败: %w", err)
	}
	if cred.SchemaVersion != controlCredentialSchema {
		return nil, fmt.Errorf("不支持的群控代理凭据版本: %q", cred.SchemaVersion)
	}
	if !fleetcontrol.ValidAgentID(cred.AgentID) || !fleetcontrol.ValidSiteID(cred.SiteID) || !fleetcontrol.ValidAgentID(cred.ServerID) {
		return nil, fmt.Errorf("群控代理凭据标识无效")
	}
	priv, err := fleetcontrol.DecodePrivateSeed(cred.PrivateKeySeed)
	if err != nil {
		return nil, fmt.Errorf("群控代理私钥无效: %w", err)
	}
	pub, err := fleetcontrol.DecodePublicKey(cred.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("群控代理公钥无效: %w", err)
	}
	if !pub.Equal(priv.Public()) {
		return nil, fmt.Errorf("群控代理私钥与公钥不匹配")
	}
	if _, err := fleetcontrol.DecodePublicKey(cred.ServerPublicKey); err != nil {
		return nil, fmt.Errorf("群控服务端公钥无效: %w", err)
	}
	return &cred, nil
}

func saveControlCredential(path string, cred *controlCredential) error {
	raw, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func loadControlAgentState(path string) (map[string]*controlReceipt, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]*controlReceipt), nil
		}
		return nil, fmt.Errorf("读取群控执行回执失败: %w", err)
	}
	var st controlAgentStateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("解析群控执行回执失败: %w", err)
	}
	if st.SchemaVersion != controlStateSchema {
		return nil, fmt.Errorf("不支持的群控执行回执版本: %q", st.SchemaVersion)
	}
	if st.Receipts == nil {
		st.Receipts = make(map[string]*controlReceipt)
	}
	for id, r := range st.Receipts {
		if r == nil || r.OperationID != id || !fleetcontrol.ValidOperationID(id) {
			return nil, fmt.Errorf("群控执行回执标识无效")
		}
		if r.Phase != "running" && r.Phase != "done" {
			return nil, fmt.Errorf("群控执行回执状态无效")
		}
		if r.Phase == "done" && r.ResultState == "" {
			return nil, fmt.Errorf("群控执行回执缺少终态")
		}
	}
	return st.Receipts, nil
}

func saveControlAgentState(path string, receipts map[string]*controlReceipt) error {
	st := controlAgentStateFile{SchemaVersion: controlStateSchema, Receipts: receipts}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func cloneControlReceipt(r *controlReceipt) *controlReceipt {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Results = append([]fleetcontrol.OperationResult(nil), r.Results...)
	return &cp
}

func controlCredentialServerKey(cred *controlCredential) (ed25519.PublicKey, error) {
	return fleetcontrol.DecodePublicKey(cred.ServerPublicKey)
}

func controlCredentialAgentKey(cred *controlCredential) (ed25519.PrivateKey, error) {
	return fleetcontrol.DecodePrivateSeed(cred.PrivateKeySeed)
}

func cleanControlLabel(s string) string {
	return strings.TrimSpace(fleetcontrol.CleanText(s, 64))
}
