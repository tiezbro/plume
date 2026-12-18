// slots.go 定义 Plume 插件体系 v2 双层 UI 槽位枚举、HTML 视图规格、主题皮肤清单与回复文本改写规则。
package uischema

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/wJiaaa/plume/pkg/internal/strictjson"
)

// MaxMatchItems 等常量限定 HTML 视图卡片匹配规则条数与期望高度像素范围。
const (
	// MaxMatchItems 是 HTMLSurfaceSpec 的扩展名、语言与工具匹配白名单最大条目数。
	MaxMatchItems = 32
	// MinPreferredHeight 与 MaxPreferredHeight 限定 HTML 卡片期望高度像素区间。
	MinPreferredHeight = 60
	MaxPreferredHeight = 2400
	// MinSurfaceOrder 与 MaxSurfaceOrder 限定视图排序权重区间。
	MinSurfaceOrder = -10000
	MaxSurfaceOrder = 10000

	// MaxSkinTokens 是单个皮肤色板（light 或 dark）允许声明的最大 Token 数。
	MaxSkinTokens = 64
	// MaxSkinTokenKeyLen 是皮肤色板 Token 键名的最大 ASCII 长度。
	MaxSkinTokenKeyLen = 48
	// MaxDescriptionRunes 是皮肤描述文案的最大 Unicode 字符数。
	MaxDescriptionRunes = 512

	// MaxMatchPatternRunes 是 ReplyTransformRule 匹配模式的最大 Unicode 字符数。
	MaxMatchPatternRunes = 256
	// MaxReplaceRunes 是 ReplyTransformRule 替换模板的最大 Unicode 字符数。
	MaxReplaceRunes = 512
)

// SlotKind 表示 Plume 插件体系 v2 双层 UI 的槽位类型，分为隔离 HTML 大页槽位与原生轻槽位两类。
type SlotKind string

// HTML 大页槽位（经 plume-plugin-ui:// 安全 WebView 渲染）。
const (
	SlotPage             SlotKind = "page"
	SlotPanel            SlotKind = "panel"
	SlotSettings         SlotKind = "settings"
	SlotToolCard         SlotKind = "tool_card"
	SlotRequestCard      SlotKind = "request_card"
	SlotCodeBlock        SlotKind = "code_block"
	SlotDocumentViewer   SlotKind = "document_viewer"
	SlotAgentDelivery    SlotKind = "agent_delivery"
	SlotConversationCard SlotKind = "conversation_card"
)

// 原生轻槽位（由 MyGo 主渲染树零 WebView 绘制）。
const (
	SlotComposerItem    SlotKind = "composer_item"
	SlotComposerChip    SlotKind = "composer_chip"
	SlotComposerAbove   SlotKind = "composer_above"
	SlotSessionToolbar  SlotKind = "session_toolbar"
	SlotTurnFooter      SlotKind = "turn_footer"
	SlotReplyAction     SlotKind = "reply_action"
	SlotEnvSection      SlotKind = "environment_section"
	SlotSessionMark     SlotKind = "session_mark"
	SlotWelcomeLine     SlotKind = "welcome_line"
	SlotComposerHint    SlotKind = "composer_hint"
	SlotDeleteNote      SlotKind = "delete_note"
	SlotNativeSettings  SlotKind = "native_settings"
	SlotGeneralSettings SlotKind = "general_settings"
	SlotRailMeter       SlotKind = "rail_meter"
	SlotPageSidebar     SlotKind = "page_sidebar"
	SlotStartPaneItem   SlotKind = "start_pane_item"
	SlotSidebarFooter   SlotKind = "sidebar_footer_item"
	SlotModal           SlotKind = "modal"
)

// IsHTMLSurface 报告该槽位是否属于第一层隔离 HTML 大页槽位。
func (s SlotKind) IsHTMLSurface() bool {
	switch s {
	case SlotPage, SlotPanel, SlotSettings, SlotToolCard, SlotRequestCard,
		SlotCodeBlock, SlotDocumentViewer, SlotAgentDelivery, SlotConversationCard:
		return true
	default:
		return false
	}
}

