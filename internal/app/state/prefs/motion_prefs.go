// motion_prefs.go 定义交互动效偏好的持久化模型（InteractionMotionPref）、可比较快照（MotionSnapshot）、
// 五级来源优先级解析、外部皮肤插件动效建议映射与卸载自动回退对账逻辑。
package prefs

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"

	"plume/internal/core/appearance"
	"plume/internal/ui/tokens/motion"
)

// MotionSource 标识当前交互动效配置的来源。
type MotionSource string

const (
	// MotionBuiltin 表示用户显式选用内置四套预设之一（清透 / 轻息 / 聚焦 / 瞬切）。
	MotionBuiltin MotionSource = "builtin"
	// MotionCustom 表示用户拥有并维护的独立自定义参数配置。
	MotionCustom MotionSource = "custom"
	// MotionPlugin 表示用户显式选用某外部主题皮肤插件声明的只读动效建议。
	MotionPlugin MotionSource = "plugin"
	// MotionSkin 表示用户主动开启「跟随当前激活皮肤」推荐动效（默认关闭）。
	MotionSkin MotionSource = "skin"
)

// MotionPluginRef 稳定标识某外部插件的某份皮肤声明（明暗变体共享同一动效来源）。
type MotionPluginRef struct {
	PluginID string `json:"pluginId"`
	SkinID   string `json:"skinId"`
}

// InteractionMotionPref 持久化用户交互动效来源、内置预设、自定义参数、插件引用与回退目标。
// 整个字段在 Preferences 中为 nil 时表示应用默认「清透」方案。
type InteractionMotionPref struct {
	Source      MotionSource       `json:"source"`
	Preset      motion.PresetID    `json:"preset"`
	Custom      *motion.Parameters `json:"custom,omitempty"`
	Plugin      *MotionPluginRef   `json:"plugin,omitempty"`
	LocalSource MotionSource       `json:"localSource"`
}

// MotionSnapshot 是无指针的严格可比较交互动效偏好快照，供 state.SettingsReactiveSignals 精确去重。
type MotionSnapshot struct {
	Source      MotionSource
	Preset      motion.PresetID
	HasCustom   bool
	Custom      motion.Parameters
	PluginID    string
	SkinID      string
	LocalSource MotionSource
}

// MotionDraftSnap 表示「设置 › 交互动效」页面拖动参数滑块期间的当前窗口实时草稿（仅内存、零落盘）。
type MotionDraftSnap struct {
	Active bool
	Params motion.Parameters
}

// MotionEffectiveMeta 描述当前实际生效动效的解析来源元数据，供设置页与外观跳转行展示。
type MotionEffectiveMeta struct {
	EffectiveSource MotionSource
	Preset          motion.PresetID
	PluginID        string
	SkinID          string
	SkinName        string
	Params          motion.Parameters
}

// DefaultInteractionMotion 返回默认「清透」交互动效偏好副本。
func DefaultInteractionMotion() InteractionMotionPref {
	return InteractionMotionPref{
		Source:      MotionBuiltin,
		Preset:      motion.PresetClear,
		LocalSource: MotionBuiltin,
	}
}

// Clone 返回 InteractionMotionPref 的深拷贝。
func (m *InteractionMotionPref) Clone() *InteractionMotionPref {
	if m == nil {
		return nil
	}
	cp := *m
	if m.Custom != nil {
		p := *m.Custom
		cp.Custom = &p
	}
	if m.Plugin != nil {
		ref := *m.Plugin
		cp.Plugin = &ref
	}
	return &cp
}

// Normalized 校验并归一化 InteractionMotionPref，确保来源、自定义参数、插件引用与回退目标合法一致。
func (m InteractionMotionPref) Normalized() InteractionMotionPref {
	if !m.Preset.Valid() {
		m.Preset = motion.PresetClear
	}
	if m.Custom != nil {
		normCustom := m.Custom.Normalized()
		m.Custom = &normCustom
	}
	if m.LocalSource != MotionCustom {
		m.LocalSource = MotionBuiltin
	}
	if m.LocalSource == MotionCustom && m.Custom == nil {
		m.LocalSource = MotionBuiltin
	}
	if m.Plugin != nil {
		m.Plugin.PluginID = strings.TrimSpace(m.Plugin.PluginID)
		m.Plugin.SkinID = strings.TrimSpace(m.Plugin.SkinID)
		if m.Plugin.PluginID == "" || m.Plugin.SkinID == "" {
			m.Plugin = nil
		}
	}
	switch m.Source {
	case MotionBuiltin:
	case MotionCustom:
		if m.Custom == nil {
			m.Source = MotionBuiltin
		}
	case MotionPlugin:
		if m.Plugin == nil {
			m.Source = m.LocalSource
		}
	case MotionSkin:
	default:
		m.Source = MotionBuiltin
	}
	return m
}

