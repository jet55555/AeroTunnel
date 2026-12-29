package gpuagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aerotunnel/internal/gpucontrol"
)

func validConfig(dir string) AgentConfig {
	return AgentConfig{
		Listen: "0.0.0.0:43600",
		Token:  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Miners: []MinerConfig{{
			MinerID: "xmrig-main",
			Kind:    gpucontrol.MinerKindXMRig,
			ExePath: filepath.Join(dir, "xmrig.exe"),
			WorkDir: filepath.Join(dir, "work"),
			APIURL:  "http://127.0.0.1:18080",
		}},
	}
}

func TestNormalizeConfigDefaultsAndValidation(t *testing.T) {
	dir := t.TempDir()
	cfg := validConfig(dir)
	if err := NormalizeConfig(&cfg); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	if cfg.Listen != "0.0.0.0:43600" || cfg.APITimeoutMS != 3000 || cfg.ProbeTimeoutMS != 4000 || cfg.RebootDelayDefaultSec != 10 {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
	if len(cfg.AllowedCIDRs) == 0 || len(cfg.allowedNets) == 0 {
		t.Fatalf("default CIDRs missing: %+v", cfg.AllowedCIDRs)
	}
	if cfg.TuningGuards.MinPowerLimitWatts != 50 || cfg.TuningGuards.MaxPowerLimitWatts != 1000 {
		t.Fatalf("guard defaults: %+v", cfg.TuningGuards)
	}
	if cfg.Miners[0].ConfigPath != filepath.Join(cfg.Miners[0].WorkDir, "config.json") {
		t.Fatalf("default config path: %q", cfg.Miners[0].ConfigPath)
	}

	cases := []struct {
		name   string
		edit   func(*AgentConfig)
		wantOK bool
	}{
		{"empty listen defaults", func(c *AgentConfig) { c.Listen = "" }, true},
		{"missing token", func(c *AgentConfig) { c.Token = "" }, false},
		{"short token", func(c *AgentConfig) { c.Token = "short" }, false},
		{"token whitespace", func(c *AgentConfig) { c.Token = strings.Repeat("a", 40) + " b" }, false},
		{"bad listen", func(c *AgentConfig) { c.Listen = "nope" }, false},
		{"bad listen port", func(c *AgentConfig) { c.Listen = "127.0.0.1:99999" }, false},
		{"bad listen host", func(c *AgentConfig) { c.Listen = "example.com:43600" }, false},
		{"bad cidr", func(c *AgentConfig) { c.AllowedCIDRs = []string{"not-a-cidr"} }, false},
		{"bad host id", func(c *AgentConfig) { c.HostID = "bad" }, false},
		{"valid host id", func(c *AgentConfig) { c.HostID = "gh_01234567" }, true},
		{"bad api timeout", func(c *AgentConfig) { c.APITimeoutMS = 50 }, false},
		{"bad probe timeout", func(c *AgentConfig) { c.ProbeTimeoutMS = 100 }, false},
		{"bad reboot delay", func(c *AgentConfig) { c.RebootDelayDefaultSec = 61 }, false},
		{"bad guard range", func(c *AgentConfig) {
			c.TuningGuards.MinPowerLimitWatts = 500
			c.TuningGuards.MaxPowerLimitWatts = 400
		}, false},
		{"bad guard min", func(c *AgentConfig) { c.TuningGuards.MinPowerLimitWatts = 10 }, false},
		{"bad guard max", func(c *AgentConfig) { c.TuningGuards.MaxPowerLimitWatts = 1300 }, false},
		{"bad allowed device", func(c *AgentConfig) { c.TuningGuards.AllowedDevices = []string{"bad device"} }, false},
		{"dedupe allowed device", func(c *AgentConfig) {
			c.TuningGuards.AllowedDevices = []string{"nvidia:0", "nvidia:0"}
		}, true},
		{"bad miner id", func(c *AgentConfig) { c.Miners[0].MinerID = "bad/id" }, false},
		{"bad miner kind", func(c *AgentConfig) { c.Miners[0].Kind = "other" }, false},
		{"duplicate miner", func(c *AgentConfig) { c.Miners = append(c.Miners, c.Miners[0]) }, false},
		{"relative exe", func(c *AgentConfig) { c.Miners[0].ExePath = "xmrig.exe" }, false},
		{"relative workdir", func(c *AgentConfig) { c.Miners[0].WorkDir = "work" }, false},
		{"config outside workdir", func(c *AgentConfig) {
			c.Miners[0].ConfigPath = filepath.Join(dir, "outside.json")
		}, false},
		{"config equals workdir", func(c *AgentConfig) { c.Miners[0].ConfigPath = c.Miners[0].WorkDir }, false},
		{"bad api url", func(c *AgentConfig) { c.Miners[0].APIURL = "ftp://127.0.0.1:1" }, false},
		{"api url with creds", func(c *AgentConfig) { c.Miners[0].APIURL = "http://u:p@127.0.0.1:1" }, false},
		{"too many args", func(c *AgentConfig) { c.Miners[0].Args = make([]string, 40) }, false},
		{"arg newline", func(c *AgentConfig) { c.Miners[0].Args = []string{"a\nb"} }, false},
		{"valid args", func(c *AgentConfig) { c.Miners[0].Args = []string{"--no-color"} }, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x := validConfig(dir)
			// keep test edits independent from the top-level cfg
			c.edit(&x)
			err := NormalizeConfig(&x)
			if (err == nil) != c.wantOK {
				t.Fatalf("err=%v wantOK=%v", err, c.wantOK)
			}
		})
	}
}

