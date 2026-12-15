// Package primitive 提供 Plume L2 原子化组合式 UI 底座：
// ClickableBox（统一交互盒）、Surface（容器表面）、BackdropBlur（背景虚化）、Text（文本与安全扫光）与 FocusRing（键盘聚焦环）。
// 本包仅依赖 tokens/theme 与 tokens/motion，零业务状态依赖，供 atoms/action、atoms/feedback 与全部 molecules 统一组合复用。
// 本文件实现全站可点击交互区的统一五态底座 ClickableBox。
package primitive

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/tokens/motion"
	"plume/internal/ui/tokens/theme"
)

// BoxTone 定义可点击盒子的语义外观等级，统一管理常态/悬停/按压/激活/选中/禁用五态配色。
type BoxTone uint8

const (
	ToneGhost         BoxTone = iota // 透明底 → Hover CardHover → Press Elevated（菜单项/列表行/轻按钮）
	ToneSoft                         // Card 浅底 → Hover CardHover → Press Elevated
	ToneCard                         // Card 实底 + Line 描边
	ToneSecondary                    // CardHover 实底（次操作钮）
	ToneOutline                      // 透明底 + Line 描边
	TonePrimary                      // Ink 实底 + Shell 字（主按钮）
	ToneAccent                       // Accent 实底 + 可读强调前景
	ToneDanger                       // Danger 实底 + 独立可读前景
	ToneDangerGhost                  // 透明底 + Danger 字 → Hover Danger 柔和浅底（危险菜单项）
	ToneDangerOutline                // 透明底 + Danger 描边
	ToneSubtle                       // 透明底 → Active Elevated（侧栏/工具条切换项）
	ToneActiveAccent                 // 透明底 → Active AccentDim + Accent 前景
	ToneBare                         // 纯透明点击热区：零悬停/按压/高亮底色与零描边，保留焦点环与点击交互（缩略图/行底热区）
)

// RadiusToken 定义与 theme.Palette 圆角阶梯对齐的语义圆角令牌。
type RadiusToken uint8

const (
	RadiusNone     RadiusToken = iota
	RadiusXS                   // 6px：微徽章、行内短条
	RadiusSM                   // 8px：小图标钮、紧凑列表行
	RadiusBtn                  // 10px：标准按钮、单行输入框
	RadiusMenuItem             // 8px/10px：菜单项（对齐 RBtn-2 或 RSM）
	RadiusCard                 // 14px：业务卡片与菜单浮层
	RadiusDialog               // 18px：模态弹窗外框
	RadiusPill                 // 999px：全胶囊
)

// ResolveRadius 将语义圆角令牌解析为当前色板的具体像素值。
func ResolveRadius(p theme.Palette, tok RadiusToken) float32 {
	switch tok {
	case RadiusXS:
		return p.RXS
	case RadiusSM:
		return p.RSM
	case RadiusBtn:
		return p.RBtn
	case RadiusMenuItem:
		return p.RSM
	case RadiusCard:
		return p.RCard
	case RadiusDialog:
		return p.RDialog
	case RadiusPill:
		return p.RPill
	default:
		return 0
	}
}

// BoxColors 描述某语义等级在各交互态下的背景、前景与描边颜色集合。
type BoxColors struct {
	Bg, HoverBg, PressBg             s.Color
	Fg, HoverFg, PressFg             s.Color
	Border, HoverBorder, PressBorder s.Color
	HasBorder                        bool
}