// Snapshot 将偏好转换为无指针可比较快照。
func (m InteractionMotionPref) Snapshot() MotionSnapshot {
	n := m.Normalized()
	snap := MotionSnapshot{
		Source:      n.Source,
		Preset:      n.Preset,
		LocalSource: n.LocalSource,
	}
	if n.Custom != nil {
		snap.HasCustom = true
		snap.Custom = *n.Custom
	}
	if n.Plugin != nil {
		snap.PluginID = n.Plugin.PluginID
		snap.SkinID = n.Plugin.SkinID
	}
	return snap
}

// ToPref 将纯值快照还原为可持久化的 InteractionMotionPref。
func (s MotionSnapshot) ToPref() InteractionMotionPref {
	out := InteractionMotionPref{
		Source:      s.Source,
		Preset:      s.Preset,
		LocalSource: s.LocalSource,
	}
	if s.HasCustom {
		cp := s.Custom
		out.Custom = &cp
	}
	if s.PluginID != "" && s.SkinID != "" {
		out.Plugin = &MotionPluginRef{PluginID: s.PluginID, SkinID: s.SkinID}
	}
	return out.Normalized()
}

// ParametersFromSkinMotion 将外部主题皮肤插件的受限三字段动效建议转换为宿主合法 Parameters。
// 保留插件允许区间（85–120）内的精确整数速度，不作额外步长二次量化。
func ParametersFromSkinMotion(spec appearance.MotionSuggestion) (motion.Parameters, bool) {
	if !spec.Valid() {
		return motion.Parameters{}, false
	}
	pid := motion.PresetID(spec.Preset)
	if !pid.Valid() {
		return motion.Parameters{}, false
	}
	params := motion.Preset(pid)
	if pid == motion.PresetInstant {
		return params, true
	}
	params.SpeedPercent = spec.SpeedPercent
	if spec.SurfaceRhythm != "" {
		params.SurfaceRhythm = motion.SurfaceRhythm(spec.SurfaceRhythm)
	}
	return params.Normalized(), true
}

// ResolveMotionSnapshot 严格按「辅助功能减少动态 > 用户自定义 > 显式内置/插件方案 > 跟随当前皮肤 > 默认清透」
// 解析当前窗口的运行时 motion.Profile 与来源元数据。
func ResolveMotionSnapshot(snap MotionSnapshot, skinView appearance.View, reduced bool) (motion.Profile, MotionEffectiveMeta) {
	p := snap.ToPref()
	localParams := motion.Preset(p.Preset)
	localMeta := MotionEffectiveMeta{
		EffectiveSource: MotionBuiltin,
		Preset:          p.Preset,
		Params:          localParams,
	}
	if p.LocalSource == MotionCustom && p.Custom != nil {
		localParams = p.Custom.Normalized()
		localMeta = MotionEffectiveMeta{
			EffectiveSource: MotionCustom,
			Preset:          localParams.Base,
			Params:          localParams,
		}
	}

	switch p.Source {
	case MotionCustom:
		if p.Custom != nil {
			cp := p.Custom.Normalized()
			return motion.Resolve(cp, reduced), MotionEffectiveMeta{
				EffectiveSource: MotionCustom,
				Preset:          cp.Base,
				Params:          cp,
			}
		}
	case MotionPlugin:
		if p.Plugin != nil {
			if ext, ok := skinView.FindExternalMotionPreset(p.Plugin.PluginID, p.Plugin.SkinID); ok {
				if params, valid := ParametersFromSkinMotion(ext.Motion); valid {
					return motion.Resolve(params, reduced), MotionEffectiveMeta{
						EffectiveSource: MotionPlugin,
						Preset:          params.Base,
						PluginID:        ext.PluginID,
						SkinID:          ext.SkinID,
						SkinName:        ext.SkinName,
						Params:          params,
					}
				}
			}
		}
		// 插件尚未加载或已卸载/声明非法时平滑回退至用户上一次本地方案。
		return motion.Resolve(localParams, reduced), localMeta
	case MotionSkin:
		if active, ok := skinView.ActiveSkin(); ok && active.Motion != nil {
			if params, valid := ParametersFromSkinMotion(*active.Motion); valid {
				return motion.Resolve(params, reduced), MotionEffectiveMeta{
					EffectiveSource: MotionSkin,
					Preset:          params.Base,
					PluginID:        active.PluginID,
					SkinID:          active.ManifestSkinID,
					SkinName:        active.Name,
					Params:          params,
				}
			}
		}
		return motion.Resolve(localParams, reduced), localMeta
	}

	params := motion.Preset(p.Preset)
	return motion.Resolve(params, reduced), MotionEffectiveMeta{
		EffectiveSource: MotionBuiltin,
		Preset:          p.Preset,
		Params:          params,
	}
}

