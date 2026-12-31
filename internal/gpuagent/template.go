package gpuagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"aerotunnel/internal/gpucontrol"
)

const maxMinerConfigSize = 4 << 20

type xmrigManagedPool struct {
	URL  string `json:"url"`
	User string `json:"user"`
	Pass string `json:"pass,omitempty"`
	Algo string `json:"algo,omitempty"`
	Coin string `json:"coin,omitempty"`
}

type xmrigManagedConfig struct {
	Autosave bool               `json:"autosave"`
	Colors   bool               `json:"colors"`
	Title    string             `json:"title,omitempty"`
	Algo     string             `json:"algo,omitempty"`
	CUDA     bool               `json:"cuda,omitempty"`
	OpenCL   bool               `json:"opencl,omitempty"`
	CPU      bool               `json:"cpu,omitempty"`
	Pools    []xmrigManagedPool `json:"pools"`
}

type srbManagedPool struct {
	URL      string `json:"url"`
	Wallet   string `json:"wallet"`
	Password string `json:"password,omitempty"`
}

type srbManagedConfig struct {
	Pools      []srbManagedPool `json:"pools"`
	Algorithm  string           `json:"algorithm,omitempty"`
	GPUBackend string           `json:"gpu_backend,omitempty"`
	Threads    int              `json:"threads,omitempty"`
}

// renderMinerConfig produces a minimal managed configuration for the supported
// mining software. Sensitive values only exist in the returned bytes, which are
// written atomically to the Agent-local config file and never logged.
func renderMinerConfig(t gpucontrol.MinerTemplate) ([]byte, error) {
	switch t.MinerKind {
	case gpucontrol.MinerKindXMRig:
		cfg := xmrigManagedConfig{
			Autosave: false,
			Colors:   false,
			Title:    gpucontrol.CleanText(t.Name, 64),
			Algo:     t.Algo,
		}
		switch t.GPUBackend {
		case "cuda":
			cfg.CUDA = true
		case "opencl":
			cfg.OpenCL = true
		case "cpu":
			cfg.CPU = true
		}
		for _, p := range t.Pools {
			cfg.Pools = append(cfg.Pools, xmrigManagedPool{
				URL: p.URL, User: p.User, Pass: p.Pass, Algo: t.Algo, Coin: t.Coin,
			})
		}
		raw, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return nil, errors.New("渲染 XMRig 配置失败")
		}
		return append(raw, '\n'), nil
	case gpucontrol.MinerKindSRB:
		cfg := srbManagedConfig{
			Algorithm:  t.Algo,
			GPUBackend: t.GPUBackend,
			Threads:    t.Threads,
		}
		for _, p := range t.Pools {
			cfg.Pools = append(cfg.Pools, srbManagedPool{URL: p.URL, Wallet: p.User, Password: p.Pass})
		}
		raw, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			return nil, errors.New("渲染 SRBMiner-MULTI 配置失败")
		}
		return append(raw, '\n'), nil
	default:
		return nil, errors.New("不支持的挖矿软件类型")
	}
}

func readConfigFile(path string) ([]byte, bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("读取矿工配置失败")
	}
	if info.Size() > maxMinerConfigSize {
		return nil, false, errors.New("现有矿工配置超过大小上限")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false, errors.New("读取矿工配置失败")
	}
	return raw, true, nil
}

func writeFile0600(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gpu-agent-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func restoreConfigFile(path, backupPath string, oldData []byte, oldExists bool) error {
	if oldExists {
		return writeFile0600(path, oldData)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (a *Agent) applyTemplate(ctx context.Context, minerID, sealed string) gpucontrol.LANActionResult {
	tmplResult := func(status, code, msg string, rolledBack bool) gpucontrol.LANActionResult {
		return gpucontrol.LANActionResult{
			HostID: a.hostID, MinerID: minerID, Status: status, Code: code, Message: msg, RolledBack: rolledBack,
		}
	}
	mc, ok := findMiner(&a.cfg, minerID)
	if !ok {
		return tmplResult(gpucontrol.ResultFailed, "miner_not_found", "矿工实例不存在", false)
	}
	tpl, err := gpucontrol.UnmarshalTemplateSealed([]byte(a.cfg.Token), sealed)
	if err != nil {
		return tmplResult(gpucontrol.ResultFailed, "template_invalid", "模板载荷无法解密或格式无效", false)
	}
	if tpl.MinerKind != mc.Kind {
		return tmplResult(gpucontrol.ResultFailed, "template_kind_mismatch", "模板的挖矿软件类型与矿工实例不一致", false)
	}
	rendered, err := renderMinerConfig(tpl)
	if err != nil {
		return tmplResult(gpucontrol.ResultFailed, "template_render_failed", "生成矿工配置失败", false)
	}

	status := a.procs.Status(mc)
	wasRunning := status.Running
	if wasRunning {
		if err := a.procs.Stop(mc); err != nil && !errors.Is(err, ErrProcessNotRunning) {
			if errors.Is(err, ErrExternalProcess) {
				return tmplResult(gpucontrol.ResultFailed, "external_process", "矿工由外部启动，Agent 无法安全重启；请先在主机手动结束该进程后再从本页启动", false)
			}
			return tmplResult(gpucontrol.ResultFailed, "stop_failed", "停止矿工进程失败", false)
		}
	}
	startOld := func() error {
		if !wasRunning {
			return nil
		}
		return a.procs.Start(mc)
	}

	oldData, oldExists, err := readConfigFile(mc.ConfigPath)
	if err != nil {
		_ = startOld()
		return tmplResult(gpucontrol.ResultFailed, "config_read_failed", "读取现有矿工配置失败", false)
	}
	backupPath := ""
	if oldExists {
		backupPath = fmt.Sprintf("%s.bak-%d", mc.ConfigPath, a.now().UnixNano())
		if err := writeFile0600(backupPath, oldData); err != nil {
			_ = startOld()
			return tmplResult(gpucontrol.ResultFailed, "backup_failed", "备份现有矿工配置失败", false)
		}
	}
	if err := writeFile0600(mc.ConfigPath, rendered); err != nil {
		_ = startOld()
		return tmplResult(gpucontrol.ResultFailed, "write_failed", "写入矿工配置失败", false)
	}
	if wasRunning {
		if err := a.procs.Start(mc); err != nil {
			if restoreErr := restoreConfigFile(mc.ConfigPath, backupPath, oldData, oldExists); restoreErr != nil {
				return tmplResult(gpucontrol.ResultFailed, "rollback_failed", "启动新配置失败且恢复旧配置失败，请人工检查", false)
			}
			if restartErr := a.procs.Start(mc); restartErr != nil {
				return tmplResult(gpucontrol.ResultFailed, "start_failed_rolled_back", "启动新配置失败，旧配置已恢复但重启失败", true)
			}
			return tmplResult(gpucontrol.ResultFailed, "start_failed_rolled_back", "启动新配置失败，已恢复旧配置并重启", true)
		}
	}
	if err := a.state.SetActiveTemplate(minerID, TemplateRef{TemplateID: tpl.TemplateID, Name: tpl.Name}); err != nil {
		return tmplResult(gpucontrol.ResultFailed, "state_save_failed", "模板配置已生效但保存状态记录失败", false)
	}
	msg := "已写入模板配置（矿工当前未运行）"
	if wasRunning {
		msg = "已切换模板并重启矿工"
	}
	return tmplResult(gpucontrol.ResultOK, "applied", msg, false)
}
