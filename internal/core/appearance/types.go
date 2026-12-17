// types.go 定义宿主外观底座的强类型领域模型：来源枚举、目录状态、已解析皮肤、静态皮肤、激活态快照与错误码。
package appearance

import (
	"fmt"
	"strings"

	"plume/internal/core/appearance/background"
)

// OverrideSourceKind 表示当前生效外观覆写的来源轨道。
type OverrideSourceKind string

const (
	// SourceNone 表示未激活任何皮肤或运行期覆写，使用宿主偏好默认外观。
	SourceNone OverrideSourceKind = "none"
	// SourceStatic 表示当前生效外观来自宿主静态注册表中的第三方 manifest 皮肤。
	SourceStatic OverrideSourceKind = "static"
	// SourceRuntime 表示当前生效外观来自外部插件经 appearance.write 写入的运行期覆写。
	SourceRuntime OverrideSourceKind = "runtime"
)

// CatalogState 表示外部插件目录扫描的生命周期阶段，用于冷启动对账防误清。
type CatalogState string

const (
	// CatalogPending 表示启动期外部插件目录尚未完成首次扫描，保留磁盘持久化快照。
	CatalogPending CatalogState = "pending"
	// CatalogReady 表示外部插件目录已就绪，可安全核对属主插件存活状态。
	CatalogReady CatalogState = "ready"
	// CatalogFailed 表示外部插件目录扫描失败，保留上次合法快照且不覆写磁盘。
	CatalogFailed CatalogState = "failed"
)

// BuiltinStudioOwner 是 PR-1 至 PR-5 过渡期内临时内置工坊写入运行期覆写时使用的保留属主标识（PR-6 移除）。
const BuiltinStudioOwner = "builtin.skin-studio"

// MotionSuggestion 是皮肤向应用层暴露的已验证只读交互动效建议（在 L1 边界完成与 pkg/uischema 的防腐隔离）。
type MotionSuggestion struct {
	Preset        string `json:"preset"`
	SpeedPercent  int    `json:"speedPercent,omitempty"`
	SurfaceRhythm string `json:"surfaceRhythm,omitempty"`
}

// Clone 返回 MotionSuggestion 的深拷贝。
func (m *MotionSuggestion) Clone() *MotionSuggestion {
	if m == nil {
		return nil
	}
	cp := *m
	return &cp
}

// Valid 报告交互动效建议是否落于宿主允许的白名单预设、速度区间与浮层节奏内。
func (m MotionSuggestion) Valid() bool {
	switch m.Preset {
	case "clear", "breathe", "focus":
	case "instant":
		return (m.SpeedPercent == 0 || m.SpeedPercent == 100) && m.SurfaceRhythm == ""
	default:
		return false
	}
	if m.SpeedPercent < 85 || m.SpeedPercent > 120 {
		return false
	}
	switch m.SurfaceRhythm {
	case "", "quick", "standard", "soft":
		return true
	default:
		return false
	}
}

// ExternalMotionPreset 表示外部主题皮肤插件声明的一条只读交互动效建议（按 PluginID + SkinID 合并明暗变体）。
type ExternalMotionPreset struct {
	PluginID string
	SkinID   string
	SkinName string
	Motion   MotionSuggestion
}

// MarkdownSuggestion 是皮肤向应用层暴露的已验证只读阅读排版建议（在 L1 边界完成与 pkg/uischema 的防腐隔离）。
type MarkdownSuggestion struct {
	Preset        string `json:"preset"`
	InlineStyle   string `json:"inlineStyle,omitempty"`
	InlineTintPct *int   `json:"inlineTintPct,omitempty"`
	CodeStyle     string `json:"codeStyle,omitempty"`
	LineHeightPct *int   `json:"lineHeightPct,omitempty"`
}