// ResolvedInteractionMotion 返回归一化后的交互动效偏好值。
func (p Preferences) ResolvedInteractionMotion() InteractionMotionPref {
	if p.InteractionMotion == nil {
		return DefaultInteractionMotion()
	}
	return p.InteractionMotion.Normalized()
}

// MotionSnapshot 返回可比较的交互动效偏好快照。
func (p Preferences) MotionSnapshot() MotionSnapshot {
	return p.ResolvedInteractionMotion().Snapshot()
}

// SetInteractionMotion 写入归一化后的交互动效偏好；恢复至纯默认清透且无自定义记忆时置 nil 保持磁盘简洁。
func (p *Preferences) SetInteractionMotion(next InteractionMotionPref) {
	if p == nil {
		return
	}
	n := next.Normalized()
	if n.Source == MotionBuiltin && n.Preset == motion.PresetClear && n.Custom == nil && n.Plugin == nil {
		p.InteractionMotion = nil
		return
	}
	p.InteractionMotion = &n
}

// ResetInteractionMotion 恢复交互动效至默认「清透」，清除自定义覆盖与插件关联，但保留独立的 ReduceMotion 三态。
func (p *Preferences) ResetInteractionMotion() {
	if p == nil {
		return
	}
	p.InteractionMotion = nil
}

// ReconcileMotionPluginOwner 在指定外部插件完成皮肤热同步/停用/卸载后对账：
// 若用户正显式选用该插件的动效预设且该预设已移除，则自动恢复至 LocalSource 并清除失效 Plugin 引用。
func (p *Preferences) ReconcileMotionPluginOwner(owner string, skinView appearance.View) bool {
	if p == nil || p.InteractionMotion == nil {
		return false
	}
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return false
	}
	cur := p.InteractionMotion.Normalized()
	if cur.Source != MotionPlugin || cur.Plugin == nil || cur.Plugin.PluginID != owner {
		return false
	}
	if _, ok := skinView.FindExternalMotionPreset(cur.Plugin.PluginID, cur.Plugin.SkinID); ok {
		return false
	}
	cur.Source = cur.LocalSource
	cur.Plugin = nil
	p.SetInteractionMotion(cur)
	return true
}

// normalizeRawInteractionMotion 在读取偏好文件边界解析自定义参数时，以所选 Base 预设为底填充缺省字段再覆盖 JSON 明确值，
// 既保证老文件新增字段向后兼容，又完整保留位移 0、缩放 0、透明度 100% 等有效边界值。
func normalizeRawInteractionMotion(raw []byte, p *Preferences) {
	if p == nil || p.InteractionMotion == nil {
		return
	}
	var env struct {
		InteractionMotion *struct {
			Custom json.RawMessage `json:"custom"`
		} `json:"interactionMotion"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.InteractionMotion != nil && len(env.InteractionMotion.Custom) > 0 {
		var baseProbe struct {
			Base motion.PresetID `json:"base"`
		}
		_ = json.Unmarshal(env.InteractionMotion.Custom, &baseProbe)
		baseID := baseProbe.Base
		if !baseID.Valid() {
			baseID = motion.PresetClear
		}
		seeded := motion.Preset(baseID)
		if err := json.Unmarshal(env.InteractionMotion.Custom, &seeded); err == nil {
			norm := seeded.Normalized()
			p.InteractionMotion.Custom = &norm
		}
	}
	norm := p.InteractionMotion.Normalized()
	p.InteractionMotion = &norm
}

// BindWindowMotion 为当前窗口上下文绑定零重建交互动效 Profile 读取器（封装对 motion.Bind 的跨层调用）。
func BindWindowMotion(
	readSnap func() MotionSnapshot,
	readDraft func() MotionDraftSnap,
	readSkinView func() appearance.View,
	readReduced func() bool,
) {
	profMemo := ui.NewMemo(func() motion.Profile {
		reduced := readReduced != nil && readReduced()
		if readDraft != nil {
			if draft := readDraft(); draft.Active {
				return motion.Resolve(draft.Params, reduced)
			}
		}
		var snap MotionSnapshot
		if readSnap != nil {
			snap = readSnap()
		}
		var skinView appearance.View
		if readSkinView != nil {
			skinView = readSkinView()
		}
		prof, _ := ResolveMotionSnapshot(snap, skinView, reduced)
		return prof
	})
	motion.Bind(profMemo)
}