// ResolveBoxColors 根据当前色板与交互状态解析 ClickableBox 的五态颜色，全程基于 DarkMix 连续过渡。
func ResolveBoxColors(p theme.Palette, tone BoxTone, active, selected, disabled bool) BoxColors {
	if disabled {
		return resolveDisabledBoxColors(p, tone)
	}
	highlighted := active || selected
	switch tone {
	case TonePrimary:
		return BoxColors{
			Bg: p.Ink, HoverBg: p.Ink.Alpha(0.88), PressBg: p.Ink.Alpha(0.78),
			Fg: p.Shell, HoverFg: p.Shell, PressFg: p.Shell,
		}
	case ToneAccent:
		return filledBoxColors(p, p.Accent, p.OnAccent)
	case ToneDanger:
		// 深色默认主题的 p.Danger 为高亮度文字红（#f2555a），直接铺作实底会导致 WCAG 算法退选纯黑字。
		// 非自定义皮肤的深色态下向 p.Shell 语义混色收沉并偏好纯白前景，确保红底白字/白图标清晰克制、对比度 ≥ 4.5:1 且零硬编码色值。
		bg := p.Danger
		if p.DarkMix > 0 && !p.HasSkin {
			bg = bg.MixOklab(p.Shell, 0.24*p.DarkMix)
		}
		return filledBoxColors(p, bg, s.RGB(255, 255, 255))
	case ToneDangerGhost:
		hoverBg := p.Danger.Alpha(theme.Lerp(0.10, 0.16, p.DarkMix))
		pressBg := p.Danger.Alpha(theme.Lerp(0.16, 0.24, p.DarkMix))
		bg := s.Transparent
		if highlighted {
			bg = hoverBg
		}
		return BoxColors{
			Bg: bg, HoverBg: hoverBg, PressBg: pressBg,
			Fg: p.Danger, HoverFg: p.Danger, PressFg: p.Danger,
		}
	case ToneDangerOutline:
		hoverBg := p.Danger.Alpha(theme.Lerp(0.08, 0.14, p.DarkMix))
		pressBg := p.Danger.Alpha(theme.Lerp(0.14, 0.22, p.DarkMix))
		bg := s.Transparent
		if highlighted {
			bg = hoverBg
		}
		return BoxColors{
			Bg: bg, HoverBg: hoverBg, PressBg: pressBg,
			Fg: p.Danger, HoverFg: p.Danger, PressFg: p.Danger,
			Border: p.Danger.Alpha(0.42), HoverBorder: p.Danger.Alpha(0.62), PressBorder: p.Danger,
			HasBorder: true,
		}
	case ToneSoft:
		bg := p.Card
		if highlighted {
			bg = p.CardHover
		}
		return BoxColors{
			Bg: bg, HoverBg: p.CardHover, PressBg: p.Elevated,
			Fg: p.Ink, HoverFg: p.Ink, PressFg: p.Ink,
		}
	case ToneCard:
		bg := p.Card
		border := p.Line
		if highlighted {
			bg = p.CardHover
			border = p.LineFloat
		}
		return BoxColors{
			Bg: bg, HoverBg: p.CardHover, PressBg: p.Elevated,
			Fg: p.Ink, HoverFg: p.Ink, PressFg: p.Ink,
			Border: border, HoverBorder: p.LineFloat, PressBorder: p.LineFloat,
			HasBorder: true,
		}
	case ToneSecondary:
		bg := p.CardHover
		if highlighted {
			bg = p.Elevated
		}
		return BoxColors{
			Bg: bg, HoverBg: p.Elevated, PressBg: p.Elevated,
			Fg: p.Ink, HoverFg: p.Ink, PressFg: p.Ink,
		}
	case ToneOutline:
		bg := s.Transparent
		border := p.Line
		if highlighted {
			bg = p.CardHover
			border = p.LineFloat
		}
		return BoxColors{
			Bg: bg, HoverBg: p.CardHover, PressBg: p.Elevated,
			Fg: p.Ink, HoverFg: p.Ink, PressFg: p.Ink,
			Border: border, HoverBorder: p.LineFloat, PressBorder: p.LineFloat,
			HasBorder: true,
		}
	case ToneSubtle:
		bg, fg := s.Transparent, p.InkMuted
		if highlighted {
			bg, fg = p.Elevated, p.Ink
		}
		return BoxColors{
			Bg: bg, HoverBg: p.CardHover, PressBg: p.Elevated,
			Fg: fg, HoverFg: p.Ink, PressFg: p.Ink,
		}
	case ToneActiveAccent:
		if highlighted {
			return BoxColors{
				Bg: p.AccentDim, HoverBg: p.AccentDim, PressBg: p.AccentDim,
				Fg: p.Accent, HoverFg: p.Accent, PressFg: p.Accent,
			}
		}
		return BoxColors{
			Bg: s.Transparent, HoverBg: p.CardHover, PressBg: p.Elevated,
			Fg: p.Ink, HoverFg: p.Ink, PressFg: p.Ink,
		}
	case ToneBare:
		return BoxColors{
			Bg: s.Transparent,
			Fg: p.Ink,
		}
	default: // ToneGhost
		bg := s.Transparent
		if highlighted {
			bg = p.CardHover
		}
		return BoxColors{
			Bg: bg, HoverBg: p.CardHover, PressBg: p.Elevated,
			Fg: p.Ink, HoverFg: p.Ink, PressFg: p.Ink,
		}
	}
}