// Clone 返回 MarkdownSuggestion 的深拷贝。
func (m *MarkdownSuggestion) Clone() *MarkdownSuggestion {
	if m == nil {
		return nil
	}
	cp := *m
	if m.InlineTintPct != nil {
		v := *m.InlineTintPct
		cp.InlineTintPct = &v
	}
	if m.LineHeightPct != nil {
		v := *m.LineHeightPct
		cp.LineHeightPct = &v
	}
	return &cp
}

// Valid 报告阅读排版建议是否落于宿主允许的白名单预设、枚举与数值区间内。
func (m MarkdownSuggestion) Valid() bool {
	switch m.Preset {
	case "airy", "codex", "minimal", "compact":
	default:
		return false
	}
	switch m.InlineStyle {
	case "", "none", "tint", "pill", "outline":
	default:
		return false
	}
	if m.InlineTintPct != nil {
		v := *m.InlineTintPct
		if v < 0 || v > 14 {
			return false
		}
		if m.InlineStyle == "none" && v != 0 {
			return false
		}
	}
	switch m.CodeStyle {
	case "", "card", "floating", "borderless", "terminal":
	default:
		return false
	}
	if m.LineHeightPct != nil {
		v := *m.LineHeightPct
		if v < 145 || v > 195 {
			return false
		}
	}
	return true
}

// ExternalMarkdownPreset 表示外部主题皮肤插件声明的一条只读阅读排版建议（按 PluginID + SkinID 去重）。
type ExternalMarkdownPreset struct {
	PluginID string
	SkinID   string
	SkinName string
	Markdown MarkdownSuggestion
}

// RGBA 描述解析后的 8 位通道 sRGB 颜色。
type RGBA struct {
	R uint8
	G uint8
	B uint8
	A uint8
}

// ResolvedSkin 是经过宿主边界规范化与 WCAG 校验后的最终语义色板、圆角、外圈渐变与可选背景/动效建议。
type ResolvedSkin struct {
	ID             string                     `json:"id"`
	Name           string                     `json:"name"`
	Base           string                     `json:"base"` // "light" | "dark"
	PluginID       string                     `json:"pluginId,omitempty"`
	ManifestSkinID string                     `json:"manifestSkinId,omitempty"`
	Colors         map[string]string          `json:"colors"`
	BackdropFrom   string                     `json:"backdropFrom,omitempty"`
	BackdropTo     string                     `json:"backdropTo,omitempty"`
	RadiusBtn      *float32                   `json:"radiusBtn,omitempty"`
	RadiusCard     *float32                   `json:"radiusCard,omitempty"`
	CodeSize       *float32                   `json:"codeSize,omitempty"`
	CodeLineHeight *float32                   `json:"codeLineHeight,omitempty"`
	CodeTrackingEm *float32                   `json:"codeTrackingEm,omitempty"`
	Motion         *MotionSuggestion          `json:"motion,omitempty"`
	Markdown       *MarkdownSuggestion        `json:"markdown,omitempty"`
	Background     *background.SkinBackground `json:"background,omitempty"`
}

// Clone 返回 ResolvedSkin 的深拷贝，隔绝外部对 map 与指针字段的修改。
func (s ResolvedSkin) Clone() ResolvedSkin {
	out := s
	if len(s.Colors) > 0 {
		out.Colors = make(map[string]string, len(s.Colors))
		for k, v := range s.Colors {
			out.Colors[k] = v
		}
	}
	if s.RadiusBtn != nil {
		v := *s.RadiusBtn
		out.RadiusBtn = &v
	}
	if s.RadiusCard != nil {
		v := *s.RadiusCard
		out.RadiusCard = &v
	}
	if s.CodeSize != nil {
		v := *s.CodeSize
		out.CodeSize = &v
	}
	if s.CodeLineHeight != nil {
		v := *s.CodeLineHeight
		out.CodeLineHeight = &v
	}
	if s.CodeTrackingEm != nil {
		v := *s.CodeTrackingEm
		out.CodeTrackingEm = &v
	}
	out.Motion = s.Motion.Clone()
	out.Markdown = s.Markdown.Clone()
	out.Background = s.Background.Clone()
	return out
}

