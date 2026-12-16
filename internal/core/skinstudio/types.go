// Package skinstudio 提供 Plume 换肤工坊的领域模型、WCAG 对比度与 SkinToken 校验、
// CSS/OKLCH 颜色求值、12 套内置预设、持久化皮肤库以及 skin_studio_theme Agent 工具。
// 本包零 GUI/动效依赖，与主窗口渲染层严格解耦。
package skinstudio

import (
	"fmt"

	"plume/internal/core/skinstudio/background"
)

// ColorKeys 固定定义一套 Plume 数据皮肤所需的 12 个基础颜色角色顺序。
var ColorKeys = []string{
	"bgRoot",
	"bgMain",
	"bgSidebar",
	"bgElevated",
	"bgHover",
	"bgActive",
	"textPrimary",
	"textSecondary",
	"textTertiary",
	"accent",
	"accentDim",
	"border",
}

// SkinColors 存储一套皮肤的全部 12 个基础颜色（规范为大写 #RRGGBB）。
type SkinColors struct {
	BgRoot        string `json:"bgRoot"`
	BgMain        string `json:"bgMain"`
	BgSidebar     string `json:"bgSidebar"`
	BgElevated    string `json:"bgElevated"`
	BgHover       string `json:"bgHover"`
	BgActive      string `json:"bgActive"`
	TextPrimary   string `json:"textPrimary"`
	TextSecondary string `json:"textSecondary"`
	TextTertiary  string `json:"textTertiary"`
	Accent        string `json:"accent"`
	AccentDim     string `json:"accentDim"`
	Border        string `json:"border"`
}

// Backdrop 描述窗口外圈与停靠侧栏的 160° 斜向渐变底纹。
type Backdrop struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Skin 是可共享、可校验的声明式皮肤数据（不包含内部 ID 与 builtin 标记）。
type Skin struct {
	Name       string                     `json:"name"`
	Base       string                     `json:"base"`
	Colors     SkinColors                 `json:"colors"`
	Backdrop   *Backdrop                  `json:"backdrop,omitempty"`
	Tokens     map[string]string          `json:"tokens,omitempty"`
	Background *background.SkinBackground `json:"background,omitempty"`
	Markdown   *MarkdownSuggestion        `json:"markdown,omitempty"`
}

// MarkdownSuggestion 是皮肤库向应用层暴露的已验证阅读排版建议（与 pkg/uischema 防腐隔离）。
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

