// preferences_plugins.go 定义内置插件启停持久化、历史插件设置消费访问器以及双会话分屏比例归一化方法。
package prefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strings"
)

const (
	// SplitViewMigratedPluginID 是旧内置分屏插件在 Plugins 持久化表中的历史键名，仅用于一次性无损迁移。
	SplitViewMigratedPluginID = "plume.split-view"
	// NativeUIMigratedPluginID 是旧内置原生界面块插件在 Plugins 持久化表中的历史键名，仅用于一次性无损迁移。
	NativeUIMigratedPluginID = "plume.native-ui"
	// DefaultChatSplitRatio 是双会话分屏未配置时的默认左右宽度占比。
	DefaultChatSplitRatio float32 = 0.5
	// MinChatSplitRatio 是双会话分屏允许的最小左屏占比。
	MinChatSplitRatio float32 = 0.2
	// MaxChatSplitRatio 是双会话分屏允许的最大左屏占比。
	MaxChatSplitRatio float32 = 0.8
)

// IsSplitViewEnabled 返回是否启用双会话分屏舞台能力（缺省 nil 表示开启）。
func (p Preferences) IsSplitViewEnabled() bool {
	return p.SplitViewEnabled == nil || *p.SplitViewEnabled
}

// SetSplitViewEnabled 显式设置双会话分屏舞台开关状态。
func (p *Preferences) SetSplitViewEnabled(enabled bool) {
	if p == nil {
		return
	}
	p.SplitViewEnabled = BoolPtr(enabled)
}

// MigrateSplitViewPref 将历史 Plugins["plume.split-view"].Enabled 启停意图幂等一次性迁移至 SplitViewEnabled，
// 清理旧插件键并完整保留其他插件记录；仅当实际发生迁移或旧键清理时返回 true。
func (p *Preferences) MigrateSplitViewPref() bool {
	if p == nil || len(p.Plugins) == 0 {
		return false
	}
	old, ok := p.Plugins[SplitViewMigratedPluginID]
	if !ok {
		return false
	}
	if p.SplitViewEnabled == nil && old.Enabled != nil {
		p.SplitViewEnabled = BoolPtr(*old.Enabled)
	}
	delete(p.Plugins, SplitViewMigratedPluginID)
	if len(p.Plugins) == 0 {
		p.Plugins = nil
	}
	return true
}

// IsNativeUIEnabled 返回是否启用原生界面块（```ui）与 :followup 下一步建议能力（缺省 nil 表示开启）。
func (p Preferences) IsNativeUIEnabled() bool {
	return p.NativeUIEnabled == nil || *p.NativeUIEnabled
}

// SetNativeUIEnabled 显式设置原生界面块与 :followup 开关状态。
func (p *Preferences) SetNativeUIEnabled(enabled bool) {
	if p == nil {
		return
	}
	p.NativeUIEnabled = BoolPtr(enabled)
}

// MigrateNativeUIPref 将历史 Plugins["plume.native-ui"].Enabled 启停意图幂等一次性迁移至 NativeUIEnabled，
// 清理旧插件键并完整保留其他插件记录；仅当实际发生迁移或旧键清理时返回 true。
func (p *Preferences) MigrateNativeUIPref() bool {
	if p == nil || len(p.Plugins) == 0 {
		return false
	}
	old, ok := p.Plugins[NativeUIMigratedPluginID]
	if !ok {
		return false
	}
	if p.NativeUIEnabled == nil && old.Enabled != nil {
		p.NativeUIEnabled = BoolPtr(*old.Enabled)
	}
	delete(p.Plugins, NativeUIMigratedPluginID)
	if len(p.Plugins) == 0 {
		p.Plugins = nil
	}
	return true
}

// PluginPref 持久化单个插件的显式启停状态。
type PluginPref struct {
	Enabled *bool `json:"enabled,omitempty"`
}

// PluginEnabled 返回指定插件的持久化启停状态；未显式记录时回退到 defaultEnabled。
func (p Preferences) PluginEnabled(id string, defaultEnabled bool) bool {
	if len(p.Plugins) == 0 {
		return defaultEnabled
	}
	pref, ok := p.Plugins[strings.TrimSpace(id)]
	if !ok || pref.Enabled == nil {
		return defaultEnabled
	}
	return *pref.Enabled
}

