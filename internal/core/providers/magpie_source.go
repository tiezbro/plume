// magpie_source.go 将本地 Magpie 网关适配为可双向读写的托管 ProviderSource，并提供断开回退原默认模型追踪。
package providers

import (
	"fmt"
	"strings"
	"sync"

	"plume/internal/core/llm"
	"plume/internal/core/llm/catalog"
	"plume/internal/core/providers/magpie"
)

// MagpieSource 以托管源形式把 magpie/credentials.json 接入供应商注册中心。
// 支持在设置页改名、启停、编辑 URL/Key/模型并原子写回，删除即断开清空 magpie 块，绝不污染主 providers.json。
type MagpieSource struct {
	dataDir string
}

// NewMagpieSource 创建绑定指定数据目录的 Magpie 托管源。
func NewMagpieSource(dataDir string) *MagpieSource {
	return &MagpieSource{dataDir: dataDir}
}

// ID 返回托管源标识 "magpie"。
func (m *MagpieSource) ID() string {
	return MagpieSourceID
}

// ResolveMagpieProviderModel 基于模型目录默认规格与 Magpie 网关声明的上下文/输出上限，解析单条模型的真实规格。
func ResolveMagpieProviderModel(baseURL string, gm magpie.Model) llm.ProviderModel {
	id := strings.TrimSpace(gm.ID)
	pm := catalog.DefaultProviderModel(baseURL, id)
	if strings.TrimSpace(gm.Name) != "" {
		pm.Name = strings.TrimSpace(gm.Name)
	}
	if gm.Context > 0 {
		pm.ContextWindow = gm.Context
	}
	if gm.MaxOutputTokens > 0 {
		pm.MaxOutputTokens = gm.MaxOutputTokens
	}
	if pm.ContextWindow <= 0 {
		pm.ContextWindow = llm.DefaultContextWindow
	}
	if pm.MaxOutputTokens <= 0 {
		pm.MaxOutputTokens = llm.DefaultMaxOutputTokens
	}
	if pm.MaxOutputTokens > pm.ContextWindow {
		pm.MaxOutputTokens = pm.ContextWindow
	}
	return pm
}

// List 读取 magpie/credentials.json；未连接时返回空列表。
func (m *MagpieSource) List() ([]llm.ProviderConfig, error) {
	gw, err := magpie.Read(m.dataDir)
	if err != nil {
		return nil, err
	}
	if !gw.Connected {
		return nil, nil
	}
	name := strings.TrimSpace(gw.Name)
	if name == "" {
		name = "Magpie"
	}
	api := llm.APIFormat(strings.TrimSpace(gw.API))
	if !llm.IsValidAPIFormat(api) {
		api = llm.APIAnthropicMessages
	}
	models := make([]llm.ProviderModel, 0, len(gw.Models))
	seen := map[string]bool{}
	for _, gm := range gw.Models {
		id := strings.TrimSpace(gm.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, ResolveMagpieProviderModel(gw.BaseURL, gm))
	}
	return []llm.ProviderConfig{{
		ID:        MagpieProviderID,
		Name:      name,
		API:       api,
		BaseURL:   gw.BaseURL,
		APIKey:    gw.APIKey,
		Enabled:   gw.IsEnabled(),
		Models:    models,
		ManagedBy: MagpieSourceID,
		HasKey:    strings.TrimSpace(gw.APIKey) != "",
	}}, nil
}

// Save 将设置页对 Magpie 供应商的修改原子写回 magpie/credentials.json，保留原 defaultModel 与未知键。
func (m *MagpieSource) Save(p llm.ProviderConfig) error {
	if p.ID != MagpieProviderID {
		return fmt.Errorf("magpie source cannot save provider %q", p.ID)
	}
	prev, _ := magpie.Read(m.dataDir)
	apiKey := strings.TrimSpace(p.APIKey)
	if apiKey == "" {
		apiKey = strings.TrimSpace(prev.APIKey)
	}
	enabled := p.Enabled
	models := make([]magpie.Model, 0, len(p.Models))
	for _, pm := range p.Models {
		models = append(models, magpie.Model{
			ID:              pm.ModelID,
			Name:            pm.Name,
			Context:         pm.ContextWindow,
			MaxOutputTokens: pm.MaxOutputTokens,
		})
	}
	return magpie.Write(m.dataDir, magpie.Gateway{
		Connected:    true,
		Name:         p.Name,
		Enabled:      &enabled,
		API:          string(p.API),
		BaseURL:      p.BaseURL,
		APIKey:       apiKey,
		Models:       models,
		DefaultModel: prev.DefaultModel,
	})
}

// Remove 断开 Magpie 网关（清空 magpie 块并移除指向 magpie/ 的 defaultModel）。
func (m *MagpieSource) Remove(providerID string) error {
	if providerID != MagpieProviderID {
		return fmt.Errorf("magpie source cannot remove provider %q", providerID)
	}
	return magpie.Disconnect(m.dataDir)
}

// OnFailure Magpie 网关无订阅套餐自动暂停语义。
func (m *MagpieSource) OnFailure(string, llm.Failure) (bool, error) {
	return false, nil
}

// ModelRef 标识某个供应商下的具体模型。
type ModelRef struct {
	ProviderID string
	ModelID    string
}

// MagpieFallbackTracker 记录切入 Magpie 前用户原本使用的默认模型，
// 在 Magpie 断开时优先恢复原默认模型而非盲退列表首项。
type MagpieFallbackTracker struct {
	mu       sync.Mutex
	previous ModelRef
	hasPrev  bool
}

// RememberBeforeMagpie 在准备切到 Magpie 模型前记录用户原有的非 Magpie 默认模型。
func (t *MagpieFallbackTracker) RememberBeforeMagpie(current ModelRef) {
	if current.ProviderID == "" || current.ModelID == "" || current.ProviderID == MagpieProviderID {
		return
	}
	t.mu.Lock()
	t.previous = current
	t.hasPrev = true
	t.mu.Unlock()
}

// Clear 清除已记录的回退目标（当用户手动从 Magpie 切回其他模型时调用，避免未来断开误切）。
func (t *MagpieFallbackTracker) Clear() {
	t.mu.Lock()
	t.previous = ModelRef{}
	t.hasPrev = false
	t.mu.Unlock()
}

// Snapshot 返回当前记住的回退目标（供持久化到 preferences.json）。
func (t *MagpieFallbackTracker) Snapshot() (ModelRef, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.previous, t.hasPrev
}

// Restore 从持久化偏好恢复回退目标。
func (t *MagpieFallbackTracker) Restore(ref ModelRef) {
	if ref.ProviderID == "" || ref.ModelID == "" || ref.ProviderID == MagpieProviderID {
		t.Clear()
		return
	}
	t.mu.Lock()
	t.previous = ref
	t.hasPrev = true
	t.mu.Unlock()
}

// ResolveAfterDisconnect 在 Magpie 断开后解析应当恢复的默认模型：
// 若记录的原默认模型仍在 available 中则优先恢复并清除记录；否则返回 ok=false 由调用方按常规兜底。
func (t *MagpieFallbackTracker) ResolveAfterDisconnect(available []ModelRef) (ModelRef, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.hasPrev {
		return ModelRef{}, false
	}
	prev := t.previous
	t.previous = ModelRef{}
	t.hasPrev = false
	for _, ref := range available {
		if ref.ProviderID == prev.ProviderID && ref.ModelID == prev.ModelID {
			return prev, true
		}
	}
	return ModelRef{}, false
}