// IsNativeSlot 报告该槽位是否属于第二层原生轻槽位。
func (s SlotKind) IsNativeSlot() bool {
	switch s {
	case SlotComposerItem, SlotComposerChip, SlotComposerAbove, SlotSessionToolbar,
		SlotTurnFooter, SlotReplyAction, SlotEnvSection, SlotSessionMark,
		SlotWelcomeLine, SlotComposerHint, SlotDeleteNote, SlotNativeSettings, SlotGeneralSettings,
		SlotRailMeter, SlotPageSidebar, SlotStartPaneItem, SlotSidebarFooter, SlotModal:
		return true
	default:
		return false
	}
}

// Valid 报告该槽位是否为受支持的 HTML 大页槽位或原生轻槽位。
func (s SlotKind) Valid() bool {
	return s.IsHTMLSurface() || s.IsNativeSlot()
}

// EnvPosition 表示 environment_section 原生轻槽位在会话环境卡片中的插入位置。
type EnvPosition string

// EnvPositionTop 等常量定义插件环境卡片在环境栏中的相对停靠位置。
const (
	EnvPositionTop         EnvPosition = "top"
	EnvPositionBeforeTools EnvPosition = "before_tools"
	EnvPositionAfterTools  EnvPosition = "after_tools"
	EnvPositionFooter      EnvPosition = "footer"
	EnvPositionInline      EnvPosition = "inline"
)

// Valid 报告环境卡片插入位置是否属于 5 类白名单枚举。
func (p EnvPosition) Valid() bool {
	switch p {
	case EnvPositionTop, EnvPositionBeforeTools, EnvPositionAfterTools, EnvPositionFooter, EnvPositionInline:
		return true
	default:
		return false
	}
}

// HTMLSurfaceSpec 描述插件清单中声明的单个隔离 HTML 视图槽位。
type HTMLSurfaceSpec struct {
	Slot            SlotKind `json:"slot"`
	ID              string   `json:"id"`
	Title           string   `json:"title"`
	Entry           string   `json:"entry"`
	Icon            string   `json:"icon,omitempty"`
	Extensions      []string `json:"extensions,omitempty"`
	Languages       []string `json:"languages,omitempty"`
	Tools           []string `json:"tools,omitempty"`
	Order           int      `json:"order,omitempty"`
	MultiInstance   bool     `json:"multiInstance,omitempty"`
	PreferredHeight int      `json:"preferredHeight,omitempty"`
}

// Validate 校验 HTMLSurfaceSpec 的槽位归属、入口路径、匹配白名单与尺寸/排序边界。
func (s HTMLSurfaceSpec) Validate() error {
	if !s.Slot.IsHTMLSurface() {
		return fmt.Errorf("html surface slot %q is not an HTML surface slot", s.Slot)
	}
	if !isValidID(s.ID) {
		return fmt.Errorf("invalid html surface id %q", s.ID)
	}
	if !isValidLabel(s.Title) {
		return fmt.Errorf("html surface %q: invalid title", s.ID)
	}
	if !isValidUIEntryPath(s.Entry) {
		return fmt.Errorf("html surface %q: invalid entry path %q (must be clean relative ui/*.html)", s.ID, s.Entry)
	}
	if s.Icon != "" && !isValidIcon(s.Icon) {
		return fmt.Errorf("html surface %q: invalid icon %q", s.ID, s.Icon)
	}
	if s.Order < MinSurfaceOrder || s.Order > MaxSurfaceOrder {
		return fmt.Errorf("html surface %q: order %d out of range [%d..%d]", s.ID, s.Order, MinSurfaceOrder, MaxSurfaceOrder)
	}
	if s.PreferredHeight != 0 && (s.PreferredHeight < MinPreferredHeight || s.PreferredHeight > MaxPreferredHeight) {
		return fmt.Errorf("html surface %q: preferredHeight %d out of range [%d..%d]", s.ID, s.PreferredHeight, MinPreferredHeight, MaxPreferredHeight)
	}
	if err := validateHTMLSurfaceMatchers(s); err != nil {
		return err
	}
	return nil
}