// StaticSkin 是外部插件经 manifest uiSlots[kind="skin"] 注册的只读静态皮肤条目。
type StaticSkin struct {
	ID             string       `json:"id"`
	PluginID       string       `json:"pluginId"`
	ManifestSkinID string       `json:"manifestSkinId"`
	Name           string       `json:"name"`
	Base           string       `json:"base"`
	Skin           ResolvedSkin `json:"skin"`
}

// Clone 返回 StaticSkin 的深拷贝。
func (s StaticSkin) Clone() StaticSkin {
	out := s
	out.Skin = s.Skin.Clone()
	return out
}

// ActiveState 描述宿主外观底座当前唯一生效的覆写状态快照。
type ActiveState struct {
	Source        OverrideSourceKind `json:"source"`
	OwnerPluginID string             `json:"ownerPluginId,omitempty"`
	Revision      uint64             `json:"revision"`
	Skin          *ResolvedSkin      `json:"skin,omitempty"`
}

// Clone 返回 ActiveState 的深拷贝。
func (s ActiveState) Clone() ActiveState {
	out := s
	if s.Skin != nil {
		cp := s.Skin.Clone()
		out.Skin = &cp
	}
	return out
}

// HasSkin 报告当前是否存在生效中的皮肤或运行期覆写。
func (s ActiveState) HasSkin() bool {
	return s.Source != SourceNone && s.Skin != nil
}

// CacheKey 返回包含来源、属主、皮肤 ID 与单调修订号的唯一缓存键，确保同 ID 连续更新色板即时刷新。
func (s ActiveState) CacheKey() string {
	if !s.HasSkin() {
		return ""
	}
	return fmt.Sprintf("%s:%s:%s#%d", s.Source, s.OwnerPluginID, s.Skin.ID, s.Revision)
}

// View 是宿主外观底座对外暴露的不可变完整快照。
type View struct {
	Active       ActiveState  `json:"active"`
	StaticSkins  []StaticSkin `json:"staticSkins,omitempty"`
	CatalogState CatalogState `json:"catalogState"`
}

// Clone 返回 View 的完整深拷贝。
func (v View) Clone() View {
	out := View{
		Active:       v.Active.Clone(),
		CatalogState: v.CatalogState,
	}
	if len(v.StaticSkins) > 0 {
		out.StaticSkins = make([]StaticSkin, len(v.StaticSkins))
		for i, sk := range v.StaticSkins {
			out.StaticSkins[i] = sk.Clone()
		}
	}
	return out
}

// ActiveSkin 返回当前激活的已解析皮肤及其启用标志。
func (v View) ActiveSkin() (ResolvedSkin, bool) {
	if !v.Active.HasSkin() {
		return ResolvedSkin{}, false
	}
	return v.Active.Skin.Clone(), true
}

// FindStaticSkin 按静态皮肤 ID 查找宿主静态皮肤注册表中的条目。
func (v View) FindStaticSkin(id string) (StaticSkin, bool) {
	for _, sk := range v.StaticSkins {
		if sk.ID == id {
			return sk.Clone(), true
		}
	}
	return StaticSkin{}, false
}

// ExternalMotionPresets 按 PluginID + ManifestSkinID 去重返回所有外部静态皮肤声明的合法交互动效建议。
func (v View) ExternalMotionPresets() []ExternalMotionPreset {
	type key struct {
		pluginID string
		skinID   string
	}
	seen := make(map[key]struct{})
	var out []ExternalMotionPreset
	for _, sk := range v.StaticSkins {
		if sk.PluginID == "" || sk.ManifestSkinID == "" || sk.Skin.Motion == nil {
			continue
		}
		if !sk.Skin.Motion.Valid() {
			continue
		}
		k := key{pluginID: sk.PluginID, skinID: sk.ManifestSkinID}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ExternalMotionPreset{
			PluginID: sk.PluginID,
			SkinID:   sk.ManifestSkinID,
			SkinName: baseSkinDisplayName(sk.Name),
			Motion:   *sk.Skin.Motion.Clone(),
		})
	}
	return out
}