// filledBoxColors 将各态实底固定合成到 Shell，避免半透明底因宿主表面变化失去小字对比度。
func filledBoxColors(p theme.Palette, background, preferred s.Color) BoxColors {
	bg := p.Shell.Mix(background, float32(background.A)/255)
	bg.A = 255
	fg := theme.ReadableInk(bg, preferred)
	// 交互底色始终向提高现有前景对比度的一端变化，避免悬停时黑白字互换的插值中间态失去可读性。
	target := s.RGB(255, 255, 255)
	if theme.ContrastRatio(fg, s.RGB(0, 0, 0)) > theme.ContrastRatio(fg, target) {
		target = s.RGB(0, 0, 0)
	}
	return BoxColors{
		Bg: bg, HoverBg: bg.Mix(target, 0.10), PressBg: bg.Mix(target, 0.20),
		Fg: fg, HoverFg: fg, PressFg: fg,
	}
}

func resolveDisabledBoxColors(p theme.Palette, tone BoxTone) BoxColors {
	switch tone {
	case TonePrimary, ToneAccent, ToneDanger:
		return BoxColors{Bg: p.CardHover, Fg: p.InkFaint}
	case ToneCard, ToneOutline, ToneDangerOutline:
		return BoxColors{Bg: s.Transparent, Fg: p.InkFaint, Border: p.LineSoft, HasBorder: true}
	case ToneSoft, ToneSecondary:
		return BoxColors{Bg: p.Card, Fg: p.InkFaint}
	default:
		return BoxColors{Bg: s.Transparent, Fg: p.InkFaint}
	}
}

// InteractiveState 透出给 ClickableBox 子内容构建函数，实现图标与文字颜色的零样板自动联动。
type InteractiveState struct {
	Palette   ui.Reader[theme.Palette]
	Fg        func() s.Color
	IconColor func() s.Color
	Hovered   func() bool
	Active    func() bool
	Selected  func() bool
	Disabled  func() bool
}

// ClickableBoxSpec 描述全站统一可点击交互盒的外观、布局、响应式状态与事件回调。
type ClickableBoxSpec struct {
	Key                  string
	Label                func() string // 无障碍名称读取器（nil 视为空串）
	Tooltip              func() string // 可选悬停提示读取器（非 nil 时返回空串抑制显示，绝不误回退 Label）
	TooltipFallbackLabel bool          // 仅当 Tooltip == nil 且此项为 true 时回退 Label 作悬停提示（供纯图标按钮使用）
	TooltipPlacement     theme.TooltipPlacement
	Tone                 BoxTone
	Radius               RadiusToken
	CustomRadius         float32 // >0 时覆盖 Radius 令牌
	Height               float32 // 0 表示自适应
	MinHeight            float32
	Width                float32
	MinWidth             float32
	MaxWidth             float32
	FillWidth            bool
	ShrinkZero           bool
	Padding              s.Attr
	Gap                  float32
	Align                s.Alignment
	Justify              s.Alignment
	PressScale           float32 // >0 时启用按压微缩放（受 ReduceMotion 约束）；0 表示仅颜色过渡
	Role                 ui.AccessRole
	Active               func() bool
	Selected             func() bool
	Disabled             func() bool
	Expanded             func() bool
	HasExpanded          bool
	FocusRing            *FocusRingSpec
	ExtraStyle           []s.Attr
	Ref                  *ui.Element
	// HostElement 可选外部宿主元素提供器；非 nil 时复用其返回节点代替内部新建 ui.ButtonBase()
	//（如 ui.ToastViewportBase 注入的 ActionButton/CloseButton），若返回无效元素则自动回退内部 ui.ButtonBase()。
	HostElement func() ui.Element
	OnHover     func(in bool)
	OnClick     func()
	Children    func(st InteractiveState)
}