func validateHTMLSurfaceMatchers(s HTMLSurfaceSpec) error {
	if s.Slot == SlotDocumentViewer {
		if len(s.Extensions) == 0 {
			return fmt.Errorf("document_viewer %q requires at least one file extension", s.ID)
		}
	} else if len(s.Extensions) > 0 {
		return fmt.Errorf("html surface %q (%s) must not declare extensions", s.ID, s.Slot)
	}
	if s.Slot == SlotCodeBlock {
		if len(s.Languages) == 0 {
			return fmt.Errorf("code_block %q requires at least one fence language", s.ID)
		}
	} else if len(s.Languages) > 0 {
		return fmt.Errorf("html surface %q (%s) must not declare languages", s.ID, s.Slot)
	}
	if s.Slot == SlotToolCard {
		if len(s.Tools) == 0 {
			return fmt.Errorf("tool_card %q requires at least one tool matcher", s.ID)
		}
	} else if len(s.Tools) > 0 {
		return fmt.Errorf("html surface %q (%s) must not declare tools", s.ID, s.Slot)
	}
	if err := validateMatchList(s.ID, "extensions", s.Extensions, isValidFileExt); err != nil {
		return err
	}
	if err := validateMatchList(s.ID, "languages", s.Languages, isValidCodeLang); err != nil {
		return err
	}
	return validateMatchList(s.ID, "tools", s.Tools, isValidToolName)
}

func validateMatchList(id, field string, items []string, check func(string) bool) error {
	if len(items) > MaxMatchItems {
		return fmt.Errorf("html surface %q: %s exceeds %d items", id, field, MaxMatchItems)
	}
	seen := make(map[string]struct{}, len(items))
	for i, item := range items {
		if !check(item) {
			return fmt.Errorf("html surface %q: %s[%d] invalid value %q", id, field, i, item)
		}
		if _, dup := seen[item]; dup {
			return fmt.Errorf("html surface %q: duplicate %s entry %q", id, field, item)
		}
		seen[item] = struct{}{}
	}
	return nil
}

// SkinBackdropSpec 描述主题皮肤的窗口外圈底纹渐变与氛围特效。
type SkinBackdropSpec struct {
	From     string `json:"from"`
	To       string `json:"to"`
	DarkFrom string `json:"darkFrom,omitempty"`
	DarkTo   string `json:"darkTo,omitempty"`
	Angle    int    `json:"angle,omitempty"`
	Effect   string `json:"effect,omitempty"`
}

// Validate 校验皮肤外圈底纹的色值、角度与特效白名单。
func (b SkinBackdropSpec) Validate() error {
	if !isValidHexColor(b.From) {
		return fmt.Errorf("skin backdrop from must be a valid hex color")
	}
	if !isValidHexColor(b.To) {
		return fmt.Errorf("skin backdrop to must be a valid hex color")
	}
	if (b.DarkFrom == "") != (b.DarkTo == "") {
		return fmt.Errorf("skin backdrop darkFrom and darkTo must be set together")
	}
	if b.DarkFrom != "" && (!isValidHexColor(b.DarkFrom) || !isValidHexColor(b.DarkTo)) {
		return fmt.Errorf("skin backdrop darkFrom/darkTo must be valid hex colors")
	}
	if b.Angle < 0 || b.Angle > 360 {
		return fmt.Errorf("skin backdrop angle %d out of range [0..360]", b.Angle)
	}
	switch b.Effect {
	case "", "none", "gradient", "mesh", "grain":
		return nil
	default:
		return fmt.Errorf("unsupported skin backdrop effect %q", b.Effect)
	}
}