// FindExternalMotionPreset 按插件 ID 与皮肤清单 ID 查找一条已加载的只读动效建议。
func (v View) FindExternalMotionPreset(pluginID, skinID string) (ExternalMotionPreset, bool) {
	for _, p := range v.ExternalMotionPresets() {
		if p.PluginID == pluginID && p.SkinID == skinID {
			return p, true
		}
	}
	return ExternalMotionPreset{}, false
}

// ExternalMarkdownPresets 按 PluginID + ManifestSkinID 去重返回所有外部静态皮肤声明的合法阅读排版建议。
func (v View) ExternalMarkdownPresets() []ExternalMarkdownPreset {
	type key struct {
		pluginID string
		skinID   string
	}
	seen := make(map[key]struct{})
	var out []ExternalMarkdownPreset
	for _, sk := range v.StaticSkins {
		if sk.PluginID == "" || sk.ManifestSkinID == "" || sk.Skin.Markdown == nil {
			continue
		}
		if !sk.Skin.Markdown.Valid() {
			continue
		}
		k := key{pluginID: sk.PluginID, skinID: sk.ManifestSkinID}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ExternalMarkdownPreset{
			PluginID: sk.PluginID,
			SkinID:   sk.ManifestSkinID,
			SkinName: baseSkinDisplayName(sk.Name),
			Markdown: *sk.Skin.Markdown.Clone(),
		})
	}
	return out
}

// FindExternalMarkdownPreset 按插件 ID 与皮肤清单 ID 查找一条已加载的只读阅读排版建议。
func (v View) FindExternalMarkdownPreset(pluginID, skinID string) (ExternalMarkdownPreset, bool) {
	for _, p := range v.ExternalMarkdownPresets() {
		if p.PluginID == pluginID && p.SkinID == skinID {
			return p, true
		}
	}
	return ExternalMarkdownPreset{}, false
}

func baseSkinDisplayName(name string) string {
	n := strings.TrimSpace(name)
	for _, suffix := range []string{" (Light)", " (Dark)"} {
		if strings.HasSuffix(n, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(n, suffix))
		}
	}
	return n
}

// ErrorCode 是外观底座对外暴露的稳定领域错误码。
type ErrorCode string

const (
	ErrInvalidSkin       ErrorCode = "invalidSkin"
	ErrInvalidName       ErrorCode = "invalidName"
	ErrInvalidBase       ErrorCode = "invalidBase"
	ErrInvalidColors     ErrorCode = "invalidColors"
	ErrInvalidBackdrop   ErrorCode = "invalidBackdrop"
	ErrInvalidBackground ErrorCode = "invalidBackground"
	ErrInvalidRadius     ErrorCode = "invalidRadius"
	ErrInvalidMarkdown   ErrorCode = "invalidMarkdown"
	ErrLowContrast       ErrorCode = "lowContrast"
	ErrMissingSkin       ErrorCode = "missingSkin"
	ErrInvalidStateFile  ErrorCode = "invalidStateFile"
)

// AppearanceError 包装稳定错误码与底层原因，便于网关和 UI 分别映射错误。
type AppearanceError struct {
	Code  ErrorCode
	Cause error
}

func (e *AppearanceError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("appearance %s: %v", e.Code, e.Cause)
	}
	return fmt.Sprintf("appearance %s", e.Code)
}

func (e *AppearanceError) Unwrap() error { return e.Cause }

func newCodeError(code ErrorCode, cause error) error {
	return &AppearanceError{Code: code, Cause: cause}
}

// ErrorCodeOf 从任意 error 中提取 AppearanceError 错误码；非外观错误返回空串。
func ErrorCodeOf(err error) ErrorCode {
	for cur := err; cur != nil; {
		if ae, ok := cur.(*AppearanceError); ok {
			return ae.Code
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := cur.(unwrapper)
		if !ok {
			return ""
		}
		cur = u.Unwrap()
	}
	return ""
}
