// icon_button.go 提供无边框纯图标按钮原语（组合 primitive.ClickableBox，保留正版 Lucide Animated 部件级动效与读屏/Tooltip 规范）。
package action

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// IconTone 定义纯图标按钮的语义配色档位。
type IconTone uint8

const (
	IconToneGhost        IconTone = iota // 透明底，Icon → Ink，悬停 CardHover，按下 Elevated
	IconToneMuted                        // 透明底，Icon → Ink（活动栏、弹窗关闭、表格换行）
	IconToneActiveAccent                 // 激活时使用 AccentDim 底 + Accent 图标（置顶/开启态）
	IconToneDangerHover                  // 悬停使用 Danger 10% 底 + Danger 图标（删除、移除动作）
	IconToneAccent                       // 透明底，Accent 图标，悬停/按下 AccentDim（换肤工坊圆形工具按钮）
	IconToneSubtle                       // 常态 CardHover 底 + Icon 图标，悬停/按下 Elevated + Ink（卡片内迷你圆按钮）
)

// IconSpec 描述纯图标按钮的尺寸、状态与交互回调。
type IconSpec struct {
	Key              string
	Icon             *ui.SVG
	Label            func() string // 无障碍标签读取器（nil 视为空串）
	Tooltip          func() string // 可选悬停提示读取器（nil 时在 !NoTooltip 下回退 Label）
	NoTooltip        bool
	TooltipBelow     bool                   // 为真时提示气泡锚定在按钮下方，避免遮挡上方关联内容（等价于 TooltipPlacement: theme.TooltipBottom）
	TooltipPlacement theme.TooltipPlacement // 指定提示气泡优先弹出方向（默认上方；左侧活动栏用 Right，顶栏用 Bottom）
	Size             float32
	IconSize         float32
	Radius           float32
	Tone             IconTone
	Ink              func(theme.Palette) s.Color // 可选动态前景色解析器（如独立配色的代码块表面）；非 nil 时派生常态/悬停/按压态配色
	Active           func() bool                 // 可选激活态读取器（nil 表示非激活）
	StaticIcon       bool                        // 仅当显式为真时退回单层静态绘制（例如不适合悬停位移的装饰型图标）
	Emphasis         bool                        // 满色前景（工具条中当前值得优先按下的动作，对齐 Electron IconButton emphasis）
	Badge            func() int                  // 可选右上角等宽计数角标读取器（nil 或 <=0 时不渲染）
	Disabled         func() bool                 // 可选禁用态读取器（nil 表示始终可用）
	Expanded         func() bool                 // 可选展开态读取器（nil 时仅在 HasExpanded 为真下设为 false）
	HasExpanded      bool
	Rotate90         bool
	ShrinkZero       bool
	Ref              *ui.Element // 可选元素引用捕获，取代 0.x 的 *ui.Handle
	OnClick          func()
	OnRightClick     func(ui.Element)
}

func defaultIconButtonSize(size float32) float32 {
	switch {
	case size >= theme.HeightForm:
		return 17
	case size >= theme.HeightMD:
		return 15
	case size >= theme.HeightCompact:
		return 13.5
	case size >= theme.HeightXS:
		return 13
	default:
		return 11
	}
}

func mapIconBoxTone(spec IconSpec) primitive.BoxTone {
	switch spec.Tone {
	case IconToneActiveAccent:
		return primitive.ToneActiveAccent
	case IconToneDangerHover:
		return primitive.ToneDangerGhost
	case IconToneSubtle:
		return primitive.ToneSecondary
	case IconToneAccent:
		return primitive.ToneActiveAccent
	default:
		if spec.Emphasis {
			return primitive.ToneGhost
		}
		return primitive.ToneSubtle
	}
}