// SkinMotionSpec 描述外部主题皮肤插件在清单中零 IPC 声明的受限交互动效建议。
// 仅开放经过宿主白名单约束的预设、整体速度倍率与浮层节奏三项标量，不含脚本、任意曲线或辅助功能覆盖。
type SkinMotionSpec struct {
	Preset        string `json:"preset"`
	SpeedPercent  *int   `json:"speedPercent,omitempty"`
	SurfaceRhythm string `json:"surfaceRhythm,omitempty"`
}

// MinSkinMotionSpeedPercent 与 MaxSkinMotionSpeedPercent 限定皮肤插件允许声明的整体速度百分比范围。
const (
	MinSkinMotionSpeedPercent = 85
	MaxSkinMotionSpeedPercent = 120
)

// Clone 返回 SkinMotionSpec 的深拷贝，隔离内部指针字段。
func (m *SkinMotionSpec) Clone() *SkinMotionSpec {
	if m == nil {
		return nil
	}
	cp := *m
	if m.SpeedPercent != nil {
		v := *m.SpeedPercent
		cp.SpeedPercent = &v
	}
	return &cp
}

// EffectiveSpeedPercent 返回皮肤动效建议的有效整体速度百分比（缺省为 100）。
func (m SkinMotionSpec) EffectiveSpeedPercent() int {
	if m.SpeedPercent == nil {
		return 100
	}
	return *m.SpeedPercent
}

// Validate 校验皮肤动效建议的预设枚举、速度区间、浮层节奏与交叉约束。
func (m SkinMotionSpec) Validate() error {
	switch m.Preset {
	case "clear", "breathe", "focus", "instant":
	default:
		return fmt.Errorf("unsupported skin motion preset %q", m.Preset)
	}
	if m.Preset == "instant" {
		if m.SpeedPercent != nil {
			return fmt.Errorf("skin motion preset %q must not declare speedPercent", m.Preset)
		}
		if m.SurfaceRhythm != "" {
			return fmt.Errorf("skin motion preset %q must not declare surfaceRhythm", m.Preset)
		}
		return nil
	}
	if m.SpeedPercent != nil {
		if *m.SpeedPercent < MinSkinMotionSpeedPercent || *m.SpeedPercent > MaxSkinMotionSpeedPercent {
			return fmt.Errorf("skin motion speedPercent %d out of range [%d, %d]", *m.SpeedPercent, MinSkinMotionSpeedPercent, MaxSkinMotionSpeedPercent)
		}
	}
	switch m.SurfaceRhythm {
	case "", "quick", "standard", "soft":
		return nil
	default:
		return fmt.Errorf("unsupported skin motion surfaceRhythm %q", m.SurfaceRhythm)
	}
}

// SkinMarkdownSpec 描述插件皮肤可选声明的轻量阅读排版建议（白名单字段）。
// 仅在用户主动选择该插件排版或开启「跟随当前皮肤」时生效，严禁覆盖用户自定义设置。
type SkinMarkdownSpec struct {
	Preset        string `json:"preset"`
	InlineStyle   string `json:"inlineStyle,omitempty"`
	InlineTintPct *int   `json:"inlineTintPct,omitempty"`
	CodeStyle     string `json:"codeStyle,omitempty"`
	LineHeightPct *int   `json:"lineHeightPct,omitempty"`
}

// 皮肤插件允许声明的阅读排版数值边界（与内部 markdownstyle 契约保持一致）。
const (
	MinSkinMarkdownInlineTintPct = 0
	MaxSkinMarkdownInlineTintPct = 14
	MinSkinMarkdownLineHeightPct = 145
	MaxSkinMarkdownLineHeightPct = 195
)