// MotionSuggestion 是皮肤库向应用层暴露的已验证只读交互动效建议（在 skinstudio 边界完成与 pkg/uischema 的防腐隔离）。
type MotionSuggestion struct {
	Preset        string
	SpeedPercent  int
	SurfaceRhythm string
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

// StudioSkin 是皮肤库内保存的完整作品条目（内置预设、外置插件只读皮肤或用户自定义作品）。
type StudioSkin struct {
	ID             string                     `json:"id"`
	Builtin        bool                       `json:"builtin"`
	PluginID       string                     `json:"pluginId,omitempty"`
	ManifestSkinID string                     `json:"-"`
	Name           string                     `json:"name"`
	Base           string                     `json:"base"`
	Colors         SkinColors                 `json:"colors"`
	Backdrop       *Backdrop                  `json:"backdrop,omitempty"`
	Tokens         map[string]string          `json:"tokens,omitempty"`
	Background     *background.SkinBackground `json:"background,omitempty"`
	Motion         *MotionSuggestion          `json:"-"`
	Markdown       *MarkdownSuggestion        `json:"markdown,omitempty"`
}

// ExternalMotionPreset 表示外部主题皮肤插件声明的一条只读交互动效建议（按 PluginID + SkinID 合并明暗变体）。
type ExternalMotionPreset struct {
	PluginID string
	SkinID   string
	SkinName string
	Motion   MotionSuggestion
}

// IsReadOnly 报告该皮肤是否为不可直接删除的内置预设或外部插件只读皮肤。
func (s StudioSkin) IsReadOnly() bool {
	return s.Builtin || s.PluginID != ""
}

func newCustomStudioSkin(id string, skin Skin) StudioSkin {
	return StudioSkin{
		ID:         id,
		Builtin:    false,
		Name:       skin.Name,
		Base:       skin.Base,
		Colors:     skin.Colors,
		Backdrop:   skin.Backdrop,
		Tokens:     skin.Tokens,
		Background: skin.Background.Clone(),
		Markdown:   skin.Markdown.Clone(),
	}
}

// ToSkin 剥离内部 id/builtin 字段，导出用于分享或复验的纯数据 Skin 副本。
func (s StudioSkin) ToSkin() Skin {
	out := Skin{
		Name:       s.Name,
		Base:       s.Base,
		Colors:     s.Colors,
		Background: s.Background.Clone(),
		Markdown:   s.Markdown.Clone(),
	}
	if s.Backdrop != nil {
		cp := *s.Backdrop
		out.Backdrop = &cp
	}
	if len(s.Tokens) > 0 {
		out.Tokens = make(map[string]string, len(s.Tokens))
		for k, v := range s.Tokens {
			out.Tokens[k] = v
		}
	}
	return out
}

// Clone 返回 StudioSkin 的深拷贝，确保外部调用方无法意外改写库内状态。
func (s StudioSkin) Clone() StudioSkin {
	out := s
	out.Background = s.Background.Clone()
	out.Motion = s.Motion.Clone()
	out.Markdown = s.Markdown.Clone()
	if s.Backdrop != nil {
		cp := *s.Backdrop
		out.Backdrop = &cp
	}
	if len(s.Tokens) > 0 {
		out.Tokens = make(map[string]string, len(s.Tokens))
		for k, v := range s.Tokens {
			out.Tokens[k] = v
		}
	}
	return out
}

// View 是皮肤库对外暴露的不可变快照。
type View struct {
	Skins    []StudioSkin `json:"skins"`
	ActiveID *string      `json:"activeId"`
}

// ActiveSkin 返回当前激活的作品；未应用工坊皮肤时 ok 为 false。
func (v View) ActiveSkin() (StudioSkin, bool) {
	if v.ActiveID == nil || *v.ActiveID == "" {
		return StudioSkin{}, false
	}
	for _, s := range v.Skins {
		if s.ID == *v.ActiveID {
			return s, true
		}
	}
	return StudioSkin{}, false
}

// ExternalMotionPresets 按 PluginID + ManifestSkinID 去重返回所有外部皮肤插件声明的合法交互动效建议。
// 同一皮肤的 Light/Dark 变体共享一条动效入口，名称自动剥离末尾 "(Light)"/"(Dark)" 后缀。
func (v View) ExternalMotionPresets() []ExternalMotionPreset {
	type key struct {
		pluginID string
		skinID   string
	}
	seen := make(map[key]struct{})
	var out []ExternalMotionPreset
	for _, s := range v.Skins {
		if s.PluginID == "" || s.ManifestSkinID == "" || s.Motion == nil {
			continue
		}
		if !s.Motion.Valid() {
			continue
		}
		k := key{pluginID: s.PluginID, skinID: s.ManifestSkinID}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ExternalMotionPreset{
			PluginID: s.PluginID,
			SkinID:   s.ManifestSkinID,
			SkinName: baseSkinDisplayName(s.Name),
			Motion:   *s.Motion.Clone(),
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

// ExternalMarkdownPresets 按 PluginID + ManifestSkinID 去重返回所有外部皮肤插件声明的合法阅读排版建议。
func (v View) ExternalMarkdownPresets() []ExternalMarkdownPreset {
	type key struct {
		pluginID string
		skinID   string
	}
	seen := make(map[key]struct{})
	var out []ExternalMarkdownPreset
	for _, s := range v.Skins {
		if s.PluginID == "" || s.ManifestSkinID == "" || s.Markdown == nil {
			continue
		}
		if !s.Markdown.Valid() {
			continue
		}
		k := key{pluginID: s.PluginID, skinID: s.ManifestSkinID}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ExternalMarkdownPreset{
			PluginID: s.PluginID,
			SkinID:   s.ManifestSkinID,
			SkinName: baseSkinDisplayName(s.Name),
			Markdown: *s.Markdown.Clone(),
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

// ErrorCode 是与旧版 skin-studio 对齐的稳定错误码，供 UI 与工具分别本地化解释。
type ErrorCode string

const (
	ErrInvalidSkin       ErrorCode = "invalidSkin"
	ErrInvalidName       ErrorCode = "invalidName"
	ErrInvalidBase       ErrorCode = "invalidBase"
	ErrInvalidColors     ErrorCode = "invalidColors"
	ErrInvalidTokens     ErrorCode = "invalidTokens"
	ErrInvalidBackdrop   ErrorCode = "invalidBackdrop"
	ErrInvalidBackground ErrorCode = "invalidBackground"
	ErrInvalidMarkdown   ErrorCode = "invalidMarkdown"
	ErrLowContrast       ErrorCode = "lowContrast"
	ErrMissingSkin       ErrorCode = "missingSkin"
	ErrNoCurrent         ErrorCode = "noCurrent"
	ErrBuiltinSkin       ErrorCode = "builtinSkin"
	ErrTooMany           ErrorCode = "tooMany"
	ErrInvalidLibrary    ErrorCode = "invalidLibrary"
)

// StudioError 包装稳定错误码，便于调用方精准映射到多语言文案。
type StudioError struct {
	Code  ErrorCode
	Cause error
}

func (e *StudioError) Error() string { return EnglishErrorText(e.Code) }
func (e *StudioError) Unwrap() error { return e.Cause }

func newCodeError(code ErrorCode, cause error) error {
	return &StudioError{Code: code, Cause: cause}
}

// ErrorCodeOf 从任意 error 中提取 StudioError 错误码；非工坊错误返回空串。
func ErrorCodeOf(err error) ErrorCode {
	for cur := err; cur != nil; {
		if se, ok := cur.(*StudioError); ok {
			return se.Code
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

// EnglishErrorText 返回供 AI 工具消费的标准英文错误描述。
func EnglishErrorText(code ErrorCode) string {
	switch code {
	case ErrInvalidSkin:
		return "A skin needs a name, base mode and 12 colors."
	case ErrInvalidName:
		return "Use a non-empty skin name of at most 80 characters."
	case ErrInvalidBase:
		return "The base mode must be light or dark."
	case ErrInvalidColors:
		return "Provide all 12 colors in #RRGGBB format."
	case ErrInvalidTokens:
		return "Optional tokens must use supported Plume SkinToken names with safe color, numeric, radius, or font values."
	case ErrInvalidBackdrop:
		return "The backdrop needs from and to colors in #RRGGBB format."
	case ErrInvalidBackground:
		return "The background image slot must be a valid base64 image data URL up to 5 MiB with valid fit, strength and effect."
	case ErrInvalidMarkdown:
		return "Optional markdown typography suggestion must use supported preset, inlineStyle, inlineTintPct (0-14), codeStyle, and lineHeightPct (145-195)."
	case ErrLowContrast:
		return "Text contrast must be at least 4.5:1 for primary, secondary, and code/inline-code text (composited over its background), and 3:1 for tertiary text."
	case ErrMissingSkin:
		return "This skin is no longer available. Refresh and try again."
	case ErrNoCurrent:
		return "Apply a Studio skin before saving a copy."
	case ErrBuiltinSkin:
		return "Built-in skins cannot be deleted."
	case ErrTooMany:
		return "You can save up to 200 custom skins. Remove unused skins first."
	case ErrInvalidLibrary:
		return "The skin library is damaged. The original file has not been overwritten."
	default:
		return fmt.Sprintf("skin studio error: %s", code)
	}
}