// SetPluginEnabled 记录指定插件的显式启停状态。
func (p *Preferences) SetPluginEnabled(id string, enabled bool) {
	if p == nil {
		return
	}
	key := strings.TrimSpace(id)
	if key == "" {
		return
	}
	if p.Plugins == nil {
		p.Plugins = make(map[string]PluginPref)
	}
	cur := p.Plugins[key]
	cur.Enabled = BoolPtr(enabled)
	p.Plugins[key] = cur
}

// trimLegacyPluginSetting 去除首尾空白并过滤空切片与 JSON null；返回 nil 表示无有效载荷。
func trimLegacyPluginSetting(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return trimmed
}

// LegacyPluginSettings 返回当前内存中捕获的全部历史插件设置深拷贝。
func (p Preferences) LegacyPluginSettings() map[string]json.RawMessage {
	var out map[string]json.RawMessage
	for id, raw := range p.legacyPluginSettings {
		key := strings.TrimSpace(id)
		if key == "" {
			continue
		}
		cleaned := trimLegacyPluginSetting(raw)
		if len(cleaned) == 0 {
			continue
		}
		if out == nil {
			out = make(map[string]json.RawMessage)
		}
		out[key] = bytes.Clone(cleaned)
	}
	return out
}

// DecodeLegacyPluginSetting 按插件 ID 查找加载边界捕获的历史插件设置并反序列化到 dst。
// 不存在、为空或为 JSON null 时返回 (false, nil) 且保持 dst 原值；dst 为 nil 或反序列化失败时返回错误。
func (p Preferences) DecodeLegacyPluginSetting(id string, dst any) (bool, error) {
	if dst == nil {
		return false, errors.New("prefs: legacy plugin settings destination must not be nil")
	}
	key := strings.TrimSpace(id)
	if key == "" {
		return false, nil
	}
	raw := p.lookupLegacyPluginSetting(key)
	if len(raw) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return false, err
	}
	return true, nil
}

func (p Preferences) lookupLegacyPluginSetting(key string) json.RawMessage {
	if len(p.legacyPluginSettings) == 0 {
		return nil
	}
	if raw := trimLegacyPluginSetting(p.legacyPluginSettings[key]); len(raw) > 0 {
		return raw
	}
	for id, raw := range p.legacyPluginSettings {
		if strings.TrimSpace(id) != key {
			continue
		}
		if cleaned := trimLegacyPluginSetting(raw); len(cleaned) > 0 {
			return cleaned
		}
	}
	return nil
}

// ConsumeLegacyPluginSettings 返回全部历史插件设置的深拷贝并清空内存缓存与 Enabled 为 nil 的空条目，
// 须在调用方确认历史设置已全部写入插件 KV 后再调用，随后保存偏好即可将旧字段从磁盘彻底剥离。
func (p *Preferences) ConsumeLegacyPluginSettings() map[string]json.RawMessage {
	if p == nil {
		return nil
	}
	out := p.LegacyPluginSettings()
	p.legacyPluginSettings = nil
	for id, pref := range p.Plugins {
		if pref.Enabled == nil {
			delete(p.Plugins, id)
		}
	}
	if len(p.Plugins) == 0 {
		p.Plugins = nil
	}
	return out
}

type persistedPluginPref struct {
	Enabled  *bool           `json:"enabled,omitempty"`
	Settings json.RawMessage `json:"settings,omitempty"`
}

func (p Preferences) pendingLegacyPluginSettings() map[string]json.RawMessage {
	var pending map[string]json.RawMessage
	for id, raw := range p.legacyPluginSettings {
		key := strings.TrimSpace(id)
		if key == "" {
			continue
		}
		cleaned := trimLegacyPluginSetting(raw)
		if len(cleaned) == 0 || !json.Valid(cleaned) {
			continue
		}
		if pending == nil {
			pending = make(map[string]json.RawMessage)
		}
		pending[key] = bytes.Clone(cleaned)
	}
	return pending
}