func TestNormalizeConfigWorkDirDefaultsToExeDir(t *testing.T) {
	dir := t.TempDir()
	exeDir := filepath.Join(dir, "bin")
	exePath := filepath.Join(exeDir, "SRBMiner-MULTI.exe")

	cfg := validConfig(dir)
	cfg.Miners[0].ExePath = exePath
	cfg.Miners[0].WorkDir = ""
	cfg.Miners[0].ConfigPath = ""
	if err := NormalizeConfig(&cfg); err != nil {
		t.Fatalf("blank work_dir rejected: %v", err)
	}
	if cfg.Miners[0].WorkDir != exeDir {
		t.Fatalf("blank work_dir = %q, want exe dir %q", cfg.Miners[0].WorkDir, exeDir)
	}
	if cfg.Miners[0].ConfigPath != filepath.Join(exeDir, "config.json") {
		t.Fatalf("default config path = %q", cfg.Miners[0].ConfigPath)
	}

	cfg2 := validConfig(dir)
	cfg2.Miners[0].ExePath = exePath
	cfg2.Miners[0].WorkDir = ""
	cfg2.Miners[0].ConfigPath = filepath.Join(exeDir, "custom.json")
	if err := NormalizeConfig(&cfg2); err != nil {
		t.Fatalf("custom config under defaulted exe dir rejected: %v", err)
	}
	if cfg2.Miners[0].WorkDir != exeDir || cfg2.Miners[0].ConfigPath != filepath.Join(exeDir, "custom.json") {
		t.Fatalf("defaulted workdir/custom config mismatch: %+v", cfg2.Miners[0])
	}

	cfg3 := validConfig(dir)
	cfg3.Miners[0].ExePath = exePath
	cfg3.Miners[0].WorkDir = ""
	cfg3.Miners[0].ConfigPath = filepath.Join(dir, "outside.json")
	if err := NormalizeConfig(&cfg3); err == nil {
		t.Fatal("config outside defaulted work_dir accepted")
	}

	// Explicitly provided work_dir is still honored (multi-instance use case).
	cfg4 := validConfig(dir)
	explicit := filepath.Join(dir, "instance-2")
	cfg4.Miners[0].ExePath = exePath
	cfg4.Miners[0].WorkDir = explicit
	if err := NormalizeConfig(&cfg4); err != nil {
		t.Fatalf("explicit work_dir rejected: %v", err)
	}
	if cfg4.Miners[0].WorkDir != explicit || !strings.HasPrefix(cfg4.Miners[0].ConfigPath, explicit+string(filepath.Separator)) {
		t.Fatalf("explicit work_dir not honored: %+v", cfg4.Miners[0])
	}
}