// Clone 返回 SkinMarkdownSpec 的深拷贝，隔离内部指针字段。
func (m *SkinMarkdownSpec) Clone() *SkinMarkdownSpec {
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

// Validate 校验皮肤阅读排版建议的预设枚举、行内/代码块风格枚举、数值区间与交叉约束。
func (m SkinMarkdownSpec) Validate() error {
	switch m.Preset {
	case "airy", "codex", "minimal", "compact":
	default:
		return fmt.Errorf("unsupported skin markdown preset %q", m.Preset)
	}
	switch m.InlineStyle {
	case "", "none", "tint", "pill", "outline":
	default:
		return fmt.Errorf("unsupported skin markdown inlineStyle %q", m.InlineStyle)
	}
	if m.InlineTintPct != nil {
		v := *m.InlineTintPct
		if v < MinSkinMarkdownInlineTintPct || v > MaxSkinMarkdownInlineTintPct {
			return fmt.Errorf(
				"skin markdown inlineTintPct %d out of range [%d, %d]",
				v, MinSkinMarkdownInlineTintPct, MaxSkinMarkdownInlineTintPct,
			)
		}
		if m.InlineStyle == "none" && v != 0 {
			return fmt.Errorf("skin markdown inlineStyle %q must not declare non-zero inlineTintPct", m.InlineStyle)
		}
	}
	switch m.CodeStyle {
	case "", "card", "floating", "borderless", "terminal":
	default:
		return fmt.Errorf("unsupported skin markdown codeStyle %q", m.CodeStyle)
	}
	if m.LineHeightPct != nil {
		v := *m.LineHeightPct
		if v < MinSkinMarkdownLineHeightPct || v > MaxSkinMarkdownLineHeightPct {
			return fmt.Errorf(
				"skin markdown lineHeightPct %d out of range [%d, %d]",
				v, MinSkinMarkdownLineHeightPct, MaxSkinMarkdownLineHeightPct,
			)
		}
	}
	return nil
}

// SkinManifest 描述插件通过清单零 IPC 声明的主题皮肤色板、底纹、可选交互动效与阅读排版建议。
type SkinManifest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Light       map[string]string `json:"light,omitempty"`
	Dark        map[string]string `json:"dark,omitempty"`
	Backdrop    *SkinBackdropSpec `json:"backdrop,omitempty"`
	Motion      *SkinMotionSpec   `json:"motion,omitempty"`
	Markdown    *SkinMarkdownSpec `json:"markdown,omitempty"`
}