// ClickableBox 渲染统一的可点击交互底座，内置五态色机、零重建主题/语言响应、统一悬停过渡与安全聚焦环。
func ClickableBox(spec ClickableBoxSpec) ui.Element {
	r := theme.Reader()
	mr := motion.Reader()
	hovered := ui.NewSignal(false)
	readActive := func() bool { return spec.Active != nil && spec.Active() }
	readSelected := func() bool { return spec.Selected != nil && spec.Selected() }
	readDisabled := func() bool { return spec.Disabled != nil && spec.Disabled() }
	readReduced := theme.ReducedOf(r)

	controlCursor := theme.ControlCursor()
	attrs := buildClickableLayoutAttrs(spec)
	attrs = append(attrs, s.Cursor(func() s.CursorShape {
		if readDisabled() {
			return s.CursorDefault
		}
		return controlCursor()
	}))
	if spec.PressScale > 0 {
		attrs = append(attrs, theme.HoverWithOf(r, motion.InteractivePressSpec()))
	} else if spec.Tone != ToneBare {
		attrs = append(attrs, theme.HoverOf(r))
	}
	attrs = append(attrs, s.Dynamic(func() s.Attr {
		cur := r.Get()
		mp := mr.Get()
		disabled := readDisabled()
		active := readActive()
		selected := readSelected()
		noPressMotion := readReduced() || mp.Reduced || mp.Instant || mp.Feedback.PressScale >= 0.999
		return clickableLookAttr(cur, spec, clickableLookState{
			active:   active,
			selected: selected,
			disabled: disabled,
			reduced:  noPressMotion,
		})
	}))
	if len(spec.ExtraStyle) > 0 {
		attrs = append(attrs, spec.ExtraStyle...)
	}

	var btn ui.Element
	if spec.HostElement != nil {
		btn = spec.HostElement()
	}
	if !btn.Valid() {
		btn = ui.ButtonBase()
	}
	if spec.Key != "" {
		btn.Key(spec.Key)
	}
	btn.Style(attrs...)
	bindClickableMeta(btn, spec, hovered, readDisabled)
	if spec.Children != nil {
		st := buildInteractiveState(r, spec, hovered, readActive, readSelected, readDisabled)
		btn.Children(func() { spec.Children(st) })
	}
	return btn
}

func bindClickableMeta(btn ui.Element, spec ClickableBoxSpec, hovered *ui.Signal[bool], readDisabled func() bool) {
	if spec.Role != 0 {
		btn.Role(spec.Role)
	}
	if spec.Label != nil {
		btn.Label(spec.Label)
	}
	// 仅在显式提供 Disabled 读取器时接管禁用态，避免覆写 HostElement 宿主按钮的预设禁用状态。
	if spec.Disabled != nil {
		btn.Disabled(spec.Disabled).DimDisabled(false)
	}
	// 统一经 Checked 暴露无障碍选中态；严禁调 MyGo Element.Selected，避免触发其默认 Accent 蓝底覆盖 Plume 五态色板。
	if spec.Selected != nil {
		btn.Checked(spec.Selected)
	}
	if spec.Expanded != nil {
		btn.Expanded(spec.Expanded)
	} else if spec.HasExpanded {
		btn.Expanded(false)
	}
	btn.Group()
	// 严守 Tooltip == nil && !TooltipFallbackLabel 时绝不挂 Tooltip（满足 Toast 等 coreOverlay 内禁 Tooltip 红线）。
	hasTooltip := spec.Tooltip != nil || (spec.TooltipFallbackLabel && spec.Label != nil)
	if hasTooltip || spec.OnHover != nil || spec.Children != nil {
		onHover := func(in bool) {
			hovered.Set(in)
			if spec.OnHover != nil {
				spec.OnHover(in)
			}
		}
		switch {
		case spec.Tooltip != nil:
			theme.AttachTooltipWithHover(btn, spec.Tooltip, spec.TooltipPlacement, onHover)
		case spec.TooltipFallbackLabel && spec.Label != nil:
			theme.AttachTooltipWithHover(btn, spec.Label, spec.TooltipPlacement, onHover)
		default:
			btn.OnHover(onHover)
		}
	}
	if spec.FocusRing != nil {
		ApplyFocusRing(btn, *spec.FocusRing)
	} else {
		ApplyFocusRing(btn, FocusRingSpec{})
	}
	if spec.Ref != nil {
		btn.Ref(spec.Ref)
	}
	// 仅在 spec.OnClick 非 nil 时注册点击回调，避免覆盖 HostElement 宿主按钮的内置点击行为。
	if spec.OnClick != nil {
		btn.OnClick(func() {
			if readDisabled() {
				return
			}
			spec.OnClick()
		})
	}
}

