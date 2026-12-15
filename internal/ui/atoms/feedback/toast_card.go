// toast_card.go 提供标准化提示条卡片（ToastCard），支持语义图标、同类分组计数、22px 强调色图标按钮与关闭按钮。
package feedback

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// ToastActionSpec 描述提示条右侧的一个紧凑动作按钮（图标按钮或文本动作按钮）。
type ToastActionSpec struct {
	Key     string
	Label   string
	Tooltip string
	Icon    *ui.SVG
	Accent  bool
	OnClick func()
}

// ToastCardSpec 描述单条顶部居中提示条的展示与交互参数。
// 当嵌入 ui.ToastViewportBase 时，可传入 Root/ActionButton/CloseButton 复用宿主 ToastBase 节点与原生定时/关闭生命周期。
type ToastCardSpec struct {
	Key          string
	Tone         BannerTone
	Icon         *ui.SVG
	CloseIcon    *ui.SVG
	CloseLabel   func() string // 可选关闭按钮无障碍标签读取器（支持语言切换原位更新）
	Title        string
	Detail       string
	Count        int // >1 时显示同类合并计数徽章（×N）
	Actions      []ToastActionSpec
	OnHover      func(bool)
	OnDismiss    func()
	Root         func() ui.Element
	ActionButton func() ui.Element
	CloseButton  func() ui.Element
}

func toastIconColor(tone BannerTone) s.Color {
	switch tone {
	case BannerSuccess:
		return s.Palette.Success
	case BannerWarning:
		return s.Palette.Warning
	case BannerDanger:
		return s.Palette.Danger
	default:
		return s.Palette.TextMuted
	}
}