// DecodeSkinManifest 严格解码并校验主题皮肤清单：
// 使用 strictjson 递归拒绝重复键，对新增 motion 子对象强制大小写精确匹配、白名单字段与精确十进制整数校验，
// 同时保持对未声明 motion 的既有旧皮肤清单完全向后兼容。
func DecodeSkinManifest(raw []byte) (SkinManifest, error) {
	root, err := strictjson.Parse(raw, MaxJSONDepth)
	if err != nil {
		return SkinManifest{}, fmt.Errorf("skin json: %w", err)
	}
	if root.Kind != strictjson.KindObject {
		return SkinManifest{}, fmt.Errorf("skin json must be an object")
	}
	var motionSpec *SkinMotionSpec
	if mn := root.Get("motion"); mn != nil {
		if mn.Kind == strictjson.KindNull {
			return SkinManifest{}, fmt.Errorf("skin motion must not be null")
		}
		if err := mn.CheckObjectFields([]string{"preset"}, []string{"speedPercent", "surfaceRhythm"}); err != nil {
			return SkinManifest{}, fmt.Errorf("skin motion: %w", err)
		}
		preset, err := mn.ReqString("preset")
		if err != nil {
			return SkinManifest{}, fmt.Errorf("skin motion: %w", err)
		}
		rhythm, err := mn.OptString("surfaceRhythm")
		if err != nil {
			return SkinManifest{}, fmt.Errorf("skin motion: %w", err)
		}
		spec := &SkinMotionSpec{
			Preset:        preset,
			SurfaceRhythm: rhythm,
		}
		if spNode := mn.Get("speedPercent"); spNode != nil {
			v, err := spNode.AsInt64()
			if err != nil {
				return SkinManifest{}, fmt.Errorf("skin motion speedPercent: %w", err)
			}
			iv := int(v)
			spec.SpeedPercent = &iv
		}
		if err := spec.Validate(); err != nil {
			return SkinManifest{}, err
		}
		motionSpec = spec
	}
	var markdownSpec *SkinMarkdownSpec
	if md := root.Get("markdown"); md != nil {
		if md.Kind == strictjson.KindNull {
			return SkinManifest{}, fmt.Errorf("skin markdown must not be null")
		}
		optFields := []string{"inlineStyle", "inlineTintPct", "codeStyle", "lineHeightPct"}
		if err := md.CheckObjectFields([]string{"preset"}, optFields); err != nil {
			return SkinManifest{}, fmt.Errorf("skin markdown: %w", err)
		}
		preset, err := md.ReqString("preset")
		if err != nil {
			return SkinManifest{}, fmt.Errorf("skin markdown: %w", err)
		}
		inlineStyle, err := md.OptString("inlineStyle")
		if err != nil {
			return SkinManifest{}, fmt.Errorf("skin markdown: %w", err)
		}
		codeStyle, err := md.OptString("codeStyle")
		if err != nil {
			return SkinManifest{}, fmt.Errorf("skin markdown: %w", err)
		}
		spec := &SkinMarkdownSpec{
			Preset:      preset,
			InlineStyle: inlineStyle,
			CodeStyle:   codeStyle,
		}
		if tintNode := md.Get("inlineTintPct"); tintNode != nil {
			v, err := tintNode.AsInt64()
			if err != nil {
				return SkinManifest{}, fmt.Errorf("skin markdown inlineTintPct: %w", err)
			}
			iv := int(v)
			spec.InlineTintPct = &iv
		}
		if lhNode := md.Get("lineHeightPct"); lhNode != nil {
			v, err := lhNode.AsInt64()
			if err != nil {
				return SkinManifest{}, fmt.Errorf("skin markdown lineHeightPct: %w", err)
			}
			iv := int(v)
			spec.LineHeightPct = &iv
		}
		if err := spec.Validate(); err != nil {
			return SkinManifest{}, err
		}
		markdownSpec = spec
	}
	// 拒绝大小写变体伪装的 motion/markdown 键（避免宽松 json.Unmarshal 静默吞并如 "Motion"/"Markdown"）。
	for _, f := range root.Fields {
		if f.Key != "motion" && equalFoldASCII(f.Key, "motion") {
			return SkinManifest{}, fmt.Errorf("skin motion key must be exact lowercase %q, got %q", "motion", f.Key)
		}
		if f.Key != "markdown" && equalFoldASCII(f.Key, "markdown") {
			return SkinManifest{}, fmt.Errorf("skin markdown key must be exact lowercase %q, got %q", "markdown", f.Key)
		}
	}
	var sm SkinManifest
	if err := json.Unmarshal(raw, &sm); err != nil {
		return SkinManifest{}, err
	}
	sm.Motion = motionSpec
	sm.Markdown = markdownSpec
	if err := sm.Validate(); err != nil {
		return SkinManifest{}, err
	}
	return sm, nil
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// Validate 校验主题皮肤的标识、文案、色板 Token 键名/hex 色值、底纹与可选交互动效建议。
func (s SkinManifest) Validate() error {
	if !isValidID(s.ID) {
		return fmt.Errorf("invalid skin id %q", s.ID)
	}
	if !isValidLabel(s.Name) {
		return fmt.Errorf("skin %q: invalid name", s.ID)
	}
	if s.Description != "" {
		if !isValidBoundedText(s.Description, MaxDescriptionRunes, false) {
			return fmt.Errorf("skin %q: invalid description", s.ID)
		}
	}
	if len(s.Light) == 0 && len(s.Dark) == 0 {
		return fmt.Errorf("skin %q must define light or dark tokens", s.ID)
	}
	if err := validateSkinTokens(s.ID, "light", s.Light); err != nil {
		return err
	}
	if err := validateSkinTokens(s.ID, "dark", s.Dark); err != nil {
		return err
	}
	if s.Backdrop != nil {
		if err := s.Backdrop.Validate(); err != nil {
			return fmt.Errorf("skin %q: %w", s.ID, err)
		}
	}
	if s.Motion != nil {
		if err := s.Motion.Validate(); err != nil {
			return fmt.Errorf("skin %q: %w", s.ID, err)
		}
	}
	if s.Markdown != nil {
		if err := s.Markdown.Validate(); err != nil {
			return fmt.Errorf("skin %q: %w", s.ID, err)
		}
	}
	return nil
}

func validateSkinTokens(skinID, mode string, tokens map[string]string) error {
	if len(tokens) > MaxSkinTokens {
		return fmt.Errorf("skin %q: %s tokens exceed %d entries", skinID, mode, MaxSkinTokens)
	}
	for k, v := range tokens {
		if !isValidSkinTokenKey(k) {
			return fmt.Errorf("skin %q: invalid %s token key %q", skinID, mode, k)
		}
		if !isValidHexColor(v) {
			return fmt.Errorf("skin %q: %s token %q has invalid hex color %q", skinID, mode, k, v)
		}
	}
	return nil
}

// ReplyTransformScope 表示零 IPC 回复文本改写规则的作用域。
type ReplyTransformScope string

// ReplyScopeAll、ReplyScopeProse 与 ReplyScopeCode 定义回复渲染变换的作用范围。
const (
	ReplyScopeAll   ReplyTransformScope = "all"
	ReplyScopeProse ReplyTransformScope = "prose"
	ReplyScopeCode  ReplyTransformScope = "code"
)

// Valid 报告回复文本改写作用域是否合法。
func (s ReplyTransformScope) Valid() bool {
	switch s {
	case ReplyScopeAll, ReplyScopeProse, ReplyScopeCode:
		return true
	default:
		return false
	}
}

// ReplyTransformRule 描述插件清单中声明的零 IPC 本地安全回复文本改写规则。
type ReplyTransformRule struct {
	ID      string              `json:"id"`
	Match   string              `json:"match"`
	Replace string              `json:"replace"`
	Scope   ReplyTransformScope `json:"scope,omitempty"`
}

// EffectiveScope 返回规则的生效作用域（缺省为 prose，避免误改围栏代码块）。
func (r ReplyTransformRule) EffectiveScope() ReplyTransformScope {
	if r.Scope == "" {
		return ReplyScopeProse
	}
	return r.Scope
}

// Validate 校验回复改写规则的 ID、线性时间 RE2 模式、替换文案与作用域。
func (r ReplyTransformRule) Validate() error {
	if !isValidID(r.ID) {
		return fmt.Errorf("invalid reply transform id %q", r.ID)
	}
	if r.Match == "" || !isValidBoundedText(r.Match, MaxMatchPatternRunes, false) {
		return fmt.Errorf("reply transform %q: invalid match pattern", r.ID)
	}
	re, err := regexp.Compile(r.Match)
	if err != nil {
		return fmt.Errorf("reply transform %q: invalid regex: %w", r.ID, err)
	}
	if re.MatchString("") {
		return fmt.Errorf("reply transform %q: match pattern must not match empty string", r.ID)
	}
	if !isValidBoundedText(r.Replace, MaxReplaceRunes, true) {
		return fmt.Errorf("reply transform %q: invalid replace template", r.ID)
	}
	if r.Scope != "" && !r.Scope.Valid() {
		return fmt.Errorf("reply transform %q: unsupported scope %q", r.ID, r.Scope)
	}
	return nil
}
