package client

import (
	"errors"
	"strings"

	"aerotunnel/internal/gpucontrol"
)

// ListTemplates returns redacted previews only; wallet, pool password and
// unmasked pool URLs never leave the local gateway through this view.
func (g *GPUGateway) ListTemplates() []gpucontrol.TemplateRedactedPreview {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]gpucontrol.TemplateRedactedPreview, 0, len(g.templates))
	for _, t := range g.templates {
		out = append(out, t.Redacted())
	}
	return out
}

func (g *GPUGateway) TemplateSummaries() []gpucontrol.TemplateSummary {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]gpucontrol.TemplateSummary, 0, len(g.templates))
	for _, t := range g.templates {
		out = append(out, t.Summary())
	}
	return gpucontrol.NormalizeTemplateSummaries(out)
}

// SaveTemplate creates or updates a site-local miner template. When updating
// an existing template, a pool with KeepIfEmpty and an empty password keeps
// the previously stored password for the same slot.
func (g *GPUGateway) SaveTemplate(in gpucontrol.MinerTemplate) (gpucontrol.TemplateRedactedPreview, error) {
	in.TemplateID = strings.TrimSpace(in.TemplateID)
	in.Name = gpucontrol.CleanText(in.Name, 64)
	in.MinerKind = strings.ToLower(strings.TrimSpace(in.MinerKind))
	in.Coin = strings.ToUpper(gpucontrol.CleanText(in.Coin, 16))
	in.Algo = strings.TrimSpace(in.Algo)
	in.GPUBackend = strings.ToLower(strings.TrimSpace(in.GPUBackend))
	if in.TemplateID == "" {
		id, err := gpucontrol.NewRandomID("gmt_", 8)
		if err != nil {
			return gpucontrol.TemplateRedactedPreview{}, err
		}
		in.TemplateID = id
	}
	if !gpucontrol.ValidTemplateID(in.TemplateID) {
		return gpucontrol.TemplateRedactedPreview{}, errors.New("模板 ID 无效")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	idx := -1
	for i, old := range g.templates {
		if old.TemplateID == in.TemplateID {
			idx = i
			break
		}
	}
	if idx >= 0 {
		old := g.templates[idx]
		for i := range in.Pools {
			if !in.Pools[i].KeepIfEmpty || i >= len(old.Pools) {
				continue
			}
			// Sensitive pool fields are write-only in the edit UI. Empty values
			// on a KeepIfEmpty slot inherit the stored value before validation.
			if strings.TrimSpace(in.Pools[i].URL) == "" {
				in.Pools[i].URL = old.Pools[i].URL
			}
			if strings.TrimSpace(in.Pools[i].User) == "" {
				in.Pools[i].User = old.Pools[i].User
			}
			if in.Pools[i].Pass == "" {
				in.Pools[i].Pass = old.Pools[i].Pass
			}
		}
		// The simple edit form submits one pool slot; keep unedited backup
		// slots from the stored template instead of silently dropping them.
		if len(in.Pools) > 0 && len(in.Pools) < len(old.Pools) {
			in.Pools = append(in.Pools, old.Pools[len(in.Pools):]...)
		}
		if in.Threads == 0 && old.Threads > 0 {
			in.Threads = old.Threads
		}
	}
	if err := gpucontrol.ValidateMinerTemplate(in); err != nil {
		return gpucontrol.TemplateRedactedPreview{}, err
	}
	next := append([]gpucontrol.MinerTemplate(nil), g.templates...)
	if idx >= 0 {
		next[idx] = in
	} else {
		if len(next) >= gpucontrol.MaxTemplates {
			return gpucontrol.TemplateRedactedPreview{}, errors.New("模板数量超过上限")
		}
		next = append(next, in)
	}
	if err := saveGPUTemplates(g.templateFile, next); err != nil {
		return gpucontrol.TemplateRedactedPreview{}, errors.New("保存 GPU 模板库失败")
	}
	g.templates = next
	return in.Redacted(), nil
}

func (g *GPUGateway) DeleteTemplate(templateID string) error {
	templateID = strings.TrimSpace(templateID)
	if !gpucontrol.ValidTemplateID(templateID) {
		return errors.New("模板 ID 无效")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	next := make([]gpucontrol.MinerTemplate, 0, len(g.templates))
	found := false
	for _, t := range g.templates {
		if t.TemplateID == templateID {
			found = true
			continue
		}
		next = append(next, t)
	}
	if !found {
		return errors.New("模板不存在")
	}
	if err := saveGPUTemplates(g.templateFile, next); err != nil {
		return errors.New("保存 GPU 模板库失败")
	}
	g.templates = next
	return nil
}

func (g *GPUGateway) templateByID(templateID string) (gpucontrol.MinerTemplate, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, t := range g.templates {
		if t.TemplateID == templateID {
			return t, true
		}
	}
	return gpucontrol.MinerTemplate{}, false
}