// IconButton 渲染统一悬停、按压、禁用与无障碍提示的纯图标按钮，底层组合 primitive.ClickableBox。
func IconButton(spec IconSpec) ui.Element {
	r := theme.Reader()
	size := spec.Size
	if size <= 0 {
		size = theme.HeightSM
	}
	iconSize := spec.IconSize
	if iconSize <= 0 {
		iconSize = defaultIconButtonSize(size)
	}
	radTok := primitive.RadiusSM
	if size >= theme.HeightCompact {
		radTok = primitive.RadiusBtn
	}
	placement := spec.TooltipPlacement
	if placement == theme.TooltipTop && spec.TooltipBelow {
		placement = theme.TooltipBottom
	}
	var tipFn func() string
	fallbackLabel := false
	if !spec.NoTooltip {
		if spec.Tooltip != nil {
			tipFn = spec.Tooltip
		} else {
			fallbackLabel = true
		}
	}
	labelFn := spec.Label
	if labelFn == nil {
		labelFn = func() string { return "" }
	}
	readDisabled := func() bool { return spec.Disabled != nil && spec.Disabled() }
	// 非弹出菜单锚点按钮施加按压微缩；带 HasExpanded/Expanded 的锚点保持静止防浮层跟随按压回弹抖动。
	pressScale := theme.PressScaleDown
	if spec.HasExpanded || spec.Expanded != nil {
		pressScale = 0
	}

	var extra []s.Attr
	if spec.Ink != nil {
		extra = append(extra, s.Dynamic(func() s.Attr {
			cur := r.Get()
			ink := spec.Ink(cur)
			if !ink.IsSet() || ink.A == 0 {
				ink = cur.Ink
			}
			if readDisabled() {
				return s.TextColor(ink.Alpha(theme.IconDisabledAlpha))
			}
			return s.Of(
				s.TextColor(ink.Alpha(0.65)),
				s.Hover(s.Background(ink.Alpha(0.08)), s.TextColor(ink)),
				s.Pressed(s.Background(ink.Alpha(0.14)), s.TextColor(ink)),
			)
		}))
	} else if spec.Tone == IconToneAccent {
		extra = append(extra, s.Dynamic(func() s.Attr {
			cur := r.Get()
			if readDisabled() {
				return s.TextColor(cur.Accent.Alpha(theme.IconDisabledAlpha))
			}
			return s.Of(
				s.TextColor(cur.Accent),
				s.Hover(s.Background(cur.AccentDim), s.TextColor(cur.Accent)),
				s.Pressed(s.Background(cur.AccentDim), s.TextColor(cur.Accent)),
			)
		}))
	} else if spec.Tone == IconToneDangerHover {
		extra = append(extra, s.Dynamic(func() s.Attr {
			cur := r.Get()
			if readDisabled() {
				return s.Attr{}
			}
			baseFg := cur.Icon
			if spec.Emphasis || (spec.Active != nil && spec.Active()) {
				baseFg = cur.Ink
			}
			return s.TextColor(baseFg)
		}))
	}

	btn := primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:                  spec.Key,
		Label:                labelFn,
		Tooltip:              tipFn,
		TooltipFallbackLabel: fallbackLabel,
		TooltipPlacement:     placement,
		Tone:                 mapIconBoxTone(spec),
		Radius:               radTok,
		CustomRadius:         spec.Radius,
		Width:                size,
		Height:               size,
		Justify:              s.Center,
		ShrinkZero:           spec.ShrinkZero,
		PressScale:           pressScale,
		Active:               spec.Active,
		Disabled:             spec.Disabled,
		Expanded:             spec.Expanded,
		HasExpanded:          spec.HasExpanded,
		ExtraStyle:           extra,
		Ref:                  spec.Ref,
		OnClick:              spec.OnClick,
		Children: func(_ primitive.InteractiveState) {
			if !spec.StaticIcon && !spec.Rotate90 {
				animKey := spec.Key
				if animKey == "" && spec.Label != nil {
					animKey = ui.Untrack(spec.Label)
				}
				AnimatedIconGroup(animKey+"-anim", spec.Icon, iconSize, s.Color{})
			} else {
				icAttrs := []s.Attr{s.Width(iconSize), s.Height(iconSize)}
				if spec.Rotate90 {
					icAttrs = append(icAttrs, s.Rotate(90))
				}
				ui.Icon(spec.Icon).Style(icAttrs...)
			}
			if spec.Badge != nil {
				renderIconButtonBadge(r, spec.Badge, readDisabled)
			}
		},
	})
	if spec.OnRightClick != nil {
		btn.OnPointer(func(ev ui.PointerEvent) {
			if ev.Kind == ui.PointerPress && ev.Button == 1 && !ui.Untrack(readDisabled) {
				spec.OnRightClick(btn)
			}
		})
	}
	return btn
}

func renderIconButtonBadge(r ui.Reader[theme.Palette], badgeFn func() int, readDisabled func() bool) {
	ui.Show(func() bool { return badgeFn() > 0 }, func() {
		ui.Text(func() string { return strconv.Itoa(badgeFn()) }).Style(
			s.Position(s.Absolute), s.Top(-2), s.Right(-3),
			s.Font("monospace"), s.FontSize(9), s.LineHeight(1),
			s.FontFeatures("tnum"),
			s.TextColor(func() s.Color {
				cur := r.Get()
				if readDisabled() {
					return cur.InkFaint.Alpha(0.6)
				}
				return cur.Ink
			}),
			s.SingleLine(true),
		).IgnoreInput(true)
	})
}