// MarshalJSON 统一收敛全部偏好落盘序列化：在待迁入插件 KV 的旧设置尚未消费前，
// 自动将未迁移的 plugins.<id>.settings 与当前启用开关合并写出，防止加载回写或启动期任意 SavePreferences 提前覆盖原文件；
// 消费清空后退化为纯单轨 Preferences 序列化。
func (p Preferences) MarshalJSON() ([]byte, error) {
	type rawPreferences Preferences
	pending := p.pendingLegacyPluginSettings()
	if len(pending) == 0 {
		return json.Marshal(rawPreferences(p))
	}

	merged := make(map[string]persistedPluginPref, len(p.Plugins)+len(pending))
	for id, pref := range p.Plugins {
		key := strings.TrimSpace(id)
		if key == "" || pref.Enabled == nil {
			continue
		}
		// 若内存映射同时存在带空白键与规范键，规范键优先，避免落盘写出重复条目。
		if _, exists := merged[key]; !exists || id == key {
			merged[key] = persistedPluginPref{Enabled: pref.Enabled}
		}
	}
	for id, raw := range pending {
		entry := merged[id]
		entry.Settings = raw
		merged[id] = entry
	}

	base := rawPreferences(p)
	base.Plugins = nil
	type pendingPreferences struct {
		rawPreferences
		Plugins map[string]persistedPluginPref `json:"plugins,omitempty"`
	}
	return json.Marshal(pendingPreferences{
		rawPreferences: base,
		Plugins:        merged,
	})
}

// ResolvedChatSplitRatio 返回归一化后的双会话分屏比例：未配置或非法值回退 0.5，其余钳制到 [0.2, 0.8]。
func (p Preferences) ResolvedChatSplitRatio() float32 {
	r := float64(p.ChatSplitRatio)
	if math.IsNaN(r) || math.IsInf(r, 0) || p.ChatSplitRatio <= 0 {
		return DefaultChatSplitRatio
	}
	return min(max(p.ChatSplitRatio, MinChatSplitRatio), MaxChatSplitRatio)
}

// ChatBackgroundPrefs 持久化全局背景图配置（文件存于 <dataDir>/backgrounds/）。
type ChatBackgroundPrefs struct {
	File      string  `json:"file,omitempty"`
	Fit       string  `json:"fit,omitempty"`      // "cover" | "tile"
	Strength  float64 `json:"strength,omitempty"` // [0.05, 0.65]，默认 0.24
	Effect    string  `json:"effect,omitempty"`   // none|dither|ascii|halftone|scanlines|grid|haze
	OnNewChat *bool   `json:"onNewChat,omitempty"`
	InChat    *bool   `json:"inChat,omitempty"`
}

// GrainEnabled 返回是否开启全局磨砂质感层。
func (p Preferences) GrainEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(p.Grain), "grain")
}

// ChatBackgroundShowOnNewChat 返回背景图是否在新对话欢迎页显示（缺省开启）。
func (p Preferences) ChatBackgroundShowOnNewChat() bool {
	return p.ChatBackground == nil || p.ChatBackground.OnNewChat == nil || *p.ChatBackground.OnNewChat
}

// ChatBackgroundShowInChat 返回背景图是否在已有对话区显示（缺省开启）。
func (p Preferences) ChatBackgroundShowInChat() bool {
	return p.ChatBackground == nil || p.ChatBackground.InChat == nil || *p.ChatBackground.InChat
}

// WorktreeEnabledForProject 返回指定项目是否记忆了新对话默认开启工作树。
func (p Preferences) WorktreeEnabledForProject(projectID string) bool {
	if len(p.WorktreeByProject) == 0 || strings.TrimSpace(projectID) == "" {
		return false
	}
	return p.WorktreeByProject[strings.TrimSpace(projectID)]
}

// SetWorktreeForProject 记住或清除指定项目的新对话工作树开关偏好。
func (p *Preferences) SetWorktreeForProject(projectID string, enabled bool) {
	if p == nil {
		return
	}
	id := strings.TrimSpace(projectID)
	if id == "" {
		return
	}
	if !enabled {
		delete(p.WorktreeByProject, id)
		return
	}
	if p.WorktreeByProject == nil {
		p.WorktreeByProject = map[string]bool{}
	}
	p.WorktreeByProject[id] = true
}
