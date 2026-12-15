// notice_bar.go 提供轻量内联语义提示条 NoticeBar，组合 primitive.Surface、语义图标、primitive.Text 与明确文字动作按钮。
// 用于停机恢复、温和状态提醒等需要克制容器层次与清晰可点击动作的局部提示场景，替代无容器弱脚注。
package feedback

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/atoms/primitive"
	"plume/internal/ui/tokens/theme"
)

// NoticeTone 定义轻量内联提示条的语义级别。
type NoticeTone uint8

const (
	NoticeNeutral NoticeTone = iota // 中性停顿/温和说明（用户主动停止等）
	NoticeInfo                      // 信息提醒（强调色）
	NoticeSuccess                   // 成功提醒
	NoticeWarning                   // 异常停滞/需要注意（柔和琥珀）
	NoticeDanger                    // 错误阻断（柔和告警红）
)

// NoticeBarSpec 描述轻量内联提示条的语义级别、图标、响应式说明文案及右侧操作按钮。
type NoticeBarSpec struct {
	Key           string
	Tone          NoticeTone
	Icon          *ui.SVG
	Text          func() string // 响应式提示说明文案读取器
	ActionLabel   func() string // 可选右侧主动作按钮明确文字（与 OnAction 配对使用）
	ActionIcon    *ui.SVG       // 可选动作按钮前置小图标
	ActionTooltip func() string // 可选动作按钮悬停提示（nil 时不弹冗余 Tooltip）
	OnAction      func()        // 右侧主动作点击回调
	Actions       func()        // 可选自定义右侧扩展操作插槽（非 nil 时替代默认动作按钮）
	Compact       bool          // 紧凑行高模式（如紧贴消息底部操作栏）
	Inline        bool          // 按内容自适应宽度而非撑满父容器（适合「已暂停」等短状态条，避免中间大段空洞）
}

func noticeAccent(p theme.Palette, tone NoticeTone) s.Color {
	switch tone {
	case NoticeInfo:
		return p.Accent
	case NoticeSuccess:
		return p.Ok
	case NoticeWarning:
		return p.Warning
	case NoticeDanger:
		return p.Danger
	default:
		return p.InkMuted
	}
}

func noticeBorder(tone NoticeTone) primitive.BorderTone {
	switch tone {
	case NoticeInfo:
		return primitive.BorderAccent
	case NoticeWarning:
		return primitive.BorderWarning
	case NoticeDanger:
		return primitive.BorderDanger
	default:
		return primitive.BorderSoft
	}
}

// NoticeBar 渲染轻量克制的内联提示条，自动响应明暗主题、减弱动效与中英文热切换。
func NoticeBar(spec NoticeBarSpec) ui.Element {
	r := theme.Reader()
	pad := s.Padding(6, 10)
	if spec.Compact {
		pad = s.Padding(5, 9)
	}
	hasAction := spec.Actions != nil || (spec.ActionLabel != nil && spec.OnAction != nil)
	extra := []s.Attr{
		s.Align(s.Center),
		theme.StyleOf(r, func(cur theme.Palette) s.Attr {
			if spec.Tone == NoticeNeutral {
				return s.Attr{}
			}
			accent := noticeAccent(cur, spec.Tone)
			return s.Background(accent.Alpha(theme.Lerp(0.06, 0.11, cur.DarkMix)))
		}),
	}
	if spec.Inline {
		extra = append(extra, s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)))
	}
	var textExtra []s.Attr
	if spec.Inline {
		textExtra = append(textExtra, s.Shrink(1), s.MinWidth(0))
		if hasAction {
			textExtra = append(textExtra, s.Margin(0, theme.Space6, 0, 0))
		}
	}
	return primitive.Surface(primitive.SurfaceSpec{
		Key:        spec.Key,
		Tone:       primitive.SurfaceNotice,
		Radius:     primitive.RadiusBtn,
		Border:     noticeBorder(spec.Tone),
		Padding:    pad,
		Gap:        theme.Space8,
		Row:        true,
		FillWidth:  !spec.Inline,
		ExtraStyle: extra,
		Children: func() {
			if spec.Icon != nil {
				ui.Icon(spec.Icon).Style(
					s.Width(14),
					s.Height(14),
					s.NoShrink(true),
					s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color {
						return noticeAccent(cur, spec.Tone)
					})),
				)
			}
			primitive.Text(primitive.TextSpec{
				Value:      spec.Text,
				Size:       primitive.SizeSmall,
				Tone:       primitive.TextMuted,
				LineHeight: 1.4,
				Grow:       !spec.Inline,
				ExtraStyle: textExtra,
			})
			if spec.Actions != nil {
				spec.Actions()
				return
			}
			if spec.ActionLabel != nil && spec.OnAction != nil {
				buildNoticeActionButton(spec)
			}
		},
	})
}

func buildNoticeActionButton(spec NoticeBarSpec) {
	key := ""
	if spec.Key != "" {
		key = spec.Key + "-action"
	}
	primitive.ClickableBox(primitive.ClickableBoxSpec{
		Key:        key,
		Label:      spec.ActionLabel,
		Tooltip:    spec.ActionTooltip,
		Tone:       primitive.ToneOutline,
		Radius:     primitive.RadiusSM,
		Height:     theme.HeightSM,
		Padding:    s.Padding(0, 9),
		Gap:        theme.Space4,
		ShrinkZero: true,
		PressScale: 0.97,
		OnClick:    spec.OnAction,
		Children: func(st primitive.InteractiveState) {
			if spec.ActionIcon != nil {
				ui.Icon(spec.ActionIcon).Style(
					s.Width(12),
					s.Height(12),
					s.NoShrink(true),
					s.TextColor(st.IconColor),
				)
			}
			primitive.Text(primitive.TextSpec{
				Value:      spec.ActionLabel,
				Size:       primitive.SizeCaption,
				Weight:     theme.WeightMedium,
				Color:      st.Fg,
				SingleLine: true,
			})
		},
	})
}