// ToastCard 渲染克制浮层提示条卡片，严守主题过渡与无硬编码色值规范。
func ToastCard(spec ToastCardSpec) ui.Element {
	r := theme.Reader()

	var card ui.Element
	if spec.Root != nil {
		card = spec.Root().Style(s.Direction(s.Horizontal))
	} else {
		card = ui.Row().Key(spec.Key)
	}
	// 因为 Toast 浮在全屏模态暗幕之上的 PassThrough 视口内，所以显式设 CursorDefault 置位 flagHovers
	// 拦截正文/内边距点击穿透到下层弹窗 backdrop.OnPress，同时不给 RoleStatus 误暴露 ActionPress。
	card.Style(
		s.MaxWidth(480),
		s.Padding(theme.Space8, theme.Space8, theme.Space8, theme.Space12),
		s.Gap(theme.Space8),
		s.BorderWidth(1),
		s.Align(s.Center),
		s.Cursor(s.CursorDefault),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			return s.Of(
				s.Radius(cur.RCard),
				s.Background(cur.Float),
				s.BorderColor(cur.LineFloat),
				theme.DialogShadowAttr(cur.DarkMix),
			)
		}),
	)
	if spec.OnHover != nil {
		card.OnHover(spec.OnHover)
	}

	card.Children(func() {
		if spec.Icon != nil {
			ui.Icon(spec.Icon).Style(
				s.Width(14), s.Height(14),
				s.TextColor(toastIconColor(spec.Tone)),
				s.NoShrink(true),
			)
		}
		ui.Column().Style(s.Shrink(1), s.MinWidth(0), s.Gap(theme.Space2)).Children(func() {
			ui.Row().Style(s.Gap(theme.Space6), s.Align(s.Center), s.MinWidth(0)).Children(func() {
				ui.Text(spec.Title).Style(
					s.FontSize(theme.FontControl), s.TextColor(s.Palette.Text),
					s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
				)
				if spec.Count > 1 {
					ui.Box().Style(
						s.Height(18), s.Padding(0, theme.Space6),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							return s.Of(s.Radius(cur.RSM), s.Background(cur.CardHover))
						}),
					).Children(func() {
						ui.Textf("×%d", spec.Count).Style(
							s.FontSize(theme.FontMicro), s.FontWeight(theme.WeightMedium),
							s.TextColor(s.Palette.TextMuted), s.FontFeatures("tnum"), s.SingleLine(true),
						)
					})
				}
			})
			if spec.Detail != "" {
				ui.Text(spec.Detail).Style(
					s.FontSize(theme.FontCaption), s.LineHeight(1.4),
					s.TextColor(s.Palette.TextMuted), s.MaxLines(2),
				)
			}
		})
		for idx, act := range spec.Actions {
			a := act
			useHostBtn := idx == 0 && spec.ActionButton != nil
			if a.Icon == nil && a.Label == "" {
				continue
			}
			var hostFn func() ui.Element
			var btnKey string
			var onClick func()
			if useHostBtn {
				hostFn = spec.ActionButton
			} else {
				btnKey = a.Key
				onClick = a.OnClick
			}
			var labelFn func() string
			if a.Label != "" {
				lbl := a.Label
				labelFn = func() string { return lbl }
			}
			// Toast 已位于 coreOverlay 内，严守 Tooltip: nil 与 TooltipFallbackLabel: false 避免嵌套 Overlay。
			if a.Icon != nil {
				aAccent := a.Accent
				icon := a.Icon
				tone := primitive.ToneSubtle
				var extra []s.Attr
				if aAccent {
					tone = primitive.ToneActiveAccent
					extra = []s.Attr{
						theme.StyleOf(r, func(cur theme.Palette) s.Attr {
							bg := cur.Accent.Alpha(theme.Lerp(0.12, 0.18, cur.DarkMix))
							hoverBg := cur.Accent.Alpha(theme.Lerp(0.20, 0.28, cur.DarkMix))
							return s.Of(
								s.Background(bg),
								s.TextColor(cur.Accent),
								s.Hover(s.Background(hoverBg), s.TextColor(cur.Accent)),
							)
						}),
					}
				}
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:         btnKey,
					Label:       labelFn,
					Tone:        tone,
					Radius:      primitive.RadiusSM,
					Width:       theme.HeightXS,
					Height:      theme.HeightXS,
					Justify:     s.Center,
					ShrinkZero:  true,
					HostElement: hostFn,
					ExtraStyle:  extra,
					OnClick:     onClick,
					Children: func(primitive.InteractiveState) {
						ui.Icon(icon).Style(s.Width(13), s.Height(13))
					},
				})
			} else {
				tone := primitive.ToneSoft
				var activeFn func() bool
				if a.Accent {
					tone = primitive.ToneActiveAccent
					activeFn = func() bool { return true }
				}
				lbl := a.Label
				primitive.ClickableBox(primitive.ClickableBoxSpec{
					Key:         btnKey,
					Label:       labelFn,
					Tone:        tone,
					Radius:      primitive.RadiusSM,
					Height:      theme.HeightSM,
					Padding:     s.Padding(0, theme.Space8),
					Justify:     s.Center,
					ShrinkZero:  true,
					Active:      activeFn,
					HostElement: hostFn,
					OnClick:     onClick,
					Children: func(primitive.InteractiveState) {
						ui.Text(lbl).Style(
							s.FontSize(theme.FontCaption),
							s.FontWeight(theme.WeightMedium),
							s.SingleLine(true),
						)
					},
				})
			}
		}
		if spec.CloseIcon != nil && (spec.CloseButton != nil || spec.OnDismiss != nil) {
			var closeKey string
			var onDismiss func()
			if spec.CloseButton == nil {
				closeKey = spec.Key + "-close"
				onDismiss = spec.OnDismiss
			}
			closeIcon := spec.CloseIcon
			primitive.ClickableBox(primitive.ClickableBoxSpec{
				Key:         closeKey,
				Label:       spec.CloseLabel,
				Tone:        primitive.ToneSubtle,
				Radius:      primitive.RadiusSM,
				Width:       theme.HeightXS,
				Height:      theme.HeightXS,
				Justify:     s.Center,
				ShrinkZero:  true,
				HostElement: spec.CloseButton,
				ExtraStyle: []s.Attr{
					theme.StyleOf(r, func(cur theme.Palette) s.Attr {
						return s.Of(
							s.TextColor(cur.InkFaint),
							s.Hover(s.TextColor(cur.Ink)),
						)
					}),
				},
				OnClick: onDismiss,
				Children: func(primitive.InteractiveState) {
					ui.Icon(closeIcon).Style(s.Width(11.5), s.Height(11.5))
				},
			})
		}
	})
	return card
}