func TestLoadConfigAndNoTokenLeakInErrors(t *testing.T) {
	dir := t.TempDir()
	cfg := validConfig(dir)
	path := filepath.Join(dir, "gpu-agent.json")
	raw, _ := json.Marshal(cfg)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Token != cfg.Token || loaded.Miners[0].MinerID != "xmrig-main" {
		t.Fatalf("loaded config mismatch")
	}
	// Invalid JSON must not echo file contents.
	badPath := filepath.Join(dir, "bad.json")
	secret := "super-secret-token-value-should-not-appear"
	if err := os.WriteFile(badPath, []byte(`{"token":"`+secret+`", broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(badPath); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("bad config error missing or leaking token: %v", err)
	}
	// Invalid token config error must not contain the offending token value.
	badCfg := validConfig(dir)
	shortTok := "short-" + secret[:10]
	badCfg.Token = shortTok
	raw, _ = json.Marshal(badCfg)
	badPath2 := filepath.Join(dir, "badtoken.json")
	if err := os.WriteFile(badPath2, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(badPath2); err == nil || strings.Contains(err.Error(), shortTok) {
		t.Fatalf("token validation error leaking token: %v", err)
	}
}

func TestStateStorePersistenceAndSafety(t *testing.T) {
	dir := t.TempDir()
	s1, err := loadStateStore(dir, "")
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	id := s1.HostID()
	if !gpucontrol.ValidHostID(id) {
		t.Fatalf("generated host id invalid: %q", id)
	}
	if err := s1.SetActiveTemplate("xmrig-main", TemplateRef{TemplateID: "gmt_01234567", Name: "Main"}); err != nil {
		t.Fatal(err)
	}
	if err := s1.SetBaseline("nvidia:0", TuningBaseline{Backend: "nvidia-smi", PowerLimitWatts: i64p(200), CapturedAtTs: 123}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, stateFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "token") || !strings.Contains(string(raw), stateSchemaV1) {
		t.Fatalf("state file unexpected content: %s", raw)
	}
	s2, err := loadStateStore(dir, "")
	if err != nil || s2.HostID() != id {
		t.Fatalf("host id not stable: %q vs %q err=%v", s2.HostID(), id, err)
	}
	if ref := s2.ActiveTemplate("xmrig-main"); ref.TemplateID != "gmt_01234567" || ref.Name != "Main" {
		t.Fatalf("template ref not persisted: %+v", ref)
	}
	if b, ok := s2.Baseline("nvidia:0"); !ok || b.PowerLimitWatts == nil || *b.PowerLimitWatts != 200 || b.Backend != "nvidia-smi" {
		t.Fatalf("baseline not persisted: %+v %v", b, ok)
	}
	if err := s2.DeleteBaseline("nvidia:0"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.Baseline("nvidia:0"); ok {
		t.Fatal("baseline not deleted")
	}
	// Explicit configured host ID overrides and persists.
	s3, err := loadStateStore(dir, "gh_fedcba98")
	if err != nil || s3.HostID() != "gh_fedcba98" {
		t.Fatalf("host id override failed: %v %v", s3, err)
	}
	// Corrupt / wrong schema state rejected.
	if err := os.WriteFile(filepath.Join(dir, stateFileName), []byte(`{"schema_version":"wrong"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadStateStore(dir, ""); err == nil {
		t.Fatal("wrong schema accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, stateFileName), []byte(`not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadStateStore(dir, ""); err == nil {
		t.Fatal("corrupt state accepted")
	}
}

func i64p(v int64) *int64 { return &v }
