package client

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"aerotunnel/internal/fleetcontrol"
)

const controlPoolTemplateSchema = "aerotunnel-client-pool-templates-v1"

type controlPoolTemplateFile struct {
	SchemaVersion string                                `json:"schema_version"`
	Templates     map[string]*fleetcontrol.PoolTemplate `json:"templates"`
}

func controlPoolTemplatePath(dataDir string) string {
	return filepath.Join(dataDir, "control-pool-templates.json")
}

func loadControlPoolTemplates(path string) (map[string]*fleetcontrol.PoolTemplate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return make(map[string]*fleetcontrol.PoolTemplate), nil
		}
		return nil, fmt.Errorf("读取站点矿池模板失败: %w", err)
	}
	var st controlPoolTemplateFile
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("解析站点矿池模板失败: %w", err)
	}
	if st.SchemaVersion != controlPoolTemplateSchema {
		return nil, fmt.Errorf("不支持的站点矿池模板版本: %q", st.SchemaVersion)
	}
	if st.Templates == nil {
		st.Templates = make(map[string]*fleetcontrol.PoolTemplate)
	}
	for id, tpl := range st.Templates {
		if tpl == nil || tpl.ID != id || !validPoolTemplate(tpl) {
			return nil, fmt.Errorf("站点矿池模板内容无效")
		}
	}
	return st.Templates, nil
}

func saveControlPoolTemplates(path string, templates map[string]*fleetcontrol.PoolTemplate) error {
	st := controlPoolTemplateFile{SchemaVersion: controlPoolTemplateSchema, Templates: templates}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeControlAgentFile(path, raw)
}

func validPoolTemplate(tpl *fleetcontrol.PoolTemplate) bool {
	if tpl == nil || strings.TrimSpace(tpl.ID) == "" || strings.TrimSpace(tpl.Name) == "" || utf8.RuneCountInString(tpl.Name) > 64 {
		return false
	}
	if len(tpl.Pools) == 0 || len(tpl.Pools) > 3 {
		return false
	}
	for _, p := range tpl.Pools {
		if strings.TrimSpace(p.URL) == "" || len(p.URL) > 300 || len(p.UserTemplate) > 256 || len(p.Pass) > 256 {
			return false
		}
	}
	return true
}

func newPoolTemplateID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "pt_" + hex.EncodeToString(buf), nil
}

func (a *ControlAgent) poolTemplateSnapshot() []*fleetcontrol.PoolTemplate {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*fleetcontrol.PoolTemplate, 0, len(a.poolTemplates))
	for _, tpl := range a.poolTemplates {
		cp := *tpl
		cp.Pools = append([]fleetcontrol.PoolSlot(nil), tpl.Pools...)
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (a *ControlAgent) poolTemplateSummaries() []fleetcontrol.PoolTemplateSummary {
	all := a.poolTemplateSnapshot()
	out := make([]fleetcontrol.PoolTemplateSummary, 0, len(all))
	for _, tpl := range all {
		out = append(out, fleetcontrol.PoolTemplateSummary{ID: tpl.ID, Name: tpl.Name})
	}
	return out
}

type poolTemplateSlotView struct {
	URL          string `json:"url"`
	UserTemplate string `json:"user_template,omitempty"`
	PassSet      bool   `json:"pass_set"`
	KeepIfEmpty  bool   `json:"keep_if_empty,omitempty"`
}

type poolTemplateView struct {
	ID    string                 `json:"id"`
	Name  string                 `json:"name"`
	Pools []poolTemplateSlotView `json:"pools"`
}

// PoolTemplateViews returns local configuration without ever echoing a saved
// pool password back to the browser.
func (a *ControlAgent) PoolTemplateViews() []poolTemplateView {
	all := a.poolTemplateSnapshot()
	out := make([]poolTemplateView, 0, len(all))
	for _, tpl := range all {
		v := poolTemplateView{ID: tpl.ID, Name: tpl.Name}
		for _, p := range tpl.Pools {
			v.Pools = append(v.Pools, poolTemplateSlotView{URL: p.URL, UserTemplate: p.UserTemplate, PassSet: p.Pass != "", KeepIfEmpty: p.KeepIfEmpty})
		}
		out = append(out, v)
	}
	return out
}

func (a *ControlAgent) SavePoolTemplate(tpl fleetcontrol.PoolTemplate) (*fleetcontrol.PoolTemplate, error) {
	tpl.ID = strings.TrimSpace(tpl.ID)
	tpl.Name = fleetcontrol.CleanText(tpl.Name, 64)
	if tpl.ID == "" {
		id, err := newPoolTemplateID()
		if err != nil {
			return nil, fmt.Errorf("生成矿池模板标识失败: %w", err)
		}
		tpl.ID = id
	}
	if !strings.HasPrefix(tpl.ID, "pt_") || len(tpl.ID) > 64 {
		return nil, fmt.Errorf("矿池模板标识无效")
	}
	if len(tpl.Pools) == 0 || len(tpl.Pools) > 3 {
		return nil, fmt.Errorf("矿池模板需包含 1–3 个矿池槽位")
	}
	cleaned := make([]fleetcontrol.PoolSlot, 0, len(tpl.Pools))
	for i, p := range tpl.Pools {
		p.URL = strings.TrimSpace(p.URL)
		p.UserTemplate = strings.TrimSpace(p.UserTemplate)
		if p.URL == "" || len(p.URL) > 300 || len(p.UserTemplate) > 256 || len(p.Pass) > 256 {
			return nil, fmt.Errorf("第 %d 个矿池槽位参数无效", i+1)
		}
		cleaned = append(cleaned, p)
	}
	tpl.Pools = cleaned
	if !validPoolTemplate(&tpl) {
		return nil, fmt.Errorf("矿池模板名称或内容无效")
	}
	a.mu.Lock()
	if old := a.poolTemplates[tpl.ID]; old != nil {
		for i := range tpl.Pools {
			if tpl.Pools[i].Pass == "" && i < len(old.Pools) {
				tpl.Pools[i].Pass = old.Pools[i].Pass
			}
		}
	}
	tplCopy := tpl
	tplCopy.Pools = append([]fleetcontrol.PoolSlot(nil), tpl.Pools...)
	a.poolTemplates[tpl.ID] = &tplCopy
	err := saveControlPoolTemplates(a.poolTemplatePath, a.poolTemplates)
	if err != nil {
		a.mu.Unlock()
		return nil, err
	}
	a.mu.Unlock()
	a.wake()
	out := &tplCopy
	return out, nil
}

func (a *ControlAgent) DeletePoolTemplate(id string) error {
	id = strings.TrimSpace(id)
	a.mu.Lock()
	if a.poolTemplates[id] == nil {
		a.mu.Unlock()
		return fmt.Errorf("未找到该矿池模板")
	}
	old := a.poolTemplates[id]
	delete(a.poolTemplates, id)
	if err := saveControlPoolTemplates(a.poolTemplatePath, a.poolTemplates); err != nil {
		a.poolTemplates[id] = old
		a.mu.Unlock()
		return err
	}
	a.mu.Unlock()
	a.wake()
	return nil
}