func buildInteractiveState(
	r ui.Reader[theme.Palette],
	spec ClickableBoxSpec,
	hovered *ui.Signal[bool],
	readActive, readSelected, readDisabled func() bool,
) InteractiveState {
	fgFn := func() s.Color {
		cur := r.Get()
		col := ResolveBoxColors(cur, spec.Tone, readActive(), readSelected(), readDisabled())
		if hovered.Get() && !readDisabled() && col.HoverFg.IsSet() {
			return col.HoverFg
		}
		return col.Fg
	}
	iconFn := func() s.Color {
		cur := r.Get()
		if readDisabled() {
			return cur.Icon.Alpha(theme.IconDisabledAlpha)
		}
		switch spec.Tone {
		case TonePrimary, ToneAccent, ToneDanger, ToneDangerGhost, ToneDangerOutline, ToneActiveAccent:
			return fgFn()
		default:
			if hovered.Get() || readActive() || readSelected() {
				return cur.Ink
			}
			return cur.Icon
		}
	}
	return InteractiveState{
		Palette:   r,
		Fg:        fgFn,
		IconColor: iconFn,
		Hovered:   hovered.Get,
		Active:    readActive,
		Selected:  readSelected,
		Disabled:  readDisabled,
	}
}

func buildClickableLayoutAttrs(spec ClickableBoxSpec) []s.Attr {
	attrs := make([]s.Attr, 0, 14)
	align := spec.Align
	if align == 0 {
		align = s.Center
	}
	attrs = append(attrs, s.Align(align))
	if spec.Justify != 0 {
		attrs = append(attrs, s.Justify(spec.Justify))
	}
	if spec.Gap > 0 {
		attrs = append(attrs, s.Gap(spec.Gap))
	}
	if spec.Height > 0 {
		attrs = append(attrs, s.Height(spec.Height))
	}
	if spec.MinHeight > 0 {
		attrs = append(attrs, s.MinHeight(spec.MinHeight))
	}
	if spec.FillWidth {
		attrs = append(attrs, s.Width(s.Fill))
	} else if spec.Width > 0 {
		attrs = append(attrs, s.Width(spec.Width))
	}
	if spec.MinWidth > 0 {
		attrs = append(attrs, s.MinWidth(spec.MinWidth))
	} else if spec.FillWidth || spec.MaxWidth > 0 {
		// 仅弹性撑满或带上限可压缩的按钮设置 MinWidth(0)；显式固定宽（如 28px 图标钮）不得被窄容器压扁。
		attrs = append(attrs, s.MinWidth(0))
	} else if spec.Width > 0 {
		attrs = append(attrs, s.NoShrink(true))
	}
	if spec.MaxWidth > 0 {
		attrs = append(attrs, s.MaxWidth(spec.MaxWidth))
	}
	if spec.ShrinkZero {
		attrs = append(attrs, s.NoShrink(true))
	}
	attrs = append(attrs, spec.Padding)
	return attrs
}

type clickableLookState struct {
	active   bool
	selected bool
	disabled bool
	reduced  bool
}

func clickableLookAttr(cur theme.Palette, spec ClickableBoxSpec, st clickableLookState) s.Attr {
	rad := spec.CustomRadius
	if rad <= 0 {
		rad = ResolveRadius(cur, spec.Radius)
	}
	col := ResolveBoxColors(cur, spec.Tone, st.active, st.selected, st.disabled)
	parts := make([]s.Attr, 0, 8)
	parts = append(parts, s.Radius(rad), s.Background(col.Bg), s.TextColor(col.Fg))
	if col.HasBorder {
		parts = append(parts, s.BorderWidth(1), s.BorderColor(col.Border))
	} else {
		parts = append(parts, s.BorderWidth(0))
	}
	if st.disabled {
		parts = append(parts, s.Cursor(s.CursorDefault))
		return s.Of(parts...)
	}
	hoverParts := make([]s.Attr, 0, 3)
	if col.HoverBg.IsSet() {
		hoverParts = append(hoverParts, s.Background(col.HoverBg))
	}
	if col.HoverFg.IsSet() {
		hoverParts = append(hoverParts, s.TextColor(col.HoverFg))
	}
	if col.HasBorder && col.HoverBorder.IsSet() {
		hoverParts = append(hoverParts, s.BorderColor(col.HoverBorder))
	}
	if len(hoverParts) > 0 {
		parts = append(parts, s.Hover(hoverParts...))
	}

	pressParts := make([]s.Attr, 0, 4)
	if col.PressBg.IsSet() {
		pressParts = append(pressParts, s.Background(col.PressBg))
	}
	if col.PressFg.IsSet() {
		pressParts = append(pressParts, s.TextColor(col.PressFg))
	}
	if col.HasBorder && col.PressBorder.IsSet() {
		pressParts = append(pressParts, s.BorderColor(col.PressBorder))
	}
	if spec.PressScale > 0 && !st.reduced {
		pressParts = append(pressParts, s.Scale(spec.PressScale))
	}
	if len(pressParts) > 0 {
		parts = append(parts, s.Pressed(pressParts...))
	}
	return s.Of(parts...)
}
